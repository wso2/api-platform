# Moesif dashboards for model failover — sketch

Status: **sketch only.** No wiring, no code. Panels are designed against fields that exist in
the source today; each one carries the tier that says what it costs to light up.

Drafted 2026-11-20 from `policies/model-failover/{telemetry,health,classify,failover}.go`,
`common/collector/failover_flags.go`, `internal/attemptverdict/verdict.go` and the Moesif
publisher's own allowlist (`publishers/moesif.go:248-472`).

| Tier | Meaning |
|---|---|
| **T1** | Field already arrives in Moesif. Panel is buildable now. |
| **T2** | Field already reaches the publisher in `event.Properties`; needs one `metadataMap[...]` line. |
| **T3** | Field does not exist in the analytics pipeline at all. New instrumentation. |
| **T4** | Structurally cannot be a Moesif request event — see §6. |

---

## 1. The case space

Everything failover can do, enumerated. The right-hand column is the field that identifies the
case; it is what makes the case chartable at all.

### 1.1 Request outcome — five cases, mutually exclusive

Exactly one per request (`telemetry.go:40-67`), so these stack and percentage without
double-counting. This is the primary dimension of every dashboard below.

| # | Outcome | What happened | Client saw | Identified by |
|---|---|---|---|---|
| A1 | `served` | Leading target answered. No failover. | success | `failover:outcome` **T2** |
| A2 | `rescued` | A target failed, a later one answered. | **success** | `failover:outcome` **T2** |
| A3 | `exhausted` | Every target attempted, all failed. | error | `failover:outcome` **T2** |
| A4 | `unavailable` | Every candidate suspended; nothing attempted. | error | `failover:outcome` **T2** |
| A5 | `unroutable` | Ranking named only providers with no upstream here. | error | `failover:outcome` **T2** |

**A2 is the whole reason this dashboard set exists.** A rescued request is a `200` carrying the
fallback's model. Every success-rate panel in Moesif reads it as healthy — correct for the
client, wrong for operations. The provider outage is invisible without `failover:outcome`.

**A3 vs A4 must stay separate.** Indistinguishable to the client, different incidents: A3 means
the providers are failing right now, A4 means our own health tracking took the chain out of
rotation — possibly over a suspension window that is too long. Folding them hides A4 behind A3,
which is the failure mode an operator is least likely to guess at.

**A5 is a configuration error wearing a runtime error's clothes.** Fix is the routing policy's
config or the API's providers, never a suspension window.

### 1.2 Why an in-flight attempt was graded a failure

Decided at response headers (`classify.go:37`).

| # | Case | Graded? | Notes |
|---|---|---|---|
| B1 | Any 5xx | yes | Unconditional floor, not configurable — the generated retry policy retries every 5xx regardless. |
| B2 | Status in `failureConditions.statusCodes` | yes | `statusCodes` only ever ADDS non-5xx codes. |
| B3 | 4xx / auth / validation / 404 | **no** | Returned unchanged, target stays healthy. Retrying would fail identically or mask a client bug behind a second billed inference call. |
| B4 | Provisional status (chunked / `text/event-stream`) | deferred | Not graded at headers; grading moves to the verdict path (§1.3). |

B3 is worth a panel of its own: a spike in non-failover-worthy 4xx looks like "failover isn't
working" to a reader who does not know the rule.

### 1.3 Why an attempt failed AFTER committing — the verdict path

Seven Envoy response flags (`common/collector/failover_flags.go:44-72`). These describe failures
the policy cannot see from response headers, because the response was already committed.

| # | Flag | Meaning |
|---|---|---|
| C1 | `UPE` | Committed `200`, then reset mid-body. The streaming killer; FR-030n exists for it. |
| C2 | `UC` | Target closed the connection mid-exchange. |
| C3 | `UR` | Target reset the stream. |
| C4 | `UT` | The attempt's own timeout bound elapsed. |
| C5 | `UF` | Never established a connection. |
| C6 | `URX` | Chain exhausted without a target answering. |
| C7 | `UMSDR` | Stream cut at its duration cap. |

`Verdict.CommittedBeforeFailing()` (`ResponseCode` in 2xx) splits C1-C7 into "client was told
success and then the stream broke" versus "client was told the error". **That split is the single
most operationally interesting fact in the whole feature and it is currently invisible to
analytics** — see §6, case T4.

