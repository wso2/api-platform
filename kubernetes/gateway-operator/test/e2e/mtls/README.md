# Operator mTLS end-to-end suite

Drives mutual TLS through the gateway operator the way a Kubernetes user does: pool entries
as `Certificate` CRs, `mtls-auth` on `RestApi` CRs, upstream `tls` on `RestApi` and `Agent`
CRs, and the gateway's system-level settings through an `APIGateway` `configRef`. Every
check sends real traffic through a gateway the operator deployed.

The scenarios follow the `mtls-auth` policy's own integration suite
(`wso2/gateway-controllers`, `policies/mtls-auth/it`) and the
[Policy Hub page](https://choreolabs.com/api-management/policy-hub/policies/mtls-auth),
and add what only the operator path has: Certificate CR fields, CRD admission rules,
CR-driven pool and accept-list changes, identity rotation from a Secret, and deletion of a
certificate that an API still names.

## Run it

Needs a cluster with cert-manager and the operator installed, and `kubectl`, `curl`,
`openssl` (3.0+) and `jq`. Bash 3.2 (macOS) or later.

```sh
KUBE_CONTEXT=kind-dev kubernetes/gateway-operator/test/e2e/mtls/run.sh
```

| Variable | Default | |
|---|---|---|
| `KUBE_CONTEXT` | current context | |
| `MTLS_E2E_NAMESPACE` | `mtls-e2e` | Everything the suite creates goes here. Name a namespace that does not exist: `setup` creates it. |
| `GATEWAY_CONTROLLER_IMAGE`, `GATEWAY_RUNTIME_IMAGE` | the operator's | `repo:tag` overrides, as CI uses for locally built images. |
| `GATEWAY_IMAGE_PULL_POLICY` | `IfNotPresent` | |
| `PHASES` | all | Space-separated subset, in order. |
| `MTLS_E2E_WORKDIR` | a temp dir | PKI, port-forward logs and `results.tsv`. Reuse it to run phases one at a time. |
| `KEEP_RESOURCES=1` | | Leave the namespace in place. It is also kept when a check fails, unless `FORCE_CLEANUP=1`. |

`setup` creates the namespace with the label `api-platform.wso2.com/e2e-suite=mtls`, and the suite
deletes no namespace without that label. If the namespace already exists without it, `setup`
stops and `cleanup` leaves it in place. If an earlier run left a labelled namespace, `setup`
deletes it first, so a full run never sees resources from another run or certificates uploaded
from another PKI. For a phase rerun on its own in a kept namespace, a case that needs a resource
not to exist yet first deletes any copy an earlier run left.

The suite exits non-zero when any check fails and prints every failure with its reason.
CI runs it in `.github/workflows/operator-integration-test.yml`.

## Layout

| File | |
|---|---|
| `pki.sh` | Every fixture: client CAs (root, two intermediates, a same-DN lookalike), relay CAs, client certificates (valid, renewed, extra/multi/DNS-only/no SAN, expired, not yet valid, serverAuth-only, wrong CA, same CN from another CA, self-signed, via each intermediate), front-proxy certificates, backend server certificates and gateway identities. |
| `lib.sh` | Requests, retrying checks, port-forwards and resource helpers. |
| `run.sh` | The phases below. |

Two gateways run side by side, each selecting its resources by label:

- **`mtls-g1`** keeps the gateway defaults: `client_certificate_request = "mtls_hostnames"`, header `X-WSO2-CLIENT-CERTIFICATE`, `trust_any = false`, `present_default_identity = true`.
- **`mtls-g2`** sets `client_certificate_request = "all_connections"`, header name `X-Client-Cert`, `trust_any = true` and `present_default_identity = false`. Its last phase restarts it with `mtls_hostnames` and `mtls_requires_dedicated_hostname = true`.

A backend (nginx) echoes the headers it receives on 8080, serves TLS on 8443, requires a
client certificate from the gateway identity CA on 9443, and serves a certificate for
another host on 10443.

## Coverage

| Phase | What it checks |
|---|---|
| `pool` | Each Certificate CR becomes a pool entry named after `metadata.name` (never `displayName`) with its usage and role; a leaf pooled as its own authority. |
| `client` | One authority narrowed by URI SAN against every kind of client certificate; the uniform 401 body, content type and no `WWW-Authenticate`; XFCC for an accepted certificate. `match.dnsSANs`, `uriSANs` and `dnsSANs` together, `thumbprints` in all three spellings, `match` with `thumbprints`, several entries (first match wins), a repeated authority, an aliased authority, an inherited pool (accept omitted). What an entry anchors: root only (before any entry pools the intermediate), root and intermediate bundle, intermediate only, a self-signed leaf, and a root once another entry pools the intermediate. `forwardCertificate: false`; `onFailureStatusCode`, `errorMessageFormat` (`json`, `plain`, `minimal`) and `errorMessage`. Operation-level attachment; `mtls-auth` with `basic-auth`. Forged XFCC on public and protected APIs; a relayed header without any relay entry. Which connections are asked for a certificate. |
| `lifecycle` | A new authority reaches an inheriting API and no other; deleting an authority only inherited; narrowing SANs, removing a partner and cutting over thumbprints by `kubectl apply`; deleting a certificate an accept list names (stays `Terminating` with a `DeletionBlocked` condition and Event naming the API, and is deleted within seconds once no API names it); a RestApi that reaches the gateway before the Certificate it names is deployed once the Certificate is uploaded; a client authority whose Secret changes after upload reports `Programmed` `False` while the gateway keeps the first upload, and recovers when the Secret is restored. |
| `relay` | Relay entries (plain, narrowed by `dnsSANs`, narrowed by `uriSANs`); the header believed only from a relay connection; URL-encoded PEM, base64 DER and space-joined PEM; rejected relayed certificates and a non-certificate header; the relay never named in XFCC; `forwardCertificate: false` and public APIs through the relay; accept naming a relay entry is refused; an API accepting the load balancer's own authority; removing the last relay entry turns header mode off. |
| `upstream` | `tls.identity` with and without `trustedCAs`; a wrong `trustedCAs`; `trustedCAs` alone; the listener certificate, then the role-`default` identity, presented when no identity is named; `verifyHostName` true and false; deploy-time rejections (http target, identity naming an upstream certificate, trustedCAs naming a client authority or an unknown name); an `Agent` with upstream `tls`, and one that names an identity before it is uploaded; an identity applied before its Secret exists; identity rotation by renewing its Secret, and from a certificate Secret and a key Secret renewed one after the other; deleting an identity that APIs name (the same condition and Event, then prompt deletion). |
| `admission` | Immutable `usage`, `role` and `match`; explicit `usage: upstream` and `displayName` changes on an existing CR; a changed `certificate` on an uploaded client authority, and an uploaded identity switching Secrets; inline or optional `privateKey`; `privateKey` on the wrong usage; the 100-character name limit; every role and usage mismatch; `match` without `role: relay`; an empty `match`, and empty or blank SAN lists; the `Programmed` column of `kubectl get`; the same rules through `v1alpha1`; `tls` on an inline upstream, empty `trustedCAs`, an invalid identity name; no `tls` on `LlmProvider` or `Mcp`. |
| `variant` | On `mtls-g2`: an API without a hostname over a connection without SNI; `trust_any` with the custom header name (no certificate, a wrong-CA connection, a rejected connection, rejected relayed certificates, plain HTTP); the default header name ignored; `forwardCertificate: false` under `trust_any`; `present_default_identity = false` with and without an explicit identity; `all_connections` asking a host with no API. |
| `dedicated` | `mtls-g2` restarted with `mtls_hostnames` and `mtls_requires_dedicated_hostname` (checked, so a restart that never happens is reported as such): hosts without an API are not asked, an API without its own hostname is refused, one with a hostname works, and APIs and pool entries survive the restart. |

### Two behaviours worth knowing

- **Every pooled certificate helps build chains.** The policy verifies a client certificate with every certificate in the pool available as an intermediate. Once any entry pools an intermediate, an entry holding only the root accepts a leaf sent without its chain (`B-root-06`), so the root-only checks run before the intermediate entries exist.
- **Fixtures carry key identifiers.** Leaves and intermediates have subject and authority key identifiers, as real CAs issue them. Without them a client certificate from a CA whose DN matches another pooled CA is checked against the wrong issuer.
