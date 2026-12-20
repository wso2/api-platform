#!/bin/bash
# Creates the single-node kind cluster the tests run on, with MetalLB so every Gateway's
# LoadBalancer Service gets an address on the kind docker network. A load generator run
# with --network=host on the docker host reaches those addresses directly, with no
# NodePort or port-forward in the path.
#
#   CLUSTER_NAME   kind cluster name (default gwbench)
#   NODE_IMAGE     kindest/node image (default: kind's own default for its version)
#   CPU_MANAGER    static to run the kubelet's static CPU manager, so pods sized with whole
#                  CPUs (install/pin.sh, install/loadgen.sh, BACKEND_CPUS) get cores of
#                  their own, as on a cloud node (default: none, the kubelet default)
#   RESERVED_CPUS  CPUs the static CPU manager keeps for system pods (default 0-1)
#   ./install/kind-cluster.sh            create (or reuse) the cluster
#   ./install/kind-cluster.sh --delete   delete it
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-gwbench}"
METALLB_VERSION="${METALLB_VERSION:-v0.14.8}"

if [[ "${1:-}" == "--delete" ]]; then
  kind delete cluster --name "${CLUSTER_NAME}"
  exit 0
fi

if kind get clusters 2>/dev/null | grep -qx "${CLUSTER_NAME}"; then
  echo ">> kind cluster ${CLUSTER_NAME} exists, reusing it"
else
  kind create cluster --name "${CLUSTER_NAME}" ${NODE_IMAGE:+--image "${NODE_IMAGE}"} --config - <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
- role: control-plane
$(if [[ "${CPU_MANAGER:-none}" == "static" ]]; then cat <<PATCH
  kubeadmConfigPatches:
  - |
    kind: KubeletConfiguration
    cpuManagerPolicy: static
    reservedSystemCPUs: "${RESERVED_CPUS:-0-1}"
PATCH
fi)
EOF
fi
kubectl config use-context "kind-${CLUSTER_NAME}"

kubectl apply -f "https://raw.githubusercontent.com/metallb/metallb/${METALLB_VERSION}/config/manifests/metallb-native.yaml"
kubectl wait --namespace metallb-system --for=condition=available deployment/controller --timeout=180s
kubectl rollout status --namespace metallb-system daemonset/speaker --timeout=180s
for _ in $(seq 1 30); do
  [[ -n "$(kubectl get endpoints metallb-webhook-service -n metallb-system -o jsonpath='{.subsets[*].addresses[*].ip}' 2>/dev/null)" ]] && break
  sleep 2
done

SUBNET="$(docker network inspect kind | jq -r '.[].IPAM.Config[].Subnet | select(contains(":") | not)' | head -n1 | cut -d. -f1,2)"
[[ -n "${SUBNET}" ]] || { echo "could not read the kind docker network subnet" >&2; exit 1; }
for _ in $(seq 1 10); do
  kubectl apply -f - <<EOF && break || sleep 3
apiVersion: metallb.io/v1beta1
kind: IPAddressPool
metadata:
  name: kind-pool
  namespace: metallb-system
spec:
  addresses:
  - ${SUBNET}.255.200-${SUBNET}.255.250
---
apiVersion: metallb.io/v1beta1
kind: L2Advertisement
metadata:
  name: kind-l2
  namespace: metallb-system
EOF
done
echo ">> cluster ${CLUSTER_NAME} ready, LoadBalancer pool ${SUBNET}.255.200-250"
