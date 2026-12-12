# Observability for agent callers: research and recommendations

Scope: what the gateway and its auth policies should emit about AI-agent callers, compared with what the caller-context feature emits today (spec §3.7). The research covers primary specs and vendor docs as of 2026-12-10. Items marked **UNVERIFIED** could not be confirmed from a primary source.

## (a) Best practice per signal

**Metrics.** Aggregate only. Labels come from closed, low-cardinality sets: subject type, actor type, delegation kind, trust tier, decision, and a reason code. Never put a user or agent id in a label. Prometheus series grow with every distinct value, and Azure APIM caps each custom dimension at 100 values and 1,000 series per namespace ([APIM llm-emit-token-metric](https://learn.microsoft.com/en-us/azure/api-management/llm-emit-token-metric-policy)). Every gateway reviewed counts decisions: Envoy ext_authz has `ok`, `denied` and `error` ([Envoy ext_authz](https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/ext_authz_filter)).

**Traces.** Spans may carry high-cardinality values. Whether they should carry *identity* is a deployment choice, not settled practice.
- OpenTelemetry's `user.id` is **development** stability ([semconv model/user/registry.yaml](https://github.com/open-telemetry/semantic-conventions/blob/main/model/user/registry.yaml)).
- `enduser.id` is deprecated. It moved to the client-side conventions repository ([enduser registry](https://opentelemetry.io/docs/specs/semconv/registry/attributes/enduser/)).
- `gen_ai.agent.id` and `gen_ai.agent.name` are **development** and now live in the GenAI conventions repository. `gen_ai.agent.id` is defined as "the unique and stable identifier of the GenAI hosted agent resource" (an agent-registry id or a Bedrock ARN) on the agent's *own* operation spans, such as `invoke_agent` ([genai registry.yaml](https://github.com/open-telemetry/semantic-conventions-genai/blob/main/model/gen-ai/registry.yaml); [agent spans](https://opentelemetry.io/docs/specs/semconv/gen-ai/gen-ai-agent-spans/)).
- OpenTelemetry's own guidance is to collect no sensitive data unless needed, and to strip it in the Collector if collected ([Handling sensitive data](https://opentelemetry.io/docs/security/handling-sensitive-data/)).
- Agent gateways make identity on spans **opt-in configuration**, not a default:
  - agentgateway adds CEL-defined span attributes such as `jwt.sub` ([agentgateway traces](https://agentgateway.dev/docs/reference/observability/traces));
  - Envoy AI Gateway maps an `x-user-id` header to `user.id` ([tracing](https://aigateway.envoyproxy.io/docs/0.4/capabilities/observability/tracing));
  - Cloudflare copies caller-supplied `cf-aig-metadata` into span attributes ([custom metadata](https://developers.cloudflare.com/ai-gateway/observability/custom-metadata/)).

**Logs, analytics and the traffic log.** These are per-request records that already carry identity (`user.id` and `wso2.caller.*` in this gateway). Their main gap in practice is the **join key**: the record should carry `trace_id` and `span_id` so a trace with no ids can be joined to identity in an access-controlled log store. OPA decision logs carry `decision_id`, `trace_id` and `span_id` for exactly this reason ([OPA decision logs](https://www.openpolicyagent.org/docs/management-decision-logs)).

**Audit.** A separate, append-only stream of security-relevant events, never sampled, kept apart from debug logs and from the analytics feed.
- NIST SP 800-53 AU-3 requires the event type, when, where, source, outcome and the identity of the subjects and objects involved. AU-3(3) asks to limit PII. AU-9 covers protecting the record ([AU-3 summary](https://csf.tools/reference/nist-sp-800-53/r5/au/au-3/); official text at csrc.nist.gov, not fetched).
- OWASP lists the fields (when, where, who, what, outcome, reason), ISO-8601 UTC time, tamper protection and separation from application logs ([Logging Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html)). It also names `authz_fail` as an event that must be logged ([Logging Vocabulary](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Vocabulary_Cheat_Sheet.html)).
- For delegation, the IdP in our demo already shows the shape. ThunderID's audit payload has `actor {type: user|application|agent|system|anonymous, id}`, `onBehalfOf {type, id}` (set from the `act` claim, so the agent is the actor and the user is on-behalf-of), `target`, `action`, `outcome {result: succeeded|denied|failed, reason}`, `client {address, user_agent}` and `details` ([thunder eventbus/audit](https://github.com/asgardeo/thunder/tree/main/backend/internal/system/eventbus/audit)). The OpenID Foundation whitepaper and the IETF agent-auth drafts say an agent acting for a user must stay distinguishable from that user, and that the user context must be preserved in audit trails ([OIDF whitepaper](https://openid.net/new-whitepaper-tackles-ai-agent-identity-challenges/); [draft-klrc-aiagent-auth](https://datatracker.ietf.org/doc/html/draft-klrc-aiagent-auth-03)). The whitepaper's detailed audit guidance is **UNVERIFIED**: I read only its summary.

**Policy decisions.** Report the decision, the reason and the policy that decided.
- Cedar returns the decision plus diagnostics: the determining policy ids and any errors ([Cedar](https://docs.cedarpolicy.com/auth/authorization.html)).
- AuthZEN 1.0 (final, January 2026) returns `decision` plus an optional `context` with `reason_admin`, which must not be shown to the user, and `reason_user` ([AuthZEN](https://openid.net/specs/authorization-api-1_0-final.html)). I confirmed the exact final wording only in drafts, so it is **UNVERIFIED**.
- OPA logs every decision with its input and result, with masking ([OPA](https://www.openpolicyagent.org/docs/decision-logs)).
- Envoy ext_authz exposes the authorizer's `dynamic_metadata` for access logs.

**What other gateways do:**
- **Traefik Hub MCP Gateway** advertises "a verifiable record of every allow and deny" in a witness-cosigned transparency log, and OTel metrics and traces by MCP method and tool. Tool arguments stay out of traces unless opted in ([Traefik MCP Gateway](https://traefik.io/solutions/mcp-gateway)).
- **Kong** has a dedicated AI audit-log format sent through its logging plugins. Its GenAI OTel spans are tech preview ([Kong audit log](https://developer.konghq.com/ai-gateway/ai-audit-log-reference/), [Kong GenAI OTel](https://developer.konghq.com/ai-gateway/llm-open-telemetry/)).
- **Docker MCP Gateway** turns `--log-calls` on by default ([docs](https://docs.docker.com/reference/cli/docker/mcp/gateway/run/)).
- **IBM ContextForge** claims "complete audit trails" and OTLP tracing ([IBM blog](https://developer.ibm.com/blogs/context-forge-mcp-gateway-now-available/)). Its audit schema is **UNVERIFIED**.
- None of these emits a delegation chain. This gateway's caller context, with the actor, the chain and the external flag, is richer than any of them. The gap is where it lands, not what it holds.

## (b) Gap table

| Signal | Emits today (verified in code) | Best practice | Recommendation |
|---|---|---|---|
| Metrics: classification | `policy_engine_caller_classifications_total`, `_lookups_total`, `_lookup_duration_seconds`, `_config_invalid`, `_lookup_breaker_open`. Closed labels, no ids (`executor/caller_metrics.go`). | Closed labels only | **Leave** |
| Metrics: decisions | None. A deny is only a fault response; `agent-approval` emits nothing (`dev-policies/agent-approval/agentapproval.go`). | Count allow, deny and challenge by reason | **Add** `policy_engine_authorization_decisions_total` |
| Traces: caller | `gateway.caller.*` on the policy span. No `delegation` kind, `actor_source` or `key_manager`. | Low-cardinality context on the span | **Add** the three missing attributes |
| Traces: decision | Only `AttrPolicyShortCircuit` | Decision and reason on the deciding span | **Add** `gateway.authorization.decision` and `gateway.authorization.reason` |
| Traces: ids | None (S12) | Opt-in in every gateway reviewed; development-status names | **Keep the default**. Add an opt-in key and amend S12. |
| Analytics (Moesif and OTel log) | `x-wso2-caller-*` including `actor_id` and the chain. The OTel record carries `user.id` and `wso2.caller.*` (`publishers/otel.go:746,935`). | Identity plus a trace join key | **Add** the decision fields. Note: `otelLogRecord` has no `traceId` or `spanId` (`otel.go:1173`). |
| Traffic log | `$ctx:caller.*` variables; none is in a default format | Same | **Done:** `$ctx:authorization.*` and `$ctx:caller.delegation` |
| Envoy access log | Unchanged | — | **Leave** |
| Debug and warn logs | One debug line without ids; rate-limited warns | Separate from audit | **Leave** |
| Audit | **None.** "audit" appears only in comments: `FaultDetails.Description` "reaches logs and audit sinks" (`faultformat/renderers.go:47`), and the traffic-log drop metric (`metrics.go:325`). | Dedicated, unsampled, append-only, with who, on whose behalf, what, decision, reason, policy and trace id | **Add** an audit logger, (d) below |

## (c) Prioritised changes

1. **P1: Audit logger.** Add an `[audit_logging]` table and a JSON audit stream with four event types, detailed in (d).
2. **P1: Decision records from policies.** Two sources feed the audit logger:
   - **Denies, with no SDK change.** After each policy (the D16 snapshot point in `chain.go`), the engine turns any `ImmediateResponse` whose `Fault.Type` is `authentication` or `authorization` into a deny or challenge event. It uses `Fault.Code` as the reason and `Description` as the admin-only reason.
   - **Allows and challenges.** Add an append-only SDK call, `policy.RecordDecision(shared *SharedContext, d Decision)`, with `Decision{Outcome: allow|deny|challenge, Reason string /*closed code*/, Details map[string]string}`. The engine reads it after each policy, the same way as `authSnapshot`, and stamps the policy name and version itself, so a policy cannot forge them. Add the Python bridge twin.
   - `agent-approval` reports these reasons: `approved_token`, `challenged`, `unauthenticated`, and the risk rules `trusted_low_value`, `trusted_agent`, `external_challenged` and `external_denied`, and `not_approvable` (a `bindFields` value cannot be shown to the user). Details are `authorization_details.type` and the risk rule's name, never the RAR values. A `challenged` decision also carries `auto_approval`, why the low-value rule did not let it through: `off`, `no_caller`, `tier_not_trusted`, `no_body`, `amount_missing`, `amount_invalid` or `amount_over_limit` (a closed set; the amount itself is never recorded). A decision whose token carried an approval for different `bindFields` values also carries `approval=not_matched`.
3. **P1: Trace join key. Done.** Put the W3C `traceId` and `spanId` on every OTLP analytics log record, the `otelLogRecord` fields in the OTLP log data model, and on every audit record. **Unverified prerequisite:** the analytics event does not carry the trace context today (no `trace` field in `internal/analytics` or `dto`). It must be captured when the event is prepared. `wso2.correlation.id` (x-request-id) already exists as a fallback key.
4. **P2: Decision metric.** Add `policy_engine_authorization_decisions_total{policy_name, decision, reason, subject_type, actor_type, trust_tier}`. `reason` is a closed set declared by the policy (unknown values become `other`). No ids.
5. **P2: Decision span attributes.** Add `gateway.authorization.decision` and `gateway.authorization.reason` on the deciding policy's span.
6. **P2: Analytics and traffic-log parity. Done.** The keys `x-wso2-authorization-decision`, `-reason`, `-policy`, `-policy-version`, `-approval-type` and `-approval-request-hash`, exported as the OTel attributes `wso2.authorization.*` and Moesif `metadata.authorization.*`, and the traffic-log variables `$ctx:authorization.*`; plus `caller.delegation`. Named in full, as Kubernetes (`apiserver_authorization_decisions_total`, `authorization.k8s.io/decision`) and OCSF (`authorizations[].decision`) do, and like every other output field (`api`, `application`, `caller`).
7. **P3: Span parity.** Add `gateway.caller.delegation` (the same value as the metric label), `gateway.caller.actor_source` and `gateway.caller.key_manager`, which is the configured name, a closed set.
8. **P3: Opt-in ids on spans.** Add `[tracing] enable_caller_ids = false`. When true, the policy span gets `user.id` (the subject, only when `subject_type = user`) and `gateway.caller.actor_id` (the acting agent).
   - **Do not use `gen_ai.agent.id`.** It is development status, and it describes the agent's own operation span. On a gateway server span, backends that group by `gen_ai.agent.*` would treat gateway spans as agent spans.
   - **Never on a span, even when enabled:** inner-chain ids, token ids, raw tokens.

**Should S12 change?** Yes, narrowly. Keep the default: traces are sampled, rarely access-controlled, and widely shared. The audit stream and the analytics feed are the proper home for ids. Proposed S12: *"Logs and spans MUST NOT contain raw tokens or credentials. Spans MUST NOT contain subject or actor ids unless the operator sets `tracing.enable_caller_ids = true`; even then only the subject and the acting agent, never the inner chain or token ids. Audit records MAY contain ids and MUST NOT contain tokens, credentials or `authorization_details` values."*

## (d) Audit-log design

> The implemented record format, its versioning, OCSF/ECS mapping, alert rules and deployment
> guidance were in [audit-record.md](audit-record.md), now superseded by D28 (no separate audit log); it supersedes the field list below where
> they differ.

**Event types** (`event.name`, using the OTel event model):

| event.name | When | outcome.result |
|---|---|---|
| `wso2.gateway.authorization.decision` | Any `RecordDecision`, or an auth or authz fault | `allowed`, `denied`, `failed` |
| `wso2.gateway.approval.challenged` | agent-approval returns the 401 RAR challenge | `challenged` |
| `wso2.gateway.approval.granted` | The token carries a matching approval and the request is allowed | `allowed` |
| `wso2.gateway.caller.refused` | A refused key manager (D14), a malformed or truncated `act` when it fails closed, or a lookup error that fails closed | `denied`, `failed` |

The user's own approve or deny on the CIBA prompt happens at the IdP and is invisible to the gateway. It belongs to ThunderID's audit log. Joining it to the gateway's challenge would need a shared id, such as a `txn` claim or the `authorization_details` id. That is **UNVERIFIED** for ThunderID.

**Fields** (JSON; names follow ThunderID's audit model and OTel names, so the two streams join):

```json
{
  "time": "2026-12-10T08:15:02.113Z",
  "event.name": "wso2.gateway.approval.challenged",
  "event.id": "uuid",
  "trace_id": "4bf92f...", "span_id": "00f067...", "request.id": "x-request-id",
  "gateway": {"id": "...", "region.id": "..."},
  "actor": {"type": "agent", "id": "ag-travel", "source": "lookup", "external": false, "synthesised": false},
  "on_behalf_of": {"type": "user", "id": "alice-sub"},
  "actor_chain": [{"sub": "...", "iss": "..."}],
  "delegation": "delegated", "delegation_depth": 1, "external_in_chain": false,
  "trust_tier": "trusted", "key_manager": "thunder", "issuer": "https://...",
  "client": {"address": "10.0.0.7", "user_agent": "..."},
  "target": {"api.id": "...", "api.name": "travel", "api.version": "v1", "http.request.method": "POST", "http.route": "/bookings"},
  "policy": {"name": "agent-approval", "version": "v0.1.0"},
  "outcome": {"result": "challenged", "reason": "external_challenged", "fault.code": "..."},
  "details": {"approval.type": "booking", "risk.rule": "external_challenged"}
}
```

When there is no actor, `actor` is the subject and `on_behalf_of` is omitted (ThunderID's convention). `reason_admin` (the fault `Description`) is only written to the audit record, never returned to the client.

**Sink.** A dedicated audit logger is separate from `slog`, so debug-level settings never affect it, and separate from the traffic log, which carries bodies. It writes JSON lines and reuses the traffic-log sink factory (`publishers/sink_factory.go`: `stdout`, `file`, `http`), plus an `otel` sink: OTLP log records with scope `wso2.audit`, the `event.name` above, and `traceId` and `spanId` set. The `otel` sink reuses the OTLP code in `publishers/otel.go` but takes its own endpoint.
- Never sampled.
- Asynchronous and never blocks a request.
- Loss is counted: `policy_engine_audit_log_written_total{sink,event}` and `policy_engine_audit_log_dropped_total{sink,reason}`. Alert on drops.
- **Immutability is the store's job**, not the gateway's: ship to WORM or append-only storage. A per-record `sequence` per process is cheap now. A hash chain, Traefik-style, is a later option.

**Config** (positive names, per `.claude/rules/config-boolean-naming.md`; the shape mirrors `[traffic_logging]`):

```toml
[audit_logging]
enabled = false
# Sinks: any of "stdout", "file", "http", "otel". Construction fails closed, as for traffic_logging.
outputs = ["stdout"]
# Event types recorded. "authorization.allowed" is off by default (one record per request).
events = ["authorization.denied", "approval.challenged", "approval.granted", "caller.refused"]
# Subject and actor ids. Set false for pseudonymous audit (AU-3(3)); types and the chain length stay.
include_caller_ids = true
shutdown_timeout = "5s"

[audit_logging.file]   # same keys as [traffic_logging.file]
[audit_logging.http]   # same keys and auth as [traffic_logging.http]
[audit_logging.otel]   # endpoint, headers, tls: same shape as [analytics.publishers.otel]

[tracing]
enable_caller_ids = false   # S12 opt-in (item 8)
```

Each key needs the `changing-gateway-config` workflow: the `config.go` field, the template, the minimal `config.toml` and `migrations/config/next.yaml`.
