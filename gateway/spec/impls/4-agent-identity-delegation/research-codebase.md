# Agent Identity & Delegation — codebase research

Snapshot: `api-platform` @ e44ea7e11, `gateway-controllers` @ 390c93eb. Read-only survey, 2026-12-10.
Paths are repo-root-relative, prefixed with the repo directory name. Everything cited was read; anything not read is marked **UNVERIFIED**.

---

## 0. Most load-bearing findings (and contradictions with prior notes)

| # | Finding | Evidence | Impact on spec |
|---|---|---|---|
| F1 | `AuthContext` has no caller-type / actor / chain / tier field. Prior `auth_context.go.txt` copy is still byte-identical to today's struct (no drift since c80136c47). | `api-platform/sdk/core/policy/v1alpha2/auth_context.go:23-70` | New fields are an SDK change (all policy modules + Python bridge proto). |
| F2 | `context_header_writers.go` does **not** write AuthContext to upstream headers. It only mutates the *client-request snapshot* read by later policies; "NEVER translated into an Envoy header mutation". | `api-platform/sdk/core/policy/v1alpha2/context_header_writers.go:22-54` | No existing AuthContext→upstream header rail. Only jwt-auth `claimMappings` / `forwardToken` and backend-jwt reach the upstream. |
| F3 | `SharedContext.AgentID` already exists and means "the Agent *artifact* the API belongs to" (deployment annotation), and `Agent` is already an API kind (A2A proxy). | `api-platform/sdk/core/policy/v1alpha2/context.go:129-133`, `...:180-182`; `gateway-controllers/policies/basic-ratelimit/it/features/basic_ratelimit.feature:214-220` | Naming collision. Do not name caller fields `AgentID`; prefer `Caller*` / `Actor*`. |
| F4 | jwt-auth fills both `Properties` (flattened strings, nested objects JSON-encoded) and `TypedProperties` (deep-copied native values). opaque-token-auth fills **only** `Properties`. | `gateway-controllers/policies/jwt-auth/jwtauth.go:2831-2843,1849-1912,1992-2004`; `gateway-controllers/policies/opaque-token-auth/opaquetokenauth.go:427-441,757-769` | Today `act` arrives as `Properties["act"]="{\"sub\":...}"` (both) and `TypedProperties["act"]=map` (jwt only). Opaque must read `result.raw`. |
| F5 | jwt-auth verdict cache is keyed on hash(config fingerprint ‖ token) — **not** per API — and caches claims, scopes and `applicationID` because a cache hit no longer knows the matched key manager. | `gateway-controllers/policies/jwt-auth/jwtauth.go:195-234,495-554,2410-2440,2684-2706` | Caller classification / tier derived from the matched key manager must be computed on miss and stored in `cachedVerdict` (same pattern as `applicationID`). Per-KM config is already folded into the fingerprint via `keyManagersConfigDigest`. |
| F6 | jwt-auth JWKS fetch and opaque introspection **do not use** the engine's shared hardened HTTP client (`sdkutils.SharedHTTPClient()`, with optional SSRF destination guard and `max_response_bytes`). Both build their own `http.Client`, read bodies with unbounded `io.ReadAll`, have no singleflight. jwt-auth retries with blocking `time.Sleep` on the request path. | `jwtauth.go:1098-1140,1169,1081`; `opaquetokenauth.go:376-392`; shared client: `api-platform/sdk/core/utils/httpclient.go:48-75`, `api-platform/gateway/gateway-runtime/policy-engine/cmd/policy-engine/main.go:183-206` | A new outbound call from a policy must not copy this pattern. Precedents to follow: `gateway-controllers/policies/oauth2-token-exchange/oauth2_token_exchange.go:1012-1018` (shared client + redirect guard), `gateway-controllers/policies/token-based-ratelimit/token_based_ratelimit.go:30,49` (singleflight). |
| F7 | mcp-auth reuses jwt-auth by **Go import** and calls `jwtauth.GetPolicy` on every authenticated MCP request; jwt-auth returns a process singleton, so JWKS + verdict caches are shared with jwt-auth routes. mcp-auth's systemParameters omit `cacheMaxSize`/`tokenCaching`/`tokenCacheTtl`/`negativeCacheTtl`, so jwt-auth defaults apply; `GetPolicy` with default `cacheMaxSize` will rebuild (flush) the shared cache if the operator set `jwtauth_v1.cachemaxsize` ≠ 100000 (inference from code). | `gateway-controllers/policies/mcp-auth/mcp-auth.go:40,953-1036`; `.../mcp-auth/go.mod:7` (pins jwt-auth v1.4.0; gateway build uses `@v1`, `api-platform/gateway/build.yaml:45-46,57-58`); `jwtauth.go:556-568,284-292,305-328`; `.../mcp-auth/policy-definition.yaml:161-315` | Agent fields added to jwt-auth flow to MCP "for free" but mcp-auth's own `keyManagers` schema must be updated in lock-step (it already drifted, see §4). |
| F8 | API-level params override system params with the same name (`mergeParams`), and jwt-auth / mcp-auth `parameters` have `additionalProperties: true`. No stripping of system-param names from API params found. → an API author could plausibly supply `keyManagers` (and any new per-IdP agent/tier rules) in API YAML. **UNVERIFIED end-to-end** (no test run). | `api-platform/gateway/gateway-runtime/policy-engine/internal/registry/registry.go:65-79,98-117`; `jwt-auth/policy-definition.yaml:8-13`; `mcp-auth/policy-definition.yaml:7-8`; controller validates only `parameters`: `api-platform/gateway/gateway-controller/pkg/config/policy_validator.go:572-595` | Trust-tier / agent-marker rules must be operator-only; spec must require the policy (or engine) to refuse/ignore them from API params. opaque-token-auth is `additionalProperties: false` (`opaque-token-auth/policy-definition.yaml:14`). |
| F9 | No runtime JSON-schema validation of resolved **systemParameters** found (gojsonschema only in controller `policy_validator.go`, applied to `parameters`). | grep result; `policy_validator.go:572-595` | New config.toml structures must be validated in Go (fail closed / log), not by schema. Answers prior NOTES Q8 (tentatively: not validated). |
| F10 | Current auth error bodies do not match `.claude/rules/error-handling.md` directive 4 (`{"error":"unauthorized","message":"Invalid or expired credentials."}`). jwt-auth: `{"error":"Unauthorized","message":"Authentication failed"}` + RFC 6750 challenge; 403 for scope/claims. | `jwtauth.go:2923-2976,2989-3016`; `api-platform/.claude/rules/error-handling.md:12` | Feature adds no new denials (by requirement), so no new bodies needed; a lookup-failure must not create a new distinguishable response. |
| F11 | Test infra: mock JWKS (`testbench:3001/token`) signs **string-only** `claim_*` claims; nested `act` needs the testbench OIDC provider `/mint` (arbitrary JSON). **No introspection mock exists**; opaque IT points `introspectionproviders` at the echo service (`testbench:3002`). `gateway/it` does not exist. | `api-platform/tests/framework/testbench/services/jwks/jwks.go:127-180`; `.../services/oidc/oidc.go:167-171,338-355`; `gateway-controllers/policies/opaque-token-auth/it/overlays/gateway.toml`; `.../services/echo/echo.go:35` | IT plan must add an introspection (and agent-lookup) mock to testbench. |
| F12 | Observability for free: analytics system policy exports the first authenticated `AuthContext` layer (sub, type, iss, credential, token id, aud, scopes, **Properties as JSON**, authorized), and the whole `SharedContext.Metadata` (unmasked). Traffic-log `$ctx:auth.*` set is fixed. | `api-platform/gateway/system-policies/analytics/analytics.go:37-51,620-680`; `api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/publishers/global_properties.go:207-230` | New caller fields need new analytics keys + new `auth.*` CEL vars, or they will only appear inside `auth.property['act']` as a JSON string. |

