# fade-fabric

Initialize, benchmark, verify, map, burn in, and operate a GPU / AI fabric.

One tool for the whole life of a fabric: take inventory of every node and switch,
derive the topology and the VXLAN/EVPN model from what is actually running, benchmark
the collectives the training jobs will run, gate the result against explicit
thresholds, soak it, and then keep answering "is it still like that" during
operations.

```sh
fab --hosts config/hosts.json probe      # census: every node, every switch
fab --hosts config/hosts.json map        # derive overlay.json, topo.json, sw.json
fab --hosts config/hosts.json verify     # metrics -> gates -> verdict
fab --hosts config/hosts.json bench --bench nccl
fab --hosts config/hosts.json report --out report.md
```

## Quick start

Build and run the whole lifecycle on the shipped `local-node` target:

```sh
make build
bin/fab --hosts config/hosts.json probe --targets local-node --no-vendors \
  && bin/fab --hosts config/hosts.json map --targets local-node \
  && bin/fab --hosts config/hosts.json verify --targets local-node --profile gpu-node --explain-skips
```

A `fab verify` report carries the observed number behind every verdict, and a gate with no
substrate skips with a reason instead of inventing a zero:

```text
local-node [gpu-node]
gates[gpu-node]: FAIL pass=9 fail=3 warn=2 skip=16 (not-collected=11 no-substrate=5)
  WARN gpu.persistence (warn) observed=False truthy None :: observed False is not truthy
  FAIL gpu.pcie_width (block) observed=8 min 16 :: observed 8 < 16
  FAIL net.memlock_raised (degrade) observed=8192 min 65536 :: observed 8192 < 65536
  FAIL net.mtu_jumbo (degrade) observed=1500 min 9000 :: observed 1500 < 9000
  SKIP burnin.temp (blocking) :: metric burnin.max_gpu_temp_c not collected
  SKIP sw.no_version_skew (blocking) :: substrate absent: sw
  skip: bench.min_busbw: metric bench.min_busbw_gbps not collected
  skip: burnin.temp: metric burnin.max_gpu_temp_c not collected
  skip: sw.no_version_skew: substrate absent: sw
  ...
```

## What it is, and what it is not

* **Read-only by default.** Every probe is a POSIX `sh` script that runs over ssh with
  no install, no agent, no root, and no writes — no module loads, no sysctls, no link
  changes, no clock steps. The gates tell you what to change; the tool does not change it.
* **Single static Go binary, zero third-party dependencies.** `CGO_ENABLED=0 go build`
  embeds every POSIX `sh` probe and `bash` bench (`go:embed`). Remote execution uses
  standard `ssh`, `sh`, and `curl` — nothing to install on target nodes or switches, and
  no Python runtime needed for the control plane.
* **Not an orchestrator.** It measures and judges. It does not schedule jobs, deploy
  training runs, or own a database; the artifacts are files under `results/`.

## GPU-as-a-Service, Platform-as-a-Service

A fabric is usually not bought by the person who runs it: it is sold — as
GPU-as-a-Service (capacity rented by the node or the partition) or as
Platform-as-a-Service (jobs run on it by people who never see the fabric). Both sell a
promise, and a promise is a list of thresholds. The parts that serve that buyer:

| the promise | the measurement behind it |
|---|---|
| "the GPU I hand you is yours" | every bench checks occupancy first and refuses a node that is serving someone else (exit 3) until the operator passes `--i-know-load-is-shared`: a benchmark that quietly shares silicon measures the neighbour, not the fabric |
| "my tenant is isolated from yours" | `fab bench --bench multitenant`: throughput alone, throughput while another tenant floods, fairness %, cross-tenant reachability, BUM replies — the isolation claim measured, not asserted |
| "the performance you signed for" | `config/gates.json` per profile (`gpu-node`, `vtep`, `switch`, `dpu-node`, `tenant`, `fabric`, and per offer: `oci-frontend`, `amd-instinct`): collective bus bandwidth, MTU, PMTU, RTT, version skew. The SLA is data, reviewed in one file |
| "it was accepted before you got it" | `fab exec init`, `checklist`, `sign`, `verify`: a commissioning package, a claimant's claim, and an independent re-measurement by the verifier — `accepted` 0, `incomplete` 1, `rejected` 2, `verify` could not run 3 |
| "it stays that way" | `fab status` and `fab diff --baseline <metrics.json>`: drift against the accepted baseline, metric by metric, on a schedule |

