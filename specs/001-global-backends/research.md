# Research: Global Backends (phase 1)

These decisions come from the full design's decision table (D1–D21, as of 2026-12-10), its
revision log, the 2026-12-10 review of the phase-1 demo, and the review changes of 2026-12-14.
Each entry follows the plan template: Decision, Rationale, Alternatives considered.
"Status: Open" marks the one decision not yet made.

## D1. Resource name

- **Decision**: `kind: Backend`, with `spec.endpoints`, called "Backends" in the UI. Revised
  2026-11-17.
- **Rationale**: The team review preferred a name that says what it is, and `endpoints` for the
  list of URLs.
- **Alternatives considered**: `kind: Endpoint` with `spec.upstreams` ("Global endpoints", the
  earlier name); `UpstreamEndpoint`.

## D2. How APIs reach Backends

- **Decision**: Three ways. Revised 2026-12-02.
  - The API's own `upstream.main.ref` or `upstream.sandbox.ref` names a Backend, with no policy.
  - dynamic-endpoint's fixed `targetUpstream` names one.
  - A custom policy chooses one per request.
  The RestApi schema is unchanged.
- **Rationale**: An API can use a shared Backend as its own upstream without a policy, and the
  schema keeps its shape.
- **Alternatives considered**: A new `backendRef` field on the API upstream; policies only.

## D3. New policy or the existing one

- **Decision**: Extend dynamic-endpoint to v1.1.0, additively. It keeps its name and its one
  parameter, `targetUpstream`. Per-request routing is a custom policy that declares
  `x-choreolabs-backend-routing`. The reference implementation is wso2/gateway-controllers#414
  (`policies/dynamic-endpoint` with the expression parameters); `dynamic-backend-router` is only
  the example name of a custom policy built from it, and is in no public repository. Revised
  2026-12-10, after the phase-1 demo.
- **Rationale**: The demo review kept the built-in policy to one fixed-target parameter. The
  gateway hard-codes no policy name, so a custom policy gets the same routes and delete guard.
- **Alternatives considered**: Per-request routing in the built-in policy (the design until
  2026-12-10); a separate built-in routing policy.

## D4. Policy parameters

- **Decision**: dynamic-endpoint keeps only `targetUpstream`, which may also name a Backend (D18).
  The reference custom policy takes `targetUpstream`, `backendExpression` (CEL over the request
  context), `availableBackends`, `onNoMatch` and `backendKeyExpression`. Revised 2026-12-10.
- **Rationale**: One parameter keeps the built-in policy simple. Expression routing lives where it
  can change without a gateway release.
- **Alternatives considered**: A typed value source like advanced-ratelimit's `keyExtraction`;
  one mode parameter with sub-objects. Earlier revisions:
  - `backendExpression`, `backendSelector` and `onMissingValue` in dynamic-endpoint (2026-11-18);
  - a separate `targetBackend` (2026-11-17);
  - `targetEndpoint`, `endpointHeader`, `endpointSelector` and `onMissingHeader` (before that).

## D5. Which Backends an expression may select

- **Decision**: Those listed in `availableBackends`, by exact name or by name pattern (`orders-*`).
  The list is required, and no entry allows every Backend. Labels only organize Backends. Revised
  2026-12-02.
- **Rationale**: An API owner must name what a request can reach. A pattern that matches
  everything would make every future Backend reachable.
- **Alternatives considered**: Any Backend on the gateway by default; a label selector
  (`backendSelector`, the 2026-11-18 design).
- **Note**: The design says "routing never reads labels". The code and the OpenAPI let a custom
  policy read them (`MatchesLabels`). See plan.md, "Contradictions found".

## D6. A value that can't be routed

- **Decision**: 503, with one generic response for every cause. Revised 2026-12-02.
  - The engine answers the generic 503 for a Backend it can't route to. The fault code is
    905008, which the response does not carry.
  - A custom policy records its own rejection with the shared policy code. The code now has this
    as `FaultCodeNoBackendAvailable = 960007`; the design says 960006.
- **Rationale**: A caller can't tell a missing Backend from one the API may not reach. No
  enumeration.
- **Alternatives considered**: 400 with one response (the 2026-11-18 design); 404 for an unknown
  name; falling back to the default upstream.

## D7. No value (custom policy)

- **Decision**: `onNoMatch`. It also covers a value that names no allowed Backend.
  - `reject`, the default, answers 503.
  - `fallback` uses the fixed target, else the route's own upstream.
  Revised 2026-12-10, with the move to a custom policy.
- **Rationale**: Rejecting by default makes a missing value visible.
- **Alternatives considered**: Fall back by default (`onMissingValue`, earlier `onMissingHeader`).

## D8. Precedence

- **Decision**: The expression's value, then the fixed target, then the route default.
  `BackendName` and `UpstreamName` are last-write-wins. A result that sets both prefers the API's
  own upstream definition (D18).
- **Rationale**: Policy chains already work last-write-wins.
- **Alternatives considered**: A separate priority setting.

