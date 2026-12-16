"""Regenerate a reference pack snapshot of a discovery from this repo.

One script, two packs: `python3 ci/gen_pack.py nvidia` rebuilds the `nvidia/`
HGX pack, `python3 ci/gen_pack.py oracle` rebuilds the `oracle/` OCI frontend
pack. Each pack is a self-contained copy of its build-out: the generated build
sheet, the design request behind it, the gate profile resolved to its gate
definitions, the publisher's slice of the authority corpus, and the practices
that cite those authorities — plus, for oracle, the change MOP and the
equipment census. Every file is derived or a byte copy of a committed page,
and `MANIFEST.sha256` pins all of them, so a snapshot that drifted from the
repo is detectable by one command (`cd <snap> && sha256sum -c
MANIFEST.sha256`) instead of by reading it.

The joins are the same joins `fab references`, `fab practices` and `fab
verify` use: an authority belongs to the pack when the publisher filter below
admits it, a practice is in the pack when the authority it cites is, and a
gate is in scope when the pack's profile names it. The rule is stated once,
here, and it is the rule that produced the committed snapshots, so running
this script on that tree reproduces those bytes exactly.

No network, no fabric, nothing installed: the inputs are the config documents
under `config/` and the committed pages under `docs/`. Run it after any
commit that moves one of those, then commit the folder with the repo.
"""

from __future__ import annotations

import hashlib
import json
import pathlib
from typing import Any

ROOT = pathlib.Path(__file__).resolve().parents[1]


class Pack:
    """One reference pack: where it lives, how it joins, what it copies."""

    def __init__(
        self,
        name: str,
        snap: str,
        profile: str,
        publisher: tuple[str, str],
        copies: tuple[tuple[str, str], ...],
        references: str,
        practices: str,
        gate: str,
    ) -> None:
        self.name = name
        self.snap = ROOT / snap
        self.profile = profile
        # (publisher, mode): "contains" matches case-insensitively, "exact"
        # matches the publisher verbatim.
        self.publisher = publisher
        self.copies = copies
        self.references = references
        self.practices = practices
        self.gate = gate
        self.joins = (gate, references, practices, "README.md")
        # The manifest order: the copies, the joins, then the README.
        self.order = tuple(src_name for _, src_name in copies) + self.joins


PACKS: dict[str, Pack] = {
    "nvidia": Pack(
        name="nvidia",
        snap="nvidia",
        profile="gpu-node",
        publisher=("nvidia", "contains"),
        copies=(
            ("docs/dc9k-9000.md", "dc9k-9000.md"),
            ("config/designs/dc9k-9000.json", "dc9k-9000-request.json"),
        ),
        references="references-nvidia.json",
        practices="practices-nvidia.json",
        gate="gate-profile-gpu-node.json",
    ),
    "oracle": Pack(
        name="oracle",
        snap="oracle",
        profile="oci-frontend",
        publisher=("Oracle", "exact"),
        copies=(
            ("docs/oci-frontend.md", "oci-frontend.md"),
            ("config/designs/oci-frontend.json", "oci-frontend-request.json"),
            ("docs/runbooks/04-oci-frontend-change.md", "runbook-04-oci-frontend-change.md"),
            ("config/oci-equipment.json", "oci-equipment.json"),
            ("docs/oci-equipment.md", "oci-equipment.md"),
        ),
        references="references-oci.json",
        practices="practices-oci.json",
        gate="gate-profile-oci-frontend.json",
    ),
}


def load(relpath: str) -> dict[str, Any]:
    """One config document, read from the repo root."""
    return json.loads((ROOT / relpath).read_text())


def dumps(document: dict[str, Any]) -> str:
    """The snapshot's JSON style: two-space indent, trailing newline."""
    return json.dumps(document, indent=2, ensure_ascii=False) + "\n"


def pack_authorities(pack: Pack) -> dict[str, Any]:
    """The pack's slice of the corpus: every authority its publisher admits."""
    corpus = load("config/references.json")
    needle, mode = pack.publisher
    if mode == "contains":
        entries = [e for e in corpus["entries"] if needle in (e.get("publisher") or "").lower()]
    else:
        entries = [e for e in corpus["entries"] if e.get("publisher") == needle]
    return {"revision": corpus["revision"], "count": len(entries), "entries": entries}


def pack_practices(pack: Pack) -> dict[str, Any]:
    """The practices that cite a pack authority, each with its enforcement block."""
    cited = {e["id"] for e in pack_authorities(pack)["entries"]}
    catalog = load("config/best_practices.json")
    entries = [e for e in catalog["entries"] if e["authority"] in cited]
    return {"revision": catalog["revision"], "count": len(entries), "entries": entries}


def gate_profile(pack: Pack) -> dict[str, Any]:
    """The pack's profile joined to the gate definitions it resolves to."""
    gates = load("config/gates.json")
    profile = gates["profiles"][pack.profile]
    by_id = {gate["id"]: gate for gate in gates["gates"]}
    missing = [gate_id for gate_id in profile if gate_id not in by_id]
    if missing:
        raise SystemExit(f"profile {pack.profile} names gates that do not exist: {missing}")
    return {"profile": profile, "gates": [by_id[gate_id] for gate_id in profile]}


def write(pack: Pack, relname: str, text: str) -> pathlib.Path:
    """One snapshot file, written under the snapshot directory."""
    path = pack.snap / relname
    path.write_text(text)
    return path


def manifest(pack: Pack) -> str:
    """`sha256sum` input over every snapshot file, in order, manifest excluded."""
    lines = []
    for name in pack.order:
        digest = hashlib.sha256((pack.snap / name).read_bytes()).hexdigest()
        lines.append(f"{digest}  {name}\n")
    return "".join(lines)


def main(pack: Pack) -> int:
    for source, name in pack.copies:
        text = (ROOT / source).read_text()
        write(pack, name, text)
        print(f"copied {name}: {source} ({len(text.splitlines())} lines)")
    references = pack_authorities(pack)
    write(pack, pack.references, dumps(references))
    print(
        f"wrote {pack.references}: {references['count']} authorities, "
        f"revision {references['revision']}"
    )
    practices = pack_practices(pack)
    write(pack, pack.practices, dumps(practices))
    print(
        f"wrote {pack.practices}: {practices['count']} practices, "
        f"revision {practices['revision']}"
    )
    profile = gate_profile(pack)
    write(pack, pack.gate, dumps(profile))
    print(f"wrote {pack.gate}: {len(profile['profile'])} gate ids resolved")
    missing = [name for name in pack.order if not (pack.snap / name).exists()]
    if missing:
        raise SystemExit(f"snapshot is missing files that the manifest must pin: {missing}")
    (pack.snap / "MANIFEST.sha256").write_text(manifest(pack))
    print(f"wrote MANIFEST.sha256: {len(pack.order)} file(s) pinned")
    return 0


if __name__ == "__main__":
    import sys

    if len(sys.argv) != 2 or sys.argv[1] not in PACKS:
        raise SystemExit(f"usage: gen_pack.py {'|'.join(PACKS)}")
    raise SystemExit(main(PACKS[sys.argv[1]]))