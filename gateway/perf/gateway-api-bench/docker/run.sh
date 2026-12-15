#!/bin/bash
# The throughput test of tests/run-matrix.sh, against the gateway that docker/up.sh
# started. For each gateway size in CPUS it recreates the gateway-runtime container with
# that many CPUs, waits until both routes serve, then for each path and connection count
# runs a warm-up and RUNS timed fortio runs. Results use the same layout and file names
# as the Kubernetes approach, so tests/summarize.py and tests/plot.py read them unchanged:
#
#   results/<RUN_DATE>/cpu<N>/wso2/   fortio JSON, CPU snapshots and env.txt per run
#   results/<RUN_DATE>/cpu<N>/summary.csv
#
#   CPUS         gateway sizes in CPUs (default "4 8 16")
#   PATHS        request paths (default "/ /headers")
#   CONNECTIONS  connection counts (default "16 64 256 512")
#   DURATION     timed run length (default 30s)
#   WARMUP       warm-up length before each connection count (default 5s)
#   RUNS         timed runs per step (default 3)
#   RUN_DATE     results folder name (default today's date)
# plus the image and CPU settings in docker/env.sh. WSO2_ACCESS_LOGS is the one
# docker/up.sh started the gateway with; rerun up.sh to change it.
source "$(dirname "$0")/env.sh"
set -euo pipefail

CPUS="${CPUS:-4 8 16}"
PATHS="${PATHS:-/ /headers}"
CONNECTIONS="${CONNECTIONS:-16 64 256 512}"
DURATION="${DURATION:-30s}"
WARMUP="${WARMUP:-5s}"
RUNS="${RUNS:-3}"
RUN_DATE="${RUN_DATE:-$(date +%Y-%m-%d)}"
[[ -f "${STATE}/config.toml" ]] || { echo "run docker/up.sh first" >&2; exit 1; }
ACCESS_LOGS="$(awk '/^\[router.access_logs\]/ {s=1; next} s && /^enabled/ {print ($3 == "true" ? "on" : "off"); exit}' "${STATE}/config.toml")"
TARGET="http://gateway-runtime:8080"

now_ms() { python3 -I -c 'import time; print(int(time.time()*1000))'; }

# pod_cpu phase outfile: cumulative CPU (usage_usec in the container's cgroup cpu.stat) of
# the two gateway containers, read by the cgroup-reader container. Same format as the
# Kubernetes approach: <phase> <epoch_ms> <name> <usage_usec>.
READ_CGROUPS='
  ph="$1"; ts="$2"; shift 2
  for p in "$@"; do
    name="${p%%=*}"; id="${p#*=}"
    d="$(find /host/cgroup -maxdepth 4 -type d -name "*${id}*" 2>/dev/null | head -n1)"
    [ -n "$d" ] && echo "$ph $ts $name $(awk "/^usage_usec/ {print \$2}" "$d/cpu.stat")"
  done'
pod_cpu() {
  local args=() svc
  for svc in gateway-controller gateway-runtime; do
    args+=("${svc}=$(compose ps -q "${svc}")")
  done
  compose exec -T cgroup-reader sh -c "${READ_CGROUPS}" _ "$1" "$(now_ms)" "${args[@]}" >> "$2" 2>/dev/null || true
}

# proc_cpu phase outfile: CPU ticks per process in the gateway-runtime container, where
# Envoy and the policy engine share one container. Format: <phase> <epoch_ms> <name> <comm> <ticks>.
proc_cpu() {
  compose exec -T gateway-runtime sh -c 'for f in /proc/[0-9]*/stat; do cat "$f" 2>/dev/null; echo; done' 2>/dev/null |
    awk -v ph="$1" -v ts="$(now_ms)" \
      'NF > 15 { comm=$2; gsub(/[()]/, "", comm); t[comm] += $14 + $15 } END { for (c in t) print ph, ts, "gateway-runtime", c, t[c] }' >> "$2"
}

run_size() { # cpus
  local n="$1" out="${ROOT}/results/${RUN_DATE}/cpu$1/wso2"
  echo "=== $(date +%H:%M:%S) WSO2 API Platform Gateway, ${n} CPUs, access logs ${ACCESS_LOGS}"
  layout "${n}"
  compose up -d --no-deps --force-recreate gateway-runtime >/dev/null
  wait_serving
  mkdir -p "${out}"
  {
    echo "label: wso2"
    echo "date: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
    echo "deployment: docker compose (docker/compose.yaml), no Kubernetes"
    echo "paths: ${PATHS}"
    echo "connections: ${CONNECTIONS}"
    echo "duration: ${DURATION} warmup: ${WARMUP} runs: ${RUNS}"
    echo "loadgen: fortio container, cpus=${LOADGEN_CPUS} cpuset=${LOADGEN_CPUSET}"
    echo "docker: $(docker info --format 'cpus={{.NCPU}} mem={{.MemTotal}} arch={{.Architecture}} kernel={{.KernelVersion}} os={{.OperatingSystem}} cgroup={{.CgroupVersion}}')"
    echo "cpu: $(compose exec -T cgroup-reader sh -c 'grep -m1 "model name" /proc/cpuinfo || echo "n/a"' | cut -d: -f2- | sed 's/^ //')"
    echo "containers:"
    for svc in gateway-controller gateway-runtime backend fortio; do
      echo "  ${svc}: $(docker inspect --format '{{.Config.Image}} {{.Image}} cpus={{.HostConfig.NanoCpus}} cpuset={{.HostConfig.CpusetCpus}}' "$(compose ps -q "${svc}")")"
    done
    echo "access logs: ${ACCESS_LOGS}"
  } > "${out}/env.txt"

  local path ptag c run base
  for path in ${PATHS}; do
    ptag="$(<<<"$path" tr '/' '_')"
    for c in ${CONNECTIONS}; do
      echo ">> ${path} c=${c}: warm-up ${WARMUP}"
      loadgen load -quiet -c "$c" -qps 0 -t "${WARMUP}" "${TARGET}${path}" >/dev/null 2>&1 || true
      for run in $(seq 1 "${RUNS}"); do
        base="${out}/wso2${ptag}-c${c}-r${run}"
        pod_cpu start "${base}.pod.txt"
        proc_cpu start "${base}.proc.txt"
        loadgen load -quiet -c "$c" -qps 0 -t "${DURATION}" -p "50,90,99,99.9" -json - "${TARGET}${path}" > "${base}.json" 2>/dev/null || true
        proc_cpu end "${base}.proc.txt"
        pod_cpu end "${base}.pod.txt"
        python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); print("   run %s: %.0f rps, codes %s" % (sys.argv[2], d["ActualQPS"], d.get("RetCodes")))' "${base}.json" "$run" || echo "   run $run: no result"
      done
    done
  done
  python3 -I "${ROOT}/tests/summarize.py" "${ROOT}/results/${RUN_DATE}/cpu${n}"
}

for n in ${CPUS}; do
  run_size "$n"
done
echo ">> results in results/${RUN_DATE}; chart: python3 -I tests/plot.py results/${RUN_DATE}"
