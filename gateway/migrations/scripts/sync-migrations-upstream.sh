#!/usr/bin/env bash
#
# Open a PR on each downstream repo carrying what a release promoted: its
# schema steps, its config changelog, and the reset next/ slots.
#
#   sync-migrations-upstream.sh 2026.11.0
#   UPSTREAM_REPO="wso2/api-platform,wso2-enterprise/api-platform" sync-...sh 2026.11.0
#
# A gateway release can be cut from one repo while the registries have to reach
# the others too - otherwise their chain has a gap and an operator upgrading
# past this release has no steps to apply and no record of what changed in
# their config. A release can change either registry, so a release with no
# schema steps still has to sync its changelog.
#
# UPSTREAM_REPO is a comma- or space-separated list. Each target gets its own
# clone, branch and PR, and one failing target does not stop the others: the
# run reports every failure at the end and exits non-zero, so a retry picks up
# whichever still need it. wso2/api-platform is where these scripts live and is
# the first target by default.
#
# Nothing is pushed to a protected branch; this only opens a PR.
# Needs GH_TOKEN with repo scope on every target.
set -uo pipefail

UPSTREAM_REPO="${UPSTREAM_REPO:-wso2/api-platform}"
UPSTREAM_BRANCH="${UPSTREAM_BRANCH:-main}"
MIGRATIONS_REL="gateway/migrations/storage"
CONFIG_REL="gateway/migrations/config"
MANIFEST_REL="gateway/migrations/migration.yaml"
NEXT_DIR_REL="$MIGRATIONS_REL/next"
NEXT_CFG_REL="$CONFIG_REL/next.yaml"

raw="${1:-}"
if [ -z "$raw" ]; then
  echo "usage: $(basename "$0") <release>" >&2
  exit 2
fi
release="${raw#gateway/}"; release="${release#ai-gateway/}"; release="${release#stsrelease-}"; release="${release#v}"

repo_root="$(cd "$(dirname "$0")/../../.." && pwd)"
src="$repo_root/$MIGRATIONS_REL/$release"
cfg_src="$repo_root/$CONFIG_REL/$release.yaml"
# Either registry alone is reason to sync. Skipping on a missing schema
# directory would strand a config-only release: the chain would still list it
# on the target, with no changelog file to go with it.
if [ ! -d "$src" ] && [ ! -f "$cfg_src" ]; then
  echo "no $MIGRATIONS_REL/$release and no $CONFIG_REL/$release.yaml - nothing to sync"
  exit 0
fi

# A step file that is only its licence header carries no statements. Same test
# promote-migrations.sh uses, so "empty" means the same thing on both sides.
has_sql() {
  awk '{ sub(/--.*/, ""); if ($0 ~ /[^[:space:]]/) { found = 1 } }
       END { exit !found }' "$1"
}

# A step file's leading comment block, which is what a reset next/ slot holds.
# Same awk promote-migrations.sh resets with, so a slot this script writes and
# one the promotion wrote are the same file.
header_of() {
  awk '/^--/ { print; next } { exit }' "$1"
}

# A changelog's entries, with everything the promotion rewrites removed: every
# column-zero comment, and the release/previous lines it stamps. Without that a
# target holding exactly what was promoted still compares different - its
# next.yaml says "release: next" where the promoted file says the version.
#
# All column-zero comments, not just the leading block, because that is what
# promote-config-changelog.sh does ("sed -e '/^#/d'"). A comment written at
# column zero between two sections is dropped from the promoted file but kept
# here, and the two then compare different for a target that holds exactly what
# was promoted. Comments inside an entry are indented and survive on both
# sides, as does any "#" within a value.
body_of() {
  awk '
    /^#/ { next }
    /^[[:space:]]*(release|previous):[[:space:]]/ { next }
    { print }
  ' "$1"
}

# Whether a changelog holds any entry at all. Every entry names at least one
# key - as key:, or as a from:/to: pair - whatever order its other fields are
# written in. Matching "- keys:" instead would miss the documented retype
# form, which opens with "- type:", and silently overwrite the target.
# Whether a chain file already lists a release.
chain_has() {
  awk -v want="$2" '
    function trim(x) { gsub(/^[ \t]+|[ \t]+$/, "", x); return x }
    /^[[:space:]]*-[[:space:]]/ {
      line = trim($0); sub(/^-[[:space:]]*/, "", line)
      if (line == want) { found = 1 }
    }
    END { exit !found }
  ' "$1"
}

