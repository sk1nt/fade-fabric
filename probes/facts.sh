#!/bin/sh
# fade-fabric base census.
#
#   ssh <any linux box> 'sh -s' < probes/facts.sh      # no install, no repo copy
#
# Emits exactly one JSON object on stdout, schema fade-fabric.facts.v1:
#
#   {"schema":...,"host":...,"collected_at":...,"sections":{
#      "<section>": {"status":"ok|skip|fail","reason":<for skip/fail>,"data":{"<key>":"<raw output>"},"truncated":bool}}}
#
# Contract, and the reason the file looks the way it does:
#   POSIX sh only (dash, busybox, EOS/Cumulus/SONiC shells). No bashisms, no arrays.
#   NO `set -e`: a box with no ROCm, no Infiniband and no FRR must still produce a
#   complete, parseable census. A missing tool is a `skip` with a reason, never an
#   abort and never a fabricated value.
#   Read-only. Nothing here writes, installs, loads a module, sets a sysctl, touches
#   a clock, a limit, a link, or a GPU.
#   Every key named in the contract is emitted, even when empty.
#   Output per key is capped; the section reports truncated=true so a reader cannot
#   mistake a clipped capture for a complete one.

CAP=65536
HOST=$(uname -n 2>/dev/null || echo unknown)
NOW=$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)
# Probes run in the box's sh, not bash, and CI's shellcheck gate is written for bash:
# the files must parse under POSIX sh.

exists() { [ -e "$1" ]; }
has() { command -v "$1" >/dev/null 2>&1; }

# JSON-escape stdin: backslash, quote, tab, CR; then one \n per source line.
esc() {
  # control characters (except tab and newline) are dropped, then JSON-escaped:
  # a capture with a stray ESC byte must not make the whole artifact unparseable.
  tr -d '\000-\010\013\014\016-\037\177' \
    | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' \
    | awk 'BEGIN{ORS=""} {printf "%s\\n", $0}'
}

# esc1: esc, minus the trailing \n the line joiner adds. Single-token values
# (host, timestamp, status) carry no decorative whitespace in the artifact.
esc1() { esc | sed -e 's/\\n$//'; }

# cap <cmd...> : run, merge stderr, cap at CAP bytes, note truncation.
cap() {
  out=$("$@" 2>&1 | head -c "$CAP")
  if [ "${#out}" -ge "$CAP" ]; then TRUNC=1; fi
  printf '%s' "$out"
}

# run <shell string> : same capture, for pipelines and loops.
run() {
  out=$(sh -c "$*" 2>&1 | head -c "$CAP")
  if [ "${#out}" -ge "$CAP" ]; then TRUNC=1; fi
  printf '%s' "$out"
}

# Emitter state: the first section and the first key inside it take no leading comma.
FIRST_SEC=1
FIRST_KEY=1

# start <section> <status> [reason]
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

# kv <key> <raw value>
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

# ------------------------------------------------------------------ host
start host ok
kv hostname_uname "$(cap uname -n)"
kv os_release "$(run 'cat /etc/os-release 2>/dev/null || cat /usr/lib/os-release 2>/dev/null')"
kv uptime "$(cap uptime)"
kv boot_cmdline "$(run 'cat /proc/cmdline 2>/dev/null')"
kv timezone "$(run 'cat /etc/timezone 2>/dev/null; readlink /etc/localtime 2>/dev/null')"
kv architecture "$(cap uname -m)"
end

# ------------------------------------------------------------------ kernel
if exists /proc/sys/kernel; then
  start kernel ok
else
  start kernel skip "no /proc/sys/kernel"
fi
kv uname_a "$(cap uname -a)"
kv version "$(cap uname -v)"
kv preempt "$(run 'grep -o "preempt=[a-z]*" /proc/cmdline 2>/dev/null; uname -v | grep -o "PREEMPT_RT"; uname -r')"
kv modules_gpu "$(run 'lsmod 2>/dev/null | grep -iE "nvidia|amdgpu|nouveau|mlx|ib_|rdma|iwarp|kfd" | head -40')"
DMSG=$(run 'dmesg 2>/dev/null | grep -iE "nvidia|nvrm|xid|pcie|aer|iommu|vfio" | tail -40')
if [ -z "$DMSG" ] && ! [ -r /dev/kmsg ]; then
  kv dmesg_errs ""
  kv dmesg_note "dmesg unreadable without privilege on this box: kernel Xid history is unknown, not clean"
