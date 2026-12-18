---
paths:
  - "**/go.mod"
  - "**/go.sum"
  - "go.work"
---

# Rule: Go Dependency Additions and Updates

Adding a module to any `go.mod` or bumping one. CI's `.github/workflows/dependency-validation.yml` (the `wso2/engineering-governance` approved registry) is the minimum bar, not the ceiling.

1. **Latest, maintained version.** Use the latest tag (`go list -m -versions <module>`). Reject archived modules or ones with no release in ~12 months, unless no alternative exists (say why in the PR). An older pin needs a comment on its `require` line giving the reason. A `replace` pointing at a fork or branch needs a comment and a tracking issue.
2. **Zero known vulnerabilities.** Run `govulncheck ./...` after any add or bump, and check `osv.dev` for very recent disclosures. Take the fixed version, never a vulnerable one "temporarily".
3. **Apache-2.0-compatible license**, verified from the actual `LICENSE` via `go-licenses check ./... --disallowed_types=forbidden,restricted`. Allowed: Apache-2.0, MIT, BSD-2/3-Clause, ISC, MPL-2.0 (file-level use only), Unlicense, 0BSD. Needs legal sign-off: GPL, AGPL, LGPL, SSPL, CC-BY-NC, no license.
4. **Transitive modules get the same bar.** Diff `go mod graph` / `go list -m all` before and after. A `govulncheck` or `go-licenses` finding may come from a transitive module. Flag an unavoidable one in the PR.
5. **Bumps get the same scrutiny.** Read the changelog for security fixes, new dependencies and license changes. Bump one module at a time (`go get <module>@<version>`, never `go get -u ./...`), then re-run `go mod tidy`, `govulncheck`, `go-licenses` and the tests.
