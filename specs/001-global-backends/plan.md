# Implementation Plan: Global Backends (phase 1, gateway)

**Branch**: `001-global-backends` (retroactive; code on `feature/global-dynamic-endpoints`) |
**Date**: 2026-12-14 | **Spec**: [spec.md](spec.md)
**Input**: Feature specification from `/specs/001-global-backends/spec.md`

**Note**: This plan was written after the implementation, to record it in the Spec Kit workflow.
Every path below exists in the code at the head of #4265.

## Summary

Phase 1 adds a gateway-wide named upstream, `kind: Backend` (`gateway.choreolabs.com/v1`). It is
managed through:

- `/backends` on the gateway management API;
- `ap gateway apply`;
- immutable artifact files;
- a Kubernetes CRD.

An API reaches a Backend in three ways:

1. A REST API's `upstream.main.ref` or `upstream.sandbox.ref` names it. Deploy is refused with
   400 if the Backend does not exist.
2. The built-in dynamic-endpoint v1.1.0's `targetUpstream` names it. Requests get 503 (fault
   code 905008) until the Backend exists.
3. A custom policy chooses it per request through the SDK.

In every case, the API's own upstream definition of the same name wins.

Each routing-relevant change is a new revision with its own Envoy cluster, so a request never
mixes versions. Deleting a Backend that a deployed API names as a fixed target is refused with
409. Backends stay gateway-local; the control plane is phase 2.

## Technical Context

**Language/Version**: Go 1.26.11 in every module touched: gateway-controller, policy-engine,
`sdk/core`, the CLI and the Kubernetes operator.

**Primary Dependencies**:
- Envoy, driven over xDS by `github.com/envoyproxy/go-control-plane` v0.14.0.
- The policy engine as Envoy's external processor.
- The CEL engine already used by the policy engine, for the reference custom policy only.
- No new third-party Go module in #4265.

**Storage**: The gateway-controller database: SQLite, PostgreSQL or SQL Server. It gains a new
`backends` table and an `artifacts` row per Backend. Also an in-memory Backend store.

**Testing**:
- Go unit tests in `sdk/core`, the policy engine, the controller and the operator. The CLI's
  Backend path has integration scenarios only (GWBE-013, GWBE-014).
- Integration scenarios in `tests/framework` (GWBE, GWAUD-005), on SQLite, PostgreSQL and SQL
  Server.
- The dynamic-endpoint integration suite in wso2/gateway-controllers.

**Target Platform**: Linux containers (Docker Compose, Helm, the Kubernetes operator), and the
immutable gateway mode.

**Project Type**: Multi-module monorepo:
- a control-plane service (gateway-controller);
- a data-plane runtime (Envoy plus the policy engine);
- an SDK library;
- a CLI;
- a Kubernetes operator.
Plus a policy in a separate repository.

**Performance Goals**: NEEDS CLARIFICATION. The design's performance plan sets relative gates,
for example "within ±3% of v1.0 targetUpstream" and "flat across Backend counts" for 1, 1k and
10k Backends. It sets control-plane gates "from the first run". The first local run
(2026-12-14, one Backend) met the request-overhead gate; Backend counts and control-plane scale
are not measured yet (spec Open Question 1).

**Constraints**:
- Backend request bodies of at most 256 KiB.
- The Backends of one gateway stay under 8 MiB of published records together.
- A templated-host DNS cache of 1024 hosts with a 300000 ms TTL by default.
- Byte-identical routing for APIs that name no Backend.
- The controller and runtime are upgraded together.
- PostgreSQL and SQL Server need the migration step before the upgrade.

**Scale/Scope**: About 120 files in #4265 (about +15,700/−1,000 lines against its base), with
smaller changes in #4529, #4534 and gc#508; the counts change with each push. The Backends of one
gateway are bounded by size, not by number (8 MiB of published records together); scale within
that bound is to be measured.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

Against `.specify/memory/constitution.md` v1.0.0, which is not committed to this repository.

