#!/usr/bin/env bash
# Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

# Helpers for run.sh. Bash 3.2 compatible (macOS): no associative arrays, and
# every possibly-empty array is expanded with ${a[@]+"${a[@]}"}.

KUBECTL=${KUBECTL:-kubectl}
NS=${MTLS_E2E_NAMESPACE:-mtls-e2e}
# setup labels the namespace it creates; the suite deletes no namespace without it.
SUITE_NS_LABEL_KEY=api-platform.wso2.com/e2e-suite
SUITE_NS_LABEL_VALUE=mtls
GW_LABEL=e2e.api-platform.wso2.com/gateway
GWCERT=certificates.gateway.api-platform.wso2.com
CHECK_TIMEOUT=${CHECK_TIMEOUT:-12}  # retry window for a check on a settled route
SYNC_TIMEOUT=${SYNC_TIMEOUT:-120}   # retry window right after a change
ECHO_HOST="echo.$NS.svc.cluster.local"

# Local ports for the port-forwards: <gw>_HTTPS, <gw>_HTTP, <gw>_MGMT.
G1_HTTPS=28443 G1_HTTP=28080 G1_MGMT=29090
G2_HTTPS=38443 G2_HTTP=38080 G2_MGMT=39090

kc() {
  if [ -n "${KUBE_CONTEXT:-}" ]; then "$KUBECTL" --context "$KUBE_CONTEXT" "$@"; else "$KUBECTL" "$@"; fi
}

section() { printf '\n\033[1m=== %s ===\033[0m\n' "$*"; CURRENT_SECTION=$*; }
info() { printf '    %s\n' "$*"; }

# ---------------------------------------------------------------- results

record() { # record PASS|FAIL <id> <description> [detail]
  local verdict=$1 id=$2 desc=$3 detail=${4:-}
  printf '%s\t%s\t%s\t%s\t%s\n' "$verdict" "${CURRENT_SECTION:-}" "$id" "$desc" "$detail" >>"$RESULTS"
  if [ "$verdict" = PASS ]; then
    printf '  \033[32mPASS\033[0m %-8s %s\n' "$id" "$desc"
  else
    printf '  \033[31mFAIL\033[0m %-8s %s\n         %s\n' "$id" "$desc" "$detail"
  fi
}

summary() {
  local pass fail
  pass=$(grep -c '^PASS' "$RESULTS" || true)
  fail=$(grep -c '^FAIL' "$RESULTS" || true)
  printf '\n\033[1m=== Summary: %s passed, %s failed ===\033[0m\n' "$pass" "$fail"
  if [ "$fail" -gt 0 ]; then
    awk -F'\t' '$1=="FAIL"{printf "  FAIL %-8s [%s] %s\n       %s\n", $3, $2, $4, $5}' "$RESULTS"
  fi
  [ "$fail" -eq 0 ]
}

# ---------------------------------------------------------------- port-forwards

# gwobj <gw> <svc|deploy> <controller|gateway-runtime>: the name of a gateway's Service
# or Deployment. The gateway chart's names depend on the release name, so look them up.
gwobj() {
  kc -n "$NS" get "$2" -l "app.kubernetes.io/instance=$1-gw,app.kubernetes.io/component=$3" \
    -o jsonpath='{.items[0].metadata.name}'
}

