# Agent identity and delegation

AI agents increasingly call APIs for people. A travel assistant books a flight for Alice; a coding agent opens a pull request for Bob. When such a request reaches the gateway, two parties are involved: the **user** the work is for, and the **agent** doing it. The gateway can tell them apart, and you can act on that.

This guide is for the **platform administrator** who connects the gateway to an identity provider, the **API developer** who decides how agent traffic is treated, the **policy developer** who writes custom policies that use it, and the **security or operations engineer** who monitors and audits it.

## Running example

Every page in this guide uses the same example:

- **Alice** is a user of your identity provider (IdP), `https://idp.example.com`.
- **Travel Assistant** is an AI agent registered at the same IdP with the id `agent-travel-42`.
- Alice asks Travel Assistant to book a flight. The agent calls your **Travel API** (`/travel`) on the gateway with a token that says "agent-travel-42, acting for Alice".

## Key concepts

### Subject, actor and delegation

An OAuth 2.0 access token has a **subject**: the `sub` claim, naming who the token is about.

When an agent acts for a user, the IdP can issue a **delegated token** (OAuth 2.0 Token Exchange, RFC 8693). The subject is still the user, and an `act` (actor) claim names the party that is acting. The decoded token the Travel Assistant presents looks like this:

```json
{
  "iss": "https://idp.example.com",
  "sub": "alice",
  "aud": "urn:travel-api",
  "scope": "bookings:write",
  "act": { "sub": "agent-travel-42" }
}
```

| Term | Meaning | In the example |
|---|---|---|
| **Subject** | The party the token is about (`sub`) | `alice` |
| **Actor** (acting party) | The party making the call for the subject (`act.sub`) | `agent-travel-42` |
| **Direct call** | A token with no actor: the subject calls for itself | Alice using the travel website herself |
| **Delegated call** | A token with an actor | Travel Assistant booking for Alice |
| **Delegation chain** | `act` claims can nest (`act.act`), when one agent hands work to another | A planner agent calling a booking agent, both for Alice |
| **Delegation depth** | How many actors are in the chain: 0 for a direct call, 1 for one actor | 1 |

### Caller type

A token says *who* the subject and actor are, but not *what kind of party* each is. The gateway classifies each one as:

| Type | Meaning |
|---|---|
| `user` | A person |
| `agent` | An AI agent |
| `application` | A non-agent client application or service |
| `unknown` | The gateway could not tell |

IdPs mark agents differently (WSO2 Identity Server's `aut` claim, Auth0's and Okta's `sub_profile`, ThunderID's agent registry), so you tell the gateway how to recognise them for each IdP. You do this with **type mappings and rules on the key manager** (the IdP definition the gateway already uses to verify tokens), and optionally with a **lookup** in the IdP's agent registry.

### Trust tier

A **trust tier** is a name you give to a class of callers, such as `first-party` for agents your organisation built or `external` for agents another IdP issued. Policies, logs and metrics can use the tier name instead of repeating the conditions.

### External actor

An actor is **external** when its `act` object carries its own issuer (`act.iss`) that differs from the token's issuer: another organisation's IdP vouched for it. The gateway never looks up an external actor in your registry.

### The caller context

In this guide, the **caller** means the parties behind a request: the subject, and the actor if someone acts for the subject. It doesn't mean only the party sending the request. Each `caller.*` variable and field says which party it describes: `caller.User` is the subject (Alice), `caller.ActingType` is the party making the call (Travel Assistant).

For each authenticated request, the gateway puts all of this together into the **caller context**: the subject's id and issuer, the subject's type, the actor's id and type, delegation depth and chain, whether any actor is external, the trust tier and the key manager that verified the token. Everything else in this guide reads from it.

### The same value on each surface

Each fact in the caller context appears under a name that suits each place you read it. The names differ by design (conditions are short, Go and Python follow their own style), so use this table to move between them. "—" means that surface doesn't carry the fact.

