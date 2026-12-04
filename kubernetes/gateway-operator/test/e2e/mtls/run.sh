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

# End-to-end suite for mutual TLS through the gateway operator: Certificate CRs of
# every usage and role, every mtls-auth parameter and combination, the gateway's
# system-level settings, and RestApi/Agent upstream tls. See README.md.
#
# Needs a cluster with cert-manager and the operator installed, and kubectl, curl,
# openssl and jq on PATH. Environment:
#   KUBE_CONTEXT                kubectl context (default: current)
#   MTLS_E2E_NAMESPACE          namespace for everything the suite creates (mtls-e2e)
#   GATEWAY_CONTROLLER_IMAGE    gateway-controller image repo:tag (default: operator's)
#   GATEWAY_RUNTIME_IMAGE       gateway-runtime image repo:tag (default: operator's)
#   GATEWAY_IMAGE_PULL_POLICY   pull policy for those images (IfNotPresent)
#   ECHO_IMAGE                  backend image (nginx:1.27-alpine)
#   PHASES                      phases to run (default: all, in order)
#   KEEP_RESOURCES=1            leave everything in place afterwards
set -euo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"

WORK=${MTLS_E2E_WORKDIR:-$(mktemp -d)}
PKI=$WORK/pki
RESULTS=$WORK/results.tsv
mkdir -p "$WORK"
: >"$RESULTS"
PHASES=${PHASES:-setup pool client lifecycle relay upstream admission variant dedicated cleanup}
G1=mtls-g1
G2=mtls-g2
OK_BODY='{"error":"Unauthorized","message":"Authentication failed"}'

cleanup_on_exit() { pf_stop_all; }
trap cleanup_on_exit EXIT

h1() { echo "$1.g1.mtls.test"; } # vhost of an API on G1
h2() { echo "$1.g2.mtls.test"; } # vhost of an API on G2
accept() { echo "[{\"name\":\"mtls-auth\",\"version\":\"v0\",\"params\":$1}]"; }
thumb() { cat "$PKI/$1.sha256.$2"; }

# ===================================================================== setup

gateway_values() { # gateway_values <name> <downstream-yaml> <present-default-identity> <config_toml>
  local img=""
  if [ -n "${GATEWAY_CONTROLLER_IMAGE:-}" ]; then
    img="        image: {repository: ${GATEWAY_CONTROLLER_IMAGE%:*}, tag: \"${GATEWAY_CONTROLLER_IMAGE##*:}\", pullPolicy: ${GATEWAY_IMAGE_PULL_POLICY:-IfNotPresent}}"
  fi
  local rimg=""
  if [ -n "${GATEWAY_RUNTIME_IMAGE:-}" ]; then
    rimg="        image: {repository: ${GATEWAY_RUNTIME_IMAGE%:*}, tag: \"${GATEWAY_RUNTIME_IMAGE##*:}\", pullPolicy: ${GATEWAY_IMAGE_PULL_POLICY:-IfNotPresent}}"
  fi
  apply <<EOF
apiVersion: v1
kind: ConfigMap
metadata: {name: $1-values, namespace: $NS}
data:
  values.yaml: |
    gateway:
      controller:
$img
        encryptionKeys: {enabled: true, secretName: gateway-encryption-keys}
      gatewayRuntime:
$rimg
        service: {type: ClusterIP}
      config:
        router:
          downstream_tls:
$2
          upstream:
            tls:
              present_default_identity: $3
      config_toml: |
$4
EOF
}

setup() {
  section "Setup"
  # A namespace an earlier run kept holds resources that checks expect not to exist yet,
  # and certificates uploaded from that run's PKI, which this run replaces.
  if kc get namespace "$NS" >/dev/null 2>&1; then
    if ! suite_owns_namespace; then
      echo "namespace $NS exists but this suite did not create it (no $SUITE_NS_LABEL_KEY=$SUITE_NS_LABEL_VALUE label)." >&2
      echo "Set MTLS_E2E_NAMESPACE to a namespace that does not exist, or delete $NS yourself." >&2
      exit 1
    fi
    info "removing $NS, left by an earlier run"
    remove_everything
    if kc get namespace "$NS" >/dev/null 2>&1; then
      echo "namespace $NS is still being deleted; run again once it is gone" >&2
      exit 1
    fi
  fi
  kc create -f - >/dev/null <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: $NS
  labels: {$SUITE_NS_LABEL_KEY: $SUITE_NS_LABEL_VALUE}
EOF
  head -c 32 /dev/urandom >"$WORK/aes.bin"
  kc -n "$NS" create secret generic gateway-encryption-keys \
    --from-file=default-aesgcm256-v1.bin="$WORK/aes.bin" --dry-run=client -o yaml | apply
  MTLS_E2E_NAMESPACE=$NS "$HERE/pki.sh" "$PKI" >/dev/null
  info "PKI in $PKI"

  # Backend: 8080 echoes the headers that matter, 8443 is TLS, 9443 requires a client
  # certificate from the gateway identity CA, 10443 serves a certificate for another host.
  kc -n "$NS" create secret generic echo-tls --from-file="$PKI/echo-server.crt" --from-file="$PKI/echo-server.key" \
    --from-file="$PKI/echo-wronghost.crt" --from-file="$PKI/echo-wronghost.key" --from-file="$PKI/gwid-ca.crt" \
    --dry-run=client -o yaml | apply
  kc -n "$NS" apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata: {name: echo-nginx}
data:
  default.conf: |
    server {
      listen 8080;
      location / { default_type text/plain; return 200 "port=plain path=$request_uri xfcc=[$http_x_forwarded_client_cert] relay=[$http_x_wso2_client_certificate] custom=[$http_x_client_cert]\n"; }
    }
    server {
      listen 8443 ssl;
      ssl_certificate /tls/echo-server.crt;
      ssl_certificate_key /tls/echo-server.key;
      location / { default_type text/plain; return 200 "port=tls path=$request_uri\n"; }
    }
    server {
      listen 9443 ssl;
      ssl_certificate /tls/echo-server.crt;
      ssl_certificate_key /tls/echo-server.key;
      ssl_client_certificate /tls/gwid-ca.crt;
      ssl_verify_client on;
      location / { default_type text/plain; return 200 "port=mtls verify=$ssl_client_verify client=$ssl_client_s_dn path=$request_uri\n"; }
    }
    server {
      listen 10443 ssl;
      ssl_certificate /tls/echo-wronghost.crt;
      ssl_certificate_key /tls/echo-wronghost.key;
      location / { default_type text/plain; return 200 "port=wronghost path=$request_uri\n"; }
    }
EOF
  kc -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: apps/v1
kind: Deployment
metadata: {name: echo}
spec:
  replicas: 1
  selector: {matchLabels: {app: echo}}
  template:
    metadata: {labels: {app: echo}}
    spec:
      containers:
        - name: nginx
          image: ${ECHO_IMAGE:-nginx:1.27-alpine}
          volumeMounts:
            - {name: conf, mountPath: /etc/nginx/conf.d}
            - {name: tls, mountPath: /tls, readOnly: true}
      volumes:
        - {name: conf, configMap: {name: echo-nginx}}
        - {name: tls, secret: {secretName: echo-tls}}
---
apiVersion: v1
kind: Service
metadata: {name: echo}
spec:
  selector: {app: echo}
  ports: [{name: http, port: 8080}, {name: tls, port: 8443}, {name: mtls, port: 9443}, {name: wronghost, port: 10443}]
EOF

  # G1 runs the gateway defaults. G2 asks every connection for a certificate, takes the
  # relayed certificate from X-Client-Cert on any connection, and presents no default identity.
  gateway_values $G1 "            client_certificate_request: mtls_hostnames" true "        # defaults"
  gateway_values $G2 "            client_certificate_request: all_connections" false \
    "        [router.downstream_tls.client_certificate_header]
        name = \"X-Client-Cert\"
        trust_any = true"
  local gw
  for gw in $G1 $G2; do
    apply <<EOF
apiVersion: gateway.api-platform.wso2.com/v1
kind: APIGateway
metadata: {name: $gw, namespace: $NS}
spec:
  apiSelector:
    scope: LabelSelector
    matchLabels: {$GW_LABEL: $gw}
  configRef: {name: $gw-values}
EOF
  done
  kc -n "$NS" rollout status deploy/echo --timeout=300s >/dev/null
  for gw in $G1 $G2; do
    kc -n "$NS" wait "apigateway/$gw" --for=condition=Programmed --timeout=900s >/dev/null
    kc -n "$NS" rollout status "deploy/$(gwobj $gw deploy controller)" --timeout=300s >/dev/null
    kc -n "$NS" rollout status "deploy/$(gwobj $gw deploy gateway-runtime)" --timeout=300s >/dev/null
    pf_start $gw
  done
  info "gateways $G1 and $G2 are up"

  # Fixture Secrets: pem-<fixture> holds tls.crt, and tls.key for identities.
  local f
  for f in ca-a ca-b ca-c ca-lookalike ca-a-int ca-a-bundle self-a edge-lb-ca corp-ca uri-relay-ca backend-ca wrong-ca; do
    secret "pem-$f" "$f"
  done
  for f in gw-identity-v1 gw-default-identity; do secret "pem-$f" "$f" with-key; done
}

# ===================================================================== pool

