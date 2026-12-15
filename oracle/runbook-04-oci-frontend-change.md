# 04. Frontend fabric change: baselines, canary, staged rollout, rollback

Scope: a change to the frontend fabric - leaf/spine NOS or firmware, a BGP or route-policy
change, an EVPN VNI/route-target edit, a security-list or NSG rule edit, a DRG route
distribution change, a FastConnect circuit maintenance window, a load balancer or private
endpoint change. Not in scope: the RDMA cluster fabric, which has its own reference design
and its own MOP ([*the OCI sheet*](../oci-frontend.md) sizes the frontend plane only).

Three rules, and the runbook exists to make them impossible to skip:

1. **The change is code.** A Terraform plan (or the reviewed config diff) is attached to the
   change record before anything is applied. A console edit is not a change, it is an outage
   with a date.
2. **One leaf set before the pod.** The canary runs the same gates the acceptance run uses,
   and the pod moves only after the canary has soaked.
3. **Rollback is written before the change is applied**, and where it is impossible, the
   migration path is written in its place.

## 1. Pre-change baselines (record these, on the pod, before the window)

```sh
fab --hosts config/hosts.json probe --targets leaf-1a,leaf-2a,spine-1,vtep-01,vtep-02
fab --hosts config/hosts.json map && fab verify --profile oci-frontend --explain-skips
fab bench --bench overlay
fab baseline --out baselines/metrics.json
```

The baseline is the evidence the change is judged against, so it is taken from the same
profile the change will be verified with. Record, in the change record, the run directory
name and these numbers:

* **BGP/EVPN**: peers in `Established` per VTEP and per border, EVPN type-2 and type-3 route
  counts, per-AFI prefix counts. `evpn.peers_established` and `evpn.mac_routes_present` are
  the gates that will tell you what the change did to the control plane.
* **Tenant contract**: VNI count per VTEP, RT import/export set, anycast gateway MAC
  uniformity, VRF presence. `overlay.vni_count`, `overlay.rt_advertised`,
  `overlay.anycast_mac_uniform`, `tenancy.vrf_present`.
* **Data plane**: `pmtu_bytes` and `rtt_us` from the overlay bench, interface error and drop
  counters, per-segment utilization for the busiest hour of the last week.
  `bench.overlay_pmtu`, `bench.overlay_rtt`, `net.rx_counters_clean`.
* **Version skew**: per-box NOS and firmware set. `sw.no_version_skew` and
  `sw.skew_measurable` - a pod that starts the window with three firmware generations has
  three failure models, and the change will not tell you which one moved.
* **Rulebase**: current flow-log `ACCEPT`/`REJECT` counts per subnet, top talkers, and the
  shadow/duplicate rule count from the last review. A rule change is judged by what stops
  matching, and that number has to exist before the change.
* **Headroom**: ECMP width per leaf, and the reserved capacity the pod cannot spend during
  the window. `topo.uplink_min`, `topo.oversubscription`.

## 2. The canary leaf set

Pick one leaf set in one availability domain - the smallest tenant blast radius, not the
easiest box. Drain it before you touch it:

```sh
vtysh -c 'router bgp 65001 address-family ipv4 unicast' -c 'bgp graceful-shutdown'
fab verify --targets leaf-1a --profile oci-frontend
```

FastConnect circuits are drained with the graceful-shutdown community (`65535:0`) plus AS-path
prepending, and the counters are watched to zero, before the circuit is touched. Then apply
the change to that one leaf set, and verify:

```sh
fab verify --targets leaf-1a,leaf-2a --profile oci-frontend
fab bench --bench overlay --targets vtep-01,vtep-02
```

The canary passes when every gate in the `oci-frontend` profile is `pass` or an explained
`skip`, the ECMP width per leaf is what the design says (`topo.uplink_min`), the route counts
are within the recorded baseline, and `bench.overlay_pmtu` is unchanged. Then put the leaf set
back in service and watch it for a full hour: a change that looks fine at minute five and
loses an EVPN peer at minute forty is the change this section exists for.

## 3. Staged rollout

One availability domain per window, one leaf set per window, in the order the sheet stages
it. Between windows:

```sh
fab verify --profile oci-frontend --explain-skips
fab diff --baseline baselines/metrics.json
```

`fab diff` is the drift view: it answers "is the pod now the fabric the baseline said it
was", and a red row stops the rollout - it is not a line in a status note. A window that
ends without a promoted baseline has not ended.

## 4. Rollback

Decide the rollback before the window opens, and write it in the change record:

| change class | rollback | the trap |
| --- | --- | --- |
| NOS / firmware | image restore, then the same verification set | firmware on the line card does not follow the image: check `sw.no_version_skew` after the restore |
| BGP / route policy | previous config, `clear bgp` in a controlled order | a soft reconfiguration hides the prefix-count regression; read the counts, not the session state |
| VNI / route-target edit | **not a rollback**: the tenant's segments are live state, so the plan is a drain-and-migrate, with the old and new RT set imported together for the window | an RT removed early blackholes the tenant's return path |
| security list / NSG rule | re-apply the previous rule set | an added `0.0.0.0/0` is trivially reversible; a deleted rule that a session depends on is not: watch flow-log `REJECT` rise, not the API response |
| DRG route distribution | previous distribution, per attachment | distribution is not per-route: check `overlay.rt_advertised` per attachment, not the DRG's total |
| FastConnect circuit | re-activate the circuit, rebuild the BGP session | activation does not restore preference: verify the CPE prefers the circuit again |
| load balancer / private endpoint | previous shape | the endpoint's DNS is cached: a rollback is not observed by clients until the TTL drains |

Automated rollback is allowed where the change is fully described by a module and the plan
is deterministic: `terraform apply` of the recorded previous plan, then the verification set,
then the gate verdict in the change record. Where a change mutates tenant state, the
migration is rehearsed in the sandbox and a human runs it.

## 5. Post-change soak and evidence

```sh
fab burnin --minutes 60
fab bench --bench multitenant
fab baseline --out baselines/metrics.json
fab exec status --site oci-frontend
```

The soak is on the frontend plane: the overlay bench across the changed segment, the
multitenant bench for the isolation claims (`tenancy.l2_separation`,
`tenancy.egress_shape`, `overlay.tenant_membership`), and the flow-log anomaly scan over the
window. Then:

* the run directory, the plan, the pre-change baseline and the post-change gate report go
  into the change record - the audit trail is the platform's (`oci-audit`), the fabric
  evidence is this tool's, and a change record with neither is not a change record;
* the inventory is regenerated from the API, so the source of truth is the environment, not
  the diagram;
* the review captures the decision and the lesson, and the lesson lands in a gate, a
  practice, or a module - not in a slide.

## Proof it is done

`fab verify --profile oci-frontend` is green (or every skip is explained by a substrate the
fabric does not have), `fab diff --baseline baselines/metrics.json` shows no unexplained
drift, the overlay bench reports the recorded `pmtu_bytes` and `rtt_us`, and the flow-log
`REJECT` count is where the rulebase review said it would be. Related pages:
[*Overlay partition*](01-overlay-partition.md) for a fabric that fails the way a change
fails, [*Tenant noisy neighbour*](03-tenant-noisy-neighbour.md) for the tenant-facing
symptom, [*the OCI sheet*](../oci-frontend.md) for the design the gates judge, and
[*Best practices*](../best-practices.md) for the catalog this MOP enforces.
