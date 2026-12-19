# Rule: Feature Docs Stay in Sync with Code

Applies to every `kb/**/*.md` whose frontmatter has a `sources:` list (Open Knowledge Format). Such a doc is the living description of a feature, and a change to a listed path updates the doc in the same PR. No `kb/` directory exists yet. Until one does, directive 1 is a no-op.

1. **Check before editing** a Go, SQL, YAML or config file: `grep -rl "resource: /<parent-dir>" kb`. If a doc lists the file, update whatever the change invalidates in its Use cases, Decisions, Scope, Current limitations and Entry points sections.
2. **New surface goes in `sources:`** and Entry points, unless a directory entry already covers it. Shared files, tests and generated code are not added.
3. **Decisions and limitations are rows.** A product decision becomes a Decisions row citing the PR. A fixed limitation's row is deleted. No stale rows.
4. **`verified[].at` means verified.** Bump it only after actually comparing the doc with the code. If a change doesn't affect the doc, say so in the PR description.
