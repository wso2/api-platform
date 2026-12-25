#!/bin/bash

# --------------------------------------------------------------------
# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.
# --------------------------------------------------------------------

# Gateway Runtime Health Check Script
# Checks both Router (Envoy) and Policy Engine return HTTP 200.
# Used by Docker Compose healthcheck and Kubernetes liveness/readiness probes.
#
# With GATEWAY_HEALTH_ROUTE set to "ready" or "healthy", the script instead calls the
# gateway's own health route (/_gateway-health/ready or /_gateway-health/healthy) on
# the router, which the policy engine answers with its readiness or liveness result.
#
# Exit 0 = healthy, Exit 1 = unhealthy

ROUTER_ADMIN_ENABLED="${ROUTER_ADMIN_ENABLED:-false}"
ROUTER_ADMIN_PORT="${ROUTER_ADMIN_PORT:-9901}"
ROUTER_ADMIN_SOCKET_PATH="${ROUTER_ADMIN_SOCKET_PATH:-/var/run/api-platform/envoy-admin.sock}"
ROUTER_HTTP_PORT="${ROUTER_HTTP_PORT:-8080}"
POLICY_ENGINE_ADMIN_PORT="${POLICY_ENGINE_ADMIN_PORT:-9002}"
GATEWAY_HEALTH_ROUTE="${GATEWAY_HEALTH_ROUTE:-}"

if [ -n "${GATEWAY_HEALTH_ROUTE}" ]; then
  case "${GATEWAY_HEALTH_ROUTE}" in
    ready|healthy) ;;
    *)
      echo "unsupported GATEWAY_HEALTH_ROUTE '${GATEWAY_HEALTH_ROUTE}' (use ready or healthy)"
      exit 1
      ;;
  esac
  # Bounded, so a router that accepts the connection but never answers still fails the
  # check instead of holding it open.
  ROUTE_STATUS=$(curl -s --max-time 3 -o /dev/null -w '%{http_code}' \
    "http://localhost:${ROUTER_HTTP_PORT}/_gateway-health/${GATEWAY_HEALTH_ROUTE}") || ROUTE_STATUS="000"
  if [ "${ROUTE_STATUS}" != "200" ]; then
    echo "Gateway not ${GATEWAY_HEALTH_ROUTE} (HTTP ${ROUTE_STATUS})"
    exit 1
  fi
  exit 0
fi

# Check Router (Envoy) readiness via the admin /ready endpoint, over the admin unix
# socket. That socket is always present, so this does not depend on the admin interface
# being exposed on the network, and needs no credentials. bash cannot open a unix socket,
# so this goes through the perl client next to this script.
ROUTER_STATUS=$(/usr/local/bin/admin-request.pl "${ROUTER_ADMIN_SOCKET_PATH}" GET /ready 2 2>/dev/null)
if [ "$ROUTER_STATUS" != "200" ]; then
  echo "Router not ready (HTTP ${ROUTER_STATUS:-unreachable})"
  exit 1
fi

# Check Policy Engine health — expect HTTP 200
PE_STATUS=$(curl -s -o /dev/null -w '%{http_code}' "http://localhost:${POLICY_ENGINE_ADMIN_PORT}/health")
if [ "$PE_STATUS" != "200" ]; then
  echo "Policy Engine not healthy (HTTP ${PE_STATUS})"
  exit 1
fi