### 1.4 Suspension and recovery lifecycle

Three criteria, any one suspends (`health.go:31-34`). Log-only today (`logSuspension`,
`logRecovery` at `failover.go:772,786`) — **not in analytics at all**.

| # | Case | Fields available in the event struct |
|---|---|---|
| D1 | Suspended: `consecutive_failures` | `reason`, `observed`, `sample_size`, `duration_seconds`, `escalation_step` **T3** |
| D2 | Suspended: `error_rate` | same **T3** |
| D3 | Suspended: `latency_p95` | same **T3** |
| D4 | Recovered | `probes_required`, `suspended_for_seconds`, `escalation_step` **T3** |
| D5 | Half-open probe in flight | `Admission{Probe, ID}`, 30s lease **T3** |
| D6 | Probe unverified | `RecordUnverified` **T3** |
| D7 | Escalating backoff step N | `escalation_step` **T3** |

### 1.5 Target disposition, per request

| # | Case | Field | Tier |
|---|---|---|---|
| E1 | Attempted, served | `failover:serving_model` / `serving_provider` | **T2** |
| E2 | Attempted, failed | `failover:failed_targets` | **T2** |
| E3 | Skipped — suspended, never attempted | `failover:skipped_targets` | **T2** |
| E4 | Dropped — no cluster on this API | `failover:dropped_targets` | **T2** |
| E5 | Never reached — chain ended first | *deliberately absent* | n/a |

E3 resolves a real ambiguity: a short chain reads identically whether it was *configured* short
or *whittled down* by health. E4 is a config error that resolves only with an operator; E3
resolves itself.

E5 being absent rather than reported as a non-failure is intentional — do not design a panel
that assumes `failed + skipped + dropped + 1 == chain_length`.

### 1.6 Chain provenance

| # | Case | Field | Tier |
|---|---|---|---|
| F1 | `configured` — publisher wrote the order | `failover:ranking_source` | **T2** |
| F2 | `routing_policy` — chosen per request | `failover:ranking_source` | **T2** |

A chain that looks wrong is a different investigation depending on which it is.

### 1.7 Request-shape edge cases

| # | Case | Behaviour | Tier |
|---|---|---|---|
| G1 | Model-less request | Policy inert. On `RestApi` the re-attempt is re-pointed at the serving cluster's own `basePath`, so attempt 2 can serve a **different resource** and return 200 where the same API without the policy returns 503 — ungraded, no suspension (spec.md, FR-060 balance). | **T3** |
| G2 | Streaming response | Provisional at headers → graded via verdict path only. | **T4** |
| G3 | Same-vendor failover (model → model) | Normal path. | **T2** |
| G4 | Cross-vendor failover on `LlmProxy` | Transformer + credential per provider. | **T2** |
| G5 | Cross-vendor failover on `LlmProvider` | **Accepted limitation**, not a pending fix (decided 2026-12-01; T113 excludes `UpstreamDefinition.policies`): routed and substituted correctly, then sent the primary's wire format with no credential. Reads as the fallback's fault. Cross-vendor belongs on an `LlmProxy`. | **T3** |

G1 and G5 both produce *misleading* success/failure attribution. Any dashboard that will be
trusted needs them called out in the panel description, not just in a spec.

### 1.8 Attempt economics

| # | Case | Field | Tier |
|---|---|---|---|
| H1 | Attempts used vs chain available | `failover:attempts`, `failover:chain_length` | **T2** |
| H2 | Whole-exchange duration incl. failed attempts | `duration` | **T1** |
| H3 | Serving attempt's own backend time | `backendLatency` | **T1** |
| H4 | Per-attempt latency (attempt 1 took 8s, then we failed over) | — only the serving attempt has a real number; earlier attempts get `unknownLatency` | **T4** |

---

## 2. D1 — Failover Health (on-call)

The one screen that answers "is failover working, and is anything degrading behind a green
success rate?"

