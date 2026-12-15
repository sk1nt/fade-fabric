# OCI front-end fabric — one region pod, laid out

The plane this repository can price: 9,000 GPUs on 1,125 bare-metal nodes, sold through the
**front-end** network. Counts are cited from the generated sheet
[../oci-frontend.md](../oci-frontend.md) (request
[../../config/designs/oci-frontend.json](../../config/designs/oci-frontend.json)), whose self-
contained copy is [../../oracle/README.md](../../oracle/README.md). The denser 8-rail sibling at
the same GPU count is [../dc9k-9000.md](../dc9k-9000.md). Shared physics:
[rack-and-cabling.md](rack-and-cabling.md). AMD's counterpart: [amd-instinct.md](amd-instinct.md).

## 1. Two planes in one room, and never one fabric

**published** (the request states it, and the sheet's §8 enforces it): a bare-metal 8-GPU node
carries **8 × 200 Gb/s RoCEv2 NICs on the OCI cluster network** — a separate fabric, with separate
addressing, separate MTU, separate failure model — plus **2 × 100 Gb/s NICs** on the front-end
plane this page lays out.

The layout consequence is physical, not logical: the cluster plane's cabling, its leaf boxes, its
optics and its burn-in never share a tray, a patch field, or a failure domain with the plane
tenants log into. `frontend-plane-separate-from-rdma` is the practice; `node.nic_speed`,
`net.mtu_jumbo` and `bench.min_busbw` are the gates. A tenant's object-storage traffic landing on
the cluster plane is the noisy-neighbour defect with a name
(`object-traffic-off-the-cluster-plane`).

## 2. The rack

| row | value | label |
|---|---|---|
| nodes per rack | 4 | request |
| kW per node | 12 | **assumption**, replaced by a census |
| kW per rack | 48 | **modeled** (4 × 12), and the sheet's `Cooling` row reads `dlc` |
| racks | 282 | sheet: nodes / 4 |
| IT / facility load | 13,500 kW / 17,550 kW | **assumption** per node and PUE |

48 kW per rack is not an air-cooled rack, so the anatomy changes from
[rack-and-cabling.md](rack-and-cabling.md) §2: busbar taps instead of 0U PDUs at that density, a
cold-plate loop with a CDU serving the row, quick-disconnect manifolds with hose lengths that
respect bend radius, and a leaf pair that lives in the rack **because 100G copper reaches it**.
Dense racks also move the fibre: 2 NICs × 4 nodes = 8 exits per rack, one 1U panel, and the row's
trunk count is set by the rail rule, not by the node count.

## 3. Leaf placement, and the counts that come with it

The front-end plane has **2 rails** (2 NICs per node), so a leaf set of 32 nodes needs
**rails × leaf sets** switches. From the sheet's bill of materials: 36 leaf sets, 72 leaf
switches, 36 spines, 2,250 server links, 2,304 uplink links, **9,108 transceivers**.

That is the front-end fabric's defining property and the reason it is cheap: the rail count is 2,
not 8, so the leaf count is 72 for 9,000 GPUs where the 8-rail version of the same sale needs 288
([../dc9k-9000.md](../dc9k-9000.md), same nodes, same racks, 36,432 transceivers). Front-end
optics are ~4× cheaper than the RDMA plane's per GPU, and it is the plane that carries the SLA.

The sheet's mesh row is the honest footnote: 32 of 36 spines per leaf, 89% of pairs, ECMP width
32 — a leaf cannot reach every spine at radix 64, so the construction is a partial mesh and
`topo.leaf_uplink_budget` says so.

## 4. The radix ladder for one sale

The sheet prints the same 9,000 GPUs against every rung, and the layout changes with the box
shape (**modeled**):

| radix | leaves | spines | tier-2 node ceiling | reading |
|---|---|---|---|---|
| 32 | 142 | 71 | 512 | does not fit |
| 64 | 72 | 36 | 2,048 | the chosen rung: 1.8× headroom on nodes |
| 128 | 36 | 18 | 8,192 | half the switches, 102.4 T gear |
| 144 | 32 | 16 | 10,368 | chassis-class: the leaf becomes a rack object |

Radix 144 buys the fewest boxes and the most expensive ones, and it converts the leaf from a
1U pair in a rack to a chassis with its own failure domain
([../sizing-limits.md](../sizing-limits.md)). The 9,000-GPU pod fits at 64 with room; the
decision to buy 128 is a decision about the *next* pod, and about spares, spares bin space, and
which optical generation the ops team stocks.

## 5. Fault domains mapped onto the room

**published** (OCI's region/availability-domain/fault-domain model, the practice
`fabric-ad-failure-domain` and `spread-across-fault-domains` in
[../best-practices.md](../best-practices.md)) meets the plant:

| cloud fault domain | the layout claim |
|---|---|
| region | the backbone and the inter-region path; DRG remote peering is the paper path, the fibre is the real one |
| availability domain | its own building or its own power and cooling plant; a pod does not straddle ADs for a capacity number |
| fault domain inside an AD | spread across rows and pods: `topo.uplink_min`, `topo.two_tier_capacity`, `gpu.count` |
| rack | 4 nodes = 32 GPUs, two power feeds on different busbars |
| leaf | 32 nodes = 256 GPUs; the leaf set is the canary (sheet §11, `canary-leaf-change`) |

Capacity is **per AD per shape** (`capacity-is-per-ad-per-shape`, fails on
`topo.two_tier_capacity`, `gpu.count`): the sheet's node count is a floor plan, and the sale is
only real where the shape is offered with the quota behind it.

## 6. The hybrid edge, physically

**published** (OCI FastConnect resiliency; practices `fastconnect-redundant-circuits`,
`fastconnect-drain-before-change`, `ipsec-active-active-egress`):

- at least two cross-connects per metro, over **different providers and different FastConnect
  locations**, with equal BGP attributes so the CPE load-shares; the cross-connect group's
  minimum-links knob is the degradation signal;
- the physical form of that sentence: two carrier rooms, two building entrances, two risers, two
  patch fields. A single conduit carrying "redundant" circuits is one circuit;
- IPsec active/active per customer gateway with BFD inside the tunnels, so failover is sub-second
  and encryption is the transport, not the plan;
- a change on that edge is drained first — RFC 8326 graceful shutdown, AS-path prepend, the MOP in
  [../runbooks/04-oci-frontend-change.md](../runbooks/04-oci-frontend-change.md) — verified by
  `net.rx_counters_clean` and `evpn.peers_established`.

## 7. Campus and metro optics

The row-to-row path stays MMF (OM4, SR-class, 100-150 m) and single-mode DR-class (500 m).
Between buildings, across a campus, or into a metro cross-connect the reach classes the repo's
optics table carries apply: FR4 / LR8 at 2 km and 10 km, DR at 500 m, SR8 at 100 m
([../sizing-limits.md](../sizing-limits.md)). Beyond that sit the IEEE 802.3 and OIF coherent
classes — ER4 at 40 km, ZR/ZR+ at 80-120 km — **published**, and not in that table, so the module
spec and the fibre availability contract decide. **modeled** consequence: a second building is
not a cable run, it is a plane with a loss budget (§6 of [rack-and-cabling.md](rack-and-cabling.md)),
a fibre availability contract, and a second failure domain whose percentage goes in the
capacity-after-failure table.

## 8. Tenant edges are API objects; the fibre is not

The sheet's cloud-edge sections are the point of a front-end fabric: VCN blueprints per service,
a DRG hub-and-spoke with per-attachment route tables, service gateways and private endpoints, all
of it API-readable (`cloud-constructs-are-api-readable`, fails on `topo.link_discovery`,
`overlay.check_fail_zero`). The layout discipline that follows: **the fabric is inventoried from
the API and verified from the switch CLI**, and a tenant's L2/L3 contract is EVPN type-2/3 with an
anycast gateway, proved by `overlay.anycast_mac_uniform`, `evpn.mac_routes_present`,
`overlay.rt_advertised`, and tenant separation by `tenancy.l2_separation`,
`tenancy.rt_isolation`. Model and mechanics: [../overlay.md](../overlay.md),
[../multitenant.md](../multitenant.md).

## 9. Staging, canary, soak

The sheet stages by leaf set (wave 2 is 256 nodes / 2,048 GPUs, two tenants, the hybrid edges
drained and restored, the canary leaf set proven), because a leaf set is the smallest shape with
every rail lit. A fabric change goes to one canary leaf set, holds, is verified with the same
gates the acceptance run uses, then stages; soak runs on the canary first because the front-end
plane carries live tenant traffic. Rollback is written and rehearsed before the change
(`canary-leaf-change`, `overlay.check_fail_zero`, `sw.no_version_skew`). The operator MOP is
[../runbooks/04-oci-frontend-change.md](../runbooks/04-oci-frontend-change.md), and
[../../oracle/runbook-04-oci-frontend-change.md](../../oracle/runbook-04-oci-frontend-change.md)
is its copy inside the self-contained folder.

## 10. Commands this page assumes

```sh
fab design --designs config/designs/oci-frontend.json
fab --hosts config/hosts.json probe
fab verify --profile oci-frontend --explain-skips
fab equipment
fab references --out docs/references.md
fab report --out /tmp/report.md
```

The `oci-frontend` profile lives in [../../config/gates.json](../../config/gates.json);
`internal/design/packs_test.go` fails when a gate the sheet promises as a service SLA is missing
from that profile, when an authority enforces nothing, or when the MOP names a gate id the gate
file does not define.

## 11. What this page is not

Every count is **modeled** arithmetic over a published shape with a stated power and PUE
assumption; the standards and the cloud constructs are **published**; the dressing-room and
loss-budget readings are **inferred** with their arithmetic shown. Nothing in this repository is
measured on OCI silicon, and no `results/` row exists for this design — the run directory that
would carry one is cited by name, and `results/` is not committed.
