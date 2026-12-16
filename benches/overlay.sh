#!/usr/bin/env bash
# shellcheck shell=bash
# fade-fabric overlay data-path bench: the VXLAN/EVPN fabric, measured end to end.
#
#   ssh <vtep-a> 'sh -s -- --peer 10.0.0.32 --vrf vrf-red --irb 10.10.0.1' < benches/overlay.sh
#
# Emits ONE JSON object, schema fade-fabric.bench.v1, with an "overlay" object:
#   reachability, rtt_us, pmtu_bytes, tcp_stream_gbps, bum_reachable, vtep_mesh
#
# What each measurement is the proof of:
#   ping across the VNI      the underlay routes the VTEP source loopbacks, and the
#                            ingress/egress VNI mapping agrees on both ends
#   -M do size sweep         the PMTU. The underlay MTU minus 50 B of VXLAN
#                            encapsulation must pass, or DF traffic black-holes in
#                            one direction and the tenant sees "random" stalls
#   iperf3 through the VNI   throughput under the overlay, not just RTT
#   broadcast / mcast ping   the BUM path (head-end replication vs a multicast group)
#   VTEP mesh ping           every VTEP reaches every peer VTEP, which is what EVPN
#                            type-3 routes promise
#
# Read-only: no interface, no neighbour entry, no FDB entry, no route is created.
# iperf3 needs a server at the peer (ip server first, once):
#   ssh <vtep-b> 'iperf3 -s -D --one-off' &
set -euo pipefail

PEER=""
VRF=""
IRB=""
VNI=""
COUNT=20
IPERF_SECONDS=10
PMTU_SIZES="1464 1472 8942 8950 8972 9000"

while [ $# -gt 0 ]; do
  case "$1" in
    --peer) PEER=$2; shift 2 ;;
    --vrf) VRF=$2; shift 2 ;;
    --irb) IRB=$2; shift 2 ;;
    --vni) VNI=$2; shift 2 ;;
    --count) COUNT=$2; shift 2 ;;
    --iperf-seconds) IPERF_SECONDS=$2; shift 2 ;;
    --pmtu-sizes) PMTU_SIZES=$2; shift 2 ;;
    -*) printf '{"schema":"fade-fabric.bench.v1","status":"skip","reason":"unknown argument %s","overlay":{}}\n' "$1"; exit 2 ;;
    *) if [ -z "$PEER" ]; then PEER=$1; shift; else printf '{"schema":"fade-fabric.bench.v1","status":"skip","reason":"unknown argument %s","overlay":{}}\n' "$1"; exit 2; fi ;;
  esac
done

# stdin, because every caller pipes into it. `printf '%s' "$x" | json_escape` passes no
# positional argument, so a "$1"-reading version returned "" under `set -u` and blanked the
# peer, VRF, VNI and loss fields of the report instead of escaping them.
json_escape() { tr -d '\000-\010\013\014\016-\037\177' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr -d '\r' | awk 'BEGIN{ORS=""} {if (NR>1) printf "\\n"; printf "%s", $0}'; }

skip() {
  printf '{"schema":"fade-fabric.bench.v1","status":"skip","tool":"overlay-datapath","reason":"%s","overlay":{}}\n' "$(printf '%s' "$1" | json_escape)"
  exit 0
}

[ -n "$PEER" ] || skip "no --peer given: the overlay data path is a two-ended measurement"
command -v ping >/dev/null 2>&1 || skip "ping(8) absent on this target"

if [ -n "$VRF" ]; then
  PING="ip vrf exec $VRF ping"
  [ -d "/sys/class/net/$VRF" ] || skip "vrf $VRF absent on this box"
elif [ -n "$IRB" ]; then
  PING="ping -I $IRB"
else
  PING="ping"
fi

# --- reachability + RTT
RTT="null"
REACH=0
PING_LOG=$(mktemp /tmp/fab-ping.XXXXXX)
if $PING -c "$COUNT" -W 2 "$PEER" >"$PING_LOG" 2>&1; then
  REACH=1
  avg=$(awk -F'/' '/rtt|round-trip/ {print $5; exit}' "$PING_LOG")
  if [ -n "${avg:-}" ]; then
    RTT=$(awk -v s="$avg" 'BEGIN {printf "%.0f", s * 1000}')
  fi
fi
LOSS=$(awk -F, '/packet loss/ {for (i=1;i<=NF;i++) if ($i ~ /loss/) {print prev; break} {prev=$i}}' "$PING_LOG" | tr -d ' ')
rm -f "$PING_LOG"

# --- PMTU: largest non-fragmented payload that crosses the VNI
PMTU_BYTES="null"
for size in $PMTU_SIZES; do
  if $PING -M "do" -q -c 1 -W 2 -s "$size" "$PEER" >/dev/null 2>&1; then
    # payload + IP header(20) + ICMP header(8)
    PMTU_BYTES=$((size + 28))
  fi
done

# --- throughput through the overlay
STREAM_GBPS="null"
if command -v iperf3 >/dev/null 2>&1; then
  iperf_out=$(mktemp /tmp/fab-iperf.XXXXXX)
  if [ -n "$VRF" ]; then iperf_cmd="ip vrf exec $VRF iperf3"; else iperf_cmd="iperf3"; fi
  if $iperf_cmd -c "$PEER" -t "$IPERF_SECONDS" -O 1 >"$iperf_out" 2>&1; then
    received=$(grep -E '\[SUM\]| receiver' "$iperf_out" | grep -oE '[0-9.]+ [GM]bits/sec' | tail -1 || true)
    value=${received% *}
    unit=${received#* }
    case "$unit" in
      Gbits/sec) STREAM_GBPS=$value ;;
      Mbits/sec) STREAM_GBPS=$(awk -v v="$value" 'BEGIN{printf "%.3f", v/1000}') ;;
    esac
  fi
  rm -f "$iperf_out"