PF_PIDS=""
pf_start() { # pf_start <gw> : runtime 8443/8080 and controller 9090 of gateway <gw>
  local gw=$1 https http mgmt rt ctl kcmd
  https=$(port "$gw" HTTPS) http=$(port "$gw" HTTP) mgmt=$(port "$gw" MGMT)
  rt=$(gwobj "$gw" svc gateway-runtime) ctl=$(gwobj "$gw" svc controller)
  pf_stop "$gw"
  # A forward left by an interrupted run would hold the ports.
  pkill -f "port-forward svc/$rt " 2>/dev/null || true
  pkill -f "port-forward svc/$ctl " 2>/dev/null || true
  sleep 1
  # kubectl itself, not the kc function, so $! is the process to stop later.
  kcmd=("$KUBECTL")
  [ -n "${KUBE_CONTEXT:-}" ] && kcmd+=(--context "$KUBE_CONTEXT")
  "${kcmd[@]}" -n "$NS" port-forward "svc/$rt" "$https:8443" "$http:8080" >"$WORK/pf-$gw-rt.log" 2>&1 &
  echo $! >"$WORK/pf-$gw-rt.pid"
  disown $! 2>/dev/null || true
  "${kcmd[@]}" -n "$NS" port-forward "svc/$ctl" "$mgmt:9090" >"$WORK/pf-$gw-ctl.log" 2>&1 &
  echo $! >"$WORK/pf-$gw-ctl.pid"
  disown $! 2>/dev/null || true
  PF_PIDS="$PF_PIDS $gw"
  local i
  for i in $(seq 1 30); do
    if curl -s -o /dev/null "http://127.0.0.1:$http/" && curl -s -o /dev/null "http://127.0.0.1:$mgmt/"; then return 0; fi
    sleep 1
  done
  echo "port-forward for $gw did not come up" >&2
  return 1
}
pf_stop() {
  local f
  for f in "$WORK/pf-$1-rt.pid" "$WORK/pf-$1-ctl.pid"; do
    [ -f "$f" ] && kill "$(cat "$f")" 2>/dev/null || true
    rm -f "$f"
  done
}
pf_stop_all() { local gw; for gw in $PF_PIDS; do pf_stop "$gw"; done; }

port() { # port <gw> HTTPS|HTTP|MGMT
  case "$1-$2" in
  mtls-g1-HTTPS) echo $G1_HTTPS ;; mtls-g1-HTTP) echo $G1_HTTP ;; mtls-g1-MGMT) echo $G1_MGMT ;;
  mtls-g2-HTTPS) echo $G2_HTTPS ;; mtls-g2-HTTP) echo $G2_HTTP ;; mtls-g2-MGMT) echo $G2_MGMT ;;
  *) echo "unknown gateway port $1 $2" >&2; return 1 ;;
  esac
}

# mgmt <gw> <path> [curl args...]: call a gateway's management API.
mgmt() {
  local gw=$1 path=$2 user pass
  shift 2
  user=$(kc -n "$NS" get secret "$gw-admin-credentials" -o jsonpath='{.data.username}' | base64 -d)
  pass=$(kc -n "$NS" get secret "$gw-admin-credentials" -o jsonpath='{.data.password}' | base64 -d)
  curl -s -u "$user:$pass" "http://127.0.0.1:$(port "$gw" MGMT)/api/management/v1$path" "$@"
}

# ---------------------------------------------------------------- requests

# encode <fixture|raw:TEXT> <urlpem|b64der|spacepem>: a certificate as a relay header value.
encode() {
  local src=$1 enc=$2
  case "$src" in raw:*) printf '%s' "${src#raw:}"; return ;; esac
  case "$enc" in
  urlpem) jq -sRr @uri <"$PKI/$src.crt" ;;
  b64der) openssl x509 -in "$PKI/$src.crt" -outform der | base64 | tr -d '\n' ;;
  spacepem) tr '\n' ' ' <"$PKI/$src.crt" | sed 's/ *$//' ;;
  esac
}

