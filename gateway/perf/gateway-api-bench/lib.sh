# Shared settings for the scripts in tests/. Source it; it defines:
#
#   gateways     array of ns/name Gateways to test, from GATEWAYS (comma-separated),
#                default wso2/wso2
#   gw-address   prints a Gateway's first status address: gw-address <ns/name>
#   gw-target    prints the host the load generator calls for a Gateway: gw-target <ns/name>
#   loadgen      runs fortio with the given arguments: loadgen load -c 64 ... <url>
#   http-code    prints the status code (or "none") of one GET: http-code <url>
#
# Where the load generator runs is LOADGEN:
#   docker  (default) a fortio container on the docker host's network, calling the Gateway's
#           LoadBalancer address. Fits kind, where MetalLB gives each Gateway an address on
#           the kind docker network (install/kind-cluster.sh).
#   pod     the fortio pod install/loadgen.sh deploys in LOADGEN_NS (default gwbench),
#           calling the Gateway's Service by its cluster DNS name. Fits any cluster, and is
#           what a cloud node uses.

if [[ -n "${GATEWAYS:-}" ]]; then
  IFS=',' read -r -a gateways <<< "${GATEWAYS}"
else
  gateways=(wso2/wso2)
fi

LOADGEN="${LOADGEN:-docker}"
LOADGEN_NS="${LOADGEN_NS:-gwbench}"
FORTIO_IMAGE="${FORTIO_IMAGE:-fortio/fortio:1.77.0}"

gw-address() {
  kubectl get gateways.gateway.networking.k8s.io --namespace "${1%%/*}" "${1#*/}" \
    -o jsonpath='{.status.addresses[0].value}'
}

gw-target() {
  if [[ "${LOADGEN}" == "pod" ]]; then
    # The proxy Service is the one in the Gateway's namespace that serves port 80.
    local ns="${1%%/*}" svc
    svc="$(kubectl get services -n "${ns}" \
      -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.spec.ports[*].port}{"\n"}{end}' |
      awk '{ for (i = 2; i <= NF; i++) if ($i == 80) { print $1; exit } }')"
    [[ -n "${svc}" ]] && echo "${svc}.${ns}.svc.cluster.local"
  else
    gw-address "$1"
  fi
}

loadgen() {
  if [[ "${LOADGEN}" == "pod" ]]; then
    kubectl exec -n "${LOADGEN_NS}" deploy/fortio -c fortio -- /usr/bin/fortio "$@"
  else
    docker run --rm --network=host "${FORTIO_IMAGE}" "$@"
  fi
}

http-code() {
  loadgen load -quiet -c 1 -n 1 -qps 0 -json - "$1" 2>/dev/null |
    python3 -I -c 'import json, sys; print(",".join(json.load(sys.stdin).get("RetCodes") or {}) or "none")' 2>/dev/null ||
    echo none
}
