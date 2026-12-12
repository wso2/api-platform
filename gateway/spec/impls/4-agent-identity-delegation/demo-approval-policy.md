# Demo policy: `agent-approval` (risk-based approval)

**Status:** Implemented as a dev policy (`gateway/dev-policies/agent-approval`, v0.2.0; unit
tests T1–T9 and R1–R12 pass with `-race`, 95.6% statement coverage; T10 needs the caller context
in the engine and T11–T13 run in the demo setup). Design for the ThunderID / Auth0 / LangChain
demo. Demo-only: not for production (see §6). Owner decisions recorded 2026-12-10: approval by
CIBA with an email link; LangChain agent on DeepSeek through OpenRouter; ThunderID first, Auth0
on a new free dev tenant afterwards. v0.1.0 always asked; v0.2.0 adds optional risk rules
(trusted low value, trusted agent, external agents) that are off by default, and records every
decision for observability.

**Relation to the main spec.** [`spec.md`](./spec.md) builds the caller context and leaves
allow/deny and approvals out of scope (N1). This policy is the smallest consumer of it. It is a
cut-down version of the planned `approval-authz` policy: one approval type, one amount
threshold read from the body, exact matching of chosen top-level body fields (`bindFields`), no
use counting.

---

## 1. What it does

An operation that an AI agent may call only with the user's live approval.

1. The API owner attaches `agent-approval` to the operation (for example `POST /bookings`) with
   `executionCondition: "caller.Agent != ''"`, so it runs only when an agent is acting (main spec
   §5.4). People and plain applications are not affected.
2. The policy looks in the verified token for an `authorization_details` entry (RFC 9396) whose
   `type` equals the configured `approvalType`.
   - **Present:** the request continues.
   - **Absent:** unless a configured risk rule lets the request through (§4.1), the gateway
     answers `401` and tells the agent exactly what to get approved.
3. The agent asks the identity provider for that approval with CIBA. The IdP emails the user a
   link; the user approves; the agent polls for a new token that carries the approval and
   retries.

```
LangChain agent ──POST /bookings (token: no approval)──► gateway: jwt-auth → agent-approval
        ◄── 401  WWW-Authenticate: Bearer error="insufficient_authorization",
                 authorization_remediation="<base64url {authorization_details:[…]}>"
        │
        ├─ POST /oauth2/ciba        login_hint=<user>, authorization_details=[…],
        │                           binding_message="Book flight LH123?"      ──► ThunderID
        │                                                    ThunderID ──email link──► user
        │                                                    user taps Approve
        ├─ POST /oauth2/token       grant_type=urn:openid:params:grant-type:ciba,
        │                           auth_req_id=…   (poll until approved)      ──► ThunderID
        │   ◄── access token with  "authorization_details":[{"type":"flight_booking",…}]
        │
        └─ POST /bookings (new token) ──► jwt-auth → agent-approval: approval present → backend
```

## 2. Platform facts it relies on

| Fact | Evidence |
|---|---|
| jwt-auth copies every non-standard claim, structure preserved, into `AuthContext.TypedProperties`. `authorization_details` arrives as `[]interface{}` of objects. | `gateway-controllers/policies/jwt-auth/jwtauth.go:1871-1912,2838-2839` |
| ThunderID's CIBA endpoint accepts RFC 9396 `authorization_details` and a `binding_message`, and polls (no ping/push). | ThunderID `backend/internal/oauth/oauth2/ciba/model.go:100`, `ciba/service.go:649-690`, `ciba/model.go:52` (commit `e085118`) |
| ThunderID's CIBA grant writes the granted details into the access token's `authorization_details` claim. | `oauth2/granthandlers/ciba.go:239-269`, `oauth2/tokenservice/builder.go:523` |
| ThunderID notifies the user with a link (invite executor) over its email (SMTP) connection. | `ciba/service.go:161-165`, `internal/connection/email_smtp.go` |
| A policy that only reads `AuthContext` runs in the request-header phase; no body buffering. | `sdk/core/policy/v1alpha2/interface.go` (`RequestHeaderPolicy`) |
| A policy asks for the body through `Mode()` (`RequestBodyMode: BUFFER`), not through `policy-definition.yaml`; the engine skips `OnRequestBody` when the mode is `SKIP`, evaluates `executionCondition` in the body phase too, and runs body policies inline (body `Present=false`) for a bodyless request. | `policy-engine/internal/executor/chain.go:249-300`, `internal/kernel/execution_context.go` (`requestHasNoBody`, `processRequestBodyForEmptyRequest`) |
| `ResolveCaller` gives the caller on the first authenticated node: trust tier, actor, depth, `ExternalInChain`, `ChainTruncated`. | `sdk/core/policy/v1alpha2/caller_context.go` |
| The analytics system policy JSON-encodes `SharedContext.Metadata` into `x-wso2-metadata` on the response and on the fault path; the traffic log reads it as `$ctx:metadata[...]`. Arbitrary analytics-metadata keys are *not* copied into the analytics event. | `system-policies/analytics/analytics.go` (`populateGenericMetadata`, `OnFault`), `policy-engine/internal/analytics/analytics.go:581-593`, `internal/analytics/publishers/global_properties.go` |
| The SDK gives policies no metrics or tracing API. | `sdk/core` (no metric/span types) |
| `caller.Agent` in `executionCondition` comes from the main spec. | `spec.md` §5.4 |

