# 06. Overlay partition: VTEPs up, tenants not passing traffic

Symptom: the underlay is clean, the VTEP loopbacks ping, `ping` from a host in tenant red to
its peer in the same VNI fails, and nothing in the switch's interface counters moves.

## First move

```sh
fab map --targets vtep-a,vtep-b,vtep-c          # writes overlay.json into the run directory
fab verify --targets vtep-a,vtep-b,vtep-c --profile vtep
```

Read the check that fails, not the verdict. The `vtep` profile separates the four ways an
overlay partitions.

## What to check, in order

1. **`evpn.peers_established` fail** — a peer is not in `Established`.
   The BGP session is the overlay's control plane: an Idle peer means no MAC routes, and
   every data-plane symptom is downstream of it.

   ```sh
   fab probe --targets vtep-a
   jq -r '.sections.net.ip_addr' results/<day>/vtep-a-<runid>/facts.json   # session source
   vtysh -c 'show bgp summary'                         # AdminDown / Active / Connect
   ```

   `Active`/`Connect` is a reachability or source-address problem. `Idle` with a prefix-count
   of 0 in the EVPN AFI is a missing address-family activation, not a broken fabric.

2. **`evpn.mac_routes_present` degrade** — sessions are Established and there are no
   type-2 routes. Check the AFI is activated and the VNI is in the EVPN instance; then check
   the VNI is present on *both* ends (`overlay.vni_count` per target).

3. **`overlay.min_vni_vtep_radix` degrade** — a VNI whose VTEP set is a single box.
   The L2 domain exists in one place only: a host that migrated to the other rack has no
   FDB entry for it. That is the 50L/5600 class of failure: one VNI, one box.

4. **`overlay.anycast_mac_uniform` block** — the same tenant gateway MAC is not identical on
   every VTEP. Hosts ARP to a gateway that is a different bridge on each VTEP; traffic works
   to the local rack and dies across.

5. **`overlay.pmtu` degrade (from the bench)** — 1472-byte ping works, the 8972-byte probe
   does not. The underlay MTU is smaller than the tenant MTU plus the 50-byte encap. It is a
   blackhole, not a slowdown: TCP sessions open and stall at a fixed window.

6. **`overlay.reserved_vni` block** — a VNI in a reserved range (VRF-carrier space) is being
   used as a tenant segment. The tenant's BUM frames and the VRF's route-carrier traffic share
   one multicast group.

## The data-path test that ends the argument

```sh
ssh vtep-b 'iperf3 -s -D --one-off' &      # iperf3 needs a receiver on the peer
ssh vtep-a 'sh -s -- --peer 10.10.0.32 --vrf vrf-red --vni 10010 --irb 10.10.0.1' \
  < benches/overlay.sh
```

The `overlay` object in the artifact reports `rtt_us`, `pmtu_bytes`, `tcp_stream_gbps`,
`loss_pct`, `vtep_mesh` / `vtep_mesh_ok` / `vtep_mesh_total`, `fdb_remote_entries`,
`mcast_group`, `mcast_reachable`, `bum_broadcast`, `irb`, `vni_devices` and `neigh_failed`.
Read the pair, not the average:

* `rtt_us` good and `tcp_stream_gbps` at 10 % of the link → the path is up and congested,
  or the peer's receiver was not running (check `loss_pct`).
* `pmtu_bytes` under 9000 on a 9216 underlay → the encap is clipping: DF traffic stalls.
* `vtep_mesh_ok` < `vtep_mesh_total` → at least one VTEP pair cannot talk. That is a
  type-3 route problem or a VTEP source-address mismatch, and it explains every tenant
  symptom downstream.
* `fdb_remote_entries: 0` with `mcast_reachable: false` → the BUM path is not installed, so
  learning never happens: hosts in the VNI are invisible to each other, which is the 50L
  failure in its early form.

## Proof it is fixed

`fab verify --profile vtep` reports `pass`, and the bench reports `pmtu_bytes` 9000,
`vtep_mesh_ok == vtep_mesh_total`, and non-zero `fdb_remote_entries`. Keep both artifacts:
the gate list says the fabric is accepted, the bench says the tenant's path carries.
