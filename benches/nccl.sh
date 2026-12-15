#!/usr/bin/env bash
# shellcheck shell=bash
# fade-fabric collective benchmark: every collective nccl-tests/rccl-tests measures, over a
# size sweep, stamped with the versions that produced the number.
#
#   ssh <gpu node> 'FABRIC_I_KNOW_LOAD_IS_SHARED=1 sh -s -- --ops all_reduce,alltoall \
#       --min-bytes 1 --max-bytes 1G --matrix' < benches/nccl.sh
#   # the CLI's own spelling works too:
#   sh -s -- --collectives allreduce,allgather --sizes 8M,256M,2G < benches/nccl.sh
#
# Emits ONE JSON object on stdout, schema fade-fabric.bench.v2:
#
#   {"schema","status":"ok|skip|rejected","tool":"nccl-collectives","reason",
#    "versions":{"nccl","cuda","rocm","driver","nccl_tests","mpi"},
#    "env":{...the NCCL_* variables this run ran under...},
#    "sweep":{"min_bytes","max_bytes","factor","iters","warmup","gpus"},
#    "rows":[{"op","size_bytes","count","time_us","algbw_gbps","busbw_gbps","algo","proto"}],
#    "coverage":{"ops_requested":[...],"ops_measured":[...],"ops_skipped":[{"op","reason"}],
#                "rows_per_op":{"<op>":N}},
#    "peak":[{"op","size_bytes","busbw_gbps","algo","proto"}],
#    "matrix":[{"op","algo","proto","size_bytes","busbw_gbps"}],
#    "h2d_gbps","d2h_gbps","d2d_gbps","pcie_link","nvbandwidth_present"}
#
# Four rules, and why each is non-negotiable:
#
#   1. It refuses to load a GPU someone else is using: a resident compute process means the
#      numbers measure that process. Status `rejected`, exit 3, override by the spelled-out
#      FABRIC_I_KNOW_LOAD_IS_SHARED=1.
#   2. Absence is a result. No binary, no libnccl, no NVLink: `skip` with a reason, exit 0.
#      Never a 0 GB/s, never a pass.
#   3. busbw is read from the tool's own out-of-place columns, located by the `# ...` header
#      names because nccl-tests and rccl-tests do not agree on column order.
#   4. `set -o pipefail` plus a grep with no match is an exit. Every pipeline that can end in
#      a no-match grep, and every substitution whose first word may be missing, ends in
#      `|| true`: an abort here writes no artifact, and a missing artifact is how a fabric
#      starts looking clean.
set -euo pipefail

OPS=all_reduce,all_gather,alltoall,broadcast,reduce,reduce_scatter,gather,scatter,alltoallv,sendrecv
MIN_BYTES=1
MAX_BYTES=1G
FACTOR=2
ITERS=20
WARMUP=5
MATRIX=0
NCCL_TESTS_DIR=${FABRIC_NCCL_TESTS_DIR:-}
RCCL_TESTS_DIR=${FABRIC_RCCL_TESTS_DIR:-}
TIMEOUT=${FABRIC_BENCH_TIMEOUT:-900}

while [ $# -gt 0 ]; do
  case "$1" in
    --ops|--collectives) OPS=$2; shift 2 ;;
    --op) OPS=$2; shift 2 ;;
    --min-bytes|--minbytes) MIN_BYTES=$2; shift 2 ;;
    --max-bytes|--maxbytes) MAX_BYTES=$2; shift 2 ;;
    --sizes)
      # The CLI sends a comma list of sizes; read it as the ends of the sweep, which is what
      # a factor-2 scan of the same range measures.
      MIN_BYTES=$(printf '%s' "$2" | cut -d, -f1)
      MAX_BYTES=$(printf '%s' "$2" | awk -F, '{print $NF}')
      shift 2 ;;
    --factor) FACTOR=$2; shift 2 ;;
    --iters) ITERS=$2; shift 2 ;;
    --warmup) WARMUP=$2; shift 2 ;;
    --dir) NCCL_TESTS_DIR=$2; shift 2 ;;
    --matrix) MATRIX=1; shift ;;
    --timeout) TIMEOUT=$2; shift 2 ;;
    *) printf 'unknown argument: %s\n' "$1" >&2; exit 2 ;;
  esac