# call key=value...: sends one request and sets STATUS, BODY and HEADERS.
#   gw=mtls-g1|mtls-g2  host=<vhost>  path=/x  scheme=https|http  method=GET
#   cert=<fixture>  chain=1 (send the fixture's chain)  user=<user:pass>
#   relay=<fixture|raw:TEXT>  enc=urlpem|b64der|spacepem  relayhdr=<header>
#   hdr=<Name: value> (repeatable)  data=<request body>
call() {
  local gw=mtls-g1 host="" path=/ scheme=https method=GET cert="" chain="" user="" data=""
  local relay="" enc=urlpem relayhdr=X-WSO2-CLIENT-CERTIFICATE a url p
  local args extra
  extra=()
  for a in "$@"; do
    case "$a" in
    gw=*) gw=${a#gw=} ;; host=*) host=${a#host=} ;; path=*) path=${a#path=} ;;
    scheme=*) scheme=${a#scheme=} ;; method=*) method=${a#method=} ;; cert=*) cert=${a#cert=} ;;
    chain=*) chain=${a#chain=} ;; user=*) user=${a#user=} ;; relay=*) relay=${a#relay=} ;;
    enc=*) enc=${a#enc=} ;; relayhdr=*) relayhdr=${a#relayhdr=} ;; hdr=*) extra+=(-H "${a#hdr=}") ;;
    data=*) data=${a#data=} ;;
    *) echo "call: unknown argument $a" >&2; return 1 ;;
    esac
  done
  args=(-s -k -X "$method" -o "$WORK/body" -D "$WORK/headers" -w '%{http_code}' --max-time 15)
  if [ "$scheme" = https ]; then
    p=$(port "$gw" HTTPS)
    if [ -n "$host" ]; then
      args+=(--resolve "$host:$p:127.0.0.1")
      url="https://$host:$p$path"
    else
      url="https://127.0.0.1:$p$path"
    fi
  else
    p=$(port "$gw" HTTP)
    url="http://127.0.0.1:$p$path"
    [ -n "$host" ] && args+=(-H "Host: $host")
  fi
  if [ -n "$cert" ]; then
    if [ -n "$chain" ]; then args+=(--cert "$PKI/$cert.chain.crt"); else args+=(--cert "$PKI/$cert.crt"); fi
    args+=(--key "$PKI/$cert.key")
  fi
  [ -n "$relay" ] && args+=(-H "$relayhdr: $(encode "$relay" "$enc")")
  [ -n "$user" ] && args+=(-u "$user")
  [ -n "$data" ] && args+=(--data "$data")
  : >"$WORK/body"
  : >"$WORK/headers"
  STATUS=$(curl "${args[@]}" ${extra[@]+"${extra[@]}"} "$url" 2>/dev/null) || true
  [ -n "$STATUS" ] || STATUS=000
  BODY=$(cat "$WORK/body")
  HEADERS=$(cat "$WORK/headers")
}

# evaluate <want-status> <predicates...>: whether STATUS/BODY/HEADERS satisfy them.
#   has=<substring>  lacks=<substring>  body=<exact>  ctype=<substring>  nohdr=<header>
evaluate() {
  local want=$1 p
  shift
  [ "$STATUS" = "$want" ] || { WHY="status $STATUS, want $want"; return 1; }
  for p in "$@"; do
    case "$p" in
    has=*) case "$BODY" in *"${p#has=}"*) ;; *) WHY="body lacks '${p#has=}'"; return 1 ;; esac ;;
    lacks=*) case "$BODY" in *"${p#lacks=}"*) WHY="body has '${p#lacks=}'"; return 1 ;; esac ;;
    body=*) [ "$BODY" = "${p#body=}" ] || { WHY="body is '$BODY'"; return 1; } ;;
    ctype=*) printf '%s' "$HEADERS" | grep -i '^content-type:' | grep -qi "${p#ctype=}" || { WHY="content-type is not ${p#ctype=}"; return 1; } ;;
    nohdr=*) ! printf '%s' "$HEADERS" | grep -qi "^${p#nohdr=}:" || { WHY="response has header ${p#nohdr=}"; return 1; } ;;
    esac
  done
  return 0
}

