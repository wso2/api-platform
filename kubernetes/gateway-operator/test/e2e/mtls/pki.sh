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

# Generates the certificate fixtures for the operator mTLS end-to-end suite into
# "$1" (default ./pki). Every key is EC P-256 in PKCS#8. Runs on OpenSSL 3.0+.
set -euo pipefail

PKI_DIR=${1:-./pki}
NS=${MTLS_E2E_NAMESPACE:-mtls-e2e}
mkdir -p "$PKI_DIR"
cd "$PKI_DIR"

newkey() { openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out "$1.key" 2>/dev/null; }

# ca <name> <subject> [issuer]: a CA, self-signed or signed by issuer.
ca() {
  newkey "$1"
  if [ -z "${3:-}" ]; then
    openssl req -x509 -new -key "$1.key" -out "$1.crt" -days 30 -subj "$2" \
      -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" 2>/dev/null
  else
    openssl req -new -key "$1.key" -out "$1.csr" -subj "$2" 2>/dev/null
    printf 'basicConstraints=critical,CA:TRUE\nkeyUsage=critical,keyCertSign,cRLSign\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n' >"$1.ext"
    openssl x509 -req -in "$1.csr" -CA "$3.crt" -CAkey "$3.key" -CAcreateserial -out "$1.crt" -days 30 -extfile "$1.ext" 2>/dev/null
    rm -f "$1.csr" "$1.ext"
  fi
}

# leaf <name> <cn> <issuer|self> <eku> [san]: an end-entity certificate.
leaf() {
  local name=$1 cn=$2 issuer=$3 eku=$4 san=${5:-}
  newkey "$name"
  {
    printf 'basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=%s\n' "$eku"
    # Key identifiers, as real CAs issue them: issuers are chosen by key, not by name.
    printf 'subjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n'
    [ -n "$san" ] && printf 'subjectAltName=%s\n' "$san"
  } >"$name.ext"
  if [ "$issuer" = self ]; then
    openssl req -x509 -new -key "$name.key" -out "$name.crt" -days 20 -subj "/CN=$cn" \
      -addext "basicConstraints=CA:FALSE" -addext "extendedKeyUsage=$eku" ${san:+-addext "subjectAltName=$san"} 2>/dev/null
  else
    openssl req -new -key "$name.key" -out "$name.csr" -subj "/CN=$cn" 2>/dev/null
    openssl x509 -req -in "$name.csr" -CA "$issuer.crt" -CAkey "$issuer.key" -CAcreateserial \
      -out "$name.crt" -days 20 -extfile "$name.ext" 2>/dev/null
  fi
  rm -f "$name.csr" "$name.ext"
}

# dated_leaf <name> <cn> <issuer> <start> <end> <san>: a leaf with an explicit
# validity window (openssl ca, since x509 -req has no -not_before on OpenSSL 3.0).
dated_leaf() {
  local name=$1 cn=$2 issuer=$3 start=$4 end=$5 san=$6 db
  db=$(mktemp -d)
  : >"$db/index.txt"
  echo 1000 >"$db/serial"
  cat >"$db/ca.cnf" <<EOF
[ca]
default_ca = d
[d]
database = $db/index.txt
new_certs_dir = $db
serial = $db/serial
default_md = sha256
policy = p
unique_subject = no
copy_extensions = none
[p]
commonName = supplied
EOF
  printf 'basicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=clientAuth\nsubjectAltName=%s\nsubjectKeyIdentifier=hash\nauthorityKeyIdentifier=keyid:always\n' "$san" >"$db/ext"
  newkey "$name"
  openssl req -new -key "$name.key" -out "$db/csr" -subj "/CN=$cn" 2>/dev/null
  openssl ca -batch -notext -config "$db/ca.cnf" -cert "$issuer.crt" -keyfile "$issuer.key" \
    -in "$db/csr" -out "$name.crt" -startdate "$start" -enddate "$end" -extfile "$db/ext" 2>/dev/null
  rm -rf "$db"
}

PAY="URI:urn:partner-a:payments"

