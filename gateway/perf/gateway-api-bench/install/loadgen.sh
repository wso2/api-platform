#!/bin/bash
# Deploys what LOADGEN=pod and CPU_READER=daemonset use, for clusters where the load
# generator cannot run on the docker host (any cloud cluster, or a kind cluster used the same
# way), into namespace LOADGEN_NS (default gwbench):
#
#   fortio         a Deployment running `fortio server`; tests run `fortio load` in it with
#                  kubectl exec and call each Gateway's Service by its cluster DNS name.
#                  LOADGEN_CPUS whole CPUs, requests equal to limits, so with the static CPU
#                  manager it has cores of its own and never competes with the gateway.
#   cgroup-reader  a DaemonSet with each node's /sys/fs/cgroup mounted read-only, from which
#                  tests/throughput.sh reads every gateway pod's CPU usage before and after
#                  a run. It tolerates every taint, so it lands on every node.
#
#   LOADGEN_CPUS    CPUs for fortio (default 8). Give it at least as many as the gateway.
#   LOADGEN_MEMORY  memory for fortio (default 4Gi)
#   FORTIO_IMAGE    default fortio/fortio:1.77.0
#   READER_IMAGE    default busybox:1.37
set -euo pipefail

NS="${LOADGEN_NS:-gwbench}"
CPUS="${LOADGEN_CPUS:-8}"
MEM="${LOADGEN_MEMORY:-4Gi}"
FORTIO_IMAGE="${FORTIO_IMAGE:-fortio/fortio:1.77.0}"
READER_IMAGE="${READER_IMAGE:-busybox:1.37}"

kubectl create namespace "${NS}" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -f - <<EOF
apiVersion: apps/v1
kind: Deployment
metadata:
  name: fortio
  namespace: ${NS}
spec:
  replicas: 1
  selector:
    matchLabels: {app: fortio}
  template:
    metadata:
      labels: {app: fortio}
    spec:
      containers:
      - name: fortio
        image: ${FORTIO_IMAGE}
        command: ["/usr/bin/fortio"]
        args: ["server", "-http-port", "8080"]
        resources:
          requests: {cpu: "${CPUS}", memory: ${MEM}}
          limits: {cpu: "${CPUS}", memory: ${MEM}}
---
apiVersion: apps/v1
kind: DaemonSet
metadata:
  name: cgroup-reader
  namespace: ${NS}
spec:
  selector:
    matchLabels: {app: cgroup-reader}
  template:
    metadata:
      labels: {app: cgroup-reader}
    spec:
      tolerations:
      - operator: Exists
      containers:
      - name: reader
        image: ${READER_IMAGE}
        command: ["sleep", "infinity"]
        resources:
          requests: {cpu: 10m, memory: 16Mi}
          limits: {memory: 64Mi}
        volumeMounts:
        - {name: cgroup, mountPath: /host/cgroup, readOnly: true}
      volumes:
      - name: cgroup
        hostPath: {path: /sys/fs/cgroup, type: Directory}
EOF
kubectl rollout status deployment/fortio -n "${NS}" --timeout=180s
kubectl rollout status daemonset/cgroup-reader -n "${NS}" --timeout=180s
