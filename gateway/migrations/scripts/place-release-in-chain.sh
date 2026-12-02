#!/usr/bin/env bash
#
# Place a release into the upstream chain at the position the local chain
# implies, rather than always at the end.
#
#   place-release-in-chain.sh <local-manifest> <upstream-manifest> <release>
#
# Writes the new upstream manifest to stdout. Exits 1 with a reason when the
# position is not knowable - that is a case for a human, not a guess. Comments,
# blank lines and the release_order: header in the upstream file are preserved,
# and the inserted entry is written in the same list form as its neighbours.
set -uo pipefail

local_manifest="${1:-}"
up_manifest="${2:-}"
release="${3:-}"
if [ -z "$local_manifest" ] || [ -z "$up_manifest" ] || [ -z "$release" ]; then
  echo "usage: $(basename "$0") <local-manifest> <upstream-manifest> <release>" >&2
  exit 2
fi

# One awk pass over both files: the local chain gives the order, the upstream
# file is rewritten with the release inserted in the right place.
awk -v release="$release" '
function trim(s) { gsub(/^[ \t]+|[ \t]+$/, "", s); return s }
# An entry is a YAML list item. The release_order: header, comments and blank
# lines are not, so they pass through untouched.
function is_entry(s) { s = trim(s); return (substr(s, 1, 2) == "- ") }
function name_of(s) { s = trim(s); sub(/^-[[:space:]]*/, "", s); return s }
function as_entry(r) { return "  - " r }

# First file: the local chain, order only.
NR == FNR {
  if (is_entry($0)) { local[++nlocal] = name_of($0) }
  next
}

# Second file: upstream, every line kept so comments survive.
{ line[++nline] = $0 }

END {
  for (i = 1; i <= nlocal; i++) { if (local[i] == release) { pos = i } }
  if (pos == 0) {
    print "error: " release " is not in the local chain" > "/dev/stderr"
    exit 1
  }
  for (i = 1; i < pos; i++)      { before[local[i]] = 1 }
  for (i = pos + 1; i <= nlocal; i++) { after[local[i]] = 1 }

  # Walk upstream entries, remembering which line each sits on.
  lo = 0; hi = 0
  for (i = 1; i <= nline; i++) {
    if (!is_entry(line[i])) { continue }
    name = name_of(line[i])
    if (name == release) { for (j = 1; j <= nline; j++) print line[j]; exit 0 }
    nentry++
    entry[nentry] = name
    entry_line[nentry] = i
    upstream_has[name] = 1
    if (name in before) { lo = nentry }
    else if (name in after && hi == 0) { hi = nentry }
  }

  # Every local predecessor has to be upstream already. Placing B while A is
  # missing leaves a chain with a hole: upstream reads the A release as never
  # having happened, so an operator upgrading past it applies the steps for B
  # and never the ones for A - the exact gap this sync exists to close. A sync
  # carries one release worth of artifacts, so the predecessors cannot be
  # filled in from here; each is its own sync, oldest first.
  missing = ""
  for (i = 1; i < pos; i++) {
    if (!(local[i] in upstream_has)) {
      missing = missing (missing == "" ? "" : ", ") local[i]
    }
  }
  if (missing != "") {
    print "error: cannot place " release ": upstream is missing " missing \
          ", which the local chain places before it. Sync those first," \
          " oldest first, or the upstream chain gets a hole." > "/dev/stderr"
    exit 1
  }

  if (hi == 0) { hi = nentry + 1 }

  # Anything between those two that the local chain never lists cannot be
  # ordered against this release.
  unknown = ""
  for (i = lo + 1; i < hi; i++) {
    if (!(entry[i] in before) && !(entry[i] in after)) {
      unknown = unknown (unknown == "" ? "" : ", ") entry[i]
    }
  }
  if (unknown != "") {
    print "error: cannot place " release ": upstream has " unknown \
          " between its neighbours, and the local chain does not list them" > "/dev/stderr"
    exit 1
  }
  if (lo >= hi) {
    print "error: cannot place " release ": upstream orders its neighbours the other way" > "/dev/stderr"
    exit 1
  }

  insert_at = (hi <= nentry) ? entry_line[hi] : nline + 1
  for (i = 1; i <= nline; i++) {
    if (i == insert_at) { print as_entry(release) }
    print line[i]
  }
  if (insert_at == nline + 1) { print as_entry(release) }
}
' "$local_manifest" "$up_manifest"
