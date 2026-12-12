# Look up callers in an agent registry

Some IdPs don't say in the token whether a party is an agent. They keep a registry of agents instead, an HTTPS endpoint that answers 200 for a registered agent and 404 for anything else. ThunderID's is `GET /agents/{id}`, and WSO2 Identity Server's is `GET /t/{tenant}/scim2/Agents/{id}`; both put only `sub` in the `act` claim (see [What your IdP needs](classify-callers.md#what-your-idp-needs)). The gateway can ask that registry about a party that the [classification rules](classify-callers.md) left `unknown`.

In the running example, the IdP issues Travel Assistant's delegated token without any claim that marks it as an agent:

```json
{ "iss": "https://idp.example.com", "sub": "alice", "act": { "sub": "agent-travel-42" } }
```

With a lookup, the gateway calls `GET https://idp.example.com/agents/agent-travel-42`, gets 200, and types the actor `agent`.

## When a lookup runs

A party (the subject, or the acting party) is looked up only when all of these hold:

- the [type mapping and rules](classify-callers.md) left its type `unknown`;
- `caller.lookup.enabled = true`, and the lookup has a `subject` or `actor` table for that party;
- for the actor: it is not [external](classify-callers.md#external-actors), and the token has an issuer.

Inner actors of a nested chain are never looked up.

The lookup runs **after** every token check has passed (signature, expiry, audience, scopes, required claims). A token that fails a check never causes a registry call.

A lookup never changes the response. If the registry is down, slow or answers oddly, the party stays `unknown` and the request carries on.

## Configure it

The lookup is a `lookup` table inside the key manager's `caller` table. This example looks up both parties in a registry that holds only agents, and authenticates to it with an OAuth 2.0 client-credentials token:

```toml
[[policy_configurations.jwtauth_v1.keymanagers]]
name   = "example-idp"
issuer = "https://idp.example.com"
[policy_configurations.jwtauth_v1.keymanagers.jwks.remote]
uri = "https://idp.example.com/oauth2/jwks"

  [policy_configurations.jwtauth_v1.keymanagers.caller.lookup]
  enabled    = true
  url        = "https://idp.example.com/agents/{id}"
  foundMeans = "agent"                              # every 200 means "agent"
  actor      = { notFoundMeans = "application" }    # a 404 actor is a non-agent client
                                                    # (ThunderID: an application with includeActClaim)
  timeout    = "300ms"
  maxEntries = 50000

  [policy_configurations.jwtauth_v1.keymanagers.caller.lookup.auth]
  type         = "client_credentials"
  tokenUrl     = "https://idp.example.com/oauth2/token"
  clientId     = '{{ env "AGENT_REGISTRY_CLIENT_ID" }}'
  clientSecret = '{{ file "/secrets/gateway-runtime/agent-registry-client-secret" }}'
  scope        = "agents:read"
```

This looks up actors only, which is the usual case: policies mostly care about who is acting. To type subjects too, add `subject = { notFoundMeans = "user" }` and see [Size the cache](#size-the-cache).

**Use `notFoundMeans = "user"` only when a 404 can only mean a user.** Every party the registry doesn't know becomes `user`, so an agent missing from the registry (registered in another tenant, issued by another IdP, or not registered yet) is typed `user`, and protections written as `caller.ActingType != 'user'` skip it. Use `user` only when the registry covers every agent and every application that the key manager's issuer can issue tokens for. Otherwise keep the default, `unknown`.

The client you create at the IdP for the gateway needs permission to read the registry, and nothing more.

### Settings

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Turns the lookup on. When `false`, nothing is looked up, but the other keys present are still checked, so a mistake shows up before you turn it on. |
| `url` | (required when enabled) | The registry URL. It must start with `https://` (lower case), contain `{id}` exactly once as a whole path segment (`.../agents/{id}` or `.../agents/{id}/`), and have no query string, fragment or user name. The id is URL-encoded before it is put in. |
| `subject` | none | Look up the subject. A table with optional `idClaim` and `notFoundMeans`. Leave it out to never look up subjects. |
| `actor` | none | Look up the acting party. The same keys as `subject`. At least one of `subject` and `actor` is required. |
| `subject.idClaim` | `"$.sub"` | The claim that holds the subject's id, as a [path from the token root](classify-callers.md#claim-paths). |
| `actor.idClaim` | `"$.act.sub"` | The claim that holds the acting party's id, as a path from the token root, for example `"$.act.client_id"` (Keycloak and Auth0 put `client_id` in `act`). For an actor created by `actorFromClaims`, the id is always the actor's id. |
| `subject.notFoundMeans`, `actor.notFoundMeans` | `unknown` | The type a 404 gives: `unknown`, `user` or `application`. |
| `foundMeans` | (required when enabled) | The type every 200 gives: `user`, `agent` or `application`. A registry of agents uses `agent`. |
| `auth` | `{ type = "none" }` | How the gateway authenticates to the registry. See [Credentials](#credentials). |
| `timeout` | `500ms` | One deadline for all lookup work in a request (both parties and getting the credential token). From `50ms` to `2s`. |
| `cacheTtl` | `10m` | How long a 200 answer is kept. From `10s` to `24h`. |
| `negativeCacheTtl` | `1m` | How long a 404 answer is kept. From `0` (404 answers are not cached) to `24h`. Raise it when 404 is the common answer, as it is for users in a subject lookup. |
| `maxEntries` | `10000` | How many answers are kept, per key manager. From `100` to `1000000`. |

Durations are written as numbers with a unit, such as `500ms`, `30s`, `10m` or `1h`.

### Credentials

| `auth.type` | Keys | What the gateway sends |
|---|---|---|
| `none` | none | No credential |
| `bearer` | `token` | `Authorization: Bearer <token>` |
| `client_credentials` | `tokenUrl`, `clientId`, `clientSecret`; optional `scope`, `resource`, `audience` | Gets an access token from `tokenUrl` with the OAuth 2.0 client-credentials grant, and sends it as a bearer token. The client id and secret are sent with HTTP Basic authentication (`client_secret_basic`), so the IdP client must allow that method. `scope`, `resource` (RFC 8707) and `audience` are sent as form parameters of the token request when you set them; some IdPs require one of them. |

Each type takes only its own keys; a key that belongs to another type is an error. `tokenUrl` follows the same rules as `url`, except that it has no `{id}`.

**Keep secrets out of `config.toml`.** Write `token` and `clientSecret` as references the gateway resolves when it loads the file:

- `'{{ env "NAME" }}'` reads an environment variable, and `'{{ env "NAME" "fallback" }}'` uses `fallback` when it is unset;
- `'{{ file "/secrets/gateway-runtime/name" }}'` reads a file. By default the file must be under `/etc/gateway-runtime` or `/secrets/gateway-runtime`; set the `APIP_CONFIG_FILE_SOURCE_ALLOWLIST` environment variable on the gateway runtime to allow other folders.

If a variable without a fallback is unset or empty, or the file is missing or outside those folders, the gateway runtime doesn't start. Use single quotes around the value, as shown, so the double quotes inside stay as they are. Resolved values are never logged. The gateway can't tell a secret written in clear from a resolved reference, so it won't warn you if you write one in clear.

The client-credentials token is cached until shortly before it expires (by 30 seconds, or by half its lifetime if that is shorter). A token response without a valid `expires_in` is cached for 60 seconds. If the registry answers 401, the gateway drops the cached token and gets a new one for the next lookup.

## What the registry must return

The gateway sends `GET <url>` with `Accept: application/json` and reads the answer like this:

| Registry answer | Result | Lookup outcome |
|---|---|---|
| 200 with a JSON object body | `foundMeans` | `fetched` |
| 404 | `notFoundMeans` | `not_found` |
| Any other status, including a redirect (3xx) | `unknown` | `error` |
| 200 with an array, an empty body, or a body that isn't JSON | `unknown` | `error` |
| A body larger than 64 KiB | `unknown` | `error` |
| No answer before the deadline | `unknown` | `timeout` |

Redirects are not followed. The id must be the registry's key for the party: the gateway puts the id from the token into the URL as is. If your registry is keyed by a different value, point `idClaim` at the claim that holds it.

## How the gateway protects the registry and your latency

- **Caching.** Answers are cached per key manager, for `cacheTtl` (200) and `negativeCacheTtl` (404). Errors and timeouts are cached for 5 seconds in a separate cache, so a failing registry is asked at most once every 5 seconds for each id, and failures never push good answers out.
- **One call per id.** Concurrent requests for the same id share one registry call.
- **Bounded concurrency.** At most 32 registry calls are in flight per key manager, and 256 for the whole gateway runtime. Above that, a lookup gives up at once with outcome `shed`.
- **Circuit breaker.** After 5 failed lookups in a row (`error` or `timeout`) on a key manager, its lookups stop for 5 seconds with outcome `breaker_open`. After that, one lookup is let through as a test; if it gets a 200 or 404 the breaker closes, otherwise it stays open for another 5 seconds.
- **Bounded wait.** A request waits at most `timeout` for lookups, whatever happens.

Each gateway runtime replica has its own caches, so N replicas can make up to N times as many registry calls.

## Size the cache

`maxEntries` is per key manager, and both parties share it. Set it above the number of distinct parties that call through the key manager within the cache lifetime. When there are more, the cache keeps evicting answers that are still valid and calling the registry again. The metric `policy_engine_caller_lookup_cache_evictions_total` counts such evictions: if it keeps growing, raise `maxEntries`.

A subject lookup asks about every active user, so it costs one cached call per active user. Leave `subject` out if you don't need users typed, or raise `negativeCacheTtl` and `maxEntries` if you do.

## Lookup outcomes

Every looked-up party gets an outcome. The `policy_engine_caller_lookups_total` metric counts each one. The authentication policy's trace span carries one outcome: the actor's when both the subject and the actor were looked up.

| Outcome | Meaning |
|---|---|
| `fetched` | The registry answered 200 |
| `hit` | A cached 200 answer was used |
| `not_found` | The registry answered 404 (now or from the cache) |
| `error` | Any other answer, a transport error, a bad body, a failed credential token, or an id the gateway won't send (empty, longer than 256 bytes, or containing control characters) |
| `timeout` | No answer before the deadline |
| `shed` | Too many registry calls in flight; not attempted |
| `breaker_open` | The circuit breaker is open; not attempted |
| `skipped_external` | The actor is external; not attempted |
| `skipped_no_issuer` | The token has no issuer, so the actor's origin can't be checked; not attempted |
| `disabled` | Lookups are turned off for the whole gateway runtime because at least one of its policies was built by an older gateway builder that doesn't record which parameters a policy declares. The runtime logs a warning at startup that says caller lookups are disabled and names those policies. Classification rules still work. Rebuild the gateway image with the current gateway builder. |

A party typed by a 200 has source `lookup`. A party typed by `notFoundMeans` has source `lookup_not_found`, so you can tell "the registry said it's an agent" from "the registry didn't know it, so we assumed a user". A policy that needs certainty can check the source.

## Monitor it

| Signal | What to watch |
|---|---|
| `policy_engine_caller_lookups_total{policy_name, key_manager, party, outcome}` | The share of `error`, `timeout`, `shed` and `breaker_open` |
| `policy_engine_caller_lookup_duration_seconds{key_manager, outcome}` | Registry latency, one sample per registry call |
| `policy_engine_caller_lookup_breaker_open{key_manager}` | 1 while the breaker is open |
| `policy_engine_caller_lookup_cache_evictions_total{key_manager}` | Keeps growing: `maxEntries` is too small |
| Warning logs | Lookup errors and timeouts, at most one line per key manager every 30 seconds, with the outcome (never the id or credential); and each time the breaker opens, a test lookup fails, or the credential token can't be obtained |

To turn the lookup off, set `enabled = false` and restart the gateway runtime.
