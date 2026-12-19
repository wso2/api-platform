# **Proposed DB Schema**

# 1. Summary of Changes

| Component | Object | Change | Shipped table? | Upgrade path |
| :---- | :---- | :---- | :---- | :---- |
| Gateway controller | `backends` | New table | No | Guarded `CREATE TABLE` per dialect in `gateway/migrations/storage/next/`; SQLite also creates it in its version 6 to 7 upgrade step |
| Gateway controller | `artifacts` | New rows of `kind = 'Backend'` (data only, no DDL) | Yes | N/A |

The gateway's SQLite schema version is 7, which comes from `main`; this feature adds its table to the existing, unreleased 6-to-7 step and adds no version bump of its own.

# 2. Gateway Controller (Data Plane gateway)

One row per Backend, holding the Backend exactly as the user wrote it. The routing revision is derived from the row on read, so nothing else is stored. Each row has a matching `artifacts` row of kind `Backend`, written in the same transaction, so a Backend is tracked like other gateway artifacts while staying out of the API tables and the API hydration path.

**New table**

PostgreSQL (`gateway/gateway-controller/pkg/storage/gateway-controller-db.postgres.sql`, `gateway/migrations/storage/next/postgres.sql`):

```sql
CREATE TABLE IF NOT EXISTS backends (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    configuration BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);
```

SQLite (`gateway/gateway-controller/pkg/storage/gateway-controller-db.sql`, `gateway/migrations/storage/next/sqlite.sql`, and `migrateSchemaV6ToV7` in `pkg/storage/sqlite.go`):

```sql
CREATE TABLE IF NOT EXISTS backends (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    configuration BLOB NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);
```

SQL Server (`gateway/gateway-controller/pkg/storage/gateway-controller-db.sqlserver.sql`, `gateway/migrations/storage/next/sqlserver.sql`):

```sql
IF OBJECT_ID(N'dbo.backends', N'U') IS NULL
CREATE TABLE dbo.backends (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    configuration VARBINARY(MAX) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);
```

On SQL Server, `uuid` and `gateway_id` are `NVARCHAR(64)` because a foreign key's columns must have the same type and length as the `dbo.artifacts` columns they reference. The column types follow the `budgets` table, at the request of the team's DB review of 2026-12-14, except `handle`: it is `VARCHAR(40)`, the R3 handle width, which the schema rules apply to the gateway controller since #4671. A Backend name is at most 40 characters.

**`artifacts` row per Backend** (no schema change)

| Column | Value |
| :---- | :---- |
| `kind` | `Backend` |
| `handle`, `display_name` | the Backend name |
| `version` | empty string (Backends are unversioned) |
| `desired_state` | `deployed` |
| `origin` | `gateway_api` (management API, CLI, Kubernetes operator and immutable files all use it) |
| `deployed_at` | the create time, updated on every update, because a Backend is live as soon as it is stored |
| `cp_sync_status`, `cp_sync_info`, `cp_artifact_id` | `NULL`, so the control-plane push leaves Backends out |

**Indexes**

No separate index. The two constraints serve every query in `pkg/storage/backend_store.go`:

* `PRIMARY KEY (gateway_id, uuid)`: read, update and delete by UUID (`WHERE uuid = ? AND gateway_id = ?`), and the list (`WHERE gateway_id = ? ORDER BY handle`, served by the leading `gateway_id`).
* `UNIQUE (gateway_id, handle)`: read by name (`WHERE gateway_id = ? AND handle = ?`) and the one-name-per-gateway rule; a unique violation is answered with 409.

# 3. Dialect Coverage

| Dialect | Schema file | Updated |
| :---- | :---- | :---- |
| PostgreSQL | `gateway/gateway-controller/pkg/storage/gateway-controller-db.postgres.sql`; step `gateway/migrations/storage/next/postgres.sql` | Yes |
| SQLite | `gateway/gateway-controller/pkg/storage/gateway-controller-db.sql`; step `gateway/migrations/storage/next/sqlite.sql`; automatic upgrade in `migrateSchemaV6ToV7` (`pkg/storage/sqlite.go`) | Yes |
| MySQL | Not a gateway controller dialect | N/A |
| MSSQL | `gateway/gateway-controller/pkg/storage/gateway-controller-db.sqlserver.sql`; step `gateway/migrations/storage/next/sqlserver.sql` | Yes |

