---
paths:
  - "portals/api-portal/**/*.js"
---

# Rule: JavaScript (Express/Passport) Authentication and Authorization

`portals/api-portal` (formerly `developer-portal`): auth middleware, Passport strategies, JWT verification (`jose`), sessions (`express-session`, `src/db/sessionStoreConfig`), route protection, and tenant-scoped DAO queries (`src/dao`, `src/db/driver`). Each rule pairs with the `GO-AUTH-*` rule in `authentication_authorization.md` of the same class. IDs are cited from code; keep them stable.

**JS-AUTH-001 Fail closed (Critical; GO-AUTH-001).** Every failure branch `return`s: `return res.status(401)...`, `return done(null, false)`, `return done(err)`. A missing `return` in async or callback code falls through to `next()`.

**JS-AUTH-002 Asymmetric JWT only (Critical; GO-AUTH-002).** `jwtVerify` always passes an asymmetric `algorithms` allowlist (`RS256/384/512`, `PS256`, `EdDSA`, never `HS*` or `none`) plus `issuer` and `audience`.

**JS-AUTH-003 No raw credentials in logs (Medium; GO-AUTH-003).** Never send a token, password, session ID or secret to Winston, whose output may be forwarded to external sinks. Mask tokens to a prefix/suffix and redact passwords entirely.

**JS-AUTH-004 Structural route protection (High; GO-AUTH-004).** Protect routes with router groups (`protectedRouter.use(authMiddleware)`), never `req.url`/`req.path` `startsWith` checks, which encoded traversal bypasses. Don't decode `req.path` a second time.

**JS-AUTH-005 Tenant isolation (Critical; GO-AUTH-005).** Every tenant-scoped query keys on the organization/portal from the verified session (`req.user`, org context), never `req.query`, `req.body` or `req.params`. A missing org is a 403. A zero-row result is a 404.

**JS-AUTH-006 Normalize HTTP methods (High; GO-AUTH-006).** `.toUpperCase()` a user-supplied method (spec keys, policy configs, exception lists) at ingestion and validate it against the standard set. Express's `req.method` is already uppercase, so compare against `'OPTIONS'`, never `'options'`.

**JS-AUTH-007 Deny-by-default on admin/internal routes (Critical; GO-AUTH-007).** Each privileged route adds a per-operation scope or role check (a `requireScope('...')` middleware factory) on top of authentication. Return a generic 403 that doesn't name the scope.

**JS-AUTH-008 Parameterized SQL (Critical; GO-AUTH-008).** DAOs write SQL once with `?` placeholders through `src/db/driver` (dialect rebinding in `src/db/rebind.js`), with every value bound and never template-interpolated. Identifiers (sort column, table) resolve through an allowlist.

**JS-AUTH-009 Revoke on security-state change (High; GO-AUTH-009).** Logout, lock, password reset, role change and user/org deletion destroy that identity's sessions in the store and invalidate outstanding JWTs (e.g. an atomic DB-side `token_version` bump checked by auth middleware), in the same transaction as the state change.

**JS-AUTH-010 Redirect allowlisting (Medium; GO-AUTH-010).** A `res.redirect()` target from request input is either a relative path (`/…`, not `//…`) or an `https` URL whose parsed `host` is on an allowlist, with no userinfo. Otherwise fall back to `/` without echoing the value.

**JS-AUTH-011 No deferral comments (Critical; GO-AUTH-019).** See `no-deferral-comments.md`.
