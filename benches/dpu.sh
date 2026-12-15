#!/usr/bin/env bash
# shellcheck shell=bash
# fade-fabric DPU / GPUDirect bench: the RDMA path a GPU actually uses.
#
#   ssh <gpu node> 'sh -s -- --peer 10.0.0.32 --dev mlx5_0 --seconds 10' < benches/dpu.sh
#
# Emits ONE JSON object on stdout, schema fade-fabric.bench.v1, with a "dpu" object:
#   peermem, gdr_bw_gbps (GPU memory registered for RDMA), rdma_bw_gbps (host memory,
# the comparison point), offloaded_flows, arm_side, checks[{id,verdict,detail}].
#
# Contract, same as the other benches:
#   Refuses to run while a compute process occupies a GPU unless
#   FABRIC_I_KNOW_LOAD_IS_SHARED=1 says the operator accepts the interference.
#   A missing tool is a skip with the reason, never a zero, never a guess.
#   Read-only on the fabric: no module loads, no devlink mode changes, no mlxconfig.
#
# Why both numbers: ib_write_bw with --use_cuda measures the GPU in the RDMA path;
# without it the same command measures the host-staged path. The gap between them is
# what peermem and the DPU are buying, and it is the number a slow collective hides.

set -euo pipefail

PEER=""
DEV=""
SECONDS_TO_RUN=10
GPU=0

while [ $# -gt 0 ]; do
  case "$1" in
    --peer) PEER="$2"; shift 2 ;;
    --dev) DEV="$2"; shift 2 ;;
    --seconds) SECONDS_TO_RUN="$2"; shift 2 ;;
    --gpu) GPU="$2"; shift 2 ;;
    *) printf '{"schema":"fade-fabric.bench.v1","status":"skip","reason":"unknown argument %s","dpu":{}}\n' "$1"; exit 2 ;;
  esac
done

json_escape() { printf '%s' "$1" | tr -d '\000-\010\013\014\016-\037\177' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | awk 'BEGIN{ORS=""} {if (NR>1) printf "\\n"; printf "%s", $0}'; }

OCCUPANTS=$(command -v nvidia-smi >/dev/null 2>&1 && nvidia-smi --query-compute-apps=pid --format=csv,noheader 2>/dev/null | grep -c . || true)
if [ "${OCCUPANTS:-0}" -gt 0 ] && [ "${FABRIC_I_KNOW_LOAD_IS_SHARED:-}" != "1" ]; then
  printf '{"schema":"fade-fabric.bench.v1","status":"rejected","reason":"%s compute process(es) on this node; a DPU/GDR bench adds RDMA load to GPUs that are serving. Set FABRIC_I_KNOW_LOAD_IS_SHARED=1 to proceed.","dpu":{}}\n' "${OCCUPANTS:-0}"
  exit 3
fi

PEERMEM=false
lsmod 2>/dev/null | grep -qE '\bnvidia_peermem\b|\bpeermem\b' && PEERMEM=true
[ -e /sys/kernel/mm/memory_peers ] && PEERMEM=true

GDR_BW=null
RDMA_BW=null
PEERTEST=""
command -v ib_write_bw >/dev/null 2>&1 && PEERTEST=ib_write_bw
[ -z "$PEERTEST" ] && command -v ib_read_bw >/dev/null 2>&1 && PEERTEST=ib_read_bw

DEV_ARG=""
[ -n "$DEV" ] && DEV_ARG="-d $DEV"

# The host-staged baseline first: it is the number the fabric gets without peermem.
if [ -n "$PEERTEST" ] && [ -n "$PEER" ]; then
  BASE=$($PEERTEST $DEV_ARG -q 8 -s 1048576 -D "$SECONDS_TO_RUN" "$PEER" 2>&1 | grep -E '^\s*1048576|^\s*[0-9]+ ' | tail -1 || true)
  RDMA_BW=$(printf '%s' "$BASE" | awk '{for(i=1;i<=NF;i++) if ($i ~ /^[0-9.]+$/ && $(i+1) ~ /MBsec|GBsec|MB/s|Gb\/sec/) print $(i+2)}' | head -1)
  [ -z "$RDMA_BW" ] && RDMA_BW=$(printf '%s' "$BASE" | awk '{print $(NF-2)}')
elif [ -n "$PEERTEST" ]; then
  # Loopback on the local RDMA device: a floor, not a fabric measurement.
  $PEERTEST $DEV_ARG -q 8 -s 1048576 -D 3 >/dev/null 2>&1 &
  SRV=$!
  sleep 1
  LOOP=$($PEERTEST $DEV_ARG -q 8 -s 1048576 -D 3 localhost 2>&1 | tail -2 || true)
  kill "$SRV" >/dev/null 2>&1 || true
  RDMA_BW=$(printf '%s' "$LOOP" | awk '{print $(NF-2)}' | tail -1)
