---
paths:
  - "**/*.go"
  - "**/config*.toml"
---

# Go Authentication and Authorization Rules

Authentication, authorization, token verification and tenant isolation in every Go service. IDs are cited from code; keep them stable.

**GO-AUTH-001 Fail closed (Critical).** Every auth-failure branch writes the response and `return`s. Never log the error and fall through to `next.ServeHTTP`.

**GO-AUTH-002 Asymmetric JWT only (Critical).** Restrict signing methods to an explicit asymmetric allowlist (RSA, RSA-PSS, ECDSA, EdDSA), e.g. `jwt.WithValidMethods(...)` or a `switch t.Method.(type)` in the key func. Reject `HS*` and `none`. Never trust the token header's `alg`.

**GO-AUTH-003 No raw credentials in logs (Medium).** Never log a token, Authorization header, password or secret. Mask to a 4-char prefix/suffix (`[MASKED]` if ≤8 chars) when correlation is needed.

**GO-AUTH-004 Structural public/protected routing (High).** Decide public vs protected by router scoping (Go 1.22+ `ServeMux` patterns, sub-muxes wrapped in auth middleware), never `strings.HasPrefix(r.URL.Path, ...)`, which `//`, `/../` and encoded paths bypass.

**GO-AUTH-005 Tenant isolation (Critical).** Every tenant-scoped query or mutation uses the organization/tenant ID from verified claims in the request context, never from the body, query or path. A missing context org is a 403.

**GO-AUTH-006 Normalize HTTP methods (High).** `strings.ToUpper` a user-supplied method (CRD field, OpenAPI spec, policy exception list) once at extraction, before any comparison, map key, route name or Envoy `Exact` matcher.

**GO-AUTH-007 Deny-by-default on admin/system/internal APIs (Critical).** Each privileged handler checks the specific scope or role it needs. A valid token or network placement is not authorization. A rejection is a generic 403 that doesn't name the scope.

**GO-AUTH-008 Parameterized SQL (Critical).** Bind every request-derived value (`?`, `sqlx.Named`, `sqlx.In`). Identifiers such as `ORDER BY` columns are resolved through an allowlist map and are never interpolated. Admin-only handlers are no exception.

**GO-AUTH-009 Revoke on security-state change (High).** Logout, lock, password reset, role change and user/org deletion revoke existing tokens and sessions in the same operation, e.g. bump `token_version` atomically with the state change and have auth middleware check it on every request. Role and status values come from a closed allowlist. The operation itself needs its GO-AUTH-007 scope.

**GO-AUTH-010 Redirect allowlisting (Medium).** Request-derived redirect targets (`returnTo`, `redirect_uri`, logout) are validated by parsed-URL exact-host match against an allowlist, with `https` only and no userinfo. Never use a substring or prefix check. On rejection, fall back to a safe default without echoing the value.

**GO-AUTH-011 Fail-closed startup validation (Critical).** Validate the *effective* auth configuration in one `ValidateAuthConfig`, e.g. basic auth enabled with zero users, or no method enabled, refuses to start (`log.Fatalf`). Only an explicit, off-by-default `Disable` opts out. Nothing falls back to passthrough-as-authenticated.

**GO-AUTH-012 Enforce `aud` and `iss` (High).** Every JWT verification passes `jwt.WithAudience` and `jwt.WithIssuer`. IDP auth with an empty expected audience fails startup (in the same `ValidateAuthConfig`).

**GO-AUTH-013 Real auth on admin/debug/metrics endpoints (Critical).** Config dumps and runtime state sit behind the same auth and scope checks as the management API. An IP allowlist is defense-in-depth only, defaults to loopback, and never ships `["*"]` without an explicit off-by-default opt-in.

**GO-AUTH-014 No shipped credentials (Critical).** Packaged config never contains a working username/password. Either ship zero users (GO-AUTH-011 then forces configuration) or generate a random password on first boot: persist only its bcrypt hash (`0o600`), print the plaintext once, and reload the hash into `cfg.Users` on every later boot.

**GO-AUTH-015 Invariants at the service layer (High).** A cross-cutting invariant (e.g. immutable/maintenance mode) is enforced in the service or data method every entry point funnels through, not only in middleware on one router. Event handlers and admin servers call services directly.

