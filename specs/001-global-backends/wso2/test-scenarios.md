# **Test Scenarios**

Requirement IDs (`FR-nnn`, `SC-nnn`) are those of the Global Backends (phase 1, gateway) - Specification document. Integration scenario IDs (`GWBE-nnn`, `GWAUD-nnn`) are entries in `tests/framework/scenarios/on-prem/GWBE.yaml` and `GWAUD.yaml`. Evidence status is as of 2026-12-14.

# 1. Coverage Summary

| Area | Unit | Integration | Manual | Notes |
| :---- | :---- | :---- | :---- | :---- |
| Backend create, read, list, replace, delete | Yes | Yes | Yes | GWBE-001 to GWBE-003. |
| Validation and network access control | Yes | Yes | No | GWBE-002, GWBE-008, GWBE-009. Some shared upstream rules have no Backend-specific test (§4). |
| Roles | Yes | Yes | Yes | GWBE-004. Unauthenticated calls rely on the shared middleware's own tests. |
| Upstream reference to a Backend | Yes | Yes | Yes | GWBE-010, GWBE-012, GWBE-015 (sandbox reference). |
| dynamic-endpoint `targetUpstream` | Yes | Yes | No | GWBE-005, GWBE-006, GWBE-012, GWBE-017 (503 until the Backend exists), and the dynamic-endpoint suite in wso2/gateway-controllers. |
| A Backend change reaches the APIs; revisions | Yes | Yes | Yes | GWBE-016 updates a Backend and routes through APIs that use it by `upstream.main.ref` and by `targetUpstream`. Publish-order and revision unit tests; a scripted end-to-end walkthrough that updates Backends and routes through them passed 183 of 183 checks on 2026-12-14, on the rebased code. |
| Delete guard and certificate guard | Yes | Yes | Yes | GWBE-005, GWBE-006, GWBE-010. The certificate guard is unit-tested only. |
| Templated Backends | Yes | Yes | No | GWBE-008, GWBE-009. |
| Per-request routing by a custom policy | Yes | No | No | Policy engine unit tests only; the integration scenarios for it were retired when per-request routing left the built-in policy. |
| CLI | Yes | Yes | No | GWBE-013, GWBE-014. |
| Immutable gateway | Yes | No | No | `pkg/immutable/backend_loader_test.go`. |
| Kubernetes operator | Yes | No | No | Operator controller and CRD schema tests. |
| Replicas | Yes | No | No | `pkg/backend` syncer tests. |
| Audit | Yes | Yes | No | GWAUD-005, run on SQLite only. |
| Database engines | Yes | Yes | No | GWBE scenarios passed on SQLite, PostgreSQL and SQL Server. |
| Unchanged behaviour for APIs that name no Backend | Yes | Yes | No | Existing sandbox-routing and path-rewrite scenarios pass unchanged. |
| Performance | No | No | Partly | A first local comparison ran on 2026-12-14 with one Backend; the perf-lab run is not done (§8). |
| Upgrade and rollback | No | Partly | Yes | Fresh and upgraded schemas exercised by the GWBE runs. Rollback tested on 2026-12-14 on SQLite and PostgreSQL (23 checks on each, all passed); immutable mode and SQL Server not tested. |

# 2. Preconditions and Test Data

