# Classify callers

This page shows how to tell the gateway which callers are users, agents and applications, and how to name trust tiers. You configure this once per identity provider (IdP), in the gateway's `config.toml`. API developers don't need to change anything for it to apply to their APIs.

Read [Agent identity and delegation](index.md) first for the terms used here (subject, actor, delegated call, trust tier).

## Where the rules go

Rules belong to the definition the gateway already uses to verify an IdP's tokens:

- For `jwt-auth` and `mcp-auth`: a `caller` table on a `[[policy_configurations.jwtauth_v1.keymanagers]]` entry (a **key manager**).
- For `opaque-token-auth`: a `caller` table on a `[[policy_configurations.opaquetokenauth_v1.introspectionproviders]]` entry. The rules read the introspection response the same way they read JWT claims.

Every token that a key manager verifies is classified with that key manager's rules, on every API that accepts the key manager. A key manager without a `caller` table still produces a caller context: the delegation chain and depth are filled from the token, and every type is `unknown`.

Changes to `config.toml` take effect when the gateway runtime restarts.

## What your IdP needs

IdPs mark agents in different ways, so the setup depends on your IdP. This table shows what each IdP we checked puts in its access tokens, and which part of this page applies. The links go to each vendor's own documentation or source code.

| IdP | How the subject is marked | How the actor is marked | What to configure |
|---|---|---|---|
| WSO2 Identity Server 7.2+ / Asgardeo | `aut`: `AGENT`, `APPLICATION` or `APPLICATION_USER` | Not marked: `act` holds only `sub` | A [type mapping](#type-mappings) for the subject. The actor stays `unknown` |
| ThunderID | `sub_type`: `agent` or `application`, only on `client_credentials` tokens; nothing on user tokens | Not marked: `act` holds `sub`, and `iss` for an external actor | A [type mapping](#type-mappings) for the subject, and optionally a last [rule](#rules) that types the remaining subjects `user`. The actor stays `unknown` |
| Auth0 (Auth0 for AI Agents) | `sub_profile`, usually one word (`"user"`, `"ai_agent"`), sometimes several (`"service ai_agent"`) | `act.sub_profile`, same values | A [type mapping](#type-mappings) for the one-word values, or [rules](#rules) with word patterns to also catch combined values |
| Okta (Okta for AI Agents) | `sub_profile` | `act.sub_profile`, usually `"ai_agent"`, sometimes several words (`"ai_agent web_app"`) | An actor [type mapping](#type-mappings) for `ai_agent`, or an actor [rule](#rules) with a word pattern to also catch combined values |
| Microsoft Entra Agent ID | `xms_sub_fct`, space-separated numbers: `11` an agent identity (app-only tokens), `13` an agent's user account | No `act`. In a delegated token (`idtyp` is `user`) the agent is the client in `azp` (`appid` in v1 tokens), and `xms_act_fct` contains `11` (agent identity). `11` is also in the agent's own app-only tokens | [`actorFromClaims`](#idps-that-dont-issue-an-act-claim) limited to delegated tokens, and rules on `xms_act_fct` and `xms_sub_fct` |

Sources:
- WSO2 Identity Server: [`AgentAccessTokenClaimProvider.java`](https://github.com/wso2-extensions/identity-inbound-auth-oauth/blob/v7.5.113/components/org.wso2.carbon.identity.oauth/src/main/java/org/wso2/carbon/identity/oauth2/token/handlers/claims/AgentAccessTokenClaimProvider.java) and [agent authentication docs](https://github.com/wso2/docs-is).
- ThunderID: [`tokenservice/builder.go`](https://github.com/thunder-id/thunderid/blob/v1.1.1/backend/internal/oauth/oauth2/tokenservice/builder.go) and the [agents guide](https://github.com/thunder-id/thunderid/tree/main/docs/content/guides/agents).
- Auth0: [Agent identity in tokens](https://auth0.com/docs/ai-agents-mcp/agent-as-principal/agent-identity-in-tokens).
- Okta: [AI agent token exchange](https://developer.okta.com/docs/guides/ai-agent-token-exchange/).
- Entra: [Agent token claims](https://learn.microsoft.com/en-us/entra/agent-id/agent-token-claims).

Things to know about each:

- **WSO2 Identity Server / Asgardeo.** `aut` is only in JWT access tokens. Its introspection response never reports `AGENT` and leaves out the delegation `act`, so use JWT access tokens for agents.
- **ThunderID.** An administrator can remove `sub_type` from a client's tokens, so check that your agent clients still issue it. User tokens carry no `sub_type`. To type users, add a last subject rule `match = [{ claim = "$.sub_type", present = false }, { claim = "$.sub", present = true }]`. It relies on every agent and application client issuing `sub_type`: a client whose tokens have a `sub` and lack `sub_type` is typed `user`. A token with no `sub`, or whose `sub_type` is present but is not one of the mapped values, stays `unknown`.
- **Auth0.** Agent claims are in Early Access, and you turn them on per API (`agent_subject_claims: "auth0-v1"` on the resource server).
- **Entra.** `xms_sub_fct` and `xms_act_fct` are optional claims: add them to your API's `optionalClaims.accessToken`, or they aren't issued. The delegated-token example below also needs `idtyp` in user tokens. By default Entra emits `idtyp` only in app-only tokens: add the `idtyp` optional claim to `optionalClaims.accessToken` with `additionalProperties: ["include_user_token"]`. Without it, delegated tokens get no actor and read as direct calls.
- **Auth0 and Okta.** `sub_profile` is usually one word, but can hold several (`"service ai_agent"`, `"ai_agent web_app"`). A mapping matches only the values you list; a rule with a word pattern matches every combination.

**Only classify on claims your administrators control.** A token's signature proves that your IdP issued a claim, not who chose its value. Type and tier rules must read claims that the IdP sets itself or that only administrators can change: the vendor markers above, or a custom claim mapped from an attribute users can't edit. A claim mapped from a user-editable attribute (for example a Keycloak user-profile attribute that users may edit, or self-service profile fields in other IdPs) lets a user give their own token any type. Also check that the key manager accepts tokens only from the issuer, and where it applies the tenant, whose claims you trust. The markers in the table were checked for JWT access tokens from each vendor's own issuer, against the source code for WSO2 Identity Server and ThunderID and against the vendor's documentation for the others.

## A first example

In the running example, suppose your IdP is WSO2 Identity Server. The Travel Assistant's own token (with no user involved) carries `aut = AGENT`:

```json
{ "iss": "https://idp.example.com", "sub": "agent-travel-42", "aut": "AGENT" }
```

The token it uses to act for Alice has Alice as the subject, `aut = APPLICATION_USER`, and the agent in `act`:

```json
{
  "iss": "https://idp.example.com",
  "sub": "alice",
  "aut": "APPLICATION_USER",
  "act": { "sub": "agent-travel-42" }
}
```

This configuration types the subject of both:

```toml
[[policy_configurations.jwtauth_v1.keymanagers]]
name   = "example-idp"
issuer = "https://idp.example.com"
[policy_configurations.jwtauth_v1.keymanagers.jwks.remote]
uri = "https://idp.example.com/oauth2/jwks"

  # The subject's type is in the top-level aut claim.
  [policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeMap]
  claim       = "$.aut"
  agent       = ["AGENT"]
  application = ["APPLICATION"]
  user        = ["APPLICATION_USER"]
```

With this configuration:

| Token | Subject | Actor | Delegation depth |
|---|---|---|---|
| Travel Assistant's own token | `agent-travel-42`, type `agent` | none | 0 |
| Travel Assistant acting for Alice | `alice`, type `user` | `agent-travel-42`, type `unknown` | 1 |

The actor stays `unknown` because nothing in the token says what `agent-travel-42` is: WSO2 Identity Server doesn't mark the actor in `act`. A policy that adds protection should cover `unknown` actors too (see [Apply policies by caller](apply-policies-by-caller.md)).

## Claim paths

Wherever the configuration names a claim, it uses a **path from the root of the token**, written in a small part of JSONPath:

| Path | Reads |
|---|---|
| `$.aut` | The top-level `aut` claim |
| `$.act.sub_profile` | `sub_profile` inside the `act` object |
| `$.act.act.sub` | `sub` of the second actor in a nested chain |
| `$['https://myapp.example.com/roles']` | A claim whose name contains `.`, `/` or other characters, written in brackets with single or double quotes. Auth0, for example, recommends names like this for custom claims ([Create custom claims](https://auth0.com/docs/secure/tokens/json-web-tokens/create-custom-claims)) |

A path starts with `$`, followed by 1 to 8 names. A name written after `.` may contain letters, digits, `_` and `-`; any other name goes in brackets. Wildcards (`*`), filters (`[?(...)]`), array indexes (`[0]`) and `..` are not supported, so a path always names exactly one value. In TOML, write a path that contains single quotes inside double quotes: `claim = "$['https://myapp.example.com/roles']"`.

For `opaque-token-auth`, `$` is the root of the introspection response.

## Type mappings

When an IdP puts the type of a party in one claim, with one value per type, a **type mapping** says which claim, and which of its values mean which type. WSO2 Identity Server marks the subject with `aut`:

```toml
  [policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeMap]
  claim       = "$.aut"
  agent       = ["AGENT"]
  application = ["APPLICATION"]
  user        = ["APPLICATION_USER"]
```

The actor has a mapping of its own, `caller.actorTypeMap`, with the same keys. Its `claim` names the actor's claim by a path through `act`. Auth0 and Okta mark an agent acting for a user with `act.sub_profile = "ai_agent"`:

```toml
  [policy_configurations.jwtauth_v1.keymanagers.caller.actorTypeMap]
  claim = "$.act.sub_profile"
  agent = ["ai_agent"]
```

| Key | Value |
|---|---|
| `claim` | The claim that holds the type, as a [path](#claim-paths). Required |
| `agent`, `application`, `user` | The claim values that mean that type: 1 to 64 non-empty strings each. At least one of the three is required. A value can be listed under only one type |

`caller.subjectTypeMap` types the subject and `caller.actorTypeMap` types the acting party. Comparison is exact and case-sensitive (`AGENT` is not `agent`); a number is compared in its shortest decimal form (`42`, `1.5`), and a boolean as `true` or `false`. If the claim is a list, the party gets a type only when every listed value it contains means the same type. A value that isn't listed, a missing claim or an object gives no type, and the [rules](#rules) are tried next.

A mapping compares whole values. A value with several words, such as Auth0's `"service ai_agent"` or Okta's `"ai_agent web_app"`, matches only if you list it exactly; a value you didn't list leaves the party `unknown`. To catch every combination, use [rules](#rules) with word patterns instead.

None of the IdPs in the table above sends its type marker as a JSON list. A list appears only when you type callers from a claim you configured yourself, for example a Keycloak user-attribute mapper with **Multivalued** on, which gives `"caller_kind": ["agent", "travel"]`. Make sure users can't edit such an attribute (in Keycloak's user profile, don't give users edit permission on it); see [Only classify on claims your administrators control](#what-your-idp-needs). With a mapping of `agent = ["agent"]` and `user = ["user"]`, that list gives `agent`, because `travel` isn't listed. A list such as `["agent", "user"]` is ambiguous, so the mapping gives no type: the [rules](#rules) decide, and with none matching the party is `unknown`. The gateway doesn't pick one for you. To make `agent` win, add a rule; a rule matches a list when any element matches:

```toml
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeRules]]
  type  = "agent"
  match = [ { claim = "$.caller_kind", values = ["agent"] } ]
```

## Conditions

When a whole-value mapping isn't enough, write [rules](#rules) made of conditions. A **condition** tests one claim. It has `claim`, a [path](#claim-paths), and exactly one test.

| Field | Value | Holds when |
|---|---|---|
| `claim` | A [path](#claim-paths) such as `$.sub_profile` | (always required, except for `externalActor` and `externalInChain`) |
| `values` | An array of 1 to 64 non-empty strings | The claim equals one of the values. Comparison is case-sensitive. If the claim is a list, any element may match. |
| `pattern` | A regular expression, 1 to 256 characters, RE2 syntax | The expression matches anywhere in the claim. It isn't anchored: add `^` and `$` to match the whole value. If the claim is a list, any element may match. |
| `present` | `true` or `false` | `true`: the path resolves to a non-null value, including `""`, `false`, `0`, `[]` and `{}`. `false`: the claim is missing or `null`, or a step meets something other than an object. |
| `externalActor` | `true` or `false` | Trust tiers only, without `claim`. `true`: the current actor is external. `false`: a direct call, or a current actor that is not external, including one built from claims. A malformed current actor matches neither, and so does an unknown issuer comparison (`act.iss` present but empty or not a string, or the token has no issuer). Inner actors do not affect this test. |
| `externalInChain` | `true` or `false` | Trust tiers only, without `claim`. `true`: some actor is external. `false`: no actor is external and the whole chain was seen (not cut, no malformed entry, and no unknown issuer comparison). A direct call matches `false`. |

Details:

- **A path that doesn't resolve**, because a claim is missing or a step meets something other than an object, never satisfies `values` or `pattern`. Neither does a path that resolves to an object.
- **Numbers and booleans.** A number is compared in its shortest decimal form (`42`, `1.5`), and a boolean as `true` or `false`. Don't match integers larger than 2^53 as numbers; they lose precision.
- **Space-separated values.** To match one word in a value such as `"service ai_agent"`, use a pattern such as `(^| )ai_agent( |$)`.

## Rules

A **rule** is a `type` (`user`, `agent` or `application`) and a `match` list of 1 to 8 conditions. A rule holds when all its conditions hold. Rules are tested **in order**, and the **first rule that holds wins**.

Auth0 describes both parties with `sub_profile`. The value is usually one word (`"user"` at the top level, `"ai_agent"` inside `act`), but can hold several, for example `"service ai_agent"` for an MCP server that acts as an agent ([Agent identity in tokens](https://auth0.com/docs/ai-agents-mcp/agent-as-principal/agent-identity-in-tokens), [On-behalf-of token exchange](https://auth0.com/docs/api/authentication/on-behalf-of-token-exchange/get-token)). Rules with word patterns handle every combination:

```toml
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeRules]]
  type  = "agent"
  match = [ { claim = "$.sub_profile", pattern = "(^| )ai_agent( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeRules]]
  type  = "user"
  match = [ { claim = "$.sub_profile", pattern = "(^| )user( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeRules]]
  type  = "application"
  match = [ { claim = "$.sub_profile", pattern = "(^| )(service|browser_app|native_app)( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.actorTypeRules]]
  type  = "agent"
  match = [ { claim = "$.act.sub_profile", pattern = "(^| )ai_agent( |$)" } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.actorTypeRules]]
  type  = "application"
  match = [ { claim = "$.act.sub_profile", pattern = "(^| )(service|browser_app|native_app)( |$)" } ]
```

`ai_agent` is tested first, so `"service ai_agent"` gives `agent`.

Okta marks the actor the same way, inside `act` ([Secure a Tines AI agent](https://developer.okta.com/docs/guides/ai-agent-secure-tines/main/) shows `"sub_profile": "ai_agent web_app"`). Match `ai_agent` as a word, so both `"ai_agent"` and `"ai_agent web_app"` give `agent`:

```toml
  [[policy_configurations.jwtauth_v1.keymanagers.caller.actorTypeRules]]
  type  = "agent"
  match = [ { claim = "$.act.sub_profile", pattern = "(^| )ai_agent( |$)" } ]
```

| Block | Types | Maximum rules |
|---|---|---|
| `caller.subjectTypeRules` | The subject | 32 |
| `caller.actorTypeRules` | The acting party (the outermost actor) | 32 |
| `caller.trustTiers` | Names the caller's tier (see [Trust tiers](#trust-tiers)) | 32 |

Every rule reads the whole token: a condition on the actor's own claims names the `act` object in its path (`$.act.sub_profile`), and a rule can also test top-level claims, as the [Entra example](#idps-that-dont-issue-an-act-claim) does. You can't write a rule for `unknown`; that is what a party is when nothing applies.

If you write both a mapping and rules for the same party, the mapping is tried first, and the rules only when it gives no type.

### Nested chains

When an agent hands work to another agent, the token nests `act` claims. ThunderID, Auth0 (up to 4 nested levels), Okta and WSO2 Identity Server (token exchange) all issue such chains. The outermost `act` is the acting party, the one making this call:

```json
{ "sub": "alice", "act": { "sub": "planner-agent", "act": { "sub": "booking-agent" } } }
```

Here the actor is `planner-agent`, `booking-agent` is an inner actor, and the depth is 2. Mappings and rules type the acting party only. Inner actors are never typed; analytics lists every actor in `actor_chain` with its `sub` and, when the `act` object has one, its `iss`. This follows RFC 8693 §4.1: only the current actor (with the subject and the token's top-level claims) counts for access control, and prior actors are informational. The gateway also reports facts about the whole chain (`caller.ExternalInChain`, the `externalInChain` tier condition and `caller.Depth`) as an extension beyond the RFC; see [Use the chain only as a gateway extension](#use-the-chain-only-as-a-gateway-extension).

The gateway reads at most 10 levels. A deeper chain is cut at 10: it is still a delegated call, with `ChainTruncated` (`caller.Truncated` in conditions) set to `true`.

### Malformed `act` claims

If `act` is present but isn't an object with a non-empty string `sub`, the request is still treated as delegated, the actor is marked **malformed** and its type is `unknown`. The request continues; the malformed chain is visible in metrics and analytics.

An `act` claim whose value is `null` counts as no `act`: the call is direct.

## Trust tiers

A **trust tier** names a class of callers. Each tier has a `name` and a `match` list of 1 to 8 conditions; the first tier whose conditions all hold is the caller's tier. If none holds, the caller has no tier (an empty string). Metrics and decisions show "no tier" as `none`, so `none` can't be a tier's name.

```toml
  [[policy_configurations.jwtauth_v1.keymanagers.caller.trustTiers]]
  name  = "external"
  match = [ { externalInChain = true } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.trustTiers]]
  name  = "first-party"
  match = [
    { claim = "$.iss", values = ["https://idp.example.com"] },
    { externalInChain = false },
  ]
```

`first-party` holds only for a token from that issuer whose chain was fully seen and contains no external actor. A cut chain, a malformed actor, or an actor whose issuer cannot be compared matches `external` if an external actor is visible, and otherwise neither tier. Because `first-party` already excludes an external chain, this pair does not depend on which tier is listed first.

Tiers are still first-match labels: the first tier whose conditions all hold names the caller. When two tiers can both hold, put the more cautious one first. Nothing stops a later tier from being more trusted than an earlier one.

Tier rules are gateway-wide for each key manager. Every API that trusts the key manager sees the same tier names, so two teams that share one IdP on one gateway can't each define their own tiers. Express per-API treatment in each API's [`executionCondition`](apply-policies-by-caller.md) instead.

### Use the chain only as a gateway extension

RFC 8693 §4.1 counts only the subject, the current actor and the token's top-level claims for access control; prior actors are informational. `externalInChain`, `caller.ExternalInChain`, `caller.Depth`, `caller.Truncated` and claim paths into a nested `act` (`$.act.act.sub`) go beyond that profile: they look at the delegation history. The gateway always reports these values. Using them to decide access is your choice, and such a decision is a gateway extension, not RFC 8693 behaviour.

The reason to use them is laundering: an agent from another organisation exchanges its token once at your IdP, and the new token's current actor is your own exchange client, so it looks first-party. Only the earlier actor shows where the agent came from. Keep these points in mind:

- **Your IdP's token-exchange policy is the primary control.** Configure it so that it doesn't exchange tokens for actors from IdPs you don't trust. The gateway check is defence in depth.
- **Use history to add caution, never to grant.** A tier that uses `externalInChain = false`, such as `first-party` above, excludes an external chain by itself. Don't give a tier that uses `externalInChain` anything extra, such as a higher limit. Because tiers are first-match labels, this is a rule for you to follow, not something the gateway enforces.
- **History can only show what the IdP kept.** If your IdP drops the earlier `act` chain when it exchanges a token, neither `externalInChain` nor a nested claim path can see the external actor.

Tier names use lower-case letters, digits and `-`, up to 64 characters, and are unique within a key manager. They appear as metric labels, so keep the set small.

## External actors

An actor is external when its `act` object has an `iss` different from the token's `iss` (a single trailing `/` is ignored when comparing). ThunderID, for example, writes `act.iss` when the actor came from another IdP or from an actor token issued elsewhere.

An actor without `act.iss` is taken to come from the token's issuer: it isn't external. IdPs usually leave out `act.iss` for actors they issued themselves; the Auth0, Okta and WSO2 Identity Server tokens shown in their documentation have none.

Every case, for a token issued by `https://thunder.example.com`:

| Token | Acting party external? (`caller.ExternalActor`) | Why |
|---|---|---|
| `act: { sub: "booking-bot", iss: "https://idp.acme.com" }` | Yes | The actor's issuer differs from the token's |
| `act: { sub: "agent-travel-42" }` | No | No `act.iss`: the actor is taken to come from the token's issuer |
| `act: { sub: "agent-travel-42", iss: "https://thunder.example.com/" }` | No | Same issuer; the trailing `/` is ignored |
| No `act` | No | A direct call has no actor |
| An actor built by [`actorFromClaims`](#idps-that-dont-issue-an-act-claim) | No | A built actor has no issuer of its own |
| `act` is unreadable, for example a plain string | No | The actor is malformed, so there is no issuer to compare |
| The token has no `iss` | No | There is nothing to compare against |
| `act: { sub: "planner-agent", act: { sub: "booking-bot", iss: "https://idp.acme.com" } }` | No, but `caller.ExternalInChain` is `true` | Only the acting party (`planner-agent`) counts for `ExternalActor`; `ExternalInChain` covers inner actors too |

A trust-tier test can ask for the negative, and `false` means the gateway checked and the fact is absent. It does not hold when the gateway could not check.

- **`externalActor = false`** holds for a direct call and for a current actor that is not external, including one built by [`actorFromClaims`](#idps-that-dont-issue-an-act-claim). A malformed current actor matches neither `true` nor `false`. Neither value matches when the comparison cannot be made: `act.iss` is present but empty or not a string, or the token has no `iss`. Inner actors do not affect this test.
- **`externalInChain = false`** holds for a direct call and for a chain that was fully read, has no external actor, no malformed entry and no unknown issuer comparison. A cut chain, a malformed entry or an unknown comparison makes it fail. **`externalInChain = true`** still holds when any actor that was read is external, including when a later part of the chain was cut.

For `opaque-token-auth`, the token's issuer is the introspection response's `iss`, or the provider's configured `issuer` when the response has none.

## IdPs that don't issue an `act` claim

Microsoft Entra Agent ID has no `act` claim ([Agent token claims](https://learn.microsoft.com/en-us/entra/agent-id/agent-token-claims)). What a token means depends on who it was issued for:

| Token | `idtyp` | `sub` | `azp` (v2) / `appid` (v1) | `xms_act_fct` | `xms_sub_fct` |
|---|---|---|---|---|---|
| An agent acts for a user (delegated) | `user` | The user | The agent's application id | Contains `11` | The user's facets |
| An agent calls on its own (app-only) | `app` | The agent identity | The agent's application id | Contains `11` | Contains `11` |
| An agent signs in with its own user account | `user` | The agent's user account | The agent's application id | Contains `11` | Contains `13` |

Microsoft calls only the first a delegated call. `11` in `xms_act_fct` alone doesn't separate the first two: it is also in the agent's app-only tokens, where `sub` differs from `azp` too. Require `idtyp = user` as well. The third token also has `idtyp = user`, so this configuration gives it an actor too (see below). The presence of `scp` isn't enough: app-only tokens can carry it empty or as `/`.

```json
{ "sub": "<user>", "azp": "<agent app id>", "idtyp": "user", "xms_act_fct": "3 11", "xms_sub_fct": "..." }
```

`caller.actorFromClaims` turns `azp` into an actor for delegated tokens only, an actor rule types it, and a subject rule types an agent's own user account:

```toml
  [policy_configurations.jwtauth_v1.keymanagers.caller.actorFromClaims]
  claim = "$.azp"
  match = [
    { claim = "$.idtyp",       values  = ["user"] },
    { claim = "$.xms_act_fct", pattern = "(^| )11( |$)" },
  ]

  [[policy_configurations.jwtauth_v1.keymanagers.caller.actorTypeRules]]
  type  = "agent"
  match = [ { claim = "$.xms_act_fct", pattern = "(^| )11( |$)" } ]

  [[policy_configurations.jwtauth_v1.keymanagers.caller.subjectTypeRules]]
  type  = "agent"
  match = [ { claim = "$.xms_sub_fct", pattern = "(^| )(11|13)( |$)" } ]
```

With this configuration:

- **Delegated:** the actor is the agent (typed `agent`), and the call is delegated. The user stays `unknown` unless you add a subject rule for it after the agent rule, for example `type = "user"` with `{ claim = "$.idtyp", values = ["user"] }`.
- **App-only:** no actor is created (`idtyp` is `app`), and the subject rule types the agent's service principal `agent`: the agent is calling for itself.
- **Agent user account:** the token is a user token (`idtyp` is `user`) with `11` in `xms_act_fct`, so an actor is created as well: the agent identity acting for its own user account. The subject rule types the account `agent` (`13` in `xms_sub_fct`), so both parties are agents, `caller.ActingType` is `agent` and `caller.User` is empty. Microsoft says `idtyp` alone doesn't tell a person from an agent's user account; `xms_sub_fct` does.

The example is for v2 access tokens (`api.requestedAccessTokenVersion = 2` in your API's application manifest, `accessTokenAcceptedVersion` in the legacy manifest). v1 tokens carry the client in `appid`, not `azp`: for them use `claim = "$.appid"`, or set your API to v2 tokens.

When the token has no `act`, all the `match` conditions hold, and the `claim` value is a non-empty string different from `sub`, the gateway creates an actor with that value as its id. The call counts as delegated (depth 1) and the actor is marked **synthesised**, so you can tell it apart from a real `act` chain.

Both `claim` and `match` are required. Choose `match` so it holds only for delegated tokens: without it, every token whose `azp` differs from `sub` (an ordinary application acting for a user, or an agent's app-only token) would become delegated. An actor created by mistake doesn't make the subject a user: the subject's type still comes only from its own mappings or rules. Entra's facet values come in any order and can include undocumented ones, so match `11` as a word, as above.

## Opaque tokens

For `opaque-token-auth`, the configuration goes on the introspection provider, and paths read the introspection response:

An introspection response doesn't always carry what the JWT carries. WSO2 Identity Server's response has `aut`, but takes it from the kind of token, so it reports `APPLICATION` or `APPLICATION_USER` and never `AGENT`, and it leaves out the delegation `act`. With WSO2 Identity Server opaque tokens you can type applications and users, but not agents:

```toml
[[policy_configurations.opaquetokenauth_v1.introspectionproviders]]
name = "example-introspection"
# ... the provider's existing settings ...

  [policy_configurations.opaquetokenauth_v1.introspectionproviders.caller.subjectTypeMap]
  claim       = "$.aut"
  application = ["APPLICATION"]
  user        = ["APPLICATION_USER"]
```

Keycloak's introspection response includes `act` from version 26.8.1 on. Of the other IdPs in [What your IdP needs](#what-your-idp-needs), ThunderID, Auth0 and Entra issue JWT access tokens for APIs, and Okta doesn't document whether its response includes `act`. Check your IdP's introspection response before relying on it.

The token's issuer, used to decide whether an actor is external, is the response's `iss`, or the provider's configured issuer when the response has none.

## When the rules are invalid

The gateway checks each `caller` table when it loads it. A table with a mistake is **refused**, and every token that key manager verifies is rejected until you fix it, because quietly ignoring a misspelt rule could, for example, stop a protection from applying.

What a refusal looks like:

| | `jwt-auth` / `mcp-auth` | `opaque-token-auth` |
|---|---|---|
| Response | Every token that selects this key manager is rejected with `jwt-auth`'s authentication failure status (`onFailureStatusCode`, 401 by default), fault code `900900` | Every token that reaches this provider is rejected, without being introspected, with the policy's failure status (`onFailureStatusCode`), fault code `960000` |
| Log | One error per configuration, naming the key manager and the field path of the problem (never a value) | Same |
| Metric | `policy_engine_caller_config_invalid{policy_name, key_manager}` = 1 (`policy_name` is `jwt-auth` for key managers used by `mcp-auth` too) | Same |
| Decision | A `deny` [decision](monitor-agent-traffic.md#authorization-decisions) with reason `caller_config_invalid`, in the decision metric, the policy's trace span and analytics | A `deny` decision with reason `caller_config_invalid`, in the same signals |

Other key managers keep working. For `opaque-token-auth`, providers are tried in order: providers listed before the refused one are still tried, but a token that reaches the refused provider fails there, so providers listed after it are never tried.

A table is refused when, for example:

- it contains an unknown key (a misspelling);
- a `claim` is not a [path](#claim-paths) of the supported form, for example it lacks the leading `$`, has more than 8 names, or uses a wildcard, a filter or an array index;
- a condition has no test or more than one;
- a type mapping has no `claim`, lists no values, or lists a value twice or under two types;
- `externalActor` or `externalInChain` is used outside `trustTiers`, or together with `claim`;
- a `pattern` is not valid RE2, or is longer than 256 characters;
- a `type` is not `user`, `agent` or `application`;
- a block has more than 32 rules or tiers, or a rule has more than 8 conditions;
- a tier name is repeated, uses characters other than `a-z`, `0-9` and `-`, or is `none` (reserved for callers that match no tier);
- `actorFromClaims` lacks `claim` or `match`;
- a number in the table is not finite;
- two key managers have the same `name` and either has a `caller` table.

**Roll out `caller` changes carefully.** The gateway compiles the `caller` tables when the authentication policy handles its first token (in `jwt-auth`, the first token whose signature verifies), so until then `policy_engine_caller_config_invalid` reports nothing, and a mistake reaches every replica in a rolling deployment. When you change a `caller` table:

- apply the change to one gateway (a canary) first;
- send one request with a representative token for each key manager and introspection provider you changed. For `opaque-token-auth`, make sure each request reaches the provider you mean: providers are tried in order, and a refused provider stops the ones after it;
- alert on `policy_engine_caller_config_invalid` greater than 0, and on the `caller_config_invalid` decision reason.

### Two key managers for the same issuer

This check applies to `jwt-auth` and `mcp-auth` key managers, across the whole `keymanagers` list.

If two key managers have the same `issuer`, a token could be verified by either, and the rules would depend on which one was chosen. So their `caller` tables must be identical. If they differ, **both** are refused. A key manager with no `caller` table counts as different from one with a table.

A key manager **without an `issuer`** can verify tokens from any issuer, so it overlaps every other key manager. If any key manager in the list has a `caller` table, a key manager without an `issuer` must carry exactly the same `caller` table as every other key manager, or they are refused. The simplest way to avoid this is to give every key manager an `issuer`.

## Check that classification works

1. Send a request with a delegated token.
2. Look at the metric `policy_engine_caller_classifications_total`. Its labels show the subject type, actor type, how each type was learnt (`claim` means a rule matched), the delegation kind and the trust tier. See [Monitor agent traffic](monitor-agent-traffic.md#metrics).
3. Or add caller fields to the traffic log:

   ```toml
   [traffic_logging.properties]
   subjectType = "$ctx:caller.subject_type"
   actorType   = "$ctx:caller.actor_type"
   agent       = "$ctx:caller.actor_id"
   trustTier   = "$ctx:caller.trust_tier"
   ```

4. At debug log level, the gateway logs one line per classification with the types, depth, tier and key manager (no ids and no tokens).

If a party you expected to be typed is `unknown`, neither a mapping value nor a rule applied: compare the token's claims with your paths and values. Remember that every path starts at the token root, so a claim inside `act` is `$.act.<name>`.
