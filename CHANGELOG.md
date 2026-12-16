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

### Changed

- **Deduplication pass over the derivation helpers.** The bloat and dedupe
  audits of 2026-12-16 ranked the duplicated-helper clusters; the top ones
  are consolidated with no behaviour change (full suite and golden
  artifacts green throughout):
  - `internal/pyfmt` gains `ToInt`/`ToFloat`/`Text`/`Clip`/`Tail`; the 23
    numeric-coercion copies, 17 `anyText`/`str` copies and 7 rune-truncation
    sites call them (−436 lines net).
  - new `internal/jsonx` owns `Map`/`List`/`Texts`/`ToAny`/`Str`; the ~42
    `anyMap`/`anyList`/`textList`/`toAny` copies collapse to one home,
    keeping the reflection canonicalisation (−385 lines net).
  - `internal/artifact` gains `Read`/`ReadMap`/`ReadMapOrNil`/`ReadOrNil`/
    `Normalize`; the read/decode boilerplate and the three `normalize`
    copies collapse beside `Decode` (−189 lines net).
- **Dead code removed** (zero callers, verified per symbol):
  `model.pyBoolStr`, `model.minFloat`, `probe.SHA`, `stackup.Phases`,
  `references.toAny` (generic), plus the single-caller wrappers
  `tenancy.sortedStringKeys`/`verdictOf`, `radix.gpuVendor`,
  `transports.quoteJSON`.
- **`gates`: one severity rule.** The non-numeric and measured branches of
  `Evaluate` shared the warn/info severity branch verbatim; both now go
  through `verdictFor`, so the next severity fix cannot hit one only.
- **`radix`: one max-with-default.** `oversubOut` and `aggregateOut` were
  byte-identical; both keys now call `pyMaxDefault`, keeping the int-0-vs-
  0.0 artifact contract in one place.
- **`benches/nccl.sh`:** the final `[ "$STATUS" = ok ] && exit 0 || exit 0`
  had two identical arms; it is `exit 0`.
- **`config/fleet_telemetry.json`:** `cadence_samples_per_day` was read by
  nothing (fleet.go reads `domains`/`cadences`/`retention_*`); removed with
  its test fixture.

- **The rest of the audit, in five more commits.** The lower-ranked findings
  from the same two reports are now done too:
  - new `internal/exitcode` owns the four exit codes and the `Reject` /
    `Accumulate` idioms; all 172 ladder references in `cmd/fab` go through it.
  - `cmd/fab/flags.go`: the exec verb scan and the import bundle-path scan
    were the same loop written twice; both call `firstPositional`.
  - new `internal/testutil` (`WriteJSON`/`MustRead`/`ReadJSON`/`Run`) replaces
    the per-package fixture helpers in `agent`, `stackup` and `cli_local`.
  - `ci/gen_nvidia.py` and `ci/gen_oracle.py` merge into `ci/gen_pack.py
  <nvidia|oracle>`; both snapshots reproduce byte-for-byte and the manifests
  re-pin.
  - new `internal/fsx` (`Exists`/`DirExists`) and `jsonx.MapOr` take the four
    `fileExists`, one `dirExists` and three `orMap` copies;
    `tenancy.pyReprList` and `stackup.Quarantine` inline to `pyfmt.PyRepr`
    and `stackup.Record`; the `swmatrix` test no longer asserts on
    `config/gates.json`'s prose.

## [0.2.1] - 2026-12-16

### Fixed

- **`fab probe --no-vendors` no longer refuses every target.** The startup
  rule that refuses a vendor with no template ran against the empty template
  map `--no-vendors` installs, so probe exited 2 (`rejected`) before reaching
  any host — measured on 2026-12-16 with the shipped `config/hosts.json`
  (7 targets refused; `cmd/fab` suite green after). The rule now runs only
  when vendor captures are on, which is when a silent no-capture switch can
  actually happen.

## [0.2.0] - 2026-12-16

### Fixed

