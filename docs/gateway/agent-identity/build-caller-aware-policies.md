# Build policies that use the caller context

This page is for **policy developers** who write custom gateway policies in Go or Python. It shows how a policy reads the [caller context](index.md#the-caller-context) (who the subject is, which agent acts for them, whether another IdP vouched for that agent) and how it reports its decisions so they reach metrics, traces and analytics.

If you only need to switch an existing policy on or off by caller, you don't need code: use `executionCondition` (see [Apply policies by caller](apply-policies-by-caller.md)). Write a policy when you need more, for example the full delegation chain, a header for the backend, or a decision that combines the caller with the request.

To build a custom policy into a gateway image, see [Customizing the gateway by adding and removing policies](../../cli/customizing-gateway-policies.md).

**Go or Python.** Both read the same caller context. Only Go policies can [report decisions](#report-decisions) of their own (`allow`, `deny` or `challenge`, with your own reason). A Python policy's rejection is recorded only when it returns a 401 or 403 with an authentication or authorization fault, as a `deny` whose reason is the fault code. Choose Go if your decisions must appear in metrics, traces and analytics with their own reasons.

The path this page follows, and that the SDK supports:

1. An authentication policy (`jwt-auth`, `mcp-auth` or `opaque-token-auth`) runs first and attaches the caller context to the request.
2. Your policy reads it with `ResolveCaller` (Python `resolve_caller`) in its request handler, and handles the case where there is none.
3. In Go, your policy reports what it decided with `RecordDecision`; your unit tests read those decisions back with `TakeDecisions`.

## Where the caller context comes from

An authentication policy (`jwt-auth`, `mcp-auth` or `opaque-token-auth`) builds the caller context and attaches it to the request's authentication context. Your policy reads it there:

```
 request ──► jwt-auth ─────────────► your policy ─────────────► backend
             │                       │
             │ writes AuthContext    │ caller, ok := policy.ResolveCaller(shared.AuthContext)
             │   Subject  = alice    │   caller.User()          → "alice"
             │   Issuer   = idp…     │   caller.Agent()         → "agent-travel-42"
             │   Caller   = {...}    │   caller.ExternalActor() → false
```

The caller holds everything a policy needs, including the subject's id and the token's issuer, so a policy reads only the caller.

Three rules follow from this:

- **Run after the authentication policy.** Before it runs, there is no caller context. Put your policy after the authentication policy in the API's policy list.
- **Read it through `ResolveCaller`, not from `AuthContext.Caller` directly.** When several authentication policies run on one request, the authentication context is a chain of layers, one per policy. The caller comes from the newest authenticated layer that carries one; a later layer without a caller, such as `api-key-auth` after `jwt-auth`, doesn't hide it. `ResolveCaller` finds that layer for you, so your policy sees the same caller as `executionCondition` and analytics.
- **Treat it as read-only.** `ResolveCaller` returns a copy. Don't change `AuthContext.Caller` itself: the gateway caches and shares it between requests.

## Read the caller context in Go

Import the SDK package `github.com/wso2/api-platform/sdk/core/policy/v1alpha2`:

```go
import policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"

caller, ok := policy.ResolveCaller(req.AuthContext)
```

| Result | Meaning |
|---|---|
| `ok == true` | A policy that builds a caller context authenticated the request, and `caller` describes it. It doesn't mean every check on the request passed: an authentication check that ran later and failed is still a failure, and the gateway handles it as one. |
| `ok == false` | There is none: the request wasn't authenticated, or only by policies that don't build one (`api-key-auth`, `basic-auth`, `mtls-auth`). `caller` is the all-`unknown` caller: subject type `unknown`, no subject id, no actor, depth 0. |

### Types

Each closed set of values has its own type with constants, so you compare against a constant rather than a string you typed:

| Type | Values (constants) |
|---|---|
| `policy.CallerType` | `user`, `agent`, `application`, `unknown` (`policy.CallerTypeUser`, `CallerTypeAgent`, `CallerTypeApplication`, `CallerTypeUnknown`) |
| `policy.TypeSource` | `claim`, `lookup`, `lookup_not_found`, `none` (`policy.TypeSourceClaim`, `TypeSourceLookup`, `TypeSourceLookupNotFound`, `TypeSourceNone`) |
| `policy.Delegation` | `direct`, `delegated`, `synthesised`, `truncated`, `malformed` (`policy.DelegationDirect`, …) |
| `policy.LookupOutcome` | the [lookup outcomes](look-up-callers.md#lookup-outcomes), such as `hit` and `not_found` (`policy.LookupHit`, …); `""` (`policy.LookupNone`) when none was attempted |
| `policy.DecisionOutcome` | `allow`, `deny`, `challenge` (`policy.DecisionAllow`, `DecisionDeny`, `DecisionChallenge`) |

All are string types: `string(caller.ActingType())` gives `"agent"`. The fields hold whatever the authentication policy set. `CallerType` and `TypeSource` have a `Known()` method that returns the value when it is one of its constants and otherwise `unknown` (`none` for a source), which is what conditions, metrics and analytics report. `ActingType()` already applies it.

### Fields

The fields are the facts the authentication policy established. "Subject" is the party the token is about; "actor" is the party acting for it.

`CallerContext`:

| Field | Type | Value |
|---|---|---|
| `Subject` | `string` | The subject's id: the same value as the authentication layer's `Subject` (by default the token's `sub`) |
| `Issuer` | `string` | The token's issuer: the same value as the authentication layer's `Issuer` |
| `SubjectType` | `CallerType` | The subject's type |
| `SubjectTypeSource` | `TypeSource` | How the subject's type was learnt |
| `SubjectLookup` | `LookupOutcome` | The subject's lookup outcome, or `LookupNone` |
| `Actor` | `*ActorInfo` | The acting party, or `nil` for a direct call |
| `ActorChain` | `[]ActorInfo` | The inner actors of a nested chain, outermost first, not including `Actor` |
| `Delegated` | `bool` | The token has an actor, including an unreadable one or one created by `actorFromClaims` |
| `DelegationDepth` | `int` | 0 for a direct call; at most 10 |
| `ChainTruncated` | `bool` | The chain was longer than 10 levels and was cut |
| `ExternalInChain` | `bool` | Any actor, including inner ones, is external |
| `TrustTier` | `string` | The trust tier's name, or `""` |
| `KeyManager` | `string` | The key manager or introspection provider that verified the token |

`ActorInfo`:

| Field | Type | Value |
|---|---|---|
| `Subject` | `string` | The actor's id (`act.sub`, or the claim `actorFromClaims` read) |
| `Issuer` | `string` | `act.iss`, or `""` when the token doesn't name one |
| `ClientID` | `string` | `act.client_id`, or `""` |
| `Type` | `CallerType` | The actor's type. Inner actors are always `unknown` |
| `TypeSource` | `TypeSource` | How the actor's type was learnt. Inner actors are always `none` |
| `External` | `bool` | Another IdP vouched for this actor: `Issuer` is set and differs from the token's issuer. See [External actors](classify-callers.md#external-actors) for every case |
| `Malformed` | `bool` | `act` was present but unreadable |
| `Synthesised` | `bool` | Created by `actorFromClaims` from an IdP without an `act` claim |
| `Lookup` | `LookupOutcome` | The acting party's lookup outcome, or `LookupNone` |

### Methods

The methods work values out from the fields, so they always agree with them:

| Method | Returns | Value |
|---|---|---|
| `caller.ActingType()` | `CallerType` | The type of the party making the call: the actor's type when someone acts for the subject, otherwise the subject's. Always one of the four values: `unknown` when there is no caller or a type is empty or unrecognised |
| `caller.Agent()` | `string` | The id of the agent in the request, or `""`: the actor's id if the actor is an `agent` (an agent acting for a user), otherwise the subject's id if the subject is an `agent` (an agent calling with its own token) |
| `caller.User()` | `string` | The subject's id if the subject is a `user`, otherwise `""` |
| `caller.ExternalActor()` | `bool` | The acting party was vouched for by another IdP (`Actor.External`) |
| `caller.Delegation()` | `Delegation` | How far the chain can be trusted. The least trustworthy condition wins |
| `caller.Clone()` | `*CallerContext` | A deep copy |

They return the same values as the `caller.*` variables in `executionCondition` of the same name: `caller.ActingType`, `caller.Agent`, `caller.User` and `caller.ExternalActor`.

## Example: refuse outside agents and tell the backend who is acting

In the running example, the Travel API's backend wants to know which agent made a booking, and the API refuses any acting party that another organisation's IdP vouched for, whether it is an agent, a person or of unknown type. This policy does both:

```go
package agentguard

import (
	"context"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

type AgentGuard struct{}

func GetPolicy(_ policy.PolicyMetadata, _ map[string]interface{}) (policy.Policy, error) {
	return &AgentGuard{}, nil
}

func (p *AgentGuard) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *AgentGuard) OnRequestHeaders(_ context.Context, req *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	caller, ok := policy.ResolveCaller(req.AuthContext)

	// 1. Refuse an acting party that another IdP vouched for: an agent, a person or a party
	//    the gateway couldn't type. An unrecognised party from elsewhere is refused too.
	if ok && caller.ExternalActor() {
		policy.RecordDecision(req.SharedContext, policy.Decision{
			Outcome: policy.DecisionDeny,
			Reason:  "external_actor",
			Details: map[string]string{"rule": "no_external_actors"},
		})
		return policy.ImmediateResponse{
			StatusCode: 403,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       []byte(`{"error":"forbidden","message":"Callers acting from other organisations can't use this API."}`),
		}
	}

	// 2. Tell the backend which agent is acting. Set the header only when the acting
	//    party is an agent (when a person acts for an agent subject, Agent() is that
	//    subject); setting replaces any value the client sent. Otherwise remove it, so a
	//    client can't send its own. Never list the header in both: removal is applied last.
	if agent := caller.Agent(); caller.ActingType() == policy.CallerTypeAgent && agent != "" {
		return policy.UpstreamRequestHeaderModifications{HeadersToSet: map[string]string{"x-acting-agent": agent}}
	}
	return policy.UpstreamRequestHeaderModifications{HeadersToRemove: []string{"x-acting-agent"}}
}
```

| Request | Result |
|---|---|
| Travel Assistant (`agent-travel-42`, typed `agent`) books for Alice | Forwarded with `x-acting-agent: agent-travel-42` |
| Acme's `booking-bot` (its `act.iss` is Acme's IdP) books for Alice | 403, and a `deny` decision with reason `external_actor` in the decision metric, the trace and analytics |
| Travel Assistant calls with its own token (`sub: agent-travel-42`, typed `agent`) | Forwarded with `x-acting-agent: agent-travel-42` |
| Alice uses the website herself | Forwarded without `x-acting-agent` |
| Bob, a person, acts for the agent `automation` (subject typed `agent`, actor typed `user`) | Forwarded without `x-acting-agent`: the acting party is a person |
| A person, or an actor the gateway couldn't type, vouched for by Acme's IdP | 403 with reason `external_actor`, like an external agent |
| The API uses `api-key-auth` | `ok` is `false`; forwarded without `x-acting-agent` |

A header named in both `HeadersToSet` and `HeadersToRemove` of one result is removed: the gateway applies removals last. That is why the example sets the header or removes it, never both.

To also refuse when another organisation's agent appears earlier in the chain, test `caller.ExternalInChain`; that looks at the delegation history, a gateway extension beyond RFC 8693 (see [Use the chain only as a gateway extension](classify-callers.md#use-the-chain-only-as-a-gateway-extension)).

Step 1 alone could be an `executionCondition` on the built-in `respond` policy (see [Apply policies by caller](apply-policies-by-caller.md)). A policy is needed for step 2, and for decisions that combine the caller with the request, such as a booking limit that depends on whether an agent is acting.

## Write decisions that fail safe

The caller context describes; it never blocks a request by itself. Your policy decides, so decide what it does when the gateway can't tell:

- **`unknown` is common.** A party is `unknown` when no mapping, rule or lookup typed it, and every inner actor of a nested chain is `unknown`. A policy that **adds protection** should also apply to `unknown` (test `caller.ActingType() != policy.CallerTypeUser`, not `== policy.CallerTypeAgent`). A policy that **grants something** should require a known type.
- **Check `ok`.** With `ok == false` there is no caller context at all, for example because the API uses `api-key-auth`, or `jwt-auth` older than v1.8.0. Don't treat that as "no agent involved" in a protection.
- **Decide on the acting party.** For "may this request proceed", look at `caller.Actor` (or `ActingType()`, `Agent()` and `ExternalActor()`): it is the party making this call. To ask "is an agent making the call?", use `ActingType() == policy.CallerTypeAgent`, not `Agent() != ""`: when the subject is an agent and a party of another type acts for it, `Agent()` is the subject's id while the acting party isn't an agent. Inner actors are informational (RFC 8693 §4.1); `ExternalInChain` and `ActorChain` are there to add caution, never to grant.
- **Know how a type was learnt.** `TypeSource` tells you where the type came from, not how far to trust it: a token claim (`claim`), the IdP's registry (`lookup`), or a 404 the operator chose to read as a type (`lookup_not_found`). Grant only on the sources you trust.
- **Distrust odd chains.** `Malformed`, `ChainTruncated` and `Synthesised` (or `Delegation()` other than `direct` and `delegated`) mean the chain is less certain. A protection should apply to them too.
- **Never forward identity a client could forge.** Remove a header before you set it, as the example does, and don't copy request headers into it.

## Report decisions

`policy.RecordDecision(shared, policy.Decision{...})` reports a decision your policy made, so it appears in the `policy_engine_authorization_decisions_total` metric, the policy's trace span, analytics and the traffic log (see [Authorization decisions](monitor-agent-traffic.md#authorization-decisions)). The gateway adds your policy's name and version itself, so a policy can't report a decision on another policy's behalf.

| Field | Value |
|---|---|
| `Outcome` | A `policy.DecisionOutcome`: `policy.DecisionAllow`, `DecisionDeny` or `DecisionChallenge` |
| `Reason` | A short code you choose from a fixed set, such as `external_actor`: lower-case letters, digits and `_`, at most 40 characters. Anything else is recorded as `other` |
| `Details` | Up to 16 non-sensitive facts about the decision, such as which rule applied. All are reported with the decision in analytics and the traffic log (`authorization.decisions`). The gateway gives no key a meaning of its own |

Keep these in mind:

- **Reporting doesn't enforce.** Return your own response (such as the 403 above) to refuse the request.
- **Never put request data in `Reason` or `Details`**: no tokens, credentials, ids, amounts or other request content. Reasons and details reach metric labels, analytics and the traffic log, which are widely shared.
- **Report while handling the request** (request header or body phase). Decisions reported while handling the response are dropped, with a warning.
- **At most 8 decisions per policy run**; more are dropped, with a warning naming your policy. Each reason, detail key and value is cut to 256 bytes.
- **Every decision on a request is reported.** Analytics and the traffic log list them all, in order (up to 16 per request and 16 KiB, details dropped first, and a count of any left out); their single-value decision fields show the last.
- **A 401 or 403 you return with an authentication or authorization fault is recorded as a `deny`**, with the fault code as its reason (in Go, set `Fault` with `Type: policy.FaultTypeAuthentication` or `policy.FaultTypeAuthorization`). A 401 or 403 without such a fault isn't recorded: report the decision yourself, as the example above does. If you report a `deny` or `challenge` for a rejection, the gateway keeps yours and doesn't add a second one. To have a rejection recorded as a `challenge`, report it.

## Declare every parameter you read

The gateway passes your policy only the parameters its policy definition declares under `parameters`. A key an API sets that your definition doesn't declare is dropped, with a warning naming your policy and the key. Add every parameter your policy reads to `policy-definition.yaml`, and bound it in the schema.

A parameter counts as declared when it is listed under `properties`, inside `allOf`, `anyOf` or `oneOf`, or behind a `$ref` to another part of the same `parameters` schema (such as `#/$defs/params`). Keywords written beside a `$ref` don't count, because the gateway ignores them when it validates an API's parameters too. A `$ref` to another file is not followed: the gateway builder logs a warning, and parameters declared only there are dropped.

For example, suppose `agent-guard` also refuses delegation chains deeper than a limit each API sets:

```yaml
name: agent-guard
version: v1.0.0
description: Refuses callers acting from other organisations, and delegation chains deeper than a limit; names the acting agent for the backend.
parameters:
  type: object
  additionalProperties: false
  properties:
    maxDelegationDepth:
      type: integer
      minimum: 0
      maximum: 10
      default: 1
      description: The deepest delegation chain the API accepts. 0 accepts only direct calls.
```

Parameter values arrive as JSON numbers (`float64` in Go). The policy reads the value, and decides the two cases the depth alone can't: a chain longer than 10 is cut (`ChainTruncated`), so its real depth is unknown, and a request with no caller context has no depth at all:

```go
maxDepth := 1
if v, ok := params["maxDelegationDepth"].(float64); ok {
	maxDepth = int(v)
}
caller, ok := policy.ResolveCaller(req.AuthContext)
if !ok || caller.ChainTruncated || caller.DelegationDepth > maxDepth {
	// Refuse, and report the decision as in the example above.
}
```

Don't make an identity header's name a parameter. The example sets or removes `x-acting-agent` on every request, so a client's own value never gets through; with a configurable name, a route configured with another header would let a client's own `x-acting-agent` reach the backend.

## Read the caller context in Python

Python policies read the same context with `resolve_caller` from `apip_sdk_core`. Fields are in snake case (`subject`, `issuer`, `subject_type`, `actor`, `actor_chain`, `external_in_chain`, `trust_tier`, ...). The worked-out values are properties, read like fields: `acting_type`, `agent`, `user`, `external_actor` and `delegation`. The closed sets are enums (`CallerType`, `TypeSource`, `LookupOutcome`, `Delegation`); they are `str` subclasses, so `caller.acting_type == "agent"` works too.

```python
from apip_sdk_core import (
    CallerType,
    FaultCode,
    FaultDetails,
    FaultType,
    ImmediateResponse,
    UpstreamRequestHeaderModifications,
    resolve_caller,
)

def on_request_headers(self, execution_ctx, ctx, params):
    caller, found = resolve_caller(ctx.shared.auth_context)
    if found and caller.external_actor:  # any acting party another IdP vouched for
        return ImmediateResponse(
            status_code=403,
            fault=FaultDetails(
                code=FaultCode.AUTH_FORBIDDEN,
                type=FaultType.AUTHORIZATION,
                message="Callers acting from other organisations can't use this API.",
            ),
        )
    # Set replaces a client's value; remove it otherwise. Never both: removal is applied last.
    if caller.acting_type is CallerType.AGENT and caller.agent:
        return UpstreamRequestHeaderModifications(headers_to_set={"x-acting-agent": caller.agent})
    return UpstreamRequestHeaderModifications(headers_to_remove=["x-acting-agent"])
```

Python policies can't report decisions with `RecordDecision`. A 401 or 403 they return with an authentication or authorization `fault`, as above, is recorded as a `deny` whose reason is the fault code (`900908` here). Without the `fault`, the rejection isn't recorded. The gateway writes the error body from the fault, in the caller's format, so the example sets no body of its own.

## Test your policy

Build the request context with a caller context in your unit tests, and cover at least an agent of your own IdP, an external agent, a person acting for an agent subject, a direct call and a request with no caller context:

```go
func request(caller *policy.CallerContext) *policy.RequestHeaderContext {
	return &policy.RequestHeaderContext{
		SharedContext: &policy.SharedContext{
			AuthContext: &policy.AuthContext{
				Authenticated: true,
				AuthType:      "jwt",
				Subject:       "alice",
				Issuer:        "https://idp.example.com",
				Caller:        caller, // nil for a request authenticated by api-key-auth
			},
		},
	}
}

func TestExternalAgentIsRefused(t *testing.T) {
	req := request(&policy.CallerContext{
		Subject: "alice", Issuer: "https://idp.example.com", // the gateway copies these from the layer
		SubjectType: policy.CallerTypeUser, Delegated: true, DelegationDepth: 1, ExternalInChain: true,
		Actor: &policy.ActorInfo{Subject: "booking-bot", Issuer: "https://idp.acme.com", Type: policy.CallerTypeUnknown, External: true},
	})
	resp, ok := (&AgentGuard{}).OnRequestHeaders(context.Background(), req, nil).(policy.ImmediateResponse)
	if !ok || resp.StatusCode != 403 {
		t.Fatalf("want 403, got %#v", resp)
	}
	if d := policy.TakeDecisions(req.SharedContext); len(d) != 1 || d[0].Reason != "external_actor" {
		t.Fatalf("decisions %+v", d)
	}
}
```

`policy.TakeDecisions` returns the decisions your policy recorded, so a test can check them.

To try the policy end to end, configure a key manager as described in [Classify callers](classify-callers.md), deploy an API with `jwt-auth` followed by your policy, and send tokens with and without an `act` claim.
