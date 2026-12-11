# Audit logs

The gateway controller can record every change made through its management API: who
made it, to which resource, when, and whether it was applied. Each change becomes one
JSON line, written to any of three outputs: the controller's stdout, a file, or an HTTP
receiver such as a log collector or SIEM.

Audit logging is off by default. Its settings are under `[controller.audit]` in the
gateway configuration; `gateway/configs/config-template.toml` lists every key with its
default.

---

## Turn it on

```toml
[controller.audit]
enabled = true
outputs = ["stdout"]
```

While `enabled` is true, `outputs` must name at least one of `stdout`, `file` and
`http`. An empty list, an unknown or repeated name, or an output that cannot be built
(a file that cannot be opened, an unreadable CA file) fails startup.

With the Helm chart, set the same keys under `gateway.config.controller.audit`.

## What is recorded

A change made through the management API to any of these resources, with the
`resourceType` its record carries:

| Resource | `resourceType` |
|---|---|
| REST API | `rest_api` |
| GraphQL API | `graphql_api` |
| LLM provider | `llm_provider` |
| LLM proxy | `llm_proxy` |
| LLM provider template | `llm_provider_template` |
| MCP proxy | `mcp_proxy` |
| Agent | `agent` |
| API key | `api_key` |
| Certificate | `certificate` |
| Subscription | `subscription` |
| Subscription plan | `subscription_plan` |

`action` is `CREATE`, `UPDATE`, `DELETE`, or `REVOKE` for an API key.

Not recorded:

- Reads.
- Requests the API rejects, such as an invalid body, a resource that does not exist,
  or one that already exists.
- Changes pushed from the control plane.
- Secrets and certificate reloads.
- What a delete removes along with its resource. Deleting an API also removes its API
  keys and subscriptions; only the API's `DELETE` is recorded.

## What a record holds

```json
{"time":"2026-12-11T09:30:12.418Z","logType":"audit","id":"5c3f9a5e-8d4f-4c0e-9f62-0d0b6f1c2a71","gatewayId":"gateway-1","correlationId":"7b0e4f6a-2d7c-4a8e-b1f3-6c9d2e5a8f10","action":"CREATE","resourceType":"rest_api","resourceId":"0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b","resourceName":"orders-api-v1.0","outcome":"succeeded","performedBy":"admin"}
```

| Field | Meaning |
|---|---|
| `time` | When the change was recorded, in UTC. |
| `logType` | Always `audit`, to tell these lines apart on stdout. |
| `id` | A UUID unique to the record. Use it to drop a record an HTTP receiver got twice. |
| `gatewayId` | The gateway that recorded the change. |
| `correlationId` | The request's `X-Correlation-ID` header, cut to its first 64 bytes, or the UUID the gateway generated when the request had none. |
| `action` | `CREATE`, `UPDATE`, `DELETE` or `REVOKE`. |
| `resourceType`, `resourceId`, `resourceName` | The resource changed. |
| `outcome` | `succeeded`, or `failed` when the change could not be saved. |
| `performedBy` | The user who made the change: the basic-auth username, or the token's `sub`. |

`mask_sensitive_fields = true` writes `****` in place of `performedBy` in every output,
for outputs shipped to systems that must not hold user identities. An empty value
stays empty.

## When an output fails

An output never fails the request that made the change. At runtime, a write that fails
drops that record from that output only, and logs an error at most once every 30
seconds per output.

## The `file` output

```toml
[controller.audit.file]
path = "/app/data/logs/audit.log"
max_size_mb = 100
```

- `path` must be absolute. The directory is created `0700` and the file `0600` at
  startup. A path that is not a regular file, such as a symlink, or an existing file
  that group or others can read, fails startup.
- One writer per file. With several controller replicas, give each its own volume, or
  records are lost on rotation.
- Rotate with `max_size_mb` only. An external tool that renames or replaces the file
  leaves the controller writing to the old one.
- When the file reaches `max_size_mb`, it is renamed to `<path>.1`, replacing an earlier
  `.1`, and a new file is opened. This is a threshold, not a cap on disk use: while the
  rename fails (usually a read-only directory) the controller keeps writing to the
  unrotated file, and a record larger than the threshold still lands whole. `0` disables
  rotation and logs a warning; the maximum is `1048576` (1 TiB).

## The `http` output

```toml
[controller.audit.http]
endpoint = "https://splunk.example.com:8088/services/collector/raw?sourcetype=wso2:gateway:audit"

[controller.audit.http.auth]
type = "header"

[controller.audit.http.auth.header]
name = "Authorization"
value = '{{ env "APIP_GW_AUDIT_HEC_AUTH" "" }}'
```

Records are batched and POSTed as newline-delimited JSON, one record per line. A batch
is sent when it reaches `batch_max_events` records, `batch_max_bytes` bytes, or
`flush_interval`, whichever comes first.

### Receivers

- **Splunk HEC** (`/services/collector/raw`) and **Vector** accept the batches as they are.
- **Fluent Bit**'s `http` input needs `content_type = "application/json"`.
- **Elasticsearch and OpenSearch** `_bulk` needs an action line before each record, so
  send to them through one of the collectors above.

### Delivery

- The queue is held in memory. When `queue_capacity` records are waiting, a new record
  is dropped and the older ones are kept, so an outage longer than the queue and its
  retries can absorb loses records from this output.
- A failed POST is retried `max_retries` times, for transport errors, `429` and `5xx`
  only, with exponential backoff from `retry_backoff` plus jitter. A `429`'s
  `Retry-After` replaces the backoff, capped at 30 seconds. Other `4xx` responses are not
  retried.
- A retried batch may reach the receiver twice, for example after a timeout on a request
  it had already stored. Deduplicate on `id` if that matters.
- On shutdown the queue is flushed for up to 5 seconds, and a batch that fails then is
  not retried.
- `endpoint` must be absolute, and redirects are never followed. A plaintext `http://`
  endpoint fails startup unless `allow_insecure_transport = true`; use that only for a
  trusted collector on the same network.

### Authentication

`[controller.audit.http.auth]` sends one header with every batch. `type` selects the
scheme, and only its sub-table is read:

| `type` | Sub-table | Required | Header sent |
|---|---|---|---|
| `none` (default) | — | — | none |
| `bearer` | `bearer` | `token` | `Authorization: Bearer <token>` |
| `basic` | `basic` | `username`, `password` | `Authorization: Basic <base64(username:password)>` |
| `header` | `header` | `name`, `value` | `<name>: <value>` |

A missing required field fails startup, and so does a `basic.username` containing a
colon.

Never write a credential into the configuration file. Use an environment token with an
empty default, `'{{ env "APIP_GW_AUDIT_HTTP_TOKEN" "" }}'`: the gateway runtime reads the
same file and fails on a token it cannot resolve, and the empty default keeps it
starting while the controller still refuses an empty credential. For a scheme other than
Bearer, such as Splunk HEC, the variable holds the whole value (`Splunk <token>`).

With the Helm chart, a credential under `gateway.config.controller.audit.http.auth` must
be such a token, or the render fails. Inject the variable with
`gateway.controller.deployment.extraEnv`, for example from a Secret.

### TLS

```toml
[controller.audit.http.tls]
ca_file = "/etc/gateway-controller/audit/ca.pem"
```

TLS settings apply to an `https://` endpoint and are ignored for `http://`. `ca_file`
verifies the receiver; empty uses the system trust store. `cert_file` and `key_file`
present a client certificate for mutual TLS, both or neither, and do not replace the auth
header. `insecure_skip_verify = true` skips verifying the receiver's certificate and logs a
warning at startup. All files are read at startup.
