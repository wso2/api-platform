# Policy events

A policy event records one noteworthy decision a policy made for one request. The AWS Bedrock guardrail policy writes one for every evaluation in which it blocked, anonymised, masked or restored content, and for every evaluation that failed or was bypassed. This applies to the AI Gateway and the API Gateway alike.

Events never contain request or response content, matched text, masked values, credentials or error messages. They hold types, configured names, counts and ids only.

## Where events go

Events are written whatever `policy_engine.logging.level` is, so you never need debug logging to see them. They go to the outputs you configure, and never to the container log unless you list `stdout`.

```toml
[policy_engine.policy_events]
enabled = true          # false writes nothing to the outputs
include_passes = false  # true also logs a short line for each clean pass
outputs = ["file"]      # any of "file", "otel", "http", "stdout"

[policy_engine.policy_events.file]
path = "/var/log/wso2/policy-events.log"
max_size_mb = 100       # rotates to <path>.1; the worst case is twice this
```

| Output | Behaviour |
|---|---|
| `file` (default) | One JSON line per event, in a file created `0600`. The file lives on the gateway runtime's own volume and does not outlive the pod, so collect it with a log agent if you need to keep it. Use a per-pod volume: only one gateway may write the file. |
| `otel` | OTLP/HTTP log records under the scope `wso2.policy_events`, with `eventName` set to the event name and `traceId`/`spanId` set. Configure it in `[policy_engine.policy_events.otel]`, which takes the keys of `[analytics.publishers.otel]`. |
| `http` | NDJSON batches posted to an endpoint. Configure it in `[policy_engine.policy_events.http]`, which takes the keys of `[traffic_logging.http]`. |
| `stdout` | One JSON line per event on the container log. Opt-in only. |

An output that cannot start stops the gateway runtime from starting. Writing an event never delays or fails a request: events are queued, and when the queue or an output cannot keep up, events are dropped and counted, never redirected to another output. Watch `policy_engine_policy_events_dropped_total` and, per output, `policy_engine_traffic_log_dropped_total{sink=~"policy_events_.*"}`.

In Helm, set these under `gateway.config.policy_engine.policy_events`. The chart mounts its volume at `/var/log/wso2` while the file output is selected. Add `[policy_engine.policy_events.otel]` or `[policy_engine.policy_events.http]` through `gateway.config_toml`.

## Record format

```json
{"time":"2026-12-11T09:14:03.120Z","log_type":"policy_event","event":"guardrail.evaluation",
 "request_id":"5f2c9a1e-…","api_name":"support-assistant","api_version":"v1","operation_path":"/chat/completions",
 "policy_name":"aws-bedrock-guardrail","policy_version":"v1.6.0","direction":"request",
 "trace_id":"4bf92f3577b34da6a3ce929d0e0e4736","span_id":"00f067aa0ba902b7",
 "aws":{"bedrock":{"guardrail":{"id":"gr-abc123","version":"1"}}},
 "guardrail":{"outcome":"INTERVENED","action":"MASK","matched":["pii:EMAIL=2","pii:PHONE=1"],"count":3}}
```

Every record starts with the same envelope:

| Field | Value | Present |
|---|---|---|
| `time` | when the event was recorded (UTC) | always |
| `log_type` | `policy_event` | always |
| `event` | the event name, for example `guardrail.evaluation` | always |
| `request_id` | the request id the gateway returns to callers and records in analytics | always |
| `api_name`, `api_version`, `operation_path` | the API and route | when known |
| `policy_name`, `policy_version` | the policy that reported the event | always |
| `direction` | `request` or `response` | always |
| `trace_id`, `span_id` | the request's trace and the policy's span | when tracing is on, sampled or not |

Dotted keys are nested in the JSON: `guardrail.outcome` is written as `{"guardrail":{"outcome":…}}`. Field names are stable.

### Guardrail evaluation (`guardrail.evaluation`)

`policy_name` identifies the guardrail. The `guardrail.*` fields mean the same for every guardrail policy.

