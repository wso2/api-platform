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
| WSO2 Identity Server 7.2+ / Asgardeo | `aut`: `AGENT`, `APPLICATION` or `APPLICATION_USER` | Not marked: `act` holds only `sub` | A [type mapping](#type-mappings) for the subject, and a [registry lookup](look-up-callers.md) for the actor |
| ThunderID | `sub_type`: `agent` or `application`, only on `client_credentials` tokens; nothing on user tokens | Not marked: `act` holds `sub`, and `iss` for an external actor | A [type mapping](#type-mappings) for the subject, and a [registry lookup](look-up-callers.md) for the actor (and for users, with `notFoundMeans = "user"`) |
| Auth0 (Auth0 for AI Agents) | `sub_profile`, space-separated, for example `"service ai_agent"` | `act.sub_profile`, same values | [Rules](#rules) with patterns, because one value can hold several words |
| Okta (Okta for AI Agents) | `sub_profile` | `act.sub_profile`: `ai_agent` | A [type mapping](#type-mappings) for the actor |
| Microsoft Entra Agent ID | `xms_sub_fct`, space-separated numbers; `11` means agent identity | No `act`: the agent is the client in `azp`, and `xms_act_fct` contains `11` | [`actorFromClaims`](#idps-that-dont-issue-an-act-claim), and a rule on `xms_act_fct` |

Sources:
- WSO2 Identity Server: [`AgentAccessTokenClaimProvider.java`](https://github.com/wso2-extensions/identity-inbound-auth-oauth) and [agent authentication docs](https://github.com/wso2/docs-is).
- ThunderID: [`tokenservice/builder.go`](https://github.com/thunder-id/thunderid) and the [agents guide](https://github.com/thunder-id/thunderid/tree/main/docs/content/guides/agents).
- Auth0: [Agent identity in tokens](https://auth0.com/docs/ai-agents-mcp/agent-as-principal/agent-identity-in-tokens).
- Okta: [AI agent token exchange](https://developer.okta.com/docs/guides/ai-agent-token-exchange/).
- Entra: [Agent token claims](https://learn.microsoft.com/en-us/entra/agent-id/agent-token-claims).

Things to know about each:

- **WSO2 Identity Server / Asgardeo.** `aut` is only in JWT access tokens. Its introspection response never reports `AGENT` and leaves out the delegation `act`, so use JWT access tokens for agents.
- **ThunderID.** An administrator can remove `sub_type` from a client's tokens, so check that your agent clients still issue it.
- **Auth0.** Agent claims are in Early Access, and you turn them on per API (`agent_subject_claims: "auth0-v1"` on the resource server).
- **Entra.** `xms_sub_fct` and `xms_act_fct` are optional claims: add them to your API's `optionalClaims.accessToken`, or they aren't issued.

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
  [policy_configurations.jwtauth_v1.keymanagers.caller.subjectType]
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

The actor stays `unknown` because nothing in the token says what `agent-travel-42` is. WSO2 Identity Server keeps its agents in a registry instead: to type the actor, add a [registry lookup](look-up-callers.md).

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
  [policy_configurations.jwtauth_v1.keymanagers.caller.subjectType]
  claim       = "$.aut"
  agent       = ["AGENT"]
  application = ["APPLICATION"]
  user        = ["APPLICATION_USER"]
```

Okta marks the actor with `act.sub_profile`:

```toml
  [policy_configurations.jwtauth_v1.keymanagers.caller.actorType]
  claim = "$.act.sub_profile"
  agent = ["ai_agent"]
```

| Key | Value |
|---|---|
| `claim` | The claim that holds the type, as a [path](#claim-paths). Required |
| `agent`, `application`, `user` | The claim values that mean that type: 1 to 64 non-empty strings each. At least one of the three is required. A value can be listed under only one type |

`caller.subjectType` types the subject and `caller.actorType` types the acting party. Comparison is exact and case-sensitive (`AGENT` is not `agent`); a number is compared in its shortest decimal form (`42`, `1.5`), and a boolean as `true` or `false`. If the claim is a list, the party gets a type only when every listed value it contains means the same type. A value that isn't listed, a missing claim or an object gives no type, and the [rules](#rules) are tried next.

A mapping compares whole values. If your IdP can put several words in one value, as Auth0 does (`"service ai_agent"`), use rules with patterns instead.

None of the IdPs in the table above sends its type marker as a JSON list. A list appears only when you type callers from a claim you configured yourself, for example a Keycloak user-attribute mapper with **Multivalued** on, which gives `"caller_kind": ["agent", "travel"]`. With a mapping of `agent = ["agent"]` and `user = ["user"]`, that list gives `agent`, because `travel` isn't listed. A list such as `["agent", "user"]` is ambiguous, so the mapping gives no type: the [rules](#rules) decide, and with none matching the party is `unknown`. The gateway doesn't pick one for you. To make `agent` win, add a rule; a rule matches a list when any element matches:

```toml
  [[policy_configurations.jwtauth_v1.keymanagers.caller.subject]]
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
| `present` | `true` | The claim exists and is not `null`, whatever its value (including `""`, `[]`, `false` and `{}`). |
| `externalActor` | `true` | Trust tiers only, without `claim`: the actor is external. |
| `externalInChain` | `true` | Trust tiers only, without `claim`: any actor in the chain, including inner ones, is external. |

Details:

- **A path that doesn't resolve**, because a claim is missing or a step meets something other than an object, never satisfies `values` or `pattern`. Neither does a path that resolves to an object.
- **Numbers and booleans.** A number is compared in its shortest decimal form (`42`, `1.5`), and a boolean as `true` or `false`. Don't match integers larger than 2^53 as numbers; they lose precision.
- **Space-separated values.** To match one word in a value such as `"service ai_agent"`, use a pattern such as `(^| )ai_agent( |$)`.

## Rules

A **rule** is a `type` (`user`, `agent` or `application`) and a `match` list of 1 to 8 conditions. A rule holds when all its conditions hold. Rules are tested **in order**, and the **first rule that holds wins**.

Auth0 describes both parties with `sub_profile`, and one value can hold several words, for example `"sub_profile": "user"` at the top level and `"sub_profile": "service ai_agent"` inside `act` ([Agent identity in tokens](https://auth0.com/docs/ai-agents-mcp/agent-as-principal/agent-identity-in-tokens)). Rules with patterns handle that:

```toml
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

`ai_agent` is tested first, so `"service ai_agent"` gives `agent`.

| Block | Types | Maximum rules |
|---|---|---|
| `caller.subject` | The subject | 32 |
| `caller.actor` | The acting party (the outermost actor) | 32 |
| `caller.trustTiers` | Names the caller's tier (see [Trust tiers](#trust-tiers)) | 32 |

Every rule reads the whole token: a condition on the actor's own claims names the `act` object in its path (`$.act.sub_profile`), and a rule can also test top-level claims, as the [Entra example](#idps-that-dont-issue-an-act-claim) does. You can't write a rule for `unknown`; that is what a party is when nothing applies.

If you write both a mapping and rules for the same party, the mapping is tried first, and the rules only when it gives no type. A party typed by a mapping or a rule has the source `claim`.

### Nested chains

When an agent hands work to another agent, the token nests `act` claims. ThunderID, Auth0 (up to 4 nested levels), Okta and WSO2 Identity Server (token exchange) all issue such chains. The outermost `act` is the acting party, the one making this call:

```json
{ "sub": "alice", "act": { "sub": "planner-agent", "act": { "sub": "booking-agent" } } }
```

Here the actor is `planner-agent`, `booking-agent` is an inner actor, and the depth is 2. Mappings and rules type the acting party only. Inner actors are reported in analytics with type `unknown`, and are never looked up. This follows RFC 8693 §4.1: only the current actor counts for access control, and prior actors are informational. The one exception is `externalInChain`, which can only restrict (see [Trust tiers](#trust-tiers)).

The gateway reads at most 10 levels. A deeper chain is cut at 10 and reported as **truncated**.

### Malformed `act` claims

If `act` is present but isn't an object with a non-empty string `sub`, the request is still treated as delegated, the actor is marked **malformed** and its type is `unknown`. The request continues; the malformed chain is visible in metrics and analytics.

An `act` claim whose value is `null` counts as no `act`: the call is direct.

## Trust tiers

A **trust tier** names a class of callers. Each tier has a `name` and a `match` list of 1 to 8 conditions; the first tier whose conditions all hold is the caller's tier. If none holds, the caller has no tier (an empty string).

```toml
  [[policy_configurations.jwtauth_v1.keymanagers.caller.trustTiers]]
  name  = "external"
  match = [ { externalInChain = true } ]
  [[policy_configurations.jwtauth_v1.keymanagers.caller.trustTiers]]
  name  = "first-party"
  match = [ { claim = "$.iss", values = ["https://idp.example.com"] } ]
```

Put `external` first: a token from your own IdP that carries an external actor should land in `external`, not `first-party`.

**Use the chain only to restrict.** RFC 8693 §4.1 treats prior actors as informational, not as a basis for access control, and the gateway types and looks up only the acting party. `externalInChain` is the one deliberate exception, and it only adds caution: it holds only when an external actor is present, so it can move a caller out of a trusted tier but never into one. It stops an external agent from exchanging its token once at your IdP to pass as `first-party`. Don't give a tier that uses `externalInChain` anything extra, such as a higher limit.

Tier names use lower-case letters, digits and `-`, up to 64 characters, and are unique within a key manager. They appear as metric labels, so keep the set small.

## External actors

An actor is external when its `act` object has an `iss` different from the token's `iss` (a single trailing `/` is ignored when comparing). ThunderID, for example, writes `act.iss` when the actor came from another IdP or from an actor token issued elsewhere. External actors are never looked up in your registry.

An actor without `act.iss` is taken to come from the token's issuer: it isn't external, and it can be looked up. IdPs usually leave out `act.iss` for actors they issued themselves; the Auth0, Okta and WSO2 Identity Server tokens shown in their documentation have none.

Every case, for a token issued by `https://thunder.example.com`:

| Token | Acting party external? (`caller.ExternalActor`) | Why |
|---|---|---|
| `act: { sub: "booking-bot", iss: "https://idp.acme.com" }` | Yes | The actor's issuer differs from the token's |
| `act: { sub: "agent-travel-42" }` | No | No `act.iss`: the actor is taken to come from the token's issuer |
| `act: { sub: "agent-travel-42", iss: "https://thunder.example.com/" }` | No | Same issuer; the trailing `/` is ignored |
| No `act` | No | A direct call has no actor |
| An actor built by [`actorFromClaims`](#idps-that-dont-issue-an-act-claim) | No | A built actor has no issuer of its own |
| `act` is unreadable, for example a plain string | No | The actor is malformed, so there is no issuer to compare |
| The token has no `iss` | No | There is nothing to compare against. The actor isn't looked up either |
| `act: { sub: "planner-agent", act: { sub: "booking-bot", iss: "https://idp.acme.com" } }` | No, but `caller.ExternalInChain` is `true` | Only the acting party (`planner-agent`) counts for `ExternalActor`; `ExternalInChain` covers inner actors too |

For `opaque-token-auth`, the token's issuer is the introspection response's `iss`, or the provider's configured `issuer` when the response has none.

## IdPs that don't issue an `act` claim

Microsoft Entra Agent ID has no `act` claim. When an agent acts for a user, the token's `sub` is the user, `azp` is the agent's application id, and `xms_act_fct` contains `11` (agent identity) ([Agent token claims](https://learn.microsoft.com/en-us/entra/agent-id/agent-token-claims)):

```json
{ "sub": "<user>", "azp": "<agent app id>", "xms_act_fct": "3 11", "xms_sub_fct": "..." }
```

`caller.actorFromClaims` turns `azp` into an actor, and an actor rule types it:

```toml
  [policy_configurations.jwtauth_v1.keymanagers.caller.actorFromClaims]
  claim = "$.azp"
  match = [ { claim = "$.xms_act_fct", pattern = "(^| )11( |$)" } ]

  [[policy_configurations.jwtauth_v1.keymanagers.caller.actor]]
  type  = "agent"
  match = [ { claim = "$.xms_act_fct", pattern = "(^| )11( |$)" } ]
```

When the token has no `act`, all the `match` conditions hold, and the `claim` value is a non-empty string different from `sub`, the gateway creates an actor with that value as its id. The call counts as delegated (depth 1) and the actor is marked **synthesised**, so you can tell it apart from a real `act` chain.

Both `claim` and `match` are required. Choose `match` so it holds only for delegated tokens: without it, every token whose `azp` differs from `sub` (an ordinary application acting for a user) would become delegated. Entra's facet values come in any order and can include undocumented ones, so match `11` as a word, as above.

## Opaque tokens

For `opaque-token-auth`, the configuration goes on the introspection provider, and paths read the introspection response:

An introspection response doesn't always carry what the JWT carries. WSO2 Identity Server's response has `aut`, but takes it from the kind of token, so it reports `APPLICATION` or `APPLICATION_USER` and never `AGENT`, and it leaves out the delegation `act`. With WSO2 Identity Server opaque tokens you can type applications and users, but not agents:

```toml
[[policy_configurations.opaquetokenauth_v1.introspectionproviders]]
name = "example-introspection"
# ... the provider's existing settings ...

  [policy_configurations.opaquetokenauth_v1.introspectionproviders.caller.subjectType]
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
| Decision | A `deny` [decision](monitor-agent-traffic.md#authorization-decisions) with reason `900900`, in the decision metric, the policy's trace span and analytics | A `deny` decision with reason `960000`, in the same signals |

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
- a tier name is repeated or uses characters other than `a-z`, `0-9` and `-`;
- `actorFromClaims` lacks `claim` or `match`;
- a number in the table is not finite;
- two key managers have the same `name` and either has a `caller` table;
- a `lookup` setting is invalid (see [Look up callers in an agent registry](look-up-callers.md#settings)).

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

4. At debug log level, the gateway logs one line per classification with the types, sources, depth, tier and key manager (no ids and no tokens).

If a party you expected to be typed is `unknown` with source `none`, neither a mapping value nor a rule applied: compare the token's claims with your paths and values. Remember that every path starts at the token root, so a claim inside `act` is `$.act.<name>`.
