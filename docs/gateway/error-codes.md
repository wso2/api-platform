# Gateway error codes

Every error the gateway describes carries a `code` in its `FaultDetails` — a policy's rejection
that declared one, an engine failure, or a router failure with `handle_upstream_faults` on. A
backend's own error and a rejection from a policy that declares nothing carry none. This is the
reference for what the codes are and how to pick one when adding a new failure.

The short version: **codes are six-digit numeric strings, drawn from an existing registry
wherever one already covers the condition.** They are not a new namespace.

---

## Range membership is part of the contract

This is the part that is easy to miss, and the reason a code cannot simply be allocated at
will.

A code's **category** is the range it falls in (`start <= code < end`). The gateway itself does
not classify by code, but anything consuming the codes does — a dashboard or alert grouping the
analytics event's `wso2ErrorCode`, or a client reading the `code` in an error body — and a code
outside every range reads as `other` there, however specific its meaning. The SDK exports the
bounds as `policy.*RangeStart` / `*RangeEnd` so consumers can test against them. (The analytics
event's own `errorType` is unaffected: it comes from Envoy's response flags and the HTTP status,
as it did before fault codes existed.)

| Category | Range |
|---|---|
| Authentication | `900900` – `901000` |
| Throttling | `900800` – `900900` |
| Target (upstream) connectivity | `101500` – `101600` |

So a new code for an upstream failure has to land **inside** `101500`–`101600`, or anything
grouping by range stops seeing it as an upstream failure at all. Picking a number outside the
range does not just lose a label — it silently reclassifies the event for every consumer.

## Who owns which block

Ranges above decide the *category*. This decides who may allocate a number at all.

| Block | Owner | Notes |
|---|---|---|
| `101500`–`101600` | Synapse | Target connectivity. Reuse only. |
| `303001` | Reserved | Endpoint suspended. |
| `900000`–`904999` | Reserved (data plane) | Reuse only. Frontier is `904015`. |
| `905000`–`905999` | This gateway (engine) | Conditions the reserved blocks do not cover. |
| `906000`–`906399` | This gateway (guardrail) | Every guardrail rejection. See below. |
| `960000`–`964999` | WSO2-shipped policies | `960000`–`960007` are shared by every shipped policy; see below. |
| `965000`–`969999` | **Reserved for users** | See below. |
| `990000`–`999999` | Reserved (control plane) | Not for data-plane bodies. |

Blocks not listed are unallocated. Do not use one — an unallocated number carries no more
information than the HTTP status beside it, and forecloses the block for whoever needs it later.

---

## The codes the gateway emits

### Upstream — produced by the router, described by the engine

The engine describes a router failure only when `handle_upstream_faults` is on; with it off, the
failure is an ordinary response and carries no code.

| Condition | Code | Origin |
|---|---|---|
| Could not connect / connection reset | `101503` | Synapse `NHTTP_CONNECTION_FAILED` |
| Upstream did not respond in time | `101504` | Synapse `NHTTP_CONNECTION_TIMEOUT` |
| No healthy host to route to | `303001` | endpoint suspended |
| Router failure, no more specific cause | `101599` | top of the target-failure range |

`303001` sits outside the target range, so a consumer grouping by range does not see it as an
upstream failure. Analytics still classifies a no-healthy-host failure as
`TARGET_CONNECTIVITY` / `CONNECTION_SUSPENDED`, from Envoy's own `no_healthy_upstream` flag
rather than from the code — the same distinction the router draws between
`no_healthy_upstream` and `upstream_reset`.

`101599` is the top of the target range on purpose: it has to be inside the range to classify
correctly, and Synapse allocates upward from `101500`, so the top is the far end from whatever
it takes next.

### Produced by the engine itself

| Condition | Code |
|---|---|
| Policy chain failed to execute | `905003` |
| Request body over the decompression ceiling | `905004` |
| Route has no policy chain | `905005` |
| Resolver could not turn the request into an operation | `905006` |
| Content coding the gateway cannot decode | `905007` |
| A request routed to a global Backend the gateway can't reach | `905008` |
| Resolver found no operation for the request | `900906` |

