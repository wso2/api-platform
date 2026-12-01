#!/usr/bin/env bash
#
# Promote gateway-controller migration steps from next/ into a release
# directory, and record the release in gateway/RELEASES.
#
#   promote-migrations.sh 1.2.0
#
# Accepts "1.2.0", "v1.2.0" or "gateway/v1.2.0" and always creates "1.2.0".
# A release that changed no schema leaves next/ empty and creates nothing.
set -euo pipefail

MIGRATIONS_DIR="${MIGRATIONS_DIR:-migrations/storage}"
MANIFEST="${MANIFEST:-RELEASES}"

raw="${1:-}"
if [ -z "$raw" ]; then
  echo "usage: $(basename "$0") <version>" >&2
  exit 2
fi

release="${raw#gateway/}"; release="${release#ai-gateway/}"; release="${release#v}"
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
if [ "$written" = false ]; then
  echo "next/ holds no statements - $release introduces no schema change"
  exit 0
fi

# A release listed in the manifest has already been promoted. Its step
# directory is NOT a reliable marker of that: a release that changed no schema
# creates none, so the target check below cannot see it. Without this, a rerun
# after such a release promotes whatever next/ now holds - work meant for a
# LATER release - into the released one, and resets next/, losing its home.
#
# next/ being empty is handled above and exits 0, so reaching here with the
# release already listed means there is genuinely new work aimed at the wrong
# release.
if grep -qxF "$release" "$MANIFEST" 2>/dev/null; then
  echo "error: $release is already in $MANIFEST - it was already promoted," >&2
  echo "       and next/ holds new statements. Those belong to a later" >&2
  echo "       release; promote them under its own name." >&2
  exit 1
fi

target="$MIGRATIONS_DIR/$release"
if [ -e "$target" ]; then
  echo "error: $target already exists - $release was already promoted" >&2
  exit 1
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
if grep -qxF "$release" "$MANIFEST" 2>/dev/null; then
  echo "warning: $release already listed in $MANIFEST" >&2
else
  printf '%s\n' "$release" >> "$MANIFEST"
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
