# Hardware matrix: the parts, and what each one lets `fab` prove

This page is the parts-level companion to `docs/sizing-limits.md`. It says what each class
of silicon is *for* in an AI fabric, what `fab` reads from it, and which gate judges it.
It deliberately stops short of SKU charts: **the box is the source of truth**, and every row
below names the probe key that decides the claim. A datasheet number that the box does not
report is a design intent, recorded in `config/fabric_design.json`, never a measurement.

## Accelerators

| class | intra-node interconnect | host link | what `fab` reads | gate that judges it |
|---|---|---|---|---|
| NVIDIA data-centre (Ampere → Blackwell generations) | NVLink + NVSwitch: 4th-gen NVLink ≈ 900 GB/s per GPU bidirectional, 5th-gen ≈ 1.8 TB/s; a full NVSwitch domain means **every GPU pair has a direct link** | PCIe Gen4/Gen5 x16, one NIC per GPU behind the same PCIe switch in the 8-wire layout | `nvidia-smi topo -m` link classes (`NV#`, `PIX`, `PXB`, `PHB`, `SYS`), `nvidia-smi nvlink -s`, `lspci -vv` width/gen, per-root-complex grouping from sysfs | `topo.gpu_nvlink_full_mesh` (**block**), `gpu.nvlink_expected` (warn), `gpu.pcie_width` (min 16, **block**), `gpu.pcie_gen` (min 4, **block**), `topo.gpu_per_root` (max 4, warn), `gpu.uuids_unique`, `gpu.driver_uniform` |
| AMD Instinct (MI300-class, MI325-class) | xGMI / Infinity Fabric: 7 links per GPU, ~128 GB/s per link → ~896 GB/s aggregate per GPU; a full mesh means **every pair on its own link** | PCIe Gen5 x16 | `rocm-smi --showtopo` (+ `--showlinks`), `rocminfo`, `amd-smi static`; the matrix parser accepts `XGMI`, `PXMP`, `X` | `topo.gpu_xgmi_full_mesh` (**block**), `gpu.pcie_width`, `sw.rocm` + `sw.gpu_driver` |
| Consumer / workstation cards (GeForce, RTX-pro class) | **no NVLink** on current generations | PCIe, often x8 electrically on an x16 slot, **no P2P over PCIe** on current consumer parts, no GPUDirect RDMA | the link table reports `PIX`/`PXB`/`PHB`/`SYS` only, `nvidia-smi nvlink -s` says no device, `p2p` in the bench artifact resolves to `pci`/`unknown` | the mesh gates **fail** by design: a card with no direct GPU-GPU link cannot pass a GPU-node profile, and the `nccl.sh` bench reports `p2p: pci`, so the bus-bandwidth numbers are read against the PCIe ceiling, not the NVLink one |
| Accelerator-less CPU nodes | none | PCIe | `gpu.count = 0` | `sw.driver_present` warns; the `gpu-node` profile is the wrong profile, and `fab` says so through a `skip` with a reason |

Three consequences that are worth stating out loud:

- **Consumer cards are a different fabric class, not a cheap data-centre card.** No P2P means
  NCCL stages through shared memory; the bench records that (`p2p`), the PCIe table in
  `docs/sizing-limits.md` is the ceiling, and a multi-GPU training job on them is a
  host-copy benchmark.
- **A full mesh is a property, not a model number.** `topo.gpu_nvlink_full_mesh` /
  `topo.gpu_xgmi_full_mesh` are computed from the vendor's own link table (min fan-out ≥ 1
  per GPU, all pairs direct, ≥ 2 GPUs) — a box with a partially-populated NVSwitch domain
  fails, and the failure is the point.
- **The NIC behind the GPU matters more than the GPU model.** `topo.gpu_nic_local_affinity`
  (**block**) fails a node where a GPU has no local NIC: two GPUs share a rail, and the
  collective's tail is that shared port.

## NICs and DPUs

| part | role in the fabric | what `fab` reads | gate |
|---|---|---|---|
| ConnectX-class 200G/400G/800G RoCE NIC | the rail. One per GPU in the 8-wire layout | `node.nic_min_speed_mbps` from sysfs `speed`, MTU, carrier, per-priority byte counters, `rx_*`/`tx_*` error counters, `/sys/class/infiniband/*/fw_ver` | `node.nic_speed` (min 25000, degrade), `net.mtu_jumbo` (min 9000, degrade), `net.rx_counters_clean`, `sw.nic_firmware` |
| BlueField-class DPU | the rail **plus** an Arm side that can own the data path: switchdev eSwitch, representors, OVS-DOCA / `tc`-flower offload, and GPUDirect peermem in front of it | `devlink dev eswitch show`, `devlink port show`, `ovs-appctl dpctl/dump-flows`, `lsmod` for `nvidia_peermem`, `rshim`, ping to the Arm side | `dpu.peermem` (degrade), `dpu.switchdev` (degrade), `dpu.representors` (warn), `dpu.offload_flows` (warn) — see `docs/dpu-matrix.md` |
| 25G edge / management NIC | not a rail. It is how the box is administered and how PXE/telemetry leaves | the same sysfs census, and it is *filtered out* of the rail arithmetic by the GPU-to-NIC pairing | none, deliberately |
| IPU / other vendor offload | same question, different tooling | the DPU probe's `family`, and the checks name the family | `dpu.present` skips when no offload-class device is in `lspci` |

