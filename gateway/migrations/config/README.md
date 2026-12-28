# Config compatibility registry

What an operator has to do to their own `config.toml` to move from one gateway
release to the next.

Config is operator-owned. It lives in customers' helm values, mounted files and
CI pipelines, under their version control. A key is API, and a changed default
is a behaviour change shipped without a code change on their side. The only way
an operator upgrading two releases can be told exactly what to do is if every
change declares itself at the moment it is made.

That declaration is a changelog entry, and it is written in the same PR as the
field.

## Layout

```
gateway/migrations/
  storage/                 the other registry: per-dialect schema steps
  config/1.1.0.yaml        one file per release, keyed by ../migration.yaml
  config/1.2.0.yaml
  config/2026.10.0.yaml
  config/next.yaml         the release being built; promoted on release
```

`config/` is keyed by `gateway/migrations/migration.yaml`, the same list the schema steps in
`gateway/migrations/` are keyed by - one place, one order, because release tags
cannot be sorted (`1.2.0` against `1.10.0` needs semver, a date tag does not
order against semver at all). A release appears in `release_order` if it changed
either registry - listing it only when it changed the schema would leave a
config-only release with no name to be filed under.

Once listed it has an entry in **both**. A release that changed no config still
gets a changelog whose `changes:` is `{}`, and one that changed no schema still
gets a `storage/` directory of header-only files: stating "nothing changed"
beats inferring it from an absence, which reads as a promotion someone forgot.
Both promote scripts write their side unconditionally, and the chain tests in
`gateway-controller/pkg/storage` fail the build on a missing one either way.

The first entry in `release_order` is the baseline, and the one exception.
Nothing upgrades to it, so it has no changelog, exactly as it has no migrations
directory.

`next.yaml` is not a release and is not in `release_order`. It is the accumulating
entry for the release being built, the same role `storage/next/` plays for
the schema.

## Who this is written for

**An operator whose `config.toml` is the previous release's
`config-template.toml`.** Every entry answers one question for them: *given my
file, what changes when I upgrade?*

That premise decides the cost, so get it right before filing:

- **A key their file carries is pinned.** The shipped default can move
  underneath it and their gateway goes on doing exactly what it did. That is
  `redefaulted` / `compatible` - advisory, "the recommended value is now
  X" - however alarming the diff looks.
- **A key their file does not carry is inherited.** They silently take
  whatever the Go default is. If that default encodes new behaviour, it is
  `breaking`.

So the test for `breaking` on a new key is mechanical: was the key absent from
the previous release's template, and does its Go default differ from what the
gateway did before? `mcp.append_resource_path_to_backend` in 1.2.0 is the
worked example - absent from the 1.1.0 template, Go default `false`, and the
gateway used to append `/mcp`.

**The effective default lives in `pkg/config/config.go`, not in the template.**
The template is documentation; a value changing there alone changes nothing for
anyone. Check the struct defaults before writing `was:` and `default:`, or you
will record a behaviour change that never happened - 1.1.0's log `format` keys
read `json -> text` in the template while Go had said `"text"` all along.

The two are *supposed* to agree: the template must carry the Go default
verbatim, and the `changing-gateway-config` skill makes that a step. They can
still drift, and a drifted template is what produces a phantom entry, so verify
rather than trust. `analytics.enabled` is drifted today - `true` in the
template, `false` in `config.go`, because the template followed the shipped
`config.toml` instead of the default.

### Detail carries no version numbers

`release:` and `previous:` already say which upgrade an entry describes, and
the renderer prints them. Repeating a version inside `detail` breaks the moment
entries are concatenated: a combined 1.0.0 -> 2026.10.0 report then reads as a
tour of intermediate releases the operator is jumping straight past.

Write it so it stays true at any distance. "The code default was already text
beforehand" rather than "before 1.1.0"; "an artifact whose upstream is the bare
base URL" rather than "a 1.1.0 artifact".

`action` may still name a version where it identifies *which* resources are
affected - "any MCP API created before 1.2.0" is a filter the operator applies
to their own estate, not narration.

### What a leftover key does

Nothing, almost everywhere. The config loader does not set `ErrorUnused`, so an
unknown key is read and discarded. The exceptions are `controller.health`,
`controller.health.database` and `router.health`, which `checkHealthKeys`
rejects outright - a misspelled `allowed_clients` would otherwise leave a health
endpoint open to every client.

