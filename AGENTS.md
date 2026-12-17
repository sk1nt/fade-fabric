# Repository Guidelines

`fade-fabric` initializes, benchmarks, verifies, maps, burns in, and then administers a
GPU / AI fabric: NCCL/RCCL collectives, PCIe radix, RDMA/GPUDirect, VXLAN/EVPN overlay,
DPU offload, multi-tenancy, and the software versions that make those things work or not.
Public, MIT, a single static Go binary with zero third-party dependencies. Not a service,
not a model repo, not an orchestrator.

Status: implemented and running against a real box (2x RTX 5090, no NVLink, PCIe Gen5 x16,
no RDMA devices). Git repo on `main`, pushed to `github.com/sk1nt/fade-fabric`.

## Standing Engineering Standards

Canonical full list (19 rules): `/home/rwest/projects/AGENTS.md`. This section is a
self-contained pointer so a standalone session enforces every rule without prose bloat.

- **Main objective:** static zero-dependency Go GPU/AI fabric CLI (`fab`: probe, map,
  verify, bench, operate). Not a service, model repo, or orchestrator — flag any
  off-objective request before writing code.
- **Language & pinning:** lead with Go (latest); Python is for training/existing helpers
  only. Go >= 1.26, stdlib only, no third-party modules; Python stdlib helpers only.
  A version pin needs a documented technical reason — never "just because" (e.g.
  `CUDA_ARCHS=120` for sm_120 GB202, SHA-256 vendor packs).
- **Code:** read all relevant code first; clean, compact, non-redundant code is king —
  consolidate/reuse instead of duplicating logic, abstractions, or prose.
- **Fanout & verification:** fan out agents for independent slices (check
  `qwen_pool_status` first, max 4 workers per GPU replica); verification-at-minimum
  posture with intake expected; one 6-way parallel optimization pass per coding task
  (algorithm/complexity, allocations/memory, concurrency/I/O, hot-path tightening,
  code compaction/dedup, startup/dependency overhead) — adopt only empirically
  verified wins with all gates green.
- **Evidence:** empirical evidence only — zero assumptions about repo state, versions,
  running processes, or test outcomes. Fast box: never be lazy or cut corners.
- **Scratch:** `/home/rwest/scratch` is erased every night; never RAM-backed `/tmp`
  or a `.scratch/` dir inside the repo.
- **Dirty repo:** offer to clean up, commit, and push existing work before editing.
- **Parity:** prove running parity (live binary, systemd service, venv), not just unit
  tests — or explicitly state it was not reloaded.
- **Git hygiene:** zero build/cache/tool garbage (`__pycache__/`, `*.pyc`, `target/`,
  `.scratch/`); run Python with `-B` / `PYTHONDONTWRITEBYTECODE=1`.
- **Gates:** honest gates only — never silence lint, weaken thresholds, or fabricate
  `0`/silent passes; every skip names the missing prerequisite.
- **Post-conditions:** verify live (remote SHA after push, test count > 0, health
  endpoints, train-vs-inference wire parity) — never trust a wrapper exit 0 alone.
- **Cleanup:** root-cause fixes over band-aids; delete dead code once zero live
  consumers are empirically proven.
- **Occupancy:** check GPU/pool occupancy (`qwen_pool_status` / `nvidia-smi`) before
  heavy jobs, benchmarks, or model loads.
- **Three strikes:** on the 3rd identical `(tool, refusal class, target)` failure,
  stop and report the verbatim errors.

## Project Overview

Five jobs in order, each writing artifacts under `results/<YYYY-MM-DD>/<target>-<runid>/`:

1. **inventory** (`fab probe`) — every node and switch answers a read-only POSIX sh census:
   GPUs, PCIe tree, NUMA, NICs, PTP, kernel params, limits, drivers, and the
   **software version matrix** (kernel, driver, CUDA/ROCm, NCCL/RCCL, nccl-tests, MPI, OFED,
   NIC firmware, peermem, fabric-manager, IMEX, container runtime, GDS, linuxptp, switch NOS).
2. **map** (`fab map`) — derive the fabric as a graph: `overlay.json` (VNI/VTEP/EVPN),
   `topo.json` (PCIe root-complex radix), `dpu.json`, `tenancy.json`, `sw.json`
   (cross-target version matrix + skew).
3. **verify** (`fab verify`) — flatten metrics, evaluate `config/gates.json`, record a verdict
   per gate with the observed number that produced it.
4. **bench / burnin** (`fab bench --bench nccl`, `fab burnin`) — every collective
   `nccl-tests`/`rccl-tests` ships, over a size sweep, per algo x proto, stamped with the
   versions that produced the number; then a sustained soak with XID/throttle accounting.
