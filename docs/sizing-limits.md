# Sizing limits: where a fabric stops scaling, in numbers

Every number here is arithmetic on a radix, a PCIe width, an optics reach, or a watt. The
point is not to predict the future; it is to know which ceiling a *measured* fabric is
approaching, so a design review argues about a number the box reported instead of a slide.
`fab map` writes the same quantities into `topo.json` (`radix`, `clos`), and the gates named
at the bottom are the machine-readable version of this page.

## Radix and tiers

Radix is fan-out at one stage. `fab` measures it, not the datasheet: `switch_radix` counts
the ports a NOS names, and **the radix that matters is server-facing ports + uplinks** —
planning tiers on the downlink count alone halves the capacity claim, so `radix + uplinks`
is what `clos_plan` uses when the design file stays silent.

A Clos with the same radix at every layer, half of the leaf's ports facing down, one link
per leaf–spine pair, 1:1:

| radix | 2 tiers (`radix²/2`) | 3 tiers (`radix³/8`) |
|---|---|---|
| 32 | 512 nodes | 4,096 |
| 64 | **2,048** | **32,768** |
| 128 | **8,192** | **262,144** |
| 144 | 10,368 | 373,248 |
| 256 | 32,768 | 2,097,152 |

The four rungs a design file prices against are **32, 64, 128, 144**: 25.6 T (32 × 800G),
51.2 T (64 × 800G, the workhorse), 102.4 T (128 × 800G) and 115.2 T (144 × 800G). The last is
chassis-class, so a radix-144 leaf is a rack object with its own failure domain, not a 1U box —
the box shape is part of the radix decision, not a footnote. `config/fabric_design.json` names
the ladder as `radix_options`; each design request names it in `underlay.alternatives` with the
gear it would actually buy, and the build sheet prints one row per rung.

The two decisions that follow from that table, and `clos_plan` states both:

- **past the 2-tier ceiling** the choice is a super-spine layer (a third layer: one more hop,
  one more failure domain, ~33% more switches and optics) or **radix-128 gear at tier 2**
  (fewer hops, more port cost per switch, and the 800G-per-port generation that ships it).
- **the binding layer is the smallest radix.** A tier-3 fabric of radix-64 leafs and spines
  with radix-128 super-spines is limited by 64; the 128s are headroom, not capacity. That is
  `clos.tier3_bound_by`.

The derived rows, from `topo.json` → `clos`:

| field | formula | gate |
|---|---|---|
| `leaves_needed` | `⌈target / (radix/2)⌉` | — |
| `spines_needed` | `⌈leaves / radix⌉` at 2 tiers, `⌈leaves / (radix/2)⌉` at 3 | — |
| `super_spines_needed` | `⌈spines / (radix/2)⌉`, tier ≥ 3 | — |
| `leaf_uplinks_needed` | `spines` (2 tiers), `max(spines, radix/2)` (3) | `topo.leaf_uplink_budget` **block** |
| `leaf_uplink_budget` | `radix / 2` | |
| `nodes_over_tier2` | `target − radix²/2 × oversub` | `topo.two_tier_capacity` warn |
| `tier2_capacity` / `tier3_capacity` | the table above, scaled by `oversubscription` | |

`fab map` prints the whole answer in one line:

```text
64 nodes: 2 tiers at radix 64 (2-tier cap 2048), leaves 128, spines 2, super-spine not needed
```

Without `config/fabric_design.json` (which names `target_nodes`, the radices and the
oversubscription) every tier row is a `skip`, not a fabricated capacity claim: a fabric that
never said how big it is meant to be cannot be told it is too small.

## Oversubscription

`oversubscription = downlinks / uplinks` per leaf (`topo.oversubscription`, max 3 → degrade).
Consequences, in the order they show up:

- 1:1 — a collective that leaves the leaf is not contended; the rail rate is the ceiling.
- 2:1 — the tail of every all-to-all lands on a shared port; `alltoall` is the op that finds
  it, and it is measured (`benches/nccl.sh`).
- 3:1 — the leaf is a statistical multiplexer: average throughput looks fine, p99 does not.
- Above 3:1 — the fabric is a data-centre fabric wearing an AI fabric's name; training on it
  is a storage problem and a tail-latency problem at once.

`topo.uplink_min` (min 2, **block**) exists because a leaf with one uplink is a leaf with one
failure domain, whatever its oversubscription says.

## The node: PCIe is the ceiling, not the NIC

