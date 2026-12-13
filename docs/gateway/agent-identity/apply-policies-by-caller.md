# Apply policies by caller

Once callers are [classified](classify-callers.md), an API developer can make any policy on an API run only for some callers, using the `caller.*` variables in the policy's `executionCondition`. No change to the policy itself is needed.

## How `executionCondition` works

`executionCondition` is an optional expression on any policy in an API's YAML. The gateway evaluates it just before the policy runs; the policy runs only when the expression is `true`. Expressions are written in CEL (Common Expression Language): comparisons such as `==` and `!=`, `&&` (and), `||` (or), `!` (not), and string literals in single quotes.

In the running example, the Travel API refuses bookings made by agents from another organisation, and leaves everyone else alone:

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: travel-api-v1
spec:
  displayName: Travel API
  version: v1
  context: /travel
  upstream:
    main:
      url: https://travel-backend.example.com
  policies:
    - name: jwt-auth
      version: v1
      params:
        issuers: [example-idp]
        audiences: ["urn:travel-api"]
  operations:
    - method: GET
      path: /flights
    - method: POST
      path: /bookings
      policies:
        - name: respond
          version: v1
          executionCondition: "caller.ExternalActor"
          params:
            statusCode: 403
            body: '{"error": "external agents cannot book"}'
```

When Travel Assistant (an agent of your own IdP) books for Alice, `caller.ExternalActor` is `false`, so `respond` is skipped and the booking reaches the backend. When the agent making the call was vouched for by another IdP (its `act.iss` differs from the token's issuer), the gateway answers 403 itself.

To also refuse a booking where another organisation's agent appears earlier in the delegation chain, use `caller.ExternalInChain`. That looks at the delegation history, which goes beyond RFC 8693; read [Use the chain only as a gateway extension](classify-callers.md#use-the-chain-only-as-a-gateway-extension) first.

## The `caller.*` variables

| Variable | Type | Value |
|---|---|---|
| `caller.ActingType` | string | The type of the party making the call: the actor's type when someone acts for the subject, otherwise the subject's type. `user`, `agent`, `application` or `unknown`. See the examples below the table |
| `caller.SubjectType` | string | The subject's type: `user`, `agent`, `application` or `unknown` |
| `caller.SubjectSource` | string | How the subject's type was learnt: `claim` (a type mapping or rule matched), `lookup` (the registry answered 200), `lookup_not_found` (the registry answered 404 and `notFoundMeans` was applied) or `none` |
| `caller.ActorType` | string | The acting party's type, or `""` for a direct call |
| `caller.ActorSource` | string | How the acting party's type was learnt, as for `SubjectSource`, or `""` for a direct call |
| `caller.Agent` | string | The id of the agent in the request, or `""` if there is none. When an agent acts for a user, it is the agent (the actor). When an agent calls with its own token, it is the agent (the subject). An actor or subject whose type is `unknown` doesn't count. See the examples below the table |
| `caller.User` | string | The subject's id if the subject is a `user`, otherwise `""` |
| `caller.Delegated` | bool | `true` for a delegated call: the token has an actor, including an unreadable one or one created by `actorFromClaims` |
| `caller.Depth` | int | Delegation depth: 0 for a direct call, at most 10 |
| `caller.Truncated` | bool | `true` when the chain was longer than 10 levels and was cut |
| `caller.ExternalActor` | bool | `true` when the acting party's `act` object has an `iss` that differs from the token's `iss`: another IdP vouched for it. See [External actors](classify-callers.md#external-actors) for every case |
| `caller.ExternalInChain` | bool | `true` when any actor in the chain, including inner ones, is external in that sense |
| `caller.Tier` | string | The trust tier's name, or `""` when no tier matched |

Examples:

| Request | `caller.ActingType` | `caller.SubjectType` | `caller.Agent` |
|---|---|---|---|
| Alice uses the website herself (`sub: alice`, no `act`) | `user` | `user` | `""` |
| Travel Assistant books for Alice (`sub: alice`, `act.sub: agent-travel-42`, actor typed `agent`) | `agent` | `user` | `agent-travel-42` |
| Travel Assistant calls with its own token (`sub: agent-travel-42`, typed `agent`, no `act`) | `agent` | `agent` | `agent-travel-42` |
| The billing service calls with its own token (`sub: billing-svc`, typed `application`) | `application` | `application` | `""` |
| An actor the gateway couldn't type (`sub: alice`, `act.sub: mystery-bot`, type `unknown`) | `unknown` | `user` | `""` |

For a direct call, `caller.ActorType` and `caller.ActorSource` are `""`; the metrics label the same case `none` (see [Metrics](monitor-agent-traffic.md#caller-metrics)). To ask whether a call is delegated, use `caller.Delegated`.

When a request has no caller context (it wasn't authenticated, or only by policies that don't build one, such as `api-key-auth`), `caller.ActingType` and `caller.SubjectType` are `unknown`, `caller.SubjectSource` is `none`, every other string variable is `""`, every boolean is `false` and `caller.Depth` is 0. Because `caller.ActingType` is `unknown`, a protection written with `caller.ActingType != 'user'` also applies to such requests.

## Examples

Only when an agent is acting (for the user or on its own):

```yaml
executionCondition: "caller.ActingType == 'agent'"
```

Don't use `caller.Agent != ''` for this: when the subject is an agent, `caller.Agent` is set even if a party of another type is acting for it. Use `caller.Agent` when you need the agent's id.

Only for delegated calls:

```yaml
executionCondition: "caller.Delegated"
```

Only for callers outside the `first-party` tier:

```yaml
executionCondition: "caller.Tier != 'first-party'"
```

When the chain is deeper than one hop, or was cut:

```yaml
executionCondition: "caller.Depth > 1 || caller.Truncated"
```

Only for an agent whose type the registry confirmed (not one typed from token claims):

```yaml
executionCondition: "caller.ActorType == 'agent' && caller.ActorSource == 'lookup'"
```

## Write protections so they fail safe

A condition decides when a policy runs. Think about what happens when the gateway can't tell what a caller is, because then the type is `unknown`:

- A policy that **adds protection**, such as masking personal data or a stricter limit, should also run for `unknown`. Otherwise an unrecognised agent skips the protection.
- A policy that **grants something**, such as a relaxed limit, should run only when the type is known.

For the first case, name the one situation you know is safe and protect everything else. This masks e-mail addresses in the request body before it is sent to the backend, unless a person is making the call themselves:

```yaml
policies:
  - name: jwt-auth
    version: v1
    params:
      issuers: [example-idp]
  - name: pii-masking-regex
    version: v1
    executionCondition: "caller.ActingType != 'user'"
    params:
      jsonPath: "$"
      email: true
