# Collectives: what is measured, and how to read the numbers

`benches/nccl.sh` is the fabric's speedometer: it runs every collective `nccl-tests` /
`rccl-tests` measures, over a size sweep, on the box's own GPU set, and prints **one JSON
document** (`schema: fade-fabric.bench.v2`) stamped with the versions that produced it.
Everything here is that script's contract: no number in a report exists that the script did
not read out of a tool's own output.

## The collectives, and what each one stresses

| op | binary | what a fail or a low number says about the fabric |
|---|---|---|
| `all_reduce` | `all_reduce_perf` | the training hot path. Latency floor at small sizes, wire rate at large ones; the pair (small, large) separates "slow link" from "slow protocol" |
| `all_gather` | `all_gather_perf` | tensor-parallel / ZeRO-3 gathers: read-heavy, exposes asymmetric per-rail egress |
| `reduce_scatter` | `reduce_scatter_perf` | the other half of ZeRO; the same factor as `all_gather`, so a gap between the two is a real asymmetry |
| `alltoall` | `alltoall_perf` | MoE and data-parallel shuffles: every rank to every rank, the harshest test of radix, ECMP hashing and rail balance |
| `broadcast` | `broadcast_perf` | root-fan-out: checkpoint load, weight sync |
| `reduce` | `reduce_perf` | many-to-one: the aggregate-ingress ceiling of the leaf |
| `gather` | `gather_perf` | many-to-one, unbalanced by design |
| `scatter` | `scatter_perf` | one-to-many, unbalanced by design |
| `alltoallv` | `alltoallv_perf` | variable counts: exposes per-flow scheduling, not just raw rate |
| `sendrecv` | `sendrecv_perf` | point-to-point: a single path, no collective algorithm hiding it |

Default set (the four that answer most fabric questions):
`all_reduce,all_gather,alltoall,broadcast,reduce,reduce_scatter,gather,scatter,alltoallv,sendrecv`
— all ten, with the sweep `1 B → 1 GiB`, factor 2, 20 iterations, 5 warm-up.

```sh
# one node, its own GPUs
ssh gpu-07 'FABRIC_I_KNOW_LOAD_IS_SHARED=1 sh -s -- --ops all_reduce,alltoall \
    --min-bytes 1 --max-bytes 1G --matrix' < benches/nccl.sh

# through the CLI, into the run directory
fab bench --targets role:gpu-node --bench nccl --collectives allreduce,allgather --sizes 8M,256M,2G
fab bench --targets gpu-07 --bench nccl --i-know-load-is-shared
```

## Four rules the script will not bend

1. **It refuses to load a GPU someone else is using.** A resident compute process means the
   numbers measure *that process*. The script exits 3 with `status: rejected` and names the
   PID, RSS and command line. The override is the spelled-out
   `FABRIC_I_KNOW_LOAD_IS_SHARED=1` — a variable you have to type, not a flag you forget.
2. **Absence is a result.** No `*_perf` binary, no `libnccl` in the loader cache, no
   `rocm`/`librccl` on an AMD box: `status: skip` with the reason, exit 0. Never a `0 GB/s`,
   never a pass. A fabricated zero is the number that later gets quoted as "the fabric is slow".
3. **`busbw` comes from the tool's own columns, located by the `# …` header.** `nccl-tests`
   and `rccl-tests` order the out-of-place group differently (`size count` vs `count size`,
   and `busbw` in a different position), so a positional parse silently reports the element
   count as a byte count, and a `busbw` of `-` as a number. A column that is not numeric is
   dropped, not emitted: a parse bug must not reach a gate.
4. **Every number carries the versions that produced it** — `nccl`, `cuda`/`rocm`, driver,
   `nccl_tests`, `mpi`, plus the `NCCL_*` environment the run honoured. A number without
   them is an anecdote.

## The document

| field | what it is |
|---|---|
| `status` | `ok` (at least one row) · `skip` (nothing measurable, with `reason`) · `rejected` (loaded GPUs) |
| `versions` | the six stamps above; `null` where the box states none |
| `env` | the `NCCL_*` variables in force (`NCCL_ALGO`, `NCCL_PROTO`, `NCCL_MIN/MAX_NCHANNELS`, `NCCL_NTHREADS`, `NCCL_IB_QPS_PER_CONNECTION`, `NCCL_IB_PCI_RELAXED_ORDERING`, `NCCL_MNNVL_ENABLE`, `NCCL_NET_GDR_LEVEL`) |
| `sweep` | `min_bytes`, `max_bytes`, `factor`, `iters`, `warmup`, `gpus` |
| `rows[]` | `op`, `size_bytes`, `count`, `time_us`, `algbw_gbps`, `busbw_gbps`, `algo`, `proto` |
| `coverage` | `ops_requested`, `ops_measured`, `ops_skipped[{op,reason}]`, `rows_per_op` |
| `peak[]` | per op, the **highest `busbw`** seen (ties break to the larger size), with the algo/proto that produced it |
| `matrix[]` | the `--matrix` cells: `all_reduce` × {`Ring`,`Tree`} × {`LL128`,`Simple`} |
| `h2d_gbps`, `d2h_gbps`, `d2d_gbps` | from `nvbandwidth` where installed, `null` where not |
| `p2p`, `topology`, `gpus` | `nvlink`/`pci`/`unknown`, the vendor link table, the GPU count used |