A 400 Gb/s NIC on a Gen5 x8 link has a host-side ceiling of ~252 Gb/s per direction; a 400
Gb/s NIC on a Gen4 x16 has ~252 Gb/s. The rail is only as fast as the pipe behind it.

| link | raw per direction | usable, pinned copies | what it caps |
|---|---|---|---|
| Gen3 x16 | 126 Gb/s (15.75 GB/s) | ~110-120 Gb/s | one 100G NIC |
| Gen4 x16 | 252 Gb/s (31.5 GB/s) | ~200-240 Gb/s | one 200G NIC |
| Gen5 x16 | 504 Gb/s (63 GB/s) | ~250-400 Gb/s | one 400G NIC (the link is not the limit: a 400G port sustains ~370-390 Gb/s) |
| Gen5 x8 | 252 Gb/s | ~200 Gb/s | a 400G NIC with half the pipe: the classic mis-wired box |
| Gen6 x16 | ~968 Gb/s | ~600-800 Gb/s | 800G, with flit-mode overhead |

The gates that keep this honest: `gpu.pcie_width` (min x16), `gpu.pcie_gen`,
`topo.gpu_per_root` (max 4 GPUs per root complex, warn — 8 GPUs behind one complex share one
uplink for host traffic), `topo.gpu_nic_local_affinity` (**block**: every GPU must have a NIC
behind its own PCIe switch, else two GPUs share a rail and the collective's tail is that
shared port), and `bench.pcie_h2d` (`bench.pcie_d2h_gbps` min 20 Gb/s = 2.5 GB/s, the level
of an x2/x4 link or pageable copies; a healthy x16 pinned copy is 200+ Gb/s).

The **8-wire node** is the standard the gates assume: 8 GPUs, 8 NICs, one NIC per GPU behind
the same PCIe switch (PIX/PXB), each NIC on its own leaf rail. `topo.rail_wiring`
(`standard_eight_wire`) fails a 4-wire node on a GPU-node profile: with 4 wires, two GPUs
share a rail and `all_reduce` measures that shared port, not the fabric.

Aggregate node egress is what `fab map` prints (`rails 8/node, 3200 Gb/s/node`): wires ×
per-NIC rate. A `bench.allreduce_busbw` floor in `config/gates.json` is set against *that*
number, not against the NIC's marketing rate: 8 × 400 Gb/s = 3.2 Tb/s of egress, and the
PCIe root complex under it is the real ceiling for anything that touches host memory.

## Optics, reach, and the power they add

Reach decides the wiring plan, and each module is a few watts of rack heat.
Order-of-magnitude table (the standard classes, as specified by IEEE 802.3 / CWDM / IBTA);
verify the exact part with the vendor's own interoperability matrix — `fab` never asserts a
part number, it reads what is plugged in.

| class | media | reach | typical module power |
|---|---|---|---|
| 100G-CWDM4 / PSM4 / LR4 | MMF / SMF | 500 m / 2 km / 10 km | ~3.5 W |
| 200G-FR4 / LR8 | SMF | 2 km / 10 km | ~4-6 W |
| 400G-DR4 | SMF, parallel | 500 m | ~7-9 W |
| 400G-FR4 / LR8 | SMF | 2 km / 10 km | ~8-12 W |
| 400G-SR8 / CR4 (DAC) / AOC | MMF / copper | 100 m / ≤3 m / ≤30 m | ~6 W / ~0 W / ~5 W |
| 800G-DR8 / 2×DR4 | SMF | 500 m | ~18-25 W |
| 800G-DR2++ / 2×FR4 | SMF | 2 km | ~20-25 W |
| 1.6T (2×800G, 200G/lane) | SMF | 500 m-2 km | ~25-30 W |
| IB NDR 400G / XDR 800G (AOC, DAC, optical) | copper ≤5 m, optical to 10 km | as marked | 8-20 W |

Three planning facts fall out of it:

- **copper is the cheap tier and it is short.** Under ~3 m at 400G and ~2 m at 800G, DAC is
  zero-watt, zero-optics-failure-rate in-rack; AEC buys 5-7 m. Every in-network-computing
  claim about "copper everywhere" is a claim about rack depth.
- **a 64-port switch of 800G optics is up to ~1.6 kW of transceiver heat**, on top of the
  switch's own ~1.5-2.5 kW. That is a rack-power and a cooling-capacity line item, not a
  detail.
