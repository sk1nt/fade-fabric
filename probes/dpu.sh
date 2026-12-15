#!/bin/sh
# fade-fabric DPU / SmartNIC census: BlueField, Pensando, IPU, and the offload
# paths a GPU fabric depends on (switchdev, representors, OVS offload, GDR, NVMf).
#
#   ssh <gpu node> 'sh -s' < probes/dpu.sh          # host side
#   ssh root@192.168.100.2 'sh -s' < probes/dpu.sh  # BlueField Arm side (same script)
#
# Emits exactly one JSON object, schema fade-fabric.facts.v1, sections `dpu` and
# `gdr`. Same contract as probes/facts.sh: POSIX sh, no install, read-only, every
# key present, absence reported as skip(reason) and never invented.
#
# mlxconfig / flint / mlx5 debugfs need root; without it those keys come back empty
# and the section stays `ok` with a note, because a non-root census is still a census.

CAP=65536
HOST=$(uname -n 2>/dev/null || echo unknown)
NOW=$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)

TRUNC=0
SEC_TRUNC=0
FIRST_SEC=1
FIRST_KEY=1

has() { command -v "$1" >/dev/null 2>&1; }
exists() { [ -e "$1" ]; }

esc() {
  tr -d '\000-\010\013\014\016-\037\177' \
    | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' \
    | awk 'BEGIN{ORS=""} {printf "%s\\n", $0}'
}

# esc1: esc, minus the trailing \n the line joiner adds. Single-token values
# (host, timestamp, status) carry no decorative whitespace in the artifact.
esc1() { esc | sed -e 's/\\n$//'; }

cap() {
  out=$("$@" 2>&1 | head -c "$CAP")
  if [ "${#out}" -ge "$CAP" ]; then TRUNC=1; fi
  printf '%s' "$out"
}

run() {
  out=$(sh -c "$*" 2>&1 | head -c "$CAP")
  if [ "${#out}" -ge "$CAP" ]; then TRUNC=1; fi
  printf '%s' "$out"
}

start() {
  if [ "$FIRST_SEC" = 1 ]; then FIRST_SEC=0; else printf ','; fi
  FIRST_KEY=1
  SEC_TRUNC=0
  printf '"%s":{"status":"%s"' "$1" "$2"
  if [ -n "${3:-}" ]; then
    printf ',"reason":"'
    printf '%s' "$3" | esc1
    printf '"'
  fi
  printf ',"data":{'
}

kv() {
  if [ "$FIRST_KEY" = 1 ]; then FIRST_KEY=0; else printf ','; fi
  printf '"%s":"' "$1"
  printf '%s' "${2:-}" | esc
  printf '"'
}

end() {
  printf '}'
  if [ "$TRUNC" = 1 ]; then SEC_TRUNC=1; fi
  printf ',"truncated":%s}' "$SEC_TRUNC"
  TRUNC=0
}

printf '{"schema":"fade-fabric.facts.v1","host":"'
printf '%s' "$HOST" | esc1
printf '","collected_at":"'
printf '%s' "$NOW" | esc1
printf '","sections":{'

# --- dpu: is there a DPU here, in which mode, and who owns the eSwitch
DPU_LSPCI=$(run "lspci -nn -D 2>/dev/null | grep -iE 'bluefield|pensando|netxtreme|netronome|quickchip|connectx|infiniband [0-9a-f]{4}:|mellanox|amd.*dpu|xilinx.*alarm' | head -40")
if ! has lspci; then
  start dpu skip "lspci absent: no offload-device claim is made"
  kv install_hint "pciutils (lspci), iproute2 (devlink/tc/ip), openvswitch (ovs-vsctl), mft (mlxconfig/flint/mlxfwmanager)"
  end
