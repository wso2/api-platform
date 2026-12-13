# Feature Spec: Agent Identity & Delegation for the Gateway

**Status:** Ready for team review — all decisions recorded (D1–D29) as author recommendations for owner sign-off; adversarial review folded in ([`spec-review.md`](./spec-review.md), R1–R22 accepted); 1 open question (§10)
**Branch:** `feat/agent-identity-delegation-spec` (`api-platform`); policies in `gateway-controllers`
**Scope:** The gateway's authentication policies (`jwt-auth`, `opaque-token-auth`, `mcp-auth`) build a *caller context*. It says what kind of caller this is (user, AI agent or application), who acts for whom (the RFC 8693 delegation chain), and a trust tier. It works for any identity provider (IdP), for JWT and opaque tokens, and for REST and MCP traffic. Every later policy can read it. The feature also closes three platform gaps it depends on: API parameters overriding operator configuration, secrets in debug logs and config dumps, and `executionCondition` errors that surface only at request time. Allow/deny decisions, DPoP, approvals and propagation to the backend are out of scope.
**Background:** [`research-codebase.md`](./research-codebase.md), [`research-idps.md`](./research-idps.md) and [`research-spec-practice.md`](./research-spec-practice.md) hold the analysis this spec draws on. They are not required reading.

**Conventions.** The key words MUST, MUST NOT, SHOULD, SHOULD NOT and MAY are to be interpreted as described in BCP 14 (RFC 2119, RFC 8174) when, and only when, they appear in all capitals.

---

## 1. Summary

Today the gateway checks a token and records the subject (`AuthContext.Subject`), issuer, audience, scopes and client ID (`api-platform/sdk/core/policy/v1alpha2/auth_context.go:23-70`). It cannot tell a person from an AI agent, and it cannot see who acts for whom. jwt-auth copies a nested `act` claim into `Properties["act"]` as one JSON string and into `TypedProperties["act"]` as a map (`gateway-controllers/policies/jwt-auth/jwtauth.go:2831-2843,1871-1912`). opaque-token-auth keeps only the JSON string (`gateway-controllers/policies/opaque-token-auth/opaquetokenauth.go:757-769`). No policy, CEL variable or analytics field reads either.

This feature adds a typed **caller context** to the auth context. It holds:
- the subject's type: `user`, `agent`, `application` or `unknown`;
- where that type came from;
- the acting party: the outermost RFC 8693 actor, or an actor named by top-level claims for IdPs that have no `act`;
- the inner actors, for audit;
- whether any actor comes from another issuer;
- a trust tier label.

The operator describes, per IdP, which claims mark an agent, a user or an application. When the token does not say, the gateway MAY ask the IdP's agent registry and cache the answer. The context is available to:
- Go and Python policies;
- every policy's `executionCondition`, as `caller.*` CEL variables, checked when the API is deployed;
- analytics, the traffic log, traces and metrics.

**The one statement to hold before reading anything else:** the authentication policies *describe* the caller and never *judge* it. Nothing in this feature denies a request because of what kind of caller it is. When a type cannot be established, it is `unknown`, never "user" and never "not an agent". A type inferred from the *absence* of a registry entry is always marked as such. Policies that decide consume this context; agent access control and approvals are separate roadmap items.

### 1.1 Goals

- G1. An operator can say, for each IdP (key manager or introspection provider), which token claims mark the subject or the actor as a user, an agent or an application. This needs no code change per IdP.
- G2. For every authenticated request, the gateway exposes the delegation chain: the acting party, the inner actors, the depth, and whether an actor belongs to another issuer.
- G3. When the token does not classify a party, an operator can enable a cached, bounded lookup against the IdP's agent registry. Its outcome is always visible.
- G4. An operator can define trust tiers from token claims. The matched tier is part of the caller context.
- G5. The same caller context is produced for JWTs (jwt-auth), for opaque tokens through introspection (opaque-token-auth), and for MCP traffic (mcp-auth).
- G6. Later policies can use the context without reimplementing token parsing, from Go, Python, `executionCondition`, analytics, the traffic log and traces.
- G7. With no new configuration, every request behaves as it does today. The new context is filled with structural facts and `unknown` types. The deliberate exceptions, all announced in §6.4, are: the parameter isolation in D3; jwt-auth key managers tried in configuration order; `executionCondition` validated at deploy time (D20); and analytics taking `auth.*` from the newest authenticated layer that carries the caller context. Analytics also gains the new caller fields, including `actor_id` and `actor_chain` (whether these two are exported by default is pending, §6.4).

### 1.2 Non-goals (this increment)

- N1. **Allow or deny by caller type, tier or chain depth.** This is "Agent Access Control" (roadmap rank 4), and it consumes this context.
- N2. **Human approval.** This is "Human-in-the-Loop Authorization" (rank 5). It is a separate, later feature.
- N3. **DPoP, the `typ` check and token binding.** These are "Credential Protection & Revocation" (rank 3).
- N4. **Sending the caller context to the backend.** This is the P1 item "Actor propagation" under rank 3. `claimMappings` and backend-jwt are unchanged.
- N5. **Classifying callers of non-token authentication** (api-key-auth, basic-auth, mtls-auth). Their auth layers carry no caller. Readers then see `unknown` (§3.2.4).
- N6. **Minting delegated tokens**, for example adding `actor_token` to oauth2-token-exchange.
- N7. **Unifying the existing 401/403 bodies** with `.claude/rules/error-handling.md` directive 4 (`jwtauth.go:2923-2976` already diverges). This feature adds no new failure body.
- N8. **Dotted paths in jwt-auth's existing `claims`, `requiredClaims` and `claimMappings`.** The new rules have their own path syntax (D7).
- N9. **Migrating JWKS fetch and introspection to the shared HTTP client.** Only the new lookup uses it (§3.1).
- N10. **Agent-registry lookups for IdPs whose registry is not addressable by a token claim as one path segment.** Keycloak's client registry needs the client UUID, and no Keycloak token carries it. Such IdPs are classified by claim rules only (§7.5).
- N11. **Caller identity on LLM proxy and LLM provider traffic.** These routes are secured by API keys only, and an API key names an application, not an agent or a user, so their callers stay `unknown` (N5). Findings and the options that would change this are in [llm-traffic.md](llm-traffic.md).

### 1.3 Drawbacks

- The SDK `AuthContext` grows by one field. The Python bridge, the CEL environment (now shared with the controller), analytics and the traffic log must all learn it.
- The optional lookup puts an outbound call on the request path for the first request of each unseen party. It is bounded (§3.9), but it is new latency and a new dependency.
- Operators write claim rules per IdP. A wrong rule mislabels callers. The `unknown` default and per-rule observability (§3.7) contain this, but cannot remove it.
- D3 changes behaviour for API YAML that sets operator-only parameters. This is deliberate and announced (§6.4).
- Doing nothing keeps every downstream agent capability (access control, approvals, loop detection, cost governance) blocked, or forces each one to re-parse tokens differently.

---

## 2. Decisions

| # | Decision | Chosen | Rejected |
|---|---|---|---|
| D1 | Where the caller context is built | **Inside the existing authentication policies**, from the verified token they hold | A separate `caller-context` policy; a system policy |
| D2 | Where the per-IdP rules live | **Operator configuration, per key manager / introspection provider**; never API parameters | Per-API params; a global table keyed by issuer |
| D3 | API params versus operator params | **The engine passes an API param to a policy only if the policy's `parameters` schema declares it.** Every other API param is dropped, logged and counted. The gateway builder emits the declared name lists. | Today's override (`registry.go:65-79`); a denylist of system-only names; rejecting the deployment |
| D4 | Shape of the context in the SDK | **One new pointer field `AuthContext.Caller *CallerContext`** | Flat fields on `AuthContext`; strings in `Properties` |
| D5 | Which actor counts for access | **Only the acting party** (the outermost `act`, or the synthesised actor of D19) fills `Caller.Actor`. Inner actors fill `ActorChain` and are informational (RFC 8693 section 4.1): they are never typed or looked up (D23) and never become the actor. The RFC 8693 profile ends there. Actor-history facts (`ExternalInChain`, the `externalInChain` tier condition of D7 and D8, `Depth`, `Truncated`, and claim paths into a nested `act`) are a gateway extension: always reported, used for access only by the operator's choice, and never described as RFC 8693 behaviour. Tiers are first-match labels, so using history only to add caution (threat A5) is guidance, not an invariant the gateway enforces | Every hop; the innermost hop |
| D6 | Type when nothing says | **`unknown`**, never inferred from token shape. Order: the type mapping (D24), then claim rules, then lookup, then `unknown`. A type taken from a registry 404 (`notFoundMeans`) is allowed only by explicit operator choice, and its source is `lookup_not_found`, distinct from every other source. | "No marker = user"; "has `act` = agent"; "unmatched actor = agent"; an unmarked 404 inference |
| D7 | Rule and claim-path syntax | **One condition grammar** for subject rules, actor rules and tiers: `claim` is a claim path (a JSONPath subset from the token root, D22), with exactly one test (`values` / `pattern` / `present`; tiers also accept `externalActor` / `externalInChain`) | Dotted strings; full JSONPath; CEL over claims |
| D8 | What a trust tier may read | **Only verified token claims** and the structural facts `externalActor` / `externalInChain` | Lookup results; request headers |
| D9 | The lookup | **Generic, per key manager and per party.** An HTTP GET on a URL template whose `{id}` is a whole path segment. The id comes from a configured claim path (D22). A 200 JSON object gives the `foundMeans` type; there is no typed-field form (D25). Calls go through a per-call no-redirect, size-capped wrapper over the engine's shared client. | Vendor-specific code; introspection as lookup; no lookup |
| D10 | Lookup failure | **The party stays `unknown`** with a recorded outcome. The request continues; no new response | Deny (401/503); fall back to a type |
| D11 | Malformed or over-deep `act` | **Never hidden, never denied.** Malformed: `Delegated=true`, actor `Malformed`, type `unknown`. Deeper than 10 levels: truncated, with `ChainTruncated=true` | 401; ignore the bad `act` |
| D12 | External actor | **`External=true` when the actor's normalised `iss` differs from the token's.** An external actor is never looked up. When `act.iss` is absent, the actor is taken to come from the token's issuer (D26). | Always look up; always assume same issuer |
| D13 | Caching | **Claim-derived facts are stored with the verdict / introspection cache entry.** Lookup answers live in a cache owned by the compiled key-manager config. The lookup runs on every request, after every token check has passed. | Recompute on every hit; store lookup answers in the verdict |
| D14 | Invalid `caller` config | **The key manager is *refused*. It stays selectable, and any token that selects it fails** (jwt-auth: 401, fault 900900; opaque-token-auth: that provider fails with its existing configuration fault 960000). Tokens never fall through to another key manager. The refusal is logged and exposed as a gauge. | Refuse engine start; drop the key manager (fall-through); ignore the bad rule |
| D15 | Consumer surfaces | **Go + Python `AuthContext.Caller`; CEL `caller.*`; analytics keys; traffic-log `$ctx:caller.*`; span attributes; engine metrics** | `Properties` strings only; backend headers (N4) |
| D16 | Metrics from inside a policy | **The engine derives counters from `Caller` after each policy. Lookup duration goes through a one-shot exported observer, `callerctx.SetObserver`, that only the engine sets.** | An SDK metrics API; no metrics |
| D17 | Versioning | **Additive minor bumps:** SDK; jwt-auth v1.7.1→v1.8.0; opaque-token-auth v1.1.1→v1.2.0; mcp-auth v1.5.2→v1.6.0. A policy that sees parameter isolation inactive disables the lookup (D3, S17). | New major versions; a feature flag |
| D18 | Key managers that can verify the same token | **Selection follows config order. Two key managers that can both verify a token (same normalised `issuer`, or either `issuer` empty) MUST have identical `caller` blocks; otherwise both are refused (D14).** | Random map order (today); first-match with differing rules |
| D19 | IdPs without `act` (Entra Agent ID) | **`caller.actorFromClaims`:** when the token has no `act` and the conditions hold, the gateway builds a one-level actor from a claim path (for example `$.azp`, D22). It is marked `Synthesised=true`. | Not supporting such IdPs; treating `azp` as an actor for every IdP |
| D20 | When `executionCondition` is checked | **At deploy time, by the controller, against the same CEL environment as the engine** (shared declarations package). The engine also caches compile failures. | Request-time compilation only (today) |
| D21 | Which auth layer describes the request | **The newest authenticated layer that carries a `Caller` (`CallerLayer`).** `Caller` itself is the marker: only jwt-auth, mcp-auth and opaque-token-auth set it, on every success. A later layer without one (api-key-auth, basic-auth, mtls-auth, a backend credential from aws-authentication or oauth2-generator, a failed check) does not hide it. Analytics and the traffic log take `auth.*` from that same layer, so one record never pairs one layer's principal with another layer's caller; when no layer carries a `Caller`, `auth.*` keeps the earlier behaviour (the latest authenticated layer with a subject) and no `caller.*` is reported. | The first authenticated layer from the head, `unknown` when it has no `Caller`; a separate `CallerExtracted` flag on `AuthContext`; falling back to the newest authenticated layer when none carries a `Caller` |
| D22 | Claim-path syntax | **A JSONPath subset string from the token root:** `$` followed by 1–8 names, each `.name` (`[A-Za-z0-9_-]+`) or `['name']` / `["name"]`, for example `"$.sub_type"`, `"$.act.sub_type"`, `"$['https://example.com/roles']"`. Wildcards, filters, array indexes and `..` are refused at compile time. It applies to every condition `claim`, `actorFromClaims.claim`, type-mapping `claim` (D24) and lookup `idClaim`. For opaque-token-auth, `$` is the introspection response. Replaces the array-of-segments form of D7. | An array of segments; dotted strings without `$`; full JSONPath |
| D23 | Base object of rules, and typing of inner actors | **No `in` key: every path reads from the token root**, so actor rules name `act` explicitly (`$.act.sub_type`). Actor mappings and rules type only the acting party (`Caller.Actor`). Inner actors stay `unknown` / `none` and are never looked up. A config that sets `in` is refused as an unknown key. | A base object that depends on the block a rule sits in (`in = "token"`); typing inner actors against their own `act` object |
| D24 | Single-claim type mappings | **`caller.subjectType` and `caller.actorType`:** `{ claim = "<path>", agent = [...], application = [...], user = [...] }`. `claim` is required, with at least one list; each list holds 1–64 non-empty strings; a value may appear only once, under one type. The mapping is tried first and the rules only when it gives no type. Scalars compare by the condition string form; a list claim gives a type only when every listed element it holds maps to the same type. Source `claim`. | A default where values equal the type names; refusing a mapping and rules together for one party; rules only |
| D25 | How a lookup 200 gives a type | **`foundMeans` only**, required when the lookup is enabled and validated when present even if disabled. `typeField` / `typeValues` are removed (refused as unknown keys). Default `subject.idClaim` is `$.sub`, `actor.idClaim` is `$.act.sub`, both from the token root. | `typeField` / `typeValues` for mixed registries |
| D26 | An actor whose `act` has no `iss` | **Taken to come from the token's issuer**: not external, can be looked up. No setting; `caller.actorIssuer` is removed (refused as an unknown key). A token without `iss` still skips the actor lookup (`skipped_no_issuer`). | `actorIssuer = same \| unknown` per key manager |
| D27 | A single "who is calling" condition variable | **`caller.ActingType`**: the acting party's type (actor if any, else subject), one of the four types, `unknown` without a caller context. `caller.Involves` and the `Involves()` / `involves()` helpers are removed. | `caller.Involves` (`agent` / `unknown` / `none` over every party) |
| D28 | Where authorization decisions are recorded | **On the existing signals only**: the decision metric, policy spans, analytics keys and traffic-log variables, including a per-request list of every decision with its details. No `[audit_logging]` section, audit sinks or audit metrics | A separate audit log with its own sinks, queue, event filter and pseudonymous-id mode |
| D29 | What the engine reads into a decision | **Only what the policy reports, and the fault it returns.** A fault adds a deny; a challenge exists only when a policy reports one. Details are reported in the decision list and never promoted to fields of their own | Reading the response's `WWW-Authenticate` error to infer a challenge; dedicated analytics and traffic-log fields for chosen detail keys (an approval type and request hash) |
| D30 | The SDK shape of the caller | **The caller is complete: it carries the subject's id and issuer (`Subject`, `Issuer`, copied from its layer by `callerctx.Attach`). Facts are fields; values worked out from them are methods named like the CEL variables (`ActingType`, `Agent`, `User`, `ExternalActor`, `Delegation`); Python exposes them as properties. Every closed value set is a named type with constants (`CallerType`, `TypeSource`, `Delegation`, `LookupOutcome`, `DecisionOutcome`, `callerctx.LookupAuthType`); Python uses `str` enums. Policies need only `ResolveCaller`.** | Reading the subject id from the layer and passing it to `AgentID(subject)`; storing the worked-out values as fields; `GetX()` getters on exported fields; plain `string` fields with untyped constants |

