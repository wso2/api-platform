---
type: Feature
title: Global Backends
description: Define a backend once per gateway as a named Backend that APIs route to by name, so changing it needs no API edit or redeploy.
resource: /gateway
tags: [gateway, backends, routing, policies]
status: draft
sources:
  - id: management-api-contract
    resource: /gateway/gateway-controller/api/management-openapi.yaml
    title: Management API contract, including the /backends operations and Backend schemas
  - id: backend-handler
    resource: /gateway/gateway-controller/pkg/api/handlers/backend_handler.go
    title: HTTP handlers for /backends
  - id: backend-service
    resource: /gateway/gateway-controller/pkg/backend/
    title: Backend service, delete guard, publisher and replica syncer
  - id: backend-validator
    resource: /gateway/gateway-controller/pkg/config/backend_validator.go
    title: Validation of a Backend definition
  - id: backend-routing-params
    resource: /gateway/gateway-controller/pkg/config/backend_routing.go
    title: Policy parameters that route to Backends
  - id: api-validator
    resource: /gateway/gateway-controller/pkg/config/api_validator.go
    title: Resolution and refusal of an API's upstream ref
  - id: backend-model
    resource: /gateway/gateway-controller/pkg/models/backend.go
    title: Stored Backend, revision and cluster name
  - id: backend-template-model
    resource: /gateway/gateway-controller/pkg/models/backend_template.go
    title: Templated Backend endpoint rules
  - id: backend-store
    resource: /gateway/gateway-controller/pkg/storage/backend_store.go
    title: Backend persistence
  - id: backend-memory
    resource: /gateway/gateway-controller/pkg/storage/backend_memory.go
    title: In-memory Backend store
  - id: sqlite-schema
    resource: /gateway/gateway-controller/pkg/storage/gateway-controller-db.sql
    title: SQLite schema with the backends table
  - id: backend-clusters
    resource: /gateway/gateway-controller/pkg/transform/backend_clusters.go
    title: Backend revisions as Envoy clusters
  - id: backend-dynamic-host
    resource: /gateway/gateway-controller/pkg/xds/backend_dynamic_host.go
    title: Dynamic forward proxy cluster and DNS cache for templated Backends
  - id: engine-translator
    resource: /gateway/gateway-runtime/policy-engine/internal/kernel/translator.go
    title: Policy engine resolution order for a routing target
  - id: engine-execution-context
    resource: /gateway/gateway-runtime/policy-engine/internal/kernel/execution_context.go
    title: Policy engine 503 answer for a Backend it cannot route to
  - id: engine-host-rule
    resource: /gateway/gateway-runtime/policy-engine/internal/kernel/backend_host_rule.go
    title: Per-request hostname check for templated Backends
  - id: sdk-backend
    resource: /sdk/core/policy/v1alpha2/backend.go
    title: SDK view of Backends for policies
  - id: operator-backend-type
    resource: /kubernetes/gateway-operator/api/choreolabs/v1/backend_types.go
    title: Kubernetes Backend custom resource type
  - id: operator-backend-controller
    resource: /kubernetes/gateway-operator/internal/controller/backend_controller.go
    title: Operator sync of Backend resources to /backends
  - id: operator-restapi-retry
    resource: /kubernetes/gateway-operator/internal/controller/restapi_backend_retry.go
    title: Operator redeploy of a RestApi once its Backend is programmed
  - id: e2e-feature
    resource: /tests/framework/suites/it/features/gateway/core/backend_management.feature
    title: End-to-end scenarios for Backend management and routing
---

# Global Backends