5. **operate** (`fab status`, `fab diff --baseline`, `fab report`, `fab agent`) — drift against a
   promoted baseline, markdown report, and a triage handoff to a model with the failing gates
   in the brief.

## Architecture & Data Flow

Collect once, analyse purely, gate on recorded numbers. Nothing invents a measurement.

```text
probes/*.sh --ssh/sh--> facts.json -+-> internal/{overlay,radix,dpu,tenancy,swmatrix,domains}
nos_templates.json --> nos.json -+    |
                                     v
benches/*.sh --> bench/<name>.json --> internal/metrics --> internal/gates --> gates.json / metrics.json
                                     |
              config/gates.json -----+        +--> cmd/fab: report, status, diff, agent
```

- **One binary.** `cmd/fab` is the whole control plane: `go:embed` carries every probe and
  bench, `internal/` carries the derivations, and `CGO_ENABLED=0 go build` produces a static
  binary with no third-party dependencies. Remote execution is the system `ssh`, `sh` and
  `curl` — nothing is installed on targets or switches.
- **Analysis packages are pure** (`internal/overlay`, `internal/radix`, `internal/dpu`,
  `internal/tenancy`, `internal/swmatrix`, `internal/domains`): `Build(...) -> model` +
  checks + a summarize function. A run can be re-gated from its artifacts alone, with no
  silicon in sight.
- **Gates are data.** `config/gates.json` = `{profiles: {role: [gate_id]}, gates: [{id, metric,
  op, value, requires, severity, why}]}`, ops `min|max|eq|ne|truthy|falsy|in|not_in`.
  `requires` names the substrate; a missing substrate **skips** with a reason.
- **`internal/artifact` owns the on-disk contract**: one immutable run directory, a phase
  ledger (`state.json`), and the canonical JSON writer — map-only, sorted keys, 2-space
  indent, `","`/`":"` separators — so every artifact re-writes byte for byte.
- **Absence is never zero.** A value that was not read is `nil` (`*float64` nil, not a
  fabricated `0`), and the matching gate **skips**. A fabricated zero makes "not deployed"
  indistinguishable from "deployed and broken", which is the primary failure mode of this
  repo.

## Key Directories

|Path|Purpose|
|---|---|
|`cmd/fab/`|the Go control plane: argparse-style dispatch, the shared flag set, the usage text, and the 0/1/2/3 exit-code contract|
|`internal/`|the derivations and answers: `artifact`, `spec`, `transports`, `probe`, `collect`, `overlay`, `radix`, `dpu`, `tenancy`, `swmatrix`, `domains`, `metrics`, `gates`, `model`, `references`, `practices`, `design`, `fleet`, `equipment`, `commission`, `agent`, `stackup`, `rebar`, `triage`|
|`probes/*.sh`|`facts.sh` (census incl. `sw` versions), `overlay.sh`, `dpu.sh`, `tenancy.sh` — embedded into the binary|
|`benches/*.sh`|`nccl.sh` (all collectives, sweep, algo x proto matrix), `overlay.sh`, `dpu.sh`, `multitenant.sh` — embedded into the binary|
|`scripts/build_tests.py`|optional standalone helper (Python 3 stdlib) that builds upstream `nccl-tests`/`rccl-tests` on a target|
|`scripts/gen_docs.sh`|regenerates the generated doc pages from the artifacts and configs|
|`Makefile`|`build`, `install`, `test`, `lint`, `check`, `gen-docs` — the developer entry points|
|`config/`|`hosts.json`, `nos_templates.json`, `gates.json`, `overlay_expectations.json`, `references.json` (the external authorities), `fleet_telemetry.json` (the fleet signal contract), `best_practices.json`, `oci-equipment.json`, `designs/` (design requests)|
|`docs/`|hardware/sizing/software/collectives matrices, overlay + multitenant + DPU + NOS docs, fleet telemetry + pod sheets, `runbooks/`|
|`tests/fixtures/`|committed captures and golden run trees the tests replay|
|`ci/`|`run_local.sh` (THE GATE), and the self-scan lifecycle (a runner with no GPU, on purpose)|
|`amd/`|AMD equipment profiles and Instinct scale-out designs — SHA-256-pinned vendor pack|
|`nvidia/`|NVIDIA HGX reference pack: dc9k-9000 build sheet, authorities, practices — SHA-256-pinned vendor pack|
|`oracle/`|OCI frontend fabric snapshot: census, authorities, practices, gate profile — SHA-256-pinned vendor pack|