The rule the service case needs most: a fabric that was never measured is
**`UNMEASURED`**, never `PASS` — a handover gate that an empty run directory cannot
satisfy, because the cheapest way to sell a fabric you did not build is to accept one
you did not measure.

What this tool deliberately is not, for an operator selling capacity: not a scheduler,
not a metering or billing system, not a quota enforcer, not an authentication boundary.
Tenant isolation is **measured** here (`fab map` writes `tenancy.json`; the multitenant
bench measures it); it is not **created** here — the VRFs, VNIs, route targets and
security groups belong to the platform, and the tool reads what they are.

## Install

```sh
go install github.com/sk1nt/fade-fabric/cmd/fab@latest
```

Or build from source:

```sh
git clone https://github.com/sk1nt/fade-fabric && cd fade-fabric
make build            # or: make install
bin/fab --help
```

Cross-compile for a target with no toolchain of its own:

```sh
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o fab ./cmd/fab
```

`nccl-tests` / `rccl-tests` are only needed on the *targets*, for the bench phase; the
control plane never touches them. `scripts/build_tests.py` (Python 3 stdlib) is an
optional standalone helper for building them on targets.

## The inventory

`config/hosts.json` names every target and how to reach it. It ships with a
`local-node` target (transport `local`) so the whole lifecycle runs on the box itself;
real hostnames belong in `config/hosts.local.json` (gitignored):

```json
{
  "schema": "fade-fabric.hosts.v1",
  "targets": [
    {"name": "local-node", "host": "127.0.0.1", "transport": "local",
     "roles": ["gpu-node"], "groups": ["lab", "gpu"], "fabric": "lab",
     "expect": {"gpus_expected": 2, "min_pcie_width": 16, "nccl_required": true}},
    {"name": "gpu-01", "host": "10.0.0.21", "transport": "ssh-sh",
     "roles": ["gpu-node", "vtep"], "fabric": "rack-a", "groups": ["rack-a", "gpu"],
     "expect": {"gpus_expected": 8, "min_pcie_width": 16, "nic_min_speed_mbps": 400000}},
    {"name": "leaf-1", "host": "10.0.0.1", "transport": "nos-cli",
     "vendor": "eos", "roles": ["switch"], "fabric": "rack-a"}
  ]
}
```

Selection is by name, `group:<g>`, `role:<r>`, `fabric:<f>`, `a,b,c`, or `*`.
A selector that matches nothing is an error, never an empty run.

## Lifecycle

| phase | command | writes | what it proves |
|---|---|---|---|
| inventory | `fab probe` | `facts.json`, `nos.json` | every node answered, every tool present, versions recorded |
| map | `fab map` | `overlay.json`, `topo.json`, `dpu.json`, `tenancy.json`, `sw.json` | the fabric as a graph: VNI/VTEP mesh, PCIe radix, DPU offload, tenants, software versions |
| verify | `fab verify` | `metrics.json`, `gates.json` | every gate has a verdict, and a verdict has an observed number |
| bench | `fab bench --bench …` | `bench/<name>.json` | NCCL/RCCL collectives, PCIe, overlay data path, RDMA, DPU offload, tenant isolation |
| burnin | `fab burnin --minutes 720` | `burnin/` | 30 days of thermal and error behaviour in 12 hours, with XID and throttle accounting |
| operate | `fab status`, `fab diff --baseline <metrics.json>`, `fab agent` | — | drift against a promoted baseline, and a triage handoff to a model |
| bring up | `fab domains`, `fab rebar --snapshot drp-machines.json`, `fab stackup record`, `fab stackup judge`, `fab mas-brief` | `domains.json`, `rebar.json`, `stackup.jsonl` | failure domains per node, the Digital Rebar provisioning view, the lockstep stack-set ledger, and the read-only MAS brief |