`905005` is distinct from `905003` because it is a different thing to fix: the chain never
arrived, rather than arrived and failed. Both are opaque 500s to the caller.

`905008` is a `503` with the body
`{"error":"Service Unavailable","message":"The request could not be processed.","error_id":"<id>"}`.
That is the default response: fault policies and the error response formatter see the failure as
`905008`, and can replace it.
The engine answers it when it would route the request to:

- a fixed `targetUpstream` that names neither one of the API's upstream definitions nor a
  Backend on the gateway (for example a Backend not created yet). An API whose own
  `upstream.main.ref` or `upstream.sandbox.ref` names a Backend that doesn't exist is refused at
  deploy, so its own upstream gets here only when the Backend is removed while it is deployed;
- a Backend removed while the request was in flight;
- a Backend that moved to a new revision after a policy looked it up or, for an API's own
  upstream, after the request's policies saw it as the default upstream. The log marks it with
  `revision_changed=true`;
- a templated Backend without a valid key. The log marks it with `key_rejected=true`;
- a templated Backend whose key expands its host to a hostname the network access control
  denies. The log marks it with `host_refused=true`;
- a Backend, from a route that has one fixed upstream: a GraphQL API's, or an Agent's that has
  no upstream definitions. Only a policy that names a Backend and nothing else gets here. A
  fixed `targetUpstream` is ignored on such a route, as it was before Backends existed, and the
  request goes to the API's own upstream. The log marks it with `fixed_route=true`.

The request fails closed rather than falling back to the API's own upstream, and the gateway
doesn't retry it. Later requests succeed with no change to the API once the cause is gone: the
Backend exists on the gateway that serves them, a templated Backend gets a valid key, and that
key expands its host to a hostname the network access control allows. The Backend name goes to
the log under the `x-error-id`, never to the caller.

The built-in dynamic-endpoint policy routes only to a fixed `targetUpstream`, so its requests get
the engine's answer above. A custom policy that chooses the Backend per request can refuse a
request it can't route itself, and records that as the shared policy fault `960007`
(`FaultCodeNoBackendAvailable`). The SDK gives it the engine's check for a templated Backend's
key and host, so it can refuse what the engine would. To keep the engine's guarantee, it should
answer with the same `503`, `error` and `message`, so the response never says why and a caller
can't tell a Backend that doesn't exist from one the API may not reach. The engine's own `905008`
adds an `error_id`.

`905008` covers the decision the policy engine makes. Once it has answered, Envoy routes the
request to the cluster it named. A Backend update sends Envoy the new revision's cluster, then
sends the policy engine the new record, then removes the previous cluster. The gateway doesn't
wait for Envoy or the policy engine to apply one step before sending the next. So a request can
name a cluster Envoy doesn't hold yet, or one it has already removed. Envoy then answers with its
own `503` (response flag `NC`, no cluster), without a `905008` body. How long this can last
depends on how quickly Envoy and the policy engine apply configuration; the gateway sets no bound
on it, so while either of them hasn't applied the update, these `503`s continue.

A templated Backend's host is resolved per request. When it does not resolve, or resolves only to
addresses the gateway's network access control refuses, the router answers `503`, and fault
policies and the error response formatter see an upstream it could not reach (`101503`). When the
DNS cache is full (`router.upstream.backend_dns_cache.max_hosts`), they see an unavailable
upstream (`303001`).

