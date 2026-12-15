# DPU substrate: what is measured, and what each vendor can prove

A DPU is only worth having if it is **in the datapath**. `fab` does not ask whether a
DPU exists; it asks whether the tenant's packets, the GPU's RDMA and the offloaded flows
are being handled by it. Every claim below is a command in `probes/dpu.sh` and a field in
the artifact's `dpu` section. No field is inferred.

## Gates (profile `dpu-node`, `--profile dpu-node`)

| gate | metric | op | requires | severity | what a fail means |
|---|---|---|---|---|---|
| `dpu.peermem` | `dpu.peermem_loaded` | truthy | `gpu`, `rdma` | degrade | peermem absent: the GPU is not registered for RDMA, so every collective stages through host RAM |
| `dpu.switchdev` | `dpu.switchdev` | truthy | `dpu` | degrade | legacy mode: OVS-DPDK cannot offload, and the "hardware offload" line in the design doc is fiction |
| `dpu.representors` | `dpu.representor_count` | min 1 | `dpu` | warn | zero representors: the host cannot see the eSwitch ports, so the offloaded path is unobservable |
| `dpu.offload_flows` | `dpu.offloaded_flows` | min 1 | `dpu` | warn | zero offloaded flows under OVS: tenant traffic is being forwarded by the kernel |
| `bench.min_busbw` | `bench.min_busbw_gbps` | min 5.0 | `gpu` | degrade | the measured RDMA bus bandwidth is under the floor for the link rate in the artifact |

The `dpu-node` profile also carries the GPU node's baseline gates (`gpu.count`,
`gpu.pcie_width`, `gpu.nccl_present`, `net.memlock_raised`): a DPU node is a GPU node
first, and a switchdev eSwitch does not compensate for an x4 link.

A fabric with no DPU reports every `dpu.*` gate as `skip` with `substrate absent: dpu`.
That is the point: a profile can never invent a pass for hardware that is not there.

## Substrate evidence, by artifact field (`dpu` model in the state artifact)

| field | command behind it | what it proves |
|---|---|---|
| `devices[].dpu_capable`, `devices[].family`, `devices[].bdf` | `lspci -nnv` + `/sys/bus/pci/devices/*/` | the box has a DPU-class device, and which vendor family it is |
| `mode.switchdev` | `devlink dev eswitch show pci/<bdf>` | the eSwitch is represented, so flows can be offloaded |
| `mode.representors[]` | `devlink port show` (`flavour pcisf`) | the host can see the eSwitch ports; the offloaded path is observable |
| `offload.offloaded_flows`, `offload.tc_flower`, `offload.doca` | `ovs-appctl dpctl/dump-flows -m`, `ovs-vsctl get Open_vSwitch . external_ids:doca-capable`, `tc filter show` | traffic is in hardware, with the provider named |
| `gdr.peermem_loaded` | `lsmod`, `/sys/kernel/mm/memory_peers` | GPU memory is registered for RDMA |
| `gdr.gds_tools_present`, `gdr.gds_version` | `ls -d /usr/local/cuda*`, `gdsctrl` | GDS userspace exists; not a claim that GDS is mounted |
| `gdr.nvme_fabrics`, `gdr.nvme_hosts_present` | `nvme list-subsys`, `nvme list` | storage is coming over the fabric |
| `mode.arm_side_reachable` | `ping -c1 192.168.100.2`, `rshim` | the DPU's own Linux answers: somebody can administer it |
| `rshim`, `sriov`, `dpa`, `ipsec_hw`, `imex_active` | `/dev/rshim0`, `sriov_numvfs`, `mlxconfig query`, `ibdev2netdev` | the capabilities the design claims, each one read |
| `rdma_links` | `rdma link show`, `show_gids` | the RDMA device name matches the eSwitch, and a RoCEv2 GID exists |

No field is inferred from a model number. `dpu.check_fail_count` counts the model's own
`checks[]` rows, each of which carries the command that produced it.

The benches add the load side, and they refuse to start on a loaded node:
`nvidia-smi --query-compute-apps=pid` above zero makes `benches/dpu.sh` exit 3 with
`status: rejected` unless `FABRIC_I_KNOW_LOAD_IS_SHARED=1` says the operator accepts the
interference.

## Vendor reality (what each platform can and cannot prove)

| platform | switchdev / offload | GPUDirect RDMA | representors | what `fab` reports |
|---|---|---|---|---|
| NVIDIA BlueField-2/3 | `devlink dev eswitch show` → `mode switchdev`; OVS-DOCA offload (`dp:doca`) | `nvidia_peermem` + `/sys/kernel/mm/memory_peers` | `devlink port show ... flavour pcisf` | full `dpu` section; every gate measurable |
| NVIDIA ConnectX in legacy mode | no eSwitch representation | peermem works for the host GPUs | none | `dpu.switchdev` **fail**: the offload claim is void, the RDMA path still works |
| AMD / Pensando DPU | offload is vDPA/dpdk, not OVS-DOCA | peermem support is platform-specific | none (Pensando model) | `dpu.representors` and `dpu.offload_flows` degrade to skip: the OVS-DOCA evidence does not exist on this platform, so the gates must not pass on it |
| Amazon Nitro | offload is inherent and **invisible** to the guest | not applicable to eSwitch | none | all `dpu.*` gates skip: the virtualisation layer hides the eSwitch, so acceptance must rest on `net.*`, `rdma.*` and the bench |
| Any vendor, DPU with an Arm side | `ping -c1 192.168.100.2` | — | — | `dpu.arm_side_reachable`: if the Arm Linux is not answering, the offload is running on hardware nobody is administering |

The honest rule for a heterogeneous fabric: **a gate passes only on evidence the platform
emits.** A gate that cannot be measured on a vendor is a skip, and the report says so.

## The lesson this section exists for

A GPU node with a BlueField-3 in legacy mode, `nvidia_peermem` loaded, `ib_write_bw`
hitting line rate, and NCCL at 40 GB/s will pass every "is the fabric fast" benchmark.
`dpu.switchdev` fails, `dpu.offload_flows` is 0, and the tenant's VXLAN traffic is being
encapsulated in software by the host kernel while the RDMA traffic runs at line rate. The
fabric is fast and the tenant is slow, on the same cable, in the same artifact.

## The authorities behind the thresholds

`dpu.switchdev`, `dpu.representors` and `dpu.offload_flows` assert what the DOCA
documentation and `devlink(8)` prescribe: offload is hardware-resident flows, an eswitch in
switchdev mode, representor netdevs the host can count. `fab references --search dpu` prints
the sources with the gates behind each; the ledger is
[docs/references.md](references.md#dpu).