The rationale for each decision, including what was rejected and why, is in Appendix A.

---

## 3. Implementation

### 3.1 What the platform gives us, and what we must establish ourselves

| Fact | Evidence | Consequence |
|---|---|---|
| `AuthContext` is set only by policies; the kernel creates it nil. | `api-platform/gateway/gateway-runtime/policy-engine/internal/kernel/execution_context.go:2028-2044` | A client cannot forge it; S1 keeps it so. |
| Auth policies prepend nodes (`Previous`); mcp-auth and mcp-authz mutate the head in place. | `jwtauth.go:2831-2843`; `gateway-controllers/policies/mcp-auth/mcp-auth.go:1031-1033`; `gateway-controllers/policies/mcp-authz/mcp-authz.go:685-688` | Readers resolve the caller from the chain (§3.2.4, D21). |
| jwt-auth's verdict cache is process-wide, keyed by hash(config fingerprint ‖ token). A cache hit does not know which key manager verified the token. | `jwtauth.go:195-234,495-554,219-221,2414-2421` | Derived facts and the key-manager name are stored in `cachedVerdict`. Compiled lookup config is found by (config digest, key-manager name) (§3.4.3). |
| Key-manager selection iterates a Go map (random order) when issuers collide, and in lenient mode. A key manager whose config fails is skipped with `continue`. The 900900 fault appears only when none survive. | `jwtauth.go:733-743,747-757,770-786,2510-2519,2571-2578,2611-2613` | D18 makes selection ordered. D14 needs a *refused* state, because dropping a key manager lets tokens fall through to a sibling. |
| opaque-token-auth parses providers once (`sync.Once`). One provider error fails the whole list with fault 960000. | `opaquetokenauth.go:540-600,178-181` | The `caller` block is compiled per provider, so only that provider is refused (§3.4.4). |
| System parameters are resolved from `config.toml`, then API params override any key of the same name. jwt-auth and mcp-auth accept unknown params. mcp-auth forwards its params verbatim to jwt-auth. | `api-platform/gateway/gateway-runtime/policy-engine/internal/registry/registry.go:65-117`; `jwt-auth/policy-definition.yaml:8-13`; `mcp-auth.go:967-977` | Today an API author can replace `keyManagers` or resize the shared cache. Fixed by D3. |
| At runtime the engine has neither schema. The builder emits only `SystemParameters` *default values*, and drops undefaulted properties. | `api-platform/gateway/gateway-builder/templates/plugin_registry.go.tmpl:52-60,71-79`; `gateway-builder/internal/discovery/schema.go:149-170` | D3 needs a builder change that emits the declared name sets (§3.4.2). |
| Policies are fetched with `@v1` and `go get`, so the build's dependency resolution (MVS) can link a new policy into an older engine, and a new jwt-auth into an old mcp-auth. | `gateway-builder/internal/policyengine/gomod.go:61-117`; `api-platform/gateway/build.yaml:45-46,57-58` | A new policy MUST detect whether the engine isolates parameters (S17). §6.2 lists the skew rows. |
| Resolved system parameters are not schema-validated at runtime. | `api-platform/gateway/gateway-controller/pkg/config/policy_validator.go:572-595` | `caller` is validated in Go (§3.3.6). |
| The config resolver logs every resolved `${config…}` value at debug level. The admin config dump prints merged params and redacts only values that arrive through xDS. | `.../internal/registry/config_resolver.go:108-112`; `.../internal/admin/dumper.go:179-189`; `.../internal/xdsclient/handler.go:642-653`; `.../internal/kernel/mapper.go:279,307` | Lookup secrets would leak. Both are fixed here (§3.4.2, S9). |
| The engine's shared HTTP client has timeouts. It follows redirects, caps responses at 10 MiB by default, and checks schemes only when the destination guard is on (off by default). | `api-platform/httpkit/httpclient/client.go:268-291,368-397`; `api-platform/sdk/core/utils/httpclient.go:48-75`; `api-platform/gateway/gateway-controller/pkg/config/config.go:1440-1463` | The lookup wraps it per call: no redirects, 64 KiB cap, its own scheme and URL checks (§3.3.3, S5). |
| `executionCondition` is compiled lazily on the request path; compile failures are not cached. The controller does no CEL validation. | `.../internal/pkg/cel/evaluator.go:607-627`; `.../internal/executor/chain.go:115-124`; `.../internal/kernel/execution_context.go:1026-1036` | D20 adds deploy-time validation and caches compile failures. |
| mcp-auth authenticates in the request-*body* phase on legacy routes (no operation resolver). | `mcp-auth.go:532-546,567-628` | Header-phase consumers there see `unknown` (§3.5). |
| mcp-auth's own `parseKeyManagers`, used for the protected-resource metadata (PRM), requires `issuer`. | `mcp-auth.go:347-372` | Unchanged: `issuer` stays required for mcp-auth (§3.4.5). |
| Policies can set span attributes. They cannot register metrics. | `gateway-controllers/policies/mtls-auth/mtlsauth.go:759-790`; `.../internal/metrics/metrics.go:30,103-500` | D16. |
| Analytics exports fixed auth keys. The traffic-log `$ctx:auth.*` variables are read from analytics event properties. | `api-platform/gateway/system-policies/analytics/analytics.go:44-52,632-680`; `.../internal/analytics/publishers/global_properties.go:212-221,384-394` | Every new traffic-log variable needs an analytics key (§3.7). |
| The Python bridge translates every `AuthContext` field and fails closed. | `.../internal/pythonbridge/translator.go:357-405` | `Caller` is added (S14). |
| `SharedContext.AgentID` already means the A2A Agent artifact. | `api-platform/sdk/core/policy/v1alpha2/context.go:129-133` | The new type is `CallerContext`, not `Agent…`. |
| The policy-engine `ext_proc` message timeout defaults to 60 s. | `api-platform/gateway/configs/config-template.toml:615` | The lookup budget (500 ms, max 2 s) is far inside it. |

### 3.2 The caller context model

#### 3.2.1 Fields (SDK, `sdk/core/policy/v1alpha2/auth_context.go`)

```go
type AuthContext struct {
    // ... existing fields unchanged ...
    // Caller is set by jwt-auth, opaque-token-auth and mcp-auth on every layer they
    // authenticate. Nil on layers written by other policies. Read it through ResolveCaller.
    Caller *CallerContext
}

type CallerType string // CallerTypeUser, CallerTypeAgent, CallerTypeApplication, CallerTypeUnknown
type TypeSource string // TypeSourceClaim, TypeSourceLookup, TypeSourceLookupNotFound, TypeSourceNone

// Known maps any value outside the constants ("" included) to unknown / none. CEL, metrics,
// spans, analytics and the Python enums all report these, so they never disagree.
func (t CallerType) Known() CallerType
func (s TypeSource) Known() TypeSource
type Delegation string // DelegationDirect, DelegationDelegated, DelegationSynthesised, DelegationTruncated, DelegationMalformed

// The caller: the parties behind the request, the subject and the actor if someone acts for it.
type CallerContext struct {
    Subject           string        // the subject's id: the layer's Subject (callerctx.Attach)
    Issuer            string        // the token's issuer: the layer's Issuer (callerctx.Attach)
    SubjectType       CallerType
    SubjectTypeSource TypeSource
    Actor             *ActorInfo    // the acting party; nil = direct call
    ActorChain        []ActorInfo   // inner actors, outermost first, excluding Actor; reporting only
    Delegated         bool          // the token carries a non-null act, or D19 synthesised an actor
    DelegationDepth   int           // 0 direct; 1 + len(ActorChain) when Actor != nil (capped)
    ChainTruncated    bool          // act nesting exceeded MaxDelegationDepth
    ExternalInChain   bool          // any actor (outer or inner) has External=true
    TrustTier         string        // "" when no tier matched
    KeyManager        string        // key manager / introspection provider that verified the token
    SubjectLookup     LookupOutcome // "" when no lookup was attempted
}

type ActorInfo struct {
    Subject     string        // act.sub (or the D19 claim value)
    Issuer      string        // act.iss, "" if absent
    ClientID    string        // act.client_id, "" if absent
    Type        CallerType
    TypeSource  TypeSource
    External    bool          // see §3.2.2 step 2
    Malformed   bool          // act was not an object with a non-empty string sub
    Synthesised bool          // built by caller.actorFromClaims (D19)
    Lookup      LookupOutcome // outermost actor only
}

// LookupOutcome is one of: "", hit, fetched, not_found, error, timeout, shed, breaker_open,
// skipped_external, skipped_no_issuer, disabled.
type LookupOutcome string

const MaxDelegationDepth = 10

// Methods (pointer receivers, nil-safe), worked out from the fields (D30). Each returns the
// same value as the caller.* variable of the same name.
func (c *CallerContext) ActingType() CallerType // (Actor.Type if Actor != nil, else SubjectType).Known(); nil reads as unknown
func (c *CallerContext) Agent() string          // Actor.Subject if the actor is an agent, else Subject if the subject is, else ""
func (c *CallerContext) User() string           // Subject if SubjectType is user, else ""
func (c *CallerContext) ExternalActor() bool    // Actor != nil && Actor.External
func (c *CallerContext) Delegation() Delegation // malformed > truncated > synthesised > delegated > direct
func (c *CallerContext) Clone() *CallerContext  // deep copy
```

`Decision.Outcome` is a `DecisionOutcome` (`DecisionAllow`, `DecisionDeny`, `DecisionChallenge`). Values written to Metadata, analytics, metric labels and span attributes are converted to plain strings at that boundary, because those consumers read strings.

#### 3.2.2 Derivation

Steps 1–6 run once per verdict / introspection cache miss and are stored with the entry. Step 7 runs on every request, and only after every existing token check passes (audience, scopes, claims).

1. **Chain.** Read `act` from the verified claims, or from the raw introspection response.
   - **Absent or JSON `null`.** `Delegated=false`.
   - **Otherwise.** `Delegated=true`. Walk `act`, `act.act`, and so on.
     - A level that is an object with a non-empty string `sub` becomes an `ActorInfo`. The first one is `Actor`; the rest form `ActorChain`.
     - A string level is kept as `{Subject: <string>, Malformed: true}`. WSO2 IS impersonation tokens use this shape.
     - Any other shape (a number, an array, an object without a non-empty string `sub`) is kept as `{Malformed: true}`: as `Actor` at the first level, as the last `ActorChain` entry at a deeper level. A malformed level counts toward `DelegationDepth` and ends the walk. It never sets `ChainTruncated`.
     - Past 10 levels, the walk keeps 10 and sets `ChainTruncated=true`.
   - **No `act`, with `caller.actorFromClaims` configured (D19).** If its conditions hold and its `claim` resolves to a non-empty string that differs from `sub`, the gateway builds `Actor = {Subject: <value>, Synthesised: true}` and sets `Delegated=true`, depth 1.
2. **External.**
   - Issuers are normalised by removing one trailing `/`; otherwise the comparison is exact.
   - Let `tokIss` be the token's `iss`. For opaque tokens, use `raw["iss"]`, else the provider's `issuer`; opaque-token-auth also puts this value on the auth context's `Issuer`, so the caller's `Issuer` is the issuer actors were compared with.
   - For each actor:
     - `act.iss` present and differs from `tokIss` → `External=true`.
     - `act.iss` absent → `External=false`: the actor is taken to come from the token's issuer and can be looked up (D26).
     - `tokIss` empty → `External=false` and outcome `skipped_no_issuer`.
   - `ExternalInChain` is true if any actor is external.
3. **Subject type.** The `caller.subjectType` mapping is tried first (D24). If it gives no type, `caller.subject` rules are evaluated in order, and the first match gives the type. Either way the source is `claim`. If neither gives a type, the type is provisionally `unknown`, source `none`. Every path is read from the token root (D22).
4. **Actor types (D23).**
   - The acting party (`Actor`) is typed by the `caller.actorType` mapping, then by `caller.actor` rules in order, exactly as in step 3. Their paths are read from the token root, so a condition on the actor's own claims names `act` (`$.act.sub_type`); for a synthesised actor (D19), which has no `act` object, they test top-level claims.
   - `ActorChain` entries are never typed: they stay `unknown`, source `none`, and are never looked up.
   - A malformed actor stays `unknown`.
5. **Tier.** `caller.trustTiers` are evaluated in order. The first tier whose conditions all hold gives the tier. Otherwise the tier is `""`.
6. **Store.** The results of steps 1–5 and `KeyManager` are stored with the cached entry (D13).
7. **Lookup.** This runs after every check has passed. It covers the subject, and the outermost actor when that actor is neither external nor `skipped_no_issuer`. A party is looked up when:
   - its type is still `unknown`;
   - `caller.lookup` is enabled and has a table for that party;
   - parameter isolation is active (S17; otherwise the outcome is `disabled`);
   - its id, read from the party's `idClaim`, passes S6.

   The two parties run in parallel under one shared deadline, `lookup.timeout`. The request waits for the lookup's own credential token within the same deadline, but the token fetch itself runs detached with its own 5 s budget, so a token endpoint slower than `lookup.timeout` still yields a cached token for later requests. For each party, the answer and its outcome are recorded (§3.3.3).
8. The policy attaches the result to the layer it creates with `callerctx.Attach(layer, caller)`, which sets `layer.Caller` and copies the layer's `Subject` and `Issuer` into the caller, so the two never disagree (D30).

#### 3.2.3 Worked examples

The rules are those in §3.3.5. Tokens are shown decoded, with only the relevant claims.

