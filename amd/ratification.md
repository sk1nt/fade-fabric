# How an AMD design is ratified

A design in `designs/` is a request, not a claim. It becomes a ratified configuration through the
repo's own ladder, and the ladder is the argument this seat is about: **a configuration is ratified
by a recorded, re-runnable run, not by a review meeting.**

```text
probe (census) -> map -> verify (profile) -> bench -> burnin -> baseline -> diff
```

The same ladder AMD publishes for silicon — screen first, thermal and long soak next, failure
analysis feeding design — applied to the infrastructure estate.

## 1. What the sheet already proves, with no silicon

`design.build` turns the request into a bill of materials and eleven checks; `design._checks` is the
gate set. Every one is arithmetic and can fail:

| check | what it means for an AMD node |
|---|---|
| `size.divides` | the GPU request is a whole number of 8-GPU nodes |
| `capacity.headroom` | the node count fits tier-2 at the chosen radix |
| `tiers.two` | the request does not need a super-spine |
| `bisection.nonblocking` | server-side Gb/s do not exceed uplink Gb/s at 1:1 |
| `uplink.budget` | each leaf has at least `uplink_min` uplinks |
| `rail.wiring` | one rail per NIC; 8 NICs means 8 rails |
| `optics.count` | transceivers are two ends per link |
| `power.assumptions` | no watt is invented; every kW names `gpu.power_limit_w` |
| `cooling.selected` | the rack verdict (air / mixed / DLC) is derived, not asserted |
| `stages.cover` | the waves build exactly the node count |
| `tenants.plan` | the VNI/RT allocation is arithmetic |
| `services.gates` | every service-layer gate id resolves in `config/gates.json` |
| `practices.resolve` | every layer cites a practice that exists in the catalog |

A sheet with a `FAIL` row is not a design to argue about; it is a request to fix. The generated page
prints the table, so the argument is in the artifact.

## 2. What the census and the benches must supply

The sheet names the measurement that replaces each assumption and each promise. The mapping is the
ratification contract:

| layer | gate ids the acceptance run must turn | measured by |
|---|---|---|
| node identity | `gpu.count`, `gpu.uuids_unique`, `gpu.driver_uniform`, `gpu.pcie_width`, `gpu.pcie_gen`, `pci.aer_clean` | `probes/facts.sh`; GPU identity is the UUID, never the index |
| node power and cooling | `burnin.temp`, `burnin.throttle`, `burnin.xid`, `kernel.xid_clean` (the kW assumption is replaced by the measured gpu.power_limit_w metric: an input to the sheet, not a verdict) | `probes/facts.sh` + `benches/*` soak |
| scale-up inside the node | `topo.gpu_xgmi_full_mesh`, `topo.gpu_per_root` (Infinity Fabric; UALoE is not modelled here) | `probes/facts.sh` (`rocm-smi --showtopo`, `lstopo`) |
| rail wiring | `topo.rail_wiring`, `topo.gpu_nic_locality`, `node.nic_speed`, `net.mtu_jumbo` | `probes/facts.sh` + `benches/nccl.sh` |
| underlay tiers | `topo.oversubscription`, `topo.uplink_min`, `topo.two_tier_capacity`, `topo.leaf_uplink_budget`, `topo.link_discovery` | `probes/*` switch census + `map`; measured radix always wins |
| transport | `net.rx_counters_clean`, `bench.overlay_pmtu`, `bench.overlay_rtt` | `benches/overlay.sh` |
| collectives | `bench.allreduce_busbw`, `bench.ops_measured`, `sw.collective_library` | `benches/nccl.sh`; AMD's published floors are 304 / 350 GB/s, the run measures the node |
| software | `sw.no_version_skew`, `sw.skew_measurable`, `sw.driver_present`, `sw.components_collected` | `probes/facts.sh` version matrix |
| timing | `ptp.clock_source` | `probes/facts.sh` / `ptp4l`/`phc2sys` on the real box |
| soak | `burnin.duration`, `burnin.temp`, `burnin.throttle`, `burnin.xid` | `fab burnin --minutes 1440` (AMD's 24-hour floor) |

Two rules that decide whether the result is a ratification or a story:

1. **Absence is never zero.** A node with no RDMA device, no ROCm, or no NIC reports `None` with a
   reason; the matching gate **skips**. A fabricated zero makes "not deployed" and "deployed and
   broken" the same row, which is the failure this repo exists to prevent.
2. **The measured number wins.** `leaf_radix` and `spine_radix` in the request are what was bought;
   the map phase's measured radix replaces them, and a mismatch is a finding, not a formatting
   choice.

## 3. What is deliberately not in this pack

One thing the first version of this pack deferred is closed, and it is listed here so the list
stays the honest one: **the `amd-instinct` gate profile exists** in `config/gates.json` — 37
gate ids and **no threshold of its own**, every one an existing row, so the profile is a
selection and not a tuning. It is the union of the acceptance contract in §2 and every gate id
`profiles.json` cites, which is what makes it auditable rather than asserted:
`go test ./internal/design` reads §2's contract column and the pack, and goes red when
a promised gate id is missing from the profile, when the profile names an id that does not
resolve, and when AMD's published floors (304 / 350 GB/s, the 24-hour soak, the xGMI full mesh)
fall out of the gated set. Substrate gates stay in it and skip honestly: `dpu.*` skips with a
reason on a node with no DPU, and `topo.gpu_xgmi_full_mesh` needs `rocm-smi --showtopo` in the
census.

What is still out, on purpose:

- **No UALoE / Helios scale-up model.** 72 MI455X on one UALoE domain with Fabric Manager is a
  different fabric discipline; forcing it through the Ethernet Clos arithmetic would measure the
  wrong thing. It is documented in `network.md` §4 and sized nowhere.
- **No internal AMD lab claim.** The requests size AMD's *published* shapes; they say nothing about
  AMD's internal cluster count, topology or gates.

## 4. Promoting a pack design (the profile exists)

```sh
fab --hosts config/hosts.json probe
fab --hosts config/hosts.json map && fab verify --profile amd-instinct --explain-skips
fab bench --bench nccl --collectives allreduce,alltoall --sizes 8M,2G
fab burnin --minutes 1440
fab baseline --out baselines/amd-instinct.json
# after a change:
fab diff --baseline baselines/amd-instinct.json
```

A red `fab diff` row stops the rollout; a `skip` is explained by a substrate the fabric does not
have, and an unexplained skip is a red. The run directory, the design request, the baseline and the
post-change gate report go into the change record; the lesson lands in a gate, a practice or a
module, never in a slide.
