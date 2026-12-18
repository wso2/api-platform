---
paths:
  - "**/*.sql"
  - "**/migrations/**"
  - "**/database/**"
  - "**/repository/**/*.go"
  - "**/model/**/*.go"
  - "**/models/**/*.go"
  - "**/storage/**/*.go"
  - "portals/api-portal/src/dao/**"
---

# Rule: Database Schema Changes

Adding or altering a table, column, index or constraint in any `*.sql` schema file, and the model, repository or DAO code that reads or writes those columns. **The rules are R0–R11 in `.agents/skills/designing-db-schemas/references/api-platform-db-schema-rules.md`** (types, widths, keys, org-scoping, audit columns, indexing, multi-engine alignment, idempotent DDL, naming, migration steps). Invoke the `designing-db-schemas` skill to apply them. This file states what decides whether a change is allowed at all, and holds the deviations register.

1. **Shipped tables are frozen (R0-FROZEN).** Gateway Controller, Event Gateway Controller, Platform API, API Portal and AI Workspace (which packages Platform API's schemas) are GA. On a shipped table the only permitted changes are a new nullable or defaulted column, a new index, a new table, and widening a column. Never narrow, retype, rename, add or drop a primary key, change a foreign key's target or `ON DELETE`, add `NOT NULL` to a nullable column, or add `UNIQUE`. Each one rewrites customer data or breaks the previous release, which must keep working against the migrated DB. Column removal is a two-release sequence. Anything blocked here needs an approved migration plan.
2. **Shipped violations of R1–R11 are accepted legacy (R0-LEGACY-ACCEPTED).** Record them in Appendix A at severity `LEGACY-ACCEPTED` and move on. No remediation DDL, no unplanned migration work.
3. **Every change ships its upgrade path (R0-UPGRADE-PATH, R11).** Components never run DDL against an existing external DB at startup, so the schema file reaches fresh installs only. The schema file holds `CREATE` only (R11-NO-ALTER). For every change, add a per-dialect step in `<component>/migrations/storage/next/`: `ALTER TABLE ... ADD COLUMN` (nullable or defaulted, because the previous release is still running) for a column, and its own guarded `CREATE` for a table or index. A migrated DB must end up identical to a fresh install.

---

## Appendix A — Accepted legacy deviations

Shipped tables that don't conform to R1–R11, frozen under Directive 1. **Do not "fix" these.** Reviews add a row rather than re-reporting; the `designing-db-schemas` Workflow B writes findings here at severity `LEGACY-ACCEPTED`.

| Product | Table | Rule | Deviation | Recorded |
|---|---|---|---|---|
| _(populate from the first full audit)_ | | | | |
