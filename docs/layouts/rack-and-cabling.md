# Rack and cabling — the physics that belongs to no vendor

Standards, arithmetic and the two vendor pages: [amd-instinct.md](amd-instinct.md),
[oci-frontend.md](oci-frontend.md). The labels **published** / **modeled** / **inferred** are
defined in [README.md](README.md); every claim below carries one, and the arithmetic is shown so
a reader can disagree with the inference rather than the fact.

## 1. The mounting standard, and the frame you actually buy

**published.** The 19-inch rack is an EIA-310 mounting interface, not a width: the name is the
482.6 mm (19.0 in) opening, the rail-mounted panel is 448 mm (17.63 in) wide, and EIA-310-D fixes
the rail opening at 465 mm with holes on 12.7 mm (0.5 in) centres. The unit is 44.45 mm (1.75 in).
ETSI EN 300 1517 keeps the same 482.6 mm mounting plane and fixes a 600 mm frame. Open Compute
Open Rack v2/v3 widens to 21 in (535 mm) and puts power (and in v3, 48 V busbar) in the middle of
the row, which is why a mixed row loses its front patch fields.

The frame **width** is a cable budget, and that is the inference the standard does not make for
you:

| frame | internal dressing room per side | what lives there |
|---|---|---|
| 500 mm ("20-inch" in US speech) | ~10-15 mm | a vertical manager, if the doors close |
| 600 mm (ETSI) | ~60 mm | 90 mm managers on both sides fit only with shallow rails |
| 700-800 mm | 100-150 mm | both-side managers, cable arms, ladder drop-ins |

**inferred, with the arithmetic:** an MPO trunk fibre is ~3 mm jacketed, and the static bend
radius rule is 10× the outer diameter (20× while pulling), so a 2 mm fibre needs a 20-30 mm
radius and a 3 mm trunk needs ~30 mm. 16 jumpers entering one corner of a 500 mm frame, plus
power whips, do not fit inside that radius with a rear-door heat exchanger in the flow path. The
frame width is therefore chosen by **rail count × nodes per rack**, not by aesthetics — which is
what the rail rule in §3 spends.

## 2. Rack anatomy, top to bottom

A rail-optimised GPU rack, in the order a cabling crew installs it (worked example: the AMD
MI300X shape, 2 nodes and 8 rails per node, from
[../../amd/designs/instinct-scale-out.md](../../amd/designs/instinct-scale-out.md)). An 8-rail
rack has **no leaf switch in it**: 8 rails means 8 leaves per leaf set (§4), and they sit in the
pod cabinet, so the rack's U plan is patch fields, nodes, managers and cooling:

| position | what | why it is there |
|---|---|---|
| top 2U | blank panel, or a horizontal manager | the leaves are in the pod cabinet, not the rack: rails × leaf sets |
| next 2U | two 1U front patch panels | one panel per rail **pair**: rails 1-4, rails 5-8 |
| next 1U | horizontal cable manager | the trunk termination dressing loop |
| 7U × 2 | the two GPU nodes | 8 NICs each, 8 MPO exits, one per rail |
| remaining U | blank panels | a hot-aisle rack without blanks is an airflow leak with a name |
| 0U | two vertical PDUs (A/B feed), or busbar taps at ≥20 kW/rack | redundant feeds; busbar above the PDU rating |
| sides | 90 mm vertical managers, both sides | the bend radius of §1 |
| rear | rear-door heat exchanger when the rack kW passes the air ceiling | the cooling verdict in §7 |

Cross-checks that make the drawing real, all of them from the sheet's own rows: 16 kW/rack against
a 15 kW air ceiling gives the sheet's `mixed` cooling verdict; 8 NICs per node means 16 MPO exits
per rack, so **two** patch panels is a rule, not a preference; a node's rail-5 NIC has exactly one
destination — leaf 5 — so the panel position encodes the rail and the label has to match it; and
the leaf count closes the argument: rails × leaf sets is the sheet's 64 leaves for 8 leaf sets, so
no leaf belongs in this rack's top 2U. The in-rack leaf pair is the **2-rail** front-end shape
([oci-frontend.md](oci-frontend.md)), where two 1U leaves per rack are affordable and 100G copper
reaches the NIC.