# The newest release a chain lists - its last entry.
chain_last() {
  awk '
    function trim(x) { gsub(/^[ \t]+|[ \t]+$/, "", x); return x }
    /^[[:space:]]*-[[:space:]]/ { line = trim($0); sub(/^-[[:space:]]*/, "", line); if (line != "") last = line }
    END { print last }
  ' "$1"
}

has_entries() {
  grep -qE '^[[:space:]]*-?[[:space:]]*(key|from|to):[[:space:]]*[^[:space:]]' "$1"
}

# Reset the target's next/ slots for this release. Without this the target
# keeps the statements that were promoted into <release>/ and promotes them a
# second time under the next release name.
#
# The reset is GENERATED for $release rather than copied from this repo's
# next/. Copying is right only in the moment after a promotion, which is not
# the only way this runs: the release workflow can be told not to promote and
# the promote workflow dispatched by hand later, and a failed target is
# retried by rerunning it. By then this repo's next/ can hold statements and a
# changelog entry belonging to the FOLLOWING release, and copying would push
# that unreleased work into every target's PR - and stamp the target's
# next.yaml with a "previous:" that is not the release being synced.
#
# It is a replacement, so it has to be sure the target holds nothing else:
# anything there that is neither already reset nor exactly what this release
# promoted is work this repo has never seen, and a human has to resolve it.
carry_next() {
  local previous="$1" dialect f target_file

  if [ -d "$repo_root/$NEXT_DIR_REL" ]; then
    mkdir -p "$NEXT_DIR_REL"
    for f in "$repo_root/$NEXT_DIR_REL"/*.sql; do
      [ -e "$f" ] || continue
      dialect="$(basename "$f")"
      target_file="$NEXT_DIR_REL/$dialect"
      if [ -e "$target_file" ] && has_sql "$target_file"; then
        if [ ! -f "$src/$dialect" ] || ! cmp -s "$target_file" "$src/$dialect"; then
          echo "error: $target_file holds statements this release did not promote." >&2
          echo "       They are work this repo has not seen; promote or move them" >&2
          echo "       before syncing $release." >&2
          return 1
        fi
      fi
      # Header only, whatever this repo's next/ holds right now.
      header_of "$f" > "$target_file"
    done
  fi

  if [ -f "$repo_root/$NEXT_CFG_REL" ] && [ -f "$NEXT_CFG_REL" ]; then
    # Entries under a section, rather than the file being non-empty: a reset
    # next.yaml still carries its header and "changes: {}".
    if has_entries "$NEXT_CFG_REL"; then
      if [ ! -f "$cfg_src" ] || ! cmp -s <(body_of "$NEXT_CFG_REL") <(body_of "$cfg_src"); then
        echo "error: $NEXT_CFG_REL holds entries this release did not promote." >&2
        echo "       They belong to a later release; promote them under its own" >&2
        echo "       name before syncing $release." >&2
        return 1
      fi
    fi
  fi
  # The empty changelog the following cycle starts from, byte-identical to what
  # promote-config-changelog.sh leaves behind. "previous:" is the newest
  # release in the target's chain once this one is placed, which is the release
  # being synced only when it lands last: a target that already holds a later
  # release goes on building on that, and stamping this one would tell its next
  # promotion to follow a release that is not the newest it has.
  if [ -f "$repo_root/$NEXT_CFG_REL" ]; then
    mkdir -p "$(dirname "$NEXT_CFG_REL")"
    cat > "$NEXT_CFG_REL" <<EOF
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
  previous: $previous

  changes: {}
EOF
  fi
  return 0
}

sync_one() {
  local target="$1" work branch open_pr carried placed
  work="$(mktemp -d)"

  echo "=== $target ==="
  if ! git clone --depth 1 --branch "$UPSTREAM_BRANCH" \
      "https://x-access-token:${GH_TOKEN}@github.com/${target}.git" "$work/repo" --quiet; then
    echo "error: cannot clone $target" >&2
    rm -rf "$work"; return 1
  fi
  cd "$work/repo" || { rm -rf "$work"; return 1; }

  # A released file is frozen once it ships. Accept one that is already there
  # and identical, add one that is missing, and stop on a difference rather
  # than overwriting what the target released. Same rule for both registries.
  if [ -d "$src" ]; then
    mkdir -p "$MIGRATIONS_REL/$release"
    for f in "$src"/*.sql; do
      # An empty directory leaves the glob unexpanded; nothing to copy then.
      [ -e "$f" ] || continue
      dest="$MIGRATIONS_REL/$release/$(basename "$f")"
      if [ ! -e "$dest" ]; then
        cp "$f" "$dest"
      elif ! cmp -s "$f" "$dest"; then
        echo "error: $dest differs on $target from this repo's copy" >&2
        echo "       a released step is frozen; fix it with a new release, not an edit" >&2
        cd "$repo_root"; rm -rf "$work"; return 1
      fi
    done
  fi

  if [ -f "$cfg_src" ]; then
    mkdir -p "$CONFIG_REL"
    cfg_dest="$CONFIG_REL/$release.yaml"
    if [ ! -e "$cfg_dest" ]; then
      cp "$cfg_src" "$cfg_dest"
    elif ! cmp -s "$cfg_src" "$cfg_dest"; then
      echo "error: $cfg_dest differs on $target from this repo's copy" >&2
      echo "       a released changelog is frozen; operators may already have acted" >&2
      echo "       on it - correct a later release instead" >&2
      cd "$repo_root"; rm -rf "$work"; return 1
    fi
  fi

  # A target that already carries this release is finished with it, and any
  # statements in its next/ now belong to a LATER release. Resetting those
  # would delete work this repo has never seen, and failing the target would
  # report a completed sync as broken on every retry for some other target.
  already=false
  if [ -z "$(git status --porcelain)" ] && chain_has "$MANIFEST_REL" "$release"; then
    already=true
  fi
  # Place the release in the chain rather than copying the file or blindly
  # appending. The target may list releases this repo does not have, so
  # overwriting would drop them - and appending is only right when the release
  # belongs last. If the target already holds a later release, ours goes
  # before it.
  #
  # place-release-in-chain.sh stops rather than guessing when the position is
  # not knowable, which is the case a human has to resolve.
  #
  # Before carry_next, because the reset next.yaml has to name the newest
  # release in the RESULTING chain, which is only knowable once this one has
  # been placed in it.
  if ! placed=$(bash "$repo_root/gateway/migrations/scripts/place-release-in-chain.sh" \
        "$repo_root/$MANIFEST_REL" "$MANIFEST_REL" "$release" 2>&1); then
    echo "$placed" >&2
    echo "       resolve the two chains before syncing $release to $target" >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi
  printf '%s\n' "$placed" > "$MANIFEST_REL"

  if [ "$already" = true ]; then
    echo "$target already has $release - leaving its next/ alone"
  elif ! carry_next "$(chain_last "$MANIFEST_REL")"; then
    cd "$repo_root"; rm -rf "$work"; return 1
  fi

  if [ -z "$(git status --porcelain)" ]; then
    echo "$target already has $release - nothing to do"
    cd "$repo_root"; rm -rf "$work"; return 0
  fi

  branch="gateway-migrations-${release}"
  # Every git call from here is checked. This script runs without set -e so
  # one failing target does not abort the rest, which means an unchecked
  # failure would fall through to the force-push below and reset the remote
  # branch to the base commit - losing the migration commit an open PR
  # carries, while still reporting success.
  if ! git checkout -q -b "$branch"; then
    echo "error: cannot create branch $branch on $target" >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi
  git config user.name "github-actions[bot]"
  git config user.email "github-actions[bot]@users.noreply.github.com"
  # Stage only paths that exist: a target may predate either registry, and
  # git add on a missing pathspec is a hard error.
  to_add=("$MANIFEST_REL")
  if [ -d "$MIGRATIONS_REL" ]; then to_add+=("$MIGRATIONS_REL"); fi
  if [ -d "$CONFIG_REL" ]; then to_add+=("$CONFIG_REL"); fi
  if ! git add -A "${to_add[@]}"; then
    echo "error: cannot stage the promotion on $target" >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi
  if ! git commit -qm "Add gateway migration steps for ${release}"; then
    echo "error: cannot commit the promotion on $target" >&2
    echo "       Nothing was pushed, so an open PR keeps whatever it had." >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi
  # Belt and braces: never push a branch whose tip is still the base commit.
  if [ -z "$(git log --oneline -1 --name-only --format= HEAD)" ]; then
    echo "error: the promotion commit on $target is empty - refusing to push" >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi
  # The branch is bot-owned and regenerated from the base every run, so a plain
  # force push is correct. --force-with-lease cannot work here: the clone is
  # shallow and has never seen this branch, so there is no lease to compare.
  if ! git push -q --force origin "HEAD:refs/heads/$branch"; then
    echo "error: cannot push $branch to $target" >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi

  # Only an open PR means there is nothing to create. A closed one must not
  # suppress a new PR, or the sync would silently do nothing.
  open_pr=$(gh pr list --repo "$target" --head "$branch" --state open \
    --json number --jq 'length' 2>/dev/null || echo 0)
  if [ "${open_pr:-0}" -gt 0 ]; then
    echo "PR already open for $branch on $target, updated it"
    cd "$repo_root"; rm -rf "$work"; return 0
  fi

  # List only what this release actually carries - a release changes either
  # registry, and claiming a file the PR does not contain sends a reviewer
  # looking for it.
  carried=""
  if [ -d "$MIGRATIONS_REL/$release" ]; then
    carried="${carried}- \`${MIGRATIONS_REL}/${release}/\` - the schema steps this release introduced"$'\n'
  fi
  if [ -f "$CONFIG_REL/$release.yaml" ]; then
    carried="${carried}- \`${CONFIG_REL}/${release}.yaml\` - what an operator has to change in their own config.toml"$'\n'
  fi
  carried="${carried}- \`${NEXT_DIR_REL}/\` and \`${NEXT_CFG_REL}\` - reset for the next cycle, so this release is not promoted twice"$'\n'
  carried="${carried}- \`${MANIFEST_REL}\` - ${release} placed in the chain"

  if ! gh pr create --repo "$target" \
    --base "$UPSTREAM_BRANCH" --head "$branch" \
    --title "Gateway upgrade path for ${release}" \
    --body "$(cat <<BODY
Promoted by the gateway ${release} release.

The release is cut elsewhere, so without this the chain on this repo skips
${release}: an operator upgrading past it has no steps to apply and no record
of what changed in their configuration.

${carried}

Generated by \`gateway/migrations/scripts/sync-migrations-upstream.sh\`, which
lives in wso2/api-platform.
BODY
)"; then
    echo "error: cannot open a PR on $target" >&2
    cd "$repo_root"; rm -rf "$work"; return 1
  fi
  cd "$repo_root"; rm -rf "$work"; return 0
}

# One clone, branch and PR per target. A failure on one is reported and the
# rest still run: a half-synced set is worse than one that names what is left.
failed=()
for target in $(printf '%s' "$UPSTREAM_REPO" | tr ',' ' '); do
  [ -n "$target" ] || continue
  # The repo this is running in already has the promotion commit - that is what
  # the promote job just pushed. Skipping it here means one target list works
  # unchanged wherever a release is cut, instead of each repo carrying its own.
  if [ -n "${GITHUB_REPOSITORY:-}" ] && [ "$target" = "$GITHUB_REPOSITORY" ]; then
    echo "=== $target: the promotion ran here, nothing to sync ==="
    continue
  fi
  if ! sync_one "$target"; then failed+=("$target"); fi
done

if [ ${#failed[@]} -gt 0 ]; then
  echo >&2
  echo "FAIL  $release did not reach: ${failed[*]}" >&2
  echo "      Rerun this workflow once resolved; targets already synced no-op." >&2
  exit 1
fi
echo "$release synced to every target"