# Client authorities.
ca ca-a "/O=Partner A/CN=Partner A Root"
ca ca-a-int "/O=Partner A/CN=Partner A Issuing 1" ca-a
ca ca-a-int2 "/O=Partner A/CN=Partner A Issuing 2" ca-a
ca ca-b "/O=Partner B/CN=Partner B Root"
ca ca-c "/O=Partner C/CN=Partner C Root"
ca ca-lookalike "/O=Partner A/CN=Partner A Root" # same DN as ca-a, different key
# Relay (front proxy) authorities.
ca edge-lb-ca "/CN=Edge LB CA"
ca corp-ca "/CN=Corp Proxy CA"
ca uri-relay-ca "/CN=URI Relay CA"
# Upstream side.
ca backend-ca "/CN=Backend CA"
ca wrong-ca "/CN=Unrelated Upstream CA"
ca gwid-ca "/CN=Gateway Identity CA"

# Client certificates.
leaf client-valid client-valid ca-a clientAuth "$PAY,DNS:client.partner-a.test"
leaf client-renewed client-renewed ca-a clientAuth "$PAY,DNS:client.partner-a.test"
leaf client-extra-sans client-extra-sans ca-a clientAuth "$PAY,URI:urn:partner-a:extra"
leaf client-multi-san client-multi-san ca-a clientAuth "URI:urn:partner-a:first,URI:urn:partner-a:second"
leaf client-dns-only client-dns-only ca-a clientAuth "DNS:api.partner-a.test"
leaf client-no-san client-no-san ca-a clientAuth
leaf client-serverauth-only client-serverauth-only ca-a serverAuth "$PAY"
dated_leaf client-expired client-expired ca-a 20200101000000Z 20200201000000Z "$PAY"
dated_leaf client-not-yet-valid client-not-yet-valid ca-a 20990101000000Z 20990201000000Z "$PAY"
leaf client-wrong-ca client-wrong-ca ca-b clientAuth "$PAY"
leaf client-same-cn-ca-b client-valid ca-b clientAuth "$PAY"
leaf client-lookalike client-lookalike ca-lookalike clientAuth "$PAY"
leaf client-c client-c ca-c clientAuth "URI:urn:partner-c:svc"
leaf client-via-int client-via-int ca-a-int clientAuth "URI:urn:partner-a:via-int"
leaf client-via-int2 client-via-int2 ca-a-int2 clientAuth "URI:urn:partner-a:via-int2"
cat client-via-int.crt ca-a-int.crt >client-via-int.chain.crt
cat client-via-int2.crt ca-a-int2.crt >client-via-int2.chain.crt
leaf self-a self-a self clientAuth "URI:urn:self:a"
leaf self-b self-b self clientAuth "URI:urn:self:b"
leaf self-a-renewed self-a self clientAuth "URI:urn:self:a"
# Front proxies.
leaf edge-lb edge-lb edge-lb-ca clientAuth "DNS:lb.edge.test"
leaf corp-lb corp-lb corp-ca clientAuth "DNS:lb.corp.test"
leaf corp-other corp-other corp-ca clientAuth "DNS:other.corp.test"
leaf uri-lb uri-lb uri-relay-ca clientAuth "URI:urn:edge:uri-lb"
leaf uri-other uri-other uri-relay-ca clientAuth "URI:urn:edge:other"
# Backend server certificates and gateway identities.
leaf echo-server "echo.$NS.svc.cluster.local" backend-ca serverAuth \
  "DNS:echo.$NS.svc.cluster.local,DNS:echo.$NS.svc,DNS:echo"
leaf echo-wronghost wrong.example backend-ca serverAuth "DNS:wrong.example"
leaf gw-identity-v1 gw-identity-v1 gwid-ca clientAuth "DNS:gateway-billing"
leaf gw-identity-v2 gw-identity-v2 gwid-ca clientAuth "DNS:gateway-billing"
leaf gw-default-identity gw-default-identity gwid-ca clientAuth "DNS:gateway-default"
cat ca-a-int.crt ca-a.crt >ca-a-bundle.crt

# Thumbprints in the three accepted spellings.
for c in client-valid client-renewed; do
  fp=$(openssl x509 -in "$c.crt" -noout -fingerprint -sha256 | cut -d= -f2)
  echo "$fp" >"$c.sha256.colon"                                          # AA:BB:...
  echo "$fp" | tr -d ':' | tr 'A-F' 'a-f' >"$c.sha256.hex"               # aabb...
  echo "sha256:$(cat "$c.sha256.hex")" >"$c.sha256.prefixed"             # sha256:aabb...
done
rm -f ./*.srl
echo "PKI written to $(pwd)"
