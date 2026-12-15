# Changelog

Notable changes to `fade-fabric` are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); the project adheres to
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## What gets a version, and what gets an entry

Four artifacts carry version state, and each is versioned by the mechanism that suits it.
A change to any of the first three gets one bullet under `[Unreleased]`, in the same commit
as the change:

| artifact | versioned by | why it is versioned that way |
|---|---|---|
| the control plane (`cmd/fab/`, `internal/`) | Go module; repo tags, semver | it is the binary an operator installs; the command surface, the exit-code contract (`0` ok, `1` incomplete, `2` rejected, `3` cannot run) and the `--hosts` schema are the API, so a rename is a major bump |
| the artifact schemas (`fade-fabric.*.vN` in every payload) | the `vN` suffix inside the schema string | a run directory has to be readable years later. A payload whose shape changed gets a new suffix, never a silent edit: `internal/artifact` reads the suffix it was written with |
| `config/gates.json` thresholds | one bullet per threshold change, naming the measurement that justified it | a retuned number is a claim about silicon. "Raise the floor to 90 GB/s" has to be attributable to the run that showed 90 is the right floor |
| `config/references.json` (the authority corpus) | its own `"revision"` integer, bumped in the same commit, plus a bullet here | a citation whose content moved silently is a citation nobody can review. `fab references` prints the revision; each entry's `history` records when a `version_seen` pin moved and why |

`results/` is deliberately not versioned and not committed: a measurement is cited by run
directory name (`results/<YYYY-MM-DD>/<target>-<runid>/`), and a baseline is a **promoted**
artifact (`fab baseline --out baselines/metrics.json`) that `fab diff` judges drift against.
A run directory is immutable once written; re-gating reads the recorded numbers.

Every bullet names the measurement, artifact or source that justified the change. A bullet
that only says "improved" is not a changelog entry, it is marketing.

## [Unreleased]

Nothing yet.

## [0.1.0] - 2026-12-15

Initial public release of `fade-fabric`: a single static Go binary, zero third-party
dependencies, with every probe and bench embedded via `go:embed`.

### Added

- **The `fab` binary.** `CGO_ENABLED=0 go build` produces one static executable: the
  command surface (`probe`, `map`, `verify`, `bench`, `burnin`, `status`, `diff`,
  `report`, `sw`, `baseline`, `references`, `model`, `equipment`, `practices`, `design`,
  `fleet`, `exec`, `domains`, `triage`, `stackup`, `rebar`, `mas-brief`, `agent`,
  `preflight`), the exit-code contract (`0` ok, `1` incomplete, `2` rejected, `3` error),
  and the `--hosts` schema are the API. Remote execution is the system `ssh`, `sh` and
  `curl`; nothing is installed on targets or switches.
- **The full lifecycle.** Inventory (`facts.json`, `nos.json`), derivation
  (`overlay.json`, `topo.json`, `dpu.json`, `tenancy.json`, `sw.json`), gating
  (`metrics.json`, `gates.json` with a verdict and an observed number per gate),
  benchmarking (every NCCL/RCCL collective over a size sweep, per algo x proto, stamped
  with the versions that produced the number), burn-in with XID/throttle accounting, and
  operation (drift against a promoted baseline, markdown reports, and a read-only model
  handoff via `--backend omp` or `--backend basalt`).
- **Gates as data.** `config/gates.json` maps flat metrics to thresholds, severities and
  a `why` per gate; profiles select the set per role and per offer. Absence is never
  zero: a gate over a metric with no substrate skips with a reason, and
  `fab verify --explain-skips` prints the command that turns the skip into a measurement.
- **The authority corpus.** `config/references.json` binds every threshold to an external
  authority and to the probe, gate, bench, doc and runbook that enforces it;
  `fab references` reports coverage and gaps and exits non-zero when a bound gate stops
  existing.
- **The design and fleet answers.** `fab design` inverts a GPU count into a top-to-bottom
  build sheet (nodes, rails, tiers, transceivers, racks, watts); `fab fleet` multiplies
  the signal contract in `config/fleet_telemetry.json` into volumes, a pod size, depots
  and cohort verdicts; `fab practices` joins the practice catalog to its authority and
  the process that fails it.
- **Standalone test-build helper.** `scripts/build_tests.py` (Python 3 stdlib) builds
  upstream `nccl-tests`/`rccl-tests` on a target: mandatory full commit SHA, explicit
  `--fetch` permission, CUDA sm_120 / ROCm GPU-target and MPI build options.
- **The gate.** `ci/run_local.sh` is the single authority — go test, vet, shellcheck per
  shell, markdownlint, and a full self-scan lifecycle on a GPU-less
  runner; `.github/workflows/ci.yml` runs the same script. A tool that is not installed
  is a named skip, never a silent pass.
