#!/bin/bash
# Installs what the tests need on the current cluster: the Gateway API CRDs, metrics-server,
# the WSO2 API Platform Gateway and its Gateway (from gateways.yaml).
#
#   GATEWAYS  comma-separated ns/name list (default wso2/wso2).
#   GATEWAY_SERVICE_TYPE  Service type of the gateway's proxy (default LoadBalancer); use
#             ClusterIP where nothing gives LoadBalancer addresses (a cloud node with
#             LOADGEN=pod). See install/pin.sh.
#   WSO2 settings come from the environment, see install/wso2.sh.
set -euo pipefail

WD=$(dirname "$0")
WD=$(cd "$WD"; pwd)
GATEWAYS="${GATEWAYS:-wso2/wso2}"
GATEWAY_API_VERSION="${GATEWAY_API_VERSION:-v1.6.3}"
METRICS_SERVER_VERSION="${METRICS_SERVER_VERSION:-v0.7.1}"

kubectl apply --server-side -f "https://github.com/kubernetes-sigs/gateway-api/releases/download/${GATEWAY_API_VERSION}/experimental-install.yaml"

# metrics-server, for `kubectl top`, unless the cluster has one (k3s, EKS and AKS add-ons).
# kind's kubelet serves a self-signed certificate.
if kubectl get apiservice v1beta1.metrics.k8s.io >/dev/null 2>&1; then
  echo ">> metrics API already served, not installing metrics-server"
else
  kubectl apply -f "https://github.com/kubernetes-sigs/metrics-server/releases/download/${METRICS_SERVER_VERSION}/components.yaml"
  if ! kubectl get deployment metrics-server -n kube-system -o jsonpath='{.spec.template.spec.containers[0].args}' | grep -q kubelet-insecure-tls; then
    kubectl patch deployment metrics-server -n kube-system --type=json \
      -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
  fi
fi

# Print one document from gateways.yaml, by Gateway name.
gateway_doc() {
  awk -v want="$1" 'BEGIN{RS="---\n"} $0 ~ "kind: Gateway\n" && $0 ~ "\n  name: " want "\n" {printf "---\n%s", $0}' "${WD}/gateways.yaml"
}

IFS=',' read -r -a selected <<< "${GATEWAYS}"
for gw in "${selected[@]}"; do
  name="${gw#*/}"
  ns="${gw%%/*}"
  case "${name}" in
    wso2)
      size="$(mktemp)"
      "${WD}/pin.sh" wso2 0 "${size}"
      WSO2_GW_VALUES="${size} ${WSO2_GW_VALUES:-}" "${WD}/wso2.sh"
      rm -f "${size}"
      ;;
    *)
      echo "install.sh does not install ${name}" >&2
      exit 1
      ;;
  esac
  kubectl create namespace "${ns}" --dry-run=client -o yaml | kubectl apply -f -
  gateway_doc "${name}" | kubectl apply -f -
done

for gw in "${selected[@]}"; do
  kubectl wait --for=condition=Programmed "gateways.gateway.networking.k8s.io/${gw#*/}" -n "${gw%%/*}" --timeout=300s
done