**GO-AUTH-016 Verify peer-asserted identity (Medium).** Compare a value the peer asserts about itself (e.g. an `ack`'s `gateway_id`) with local configuration. On mismatch, degrade or close that connection and let the backoff loop decide. Never `os.Exit` or `log.Fatalf` on a remote value.

**GO-AUTH-017 Structural route identity for security gates (High).** Whether auth applies is decided by matching the registered router/policy configuration, never by a heuristic such as "POST and path contains `mcp`". A request in a protected namespace that can't be parsed into the expected shape is denied, not passed through.

**GO-AUTH-018 Fail closed on file/socket permissions (High).** A too-permissive key file or privileged socket fails the operation. Only a narrow, off-by-default dev opt-out may skip this. Set restrictive modes at creation (narrowed umask around bind, or a `0o700` parent dir), not by a later `chmod` (TOCTOU).

**GO-AUTH-019 No deferral comments (Critical).** See `no-deferral-comments.md`. For an auth gap that can't be fixed now you need all three: an owner, a deadline and fail-closed behaviour in the meantime.

**GO-AUTH-020 Named, service-layer ownership overrides (High).** Most resources are organization-scoped (GO-AUTH-005 alone governs them). A few are also *creator-scoped*, with API keys (`api_keys.created_by`, `canManageAPIKey` in `platform-api/internal/service`) the canonical case. A `created_by` column alone is usually just audit data. Cross-user administration of a creator-scoped resource needs:
- an override scope named for that one resource type (`ap:api_key:all:manage`), never a catch-all like `ap:admin`. It's resolved from verified claims at the handler, passed down explicitly, and checked by one shared service-layer predicate.
- no implicit signals: an empty caller ID or "came from an internal path" must never mean elevated. An unknown caller fails closed, and a repository refuses to list org-wide unless that is explicitly requested.
- only rows within the caller's own organization.
- no wildcard scopes: `ScopeEnforcer` (`platform-api/internal/middleware/authorization.go`) matches exact strings, and `*` is rejected when the role-scope map is validated (`role_scope_map.go`). Every scope is declared in the OpenAPI spec and granted by name.
- events carry the actor's ID, not their scopes. A downstream `created_by` re-check is gated behind an explicit `TrustedOrigin`-style flag set only by the event path (e.g. `RevokeExternalAPIKeyFromEvent`), never deleted outright.

```go
func canManageAPIKey(createdBy, callerUserID string, keyAdmin bool) bool {
    if keyAdmin { return true }                            // holds ap:api_key:all:manage
    return callerUserID != "" && createdBy == callerUserID // "" never matches
}
```

**GO-AUTH-021 Machine-credential endpoints are scoped to the token's org and gateway (Critical).** `/api/internal/v1/*` and the gateway WebSocket authenticate a gateway registration token that resolves to one org and one gateway, and anyone can register a gateway in their own org. A path/query/body ID may only *select within* that scope.
- Never discard the resolved identity (`_, _, ok := h.authenticateRequest(...)` followed by a lookup by path ID is cross-tenant BOLA).
- Every query filters `organization_uuid = ?` from the token, in the repository. A child table without an org column `JOIN`s `artifacts` and filters `artifacts.organization_uuid`. A `ListByArtifact(artifactUUID)`-shaped method is not callable from these paths.
- Artifact-bound data (deployment content, API keys, subscriptions, secrets) also requires a `deployment_status` row for *this* gateway (`GetCurrentByGateway`, `ListByGatewayAndKind`, `IsAPIDeployedOnGateway`). Org-wide reference data (plans, artifact existence) may stop at the org.
- Enforce both predicates *before* decrypting secrets, never by filtering afterwards.
- Unguessable IDs are not a control. "Not yours" and "not found" return the same 404.
- Test with two orgs, each with a gateway: A requesting B's resource gets 404, and A requesting its own succeeds (positive control). Add a second gateway in the same org requesting an artifact not deployed on it.

```sql
SELECT c.* FROM artifact_credentials c
  INNER JOIN artifacts a ON a.uuid = c.artifact_uuid
  WHERE c.artifact_uuid = ? AND a.organization_uuid = ?
```
