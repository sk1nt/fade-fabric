# `amd/` — AMD equipment profiles and Instinct designs

The AMD analogue of [`oracle/`](../oracle/README.md). Two things live here: a menu of AMD's
published equipment profiles with the reason AMD gives for each choice over the alternative
(`profiles.json` → `profiles.md`), and two `fade-fabric.design.v1` requests that price the
MI300X and MI350X scale-out planes. Nothing is measured on AMD silicon; every number is either
arithmetic over an AMD-published shape, a stated planning assumption, or a repo gate.

## Files

| file here | what it is |
|---|---|
| `profiles.json` | the equipment registry: 14 profiles over 9 families — AMD's published stance, choose/not-when, the alternative AMD names with its reason, source ids and gate ids |
| `profiles.md` | the generated menu: summary table, one section per profile, and a source registry |
| `designs/instinct-scale-out.json` | `fade-fabric.design.v1` request: 8× MI300X, 8× 400G NICs, two-tier Clos radix 64, 2,048 GPUs |
| `designs/instinct-scale-out.md` | the generated build sheet (BOM, tiers, layers, service gates, staging, checks) |
| `designs/mi350x-scale-out.json` | the MI350X variant: same shape, 4,096 GPUs, higher node power class |
| `designs/mi350x-scale-out.md` | its generated sheet |
| `network.md` | the AMD networking corpus compiled from public AMD networking documentation, blogs, and validated designs: 400G rail wiring, DCQCN/QoS, Pollara 400, Vulcano 800, UALoE/Helios, UEC revisions, the InfiniBand path, Juniper JVD, fabric cost arithmetic, acceptance numbers |
| `sources.md` | every source behind the shapes and the context, plus a number-by-number trace |
| `ratification.md` | how a request becomes a ratified configuration: the census → map → verify → bench → burn-in → baseline → diff ladder, the gate ids the acceptance run must turn, and what the pack deliberately omits |
| `MANIFEST.sha256` | sha256 of every file above, so drift is detectable with `cd amd && sha256sum -c MANIFEST.sha256` |

## Provenance

`designs/*.json` are committed; the sheets and manifest are written by
[`ci/gen_amd.py`](../ci/gen_amd.py). The generator invokes `fab design` and rewrites the
provenance header to name this generator and `amd/designs/<request>.json` — the default
header names `scripts/gen_docs.sh` and `config/designs/`, neither of which is true for this
folder.

`profiles.md` is rendered from `profiles.json` by the same generator; it is not edited by hand.

## Regenerate

```sh
python3 ci/gen_amd.py
cd amd && sha256sum -c MANIFEST.sha256
```

`go test ./internal/design` asserts each sheet is byte-identical to what the generator renders, that
the manifest covers every file, and that a corrupted sheet is detected. A sheet that drifts from the
code fails the suite.

## Honest limits, and one that closed

- **Relative links.** The sheets are rendered by the repo's design renderer, whose internal links
  (`hardware-matrix.md`, `best-practices.md`, `sizing-limits.md`) resolve at `docs/`, not at
  `amd/designs/`. The folder is a snapshot, exactly as `oracle/` is; read the sheets beside
  [`docs/`](../docs/).
- **The gate profile exists.** `config/gates.json` carries `amd-instinct`: 37 gate ids, every one
  an existing row, and no threshold of its own. It is the union of the acceptance contract in
  `ratification.md` §2 and the gate ids `profiles.json` cites, pinned in both directions by
  `go test ./internal/design`.

## Regeneration order

`ci/gen_amd.py` writes the design sheets and the profiles page, then the manifest, then verifies
the manifest and exits non-zero on any drift. It refuses to run with no requests in `designs/`.
