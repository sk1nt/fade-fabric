# Contributing

Thanks for working on `fade-fabric`. This is a small, stdlib-only Go repository: one
static binary, embedded probes and benches, and a gate script that is the single source
of truth for what "green" means.

## Prerequisites

- **Go 1.26+** — the only hard requirement.
- **`shellcheck`** (optional) — the probe and bench gates print a named skip without it.
- **`markdownlint-cli2`** (optional) — the docs gate prints a named skip without it.
- **Python 3** (optional) — only for the helper scripts: `ci/gen_amd.py`,
  `ci/gen_nvidia.py`, `ci/gen_oracle.py`, and `scripts/build_tests.py`. The control
  plane itself never calls Python.

## Workflow

```sh
make build        # CGO_ENABLED=0 go build -o bin/fab ./cmd/fab
make test         # go test ./...
make gen-docs     # regenerate the generated doc pages (when editing configs/renderers)
make check        # bash ci/run_local.sh — the single gate
```

`make check` is what CI runs (`.github/workflows/ci.yml` invokes the same script), so a
change that is green here is green in CI. A tool that is not installed is a **named
skip**, never a silent pass; the exit status is the worst verdict that was actually
earned.

## Conventions

- **Absence is never zero.** A value that was not measured is `nil` (`*float64` nil),
  never a fabricated `0`. A gate over a metric with no substrate skips with a reason.
- **Probes are POSIX `sh` without `set -e`.** Tools are guarded by `has()`/`exists()`;
  a box missing ROCm, IB or FRR must still emit one complete JSON document with
  `status: ok|skip|fail` and a `reason`. Probes are read-only: no writes, no module
  loads, no sysctls.
- **Benches are `bash` with `set -euo pipefail`.** Every pipeline that can end in a
  no-match `grep` (and every `$( … )` whose first word may be missing) must end in
  `|| true`, or the script dies with no artifact at all.
- **Commit messages**: scoped prefix + imperative subject (<= 60 chars), body only when
  the diff does not explain itself, and the body names the measurement that justified
  the change. One behaviour per commit.
- **`CHANGELOG.md`**: every behaviour change gets one bullet under `[Unreleased]`,
  naming the measurement, artifact or source behind it. A bullet that only says
  "improved" is not a changelog entry.
- **`config/references.json`**: when you modify the reference corpus, bump its
  `"revision"` integer in the same commit and append a `history` record for every
  `version_seen` pin move. `fab references` prints the revision and exits non-zero on
  a corpus without one.

## Questions

Open an issue, or cite the run directory (`results/<YYYY-MM-DD>/<target>-<runid>/`)
that shows the behaviour you mean — a measurement is the currency of this repo.