| # | Token claims | Result |
|---|---|---|
| E1 | ThunderID user, no `act`: `{sub: "u-alice"}` | No subject rule matches. With a subject lookup, a 404 gives `user` (`lookup_not_found`). Without one, `unknown`. Depth 0. |
| E2 | ThunderID agent's own token: `{sub: "ag-travel", sub_type: "agent"}` | `agent` (`claim`), depth 0 |
| E3 | ThunderID on behalf of a user: `{sub: "u-alice", act: {sub: "ag-travel"}}` | Actor `ag-travel`: lookup 200 gives `agent` (`lookup`). Subject `user` (`lookup_not_found`) if subject lookup is on, otherwise `unknown`. Depth 1. |
| E4 | Auth0: `{sub: "auth0\|alice", sub_profile: "user", act: {sub: "agt_7Hq…", sub_profile: "ai_agent", client_id: "c1"}}` | Subject `user` (`claim`); actor `agent` (`claim`); no lookup; depth 1 |
| E5 | `{sub: "u-alice", act: {sub: "ag-planner", act: {sub: "ag-booker"}}}` | Actor `ag-planner`; ActorChain `[ag-booker]`, type `unknown` / `none` (D23); depth 2. Only `ag-planner` is the acting party. |
| E6 | `{sub: "u-alice", iss: T, act: {sub: "ag-x", iss: "https://other.example"}}` | Actor `External=true`, `skipped_external`, `ExternalInChain=true`; tier `external` |
| E7 | `{sub: "u-alice", act: 42}` | `Delegated=true`, actor `Malformed`, `unknown`; request continues |
| E8 | ThunderID: `{sub: "svc-batch", sub_type: "application"}` | `application` (`claim`) |
| E9 | Any token from a key manager with no `caller` block | Subject `unknown`, chain filled structurally, tier `""` |
| E10 | ThunderID client-credentials token whose `sub_type` an admin removed: `{sub: "app-legacy"}` | Subject lookup 404 gives `user`, source `lookup_not_found`. This is a mislabel that consumers can see and exclude (`caller.SubjectSource`). |
| E11 | Entra Agent ID on behalf of a user (v2): `{sub: "<pairwise>", azp: "<agent app id>", idtyp: "user", xms_act_fct: "11", xms_sub_fct: "…"}` | With `actorFromClaims = {claim = "$.azp", match = [{claim = "$.idtyp", values = ["user"]}, {claim = "$.xms_act_fct", pattern = "(^\| )11( \|$)"}]}`, actor `<agent app id>`, `Synthesised`, typed `agent` by an actor rule on the top-level `$.xms_act_fct`; depth 1. The agent's app-only token (`idtyp: "app"`, `11` in both facet claims) gets no actor, and a subject rule on `$.xms_sub_fct` (`11` or `13`) types its subject `agent`. An agent user account token (`idtyp: "user"`, `13` in `xms_sub_fct`) gets an actor and an `agent` subject. v1 tokens carry the client in `appid`, so they need `claim = "$.appid"`. Entra emits `idtyp` in user tokens only with the `idtyp` optional claim and `include_user_token` |
| E12 | `{sub: "u-alice", act: {sub: "ag-local", act: {sub: "ext-1", iss: "https://other.example"}}}` | Actor `ag-local` (not external); `ExternalInChain=true`, so the tier rule `externalInChain` matches |

#### 3.2.4 Reading the context: `ResolveCaller` (D21)

```go
// CallerLayer returns the layer the caller came from: the newest authenticated layer, walking
// from the head through Previous (at most 64 layers), whose Caller != nil. Nil if none.
func CallerLayer(ac *AuthContext) *AuthContext

// ResolveCaller returns a copy of CallerLayer(ac).Caller and ok=true. With no such layer (not
// authenticated, or only by api-key-auth, basic-auth or mtls-auth) it returns the all-unknown
// context (SubjectType "unknown", no Subject, nil Actor, depth 0, tier "") and ok=false.
func ResolveCaller(ac *AuthContext) (c CallerContext, ok bool)
```

The CEL bindings, the engine's caller metrics and spans, analytics, the traffic log and the Python SDK (`caller_layer`, `resolve_caller`) MUST use these. A policy needs only `ResolveCaller`; `CallerLayer` is for gateway code that reports the whole layer. Analytics took `auth.*` from the latest authenticated layer with a non-empty `Subject`. When a layer carries a `Caller`, analytics now takes `auth.*` from `CallerLayer`, leaving a missing subject absent rather than borrowing another layer's (an introspection result without `sub` behind an earlier `jwt-auth`); the traffic log's `auth.authenticated` is then true from the auth type. When no layer carries a `Caller` (`api-key-auth` only), `auth.*` keeps the earlier behaviour, so existing output does not change (§8.17).

### 3.3 Operator configuration

The new block is `caller`, an optional table on each item of:
- `policy_configurations.jwtauth_v1.keymanagers` (jwt-auth and mcp-auth);
- `policy_configurations.opaquetokenauth_v1.introspectionproviders` (opaque-token-auth).

It is a system parameter only (D2, D3).

#### 3.3.1 Conditions and rules

A **condition** has `claim` plus exactly one test:

| Field | Type | Meaning |
|---|---|---|
| `claim` | string, a claim path (D22) | A JSONPath subset from the token root: `$` followed by 1–8 names, each `.name` (`[A-Za-z0-9_-]+`) or `['name']` / `["name"]`. Examples: `"$.sub_type"`, `"$.act.iss"`, `"$['https://example.com/roles']"`. A name that contains dots, slashes or other characters is written in brackets. Wildcards, filters, array indexes and `..` are refused. A path that meets anything but an object before its last name does not resolve. For opaque-token-auth, `$` is the introspection response. |
| `values` | array of 1–64 non-empty strings | Holds when the value equals one of them, case-sensitive. A list value holds when any element equals any value. Numbers are compared as `strconv.FormatFloat(v,'f',-1,64)` (so `42`, `1.5`); integers above 2^53 lose precision and MUST NOT be matched as numbers. Booleans compare as `true` / `false`. |
| `pattern` | string, 1–256 chars, RE2 | Holds when the regex matches anywhere in the value; it is not anchored. A list value holds when any element matches. For space-separated values, use `(^| )word( |$)`. |
| `present` | `true` | Holds when the path resolves to any non-null value, including `""`, `[]`, `false` and `{}`. |
| `externalActor` | `true` (**tiers only**, no `claim`) | Holds when the acting party has `External=true`. |
| `externalInChain` | `true` (**tiers only**, no `claim`) | Holds when `ExternalInChain=true`. |

A path that does not resolve, or that resolves to an object, never satisfies `values` or `pattern`.

A **rule** is `{ type = "user"|"agent"|"application", match = [ <condition>… ] }`. It holds 1–8 conditions, ANDed. Lists are evaluated in order, and the first match wins. Every path reads from the token root (D23); there is no `in` key.

| Block | Types | Max entries |
|---|---|---|
| `caller.subject` | the subject | 32 |
| `caller.actor` | the acting party only; conditions on its own claims name `act` (`$.act.sub_profile`) | 32 |
| `caller.trustTiers` | names the tier | 32 |

All three read the token root (or the introspection response). Inner actors are never typed (D23).

A **type mapping** (D24) types one party from one claim:

```toml
[policy_configurations.jwtauth_v1.keymanagers.caller.subjectType]   # or caller.actorType
claim       = "$.sub_type"
agent       = ["agent"]
application = ["application", "service"]
user        = ["user"]
```

| Key | Type | Meaning |
|---|---|---|
| `claim` | claim path, required | The claim that holds the type. |
| `agent`, `application`, `user` | arrays of 1–64 non-empty strings; at least one | The values that mean that type. A value may appear only once, under one type. Values are always listed explicitly; there is no default where a value equals the type name. |

`caller.subjectType` types the subject and `caller.actorType` the acting party. The mapping is tried before the rules of the same party; the rules run only when it gives no type. A scalar is compared in the same string form as a condition (case-sensitive; numbers in shortest decimal form, booleans as `true` / `false`). A list claim gives a type only when every listed element it holds maps to the same type: `["agent", "beta"]` gives `agent`, `["agent", "user"]` is ambiguous and gives none. An unlisted value, a missing claim or an object gives none. A party typed by a mapping has source `claim`.

A **trust tier** is `{ name = "^[a-z0-9-]{1,64}$", match = [ <condition>… ] }`. Names are unique within a key manager, and `none` is reserved: metrics and decisions use it for a caller that matched no tier.

#### 3.3.2 Other `caller` keys

| Key | Type / default | Meaning |
|---|---|---|
| `actorFromClaims.claim` | claim path | D19. The claim whose string value names the actor when the token has no `act`, for example `"$.azp"`. |
| `actorFromClaims.match` | conditions (1–8) | D19. All of them must hold for the actor to be built. |
| `subjectType`, `actorType` | type mapping (§3.3.1) | D24. Tried before `subject` / `actor` rules. |

#### 3.3.3 `caller.lookup`

| Key | Type / default | Meaning |
|---|---|---|
| `enabled` | bool, `false` | Turns the lookup on. At least one of `subject` / `actor` MUST be present. When `false`, no party is looked up and no outcome is recorded (`SubjectLookup` and `Actor.Lookup` stay `""`, not `skipped_*`); the keys that are present are still validated (§3.3.6), but `url` and `auth` may be omitted. |
| `url` | string | Absolute `https` URL, with the scheme written in lowercase (`https://`). Exactly one `{id}`, which MUST be a whole path segment (`…/agents/{id}`, `…/agents/{id}/`). No query string, fragment or userinfo. |
| `subject.idClaim` | claim path, `"$.sub"` | Where the subject's id comes from, read from the token root. The presence of the `subject` table turns the lookup on for the subject. |
| `subject.notFoundMeans` | one of `unknown`, `user`, `application`; default `unknown` | Type on 404, with source `lookup_not_found` (D6). |
| `actor.idClaim` | claim path, `"$.act.sub"` | Where the acting party's id comes from, read from the token root (for example `"$.act.client_id"`). For a synthesised actor (D19), the id is always the actor's `Subject`. |
| `actor.notFoundMeans` | as above | Type on 404 for the outermost actor. |
| `foundMeans` | one of `user`, `agent`, `application`; required when `enabled` | The type every `200` gives (D25). A `200` whose body is a JSON **object** gives this type. A `200` with an array, an empty body or non-JSON gives `error`. Validated when present even if the lookup is disabled. |
| `auth.type` | one of `none`, `bearer`, `client_credentials`; default `none` | How the gateway authenticates to the registry. Each type takes only its own keys: `none` none, `bearer` only `token`, `client_credentials` only the keys in the rows below. Every `auth` value is a string. |
| `auth.token` | string | For `bearer`. MUST come from `{{ env }}` / `{{ file }}` interpolation (S9). |
| `auth.tokenUrl`, `auth.clientId`, `auth.clientSecret`, `auth.scope` | strings | For `client_credentials`. `tokenUrl` follows every rule for `url` except `{id}`. `clientSecret` follows the `auth.token` rule. |
| `auth.resource`, `auth.audience` | strings, optional | For `client_credentials`: sent as the `resource` (RFC 8707) and `audience` form parameters of the token request, only when set. `resource` must be an absolute URI without a fragment; `audience` a single line of at most 512 characters. ThunderID issues `org:agent:view` only for its system resource; Auth0 requires `audience`. |
| `timeout` | duration, `500ms`, 50ms–2s | One deadline for the whole lookup step of a request: waiting for the credential token plus both parties in parallel. The token fetch itself has its own 5 s budget. |
| `cacheTtl` | duration, `10m`, 10s–24h | Lifetime of a `fetched` answer. |
| `negativeCacheTtl` | duration, `1m`, 0–24h | Lifetime of a `not_found` answer. Raise it when 404 is the common answer, as for users in a subject lookup. |
| `maxEntries` | int, `10000`, 100–1 000 000 | LRU bound for answers. Size it at or above the active identities per replica for each party enabled (§3.9). |

Fixed behaviour:
- **Request.** `GET`, `Accept: application/json`. The call goes through a per-call wrapper over `sdkutils.SharedHTTPClient()`:
  - a shallow copy with `CheckRedirect` returning `http.ErrUseLastResponse`, so a 3xx response gives outcome `error`;
  - an `io.LimitReader` that cuts the body at 64 KiB (`error` if it is exceeded);
  - a `context.WithTimeout` deadline;
  - an `https`-only check that does not depend on the destination guard.
- **Status handling.**
  - `200` → `foundMeans` (outcome `fetched`).
  - `404` → `not_found`.
  - Any other status, a transport error or invalid JSON → `error`.
  - Deadline passed → `timeout`.
  - `error` and `timeout` are cached for 5 s in a separate LRU of 1 000 entries per key manager, so failures never evict good answers.
- **Concurrency.**
  - Singleflight per key. The shared call runs on a context detached from the requesting client, with its own `timeout` deadline, so one client disconnecting does not fail the waiters.
  - At most 32 calls are in flight per key manager and 256 per process. Above either bound the outcome is `shed`, immediately.
- **Breaker.** After 5 consecutive `error` / `timeout` outcomes on a key manager, its lookups short-circuit to `breaker_open` for 5 s. After that window the breaker is half-open: exactly one lookup is admitted as a probe, and every other lookup still gets `breaker_open` until the probe settles. A probe outcome of `fetched` or `not_found` closes the breaker (the gauge drops to 0 then, not when the window ends). Any other outcome reopens it for another 5 s. Results of calls still in flight from before the breaker opened do not move it.
- **Credential token.** For `client_credentials`:
  - The token is cached until `fetched_at + expires_in − min(30 s, expires_in / 2)`.
  - Tokens without `expires_in`, or with a malformed one, are cached for 60 s. A numeric string is accepted. The cache time is capped at 24 h.
  - A `401` from the registry drops the cached token, so the next lookup fetches a new one.
  - The token response is capped at 64 KiB.
  - Fetches go through singleflight on the same wrapper.
- **Cache ownership.** Caches belong to the compiled key-manager object. That object's identity is (policy family, key-manager name, digest of the whole `caller` block). Two policies, or two configs, never share entries (S8).

#### 3.3.4 Where the rules are read and when they change

jwt-auth compiles the `caller` block of each key manager once per key-manager config digest. This is the same digest jwt-auth already folds into its verdict-cache fingerprint (`jwtauth.go:519-554`), so new rules never meet old verdicts. Compiled objects are held in a bounded map keyed by (digest, key-manager name). That map is how a verdict-cache hit finds the lookup config for `Caller.KeyManager`. On a miss in that map, jwt-auth re-parses only the key managers. opaque-token-auth compiles once per process, as it does for providers today, so a change needs a policy-engine restart.

#### 3.3.5 Example `config.toml`

```toml
# ---------- ThunderID (agents are not typed inside act: issue thunder-id/thunderid#7258) ----------
[[policy_configurations.jwtauth_v1.keymanagers]]
name   = "thunder"
issuer = "https://thunder.example.com/oauth2/token"
[policy_configurations.jwtauth_v1.keymanagers.jwks.remote]
uri = "https://thunder.example.com/oauth2/jwks"

  [policy_configurations.jwtauth_v1.keymanagers.caller.subjectType]
  claim       = "$.sub_type"
  agent       = ["agent"]
  application = ["application"]

  [policy_configurations.jwtauth_v1.keymanagers.caller.lookup]
  enabled    = true
  url        = "https://thunder.example.com/agents/{id}"
  foundMeans = "agent"                       # registry of agents only: 200 = agent
  actor      = { notFoundMeans = "application" }   # act on a non-agent = app with includeActClaim
  # Optional: also type users (source lookup_not_found). Costs one cached lookup per active user.
  # subject  = { notFoundMeans = "user" }
  # negativeCacheTtl = "1h"
  [policy_configurations.jwtauth_v1.keymanagers.caller.lookup.auth]
  type         = "client_credentials"        # client in the agents' OU, with permission org:agent:view
  tokenUrl     = "https://thunder.example.com/oauth2/token"
  clientId     = "{{ env \"GW_LOOKUP_CLIENT_ID\" }}"
  clientSecret = "{{ env \"GW_LOOKUP_CLIENT_SECRET\" }}"
  scope        = "org:agent:view"
  resource     = "https://thunder.example.com/mcp"   # ThunderID's system resource server

  [[policy_configurations.jwtauth_v1.keymanagers.caller.trustTiers]]
  name  = "external"
  match = [ { externalInChain = true } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.trustTiers]]
  name  = "first-party"
  match = [ { claim = "$.ouHandle", values = ["internal"] } ]

# ---------- Auth0 (needs Agent-as-Principal and agent_subject_claims = "auth0-v1" on the API) ----------
[[policy_configurations.jwtauth_v1.keymanagers]]
name   = "auth0"
issuer = "https://tenant.auth0.com/"
[policy_configurations.jwtauth_v1.keymanagers.jwks.remote]
uri = "https://tenant.auth0.com/.well-known/jwks.json"

  # sub_profile may hold several space-separated values ("service ai_agent"), so these are rules
  # with patterns, not a mapping (a mapping compares whole values); ai_agent is checked first.
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subject]]
  type  = "agent"
  match = [ { claim = "$.sub_profile", pattern = "(^| )ai_agent( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subject]]
  type  = "user"
  match = [ { claim = "$.sub_profile", pattern = "(^| )user( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subject]]
  type  = "application"
  match = [ { claim = "$.sub_profile", pattern = "(^| )(service|browser_app|native_app)( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.actor]]
  type  = "agent"
  match = [ { claim = "$.act.sub_profile", pattern = "(^| )ai_agent( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.actor]]
  type  = "application"
  match = [ { claim = "$.act.sub_profile", pattern = "(^| )(service|browser_app|native_app)( |$)" } ]
```

