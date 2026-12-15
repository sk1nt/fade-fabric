#!/bin/sh
# fade-fabric multi-tenancy census: VRFs, VNIs, route targets, per-tenant QoS and
# the isolation properties a shared fabric has to guarantee.
#
#   ssh <vtep|frr box|sonic|cumulus> 'sh -s' < probes/tenancy.sh
#
# Emits exactly one JSON object, schema fade-fabric.facts.v1, section `tenancy`.
# Same contract as probes/facts.sh: POSIX sh, no install, read-only, every key
# present, absence reported as skip(reason) and never invented.
#
# Vendor config shows (which contain secrets) are never captured here: this probe
# reads kernel and routing state. The vendor config captures live in
# config/nos_templates.json, where they are redacted.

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

start tenancy ok

# --- tenant boundaries as the kernel sees them
# VRF names from the TEXT form: `ip -json link show type vrf` ignores the filter
# and prints [{},{}] on iproute2 6.x, so json is unusable for type-filtered links.
VRFS=$(ip -d link show type vrf 2>/dev/null | sed -n 's/^[0-9]*: \([^:@]*\).*/\1/p' | head -16)
# Exported on purpose: `run` executes its body in a child sh, and an unexported shell variable
# never arrives there. Unexported, every `$VRFS` loop below iterated nothing, and the census
# reported an empty VRF list on a box with VRFs on it. shellcheck's SC2034 is the symptom.
export VRFS
kv vrf_devices "$(run 'ip -d link show type vrf 2>/dev/null | head -c 20000')"
kv vrf_table_ids "$(run 'grep -vE "^#" /etc/iproute2/rt_tables 2>/dev/null | head -40; for v in $VRFS; do printf "%s %s\n" "$v" "$(ip -d link show vrf $v 2>/dev/null | grep -oE "table [0-9]+" | head -1)"; done')"
kv l3vni_vrfs "$(run 'for v in $VRFS; do printf "%s %s\n" "$v" "$(ip -d link show vrf $v 2>/dev/null | grep -oE "vni [0-9]+" | head -1)"; done')"
kv enslaved_interfaces "$(run 'ip -json link show 2>/dev/null | grep -oE "\"master\":\"[^\"]+\"" | sort | uniq -c | sort -rn | head -40; bridge -json link show 2>/dev/null | head -c 20000')"
kv addresses_by_interface "$(run 'ip -json addr show 2>/dev/null | head -c 30000')"
kv anycast_on_loopback "$(run 'ip -json addr show dev lo 2>/dev/null | head -c 12000')"
kv neighbours_by_vrf "$(run 'for v in $VRFS; do printf "%s neighbours=%s routes=%s\n" "$v" "$(ip -json neigh show vrf $v 2>/dev/null | grep -c .)" "$(ip -json route show table $v 2>/dev/null | grep -c .)"; done')"
kv routes_by_vrf "$(run 'for v in $VRFS; do printf "== %s ==\n" "$v"; ip -json route show table $v 2>/dev/null | head -c 8000; done')"
kv defaults_per_vrf "$(run 'for v in $VRFS; do printf "%s default_routes=%s\n" "$v" "$(ip -json route show table $v 2>/dev/null | grep -c default)"; done; ip route show table all 2>/dev/null | grep -c default')"
kv mtu_by_interface "$(run 'ip -o -d link show 2>/dev/null | awk "{for(i=1;i<=NF;i++) if (\$i==\"mtu\") {n=\$2; sub(/:\$/,\"\",n); printf \"%s mtu=%s\\n\", n, \$(i+1)}}" | head -40')"

# --- tenant L2: VNI, bridge domain, and the flood behaviour each tenant gets
kv vni_parent_bridge "$(run 'ip -d link show type vxlan 2>/dev/null | head -c 30000; bridge -json vlan show 2>/dev/null | head -c 20000')"
kv bridge_vlan "$(run 'bridge -json vlan show 2>/dev/null | head -c 30000; bridge vlan show 2>/dev/null | head -40')"
kv bridge_mdb_groups "$(run 'bridge -json mdb show 2>/dev/null | head -c 30000')"
kv fdb_master_counts "$(run 'bridge -json fdb show 2>/dev/null | grep -oE "\"master\":\"[^\"]+\"" | sort | uniq -c | sort -rn | head -20')"
kv multicast_groups_per_bridge "$(run 'bridge -json mdb show 2>/dev/null | grep -oE "\"dev\":\"[^\"]+\"" | sort | uniq -c | sort -rn | head -20')"
kv igmp_snooping "$(run 'for b in $(ls /sys/class/net 2>/dev/null); do v=$(cat /sys/class/net/$b/br_multicast_snooping 2>/dev/null); [ -n "$v" ] && printf "%s snooping=%s query_interval=%s\n" "$b" "$v" "$(cat /sys/class/net/$b/br_multicast_query_interval 2>/dev/null)"; done | head -20')"

# --- EVPN tenant identity: RD, RT import/export, type-5 prefixes, from FRR
if has vtysh; then
  kv frr_vrf_state "$(run 'vtysh -c "show bgp vrf all json" 2>/dev/null | head -c 30000')"
  kv frr_rd_rt "$(run 'vtysh -c "show bgp vrf all detail json" 2>/dev/null | grep -oE "\"(rd|rt|import|export|routeTarget)[^,]*" | head -60; vtysh -c "show bgp l2vpn evpn vrf all json" 2>/dev/null | head -c 20000')"
  kv frr_type5_per_vrf "$(run 'for v in $VRFS; do printf "== %s ==\n" "$v"; vtysh -c "show bgp l2vpn evpn vrf $v json" 2>/dev/null | head -c 12000; done')"
  kv frr_l2vni_per_vrf "$(run 'vtysh -c "show evpn vni json" 2>/dev/null | head -c 30000')"
  kv frr_zebra_vrf "$(run 'vtysh -c "show vrf" 2>/dev/null | head -30; vtysh -c "show ip route vrf all json" 2>/dev/null | head -c 20000')"
  kv frr_import_export_counts "$(run 'for v in $VRFS; do printf "%s evpn_routes=%s\n" "$v" "$(vtysh -c "show bgp l2vpn evpn vrf $v json" 2>/dev/null | grep -oE "\"prefix\":\"" | grep -c .)"; done')"
else
  kv frr_vrf_state ""
  kv frr_rd_rt ""
  kv frr_type5_per_vrf ""
  kv frr_l2vni_per_vrf ""
  kv frr_zebra_vrf ""
  kv frr_import_export_counts ""
  kv frr_note "vtysh absent: RD/RT/type-5 state comes from the vendor template capture for this NOS"
fi

# --- per-tenant QoS: the only thing that stops one tenant eating the fabric
kv tc_qdiscs "$(run 'tc -s qdisc show 2>/dev/null | head -60')"
kv tc_classes "$(run 'tc -s class show 2>/dev/null | grep -E "htb|tbf|hfsc|qdisc" | head -60')"
kv tc_leaf_stats "$(run 'tc -s class show dev $(ls /sys/class/net 2>/dev/null | grep -vE "^(lo|veth|docker|br-)" | head -1) 2>/dev/null | head -40')"
kv dscp_tc_maps "$(run 'for i in $(ls /sys/class/net 2>/dev/null); do for f in /sys/class/net/$i/qos/*; do [ -e "$f" ] && printf "%s/%s=%s\n" "$i" "$(basename $f)" "$(cat $f 2>/dev/null)"; done; done | head -60')"
kv roce_per_priority "$(run 'command -v mlnx_qos >/dev/null 2>&1 && for i in $(ls /sys/class/net 2>/dev/null | head -8); do printf "== %s ==\n" "$i"; mlnx_qos -i $i 2>/dev/null | grep -A3 -iE "pfc|dscp2prio|tsa|Xoff|buffer_size" | head -22; done')"
kv ecn_sysfs "$(run 'for i in $(ls /sys/class/net 2>/dev/null); do for f in /sys/class/net/$i/ecn/*; do [ -e "$f" ] && printf "%s/%s=%s\n" "$i" "$(basename $f)" "$(cat $f 2>/dev/null)"; done; done | head -40')"

# --- isolation enforcement the tenant can see
kv nft_ruleset "$(run 'command -v nft >/dev/null 2>&1 && nft -j list ruleset 2>/dev/null | head -c 30000; nft list ruleset 2>/dev/null | head -60')"
kv iptables_rules "$(run 'command -v iptables >/dev/null 2>&1 && iptables -S 2>/dev/null | head -40; command -v ip6tables >/dev/null 2>&1 && ip6tables -S 2>/dev/null | head -20')"
kv vf_tenant_assignment "$(run 'for d in /sys/class/net/*/device/virtfn*; do [ -e "$d" ] || continue; printf "%s -> %s\n" "$(basename $(dirname $(dirname $d)))" "$(basename $d)"; done | head -30; ip -d link show 2>/dev/null | grep -oE "vf [0-9]+ (mac [0-9a-f:]+ )?.*" | head -20')"
kv cgroup_partitions "$(run 'ls /sys/fs/cgroup 2>/dev/null | head -20; cat /sys/fs/cgroup/cgroup.controllers 2>/dev/null; for c in $(ls /sys/fs/cgroup 2>/dev/null | grep -iE "gpu|tenant|slice" | head -8); do printf "== %s ==\n" "$c"; cat /sys/fs/cgroup/$c/cpuset.cpus.effective 2>/dev/null; cat /sys/fs/cgroup/$c/memory.max 2>/dev/null; done')"
# Container-network tenancy is a fabric tenant too: NetworkPolicies and CNI
# encryption change what the VTEP has to carry.
kv container_tenancy "$(run 'command -v cilium >/dev/null 2>&1 && cilium status --brief 2>&1 | head -8; command -v kubectl >/dev/null 2>&1 && kubectl get networkpolicy -A --no-headers 2>/dev/null | wc -l; command -v kubectl >/dev/null 2>&1 && kubectl get nodes -o custom-columns=NAME:.metadata.name,CNI:.spec.podCIDR --no-headers 2>/dev/null | head -8; command -v ovs-vsctl >/dev/null 2>&1 && ovs-vsctl -t 5 show 2>/dev/null | head -30')"
end

printf '}}\n'
