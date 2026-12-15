#!/usr/bin/env bash
# shellcheck shell=bash
# fade-fabric multi-tenant data-path bench: does one tenant's load change another's?
#
#   ssh <vtep-a> 'sh -s -- --peer 10.10.0.32 --vrf vrf-red --noise-peer 10.20.30.32 --noise-vrf vrf-blue --seconds 10' \
#     < benches/multitenant.sh
#
# Emits ONE JSON object, schema fade-fabric.bench.v1, with a "multitenant" object:
#   baseline_gbps (tenant A alone), degraded_gbps (A while B floods), fairness_pct,
#   noise_gbps, bum_replies, cross_tenant_reachable, pmtu_bytes, checks[{id,verdict,detail}].
#
# The measurement is the isolation claim. A tenant that keeps its baseline while
# another tenant floods has QoS; a tenant that drops to a fifth of it shares a queue,
# and a reply from the other tenant's subnet is a boundary that is not there.
#
# Contract: refuses to load a node with compute processes unless
# FABRIC_I_KNOW_LOAD_IS_SHARED=1; a missing tool is a skip with the reason; nothing
# here writes to the fabric.

set -euo pipefail

PEER=""
VRF=""
NOISE_PEER=""
NOISE_VRF=""
SECONDS_TO_RUN=10
STREAMS=4

while [ $# -gt 0 ]; do
  case "$1" in
    --peer) PEER="$2"; shift 2 ;;
    --vrf) VRF="$2"; shift 2 ;;
    --noise-peer) NOISE_PEER="$2"; shift 2 ;;
    --noise-vrf) NOISE_VRF="$2"; shift 2 ;;
    --seconds) SECONDS_TO_RUN="$2"; shift 2 ;;
    --streams) STREAMS="$2"; shift 2 ;;
    *) printf '{"schema":"fade-fabric.bench.v1","status":"skip","reason":"unknown argument %s","multitenant":{}}\n' "$1"; exit 2 ;;
  esac
done

json_escape() { printf '%s' "$1" | tr -d '\000-\010\013\014\016-\037\177' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | awk 'BEGIN{ORS=""} {if (NR>1) printf "\\n"; printf "%s", $0}'; }

OCCUPANTS=$(command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-compute-apps=pid --format=csv,noheader 2>/dev/null | grep -c . || true)
if [ "${OCCUPANTS:-0}" -gt 0 ] && [ "${FABRIC_I_KNOW_LOAD_IS_SHARED:-}" != "1" ]; then
  printf '{"schema":"fade-fabric.bench.v1","status":"rejected","reason":"%s compute process(es) on this node; a tenancy bench puts load on the fabric they are using. Set FABRIC_I_KNOW_LOAD_IS_SHARED=1 to proceed.","multitenant":{}}\n' "${OCCUPANTS:-0}"
  exit 3
fi

IN_VRF=""
if [ -n "$VRF" ] && [ -e "/sys/class/net/$VRF" ]; then IN_VRF="ip vrf exec $VRF"; fi
NOISE_IN_VRF=""
if [ -n "$NOISE_VRF" ] && [ -e "/sys/class/net/$NOISE_VRF" ]; then NOISE_IN_VRF="ip vrf exec $NOISE_VRF"; fi

HAS_IPERF3=false
command -v iperf3 >/dev/null 2>&1 && HAS_IPERF3=true
REACH=0
[ -n "$PEER" ] && $IN_VRF ping -c 3 -W 1 "$PEER" >/dev/null 2>&1 && REACH=1

# iperf3 needs a receiver on the far end, which is not ours to start: a connection
# that yields nothing is reported as a skip with the reason, never as 0 Gb/s.
# python3 is present on Linux VTEPs and absent on EOS, so the text form is the fallback.
gbits_from_json() {
  python3 -c 'import json,sys
try:
    d = json.load(open(sys.argv[1]))
except Exception:
    print("null"); raise SystemExit
sums = (d.get("end") or {}).get("sum_received") or (d.get("end") or {}).get("sum_sent") or {}
print(round(float(sums.get("bits_per_second") or 0) / 1e9, 3))' "$1" 2>/dev/null || printf 'null'
}

