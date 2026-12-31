---
description: "Tasks for Global Backends (phase 1): the work as delivered, and what remains"
---

# Tasks: Global Backends (phase 1, gateway)

**Input**: Design documents from `/specs/001-global-backends/`
**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

These tasks are retroactive. A `[X]` task is done, and names the PR it landed in. Every done
task is on its PR's head as of 2026-12-14.

PRs:

- wso2/api-platform#4264: SDK.
- wso2/api-platform#4265: gateway controller, policy engine, CLI, storage and docs.
- wso2/api-platform#4534: test framework.
- wso2/api-platform#4529: Kubernetes operator.
- wso2/api-platform#4592: upstream path fix.
- wso2/api-platform#4649: policy xDS fix.
- wso2/gateway-controllers#508 (gc#508): dynamic-endpoint v1.1.0.
- wso2/gateway-controllers#414 (gc#414): the reference custom policy, not to be merged.
- wso2/docs-api-platform#840 (docs#840): product docs.

**Format**: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependencies).
- **[Story]**: the user story in spec.md (US1–US8).

## Phase 1: Setup (independent fixes the feature relies on)

- [X] T001 [P] Keep the route's path rewrite off a policy-completed upstream path, also on an API
  with the root context (UPATH-007), keep the slash before a root operation's query string, and
  complete the bare context on a wildcard route without one (UPATH-008). Files: `gateway/gateway-controller/lua/request_transformation.lua`,
  `gateway/gateway-controller/pkg/xds/translator.go`, scenario list `tests/framework/scenarios/on-prem/UPATH.yaml` (#4592)
- [X] T002 [P] Never drop a policy xDS response that the server is slow to take, in
  `gateway/gateway-controller/pkg/policyxds/combined_cache.go` (#4649)

---

## Phase 2: Foundational (blocks every story)

- [X] T003 [P] Add `BackendInfo`, `LookupBackend`, `IsValidBackendName`, `IsValidBackendKey`, URL
  templates, `SetBackendHostCheck` and `AllowsHost` in `sdk/core/policy/v1alpha2/backend.go` (#4264)
- [X] T004 [P] Add the routing fields `BackendName`, `BackendClusterName` and `BackendKey` in
  `sdk/core/policy/v1alpha2/action.go` (#4264)
- [X] T005 [P] Add the fault codes `FaultCodeBackendUnavailable` (905008) and
  `FaultCodeNoBackendAvailable` in `sdk/core/policy/v1alpha2/fault_codes.go` (#4264). The move of
  `FaultCodeNoBackendAvailable` from 960006 to 960007, after main took 960006, is pushed on #4264.
- [X] T006 [P] Add the `StoredBackend` model, with `Revision()`, `ClusterName()` and templates, in
  `gateway/gateway-controller/pkg/models/backend.go` and `backend_template.go` (#4265)
- [X] T007 Add the `backends` table to `pkg/storage/gateway-controller-db{,.postgres,.sqlserver}.sql`,
  to `gateway/migrations/storage/next/{sqlite,postgres,sqlserver}.sql`, and to the SQLite 6→7 step
  in `pkg/storage/sqlite.go` (#4265)
- [X] T008 Give the `backends` columns specific types: `VARCHAR`, binary JSON, SQLite `DATETIME`,
  and SQL Server `NVARCHAR(64)` on the foreign-key columns (#4265)
- [X] T009 Add Backend persistence in `pkg/storage/backend_store.go` and `backend_memory.go`, with
  the `artifacts` row of kind `Backend` (#4265)
- [X] T010 [P] Add the `BACKEND` event type in `common/eventhub/types.go` (#4265)
- [X] T011 Add `/backends` and the Backend schemas to `gateway/gateway-controller/api/management-openapi.yaml`,
  and regenerate the server code (#4265)
- [X] T012 Add the Backend validator in `pkg/config/backend_validator.go`. It covers the name rule,
  field paths, the scheme check, URL credentials, TLS certificates and the network access
  control (#4265)

**Checkpoint**: a Backend can be validated and stored.

---

## Phase 3: User Story 1 - Manage a gateway-wide Backend (P1)

**Goal**: An administrator creates, lists, reads, replaces and deletes Backends.
**Independent test**: GWBE-001 to GWBE-004.

- [X] T013 [US1] Add the REST handlers in `pkg/api/handlers/backend_handler.go`: CRUD, a 256 KiB
  body cap (413), 409 on a duplicate, and 404. Add the roles in `cmd/controller/main.go` (#4265)
- [X] T014 [US1] Return `Location` on `POST /backends`, and document the 503 on every `/backends`
  operation (#4265)
- [X] T015 [US1] Add the Backend service in `pkg/backend/service.go`: create, update and delete,
  refusing a rename with 400 (#4265)
- [X] T016 [US1] Check endpoints against `controller.server.network_security.access_control` on
  create, update, startup and replica sync. Refusals name the field, not the URL (#4265)
- [X] T017 [P] [US1] Add scenarios GWBE-001 to GWBE-004 in `tests/framework/suites/it/features/gateway/core/backend_management.feature`,
  their list entries in `tests/framework/scenarios/on-prem/GWBE.yaml`, and the
  `backend-management` runner (#4534)
- [X] T018 [US1] Pair the 404 assertions of GWBE-002 and GWBE-010 with positive controls (#4534)
- [X] T019 [P] [US1] Write the REST reference `docs/rest-apis/gateway/backend-management.md` (#4265)
  and its product-docs copy (docs#840)

---

## Phase 4: User Story 2 - Use a Backend as an API's own upstream (P1)

**Goal**: `upstream.main.ref` and `upstream.sandbox.ref` may name a Backend. A reference to a
missing Backend is refused with 400.
**Independent test**: GWBE-010 and GWBE-012; quickstart steps 4–6.

- [X] T020 [US2] Resolve the reference in `validateUpstreamRef` (`pkg/config/api_validator.go`):
  the API's own upstream definition first, then a Backend, else 400 "…, and no Backend named '<name>'
  exists". An undeploy is never refused. Other kinds are unchanged (#4265)
- [X] T021 [US2] Make routes whose upstream names a Backend divertible (`pkg/transform/restapi.go`),
  and emit `default_backend` route metadata (`pkg/policyxds/snapshot.go`) (#4265)
- [X] T022 [US2] Bind a route's own Backend per request, with the revision pin, in
  `gateway/gateway-runtime/policy-engine/internal/xdsclient/handler.go` and `internal/kernel/translator.go` (#4265)
- [X] T023 [US2] Warn with `BACKEND_TEMPLATED` when an upstream names a templated Backend
  (`pkg/backend/service.go`) (#4265)
- [X] T024 [P] [US2] Add scenarios GWBE-010 (400, then routes, then 409) and GWBE-012 (a root
  request keeps its query string; needs #4592) (#4534)

---

## Phase 5: User Story 3 - Change a Backend without touching the APIs (P1)

**Goal**: A Backend change reaches every API that uses it, and a request never mixes revisions.
**Independent test**: quickstart step 7; the `pkg/backend` syncer tests.

- [X] T025 [US3] Build one cluster per revision, `backend_<name>_<revision>`, in
  `pkg/transform/backend_clusters.go`, with the SDS CA secret `backend_ca:<name>_<revision>` in
  `pkg/xds/sds.go` (#4265)
- [X] T026 [US3] Order the publish in `pkg/backend/sync.go` and `publisher.go`:
  - the new cluster before the record, and the old cluster after the record has moved;
  - a label-only change updates the record only;
  - revisions are retained until a publish succeeds without them.
  (#4265)
- [X] T027 [US3] Load and publish Backends before the first snapshot, and refuse to start on
  failure (`cmd/controller/main.go`) (#4265)
- [X] T028 [P] [US3] Unit tests for the publish order and replica convergence in
  `pkg/backend/backend_test.go`, raising new-file coverage to 95.0% (#4265)

---

## Phase 6: User Story 4 - Protect Backends that APIs depend on (P2)

**Goal**: The gateway refuses with 409 to delete a Backend that is a fixed target, or a certificate
that a Backend names.
**Independent test**: GWBE-005, GWBE-006, GWBE-010; quickstart step 8.

- [X] T029 [US4] Add the delete guard `References` in `pkg/backend/service.go`:
  - it covers RestApi, MCP proxies, LLM providers and proxies, and Agents with upstream
    definitions;
  - it skips an API with a same-name definition;
  - it reads the database and renders each API's templates first;
  - an API that cannot be read refuses the delete with 409, since the guard cannot tell whether
    it names the Backend.
  (#4265)
- [X] T030 [US4] Refuse the delete of a certificate that a Backend's `tls` names, merged with the
  API certificate guard, in `pkg/api/handlers/backend_handler.go` (#4265)
- [X] T031 [P] [US4] Add scenarios GWBE-005 (the guard on `targetUpstream`) and GWBE-006 (a
  same-name definition wins and does not block) (#4534)

---

## Phase 7: User Story 5 - Fixed Backend through dynamic-endpoint v1.1.0 (P2)

**Goal**: `targetUpstream` may name a Backend; requests get 503 (905008) until it exists.
**Independent test**: the dynamic-endpoint integration suite; GWBE-005.

- [X] T032 [US5] Index the parameters annotated `x-choreolabs-backend-routing` (`name` and
  `expression`) in `pkg/config/backend_routing.go` (#4265)
- [X] T033 [US5] Add the engine's `BackendName` directive in
  `policy-engine/internal/kernel/translator.go` and `execution_context.go`:
  - last-write-wins with `UpstreamName`, and the API's definition first;
  - fail closed with 503, the generic body and `x-error-id` (fault code 905008, which the
    response does not carry);
  - log the reason.
  (#4265)
- [X] T034 [US5] Write dynamic-endpoint v1.1.0 (tagging it is T064). In `policies/dynamic-endpoint/policy-definition.yaml`,
  `targetUpstream` is the only parameter, annotated `name`, with `additionalProperties: false`.
  `dynamicendpoint.go` sets `UpstreamName` and `BackendName` together (gc#508)
- [X] T035 [P] [US5] Add policy scenarios in `policies/dynamic-endpoint/it/features/dynamic_endpoint.feature`
  and `dynamic_endpoint_validation.feature` (gc#508)
- [X] T036 [P] [US5] Write the policy docs `docs/dynamic-endpoint/v1.1/`, with the `flows` block
  and the upgrade note on the behaviour change (gc#508)

---

## Phase 8: User Story 6 - Per-request routing via a custom policy (P3)

**Goal**: Custom policies route per request, including templated Backends.
**Independent test**: GWBE-008, GWBE-009; the reference policy's own suite (gc#414).

- [X] T037 [US6] Add templated Backends in `pkg/models/backend_template.go`:
  - a dynamic-forward-proxy cluster per revision in `pkg/xds/backend_dynamic_host.go`;
  - the `[router.upstream.backend_dns_cache]` keys in `gateway/configs/config-template.toml` and
    `gateway/migrations/config/next.yaml`.
  (#4265)
- [X] T038 [US6] Expand the key and check the host in `policy-engine/internal/kernel/backend_host_rule.go`.
  Set and strip `x-target-upstream-host` (#4265)
- [X] T039 [US6] Map DNS failure and cache overflow to 101503 and 303001 in
  `policy-engine/internal/kernel/fault_source.go` (#4265)
- [X] T040 [P] [US6] Add scenarios GWBE-008 (templated, 503) in `backend_management.feature` and
  GWBE-009 (access control) in `backend_templated_access_control.feature`, with the
  `backend-access-control` block (#4534)
- [X] T041 [US6] Write the reference implementation of per-request routing, kept for reference
  only and not to be merged (gc#414: `policies/dynamic-endpoint` with the expression parameters).
  `dynamic-backend-router` is only the example name of a custom policy built from it.

---

## Phase 9: User Story 7 - Manage Backends through every channel (P3)

**Goal**: The CLI, immutable files, the Kubernetes operator and replicas all handle Backends.
**Independent test**: the operator tests, the `pkg/backend` syncer tests, the immutable-loader
tests (T053) and the `ap gateway apply` integration scenarios GWBE-013 and GWBE-014 (T054).

- [X] T042 [P] [US7] Accept `kind: Backend` in `ap gateway apply -f`: `BackendHandler` in
  `cli/src/internal/gateway/resources.go`, and the paths in `cli/src/utils/constants.go` (#4265)
- [X] T043 [P] [US7] List Backend among the kinds `ap gateway apply` accepts in
  `docs/cli/gateway/README.md` (#4265)
- [X] T044 [US7] Create Backends before APIs in the immutable loader, `pkg/immutable/loader.go` (#4265)
- [X] T045 [US7] Apply `BACKEND` events from other replicas in `pkg/eventlistener/listener.go` (#4265)
- [X] T046 [US7] Keep Backends out of the control-plane push in `pkg/controlplane/sync.go` (#4265)
- [X] T047 [P] [US7] Add the Backend CRD: `kubernetes/gateway-operator/api/choreolabs/v1/backend_types.go`,
  `config/crd/bases/gateway.choreolabs.com_backends.yaml`, the Helm chart copy and RBAC (#4529)
- [X] T048 [US7] Add the Backend controller (`internal/controller/backend_controller.go`) and the
  RestApi retry with reason `BackendNotFound` (`restapi_backend_retry.go`). A 409 on delete keeps the
  finalizer (#4529)
- [X] T049 [US7] In `kubernetes/helm/operator-helm-chart/README.md`, apply the Backend CRD before
  `helm upgrade`, and describe the finalizers on rollback and uninstall (#4529)
- [X] T053 [P] [US7] Add a test that an immutable gateway loads `kind: Backend` files, creating
  Backends before APIs, in `gateway/gateway-controller/pkg/immutable/backend_loader_test.go`
  (#4265). It also covers an API naming a missing Backend, and a
  Backend file on a gateway without Backend storage. Moving `Backend` out of the loader's first
  pass makes the first test fail.
- [X] T054 [P] [US7] Test that `ap gateway apply` sends a `kind: Backend` file to `/backends`:
  integration scenarios GWBE-013 (create, then update) and GWBE-014 (a refused Backend leaves the
  stored one unchanged) in `tests/framework/suites/it/features/cli/gateway/backend.feature`, plus
  the step's cleanup unit test (#4534). They pass on SQLite,
  PostgreSQL and SQL Server. An end-to-end run replaces the `resources_test.go` unit test first
  planned here.
- [ ] T088 [P] [US7] Optional follow-up: an `ap gateway backend` command group (list, get,
  delete), like `ap gateway budget`. Not needed for SC-008: `apply` covers create and update, and
  `main` has no command group for certificates, agents, LLM providers or models either.

---

## Phase 10: User Story 8 - Audit Backend changes (P3)

**Goal**: Each Backend create, update and delete is in the audit log.
**Independent test**: GWAUD-005.

- [X] T050 [US8] Record audits with resource type `backend` in `pkg/api/handlers/backend_handler.go`.
  A failure is recorded only on 500 (#4265)
- [X] T051 [P] [US8] Name Backends in the audit note of `gateway/configs/config-template.toml`
  (#4265)
- [X] T052 [P] [US8] Add GWAUD-005 in `tests/framework/suites/it/features/gateway/observability/audit.feature`
  and `tests/framework/scenarios/on-prem/GWAUD.yaml` (#4534)

---

## Phase 11: Polish and cross-cutting

- [X] T055 [P] Document 905008 and 960007, and the 503 window during an update, in
  `docs/gateway/error-codes.md` (#4265)
- [X] T056 [P] Write the product guide `en/docs/api-gateway/next/backends/global-backends.md`, the
  CRD reference and the release notes, including the dynamic-endpoint upgrade note (docs#840)
- [X] T057 [P] Reword the comment above `backends` in the three `gateway-controller-db*.sql` files:
  APIs reach Backends through upstream references too, not only dynamic-endpoint (#4265)
- [X] T058 [P] Register the `Backend` kind with the test-framework cleanup (`tests/framework/core/cleanup/`,
  `suites/it/steps/platformgateway/cleanup.go`) (#4534)
- [X] T059 [P] Write the mTLS guide `docs/gateway/mutual-tls/connect-to-backends-with-mtls.md` (#4265)

---

## Phase 12: Open tasks before release

- [X] T060 Push the 2026-12-14 commits to their PRs, including the 960007 change in #4264
  (pushed 2026-12-14)
- [X] T061 Merge #4264, then tag `sdk/core` (merged and released as v0.5.6-alpha2 on
  2026-12-22)
- [ ] T062 Merge #4592 and #4649, then #4265. #4265's policy engine requires
  `sdk/core v0.5.6-alpha2` (bumped 2026-12-22), so the engine builds in Docker from the PR. The
  gateway release must include #4649: without it, a policy xDS response dropped under CPU
  starvation can leave a Backend's routes answering 503 after an update.
- [ ] T063 Merge #4529 and #4534, then release the test framework
- [ ] T064 Finish gc#508:
  1. Require the released SDK (done 2026-12-22: `sdk/core v0.5.6-alpha2`).
  2. Merge once its CI "latest" leg uses a gateway that includes #4265.
  3. Tag dynamic-endpoint v1.1.0 before the gateway release build.
  4. Update the gateway build pins.
- [ ] T065 Merge docs#840 with the gateway release
- [x] T066 Re-run the dynamic-endpoint policy suite (gc#508) on the rebased code. The GWBE and
  `sandbox_routing` scenarios on SQLite, PostgreSQL and SQL Server, GWAUD-005, and the end-to-end
  demo walkthrough (183 checks) already passed on the rebased code on 2026-12-14. The policy suite
  passed on images built from #4265 at `d66a7d1da` on 2026-12-14: 169 scenarios in 28 runs on
  SQLite, PostgreSQL and SQL Server, including the Backend scenarios (503 until the Backend exists,
  409 on delete while named, an upstream definition wins over a Backend of the same name).
- [ ] T068 Run the design's performance plan and record the results in `gateway/perf/README.md`
  (spec Open Question 1). A first local comparison ran on 2026-12-14 (one laptop, runtime 2 CPUs,
  one Backend), kept outside the repository because it is not a perf-lab run: `main` at
  `1eeae313e` against #4265 at `d66a7d1da`, every request answered 200.
  - Routes that name no Backend: unchanged (plain about 12,400 against 12,800 req/s; upstream
    definition plus dynamic-endpoint 4,237 against 4,205).
  - Backend routes: `upstream.main.ref` 4,207 and dynamic-endpoint `targetUpstream` 4,201 req/s,
    within 1% of today's upstream-definition route, so the ±3% gate is met at one Backend.
  - At 10 TPS every route had p95 under 4.3 ms and p99 under 5 ms.
  - Still to do: the perf-lab run, 1k and 10k Backends, and control-plane scale.
- [ ] T069 Decide spec Open Questions 2 (the update window) and 3 (the dynamic-endpoint behaviour
  change)
- [x] T070 Test a rollback: the previous image on the new schema, with and without Backend
  references. Done 2026-12-14 on SQLite and PostgreSQL: images from #4265 (`d66a7d1da`) to images
  from `main` (`1eeae313e`) on the same database, and forward again; 23 checks each, all passed.
  - A Backend that no API names: the previous controller starts, APIs serve, and the Backend is
    still there after rolling forward. It logs `Unknown event type received event_type=BACKEND`
    once per Backend change.
  - An API whose `upstream.main.ref` names a Backend: the previous controller exits ("upstream
    definition 'X' referenced but no definitions provided"), and the runtime gets no
    configuration, so every API stops answering. With `skip_invalid_deployments_on_startup = true`
    it starts; that API answers 404, and the rest serve.
  - `targetUpstream` naming a Backend: on an API with no upstream definitions or sandbox, the
    previous dynamic-endpoint (v1.0) sends the traffic to the main upstream.
  - Not tested: immutable mode and SQL Server.
- [ ] T071 Write the threat model, and get the architecture, security and peer reviews and named
  approvers for the DB schema and the SDK API (delivery checklist). The threat model draft was
  written on 2026-12-14 from the team template: 6 interactions, 10 residual risks with proposed
  states, 2 security exceptions requested (no dial-time address check for fixed endpoints;
  escaped slashes, #4541) and 7 issues to create. The reviews and approvals are still to do.
- [ ] T072 Write an incident runbook (startup refusal, 905008, rollback), and decide whether a
  905008-rate metric or alert is needed. The runbook was written on 2026-12-14, kept outside the
  repository, with every log line checked against #4265. The metric decision is still open.

## Follow-ups (known limitations listed in #4265)

- [ ] T073 ACK-gated cutover: treat a Backend change as applied only once Envoy and the policy
  engine acknowledge it. This closes the 503 window during updates.
- [ ] T074 Warn at deploy time when `targetUpstream` names neither an upstream definition nor an
  existing Backend
- [ ] T075 Check at deploy time that a custom policy's expression compiles. Today it is accepted,
  and the route answers 500 (905005). Listed as a follow-up in the design's risks.
- [ ] T076 Bridge `BackendName` to the Python policy executor
- [ ] T077 Add an `ap gateway backend` command group (create, list, get, delete)
- [ ] T078 Make the reference guards atomic across replicas: a Backend delete racing an API deploy,
  and a certificate delete racing a Backend write
- [ ] T079 Certificate guard across replicas: see the revisions another replica still serves
- [ ] T080 Retry a replica's reload of a Backend after a database error, with backoff by UUID
- [ ] T081 Publish a large catalog at startup in one snapshot. Today startup is quadratic in the
  number of Backends.
- [ ] T082 Dial-time address checks for API upstreams and fixed Backends (exception 1/2)
- [ ] T083 Path canonicalization defaults, #4541 (exception 2/2)
- [ ] T084 Load certificates on an immutable gateway, so that a Backend whose `tls` names one can
  load
- [ ] T085 Operator: remove a Backend from the previous gateway when a label change makes a
  different gateway select it. Today a relabel deploys it to the newly selected gateway and leaves
  the previous gateway's copy, and a relabel on a Backend whose last deploy failed waits for a
  spec change.
- [X] T086 DNS cache validation message: it said "must be from 1000" although 0 (keep the default)
  is accepted, and the template did not say that 0 means the default (#4265)
- [X] T089 Bare-context path: on a wildcard route, a request to the API's context with nothing
  after it reached a policy-chosen target with base path `/v2` as `/v2/`, where the route's own
  rewrite forwards `/v2`. #4592 now marks a wildcard operation's route, and the request
  transformation script completes the bare context there as the route does (`UPATH-008`).

## Phase 2 of the feature (out of scope here)

- [ ] T087 Control plane: Backends in platform-api and the portal.
  - Deploy per gateway, or to all gateways (D14).
  - Refuse a delete while the Backend is deployed (D17).
  - Order a Backend's deploy before an API that names it (D21, open).
  - Refuse deploys to older gateways (D15).

## Dependencies and execution order

- Setup (T001–T002) is independent of the other tasks. Both merge before #4265: GWBE-012 needs
  T001 (#4592), and the gateway release needs T002 (#4649).
- Foundational (T003–T012) blocks every story. The SDK tasks (T003–T005) block the engine work
  (T022, T033, T038) and gc#508 (T034).
- US1 → US2 → US3 are the P1 core. US4–US8 build on US1 and US2.
- Release order: T061 → T062 (#4592 and #4649, then #4265) → T063 → T064 → T065.