pool() {
  section "Pool: Certificate CRs become gateway pool entries"
  certificate partner-a $G1 pem-ca-a "  usage: downstream"
  certificate partner-b $G1 pem-ca-b "  usage: downstream
  role: client"
  certificate partner-a-alias $G1 pem-ca-a "  usage: downstream"
  certificate lookalike $G1 pem-ca-lookalike "  usage: downstream"
  certificate self-a $G1 pem-self-a "  usage: downstream"
  local c
  for c in partner-a partner-b partner-a-alias lookalike self-a; do
    check_programmed "P-$c" "Certificate $c uploaded" "$GWCERT" "$c"
  done
  local pool
  pool=$(mgmt $G1 /certificates)
  pool_entry() { # pool_entry <id> <name> <jq-condition> <desc>
    if printf '%s' "$pool" | jq -e --arg n "$2" ".certificates[] | select(.name==\$n) | $3" >/dev/null; then
      record PASS "$1" "$4"
    else
      record FAIL "$1" "$4" "$(printf '%s' "$pool" | jq -c --arg n "$2" '.certificates[] | select(.name==$n)')"
    fi
  }
  pool_entry P-name-1 partner-a '.usage=="downstream" and .role=="client"' "partner-a: named after metadata.name, downstream, gateway default role client"
  pool_entry P-name-2 partner-b '.usage=="downstream" and .role=="client"' "partner-b: explicit role client"
  pool_entry P-name-4 self-a '.isLeaf==true' "self-a: a leaf certificate pooled as its own authority"
  pool_entry P-name-5 lookalike '.usage=="downstream"' "lookalike: same DN as partner-a, separate entry"
  if printf '%s' "$pool" | jq -e '[.certificates[].name] | index("E2E partner-a") == null' >/dev/null; then
    record PASS P-name-6 "displayName is not used as the gateway name"
  else
    record FAIL P-name-6 "displayName is not used as the gateway name" "found a pool entry named after displayName"
  fi
}

# ===================================================================== client matrix

