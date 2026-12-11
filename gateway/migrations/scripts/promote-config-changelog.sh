#!/usr/bin/env bash
# --------------------------------------------------------------------
# Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs LLC. licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License. You may obtain a copy of the
# License at http://www.apache.org/licenses/LICENSE-2.0
# --------------------------------------------------------------------
#
# Promote the accumulated config changelog into a release.
#
#   promote-config-changelog.sh <version>
#
# Moves migrations/config/next.yaml to <release>.yaml, records the
# release in migrations/migration.yaml, and leaves a fresh next.yaml for the following
# cycle.
#
# The counterpart of promote-migrations.sh, and run by the same workflow: both
# registries are keyed by migration.yaml, and a release that appears in one and not
# the other is drift nothing else sees.
#
# A release that changed no config still gets a file, the same way a release
# that changed no schema still gets a directory of header-only steps.
# "Nothing changed" is a fact an operator wants stated; a missing file cannot be
# told apart from one nobody wrote.
set -euo pipefail

CHANGELOG_DIR="${CHANGELOG_DIR:-migrations/config}"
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


# Anchored to gateway/, like promote-migrations.sh, so the paths below hold
# wherever it is invoked from.
cd "$(dirname "$0")/../.."

raw="${1:-}"
if [ -z "$raw" ]; then
  echo "usage: $(basename "$0") <version>" >&2
  exit 1
fi
release="${raw#gateway/}"; release="${release#ai-gateway/}"; release="${release#stsrelease-}"; release="${release#v}"
case "$release" in
  ""|*/*|*" "*) echo "error: bad release name '$raw' -> '$release'" >&2; exit 1 ;;
esac

next="$CHANGELOG_DIR/next.yaml"
target="$CHANGELOG_DIR/$release.yaml"

if [ ! -f "$next" ]; then
  echo "error: $next does not exist" >&2
  exit 1
fi
# Indent-agnostic: the entries sit under spec.changes.<section>, and counting
# them must not break if that envelope gains another level.
# Every entry names at least one key - as key:, or as a from:/to: pair -
# whatever order its other fields are written in. Counting "- keys:" would
# miss the documented retype form, which opens with "- type:", and this count
# decides whether next.yaml is treated as empty.
entries=$(grep -cE '^[[:space:]]*-?[[:space:]]*(key|from):[[:space:]]*[^[:space:]]' "$next" || true)

if [ -e "$target" ]; then
  # Already promoted. A rerun is a normal thing to want: the commit can land
  # while the upstream sync fails, and the only way to retry the sync is to run
  # the workflow again. Treat the finished promotion as done and let the rest of
  # the run proceed, the same way promote-migrations.sh no-ops once next/ has
  # been reset.
  #
  # Only when next.yaml is back in its reset state, though. Entries in it are
  # unreleased work belonging to the NEXT release; folding them into a released
  # file would rewrite a changelog operators may already have acted on.
  if [ "$entries" -eq 0 ]; then
    echo "$release was already promoted and next.yaml is empty - nothing to do"
    exit 0
  fi
  echo "error: $target already exists, and next.yaml holds $entries entry/entries." >&2
  echo "       Those belong to a later release, not this one. A released changelog" >&2
  echo "       is frozen - promote them under their own release name." >&2
  exit 1
fi

echo "promoting $next to $release.yaml ($entries entry/entries)"

# Stamp the release name in and give the file a release header: the promoted
# file is read by an operator upgrading INTO this release, not by a developer
# adding to the one being built.
previous=$(awk '/^[[:space:]]*previous:[[:space:]]/ { print $2; exit }' "$next")
{
  echo "# Config changes an operator upgrading $previous -> $release has to make."
  echo "# Schema: ../README.md. Frozen once released - correct a later release"
  echo "# instead, operators may already have acted on this one."
  sed -e '/^#/d' -e "s/^\([[:space:]]*\)release:[[:space:]].*/\1release: $release/" "$next"
} > "$target"

# The following cycle starts from this release.
cat > "$next" <<EOF
# Config changes for the release being built. Promoted to <release>.yaml when
# that release is cut; see ../README.md for the schema and the skill
# \`changing-gateway-config\` for how to add to it.
#
# A release that changed no config leaves this file holding only its header -
# that is how "nothing to do" is expressed, and it is why the file is never
# deleted.
version: v1
spec:
  release: next
  previous: $release

  changes: {}
EOF

# Record the order. The chain is a declared list, not something derivable from
# file names or dates, so appending here is part of the promotion.
if chain_entries "$MANIFEST" 2>/dev/null | grep -qxF "$release"; then
  echo "note: $release already listed in $MANIFEST (promote-migrations.sh got there first)"
else
  printf '  - %s\n' "$release" >> "$MANIFEST"
  echo "appended $release to $MANIFEST"
fi

if git rev-parse --git-dir >/dev/null 2>&1; then
  git add -A "$CHANGELOG_DIR" "$MANIFEST" || true
fi

echo "done - next.yaml reset, previous: $release"
