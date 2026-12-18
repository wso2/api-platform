# Shared settings for the Docker approach. Sourced by docker/up.sh, docker/run.sh and
# docker/down.sh; it defines:
#
#   compose      docker compose for docker/compose.yaml:  compose ps
#   layout N     sets the CPU set of every container for a gateway-runtime of N CPUs
#   loadgen      runs fortio in the fortio container:      loadgen load -c 64 ... <url>
#   http-code    prints the status code (or "none") of one GET: http-code <url>
#
# Images (as for the Kubernetes approach, see QUICKSTART.md step 2):
#   WSO2_GW_TAG           image tag of gateway-controller and gateway-runtime (required)
#   WSO2_GW_REGISTRY      registry of both images (default ghcr.io/wso2/api-platform)
#   WSO2_GW_IMAGE_PREFIX  prefix of both repository names, e.g. apip-perf-
#
# CPU placement. CPUs are handed out by whole physical core (hyperthread siblings
# together), in this order, so no two containers share a core:
#   RESERVED_CPUS    left for the OS and Docker (default 4)
#   CONTROLLER_CPUS  gateway-controller, also used by the cgroup reader (default 2)
#   LOADGEN_CPUS     fortio (default 24)
#   BACKEND_CPUS     the backend (default 12)
#   then the gateway-runtime, sized per run.
#
# Ports published on 127.0.0.1 of the Docker host:
#   CONTROLLER_PORT    the controller's REST API (default 9090)
#   GATEWAY_HTTP_PORT  the gateway's HTTP ingress, for a manual curl (default 8080)
# The defaults fit a 64 vCPU machine with gateway sizes up to 16 (4+2+24+12+16 = 58).

DOCKER_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")"; pwd)"
ROOT="$(cd "${DOCKER_DIR}/.."; pwd)"
STATE="${DOCKER_DIR}/.state"

: "${WSO2_GW_REGISTRY:=ghcr.io/wso2/api-platform}"
: "${WSO2_GW_IMAGE_PREFIX:=}"
if [[ -n "${WSO2_GW_TAG:-}" ]]; then
  export WSO2_GW_CONTROLLER_IMAGE="${WSO2_GW_REGISTRY}/${WSO2_GW_IMAGE_PREFIX}gateway-controller:${WSO2_GW_TAG}"
  export WSO2_GW_RUNTIME_IMAGE="${WSO2_GW_REGISTRY}/${WSO2_GW_IMAGE_PREFIX}gateway-runtime:${WSO2_GW_TAG}"
fi
export FORTIO_IMAGE="${FORTIO_IMAGE:-fortio/fortio:1.77.0}"
export READER_IMAGE="${READER_IMAGE:-busybox:1.37}"
export BACKEND_IMAGE="${BACKEND_IMAGE:-howardjohn/hyper-server}"
export RESERVED_CPUS="${RESERVED_CPUS:-4}" CONTROLLER_CPUS="${CONTROLLER_CPUS:-2}"
export LOADGEN_CPUS="${LOADGEN_CPUS:-24}" BACKEND_CPUS="${BACKEND_CPUS:-12}"
export CONTROLLER_PORT="${CONTROLLER_PORT:-9090}" GATEWAY_HTTP_PORT="${GATEWAY_HTTP_PORT:-8080}"
WSO2_ACCESS_LOGS="${WSO2_ACCESS_LOGS:-off}"

# compose: docker compose for docker/compose.yaml, with the settings of the last layout
# (docker/.state/compose.env), so later commands see the same images and CPU sets.
compose() {
  local envf=()
  [[ -f "${STATE}/compose.env" ]] && envf=(--env-file "${STATE}/compose.env")
  docker compose -f "${DOCKER_DIR}/compose.yaml" "${envf[@]}" "$@"
}

# cpu_order: the host's CPU numbers, grouped by physical core (siblings next to each
# other), cores in ascending order. Read in a container, so it works on any Docker host.
cpu_order() {
  docker run --rm "${READER_IMAGE}" sh -c \
    'for d in /sys/devices/system/cpu/cpu[0-9]*; do echo "${d##*/cpu} $(cat "$d/topology/thread_siblings_list" 2>/dev/null)"; done' |
    python3 -I -c '
import sys
def expand(s):
    out = []
    for part in s.split(","):
        a, _, b = part.partition("-")
        out += range(int(a), int(b or a) + 1)
    return out
cores = {}
for line in sys.stdin:
    cpu, *sib = line.split()
    cores.setdefault(tuple(expand(sib[0])) if sib else (int(cpu),), None)
print(" ".join(str(c) for core in sorted(cores, key=min) for c in sorted(core)))'
}

# layout N: sets CONTROLLER_CPUSET, LOADGEN_CPUSET, BACKEND_CPUSET, RUNTIME_CPUSET and
# RUNTIME_CPUS for a gateway-runtime of N CPUs, and fails if the host has too few.
layout() {
  local n="$1" order need
  read -r -a order <<< "$(cpu_order)"
  need=$((RESERVED_CPUS + CONTROLLER_CPUS + LOADGEN_CPUS + BACKEND_CPUS + n))
  if (( need > ${#order[@]} )); then
    echo "needs ${need} CPUs (${RESERVED_CPUS} reserved + ${CONTROLLER_CPUS} controller + ${LOADGEN_CPUS} fortio + ${BACKEND_CPUS} backend + ${n} gateway), the host has ${#order[@]}" >&2
    return 1
  fi
  local i="${RESERVED_CPUS}"
  slice() { local IFS=,; echo "${order[*]:$1:$2}"; }
  export CONTROLLER_CPUSET="$(slice "$i" "${CONTROLLER_CPUS}")"; i=$((i + CONTROLLER_CPUS))
  export LOADGEN_CPUSET="$(slice "$i" "${LOADGEN_CPUS}")";       i=$((i + LOADGEN_CPUS))
  export BACKEND_CPUSET="$(slice "$i" "${BACKEND_CPUS}")";       i=$((i + BACKEND_CPUS))
  export RUNTIME_CPUSET="$(slice "$i" "${n}")" RUNTIME_CPUS="${n}"
  mkdir -p "${STATE}"
  local v
  for v in WSO2_GW_CONTROLLER_IMAGE WSO2_GW_RUNTIME_IMAGE FORTIO_IMAGE READER_IMAGE BACKEND_IMAGE \
      CONTROLLER_CPUS CONTROLLER_CPUSET LOADGEN_CPUS LOADGEN_CPUSET BACKEND_CPUS BACKEND_CPUSET \
      RUNTIME_CPUS RUNTIME_CPUSET CONTROLLER_PORT GATEWAY_HTTP_PORT; do
    echo "${v}=${!v:-}"
  done > "${STATE}/compose.env"
}

loadgen() { compose exec -T fortio /usr/bin/fortio "$@"; }

http-code() {
  loadgen load -quiet -c 1 -n 1 -qps 0 -json - "$1" 2>/dev/null |
    python3 -I -c 'import json, sys; print(",".join(json.load(sys.stdin).get("RetCodes") or {}) or "none")' 2>/dev/null ||
    echo none
}

# wait_serving: until both test routes answer 200 through the gateway (up to 3 minutes).
wait_serving() {
  local path code
  for path in / /headers; do
    for _ in $(seq 1 90); do
      code="$(http-code "http://gateway-runtime:8080${path}")"
      [[ "${code}" == "200" ]] && break
      sleep 2
    done
    echo "   ${path}: ${code}"
    [[ "${code}" == "200" ]] || { echo "route ${path} is not serving" >&2; return 1; }
  done
}
