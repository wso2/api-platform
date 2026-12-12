# Build policies that use the caller context

This page is for **policy developers** who write custom gateway policies in Go or Python. It shows how a policy reads the [caller context](index.md#the-caller-context) (who the subject is, which agent acts for them, whether another IdP vouched for that agent) and how it reports its decisions so they reach metrics, traces and analytics.

If you only need to switch an existing policy on or off by caller, you don't need code: use `executionCondition` (see [Apply policies by caller](apply-policies-by-caller.md)). Write a policy when you need more, for example the full delegation chain, a header for the backend, or a decision that combines the caller with the request.

To build a custom policy into a gateway image, see [Customizing the gateway by adding and removing policies](../../cli/customizing-gateway-policies.md).

## Where the caller context comes from

An authentication policy (`jwt-auth`, `mcp-auth` or `opaque-token-auth`) builds the caller context and attaches it to the request's authentication context. Your policy reads it there:

```
 request ──► jwt-auth ─────────────► your policy ─────────────► backend
             │                       │
             │ writes AuthContext    │ policy.ResolveCaller(shared.AuthContext)
             │   Subject  = alice    │   → Actor.Subject = agent-travel-42
             │   Issuer   = idp…     │   → Actor.Type    = agent
             │   Caller   = {...}    │   → Actor.External = false
```

Three rules follow from this:

- **Run after the authentication policy.** Before it runs, there is no caller context. Put your policy after the authentication policy in the API's policy list.
- **Read it through `ResolveCaller`, not from `AuthContext.Caller` directly.** When several authentication policies run on one request, the authentication context is a chain, and the gateway describes the request by the first authenticated node from its head. `ResolveCaller` finds that node for you, so your policy sees the same caller as `executionCondition` and analytics.
- **Treat it as read-only.** `ResolveCaller` returns a copy. Don't change `AuthContext.Caller` itself: the gateway caches and shares it between requests.

## Read the caller context in Go

Import the SDK package `github.com/wso2/api-platform/sdk/core/policy/v1alpha2`:

```go
import policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"

caller, ok := policy.ResolveCaller(req.AuthContext)
```

| Result | Meaning |
|---|---|
| `ok == true` | The request was authenticated by a policy that builds a caller context. `caller` describes it. |
| `ok == false` | There is none: the request wasn't authenticated, or the authentication policy doesn't build one (`api-key-auth`, `basic-auth`, `mtls-auth`). `caller` is the all-`unknown` caller: subject type `unknown`, no actor, depth 0. |

The subject's id and the token's issuer aren't part of the caller context. Read them from the same authentication node:

```go
if node := policy.ResolveAuthNode(req.AuthContext); node != nil {
    subject, issuer := node.Subject, node.Issuer // "alice", "https://idp.example.com"
}
```

### Fields

`CallerContext`:

| Field | Type | Value |
|---|---|---|
| `SubjectType` | string | `user`, `agent`, `application` or `unknown` (constants `policy.CallerTypeUser`, `CallerTypeAgent`, `CallerTypeApplication`, `CallerTypeUnknown`) |
| `SubjectTypeSource` | string | How the type was learnt: `claim`, `lookup`, `lookup_not_found` or `none` (constants `policy.TypeSourceClaim`, `TypeSourceLookup`, `TypeSourceLookupNotFound`, `TypeSourceNone`) |
| `SubjectLookup` | `LookupOutcome` | The subject's [lookup outcome](look-up-callers.md#lookup-outcomes), or `""` when none was attempted |
| `Actor` | `*ActorInfo` | The acting party, or `nil` for a direct call |
| `ActorChain` | `[]ActorInfo` | The inner actors of a nested chain, outermost first, not including `Actor` |
| `Delegated` | bool | The token has an actor, including an unreadable one or one created by `actorFromClaims` |
| `DelegationDepth` | int | 0 for a direct call; at most 10 |
| `ChainTruncated` | bool | The chain was longer than 10 levels and was cut |
| `ExternalInChain` | bool | Any actor, including inner ones, is external |
| `TrustTier` | string | The trust tier's name, or `""` |
| `KeyManager` | string | The key manager or introspection provider that verified the token |

`ActorInfo`:

| Field | Type | Value |
|---|---|---|
| `Subject` | string | The actor's id (`act.sub`, or the claim `actorFromClaims` read) |
| `Issuer` | string | `act.iss`, or `""` when the token doesn't name one |
| `ClientID` | string | `act.client_id`, or `""` |
| `Type`, `TypeSource` | string | As for the subject. Inner actors are always `unknown` / `none` |
| `External` | bool | Another IdP vouched for this actor: `Issuer` is set and differs from the token's issuer. See [External actors](classify-callers.md#external-actors) for every case |
| `Malformed` | bool | `act` was present but unreadable |
| `Synthesised` | bool | Created by `actorFromClaims` from an IdP without an `act` claim |
| `Lookup` | `LookupOutcome` | The acting party's lookup outcome, or `""` |

### Helpers

| Helper | Returns |
|---|---|
| `caller.ActingType()` | The type of the party making the call: the actor's type when someone acts for the subject, otherwise the subject's. `unknown` when there is no caller context |
| `caller.AgentID(subject)` | The id of the agent in the request, or `""`: the actor if the actor is an `agent` (an agent acting for a user), otherwise the subject if the subject is an `agent` (an agent calling with its own token). Pass the subject id from `ResolveAuthNode`, because the caller context doesn't hold it |
| `caller.Delegation()` | `direct`, `delegated`, `synthesised`, `truncated` or `malformed`: how far the chain can be trusted. The least trustworthy condition wins |

These return the same values as the `caller.*` variables in `executionCondition`: `caller.ActingType` is `ActingType`, `caller.Agent` is `AgentID`.

## Example: refuse outside agents and tell the backend who is acting

In the running example, the Travel API's backend wants to know which agent made a booking, and refuses agents that another organisation's IdP vouched for. This policy does both:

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

	// 1. Refuse an acting agent that another IdP vouched for.
	if ok && caller.Actor != nil && caller.Actor.External {
		policy.RecordDecision(req.SharedContext, policy.Decision{
			Outcome: policy.DecisionDeny,
			Reason:  "external_actor",
			Details: map[string]string{"rule": "no_external_agents"},
		})
		return policy.ImmediateResponse{
			StatusCode: 403,
			Headers:    map[string]string{"content-type": "application/json"},
			Body:       []byte(`{"error":"forbidden","message":"Agents from other organisations can't call this API."}`),
		}
	}

	// 2. Tell the backend which agent is acting. Always remove the header first,
	//    so a client can't send its own value.
	mods := policy.UpstreamRequestHeaderModifications{HeadersToRemove: []string{"x-acting-agent"}}
	subject := ""
	if node := policy.ResolveAuthNode(req.AuthContext); node != nil {
		subject = node.Subject
	}
	if agent := caller.AgentID(subject); agent != "" {
		mods.HeadersToSet = map[string]string{"x-acting-agent": agent}
	}
	return mods
}
```

| Request | Result |
|---|---|
| Travel Assistant (`agent-travel-42`, typed `agent`) books for Alice | Forwarded with `x-acting-agent: agent-travel-42` |
| Acme's `booking-bot` (its `act.iss` is Acme's IdP) books for Alice | 403, and a `deny` decision with reason `external_actor` in the decision metric, the trace and analytics |
| Alice uses the website herself | Forwarded without `x-acting-agent` |
| The API uses `api-key-auth` | `ok` is `false`; forwarded without `x-acting-agent` |

To also refuse when another organisation's agent appears earlier in the chain, test `caller.ExternalInChain`; that looks at the delegation history, a gateway extension beyond RFC 8693 (see [Use the chain only as a gateway extension](classify-callers.md#use-the-chain-only-as-a-gateway-extension)).

Step 1 alone could be an `executionCondition` on the built-in `respond` policy (see [Apply policies by caller](apply-policies-by-caller.md)). A policy is needed for step 2, and for decisions that combine the caller with the request, such as a booking limit that depends on whether an agent is acting.

## Write decisions that fail safe

The caller context describes; it never blocks a request by itself. Your policy decides, so decide what it does when the gateway can't tell:

- **`unknown` is common.** A party is `unknown` when no mapping, rule or lookup typed it, and every inner actor of a nested chain is `unknown`. A policy that **adds protection** should also apply to `unknown` (test `caller.ActingType() != "user"`, not `== "agent"`). A policy that **grants something** should require a known type.
- **Check `ok`.** With `ok == false` there is no caller context at all, for example because the API uses `api-key-auth`, or `jwt-auth` older than v1.8.0. Don't treat that as "no agent involved" in a protection.
- **Decide on the acting party.** For "may this request proceed", look at `caller.Actor` (or `ActingType()` and `AgentID()`): it is the party making this call. Inner actors are informational (RFC 8693 §4.1); `ExternalInChain` and `ActorChain` are there to add caution, never to grant.
- **Know how a type was learnt.** `TypeSource` tells you where the type came from, not how far to trust it: a token claim (`claim`), the IdP's registry (`lookup`), or a 404 the operator chose to read as a type (`lookup_not_found`). Grant only on the sources you trust.
- **Distrust odd chains.** `Malformed`, `ChainTruncated` and `Synthesised` (or `Delegation()` other than `direct` and `delegated`) mean the chain is less certain. A protection should apply to them too.
- **Never forward identity a client could forge.** Remove a header before you set it, as the example does, and don't copy request headers into it.

## Report decisions

`policy.RecordDecision(shared, policy.Decision{...})` reports a decision your policy made, so it appears in the `policy_engine_authorization_decisions_total` metric, the policy's trace span, analytics and the traffic log (see [Authorization decisions](monitor-agent-traffic.md#authorization-decisions)). The gateway adds your policy's name and version itself, so a policy can't report a decision on another policy's behalf.

| Field | Value |
|---|---|
| `Outcome` | `policy.DecisionAllow`, `DecisionDeny` or `DecisionChallenge` |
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

The gateway passes your policy only the parameters its policy definition declares under `parameters`. A key an API sets that your definition doesn't declare is dropped, with a warning naming your policy and the key. Add every parameter your policy reads to `policy-definition.yaml`, for example:

```yaml
name: agent-guard
version: v1.0.0
description: Refuses agents from other organisations and names the acting agent for the backend.
parameters:
  type: object
  additionalProperties: false
  properties:
    headerName:
      type: string
      description: Header that carries the acting agent's id to the backend.
      default: x-acting-agent