```
┌───────────────────────────────────────────────────────────────────────────────┐
│  FAILOVER HEALTH                              [API ▾] [model ▾] [window ▾]    │
├─────────────┬─────────────┬─────────────┬─────────────┬───────────────────────┤
│  RESCUED    │ EXHAUSTED   │ UNAVAILABLE │ UNROUTABLE  │  CLIENT SUCCESS       │
│   4.2 %     │   0.3 %     │    0 %      │    0        │      99.7 %           │
│  ▲ 3.1pp    │  ▲ 0.3pp    │             │ must be 0   │  ← the lie D1 exposes │
├─────────────┴─────────────┴─────────────┴─────────────┴───────────────────────┤
│  Outcome mix over time            100% stacked area, 1-min buckets            │
│    served ▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓▓             │
│    rescued      ░░░░░░░░░░░░░░░                                              │
│    exhausted            ▒▒▒                                                   │
├───────────────────────────────────┬───────────────────────────────────────────┤
│  Serving-model mix over time      │  Requested → served                       │
│  (stacked area, aiMetadata.model) │  (matrix / Sankey)                        │
│                                   │    gpt-4o   → gpt-4o        96%           │
│  a failover incident is a visible │    gpt-4o   → gpt-4o-mini    4%           │
│  step change in this chart alone  │    gpt-4o   → claude-sonnet  0.2%         │
├───────────────────────────────────┴───────────────────────────────────────────┤
│  Rescued & exhausted by API        horizontal bar, desc — who is degrading    │
└───────────────────────────────────────────────────────────────────────────────┘
```

| Panel | Viz | Dimension × measure | Source | Tier |
|---|---|---|---|---|
| Rescued % | tile + sparkline | `failover:outcome = rescued` / all | `failover:outcome` | T2 |
| Exhausted % | tile | `= exhausted` / all | ″ | T2 |
| Unavailable % | tile | `= unavailable` / all | ″ | T2 |
| Unroutable count | tile, **alarm at >0** | `= unroutable` | ″ | T2 |
| Client success rate | tile | 2xx / all | status | T1 |
| Outcome mix | 100% stacked area | `outcome` × count, time | ″ | T2 |
| Serving-model mix | stacked area | `aiMetadata.model` × count, time | `aiMetadata.model` | **T1** |
| Requested → served | matrix or Sankey | `failover:requested_model` × `failover:serving_model` | both | T2 |
| Degrading APIs | bar | `apiName` × rescued+exhausted rate | `apiName` + outcome | T2 |

**Build order.** Serving-model mix is T1 — build it today. On a proxy whose configured primary is
`gpt-4o`, any share of the fallback model *is* approximately the rescue rate. It is the whole of
D1's value at zero wiring cost, and it is how you validate the T2 numbers when they arrive.

---

## 3. D2 — Provider Reliability (vendor management)

"Which providers and models actually fail, in what way, and how often?" Nothing else in the
platform answers this.

```
┌───────────────────────────────────────────────────────────────────────────────┐
│  PROVIDER RELIABILITY                                        [window ▾]       │
├───────────────────────────────────────────────────────────────────────────────┤
│  Failure leaderboard — failover:failed_targets, exploded                      │
│    openai:gpt-4o            ████████████████████  1 284                       │
│    anthropic:claude-sonnet  ██████                   312                       │
│    azure:gpt-4o             ██                        64                       │
├───────────────────────────────────┬───────────────────────────────────────────┤
│  Failure rate per target          │  Failure mode breakdown                   │
│  failed / (failed + served)       │  (T4 — see §6; today 5xx code only)       │
│  openai:gpt-4o       8.1 %        │    500  ▓▓▓▓▓▓▓▓                          │
│  anthropic:…         1.2 %        │    503  ▓▓▓▓                              │
│                                   │    529  ▓                                 │
├───────────────────────────────────┴───────────────────────────────────────────┤
│  P95 latency per serving model       line, one series per model               │
│  — plus a second series for `duration` to expose attempt overhead             │
├───────────────────────────────────────────────────────────────────────────────┤
│  Duration distribution, one serving model   histogram — BIMODAL = retries     │
└───────────────────────────────────────────────────────────────────────────────┘
```

| Panel | Viz | Source | Tier |
|---|---|---|---|
| Failure leaderboard | bar, `failed_targets` split on `,` | `failover:failed_targets` | T2 |
| Failure rate per target | table | failed_targets vs serving_model | T2 |
| Failure mode breakdown | bar | status code today; flags C1-C7 are T4 | T1 / T4 |
| P95 latency per serving model | line | `aiMetadata.model` × `backendLatency` | **T1** |
| Attempt overhead | line | `duration` − `backendLatency` | **T1** |
| **Duration histogram** | histogram | `duration`, filtered to one model | **T1** |