The phases run in order: `probe`, then `map`, then `verify`. Artifacts land in
`results/<YYYY-MM-DD>/<target>-<runid>/`, and `results/` is gitignored: a measurement
is cited by run directory name, never committed as bulk JSON.

## Gates

`config/gates.json` maps a flat metric (`gpu.min_pcie_width`, `net.mtu_min`,
`sw.skew_count`, `bench.allreduce_busbw_gbps`) to a threshold, a severity
(`block` / `degrade` / `warn`) and a `why` that states the failure being prevented.
Profiles select the set: per role `gpu-node`, `vtep`, `switch`, `dpu-node`, `tenant`; per offer
`oci-frontend` and `amd-instinct`; and `fabric` is every gate at once.

The rule that makes the output trustworthy: **absent is never zero**. A gate over a
metric with no substrate *skips*, and `fab verify --explain-skips` prints the command
that turns the skip into a measurement. A clean report on a machine that was never
measured is a lie, and the tool refuses to write one.

## Software validation matrix

`fab sw` prints the version matrix across the fabric: kernel, GPU driver, CUDA, ROCm,
NCCL/RCCL, nccl-tests, MPI, OFED, NIC firmware, peermem, fabric-manager, IMEX,
container runtime, GDS, linuxptp and the switch NOS, per target.

The gate that earns its keep is `sw.no_version_skew`: a component present on one target
and absent on another, or at a different version, is a fabric finding. Mixed NCCL
versions across ranks, a driver that predates the container's CUDA, an OFED/peermem
pair that silently drops GPUDirect to a copy through host memory — those are the
failures that cost a week, and they are visible in one table.
See [docs/software-matrix.md](docs/software-matrix.md).

## Reference architectures, and where they are enforced

Every threshold in `config/gates.json` asserts something about how silicon and protocols
behave, and that assertion came from somewhere: a vendor reference architecture, an RFC,
a driver's documentation. `config/references.json` is the ledger of that debt — 80
authorities, each bound to the probe, gate, bench, doc and runbook that implements it.

```sh
fab references                       # coverage and gaps, no network
fab references --search vxlan        # one subject: the authorities and the gates behind them
fab references --check               # fetch each source and print a freshness verdict
fab references --out docs/references.md   # regenerate the page
```

Two rules, and they are the rules the gates already run on:

* **A citation is a join.** Every entry names gate ids and file paths. `fab references`
  reports a gap, and exits non-zero, when a bound gate stops existing: a reference list
  must not go on reading as coverage after the code stopped enforcing it. `ci/run_local.sh`
  runs the command for exactly that reason.
* **Absence is never `current`.** Nothing fetched is `unknown`; a fetched source with no
  recorded `version_seen` is `unpinned`. `--check` reads only (one GET per source,
  `--timeout` seconds each, https, nothing written), and a newer document is a review item
  a human records in the corpus — the tool never edits its own baseline.

See [docs/references.md](docs/references.md).

### Vendor reference packs

Three SHA-256-pinned vendor packs, each a snapshot of one vendor's reference architecture
with its own gate profile, equipment census and practice set:

* [`amd/`](amd/README.md) — AMD Instinct MI300X / MI350X scale-out build sheets, 14 equipment
  profiles, `amd-instinct` gate profile
* [`nvidia/`](nvidia/README.md) — NVIDIA HGX 9,000-GPU rail-optimised build sheet (`dc9k-9000`),
  15 NVIDIA authorities, 24 practices, `gpu-node` gate profile