## 3. The rail rule: patch fields per rail, trunks per rail

**published practice, and the gate that enforces it.** In a rail-optimised fabric each NIC
talks through the switch that owns its rail, so the plant is organised by rail, not by node:

- one patch field per rail pair per rack, never one per node;
- one trunk **per rail** leaving the rack: 8 rails → 8 trunks (8 fibres each for MPO-8, 12 for
  MPO-12), terminating in the pod cabinet on that rail's leaf;
- labelling per the TIA-606-C administration hierarchy, in a form that survives a node swap:
  `<rack>.<rail>.<node>.<port>` on both ends, with the far-end identifier (**published**: TIA-606-C
  requires the far-end identifier; the four-field form above is what makes a diff readable).

`topo.rail_wiring` and `topo.link_discovery` are the gates: a node whose rail-5 NIC lands on leaf
3 is a red row, and a label that reads "node 3, cable 6" cannot be diffed against a model, which
is the same defect wearing a cleaner shirt.

## 4. Where the leaf lives: a copper-reach decision

**modeled, from published reach.** Passive DAC reaches ~2-3 m at 400G and ~2 m at 800G; AEC buys
5-7 m; MMF (OM4, SR-class) 100 m; single-mode DR-class 500 m (all of it from the reach table in
[../sizing-limits.md](../sizing-limits.md)). So:

| leaf placement | jumper from NIC | optics per node | when it wins |
|---|---|---|---|
| in the rack (ToR) | 1-3 m DAC | zero on the node side | ≤ 3 m; saves 8 optics per node and every in-rack failure domain stays in the rack |
| top of the row, in-cabinet | 3-7 m AEC | zero on the node side | a row you can dress once; the leaf shares the row's cooling |
| pod cabinet, mid-row | trunk + cassette | optics on both ends | the rail discipline of §3; a leaf serves 32 nodes, so the leaf stops belonging to a rack |

The 100G front-end plane of an OCI shape (2 NICs per node, 100G) fits the in-rack row cheaply;
the 8-rail 400G plane of an AMD shape does not — 8 leaf switches per rack is not a rack, it is a
pod, so the leaf moves to the pod cabinet and the trunk count is what you pay. Cite the sheets,
not a preference: the AMD sheet's 64 leaf switches serve 8 leaf sets.

## 5. Beyond the row: the structured path

**published** where a standard names it; the fill percentages are planning values.

| element | rule | source class |
|---|---|---|
| hierarchy | equipment room (ER) → building distributor (BD) → floor distributor (FD) → field; horizontal channel 90 m fixed + 10 m work-area | TIA-942, TIA-568 (published) |
| trunk | pre-terminated, 24/48/72/96/144-fibre ribbon, MPO-12 APC cassettes at both ends | vendor + TIA (published) |
| tray fill | plan 40-50% of usable area; a full tray cannot be re-routed without a plant outage | planning practice, BICSI guidance |
| bend radius | 10× OD static, 20× OD installed | published practice |
| spare fibre | document a percentage; an undocumented spare is not a spare | planning practice |
| crossings | consolidate into cassettes: every crossing is an insertion-loss line item (§6) and a dirt surface | arithmetic |
| risers and firestopping | conduit fill, firestop per the code the AHJ enforces, seismic anchorage per ASCE 7 / IBC | published code; the AHJ decides |
| floor loading | a populated GPU rack lands over 1,200 kg; a spine row of 32 64-port switches adds its optics heat to the same floor's cooling plant | modeled from the sheet's kW rows |

## 6. Loss budget: arithmetic, not a shrug

**published** numbers, **modeled** sum. Insertion loss per mated pair: LC 0.5 dB design value
(TIA-568 limits a mated pair to 0.5 dB); MPO 0.75 dB maximum, ~0.35 dB typical (IEC 61755-3-31).
Fibre: OS2 0.35 dB/km at 1310 nm, OM4 ~3.5 dB/km at 850 nm. A 400G-DR4 channel budget is 7.5 dB
(IEEE 802.3, published); FR4/LR4 budgets are tighter, so check the module's own number.

