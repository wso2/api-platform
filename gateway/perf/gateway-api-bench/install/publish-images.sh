#!/bin/bash
# Builds the WSO2 gateway images (gateway-runtime, gateway-controller, gateway-operator) and
# charts (gateway, gateway-operator) from an api-platform checkout, for linux/amd64 and
# linux/arm64, and pushes them to a public registry a cloud cluster can pull from.
#
# Two steps, so the slow build can run before there is a registry login:
#
#   ./install/publish-images.sh build   build each platform into the local image store,
#                                       tagged local/apip-perf/<component>:<TAG>-<arch>
#   ./install/publish-images.sh push    push each platform, join them under <TAG>, and
#                                       package and push the charts as version 0.0.0-<TAG>
#
#   API_PLATFORM_DIR  checkout to build (default: the checkout this script is in)
#   TAG               image tag, e.g. main-27d1192 (default: the checkout's short commit)
#   PLATFORMS         default "linux/amd64 linux/arm64"
#   COMPONENTS        default "gateway-runtime gateway-controller gateway-operator";
#                     the runtime must be built before the controller, which takes the
#                     policy definitions the runtime build exports
#   CHARTS            default "gateway gateway-operator"; push only
#   REGISTRY          push only: image registry and namespace, e.g. docker.io/<user>
#   IMAGE_PREFIX      repository name prefix (default apip-perf-), so the images are
#                     <REGISTRY>/apip-perf-gateway-runtime and so on
#   CHART_REGISTRY    push only: OCI location for the charts (default: REGISTRY, with
#                     docker.io written as registry-1.docker.io, which is where Helm pushes)
#
# Log in first with `docker login` and `helm registry login registry-1.docker.io`. The
# runtime build rewrites gateway/build-manifest.yaml; this script restores it when the
# file was clean before.
set -euo pipefail

ACTION="${1:-}"
API_PLATFORM_DIR="${API_PLATFORM_DIR:-$(dirname "$0")/../../../..}"
API="$(cd "${API_PLATFORM_DIR}"; pwd)"
TAG="${TAG:-$(git -C "${API}" rev-parse --short HEAD)}"
PLATFORMS="${PLATFORMS:-linux/amd64 linux/arm64}"
COMPONENTS="${COMPONENTS:-gateway-runtime gateway-controller gateway-operator}"
CHARTS="${CHARTS:-gateway gateway-operator}"
IMAGE_PREFIX="${IMAGE_PREFIX-apip-perf-}"
LOCAL=local/apip-perf

build() {
  local manifest_clean=false plat arch comp
  git -C "${API}" diff --quiet -- gateway/build-manifest.yaml && manifest_clean=true
  for plat in ${PLATFORMS}; do
    arch="${plat#*/}"
    for comp in ${COMPONENTS}; do
      echo ">> $(date +%H:%M:%S) ${comp} ${TAG} ${plat}"
      case "${comp}" in
        gateway-runtime)
          DOCKER_DEFAULT_PLATFORM="${plat}" make -C "${API}/gateway/gateway-runtime" build -o test \
            VERSION="${TAG}" DOCKER_REGISTRY="${LOCAL}" ;;
        gateway-controller)
          DOCKER_DEFAULT_PLATFORM="${plat}" make -C "${API}/gateway/gateway-controller" build -o test \
            -o generate-server-code VERSION="${TAG}" DOCKER_REGISTRY="${LOCAL}" ;;
        gateway-operator)
          DOCKER_DEFAULT_PLATFORM="${plat}" make -C "${API}/kubernetes/gateway-operator" docker-build \
            IMG="${LOCAL}/gateway-operator:${TAG}" ;;
        *) echo "unknown component ${comp}" >&2; exit 1 ;;
      esac
      got="$(docker image inspect --format '{{.Architecture}}' "${LOCAL}/${comp}:${TAG}")"
      [[ "${got}" == "${arch}" ]] || { echo "${comp}:${TAG} built for ${got}, wanted ${arch}" >&2; exit 1; }
      docker tag "${LOCAL}/${comp}:${TAG}" "${LOCAL}/${comp}:${TAG}-${arch}"
    done
  done
  [[ "${manifest_clean}" == "true" ]] && git -C "${API}" checkout -- gateway/build-manifest.yaml
  echo ">> built:"
  docker images --format '   {{.Repository}}:{{.Tag}} {{.Size}}' "${LOCAL}/*" | grep -- ":${TAG}-" || true
}

push() {
  : "${REGISTRY:?set REGISTRY, e.g. REGISTRY=docker.io/<user>}"
  local chart_reg comp plat arch refs repo dir name pkgdir
  chart_reg="${CHART_REGISTRY:-oci://${REGISTRY/#docker.io\//registry-1.docker.io/}}"
  # Test builds are not releases: keep them out of WSO2's own registries and namespaces.
  for target in "${REGISTRY}" "${chart_reg}"; do
    case "$(tr '[:upper:]' '[:lower:]' <<< "${target}")" in
      *wso2*|*azurecr.io*)
        echo "refusing to push test builds to ${target}: use a personal public registry, e.g. docker.io/<user>" >&2
        exit 1 ;;
    esac
  done
  for comp in ${COMPONENTS}; do
    repo="${REGISTRY}/${IMAGE_PREFIX}${comp}"
    refs=()
    for plat in ${PLATFORMS}; do
      arch="${plat#*/}"
      docker tag "${LOCAL}/${comp}:${TAG}-${arch}" "${repo}:${TAG}-${arch}"
      docker push "${repo}:${TAG}-${arch}"
      refs+=("${repo}:${TAG}-${arch}")
    done
    docker buildx imagetools create -t "${repo}:${TAG}" "${refs[@]}"
    echo ">> ${repo}:${TAG}"
  done
  pkgdir="$(mktemp -d)"
  for chart in ${CHARTS}; do
    case "${chart}" in
      gateway)          dir="${API}/kubernetes/helm/gateway-helm-chart"; name=ai-gateway ;;
      gateway-operator) dir="${API}/kubernetes/helm/operator-helm-chart"; name=gateway-operator ;;
      *) echo "unknown chart ${chart}" >&2; exit 1 ;;
    esac
    helm package "${dir}" --version "0.0.0-${TAG}" --app-version "${TAG}" -d "${pkgdir}" >/dev/null
    helm push "${pkgdir}/${name}-0.0.0-${TAG}.tgz" "${chart_reg}"
  done
  rm -rf "${pkgdir}"
  cat <<EOF
# Settings for install/wso2.sh with these images and charts:
export WSO2_OPERATOR_CHART=${chart_reg}/gateway-operator
export WSO2_OPERATOR_VERSION=0.0.0-${TAG}
export WSO2_OPERATOR_IMAGE=${REGISTRY}/${IMAGE_PREFIX}gateway-operator:${TAG}
export WSO2_GW_REGISTRY=${REGISTRY}
export WSO2_GW_IMAGE_PREFIX=${IMAGE_PREFIX}
export WSO2_GW_TAG=${TAG}
export WSO2_GW_CHART=${chart_reg}/ai-gateway
export WSO2_GW_CHART_VERSION=0.0.0-${TAG}
EOF
}

case "${ACTION}" in
  build) build ;;
  push) push ;;
  *) echo "usage: $0 build|push" >&2; exit 2 ;;
esac
