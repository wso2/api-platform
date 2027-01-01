#!/usr/bin/env bash
#
# Promote gateway-controller migration steps from next/ into a release
# directory, and record the release in migrations/migration.yaml.
#
#   promote-migrations.sh 1.2.0
#
# Accepts "1.2.0", "v1.2.0" or "gateway/v1.2.0" and always creates "1.2.0".
# Every release gets a directory, even one that changed no schema - it then
# holds the three header-only files. See the block around "already_promoted".
set -euo pipefail

MIGRATIONS_DIR="${MIGRATIONS_DIR:-migrations/storage}"
MANIFEST="${MANIFEST:-migrations/migration.yaml}"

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


raw="${1:-}"
if [ -z "$raw" ]; then
  echo "usage: $(basename "$0") <version>" >&2
  exit 2
fi

release="${raw#gateway/}"; release="${release#ai-gateway/}"; release="${release#stsrelease-}"; release="${release#v}"
case "$release" in
  ""|*/*|*" "*) echo "error: bad release name '$raw' -> '$release'" >&2; exit 1 ;;
esac

cd "$(dirname "$0")/../.."
if [ ! -d "$MIGRATIONS_DIR/next" ]; then
  echo "error: $MIGRATIONS_DIR/next does not exist" >&2
  exit 1
fi

# next/ always holds the three dialect files, so their existence says nothing.
# A file with only comments and blank space has no steps in it.
# One process, no pipe. A sed|grep pipeline fails here: grep stops reading once
# it has its answer, sed takes SIGPIPE, and pipefail turns that into a non-zero
# status - so a file full of statements reads as empty and the release is
# promoted as "no schema change", losing the steps. Redirecting grep to
# /dev/null does not help; BSD grep still short-circuits.
has_sql() {
  awk '{ sub(/--.*/, ""); if ($0 ~ /[^[:space:]]/) { found = 1 } }
       END { exit !found }' "$1"
}

steps=$(find "$MIGRATIONS_DIR/next" -maxdepth 1 -name '*.sql' | sort)
written=false
for f in $steps; do
  if has_sql "$f"; then written=true; fi
done
target="$MIGRATIONS_DIR/$release"

# Two independent markers that this release has already been promoted: its step
# directory, and its line in the manifest. Both are checked because neither is
# complete on its own - a release promoted before directories were created
# unconditionally has a manifest line and no directory.
already_promoted=false
if [ -e "$target" ]; then already_promoted=true; fi
if chain_entries "$MANIFEST" 2>/dev/null | grep -qxF "$release"; then already_promoted=true; fi

if $already_promoted; then
  # A rerun is a normal thing to want: the commit can land while the upstream
  # sync fails, and rerunning the workflow is the only way to retry it. With
  # next/ back at its headers there is nothing to redo, so let the rest of the
  # run proceed.
  if [ "$written" = false ]; then
    echo "$release was already promoted and next/ is empty - nothing to do"
    exit 0
  fi
  # Statements in next/ after the release shipped belong to a LATER release.
  # Promoting them here would fold them into a released directory and reset
  # next/, losing their home.
  echo "error: $release was already promoted, and next/ holds new statements." >&2
  echo "       Those belong to a later release; promote them under its own name." >&2
  exit 1
fi

# A release that changed no schema still gets a directory, holding the three
# header-only files. Stating "no change" beats inferring it from an absence:
# an absent directory reads as a promotion someone forgot, and it leaves the
# markers above incomplete. The config changelog promotes unconditionally for
# the same reason.
if [ "$written" = false ]; then
  echo "next/ holds no statements - $release introduces no schema change"
fi

in_git=false
git rev-parse --git-dir >/dev/null 2>&1 && in_git=true

mkdir -p "$target"
echo "promoting $(echo "$steps" | wc -l | tr -d ' ') step file(s) to $release:"
# Copy rather than move: next/ keeps its three files, reset to their headers.
while IFS= read -r f; do
  echo "  $(basename "$f")"
  cp "$f" "$target/"
done <<< "$steps"

# Record the order. The chain is a declared list, not something derivable from
# directory names or dates, so appending here is part of the promotion.
if chain_entries "$MANIFEST" 2>/dev/null | grep -qxF "$release"; then
  echo "warning: $release already listed in $MANIFEST" >&2
else
  printf '  - %s\n' "$release" >> "$MANIFEST"
  echo "appended $release to $MANIFEST"
fi

# Reset next/ to its header comments, ready for the following cycle.
for f in $steps; do
  awk '/^--/ { print; next } { exit }' "$f" > "$f.reset" && mv "$f.reset" "$f"
done
if $in_git; then
  git add -A "$MIGRATIONS_DIR" "$MANIFEST" || true
fi

echo "done - next/ reset to its headers"
