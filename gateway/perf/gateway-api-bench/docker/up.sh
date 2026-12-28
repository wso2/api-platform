#!/bin/bash
# Starts the WSO2 API Platform Gateway on this Docker host with Docker Compose, without
# Kubernetes, and deploys the two test APIs (docker/apis/*.yaml) through the gateway
# controller's REST API. Safe to run again: existing credentials are kept and the APIs
# are updated in place.
#
#   docker/up.sh [N]   N = gateway-runtime CPUs (default: the first of CPUS, else 4)
#
# Settings: the image and CPU settings in docker/env.sh, plus
#   WSO2_ACCESS_LOGS  off (default) or on: the gateway's Envoy access log, as for the
#                     Kubernetes approach
#
# Generated under docker/.state (git-ignored): the admin credential (the bcrypt hash goes
# into api-platform.env, the password into admin-password, both readable only by you),
# the HTTPS listener certificate, the at-rest encryption key and the gateway config.
source "$(dirname "$0")/env.sh"
set -euo pipefail

: "${WSO2_GW_TAG:?set WSO2_GW_TAG (and WSO2_GW_REGISTRY, WSO2_GW_IMAGE_PREFIX), e.g. source wso2.env}"
for cmd in docker openssl python3 curl; do
  command -v "$cmd" >/dev/null || { echo "missing: $cmd" >&2; exit 1; }
done
# compose.yaml reads the credential file with `format: raw` (the bcrypt hash contains $),
# which needs Docker Compose 2.30 or later.
v="$(docker compose version --short 2>/dev/null || echo 0)"
IFS=. read -r major minor _ <<< "${v#v}"
if (( ${major:-0} < 2 || (${major:-0} == 2 && ${minor:-0} < 30) )); then
  echo "needs Docker Compose 2.30 or later, found ${v}; install Docker from Docker's repository" >&2
  exit 1
fi
N="${1:-${CPUS%% *}}"; N="${N:-4}"

mkdir -p "${STATE}/listener-certs" "${STATE}/aesgcm-keys"
chmod 700 "${STATE}"

# Admin credential for the controller's REST API. Only the bcrypt hash goes into the
# containers' environment.
if [[ ! -f "${STATE}/api-platform.env" ]]; then
  ( umask 077; openssl rand -base64 24 | tr -d '/+=' | cut -c1-20 > "${STATE}/admin-password" )
  hash="$(docker run --rm -i httpd:2.4-alpine htpasswd -niB -C 10 admin < "${STATE}/admin-password" | cut -d: -f2 | tr -d '\r\n')"
  ( umask 077; cat > "${STATE}/api-platform.env" <<EOF
GATEWAY_CONTROLLER_HOST=gateway-controller
LOG_LEVEL=info
APIP_GW_CONTROLLER_AUTH_BASIC_ADMIN_USERNAME=admin
APIP_GW_CONTROLLER_AUTH_BASIC_ADMIN_PASSWORD_HASH=${hash}
EOF
  )
  echo ">> admin credential generated (password in docker/.state/admin-password)"
fi
# The HTTPS listener certificate and at-rest encryption key the controller expects, as
# gateway/scripts/setup.sh creates them. The test itself uses plain HTTP.
if [[ ! -f "${STATE}/listener-certs/default-listener.key" ]]; then
  openssl req -x509 -newkey rsa:2048 -sha256 -days 365 -nodes \
    -keyout "${STATE}/listener-certs/default-listener.key" -out "${STATE}/listener-certs/default-listener.crt" \
    -subj "/O=WSO2 API Platform/CN=localhost" -addext "subjectAltName=DNS:localhost,IP:127.0.0.1" >/dev/null 2>&1
  chmod 644 "${STATE}/listener-certs/default-listener.key" # read by the container's own user
fi
if [[ ! -f "${STATE}/aesgcm-keys/default-aesgcm256-v1.bin" ]]; then
  openssl rand 32 > "${STATE}/aesgcm-keys/default-aesgcm256-v1.bin"
  chmod 644 "${STATE}/aesgcm-keys/default-aesgcm256-v1.bin"
fi

case "${WSO2_ACCESS_LOGS}" in
  off) logs=false ;; on) logs=true ;;
  *) echo "WSO2_ACCESS_LOGS must be off or on" >&2; exit 1 ;;
esac
sed "s/^enabled = false # set by docker\/up.sh.*/enabled = ${logs}/" "${DOCKER_DIR}/config.toml" > "${STATE}/config.toml"
grep -q "^enabled = ${logs}$" "${STATE}/config.toml"

layout "${N}"
echo ">> CPU sets: controller ${CONTROLLER_CPUSET} | fortio ${LOADGEN_CPUSET} | backend ${BACKEND_CPUSET} | gateway-runtime ${RUNTIME_CPUSET}"
compose up -d --force-recreate

# Wait for the controller's REST API, then create or update each API.
API="http://127.0.0.1:${CONTROLLER_PORT}/api/management/v1/rest-apis"
AUTH="admin:$(cat "${STATE}/admin-password")"
for _ in $(seq 1 60); do
  [[ "$(curl -s -o /dev/null -w '%{http_code}' -u "${AUTH}" "${API}")" == "200" ]] && break
  sleep 2
done
for f in "${DOCKER_DIR}"/apis/*.yaml; do
  name="$(awk '/^metadata:/ {m=1} m && /^  name:/ {print $2; exit}' "$f")"
  code="$(curl -s -o "${STATE}/deploy.out" -w '%{http_code}' -u "${AUTH}" -H 'Content-Type: application/yaml' \
    --data-binary @"$f" "${API}")"
  if [[ "${code}" == "409" ]]; then
    code="$(curl -s -o "${STATE}/deploy.out" -w '%{http_code}' -u "${AUTH}" -H 'Content-Type: application/yaml' \
      -X PUT --data-binary @"$f" "${API}/${name}")"
  fi
  echo ">> API ${name}: HTTP ${code}"
  [[ "${code}" =~ ^20[01]$ ]] || { cat "${STATE}/deploy.out" >&2; exit 1; }
done

echo ">> waiting for both routes through the gateway"
wait_serving
echo ">> ready: gateway-runtime has ${RUNTIME_CPUS} CPUs (${RUNTIME_CPUSET}), access logs ${WSO2_ACCESS_LOGS}"
