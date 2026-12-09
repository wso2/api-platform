#!/usr/bin/env bash
#
# Fail a change that edits the gateway-controller schema without shipping a
# migration step, or that edits a step already released.
#
#   check-migration-steps.sh <base-ref>
#
# Two rules, both from R11:
#
#   1. A schema file change needs a step for that same dialect under
#      migrations/storage/next/. Without one the change reaches fresh installs only,
#      and a step written for another engine does not help.
#   2. A file inside a release directory is frozen once that directory exists
#      on the base. Fix a shipped step with a new one, never an edit.
#
# Adding a *new* release directory is allowed: that is what a promotion does.
set -uo pipefail

base="${1:-origin/main}"
MIGRATIONS="gateway/migrations/storage"
SCHEMA_PREFIXES=(
  "gateway/gateway-controller/pkg/storage/gateway-controller-db"
  "gateway/gateway-controller/resources/gateway-controller-db"
)

if ! changed=$(git diff --name-status "$base"...HEAD 2>&1); then
  echo "FAIL  cannot diff against '$base': $changed" >&2
  exit 2
fi
if [ -z "$changed" ]; then
  echo "no changes"
  exit 0
fi

fail=0

# --- rule 2: no edits to an already-released step ----------------------------
while IFS=$'\t' read -r status path _; do
  [ -z "${path:-}" ] && continue
  case "$path" in
    "$MIGRATIONS"/next/*) continue ;;
    "$MIGRATIONS"/*/*)
      dir=$(dirname "$path")
      # A directory absent from the base is a new release: that is a promotion.
      if git cat-file -e "$base:$dir" 2>/dev/null; then
        echo "FAIL  $path changed ($status), but $dir is already released."
        echo "      A released step is frozen. Ship the fix as a new migration."
        fail=1
      fi
      ;;
  esac
done <<< "$changed"

# --- rule 1: a schema change needs a step ------------------------------------
# Compare statements, not bytes, so a comment-only edit needs no migration.
#
# "--" starts a comment and runs to end of line. That is the whole rule, which
# means a "--" inside a string literal would truncate the line. Schema and step
# files must not contain one (R11-SQL-STYLE); nothing in the tree does, and the
# alternative is a SQL tokeniser in awk for a case that has never occurred.
normalize() {
  awk '{ sub(/--.*/, ""); printf "%s ", $0 } END { print "" }' | tr -s " "
}

statements() {
  git show "$1" 2>/dev/null | normalize
}

# Which dialect a file speaks for. Schema files are named
# gateway-controller-db.<dialect>.sql with the bare form meaning SQLite; step
# files are just <dialect>.sql. Both spellings have to resolve.
dialect_of() {
  case "$(basename "$1")" in
    postgres.sql|*.postgres.sql)   echo postgres ;;
    sqlserver.sql|*.sqlserver.sql) echo sqlserver ;;
    *.sql)                         echo sqlite ;;
  esac
}

contains() { case " $1 " in *" $2 "*) return 0 ;; *) return 1 ;; esac; }

# Dialects whose schema statements changed.
changed_dialects=""
while IFS=$'\t' read -r status path _; do
  [ -z "${path:-}" ] && continue
  case "$path" in *.sql) ;; *) continue ;; esac
  for p in "${SCHEMA_PREFIXES[@]}"; do
    case "$path" in
      "$p"*)
        if [ "$(statements "$base:$path")" != "$(statements "HEAD:$path")" ]; then
          d=$(dialect_of "$path")
          echo "note  $path changed statements ($d)"
          contains "$changed_dialects" "$d" || changed_dialects="$changed_dialects $d"
        fi
        ;;
    esac
  done
done <<< "$changed"

# Dialects that got a step. A statement added to next/, or a file in a *new*
# release directory - that is what a promotion, or the change that first sets
# the mechanism up, looks like. Rule 2 already blocks edits to a directory that
# exists on the base.
step_dialects=""
while IFS=$'\t' read -r status path _; do
  case "${path:-}" in
    "$MIGRATIONS"/next/*.sql)
      if [ "$(statements "$base:$path")" != "$(statements "HEAD:$path")" ]; then
        step_dialects="$step_dialects $(dialect_of "$path")"
      fi
      ;;
    "$MIGRATIONS"/*/*.sql)
      dir=$(dirname "$path")
      if ! git cat-file -e "$base:$dir" 2>/dev/null; then
        step_dialects="$step_dialects $(dialect_of "$path")"
      fi
      ;;
  esac
done <<< "$changed"

# Each dialect whose schema changed needs its own step: a step written for one
# engine does nothing for a database running another.
for d in $changed_dialects; do
  if contains "$step_dialects" "$d"; then
    echo "ok    $d schema change has a $d step"
  else
    echo "FAIL  the $d schema changed but $MIGRATIONS/next/$d.sql has no new statement."
    echo "      The schema file reaches a fresh provisioning only, so without a"
    echo "      step the change never reaches an existing $d database."
    fail=1
  fi
done

if [ "$fail" = 0 ]; then
  echo "migration checks passed"
fi
exit "$fail"