Notes:
- **The ThunderID example types actors through the registry.** It does not type users by default. Turning on the subject lookup labels a non-agent subject `user` with source `lookup_not_found`, which consumers can tell apart from a claim-based `user`. It also costs one cached call per active user (§3.9).
- **`foundMeans` assumes the id in the token is the registry key.** For ThunderID that means `sub` and `act.sub` must equal the `/agents/{id}` key for every grant. This is confirmed in M0 (§9.1).
- **Coverage of other IdPs.** WSO2 IS `aut` is covered by a `subjectType` mapping or subject rules. Okta `act.sub_profile` can hold several words (`"ai_agent web_app"`), so it is covered by an actor rule with the word pattern `(^| )ai_agent( |$)` on `$.act.sub_profile`, not by a whole-value mapping. Entra Agent ID is covered by `actorFromClaims` on `$.azp` (`$.appid` for v1 tokens), limited to delegated tokens by `idtyp = user` (which needs the `idtyp` optional claim with `include_user_token`) because `xms_act_fct` holds `11` in app-only tokens too, plus actor rules on the optional top-level `$.xms_act_fct` claim and subject rules on `$.xms_sub_fct` (E11). Type and tier claims must come from sources the IdP's administrators control; a signature does not prove who chose a value. The Entra registry needs the object id, so Entra lookups need `idClaim = "$.oid"`, which applies to the subject only. Keycloak is limited to claim rules (N10). The facts are in [`research-idps.md`](./research-idps.md) sections 1–6.

#### 3.3.6 Load-time validation and refusals

Validation runs in Go when a key manager is compiled. A refused key manager stays in the candidate set (D14):
- **jwt-auth.** A token that selects it, by `iss` or by a route `issuers` name, gets 401 with the existing body and fault code 900900 (`jwtauth.go:2923-2976`). If the refused key manager has an empty `issuer`, every token that reaches the wildcard or lenient step fails the same way, so nothing falls through.
- **opaque-token-auth.** A token that selects the refused provider, or that would be tried against it in order, fails with that provider's existing configuration failure: fault 960000 and the existing body (`opaquetokenauth.go:178-181,463-506`). Other providers are tried only if they come before it in order.

In both cases the policy logs at error once per digest, with the key manager and the field path and never a value, and sets the gauge `policy_engine_caller_config_invalid` (§3.7).

| Condition | Why it is refused |
|---|---|
| Unknown key anywhere under `caller` | A misspelt key would silently disable a rule. |
| A condition with zero tests or several; a `claim` (or `actorFromClaims.claim`, mapping `claim`, `idClaim`) that is not a string, lacks the leading `$`, has no name or more than 8, has an empty name, or uses a wildcard, filter, array index or `..` (D22) | Ambiguous or unresolvable; a path always names exactly one value. |
| A type mapping (D24) without `claim`, with none of `agent` / `application` / `user`, with a list that is empty, longer than 64 or holds a non-string or empty string, or with a value listed twice or under two types | Ambiguous or does nothing. |
| `externalActor` / `externalInChain` outside `trustTiers`, or combined with `claim` | They are structural facts. |
| `pattern` invalid in RE2, or longer than 256 characters | Bounded and predictable. |
| `type` or `notFoundMeans` outside its enum; `unknown` as a rule `type` | Closed enums. |
| More than 32 rules or tiers; more than 8 conditions | Bounded cost (S11). |
| Duplicate tier name, a name outside `^[a-z0-9-]{1,64}$`, or the reserved name `none` | Names are metric labels, and `none` is the label for "no tier". |
| `in` on any rule, tier or condition (an unknown key) | Every path reads from the token root (D23); a config written for the old base-object form would otherwise be read differently. |
| `actorFromClaims` without `claim` or without `match` | It would turn every token into a delegated one. |
| `lookup.enabled` with neither `subject` nor `actor`, or without `foundMeans`; `typeField` or `typeValues` anywhere (unknown keys, D25) | Lookup does nothing, or relies on a removed form. |
| `url` / `tokenUrl` not absolute `https` with a lowercase `https://` prefix; userinfo, query or fragment present; `{id}` missing, repeated or not a whole path segment | SSRF, credential hygiene and injection (S5, S6). The runtime `https`-only checks compare the raw string. |
| `auth.type` not a string; an `auth` key that does not belong to the chosen type; an `auth` value that is not a string | A key of another type would be accepted and silently ignored. |
| Any of the above, or a bad duration, `maxEntries` or `foundMeans`, in a lookup with `enabled = false` (only keys that are present; `url` and `auth` may be absent) | A mistake would otherwise surface only when the lookup is switched on. |
| `bearer` with an empty token; `client_credentials` missing a field | The lookup would always fail. |
| A duration or `maxEntries` out of range | Bounded resources. |
| **Overlap (D18).** Two key managers in the list whose normalised `issuer` is equal, or either empty, and whose `caller` blocks are not identical (both are refused) | Otherwise the rule set depends on selection order. |

A lookup secret written as a literal instead of an `{{ env }}`/`{{ file }}` reference cannot be detected after interpolation. It is not refused. S9 and the release documentation require interpolation.

### 3.4 Component walk

The critical path is gateway builder → SDK → engine → jwt-auth → mcp-auth. opaque-token-auth and analytics depend only on the SDK and the engine.

#### 3.4.1 SDK (`api-platform/sdk/core/policy/v1alpha2` and new packages)

1. `auth_context.go`, `caller_context.go`: add the §3.2.1 types and methods, `CallerLayer` and `ResolveCaller`; `callerctx.Attach`. `Clone` is a deep copy, because cached verdicts are shared across requests (`jwtauth.go:1894-1912` is the precedent).
2. New package `callerctx`, with:
   - the compiler and the refusals of §3.3.6;
   - the evaluator;
   - the chain walker, including D19;
   - the lookup (wrapper client, caches, singleflight, bounds, breaker, token fetcher);
   - `SetObserver(func(km, outcome string, d time.Duration))`. This is one-shot: a second call is ignored and logged at warn.

   All three auth policies import it.
3. `policy.ParamIsolationActive() bool`. The engine sets it at start-up through a one-shot setter. Policies read it (S17).
4. `decision.go`: `Decision`, the `DecisionAllow` / `DecisionDeny` / `DecisionChallenge` outcomes, `RecordDecision` (bounded at 8, unexported slice on `SharedContext`) and `TakeDecisions`, read by the engine (§3.7).
5. New package `celenv`, holding the CEL variable declarations, including `caller.*`. Both the engine and the controller import it (D20).

#### 3.4.2 Gateway builder, policy engine and controller (`api-platform/gateway`)

1. **Builder.** `gateway-builder/internal/discovery` collects the full property key sets of `parameters` and `systemParameters` for every policy. `templates/plugin_registry.go.tmpl` emits them as `PolicyDefinition.ParameterNames` and `SystemParameterNames`.
2. **Parameter isolation (D3).** `internal/registry/registry.go` `GetInstance` keeps from the runtime (API) params only the names in `ParameterNames`, then merges.
   - Each dropped name is logged at warn and counted in `policy_engine_policy_params_dropped_total` once per route, policy and name (not on every chain rebuild), with the name but never the value. The set of reported drops is bounded (4 096 entries; when full it is cleared).
   - `policy.ParamIsolationActive()` is set to true at start-up.
   - A policy definition built without the name lists (an older policy) keeps today's merge. Its params are not isolated, and this is logged once at start-up.
3. **Secret hygiene (S9).**
   - `internal/registry/config_resolver.go:108-112` logs the resolved value's type and length, never the value.
   - `internal/admin/dumper.go` redacts, at any depth of `spec.Parameters`, the values of keys named `clientSecret`, `token`, `bearerToken`, `password`, `secret`, `apiKey`, `privateKey` and `inline` (case-insensitive). This adds to the existing `sensitiveValues` redaction.
4. **CEL.**
   - `internal/pkg/cel/evaluator.go` takes its declarations from `celenv` and binds `caller.*` (§5.4) in every `build*EvalCtx`, from `ResolveCaller`, with zero values when there is no caller.
   - Compile failures are cached per expression.
   - The controller validates every `executionCondition` at deploy time with `celenv`. An expression that does not compile is rejected through the controller's existing policy-validation error (`policy_validator.go:572-595`) at field `spec.policies[i].executionCondition` (§5.2.2).
5. **Metrics (D16).**
   - **Snapshot.** Before each policy runs, `internal/executor/chain.go` snapshots the head `AuthContext` pointer and its `Caller` pointer.
   - **Count.** After the policy runs (header or body phase), if either pointer changed and `ResolveCaller` returns `ok=true`, the executor counts once per request per policy (§3.7).
   - **Duration.** At start-up the engine calls `callerctx.SetObserver` to feed the duration histogram.
6. **Python bridge.** `internal/pythonbridge/translator.go` and the bridge proto add `caller`, failing closed like `TypedProperties` (`translator.go:34-41`). The Python SDK adds `CallerContext` and `resolve_caller()`.

#### 3.4.3 jwt-auth v1.8.0

1. `policy-definition.yaml`: version `v1.8.0`, and the `caller` schema under `systemParameters.keyManagers.items` with `additionalProperties: false`. This is for documentation and console forms; runtime validation is in Go.
2. Key-manager handling (`jwtauth.go:2444-2609`):
   - parse into an **ordered slice** (D18);
   - compile `caller` per key manager and run the overlap check;
   - a refused key manager stays in the slice with `refused=true`.
3. Selection (`jwtauth.go:612-786`) iterates the slice in config order. If the chosen key manager is refused, the request fails with 900900 and does not continue to other candidates.
4. Verdict-cache miss (`jwtauth.go:2684-2713`): run `callerctx.Derive` (steps 1–6) and store the result in `cachedVerdict.caller`, together with the key-manager name.
5. Success path, on a cache hit or a miss, **after** the audience, scope and claim checks of `finishAuthentication` pass (`jwtauth.go:2722-2810`):
   - clone the stored caller;
   - find the compiled config by (digest, `KeyManager`);
   - run step 7;
   - set `AuthContext.Caller`;
   - set the span attributes.
6. `Properties`, `TypedProperties` and every existing error path are unchanged.

#### 3.4.4 opaque-token-auth v1.2.0

1. `policy-definition.yaml`: version `v1.2.0`, with `caller` added to `introspectionProviders.items`.
2. Provider parsing (`opaquetokenauth.go:516-588`): a `caller` compile error refuses *that provider only*. Other provider errors keep today's whole-list behaviour.
3. After a successful introspection, derive from `result.raw` and store the result in the cache entry.
4. Success path, after the audience, scope and claim checks (`opaquetokenauth.go:244-279`): clone, look up, set `Caller`.

#### 3.4.5 mcp-auth v1.6.0

1. **Version note.** The build already links mcp-auth with the newest jwt-auth v1 (MVS). Classification therefore reaches MCP routes as soon as jwt-auth v1.8.0 is built, even with mcp-auth v1.5.x (§6.2). The `go.mod` bump to jwt-auth v1.8.0 documents the dependency.
2. **Schema.** `keyManagers.items` gains `caller`, `scopeClaim`, `scopeClaimSeparator` and `applicationIdClaim`. `issuer` stays required: jwt-auth treats a key manager without one as a catch-all that accepts any `iss`, and that must not reach MCP routes.
3. **PRM parser.** Unchanged: `parseKeyManagers` (`mcp-auth.go:347-372`) still refuses a key manager without `issuer`.
4. **Forwarding to jwt-auth.** mcp-auth forwards to jwt-auth only an explicit allowlist of params: its declared `parameters` plus the system parameters it resolves. It declares jwt-auth's cache system parameters (`tokenCaching`, `tokenCacheTtl`, `negativeCacheTtl`, `cacheMaxSize`) against the same `jwtauth_v1.*` keys, so the shared cache is never rebuilt with defaults or with API-supplied sizes.
5. PRM content and the 401 challenges are unchanged.

#### 3.4.6 Analytics and the traffic log

1. `system-policies/analytics/analytics.go` `populateAuthAnalyticsMetadata` picks its layer as D21 says (`authPrincipalNode`, through `CallerLayer`) and adds the keys in §3.7.
2. `internal/analytics/analytics.go` mirrors them.
3. `publishers/global_properties.go` adds the `caller.*` variables, read from those keys, with zero defaults.

### 3.5 Composition with existing features

- **Order.** A consumer MUST run after the auth policy, and in the same or a later phase.
  - On legacy MCP routes, mcp-auth authenticates in the request-body phase. A header-phase consumer there sees `unknown`, so consumers on such routes must run in the body phase.
  - `executionCondition` is evaluated just before each policy (`chain.go:115`).
- **Multiple auth layers.** The newest authenticated layer that carries a caller describes the request (D21). For example, with jwt-auth followed by api-key-auth, the caller is the one jwt-auth built: the API-key layer carries none. If two policies that build a caller both run, the later one wins.
- **mcp-authz, opa-policy, backend-jwt, subscription-validation.** Unchanged. `act` stays in `Properties`/`TypedProperties`. opa-policy input `caller` is a follow-on.
- **Verdict cache across APIs.** Correct under D2 and D18. The rules belong to the key manager, and which key manager verifies a token is deterministic. A route's `issuers` list chooses among operator-defined key managers, and so among operator-defined rule sets. That is the existing per-API choice of trusted IdPs, and it stays an API-author choice.

### 3.6 The response this feature returns

On the data plane, this feature adds **no new response body, status or fault code**. Classification, lookup outcomes, malformed or truncated chains and unknown types never change a response (S7).

Two existing failure paths gain new triggers:
- **D14.** A refused key manager answers with 401 / 900900 (jwt-auth), or with the provider's existing 960000 failure (opaque-token-auth), and records a `deny` decision with reason `caller_config_invalid`.
- **D3.** An API param that is not declared is dropped. If an API relied on overriding an operator-only setting such as `errorMessageFormat` or `onFailureStatusCode`, its responses now follow the operator's setting. It is one of the deliberate behaviour changes listed in G7 (§6.4).

On the management plane, D20 rejects API YAML whose `executionCondition` does not compile (§5.2.2). Before, such YAML deployed and then failed on every request.

### 3.7 Observability

**Existing rails, unchanged:**
- per-policy metrics (`internal/metrics/metrics.go:103-500`);
- the per-policy span (`executor/chain.go:79-87`);
- the analytics auth keys (`analytics.go:44-52`);
- `$ctx:auth.*` (`global_properties.go:212-221`).

**New metrics:**