* **Environment**: Gateway controller, router and policy engine built from the feature branches, run with Docker Compose. An echo backend that returns the path and query it received (the compose `sample-backend`, or the test framework's `testbench`). Storage: SQLite, PostgreSQL or SQL Server; for PostgreSQL and SQL Server, the `backends` step applied first. GWBE-009 needs the `backend-access-control` overlay (access control refusing private networks and hosts under `blocked.example`). GWAUD-005 needs `[controller.audit] enabled = true` with the stdout, file and http outputs. dynamic-endpoint scenarios need a gateway build with dynamic-endpoint v1.1.0.
* **Seed data**: None beyond what each scenario creates. TLS cases need certificates uploaded through `/certificates`. Each scenario registers what it creates with the test framework's cleanup.
* **Credentials/roles**: `admin` for most scenarios (the setup script prints its password once); a `developer` user added to the controller's basic-auth configuration for role checks.

# 3. Functional Scenarios

| ID | Requirement | Scenario | Steps | Expected result |
| :---- | :---- | :---- | :---- | :---- |
| TS-1 | FR-001, FR-003, SC-008 | Backend lifecycle (GWBE-001) | 1. Create a Backend with labels, base path `/v1`, connect timeout `2s` and two endpoints weighted 80 and 20. 2. Read it, list Backends. 3. Replace it with base path `/v2`, other labels and one endpoint. 4. Delete it, read it. | 201 with `status.id` equal to the name; read shows every field; list contains it; replace answers 200 and replaces (does not merge) the endpoints; delete 200; read after delete 404. |
| TS-2 | FR-001, FR-002 | Location header and update under its own name | 1. Create a Backend. 2. Replace it under its own name. | 201 with `Location: /api/management/v1/backends/{name}` (handler unit test); replace 200 (GWBE-003). |
| TS-3 | FR-006 | Developer reads (GWBE-004) | 1. As admin, create a Backend. 2. As developer, read it. | 200. |
| TS-4 | FR-009, FR-010, SC-002 | Upstream reference before and after the Backend exists (GWBE-010) | 1. Deploy an API whose `upstream.main.ref` names a missing Backend. 2. Read the API. 3. Create the Backend with no base path. 4. Deploy the API again and call it. | 1: 400 naming `spec.upstream.main.ref` and the missing Backend. 2: 404, nothing deployed. 4: deploy succeeds; the backend receives the API-relative path. |
| TS-5 | FR-009, FR-012 | Base path rewrite | 1. Backend with base path `/v1`; API context `/orders/v1.0` reaches it. 2. Call `/orders/v1.0/items`. 3. Backend with no base path; call the API's context with nothing after it and `?limit=10`. | 2: the backend receives `/v1/items` (end-to-end walkthrough; GWBE-005 asserts the base path). 3: 200; the backend receives path `/` and query `limit=10` (GWBE-012, by upstream reference and by `targetUpstream`). |
| TS-6 | FR-009, FR-012, FR-020 | An API's own definition wins (GWBE-006) | 1. Create Backend `X`. 2. Deploy API A with its own upstream definition `X` and `targetUpstream: X`. 3. Deploy control API B with `targetUpstream: X` and no such definition. 4. Call both. 5. Delete `X`. 6. Delete B, then `X`. | 4: A reaches its own definition, B reaches the Backend. 5: 409 naming only B. 6: 200; A's routing unchanged. |
| TS-7 | FR-011 | Other API kinds' upstream references | Deploy an LLM provider, MCP proxy or Agent whose upstream reference names a Backend and no definition of its own. | The reference resolves only against the API's own definitions, as before. No Backend-specific test identified. |
| TS-8 | FR-012, FR-017, SC-004 | `targetUpstream` naming a Backend that does not exist yet | 1. Deploy a REST API whose dynamic-endpoint `targetUpstream` is `tenant-b`. 2. Call it. 3. Create Backend `tenant-b`. 4. Call it again. 5. Delete the Backend. | 1: deploy succeeds. 2: 503, `x-error-id` header, body `{"error":"Service Unavailable","message":"The request could not be processed.","error_id":"<uuid>"}` matching the header. 4: 200 under the Backend's base path, no redeploy. 5: 409 naming the API (GWBE-017 for steps 1 to 4; dynamic-endpoint suite). |
| TS-9 | FR-018, FR-019, SC-001 | A Backend change reaches the API without a redeploy | 1. API routed to Backend `orders` with base path `/v1`. 2. Replace the Backend with base path `/v2` (or new endpoints). 3. Call the API repeatedly. | Replace 200; within seconds the backend receives `/v2/items`; the API is not edited or redeployed. During the switch a request may get the router's own 503 (no fault code from the engine by default, except an OpenAI error body with `101599` on an LLM provider or proxy with a policy that reads the response body or with fault policies attached; fault policies see `101599`, never `905008`, only when `handle_upstream_faults` is on). GWBE-016, the end-to-end walkthrough and syncer unit tests. |
| TS-10 | FR-019, SC-007 | Revisions | 1. Replace a Backend's endpoints. 2. Replace only its labels. | 1: the new revision's cluster is added before the record moves, the old one removed after; both serve until the new record is published (unit tests). 2: record updated, same revision. |
| TS-11 | FR-020, SC-003 | Delete guard | 1. Delete a Backend named by a deployed API's `upstream.main.ref` (GWBE-010). 2. Delete one named by `targetUpstream` (GWBE-005). 3. Delete the APIs, then the Backend. | 1, 2: 409 listing each API and field (`spec.upstream.main.ref`, or the policy parameter); the APIs keep serving. 3: 200. |
| TS-12 | FR-021 | Certificate guard | 1. Create a Backend whose `tls.trustedCAs` names a certificate. 2. Delete the certificate. | 409 naming the Backend and the field (handler unit tests). |
| TS-13 | FR-014, FR-015, FR-017 | Templated Backend without a key (GWBE-008) | 1. Create a Backend with the single endpoint `http://env-{env}.testbench:3000`. 2. Deploy an API whose `upstream.main.ref` names it, and one whose `targetUpstream` names it. 3. Call both. | 1: 201. 2: the first deploys with `BACKEND_TEMPLATED` on `spec.upstream.main.ref`; both deploy. 3: 503 with the generic message and an `x-error-id`. |
| TS-14 | FR-013, FR-017 | Custom policy routes per request | A custom policy sets `BackendName` to an existing Backend, a missing one, one deleted mid-request, and one whose revision changed after `BackendClusterName` pinned it. | Existing: routed. Others: generic 503 (`905008`); the log has the Backend name and the reason under the error ID. Policy engine unit tests only. |
| TS-15 | FR-014 | Client cannot choose a templated host | Send a request carrying `x-target-upstream-host` to a route that reaches a templated Backend. | The header is removed or overwritten; the host comes only from the key (policy engine unit tests). |
| TS-16 | FR-016 | DNS cache bound | 1. Start with `max_hosts` and `host_ttl_ms` out of range. 2. Exceed `max_hosts` distinct templated hosts. | 1: configuration refused at startup (config unit test). 2: the extra request gets 503 (`303001`); cached hosts are not evicted (fault-mapping unit test). |
| TS-17 | FR-022, SC-006 | Database engines | Run the Backend scenarios on SQLite, PostgreSQL and SQL Server. | All pass (passed 2026-12-14). |
| TS-18 | FR-023 | Replicas | Change a Backend through replica 1; route through replica 2. | Replica 2 reloads the Backend by UUID and applies it (syncer unit tests). |
| TS-19 | FR-024 | Immutable gateway | Start an immutable gateway whose artifact directory holds an API and the Backend it names, in either file order. | Backends are created first; the API serves from the start (unit test). |
| TS-20 | FR-025, SC-008 | CLI apply (GWBE-013) | 1. `ap gateway apply` a Backend with base path `/v1`. 2. Apply it again with `/v2`. | 1: reported applied; the management API returns `/v1`. 2: reported updated; returns `/v2`. |
| TS-21 | FR-026, SC-008 | Kubernetes operator | 1. Apply a RestApi whose upstream names a Backend resource not yet applied. 2. Apply the Backend. 3. Delete the Backend resource while the API names it. | 1: not programmed, reason `BackendNotFound`. 2: the RestApi is deployed again. 3: the resource stays terminating until no API names it (operator unit tests). |
| TS-22 | FR-027, SC-009 | Audit (GWAUD-005) | With audit on and stdout, file and http outputs, create, replace and delete a Backend. | Each output gets one record per change, resource type `backend`, outcome succeeded, the user and the correlation ID. |
| TS-23 | FR-028 | No control-plane push | Change Backends on a gateway connected to the control plane. | No Backend is pushed. No dedicated test identified. |
| TS-24 | SC-005 | APIs that name no Backend | Run the existing dynamic routing, sandbox-routing and path-rewrite scenarios. | Unchanged results, except TS-U3 (dynamic-endpoint with an unknown `targetUpstream` on an API with no upstream definitions or sandbox now gets 503). Routes of an API without upstream definitions or a sandbox whose policies name no Backend keep their fixed cluster with unchanged configuration (transform unit tests); routes that already select a cluster by header (upstream definitions or a sandbox) are unchanged. |

# 4. Negative and Validation Scenarios

One row per row of the validation table in the Implementation document, §3.2, in the same order.

| ID | Scenario | Input | Expected result |
| :---- | :---- | :---- | :---- |
| TS-N1 | Unreadable or unparseable body | Body that is neither YAML nor JSON | 400, parse message, no field (unit tests). |
| TS-N2 | Body too large (FR-007) | Body over 256 KiB | 413 "Request body too large" (handler unit test). |
| TS-N3 | Wrong `apiVersion` (FR-004) | `apiVersion` of the RestApi group | 400 naming `apiVersion` (GWBE-002). |
| TS-N4 | Wrong `kind` | `kind: RestApi` | 400 naming `kind` (validator unit test). |
| TS-N5 | Invalid name (FR-002, FR-004) | `metadata.name: Not_A_Valid_Name` | 400 naming `metadata.name` (GWBE-002). |
| TS-N6 | Label key with whitespace | `labels: {"bad key": "x"}` | 400 naming `metadata.labels` (validator unit test). |
| TS-N7 | Over-long display name or description | 254-character `displayName`, 1024-character `description` | 400 naming the field; limits count characters (validator unit test). |
| TS-N8 | No endpoints | `spec.endpoints` omitted | 400 naming `spec.endpoints` (GWBE-002). |
| TS-N9 | Mixed schemes | `https://testbench:3443` and `http://testbench:3000` | 400 naming `spec.endpoints` (GWBE-002; via the CLI, GWBE-014, where the stored Backend keeps its base path). |
| TS-N10 | Bad scheme or unparseable URL | `ftp://host` | 400 naming `spec.endpoints[0].url`. No Backend-specific test identified. |
| TS-N11 | No host name | `http://:8080` | 400 naming `spec.endpoints[0].url` (validator unit test). |
| TS-N12 | Path, query or fragment in URL | `http://orders-tenant-a:9080/v1` | 400 naming `spec.endpoints[0].url`, pointing to `spec.basePath` (validator unit test for the path; no Backend-specific test for query or fragment). |
| TS-N13 | Port out of range | `http://host:70000` | 400 naming `spec.endpoints[0].url` (validator unit test). |
| TS-N14 | User info in URL | `https://user:pass@orders.example.com` | 400 naming `spec.endpoints[0].url` (validator unit test). |
| TS-N15 | Weight out of range | `weight: 101` | 400 naming `spec.endpoints[0].weight`. No Backend-specific test identified. |
| TS-N16 | Bad base path | `basePath: /v1/`, or one that holds `?`, `#` or a space, such as `/v1?tenant=a` | 400 naming `spec.basePath` (GWBE-002; validator unit tests for the other characters). |
| TS-N17 | Bad connect timeout | `timeout.connect: soon` | 400 naming `spec.timeout.connect`. No Backend-specific test identified. |
| TS-N18 | TLS names an unknown certificate | `tls.trustedCAs: [missing-ca]` | 400 naming the `spec.tls` field. No Backend-specific test identified. |
| TS-N19 | TLS with an `http://` endpoint | `tls: {}` with `http://` | 400 naming `spec.endpoints[0].url` (validator unit test). |
| TS-N20 | Template rule broken | `http://{env}:3000` (no fixed label), or a template next to another endpoint | 400 (GWBE-008). |
| TS-N21 | Access control refuses an endpoint (FR-005) | Templated host under `blocked.example`; fixed `http://testbench:3000` resolving only to a private address | 400 naming `spec.endpoints[0].url`, no URL in the answer (GWBE-009, with a positive control that a permitted template is saved with 201). |
| TS-N22 | Duplicate name | `POST` of an existing name | 409 (GWBE-003). |
| TS-N23 | Rename | `PUT /backends/a` with `metadata.name: b` | 400 naming `metadata.name`, "cannot be renamed" (GWBE-003). |
| TS-N24 | Unknown Backend | `GET`, `PUT` or `DELETE` of a missing name | 404 (GWBE-001, GWBE-002, GWBE-003; handler unit tests). |
| TS-N25 | Delete while referenced | `DELETE` of a fixed target | 409 listing each API and field (GWBE-005, GWBE-010). |
| TS-N26 | Certificate delete while referenced | `DELETE /certificates/{id}` named by a Backend | 409 naming the Backend (handler unit test). |
| TS-N27 | Storage cannot hold Backends (FR-008) | Any `/backends` call | 503 "Global backends are not available on this gateway" (handler unit test). |
| TS-N28 | Upstream reference names a missing Backend (FR-010) | RestApi with `upstream.main.ref: missing` | 400 naming `spec.upstream.main.ref`; nothing deployed (GWBE-010). |
| TS-N29 | Upstream reference names a templated Backend | RestApi naming a templated Backend | Deployed with `BACKEND_TEMPLATED` (GWBE-008). |
| TS-N30 | dynamic-endpoint with a bad configuration | `targetUpstream` omitted; or an extra parameter such as `fallback` | Deploy refused (dynamic-endpoint suite). |

# 5. Authorization and Tenant Isolation Scenarios

| ID | Scenario | Expected result |
| :---- | :---- | :---- |
| TS-A1 | Unauthenticated request to any `/backends` operation | 401 from the shared middleware. Its body differs between missing credentials and failed credentials (existing behaviour, unchanged by this feature). No Backend-specific test identified. |
| TS-A2 | `developer` creates, replaces or deletes a Backend | 403 `{"code":"forbidden","message":"forbidden"}`; an admin then succeeds (GWBE-004 covers create, replace and delete). |
| TS-A3 | Two gateways share one PostgreSQL or SQL Server database; gateway A lists, reads or deletes a Backend of gateway B | Not visible: every query filters on the controller's own `gateway_id`, so B's Backend is not listed and a read or delete answers 404. No test identified. |
| TS-A4 | A client sends `x-target-upstream` or `x-target-upstream-host` to steer a request | The policy engine sets `x-target-upstream` on a divertible route to the policy's choice or the route's default, sets or removes `x-target-upstream-host`, and the router removes both before forwarding. The host header is covered by xDS and policy engine unit tests. A client-sent `x-target-upstream` on a divertible route where neither a choice nor a default applies is not covered by a test (needs confirmation by the gateway team). |

# 6. Failure, Retry and Recovery Scenarios

| ID | Scenario | Expected result |
| :---- | :---- | :---- |
| TS-F1 | The policy engine applies a new record before Envoy has the new cluster, or Envoy removes the old cluster first | The request gets Envoy's own 503 (`NC`) and never reaches the other revision's endpoints. By default a client gets it with no fault code from the engine, except an OpenAI error body with `101599` on an LLM provider or proxy with a policy that reads the response body or with fault policies attached; fault policies see `101599` (never `905008`) only when `handle_upstream_faults` is on. No bound on the window. Unit tests for the publish order; #4649 prevents a permanent window. |
| TS-F2 | Controller restarts with Backends stored | Backends are loaded and published before the first snapshot; if that fails the controller logs "Refusing to start" and exits (syncer unit test). |
| TS-F3 | PostgreSQL or SQL Server database without the `backends` table | The controller refuses to start. No dedicated test identified. |
| TS-F4 | Concurrent updates to one Backend | The last committed write wins; no optimistic-concurrency check. Not tested. |
| TS-F5 | A cluster or record push fails | The previous revision stays in service until a later publish succeeds; a deleted Backend's record is withdrawn on a later sync (syncer unit tests). |
| TS-F6 | A replica fails to reload a Backend on a database error | Not retried; the replica stays stale until the next change (known follow-up). Not tested. |
| TS-F7 | Backend delete racing an API deploy on another replica | Both may succeed; the API's requests then get 503 (known limitation). Not tested. |

# 7. Upgrade and Compatibility Scenarios

| ID | Scenario | Expected result |
| :---- | :---- | :---- |
| TS-U1 | Upgrade an existing deployment with data present | SQLite: the 6-to-7 step creates `backends`; existing APIs unchanged. PostgreSQL and SQL Server: after the provided step, the controller starts; running the step twice is a no-op. Exercised by the GWBE runs on all three engines. |
| TS-U2 | Old client against the new API | Unaffected: the RestApi schema is unchanged. A client that strictly validates the warning enum may not know `BACKEND_TEMPLATED`. |
| TS-U3 | API using dynamic-endpoint `v1` with no upstream definitions and no sandbox, and an unknown `targetUpstream`, after upgrade | 503 (fault code `905008`) where v1.0 sent the request to the main upstream (the dynamic-endpoint suite's formerly known-issue scenario now passes on newer gateways). A GraphQL API, and an Agent with no upstream definitions, keeps the v1.0 behaviour. |
| TS-U4 | Roll back to the previous image on the new schema, with and without Backend references | Tested on 2026-12-14 on SQLite and PostgreSQL (23 checks on each, all passed). Without references the previous controller starts. With an API whose upstream names a Backend it exits at startup under default settings, and no API answers. Not tested: immutable mode and SQL Server. |
| TS-U5 | Newer controller with an older policy engine | An API whose upstream names a Backend gets 503; upgrade both together. Not tested. |

# 8. Performance Scenarios

| ID | Scenario | Target | Measured |
| :---- | :---- | :---- | :---- |
| TS-P1 | Request overhead of routing to a Backend through `targetUpstream`, against v1.0 routing to an upstream definition | Within ±3% of v1.0 (proposed; not confirmed) | Within 1% in a first local comparison with one Backend (2026-12-14; not a perf-lab run) |
| TS-P2 | Request overhead with 1, 1,000 and 10,000 Backends | Flat across Backend counts (proposed; not confirmed) | Not yet available |
| TS-P3 | Control-plane cost: create, update and startup publish with many Backends; time until a change is routable | To be set from the first run | Not yet available (startup publish is known to be quadratic in the Backend count) |

# 9. Automation

| Test suite | Location | PR |
| :---- | :---- | :---- |
| SDK unit tests | `sdk/core/policy/v1alpha2/backend_test.go` | [wso2/api-platform#4264](https://github.com/wso2/api-platform/pull/4264) |
| Gateway controller unit tests | `gateway/gateway-controller/pkg/backend/backend_test.go`, `pkg/api/handlers/backend_handler_test.go`, `pkg/api/handlers/rest_api_backend_warnings_test.go`, `pkg/config/backend_validator_test.go`, `pkg/models/backend_test.go`, `pkg/models/backend_template_test.go`, `pkg/storage/backend_store_test.go`, `pkg/transform/backend_routing_test.go`, `pkg/xds/backend_clusters_test.go`, `pkg/xds/backend_dynamic_host_test.go`, `pkg/policyxds/route_resolution_test.go`, `pkg/upstreamguard/upstreamguard_test.go`, `pkg/immutable/backend_loader_test.go` | [wso2/api-platform#4265](https://github.com/wso2/api-platform/pull/4265) |
| Policy engine unit tests | `gateway/gateway-runtime/policy-engine/internal/kernel/backend_routing_test.go`, `router_fault_test.go`, `fault_engine_fault_test.go`, `translator_test.go` | #4265 |
| Network guard unit tests | `httpkit/netguard/guardconfig_test.go`, `prefixes_test.go` | #4265 |
| Operator unit tests | `kubernetes/gateway-operator/api/choreolabs/v1/backend_crd_schema_test.go`, `internal/controller/backend_controller_test.go`, `internal/controller/restapi_backend_retry_test.go` | [wso2/api-platform#4529](https://github.com/wso2/api-platform/pull/4529) |
| Integration (BDD) | `tests/framework/suites/it/features/gateway/core/backend_management.feature`, `backend_templated_access_control.feature`, `tests/framework/suites/it/features/cli/gateway/backend.feature`, `tests/framework/suites/it/features/gateway/observability/audit.feature` (GWAUD-005) | [wso2/api-platform#4534](https://github.com/wso2/api-platform/pull/4534) |
| dynamic-endpoint policy tests | `policies/dynamic-endpoint/dynamicendpoint_test.go`, `it/features/dynamic_endpoint.feature`, `it/features/dynamic_endpoint_validation.feature` in wso2/gateway-controllers | [wso2/gateway-controllers#508](https://github.com/wso2/gateway-controllers/pull/508) |
