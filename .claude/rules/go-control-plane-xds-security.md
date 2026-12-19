---
paths:
  - "gateway/**"
  - "event-gateway/**"
  - "kubernetes/**"
---

# Rule: Go xDS / Envoy Control-Plane Security

xDS/policy-xDS gRPC servers (`gateway/gateway-controller/pkg/xds`, `pkg/policyxds`), generated Envoy listener/HCM config (`pkg/xds/translator.go`), and the Envoy admin interface (`gateway/gateway-runtime/router/config/envoy-bootstrap.yaml`, `docker-entrypoint.sh`, Helm/K8s manifests). xDS is a security control plane: a spoofed stream can push routes that bypass auth or reach internal upstreams, and snapshots carry API-key hashes, subscriptions and policy chains for every tenant. Same severity as `authentication_authorization.md`. Directive numbers are cited from code; keep them stable.

1. **TLS + mTLS on every xDS server by default.** `Enabled: true` with `tls.RequireAndVerifyClientCert`. With TLS disabled and a non-loopback bind, refuse to start (GO-AUTH-011). Plaintext is acceptable only when controller and runtime share loopback.
2. **Authorize every stream, not just authenticate it.** In `OnStreamOpen`/`OnStreamRequest`, take the verified peer identity (cert SAN or SPIFFE ID) and reject anything not on an explicit allowlist (`codes.PermissionDenied`). A callback that only logs the peer is no authorization. A plaintext peer is accepted only when the server was built with the validated loopback exception.
3. **No inline private keys in xDS resources.** Reference listener certs and keys via `TlsCertificateSdsSecretConfig`, never `inline_bytes` in an LDS `Listener`.
4. **Envoy admin is off by default.** The shipped bootstrap has no `admin:` block. The entrypoint injects one only when `ROUTER_ADMIN_ENABLED=true`. `ROUTER_ADMIN_HOST` defaults to `127.0.0.1` and may be widened (e.g. `0.0.0.0` in docker-compose/IT) only where the deployment's network boundary (compose network, pod netns, `NetworkPolicy`) already limits reach. When enabled, point `flags_path`/the runtime disk layer at a read-only mount so `/runtime_modify` is inert. Never publish the admin port through a `Service`, `Ingress` or `NodePort`, whether or not it's enabled. A `NetworkPolicy` is defense-in-depth on top of that, not instead of it.
5. **Resource-limit every xDS server.** `MaxRecvMsgSize`, `MaxSendMsgSize` and `MaxConcurrentStreams` (`go-network-service-hardening.md` directive 2).
6. **Canonicalize paths before matching.** Every generated `HttpConnectionManager` sets `NormalizePath: true`, `MergeSlashes: true` and an explicit `PathWithEscapedSlashesAction` (`UNESCAPE_AND_REDIRECT` or `REJECT_REQUEST`), on the main, WebSub-internal and dynamic-forward-proxy listeners alike. Test that a new listener type can't omit it.
