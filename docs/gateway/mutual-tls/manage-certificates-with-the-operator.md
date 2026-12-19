# Manage certificates with the Kubernetes operator

On Kubernetes, the gateway operator uploads the certificates in `Certificate` resources to the gateway, and `RestApi` and `Agent` resources refer to them by name. This page shows a `Certificate` for each kind of pool entry, how an API refers to them, and what you can change after a certificate is uploaded.

For what each kind of entry is for, see [Mutual TLS](index.md). For the same tasks through the management API, see [Manage certificates](manage-certificates.md).

## Before you start

- **Apply the CRDs from the operator chart you run.** Helm doesn't update CRDs on an upgrade. See [Upgrading from an earlier operator](#upgrading-from-an-earlier-operator).
- **Point each resource at a gateway.** A `Certificate` reaches the gateways whose `APIGateway` `spec.apiSelector` matches it, the same way a `RestApi` does. The examples use the label `gateway.api-platform.wso2.com/target: gateway-1`.
- **Keep PEM in Secrets.** `spec.certificate` can be inline, but a Secret keeps certificates out of the resource, and renewing a gateway identity's Secret rotates the identity on the gateway. Other usages can't change after upload; see [Change or rotate a certificate](#change-or-rotate-a-certificate). A private key must come from a Secret. You can apply a `Certificate` before its Secret exists, for example together with the cert-manager `Certificate` that issues it: the operator uploads it once the Secret is created.

## How a certificate is named

The gateway names each certificate after the resource's `metadata.name`. That is the name `tls.identity`, `tls.trustedCAs` and an `mtls-auth` `accept[].ca` use. `spec.displayName` is a label the control plane shows, and isn't sent to the gateway.

- **Length:** `metadata.name` can be at most 100 characters, the gateway's limit. A longer name is rejected when you create the resource. A `Certificate` an earlier operator already reconciled keeps working whatever its name length.
- **One namespace per gateway:** names are shared by every usage on a gateway. Two `Certificate` resources with the same name in different namespaces that reach the same gateway collide, and the second upload fails with `409`.

`kubectl get certificates.gateway.api-platform.wso2.com` shows each resource's usage, role and whether it is programmed on its gateway. Use the full name: where cert-manager is installed, as the gateway chart requires, `certificates` alone means cert-manager's `Certificate`.

## Add a client authority

A client authority issues your callers' certificates. Set `usage: downstream`:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: partner-a
  labels:
    gateway.api-platform.wso2.com/target: gateway-1
spec:
  displayName: Partner A client CA
  usage: downstream
  certificate:
    valueFrom:
      name: partner-a-ca
      key: ca.crt
```

`role` defaults to `client`, so you can leave it out. An API accepts the authority only if its `mtls-auth` policy names it in `accept`, or leaves `accept` out.

## Add a relay entry for a load balancer

A relay entry identifies a load balancer that terminates TLS and relays the caller's certificate in a header. Set `role: relay`, and optionally narrow it with `match`:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: edge-lb
  labels:
    gateway.api-platform.wso2.com/target: gateway-1
spec:
  displayName: Edge load balancer CA
  usage: downstream
  role: relay
  match:
    dnsSANs: [lb.example.com]
  certificate:
    valueFrom:
      name: edge-lb-ca
      key: ca.crt
```

`match` takes `dnsSANs`, `uriSANs`, or both, each with at least one SAN, and only a relay entry takes it. An empty `match` is rejected; leave `match` out instead.

## Add a gateway identity

A gateway identity is the certificate and private key the gateway presents to a backend that requires mutual TLS. Set `usage: identity` and take both from a Secret. A `kubernetes.io/tls` Secret, such as one cert-manager issues, holds the chain in `tls.crt` and the key in `tls.key`:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: gateway-billing
  labels:
    gateway.api-platform.wso2.com/target: gateway-1
spec:
  displayName: Gateway identity for billing
  usage: identity
  certificate:
    valueFrom:
      name: gateway-billing-tls
      key: tls.crt
  privateKey:
    valueFrom:
      name: gateway-billing-tls
      key: tls.key
```

`privateKey` is required for `usage: identity` and not allowed for any other usage. It can't be an inline `value`, and its Secret reference can't be `optional`. Add `role: default` to make this the identity presented to backends whose upstream definition names no `tls.identity`. See [Present a default identity](connect-to-backends-with-mtls.md#present-a-default-identity).

## Add an upstream trust certificate

An upstream trust certificate is one the gateway trusts when it verifies a backend's certificate. `usage` defaults to `upstream`, so a `Certificate` without it is one:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: Certificate
metadata:
  name: billing-ca
  labels:
    gateway.api-platform.wso2.com/target: gateway-1
spec:
  displayName: Billing backend CA
  certificate:
    valueFrom:
      name: billing-ca
      key: ca.crt
```

It joins the gateway-wide trust bundle. An upstream definition can list it in `trustedCAs` to trust only the listed certificates for that backend.

## Use the certificates from an API

A `RestApi` names the certificates by their `metadata.name`. The `tls` block goes on an `upstreamDefinitions` entry, and the `mtls-auth` policy names client authorities in `accept`:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: billing-api
  labels:
    gateway.api-platform.wso2.com/target: gateway-1
spec:
  displayName: billing-api
  version: v1.0
  context: /billing
  upstreamDefinitions:
    - name: billing-backend
      upstreams:
        - url: https://billing.internal:8443
      tls:
        identity: gateway-billing      # Certificate gateway-billing
        trustedCAs: [billing-ca]       # Certificate billing-ca
  upstream:
    main:
      ref: billing-backend
  policies:
    - name: mtls-auth
      version: v0
      params:
        accept:
          - ca: partner-a              # Certificate partner-a
  operations:
    - method: GET
      path: /invoices
```

- **Only on upstream definitions:** `tls` isn't accepted on an inline `upstream.main` URL, and every target of a definition with `tls` must use `https://`.
- **RestApi and Agent:** an `Agent` takes the same `tls` block on its `upstreamDefinitions`. `LlmProvider` and `Mcp` don't.
- **Checked at deploy:** the gateway rejects the API if a name doesn't exist or has the wrong usage, for example `partner-a is a backend trust certificate (usage: upstream); accept takes usage: downstream authorities`. The error is in the `RestApi` status.
- **Apply them in any order:** an API that reaches the gateway before a certificate it names is deployed as soon as that `Certificate` is uploaded, without you editing the API. You can apply certificates and APIs together, for example from one directory.

`tls.verifyHostName` defaults to `true`. See [Connect to backends with mutual TLS](connect-to-backends-with-mtls.md) for what each `tls` field does.

## Change or rotate a certificate

- **Usage, role and match are fixed.** The gateway can't change them after upload, so the API server rejects the change, for example `usage is immutable; delete and recreate the Certificate to change it`.
- **A gateway identity rotates in place.** When the chain or key in its Secret changes, such as on a cert-manager renewal, or when the resource points at a different Secret, the operator sends the new chain and key to the gateway. The name and every reference stay the same, and new connections to the backend present the new identity. A change to the Secret's labels or annotations alone isn't sent.
- **A failed rotation recovers on its own.** If the gateway rejects a rotation, for example because the certificate and key are in two Secrets and only one has been renewed so far, the operator tries again when either Secret changes.
- **Other usages can't change after upload.** The gateway can't update a client authority, a relay entry or an upstream trust certificate. Once one is uploaded, the API server rejects a change to its `certificate`: `certificate cannot change after upload except for usage identity`. If the Secret it reads changes instead, the `Certificate` reports `Programmed` `False` with a message that the certificate changed after it was uploaded, and the gateway keeps the certificate it has. The operator finds the change by comparing the Secret with `status.uploadedSHA256`, a SHA-256 of what it uploaded. Restore the Secret, or replace the certificate: add a `Certificate` under a new name, move the APIs to it, and delete the old one.
- **Deleting a certificate an API names waits.** The gateway refuses to delete an entry while a deployed API refers to it, and the `Certificate` stays in `Terminating` until no API names it. Its `DeletionBlocked` condition and a warning Event give the gateway's reason, including which APIs refer to it (`kubectl describe certificates.gateway.api-platform.wso2.com <name>`). Once you delete or update the last of those APIs, the `Certificate` is deleted within seconds.

## Upgrading from an earlier operator

Upgrade the operator and apply its new CRDs in the order the operator chart's upgrade steps give for the release you start from, then wait for the rollout to finish before you create or change resources that use `usage`, `role`, `match`, `privateKey` or upstream `tls`.

- **Existing resources keep working.** A `Certificate` without `usage` is `usage: upstream`, and the operator doesn't upload an already uploaded certificate again. It records the certificate the resource resolves to at the upgrade in `status.uploadedSHA256`, and from then on reports a change to it as described in [Change or rotate a certificate](#change-or-rotate-a-certificate).
- **A certificate can't change after upload any more, except a gateway identity.** An earlier operator accepted a changed `certificate` on an uploaded client authority or upstream trust certificate and didn't send it to the gateway. The API server now rejects that change.
- **Earlier uploads keep their names.** An earlier operator named each certificate after its `displayName`. Those certificates keep that name on the gateway. To refer to one by its `metadata.name`, delete the `Certificate` and apply it again.
- **An earlier operator doesn't know the new fields.** If it reconciles a new `RestApi` or `Agent` first, it writes the resource back without its `tls` block, so apply the resource again after the upgrade. A new `Certificate` that uses the new fields waits: the API server refuses the earlier operator's write, and the certificate is uploaded once the new operator takes over.

## Related topics

- [Manage certificates](manage-certificates.md): the same pool entries through the management API.
- [Authenticate clients with certificates](authenticate-clients-with-certificates.md): the `mtls-auth` policy that names client authorities.
- [Connect to backends with mutual TLS](connect-to-backends-with-mtls.md): what each upstream `tls` field does.