else
  kv dmesg_errs "$DMSG"
  kv dmesg_note ""
fi
end

# ------------------------------------------------------------------ cpu
if has lscpu || exists /sys/devices/system/cpu; then
  start cpu ok
else
  start cpu skip "no lscpu and no /sys/devices/system/cpu"
fi
kv lscpu "$(run 'lscpu 2>/dev/null | head -60')"
kv nproc "$(run 'nproc 2>/dev/null || grep -c processor /proc/cpuinfo')"
kv numactl_hardware "$(run 'if command -v numactl >/dev/null 2>&1; then numactl --hardware 2>&1 | head -40; else cat /sys/devices/system/node/possible 2>/dev/null; for n in /sys/devices/system/node/node*; do [ -d "$n" ] || continue; printf "%s cpus=%s size=%s\n" "$(basename $n)" "$(cat $n/cpulist 2>/dev/null)" "$(cat $n/meminfo 2>/dev/null | head -1)"; done; fi')"
kv topology_smt "$(run 'cat /sys/devices/system/cpu/smt/active 2>/dev/null; cat /sys/devices/system/cpu/smt/control 2>/dev/null')"
kv cpufreq "$(run 'cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2>/dev/null; cat /sys/devices/system/cpu/cpu0/cpuidle/state*/name 2>/dev/null | tr "\n" " "')"
end

# ------------------------------------------------------------------ mem
if exists /proc/meminfo; then
  start mem ok
else
  start mem skip "no /proc/meminfo"
fi
kv free "$(run 'free 2>&1 | head -8')"
kv meminfo_key "$(run 'grep -E "^(MemTotal|MemAvailable|HugePages_Total|HugePages_Free|Hugepagesize|Dirty|AnonPages)" /proc/meminfo 2>/dev/null')"
kv memlock_probe "$(run 'printf "memlock_kb=%s\nstack_kb=%s\nnofile=%s\nmemlock_hard_kb=%s\n" "$(ulimit -l)" "$(ulimit -s)" "$(ulimit -n)" "$(ulimit -Hl)"')"
end

# ------------------------------------------------------------------ pci
if has lspci; then
  start pci ok
else
  start pci skip "lspci absent (pciutils): PCIe width, root complex and AER are unknown"
fi
kv lspci_nn "$(run 'lspci -nn -D 2>/dev/null | grep -iE "vga|3d controller|display controller|infiniband|ethernet controller|non-volatile memory" | head -40')"
kv lspci_tv "$(run 'lspci -tv 2>/dev/null | head -120')"
BDFS=$(run "lspci -nn -D 2>/dev/null | grep -iE 'vga|3d controller|display controller' | cut -d' ' -f1 | head -16")
PCIE=""
for bdf in $BDFS; do
  dev="/sys/bus/pci/devices/$bdf"
  PCIE="$PCIE$bdf speed=$(cat $dev/current_link_speed 2>/dev/null) width=x$(cat $dev/current_link_width 2>/dev/null) numa=$(cat $dev/numa_node 2>/dev/null) cpulist=$(cat $dev/local_cpulist 2>/dev/null) maxspeed=$(cat $dev/max_link_speed 2>/dev/null) maxwidth=x$(cat $dev/max_link_width 2>/dev/null) driver=$(basename "$(readlink $dev/driver 2>/dev/null)" 2>/dev/null)
"
done
kv pcie_width_speed "$PCIE"
AER=""
for bdf in $BDFS; do
  dev="/sys/bus/pci/devices/$bdf"
  AER="$AER$bdf aer_fatal=$(tr '\n' ' ' < $dev/aer_dev_fatal 2>/dev/null) aer_nonfatal=$(tr '\n' ' ' < $dev/aer_dev_nonfatal 2>/dev/null) aer_correctable=$(tr '\n' ' ' < $dev/aer_dev_correctable 2>/dev/null)