| Fact | Condition (`caller.*`) | Go | Python | Metric label | Analytics field | Traffic-log variable |
|---|---|---|---|---|---|---|
| Type of the party making the call | `ActingType` | `ActingType()` | `acting_type` | — | — | — |
| Subject's id | — | `Subject` | `subject` | — | user id (`auth.*`) | — |
| Subject's type | `SubjectType` | `SubjectType` | `subject_type` | `subject_type` | `subject_type` | `caller.subject_type` |
| How the subject's type was learnt | `SubjectSource` | `SubjectTypeSource` | `subject_type_source` | `subject_source` | `subject_source` | `caller.subject_source` |
| Actor's id | — | `Actor.Subject` | `actor.subject` | — | `actor_id` | `caller.actor_id` |
| Actor's type | `ActorType` | `Actor.Type` | `actor.type` | `actor_type` | `actor_type` | `caller.actor_type` |
| How the actor's type was learnt | `ActorSource` | `Actor.TypeSource` | `actor.type_source` | `actor_source` | `actor_source` | `caller.actor_source` |
| Agent's id | `Agent` | `Agent()` | `agent` | — | — | — |
| User's id | `User` | `User()` | `user` | — | — | — |
| Delegated | `Delegated` | `Delegated` | `delegated` | — | — | — |
| Kind of delegation | — | `Delegation()` | `delegation` | `delegation` | `delegation` | `caller.delegation` |
| Delegation depth | `Depth` | `DelegationDepth` | `delegation_depth` | — | `delegation_depth` | `caller.delegation_depth` |
| Chain was cut | `Truncated` | `ChainTruncated` | `chain_truncated` | `delegation` = `truncated` | `delegation` = `truncated` | `caller.delegation` = `truncated` |
| Acting party is external | `ExternalActor` | `ExternalActor()` | `external_actor` | — | `actor_external` | — |
| An actor in the chain is external | `ExternalInChain` | `ExternalInChain` | `external_in_chain` | `external_in_chain` | `external_in_chain` | `caller.external_in_chain` |
| Trust tier | `Tier` | `TrustTier` | `trust_tier` | `trust_tier` | `trust_tier` | `caller.trust_tier` |
| Key manager | — | `KeyManager` | `key_manager` | — | `key_manager` | `caller.key_manager` |

Some cases have no value, and each surface shows that its own way:

| Case | Conditions, Go and Python | Metric labels | Analytics | Traffic log |
|---|---|---|---|---|
| No caller context (not authenticated, or only by a policy that doesn't build one) | `ResolveCaller` returns `ok == false`. Types are `unknown`, sources `none`, other strings `""`, booleans `false`, depth 0 | Not counted as a classification; a decision on the request is labelled `subject_type` `unknown`, `actor_type` `none`, `trust_tier` `none` | No caller fields | Empty values |
| Direct call (no actor) | Conditions: `ActorType` and `ActorSource` are `""`. Go and Python: `Actor` is `nil` (`None`) | `actor_type` `none`, `actor_source` `n/a` | No actor fields | Empty actor values |
| Actor the gateway couldn't type | Type `unknown`, source `none` | `unknown`, `none` | `unknown`, `none` | `unknown`, `none` |
| No trust tier matched | `""` | `none` | No `trust_tier` field | Empty |

## What the gateway does with it

```
  Travel Assistant ──► gateway ─────────────────────────────────────────────► Travel API backend
  (token: alice,        │
   act: agent-travel-42)│ 1. jwt-auth verifies the token (as before)
                        │ 2. caller config classifies alice and agent-travel-42
                        │ 3. optional registry lookup for a party still "unknown"
                        │ 4. policies run, and can be switched on by caller.*
                        │ 5. metrics, traces, analytics, traffic log
```

1. **Classify** subjects and actors with rules per key manager. See [Classify callers](classify-callers.md).
2. **Look up** a party in an agent registry when the token does not say what it is. See [Look up callers in an agent registry](look-up-callers.md).
3. **Apply policies by caller**, for example mask personal data only when an agent is involved, or refuse external agents on one operation. See [Apply policies by caller](apply-policies-by-caller.md).
4. **Observe and audit** agent traffic and authorization decisions in metrics, traces, analytics and the traffic log. See [Monitor agent traffic](monitor-agent-traffic.md).

Classification never changes a response by itself. A rule that does not match, a lookup that fails, or a malformed `act` claim leaves the party `unknown`, and the request continues as it would have before. Only the policies you attach decide what happens to agent traffic. The one exception is a `caller` table with a mistake, which the gateway refuses: that key manager's tokens are rejected until you fix it (see [When the rules are invalid](classify-callers.md#when-the-rules-are-invalid)). The gateway has no built-in setting that blocks agents; you do it with the policies you attach.

## Which policies classify callers

The authentication policies below build the caller context. Other authentication policies (`api-key-auth`, `basic-auth`, `mtls-auth`) don't, so requests they authenticate have an `unknown` subject and no actor.

| Policy | Minimum version | Where its rules go in `config.toml` |
|---|---|---|
| `jwt-auth` | v1.8.0 | `caller` on each `[[policy_configurations.jwtauth_v1.keymanagers]]` entry |
| `mcp-auth` | v1.6.0 | Uses the `jwt-auth` key managers, so the same `caller` blocks apply |
| `opaque-token-auth` | v1.2.0 | `caller` on each `[[policy_configurations.opaquetokenauth_v1.introspectionproviders]]` entry |

When a request passes through more than one authentication policy, the caller context comes from the most recent one that built a caller context. Policies that don't build one don't hide it: with `jwt-auth` followed by `api-key-auth`, the caller is the one `jwt-auth` built from the token. The same holds for policies that add a credential for the backend, such as `aws-authentication` and `oauth2-generator`. If two policies that build a caller context both run, the later one describes the request.

## Before you upgrade

Read these before you move an existing gateway to this release.

- **An API can only set the parameters a policy declares.** Each policy declares the parameters an API may set in its `params` (in its policy definition, under `parameters`). Everything else is the operator's, set in `config.toml` (for `jwt-auth`, `keyManagers`, `onFailureStatusCode` and `errorMessageFormat` are examples). Earlier releases passed every key in an API's `params` to the policy, so an API could override an operator setting by using the same name. The gateway now ignores every key a policy doesn't declare. For each ignored key it logs a warning naming the policy, its version, the route and the key (never the value), once per route, policy and key, and counts it in the `policy_engine_policy_params_dropped_total` metric. If an API relied on such an override, its behaviour now follows `config.toml`. Check that metric after the upgrade.
- **Custom policies: declare every parameter you read.** A custom policy that reads a key from its parameters without declaring it under `parameters` in its policy definition no longer receives that key from the API. Add the key to the definition and rebuild.
- **Key managers are tried in the order you list them.** When more than one `jwt-auth` key manager could verify a token, they are now tried in the order they appear in `config.toml`.
- **`executionCondition` is validated when you deploy.** An API whose `executionCondition` is not a valid expression is now rejected when you deploy or update it, instead of failing on every request after deployment. See [Apply policies by caller](apply-policies-by-caller.md#validation-when-you-deploy).
- **`opaque-token-auth` reports the issuer it classified with.** When an introspection response has no `iss`, the authentication context (and analytics' issuer) now holds the provider's configured `issuer` instead of nothing. That is the issuer the gateway already compared actors with.
- **Analytics takes the user from the layer that carries the caller.** When an authentication policy on a request builds a caller context, analytics now takes all its `auth.*` fields (user id, authentication type, issuer, scopes and the rest) from the most recent layer that carries one, even when a later policy such as `basic-auth` also authenticated the request. If that layer has no subject, the user id is left out instead of being taken from another layer. Earlier releases took them from the most recent layer with a subject, and could pair one layer's user with another layer's caller. Check dashboards that group by user id or authentication type on APIs with more than one authentication policy.
- **Analytics events gain caller fields, including agent ids.** Every request authenticated by `jwt-auth`, `mcp-auth` or `opaque-token-auth` now carries the [caller fields](monitor-agent-traffic.md#caller-fields) in its analytics event, even when no key manager has a `caller` table. For a token with an `act` claim, `actor_id` and `actor_chain` hold the acting agent's id and, for an agent from another IdP, that IdP's address. A request a policy refuses before it reaches the backend (for example a 401 or 403) carries them too. They are sent to every analytics destination you have configured, including third-party services: check that your agreements with those destinations cover them.
- **New caller metrics and trace attributes.** The policy engine exports new [caller metrics](monitor-agent-traffic.md#caller-metrics), and authentication spans gain caller attributes. Without `caller` tables, types are reported as `unknown`. Metrics never carry ids, and traces carry them only with `[tracing] enable_caller_ids = true` (default `false`).
- **Rolling back.** Before you roll the gateway back to an earlier release, remove every `executionCondition` that uses `caller.*`, and the `caller` tables from `config.toml`. An earlier gateway does not know the `caller.*` variables, so routes that use them would fail on every request. Earlier policy versions don't define `caller`, and their policy definitions don't allow keys they don't define, so configuration checked against those definitions would be rejected.

## Pages in this guide

| Page | What it covers |
|---|---|
| [Classify callers](classify-callers.md) | Claim paths, type mappings and rules that type subjects and actors, trust tiers, IdPs without an `act` claim, and what happens when a rule block is invalid |
| [Look up callers in an agent registry](look-up-callers.md) | Asking the IdP's registry what a party is, credentials, caching and failure handling |
| [Apply policies by caller](apply-policies-by-caller.md) | The `caller.*` variables in `executionCondition`, with examples, and reading the caller context from a custom policy |
| [Build policies that use the caller context](build-caller-aware-policies.md) | For policy developers: reading the caller context in Go and Python, a worked example, failing safe, reporting decisions, testing |
| [Monitor agent traffic](monitor-agent-traffic.md) | Metrics, trace attributes, analytics fields and traffic-log variables, including every authorization decision on each request, and keeping an audit trail |
