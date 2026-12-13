# Monitor agent traffic

The caller context and every authorization decision are reported on the gateway's existing signals. This page lists what each signal carries, so you can answer questions such as "how much of our traffic comes from agents?", "which agents call this API, and for whom?" and "why was this request refused?". There is no separate audit log: see [Keep an audit trail](#keep-an-audit-trail).

| Signal | Carries ids? | Use it for | Configure in `config.toml` |
|---|---|---|---|
| [Metrics](#metrics) | No | Rates, dashboards and alerts | `[policy_engine.metrics]` (on by default) |
| [Traces](#traces) | Only if you turn it on | Following one request through the gateway | `[tracing]` |
| [Analytics](#analytics) | Yes | Per-request usage analysis, in Moesif or an OpenTelemetry backend | `[analytics]` |
| [Traffic log](#traffic-log) | Only the fields you add | Per-request log lines | `[traffic_logging]` |

## Authorization decisions

Several signals below report **authorization decisions**. A decision is one of:

| Decision | Meaning |
|---|---|
| `allow` | A policy allowed the request |
| `deny` | A policy refused the request |
| `challenge` | A policy asked the caller to come back with more authorization, such as a step-up sign-in. Only a policy that reports it records a `challenge`; the response is whatever that policy returns |

The gateway records a decision in two ways:

- **From a policy's rejection.** When a policy rejects a request with status 401 or 403 and an authentication or authorization error, as `jwt-auth`, `opaque-token-auth`, `mcp-auth` and the other authentication policies do, the gateway records a `deny`. It reads only the error's type and the status, never the response or the error's text. A 401 or 403 without such an error isn't a decision. The decision's reason is the error's fault code, such as `900901` (invalid credentials); see [Error codes](../error-codes.md). A server error (5xx) from an authentication policy is a failure, not a decision, and isn't recorded.
- **Reported by a policy.** A custom policy can report its own `allow`, `deny` and `challenge` decisions with a reason it chooses. When it reports a `deny` or `challenge` and also rejects the request, the gateway keeps the policy's decision and doesn't add its own. See [Report decisions](build-caller-aware-policies.md#report-decisions).

Built-in policies report one decision themselves: `jwt-auth`, `mcp-auth` and `opaque-token-auth` report a `deny` with reason `caller_config_invalid` when they reject a token because the `caller` table of its key manager or introspection provider was [refused](classify-callers.md#when-the-rules-are-invalid). Otherwise, with built-in policies only, you see the denies their rejections record.

Each decision carries the **name and version of the policy** that made it, filled in by the gateway (for example `jwt-auth` and `v1.8.0`, the version that actually ran), and a **reason**: a short code of lower-case letters, digits and `_`, at most 40 characters. A reason in any other form is reported as `other`, and so is any reason after the first 32 different reasons a policy has reported since the gateway runtime started.

## Metrics

Metrics are served in Prometheus format at `http://<gateway-runtime>:9003/metrics` when `[policy_engine.metrics] enabled = true` (the default). They never carry user or agent ids, so you can share dashboards freely.

### Caller metrics

| Metric | Type | Labels | What it tells you |
|---|---|---|---|
| `policy_engine_caller_classifications_total` | counter | `policy_name`, `subject_type`, `subject_source`, `actor_type`, `actor_source`, `trust_tier`, `delegation`, `external_in_chain` | One count per request per authentication policy that built a caller context. The mix of user, agent and application traffic, direct and delegated, by tier |
| `policy_engine_caller_lookups_total` | counter | `policy_name`, `key_manager`, `party` (`subject`, `actor`), `outcome` | Registry lookups by [outcome](look-up-callers.md#lookup-outcomes) |
| `policy_engine_caller_lookup_duration_seconds` | histogram | `key_manager`, `outcome` (`fetched`, `not_found`, `error`, `timeout`) | Registry latency, one sample per registry call |
| `policy_engine_caller_lookup_breaker_open` | gauge | `key_manager` | 1 while the registry circuit breaker is open |
| `policy_engine_caller_lookup_cache_evictions_total` | counter | `key_manager` | Valid answers dropped to make room: if it keeps growing, raise `lookup.maxEntries` |
| `policy_engine_caller_config_invalid` | gauge | `policy_name`, `key_manager` | 1 when a key manager's `caller` table is [refused](classify-callers.md#when-the-rules-are-invalid); its tokens are being rejected |
| `policy_engine_policy_params_dropped_total` | counter | `policy_name`, `policy_version` | API parameters ignored because the policy doesn't declare them, counted once per route, policy and key (see [Before you upgrade](index.md#before-you-upgrade)) |

Label values:

| Label | Values |
|---|---|
| `subject_type`, `actor_type` | `user`, `agent`, `application`, `unknown`; `actor_type` is `none` for a direct call |
| `subject_source`, `actor_source` | `claim`, `lookup`, `lookup_not_found`, `none`; `actor_source` is `n/a` for a direct call |
| `trust_tier` | Your tier names, or `none` when no tier matched (no tier can be named `none`) |
| `delegation` | `direct`, `delegated`, `synthesised` (actor from `actorFromClaims`), `truncated` (chain longer than 10), `malformed` (unreadable `act`) |
| `external_in_chain` | `true` when an actor in the chain was issued by another IdP |

A direct call has no actor: metrics label it `none` (source `n/a`), `executionCondition` and the traffic log use `""`, and analytics and traces leave the field out. A request with no trust tier is likewise `none` in metrics and `""` elsewhere.

### Decision metrics

| Metric | Type | Labels | What it tells you |
|---|---|---|---|
| `policy_engine_authorization_decisions_total` | counter | `policy_name`, `decision`, `reason`, `subject_type`, `actor_type`, `trust_tier` | One count per decision |

### Example queries

Share of requests that involve a delegated agent, per policy:

```promql
sum by (policy_name) (rate(policy_engine_caller_classifications_total{actor_type="agent"}[5m]))
/
sum by (policy_name) (rate(policy_engine_caller_classifications_total[5m]))
```

Registry problems over 5% of lookups:

```promql
sum by (key_manager) (rate(policy_engine_caller_lookups_total{outcome=~"error|timeout|shed|breaker_open"}[10m]))
/
sum by (key_manager) (rate(policy_engine_caller_lookups_total[10m])) > 0.05
```

Refusals by external agents:

```promql
sum by (policy_name, reason) (rate(policy_engine_authorization_decisions_total{decision="deny", trust_tier="external"}[5m]))
```

## Traces

With `[tracing] enabled = true`, the span of the authentication policy that built the caller context carries:

| Attribute | Value |
|---|---|
| `gateway.caller.subject_type`, `gateway.caller.subject_source` | As the metric labels |
| `gateway.caller.actor_type`, `gateway.caller.actor_source` | When there is an actor |
| `gateway.caller.delegation`, `gateway.caller.delegation_depth` | |
| `gateway.caller.external_in_chain` | |
| `gateway.caller.trust_tier` | |
| `gateway.caller.key_manager` | |
| `gateway.caller.lookup.outcome` | When a lookup ran. If both the subject and the actor were looked up, the actor's outcome |

The span of a policy that made a decision carries `gateway.authorization.decision` and `gateway.authorization.reason` (a policy that reports several decisions in one call has its last one there; the [decision list](#decision-fields) has them all), together with the caller's type attributes, so a trace search for denied requests also shows who they were about.

Spans don't carry ids by default, because traces are usually sampled and widely shared. To add them:

```toml
[tracing]
enable_caller_ids = true   # default false
```

The authentication policy's span then also carries `user.id` (the subject, only when it is a `user`) and `gateway.caller.actor_id` (the acting party).

## Analytics

When analytics is enabled (`[analytics] enabled = true`), every API call's analytics event carries the caller context and the request's authorization decision. Analytics events always include ids when the token has them; there is no setting to leave them out.

### Caller fields

| Field | Value |
|---|---|
| `subject_type`, `subject_source` | The subject's type and how it was learnt |
| `actor_id`, `actor_type`, `actor_source` | The acting party |
| `actor_external` | The acting party is external |
| `actor_synthesised` | The actor was created by `actorFromClaims` |
| `actor_chain` | Every actor in the chain, the acting party first, as a JSON list of `{"sub": ..., "iss": ...}` (`iss` is left out when the `act` object has none) |
| `delegation_depth` | 0 for a direct call |
| `delegation` | `direct`, `delegated`, `synthesised`, `truncated` or `malformed` |
| `external_in_chain` | Any actor is external |
| `trust_tier` | The tier's name |
| `key_manager` | The key manager or introspection provider that verified the token |

The subject's id is reported in the existing user id field, as before. A request that a policy refused before it reached the backend (for example a 401 or 403) carries these fields too.

### Decision fields

| Field | Value |
|---|---|
| `decision` | `allow`, `deny` or `challenge` |
| `reason` | The decision's reason |
| `policy`, `policy_version` | The policy that decided, and the version that ran |
| `decisions` | **Every** decision made on the request, oldest first: a JSON list of `{"policy", "policy_version", "decision", "reason", "details"}` |
| `decisions_omitted` | How many decisions are missing from `decisions` because a limit was reached (see below). Absent when the list is complete |

`decision`, `reason`, `policy` and `policy_version` describe the request's **last** decision, for simple dashboards and filters. `decisions` has all of them, with each decision's details. For example, a booking that one custom policy, `booking-rules`, allowed and a second, `booking-limits`, then challenged has:

```json
[
  {"policy": "booking-rules", "policy_version": "v1.0.0", "decision": "allow", "reason": "within_limits"},
  {"policy": "booking-limits", "policy_version": "v1.2.0", "decision": "challenge", "reason": "step_up_required",
   "details": {"rule": "high_value_booking"}}
]
```

The gateway gives no detail a meaning of its own: details are whatever the policy reported.

A request that was refused before reaching the backend (for example a 401) carries these fields too. The list holds at most 16 decisions and 16 KiB: a decision whose details don't fit is listed without them (`"details_dropped": true`), and one past either limit is left out. The event then carries `decisions_omitted`, so you can tell its list is incomplete, and the runtime logs a warning naming the policy. `decision`, `reason`, `policy` and `policy_version` still hold the request's last decision, even when it was left out of the list. A policy that reports more than 8 decisions in one call has the extra ones dropped; they are counted in `decisions_omitted` too. Every decision is also counted in `policy_engine_authorization_decisions_total` and set on its policy's trace span.

### Trace link

When tracing is on, each analytics event also carries the request's W3C trace id and span id, so you can jump from an analytics event to the request's trace. When tracing is off they are absent; join on the correlation id instead.

### Where the fields appear

| Publisher | Caller fields | Decision fields | Trace link |
|---|---|---|---|
| OpenTelemetry (`otel`) | Log record attributes `wso2.caller.<field>` | `wso2.authorization.<field>`; `decisions` is the JSON text and `decisions_omitted` an integer | The log record's own `traceId` and `spanId` fields |
| Moesif (`moesif`) | `metadata.caller.<field>` | `metadata.authorization.<field>`; `decisions` is a list and `decisions_omitted` a number | `metadata.trace_id`, `metadata.span_id` |

For example, the Travel Assistant's booking appears in an OpenTelemetry backend with `wso2.caller.actor_id = "agent-travel-42"`, `wso2.caller.actor_type = "agent"` and `wso2.caller.delegation = "delegated"`.

## Traffic log

The traffic log (`[traffic_logging]`) adds no caller fields by default. Add the ones you want under `[traffic_logging.properties]`; a value that starts with `$ctx:` is evaluated per request.

```toml
[traffic_logging]
enabled = true

[traffic_logging.properties]
subjectType = "$ctx:caller.subject_type"
agent       = "$ctx:caller.actor_id"
agentType   = "$ctx:caller.actor_type"
delegation  = "$ctx:caller.delegation"
trustTier   = "$ctx:caller.trust_tier"
decision    = "$ctx:authorization.decision"
reason      = "$ctx:authorization.reason"
decidedBy   = "$ctx:authorization.policy + ' ' + authorization.policy_version"
decisions   = "$ctx:authorization.decisions"
traceId     = "$ctx:trace.id"
```

| Variable | Type | Value |
|---|---|---|
| `caller.subject_type`, `caller.subject_source` | string | As in analytics |
| `caller.actor_id`, `caller.actor_type`, `caller.actor_source` | string | The acting party, or `""` |
| `caller.external_in_chain` | bool | |
| `caller.delegation_depth` | int | |
| `caller.delegation` | string | `direct`, `delegated`, `synthesised`, `truncated`, `malformed` |
| `caller.trust_tier` | string | |
| `caller.key_manager` | string | |
| `caller.actor_chain` | string | Every actor in the chain as JSON, as in analytics |
| `authorization.decision`, `authorization.reason` | string | The request's last decision |
| `authorization.policy`, `authorization.policy_version` | string | The policy that made it |
| `authorization.decisions` | list of maps | Every decision, as in analytics. Written to the line as a JSON list. Use CEL to pick from it, for example `$ctx:authorization.decisions.map(d, d.policy + ':' + d.decision)` |
| `authorization.decisions_omitted` | int | How many decisions the list is missing; 0 when it is complete |
| `trace.id`, `trace.span_id` | string | When tracing is on |

Every variable is `""`, `false`, `0` or an empty list when it doesn't apply, so you don't need to guard against missing values.

The traffic log can be read by anyone who can read the gateway's logs. Add `caller.actor_id` only if that is acceptable for your deployment.

## Keep an audit trail

Analytics and the traffic log have one record per request. For an audit trail, each record answers who, what, when, where, and with what outcome and why:

| Question | Analytics field | Traffic-log variable |
|---|---|---|
| Who acted, and for whom | `actor_id`, `actor_type`, the user id, `delegation`, `actor_chain` | `caller.actor_id`, `caller.actor_type`, `caller.delegation`, `caller.actor_chain`; the subject is `auth.subject` |
| On what | The API, operation and method fields | The line's `api` and `operation` |
| When | The event's timestamp | The line's `timestamp` |
| What was decided, by which policy, and why | `decisions` (every decision, with details), `decisions_omitted`, `decision`, `reason`, `policy` | `authorization.decisions`, `authorization.decisions_omitted`, `authorization.decision`, `authorization.reason`, `authorization.policy` |
| Which trace and request | The [trace link](#trace-link) and the correlation id | `trace.id`, the line's `correlationId` |

Then:

- **Keep bodies out.** Leave `request_body` and `response_body` off in `[traffic_logging]`, so the trail holds decisions, not payloads.
- **Ship and retain.** Send the records to storage that is append-only for the people being audited, and keep them as long as your standards require (PCI DSS 10.5.1, for example, asks for 12 months).
- **Record allows if you must.** Built-in policies report only denies. If your standards need every successful access recorded, have your custom policy report `allow` decisions.
- **Link related requests.** To tie a challenge to the retry that answered it, have your policy report the same non-sensitive key in both decisions' details, such as a hash of the request it challenged.

## Logs

The gateway runtime also logs:

| Level | When |
|---|---|
| debug | One line per classification: types, sources, depth, tier and key manager. No ids, no tokens |
| warn | Registry lookup errors and timeouts (at most once per key manager every 30 seconds), the circuit breaker opening, a failed credential token; an API parameter ignored because the policy doesn't declare it (once per route, policy and key); a policy that reported more than 8 decisions in one run, or a decision left out of a full decision list (once per policy) |
| error | A key manager's `caller` table was refused, once per configuration, with the key manager and the field path |
