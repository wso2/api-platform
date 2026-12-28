#!/bin/bash
# Turns one cloud VM into the single-node cluster the tests run on: k3s with the kubelet's
# static CPU manager, so the gateway, the load generator and the backend each get cores of
# their own (install/pin.sh, install/loadgen.sh, BACKEND_CPUS). Run it on the VM as root,
# then copy /etc/rancher/k3s/k3s.yaml to ~/.kube/config and set KUBECONFIG to it: k3s's
# kubectl otherwise reads /etc/rancher/k3s/k3s.yaml, which only root can read.
#
# k3s's Traefik and ServiceLB are left out: Traefik is another ingress proxy on the node, and
# the tests need no LoadBalancer address. They reach the gateway by its ClusterIP Service
# (LOADGEN=pod, GATEWAY_SERVICE_TYPE=ClusterIP).
# The Gateway API CRDs that k3s bundles are left out too: install/install.sh installs the
# version the tests were run with (GATEWAY_API_VERSION), and two installers of the same CRDs
# conflict. k3s's own metrics-server stays; install/install.sh does not replace it.
#
#   K3S_VERSION    k3s release to install (default: the installer's stable channel)
#   RESERVED_CPUS  CPUs kept for the OS, k3s and system pods; no pinned pod gets them
#                  (default 0-3, four vCPUs)
set -euo pipefail

[[ "$(id -u)" == "0" ]] || { echo "run as root" >&2; exit 1; }
RESERVED_CPUS="${RESERVED_CPUS:-0-3}"

# The static CPU manager needs cgroup v2 or v1 with the cpuset controller; current Ubuntu,
# Amazon Linux 2023 and Azure Linux images use cgroup v2.
[[ -f /sys/fs/cgroup/cgroup.controllers ]] && grep -qw cpuset /sys/fs/cgroup/cgroup.controllers ||
  echo "warning: cgroup v2 cpuset controller not found; the CPU manager may not pin" >&2

curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION="${K3S_VERSION:-}" sh -s - server \
  --disable=traefik --disable=servicelb --disable=gateway-api-crd \
  --write-kubeconfig-mode=0600 \
  --kubelet-arg=cpu-manager-policy=static \
  --kubelet-arg="reserved-cpus=${RESERVED_CPUS}"

for _ in $(seq 1 60); do
  k3s kubectl get nodes 2>/dev/null | grep -q ' Ready' && break
  sleep 2
done
k3s kubectl get nodes -o wide
echo ">> CPU manager state:"
cat /var/lib/kubelet/cpu_manager_state 2>/dev/null ||
  cat /var/lib/rancher/k3s/agent/kubelet/cpu_manager_state 2>/dev/null ||
  echo "(state file not found; check the kubelet flags)"
