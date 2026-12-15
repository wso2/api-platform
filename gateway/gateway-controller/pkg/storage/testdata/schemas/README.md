# Released schema fixtures

`1.0.0/postgres.sql` is the gateway-controller Postgres schema as release 1.0.0
shipped it - the oldest database the migration chain supports.

`gateway/migrations/scripts/verify-migrations.sh` starts from it: apply every released step
plus `next/`, and the result must match a fresh install of the current schema
file.

Postgres only. SQLite is migrated by the binary itself, so its steps are never
applied by hand, and SQL Server has no runner here yet.

Copied verbatim from the release tag. **Frozen** - this is what shipped, so
editing it makes the test assert against something that never existed.
