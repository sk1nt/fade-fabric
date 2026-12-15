#!/usr/bin/env python3
"""Regenerate the `nvidia/` reference pack of the HGX discovery from this repo.

`nvidia/` is a self-contained copy of the 9,000-GPU HGX build-out: the generated
build sheet, the design request behind it, the `gpu-node` gate profile resolved
to its gate definitions, the NVIDIA slice of the authority corpus, and the
practices that cite those authorities. Every file is derived or static: the
three joins are computed here, the two copies are byte-for-byte the committed
pages, `README.md` is static, and `MANIFEST.sha256` pins all of them, so a
snapshot that drifted from the repo is detectable by one command
(`cd nvidia && sha256sum -c MANIFEST.sha256`) instead of by reading it.

The joins are the same joins `fab references`, `fab practices` and `fab verify`
use: an authority is NVIDIA's when its publisher contains `nvidia` (NVIDIA and
NVIDIA/Mellanox), a practice is NVIDIA's when the authority it cites is
NVIDIA's, and a gate is in scope when the `gpu-node` profile names it. The rule
is stated once, here, and it is the rule that produced the committed snapshot,
so running this script on that tree reproduces those bytes exactly.

No network, no fabric, nothing installed: the inputs are
`config/references.json`, `config/best_practices.json`, `config/gates.json` and
`config/designs/dc9k-9000.json`, plus the committed page under `docs/`.

Run it after any commit that moves one of those, then commit the folder with
the repo.
"""

from __future__ import annotations

import hashlib
import json
import pathlib
from typing import Any

ROOT = pathlib.Path(__file__).resolve().parents[1]
SNAP = ROOT / "nvidia"
MANIFEST = SNAP / "MANIFEST.sha256"
PROFILE = "gpu-node"

# (source in the repo, name inside the snapshot) for every file that is a byte copy.
COPIES: tuple[tuple[str, str], ...] = (
    ("docs/dc9k-9000.md", "dc9k-9000.md"),
    ("config/designs/dc9k-9000.json", "dc9k-9000-request.json"),
)

# The name inside the snapshot for every derived file, then the README that describes them.
JOINS: tuple[str, ...] = (
    "gate-profile-gpu-node.json",
    "references-nvidia.json",
    "practices-nvidia.json",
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


def nvidia_authorities() -> dict[str, Any]:
    """The NVIDIA slice of the corpus: every authority whose publisher is NVIDIA."""
    corpus = load("config/references.json")
    entries = [e for e in corpus["entries"] if "nvidia" in (e.get("publisher") or "").lower()]
    return {"revision": corpus["revision"], "count": len(entries), "entries": entries}


def nvidia_practices() -> dict[str, Any]:
    """The practices that cite an NVIDIA authority, each with its enforcement block."""
    cited = {e["id"] for e in nvidia_authorities()["entries"]}
    catalog = load("config/best_practices.json")
    entries = [e for e in catalog["entries"] if e["authority"] in cited]
    return {"revision": catalog["revision"], "count": len(entries), "entries": entries}


def gate_profile() -> dict[str, Any]:
    """The `gpu-node` profile joined to the gate definitions it resolves to."""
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
    references = nvidia_authorities()
    write("references-nvidia.json", dumps(references))
    print(
        f"wrote references-nvidia.json: {references['count']} authorities, "
        f"revision {references['revision']}"
    )
    practices = nvidia_practices()
    write("practices-nvidia.json", dumps(practices))
    print(
        f"wrote practices-nvidia.json: {practices['count']} practices, "
        f"revision {practices['revision']}"
    )
    profile = gate_profile()
    write("gate-profile-gpu-node.json", dumps(profile))
    print(f"wrote gate-profile-gpu-node.json: {len(profile['profile'])} gate ids resolved")
    missing = [name for name in ORDER if not (SNAP / name).exists()]
    if missing:
        raise SystemExit(f"snapshot is missing files that the manifest must pin: {missing}")
    MANIFEST.write_text(manifest())
    print(f"wrote MANIFEST.sha256: {len(ORDER)} file(s) pinned")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())