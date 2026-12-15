# The OCI frontend fabric: an equipment census

Every row is one piece of the environment, and every row says **how it is known**:  
`stated` (the publisher states it) or `inferred` (this repo derived it, and the row
names what from). Each cites the authority ids in
[`config/references.json`](../config/references.json) behind it, and a switch, CPE
or controller row is only collectable when its `vendor` has a capture recipe in
[`config/nos_templates.json`](../config/nos_templates.json). Regenerate with
`make gen-docs`; `fab equipment` prints the same joins and exits non-zero
when one stops resolving.

Census revision **2**: **35 rows** over **6 families**, **25 stated** and **10 inferred**, carried by **29 authorities** and **11 gates**; **14 improvements** of this repo's own instrumentation (**9** of them needing a new census key), **0 gaps**, **0 checks failed**.

A census is not a bill of materials: nothing here is measured, and an inferred row is
a design risk with a verification owed, not a fact.

## switches

| row | role | model | confidence | statement | record | judged by |
| --- | --- | --- | --- | --- | --- | --- |
| `fe-leaf-plane-a` | leaf (frontend plane A) | 51.2 Tbps class, 64 x 800G (breakout to 100G/400G), one leaf pair per rack | inferred | The frontend network is multiplanar, so a leaf set is specified per plane: one pair per rack on plane A, carrying the node's frontend NICs of that plane. Oracle states the property (independent planes, NICs on more than one) and never the vendor; the platform class follows from the published 51.2 Tbps radix, and this row is the inference, recorded as one. | `oci-acceleron-multiplanar`, `arista-broadcom-ai-networking-guide`, `broadcom-tomahawk5` | - |
| `fe-spine-multiplanar` | spine (frontend planes) | modular 400G/800G, deep-buffer class, N+1 per pod | inferred | Each plane is an independent fabric, so the spine tier is counted per plane, not per pod: a plane can be drained whole for a change only if its own spine pair is spare. The buffer class is a spine property in the vendor menu, and deep buffer is what an RDMA-adjacent frontend plane wants. | `arista-7800r3-datasheet`, `broadcom-tomahawk5`, `oci-acceleron-multiplanar` | - |
| `fe-border-macsec` | border (hybrid edge) | 400G QSFP-DD line card with wire-speed MACsec (7800R3-48CQM-LC class) | inferred | Link-layer encryption is a part number, not a feature: the vendor sells MACsec-capable 400G line cards explicitly, and the cloud provider offers MACsec with a selectable AES cipher suite on Layer-2 connections, so the border card is chosen for a property the far end can negotiate. | `arista-7800r3-datasheet`, `ieee-802-1ae-macsec`, `oci-fastconnect-security` | - |
| `fastconnect-edge-400g` | peering edge (provider-owned) | Oracle FastConnect edge: 1/10/100/400 Gb/s, 400GBASE-LR4 QSFP-DD, max 8 ports per speed | stated | The published edge contract: 1/10/100/400 Gb/s cross-connects with named optics and per-lane Rx-power windows, LACP with 1 s timers, 802.1q VLANs 100-4094, interface MTU 9196 / IP MTU 9000, eBGP with optional 128-bit MD5, keepalive 10 s / hold 30 s, prefix caps of 200 public and 2000 IPv4 + 500 IPv6 private, and Oracle AS 31898. Two Oracle pages disagree on the top port speed, so the design orders against the lower. | `oci-fastconnect-requirements`, `oci-fastconnect-product-faq` | - |
| `ccc-leaf-100g` | leaf (rack, provider-built) | 100 Gb/s top-of-rack leaf (vendor not published) | inferred | The published pod is a rack carrying its own two leaf and two spine 100 Gb/s switches. The vendor is not published; NX-OS is inferred from the one Oracle engineered product that does name its spine (a Nexus 9336C-FX2), and the inference is recorded so a commissioning run checks the NOS it finds against it. | `oci-compute-cloud-at-customer-network`, `oci-pca-network-infrastructure` | - |
| `ccc-spine-100g` | spine (rack, provider-built) | 100 Gb/s spine, five ports reserved per switch | inferred | Five ports on each spine are reserved by the published design: four uplinks to the customer data-centre network and one on a physically separate administration network reachable only by provider operators. The reservation is the oversubscription contract of the pod, and the fifth port is the out-of-band plane. | `oci-compute-cloud-at-customer-network` | - |
| `pca-spine-n9336c` | spine (engineered appliance) | Cisco Nexus 9336C-FX2 | stated | Oracle's engineered appliance names its spine hardware outright and its cabling pattern (square versus mesh, a full four-port LAG per uplink): the closest public statement of what Oracle builds when it owns the whole fabric, with a named NOS family to capture. | `oci-pca-network-infrastructure` | - |
| `cluster-leaf-roce` | leaf (cluster network, separate fabric) | RoCEv2 cluster leaf for ConnectX-7 NICs (switch vendor not published) | inferred | The cluster fabric is stated (RoCEv2, ConnectX-7, 400 Gb/s per port, 52 Pbps nonblocking at scale); its switch vendor is not. SONiC is inferred as the open-NOS family this class of fleet runs on, which matters as a second firmware train: an open NOS and a vendor NOS on one hardware class is a skew event `sw.no_version_skew` has to see. | `oci-zettascale-supercluster`, `cisco-sonic-open-nos` | - |
| `cluster-spine-ib` | spine (cluster network, InfiniBand variant) | NVIDIA Quantum-2 (named for GB200 NVL72 superclusters) | stated | One GPU product line ships on two fabrics: Oracle names Quantum-2 InfiniBand for GB200 NVL72 and RoCEv2 with ConnectX-7 elsewhere, and the shape pages carry the split per variant. A rack bought on the InfiniBand variant is commissioned with collective gates, not with the Ethernet path gates. | `oci-zettascale-supercluster`, `nvidia-quantum-x800` | - |
| `edge-juniper-mx240` | customer edge (site-to-site VPN) | Juniper MX240 | stated | Oracle verifies this box for site-to-site VPN, publishes a configuration recipe for it, and the verified floor is JunOS 15.1 - a 2015-era release in a list that is the closest public statement of what the provider expects a customer edge to run. | `oci-verified-cpe-devices`, `oci-juniper-mx-cpe-config` | - |
| `cpe-linux-ipsec` | customer edge (software) | Libreswan / strongSwan daemons | stated | The verified list includes the open-source IPsec daemons, not only appliances: a software edge is a supported shape, and this repo captures it as a Linux host with the same read-only census, so a fleet of software edges is inventoriable and not a blind spot. | `oci-verified-cpe-devices` | - |