"
done
kv aer_counters "$AER"
kv iommu_groups_gpu "$(run 'for bdf in $(lspci -nn 2>/dev/null | grep -iE "vga|3d controller" | cut -d" " -f1); do printf "%s group=%s\n" "$bdf" "$(basename "$(readlink /sys/bus/pci/devices/$bdf/iommu_group 2>/dev/null)" 2>/dev/null)"; done')"
end

# ------------------------------------------------------------------ gpu
NV=$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -L 2>&1')
AMD=$(run 'test -d /opt/rocm && rocm-smi --showproductname 2>&1')
if [ -n "$NV" ] || [ -n "$AMD" ]; then
  start gpu ok
else
  start gpu skip "no GPU visible: nvidia-smi absent or reports nothing, and no /opt/rocm"
fi
kv nvidia_smi_L "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -L 2>&1')"
kv nvidia_smi_query "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-gpu=index,uuid,serial,pci.bus_id,name,memory.total,compute_cap,driver_version,power.limit,power.default_limit,temperature.gpu,clocks.sm,pcie.link.gen.current,pcie.link.width.current,persistence_mode --format=csv 2>&1')"
kv nvidia_smi_topo_m "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi topo -m 2>&1')"
kv nvidia_smi_nvlink_s "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi nvlink -s 2>&1')"
kv nvidia_smi_compute_apps "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-compute-apps=gpu_uuid,pid,used_memory,process_name --format=csv 2>&1')"
kv nvidia_smi_persistence_mode "$(run 'grep -i "^RmPersistencedMode\|^PersistenceMode" /proc/driver/nvidia/params 2>/dev/null; command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-gpu=persistence_mode --format=csv,noheader 2>&1')"
kv nvidia_smi_ecc "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi -q -d ECC 2>&1 | head -40')"
kv rocm_smi_showproductname "$AMD"
kv rocminfo "$(run 'test -d /opt/rocm && command -v rocminfo >/dev/null 2>&1 && rocminfo 2>&1 | head -80')"
kv rocm_smi_showtopo "$(run 'test -d /opt/rocm && command -v rocm-smi >/dev/null 2>&1 && rocm-smi --showtopo 2>&1 | head -60')"
kv rocm_smi_showtoponuma "$(run 'test -d /opt/rocm && command -v rocm-smi >/dev/null 2>&1 && rocm-smi --showtoponuma 2>&1 | head -30')"
kv rocm_smi_showinterconnect "$(run 'test -d /opt/rocm && command -v rocm-smi >/dev/null 2>&1 && rocm-smi --showinterconnect 2>&1 | head -60')"
kv rocm_bandwidth_test "$(run 'command -v rocm-bandwidth-test >/dev/null 2>&1 && rocm-bandwidth-test -s 2>&1 | head -40')"
kv kfd_toplogy "$(run 'for d in /sys/module/amdgpu; do [ -d "$d" ] || continue; printf "amdgpu_version=%s\n" "$(cat $d/version 2>/dev/null)"; done; for n in /sys/kfd/iommu/*/node*; do [ -e "$n" ] || continue; printf "%s cpuidx=%s\n" "$n" "$(cat $n/cpuidx 2>/dev/null)"; done; ls /sys/class/kfd 2>/dev/null')"
kv nvcc_version "$(run 'command -v nvcc >/dev/null 2>&1 && nvcc --version 2>&1')"
kv cuda_dirs "$(run 'ls -d /usr/local/cuda* 2>/dev/null')"
kv nccl_libs "$(run 'ldconfig -p 2>/dev/null | grep -iE "nccl|rccl" | head -10')"
kv nccl_headers "$(run 'ls -l /usr/include/nccl.h /opt/rocm/include/rccl.h /usr/include/rccl 2>/dev/null')"
kv nccl_tests_bins "$(run 'for b in all_reduce_perf all_gather_perf alltoall_perf nvbandwidth bandwidthTest rocm-bandwidth-test gpu_burn gpu-burn; do command -v $b >/dev/null 2>&1 && printf "%s=%s\n" "$b" "$(command -v $b)"; done; ls third_party/nccl-tests/build 2>/dev/null | head -5')"
kv dcgmi_discovery "$(run 'command -v dcgmi >/dev/null 2>&1 && timeout 25 dcgmi discovery -l 2>&1 | head -20')"
kv nvidia_params "$(run 'head -40 /proc/driver/nvidia/params 2>/dev/null')"
end