| Name | Type | Labels (closed sets) | Source |
|---|---|---|---|
| `policy_engine_caller_classifications_total` | counter | `policy_name`; `subject_type`; `subject_source` (claim / lookup / lookup_not_found / none); `actor_type` (4 + `none`); `actor_source` (4 + `n/a`); `trust_tier` (configured + `none`); `delegation` (direct / delegated / synthesised / malformed / truncated); `external_in_chain` (true / false: an actor issued by another IdP) | executor (§3.4.2 item 5) |
| `policy_engine_caller_lookups_total` | counter | `policy_name`; `key_manager`; `party` (subject / actor); `outcome` (all non-empty `LookupOutcome` values) | executor, from `Caller` |
| `policy_engine_caller_lookup_duration_seconds` | histogram | `key_manager`; `outcome` (fetched / not_found / error / timeout) | observer, one sample per remote call |
| `policy_engine_caller_config_invalid` | gauge (0/1) | `policy_name`; `key_manager` | set at compile |
| `policy_engine_caller_lookup_breaker_open` | gauge (0/1) | `key_manager` | breaker state changes, via the observer |
| `policy_engine_caller_lookup_cache_evictions_total` | counter | `key_manager` | unexpired answers the lookup cache dropped for room (not expiry), via the observer: a steady increase means `lookup.maxEntries` is too small. A counter rather than a size gauge: one key manager can have one cache per route that compiles it, and counts add up where sizes do not |
| `policy_engine_policy_params_dropped_total` | counter | `policy_name`; `policy_version` | registry |
| `policy_engine_authorization_decisions_total` | counter | `policy_name`; `decision` (allow / deny / challenge); `reason` (`^[a-z0-9_]{1,40}$`, at most 32 per policy, else `other`); `subject_type`; `actor_type`; `trust_tier` | executor, at the D16 point, one per decision |

**Traces.** On the auth policy's own span:
- `gateway.caller.subject_type` and `gateway.caller.subject_source`;
- `gateway.caller.actor_type` (when there is an actor);
- `gateway.caller.delegation_depth`;
- `gateway.caller.external_in_chain`;
- `gateway.caller.trust_tier`;
- `gateway.caller.lookup.outcome`.

The same span also carries `gateway.caller.delegation`, `gateway.caller.actor_source` and `gateway.caller.key_manager`. A policy that records an authorization decision adds `gateway.authorization.decision` and `gateway.authorization.reason` to its own span, together with the caller's `gateway.caller.*` type attributes (subject and actor type, trust tier, depth, lookup outcome; never the ids), so a trace search for decisions shows who each decision was about.

Subject and actor ids are not span attributes by default (S12). With `tracing.enable_caller_ids = true`, the auth span adds `user.id` (only when the subject is a user) and `gateway.caller.actor_id`; never the inner chain or token ids.

**Authorization decisions.** A Go policy reports a decision with `policy.RecordDecision(shared, policy.Decision{Outcome, Reason, Details})`: outcome `allow`, `deny` or `challenge`, a closed reason, and details that never hold request values. The SDK keeps at most 8 per policy invocation (`MaxRecordedDecisions`), at most 16 details each, and clips the reason and every detail key and value to 256 bytes. After each policy's request header or body phase, the engine takes the decisions, stamps the policy's name and version, and also derives one from the policy's rejection: a 401 or 403 carrying an authentication or authorization fault. A status without such a fault is not a decision. A derived decision is always a deny: the engine reads only the fault's type and the status, never the response or the fault's text, so a challenge is only ever one a policy reports. A rejection outside that rule is a decision only if its policy reports it: on a D14 refusal, `jwt-auth` (and `mcp-auth` through it) and `opaque-token-auth` report a deny with reason `caller_config_invalid` before they reject. A 5xx from an auth policy is an infrastructure error and is not a decision. Decisions a policy records in a response or streaming phase are discarded, with one warning per policy and phase. If the policy itself recorded a deny or a challenge, that decision explains the rejection and the fault adds nothing; it is never counted twice. Each decision feeds the metric above, the span attributes, the Metadata keys `authorization_decision`, `authorization_reason` and `authorization_policy` (so the traffic log reads `$ctx:metadata['authorization_decision']`) and the analytics keys. The single-value analytics and traffic-log fields hold the request's last decision. Every decision, with its details, is also appended to the Metadata key `authorization_decisions` (a JSON array of `{policy, policy_version, decision, reason, details}`, at most 16 entries and 16 KiB; an entry whose details do not fit keeps `details_dropped: true`, and one past either limit is left out with one warning per policy and counted in the Metadata key `authorization_decisions_omitted`, together with decisions over the SDK limit, so the request says its list is incomplete; the single-value keys still hold its last decision), exported as `wso2.authorization.decisions` (OTel, the JSON text), `metadata.authorization.decisions` (Moesif, a list) and the traffic-log variable `authorization.decisions` (a list of maps), `authorization.decisions_omitted` (int, 0 when complete). A value under that key that is not such a list is replaced. The engine gives no detail key a meaning of its own: details are reported only in this list, so no policy's vocabulary becomes a gateway field. The metric holds every decision; a policy's span holds the last decision of its invocation. Decisions over the SDK limit are dropped with one warning per policy. Python policies cannot record decisions; their rejection is recorded as a deny only when it declares an authentication or authorization fault.

**No separate audit log (D28).** Decisions are reported on the signals above only. An operator who needs an audit trail uses analytics, or the traffic log with the `authorization.*` and `caller.*` variables mapped and bodies off. The `authorization_*` Metadata keys are written by the engine after the policy runs, but a later policy can overwrite them; treat them as reporting, never as an input to an access decision.


**Access log.** The Envoy access log is unchanged.

**Analytics keys** (via `ResolveCaller`, from the layer `CallerLayer` picks; values are plain strings):
- `x-wso2-caller-subject-type`, `-subject-source`;
- `-actor-id`, `-actor-type`, `-actor-source`, `-actor-external`, `-actor-synthesised`;
- `-actor-chain` (JSON list of `{sub, iss}`);
- `-delegation-depth`, `-external-in-chain`, `-trust-tier`, `-key-manager`;
- `-delegation` (`direct`, `delegated`, `synthesised`, `truncated`, `malformed`; `CallerContext.Delegation`).

**Analytics decision keys** (set by the engine, copied into `analytics_data` on every phase, so an immediate 401 or 403 carries them): `x-wso2-authorization-decision` (`allow`, `deny`, `challenge`), `-reason`, `-policy`, `-policy-version` (the implementation that ran), `-decisions` (the decision list above) and `-decisions-omitted` (how many decisions the list misses; absent when complete). The first four hold the request's last decision; each decision rewrites all four. Exported as the OTel attributes `wso2.authorization.*` (`decisions_omitted` an integer) and `wso2.caller.delegation`, and as Moesif `metadata.authorization.*` and `metadata.caller.delegation`.

**Trace link.** The engine records the W3C trace and span ids of the request's ext_proc root span and copies them into `analytics_data` (`x-wso2-trace-id`, `x-wso2-span-id`) on every phase. The OTLP analytics record carries them in the log record's own `traceId` and `spanId` fields (the OTel log data model), Moesif in `metadata.trace_id` and `metadata.span_id`, and the traffic log as `$ctx:trace.id` and `$ctx:trace.span_id`. Ids that are not 32 and 16 lowercase hex digits, or all zero, are dropped. Absent when tracing is off; `wso2.correlation.id` stays as the fallback join key.

**Traffic-log variables.** `caller.subject_type`, `caller.subject_source`, `caller.actor_id`, `caller.actor_type`, `caller.actor_source`, `caller.external_in_chain`, `caller.delegation_depth`, `caller.delegation`, `caller.trust_tier`, `caller.key_manager`, `caller.actor_chain`, and `authorization.decision`, `authorization.reason`, `authorization.policy`, `authorization.policy_version`, `authorization.decisions` (a list of maps). Each is read from the analytics key of the same meaning. None is added to a default format.

**Logs:**
- **Debug:** one line per classification, with types, sources, depth, tier and key manager. No ids, no tokens.
- **Warn:** lookup `error`, `timeout` or breaker opening (rate-limited to 1 per key manager per 30 s, with status and outcome, never the id or the credential); a malformed or truncated chain (same rate limit); dropped params; `SetObserver` called twice.
- **Error:** a refused key manager, once per digest.

**Diagnostics.** No new endpoint. Every failure class has a metric or gauge (§8.11).

### 3.8 Failure modes and degradation

| # | Fault | Behaviour | Response | Signal | Test |
|---|---|---|---|---|---|
| F1 | Registry unreachable / 5xx / 3xx | Party `unknown`, `error`; cached 5 s in the error LRU | unchanged | lookups `{outcome=error}`, warn | §8.10 |
| F2 | Registry slower than `timeout` | Cancelled at the shared deadline; `timeout` | unchanged; ≤ `timeout` added | `{outcome=timeout}`, histogram | §8.10 |
| F3 | In-flight bound reached (cold start, id flood) | `shed` immediately | unchanged | `{outcome=shed}` | §8.10 |
| F4 | Invalid JSON, array body, body > 64 KiB | `error` | unchanged | `{outcome=error}` | §8.10 |
| F5 | Credential token fetch fails | `error` for both parties; failure cached 5 s | unchanged | `{outcome=error}`, warn "lookup auth" | §8.10 |
| F6 | `caller` config invalid, or overlap (D18) | Key manager refused (D14) | 401 / 900900 (jwt) or 960000 (opaque) for its tokens | `caller_config_invalid=1`, error log; a `deny` decision with reason `caller_config_invalid` | §8.14 |
| F7 | Malformed `act` | `Delegated`, actor `Malformed` | unchanged | `{delegation=malformed}`, warn | §8.9 |
| F8 | Chain deeper than 10 | Truncated | unchanged | `{delegation=truncated}` | §8.9 |
| F9 | Engine restart | Re-derived; lookups refetched under F3 bounds | unchanged | histogram | §8.12 |
| F10 | Verdict eviction | Re-derived on the next miss | unchanged | none needed | §8.7 |
| F11 | 5 consecutive registry failures | Breaker open 5 s; `breaker_open` | unchanged | breaker gauge, `{outcome=breaker_open}` | §8.10 |
| F12 | Engine without parameter isolation (skew) | Lookup disabled; claim rules still apply | unchanged | `{outcome=disabled}`, start-up log | §8.8 |

### 3.9 Performance and scalability budgets

| # | Budget | Value | Measured by |
|---|---|---|---|
| P1 | Added latency, verdict hit, no lookup | p99 ≤ 5 µs | `BenchmarkJWTAuthCacheHitWithCaller` |
| P2 | Added latency, verdict miss, 32+32+32 rules × 8 conditions, 10-level chain | p99 ≤ 50 µs | evaluator benchmark |
| P3 | Added latency, lookup-cache hit | p99 ≤ 5 µs | benchmark |
| P4 | Added latency, lookup miss | ≤ `timeout` (500 ms by default) + 1 ms in total for the request: both parties and the token fetch share one deadline | IT with a slow mock |
| P5 | Memory | ≤ (`maxEntries` + 1 000) × ~256 B per key manager (subjects and actors share one cache); verdict entries grow by ~200 B + 100 B per actor | heap profile |
| P6 | Outbound calls | ≤ 32 concurrent per key manager, 256 per process. ≤ 1 call per key per `cacheTtl` / `negativeCacheTtl` / 5 s error window while the entry stays cached (LRU eviction under `maxEntries` pressure can cause another call inside the TTL). The breaker opens after 5 consecutive completed failures; up to 32 calls can already be in flight before it opens, after which it lets one probe through per 5 s per key manager. | mock hit counters |
| P7 | Throughput | ≤ 2 % RPS regression on the `gateway/perf` JWT scenario with rules and no lookup | `gateway/perf` before/after |

**Sizing.**
- Subject lookups scale with distinct active users: each replica holds up to `maxEntries` answers per key manager. If active users exceed `maxEntries`, the LRU churns, and every eviction becomes an outbound call.
- Size `maxEntries` above the active identities, or leave the subject lookup off. It is off in the ThunderID example.
- All state is per process, so N replicas make up to N × the P6 calls.

---

## 4. Data model

Nothing new. No table, column or migration.

---

## 5. Interfaces

### 5.1 Management API

No endpoint is added or changed. Deploying an API is unchanged except for the new validation in §5.2.2.

### 5.2 Response contracts

#### 5.2.1 Data plane

There is no new body, status or fault code (§3.6). §8.17 asserts byte-identical responses for every case except the two triggers named in §3.6.

#### 5.2.2 Management API: `executionCondition` validation (D20)

An API deploy or update whose `executionCondition` does not compile under `celenv` is rejected with the controller's existing policy-validation error response (`policy_validator.go:572-595`). The `field` is `spec.policies[i].executionCondition`, where `i` is the policy's index in `spec.policies`. The fixed message is `executionCondition is not a valid expression`. The CEL compiler's detail is logged by the controller and not returned.

```yaml
spec:
  policies:
    - name: jwt-auth                          # spec.policies[0]
    - name: pii-masking-regex                 # spec.policies[1]
      executionCondition: "caller.subjectType == 'agent'"   # → field spec.policies[1].executionCondition
```

### 5.3 `config.toml`

- New optional `caller` table on each `jwtauth_v1.keymanagers` and `opaquetokenauth_v1.introspectionproviders` item (§3.3). Its only boolean is `caller.lookup.enabled`, which is positively named.
- An entry in `gateway/migrations/config/next.yaml`, made with the `changing-gateway-config` process.
- New `tracing.enable_caller_ids` (default `false`), §3.7, in `next.yaml` as a compatible addition. There is no `[audit_logging]` table (D28).
- A commented example in `config-template.toml`.
- Why configuration and not derivation: which claim marks an agent is a fact about the IdP, and no deployed resource records it (A.2).

### 5.4 API YAML: `executionCondition` variables

| Variable | Type | Value |
|---|---|---|
| `caller.ActingType` | string | the type of the party making the call: `ActorType` if there is an actor, else `SubjectType`; `unknown` with no caller context (D27) |
| `caller.SubjectType` | string | `user`, `agent`, `application`, `unknown` |
| `caller.SubjectSource` | string | `claim`, `lookup`, `lookup_not_found`, `none` |
| `caller.ActorType` | string | the acting party's type; `""` if there is no actor |
| `caller.ActorSource` | string | as `SubjectSource`; `""` if there is no actor |
| `caller.Agent` | string | the acting party's id if its type is `agent`; else the subject if `SubjectType` is `agent`; else `""` |
| `caller.User` | string | the subject if `SubjectType` is `user`; else `""` |
| `caller.Delegated` | bool | an actor exists, or `act` is present but malformed |
| `caller.Depth` | int | delegation depth (capped at 10) |
| `caller.Truncated` | bool | the chain was cut at 10 |
| `caller.ExternalActor` | bool | the acting party is external |
| `caller.ExternalInChain` | bool | any actor is external |
| `caller.Tier` | string | the trust tier, or `""` |

Inner actors are always `unknown` (D23) and are not part of any type variable; `caller.ExternalInChain` and `caller.Depth` report them.

Access decisions belong to N1 and use the acting party (D5). A condition that *applies a protection* SHOULD name the safe case and fire on everything else, including `unknown` and no caller context, for example:

```yaml
policies:
  - name: jwt-auth
    version: v1
    params: { issuers: [thunder] }
  - name: pii-masking-regex
    version: v1
    executionCondition: "caller.ActingType != 'user'"
```

When a key manager sets `notFoundMeans = "user"`, a party the registry did not find is typed `user` with source `lookup_not_found`, so the condition above skips it. Such a type is the operator's assumption, not a fact about the caller: a protection that must also cover unregistered agents excludes it, `caller.ActingType != 'user' || caller.SubjectSource == 'lookup_not_found' || caller.ActorSource == 'lookup_not_found'`.

### 5.5 Helm and operator

No new values.

---

## 6. Cross-repo delivery and compatibility

### 6.1 Shipping order

