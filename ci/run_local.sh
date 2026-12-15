#!/usr/bin/env bash
# shellcheck shell=bash
# The CI gate, runnable on a dev box: `bash ci/run_local.sh`.
#
#   bash ci/run_local.sh           # everything CI runs
#   bash ci/run_local.sh --quick   # the Go gates and the coverage renders only
#
# Two rules, and they are the reason this file exists:
#
#   1. CI and the dev box run the SAME commands. A gate that only exists in
#      .github/workflows/ci.yml is a gate that surprises people at push time.
#   2. A tool that is not installed is a NAMED SKIP, never a silent pass.
#      A box without `shellcheck` prints `SKIP shellcheck: not installed` and
#      the reader knows that gate did not run. The exit status is the worst
#      verdict that was actually earned.
#
# Nothing here writes outside the repo except `results/` (gitignored) and /tmp.

set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

QUICK=false
for arg in "$@"; do
  case "$arg" in
    --quick) QUICK=true ;;
    *)
      printf 'unknown argument %s (expected --quick)\n' "$arg" >&2
      exit 2
      ;;
  esac
done

# The toolchain: the Go tree is the control plane, so go is not optional. No
# go is a failure with the fix in its mouth, not a mystery traceback.
if ! command -v go >/dev/null 2>&1; then
  printf 'no go on PATH: install the toolchain (https://go.dev/dl)\n' >&2
  exit 3
fi

FAILED=0
skipped=()

step() {
  local name="$1"
  shift
  printf '\n=== %s\n' "$name"
  if "$@"; then
    printf 'PASS %s\n' "$name"
  else
    FAILED=1
    printf 'FAIL %s\n' "$name"
  fi
}

skip() { printf 'SKIP %s: %s\n' "$1" "$2"; skipped+=("$1"); }

# --- the Go gates: format, vet, the binary the rest of the gate runs, tests ----
go_tools() {
  set -e
  unformatted="$(gofmt -l cmd internal fabricfs.go)"
  if [ -n "$unformatted" ]; then
    printf 'gofmt -l lists unformatted files:\n%s\n' "$unformatted"
    return 1
  fi
  go vet ./...
  CGO_ENABLED=0 go build -o bin/fab ./cmd/fab
  go test ./...
}
step "go fmt/vet/build/test" go_tools

# --- the shell gates: probes are POSIX sh, benches are bash ----------------------
# Two shells, two dialects: the probes run on boxes we do not control (EOS,
# SONiC, busybox), the benches only run on GPU hosts. Checking both against one
# shell is how a `pipefail` in a probe goes unnoticed until a VTEP refuses to
# parse it. A box without shellcheck prints a named SKIP, never a silent pass.
if command -v shellcheck >/dev/null 2>&1; then
  step "shellcheck probes (sh)" bash -c '
    for f in probes/*.sh; do shellcheck -S warning -s sh "$f"; done'
  step "shellcheck benches (bash)" bash -c '
    for f in benches/*.sh; do shellcheck -S warning -s bash "$f"; done'
else
  skip shellcheck "not installed (apt install shellcheck, dnf install ShellCheck, or brew install shellcheck)"
fi

# --- the markdown gate: the docs are prose-dense (long lines, human tables,
# <details> blocks), so the config disables exactly those three rules and keeps
# the rest; vendored bench builds and local run artifacts are never linted.
if command -v markdownlint-cli2 >/dev/null 2>&1; then
  step "markdownlint" bash -c 'markdownlint-cli2 "**/*.md"'
else
  skip markdownlint "not installed (npm install -g markdownlint-cli2)"
fi

# --- the coverage renders, no network --------------------------------------------
# The reference corpus: every external authority in config/references.json is
# joined to a gate id in config/gates.json and to the probe/bench/doc/runbook
# that enforces it. A renamed gate is a gap and exits 1, so a citation cannot
# keep reading as coverage after the code stopped enforcing it.
step "references coverage" bin/fab references

# The practice catalog: each industry practice in config/best_practices.json
# must resolve to an authority in config/references.json AND to the
# gate/bench/probe/doc that can fail it. A practice nobody can fail is a
# slogan, so a gap exits 1. The page is rendered to /tmp: the gate proves the
# renderer runs, the suite pins what it renders.
step "practices coverage" bin/fab practices --out /tmp/fab-practices.md

# The build sheet: 9,000 GPUs inverts to nodes, rails, leaf sets, tiers,
# tenants and service layers on a box with no fabric in it. Every check inside
# the sheet (non-blocking bisection, tier headroom, stage plan, tenant
# arithmetic) has to pass.
step "design sheet" bin/fab design --gpus 9000 --out /tmp/fab-design-sheet.md

# The fleet answer: the telemetry contract inverts into daily ingest, a GPU
# count from parameters x tokens / MFU, a pod bill of materials, depot reorder
# points and contract cohort verdicts - all arithmetic over config, with no
# fabric and no data in it. Every check inside the sheet has to pass.
step "fleet sizing" bin/fab fleet --out /tmp/fab-fleet.md
step "fleet design sheet" bin/fab design --designs config/designs/fleet-analytics.json \
  --out /tmp/fab-fleet-sheet.md

# --- the lifecycle on this machine ------------------------------------------------
# The runner has no GPU, no RDMA and no EVPN, so `verify` exits non-zero on a
# GPU-node profile: that is the point. The contract is that the phases run, the
# artifacts land, the report renders, and an unmeasured target is reported as
# UNMEASURED, not PASS.
if [ "$QUICK" = false ]; then
  cat > /tmp/fab-ci-hosts.json <<'EOF'
{
  "schema": "fade-fabric.hosts.v1",
  "targets": [
    {
      "name": "runner",
      "host": "localhost",
      "transport": "local",
      "roles": ["gpu-node", "vtep"],
      "fabric": "ci",
      "groups": ["gpu"],
      "expect": {"gpus_expected": 0, "min_pcie_width": 1, "nic_min_speed_mbps": 1000}
    }
  ]
}
EOF
  lifecycle() {
    set -x
    bin/fab --hosts /tmp/fab-ci-hosts.json probe --no-vendors
    bin/fab --hosts /tmp/fab-ci-hosts.json map
    bin/fab --hosts /tmp/fab-ci-hosts.json verify --profile gpu-node --explain-skips \
      | tee /tmp/verify.out
    bin/fab --hosts /tmp/fab-ci-hosts.json sw
    bin/fab --hosts /tmp/fab-ci-hosts.json report --out /tmp/report.md
    set +x
    printf 'report: %s lines; verify verdict line: %s\n' \
      "$(wc -l </tmp/report.md)" \
      "$(grep -o 'gates\[[^]]*\]: [A-Z]*' /tmp/verify.out | head -1 || true)"
    test -s /tmp/report.md &&
      test -s "$(find results -name sw.json | head -1)" &&
      grep -q "gates\[" /tmp/report.md
  }
  step "self-scan lifecycle" lifecycle
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'run_local: FAILED (skipped: %s)\n' "${skipped[*]:-none}"
  exit 1
fi
printf 'run_local: PASSED (skipped: %s)\n' "${skipped[*]:-none}"