* [`oracle/`](oracle/README.md) — OCI frontend fabric build sheet, 35-row equipment census,
  39 OCI authorities, 40 practices, `oci-frontend` gate profile

## Top to bottom: 9,000 GPUs, GPUaaS and PaaS

`config/designs/dc9k-9000.json` is a design request - 9,000 GPUs on HGX 8-GPU nodes - and
`fab design` inverts it into a build sheet, top to bottom, on a box with no fabric in it.
The arithmetic is the repo's own: a rail-optimised node has eight NICs, one per GPU, so a
leaf set carries `radix / 2` nodes on one rail and spends the other half of its ports
going up.

| layer | quantity | derived from |
|---|---|---|
| Nodes | 1,125 | ceil(9,000 GPUs / 8) |
| Leaf sets | 36 | ceil(nodes / 32) at radix 64 |
| Leaf switches | 288 | 8 rails x 36 leaf sets |
| Spine switches | 144 | 288 leaves x 32 uplinks / radix 64 |
| Server / uplink links | 9,000 / 9,216 | nodes x 8 NICs, leaves x 32 |
| Racks, IT load | 282 racks, 13,500 kW | 4 nodes per rack at 12 kW per node (**assumption**) |

Two tiers at radix 64 stop at 2,048 nodes = 16,384 GPUs, so a 9,000-GPU offer buys about
1.8x headroom and keeps two hops. The sheet prices the standard ladder - 32, 64, 128, 144 -
one row per rung: radix 32 needs a super-spine tier at this size, radix 144 is 10,368 nodes
(82,944 GPUs) on chassis-class gear. Every kW figure is labelled an assumption and names the
census key that replaces it (`gpu.power_limit_w`): a planning number that reads like a
measurement is how a fabric gets built undersized.

The sheet carries the service layers in the industry's terms - **GPUaaS** (bare-metal
8-GPU nodes, MIG partitions, time-boxed pod reservations), **PaaS** (namespace per tenant,
GPU and RDMA device plugins, ResourceQuota, NetworkPolicy), **IaaS** (SR-IOV VFs,
DPU-offloaded datapath) - and each offer's SLA is the list of gates that must be green for
it, so the promise is a number an operator can fail. See
[docs/dc9k-9000.md](docs/dc9k-9000.md).

```sh
fab design --gpus 9000                     # the sheet, on any box
fab design --gpus 9000 --out docs/dc9k-9000.md
fab practices                              # practice -> authority -> gate
fab practices --search tenant              # by subject, by lingo, by gate id
```

## Fleet telemetry: 300,000 machines into a GPU pod

`config/fleet_telemetry.json` (`fade-fabric.telemetry.v1`) is the signal contract a
parts-and-service question needs: 53 signals over six domains — asset, condition,
operation, maintenance, inventory, commercial — each with cadence, payload bytes, a
retention tier and the model it feeds. `fab fleet` multiplies it out: **383,332,905
events/day** (4,437/s), **78.6 GiB/day** raw, **10.9 TiB retained** (hot 6.4 TiB, warm
3.9 TiB, cold 541.6 GiB) and 6.2 TiB/year in the lake at 4.5x compression. The feature
store is a unit-day grain: 300,000 rows/day × 636 features (53 signals × 12 engineered
expansions) = 1.4 GiB/day, next to a 2,016 × 40 sequence tensor — 90.1 GiB across the
fleet — which is what the survival and early-warning models read. The GPU count is
derived, not asserted: 0.7B parameters over 72B tokens at 32% of 700 TFLOP/s is **375
GPU-hours per retrain**; six retrains, quarterly backtests, the sequence-embedding
refresh and inference scoring are **15,069 GPU-h/month**, which over 453 usable hours
per GPU at 62% scheduler utilisation is 33.29 GPUs, and with 35% headroom rounded to a
node is **48 GPUs** — a 24–128 pod range, not a fabric.
`fab design --designs config/designs/fleet-analytics.json` puts that pod on the fabric:
6 nodes, 4 leaves, 2 spines, 3 racks, 72 kW IT. The same survival arithmetic stocks
**7 depots** (6.10 parts per unit-year across 8 families, reorder points 15,643–24,113,
fill rate bought 99.67–99.78%) and prices **15 cohorts** on premium against willingness
to pay: 118,000 units `sell` (≤ 0.67, $426.5M of annual premium at full attach), 25,000
`monitor` (0.92–0.97), 36,000 `decline` (≥ 1.05) — the cohort where selling the cover
is buying losses. Every planning figure names the measurement that replaces it
(`gpu.power_limit_w`, `tenancy.queue_depth`); a missing assumption is refused, never
defaulted.