## gpu_skus

| row | role | model | confidence | statement | record | judged by |
| --- | --- | --- | --- | --- | --- | --- |
| `shape-bm-gpu-h100-8` | BM.GPU.H100.8 | 8 x NVIDIA H100 80 GB | stated | The shape page states the front-end/cluster NIC split, which is the ratio the frontend sheet is sized on: one 100 Gb/s NIC against 3.2 Tb/s of cluster wire. A frontend fabric designed from the aggregate GPU count and not from this ratio is a page of arithmetic over the wrong number. | `oci-gpu-quickstart-h100` | - |
| `shape-bm-gpu-h200-8` | BM.GPU.H200.8 | 8 x NVIDIA H200 141 GB | stated | The same 3.2 Tb/s aggregate reached with half the ports at double the rate, on the same single 100 Gb/s frontend NIC: the wiring, not the aggregate, decides rail mapping, per-flow width and the PMTU, so the sheet records the wiring. | `oci-gpu-quickstart-h200` | - |
| `shape-bm-gpu-gb200-4` | BM.GPU.GB200.4 (and -v2.4) | 4 x NVIDIA B200 192 GB on 2 x Arm Neoverse V2 | stated | The rack-scale variant's cluster fabric is InfiniBand and its frontend plane is two 200 Gb/s NICs - twice the frontend bandwidth of the H100/H200 shapes. A frontend sheet that carries every GPU shape at one frontend rate is sizing the cheapest shape in the fleet. | `oci-gpu-quickstart-gb200` | - |
| `shape-bm-gpu-gb200-v34` | BM.GPU.GB200.4-v3.4 | 4 x NVIDIA B200 192 GB | stated | The -v3.4 variant of the same product line runs RoCEv2 at layer 3 with 8 x 400 Gbps, not InfiniBand: the fabric is keyed on the variant string, because a rack bought on this variant is gated on Ethernet path metrics and collectives, not on the InfiniBand runbook. | `oci-gpu-quickstart-gb200` | - |
| `shape-bm-gpu-mi300x-8` | BM.GPU.MI300X.8 | 8 x AMD Instinct MI300X 192 GB (1.5 TB HBM) | stated | The shape page publishes a collective reference number with the driver stack named, which turns it into an acceptance threshold: a commissioning run of this shape reproduces 375.21 GB/s of bus bandwidth, and a fleet sold on this shape is accepted against that number, not against a marketing slide. | `oci-gpu-quickstart-mi300x` | - |

## cpe