To confirm during setup: ThunderID needs the `flight_booking` authorization-details type
registered (the CIBA grant validates types through `h.authzDetails`); Auth0 must allow CIBA with
email and `authorization_details` on the free dev tenant.

## 3. Parameters (API YAML)

| Param | Type / default | Meaning |
|---|---|---|
| `approvalType` | string, required, `^[a-z0-9_:.-]{1,64}$` | The `authorization_details.type` that counts as approval, e.g. `flight_booking`. |
| `details` | object, default `{}`, at most 16 keys, string/number/bool/list-of-string values | Extra fields put in the requested detail, e.g. `{actions: ["book"], description: "Book a flight"}`. Static text; request values are added only through `bindFields`. |
| `bindFields` | list of 1–8 distinct top-level body field names, `^[A-Za-z_][A-Za-z0-9_]{0,63}$`, none of them `type` or a `details` key; off when absent | Copied from the request into the requested detail (so the user sees them), and an approval counts only when its values for them equal the request's; a field absent from the request must be absent from the approval. A bound value that is not a string (≤ 256 bytes), a finite number or a boolean, or a non-object body, makes the request not approvable (403 `not_approvable`). Buffers the body. |
| `trustTiers` | list of 1–16 tier names, `^[A-Za-z0-9_:.-]{1,64}$`; off when absent | Rule 2: tiers (from the key manager's `caller.trustTiers`) whose low-value requests need no approval. Set together with the next two. |
| `amountField` | string, `^[A-Za-z_][A-Za-z0-9_]{0,63}$` | Rule 2: top-level field of the JSON request body holding the amount, e.g. `price`. |
| `autoApproveMaxAmount` | number ≥ 0 | Rule 2: highest amount (inclusive) allowed without approval. |
| `trustedAgents` | list of 1–64 agent ids (1–256 chars); off when absent | Rule 3: acting agents (`act.sub`, or `sub` when the agent is the subject) that need no approval. |
| `maxDelegationDepth` | integer 0–10, default 1; needs `trustedAgents` | Rule 3: deepest delegation chain a trusted agent may act through. |
| `externalAction` | `challenge` (default) or `deny` | Rule 4: with an external agent in the chain, ask for approval (401) or refuse (403). |

No system parameters. Unknown parameters are rejected (`additionalProperties: false`), and so
is a partial rule (e.g. `trustTiers` without `amountField`), at deployment.

Example:

```yaml
operations:
  - method: POST
    path: /bookings
    policies:
      - name: jwt-auth
        version: v1
        params: { audiences: ["travel-api"] }
      - name: agent-approval
        version: v0
        executionCondition: "caller.Agent != ''"
        params:
          approvalType: flight_booking
          details: { actions: ["book"], description: "Book a flight for the user" }
          trustTiers: ["first-party"]       # optional risk rule 2
          amountField: price
          autoApproveMaxAmount: 300
```

## 4. Behaviour

Request-header phase only, unless rule 2 is configured: then `Mode()` skips the header phase and
buffers the request body, and the whole decision runs in `OnRequestBody`.

1. Find the authenticated layer: `policy.ResolveAuthNode(ac)` (main spec D21). If there is none,
   answer `401` with the platform's unified auth-failure body (fail closed; jwt-auth normally
   rejects first).
2. Read `TypedProperties["authorization_details"]`. It is accepted only if it is an array; each
   element is considered only if it is an object whose `type` is a string. Anything else counts
   as "no approval" (never a crash, never a pass).
3. If any element's `type` equals `approvalType` exactly (case-sensitive): continue the request.
   Nothing else in the element is checked (owner decision: no matching).
4. Otherwise apply the risk rules (§4.1); if none lets the request through, answer `401`:

