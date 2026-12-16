# `nvidia/` — the HGX reference pack

The NVIDIA analogue of [`amd/`](../amd/README.md) and [`oracle/`](../oracle/README.md). One
thing lives here: the 9,000-GPU HGX build-out, saved as a self-contained snapshot. The
source of truth is the repository (`fade-fabric`, `main`); this folder is regenerable
byte for byte by `python3 ci/gen_pack.py nvidia`, which computes the joins, copies the pages and
writes `MANIFEST.sha256`. The rule that picks the joins is in that script and nowhere else:
an authority is NVIDIA's when its publisher contains `nvidia` (NVIDIA and NVIDIA/Mellanox),
a practice is NVIDIA's when the authority it cites is NVIDIA's, and a gate is in scope when
the `gpu-node` profile names it.

## Files

| file here | source in the repo | what it is |
|---|---|---|
| `dc9k-9000.md` | `docs/dc9k-9000.md` | the generated build sheet, top to bottom |
| `dc9k-9000-request.json` | `config/designs/dc9k-9000.json` | the request the sheet is derived from |
| `gate-profile-gpu-node.json` | `config/gates.json` | the `gpu-node` profile (30 ids: 13 block, 12 degrade, 5 warn) joined to the gate definitions it resolves to |
| `references-nvidia.json` | `config/references.json` | the 15 NVIDIA / NVIDIA-Mellanox authorities (revision 5) |
| `practices-nvidia.json` | `config/best_practices.json` | the 24 practices (revision 4) that cite those authorities, with their enforcement block |
| `MANIFEST.sha256` | - | sha256 of every file above, so drift against the repo is detectable with `cd nvidia && sha256sum -c MANIFEST.sha256` |

## The fabric, in numbers

From `fab design --designs config/designs/dc9k-9000.json` (the same model the page renders):

| item | value |
|---|---|
| GPUs / nodes | 9,000 / 1,125 HGX 8-GPU nodes (8x 400G rail-optimised NICs, one per GPU) |
| fabric | two-tier Clos, radix 64, non-blocking 1:1 |
| leaf sets / leaves / spines | 36 / 288 / 144 |
| server links / uplinks / transceivers | 9,000 / 9,216 / 36,432 |
| racks / IT load | 282 / 13,500 kW (assumption: 12 kW per node) |
| headroom | tier-2 capacity 2,048 nodes = 16,384 GPUs, 1.8x the offer |

The node is the rail-optimised HGX shape: 8 GPUs on one baseboard, 8 NICs, one NIC per GPU
behind the same PCIe switch, so the fabric is 8 rails and every leaf set carries 32 nodes on
one rail. Each leaf reaches 32 of 144 spines with one link per pair, an ECMP width of 32 per
leaf.

Corpus, from `fab references` and `fab practices`:

* 15 authorities over the NVIDIA and NVIDIA/Mellanox publishers (revision 5): the DGX
  SuperPOD reference architecture, GB200 NVL72, Fabric Manager, multi-node NVLink/IMEX, the
  GPU debug guidelines, the NCCL user guide and env reference, nccl-tests, GPUDirect RDMA
  and Storage, Cumulus networking, DOCA, DCGM, the Quantum X800 switch and the
  k8s-rdma-shared-device-plugin.
* 24 practices (revision 4) that cite those authorities: baseline 15, recommended 5,
  advanced 4, over 13 areas including pcie 3, collectives 3, switches 3, rdma 2,
  observability 2 and power-cooling 2.
* 30 gates in the `gpu-node` profile (13 block, 12 degrade, 5 warn), the profile a GPU
  target is verified against.

## Regenerate

```sh
make gen-docs                  # every page, all packs, in order
python3 ci/gen_pack.py nvidia       # this folder, and its manifest
cd nvidia && sha256sum -c MANIFEST.sha256
```

`go test ./internal/design` verifies `MANIFEST.sha256` pins, so the repo copy and this
folder move together.

## Honest limits

Nothing about an HGX cluster is measured from here. This is modeled arithmetic over the
published HGX shapes — the DGX SuperPOD reference architecture and the GB200 NVL72 record —
and every number traces to `config/designs/dc9k-9000.json`, a gate in `config/gates.json`,
or an authority in `config/references.json`. The IT load is a stated assumption (12 kW per
node), not a measurement, and the sheet's own last section is how each layer gets proven on
a real fabric.
