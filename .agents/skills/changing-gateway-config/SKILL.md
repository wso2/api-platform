---
name: changing-gateway-config
description: Add, re-default, rename, deprecate or remove a gateway configuration key - the koanf field in gateway/gateway-controller/pkg/config/config.go, its default in gateway/configs/config-template.toml, the minimal gateway/configs/config.toml, and the operator-facing entry in gateway/migrations/config/next.yaml. Use when adding a config option, changing a default, renaming or removing a key, when the config-changelog CI check fails on a PR, when asked what changed in a release's configuration, or when writing the config section of release notes.
allowed-tools: Bash, Read, Edit, Write, Grep, Glob
---

# Changing gateway configuration

## The one rule

**A new key defaults to what gateways already do, never to what you want them to
do.**

Config is operator-owned. It lives in a customer's helm values, mounted files
and CI pipelines, under their version control. You cannot edit it. So a default
is not a convenience - it is the behaviour you are shipping to every deployment
that never touches the key, which is most of them.

Ship the preserving default, announce the change, and flip it a release later
once operators have had a release to set it explicitly.

`mcp.append_resource_path_to_backend` is the house cautionary tale. It shipped
in 1.2.0 defaulting to `false` while every existing gateway behaved as `true`,
so every deployment with an MCP API silently rerouted its upstream on upgrade,
and no config change could restore the old behaviour until the operator knew the
key existed.

## The four files

Every config change touches these, in the same PR. Three of them are code; the
fourth is the only one the operator ever reads.

| File | Carries | Comments? |
|---|---|---|
| `gateway/gateway-controller/pkg/config/config.go` | the koanf field and its `// migrate:` note | yes, the migrate note |
| `gateway/configs/config-template.toml` | the Go default **verbatim**, and a description of at most 5 lines | **the description, max 5 lines** |
| `gateway/configs/config.toml` | the key, only if a minimal install must set it. May override the default on purpose | **none, ever** |
| `gateway/migrations/config/next.yaml` | what the operator has to do | n/a, it is the document |

### config.toml carries no comments

`config.toml` is the minimal working configuration a fresh install runs on. It
is a *value* file. Anything explanatory belongs in `config-template.toml`, which
is the annotated reference an operator copies from.

A comment in `config.toml` is duplicated prose that drifts from the template it
duplicates, and it is read by nobody, because a reader wanting an explanation is
already in the template.

Most keys do not go in `config.toml` at all. A key goes there only if a fresh
install cannot start, or starts wrong, without it.

### config-template.toml carries a description of at most five lines

Five lines is the budget. It is enough to say what the key does, what the
default means, and what goes wrong. It is not enough to write an essay, which is
the point - the template is 1500 lines and a reader is scanning it.

```toml
[controller.health]
# Clients allowed to reach the admin health endpoints. "*" allows every
# client. List IPs or CIDR ranges, comma-separated, to restrict it.
allowed_clients = '{{ env "APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS" "*" }}'
```

Say what it does and what the default means. Do not restate the key name, do not
describe the type the value already shows, and do not write the migration note
here - that is `next.yaml`'s job, and a note here goes stale the moment the
release ships.

Some sections predate this budget and run much longer. Leave them. The budget
applies to what you write, not to a rewrite of the file.

### next.yaml is the deliverable

The other three files make the gateway work. `next.yaml` is what makes the
change *shippable*, because it is the only artifact that reaches the person who
has to act on it.

Schema, vocabulary and worked examples:
`gateway/migrations/config/README.md`.

## Procedure

### 1. Decide the default before writing anything

Ask: **what does a gateway running the last release do today?** That is the
default. If you cannot answer it, you are not ready to add the key.

If the behaviour you actually want differs, you are shipping two releases: this
one adds the key defaulting to the old behaviour, the next one flips it. Say so
in the entry.

### 2. Add the field

```go
// migrate:1.3.0 added/breaking
//   Below 1.3.0 the gateway appended /mcp to the MCP backend upstream.
//   This key preserves that. 1.4.0 will default it to false; set it
//   explicitly now if you rely on either behaviour.
AppendResourcePathToBackend bool `koanf:"append_resource_path_to_backend"`
```

The `// migrate:` note lives on the field so it cannot drift from the code it
describes. It is a note, not the declaration - a note alone is the deferral this
whole registry exists to stop.

### 3. Add the default and its description to `config-template.toml`

**The value you write here must be the Go default, exactly.** The template is
the reference an operator reads to learn what a key does if they never set it.
If it says something the code does not, it is not documentation - it is a lie
with a plausible shape, and nobody finds out until an upgrade goes wrong.

```
config.go      Format: "text"          <- the effective default
template       format = "text"          <- must agree
```

Where the default is reached through an environment variable, the variable's
fallback is the value that has to match:

```
config.go      InsecureSkipVerify: true
template       insecure_skip_verify = '{{ env "APIP_GW_..._INSECURE_SKIP_VERIFY" "true" }}'
                                                                               ^^^^^^
```