**The duration histogram is the cleverest T1 panel in the set.** `duration` covers the whole
exchange including failed attempts, so rescued requests sit in a second, much slower mode. A
bimodal histogram on a single serving model is your retry rate, inferred with no new field at
all. Use it as the sanity check on `failover:attempts` once that lands.

---

## 4. D3 — Suspension & Recovery (policy tuning)

"Is our health configuration right, or are we taking healthy targets out of rotation?"

Almost entirely T3 — suspension is policy-internal state, not a request event. Sketched anyway
because it is the dashboard that prevents the A4 failure mode, and because §6 says where the
parts that cannot be request events must go instead.

```
┌───────────────────────────────────────────────────────────────────────────────┐
│  SUSPENSION & RECOVERY                                       [window ▾]       │
├─────────────────────────────┬─────────────────────────────────────────────────┤
│  Suspension reason mix      │  Suspensions & recoveries over time             │
│  (pie / stacked bar)        │  (paired bars above/below axis — flapping is    │
│    consecutive_failures 62% │   immediately visible as a dense alternating    │
│    error_rate          31%  │   pattern)                                      │
│    latency_p95          7%  │                                                 │
├─────────────────────────────┴─────────────────────────────────────────────────┤
│  Skip pressure — failover:skipped_targets, exploded            [T2]           │
│  "how often was each target withheld by health while traffic flowed"          │
│    openai:gpt-4o       ████████████  842 requests saw this target skipped     │
├───────────────────────────────────┬───────────────────────────────────────────┤
│  Escalation-step distribution     │  Time-to-recover                          │
│  1 ▓▓▓▓▓▓▓▓▓▓  2 ▓▓▓▓  3 ▓  4 ·  │  P50 / P95 of suspended_for_seconds       │
│  a fat tail = chronic target      │  vs the configured suspendDuration        │
├───────────────────────────────────┴───────────────────────────────────────────┤
│  Suspended-target inventory (point in time)                  [T4 — §6]        │
└───────────────────────────────────────────────────────────────────────────────┘
```

| Panel | Source | Tier |
|---|---|---|
| Suspension reason mix | `SuspensionEvent.Reason` (log-only today) | T3 |
| Suspensions & recoveries over time | `SuspensionEvent` / `RecoveryEvent` | T3 |
| **Skip pressure** | `failover:skipped_targets` | **T2** |
| Escalation-step distribution | `EscalationStep` | T3 |
| Time-to-recover | `SuspendedForSeconds`, `ProbesRequired` | T3 |
| Suspended inventory, point-in-time | — no event exists when there is no traffic | **T4** |

**Skip pressure is the T2 proxy for this entire dashboard.** It is request-shaped, so it fits
Moesif natively, and it rises exactly when suspension is over-aggressive. Build it first and
D3's other six panels become a "nice to have" rather than a blocker.

---

## 5. D4 — Cost & Spend Impact (FinOps / product)

"What is failover costing us, and is it saving or burning money?"

```
┌───────────────────────────────────────────────────────────────────────────────┐
│  FAILOVER COST IMPACT                                        [window ▾]       │
├─────────────────────────────┬─────────────────────────────┬───────────────────┤
│  SPEND ON FALLBACKS         │  WASTED SPEND (exhausted)   │  COST PER RESCUE  │
│      $412.80  (6.1%)        │        $18.40               │     $0.038        │
│                             │  paid for, client got error │                   │
├─────────────────────────────┴─────────────────────────────┴───────────────────┤
│  Cost by serving model over time        stacked area, llmCost      [T1]       │
│  — a failover event to an expensive fallback is a visible spend step          │
├───────────────────────────────────┬───────────────────────────────────────────┤
│  Tokens vs cost by serving model  │  Cost delta: requested vs served          │
│  (grouped bar — the gap IS the    │  "what the request would have cost on the │
│   story, per the Moesif sample)   │   primary vs what it actually cost"  [T2]  │
└───────────────────────────────────┴───────────────────────────────────────────┘
```