1. `api-platform`: the gateway builder (name lists), the SDK (`CallerContext`, `callerctx`, `celenv`, `ParamIsolationActive`) and the engine (isolation, secret hygiene, CEL, metrics, bridge, analytics), released together.
2. `api-platform` controller: `executionCondition` validation with `celenv`.
3. `gateway-controllers`: jwt-auth v1.8.0, then mcp-auth v1.6.0; opaque-token-auth v1.2.0 in parallel.

The policies need the SDK. Isolation must ship before any policy offers a lookup, and S17 enforces that at runtime.

### 6.2 Version skew

| Engine / builder | Policies | Result |
|---|---|---|
| new | new | Full feature. |
| new | old jwt-auth (v1.7.x) | `Caller` nil → `unknown`. **Dangerous row:** a condition that *applies* a protection on `== 'agent'` never fires. The documentation requires protections that name the safe case, such as `caller.ActingType != 'user'` (`unknown` here), and §8.8 tests it. |
| old (no isolation) | new jwt-auth or opaque-token-auth (linked by `@v1`) | `ParamIsolationActive()` is false, so the lookup is disabled (outcome `disabled`). Claim rules work. An API author can still override `keyManagers`, as today; that is a pre-existing gap and is not widened. |
| any | old mcp-auth v1.5.x + new jwt-auth (MVS) | Classification reaches MCP routes. The shared-cache flush remains until mcp-auth v1.6.0 (§3.4.5 item 4). |
| old controller | API YAML using `caller.*` | Deploys without validation. On an old engine the route then fails on every request with the existing policy-error 500, because the variable is undeclared. On a new engine it works. Release notes say this. |

### 6.3 Enablement and rollback

- **Enablement** comes from configuration: no `caller` block, no rules. The structural chain is always filled.
- **Disabling the lookup:** set `enabled = false` and restart.
- **Rolling back the gateway binary:**
  - old policies ignore the `caller` key at runtime, but their definitions do not allow it, so configuration checked against them is rejected: remove the `caller` tables before the rollback;
  - analytics loses the new keys;
  - parameter isolation is lost (D3 reverts);
  - **routes whose `executionCondition` uses `caller.*` fail on every request** until those conditions are removed. That must happen before the rollback.
- **Rollback triggers:**
  - lookups with `outcome` in `error`, `timeout`, `shed` or `breaker_open` exceed 5 % for 10 minutes;
  - `policy_executions_total{policy_name="jwt-auth",status!="success"}` rises after the upgrade with unchanged traffic;
  - `caller_config_invalid` is 1 for a key manager that serves traffic.

### 6.4 Upgrade and downgrade

- **No persisted state.**
- **Compatibility note (D3), for the release notes.** An API whose YAML sets a param that the policy does not declare in `parameters` now has it dropped, with a warn log and a metric. For jwt-auth this includes `keyManagers`, `onFailureStatusCode`, `errorMessageFormat`, `errorMessage` and `authHeaderScheme`. For mcp-auth it includes `gatewayUrl` and `gatewayHost`.
  - Responses of such APIs follow the operator's settings after the upgrade.
  - M0 provides a pre-upgrade scan over the controller's stored API YAML that lists affected APIs.
- **Other default changes, for the release notes.** jwt-auth key managers are tried in configuration order. An API whose `executionCondition` does not compile is rejected at deploy time (D20). opaque-token-auth puts the provider's configured `issuer` on the auth context when the introspection response has no `iss`, the issuer it already classifies with, so `auth.issuer` in analytics is no longer empty for such tokens. Analytics takes all `auth.*` fields from the newest authenticated layer that carries the caller context, even when a later policy such as basic-auth also authenticated, and leaves a missing subject absent instead of taking another layer's.
- **New analytics fields, for the release notes.** Analytics events gain the caller and authorization fields (§3.7), with no configuration change. Among them `actor_id` and `actor_chain` carry agent ids, and the chain can hold another organisation's ids and IdP addresses. The notice names these fields and every analytics destination, Moesif included. Whether they are exported by default is an open question for the team.
- **Downgrade** restores today's behaviour, including its gaps. There is no stored decision to corrupt. `caller.*` conditions must be removed first (§6.3).

---

## 7. Security

### 7.1 Assets, actors, trust boundaries and assumptions

- **Assets:**
  - the correctness of the caller type, actor and tier that later authorization will trust;
  - the lookup credential;
  - request-path availability.
- **Actors:**
  - clients and agents;
  - API authors (API YAML);
  - operators (`config.toml`);
  - IdPs (tokens, registries);
  - external issuers (`act.iss`).
- **Boundaries:**
  - client → gateway (tokens are verified);
  - API author → engine (params, isolated by D3);
  - gateway → registry (the wrapped shared client);
  - engine → Python executor;
  - controller → engine (CEL, validated by D20).
- **Assumptions:**
  - IdPs sign only claims they vouch for;
  - operator config is trusted;
  - registries are the IdP's own, reached over TLS;
  - the registry key equals the token id configured in `idClaim` (confirmed per IdP in M0);
  - the operator enables the shared client's destination guard in production.

### 7.2 Threats

| # | STRIDE | Threat | Answered by |
|---|---|---|---|
| T1 | Spoofing | An agent is labelled `user` because its token lacks a marker | D6, S3, `SubjectSource`, `ActingType` |
| T2 | Spoofing | Caller facts are injected through headers, query or body | S1 |
| T3 | Elevation | An API author overrides operator key managers, rules, cache sizes or the lookup URL through params | D3, S2, S17 |
| T4 | Tampering | An inner actor is used for decisions | D5, S4 |
| T5 | Info disclosure / SSRF | Lookup or token URL steers the gateway; redirects resend credentials | S5 |
| T6 | Tampering | A crafted id (`..`, `&x=`) changes the registry request | S6 |
| T7 | Spoofing | An external actor borrows a local entity's type | D12, S8 |
| T8 | Tampering | Lookup answers are reused across key managers, policies or configs | S8 |
| T9 | DoS | An id flood or a slow or dead registry exhausts resources or adds latency | S11, F2/F3/F11, P4/P6 |
| T10 | Info disclosure | Credentials or ids leak into responses, logs, spans or config dumps | S7, S9, S12 |
| T11 | Repudiation | An agent's actions are attributed to the user only, or attribution mixes layers | §3.7, D21 |
| T12 | Tampering | The Python bridge drops `Caller` | S14 |
| T13 | Elevation | A malformed `act` makes a delegated token look direct | D11, S3 |
| T14 | Elevation | A refused key manager lets tokens fall through to a more trusted sibling | D14, S10 |
| T15 | Elevation | Random or API-chosen key-manager order picks a different rule set | D18, S15 |
| T16 | DoS | A CEL typo or version skew turns every request into a 500 | D20, S16 |

### 7.3 Abuse cases

- **A1.** An API author sets jwt-auth `keyManagers` with an attacker key, or `caller.lookup.url` pointing inside the network. D3 drops it, and S17 disables lookups where isolation is missing. Tested in §8.8.
- **A2.** An agent obtains a user-style token through a misconfigured client. The gateway reports what the rules say. This is residual (§7.5).
- **A3.** An attacker with a client registration mints many distinct `sub` values to force lookups. Defences: S11 bounds, the error LRU, the breaker, and lookups only after all token checks pass (D13). §8.10.
- **A4.** A federated agent sets `act.sub` to a first-party agent's id. Defences: no lookup for external actors (D12) and `externalInChain` tiers. An IdP that federates an outside actor without writing `act.iss` is out of scope (D26). §8.8.
- **A5.** An external agent is laundered through one local exchange hop to gain `first-party`. Primary defence: the IdP's token-exchange policy. Defence in depth: `externalInChain` tiers (E12), a gateway extension beyond RFC 8693 (D5) that can't see a chain the IdP discarded. §8.8.
- **A6.** A self-registered identity is named `..`. Defence: S6. §8.8.

### 7.4 Security requirements

