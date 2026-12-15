# Software matrix: the versions in force, and the skew that looks like a network fault

The failure this matrix exists for is not a broken cable. It is a fabric where rank 3 runs
NCCL 2.26.2 and the rest run 2.28.7, or a GPU node whose driver predates the container's
CUDA runtime, or one leaf whose NIC firmware is one release behind. In a training log all
three appear as a stall, a timeout, or a collective that is slow on one pair only — and
every one of them is invisible to a ping.

So `fab` treats **versions as topology**: `sw.json` is a cross-target artifact, built once
per run, and every target's gates can see it, because a skew only exists *relative to the
other targets in the fabric*.

## The components

Sixteen components are censused (`internal/swmatrix/swmatrix.go:Components`). Eight are required:
a fabric missing one outright is `missing`, and one that has it at two versions is a `skew`.
`linuxptp`, `gds`, `imex` and `fabric_manager` are deployment choices: recorded, judged
against the design, but they do not make a fabric non-uniform by themselves.

| component | required | read from (census key in `sections.sw.data`) | command behind it |
|---|---|---|---|
| `kernel` | yes | `kernel` | `uname -r` |
| `gpu_driver` | yes | `gpu_driver` | `nvidia-smi --query-gpu=driver_version`, `modinfo amdgpu` |
| `cuda` | no | `cuda` | `nvcc --version`, `ls -d /usr/local/cuda-*` |
| `rocm` | no | `rocm` | `ls /opt/rocm/.info/version*`, `rocminfo` |
| `nccl` | yes | `nccl_lib` + `nccl_header` | loader cache for `libnccl.so`/`librccl.so`, `NCCL_{MAJOR,MINOR,PATCH}` from `nccl.h` |
| `nccl_tests` | yes | `nccl_tests` | presence and `--version` of `*_perf` binaries |
| `mpi` | yes | `mpi` | `mpirun --version`, `ompi_info` |
| `ofed` | yes | `ofed` | `ofed_info -s`, `modinfo mlx5_core` |
| `nic_firmware` | yes | `nic_firmware` | `ethtool -i <if>` (`firmware-version`), `/sys/class/infiniband/*/fw_ver` |
| `peermem` | no | `peermem` | `lsmod`, `/sys/kernel/mm/memory_peers` |
| `fabric_manager` | no | `fabric_manager` | `nv-fabricmanager --version`, `systemctl is-active nvidia-fabricmanager` |
| `imex` | no | `imex` | `systemctl is-active nvidia-imex`, `ibv_devices` for the IMEX channel |
| `container_runtime` | yes | `container_runtime` | `docker/podman/containerd/cri-o --version` |
| `gds` | no | `gds` | `gdsctrl`, `/usr/local/cuda/gds` |
| `linuxptp` | no | `linuxptp` | `ptp4l --version`, `pmc --version` |
| `nos` | no | vendor capture `system.version` | the NOS's own version command (`config/nos_templates.json`) |

`python_torch` is also recorded (`torch.__version__`, `torch.version.cuda`, `torch.version.hip`,
`torch.cuda.nccl.version()`). It is not a gate: it is the fastest way to see that the
container's NCCL is not the host's NCCL.

**A version is never invented.** Vendor tools print `N/A`, `none`, `unknown`, `--` for a
missing value; those words are treated as *absent* (`absentWords` in `internal/swmatrix/swmatrix.go`), so a
firmway `N/A` cannot out-vote a real firmware in a skew. A binary that exists but does not
report a version yields `present: true, version: null` — recorded, never guessed.

## Verdicts

| field | meaning |
|---|---|
| `targets[<t>].components` | what this target reported, with `present` and `version` |
| `skew` | a component present at **more than one** version across the fabric |
| `missing` | a component **absent from every** target that reports it (required ones matter most) |
| `uniform` | no skew across the required components |
| `complete` | every component reported by at least one target |
| `checks` | `sw.collective_library`, `sw.driver_present`, `sw.no_version_skew`, `sw.components_collected`, `sw.capability_coverage` |

