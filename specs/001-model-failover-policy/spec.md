# Feature Specification: Model Failover Policy

**Feature Branch**: `001-model-failover-policy`

**Created**: 2026-10-21

**Status**: Draft

**Input**: User description: "I want to design plan and implement the feature https://github.com/wso2/api-platform/issues/3356"

**Source**: [wso2/api-platform#3356 — \[Feature\]: Model Failover Policy](https://github.com/wso2/api-platform/issues/3356)


> **Reconciliation with the original design document** (composite clusters, probe recovery, per-provider upstream policies): see [`design-doc-reconciliation.md`](design-doc-reconciliation.md). It records what was carried in, what this spec supersedes, and three open conflicts (C1–C3) that still need a decision.


> **Agent Router comparison** (source-verified): see [`agent-router-comparison.md`](agent-router-comparison.md) — three adopted changes to filter placement, response phase and baseline state, and why their core failover mechanism is not adopted.

## Clarifications

### Session 2026-10-22

- Q: Should model failover be a capability built into each existing routing policy, or one separate policy that reads the routing policy's decision and owns the retry and health logic? → A: A separate `model-failover` policy. It works standalone with its own ordered target list, and when a routing policy is present it consumes that policy's target selection through the existing shared-metadata contract. Existing routing policies are not modified and need no re-release.
- Q: When a routing policy picked the first target and it fails, where does the next target come from? → A: Routing policies publish an **ordered preference list** of targets rather than a single winner, and failover traverses that list in order. The routing algorithm is consulted once per request, never re-run per attempt. A routing policy that still publishes only a single selection degrades gracefully to a one-element list, after which failover continues with its own configured chain.
- Q: Which routing policies should publish the ordered preference list as part of this feature? → A: `model-round-robin` and `model-weighted-round-robin` adopt the contract at launch. `llm-header-router` and `typesafe-jev-model-routing` (vendor-owned) keep publishing a single selection and compose through the graceful-degradation path until they adopt it later.
- Q: When failover is attached to the same operation as a routing policy that has its own `suspendDuration`, which health view governs? → A: The routing policy defers — it ranks over the healthy target set failover publishes, and its own `suspendDuration` becomes inert for that operation. The override is surfaced at deployment time and in telemetry rather than applied silently. `suspendDuration` keeps working unchanged when the routing policy is used without failover. **[SUPERSEDED 2026-10-29 — implemented, then reverted. Neither half survived: failover publishes no health state (FR-026 withdrawn), and the routing policy's `suspendDuration` is not overridden (FR-026a/FR-026b withdrawn). Both policies keep their own verdict and both are correct, because a routing policy only ever observes the final status of a request. See US6 acceptance scenarios 3-5 and 7.]**
- Q: Does the failover policy still need its own target list once routing policies publish one, and how do the two combine? → A: Keep one `targets` list, but make it **optional when an adopting routing policy is attached** and required otherwise. When both exist, the routing policy's published list is traversed first and failover's own targets that are not already in it follow as a last-resort tail, deduplicated. Omitting `targets` with an adopting routing policy present means the published rotation is the whole chain.
  **Superseded 2026-10-29 by FR-021/FR-021a**: configured fallbacks now take precedence over the remainder of the published list, and the chain is selected by the target actually used rather than by the requested model.
- Q: If same-request retry requires changes to the gateway's core routing configuration rather than living entirely inside the new policy, is that in scope? → A: Yes. The feature may add the missing re-dispatch capability at the gateway routing layer, recorded in the plan's Complexity Tracking table as a justified deviation from the policy-first principle. Dropping FR-008 and shipping next-request failover only is explicitly rejected — it would duplicate what the existing routing policies already do.
- Q: When failover re-attempts a request against the next target, must that attempt carry request-body changes made by other policies (PII masking, guardrails, prompt decoration) that ran before the first attempt? → A: Yes. Every attempt MUST carry all request-body mutations applied by preceding policies; equivalence of the mutated body across attempts is a required and explicitly tested property, and an attempt that cannot preserve them MUST fail rather than send the unmutated body.
- Q: Should failover re-run the policy chain for each attempt (via proxy-level re-entry) so the routing policy's full ranking is honored, with side-effecting policies executing once per client request? → A: Yes. Each attempt re-enters the chain, which honors an arbitrary per-request ranking and causes body mutations to be re-applied rather than replayed. Policies with external side effects (quota consumption, token/cost accounting, analytics, guardrail screening) execute once per client request; per-target policies (credential injection, request translation, target steering) execute per attempt. Each policy's class is declared, never inferred.
- Q: Should a target also be suspended when its failures cross a rate threshold inside a time window, in addition to the existing consecutive-failure rule? (ECI requirement 3, wso2-apim-internal#18469) → A: Yes — both criteria, either can suspend. Keep consecutive-failure counting and add a windowed rate rule with a minimum sample size, so a target failing intermittently (never producing a run of failures) is still detected.
- Q: Should latency-based suspension use an aggregate measure rather than one slow request triggering failover? (ECI requirement 4, wso2-apim-internal#18469) → A: Yes. `perAttemptTimeoutMs` continues to bound an individual request, but suspension on latency requires a percentile over the rolling window to cross a threshold, reusing the same window and minimum-sample-size machinery as the error-rate rule. A single slow request fails over; it does not condemn the target.
- Q: How should a suspended target return to service, and what brings an escalated suspension back to its base duration? → A: No probe traffic and no probing state. When the suspension expires the target returns to **full normal rotation**. If it then re-trips any suspension criterion it is suspended again for **double** the previous duration, capped at a configured maximum. The duration resets to base only after the target has stayed healthy for a configured period (`backoffResetSeconds`); a target that keeps flapping never earns the reset and keeps doubling toward the cap.
- Q: Which API kinds should be allowed to attach the model-failover policy, and must other kinds stay unaffected? → A: Any kind whose operations can resolve model targets — `RestApi` and `LlmProxy` today, and any future AI-capable kind — matching how `model-round-robin` already behaves. Attaching it where targets cannot resolve is rejected at deployment. Separately, generated configuration MUST be scoped to the operation that attaches the policy: an API of any kind that does not attach it, including one routing to the same shared provider upstream, MUST be byte-for-byte unaffected.
- Q: When the policy is attached where it cannot work, should that be rejected at deployment, or silently do nothing? → A: Fully silent no-op. Deployment succeeds, the policy is inert at runtime, and nothing is logged, counted, or surfaced. This matches every other policy in the gateway — the controller rejects no deployment today for an unresolvable policy reference — and keeps a GitOps deployment from being blocked by an environment mismatch. Schema-level errors (numeric values out of range) are still rejected, since those are malformed input rather than an environment mismatch.
- Q: Which flow should the failover policy attach to — request or response? → A: Both, for different jobs. The **request** flow is where failover happens: it resolves the chain once and publishes it, and without it there is no failover at all. The **response** flow does nothing for the current request — by then the attempt sequence is over — and exists only to grade target health for *future* requests. Because the response flow runs once and sees only the final response, it must use the upstream attempt count to attribute that outcome to the target that actually produced it.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Automatic fallback to a healthy model (Priority: P1)

An API publisher exposes an AI proxy API to internal applications. They configure an ordered list of
targets — a primary model and one or more fallbacks — on the operation. When the primary model
answers with a failure (an overload/rate-limit response, a server-side error, or a connection
problem), the gateway transparently retries the same client request against the next target in the
list and returns that target's successful answer to the calling application. The application sees a
normal successful response and never writes fallback logic of its own.

**Why this priority**: This is the whole point of the feature. Without it, every consuming
application must implement its own catch-and-retry logic. Shipping only this story already removes
that burden and keeps applications up when a single model degrades.

**Independent Test**: Configure an operation with a primary target that is forced to fail and one
healthy fallback target, send a single request, and confirm the client receives a successful
response served by the fallback target.

**Acceptance Scenarios**:

1. **Given** an operation configured with primary target A and fallback target B, **When** a request
   is sent and target A answers with a configured failure response, **Then** the gateway attempts
   target B and returns B's successful response to the client.
2. **Given** the same configuration, **When** target A answers successfully, **Then** the gateway
   returns A's response and never contacts target B.
3. **Given** an operation configured with targets A, B and C in that order, **When** A and B both
   fail, **Then** the gateway attempts C and returns its successful response.
4. **Given** an operation configured with targets A and B, **When** the gateway cannot establish a
   connection to A, A resets the connection, or A does not answer within the configured per-attempt
   time limit, **Then** the gateway treats that as a failure and attempts B.
5. **Given** an operation with failover configured, **When** a target returns a failure that is NOT
   in the configured failure conditions (for example a client-side validation error), **Then** the
   gateway returns that response to the client unchanged and does not fail over.

---

### User Story 2 - Same-model failover across provider configurations (Priority: P1)

An API publisher runs the same model in two regions through two separate provider configurations
(for example a primary region and a secondary region). They list both as targets so that a regional
outage or regional rate limit moves traffic to the other region without any change to the calling
application, and without the two regions sharing a health verdict.

**Why this priority**: Regional capacity problems and regional rate limits are the most common
real-world trigger for this feature, and the same-model case is the simplest correct behavior to
demonstrate. It is P1 alongside Story 1 because the ordered-fallback mechanism is of limited use if
targets can only be distinguished by model name.

**Independent Test**: Configure two targets that name the same model but different provider
configurations, force the first to fail, and confirm the request is served by the second with the
provider-appropriate credentials applied.

**Acceptance Scenarios**:

1. **Given** two targets naming the same model under different provider configurations, **When** the
   first fails, **Then** the gateway attempts the second using that provider configuration's own
   credentials and endpoint.
2. **Given** that configuration, **When** the first provider configuration is marked unhealthy,
   **Then** the second provider configuration's health is unaffected and it continues serving.

---

### User Story 3 - Cross-provider failover with automatic request adaptation (Priority: P2)

An API publisher wants a model from a different vendor as a last-resort fallback. They add it as a
target; the gateway applies that vendor's authentication and translates the request and response to
and from that vendor's format, so the calling application keeps using one request/response shape
regardless of which vendor ultimately served the call.

**Why this priority**: Highest-value resilience (surviving a whole-vendor outage) but it depends on
the ordered-fallback mechanism from Story 1 and on cross-vendor request adaptation, so it follows
the same-vendor cases.

**Independent Test**: Configure a primary target from one vendor and a fallback target from a
different vendor, force the primary to fail, and confirm the client receives a successful response
in the expected shape without changing its request.

**Acceptance Scenarios**:

1. **Given** a primary target on vendor X and a fallback target on vendor Y, **When** the primary
   fails, **Then** the gateway sends the request to vendor Y with vendor Y's authentication and
   request format and returns a response in the shape the client expects.
2. **Given** that configuration, **When** vendor Y serves the request, **Then** usage and cost
   attribution recorded for the call reflect vendor Y and its model, not the primary.
3. **Given** a routing policy spreading load across in-house models and a vendor Y model configured
   only on the failover policy, **When** the in-house models are healthy, **Then** vendor Y receives
   no traffic; **When** every in-house model has failed or is suspended, **Then** vendor Y serves the
   request.

---

### User Story 4 - Suspending and recovering unhealthy targets (Priority: P2)

An API publisher does not want every request paying the latency cost of trying a target that is
known to be down. After a configurable number of consecutive failures, the gateway suspends that
target for a configurable period and skips it when selecting targets. When the suspension period
ends, the target returns to normal rotation. If it fails again it is suspended for double the
previous period, up to a configured ceiling, so a persistently broken target is retried ever less
often while a recovered one is back in service immediately.

**Why this priority**: Without suspension, a sustained outage adds a failed attempt (up to the
per-attempt time limit) to every single request. Valuable, but the feature is already useful without
it, so it sits below the core fallback behavior.

**Independent Test**: Force a target to fail the configured number of consecutive times, confirm
subsequent requests skip it immediately, then make it healthy again and confirm it returns to
rotation immediately, then confirm a second failure doubles the next suspension.

**Acceptance Scenarios**:

1. **Given** a suspension threshold of N consecutive failures, **When** a target fails N times in a
   row, **Then** it is marked suspended and subsequent requests skip it without attempting it.
2. **Given** a suspended target, **When** the suspension period has not yet elapsed, **Then** normal
   traffic is not sent to it.
3. **Given** a suspended target whose suspension period has elapsed, **When** the period ends,
   **Then** the target returns to full normal rotation with no probe phase, and is restored to
   normal rotation.
4. **Given** a restored target that re-trips any suspension criterion, **Then** it is suspended again
   for **double** the previous duration, never exceeding the configured maximum.
4a. **Given** a target already suspended at the maximum duration, **When** it fails again, **Then**
   the duration stays at the maximum and does not grow further.
4b. **Given** a restored target that stays healthy for the configured reset period, **Then** its next
   suspension starts from the base duration again.
5. **Given** a target that fails fewer than N consecutive times with a success in between, **Then**
   the consecutive-failure count resets and the target is not suspended.
6. **Given** all targets in the chain are suspended, **When** a request arrives, **Then** the
   gateway returns the failover-exhausted error rather than hanging or silently returning success.

---

### User Story 5 - Observability of failover decisions (Priority: P3)

An API publisher or platform operator investigating an incident needs to see which target actually
served each request, why a failover happened, when a target was suspended or recovered, and how
often the fallback chain was exhausted — without reading application-side logs or guessing from
latency.

**Why this priority**: Essential for operating the feature in production, but the resilience benefit
lands before the telemetry does.

**Independent Test**: Drive a request that fails over, then confirm the recorded telemetry names the
attempted target, the failure reason, and the target that ultimately served the request.

**Acceptance Scenarios**:

1. **Given** a request that fails over from A to B, **Then** telemetry records that A was attempted,
   the reason A was treated as failed, and that B served the request.
2. **Given** a target that crosses the suspension threshold, **Then** a suspension record is emitted
   naming the target, and a corresponding record is emitted when it recovers.
3. **Given** a request where every target failed, **Then** an exhaustion record is emitted naming
   each target attempted and its failure reason.
4. **Given** any of the above, **Then** no credential, secret, or end-user prompt content appears in
   the emitted telemetry.

---

### User Story 6 - Load spreading and failover together (Priority: P3)

An API publisher already spreads traffic across several models with a round-robin or weighted
round-robin policy to avoid overloading any one of them. They add failover to the same operation so
that when the model picked for a given request fails, that request still completes on another target
instead of erroring — and so that a target known to be down stops receiving its share of the
distributed load entirely.

**Why this priority**: Both halves are useful on their own and ship independently; combining them is
the mature end state rather than the first slice. It is listed last because it depends on the
failover chain (Story 1) and the health tracking (Story 4) already working.

**Independent Test**: Configure an operation with both a routing policy and failover over the same
targets, force one target to fail persistently, and confirm requests still succeed by walking the
routing policy's published order, that the failing target stops being attempted once suspended even
though the routing policy keeps nominating it, and that load spreads across the remaining targets.

**Acceptance Scenarios**:

1. **Given** an operation with a routing policy over targets A, B, C and failover configured,
   **When** the routing policy publishes the ordered list [B, C, A] for a request and B fails,
   **Then** the gateway attempts C next, then A, and returns the first successful response.
2. **Given** that same request, **When** failover traverses the list, **Then** the routing policy is
   invoked only once — no re-classification, re-scoring, or re-drawn weighting occurs per attempt.
3. **Given** that configuration, **When** target B crosses the consecutive-failure threshold, **Then**
   B is suspended and is no longer attempted — including when the routing policy nominates it first,
   in which case the request leads with the next unsuspended target in the published order.
   *(Revised 2026-10-29: originally "subsequent lists published by the routing policy exclude it".
   A routing policy cannot exclude it — failover's health is private to failover, FR-026 withdrawn.
   It keeps nominating B; B simply stops being attempted. Enforced where the chain is resolved.)*
4. **Given** a weighted routing policy, **When** one target is suspended, **Then** its published
   ordering is unchanged — weights are its own concern — and the suspended target is skipped at chain
   resolution rather than removed from the ranking, so a skip costs no attempt.
   *(Revised 2026-10-29 for the same reason as scenario 3: re-normalizing weights over "the healthy
   set" required a healthy set the routing policy can no longer see.)*
5. **Given** a suspended target whose suspension expires, **When** a later request is routed to it,
   **Then** it is admitted as a half-open probe and returns to the chain once the probe succeeds. The
   routing policy was nominating it throughout and needs no signal that it is back.
   *(Revised 2026-10-29: originally "the routing policy resumes including it in published lists".)*
6. **Given** a routing policy that publishes only a single selection, **When** that target fails,
   **Then** failover continues through its own configured chain and the request still succeeds.
7. **Given** a routing policy configured with its own suspension setting and failover attached to the
   same operation, **When** a target fails, **Then** both policies keep their own health verdict and
   neither is overridden.
   *(Revised 2026-10-29: originally required failover to supersede the routing policy's setting and
   report the override, FR-026a/FR-026b — both withdrawn. The double count they guarded against does
   not occur: the downstream chain is entered once per client request, so a routing policy observes
   only the final status. A rescued request reports success and suspends nothing; a 5xx arrives only
   on a fully exhausted chain, where the target it selected did fail. Both verdicts are correct.)*
8. **Given** that same routing policy used on an operation with no failover, **Then** its suspension
   setting behaves exactly as before.
9. **Given** that configuration, **When** every target is suspended, **Then** the client receives the
   same failover exhaustion error as a failover-only configuration.

---

### Edge Cases

- **Response already started**: If the gateway has already sent response headers or any streamed
  content to the client, a later upstream failure MUST NOT trigger failover — the client is told the
  response failed rather than receiving two concatenated or interleaved answers.
- **Failure on the last target**: When the final target in the chain fails, the client receives a
  single, consistent failover-exhausted error, not the raw upstream error body.
- **Every target suspended**: Requests return the exhaustion error immediately rather than waiting
  through per-attempt timeouts.
- **Duplicate targets**: A target that appears more than once in the chain is attempted at most once
  per request.
- **A member whose hostname does not resolve** *(known limitation, measured 2026-11-05)*: the
  member's cluster is created with **zero hosts**, so Envoy answers locally with
  `no_healthy_upstream`. A local reply is not an upstream attempt, so the retry policy does not
  apply and the request is **not** failed over — the client gets a 503 even though a healthy
  fallback is configured. The policy grades that 503 like any other failure, so with the default
  `suspendAfterFailures: 1` the target is suspended and request 2 onward lead with the fallback.
  The cost is therefore one lost request per misconfigured member, self-healing, and the trigger is
  a typo or a decommissioned host rather than a runtime fault.

  Not fixed, deliberately. Deploy-time hostname resolution would have to *warn* rather than reject —
  the controller and the data plane can hold different DNS views (split horizon, separate
  namespaces), so a controller-side resolution failure is not proof the gateway cannot reach the
  host, and rejecting a deploy on a transient DNS blip is worse than the failure it prevents. A
  warning does not change runtime behaviour, so it would buy diagnosability, not correctness.
  Actually closing it would mean either making a local `no_healthy_upstream` retriable (Envoy does
  not retry what was never an attempt) or giving the policy visibility into Envoy cluster health,
  which cuts against failover's health being private to itself.
- **Single-target configuration**: A chain with one target behaves exactly like no failover — one
  attempt, response returned as-is — and is accepted, not rejected.
- **Slow primary**: A target that is reachable but far slower than the per-attempt limit is
  abandoned at the limit so the remaining targets still fit inside the client's overall timeout.
- **Request not replayable**: If the original request content is no longer available to re-send to
  the next target, the gateway returns a failure rather than sending a truncated or empty request.
- **Mutated body not preservable on a later attempt**: The attempt fails and the reason is recorded,
  rather than the fallback target receiving pre-masking or pre-guardrail content. This condition is
  never silent.
- **Response arrives after failover**: The outcome is attributed to the serving target, and every
  earlier target in the chain is recorded as failed — a client seeing `200` does not mean every
  target was healthy.
- **Attempt count missing from the response**: Treated as one attempt; only the first target is
  graded, and no failure is invented for targets that may never have been reached.
- **Policy attached to a kind with no model concept**: Deployment succeeds and the policy is inert;
  the operation behaves exactly as if no failover were attached, with no telemetry about it.
- **Some targets resolve, others do not**: The unresolvable ones are skipped and the chain is built
  from the rest; the operation still fails over across whatever resolved.
- **Two APIs sharing one provider upstream, one with failover**: The API without failover sees no
  change in routing, retries, or health handling — the shared upstream is not mutated on its behalf.
- **Quiet period with few requests**: The windowed rate rule stays inert below `minimumRequests`, so
  a target that fails one of its only two requests overnight is not suspended on a 100% error rate.
- **Both criteria trip together**: The target suspends once, not twice; the suspension record names
  the criterion that crossed first.
- **One very slow request**: Fails over so the client is served, counts toward the failure and
  latency samples, but does not on its own suspend the target (FR-018f).
- **Latency degrading below the timeout**: A target whose p95 triples while every request still
  completes under `perAttemptTimeoutMs` is suspended by FR-018e — the case a timeout-only rule never
  sees.
- **Window with zero requests**: The rate is undefined, not zero; the rule neither fires nor resets
  any state.
- **Request too large to retain for a second attempt**: Failover is unavailable for that request; the
  first target's response is returned as-is and the condition is recorded, rather than the request
  being rejected outright or silently truncated. The size ceiling is operator-configurable.
- **Attempt budget exhausted by the re-entry mechanism**: The bound on internal attempts MUST equal
  the configured chain length, so exhaustion produces the FR-014 error rather than a proxy-level
  failure the client cannot interpret.
- **Misconfigured target**: A target naming a model or provider configuration that does not exist is
  rejected at configuration time, not silently skipped at request time.
- **Client cancels mid-chain**: If the caller disconnects while a fallback attempt is in flight, the
  gateway stops the chain and does not keep attempting further targets.
- **Concurrent requests during suspension transitions**: Simultaneous requests observe a consistent
  view of a target's health; a single failure cannot be counted so many times that it skips the
  configured threshold, and a target cannot be suspended twice concurrently for the same failure.
- **Failure condition list is empty**: Transport-level failures still trigger failover; only
  response-status-based failover is disabled.
- **Layered chains that do not overlap**: When the routing policy's published list and the failover
  targets name different targets, the chain for the routing policy's FIRST target applies (FR-021a).
  If the publisher configured none for it, the request has no configured fallbacks and failover
  follows the remainder of the published list. This is valid configuration, not an error.
- **Failover targets omitted with an adopting routing policy present**: The published rotation is the
  whole chain; traversal and exhaustion behave exactly as if those targets had been restated.
- **Failover targets omitted with only a non-adopting routing policy present**: Rejected at
  deployment — a single published selection plus no configured targets is a one-element chain, which
  is failover in name only.
- **Routing policy later removed from an operation that omitted its targets**: The deployment is
  rejected by the same validation rather than silently degrading to a one-element chain.
- **Routing policy publishes an empty list**: Failover falls back to its own configured chain rather
  than failing the request, and the condition is recorded.
- **Routing policy publishes a suspended target**: Failover skips it without counting an attempt,
  rather than honoring the ranking into a known-dead target.
- **Target in both the published list and the configured chain**: It is attempted once, at its
  position in the published list, and not re-attempted when the chain is traversed.
- **Layered health settings conflict** *(revised 2026-10-29)*: When a routing policy declares its own
  suspension setting and failover is also configured, both keep their own verdict and neither is
  overridden. The two do not race: the downstream chain is entered once per client request, so a
  routing policy observes only the final status — a rescued request reports success and suspends
  nothing, and a 5xx arrives only on a fully exhausted chain, where the target it selected did fail.
- **Suspension during rotation** *(revised 2026-10-29)*: A target suspended by failover stays in the
  routing policy's rotation — failover's health is private to it — and is skipped at chain
  resolution instead. The skip costs no attempt, so the request simply leads with the next
  unsuspended target. Shares are not re-normalized: doing so would require the routing policy to see
  a healthy set it has no access to.
- **Detection lag across instances**: A target failing while several gateway instances serve the API
  is suspended by each instance separately, so a few additional failed attempts may occur per
  instance before all of them skip it. Each such request still fails over successfully.
- **Instance restart**: A restarted gateway instance begins with no health history and re-learns a
  target's state from live traffic; this costs at most the configured failure threshold in extra
  attempts and never returns an error to a client that has a healthy fallback available.

## Requirements *(mandatory)*

### Functional Requirements

**Configuration**

- **FR-001**: An API publisher MUST be able to attach failover behavior to an API operation that can
  resolve model targets
  and configure an ordered list of targets, where order expresses priority.
- **FR-001a**: That target list MUST be optional when the operation also has a routing policy that
  publishes an ordered preference list, and MUST be required otherwise. A publisher whose fallback
  chain is exactly the routing policy's rotation MUST NOT have to restate those targets.
- **FR-001b**: Fallbacks configured for the target a request is actually sent to MUST be attempted
  **before** the remainder of a published list (FR-021), and never nominated during normal routing.
  This is how a premium or cross-vendor model is kept out of rotation while remaining the first
  thing reached when its target fails.

  **Revised 2026-10-29.** These were previously a last-resort tail, reachable only after the whole
  published list was spent — which let a routing policy's ordering silently outrank a fallback the
  publisher had written deliberately.
- **FR-002**: Each target MUST identify a model, and MUST optionally identify the provider
  configuration that model is reached through, so the same model name can appear more than once
  under different provider configurations.
- **FR-003**: The publisher MUST be able to configure which response statuses are treated as
  failover-worthy, with rate-limit (429) and server-error (5xx) statuses available as selectable
  conditions. *(Amended 2026-11-16: selection ADDS to the server-error range rather than
  replacing it — see FR-003b, which makes 5xx unconditional.)*
- **FR-003b** *(added 2026-11-16)*: The set of statuses the system GRADES as failures MUST cover
  every status the generated retry policy FAILS OVER on. The configured status list MUST NOT be
  able to make the system fail over on a status it then declines to record.

  The two had drifted in one direction. The generated retry policy carries Envoy's `5xx` token
  unconditionally, so every 5xx is retried whatever the status list says; the status list,
  however, replaced the default 5xx range outright when a publisher set it. Narrowing it to
  exclude 503 therefore did not stop the failover — it only stopped part of the record of it.
  Attempts 1..N-1 were still charged, because they are charged by position and never consulted
  for status (FR-030n), while the FINAL attempt fell to the success branch. A chain ending on a
  dead provider left that provider reading as healthy, so the next request was dispatched
  straight back to it, and the suspension that the whole health subsystem exists to produce
  never arrived.

  The resolution is that the 5xx range is graded unconditionally and the configured list governs
  only non-5xx statuses, which is exactly the part of it Envoy honours as a retry trigger
  (`retriable_status_codes`). A publisher cannot switch off grading for a 5xx because a publisher
  cannot switch off failover for a 5xx; offering the first without the second was never a
  quieter target, only an inconsistent one.

  This is deliberately not resolved in the other direction. Rebuilding the trigger set so that
  `retry_on` narrows with the list would mean dropping `5xx` and `gateway-error`, which was
  assessed and rejected under T030l: it costs the most common real failure this feature exists to
  handle — a provider that accepts a request, begins inference, then dies without responding.
- **FR-004**: The publisher MUST be able to configure the number of consecutive failures that
  suspends a target, the base suspension duration, the maximum suspension duration, and the healthy
  period that resets escalation. Each MUST have a documented default, and suspension MUST be
  disableable.
- **FR-005**: The publisher MUST be able to configure a per-attempt time limit that bounds how long a
  single target may be waited on.
- **FR-005a** *(added 2026-11-05)*: Where a per-attempt bound cannot take effect because the
  route's own timeout is **terminal and no longer than it is**, the system MUST surface that at
  deployment time rather than leaving an operator to infer it from a request that died without
  failing over.

  The three timeouts do not compose the way their names suggest. The route timeout spans the whole
  request including retries, and firing it produces a local `504` that Envoy does not retry — so
  failover never engages. The per-attempt bounds are retriable and are the ones failover depends
  on. Raising a per-attempt bound to or past the route timeout therefore buys no additional time at
  all; the route timeout still ends the request first, and the only visible symptom is the absence
  of a failover the operator believed they had configured.

  Surfaced, **not rejected**: an ineffective-but-valid number is not a schema error (FR-006), and
  rejecting it would let an API-level timeout change break the deployment of an unrelated
  operation. Equality counts as ineffective, since attempt 1 begins when the request does and
  every later attempt begins later still. A route timeout explicitly set to zero disables it, which
  leaves the per-attempt bounds as the only limits and makes none of them ineffective.

  **Open, and deliberately not settled here**: whether the 60s default route timeout is the right
  ceiling for a long non-streaming completion is a product question that applies to every LLM route
  whether or not failover is attached, so it is not decided by this feature. The shipped failover
  defaults are consistent with it — `perTryIdleTimeout` is 50s, chosen to sit under 60s — so no
  deployment warns until an operator raises one past the other.
- **FR-006**: Configuration MUST be rejected at deployment time, with an actionable message, only for
  **schema-level** errors — a numeric setting outside its permitted range, or a structurally invalid
  parameter. These are malformed input, not an environment mismatch.
- **FR-006a**: A target naming a model or provider configuration that does not resolve MUST NOT be
  rejected. The target is simply unusable and is skipped; if no target resolves, the policy is inert
  (FR-030b). Deployment succeeds either way.
- **FR-006b**: A failover policy with no targets and no attached routing policy publishing an ordered
  preference list MUST likewise be accepted and inert, not rejected. The gateway rejects no
  deployment today for an unresolvable policy reference, and failover MUST NOT become the first
  policy that blocks a deployment for an environment mismatch.
- **FR-006c** *(added 2026-11-16)*: A target dropped under FR-006a MUST be reported in the
  deployment response. Accepting the deployment and saying nothing are two different decisions,
  and only the first is required.

  FR-006a and FR-006b were read as one rule and implemented as silence: the controller resolved an
  unroutable provider to `""`, dropped the target, and told no one. The operator got a successful
  deployment with a chain quietly shorter than the one they wrote, and a typo was indistinguishable
  from a deliberate environment difference. Neither requirement asks for that — both are about not
  REJECTING.

  Reported through the existing deploy-response warning channel (`status.warnings`, as mtls-auth
  and upstream-TLS already use), so the deployment still succeeds. Evaluated against the derived
  `RestApi`, which makes one implementation serve all three kinds: an `LlmProxy`'s providers and an
  `LlmProvider`'s upstreams are both lowered to `upstreamDefinitions` before the check runs. The
  predicate deciding "resolvable" MUST be the same one the transform uses to build the chain, or a
  deployment could warn about a target it kept, or keep one it warned about.
- **FR-006d** *(added 2026-11-16)*: Where a proxy DECLARES that two attached providers speak
  different wire formats and supplies no transformer to bridge them, that MUST be reported in the
  deployment response.

  This is the one cross-vendor mistake that is statically detectable, and the distinction is worth
  recording because it bounds what validation can ever do here. A proxy names each vendor: every
  attachment references an `LlmProvider` carrying a `template`, so two values the controller
  already holds can be compared. The same mistake on an `LlmProvider` — a fallback pointing at a
  foreign vendor — is NOT detectable at any price, because the fallback can only name an
  `upstreamDefinition`, which carries a URL and no vendor claim at all. A second OpenAI region and
  Anthropic are structurally identical there, so FR-006d deliberately does not extend to it.

  The baseline is the proxy's `inboundTemplate` — the format clients send — and not the primary
  provider's template, so a primary that does not itself speak the inbound format is reported too.
  A warning rather than a rejection: the transformer has always been optional, and a proxy whose
  providers share one format legitimately carries none. What was wrong was the silence. Such a
  request reaches the provider in a shape it cannot parse and is answered with a 4xx, which the
  grading path banks as a SUCCESS (a 4xx "is the client's problem"), so the member is never
  suspended and the chain keeps selecting a target that can never serve it.
- **FR-007**: The failover configuration MUST be expressible in the same declarative,
  version-controllable form as the platform's other API configuration, so it can be reviewed and
  deployed through the existing GitOps flow.

**Request-time behavior**

- **FR-008**: On a failover-worthy failure from a target, the system MUST re-attempt the client's
  original request against the next non-suspended target in configured order.
- **FR-009**: The system MUST treat connection failures, connection resets, unavailable upstreams,
  and per-attempt timeouts as failover-worthy regardless of the configured response-status list.
- **FR-009a**: **Accepted limit.** Those transport failures MUST fail over, but the system is not
  required to count them toward suspension directly. The proxy answers them itself without
  invoking the policy chain, so no policy observes them. A member that fails at transport level is
  still recorded as failed whenever a LATER member returns a real response, because the attempt
  count attributes attempts 1..N-1 as failures (FR-030f–FR-030j) — so a dead member followed by a
  healthy one does reach suspension. Only a chain whose members all fail at transport level goes
  unrecorded, where suspension would have nowhere healthier to route. This limit MUST be stated in
  the policy's own user-facing description rather than left implicit. Probe F ruled out closing it
  with proxy-level outlier detection; see `poc-results.md`.
- **FR-010**: The system MUST attempt each target at most once per request, and MUST stop when the
  configured chain is exhausted — never restarting the chain or looping.
- **FR-011**: The system MUST skip suspended targets when selecting the next target and continue to
  the following one, without treating the skip as an attempt.
- **FR-012**: When a target is reached through a different provider configuration than the previous
  attempt, the system MUST apply that provider configuration's own credentials, endpoint, and
  request/response format so the client's request and the response it receives keep a single
  consistent shape.
- **FR-012a**: Every failover attempt MUST carry the request-body modifications applied by policies
  that ran before the first attempt — masking, redaction, guardrail rewrites, prompt decoration,
  templating, compression. A fallback target MUST NOT receive content that the first target was not
  allowed to receive.
- **FR-012b**: If an attempt cannot be made with those modifications preserved, the system MUST fail
  that attempt rather than send the unmodified body, and MUST record the reason. Silently falling
  back to the client's original body is prohibited — a security control that lapses without a signal
  is worse than one that fails loudly.
- **FR-012c**: Body-mutation preservation MUST be verified by explicit tests, not assumed: at minimum
  a masking policy combined with failover, asserting that the fallback target received the masked
  content.
- **FR-012d**: Policies with external side effects — quota consumption, rate-limit counting,
  token/cost accounting, analytics emission, guardrail screening — MUST execute **once per client
  request**, regardless of how many failover attempts that request makes. A client that fails over
  three times MUST be charged, rate-limited, screened, and reported once.
- **FR-012e**: Policies whose work is target-specific — credential injection, request/response
  translation, target steering — MUST execute **per attempt**, so each attempt is correctly formed
  for the target it reaches.
- **FR-012f** *(withdrawn 2026-11-02)*: A policy no longer declares an execution class, and nothing
  refuses one at the upstream position. Where a policy runs is determined by where the publisher
  attaches it: `operationPolicies` runs once per client request, a provider's `policies` list runs
  once per attempt routed to that provider.
  The requirement was implemented and reverted. It rested on a worked example that does not hold:
  a per-provider policy was said to repeat its side effect once per attempt, but each provider's
  upstream chain runs only on attempts routed to THAT provider, so a per-provider counter counts
  one request to that provider — correct rather than duplicated. Reaching the claimed failure
  needs a request-scoped side effect deliberately placed in a provider-scoped slot, which is the
  author's error and visible in the field they wrote it under.
  Enforcement also refused 68 of 71 policies, which is evidence the default was wrong for the
  population rather than evidence the population was unsafe. What remains is documentation: both
  provider shapes describe the field as running once per upstream attempt, where a publisher reads
  it. The explicit `model-failover` refusal is unaffected — its reason is that the policy belongs
  in `operationPolicies` once, not that repeating it is unsafe.
- **FR-012g**: Internal failover attempts MUST NOT be observable to the client as separate requests,
  separate responses, or redirects. The client sees exactly one request and one response.
- **FR-013**: The system MUST NOT attempt failover once response headers or any streamed response
  content have been sent to the client.
- **FR-014**: When all targets have been attempted or skipped without success, the system MUST
  return a single, consistent error response that identifies the condition as failover exhaustion
  and MUST NOT leak upstream error bodies, credentials, or internal addresses to the client.
- **FR-015**: The response returned to the client on a successful failover MUST be a normal
  successful response for the operation, requiring no client-side change to consume.
- **FR-016**: Usage, cost, and analytics attribution for a request MUST reflect the target that
  actually served it.

**Health tracking**

- **FR-017**: The system MUST track consecutive failures and health independently per target, where
  a target is the combination of model and provider configuration, so one region's or one model's
  problems do not suspend an unrelated target.
- **FR-018**: The system MUST suspend a target once its consecutive-failure count reaches the
  configured threshold, and MUST reset that count on a successful response from the target.
- **FR-018a**: The system MUST additionally suspend a target when its failure **rate** crosses a
  configured threshold within a configured rolling time window — `errorRatePercent` over
  `windowSeconds` — so a target that fails intermittently is detected even though it never produces
  a run of consecutive failures. Failures counted are the same failover-worthy outcomes as FR-003 and
  FR-009 (configured status codes plus transport failures and per-attempt timeouts).
- **FR-018b**: The windowed rate rule MUST NOT fire below a configured `minimumRequests` sample size
  within the window. Without it, two failures out of two requests reads as a 100% error rate and
  would suspend a healthy target during quiet periods.
- **FR-018c**: The two suspension criteria are independent and either MUST be able to suspend a
  target: consecutive failures (FR-018) catches a hard-down target quickly, the windowed rate
  (FR-018a) catches sustained partial degradation. Suspending via either path produces the same
  suspended state, the same escalating suspension duration, and the same return to full rotation
  when it expires.
- **FR-018d**: Each suspension record MUST state **which** criterion fired and its observed value —
  the consecutive count, the error rate with its sample size, or the observed latency percentile —
  so an operator can tell a hard outage from intermittent degradation from creeping slowness without
  reconstructing it from raw logs.
- **FR-018e**: The system MUST additionally suspend a target when its **latency percentile** over the
  rolling window crosses a configured threshold (`p95LatencyMs` over `windowSeconds`), subject to the
  same `minimumRequests` guard as FR-018b. Latency is judged in aggregate, never from one sample.
- **FR-018f**: `perAttemptTimeoutMs` (FR-005) MUST remain a per-request bound and MUST NOT by itself
  suspend a target. One unusually slow request fails over — that request cannot wait indefinitely —
  but condemning the target requires the aggregate in FR-018e. A per-attempt timeout still counts as
  a failure toward FR-018 and FR-018a.
- **FR-018h**: Suspension counts only outcomes the policy observes: a response the provider
  actually sent, or a failure inferred from the attempt count. Transport failures are covered by
  FR-009a and are not an additional, separately configurable suspension input.
- **FR-019**: When a target's suspension period elapses, the target MUST enter a **half-open probe
  phase** rather than returning directly to full rotation. It is admitted **one request at a time**
  until `recoverAfterSuccesses` consecutive probes succeed, at which point it returns to normal
  rotation. Any failed probe re-suspends it immediately — without waiting for `suspendAfterFailures`,
  because the probe itself was the evidence.

  Revised 2026-10-28, restoring the approved design document's behaviour. An earlier revision of this
  spec returned the target to **full** rotation on expiry, on the reasoning that escalating backoff
  made a probe phase unnecessary. That reasoning was wrong, and the two mechanisms are complementary
  rather than alternatives: backoff decides *how long* a target stays out, the probe phase decides
  *how it gets back in*. Restoring at full share exposes every request dispatched between expiry and
  the next recorded failure to a target that may still be broken — a window bounded only by
  failure-detection latency, which with `perTryTimeout` unset is the whole route timeout.
- **FR-019e**: A probe slot MUST be released by a bounded lease as well as by an outcome. An outcome
  can legitimately never arrive — the request was abandoned, or the chain never reached that member —
  and without an expiry a lost outcome would hold the one-at-a-time gate shut permanently and the
  target could never recover.
- **FR-019f**: Reading a target's health MUST NOT consume a probe slot, and a half-open target MUST
  NOT be reported as healthy. Asking is not an attempt — a half-open target's single slot belongs to
  a real request, and spending it on a query would stop the target ever recovering. (This originally
  governed publication to routing policies; FR-026 withdrew that, but the rule still binds every
  read-only health query inside the policy.)
- **FR-019a**: If a restored target re-trips **any** suspension criterion (FR-018, FR-018a, FR-018e),
  the system MUST suspend it again for **double** the previous duration.
- **FR-019b**: The doubled duration MUST be capped at a configured maximum. Once at the cap, further
  failures MUST keep the duration at the cap rather than growing it.
- **FR-019c**: The suspension duration MUST reset to the base value only after the target has stayed
  healthy for a configured reset period. A target that keeps flapping never earns the reset and keeps
  doubling toward the cap; a genuinely recovered target starts from base next time.
- **FR-019d**: Each suspension record MUST state the duration applied and the escalation step that
  produced it, so an operator can see a target climbing toward the cap rather than inferring it from
  repeated records.
- **FR-020**: In this release, target health state MUST be tracked independently within each gateway
  instance. No cross-instance coordination is required, and no shared store is introduced.
- **FR-020a**: Health tracking MUST be isolated behind a single, replaceable health-state boundary so
  that a future shared/cross-instance implementation can be substituted without changing the
  publisher-facing configuration, the per-request selection semantics (FR-008 through FR-013), or the
  emitted telemetry. No configuration setting may assume instance-local storage.
- **FR-020b**: Because detection is instance-local, the documented behavior MUST state that a failing
  target is detected independently by each instance, so across N instances a target may absorb up to
  N times the configured consecutive-failure threshold before every instance suspends it. Suspension
  durations and their escalation (FR-019a through FR-019c) are likewise tracked per instance.

**Interaction with routing policies (round-robin, weighted round-robin, header-based, semantic)**

- **FR-021**: Failover MUST be configurable on an operation that also has a routing policy, and the
  two divide the decision as follows (revised 2026-10-29):
  - The routing policy chooses the **first** target. That is the decision it exists to make, and
    discarding it would silently disable load spreading.
  - The publisher's **configured fallbacks take precedence over the rest of the routing policy's
    order**. An explicitly written fallback chain is a deliberate statement about where traffic may
    go next, and a load balancer must not overrule it.
  - Whatever else the routing policy ranked follows as **further depth**, once the configured
    fallbacks are spent. Ranked targets are not discarded — the policy already judged them usable.
  - The configured target remains reachable at the tail, so the model the client asked for is never
    dropped entirely.

  Worked through: a routing policy publishes `[A, D, C]`, and the chain for the requested model is
  `A → [B]`. The result is **A, B, D, C** — when A fails the retry goes to B, the fallback the
  publisher wrote for it, not to D.

  **Superseded**: this requirement previously had the published ranking taken whole and the
  configured chain appended after it as a last-resort tail, which meant a routing policy's order
  silently overrode an explicitly configured fallback. (Which routing policies publish a list at
  launch is fixed by FR-028; those that do not are covered by FR-023.)
- **FR-021a**: The chain that applies MUST be selected by the target the request is **actually
  sent to**, never by the model the client named. A routing policy's first choice is that target;
  with no routing policy it is the requested model, because that is where the request goes by
  default.

  If the publisher configured no chain for that target and no `"*"` catch-all matches, the request
  has **no fallbacks**. A chain written for one target MUST NOT be borrowed for another: the
  publisher never said what should follow a target they did not name, and inferring it from an
  unrelated chain sends traffic somewhere nobody nominated for it.

  Where a routing policy published a ranking, the policy still publishes that ranking even when no
  configured chain matches — otherwise attaching failover would discard the routing policy's
  decision entirely. Inertness (FR-050) applies only when there is neither a matching chain nor a
  published ranking.
- **FR-022**: The routing algorithm MUST be consulted at most once per request. Failover MUST NOT
  re-run it for subsequent attempts, so a request never pays for repeated classification, repeated
  scoring, or a re-rolled weighted draw.
- **FR-023**: A routing policy that publishes only a single selection (no ordered list) MUST still
  work: failover treats it as a one-element list and continues with its own configured chain after
  it. Adoption of the ordered-list contract MUST be incremental — no routing policy is required to
  change for failover to function.
- **FR-023a**: Both metadata keys failover reads MUST be addressed generically — by the channel's
  shared convention (`selected_provider`) or by purpose (`model_routing.published_ranking`), never
  by a producing policy's name. A producer-specific address reads as *absent* for every other
  policy, and absent is a legitimate state, so the decision is discarded with no error and no log.
  Verified 2026-11-09: reading `model_roundrobin.selected_provider` silently dropped the routing
  decision of **seven of the eight** steering policies in `wso2/gateway-controllers`. The literal
  key values MUST be pinned by a test, because every other test references the constant and so
  cannot detect a rename.
- **FR-023b**: The single-selection channel carries a **provider only**. Failover MUST read it as
  "the model the client requested, at that provider", matching how every `openai-to-*` transformer
  already resolves a model (request body, then its own configured override — never from
  `selected_provider`). An empty, whitespace-only, absent or non-string value is NOT a selection and
  MUST leave the configured order untouched: a producer *deletes* the key when its choice is the
  primary provider, so empty means no steering occurred. A producer needing to name a different
  **model** MUST use the ordered list; no generic single-selection key for a model exists and none
  is to be invented.
- **FR-023c**: `model-failover`'s position in the request chain MUST be set by the control plane,
  not by the author: it is placed LAST, wherever it is written, whenever the operation resolved a
  failover configuration. An inert attachment is left where it was written, and the relative order
  of every other policy is preserved — the platform decides one position, not ordering generally.
  When the position actually changes, the controller MUST say so at generation time, so a
  deliberate arrangement is not silently rearranged.

  **Why the author cannot own this.** The engine runs every policy's `OnRequestHeaders` before any
  policy's `OnRequestBody` — two separate sweeps of the chain — and failover resolves its chain in
  the body phase. So of the eight steering policies in `wso2/gateway-controllers`, the four that
  publish in the header phase are honoured wherever they sit, and the four that publish only in the
  body phase are silently ignored if written after failover. Identical-looking configuration,
  opposite outcomes, decided by which Go interfaces a policy implements — which is not visible in
  the YAML, and which the controller cannot report either, because phases are declared by interface
  implementation rather than in the policy-definition the controller loads. Precedent: the control
  plane already positions this policy on the fault chain (`prependFailoverFaultEntry`) on the same
  reasoning, and already forces system policies to the front of every chain
  (`InjectSystemPolicies`). Position follows from what the policy is — last on the request path
  because it consumes what every earlier policy decided, first on the fault path because it writes
  a default they can reshape.

  **What this also moves, deliberately.** One list drives every phase and the response phases
  iterate it in reverse, so last-on-request is first-on-response. That is wanted: grading reads the
  upstream's own status and headers before another response policy reshapes them. The *status* is
  unaffected either way — a status rewrite propagates only in the response body phase, which runs
  after the whole header phase where grading happens — but response *headers* do propagate, and
  `content-type` is what distinguishes a provisional streamed `200` from a complete one (FR-030p).

  **It MUST be stated in the publisher-facing policy description, not only in the generation-time
  log.** The log fires after the fact, to whoever reads controller output; a publisher deciding
  where to write the policy needs to know beforehand that the choice is not theirs, and why — that
  the gateway relocates it, that writing it anywhere in `operationPolicies` is therefore equally
  correct, and that the fault-path placement is the mirror of the same rule. An undocumented
  automatic relocation reads as the platform ignoring what was written.
- **FR-024**: Once the configured fallbacks for the first target are spent, failover MUST continue
  through the remainder of the published list, in the order the routing policy ranked it. Ranked
  targets are not discarded — the routing policy already judged them usable. A target reachable
  through both sources MUST be attempted at most once per request (FR-010), at its earliest
  position in the resulting chain.
- **FR-025**: Failover MUST be the single health authority for the operation. Targets suspended
  under the failover configuration MUST be removed from the traversal regardless of where they sit
  in the routing policy's list, and MUST be skipped rather than counted as an attempt.
- **FR-026** *(withdrawn 2026-10-29)*: Failover MUST NOT publish its health state to other
  policies. Suspension is **per-instance state private to failover**, and exposing it would make a
  routing policy's behaviour depend on an internal view it cannot reason about or verify.
  The requirement originally read "failover MUST publish the current healthy target set so a
  routing policy can rank over healthy targets only". It is withdrawn for two reasons. First, it
  buys nothing: chain resolution already filters suspended targets out wherever they appear,
  including the leading one, so a suspended target is never attempted regardless of what a routing
  policy nominated. Second, it cannot be delivered as written — both policies choose in the
  request-header phase, which runs in author-written `operationPolicies` order, so a routing policy
  placed first decides before failover could have published anything.
  The information flow is **one-way by design**: a routing policy publishes its ranking, failover
  consumes it. Nothing flows back. Where a routing policy must change behaviour because failover is
  attached (FR-026a), it is told so at **deployment time** by the controller, not at request time
  through shared metadata.
- **FR-026a** *(withdrawn 2026-10-29)*: A routing policy's own suspension setting is NOT superseded
  when failover is attached. The two health views are independent and both correct, so neither
  needs to defer to the other.
  The requirement originally made the routing policy's suspension inert, on the grounds that one
  upstream failure must not count against two thresholds. It does not, in practice. The downstream
  chain is entered **once per client request** — retries re-invoke only upstream filters — so the
  status a routing policy observes is the FINAL one. A request failover rescued reports success and
  suspends nothing. A 5xx reaches the routing policy only once the whole chain is exhausted, which
  means every member failed, including the one it selected. Suspending that member is accurate, not
  a double count and not a misattribution.
- **FR-026b** *(withdrawn 2026-10-29)*: With no override to apply, there is nothing to report.
- **FR-026c**: A routing policy's own suspension setting MUST continue to behave exactly as it does
  today when that policy is used without failover. Adding failover MUST NOT invalidate, reject, or
  require editing an existing deployed configuration. *(Now trivially satisfied: with FR-026a
  withdrawn, a routing policy's suspension behaves identically either way.)*
- **FR-027** *(revised 2026-10-29)*: When every target is suspended, the operation MUST return the
  same failover exhaustion error as a failover-only configuration (FR-014). A suspended target MUST
  NOT be attempted — enforced where the chain is resolved, which filters suspended targets wherever
  they appear including the leading one, not by constraining what a routing policy may nominate.
  The original wording ("a routing policy MUST NOT nominate a suspended target") placed the duty on
  the producer, which would require it to see failover's health state. FR-026 withdrew that:
  failover's health is private, so a routing policy cannot know, and does not need to. It may
  nominate a suspended target; the target still will not be attempted.
- **FR-028**: `model-round-robin` and `model-weighted-round-robin` MUST publish an ordered
  preference list as part of this feature — round-robin ordering the full rotation from its current
  cursor, weighted ordering the targets by a weighted draw — so the layered behavior in User Story 6
  is verifiable at launch.
- **FR-029**: Routing policies that have not adopted the contract (`llm-header-router`,
  `typesafe-jev-model-routing`) MUST keep working unchanged through the single-selection degradation
  path in FR-023, and MUST NOT be required to change for this feature to ship.
- **FR-030**: Failover MUST NOT change the behavior of operations that do not configure it,
  including operations that configure a routing policy alone.

**API kind applicability and isolation**

- **FR-030a**: The policy MUST be attachable to any API kind whose operations can resolve model
  targets — `RestApi` and `LlmProxy` today, and any future AI-capable kind. There MUST NOT be a
  hard-coded kind allowlist; applicability is decided by whether targets resolve, exactly as
  `model-round-robin` behaves today.

  *(Amended 2026-11-16 — this held for the downstream half only.)* The PER-ATTEMPT chain was
  compiled inside a type switch on `LLMProxyConfiguration`, which is such an allowlist reached
  through the back door: the policy attached, validated and deployed on any kind, published its
  ranking and raised the retry budget, while the half that acts per attempt was silently absent.
  Since the per-attempt chain is the only thing that can rewrite a request between attempts —
  downstream filters run once, and Envoy re-invokes only the upstream ones — every attempt on a
  `RestApi` or `LlmProvider` carried the model the client sent, and grading, which attributes by
  POSITION, charged member N for a retry that re-ran member 1's model.

  Measured on an `LlmProvider` with a two-model chain before the fix: `x-envoy-attempt-count: 2`,
  and attempt 2 reached the upstream still asking for the chain's FIRST model. The chain walked;
  only the substitution was missing. Pinned by the IT scenario "A two-model chain attached to the
  provider itself substitutes each attempt's model".

  *(Amended again 2026-11-16 — one narrow denylist, for kinds that carry no model at all.)* The
  prohibition above is on an allowlist of kinds that MAY attach the policy, and it stands. It is
  not a prohibition on refusing a kind whose requests provably cannot carry a model AND which has
  nothing to lose by the refusal: `GraphQLApi` and `Agent`. For those, attaching model-failover
  MUST be rejected at deploy time.

  The distinction is the same one FR-006d draws. FR-006a and FR-006b protect a chain naming a
  provider absent from THIS environment — the identical configuration is correct elsewhere, so
  refusing it would make failover the one policy that blocks a GitOps rollout. A `GraphQLApi` is a
  `GraphQLApi` in every environment. Its configuration is not unresolvable, it is meaningless, and
  it is meaningless identically everywhere.

  Refusing rather than ignoring, because the policy is NOT inert there. The route still generates
  a cluster specifier and a retry policy, so every request on it is re-attempted against providers
  the publisher never chose for it, each attempt billed. FR-060 stops the policy STEERING such a
  request; only this stops the route being generated. `RestApi` is deliberately absent from the
  denylist: it proxies anything, including an LLM backend whose body does carry a model, which is
  exactly the case the no-allowlist rule exists to keep open.

  What a `RestApi` publisher gets in exchange is sharper than the general statement above, and is
  measured rather than reasoned (2026-11-18, `model_failover_other_kinds.feature`). The re-attempt
  there is not a repeat of the same request against a second copy of the same resource: the engine
  re-points every attempt at the serving cluster's own `basePath` before that attempt's chain runs,
  independently of any policy, so a fallback `upstreamDefinition` answers on ITS path. A request
  carrying no model is therefore served a DIFFERENT resource than the one it addressed — 200 on
  attempt 2, where the same API without the policy returns 503 on one attempt — ungraded, with no
  suspension and no exhaustion error, because the policy stayed inert throughout. Kept rather than
  fixed on the same balance FR-060 records: that re-attempt is also what rescues a model-less
  request whose primary is merely down.

  `Mcp` is absent too, and for a different reason worth recording, because "carries no model" was
  not sufficient to decide it. An MCP request carries no model either — its primitives are tools,
  prompts and resources — so the first test put it in the denylist. But an MCP proxy has
  `upstreamDefinitions` and NO failover mechanism of its own: `spec.resilience` carries timeouts
  only. Attaching model-failover there generates the priority groups and the retry budget, and
  although the policy goes inert at request time under FR-060, the gateway still retries one MCP
  server onto the next. That is the only endpoint failover an MCP proxy has, so refusing it would
  remove a working capability and offer nothing in its place. The test for the denylist is
  therefore narrower than "no model concept": the kind must also gain something from the refusal. The precedent for a kind-scoped
  refusal already exists in this validator — `mtls-auth` is refused outside `RestApi` on the same
  reasoning, that the policy cannot do its job there at all.

  The chains are now built in the RestAPI transform for every kind, from the resolved failover
  targets — the same list `xds.failoverTargetClusters` already attaches the upstream filter from,
  so a cluster reachable as an attempt was paying for the ext_proc round trip regardless and this
  adds policies to a call that already happens rather than a new one (FR-043). An `LlmProxy`
  replaces the map with its richer per-provider form, which carries each provider's transformer
  and credential; those have no counterpart on a single-vendor kind, where an `UpstreamDefinition`
  carries no auth field and there is nothing to translate between.
- **FR-030b**: Attaching the policy to an operation whose targets cannot resolve MUST be accepted and
  the policy MUST be **inert** — the request path behaves exactly as if the policy were absent.
  Nothing is logged, counted, or surfaced about the inert state. A kind with no model concept
  therefore deploys successfully and does nothing, consistent with every other policy in the gateway.
- **FR-030e**: Being inert MUST be indistinguishable from the policy not being attached at all: the
  same routing, the same retry behavior, the same responses, and no additional telemetry. "Inert"
  MUST NOT mean "attached but emitting errors per request".
- **FR-030c**: Generated configuration MUST be scoped to the operation that attaches the policy. An
  API that does not attach it MUST be unaffected **even when it routes to the same shared provider
  upstream** — failover MUST NOT mutate the load-balancing behavior, retry behavior, or health
  handling of any shared upstream that other APIs depend on.
- **FR-030d**: The isolation in FR-030c MUST be verified by an explicit test: two APIs sharing one
  provider upstream, one with failover attached and one without, where the second API's routing,
  retry count, and response are unchanged from a deployment with no failover anywhere.
- **FR-030r**: The policy MUST take effect when attached at the **API level** — `globalPolicies` on
  an `LlmProxy` or `LlmProvider`, `policies` on a `RestApi` — and not only in `operationPolicies`.
  A chain is keyed by the model the client asked for, never by path, so "fall back from gpt-4o
  wherever this API serves it" is the ordinary intent; per-operation attachment is the special case,
  not the base one. An API-level attachment MUST produce, on every generated route, the same route
  failover configuration, the same per-attempt upstream instance, and the same fault-chain entry
  that an operation-level attachment produces on the one route it covers. Where both levels attach
  it, the operation-level entry MUST win for that operation: the route carries one failover
  configuration, so the two cannot merge the way ordinary chain entries do.
  **FR-030b's silent-inertness rule does NOT extend to this case.** Inertness is for an environment
  mismatch — targets that cannot resolve. An API-level attachment is a correctly-formed policy at a
  supported attachment point, so it either works or is rejected at deployment with a message naming
  the working attachment point, on the same reasoning `ValidateUpstreamPolicies` already applies to
  an upstream-level attachment: the authored intent is reasonable on its face and the configuration
  would otherwise appear to work.
  **Where both attach, the API-level instance MUST be discarded from the chain, not merely
  outranked** — and the discard MUST be reported at generation time. Discarding is what makes the
  precedence effective, not a tidiness measure on top of it: at runtime the target is selected
  from the ranking the surviving policy instance publishes, not from the `priority_group` the
  route was built from, so leaving both instances in the chain leaves which chain is actually
  walked decided by execution order rather than by the configured precedence. Measured
  2026-11-11 — inverting the precedence resolution alone changed nothing observable. Two instances is not a
  cosmetic duplication: they carry different targets, resolve different chains, and both grade the
  response. Grading is not idempotent — the policy writes its "already graded" marker at the END of
  its response phase and reads it only from the fault hook — so a duplicate charges one request's
  outcome to a target's health twice, halving the effective `suspendAfterFailures`.

  **Status 2026-11-11 — IMPLEMENTED.** Before the fix, measured through the transform pipeline:
  with `model-failover` at the API level the route's failover configuration was `nil` while the
  policy was still present in the executing chain, against a populated configuration from the
  identical policy at operation level. So the policy ran, cost a gRPC round trip per request, and
  declared `RequiresRequestBody` — making every provider on the API buffer request bodies — while
  performing no failover at all, with no validation error, warning or telemetry. Resolved by
  `ResolveFailoverAttachment`, which answers "which list holds the authoritative entry" once per
  operation and feeds every consumer from it. See T095.

**Flow attachment and outcome attribution**

- **FR-030f**: The policy MUST attach to the **request** flow to resolve and publish the chain. This
  is the only point at which failover is established; the publication must happen before the proxy
  selects an upstream.
- **FR-030g**: The policy MUST also attach to the **response** flow, solely to record target health.
  The response flow MUST NOT attempt to alter routing for the current request — by the time a
  response exists, the attempt sequence has already completed.
- **FR-030h**: The response flow MUST attribute the outcome to the target that actually produced it,
  using the number of upstream attempts made. Attempts 1 through N−1 were retried and therefore
  failed; attempt N produced the response in hand. Crediting the first target for a response a later
  target produced would record a consistently failing target as healthy on every request that
  failover rescued, so it would never be suspended and every request would keep paying its failed
  attempt.
- **FR-030i**: The attempt count MUST be exposed only for operations that fail over. An operation
  without failover MUST see no additional response header or behaviour change (FR-030c).
- **FR-030j**: When the attempt count is absent or unparseable, the system MUST assume a single
  attempt. That grades only the first target and never invents failures for targets the request may
  not have reached.
- **FR-030k**: Health grading and the exhaustion response MUST continue to work when the deployment
  routes upstream failures through the **fault flow**. With that flow enabled the gateway runs a
  failing response through the fault chain *instead of* the response flow, which is precisely the
  set of responses FR-030g exists to grade — so attaching to the response flow alone leaves failover
  not degraded but inert: nothing is recorded, no target is ever suspended, and the upstream's own
  error reaches the client. The policy MUST therefore also attach to the fault flow, and MUST record
  each outcome exactly **once** however many flows a single request passes through.
- **FR-030l**: Attachment to the fault flow MUST NOT be something a publisher configures. Failover
  is declared once; the system MUST place it on the fault chain itself for any operation whose
  failover configuration resolved, and MUST NOT place it there for one where the policy is inert.
  Requiring the same policy to be listed in two separate blocks to obtain one behaviour is a
  configuration whose only symptom, when forgotten, is silence.
- **FR-030m**: On the fault flow the exhaustion response MUST be a **default** rather than a final
  word: it is applied before any fault handling the operator authored, so an operator's own entries
  may still reshape the status, body or description, and the failure recorded by telemetry is the
  one actually delivered. The status and body a client receives MUST be identical whichever flow
  produced them (FR-014).

**Observability**

- **FR-030n** *(added 2026-11-05)*: Health grading MUST account for an attempt that **fails after its
  response headers**. A response that opens `200` and is then cut mid-body is currently recorded as a
  **success**, because grading runs in the response-headers phase and the headers were fine.

  That is worse than recording nothing. The false success resets the consecutive-failure counter and
  adds a healthy sample to the error-rate window, so a provider that truncates everything is not
  merely undetected — it is **immunised**: real failures it also produces are diluted below the rate
  threshold and their counter is reset before it can trip. Measured against the shipped rules, a
  target failing 30% outright and truncating the other 70% is never suspended, while the same target
  with the truncations simply not recorded is suspended on both criteria.

  Mid-stream *retry* stays out of scope (FR-013): once bytes reach the client the attempt sequence is
  over, and Envoy closed that as won't-fix. This requirement is about the **verdict**, not the retry.
- **FR-030o** *(added 2026-11-05)*: The mechanism carrying that verdict MUST NOT depend on analytics
  or traffic logging being enabled. Envoy publishes the outcome only through its access log
  (`response_code_details: upstream_reset_after_response_started{...}`), and the gRPC access-log
  sink and its cluster are generated today only when `IsCollectorEnabled()` — analytics or traffic
  logging — **both of which default to off**. Failover is a second consumer of that sink and MUST
  provision it for itself, so that a deployment with analytics disabled grades correctly and an
  operator disabling analytics later cannot silently regress failover's health.

  The sink MUST be filtered so healthy traffic costs nothing: `AccessLog.filter` applies to the gRPC
  sink as it does to any other, and a `response_flag_filter` restricts entries to failing responses.
  The ext_proc stream is NOT an alternative — the filter defines six processing steps and has no
  stream-reset, termination or completion notification, so the engine cannot distinguish a response
  that finished from one that was cut on that channel.

  The flag set the sink admits and the set the receiving component decodes MUST be one shared
  definition, not two lists that happen to agree. A flag admitted by the sink but not decoded is a
  verdict that arrives and is silently discarded; a flag decoded but not admitted never arrives.
  Neither direction produces an error, so the agreement cannot be left to review. The set MUST be
  upstream-only: a downstream disconnect (the client closing a tab mid-stream) says nothing about
  the target and MUST NOT count against it.

  Where the receiving component cannot stand up the sink's counterpart, the consequence MUST follow
  the reason it was being started. A deployment that enabled analytics or traffic logging and cannot
  stand up their only transport MUST fail at startup; one that was provisioning the stream solely
  for failover grading MUST degrade instead — failover still functions, grading conservatively per
  FR-030p, so an unusable transport there is a reduced capability rather than grounds to refuse
  traffic.
- **FR-030q** *(added 2026-11-06)*: The verdict MUST be delivered to the policy configured on the
  route that produced it, matched **structurally** against the gateway's own route registration —
  never inferred from the upstream cluster's name. A proxied call can traverse more than one route
  internally and produce one access-log entry per hop under a single request id, so cluster-based
  attribution records one failure several times and attributes some of them to an internal hop that
  is not a failover target at all.

  Where health is keyed more finely than the cluster (a model *and* its provider, where several
  models reach one provider), the target MUST be **recorded while the request is in flight** and
  read back when the verdict arrives, never reconstructed from the verdict. A reconstructed key
  cannot distinguish "the primary provider" from a named one, so it would simply fail to match and
  grade nothing — a silent no-op rather than an error.

  Only a failure AFTER the response was committed may be graded through this path. A failure before
  commitment already reached the client as an error status and was graded by the response phase;
  grading it twice suspends a target at half the configured threshold. The verdict MUST also carry
  the attempt's real duration where a latency criterion exists: a zero sample is not neutral, it
  reads as an unusually fast response and moves a percentile the wrong way.
- **FR-030s** *(added 2026-11-15)*: The verdict MUST carry the **attempt count** the gateway
  recorded, and a policy grading by it MUST select the chain member at that position rather than by
  cluster.

  FR-030q established that the target is recorded in flight and read back, which is necessary but
  not sufficient: what the verdict presents for the read is a **cluster**, and a cluster names a
  provider. Two members on one provider differ only by model, so a cluster-keyed read charges a
  post-commitment failure on the later member to the earlier one — suspending a model that was
  never contacted, while the model that actually failed keeps its clean window and all of the
  traffic. Note the two consumers of the published chain disagreed in **opposite** directions,
  FR-057b's map keeping the last member and this one the first, so in a chain with a repeated
  provider the model that was used was never the model that was graded.

  The identity is not a new capability. The gateway's access-log entry has always carried
  `upstream_request_attempt_count` — *"number of times the request is attempted upstream"* — and
  the decoder simply did not read it. It MUST be read, surfaced on the policy-facing completion
  context, and used to index the recorded chain, with the cluster retained as a cross-check.

  A request-scoped count is sufficient to name a position because the gateway stops retrying the
  instant an attempt commits its response: a post-commitment verdict therefore always describes the
  LAST attempt, so the total equals that member's position. This is the same correspondence the
  in-flight response phase already relies on, with the commitment test filtering out the
  pre-commitment attempts that would break it.

  **Zero MUST be treated as a sentinel, not a position.** The field is omitted when the request
  never reached an upstream at all, and is absent entirely when an older gateway is paired with a
  newer policy. In both cases the policy MUST fall back to the cluster-keyed behaviour rather than
  index with it; the recorded chain MUST therefore keep both the ordered members and the
  cluster-keyed index.
- **FR-030p** *(added 2026-11-05)*: Where the outcome of an attempt cannot be verified, the system
  MUST record **nothing** rather than a success. Verified-only accounting is what removes the
  immunity described in FR-030n, and it holds whether or not FR-030o's signal is available.

  Probe accounting is carved out deliberately: a half-open probe returning clean response headers
  MUST still count toward `recoverAfterSuccesses`. Without that carve-out a target whose responses
  are all streamed could never satisfy the recovery rule and would stay suspended permanently —
  trading a false-success bug for a false-suspension one.
- **FR-031**: The system MUST record, per request, each target attempted, the reason each attempt was
  treated as a failure, and the target that ultimately served the request. Where a distribution
  policy selected the first target, the record MUST make clear which target it selected.
- **FR-032**: The system MUST emit a record when a target is suspended and when it is restored,
  naming the target and the triggering condition.
- **FR-033**: The system MUST expose counts of failover occurrences, suspensions, recoveries, and
  chain exhaustions, broken down per target, for operational dashboards and alerting.
- **FR-034**: Emitted telemetry MUST NOT contain credentials, authorization headers, or end-user
  prompt or completion content.

#### Published groups carry their clusters

- **FR-057**: A published priority group MUST carry its cluster list, not only its name. Name-only
  publication limits the reachable set to what the control plane pre-enumerated, which is the
  deploy-time constraint `priority_group` was chosen to escape — composite clusters were rejected
  precisely because configuration had to anticipate every case.
- **FR-058**: The control plane MUST therefore supply the policy with a provider-to-cluster mapping
  at deploy time. The cluster is a property of the provider, not the model, so this mapping is
  small, static, and sufficient to construct a group for any model at request time.
- **FR-057a**: Each attempt MUST send **its own member's model**, not the model the client asked
  for. Routing the attempt to the fallback provider is only half of a *model* failover: with the
  payload still naming the primary's model, the fallback is asked for a model it may not serve at
  all, and the rescue fails for a reason that looks like the fallback's fault.

  The substitution is performed by the failover policy itself, running a second time at the
  per-attempt position (FR-037) — not by the engine, which must stay ignorant of failover
  semantics, and not by the vendor transformers, which would each have to re-implement the same
  lookup. The per-attempt instance takes **no configuration**: the per-operation chain was already
  consumed by the downstream pass, so it reads the ranking that request actually installed out of
  dynamic metadata and its own target out of `wso2.attempt` (FR-037f).

  It MUST run **first** in the per-attempt chain. Everything after it — the publisher's own
  policies, the provider's transformer — reads the payload it leaves behind, and a transformer
  translating before the substitution would faithfully translate the wrong request.
- **FR-057b** *(amended 2026-11-15, superseded in part by FR-057d)*: The published ranking MUST
  carry each member's model as a sibling of the priority groups rather than a field inside them
  (the cluster specifier parses the groups, and nothing is gained by handing it a shape it did not
  ask for).

  This requirement originally said **keyed by cluster**, reasoning from FR-037f that an index into
  the ranking goes wrong the moment a member is suspended or skipped. That reasoning was sound
  about suspension and wrong about identity. A cluster names a **provider**; a chain member is a
  provider *and* a model. The moment two members share a provider — `gpt-4o` then `gpt-4o-mini` on
  one vendor, an ordinary cost-control chain — they collapse onto one key, the later overwrites
  the earlier, and the map holds one entry for two positions. Attempt 1 then asks for the LAST
  member's model: the first model is never requested, the caller is billed at a rate the
  configuration does not describe, and attempt 2 repeats attempt 1 byte for byte against the
  identical upstream, which is not a failover. FR-057d replaces the key.

  The `wso2.failover` namespace MUST therefore be forwarded to the upstream filter position. Only
  the analytics namespace was forwarded previously, which would have tied per-attempt behaviour to
  an unrelated serialisation format.
- **FR-057d** *(added 2026-11-15)*: The published models MUST be an **ordered list, positionally
  parallel to the priority groups** — entry N describes the member attempt N is routed to — and the
  per-attempt instance MUST select its entry by the attempt number the engine publishes in
  `wso2.attempt.number`, not by cluster.

  The position cannot be keyed by `(provider, model)` instead, because the model is the value being
  looked up and a lookup cannot be keyed by its own output. The attempt number is the only
  identifier available at that position that distinguishes two members on one provider, and it has
  been published on every attempt since the position existed.

  Indexing is sound here rather than a guess, and the FR-037f objection does not apply: the
  correspondence *attempt N ↔ published position N* is already load-bearing elsewhere in this
  feature — the response phase grades `chain[attempts-1]` by exactly it — and unresolvable members
  are dropped **before** publication, with their groups carrying their clusters inline, so Probe
  G's group substitution cannot make an index right about position and wrong about target.

  Three properties are required for the index to mean anything, each of which breaks it if missed:

  1. The list MUST be built in the **same pass** as the priority groups, so a member dropped for
     having no cluster leaves neither list rather than shifting one of them.
  2. A **wildcard member** (one carrying no model, whose model is whatever the client asked for)
     MUST occupy a hole in the list rather than be omitted. An omission shifts every later member
     up one, so the attempt after it substitutes its neighbour's model — a wrong model sent to a
     real provider, which is worse than not substituting.
  3. Each entry MUST carry its **cluster as a cross-check**, compared against `wso2.attempt.cluster`.
     Where they disagree the correspondence has broken, and the policy MUST decline to substitute
     and say so rather than rewrite the payload for a target it cannot identify.

  The predicate deciding whether a member is servable MUST be stated **once** and shared by the
  group builder, the servable filter and the correlation store. Three near-identical spellings
  agreed only because the controller never emits an empty cluster string; once the list is
  positional, any disagreement between them makes every later index name a different member in
  each.
- **FR-057c**: The per-attempt instance MUST be attached only to APIs that actually configure
  failover. A chain containing it declares `RequiresRequestBody`, so attaching it unconditionally
  would make every provider on every LlmProxy buffer request bodies — and pay a gRPC round trip per
  attempt — for a policy with nothing to do.
- **FR-059a**: The attempt budget MUST accommodate the longest ranking the operation can produce.
  Generating `num_retries` from the configured chain length alone caps a routing policy's ranking
  at the publisher's own chain size, silently dropping the tail. Order and length are separate
  freedoms and both are needed for FR-021.
- **FR-059**: A `"*"` member MUST resolve to a working group. Under name-only publication it cannot:
  the controller configures `t:<provider>:*` while the policy publishes
  `t:<provider>:<requested-model>`, and the names never match. This is the concrete failure FR-057
  exists to prevent.

#### Groups must cover every reachable target

- **FR-054**: The control plane MUST generate a priority group for every `(model, provider)` pair
  reachable on an operation — including every target of an attached routing policy, not only those
  listed in `model-failover`'s own parameters. Both lists are known at deploy time.
- **FR-055**: A published ranking naming a group the route does not configure MUST NOT be able to
  misroute the request. Verified by Probe G: Envoy does not skip an unresolvable name, it falls
  back to the **configured group at that position**, so a ranking of
  `[unknown, second-choice]` made three attempts against the operator's *first* configured target —
  a failing one — and never reached the healthy target the ranking preferred. The failure is
  silent: a later attempt may still return 200, so a discarded ranking leaves no signal.
- **FR-056**: Where FR-054 cannot be satisfied for a target — a routing policy nominating something
  the control plane cannot resolve to a cluster — the system MUST drop that entry from the
  published ranking rather than publish a name with no group, so position-based fallback is never
  triggered.
- **FR-056a**: A drop under FR-056 MUST be reported. The dropped entry is invisible in the
  published result — the ranking is simply shorter than the chain described it — so without a
  report an operator cannot tell a ranking that was written short from one silently truncated
  here, and when every entry drops the policy goes inert with no signal at all. The system MUST
  log the dropped targets once per request, and MUST carry them in the telemetry record in a field
  distinct from the health-skipped targets of FR-033: a skip is health withholding a usable target
  for a while and resolves itself, a drop means the target cannot be named on this API and needs
  an operator. A drop MUST NOT fail the request — a shortened chain is still a usable chain, and
  refusing would turn a naming mistake into an outage. FR-061 carves one scoped exception to
  that, for the single case where going inert does not leave the request unaffected.

#### Interaction with dynamic cluster selection

- **FR-051**: A route has exactly one cluster specifier, so failover and `cluster_header`
  (`x-target-upstream`) selection are mutually exclusive on the same route. Where an operation
  attaches failover, the `priority_group` specifier MUST own cluster selection.
- **FR-052**: A routing policy's decision MUST therefore reach the data plane as a published
  ordered ranking in `wso2.failover` metadata, not as a header naming one cluster. A header names a
  single cluster and cannot survive a retry, which is precisely what failover needs it to do.
- **FR-053**: **Known regression surface.** `UseClusterHeader` is generated for any API with
  upstream definitions or a sandbox — which includes every multi-provider LlmProxy — so attaching
  failover silently stops `x-target-upstream` taking effect for cluster selection on that
  operation. For model/provider steering this is intended (FR-052 supplies the replacement path).
  For a policy steering to an arbitrary upstream definition, no replacement path exists today. The
  system MUST NOT leave this silent: it MUST at minimum warn at generation time.
- **FR-053a** *(resolves the "SHOULD reject" of FR-053, decided 2026-11-09)*: The platform MUST NOT
  reject the combination. The replacement path does exist and needs **no change to this feature**:
  `BuildProviderClusterMap` already keys its map by **upstream definition name**, not by provider —
  `clusters[def.Name]` for every definition, plus `""` for the primary — and `Target.Provider` is
  already that same name. Measured: an `LlmProxy` with `additionalProviders[{as: chosen}]` resolved
  a steered `Target{Model: gpt-4o, Provider: chosen}` to that upstream's cluster, for a
  `(provider, model)` pair the control plane never configured as a group. (That measurement was
  taken against the legacy provider shape and is recorded as it was run; the canonical spelling of
  the same proxy is `providers: [{id: …, alias: chosen}]`, which normalises to the identical
  attachment and resolves the same way.)

  So a header-steering policy composes the moment it also writes the cross-policy
  `selected_provider` key (FR-023b) — which is the half of the pair every other steering policy in
  `wso2/gateway-controllers` already writes, and which `dynamic-endpoint` and
  `interceptor-service`'s `DynamicEndpoint` reply do not. That is a change to those policies, not
  to failover, and rejecting the combination now would have to be removed the moment either adopts
  the channel.

  Writing `selected_provider` is independently correct for those policies regardless of failover:
  without it, pairing one with any routing policy is a last-one-wins race over `UpstreamName`
  (`policy-engine internal/kernel/translator.go:378`) that leaves `selected_provider` naming the
  LOSER, so an `openai-to-*` transformer — which gates on exactly that key — can send one vendor's
  request format to a different vendor's cluster.

  **Not fixed here**, deliberately: those policies are outside this feature's scope and each needs
  its own release. Until then the generation-time warning of FR-053 is the whole mitigation, and a
  caller gets a working request served by the configured chain rather than an error.
- **FR-052a**: The published ranking needs **no new vocabulary** for upstream-definition steering.
  `{model, provider}` already addresses any upstream definition, because `provider` IS the
  definition name. A provider-only selection on an API with **no model** remains unexpressible — a
  `Target` requires a model (`Valid()`), and model-and-provider identity is load-bearing in
  `Key()`, `groupName()` and `selectChain()` — and is deliberately left so: that is model failover
  attached to an API with no models, which FR-050 already defines as a silent no-op.

#### Model-keyed fallback chains

Adopted from the original design document's parameter schema (pp. 14–16), approved at design
review. Supersedes the flat single-chain shape this spec previously described.

- **FR-045**: A policy attachment MUST be able to declare more than one chain, each keyed by the
  model the **client requested**. A publisher gives `gpt-4o` one chain and `gpt-4.1` another on the
  same operation.
- **FR-046**: A chain keyed `"*"` MUST act as the catch-all for any requested model no other entry
  names. An exact entry MUST always win over `"*"`.
- **FR-047**: A chain member whose model is `"*"` MUST pass the client's own requested model through
  unchanged — the mechanism for failing the same model over to a different provider. One health
  circuit covers every model such a member serves.
- **FR-048**: A fallback with no `provider` MUST inherit its chain's target provider, not the
  proxy's primary. Failing over to the primary from a target on another provider therefore requires
  naming the primary explicitly.
- **FR-049**: Selecting the chain requires the requested model, which is carried in the request
  body, so the policy MUST read the buffered request body. The cost of that buffering MUST be
  confined to operations that attach the policy — an operation without it MUST NOT be forced to
  buffer (FR-030b).
- **FR-050**: When the requested model matches no chain and no `"*"` catch-all exists, the policy
  MUST publish no ordering and MUST NOT treat it as an error.

  **Verified limit (2026-10-26):** publishing nothing does not make the request bypass failover.
  The generated route carries its `cluster_specifier_plugin` unconditionally, so Envoy still walks
  the route's CONFIGURED group order — in practice the first authored chain's members. Measured: a
  request for `a-model-nobody-configured` published no `wso2.failover` metadata (confirmed in the
  policy-engine log) yet still made two attempts along the configured chain.

  Making an unmatched model genuinely bypass failover would require the route to select between a
  failover and a non-failover action per request, which a route-level cluster specifier cannot do.
  Publishers who want a defined destination for unnamed models should configure a `"*"` catch-all;
  without one, the configured order applies. This MUST be stated in the policy's user-facing
  description rather than left as a surprise.

- **FR-060**: A request that names NO model at all, and for which no routing policy published a
  ranking, MUST leave the policy inert — it MUST NOT be matched against a `"*"` catch-all.

  FR-050 governs a model that WAS named and matched no chain; this governs a request that named
  none. The two are distinct and were previously conflated: the policy derives the model from the
  request body, and that derivation yields the empty string for four different situations — no
  body, a body that is not JSON, JSON carrying no `model` key, and a `model` that is not a string.
  Catch-all selection matches on any requested model including the empty one, so all four were
  absorbed by the catch-all and treated as unmatched traffic.

  A catch-all is a publisher's "send the rest here" for models they did not enumerate. It is not a
  statement that failover applies to requests with no model concept, and reading it as one has two
  consequences. On an API kind with no model concept — an A2A agent, a GraphQL API — attaching the
  policy alongside a catch-all makes it publish a ranking and raise the attempt budget on every
  request, which FR-030b requires it not to do. On a kind that does have models, a malformed or
  model-less body is fanned across every member of the chain, turning one bad request into as many
  upstream calls as the chain is long.

  The condition MUST require both halves. A routing policy's ranking names its own models and is
  valid for a request whose body named none (FR-021a), so a published ranking MUST still be
  honoured; only the absence of both a named model and a published ranking makes the policy inert.

  "Inert" here carries FR-050's verified limit and means the same thing it means there: the POLICY
  publishes no ordering and records nothing. It does not mean the request bypasses failover. The
  generated route carries its `cluster_specifier_plugin` unconditionally, so a request on a
  failover-enabled operation still walks the route's CONFIGURED group order whatever the policy
  does — a route-level specifier cannot select between a failover and a non-failover action per
  request. What this requirement removes is the policy treating a request with no model as
  unmatched traffic: publishing a ranking for it, raising its attempt budget, and recording health
  against targets it never chose.


- **FR-061**: Where a ROUTING POLICY published a ranking for a request and not one of its targets
  resolves to a cluster, the system MUST refuse the request rather than go inert. This is a scoped
  exception to FR-030b and MUST NOT be widened.

  It rests on an asymmetry in the generated route configuration. When none of the PUBLISHER's own
  targets resolve, the control plane emits no cluster specifier plugin at all, and the retry policy
  is only ever assigned in the branch where that plugin exists — so the route is an ordinary one to
  the API's main upstream, and being inert genuinely leaves the request unaffected, exactly as
  FR-030b intends. When the publisher's targets DO resolve, the route carries real priority groups
  built from them. Publishing nothing there does not mean "no failover": it means the data plane
  walks the configured groups and serves a provider this request's ranking never nominated, with
  the full attempt budget behind it. That is the FR-014 defect in its other form — a ranking that
  still routes traffic to an unranked target is not a ranking — and for model traffic it is not a
  harmless substitution, because a routing policy nominates a provider for cost, data residency or
  capability.

  Only this policy can detect the condition: the provider-to-cluster mapping of FR-058 is supplied
  to it alone, so the routing policy that published the ranking has no way to know its own targets
  are unaddressable on this API.

  The refusal MUST stop the request before any attempt, MUST carry a body disclosing no provider,
  cluster or chain membership (FR-015), and MUST be reported under its own telemetry outcome,
  distinct from both FR-014 outcomes: health withheld nothing here and no target was tried, so
  counting it as either hides a configuration error inside a runtime one. A ranking that is only
  PARTIALLY unaddressable MUST still be served against the targets that remain (FR-056a).


- **FR-062**: The per-request attempt stores — the request baseline and the serving cluster the
  response unwind reads — MUST be keyed by a gateway-minted token, never by `x-request-id`.

  Measured 2026-11-14: a client-supplied `x-request-id` survives into the gateway and is forwarded
  to the upstream unchanged, with no `x-forwarded-for` needed to make the request look internal.
  The id is therefore caller-controlled and repeatable, so two concurrent requests can share one
  store entry — and the serving cluster written by one can be read back by the other, unwinding a
  response with a provider chain that never served it. The analytics correlation store already
  refuses the request id as a key for exactly this reason; this applies the same refusal to the
  stores the response path depends on.

  The token MUST travel in the engine's own dynamic-metadata namespace rather than a header: the
  upstream ext_proc position receives dynamic metadata written by the downstream request phase,
  which is the only channel both positions see, and it adds nothing to what reaches the provider.
  Where no token is present the system MAY fall back to the request id, so a request that never
  passed a downstream phase keeps its baseline rather than losing it.

- **FR-063**: Only members that were actually PUBLISHED may be used to grade attempts, size the
  attempt budget, or identify the leading target. A member dropped for having no cluster cannot
  receive an attempt, so including it describes attempts that cannot happen: the first attempt
  would be charged to a target that never saw a request, and the budget would run one attempt past
  the published groups, spending the surplus on the last group a second time against FR-010.

- **FR-064**: Any status the generated retry policy RETRIES must also be graded. The generated
  `retry_on` carries the `5xx` token, so every 5xx is retried whether or not it appears in
  `statusCodes`; grading only the enumerated subset left a 501 or a 520 failing over on every
  request while the provider returning it was never suspended. The default grading set is
  therefore any 5xx plus 429. An explicit `statusCodes` list REPLACES it, 5xx range included.


- **FR-065**: Latency used to grade a target MUST be that target's OWN attempt duration, not the
  request's elapsed time. Only the attempt that produced the response in hand has a measured
  duration — the gateway reads it from the upstream's reported service time — so the earlier
  attempts of a failover have none. Charging them the whole request made a fast fallback inherit a
  slow primary's duration, and a latency threshold could then suspend a target whose own attempt
  was quick.

  The health window MUST distinguish "this attempt took no measurable time" from "this attempt was
  never timed". An unmeasured sample MUST still count toward the error rate, because the failure
  happened, and MUST be excluded from the latency percentile, because a duration nobody observed is
  not evidence. Recording it as zero would drag the percentile down exactly as recording the whole
  request dragged it up.

- **FR-066**: One authored chain member MUST have exactly one health circuit, whatever model a
  request resolves it to. A `"*"` member is resolved against the client's model for ROUTING; that
  resolution MUST NOT change the member's identity for health.

  Resolving identity as well split one member's evidence into one circuit per model a caller could
  name: a provider failing across many models accumulated a few failures in each of many circuits
  and reached the threshold in none, so the member the publisher configured effectively had no
  health at all for wildcard traffic. It also made the health map grow by one entry per distinct
  model ever seen, which is unbounded by any quantity an operator controls.

  The health map MUST additionally be bounded independently of this, since a long-running gateway
  cannot rely on the identity rule alone. Eviction MUST NOT drop a target that is suspended,
  mid-escalation, mid-recovery, or still inside its window: reclaiming a suspended entry would
  hand a failing provider its traffic back, which is worse than the growth it bounds.

- **FR-067**: The identity of a shared health store MUST include the provider-to-cluster mapping,
  not only the suspension settings. A redeploy that repoints an alias at a different cluster while
  keeping those settings would otherwise inherit the previous store, and a target suspended on the
  strength of the OLD cluster's failures would keep a healthy new upstream out of rotation until
  that window expired — a suspension the new cluster never earned. The mapping MUST be rendered
  deterministically, since an unstable rendering would replace the stores on every request and
  health would never accumulate.

- **FR-068**: Admitting a half-open target MUST yield a reservation the caller can later present,
  and a probe outcome MUST be applied to the probe run only when it names the reservation that is
  currently held. Chain resolution asks about every candidate, so a reservation is taken for members
  an attempt may never reach, and a reservation's lease can lapse while its outcome is still in
  flight. Without an identity on the reservation, an outcome from a lapsed one releases the gate of
  the probe that replaced it and counts toward that probe's run — restoring a target on the strength
  of an answer that predates the probe actually testing it. The window sample such an outcome
  carries MUST still be recorded: the target did answer, and only the probe bookkeeping is in doubt.

- **FR-068a**: A reservation taken for a chain member that is never attempted MUST be released as
  soon as that is known, not left to expire. The members below the one that answered, the members
  dropped for having no reachable upstream, and every member of a chain that is resolved and then
  refused are all in this class. Holding those reservations for the lease excludes those members
  from a later request — which may be the request whose own primary has just failed — on the
  strength of a request that never tried them. A release MUST be identity-checked on the same terms
  as an outcome, or releasing becomes a way to run two probes at once against a target that is still
  being judged one request at a time.

- **FR-068b**: Probe credit granted on a provisional status (FR-030p) MUST be reversible by the
  completion verdict for that same reservation. A streamed response commits its status before its
  body exists, so the response phase cannot distinguish a probe that served from one about to die;
  the credit MUST still be granted, or a member whose responses are all streamed could never finish
  a recovery run. Reversal MUST restore the probe run to where it stood when the probe was
  dispatched, including the half-open state when the credit completed the run, so the failure is
  then applied to a target that is still being probed and re-suspends it. A verdict that does not
  name that reservation MUST NOT reverse anything.

#### Upstream and downstream policy attachment

Carried over from the original design document (§ "Per-provider upstream policies", § "Upstream
ext_proc and existing policies") and the 2026-10-09 design review, which minuted: *"We decided to
go with the upstream ext proc. Under `spec.upstream` or `spec.providers` we will add a section
called `policies` and attach the per upstream policies there."* These requirements define a general
platform capability; model failover is its first consumer, not its only one.

- **FR-035**: A policy MUST be attachable at one of two positions. **Downstream** policies attach to
  an operation and run once per client request. **Upstream** policies attach to an *upstream* and
  run once per attempt, only on attempts that reach that upstream — including a failover retry that
  lands there. This is the attachment-point expression of the execution classes in FR-012d–FR-012f.
- **FR-036**: Upstream policies MUST be attachable on every kind that has an upstream, not only on
  LLM kinds:
  - `LlmProxy`: `providers[].policies` (the primary provider and each additional provider)
  - `LlmProvider`: `upstream.policies`
  - `RestApi`: `upstream.main.policies` and `upstream.sandbox.policies`

  **KNOWN LIMITATION, 2026-11-18 — built for one kind of the three (T024a done, T113 open).** Only
  `LlmProxy` `providers[].policies` exists. On a `RestApi` or an `LlmProvider` the controller does
  build a per-attempt chain for every resolved target, but it holds exactly one policy — the
  controller's own per-attempt `model-failover` instance — and the same list for every target.
  There is no field an author can write, so for those two kinds this requirement is unmet.

  **The list above is the PRIMARY upstream of each kind, and that is deliberate (decided
  2026-12-01).** A failover fallback on a non-proxy kind does not resolve through these positions:
  it names an `upstreamDefinitions[]` entry, and an `UpstreamDefinition` carries no `policies` (nor
  `auth`, nor `transformer`). `UpstreamDefinition.policies` was considered for the list and is
  **excluded** — so this requirement gives the primary attempt an authoring surface and every
  failover fallback attempt none, by design. A fallback that needs its own policies, credential or
  wire format belongs on an `LlmProxy`, where `providers[].policies` already provides all three.
  T113 carries the work for the three positions above and nothing further.

  This agrees with **FR-030a**, which already states the same thing from the other direction: a
  single-vendor kind has no counterpart to the proxy's per-provider transformer and credential,
  because an `UpstreamDefinition` carries no auth field and there is nothing to translate between.
  It is structural, not an omission. A revision of T113 between 2026-11-18 and 2026-12-01 proposed
  amending this list to include `UpstreamDefinition.policies` without reconciling it against
  FR-030a; that proposal is withdrawn and the conflict is recorded in T113.

  **Permanent consequence, not a gap awaiting T113** (measured 2026-11-17, demo stack, scenario
  `provider-cross`): a cross-provider fallback inside one `LlmProvider` is routed to correctly and
  its model is substituted correctly, then sent the primary's wire format with no credential.
  Against a real vendor endpoint that is a 400 that reads as the fallback's fault. Nothing warns:
  `FAILOVER_TARGET_DROPPED` stays silent because the target does resolve, and
  `PROXY_PROVIDER_NEEDS_TRANSFORMER` is wired into the proxy handler only. Cross-vendor failover
  belongs on an `LlmProxy`, before T113 and after it.
- **FR-037**: An upstream policy MUST observe the same policy interface as a downstream one — the
  engine calls the same `On*` methods — so a policy author writes one kind of policy and chooses
  where it runs.
- **FR-037a**: The per-attempt chain is **request-only**. Response processing — including a
  provider's response translation — MUST happen once, downstream, which already knows which target
  answered via the attempt count (FR-030f–FR-030j).

  Revised 2026-10-27 after reading Agent Router, which skips response processing at the upstream
  position deliberately *"to avoid the shenanigans around the retry+the upstream filter"*. We hit
  that interaction directly: a response at the upstream position carries no cluster attribute, so
  resolving its chain required carrying per-stream state from the request phase. Moving response
  work downstream removes that state and the interaction with it. See
  `agent-router-comparison.md` § A2.
- **FR-037b**: Anything an attempt derives from Envoy's `request_attributes` (its target cluster,
  the metadata context) MUST be resolved during that attempt's **headers** phase and carried
  forward to its body phase. Envoy attaches attributes to the **first message of an ext_proc
  stream only**, so a `RequestBody` message carries no `xds.cluster_name` and cannot identify its
  own target.

  This is not a precaution: deriving the cluster from the body message resolved it to `""`, found
  no chain, and silently skipped the per-attempt transformer, sending the fallback provider a
  request in the primary's format while the credential (applied in the headers phase) was correct.
  The failure mode is a silent no-op, not an error. One value per stream suffices because an
  upstream stream serves exactly one attempt. See `poc-results.md` § Probe I.
- **FR-037c**: The body handed to a per-attempt chain MUST be marked **present and complete**.
  Every body-rewriting policy in this repo opens with a variant of `if Body == nil ||
  !Body.Present || len(Content) == 0 { nothing to do }`, so a body passed with `Present` left at
  its zero value makes the chain run and the transformer return no modification — the fallback
  provider is sent the primary's payload format, with no error raised anywhere. Since the body
  phase is requested in BUFFERED mode (FR-037), the whole payload arrives in one message, so
  "present and complete" is the accurate description, not an optimistic one.
- **FR-037d**: The per-attempt body phase MUST run against the attempt's **headers as its own
  headers phase left them**, and any header change the body phase makes MUST be emitted back to
  Envoy alongside the body rewrite. Two reasons, both load-bearing:
  - The executor writes a policy's `HeadersToSet` directly into the header map; a body context
    built without one panics the engine (`assignment to entry in nil map`), killing the ext_proc
    stream and failing the request with a 500.
  - A body-rewriting policy routinely adjusts headers alongside the payload — a corrected
    `content-length`, a vendor API version such as `anthropic-version`. Dropping those sends the
    provider a payload its own headers contradict.

  The map is copied across the phase boundary so a body-phase mutation cannot reach back into the
  headers phase's context.
- **FR-037e**: A path rewrite produced by the per-attempt **body** phase MUST be re-pointed into
  the attempt's provider context, exactly as FR-038's re-point treats the request path. Vendor
  transformers rewrite the path alongside the payload (`openai-to-anthropic-transformer` emits
  `/v1/messages`); emitted verbatim that path lands at the gateway root instead of inside the
  provider's own upstream context, and the attempt reaches the wrong resource. The provider and
  route base paths are resolved during the headers phase and carried forward under FR-037b.
- **FR-037g**: Whenever a per-attempt chain rewrites the body, the engine MUST correct
  `content-length` on that attempt. Envoy rejects a mutated body whose declared length no longer
  matches — `mismatch_between_content_length_and_the_length_of_the_mutated_body` — and surfaces it
  to the client as a 500, so a working rewrite otherwise breaks the request it was meant to rescue.
  A policy that set `content-length` explicitly wins; the correction only fills the gap.
- **FR-037f**: The engine MUST publish a reserved `wso2.attempt` shared-context namespace to every
  per-attempt chain, carrying `number` (1-based; 1 is the original try) and `cluster` (the target
  this attempt is aimed at). This is the platform half of per-attempt policy support: a policy
  whose decision varies per attempt can derive neither value on its own, because the downstream
  chain ran once — before any target was chosen — and Envoy reports the selection only as an
  ext_proc attribute on the attempt's first message.

  A policy identifying *which target* it is talking to MUST prefer `cluster` over `number`: an
  index into a published ranking goes wrong the moment a member is suspended or skipped, whereas
  the cluster names the target directly. The namespace is written on every per-attempt chain and
  is read-only to policies.
- **FR-037j** *(added 2026-11-17)*: A policy that the unwind invokes MUST be able to tell the
  UPSTREAM position from the DOWNSTREAM one, and model-failover MUST do nothing at the upstream
  position on the response path.

  The unwind runs every policy on the serving attempt's chain, which is how a provider's
  transformer gets its reverse half. model-failover sits in that same chain, for one reason:
  substituting this attempt's model, which is a request-only act. It has no response job there.

  It cannot work this out for itself. On the REQUEST path the two positions are distinguishable,
  because Envoy writes per-attempt metadata the policy reads (`attemptCluster`). On the RESPONSE
  path the unwind hands the policy the same downstream context the route chain does, and the
  differing route key goes to the executor rather than to the policy. A hook that cannot tell
  where it is running must be told, which is the reasoning `PolicyPositionMetadataKey` already
  applies to the ext_proc stream: decide structurally, never heuristically.

  **What the unaware version broke was not a double grade.** The per-attempt instance resolves
  its own health store by route name, so its grading landed where nothing reads it. The damage
  was to the `graded` marker `OnResponseHeaders` sets and `OnFault` reads — a guard that exists
  so one request cannot be recorded twice when a `200` is graded normally and then rejected by a
  later response policy. Run from the unwind it set that marker before the fault chain executed,
  so `OnFault` returned early and an exhausted chain answered with the final upstream's own error
  instead of this gateway's (FR-014).

  Reached on every kind whose per-attempt chain carries this policy. On an `LlmProxy` that has
  been every failover deployment since per-attempt placement existed; T107 extended it to
  `RestApi` and `LlmProvider`, which is how it finally reached a test. `gateway-faultflow` ran
  one `RestApi` scenario and nothing else exercised the response path, so nothing caught it.

  The position is therefore declared at construction — the controller builds the upstream
  instance with a marker parameter, and the policy's response hook returns immediately when it
  is set. The marker is load-bearing, not informational, and the transform test asserting the
  instance is "parameterless" was inverted to require it.

- **FR-038**: Each attempt MUST begin from the **post-downstream baseline** — the request as it
  stood when the downstream chain finished, before any upstream chain ran. Concretely, each
  attempt:
  - **keeps** every downstream mutation (masking, redaction, guardrail rewrites, prompt
    decoration, templating, compression), because those ran once and must apply to every attempt;
    this is FR-012a and a fallback target must never receive content the first target was not
    allowed to receive;
  - **discards** the previous attempt's upstream mutations — the prior provider's context path,
    its transformation, its credential — which belong to that target alone.

  "The original request" is NOT the raw client request. Re-deriving from that would discard the
  downstream work and contradict FR-012a; re-running the downstream chain to recover it would
  violate FR-012d by charging quota, rate limits and analytics once per attempt.
- **FR-038a**: Satisfying FR-038 MUST NOT require re-running the downstream chain. The engine
  snapshots the post-downstream state once and resets to it before each upstream invocation.
  That snapshot MUST be held as **server-side state keyed by request**, not round-tripped through
  Envoy.

  Revised 2026-10-27: the earlier design carried the baseline in dynamic metadata written on
  attempt 1, which rests on an assumption never measured — that an *upstream* ext_proc's metadata
  write survives into the next attempt. Agent Router holds the post-downstream request in the
  ext_proc server's own memory and never re-receives it
  (`RequestBodyMode: NONE`, "it can access the original body in its memory"). Holding it
  server-side removes the assumption rather than requiring a probe to confirm it, and saves a
  metadata round trip per attempt. See `agent-router-comparison.md` § A3.
  Without the reset, an upstream policy that appends a header appends it twice on a retry, and one
  that rewrites a path rewrites an already-rewritten one — Probes D and E both observed exactly
  that accumulation in raw Envoy (`/ctx-attempt-2/ctx-attempt-1/...`), so it MUST be handled by
  the engine rather than left to each policy author to remember.

  *(Amended 2026-11-16 — reclaimed at stream teardown, not only by expiry.)* Server-side state
  keyed by request needs a bound, and that bound was a 5-minute TTL alone: a `Forget` existed but
  no production path called it, so a busy gateway held every finished request's baseline for five
  minutes after nothing could read it again. The entry is now dropped when the downstream
  ext_proc stream is torn down, beside the correlation store's completion hook.

  That point is chosen because it is the last at which the entry is reachable. Every reader lives
  inside that stream — the per-attempt dispatch during the request, and all five callers of
  `servingUpstreamChain` during the response. "At the unwind" would have been wrong: one of those
  five is the STREAMING unwind, which resolves the chain per SSE chunk, so deleting at the header
  phase would break a cross-vendor streamed response.

  The TTL remains the correctness guarantee and MUST NOT be removed. A stream that dies before
  its teardown runs still leaves an entry, and expiry is what reclaims it; the delete is an
  optimisation over expiry, never a replacement. An early delete surfaces as the missing-baseline
  warning on a retry, which is the diagnostic that already exists for this. Measured: the
  `@model-failover-chain` suite passes with six multi-attempt assertions (five at attempt 2, one
  at 3) and the cross-vendor re-point assertion, with that warning never emitted.

  Unconditional, unlike the correlation store's completion, which waits for `responseFinished`.
  A correlation entry must outlive the stream because its access-log entry is still to come;
  nothing arrives for a baseline after the stream ends.
- **FR-038b** *(added 2026-11-05, after the implementation was found to cover only half of
  FR-038)*: The reset MUST cover **request headers**, not only the request line. The first
  implementation snapshotted path, method and authority alone, so a previous attempt's headers —
  including its credential — survived onto the next attempt and were delivered to a different
  provider (T024k). FR-038 already required discarding them; this requirement states the scope the
  snapshot must have so the gap cannot reopen.

  The snapshot MUST record, for each header a per-attempt chain **sets, appends or removes**, the
  value that header held *before* that chain touched it, and the engine MUST restore those values
  before the next attempt's chain runs. Three properties follow, and each is a correctness
  requirement rather than an optimisation:
  - **Restore, never merely remove.** A chain that overwrote an existing header must have the
    prior value put back, not the header deleted — deleting it would discard a downstream
    decision (FR-012a) in the name of undoing an upstream one.
  - **Only headers a per-attempt chain touched.** Headers the client sent, headers the downstream
    chain set, and headers Envoy manages itself (`x-request-id`, `x-envoy-*`, trace propagation)
    MUST be outside the mechanism's reach entirely. Scoping it this way is what makes an
    exemption list unnecessary.
  - **Not a whole-request snapshot.** Retaining every header of every request would hold
    credentials in process memory far longer than the request that carried them, for data almost
    none of which is ever restored.
- **FR-039**: For a given upstream, the controller MUST compose the per-attempt chain in this order:
  the author's policies for that upstream, then that upstream's transformer, then that upstream's
  authentication. Authentication is last so that no author-written policy ever observes the
  credential.
- **FR-040**: `model-failover` MUST be attached once, in the operation's policies, and MUST NOT be
  attachable in an upstream's policy list. Whatever per-attempt work it requires is added by the
  controller, never authored into a provider list.
- **FR-041**: An attempt MUST run only the selected upstream's policy list. Running another
  upstream's list would apply the wrong transformation and the wrong credential to that attempt.
- **FR-042** *(second clause corrected 2026-11-05)*: The upstream position MUST fail closed: if the
  per-attempt chain cannot run, the attempt MUST NOT proceed to the upstream unauthenticated or
  untransformed.

  A credential injected for one target MUST NOT reach any other party — neither the downstream
  response path nor, and this is the exposure that actually occurred, **a different provider on a
  later attempt** (T024k, enforced by FR-038b). The original wording named only the response path
  and additionally required removing "any internal provider-selection header"; attempt identity
  travels in the reserved `wso2.attempt` shared-context namespace and never as a header, so there
  is no such header to remove. Reading the requirement as satisfied because the upstream position
  has no response phase answers a narrower question than it asks.
- **FR-043**: Splitting policies across two chains costs a second ext_proc round trip per attempt.
  When an API has no per-attempt work to do, the system MUST NOT pay that cost: the upstream chain
  is generated only where it is needed.
- **FR-043b**: Per-attempt state MUST be keyed on a cluster that is unique to the API. The main
  upstream slot's cluster key is derived from host and port alone
  (`upstream_main_127.0.0.1_8080`), so every LlmProxy with a loopback primary shares it; the
  primary also has its own API-scoped loopback definition, and that is the one to key on.

  Found 2026-10-27 while checking whether per-cluster filter placement fits this topology.
  Keying on the shared cluster collides across APIs: two proxies publish different chains under
  the same `upstream:<cluster>` key, the last write wins, and one API's per-attempt policies —
  including its credential — are applied to another API's request. The same sharing would make a
  per-cluster filter apply across APIs.

- **FR-043a**: The upstream filter chain MUST be attached **per cluster**, via
  `HttpProtocolOptions.http_filters` on the cluster's `typed_extension_protocol_options` — not to
  the Router filter, whose `upstream_http_filters` apply to every route on the listener.

  Revised 2026-10-27. This spec previously asserted that no per-cluster placement existed and that
  listener-wide attachment plus `ExtProcPerRoute` gating was the only option; Agent Router's
  extension server does exactly this per cluster, so the assertion was wrong. Per-cluster
  placement satisfies FR-043 by construction: a cluster with no per-attempt work simply carries no
  filter. No gating mechanism is required, and no opt-in flag is needed to protect unrelated
  traffic. The cluster is the provider here, which makes this a closer fit than per-route would
  have been. See `agent-router-comparison.md` § A1.
- **FR-012h** *(replaces the `per_attempt_provider_policies` flag, 2026-11-13)*: Where a provider's
  transformer and credential execute MUST be derived from what the API attaches, never from an
  operator flag. A flag cannot express this, because the correct answer differs per API and the
  information needed to decide is already present at transform time.

  - An API that attaches `model-failover` on any operation MUST place every provider's
    transformer and credential in that provider's **per-attempt** chain, and MUST NOT also leave
    them on the downstream chain. Attempts can reach different providers, so once-per-request
    placement would send a later attempt the first provider's shape and key (FR-042).
  - An API that attaches no failover and fronts exactly **one** provider MUST place them
    **downstream** only, and generates no per-attempt chain and no upstream filter for them.
    Exactly one attempt occurs and exactly one target exists, so once-per-attempt and
    once-per-request are the same thing, and the filter would be a gRPC round trip for nothing.
  - An API that attaches no failover but fronts **more than one** provider MUST place them
    per-attempt as well (FR-012i, added 2026-11-15). Failover is not the only thing that makes
    the downstream placement a guess.

  **Load-bearing invariant:** "no failover implies one attempt" holds because the failover
  specifier is the only generator of a route retry policy. A future feature that adds another
  MUST revisit this rule, or per-provider work silently becomes once-per-request.

  This extends to the publisher's own `providers[].policies`, with the same split: a
  single-provider proxy with no failover places them downstream and generates no upstream filter
  at all. Probe E3 measured the filter at ~0.6ms warm and 17ms on a cold stream, per request,
  which is what that equivalence buys back for the proxies that can keep it.

  Where they are placed downstream they MUST precede the transformer and the credential, so no
  policy in the chain sits after the key and can read it (FR-039).

  Nothing MUST synthesise the reserved `wso2.attempt` namespace for a downstream chain. Its
  PRESENCE is how a policy detects that it is at the per-attempt position — the failover policy
  branches on exactly that — so writing it where the position is not in use would make every
  such policy take the wrong branch. Its absence downstream is accurate information.
- **FR-012i** *(added 2026-11-15)*: A proxy fronting **more than one provider** MUST place every
  provider's per-attempt work — the publisher's own `providers[].policies`, the provider
  transformer and the provider credential — in that provider's per-attempt chain, whether or not
  `model-failover` is attached. It MUST NOT scope that work with an execution condition on the
  selected provider.

  **The downstream gate is a prediction, and it is evaluated before the information exists.** The
  only way to run a provider's work for that provider alone on a single shared chain is a
  condition on the provider selected so far. That condition is evaluated in the **request-header**
  phase, at the position of the gated policy. A routing policy is free to select from the request
  **body** — `UpstreamRequestModifications.UpstreamName` is a documented SDK capability, and
  `model-failover` itself selects there — and the header sweep is never revisited. So the gate
  answers "which provider will this request reach?" at a moment when nothing has decided.

  **It over-runs rather than merely missing, and that is the damaging half.** The primary's gate
  is written `!('selected_provider' in request.Metadata) || … == '<primary>'`, true when nothing
  has been selected, because a downstream gate must also answer "what if no router runs at all?".
  On a request a body-phase router later sends elsewhere, the primary's policies, transformer and
  credential therefore all run anyway:

  - an `oauth2` credential is minted and attached, and travels upstream to a **different**
    provider's endpoint, which also receives none of its own — `oauth2-generator` is not a
    `set-headers` policy and exposes no phase parameter, so the `withRequestBodyPhase` deferral
    that rescues an `apiKey` credential cannot reach it;
  - the primary's transformer reshapes the request into the primary's wire format and the
    intended provider's stands down, so the request arrives in the wrong shape;
  - an authored policy runs for a provider it was not authored under.

  **Per attempt there is no gate to be wrong.** Envoy picking the cluster is what picks the chain,
  and it has already picked by the time the upstream filter fires. This also removes the
  `includeDefault` asymmetry entirely: an unrouted request lands on the primary's own cluster
  (`ProviderClusters[""]`), so the primary's chain runs because it was routed there, not because
  an expression guessed it would. The primary and the rest are then spelled identically.

  **One provider keeps the downstream placement.** There is nothing to choose between, the
  condition is true for every request that reaches the proxy, and the placement is exact — so it
  does not pay Probe E3's filter for correctness it already had.

  **The two halves MUST read one predicate.** Where the work is placed and whether the per-attempt
  chains are compiled are decided in different packages. Disagreement in one direction costs a
  dead chain; in the other it DELETES the work — removed from the downstream chain with nothing
  built to receive it, so a provider's credential is absent from every request while the
  deployment reports success and the generated output shows only an absence.

  **Scope:** this changes a shipped configuration — a multi-provider LlmProxy without failover —
  from downstream to per-attempt placement. It is a behaviour change for those APIs and nothing
  else; single-provider proxies are byte-identical, which the compat goldens assert.
- **FR-012j** *(added 2026-11-18)*: A failover target that names no `provider` MUST resolve to a
  cluster **scoped to the API that declared it**, never to the implicit main upstream's own
  cluster. The cluster an attempt is ROUTED to and the cluster its per-attempt chain is KEYED on
  MUST be the same name, decided once.

  **The implicit main upstream carries no API identity.** Its key is derived from host, port and
  scheme alone — `upstream_main_<host>_<port>` — so every API whose main upstream points at the
  same backend emits a cluster of that name. On an `LlmProxy` this is not an edge case but the
  norm: the derived main upstream is always the gateway's own loopback, so every proxy on the
  gateway shares `upstream_main_127.0.0.1_8080`.

  **Sharing is harmless until the cluster also carries per-attempt work.** Two things are then
  keyed on that name, and both are last-writer-wins across APIs: the Envoy cluster, merged by
  `clusterMap[c.Name] = c` in `TranslateConfigs`, which decides whether the upstream ext_proc
  filter is attached at all; and the per-attempt policy chain, published under
  `UpstreamChainKey(cluster)`. The config list both merges walk comes from a Go map, so the
  winner is drawn fresh on every snapshot.

  **Measured, 2026-11-18.** An `LlmProvider` with a two-model chain naming no provider got the
  filter on one snapshot and not on the next. With it absent nothing rewrites the model: the
  chain publishes two members, Envoy makes two attempts, and both carry the model the client
  sent — a byte-identical retry to the same upstream. No error, no warning; the only symptom is
  a 503 the chain should have rescued. The same race can hand one API's per-attempt chain,
  credential included, to another API's attempt.

  **The twin, not a rename.** Renaming every main cluster would split connection pools and
  circuit breakers for APIs that share a backend and have nothing to do with failover. Instead an
  API that attaches failover gets an API-scoped **twin** of its main upstream, copying its
  endpoints, base path, TLS and connect timeout verbatim, so an attempt routed there is
  indistinguishable from an ordinary request. An API without failover keeps exactly the clusters
  it had (FR-043).

  **The primary is then reachable by two names and needs its chain under both.** A target naming
  no provider routes to the twin; one spelling the primary's own alias out routes to its named
  definition cluster. Same provider, same credential, two destinations — a chain under only one
  of them leaves the other running an attempt with neither transformer nor credential.
- **FR-037h** *(supersedes FR-037a's reasoning, 2026-11-13)*: A provider's response work MUST be
  performed by **unwinding the serving attempt's upstream chain at the head of the downstream
  response chain**, in reverse order, before the route's own response policies run.

  FR-037a left responses to the downstream chain on the grounds that a response at the upstream
  position carries no cluster attribute. Probe T4 (2026-11-13) measured that the upstream position
  DOES deliver responses, including for attempts that were retried away from, once
  `message_timeout` exceeds the 200ms default — so that reasoning no longer holds. The decision
  stands on different ground: the downstream response phase runs exactly once, on the committed
  response, so "which response is final" is unambiguous there and inferable at best anywhere else.

  Unwinding the whole chain rather than one policy is what makes per-provider response work
  general: a transformer's reverse translation and any future authored per-provider response
  policy are the same mechanism, with no further change.

  *(Amended 2026-11-15: this rule originally excluded streaming on the grounds that a reverse
  transform is a whole-document conversion. That premise was wrong — see FR-037i.)*

  The serving cluster MUST be **recorded** by the engine as each attempt runs, never inferred by
  indexing the published ranking: Probe G showed Envoy substitutes the configured group at a
  position when a name does not resolve, so an index can be right about position and wrong about
  target, silently.
- **FR-037i** *(added 2026-11-15, correcting FR-037h)*: The unwind MUST cover the **streaming**
  response phase as well as the header and buffered-body phases, and the serving chain MUST be
  counted in the decisions that precede it.

  **The exclusion rested on a false premise.** FR-037h excluded streaming because "a reverse
  transform is a whole-document conversion, so it cannot run chunk by chunk". That is not true of
  the transformers this product ships: `openai-to-anthropic-transformer` declares
  `ResponseBodyMode: BodyModeStream` and implements `OnResponseBodyChunk`, parsing Anthropic's SSE
  events incrementally and holding partial ones back. It was built to run chunk by chunk.

  **What the exclusion cost.** `servingUpstreamChainRequiresResponseBody()` returned false for a
  streamed response, so the engine told Envoy to skip the response body entirely and a streamed
  cross-vendor answer reached the client as raw upstream SSE. Recorded as a documented limit of
  the policy; it was a gate contradicting the policy's own `Mode()`.

  Four things follow, and all four are required — three of them are the decisions *around* the
  unwind rather than the unwind itself, which is why adding only the fourth would change nothing:

  1. The body-delivery gate MUST stop excluding streams, or no chunks are delivered to unwind.
  2. The streaming decision MUST also consult the serving chain's `SupportsResponseStreaming`. A
     serving chain holding a buffered-only response-body policy MUST force the response to be
     buffered, exactly as the same policy would have done from the route chain — otherwise the
     engine streams past it and that policy never runs. No serving chain at all MUST be neutral.
  3. The flush decision MUST ask the serving chain's `NeedsMoreResponseData`. A transformer holds
     back a partial SSE event precisely so its chunk hook never sees a fragment of one; asking the
     route chain alone hands it exactly that fragment.
  4. The serving chain MUST run on each chunk **before** the route's own streaming policies, and
     the chunk it returns MUST be what they receive. The translated chunk is the point; running
     the route chain on the untranslated bytes and discarding the translation is the streaming
     form of the result-dropping bug FR-037h's header half already had.

  **Scope.** This also governs FR-012i: with per-attempt placement extended to every multi-provider
  proxy, a shipped streaming cross-vendor LlmProxy would otherwise have regressed from translated
  to untranslated. Unlike the header and body halves, the unwind's `Results` are NOT merged into
  the route chain's — the streaming translator reads `FinalChunk` alone — and that asymmetry MUST
  be stated where it is, or it reads as an omission.
- **FR-018i** *(decision recorded 2026-11-13)*: Target health MUST remain scoped to the
  attachment — this API, this operation — and MUST NOT be shared across APIs.

  Global per-provider health is attractive: a provider that is down is down for everyone, and
  pooled observations would detect it sooner. It is wrong here because the policy grades on
  STATUS CODES, and the dominant failover trigger — `429` — is almost always per-credential. Two
  APIs on the same provider with different keys would have one key's throttling suspend the
  other's working path. `401`/`403` behave the same way. Two further obstacles: a shared store
  cannot honour two APIs' different suspension thresholds (the store captures its settings at
  construction), and in a shared gateway one tenant's observations would steer another's routing.

  A provider-level circuit fed ONLY by failures that cannot be credential-scoped (connection
  refused, reset, `503`, `UPE`) is a coherent future addition, and is explicitly not this release.
- **FR-044** *(premise corrected 2026-11-12 — measured, having been reasoned)*: Envoy makes no
  PER-ATTEMPT ext_proc call for a connection failure, reset, or per-attempt timeout: there is no
  response to process, and the upstream position is request-only. The original requirement
  generalised that into "no downstream invocation either", and concluded transport failures could
  never contribute to suspension. **That generalisation is wrong.** Grading happens once,
  downstream, on whatever reply finally travels back, and the attempt count attributes it across
  the chain — so attempts 1..N-1 are charged without the policy ever seeing their individual
  failures, and a chain where EVERY member is transport-dead is charged too, because Envoy's own
  terminal reply reaches the response phase like any other. Measured 2026-10-28: three dead
  members produced three suspensions (`poc-results.md`, "What the policy can and cannot see").
  The system MUST therefore NOT be built on the assumption that transport failures are invisible.
  Two real limits remain and MUST be documented rather than designed around: a host that does not
  RESOLVE produces a local reply with nothing to retry from, so it never fails over at all; and
  only the FINAL attempt is judged on its status, so narrowing `statusCodes` below what Envoy's
  `retry_on` covers leaves the last member of an exhausted chain recorded as having answered
  (FR-009, FR-018).

### Key Entities

- **Failover configuration**: The ordered, publisher-authored definition attached to an AI proxy API
  operation. Holds the target list — optional when an adopting routing policy is attached, and
  supplying the fallbacks attempted immediately after that policy's chosen target — plus failure
  conditions, suspension threshold and duration,
  suspension escalation settings (multiplier cap and reset period), and per-attempt time limit.
- **Target**: One addressable destination in the chain — a model together with the provider
  configuration it is reached through. Identity is the pair, not the model name alone; the same model
  under two provider configurations is two distinct targets.
- **Target health**: The runtime state of one target — consecutive failure count, healthy / suspended
  status, the current suspension duration and escalation step, and when the suspension expires. Held per gateway instance in this
  release, behind a replaceable boundary so the same state can later be held in a store shared across
  instances without changing publisher-facing behavior. When a routing policy is layered on the
  same operation, this is the single health view both policies consult.
- **Target preference list**: The ordered ranking a routing policy publishes for one request — its
  own answer to "where should this go, best first". Failover traverses it, filters it against target
  health, and continues into its own configured chain once the list is exhausted. A routing policy
  that publishes a single selection produces a one-element list.
- **Failover attempt record**: What happened for one request — the ordered list of targets attempted,
  each attempt's outcome and failure reason, the serving target, and the total targets skipped.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: When a configured failure condition is returned by the primary target, 100% of affected
  requests that have a healthy fallback target available are served successfully, with no error
  surfaced to the calling application.
- **SC-002**: Applications consuming an AI proxy API require zero code changes to benefit from
  failover — the request and the successful response shape are unchanged from the non-failover case.
- **SC-003**: During a complete outage of the primary target, the added end-to-end latency for a
  served request stays within the configured per-attempt time limit plus the fallback target's own
  response time, and once the primary is suspended that added latency drops to effectively zero.
- **SC-004**: An outage confined to one provider configuration or one region leaves requests to other
  targets completely unaffected — zero suspensions and zero failovers attributable to it on unrelated
  targets.
- **SC-005**: A publisher can configure an ordered fallback chain for an operation and verify it
  working in under 10 minutes, using only product documentation.
- **SC-006**: When every target is unavailable, 100% of requests receive the same consistent
  exhaustion error, and none receive an upstream error body, partial response, or hung connection.
- **SC-007**: An operator can determine, for any failed-over request, which target served it and why
  the previous target was skipped, entirely from platform telemetry.
- **SC-008**: Under sustained load with one target failing, a target is never attempted more than
  once per request and the chain never loops — verified across at least 10,000 requests.
- **SC-009**: With a routing policy and failover configured on the same operation and one target
  failing persistently, requests continue to succeed, the failing target receives no distributed
  traffic once suspended, and the remaining healthy targets receive traffic in their configured
  proportions (within normal distribution tolerance).
- **SC-010**: In 100% of fallback attempts on an operation that also applies masking, redaction, or
  guardrail policies, the fallback target receives the same protected content the primary target
  would have received — zero attempts carry pre-mutation content, and any attempt that cannot is
  failed and recorded rather than sent.
- **SC-014a**: A target that fails on every request but is always rescued by failover is suspended
  within its configured threshold — the suspension counters advance even though the client never
  sees an error.
- **SC-012a**: An API that does not attach failover behaves identically whether or not another API
  on the same gateway attaches it to a shared provider upstream — same route selection, same retry
  count, same responses, verified by comparing against a deployment with no failover present.
- **SC-011b**: A target whose p95 latency crosses the configured threshold while no individual
  request exceeds `perAttemptTimeoutMs` is suspended within one window once the minimum sample size
  is met; a single outlier-slow request against an otherwise fast target suspends nothing.
- **SC-011a**: A target failing roughly one request in three — never producing a run of consecutive
  failures — is suspended within one configured window once the minimum sample size is met, and the
  suspension record names the rate criterion and the observed rate.
- **SC-011**: A client request that fails over any number of times consumes exactly one unit of
  quota, is counted once against rate limits, is billed for the tokens of the attempt that served it,
  and appears once in analytics — verified across chains of at least three attempts.
- **SC-012**: A publisher whose fallback chain is exactly the routing policy's rotation configures
  those targets in one place only — zero restatement — and a publisher who wants a last-resort model
  held out of rotation can express it without disabling load balancing.
- **SC-013**: Every existing deployed configuration that uses a routing policy without failover keeps
  its current behavior unchanged — zero configurations require editing, and zero are rejected at
  deployment, as a result of this feature.
- **SC-014**: Introducing shared, cross-instance health state in a later release requires no change
  to any publisher's existing failover configuration and no change to the per-request behavior those
  publishers observe.

## Assumptions

- The feature is delivered as a gateway policy attachable to AI/LLM proxy API operations, consistent
  with the platform's existing model-routing policies; it is not a change to core proxy routing.
- Targets are drawn from provider configurations already associated with the API, using the existing
  mechanism that lets an AI proxy API reference additional providers. Failover does not introduce a
  new way to declare providers or credentials.
- Default failure conditions, when the publisher configures none, are rate-limit (429) and
  server-error (5xx) responses plus all transport-level failures. Authentication, authorization, and
  client-input errors are not failover-worthy by default, since retrying them on another target would
  fail the same way or mask a genuine client bug.
- Defaults for suspension threshold, base suspension duration, and escalation settings follow the
  conventions already set by the existing model-routing policies, so publishers meet one
  consistent set of knobs.
- Health state is instance-local for this release by explicit decision (FR-020). Shared,
  cross-instance health state is an anticipated future enhancement, so the design is expected to keep
  health tracking behind one replaceable boundary (FR-020a) rather than spreading instance-local
  assumptions through selection, configuration, and telemetry.
- Failover ships as its own policy, separate from the routing policies, and owns the retry, health,
  suspension, and recovery logic (clarification 2026-10-22). Routing policies are not required to
  change for failover to work.
- The integration contract between routing policies and failover is an ordered target preference
  list (FR-021 through FR-024). Routing policies adopting it is an incremental enhancement to each
  one, not a precondition: an unmodified routing policy that publishes a single selection still
  composes correctly.
- Adoption at launch covers the two WSO2-owned load-balancing routers only (FR-028). Extending the
  contract to `llm-header-router` and to the vendor-owned `typesafe-jev-model-routing` is deferred to
  a later release and does not block this one.
- Same-request re-attempt (FR-008) is the feature's core value and is **not** negotiable down to
  next-request failover; the existing routing policies already provide the latter. Where the gateway
  cannot today re-send a request after an upstream failure, adding that capability at the routing
  layer is in scope for this feature (clarification 2026-10-22), justified in the plan's Complexity
  Tracking table rather than assumed silently.
- Proxy-level research (2026-10-22, revised) settled how an attempt sequence is realized. Eight
  mechanisms were evaluated; the adopted one lets the gateway **publish a ranked list of targets as
  request data**, which the proxy then walks across attempts in that order, skipping entries that are
  unavailable. This satisfies FR-021 as written — any per-request ranking is expressible — while the
  policy chain executes exactly once per client request and no per-ordering configuration is
  generated. Mechanisms that ordered targets statically, that re-ran the policy chain per attempt, or
  that enumerated configuration per possible ordering were rejected.
- Because the policy chain executes once, the once-per-client-request behavior required by FR-012d is
  structural rather than enforced by bookkeeping. FR-012f's execution-class declaration determines
  which processing position a policy occupies: the single downstream pass, or the per-attempt path.
- Per-attempt work — provider credentials and request translation — runs at the processing position
  that re-executes per attempt. That position must read the request body **as mutated by the policy
  chain**, never an earlier snapshot; this is exactly the hazard FR-012a through FR-012c exist to
  prevent, and it is a blocking verification item, not a known issue.
- The adopted mechanism selects among targets reachable within a single upstream group, while this
  gateway models one upstream per provider. Making each provider addressable within that group —
  without losing its own transport security and credentials — is an open design item recorded as R1
  in the plan, to be resolved before implementation begins.
- Steering an individual attempt to a different provider's upstream is an existing gateway
  capability (a policy-set upstream directive resolved through header-based cluster selection, with
  the route cache cleared so routing is re-evaluated). Failover depends on that existing mechanism
  rather than introducing a second way to choose an upstream.
- The failover policy keeps its own target list because it serves two purposes a published list
  cannot: it is the only source of targets when no routing policy is attached (the issue's headline
  case), and it expresses last-resort targets deliberately held out of normal rotation. Where a
  published rotation is already the whole intended chain, the list is simply omitted (FR-001a).
- The platform's routing policies today perform target selection and consecutive-failure suspension
  but do NOT re-attempt a failing request — the gateway returns that request's error to the client
  and only subsequent requests move elsewhere. Same-request chain traversal is the new capability
  this feature introduces, not a re-implementation of existing behavior.
- The client-visible successful response is the serving target's response; the platform does not add
  a new client-facing header naming the serving model. Serving-target identity is exposed through
  telemetry and analytics instead.
- Non-streaming requests are fully replayable to a second target. For streaming requests, failover is
  available only before the first byte of the response reaches the client.
- Cost and token accounting already attribute usage per model and provider; failover reuses that
  attribution rather than defining its own.
- Management portal / UI affordances for editing the failover configuration follow whatever the
  existing model-routing policies offer; no bespoke UI work is assumed in this specification.
- Out of scope for this feature: ordered-list adoption by `llm-header-router` and
  `typesafe-jev-model-routing`, shared cross-instance health state, latency-based or cost-based
  automatic target selection, retrying the same target more than once, partial-response resumption of
  an interrupted stream, and failover for operations that cannot resolve model targets.
