#!/bin/bash
# Deploys the backend and, for each gateway, the routes the throughput tests use:
#
#   <gw>          HTTPRoute, path /        no filters: the plain routing path
#   <gw>-headers  HTTPRoute, path /headers RequestHeaderModifier: the same request with one
#                                          header set. The WSO2 gateway maps it to its
#                                          set-headers policy, which runs in the policy
#                                          engine.
#
# The backend is the one gateway-api-bench uses: howardjohn/hyper-server, one replica.
#
#   BACKEND_CPUS    whole CPUs for the backend, requests equal to limits, so with the static
#                   CPU manager it has cores of its own (default: unsized, a 100m request)
#   BACKEND_MEMORY  memory for a sized backend (default 1Gi)
#   LOADGEN         as in lib.sh; the routes are checked from where the tests will run
ROOT=$(cd "$(dirname "$0")/.."; pwd)
source "${ROOT}/lib.sh"
set -euo pipefail

if [[ -n "${BACKEND_CPUS:-}" ]]; then
  backend_resources="requests: {cpu: \"${BACKEND_CPUS}\", memory: ${BACKEND_MEMORY:-1Gi}}
          limits: {cpu: \"${BACKEND_CPUS}\", memory: ${BACKEND_MEMORY:-1Gi}}"
else
  backend_resources="requests: {cpu: 100m, memory: 64Mi}"
fi

cat <<EOF | kubectl apply -f - --server-side=true --force-conflicts
apiVersion: apps/v1
kind: Deployment
metadata:
  name: backend
  namespace: default
spec:
  selector:
    matchLabels:
      app: backend
  template:
    metadata:
      labels:
        app: backend
    spec:
      containers:
      - name: backend
        image: howardjohn/hyper-server
        resources:
          ${backend_resources}
---
apiVersion: v1
kind: Service
metadata:
  name: backend
  namespace: default
spec:
  selector:
    app: backend
  ports:
  - name: http
    port: 80
    targetPort: 8080
EOF
kubectl rollout status deployment backend -n default --timeout=90s

for gw in "${gateways[@]}"; do
  name="$(<<<"$gw" cut -d/ -f 2)"
  namespace="$(<<<"$gw" cut -d/ -f 1)"
  cat <<EOF | kubectl apply -f - --server-side=true
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: $name
  namespace: default
spec:
  parentRefs:
  - name: $name
    namespace: $namespace
  rules:
  - backendRefs:
    - name: backend
      port: 80
---
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: $name-headers
  namespace: default
spec:
  parentRefs:
  - name: $name
    namespace: $namespace
  rules:
  - matches:
    - path:
        type: PathPrefix
        value: /headers
    filters:
    - type: RequestHeaderModifier
      requestHeaderModifier:
        set:
        - name: x-bench
          value: "1"
    backendRefs:
    - name: backend
      port: 80
EOF
done

# Wait until each gateway serves both routes.
for gw in "${gateways[@]}"; do
  addr="$(gw-target "$gw")"
  for path in / /headers; do
    for i in $(seq 1 60); do
      code="$(http-code "http://${addr}${path}")"
      [[ "$code" == "200" ]] && break
      sleep 2
    done
    echo ">> ${gw} ${path} -> ${code} (${addr})"
  done
done
