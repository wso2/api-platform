#!/usr/bin/env bash
#
# Promote the accumulated config changelog into a release.
#
#   promote-config-changelog.sh <version>
#
# Moves migrations/config/next.yaml to <release>.yaml, records the
# release in gateway/RELEASES, and leaves a fresh next.yaml for the following
# cycle.
#
# The counterpart of promote-migrations.sh, and run by the same workflow: both
# registries are keyed by RELEASES, and a release that appears in one and not
# the other is drift nothing else sees.
#
# Unlike the schema steps, a release that changed no config still gets a file.
# "Nothing changed" is a fact an operator wants stated; a missing file cannot be
# told apart from one nobody wrote.
set -euo pipefail

CHANGELOG_DIR="${CHANGELOG_DIR:-migrations/config}"
MANIFEST="${MANIFEST:-RELEASES}"

# Anchored to gateway/, like promote-migrations.sh, so the paths below hold
# wherever it is invoked from.
cd "$(dirname "$0")/../.."

raw="${1:-}"
if [ -z "$raw" ]; then
  echo "usage: $(basename "$0") <version>" >&2
  exit 1
fi
release="${raw#gateway/}"; release="${release#v}"
case "$release" in
  ""|*/*|*" "*) echo "error: bad release name '$raw' -> '$release'" >&2; exit 1 ;;
esac

next="$CHANGELOG_DIR/next.yaml"
target="$CHANGELOG_DIR/$release.yaml"

if [ ! -f "$next" ]; then
  echo "error: $next does not exist" >&2
  exit 1
fi
if [ -e "$target" ]; then
  echo "error: $target already exists - $release was already promoted" >&2
  exit 1
fi

entries=$(grep -cE '^    - (key|keys|renames):' "$next" || true)
echo "promoting $next to $release.yaml ($entries entry/entries)"

# Stamp the release name in and give the file a release header: the promoted
# file is read by an operator upgrading INTO this release, not by a developer
# adding to the one being built.
previous=$(awk '/^previous:/ { print $2; exit }' "$next")
{
  echo "# Config changes an operator upgrading $previous -> $release has to make."
  echo "# Schema: ../README.md. Frozen once released - correct a later release"
  echo "# instead, operators may already have acted on this one."
  sed -e '/^#/d' -e "s/^release: .*/release: $release/" "$next"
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
release: next
previous: $release

changes: {}
EOF

# Record the order. The chain is a declared list, not something derivable from
# file names or dates, so appending here is part of the promotion.
if grep -qxF "$release" "$MANIFEST" 2>/dev/null; then
  echo "note: $release already listed in $MANIFEST (promote-migrations.sh got there first)"
else
  printf '%s\n' "$release" >> "$MANIFEST"
  echo "appended $release to $MANIFEST"
fi

if git rev-parse --git-dir >/dev/null 2>&1; then
  git add -A "$CHANGELOG_DIR" "$MANIFEST" || true
fi

echo "done - next.yaml reset, previous: $release"
