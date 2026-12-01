# Model failover — demo stack

A self-contained stack for showing model failover to an audience: what the gateway
does on each attempt, and how it decides.

Four scenarios, each driven by one command and narrated onto a live page as it runs.

---

## What you can point at

| Surface | URL | What it shows |
|---|---|---|
| **Dashboard** | http://localhost:8091 | One card per client request: every attempt, the model each was sent, the credential it carried, the wire shape it arrived in, and who finally served it. This is the main screen. |
| **Jaeger** | http://localhost:16686 | The same request as a trace. Each upstream attempt is its own span, so a rescued request is visibly two bars instead of one. Service `gateway-runtime`. |
| **Gateway log** | `./demo.sh logs` | **The policy's own decisions**, formatted — the chain it published, the model each attempt was given, and every suspension, skip and recovery. Three lines per request. |
| **Provider logs** | `./demo.sh logs-providers` | What each provider was actually sent, from the provider's side. |
| **OTel collector** | `./demo.sh logs-otel` | Raw OTLP — spans and the per-transaction analytics record. |
| **Everything** | `./demo.sh logs-all` | The unfiltered gateway-runtime log, when something is wrong. |

A rescued request reads like this:

```
05:31:02  "published failover chain" requested_model=gpt-4o members=2 first_model=gpt-4o
05:31:02  "substituted model for attempt" attempt=2 cluster=…demo-openai model=gpt-4o-mini
05:31:03  "request rescued by a later target" attempts=2 chain_length=2
          serving_model=gpt-4o-mini failed_targets=default:gpt-4o
```

and a circuit-breaker run adds:

```
"target suspended"  model=gpt-4o reason=consecutive_failures observed=2 duration_seconds=30
"published failover chain"  members=1          ← the chain is SHORTER now
"served by the leading target"  attempts=1 skipped_targets=default:gpt-4o
"target recovered"  model=gpt-4o probes_required=2 suspended_for_seconds=30
```

### One thing the telemetry does *not* carry

The policy produces rich per-request metadata — `failover:outcome`,
`failover:failed_targets`, `failover:serving_provider`, `failover:attempts` — but
**none of the analytics publishers pass it through.** `otel.go`, `log.go` and
`moesif.go` each map a fixed field set, with no arbitrary-metadata passthrough, so
that data stops at the publisher boundary.

The OTLP records the collector prints are therefore ordinary transaction records
(status, latency, API, operation). The failover detail lives in the dashboard and in
the gateway's own logs instead. Worth knowing before someone asks why the span
attributes look thin.

---

## Running it

`demo.sh` works from any directory — it resolves its own location — but the
simplest thing is to run it from its own folder:

```bash
cd <repo>/gateway/demo/model-failover

./demo.sh up            # start everything, deploy all four scenarios
./demo.sh all           # run every scenario in order (~1 min, incl. a 30s wait)

./demo.sh same-vendor   # or drive them one at a time
./demo.sh cross-vendor
./demo.sh circuit
./demo.sh exhaustion

./demo.sh reset         # providers healthy, dashboard cleared
./demo.sh down          # stop and remove
```

The stack needs gateway images, and uses the `:latest` tags that a normal build
produces — so there is nothing to configure:

```bash
cd gateway && make build      # once; tags gateway-runtime:latest and gateway-controller:latest
```

To run against a specific version or the IT coverage pair instead:

```bash
GW_RUNTIME_IMAGE=ghcr.io/wso2/api-platform/gateway-runtime:<version> \
GW_CONTROLLER_IMAGE=ghcr.io/wso2/api-platform/gateway-controller:<version> \
  ./demo.sh up
```

Ports are offset from the IT stack's where they would clash, so both can run at once
— except the gateway's own `8080`/`9090`/`9901`, which are shared. Stop the IT stack
first.

---

## The scenarios

### 1. Same-vendor — `./demo.sh same-vendor`

`gpt-4o` falls back to `gpt-4o-mini` **on the same provider**. An ordinary
cost-control chain.

Both members resolve to the *same cluster*, which is the point: it is the shape that
proves the per-attempt model lookup is **positional**. Keyed by cluster, the two
members collapse onto one entry and attempt 2 re-sends attempt 1's request to the
same place — a failover that isn't one.

Watch for: the `model sent` column differing between the two rows while `provider`
stays the same.

> The mock fails *only* `gpt-4o`, leaving `gpt-4o-mini` healthy on the same process.
> A whole-provider switch could not show this, because attempt 2 would fail too.

### 2. Cross-vendor — `./demo.sh cross-vendor`