```
HTTP/1.1 401 Unauthorized
WWW-Authenticate: Bearer error="insufficient_authorization",
  error_description="User approval is required for this operation.",
  authorization_remediation="eyJhdXRob3JpemF0aW9uX2RldGFpbHMiOlt7InR5cGUiOiJmbGlnaHRfYm9va2luZyIs…"
Content-Type: application/json

{"error":"insufficient_authorization",
 "message":"User approval is required for this operation.",
 "authorization_details":[{"type":"flight_booking","actions":["book"],
                           "description":"Book a flight for the user"}]}
```

`authorization_remediation` is base64url (no padding) of
`{"authorization_details":[<detail>]}`; the body repeats the detail so a plain HTTP client need not
decode the header. The detail is built once, at policy creation, from `approvalType` and
`details`, so the response never echoes request data.

### 4.1 Risk rules and decision order

Evaluated top to bottom; the first that applies decides. Each records a reason (§7).

| Order | Rule | Condition | Result | Reason |
|---|---|---|---|---|
| 0 | – | no authenticated layer | 401 unified auth body | `unauthenticated` |
| 1 | `allow_approved` | token carries the approval (step 3) | continue | `approved_token` |
| 2 | `deny_external` | `ResolveCaller` ok and `ExternalInChain` | 401 challenge, or 403 with `externalAction: deny` | `external_challenged` / `external_denied` |
| 3 | `allow_trusted_low_value` | rule configured, `TrustTier` in `trustTiers`, body amount ≤ `autoApproveMaxAmount` | continue | `trusted_low_value` |
| 4 | `allow_trusted_agent` | `AgentID(sub)` in `trustedAgents`, `DelegationDepth` ≤ `maxDelegationDepth`, chain not truncated, actor not malformed | continue | `trusted_agent` |
| 5 | challenge | none of the above | 401 challenge (as above) | `challenged` |

Precedence: an approved token wins over everything (the user said yes); an external agent in
the chain beats rules 3 and 4, so it is never auto-approved. Fail closed: no caller context, an
absent, non-JSON-object or larger-than-64-KiB body, a missing, non-numeric (string, null, object),
negative or out-of-range amount, a truncated chain or a malformed actor each make their rule not
match; with no rule matching the request is challenged. Nothing errors open. Without a caller
context `ExternalInChain` is unknown, so the request is challenged (never denied, never allowed).

The 403 body is fixed: `{"error":"forbidden","message":"This operation is not available to
external agents."}` with fault `900908`/`authorization`. The challenge is byte-identical to the
v0.1.0 one whichever reason produced it, so the demo agent handles it the same way.

**The amount comes from the client.** The gateway checks only what the body claims. The demo
backend therefore rejects (`409 price_mismatch`) a booking whose `price` differs from the
flight's real price, so an agent cannot claim a cheap price to skip approval; a production
policy would take the amount from a trusted source.

## 5. Tests

| # | Case | Expect |
|---|---|---|
| T1 | Token with `authorization_details:[{type:flight_booking}]` | continue |
| T2 | Token with no `authorization_details` | 401, header and body as §4 |
| T3 | `authorization_details` with another type only | 401 |
| T4 | Matching type in second element | continue |
| T5 | `authorization_details` is a string / object / `[42]` / `[{type:7}]` | 401, no panic |
| T6 | Type differs only in case (`Flight_Booking`) | 401 |
| T7 | No authenticated layer in `AuthContext` | 401 unified body |
| T8 | `approvalType` missing or bad pattern; `details` with an object value; unknown param | factory error at deploy |
| T9 | Header value decodes to exactly the body's `authorization_details` | equal |
| T10 | With `executionCondition: caller.Agent != ''`: user-only token without approval | continue (policy skipped) |
| T11 | End-to-end on ThunderID: 401 → CIBA → email link → approve → poll → retry | 2xx |
| R1 | No new params: callers a rule would allow (first-party agent, vetted agent, external agent, no caller) | 401 with byte-identical header and body to golden values; header-only mode |
| R2 | Rule 2: first-party, amount 280 / 300 (equal) / 0 | continue, `trusted_low_value` |
| R3 | Rule 2: amount 300.01, tier not listed, no tier | 401 `challenged` |
| R4 | Rule 2 fail-closed: missing / string / null / object / negative / `1e400` amount, wrong-case field, bad JSON, array body, >64 KiB, empty, not present, nil body, no caller | 401 `challenged` |
| R5 | Rule 3: listed agent at depth 1, agent as subject at depth 0, default depth | continue, `trusted_agent` |
| R6 | Rule 3: not listed, depth 2 > 1, chain truncated, malformed actor, user id listed, no caller | 401 `challenged` |
| R7 | Rule 4: external beats low value and trusted agent; `deny` gives 403; no caller with `deny` | 401 `external_challenged`; 403 `external_denied`; 401 `challenged` |
| R8 | Rule 1 beats external deny, a bad body and low value | continue, `approved_token` |
| R9 | Both rules: expensive but vetted agent; cheap; neither | `trusted_agent`; `trusted_low_value`; 401 |
| R10 | Nil auth context / unauthenticated layer / nil request, shared or body context, in both phases | 401 unified body, `unauthenticated` |
| R11 | Every decision sets the reason in shared metadata, analytics metadata and dynamic metadata, and nothing else (no ids, no amounts); responses never echo token or body data; caller context not mutated | equal |
| R12 | Invalid rule params (partial rule 2, bad tier, bad field, negative or string max, empty or too many agents, depth without agents or out of range, bad `externalAction`) | factory error at deploy |
| T12 | Demo: agent books UL225 sending `price: 240` | 201 without approval; traffic log `approval=trusted_low_value` |
| T13 | Demo: agent books SQ469 sending `price: 365` | 401 challenge; traffic log `approval=challenged` |
| T14 | `bindFields: [flight, date, price]`: SQ469 at 365 without approval | 401 challenge whose detail carries `flight: SQ469, date, price: 365` |
| T15 | Token approved for SQ469/365, request SQ469/365 | 201 (`approved_token`) |
| T16 | Token approved for SQ469/365, request LH123/690 | 401 challenge for LH123/690; audit detail `approval=not_matched` |
| T17 | `bindFields` value is an object, null, list or a string over 256 bytes, or the body is not a JSON object | 403 `not_approvable`, never challenged or allowed |