`complete: false` is not a failure; it is the honest statement that the census has not read
that box. A fabric of 12 targets where 3 report no `nccl` reports `missing`, and the gates
over it **skip** — absence never becomes a pass.

## Metrics and gates

`fab verify` flattens the matrix into `metrics.json` (`sw.*`) and the profile judges it:

| gate | metric | op | severity | a fail means |
|---|---|---|---|---|
| `sw.collective_library` | `sw.nccl_present` | truthy | **block** | no NCCL/RCCL on a GPU node: the collective benchmark cannot run, so nothing about the fabric's speed is knowable |
| `sw.driver_present` | `sw.driver_present` | truthy | warn | no GPU driver: the box is a CPU node wearing a GPU node's role |
| `sw.no_version_skew` | `sw.skew_count` | max 0 | **block** | at least one required component at two versions across the fabric |
| `sw.components_collected` | `sw.component_count` | min 6 | degrade | fewer than six components reported: the census is barely reading this box |

`sw.nccl_version_count`, `sw.nos_version_count`, `sw.missing_count`, `sw.target_count` and
`sw.check_fail_count` are in `metrics.json` for diffing against a baseline (`fab diff`), not
gated by default: a fabric under a staged rollout *should* show two versions, and a human
decides when that is allowed.

## Reading it

```sh
fab probe --targets role:gpu-node          # census, including sections.sw
fab map                                    # writes sw.json for every target in the run
fab sw                                     # the matrix, one artifact per target
fab verify --profile gpu-node              # the gates above
fab verify --explain-skips                 # what to install to turn a skip into a measurement
```

`fab sw` prints, per component, the version distribution and a marker per row:

```text
software matrix: 6 target(s), 16 components, 1 skew, 4 not collected, uniform=false complete=false
 ! nccl            2.28.7 (gpu-01, gpu-02, gpu-03, gpu-04, gpu-06), 2.26.2 (gpu-05)
 . nic_firmware    not collected on any target: the gate over it skips
```

`fab model` carries the skew into the fabric description (`docs/fabric-models.md`): a skew
row is a gap with the component and both versions named, and the `model.software` check
fails so a sign-off cannot miss it.

## What a skew breaks, in the order it is noticed

| skew | symptom in the job | the measurement that shows it |
|---|---|---|
| NCCL across two versions | one rank hangs at init, or `alltoall` is 3× slower on one pair | `sw.skew_count`, and the `--matrix` sweep: the same op at two bus-bandwidths |
| driver older than the container's CUDA | `CUDA error: system not yet initialized`, `ncclSystemError` | `sw.gpu_driver` vs `python_torch.cuda` |
| NIC firmware on one leaf | one rail drops, ECN/PFC counters move on one port only | `sw.nic_firmware`, `net.rx_counters_clean`, `fab dpu` |
| OFED / `mlx5_core` mismatch | RDMA queue-pair setup fails after a driver update, only on one node | `sw.ofed`, `dpu.rdma_links` |
| NOS on one switch | one leaf drops a knob the design claims (ECN, PFC, LAG hash) | `sw.nos_version_count`, `fab map` radix rows |
| `memlock` / limits not raised on one node | `ncclInternalError` on `ibv_reg_mr` for large messages | `net.memlock_raised` |
| container runtime / image digest drift | a collective that passes on five nodes and not the sixth | `sw.container_runtime`, run `pinned` provenance |

## The contract that keeps the census honest

`SWKeys` in `internal/swmatrix/swmatrix.go` is the list of keys `probes/facts.sh` must emit under
`sections.sw.data`. `internal/swmatrix` and `internal/probe` assert both directions: every key
the model reads is emitted by the probe, and the probe's keys are known to the model. A probe that
renames `nic_firmware` to `firmware` fails a test rather than silently turning a component
into `absent` — which is how a version matrix goes quietly blind.