```sh
fab fleet                                       # contract -> volume -> pod -> depots -> cohorts
fab fleet --out docs/fleet-telemetry.md         # the page the generator writes
fab fleet --json                                # the payload, for a model brief
fab design --designs config/designs/fleet-analytics.json   # the pod's fabric sheet
```

## Best practices, and what can fail them

`config/best_practices.json` states 95 practices in the industry's vocabulary
(rail-optimised wiring, 1:1 bisection, RoCEv2 with PFC/ECN, EVPN type-2 anycast gateway,
VRF per tenant with RT isolation, DSCP-marked HTB shaping, two witness runs within 15% per
RFC 2544, kW-per-rack and DLC thresholds, Xid/throttle soak accounting) and binds each to
an authority in `config/references.json` **and** to the gate, bench, probe, doc or runbook
that can fail it. Status per practice is `enforced`, `bench-only`, `documented` or
`unenforced`: a practice that binds to nothing is a slogan, so `fab practices` exits
non-zero and `ci/run_local.sh` runs it. 91 of 95 are gate-enforced today - see
[docs/best-practices.md](docs/best-practices.md).

## Benchmarks: every collective, every size, per version

`fab bench --bench nccl` runs every collective `nccl-tests`/`rccl-tests` ships —
all_reduce, all_gather, alltoall, alltoallv, broadcast, reduce, reduce_scatter,
gather, scatter, sendrecv — over a size sweep, records the version of everything that
produced the number (NCCL/RCCL, driver, CUDA/ROCm, the test binary, MPI), and reports
peak busbw per op. `--matrix` adds the `NCCL_ALGO` × `NCCL_PROTO` grid for all_reduce,
so Ring/Tree and LL128/Simple are compared on the same fabric in the same run.

Two rules: a number is read from the tool's own columns (never computed here), and a
GPU that is serving someone else's job is refused (exit 3) until the operator says
otherwise with `--i-know-load-is-shared`. A PCIe-only node that clears 100 GB/s on
all_reduce is being measured wrong, which is why the floor is a gate and not a comment.
See [docs/collectives.md](docs/collectives.md) and [docs/sizing-limits.md](docs/sizing-limits.md).

### Opt-in upstream test setup (on each target)

Build-only helper; never called by `fab probe`, `fab bench`, or package installation.
Prerequisites: Python >= 3.10 (stdlib only), Git, GNU Make, a C++ compiler, and
already-provisioned CUDA + NCCL or ROCm + RCCL development headers/libraries.
MPI builds also need an existing MPI development prefix. No sudo, dependency installation,
GPU discovery, or benchmark execution is performed.

Choose and review a **full upstream 40-hex commit SHA**; there is no default revision,
and branches, tags and abbreviated SHAs are rejected. Building executes the selected
upstream Makefiles: use trusted revisions compatible with your installed stack.
Only `--fetch` on a missing source directory allows network access.

