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
# Fail a change that moves a gateway config key without declaring it, or that
# edits a changelog already released.
#
#   check-config-changelog.sh <base-ref>
#
# Config is operator-owned: it lives in customers' helm values, mounted files
# and CI pipelines, under their version control. A key is API and a changed
# default is a behaviour change shipped without a code change on their side.
# The only way an operator upgrading two releases can be told exactly what to
# do is if every change declares itself at the moment it is made.
#
# Two rules:
#
#   1. A key added to, removed from, or re-defaulted in config-template.toml
#      appears in migrations/config/next.yaml.
#   2. A file in an already-released changelog is not edited. A shipped
#      changelog describes an upgrade between two releases that both exist;
#      rewriting it rewrites history an operator may already have acted on.
#
# Adding a new release file is allowed: that is what a promotion does.
#
# The base ref is the baseline, so there is no recorded surface to keep in
# sync - git already knows what the last commit's template looked like.
set -uo pipefail

base="${1:-origin/main}"
TEMPLATE="gateway/configs/config-template.toml"
CHANGELOG="gateway/migrations/config"
NEXT="$CHANGELOG/next.yaml"
# The shape reference beside README.md. Not a changelog: no release, in no
# chain, and never frozen - it is meant to be edited when the schema grows.
TEMPLATE_YAML="$CHANGELOG/template.yaml"

if ! changed=$(git diff --name-only "$base"...HEAD 2>&1); then
  echo "FAIL  cannot diff against '$base': $changed" >&2
  exit 2
fi

fail=0

# --- rule 2: a released changelog is frozen ----------------------------------
while IFS= read -r path; do
  [ -z "${path:-}" ] && continue
  case "$path" in
    "$NEXT"|"$TEMPLATE_YAML") continue ;;
    "$CHANGELOG"/*.yaml)
      # A file absent from the base is a new release: that is a promotion.
      if git cat-file -e "$base:$path" 2>/dev/null; then
        echo "FAIL  $path changed, but it is already released."
        echo "      A shipped changelog is frozen - operators may have acted on it."
        echo "      Correct a later release's entry instead."
        fail=1
      fi
      ;;
  esac
done <<< "$changed"

# --- rule 3: every action opens with one of the four verbs -------------------
# action is one field now - the verb, why, and the block to paste - so the
# check reads its first word. A closed verb set is the point: a release report
# can group by it, and "none" across a whole release is a fact an operator can
# act on without reading further.
while IFS= read -r file; do
  [ -e "$file" ] || continue
  bad=$(awk -v f="$file" '
    function first_word(s) {
      gsub(/^[[:space:]]+/, "", s)
      sub(/[[:space:]].*$/, "", s)
      gsub(/[.,:;]+$/, "", s)
      return s
    }
    function check(v, line) {
      if (v != "none" && v != "set" && v != "delete" && v != "rename") {
        print f ":" line ": " v
      }
    }
    # A plain scalar is the verb as written; a quoted one has to be decoded
    # first, or a perfectly valid action: "none - ..." reads as the verb
    # "\"none". Only a well-formed quoted scalar is unwrapped - an unterminated
    # quote is returned untouched so it still fails, rather than being massaged
    # into something that passes.
    function unquote(s,   q, i, c, out) {
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", s)
      q = substr(s, 1, 1)
      if (q != "\"" && q != "\x27") { return s }
      out = ""
      for (i = 2; i <= length(s); i++) {
        c = substr(s, i, 1)
        if (q == "\x27") {
          if (c == "\x27") {
            # '' is an escaped quote inside a single-quoted scalar
            if (substr(s, i + 1, 1) == "\x27") { out = out "\x27"; i++; continue }
            return out
          }
        } else {
          if (c == "\\") { out = out substr(s, i + 1, 1); i++; continue }
          if (c == "\"") { return out }
        }
        out = out c
      }
      return s
    }
    # A block scalar: the verb is the first word of the first body line.
    /^[[:space:]]*action:[[:space:]]*[|>][-+]?[[:space:]]*$/ { want = NR; next }
    want && /[^[:space:]]/ { check(first_word($0), want); want = 0; next }
    /^[[:space:]]*action:[[:space:]]*[^[:space:]]/ {
      v = $0
      sub(/^[[:space:]]*action:[[:space:]]*/, "", v)
      check(first_word(unquote(v)), NR)
    }
  ' "$file")
  if [ -n "$bad" ]; then
    echo "FAIL  an action must open with one of: none, set, delete, rename"
    echo "$bad" | sed 's/^/        /'
    echo "      The verb comes first, then why, then the block to paste."
    fail=1
  fi