---

## 1. AuthContext today

### 1.1 Fields (`api-platform/sdk/core/policy/v1alpha2/auth_context.go`)

| Field | Line | Doc meaning |
|---|---|---|
| `Authenticated bool` | 25 | request authenticated |
| `Authorized bool` | 29 | set by authz policies (mcp-authz) |
| `AuthType string` | 34 | `jwt`, `basic`, `apikey`, `opaque`, `mcp/oauth`, `mcp/oauth+authz` |
| `Subject string` | 38 | principal (`sub`/username/key owner) |
| `Issuer string` | 41 | `iss` |
| `Audience []string` | 44 | `aud` |
| `Scopes map[string]bool` | 48 | granted scopes |
| `CredentialID string` | 52 | API-key app id / OAuth `client_id` |
| `Properties map[string]string` | 57 | extra claims, flattened (arrays/objects → JSON) |
| `TypedProperties map[string]interface{}` | 62 | extra claims, native types |
| `TokenId string` | 65 | e.g. `jti` |
| `Previous *AuthContext` | 69 | earlier auth layer |

Held at `SharedContext.AuthContext` (`context.go:203-205`), nil until an auth policy runs. Kernel creates `SharedContext` with empty `Metadata` and nil `AuthContext` (`api-platform/gateway/gateway-runtime/policy-engine/internal/kernel/execution_context.go:2028-2044`).

### 1.2 Writers