client() {
  section "Client matrix: every accept form, narrowing, anchor and response parameter"
  # JSON with embedded thumbprints is assembled outside "$(...)": bash 3.2 mis-parses
  # escaped quotes inside a command substitution.
  local p_thumb p_thumbhex p_matchthumb p_nofwd
  p_thumb='{"accept":[{"ca":"partner-a","thumbprints":["'"$(thumb client-valid colon)"'","'"$(thumb client-renewed prefixed)"'"]}]}'
  p_thumbhex='{"accept":[{"ca":"partner-a","thumbprints":["'"$(thumb client-valid hex)"'"]}]}'
  p_matchthumb='{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:payments"]},"thumbprints":["'"$(thumb client-renewed hex)"'"]}]}'
  p_nofwd='{"accept":[{"ca":"partner-a"}],"forwardCertificate":false}'
  {
    restapi_yaml uri $G1 "$(h1 uri)" "$(accept '{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:payments"]}}]}')"
    restapi_yaml dns $G1 "$(h1 dns)" "$(accept '{"accept":[{"ca":"partner-a","match":{"dnsSANs":["api.partner-a.test"]}}]}')"
    restapi_yaml uridns $G1 "$(h1 uridns)" "$(accept '{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:payments"],"dnsSANs":["client.partner-a.test"]}}]}')"
    restapi_yaml thumb $G1 "$(h1 thumb)" "$(accept "$p_thumb")"
    restapi_yaml thumbhex $G1 "$(h1 thumbhex)" "$(accept "$p_thumbhex")"
    restapi_yaml matchthumb $G1 "$(h1 matchthumb)" "$(accept "$p_matchthumb")"
    restapi_yaml multi $G1 "$(h1 multi)" "$(accept '{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:nothing"]}},{"ca":"partner-b"}]}')"
    restapi_yaml dup $G1 "$(h1 dup)" "$(accept '{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:nothing"]}},{"ca":"partner-a"}]}')"
    restapi_yaml alias $G1 "$(h1 alias)" "$(accept '{"accept":[{"ca":"partner-a-alias"}]}')"
    restapi_yaml inherit $G1 "$(h1 inherit)" '[{"name":"mtls-auth","version":"v0"}]'
    restapi_yaml root $G1 "$(h1 root)" "$(accept '{"accept":[{"ca":"partner-a"}]}')"
    restapi_yaml self $G1 "$(h1 self)" "$(accept '{"accept":[{"ca":"self-a"}]}')"
    restapi_yaml nofwd $G1 "$(h1 nofwd)" "$(accept "$p_nofwd")"
    restapi_yaml plain $G1 "$(h1 plain)" "$(accept '{"accept":[{"ca":"partner-a"}],"errorMessageFormat":"plain","errorMessage":"Client certificate required","onFailureStatusCode":403}')"
    restapi_yaml minimal $G1 "$(h1 minimal)" "$(accept '{"accept":[{"ca":"partner-a"}],"errorMessageFormat":"minimal"}')"
    restapi_yaml jsoncustom $G1 "$(h1 jsoncustom)" "$(accept '{"accept":[{"ca":"partner-a"}],"errorMessageFormat":"json","errorMessage":"Partner certificate missing","onFailureStatusCode":495}')"
    restapi_yaml op $G1 "$(h1 op)" '[]' \
      '[{"method":"GET","path":"/open"},{"method":"GET","path":"/protected","policies":[{"name":"mtls-auth","version":"v0","params":{"accept":[{"ca":"partner-a"}]}}]}]'
    restapi_yaml both $G1 "$(h1 both)" '[{"name":"mtls-auth","version":"v0","params":{"accept":[{"ca":"partner-a"}]}},{"name":"basic-auth","version":"v1","params":{"username":"e2e","password":"e2e-pass"}}]'
    restapi_yaml public $G1 "$(h1 public)" '[]'
    restapi_yaml relayapi $G1 "$(h1 relayapi)" "$(accept '{"accept":[{"ca":"partner-a"}]}')"
  } | apply
  local a
  for a in uri dns uridns thumb thumbhex matchthumb multi dup alias inherit root self nofwd plain minimal jsoncustom op both public relayapi; do
    check_programmed "B-dep-$a" "RestApi $a deployed" restapi "$a"
  done

  info "-- accept one authority narrowed by URI SAN"
  settle B-uri-01 "no client certificate -> 401" 401 -- host="$(h1 uri)" path=/uri/hello
  local row
  for row in "02 client-valid 200" "03 client-extra-sans 200" "04 client-multi-san 401" "05 client-no-san 401" \
    "06 client-renewed 200" "07 client-wrong-ca 401" "08 client-same-cn-ca-b 401" "09 client-lookalike 401" \
    "10 self-b 401" "11 client-expired 401" "12 client-not-yet-valid 401" "13 client-serverauth-only 401" \
    "14 client-via-int 401"; do
    set -- $row
    check "B-uri-$1" "$2 -> $3" "$3" -- host="$(h1 uri)" path=/uri/hello cert="$2"
  done
  check B-uri-15 "client-via-int with its chain -> 401 (SAN does not match)" 401 -- host="$(h1 uri)" path=/uri/hello cert=client-via-int chain=1

  info "-- uniform rejection body, and what an accepted certificate tells the backend"
  for row in "01 -" "02 client-wrong-ca" "03 client-no-san" "04 client-expired"; do
    set -- $row
    local c=""; [ "$2" != - ] && c=$2
    check "B-body-$1" "rejection ($2): 401, JSON body, no WWW-Authenticate" 401 "body=$OK_BODY" ctype=application/json nohdr=WWW-Authenticate -- host="$(h1 uri)" path=/uri/hello ${c:+cert=$c}
  done
  check B-fwd-01 "accepted: backend XFCC carries Subject, URI SAN and Cert" 200 has=Subject= has=URI=urn:partner-a:payments has=Cert= has=CN=client-valid -- host="$(h1 uri)" path=/uri/hello cert=client-valid

  info "-- DNS SAN, URI+DNS SAN, thumbprints"
  settle B-dns-01 "dnsSANs: client-dns-only -> 200" 200 -- host="$(h1 dns)" path=/dns/hello cert=client-dns-only
  check B-dns-02 "dnsSANs: client-valid (other DNS SAN) -> 401" 401 -- host="$(h1 dns)" path=/dns/hello cert=client-valid
  check B-dns-03 "dnsSANs: client-no-san -> 401" 401 -- host="$(h1 dns)" path=/dns/hello cert=client-no-san
  settle B-ud-01 "uriSANs+dnsSANs: client-valid (both match) -> 200" 200 -- host="$(h1 uridns)" path=/uridns/hello cert=client-valid
  check B-ud-02 "uriSANs+dnsSANs: client-extra-sans (URI only) -> 401" 401 -- host="$(h1 uridns)" path=/uridns/hello cert=client-extra-sans
  check B-ud-03 "uriSANs+dnsSANs: client-dns-only (DNS only) -> 401" 401 -- host="$(h1 uridns)" path=/uridns/hello cert=client-dns-only
  settle B-tp-01 "thumbprints (colon upper-case): client-valid -> 200" 200 -- host="$(h1 thumb)" path=/thumb/hello cert=client-valid
  check B-tp-02 "thumbprints (sha256: prefix): client-renewed -> 200" 200 -- host="$(h1 thumb)" path=/thumb/hello cert=client-renewed
  check B-tp-03 "thumbprints: unlisted client-no-san -> 401" 401 -- host="$(h1 thumb)" path=/thumb/hello cert=client-no-san
  check B-tp-04 "thumbprints: no certificate -> 401" 401 -- host="$(h1 thumb)" path=/thumb/hello
  settle B-tph-01 "thumbprints (bare hex): client-valid -> 200" 200 -- host="$(h1 thumbhex)" path=/thumbhex/hello cert=client-valid
  check B-tph-02 "thumbprints (bare hex): client-renewed -> 401" 401 -- host="$(h1 thumbhex)" path=/thumbhex/hello cert=client-renewed
  settle B-mt-01 "match + thumbprints: client-renewed (both) -> 200" 200 -- host="$(h1 matchthumb)" path=/matchthumb/hello cert=client-renewed
  check B-mt-02 "match + thumbprints: client-valid (thumbprint not listed) -> 401" 401 -- host="$(h1 matchthumb)" path=/matchthumb/hello cert=client-valid
  check B-mt-03 "match + thumbprints: client-multi-san -> 401" 401 -- host="$(h1 matchthumb)" path=/matchthumb/hello cert=client-multi-san

  info "-- several entries, a repeated authority, an alias, an inherited pool"
  settle B-multi-01 "second entry matches: client-wrong-ca -> 200" 200 -- host="$(h1 multi)" path=/multi/hello cert=client-wrong-ca
  check B-multi-02 "no entry matches: client-valid -> 401" 401 -- host="$(h1 multi)" path=/multi/hello cert=client-valid
  settle B-dup-01 "same authority listed twice: client-valid -> 200" 200 -- host="$(h1 dup)" path=/dup/hello cert=client-valid
  settle B-alias-01 "authority pooled under a second name: client-valid -> 200" 200 -- host="$(h1 alias)" path=/alias/hello cert=client-valid
  check B-alias-02 "alias: client-wrong-ca -> 401" 401 -- host="$(h1 alias)" path=/alias/hello cert=client-wrong-ca
  settle B-inh-01 "accept omitted: client-valid -> 200" 200 -- host="$(h1 inherit)" path=/inherit/hello cert=client-valid
  check B-inh-02 "accept omitted: client-wrong-ca (partner-b pooled) -> 200" 200 -- host="$(h1 inherit)" path=/inherit/hello cert=client-wrong-ca
  check B-inh-03 "accept omitted: client-lookalike (lookalike pooled) -> 200" 200 -- host="$(h1 inherit)" path=/inherit/hello cert=client-lookalike
  check B-inh-04 "accept omitted: self-a (pooled as itself) -> 200" 200 -- host="$(h1 inherit)" path=/inherit/hello cert=self-a
  check B-inh-05 "accept omitted: no certificate -> 401" 401 -- host="$(h1 inherit)" path=/inherit/hello
  check B-inh-06 "accept omitted: client-expired -> 401" 401 -- host="$(h1 inherit)" path=/inherit/hello cert=client-expired
  check B-inh-07 "accept omitted: client-c (authority not pooled) -> 401" 401 -- host="$(h1 inherit)" path=/inherit/hello cert=client-c

  info "-- what an entry anchors: root, root+intermediate bundle, intermediate, self-signed leaf"
  settle B-root-01 "root entry: client-valid -> 200" 200 -- host="$(h1 root)" path=/root/hello cert=client-valid
  check B-root-02 "root entry: client-via-int without its chain -> 401" 401 -- host="$(h1 root)" path=/root/hello cert=client-via-int
  check B-root-03 "root entry: client-via-int with its chain -> 200" 200 -- host="$(h1 root)" path=/root/hello cert=client-via-int chain=1
  check B-root-04 "root entry: client-via-int2 with its chain -> 200" 200 -- host="$(h1 root)" path=/root/hello cert=client-via-int2 chain=1
  check B-root-05 "root entry: client-wrong-ca -> 401" 401 -- host="$(h1 root)" path=/root/hello cert=client-wrong-ca

  # Every certificate in the pool helps build chains, so the intermediate entries are
  # added only after the root-only checks above.
  certificate anchor-bundle $G1 pem-ca-a-bundle "  usage: downstream"
  certificate anchor-int $G1 pem-ca-a-int "  usage: downstream"
  check_programmed B-anc-01 "Certificate anchor-bundle (root + intermediate) uploaded" "$GWCERT" anchor-bundle
  check_programmed B-anc-02 "Certificate anchor-int (intermediate only) uploaded" "$GWCERT" anchor-int
  if mgmt $G1 /certificates | jq -e '.certificates[] | select(.name=="anchor-bundle") | .count==2' >/dev/null; then
    record PASS B-anc-03 "anchor-bundle: a two-certificate bundle is one pool entry"
  else record FAIL B-anc-03 "anchor-bundle: a two-certificate bundle is one pool entry" "count is not 2"; fi
  {
    restapi_yaml bundle $G1 "$(h1 bundle)" "$(accept '{"accept":[{"ca":"anchor-bundle"}]}')"
    restapi_yaml int $G1 "$(h1 int)" "$(accept '{"accept":[{"ca":"anchor-int"}]}')"
  } | apply
  check_programmed B-dep-bundle "RestApi bundle deployed" restapi bundle
  check_programmed B-dep-int "RestApi int deployed" restapi int
  settle B-root-06 "root entry, intermediate now pooled by another entry: client-via-int without chain -> 200" 200 -- host="$(h1 root)" path=/root/hello cert=client-via-int
  settle B-bun-01 "root+intermediate bundle: client-via-int without chain -> 200" 200 -- host="$(h1 bundle)" path=/bundle/hello cert=client-via-int
  check B-bun-02 "bundle: client-via-int with chain -> 200" 200 -- host="$(h1 bundle)" path=/bundle/hello cert=client-via-int chain=1
  check B-bun-03 "bundle: client-via-int2 without chain -> 401" 401 -- host="$(h1 bundle)" path=/bundle/hello cert=client-via-int2
  check B-bun-04 "bundle: client-via-int2 with chain -> 200" 200 -- host="$(h1 bundle)" path=/bundle/hello cert=client-via-int2 chain=1
  settle B-int-01 "intermediate entry: client-via-int -> 200" 200 -- host="$(h1 int)" path=/int/hello cert=client-via-int
  check B-int-02 "intermediate entry: client-via-int with chain -> 200" 200 -- host="$(h1 int)" path=/int/hello cert=client-via-int chain=1
  check B-int-03 "intermediate entry: client-via-int2 with chain -> 401" 401 -- host="$(h1 int)" path=/int/hello cert=client-via-int2 chain=1
  check B-int-04 "intermediate entry: client-valid (signed by the root) -> 401" 401 -- host="$(h1 int)" path=/int/hello cert=client-valid
  settle B-self-01 "self-signed entry: self-a -> 200" 200 -- host="$(h1 self)" path=/self/hello cert=self-a
  check B-self-02 "self-signed entry: self-b -> 401" 401 -- host="$(h1 self)" path=/self/hello cert=self-b
  check B-self-03 "self-signed entry: self-a-renewed (same DN, new key) -> 401" 401 -- host="$(h1 self)" path=/self/hello cert=self-a-renewed

  info "-- forwardCertificate, onFailureStatusCode, errorMessageFormat, errorMessage"
  settle B-nofwd-01 "forwardCertificate false: client-valid -> 200, backend gets no XFCC" 200 'has=xfcc=[]' -- host="$(h1 nofwd)" path=/nofwd/hello cert=client-valid
  check B-nofwd-02 "forwardCertificate false: client-wrong-ca -> 401" 401 -- host="$(h1 nofwd)" path=/nofwd/hello cert=client-wrong-ca
  settle B-fmt-01 "plain + 403 + errorMessage: text body" 403 "body=Client certificate required" ctype=text/plain -- host="$(h1 plain)" path=/plain/hello
  settle B-fmt-02 "minimal: body Unauthorized" 401 body=Unauthorized -- host="$(h1 minimal)" path=/minimal/hello
  settle B-fmt-03 "json + 495 + errorMessage" 495 'body={"error":"Unauthorized","message":"Partner certificate missing"}' ctype=application/json -- host="$(h1 jsoncustom)" path=/jsoncustom/hello
  check B-fmt-04 "custom failure params: accepted certificate still -> 200" 200 -- host="$(h1 jsoncustom)" path=/jsoncustom/hello cert=client-valid

  info "-- attachment: one operation, together with basic-auth"
  settle B-op-01 "operation-level: /open without certificate -> 200" 200 -- host="$(h1 op)" path=/op/open
  check B-op-02 "operation-level: /open with certificate -> no XFCC" 200 'has=xfcc=[]' -- host="$(h1 op)" path=/op/open cert=client-valid
  check B-op-03 "operation-level: /protected without certificate -> 401" 401 -- host="$(h1 op)" path=/op/protected
  check B-op-04 "operation-level: /protected with certificate -> 200 + XFCC" 200 has=CN=client-valid -- host="$(h1 op)" path=/op/protected cert=client-valid
  settle B-both-01 "mtls-auth + basic-auth: certificate and password -> 200" 200 -- host="$(h1 both)" path=/both/hello cert=client-valid user=e2e:e2e-pass
  check B-both-02 "mtls-auth + basic-auth: certificate only -> 401" 401 -- host="$(h1 both)" path=/both/hello cert=client-valid
  check B-both-03 "mtls-auth + basic-auth: password only -> 401" 401 -- host="$(h1 both)" path=/both/hello user=e2e:e2e-pass
  check B-both-04 "mtls-auth + basic-auth: neither -> 401" 401 -- host="$(h1 both)" path=/both/hello

  info "-- forged headers and APIs without the policy"
  local forged='X-Forwarded-Client-Cert: By=spiffe://x;Subject="CN=forged"'
  settle B-pub-01 "public API over HTTPS with a certificate and forged XFCC -> no XFCC" 200 'has=xfcc=[]' -- host="$(h1 public)" path=/public/hello cert=client-valid "hdr=$forged"
  check B-pub-02 "public API over HTTP with forged XFCC -> no XFCC" 200 'has=xfcc=[]' -- scheme=http host="$(h1 public)" path=/public/hello "hdr=$forged"
  check B-forge-01 "mtls API: forged XFCC never reaches the backend" 200 lacks=CN=forged has=CN=client-valid -- host="$(h1 uri)" path=/uri/hello cert=client-valid "hdr=$forged"
  settle B-norelay-01 "no relay entry: client-valid + relayed client-wrong-ca -> 200, header dropped" 200 has=CN=client-valid 'has=relay=[]' -- host="$(h1 relayapi)" path=/relayapi/hello cert=client-valid relay=client-wrong-ca
  check B-norelay-02 "no relay entry: relayed client-valid without a certificate -> 401" 401 -- host="$(h1 relayapi)" path=/relayapi/hello relay=client-valid

  info "-- which connections are asked for a certificate (mtls_hostnames)"
  check_cert_request B-req-01 "host of an API without mtls-auth: not asked" no $G1 "$(h1 public)"
  check_cert_request B-req-02 "host of an mtls-auth API: asked" yes $G1 "$(h1 uri)"
}

