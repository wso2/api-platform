# Rule: No Deferring a Violation Behind a Comment

Applies to every rule in `.claude/rules/` (it replaces the per-file "no deferring" directive; GO-AUTH-019 and JS-AUTH-011 point here).

A `TODO`/`FIXME`-style comment (or `-- TODO` in SQL, `<!-- TODO -->` in docs) next to code that breaks a rule is not a fix: it changes nothing at runtime and never satisfies the rule. Fix it before merging. If it genuinely cannot be fixed in this change:

- file a tracked issue with an owner and a deadline, and state it in the PR description, not only inline;
- for an auth, access-control or other security gap, make the path deny-by-default / fail-closed in the meantime, never open "for now".

A violation that already exists in a shipped DB table is the one exemption: record it under `db-schema-changes.md` Directive 2 (`LEGACY-ACCEPTED`).