# ------------------------------------------------------------------ net
if has ip; then
  start net ok
else
  start net skip "ip(8) absent: the network census needs iproute2"
fi
kv ip_br_link "$(cap ip -br link)"
kv ip_json_link "$(cap ip -json link)"
kv ip_json_addr "$(cap ip -json addr)"
kv ip_json_route "$(cap ip -json route)"
kv ip_json_neigh "$(cap ip -json neigh)"
kv ip_json_rule "$(cap ip -json rule)"
SYSFS=""
for iface in $(run "ls /sys/class/net | tr '\n' ' '"); do
  base="/sys/class/net/$iface"
  SYSFS="$SYSFS== $iface ==
speed=$(cat $base/speed 2>/dev/null)
mtu=$(cat $base/mtu 2>/dev/null)
operstate=$(cat $base/operstate 2>/dev/null)
duplex=$(cat $base/duplex 2>/dev/null)
carrier=$(cat $base/carrier 2>/dev/null)
master=$(basename "$(readlink $base/master 2>/dev/null)" 2>/dev/null)
rx_dropped=$(cat $base/statistics/rx_dropped 2>/dev/null)
rx_errors=$(cat $base/statistics/rx_errors 2>/dev/null)
rx_crc_errors=$(cat $base/statistics/rx_crc_errors 2>/dev/null)
rx_missed=$(cat $base/statistics/rx_missed 2>/dev/null)
rx_pause=$(cat $base/statistics/rx_pause 2>/dev/null)
tx_pause=$(cat $base/statistics/tx_pause 2>/dev/null)
rx_prio0_bytes=$(cat $base/statistics/rx_prio0_bytes 2>/dev/null)
rx_prio3_bytes=$(cat $base/statistics/rx_prio3_bytes 2>/dev/null)
rx_discards_phy=$(cat $base/pstats/rx_discards 2>/dev/null)
rx_pcs_symbol_err=$(cat $base/pstats/rx_pcs_symbol_err 2>/dev/null)
tx_errors_phy=$(cat $base/pstats/tx_errors 2>/dev/null)
"
done
kv netdev_sysfs "$SYSFS"
kv ethtool_driver "$(run 'for i in $(ls /sys/class/net); do [ -e /sys/class/net/$i/device ] || continue; printf "== %s ==\n" "$i"; ethtool -i "$i" 2>/dev/null | grep -E "^(driver|version|firmware-version|bus-info)"; done | head -80')"
kv ethtool_pause "$(run 'for i in $(ls /sys/class/net); do [ -e /sys/class/net/$i/device ] || continue; printf "== %s ==\n" "$i"; ethtool -a "$i" 2>/dev/null | head -12; done | head -60')"
kv ethtool_coalesce "$(run 'for i in $(ls /sys/class/net | head -2); do printf "== %s ==\n" "$i"; ethtool -c "$i" 2>/dev/null | head -14; done')"
kv ethtool_link "$(run 'for i in $(ls /sys/class/net | head -8); do printf "== %s ==\n" "$i"; ethtool "$i" 2>/dev/null | grep -E "Speed|Duplex|Link detected" | head -4; done')"
kv mtu_all "$(run 'for i in $(ls /sys/class/net); do printf "%s %s\n" "$i" "$(cat /sys/class/net/$i/mtu 2>/dev/null)"; done')"
kv tcp_tuning "$(run 'sysctl net.core.rmem_max net.core.wmem_max net.core.netdev_max_backlog net.core.optmem_max net.ipv4.tcp_rmem net.ipv4.tcp_wmem net.ipv4.tcp_congestion_control net.ipv4.tcp_mtu_probing net.core.somaxconn 2>/dev/null')"
kv udp_tuning "$(run 'sysctl net.core.rmem_default net.ipv4.udp_mem net.ipv4.udp_rmem_min net.ipv4.udp_wmem_min 2>/dev/null')"
kv qdisc "$(run 'tc -s qdisc 2>/dev/null | head -60')"
kv conntrack "$(run 'sysctl net.netfilter.nf_conntrack_max net.netfilter.nf_conntrack_count 2>/dev/null')"
end