## 6. Known limits (why it is demo-only)

- **Top-level fields only.** `bindFields` matches top-level body fields exactly; the operator
  must list every field that makes two requests different bookings. Without `bindFields`,
  approval for "book a flight" lets the agent book any flight until the token expires.
- **Client-supplied amount.** Rule 2 trusts the amount in the body; only the backend's price
  check stops an agent from understating it. Only a top-level JSON field is read.
- **Body buffering.** With rule 2 on, every agent request to the operation is buffered (the
  policy reads at most 64 KiB; a larger body is not low value). The planned `approval-authz` adds limits, request matching and
  use counting.
- **No use counting.** Replaying the approved token works until `exp`. Keep the CIBA token
  lifetime short in the demo (ThunderID app setting, e.g. 5 minutes).
- **Agent-only depends on the main spec.** Until `caller.Agent` exists, attaching the policy
  without `executionCondition` asks *every* caller for approval.
- **JWT only.** opaque-token-auth keeps only a JSON string of `act`
  (`opaquetokenauth.go:757-769`), and its handling of `authorization_details` is unverified.

## 7. Where it lives

`gateway/dev-policies/agent-approval/` (`go.mod`, `agentapproval.go`, `agentapproval_test.go`,
`policy-definition.yaml`), registered in `gateway/build.yaml` with `filePath` for local builds
only; the `filePath` entry is removed before any commit. `go.mod` replaces the SDK with the
repository copy (`../../../sdk/core`) for standalone tests; the builder ignores that replace and
compiles against the engine's own SDK replace.

## 8. Observability

Every decision, allow or refuse, publishes one reason from the bounded set `approved_token`,
`trusted_low_value`, `trusted_agent`, `external_challenged`, `external_denied`, `challenged`,
`unauthenticated`. No ids, amounts or other request values are published.

| Where | Key | Reaches |
|---|---|---|
| `SharedContext.Metadata` | `agent_approval_decision` | Exported by the analytics system policy as `x-wso2-metadata` (response and fault paths) → stdout traffic log via `$ctx:metadata[...]`, and the analytics event's `x-wso2-metadata` property (OTel publisher). |
| Action `AnalyticsMetadata` | `agent_approval_decision` | Envoy dynamic metadata `analytics_data`; not copied into the analytics event by the engine today. |
| Action `DynamicMetadata` | namespace `agent_approval`, key `decision` | Envoy dynamic metadata, e.g. for Envoy access-log formats. |

Traffic log (`demo/gateway/config.toml`):

```toml
[traffic_logging.properties]
approval = "$ctx:'agent_approval_decision' in metadata ? metadata['agent_approval_decision'] : ''"
```

The guard keeps the field empty for requests the policy skipped (no agent acting).

**Metrics and spans.** The SDK offers policies no metrics or tracing API (the engine's own
per-policy spans and `PolicySkippedTotal` are internal), so the policy emits neither. Decision
counts come from the traffic log or analytics by grouping on the reason.
