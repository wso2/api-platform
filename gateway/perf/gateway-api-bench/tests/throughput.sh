#!/bin/bash
# Maximum-throughput test with fortio, with every parameter explicit so a run can be
# reproduced and audited. For each gateway, path and connection count it runs a
# warm-up, then RUNS timed runs, and samples per-container CPU of the gateway's pods
# while each run is going. Results land in RESULTS_DIR as fortio JSON plus cpu-*.txt.
#
#   GATEWAYS     comma-separated ns/name list (default: wso2/wso2)
#   LABEL        name for this run, used in the results path (required), e.g. wso2
#   PATHS        request paths (default "/"; "/headers" hits the RequestHeaderModifier route)
#   CONNECTIONS  connection counts (default "16 64 256 512")
#   DURATION     timed run length (default 30s)
#   WARMUP       warm-up length before each connection count (default 5s)
#   RUNS         timed runs per step (default 3)
#   RESULTS_DIR  default results/<date>/<LABEL>
#   LOADGEN      docker (default) or pod: where fortio runs, see lib.sh
#   CPU_READER   where pod CPU is read from: kind (default; the kind node, with docker exec)
#                or daemonset (the cgroup-reader pods install/loadgen.sh deploys)
#
# Run tests/setup-routes.sh first, and install/loadgen.sh when LOADGEN=pod.
ROOT=$(cd "$(dirname "$0")/.."; pwd)
source "${ROOT}/lib.sh"
set -euo pipefail

: "${LABEL:?set LABEL, e.g. LABEL=wso2}"
PATHS="${PATHS:-/}"
CONNECTIONS="${CONNECTIONS:-16 64 256 512}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-5s}"
RUNS="${RUNS:-3}"
CPU_READER="${CPU_READER:-kind}"
RESULTS_DIR="${RESULTS_DIR:-${ROOT}/results/$(date +%Y-%m-%d)/${LABEL}}"
mkdir -p "${RESULTS_DIR}"

# Record what was measured, next to the numbers.
{
  echo "label: ${LABEL}"
  echo "date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "gateways: ${gateways[*]}"
  echo "paths: ${PATHS}"
  echo "connections: ${CONNECTIONS}"
  echo "duration: ${DURATION} warmup: ${WARMUP} runs: ${RUNS}"
  echo "loadgen: ${LOADGEN} cpu-reader: ${CPU_READER}"
  if [[ "${LOADGEN}" == "pod" ]]; then
    echo "fortio: $(kubectl get deploy fortio -n "${LOADGEN_NS}" -o jsonpath='{.spec.template.spec.containers[0].image} cpu={.spec.template.spec.containers[0].resources.limits.cpu}')"
  else
    echo "fortio: ${FORTIO_IMAGE}"
    echo "docker: $(docker info --format 'cpus={{.NCPU}} mem={{.MemTotal}} kernel={{.KernelVersion}} os={{.OperatingSystem}}')"
  fi
  echo "nodes:"
  kubectl get nodes -o jsonpath='{range .items[*]}  {.metadata.name}: {.metadata.labels.node\.kubernetes\.io/instance-type} {.status.capacity.cpu}cpu {.status.capacity.memory} kubelet={.status.nodeInfo.kubeletVersion} kernel={.status.nodeInfo.kernelVersion} os={.status.nodeInfo.osImage}{"\n"}{end}'
  echo "pods:"
  for gw in "${gateways[@]}"; do
    ns="$(<<<"$gw" cut -d/ -f1)"
    kubectl get pods -n "$ns" -o jsonpath='{range .items[*]}{range .status.containerStatuses[*]}  {.name}: {.image} {.imageID}{"\n"}{end}{end}'
    kubectl get pods -n "$ns" -o jsonpath='{range .items[*]}  {.metadata.name}: node={.spec.nodeName} qos={.status.qosClass} cpu-limit={.spec.containers[0].resources.limits.cpu}{"\n"}{end}'
  done
} > "${RESULTS_DIR}/env.txt"

sample_cpu() { # ns outfile: sample per-container CPU every 5s until killed
  while true; do
    kubectl top pods -n "$1" --containers --no-headers 2>/dev/null | sed "s/^/$(date +%s) /" >> "$2" || true
    sleep 5
  done
}

# proc_cpu ns phase outfile: CPU ticks (utime+stime, USER_HZ) per process in the WSO2
# gateway-runtime pods, where Envoy and the policy engine share one container and
# `kubectl top` cannot tell them apart. Taken before and after each run; summarize.py
# turns the difference into cores. Only pods labelled as a WSO2 gateway-runtime are read.
proc_cpu() {
  local pod
  for pod in $(kubectl get pods -n "$1" -l app.kubernetes.io/component=gateway-runtime \
      --field-selector=status.phase=Running -o name 2>/dev/null); do
    kubectl exec -n "$1" "$pod" -- sh -c 'for f in /proc/[0-9]*/stat; do cat "$f" 2>/dev/null; echo; done' 2>/dev/null |
      awk -v ph="$2" -v pod="${pod#pod/}" -v ts="$(python3 -I -c 'import time; print(int(time.time()*1000))')" \
        'NF > 15 { comm=$2; gsub(/[()]/, "", comm); t[comm] += $14 + $15 } END { for (c in t) print ph, ts, pod, c, t[c] }' >> "$3"
  done
}

