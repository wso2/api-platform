# **Proposed DB Schema**

# 1. Summary of Changes

| Component | Object | Change | Shipped table? | Upgrade path |
| :---- | :---- | :---- | :---- | :---- |
| API Portal | `portal_access_key_groups` | New table, one index | No | Guarded CREATE |
| API Portal | `portal_access_keys` | New table, two indexes | No | Guarded CREATE |

No shipped table changes.

# 2. API Portal

`portal_access_key_groups` holds the named Portal Access Keys of an organization. `portal_access_keys` holds their keys. Only the first table names the organization, so the two cannot disagree.

**New tables** (PostgreSQL)

```sql
CREATE TABLE IF NOT EXISTS portal_access_key_groups (
    uuid VARCHAR(40) NOT NULL,
    org_uuid VARCHAR(40) NOT NULL,
    portal_id VARCHAR(255) NOT NULL DEFAULT 'portal_id',
    display_name VARCHAR(255) NOT NULL,
    created_by VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (portal_id, uuid),
    FOREIGN KEY (portal_id, org_uuid) REFERENCES organizations(portal_id, uuid) ON DELETE NO ACTION
);
CREATE TABLE IF NOT EXISTS portal_access_keys (
    uuid VARCHAR(40) NOT NULL,
    group_uuid VARCHAR(40) NOT NULL,
    portal_id VARCHAR(255) NOT NULL DEFAULT 'portal_id',
    key_hash VARCHAR(64) NOT NULL,
    key_hint VARCHAR(8) NOT NULL,
    last_used_at TIMESTAMPTZ,
    created_by VARCHAR(255) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (portal_id, uuid),
    FOREIGN KEY (portal_id, group_uuid) REFERENCES portal_access_key_groups(portal_id, uuid) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_portal_access_key_group_org ON portal_access_key_groups(portal_id, org_uuid);
CREATE UNIQUE INDEX IF NOT EXISTS uq_portal_access_key_hash ON portal_access_keys(portal_id, key_hash);
CREATE INDEX IF NOT EXISTS idx_portal_access_key_group ON portal_access_keys(portal_id, group_uuid);
```

**What each index serves**

| Index | Query |
| :---- | :---- |
| `idx_portal_access_key_group_org` | List and count an organization's Portal Access Keys |
| `uq_portal_access_key_hash` | Find the key of an incoming call; also makes hashes unique |
| `idx_portal_access_key_group` | Read or count the keys of a Portal Access Key |

# 3. Dialect Coverage

| Dialect | Schema file | Updated |
| :---- | :---- | :---- |
| PostgreSQL | `portals/api-portal/database/schema.postgres.sql` | Yes |
| SQLite | `portals/api-portal/database/schema.sqlite.sql` | Yes |
| MSSQL | `portals/api-portal/database/schema.sqlserver.sql` | Yes |

The portal does not support MySQL. The dialects differ only in their types (`DATETIME` in SQLite; `DATETIME2(7)`, and `NVARCHAR` for the name, in SQL Server) and in how the CREATE is guarded.

# 4. Data Model Notes

* **Org scoping**: every row carries `portal_id`, and every query of a Portal Access Key filters by `portal_id` and `org_uuid`.
* **Cardinality / growth**: at most 10 Portal Access Keys in an organization, with three keys each by default. The tables do not grow with traffic.
* **Retention / cleanup**: an administrator deletes rows. Deleting an organization deletes its rows in the same transaction; its foreign key is `NO ACTION`, so the portal deletes them itself.
* **Derived values**: a Portal Access Key's last use is the latest of its keys'.
* **Sensitive columns**: `key_hash` is the SHA3-256 of the key. `key_hint` is its last four characters. The raw key is not stored.

# 5. Upgrade and Migration Impact

* **Fresh install**: covered by the guarded CREATE statements.
* **Existing deployment**: a SQLite portal creates the tables at startup. On PostgreSQL and SQL Server the operator runs the schema file again, which adds only what is missing, before starting the upgraded portal. Without the tables the instance key works, and calls that need Portal Access Keys fail.
* **Migration steps**: not included. `.claude/rules/db-schema-changes.md` asks for a step per dialect in `migrations/storage/next/`, and the portal has no such folder. This is an open question in the Specification document, §7.
* **Rollback**: the previous release does not read the new tables and runs against the new schema.
* **Tested against**: PostgreSQL and SQL Server with the API tests, and SQLite with the portal's own tests.