```

`jsonPath: "$"` masks the whole JSON body; without it, `pii-masking-regex` looks only at the last message of an LLM chat request. The masking runs for agents, applications, callers the gateway couldn't type (`unknown`) and requests with no caller context. Compare `caller.ActingType == 'agent'`, which would skip masking for an agent the gateway didn't recognise.

If a key manager's registry lookup sets `notFoundMeans = "user"`, a party the registry doesn't know is typed `user`, so an agent that isn't registered yet would skip this protection too (see [the warning](look-up-callers.md#configure-it)). To protect those callers as well, treat a type learnt from a 404 as not known:

```yaml
executionCondition: "caller.ActingType != 'user' || caller.SubjectSource == 'lookup_not_found' || caller.ActorSource == 'lookup_not_found'"
```

More conditions in the same style:

| Protect… | Condition |
|---|---|
| Agents, and callers the gateway couldn't type | `caller.ActingType == 'unknown' \|\| caller.ActingType == 'agent'` |
| Everything that isn't a direct call by a known person | `caller.ActingType != 'user' \|\| caller.Delegated` |
| Any request where the gateway is unsure of a party | `caller.ActingType == 'unknown' \|\| caller.SubjectType == 'unknown'` |

Conditions about the acting party (`caller.ActingType`, `caller.Agent`, `caller.ExternalActor`) are about the party making this call, which is usually what decides whether a request may proceed. Inner actors of a nested chain are never typed. RFC 8693 treats prior actors as informational. `caller.ExternalInChain` and `caller.Depth` look at them anyway, as a gateway extension: use them only to add protection, never to grant anything (see [Use the chain only as a gateway extension](classify-callers.md#use-the-chain-only-as-a-gateway-extension)).

## Order of policies

The caller context is set by the authentication policy. A policy whose condition uses `caller.*` must run **after** the authentication policy. Before that, every `caller.*` variable has its no-caller value.

## Validation when you deploy

The gateway checks every `executionCondition` when you deploy or update an API. An expression that doesn't compile, or that isn't a boolean, is rejected with the gateway's existing policy validation error. The error names the field, for example `spec.policies[1].executionCondition`, with the message `executionCondition is not a valid expression: <details>` or `executionCondition must be a boolean expression, got <type>`.

A misspelt variable is caught this way too: `caller.subjecttype` (wrong case) is rejected, because the variable names are case-sensitive.

## Read the caller context in a custom policy

`executionCondition` covers most cases. A custom policy that needs more, for example the full delegation chain or a header for the backend, can read the caller context itself. See [Build policies that use the caller context](build-caller-aware-policies.md).

## Things to know

- **Classification never blocks a request by itself.** Only the policies you attach, under the conditions you write, change what happens. The exception is a `caller` table with a mistake: the gateway refuses it and rejects that key manager's tokens (see [When the rules are invalid](classify-callers.md#when-the-rules-are-invalid)). The gateway has no built-in setting that blocks agents; you do it with policies and conditions.
- **A later authentication without a caller context doesn't hide it.** If an API runs `jwt-auth` and then `api-key-auth`, the caller context is the one `jwt-auth` built: the API key adds no caller of its own. The caller comes from the most recent authentication policy that builds one.
- **Earlier authentication policy versions don't build a caller context.** With `jwt-auth` older than v1.8.0, every request is `unknown`. A condition written as `caller.SubjectType == 'agent'` would then never be true. This is another reason to write protections that name the safe case, such as `caller.ActingType != 'user'`: with no caller context, `caller.ActingType` is `unknown`, so the protection still runs.
- **Rolling back the gateway.** An earlier gateway doesn't know the `caller.*` variables, and a route whose condition uses them fails on every request. Remove those conditions, and the `caller` tables in `config.toml`, before you roll back (see [Before you upgrade](index.md#before-you-upgrade)).