gbits_from_text() {
  awk '/receiver/ {for (i=1; i<=NF; i++) if ($(i+1) ~ /Mbits\/sec|Gbits\/sec/) { v=$i; u=$(i+1); break }
       }
       END { if (v == "") { print "null" } else if (u ~ /Gbits/) { printf "%.3f", v } else { printf "%.3f", v / 1000 } }'
}

iperf_gbps() {
  vrf_prefix=$1
  streams=$2
  peer=$3
  run_s=$4
  if command -v python3 >/dev/null 2>&1; then
    out=$($vrf_prefix iperf3 -c "$peer" -P "$streams" -t "$run_s" -J 2>/dev/null)
    if [ -z "$out" ]; then printf 'null'; return 1; fi
    printf '%s' "$out" | python3 -c 'import json,sys
try:
    d = json.load(sys.stdin)
except Exception:
    print("null"); raise SystemExit
sums = (d.get("end") or {}).get("sum_received") or (d.get("end") or {}).get("sum_sent") or {}
print(round(float(sums.get("bits_per_second") or 0) / 1e9, 3))' 2>/dev/null || printf 'null'
  else
    $vrf_prefix iperf3 -c "$peer" -P "$streams" -t "$run_s" 2>/dev/null | gbits_from_text
  fi
}

BASELINE=$(iperf_gbps "$IN_VRF" 1 "$PEER" "$SECONDS_TO_RUN" || true)
DEGRADED=null
NOISE=null
if [ -n "$NOISE_PEER" ] && $HAS_IPERF3 && [ "$REACH" = 1 ]; then
  # The noise tenant floods while tenant A is measured, then reports its own goodput:
  # fairness is the pair of numbers, never one of them.
  NOISE_OUT=$(mktemp "${TMPDIR:-/tmp}/fade-fabric-noise.XXXXXX")
  $NOISE_IN_VRF iperf3 -c "$NOISE_PEER" -P "$STREAMS" -t $((SECONDS_TO_RUN + 5)) >"$NOISE_OUT" 2>/dev/null &
  NOISE_PID=$!
  sleep 2
  DEGRADED=$(iperf_gbps "$IN_VRF" 1 "$PEER" "$SECONDS_TO_RUN" || true)
  wait "$NOISE_PID" 2>/dev/null || true
  if command -v python3 >/dev/null 2>&1 && [ -s "$NOISE_OUT" ]; then NOISE=$(gbits_from_json "$NOISE_OUT"); fi
  rm -f "$NOISE_OUT"
fi

FAIRNESS=null
if [ "$BASELINE" != null ] && [ "$DEGRADED" != null ]; then
  FAIRNESS=$(python3 -c "b=$BASELINE; d=$DEGRADED; print(round(100.0*d/b,1) if b else 'null')" 2>/dev/null || true)
fi

PMTU=null
for size in 8950 8972 9000; do
  if $IN_VRF ping -c 1 -M "do" -s "$size" "$PEER" >/dev/null 2>&1; then
    PMTU=$((size + 28))
    break
  fi
done

BUM_REPLIES=0
BCAST=""
if [ -n "$PEER" ]; then
  BCAST=$($IN_VRF ip -o route show 2>/dev/null | awk -v peer="$PEER" '$0 ~ peer && /brd/ {for (i=1;i<=NF;i++) if ($i=="brd") print $(i+1)}' | head -1 || true)
  [ -n "$BCAST" ] && BUM_REPLIES=$($IN_VRF ping -c 3 -b "$BCAST" 2>/dev/null | grep -c 'bytes from' || true)
BUM_REPLIES=${BUM_REPLIES:-0}
fi