# pod_cpu ns phase outfile: cumulative CPU (usage_usec from the pod's cgroup cpu.stat) of
# every pod in the namespace, read on the pod's node: on the kind node with docker exec
# (CPU_READER=kind), or in that node's cgroup-reader pod (CPU_READER=daemonset). Exact and
# the same for every pod, unlike `kubectl top`, whose metrics window lags a short run.
# Taken before and after each run; summarize.py turns the difference into cores. The pod's
# cgroup is found under either kubelet cgroup driver: systemd (kubepods-...-pod<uid>.slice)
# or cgroupfs (pod<uid>).
KIND_NODE="${KIND_NODE:-${CLUSTER_NAME:-gwbench}-control-plane}"
READ_CGROUPS='
  root="$1"; ph="$2"; ts="$3"; shift 3
  for p in "$@"; do
    name="${p%%=*}"; uid="${p#*=}"; uscore="$(echo "$uid" | tr - _)"
    d="$(find "$root" -maxdepth 4 -type d \( -name "*pod${uscore}.slice" -o -name "pod${uid}" \) 2>/dev/null | head -n1)"
    [ -n "$d" ] && echo "$ph $ts $name $(awk "/^usage_usec/ {print \$2}" "$d/cpu.stat")"
  done'
pod_cpu() {
  local ts node pods reader
  ts="$(python3 -I -c 'import time; print(int(time.time()*1000))')"
  while read -r node pods; do
    [[ -n "$pods" ]] || continue
    if [[ "${CPU_READER}" == "daemonset" ]]; then
      reader="$(kubectl get pods -n "${LOADGEN_NS}" -l app=cgroup-reader \
        --field-selector="spec.nodeName=${node}" -o name 2>/dev/null | head -n1)"
      [[ -n "$reader" ]] || continue
      kubectl exec -n "${LOADGEN_NS}" "$reader" -- sh -c "${READ_CGROUPS}" _ /host/cgroup "$2" "$ts" $pods >> "$3" 2>/dev/null || true
    else
      docker exec "${KIND_NODE}" sh -c "${READ_CGROUPS}" _ /sys/fs/cgroup "$2" "$ts" $pods >> "$3" 2>/dev/null || true
    fi
  done < <(kubectl get pods -n "$1" --field-selector=status.phase=Running \
    -o jsonpath='{range .items[*]}{.spec.nodeName}{" "}{.metadata.name}={.metadata.uid}{"\n"}{end}' 2>/dev/null |
    awk '{ pods[$1] = pods[$1] " " $2 } END { for (n in pods) print n pods[n] }')
}

for gw in "${gateways[@]}"; do
  name="$(<<<"$gw" cut -d/ -f2)"
  ns="$(<<<"$gw" cut -d/ -f1)"
  addr="$(gw-target "$gw")"
  [[ -n "$addr" ]] || { echo "no address for gateway $gw" >&2; exit 1; }
  for path in ${PATHS}; do
    ptag="$(<<<"$path" tr '/' '_')"
    for c in ${CONNECTIONS}; do
      echo ">> ${gw} ${path} c=${c}: warm-up ${WARMUP}"
      loadgen load -quiet -c "$c" -qps 0 -t "${WARMUP}" "http://${addr}${path}" >/dev/null 2>&1 || true
      for run in $(seq 1 "${RUNS}"); do
        base="${RESULTS_DIR}/${name}${ptag}-c${c}-r${run}"
        pod_cpu "$ns" start "${base}.pod.txt"
        proc_cpu "$ns" start "${base}.proc.txt"
        sample_cpu "$ns" "${base}.cpu.txt" &
        sampler=$!
        loadgen load -quiet -c "$c" -qps 0 -t "${DURATION}" -p "50,90,99,99.9" -json - "http://${addr}${path}" > "${base}.json" 2>/dev/null || true
        kill "$sampler" 2>/dev/null; wait "$sampler" 2>/dev/null || true
        proc_cpu "$ns" end "${base}.proc.txt"
        pod_cpu "$ns" end "${base}.pod.txt"
        python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); print("   run %s: %.0f rps, codes %s" % (sys.argv[2], d["ActualQPS"], d.get("RetCodes")))' "${base}.json" "$run" || echo "   run $run: no result"
      done
    done
  done
done
echo ">> results in ${RESULTS_DIR}"
