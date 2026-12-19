# Feature Specification: Budgets in the AI Gateway

**Pull requests**: #4622 (SDK), #4636, #4637, #4657

**Created**: 2026-11-12

**Status**: Implemented

**Scope**: the gateway (api-platform repo): enforcing budgets on LLM traffic, counting spend and cost, the gateway's own budget API, the Kubernetes `Budget` resource, and what the gateway exchanges with the Agent control plane. Creating and managing budgets, warnings, notification channels and the Cost management pages live in the Agent control plane (separate repo) and are out of scope except where the gateway interacts with them.

**User guide**: `docs/gateway/ai-cost-management.md`

## Clarifications

### Session 2026-11-12

- Q: Does the gateway offer its own budget API, pushed up read-only? A: Yes. (Pushing superseded 2026-12-04: the gateway's own budgets stay on their gateway.)
- Q: Environments? A: Out. Environments come later, with the cloud offering. (Superseded 2026-12-05: the gateway carries an agent route's environment ID, which budgets can name.)
- Q: First use of an allowance? A: Never wait: admit at once and treat it as $0 until its total arrives.

### Session 2026-11-13 to 2026-11-17

- Q: What is a budget in the gateway? A: Its own resource kind (`kind: Budget`), not an artifact deployed to routes. It has its own stored table and its own delivery channel to the policy engine.
- Q: Where is enforcement? A: A system policy in the policy engine (the budget system policy), placed by the gateway, never by an API author.
- Q: Who talks to the shared store? A: Only the gateway-controller. The policy engine counts in memory and syncs once a second. (Superseded 2026-12-02: the policy engine talks to Redis itself.)
- Q: Does cost tracking need budgets? A: No. Cost tracking and budgets have separate switches.
- Q: Where does the policy sit on a route? A: After authentication and just before the policy that prices the response. It admits on request headers and never reads the request body.

### Session 2026-11-24 to 2026-11-25

- Q: Soft block? A: No. Only `block` and `allow`. Exemptions leave traffic out of one budget.
- Q: Currency? A: None. Everything is USD; the field was removed.
- Q: Who sends warnings? A: The control plane. The gateway accepts `displayName`, `description` and `warnings` on a budget and ignores them. (Superseded 2026-12-08: the gateway refuses these fields.)
- Q: Project- or agent-owned budgets? A: No. Budgets are organization-level; a project or agent is a filter, not an owner. The `project-id` annotation on a budget is not an owner and is ignored.

### Session 2026-11-30

- Q: Where are the AI cost counters kept? A: In the gateway-controller's memory only, as a pending accumulator: never in Redis and never in the controller database. Budget spend keeps using the configured store (Redis or memory) for enforcement and is reported as running totals in `budget.usage`. (Superseded 2026-12-02: with Redis configured, cost is counted in Redis.)
- Q: How does cost reach the control plane? A: As exactly-once increments over the existing control-plane WebSocket, in numbered `cost.report` batches the control plane acknowledges with `cost.ack`. (Superseded 2026-12-03: running totals, not acknowledged.)
- Q: When is cost data released from memory? A: Only when the control plane acknowledges the batch. (Superseded 2026-12-03 and 2026-12-05: totals are kept and aged out, see FR-026a.)
- Q: What is lost on a crash or restart? A: Whatever was not yet acknowledged; what the old source delivered stays at the control plane. (Acknowledgements superseded 2026-12-03: what was not yet sent is lost.)
- Q: Controller replicas of one gateway? A: Each process has its own source and the control plane adds them up. (Superseded 2026-12-02 for Redis: totals kept there have one source, shared by the replicas.)
- Q: Does `budget.usage` still carry cost? A: No. It carries `usages[]` (budget spend) only.

### Session 2026-12-01

- Q: What does a validation error look like? A: A short generic message, with the field reported separately.

### Session 2026-12-02

- Q: What does a request check? A: The policy engine's in-memory counts only; a background sync keeps them in step with Redis. Policies do not know about Redis.
- Q: Is Redis required? A: No. Without it the policy engine sends its counts to the gateway-controller, which keeps the totals and sends them to the control plane.
- Q: What does Redis hold for budgets? A: Spend counters only; budget definitions reach the policy engine separately.
- Q: May Redis hold user identifiers and API key names? A: Yes.

### Session 2026-12-03

- Q: What happens when a configured Redis stops answering? A: The policy engine keeps counting in memory on top of the totals last read and adds what it counted when Redis is back. Nothing goes through the gateway-controller.
- Q: A policy engine that starts while Redis is down counts from zero, so a used-up budget lets requests through until Redis is back. Accepted? A: Yes.
- Q: Does the gateway start and serve while Redis is down? A: Yes.
- Q: How is AI cost sent to the control plane? A: As running totals with a `source`, with no acknowledgement and no batch numbers.

### Session 2026-12-04

- Q: Are the gateway's own budgets sent to the control plane? A: No.
- Q: What is a budget's spend counted under? A: Its budget key, else its name. Deleting, editing, disabling or enabling a budget removes no spend.
- Q: A response without token usage? A: Counted as unpriced (usage unavailable), not as priced at $0.
- Q: Do two counters of one budget add up at the control plane? A: Yes: each total names its `source` and the sources are added. (Removed from budget spend 2026-12-07, restored 2026-12-08.)
- Q: Does spend survive a gateway restart without Redis? A: No. The gateway database holds no spend; run Redis.

### Session 2026-12-05

- Q: A response with an error status (400 or above)? A: Nothing is stored for it.
- Q: A budget event that arrives while a reconnect sync runs? A: The event wins over the list the sync fetched.
- Q: How long does a gateway keep cost totals it cannot send? A: Without Redis, 93 days from the start of their month.
- Q: Is budget data added to analytics events? A: No.
- Q: What does the gateway do with an agent's environment? A: It carries the environment ID set on the agent's route and ignores it when there is none.

### Session 2026-12-06

- Q: May logs carry request data? A: No: no header values, bodies, tokens, keys or end-user identifiers, and no text a remote server sent.
- Q: Which prefix do the new policy and API group names use? A: `choreolabs`.

### Session 2026-12-07

- Q: Must gateways that count the same budget share one Redis? A: Yes.

### Session 2026-12-08

- Q: Where are budgets stored? A: In their own `budgets` table.
- Q: Which kind version? A: `gateway.choreolabs.com/v1`. The control plane's own kind is sent to the gateway in this form.
- Q: Are control-plane-only fields accepted? A: No. The gateway refuses them like any unknown field.
- Q: Where is the budget key? A: In `spec.budgetKey`, not in an annotation.
- Q: What are the policy and the switches called? A: `choreolabs_apip_sys_ai_cost`, `[ai_cost.tracking]` and `[ai_cost.budgets]`.
- Q: What does a refusal look like to LLM clients? A: The OpenAI error envelope with type `insufficient_quota`, and `x-should-retry: false`.
- Q: Are the counter timings configurable? A: No. They are fixed.
- Q: Budgets on model endpoints? A: Later; there is no filter, split or exemption by model.

### Session 2026-12-09

- Q: Which API group does the Kubernetes `Budget` use? A: `gateway.choreolabs.com`.

### Session 2026-12-10

- Q: Where is the Redis connection configured? A: In top-level `[redis]`, not `[counters.redis]`. `[redis.tls]` takes the settings of the rate-limit policies' Redis TLS.
- Q: A request that would charge more than 64 usages of one budget? A: It is charged to the first 64 (values sorted). Before, the budget was not applied to it.
- Q: Can a split by an expression create counters without bound? A: No: after 100,000 distinct values in a period the rest are charged together.
- Q: Redis with the default key prefix? A: Allowed, with a warning that organizations sharing a Redis need their own prefix.

### Session 2026-12-11

- Q: Is the bound on distinct split values shared between gateways? A: No. Each gateway runtime applies it.
- Q: Does the bound remember its values across a budget change? A: No. It starts empty; spend already counted stays.
- Q: A split value that is literally `(other)`? A: It is counted with the values beyond the bound.

## User Scenarios & Testing *(mandatory)*

Actors:

- **Admin**: creates budgets in the Agent control plane, or through the gateway's own API.
- **Caller**: an application, agent or user sending LLM requests through the gateway.
- **Platform operator**: runs one or more gateways and, for several gateways, the shared Redis.

### User Story 1 - A Block budget refuses requests at its block point (Priority: P1)

An admin sets "$1,000 a month on the `openai` provider, block at 99%". Callers use the gateway normally until recorded spend reaches $990 in the month. From then on, requests the budget covers are refused with HTTP 429 naming the budget and when it resets, until the period resets or the limit is raised.

**Why this priority**: stopping runaway spend is the core value; everything else builds on matching and counting correctly.

**Independent Test**: one gateway, one Block budget of a few cents on one provider; send requests until the next one is refused; check a request to another provider still passes.

**Acceptance Scenarios**:

1. **Given** an active Block budget of $1,000 per month at 99% with $989.50 spent, **When** a covered request costing $0.80 completes, **Then** spend is $990.30 and the next covered request is refused with 429.
2. **Given** a refusal, **When** the caller reads it, **Then** the body lists each used-up budget once (name, limit, period, reset time), a `Retry-After` header gives the seconds until the last listed budget resets, `x-should-retry: false` tells client libraries not to retry, and no caller identity (key name, user, claim value) appears.
3. **Given** a used-up budget, **When** a request is not covered by it (other provider, exempt traffic), **Then** it is served.
4. **Given** a used-up budget, **When** its amount is raised above spend, **Then** covered requests are served again within seconds.
5. **Given** a used-up monthly budget, **When** the UTC month ends, **Then** spend restarts at zero and covered requests are served.
6. **Given** several budgets cover a request, **When** any one has a used-up Block allowance, **Then** the request is refused and all used-up budgets are listed.

### User Story 2 - Spend is one total across gateways (Priority: P1)

An operator runs three gateways sharing one Redis. One budget covers traffic on all of them. Spend from every gateway adds up to one total, so the budget blocks at about the same point whichever gateway serves the traffic.

**Why this priority**: per-gateway counting would multiply every limit by the number of gateways.

**Independent Test**: two gateways on one Redis; send covered traffic to both; compare the spend each reports and check refusal on both after the block point.

**Acceptance Scenarios**:

1. **Given** two gateways and one budget, **When** each serves $300 of covered traffic, **Then** both report $600 spent within a few seconds.
2. **Given** gateway A used up a budget, **When** the next covered request reaches gateway B, **Then** B refuses it within a few seconds.
3. **Given** a spend report is delivered twice (retry), **When** applied, **Then** it is counted once.

### User Story 3 - Budgets reach the gateway and stay there (Priority: P1)

Budgets created in the control plane reach the gateway within seconds, survive gateway restarts, and keep being enforced while the control plane is unreachable. Disabled budgets are kept and listed but enforce nothing; deleted budgets are removed, while the spend counted under their key stays until it expires.

**Why this priority**: enforcement must not depend on the control plane being up.

**Independent Test**: create, edit, disable and delete a budget from a control plane stub; check the gateway after each change and after a restart with the control plane down.

**Acceptance Scenarios**:

1. **Given** a new budget in the control plane, **When** it is saved, **Then** the gateway enforces it within about 5 seconds.
2. **Given** a restart while the control plane is down, **When** covered traffic arrives, **Then** the previously received active budgets are enforced.
3. **Given** a disabled budget, **When** covered traffic arrives, **Then** it is neither refused nor counted by that budget.
4. **Given** a budget the control plane no longer lists, **When** the gateway reconnects, **Then** it is removed.
5. **Given** a control-plane budget, **When** an operator tries to change or delete it through the gateway API, **Then** the gateway answers 409: it is read-only there.

### User Story 4 - A gateway on its own runs budgets silently (Priority: P1)

A gateway with no control plane token runs budgets from its own API. It makes no attempt to reach a control plane, pushes nothing, and logs no sync warnings or errors.

**Why this priority**: development and air-gapped use; budgets must not change flows that do not use them.

**Independent Test**: start the gateway without a control plane token; run create, read, update, delete, enforcement and a restart; check the logs for sync, push or connect lines.

**Acceptance Scenarios**:

1. **Given** no control plane token, **When** the gateway starts, **Then** it says the token is not configured and attempts no connection, sync or push.
2. **Given** that gateway, **When** budgets are created, enforced and the gateway restarts, **Then** the budgets survive and the logs stay free of sync, push and connect warnings or errors.

### User Story 5 - Allow budgets and unpriced requests (Priority: P2)

An admin sets an Allow budget to track spend without refusing. A model with no price in the catalog is served and charged $0, and counted as unpriced so the admin can see it.

**Independent Test**: exceed an Allow budget and check requests still pass and spend still grows; send a request to a model with no price and check $0 spend and the unpriced count.

**Acceptance Scenarios**:

1. **Given** an Allow budget past its limit, **When** covered requests arrive, **Then** they are served and spend keeps growing.
2. **Given** a model with no price, **When** a covered request completes, **Then** it is served, charged $0 and counted as missing price; the missing price alone never causes a refusal.
3. **Given** a response with no token usage, **When** it completes, **Then** it is charged $0 and counted as usage unavailable.
4. **Given** a Block budget that is already used up, **When** a request to an unpriced model arrives, **Then** it is refused like any other covered request (the price is not known at admission).

### User Story 6 - Filters, separate limits and exemptions (Priority: P2)

A budget can cover everything, or only requests matching filters: an LLM provider, a project, an agent, an API key, an environment, or a condition on the caller's verified token claims. It can give one shared limit, or a separate limit per value (each user, team, agent, key, provider or environment). Exemptions leave matching traffic out of one budget.

**Independent Test**: "each user gets $50 a month" with one exempt user; send traffic from three users and check three separate limits and the exempt user never counted or blocked by it.

**Acceptance Scenarios**:

1. **Given** a budget separate per user, **When** two users call, **Then** each spends from their own limit and one being used up does not refuse the other.
2. **Given** a budget for team R&D (`'R&D' in request.Auth.Claims["groups"]`), **When** a request has no such claim, **Then** the budget does not cover it and the request never fails because of it.
3. **Given** an exemption for one user, **When** that user calls, **Then** that budget neither counts nor refuses the request; other budgets still apply.
4. **Given** a request carries two groups and the budget is separate per group, **When** it completes, **Then** its full cost is charged to each matching group's limit.
5. **Given** a budget filtered to project `api-platform` and agent `support-agent`, **When** that agent's request arrives through its route, **Then** it is covered; a direct call to the provider is not.

### User Story 7 - The gateway's own budget API (Priority: P2)

An operator creates, lists, reads, updates and deletes budgets with the gateway's management API (JSON or YAML) and sees the current period's spend on each, and per limit at `/budgets/{name}/usage`. These budgets stay on their gateway.

**Independent Test**: create a budget from YAML, read it back with spend, update its amount, try to change its period (rejected), delete it, create it again and check the spend continues.

**Acceptance Scenarios**:

1. **Given** a valid budget, **When** posted, **Then** the gateway answers 201 with the budget and its current-period spend.
2. **Given** a budget with several mistakes, **When** posted, **Then** one 400 lists every mistake by field.
3. **Given** a stored budget, **When** an update changes its budget key, period, filters or separate-limit type, **Then** it is rejected naming the field; amount, action, block point, exemptions, labels and status can change.
4. **Given** a budget that is deleted and created again under the same name in the same period, **When** it is used, **Then** its spend continues from what was spent; another name or `spec.budgetKey` starts at $0.

### User Story 8 - Cost tracking and reporting to the control plane (Priority: P2)

With a control plane connected, the gateway reports each budget's spend per limit and the cost of every LLM request per month, project, agent, API key, user, provider, model and environment, whether or not a budget covers it. It also sends its model price list so the control plane can show prices.

**Independent Test**: connect to a control plane stub, send covered and uncovered traffic, check the totals received.

**Acceptance Scenarios**:

1. **Given** a covered and an uncovered request, **When** the gateway reports, **Then** the covered one is in that budget's spend, and both are in cost usage, each counted once.
2. **Given** a request exempt from a budget, **When** reported, **Then** it is not in that budget's spend but is in cost usage.
3. **Given** the control plane was unreachable, **When** it reconnects, **Then** the current totals arrive, including what was counted meanwhile, and enforcement was unaffected meanwhile.
4. **Given** a total is sent again (reconnect or retry), **When** the control plane already has it, **Then** nothing is counted twice: it keeps the higher total of each source.

### User Story 9 - Off by default; works without Redis (Priority: P3)

A gateway that does not use budgets runs exactly as before. One gateway can use budgets without Redis (spend in memory, lost on restart). When Redis cannot be reached, counting continues in memory and is merged back when Redis returns.

**Acceptance Scenarios**:

1. **Given** both switches off, **When** a request passes, **Then** no budget policy runs, the budget API answers 404, and nothing is sent to a control plane.
2. **Given** no Redis, **When** the gateway restarts, **Then** budget spend and the controller's live cost counters restart at zero; cost already delivered under the previous source remains in the control plane.
3. **Given** Redis becomes unreachable, **When** traffic continues, **Then** it is still counted and enforced against the last known totals, and added to Redis once it is back.

## Edge Cases

- A request matches no budget: it is served and, with cost tracking on, still counted in cost usage.
- A request admitted just before the block point completes after it: charged in full; spend can exceed the block point (bounded overshoot, as with requests in flight).
- A response with a status below 400 that carries usage is charged, also when the stream fails later; a response with status 400 or above stores nothing.
- The first request on a limit, and any arriving before its first sync, are admitted against $0.
- A period boundary passes while a request runs: it is charged to the period it was admitted in.
- A claim is missing, empty or of the wrong type: the budget does not cover the request; the request never fails.
- A request would charge more than 64 limits of one budget (a multi-valued claim): it is charged to the first 64, values in sorted order.
- A split by an expression reaches 100,000 distinct values in a period: further values are charged together to one limit, `(other)`.
- An expression that does not compile, returns the wrong type, or costs too much to run on every request is rejected when the budget is saved.
- A budget changed or deleted while a request is in flight: the request is charged to the limits it was admitted against.
- A request through an agent's route is counted once, not again on the provider route it is forwarded to.
- An agent route with several providers is counted on the provider route, so project and agent filters do not match there.
- Raising the amount lifts a block within about a second of the update arriving; lowering it below spend blocks at once.
- A budget naming an LLM provider that is not on this gateway is rejected when posted to the gateway API; one sent by the control plane is stored and never matches.
- The control plane does not support budgets (answers 404): the gateway keeps its stored budgets and does not retry.
- A multi-replica gateway: a change on one replica reaches the others' policy engines through the event hub.

## Requirements *(mandatory)*

### Functional Requirements

Switches

- **FR-001**: Budget enforcement MUST be off by default (`[ai_cost.budgets] enabled`); off, the budget API answers 404, no control-plane budgets are fetched or applied, and no budget is enforced.
- **FR-002**: Cost tracking MUST have its own switch (`[ai_cost.tracking] enabled`), independent of budget enforcement; on, every LLM request's cost is counted and reported even with no budget.
- **FR-002a**: One system policy, `choreolabs_apip_sys_ai_cost`, MUST do both. The gateway places it on LLM provider routes and single-provider LLM proxy routes when either switch is on. The Helm chart sets the switches under `gateway.config.ai_cost`.

Receiving and keeping budgets

- **FR-003**: The gateway MUST apply control-plane budget create, update, disable, enable and delete within about 5 seconds (`budget.created`, `budget.updated`, `budget.deleted`), and fetch the full list (`GET /budgets`) on every connect, keeping newer copies and removing control-plane budgets no longer listed.
- **FR-003a**: Only one such sync MUST run at a time. It MUST delete the unlisted budgets before it saves the listed ones, and MUST delete only budgets it held before it asked for the list. It MUST NOT bring back a budget a live event deleted during the sync, nor replace a budget with an older copy.
- **FR-004**: Active and inactive budgets MUST be stored in their own `budgets` table so a restart enforces them without the control plane; a delete MUST remove the budget and keep its spend (FR-029). PostgreSQL and SQL Server need the release's storage migration.
- **FR-005**: A budget from the control plane MUST be read-only in the gateway API (409) and never pushed back.
- **FR-006**: An older or repeated control-plane copy MUST NOT overwrite a newer one.

Gateway budget API

- **FR-007**: The gateway MUST let an operator create, list, read, update and delete budgets at `/api/management/v1/budgets` (JSON or YAML; admin role; at most 64 KiB, else 413), and read per-limit spend at `/budgets/{name}/usage` (paged, highest spend first). Budgets can also be loaded from gateway files.
- **FR-007a**: A budget MUST be `apiVersion: gateway.choreolabs.com/v1`, `kind: Budget`, with `metadata` (`name`, up to 10 `labels`, `annotations`) and `spec` (`budgetKey`, `status`, `limit` with `amount`, `period`, `action`, `blockAt` and `splitBy`, up to 20 `filters`, up to 100 `exemptions`).
- **FR-008**: Validation MUST report each field error as a short generic message with the field in `errors[].field`; unknown fields are rejected. The schema errors are reported together; the checks after it (block point, label keys, the shape of filters, split and exemptions, expressions) run in that order, and the errors of the first one to fail are reported.
- **FR-009**: After creation only status, amount, action, block point, exemptions and labels MUST change; the artifact-id annotation, `spec.budgetKey`, period, separate-limit type and filters are fixed. An omitted `filters` equals an empty list.
- **FR-010**: `blockAt` (1 to 100, default 100) MUST apply only to `block`; with `allow` it is an error.
- **FR-011**: The gateway MUST refuse `displayName`, `description` and `warnings`, from its API, its files and the control plane.
- **FR-012**: Budgets made through the gateway MUST NOT be sent to the control plane.

Matching

- **FR-013**: A budget MUST cover a request only when it is active and every filter type matches (AND); several filters of one type are alternatives, except that each `attribute` filter is a condition of its own; none means all LLM usage.
- **FR-014**: Filter, separate-limit and exemption types MUST be `llmProvider`, `project`, `agent` (with its project), `apiKey`, `environment` (by its ID) and `attribute` (expression over the verified request, including token claims).
- **FR-015**: Token-derived values MUST come from the gateway's verified authentication context. A missing or invalid value means no match and MUST NOT fail the request.
- **FR-016**: Separate limits MUST create one limit per distinct value of one type, only when first used; a multi-valued attribute charges every matching value.
- **FR-016a**: A request MUST charge at most 64 limits of one budget: the first 64 values in sorted order.
- **FR-016b**: For a budget split by `attribute`, a gateway runtime MUST keep at most 100,000 distinct values per budget and period. Further values are charged to one limit, `(other)`, once per request, and one warning is logged per budget and period.
- **FR-017**: An exemption MUST remove matching traffic from that one budget: no counting, no refusal by it.
- **FR-018**: A request through an agent's route MUST be counted once, on that route. The proxy route stamps the forwarded request with a token private to the controller; the provider route skips a stamped request and always removes the stamp.

Admission and refusal

- **FR-019**: Admission MUST NOT wait on the network; it uses totals the policy engine already holds plus its own unreported spend.
- **FR-020**: A request MUST be refused when any matching, non-exempt Block limit has spent at least amount times `blockAt` percent. `allow` MUST never refuse.
- **FR-021**: A refusal MUST be HTTP 429 (throttling fault, code 900806) with `Retry-After` and `x-should-retry: false`, and the body `{"error":{"message","type":"insufficient_quota","param":null,"code":"900806","budgets":[...]}}`, each used-up budget once, in name order, with `budget`, `limit` (its amount), `period` and `resetsAt`. It MUST NOT show the values a limit is separated by. The body is the same with the gateway's OpenAI error format on or off.
- **FR-022**: The first request on a limit MUST be admitted at once against $0.
- **FR-023**: A raised amount or a new period MUST lift a block; a lowered amount below spend MUST block at once.

Counting

- **FR-024**: After each response with a status below 400 the gateway MUST charge the cost to every matching limit of the period the request was admitted in, once. A response with status 400 or above, and a request refused before it reaches the backend, MUST store nothing.
- **FR-025**: A request without a calculated cost, or whose response carried no token usage, MUST be charged $0 and counted as unpriced (missing price, or usage unavailable).
- **FR-026**: Budget spend MUST be counted in a store shared by all gateways of a budget (Redis), written by the policy engines, or in the controller's memory when Redis is not configured.
- **FR-026a**: AI cost MUST be kept as running totals per (month, project, agent, API key, user, provider, model, environment), in Redis when it is configured, otherwise in the gateway-controller's memory, and never in the controller database. A model name is kept to at most 128 characters. In Redis a total expires 40 days after its last add; in memory a sent total is forgotten 32 days, and any total 93 days, after its month starts. With both switches off, no counter service runs.
- **FR-027**: Counting MUST be in memory on the request path, synced about once a second; a resent report MUST apply once while its ID is remembered (per source and report ID, 10 minutes); one resent after a longer outage, whose first send was applied, is applied again.
- **FR-028**: With Redis configured, while it is unreachable the policy engine MUST keep counting on top of the totals last read, try again after 1 s doubling to 30 s, and add what it counted once Redis returns. Nothing goes through the controller. The gateway MUST start and serve while Redis is down.
- **FR-029**: Budget counters MUST expire 40 days after their last add. Deleting, editing, disabling or enabling a budget MUST NOT remove spend. A budget counts under `spec.budgetKey` (1 to 64 of letters, digits, `.`, `_`, `-`), else its name; no two budgets of a gateway share a key. The counter timings are not configurable.

Redis

- **FR-029a**: The gateway-controller and the policy engine MUST read the connection from top-level `[redis]`: `enabled`, `address`, `username`, `password`, `db`, `key_prefix` and `tls`. The template reads `APIP_GW_REDIS_*` variables. The Helm chart sets `gateway.config.redis`, with the password from `gateway.controller.redis.passwordSecretRef`.
- **FR-029b**: `[redis.tls]` MUST take `enabled`, `ca_file`, `server_name`, `insecure_skip_verify`, `cert_file` and `key_file`, those of the rate-limit policies' Redis. TLS is 1.2 or later. `cert_file` and `key_file` are set together and read at startup, so a wrong path or a mismatched pair stops the gateway; skipping verification logs a warning.
- **FR-029c**: With Redis on and `key_prefix` left at the default, each process MUST log one warning to give each organization its own prefix if organizations share the Redis.

Reporting to the control plane

- **FR-030**: With a control plane connected, the gateway MUST report budget spend per budget, period and limit as running totals in `budget.usage` (`usages[]` with `budget`, `periodStart`, `usageUuid`, `source`, `usage`, `spent`, `unpricedRequests`), as they change, at most 500 a message, again on every (re)connect, and for a budget's current period when it is created.
- **FR-030a**: AI cost MUST be reported as running totals over the existing control-plane WebSocket: `{"type":"cost.report","payload":{"rows":[...]}}`, each row with `source`, `month` (YYYY-MM-01), `costKey` (UUIDv5 of the dimension values), `project`, `agent`, `apiKey`, `user`, `llmProvider`, `model`, `environment` (empty = unknown), `cost`, `missingPriceRequests`, `usageUnavailableRequests`. There is no acknowledgement.
- **FR-030b**: A `source` MUST identify one counter: a Redis hash, or a counter in one controller's memory. The control plane keeps the higher total of each source and adds the sources up, so a repeated, late or lower total changes nothing.
- **FR-030c**: `cost` MUST be a canonical non-negative decimal rounded to 6 decimals. REST responses MUST write an amount as `0`, or with two to six decimals.
- **FR-030d**: Changed totals MUST be sent every second, at most 500 rows a message; a failed send is tried again after 5 seconds, and all totals are sent again on every (re)connect. While 100,000 totals or more wait in memory, the gateway MUST log a warning once a minute.
- **FR-031**: On graceful shutdown the gateway MUST send the changed cost totals within 3 seconds. Without Redis, what is not sent by then is lost with the process.
- **FR-032**: With cost tracking or budgets on, it MUST send its model price file (at most 2 MiB) to the control plane after every connect; a problem with the file MUST NOT stop the gateway.
- **FR-033**: Without a control plane token it MUST do none of the above and stay silent. Cost is not sent to an on-prem control plane.

Analytics

- **FR-034** (WITHDRAWN 2026-12-05): nothing about budgets is added to analytics events.

Kubernetes

- **FR-035**: The gateway operator MUST turn a `Budget` resource (`gateway.choreolabs.com/v1`, with `spec.budgetKey`) into calls to the budget API of the first gateway whose `apiSelector` accepts it (scope `Cluster`, the default, accepts every `Budget`; `Namespaced`, one in a listed namespace; `LabelSelector`, one whose labels match), and delete the budget with the resource.

Logs

- **FR-036**: Budget and cost code MUST NOT log header values, bodies, tokens, keys or end-user identifiers, or text a remote server sent; the ID of a budget is logged.

### Key Entities

- **Budget**: `kind: Budget`; name (handle, unique), labels, annotations, status (active or inactive), budget key, limit (amount in USD, period day/week/month UTC, action block/allow, block point, optional separate-limit type), filters, exemptions.
- **Limit (allowance)**: spend for one budget key, one period and, when separate, one value. Created on first use. The gateway API calls it a usage.
- **Spend**: USD charged to a limit; **unpriced count**: requests charged $0.
- **Cost usage**: USD and unpriced counts per month and (project, agent, API key, user, provider, model, environment), reported as running totals.
- **Counter store**: Redis or controller memory holding budget spend and cost totals.
- **Source**: the identity of one counter, sent with its totals so the control plane can add different counters up.
- **Control-plane budget / gateway budget**: origin of a stored budget; decides who may change it.

## Success Criteria *(mandatory)*

Targets for the gateway.

- **SC-001**: With the Redis store, a used-up limit is refused on another gateway within 2 seconds, apart from the first request that gateway has on that limit (FR-022).
- **SC-002**: A budget change from the control plane is enforced within 5 seconds.
- **SC-003**: Admission makes no network call; budget matching adds at most 10 ms at p99.
- **SC-004**: A repeated spend report, usage message or cost total never changes a total (checked by tests, including dropped connections and a control-plane stub that applies the source rule).
- **SC-005**: A standalone gateway logs no sync, push or connect warning or error through create, enforcement and restart.
- **SC-006**: With both switches off, LLM routes have no budget policy and the budget API answers 404.
- **SC-007**: After a block, spend can exceed the block point only by requests admitted before the block point was seen.

## Assumptions

- Budgets are USD only; periods are UTC day, ISO week (Monday) and month.
- Organization-level budgets; a project, agent, API key or environment is a filter.
- The control plane owns warnings, notification channels and history; the gateway shows only the current period.
- Several gateways share budget spend only through Redis; without it, each controller counts alone. With Redis, the controllers send the same totals under the same sources, so nothing is counted twice.
- All gateways of one organization use the same Redis, with persistence on and eviction off; organizations that share one Redis set different `key_prefix` values. Loss of Redis data is the operator's concern: run it highly available.
- Without Redis, a restarted controller counts under new sources. What the control plane already has stays and counts; what was not sent is lost.
- Model prices come from the price file the llm-cost policy reads; a model absent from it is unpriced.
- The Agent control plane sets the project, agent and environment annotations on an agent's route; direct provider calls name none of them.

## Implementation

- **Placement**: the AI cost system policy goes on a route after authentication and just before `llm-cost` or `azure-llm-cost`, so that in the response phase it reads the cost they publish. A route with neither gets `llm-cost` added; a gateway built without it charges $0.
- **Phases**: request headers to admit or refuse; the response body, streamed, to charge. The limits charged are the ones kept at admission.
- **Delivery**: the controller stores budgets in its `budgets` table and publishes the active ones to the policy engine as lazy resources of type `Budget`.
- **Counter sync**: the policy engine counts in memory and syncs every second, with Redis directly when it is configured, otherwise with the controller over a gRPC stream on its policy server that carries JSON.
- **Counter names**: namespaces `budget` (spend) and `budget-unpriced` (requests charged $0); a counter ID is the budget key followed by the separated values.
- **Redis keys**, under `key_prefix`: the hashes `budget:<usage>:<period start>` and `cost:<values>:<month>`, `changed` (hashes added to since they were last sent) and `report:<id>` (an applied report). The braces of the default `{apip}:` are a cluster hash tag, so a report's keys share one slot.
- **Policy code**: `gateway/system-policies/ai-cost` (matching, admission, charging, refusal, cost counting) and `gateway/gateway-runtime/policy-engine/internal/counters` (sync).
- **Controller code**: `gateway/gateway-controller/pkg/service/budget` (validation and storage), `pkg/controlplane` (budget sync, usage and cost reports, price file) and `pkg/counters` (counter totals).
- **Shared code**: `gateway/common/counterstore` (Redis), `gateway/common/counterproto` (engine and controller messages) and `common/budgetspend` (counter IDs, periods and amount formats, the same for the control plane).
- **Kubernetes**: `kubernetes/gateway-operator/internal/controller/budget_controller.go`.
