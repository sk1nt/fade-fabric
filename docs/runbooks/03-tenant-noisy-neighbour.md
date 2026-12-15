# 08. Noisy neighbour: one tenant is slow and the config is correct

Symptom: tenant red's jobs are slow at 03:00, `fab verify --profile tenant` passes, the
underlay has no drops, and every tenant's config is right. One tenant is eating a shared
queue. The configuration cannot show that; the measurement can.

## First move

```sh
ssh vtep-b 'iperf3 -s -D --one-off' &
ssh vtep-a 'sh -s -- --peer 10.10.0.32 --vrf vrf-red --noise-peer 10.20.30.32 --noise-vrf vrf-blue --seconds 10 --streams 4' \
  < benches/multitenant.sh
```

Read the triple: `baseline_gbps` (red, alone) → `degraded_gbps` (red, while blue floods) →
`noise_gbps` (blue, while flooding). `fairness_pct` is degraded over baseline.

| `fairness_pct` | reading | where to look |
|---|---|---|
| ≥ 80 | the queue boundary holds | not a QoS problem: look at the host (`gpu.pcie_width`, `net.memlock_raised`, `net.tcp_tuning`) |
| 50–80 | weighted sharing | the shaper exists with the wrong rate, or the class map matches less traffic than the design says |
| < 50 | one shared FIFO | the tenant is not in a class at all: check `tc_qdiscs`, `tc_classes`, `dscp_tc_maps` in the tenancy section |
| `cross_tenant_reachable: true` | the boundary is not enforced | the fairness numbers are a courtesy: fix the VRF/RD separation first (`tenancy.rt_isolation`, `tenancy.l2_separation`) |

## What to check, in order

1. **`tenancy.qos` warn** — `tc_classes` is 0: no QoS exists on the box. Trust boundary first:

   ```sh
   ip -d link show dev <underlay>            # trust dscp?
   tc -s class show dev <underlay>
   dcb tc show dev <underlay>                # priority -> tc, pfc enable
   ```

2. **`qos.priority_trust` mismatch** — the design says trust DSCP; the box trusts PCP, so
   every RoCE class lands in tc 1: `dscp_tc_maps` in the tenancy section, and the DSCP the
   GPUs actually mark (`/sys/class/infiniband/*/tc_mode`, `MLX5_TC`).
3. **PFC without headroom** — `pfc_enable` on the storage and compute priorities at once,
   with no buffer headroom: the pause frames propagate and the "slow tenant" is a
   head-of-line block. The counters are in `ethtool -S` under `prio3_pause`/`buf_occupancy`.
4. **Shared egress** — `tenancy.egress_shape` warn (`shared_egress_vrfs` > 0): the tenants
   share an IRB and its queue, so the flooding tenant's traffic is queued in the same place
   as the return path.
5. **`bum_replies`** — a non-zero reply count from a broadcast probe while the tenant's
   own traffic is unicast means the BUM path is live; if the FDB flooded (one bridge for
   several VNIs), the flood is the noise. `tenancy.l2_separation` block covers it.
6. **The time of day** — the noise is a scheduled job, not a neighbour: cross-reference the
   bench artifact's `collected_at` against the tenant's job schedule. `fab diff` between the
   accepted baseline and the current state artifact shows a QoS change; the bench shows load.

## The fix

Name the class the tenant's traffic is in, the rate it is guaranteed, and the counter that
proves it, in the tenant record. Then run the bench at the hour of the incident, not at
noon, and keep the artifact next to the accepted baseline.

## Proof it is fixed

`fairness_pct` ≥ 80 with `noise_gbps` at the flooding tenant's expected rate, and
`tenancy.qos` passing. A fairness number without the noise tenant's own number is
incomplete: a tenant that is starved *and* a flood that never started are both "80 %".
