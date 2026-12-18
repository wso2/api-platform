#!/bin/bash
# Runs tests/throughput.sh for the WSO2 API Platform Gateway, once per CPU size. Before each
# size, the gateway is reinstalled with that size and its settings (install/wso2.sh), and its
# pods are restarted so a config-only change takes effect too.
#
#   RUN_DATE     results/<RUN_DATE>/... (default: today)
#   CPUS         space-separated CPU counts, e.g. "4 8 16": one pass per count, with the
#                gateway runtime pinned to that many whole CPUs (install/pin.sh). Results go
#                to results/<RUN_DATE>/cpu<N>/wso2. Default: no pinning, results in
#                results/<RUN_DATE>/wso2.
#   WSO2_ACCESS_LOGS  off (default) or on. off turns Envoy's access log off, so the run
#                measures request handling alone; on measures the gateway with its default
#                JSON access log. env.txt records which.
#   Every throughput.sh setting (PATHS, CONNECTIONS, DURATION, WARMUP, RUNS, LOADGEN,
#   CPU_READER) passes through, and so do GATEWAY_MEMORY and GATEWAY_SERVICE_TYPE (pin.sh).
#
# The WSO2 build:
#   WSO2_GW_TAG  image tag of gateway-controller and gateway-runtime (required)
#   WSO2_GW_REGISTRY, WSO2_GW_IMAGE_PREFIX, WSO2_GW_CHART, WSO2_GW_CHART_PLAIN_HTTP,
#   WSO2_OPERATOR_CHART, WSO2_OPERATOR_VERSION, WSO2_OPERATOR_IMAGE
#                as in install/wso2.sh. The defaults are what install/wso2-local-build.sh
#                loads into kind; install/publish-images.sh prints the settings for images
#                it published. The gateway chart version is 0.0.0-<tag>.
#   API_PLATFORM_DIR  checkout whose operator chart to install when WSO2_OPERATOR_CHART is
#                unset (default: this checkout)
ROOT=$(cd "$(dirname "$0")/.."; pwd)
source "${ROOT}/lib.sh"
set -euo pipefail

API_PLATFORM_DIR="${API_PLATFORM_DIR:-$(cd "${ROOT}/../../.."; pwd)}"
RUN_DATE="${RUN_DATE:-$(date +%Y-%m-%d)}"
CPUS="${CPUS:-}"
WSO2_ACCESS_LOGS="${WSO2_ACCESS_LOGS:-off}"
case "${WSO2_ACCESS_LOGS}" in
  off) ACCESS_LOG_VALUES="${ROOT}/install/values/wso2-no-access-logs.yaml" ;;
  on)  ACCESS_LOG_VALUES="" ;;
  *)   echo "WSO2_ACCESS_LOGS must be on or off, not ${WSO2_ACCESS_LOGS}" >&2; exit 1 ;;
esac
export PATHS="${PATHS:-/ /headers}"
export WSO2_OPERATOR_CHART="${WSO2_OPERATOR_CHART:-${API_PLATFORM_DIR}/kubernetes/helm/operator-helm-chart}"
[[ -n "${WSO2_GW_TAG:-}" ]] || { echo "set WSO2_GW_TAG to the WSO2 image tag" >&2; exit 1; }
export WSO2_OPERATOR_IMAGE="${WSO2_OPERATOR_IMAGE:-local/gwbench/gateway-operator:${WSO2_GW_TAG:-}}"
export WSO2_GW_REGISTRY="${WSO2_GW_REGISTRY:-local/gwbench}"
# Plain HTTP only for the local kind registry; any other registry is HTTPS.
if [[ -z "${WSO2_GW_CHART:-}" ]]; then
  export WSO2_GW_CHART=oci://kind-registry:5000/charts/ai-gateway
  export WSO2_GW_CHART_PLAIN_HTTP="${WSO2_GW_CHART_PLAIN_HTTP:-true}"
fi
SIZE_VALUES="$(mktemp)"
trap 'rm -f "${SIZE_VALUES}"' EXIT

