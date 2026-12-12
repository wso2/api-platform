# Adversarial review: Agent Identity & Delegation spec

Reviewed: `spec.md` (D1–D17, 2026-12-10), checked against `api-platform` (SDK, policy engine, gateway builder, analytics) and `gateway-controllers/policies` (jwt-auth v1.7.1, opaque-token-auth v1.1.1, mcp-auth v1.5.2). Paths below are relative to a folder holding the `api-platform` and `gateway-controllers` checkouts. "Verified" means I read the code. "Unverified" says so explicitly.

Findings are in severity order. Each has a Finding, a Scenario, Evidence and a Fix.

---

## High

### R1 (High): `ResolveCaller` skips layers that have no `Caller`, so a later credential inherits an earlier caller. Protections then fail open and analytics mix identities.

**Finding.** §3.2.4 and §3.5 say `ResolveCaller` returns "the nearest authenticated layer that carries one", skipping authenticated nodes whose `Caller` is nil (api-key-auth, basic-auth, mtls-auth under N5). The most recent credential the request authenticated with is then described by an older layer's caller facts. N5 promised that these policies read as `unknown`, and this rule breaks that promise.

**Scenario.** A route runs `jwt-auth` (user token for Alice, no `act`) and then `api-key-auth`, where the API key belongs to an agent's application. `ResolveCaller` skips the api-key node and returns Alice's context: `SubjectType=user`, `Involves=none`. A `pii-masking-regex` condition `caller.Involves != 'none'`, which the spec recommends as the safe pattern (§5.4, §6.2), does not fire, so data the agent's key fetched goes out unmasked. If the walk instead returned the head node's nil `Caller` as `unknown`, the masking would fire.

The analytics walk shows the same mismatch. It takes the first authenticated node with a non-empty `Subject` (`api-platform/gateway/system-policies/analytics/analytics.go:632-636`), which is the api-key node. One analytics record would then carry the api-key subject in `x-wso2-auth-user-id` and the JWT's actor and type in `x-wso2-caller-*`. That is mixed attribution, so T11 (repudiation) gets worse, not better.

**Evidence.** Spec §3.2.4 ("nearest authenticated layer that carries one") and §3.5 ("api-key-auth (N5) carries none, so the jwt-auth layer is used"). For the analytics walk, see `analytics.go:633-636` (`if !authCtx.Authenticated || authCtx.Subject == "" { continue }` … `return` on the first match).

**Fix.** `ResolveCaller` stops at the first authenticated node. If that node's `Caller` is nil, it returns the "all unknown" context with `ok=false`. Analytics and the traffic log use the same node as `auth.*` so a record is internally consistent. Add a test: jwt-auth (user), then api-key-auth, gives `Involves == 'unknown'`.

*Note, 12 Dec 2026:* the rule was later revised (spec D21, A.21). The mismatch this finding describes stays fixed: `auth.*` and `caller.*` still come from one layer, now the newest authenticated layer that carries a caller.

### R2 (High): `notFoundMeans = "user" | "application"` contradicts S3, and the "safe direction" argument does not hold.

**Finding.** S3 says "No code path MAY default a party to `user` or `application`". §3.3.2 adds exactly such a default (`subject.notFoundMeans`, `actor.notFoundMeans`), and the ThunderID example uses both (§3.3.4). E1, E3, E10, O1 and §8.2 depend on it. `TestUnclassifiedNeverUser` (§8.7) only covers `notFoundMeans=unknown`, so the contradiction is never tested. §8.13 also contradicts §3.3.4: "`act {sub}` Thunder, lookup 404 → actor unknown (`not_found`)" against the example's `actor.notFoundMeans = "application"` and §8.2's last bullet ("ActorType `application`").

**Scenario.**
1. The argument that "an agent's id always answers 200" (§3.3.4 note, E10) assumes the token `sub` equals the registry key at `/agents/{id}`. `research-idps.md` §1 does not establish this; M0 item 2 still lists it as open. Suppose an agent's client-credentials token has `sub` = client id rather than agent entity id, and an admin removed `sub_type`. The lookup returns 404 and the agent is labelled **`user`**.
2. O1: an agent is deleted at the IdP but its tokens are still valid. After `cacheTtl` the actor becomes **`application`**. A revoked agent is relabelled as an M2M app, which many access-control policies trust more than an agent.
3. "user is less privileged" is not universally true. An HITL consumer (N2) will read `SubjectType=user` as "a human is present", so an application labelled `user` (E10) skips a human-presence requirement.

**Evidence.** §7.4 S3, §3.3.2, §3.3.4, §8.7 `TestUnclassifiedNeverUser`, §8.13 row 4 vs §8.2 bullet 5. `research-idps.md` §1 has no statement that a client-credentials `sub` equals the `/agents/{id}` key.

**Fix.** Pick one rule:
- (a) Remove `user` and `application` from `notFoundMeans`, keeping only `unknown`, and introduce a separate `SubjectTypeSource=lookup_absence` that consumers can opt into; or
- (b) Amend S3 to "only an explicit operator `notFoundMeans` MAY yield `user`/`application`, and the source MUST be `lookup_not_found`, distinct from `lookup`". Then expose the source in CEL (`caller.SubjectSource`), and extend `TestUnclassifiedNeverUser` to assert the source is distinguishable.

