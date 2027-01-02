# Rule: Go xDS / Envoy Control-Plane Security Standards

## Context & Scope

Apply whenever writing, refactoring, or reviewing Go (`.go`) code in `gateway-controller` or `gateway-runtime` that constructs/serves an xDS gRPC server speaking to Envoy or the policy-engine runtime (`pkg/xds`, `pkg/policyxds`), generates Envoy bootstrap/listener/HCM configuration (`pkg/xds/translator.go`), or configures the Envoy admin interface (`gateway-runtime/router/config/envoy-bootstrap.yaml`).

xDS is itself a security control plane, not just config distribution: a spoofed or unauthenticated xDS channel can push arbitrary listener/cluster/route config to every data-plane instance — including routes that bypass authn/authz or upstreams reaching internal-only services. An unauthenticated Envoy admin interface allows live traffic reconfiguration and full runtime/config disclosure, including TLS private keys when embedded inline (`inline_bytes`) rather than via SDS — Envoy's default secret redaction doesn't cover inline key bytes outside the SDS path. Treat every directive here at the same severity tier as `authentication_authorization.md`.

## Directives

1. **TLS + mTLS mandatory for every xDS gRPC server, never config-optional in production.** Every xDS/policy-xDS server (`:18000`/`:18001`-style) must default to `Enabled: true` with `tls.RequireAndVerifyClientCert`, not TLS-disabled-by-default. If TLS is disabled and the listener binds anywhere other than loopback, refuse to start (fatal error, per GO-AUTH-011's fail-closed pattern) — plaintext is acceptable only when controller and runtime are strictly co-located on loopback.
2. **Authenticate AND authorize every xDS stream — mTLS alone is not authorization.** In `OnStreamOpen`/`OnStreamRequest`, extract the verified peer identity (cert SAN or SPIFFE ID) and reject any stream not on an explicit allowlist for the expected runtime/policy-engine node. A callback that only logs the peer with no accept/reject decision is equivalent to no authorization — any client completing the handshake (including a leaked/over-broad cert) gets the full snapshot, which routinely contains API-key hashes, subscription data, and full policy chains for every tenant.
3. **Never embed private key material inline in an xDS resource.** Serve the downstream listener's cert/key via a `TlsCertificateSdsSecretConfig` reference — never `inline_bytes` in the LDS `Listener` resource. An inline key means a single successful LDS request (from any peer clearing directives 1-2) exfiltrates the private key directly.
4. **The Envoy admin interface must never be reachable over the network by default, and never unauthenticated when it is.** It exposes full runtime config, TLS material, and endpoints that stop the process, so the static/bootstrap config ships with no `admin:` block at all — what the interface binds is decided by the entrypoint, never baked into the shipped bootstrap. Two bindings are permitted, and only these two:

   * **A unix domain socket, by default.** `admin.address.pipe` with `mode: 384` (0600), owned by the container user. This is the default posture: it is not a port, nothing outside the container can reach it in any configuration, and it is what the container's own health check and its graceful drain on SIGTERM use — both run inside the container, so neither needs a credential. The socket is permitted on by default precisely because it removes the network from the question; the earlier "no admin block at all" wording predates it and is satisfied in substance by a binding that no peer can address.
   * **A TCP listener, only on an explicit opt-in** (a `ROUTER_ADMIN_ENABLED`-style flag consumed by the entrypoint). It must not move the admin interface onto the port; it must be an ordinary HTTP listener that authenticates the caller and forwards to the socket above. Bind it to `ROUTER_ADMIN_HOST`, defaulting to `127.0.0.1`; it may be widened (e.g. `0.0.0.0` in docker-compose/IT environments where the admin API must be reachable from another container) when the deployment's own network boundary — a docker-compose network, pod network namespace, or `NetworkPolicy` — already restricts who can reach it, and that widening is never a substitute for the opt-in. The listener serves plain HTTP: once widened beyond loopback, expose it only on a trusted, isolated network or through an encrypted channel.

     The listener is for reading. It must refuse `/drain_listeners`, `/logging`, `/heap_dump` and `/peak_heap_dump` with a `direct_response` 403 ahead of its catch-all route; the shutdown drain, and an operator who troubleshoots inside the container, call the socket directly and do not need the routes.

   **Authenticate that listener with the native `envoy.filters.http.basic_auth` filter**, credentials from an htpasswd file where possible so none passes through the environment. Starting it with no credential configured must be a startup failure, not an open endpoint; authentication is on by default, and an explicit `ROUTER_ADMIN_AUTH_ENABLED=false`-style opt-out may waive it for a local development stack, and must log that it did. Never put a credential, even hashed, in the generated config: it is passed to Envoy with `--config-yaml`, so it would show in the process's command line.

   **Restrict the admin interface itself with `admin.allow_paths`,** not only the listener in front of it. Allowlist the health, drain and read-only views the image needs, plus `/logging`, `/heap_dump` and `/peak_heap_dump` for troubleshooting a running Router over the socket, and nothing else, so endpoints such as `/quitquitquit` and `/runtime_modify` are refused on the socket and the listener alike. This sets which endpoints are served; it is not a process isolation boundary, which requires separate container users. Note that `allow_paths` entries are matched against the path, so `/runtime` must be `exact` — a `prefix` there also admits `/runtime_modify`. Where `/runtime_modify` is reachable at all, point `flags_path` at a read-only mount so it is inert.

   **Never provision a `Service`/`Ingress`/`NodePort` exposing the admin port** — true whether or not the TCP listener is currently enabled, and true regardless of `ROUTER_ADMIN_HOST`. Don't treat a `NetworkPolicy` as a substitute; it is defense-in-depth on top of, not instead of, the Service never publishing the port.

5. **Resource-limit every xDS gRPC server.** Set `grpc.MaxRecvMsgSize`, `grpc.MaxSendMsgSize`, and `grpc.MaxConcurrentStreams` explicitly on every construction (see `go-network-service-hardening.md` directive 2) — unbounded defaults let one client exhaust memory or the stream-slot budget other clients depend on.
6. **Canonicalize request paths before any route/policy/authz match downstream.** Every generated `HttpConnectionManager` must set `NormalizePath: true`, `MergeSlashes: true`, and an explicit `PathWithEscapedSlashesAction` (`UNESCAPE_AND_REDIRECT` or `REJECT_REQUEST`). Unset, Envoy matches routes/policy/authz against an un-normalized path (`//`, `/./`, `/../`, `%2F`), desynchronizing the selected route from what the operator's policy was written against — the same bypass class as GO-AUTH-004, applied to generated Envoy config. Apply identically across the main listener, any WebSub-internal listener, and any dynamic-forward-proxy HCM; test that a new listener type can't silently omit it.
7. **No deferring a violation behind a code comment.** Never resolve a gap in xDS auth, admin-interface hardening, or path canonicalization by adding a `// TODO`/`FIXME`-style comment and shipping it anyway — a comment does not authenticate a stream or bind an admin port to loopback. Fix it before merging, or raise the gap explicitly for an approved exception rather than leaving it annotated in the source.

## Example

```go
// BAD: logs the peer but never makes an accept/reject decision — no authorization at all.
func (cb *serverCallbacks) OnStreamOpen(ctx context.Context, id int64, typ string) error {
    log.Infof("xDS stream opened: id=%d type=%s", id, typ)
    return nil
}

// GOOD: verified peer identity checked against an explicit allowlist; anything
// else is rejected. allowPlaintextLoopback is only ever true when the server
// was constructed with the validated loopback-plaintext exception (directive 1).
var allowedNodeIdentities = map[string]bool{
    "spiffe://cluster.local/ns/gw-perf/sa/gateway-runtime": true,
}

func (cb *serverCallbacks) OnStreamOpen(ctx context.Context, id int64, typ string) error {
    p, ok := peer.FromContext(ctx)
    if !ok {
        return status.Error(codes.Unauthenticated, "no peer information")
    }
    tlsInfo, isTLS := p.AuthInfo.(credentials.TLSInfo)
    if !isTLS || len(tlsInfo.State.PeerCertificates) == 0 {
        if cb.allowPlaintextLoopback {
            return nil
        }
        return status.Error(codes.Unauthenticated, "no client certificate presented")
    }
    identity := extractSPIFFEID(tlsInfo.State.PeerCertificates[0])
    if !allowedNodeIdentities[identity] {
        logger.Warn("xDS stream rejected: unrecognized node identity", "identity", identity)
        return status.Error(codes.PermissionDenied, "node identity not authorized for this snapshot")
    }
    return nil
}
```

```yaml
# BAD: a TCP admin binding in the shipped bootstrap. Every peer that can reach
# the pod's network namespace — a sidecar, a debug container — can reach it, and
# loopback-binding does not change that. It is also unrestricted: any caller can
# read /config_dump or stop the process with /quitquitquit.
admin:
  address:
    socket_address: { address: 127.0.0.1, port_value: 9901 }
```

```yaml
# GOOD: the default binding the entrypoint renders — a 0600 unix socket, so no
# peer can address it at all, restricted to the endpoints the image needs. The
# health check and the shutdown drain use it from inside the container.
# "/runtime" is exact on purpose: a prefix would also admit /runtime_modify.
admin:
  address:
    pipe: { path: /var/run/api-platform/envoy-admin.sock, mode: 384 }
  allow_paths:
    - exact: "/ready"
    - exact: "/runtime"          # a prefix would also admit /runtime_modify
    - exact: "/stats"            # a "/stats" prefix would also admit the mutating
    - prefix: "/stats?"          #   /stats/recentlookups/{clear,enable,disable}
    - prefix: "/stats/prometheus"
    - prefix: "/clusters"        # prefixes, because entries match the query string too
    - prefix: "/listeners"
    - prefix: "/server_info"
    - prefix: "/certs"
    - prefix: "/memory"
    - prefix: "/config_dump"
    - prefix: "/drain_listeners"
    - exact: "/logging"          # the socket only; the levels are in the query string
    - prefix: "/logging?"
    - exact: "/heap_dump"        # the socket only
    - exact: "/peak_heap_dump"   # the socket only
```

```bash
# GOOD: the shipped bootstrap carries no admin: block at all; a TCP listener is
# added only on an explicit opt-in. The listener authenticates and forwards to
# the socket above — it never moves the admin interface onto the port.
# It binds ROUTER_ADMIN_HOST as configured, defaulting to 127.0.0.1; see
# directive 4 for the network boundary required before widening that.
if [ "${ROUTER_ADMIN_ENABLED}" = "true" ]; then
  # A credential is required; starting the listener without one is a startup
  # failure, never an open endpoint. An explicit opt-out may waive this for a
  # local development stack, and must log that it did.
  ADMIN_AUTH_FILTER=""
  if [ "${ROUTER_ADMIN_AUTH_ENABLED}" = "false" ]; then
    echo "WARN: admin listener accepts every caller (ROUTER_ADMIN_AUTH_ENABLED=false)" >&2
  elif [ -n "${ROUTER_ADMIN_HTPASSWD_FILE}" ]; then
    ADMIN_AUTH_FILTER="
                  - name: envoy.filters.http.basic_auth
                    typed_config:
                      \"@type\": type.googleapis.com/envoy.extensions.filters.http.basic_auth.v3.BasicAuth
                      users: {filename: \"${ROUTER_ADMIN_HTPASSWD_FILE}\"}"
  else
    echo "FATAL: ROUTER_ADMIN_ENABLED=true requires a credential" >&2; exit 1
  fi

  # An ordinary listener that authenticates and forwards to the admin socket.
  # It does NOT bind the admin interface to the port: `admin.address` stays the
  # pipe above, and admin_cluster is what carries the request to it.
  STATIC_LISTENERS="
    - name: admin_listener
      address:
        socket_address: {address: ${ROUTER_ADMIN_HOST}, port_value: ${ROUTER_ADMIN_PORT}}
      filter_chains:
        - filters:
            - name: envoy.filters.network.http_connection_manager
              typed_config:
                \"@type\": type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager
                stat_prefix: admin_proxy
                normalize_path: true
                merge_slashes: true
                path_with_escaped_slashes_action: REJECT_REQUEST
                route_config:
                  name: admin_route
                  virtual_hosts:
                    - name: admin
                      domains: [\"*\"]
                      routes:
                        # Read-only from the network: these are for the socket.
                        - match: {prefix: \"/drain_listeners\"}
                          direct_response: {status: 403}
                        - match: {prefix: \"/logging\"}
                          direct_response: {status: 403}
                        - match: {prefix: \"/heap_dump\"}
                          direct_response: {status: 403}
                        - match: {prefix: \"/peak_heap_dump\"}
                          direct_response: {status: 403}
                        - match: {prefix: \"/\"}
                          route: {cluster: admin_cluster}
                http_filters:${ADMIN_AUTH_FILTER}
                  - name: envoy.filters.http.router
                    typed_config:
                      \"@type\": type.googleapis.com/envoy.extensions.filters.http.router.v3.Router
"
  STATIC_CLUSTERS="
    - name: admin_cluster
      type: STATIC
      connect_timeout: 1s
      load_assignment:
        cluster_name: admin_cluster
        endpoints:
          - lb_endpoints:
              - endpoint: {address: {pipe: {path: ${ROUTER_ADMIN_SOCKET_PATH}}}}
"
fi
```

```yaml
# Also required whenever the admin interface is enabled: runtime_modify
# disabled via a read-only flags_path, so an already-authorized reach to the
# admin API still can't rewrite runtime config.
layered_runtime:
  layers:
    - name: static_layer
      static_layer: {}
    - name: disk
      disk_layer:
        symlink_root: /etc/envoy/runtime  # Read-only mount — no /runtime_modify effect
```

> **Verification Checklist before outputting code:**
> * Does an xDS/policy-xDS gRPC server default to TLS-disabled, or allow a plaintext bind to a non-loopback address without refusing to start?
> * Does a stream callback only log the peer without an accept/reject decision against an identity allowlist?
> * Is any private key composed as `inline_bytes` inside an xDS resource, instead of an SDS secret reference?
> * Does the shipped bootstrap carry an `admin:` block, or does the default binding use anything other than a `mode: 384` unix socket?
> * Does the opt-in move the admin interface onto a TCP port instead of adding an authenticating listener that forwards to that socket — can that listener start with no credential configured, and does it forward `/drain_listeners`, `/logging`, `/heap_dump` or `/peak_heap_dump` instead of refusing them?
> * Does the admin interface omit `admin.allow_paths`, leaving `/quitquitquit` served to every caller of the socket? Entries match the path *including* its query string, so check two traps: `/runtime` by `prefix` also admits `/runtime_modify`, and `/stats` by `prefix` also admits the mutating `/stats/recentlookups/{clear,enable,disable}`.
> * Does a `Service`/`Ingress`/`NodePort` publish the admin port, regardless of whether the interface is currently enabled?
> * Does an xDS gRPC server construction omit `MaxRecvMsgSize`/`MaxSendMsgSize`/`MaxConcurrentStreams`?
> * Does the xDS translator generate an HCM without `NormalizePath`/`MergeSlashes`/`PathWithEscapedSlashesAction` set, on every listener type?
> * Is a gap in this rule "resolved" by a `// TODO`/`FIXME`-style comment instead of an actual fix or an explicitly raised, approved exception?