| Policy | Success | Failure | Fields set on success |
|---|---|---|---|
| jwt-auth | `gateway-controllers/policies/jwt-auth/jwtauth.go:2831-2843` | `:2931-2935` | all except `Authorized`; `Subject`=`sub` or `userIdClaim` (`:2821-2829`); `CredentialID`=`client_id` (`:2819`); `TokenId`=`jti` |
| opaque-token-auth | `.../opaque-token-auth/opaquetokenauth.go:427-441` | `:465-469` | no `TypedProperties`; `TokenId`=sha256(token) (`:438,660-664`); `CredentialID`=`client_id` |
| mcp-auth | delegates to jwt-auth, then mutates head `AuthType="mcp/oauth"` (`.../mcp-auth/mcp-auth.go:1031-1033`) | `:842-846` and `:1001-1005` (pushes a 2nd unauthenticated node on top of jwt-auth's) | as jwt-auth |
| mcp-authz | mutates head: `Authorized=true`, `AuthType` → `mcp/oauth+authz` (`.../mcp-authz/mcp-authz.go:685-688`) | — | — |
| api-key-auth | `.../api-key-auth/apikey.go:265-278` | `:288-292` | `Properties{ApplicationName,ApplicationID,operations}`, `TokenId` |
| basic-auth | `.../basic-auth/basicauth.go:153-159` | `:165-169` | `Subject`, `TokenId`=username |
| mtls-auth | `.../mtls-auth/mtlsauth.go:728-736` | `:811-815` | `Subject`, `Issuer`, `CredentialID`, `Properties` |
| aws-authentication | `.../aws-authentication/aws_authentication.go:617-625` | `:581-589` | outbound-credential layer |
| oauth2-generator | `.../oauth2-generator/oauth2_generator.go:1114-1120` | `:1081-1087` | outbound-credential layer |

### 1.3 Readers

| Reader | Where | Reads | Walks `Previous`? |
|---|---|---|---|
| analytics system policy | `api-platform/gateway/system-policies/analytics/analytics.go:632-680` (called `:745,973,1116`) | Subject, AuthType, Issuer, CredentialID, TokenId, Audience, Scopes, Properties(JSON), Authorized | yes — first authenticated layer with non-empty Subject |
| a2a system policy | `api-platform/gateway/system-policies/a2a/a2a.go:508` | Authenticated | no |
| model system policy | `api-platform/gateway/system-policies/model/answer.go:222-240` | AuthType, Properties[api-key ops] | yes |
| mcp-authz | `gateway-controllers/policies/mcp-authz/mcp-authz.go:665-688,925-972` | Authenticated, Subject, Issuer, Audience, Scopes, `TypedProperties[claim]` then `Properties[claim]` (top-level keys only) | no |
| opa-policy | `.../opa-policy/opapolicy.go:208-233` | Authenticated, Authorized, AuthType, Subject, Issuer, CredentialID, Audience, Scopes, Properties (not TypedProperties) | no |
| backend-jwt v1 / v2 | `.../backend-jwt/backendjwt.go:251,919-939`; `.../backend-jwt/v2/backendjwt.go:82-88,280,1006-1026` | Subject, AuthType, CredentialID, Properties (v2: TypedProperties first) | no |
| advanced-ratelimit | `.../advanced-ratelimit/ratelimit.go:1587-1588,2349-2350` | Properties[key] | no |
| semantic-cache | `.../semantic-cache/semanticcache.go:97-108` | Subject, CredentialID, TokenId | no |
| api-key-auth (analytics) | `.../api-key-auth/apikey.go:128-130` | Properties[ApplicationName/ID] | no |
| Python bridge | `api-platform/gateway/gateway-runtime/policy-engine/internal/pythonbridge/translator.go:357-405` | every field incl. TypedProperties (→ `structpb`, fail-closed) and Previous (recursive) | yes |
| subscription-validation | reads `Metadata["x-wso2-application-id"]`, **not** AuthContext | `.../subscription-validation/subscriptionvalidation.go:20,273` | — |
| oauth2-token-exchange | does not read AuthContext; no `actor_token` support | grep; `.../oauth2-token-exchange/oauth2_token_exchange.go:1024-1025` | — |

### 1.4 `Previous` chain behaviour
- Every writer allocates a new node with `Previous: shared.AuthContext` (prepend), on success **and** failure (table 1.2).
- Most readers read only the head; analytics and model walk the chain (1.3).
- mcp-auth failure produces two unauthenticated nodes (jwt-auth's, then mcp-auth's) (`mcp-auth.go:1001-1005`); success mutates jwt-auth's node in place.
- mcp-authz mutates the head node in place (`mcp-authz.go:685-688`).

### 1.5 Nested claims today
- jwt-auth `buildProperties` excludes `iss sub aud exp nbf iat jti scope scp` (`jwtauth.go:79-83`) and stores everything else via `claimValueToString` → strings as-is, `float64` → **truncated int64**, bool, otherwise `json.Marshal` (`:1992-2004`). So `act` → `Properties["act"]` = JSON string.
- jwt-auth `buildTypedProperties` (`:1871-1890`) stores native values, deep-copied (`:1894-1912`) because claims are shared across APIs via the verdict cache (`:211-223`). So `TypedProperties["act"]` = `map[string]interface{}` incl. nested `act.act`.
- opaque `buildProperties` excludes `active scope scp client_id exp iat nbf sub aud iss jti` (`opaquetokenauth.go:59-63`); numbers via `strconv.FormatFloat` (`:874-887`) — differs from jwt-auth. `act`, `cnf` → JSON strings in `Properties`; raw map kept only in `IntrospectionResult.raw` (`:105`).
- Claim checks (`claims`, `requiredClaims`) and `claimMappings` read **top-level claim names only** (`jwtauth.go:1761-1782,2879-2892`; `mcp-authz.go:925-972`). No dotted-path support anywhere.

---

## 2. jwt-auth (v1.7.1, `gateway-controllers/policies/jwt-auth/`)

### 2.1 Request flow (`OnRequestHeaders`, `jwtauth.go:2194`)

| Step | Lines | Notes |
|---|---|---|
| Read params (headerName, scheme, status codes, durations, cache flags) | 2197-2220 | onAuthorizationFailureStatusCode clamped to 400-499 (`:2204-2211`) |
| keyManagers missing → fail | 2320-2324 | from systemParameters |
| Resolve `scopes`/`claims` constraints (cached by digest) | 2329-2338, 1681-1737 | malformed → deny |
| `claimMappings`, `userIdClaim`, forwarding params | 2339-2345 | |
| Header from **downstream snapshot** `reqCtx.DownstreamHeaders()` | 2371-2378 | first value only (`:2380`) |
| `extractToken(header, scheme)` | 2389, 1292-1312 | case-insensitive scheme, exactly 2 fields; no scheme → raw or 2nd field |
| Verdict cache lookup | 2410-2440 | hit(ok) → `finishAuthentication`; hit(fail) → same failure |
| Parse keyManagers (per request on miss) | 2444-2609 | TLS config, local certs (PEM parse cached `:2103-2120`) |
| `ParseUnverified` | 2622-2639 | malformed → negative cache |
| `validateTokenWithSignature` | 2649, 580-995 | exp/nbf with leeway on unverified claims; KM selection; signature |
| Errors → negative-cache only `errTokenExpired` | 2655-2674 | JWKS errors / nbf not cached |
| Resolve scopes + applicationID with matched KM | 2684-2685 | |
| Positive cache, `expiresAt=min(now+ttl, exp-leeway)` | 2687-2713 | |
| `finishAuthentication`: audience, scope constraints (403 `insufficient_scope`), claim constraints (403) | 2726-2810 | always re-evaluated, even on cache hit |
| `handleAuthSuccessHeaders`: AuthContext, application id → `Metadata["x-wso2-application-id"]` + AnalyticsMetadata, token forwarding, claimMappings headers | 2813-2900, 2905-2919 | |

**Key-manager selection** (`:612-700` approx; read in full): if route `issuers` set → each entry tried as KM name (KM issuer empty or equal) then as issuer value; else by token `iss` == KM issuer; if none and `validateIssuer` → only KMs with empty issuer; lenient → all KMs. No `iss` + `validateIssuer` → reject. Allowed algs fixed `RS256 PS256 ES256` (`:87`), key-type bound (`:161-177`). Local cert tried first, then remote JWKS; `kid` lookup or try all keys.

**JWKS fetch / cache**: per-URI map with RWMutex (`:179-193,1010-1060`), TTL `jwksCacheTtl` (default 5m). Retry loop `retryCount` with `time.Sleep(retryInterval)` (`:1081`). New `http.Client{Timeout: fetchTimeout}` per fetch, custom `tls.Config` if certificatePath / skipTlsVerify (`:1112-1133`; skip-verify `:2534`). `client.Get(uri)` (`:1140`), `io.ReadAll` unbounded (`:1169`), keys without `kid` skipped. No singleflight, no SSRF guard, not the shared client.

**Verdict cache**: SDK `cache.NewInMemoryCache` named `jwt-auth-validated-tokens`, LRU, global max `cacheMaxSize` (default 100 000), ttl=0 with per-entry `expiresAt` (`:297-375`). Key = hex(sha256(fingerprint ‖ 0 ‖ token)) (`:495-503`); fingerprint = sha256(KM-config digest, validateIssuer, issuers, leeway, tokenCacheTtl, negativeCacheTtl) (`:519-554`). Not keyed by API. Value = `{ok, claims, scopes, applicationID, reason, code, expiresAt}` (`:225-234`). Defaults: `tokenCacheTtl` 5m, `negativeCacheTtl` 30s (`:53-69`). Per-process memory only.

### 2.2 claimMappings
`map claim → header` (API param, `policy-definition.yaml:136-143`; description says "headerOrContextKey" but code only writes upstream headers). Missing claim → header set to `""`, i.e. overwrites a client-sent copy (`jwtauth.go:2879-2897`; test `jwtauth_hardening_test.go:183`). Header equal to forwarded-token header skipped.

### 2.3 Config from config.toml
- `policy-definition.yaml` systemParameters (`:200-412`), `additionalProperties: false` at top and in `keyManagers.items` (`:202,211`). Each property has `"wso2/defaultValue": "${config.policy_configurations.jwtauth_v1.<lowercasekey>}"`, e.g. keyManagers `:294`, jwkscachettl `:300`, tokencaching `:313`, tokencachettl `:323`, negativecachettl `:334`, cachemaxsize `:348`, jwksfetchtimeout `:354`, jwksfetchretrycount `:360`, jwksfetchretryinterval `:366`, leeway `:372`, authheaderscheme `:378`, headername `:386`, onfailurestatuscode `:392`, errormessageformat `:398`, errormessage `:404`, validateissuer `:410`. `required: ["keyManagers"]` (`:412`).
- KM item fields: `name` (required), `issuer`, `scopeClaim`, `scopeClaimSeparator`, `applicationIdClaim` (with `not enum` registered claims), `jwks.remote{uri,certificatePath,skipTlsVerify}` xor `jwks.local{inline|certificatePath}` (`:204-294`).
- TOML shape (from IT overlay `gateway-controllers/policies/jwt-auth/it/overlays/gateway.toml`):
  ```toml
  [[policy_configurations.jwtauth_v1.keymanagers]]
  name = "mock-jwks"
  issuer = "http://testbench:3001/token"
  [policy_configurations.jwtauth_v1.keymanagers.jwks.remote]
  uri = "http://testbench:3001/jwks"
  ```
  Not present in `api-platform/gateway/configs/config.toml` or `config-template.toml` (grep).
- Mechanism: gateway-builder turns `wso2/defaultValue` into a marker map `{__wso2_internal_ref, __wso2_internal_default?, __wso2_internal_required}` (`api-platform/gateway/gateway-builder/internal/discovery/schema.go:25-56,149-169`; keys `api-platform/sdk/core/policy/v1alpha2/system_parameters.go:20-28`). At instance creation the registry resolves markers against the raw koanf config (`registry.go:98-117`; `config_resolver.go:253-350`): missing key → schema default (warn) → if required, error; else skipped. Raw config captured after `{{ env }}`/`{{ file }}` interpolation (`api-platform/gateway/gateway-runtime/policy-engine/internal/config/config.go:1186-1224`). API params then override (§0 F8).

### 2.4 Errors (`handleAuthFailureHeaders`, `:2923-2976`)

| Case | Status | Body (`errorMessageFormat`) | WWW-Authenticate (`wwwAuthenticate :2989-3008`) | Fault code |
|---|---|---|---|---|
| no header / KM misconfig | `onFailureStatusCode` (401) | json: `{"error":"<StatusText>","message":"<errorMessage>"}` default message `Authentication failed`; plain: message, `text/plain`; minimal: `Unauthorized` but content-type stays `application/json` (`:2949-2950`) | `Bearer` | 900902 / 900900 |
| wrong scheme / empty | 401 | same | `Bearer` | 900901 |
| bad/expired token, issuer, audience | 401 | same | `Bearer error="invalid_token"` | 900901 / 900903 |
| scopes unmet | `onAuthorizationFailureStatusCode` (403) | same | `Bearer error="insufficient_scope"` | 900910 |
| claims unmet | 403 | same | `Bearer` | 900908 |
`FaultDetails.Description` = internal reason, withheld from client by renderer (`:2964-2973`). Fault codes: `api-platform/sdk/core/policy/v1alpha2/fault_codes.go:127-149`.

### 2.5 Param validation
- `parameters.additionalProperties: true` (deliberate forward-compat; `policy-definition.yaml:8-13`); nested `scopes`/`claims` objects are `additionalProperties: false` (`:60,81,95,112`).
- Controller validates API params with gojsonschema after type coercion (`api-platform/gateway/gateway-controller/pkg/config/policy_validator.go:572-595`); major-only version refs resolve to latest (`:596-602`).
- Runtime re-reads params defensively with defaults (`getStringParam` etc. `:1928-1990`); bad durations fall back to defaults (`:2246-2310`).

---

## 3. opaque-token-auth (v1.1.1)

| Topic | Detail | Lines (`gateway-controllers/policies/opaque-token-auth/`) |
|---|---|---|
| Provider config | `introspectionProviders[]` from `${config.policy_configurations.opaquetokenauth_v1.introspectionproviders}`: `name`, `issuer`, `tokenPattern` (regex), `introspection{uri, clientId, clientSecret, authStyle basic|post, bearerToken, tokenTypeHint (default access_token), certificatePath, skipTlsVerify}`; duplicate names error; bearerToken xor clientId | `policy-definition.yaml:95-235`; `opaquetokenauth.go:516-588` |
| Parsed once | `sync.Once` — first request's params win for process lifetime | `:594-600` |
| Selection | by route `issuers` (name or issuer), then `tokenPattern` filter; try providers in order until one says active | `:176-260, 603-625` |
| Client auth | `Authorization: Bearer <bearerToken>` / form `client_id`+`client_secret` (post) / HTTP Basic (default) | `:345-374` |
| HTTP | new `http.Client{Timeout: introspectionTimeout}` per call; optional custom `Transport` (TLS); `io.ReadAll` unbounded; non-200 → error | `:376-394`, TLS `:630-647` |
| Retry | `introspectionRetryCount` (default 2), ctx-aware wait | `:323-336` |
| Cache | SDK in-memory LRU, 100 000 entries, ttl 0; key = hex sha256(provider.Name ‖ 0 ‖ token); active → `min(now+introspectionCacheTtl(60s), exp)`; **negative caching** of `active:false` for `introspectionNegativeCacheTtl` (30s) when >0; transport/non-200 never cached | `:47-51, 120-122, 289-341, 652-658` |
| Result | `IntrospectionResult` typed fields + `raw map` (authoritative) | `:88-106, 397-408` |
| Local checks | exp/nbf with leeway, audience, requiredScopes (OR), requiredClaims (string eq on raw) | `:244-279` |
| `standardIntrospectionClaims` | `active scope scp client_id exp iat nbf sub aud iss jti` (username, token_type flow into Properties) | `:54-63` |
| `buildProperties` | every other raw member → string; `act`/`cnf` → JSON strings; **no TypedProperties** | `:757-769, 874-887` |
| AuthContext | `AuthType="opaque"`, TokenId = sha256(token) (jti dropped) | `:45, 427-441` |
| No `claimMappings`; no `userIdClaim` beyond Subject override | | `:414-423` |
| Errors | json `{"error":"Unauthorized","message":"<errorMessage>"}` (fixed word, unlike jwt-auth), plain, minimal (`text/plain`); **no WWW-Authenticate**; no provider answered → 900 mediation fault | `:463-506, 233-242` |
| `extractToken` | identical to jwt-auth | `:680-696` |
| Param schema | `parameters.additionalProperties: false` | `policy-definition.yaml:14` |
| Mode | request headers only | `:132-139` |

---

## 4. mcp-auth (v1.5.2) and mcp-authz (v1.4.0)

### mcp-auth
- **Reuse**: Go import `jwtauth "github.com/wso2/gateway-controllers/policies/jwt-auth"` (`mcp-auth.go:40`; `go.mod:7` pins v1.4.0, gateway builds `@v1` → MVS picks the build's jwt-auth, **UNVERIFIED** which exact version). `authenticate()` clones params, removes `requiredScopes`, forces `forwardToken` default false, calls `jwtauth.GetPolicy(...).OnRequestHeaders` (`:953-1036`).
- **Shared config**: systemParameters point at `jwtauth_v1.*` (keymanagers `policy-definition.yaml:228`, jwkscachettl `:233`, ... validateissuer `:294`) plus `mcpauth_v1.gatewayhost/gatewayurl` (`:305,315`). Item schema drift vs jwt-auth: `required: ["name","issuer"]`, no `scopeClaim`/`scopeClaimSeparator`/`applicationIdClaim` (`:165-228`). Top-level systemParameters `additionalProperties: true` (`:163`). Confirms prior NOTES §2.5.
- **PRM**: `GET …/.well-known/oauth-protected-resource` answered in header phase with `ImmediateResponse` 200 `{resource, authorization_servers (KM issuers, optionally filtered by route issuers), scopes_supported (requiredScopes)}` (`mcp-auth.go:479-529`). Later policies never run for it.
- **401 challenge**: on jwt-auth `ImmediateResponse`, mcp-auth builds `Bearer resource_metadata="<url>"[, scope="…"][, error="invalid_token", error_description="<jwt message>"]` (`:1117-1126`) and replaces any jwt-auth challenge case-insensitively (`:1133-1140`); echoes `Mcp-Session-Id`. `error="invalid_token"` is added whenever the body had a `message` — i.e. also for "no token" (prior note confirmed). Own failures: `{"error":"Unauthorized","message":"MCP authentication failed: <reason>"}` (`:841-903`) — note this echoes the internal reason to the client in json/plain formats.
- **Metadata** written: `auth.success`, `auth.method="mcpAuth"` (failure path `:850-851`), `gatewayHost`/`gatewayUrl` for mcp-authz (`:541-544`).

### mcp-authz (reads)
Fail-closed if head `AuthContext` nil or `!Authenticated` for a governed capability (`mcp-authz.go:665-672`); evaluates rules with Subject/Issuer/Audience, Scopes, and custom claims via `TypedProperties` then `Properties` (top-level names, array-as-set) (`:925-1011`); sets `Authorized`, `AuthType` (`:685-688`). Publishes `Metadata[mcp method/capability]` (`:644-649`).

---

## 5. Header / metadata safety

| Question | Answer | Evidence |
|---|---|---|
| Can a client header populate `AuthContext`? | No. Kernel creates it nil; only policies assign it. | `execution_context.go:2028-2044`; writers §1.2 |
| Can a client header populate `SharedContext.Metadata`? | Not by the kernel (only `template_handle`, `provider_name` from route metadata). Policies write it. `x-wso2-application-id` is read from **Metadata**, not headers. | `execution_context.go:2037-2043`; `subscriptionvalidation.go:273` |
| What do auth policies read the token from? | The downstream **snapshot** (pre-mutation client headers) — but a prior policy can rewrite the snapshot via `Set/Add/RemoveDownstreamHeader`. | `jwtauth.go:2371`; `context_header_writers.go:119-150` |
| AuthContext → upstream headers? | No generic writer. `context_header_writers.go` is snapshot-only. Upstream exposure only via jwt-auth `claimMappings` (overwrites/clears mapped headers), `forwardToken` (moves/removes Authorization), backend-jwt (signed JWT built from AuthContext). | F2; `jwtauth.go:2852-2897`; `backend-jwt/v2/backendjwt.go:280,407` |
| Inbound identity headers stripped? | Only mapped `claimMappings` headers get overwritten/cleared. No generic strip of e.g. `X-Agent-*`; router removes only target-upstream / original-path / XFCC headers. | `jwtauth_hardening_test.go:183`; `api-platform/gateway/gateway-controller/pkg/xds/translator.go:455,1158,3124-3126` |
| Analytics / logs exposure | `Properties` → `x-wso2-auth-properties` JSON; whole `Metadata` → traffic log `metadata` with **no masking**. | `analytics.go:661-667`; `global_properties.go:223-230` |

---

## 6. Observability rails

| Rail | Facts | Can a policy extend it? |
|---|---|---|
| Metrics | Prometheus, namespace `policy_engine` (`api-platform/gateway/gateway-runtime/policy-engine/internal/metrics/metrics.go:30,103-500`). Policy-level: `policy_executions_total{policy_name,policy_version,api,route,status}`, `policy_duration_seconds{policy_name,policy_version,api,route}`, `policy_skipped_total{…,reason}`, `short_circuits_total{route,policy_name}`, `policy_errors_total{policy_name,error_type}`; plus request/xds/traffic-log/analytics/correlation metrics. | **No.** Package is `internal/`; SDK exposes no metrics API (grep: no prometheus/otel in `sdk/`). SDK cache has `GetStats()` (`api-platform/sdk/core/utils/cache/inmemorycache.go:290`) but nothing exports it (UNVERIFIED). New metrics = engine change. |
| Tracing | OTel; spans `policy.request.<name>` / `policy.response.<name>` per policy with attrs name/version/enabled (`executor/chain.go:79-87`, constants `internal/constants/*.go:88-94`); policy receives `spanCtx` (`chain.go:146`). | **Yes.** `trace.SpanFromContext(ctx).SetAttributes(...)` — precedent mtls-auth (`gateway-controllers/policies/mtls-auth/mtlsauth.go:759-790`, attrs `mtls_auth.*`, `enduser.id`). |
| Router access log | Envoy; `[router.access_logs] enabled, format "text"(default)|"json", json_fields, text_format` (`api-platform/gateway/gateway-controller/pkg/config/config.go:921-927,1556-1604`); JSON default field map is positional-free key map; text is positional. Wired in `xds/translator.go:3370-3390`. | Indirectly: `json_fields` can reference Envoy `%DYNAMIC_METADATA(ns:key)%`; policies can return `DynamicMetadata map[ns]map[k]any` on every action (`action.go:53,88,112,159,211,272`). Exact namespace the kernel emits to (`translator.go:119-144` uses an extProc namespace) — **UNVERIFIED** for policy-supplied namespaces. |
| Traffic log (policy-engine) | `[traffic_logging] properties` with `$ctx:` CEL; vars `auth.subject/type/issuer/credential_id/token_id/audience/scopes/property/authenticated/authorized`, `metadata`, `application.*` (`global_properties.go:40-230`). Example overlay `api-platform/tests/framework/core/catalog/overlays/auth-context.toml`. | Policies add data via `AnalyticsMetadata` (action fields) or `SharedContext.Metadata` (`metadata[...]`); new first-class `auth.*` vars = engine change. |
| Analytics system policy | `populateAuthAnalyticsMetadata` (`analytics.go:632-680`) — keys `x-wso2-user-id, -auth-type, -auth-issuer, -auth-credential-id, -auth-token-id, -auth-audience, -auth-scopes, -auth-properties, -auth-authorized` (`:44-52`). No TypedProperties, no actor/tier. | Needs new keys for caller type/actor/tier. |
| Logging in policies | `log/slog` global default; `slog.Debug` with `"<Policy Name>: …"` prefix + kv pairs; jwt-auth guards hot-path debug with `debugEnabled()` (`jwtauth.go:150-156`); `Warn` for config problems (e.g. `:113-117,2205-2210`); tokens never logged raw (lengths only, `:2382-2401`); SDK masking helper `api-platform/sdk/core/utils/log_masking.go:38-75`. | — |

---

## 7. Policy-engine facts

| Topic | Facts |
|---|---|
| Phases | `Mode()` per policy: request headers / body / response headers / body (`ProcessingMode`, `api-platform/sdk/core/policy/v1alpha2/interface.go:74`). jwt-auth & opaque: request headers only (`jwtauth.go:570-577`; `opaquetokenauth.go:132-139`). mcp-auth also uses request body on legacy (resolver-less) routes (`mcp-auth.go:567`). Header phase of whole chain runs before body phase. |
| Shared HTTP client | `[policy_engine.http_client]` → httpkit client built once, `sdkutils.SetSharedHTTPClient` (`main.go:183-206`; `internal/config/httpclient.go:35-119`). Defaults: overall 30s, dial/TLS/response-header 10s, TLS1.2-1.3, proxy none, **destination_guard disabled** (`config.go:1440-1463`), presets `permit_private_block_metadata`/`public_only`, `allowed_schemes` default https (`config.go:811-823`), `max_response_bytes` default 10 MiB (`config.go:757`). Users: oauth2-token-exchange only (+ redirect guard). |
| Auth outbound calls | jwt-auth JWKS (own client, §2.1), opaque introspection (own client, §3). Neither uses the shared client/SSRF guard/response cap. |
| Caches | SDK `cache.NewInMemoryCache[T](name, size, ttl, LRU|LFU, logger)` per process (`api-platform/sdk/core/utils/cache/inmemorycache.go:112`); interface `cache.go:34`. Redis exists only per-policy (ratelimits, semantic-cache, oauth2-generator go.mods). No shared Redis rail. |
| Singleflight | none in auth policies; precedent `token-based-ratelimit/token_based_ratelimit.go:30,49,75`. |
| Instance lifecycle | `GetPolicy(metadata, mergedParams)` per route at deploy; jwt-auth/opaque return process singletons (`jwtauth.go:556-568`; `opaquetokenauth.go:124-130`). |
| Versioning | API references `v1` (major), resolved to latest installed minor (`policy_validator.go:596-602`; comment `jwt-auth/policy-definition.yaml:9-12`). Additive change ⇒ minor bump (jwt-auth v1.7.1→v1.8.0, opaque v1.1.1→v1.2.0, mcp-auth v1.5.2→v1.6.0). |
| Schema conventions | `parameters` (API author) and `systemParameters` (operator, `wso2/defaultValue: "${config.policy_configurations.<policy>_v<major>.<lowercasekey>}"`); `x-wso2-policy-advanced-param` UI flag; descriptions in plain English; `default` doubles as runtime fallback. |

---

## 8. Integration-test framework

| Item | Location |
|---|---|
| Per-policy suite | `gateway-controllers/policies/<p>/it/{it-suite.yaml, suite_test.go, features/*.feature, overlays/*.toml, resources/expected-error-responses, steps/}` e.g. jwt-auth `it-suite.yaml` blocks with components `platform-gateway` (db matrix sqlite/postgres/sqlserver, overlay), `testbench`, `redis`; tags like `gateway-version>=1.2.0`. |
| Shared step library | `gateway-controllers/tests/it/common/steps/platformgateway/` — JWT: `gateway.go:1406-1418` ("I get a JWT token from the mock JWKS server with issuer … [scope …] [claims …]"), OIDC mint: `oidc_token.go:44` ("I mint a JWT token from the testbench OIDC provider expiring in N seconds and store it as X with claims:" + JSON docstring). Same steps mirrored in `api-platform/tests/framework/suites/it/steps/platformgateway/gateway.go:1241-1253`. **`api-platform/gateway/it` does not exist.** |
| Mock IdPs (testbench) | `api-platform/tests/framework/testbench/services/`: `jwks` (`:3001`, `/jwks`, `/token`, string-only `claim_*`, `jwks.go:105-180`), `oidc` (`:3015`, `/oauth2/token`, `/oauth2/jwks`, `/o/{org}/oauth2/jwks`, `POST /mint` arbitrary JSON claims, `oidc.go:167-171,338-355`), `oauth2` (`/oauth2/token`, `/jwks`, debug stats), `entra`, `echo` (`:3002`). **No introspection endpoint, no agent-lookup endpoint.** Standalone `api-platform/tests/mock-servers/mock-jwks`. |
| AuthContext assertions | `api-platform/tests/framework/suites/it/features/gateway/security/auth_context.feature:36-184` — asserts traffic-log `$ctx:auth.*` lines and analytics user id, via overlay `tests/framework/core/catalog/overlays/auth-context.toml`. |
| Opaque IT | only error-compat scenarios against echo (`opaque-token-auth/it/features/opaque_token_auth.feature:29-31`, overlay → `http://testbench:3002/introspect`). |
| mcp-authz IT | uses OIDC mint for list/number/bool claims (`mcp-authz/it/features/mcp_authz.feature:533-560`). |

---

## 9. Rules → security requirements

| Rule | Directive (file:line) | Maps to |
|---|---|---|
| error-handling #1 | no internal errors/paths to client (`api-platform/.claude/rules/error-handling.md:9`) | introspection failures must not leak IdP URL/error |
| error-handling #4 | unified 401 body `{"error":"unauthorized","message":"Invalid or expired credentials."}`, no branching (`:12`) | classification must never add a new distinguishable auth failure (existing policies already diverge — F10) |
| error-handling #5 | don't echo/log raw handles (`:13`) | don't log credentials / agent ids raw in standard log |
| error-handling #6, ssrf #7, hardening #7, GO-AUTH-019 | no TODO-deferred violations (`error-handling.md:14`; `ssrf-prevention.md:15`; `go-network-service-hardening.md:15`; `authentication_authorization.md:378`) | — |
| ssrf #1-2 | validate operator-configured URLs; dial-time denylist incl. metadata; no auto-redirects (`ssrf-prevention.md:9-10`) | JWKS, introspection → shared client with destination guard |
| ssrf #5 | built-in defaults, admin opt-in to widen, generic rejection (`:13`) | — (the feature adds no outbound endpoint) |
| ssrf #6 | one shared validation helper (`:14`) | use `netguard`/shared client, not per-policy |
| ssrf checklist | response-size cap (`:51,61`) | replace unbounded `io.ReadAll` in new code |
| hardening #5 | inner timeout tighter than outer (`go-network-service-hardening.md:13`) | — (the feature adds no outbound call) |
| hardening #3 | bounded queues (`:11`) | bounded rule, condition and chain sizes |
| GO-AUTH-001 | fail closed (`authentication_authorization.md:7-27`) | classification errors must not turn into "authenticated"; but per requirement must not deny either → classify `unknown` |
| GO-AUTH-002 | asymmetric algs only (`:29-48`) | unchanged; already enforced (`jwtauth.go:87`) |
| GO-AUTH-003 | never log raw tokens; mask (`:50-66`) | classification logs and spans |
| GO-AUTH-005 | multi-tenant isolation (`:88`) — not read in detail, UNVERIFIED applicability | cached callers stay with their verdict / introspection entry, keyed per issuer/KM |
| GO-AUTH-011 | fail-closed startup validation of effective security config (`:202-226`) | invalid caller-detection / tier rules → refuse instance or log loudly (no schema validation exists, F9) |
| GO-AUTH-012 | explicit `aud`/`iss` validation (`:228-247`) | actor `iss` vs token `iss` (external actor) |
| GO-AUTH-016 | verify peer-asserted identity against local config (`:310-327`) | actor `iss` compared with the token's issuer/KM before an actor counts as local |

---

## 10. Existing references to act / actor / agent / sub_type / delegation / trust tier

| Term | Hits | Relevance |
|---|---|---|
| `act` claim | none in policies/SDK (only unrelated `mcp_test.go:1232` "act" capability action) | none |
| `actor` | `tests/framework/core/actor` (test personas), `cleanup.Resource{Actor:…}` in IT steps | unrelated |
| `agent` | `SharedContext.AgentID` (`context.go:129-133`), API kind `Agent`/A2A (`system-policies/a2a`, `gateway-controller/pkg/config/agent_parser_test.go:48`), "agent loop" in typesafe-jev-tool-filtering | naming collision (F3) |
| `aut` | `opaque-token-auth/opaquetokenauth_test.go:720-738` (`"aut":"APPLICATION_USER"` → `Properties["aut"]`) | proves WSO2 IS `aut` flows into Properties today |
| `sub_type`, `delegation` (claim sense), `trust tier` | none (only comment "same trust tier as the rest" `policy-engine/internal/config/config.go:454`; mcp-auth "delegation" = delegating to jwt-auth) | none |
| RFC 8693 in token exchange | oauth2-token-exchange sends `subject_token` only, no `actor_token` (`oauth2_token_exchange.go:1024-1025`) | no delegation minting today |

---

## 11. Prior-notes verification

| Prior claim | Verdict |
|---|---|
| jwt-auth reads only top-level claims | **Confirmed** (§1.5). |
| opaque has no TypedProperties; `act`/`cnf` flattened; `jti` dropped; TokenId = fingerprint | **Confirmed** (§3). |
| mcp-auth shares `jwtauth_v1.keymanagers`; schema drift (requires issuer, lacks scopeClaim/applicationIdClaim, items additionalProperties false) | **Confirmed** (§4). Extra: mcp-auth also omits jwt-auth cache params (F7). |
| PRM answered by mcp-auth before later policies | **Confirmed** (`mcp-auth.go:479-529`). |
| mcp-auth adds `error="invalid_token"` even with no token | **Confirmed** (`:1117-1126`, reason from jwt-auth body message). |
| config.toml supports only `{{ env }}`/`{{ file }}` | Consistent with `config.go:1186-1194` (funcs file not read). |
| Q8 "are systemParameters schema-validated at runtime?" | **No evidence of validation** (F9). |
| Brief's "Godog step library in api-platform gateway/it" | **Wrong** — steps live in `gateway-controllers/tests/it/common/steps` and `api-platform/tests/framework/suites/it/steps`. |
| Brief's "upstream header writers from AuthContext (context_header_writers.go)" | **Wrong** — snapshot-only writers (F2). |
| DPoP, typ checks, dotted claim paths | Out of this feature's requirements; prior notes bundle them. Not present in code. |
| Proposed `AuthContext.SubjectType/Actor/ActorChain/TrustTier` | Not present; note collision with `SharedContext.AgentID` (F3) and Python-bridge proto must be extended (`translator.go:357-405`). |
