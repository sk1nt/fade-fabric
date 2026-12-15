# AMD networking — the public record, extracted

Source of this extraction: AMD's own technical documentation, whitepapers, networking
announcements, and the Juniper JVD, read 2026-11-12 through 2026-11-23. Network-related content
only. Every number below is AMD's published number or a public-source reconstruction, not a
measurement by this repo.

## 1. Node wiring and the 400G decision

- Eight backend NICs on an eight-GPU node, **rail-aligned, one NIC adjacent to each GPU**; affinity is
  shown by `rocm-smi --showtopo` and `lstopo`.
- **400G is the advised link**: 200G cards do not avoid the bottleneck, 800G cards are not needed at
  this node shape (AMD's cluster documentation).
- Mandatory platform settings: autoneg off with static speed, PCIe relaxed ordering (NIC and BIOS),
  **ACS disabled** (AMD ships `dis_acs.sh` because the BIOS does not clear OS-level ACS), large BAR,
  `iommu=pt`.

## 2. Congestion control, classic path

- **DCQCN** = ECN marking + PFC, with **CNP on its own highest priority class**. AMD's documented
  QoS: RoCE priority 3 / DSCP 26, CNP priority 7 / DSCP 48, ETS 50/50, three traffic classes
  (non-RoCE / RoCE / CNP). DSCP marking must agree between NIC and switch.

## 3. AINIC — AMD Pensando Pollara 400

- RDMA device `ionic_*`; P4-programmable, UEC-ready.
- A **full RETH is appended to every packet**, so each packet is self-describing; that is what makes
  packet spraying usable while keeping delivery in order at line rate.
- **SACK selective retransmission** instead of RoCEv2 go-back-N.
- **Path-aware congestion control** with per-path state that removes the requirement for a lossless
  network.
- **Rapid fault detection**: sender-based ACK monitoring, receiver-based per-path packet monitoring,
  probe-based verification — path failure found in milliseconds rather than inferred from a
  straggler.
- RCCL wiring: `NCCL_NET_PLUGIN=librccl-anp.so`, GID index 1, `NCCL_PXN_DISABLE=0` so a GPU can use
  NICs under other PCIe switches for multi-rail bandwidth.

## 4. Vulcano 800 and the 2026 networking line

- **Pensando Vulcano 800 AI NIC**: 800G per NIC, **2.4 Tbps per GPU using three NICs per GPU**;
  MRC (multi-rail congestion) co-developed with OpenAI (ASIC line from AMD's 2026 networking
  announcements).
- **Front-end: Pensando Salina DPU** — AMD's comparison is 1.4× BlueField-3 packet rate, returning
  up to 22 CPU cores per server, with DPU-managed NVMe used to extend KV cache for million-token
  contexts.
- **Scale-up: UALoE inside Helios** — 72 Instinct MI455X on a single-hop domain, **260 TB/s
  aggregate, 31 TB HBM4**, 18 UALoE stations per GPU spread across separate switch trays so one tray
  event does not end the unified GPU domain; run by **AMD Fabric Manager + AMD Fabric OS**
  (provisioning, placement, telemetry, fault recovery) and partitioned into **vPods**. This is the
  next-generation scale-up domain; the sheets in `designs/` model the scale-out plane only.

## 5. UEC timeline

| revision | date |
|---|---|
| 1.0 | 2025-06-11 |
| 1.0.1 | 2025-09-05 |
| 1.0.2 | 2026-01-28 |
| 1.0.3 | 2026-07-16 |
| 1.1 | 2026-10-12 (current) |

AMD claims first-to-market UEC support, on Pollara.

## 6. The InfiniBand path (supported, not native)

- **MI200/MI100**: Broadcom 200G plus **NVIDIA ConnectX-6, listed RoCE v2 / InfiniBand**.
- **MI300X/MI325X**: Pollara 400, Broadcom P2200G / P1400GD / N1400GD / N2200G (RoCE v2) **plus NVIDIA
  ConnectX-7, RoCE v2 / InfiniBand**.
- **MI350X/MI355X**: the validated list is **Pollara 400 and Broadcom 400G, RoCE v2 only** — no
  InfiniBand card on the current generation's list.
- GPUDirect RDMA is named by AMD as **peer-mem** in the NIC driver package; AMD's multi-node guide
  builds OFED perftest with `./configure --enable-rocm --with-rocm=/opt/rocm -D__HIP_PLATFORM_AMD__`
  and runs `ib_write_bw --use_rocm=<gpu>`. Without peer-mem/DMA-BUF, GPU traffic stages through host
  memory and the bandwidth and CPU cost show up.
- Operations: `ibstat` / `ibstatus` / `ibdiagnet`; an IB switch needs a **subnet manager** (OpenSM on
  a host, or NVIDIA Fabric Manager).
- Position line, kept because it is the right frame: **"InfiniBand is a product;
  Ethernet is a program."** IB buys performance in a package and buys the vendor; Ethernet buys
  supply chain, multi-vendor pricing and the operational skills the customer already has.

## 7. Switches and NOS

- AMD's RoCE guide walks **Dell SONiC, Arista EOS, Juniper Junos, Cisco**.
- **Juniper JVD** validates MI300X with Thor2 and Pollara NICs on **QFX5220/5230/5240/5241 plus
  PTX10008** under **Juniper Apstra**: three-stage IP Clos, rail-optimized stripe, eBGP + ECMP with
  dynamic/global/adaptive load balancing, DCQCN with ECN and optional PFC, 8×400GE per GPU server on
  the backend and 1×100GE on the frontend.
- Two names checked and **not public** (404 on AMD docs and GitHub, 2026-11-12): ClusterDNA and
  slurmlir. The public equivalents are Omnistat + DME + TraceLens + CVS/CVF.

## 8. Fabric sizing arithmetic (AMD's Vulcano cost footnote)

For 32,000 GPUs on a 1.6T fat-tree:

| item | 400G design | 800G alternative |
|---|---|---|
| leaf switches | 1,000 | — |
| spine switches | 500 | — |
| NIC optics | 32,000 | 64,000 |
| MPO trunks | 128,000 | 256,000 |
| fabric cost | $124M | $93M |

The optics and the cabling are the cost and the schedule, and 800G halves the optics count at the
price of the newer NIC generation.

## 9. Acceptance and telemetry (network-adjacent)

- **Per-rail RDMA gate**: `ib_write_bw` GPU↔NIC ≥ 390 Gbps, NIC↔NIC through the switch ≥ 770 Gbps
  bidirectional, PCIe at 32 GT/s x16.
- **Collective gate**: two-node RCCL all-reduce ≥ **304 GB/s on MI300X**, ≥ **350 GB/s on
  MI350X/MI355X**.
- **CVS → AGFHC → CVF** acceptance ladder; CVF `PHASE4_RAIL_COUNT=8` with
  `PHASE4_BW_THRESHOLD=380 Gbps` per rail; **24-hour burn-in**, 100% pass, no thermal throttling,
  power in spec, zero uncorrectable errors.
- **AMD Device Metrics Exporter** covers GPUs and AMD NICs: port counters, FEC and error counts,
  CNP/ECN packet counts, RDMA/QP statistics, `GPU_AFID_ERRORS`, Grafana dashboards, Slurm job labels
  through prolog/epilog. **Omnistat** carries node telemetry with a Lustre and RCCL trace collector;
  **TraceLens** reads PyTorch/JAX/rocprofv3 traces for skew and stragglers. AMD GPU Operator 1.5.1
  and AMD Network Operator 1.2.1 are the Kubernetes path (DRA beta, up to eight virtual GPUs per
  node); Slurm runs Enroot/Pyxis.

## 10. What this file is not

Internal AMD topology, node counts, current lab configuration, gate thresholds, and the identity of
the architecture owner are **not public** and are not asserted here. The sheets in `designs/` are
arithmetic over AMD's published reference shapes; they become claims about AMD only after a census
on an AMD box names the measured value (see `ratification.md`).

## Source attribution

Every bullet above is drawn from AMD's cluster reference guides, the ROCm multi-node
documentation, AMD networking announcements of 2026-07-23, the Juniper JVD, and AMD's public
blogs. Design-side citations are enumerated in `sources.md`.