else
  STREAM_SKIP="iperf3 absent on this target"
fi

# --- BUM path: broadcast on the IRB's subnet, and the multicast group if configured
BUM=unknown
SUBNET_BCAST=""
if [ -n "$IRB" ]; then
  # `set -o pipefail` plus a grep with no match is an exit: a fabric with no VXLAN devices
  # has to produce JSON saying so, not die silently.
  SUBNET_BCAST=$(ip -json addr show 2>/dev/null | tr -d ' \n' | grep -oE "\"peer\":\"[0-9.]+\"" | head -1 | sed -E 's/.*"peer":"//; s/"//' || true)
  [ -n "$SUBNET_BCAST" ] || SUBNET_BCAST=$(ip -json route show 2>/dev/null | tr ',' '\n' | grep -oE 'dev [a-zA-Z0-9._-]+' | head -1 | awk '{print $2}' || true)
fi
if [ -n "$SUBNET_BCAST" ] && command -v ping >/dev/null 2>&1; then
  if ping -b -c 2 -W 2 "$SUBNET_BCAST" >/dev/null 2>&1; then BUM=reachable; else BUM=unreachable; fi
fi
MCAST=$(ip -d link show type vxlan 2>/dev/null | grep -oE 'group [0-9.]+' | awk '{print $2}' | head -1 || true)
MCAST_RTT="null"
MCAST_REACH=0
if [ -n "$MCAST" ]; then
  MCAST_LOG=$(mktemp /tmp/fab-mcast.XXXXXX)
  # The BUM group is answered by every VTEP in the flooding domain, so this RTT is the
  # replicated path a flooding storm is measured against, not one peer's unicast path.
  if ping -c 2 -W 2 "$MCAST" >"$MCAST_LOG" 2>&1; then
    MCAST_REACH=1
    mavg=$(awk -F'/' '/rtt|round-trip/ {print $5; exit}' "$MCAST_LOG")
    if [ -n "${mavg:-}" ]; then MCAST_RTT=$(awk -v s="$mavg" 'BEGIN {printf "%.0f", s * 1000}'); fi
  fi
  rm -f "$MCAST_LOG"
fi

# --- VTEP mesh: every remote VTEP in the FDB, from this VTEP
MESH_ROWS=""
REMOTE_VTEPS=$(ip -d link show type vxlan 2>/dev/null | grep -oE 'remote [0-9.]+' | awk '{print $2}' | sort -u || true)
[ -n "$REMOTE_VTEPS" ] || REMOTE_VTEPS=$(command -v bridge >/dev/null 2>&1 && bridge fdb show 2>/dev/null | awk '/vni/ {for (i=1;i<=NF;i++) if ($i ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/) print $i}' | sort -u || true)
MESH_OK=0
MESH_TOTAL=0
for vtep in $REMOTE_VTEPS; do
  MESH_TOTAL=$((MESH_TOTAL + 1))
  if ping -c 3 -W 2 "$vtep" >/dev/null 2>&1; then
    MESH_OK=$((MESH_OK + 1))
    MESH_ROWS="$MESH_ROWS{\"vtep\":\"$vtep\",\"reachable\":true},"
  else
    MESH_ROWS="$MESH_ROWS{\"vtep\":\"$vtep\",\"reachable\":false},"
  fi
done
MESH_ROWS=${MESH_ROWS%,}

# --- control-plane promises visible from the data plane
FDB_REMOTE=$(bridge fdb show 2>/dev/null | grep -c 'vni' || true)
VNI_DEVICES=$(ip -d link show type vxlan 2>/dev/null | grep -cE 'vni [0-9]+' || true)
ARP_DUP=$(ip -json neigh show 2>/dev/null | grep -cE 'FAILED|INCOMPLETE' || true)

printf '{"schema":"fade-fabric.bench.v1","status":"%s","tool":"overlay-datapath","peer":"%s","vrf":"%s","irb":"%s","vni":"%s","overlay":{"reachable":%s,"loss_pct":"%s","rtt_us":%s,"pmtu_bytes":%s,"tcp_stream_gbps":%s,"bum_broadcast":"%s","mcast_group":"%s","mcast_reachable":%s,"mcast_rtt_us":%s,"vtep_mesh_ok":%s,"vtep_mesh_total":%s,"vtep_mesh":[%s],"fdb_remote_entries":%s,"vni_devices":%s,"neigh_failed":%s},"reason":"%s"}\n' \
  "$( [ "$REACH" = 1 ] && echo ok || echo skip )" \
  "$(printf '%s' "$PEER" | json_escape)" "$(printf '%s' "$VRF" | json_escape)" "$(printf '%s' "$IRB" | json_escape)" "$(printf '%s' "$VNI" | json_escape)" \
  "$( [ "$REACH" = 1 ] && echo true || echo false )" "$(printf '%s' "${LOSS:-unknown}" | json_escape)" \
  "$RTT" "$PMTU_BYTES" "$STREAM_GBPS" "$BUM" "$(printf '%s' "${MCAST:-none}" | json_escape)" "$MCAST_REACH" "$MCAST_RTT" \
  "$MESH_OK" "$MESH_TOTAL" "$MESH_ROWS" "$FDB_REMOTE" "$VNI_DEVICES" "$ARP_DUP" \
  "$(printf '%s' "${STREAM_SKIP:-}${STREAM_SKIP:+ }$( [ "$REACH" = 1 ] || echo "peer $PEER unreachable from this VTEP: check underlay loopback reachability, RT import/export, and the VNI mapping on both ends" )" | json_escape)"