# ===================================================================== lifecycle

lifecycle() {
  section "Lifecycle: pool and accept-list changes made through CRs"
  certificate partner-c $G1 pem-ca-c "  usage: downstream"
  check_programmed C-01 "new authority partner-c uploaded" "$GWCERT" partner-c
  settle C-02 "inheriting API follows the pool: client-c -> 200" 200 -- host="$(h1 inherit)" path=/inherit/hello cert=client-c
  check C-03 "API naming other authorities: client-c still -> 401" 401 -- host="$(h1 uri)" path=/uri/hello cert=client-c
  kc -n "$NS" delete "$GWCERT" partner-c --wait=false >/dev/null
  if wait_gone "$GWCERT" partner-c; then record PASS C-04 "authority used only by inheriting APIs can be deleted"; else
    record FAIL C-04 "authority used only by inheriting APIs can be deleted" "still present"; fi
  settle C-05 "inheriting API stops accepting it: client-c -> 401" 401 -- host="$(h1 inherit)" path=/inherit/hello cert=client-c

  restapi narrow $G1 "$(h1 narrow)" "$(accept '{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:payments","urn:partner-a:first"]}}]}')"
  settle C-06 "uriSANs [payments, first]: client-multi-san -> 200" 200 -- host="$(h1 narrow)" path=/narrow/hello cert=client-multi-san
  restapi narrow $G1 "$(h1 narrow)" "$(accept '{"accept":[{"ca":"partner-a","match":{"uriSANs":["urn:partner-a:payments"]}}]}')"
  settle C-07 "SAN removed by kubectl apply: client-multi-san -> 401" 401 -- host="$(h1 narrow)" path=/narrow/hello cert=client-multi-san
  check C-08 "remaining SAN: client-valid -> 200" 200 -- host="$(h1 narrow)" path=/narrow/hello cert=client-valid

  restapi partners $G1 "$(h1 partners)" "$(accept '{"accept":[{"ca":"partner-a"},{"ca":"partner-b"}]}')"
  settle C-09 "two partners: client-wrong-ca -> 200" 200 -- host="$(h1 partners)" path=/partners/hello cert=client-wrong-ca
  restapi partners $G1 "$(h1 partners)" "$(accept '{"accept":[{"ca":"partner-a"}]}')"
  settle C-10 "partner-b removed from accept: client-wrong-ca -> 401" 401 -- host="$(h1 partners)" path=/partners/hello cert=client-wrong-ca
  check C-11 "partner-a untouched: client-valid -> 200" 200 -- host="$(h1 partners)" path=/partners/hello cert=client-valid

  local p_both p_new
  p_both='{"accept":[{"ca":"partner-a","thumbprints":["'"$(thumb client-valid hex)"'","'"$(thumb client-renewed hex)"'"]}]}'
  p_new='{"accept":[{"ca":"partner-a","thumbprints":["'"$(thumb client-renewed hex)"'"]}]}'
  restapi cutover $G1 "$(h1 cutover)" "$(accept "$p_both")"
  settle C-12 "thumbprint cut-over, old and new listed: client-valid -> 200" 200 -- host="$(h1 cutover)" path=/cutover/hello cert=client-valid
  check C-13 "old and new listed: client-renewed -> 200" 200 -- host="$(h1 cutover)" path=/cutover/hello cert=client-renewed
  restapi cutover $G1 "$(h1 cutover)" "$(accept "$p_new")"
  settle C-14 "old thumbprint dropped: client-valid -> 401" 401 -- host="$(h1 cutover)" path=/cutover/hello cert=client-valid
  check C-15 "new thumbprint kept: client-renewed -> 200" 200 -- host="$(h1 cutover)" path=/cutover/hello cert=client-renewed

  # partner-b is still named by the multi API's accept list.
  kc -n "$NS" delete "$GWCERT" partner-b --wait=false >/dev/null
  sleep 20
  if kc -n "$NS" get "$GWCERT" partner-b -o jsonpath='{.metadata.deletionTimestamp}' 2>/dev/null | grep -q . &&
    mgmt $G1 /certificates | jq -e '[.certificates[].name] | index("partner-b") != null' >/dev/null; then
    record PASS C-16 "authority named in an accept list: Certificate stays Terminating, gateway keeps it"
  else
    record FAIL C-16 "authority named in an accept list: Certificate stays Terminating, gateway keeps it" "deleted while referenced"
  fi
  check_deletion_blocked C-16a "the Certificate says which API holds it (DeletionBlocked condition and Event)" partner-b "referenced by API 'multi'"
  kc -n "$NS" delete restapi multi >/dev/null
  # Blocked for over 20 s, its backoff is past 15 s: only the API's removal retries it this fast.
  if wait_gone "$GWCERT" partner-b 15; then record PASS C-17 "Certificate deleted within seconds once no API names it"; else
    record FAIL C-17 "Certificate deleted within seconds once no API names it" "still present after 15s"; fi

  # A RestApi that reaches the gateway before the Certificate it names.
  absent restapi race
  absent "$GWCERT" race-ca
  restapi race $G1 "$(h1 race)" "$(accept '{"accept":[{"ca":"race-ca"}]}')"
  check_rejected C-18 "RestApi naming a Certificate that is not uploaded yet is rejected" restapi race "no client-CA authority named race-ca"
  certificate race-ca $G1 pem-ca-a "  usage: downstream"
  check_programmed C-19 "the Certificate is uploaded afterwards" "$GWCERT" race-ca
  check_programmed C-20 "the RestApi is deployed once its Certificate exists, without being edited" restapi race

  # A client authority whose Secret changes after upload. The gateway can't replace it,
  # so the Certificate reports the change and the gateway keeps the first upload.
  absent restapi swap
  absent "$GWCERT" swap-ca
  secret pem-swap-ca ca-a
  certificate swap-ca $G1 pem-swap-ca "  usage: downstream"
  restapi swap $G1 "$(h1 swap)" "$(accept '{"accept":[{"ca":"swap-ca"}]}')"
  check_programmed C-21 "client authority swap-ca uploaded" "$GWCERT" swap-ca
  local uploaded
  uploaded=$(kc -n "$NS" get "$GWCERT" swap-ca -o jsonpath='{.status.uploadedSHA256}')
  settle C-22 "swap-ca holds partner A's authority: client-valid -> 200" 200 -- host="$(h1 swap)" path=/swap/hello cert=client-valid
  secret pem-swap-ca ca-b
  check_rejected C-23 "its Secret changed to partner B's authority: Programmed False" "$GWCERT" swap-ca "changed after it was uploaded"
  local now
  now=$(kc -n "$NS" get "$GWCERT" swap-ca -o jsonpath='{.status.uploadedSHA256}')
  case "$uploaded" in sha256:?*) ;; *) uploaded="" ;; esac
  if [ -n "$uploaded" ] && [ "$now" = "$uploaded" ]; then
    record PASS C-23a "status.uploadedSHA256 still records the first upload"
  else record FAIL C-23a "status.uploadedSHA256 still records the first upload" "after upload '$uploaded', after the change '$now'"; fi
  check C-24 "the gateway keeps the first upload: client-valid -> 200" 200 -- host="$(h1 swap)" path=/swap/hello cert=client-valid
  check C-25 "the changed Secret is not trusted: client-wrong-ca -> 401" 401 -- host="$(h1 swap)" path=/swap/hello cert=client-wrong-ca
  secret pem-swap-ca ca-a
  check_programmed C-26 "restoring the Secret makes it Programmed again" "$GWCERT" swap-ca
  kc -n "$NS" delete restapi swap >/dev/null
  kc -n "$NS" delete "$GWCERT" swap-ca --timeout=120s >/dev/null || true
}

# ===================================================================== relay