`fab` never claims a part number. `dpu.devices[].dpu_capable` and `family` come from
`lspci -nnv`, and the checks are about **datapath ownership**, not about the label on the box.

## Switches, by radix

The table is radix-first, because radix is what `clos_plan` consumes (`docs/sizing-limits.md`).
Vendor families are named at the granularity of "a 64-port 800G box", which is the level at
which the arithmetic is stable. The measured radix is what wins: `switch_radix` counts the
ports the NOS names, `radix + uplinks` is the number that plans tiers.

| switch class | radix (ports of the top rate) | 2-tier node count | role | what `fab` reads |
|---|---|---|---|---|
| 51.2 T leaf/spine (64 × 800G, or 128 × 400G) | 64 | 2,048 | the workhorse 2-tier layer at 400G/800G | port count and speed, LLDP neighbours, per-port counters, ECN/PFC presence from the NOS capture |
| 102.4 T (128 × 800G) | 128 | 8,192 | the tier-2 answer past radix 64 | as above, plus the uplink split |
| IB NDR (64 × 400G) / XDR (64-128 × 800G) | 64-128 | 2,048-8,192 | a rail fabric with subnet management instead of Ethernet | the vendor's `sminfo`/`show smp`/`ibstat` captures, `sw.fabric_manager` on the hosts |
| 25/100G L3 leaf in the general-purpose fabric | 32-64 | n/a | the tenant/edge layer: VXLAN/EVPN, route reflectors | the VTEP census: VXLAN devices, VNI↔VTEP radix, BUM groups, EVPN routes, FDB |
| A NOS that speaks no automation | any | n/a | a box `fab` can only read through a CLI | the vendor template's command list, and the honest `nos-matrix` row: `docs/nos-matrix.md` |

`topo.link_discovery` (min 1, degrade) is the gate that says "LLDP named the far end";
without it the whole underlay description is a guess, and `fab model` lists it as a gap
(`docs/fabric-models.md`).

## Standards in force, and why each one is in a probe

| standard | what it buys | where `fab` sees it |
|---|---|---|
| RoCEv2 (with PFC + ECN) | lossless-ish Ethernet for RDMA: the collective runs at wire rate | `dpu.roce_traffic_class`, the per-priority byte counters (`rx_prio3_bytes`), `net.rx_counters_clean`, PFC/ECN presence in the tenancy QoS census |
| IBTA (NDR 400G, XDR 800G) | credit-based lossless links, subnet manager, adaptive routing | `sw.fabric_manager`, the IB device census, `ibstat`/`sminfo` captures |
| IEEE 802.3cd / -cu / -df / -dj | 100G/200G/400G/800G per lane generations (50G → 100G PAM4 per lane), the 2 km and 500 m reach classes | the negotiated `speed` in sysfs vs the design's `nic_gbps`: a port that negotiated a generation down is `node.nic_speed`, not an invoice problem |
| 224G/lane (1.6T optics, OSFP-XD) | the generation that makes radix 128 at 800G cheap | the design file's `radix_options`, and `sw.nic_firmware` for the module/firmware skew |
| QSFP-DD / OSFP form factors | the power and thermal envelope of a rail port (see the optics table in `sizing-limits`) | transceiver presence and type from `ethtool -m`-class census, module counters |
| MLAG / LACP / ECMP | the multi-homed node, and the hash that decides whether a rail is balanced | `topo` link rows, the 8-wire pairing, and the `alltoall` measurement, which is the test that finds hash polarisation |
| VXLAN + EVPN (RFC 7348/8365) | the tenant overlay on top of the underlay | `overlay.json`: VNI↔VTEP radix, BUM fan-out, type-5 routes, IRB MAC uniformity (`docs/overlay.md`, `docs/multitenant.md`) |
| PTP (IEEE 1588, linuxptp) | one clock across the fabric, so a stall has a timestamp all parties trust | `sw.linuxptp`, `ptp.clock_source` gate, the `phc`/`phc2sys` census |
| UALink / UEC / scale-up-vs-scale-up Ethernet | the future intra-node scale-up layer: **design intent today, not a measurement** | `config/fabric_design.json` only; `fab` will not gate on a standard the box does not implement |

## Anti-claims: what the matrix refuses to say

- It does not assert a part number, a firmware version, or a link rate from a model name.
- It does not call a device a DPU because it is a BlueField: it asks whether the eSwitch is
  in switchdev mode, whether representors exist, and whether flows are in hardware.
- It does not call a fabric "400G" because the NICs are 400G: the gate is the *measured*
  bus bandwidth (`bench.allreduce_busbw`) against the *measured* rail aggregate.
- It does not treat an unmeasured thing as passing. A NOS with no automation gets a row in
  `nos-matrix`, its gates get `skip`, and the summary line counts the skips.
