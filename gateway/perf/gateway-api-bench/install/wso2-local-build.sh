#!/bin/bash
# Builds the WSO2 gateway (gateway-controller, gateway-runtime, operator) and its gateway
# chart from an api-platform checkout, and makes them available to the kind cluster:
# images are loaded with `kind load`, and the chart is pushed to a local OCI registry the
# operator pulls from. Prints the environment for install/wso2.sh at the end.
#
#   API_PLATFORM_DIR  checkout to build (default: the api-platform checkout this script is in)
#   TAG               image tag (default: the checkout's short commit id)
#   CLUSTER_NAME      kind cluster (default gwbench)
#   BUILD_OPERATOR    false to skip the operator image (default true)
#   SKIP_BUILD        true to reuse images already built with this TAG
#
# The runtime build rewrites gateway/build-manifest.yaml in the checkout; do not commit it.
set -euo pipefail

API_PLATFORM_DIR="${API_PLATFORM_DIR:-$(dirname "$0")/../../../..}"
API="$(cd "${API_PLATFORM_DIR}"; pwd)"
CLUSTER_NAME="${CLUSTER_NAME:-gwbench}"
TAG="${TAG:-$(git -C "${API}" rev-parse --short HEAD)}"
REG="${REG:-local/gwbench}"
REGISTRY_NAME="${REGISTRY_NAME:-kind-registry}"
REGISTRY_PORT="${REGISTRY_PORT:-5001}"

if [[ "${SKIP_BUILD:-false}" != "true" ]]; then
  # Tests are run separately; the runtime must build first, since the controller image
  # takes the policy definitions and build manifest the runtime build extracts.
  make -C "${API}/gateway/gateway-runtime" build -o test VERSION="${TAG}" DOCKER_REGISTRY="${REG}"
  make -C "${API}/gateway/gateway-controller" build -o test -o generate-server-code VERSION="${TAG}" DOCKER_REGISTRY="${REG}"
  if [[ "${BUILD_OPERATOR:-true}" == "true" ]]; then
    make -C "${API}/kubernetes/gateway-operator" docker-build IMG="${REG}/gateway-operator:${TAG}"
  fi
fi

images=("${REG}/ai-gateway-controller:${TAG}" "${REG}/ai-gateway-runtime:${TAG}")
[[ "${BUILD_OPERATOR:-true}" == "true" ]] && images+=("${REG}/gateway-operator:${TAG}")
kind load docker-image --name "${CLUSTER_NAME}" "${images[@]}"

# A local OCI registry on the kind network: the operator pod pulls the chart from
# ${REGISTRY_NAME}:5000, and helm on the host pushes to localhost:${REGISTRY_PORT}.
if [[ "$(docker inspect -f '{{.State.Running}}' "${REGISTRY_NAME}" 2>/dev/null || true)" != "true" ]]; then
  docker run -d --restart=always --name "${REGISTRY_NAME}" -p "127.0.0.1:${REGISTRY_PORT}:5000" registry:2
fi
docker network connect kind "${REGISTRY_NAME}" 2>/dev/null || true

CHART_VERSION="0.0.0-${TAG}"
pkgdir="$(mktemp -d)"
helm package "${API}/kubernetes/helm/gateway-helm-chart" --version "${CHART_VERSION}" -d "${pkgdir}" >/dev/null
for _ in $(seq 1 10); do
  helm push "${pkgdir}/ai-gateway-${CHART_VERSION}.tgz" "oci://localhost:${REGISTRY_PORT}/charts" --plain-http && break
  sleep 2
done
rm -rf "${pkgdir}"

cat <<EOF
# Environment for install/wso2.sh:
export WSO2_OPERATOR_CHART=${API}/kubernetes/helm/operator-helm-chart
export WSO2_OPERATOR_IMAGE=${REG}/gateway-operator:${TAG}
export WSO2_GW_REGISTRY=${REG}
export WSO2_GW_TAG=${TAG}
export WSO2_GW_CHART=oci://${REGISTRY_NAME}:5000/charts/ai-gateway
export WSO2_GW_CHART_VERSION=${CHART_VERSION}
export WSO2_GW_CHART_PLAIN_HTTP=true
EOF