# Reachability across a tenant boundary is the isolation claim, measured.
CROSS=false
if [ -n "$NOISE_PEER" ] && [ -n "$VRF" ]; then
  $IN_VRF ping -c 1 -W 1 "$NOISE_PEER" >/dev/null 2>&1 && CROSS=true
fi

CHECKS=""
add_check() { CHECKS="$CHECKS${CHECKS:+,}{\"id\":\"$1\",\"verdict\":\"$2\",\"detail\":\"$(json_escape "$3")\"}"; }
if ! $HAS_IPERF3; then
  add_check throughput skip "iperf3 absent: tenant throughput cannot be measured"
elif [ -z "$PEER" ]; then
  add_check throughput skip "no --peer: nothing to measure against"
elif [ "$REACH" = 0 ]; then
  add_check throughput fail "peer $PEER unreachable in $VRF: check the VNI mapping, RT import/export and the loopback route"
elif [ "$BASELINE" = null ]; then
  add_check throughput skip "iperf3 connected to $PEER but returned no JSON: is iperf3 -s running on the far end?"
else
  add_check throughput pass "tenant baseline $BASELINE Gb/s single stream in $VRF"
fi
if [ "$DEGRADED" = null ]; then
  add_check noisy_neighbour skip "no --noise-peer: the isolation claim is not measured, only the baseline is"
elif [ "$FAIRNESS" = null ]; then
  add_check noisy_neighbour skip "fairness not computable from the numbers collected"
elif [ "${FAIRNESS%.*}" -ge 80 ]; then
  add_check noisy_neighbour pass "tenant kept ${FAIRNESS}% of baseline while $NOISE_VRF flooded: the queue boundary holds"
elif [ "${FAIRNESS%.*}" -ge 50 ]; then
  add_check noisy_neighbour warn "tenant fell to ${FAIRNESS}% of baseline: partial isolation, check the shaper/queue mapping for $VRF"
else
  add_check noisy_neighbour fail "tenant fell to ${FAIRNESS}% of baseline while another tenant flooded: they share a queue"
fi
if [ -n "$VRF" ] && [ -n "$NOISE_PEER" ]; then
  if [ "$CROSS" = true ]; then
    add_check boundary fail "$NOISE_PEER answered from inside $VRF: the tenant boundary is not enforced on this path"
  else
    add_check boundary pass "$NOISE_PEER did not answer from inside $VRF"
  fi
else
  add_check boundary skip "needs both --vrf and --noise-peer to probe a tenant boundary"
fi
if [ -n "$BCAST" ]; then
  add_check bum_flood pass "$BUM_REPLIES reply(ies) to the broadcast probe on $BCAST"
else
  add_check bum_flood skip "no broadcast address found for the peer route: BUM probe skipped"
fi

printf '{"schema":"fade-fabric.bench.v1","status":"%s","tool":"iperf3","host":"%s","multitenant":{"vrf":"%s","peer":"%s","noise_vrf":"%s","noise_peer":"%s","seconds":%s,"streams":%s,"baseline_gbps":%s,"degraded_gbps":%s,"noise_gbps":%s,"fairness_pct":%s,"pmtu_bytes":%s,"bum_replies":%s,"cross_tenant_reachable":%s,"reachability":%s,"checks":[%s]}}\n' \
  "$([ "$REACH" = 1 ] && echo ok || echo skip)" "$(json_escape "$(uname -n 2>/dev/null)")" \
  "$(json_escape "$VRF")" "$(json_escape "$PEER")" "$(json_escape "$NOISE_VRF")" "$(json_escape "$NOISE_PEER")" \
  "$SECONDS_TO_RUN" "$STREAMS" "$BASELINE" "$DEGRADED" "$NOISE" "$FAIRNESS" "${PMTU:-null}" "$BUM_REPLIES" "$CROSS" "$REACH" "$CHECKS"
