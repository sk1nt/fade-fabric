# Multi-tenancy: the model, the checks, and the measurement

Tenancy is not a VLAN table. It is a set of claims about separation, and each claim needs
its own evidence. `fab` keeps the claims in `config/overlay_expectations.json` and compares
them against what the fabric reports.

## The model (`config/overlay_expectations.json`)

```json
{
  "schema": "fade-fabric.overlay-expect.v1",
  "site": "train-01",
  "tenants": [
    { "name": "red", "vrf": "vrf-red", "rd": "65000:100", "expected_vteps": 2,
      "rt": { "l2": ["65000:1010"], "import": ["65000:1020", "65000:64512"],
              "export": ["65000:1020"], "rt_import_only": false },
      "vnis": [
        { "vni": 1010, "role": "l2", "subnets": ["10.10.0.0/24"],
          "anycast": ["10.10.0.1"], "bum": "mcast:239.1.10.10" },
        { "vni": 1020, "role": "l2", "subnets": ["10.10.20.0/24"],
          "anycast": ["10.10.20.1"], "bum": "mcast:239.1.10.20" }
      ],
      "type5": { "prefixes": ["10.10.0.0/24", "10.10.20.0/24"],
                 "advertise": "anycast-gw", "aggregate": "10.10.0.0/16" } }
  ],
  "underlay": { "loopback_pool": "10.0.0.0/24", "mtu_min": 9216, "vtep_source": "loopback",
                "ecmp_min": 2, "rr": true, "evpn_peers_per_vtep_min": 1,
                "pfc_priority": 3, "dscp_for_roce": 26, "ecn_enabled": true },
  "vxlan": { "dstport": 4789, "encap_overhead": 50, "underlay_mtu": 9216,
             "effective_mtu_min": 9000, "learning": "prohibited-with-evpn",
             "arp_nd_suppression": true, "igmp_snooping": true,
             "anycast_mac": "00:00:5e:00:01:01" }
}
```

The fields carry the separation claims, and each one is a gate:

* `vnis[]` — one entry per segment, with the `role` (`l2` segment vs the routed
  route-carrier segment). A tenant's L2 and routed segments are **different broadcast
  domains with different numbers**: a VNI entered one digit off is a tenant that talks to
  the wrong fabric, and nothing in the data path will look broken.
* `rt.import` / `rt.export` / `rt.l2` — the route-targets. A target shared between two
  tenants is a default import path between them, which is why `tenancy.rt_isolation` is a
  block. `rt_import_only` says the tenant imports a shared service and must not export.
* `rd` — the route distinguisher. Two tenants with one RD in the same address family are
  one prefix space: their `10.10.0.0/24` routes collide on the RR.
* `expected_vteps` — the count of VTEPs that must serve the tenant. Fewer means its BUM and
  IRB traffic go somewhere else, which is `tenancy.vrf_present` / `vrf_missing`.
* `type5` — the L3 advertisement: prefixes, `anycast-gw`, and the aggregate. A tenant with a
  VRF and no type-5 prefix is reachable inside the fabric and unreachable from outside it.
* `bum` — `mcast:<group>` or `flood`, per segment: the group is a claim about the underlay's
  multicast state, and the bench joins it to check.
* `underlay` / `vxlan` — MTU (with `encap_overhead`), `anycast_mac` (the same gateway MAC on
  every VTEP), `dstport`, `learning`, suppression, snooping: the shared fabric-wide claims
  that the `vtep` profile's gates read.

## Gates (profile `tenant`, `--profile tenant`)