# check <id> <description> <status> [predicates...] -- <call args...>
# Retries for CHECK_TIMEOUT seconds; settle does the same for SYNC_TIMEOUT.
check() { _check "$CHECK_TIMEOUT" "$@"; }
settle() { _check "$SYNC_TIMEOUT" "$@"; }
_check() {
  local timeout=$1 id=$2 desc=$3 want=$4 preds deadline
  shift 4
  preds=()
  while [ $# -gt 0 ] && [ "$1" != -- ]; do preds+=("$1"); shift; done
  shift
  deadline=$(($(date +%s) + timeout))
  while :; do
    call "$@"
    WHY=""
    if evaluate "$want" ${preds[@]+"${preds[@]}"}; then
      record PASS "$id" "$desc"
      return 0
    fi
    if [ "$(date +%s)" -ge "$deadline" ]; then
      record FAIL "$id" "$desc" "$WHY; body: $(printf '%s' "$BODY" | head -c 300 | tr '\n' ' ')"
      return 0
    fi
    sleep 2
  done
}

# cert_requested <gw> <sni>: whether the HTTPS listener asks this connection for a
# client certificate (a CertificateRequest with CA names).
cert_requested() {
  echo | openssl s_client -connect "127.0.0.1:$(port "$1" HTTPS)" -servername "$2" 2>/dev/null |
    grep -q 'Acceptable client certificate CA names'
}
check_cert_request() { # check_cert_request <id> <desc> yes|no <gw> <sni>
  local id=$1 desc=$2 want=$3 gw=$4 sni=$5 got deadline
  deadline=$(($(date +%s) + SYNC_TIMEOUT))
  while :; do
    if cert_requested "$gw" "$sni"; then got=yes; else got=no; fi
    [ "$got" = "$want" ] && { record PASS "$id" "$desc"; return 0; }
    [ "$(date +%s)" -ge "$deadline" ] && { record FAIL "$id" "$desc" "certificate requested: $got, want $want"; return 0; }
    sleep 3
  done
}

# ---------------------------------------------------------------- resources

apply() { kc apply -f - >/dev/null; }

# secret <name> <fixture> [with-key]: a Secret holding a fixture as tls.crt (and tls.key).
secret() {
  local args=(--from-file=tls.crt="$PKI/$2.crt")
  [ -n "${3:-}" ] && args+=(--from-file=tls.key="$PKI/$2.key")
  kc -n "$NS" create secret generic "$1" "${args[@]}" --dry-run=client -o yaml | apply
}

# certificate <name> <gw> <secret> [spec-yaml-lines]: a Certificate CR. Extra spec
# lines (usage, role, match, privateKey) are passed already indented by two.
certificate() {
  apply <<EOF
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: $1
  namespace: $NS
  labels: {$GW_LABEL: $2}
spec:
  displayName: E2E $1
  certificate:
    valueFrom: {name: $3, key: tls.crt}
${4:-}
EOF
}

# restapi <name> <gw> <vhost|-> <policies-json> [operations-json] [upstream-json] [extra-spec-yaml]
restapi_yaml() {
  local ops=${5:-'[{"method":"GET","path":"/hello"}]'}
  local up=${6:-"{\"main\":{\"url\":\"http://$ECHO_HOST:8080\"}}"}
  cat <<EOF
---
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: $1
  namespace: $NS
  labels: {$GW_LABEL: $2}
spec:
  displayName: $1
  version: v1.0
  context: /$1
$( [ "$3" = - ] || printf '  vhosts: {main: %s}\n' "$3")
  upstream: $up
  policies: $4
  operations: $ops
${7:-}
EOF
}
restapi() { restapi_yaml "$@" | apply; }

# wait_programmed <kind> <name> [timeout]: Programmed=True at the current generation.
wait_programmed() {
  local kind=$1 name=$2 timeout=${3:-$SYNC_TIMEOUT} deadline st gen obs
  deadline=$(($(date +%s) + timeout))
  while :; do
    st=$(kc -n "$NS" get "$kind" "$name" -o jsonpath='{.status.conditions[?(@.type=="Programmed")].status}' 2>/dev/null || true)
    gen=$(kc -n "$NS" get "$kind" "$name" -o jsonpath='{.metadata.generation}' 2>/dev/null || true)
    obs=$(kc -n "$NS" get "$kind" "$name" -o jsonpath='{.status.conditions[?(@.type=="Programmed")].observedGeneration}' 2>/dev/null || true)
    [ "$st" = True ] && [ "$gen" = "$obs" ] && return 0
    [ "$(date +%s)" -ge "$deadline" ] && return 1
    sleep 2
  done
}
check_programmed() { # check_programmed <id> <desc> <kind> <name>
  if wait_programmed "$3" "$4"; then record PASS "$1" "$2"; else
    record FAIL "$1" "$2" "not Programmed: $(kc -n "$NS" get "$3" "$4" -o jsonpath='{.status.conditions[?(@.type=="Programmed")].message}' 2>&1 | head -c 300)"
  fi
}

# check_rejected <id> <desc> <kind> <name> <message-substring>: Programmed=False with the message.
check_rejected() {
  local id=$1 desc=$2 kind=$3 name=$4 want=$5 deadline msg st
  deadline=$(($(date +%s) + SYNC_TIMEOUT))
  while :; do
    st=$(kc -n "$NS" get "$kind" "$name" -o jsonpath='{.status.conditions[?(@.type=="Programmed")].status}' 2>/dev/null || true)
    msg=$(kc -n "$NS" get "$kind" "$name" -o jsonpath='{.status.conditions[?(@.type=="Programmed")].message}' 2>/dev/null || true)
    case "$st:$msg" in False:*"$want"*) record PASS "$id" "$desc"; return 0 ;; esac
    [ "$(date +%s)" -ge "$deadline" ] && { record FAIL "$id" "$desc" "status $st, message: $(printf '%s' "$msg" | head -c 300)"; return 0; }
    sleep 2
  done
}