relay() {
  section "Relay: certificates relayed in a header by a front proxy"
  certificate edge-lb $G1 pem-edge-lb-ca "  usage: downstream
  role: relay"
  certificate corp-dns $G1 pem-corp-ca "  usage: downstream
  role: relay
  match: {dnsSANs: [lb.corp.test]}"
  certificate uri-relay $G1 pem-uri-relay-ca "  usage: downstream
  role: relay
  match: {uriSANs: [\"urn:edge:uri-lb\"]}"
  local c
  for c in edge-lb corp-dns uri-relay; do check_programmed "D-$c" "relay entry $c uploaded" "$GWCERT" "$c"; done
  if mgmt $G1 /certificates | jq -e '.certificates[] | select(.name=="corp-dns") | .role=="relay" and .match.dnsSANs==["lb.corp.test"]' >/dev/null &&
    mgmt $G1 /certificates | jq -e '.certificates[] | select(.name=="uri-relay") | .match.uriSANs==["urn:edge:uri-lb"]' >/dev/null; then
    record PASS D-pool "relay entries carry role relay and their match on the gateway"
  else
    record FAIL D-pool "relay entries carry role relay and their match on the gateway" "$(mgmt $G1 /certificates | jq -c '[.certificates[] | select(.role=="relay")]')"
  fi
  settle D-01 "relay entry: relayed header is believed from the relay" 200 has=CN=client-valid -- host="$(h1 relayapi)" path=/relayapi/hello cert=edge-lb relay=client-valid
  check D-02 "inherited pool excludes relay entries: edge-lb itself -> 401" 401 -- host="$(h1 inherit)" path=/inherit/hello cert=edge-lb
  restapi acceptrelay $G1 "$(h1 acceptrelay)" "$(accept '{"accept":[{"ca":"edge-lb"}]}')"
  check_rejected D-03 "accept naming a relay entry is rejected" restapi acceptrelay "is a relay (front proxy) entry and cannot be accepted as a client"
  kc -n "$NS" delete restapi acceptrelay >/dev/null

  local H; H=$(h1 relayapi)
  check D-10 "no certificate + relayed client-valid -> 401" 401 -- host="$H" path=/relayapi/hello relay=client-valid
  check D-11 "client-expired + relayed client-valid -> 401" 401 -- host="$H" path=/relayapi/hello cert=client-expired relay=client-valid
  check D-12 "client-valid (not a relay) + relayed client-wrong-ca -> 200 as itself" 200 has=CN=client-valid 'has=relay=[]' -- host="$H" path=/relayapi/hello cert=client-valid relay=client-wrong-ca
  check D-13 "client-wrong-ca + relayed client-valid -> 401" 401 -- host="$H" path=/relayapi/hello cert=client-wrong-ca relay=client-valid
  check D-14 "edge-lb + client-valid as URL-encoded PEM -> 200, backend XFCC names the client" 200 has=CN=client-valid lacks=CN=edge-lb 'has=relay=[]' -- host="$H" path=/relayapi/hello cert=edge-lb relay=client-valid enc=urlpem
  check D-15 "edge-lb + client-valid as base64 DER -> 200" 200 has=CN=client-valid -- host="$H" path=/relayapi/hello cert=edge-lb relay=client-valid enc=b64der
  check D-16 "edge-lb + client-valid as PEM with spaces for line breaks -> 200" 200 has=CN=client-valid -- host="$H" path=/relayapi/hello cert=edge-lb relay=client-valid enc=spacepem
  check D-17 "edge-lb + relayed client-wrong-ca -> 401" 401 -- host="$H" path=/relayapi/hello cert=edge-lb relay=client-wrong-ca
  check D-18 "edge-lb + relayed client-expired -> 401" 401 -- host="$H" path=/relayapi/hello cert=edge-lb relay=client-expired
  check D-19 "edge-lb + relayed self-b -> 401" 401 -- host="$H" path=/relayapi/hello cert=edge-lb relay=self-b
  check D-20 "edge-lb + a header that is not a certificate -> 401, uniform body" 401 "body=$OK_BODY" -- host="$H" path=/relayapi/hello cert=edge-lb relay=raw:this-is-not-a-certificate
  check D-21 "edge-lb without a header -> 401" 401 -- host="$H" path=/relayapi/hello cert=edge-lb
  check D-22 "relay narrowed by dnsSANs: corp-lb (lb.corp.test) -> 200" 200 has=CN=client-valid -- host="$H" path=/relayapi/hello cert=corp-lb relay=client-valid
  check D-23 "relay narrowed by dnsSANs: corp-other -> 401" 401 -- host="$H" path=/relayapi/hello cert=corp-other relay=client-valid
  check D-24 "relay narrowed by uriSANs: uri-lb -> 200" 200 has=CN=client-valid -- host="$H" path=/relayapi/hello cert=uri-lb relay=client-valid
  check D-25 "relay narrowed by uriSANs: uri-other -> 401" 401 -- host="$H" path=/relayapi/hello cert=uri-other relay=client-valid
  check D-26 "forwardCertificate false via the relay: backend gets neither header" 200 'has=xfcc=[]' 'has=relay=[]' -- host="$(h1 nofwd)" path=/nofwd/hello cert=edge-lb relay=client-valid
  check D-27 "public API via the relay: header dropped" 200 'has=relay=[]' 'has=xfcc=[]' -- host="$(h1 public)" path=/public/hello cert=edge-lb relay=client-valid
  check D-28 "public API, header without a certificate: header dropped" 200 'has=relay=[]' -- host="$(h1 public)" path=/public/hello relay=client-valid
  check_cert_request D-29 "a relay entry exists: every connection is asked" yes $G1 "$(h1 public)"

  certificate edge-lb-client $G1 pem-edge-lb-ca "  usage: downstream"
  restapi lbclient $G1 "$(h1 lbclient)" "$(accept '{"accept":[{"ca":"edge-lb-client"}]}')"
  check_programmed D-30 "API accepting the load balancer's own authority deploys (with a warning)" restapi lbclient
  settle D-31 "that API: edge-lb itself -> 200" 200 -- host="$(h1 lbclient)" path=/lbclient/hello cert=edge-lb
  check D-32 "that API: edge-lb relaying client-valid -> 200" 200 -- host="$(h1 lbclient)" path=/lbclient/hello cert=edge-lb relay=client-valid
  check D-33 "API accepting partner-a: edge-lb itself -> 401" 401 -- host="$H" path=/relayapi/hello cert=edge-lb

  kc -n "$NS" delete "$GWCERT" edge-lb corp-dns uri-relay --wait=true --timeout=120s >/dev/null
  settle D-34 "last relay entry removed: header mode off again" 401 -- host="$H" path=/relayapi/hello cert=edge-lb relay=client-valid
  check_cert_request D-35 "no relay entry left: host without mtls-auth not asked" no $G1 "$(h1 public)"
}

# ===================================================================== upstream

upstream() {
  section "Upstream tls: gateway identities, trust, hostname verification"
  secret pem-gw-id gw-identity-v1 with-key # the identity E-18 renews; a rerun starts from v1 again
  absent "$GWCERT" default-id # E-05 needs no role default identity; admission keeps the one E-08 adds
  certificate backend-ca $G1 pem-backend-ca ""
  certificate wrong-ca $G1 pem-wrong-ca "  usage: upstream"
  certificate gw-id $G1 pem-gw-id "  usage: identity
  privateKey:
    valueFrom: {name: pem-gw-id, key: tls.key}"
  local c
  for c in backend-ca wrong-ca gw-id; do check_programmed "E-$c" "Certificate $c uploaded" "$GWCERT" "$c"; done
  if mgmt $G1 /certificates | jq -e '.certificates[] | select(.name=="gw-id") | .usage=="identity" and .subject=="CN=gw-identity-v1"' >/dev/null; then
    record PASS E-pool "gw-id is a gateway identity on the gateway"; else record FAIL E-pool "gw-id is a gateway identity on the gateway" "$(mgmt $G1 /certificates | jq -c '.certificates[] | select(.name=="gw-id")')"; fi

  def() { # def <name> <url> <tls-json|->
    if [ "$3" = - ]; then echo "[{\"name\":\"b\",\"upstreams\":[{\"url\":\"$2\"}]}]"; else
      echo "[{\"name\":\"b\",\"upstreams\":[{\"url\":\"$2\"}],\"tls\":$3}]"; fi
  }
  local REF='{"main":{"ref":"b"}}' M="https://$ECHO_HOST:9443" T="https://$ECHO_HOST:8443" W="https://$ECHO_HOST:10443"
  {
    restapi_yaml up-full $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"identity":"gw-id","trustedCAs":["backend-ca"]}')"
    restapi_yaml up-idonly $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"identity":"gw-id"}')"
    restapi_yaml up-wrongtrust $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"identity":"gw-id","trustedCAs":["wrong-ca"]}')"
    restapi_yaml up-trustonly $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$T" '{"trustedCAs":["backend-ca"]}')"
    restapi_yaml up-hostcheck $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$W" '{"trustedCAs":["backend-ca"]}')"
    restapi_yaml up-nohostcheck $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$W" '{"trustedCAs":["backend-ca"],"verifyHostName":false}')"
    restapi_yaml up-inline $G1 - '[]' "" "{\"main\":{\"url\":\"$M\"}}"
    restapi_yaml up-default $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"trustedCAs":["backend-ca"]}')"
  } | apply
  for c in up-full up-idonly up-wrongtrust up-trustonly up-hostcheck up-nohostcheck up-inline up-default; do
    check_programmed "E-dep-$c" "RestApi $c deployed" restapi "$c"
  done
  settle E-01 "identity + trustedCAs: backend verifies the gateway identity" 200 'has=verify=SUCCESS client=CN=gw-identity-v1' -- scheme=http path=/up-full/hello
  check E-02 "identity, trustedCAs omitted (gateway trust bundle): 200" 200 'has=client=CN=gw-identity-v1' -- scheme=http path=/up-idonly/hello
  check E-03 "trustedCAs naming a CA that did not sign the backend: 503" 503 -- scheme=http path=/up-wrongtrust/hello
  check E-04 "trustedCAs only, backend without client auth: 200" 200 has=port=tls -- scheme=http path=/up-trustonly/hello
  check E-05 "no identity and no role default identity: listener certificate is presented, backend refuses it" 400 -- scheme=http path=/up-inline/hello
  check E-06 "verifyHostName default: backend certificate for another host -> 503" 503 -- scheme=http path=/up-hostcheck/hello
  check E-07 "verifyHostName false: same backend -> 200" 200 has=port=wronghost -- scheme=http path=/up-nohostcheck/hello

  certificate default-id $G1 pem-gw-default-identity "  usage: identity
  role: default
  privateKey:
    valueFrom: {name: pem-gw-default-identity, key: tls.key}"
  check_programmed E-08 "role default identity uploaded" "$GWCERT" default-id
  settle E-09 "present_default_identity (default true): inline https upstream presents the default identity" 200 'has=client=CN=gw-default-identity' -- scheme=http path=/up-inline/hello
  check E-10 "definition with tls but no identity presents the default identity" 200 'has=client=CN=gw-default-identity' -- scheme=http path=/up-default/hello
  check E-11 "an explicit identity wins over the default" 200 'has=client=CN=gw-identity-v1' -- scheme=http path=/up-full/hello

  {
    restapi_yaml up-http $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "http://$ECHO_HOST:8080" '{"trustedCAs":["backend-ca"]}')"
    restapi_yaml up-badid $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"identity":"backend-ca"}')"
    restapi_yaml up-badca $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"trustedCAs":["partner-a"]}')"
    restapi_yaml up-unknown $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"trustedCAs":["nope-ca"]}')"
  } | apply
  check_rejected E-12 "tls on an http:// target is rejected" restapi up-http "every target of a definition with tls must be https://"
  check_rejected E-13 "identity naming an upstream certificate is rejected" restapi up-badid "backend-ca is not a gateway identity (usage: identity)"
  check_rejected E-14 "trustedCAs naming a client authority is rejected" restapi up-badca "partner-a is a client authority (usage: downstream)"
  check_rejected E-15 "trustedCAs naming an unknown certificate is rejected" restapi up-unknown "no certificate named nope-ca exists on this gateway"
  kc -n "$NS" delete restapi up-http up-badid up-badca up-unknown >/dev/null

  # Agent: same tls block on its upstream definitions.
  apply <<EOF
