# AMD equipment profiles - what AMD publishes, and why it picks each

Generated from `profiles.json` (schema `fade-fabric.amd-profiles.v1`). One row per
published equipment choice. `stated` means AMD's own material makes the claim;
`inferred` means this repo derived it from the published shape. Nothing here is
measured on AMD silicon.

## Summary

| id | family | confidence | profile |
| --- | --- | --- | --- |
| `instinct-mi300x` | accelerator | stated | 8 x MI300X per node, 8 x 400G NICs, one NIC per GPU, rail-optimised; scale-up inside the node on Infinity Fabric (XGMI) |
| `instinct-mi350x-mi355x` | accelerator | stated | 8 x MI350X (air) or MI355X (liquid) per node, same eight-wire 400G shape; the validated NIC list is Pollara 400 and Broadcom 400G, RoCE v2 only |
| `instinct-mi455x-helios` | accelerator | stated | 72 x MI455X per Helios rack on a single-hop UALoE domain: 260 TB/s aggregate, 31 TB HBM4, 18 UALoE stations per GPU spread across separate switch trays |
| `ainic-pollara-400` | smartnic | stated | AMD Pensando Pollara 400 AI NIC (ionic_*), P4-programmable, UEC-ready: full RETH on every packet, SACK retransmission, packet spraying, path-aware congestion control,... |
| `ainic-vulcano-800` | smartnic | stated | AMD Pensando Vulcano 800 AI NIC: 800G per NIC, 2.4 Tbps per GPU using three NICs per GPU, MRC co-developed with OpenAI |
| `dpu-salina` | dpu | stated | AMD Pensando Salina DPU for the server front-end: programmable packet processing, host CPU offload, DPU-managed NVMe for KV-cache extension |
| `eight-wire-400g-roce` | network | stated | 8 x 400G per node, rail-aligned, one NIC per GPU; DCQCN with ECN + PFC, CNP on priority 7, RoCE DSCP 26 / CNP DSCP 48, ETS 50/50; autoneg off, PCIe relaxed ordering, A... |
| `ualoe-helios-scaleup` | fabric | stated | UALoE single-hop scale-up domain inside a Helios rack, 18 stations per GPU across separate switch trays, partitioned into vPods |
| `fabric-manager-fabric-os` | control-plane | stated | AMD Fabric Manager + Fabric OS: provisioning, placement, telemetry and fault recovery for the UALoE scale-up domain; vPod partitioning |
| `dme-omnistat-tracelens` | software | stated | AMD Device Metrics Exporter (GPU and NIC: port counters, FEC, CNP/ECN, RDMA/QP, GPU_AFID_ERRORS, Slurm JOB_ID), Omnistat, TraceLens |
| `rocm-primus-atom` | software | stated | ROCm + PyTorch distributed, RCCL with NCCL-compatible knobs, Primus orchestration (preflight, benchmark), ATOM kernels |
| `cvs-agfhc-cvf` | validation | stated | CVS platform check -> AGFHC recipe ladder -> CVF on Kubernetes; per-rail 390 Gbps GPU-to-NIC and 770 Gbps NIC-to-NIC floors; 24-hour burn-in |
| `juniper-jvd-reference` | integration | stated | Juniper JVD: Thor2 and Pollara NICs on QFX5220/5230/5240/5241 plus PTX10008 under Apstra; three-stage IP Clos, rail-optimised stripe, eBGP + ECMP, DCQCN with ECN and o... |
| `ib-connectx-profile` | network | stated | InfiniBand through NVIDIA ConnectX-6/7 on MI200 -> MI325X; peer-mem (GPUDirect RDMA) in the NIC driver; ibstat/ibdiagnet; a subnet manager (OpenSM or NVIDIA Fabric Man... |

## `instinct-mi300x`

**Family** `accelerator`. **Confidence** stated.

**Profile.** 8 x MI300X per node, 8 x 400G NICs, one NIC per GPU, rail-optimised; scale-up inside the node on Infinity Fabric (XGMI)

**AMD's stance.** AMD makes the eight-GPU, eight-NIC, rail-optimised node the unit of design and advises 400G per NIC: 200G is not enough to avoid bottlenecks at this shape and 800G is not needed. The acceptance bar is a measured 2-node RCCL all-reduce (the MI300X guide's 304 GB/s class), not a datasheet.

**Choose when.** Training or inference on ROCm where the model or batch must stay resident and the estate runs Ethernet scale-out.

**Not when.** An InfiniBand-only fabric, or an FP64-heavy HPC partition that belongs on the MI300A/MI430X convergence line.