# check_admission <id> <desc> <expect: "accepted" or a message substring>  (YAML on stdin)
check_admission() {
  local id=$1 desc=$2 want=$3 out
  out=$(kc apply --dry-run=server -f - 2>&1) || true
  if [ "$want" = accepted ]; then
    case "$out" in *"created (server dry run)"*|*"configured (server dry run)"*|*"unchanged (server dry run)"*) record PASS "$id" "$desc"; return 0 ;; esac
  else
    case "$out" in *"$want"*) record PASS "$id" "$desc"; return 0 ;; esac
  fi
  record FAIL "$id" "$desc" "$(printf '%s' "$out" | tail -c 300)"
}
check_patch_rejected() { # check_patch_rejected <id> <desc> <substring> <kind> <name> <merge-patch>
  local out
  out=$(kc -n "$NS" patch "$4" "$5" --type=merge -p "$6" --dry-run=server 2>&1) || true
  case "$out" in *"$3"*) record PASS "$1" "$2" ;; *) record FAIL "$1" "$2" "$(printf '%s' "$out" | tail -c 300)" ;; esac
}

# check_deletion_blocked <id> <desc> <certificate> <substring>: the Certificate's
# DeletionBlocked condition and a DeletionBlocked Event both carry the gateway's reason.
check_deletion_blocked() {
  local cond events
  cond=$(kc -n "$NS" get "$GWCERT" "$3" -o jsonpath='{.status.conditions[?(@.type=="DeletionBlocked")].message}' 2>/dev/null || true)
  events=$(kc -n "$NS" get events --field-selector "involvedObject.name=$3,reason=DeletionBlocked" -o jsonpath='{.items[*].message}' 2>/dev/null || true)
  case "$cond" in *"$4"*) ;; *) record FAIL "$1" "$2" "condition: $(printf '%s' "$cond" | head -c 300)"; return 0 ;; esac
  case "$events" in *"$4"*) record PASS "$1" "$2" ;; *) record FAIL "$1" "$2" "events: $(printf '%s' "$events" | head -c 300)" ;; esac
}

# absent <kind> <name>...: deletes what an earlier run left in a kept namespace, for
# a case that needs these resources not to exist yet.
absent() { kc -n "$NS" delete "$@" --ignore-not-found --wait=true --timeout=120s >/dev/null 2>&1 || true; }

# wait_gone <kind> <name> [timeout]
wait_gone() {
  local deadline=$(($(date +%s) + ${3:-$SYNC_TIMEOUT}))
  while kc -n "$NS" get "$1" "$2" >/dev/null 2>&1; do
    [ "$(date +%s)" -ge "$deadline" ] && return 1
    sleep 2
  done
}
