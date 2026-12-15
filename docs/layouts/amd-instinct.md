# AMD Instinct — the scale-out plane, laid out

Counts come from the generated sheets and are cited, never restated as bare numbers:
[../../amd/designs/instinct-scale-out.md](../../amd/designs/instinct-scale-out.md) (2,048 GPUs,
MI300X) and [../../amd/designs/mi350x-scale-out.md](../../amd/designs/mi350x-scale-out.md)
(4,096 GPUs, MI350X). AMD's published networking, sizing and acceptance record is
[../../amd/network.md](../../amd/network.md). Shared physics: [rack-and-cabling.md](rack-and-cabling.md).

## 1. The node

| fact | label |
|---|---|
| 8 GPUs, 8 NICs, one NIC per GPU, 400G per NIC, rail-optimised | **published** (AMD's rail-optimised Instinct cluster guidance, network.md §1) and the request shape in [../../amd/designs/instinct-scale-out.json](../../amd/designs/instinct-scale-out.json) |
| one GPU per PCIe root complex, x16, no NUMA hop on the NIC path | gate, not prose: `topo.gpu_per_root`, `topo.gpu_nic_locality`, `gpu.pcie_width`, `gpu.pcie_gen` |
| 7U 8-GPU platform chassis | **published** vendor platform spec; confirm against the current AMD platform page before quoting it in a design |
| 8 kW per node (MI300X), 10 kW (MI350X) | **assumption** in the request, named as such by the sheet's assumptions row, replaced at census time by the census key `gpu.power_limit_w` — a metric, not a gate: `internal/design/design.go` names it as the key that replaces the assumed kW |
| the 8-GPU baseboard is a direct Infinity Fabric mesh, 7 xGMI links per card | **published**; a `PXMP`/`SYS` entry in the topology matrix means that pair talks through the host, which is what `topo.gpu_xgmi_full_mesh` fails |

## 2. The rack, and the kW that came with it

The two sheets differ **only** in nodes per rack, and the layout follows:

| | MI300X sheet | MI350X sheet |
|---|---|---|
| nodes per rack | 2 | 1 |
| kW per rack | 16 | 10 |
| cooling verdict | `mixed` (rear-door HX) | `air` |
| racks | 128 | 512 |
| frame | 700-800 mm, both-side managers | same, more racks, less dressing per rack |

The causality: **nodes per rack is a power decision the fabric inherits.** Two 8 kW
nodes make 16 kW, which is over the air ceiling in the request, which forces a rear-door HX,
which consumes the rear of the rack, which is where a trunk break-out would have gone — so the
patch fields move to the front and the frame widens. One node per rack keeps air cooling and
doubles the rack count; the fabric count does not move at all.

Per rack, from the rail rule in [rack-and-cabling.md](rack-and-cabling.md): **16 MPO exits, 2 patch
panels (rails 1-4 / rails 5-8), 8 trunks out**, 1U horizontal manager, A/B power in 0U — and **no
leaf switch in the rack**, because rails × leaf sets puts the 8 leaves in the pod cabinet. The
in-rack leaf pair is the 2-rail front-end shape ([oci-frontend.md](oci-frontend.md)), where 100G
copper reaches the NIC.

## 3. Why 8 rails put the leaf in the pod cabinet

A leaf-in-rack (ToR) wins on copper: a 1-3 m DAC saves 8 optics per node and keeps the failure
domain in the rack. With 8 rails that means 8 leaf switches per rack — 16 across two nodes' rack
— which is not a rack, it is a pod pretending to be one. So the AMD layout puts **8 leaves per
leaf set of 32 nodes** in a pod cabinet: a leaf owns one rail across 32 nodes, the rack keeps its
patch fields, and the trunk count per rack is the price (8 trunks). From the sheet: 8 leaf sets
→ 64 leaves = rails × leaf sets; 32 spines; 8,192 transceivers.

The MI300X sheet's mesh row is the honest footnote to read with it: 32 of 32 spines per leaf,
100% of pairs, ECMP width 32 — the 2,048-node build is the *small* case where the mesh is full.
The MI350X sheet, at twice the nodes, prints 32 of 64 spines (50%): the same radix, the same
1:1 ratio, and now a leaf cannot reach every spine. That is the moment the layout changes, and
`topo.leaf_uplink_budget` is the gate that says it in words.

## 4. Two tiers, and the ceiling that ends them

From [../sizing-limits.md](../sizing-limits.md) (same radix at every layer, half the leaf's ports
up, one link per leaf-spine pair, 1:1):

| radix | 2 tiers (`radix²/2`) | 3 tiers (`radix³/8`) |
|---|---|---|
| 32 | 512 nodes | 4,096 |
| 64 | 2,048 | 32,768 |
| 128 | 8,192 | 262,144 |
| 144 | 10,368 | 373,248 |

At 8 GPUs per node, radix 64 caps a two-tier fabric at 16,384 GPUs; the MI350X sheet (4,096 GPUs)
sits at 4.0× headroom, and 2,048 GPUs at 8.0×. Radix 32 fits the MI300X request — the sheet
prints `fit: yes` at 512 nodes — and it pays **128 leaves and 64 spines** for 256 nodes where
radix 64 pays 64 and 32: double the boxes, double the optics, double the trays for the same
fabric. It is the rung that fails outright at scale: the 1,125-node OCI pod prints `fit: no`
there ([../oci-frontend.md](../oci-frontend.md)), and past any 2-tier ceiling the choice is a
super-spine layer or radix-128 gear at tier 2.

And the rule that decides it: **the binding layer is the smallest radix**
([../sizing-limits.md](../sizing-limits.md)). Radix-64 leaves under radix-128 super-spines is a
radix-64 fabric; the 128s are headroom, not capacity.

## 5. Tier 3, and what physically changes

The trigger is node count against `radix²/2`. Crossing it buys a super-spine layer, and
[internal/radix/radix.go](../../internal/radix/radix.go) states the price in words: *33% more layers of
copper and optics, one more failure domain, one more hop of latency*. Physically:

| change | tier 2 | tier 3 |
|---|---|---|
| leaf port split | 32 down / 32 up | 16 down / 16 up, uplinks split across spine planes |
| equipment layer | spine row in the pod | a super-spine row in the equipment room: its own racks, PDU, cooling, trunk terminations |
| reach class | OM4 inside the pod, OS2 to the leaf | single-mode mandatory: FR4 2 km, LR4 10 km, ER4 40 km, ZR/ZR+ for campus |
| cable plant | row trays, pod cabinets | structured cabling: campus → building → floor distributor, risers, conduit fill, ribbon trunks, HD cassettes, documented spares |
| crossings per fibre | 2 panels + 1 trunk | 3-5, so the loss budget needs §6 of [rack-and-cabling.md](rack-and-cabling.md) |
| eBGP per leaf | 32 spine peers | 16 peers per spine plane, plane-aware advertisement |
| blast radius | leaf 32 nodes; spine 1/32 of ECMP | a super-spine is **half a plane**; state capacity-after-failure as a percentage |
| latency | 2 hops | 3 hops, ~1-2 µs round trip, visible in small-message collectives |
| change windows | one leaf set | leaf + super-spine adjacency, so a rollback plan names two layers |

**modeled** at 20,000 GPUs (2,500 8-GPU nodes, 8 rails, radix 64): 2,500 > 2,048, so **79 leaf
sets** and **632 leaf boxes** (rails × sets). The layer count then depends on which convention is
being counted, and the repo keeps the two apart: `clos_plan` ([../../internal/radix/radix.go](../../internal/radix/radix.go))
counts **node-leaf relationships** — leaves = `ceil(2500/32) = 79`, spines = `ceil(79/32) = 3`,
super-spines = `ceil(3/32) = 1`, and a leaf needs 32 uplinks, exactly its budget — while the
sheet's BOM row `leaves x 32 / radix 64` counts **leaf boxes**, which for 632 boxes is 316 spine
switches. Name the convention with the number: the relationship count sizes the pod, the box
count sizes the purchase order, and they differ by the rail count. The competitor is radix-128
gear at tier 2 (8,192-node capacity): one fewer layer, fewer hops, more money per switch.
`topo.uplink_min` is the gate for the production footnote: the arithmetic minimum is one link per
leaf-spine pair, production runs ≥ 2.

## 6. AMD's own cost footnote, read carefully

[../../amd/network.md](../../amd/network.md) §8 records AMD's published sizing arithmetic for
32,000 GPUs on a 1.6T fat-tree:

| item | 400G design | 800G alternative |
|---|---|---|
| leaf switches | 1,000 | — |
| spine switches | 500 | — |
| NIC optics | 32,000 | 64,000 |
| MPO trunks | 128,000 | 256,000 |
| fabric cost | $124M | $93M |

Read the rows, not the slogan: the 800G alternative carries **more** NIC optics and **more** MPO
trunks, and the fabric is **cheaper** — the saving is in the switch layer and the ports, while
the plant grows. So "800G saves cabling" is false as stated; what is true is that optics and
cabling dominate cost and schedule, and the switch-layer saving at 800G outweighs the plant
growth in AMD's own arithmetic. A layout that ignores 128,000-256,000 trunks is a layout that has
not sized trays, risers, cassette labour, or the schedule.

## 7. Radix 144 is a rack, not a box

**published** in this repo's own sizing page: the 115.2 T rung is chassis-class, "so a radix-144
leaf is a rack object with its own failure domain, not a 1U box — the box shape is part of the
radix decision, not a footnote" ([../sizing-limits.md](../sizing-limits.md)). The layout
consequence: the leaf stops being free real estate in a compute rack and becomes a rack of its
own per pod, with its own trunk fan-out, its own PDU and its own failure-domain row in the
capacity-after-failure table. Buying radix buys a layer back; accepting the chassis is the price.

## 8. The scale-up domain is a second plant

**published** (network.md §4): UALoE inside Helios — 72 Instinct MI455X in a single-hop domain,
260 TB/s aggregate, 31 TB HBM4, 18 UALoE stations per GPU spread across separate switch trays so
one tray event does not end the unified domain, run by AMD Fabric Manager and AMD Fabric OS and
partitioned into vPods. **The sheets in `designs/` model the scale-out plane only.**

**inferred, layout consequence:** 18 scale-up ports per GPU is 18 more cables per GPU than the
scale-out plane's one, in a domain that must be single-hop — so the scale-up fabric is a
copper-backplane or short-reach tray problem, physically a cabinet-scale object with its own
thermal and serviceability envelope, and it does not ride on the Clos' trays. A scale-out layout
drawn without a statement about where the scale-up domain lands is a layout with a room missing.

## 9. Ratification, and the floors AMD itself publishes

The ladder is [../../amd/ratification.md](../../amd/ratification.md): census → map → verify →
bench → burn-in → baseline → diff, and the `amd-instinct` profile in
[../../config/gates.json](../../config/gates.json) is the selection it turns.

```sh
fab --hosts config/hosts.json probe --no-vendors
fab --hosts config/hosts.json map
fab verify --profile amd-instinct --explain-skips
fab bench --bench nccl --collectives allreduce,alltoall --sizes 8M,2G
fab burnin --minutes 1440
fab baseline --out baselines/amd-instinct.json
fab diff --baseline baselines/amd-instinct.json
```

AMD's published acceptance floors (network.md §9): per-rail `ib_write_bw` GPU↔NIC
≥ 390 Gbps and NIC↔NIC through the switch ≥ 770 Gbps bidirectional; two-node RCCL all-reduce
≥ 304 GB/s on MI300X and ≥ 350 GB/s on MI350X/MI355X; CVF `PHASE4_RAIL_COUNT=8` with
`PHASE4_BW_THRESHOLD=380 Gbps` per rail; 24-hour burn-in, 100% pass, no thermal throttling, zero
uncorrectable errors. Those are AMD's numbers on AMD's harness; this repo's gates are the ones a
reader can re-run from a run directory.

## 10. What this page is not

Nothing here describes AMD's internal labs, cluster counts, topology, gates, or lab
configuration — that is not public record, and the public product, sizing and acceptance record
is the ceiling. Every GPU count, radix row, kW figure and transceiver count is **modeled**
arithmetic over an AMD-published shape with a stated power assumption; nothing in this repository
is measured on AMD silicon.
