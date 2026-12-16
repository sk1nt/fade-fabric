#!/usr/bin/env bash
# Regenerate every derived doc page from the Go control plane: `make gen-docs`.
# The pages under docs/ and the amd/, nvidia/ and oracle/ packs are derived; the
# generators are the `fab` verbs, and this script is the only thing that runs
# them, in order, against one freshly built binary.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

CGO_ENABLED=0 go build -o bin/fab ./cmd/fab

bin/fab references --out docs/references.md
bin/fab practices --out docs/best-practices.md
bin/fab equipment --out docs/oci-equipment.md
bin/fab design --designs config/designs/dc9k-9000.json --out docs/dc9k-9000.md
bin/fab design --designs config/designs/oci-frontend.json --out docs/oci-frontend.md
bin/fab design --designs config/designs/fleet-analytics.json --out docs/fleet-analytics.md
bin/fab fleet --out docs/fleet-telemetry.md
python3 ci/gen_amd.py
python3 ci/gen_pack.py nvidia
python3 ci/gen_pack.py oracle