## D9. The header that carried the value

- **Decision**: The routing policy removes no header. Put `remove-headers` after it. Revised
  2026-11-17.
- **Rationale**: Explicit in the API definition, and it works for values from any source.
- **Alternatives considered**: Strip every header the expression reads by a constant key; a
  parameter listing the headers to remove.

## D10. Which routes can be diverted

- **Decision**: A route can be diverted per route, in three cases. Revised 2026-12-10.
  - A parameter annotated `x-choreolabs-backend-routing` is set: value `name` for a fixed target,
    `expression` for a per-request one.
  - A policy's `systemParameters` declare one.
  - The route's own upstream names a Backend.
  Routes of an API with upstream definitions or a sandbox already divert, so they are unchanged.
  Exception: a GraphQL API's routes, and an Agent's routes when it has no upstream definitions,
  keep their fixed cluster in every case, a sandbox included. There a directive that sets both
  `UpstreamName` and `BackendName`, as `dynamic-endpoint` does with `targetUpstream`, keeps the
  request on the API's own upstream, whether the name matches an upstream definition, a Backend
  or nothing. A directive that sets only `BackendName` fails closed with 503 (`fixed_route`).
- **Rationale**: Routes that name no Backend keep their fixed cluster, with byte-identical
  configuration.
- **Alternatives considered**: Hard-code dynamic-endpoint in the controller; divert every route.

## D11. A fixed target naming a missing Backend

- **Decision**: Revised 2026-12-10.
  - An upstream reference to a missing Backend is refused with 400 at deploy, so the Backend
    comes first.
  - A `targetUpstream` that the API doesn't define is accepted, and answers 503 (905008) until the
    Backend exists.
  - Deleting a Backend that a deployed API names as a fixed target gives 409, unless that API has
    an upstream definition of that name.
  - None of this applies to the fixed routes in D10's exception (a GraphQL API, an Agent without
    upstream definitions): there `targetUpstream` is ignored, so it neither answers 503 nor holds
    the Backend against a delete.
- **Rationale**: This matches how main already refuses an unknown upstream definition. A policy
  target is accepted, so APIs and Backends can be deployed in either order.
- **Alternatives considered**: Accept a reference to a missing Backend, with 503 until it exists;
  refuse a `targetUpstream` that names one too.

## D12. Expression selection over upstreamDefinitions

- **Decision**: Phase 3, if users ask.
- **Rationale**: No phase-1 use case needs it.
- **Alternatives considered**: Ship it in phase 1.

## D13. A backendRef field

- **Decision**: No new field. `upstream.main.ref` and `upstream.sandbox.ref` name a Backend when
  the API has no upstream definition of that name. Since 2026-12-10 they must name one that
  exists. Revised 2026-12-02.
- **Rationale**: The schema keeps its shape.
- **Alternatives considered**: A new `backendRef` field (`endpointRef` in design v1).

## D14. Control plane deploys (phase 2)

- **Decision**: Explicit deploy per gateway, plus "Deploy to all gateways". An edit needs a
  redeploy.
- **Rationale**: Per-gateway status and control.
- **Alternatives considered**: Auto-deploy everywhere; auto-redeploy on edit.

## D15. Older gateways

- **Decision**: platform-api refuses to deploy Backends to them. Their policy engine ignores a
  Backend choice, so they stay on dynamic-endpoint v1.0.x. Revised 2026-12-10.
- **Rationale**: No silent misroute on a gateway that can't honour the Backend.
- **Alternatives considered**: Down-convert.

## D16. Phase 4 order

- **Decision**: Health checks and outlier detection, then circuit breakers. Retries come after a
  design spike.
- **Rationale**: Retries need more design.
- **Alternatives considered**: Retries first.

## D17. Control plane: deleting a deployed Backend (phase 2)

- **Decision**: Refuse until it is undeployed from every gateway.
- **Rationale**: The gateway's in-use guard can't be bypassed.
- **Alternatives considered**: Broadcast the delete, as LLM providers do.

## D18. One fixed-target parameter, and the shared-name winner

- **Decision**: One parameter, `targetUpstream`. Added 2026-11-18.
  - The API's own upstream definition of that name wins; otherwise the name means the Backend.
  - The policy sets `UpstreamName` and `BackendName` together, and the engine resolves the
    definition first.
  - The delete guard ignores an API whose own definition has the Backend's name.
- **Rationale**: Creating a Backend never redirects an API away from a definition it declares.
- **Alternatives considered**: A separate `targetBackend` (2026-11-17); the Backend winning a
  shared name.

## D19. Names for new things

- **Decision**: Every new name uses Choreo Labs: apiVersion `gateway.choreolabs.com/v1`, the
  annotation `x-choreolabs-backend-routing`, and the Kubernetes CRD group
  `gateway.choreolabs.com`. Existing names stay. Added 2026-11-18.
- **Rationale**: The company rebranded; renaming shipped names would break users.
- **Alternatives considered**: Keep wso2 names for consistency; rename existing names too.