Every statement is guarded (`CREATE TABLE IF NOT EXISTS`; on SQL Server `IF OBJECT_ID(N'dbo.backends', N'U') IS NULL`), so running a step twice is a no-op. The DDL is identical in the schema files and the steps for each dialect.

# 4. Data Model Notes

* **Org scoping**: The gateway controller has no organization. Rows are scoped by `gateway_id`, the controller's own ID from configuration, which leads both the primary key and the unique constraint. Every query filters on it with a bound parameter.
* **Cardinality / growth**: One row per Backend per gateway. The Backends of one gateway are bounded by size, not by number: their published records stay under 8 MiB together, and a write over that is refused. Scale within that bound has not been measured yet (the performance plan covers 1, 1,000 and 10,000 Backends).
* **Retention / cleanup**: `DELETE /backends/{id}` removes the `backends` row and the `artifacts` row of kind `Backend` in one transaction. The foreign key's `ON DELETE CASCADE` also removes the `backends` row if the `artifacts` row goes first. A delete is refused while a deployed API names the Backend as a fixed target.
* **Derived values**: The revision is the first 12 hex characters of `SHA-256(uuid || 0x00 || JSON(name, endpoints, weights, basePath, timeout, tls))`, computed on read. Storing it would let it drift from the configuration. The Envoy cluster name `backend_{name}_{revision}` is derived from it.
* **Sensitive columns**: None. `configuration` holds URLs (user info is refused), certificate names (not key material), labels and descriptions. No encryption at rest is applied beyond the database's own.
* **Rule notes** (`.agents/skills/designing-db-schemas/references/api-platform-db-schema-rules.md`): like the gateway's per-kind API tables (`rest_apis`, `mcp_proxies` and others), the table has no `data_version` column; the matching `artifacts` row carries one (`budgets`, whose column types this table follows, does have its own). It has no `created_by`/`updated_by` (the actor is recorded in the audit log when audit is enabled) and no `organization_uuid`, because the gateway has no organization. These choices against R2-ORG-FK, R5-AUDIT-SET and R5-DATA-VERSION are raised for the DB schema approver as an open question in the Specification document, §7.

# 5. Upgrade and Migration Impact

* **Fresh install**: Covered by the guarded `CREATE TABLE` in each schema file.
* **Existing deployment**:
  * SQLite: automatic. The controller's 6-to-7 upgrade step creates `backends` together with the other tables of that step. This assumes no release ships schema version 7 without `backends`; if one does, the table must move to a 7-to-8 step.
  * PostgreSQL and SQL Server: the controller never runs DDL against an external database. Apply `gateway/migrations/storage/next/postgres.sql` or `sqlserver.sql` before the new controller starts. Without the table the controller refuses to start. On PostgreSQL, if a DBA role applies the step, grant the table to the controller's database user.
* **Rollback**: The previous release does not read `backends`, so the table can stay. Before rolling back, change every API whose upstream reference names a Backend: an older controller refuses such an API at startup and, with default settings, does not start. Also change or remove every policy `targetUpstream` that names a Backend: the previous dynamic-endpoint (v1.0) ignores the Backend, so on an API with no upstream definitions and no sandbox the requests silently go to the main upstream. Rollback also restores the v1.0 behaviour for a `targetUpstream` that names nothing on an API with no upstream definitions and no sandbox: its requests reach the main upstream again instead of getting 503. Tested on 2026-12-14 on SQLite and PostgreSQL: the previous image on the new schema, with and without Backend references. With a Backend that no API names, the previous controller starts and logs an unknown `BACKEND` event once per Backend change. Not tested: immutable mode and SQL Server.
* **Tested against**: The Backend integration scenarios passed on SQLite, PostgreSQL and SQL Server on 2026-12-14, on images rebased onto the current `main`. The `backends` DDL was checked on PostgreSQL 16 and SQL Server (version not recorded).

# 6. Accepted Legacy Deviations

None recorded. The feature adds a new table and writes rows into the shipped `artifacts` table without changing its schema. The shipped tables' own conformance was not audited as part of this feature.