```sh
# Run from the fade-fabric checkout; set these to reviewed upstream commit SHAs first.
: "${NCCL_TESTS_REV:?set a full NVIDIA/nccl-tests commit SHA}"
CUDA_ARCHS=120 python3 scripts/build_tests.py nccl \
  --revision "$NCCL_TESTS_REV" --fetch \
  --cuda-home /usr/local/cuda --nccl-home /usr --jobs 4
export FABRIC_NCCL_TESTS_DIR="$PWD/third_party/nccl-tests/build"

# Alternative AMD target (no CUDA required).
: "${RCCL_TESTS_REV:?set a full ROCm/rccl-tests commit SHA}"
python3 scripts/build_tests.py rccl \
  --revision "$RCCL_TESTS_REV" --fetch \
  --rocm-path /opt/rocm --gpu-targets gfx942 --jobs 4
export FABRIC_RCCL_TESTS_DIR="$PWD/third_party/rccl-tests/build"
```

| option | contract |
|---|---|
| `--source-dir PATH` | default `third_party/nccl-tests` or `third_party/rccl-tests`, relative to cwd |
| `--cuda-home`, `--nccl-home` | NCCL prefixes; defaults `/usr/local/cuda`, `/usr` |
| `--cuda-archs LIST` / `CUDA_ARCHS` | required explicitly for NCCL; CLI overrides env; space/comma-separated, e.g. `120` or `80,90` |
| `--rocm-path`, `--rccl-home` | ROCm prefix defaults `/opt/rocm`; RCCL prefix defaults to that ROCm prefix |
| `--gpu-targets LIST` | required for RCCL; space/comma-separated `gfx` targets, e.g. `gfx90a,gfx942` |
| `--mpi 0\|1`, `--mpi-home PATH` | default `0`; `1` requires an explicit MPI prefix; does not run `mpirun` |
| `--jobs N` | positive parallel build limit; default `1` |