else
  start dpu ok
  kv lspci_offload_devices "$DPU_LSPCI"
  # A BlueField is a DPU only when its Arm side is enabled: INTERNAL_CPU_MODEL.
  kv mlxconfig_internal_cpu "$(run 'command -v mlxconfig >/dev/null 2>&1 && for d in $(lspci -D 2>/dev/null | grep -iE "bluefield|connectx" | awk "{print \$1}" | head -4); do printf "== %s ==\n" "$d"; mlxconfig -d $d -q 2>/dev/null | grep -iE "INTERNAL_CPU_MODEL|INTERNAL_CPU_ESWITCH_MANAGER|INTERNAL_CPU_IB_VPORT0|INTERNAL_CPU_PAGE_SUPPLIER|INTERNAL_CPU_OFFLOAD_ENGINE|PCI_SWITCH_MODEL|NUM_OF_PLANES"; done')"
  kv flint "$(run 'command -v flint >/dev/null 2>&1 && for d in $(ls /dev/mst/mt*pciconf* 2>/dev/null | head -3); do printf "== %s ==\n" "$d"; flint -d $d -q 2>/dev/null | head -22; done; cat /etc/mlnx-release 2>/dev/null; ls -d /opt/mellanox/doca/applications 2>/dev/null && cat /opt/mellanox/doca/applications/README* 2>/dev/null | head -5')"
  kv mlxfwmanager "$(run 'command -v mlxfwmanager >/dev/null 2>&1 && mlxfwmanager --query 2>/dev/null | head -40')"
  kv devlink_devices "$(run 'command -v devlink >/dev/null 2>&1 && devlink dev show 2>/dev/null; devlink dev param show 2>/dev/null | grep -iE "eswitch|flow_rules|enable_roce" | head -20')"
  # legacy vs switchdev is the single most consequential DPU setting on this box.
  kv eswitch_mode "$(run 'command -v devlink >/dev/null 2>&1 && for d in $(devlink dev show 2>/dev/null | grep pci | head -6); do printf "== %s ==\n" "$d"; devlink dev eswitch show $d 2>&1 | head -3; done')"
  kv devlink_ports "$(run 'command -v devlink >/dev/null 2>&1 && devlink port show 2>/dev/null | head -60')"
  # Representors (pf0hpf, pf0vf3, en3f0pf0sf100) are the host-side handles of the
  # DPU eSwitch: their presence proves switchdev is in use.
  kv representors "$(run 'for p in /sys/class/net/*/phys_port_name; do [ -e "$p" ] || continue; v=$(cat $p 2>/dev/null); case "$v" in *hpf*|*vf[0-9]*|*sf[0-9]*|*pf[0-9]*sf*) printf "%s=%s\\n" "$(basename $(dirname $(dirname $p)))" "$v";; esac; done | head -40')"
  kv phys_port_names "$(run 'for p in /sys/class/net/*/phys_port_name; do [ -e "$p" ] || continue; printf "%s=%s " "$(basename $(dirname $(dirname $p)))" "$(cat $p 2>/dev/null)"; done')"
  kv sriov "$(run 'for p in /sys/class/net/*/device/sriov_numvfs; do [ -e "$p" ] || continue; printf "%s=%s " "$(basename $(dirname $(dirname $p)))" "$(cat $p 2>/dev/null)"; done; ip -d link show 2>/dev/null | grep -oE "vf [0-9]+ " | sort -u | head -8; command -v mlxprivstab >/dev/null 2>&1 && echo mlxprivstab-present')"
  kv ovs "$(run 'command -v ovs-vsctl >/dev/null 2>&1 && ovs-vsctl -t 5 show 2>/dev/null | head -60; ovs-vsctl -t 5 get Open_vSwitch . external_ids:doca-support 2>/dev/null; ovs-vsctl -t 5 get Open_vSwitch . external_ids:hw-offload 2>/dev/null; ovs-vsctl -t 5 list Open_vSwitch . 2>/dev/null | grep -E "doca|hw_offload|dpdk|vhost" | head -10')"
  kv ovs_offloaded_flows "$(run 'command -v ovs-appctl >/dev/null 2>&1 && ovs-appctl dpctl/dump-flows -m 2>/dev/null | grep -c "dp:doca\|dp:offloads\|packet_type" ; ovs-appctl dpctl/show 2>/dev/null | head -12; ovs-appctl coverage/show 2>/dev/null | grep -iE "doca|offload" | head -8')"
  kv tc_offload "$(run 'for d in $(ls /sys/class/net 2>/dev/null | head -8); do n=$(tc -s filter show dev $d ingress 2>/dev/null | grep -c flower); [ "$n" != 0 ] && printf "%s ingress flower=%s\n" "$d" "$n"; done; tc -s filter show dev $(ls /sys/class/net 2>/dev/null | head -1) ingress 2>/dev/null | head -12')"
  kv ipsec_offload "$(run 'ip x policy count 2>/dev/null | head -6; ip -s x state 2>/dev/null | grep -icE "offload|hw" ; command -v strongswan >/dev/null 2>&1 && strongswan statusall 2>/dev/null | head -12')"
  # Arm side of a BlueField, seen from the host: rshim plus the usb0/rshim management IP.
  kv rshim "$(run 'ls -l /dev/rshim* 2>/dev/null | head -10; ls /opt/mellanox/rshim* 2>/dev/null | head -6; cat /sys/kernel/debug/rshim/ver 2>/dev/null; systemctl is-active rshim 2>/dev/null; dmesg 2>/dev/null | grep -i rshim | tail -4')"
  kv arm_side_reachable "$(run 'for ip in 192.168.100.2 192.168.100.1; do if ping -c1 -W1 $ip >/dev/null 2>&1; then printf "%s reachable " "$ip"; fi; done; ip -br addr show usb0 2>/dev/null; ip -br addr show tmfifo_net0 2>/dev/null')"
  kv dpu_services "$(run 'for s in rshim mst openvswitch switch-manager doca-monitoring nvidia-imex; do v=$(systemctl is-active $s 2>/dev/null); printf "%s=%s " "$s" "${v:-unknown}"; done')"
  kv kernel_modules "$(run 'lsmod 2>/dev/null | grep -iE "mlx5|mlxf|ib_core|rdma|mlx_compat|vfio|idxd|dpa|auxiliary|nexus" | head -24')"
  kv dpa_app "$(run 'command -v dpa-appctl >/dev/null 2>&1 && dpa-appctl list 2>/dev/null | head -12; ls /sys/class/infiniband/*/device/dpa 2>/dev/null | head -6; cat /sys/class/infiniband/*/device/dpa_family 2>/dev/null')"
  kv mlx5_debugfs "$(run 'ls /sys/kernel/debug/mlx5/ 2>/dev/null | head -12; for d in /sys/kernel/debug/mlx5/*/cmdif*; do [ -e "$d" ] && printf "%s=%s\\n" "$d" "$(cat $d 2>/dev/null)"; done | head -6')"
  kv roce_traffic_class "$(run 'for d in /sys/class/infiniband/*/tc/1/traffic_class; do [ -e "$d" ] && printf "%s=%s " "$d" "$(cat $d 2>/dev/null)"; done; command -v cma_roce_mode >/dev/null 2>&1 && for d in $(ibv_devices 2>/dev/null | awk "{print \$1}"); do printf "%s=%s " "$d" "$(cma_roce_mode -d $d 2>/dev/null)"; done')"
  end