That makes a `removed` entry the quiet kind of breakage: the key sits in the
operator's file looking active and is never read. Say what the value used to do,
so they can tell whether they need the replacement.

## Schema

**`template.yaml` beside this file is the shape** - every heading, every
field, one worked entry each. It is in no release chain and the checks skip it;
copy from it rather than reconstructing an entry by hand. What follows is why
the shape is what it is.


Every file carries a `version` and puts everything else under `spec`, so a later
change to the shape can be made by adding `v2` beside `v1` rather than by
rewriting files an operator already reads. `version` is the schema's version,
not the gateway's - `spec.release` is the gateway release.

Within `spec.changes`, entries are grouped by **what kind of change each is**.
The section is the classification - an entry does not carry a `class` field, it
sits under one. That is the whole shape:

```yaml
version: v1
spec:
  release: "1.2.0"
  previous: "1.1.0"

  changes:

    # Keys that did not exist before.
    added:

      # Upgrade without acting and the gateway behaves differently.
      breaking:
        - keys:
            - key: mcp.append_resource_path_to_backend
              type: boolean
              default: false
          action: |
            set - true keeps pre-1.2.0 routing for MCP APIs.

              [mcp]
              append_resource_path_to_backend = true

            Helm: gateway.config.mcp.append_resource_path_to_backend
          detail: >
            Below 1.2.0 the gateway appended the resource path to the MCP
            backend upstream.

      # A gateway that does nothing behaves exactly as before.
      compatible:
        - keys:
            - key: router.http_listener.allow_path_case_variants
              type: boolean
              default: false
          action: >
            none - false is the existing behaviour.

    # Keys that existed and are gone. Nothing replaces them.
    removed:
      breaking:
        - keys:
            - key: analytics.grpc_event_server.server_port
          action: |
            delete - collector.server listens on a Unix socket instead.

            Drop server_port from [analytics.grpc_event_server].
```

### `action` is one field

`action` is the whole answer for an operator: the verb, a line or two of why,
and the block to paste. One field rather than three, because that is how it
gets read - nobody reads a `description` and then hunts for the `apply` that
belongs to it.

It **opens with one of four words**, the machine-readable half: a release
report groups by it, and `none` across a whole release is a fact an operator
can act on without reading a sentence. `check-config-changelog.sh` reads that
first word and rejects anything else.

| Verb | Means |
|---|---|
| `none` | no edit to their file is required, in any configuration |
| `set` | set or change a value - possibly only when a stated condition holds |
| `delete` | remove the key from their file |
| `rename` | move the key or section to its new name |

A verb must never under-state. An entry that is "nothing to do *unless* you
run SQL Server" is `set`, not `none`: being told `none` about something you
then have to do is the one failure that matters here, and the reverse costs a
sentence of reading.

After the verb, write formally: `action` and `detail` are printed word for word
in the upgrade report customers receive, so use full sentences, facts and
instructions, with no idioms, asides or opinions. The `changing-gateway-config`
skill has examples. Released files stay as they are. Indent a TOML
block two spaces so it reads as a block, and name the Helm route on one line
after it. A `delete` names what to remove rather than what to paste. Where the
verb says everything, the verb is the whole field.

The Helm line is not mechanical: the chart models only part of `config.toml`
under `gateway.config`, everything else goes through the `gateway.config_toml`
raw-TOML passthrough, and a key whose table the chart already emits cannot use
the passthrough at all (duplicate table). Check the chart's `values.yaml`
before writing it, and say plainly when a key cannot be set through the chart
at all.

`detail` stays separate: `action` is what to do, `detail` is why it matters,
and a `breaking` entry still requires one.

| Field | Is |
|---|---|
| `version` | the schema version of this file. `v1` is the only one. |
| `spec.release` | the release this file describes upgrading **into**. `next` until it is promoted. |
| `spec.previous` | the release it describes upgrading **from** - the previous entry in `../migration.yaml`. |
| `spec.changes` | the entries, nested change-then-cost as below. `{}` when the release changed no config. |

### Filing an entry: two questions

An entry is nested under two headings, and each has a single right answer:

```
changes:
  <what happened to the key>:    added | removed | renamed | retyped | redefaulted
    <what it costs>:             breaking | deprecated | compatible
      - keys: ...
```

Earlier versions had one flat list of seven sections, which tangled the two: a
key that was *added* could land in `added-optional`, `added-required` or
`behaviour-reversal` depending on a judgment, and a moved default in either
`default` or `behaviour-reversal`. There was no single question whose answer
picked the section. Now there are two, asked separately.

**Question 1 - what happened to the key?** A fact. Diff this release's
`config-template.toml` against the previous one and it answers itself.

| | |
|---|---|
| `added` | the key did not exist before |
| `removed` | it existed and is gone; nothing replaces it |
| `renamed` | it moved to a new name. Carries `renames`, not `keys` |
| `retyped` | it kept its name and changed shape. Carries `was_type` |
| `redefaulted` | it kept its name; the shipped default moved. Carries `was` |

A rename that also retypes is one `renamed` entry with a `was_type` on it, not
two entries.

**Question 2 - what does it cost?** Judged for an operator who does *nothing*
on upgrade, against the config they have *today*.

| | |
|---|---|
| `breaking` | upgrade without acting and the gateway behaves differently, or refuses to start. Requires a `detail`. |
| `deprecated` | the old name is still read and warns; it breaks in a later release. In practice this appears only under `renamed`. |
| `compatible` | a gateway that does nothing is unaffected. Most entries land here, and that is the point. |

If you are unsure between `breaking` and `compatible`, it is `breaking`: being
told nothing is needed, about something you then have to do, is the only
failure here that hurts, and the reverse costs a sentence of reading. Filing
real work under `compatible` is the one mistake no tooling can catch.

An operator looking for work searches for `breaking:`. It can appear under any
change, which is the cost of grouping by what happened first - in exchange,
everything about a rename, or about a moved default, sits in one place.

Three things that used to be separate headings are not any more, because they
were answers to the *other* question. "Startup fails until they set it" and
"the gateway silently behaves differently" are both `added` / `breaking` -
which kind of breakage belongs in `action` and `detail`, not in the shape of
the file. And `deprecated` is no longer a kind of change: it is `renamed` with
a compatibility shim behind it, which is the only thing that ever
distinguished it from a plain rename. `common/configcompat` is where the shims
live - `MigrateDestinationGuard` is the worked example.

### Naming the keys

**Every entry carries `keys`, a list, even when there is one key in it.** One
shape for every entry means a reader - and a renderer - never has to handle two,
and an entry that grows a second key is an added line rather than a restructure.
There is no bare `key:` directly under an entry.

**Every key carries its own `default` and `was`**, whether alone or in a list.
A grouped entry is a shared *explanation*, never a shared value: an operator
looking up `controller.server.tls.ciphers` needs to see that its default is
`""`, not a prose summary of the section it belongs to.

```yaml
    added:
      compatible:
        - keys:
            - key: controller.server.tls.enabled
              type: boolean
              default: false
            - key: controller.server.tls.port
              type: int
              default: 9093
            - key: controller.server.tls.ciphers
              type: string
              default: '""'
          action: >
            none - off by default, and no certificate is provisioned.
```

A rename uses neither, carrying `renames` - a list of `from`/`to` pairs:

```yaml
    renamed:
      deprecated:
        - renames:
            - from: controller.http_client.ssrf.preset
              to: controller.http_client.destination_guard.preset
          action: |
            rename - each key keeps its name and value.

            Helm: the same section, renamed, under gateway.config_toml.
```

Both halves are named because both are checked: `from` had to exist before and
be gone now, `to` has to exist now. A rename written as prose passes no check,
and its new keys read as undeclared additions.

`from`/`to` rather than `was`/`now` on purpose. `was` already means "the
previous default" on every other entry, and one field name cannot mean two
things - the check that extracts key names has to know, without guessing,
whether a `was:` is a key or a value.

### Fields

| Field | Where | Meaning |
|---|---|---|
| `keys` / `renames` | entry | what moved. `keys` is always a list, even of one |
| `type` | key | the shape to write: `boolean`, `int`, `float`, `string`, `duration`, `list`, `map` |
| `default` | key | the effective default after this release |
| `was` | key | the previous default. Only where it changed |
| `was_type` | key | the previous shape. Only where it changed - see Retypes |
| `action` | entry | the verb, why, and the block to paste - one field |
| `detail` | entry | why, and what changes if they do nothing. No version numbers - see below |

