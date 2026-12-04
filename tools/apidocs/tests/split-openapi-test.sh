#!/usr/bin/env bash
#
# Tests for split-openapi.sh: a plain run, regeneration over an existing
# output directory, and the refusal of every place a symbolic link could
# redirect a write.
#
#   bash tools/apidocs/tests/split-openapi-test.sh

set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="$here/../split-openapi.sh"
work=$(mktemp -d "${TMPDIR:-/tmp}/split-openapi-test.XXXXXX")
trap 'rm -rf "$work"' EXIT

cat > "$work/input.md" <<'INPUT'
<h1 id="intro">Sample API v1</h1>
Intro text.

# Authentication
## Bearer
Use a token.

# API
## List pets
See [Pet](#schemapet) and [toc](#tocS_Pet).

# Schemas
## Pet
<a id="schemapet"></a>
INPUT

failures=0
check() {  # check <description> <test function>: its exit status decides
  if "$2"; then
    echo "ok   - $1"
  else
    echo "FAIL - $1" >&2
    failures=$((failures + 1))
  fi
}

run() { bash "$script" "$work/input.md" "$1" > "$work/run.log" 2>&1; }
is_empty() { [[ -z "$(ls -A "$1")" ]]; }
no_temp_files() { ! ls "$1" | grep -q '\.[A-Za-z0-9]\{6\}$'; }
write_file_alone() {  # the helper on its own, as the script defines it
  bash -c 'set -euo pipefail; source "$1"; echo new | write_file "$2"' _ "$work/write_file.sh" "$1"
}

t_plain_run() {
  mkdir "$work/out" && run "$work/out" \
    && [[ -f "$work/out/README.md" && -f "$work/out/api.md" \
          && -f "$work/out/authentication.md" && -f "$work/out/schemas.md" ]] \
    && no_temp_files "$work/out"
}
t_regeneration() {
  cp -R "$work/out" "$work/first" && run "$work/out" \
    && diff -r "$work/first" "$work/out" > /dev/null
}
t_dot_suffix_on_real_dir() {
  mkdir "$work/dotted" && run "$work/dotted/./" \
    && diff -r "$work/first" "$work/dotted" > /dev/null
}
t_linked_outdir() {
  ! run "$work/docs$1" && is_empty "$work/elsewhere"
}
t_linked_section() {
  mkdir "$work/linked-section" && echo keep > "$work/elsewhere-file" \
    && ln -s "$work/elsewhere-file" "$work/linked-section/api.md" \
    && ! run "$work/linked-section" \
    && [[ "$(cat "$work/elsewhere-file")" == keep ]]
}
t_linked_readme_to_dir() {
  mkdir "$work/linked-readme" \
    && ln -s "$work/elsewhere-dir" "$work/linked-readme/README.md" \
    && ! run "$work/linked-readme" && is_empty "$work/elsewhere-dir"
}
t_dir_at_section() {
  mkdir -p "$work/dir-section/api.md" && ! run "$work/dir-section" \
    && is_empty "$work/dir-section/api.md"
}
t_write_file_replaces_link() {
  mkdir "$work/wf" && echo keep > "$work/wf/real.txt" \
    && ln -s "$work/wf/real.txt" "$work/wf/out.md" \
    && write_file_alone "$work/wf/out.md" \
    && [[ "$(cat "$work/wf/real.txt")" == keep && ! -L "$work/wf/out.md" \
          && "$(cat "$work/wf/out.md")" == new ]]
}
t_write_file_refuses_link_to_dir() {
  ln -s "$work/elsewhere-dir" "$work/wf/dir.md" \
    && ! write_file_alone "$work/wf/dir.md" 2> /dev/null \
    && is_empty "$work/elsewhere-dir" && no_temp_files "$work/wf"
}

check "writes one file per heading plus the README" t_plain_run
check "regenerates over an existing output directory unchanged" t_regeneration
check "accepts a trailing slash and dot component on a real directory" t_dot_suffix_on_real_dir

mkdir "$work/elsewhere" "$work/elsewhere-dir"
ln -s "$work/elsewhere" "$work/docs"
for suffix in '' '/' '//' '/.' '/./'; do
  t_linked_outdir_with_suffix() { t_linked_outdir "$suffix"; }
  check "refuses a link at the output directory given as docs$suffix" t_linked_outdir_with_suffix
done
check "refuses a link at a section file" t_linked_section
check "refuses a link to a directory at README.md" t_linked_readme_to_dir
check "refuses a directory at a section file" t_dir_at_section

sed -n '/^write_file()/,/^}/p' "$script" > "$work/write_file.sh"
check "write_file replaces a link at the target instead of writing through it" t_write_file_replaces_link
check "write_file refuses a link to a directory at the target" t_write_file_refuses_link_to_dir

if (( failures > 0 )); then
  echo "$failures test(s) failed" >&2
  exit 1
fi
echo "all tests passed"
