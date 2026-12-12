# Gateway audit record: contract, mappings and operation

> **Superseded (D28 in [spec.md](spec.md)).** The separate audit log was removed: authorization decisions are reported on the decision metric, policy spans, analytics and the traffic log only. This document is kept as background.

The policy engine writes one JSON audit record per authorization decision, plus records about the
audit log itself. This document is the contract a log pipeline or SIEM can build on: the
fields, what each means, how the format versions, how it maps to OCSF and ECS, and how to run it
in production. Configuration is `[audit_logging]` in `gateway/configs/config-template.toml`;
the code is `gateway/gateway-runtime/policy-engine/internal/audit`.

## 1. Events

| `event.name` | When | Written when |
|---|---|---|
| `wso2.gateway.authorization.decision` | A policy allowed (`outcome.result = allowed`) or denied (`denied`) a request | `authorization.allowed` / `authorization.denied` is in `events` |
| `wso2.gateway.approval.challenged` | The request needs the user's approval (401 `insufficient_authorization`) | `approval.challenged` in `events` |
| `wso2.gateway.approval.granted` | The request presented a token whose `authorization_details` approve it (type, configured details and bound values match). The gateway sees the token, not the user's click: who approved and when is in the IdP's log | `approval.granted` in `events` |
| `wso2.gateway.caller.refused` | A key manager or introspection provider's caller configuration is invalid; the request is refused | `caller.refused` in `events` |
| `wso2.gateway.audit.started` | The audit log started; first record of every process | always |
| `wso2.gateway.audit.records_dropped` | Records were lost since the last report (at most one record per 10 s, and one at shutdown) | always |
| `wso2.gateway.audit.stopped` | The audit log is shutting down cleanly; last record of the process | always |

The three lifecycle events cannot be filtered out. They make loss *detectable*, not impossible:
the audit log is best-effort and never blocks a request (§6, item 5). A reader can tell "no
decisions" from "the audit log was off" (no `started` record), and sees losses the gateway knew
about in `records_dropped`. A `boot.id` with no `stopped` record means the process died, or that
the `stopped` record itself was lost on the way; a gap in `sequence` means records were lost after
they left the gateway. Telling these apart needs the deployment's own inventory of gateway
processes (pod restarts, for example).

## 2. Fields

Every record:

| Field | Meaning |
|---|---|
| `schema.version` | Format version, SemVer (§3). Currently `1.0.0` |
| `event.id` | UUIDv7, unique across replicas and restarts, sortable by time. Use it to de-duplicate. A decision record is one decision, so this is also the decision id. (A random UUIDv4 is used only if the host's random source fails for v7; neither fails on a healthy host) |
| `time` | UTC, RFC 3339 with nanoseconds, from the gateway host's clock (§6, item 3) |
| `event.name` | §1 |
| `sequence` | Counts from 1 per process (per `observer.boot.id`). A gap within one boot id means records were lost after they left the gateway |
| `observer.service.name` | `audit_logging.otel.service_name` (default `wso2-gateway-policy-engine`) |
| `observer.instance.id` | Host name: the container or pod name |
| `observer.boot.id` | Random per process start |
| `observer.version` | Gateway build |

Decision records add:

| Field | Meaning |
|---|---|
| `trace_id`, `span_id` | W3C ids of the policy's span; join to the request's trace |
| `request.id` | `x-request-id`; joins to the traffic log and analytics event |
| `source.address` | The client IP as Envoy resolved it (its `source.address` attribute), without the port; absent if it is not an IP. Follows the caller-id mode (§4). **Not verified:** with the gateway's current listener settings Envoy takes the right-most `X-Forwarded-For` entry when the header is present, so a client that reaches the gateway directly can set this value. Trust it only behind a proxy that overwrites `X-Forwarded-For` |
| `actor` | Who made the call: the agent for a delegated call, else the subject. `type`, `id`, `issuer`, `source` (how the type was learnt: `claim`, `lookup`, ...), `external`, `synthesised` |
| `on_behalf_of` | The user a delegated call acts for (RFC 8693 `sub` when `act` is present). Absent for a direct call |
| `actor_chain` | Inner actors of a nested `act` chain, outermost first |
| `delegation` | `direct`, `delegated`, or, for a delegated call whose chain could not be fully trusted: `synthesised` (actor taken from a claim such as `azp`, not an `act` chain), `truncated` (chain longer than the gateway reads), `malformed` (`act` present but unreadable) |
| `delegation_depth`, `external_in_chain`, `trust_tier`, `key_manager` | The caller context the decision was made on |
| `target` | `api.id`, `api.name`, `api.version`, `http.request.method`, `http.route` (the route template, never the raw path) |
| `policy` | `name`, and `version` of the implementation that ran (`v0.3.0`, not the `v0` the API asked for): stamped by the engine, never by the policy |
| `outcome` | `result` (`allowed`, `denied`, `challenged`), `reason` (closed code, `[a-z0-9_]{1,40}`, else `other`), `fault.code` |
| `details` | Up to 16 policy-specific keys, values clipped. agent-approval: `approval.type`, `risk.rule`, `auto_approval`, `approval` (`not_matched`), `approval.request_hash` (§5) |
| `reason_admin` | The fault's internal description. Plain caller-id mode only |

Lifecycle records add `audit`: `outputs`, `events` and `caller_ids` (`plain`, `hmac`, `none`) on
`started` and `stopped`; `losses[]` with `sink`, `reason`, `count`, `first_time` and `last_time`
on `records_dropped`.

Never in a record: tokens, credentials, request or response bodies, query strings, raw paths,
`authorization_details` values.

## 3. Versioning

`schema.version` follows SemVer. A minor version adds optional fields; readers must ignore
unknown fields. A major version removes, renames or changes the meaning of a field, and is
announced in the release notes one release ahead. Event names and `outcome.reason` codes are
part of the contract: a new code is a minor change, and a removed code is a major change.

## 4. Caller ids and personal data

| Mode | Config | `actor.id`, `on_behalf_of.id`, `actor_chain[].id`, `source.address` | `reason_admin` |
|---|---|---|---|
| `plain` | `enable_caller_ids = true` (default) | As issued | Kept |
| `hmac` | plus `caller_id_hmac_key_file` | `hmac-sha256:<hex>` keyed with the file's secret (≥ 32 bytes) | Dropped |
| `none` | `enable_caller_ids = false` | Absent | Dropped |

`hmac` is pseudonymisation in the GDPR Art. 4(5) sense; `none` is not, it removes the ids.
The keyed hash covers `wso2-audit-id-v1`, the kind (`principal` or `address`), the issuer (for a
principal) and the value, each followed by a zero byte. Equal ids from different IdPs therefore
get different pseudonyms, while one principal gets the same pseudonym as subject and as actor. The same person always maps to the same
value, so investigations can still follow one caller. Without the key, a reader cannot tell who
the value belongs to, and cannot test a guess. Keep the key out of the log pipeline, and rotate it
only when you accept that values from before and after the rotation stop linking. Issuers stay in
clear: they name an IdP, not a person.

## 5. Correlating an approval

The user's approve or deny happens at the IdP. The gateway never sees the CIBA `auth_req_id` or
the decision itself. agent-approval writes `details.approval.request_hash`, which is
`sha256:` over the canonical JSON of the authorization detail being asked for: the type, the
configured details and the `bindFields` values. It is set on the challenge and on the approved
retry of the same request. Equal hashes for the same `actor` and `on_behalf_of` pair "asked" with "granted"; the hash alone is the same for anyone making an identical request. A challenge without a later
grant within the IdP's `expires_in` was denied, expired, or abandoned; the IdP's own audit log
says which. The hash is a correlation id, not a secret: request values with few possibilities can
be guessed from it.

## 6. Running it in production

1. **Events.** Turn on `authorization.allowed` where a standard requires logging successful access:
   PCI DSS 4.0 req. 10.2.1 (all access to cardholder data), OWASP ASVS 5.0 V16 at level 3, and
   NIST SP 800-53 AU-2 where the organisation selects it. Expect one record per allowed request.
2. **Retention.** PCI DSS 10.5.1 requires at least 12 months, with the last 3 months available
   immediately. Use that as the floor unless your own policy is stricter. With
   `max_backups = 0`, the gateway never deletes a rotated file: ship each file off the host, then
   delete it. With `max_backups > 0`, the gateway deletes the oldest files and reports them as
   `rotated_out` losses.
3. **Clock.** `time` comes from the host clock. Run NTP or chrony on every gateway host, as PCI
   DSS 10.6 and AU-8 require.
4. **Integrity.** The gateway does not sign or chain records. Make them tamper-evident where
   they land, for example with WORM or object-lock storage, or a SIEM with immutable indexes.
   Restrict read access to the audit stream; it is more sensitive than the access log.
5. **Loss.** The audit log never blocks or fails a request. When it cannot keep up, it drops
   records and says so in three places: the `policy_engine_audit_log_dropped_total{sink,reason}`
   metric, an `audit.records_dropped` record, and a rate-limited warning. Drop reasons are
   `queue_full`, `write_failed`, `send_failed`, `rejected` (an OTLP collector accepted the
   request but reported records rejected), `serialize_failed`, `shutdown`, `rotated_out`
   (file sink pruning) and `decision_limit` (sink `policy`: a policy recorded more than 8
   decisions in one invocation). Alert on every one of them (§7).

## 7. Alert rules (Prometheus)

```yaml
groups:
  - name: gateway-audit-log
    rules:
      - alert: GatewayAuditRecordsDropped
        expr: sum by (instance, sink, reason) (increase(policy_engine_audit_log_dropped_total[5m])) > 0
        labels: {severity: critical}
        annotations:
          summary: "Audit records lost on {{ $labels.instance }} ({{ $labels.sink }}: {{ $labels.reason }})"
      - alert: GatewayAuditLogSilent
        # Decisions are being made, but no audit record has been written for 15 minutes.
        expr: |
          sum by (instance) (increase(policy_engine_authorization_decisions_total[15m])) > 0
          unless sum by (instance) (increase(policy_engine_audit_log_written_total[15m])) > 0
        labels: {severity: warning}
        annotations:
          summary: "Gateway {{ $labels.instance }} makes decisions but writes no audit records"
```

`GatewayAuditLogSilent` is expected to fire when `events` excludes every decision that occurred,
for example when only `authorization.allowed` traffic happens but `authorization.allowed` is off. Scope it to the
events you enabled, or drop it in that setup.

## 8. Mapping to OCSF and ECS

| This record | OCSF 1.x API Activity (6003) / Authorize Session | ECS |
|---|---|---|
| `time` | `time` | `@timestamp` |
| `event.id` | `metadata.uid` | `event.id` |
| `event.name` | `activity_name` / `type_uid` | `event.action` |
| `schema.version` | `metadata.extensions` (vendor) | `labels.schema_version` |
| `observer.*` | `metadata.product` (`name`, `version`), `device.hostname` | `observer.name`, `observer.version`, `host.name` |
| `outcome.result` | `status` (`allowed` → Success, `denied` → Failure), `disposition` | `event.outcome` (`success`, `failure`; `challenged` → `unknown`) |
| `outcome.reason` | `status_detail` | `event.reason` |
| `actor` | `actor.user` / `actor.app_name` | `user.name` / `user.id` |
| `on_behalf_of` | `actor.invoked_by` | `user.effective.id` |
| `actor_chain` | `actor.authorizations` (no direct equivalent) | `labels` |
| `source.address` | `src_endpoint.ip` | `source.ip` |
| `target.*` | `api.service.name`, `api.operation`, `http_request.http_method` | `url.path` (template), `http.request.method`, `service.name` |
| `policy.*` | `policy.name`, `policy.version` | `rule.name`, `rule.version` |
| `trace_id`, `span_id` | `metadata.correlation_uid` | `trace.id`, `span.id` |
| `request.id` | `api.request.uid` | `http.request.id` |

This table is mapping guidance for a pipeline to implement, written against OCSF 1.x and ECS 8.x;
no conformance test checks it, so validate it against the schema versions your SIEM uses.
OCSF has no field for a delegation chain. `on_behalf_of` maps most closely to `invoked_by`, and
the chain itself stays in an extension. Map the delegation fields explicitly, so the agent never
ends up being treated as the user.

## 9. Not done, and why

| Item | Why not now |
|---|---|
| Python policies recording decisions | The Python SDK has no `RecordDecision`. A Python policy's 401 or 403 authentication or authorization fault is still audited (the engine derives the decision from the fault); its allows are not |
| A fail-closed mode (refuse requests when the audit log cannot write) | An availability trade-off for the operator, with its own failure modes (a slow collector stops traffic). It needs a design and a product decision |
| Signed records or hash chains | Tamper evidence belongs to the storage (§6, item 4). In-gateway chaining needs key management and a verifier |
| `approval.denied` and `approval.expired` events | The gateway never sees the user's decision; the IdP's audit log records it (§5) |
| The IdP's `auth_req_id` in the record | Not visible to the gateway; `approval.request_hash` stands in for it |
| Agent blueprint or registration id | Not in tokens today; add it once the IdP issues it as a claim |
| Redacted request path | `http.route` (the template) identifies the operation without parameter values |
| Audit of gateway configuration changes | A gateway-controller concern (management API writes), outside the policy engine's decision log |
| A verified client address | Needs the gateway to expose Envoy's `use_remote_address` / trusted-hops settings (it exposes neither today). Until then `source.address` is the address the request claims (§2) |
| Project, environment, authentication method, token id | Not on the decision path today; add when the engine resolves them per request. The response status is not known when a policy decides, so it stays in the analytics event and traffic log (join on `request.id`) |
| A durable local spool (no loss when the collector is down for long) | Best-effort with detectable loss is the contract (§1, §6 item 5). A spool is the next step for deployments that need stronger delivery |