| Field | Values | Present |
|---|---|---|
| `aws.bedrock.guardrail.id` | the configured guardrail id or ARN. An ARN includes the AWS account number and region. | AWS Bedrock |
| `aws.bedrock.guardrail.version` | the configured version, for example `1` or `DRAFT` | AWS Bedrock |
| `guardrail.outcome` | `INTERVENED`, `FAILED`, `BYPASSED`, `NONE` | always |
| `guardrail.action` | `BLOCK`, `ANONYMIZE`, `MASK`, `RESTORE`, `NONE` | outcome `INTERVENED` |
| `guardrail.matched` | `<category>:<type>=<count>`, one entry per distinct category and type | outcome `INTERVENED` with findings |
| `guardrail.count` | items redacted, masked or restored in this evaluation; `0` for `BLOCK` and `NONE` | outcome `INTERVENED` |
| `guardrail.failure` | `credentials`, `network`, `timeout`, `throttled`, `configuration`, `invalid_response`, `content_not_found`, `cancelled`, `unknown` | outcome `FAILED` or `BYPASSED` |

Outcomes and actions:

- `INTERVENED` + `BLOCK`: the caller got the guardrail error, or a guardrail error replaced the response.
- `INTERVENED` + `ANONYMIZE`: content was redacted for good. `MASK`: request content was replaced by placeholders, which are put back in the response. `RESTORE`: the response had masked values put back; `count` is how many.
- `INTERVENED` + `NONE`: the guardrail flagged content and the policy passed it on unchanged, as with PII found in a response while masking.
- `BYPASSED`: the evaluation failed and `passthroughOnError` let the content through unchecked.
- `FAILED`: the evaluation failed and the caller got the guardrail error. A request whose caller disconnected is `FAILED` or `BYPASSED` with failure `cancelled`.
- `NONE`: a clean pass. Logged only with `include_passes = true`; always added to the trace.

Matched categories: `pii` (PII type, such as `EMAIL`), `regex` (the configured regex name), `topic` (the configured topic name), `content_filter` (type and confidence, such as `VIOLENCE/HIGH`), `word` (`CUSTOM` for a custom word, or the managed list type, such as `PROFANITY`) and `grounding`. Counts are per reported occurrence, so the same value matched twice counts twice. The matched text is never written.

A streamed response is assessed in batches, and writes one event per batch it assesses, never one per chunk.

## Finding a request's events

Filter on `log_type = policy_event` and `request_id = <id>`:

```bash
grep '"request_id":"<id>"' /var/log/wso2/policy-events.log
```

The request's redaction total is the sum of `guardrail.count` over its `guardrail.evaluation` events with action `ANONYMIZE` or `MASK`. `RESTORE` counts values put back, not new redactions, so it is not part of that total.

With pass logging off (the default) and tracing off, a request the guardrail passed leaves no record, and cannot be told apart from one the guardrail never saw. Turn `include_passes` on when you need proof that a guardrail ran.

## In the trace

When tracing is enabled and the request is sampled, the policy's span (`policy.request.<policy>` or `policy.response.<policy>`) gets a span event with the event name, the policy's fields and `direction`. A `BYPASSED` or `FAILED` guardrail also sets the span attribute `wso2.guardrail.outcome`, so the step is not read as a plain pass. Trace events follow `[tracing]`, not `policy_events.enabled`.

## Reporting events from a custom policy

A policy reports an event with one call, using the `ctx` the engine passed to the current phase. The engine adds the envelope, writes the record and adds the span event.

```go
policy.RecordEvent(ctx, policy.Event{
    Name: "ratelimit.exceeded",
    Attrs: []slog.Attr{
        slog.String("ratelimit.quota", "per-consumer"),
        slog.Int("ratelimit.limit", 100),
    },
})
```

- Put your fields under your policy's own namespace. A guardrail uses the shared `guardrail.*` keys, plus its provider's namespace for provider ids.
- `Attrs` must be content-free. Put anything content-bearing in `Content`, which is never written.
- A key that collides with an envelope key is dropped.
- Set `Pass: true` for a clean pass: it is always added to the trace and logged only with `include_passes`.
- On a gateway without this feature the call does nothing.
