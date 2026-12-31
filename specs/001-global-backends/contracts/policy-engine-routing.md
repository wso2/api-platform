# Contract: Policy-engine routing to Backends

**Delivered in**: wso2/api-platform#4265. The SDK side is in `policy-sdk.md`.

This contract is between three parties:

- the gateway controller, which builds the Envoy routes, the clusters and the policy-engine
  route configuration;
- the policy engine (`gateway/gateway-runtime/policy-engine/internal/kernel`);
- the router (Envoy).

## 1. Which routes can reach a Backend (controller → router)

A route is **divertible** when any of these holds:

- a policy on it sets a parameter annotated `x-choreolabs-backend-routing`;
- a policy's `systemParameters` declare one;
- the route's own upstream reference names a Backend;
- the API has upstream definitions or a sandbox upstream. These routes already diverted before
  this feature.

A divertible route:

- selects its cluster from the request header `x-target-upstream` (Envoy `cluster_header`);
- removes `x-target-upstream` before forwarding.

A route that is not divertible keeps its fixed cluster. APIs that name no Backend get unchanged
route configuration.

The two policy conditions hold for the kinds deployed as REST APIs (RestApi, MCP proxy, LLM
provider, LLM proxy). A GraphQL API's route, and an Agent's without upstream definitions, is
never divertible. On such a route:

- a name set as both `UpstreamName` and `BackendName` (dynamic-endpoint's `targetUpstream`) stays
  an upstream name, so the request goes to the API's own upstream, as in v1.0;
- a directive that names only a Backend fails closed (section 4, `fixed_route`).

When any templated Backend exists, the route configuration also:

- enables the dynamic forward proxy filter;
- removes `x-target-upstream-host` before forwarding.

## 2. What the engine receives (controller → engine)

| Input | Carried as | Meaning |
|---|---|---|
| Backend records | Lazy resources of type `Backend` over the policy xDS channel | One record per Backend: name, cluster of the current revision, base path, labels, and for templated Backends the URL template and host rule. |
| The route's own Backend | Route metadata `default_backend` | Set when the route's upstream reference names a Backend and the API has no upstream definition of that name. |
| The API's upstream definitions | Route metadata (upstream definition paths) | Lets the engine resolve the API's own definition before a Backend. |
| Host check | Registered with `policy.SetBackendHostCheck` | The network access control's hostname check. It uses the same `netguard` rule as the controller, compiled once and cached. |

Ordering guarantees from the controller:

- A new revision's cluster is pushed to the router before the record names it.
- The old revision's cluster is removed only after the record has moved.
- A label-only change updates the record only.
- Records follow the xDS snapshots that were actually applied.
- A revision whose record the engine may still hold keeps its cluster until a publish succeeds
  without it.

## 3. How the engine resolves a request

1. **Binding.** A route with `default_backend` binds the request to that Backend's current
   record. Policies see it as the route's default upstream, and the request is pinned to that
   revision. If the Backend is missing at binding, the route has no default upstream.
2. **Policy directives.** `UpstreamName` and `BackendName` share one last-write-wins slot. A
   policy's choice overrides the route's own Backend.
3. **Resolution.** For a name set as both `UpstreamName` and `BackendName`, the order is:
   1. the API's upstream definition of that name;
   2. else the Backend of that name;
   3. else fail closed (section 4).
4. **Revision pin.** The pin comes from binding or from `BackendClusterName`. The engine routes
   only while the record still names the pinned cluster. Otherwise it fails closed with
   `revision_changed`.
5. **Templated Backend.** The engine expands `BackendKey` into the template and checks the host
   against the host rule.
   - When both pass, it sets `x-target-upstream-host` to the expanded authority.
   - It removes any value a client sent or a policy set for any other target.
   - An invalid key fails closed with `key_rejected`; a refused host with `host_refused`.
6. **Output.**
   - The engine sets `x-target-upstream` to the record's cluster.
   - It records the actual destination for analytics (`CurrentUpstreamKey`).
   - It sets the dynamic metadata `target_upstream_base_path` to the Backend's base path. An empty
     base path is sent as `/`, so the router's path rewrite keeps the API-relative path.
7. **Body phase.** The engine carries the header phase's choice into the body phase in its own
   per-request state, never in metadata a policy can write.
   - A header-phase choice of a Backend the gateway lacks becomes final only when no buffered body
     phase follows.
   - A streamed request is routed at the header phase and fails at once.

## 4. Fail-closed answer (engine → client)

Every request the engine cannot route to its Backend gets the same answer:

```http
HTTP/1.1 503 Service Unavailable
x-error-id: <uuid>
content-type: application/json

{"error":"Service Unavailable","message":"The request could not be processed.","error_id":"<uuid>"}
```

- The fault code is `905008` (`FaultCodeBackendUnavailable`), with fault type upstream and
  direction request. The terminal reason is `TerminalReasonBackendUnavailable`.
- The engine logs a warning with `error_id`, `request_id`, `phase`, `route_key`, `backend`,
  `revision_changed`, `key_rejected`, `host_refused` and `fixed_route`. The log covers all six
  causes:
  - the Backend is missing;
  - the Backend was deleted during the request;
  - its revision changed;
  - the key was rejected;
  - the host was refused;
  - the route has one fixed upstream, and a policy named only a Backend.
- The response carries no fault code: fault policies see `905008`, the client sees the body
  above.
- The request is never sent to the API's own upstream or to another backend.

## 5. Router-side failures for templated Backends

These answers come from the router, not the engine, so the engine maps them for fault handling:

| Router outcome | Fault code |
|---|---|
| DNS resolution failure for the expanded host | `101503` (`FaultCodeUpstreamUnreachable`) |
| DNS cache or pending-lookup overflow | `303001` (`FaultCodeUpstreamUnavailable`) |

The DNS cache is `[router.upstream.backend_dns_cache]`, with `max_hosts` 1024 and `host_ttl_ms`
300000 by default. Its address filter drops every address that the access control's address rules
refuse.

## 6. Known gaps (follow-ups in #4265)

- **Update window.** The syncer treats a change as applied once the controller's xDS caches hold it,
  not once Envoy and the engine have acknowledged it. During a Backend update, a request can get
  Envoy's own 503 (`NC`), but it never reaches another revision's endpoints. By default a client
  gets that 503 with no fault code from the engine. The exception is an LLM provider or proxy with a
  policy that reads the response body or with fault policies attached: there the engine replaces the
  body with an OpenAI error carrying `101599` (`policy_engine.llm_errors.enable_openai_format`, on
  by default). The engine classifies the 503 as a router failure, `101599` (never `905008`): fault
  policies see that code only when `policy_engine.fault_policies.handle_upstream_faults` is on.
  The fix is an ACK-gated cutover, a follow-up. #4649 fixes the case where a dropped policy xDS
  response made this window permanent.
- **Python executor.** `BackendName` is not bridged to the Python policy executor.
- **Version skew.** A controller with this feature and an older policy engine send routes that the
  engine does not understand. An API whose upstream names a Backend then gets 503. Upgrade the
  controller and the runtime together.