# ------------------------------------------------------------------ rdma
if exists /sys/class/infiniband || has ibv_devinfo || has rdma || exists /dev/infiniband; then
  start rdma ok
else
  start rdma skip "no RDMA substrate: /sys/class/infiniband, /dev/infiniband, ibv_devinfo and rdma(8) are all absent"
fi
kv ibv_devinfo "$(run 'command -v ibv_devinfo >/dev/null 2>&1 && ibv_devinfo 2>&1 | head -80')"
kv ibstat "$(run 'command -v ibstat >/dev/null 2>&1 && ibstat 2>&1 | head -60')"
kv rdma_link "$(run 'command -v rdma >/dev/null 2>&1 && rdma link 2>&1; command -v rdma >/dev/null 2>&1 && rdma resource 2>&1 | head -20')"
SYSFS_IB=""
for dev in /sys/class/infiniband/*; do
  [ -d "$dev" ] || continue
  SYSFS_IB="$SYSFS_IB== $(basename $dev) ==
fw_ver=$(cat $dev/fw_ver 2>/dev/null)
node_guid=$(cat $dev/node_guid 2>/dev/null)
node_type=$(cat $dev/node_type 2>/dev/null)
ports=$(ls $dev/ports 2>/dev/null | tr '\n' ' ')
"
  for port in $dev/ports/*; do
    [ -d "$port" ] || continue
    SYSFS_IB="$SYSFS_IB  port=$(basename $port) state=$(cat $port/state 2>/dev/null) phys=$(cat $port/phys_state 2>/dev/null) link_layer=$(cat $port/link_layer 2>/dev/null) rate=$(cat $port/rate 2>/dev/null) gids=$(ls $port/gids 2>/dev/null | wc -l) ndev=$(cat $port.ndev 2>/dev/null)
"
  done
done
kv sysfs_infiniband "$SYSFS_IB"
kv roce_gid_table "$(run 'for g in /sys/class/infiniband/*/ports/*/gids/*; do [ -e "$g" ] || continue; printf "%s=%s\n" "${g#/sys/class/infiniband/}" "$(cat $g 2>/dev/null)"; done | head -60')"
kv roce_gid_type "$(run 'for t in /sys/class/infiniband/*/ports/*/gid_attrs/types/*; do [ -e "$t" ] || continue; printf "%s=%s\n" "${t#/sys/class/infiniband/}" "$(cat $t 2>/dev/null)"; done | head -40')"
kv mlnx_qos "$(run 'if command -v mlnx_qos >/dev/null 2>&1; then for i in $(ls /sys/class/net); do printf "== %s ==\n" "$i"; mlnx_qos -i "$i" 2>/dev/null | head -20; done | head -60; fi')"
kv perftest_bins "$(run 'for b in ib_write_bw ib_read_bw ib_send_bw ib_atomic_bw rping rstream ucmad; do command -v $b >/dev/null 2>&1 && printf "%s=%s\n" "$b" "$(command -v $b)"; done')"
kv cma "$(run 'ls -l /dev/infiniband 2>/dev/null; sysctl net.ipv4.tcp_ecn 2>/dev/null')"
kv mlx5_sysfs "$(run 'for f in /sys/class/infiniband/*/tc/*.enable /sys/class/net/*/ecn/enable /sys/class/net/*/qos/*; do [ -e "$f" ] && printf "%s=%s\n" "$f" "$(cat $f 2>/dev/null)"; done | head -40')"
end

# ------------------------------------------------------------------ ptp
if exists /sys/class/ptp || has ptp4l || has chronyc || has timedatectl; then
  start ptp ok
else
  start ptp skip "no PTP/PHC device and no ptp4l/chrony/timedatectl on this box"
fi
kv phc_devices "$(run 'ls -l /sys/class/ptp 2>/dev/null; for p in /sys/class/ptp/*; do [ -d "$p" ] || continue; printf "%s clock_name=%s n_alarms=%s\n" "$(basename $p)" "$(cat $p/clock_name 2>/dev/null)" "$(cat $p/n_alarms 2>/dev/null)"; done')"
kv ptp4l_procs "$(run 'pgrep -a ptp4l 2>/dev/null | head -6')"
kv phc2sys_procs "$(run 'pgrep -a phc2sys 2>/dev/null | head -6')"
kv chrony_sources "$(run 'if command -v chronyc >/dev/null 2>&1; then chronyc -n sources 2>&1 | head -12; chronyc -n tracking 2>&1 | head -12; fi')"
kv timedatectl "$(run 'command -v timedatectl >/dev/null 2>&1 && timedatectl status 2>&1 | head -14')"
kv sysclock_vs_phc "$(run 'cat /sys/devices/system/clocksource/clocksource0/current_clocksource 2>/dev/null; command -v phc2sys >/dev/null 2>&1 && echo "phc2sys available"; cat /sys/devices/system/ptp/*/* 2>/dev/null | head -2')"
kv ntp_devices "$(run 'command -v ntpq >/dev/null 2>&1 && ntpq -p 2>&1 | head -10')"
end