| gate | metric | op | severity | claim |
|---|---|---|---|---|
| `tenancy.rt_isolation` | `tenancy.rt_overlaps` | max 0 | block | no two tenants share a route-target: a shared R-T is a default import path between them |
| `tenancy.vrf_present` | `tenancy.vrf_missing` | max 0 | block | every tenant's VRF is present on this box; L3 separation is a VRF, not a filter |
| `tenancy.l2_separation` | `tenancy.shared_bridges` | max 0 | block | two tenants sharing a bridge import each other's MACs: a unicast floods to the wrong tenant |
| `tenancy.vnis_present` | `tenancy.vnis_missing` | max 0 | degrade | every tenant has its L2 and L3 VNI configured and present |
| `tenancy.qos` | `tenancy.tc_classes` | min 1 | warn | no QoS classes: the RDMA traffic shares one FIFO with bulk |
| `tenancy.egress_shape` | `tenancy.shared_egress_vrfs` | max 0 | warn | one egress VRF serving two tenants is a shared broadcast domain; MAC learning leaks and the return path is asymmetric with the tenant's own IRB |
| `overlay.tenant_membership` | `overlay.tenant_membership_fails` | max 0 | block | every VNI's tenant assignment matches the expectation |
| `overlay.rt_advertised` | `overlay.check_fail_count` | max 0 | block | each VNI advertises its tenant's route-targets |
| `evpn.peers_established` | `evpn.peers_established_min` | min 1 | block | every EVPN peer is in `Established` |

A VRF bound to the wrong VNI, a missing route-lease, a VNI missing from the EVPN
address family: those are `overlay.checks[]` rows (`verdict: fail`, with the VNI and the
observed value) and they drive `overlay.check_fail_zero`. The gate list is the summary;
`overlay.json` is the evidence.

A single-tenant fabric reports `tenancy.*` as skip. `fab verify --profile tenant` on a box
with no tenants is a wall of skips, and that is the correct answer.

## The measurement: `benches/multitenant.sh`

The gate says the configuration is separated. The bench says whether separation holds under
load:

```sh
ssh vtep-a 'sh -s -- --peer 10.10.0.32 --vrf vrf-red \
                   --noise-peer 10.20.30.32 --noise-vrf vrf-blue --seconds 10 --streams 4' \
  < benches/multitenant.sh
```

`baseline_gbps` (tenant A, single stream, alone) → the noise tenant floods → `degraded_gbps`
(A again) and `noise_gbps` (B, while flooding). `fairness_pct` is the pair:

* **≥ 80 %** the queue boundary holds; the shaper is doing what the design claims.
* **50–80 %** partial isolation: the tenant is in a shared queue with a weight.
* **< 50 %** the tenants share a queue. The QoS config is a document, not a datapath.
* **`cross_tenant_reachable: true`** the other tenant's address answered from inside this
  VRF: the boundary is not there, and the fairness numbers are a courtesy.

The bench also probes the BUM path (`ping -b` on the peer route's broadcast address,
`bum_replies`). A tenant whose FDB flooded because of the 50L/5600 problem does not lose
unicast — it loses the flood and the reply path.

## Failure modes these checks exist for

| mode | evidence | gate that catches it |
|---|---|---|
| one FDB for all VNIs | `tenancy.shared_bridges` non-empty | `tenancy.l2_separation` (block) |
| VRF-lite, one shared egress VRF | `tenancy.shared_egress_vrfs` non-empty | `tenancy.egress_shape` (warn) |
| shared route-target | `tenancy.rt_overlaps` non-empty | `tenancy.rt_isolation` (block) |
| a tenant's VRF missing on this box | `tenancy.vrf_missing` > 0 | `tenancy.vrf_present` (block) |
| VNI bound to the wrong VRF | `overlay.checks[]` row, `verdict: fail` | `overlay.rt_advertised` (block), `overlay.check_fail_zero` (degrade) |
| MTU 9100 under a 9216 underlay | `bench.overlay_pmtu_bytes` < 9000 | `overlay.pmtu` (degrade), `net.mtu_jumbo` (degrade) |
| tenant traffic forwarded in software | `dpu.offloaded_flows == 0` | `dpu.offload_flows` (warn) |
| noisy neighbour | `fairness_pct` in the multitenant bench | bench only: the config cannot show it |

## The authorities behind the thresholds

Isolation and shaping are promises made outside this repo: EVPN route targets as the tenant
boundary (RFC 7432), Kubernetes network policies and resource quotas as the platform's word,
`tc-htb(8)` as the mechanism of a rate limit. The ledger binds each to the `tenancy.*` gate
and to the multitenant bench that measures it:
[docs/references.md](references.md#multitenant).