| Panel | Source | Tier |
|---|---|---|
| Cost by serving model | `llmCost` × `aiMetadata.model` | **T1** |
| Tokens vs cost by serving model | `aiTokenUsage` + `llmCost` | **T1** |
| Spend on fallbacks | `llmCost` where `outcome = rescued` | T2 |
| Wasted spend | `llmCost` where `outcome = exhausted` | T2 |
| Cost per rescue | `llmCost` / rescued count | T2 |
| Cost delta requested vs served | needs a price lookup for the *requested* model | T3 |

**Note the direction is not always "failover costs more."** A chain from an expensive primary to
a cheap fallback saves money while degrading quality. The dashboard must not editorialise — show
the delta signed, both ways.

---

## 6. What no Moesif dashboard can cover, and why

Four structural limits. Each is a reason to send the data somewhere else, not a reason to wait.

**6.1 Post-commitment failures arrive after the event is published.** The verdict (§1.3, C1-C7)
is decoded from the access-log entry, which Envoy emits *after* the response completes. The
analytics event for that request was built at the response-body phase and has already gone. So
flags C1-C7 and `CommittedBeforeFailing()` can never retro-attach to their own request's Moesif
event. A streaming request that commits `200` and then dies is, in Moesif, a clean success —
permanently. → **Metrics (OTel counter per flag) or a separate event type. Not a Moesif panel.**

**6.2 Per-attempt latency does not exist.** Only the serving attempt has a real number; earlier
attempts get `unknownLatency` (`failover.go:447`). Access logs cannot carry per-attempt timings.
→ **Tracing. Envoy emits a child span per retry, and Jaeger is already in the demo stack.** This
is where "the primary burned 8s before we failed over" lives.

**6.3 Suspension state is not request-shaped.** A target suspended for 30s with no traffic
produces zero events. Moesif's model is one event per request, so "how many targets are
suspended right now" and "how long was X out of rotation" have no event to hang on.
→ **A gauge in OTel/Prometheus.** D3's T3 panels belong there, not here.

**6.4 One event per request, never per attempt.** `attemptRecord` is deliberately request-level
(FR-032): a request that failed over twice is one event with `attempts=3`. **Never derive attempt
counts by counting events** — sum `failover:attempts`. Any per-request measure aggregated as if
events were attempts multiplies, which is the specific way failover telemetry misleads when it is
got wrong.

---

## 7. Coverage matrix

Every case from §1 against the panel that surfaces it.

| Case | Panel | Tier |
|---|---|---|
| A1 served | D1 outcome mix | T2 |
| A2 rescued | D1 rescued tile + outcome mix; **D2 duration histogram (T1 proxy)** | T2 / T1 |
| A3 exhausted | D1 exhausted tile; D4 wasted spend | T2 |
| A4 unavailable | D1 unavailable tile; D3 skip pressure | T2 |
| A5 unroutable | D1 unroutable alarm tile | T2 |
| B1/B2 graded failure | D2 failure leaderboard | T2 |
| B3 non-failover-worthy 4xx | D2 failure-mode breakdown (needs an explicit "not graded" split) | T1 |
| B4 provisional | — see 6.1 | T4 |
| C1-C7 flags | — see 6.1 | T4 |
| D1-D3 suspension reasons | D3 reason mix | T3 |
| D4 recovery | D3 time-to-recover | T3 |
| D5/D6 probes | — see 6.3 | T4 |
| D7 escalation | D3 escalation distribution | T3 |
| E1 served target | D1 serving-model mix | **T1** |
| E2 failed targets | D2 leaderboard | T2 |
| E3 skipped targets | D3 skip pressure | T2 |
| E4 dropped targets | D1 unroutable tile + a dedicated alarm | T2 |
| F1/F2 ranking source | D1 filter / breakdown dimension | T2 |
| G1 model-less | — invisible; needs its own counter | T3 |
| G2 streaming | — see 6.1 | T4 |
| G3/G4 vendor topology | D1 requested → served Sankey | T2 |
| G5 LlmProvider cross-vendor | — misattributed as fallback failure; accepted limitation, not fixed by T113 | T3 |
| H1 attempts vs chain | D1 (new panel: attempt-count distribution) | T2 |
| H2 whole-exchange duration | D2 duration histogram | **T1** |
| H3 backend time | D2 P95 per model | **T1** |
| H4 per-attempt latency | — see 6.2 | T4 |

