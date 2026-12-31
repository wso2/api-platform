# **Global Backends (phase 1, gateway) - Implementation**

# **1\. Overview**

Phase 1 adds a gateway-wide named upstream, `kind: Backend` (`apiVersion: gateway.choreolabs.com/v1`), and the routing that lets APIs use it. The gateway controller stores and validates Backends, turns each Backend revision into an Envoy cluster and publishes a Backend record to the policy engine. The policy engine decides, per request, which Backend a request goes to, or fails it closed. The work is split into pull requests that can be reviewed separately:

* **Policy SDK changes** (`sdk/core`, [wso2/api-platform#4264](https://github.com/wso2/api-platform/pull/4264)): Backend lookup, routing directives, templated-host helpers, fault codes `905008` and `960007`.
* **Gateway controller changes** ([wso2/api-platform#4265](https://github.com/wso2/api-platform/pull/4265)): the `/backends` management API, validation, storage, revisions and clusters, the delete guard, replica sync, audit, the immutable loader, and upstream references that name a Backend.
* **Policy engine changes** (#4265): resolving a request's Backend, the revision pin, templated hosts, and the fail-closed `503`.
* **CLI changes** (#4265): `ap gateway apply -f` accepts `kind: Backend`.
* **Kubernetes operator changes** ([wso2/api-platform#4529](https://github.com/wso2/api-platform/pull/4529)): the Backend CRD and its controller.
* **dynamic-endpoint v1.1.0** ([wso2/gateway-controllers#508](https://github.com/wso2/gateway-controllers/pull/508)): `targetUpstream` may name a Backend.
* **Integration tests** ([wso2/api-platform#4534](https://github.com/wso2/api-platform/pull/4534)).
* **Prerequisite fixes**: [wso2/api-platform#4592](https://github.com/wso2/api-platform/pull/4592) (keep the route's own path rewrite off a path a policy already completed, including on an API with the root context, scenario UPATH-007, and complete the bare context on a wildcard route as the route does, UPATH-008; the root-request scenario GWBE-012 depends on it) and [wso2/api-platform#4649](https://github.com/wso2/api-platform/pull/4649) (never drop a policy xDS response).

Preconditions an operator must satisfy before using the feature:

* PostgreSQL and SQL Server: apply the `backends` step in `gateway/migrations/storage/next/` before the new controller starts. Without the table the controller refuses to start. SQLite creates the table itself.
* Kubernetes: apply the Backend CRD (`gateway.choreolabs.com_backends.yaml`) before `helm upgrade`; Helm does not add a new CRD on upgrade.
* Upgrade the gateway controller and the gateway runtime together. A controller with this feature and an older policy engine send routes the engine does not understand, and an API whose upstream names a Backend then gets `503`.
* The policy engine and dynamic-endpoint v1.1.0 require `sdk/core` v0.5.6-alpha2, the release of #4264's SDK.

State of the code: the review changes of 2026-12-14 (specific column types, the `Location` header, the documented `503`s, the `960007` code, the immutable-loader test, the CLI scenarios and the Backend audit scenario) were pushed to the PRs on 2026-12-14. This document describes the code with those changes.

# **2\. Data Plane Implementation (policy SDK, policy engine, dynamic-endpoint)**

## **2.1 Backend record and revision model**

The controller publishes one lazy resource of type `Backend` per Backend over the policy xDS channel. The SDK parses it into `BackendInfo` (`sdk/core/policy/v1alpha2/backend.go`).

```
Lazy resource type "Backend" (one per Backend)
  name          metadata.name
  clusterName   backend_{name}_{revision}    cluster of the revision this record describes
  basePath      prefixed after the API context is stripped; empty is sent as "/"
  labels        metadata.labels (a custom policy may read them; built-in routing does not)
  urlTemplate   templated Backends only
  hostRule      templated Backends only: the access control's hostname rule {Mode, Hostnames}

revision  = first 12 hex characters of SHA-256(UUID || 0x00 || JSON(upstream projection))
            upstream projection = name, endpoints with weights, basePath, timeout, tls
            labels, displayName and description are not hashed
cluster   = backend_{name}_{revision}       the prefix "backend_" is reserved
CA bundle = SDS secret backend_ca:{name}_{revision}   (only when tls.trustedCAs is set)
templated = the revision gets a dynamic-forward-proxy cluster that uses the
            gateway-wide DNS cache [router.upstream.backend_dns_cache]
```

A Backend created again under a name that was deleted gets a new UUID, so its revisions never match the old ones.

## **2.2 Interfaces**

| Area | Name | Purpose |
| :---- | :---- | :---- |
| SDK lookup | `LookupBackend(name) (BackendInfo, bool)` | A policy reads a Backend record. Parsed records are cached per store version. |
| SDK record | `BackendInfo` with `Name`, `ClusterName`, `BasePath`, `Labels`, `URLTemplate`, `HostRule`; methods `Templated()`, `AllowsHost(authority)`, `MatchesLabels(map)` | What a policy may inspect before it routes. |
| SDK routing directives | `BackendName`, `BackendClusterName`, `BackendKey` on `UpstreamRequestHeaderModifications` and `UpstreamRequestModifications` | Route to a Backend; pin the revision the policy checked; supply a templated Backend's key. |
| SDK validation | `IsValidBackendName`, `IsValidBackendKey`, `ParseBackendURLTemplate`, `BackendURLTemplate.Expand` | Name rule (3-40, `^[a-z0-9]+(-[a-z0-9]+)*$`), key rule (one DNS label), template parsing and expansion. |
| SDK host check | `SetBackendHostCheck` | The policy engine registers the network access control's hostname check. Without a registered check, `AllowsHost` is false when a rule exists. |
| SDK constants | `FaultCodeBackendUnavailable = "905008"`, `FaultCodeNoBackendAvailable = "960007"`, `BackendClusterPrefix = "backend_"`, `LazyResourceTypeBackend = "Backend"` | Shared values. |
| Policy definition annotation | `x-choreolabs-backend-routing: name` or `expression` on a parameter's JSON schema | Tells the controller the parameter names Backends. `name` is a fixed target and counts for the delete guard; `expression` is a per-request choice and does not. |
| Controller to engine | Lazy resources of type `Backend`; route metadata `default_backend` | Backend records; the route's own Backend when its upstream reference names one. |
| Engine to router | Header `x-target-upstream` (cluster), header `x-target-upstream-host` (templated authority), dynamic metadata `target_upstream_base_path` | Envoy `cluster_header` routing and the path rewrite. Both headers are removed before forwarding. |
| dynamic-endpoint v1.1.0 | `targetUpstream` (the only parameter, `additionalProperties: false`, annotated `name`) | Sets `UpstreamName` and `BackendName` to the same value. |

## **2.3 Behaviour**

* **Divertible routes.** A route selects its cluster from `x-target-upstream` only when a policy on it sets a parameter annotated `x-choreolabs-backend-routing`, a policy's `systemParameters` declare one, the route's own upstream reference names a Backend, or the API has upstream definitions or a sandbox upstream (those routes already diverted). Every other route keeps its fixed cluster, so APIs that name no Backend get byte-identical route configuration. The policy conditions hold for the kinds deployed as REST APIs (RestApi, MCP proxy, LLM provider, LLM proxy). A GraphQL API's route, and an Agent's without upstream definitions, always keeps its fixed cluster: there a name set as both `UpstreamName` and `BackendName` stays an upstream name, so the request goes to the API's own upstream as in v1.0, and a directive that names only a Backend fails closed (`fixed_route`).
* **Resolution order.** `UpstreamName` and `BackendName` share one last-write-wins slot across the policy chain. For a name set as both, the engine uses the API's own upstream definition of that name, else the Backend of that name, else fails closed.
* **Binding.** A route with `default_backend` binds the request to that Backend's current record and pins the revision. A policy's choice overrides it.
* **Revision pin.** The pin comes from binding or from `BackendClusterName`. The engine routes only while the record still names the pinned cluster, otherwise it fails closed (`revision_changed`).
* **Templated Backend.** The engine expands `BackendKey` into the template and checks the host against the hostname rule. On success it sets `x-target-upstream-host`; it removes any value a client sent. An invalid key fails closed (`key_rejected`), a refused host too (`host_refused`).
* **Output.** The engine sets `x-target-upstream` to the record's cluster, records the destination for analytics, and sets `target_upstream_base_path` to the Backend's base path.
* **Body phase.** The header phase's choice is carried in the engine's own per-request state, never in metadata a policy can write. A streamed request is routed at the header phase and fails there.
* **Fail-closed answer.** Every request the engine cannot route to its Backend gets the same answer, with fault code `905008`. It never falls back to the API's own upstream or to another backend.

```http
HTTP/1.1 503 Service Unavailable
x-error-id: {error ID, a random UUID}
content-type: application/json

{"error":"Service Unavailable","message":"The request could not be processed.","error_id":"{the same error ID}"}
```

* **Router-side failures for templated Backends.** DNS failure for the expanded host maps to `101503`; DNS cache or pending-lookup overflow maps to `303001`. The cache's address filter drops every address the access control refuses.
* **dynamic-endpoint v1.1.0.** APIs keep referring to the policy as `v1`, so a gateway built with v1.1.0 applies it to existing APIs. A `targetUpstream` that names neither a definition nor a Backend is accepted at deploy and answers `503` per request until a Backend of that name exists. This changes one v1.0 case: on an API with no upstream definitions and no sandbox, v1.0 ignored such a name and sent the request to the main upstream. A GraphQL API, and an Agent with no upstream definitions, keeps that v1.0 behaviour. v1.1.0 drops space around `targetUpstream`; names otherwise match exactly, including case.

# **3\. Gateway Controller Implementation**

## **3.1 API Changes**

Five new operations on the gateway management API (`/api/management/v1`): `POST /backends`, `GET /backends`, `GET /backends/{id}`, `PUT /backends/{id}`, `DELETE /backends/{id}`. `POST` returns a `Location` header. Existing behaviour changes: a REST API's `upstream.main.ref` or `upstream.sandbox.ref` may name a Backend, the warning code `BACKEND_TEMPLATED` is added, and a certificate delete is also refused while a Backend's `tls` names the certificate. The RestApi schema is unchanged. The full contract is in the REST APIs document.

## **3.2 Request Validation**

Validation lives in `pkg/config/backend_validator.go`, `pkg/backend/service.go`, `pkg/api/handlers/backend_handler.go` and `pkg/config/api_validator.go` (all under `gateway/gateway-controller/`). Every 400 names the field at fault.

| Validation | Expected behavior |
| :---- | :---- |
| Body cannot be read or parsed as YAML or JSON | 400, "failed to parse Backend configuration" (or "Failed to read request body"), no field. |
| Body larger than 256 KiB | 413 "Request body too large". |
| A create or update would take the gateway's Backends over 8 MiB of published records together | 400, field `spec`. A write that does not grow them is allowed. |
| `apiVersion` is not `gateway.choreolabs.com/v1` | 400, field `apiVersion`. |
| `kind` is not `Backend` | 400, field `kind`. |
| `metadata.name` is not 3-40 lowercase letters and digits with single hyphens between them | 400, field `metadata.name`. |
| A label key contains whitespace | 400, field `metadata.labels`; the message names the key. |
| `spec.displayName` longer than 253 characters, or `spec.description` longer than 1023 | 400, field `spec.displayName` or `spec.description`. Limits count characters, not bytes. |
| `spec.endpoints` omitted or empty | 400, field `spec.endpoints`, "At least one endpoint is required". |
| Endpoints mix `http://` and `https://` | 400, field `spec.endpoints`. |
| An endpoint URL is unparseable or uses a scheme other than `http`/`https` | 400, field `spec.endpoints[i].url`. |
| An endpoint URL has no host name (for example `http://:8080`) | 400, field `spec.endpoints[i].url`. |
| An endpoint URL has a path, query string or fragment | 400, field `spec.endpoints[i].url`; the path belongs in `spec.basePath`. |
| An endpoint URL's port is outside 1-65535 | 400, field `spec.endpoints[i].url`. |
| An endpoint URL carries a username or password | 400, field `spec.endpoints[i].url`. |
| An endpoint weight is outside 0-100 | 400, field `spec.endpoints[i].weight`. An omitted or 0 weight counts as 1. |
| `spec.basePath` does not start with `/`, ends with `/`, or holds `?`, `#` or a space | 400, field `spec.basePath`. |
| `spec.timeout.connect` is not a duration such as `2s` or `500ms` | 400, field `spec.timeout.connect`. |
| `spec.tls` names a certificate the gateway does not have | 400, naming the `spec.tls` field. |
| `spec.tls` is set but an endpoint is `http://` | 400, field `spec.endpoints[i].url`. |
| A templated endpoint breaks the template rules (placeholder outside the first host label, no fixed label after it, a second endpoint, a path, query or user info, no room for a one-character key) | 400, field `spec.endpoints[0].url` or `spec.endpoints`. |
| An endpoint is refused by the gateway's network access control | 400, the field only, with "This URL is not permitted by the gateway's network access control." The URL is never echoed. |
| `POST` with a name that already exists | 409. |
| `PUT` whose `metadata.name` differs from `{id}` | 400, field `metadata.name`: a Backend cannot be renamed. |
| `GET`, `PUT` or `DELETE` of an unknown `{id}` | 404. |
| `DELETE` while a deployed API names the Backend as a fixed target | 409; `errors` lists each API, and the field that names the Backend for a RestApi or an Agent. |
| `DELETE` while a deployed API cannot be read, for example because a secret its templates name is gone | 409, "Can't verify that Backend '<name>' is unused: <Kind> '<api>' can't be read. Fix or undeploy it, then delete the Backend"; `errors` names the API. |
| Certificate `DELETE` while a Backend's `tls` names the certificate | 409; names each Backend and its field. |
| Any `/backends` call when the storage cannot hold Backends | 503 "Global backends are not available on this gateway". |
| RestApi deploy whose `upstream.main.ref` or `upstream.sandbox.ref` names neither an upstream definition nor an existing Backend | 400, field `spec.upstream.main.ref` or `spec.upstream.sandbox.ref`, "... and no Backend named 'orders' exists". Nothing is deployed. An undeploy is never refused for this. |
| RestApi whose upstream names a templated Backend | Accepted with warning `BACKEND_TEMPLATED` on that field. |
| `PUT` that makes templated a Backend that deployed REST APIs use as their own upstream | Accepted; the response carries a `BACKEND_TEMPLATED` warning for each such API. |
| dynamic-endpoint v1.1.0 configuration with `targetUpstream` omitted, or with any other parameter | Deploy refused (the policy schema has one required parameter and `additionalProperties: false`). |

## **3.3 Storage Model**

Each Backend is one row in a new `backends` table (`uuid`, `gateway_id`, `handle` = name, `configuration` = the full Backend as JSON bytes, timestamps) plus one `artifacts` row of kind `Backend`, written in the same transaction and joined by a foreign key with `ON DELETE CASCADE`. Backends are kept out of `builtinResourceTables` and the runtime bootstrap, because the code that reads those treats every row as an API. The `artifacts` row carries no control-plane sync status, so the control-plane push leaves Backends out. The revision is computed on read, not stored. The full DDL is in the DB schema document, §2.

## **3.4 Create / Update / Delete Request Handling**

**Create (`POST /backends`)**

1. Answer 503 if the storage cannot hold Backends.
2. Read the body through `http.MaxBytesReader` (256 KiB).
3. Parse (YAML or JSON by `Content-Type`), validate, then check every endpoint against the network access control.
4. Generate a UUIDv7. Insert the `artifacts` row and the `backends` row in one transaction; a unique violation answers 409.
5. Apply on this replica: push the revision's cluster, then publish the Backend record. Publish a `BACKEND` event with a new event ID for the other replicas.
6. Record an audit entry (`CREATE`, resource type `backend`, outcome succeeded). Answer 201 with `Location` set to the new Backend's path (for example `/api/management/v1/backends/orders`), the Backend, and any warnings in `status.warnings`.

**Update (`PUT /backends/{id}`)**

1. Load the stored Backend (404 if missing), read and validate the body as for create.
2. Refuse a `metadata.name` that differs from `{id}` (400). The storage layer repeats this check.
3. Update `configuration` and `updated_at`, and the `artifacts` row's `updated_at` and `deployed_at`, in one transaction.
4. Apply: a change to endpoints, weights, base path, TLS or timeout is a new revision. The new cluster is pushed before the record names it, and the old cluster is removed only after the record has moved. A change to labels, display name or description updates the record only.
5. Publish a `BACKEND` event, audit `UPDATE`, answer 200 with any warnings in `status.warnings`: the `tls` findings, and `BACKEND_TEMPLATED` for each deployed REST API that uses a Backend this update made templated as its own upstream.

**Delete (`DELETE /backends/{id}`)**

1. Load the stored Backend (404 if missing).
2. Compute the fixed-target references from the database, rendering each deployed API's templates first. If a deployed API cannot be read, for example because a secret its templates name is gone, answer 409 naming that API: the gateway cannot tell whether it names the Backend. Counted: a RestApi's `upstream.main.ref` and `upstream.sandbox.ref`; policy parameters annotated `name`, at API or operation level, on every kind deployed as a REST API (RestApi, MCP proxy, LLM provider, LLM proxy); an Agent's policy parameters when the Agent has upstream definitions. Not counted: an API with an upstream definition of the Backend's name, per-request (expression) choices, and values set only in gateway configuration.
3. Any reference answers 409 listing each API, its kind when not a RestApi, and the field path (given for RestApi and Agent).
4. Delete the `backends` and `artifacts` rows in one transaction, withdraw the record, then remove the cluster. Publish a `BACKEND` event, audit `DELETE`, answer 200 with `{"status":"success","message":"Backend deleted successfully","id":"orders"}`.

Invariants: no operation edits or redeploys an API. Creating a Backend never redirects an API that has an upstream definition of the same name. A Backend's name never changes. Only REST APIs may name a Backend in `upstream.main.ref` or `upstream.sandbox.ref`; other kinds reach a Backend only through a policy.

## **3.5 Error Handling**

| Condition | Status | Client-facing behaviour | Logged internally |
| :---- | :---- | :---- | :---- |
| Invalid definition | 400 | `{"status":"error","message":"Backend configuration validation failed","errors":[{"field","message"}]}` | Warn "Backend configuration invalid", with the operation and the validation errors. |
| Endpoint refused by access control | 400 | The field and a fixed message; never the URL or the resolved address. | Logged with the validation failure. |
| Body too large | 413 | "Request body too large"; the limit is not echoed. | Not logged. |
| Duplicate name | 409 | Conflict message naming the Backend. | Not logged. |
| Unknown Backend | 404 | "Backend 'orders' not found". | Not logged. |
| Delete while referenced | 409 | "Backend 'orders' is the fixed target of deployed APIs: ..." with an `errors` entry per API and field. | Not logged. |
| Storage cannot hold Backends | 503 | "Global backends are not available on this gateway". | Warn at startup: "Storage backend does not support global backends; /backends is disabled". |
| Any other failure | 500 | "Failed to create backend" (or update, delete, get). | Error "Backend operation failed" with operation, name and error. Audit records a failed change. |
| RestApi upstream names a missing Backend | 400 | Field `spec.upstream.main.ref` or `spec.upstream.sandbox.ref`, message naming the missing Backend. | As for any API validation failure. |
| RestApi deploy cannot check Backends (database error) | 400 | "... the gateway could not check for a Backend named 'orders'; try again". | As for any API validation failure. |
| Request cannot reach its Backend (missing, deleted mid-request, revision changed, key rejected, host refused) | 503 | The generic body in §2.3, with `x-error-id`; fault code `905008`. | Warn "Rejecting request: routed to a global Backend this gateway does not hold" with `error_id`, `request_id`, `phase`, `route_key`, `backend`, `revision_changed`, `key_rejected`, `host_refused`. |
| Templated host DNS failure, or DNS cache overflow | 503 | Router answer; fault codes `101503` and `303001`. | Router and engine fault logs. |
| Request during a Backend update names a cluster the router does not hold yet, or no longer holds | 503 | Envoy's own 503 (response flag `NC`, code details `cluster_not_found`). By default a client gets that 503 with no fault code from the engine. The exception is an LLM provider or proxy with a policy that reads the response body or with fault policies attached: there the engine replaces the body with an OpenAI error carrying `101599` (`policy_engine.llm_errors.enable_openai_format`, on by default). The engine classifies the 503 as a router failure, `101599` (never `905008`): fault policies see that code only when `policy_engine.fault_policies.handle_upstream_faults` is on. | Envoy access log. |

## **3.6 Concurrency, Retries and Failure Modes**

* **Startup.** The controller loads every Backend and publishes the records before the first snapshot. If loading or publishing fails (including a missing `backends` table) it logs "Refusing to start: global backends could not be loaded/published" and exits. This is a local check, not triggered by any remote peer.
* **Replicas.** Every write publishes a `BACKEND` event with a new event ID; other replicas reload that Backend by UUID and apply it. A reload that fails on a database error is not retried (follow-up: retry by UUID with backoff).
* **Guards across replicas.** The delete guard and the certificate guard are not atomic across replicas: a Backend delete racing an API deploy, or a certificate delete racing a Backend write, on different replicas, can both succeed. This matches the existing API guards. The certificate guard also counts revisions the local replica still serves, but not those another replica still serves.
* **Concurrent updates.** An update has no optimistic-concurrency check; the last committed write wins. An update racing a delete gets 404.
* **Update window.** The syncer treats a change as applied once the controller's xDS caches hold it, not once Envoy and the policy engine acknowledge it. During that window a request can get Envoy's own 503 (`NC`), but it never reaches another revision's endpoints. #4649 fixes the case where a dropped policy xDS response made the window permanent. An acknowledgement-gated cutover is a follow-up.
* **Failed publish.** A revision whose record the engine may still hold keeps its cluster until a publish succeeds without it. If sending a delete's withdrawal fails, the delete still succeeds; the record and cluster stay in service until the next Backend publish.
* **Startup cost.** Publishing at startup is quadratic in the number of Backends (follow-up: one snapshot for a large catalog).

## **3.7 Other Channels**

* **CLI.** `ap gateway apply -f orders-backend.yaml` with `kind: Backend` creates the Backend through `POST /backends`, or updates it through `PUT /backends/{name}` when one of that name exists (`BackendHandler` in `cli/src/internal/gateway/resources.go`, paths in `cli/src/utils/constants.go`). There is no dedicated `ap gateway backend` command group.
* **Immutable gateway.** The loader (`pkg/immutable/loader.go`) creates Backends in its first pass, before APIs, so file order does not matter. A Backend file on a gateway without Backend storage fails the load. An immutable gateway cannot load certificates, so a Backend whose `tls` names one fails to load, and the error names the field and the certificate. The immutable middleware refuses `POST`, `PUT` and `DELETE` with 405, including on `/backends`.
* **Kubernetes operator.** CRD `backends.gateway.choreolabs.com`, version `v1`, namespaced, with a CEL rule enforcing the name rule. `BackendReconciler` deploys the CR to the gateway its namespace and labels select, and sends the CR's labels as the Backend's labels. The finalizer `gateway.choreolabs.com/backend-finalizer` stays while the gateway answers 409, so the CR stays terminating until no API names the Backend. A RestApi refused for a missing Backend is marked not programmed with reason `BackendNotFound` and deployed again once a Backend CR of that name (in any namespace) is programmed or relabelled. A relabel that selects a different gateway deploys the Backend there and does not remove it from the previous gateway; a relabel on a CR whose last deploy failed waits for a spec change. A delete the gateway refuses with 409 is shown in the CR's `Programmed` condition message and retried every 30 seconds. A Backend name is gateway-wide, so CRs of one name in different namespaces that select the same gateway share one gateway Backend.
* **Control plane.** Backends are never pushed to the control plane in phase 1: `pkg/controlplane/sync.go` skips `KindBackend`.

# **4\. Configuration**

| Key | Type | Default | Component | Description |
| :---- | :---- | :---- | :---- | :---- |
| `router.upstream.backend_dns_cache.max_hosts` | int | 1024 (0 keeps the default) | Gateway controller, applied to the router | Distinct templated hosts the gateway resolves at once. Valid 0-65536. A request for a new host beyond the bound gets 503 until an entry expires; hosts in use are never evicted. Safe: only templated Backends use the cache. |
| `router.upstream.backend_dns_cache.host_ttl_ms` | int | 300000 (0 keeps the default) | Gateway controller, applied to the router | How long an unused host stays cached. Valid 0, or 1000-3600000. |

Existing keys whose scope grows: `controller.server.network_security.access_control` now also checks Backend endpoints and templated hosts; `[controller.audit] enabled` (off by default) now also records Backend changes. Both keys are documented in `gateway/configs/config-template.toml`, and the two new keys in `gateway/migrations/config/next.yaml`.

The feature has no enable flag: `/backends` is available whenever the configured storage supports Backends. The 256 KiB request body limit is a code constant, not configuration.

# **5\. Security Considerations**

* **Authorization**: The gateway management API authorizes by role, not OAuth2 scope. `POST`, `PUT` and `DELETE /backends` need `admin`; `GET /backends` and `GET /backends/{id}` allow `admin` and `developer` (`DefaultResourceRoles` in `cmd/controller/main.go`, mirrored by `x-basicauth-roles` in the OpenAPI). Authentication is the existing basic-auth or IDP (JWT) middleware; a route missing from the role map is refused with 403.
* **Tenant isolation**: The gateway controller has no organization. Every query filters on the controller's own `gateway_id`, which comes from its configuration, never from the request. Backends stay local to their gateway in phase 1.
* **Input handling**: Bodies are capped at 256 KiB. The validator is strict (§3.2). URL user info is refused so credentials are never stored. A refusal names fields, never URLs.
* **Outbound destinations**: Endpoints pass the shared `netguard` access control on create, update, startup and replica sync. A templated key fills one DNS label, so every host ends in the template's fixed domain; the engine checks each expanded host and the DNS cache filter drops refused addresses. A client-sent `x-target-upstream-host` is removed or overwritten.
* **Requested exceptions** (raised in #4265, not deferred in code comments): (1) no dial-time address check for fixed Backend endpoints, which Envoy re-resolves itself, the same limitation API upstream URLs have today; (2) the generated connection manager keeps `PathWithEscapedSlashesAction` at `KEEP_UNCHANGED`, a pre-existing default this feature does not change.

The full questionnaire is the Security Impact Review Questionnaire.

# **6\. Observability**

* **Logs**: Info "Backend created/updated/deleted" with name and UUID; warn "Backend configuration invalid"; warn "Backend warning" with code, field and message; error "Backend operation failed"; the engine's warn "Rejecting request: routed to a global Backend this gateway does not hold" with the fields in §3.5; startup error "Refusing to start: global backends could not be loaded/published"; startup warn when the storage cannot hold Backends. No secrets: Backends carry certificate names, not key material, and URL credentials are refused.
* **Metrics**: None new. Refused requests show as `503` with fault code `905008` in analytics and fault policies. Whether a metric or alert on the `905008` rate is needed is an open question (Specification document, §7).
* **Audit**: With `[controller.audit] enabled = true`, each successful create, update and delete writes one record with resource type `backend`, the name, the actor and the correlation ID. A failed change is recorded only when the answer is 500.

# **7\. Testing Plan**

| Test area | Required coverage |
| :---- | :---- |
| Policy SDK | Name and key rules, template parsing and expansion, host check, label matching, record parsing (`sdk/core/policy/v1alpha2/backend_test.go`). |
| Validation | Every row of §3.2 (`pkg/config/backend_validator_test.go`, `pkg/backend/backend_test.go`, `pkg/api/handlers/backend_handler_test.go`). |
| Service and syncer | Publish order, label-only updates, retained revisions, replica convergence, the delete guard for every counted kind (`pkg/backend/backend_test.go`). |
| Storage | CRUD, artifacts row, conflict, delete by UUID (`pkg/storage/backend_store_test.go`). |
| Handlers | 413, 503, `Location`, audit, certificate guard, warnings. |
| xDS and transform | One cluster per revision, CA secrets, dynamic-forward-proxy cluster, divertible routes, unchanged routes for APIs that name no Backend. |
| Policy engine | Resolution order, revision pin, templated hosts, fail-closed body, fault mapping. |
| Immutable loader | Backends before APIs; missing Backend; gateway without Backend storage (`pkg/immutable/backend_loader_test.go`). |
| Operator | CRD schema, controller, `BackendNotFound` retry, finalizer on 409. |
| Integration | GWBE-001 to GWBE-006, GWBE-008 to GWBE-010, GWBE-012 to GWBE-017 and GWAUD-005, plus the existing sandbox-routing and path-rewrite scenarios, on SQLite, PostgreSQL and SQL Server. The dynamic-endpoint suite in wso2/gateway-controllers. |
| Performance | The design's plan (request overhead; 1, 1k and 10k Backends). A first local comparison ran on 2026-12-14 with one Backend and met the request-overhead gate. The perf-lab run, 1k and 10k Backends and control-plane scale are still to do. |
| Rollback | The previous image on the new schema, with and without Backend references. Run on 2026-12-14 on SQLite and PostgreSQL (23 checks on each, all passed). Immutable mode and SQL Server are not tested. |

# **8\. Rollout**

* **Phasing**: Merge order: (1) #4592 and #4649 (the gateway release must include #4649: without it, a policy xDS response dropped under CPU starvation can leave a Backend's routes answering 503 after an update); (2) #4264, then tag `sdk/core` (done 2026-12-22: v0.5.6-alpha2); (3) #4265, which includes the policy-engine `go.mod` bump to v0.5.6-alpha2; (4) #4529 and #4534, then release the test framework; (5) wso2/gateway-controllers#508, then tag dynamic-endpoint v1.1.0 before the gateway release build and update the gateway build pins; (6) the product docs ([wso2/docs-api-platform#840](https://github.com/wso2/docs-api-platform/pull/840)) with the gateway release. Done on 2026-12-14: the review commits were pushed, the GWBE, sandbox-routing and audit scenarios and the dynamic-endpoint suite passed on the rebased code, a rollback was tested on SQLite and PostgreSQL, a first local performance comparison ran, and the threat model draft and the incident runbook were written. Before release: run the performance plan in the perf lab, including 1,000 and 10,000 Backends; get the architecture, security and peer reviews and approvals; and decide whether a `905008`-rate metric or alert is needed.
* **Default state**: On. Nothing changes for APIs that name no Backend. dynamic-endpoint v1.1.0 applies to every API that uses the policy as `v1`, which changes the one v1.0 case described in §2.3.
* **Rollback**: Before rolling back, change every API whose upstream reference names a Backend: an older controller refuses such an API at startup and, with default settings, does not start. Also change or remove every policy `targetUpstream` that names a Backend: the previous dynamic-endpoint (v1.0) ignores the Backend, so on an API with no upstream definitions and no sandbox the requests silently go to the main upstream. Rollback also restores the v1.0 behaviour for a `targetUpstream` that names nothing on an API with no upstream definitions and no sandbox: its requests reach the main upstream again instead of getting 503. The `backends` table can stay. On Kubernetes, delete the Backend CRs first while the current operator can still remove them; otherwise clear their finalizer by hand. A rollback was tested on 2026-12-14 on SQLite and PostgreSQL; immutable mode and SQL Server were not.

# **9\. Future Work**

* Acknowledgement-gated cutover, so a Backend change counts as applied only once Envoy and the policy engine acknowledge it. Closes the update window.
* A deploy-time warning when `targetUpstream` names neither an upstream definition nor an existing Backend.
* A deploy-time check that a custom policy's expression compiles (today the route answers 500, `905005`).
* Bridge `BackendName` to the Python policy executor.
* An `ap gateway backend` command group (create, list, get, delete).
* Atomic reference guards across replicas, and a certificate guard that sees revisions other replicas still serve.
* Retry a replica's reload of a Backend after a database error.
* Publish a large catalog at startup in one snapshot.
* Dial-time address checks for API upstreams and fixed Backend endpoints (exception 1), and path canonicalization defaults (exception 2).
* Certificate loading on an immutable gateway.
* Operator: remove a Backend from the previous gateway when a relabel selects a different gateway.
* Phase 2 (control plane), phase 3 (other API kinds' upstreams, Kubernetes HTTPRoute references, Backends in the config dump, expression selection over upstream definitions) and phase 4 (per-Backend resilience).
