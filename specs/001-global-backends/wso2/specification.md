# **Global Backends (phase 1, gateway) - Specification**

# 1. Scope

Today each API carries its own copy of its backend's URL, TLS settings and timeout. When ten APIs share one backend, changing it means editing and redeploying ten APIs. The built-in dynamic routing policy can only target upstream definitions declared inside the same API, and it fails silently in two cases: a target that names no definition deploys fine and every request then gets an empty 503; and on an API with no upstream definitions and no sandbox the policy is ignored and requests reach the main upstream.

A **Backend** is a named upstream that the gateway holds once, outside any API. APIs refer to it by name. A change to the Backend reaches every API that routes to it, with no API edit or redeploy.

**In scope**

* The Backend resource on the gateway: create, list, read, replace and delete, with validation, network access control and audit.
* Three ways for an API to reach a Backend: a REST API's own main or sandbox upstream reference; the built-in dynamic-endpoint policy's fixed `targetUpstream` (policy version 1.1.0); and a custom policy built on the policy SDK, per request.
* Templated Backends, whose host carries a key a custom policy supplies.
* Guards: a Backend that a deployed API names as a fixed target cannot be deleted; a certificate a Backend names cannot be deleted.
* Every gateway channel: management API, `ap` CLI, immutable gateway files, Kubernetes operator, multiple controller replicas.
* Storage on SQLite, PostgreSQL and SQL Server, with an upgrade step.

**Out of scope**

* **Control plane (phase 2).** platform-api and the portal will create, show and deploy Backends per gateway or to all gateways, refuse to delete a Backend while it is deployed, refuse deploys to older gateways, and order a Backend's deploy before an API that names it (that last point is still open). In phase 1 Backends stay local to each gateway.
* **Per-request expression routing in the built-in dynamic-endpoint policy.** Decided at the phase-1 demo review on 2026-12-10: the built-in policy keeps one fixed-target parameter, and per-request routing is a custom policy's job. The reference implementation ([wso2/gateway-controllers#414](https://github.com/wso2/gateway-controllers/pull/414), `policies/dynamic-endpoint` with the expression parameters) is kept for reference and will not be merged. `dynamic-backend-router` is only the example name of a custom policy built from it; it is in no public repository.
* **Phase 3:** Backend references from other API kinds' upstreams; Kubernetes HTTPRoute references to Backends; Backends in the config dump; expression selection over an API's own upstream definitions.
* **Phase 4:** per-Backend resilience (health checks and outlier detection first, then circuit breakers; retries after a design spike).
* Routing to arbitrary URLs supplied by the client, and choosing a Backend from the request body.
* A label filter on the Backend list, and a dedicated `ap gateway backend` command group.

# 2. Scenarios

## 2.1 Manage a gateway-wide Backend (Priority: P1)

A platform team defines a backend once on the gateway: its name, endpoints, weights, base path, connection timeout, TLS settings and labels. They list, read, replace and delete it later.

**Why this priority**: Every other story needs a Backend to exist.

**Independent test**: Create, read, list, replace and delete a Backend through the gateway's management interface, and check each field and each refusal. No API is needed.

**Acceptance scenarios**

1. **Given** an administrator and a valid Backend definition, **When** they create it, **Then** the gateway stores it and answers 201. The answer holds the Backend and the location of the new Backend.
2. **Given** a Backend named `orders`, **When** an administrator creates another Backend named `orders`, **Then** the gateway refuses it as a conflict (409).
3. **Given** a definition with an invalid name, mixed `http` and `https` endpoints, an endpoint without a host, an endpoint URL with a username or password, or a wrong kind or version, **When** it is submitted, **Then** the gateway refuses it (400) and names each field at fault.
4. **Given** the gateway's network access control denies an endpoint's destination, **When** the Backend is created or replaced, **Then** the gateway refuses it (400). The answer names the field, never the URL.
5. **Given** a user with only the developer role, **When** they list or read Backends, **Then** they succeed. **When** they create, replace or delete one, **Then** they are refused.
6. **Given** a Backend `orders`, **When** an administrator replaces it with a definition whose name is `orders-v2`, **Then** the gateway refuses it (400): a Backend cannot be renamed.
7. **Given** a request body larger than the gateway's limit, **When** it is sent to create or replace a Backend, **Then** the gateway refuses it as too large (413).