- **the link-rate generation has to match the SerDes generation.** 100G/lane optics on a
  50G/lane (112G SerDes) switch port does not become 400G; `fab` reads the negotiated speed
  from the box (`node.nic_speed`, `net.mtu_jumbo`, `topo` link speeds), not from the invoice.

## Power and cooling, as measured

| unit | air-cooled reality | liquid reality |
|---|---|---|
| 8-GPU node, 700 W GPU | 10-12 kW: at the edge of what a standard rack cools | 25-40 kW/rack |
| NVL-class rack (72 GPUs, NVLink copper backplane) | not air-coolable | ~120-140 kW/rack, ~20 kW of it optics and switches |
| per 400G NIC | 7-9 W × 8 = ~60 W per node | same, moved to the loop |

The fabric's answer to power is the burn-in, not a spreadsheet: `fab burnin --targets
role:gpu-node --minutes 60 --bench nccl` puts a sustained collective load on the fabric and
samples temperature, throttle reasons, power draw, Xids and bandwidth decay. The gates:
`burnin.temp` (max 90 °C), `burnin.throttle` (**0** events), `burnin.xid` (**0**),
`burnin.duration` (min minutes). A fabric that passes a 60-second benchmark and throttles in
minute nine is a power problem, and it shows up as a slow cluster, not as an error.

## Collective math: what to expect before the first number

For a ring all-reduce over `n` ranks moving `S` bytes per rank, each rank puts
`2(n−1)/n · S` on the wire, so the tool's `busbw` is `algbw × 2(n−1)/n` and the time floor is

```text
t ≈ 2(n−1)/n · S / busbw  +  2(n−1) · t_latency
```

with `busbw` capped by the slowest shared link in the path (see the PCIe table), and
`t_latency` the per-hop floor (order: ~5-10 µs inside a node over NVLink, ~10-20 µs across
one leaf, ~20-40 µs across a spine — measure, do not quote).

| collective | bytes on the wire per rank | what it exposes |
|---|---|---|
| `all_reduce` | `2(n−1)/n · S` | the wire, twice: the hot path |
| `all_gather`, `reduce_scatter`, `alltoall` | `(n−1)/n · S` | per-rail egress; `alltoall` adds `n(n−1)` concurrent flows, which is the radix/ECMP-hash test |
| `broadcast`, `reduce`, `sendrecv` | `S` | fan-out and the aggregate-ingress ceiling |

Three consequences for sizing:

1. `n = 8` inside a node and `n = 64` across leaves are **different fabrics**: the first is
   NVLink-bound (bus bandwidth in the 100s of GB/s), the second rail-bound. A single
   "cluster bandwidth" number is meaningless, which is why the bench sweeps sizes *and* the
   model records the accelerator topology per node.
2. Small messages are latency-bound, so **more radix does not help them**; a protocol change
   does (`--matrix`: `Ring/LL128` vs `Tree/Simple` at the same sizes).
3. `alltoall` at large `n` is the op that finds a hash polarisation, and it is the op most
   likely to be skipped in a rushed acceptance run — `bench.ops_measured` (min 4) is the gate
   that refuses to call a two-op run a measurement.

## The gates, in one table

| gate | op | severity | the ceiling it guards |
|---|---|---|---|
| `topo.two_tier_capacity` | `clos_nodes_over_tier2` max 0 | warn | the radix²/2 ceiling |
| `topo.leaf_uplink_budget` | `clos_leaf_uplinks_fit` min 1 | **block** | the leaf's half-radix uplink budget |
| `topo.oversubscription` | `switch_oversubscription_max` max 3 | degrade | the tail-latency ratio |
| `topo.uplink_min` | `switch_uplink_min` min 2 | **block** | the single-uplink failure domain |
| `topo.gpu_per_root` | `node_gpu_max_per_root_complex` max 4 | warn | the shared host uplink |
| `topo.gpu_nic_local_affinity` | `gpu_nic_local_affinity` min 1 | **block** | the shared rail between two GPUs |
| `topo.rail_wiring` | `standard_eight_wire` min 1 | warn | the 4-wire node |
| `gpu.pcie_width` / `gpu.pcie_gen` | min 16 / min 4 | **block** | the PCIe ceiling behind a NIC |
| `node.nic_speed` | `node.nic_min_speed_mbps` min 25000 | degrade | a NIC that negotiated below its rate |
| `burnin.temp` / `.throttle` / `.xid` | max 90 °C / 0 events / 0 Xids | **block** | power and cooling in practice |