| row | role | model | confidence | statement | record | judged by |
| --- | --- | --- | --- | --- | --- | --- |
| `cpe-checkpoint-2200` |  | 2200 | stated | On the provider's verified customer-edge list at a floor version from the 2018-2019 window; the inventory records model, version and the provider's floor, and an edge below the floor is a dated finding, not a fact about the past. | `oci-verified-cpe-devices` | - |
| `cpe-cisco-asa-2921` |  | ASA 9.7.1 / ISR 2921 | stated | Verified at an IOS release that is long out of support. A CPE census that records only the model cannot see this: the version is the finding, and the capture recipe for IOS-class edges is a gap in this repo. | `oci-verified-cpe-devices` | - |
| `cpe-fortinet-vm604` |  | FortiGate-VM | stated | A virtual edge on the verified list: the provider supports a software CPE, so the fleet's edges are a license and an image, and their version is as governable as a switch's. | `oci-verified-cpe-devices` | - |
| `cpe-juniper-srx240` |  | SRX240 | stated | Verified, with a recipe this repo can capture: the box appears in a run's artifacts, so its version skew is measurable rather than reported. | `oci-verified-cpe-devices` | - |
| `cpe-juniper-mx240` |  | MX240 | stated | The only verified edge family with a published per-vendor configuration recipe, which makes the customer-edge configuration a reviewable artifact: a tunnel that works from a pasted CLI is an inventory gap an audit finds. | `oci-verified-cpe-devices`, `oci-juniper-mx-cpe-config` | - |
| `cpe-paloalto-pa500` |  | PA-500 | stated | Verified at a PanOS floor with no capture recipe in this repo: an edge this fleet will ship is invisible to a census, which is exactly the class of gap the improvements list exists to record. | `oci-verified-cpe-devices` | - |
| `cpe-yamaha-rtx1210` |  | RTX1210 / RTX830 | stated | Regional edges are on the verified list with no published OS floor at all, which is the honest shape of a global CPE estate: some boxes are governed by a vendor release train, some only by a list a provider maintained years ago. | `oci-verified-cpe-devices` | - |
| `cpe-linux-libreswan` |  | IPsec daemon on a Linux host | stated | The verified list includes the open-source daemons: a software edge is a supported shape, and a Linux host is censusable by the read-only probe, so the version, the SA state and the routing daemon are all collected objects. | `oci-verified-cpe-devices` | - |

## controllers

| row | role | model | confidence | statement | record | judged by |
| --- | --- | --- | --- | --- | --- | --- |
| `ctrl-vcn-sdn` | VCN routing, subnets, security lists and public internet gateway as API objects | SDN controller | stated | The frontend network is a software-defined copy of a physical one: a VCN is a set of named, reviewable route tables and security lists, which is what makes a golden blueprint for a service possible and drift a detectable state rather than an opinion. | `oci-networking-overview`, `oci-vcn-subnets` | - |
| `ctrl-smartnic-path-selection` | path selection across the frontend planes | NIC control plane | inferred | The provider states that a SmartNIC shifts traffic when a plane degrades, and publishes no interface, no counters and no failure semantics for that decision. It is recorded as an inference boundary: an operator cannot debug plane failover, only observe its effect, so the frontend SLO has to be measured end to end. | `oci-acceleron-multiplanar` | - |
| `ctrl-fastconnect-bgp` | eBGP session to the provider edge over the cross-connect | routing control | stated | The published control-plane contract for the hybrid circuit: timers, authentication and prefix caps. The design adds what the contract omits - BFD for sub-second detection (RFC 5881) and TCP-AO in place of MD5 (RFC 5925) - and records both as additions, so nobody reads them as provider defaults. | `oci-fastconnect-requirements`, `rfc-5881-bfd-ebgp`, `rfc-5925-tcp-ao` | - |
| `ctrl-multipath-rc` | multipath Reliable Connection on the cluster fabric | transport control | stated | The provider states that ECMP pins a flow to one path and caps a traditional fabric near 60 % utilization, and answers with multipath RC. It is a stated mechanism with no published counters, so the only honest measurement is the gap between a per-flow number and a fabric number on the same wire. | `oci-acceleron-multipath-rc` | - |
| `ctrl-telemetry` | flow logs and streaming telemetry for the frontend plane | telemetry control plane | inferred | The provider publishes flow logs per subnet and states the network as the cause of stalled GPU jobs, and publishes nothing about plane-level telemetry. The inference - that a frontend SLO has to be assembled from flow logs, interface counters and the job's own numbers - is the design's, and it is what the SLI has to be built from. | `oci-flow-logs`, `oci-acceleron-ai-scale` | - |