fi

# GPUDirect: same test with GPU memory registered. --use_cuda is the whole difference.
if [ -n "$PEERTEST" ] && $PEERMEM; then
  if [ -n "$PEER" ]; then
    GDR=$($PEERTEST $DEV_ARG --use_cuda=$GPU -q 8 -s 1048576 -D "$SECONDS_TO_RUN" "$PEER" 2>&1 | grep -E '^\s*1048576|^\s*[0-9]+ ' | tail -1 || true)
  else
    $PEERTEST $DEV_ARG --use_cuda=$GPU -q 8 -s 1048576 -D 3 >/dev/null 2>&1 &
    SRV=$!
    sleep 1
    GDR=$($PEERTEST $DEV_ARG --use_cuda=$GPU -q 8 -s 1048576 -D 3 localhost 2>&1 | tail -2 || true)
    kill "$SRV" >/dev/null 2>&1 || true
  fi
  GDR_BW=$(printf '%s' "$GDR" | awk '{print $(NF-2)}' | tail -1)
fi

OFFLOADED=$(command -v ovs-appctl >/dev/null 2>&1 && ovs-appctl dpctl/dump-flows -m 2>/dev/null | grep -c 'dp:doca\|dp:offloads\|packet_type' || true)
FLOW_COUNT=${OFFLOADED:-0}
REPS=$(command -v devlink >/dev/null 2>&1 && devlink port show 2>/dev/null | grep -cE 'pcisf|flavour pcisf' || true)
SF_COUNT=${REPS:-0}
ESW=$(command -v devlink >/dev/null 2>&1 && devlink dev eswitch show pci/0000:00:00.0 2>&1 | head -1 | grep -oE 'mode [a-z]+' | head -1 || true)
ARM=""
for addr in 192.168.100.2 192.168.100.1; do
  ping -c1 -W1 "$addr" >/dev/null 2>&1 && ARM="$ARM $addr"
done
NVMEOF=false
command -v nvme >/dev/null 2>&1 && nvme list-subsys 2>/dev/null | grep -qiE 'nqn|Discovery' && NVMEOF=true

CHECKS=""
add_check() { CHECKS="$CHECKS${CHECKS:+,}{\"id\":\"$1\",\"verdict\":\"$2\",\"detail\":\"$(json_escape "$3")\"}"; }
if $PEERMEM; then
  add_check peermem pass "peermem present: GPU memory can be registered for RDMA"
else
  add_check peermem fail "no peermem: the collective stages through host RAM, so the GPU is out of the RDMA path"
fi
if [ -z "$PEERTEST" ]; then
  add_check perftest skip "ib_write_bw/ib_read_bw absent (perftest): no RDMA bandwidth measurement is possible"
elif [ -z "$PEER" ]; then
  add_check perftest warn "no --peer given: numbers are local loopback, which is a floor and not a fabric result"
else
  add_check perftest pass "measured against $PEER over $SECONDS_TO_RUN s"
fi
if [ "$GDR_BW" = null ] || [ -z "$GDR_BW" ]; then
  add_check gdr skip "no GPUDirect number: peermem off, perftest absent, or CUDA support missing in perftest"
else
  add_check gdr pass "GPUDirect measured; compare against the host-staged number in the same artifact"
fi
if [ "$FLOW_COUNT" = 0 ]; then
  add_check offload skip "zero offloaded flows reported by OVS: no DPU offload to measure, or OVS is not in the path"
else
  add_check offload pass "$FLOW_COUNT offloaded flow(s) present"
fi
add_check nvmeof "$([ "$NVMEOF" = true ] && echo pass || echo skip)" "nvme-of subsystems: $NVMEOF"

printf '{"schema":"fade-fabric.bench.v1","status":"%s","tool":"perftest","host":"%s","gpus":"%s","dpu":{"peermem":%s,"rdma_bw_gbps":%s,"gdr_bw_gbps":%s,"dev":"%s","peer":"%s","seconds":%s,"offloaded_flows":%s,"sub_functions":%s,"eswitch":"%s","arm_side_reachable":"%s","nvme_fabrics":%s,"checks":[%s]}}\n' \
  "$([ -n "$PEERTEST" ] && echo ok || echo skip)" "$(json_escape "$(uname -n 2>/dev/null)")" "$GPU" "$PEERMEM" "${RDMA_BW:-null}" "${GDR_BW:-null}" \
  "$(json_escape "$DEV")" "$(json_escape "$PEER")" "$SECONDS_TO_RUN" "$FLOW_COUNT" "$SF_COUNT" "$(json_escape "${ESW:-unknown}")" "$(json_escape "${ARM# }")" "$NVMEOF" "$CHECKS"
