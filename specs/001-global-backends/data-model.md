# Data Model: Global Backends (phase 1)

Paths are relative to `gateway/gateway-controller/` unless they say otherwise.

## Backend (the resource)

The resource as users write it, and as `POST`/`PUT /backends`, `ap gateway apply -f`, immutable
files and the Kubernetes CRD accept it. Schema: `BackendRequest` in
`contracts/backends-openapi.yaml`. Validation: `pkg/config/backend_validator.go`.

```yaml
apiVersion: gateway.choreolabs.com/v1   # the only value accepted
kind: Backend                            # the only value accepted
metadata:
  name: tenant-b          # 3–40 chars, ^[a-z0-9]+(-[a-z0-9]+)*$; unique per gateway; never renamed
  labels:                 # optional; organize Backends; a custom policy may read them
    team: orders
spec:
  displayName: Orders backend for tenant B   # optional, max 253
  description: ...                           # optional, max 1023
  basePath: /v1           # optional; starts with "/", no trailing "/", path characters only; replaces the API context
  endpoints:              # one or more
    - url: https://orders-tenant-b:9443  # scheme://host[:port]; no path, query, fragment or user info; https:// when tls is set
      weight: 70                         # 0–100; omitted or 0 counts as 1
  timeout:
    connect: 2s
  tls:                    # optional
    identity: <certificate name>       # client certificate the gateway presents
    trustedCAs: [<certificate name>]   # CAs the upstream's certificate must chain to
    verifyHostName: true
```

| Field | Rule (enforced by) |
|---|---|
| `apiVersion`, `kind` | Exactly `gateway.choreolabs.com/v1` and `Backend` (validator). |
| `metadata.name` | 3–40 characters, `^[a-z0-9]+(-[a-z0-9]+)*$`. SDK `IsValidBackendName`, the validator, and a CEL rule on the CRD. |
| `metadata.name` on `PUT` | Must equal the path's `{id}`, else 400 "a Backend cannot be renamed" (`pkg/backend/service.go`). |
| `spec.endpoints[].url` | Has a host and an optional port of 1–65535. No user info: credentials are refused with 400. All endpoints use one scheme. |
| `spec.endpoints[].url` | Checked against `controller.server.network_security.access_control` on create, update, startup and replica sync. A refusal names the field, not the URL. |
| `spec.endpoints[].weight` | 0–100, using the same check as `upstreamDefinitions` (`validateUpstreamDefinitionsList`). |
| `spec.basePath` | Starts with `/`, does not end with `/`, and holds path characters only: `?`, `#` and spaces are refused with 400 (validator). |
| `spec.tls` | The named certificates must exist (`UpstreamTLSValidator`). |
| Request body | At most 256 KiB, else 413 (`pkg/api/handlers/backend_handler.go`). |
| All Backends of a gateway | Their published records stay under 8 MiB together. A create or update that would take them over is refused with 400 on `spec`; a write that does not grow them is allowed (`pkg/backend/service.go`). |

### Templated Backend

A templated Backend has exactly one endpoint, and the first label of its host holds a placeholder
that its author names, for example `https://billing-{region}.internal.example.com:8443`.

- The placeholder is `{` + a lowercase letter + up to 31 of `[a-z0-9_]` + `}`.
- At least one fixed label follows the placeholder. The URL has no path, query or user info.
- The per-request key must be one DNS label: `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`
  (SDK `IsValidBackendKey`).
- The key replaces the placeholder whatever its name. Every host a templated Backend reaches
  therefore ends in the template's fixed domain.

## Stored form

`models.StoredBackend` (`pkg/models/backend.go`):

| Field | Meaning |
|---|---|
| `UUID` | Generated on create. A Backend created again under the same name has a new UUID. |
| `Configuration` | The full `BackendRequest`. |
| `Origin` | `gateway_api` for the management API, CLI and immutable files. |
| `CreatedAt`, `UpdatedAt` | Timestamps. |

### `backends` table (one row per Backend)

Created by the schema files in `pkg/storage/` and by the upgrade steps in
`gateway/migrations/storage/next/{sqlite,postgres,sqlserver}.sql`. SQLite also creates it in
`migrateSchemaV6ToV7` (`pkg/storage/sqlite.go`, `currentSchemaVersion = 7`).

| Column | SQLite | PostgreSQL | SQL Server |
|---|---|---|---|
| `uuid` | `VARCHAR(40) NOT NULL` | `VARCHAR(40) NOT NULL` | `NVARCHAR(64) NOT NULL` |
| `gateway_id` | `VARCHAR(64) NOT NULL` | `VARCHAR(64) NOT NULL` | `NVARCHAR(64) NOT NULL` |
| `handle` (the name) | `VARCHAR(40) NOT NULL` | `VARCHAR(40) NOT NULL` | `VARCHAR(40) NOT NULL` |
| `configuration` (JSON bytes) | `BLOB NOT NULL` | `BYTEA NOT NULL` | `VARBINARY(MAX) NOT NULL` |
| `created_at`, `updated_at` | `DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP` | `TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP` | `DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME()` |

All three dialects have the same keys:

- `PRIMARY KEY (gateway_id, uuid)`;
- `UNIQUE (gateway_id, handle)`;
- `FOREIGN KEY (gateway_id, uuid) REFERENCES artifacts (gateway_id, uuid) ON DELETE CASCADE`.

Every statement is guarded: `CREATE TABLE IF NOT EXISTS`, and on SQL Server
`IF OBJECT_ID(N'dbo.backends', N'U') IS NULL`. Running a step twice is a no-op.