---

## 8. Known problems to settle before wiring

1. **`failover:serving_provider` is `""` for the primary provider.** `analytics()` sends
   `r.ServingTarget.Provider` raw, while `failed_targets` / `skipped_targets` go through
   `targetLabel()`, which maps `""` → `"default"`. The same provider is a blank dimension value
   in one field and `default` in another. Every chart gets an unlabelled bucket until this is
   normalised.
2. **`failed_targets` / `skipped_targets` / `dropped_targets` are comma-joined strings**, not
   arrays. Moesif will treat `"openai:gpt-4o,azure:gpt-4o"` as one distinct value. Either emit
   arrays or accept that the leaderboard needs splitting at query time.
3. **Failover fields land in `metadata`, not Moesif's native AI schema.** `AiContext`
   (provider/model/modelType/usage) drives the prebuilt LLM dashboard; `metadata.*` needs custom
   charts. D1-D4 are all hand-built boards — the prebuilt LLM page will never show them.
4. **Do not route any of this through `x-wso2-metadata`.** It is a raw, unmasked dump of the whole
   shared-metadata bag, containing `model_failover.chain` and `model_failover.admissions` —
   structs including probe receipts. Exporting it to a vendor is a new exposure surface, and it
   reaches only the stdout publisher regardless.
5. **`analytics()`'s doc comment is a security statement** — "nothing here is derived from the
   request body or from a header." Any field added for these dashboards must either keep that
   true or the comment and FR-034 must change with it.

---

# Appendix A — everything shareable with Moesif per request

Verified against `publishers/moesif.go`, `moesif_ai_context.go`, `moesif_a2a.go` and the
`internal/analytics/dto` structs, 2026-11-20. One `EventModel` per request.

## A.1 The envelope — 7 top-level fields

| Field | Source | Notes |
|---|---|---|
| `Request` | `EventRequestModel` | §A.2 |
| `Response` | `EventResponseModel` | §A.3 |
| `UserId` | `Properties[userID]`, else `"anonymous"` | dropped entirely when a company is set and the user is anonymous |
| `CompanyId` | `Subscription.BillingCustomerID` | set only for a paid subscription |
| `Metadata` | 38 keys | §A.5 |
| `AiContext` | native AI block | §A.4 — drives the prebuilt LLM dashboard |
| `A2a` | native A2A block | §A.4 |

## A.2 `Request` — 7 fields

`Time`, `Uri` (resource template, falling back to `apiContext + template`), `Verb`,
`ApiVersion`, `IpAddress` (`event.UserIP`), `Headers` (**gated**, §A.6), `Body` — **always
`nil`**; payloads travel in metadata instead (§A.6).

## A.3 `Response` — 3 fields

`Time` (= request time + `responseLatency`), `Status` (= `ProxyResponseCode`, what the *client*
was told), `Headers` (**gated**).

## A.4 Native blocks