## D20. One cluster per Backend, or one per revision

- **Decision**: One cluster per revision, `backend_<name>_<revision>`. Added 2026-11-23.
  - The revision is a 12-character hash of the Backend's UUID and everything that shapes the
    cluster or base path.
  - The new revision's cluster is pushed before the record names it, and the old cluster is
    removed after the record has moved.
- **Rationale**: A request never mixes two versions of a Backend.
- **Alternatives considered**: One stable `backend_<name>` cluster, updated in place.

## D21. Control plane: an API whose upstream names a Backend the gateway lacks

- **Decision**: **Open.** The gateway refuses such an API with 400, so the control plane must
  deploy the Backend to a gateway before an API that names it there. Proposed: platform-api checks
  this before deploying the API, and the portal offers to deploy the missing Backend first. Added
  2026-12-10.
- **Rationale**: Follows from D11.
- **Alternatives considered**: Deploy the API anyway, and show the gateway's refusal on its
  deployment card.

## Demo review, 2026-12-10 (design revision 7)

- **An API's own upstream must name a Backend that exists** (D11).
  - The Kubernetes operator retries such a RestApi once the Backend is programmed (reason
    `BackendNotFound`).
  - The immutable loader creates Backends first.
  - The control plane must deploy the Backend first (D21).
- **The built-in dynamic-endpoint v1.1.0 keeps only `targetUpstream`** (D3, D4, D7). It refuses
  any other parameter. Per-request routing moved to a custom policy (reference implementation:
  wso2/gateway-controllers#414). The GWBE-007 and GWBE-011 scenarios and the expression routing
  were kept on backup branches.
- **A dropped policy xDS update is a main bug.** Under CPU starvation it could leave the policy
  engine routing to a removed cluster. It is fixed separately in #4649.

## Implementation choices (from the design's phase-1 sections and #4265)

- **Storage.**
  - A new `backends` table, plus an `artifacts` row of kind `Backend`, joined by a foreign key
    with `ON DELETE CASCADE`.
  - Backends are kept out of `builtinResourceTables` and the runtime bootstrap, because the code
    that reads those treats every row there as an API.
  - Alternative: reuse the API tables. Rejected for that reason.
- **Upgrade path.**
  - SQLite: the table is created in the 6→7 upgrade step, which main had already added but not
    released, so the feature adds no version bump of its own.
  - PostgreSQL and SQL Server: a guarded `CREATE TABLE` step in
    `gateway/migrations/storage/next/`.
  - Follows constitution principle III.
- **Templated Backends.**
  - The key fills the first host label of one endpoint. The host is held to the template's fixed
    domain.
  - The Backend's own revision gets a dynamic-forward-proxy cluster, with a bounded DNS cache
    (`max_hosts` 1024, `host_ttl_ms` 300000 by default).
  - Alternative: the Envoy dynamic forward proxy as the general mechanism. Rejected: it has no
    per-backend TLS, weights or timeouts, and it would make the gateway an open forwarder.
- **Network access control.**
  - Endpoints are checked on save, at startup and on replica sync. Templated hosts are checked
    per request: hostname rules in the engine, address rules in the DNS cache filter.
  - Exception requested in #4265 (ssrf-prevention directive 2): no dial-time check for fixed
    endpoints. API upstream URLs share this limitation, and the STRICT_DNS clusters Envoy uses for
    fixed endpoints have no address filter.
- **Generated HCM path settings.** Exception requested in #4265 (go-control-plane-xds-security
  directive 6, tracked in #4541): `PathWithEscapedSlashesAction` stays `KEEP_UNCHANGED`. The
  defaults predate the feature, and changing them affects every API.
- **Replica sync.** Event type `BACKEND` on the event hub. Every write publishes a new event ID.
  This follows how certificates sync.

## Review changes, 2026-12-14

- **Column types.** The team DB review asked for specific types instead of `TEXT`, following
  `budgets`:
  - `uuid VARCHAR(40)`, `gateway_id VARCHAR(64)`, `handle VARCHAR(40)` (R3's handle width, which the schema rules apply to the gateway controller since #4671; a Backend name is at most 40 characters);
  - `configuration` as binary JSON;
  - SQLite timestamps as `DATETIME`.
  SQL Server keeps `NVARCHAR(64)` for the two foreign-key columns, to match `dbo.artifacts`.
- **REST.**
  - `POST /backends` returns a `Location` header (rule APR-005).
  - Every `/backends` operation documents its 503.
  - The list shape (`{status, count, backends}`, no paging) and the error shape are kept the same
    as the sibling gateway resources.
- **Fault code.** `FaultCodeNoBackendAvailable` moved from 960006 to 960007, because main took
  960006 for `FaultCodeModelNotFound`.
- **Audit.** Backend create, update and delete are recorded, as certificates are, with resource
  type `backend`. A failed change is recorded only on a 500. The handler change is already on
  #4265's head. On 2026-12-14 the config template's audit note was changed to name Backends, and
  integration scenario GWAUD-005 was added (#4534).