apiVersion: gateway.api-platform.wso2.com/v1
kind: Agent
metadata: {name: agent-tls, namespace: $NS, labels: {$GW_LABEL: $G1}}
spec:
  displayName: agent-tls
  version: v1.0
  context: /agent-tls
  upstreamDefinitions: $(def b "$M" '{"identity":"gw-id","trustedCAs":["backend-ca"]}')
  upstream: {ref: b}
  a2a:
    protocolVersion: "1.0"
    operationConfigs:
      transports: [{protocolBinding: JSONRPC, pathPrefix: /rpc}]
EOF
  check_programmed E-16 "Agent with upstream tls deployed" agent agent-tls
  settle E-17 "Agent: backend verifies the gateway identity" 200 'has=client=CN=gw-identity-v1' -- scheme=http method=POST path=/agent-tls/rpc \
    "hdr=Content-Type: application/json" "hdr=A2A-Version: 1.0" \
    'data={"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"e2e-1","role":"ROLE_USER","parts":[{"text":"hello"}]}}}'

  # An Agent that reaches the gateway before the identity it names.
  absent agent agent-race
  absent "$GWCERT" race-id
  apply <<EOF
apiVersion: gateway.api-platform.wso2.com/v1
kind: Agent
metadata: {name: agent-race, namespace: $NS, labels: {$GW_LABEL: $G1}}
spec:
  displayName: agent-race
  version: v1.0
  context: /agent-race
  upstreamDefinitions: $(def b "$M" '{"identity":"race-id","trustedCAs":["backend-ca"]}')
  upstream: {ref: b}
  a2a:
    protocolVersion: "1.0"
    operationConfigs:
      transports: [{protocolBinding: JSONRPC, pathPrefix: /rpc}]
EOF
  check_rejected E-17a "Agent naming an identity that is not uploaded yet is rejected" agent agent-race "no gateway identity named race-id exists on this gateway"
  certificate race-id $G1 pem-gw-identity-v1 "  usage: identity
  privateKey:
    valueFrom: {name: pem-gw-identity-v1, key: tls.key}"
  check_programmed E-17b "the Agent is deployed once the identity is uploaded, without being edited" agent agent-race
  kc -n "$NS" delete agent agent-race >/dev/null

  # An identity applied before its Secret exists, as when it is applied together with
  # the cert-manager Certificate that issues the Secret.
  absent "$GWCERT" late-id
  absent secret pem-late-id
  certificate late-id $G1 pem-late-id "  usage: identity
  privateKey:
    valueFrom: {name: pem-late-id, key: tls.key}"
  check_rejected E-17c "identity applied before its Secret: not uploaded while the Secret is missing" "$GWCERT" late-id '"pem-late-id" not found'
  secret pem-late-id gw-identity-v1 with-key
  check_programmed E-17d "uploaded once the Secret exists, without the Certificate being edited" "$GWCERT" late-id
  kc -n "$NS" delete "$GWCERT" late-id --timeout=120s >/dev/null || true

  # Rotation: renew the identity's Secret; the operator PUTs it in place.
  local id_before id_after sha_before sha_after
  id_before=$(kc -n "$NS" get "$GWCERT" gw-id -o jsonpath='{.status.id}')
  sha_before=$(kc -n "$NS" get "$GWCERT" gw-id -o jsonpath='{.status.uploadedSHA256}')
  secret pem-gw-id gw-identity-v2 with-key
  local deadline=$(($(date +%s) + SYNC_TIMEOUT)) subj=""
  while [ "$(date +%s)" -lt "$deadline" ]; do
    subj=$(mgmt $G1 /certificates | jq -r '.certificates[] | select(.name=="gw-id") | .subject')
    [ "$subj" = CN=gw-identity-v2 ] && break
    sleep 3
  done
  id_after=$(kc -n "$NS" get "$GWCERT" gw-id -o jsonpath='{.status.id}')
  if [ "$subj" = CN=gw-identity-v2 ] && [ -n "$id_before" ] && [ "$id_before" = "$id_after" ]; then
    record PASS E-18 "renewed Secret is pushed to the gateway in place (same id)"
  else
    record FAIL E-18 "renewed Secret is pushed to the gateway in place (same id)" "subject $subj, id $id_before -> $id_after"
  fi
  deadline=$(($(date +%s) + CHECK_TIMEOUT))
  sha_after=$(kc -n "$NS" get "$GWCERT" gw-id -o jsonpath='{.status.uploadedSHA256}')
  while [ "$sha_after" = "$sha_before" ] && [ "$(date +%s)" -lt "$deadline" ]; do
    sleep 1
    sha_after=$(kc -n "$NS" get "$GWCERT" gw-id -o jsonpath='{.status.uploadedSHA256}')
  done
  case "$sha_before" in sha256:?*) ;; *) sha_after=$sha_before ;; esac # no digest before is a failure too
  case "$sha_after" in
  "$sha_before" | "") record FAIL E-18a "status.uploadedSHA256 records the renewed identity" "before '$sha_before', after '$sha_after'" ;;
  *) record PASS E-18a "status.uploadedSHA256 records the renewed identity" ;;
  esac
  kc -n "$NS" rollout restart deploy/echo >/dev/null && kc -n "$NS" rollout status deploy/echo --timeout=120s >/dev/null
  settle E-19 "new backend connections present the renewed identity" 200 'has=client=CN=gw-identity-v2' -- scheme=http path=/up-full/hello

  # Rotation from a certificate Secret and a key Secret renewed one after the other: the
  # first renewal leaves a key that no longer matches, and the second one completes it.
  absent restapi up-split
  absent "$GWCERT" split-id
  secret pem-split-crt gw-identity-v1
  secret pem-split-key gw-identity-v1 with-key
  certificate split-id $G1 pem-split-crt "  usage: identity
  privateKey:
    valueFrom: {name: pem-split-key, key: tls.key}"
  restapi_yaml up-split $G1 - '[]' "" "$REF" "  upstreamDefinitions: $(def b "$M" '{"identity":"split-id","trustedCAs":["backend-ca"]}')" | apply
  check_programmed E-19a "identity from separate certificate and key Secrets uploaded" "$GWCERT" split-id
  settle E-19b "the backend verifies it" 200 'has=client=CN=gw-identity-v1' -- scheme=http path=/up-split/hello
  secret pem-split-crt gw-identity-v2
  check_rejected E-19c "certificate Secret renewed first: the gateway rejects the rotation" "$GWCERT" split-id "status 400"
  secret pem-split-key gw-identity-v2 with-key
  check_programmed E-19d "key Secret renewed: the rotation is retried without the Certificate being edited" "$GWCERT" split-id
  if mgmt $G1 /certificates | jq -e '.certificates[] | select(.name=="split-id") | .subject=="CN=gw-identity-v2"' >/dev/null; then
    record PASS E-19e "the gateway holds the renewed identity"
  else
    record FAIL E-19e "the gateway holds the renewed identity" "$(mgmt $G1 /certificates | jq -c '.certificates[] | select(.name=="split-id")')"
  fi
  kc -n "$NS" rollout restart deploy/echo >/dev/null && kc -n "$NS" rollout status deploy/echo --timeout=120s >/dev/null
  settle E-19f "new backend connections present the renewed identity" 200 'has=client=CN=gw-identity-v2' -- scheme=http path=/up-split/hello
  kc -n "$NS" delete restapi up-split >/dev/null
  kc -n "$NS" delete "$GWCERT" split-id --timeout=120s >/dev/null || true

  kc -n "$NS" delete "$GWCERT" gw-id --wait=false >/dev/null
  sleep 20
  if kc -n "$NS" get "$GWCERT" gw-id -o jsonpath='{.metadata.deletionTimestamp}' 2>/dev/null | grep -q .; then
    record PASS E-20 "identity named by deployed APIs: Certificate stays Terminating"
  else record FAIL E-20 "identity named by deployed APIs: Certificate stays Terminating" "deleted while referenced"; fi
  check_deletion_blocked E-20a "the identity says which APIs hold it (DeletionBlocked condition and Event)" gw-id "referenced by API 'up-full'"
  kc -n "$NS" delete restapi up-full up-idonly up-wrongtrust >/dev/null
  kc -n "$NS" delete agent agent-tls >/dev/null
  if wait_gone "$GWCERT" gw-id 15; then record PASS E-21 "identity deleted within seconds once nothing names it"; else
    record FAIL E-21 "identity deleted within seconds once nothing names it" "still present after 15s"; fi
}

# ===================================================================== admission

