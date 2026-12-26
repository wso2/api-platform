---
paths:
  - "tests/framework/**"
---

# Rule: Framework Tests

Every change under `tests/framework/`: feature files, step definitions, suite and block files (`suites/*/*-suite.yaml`, `suites/it/blocks/*.yaml`), overlays and scenario lists (`scenarios/on-prem/*.yaml`, `scenarios/cloud/*.yaml`). **The full rules are in `tests/framework/CLAUDE.md`.** Invoke the `write-framework-tests` skill to write a test. This file states what a change must never break.

1. **Every product test starts from a scenario list.** A product scenario automates an entry in `scenarios/on-prem/<CODE>.yaml` (for `suites/it`, `suites/ui`) or `scenarios/cloud/<CODE>.yaml` (for `suites/cloud`). A missing entry is added in the same change with the next free ID for its prefix. Never reuse or renumber a merged ID. Update the entry's status and `refs` in the same change. A framework-support feature takes no entry and carries one exclusion tag instead (`@setup`, `@infra`, `@framework` or `@migration`).
2. **Right suite, file and block.** On-prem API behaviour goes in `suites/it`, portal journeys in `suites/ui`, cloud-only behaviour in `suites/cloud`. Add the scenario to the feature file that owns the behaviour and the feature to an existing runner, or else a runner to an existing block. A new block, block file or overlay is the last resort, with the reason in a comment above it.
3. **Clean up everything a test creates.** Register each resource with the cleanup registry as it's created, as the actor that created it. A resource a browser click creates is registered under its generated name *before* the click, with a deleter that treats 404 as deleted. A cleanup failure in the log is a leak, never noise.
4. **Assert exactly what the entry expects.** Never widen an assertion (`401 || 403`) or assert current behaviour in place of expected behaviour without the feature owner's decision. Pair every negative assertion with a positive control. A scenario the product doesn't pass yet is tagged `@known-issue` with its issue in the list entry, and its runner excludes `~@known-issue`.
5. **Never harm shared cloud resources.** Create only what the scenario owns, restore any shared setting it writes (e.g. the org's gateway configuration), and never delete what the run didn't create.
6. **No deferring.** A missing cleanup registration, a missing list entry or a known product failure is never resolved with a `TODO`, an untagged skip or a looser assertion.