**`AiContext`** — `provider` (template name mapped to Moesif's vendor vocabulary), `model`
(**the response/serving model**), `modelType` (from the GenAI operation name), `usage`
(`promptTokens`, `completionTokens`, `totalTokens`; a nil count stays nil so Moesif cannot price
it at zero, and negatives are dropped).

**`A2a`** — `operation`, `transport`, `requestType`, `protocolVersion`, `terminal`, `outcome`,
`failureOrigin`, `agentId`, `agentName`, plus nested `request` (`messageId`, `taskId`,
`contextId`, `inputPartCount`, `returnImmediately`, `historyLength`) and `response` (`isError`,
`errorCode`, `isStreaming`, `timeToFirstEventMs`, `streamDurationMs`, `taskId`, `contextId`,
`taskState`, payload type). Identifiers are bounded opaque — dropped, never truncated.

## A.5 `metadata.*` — the 38 keys, exhaustive

| Group | Keys |
|---|---|
| Identity (9) | `correlationId`, `apiId`, `apiName`, `apiVersion`, `apiContext`, `apiType`, `subType`, `projectId`, `apiResourceTemplate` |
| AI (3) | `aiMetadata` {`model`, `vendorName`, `vendorVersion`, `llmCost`}, `aiTokenUsage` {`totalTokens`, `promptTokens`, `completionTokens`, `hour`}, `llmCost` |
| Latency (5) | `responseLatency`, `backendLatency`, `requestMediationLatency`, `responseMediationLatency`, `duration` |
| Error (4) | `error` (whole `dto.Error` object: `errorCode`, `errorMessage`, `wso2ErrorCode`, `type`, `direction`, `summary`, `policy`, `policyPhase`, `source`, `originalStatus`, `guardrail`{name,action,reason}, `jsonRpcCode`), `errorType`, `errorCode`, `errorMessage` |
| Guardrails (2) | `isGuardrailHit`, `guardrailName` |
| Application (2) | `applicationId`, `applicationName` |
| Subscription (4) | `billingCustomerId`, `billingSubscriptionId`, `subscriptionStatus`, `subscriptionPlanName` |
| Payload (5) | `request_payload`, `response_payload`, `requestSize`, `responseSize`, `responseContentType` |
| Other (4) | `commonName` (mTLS peer), `isEgress`, `mcpAnalytics`, `graphqlAnalytics` |

## A.6 Gated — present only on configuration

| Data | Gate |
|---|---|
| Request/response **headers** | Only when the analytics header-filter policy is configured; it emits an already allow/deny-filtered set. Unconfigured ⇒ **no headers at all**. |
| Request/response **payloads** | Only when the payload flags are enabled on the analytics policy (`getPayloadFlags`). Raw body, unmasked. |
| `aiMetadata` / `aiTokenUsage` / `AiContext` | Only for `LlmProvider` / `LlmProxy` events. |
| `commonName` | Only on mTLS. |
| `CompanyId`, subscription keys | Only for a paid subscription. |

## A.7 Computed per request but NOT sent to Moesif

All of these already exist on the event at the publisher. This is the "one line each" list.

| Field | Where it lives | Goes to |
|---|---|---|
| **`Event.Target` — the whole block** | `analytics.go:436-443` | OTel + stdout only |
| ├ `TargetResponseCode` | ″ | the **upstream's own** status, as distinct from `ProxyResponseCode` (what the client was told). For `exhausted`, these differ — this is the field that separates them. |
| ├ `ResponseCodeDetail` | ″ | Envoy's detail string (`via_upstream`, `upstream_reset_before_response_started{…}`) — the closest thing to a failure cause available on the event. |
| ├ `Destination` | ″ | **mislabelled**: set to downstream `authority + path`, not the upstream cluster. The upstream line is commented out. Do not chart it as "which provider served". |
| └ `ResponseCacheHit` | ″ | |
| `requestModel` | `analytics.go:642` | OTel only, as `gen_ai.request.model`. **The cheapest failover win: requested-vs-served with no policy change.** |
| `API.APICreator`, `APICreatorTenantDomain` | `dto/api.go` | — |
| `API.OrganizationID`, `EnvironmentID` | `dto/extendedAPI.go` | — |
| `Application.KeyType`, `ApplicationOwner` | `dto/application.go` | — |
| `MetaInfo.RegionID`, `GatewayType` | `dto/metaInfo.go` | — |
| `Event.UserName` | `dto/event.go` | Moesif derives `UserId` from `Properties` instead |
| `Event.UserAgentHeader` | ″ | only reachable via captured headers |
| `AIUsage` (`PropKeyAIUsage`) | `analytics.go:645` | reaches `AiContext.usage`, but not `metadata` |
| **All 10 `failover:*` keys** | `event.Properties` | nothing — no allowlist entry |
| **All 10 `model_failover.*` keys** | `x-wso2-metadata` | stdout traffic log only |
| 9 auth properties (`x-wso2-auth-*`: user id, type, issuer, credential id, token id, audience, scopes, properties, authorized) | `event.Properties` | stdout CEL surface only |
| 12 fault properties (`x-wso2-fault-*`) | ″ | folded into `dto.Error` where set |

## A.8 Hard limits — per §6

Nothing below can be on the request's own event, whatever is wired.

- **Post-commitment failure** (the 7 Envoy flags, `CommittedBeforeFailing()`): the verdict is
  decoded from the access log, emitted *after* the event was built and shipped.
- **Per-attempt latency**: only the serving attempt has a real number.
- **Suspension state**: no traffic, no event.
- **Attempt-level anything**: one event per request by design (FR-032).