## Development Commands

```sh
make build                       # CGO_ENABLED=0 go build -o bin/fab ./cmd/fab
make test                        # go test ./...
make check                       # bash ci/run_local.sh — the single gate
make gen-docs                    # regenerate the generated doc pages
go test ./...                    # the test suite directly
go vet ./...                     # the vet gate
bash ci/run_local.sh             # THE GATE: the same script ci.yml runs
bash ci/run_local.sh --quick     # the fast gates only
```

`ci/run_local.sh` is the single gate authority: it runs the Go tests, vet, shellcheck
against the shell each script names (probes POSIX `sh`, benches `bash`), markdownlint, and a full
self-scan lifecycle on the local box;
`.github/workflows/ci.yml` invokes that same script, so a dev box and CI cannot diverge
and there is no gate that only exists at push time. **A tool that is not installed is a
named skip, never a silent pass**: the log prints `SKIP shellcheck: not installed` with the
package name, and the exit status is the worst verdict that was actually earned.

`nccl-tests` is not installed on this host. Building it is a documented step, never
implicit: `CUDA_ARCHS=120 python3 scripts/build_tests.py nccl --revision <sha> --fetch` —
`CUDA_ARCHS=120` is mandatory for the sm_120 (GB202) cards, and an unpinned build reports
a misleading ~0 GB/s.

## Code Conventions & Common Patterns

- **Probes (`probes/*.sh`): POSIX sh, no `set -e`.** Tools are guarded by `has()`/`exists()`;
  a box with no ROCm, no IB and no FRR must still emit **one complete JSON document** with
  every contract key present, `status: ok|skip|fail` and a `reason`. Output per key is capped
  and `truncated` is reported. Probes are read-only: no writes, no module loads, no sysctls.
- **Benches (`benches/*.sh`): `set -euo pipefail`.** Under pipefail a `grep` with no match is
  an exit, and `set -e` then kills the script with **no artifact at all** — every pipeline that
  can end in a no-match `grep` (and every `$( … )` whose first word may be missing, e.g.
  `bridge`, `iperf3`, `python3`) must end in `|| true`. This is a real, observed failure class.
- **Absence is never zero.** A model reports `nil` for a value that was not read
  (`*float64` nil, never a fabricated `0`); metrics carry a `_substrate[name] = false`
  accounting, and the matching gate **skips**. `internal/artifact` writes map-only canonical
  JSON: sorted keys, 2-space indent, `","`/`":"` separators, so a run re-writes byte for
  byte and a payload shape is stable for years.
- **GPU identity is the UUID, never the index** (`--query-gpu=serial` returns `0` on these
  GeForce cards; bus id `0000:11:00.0` is the secondary key). PCIe BDFs are normalised to a
  4-digit domain — `lspci` without `-D` prints `11:00.0`, and grouping by bus makes eight GPUs
  behind one switch look like eight root complexes.
- **Never benchmark shared silicon.** Every bench checks occupancy first and exits 3 (refused)
  until the operator passes `--i-know-load-is-shared`.
- **Bench argv is mapped in one place**: each script understands only the flags that mean
  something for it and refuses unknown ones. `nccl.sh` accepts `--collectives <list>` and
  `--sizes <list>`.
- **Vendor ids are a join key.** A `vendor` in `hosts.json` must be a key of
  `nos_templates.json` (`eos`, `nxos`, `iosxr`, `sonic`, `epzg`, `frr_only`,
  `juniper_junos`); a vendor with no template silently collects a switch with no captures,
  and the test suite fails the mismatch.
- **Change control is explicit.** Any behaviour change gets one bullet under `[Unreleased]` in
  `CHANGELOG.md`, naming the measurement, artifact or source behind it. Payload shapes change
  by their `fade-fabric.<name>.vN` suffix, never by silently editing a committed artifact.
  `config/references.json` bumps its own `"revision"` in the same commit an edit lands, and
  every `version_seen` pin move appends a record to that entry's `history`;
  `fab references` prints the revision, refuses a corpus without one, and reports a bound
  gate id that stopped existing as a gap that exits 1.
- **Go**: `>= 1.26`, stdlib only, `gofmt`-clean, `go vet ./...` clean. Long one-line
  `record(...)` calls in the collect path are the house style: keep the ledger call on one line.

## Important Files

