#!/usr/bin/env python3
"""Regenerate the `oracle/` snapshot of the OCI frontend discovery from this repo.

`oracle/` is a self-contained copy of the OCI frontend build-out: the generated build
sheet, the design request behind it, the change MOP, the equipment census and its page,
the OCI slice of the authority corpus, the practices that cite those authorities, and the
`oci-frontend` gate profile resolved to its gate definitions. Every file is derived: the
three joins are computed here, the five copies are byte-for-byte the committed pages, and
`MANIFEST.sha256` pins all of them, so a snapshot that drifted from the repo is detectable
by one command (`cd oracle && sha256sum -c MANIFEST.sha256`) instead of by reading it.

The joins are the same joins `fab references`, `fab practices` and `fab verify` use: an
authority is OCI's when its publisher is `Oracle`, a practice is OCI's when the authority
it cites is OCI's, and a gate is in scope when the `oci-frontend` profile names it. The
rule is stated once, here, and it is the rule that produced the committed snapshot, so
running this script on that tree reproduces those bytes exactly.

No network, no fabric, nothing installed: the inputs are `config/references.json`,
`config/best_practices.json`, `config/gates.json`, `config/oci-equipment.json`,
`config/designs/oci-frontend.json` and the committed pages under `docs/`.

Run it after any commit that moves one of those, then commit the folder with the repo.
"""

from __future__ import annotations

import hashlib
import json
import pathlib
from typing import Any

ROOT = pathlib.Path(__file__).resolve().parents[1]
SNAP = ROOT / "oracle"
MANIFEST = SNAP / "MANIFEST.sha256"
PUBLISHER = "Oracle"
PROFILE = "oci-frontend"

# (source in the repo, name inside the snapshot) for every file that is a byte copy.
COPIES: tuple[tuple[str, str], ...] = (
    ("docs/oci-frontend.md", "oci-frontend.md"),
    ("config/designs/oci-frontend.json", "oci-frontend-request.json"),
    ("docs/runbooks/04-oci-frontend-change.md", "runbook-04-oci-frontend-change.md"),
    ("config/oci-equipment.json", "oci-equipment.json"),
    ("docs/oci-equipment.md", "oci-equipment.md"),
)

# The name inside the snapshot for every derived file, then the README that describes them.
JOINS: tuple[str, ...] = (
    "gate-profile-oci-frontend.json",
    "references-oci.json",
    "practices-oci.json",
    "README.md",
)

# The manifest order: the copies, the joins, then the README.
ORDER: tuple[str, ...] = tuple(name for _, name in COPIES) + JOINS


def load(relpath: str) -> dict[str, Any]:
    """One config document, read from the repo root."""
    return json.loads((ROOT / relpath).read_text())


def dumps(document: dict[str, Any]) -> str:
    """The snapshot's JSON style: two-space indent, trailing newline."""
    return json.dumps(document, indent=2, ensure_ascii=False) + "\n"


def oci_authorities() -> dict[str, Any]:
    """The OCI slice of the corpus: every authority whose publisher is Oracle."""
    corpus = load("config/references.json")
    entries = [e for e in corpus["entries"] if e.get("publisher") == PUBLISHER]
    return {"revision": corpus["revision"], "count": len(entries), "entries": entries}


def oci_practices() -> dict[str, Any]:
    """The practices that cite an OCI authority, each with its enforcement block."""
    cited = {e["id"] for e in oci_authorities()["entries"]}
    catalog = load("config/best_practices.json")
    entries = [e for e in catalog["entries"] if e["authority"] in cited]
    return {"revision": catalog["revision"], "count": len(entries), "entries": entries}


def gate_profile() -> dict[str, Any]:
    """The `oci-frontend` profile joined to the gate definitions it resolves to."""
    gates = load("config/gates.json")
    profile = gates["profiles"][PROFILE]
    by_id = {gate["id"]: gate for gate in gates["gates"]}
    missing = [gate_id for gate_id in profile if gate_id not in by_id]
    if missing:
        raise SystemExit(f"profile {PROFILE} names gates that do not exist: {missing}")
    return {"profile": profile, "gates": [by_id[gate_id] for gate_id in profile]}


def write(relname: str, text: str) -> pathlib.Path:
    """One snapshot file, written under the snapshot directory."""
    path = SNAP / relname
    path.write_text(text)
    return path


def manifest() -> str:
    """`sha256sum` input over every snapshot file, in `ORDER`, manifest itself excluded."""
    lines = []
    for name in ORDER:
        digest = hashlib.sha256((SNAP / name).read_bytes()).hexdigest()
        lines.append(f"{digest}  {name}\n")
    return "".join(lines)


def main() -> int:
    for source, name in COPIES:
        text = (ROOT / source).read_text()
        write(name, text)
        print(f"copied {name}: {source} ({len(text.splitlines())} lines)")
    references = oci_authorities()
    write("references-oci.json", dumps(references))
    print(
        f"wrote references-oci.json: {references['count']} authorities, "
        f"revision {references['revision']}"
    )
    practices = oci_practices()
    write("practices-oci.json", dumps(practices))
    print(
        f"wrote practices-oci.json: {practices['count']} practices, "
        f"revision {practices['revision']}"
    )
    profile = gate_profile()
    write("gate-profile-oci-frontend.json", dumps(profile))
    print(f"wrote gate-profile-oci-frontend.json: {len(profile['profile'])} gate ids resolved")
    missing = [name for name in ORDER if not (SNAP / name).exists()]
    if missing:
        raise SystemExit(f"snapshot is missing files that the manifest must pin: {missing}")
    MANIFEST.write_text(manifest())
    print(f"wrote MANIFEST.sha256: {len(ORDER)} file(s) pinned")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