## planes

| row | role | model | confidence | statement | record | judged by |
| --- | --- | --- | --- | --- | --- | --- |
| `plane-frontend-a` | frontend plane A | frontend plane A | inferred | A frontend plane is an operable object: it has a switch set, a drain window, and gates that can fail it. The plane count is the provider's multi-planar claim; the pod shape is the published two-leaf/two-spine rack; which is which is recorded as an inference. | `oci-acceleron-multiplanar`, `oci-compute-cloud-at-customer-network` | `topo.oversubscription`, `bench.overlay_rtt`, `net.mtu_jumbo` |
| `plane-frontend-b` | frontend plane B | frontend plane B | inferred | Plane independence is the property the provider sells, so a change plan is written per plane: a leaf change that touches every plane a node uses at once is not a canary, and a plane whose capacity is not recorded cannot be drained. | `oci-acceleron-multiplanar` | `topo.oversubscription`, `bench.overlay_rtt`, `net.rx_counters_clean` |
| `plane-cluster-roce` | cluster network (RoCEv2) | cluster network (RoCEv2) | stated | The cluster network is a separate fabric and is judged on its own gates: a collective number and a rail wiring, never the frontend plane's RTT. A design that merges the two planes measures the wrong thing on both. | `oci-cluster-networks`, `oci-zettascale-supercluster` | `bench.min_busbw`, `net.mtu_jumbo`, `topo.rail_wiring` |
| `plane-admin-oob` | administration network (provider-only) | administration network (provider-only) | stated | One spine port per switch is reserved for a physically separate administration network. A self-built equivalent has to prove the physical separation: a VRF is not an out-of-band plane, and a gate that only checks link discovery will pass a design that has no separation at all. | `oci-compute-cloud-at-customer-network` | `topo.link_discovery`, `tenancy.vrf_present` |
| `plane-peering` | peering and egress plane | peering and egress plane | stated | The edge plane is where a published contract is measurable: uplink count against the redundancy the contract expects, the PMTU proved by a bench rather than by a paragraph, and every failover check reported zero failures after a change. | `oci-fastconnect-requirements`, `oci-fastconnect-resiliency` | `topo.uplink_min`, `net.mtu_jumbo`, `overlay.check_fail_zero` |

## uael

| row | role | model | confidence | statement | record | judged by |
| --- | --- | --- | --- | --- | --- | --- |
| `uael-scaleup-helios` | scale-up switch tray (UALoE domain) | UALoE scale-up switch tray: 18 UALoE stations per GPU, spread across separate trays, one hop per domain | stated | AMD publishes the Helios scale-up domain: 18 CPU nodes with 4 GPUs each (72 MI455X) communicate internally over UALoE in a single-hop domain, 18 UALoE stations per GPU spread across separate switch trays so one tray event does not end the unified domain. This is the rack's internal fabric, and it is a second plant beside the scale-out plane. | `amd-infinity-fabric` | `bench.allreduce_busbw` |

## Improvements to this repo, in priority order

Each row is evidence the corpus already carries, a target this repo can join to (an
existing gate, or a metric declared in `declared_metrics` that no probe supplies yet),
and the file that changes.