admission() {
  section "Admission: CRD rules enforced by the API server"
  check_patch_rejected A-01 "usage cannot change" "usage is immutable" "$GWCERT" partner-a '{"spec":{"usage":"upstream"}}'
  check_patch_rejected A-02 "role cannot change (default client -> relay)" "role is immutable" "$GWCERT" partner-a '{"spec":{"role":"relay"}}'
  check_patch_rejected A-03 "identity cannot gain role default" "role is immutable" "$GWCERT" default-id '{"spec":{"role":null}}'
  # A relay entry with a match that no gateway selects, so only admission applies. The
  # patch changes the match alone: role and usage stay as they are.
  kc -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata: {name: a04-relay, namespace: $NS}
spec:
  displayName: E2E a04-relay
  usage: downstream
  role: relay
  match: {dnsSANs: [lb.a04.test]}
  certificate:
    valueFrom: {name: pem-edge-lb-ca, key: tls.crt}
EOF
  out=$(kc -n "$NS" patch "$GWCERT" a04-relay --type=merge -p '{"spec":{"match":{"dnsSANs":["other.a04.test"]}}}' --dry-run=server 2>&1) || true
  case "$out" in
  *"match is immutable"*"role is immutable"* | *"role is immutable"*"match is immutable"*)
    record FAIL A-04 "match cannot change (match changed alone)" "role rule fired too: $(printf '%s' "$out" | tail -c 300)" ;;
  *"match is immutable"*) record PASS A-04 "match cannot change (match changed alone)" ;;
  *) record FAIL A-04 "match cannot change (match changed alone)" "$(printf '%s' "$out" | tail -c 300)" ;;
  esac
  kc -n "$NS" delete "$GWCERT" a04-relay --wait=false >/dev/null
  local out
  out=$(kc -n "$NS" patch "$GWCERT" backend-ca --type=merge -p '{"spec":{"usage":"upstream","displayName":"renamed"}}' --dry-run=server 2>&1) || true
  case "$out" in *patched*) record PASS A-05 "existing CR: explicit usage upstream and a displayName change are accepted" ;;
  *) record FAIL A-05 "existing CR: explicit usage upstream and a displayName change are accepted" "$out" ;; esac
  check_patch_rejected A-26 "an uploaded client authority's certificate cannot change" "certificate cannot change after upload except for usage identity" \
    "$GWCERT" partner-a '{"spec":{"certificate":{"valueFrom":{"name":"pem-ca-b","key":"tls.crt"}}}}'
  out=$(kc -n "$NS" patch "$GWCERT" default-id --type=merge --dry-run=server 2>&1 \
    -p '{"spec":{"certificate":{"valueFrom":{"name":"pem-gw-identity-v1","key":"tls.crt"}},"privateKey":{"valueFrom":{"name":"pem-gw-identity-v1","key":"tls.key"}}}}') || true
  case "$out" in *patched*) record PASS A-27 "an uploaded identity can switch to other Secrets" ;;
  *) record FAIL A-27 "an uploaded identity can switch to other Secrets" "$out" ;; esac
  cr() { # cr <name> <spec-lines>
    printf 'apiVersion: gateway.api-platform.wso2.com/v1\nkind: Certificate\nmetadata: {name: %s, namespace: %s}\nspec:\n  displayName: x\n  certificate: {value: "-----BEGIN CERTIFICATE-----"}\n%s\n' "$1" "$NS" "$2"
  }
  cr a06 '  usage: identity
  privateKey: {value: "-----BEGIN PRIVATE KEY-----"}' | check_admission A-06 "inline privateKey rejected" "privateKey must come from a Secret"
  cr a07 '  usage: identity
  privateKey: {valueFrom: {name: s, key: k, optional: true}}' | check_admission A-07 "optional privateKey Secret rejected" "privateKey.valueFrom.optional must not be true"
  cr a08 '  privateKey: {valueFrom: {name: s, key: k}}' | check_admission A-08 "privateKey on an upstream certificate rejected" "privateKey is required for usage identity and not allowed"
  cr a09 '  usage: identity' | check_admission A-09 "identity without privateKey rejected" "privateKey is required for usage identity"
  cr "$(printf 'a%.0s' $(seq 101))" '' | check_admission A-10 "metadata.name over 100 characters rejected" "metadata.name must be at most 100 characters"
  cr "$(printf 'a%.0s' $(seq 100))" '' | check_admission A-11 "metadata.name of 100 characters accepted" accepted
  cr a12 '  role: client' | check_admission A-12 "role client on usage upstream rejected" "role client and relay apply only to usage downstream"
  cr a13 '  usage: downstream
  role: default' | check_admission A-13 "role default on usage downstream rejected" "role default applies only to usage identity"
  cr a14 '  usage: identity
  role: relay
  privateKey: {valueFrom: {name: s, key: k}}' | check_admission A-14 "role relay on usage identity rejected" "role client and relay apply only to usage downstream"
  cr a15 '  usage: downstream
  role: client
  match: {dnsSANs: [x.test]}' | check_admission A-15 "match without role relay rejected" "match applies only to role relay"
  cr a16 '  usage: downstream
  role: relay
  match: {dnsSANs: []}' | check_admission A-16 "empty match list rejected" "dnsSANs"
  cr a17 '  usage: downstream
  role: relay
  match: {uriSANs: ["  "]}' | check_admission A-17 "blank SAN rejected" "uriSANs"
  cr a28 '  usage: downstream
  role: relay
  match: {}' | check_admission A-28 "empty match rejected" "spec.match in body should have at least 1 properties"
  out=$(kc -n "$NS" get "$GWCERT" partner-a 2>&1) || true
  case "$out" in *PROGRAMMED*True*) record PASS A-29 "kubectl get shows whether a Certificate is programmed" ;;
  *) record FAIL A-29 "kubectl get shows whether a Certificate is programmed" "$out" ;; esac
  cr a18 '  usage: ca' | check_admission A-18 "unknown usage rejected" "Unsupported value"
  cr a19 '  usage: downstream
  role: relay
  match: {dnsSANs: [lb.test], uriSANs: ["urn:x"]}' | check_admission A-19 "relay with both dnsSANs and uriSANs accepted" accepted
  printf 'apiVersion: gateway.api-platform.wso2.com/v1alpha1\nkind: Certificate\nmetadata: {name: partner-a, namespace: %s, labels: {%s: %s}}\nspec:\n  displayName: E2E partner-a\n  usage: upstream\n  certificate: {valueFrom: {name: pem-ca-a, key: tls.crt}}\n' "$NS" "$GW_LABEL" "$G1" |
    check_admission A-20 "the same rules apply through v1alpha1" "usage is immutable"
  restapi_yaml a21 $G1 - '[]' "" "{\"main\":{\"url\":\"https://$ECHO_HOST:9443\",\"tls\":{\"identity\":\"x\"}}}" | check_admission A-21 "tls on an inline upstream rejected" 'unknown field "spec.upstream.main.tls"'
  restapi_yaml a22 $G1 - '[]' "" '{"main":{"ref":"b"}}' "  upstreamDefinitions: [{\"name\":\"b\",\"upstreams\":[{\"url\":\"https://x\"}],\"tls\":{\"trustedCAs\":[]}}]" |
    check_admission A-22 "empty trustedCAs rejected" "trustedCAs"
  restapi_yaml a23 $G1 - '[]' "" '{"main":{"ref":"b"}}' "  upstreamDefinitions: [{\"name\":\"b\",\"upstreams\":[{\"url\":\"https://x\"}],\"tls\":{\"identity\":\"bad name\"}}]" |
    check_admission A-23 "identity with a space rejected" "identity"
  printf 'apiVersion: gateway.api-platform.wso2.com/v1\nkind: LlmProvider\nmetadata: {name: a24, namespace: %s}\nspec:\n  displayName: a24\n  version: v1.0\n  template: openai\n  accessControl: {mode: allow_all}\n  upstream: {url: "https://api.example.com"}\n  upstreamDefinitions: [{name: b, upstreams: [{url: "https://x"}], tls: {identity: x}}]\n' "$NS" |
    check_admission A-24 "LlmProvider upstream definitions take no tls" 'unknown field "spec.upstreamDefinitions[0].tls"'
  printf 'apiVersion: gateway.api-platform.wso2.com/v1\nkind: Mcp\nmetadata: {name: a25, namespace: %s}\nspec:\n  displayName: a25\n  version: v1.0\n  upstream: {url: "https://mcp.example.com"}\n  upstreamDefinitions: [{name: b, upstreams: [{url: "https://x"}], tls: {identity: x}}]\n' "$NS" |
    check_admission A-25 "Mcp upstream definitions take no tls" 'unknown field "spec.upstreamDefinitions[0].tls"'
}

# ===================================================================== variant gateway