| path | crossings | fibre | modelled loss | against 7.5 dB |
|---|---|---|---|---|
| NIC → in-rack leaf | 0 (DAC) | 3 m copper | 0 | free |
| NIC → rack panel → trunk → pod leaf | 3 mated pairs | 100 m OS2 | 3 × 0.35 + 0.035 ≈ 1.1 dB | 6.4 dB left |
| pod leaf → spine row | 2 mated pairs | 50 m OM4 (SR4) | 0.7 + 0.18 ≈ 0.9 dB | fine |
| super-spine layer, across a campus | 4-5 crossings | 2 km OS2 (FR4) | 1.75 + 0.7 ≈ 2.5 dB | the FR4 budget decides, not this table |

The consequence: **the budget is spent at the panel, not on the plant**, which
is why crews consolidate crossings into cassettes, why 3 m copper beats 3 m optics, and why a
"temporary" patch cord in a trunk route is a gate failure, not housekeeping.

## 7. Rack kilowatts decide the cooling class, and the class decides the room

The build sheets do not invent a cooling verdict: `internal/design/design.go` compares
`nodes_per_rack × per_node_kw` against the request's own `air_ceiling_kw_per_rack` and
`dlc_threshold_kw_per_rack` and prints `air`, `mixed` or `dlc`. The bands below are the practice
those numbers encode (**modeled**):

| kW per rack | class | what the room needs |
|---|---|---|
| ≤ 15 | air | hot/cold aisle, blanking, containment |
| 15-40 | rear-door HX / liquid-assist | a water drop per rack, a condensate path |
| 30-130 | direct liquid cooling | busbar, CDU per rack row, quick-disconnect manifolds, hose lengths with bend radius, TCS/CDU in the door |
| > 130 | immersion or whole-loop | a different building conversation |

**published**, and the line item nobody budgets: a 64-port 800G switch carries up to ~1.6 kW of
transceiver heat on top of its own silicon (the module-power table in
[../sizing-limits.md](../sizing-limits.md)). A spine row of 32 of them is a cooling zone and an
optics-spares budget; it is also the argument for LPO/LRO and for putting the leaves where the
cold air is.

## 8. Failure domains, stated as percentages

Blast radius is stated in fractions of capacity, and each fraction is a gate, not an adjective:

| event | AMD sheet at radix 64 (cite) | OCI sheet at radix 64 (cite) | gate |
|---|---|---|---|
| one leaf dies | 32 nodes = 256 GPUs | 32 nodes = 256 GPUs | `topo.link_discovery`, `topo.uplink_min` |
| one spine dies | 1/32 of ECMP width ≈ 3% of bandwidth, absorbed | 1/36 | `topo.uplink_min`, `topo.oversubscription` |
| one leaf set dies | the smallest shape with **all 8 rails lit**, so the smallest canary that can prove rail symmetry | the same shape with 2 rails | `topo.rail_wiring` |
| the leaf-spine mesh is short | a leaf cannot reach every spine: ECMP is partial and construction is a multi-LAG | 32 of 36 spines per leaf (89%) | `topo.leaf_uplink_budget`, `topo.two_tier_capacity` |
| a rack dies | nodes per rack × 8 GPUs, and the two feeds must not share a PDU | 4 nodes = 32 GPUs | `evpn.peers_established`, `burnin.temp` |

## 9. Commands this page assumes

```sh
fab design --designs config/designs/oci-frontend.json
fab --hosts config/hosts.json map
fab verify --profile oci-frontend --explain-skips
fab sw
fab report --out /tmp/report.md
```

## 10. What this page is not

It is a reading of published standards and public product record, plus arithmetic. It makes no
claim about any vendor's internal lab, cluster count, topology, thresholds, or lab configuration
— see the rule in [README.md](README.md).
