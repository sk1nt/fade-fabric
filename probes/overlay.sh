#!/bin/sh
# fade-fabric VXLAN / EVPN census.
#
#   ssh <vtep|frr box|sonic|cumulus> 'sh -s' < probes/overlay.sh
#
# Emits one JSON object, schema fade-fabric.facts.v1, sections `net` and `overlay`.
# Same contract as probes/facts.sh: POSIX sh, no install, read-only, every key
# present, absence reported as `skip` + reason, output capped.
#
# Why this census looks the way it does: a VXLAN/EVPN fault is always a disagreement
# between three views, so all three are captured:
#   config   ip -d link show type vxlan/vrf/bridge, bridge vlan, sysctls, MTUs
#   control  vtysh EVPN JSON (type-1/2/3/5, RD, RT, default-gateway), BGP summary,
#            SONiC Config/APPL DB keys, FRR config (redacted)
#   data     bridge fdb (remote entries carry the peer VTEP), bridge mdb (the BUM
#            path), neighbours per VRF, vxlan/UDP counters, PMTU-visible route MTUs
# `show running-config` is captured through a secret-redacting sed.

CAP=131072
HOST=$(uname -n 2>/dev/null || echo unknown)
NOW=$(date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo unknown)
SECRET_RE='s/\b\(password\|passwd\|secret\|community\|key\|token\)\b.*/\1 REDACTED/g'

TRUNC=0
SEC_TRUNC=0
FIRST_SEC=1
FIRST_KEY=1

has() { command -v "$1" >/dev/null 2>&1; }
exists() { [ -e "$1" ]; }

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

# ------------------------------------------------------------------ net (tunnels)
if has ip; then
  start net ok
else
  start net skip "ip(8) absent: no VXLAN/VRF/bridge census is possible"
fi
# iproute2's `ip -json link show type <filter>` ignores the filter and prints
# [{},{}] (verified on iproute2 6.x): the census captures the text form and the
# Python model parses it. Never switch these back to the json form.
kv link_type_vxlan "$(run 'ip -d link show type vxlan 2>/dev/null; ip -d link show type vxlan-dmr 2>/dev/null')"
kv link_type_bond "$(run 'ip -d link show type bond 2>/dev/null')"
kv link_type_bridge "$(run 'ip -d link show type bridge 2>/dev/null')"
kv link_type_vrf "$(run 'ip -d link show type vrf 2>/dev/null')"
kv link_type_gre_geneve "$(run 'ip -d link show type gre 2>/dev/null; ip -d link show type geneve 2>/dev/null')"
kv link_type_dummy_vti "$(run 'ip -d link show type dummy 2>/dev/null; ip -d link show type vti 2>/dev/null')"
kv ip_json_mroute "$(run 'ip -json mroute show 2>/dev/null | head -c 40000')"
end

# ------------------------------------------------------------------ overlay
VNI=$(ip -d link show type vxlan 2>/dev/null | grep -oE 'vni [0-9]+' | awk '{print $2}' | sort -u | head -32)
BRIDGE=$(ip -d link show type bridge 2>/dev/null | grep -oE '^[0-9]+: [a-zA-Z0-9._-]+' | awk '{print $2}' | head -16)
VRF=$(ip -d link show type vrf 2>/dev/null | grep -oE '^[0-9]+: [a-zA-Z0-9._-]+' | awk '{print $2}' | head -16)
if [ -n "$VNI$BRIDGE$VRF" ] || has vtysh || has sonic-db-cli || has bridge; then
  start overlay ok
else
  start overlay skip "no VXLAN device, no bridge, no VRF, no vtysh and no sonic-db-cli: this box is not an overlay member"
fi

