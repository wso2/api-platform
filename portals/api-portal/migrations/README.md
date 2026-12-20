# API Portal database upgrades

`database/schema.*.sql` describes a fresh install. `CREATE TABLE IF NOT EXISTS` leaves an existing
table unchanged, so a column, table or index added since a release reaches an existing database
only through a step here.

```
migrations/
  storage/
    next/          changes not yet released
      sqlite.sql
      postgres.sql
      sqlserver.sql
```

- **PostgreSQL and SQL Server** are provisioned by the operator. Before starting a new release on an
  existing database, apply that release's `postgres.sql` or `sqlserver.sql`. Every statement is
  guarded, so applying a step twice changes nothing.
- **SQLite** needs no action: the API Portal adds the columns a SQLite database lacks when it
  starts (`src/db/sqliteColumns.js`). `sqlite.sql` is the same change, for reference.

A new schema change goes in `storage/next/`, one file per dialect. At release time `next/` becomes
a directory named for the release; a released step is never edited.