| alternative | AMD's stated reason |
| --- | --- |
| InfiniBand spine | Validated through ConnectX-7 on MI300X (RoCE v2 / InfiniBand on AMD's list), but AMD's own RoCE guide says Ethernet can deliver speeds comparable to InfiniBand at lower cost; IB buys the vendor and the subnet-manager model. |

**Gates that carry it.** `gpu.count`, `gpu.pcie_width`, `gpu.pcie_gen`, `topo.rail_wiring`, `topo.gpu_nic_locality`, `net.mtu_jumbo`, `node.nic_speed`, `bench.allreduce_busbw`, `sw.collective_library`

**Sources.** D1, D2, D5

## `instinct-mi350x-mi355x`

**Family** `accelerator`. **Confidence** stated.

**Profile.** 8 x MI350X (air) or MI355X (liquid) per node, same eight-wire 400G shape; the validated NIC list is Pollara 400 and Broadcom 400G, RoCE v2 only

**AMD's stance.** For this generation AMD's validation matrix drops InfiniBand entirely: the documented NICs are Pollara 400 and Broadcom 400G, RoCE v2 only. The 2-node all-reduce reference moves from the 304 to the 350 GB/s class, and the node power class decides air versus liquid.

**Choose when.** Ethernet scale-out at the current generation, with liquid cooling where the node power class requires it.

**Not when.** An InfiniBand-only requirement: no IB card is on this generation's validated list.

| alternative | AMD's stated reason |
| --- | --- |
| ConnectX-7 InfiniBand | Validated on MI300X/MI325X, not on MI350X/MI355X; AMD's documented path for the current generation is Ethernet. |

**Gates that carry it.** `gpu.count`, `gpu.pcie_width`, `gpu.pcie_gen`, `topo.rail_wiring`, `topo.gpu_nic_locality`, `net.mtu_jumbo`, `node.nic_speed`, `bench.allreduce_busbw`, `burnin.temp`, `burnin.throttle`

**Sources.** D1, D2, D3, D5

## `instinct-mi455x-helios`

**Family** `accelerator`. **Confidence** stated.

**Profile.** 72 x MI455X per Helios rack on a single-hop UALoE domain: 260 TB/s aggregate, 31 TB HBM4, 18 UALoE stations per GPU spread across separate switch trays

**AMD's stance.** AMD's scale-up answer is an open Ethernet domain (UALoE) that is single-hop across 72 GPUs, with each GPU's stations distributed over separate trays so one tray event does not end the unified domain; provisioning, placement, telemetry and fault recovery run on AMD Fabric Manager and Fabric OS, partitioned into vPods.

**Choose when.** Rack-scale training where the 72-GPU unified domain is the unit and the operator wants an Ethernet-managed scale-up plane.

**Not when.** A fabric this repo's Ethernet Clos model sizes; UALoE is a separate scale-up discipline and is documented here, not modelled.

| alternative | AMD's stated reason |
| --- | --- |
| Proprietary scale-up interconnect | AMD's published design spreads the scale-up stations across trays and manages the domain as Ethernet; the public material does not publish a head-to-head isolation or bandwidth comparison against NVLink. |

**Gates that carry it.** none - documented, not modelled.

**Sources.** D5, D6

## `ainic-pollara-400`

**Family** `smartnic`. **Confidence** stated.

**Profile.** AMD Pensando Pollara 400 AI NIC (ionic_*), P4-programmable, UEC-ready: full RETH on every packet, SACK retransmission, packet spraying, path-aware congestion control, millisecond path-fault detection

**AMD's stance.** AMD's stated approach is to make the NIC smart rather than the network lossless: a full RETH on every packet makes spraying safe at line rate, SACK replaces go-back-N, per-path congestion control removes the lossless-network requirement, and sender-ACK plus receiver per-path probes find a failed path in milliseconds. AMD claims first-to-market UEC support, on Pollara, and UEC 1.1 was published 2026-10-12.

**Choose when.** RoCE or UEC scale-out where PFC/lossless fabric is expensive or operationally fragile, and the NIC is the place to put transport intelligence.

**Not when.** A fabric that requires fixed-function NICs with no P4/plugin path, or an InfiniBand-only switch domain.

| alternative | AMD's stated reason |
| --- | --- |
| Lossless Ethernet (PFC/ECN) with fixed-function NICs | AMD's published claim is that full RETH, SACK and path-aware CC remove the lossless-network requirement; the NIC, not the fabric, absorbs the transport logic. |

**Gates that carry it.** `node.nic_speed`, `topo.rail_wiring`, `topo.gpu_nic_locality`, `bench.overlay_pmtu`, `bench.overlay_rtt`

**Sources.** D5

## `ainic-vulcano-800`

**Family** `smartnic`. **Confidence** stated.

**Profile.** AMD Pensando Vulcano 800 AI NIC: 800G per NIC, 2.4 Tbps per GPU using three NICs per GPU, MRC co-developed with OpenAI

**AMD's stance.** AMD buys per-GPU bandwidth with three 800G NICs per GPU rather than one faster link, and pairs the NIC with MRC. AMD's own fabric footnote for 32,000 GPUs prices the 800G alternative with twice the optics and trunks (64,000 / 256,000 versus 32,000 / 128,000) and a lower fabric cost ($93M versus $124M).

**Choose when.** The next-generation per-GPU bandwidth budget, where the rail can be three NICs wide and the NIC optics count is accepted.

**Not when.** A 400G-class node shape (the MI300X/MI350X profiles), where three NICs per GPU is not the published wiring.

| alternative | AMD's stated reason |
| --- | --- |
| One 400G NIC per GPU | AMD's published 2.4 Tbps per GPU figure requires three 800G NICs; the 400G shape is the previous generation's rail. |

**Gates that carry it.** `node.nic_speed`, `topo.rail_wiring`, `bench.overlay_pmtu`, `domain.degraded_zero`, `sw.stackset_converged`

**Sources.** D5

## `dpu-salina`

**Family** `dpu`. **Confidence** stated.

**Profile.** AMD Pensando Salina DPU for the server front-end: programmable packet processing, host CPU offload, DPU-managed NVMe for KV-cache extension

**AMD's stance.** AMD positions Salina on packet rate and CPU return: 1.4x BlueField-3 packet rate and up to 22 CPU cores returned per server, with DPU-managed NVMe extending KV cache for million-token contexts.

**Choose when.** Front-end, storage and security offload where host cores are the constraint and the DPU is programmable.

**Not when.** A front-end that must be indistinguishable from the vendor's fixed-function NIC line, or a site with no programmable DPU operational model.

| alternative | AMD's stated reason |
| --- | --- |
| NVIDIA BlueField-3 DPU | AMD's published comparison is 1.4x packet rate and up to 22 CPU cores returned per server, plus DPU-managed NVMe for KV cache. |

**Gates that carry it.** `dpu.peermem`, `dpu.switchdev`, `dpu.representors`, `dpu.offload_flows`, `domain.degraded_zero`

**Sources.** D5

## `eight-wire-400g-roce`

**Family** `network`. **Confidence** stated.

**Profile.** 8 x 400G per node, rail-aligned, one NIC per GPU; DCQCN with ECN + PFC, CNP on priority 7, RoCE DSCP 26 / CNP DSCP 48, ETS 50/50; autoneg off, PCIe relaxed ordering, ACS disabled, iommu=pt

**AMD's stance.** AMD's node guidance is 400G, rail-aligned, with the platform settings that make RDMA reliable (autoneg off, relaxed ordering, ACS disabled, iommu=pt), and DCQCN with CNP on its own priority class. DSCP marking must agree between NIC and switch.

**Choose when.** Any eight-GPU node at the 400G generation; it is the published rail and the default this repo's sheets size.

**Not when.** A 200G rail (AMD says it does not avoid the bottleneck) or an 800G rail at a shape AMD says does not need it.

| alternative | AMD's stated reason |
| --- | --- |
| 200G per NIC | AMD states 200G cards are not sufficient to avoid bottlenecks at the eight-GPU node shape. |
| 800G per NIC | AMD states 800G cards are not needed at this node shape; the 800G profile is Vulcano 800 for the next generation. |

**Gates that carry it.** `topo.rail_wiring`, `topo.gpu_nic_locality`, `node.nic_speed`, `net.mtu_jumbo`, `net.rx_counters_clean`, `bench.overlay_pmtu`

**Sources.** D1, D5

## `ualoe-helios-scaleup`

**Family** `fabric`. **Confidence** stated.

**Profile.** UALoE single-hop scale-up domain inside a Helios rack, 18 stations per GPU across separate switch trays, partitioned into vPods

**AMD's stance.** AMD runs scale-up as an Ethernet domain with the stations spread across trays, so a single tray event is a degraded domain, not a dead one, and the domain is partitioned into vPods rather than one tenant per rack.

**Choose when.** The Helios generation, where the rack is the unified domain and the operator accepts Ethernet as the scale-up transport.

**Not when.** Any node that is still on Infinity Fabric (XGMI); this repo's sheets stay on the node-level scale-up and do not model UALoE.

| alternative | AMD's stated reason |
| --- | --- |
| Infinity Fabric (XGMI) node scale-up | AMD keeps XGMI inside the node for the MI300X/MI350X generations; UALoE is the published next-generation extension across a Helios rack. |

**Gates that carry it.** `domain.degraded_zero`, `sw.stackset_converged`

**Sources.** D5

## `fabric-manager-fabric-os`

**Family** `control-plane`. **Confidence** stated.

**Profile.** AMD Fabric Manager + Fabric OS: provisioning, placement, telemetry and fault recovery for the UALoE scale-up domain; vPod partitioning

**AMD's stance.** AMD pairs the UALoE hardware with its own control plane rather than handing the scale-up domain to a general-purpose orchestrator; placement, telemetry and fault recovery are named as its functions.

**Choose when.** A Helios rack where the scale-up domain needs an owner and vPods are the tenancy unit.

**Not when.** An Ethernet Clos estate this repo maps with `fab map`; Fabric Manager is documented, not integrated.

_No published alternative named: this is a capability, not a comparison._

**Gates that carry it.** `domain.degraded_zero`

**Sources.** D5

## `dme-omnistat-tracelens`

**Family** `software`. **Confidence** stated.

**Profile.** AMD Device Metrics Exporter (GPU and NIC: port counters, FEC, CNP/ECN, RDMA/QP, GPU_AFID_ERRORS, Slurm JOB_ID), Omnistat, TraceLens

**AMD's stance.** AMD's observability stack is job-labelled by default and covers the NIC's own counters, not just the GPU: prolog/epilog stamp JOB_ID, and FEC, CNP/ECN, RDMA/QP and GPU_AFID_ERRORS are exported. TraceLens reads PyTorch/JAX/rocprofv3 traces for skew and stragglers.

**Choose when.** An estate where the question is 'which rail, which node, which job', and the answer must come from telemetry rather than the scheduler.

**Not when.** A GPUs-only dashboard with no NIC counters; that is the failure mode AMD's exporter is built against.

_No published alternative named: this is a capability, not a comparison._

**Gates that carry it.** `net.rx_counters_clean`, `sw.components_collected`

**Sources.** D5, C4

## `rocm-primus-atom`

**Family** `software`. **Confidence** stated.

**Profile.** ROCm + PyTorch distributed, RCCL with NCCL-compatible knobs, Primus orchestration (preflight, benchmark), ATOM kernels

**AMD's stance.** AMD's training tool of record is Primus: its launchers preflight the network and seed NCCL_IB_HCA from /sys/class/infiniband, and it runs the collective benchmark as a first-class step. RCCL accepts most NCCL_* variables unchanged, so the operator's skill transfers.

**Choose when.** Training or fine-tuning on AMD accelerators, where the orchestration and collective library are part of the product.

**Not when.** A CUDA-only estate with no ROCm image path; the stack is a port, not a drop-in.

| alternative | AMD's stated reason |
| --- | --- |
| NCCL on NVIDIA | AMD's own multi-node guide says most NCCL_* variables apply unchanged to RCCL; the difference is the implementation and the orchestrator (Primus), not the operator interface. |

**Gates that carry it.** `sw.collective_library`, `sw.driver_present`, `sw.no_version_skew`, `bench.allreduce_busbw`

**Sources.** D2, D4, D5

## `cvs-agfhc-cvf`

**Family** `validation`. **Confidence** stated.

**Profile.** CVS platform check -> AGFHC recipe ladder -> CVF on Kubernetes; per-rail 390 Gbps GPU-to-NIC and 770 Gbps NIC-to-NIC floors; 24-hour burn-in

**AMD's stance.** AMD's acceptance ladder is screen first, then a recipe ladder, then cluster fabric verification: CVS checks the node, AGFHC runs the burn-in recipes, CVF runs the fabric phases with PHASE4_RAIL_COUNT=8 and a per-rail bandwidth threshold, and the intake reference architecture requires a 24-hour burn-in with zero uncorrectable errors.

**Choose when.** Any AMD cluster hand-off; it is the published pass/fail chain and the way a node becomes a service.

**Not when.** A single-node lab with no cluster plane; the per-rail and collective gates have nothing to measure.

_No published alternative named: this is a capability, not a comparison._

**Gates that carry it.** `bench.allreduce_busbw`, `topo.rail_wiring`, `burnin.duration`, `burnin.temp`, `burnin.throttle`, `burnin.xid`

**Sources.** D2, D5

## `juniper-jvd-reference`

**Family** `integration`. **Confidence** stated.

**Profile.** Juniper JVD: Thor2 and Pollara NICs on QFX5220/5230/5240/5241 plus PTX10008 under Apstra; three-stage IP Clos, rail-optimised stripe, eBGP + ECMP, DCQCN with ECN and optional PFC; 8 x 400GE backend, 1 x 100GE frontend

**AMD's stance.** AMD validates the node against a named switch line and NOS under a named intent-based controller (Apstra), with rail-optimised striping and DCQCN. It is the published integration profile a customer can buy rather than an unvalidated combination.

**Choose when.** A Juniper estate where Apstra already owns intent, and the 400G backend / 100G frontend split matches the node.

**Not when.** A non-Juniper fabric; AMD publishes separate guides for Dell SONiC, Arista EOS and Cisco, and this profile is Juniper's.

| alternative | AMD's stated reason |
| --- | --- |
| Dell SONiC / Arista EOS / Cisco | AMD's RoCE guide walks all four; the JVD is the Juniper-specific validation, not the only vendor. |

**Gates that carry it.** `topo.oversubscription`, `topo.link_discovery`, `net.mtu_jumbo`

**Sources.** D5

## `ib-connectx-profile`

**Family** `network`. **Confidence** stated.

**Profile.** InfiniBand through NVIDIA ConnectX-6/7 on MI200 -> MI325X; peer-mem (GPUDirect RDMA) in the NIC driver; ibstat/ibdiagnet; a subnet manager (OpenSM or NVIDIA Fabric Manager)

**AMD's stance.** AMD documents InfiniBand as a supported transport, not a native one: the validated matrix lists ConnectX as RoCE v2 / InfiniBand through MI325X, peer-mem carries GPUDirect RDMA, and AMD's multi-node guide builds perftest with --enable-rocm. The MI350X/MI355X list drops it.

**Choose when.** An existing IB estate on MI200/MI300X/MI325X where the subnet-manager model and SHARP-style in-network reduction already exist.

**Not when.** The MI350X/MI355X generation (RoCE-only validated list), or a site that wants multi-vendor optics.

| alternative | AMD's stated reason |
| --- | --- |
| RoCE Ethernet | AMD's guide says RoCE can deliver speeds comparable to InfiniBand at lower cost; IB buys one vendor's operating model. |

**Gates that carry it.** `node.nic_speed`, `bench.overlay_pmtu`, `bench.overlay_rtt`

**Sources.** D5

## Source registry

- **D1** AMD, Instinct MI300 Series Cluster Reference Architecture Guide, 63916 v1.2, October 2025 - <https://www.amd.com/content/dam/amd/en/documents/instinct-tech-docs/other/instinct-mi300-series-cluster-reference-guide.pdf> (read 2026-11-23)
- **D2** AMD, At-Scale AI Training on AMD Instinct MI350/MI300X Series GPUs, whitepaper, October 2025 - <https://www.amd.com/content/dam/amd/en/documents/products/software-tools/training-at-scale-white-paper.pdf> (read 2026-11-23)
- **D3** AMD, AMD-DriveNets System Reference Architecture (AMD Instinct MI350 Series), RF-72513 v1.0, May 2026 - <https://docs.amd.com/api/khub/documents/s8cRIh7u4FpyINYFCJwsQA/content> (read 2026-11-23)
- **D4** ROCm documentation, Multi-node setup for AI workloads - <https://rocm.docs.amd.com/en/latest/how-to/rocm-for-ai/system-setup/multi-node-setup.html> (read 2026-11-23)
- **D5** AMD networking announcements of 2026-07-23 and the Juniper JVD, via AMD's public documentation and blogs - <https://www.amd.com/en/products/accelerators/instinct.html> (read 2026-11-12)
- **D6** AMD, Our Journey Through 2025 as a Global AI Lab, and Next Steps in 2026 - facility and operating context - <https://www.amd.com/en/blogs/2025/our-journey-through-2025-as-a-global-ai-lab--and-next-steps-in-2.html> (read 2026-11-23)
- **C2** AMD Silo AI, Our Journey Through 2025 as a Global AI Lab, and Next Steps in 2026, 2025-12-31 - <https://www.amd.com/en/blogs/2025/our-journey-through-2025-as-a-global-ai-lab--and-next-steps-in-2.html> (read 2026-11-23)
- **C4** Aerospike, Real-time monitoring of compute grid workloads at AMD - <https://aerospike.com/resources/customer-stories/amd/> (read 2026-11-23)