# --- L2 plumbing
kv bridge_json_link "$(run 'command -v bridge >/dev/null 2>&1 && bridge -json link show 2>/dev/null | head -c 100000')"
kv bridge_json_vlan "$(run 'command -v bridge >/dev/null 2>&1 && bridge -json vlan show 2>/dev/null | head -c 100000')"
kv bridge_json_fdb "$(run 'command -v bridge >/dev/null 2>&1 && bridge -json fdb show 2>/dev/null | head -c 100000')"
kv bridge_json_mdb "$(run 'command -v bridge >/dev/null 2>&1 && bridge -json mdb show 2>/dev/null | head -c 100000')"
kv bridge_json_monitor "$(run 'command -v bridge >/dev/null 2>&1 && bridge -json -s link show 2>/dev/null | head -c 60000')"
kv fdb_counts "$(run 'command -v bridge >/dev/null 2>&1 && bridge fdb show 2>/dev/null | awk "/vni/{vni++} END{printf \"remote_vni=%d\n\", vni}"')"
kv bridge_vlan_filter "$(run 'for b in $(ip -d link show type bridge 2>/dev/null | grep -oE "^[0-9]+: [a-zA-Z0-9._-]+" | awk "{print \$2}"); do printf "== %s ==\n" "$b"; bridge vlan show port "$b" 2>/dev/null; bridge link show master "$b" 2>/dev/null | head -20; done')"

# --- VXLAN device detail as iproute2 prints it (vni, local, remote, port, proxy, rsc, l2miss, l3miss)
kv vni_to_bridge_map "$(run 'ip -d link show type vxlan 2>/dev/null | head -c 40000')"
kv tunnel_stats "$(run 'ip -s link show type vxlan 2>/dev/null | head -c 40000')"
kv vxlan_dstport_listen "$(run 'ss -ulnp 2>/dev/null | grep -E ":4789|:8472|:4791" | head -10; sysctl net.ipv4.udp_mem 2>/dev/null')"

# --- L3 / VRF
kv vrf_table_map "$(run 'ip -d link show type vrf 2>/dev/null; for v in $(ip -d link show type vrf 2>/dev/null | grep -oE "^[0-9]+: [a-zA-Z0-9._-]+" | awk "{print \$2}"); do printf "%s ifindex=%s %s\n" "$v" "$(cat /sys/class/net/$v/ifindex 2>/dev/null)" "$(ip -d link show vrf $v 2>/dev/null | grep -oE "table [0-9]+")"; done')"
kv irb_interfaces "$(run 'for b in $(ip -d link show type bridge 2>/dev/null | grep -oE "^[0-9]+: [a-zA-Z0-9._-]+" | awk "{print \$2}"); do ip -json addr show "$b" 2>/dev/null; done | head -c 40000')"
kv neigh_all_vrfs "$(run 'ip -json neigh show 2>/dev/null | head -c 60000; for v in $(ip -d link show type vrf 2>/dev/null | grep -oE "^[0-9]+: [a-zA-Z0-9._-]+" | awk "{print \$2}"); do printf "== vrf %s ==\n" "$v"; ip -json -d neigh show vrf "$v" 2>/dev/null | head -c 20000; done')"
kv route_all_tables "$(run 'ip -json route show table all 2>/dev/null | head -c 100000')"
kv route_vrf_all "$(run 'for v in $(ip -d link show type vrf 2>/dev/null | grep -oE "^[0-9]+: [a-zA-Z0-9._-]+" | awk "{print \$2}"); do printf "== vrf %s ==\n" "$v"; ip -json route show vrf "$v" 2>/dev/null | head -c 20000; done')"
kv vxlan_rpf "$(run 'sysctl net.ipv4.conf.all.rp_filter net.ipv4.conf.default.rp_filter 2>/dev/null; for i in $(ls /sys/class/net); do printf "%s=%s\n" "$i" "$(cat /proc/sys/net/ipv4/conf/$i/rp_filter 2>/dev/null)"; done | head -30')"

# --- BUM / flooding controls
kv igmp_snooping "$(run 'ip -d link show type bridge 2>/dev/null | grep -oE "mcast_snooping [01]|mcast_querier [01]|mcast_flood_unregistered [01]" | head -20')"
kv arp_nd_suppression_sysctl "$(run 'sysctl net.ipv4.conf.all.arp_ignore net.ipv4.conf.all.arp_announce net.ipv4.neigh.default.gc_thresh3 2>/dev/null; ip -d link show type vxlan 2>/dev/null | grep -oE "l2miss|l3miss|proxy" | sort | uniq -c')"
kv mcast_flood "$(run 'ip -d link show type vxlan 2>/dev/null | grep -cE "nortt|colbg"; bridge mdb show 2>/dev/null | grep -cE "port vx"')"
kv mroute "$(run 'ip mroute show 2>/dev/null | head -40')"

# --- control plane: FRR (SONiC, Cumulus, FRR-only VTEPs, route reflectors)
if has vtysh; then
  kv frr_daemons "$(run 'ps -eo pid,comm,args 2>/dev/null | grep -E "bgpd|zebra|staticd|pbrd" | grep -v grep | head -10')"
  kv vtysh_bgp_summary "$(run 'vtysh -c "show bgp summary json" 2>/dev/null | head -c 60000')"
  kv vtysh_bgp_evpn_summary "$(run 'vtysh -c "show bgp l2vpn evpn summary json" 2>/dev/null | head -c 40000')"
  kv vtysh_bgp_evpn "$(run 'vtysh -c "show bgp l2vpn evpn json" 2>/dev/null | head -c 200000')"
  EVPN_JSON=""
  for vni in $VNI; do
    EVPN_JSON="$EVPN_JSON== vni $vni ==
$(vtysh -c "show bgp l2vpn evpn vni $vni json" 2>/dev/null | head -c 20000)
"
  done
  kv vtysh_bgp_evpn_vni "$EVPN_JSON"
  kv vtysh_ip_route_vrf_all "$(run 'vtysh -c "show ip route vrf all json" 2>/dev/null | head -c 120000')"
  kv vtysh_bgp_detail "$(run 'vtysh -c "show bgp neighbors json" 2>/dev/null | head -c 80000')"
  kv vtysh_evpn_dad "$(run 'vtysh -c "show evpn ethernet-segment detail json" 2>/dev/null | head -c 40000')"
  kv frr_config "$(run "vtysh -c 'show running-config' 2>/dev/null | sed -E '$SECRET_RE' | head -c 120000")"
  kv vtysh_evpn_prefix_routes "$(run 'vtysh -c "show evpn ip prefix-routes json" 2>/dev/null | head -c 40000')"
else
  kv frr_daemons ""
  kv vtysh_bgp_summary ""
  kv vtysh_bgp_evpn_summary ""
  kv vtysh_bgp_evpn ""
  kv vtysh_bgp_evpn_vni ""
  kv vtysh_ip_route_vrf_all ""
  kv vtysh_bgp_detail ""
  kv vtysh_evpn_dad ""
  kv frr_config ""
  kv vtysh_evpn_prefix_routes ""
fi

# --- control plane: SONiC, where the config lives in Redis, not only in a CLI
if has sonic-db-cli; then
  kv sonic_db_keys "$(run 'for pattern in "VLAN_VRF:*" "VLAN_MEMBER:*" "VLAN_INTERFACE:*" "VLAN:*" "BGP_NEIGHBOR:*" "BGP_GLOBALS_AF_EVPN:*" "VXLAN_TUNNEL:*" "VXLAN_TUNNEL_MAP:*" "VRF_ALIAS:*" "LOOPBACK_INTERFACE:*" "CABLE_LENGTH:*" "PORT_QOS_MAP:*" "DSCP_TO_TC_MAP:*" "MAP_PFC_PRIORITY_TO_QUEUE:*" "BUFFER_PROFILE:*" "MGMT_VRF_CONFIG|vrf_global"; do printf "== %s ==\n" "$pattern"; sonic-db-cli CONFIG_DB KEYS "$pattern" 2>/dev/null | head -40; done')"
  kv sonic_state_db "$(run 'sonic-db-cli APPL_DB KEYS "VLAN_TABLE:*" 2>/dev/null | head -20; sonic-db-cli APPL_DB KEYS "FDB_TABLE:*" 2>/dev/null | head -20; sonic-db-cli APPL_DB KEYS "INTF_TABLE:*" 2>/dev/null | head -20')"
  kv sonic_show "$(run 'command -v show >/dev/null 2>&1 && (show platform summary; show interfaces status; show ip bgp summary; show evpn mac vni all; show evpn ethernet-segment) 2>&1 | head -c 60000')"
  kv sonic_ping_device "$(run 'command -v ping_device >/dev/null 2>&1 && ping_device -d 2>&1 | head -40')"
else
  kv sonic_db_keys ""
  kv sonic_state_db ""
  kv sonic_show ""
  kv sonic_ping_device ""
fi

# --- counters that explain a slow or lossy overlay
kv vxlan_counters "$(run 'nstat -az 2>/dev/null | grep -iE "Vxlan|UdpInDatagrams|UdpNoPorts|UdpRcvbufErrors|UdpSndbufErrors|IpFrag|IpReasm" | head -40; netstat -s -su 2>/dev/null | head -30')"
kv softnet "$(run 'cat /proc/net/softnet_stat 2>/dev/null | head -12')"
kv tunnel_drops "$(run 'ip -j -s link show type vxlan 2>/dev/null | grep -oE "\\"(drops|over_errors|crc_errors|frame_errors|rx_errors|tx_errors)\\":[0-9]+" | head -40')"
kv udp_receive_errors "$(run 'grep -E "^Udp:" /proc/net/snmp 2>/dev/null | head -4')"

# --- QoS / PFC / ECN, for RoCE and for overlay traffic classes
kv pfc_ecn_sysfs "$(run 'for i in $(ls /sys/class/net); do for f in /sys/class/net/$i/qos/* /sys/class/net/$i/ecn/*; do [ -e "$f" ] && printf "%s=%s\n" "$f" "$(cat $f 2>/dev/null)"; done; done | head -60')"
kv dscp_map "$(run 'for i in $(ls /sys/class/net); do [ -d /sys/class/net/$i/qos ] || continue; printf "== %s ==\n" "$i"; for f in /sys/class/net/$i/qos/*; do printf "%s=%s\n" "$(basename $f)" "$(cat $f 2>/dev/null)"; done; done | head -40')"
kv tc_shapers "$(run 'tc -s qdisc show 2>/dev/null | grep -E "htb|tbf|red|fq_codel|pfifo" | head -20')"

# --- MTU and the PMTU visible from the routing table
kv pmtu_probe "$(run 'ip -json route show match 0/0 2>/dev/null | head -c 20000; ip route show table all 2>/dev/null | grep -oE "mtu [0-9]+" | sort -u | head -10; ip link show type vxlan 2>/dev/null | grep -oE "mtu [0-9]+" | sort -u')"
kv mtu_overlay_devices "$(run 'for d in $(ip -d link show type vxlan 2>/dev/null | grep -oE "^[0-9]+: [a-zA-Z0-9._-]+" | awk "{print \$2}"); do printf "%s mtu=%s\n" "$d" "$(cat /sys/class/net/$d/mtu 2>/dev/null)"; done')"
kv underlay_routes_to_vteps "$(run 'for vtep in $(ip -d link show type vxlan 2>/dev/null | grep -oE "remote [0-9.]+" | awk "{print \$2}" | sort -u); do printf "%s -> %s\n" "$vtep" "$(ip route get $vtep 2>/dev/null | head -1)"; done')"

# --- firewalling that silently black-holes VXLAN
kv nft_iptables "$(run 'command -v nft >/dev/null 2>&1 && nft list ruleset 2>/dev/null | head -c 40000; command -v iptables >/dev/null 2>&1 && iptables -S 2>/dev/null | head -40')"
kv local_routes "$(run 'ip route show table local 2>/dev/null | grep -cE "local"')"
end

printf '}}\n'