In either case:
- fix the §8.13 row;
- make M0 item 2 also confirm that `sub` equals the registry id for every grant;
- downgrade E10's "safe direction" claim.

### R3 (High): D14 relies on a "per key manager misconfiguration path" that does not exist. jwt-auth falls through to other key managers, and opaque-token-auth fails all providers with a different fault code.

**Finding.** D14, §3.3.5, §3.6, F6, §8.14 and O4 all say: "a token selecting that key manager takes today's key-manager-misconfiguration 401 path … fault code 900900, other key managers keep working". The code does not behave that way.
- **jwt-auth** has no per-key-manager refusal. A key manager whose cert or TLS config fails is silently dropped with `continue`. The token is then matched against the remaining key managers:
  - with `validateIssuer=false`, every remaining key manager is tried ("Lenient mode");
  - if another key manager has an empty `issuer`, that wildcard key manager is used;
  - otherwise the error is "no key manager configured for token issuer", which is 900901, not 900900.
  - 900900 appears only when *no* key manager survives.
- **opaque-token-auth** parses providers once with `sync.Once`. Any provider error fails the *whole list* (`provErr`), and the response uses `FaultCodeMediationFailed` (960000, type `configuration`), not 900900.

**Scenario.** Two key managers share ThunderID's JWKS: `thunder` (with a `caller` block and tiers) and `thunder-internal` (tier `first-party`). The operator breaks `thunder`'s `caller.subject[0].pattern`. If D14 is implemented as "mark misconfigured and drop" (today's idiom), a token whose `iss` matched `thunder` falls through under `validateIssuer=false` or a wildcard key manager. It is verified by `thunder-internal` and gets `first-party`. That fails open on tier. For opaque tokens, one bad `caller` block takes down every introspection provider, so "Other key managers keep working" is false. The response-contract tests in §8.14 and §8.17 would fail as written.

**Evidence.**
- jwt-auth skips a key manager on error with `continue`: `gateway-controllers/policies/jwt-auth/jwtauth.go:2510-2519, 2571-2578`.
- 900900 only when the list is empty: `jwtauth.go:2611-2613`.
- Fallback to wildcard key managers: `jwtauth.go:747-757`.
- Lenient mode tries all key managers: `jwtauth.go:770-774, 783-786`.
- 900901 path: `jwtauth.go:761`.
- opaque-token-auth: whole-list error at `opaquetokenauth.go:540-588` (`return nil, fmt.Errorf(...)`), `sync.Once` at `:593-600`, and the 960000 fault at `:178-181`.
- Fault code constants: `api-platform/sdk/core/policy/v1alpha2/fault_codes.go:128-130`.

**Fix.** Specify a new state: a "refused" key manager that **stays in the candidate set** and fails any token that selects it (by issuer or by name) with a defined response, so that a token never falls through to a sibling. State the real fault codes: jwt-auth should probably use 900900 deliberately, and opaque-token-auth uses 960000 `configuration` unless the spec changes it. For opaque-token-auth, compile `caller` per provider so that only that provider is refused. Rewrite §3.6, F6, §8.14 and O4 to match.

### R4 (High): Key-manager selection decides which rules apply, and that selection is non-deterministic and can be chosen by the API author.

**Finding.** D2 and §3.5 justify the cross-API verdict cache with "rules are per key manager, not per API". But *which* key manager verifies a token is:
- (a) **random** when two key managers share an issuer and the route has no `issuers`. Selection is `for _, km := range keyManagers { if km.Issuer == tokenIssuer { …; break } }` over a Go map, so iteration order is random. Lenient mode (`validateIssuer=false`) also iterates the map.
- (b) **chosen by the API author** through `issuers`. That is an API parameter, it stays one after D3, and it accepts key-manager *names*. A key manager with an empty `issuer` matches any token by name.

**Scenario.**
1. The operator configures `thunder` and `thunder-partner` with the same issuer and JWKS but different `caller` blocks (for example, one has tier `first-party`). Each new token is classified by whichever key manager the map yields first. The result is then frozen in the verdict cache for that token, and differs across replicas. §8.9 tests only the case where "the route `issuers` decides".
2. An API author sets `params: { issuers: ["thunder-internal"] }` and gets the tier rules of a key manager the operator meant for internal APIs. Per-API relabelling is exactly what D2 and D3 claim to prevent.

**Evidence.**
- `jwtauth.go:733-743` (map iteration with `break`) and `:770-774`.
- Name or issuer selection: `jwtauth.go:660-715`.
- Fingerprint includes `issuers`: `jwtauth.go:526-541`.
- `issuers` is an API parameter: `jwt-auth/policy-definition.yaml`. Only `headerName` is declared in both schemas. The `keyManagers`/`validateIssuer` list is system-only (checked with a script over all `policy-definition.yaml` files).

**Fix.** At compile time, refuse (D14) any two key managers that can verify the same tokens (same `issuer`, or either `issuer` empty) when their `caller` blocks differ, or require a deterministic order (config order, a slice not a map). Document that `issuers` selects the rule set. Optionally, let the operator mark a key manager `selectableByName = false`. Add tests for duplicate issuers with no `issuers` set, and for lenient mode.

### R5 (High): D3 cannot be built as written, and the new policies can ship without it.

**Finding.**
1. The engine cannot compute "declared only in `systemParameters`". The registered `PolicyDefinition` carries **no `Parameters`**: the builder template emits only `Name`, `Version` and `SystemParameters`. Even `SystemParameters` is not the schema. It is `ExtractDefaultValues` output, which **omits every property that has neither `default` nor `wso2/defaultValue`**. The set the spec needs does not exist at runtime. `gateway-builder` (template plus discovery) must change, and it is missing from §3.4 and §6.1.
2. **Skew without D3.** `build.yaml` pulls policies with `@v1` and `go get`. The engine's SDK dependency is a normal versioned require (`sdk/core v0.5.0`, no replace), so MVS upgrades it. jwt-auth v1.8.0 therefore builds into an *older* gateway engine that has no parameter isolation (for example a support-line rebuild that uses `@v1`; unverified for the support repos). On such a gateway an API author can supply `keyManagers` with a `caller` block: their own rules, a `first-party` tier, and a `lookup.url` pointing anywhere with their own `auth`. That is relabelling plus an SSRF primitive driven from API YAML. §6.2's "old engine + new policy is a build error" is false for the same reason.

**Evidence.**
- `api-platform/gateway/gateway-builder/templates/plugin_registry.go.tmpl:52-60, 71-79` (no `Parameters`).
- `gateway-builder/internal/discovery/schema.go:149-170` (`default: return nil, false` drops undefaulted properties).
- `gateway-runtime/policy-engine/internal/registry/registry.go:84-117` (only `entry.Definition.SystemParameters` is available).
- `policy-engine/go.mod:22`.
- `gateway-builder/internal/policyengine/gomod.go:61-117` (`go get` for each policy).

**Fix.**
- Add a builder change: emit `ParameterNames` and `SystemParameterNames` (the full property key sets) into `PolicyDefinition`. List it in §3.4 and §6.1.
- Have the engine advertise isolation, for example `policy.ParamIsolationActive()` set by the engine at start-up. jwt-auth and opaque-token-auth then refuse (D14) any `caller.lookup` block, or ignore `caller` entirely, when isolation is not active.
- Alternatively, make the `caller` support a new major version so `@v1` lines never pick it up.
- Fix the §6.2 row.

### R6 (High): The claim that "the same grammar covers each [IdP] without code changes" is false for Entra and Keycloak. Entra agent-on-behalf-of-user calls read as direct user calls.

**Finding.** Actor rules run only "against the outermost actor", and an actor exists only when the token has `act` (§3.2.2 steps 1 and 4). Entra Agent ID has **no `act`**: the actor is `azp`/`appid`, and its facet is `xms_act_fct`. So `in = "token"` actor rules never run for Entra, `Delegated=false`, and `Actor=nil`. The lookup id is always `sub`/`act.sub`, but:
- Entra's `sub` is pairwise per application, while Graph's `/servicePrincipals/{id}` needs the object or app id;
- Keycloak's `act.sub` is the service-account *user* id, while `/clients/{uuid}` needs the client uuid, and `?clientId=` returns `200 []` when nothing matches.

**Scenario.**
- An Entra agent acts on behalf of Alice: `sub` = Alice, `azp` = agent, `xms_act_fct` = `11`. The context is subject `user` (if a rule reads `xms_sub_fct`) or `unknown`, with no actor, and `Involves` is `none` or `unknown`. Every `caller.ActorType == 'agent'` rule silently misses.
- Keycloak with `url = …/clients?clientId={id}` and `foundMeans = "agent"`: every id answers 200, so every party is labelled `agent`.

**Evidence.**
- `research-idps.md` §0 Entra row ("**No `act`.** Actor = `azp` / `appid`") and §4 row (b).
- Keycloak row (d) (`?clientId=`) and (b) (`act = {sub, client_id}`).
- Spec §3.3.4 last note and §3.2.2 steps 1 and 4.

**Fix.**
- Add an optional `caller.actorFrom = { claim = ["azp"], present-when = … }` that synthesises a single-level actor from top-level claims when `act` is absent.
- Add per-party `idClaim` (path) for the lookup id (`["oid"]`, `["act","client_id"]`).
- Add `foundMeans` guards: `notFoundWhen = { emptyArray = true }`, or require `typeField` for collection endpoints.
- Until these exist, remove Entra and Keycloak from the "covered without code change" claims and list them in §7.5.

### R7 (High): Lookup secrets reach debug logs and the admin config dump through existing paths, so S9 is violated before any new code is written.

**Finding.** S9 requires lookup credentials never to be logged or appear in a config dump. But:
- (a) `ConfigResolver.resolveValue` logs `"Config reference resolved" … "resolvedValue", resolved` at debug level. For `${config.policy_configurations.jwtauth_v1.keymanagers}` that value is the whole key-manager array, including `caller.lookup.auth.clientSecret` and `auth.token` after `{{ env }}` interpolation.
- (b) The policy-engine admin `config_dump` emits `spec.Parameters.Raw`, which holds the **merged** parameters (`mergedParams`). Its redaction list comes from the kernel's `sensitiveValues`, which xDS supplies. Config.toml-interpolated values do not appear to be on that list. I partially verified this: I traced the source of `sensitiveValues` to xDS, but did not run a dump. The §8.8 disclosure sweep "at debug level" will therefore find the secret.

**Evidence.**
- `api-platform/gateway/gateway-runtime/policy-engine/internal/registry/config_resolver.go:108-112`.
- `internal/admin/dumper.go:179-189`.
- `internal/xdsclient/handler.go:642-653` (`Raw: mergedParams`).
- `internal/admin/handlers.go:70-96`.
- `internal/kernel/mapper.go:279,307`.

**Fix.** In scope for this feature:
- stop logging `resolvedValue` (log the type or length only);
- redact any key named `clientSecret`, `token`, `bearerToken`, `password` or `apiKey` (by key path) in the config dump, or register config-interpolated secret values as sensitive values;
- add both to S9's test.

This also fixes the existing opaque-token-auth `clientSecret` exposure.

### R8 (High): `caller.*` conditions compile at request time, not deploy time. An old engine or a typo becomes a 500 on every request.

**Finding.** The controller does no CEL validation, and the engine compiles `executionCondition` lazily inside the request path. A compile error becomes `condition evaluation failed` and then `handlePolicyError`. A failed compile is **not cached**, so every request recompiles under the evaluator's global mutex.

§6.2 ("CEL compile error at deploy → the route fails to deploy"), §6.3, §6.4 ("Any protection keyed on `caller.*` stops deploying") and the §8.8 test ("API YAML with `caller.*` against an old engine is a deploy failure") are all wrong.

**Scenario.**
- After a binary rollback, every route with `caller.Involves != 'none'` returns errors on every request. That is a full API outage, not a refused deploy.
- On a new engine, `caller.subjectType` (lower-case typo) does the same.
- Under load, the per-request compile under `e.mu` contends across all routes.

**Evidence.**
- `gateway-runtime/policy-engine/internal/pkg/cel/evaluator.go:607-627` (compile in the request path; errors not cached).
- `internal/executor/chain.go:115-124` (error returned).
- `internal/kernel/execution_context.go:1026-1036` (`handlePolicyError`).
- `gateway-controller` has no CEL import (searched for `cel.NewEnv`/`cel-go`: none).

**Fix.**
- Add deploy-time CEL compilation in the controller, using the same environment declarations, shared through a small package. Or compile at xDS apply time in the engine and refuse the chain.
- Cache compile failures.
- Rewrite §6.2, §6.3, §6.4 and the §8.8 skew test. Release notes must say that a rollback breaks traffic on those routes.

---

## Medium

### R9 (Medium): Lookup id handling is unsafe outside a plain path segment.

**Finding.** S6 checks length, UTF-8 and control characters, then calls `url.PathEscape`.
- `PathEscape` leaves `.` and `..` unchanged. `/agents/..` and `/agents/.` reach servers and proxies that normalise dot-segments, and they answer 200 for the parent or the list.
- `PathEscape` does not escape `&`, `=`, `+`, `$`, `:` or `@`. A template with `{id}` in the query (the Keycloak `?clientId={id}` form the research lists) is open to parameter injection.
- Under `foundMeans`, any 200 means `agent`.

**Scenario.** An IdP lets a user or client choose its identifier (a self-registered username, a client_id). `sub = ".."` gives `GET https://thunder/agents/..`, which a normalising proxy serves as `/` → 200 → `agent`. In the query position, `x&first=0` turns a lookup into a list call that answers 200.

**Evidence.** Go `url.PathEscape` uses `shouldEscape(c, encodePathSegment)`, which escapes only `/ ; , ?` among the reserved characters (Go stdlib behaviour; not re-run here). Spec §3.3.2 "Id encoding", S6, §8.7 (tests only `a/../b`).

**Fix.**
- Reject ids equal to `.` or `..`, or made only of dots or whitespace.
- Require `{id}` to be a whole path segment (validated at compile), or use `QueryEscape` when it sits in the query.
- Treat 3xx as `error`.
- Add test cases for `.`, `..`, `%2e%2e` and `a&b=c`.

### R10 (Medium): Lookup cache keys can collide across policies and configurations.

**Finding.** S8 keys the cache by key-manager name, party and id. Key-manager names are per policy namespace: `jwtauth_v1.keymanagers[].name` and `opaquetokenauth_v1.introspectionproviders[].name` are independent. `callerctx` is one shared SDK package. If it keeps caches in a process-wide registry keyed by name, a jwt-auth key manager `idp` (lookup URL A) and an opaque provider `idp` (URL B, a different IdP) share entries. An id that answers 200 at A then labels B's party `agent`. The same applies when two key managers in different policies reuse a name with a different `lookup.url`.

**Evidence.** Spec §3.3.2 (`maxEntries` "this key manager's lookup cache"), S8, §3.4.1 item 2. The two name namespaces: `jwtauth.go:2449-2456` and `opaquetokenauth.go:524-535`.

**Fix.** Key the cache by (policy family, key-manager name, digest of the `lookup` block, party, id), or hold the cache inside the compiled per-key-manager object. Add a test with two policies and the same name.

### R11 (Medium): The "shared hardened client" does not provide what S5 requires, and `tokenUrl` is not validated.

**Finding.**
- The shared client follows redirects: Go's default of 10, or netguard's 5 when the destination guard is on.
- Its response cap is 10 MiB by default.
- The scheme allowlist exists only inside `destination_guard`, which is off by default. "Unless the shared client's `allowed_schemes` permits `http`" is undefined when the guard is off.

S5's "no redirects" and "64 KiB" therefore need a per-call wrapper: a copy of the `http.Client` with `CheckRedirect = ErrUseLastResponse` and an `io.LimitReader`. The spec does not say this.

`auth.tokenUrl` gets none of the §3.3.5 URL checks (https, no userinfo). A `client_credentials` POST that follows a 307 or 308 would resend `client_secret` to the redirect target.

**Evidence.**
- `api-platform/httpkit/httpclient/client.go:268-291` (10 MiB default) and `:368-397` (`CheckRedirect` set only when `DestinationGuard.Enabled`; schemes checked only in `destinationRoundTripper`).
- `sdk/core/utils/httpclient.go:48-75`.

**Fix.**
- State the per-call wrapper (shallow-copy the client, no redirects, a 64 KiB `LimitReader`, a request-scoped deadline).
- Apply all `url` rules to `tokenUrl`.
- Require `https` independently of the guard.
- Make S5 testable with the guard both off and on.

### R12 (Medium): The latency and concurrency budgets do not hold.

**Finding.**
- P4 says "≤ `timeout` + 1 ms", but step 7 runs the subject lookup and then the actor lookup sequentially. Each has its own `timeout`, and a cold `client_credentials` token fetch can come first. The worst case is about 2 × timeout + token-fetch time (up to about 4 s+ with `timeout = 2s`).
- With singleflight, if the leader's request context is used and that client disconnects, every waiter gets an error or timeout.
- The 64-call in-flight bound is per process, not per key manager. One slow IdP sheds every other key manager's lookups.
- Error caching is per key. There is no endpoint-level circuit breaker, so a dead IdP still receives up to 64 concurrent calls continuously for distinct ids.

**Evidence.** Spec §3.2.2 step 7, §3.3.2 "Concurrency", P4, P6, F5.

**Fix.**
- Use one request-scoped deadline for the whole lookup step (both parties plus the token fetch), or run the two parties in parallel.
- Run singleflight calls on a detached context with their own deadline.
- Split the in-flight bound per key manager.
- Add a per-key-manager breaker: after N consecutive errors, short-circuit to `error` for 5 s. Add a metric for it.
- Restate P4.

### R13 (Medium): Running the lookup on a verdict-cache hit needs configuration the hit path does not have, and the lookup runs before audience and scope checks.

**Finding.** §3.4.3 item 4 calls `callerctx.Lookup(ctx, &c, km.Caller)` in `finishAuthentication`. On a verdict-cache hit, jwt-auth never parses the key managers and does not know which key manager verified the token (the cached-verdict comment says so). Compiled lookup configuration must be retrievable by (all-key-manager digest, `Caller.KeyManager`). Also, `finishAuthentication` then runs the audience, scope and claim checks. If the lookup runs on "every successful verification" before these, tokens minted for *other* audiences still cause outbound lookups (amplification for A3).

**Evidence.**
- `jwtauth.go:219-221` ("a cache hit does not know which key manager verified the token").
- `jwtauth.go:2414-2421` (cache hit goes straight to `finishAuthentication`).
- Audience, scope and claim checks: `jwtauth.go:2722-2730` (`finishAuthentication` doc).

**Fix.**
- Keep a `compiledByDigest[kmDigest][kmName]` map: bounded, filled on a miss, re-filled on a hit when missing by re-parsing only the `caller` blocks.
- Run the lookup only after every check in `finishAuthentication` passes.
- Do the same in opaque-token-auth: after the audience, scope and claim checks.

### R14 (Medium): The mcp-auth integration differs from what the spec says.

**Finding.**
- (a) On legacy routes (no operation resolver), mcp-auth authenticates in the **request-body** phase. A header-phase consumer placed after mcp-auth sees `unknown`, which contradicts §3.5 and §8.5. Methods that mcp-auth exempts never create an auth node.
- (b) The `go.mod` bump in §3.4.5 item 1 is not what makes classification "flow". The builder runs `go get` for jwt-auth@latest-v1 into the same module, so MVS already links old mcp-auth v1.5.x against jwt-auth v1.8.0. The §6.2 skew table is missing that row: old mcp-auth gets `Caller` and the shared-cache flush still happens.
- (c) mcp-auth's own `parseKeyManagers` (used for the protected-resource-metadata response) **requires `issuer`**. Making `issuer` optional in the schema (§3.4.5 item 2) without changing the parser turns one issuer-less key manager into a 500 on `/.well-known/oauth-protected-resource` for all key managers.

**Evidence.**
- (a) `mcp-auth.go:532-546` (header phase defers when `shouldParseBody`) and `:567-628` (body-phase `handleAuth`).
- (b) `mcp-auth/go.mod` (`jwt-auth v1.4.0`) and `gateway-builder/internal/policyengine/gomod.go:61-117`.
- (c) `mcp-auth.go:347-372`.

**Fix.**
- Document the phase dependency, so body-phase consumers apply on legacy MCP routes, and test it in §8.5.
- Add the skew row.
- Change `parseKeyManagers` to skip key managers with no issuer instead of erroring.

### R15 (Medium): External-actor detection depends on `act.iss`, which most IdPs omit, and the tier ignores external inner hops.

**Finding.** `External = act.iss != "" && act.iss != iss`.
- Okta (`act` has only `sub`, `sub_profile`), Keycloak (`{sub, client_id}`) and WSO2 IS (`{sub}`) never set `act.iss`, so federated actors are never marked external. They are looked up in the local registry, which is the borrowing in A4 that D12 is meant to stop.
- For opaque tokens, `iss` is `raw["iss"]` or else the provider's `issuer`. When both are empty, *every* actor with any `act.iss` is external.
- Comparison is exact string equality, so `https://tenant.auth0.com/` and `https://tenant.auth0.com` differ.
- The `externalActor` tier looks only at the outermost actor. An external agent laundered through one local exchange hop (outer = local planner, inner = external) gets the `first-party` tier.

**Evidence.** Spec §3.2.2 step 2, D12, §3.4.4 item 3. `research-idps.md` §0 rows (b) for Okta, Keycloak and WSO2 IS.

**Fix.**
- Document that A4 protection requires `act.iss`.
- Add a per-key-manager `assumeActorIssuer = "same" | "unknown"`. With `unknown`, the lookup is skipped when `act.iss` is absent.
- Normalise issuers (trailing slash).
- Add a `chainHasExternal` structural fact usable in tiers.
- Treat an empty token issuer as "cannot decide": `External=false` and lookup skipped.

### R16 (Medium): D3 is a denylist, which leaves undeclared names injectable, and it changes responses for existing APIs.

**Finding.**
1. D3 drops only names declared in `systemParameters` and not in `parameters`. jwt-auth and mcp-auth declare `parameters.additionalProperties: true`, and mcp-auth forwards **all** its params to `jwtauth.GetPolicy`/`OnRequestHeaders`. Any name jwt-auth reads that mcp-auth's schema does not declare passes through. Today that is `tokenCaching`, `tokenCacheTtl`, `negativeCacheTtl` and `cacheMaxSize`: an API author can set `cacheMaxSize: 1` on an MCP proxy and rebuild the process-wide verdict cache (`ensureTokenCache`). §3.4.5 item 3 fixes exactly these four, but the next jwt-auth knob reopens the gap.
2. Names D3 will drop include behaviour knobs that API authors plausibly set: jwt-auth `onFailureStatusCode`, `errorMessageFormat`, `errorMessage`, `authHeaderScheme`; mcp-auth `gatewayUrl`, `gatewayHost`, `headerName`. Silently ignoring them changes status codes and bodies. That contradicts §3.6 and §5.2.1 ("byte-identical") and G7. I found no repository test or doc that sets them through API parameters (searched `*.feature`, the controller and platform-api), but customer YAML is **unverified**.

**Evidence.**
- `mcp-auth.go:967-977` (forwards params verbatim) and `jwtauth.go:556-567` (`GetPolicy` → `ensureTokenCache`).
- The system-only lists were extracted from every `policy-definition.yaml` with a script. For example, mcp-auth's system-only set excludes the four cache names, and jwt-auth's includes `onFailureStatusCode` and `errorMessageFormat`.

**Fix.**
- For policies with `additionalProperties: true`, drop every API param not declared in `parameters` (an allowlist), and log or count it.
- In mcp-auth, forward to jwt-auth only an explicit allowlist.
- Make §3.6 say that D3 is the one deliberate response change, with an upgrade check: a pre-upgrade scan of deployed API YAML via the controller DB.

### R17 (Medium): The metrics and observability design has gaps.

**Finding.**
- (a) An "unexported hook `callerctx.observe` which the engine registers" cannot be called from the engine package. It must be an exported setter. Any policy could then also replace it, so it should accept a write only once.
- (b) Detecting "`Caller` changed on the same node" needs a snapshot of the previous `Caller` pointer per policy. That is cheap, but it must be stated.
- (c) F6, an invalid `caller` config, emits only one error log per digest, plus 401s that look identical to ordinary 401s in `policy_executions_total`. A rotated log leaves no signal.
- (d) `caller_lookups_total` has no outcome for a breaker or a shared client that is nil, which is a configuration error.
- (e) The traffic log's `auth.*` values are read from analytics event properties, but §3.7 lists no analytics key for `caller.key_manager`, so that variable cannot be filled.

**Evidence.**
- `global_properties.go:384-394` (traffic log reads `event.Properties[...]`).
- Spec §3.4.2 item 3, §3.7, F6.

**Fix.**
- Use an exported `callerctx.SetObserver` that accepts one write.
- Add a gauge `policy_engine_caller_config_invalid{policy_name,key_manager}`.
- Add the `x-wso2-caller-key-manager` analytics key, or drop the traffic-log variable.
- Add a `misconfigured` outcome.

---

## Low

### R18 (Low): Edge cases in the condition grammar and chain walker are unspecified.

- **Numbers.** JWT and introspection JSON decode to `float64`. Ids or claims above 2^53 lose precision, and the "JSON text" form of a float is not defined (`1e+21`, `1.5`). Specify `strconv.FormatFloat(v,'f',-1,64)` and document the precision limit.
- **`present`.** Undefined for `""`, `[]`, `false` and `{}` (the spec says only that objects count). `act: null` versus an absent `act` is undefined for `Delegated`.
- **Arrays in a path.** A segment that crosses an array (`["roles","0"]`) is undefined. State that an array mid-path does not resolve.
- **`in = "token"` actor rules on ActorChain entries.** Every inner hop gets the outer actor's type from top-level claims (Entra-style facets). State that `in = "token"` rules apply to the outermost actor only.
- **`pattern`.** Unanchored by design. Consider a lint warning when neither `^` nor `$` is present, given Auth0's space-separated values.
- **DelegationDepth.** Capped at 10 when truncated, so the true depth is lost. Add a `ChainTruncated` label in CEL (`caller.Truncated`).
- **WSO2 IS introspection** returns `act` as a flat string for impersonation (research §3). Every such token takes the Malformed path and the warn log. Consider treating a string `act` as `{sub: <string>}` with `Malformed=true`.

### R19 (Low): The `client_credentials` token handling is under-specified.

The spec says "caches it until `exp - 30s`", but RFC 6749 token responses carry `expires_in`, not `exp`. A token with `expires_in < 30` would be re-fetched on every call. Specify `expires_in`, a floor (for example `max(expires_in/2, 5s)`), a bounded token-response size, and that the token fetch counts against the lookup deadline (R12).

### R20 (Low): The cache sizing in the ThunderID example will thrash for large user bases.

With `subject = { notFoundMeans = "user" }`, *every* user token without `sub_type` causes a subject lookup. With more than 10 000 distinct active users per replica (`maxEntries` default), the LRU evicts constantly and each eviction becomes an outbound call on the request path. Error entries (5 s) also share the LRU and can evict good entries under an id flood (A3). Give sizing guidance, keep a separate small LRU for error and `shed` entries, and express P5 and P6 per active-identity count.

### R21 (Low): Smaller internal contradictions and inaccuracies.

- §8.13 row "`act {sub}` Thunder, lookup 200 `type=agent`" implies `typeField`, but the example uses `foundMeans`. M0 item 2 says it "fills `typeField`/`typeValues`" while §3.3.4 uses `foundMeans`.
- §3.1 says the shared client has a "scheme allowlist". It applies only with the destination guard on (R11).
- E-rows are listed out of order (E10 before E9).
- §9.2 Preview requires "S1–S4, S7, S10–S14" while S9 and S12 cover logs that exist at preview (R7). Include S9 and S12 at preview.
- §3.4.4 item 2 says "the same fail-closed path as an invalid provider today", but today that path fails all providers with 960000 (R3).

### R22 (Low): Every `Involves` decision ignores inner actors, which weakens the spec's own masking example.

§5.4's example ("mask card numbers whenever an agent might be involved") reads only the subject and the outermost actor. For a chain user → agent (inner) → service app (outer), `Involves = none`, yet the data does flow to an agent. That is correct for access control under RFC 8693 §4.1, but wrong for data-exposure use. Add `caller.ChainInvolvesAgent` (any typed hop, including the inner ones), and use it in the masking example.

---

## Items I could not verify

- Whether support-line `build.yaml` files pin policy versions or use `@v1` (R5 item 2).
- Whether the admin config dump redacts config.toml-interpolated values by some route other than `sensitiveValues` (R7(b)).
- Whether customer or platform-generated API YAML sets jwt-auth or mcp-auth system-only names (R16 item 2).
- Whether ThunderID client-credentials `sub` equals the `/agents/{id}` key (R2).
- Proxy and server dot-segment normalisation on ThunderID's `/agents/..` (R9). This depends on the deployment.

---

## Dispositions (2026-12-10)

All 22 findings were accepted and folded into `spec.md`. None was rejected.

| # | Disposition | Where in the spec |
|---|---|---|
| R1 | Accepted. `ResolveCaller` stops at the first authenticated node; nil `Caller` there gives `unknown`. Analytics uses the same node (`ResolveAuthNode`). **Superseded 12 Dec 2026 (D21 revised):** the caller now comes from the newest authenticated layer that carries one (`CallerLayer`), so a later layer without a caller no longer hides it; analytics still takes `auth.*` from that same layer, which keeps this finding fixed. | D21, §3.2.4, §3.4.6, §8.7, §8.17 |
| R2 | Accepted. `notFoundMeans` kept as an explicit opt-in, with the distinct source `lookup_not_found` exposed in CEL, metrics and analytics. S3 amended. M0 confirms `sub` equals the registry key. | D6, §3.3.3, S3, §5.4, §8.13, §9.1 |
| R3 | Accepted. A refused key manager stays selectable and fails its tokens (900900 / 960000); no fall-through. opaque-token-auth compiles `caller` per provider. | D14, §3.3.6, §3.4.3–§3.4.4, S10, T14 |
| R4 | Accepted. Ordered selection; overlapping key managers must have identical `caller` blocks or both are refused. | D18, S15, T15 |
| R5 | Accepted. Builder emits `ParameterNames`/`SystemParameterNames`; engine isolates by allowlist; policies gate lookups on `ParamIsolationActive()`. Skew rows rewritten. | D3, D17, §3.4.2, S17, §6.2, F12 |
| R6 | Accepted. `actorFromClaims` (D19) for Entra; per-party `idClaim`; a 200 with a non-object body is `error`. Keycloak lookups declared out of scope (N10). | D19, §3.3.2–§3.3.3, §3.3.5 notes, N10, E11 |
| R7 | Accepted. Config-resolver debug line and admin config dump fixed in scope. | §3.4.2 item 3, S9, §8.8 |
| R8 | Accepted. Deploy-time CEL validation in the controller via a shared `celenv` package; engine caches compile failures; rollback text corrected. | D20, §3.4.2 item 4, §5.2.2, S16, T16, §6.2–§6.4, O6 |
| R9 | Accepted. `{id}` must be a whole path segment; dot-only ids rejected; 3xx is `error`; tests added. | §3.3.3, §3.3.6, S6, §8.7, A6 |
| R10 | Accepted. Caches owned by the compiled key-manager object (policy family, name, `caller` digest). | §3.3.3, S8, §8.7 |
| R11 | Accepted. Per-call wrapper (no redirects, 64 KiB, deadline, https independent of the guard); `tokenUrl` validated like `url`. | D9, §3.1, §3.3.3, S5, §8.8 |
| R12 | Accepted. One shared deadline, parties in parallel, detached singleflight context, per-key-manager bound, breaker; P4 restated. | §3.3.3, P4, P6, F11, S11 |
| R13 | Accepted. Compiled config found by (digest, key-manager name); lookup runs after audience, scope and claim checks. | D13, §3.3.4, §3.4.3–§3.4.4, §8.7 |
| R14 | Accepted. Body-phase dependency documented and tested; MVS skew row added; PRM parser skips issuer-less key managers. | §3.1, §3.4.5, §3.5, §6.2, §8.5 |
| R15 | Accepted. `actorIssuer` setting, issuer normalisation, `externalInChain`, empty-issuer handling. | D12, §3.2.2 step 2, §3.3.2, A4–A5, E12 |
| R16 | Accepted. D3 is an allowlist of declared params; mcp-auth forwards an allowlist; the response change is stated, with a pre-upgrade scan. | D3, §3.4.5, §3.6, §6.4, S2 |
| R17 | Accepted. Exported one-shot `SetObserver`; pointer snapshot stated; `caller_config_invalid` and breaker gauges; `x-wso2-caller-key-manager` key. Outcomes `breaker_open`, `disabled` added (`misconfigured` is covered by refusal, D14). | D16, §3.4.2 item 5, §3.7 |
| R18 | Accepted. Number formatting, `present` semantics, arrays mid-path, `in = "token"` outermost only, `caller.Truncated`, string `act` as Malformed. Pattern-anchoring lint warning not adopted: patterns are deliberately unanchored and documented as such. | §3.2.2, §3.3.1, §5.4, §8.7, §8.9 |
| R19 | Accepted. `expires_in`-based caching with floor, 60 s default, 64 KiB cap, counted against the lookup deadline. | §3.3.3 |
| R20 | Accepted. Subject lookup off in the ThunderID example; separate error LRU; sizing guidance. | §3.3.5, §3.3.3, §3.9 |
| R21 | Accepted. §8.13 uses `lookup_not_found`; scheme-allowlist fact corrected; E-rows ordered; S9 and S12 at Preview; §3.4.4 text fixed. | §3.1, §3.2.3, §3.4.4, §8.13, §9.2 |
| R22 | Accepted. `caller.Involves` now includes inner actors (exposure use); access decisions remain acting-party only. | §5.4, §8.8 |

The five "could not verify" items are either M0 spike items (R2, R16 via the pre-upgrade scan) or are made moot by the design (R5: S17 gates lookups regardless of pinning; R7(b): redaction is now explicit; R9: dot-only ids are refused before any request).