# A run cut short, or a gateway pod that never scheduled, can leave the gateway's Helm
# release mid-upgrade, and the operator then refuses every later upgrade ("another
# operation is in progress"). Roll such a release back to its last good revision.
unstick_releases() {
  local rel rev
  for rel in $(helm list -n wso2 --pending -q 2>/dev/null); do
    rev="$(helm history "${rel}" -n wso2 -o json | python3 -I -c '
import json, sys
good = [r["revision"] for r in json.load(sys.stdin) if r["status"] in ("deployed", "superseded")]
print(good[-1] if good else "")')"
    [[ -n "${rev}" ]] || continue
    echo ">> release ${rel} was left mid-upgrade; rolling back to revision ${rev}"
    helm rollback "${rel}" "${rev}" -n wso2 >/dev/null
  done
}

install_size() { # tag cpus [values-file]
  unstick_releases
  "${ROOT}/install/pin.sh" wso2 "$2" "${SIZE_VALUES}"
  env WSO2_GW_TAG="$1" WSO2_GW_CHART_VERSION="0.0.0-$1" \
      WSO2_GW_VALUES="${SIZE_VALUES}${ACCESS_LOG_VALUES:+ ${ACCESS_LOG_VALUES}}${3:+ $3}" \
      "${ROOT}/install/wso2.sh" >/dev/null
  # Wait for the operator to roll both deployments onto the tag, then restart them so a
  # config-only change is picked up even when the image did not change.
  for _ in $(seq 1 60); do
    imgs="$(kubectl get deploy -n wso2 -o jsonpath='{range .items[*]}{.spec.template.spec.containers[0].image}{" "}{end}')"
    [[ "$imgs" == *"gateway-controller:$1 "* && "$imgs" == *"gateway-runtime:$1 "* ]] && break
    sleep 5
  done
  kubectl rollout restart deploy -n wso2 >/dev/null
  kubectl rollout status deploy -n wso2 --timeout=300s >/dev/null
  # A terminating pod still reports phase Running, and an old controller left serving xDS
  # hands the new runtime its old routes. Wait until one pod per deployment is left and
  # every pod runs the tag.
  local deploys pods
  deploys="$(kubectl get deploy -n wso2 -o name | wc -l)"
  for _ in $(seq 1 90); do
    pods="$(kubectl get pods -n wso2 -o jsonpath='{range .items[*]}{.spec.containers[0].image}{"\n"}{end}')"
    [[ "$(grep -c . <<< "${pods}")" -eq "${deploys}" ]] && ! grep -qv ":$1\$" <<< "${pods}" && break
    sleep 2
  done
}

wait_serving() { # gw
  local addr path code
  addr="$(gw-target "$1")"
  for path in ${PATHS}; do
    for _ in $(seq 1 90); do
      code="$(http-code "http://${addr}${path}")"
      [[ "$code" == "200" ]] && break
      sleep 2
    done
    [[ "$code" == "200" ]] || { echo "$1 ${path} not serving (last code ${code})" >&2; exit 1; }
  done
}

run_pass() { # cpus results-root
  local cpus="$1" out="$2" gw=wso2/wso2
  echo "=== $(date +%H:%M:%S) WSO2 API Platform Gateway${CPUS:+, ${cpus} CPUs}, access logs ${WSO2_ACCESS_LOGS}"
  install_size "${WSO2_GW_TAG}" "${cpus}"
  wait_serving "$gw"
  GATEWAYS="$gw" LABEL=wso2 RESULTS_DIR="${out}/wso2" "${ROOT}/tests/throughput.sh"
  echo "access logs: ${WSO2_ACCESS_LOGS}" >> "${out}/wso2/env.txt"
  python3 -I "${ROOT}/tests/summarize.py" "${out}"
}

if [[ -z "${CPUS}" ]]; then
  run_pass 0 "${ROOT}/results/${RUN_DATE}"
else
  for n in ${CPUS}; do
    run_pass "$n" "${ROOT}/results/${RUN_DATE}/cpu${n}"
  done
fi