## 2.2 Use a Backend as an API's own upstream (Priority: P1)

An API developer names a shared Backend as the API's main or sandbox upstream instead of copying its URL into the API.

**Why this priority**: This is the most direct way to share one backend across many APIs, and it needs no policy.

**Independent test**: Deploy an API whose main upstream reference names a Backend. Check the 400 before the Backend exists, the routing after it exists, and the precedence of the API's own upstream definition.

**Acceptance scenarios**

1. **Given** no upstream definition and no Backend named `orders`, **When** an API whose main upstream reference is `orders` is deployed, **Then** the gateway refuses it (400). The answer names `spec.upstream.main.ref` and says no Backend of that name exists, and nothing is deployed.
2. **Given** a Backend `orders` with no base path, **When** the same API is deployed and called, **Then** the request reaches the Backend with the API-relative path, for example `/items`.
3. **Given** a Backend `orders` with base path `/v1`, **When** the API with context `/orders/v1.0` is called at `/orders/v1.0/items`, **Then** the Backend receives `/v1/items`.
4. **Given** an API that has its own upstream definition named `orders`, **When** a Backend `orders` also exists, **Then** the API's requests go to its own definition, never to the Backend.
5. **Given** a templated Backend, **When** an API names it as its upstream, **Then** the API deploys with a `BACKEND_TEMPLATED` warning on that field. The requests that use that upstream get the generic 503, unless a custom policy supplies a valid key.
6. **Given** an API of a kind other than REST API, **When** its upstream reference names a Backend, **Then** the reference is treated as naming one of the API's own definitions, as before.

## 2.3 Change a Backend without touching the APIs that use it (Priority: P1)

Operations change a Backend's endpoints, weights, TLS settings, timeout or base path once. Every API that routes to it follows, with no API edit or redeploy.

**Why this priority**: This is the problem the feature exists to solve.

**Independent test**: With an API routed to a Backend, replace the Backend's endpoints, then call the API and confirm the new endpoints receive the traffic. The API's stored configuration stays unchanged.

**Acceptance scenarios**

1. **Given** an API that routes to Backend `orders`, **When** an administrator replaces the Backend's endpoint URL, **Then** the API's later requests reach the new endpoint, and the API is neither edited nor redeployed.
2. **Given** a Backend update in progress, **When** requests arrive, **Then** no request combines one version's base path with another version's endpoints.
3. **Given** a change to a Backend's labels or display name only, **When** it is applied, **Then** no new revision is made and routing is unchanged.

## 2.4 The gateway protects Backends that APIs depend on (Priority: P2)

A platform team cannot delete a Backend that a deployed API names as a fixed target. They also cannot delete a certificate that a Backend's TLS settings name.

**Why this priority**: Without the guard, one delete would break every API that names the Backend.

**Independent test**: Deploy an API that names a Backend. Try to delete the Backend, then delete the API and try again.

**Acceptance scenarios**

1. **Given** a deployed API whose `spec.upstream.main.ref` names Backend `orders`, **When** an administrator deletes `orders`, **Then** the gateway refuses (409). It lists the API and the field, and the API keeps serving.
2. **Given** a deployed API whose dynamic routing policy's `targetUpstream` names `orders`, **When** an administrator deletes `orders`, **Then** the gateway refuses (409) and names the API and the policy field.
3. **Given** the only API that named `orders` is deleted, **When** the administrator deletes `orders`, **Then** the delete succeeds (200).
4. **Given** an API with its own upstream definition named `orders`, **When** the Backend `orders` is deleted, **Then** that API does not block the delete.
5. **Given** a Backend whose TLS settings name a certificate, **When** an administrator deletes that certificate, **Then** the gateway refuses (409) and names the Backend.