On SQL Server, `uuid` and `gateway_id` are `NVARCHAR(64)` because a foreign key's columns must
have the same type and length as `dbo.artifacts`. The table has no `data_version` column. Neither
do the other per-kind tables; `artifacts` carries it.

### `artifacts` row (one per Backend)

Written in the same transaction as the `backends` row (`pkg/storage/backend_store.go`,
`insertBackendArtifactRow`):

| Column | Value |
|---|---|
| `kind` | `Backend` |
| `handle`, `display_name` | the Backend name |
| `version` | `""` (Backends are unversioned) |
| `desired_state` | `deployed` |
| `origin` | the stored `Origin` |
| `deployed_at` | the create time. It is updated on every update, because a Backend is live as soon as it is stored. |
| `cp_sync_status`, `cp_sync_info`, `cp_artifact_id` | `NULL`. The control-plane push leaves Backends out; `pkg/controlplane/sync.go` also skips `KindBackend`. |

- Backends are not in `builtinResourceTables` or the runtime bootstrap, so they never enter API
  hydration, snapshot translation as an API, or `config_dump.apis`.
- A delete removes the `backends` row and the `artifacts` row of kind `Backend`.

## Revision

`StoredBackend.Revision()` is the first 12 hex characters of
`SHA-256(UUID ‖ 0x00 ‖ JSON(upstream definition))`.

- The upstream definition is the Backend projected onto an `upstreamDefinitions` entry: name,
  endpoints (with weights), base path, timeout and TLS.
- Labels, display name and description are not in the hash.
- The cluster is `backend_<name>_<revision>` (`ClusterName()`). `backend_` is reserved: no
  API-owned cluster uses it.
- A templated Backend's revision gets a dynamic-forward-proxy cluster. It uses the gateway-wide DNS
  cache `[router.upstream.backend_dns_cache]` (`max_hosts` 1024, `host_ttl_ms` 300000 by default).
- When `tls.trustedCAs` is set, the revision's CA bundle is served over SDS as the secret
  `backend_ca:<name>_<revision>`.

## Backend record (read by policies and the policy engine)

The controller publishes one lazy resource of type `Backend` (`LazyResourceTypeBackend`) per
Backend, over the policy xDS channel. The SDK parses it into `BackendInfo`
(`sdk/core/policy/v1alpha2/backend.go`):

| Record key | `BackendInfo` field | Meaning |
|---|---|---|
| `name` | `Name` | metadata.name |
| `clusterName` | `ClusterName` | the cluster of the revision this record describes |
| `basePath` | `BasePath` | prefixed to the path after the API context is stripped; empty is sent as `/` |
| `labels` | `Labels` | metadata.labels |
| `urlTemplate` | `URLTemplate` | set only for a templated Backend |
| `hostRule` | `HostRule` | for a templated Backend, the access control's hostname rule (`Mode`, `Hostnames`) |

## Fixed-target reference (what the delete guard counts)

`backend.Reference` (`pkg/backend/service.go`, `References`). Each reference has:

- the API handle;
- the API kind;
- the field path, for example `spec.upstream.main.ref` or `spec.operations[0].policies`. The path
  is given for RestApi and Agent; other kinds report no field path.

Counted:

- a RestApi's `upstream.main.ref` or `upstream.sandbox.ref`;
- policy parameters annotated `x-choreolabs-backend-routing: name`, at API or operation level,
  on every kind that is stored as a REST configuration (RestApi, plus the kinds rendered into it,
  such as MCP proxies and LLM providers and proxies);
- an Agent's policy parameters, only when the Agent has upstream definitions.

Not counted:

- an API with an upstream definition of the Backend's name;
- per-request (expression) choices;
- values set only in gateway configuration (`systemParameters`).

## State and lifecycle

```text
            POST /backends (or CLI apply, immutable file, CRD)
                       │ validate → 400 / 409 (duplicate) / 413 / 503 (no storage support)
                       ▼
   ┌──────────────► Stored (revision R1) ─── cluster backend_<name>_R1 pushed, then record R1 published
   │                   │
   │  PUT (labels/displayName only)       PUT (endpoints, weights, basePath, TLS, timeout)
   │   → record updated, same revision    → cluster R2 pushed → record names R2 → cluster R1 removed
   │                   │
   │            DELETE /backends/{id}
   │                   ├─ a deployed API names it as a fixed target → 409, stays Stored
   │                   ├─ a deployed API cannot be read, so the check cannot be made → 409, stays Stored
   │                   └─ otherwise → rows deleted, record removed, cluster removed → Gone
   │                                   (requests still choosing it get 503 905008)
   └── POST again with the same name → new UUID → new revisions
```

- **Ordering.** On startup the controller loads all Backends and publishes them before the first
  snapshot. If loading or publishing fails, it logs "Refusing to start: global backends could not
  be loaded/published" and exits. On an immutable gateway, Backends are created before APIs.
- **Retained revisions.** A revision whose record the policy engine may still hold keeps its
  cluster until a publish succeeds without it (`pkg/backend/sync.go`). The certificate delete
  guard also counts these revisions.
- **Replicas.** Each write publishes a `BACKEND` event (`common/eventhub/types.go`) with a new
  event ID. Every other replica reloads that Backend by UUID and applies it.
- **Per request.** A route bound to its own Backend (`default_backend` route metadata) is pinned
  to the revision current at binding. If the revision changes before routing, the request fails
  closed (`revision_changed`). A policy may pin the revision it checked with
  `BackendClusterName`.
- **Audit** (when `[controller.audit] enabled = true`):
  - every successful create, update and delete gets a record with resource type `backend`;
  - a failed change is recorded only when the answer is 500.