Everything derivable is left out. There is no `class` field - the section is
the class. `change` survives only where a section covers two verbs, and
`required: false` is never written because it is the default.

### Retypes

A key whose *shape* changes is breaking even when it keeps its name, its
meaning and its default, because the value already in the operator's file stops
parsing. Declare both ends:

```yaml
    renamed:
      breaking:
        - type: duration
          was_type: int
          renames:
            - from: auth.session_timeout_ms
              to: auth.session_ttl
          action: >
            rename - update your config and deployment manifests before
            deploying.
```

That renders as `(renamed & retyped)` with a `Type: int → duration` line.
A retype goes under `renamed` when the name moved too, and under `retyped`
when it did not. Its cost is `breaking` unless every value that parsed before
still parses - a widening that absorbs the old spelling can be `compatible`,
a narrowing never is.

A `type` with no `was_type` is just an annotation, and most entries carry one.
It is inferred from the default when absent, so an entry that omits it still
renders a type; declaring it is what makes a *change* of type expressible.

### The rest

| Field | When | Meaning |
|---|---|---|
| `default` | `added`, `default` | the effective default after this release |
| `was` | `default` | the previous default |
| `required` | `added` | startup fails if unset |
| `shim` | `renamed` | the old name is still read; renders as a deprecation, not a break |
| `type` | any | the shape to write: `boolean`, `int`, `float`, `string`, `duration`, `list`, `map` |
| `was_type` | a retype | the previous shape. Set it only when it changed |
| `action` | always | what the operator does. `none` is a real answer |
| `detail` | required on `breaking` | why, and what changes if they do nothing |

## What is checked

No code lives here - the changelog is data, and the tooling for it is in
`../scripts/`. One shell script enforces the two rules that matter, and it is
the same one CI runs, so a developer can run it locally before pushing:

```
bash gateway/migrations/scripts/check-config-changelog.sh origin/main
```

| Rule | Where |
|---|---|
| a key added, removed or re-defaulted in `config-template.toml` appears in `next.yaml` | `check-config-changelog.sh`, run by the `migration-config-changelog` job of **Platform Tests**, on every PR touching the config surface |
| a released changelog is never edited | same script, same workflow |
| one file per release, and `next.yaml` always present | `TestConfigChangelogMatchesTheChain` in `gateway-controller/pkg/storage` - the chain test, which reads this directory from the other side |

The first rule is the one that matters: a key cannot move without an entry
explaining it to the operator.

There is no recorded surface to keep in sync. The PR's base ref *is* the
baseline - git already knows what the template looked like before the change,
so the check diffs the two and requires every moved key to be declared. That
removes the whole class of "re-record the baseline to make the check pass",
which is the usual way a check like this gets silently disabled.

### What the check cannot do for you

It knows a key moved, and it knows the `action` opens with a real verb. It
does not know whether you judged the cost right - `compatible` means "read no
further", and filing real work under it is the one failure no tooling
catches. What happened to the key it could in principle check; what it costs
an operator it cannot. The `changing-gateway-config` skill is what gets that right.

## At release time

**Gateway Migrations Promote** runs both promotions in one job, because both
registries are keyed by `migration.yaml`:

```
make -C gateway config-changelog-promote VERSION=2026.11.0
```

That stamps `next.yaml` as `2026.11.0.yaml`, gives it a release header, appends
the release to `migration.yaml` if the migrations promote has not already, and leaves
a fresh `next.yaml` whose `previous:` is the release just cut.

Like the schema steps, a release that changed no config still gets a file -
`next.yaml` with `changes: {}`, promoted as it stands. "Nothing changed" is a
fact an operator wants stated, and a missing file cannot be told apart from one
nobody wrote.

## Adding a change

Three things, same PR:

1. The field in `gateway/gateway-controller/pkg/config/config.go`, with its
   `// migrate:<version>` note.
2. The default in `gateway/configs/config-template.toml`, with a description of
   at most five lines.
3. The entry here in `next.yaml`, with a `type` and `default` on every key.

The full procedure, including what the default must be and where the
description goes, is in the `changing-gateway-config` skill.
