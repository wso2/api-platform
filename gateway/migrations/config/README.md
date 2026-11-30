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
  config/1.1.0.yaml        one file per release, keyed by ../../RELEASES
  config/1.2.0.yaml
  config/2026.10.0.yaml
  config/next.yaml         the release being built; promoted on release
```

`config/` is keyed by `gateway/RELEASES`, the same list the schema steps in
`gateway/migrations/` are keyed by - one place, one order, because release tags
cannot be sorted (`1.2.0` against `1.10.0` needs semver, a date tag does not
order against semver at all). A release appears in `RELEASES` if it changed
either registry, so a release may have a changelog here and no migrations
directory, or the reverse.

The first entry in `RELEASES` is the baseline. Nothing upgrades to it, so it has
no changelog, exactly as it has no migrations directory.

`next.yaml` is not a release and is not in `RELEASES`. It is the accumulating
entry for the release being built, the same role `storage/next/` plays for
the schema.

## Who this is written for

**An operator whose `config.toml` is the previous release's
`config-template.toml`.** Every entry answers one question for them: *given my
file, what changes when I upgrade?*

That premise decides the classification, so get it right before picking a
section:

- **A key their file carries is pinned.** The shipped default can move
  underneath it and their gateway goes on doing exactly what it did. That is a
  `default` entry - advisory, "the recommended value is now X" - never a
  behaviour change, however alarming the diff looks.
- **A key their file does not carry is inherited.** They silently take whatever
  the Go default is. If that default encodes new behaviour, *this* is the
  `behaviour-reversal`.

So the test for `behaviour-reversal` is mechanical: was the key absent from the
previous release's template, and does its Go default differ from what the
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

A changelog groups its entries by **what kind of change each is**. The section
is the classification - an entry does not carry a `class` field, it sits under
one. That is the whole shape:

```yaml
release: "1.2.0"
previous: "1.1.0"

changes:

  # Changes what a running gateway does. Decide before upgrading.
  behaviour-reversal:
    - key: mcp.append_resource_path_to_backend
      change: added
      type: boolean
      default: false
      action: Set it to true to keep pre-1.2.0 routing for MCP APIs.
      detail: >
        Below 1.2.0 the gateway appended the resource path to the MCP
        backend upstream.

  # Delete these. Nothing replaces them.
  removed:
    - key: analytics.grpc_event_server.server_port
      action: Drop it. collector.server listens on a Unix socket.

  # New. Every default is what the gateway already did.
  added-optional:
    - key: router.http_listener.allow_path_case_variants
      type: boolean
      default: false
      action: None. False is the existing behaviour.
```

### The seven sections

In the order they are read, and the order they appear in the file. The order is
declared once, in the table below, and the file follows it.

| Section | Costs the operator | Rendered under |
|---|---|---|
| `behaviour-reversal` | a decision; the gateway behaves differently on upgrade. Only possible for a key absent from the previous template | Breaking Changes |
| `added-required` | a decision; startup fails until they make it | Breaking Changes |
| `removed` | delete the key, nothing replaces it. A leftover does not stop the gateway - see below | Breaking Changes |
| `renamed` | rename it; the old name is **not** read | Breaking Changes |
| `deprecated` | rename it eventually; the old name still works and warns | Deprecations |
| `added-optional` | nothing - the default is what the gateway already did | New Options |
| `default` | nothing - their file pins the old value; the shipped default moved | New Options |

`added-optional` and `default` are the two that mean "read no further". Putting
a behaviour change in either is the one failure this registry cannot catch for
you. Everything else it checks.

The difference between `renamed` and `deprecated` is whether a compatibility
shim reads the old name. With one, the operator has until the shim is removed;
without one, their gateway cannot read its own config. `common/configcompat` is
where the shims live - `MigrateDestinationGuard` is the worked example.

### Naming the keys

`key` names one. `keys` is a list of them, for siblings that share an action -
a whole new section added at once.

**Every key carries its own `default` and `was`**, whether alone or in a list.
A grouped entry is a shared *explanation*, never a shared value: an operator
looking up `controller.server.tls.ciphers` needs to see that its default is
`""`, not a prose summary of the section it belongs to.

```yaml
  added-optional:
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
        None. Off by default and no certificate is provisioned.
```

A rename uses neither, carrying `renames` - a list of `from`/`to` pairs:

```yaml
  deprecated:
    - renames:
        - from: controller.http_client.ssrf.preset
          to: controller.http_client.destination_guard.preset
      action: Rename the section. Each key keeps its name and value.
```

Both halves are named because both are checked: `from` had to exist before and
be gone now, `to` has to exist now. A rename written as prose passes no check,
and its new keys read as undeclared additions.

`from`/`to` rather than `was`/`now` on purpose. `was` already means "the
previous default" on every other entry, and one field name cannot mean two
things - the check that extracts key names has to know, without guessing,
whether a `was:` is a key or a value.

### Fields

Field names are the same on a `keys:` item as on a bare entry.

| Field | Where | Meaning |
|---|---|---|
| `key` / `keys` / `renames` | entry | what moved |
| `type` | key | the shape to write: `boolean`, `int`, `float`, `string`, `duration`, `list`, `map` |
| `default` | key | the effective default after this release |
| `was` | key | the previous default. Only where it changed |
| `was_type` | key | the previous shape. Only where it changed - see Retypes |
| `change` | entry, `behaviour-reversal` only | `added` or `default` - the one case the section cannot imply |
| `required` | entry | only written when `true`; `added-required` implies it |
| `action` | entry | what the operator does. `None.` is a real answer |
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
    - type: duration
      was_type: int
      renames:
        - from: auth.session_timeout_ms
          to: auth.session_ttl
      action: Update your config and deployment manifests before deploying.
```

That renders as `(renamed & retyped)` with a `Type: int → duration` line.
A retype belongs in `renamed`/`deprecated` when the name moved too, and in
`behaviour-reversal` when it did not. Never in `added-optional` or `default` -
there is no shape of this change that costs the operator nothing.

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
| `detail` | `default`, `behaviour-reversal` | why, and what changes if they do nothing |

## What is checked

No code lives here - the changelog is data, and the tooling for it is in
`../scripts/`. One shell script enforces the two rules that matter, and it is
the same one CI runs, so a developer can run it locally before pushing:

```
bash gateway/migrations/scripts/check-config-changelog.sh origin/main
```

| Rule | Where |
|---|---|
| a key added, removed or re-defaulted in `config-template.toml` appears in `next.yaml` | `check-config-changelog.sh`, run by the `config-changelog` job of **Gateway Migrations Check**, on every PR touching the config surface |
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

It knows a key moved. It does not know whether you put it in the right section,
and that is the entire judgement: `added-optional` and `default` mean "read no
further", and filing a behaviour change under either is the one failure no
tooling catches. The `changing-gateway-config` skill is what gets that right.

## At release time

**Gateway Migrations Promote** runs both promotions in one job, because both
registries are keyed by `RELEASES`:

```
make -C gateway config-changelog-promote VERSION=2026.11.0
```

That stamps `next.yaml` as `2026.11.0.yaml`, gives it a release header, appends
the release to `RELEASES` if the migrations promote has not already, and leaves
a fresh `next.yaml` whose `previous:` is the release just cut.

Unlike the schema steps, a release that changed no config still gets a file -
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
