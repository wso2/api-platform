---
paths:
  - "**/package.json"
  - "**/package-lock.json"
---

# Rule: JavaScript/npm Dependency Additions and Updates

Adding or bumping a package in any portal (`portals/api-portal`, `portals/ai-workspace`, `portals/api-control-plane`, `portals/cloud-plugins`). The same bar as `dependency-management.md`, using npm tooling.

1. **Latest, maintained version.** Check `npm view <pkg> version` and `npm view <pkg> deprecated`. Use the `latest` dist-tag. Reject deprecated packages and ones with no release in 2+ years, unless no alternative exists (say why in the PR). No `next`/`beta`/`rc`/`alpha` in production dependencies without justification.
2. **Zero known vulnerabilities.** After any change run `npm audit --omit=dev` and `npm audit`: no new high or critical findings, and judge reachability for moderate or low ones. Never run `npm audit fix --force` reflexively (it can jump a major version). Cross-check `osv.dev`.
3. **Apache-2.0-compatible license.** `npx license-checker --production --failOn 'GPL;AGPL-3.0;LGPL;SSPL;CC-BY-NC'` over the full installed tree. Allowed: Apache-2.0, MIT, BSD-2/3-Clause, ISC, 0BSD, CC0-1.0, Unlicense, MPL-2.0 (file-level use only). Needs legal sign-off: GPL, AGPL, LGPL, SSPL, CC-BY-NC, WTFPL, no license.
4. **Transitive packages get the same bar.** Review `npm ls <pkg> --all` or the lockfile diff. Flag an unavoidable failure in the PR.
5. **Lockfile and bumps.** Always commit `package-lock.json`. Never `--no-save` and never hand-edit it. Read the changelog first and bump one package at a time, never a blanket `npm update`. A semver-major bump needs its migration guide read and the full test suite run.
