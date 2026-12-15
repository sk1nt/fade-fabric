# The overlay: VXLAN/EVPN as four views that have to agree

"The overlay is up" is not one measurement. A VTEP can carry a VNI, have an EVPN
session established, receive type-2 routes, and still black-hole a tenant because its
IRB MAC differs from the peer's, or because the underlay MTU clips the encapsulated
frame. fade-fabric therefore derives **four views of the same fabric** and gates the
disagreements between them.

| view | what it is | where the capture comes from |
|---|---|---|
| `vnis` | the L2 domains: VNI, bridges, VRFs, RD/RT, IRB/anycast, BUM path, member VTEPs | `overlay.link_type_vxlan`, `overlay.link_type_vrf`, `overlay.bridge_json_mdb` |
| `vteps` | the tunnel endpoints: source loopback, VNIs served, BGP peers, remote FDB count, encap | `overlay.*` on a Linux VTEP; the `overlay.vteps` / `overlay.vnis` tables on a NOS |
| `routes` | the EVPN control plane: type-1/2/3/5, origin, next-hop, RD/RT, tag, DGW | `overlay.vtysh_bgp_evpn`, `overlay.bridge_json_fdb`, the vendor route table |
| `tenants` | the operator's **intent** | `config/overlay_expectations.json` |

`fab map` writes `overlay.json` (`schema: fade-fabric.overlay.v1`): the four views in
one document, plus `checks[]` — the cross-view comparisons, each carrying the text it
failed on. `fab overlay` prints the same model without writing it.

A parse that cannot proceed is a `skip` carrying the raw text it choked on. It is never
a guess: FRR, SONiC, EOS, NX-OS and Junos each ship version-skewed output, and a parser
that filled in a missing field would hide exactly the release that renamed a column.

## The gates

Each gate compares two views, which is what makes a failure actionable:

| gate | severity | what it fails to prevent |
|---|---|---|
| `evpn.peers_established` | block | a VTEP with zero established peers: address-family negotiation, password, loopback reachability |
| `evpn.mac_routes_present` | degrade | no type-2 routes: host reachability is not being exchanged |
| `overlay.rt_advertised` | block | no route carries the tenant's RTs: the tenant is configured and unreachable |
| `overlay.tenant_membership` | block | an expected VTEP not advertising the tenant VNIs: a silent black hole |
| `overlay.anycast_mac_uniform` | block | an IRB/anycast MAC that differs across VTEPs: a roaming host black-holes |
| `overlay.reserved_vni` | block | VNI 0-15 or the GPE range: RFC 7348 reserves them, hardware drops them |
| `overlay.vtep_count` / `overlay.vni_count` | degrade | a "fabric" that is one host with a tunnel, or a map with no overlay in it |
| `overlay.min_vni_vtep_radix` | degrade | a VNI on a single VTEP: a provisioning gap, not a multi-site domain |
| `overlay.max_bum_fanout` | warn | BUM replication above ~64 VTEPs: one broadcast becomes a fabric event |
| `overlay.check_fail_zero` | degrade | any other cross-view disagreement between intent and the running control plane |
| `net.mtu_jumbo` | degrade | an underlay at 1500: VXLAN adds 50 B, so there is no headroom and the first DF packet black-holes |
| `overlay.pmtu` | degrade | a 9000-byte tenant MTU that does not pass inside the tunnel: the encap is clipping somewhere on the path |
| `overlay.rtt` | warn | VTEP-to-VTEP RTT well above the underlay's: hashing, a long path, or a tunnel endpoint that is not where the map says it is |

MTU is arithmetic, not opinion: Ethernet(14) + IPv4(20) + UDP(8) + VXLAN(8) = **50 B** of
encapsulation, 54 B with a VLAN tag on the underlay (`EncapOverhead` in
`internal/overlay/overlay.go`). A 9216-byte underlay carries 9162 inside the tunnel, so the
tenant MTU is asked for at 9000 and the path is decided by a **DF size sweep**, not by
the interface MTU: an interface can report 9000 while a middle hop clips at 1500.

## The data-path bench

The gates read the control plane; `fab bench --bench overlay` sends packets:

```sh
ssh vtep-a 'bash -s -- --peer 10.10.0.32 --vrf vrf-red --irb 10.10.0.1' < benches/overlay.sh
```

| measurement | what it proves |
|---|---|
| `ping` across the VNI | the underlay routes the VTEP source loopbacks, and the ingress/egress VNI mapping agrees on both ends |
| the DF size sweep | the PMTU: the underlay MTU minus the encap must pass, or DF traffic black-holes in one direction and the tenant sees "random" stalls |
| `iperf3` through the VNI | throughput under the overlay, not just RTT |
| broadcast and multicast ping | the BUM path: head-end replication versus a multicast group that is actually joined |
| the VTEP mesh | every VTEP reaches every peer VTEP, which is what EVPN type-3 routes promise |
| `neigh_failed`, `fdb_remote_entries` | the two counts that move when a tunnel half-exists |

Read-only: no interface, neighbour entry, FDB entry or route is created. The measurement
is two-ended, so with no `--peer` the bench prints `status: skip` with the reason and
emits no number. `iperf3` needs a receiver at the far end (`iperf3 -s -D --one-off`
once); a connection that yields nothing is reported as a skip, never as 0 Gb/s.

## Intent is a file

`config/overlay_expectations.json` (`schema: fade-fabric.overlay-expect.v1`) is the
operator's statement of what should be: per tenant the VRF, RD, RT import/export, the
expected VTEP count, the VNIs with their role, subnets, anycast gateway and BUM group,
and the type-5 prefixes. The underlay knobs live there too (loopback pool, MTU floor,
ECMP minimum, PFC priority, DSCP for RDMA, ECN), so the design of the fabric is one
reviewable file rather than prose in a ticket.

Intent is read next to observation, never instead of it: `fab map` loads
`config/fabric_design.json` (`schema: fade-fabric.design.v1`, the tier plan the switches are
sized against) alongside the expectations, so the map phase answers "2 tiers, super-spine,
or out of reach" in the same units the design was written in, and `fab model --walkthrough`
renders the whole thing as a page. `config/gates.json` is the acceptance criteria, and
`fab verify` is the reading of the running fabric against all three.

## Reading a failure

1. `fab verify --profile vtep --explain-skips` — when the overlay is in scope and nothing
   answered, the skip *is* the finding, and it names the command that measures it.
2. `fab overlay` — the four views side by side, and the failed `checks[]` entries with the
   text they failed on.
3. `fab bench --bench overlay` — the packet path, because a control plane that agrees with
   itself can still drop traffic.
4. [docs/runbooks/01-overlay-partition.md](runbooks/01-overlay-partition.md) — the symptoms
   in the order they are checked.

See also [docs/multitenant.md](multitenant.md) for the tenancy model the VNIs carry, and
[docs/nos-matrix.md](nos-matrix.md) for which NOS boxes can answer which `overlay.*` query.

## The authorities behind the thresholds

Every `overlay.*`, `evpn.*` and `net.mtu_jumbo` gate asserts something a document
prescribes: the 50-byte VXLAN encapsulation and BUM flooding (RFC 7348), EVPN MAC
advertisements and the anycast gateway (RFC 8365), route targets as the tenant boundary
(RFC 7432), underlay MTU and QoS maps in the NOS manual. The ledger binds each of them to
the gate that enforces it and records the version read:
[docs/references.md](references.md#overlay) and [the EVPN half](references.md#evpn).