| # | Requirement | Rule |
|---|---|---|
| S1 | The caller context MUST be derived only from the claims of a token the policy verified, and from operator config. It MUST NOT read request headers, query, body or API params. | GO-AUTH-001, GO-AUTH-016 |
| S2 | The engine MUST pass a policy only the API params that the policy's `parameters` schema declares, and MUST log and count every drop. mcp-auth MUST forward only an allowlist to jwt-auth. | GO-AUTH-005 (isolation), GO-AUTH-011 |
| S3 | A party that no rule and no lookup answer typed MUST be `unknown`. A type from `notFoundMeans` MUST carry the source `lookup_not_found`. A malformed `act` MUST set `Delegated=true`. No other path MAY produce `user` or `application`. | GO-AUTH-001 |
| S4 | Only the acting party MAY populate `Caller.Actor`. Inner actors MUST appear only in `ActorChain`. | RFC 8693 section 4.1 |
| S5 | Registry and token calls MUST use the per-call wrapper of §3.3.3: no redirects, a 64 KiB cap, the shared deadline and `https` only, independent of the destination guard. `url` and `tokenUrl` MUST pass §3.3.6. | ssrf-prevention #1, #2, #5, #6; go-network-service-hardening #5 |
| S6 | A lookup id MUST be 1–256 bytes of UTF-8 with no control characters, MUST NOT be `.`, `..` or made only of dots or whitespace, and MUST be inserted with `url.PathEscape` into a whole path segment. Otherwise the outcome is `error` and the party stays `unknown`. | ssrf-prevention #1; file-access #1 |
| S7 | No classification or lookup result MAY change a data-plane response. The only new triggers of existing failures are D14 and D3. | error-handling #1, #4 |
| S8 | Lookup caches MUST be owned by the compiled key-manager object (policy family, name, `caller` digest). External actors and actors with an undecidable issuer MUST NOT be looked up. | GO-AUTH-016 |
| S9 | Lookup credentials MUST come from `{{ env }}`/`{{ file }}`. They MUST NOT appear in logs at any level (including the config resolver's debug line), spans, analytics, the admin config dump or any response. | GO-AUTH-003; error-handling #5 |
| S10 | An invalid `caller` block MUST refuse its key manager, and any token that selects it MUST fail. Tokens MUST NOT fall through to another key manager. This is logged and exposed as a gauge. | GO-AUTH-011, GO-AUTH-001 |
| S11 | Resources MUST be bounded: chain ≤ 10, rules ≤ 32, conditions ≤ 8, RE2 ≤ 256 chars, caches ≤ `maxEntries` + 1 000, in flight ≤ 32 per key manager and 256 per process with immediate shedding, a breaker per key manager, and one lookup deadline per request. | go-network-service-hardening #3; file-access #5 |
| S12 | Logs and spans MUST NOT contain raw tokens or credentials. Spans MUST NOT contain subject or actor ids unless the operator sets `tracing.enable_caller_ids = true`; even then only the subject and the acting agent, never the inner chain or token ids. Analytics events and traffic-log lines MAY contain ids and MUST NOT contain tokens, credentials or `authorization_details` values. | GO-AUTH-003 |
| S13 | No requirement here MAY be deferred behind a code comment. | GO-AUTH-019; ssrf-prevention #7; go-network-service-hardening #7 |
| S14 | The Python bridge MUST carry `Caller` completely and fail closed on error. | GO-AUTH-001 |
| S15 | Key-manager selection MUST follow config order. Key managers that can verify the same token MUST have identical `caller` blocks, or both are refused. | GO-AUTH-016 |
| S16 | The controller MUST reject an `executionCondition` that does not compile under `celenv`. The engine MUST cache compile failures. | GO-AUTH-011; go-network-service-hardening #3 |
| S17 | A policy MUST NOT perform lookups unless `policy.ParamIsolationActive()` is true. | GO-AUTH-001 (fail closed on skew) |

### 7.5 Residual risk

- The context is only as true as the IdP's claims and the operator's rules (A2).
- Lookup answers can be up to `cacheTtl` stale. Mitigation: shorten `cacheTtl` for registries where entities are revoked often.
- ThunderID puts no type inside `act` (Q-A). Its actors depend on the lookup.
- WSO2 IS introspection returns neither `aut=AGENT` nor the delegation `act`. Opaque WSO2 IS tokens can be typed only through the lookup, and their chain is invisible. Agents on WSO2 IS should use JWT access tokens.
- Okta, Keycloak and WSO2 IS do not write `act.iss`. External detection there depends on the IdP not federating outside actors into local ids (D26).
- Keycloak: claim rules only (N10). Keycloak also emits `act` for impersonation, so `act` must never mean "agent" (D6).
- The `executionCondition` validation does not protect a rollback to an engine without `caller.*` (§6.3).

---

## 8. Testing

### 8.1 Fixtures

| Fixture | Purpose |
|---|---|
| Testbench OIDC `POST /mint` (`api-platform/tests/framework/testbench/services/oidc/oidc.go:167-171,338-355`) | Signs arbitrary nested claims |
| **New** testbench `introspect` | RFC 7662 with scripted bodies per token (including nested `act`, string `act`); counts hits |
| **New** testbench `entity-lookup` | `GET /agents/{id}` with scripted status, body (object / array / empty), latency, size and redirect per id; bearer check; hit counter |
| **New** testbench `token` for the lookup credential | Scripted `expires_in`, failures and redirects |
| Overlays `caller-thunder.toml`, `caller-auth0.toml`, `caller-entra.toml`, `caller-invalid.toml`, `caller-overlap.toml`, `caller-lookup.toml` | `caller` blocks for jwt-auth and opaque-token-auth |
| Extended `auth-context.toml` overlay (`api-platform/tests/framework/core/catalog/overlays/auth-context.toml`) | Asserts the `caller.*` traffic-log values |
| **New** steps (`gateway-controllers/tests/it/common/steps/platformgateway/`) | `I mint a delegated token for subject "X" with actors "A,B" [and claims …]`, `the entity lookup service received N requests for "id"`, `the traffic log property "caller.X" is "Y"`, `the metric "M" with labels {…} increased by N`, `the admin config dump does not contain "S"` |

### 8.2 Story: operator classifies ThunderID callers

- An agent's client-credentials token gives `caller.SubjectType == 'agent'` (source `claim`) through the `subjectType` mapping on `$.sub_type`, observed through a `respond` policy with a condition (D6, D7, D24).
- An on-behalf-of token gives `ActorType == 'agent'` (source `lookup`), one registry hit per actor id (D9). Ten more requests cause no new hits (D13). After `cacheTtl`, one refetch.
- An actor id that answers 404 gives `ActorType == 'application'`, `ActorSource == 'lookup_not_found'` (D6).
- With the subject lookup on, a user subject gives `user` / `lookup_not_found`. With it off, `unknown`.

### 8.3 Story: Auth0 agent on behalf of a user

- `act.sub_profile = "ai_agent"` gives actor `agent` / `claim` through an actor rule on `$.act.sub_profile`, with no registry call.
- `sub_profile = "service ai_agent"` gives subject `agent` (the whole-word pattern).
- A namespaced claim in a tier rule, written `"$['https://example.com/tier']"`, matches (D22).
- The analytics record carries the actor id, type, source and depth.

### 8.4 Story: opaque token through introspection

- An introspection answer with `act` gives the same context as the JWT with equal claims, compared field by field (G5).
- A cached introspection answer still runs step 7, which hits the lookup cache.
- A refused provider fails only its own tokens with 960000. A token for another provider earlier in the order succeeds (D14).

### 8.5 Story: MCP client

- On a resolver route, a `tools/call` with an on-behalf-of token is visible to a later header-phase condition.
- On a legacy route, it is visible to a body-phase consumer, and a header-phase consumer sees `unknown` (§3.5).
- The PRM document is byte-identical (§3.4.5).
- With `jwtauth_v1.cachemaxsize = 5000`, an MCP request does not rebuild the shared cache, and an API param `cacheMaxSize: 1` on the MCP proxy is dropped (S2).

### 8.6 Story: API author uses `caller.*`

- A condition placed before jwt-auth sees `unknown`; placed after, it sees the type.
- An API with no auth policy: every variable has its zero value, and there is no evaluation error.
- Deploying `caller.subjectType == 'agent'` (wrong case) is rejected with the §5.2.2 error at field `spec.policies[1].executionCondition`.

### 8.7 Unit tests

- **Compiler.** One test per row of §3.3.6, asserting the field path. Also the overlap check (D18). Explicitly: `in` on an actor rule is refused as an unknown key (D23); `typeField` and `typeValues` in `lookup` are refused as unknown keys, enabled or not (D25); `foundMeans` missing with `enabled = true` is refused, and a bad `foundMeans` with `enabled = false` is refused; a mapping value listed twice or under two types is refused.
- **Evaluator.**
  - Lists, numbers (`42`, `1.5`, 2^53+1), booleans, `present` on `""`, `[]`, `false`, `{}` and `null`.
  - Arrays mid-path, objects at the path.
  - Space-separated patterns, first match wins.
  - Path parser (D22). Accepted: `$.sub`, `$.act.sub_type`, `$.a-b_c.D9`, `$['https://example.com/roles']`, `$["a.b"]`, mixed `$.act['x/y']`, 8 names. Refused: `""`, `sub`, `$`, `$.`, `$..sub`, `$.*`, `$[0]`, `$[*]`, `$[?(@.a)]`, `$.a b`, `$['a'`, `$['']`, `$['a']x`, 9 names, a non-string (including the old array form `["sub"]`). The refusal message never quotes the value.
  - Type mappings (D24): the mapping is tried before rules, and a rule runs only when the mapping gives no type; a scalar string, number (`42`) and boolean; a list claim `["agent", "beta"]` gives `agent`, `["agent", "user"]` gives none and falls through to the rules; an unlisted value, a missing claim and an object give none; source is `claim`.
- **Chain.** E1–E12; inner actors stay `unknown` / `none` and are never looked up, whatever the mappings and rules hold (D23), and a rule that names `$.act.act.sub_type` types only the acting party; `act: null`; string `act`; depth 10 and 11; issuer normalisation (`…/` and `…`); `act` without `iss` (local, looked up; `actorIssuer` refused); empty token issuer; D19 when `azp == sub` (no actor).
- **Lookup.**
  - Every outcome.
  - `idClaim` defaults: with no `idClaim`, the subject id is read from `$.sub` and the actor id from `$.act.sub`, both from the token root; `actor.idClaim = "$.act.client_id"` reads the actor's `client_id`; a synthesised actor uses its `Subject`.
  - A redirect gives `error`. With `foundMeans`, an array body gives `error` and an empty object body gives `fetched`.
  - A 64 KiB + 1 body gives `error`.
  - 100 concurrent misses give 1 call. A leader client cancel does not fail the waiters.
  - Bounds of 32 per key manager and 256 per process.
  - The breaker opens after 5 failures and closes on a probe.
  - The two parties run in parallel under one deadline.
  - Token: `expires_in` of 10 s is cached 5 s; no `expires_in` is cached 60 s.
  - Ids `.`, `..`, `%2e%2e`, `a/b`, `a&b=c`, 257 bytes.
  - Two policies with the same key-manager name do not share entries.
- **jwt-auth.**
  - The caller and the key-manager name are stored in the verdict.
  - On a cache hit, the compiled config is found by (digest, name).
  - The lookup does not run when the audience check fails.
  - A refused key manager gives 900900 with no fall-through, both in lenient mode and with a wildcard sibling.
  - `Clone` isolation.
- **Engine.**
  - Isolation drops undeclared names, keeps declared ones and logs.
  - The resolver's debug line holds no value.
  - The dump redacts secret keys.
  - CEL zero values; compile-failure cache.
  - `CallerLayer` / `ResolveCaller` (D21): jwt-auth followed by api-key-auth, by aws-authentication and oauth2-generator, or by a failed check keeps the JWT caller; api-key-auth alone gives `unknown`; of two layers with a caller, the newer wins; a caller on an unauthenticated layer is ignored.
  - The caller methods (D30) for every running-example request, a nil caller, and empty or unrecognised types and sources (which read as `unknown` / `none` in Go, CEL, analytics, metrics, spans and Python); `callerctx.Attach` copies the layer's ids; `LookupAuth` never prints its token or client secret (`%v`, `%#v`, slog JSON and text, JSON).
  - `SetObserver` is one-shot.
  - Decisions: a recorded challenge or deny plus its fault gives one decision (no double record), while a recorded allow plus a fault gives both; a fault alone gives a deny, including a 401 with a step-up `WWW-Authenticate` header; a throttling fault gives nothing; a bare 401 or 403 without a fault gives nothing; a configuration fault gives nothing whatever its text, and with the policy's recorded `caller_config_invalid` deny gives exactly that one; an auth policy's 5xx is not a decision; decisions recorded in a response phase are dropped; long reasons and details are clipped; reasons outside the regex or past 32 per policy become `other`; span attributes and Metadata keys are set; no detail key gets a Metadata key of its own.
- **Decisions.** A policy's recorded deny or challenge and the fault it returns give one decision; a derived decision is always a deny; a D14 refusal is the policy's own `caller_config_invalid` deny, in `jwt-auth`, `mcp-auth` and `opaque-token-auth`, and rewording a fault's text changes no decision; decisions over the SDK limit are dropped and warned once per policy; a later decision replaces every single-value `authorization_*` Metadata key of an earlier one; the decision list keeps every decision in order with its details, replaces a foreign value, keeps at most 16 entries, and drops details before entries to stay within 16 KiB; 16 allows then a deny keep the deny in the single-value keys and set `authorization_decisions_omitted` to 1, as do decisions over the SDK limit, and a complete list has no count; OTel, Moesif and the traffic-log variable export it.
- **The single most important test: `TestUnclassifiedNeverUser`.** For every combination of {no rules, rules that do not match} × {lookup off, `error`, `timeout`, `shed`, `breaker_open`, `disabled`, `skipped_*`, `not_found` with `notFoundMeans=unknown`}, both types are `unknown`. With `notFoundMeans=user`, the type is `user` and the source is `lookup_not_found`, never `claim` or `lookup` (S3).

### 8.8 Security and abuse

- **A1 / S2.** An attacker key in API `keyManagers` gives 401. The drop is logged and counted. **Positive control:** the operator's key manager validates a legitimate token.
- **A1 / S17.** On an engine with isolation forced off, a `caller.lookup` that points at a capture server receives no request; the outcome is `disabled`.
- **S1.** `X-Caller-Type: agent`, `act` in the query or `caller` in the body change nothing.
- **T4 / S4.** For `{act: {sub: planner, act: {sub: booker, sub_profile: ai_agent}}}`, `caller.Agent == ""`, the inner actor `booker` is `unknown` / `none` and gets no registry call, and `caller.ActingType == 'unknown'` (the acting party `planner` is untyped), so a protection on `caller.ActingType != 'user'` still fires (D23).
- **A4.** An external actor whose `sub` equals a local agent id causes no registry hit. The tier is `external`. A token without `iss` gives no hit and the outcome `skipped_no_issuer`.
- **A5.** E12 gives tier `external`.
- **A6.** Id `..` causes no registry hit (`error`).
- **S5.**
  - Destination guard on and `url` resolving to 169.254.169.254: the outcome is `error`, with no request.
  - A token endpoint that answers 307 does not receive the secret a second time.
  - An `http` `url` is refused at compile, guard on or off.
- **S9 / S12.** Disclosure sweep: debug logs (including the config resolver), the traffic log, analytics, span exports and the admin config dump contain no lookup secret, bearer token or raw access token.
- **T14 / S10.** A refused `thunder` key manager next to a valid `thunder-internal` key manager with the same JWKS: a `thunder` token gets 401, with lenient mode on and off.
- **T15 / S15.** Two key managers with the same issuer and differing `caller` blocks are both refused. With identical blocks, both are accepted, and selection follows config order.
- **Version skew.** Every row of §6.2.

### 8.9 Edge cases

- `act` as a string, number, array, empty object or `null`; `act.sub` empty or numeric.
- Depth 10 and 11; `act.iss` empty or with a trailing slash.
- List-valued `sub_profile`; claim keys containing dots; Unicode ids.
- Agent-for-agent (the subject is an agent and `act` is present).
- An Entra token with `xms_act_fct` but `azp == sub` (no actor).
- An Entra app-only token (`idtyp: "app"`, `xms_act_fct` and `xms_sub_fct` containing `11`, `sub` ≠ `azp`) with the E11 configuration: no actor, subject `agent`.
- An Entra delegated token without `idtyp`, with the E11 configuration: no actor, `Delegated=false`.
- An Entra agent user account token (`idtyp: "user"`, `xms_act_fct` `11`, `xms_sub_fct` `13`): synthesised actor `agent`, subject `agent`.
- An Okta token with `act.sub_profile` `"ai_agent"` and one with `"ai_agent web_app"`: both give actor `agent`.

### 8.10 Fault injection

One test per row F1–F5 and F11 against the mocks. Each test asserts:
- the outcome label;
- a byte-identical response;
- the added latency stays within P4;
- the warn rate limit: two failures in 30 s give one log line;
- the breaker gauge.

### 8.11 Operability

- `caller_classifications_total` increments once per authenticated request with exact labels, for E1–E12.
- `caller_lookups_total` per outcome. The histogram records one sample per remote call and none on a hit.
- `caller_config_invalid` is 1 after a bad config and 0 after the fix.
- `params_dropped_total` increments for each dropped name.
- The span carries the §3.7 attributes, and **no** subject or actor id (absence asserted).
- Analytics and traffic-log `caller.*` values come from the same layer as `auth.*` (D21): a head that carries a `Caller` and no subject, behind an authenticated `jwt-auth` layer with one, reports that head's auth type and issuer, no subject (never the earlier layer's) and `auth.authenticated = true`; an `api-key-auth` or `aws-authentication` head behind a `jwt-auth` layer reports the `jwt-auth` layer's subject, auth type and caller; with no `Caller` on any layer the earlier subject rule applies and no `caller.*` is reported. Caller values in analytics are plain strings. The default traffic-log format is byte-identical.
- A malformed `act` appears in the metric and the warn log, and never in the response.

### 8.12 Performance

- Benchmarks for P1–P3.
- A slow-mock IT for P4, with both parties enabled.
- A heap profile at `maxEntries` for P5.
- Hit counters under 200 concurrent cold requests, and a dead registry, for P6.
- `gateway/perf` before and after for P7.

### 8.13 Input matrix: token shapes (rules as in §3.3.5)

| Token | Request-time context |
|---|---|
| ThunderID `sub_type=agent`, no `act` | agent / claim, direct |
| ThunderID no marker, no `act`, subject lookup off | unknown / none, direct |
| ThunderID `act {sub}`, registry 200 | actor agent / lookup |
| ThunderID `act {sub}`, registry 404 | actor application / lookup_not_found |
| ThunderID `act {sub}`, registry down | actor unknown, `error` |
| Auth0 `act {sub_profile: ai_agent}` | actor agent / claim, no lookup |
| `act {iss: other}` | External, `skipped_external` |
| `act` without `iss` | `External=false`, looked up as the token issuer's (D26) |
| Token without `iss`, delegated | lookup skipped, `skipped_no_issuer` |
| Entra `azp` + `idtyp=user` + `xms_act_fct=11` | synthesised actor agent / claim |
| Entra app-only (`idtyp=app`, `xms_act_fct=11`, `xms_sub_fct=11`) | no actor; subject agent / claim |
| Entra agent user account (`idtyp=user`, `xms_act_fct=11`, `xms_sub_fct=13`) | synthesised actor agent; subject agent / claim |
| `act {sub: planner, act {sub: booker, sub_profile: ai_agent}}` | actor per its own claims; inner `booker` unknown / none, no lookup |
| `act` malformed | Delegated, Malformed, unknown |
| 11 levels | depth 10, truncated |
| Opaque introspection with `act` | same as the JWT row |

### 8.14 Input matrix: operator config

- **Refusals.** Every row of §3.3.6 refuses the key manager. Its tokens fail as in D14, other key managers are unaffected, and the gauge is 1.
- **Accepted shapes:**
  - no `caller` block → E9;
  - an empty `subject` list → all unknown;
  - `lookup.enabled=false` with a `url` → never called;
  - identical `caller` blocks on overlapping key managers → accepted.

### 8.15 Ordering scenarios

| # | Given | Sequence | Why |
|---|---|---|---|
| O1 | ThunderID, actor lookup, `cacheTtl=10m` | 1. On-behalf-of request → actor `agent` (hit 1). 2. The agent is deleted in ThunderID. 3. Same token within 10 min → still `agent` (hit 1). 4. After 10 min → `application` / `lookup_not_found` (hit 2). | D13, §7.5 staleness |
| O2 | Registry down | 1. Request → `error`. 2. Within 5 s → no hit. 3. Five failures → breaker open, `breaker_open`, gauge 1. 4. Registry up; probe after 5 s → `fetched`, gauge 0. | F1, F11 |
| O3 | API YAML with a `keyManagers` param | 1. Deploy → 201. 2. Attacker-signed token → **401**; warn names `keyManagers`. 3. Legitimate token → 200. | D3, S2 |
| O4 | Valid config | 1. Operator breaks `caller.subject[0].match[0].pattern` on `thunder` and restarts. 2. Thunder token → **401** / 900900; error log names the path; gauge 1. 3. Auth0 token → 200. 4. Fix and restart → 200, gauge 0. | D14, S10 |
| O5 | Engine new, jwt-auth v1.7.1, `respond` with `caller.ActingType != 'user'` | 1. User token → fires (unknown). 2. Upgrade to v1.8.0 with Auth0 rules: user → does not fire; agent → fires. | §6.2 dangerous row |
| O6 | New controller | 1. Deploy with `caller.subjectType` → **rejected**, field `spec.policies[1].executionCondition`. 2. Fix to `caller.SubjectType` → deployed. | D20, S16 |

### 8.16 Request-time matrix

Legend:
- *ctx*: the context from §8.13, with a response identical to the previous release.
- *401m*: 401 / 900900 (jwt-auth) or 960000 (opaque-token-auth).

| Token ↓ / key manager config → | none | valid rules | rules + lookup (healthy) | rules + lookup (down) | invalid or overlapping `caller` |
|---|---|---|---|---|---|
| user, direct | ctx (unknown) | ctx | ctx | ctx | 401m |
| agent, own token | ctx (unknown) | ctx | ctx | ctx | 401m |
| agent for user | ctx (actor unknown) | ctx | ctx (lookup) | ctx (`error`/`breaker_open`) | 401m |
| external actor | ctx | ctx | ctx (`skipped_external`) | ctx | 401m |
| invalid token | existing 401 | existing 401 | existing 401 (no lookup) | existing 401 | 401m or existing 401, by selection |

### 8.17 Response-contract checks