```

## Read the caller context in Python

Python policies read the same context with `resolve_caller` and `resolve_auth_node` from `apip_sdk_core.policy.v1alpha2`. Fields are in snake case (`subject_type`, `actor`, `actor_chain`, `external_in_chain`, `trust_tier`, ...), and the helpers are `acting_type()` and `agent_id(subject)`:

```python
from apip_sdk_core.policy.v1alpha2 import (
    FaultCode,
    FaultDetails,
    FaultType,
    ImmediateResponse,
    UpstreamRequestHeaderModifications,
    resolve_auth_node,
    resolve_caller,
)

def on_request_headers(self, execution_ctx, ctx, params):
    caller, found = resolve_caller(ctx.shared.auth_context)
    if found and caller.actor is not None and caller.actor.external:
        return ImmediateResponse(
            status_code=403,
            fault=FaultDetails(
                code=FaultCode.AUTH_FORBIDDEN,
                type=FaultType.AUTHORIZATION,
                message="Agents from other organisations can't call this API.",
            ),
        )
    node = resolve_auth_node(ctx.shared.auth_context)
    agent = caller.agent_id(node.subject if node else "")
    mods = UpstreamRequestHeaderModifications(headers_to_remove=["x-acting-agent"])
    if agent:
        mods.headers_to_set["x-acting-agent"] = agent
    return mods
```

Python policies can't report decisions with `RecordDecision`. A 401 or 403 they return with an authentication or authorization `fault`, as above, is recorded as a `deny` whose reason is the fault code (`900908` here). Without the `fault`, the rejection isn't recorded. The gateway writes the error body from the fault, in the caller's format, so the example sets no body of its own.

## Test your policy

Build the request context with a caller context in your unit tests, and cover at least an agent of your own IdP, an external agent, a direct call and a request with no caller context:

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