**Status**: In progress (wso2/api-platform#4269).

An API declares its backends inside itself (`upstream`, `upstreamDefinitions`), so a backend that many APIs share is copied into each one, and changing it means editing and redeploying every one of them. A Backend (`kind: Backend`) is a named upstream defined once per gateway, which an API reaches by name as its own upstream, through the built-in dynamic-endpoint policy, or through a custom policy that chooses per request, and a change to it reaches those APIs with no edit or redeploy. An API's own upstream definition of the same name always wins over a Backend, and Backends live on one gateway: the control plane and the cloud console do not manage them.

The document has two parts. **Product view** answers what the feature does, why it is shaped this way and what it does not do. **Developer view** answers where the code is and how to try it. Nothing in the product view names a file; nothing in the developer view re-explains a use case.

---

## Product view

### Use cases

| # | Actor | Wants to | So that | Status |
|---|---|---|---|---|
| UC1 | Gateway administrator | define a backend once as a Backend | every API that names it reaches it, and changing it needs no API edit or redeploy | In progress |
| UC2 | API developer | point a REST API's main or sandbox upstream at a Backend | the API shares a backend that other APIs use | In progress |
| UC3 | API developer | send one operation to a Backend with dynamic-endpoint's `targetUpstream` | that operation reaches a different backend from the rest of the API | In progress |
| UC4 | Platform team | write a custom policy that chooses a Backend, or a templated Backend's host, per request | requests reach a backend per tenant, region or environment | In progress |
| UC5 | Gateway administrator | be refused when deleting a Backend that a deployed API pins, or a certificate that a Backend uses | a delete never breaks a deployed API | In progress |
| UC6 | Platform engineer on Kubernetes | declare Backends as custom resources next to their APIs, in any order | the operator syncs them to the gateway that selects them | In progress |
| UC7 | Organization administrator | manage Backends from the control plane and the cloud console | they need not call each gateway's management API | Planned |

### Decisions

| Decision | Choice | Why |
|---|---|---|
| How an API names a Backend | By name, in the existing `upstream.main.ref`, `upstream.sandbox.ref` or dynamic-endpoint `targetUpstream`; the REST API schema gains no field. | Existing APIs and tools keep working, and changing a Backend needs no API change (wso2/api-platform#4265). |
| A Backend and an API's own upstream definition share a name | The API's own definition wins, for its upstream ref and for `targetUpstream`. Enforced by a test that routes the same `targetUpstream` to an API's own definition and, on an API without one, to the Backend. | Creating a Backend never redirects an API away from a definition it declares (wso2/api-platform#4265). |
| An API's upstream ref names neither an upstream definition nor a Backend | The deploy is refused with `400` on the field; an undeploy is never refused. Enforced by a test that deploys the API only once the Backend exists. | An unknown upstream definition is refused the same way, and an API is never deployed to a Backend it cannot reach (wso2/api-platform#4265). |
| `targetUpstream` names neither an upstream definition nor a Backend | The API deploys, and its requests get `503` until the Backend exists. | dynamic-endpoint answers an unknown upstream definition with `503` too, and the API reaches the Backend once it exists, with no redeploy (wso2/gateway-controllers#508). |
| A request cannot be routed to the Backend it names | It fails closed with one generic `503` and an `x-error-id`; the response carries no code, and fault policies see the failure as `905008`. It never falls back to the API's own upstream, and the cause goes only to the log. | A fallback would send the request where the policy did not choose, and one answer keeps a caller from telling a missing Backend from one the API may not reach (wso2/api-platform#4265). |
| dynamic-endpoint on an API with no upstream definitions | On a REST API, an MCP proxy and an LLM provider or proxy, `targetUpstream` applies there too, so a name that matches no Backend gets `503` instead of reaching the API's own upstream. A GraphQL API, and an Agent with no upstream definitions, has one fixed upstream: `targetUpstream` is ignored there, as in v1.0, and a policy that names only a Backend gets `503`. | An ignored `targetUpstream` sends requests to a backend the API did not name (wso2/api-platform#4324, wso2/gateway-controllers#508). |
| Choosing a Backend per request | A custom policy does it through the SDK; the built-in dynamic-endpoint keeps only the fixed `targetUpstream`. | The built-in policy keeps its single parameter, so existing configurations keep working (wso2/api-platform#4265, wso2/gateway-controllers#508). |
| Changing a Backend | A change to its endpoints, weights, base path, TLS or timeout is a new revision with its own cluster; a change to labels or display name is not. | A request never pairs one revision's base path with another's endpoints (wso2/api-platform#4265). |
| Deleting a Backend that a deployed API names as a fixed target | Refused with `409` naming each API, and the field for a REST API or an Agent, for REST APIs, the kinds deployed as REST APIs, and Agents with upstream definitions. Also refused with `409` while a deployed API cannot be read, for example when a secret its templates name is gone, because the gateway cannot tell whether that API names the Backend. Enforced by a test that deletes the Backend only after the API is gone. | An API pinned to a missing Backend would fail every request (wso2/api-platform#4265). |
| Deleting a Backend that only a per-request choice or a gateway-config default names | The delete goes ahead. | Those requests get `503` afterwards and are never misrouted (wso2/api-platform#4265). |
| TLS to a Backend | The Backend's own `tls` always applies, never that of the API that routed the request. | Every API that reaches a Backend presents the same identity and trusts the same CAs (wso2/api-platform#4265). |
| A host chosen per request | A templated Backend has one placeholder in its host's first label, filled by a key that only a custom policy supplies, and every request's host is checked against network access control. Enforced by a test that refuses malformed templates and answers `503` when no key is supplied. | A request can reach a host per environment or tenant, but never a host outside the template's fixed domain (wso2/api-platform#4265). |
| Who may change Backends | Administrators write; administrators and developers read. Enforced by a test that lets a developer read and refuses a developer's change. | Developers see the names their APIs can route to (wso2/api-platform#4265). |
| Backend API version and name | `apiVersion: gateway.choreolabs.com/v1`, and a name of 3 to 40 lowercase letters, digits and single hyphens that an update cannot change. Enforced by a test that refuses another `apiVersion` and an invalid name. | A new kind takes the Choreo Labs API group, and APIs and policies refer to a Backend by its name (wso2/api-platform#4265). |
| A Backend's base path | It starts with `/`, does not end with `/`, and holds path characters only: `?`, `#` and spaces are refused with `400`. | The policy engine puts the base path in front of the request's path and query, so a `?` would turn the rest of the path into query data (wso2/api-platform#4265). |
| How much Backend configuration one gateway holds | The Backends of one gateway stay under 8 MiB of published records together: a create or update that would take them over is refused with `400` on `spec`, and a write that does not grow them is allowed. | The records reach the policy engine in one response with a size cap, so a stored Backend never makes that response undeliverable (wso2/api-platform#4265). |
| Auditing Backend changes | Create, update and delete are audited like certificate changes; a request refused for its content is not recorded, and a change the gateway failed to make is recorded as failed. | A refused request changed nothing (wso2/api-platform#4265). |

### Scope

In scope:

- Creating, reading, updating and deleting Backends through the gateway management API, `ap gateway apply` and the Kubernetes operator.
- Routing to a Backend from a REST API's main or sandbox upstream, from dynamic-endpoint's `targetUpstream` (v1.1.0 or later), and from a custom policy. A policy routes to a Backend on a REST API, an MCP proxy, an LLM provider or proxy, and an Agent with upstream definitions.
- Templated Backends, whose host a custom policy chooses per request.
- Per-Backend weights, base path, connect timeout and TLS, under the rules of an upstream definition.
- Refusing to delete a Backend that a deployed API pins, or a certificate that a Backend uses.
- Network access control for Backend endpoints, replica sync, immutable-mode loading and audit records.

Out of scope:

- Managing Backends from the control plane and the cloud console, a later phase of wso2/api-platform#4269; the control-plane sync skips Backends.
- An upstream ref that names a Backend in an MCP proxy, an Agent, an LLM provider or a GraphQL API.
- Routing by policy to a Backend from a GraphQL API or an Agent with no upstream definitions, which have one fixed upstream.
- Choosing a Backend per request in the built-in dynamic-endpoint policy.
- Routing by label: labels only organize Backends, though a custom policy may read them.

### Current limitations

| Limitation | Impact | Tracking |
|---|---|---|
| A Python policy cannot route to a Backend. | A policy that chooses a Backend must be written in Go. | Not yet filed |
| A Backend update does not wait for Envoy and the policy engine to apply each step. | During an update a request can get the router's own `503` (no cluster) for as long as either lags. | Not yet filed |
| Under CPU starvation the controller can drop an update meant for the policy engine. | After a Backend update every request to it can get `503` until the gateway runtime restarts. | wso2/api-platform#4649 |
| No deploy-time warning when `targetUpstream` names neither an upstream definition nor a Backend. | A misspelt name shows up only as `503` responses. | Not yet filed |
| The CLI has no Backend command group. | `ap gateway apply` creates and updates a Backend; listing and deleting need the management API. | Not yet filed |
| Reference guards are not atomic across replicas. | A Backend delete racing an API deploy, or a certificate delete racing a Backend write, on different replicas can both succeed. | Not yet filed |
| A certificate delete checks only the Backend revisions its own replica serves. | A revision that another replica still serves after a failed update does not block the delete. | Not yet filed |
| The Backend delete guard cannot see another replica's rendered copy of an API after a secret change, or a route Envoy keeps after a failed update. | In those cases a Backend still in use can be deleted, and its requests get `503`. | Not yet filed |
| A replica that fails to read a Backend while applying a change does not retry. | It serves the previous state until that Backend's next change or a restart. | Not yet filed |
| Startup publishes Backend records one at a time. | Startup time grows quadratically with the number of Backends. | Not yet filed |
| A fixed Backend endpoint's addresses are checked against network access control only on save, at startup and on replica sync. | A DNS change to a denied address in between is not caught, as for API upstream URLs. | Not yet filed |
| A request to an API's context with nothing after it, on a wildcard route, gets a trailing slash when a policy chooses its target. | With base path `/v2`, the Backend or upstream definition that the policy chooses receives `/v2/`, where the route's own rewrite forwards `/v2`. The difference predates Backends. | Not yet filed |
| An immutable-mode gateway cannot load certificates. | A Backend whose `tls` names a certificate fails to load there, with an error naming the field. | Not yet filed |
| On Kubernetes, same-named Backends in two namespaces collide on one gateway, and a relabelled or deleted Backend can stay on a gateway that no longer selects it. | One Backend resource can overwrite or remove another's gateway copy. | wso2/api-platform#4536 |

### Open questions

| Question | Options | Owner | Needed by |
|---|---|---|---|
| How do the control plane and the cloud console manage Backends? | Push Backends from platform-api and manage them in the portal UI, designed separately; no recommendation recorded. | Feature owner (wso2/api-platform#4269) | Control-plane phase |
| Should a Backend update wait for Envoy and the policy engine to acknowledge each step? | Gate on each client's acknowledged version in the shared xDS servers, which would also close the gap for API deploys (recommended in wso2/api-platform#4265); or keep the previous revision for a grace period. | Gateway team | Not set |
| How do same-named Backends in different namespaces map to one gateway? | Refuse the conflicting resource with a status condition naming the other; or put the namespace in the gateway-side name, which changes the gateway contract for every kind (wso2/api-platform#4536). | Gateway operator maintainers | Not set |

---

## Developer view

### Entry points

Ordered the way a reader should explore. Every `sources` entry appears here. Rows marked "(shared, not tracked)" are for orientation only and are not in `sources`.

| Start here | Path | What you will find |
|---|---|---|
| Contract | `gateway/gateway-controller/api/management-openapi.yaml` | `/backends` operations, the `Backend` schemas, roles and the `upstream.ref` text; the server code generated from it is not tracked |
| HTTP | `gateway/gateway-controller/pkg/api/handlers/backend_handler.go` | Body size limit, status mapping, the `Location` header, audit records, and the `503` when storage cannot hold Backends |
| Logic | `gateway/gateway-controller/pkg/backend/` | Create, update and delete, the `409` delete guard, `BACKEND_TEMPLATED`, replica events, and the order in which clusters and policy-engine records are published |
| Validation | `gateway/gateway-controller/pkg/config/backend_validator.go` | `apiVersion`, name, endpoint, base path and TLS rules, and `TLS_NO_TRUST_SOURCE` |
| Validation | `gateway/gateway-controller/pkg/config/backend_routing.go` | Which policy parameters route to Backends, read from `x-choreolabs-backend-routing` in policy definitions |
| Validation | `gateway/gateway-controller/pkg/config/api_validator.go` | An API's upstream ref: its own definition first, else a Backend that must exist |
| Model | `gateway/gateway-controller/pkg/models/backend.go` | Revision hash and cluster name `backend_<name>_<revision>` |
| Model | `gateway/gateway-controller/pkg/models/backend_template.go` | Templated endpoint parsing and rules |
| Storage | `gateway/gateway-controller/pkg/storage/backend_store.go` | SQL persistence of Backends |
| Storage | `gateway/gateway-controller/pkg/storage/backend_memory.go` | In-memory view of Backends on a replica |
| Schema | `gateway/gateway-controller/pkg/storage/gateway-controller-db.sql` | `backends` table (other dialects and the steps in `gateway/migrations/storage/next/` change with it) |
| xDS | `gateway/gateway-controller/pkg/transform/backend_clusters.go` | Backend revisions turned into clusters |
| xDS | `gateway/gateway-controller/pkg/xds/backend_dynamic_host.go` | Dynamic forward proxy cluster, DNS cache and resolved-address filter for templated Backends |
| Routes | `gateway/gateway-controller/pkg/transform/restapi.go` (shared, not tracked) | Routes whose upstream names a Backend |
| Access control | `gateway/gateway-controller/pkg/upstreamguard/upstreamguard.go` (shared, not tracked) | Save-time checks of Backend endpoint URLs and templates |
| Engine | `gateway/gateway-runtime/policy-engine/internal/kernel/translator.go` | Resolution order: the API's upstream definition, else the Backend, else fail closed; revision pins and templated hosts |
| Engine | `gateway/gateway-runtime/policy-engine/internal/kernel/execution_context.go` | The generic `503` body and the logged cause |
| Engine | `gateway/gateway-runtime/policy-engine/internal/kernel/backend_host_rule.go` | Hostname check for a templated Backend's expanded host |
| SDK | `sdk/core/policy/v1alpha2/backend.go` | Backend records, name and template rules, and the host check a custom policy can apply |
| SDK | `sdk/core/policy/v1alpha2/fault_codes.go` (shared, not tracked) | Shared policy fault `960007` for a policy with no Backend to route to |
| Config | `gateway/configs/config-template.toml` (shared, not tracked) | `router.upstream.backend_dns_cache` keys and access control for templated Backends |
| CLI | `cli/src/internal/gateway/resources.go` (shared, not tracked) | `kind: Backend` for `ap gateway apply` |
| Operator | `kubernetes/gateway-operator/api/choreolabs/v1/backend_types.go` | `Backend` custom resource type |
| Operator | `kubernetes/gateway-operator/internal/controller/backend_controller.go` | Sync to `/backends`; a `409` on delete keeps the finalizer |
| Operator | `kubernetes/gateway-operator/internal/controller/restapi_backend_retry.go` | A `RestApi` refused for a missing Backend is deployed again once that Backend is programmed |
| Policy | `policies/dynamic-endpoint/` in wso2/gateway-controllers (shared, not tracked) | `targetUpstream` annotated as a Backend name, v1.1.0 |
| Errors | `docs/gateway/error-codes.md` (shared, not tracked) | Every cause of `905008`, and `960007` |
| Tests | `tests/framework/suites/it/features/gateway/core/backend_management.feature` | Executable specification of the behaviour |

Backend TLS checks reuse `gateway/gateway-controller/pkg/config/upstream_tls_validator.go`, so change a rule shared with upstream definitions there rather than in the Backend validator.

### Examples

```bash
# Create a Backend as an administrator (`ap gateway apply -f orders-eu.yaml` does the same); 201 with a Location header.
cat > orders-eu.yaml <<'EOF'
apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: orders-eu
spec:
  basePath: /v1
  endpoints:
    - url: http://orders-eu-1:9080
      weight: 70
    - url: http://orders-eu-2:9080
      weight: 30
EOF
curl -i -X POST http://localhost:9090/api/management/v1/backends -u admin:<password> \
  -H 'Content-Type: application/yaml' --data-binary @orders-eu.yaml

# Deploy a REST API whose main upstream is the Backend; it is refused with 400 if the Backend does not exist.
cat > orders-api.yaml <<'EOF'
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: orders-api
spec:
  displayName: Orders
  version: v1.0
  context: /orders/$version
  upstream:
    main:
      ref: orders-eu
  operations:
    - method: GET
      path: /items
EOF
curl -X POST http://localhost:9090/api/management/v1/rest-apis -u admin:<password> \
  -H 'Content-Type: application/yaml' --data-binary @orders-api.yaml

# Call the API; the request reaches an orders-eu endpoint at /v1/items.
curl http://localhost:8080/orders/v1.0/items

# Deleting the Backend while the API names it is refused with 409.
curl -X DELETE http://localhost:9090/api/management/v1/backends/orders-eu -u admin:<password>
```