## 2.5 Route to a fixed Backend with the built-in dynamic routing policy (Priority: P2)

An API developer sends every request of an API, or of one operation, to a named Backend through the built-in dynamic-endpoint policy's `targetUpstream` parameter (policy version 1.1.0).

**Why this priority**: It lets one operation of an API use a shared Backend. It also turns the policy's two silent failures into clear ones.

**Independent test**: Attach the policy with `targetUpstream` naming a Backend that does not exist yet. Call the API, create the Backend, then call it again.

**Acceptance scenarios**

1. **Given** an API whose policy's `targetUpstream` names `tenant-b`, and no Backend or definition of that name, **When** the API is deployed, **Then** the deploy succeeds. **When** it is called, **Then** the answer is 503 with the message `The request could not be processed.` and an `x-error-id` header. The response carries no code; fault policies see the failure as 905008.
2. **Given** the Backend `tenant-b` is then created, **When** the API is called, **Then** the request reaches the Backend under the Backend's base path, with no API redeploy.
3. **Given** the API has an upstream definition named `tenant-b`, **When** the API is called, **Then** the request goes to that definition, as in policy version 1.0.
4. **Given** a policy configuration with any parameter other than `targetUpstream`, **When** it is deployed, **Then** the gateway refuses it.

Scenarios 1 and 2 do not apply to a GraphQL API, or to an Agent with no upstream definitions: those ignore `targetUpstream` and keep their fixed upstream (see "Behaviour change" under Edge Cases).

## 2.6 Route per request through a custom policy (Priority: P3)

A platform team routes each request to a Backend chosen from the request context, for example a tenant header or a token claim. They do this with a custom policy built on the policy SDK. The same mechanism serves templated Backends, whose host carries a key that the policy supplies, such as `https://api-{env}.example.com`.