Resolution failures are coded by the **status**, never one code per internal failure kind. The
status already tells a caller which class of thing went wrong, so a code tracking it discloses
nothing further — whereas a code per kind would let a caller tell an unparseable body from an
invalid one, which is resolver internals. So the four conditions that all mean `400` share
`905006`, a missing operation reuses `900906` (APIM's resource-not-found code), an oversized
payload reuses `905004`, and every 500 among them is `905003`. The kind still
reaches the log, the metric and the span.

No reserved block has a code or a category for these, so they are allocated in `905xxx` —
above the `904015` frontier, so they cannot collide with a control-plane code. They classify as
`other`, which is the honest outcome: there is no existing category to claim, and squatting
inside a reserved range to borrow its
label would mis-report them as target or auth failures.

### Emitted by policies

A policy describes its own rejection, so these are the policy's to choose. Reuse these:

| Condition | Code | Name |
|---|---|---|
| No credentials presented | `900902` | `API_AUTH_MISSING_CREDENTIALS` |
| Credentials rejected | `900901` | `API_AUTH_INVALID_CREDENTIALS` |
| Authenticated but not permitted | `900908` | `API_AUTH_FORBIDDEN` |
| Token expired | `900903` | `API_AUTH_ACCESS_TOKEN_EXPIRED` |
| Scope insufficient | `900910` | `INVALID_SCOPE` |
| Subscription inactive | `900909` | `SUBSCRIPTION_INACTIVE` |
| API blocked | `900907` | `API_BLOCKED` |
| Other authentication failure | `900900` | `API_AUTH_GENERAL_ERROR` |
| Guardrail intervened, kind unspecified | `906000` | `GuardrailCodeIntervened` |
| Throttled — API level | `900800` | `API_THROTTLE_OUT_ERROR_CODE` |
| Throttled — resource level | `900802` | `RESOURCE_THROTTLE_OUT_ERROR_CODE` |
| Throttled — application level | `900803` | `APPLICATION_THROTTLE_OUT_ERROR_CODE` |
| Throttled — subscription level | `900804` | `SUBSCRIPTION_THROTTLE_OUT_ERROR_CODE` |
| Blocked by policy | `900805` | `BLOCKED_ERROR_CODE` |
| The policy could not do its own job | `960000` | `FaultCodeMediationFailed` |
| The request body could not be read | `960001` | `FaultCodeInvalidRequestBody` |
| The provider's stream ended with a failure mid-response | `960002` | `FaultCodeProviderStreamFailed` |
| A model-routing policy has no model left to route to | `960003` | `FaultCodeNoModelAvailable` |
| A request header could not be used | `960004` | `FaultCodeInvalidRequestHeader` |
| The request path or query string could not be used | `960005` | `FaultCodeInvalidRequestURI` |
| The request names a model the endpoint does not serve | `960006` | `FaultCodeModelNotFound` |
| A backend-routing policy has no Backend it may route the request to | `960007` | `FaultCodeNoBackendAvailable` |

### Guardrail codes: `906000`–`906399`

Every guardrail rejection carries a code from this one block, so "was this a guardrail
rejection?" is a single range test — the same rule every other category follows. The codes are
in the SDK as `policy.GuardrailCode*` (Go) and
`apip_sdk_core.policy.v1alpha2.GuardrailCode` (Python).

`906000` is the generic: use it when the guardrail has nothing more specific to say, which is
the common case, since the policy name usually already answers it. Reach for a specific code
when a caller has to branch on which rejection it was — a self-harm rejection and a violence
rejection may need routing to different places, and only the code can tell them apart.

It sits at the head of the block, outside all four groups, so a group test never matches it.

| Group | Range | Question it answers |
|---|---|---|
| Content safety | `906001`–`906099` | what the content was judged to **be** |
| Sensitive data | `906100`–`906199` | what the content **contained** |
| Shape | `906200`–`906299` | what **shape** the content had |
| Intent | `906300`–`906399` | what the content **meant** |

| Condition | Code | Constant |
|---|---|---|
| Rejected, kind unspecified | `906000` | `GuardrailCodeIntervened` |
| Hate | `906001` | `GuardrailCodeHate` |
| Sexual | `906002` | `GuardrailCodeSexual` |
| Self-harm | `906003` | `GuardrailCodeSelfHarm` |
| Violence | `906004` | `GuardrailCodeViolence` |
| Harassment | `906005` | `GuardrailCodeHarassment` |
| Dangerous or illegal activity | `906006` | `GuardrailCodeDangerousActivity` |
| Profanity | `906007` | `GuardrailCodeProfanity` |
| Prompt injection / jailbreak | `906008` | `GuardrailCodePromptInjection` |
| Unsafe, no category given | `906099` | `GuardrailCodeUnsafeContent` |
| PII detected | `906101` | `GuardrailCodePII` |
| Credential or secret detected | `906102` | `GuardrailCodeCredential` |
| Word count | `906201` | `GuardrailCodeWordCount` |
| Sentence count | `906202` | `GuardrailCodeSentenceCount` |
| Content length | `906203` | `GuardrailCodeContentLength` |
| Schema mismatch | `906204` | `GuardrailCodeSchema` |
| Pattern match | `906205` | `GuardrailCodePattern` |
| URL not allowed | `906206` | `GuardrailCodeURL` |
| Semantic match against a blocked prompt | `906301` | `GuardrailCodeSemanticMatch` |

The grouping is part of the contract. A caller asking "was this any content-safety rejection?"
tests `906001 ≤ code < 906100` rather than enumerating categories, so a new category must land
inside its own group. Allocate within a group; never append to the end of the block.

### Policy codes: `960000`–`964999` shipped, `965000`–`969999` reserved for users

A policy — WSO2's or a customer's — will sometimes reject for a reason no reserved block
covers: a translation failure, a domain rule, a tenant-specific check. Neither belongs in a
reserved range,
so the `96xxxx` space carries both, split so the two can never collide:

| Sub-block | Who allocates |
|---|---|
| `960000`–`964999` | **WSO2-shipped policies.** |
| `965000`–`969999` | **Customer policies.** WSO2 does not allocate here, so a code placed here will not later collide with a product code. |

Shipped policies share these codes rather than allocating one per policy, because the failing
policy's name already reaches the fault chain and analytics as `FaultDetails.Policy`:

| Code | Constant | Use it when |
|---|---|---|
| `960000` | `FaultCodeMediationFailed` | the policy could not do its own job — a transformation, credential or rewrite it could not complete. The failure is the gateway's. |
| `960001` | `FaultCodeInvalidRequestBody` | the caller's payload could not be read — malformed JSON, a body whose shape the configuration does not fit. The failure is the caller's. |
| `960002` | `FaultCodeProviderStreamFailed` | the provider ended a streamed response with a failure after it began — an error event or exception frame. The failure is the provider's. Not `101599`: that code is the router's, and the router saw a stream that completed normally. |
| `960003` | `FaultCodeNoModelAvailable` | a model-routing policy has no model left to send the request to — every configured model suspended or excluded. Not `303001`: the router was never asked. |
| `960004` | `FaultCodeInvalidRequestHeader` | a request header the policy needed is missing, malformed, or contradicts the body — for example an MCP mirrored header that does not match the JSON-RPC message. The failure is the caller's. |
| `960005` | `FaultCodeInvalidRequestURI` | the request path or query string the policy needed could not be used — a query string that does not parse, a path that does not match the shape the policy rewrites. The failure is the caller's. |
| `960006` | `FaultCodeModelNotFound` | the request names a model the endpoint does not serve — no deployed Model answers to it there. The same code whether the model does not exist or is not served on that endpoint, so it cannot tell a caller which models exist. Not `960001`: the request was well formed. Not `960003`: the caller named a model, rather than a router running out of them. The failure is the caller's. |
| `960007` | `FaultCodeNoBackendAvailable` | a backend-routing policy can route the request to no Backend it may use — the value it chose names none, or one outside the API's allowlist, or the Backend it chose can't take the request. The request never reached an upstream. |

The block is deliberately outside every classification range, so a code in it is categorised as
`other`. That is the correct outcome rather than a limitation — the ranges encode an existing
taxonomy, and a condition it has no code for has no place in it. Reaching into a range to
borrow a label would mis-report the failure as an auth, throttling or upstream fault.

So the choice is: **if a reserved block has a code for the condition, reuse it; if none does,
allocate in `965000`–`969999`.** Do not invent a number outside both — a code in no range and no
reserved block is indistinguishable from a typo.

Subdivide the block per policy or per team rather than allocating one code at a time, and keep
the allocation somewhere a reviewer can find it:

```go
// Codes 965100-965199 are this policy's.
const (
    codeContractExpired   = "965100"
    codeRegionNotLicensed = "965101"
)
```

`965000`–`969999` is for deployment-specific conditions. A code that would be useful to every
user of the product belongs in the shared registry instead — raise it rather than allocating it
privately.

---

## Where these are defined

Two places, for two audiences, pinned against each other by a test.

**Policies read the SDK**: `sdk/core/policy/v1alpha2/fault_codes.go` holds every code as a
string constant — `FaultCode*` for the reused codes, `GuardrailCode*` for content
rejections — alongside `FaultType*`, `FaultSource*` and the range boundaries. This is the file
to reach for when writing a policy. It exists because a policy lives in its own module and
cannot import an `internal` package, so before it the shipped catalogue re-typed nine shared
codes as string literals **seventy-one times**, with no declaration to check them against.

**The engine reads analytics**: `gateway/gateway-runtime/policy-engine/internal/analytics/constants.go`
holds the **integer** form of the few codes it declared before the SDK's vocabulary existed —
the throttling and Synapse transport codes. The classification ranges are not copied there.

For the codes declared in both places, agreement is enforced by test rather than by
construction, because neither can import the other. `internal/kernel` is the only package that
sees both: `TestSDKFaultCodesMatchAnalytics` and `TestGatewayFaultCodes` fail if the two drift.
The engine's own private constants (`internal/kernel/fault_source.go`) are now aliases for the
SDK's, so the string form has exactly one declaration in the product.

Note the asymmetry, and that it is the direction to prefer: `constants.go` holds only the
reused codes. Codes this gateway defined — the 905xxx engine block and the 906xxx guardrail
sub-codes — are declared in the SDK alone, so for those there is no second copy and nothing to
keep in step.

The guardrail sub-codes are declared **only** in the SDK (`sdk/core/policy/v1alpha2`,
`GuardrailCode*`, mirrored as `GuardrailCode` in the Python SDK) — block bounds included. There
is no second copy in `constants.go`, so for this family there is no drift to guard against:
`TestGuardrailCodesLandInTheirOwnGroup` (SDK) checks group membership and uniqueness,
`TestGuardrailBlockCollidesWithNothingTheEngineEmits` (kernel) checks the block overlaps no
classification range and no engine code, and `test_guardrail_codes_match_the_go_sdk`
(Python SDK) checks the two languages spell every code the same way.

A deployment's own codes (`965000`–`969999`) have no SDK home by design: keep them as constants
in the policy that uses them, allocated as shown above.

---

## Adding a code

1. **Does a reserved block already have one for this condition?** Check the tables above. If
   so, use it — do not allocate a parallel code for the same thing.
2. **Which category does the failure belong to?** If it is an upstream, auth, throttling or
   guardrail failure, the code must fall inside that range or it will be categorised as
   `other`.
3. **Only if neither applies**, allocate a new code: `905xxx` for a condition inherent to the
   gateway, `965000`–`969999` for one specific to a deployment. Both fall in no category.
4. For a gateway code, declare it in the SDK (`fault_codes.go`), derive it where it is used, and
   extend `TestGatewayFaultCodes`. Keep a deployment code in the policy that uses it.

### A code deliberately not reused

`900967` is a control-plane internal-error code, and reaches a data-plane body only through one
policy's bug. It is not a data-plane code.

The control-plane code set as a whole is not a source for these: many of its codes carry more
than one meaning, and where it overlaps the data plane the two frequently disagree. The
data-plane codes above are a smaller, internally consistent registry; that is the one to reuse.
