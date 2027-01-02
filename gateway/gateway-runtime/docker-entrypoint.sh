#!/bin/bash

# --------------------------------------------------------------------
# Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs licenses this file to you under the Apache License,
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

# Gateway Runtime Entrypoint Script
# Manages Policy Engine, Python Executor, and Envoy processes

# NOTE: docker-entrypoint-debug.sh is a near-duplicate of this file — keep in sync.


# Process-specific args can be passed using prefixed flags:
#   --rtr.<flag> <value>   → forwarded to Router (Envoy)
#   --pol.<flag> <value>   → forwarded to Policy Engine
#   --py.<flag> <value>    → forwarded to Python Executor
#
# Examples:
#   docker run gateway-runtime --rtr.component-log-level upstream:debug --pol.log-format text
#   In Kubernetes:
#     args: ["--rtr.concurrency", "4", "--pol.log-format", "text", "--py.workers", "8"]

set -e

# Logging function for entrypoint messages
log() {
    echo "[ent] $(date '+%Y-%m-%d %H:%M:%S') $1"
}

# Parse process-specific args from command line.
# Uses dot (.) as the prefix separator (e.g. --rtr.flag, --pol.flag, --py.flag) because no
# standard CLI flag contains a dot, making prefix detection unambiguous.
# --rtr.X → ROUTER_ARGS, --pol.X → PE_ARGS, --py.X → PY_ARGS, unrecognized → warning
ROUTER_ARGS=()
PE_ARGS=()
PY_ARGS=()