done

WORK=$(mktemp -d /tmp/fab-nccl.XXXXXX)
trap 'rm -rf "$WORK"' EXIT

# Drops every control byte except tab and newline first: `nvidia-smi topo -m` emits ANSI
# colour, and a raw ESC in the payload makes the whole artifact unparseable.
json_escape() { printf '%s' "$1" | tr -d '\000-\010\013\014\016-\037\177' | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr -d '\r' | awk 'BEGIN{ORS=""} {if (NR>1) printf "\\n"; printf "%s", $0}'; }
jstr() { printf '"%s"' "$(json_escape "$1")"; }
q() { [ -n "${1:-}" ] && jstr "$1" || printf 'null'; }

# The schema is emitted by every exit path, so a reader always gets a document.
emit_skip() { # reason
  printf '{"schema":"fade-fabric.bench.v2","status":"skip","tool":"nccl-collectives","reason":%s,"versions":{"nccl":null,"cuda":null,"rocm":null,"driver":null,"nccl_tests":null,"mpi":null},"rows":[],"coverage":{"ops_requested":[],"ops_measured":[],"ops_skipped":[],"rows_per_op":{}},"peak":[],"matrix":[]}\n' "$(jstr "$1")"
  exit 0
}

emit_rejected() { # reason
  printf '{"schema":"fade-fabric.bench.v2","status":"rejected","tool":"nccl-collectives","reason":%s,"rows":[],"coverage":{"ops_requested":[],"ops_measured":[],"ops_skipped":[],"rows_per_op":{}},"peak":[],"matrix":[]}\n' "$(jstr "$1")"
  exit 3
}

to_bytes() { # 8M -> 8388608 (metadata only: the sweep is passed through verbatim)
  printf '%s' "$1" | awk '{
    v=$0; u=substr(v,length(v),1); n=v
    if (u ~ /[KkMmGgTt]/) {
      n=substr(v,1,length(v)-1)
      m=1073741824
      if (u=="K"||u=="k") m=1024; else if (u=="M"||u=="m") m=1048576; else if (u=="T"||u=="t") m=1099511627776
    }
    printf "%d", n*m }'
}

count_gpus() {
  if command -v nvidia-smi >/dev/null 2>&1; then nvidia-smi -L 2>/dev/null | grep -c '^GPU ' || true
  elif [ -d /opt/rocm ] && command -v rocm-smi >/dev/null 2>&1; then rocm-smi -l 2>/dev/null | grep -c 'GPU' || true
  else echo 0; fi
}

occupants() {
  command -v nvidia-smi >/dev/null 2>&1 || return 0
  nvidia-smi --query-compute-apps=pid,used_memory,process_name --format=csv,noheader 2>/dev/null | grep -v '^[[:space:]]*$' || true
}

# find_bin <op>: nccl-tests names the binary after the collective (`all_reduce_perf`).
find_bin() {
  name="${1}_perf"
  for dir in "$NCCL_TESTS_DIR" "$RCCL_TESTS_DIR" /usr/local/bin /usr/bin "$PWD/third_party/nccl-tests/build" "$PWD/third_party/rccl-tests/build"; do
    [ -n "$dir" ] || continue
    if [ -x "$dir/$name" ]; then printf '%s' "$dir/$name"; return 0; fi
  done
  if command -v "$name" >/dev/null 2>&1; then command -v "$name"; return 0; fi
  return 1
}

first_line_of() { # binary: a build stamp if the binary states one, else nothing
  [ -x "$1" ] || return 0
  "$1" --version 2>&1 | grep -iE 'version|nccl-tests|rccl-tests' | head -1 || true
}