# ------------------------------------------------------------------ limits
start limits ok
kv ulimits_all "$(cap sh -c 'ulimit -a')"
kv limits_conf "$(run 'grep -rhiE "memlock|nofile|stack" /etc/security/limits.conf /etc/security/limits.d 2>/dev/null | head -20')"
kv hugepages "$(run 'cat /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null; for h in /sys/kernel/mm/hugepages/*; do [ -d "$h" ] || continue; printf "%s total=%s free=%s\n" "$(basename $h)" "$(cat $h/nr_hugepages 2>/dev/null)" "$(cat $h/nr_free_hugepages 2>/dev/null)"; done')"
kv iommu_groups_count "$(run 'ls /sys/kernel/iommu_groups 2>/dev/null | wc -l')"
kv iommu_params "$(run 'grep -oE "iommu[=_a-z]*=[a-z]+|iommu=pt|intel_iommu=[a-z]+|amd_iommu=[a-z]+" /proc/cmdline 2>/dev/null; cat /sys/kernel/iommu_groups/*/type 2>/dev/null | sort | uniq -c')"
kv containers "$(run 'command -v docker >/dev/null 2>&1 && docker --version 2>&1; command -v podman >/dev/null 2>&1 && podman --version 2>&1; command -v apptainer >/dev/null 2>&1 && apptainer --version 2>&1')"
kv nvidia_ctk "$(run 'command -v nvidia-ctk >/dev/null 2>&1 && nvidia-ctk --version 2>&1 | head -3; ls /etc/docker/daemon.json 2>/dev/null')"
kv scheduler "$(run 'for q in /sys/block/*/queue/scheduler; do [ -e "$q" ] || continue; printf "%s %s\n" "$(basename "$(dirname "$(dirname "$q")")")" "$(cat $q 2>/dev/null)"; done | head -6')"
kv kernel_tunables "$(run 'sysctl kernel.sched_rt_runtime_us kernel.sched_migration_cost_ns vm.swappiness vm.dirty_ratio net.core.busy_read net.core.busy_poll 2>/dev/null')"
kv systemd_units_gpu "$(run 'systemctl list-units --all --no-pager --no-legend 2>/dev/null | grep -iE "gpu|nvidia|dcgm|ptp|fabric|basalt|llama|vllm|omp" | head -20')"
kv power_profile "$(run 'command -v powerprofilesctl >/dev/null 2>&1 && powerprofilesctl get 2>&1; cat /sys/devices/system/cpu/cpu0/cpufreq/scaling_governor 2>/dev/null')"
end