| Principle | Status | Evidence |
|---|---|---|
| I. Fail closed on every entry point | PASS | See I-1 to I-4 below. |
| II. Validate every outbound destination | PASS with 2 exceptions | See II-1 to II-4 below, and Complexity Tracking. |
| III. Shipped schemas frozen; upgrade path | PASS | See III-1 to III-4 below. |
| IV. Tests start from a scenario list | PASS (after 2026-12-14) | See IV-1 to IV-3 below. |
| V. Config, dependencies, docs | PASS, one pending step | See V-1 to V-4 below. |
| Additional: no deferring behind a comment | PASS | Both gaps are raised as exceptions in #4265's description, not as `TODO` comments. |
| Workflow: Spec Kit artifacts | DEVIATION | These artifacts were written after the code (2026-12-14). The workflow standard (#3545) predates the feature. |

**I. Fail closed**

- I-1: Role map in `cmd/controller/main.go`. Writes need `admin`; reads allow `admin` and
  `developer`.
- I-2: Errors carry fields, not internals: a 400 names fields, never URLs.
- I-3: Every unroutable request gets the one generic 503 body with an error ID.
- I-4: The controller refuses to start if Backends can't be loaded or published.
  The delete guard lives in `pkg/backend/service.go`, which every channel uses.

**II. Outbound destinations**

- II-1: Endpoints go through the shared `netguard` access control on create, update, startup and
  replica sync. Templated hosts are checked per request by the engine and by the DNS cache's
  address filter.
- II-2: User info in a URL is refused.
- II-3: Request bodies are capped (413).
- II-4: Two exceptions were requested (see Complexity Tracking).

**III. Schema**

- III-1: Additive only: a new table.
- III-2: The DDL is identical across the base schema files and the `gateway/migrations/storage/next/`
  steps for all three dialects. Statements are guarded, and queries are parameterized.
- III-3: `check-migration-steps.sh` passes.
- III-4: No `data_version` column (R5), consistent with the other per-kind tables.
  The SQLite 6→7 step is unreleased. If a release ships version 7 first, the step moves to 7→8.

**IV. Tests**

- IV-1: Scenario list `tests/framework/scenarios/on-prem/GWBE.yaml` with GWBE-001 to GWBE-006,
  GWBE-008 to GWBE-010 and GWBE-012 to GWBE-017 (#4534). GWBE-007 and GWBE-011 are retired.
- IV-2: The cleanup registry covers the `Backend` kind.
- IV-3: Positive controls were added for GWBE-002 and GWBE-010 on 2026-12-14. Judgement items
  remain: `@type:negative` tags, a hard-coded apiVersion.

**V. Config, dependencies, docs**

- V-1: The new keys `router.upstream.backend_dns_cache.max_hosts` and `.host_ttl_ms` are not
  booleans. They are in `config-template.toml` and `gateway/migrations/config/next.yaml`.
- V-2: No new modules.
- V-3: The policy engine requires `sdk/core` v0.5.6-alpha2, the release of #4264's SDK (bumped in
  #4265 on 2026-12-22).
- V-4: There is no `kb/` bundle on main, so `feature-docs.md` has no doc to update. Repo docs and
  #840 are updated.

## Project Structure

### Documentation (this feature)

```text
specs/001-global-backends/
├── plan.md              # This file
├── research.md          # D1–D21, 2026-12-10 and 2026-12-14 decisions
├── data-model.md        # Backend, revision, artifacts row, backends table, lifecycle
├── quickstart.md        # Local walkthrough
├── contracts/
│   ├── backends-openapi.yaml       # /backends slice of management-openapi.yaml
│   ├── policy-sdk.md               # sdk/core v0.5.6-alpha2 surface
│   └── policy-engine-routing.md    # controller ↔ engine ↔ router routing contract
├── checklists/
│   └── requirements.md
└── tasks.md
```

### Source Code (repository root)

```text
sdk/core/policy/v1alpha2/
├── backend.go               # BackendInfo, LookupBackend, templates, host check, name/key rules
├── action.go                # BackendName, BackendClusterName, BackendKey
└── fault_codes.go           # 905008, 960007

gateway/gateway-controller/
├── api/management-openapi.yaml           # /backends, BackendRequest, Backend, ...
├── cmd/controller/main.go                # startup load/publish, role map, wiring
├── pkg/api/handlers/backend_handler.go   # REST handlers, 256 KiB cap, Location, 503, audit
├── pkg/backend/{service,sync,publisher}.go   # CRUD, delete guard, revisions, replica sync
├── pkg/config/backend_validator.go       # Backend validation
├── pkg/config/backend_routing.go         # x-choreolabs-backend-routing index
├── pkg/config/api_validator.go           # upstream ref → Backend (400 if missing)
├── pkg/models/{backend,backend_template}.go  # StoredBackend, Revision, ClusterName, templates
├── pkg/storage/{backend_store,backend_memory}.go
├── pkg/storage/gateway-controller-db{,.postgres,.sqlserver}.sql
├── pkg/storage/sqlite.go                 # migrateSchemaV6ToV7 creates backends
├── pkg/transform/{backend_clusters,restapi}.go   # clusters per revision, divertible routes
├── pkg/xds/{backend_dynamic_host,sds,snapshot,translator}.go  # DFP cluster, CA secrets, cluster_header
├── pkg/policyxds/snapshot.go             # default_backend route metadata, Backend records
├── pkg/eventlistener/listener.go         # BACKEND events
├── pkg/immutable/loader.go               # Backends before APIs
├── pkg/upstreamguard/                    # shared upstream checks
└── pkg/controlplane/sync.go              # skips KindBackend

gateway/gateway-runtime/policy-engine/internal/
├── kernel/{translator,execution_context,backend_host_rule,fault_source,extproc}.go
├── constants/constants.go                # x-target-upstream(-host), TerminalReasonBackendUnavailable
└── xdsclient/handler.go                  # default_backend

gateway/migrations/storage/next/{sqlite,postgres,sqlserver}.sql   # guarded CREATE TABLE backends
gateway/migrations/config/next.yaml        # backend_dns_cache keys
gateway/configs/config-template.toml       # backend_dns_cache, audit note, limitation note
httpkit/netguard/prefixes.go
common/eventhub/types.go                   # EventTypeBackend = "BACKEND"
cli/src/internal/gateway/resources.go      # BackendHandler
cli/src/utils/constants.go                 # /backends paths
docs/gateway/error-codes.md, docs/rest-apis/gateway/backend-management.md,
docs/gateway/mutual-tls/connect-to-backends-with-mtls.md

kubernetes/gateway-operator/               # #4529
├── api/choreolabs/v1/backend_types.go
├── config/crd/bases/gateway.choreolabs.com_backends.yaml
├── internal/controller/{backend_controller,restapi_backend_retry,restapi_controller}.go
└── internal/gatewayclient/{paths,rest_api}.go
kubernetes/helm/operator-helm-chart/{crds/gateway.choreolabs.com_backends.yaml,README.md}

tests/framework/                           # #4534
├── scenarios/on-prem/{GWBE,GWAUD}.yaml
├── suites/it/features/gateway/core/{backend_management,backend_templated_access_control}.feature
├── suites/it/features/gateway/observability/audit.feature
└── suites/it/blocks/gateway.yaml          # backend-management, backend-access-control runners

wso2/gateway-controllers (#508): policies/dynamic-endpoint/, docs/dynamic-endpoint/v1.1/
wso2/docs-api-platform (#840): en/docs/api-gateway/next/backends/global-backends.md
```

**Structure Decision**:
- Backends follow the existing per-kind pattern: a handler, a service, a store, a validator and a
  transformer in the gateway-controller.
- They are kept out of the API registries (`builtinResourceTables`, the runtime bootstrap),
  because those treat every row as an API.
- Routing reuses the existing `cluster_header` mechanism and the policy engine's lazy resources.

## Phases

| Phase | Output | State |
|---|---|---|
| 0. Research | `research.md` (D1–D21; the 2026-12-10 and 2026-12-14 changes) | Done |
| 1. Design and contracts | `data-model.md`, `contracts/*`, `quickstart.md` | Done |
| 2. Tasks | `tasks.md` | Done; open tasks listed |

**Delivery and merge order** (from #4265 and the design):

1. #4592 (path rewrite fix, needed by Backend routes for a root operation with a query string)
   and #4649 (never drop a policy xDS response). The gateway release must include #4649:
   without it, a policy xDS response dropped under CPU starvation can leave a Backend's routes
   answering 503 after an update.
2. #4264: SDK. Then tag `sdk/core` (done 2026-12-22: merged and released as v0.5.6-alpha2).
3. #4265, which includes the policy-engine `go.mod` bump.
4. #4529 (operator) and #4534 (test framework). Then a test framework release.
5. gc#508 (dynamic-endpoint v1.1.0). Then the gateway build pins.
6. docs#840.

**Upgrade path**:
- Apply the `backends` step to PostgreSQL and SQL Server before the new image; SQLite upgrades
  itself.
- Kubernetes: apply the Backend CRD before `helm upgrade`.
- Rollback: before rolling back, change every API whose upstream reference names a Backend. An
  older controller refuses such an API at startup. Also change or remove every policy
  `targetUpstream` that names a Backend: the older dynamic-endpoint ignores it, so on an API with
  no upstream definitions and no sandbox the requests go to the main upstream with no error. The
  full procedure is in `wso2/implementation.md` §8 and in the spec's Edge Cases ("Rollback").

## Complexity Tracking

| Item | Why needed | Simpler alternative rejected because |
|---|---|---|
| **Exception 1 (ssrf-prevention, directive 2)**: no dial-time address check for fixed Backend endpoints, which are checked on save, startup and replica sync | Envoy re-resolves STRICT_DNS clusters itself, and those clusters have no address filter. | The DFP cluster has a filter but can't serve weighted multi-endpoint Backends. API upstream URLs have the same limitation today; one follow-up issue will cover both. |
| **Exception 2 (go-control-plane-xds-security, directive 6)**: `PathWithEscapedSlashesAction` stays `KEEP_UNCHANGED` (#4541) | The defaults predate the feature, and this PR adds no HCM. | Changing it alters `%2F`/`%5C` handling for every API on every gateway, so it needs its own change and a migration note. |
| One Envoy cluster per Backend revision (D20) | A request never mixes one revision's base path with another revision's endpoints. | One cluster updated in place lets the record and the cluster disagree during an update. |
| The controller refuses to start without the `backends` table | Fail closed: never serve APIs that name Backends without them. | Starting with `/backends` disabled was considered and not proposed. Main's per-kind loading does not do it either. |

## Contradictions found (code wins)

| Source says | Code says |
|---|---|
| The shared policy code for "no Backend available" is `960006`. This is in the design, #4264, #4265, gc#414 and the final plan. | `FaultCodeNoBackendAvailable = "960007"`. Main now uses `960006` for `FaultCodeModelNotFound`. #4264 and #4265 use `960007` as of 2026-12-14. |
| Gateway storage is "still schema v6", and Backends add "no schema-version bump" (design). | `currentSchemaVersion = 7` (from main). `backends` is created in `migrateSchemaV6ToV7`. The feature itself adds no bump. |
| "Labels only organize Backends; routing never reads them" (design, final plan). | The SDK exposes `BackendInfo.Labels` and `MatchesLabels`, and the OpenAPI says a custom policy can read labels. Built-in routing by name never reads them. |
| The schema-file comments say Backends are routed "through the dynamic-endpoint policy". | Upstream references also route to Backends (`pkg/config/api_validator.go`, `default_backend`). The comment was stale. #4265 rewords it in all three `gateway-controller-db*.sql` files to "an upstream ref or a policy" (T057, done). |
| The design's testing table says the GWBE scenarios cover immutable mode, CLI apply and replicas. It also lists `pkg/immutable` tests for Backends loaded before APIs. | Resolved on 2026-12-14. `pkg/immutable/backend_loader_test.go` (#4265, T053) covers Backends loaded before APIs, and GWBE-013 and GWBE-014 (#4534, T054) cover `ap gateway apply`. Replica sync is covered by `pkg/backend` syncer tests. |
| Before 2026-12-14 the PR heads had `TEXT` columns, no `Location` header, and no GWAUD-005. | Resolved: pushed to #4265 and #4534 on 2026-12-14, with `VARCHAR` and binary columns, the `Location` header and a documented 503, and GWAUD-005. |
