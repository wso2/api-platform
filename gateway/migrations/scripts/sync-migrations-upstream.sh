#!/usr/bin/env bash
#
# Open a PR on the public repo carrying what a release promoted: its schema
# steps, its config changelog, or both.
#
#   sync-migrations-upstream.sh 2026.11.0
#
# A gateway release can be cut from a private repo, but both registries have to
# reach the public one too - otherwise the public chain has a gap and an
# operator upgrading past this release has no steps to apply and no record of
# what changed in their config. A release can change either registry, so a
# release with no schema steps still has to sync its changelog.
#
# Nothing is pushed to a protected branch; this only opens a PR.
# Needs GH_TOKEN with repo scope on UPSTREAM_REPO.
set -euo pipefail

UPSTREAM_REPO="${UPSTREAM_REPO:-wso2/api-platform}"
UPSTREAM_BRANCH="${UPSTREAM_BRANCH:-main}"
MIGRATIONS_REL="gateway/migrations/storage"
CONFIG_REL="gateway/migrations/config"
MANIFEST_REL="gateway/migrations/migration.yaml"

raw="${1:-}"
if [ -z "$raw" ]; then
  echo "usage: $(basename "$0") <release>" >&2
  exit 2
fi
release="${raw#gateway/}"; release="${release#ai-gateway/}"; release="${release#v}"

repo_root="$(cd "$(dirname "$0")/../../.." && pwd)"
src="$repo_root/$MIGRATIONS_REL/$release"
cfg_src="$repo_root/$CONFIG_REL/$release.yaml"
# Either registry alone is reason to sync. Skipping on a missing schema
# directory would strand a config-only release: the chain would still list it
# upstream, with no changelog file to go with it.
if [ ! -d "$src" ] && [ ! -f "$cfg_src" ]; then
  echo "no $MIGRATIONS_REL/$release and no $CONFIG_REL/$release.yaml - nothing to sync"
  exit 0
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

echo "cloning $UPSTREAM_REPO"
git clone --depth 1 --branch "$UPSTREAM_BRANCH" \
  "https://x-access-token:${GH_TOKEN}@github.com/${UPSTREAM_REPO}.git" "$work/repo" --quiet

cd "$work/repo"

# A released file is frozen once it ships. Accept one that is already there and
# identical, add one that is missing, and stop on a difference rather than
# overwriting what upstream released. The same rule for both registries.
if [ -d "$src" ]; then
  mkdir -p "$MIGRATIONS_REL/$release"
  for f in "$src"/*.sql; do
    # An empty directory leaves the glob unexpanded; nothing to copy then.
    [ -e "$f" ] || continue
    dest="$MIGRATIONS_REL/$release/$(basename "$f")"
    if [ ! -e "$dest" ]; then
      cp "$f" "$dest"
    elif ! cmp -s "$f" "$dest"; then
      echo "error: $dest differs upstream from this repo's copy" >&2
      echo "       a released step is frozen; fix it with a new release, not an edit" >&2
      exit 1
    fi
  done
fi

if [ -f "$cfg_src" ]; then
  mkdir -p "$CONFIG_REL"
  cfg_dest="$CONFIG_REL/$release.yaml"
  if [ ! -e "$cfg_dest" ]; then
    cp "$cfg_src" "$cfg_dest"
  elif ! cmp -s "$cfg_src" "$cfg_dest"; then
    echo "error: $cfg_dest differs upstream from this repo's copy" >&2
    echo "       a released changelog is frozen; operators may already have acted" >&2
    echo "       on it - correct a later release instead" >&2
    exit 1
  fi
fi

# Upstream's next/ and next.yaml are left alone. They may hold work in progress
# this repo has never seen, and overwriting them with our reset templates would
# drop it.

# Place the release in the chain rather than copying the file or blindly
# appending. Upstream may list releases this repo does not have, so overwriting
# would drop them - and appending is only right when the release belongs last.
# If upstream already holds a later release, ours goes before it.
#
# place-release-in-chain.sh stops rather than guessing when the position is not
# knowable, which is the case a human has to resolve.
if ! placed=$(bash "$repo_root/gateway/migrations/scripts/place-release-in-chain.sh" \
      "$repo_root/$MANIFEST_REL" "$MANIFEST_REL" "$release" 2>&1); then
  echo "$placed" >&2
  echo "       resolve the two chains before syncing $release" >&2
  exit 1
fi
printf '%s\n' "$placed" > "$MANIFEST_REL"

if [ -z "$(git status --porcelain)" ]; then
  echo "$UPSTREAM_REPO already has $release - nothing to do"
  exit 0
fi

branch="gateway-migrations-${release}"
git checkout -q -b "$branch"
git config user.name "github-actions[bot]"
git config user.email "github-actions[bot]@users.noreply.github.com"
# Stage only paths that exist: upstream may predate either registry, and
# git add on a missing pathspec is a hard error.
to_add=("$MANIFEST_REL")
if [ -d "$MIGRATIONS_REL" ]; then to_add+=("$MIGRATIONS_REL"); fi
if [ -d "$CONFIG_REL" ]; then to_add+=("$CONFIG_REL"); fi
git add -A "${to_add[@]}"
git commit -qm "Add gateway migration steps for ${release}"
# The branch is bot-owned and regenerated from the base every run, so a plain
# force push is correct. --force-with-lease cannot work here: the clone is
# shallow and has never seen this branch, so there is no lease to compare.
git push -q --force origin "HEAD:refs/heads/$branch"

# Only an open PR means there is nothing to create. A closed one must not
# suppress a new PR, or the sync would silently do nothing.
open_pr=$(gh pr list --repo "$UPSTREAM_REPO" --head "$branch" --state open \
  --json number --jq 'length' 2>/dev/null || echo 0)
if [ "${open_pr:-0}" -gt 0 ]; then
  echo "PR already open for $branch, updated it"
  exit 0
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
carried="${carried}- \`${MANIFEST_REL}\` - ${release} placed in the chain"

gh pr create --repo "$UPSTREAM_REPO" \
  --base "$UPSTREAM_BRANCH" --head "$branch" \
  --title "Gateway upgrade path for ${release}" \
  --body "$(cat <<BODY
Promoted by the gateway ${release} release.

The release is cut elsewhere, so without this the public chain skips
${release}: an operator upgrading past it has no steps to apply and no record
of what changed in their configuration.

${carried}

Generated by \`gateway/migrations/scripts/sync-migrations-upstream.sh\`.
BODY
)"