# ------------------------------------------------------------------ sw
# Software versions, every component a collective depends on. This section exists for one
# failure: a fabric at two versions. Ranks running different NCCL builds, a driver older
# than the container's CUDA, an OFED/peermem pair that quietly drops GPUDirect into a
# host-memory copy. Every value is raw command output; internal/swmatrix/swmatrix.go parses it,
# and a tool that is absent leaves the value empty - never a zero, never a guess.
start sw ok
kv kernel "$(run 'uname -r')"
kv os_release "$(run 'grep -E "^(PRETTY_NAME|VERSION_ID)=" /etc/os-release 2>/dev/null || grep -E "^(PRETTY_NAME|VERSION_ID)=" /usr/lib/os-release 2>/dev/null')"
kv gpu_driver "$(run 'cat /sys/module/nvidia/version 2>/dev/null; command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-gpu=driver_version --format=csv,noheader 2>/dev/null | sort -u; cat /sys/module/amdgpu/version 2>/dev/null; command -v modinfo >/dev/null 2>&1 && modinfo -F version amdgpu 2>/dev/null')"
kv cuda "$(run 'cat /usr/local/cuda/version.json 2>/dev/null; cat /usr/local/cuda/version.txt 2>/dev/null; for d in /usr/local/cuda-*; do [ -f "$d/version.json" ] && printf "%s %s\n" "$d" "$(cat $d/version.json)"; done; command -v nvcc >/dev/null 2>&1 && nvcc --version 2>&1 | grep -i release')"
kv rocm "$(run 'cat /opt/rocm/.info/version 2>/dev/null; cat /opt/rocm/.info/version-dev 2>/dev/null; command -v rocm-smi >/dev/null 2>&1 && rocm-smi --version 2>&1 | head -3')"
kv nccl_lib "$(run 'command -v ldconfig >/dev/null 2>&1 && ldconfig -p 2>/dev/null | grep -iE "lib(nccl|rccl)[.]so"')"
kv nccl_header "$(run 'for h in /usr/include/nccl.h /usr/local/include/nccl.h /opt/rocm/include/nccl.h /opt/rocm/include/rccl/rccl.h; do [ -f "$h" ] || continue; printf "%s %s\n" "$h" "$(grep -E "define NCCL_(MAJOR|MINOR|PATCH)" "$h" | tr "\n" " ")"; done')"
kv nccl_tests "$(run 'for b in all_reduce_perf all_gather_perf alltoall_perf alltoallv_perf broadcast_perf reduce_perf reduce_scatter_perf gather_perf scatter_perf sendrecv_perf; do p=$(command -v "$b" 2>/dev/null); [ -n "$p" ] && printf "%s %s\n" "$b" "$p"; for d in /usr/local/nccl-tests/build /opt/nccl-tests/build /usr/bin /usr/local/bin; do [ -x "$d/$b" ] && printf "%s %s/%s\n" "$b" "$d" "$b"; done; done | sort -u | head -40')"
kv mpi "$(run 'command -v ompi_info >/dev/null 2>&1 && ompi_info --version 2>&1 | head -3; command -v ompi_info >/dev/null 2>&1 && ompi_info --parsable 2>/dev/null | grep -E "mpirun: (Full )?Version"; command -v mpirun >/dev/null 2>&1 && mpirun --version 2>&1 | grep -iE "open mpi|mpirun|mpiexec|mpich|hydra|intel MPI|version [0-9]" | head -3; command -v mpiexec >/dev/null 2>&1 && mpiexec --version 2>&1 | grep -iE "open mpi|mpiexec|mpich|hydra|version [0-9]" | head -2; command -v srun >/dev/null 2>&1 && srun --version 2>&1 | head -2')"
kv ofed "$(run 'command -v ofed_info >/dev/null 2>&1 && ofed_info -s 2>&1; for f in /sys/class/infiniband/*/fw_ver; do [ -e "$f" ] && printf "%s %s\n" "$f" "$(cat $f)"; done')"
kv nic_firmware "$(run 'for n in $(ls /sys/class/net 2>/dev/null); do [ "$n" = lo ] && continue; command -v ethtool >/dev/null 2>&1 && ethtool -i "$n" 2>/dev/null | grep -E "^(driver|firmware-version|bus-info):" | sed "s|^|$n |"; done; for f in /sys/class/infiniband/*/fw_ver; do [ -e "$f" ] && printf "%s %s\n" "$f" "$(cat $f)"; done')"
kv peermem "$(run 'lsmod 2>/dev/null | grep -iE "nvidia_peermem|nv_peer_mem|ib_core|rdma_core"; command -v modinfo >/dev/null 2>&1 && for m in nvidia_peermem nv_peer_mem; do v=$(modinfo -F version "$m" 2>/dev/null); [ -n "$v" ] && printf "%s version: %s\n" "$m" "$v"; done; cat /sys/module/nvidia_peermem/version 2>/dev/null')"
kv fabric_manager "$(run 'command -v nv-fabricmanager >/dev/null 2>&1 && nv-fabricmanager --version 2>&1 | head -3; command -v nvidia-fabricmanager >/dev/null 2>&1 && nvidia-fabricmanager -v 2>&1 | head -3; command -v systemctl >/dev/null 2>&1 && systemctl is-active nvidia-fabricmanager 2>/dev/null; ls /usr/bin/*fabricmanager* 2>/dev/null')"
kv imex "$(run 'command -v nvidia-imex >/dev/null 2>&1 && nvidia-imex -v 2>&1 | head -3; command -v systemctl >/dev/null 2>&1 && systemctl is-active nvidia-imex 2>/dev/null; head -8 /etc/nvidia-imex/nodes_config.cfg 2>/dev/null')"
kv container_runtime "$(run 'command -v docker >/dev/null 2>&1 && docker --version 2>&1; command -v podman >/dev/null 2>&1 && podman --version 2>&1; command -v containerd >/dev/null 2>&1 && containerd --version 2>&1 | head -1; command -v nerdctl >/dev/null 2>&1 && nerdctl --version 2>&1 | head -1')"
kv gds "$(run 'command -v modinfo >/dev/null 2>&1 && for m in nvidia-fs gds; do v=$(modinfo -F version "$m" 2>/dev/null); [ -n "$v" ] && printf "%s version: %s\n" "$m" "$v"; done; ls -1 /usr/local/cuda/gds/lib*.so* 2>/dev/null | sed "s|^|file: |"; command -v gdscheck >/dev/null 2>&1 && gdscheck -p 2>&1 | head -4')"
kv linuxptp "$(run 'command -v ptp4l >/dev/null 2>&1 && ptp4l --version 2>&1 | head -2; command -v pmc >/dev/null 2>&1 && pmc --version 2>&1 | head -2; ls /usr/sbin/ptp4l /usr/bin/ptp4l 2>/dev/null')"
kv python_torch "$(run 'command -v python3 >/dev/null 2>&1 && python3 -c "import json,torch; print(json.dumps({\"torch\": torch.__version__, \"cuda\": torch.version.cuda, \"rocm\": getattr(torch.version, \"hip\", None), \"nccl\": list(torch.cuda.nccl.version())}))" 2>/dev/null')"
# Lockstep stack-set components: BIOS/IFWI, GPU VBIOS, Pensando NIC firmware. Same rule as
# every other row: a tool that is absent leaves the value empty - never a zero, never a guess.
kv bios_ifwi "$(run 'command -v dmidecode >/dev/null 2>&1 && dmidecode -s bios-version 2>/dev/null; cat /sys/class/dmi/id/bios_version 2>/dev/null; cat /sys/class/dmi/id/bios_date 2>/dev/null; command -v ipmitool >/dev/null 2>&1 && ipmitool mc info 2>/dev/null | sed -n "s/^Firmware Revision *: //p"')"
kv gpu_vbios "$(run 'command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-gpu=vbios_version --format=csv,noheader 2>/dev/null | sort -u; for f in /sys/class/drm/card*/device/vbios_version /sys/class/drm/card*/vbios_version; do [ -e "$f" ] && cat "$f" 2>/dev/null; done; command -v rocm-smi >/dev/null 2>&1 && rocm-smi --showproductname 2>/dev/null | grep -i vbios')"
kv penso_nic_fw "$(run 'for n in $(ls /sys/class/net 2>/dev/null); do [ "$n" = lo ] && continue; d=$(command -v ethtool >/dev/null 2>&1 && ethtool -i "$n" 2>/dev/null); case "$d" in *pensando*|*ionic*|*vulcano*) printf "%s %s\n" "$n" "$(printf "%s" "$d" | grep firmware-version)";; esac; done; command -v devlink >/dev/null 2>&1 && devlink dev show 2>/dev/null | head -6')"
end

printf '}}\n'