done <<EOF
$(ls "$CHANGELOG"/*.yaml 2>/dev/null)
EOF

# --- rule 1: a moved key is a declared key -----------------------------------
case "$changed" in
  *"$TEMPLATE"*) ;;
  *)
    [ "$fail" = 0 ] && echo "config changelog checks passed (template untouched)"
    exit "$fail"
    ;;
esac

# Every "section.key = default" in a config template, one per line.
#
# A scanner, not a TOML parser: the '{{ env "X" "default" }}' templates are the
# thing an operator most needs to see and must not be expanded, and an
# array-of-table header is one shape they write once, not an index.
surface() {
  awk '
    /^[[:space:]]*#/ { next }
    /^[[:space:]]*$/ { next }
    /^[[:space:]]*\[\[?[^]]+\]\]?[[:space:]]*$/ {
      line = $0
      gsub(/^[[:space:]]*\[+|\]+[[:space:]]*$/, "", line)
      section = line
      next
    }
    /^[[:space:]]*[A-Za-z0-9_]+[[:space:]]*=/ {
      eq = index($0, "=")
      key = substr($0, 1, eq - 1)
      val = substr($0, eq + 1)
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", key)
      # Strip a trailing comment, but only outside quotes: several defaults are
      # strings that contain a "#".
      out = ""; q = ""
      n = split(val, ch, "")
      for (i = 1; i <= n; i++) {
        c = ch[i]
        if (q != "") { if (c == q) q = "" }
        else if (c == "\"" || c == "\x27") { q = c }
        else if (c == "#") { break }
        out = out c
      }
      gsub(/^[[:space:]]+|[[:space:]]+$/, "", out)
      full = (section == "" ? key : section "." key)
      if (!(full in seen)) { seen[full] = 1; print full " = " out }
    }
  ' 
}

# Every config key named structurally in a changelog: under key:, or on either
# side of a renames: pair as from:/to:.
#
# Structural on purpose. Scraping dotted words would also match the keys that
# prose mentions, and an undeclared key would then pass because some other
# entry's action happened to name it.
#
# Note what is NOT a key: was: and default: are values - the previous and
# current default of the key above them. That is why a rename says from:/to:
# rather than was:/now:; one meaning per field name, or this parser has to
# guess which was: it is looking at.
declared() {
  awk '
    /^[[:space:]]*-?[[:space:]]*(key|from|to):[[:space:]]*[^[:space:]]/ {
      line = $0
      sub(/^[[:space:]]*-?[[:space:]]*(key|from|to):[[:space:]]*/, "", line)
      gsub(/^["\x27]|["\x27]$/, "", line)
      print line
    }
  '
}

old_surface=$(git show "$base:$TEMPLATE" 2>/dev/null | surface | sort)
new_surface=$(git show "HEAD:$TEMPLATE" 2>/dev/null | surface | sort)

if [ -z "$new_surface" ]; then
  echo "FAIL  could not read $TEMPLATE at HEAD" >&2
  exit 2
fi

# A key is "moved" if it appeared, disappeared, or its default changed.
moved=$(
  {
    comm -13 <(echo "$old_surface") <(echo "$new_surface") | sed 's/ = .*//'
    comm -23 <(echo "$old_surface") <(echo "$new_surface") | sed 's/ = .*//'
  } | sort -u
)

if [ -z "$moved" ]; then
  [ "$fail" = 0 ] && echo "config changelog checks passed (no key moved)"
  exit "$fail"
fi

if [ ! -f "$NEXT" ]; then
  echo "FAIL  keys moved but $NEXT does not exist." >&2
  exit 1
fi
declared_keys=$(declared < "$NEXT" | sort -u)

undeclared=$(comm -23 <(echo "$moved") <(echo "$declared_keys"))

if [ -n "$undeclared" ]; then
  echo "FAIL  these config keys moved with no entry in migrations/config/next.yaml:"
  echo "$undeclared" | sed 's/^/        /'
  echo
  echo "      Every one of them is something an operator has to read about."
  echo "      File each under two headings - what happened to the key, then"
  echo "      what it costs:"
  echo
  echo "        added | removed | renamed | retyped | default-changed"
  echo
  echo "          breaking    upgrade without acting and the gateway behaves"
  echo "                      differently, or refuses to start"
  echo "          deprecated  old name still read, warns; breaks later"
  echo "          compatible  a gateway that does nothing is unaffected"
  echo
  echo "      The first is a fact: diff the template against the previous"
  echo "      release and it answers itself. The second is judged for an"
  echo "      operator who does nothing, against the config they have today;"
  echo "      if you are unsure between breaking and compatible, it is"
  echo "      breaking."
  echo
  echo "      See the README and template.yaml beside the changelogs, or the"
  echo "      changing-gateway-config skill."
  fail=1
else
  echo "ok    $(echo "$moved" | wc -l | tr -d ' ') moved key(s), all declared in next.yaml"
fi

if [ "$fail" = 0 ]; then
  echo "config changelog checks passed"
fi
exit "$fail"