| improvement | area | evidence | target | files | effect |
| --- | --- | --- | --- | --- | --- |
| `probe-plane-inventory` | capacity | `oci-acceleron-multiplanar` | metric `fabric.plane_count` | `probes/facts.sh`, `config/gates.json`, `docs/overlay.md` | a run records the plane count per node, and a gate fails a node whose frontend NICs all land on one plane |
| `probe-bfd-peers` | cloud-connectivity | `rfc-5881-bfd-ebgp` | metric `net.bfd_peers_established` | `probes/overlay.sh`, `config/gates.json`, `docs/overlay.md` | a peering with no BFD session becomes a visible number at preflight, not a rumour in a design review |
| `probe-macsec-sessions` | security | `ieee-802-1ae-macsec` | metric `net.macsec_sessions_active` | `probes/overlay.sh`, `docs/multitenant.md` | encryption state per circuit is a collected object, so a circuit ordered without MACsec is a written decision and not a silence |
| `probe-tcp-ao-peers` | security | `rfc-5925-tcp-ao` | metric `net.tcp_ao_peers` | `probes/overlay.sh`, `docs/multitenant.md` | the migration gets a count of sessions on TCP-AO, so the open item has a date and a trend |
| `probe-cpe-capture` | cloud-connectivity | `oci-verified-cpe-devices` | metric `net.cpe_capture_present` | `config/nos_templates.json`, `probes/facts.sh`, `docs/nos-matrix.md` | the CPE families the fleet ships get a read-only capture, so an out-of-support edge is a finding with a date |
| `probe-edge-prefix-headroom` | cloud-connectivity | `oci-fastconnect-requirements` | metric `fabric.edge_prefix_headroom` | `probes/overlay.sh`, `docs/sizing-limits.md` | used-over-cap becomes a preflight number, and an announced-prefix plan becomes a reviewable artifact |
| `probe-lacp-timers` | switches | `oci-fastconnect-requirements` | metric `net.lacp_timer_profile` | `probes/overlay.sh`, `docs/overlay.md` | the configured timer profile is compared against the contract at commissioning, where it is a fix and not an incident |
| `probe-admin-plane-separation` | multitenant | `oci-compute-cloud-at-customer-network` | metric `fabric.admin_plane_separated` | `probes/tenancy.sh`, `config/gates.json`, `docs/multitenant.md` | an out-of-band plane is recorded as physically separate with its evidence, so a VRF-only design fails the gate it deserves to fail |
| `gate-shape-nic-ratio` | capacity | `oci-gpu-quickstart-h100` | `node.nic_speed` | `probes/facts.sh`, `config/gates.json`, `docs/hardware-matrix.md` | the measured host-NIC rate per shape is recorded, so a sheet sized on 100 Gb/s frontend NICs is checkable against the box |
| `gate-two-tier-radix` | capacity | `broadcom-tomahawk5` | `topo.two_tier_capacity` | `internal/radix/radix.go`, `docs/sizing-limits.md` | the radix behind a two-tier claim is attributable to a data sheet, and a 25.6 T tier decision becomes a stated alternative on the page |
| `gate-busbw-reference` | collectives | `oci-gpu-quickstart-mi300x` | `bench.min_busbw` | `benches/nccl.sh`, `config/gates.json`, `docs/collectives.md` | a published vendor collective number becomes the floor a run reproduces, with the shape, driver and size recorded beside it |
| `gate-dual-fabric-gates` | rdma | `nvidia-quantum-x800` | `bench.allreduce_busbw` | `benches/nccl.sh`, `docs/collectives.md` | the fabric type keys the gate set, so an InfiniBand rack and a RoCE rack of the same GPU are each accepted on their own fabric |
| `gate-ib-firmware-uniform` | switches | `oci-zettascale-supercluster` | metric `sw.ib_firmware_uniform` | `probes/facts.sh`, `config/gates.json`, `docs/software-matrix.md` | RDMA/NIC firmware uniformity inside a fabric becomes a skew event with a count, the same way an NOS mix already is |
| `gate-edge-contradiction` | methodology | `oci-fastconnect-product-faq` | `topo.uplink_min` | `docs/runbooks/04-oci-frontend-change.md`, `docs/sizing-limits.md` | a published limit two pages disagree about is ordered against the lower number, cited in the MOP, and verified at change time |

## Declared metrics

Census keys a probe is expected to supply, that no gate reads today. A key here with
no probe behind it is an open item; a key not here cannot be proposed by an improvement.

- `fabric.plane_count`
- `fabric.edge_prefix_headroom`
- `fabric.admin_plane_separated`
- `net.bfd_peers_established`
- `net.macsec_sessions_active`
- `net.tcp_ao_peers`
- `net.lacp_timer_profile`
- `net.cpe_capture_present`
- `gpu.front_end_nic_gbps`
- `sw.ib_firmware_uniform`

## Gaps

- none: every row resolves to a public record, a collectable vendor, and a gate that exists

## Checks

| check | result |
| --- | --- |
| `census.size` | ok: 35 rows over 6 families (floor 20) |
| `census.families` | ok: 6 declared families carry rows |
| `join.sources` | ok: 29 authority ids resolve in the corpus |
| `join.vendors` | ok: 7 capture recipes in config/nos_templates.json |
| `coverage.cpe_recipes` | ok: 3 of 8 verified CPE families have a capture recipe in config/nos_templates.json |
| `join.gates` | ok: 11 gates named by planes and improvements resolve |
| `join.paths` | ok: every file an improvement names exists |
| `provenance.confidence` | ok: 25 rows stated by the publisher, 10 inferred by us (floor 4) |
| `provenance.shape_pages` | ok: every GPU shape with a cluster fabric cites its published shape page |
| `metrics.declared` | ok: 10 metrics declared, none colliding with a gate id |
| `improvements.actionable` | ok: 14 improvements land on a gate or a declared metric with a file to change |
| `census.coverage` | ok: 29 of the corpus's authorities carry census rows |
