#!/bin/bash
# Installs the WSO2 API Platform gateway as a Gateway API implementation: cert-manager,
# the gateway operator, and the wso2-api-platform GatewayClass. The operator then
# provisions a gateway-controller and gateway-runtime for each Gateway of that class.
#
# Defaults install released images and the published gateway chart. Every setting can be
# overridden, which is how install/wso2-local-build.sh points it at locally built images
# and a chart served from a local registry.
#
#   WSO2_OPERATOR_CHART   operator chart: a path or OCI ref (default: the published chart)
#   WSO2_OPERATOR_VERSION operator chart version, when the chart is an OCI ref
#   WSO2_OPERATOR_IMAGE   operator image (repository:tag), optional
#   WSO2_GW_REGISTRY      registry for gateway-controller and gateway-runtime images, optional
#   WSO2_GW_IMAGE_PREFIX  prefix of those two repository names, e.g. apip-perf- for images
#                         published with install/publish-images.sh (default: none)
#   WSO2_GW_TAG           tag for those images, optional
#   WSO2_GW_CHART         gateway chart the operator deploys (OCI ref), optional
#   WSO2_GW_CHART_VERSION its version, optional
#   WSO2_GW_CHART_PLAIN_HTTP  true when that registry is plain HTTP (local registry)
#   WSO2_GW_VALUES        extra values files for the gateway chart, space-separated, each
#                         merged under gateway.values in order: e.g. one that sizes the
#                         runtime and one that turns access logs off
set -euo pipefail

WD=$(dirname "$0")
WD=$(cd "$WD"; pwd)

OPERATOR_NS="${OPERATOR_NS:-wso2-system}"
GATEWAY_NS="${GATEWAY_NS:-wso2}"
ENC_KEY_SECRET="${ENC_KEY_SECRET:-gateway-encryption-keys}"
WSO2_OPERATOR_CHART="${WSO2_OPERATOR_CHART:-oci://ghcr.io/wso2/api-platform/helm-charts/gateway-operator}"

helm upgrade --install cert-manager cert-manager --repo https://charts.jetstack.io \
  --namespace cert-manager --create-namespace --set crds.enabled=true --wait
kubectl wait --namespace cert-manager --for=condition=available deployment --all --timeout=180s

# The gateway-controller refuses to start without its at-rest encryption key. It is read
# from a Secret in the Gateway's namespace.
kubectl create namespace "${GATEWAY_NS}" --dry-run=client -o yaml | kubectl apply -f -
if ! kubectl get secret "${ENC_KEY_SECRET}" -n "${GATEWAY_NS}" >/dev/null 2>&1; then
  keyfile="$(mktemp)"
  openssl rand 32 > "${keyfile}"
  kubectl create secret generic "${ENC_KEY_SECRET}" -n "${GATEWAY_NS}" \
    --from-file=default-aesgcm256-v1.bin="${keyfile}"
  rm -f "${keyfile}"
fi

args=(
  --namespace "${OPERATOR_NS}" --create-namespace
  # install.sh installs the experimental Gateway API CRDs that every implementation
  # shares; the operator must not replace them with its bundled standard-channel copy.
  --set gatewayApi.installStandardCRDs=false
  --set gateway.values.gateway.config.controller.storage.type=sqlite
  --set gateway.values.gateway.controller.persistence.enabled=false
  --set gateway.values.gateway.controller.encryptionKeys.enabled=true
  --set gateway.values.gateway.controller.encryptionKeys.secretName="${ENC_KEY_SECRET}"
  --set gateway.values.gateway.gatewayRuntime.deployment.securityContext.runAsUser=0
)
[[ -n "${WSO2_OPERATOR_VERSION:-}" ]] && args+=(--version "${WSO2_OPERATOR_VERSION}")
if [[ -n "${WSO2_OPERATOR_IMAGE:-}" ]]; then
  args+=(--set image.repository="${WSO2_OPERATOR_IMAGE%:*}" --set image.tag="${WSO2_OPERATOR_IMAGE##*:}" --set image.pullPolicy=IfNotPresent)
fi
if [[ -n "${WSO2_GW_REGISTRY:-}" ]]; then
  args+=(
    --set gateway.values.gateway.controller.image.repository="${WSO2_GW_REGISTRY}/${WSO2_GW_IMAGE_PREFIX:-}gateway-controller"
    --set gateway.values.gateway.controller.image.tag="${WSO2_GW_TAG}"
    --set gateway.values.gateway.controller.image.pullPolicy=IfNotPresent
    --set gateway.values.gateway.gatewayRuntime.image.repository="${WSO2_GW_REGISTRY}/${WSO2_GW_IMAGE_PREFIX:-}gateway-runtime"
    --set gateway.values.gateway.gatewayRuntime.image.tag="${WSO2_GW_TAG}"
    --set gateway.values.gateway.gatewayRuntime.image.pullPolicy=IfNotPresent
  )
fi
if [[ -n "${WSO2_GW_CHART:-}" ]]; then
  args+=(--set gateway.helm.chartName="${WSO2_GW_CHART}" --set gateway.helm.chartVersion="${WSO2_GW_CHART_VERSION}")
  # Always set, so a value from an earlier install against a local registry cannot linger.
  args+=(--set gateway.helm.plainHTTP="${WSO2_GW_CHART_PLAIN_HTTP:-false}")
fi
for values in ${WSO2_GW_VALUES:-}; do
  # Nest each file under gateway.values so it reaches the gateway chart, not the operator's.
  nested="$(mktemp)"
  { echo "gateway:"; echo "  values:"; sed 's/^/    /' "${values}"; } > "${nested}"
  args+=(-f "${nested}")
done

helm upgrade --install gateway-operator "${WSO2_OPERATOR_CHART}" "${args[@]}" --wait
kubectl rollout status --namespace "${OPERATOR_NS}" deployment --timeout=240s

kubectl apply -f - <<EOF
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: wso2-api-platform
spec:
  controllerName: gateway.api-platform.wso2.com/gateway-operator
EOF
kubectl wait --for=condition=Accepted gatewayclass/wso2-api-platform --timeout=120s
