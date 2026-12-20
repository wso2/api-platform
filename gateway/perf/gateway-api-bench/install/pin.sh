#!/bin/bash
# Writes a gateway chart values file that sizes the WSO2 gateway-runtime pod with whole CPUs,
# requests equal to limits, so the pod is Guaranteed. On a node whose kubelet runs the static
# CPU manager (install/kind-cluster.sh with CPU_MANAGER=static, install/k3s-node.sh), such a
# pod gets cores no other pod uses, so the load generator and backend on the same node cannot
# take CPU from it. Also sets the Service type of the runtime. Pass the file to
# install/wso2.sh in WSO2_GW_VALUES. The runtime sizes Envoy's workers from its CPU limit.
#
#   ./install/pin.sh wso2 <cpus> <file>   0 CPUs writes a file with the Service type only
#
#   GATEWAY_MEMORY        memory request and limit of a sized runtime (default 4Gi)
#   GATEWAY_SERVICE_TYPE  Service type of the runtime (default LoadBalancer). ClusterIP when
#                         only in-cluster clients call it (LOADGEN=pod).
set -euo pipefail

GW="${1:?usage: pin.sh wso2 <cpus> <values-file>}"
CPUS="${2:?usage: pin.sh wso2 <cpus> <values-file>}"
OUT="${3:?usage: pin.sh wso2 <cpus> <values-file>}"
MEM="${GATEWAY_MEMORY:-4Gi}"
SVC="${GATEWAY_SERVICE_TYPE:-LoadBalancer}"
[[ "${GW}" == "wso2" ]] || { echo "pin.sh sizes the wso2 gateway, not ${GW}" >&2; exit 1; }

{
  echo "gateway:"
  echo "  gatewayRuntime:"
  echo "    service:"
  echo "      type: ${SVC}"
  # An empty "deployment:" would be null to Helm and drop the chart's defaults.
  # Recreate: a rolling update would start the new pod while the old one still holds its
  # dedicated cores, and on a node sized for one pinned gateway it never schedules.
  if [[ "${CPUS}" != "0" ]]; then
    echo "    deployment:"
    echo "      strategy: {type: Recreate}"
    echo "      resources:"
    echo "        requests: {cpu: \"${CPUS}\", memory: ${MEM}}"
    echo "        limits: {cpu: \"${CPUS}\", memory: ${MEM}}"
  fi
} > "${OUT}"
