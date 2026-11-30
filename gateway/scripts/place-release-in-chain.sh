#!/usr/bin/env bash
#
# Place a release into the upstream chain at the position the local chain
# implies, rather than always at the end.
#
#   place-release-in-chain.sh <local-manifest> <upstream-manifest> <release>
#
# Writes the new upstream manifest to stdout. Exits 1 with a reason when the
# position is not knowable - that is a case for a human, not a guess. Comments
# and blank lines in the upstream file are preserved.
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
function is_entry(s) { s = trim(s); return (s != "" && substr(s, 1, 1) != "#") }

# First file: the local chain, order only.
NR == FNR {
  if (is_entry($0)) { local[++nlocal] = trim($0) }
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
    name = trim(line[i])
    if (name == release) { for (j = 1; j <= nline; j++) print line[j]; exit 0 }
    nentry++
    entry[nentry] = name
    entry_line[nentry] = i
    if (name in before) { lo = nentry }
    else if (name in after && hi == 0) { hi = nentry }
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
    if (i == insert_at) { print release }
    print line[i]
  }
  if (insert_at == nline + 1) { print release }
}
' "$local_manifest" "$up_manifest"
