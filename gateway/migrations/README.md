# Schema migrations

So a gateway can be upgraded from one release to another without losing its
database.

Postgres and SQL Server are operator-provisioned: the controller never applies
DDL to them, so the schema file reaches a fresh provisioning only. Nothing in it
reaches a database that already exists - not a column, not a table, not an index.
Each release that changes the schema therefore ships the DDL that brings an older
database forward.

SQLite is local and demo. The binary migrates it on start, so it is not part of
this plan; its step files exist for parity and for the equivalence check.

## Chain

| release | adds |
|---|---|
| `1.0.0` | baseline, oldest supported source |
| `1.1.0` | `artifacts` cp_sync columns + index, `subscriptions` billing columns |
| `1.2.0` | `artifacts.data_version`. SQL Server support introduced |
| `2026.10.0` | `agents`, `graphql_apis`, `certificates` mutual TLS columns |

Start at any release, apply every later one in order, and you end up with what
the current schema file declares. That is the whole contract.

The order lives in `../RELEASES`, beside `VERSION`, one release per line, oldest
first. The file order is the chain: steps are applied top to bottom, and that is
the only place the order is recorded.

It is maintained by hand because the tags cannot be sorted - `1.2.0` against
`1.10.0` needs semver, and a date tag does not order against semver at all.
`pkg/config/compat/changelog/` is keyed by the same list, and a test fails the
build if either drifts from it.

## Adding a change

Two edits, same PR:

1. **Schema file** - the full current definition a fresh install gets. `CREATE`
   only; a test fails the build on an `ALTER` there.
2. **`next/`** - the step that brings an existing database to the same shape.

Never touch a release directory, never create one, and never edit `../RELEASES`
by hand. All three happen in the **Gateway Migrations Promote** workflow, run
after a release has been cut.

That is a separate workflow from the release on purpose: a release does not
always change the schema, the promotion should be reviewable on its own, and a
failed promotion must not fail a release that already shipped.

**If you fix a schema bug on a release branch, forward-port the step into
`next/` on the main line too.** Otherwise the chain forks and someone upgrading
from a later release never gets your fix. The guards make a forward-ported step a
no-op if it has already been applied, so it costs nothing.

```
next/{sqlite,postgres,sqlserver}.sql
```

The three files always exist, each with a header comment. Append your statements
below it. Several changes in one release share the file, in the order they must
run, each with a one-line comment of its own.

A release whose `next/` files still hold only their headers creates no
directory - that is how "this release changed no schema" is expressed.

| Change | Step carries |
|---|---|
| New column | per-dialect `ALTER TABLE ... ADD COLUMN`, nullable or defaulted |
| New table | its own `CREATE TABLE`, not a re-run of the schema file |
| New index | its own guarded `CREATE INDEX` |

Guard every statement (`ADD COLUMN IF NOT EXISTS`, `COL_LENGTH`). A step is
several statements: unguarded, a failure partway leaves the first few applied
and the retry dies on statement one, stranding the database half-migrated.

Keep comments short - only what the SQL does not say.

## Applying them today

There is no runner yet. An operator applies the files by hand, in release order,
for their dialect. Every source release in the chain works on Postgres and SQL
Server.

Do not hand-apply the SQLite steps. `initSchema` migrates a SQLite database
itself and the steps do not set `PRAGMA user_version`, so applying them makes
`initSchema` run its own migration again and the gateway fails to start.

On Postgres, a table or index belongs to the role that created it. If a DBA
applies the migration rather than the controller's own database user, grant the
new objects to that user afterwards or the gateway cannot read them.

For Postgres and SQL Server this replaces something: the certificate `ALTER`s
used to sit at the bottom of their schema files and ran on every re-apply. They
are now in `2026.10.0/postgres.sql` and `2026.10.0/sqlserver.sql`. A fresh
install is unaffected - those columns are in the `CREATE TABLE` body.

## Two differences that are expected

A database that started at `1.0.0` keeps `websub_apis`; a fresh install never
creates it. The table moved to `event-gateway/gateway-controller/pkg/dbschema`.
Never "fix" that by dropping it.

Column order differs on `artifacts`, `certificates` and `subscriptions`.
`ADD COLUMN` appends, a `CREATE TABLE` body does not, and no engine can insert a
column in the middle. Nothing reads columns by position, so it is harmless - but
compare column **sets**, not ordered lists, or a correct chain looks broken.

## Verified

`gateway/scripts/verify-migrations.sh` builds a 1.0.0 database, applies every
released step plus `next/`, and compares the columns against a fresh install of
the current schema file. It runs on PostgreSQL 16 in CI.

SQL Server is untested - the image is amd64 only and needs a CI runner.