The fallback is a different vendor. Three things change for attempt 2 and only
attempt 2:

- **the model** — substituted by the failover policy at the per-attempt position
- **the wire shape** — rewritten by that provider's transformer on the way out, and
  rewritten *back* on the way in by the response unwind
- **the credential** — appended last to that provider's own per-attempt chain, so no
  author-written policy ever observes it

Watch for: the `wire shape` column reading `anthropic` on row 2 while the client
still receives OpenAI shape. The dashboard flags a mismatch between a provider's
vendor and the shape it was sent — that is what a missing transformer looks like.

Runs a healthy baseline request first, so the audience sees the one-attempt case
before the two-attempt one.

### 3. Suspension and recovery — `./demo.sh circuit`

Two consecutive failures suspend the primary for 30 seconds.

The visible difference between *failing over* and *having already learned*: while
suspended, the attempt count drops from **2 to 1**. The policy drops the target
before publishing the chain, so the dead provider is not dialled at all.

Then it comes back — but not to full traffic. The window ending moves it to
**half-open**: admitted one request at a time until two succeed in a row. Without
that, a window ending would restore it to its full share in one step and nothing
would find out it was still broken until the next failure.

Includes a real 30-second wait. Talk over it — it's a good moment for the backoff
explanation (the next suspension is 60s, then 120s, up to the cap).

### 4. Chain exhaustion — `./demo.sh exhaustion`

Every target down. The client gets the **gateway's own** error, not the last
provider's.

Watch for what the body does *not* contain: no provider name, no upstream message,
no count of what was tried. A chain's membership is publisher configuration the
caller was never shown.

---

## `provider:` is optional, and that used to be a trap

A failover target may leave `provider:` off. It then means "this API's own main
upstream", which is what the cheapest useful chain looks like — two models on one
backend, for cost control.

Until 2026-11-18 that shape silently did nothing. The implicit main upstream's
cluster is named `upstream_main_<host>_<port>`, derived from the backend alone, so
every API pointing at the same backend emitted a cluster of that name — and the
snapshot merged them last-writer-wins, from a Go map. Whether that one cluster
carried the per-attempt ext_proc filter was therefore decided by iteration order,
redrawn on every deployment. With it absent nothing rewrote the model:

```
model=gpt-4o  -> 503
model=gpt-4o  -> 503   <-- attempt 2 is a byte-identical copy of attempt 1
```

Silent, too: the chain published the right members, Envoy made the right number of
attempts and the log read normally. The only outward sign was a 503 the chain
should have rescued.

The fix (FR-012j) gives an API that attaches failover an API-scoped **twin** of its
main upstream, `upstream_main_<Kind>_<uuid>`, copying its endpoints, base path, TLS
and connect timeout. Both the route and the per-attempt chain read that one name, so
they cannot disagree, and no second API can emit it. `05-provider-same-vendor.yaml`
still spells `provider:` out — it reads better in a demo — but it no longer has to.

## How the dashboard correlates attempts

Each mock provider posts an observation as it serves or fails an attempt; the driver
posts one marker per client request once it has the response. The dashboard attaches
every observation since the previous marker to the marker that follows them.

That is correlation **by order, not by request id** — deliberately. Envoy mints
`x-request-id` itself and does not hand it back to the caller, so the driver cannot
know the id its own request was given. Order is exact as long as the demo is driven
one request at a time, which is what a demo is.

If you want to drive concurrent traffic, this breaks, and the fix is to read the id
from the gateway rather than the client.

---

## The one signal the client itself gets

`x-envoy-attempt-count` is returned on the response, and the driver reads it off the
headers — that is where the dashboard's attempt count comes from.

It is the only failover evidence a caller receives, and it is deliberate: it says
*that* a retry happened, never *where*. Everything else — which provider failed, what
it said, what else was in the chain — stays inside the gateway.

---

## Files

```
docker-compose.demo.yaml   the stack
demo.sh                    the driver — every command above
config/gateway.toml        derived from it/test-config.toml; tracing ON, analytics -> OTLP
config/otel-collector.yaml traces -> Jaeger, logs -> stdout
apis/                      the providers and one LlmProxy per scenario
mock-provider/             controllable provider; reports model, credential and shape
dashboard/                 the live page
```

`handle_upstream_faults` is left at its **default (false)**, because that is the
posture a customer runs. On this path the exhaustion response is authored by the
policy's response hook, not its fault hook.

The config inherits `admin/admin` basic auth from the IT config. That is fine for a
local demo stack and is **not** a shipped default — packaged configuration ships with
zero users.