fi

# --- gdr: GPUDirect RDMA / Storage, NVMe-oF, and GPU partitioning for tenants
start gdr ok
kv peermem "$(run 'lsmod 2>/dev/null | grep -iE "nvidia_peermem|peermem|memfd_ionav|nvidia" | head -12; ls /sys/kernel/mm/memory_peers 2>/dev/null; cat /sys/kernel/mm/memory_peers/nv_mem/version 2>/dev/null; modinfo nvidia_peermem 2>/dev/null | head -4')"
kv gds "$(run 'for t in /usr/local/cuda*/gds/tools; do ls $t 2>/dev/null | head -8; [ -x "$t/dam.sh" ] && $t/dam.sh auto 2>&1 | head -20; [ -x "$t/gdscheck" ] && $t/gdscheck -p 2>&1 | head -30; done; cat /usr/local/cuda*/share/cufile.json 2>/dev/null | head -40')"
kv gdr_pci_atomics "$(run 'command -v lspci >/dev/null 2>&1 && for b in $(lspci -D 2>/dev/null | grep -iE "vga|3d controller|nvidia" | awk "{print \$1}" | head -4); do printf "== %s ==\n" "$b"; lspci -vv -s $b 2>/dev/null | grep -E "DevCtl:|KernelDir|KernelTunable" | head -4; done; cat /proc/driver/nvidia/params 2>/dev/null | grep -iE "RegistryDwords|EnablePCIeGen" | head -4')"
kv nvme_of "$(run 'command -v nvme >/dev/null 2>&1 && nvme list -o json 2>/dev/null | head -c 8000; nvme list-subsys 2>/dev/null | head -20; cat /etc/nvme/hostnqn 2>/dev/null; ls /etc/nvme/discovery.conf 2>/dev/null && head -6 /etc/nvme/discovery.conf; ls /sys/class/nvme 2>/dev/null | head -8')"
kv rdma_resources "$(run 'command -v rdma >/dev/null 2>&1 && rdma resource show 2>/dev/null | head -12; rdma link show 2>/dev/null | head -12; command -v ibv_devinfo >/dev/null 2>&1 && for d in $(ibv_devices 2>/dev/null | awk "{print \$1}"); do printf "== %s ==\n" "$d"; ibv_devinfo -d $d 2>/dev/null | grep -E "link_layer|max_mtu|active_mtu|state|transport_type|node_guid|max_mr" | head -8; done')"
kv ibv_limits "$(run 'command -v ibv_devinfo >/dev/null 2>&1 && ibv_devinfo -v 2>/dev/null | grep -E "max_qp\b|max_cq|max_mr|max_sge|max_pd|max_ah" | head -14')"
kv gpu_compute_mode "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-gpu=index,uuid,mig.mode.current,compute_mode --format=csv,noheader 2>/dev/null | head -16')"
# MIG, MPS and vGPU are how a GPU is shared between tenants; the census records
# which mechanism is on, because the isolation properties differ completely.
kv gpu_partitioning "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -q 2>/dev/null | grep -iE "MIG|MPS|vGPU|Virtualization|Consistency State|Cluster State" | head -20; pgrep -f cuda-mps-control >/dev/null 2>&1 && echo mps-running; nvidia-smi vgpu 2>/dev/null | head -10')"
kv imex "$(run 'command -v nvidia-imex-ctl >/dev/null 2>&1 && nvidia-imex-ctl -q 2>&1 | head -14; systemctl is-active nvidia-imex 2>/dev/null; cat /etc/nvidia-imex/nodes_config.cfg 2>/dev/null | head -8')"
kv multi_node_nvlink "$(run 'nvidia-smi -q -d NVLINK 2>/dev/null | grep -iE "NVLink|Cluster UUID|Consistency" | head -14; ls /dev/nvidia-caps* 2>/dev/null | head -6')"
end
printf '}}\n'