- Every §8.16 cell is byte-identical to the previous release, except 401m (identical to the previous release's misconfiguration response) and APIs listed by the D3 pre-upgrade scan.
- No response contains a lookup URL, id, credential or outcome.
- For every request on which no layer carries a caller, `auth.*` analytics values are unchanged by the switch to `CallerLayer`.
- The §5.2.2 error has a fixed message and field.

---

## 9. Phasing

### 9.1 Milestones

- **M0, spike (3 days):**
  1. Confirm A1 end to end with an IT. Write the pre-upgrade scan that lists APIs setting undeclared params (§6.4).
  2. Confirm for ThunderID and Auth0 that `sub` / `act.sub` equals the registry key for every grant, and the registry's 200 and 404 shapes and required permission.
  3. Confirm that auth-policy span attributes appear in the exported trace.
  4. Confirm that the controller can import `celenv` without pulling engine internals.
- **M1, builder + SDK + engine.** Name lists, isolation, secret hygiene, `callerctx` (without lookup), `celenv`, CEL bindings, compile cache, metrics, Python bridge, `ResolveCaller`.
- **M2, controller + jwt-auth v1.8.0 + mcp-auth v1.6.0.** Deploy-time CEL validation; ordered selection, refusal and overlap; rules, chain, tiers; mcp-auth schema, PRM parser and param allowlist. Demo-ready for Auth0.
- **M3, lookup.** Wrapper client, caches, bounds, breaker, token fetcher; testbench mocks; fault tests. Ready to use with ThunderID.
- **M4, opaque-token-auth v1.2.0.** Depends on the introspection mock from M3.
- **M5, analytics and traffic log.** Can run in parallel with M3–M4 after M1.

M1 is the bottleneck. The risk sits in M3 (an outbound call on the request path) and in D3 (a behaviour change for existing APIs). M0 item 1 de-risks D3.

### 9.2 Graduation criteria

- **Preview (M2):**
  - S1–S4, S7, S9, S10, S12–S17 met with tests;
  - P1–P3 met;
  - rules for ThunderID and Auth0 documented;
  - D3 pre-upgrade scan available.
- **GA (M5):**
  - every S, F and P row is tested and green;
  - §8.17 is green on every IT database backend;
  - one release cycle passes with no unexpected `params_dropped_total` reports.

Security requirements are never deferred to GA.

---

## 10. Open questions

- **Q-A. Will ThunderID type actors inside `act`?**
  - **The question.** Will ThunderID add `act.sub_profile` (`ai_agent`), or `act.sub_type`, and make the top-level `sub_type` non-removable and present on all grants?
  - **Why it is open.** It is an IdP change owned by the ThunderID team (open issue thunder-id/thunderid#7258).
  - **What depends on it.** Only the ThunderID example (§3.3.5) and §7.5. With it, ThunderID needs no lookup. Nothing in the gateway design depends on the answer.

---

## Appendix A — Decision rationale

### A.1 D1 — Inside the authentication policies

Only the authentication policy holds the verified claims, the matched key manager and the verdict cache. A separate policy would need the raw token again, or new plumbing to learn the key manager. It would also give users an ordering mistake to make. A system policy would run for APIs that have no token authentication.

### A.2 D2 — Per-IdP rules in operator config

What a claim means is a property of the IdP, not of an API. Per-API rules would let an API author relabel callers of a shared IdP. A table keyed by issuer would duplicate the key-manager list. Derivation is impossible, because no deployed resource says which claim marks an agent.

### A.3 D3 — Allowlist of declared parameters

`mergeParams` lets API params override every system parameter (`registry.go:65-79`). jwt-auth and mcp-auth accept unknown params, and mcp-auth forwards them to jwt-auth (`mcp-auth.go:967-977`). An API author can therefore replace key managers, resize the shared cache, or (with this feature) add rules and a lookup URL.

A denylist of system-only names misses every undeclared name a policy still reads. An allowlist does not. Rejecting deployments would break YAML that sets these names, possibly unknowingly. Dropping with a log, a metric and a pre-upgrade scan closes the hole with a visible, one-time behaviour change. The engine cannot compute the allowlist today, so the builder emits it.

### A.4 D4 — One `Caller` pointer

One nil check means "this layer did not classify". Flat fields would make empty strings ambiguous. `Properties` would force every reader to parse.

### A.5 D5 — The acting party only

RFC 8693 section 4.1: "the consumer of a token MUST only consider the token's top-level claims and the party identified as the current actor by the act claim. Prior actors identified by any nested act claims are informational only and are not to be considered in access control decisions." Inner hops remain visible for audit, `caller.ExternalInChain` and `caller.Depth`. Since D23 they are reported untyped (`unknown`) to policies; analytics `actor_chain` entries hold only `sub` and the optional `iss`.

Using those history facts for access goes beyond RFC 8693 section 4.1. They are kept because of threat A5: the IdP's token-exchange policy is the primary control against laundering, and none of the IdPs checked emits a claim saying that an exchanged token carried an external actor, so the history is the gateway's only signal. It is defence in depth, and it can't see a chain the IdP discarded during exchange.

### A.6 D6 — `unknown`, and `lookup_not_found` as a separate source

ThunderID adds `act` for applications too. Its `sub_type` exists only on client-credentials tokens and can be removed. Keycloak adds `act` for impersonation. So neither `act` nor a missing marker says anything about agency. draft-mcguinness-oauth-actor-profile states that a recipient must not assume an entity type for an actor whose profile is absent.

An operator may still want "not in the agent registry" to mean "user". That inference is only as good as the id-to-registry mapping, and a deleted agent becomes "not an agent". So it is allowed only explicitly, and always marked `lookup_not_found`, which consumers can exclude.

### A.7 D7 — One grammar

`values`, `pattern` and `present` cover every marker found across six IdPs, including space-separated profiles and namespaced claims. Full JSONPath and CEL are harder to bound. The path syntax was first an array of segments; D22 replaces it with a bounded JSONPath subset (A.22).

### A.8 D8 — Tiers from claims only

A tier from claims is a pure function of the verified token, so it is cacheable with the verdict. A tier from the lookup would change when the lookup cache expires.

### A.9 D9 — A generic, wrapped lookup

ThunderID, Auth0, Okta, WSO2 IS and Entra all expose GET-by-id registries (`research-idps.md`, summary matrix). Most hold one kind of entity, so "found" is the answer; the typed-field form for mixed registries was removed (D25, A.25). Requiring `{id}` to be a whole path segment rules out query-parameter injection and keeps escaping exact. The shared client alone follows redirects and caps at 10 MiB, so a per-call wrapper adds the stricter limits without changing other users of the client.

### A.10 D10 — Failure keeps `unknown`

Denying would make every IdP registry a hard dependency of every request, including users'. Falling back to a type would fail open.

### A.11 D11 — Visible, not fatal

A malformed `act` in a signed token is an IdP defect. Rejecting it breaks traffic, and ignoring it hides delegation. No IdP documents more than 5 levels (Auth0: 5 hops, 4 nested `act` levels).

### A.12 D12 — External actors are not looked up

A registry knows only its own entities. Okta, Keycloak and WSO2 IS omit `act.iss`, so an `act` without `iss` is taken as local (D26).

### A.13 D13 — Caching split, lookup after checks

The claim-derived part is pure, and lookup answers have their own lifetime. Running the lookup only after the audience, scope and claim checks prevents tokens minted for other APIs from causing outbound calls (A3). The compiled-config map keyed by (digest, name) is what lets a cache hit, which does not know its key manager today, find the lookup config.

### A.14 D14 — Refused but selectable

Today a key manager that fails to parse is dropped, and its tokens may then verify against a sibling with a better tier, through lenient mode or a wildcard issuer (`jwtauth.go:747-786,2510-2578`). Keeping a refused key manager selectable makes its tokens fail instead. Refusing to start would take down every API for one bad rule. For opaque-token-auth, per-provider compilation avoids today's whole-list failure for this block.

### A.15 D15 — Consumer surfaces

Typed fields serve code. `executionCondition` lets every existing policy apply to agents unchanged, which is most of the value. Analytics and logs serve audit. Backend propagation is a separate trust decision (N4).

### A.16 D16 — Engine-side metrics with a one-shot observer

Policies cannot reach the engine registry. A general SDK metrics API is a larger decision. Pointer snapshots around each policy are cheap and exact. The observer is exported because the engine is another package, and it is one-shot so that no policy can replace it.

### A.17 D17 — Minor bumps, and lookups gated on isolation

APIs reference major versions and get the latest minor (`policy_validator.go:596-602`). Because `@v1` plus MVS can place a new policy on an old engine, the one new capability that is dangerous without isolation (outbound lookups) is gated at runtime.

### A.18 D18 — Ordered selection, identical rules on overlap

Map iteration is random, so classification would differ per token and per replica, and would be frozen into the verdict cache. Requiring identical blocks on overlapping key managers removes the question of which rules apply. Ordered iteration makes the remaining choices reproducible.

### A.19 D19 — Actors from claims

Entra Agent ID carries the agent in `azp` with a facet claim and no `act` (`research-idps.md` section 4). Without synthesis, an Entra agent acting for a user would read as a direct user call, which is a silent miss. Requiring explicit conditions keeps `azp` from becoming an actor for IdPs where it means only "client".

### A.20 D20 — Deploy-time CEL validation

Today an invalid condition, a typo or an old engine turns every request on the route into an error, and nothing catches it at deploy (`evaluator.go:607-627`). Sharing declarations between controller and engine makes deploy-time validation exact. Caching compile failures removes the per-request recompile under the evaluator's lock.

### A.21 D21 — The newest layer that carries a caller

A layer without a caller adds no information about who is calling: an API key, a basic-auth user, a client certificate or a backend credential says that a credential was valid, not who the subject and actor are. Letting such a layer hide the caller threw away what the token established and gained no safety: the earlier rationale, that an agent's API key would inherit a user's context and fail protections open, does not hold, because a bearer token already makes whoever holds it that user even with `jwt-auth` alone. It also hid the caller behind `aws-authentication` and `oauth2-generator`, which push an authenticated layer to carry a credential for the backend. `Caller` itself marks the layers that classified a caller, so no second field is needed and the two cannot disagree. No user needs a fallback to a layer without a caller, so `CallerLayer` returns nil instead, and analytics keeps its own rule for that case. Using one layer for `auth.*` and `caller.*` still keeps every record about one identity.

### A.22 D22 — JSONPath-subset claim paths

An array such as `["act", "sub_type"]` reads like a list of alternatives, not one path. JSONPath is already the gateway's convention for pointing into JSON (`pii-masking-regex`, the guardrails, `prompt-template` and `advanced-ratelimit` take a `jsonPath`), so operators meet one syntax. Bracket notation handles claim names with dots or slashes (Auth0's namespaced claims), which a dotted string could not. The explicit `$` makes the base object visible in every path. Only names are allowed: wildcards, filters, indexes and `..` can select several values or none, which a type test cannot interpret, so they are refused at compile time and a path always names exactly one value.

### A.23 D23 — Every path from the token root; inner actors untyped

The old form read actor rules against each actor's own `act` object unless the rule set `in = "token"`. Which object a path started from depended on where the rule sat, which was code-only knowledge and confused users. Reading every path from the root makes a path mean the same thing in every block. The cost is that a root-relative rule can describe only one actor, so only the acting party is typed. Inner actors are reporting-only under RFC 8693 (A.5), so no access decision loses information. A config that still sets `in` is refused as an unknown key rather than silently read with a different base.

### A.24 D24 — Type mappings

Most IdPs put a party's type in one claim (ThunderID `sub_type`, WSO2 IS `aut`). A mapping states that in one table instead of one rule per type. It is tried first and rules fill the gaps, so an IdP that marks agents and applications but not users can combine a mapping with one user rule; refusing the two together for one party was rejected because that case is common. The list-claim rule (every listed element must agree) avoids picking a type from an ambiguous claim. Values must be listed explicitly: a default where values equal the type names was rejected because it is another hidden default, and a claim value such as `user` from an unrelated IdP would then type callers silently.

### A.25 D25 — `foundMeans` only

The known registry IdPs (ThunderID `/agents/{id}`) answer 200 only for agents, so "found" is the type. No IdP with a mixed registry that reports a type field is known, so `typeField` / `typeValues` had no user and added compile-time and test surface. They can be added later as an additive change. With the root-relative paths of D23, the default ids are `$.sub` for the subject and `$.act.sub` for the actor.

### A.26 D26 — No `actorIssuer` setting

`unknown` protected one case: an IdP that puts an actor from another IdP in `act` without writing `act.iss`, so its id could collide with a local registry entry. None of the IdPs checked (`research-idps.md`) is known to do this: ThunderID writes `act.iss` for outside actors, Auth0, Okta and Entra don't federate actors in their documented flows, and WSO2 IS was unconfirmed. A setting kept for one unconfirmed IdP is surface without a user. It can be added back as an additive change if such an IdP appears.

### A.27 D27 — `caller.ActingType` instead of `caller.Involves`

`Involves` answered one agent-specific question, folded several meanings into `unknown` (an untyped party, any inner actor since D23, no caller context), and could not ask the same about users or applications. `ActingType` names the party making the call with the same four types for every IdP and every type, and the fail-safe pattern becomes "name the safe case" (`caller.ActingType != 'user'`), which also fires for `unknown` and for no caller context. Only the condition variable and the SDK helpers used `Involves`; analytics, metrics and the audit log never did, and nothing had shipped.

### A.28 D28 — No separate audit log

The audit log duplicated most of the traffic log: the same three kinds of sink, bounded asynchronous writes with counted drops, fail-closed startup, bodies off by default, and the decision and caller fields already in analytics. Its one record per decision is kept on the existing signals as the per-request decision list, with each decision's details. What only it offered was a destination and retention separate from payload debugging, and a pseudonymous-id mode. Neither was needed by a known user, and each can be added to the existing signals later without a redesign. A second logging subsystem, with its own configuration section, sinks and metrics, was harder to defend in review than the gap it closed. AWS API Gateway, Azure API Management, Apigee and Envoy also report authorization outcomes in their access logs and analytics rather than a separate stream.

### A.29 D29 — The engine gives decisions no policy's vocabulary

The gateway is generic: a policy's own concepts (an approval, its type, a request hash) belong to that policy, not to the engine. Promoting chosen detail keys to dedicated fields made one policy's vocabulary part of the gateway's analytics and traffic-log contract, and the decision list already carries every detail of every decision. Inferring a challenge from a `WWW-Authenticate` error value made the engine interpret responses on a policy's behalf; no built-in policy sends such a value, and a policy that challenges says so with `RecordDecision`. A derived decision is therefore always a deny, and a policy's own deny or challenge replaces it. For the same reason the engine reads no fault text: matching the D14 refusal by its message would have made one policy's wording part of the engine, and a reworded diagnostic would silently change the telemetry. The refusing policies report their decision instead.


### A.30 D30 — A complete caller with typed values

A policy should not have to know which object holds which part of the identity. Before, the subject's id lived only on the layer, so a policy called two resolvers and passed `layer.Subject` into `AgentID`, relying on both picking the same layer. The policy that builds the caller already has the id, so `callerctx.Attach` copies it in, and the copy comes from the layer so analytics and the caller can never report different users. Worked-out values stay methods, not stored fields, so a caller built by hand (in a unit test, or a future step that changes a type) cannot hold an `ActingType` that contradicts its actor; they cost a nil check and a field read. Facts as fields and worked-out values as methods is the standard library's pattern (`net/url.URL` has `Host` and `Hostname()`); `GetX()` wrappers on exported fields are not idiomatic Go. Named types give each closed set its constants in the signature, so editors offer them and a wrong value stands out, as `LookupOutcome` already did.

---

## Appendix B — Production readiness answers

| Question | Answer |
|---|---|
| How is it enabled; can it be disabled without a release? | Config per key manager (§6.3); removing the block and restarting disables it. |
| What happens on rollback? | §6.3, §6.4; remove `caller.*` conditions first. |
| New request-path dependency? | Only the optional lookup; bounded by P4, F1–F5, F11. |
| SLO impact | P1–P7. |
| How do operators know it works? | `caller_classifications_total` by type and source; lookup outcomes. |
| How do they know it is broken? | The §6.3 triggers; `caller_config_invalid`; the breaker gauge; the F rows. |
| Does it change existing responses? | Only through D14 (refused key manager) and D3 (dropped params), both announced (§3.6, §6.4). |
| Scalability limits | Per-process caches; N replicas multiply lookup calls; subject lookups scale with active users (§3.9). |
| Security review | §7. Every S has a test in §8; the adversarial review is folded in (`spec-review.md`). |