variant() {
  section "System settings (G2): all_connections, X-Client-Cert, trust_any, no default identity"
  certificate g2-partner-a $G2 pem-ca-a "  usage: downstream"
  certificate g2-partner-b $G2 pem-ca-b "  usage: downstream"
  certificate g2-backend-ca $G2 pem-backend-ca "  usage: upstream"
  certificate g2-default $G2 pem-gw-default-identity "  usage: identity
  role: default
  privateKey:
    valueFrom: {name: pem-gw-default-identity, key: tls.key}"
  certificate g2-id $G2 pem-gw-identity-v1 "  usage: identity
  privateKey:
    valueFrom: {name: pem-gw-identity-v1, key: tls.key}"
  local c
  for c in g2-partner-a g2-partner-b g2-backend-ca g2-default g2-id; do check_programmed "F-$c" "Certificate $c uploaded to $G2" "$GWCERT" "$c"; done
  local M="https://$ECHO_HOST:9443"
  {
    restapi_yaml g2-novhost $G2 - "$(accept '{"accept":[{"ca":"g2-partner-a"}]}')"
    restapi_yaml g2-hdr $G2 "$(h2 hdr)" "$(accept '{"accept":[{"ca":"g2-partner-a"}]}')"
    restapi_yaml g2-nofwd $G2 "$(h2 nofwd)" "$(accept '{"accept":[{"ca":"g2-partner-a"}],"forwardCertificate":false}')"
    restapi_yaml g2-inline $G2 - '[]' "" "{\"main\":{\"url\":\"$M\"}}"
    restapi_yaml g2-explicit $G2 - '[]' "" '{"main":{"ref":"b"}}' "  upstreamDefinitions: [{\"name\":\"b\",\"upstreams\":[{\"url\":\"$M\"}],\"tls\":{\"identity\":\"g2-id\",\"trustedCAs\":[\"g2-backend-ca\"]}}]"
  } | apply
  for c in g2-novhost g2-hdr g2-nofwd g2-inline g2-explicit; do check_programmed "F-dep-$c" "RestApi $c deployed" restapi "$c"; done

  local H; H=$(h2 hdr)
  settle F-01 "API without a hostname, no SNI: client-valid -> 200" 200 -- gw=$G2 path=/g2-novhost/hello cert=client-valid
  check F-02 "API without a hostname: no certificate -> 401" 401 -- gw=$G2 path=/g2-novhost/hello
  settle F-03 "trust_any + headerName: X-Client-Cert without a certificate -> 200" 200 has=CN=client-valid 'has=custom=[]' -- gw=$G2 host="$H" path=/g2-hdr/hello relay=client-valid relayhdr=X-Client-Cert
  check F-04 "trust_any: pooled connection (client-wrong-ca, partner-b pooled) + header -> 200" 200 has=CN=client-valid -- gw=$G2 host="$H" path=/g2-hdr/hello cert=client-wrong-ca relay=client-valid relayhdr=X-Client-Cert
  check F-04b "trust_any: rejected connection (client-c, authority not pooled) + header -> 401" 401 -- gw=$G2 host="$H" path=/g2-hdr/hello cert=client-c relay=client-valid relayhdr=X-Client-Cert
  check F-05 "trust_any: rejected (expired) connection + header -> 401" 401 -- gw=$G2 host="$H" path=/g2-hdr/hello cert=client-expired relay=client-valid relayhdr=X-Client-Cert
  check F-06 "trust_any: header carrying client-wrong-ca -> 401" 401 -- gw=$G2 host="$H" path=/g2-hdr/hello relay=client-wrong-ca relayhdr=X-Client-Cert
  check F-07 "trust_any: header carrying client-expired -> 401" 401 -- gw=$G2 host="$H" path=/g2-hdr/hello relay=client-expired relayhdr=X-Client-Cert
  check F-08 "trust_any: no certificate, no header -> 401" 401 -- gw=$G2 host="$H" path=/g2-hdr/hello
  check F-09 "trust_any: header over plain HTTP -> 200" 200 has=CN=client-valid -- gw=$G2 scheme=http host="$H" path=/g2-hdr/hello relay=client-valid relayhdr=X-Client-Cert
  check F-10 "headerName changed: X-WSO2-CLIENT-CERTIFICATE is ignored -> 401" 401 -- gw=$G2 host="$H" path=/g2-hdr/hello relay=client-valid
  settle F-11 "trust_any + forwardCertificate false: backend gets neither header" 200 'has=xfcc=[]' 'has=custom=[]' -- gw=$G2 host="$(h2 nofwd)" path=/g2-nofwd/hello relay=client-valid relayhdr=X-Client-Cert
  settle F-12 "present_default_identity false: no identity presented, backend refuses" 400 "has=No required SSL certificate" -- gw=$G2 scheme=http path=/g2-inline/hello
  check F-13 "present_default_identity false: an explicit identity is still presented" 200 'has=client=CN=gw-identity-v1' -- gw=$G2 scheme=http path=/g2-explicit/hello
  kc -n "$NS" delete restapi g2-novhost >/dev/null
  check_cert_request F-14 "all_connections: a host without any API is asked" yes $G2 nothing.g2.mtls.test
}

# ===================================================================== dedicated hostname

dedicated() {
  section "System settings (G2 restarted): mtls_hostnames + mtls_requires_dedicated_hostname"
  local before
  before=$(kc -n "$NS" get pods -l app.kubernetes.io/instance=$G2-gw -o jsonpath='{.items[*].metadata.uid}' 2>/dev/null || true)
  gateway_values $G2 "            client_certificate_request: mtls_hostnames
            mtls_requires_dedicated_hostname: true" false \
    "        [router.downstream_tls.client_certificate_header]
        name = \"X-Client-Cert\"
        trust_any = true"
  local deadline=$(($(date +%s) + 600)) now="" restarted=""
  while [ "$(date +%s)" -lt "$deadline" ]; do
    now=$(kc -n "$NS" get pods -l app.kubernetes.io/instance=$G2-gw -o jsonpath='{.items[*].metadata.uid}' 2>/dev/null || true)
    if [ -n "$now" ] && [ "$now" != "$before" ] &&
      kc -n "$NS" rollout status "deploy/$(gwobj $G2 deploy controller)" --timeout=10s >/dev/null 2>&1 &&
      kc -n "$NS" rollout status "deploy/$(gwobj $G2 deploy gateway-runtime)" --timeout=10s >/dev/null 2>&1; then
      restarted=1
      break
    fi
    sleep 5
  done
  pf_start $G2
  # The checks below assume the new settings, so say plainly when the restart never happened.
  if [ -n "$restarted" ]; then record PASS G-00 "$G2 restarted with the new settings"; else
    record FAIL G-00 "$G2 restarted with the new settings" \
      "not restarted in 600s; APIGateway: $(kc -n "$NS" get apigateway $G2 -o jsonpath='{.status.conditions[?(@.type=="Programmed")].message}' 2>&1 | head -c 300)"
  fi
  check_cert_request G-01 "mtls_hostnames: a host without any API is no longer asked" no $G2 nothing.g2.mtls.test
  restapi g2-novhost2 $G2 - "$(accept '{"accept":[{"ca":"g2-partner-a"}]}')"
  check_rejected G-02 "mtls-auth API without a hostname is refused" restapi g2-novhost2 "this gateway requires every mtls-auth API to have its own hostname"
  restapi g2-vhost2 $G2 "$(h2 vhost2)" "$(accept '{"accept":[{"ca":"g2-partner-a"}]}')"
  check_programmed G-03 "mtls-auth API with its own hostname deploys" restapi g2-vhost2
  settle G-04 "that API: client-valid -> 200" 200 -- gw=$G2 host="$(h2 vhost2)" path=/g2-vhost2/hello cert=client-valid
  settle G-05 "APIs and pool survive the restart: header still believed (trust_any)" 200 has=CN=client-valid -- gw=$G2 host="$(h2 hdr)" path=/g2-hdr/hello relay=client-valid relayhdr=X-Client-Cert
}

# ===================================================================== cleanup

cleanup() {
  section "Cleanup"
  if [ "${KEEP_RESOURCES:-}" = 1 ]; then info "KEEP_RESOURCES=1: leaving $NS in place"; return; fi
  # Keep the evidence when something failed, unless asked to clean up regardless.
  if grep -q '^FAIL' "$RESULTS" && [ "${FORCE_CLEANUP:-}" != 1 ]; then
    info "a check failed: leaving $NS in place for inspection (FORCE_CLEANUP=1 removes it)"
    return
  fi
  if ! kc get namespace "$NS" >/dev/null 2>&1; then info "$NS does not exist"; return; fi
  if ! suite_owns_namespace; then
    pf_stop_all
    info "leaving $NS in place: this suite did not create it (no $SUITE_NS_LABEL_KEY=$SUITE_NS_LABEL_VALUE label)"
    return
  fi
  remove_everything
  # A namespace left after the wait usually has a finalizer the operator never removed.
  if kc get namespace "$NS" >/dev/null 2>&1; then
    record FAIL Z-01 "cleanup removes $NS" "still present: the delete was refused or did not finish within 300s"
  else info "removed $NS"; fi
}

# suite_owns_namespace: the namespace exists and carries the label setup creates it with.
suite_owns_namespace() {
  [ -n "$(kc get namespace -l "$SUITE_NS_LABEL_KEY=$SUITE_NS_LABEL_VALUE" --field-selector "metadata.name=$NS" -o name 2>/dev/null)" ]
}

# remove_everything deletes the namespace, and only one this suite created. APIs go first
# so that the gateways release the certificates they name, and the gateways last so that
# the certificates leave them.
remove_everything() {
  if ! suite_owns_namespace; then
    echo "refusing to delete namespace $NS: it lacks the $SUITE_NS_LABEL_KEY=$SUITE_NS_LABEL_VALUE label" >&2
    return 1
  fi
  kc -n "$NS" delete restapi,agent --all --wait=true --timeout=300s >/dev/null 2>&1 || true
  kc -n "$NS" delete "$GWCERT" --all --wait=true --timeout=300s >/dev/null 2>&1 || true
  kc -n "$NS" delete apigateway --all --wait=true --timeout=300s >/dev/null 2>&1 || true
  pf_stop_all
  kc delete namespace "$NS" --wait=true --timeout=300s >/dev/null 2>&1 || true
}

for phase in $PHASES; do
  # A phase run on its own (without setup) still needs the port-forwards.
  case "$phase" in setup | cleanup) ;; *) [ -f "$WORK/pf-$G1-rt.pid" ] || { pf_start $G1; pf_start $G2; } ;; esac
  case "$phase" in
  setup | pool | client | lifecycle | relay | upstream | admission | variant | dedicated | cleanup) "$phase" ;;
  *) echo "unknown phase $phase" >&2; exit 2 ;;
  esac
done
echo
echo "Results: $RESULTS"
summary