`coverage` is the honest part: a run that measured 2 of 10 ops says so, names why for each
of the other eight, and `bench.ops_measured` (min 4, degrade) fails the run.

## Reading a number

`algbw` is what the user sees: `size / time`. `busbw` is what the wire sees, and the tool
computes it with the collective's own factor — the two facts that decide whether a number is
good are the factor and the direction of the traffic:

| collective | factor on `algbw` → `busbw` |
|---|---|
| `all_reduce` | `2(n−1)/n` → → 2 for large `n` |
| `all_gather`, `reduce_scatter`, `alltoall`, `alltoallv`, `gather`, `scatter` | `(n−1)/n` → → 1 |
| `broadcast`, `reduce`, `sendrecv` | `1` |

So on a fabric whose rails are `R` Gb/s per NIC and whose node has `k` rails per GPU, the
**asymptotic** `busbw` of a large `all_reduce` is bounded by the slower of:

- the node's egress: `k · R` (a 8-wire node of 400 Gb/s rails: 3.2 Tb/s ≈ 400 GB/s of egress,
  and the PCIe root complex under it is the real ceiling — see `docs/sizing-limits.md`);
- the leaf's upoversubscribed path, if the peer set leaves the leaf;
- the NVLink/xGMI ring, if the peer set is **inside** one node (then the rails are not in the
  path at all, and `topo.gpu_nvlink_full_mesh` is the gate that matters).

Three shapes in the sweep, and what they mean:

| region of the sweep | what dominates | what a bad number says |
|---|---|---|
| bytes ≲ 64 KiB | latency, protocol choice | the interconnect class (`PIX`/`PHB`/`SYS`/NVLink), not bandwidth; `NCCL_PROTO=LL` exists for this region |
| the middle | the algorithm crossover | a step *down* at a size is a channel/algorithm change; `--matrix` shows which cell is worse |
| bytes ≳ 16 MiB | the wire | the rail rate, PCIe width, and oversubscription: compare against `sizing-limits` |

`--matrix` is the cheapest way to separate "the fabric is slow" from "the algorithm is wrong",
because it measures the same op at the same sizes under `Ring/LL128`, `Ring/Simple`,
`Tree/LL128`, `Tree/Simple`. A fabric where `Tree` beats `Ring` by 30% at 8 MiB has a
latency problem, not a cable problem. A fabric where **all four cells** sit at half the wire
rate has a physical problem.

## Gates

| gate | metric | op | severity | meaning |
|---|---|---|---|---|
| `bench.ops_measured` | `bench.ops_measured` | min 4 | degrade | fewer than four collectives measured: the run says little about the fabric |
| `bench.allreduce_busbw` | `bench.allreduce_busbw_gbps` | min 100 | degrade | the peak `all_reduce` bus bandwidth is under the floor for the link rate in the artifact |
| `bench.min_busbw` | `bench.min_busbw_gbps` | min 5.0 | degrade | the worst measured collective: one bad op is enough to stall a job |
| `bench.pcie_h2d` | `bench.pcie_d2h_gbps` | min 20.0 | degrade | host↔device is the checkpoint path; a low number is a PCIe width/gen problem, not a network one |

Thresholds live in `config/gates.json` per profile; `fab verify --explain-skips` prints what
to install to turn each skip into a measurement (the usual three: `libnccl2`, a
`nccl-tests` build in `third_party/nccl-tests/build`, `nvbandwidth`).

## Reproducing a number a runbook cites

A bench artifact is in the run directory (`<target>/bench/nccl.json`) and the runbook cites
it by run id. The same command re-measures it:

```sh
fab report --targets gpu-07            # cites the run directory and the versions
fab bench --targets gpu-07 --bench nccl   # a fresh run, new run id, same tree
fab diff --targets gpu-07 --baseline baselines/metrics.json
```

A number that moves more than the baseline tolerance is a drift finding, and `fab baseline`
promotes the current metrics when the fabric has legitimately changed (new firmware, new
rail count, new NCCL).