**Why this priority**: The built-in policy does not route per request (decided at the phase-1 demo review, 2026-12-10). Teams that need it build a custom policy from the reference implementation (wso2/gateway-controllers#414), for example under the name `dynamic-backend-router`.

**Independent test**: Build a gateway with a custom policy that sets a Backend name per request. Check that requests reach the chosen Backend, and that an unknown or refused choice gets the generic 503.

**Acceptance scenarios**

1. **Given** a custom policy that chooses Backend `tenant-acme` for a request, **When** that Backend exists, **Then** the request reaches it. A Backend created later is reachable with no API redeploy.
2. **Given** the chosen Backend does not exist, was deleted during the request, or changed after the policy checked it, **When** the request is routed, **Then** the answer is the generic 503 (905008). The log records the Backend name and the reason under the error ID.
3. **Given** a templated Backend, **When** a policy supplies no valid key, or a key whose host the access control denies, **Then** the request gets the generic 503 and never reaches any host.
4. **Given** a client sends the internal header that carries a templated host, **When** the request is routed, **Then** the gateway removes or overwrites it, so a client can never choose the host.

## 2.7 Manage Backends through every gateway channel (Priority: P3)

Operations manage Backends the same way as other gateway resources: with the `ap` CLI; as files on an immutable gateway; as Kubernetes custom resources through the gateway operator; and on gateways with several controller replicas.

**Why this priority**: Phase 1 targets on-premises gateways, which use all of these channels.

**Independent test**: Apply a Backend file with the CLI. Start an immutable gateway with Backend and API files. Apply a Backend resource and a REST API resource on Kubernetes in either order. Change a Backend on one replica and route through another.

**Acceptance scenarios**

1. **Given** a Backend file, **When** it is applied with `ap gateway apply -f`, **Then** the Backend is created, or updated if one of that name exists.
2. **Given** an immutable gateway whose artifact directory holds an API and the Backend it names, **When** the gateway starts, **Then** it creates the Backends before the APIs, so the API serves from the start.
3. **Given** a REST API resource whose upstream names a Backend resource not yet applied on Kubernetes, **When** it is reconciled, **Then** it is marked not programmed with reason `BackendNotFound`. It is deployed again once the Backend resource is programmed.
4. **Given** a Backend resource whose delete the gateway refuses (409), **When** it is deleted on Kubernetes, **Then** it stays terminating until no API names it.
5. **Given** two controller replicas, **When** a Backend is changed through one, **Then** the other applies the change too.

## 2.8 Audit Backend changes (Priority: P3)

A security officer sees who created, replaced or deleted a Backend, in the same audit outputs as other gateway resources.

**Why this priority**: The delivery checklist requires audit records for changes to new resources.

**Independent test**: With audit enabled, create, replace and delete a Backend, and read the audit output.

**Acceptance scenarios**

1. **Given** audit is enabled, **When** a Backend is created, replaced or deleted, **Then** one record per change is written, with resource type `backend`, the Backend's name and the user.
2. **Given** audit is enabled, **When** a change is refused with 400, 404 or 409, **Then** no record is written. A change that fails with an internal error is recorded as failed.
3. **Given** audit is disabled (the default), **When** Backends change, **Then** nothing is recorded.

## Edge Cases

* **Same name.** An API has an upstream definition with the same name as a Backend. The API's definition always wins, for upstream references and for `targetUpstream`. Creating a Backend never redirects such an API.
* **Undeploy.** An API whose reference names a missing Backend is never blocked from being undeployed.
* **In-flight change.** A Backend is deleted, or changes revision, while a request is being routed to it. The request gets the generic 503 (revision changed, or deleted during the request). It never reaches the wrong endpoints.
* **Update window.** During a Backend update, the router and the policy engine apply the change at different moments. A request can briefly get the router's own 503 (no fault code from the engine by default, except an OpenAI error body with `101599` on an LLM provider or proxy with a policy that reads the response body or with fault policies attached; fault policies see `101599`, never `905008`, only when `handle_upstream_faults` is on). No bound on this window is specified (§7).
* **Templated hosts.** A key expands to a host that does not resolve, resolves only to refused addresses, or does not fit in the full DNS cache. The request gets a 503.
* **Missing table.** A gateway on PostgreSQL or SQL Server starts without the Backends table. The controller refuses to start.
* **Storage without Backend support.** The storage cannot hold Backends. Every Backend operation answers 503 "Global backends are not available on this gateway".
* **Behaviour change.** An existing API uses dynamic-endpoint v1 with no upstream definitions and no sandbox, and its `targetUpstream` names nothing. With v1.1.0 it gets 503 (fault code 905008), where v1.0 sent the request to the main upstream (§7). This applies to REST APIs, MCP proxies and LLM providers and proxies. A GraphQL API, and an Agent with no upstream definitions, has one fixed upstream and keeps the v1.0 behaviour: `targetUpstream` is ignored there.
* **Rollback.** A gateway is rolled back to a release without Backends while an API's upstream reference names a Backend. The older controller refuses that API at startup and, with its default settings, does not start. Such APIs must be changed first.
* **Replica races.** A Backend delete races an API deploy, or a certificate delete races a Backend write, on different replicas. The guards are not atomic across replicas. This is a known limitation, the same as the existing API guards.
* **Per-request choices.** A Backend chosen only per request by a custom policy, or named only by a gateway-config default, does not block a delete. Those requests get 503 afterwards.
* **Immutable gateway with TLS.** An immutable gateway cannot load certificates. A Backend whose TLS names one fails to load, and the error names the field and the certificate.

# 3. Requirements

| ID | Requirement | Priority | Notes |
| :---- | :---- | :---- | :---- |
| FR-001 | Administrators MUST be able to create, list, read, replace and delete Backends. A Backend is a named upstream held by one gateway and available to every API on that gateway. | Must | §2.1 |
| FR-002 | A Backend name MUST be 3-40 characters of lowercase letters and digits, with single hyphens between them. It MUST be unique on its gateway and MUST NOT change after creation. | Must | §2.1 |
| FR-003 | A Backend definition MUST support: one or more endpoints, each with a relative weight from 0 to 100 (an unset or 0 weight counts as 1); an optional base path; an optional connection timeout; optional TLS settings (a client identity, trusted CAs and host-name verification); an optional display name (up to 253 characters) and description (up to 1023 characters); optional labels. | Must | §2.1 |
| FR-004 | The system MUST refuse an invalid Backend definition and name each field at fault. This covers: the wrong kind or version; an invalid name; endpoints that mix schemes; an endpoint without a host, or with a path, query, fragment, username or password; a base path that holds `?`, `#` or a space; TLS settings that name certificates the gateway does not have. | Must | §2.1 |
| FR-005 | The system MUST check every Backend endpoint against the gateway's network access control on create, on replace, at startup and on replica sync. A refused endpoint MUST be reported by field, never by URL. A stored Backend that the access control does not permit MUST NOT be served. | Must | §2.1. No dial-time check for fixed endpoints (requested exception, §7). |
| FR-006 | Only administrators MUST be able to change Backends. Administrators and developers MUST be able to read them. | Must | §2.1 |
| FR-007 | The system MUST refuse a Backend request body larger than its limit. It MUST refuse a create or replace that would take the gateway's Backends over their combined size limit. | Must | §2.1. The body limit is 256 KiB, and the combined limit is 8 MiB of published records; both are fixed in code (§7). |
| FR-008 | Every Backend operation MUST answer "service unavailable" when the gateway's storage cannot hold Backends. | Must | Edge cases |
| FR-009 | A REST API's main or sandbox upstream reference MUST be able to name a Backend. This applies only when the API has no upstream definition of that name. An upstream definition of that name MUST always take precedence over a Backend. | Must | §2.2 |
| FR-010 | The system MUST refuse to deploy an API whose upstream reference names neither one of its upstream definitions nor an existing Backend. The refusal MUST name the field. The system MUST NOT refuse an undeploy for this reason. | Must | §2.2 |
| FR-011 | Only REST APIs MUST be able to name a Backend in their upstream reference. Other API kinds keep references to their own definitions only. | Must | §2.2. Other kinds reach a Backend only through a policy. A GraphQL API, and an Agent with no upstream definitions, has one fixed upstream, so a policy cannot route it to a Backend. |
| FR-012 | The built-in dynamic routing policy (version 1.1.0) MUST accept a Backend name in its fixed-target parameter. The API's own upstream definition of that name MUST take precedence. A name that matches neither MUST be accepted at deploy and MUST fail closed per request until a Backend of that name exists. A GraphQL API, and an Agent with no upstream definitions, ignore the parameter and keep their fixed upstream. The policy MUST accept no other parameter. | Must | §2.5 |
| FR-013 | The policy SDK MUST let a custom policy: look up a Backend by name; route a request to it, optionally pinned to the revision the policy checked; supply a key for a templated Backend; check a templated host against the gateway's access control. | Must | §2.6. The SDK also exposes a Backend's labels to custom policies. |
| FR-014 | A Backend MAY be templated. It then has exactly one endpoint, and the first label of that endpoint's host holds a placeholder that its author names. The key a policy supplies MUST fill that one DNS label only. A client MUST NOT be able to choose the host. | May (templating); Must (its constraints) | §2.6 |
| FR-015 | An API whose upstream names a templated Backend MUST deploy with a warning on that field. Its requests MUST fail closed unless a policy supplies a valid key. | Must | §2.2 |
| FR-016 | The number of distinct templated hosts the gateway resolves at once MUST be bounded, with an operator-configurable bound and expiry. A request beyond the bound MUST fail rather than evict hosts in use. | Must | §2.6 |
| FR-017 | Every request that the policy engine cannot route to its Backend MUST get the same answer: status 503, a generic message, and an error ID in a header and in the body. Such a request MUST NOT fall back to the API's own upstream or reach any other backend. The log MUST record the Backend name and the reason under the error ID. Router-side failures answer differently: a templated host's DNS failure or DNS cache overflow gets the router's 503 (fault codes `101503`, `303001`), and a request during a Backend update can get Envoy's own 503 (response flag `NC`). By default a client gets that 503 with no fault code from the engine. The exception is an LLM provider or proxy with a policy that reads the response body or with fault policies attached: there the engine replaces the body with an OpenAI error carrying `101599` (`policy_engine.llm_errors.enable_openai_format`, on by default). The engine classifies the 503 as a router failure, `101599` (never `905008`): fault policies see that code only when `policy_engine.fault_policies.handle_upstream_faults` is on. Neither reaches another backend. | Must | §2.5, §2.6 |
| FR-018 | A change to a Backend MUST take effect for every API that routes to it, without editing or redeploying those APIs. | Must | §2.3 |
| FR-019 | A change to a Backend's endpoints, weights, base path, TLS settings or timeout MUST create a new revision. Each request MUST be served by one revision only. A change to labels or display name only MUST NOT create a revision. | Must | §2.3 |
| FR-020 | The system MUST refuse to delete a Backend that a deployed API names as a fixed target, in its upstream reference or a fixed-target policy parameter. The refusal MUST list each API, and the field for a REST API or an Agent. An API with an upstream definition of the same name MUST NOT block the delete. The system MUST also refuse the delete while a deployed API cannot be read, because it cannot tell whether that API names the Backend. | Must | §2.4 |
| FR-021 | The system MUST refuse to delete a certificate that a Backend's TLS settings name, and MUST name the Backend. | Must | §2.4 |
| FR-022 | The system MUST store Backends on every supported database engine. An existing database MUST be upgradable by a provided, re-runnable step. The controller MUST refuse to start when its database lacks the Backends table. | Must | Edge cases |
| FR-023 | A Backend change made through one controller replica MUST be applied by every other replica. In phase 1, a replica whose reload fails on a database error is not retried; it applies the change only when a reload for a later change to that Backend succeeds. | Must | §2.7 |
| FR-024 | An immutable gateway MUST load Backend files and create Backends before APIs, so the order of the files does not matter. | Must | §2.7 |
| FR-025 | The CLI MUST create or update a Backend from a file. | Must | §2.7 |
| FR-026 | The Kubernetes operator MUST sync Backend resources to the selected gateway. It MUST retry a REST API refused for a missing Backend once that Backend is programmed. It MUST keep a Backend resource while the gateway refuses its delete. | Must | §2.7 |
| FR-027 | When audit is enabled, the system MUST record each Backend create, replace and delete with resource type `backend`. | Must | §2.8 |
| FR-028 | In this phase, Backends MUST stay local to their gateway: the gateway MUST NOT push them to the control plane. | Must | §1 |

# 4. Key Entities

| Entity / Term | Definition |
| :---- | :---- |
| Backend | A named upstream held by one gateway (`kind: Backend`, `apiVersion: gateway.choreolabs.com/v1`). It has a name, optional labels, a display name and description, endpoints with weights, a base path, a connection timeout and TLS settings. APIs refer to it by name. Zero or more per gateway; owned by the gateway's administrators. |
| Backend revision | One version of a Backend's routing settings (endpoints, weights, base path, TLS settings, timeout). A request is served by a single revision. Each revision has its own router cluster. |
| Templated Backend | A Backend whose single endpoint has a placeholder in the first host label, for example `https://api-{env}.example.com`. It is reachable only when a policy supplies a key. |
| Backend record | What routing policies read about a Backend: its name, current revision, base path, labels, and for a templated Backend the URL template and host rule. |
| Fixed-target reference | A deployed API field that names a Backend: an upstream reference or a fixed-target policy parameter. It is what the delete guard counts. |
| Upstream definition | An entry in an API's own `upstreamDefinitions`. It always wins over a Backend of the same name. |
| Audit record | One entry per Backend change: the action, resource type `backend`, the name, the actor and the outcome. |
| Administrator / developer | The gateway management API's `admin` and `developer` roles. |

# 5. Success Criteria

| ID | Outcome | Target |
| :---- | :---- | :---- |
| SC-001 | Changing a Backend's endpoints requires no edit or redeploy of the APIs that route to it, in every tested routing path: upstream reference, fixed policy target and custom policy. | Zero API edits or redeploys. |
| SC-002 | Deploy attempts whose upstream reference names a missing Backend are refused with the field named, and none leaves a deployed API behind. | 100% of attempts. |
| SC-003 | Delete attempts on a Backend that a deployed API names as a fixed target are refused, listing every such API (and the field, for a REST API or an Agent), and the APIs keep serving. | 100% of attempts. |
| SC-004 | Every request the policy engine cannot route to a Backend gets the identical generic answer with an error ID; the router-side failures in FR-017 are excluded. | Zero empty-body answers from the engine and zero requests sent to another backend in the tests. |
| SC-005 | APIs that name no Backend behave exactly as before, except the documented dynamic-endpoint change (a REST API, MCP proxy, or LLM provider or proxy with no upstream definitions and no sandbox whose `targetUpstream` names nothing now gets 503 instead of reaching its main upstream; a GraphQL API, and an Agent without upstream definitions, ignore `targetUpstream` and are unchanged): their generated routing configuration is unchanged, and the existing dynamic routing and sandbox-routing scenarios pass unchanged. | No change. |
| SC-006 | The Backend scenarios pass on every supported database engine. | All three engines (SQLite, PostgreSQL, SQL Server). |
| SC-007 | No request mixes two revisions of a Backend. | Zero requests reach one revision's endpoints with another revision's base path. |
| SC-008 | A Backend can be managed through each channel (management API, CLI, immutable files, Kubernetes). | Each channel covered by a passing test. |
| SC-009 | With audit enabled, each successful Backend create, replace or delete yields one audit record in every configured output. | Exactly one record per change per output. |

Performance success criteria are not set yet (§7).

# 6. Assumptions

* Backends are curated by gateway administrators, as API upstream URLs are today, and the network access control bounds where they can point. - If non-administrators could write Backends, any API on the gateway could be pointed at any permitted destination.
* The controller and the router runtime of a gateway are upgraded together. - With a newer controller and an older policy engine, an API whose upstream names a Backend gets 503.
* Operators of PostgreSQL and SQL Server gateways apply the provided step before they upgrade; SQLite gateways upgrade automatically. - Without the table the controller refuses to start.
* The SQLite table is created in the 6-to-7 schema step, which `main` added but has not released. - If a release ships schema version 7 without the table, SQLite gateways upgrading from it never get the table and refuse to start; the step must then move to 7-to-8.
* The policy SDK is released as `sdk/core` v0.5.6-alpha2 (tagged 2026-12-22). The policy engine and dynamic-endpoint v1.1.0 require that version.
* APIs refer to the dynamic routing policy by major version (`v1`). - A gateway built with version 1.1.0 applies it to existing APIs, so the behaviour change in the edge cases reaches them without any action.
* When several policies in a chain set a target, the last one wins, and a routing policy is placed last among routing policies. - An earlier policy's choice is overridden by a later one.

# 7. Open Questions

| Question | Owner | Target date | Status |
| :---- | :---- | :---- | :---- |
| Performance targets. The design's performance plan sets relative gates, for example "within ±3% of v1.0 targetUpstream" for request overhead, and flat behaviour across 1, 1,000 and 10,000 Backends; control-plane gates are to be "set from the first run". A first local comparison (2026-12-14, one laptop, one Backend) met the request-overhead gate; the perf-lab run, 1,000 and 10,000 Backends and control-plane scale are not measured yet. Confirm the data-plane gates and set the control-plane and time-to-routable targets. Blocks release. | Gateway team lead (to be named) | Not set | Open |
| Update window. During a Backend update a request can get the router's own 503 (no fault code from the engine by default, except an OpenAI error body with `101599` on an LLM provider or proxy with a policy that reads the response body or with fault policies attached; fault policies see `101599`, never `905008`, only when `handle_upstream_faults` is on) while the router and the policy engine catch up. Is an unbounded, brief window acceptable for phase 1, or is the acknowledgement-gated cutover a release blocker? | Gateway team lead (to be named) | Not set | Open |
| dynamic-endpoint behaviour change. APIs that relied on v1.0 ignoring an unknown `targetUpstream` start getting 503 after the upgrade. The policy docs carry an upgrade note, but the change is not yet agreed with the leads or measured on existing deployments. Accept, measure first, or mitigate? | Product and gateway leads (to be named) | Not set | Open |
| Control plane (phase 2): should platform-api refuse to deploy an API until the Backend it names is deployed to that gateway, with the portal offering to deploy the missing Backend first? | Control-plane team (to be named) | Not set | Open |
| Should the feature be hidden or qualified for gateways managed through the control plane until phase 2, since users there cannot create Backends before then? | Product lead (to be named) | Not set | Open |
| Is a metric or alert needed for the rate of `905008` answers? Only logs and the error code exist today. | Gateway team lead (to be named) | Not set | Open |
| The Backend request body limit (256 KiB) is a code constant, and so is the combined limit on a gateway's Backends (8 MiB). `.claude/rules/file-access.md` (directive 5) asks for a configuration-sourced limit with a safe default. Keep the constant (it matches the subscription handlers) or make it configurable? | Security reviewer (to be named) | Not set | Open |
| Two exceptions were requested instead of being fixed: no dial-time address check for fixed Backend endpoints (`.claude/rules/ssrf-prevention.md`, directive 2), and `PathWithEscapedSlashesAction` left at `KEEP_UNCHANGED` (`.claude/rules/go-control-plane-xds-security.md`, directive 6). Are they approved, with owners and dates for the follow-ups? | Security reviewer (to be named) | Not set | Open |
| The new endpoints inherit two existing behaviours of the shared authentication middleware: with no authentication method configured it treats every request as an authenticated admin (`.claude/rules/authentication_authorization.md`, GO-AUTH-011), and it returns different 401 bodies for missing and failed credentials (`.claude/rules/error-handling.md`, directive 4). Accept for this feature and track separately? | Security reviewer (to be named) | Not set | Open |
| The `backends` table has no `data_version`, `created_by` or `updated_by` column and no `organization_uuid` (DB schema rules R2-ORG-FK, R5-AUDIT-SET and R5-DATA-VERSION). Confirm these choices for a gateway per-kind table. | DB schema approver (to be named) | Not set | Open |
| When the gateway cannot read its database while checking an API's upstream reference for a Backend, the deploy is answered with 400 ("try again") rather than a server error. Is 400 the intended status? | Gateway team lead (to be named) | Not set | Open |
| Rollback was tested on 2026-12-14 on SQLite and PostgreSQL: the previous image on the new schema, with and without Backend references (23 checks on each, all passed). Immutable mode and SQL Server were not tested. Is that enough for the rollback instructions? | Gateway team (to be named) | Not set | Open |
| Kubernetes: Backend resources are namespaced but a Backend name is gateway-wide. Two Backend resources of the same name in different namespaces that select the same gateway update one gateway Backend, the last reconcile winning, as other management-API kinds do. Is that acceptable, or should the operator refuse the second? | Operator maintainer (to be named) | Not set | Open |
| GWBE-016 changes a Backend and then routes through APIs that use it, by `upstream.main.ref` and by `targetUpstream`. No integration scenario covers the custom-policy routing path (those scenarios were retired with the per-request built-in routing), so that part of SC-001 rests on unit tests and a scripted end-to-end walkthrough kept outside the repository. Is that enough evidence for SC-001? | QA lead (to be named) | Not set | Open |