**sm_120 / GB202 requires `CUDA_ARCHS=120`** (or `--cuda-archs 120`) and a toolkit
supporting sm_120 (CUDA >= 12.8). The helper translates this into upstream
`NVCC_GENCODE=-gencode=arch=compute_120,code=sm_120`; setting `CUDA_ARCHS` alone on
upstream `make` is not sufficient. RCCL uses Makefile `GPU_TARGETS`, not GPU autodetection.
See upstream [NCCL build variables](https://github.com/NVIDIA/nccl-tests/blob/master/src/common.mk)
and [RCCL build variables](https://github.com/ROCm/rccl-tests/blob/develop/src/Makefile).

Rerun the same command without `--fetch`: existing checkouts never fetch or switch revisions.
The helper requires the exact origin URL and HEAD, a standalone checkout, and clean tracked,
untracked and ignored source files (only ignored `build/` output is allowed). Symlinked
source/build paths are refused; paths must use only letters, digits and `_./+-` because
upstream recipes do not quote paths. Rebuilds use `make -B` to avoid stale architecture/MPI
objects. Nothing is reset, cleaned, deleted or installed. Failures exit nonzero and leave
partial directories intact for inspection; use a new directory for a changed revision
or an interrupted fetch. Do not run concurrent builds into the same directory.

The printed `FABRIC_NCCL_TESTS_DIR` / `FABRIC_RCCL_TESTS_DIR` values point directly to
the binaries, not the source root. Export the appropriate variable in the environment
where the bench script runs (on the target for SSH runs). Existing discovery also searches
`./third_party/{nccl,rccl}-tests/build` relative to the target working directory and system
binary paths; setup does not change discovery or benchmark behavior.

## Switches

Vendor commands live in `config/nos_templates.json` (Arista EOS, Cisco NX-OS and IOS-XR,
SONiC, Epic/Accelink EPZG, FRR-only Linux VTEPs, Juniper Junos over netconf). A vendor
with no template is a hard failure, not a silent empty capture, and the sections a NOS
box cannot produce (`pci`, `gpu`) are declared, so their gates skip.
See [docs/nos-matrix.md](docs/nos-matrix.md).

## Model handoff

`fab agent --phase verify` hands the run to a model with the failing gates, the observed
numbers and the thresholds in the brief, and records the exchange in the run directory.
`--backend omp` runs the local `omp -p` CLI; `--backend basalt` posts to an
OpenAI-compatible HTTP endpoint, given by `--url` or the `FABRIC_BASALT_URL` environment
variable. The handoff is read-only: the prompt asks for machine-readable triage — gate,
cause, next read-only command, whether it mutates — and nothing in the tool executes the
answer or mutates the run state.

## Docs

| doc | content |
|---|---|
| [docs/hardware-matrix.md](docs/hardware-matrix.md) | NVIDIA and AMD fabric parts, NICs, switch silicon, standards in force |
| [docs/sizing-limits.md](docs/sizing-limits.md) | radix math, PCIe ceilings, optics/reach, power and cooling, collective crossover |
| [docs/layouts/](docs/layouts/) | the physical layout of both vendor planes: rack, row, cabling, tiers, failure domains |
| [docs/software-matrix.md](docs/software-matrix.md) | the component list, version skew, what breaks |
| [docs/collectives.md](docs/collectives.md) | every collective, size sweeps, algo × proto, reading the matrix |
| [docs/overlay.md](docs/overlay.md) · [docs/multitenant.md](docs/multitenant.md) | VXLAN/EVPN model, tenant isolation |
| [docs/dpu-matrix.md](docs/dpu-matrix.md) · [docs/nos-matrix.md](docs/nos-matrix.md) | DPU offload, vendor command coverage |
| [docs/references.md](docs/references.md) | the external authorities, and the gate that enforces each |
| [docs/best-practices.md](docs/best-practices.md) | the practice catalog: practice, authority, the gate that fails it |
| [docs/dc9k-9000.md](docs/dc9k-9000.md) | the 9,000-GPU build sheet, GPUaaS and PaaS, top to bottom |
| [docs/fleet-telemetry.md](docs/fleet-telemetry.md) | the 300,000-machine signal contract, its volume, the pod it justifies, depots and cohort verdicts |
| [docs/fleet-analytics.md](docs/fleet-analytics.md) | the fleet-analytics pod: 48 GPUs, rails, tenants, power, top to bottom |
| [docs/runbooks/](docs/runbooks/) | symptoms, in the order they are checked |
| [CHANGELOG.md](CHANGELOG.md) | what changed, and the measurement, artifact or source behind it |

## Tests

```sh
bash ci/run_local.sh                # the whole CI gate
bash ci/run_local.sh --quick        # the fast gates only
make test                           # go test ./...
make lint                           # go vet ./... and friends
```

`ci/run_local.sh` is the single gate: `.github/workflows/ci.yml` runs the same script, so a
dev box and CI cannot diverge. A tool that is not installed is a **named skip** — the log
prints `SKIP shellcheck: not installed` with the package name — and the exit status is the
worst verdict that was actually earned.

The probe and bench scripts are executed in CI on a runner that has most of their
tools missing: the contract being tested is that they emit one complete JSON document,
with a `skip` and a reason, on a machine that cannot answer most of the questions.

## Versioning and change log

Four kinds of version state, each versioned by the mechanism that fits it (the full table is
in [CHANGELOG.md](CHANGELOG.md)):

| artifact | versioned by |
|---|---|
| `cmd/fab/`, `internal/` | Go module; repo tags, semver; the command surface, the exit-code contract (`0/1/2/3`) and the `--hosts` schema are the API |
| every payload | the `fade-fabric.<name>.vN` suffix inside its own `schema` field: a shape that changed gets a new suffix, never a silent edit |
| `config/gates.json` | one changelog bullet per threshold change, naming the measurement that justified it |
| `config/references.json` | its own `"revision"` integer, bumped in the same commit as the edit, plus per-entry `history` of every `version_seen` pin move |

`results/` is not versioned: a run directory is immutable and is cited by name
(`results/<YYYY-MM-DD>/<target>-<runid>/`), and a baseline is a promoted artifact that
`fab diff` judges drift against. Every changelog bullet names the measurement, artifact or
source behind the change — the same rule the gates run on.

## License

MIT — see [LICENSE](LICENSE).