while [[ $# -gt 0 ]]; do
    case "$1" in
        --rtr.*)
            ROUTER_ARGS+=("--${1#--rtr.}")
            shift
            # Consume the value if next arg is not a flag
            if [[ $# -gt 0 && "$1" != --* ]]; then
                ROUTER_ARGS+=("$1")
                shift
            fi
            ;;
        --pol.*)
            PE_ARGS+=("--${1#--pol.}")
            shift
            if [[ $# -gt 0 && "$1" != --* ]]; then
                PE_ARGS+=("$1")
                shift
            fi
            ;;
        --py.*)
            py_arg="$1"
            if [[ "$py_arg" == "--py.socket" || "$py_arg" == --py.socket=* ]]; then
                log "ERROR: --py.socket override is not supported; socket path is fixed"
                exit 1
            fi
            if [[ "$py_arg" == "--py.listen" || "$py_arg" == --py.listen=* ]]; then
                log "ERROR: --py.listen override is not supported; listen address is fixed in container mode"
                exit 1
            fi
            PY_ARGS+=("--${py_arg#--py.}")
            shift
            if [[ $# -gt 0 && "$1" != --* ]]; then
                PY_ARGS+=("$1")
                shift
            fi
            ;;
        *)
            log "ERROR: Unrecognized arg '$1' (use --rtr., --pol., or --py. prefix)"
            exit 1
            ;;
    esac
done

# Default configuration
# GATEWAY_CONTROLLER_HOST is the primary user-facing env var to configure connectivity
# to the gateway controller. The xDS ports default to well-known values:
#   - ROUTER_XDS_PORT (18000): Router (Envoy) route/cluster/listener configs
#   - POLICY_ENGINE_XDS_PORT (18001): Policy Engine policy chain configs
export GATEWAY_CONTROLLER_HOST="${GATEWAY_CONTROLLER_HOST:-gateway-controller}"
export ROUTER_XDS_PORT="${ROUTER_XDS_PORT:-18000}"
export POLICY_ENGINE_XDS_PORT="${POLICY_ENGINE_XDS_PORT:-18001}"
export LOG_LEVEL="${LOG_LEVEL:-info}"

# Detect the CPUs this container may actually use: the cgroup v2 quota when one is
# set (cpu.max "<quota> <period>", rounded up), otherwise the visible CPU count.
detect_cpus() {
    local cpus quota period
    cpus=$(nproc 2>/dev/null || echo 1)
    if [ -r /sys/fs/cgroup/cpu.max ]; then
        read -r quota period < /sys/fs/cgroup/cpu.max || true
        if [ -n "${quota:-}" ] && [ "$quota" != "max" ] && [ "${period:-0}" -gt 0 ]; then
            local limit=$(( (quota + period - 1) / period ))
            [ "$limit" -ge 1 ] && [ "$limit" -lt "$cpus" ] && cpus=$limit
        fi
    fi
    echo "$cpus"
}
AVAILABLE_CPUS=$(detect_cpus)

# Prefix each line of a process's output with a tag. awk reads in blocks and
# flushes per line; a bash `while read` loop reads one byte per syscall and
# costs a full core under per-request logging.
prefix_lines() {
    awk -v p="$1 " '{ print p $0; fflush() }'
}

# Performance tuning configuration
# GOMAXPROCS limits Go's CPU usage. Default: half the available CPUs (minimum 2),
#   leaving the rest for Envoy.
# ROUTER_CONCURRENCY sets Envoy's worker thread count. Default (unset or 0): one
#   worker per available CPU. Envoy treats an explicit "--concurrency 0" as one
#   worker, so 0 is resolved here instead of being passed through.
# APIP_GW_POLICY_ENGINE_METRICS_ENABLED controls metrics collection (default: true, set false for high-load)
# APIP_GW_ROUTER_RE2_MAX_PROGRAM_SIZE sets Envoy's RE2 regex program-size error cap (default: 400).
#   Envoy's built-in default is 100, which is too low for paths with many path parameters
#   (each [^/]+ segment costs ~10 units; 7 params → program size 115 → RouteConfiguration rejected).
#   400 covers paths with up to ~30 path parameters. Override if your API has deeper paths.
DEFAULT_GOMAXPROCS=$(( (AVAILABLE_CPUS + 1) / 2 ))
[ "$DEFAULT_GOMAXPROCS" -lt 2 ] && DEFAULT_GOMAXPROCS=2
export GOMAXPROCS="${GOMAXPROCS:-$DEFAULT_GOMAXPROCS}"
ROUTER_CONCURRENCY="${ROUTER_CONCURRENCY:-0}"
[ "$ROUTER_CONCURRENCY" = "0" ] && ROUTER_CONCURRENCY="$AVAILABLE_CPUS"
export ROUTER_CONCURRENCY
export APIP_GW_POLICY_ENGINE_METRICS_ENABLED="${APIP_GW_POLICY_ENGINE_METRICS_ENABLED:-true}"
export APIP_GW_ROUTER_RE2_MAX_PROGRAM_SIZE="${APIP_GW_ROUTER_RE2_MAX_PROGRAM_SIZE:-400}"

# Python Executor configuration
export PYTHON_POLICY_WORKERS="${PYTHON_POLICY_WORKERS:-4}"
export PYTHON_POLICY_MAX_CONCURRENT="${PYTHON_POLICY_MAX_CONCURRENT:-100}"
export PYTHON_POLICY_TIMEOUT="${PYTHON_POLICY_TIMEOUT:-30}"

# Router (Envoy) admin interface configuration
# The admin interface (config_dump, stats, /runtime_modify, etc.) is not defined in the
# static envoy-bootstrap.yaml at all; it is injected at startup via `envoy --config-yaml`,
# and it always binds the unix socket at ROUTER_ADMIN_SOCKET_PATH, created mode 0600 and
# owned by the container user. It never listens on a port of its own. The health check and
# the shutdown drain reach it over that socket from inside this container.
#
# ROUTER_ADMIN_ENABLED=true additionally starts one front listener on
# ROUTER_ADMIN_HOST:ROUTER_ADMIN_PORT (loopback by default) which forwards to that socket,
# for callers outside the container. That listener requires HTTP basic auth, configured by
# exactly one of:
#   ROUTER_ADMIN_HTPASSWD_FILE : path to an htpasswd file, e.g. a mounted secret. Preferred:
#       no credential passes through the environment. Generate an entry with
#       `htpasswd -nbs <user> <password>`, or
#       `printf '%s' <password> | openssl sha1 -binary | openssl base64 -A`
#       prefixed with "<user>:{SHA}".
#   ROUTER_ADMIN_USERNAME + ROUTER_ADMIN_PASSWORD : hashed here into an htpasswd file
#       that only the container user can read. Convenient for compose/dev.
# With the listener enabled and neither configured, startup fails rather than publishing an
# open admin interface. ROUTER_ADMIN_AUTH_ENABLED=false is the explicit opt-out: the listener
# then accepts every caller. Any other value keeps authentication on.
export ROUTER_ADMIN_SOCKET_PATH="${ROUTER_ADMIN_SOCKET_PATH:-/var/run/api-platform/envoy-admin.sock}"
export ROUTER_ADMIN_ENABLED="${ROUTER_ADMIN_ENABLED:-false}"
export ROUTER_ADMIN_HOST="${ROUTER_ADMIN_HOST:-127.0.0.1}"
export ROUTER_ADMIN_PORT="${ROUTER_ADMIN_PORT:-9901}"
export ROUTER_ADMIN_HTPASSWD_FILE="${ROUTER_ADMIN_HTPASSWD_FILE:-}"
export ROUTER_ADMIN_USERNAME="${ROUTER_ADMIN_USERNAME:-}"
export ROUTER_ADMIN_PASSWORD="${ROUTER_ADMIN_PASSWORD:-}"
export ROUTER_ADMIN_AUTH_ENABLED="${ROUTER_ADMIN_AUTH_ENABLED:-true}"

# Graceful shutdown configuration
# On SIGTERM the Router (Envoy) is drained before any process is terminated, so in-flight
# requests complete and keep-alive connections are closed cleanly (Connection: close)
# instead of being reset. This avoids connection-reset errors for clients during rolling
# restarts / pod evictions. The drain is issued over the Router's admin interface from
# inside the container, so it works regardless of ROUTER_ADMIN_ENABLED.
#   ROUTER_DRAIN_MIN_TIME_SECONDS : the shortest wait before terminating, so that new requests stop
#       arriving and clients move away. With 0, the Router stops as soon as no request is running.
#   ROUTER_DRAIN_MAX_TIME_SECONDS : the longest wait, used while requests are still running; never
#       shorter than the one above. The default fits the 30s that Kubernetes allows
#       (terminationGracePeriodSeconds). `docker stop` / `docker compose down` allow 10s, so there
#       a container whose requests run longer is SIGKILLed mid-drain, unless the stop timeout is
#       raised (compose `stop_grace_period`) or this is lowered. Set to 0 to disable draining.
# ROUTER_DRAIN_TIME_SECONDS is the name of the shortest wait in earlier releases, where 0 disabled
# draining.
if [ -n "${ROUTER_DRAIN_TIME_SECONDS:-}" ]; then
    if [ -z "${ROUTER_DRAIN_MIN_TIME_SECONDS:-}" ]; then
        log "WARN: ROUTER_DRAIN_TIME_SECONDS is deprecated; use ROUTER_DRAIN_MIN_TIME_SECONDS, or ROUTER_DRAIN_MAX_TIME_SECONDS=0 to disable draining"
        if [ "${ROUTER_DRAIN_TIME_SECONDS}" -eq 0 ] 2>/dev/null; then
            ROUTER_DRAIN_MAX_TIME_SECONDS=0
        fi
        ROUTER_DRAIN_MIN_TIME_SECONDS="${ROUTER_DRAIN_TIME_SECONDS}"
    fi
fi
export ROUTER_DRAIN_MIN_TIME_SECONDS="${ROUTER_DRAIN_MIN_TIME_SECONDS:-5}"
case "${ROUTER_DRAIN_MIN_TIME_SECONDS}" in
    *[!0-9]*|?????*)
        log "WARN: ROUTER_DRAIN_MIN_TIME_SECONDS must be a whole number of seconds up to 9999, got '${ROUTER_DRAIN_MIN_TIME_SECONDS}'; using 5"
        ROUTER_DRAIN_MIN_TIME_SECONDS=5
        ;;
esac
export ROUTER_DRAIN_MAX_TIME_SECONDS="${ROUTER_DRAIN_MAX_TIME_SECONDS:-20}"
case "${ROUTER_DRAIN_MAX_TIME_SECONDS}" in
    *[!0-9]*|?????*)
        log "WARN: ROUTER_DRAIN_MAX_TIME_SECONDS must be a whole number of seconds up to 9999, got '${ROUTER_DRAIN_MAX_TIME_SECONDS}'; using 20"
        ROUTER_DRAIN_MAX_TIME_SECONDS=20
        ;;
esac
if [ "${ROUTER_DRAIN_MAX_TIME_SECONDS}" -gt 0 ] \
   && [ "${ROUTER_DRAIN_MAX_TIME_SECONDS}" -lt "${ROUTER_DRAIN_MIN_TIME_SECONDS}" ]; then
    ROUTER_DRAIN_MAX_TIME_SECONDS="${ROUTER_DRAIN_MIN_TIME_SECONDS}"
fi

# Derive Router (Envoy) xDS config — used by envsubst on config-override.yaml
export XDS_SERVER_HOST="${GATEWAY_CONTROLLER_HOST}"
export XDS_SERVER_PORT="${ROUTER_XDS_PORT}"

# Mutual TLS for the Router's (Envoy's) connection to gateway-controller's main
# xDS server, off by default (plaintext) so this stays interoperable with a
# gateway-controller build/config where server.xds_tls.enabled=false. This
# cert/key/CA material is entirely local to this container -- gateway-
# controller never needs to know these paths. SDS/secret delivery rides the
# same ADS stream this bootstrap xds_cluster already opens (see
# pkg/xds/translator.go's createUpstreamTLSContext, which references the SDS
# config source via ConfigSource_Ads rather than a second, TLS-duplicating
# cluster), so there is no separate controller-side copy of this TLS
# material to keep in sync.
export XDS_TLS_ENABLED="${XDS_TLS_ENABLED:-false}"
export XDS_CLIENT_CERT_PATH="${XDS_CLIENT_CERT_PATH:-}"
export XDS_CLIENT_KEY_PATH="${XDS_CLIENT_KEY_PATH:-}"
export XDS_CLIENT_CA_PATH="${XDS_CLIENT_CA_PATH:-}"

# TLS parameters for the same xDS connection, kept in their own vars so the
# PQC hybrid group can be opted into independently of turning TLS on at all.
# Classical curves only by default -- prepend "X25519MLKEM768" (FIPS 203
# ML-KEM-768 + X25519) once the deployed Envoy/BoringSSL build is confirmed
# to support it.
export XDS_CLIENT_TLS_MIN_VERSION="${XDS_CLIENT_TLS_MIN_VERSION:-TLS1_2}"
export XDS_CLIENT_TLS_MAX_VERSION="${XDS_CLIENT_TLS_MAX_VERSION:-TLS1_3}"
export XDS_CLIENT_TLS_CIPHERS="${XDS_CLIENT_TLS_CIPHERS:-}"
export XDS_CLIENT_TLS_ECDH_CURVES="${XDS_CLIENT_TLS_ECDH_CURVES:-X25519,P-256}"

# Expected identity of gateway-controller's xDS server certificate. Unlike the
# policy-engine's Go xDS client (crypto/tls verifies the server cert's hostname
# against the dialed address by default), Envoy's UpstreamTlsContext only
# chains the peer cert to trusted_ca unless a SAN match is configured
# explicitly -- without this, any cert signed by that CA would be accepted,
# not just gateway-controller's. Defaults to XDS_SERVER_HOST (the same host
# already used to dial) so out-of-the-box behavior matches the policy-engine
# xDS client; override XDS_CLIENT_TLS_SAN when the controller's cert presents
# a different DNS SAN, or a SPIFFE URI SAN (set XDS_CLIENT_TLS_SAN_TYPE=URI).
export XDS_CLIENT_TLS_SAN_TYPE="${XDS_CLIENT_TLS_SAN_TYPE:-DNS}"
export XDS_CLIENT_TLS_SAN="${XDS_CLIENT_TLS_SAN:-${XDS_SERVER_HOST}}"

# Keepalive on the Router's (Envoy's) xDS connection to gateway-controller,
# in whole seconds. Envoy never writes on an idle ADS stream, so without these
# a silently dropped connection leaves it waiting forever and it stops picking
# up config. XDS_KEEPALIVE_* is the HTTP/2 PING Envoy sends and how long it
# waits for the reply; XDS_TCP_KEEPALIVE_* is the kernel TCP keepalive.
# XDS_KEEPALIVE_INTERVAL_SECONDS must be at least 5: gateway-controller
# rejects pings more frequent than that with GOAWAY "too_many_pings".
export XDS_KEEPALIVE_INTERVAL_SECONDS="${XDS_KEEPALIVE_INTERVAL_SECONDS:-30}"
export XDS_KEEPALIVE_TIMEOUT_SECONDS="${XDS_KEEPALIVE_TIMEOUT_SECONDS:-10}"
export XDS_TCP_KEEPALIVE_TIME_SECONDS="${XDS_TCP_KEEPALIVE_TIME_SECONDS:-60}"
export XDS_TCP_KEEPALIVE_INTERVAL_SECONDS="${XDS_TCP_KEEPALIVE_INTERVAL_SECONDS:-10}"
export XDS_TCP_KEEPALIVE_PROBES="${XDS_TCP_KEEPALIVE_PROBES:-3}"

for var in XDS_KEEPALIVE_INTERVAL_SECONDS XDS_KEEPALIVE_TIMEOUT_SECONDS \
           XDS_TCP_KEEPALIVE_TIME_SECONDS XDS_TCP_KEEPALIVE_INTERVAL_SECONDS XDS_TCP_KEEPALIVE_PROBES; do
    value="${!var}"
    case "${value}" in
        ''|*[!0-9]*|0) log "FATAL: ${var} must be a positive whole number, got '${value}'"; exit 1 ;;
    esac
done
if [ "${XDS_KEEPALIVE_INTERVAL_SECONDS}" -lt 5 ]; then
    log "FATAL: XDS_KEEPALIVE_INTERVAL_SECONDS must be at least 5 (gateway-controller keepalive MinTime), got '${XDS_KEEPALIVE_INTERVAL_SECONDS}'"
    exit 1
fi

# Policy Engine xDS address
PE_XDS_SERVER="${GATEWAY_CONTROLLER_HOST}:${POLICY_ENGINE_XDS_PORT}"

POLICY_ENGINE_SOCKET="/var/run/api-platform/policy-engine.sock"
export PYTHON_EXECUTOR_SOCKET="/var/run/api-platform/python-executor.sock"

log "Starting Gateway Runtime"
log "  Gateway Controller: ${GATEWAY_CONTROLLER_HOST}"
log "  Router xDS: ${GATEWAY_CONTROLLER_HOST}:${ROUTER_XDS_PORT}"
log "  Policy Engine xDS: ${PE_XDS_SERVER}"
log "  Log Level: ${LOG_LEVEL}"
log "  Policy Engine Socket: ${POLICY_ENGINE_SOCKET}"
log "  Available CPUs: ${AVAILABLE_CPUS}"
log "  GOMAXPROCS: ${GOMAXPROCS}"
log "  Router Concurrency: ${ROUTER_CONCURRENCY}"
log "  Router RE2 Max Program Size: ${APIP_GW_ROUTER_RE2_MAX_PROGRAM_SIZE}"
log "  Router xDS Keepalive: ping ${XDS_KEEPALIVE_INTERVAL_SECONDS}s/${XDS_KEEPALIVE_TIMEOUT_SECONDS}s, tcp ${XDS_TCP_KEEPALIVE_TIME_SECONDS}s/${XDS_TCP_KEEPALIVE_INTERVAL_SECONDS}s x${XDS_TCP_KEEPALIVE_PROBES}"
log "  Router Admin: ${ROUTER_ADMIN_SOCKET_PATH}"
if [ "${ROUTER_ADMIN_ENABLED}" = "true" ]; then
    log "  Router Admin Listener: ${ROUTER_ADMIN_HOST}:${ROUTER_ADMIN_PORT}"
else
    log "  Router Admin Listener: none (set ROUTER_ADMIN_ENABLED=true to expose it)"
fi
log "  Policy Engine Metrics: ${APIP_GW_POLICY_ENGINE_METRICS_ENABLED}"
log "  Python Workers: ${PYTHON_POLICY_WORKERS}"
log "  Python Max Concurrent: ${PYTHON_POLICY_MAX_CONCURRENT}"
log "  Python Timeout: ${PYTHON_POLICY_TIMEOUT}s"
[[ ${#ROUTER_ARGS[@]} -gt 0 ]] && log "  Router extra args: ${ROUTER_ARGS[*]}"
[[ ${#PE_ARGS[@]} -gt 0 ]] && log "  Policy Engine extra args: ${PE_ARGS[*]}"
[[ ${#PY_ARGS[@]} -gt 0 ]] && log "  Python Executor extra args: ${PY_ARGS[*]}"

# Cleanup stale sockets from previous runs
rm -f "${POLICY_ENGINE_SOCKET}"
rm -f "${PYTHON_EXECUTOR_SOCKET}"

# csv_to_json_array converts "a,b,c" into a JSON array ["a","b","c"],
# trimming whitespace around each element; empty/blank input yields [].
# Used to render XDS_CLIENT_TLS_CIPHERS/ECDH_CURVES (this repo's comma-
# separated convention) into Envoy's cipher_suites/ecdh_curves list fields.
csv_to_json_array() {
    local input="$1" out="[" first=true part
    IFS=',' read -ra parts <<< "$input"
    for part in "${parts[@]}"; do
        part="$(echo "${part}" | xargs)"
        [ -z "$part" ] && continue
        if [ "$first" = true ]; then first=false; else out+=", "; fi
        out+="\"${part}\""
    done
    out+="]"
    echo "$out"
}

# envoy_tls_version maps this repo's internal TLS version vocabulary
# ("TLS1_2", shared with gateway-controller's Go-side TLS config for
# consistency) to Envoy's own enum names ("TLSv1_2").
envoy_tls_version() {
    case "$1" in
        TLS1_0) echo "TLSv1_0" ;;
        TLS1_1) echo "TLSv1_1" ;;
        TLS1_2) echo "TLSv1_2" ;;
        TLS1_3) echo "TLSv1_3" ;;
        *)
            log "FATAL: unrecognized TLS version '$1' (expected one of TLS1_0, TLS1_1, TLS1_2, TLS1_3)"
            exit 1
            ;;
    esac
}

# Build the xds_cluster transport_socket value config-override.yaml
# substitutes in. `null` (== field not present, once Envoy parses the YAML)
# keeps xds_cluster plaintext by default; a flow-style (JSON-like)
# UpstreamTlsContext mapping is used instead when XDS_TLS_ENABLED=true, kept
# on one line so config-override.yaml stays valid YAML both before and after
# envsubst. Cert/key/CA are referenced by filename, read directly from disk
# by Envoy -- never embedded inline in this config. tls_params carries the
# same PQC-capable ecdh_curves preference (X25519MLKEM768 opt-in) as
# gateway-controller's Go-side xDS TLS config -- see XDS_CLIENT_TLS_ECDH_CURVES
# above. cipher_suites is only emitted when XDS_CLIENT_TLS_CIPHERS is
# non-empty; omitted, Envoy/BoringSSL's own default suite set/order applies
# (and only affects TLS 1.2 and below -- TLS 1.3 suite selection is fixed).
if [ "${XDS_TLS_ENABLED}" = "true" ]; then
    if [ -z "${XDS_CLIENT_CERT_PATH}" ] || [ -z "${XDS_CLIENT_KEY_PATH}" ] || [ -z "${XDS_CLIENT_CA_PATH}" ]; then
        log "FATAL: XDS_TLS_ENABLED=true requires XDS_CLIENT_CERT_PATH, XDS_CLIENT_KEY_PATH, and XDS_CLIENT_CA_PATH to all be set"
        exit 1
    fi
    case "${XDS_CLIENT_TLS_SAN_TYPE}" in
        DNS|URI) ;;
        *)
            log "FATAL: unrecognized XDS_CLIENT_TLS_SAN_TYPE '${XDS_CLIENT_TLS_SAN_TYPE}' (expected DNS or URI)"
            exit 1
            ;;
    esac
    if [ -z "${XDS_CLIENT_TLS_SAN}" ]; then
        log "FATAL: XDS_TLS_ENABLED=true requires XDS_CLIENT_TLS_SAN (or XDS_SERVER_HOST) to identify the expected controller certificate"
        exit 1
    fi
    XDS_TLS_PARAMS="tls_params: {tls_minimum_protocol_version: $(envoy_tls_version "${XDS_CLIENT_TLS_MIN_VERSION}"), tls_maximum_protocol_version: $(envoy_tls_version "${XDS_CLIENT_TLS_MAX_VERSION}"), ecdh_curves: $(csv_to_json_array "${XDS_CLIENT_TLS_ECDH_CURVES}")"
    if [ -n "${XDS_CLIENT_TLS_CIPHERS}" ]; then
        XDS_TLS_PARAMS="${XDS_TLS_PARAMS}, cipher_suites: $(csv_to_json_array "${XDS_CLIENT_TLS_CIPHERS}")"
    fi
    XDS_TLS_PARAMS="${XDS_TLS_PARAMS}}"

    # match_typed_subject_alt_names enforces the connected peer is actually
    # gateway-controller, not merely any cert signed by the same trusted_ca.
    # sni is only meaningful (and only sent) for the DNS SAN case.
    XDS_SAN_MATCHER="validation_context: {trusted_ca: {filename: \"${XDS_CLIENT_CA_PATH}\"}, match_typed_subject_alt_names: [{san_type: ${XDS_CLIENT_TLS_SAN_TYPE}, matcher: {exact: \"${XDS_CLIENT_TLS_SAN}\"}}]}"
    XDS_SNI_FIELD=""
    if [ "${XDS_CLIENT_TLS_SAN_TYPE}" = "DNS" ]; then
        XDS_SNI_FIELD=", sni: \"${XDS_CLIENT_TLS_SAN}\""
    fi

    export XDS_CLUSTER_TRANSPORT_SOCKET="{name: envoy.transport_sockets.tls, typed_config: {\"@type\": type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext, common_tls_context: {${XDS_TLS_PARAMS}, tls_certificates: [{certificate_chain: {filename: \"${XDS_CLIENT_CERT_PATH}\"}, private_key: {filename: \"${XDS_CLIENT_KEY_PATH}\"}}], ${XDS_SAN_MATCHER}}${XDS_SNI_FIELD}}}"
else
    export XDS_CLUSTER_TRANSPORT_SOCKET="null"
fi

# Render a value as a double-quoted YAML string, so spaces, '#', quotes, backslashes and line
# breaks in a configured path reach Envoy unchanged.
yaml_string() {
    local value="$1"
    value="${value//\\/\\\\}"
    value="${value//\"/\\\"}"
    value="${value//$'\n'/\\n}"
    value="${value//$'\r'/\\r}"
    printf '"%s"' "${value}"
}

# Build the front listener that exposes the admin interface on the network, and the cluster
# that carries it to the admin unix socket. config-override.yaml holds a slot for each; both
# render empty unless ROUTER_ADMIN_ENABLED=true, so by default no admin listener exists.
# Each slot is substituted on a line of its own, so the YAML below carries the indentation
# it needs to sit in config-override.yaml's static_resources.
ROUTER_ADMIN_LISTENER="    []"
ROUTER_ADMIN_CLUSTER=""

if [ "${ROUTER_ADMIN_ENABLED}" = "true" ]; then
    # Exactly one credential source, checked in order of preference. Each provides the htpasswd
    # file for the basic_auth http filter that runs ahead of the router filter on this listener;
    # without one the filter renders as a blank line, which YAML ignores.
    ADMIN_AUTH_FILTER=""
    ADMIN_USERS_FILE=""
    if [ "${ROUTER_ADMIN_AUTH_ENABLED}" = "false" ]; then
        log "WARN: Router admin listener on ${ROUTER_ADMIN_HOST}:${ROUTER_ADMIN_PORT} accepts every caller (ROUTER_ADMIN_AUTH_ENABLED=false)"
    elif [ -n "${ROUTER_ADMIN_HTPASSWD_FILE}" ]; then
        if [ ! -r "${ROUTER_ADMIN_HTPASSWD_FILE}" ]; then
            log "FATAL: ROUTER_ADMIN_HTPASSWD_FILE '${ROUTER_ADMIN_HTPASSWD_FILE}' is not readable"
            exit 1
        fi
        ADMIN_USERS_FILE="${ROUTER_ADMIN_HTPASSWD_FILE}"
    elif [ -n "${ROUTER_ADMIN_USERNAME}" ] && [ -n "${ROUTER_ADMIN_PASSWORD}" ]; then
        # The username goes into an htpasswd line, where ':' separates the fields.
        case "${ROUTER_ADMIN_USERNAME}" in
            *[!A-Za-z0-9._-]*)
                log "FATAL: ROUTER_ADMIN_USERNAME may contain only letters, digits, dot, underscore and hyphen"
                exit 1
                ;;
        esac
        # Prometheus trims whitespace around the contents of a password_file, so such a
        # password would work for curl but not for the scrape. It trims Unicode whitespace
        # too, which perl recognizes whatever the container's locale is.
        if ! perl -e 'my $p = $ENV{ROUTER_ADMIN_PASSWORD}; utf8::decode($p); exit($p =~ /^\s|\s\z/u ? 1 : 0)'; then
            log "FATAL: ROUTER_ADMIN_PASSWORD must not start or end with whitespace"
            exit 1
        fi
        # Hashed here so the plaintext password is never written anywhere.
        ADMIN_PASSWORD_SHA="$(printf '%s' "${ROUTER_ADMIN_PASSWORD}" | openssl sha1 -binary | openssl base64 -A)"
        if [ -z "${ADMIN_PASSWORD_SHA}" ]; then
            log "FATAL: could not hash ROUTER_ADMIN_PASSWORD"
            exit 1
        fi
        # Written next to the admin socket, readable only by the container user: the generated
        # config is passed to Envoy as an argument, which would show the hash in its command line.
        ADMIN_USERS_FILE="$(dirname "${ROUTER_ADMIN_SOCKET_PATH}")/router-admin.htpasswd"
        # noclobber (set -C) makes the write fail, rather than follow it, if a symlink appears here.
        rm -f "${ADMIN_USERS_FILE}"
        if ! (umask 077 && set -C && printf '%s:{SHA}%s\n' "${ROUTER_ADMIN_USERNAME}" "${ADMIN_PASSWORD_SHA}" > "${ADMIN_USERS_FILE}"); then
            log "FATAL: could not write '${ADMIN_USERS_FILE}'"
            exit 1
        fi
        unset ADMIN_PASSWORD_SHA
    else
        log "FATAL: ROUTER_ADMIN_ENABLED=true requires credentials for the admin listener."
        log "       Set ROUTER_ADMIN_HTPASSWD_FILE, or ROUTER_ADMIN_USERNAME and ROUTER_ADMIN_PASSWORD."
        log "       Or set ROUTER_ADMIN_AUTH_ENABLED=false to serve it without authentication."
        exit 1
    fi
    if [ -n "${ADMIN_USERS_FILE}" ]; then
        ADMIN_AUTH_FILTER=$(cat <<YAML
                  - name: envoy.filters.http.basic_auth
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.filters.http.basic_auth.v3.BasicAuth
                      users:
                        filename: $(yaml_string "${ADMIN_USERS_FILE}")
YAML
)
    fi
    unset ADMIN_USERS_FILE

    ROUTER_ADMIN_LISTENER=$(cat <<YAML
    - name: admin_listener
      address:
        socket_address:
          address: $(yaml_string "${ROUTER_ADMIN_HOST}")
          port_value: ${ROUTER_ADMIN_PORT}
      filter_chains:
        - filters:
            - name: envoy.filters.network.http_connection_manager
              typed_config:
                "@type": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
                stat_prefix: admin_proxy
                # Canonicalize the path before it is routed, so the path this listener
                # matches on is the path the admin interface receives.
                normalize_path: true
                merge_slashes: true
                path_with_escaped_slashes_action: REJECT_REQUEST
                route_config:
                  name: admin_route
                  virtual_hosts:
                    - name: admin
                      domains: ["*"]
                      routes:
                        # The shutdown handler drains over the admin socket; this listener
                        # serves the read-only views.
                        - match:
                            prefix: "/drain_listeners"
                          direct_response:
                            status: 403
                        - match:
                            prefix: "/"
                          route:
                            cluster: admin_cluster
                http_filters:
${ADMIN_AUTH_FILTER}
                  - name: envoy.filters.http.router
                    typed_config:
                      "@type": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router
YAML
)
    ROUTER_ADMIN_CLUSTER=$(cat <<YAML
    - name: admin_cluster
      type: STATIC
      connect_timeout: 1s
      load_assignment:
        cluster_name: admin_cluster
        endpoints:
          - lb_endpoints:
              - endpoint:
                  address:
                    pipe:
                      path: $(yaml_string "${ROUTER_ADMIN_SOCKET_PATH}")
YAML
)
    unset ADMIN_AUTH_FILTER
fi
export ROUTER_ADMIN_LISTENER ROUTER_ADMIN_CLUSTER
# Only the hash is needed from here on, so the processes started below do not inherit this.
unset ROUTER_ADMIN_PASSWORD

# Generate Envoy config override by substituting environment variables
CONFIG_OVERRIDE=$(envsubst < /etc/envoy/config-override.yaml)

# The admin interface has no entry in the static bootstrap (envoy-bootstrap.yaml) at all, so
# it is added here, always on its unix socket and never on a port. mode 384 is 0600, so only
# the container user can open it, and nothing outside this container can reach it at all;
# anything arriving from the network comes through the authenticated front listener above.
#
# allow_paths keeps that socket to the endpoints this image actually needs — the health
# check, the shutdown drain, and the read-only views used for debugging. Everything else is
# refused with 403 by the admin interface itself, so it is refused on the front listener too.
# This sets which endpoints are served; it is not a process isolation boundary.
#
# Entries are matched against the path INCLUDING its query string, which is why the
# read-only views are prefixes — an exact "/clusters" would reject "/clusters?format=json".
# Two of them cannot be: "/runtime" exact, because a prefix also admits /runtime_modify;
# and "/stats" exact plus "/stats?" and "/stats/prometheus" prefixes, because a bare
# "/stats" prefix also admits the mutating /stats/recentlookups/{clear,enable,disable}.
rm -f "${ROUTER_ADMIN_SOCKET_PATH}"
CONFIG_OVERRIDE="${CONFIG_OVERRIDE}
admin:
  address:
    pipe:
      path: $(yaml_string "${ROUTER_ADMIN_SOCKET_PATH}")
      mode: 384
  allow_paths:
    - exact: \"/ready\"
    - exact: \"/runtime\"
    - exact: \"/stats\"
    - prefix: \"/stats?\"
    - prefix: \"/stats/prometheus\"
    - prefix: \"/clusters\"
    - prefix: \"/listeners\"
    - prefix: \"/server_info\"
    - prefix: \"/certs\"
    - prefix: \"/memory\"
    - prefix: \"/config_dump\"
    - prefix: \"/drain_listeners\"
"

# Track child PIDs
PY_PID=""
PE_PID=""
ENVOY_PID=""

# Gracefully drain the Router (Envoy) listeners via its admin API so in-flight requests
# complete and keep-alive connections close cleanly (Connection: close) rather than being
# reset. Best-effort: never blocks shutdown if the admin interface is unreachable.
drain_router() {
    # Always over the admin unix socket, whether or not the front listener exists: the
    # drain is local to this container and never needs the network. bash cannot open a
    # unix socket, so this goes through the small perl client shipped alongside this
    # script.
    local status
    if ! status="$(/usr/local/bin/admin-request.pl \
            "${ROUTER_ADMIN_SOCKET_PATH}" POST "/drain_listeners?graceful" 3 2>/dev/null)"; then
        log "  WARN: Router admin socket ${ROUTER_ADMIN_SOCKET_PATH} unreachable; skipping graceful drain"
        return 1
    fi
    if [ "${status}" != "200" ]; then
        log "  WARN: Router drain request returned HTTP ${status}; skipping graceful drain"
        return 1
    fi
    return 0
}

# Prints how many client requests the Router is running. The listeners share the "http" stat
# prefix, so this leaves out the admin interface's own requests. Prints 0 before the first listener.
running_requests() {
    local stats
    stats="$(/usr/local/bin/admin-request.pl "${ROUTER_ADMIN_SOCKET_PATH}" GET \
        '/stats?filter=^http\.http\.downstream_rq_active$' 1 body 2>/dev/null)" || return 1
    stats="${stats##* }"
    case "${stats:=0}" in
        *[!0-9]*) return 1 ;;
    esac
    echo "${stats}"
}

# Wait ROUTER_DRAIN_MIN_TIME_SECONDS, then until no request is running, up to
# ROUTER_DRAIN_MAX_TIME_SECONDS in all. Two checks in a row must find none, so that a short gap
# between two requests does not end the wait.
wait_for_requests() {
    local started=$SECONDS idle=0 running=0
    sleep "${ROUTER_DRAIN_MIN_TIME_SECONDS}"
    while [ $((SECONDS - started)) -lt "${ROUTER_DRAIN_MAX_TIME_SECONDS}" ]; do
        if ! running="$(running_requests)"; then
            log "  WARN: could not read the running requests from the Router; not waiting longer"
            return 0
        fi
        if [ "${running}" -eq 0 ]; then
            idle=$((idle + 1))
            [ "${idle}" -ge 2 ] && return 0
        else
            idle=0
        fi
        sleep 0.5
    done
    if [ "${running}" -gt 0 ]; then
        log "  WARN: ${running} request(s) still running after ${ROUTER_DRAIN_MAX_TIME_SECONDS}s; stopping anyway"
    fi
}

# SIGTERM a tracked process and wait for it to fully exit before returning.
stop_proc() {
    local pid_var="$1" label="$2" pid
    pid="${!pid_var}"
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
        log "Stopping ${label} (PID $pid)..."
        kill -TERM "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
        log "${label} exited"
    fi
}

# Shutdown handler - gracefully drain the Router, then terminate all processes
shutdown() {
    log "Received shutdown signal..."

    # Drain the Router first so in-flight requests finish and keep-alive connections are
    # closed cleanly — prevents client-visible connection resets during rolling restarts.
    # drain_router goes over the admin unix socket, which is always present, and gives
    # up quickly if it cannot be reached.
    if [ -n "$ENVOY_PID" ] && kill -0 "$ENVOY_PID" 2>/dev/null \
       && [ "${ROUTER_DRAIN_MAX_TIME_SECONDS}" -gt 0 ]; then
        log "Draining Router (Envoy); waiting ${ROUTER_DRAIN_MIN_TIME_SECONDS}s to ${ROUTER_DRAIN_MAX_TIME_SECONDS}s for in-flight requests..."
        if drain_router; then
            wait_for_requests
        fi
    fi

    # Terminate in dependency order: the Router (Envoy) exits first; once it is gone the
    # Policy Engine exits; once that is gone the Python Executor exits. Each step waits for
    # the process to fully exit so a dependency is never killed while something still needs it.
    set +e
    stop_proc ENVOY_PID "Router (Envoy)"
    stop_proc PE_PID    "Policy Engine"
    stop_proc PY_PID    "Python Executor"
    set -e

    # Cleanup sockets
    rm -f "${POLICY_ENGINE_SOCKET}" "${PYTHON_EXECUTOR_SOCKET}"

    log "Shutdown complete"
    exit 0
}

# Set up signal handlers
trap shutdown SIGTERM SIGINT SIGQUIT

# Check if Python executor is needed (marker file set by builder)
# python_policy_registry.py is only generated when Python policies exist;
if [ -f /app/python-executor/python_policy_registry.py ]; then
    log "Starting Python Executor..."
    unset PYTHON_EXECUTOR_LISTEN
    python3 /app/python-executor/main.py --listen "${PYTHON_EXECUTOR_SOCKET}" "${PY_ARGS[@]}" \
        2> >(prefix_lines "[pye]" >&2) &
    PY_PID=$!
    log "Python Executor started (PID $PY_PID)"

    # Wait for Python socket
    SOCKET_WAIT_TIMEOUT=15
    SOCKET_WAIT_COUNT=0
    while [ ! -S "${PYTHON_EXECUTOR_SOCKET}" ]; do
        if [ $SOCKET_WAIT_COUNT -ge $SOCKET_WAIT_TIMEOUT ]; then
            log "ERROR: Python Executor socket not created within ${SOCKET_WAIT_TIMEOUT}s"
            exit 1
        fi
        if ! kill -0 "$PY_PID" 2>/dev/null; then
            log "ERROR: Python Executor exited before creating socket"
            exit 1
        fi
        sleep 1
        SOCKET_WAIT_COUNT=$((SOCKET_WAIT_COUNT + 1))
    done
    log "Python Executor socket ready: ${PYTHON_EXECUTOR_SOCKET}"
else
    PY_PID=""
    log "No Python policies detected, skipping Python Executor"
fi

# Start Policy Engine. Only stderr is prefixed: stdout carries the JSON traffic
# log, which a line prefix would make unparseable, and the policy engine tags its
# own stdout lines. stderr keeps the prefix because panics and stack dumps bypass
# its logger.
log "Starting Policy Engine..."
/app/policy-engine -xds-server "${PE_XDS_SERVER}" "${PE_ARGS[@]}" \
    2> >(prefix_lines "[pol]" >&2) &
PE_PID=$!
log "Policy Engine started (PID $PE_PID)"

# Wait for Policy Engine to create the socket (with timeout)
SOCKET_WAIT_TIMEOUT=10
SOCKET_WAIT_COUNT=0
while [ ! -S "${POLICY_ENGINE_SOCKET}" ]; do
    if [ $SOCKET_WAIT_COUNT -ge $SOCKET_WAIT_TIMEOUT ]; then
        log "ERROR: Policy Engine socket not created within ${SOCKET_WAIT_TIMEOUT}s"
        log "Checking if Policy Engine is still running..."
        if ! kill -0 "$PE_PID" 2>/dev/null; then
            log "ERROR: Policy Engine process has exited"
        fi
        exit 1
    fi

    # Check if Policy Engine is still running
    if ! kill -0 "$PE_PID" 2>/dev/null; then
        log "ERROR: Policy Engine exited before creating socket"
        exit 1
    fi

    sleep 1
    SOCKET_WAIT_COUNT=$((SOCKET_WAIT_COUNT + 1))
done
log "Policy Engine socket ready: ${POLICY_ENGINE_SOCKET}"

# Ask the client to close its connection in every response sent once the shutdown drain starts.
# Envoy's default strategy asks gradually, over 600 s, so within the few seconds of a shutdown it
# would ask almost no client. An operator's --rtr.drain-strategy replaces this one, because Envoy
# does not start when an option is given twice.
DRAIN_STRATEGY_ARGS=(--drain-strategy immediate)
if [[ " ${ROUTER_ARGS[*]} " == *" --drain-strategy "* ]]; then
    DRAIN_STRATEGY_ARGS=()
fi

# Start Envoy (Router) with [rtr] log prefix
log "Starting Envoy..."
/usr/local/bin/envoy \
    -c /etc/envoy/envoy.yaml \
    --config-yaml "${CONFIG_OVERRIDE}" \
    --log-level "${LOG_LEVEL}" \
    --concurrency "${ROUTER_CONCURRENCY}" \
    "${DRAIN_STRATEGY_ARGS[@]}" \
    "${ROUTER_ARGS[@]}" \
    2> >(prefix_lines "[rtr]" >&2) &
ENVOY_PID=$!
log "Envoy started (PID $ENVOY_PID)"

log "Gateway Runtime running"
if [ -n "$PY_PID" ]; then
    log "  - Python Executor (PID $PY_PID)"
fi
log "  - Policy Engine (PID $PE_PID)"
log "  - Envoy (PID $ENVOY_PID)"

# Monitor all processes - exit if any dies
set +e
if [ -n "$PY_PID" ]; then
    wait -n "$PY_PID" "$PE_PID" "$ENVOY_PID"
else
    wait -n "$PE_PID" "$ENVOY_PID"
fi
EXIT_CODE=$?
set -e

# Determine which process exited and clean up the others
for pid_var in PY_PID PE_PID ENVOY_PID; do
    pid="${!pid_var}"
    if [ -n "$pid" ] && ! kill -0 "$pid" 2>/dev/null; then
        log "$pid_var exited with code $EXIT_CODE"
    fi
done

# Terminate remaining processes
for pid_var in PY_PID PE_PID ENVOY_PID; do
    pid="${!pid_var}"
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
        log "Terminating $pid_var..."
        kill -TERM "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
done

rm -f "${POLICY_ENGINE_SOCKET}" "${PYTHON_EXECUTOR_SOCKET}"
exit $EXIT_CODE