- **`gates`: numeric equality follows Python's `==`.** `equalJSON` compared the
  Python rendering of both sides, so an int threshold (`1`) never equalled a
  float observation (`1.0`) under `eq`/`ne`/`in`/`not_in`; two numbers of the
  same value now compare equal whatever their Go type. Justified by
  `gates.Compare("eq", 2, 2.0)` returning false before the fix.
- **`gates`: a non-numeric observation obeys gate severity.** The `min`/`max`
  "metric is not numeric" branch counted `fail` unconditionally, so a
  `warn`/`info` gate could fail a report it is documented never to fail; it
  now downgrades to `warn` like every other measured failure.
- **`metrics`: `Merge` accumulates the `_substrate` ledger instead of
  overwriting it.** A later document's `_substrate[name]=false` erased an
  earlier `true`, turning a measured substrate into a skip; a substrate is
  now true when any document reports it. Justified by
  `metrics.Merge({_substrate:{gpu:true}}, {_substrate:{gpu:false}})`
  returning `gpu:false` before the fix.
- **`cmd/fab`: `exec import` and flag parsing no longer eat values.** The
  positional-bundle extractor took the first non-`--` token, so
  `fab exec import --into /tmp/imp pkg.tar.gz` read `/tmp/imp` as the bundle;
  `fab --site foo exec status` read `foo` as the subcommand; bool flags ignored
  `--flag=false`; `stackup`/`rebar` accepted valueless trailing flags. All four
  now skip flag values and reject malformed/missing ones (exit 2).
- **`overlay`: JSON numbers decode as the pipeline expects.** `jsonValue` used
  plain `json.Unmarshal`, so every number was `float64`: no BGP peer ever
  counted as established, and the fdb loop panicked on any remote VNI. It now
  decodes with `UseNumber` and normalises integral tokens to `int`;
  `BgpPeers` reads prefix counts through the same path, `evpn_routes` is no
  longer a fabricated zero, `mergeVNI` adds one name per device, and a literal
  `dstport 0` falls back to 4789 as the reference does.
- **`radix`: uplink minimum and node aggregate keep the reference's zeros.**
  `switch_uplink_min` no longer lets a later non-zero value overwrite a switch
  with 0 uplinks, and `node_aggregate_gbps` prints int `0` (not `0.0`) when no
  rail model is ok, matching the Python artifact byte-for-byte.
- **`cmd/fab`: newest-run selection compares by runid, not directory name.**
  A named run (`--run scratch`) sorts after a timestamp runid, so a leftover
  scratch directory hijacked the run that `map`/`verify`/`report` continue and
  the report lost its gates section. `newestRunDir`, `newestRunFor`,
  `newestRunForTarget` and `discoverRuns` now prefer timestamp runids
  (`runIDNewer`); justified by `cmd/fab/runselect_test.go`.

### Added

- **Versioned HLD/LLD documents in `internal/design`.** `BuildHLD`/`RenderHLD`
  and `BuildLLD`/`RenderLLD` derive the high-level design (tiers via
  `radix.ClosPlan`, overlay/tenancy intent from `config/overlay_expectations.json`,
  software matrix from `config/nos_templates.json` + `config/references.json`,
  gate profile summary from `config/gates.json`, assumptions block - refused when
  missing) and the low-level design (per-rack BDF/PCIe placement, NIC/GPU rail
  mapping, config snippets, bench/verify plan with gate ids) from the SSoT. Every
  page carries a `fade-fabric.hld.v1` / `fade-fabric.lld.v1` version header with
  the `config/references.json` revision and a sha256 of the SSoT inputs
  (`LoadSSoT`/`SSoTStamp`); renders are byte-stable, the timestamp is opt-in.
  `fab design --hld` / `--lld` render either page (with `--out`), exiting 2 on
  a missing SSoT file or missing assumptions.
  Justified by `go test ./internal/design` (table-driven: render, header,
  byte-stability, refusal).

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