|File|Role|
|---|---|
|`config/gates.json`|every threshold and severity, and the `why` that states the failure prevented|
|`config/references.json`|the external authorities this repo's thresholds come from, each bound to the probe/gate/bench/doc that enforces it; `"revision"` bumps in the same commit as an edit|
|`config/hosts.json`|the fabric: name, host, transport, roles, fabric, vendor, per-target `expect`; ships a `local-node` target so the lifecycle runs on the box itself|
|`config/nos_templates.json`|per-vendor commands, pager style, and the sections a NOS box cannot produce|
|`config/overlay_expectations.json`|tenant intent: VRFs, route targets, VNI roles — the isolation contract|
|`cmd/fab/main.go`|the command surface, the shared flag set, and the exit-code contract (`0` ok, `1` incomplete, `2` rejected, `3` error)|
|`internal/artifact/`|the canonical JSON writer and the run-directory contract|
|`ci/run_local.sh`|THE GATE: go test, vet, shellcheck, markdownlint, self-scan lifecycle|
|`Makefile`|`build`, `install`, `test`, `lint`, `check`, `gen-docs`|

## Runtime & Tooling Preferences

- **Go manages everything** (`go 1.26` in `go.mod`, stdlib only). No `torch`, no `jax`, no
  third-party modules. Python appears only in the optional helpers (`scripts/build_tests.py`,
  `ci/gen_amd.py`, `ci/gen_pack.py`), stdlib-only.
- **Absent on a bare runner**: `rocm-smi`/ROCm (so RCCL is a self-skipping probe and a remote
  path), `nccl-tests`, `perftest`, `nvbandwidth`, `/dev/infiniband`, `hwloc`, `pdsh`,
  `ansible`, `slurm`. Write probes that skip, never probes that assume.
- `/bin/sh` is dash >= 0.5.12 (it has `set -o pipefail`); do not assume that on an old EOS or
  busybox box — probes therefore do not use `pipefail` at all.
- `nccl-tests` without `CUDA_ARCHS=120` reports ~0 GB/s on sm_120.
- `results/`, `third_party/`, `var/`, `config/hosts.local.json` and `cufile.log` (written by
  libgds in the cwd of the GDS probe) are gitignored.

## Testing & QA

- **`go test ./...` over committed captures** (`tests/fixtures/`), pure-function unit tests,
  and one full local lifecycle that runs `probe -> map -> verify -> report` on the runner
  through the `local` transport. No test may need a GPU, a driver, a network, or an SSH target.
- **The probe/bench contract is tested on a machine that cannot answer most questions**:
  rc in `(0, 3)`, stdout is exactly one JSON document, every skip carries a reason.
  Synthetic `nccl-tests`/`nvidia-smi` binaries on `PATH` drive the parser tests, including
  the rccl-tests header layout.
- **Gate arithmetic is tested as data**: the comparator semantics (`min` failing must print
  `observed < threshold`) and the honest-reason rule — a reason states the observed relation,
  never the gate's own verdict.
- **Shell gates**: `shellcheck` per script under the shell it names (probes POSIX `sh`,
  benches `bash`), plus `bash -n` on every script. **Markdown gate**: `markdownlint-cli2`
  over the docs, a named skip when not installed.
- **CI** (`.github/workflows/ci.yml`): the same `ci/run_local.sh` as a dev box — go test,
  vet, shellcheck, markdownlint, then the self-scan lifecycle with
  `test -s` assertions on `report.md` and `sw.json`. `verify` exits non-zero on a GPU-less
  runner by design; the CI contract is that the phases run, artifacts are written, and the
  report renders.
- **Coverage expectation**: the pure derivations (`radix`, `overlay`, `tenancy`, `swmatrix`,
  `metrics`, `gates`) carry the correctness claim. Shell scripts are covered by shellcheck
  plus the executed-in-CI degradation contract, and one live probe run recorded in the PR body.
- **Commit style**: scoped prefix + imperative body, the body naming the measurement that
  justified the change (`gates: add sw.no_version_skew for mixed NCCL across ranks`,
  `benches: guard grep pipelines against pipefail aborts`). One behaviour per commit.

## Known Landmines

- The GPUs are shared with a live model-serving lane; a benchmark during its hours measures
  that lane. Occupancy is checked and the refusal is explicit.
- A `set -o pipefail` bench that meets a no-match `grep`, a missing `bridge`, `iperf3`,
  `python3` or `nccl-tests` binary, exits with **no JSON at all**: guard the pipelines.
- `mpirun --version` prints a pmix help-file error on some hosts while MPI works; `dcgmi`
  answers with no visible `nvhostengine` (socket activation). Neither is an outage.
- `ulimit -l` caps and no RDMA devices: every IB/RoCE gate must skip, not pass.
- `nvidia-smi --query-gpu=serial` -> `0`; index order is not boot-stable. UUIDs only.
