#!/usr/bin/env bash
#
# Prove the migration chain works end to end on PostgreSQL.
#
#   PGHOST=... PGUSER=... PGPASSWORD=... verify-migrations.sh
#
# Build a database from the 1.0.0 schema, apply every released step in chain
# order plus whatever is pending in migrations/storage/next/, and compare the tables and
# columns against a fresh install of the current schema file. A column the chain
# never adds is the bug this catches.
#
# Postgres only. SQLite is migrated by the binary itself, so its steps are never
# applied by hand; SQL Server has no runner here yet (the image is amd64 only).
set -uo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
migrations="$root/migrations/storage"
source_schema="$root/gateway-controller/pkg/storage/testdata/schemas/1.0.0/postgres.sql"
current="$root/gateway-controller/pkg/storage/gateway-controller-db.postgres.sql"

# Tables that left this schema for another component. A 1.0.0 database keeps
# them; a fresh install never creates them. Not a difference to "fix".
MOVED_OUT="websub_apis webbroker_apis webhook_secrets"

# migrations/migration.yaml holds the chain, oldest first. Its entry order is
# the order steps are applied in - nothing here sorts or reorders it.
SOURCE_RELEASE="1.0.0"
# The release chain, oldest first. One entry per line under release_order:.
# Read with awk rather than a YAML parser: the file is a flat list of strings,
# and a dependency on yq would have to hold for every runner this script runs on.
chain_entries() {
  awk '''
    function trim(s) { gsub(/^[ \t]+|[ \t]+$/, "", s); return s }
    /^[[:space:]]*-[[:space:]]/ {
      line = trim($0)
      sub(/^-[[:space:]]*/, "", line)
      if (line != "") { print line }
    }
  ''' "$1"
}
chain=$(chain_entries "$migrations/../migration.yaml")
if ! printf '%s\n' "$chain" | grep -qx "$SOURCE_RELEASE"; then
  echo "FAIL  $SOURCE_RELEASE is not in migrations/migration.yaml" >&2
  exit 2
fi

# NOTICE chatter ("already exists, skipping") is what a guarded statement sounds
# like when it works. Silence it so a real error stands out.
pg() { PGPASSWORD="${PGPASSWORD:-}" psql -h "${PGHOST:-localhost}" -p "${PGPORT:-5432}" \
         -U "${PGUSER:-postgres}" -v ON_ERROR_STOP=1 -tAq \
         -c "SET client_min_messages TO WARNING" -d "$1" "${@:2}"; }

db_reset() { pg postgres -c "DROP DATABASE IF EXISTS \"mig_$1\"" >/dev/null
             pg postgres -c "CREATE DATABASE \"mig_$1\"" >/dev/null; }
db_apply() { pg "mig_$1" -f "$2" >/dev/null; }

# One line per column and per index, each prefixed with its table. Types and
# lengths are included, so a step that adds a column at the wrong width is a
# failure, not a pass; indexes are included because a forgotten CREATE INDEX is
# exactly the kind of gap this exists to catch.
#
# Sorted, so column order is ignored - ADD COLUMN appends while a CREATE TABLE
# body does not, and that difference is expected. The table prefix on index
# lines is what lets the MOVED_OUT rule below cover an index as well as a column.
db_shape() { pg "mig_$1" -c "
    SELECT table_name || '.' || column_name || ' ' || data_type ||
           coalesce('(' || character_maximum_length || ')', '')
    FROM information_schema.columns WHERE table_schema='public'
    UNION ALL
    SELECT tablename || '.index ' || indexname
    FROM pg_indexes WHERE schemaname='public';"; }

# Read a database's shape into a file. psql failing here would otherwise leave an
# empty file, and two empty files compare equal - a silent PASS on a database
# that was never inspected.
capture_shape() {
  if ! db_shape "$1" | sort > "$2"; then
    echo "FAIL  could not read the schema of mig_$1" >&2
    exit 2
  fi
  if [ ! -s "$2" ]; then
    echo "FAIL  mig_$1 reported an empty schema" >&2
    exit 2
  fi
}

# --- the target: a fresh install of the current schema -----------------------
db_reset target || { echo "cannot reach the postgres server" >&2; exit 2; }
if ! db_apply target "$current"; then
  echo "FAIL  fresh install of $(basename "$current") failed" >&2
  exit 1
fi
capture_shape target /tmp/mig-target.txt

# --- the migrated database ---------------------------------------------------
db_reset chain
if ! db_apply chain "$source_schema"; then
  echo "FAIL  could not build the $SOURCE_RELEASE source database" >&2
  exit 1
fi
echo "built  $SOURCE_RELEASE"

# Walk the chain in release_order order, applying the steps for every release after
# the source. Releases at or before it are already in the source schema; the
# past=0 gate says so explicitly rather than relying on those directories
# happening not to exist.
past=0
for rel in $chain; do
  if [ "$past" = 0 ]; then
    [ "$rel" = "$SOURCE_RELEASE" ] && past=1
    continue
  fi
  step="$migrations/$rel/postgres.sql"
  if [ ! -f "$step" ]; then
    echo "skip   $rel - no postgres step"
    continue
  fi
  if ! db_apply chain "$step"; then
    echo "FAIL  step $rel failed" >&2
    exit 1
  fi
  echo "applied $rel"
done

# Whatever is pending for the next release has to work too.
nextstep="$migrations/next/postgres.sql"
if [ -f "$nextstep" ]; then
  if ! db_apply chain "$nextstep"; then
    echo "FAIL  step next failed" >&2
    exit 1
  fi
  echo "applied next"
fi

capture_shape chain /tmp/mig-got.txt

# Everything the fresh install has, the migrated database must have too.
if ! missing=$(comm -23 /tmp/mig-target.txt /tmp/mig-got.txt); then
  echo "FAIL  could not compare the two schemas" >&2
  exit 2
fi
# Extras are only allowed for tables that moved to another component.
extra=$(comm -13 /tmp/mig-target.txt /tmp/mig-got.txt)
for t in $MOVED_OUT; do extra=$(echo "$extra" | grep -v "^$t\." || true); done
extra=$(echo "$extra" | sed '/^$/d')

if [ -n "$missing" ] || [ -n "$extra" ]; then
  echo "FAIL  1.0.0 migrated does not match a fresh install"
  [ -n "$missing" ] && echo "$missing" | sed 's/^/        missing: /'
  [ -n "$extra" ]   && echo "$extra"   | sed 's/^/        extra:   /'
  exit 1
fi

echo "PASS  1.0.0 reaches the current schema"
