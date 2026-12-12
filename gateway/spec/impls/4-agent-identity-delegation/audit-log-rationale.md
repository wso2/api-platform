# Why authorization decisions get their own audit stream

> **Superseded (D28 in [spec.md](spec.md)).** The separate audit log was removed: authorization decisions are reported on the decision metric, policy spans, analytics and the traffic log only. This document is kept as background.

For the design review. The record format itself is in [audit-record.md](audit-record.md).

## 1. The question

Before this work the gateway already had several per-request outputs. The team will reasonably ask
why authorization decisions do not simply go into one of them.

| Existing output | What it is for | Why it is not the audit log |
|---|---|---|
| Traffic log (`[traffic_logging]`) | Debugging: what was sent and received, optionally with bodies and headers | It is the payload log: it can hold PII from bodies, and its default sink is stdout, readable by anyone with `kubectl logs`. Its fields are chosen per deployment (toggles, `properties`, `exclude_fields`), so it is not a stable contract. One line per request |
| Analytics event (`wso2.api.transaction`) | Business analytics: usage, latency, errors; Moesif or OTLP | It goes to analytics tooling, often a third-party SaaS, with analytics retention and access. One event per request, so it holds only the last decision |
| Envoy access log | Proxy operations | Envoy cannot see which policy decided, or why |
| Application log (`slog`) | Diagnostics | Its level is configurable, and it is mixed with debug output |

The decision fields (`authorization_decision`, `authorization_reason`, `authorization_policy`) *do* reach the traffic log
and analytics as request metadata, for correlation. The audit stream is not where the data
reaches. It is the stream with the operating properties an audit trail needs.

## 2. What an audit trail needs that the existing outputs lack

1. **Separation from payload and debug logs.**
   - OWASP Logging Cheat Sheet: audit, transaction and security logs "are usually collected for
     different purposes … and this often means they should be kept separate".
   - OWASP ASVS 5.0 V16: security logs are distinct from debug logs, and are sent to a logically
     separate system (16.4.3).
   - NIST SP 800-53 AU-9: protect audit information.
2. **A versioned contract** a SIEM can parse without per-deployment mapping.
3. **One record per decision**, with the engine (not the policy) stamping who, what, policy and
   outcome. A request can have several decisions; a per-request line keeps only one.
4. **Loss that is visible in the log itself**: `started`, `records_dropped` and `stopped`
   records, not only a metric.
5. **Its own retention and access policy**: 12 months under PCI DSS 10.5.1, restricted
   readers, tamper-evident storage.

## 3. Industry examples: both sides

**Products that keep decision or audit events in their own stream:**
- Kubernetes API server audit: its own policy, schema (`audit.k8s.io`) and backends; it records
  the authorization decision as an annotation.
- AWS CloudTrail, separate from ALB, CloudFront and API Gateway access logs.
- Google Cloud Audit Logs (Admin Activity, Data Access, Policy Denied), separate from request
  logs, with their own IAM and retention.
- OPA decision logs: the closest match, since our policy engine is a decision point. Each
  decision is logged with a decision id, separately from diagnostic logs.
- Okta System Log and Keycloak user and admin events.

**Products that put the authorization result in the per-request access log instead:**
- Envoy (RBAC and ext_authz metadata in access logs).
- AWS API Gateway (access log variables).
- Apigee (MessageLogging).
- Azure API Management (resource logs, used "for auditing and troubleshooting").
- Kong (logging plugins; its "audit log" covers Admin API changes, not traffic).
- Istio's `AUDIT` action marks requests and leaves delivery to a logging provider.

**Reading of the evidence.** Proxies put decisions in the access log because the proxy is not
where decisions are made: the authorizer is external. Products where decisions *are* made (OPA,
Kubernetes, cloud control planes, IdPs) keep a decision or audit stream. Our policy engine makes
the decisions, and with agent delegation those decisions are exactly what a security reviewer
will ask about ("which agent booked this, for whom, with whose approval?"). Standards require
protected, attributable security records with their own retention. They do not require a separate
transport, so the separate stream is the stronger design, not a compliance requirement.

## 4. Independent review

An independent review with a second model (Codex, gpt-5.6-sol), given the code and the
existing outputs, reached the same verdict: *"keep a separate logical security stream and schema
… do not merge decision records into payload-bearing traffic logs."* It added one condition:
reuse a hardened common delivery library rather than maintain a second exporter. That is a
reasonable refactoring once the format settles; the audit OTLP sink is self-contained today.

The review also found defects, which are fixed and tested:
- the shutdown path could lose late records without counting them;
- an `Emit`/`Close` race;
- OTLP partial-success rejections were counted as written, and the wrong status codes were
  retried;
- equal ids from different IdPs produced equal pseudonyms;
- the policy version was the major alias (`v0`), not the implementation (`v0.3.0`);
- agent-approval did not match the configured details (an approval for `cancel` could pass `book`);
- large numbers could alias when compared as float64;
- several documentation inaccuracies.

## 5. Alternative if the team prefers one stream

Keep the audit record exactly as specified, but emit it as a predefined, versioned profile of the
traffic-log pipeline with its own sink. This keeps the contract, the separation and the loss
records. It gives up per-decision granularity unless the profile carries an array of decisions.
The cost of switching later is small, because the record builder is independent of the sinks.

## 6. Open questions for the review

| # | Question | Recommendation |
|---|---|---|
| 1 | The gateway exposes neither `use_remote_address` nor trusted-hops settings, so Envoy trusts a client's `X-Forwarded-For` and `source.address` can be spoofed at the edge. Verified on the demo: a request carrying `X-Forwarded-For: 203.0.113.99` was audited with that address | Expose the Envoy setting (a product-wide change, also relevant to IP-based rate limiting); until then the record documents the field as unverified |
| 2 | Analytics exports `actor_id` and `actor_chain` whenever present, so `enable_caller_ids = false` in the audit log does not keep agent ids out of analytics | Decide one gateway-wide identity-export setting, or keep analytics as today (it already exports the user id) and document it |
| 3 | `approval.granted` means "a token approving this request was presented", not "the user clicked approve" | Keep the name with that definition, or rename to `approval.presented` |
| 4 | Several decisions in one invocation: metrics and audit see all of them, but span attributes and analytics metadata keep the last | Accept (audit is authoritative), or limit a policy to one terminal decision |
| 5 | Python policies cannot record allow decisions | Add `record_decision` to the Python SDK before claiming "every decision" |
| 6 | Best-effort delivery with detectable loss vs a guaranteed (spooled or fail-closed) mode | Ship best-effort; design a spool for deployments that need more |