# A `grep -q` inside a pipeline under `set -o pipefail` is a lie generator: grep exits at the
# first match, the writer dies of SIGPIPE (141), pipefail reports the writer, and the branch
# fires as if nothing matched. That is how a box with NCCL installed reports "no libnccl".
has_lib() { # a shared library the loader can see, by cache or by path
  cache=$(ldconfig -p 2>/dev/null | grep -iE "lib$1\.so" || true)
  [ -n "$cache" ] && return 0
  paths=$(ls -1 "/usr/lib/lib$1"* "/usr/lib64/lib$1"* /usr/lib/*/lib$1* /usr/local/lib/lib$1* /opt/rocm/lib/lib$1* 2>/dev/null || true)
  [ -n "$paths" ]
}

count_matches() { # a match count over captured text: no live writer, so no SIGPIPE
  printf '%s\n' "$1" | grep -c "$2" || true
}

# The versions that produced every number below. None-safe: an unreadable one is null.
VENDOR=cuda
if [ -d /opt/rocm ] && ! command -v nvidia-smi >/dev/null 2>&1; then VENDOR=rocm; fi
V_NCCL=""; V_CUDA=""; V_ROCM=""; V_DRIVER=""; V_MPI=""; V_NCCL_TESTS=""
V_NCCL=$(
  for h in /usr/include/nccl.h /usr/local/include/nccl.h /opt/rocm/include/nccl.h /opt/rocm/include/rccl/rccl.h; do
    [ -f "$h" ] || continue
    awk '/define NCCL_MAJOR/ {maj=$3} /define NCCL_MINOR/ {min=$3} /define NCCL_PATCH/ {pat=$3} END {if (maj && min) printf "%s.%s.%s", maj, min, pat}' "$h"
  done | head -1
)
V_DRIVER=$( { cat /sys/module/nvidia/version 2>/dev/null; cat /sys/module/amdgpu/version 2>/dev/null; true; } | head -1)
# Every probe ends in `true`: under set -eo pipefail a group whose last command is a
# `command -v` test that fails (no nvcc, no rocm-smi) aborts the whole bench silently, and a
# box that reports no CUDA is a box with CUDA 13.5 on it.
V_CUDA=$( { cat /usr/local/cuda/version.json 2>/dev/null | tr -d ' \n' | sed -n 's/.*"version":"\([0-9.]*\)".*/\1/p'; command -v nvcc >/dev/null 2>&1 && nvcc --version 2>&1 | sed -n 's/.*release \([0-9.]*\).*/\1/p'; true; } | head -1)
V_ROCM=$( { cat /opt/rocm/.info/version 2>/dev/null; command -v rocm-smi >/dev/null 2>&1 && rocm-smi --version 2>&1 | head -1; true; } | head -1)
V_MPI=$( { command -v ompi_info >/dev/null 2>&1 && ompi_info --parsable 2>/dev/null | sed -n 's/.*mpirun: Version:\s*\(.*\)/\1/p'; command -v mpirun >/dev/null 2>&1 && mpirun --version 2>&1 | sed -n 's/.*(Open MPI) \([0-9.]*\).*/\1/p'; true; } | head -1)

GPUS=$(count_gpus)

if [ "$GPUS" = "0" ]; then
  emit_skip "no GPU visible to nvidia-smi or rocm-smi on this box"
fi

BUSY=$(occupants)
if [ -n "$BUSY" ] && [ "${FABRIC_I_KNOW_LOAD_IS_SHARED:-0}" != "1" ]; then
  emit_rejected "GPU busy, refusing to measure: $(printf '%s' "$BUSY" | head -3 | tr '\n' ';'). Re-run with FABRIC_I_KNOW_LOAD_IS_SHARED=1 only if this GPU is yours to burn"
fi

if [ "$VENDOR" = rocm ] && ! has_lib rccl; then
  emit_skip "no librccl in the loader cache: RCCL collectives cannot be measured here"
fi
if [ "$VENDOR" = cuda ] && ! has_lib nccl; then
  emit_skip "no libnccl in the loader cache: install libnccl2, or read sections.sw.nccl_lib in the census to see what the runtime is"
fi

# `sendrecv` needs two ranks; nccl-tests runs it as a pair inside the -g group.
REQUESTED=$(printf '%s' "$OPS" | tr ',' ' ')

# rows.tsv: op size count time algbw busbw algo proto
DATA="$WORK/rows.tsv"
: > "$DATA"
SKIPS=""
MEASURED=""
V_NCCL_TESTS=""

# parse_rows <log> <op> <algo> <proto>: append `<op> <size> <count> <time> <algbw> <busbw>
# <algo> <proto>` for every data line. Column positions come from the `#` header, because
# nccl-tests and rccl-tests order the out-of-place group differently.
parse_rows() {
  awk -v op="$2" -v algo="$3" -v proto="$4" '
    /^#/ {
      # The header carries a leading `#` field the data rows do not have, so every column named
      # in it sits one to the right of its position in a data line.
      off = ($1 == "#") ? 1 : 0
      for (i = 1; i <= NF; i++) {
        if (f["size"]  == 0 && $i == "size")  f["size"]  = i - off
        if (f["count"] == 0 && $i == "count") f["count"] = i - off
        if (f["time"]  == 0 && $i == "time")  f["time"]  = i - off
        if (f["algbw"] == 0 && $i == "algbw") f["algbw"] = i - off
        if (f["busbw"] == 0 && $i == "busbw") f["busbw"] = i - off
      }
      next
    }
    NF >= 6 {
      # Documented fallback for a header that names nothing: nccl-tests positions.
      s = f["size"] ? f["size"] : 1
      c = f["count"] ? f["count"] : 2
      t = f["time"] ? f["time"] : 6
      a = f["algbw"] ? f["algbw"] : 7
      b = f["busbw"] ? f["busbw"] : 8
      # A column that is not a number means the mapping is wrong, not that the fabric is slow.
      # Emitting it puts `"busbw": "-"` in a report, which is how a parse bug reaches a gate.
      if ($s !~ /^[0-9]+$/ || $t !~ /^[0-9.]+$/ || $a !~ /^[0-9.]+$/ || $b !~ /^[0-9.]+$/) next
      printf "%s %s %s %s %s %s %s %s\n", op, $s, $c, $t, $a, $b, (algo == "" ? "-" : algo), (proto == "" ? "-" : proto)
    }' "$1" >> "$DATA"
}

run_op() { # op bin algo proto  -> prints "<n> <reason>"
  op=$1; bin=$2; algo=$3; proto=$4
  log="$WORK/${op}-${algo:-base}-${proto:-base}.log"
  before=$(wc -l < "$DATA")
  if [ -n "$algo" ]; then NCCL_ALGO=$algo; export NCCL_ALGO; fi
  if [ -n "$proto" ]; then NCCL_PROTO=$proto; export NCCL_PROTO; fi
  reason=""
  if ! timeout "$TIMEOUT" "$bin" -b "$MIN_BYTES" -e "$MAX_BYTES" -f "$FACTOR" -g "$GPUS" -t 1 -n "$ITERS" -w "$WARMUP" > "$log" 2>&1; then
    reason=$(tail -3 "$log" 2>/dev/null | tr '\n' ' ' | sed 's/^ *//')
  fi
  unset NCCL_ALGO NCCL_PROTO
  parse_rows "$log" "$op" "$algo" "$proto" || true
  after=$(wc -l < "$DATA")
  printf '%s %s' "$((after - before))" "${reason:-no result row in output (arch mismatch, CUDA_ARCHS, or a comm failure)}"
}

for op in $REQUESTED; do
  bin=$(find_bin "$op" || true)
  if [ -z "$bin" ]; then
    SKIPS="$SKIPS{\"op\":$(jstr "$op"),\"reason\":\"binary ${op}_perf absent: build nccl-tests/rccl-tests\"},"
    continue
  fi
  [ -n "$V_NCCL_TESTS" ] || V_NCCL_TESTS=$(first_line_of "$bin")
  out=$(run_op "$op" "$bin" "" "")
  n=${out%% *}
  reason=${out#* }
  if [ "${n:-0}" -gt 0 ]; then
    MEASURED="$MEASURED{\"op\":$(jstr "$op"),\"rows\":$n},"
  else
    SKIPS="$SKIPS{\"op\":$(jstr "$op"),\"reason\":$(jstr "$reason")},"
  fi
done

if [ "$MATRIX" = "1" ]; then
  bin=$(find_bin all_reduce || true)
  if [ -n "$bin" ]; then
    for algo in Ring Tree; do
      for proto in LL128 Simple; do
        run_op "all_reduce" "$bin" "$algo" "$proto" > /dev/null || true
      done
    done
  fi
fi

# rows + coverage + peak + matrix, all from the same TSV: one source, no double bookkeeping.
ROWS=$(awk '{printf "{\"op\":\"%s\",\"size_bytes\":%s,\"count\":%s,\"time_us\":%s,\"algbw_gbps\":%s,\"busbw_gbps\":%s,\"algo\":%s,\"proto\":%s},", $1, $2, $3, $4, $5, $6, ($7=="-"?"null":"\"" $7 "\""), ($8=="-"?"null":"\"" $8 "\"")} END {}' "$DATA")
ROWS=${ROWS%,}
PEAK=$(awk '{ key=$1; if (!(key in best) || $6+0 > best[key]+0 || ($6+0 == best[key]+0 && $2+0 > bestsize[key]+0)) { best[key]=$6; bestsize[key]=$2; algo[key]=$7; proto[key]=$8 } } END { for (k in best) printf "{\"op\":\"%s\",\"size_bytes\":%s,\"busbw_gbps\":%s,\"algo\":%s,\"proto\":%s},", k, bestsize[k], best[k], (algo[k]=="-"?"null":"\"" algo[k] "\""), (proto[k]=="-"?"null":"\"" proto[k] "\"") }' "$DATA")
PEAK=${PEAK%,}
MATRIX_ROWS=$(awk '$7 != "-" {printf "{\"op\":\"%s\",\"algo\":\"%s\",\"proto\":\"%s\",\"size_bytes\":%s,\"busbw_gbps\":%s},", $1, $7, $8, $2, $6}' "$DATA")
MATRIX_ROWS=${MATRIX_ROWS%,}
ROWS_PER_OP=$(awk '{n[$1]++} END {first=1; for (k in n) { printf "%s\"%s\":%d", (first?"":","), k, n[k]; first=0 } }' "$DATA")
MEASURED_OPS=$(awk '!seen[$1]++ {printf "\"%s\",", $1}' "$DATA")
MEASURED_OPS=${MEASURED_OPS%,}
SKIPS=${SKIPS%,}

# PCIe host<->device and device<->device: nvbandwidth is the tool of record.
H2D=""; D2H=""; D2D=""
if command -v nvbandwidth >/dev/null 2>&1; then
  nb=$(nvbandwidth -t device_to_host_ce,host_to_device_ce,device_to_device_copy 2>&1 || true)
  H2D=$(printf '%s' "$nb" | awk '/host_to_device/ {print $NF; exit}')
  D2H=$(printf '%s' "$nb" | awk '/device_to_host/ {print $NF; exit}')
  D2D=$(printf '%s' "$nb" | awk '/device_to_device/ {print $NF; exit}')
fi
PCIE_LINK=$(nvidia-smi --query-gpu=pcie.link.gen.current,pcie.link.width.current --format=csv,noheader 2>/dev/null | head -1 || true)
TOPO=$(nvidia-smi topo -m 2>/dev/null | sed -e 's/\x1b\[[0-9;]*m//g' | head -8 || true)
P2P=unknown
if command -v nvidia-smi >/dev/null 2>&1; then
  NVLINK=$(nvidia-smi nvlink -s 2>/dev/null || true)
  if [ "$(count_matches "$NVLINK" 'nvlink active')" -gt 0 ]; then P2P=nvlink
  elif [ "$(count_matches "$TOPO" '\b(SYS|NODE|PHB|PIX)\b')" -gt 0 ]; then P2P=pci
  fi
fi

STATUS=ok
REASON=""
if [ ! -s "$DATA" ]; then
  STATUS=skip
  REASON="no collective produced a row: ${SKIPS:-no nccl-tests binary was found}"
fi

ENV_JSON=$(printf '"NCCL_ALGO":%s,"NCCL_PROTO":%s,"NCCL_MIN_NCHANNELS":%s,"NCCL_MAX_NCHANNELS":%s,"NCCL_NTHREADS":%s,"NCCL_IB_QPS_PER_CONNECTION":%s,"NCCL_IB_PCI_RELAXED_ORDERING":%s,"NCCL_MNNVL_ENABLE":%s,"NCCL_NET_GDR_LEVEL":%s' \
  "$(q "${NCCL_ALGO:-}")" "$(q "${NCCL_PROTO:-}")" "$(q "${NCCL_MIN_NCHANNELS:-}")" "$(q "${NCCL_MAX_NCHANNELS:-}")" "$(q "${NCCL_NTHREADS:-}")" \
  "$(q "${NCCL_IB_QPS_PER_CONNECTION:-}")" "$(q "${NCCL_IB_PCI_RELAXED_ORDERING:-}")" "$(q "${NCCL_MNNVL_ENABLE:-}")" "$(q "${NCCL_NET_GDR_LEVEL:-}")")

printf '{"schema":"fade-fabric.bench.v2","status":"%s","tool":"nccl-collectives","reason":%s,"vendor":"%s","p2p":"%s","topology":%s,"gpus":%s,"iters":%s,"warmup":%s,"timeout_s":%s,"versions":{"nccl":%s,"cuda":%s,"rocm":%s,"driver":%s,"nccl_tests":%s,"mpi":%s},"env":{%s},"sweep":{"min_bytes":%s,"max_bytes":%s,"factor":%s,"iters":%s,"warmup":%s,"gpus":%s},"rows":[%s],"coverage":{"ops_requested":[%s],"ops_measured":[%s],"ops_skipped":[%s],"rows_per_op":{%s}},"peak":[%s],"matrix":[%s],"h2d_gbps":%s,"d2h_gbps":%s,"d2d_gbps":%s,"pcie_link":%s,"nvbandwidth_present":%s}\n' \
  "$STATUS" "$(q "$REASON")" "$VENDOR" "$P2P" "$(q "$TOPO")" "$GPUS" "$ITERS" "$WARMUP" "$TIMEOUT" \
  "$(q "$V_NCCL")" "$(q "$V_CUDA")" "$(q "$V_ROCM")" "$(q "$V_DRIVER")" "$(q "${V_NCCL_TESTS:-}")" "$(q "$V_MPI")" \
  "$ENV_JSON" "$(to_bytes "$MIN_BYTES")" "$(to_bytes "$MAX_BYTES")" "$FACTOR" "$ITERS" "$WARMUP" "$GPUS" \
  "$ROWS" \
  "$(printf '%s' "$REQUESTED" | tr ' ' '\n' | sed -e 's/^/"/' -e 's/$/"/' | paste -sd, -)" \
  "$MEASURED_OPS" "$SKIPS" "$ROWS_PER_OP" "$PEAK" "$MATRIX_ROWS" \
  "${H2D:-null}" "${D2H:-null}" "${D2D:-null}" "$(q "$PCIE_LINK")" \
  "$(command -v nvbandwidth >/dev/null 2>&1 && echo true || echo false)"

[ "$STATUS" = ok ] && exit 0 || exit 0