Check it before you write the entry:

```bash
grep -n '"<koanf_key>"' gateway/gateway-controller/pkg/config/config.go   # find the field
grep -n '^<key> ' gateway/configs/config-template.toml                    # find the template line
```

**`config.toml` is not bound by this.** It is the shipped *configuration*, and
it may deliberately set a key to something other than the default - that is an
override, and it belongs there. What it must never do is make the template
misstate the default to match it.

This invariant is why today's `analytics.enabled` reads `true` in the template
while `config.go` says `false`: the shipped `config.toml` turns analytics on,
and the template drifted to match the shipped file instead of the default. The
cost was a changelog entry claiming 1.2.0 flipped analytics on, when the
effective default had never moved - see **Pick the section** below.


### 4. Write the entry in `next.yaml`

Entries are grouped by what kind of change they are. Pick the section; that IS
the classification, and nothing on the entry repeats it.

**The shape is in `gateway/migrations/config/template.yaml`** - every section
and every field, once, with a worked entry under each. Open it beside
`next.yaml` and copy the piece you need; do not reconstruct the shape from
memory. `README.md` beside it carries the prose rules - how to file a change, and why
a released file is frozen.

Filing is two questions, and the nesting is the two answers:

```yaml
  changes:
    added:                  # 1. what happened to the key?
      compatible:           # 2. what does it cost?
        - keys:
            - key: router.http_listener.allow_path_case_variants
              type: boolean
              default: false
          action: >
            none - false is the existing behaviour.
```

**Question 1, the fact** - diff the template against the previous release and
it answers itself: `added`, `removed`, `renamed` (carries `renames`),
`retyped` (carries `was_type`), `redefaulted` (carries `was`). A rename that
also retypes is one `renamed` entry with a `was_type`, not two.

**Question 2, the cost**, judged for an operator who does *nothing* on
upgrade, against the config they have *today*:

- `breaking` - upgrade without acting and the gateway behaves differently, or
  refuses to start. Requires a `detail`.
- `deprecated` - the old name is still read and warns; it breaks in a later
  release. In practice this appears only under `renamed`.
- `compatible` - a gateway that does nothing is unaffected.

Unsure between `breaking` and `compatible`? It is `breaking`. Being told
nothing is needed, about work you then have to do, is the only failure here
that hurts; the reverse costs a sentence of reading.

The `version`/`spec` envelope and the two release fields are already in the
file - you add entries under `spec.changes`, and never touch `spec.release` or
`spec.previous`, which the promotion stamps.

`action` is one field: the verb, a line or two of why, and the block to
paste. It **opens with one of four words** - `none`, `set`, `delete`,
`rename` - and `check-config-changelog.sh` rejects any other. The verb must
never under-state: "nothing to do *unless* you run SQL Server" is `set`, not
`none`.

After the verb, write formally - see **Tone** below. Indent a TOML
block two spaces, then name the Helm route on one line. A `delete` names what
to remove rather than what to paste; where the verb says everything, the verb
is the whole field.

Check the key against the chart's `values.yaml` before writing the Helm line.
Most config keys are not modelled under `gateway.config` and have to go
through `gateway.config_toml` as raw TOML, and a key whose table the chart
already writes cannot use the passthrough at all - say so rather than printing
a snippet that will not render.

`detail` stays a separate field: `action` is what to do, `detail` is why it
matters, and a `breaking` entry still requires one.

**Tone: `action` and `detail` are printed to customers, word for word.** The
upgrade report shows them under "Recommended action" and "Impact". Write them
as product documentation:

- State facts and instructions: "Set this key to `true` if ...", not "you
  probably want ...".
- No idioms, humour, asides or opinions.
- Name the effect, not a figure of speech: "metrics collection stops without
  an error", not "the scrape just goes quiet".
- Use full sentences after the verb and its dash. Address the reader as "you".
- No internal context: no PR numbers, code symbols, or how the team got here.

| Instead of | Write |
|---|---|
| `none - and do not follow this one.` | `none - your configured value is retained. Adopting the new default is not recommended, because it disables certificate verification.` |
| `the key is a blunt fallback` | `Use this key only if the upstream URLs cannot be updated.` |
| `nothing fails loudly` | `The gateway does not report an error.` |

This applies to new entries. A released changelog is frozen, so do not reword
one to match.

**Keep version numbers out of `detail`.** `spec.release` and `spec.previous` already
carry them, and these files get concatenated into one report spanning several
releases - an operator jumping 1.0.0 straight to the newest should not have to
read a tour of the intermediate ones. Write "beforehand" and "this release",
not "before 1.1.0". `action` may name a version where it identifies which
resources are affected, like "any MCP API created before 1.2.0".

Give every entry a `type` - `boolean`, `int`, `float`, `string`, `duration`,
`list`, `map`. It is inferred from the default when you leave it out, but
declaring it is what lets a *change* of type be expressed at all.

