# Gateway upgrade path

What an operator has to do, or has done for them, to move a gateway from one
release to the next. Two registries, both keyed by `migration.yaml` beside them:

| | Holds | Who applies it |
|---|---|---|
| `storage/` | per-dialect DDL steps | applied to their database |
| `config/` | the config changelog | the operator, to their own `config.toml` |
| `scripts/` | the checks and promotions for both | CI, and anyone running them locally |

`scripts/` lives here rather than in `gateway/scripts/` because nothing in the
gateway's own build or dev setup calls it. It is the tooling for these two
directories, invoked by the migration jobs of the **Platform Tests** workflow and
by **Gateway Migrations Promote** - so it belongs with what
it operates on. (`gateway/scripts/` keeps `setup.sh`/`setup.ps1`, which are
developer setup and unrelated.)

| Script | Does |
|---|---|
| `check-migration-steps.sh` | PR: a schema change ships a step; a released step is not edited |
| `check-config-changelog.sh` | PR: a moved config key is declared; a released changelog is not edited |
| `promote-migrations.sh` | release: `storage/next/` into a release directory |
| `promote-config-changelog.sh` | release: `config/next.yaml` into a release file |
| `verify-migrations.sh` | builds a 1.0.0 database, applies the whole chain, diffs against a fresh install |
| `sync-migrations-upstream.sh` | opens the matching PR on every target repo |
| `place-release-in-chain.sh` | works out where a release belongs in the upstream chain |

Each is runnable by hand and anchored to its own location, so it does not care
what directory you call it from.

They are separate because the two things are owned by different people. A
schema step is something the gateway can be given; a config change is in a file
only the operator can edit, so all we can do is tell them precisely what it is.

## Schema migrations (`storage/`)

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

The order lives in `migration.yaml`, one entry per release under `release_order`, oldest
first. The file order is the chain: steps are applied top to bottom, and that is
the only place the order is recorded.

It is maintained by hand because the tags cannot be sorted - `1.2.0` against
`1.10.0` needs semver, and a date tag does not order against semver at all.
`config/` here is keyed by the same list, and a test fails the build if either
drifts from it. Every release in `migration.yaml` has an entry in both: a release
that changed no schema still gets a `storage/` directory of header-only files,
and one that changed no config still gets a `config/` file of `changes: {}`.

## Adding a change

Two edits, same PR:

1. **Schema file** - the full current definition a fresh install gets. `CREATE`
   only; a test fails the build on an `ALTER` there.
2. **`storage/next/`** - the step that brings an existing database to the same
   shape.

Never touch a release directory under `storage/`, never create one, and never
edit `migration.yaml` by hand. All three happen in the **Gateway Migrations Promote** workflow,
which **Gateway Release** calls as its last job when `promote_migrations` is ticked (it is by
default). Untick it to cut a release without promoting, and dispatch **Gateway Migrations
Promote** by hand later - the same workflow, the same job, naming the release to promote into.

It stays its own workflow rather than steps inside the release: the promotion runs only after
the release has shipped, so a failed promotion leaves the tags and images standing and is
rerun on its own.

### The promotion reaches every repo that carries the chain

A release is cut from one repo, but the registries have to reach the others or
their chain has a gap: an operator upgrading past the release finds no steps to
apply and no record of what changed in their config. So the promotion opens a
PR on each repo named in `sync_upstream`, which defaults to
`wso2/api-platform` alone - the public repo, where these scripts live.

The private repo is deliberately not in that list. A run in the public repo
cannot reach it, and a run in the private repo skips itself, so naming it could
only ever fail. One default therefore works in both: a release cut privately
syncs out to the public chain, and a release cut publicly syncs nowhere,
because there is nowhere it has to reach.

Every PR carries four things: the release directory under `storage/`, its
`config/<release>.yaml`, the `migration.yaml` entry placed in chain order, and
**the reset `next/` slots**. The last one is not housekeeping. Without it the
target keeps the statements that were just promoted into `<release>/` and
promotes them a second time under the next release name.

Replacing a target's `next/` is only safe when it holds nothing the release did
not promote, so the sync checks before it writes: already reset, or byte-identical
to what went into `<release>/`, and it proceeds; anything else is work that repo
has seen and this one has not, and it stops for a human rather than dropping it.

One target failing does not stop the others. The run names what is left at the
end and exits non-zero; a rerun no-ops on whatever already synced.

**If you fix a schema bug on a release branch, forward-port the step into
`next/` on the main line too.** Otherwise the chain forks and someone upgrading
from a later release never gets your fix. The guards make a forward-ported step a
no-op if it has already been applied, so it costs nothing.

```
storage/next/{sqlite,postgres,sqlserver}.sql
```

The three files always exist, each with a header comment. Append your statements
below it. Several changes in one release share the file, in the order they must
run, each with a one-line comment of its own.

A release whose `storage/next/` files still hold only their headers is promoted
anyway, into a directory carrying those headers and nothing else. That is how
"this release changed no schema" is stated.

Stated, rather than left to an absent directory, for two reasons. An operator
reading the chain cannot tell a release that changed nothing from one whose
promotion someone forgot. And a missing directory leaves the promote script
without a marker: it once re-promoted `next/` into an already-released version
because the directory it checks for was never created.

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

`gateway/migrations/scripts/verify-migrations.sh` builds a 1.0.0 database, applies every
released step plus `next/`, and compares the columns against a fresh install of
the current schema file. It runs on PostgreSQL 16 in CI.

SQL Server is untested - the image is amd64 only and needs a CI runner.

## The config changelog (`config/`)

`config/` is the other half of the same promise, for the other thing an
operator owns: their `config.toml`. A schema step brings their database
forward; a config entry tells them what they have to change themselves, because
nothing can reach into their helm values and do it for them.

Same shape as `storage/` - `config/next.yaml` accumulates, and a promotion
names it for the release - and the same freeze: a released file is never
edited. `config/README.md` has the schema.

Both promote unconditionally. A release that changed no schema gets a
`storage/` directory of header-only files; one that changed no config gets a
`config/` file of `changes: {}`. "Nothing changed" is a fact an operator wants
stated, and a missing entry cannot be told apart from one nobody wrote.