**Judging the cost is the whole job.** Picture the reader: their
`config.toml` is the previous release's `config-template.toml`. A key their
file carries is pinned, so moving its shipped default changes nothing for them
- `redefaulted` / `compatible`, however alarming the diff looks. Only a key
their file does NOT carry can change behaviour, because only then do they
inherit the new Go default.

**Read the effective default out of `pkg/config/config.go`, not the template.**
The template is documentation. A value that moves there alone moves nothing:
1.1.0's log `format` keys read `json -> text` in the template while the Go
default had been `"text"` all along, so nobody's logs changed.

### 5. Run the check

```bash
bash gateway/migrations/scripts/check-config-changelog.sh origin/main
```

Nothing automated compares the template against the Go defaults yet, so do it
by eye for the key you touched - step 3. A template that disagrees with the
code produces a changelog entry describing a change that never happened.

It diffs `config-template.toml` against the base ref and fails if a key moved
without an entry in `next.yaml`. The same script runs in CI as the `migration-config-changelog` job of
**Platform Tests**, on every PR that touches the config surface.

There is no baseline file to re-record: the base ref is the baseline, so there
is nothing you can regenerate to make a failure go away. Write the entry.

What it cannot check is whether you chose the right section. That is the
judgement, and it is the reason this skill exists.

### 6. Test the effective default, not the parsing

Most config tests assert a value parses. Add one that asserts what the gateway
*does* at default config, so a later flip of the default fails CI instead of
shipping quietly.

## The changes you are not allowed to make

These are GA products in customer hands. A key is API.

| Never | Instead |
|---|---|
| Retype a key in place - `30` becomes `"30s"` | A new key, or a release where both parse |
| Reinterpret a key - same name, type and default, new meaning | A new key. The old one is deprecated |
| Rename for tidiness | Nothing. The cost is entirely the operator's |
| Remove a key | Deprecate, keep reading it, remove two releases later |
| Change a default in place | Add a key that selects the behaviour |

**Reinterpreting a key is the worst of these** because it produces an *empty
diff*. No tooling catches it - not the surface check, not the changelog test,
not review. The key looks untouched because it is untouched; only its meaning
moved. One key, one meaning, for its whole life.

**A retype is breaking even when the key keeps its name.** The operator's file
stops parsing, and nothing about the key looks different in a diff. If you
cannot avoid one, declare both ends - `type:` and `was_type:` - and it renders
as `(renamed & retyped)` in the breaking section. The schema test rejects a
retype filed as costing nothing: it goes under `renamed` when the name moved
too and under `retyped` when it did not, and its cost is `breaking` unless
every value that parsed before still parses.

```yaml
  renamed:
    breaking:
      - renames:
          - from: auth.session_timeout_ms
            to: auth.session_ttl
        type: duration
        was_type: int
        action: >
          rename - update your config and deployment manifests before
          deploying.
        detail: >
          The old name is not read, so an unrenamed key falls back to its
          default rather than failing loudly.
```

A rename needs a compatibility shim: read the old name, warn, and fail if both
are set rather than picking a winner silently. `common/configcompat` does this;
`MigrateDestinationGuard` is the worked example. With a shim the same entry
moves one heading down - `renamed:` / `deprecated:` instead of `renamed:` /
`breaking:` - and needs no `detail`, because nothing breaks on this upgrade:

```yaml
  renamed:
    deprecated:
      - renames:
          - from: controller.http_client.ssrf.enabled
            to: controller.http_client.destination_guard.enabled
        type: boolean
        action: >
          rename - the old name still loads and warns. Setting both at once is
          an error rather than a silent precedence rule, so rename rather than
          copy.
```

## A newly required key fails closed

Validate it at startup and refuse to start with a message naming the key and
what to set it to. Never fall back to a working default for something the
operator was supposed to choose - that is the `GO-AUTH-011` fail-closed rule,
and `controller.auth.basic.users` in 1.2.0 is the case it came from.

## At release time

Not part of a normal change. **Gateway Migrations Promote** does it, promoting
both registries in one run because both are keyed by `migration.yaml`:

```bash
make -C gateway config-changelog-promote VERSION=2026.11.0
```

That stamps `next.yaml` as `2026.11.0.yaml` with a release header, appends the
release to `gateway/migrations/migration.yaml` if the migrations promote has not already, and
leaves a fresh `next.yaml` whose `previous:` is the release just cut.

A release that changed no config still gets a file: `next.yaml` with
`changes: {}`, promoted as it stands - and the schema side does the same, with
a directory of header-only files. "Nothing changed" is a fact worth stating,
and a missing entry cannot be told apart from one nobody wrote.

A released changelog is frozen from then on - the PR check rejects an edit to
one. Operators may already have acted on it; correct a later release instead.

## Reading the changes

The changelog files are the document. They are grouped by what kind of change
each is, breaking first, and every key carries its own default:

```bash
cat gateway/migrations/config/1.2.0.yaml
```
