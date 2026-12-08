# AI cost management

The AI Gateway can cap and count what LLM traffic costs, in US dollars. It has two features,
and both are off by default:

- **Budgets** — a spend limit per day, week or month that refuses requests, or only counts them.
- **Cost tracking** — what LLM usage costs each month, reported to a control plane.

---

## Before you turn it on

- **Database.** SQLite upgrades itself. On PostgreSQL or SQL Server, first apply the storage
  migration of the release you are upgrading to (`gateway/migrations/storage/`).
- **Redis.** Without it, spend is held in the gateway-controller's memory: it is not shared with
  other gateways, and a restart loses it. Use Redis outside a first try-out. See
  [Share spend through Redis](#share-spend-through-redis).
- **Prices.** The `llm-cost` policy calculates costs from its pricing file
  (`[policy_configurations.llm_cost_v1]`).

## Turn it on

In `config.toml`:

```toml
[ai_cost_management.budgets]
enabled = true

# Only for a gateway connected to a control plane.
[ai_cost_management.tracking]
enabled = true
```

With the Helm chart, set `gateway.config.ai_cost_management.budgets.enabled` and
`gateway.config.ai_cost_management.tracking.enabled`.

Budgets then apply to every LLM provider, and to every LLM proxy that uses a single provider.
The gateway adds what it needs to those routes; you attach no policy yourself.

## Create a budget

This budget lets each API key of the LLM provider `openai-provider` spend $50 a day, and refuses
a key's requests once it has spent $45.

The provider must exist first, or the budget is refused. Use
`gateway/examples/openai-provider.yaml`, which authenticates callers by API key: a request
without an API key is not counted by a budget split by `apiKey`.

```yaml
apiVersion: gateway.api-platform.choreolabs.com/v1
kind: Budget
metadata:
  name: openai-daily-per-key
spec:
  limit:
    amount: "50.00"
    period: day
    action: block
    blockAt: 90
    splitBy:
      type: apiKey
  filters:
    - type: llmProvider
      id: openai-provider
```

```bash
curl -X POST http://localhost:9090/api/management/v1/budgets \
  -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" \
  -H "Content-Type: application/yaml" \
  --data-binary @budget.yaml
```

On Kubernetes, apply a `Budget` resource instead; the gateway operator sends it to the gateway.

## What a budget says

| Field | Meaning |
|---|---|
| `limit.amount` | Positive amount with up to 2 decimal places. |
| `limit.period` | `day`, `week` (from Monday) or `month`, in UTC. |
| `limit.action` | `block` refuses requests; `allow` only counts. |
| `limit.blockAt` | `block` only: the percentage of the amount that refuses. 1 to 100, default 100. |
| `limit.splitBy` | Gives each LLM provider, project, agent, environment, API key or attribute value its own limit. Omit it for one shared limit. |
| `filters` | What the budget counts. Omit it to count all LLM usage. |
| `exemptions` | Matching traffic is left out. |
| `status` | An `inactive` budget is kept but matches nothing. |

- Filters of different types must all match. Several of one type are alternatives, except
  `attribute` filters, which must all hold.
- An `attribute` filter, split or exemption is a CEL expression over the request, for example
  `'x-team' in request.Headers && request.Headers['x-team'][0] == 'admin'`.
- An `apiKey` is the name of the API key the request authenticated with.
- `project`, `agent` and `environment` come from annotations on an agent's LLM proxy
  (`gateway.api-platform.wso2.com/project-id`, `gateway.api-platform.choreolabs.com/agent-id`
  and `.../environment-id`). A control plane sets them.

## At the limit

- A `block` budget answers `429`, a throttling fault with code `900806`.
- Cost is added when a response ends, so requests already in progress can take spend past the
  limit.
- A response with status 400 or above is neither charged nor counted.
- A request whose cost cannot be calculated is charged $0 and counted as unpriced.

## See what was spent

```bash
curl -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" \
  http://localhost:9090/api/management/v1/budgets/openai-daily-per-key/usage
```

The answer lists the current period's `spent` and `unpricedRequests`, one entry for each value
of `splitBy`.

Spend is counted under the budget's name, so deleting a budget and creating it again in the same
period continues its spend. To choose the name it is counted under, set the annotation
`gateway.api-platform.choreolabs.com/budget-key`.

## Share spend through Redis

Every gateway of one organization must use the same Redis (or Valkey) so that a limit holds
across them. Keep persistence on and eviction off.

```toml
[counters.redis]
enabled = true
address = "redis.example.internal:6379"
password = '{{ env "APIP_GW_COUNTERS_REDIS_PASSWORD" "" }}'
```

With the Helm chart, set `gateway.config.counters.redis.enabled` and `.address`, and give the
password as a Secret in `gateway.controller.redis.passwordSecretRef`.

Give each organization its own `key_prefix` if several share one Redis.

## Reference

- [AI cost management REST API](../rest-apis/gateway/ai-cost-management.md)
- Example: `gateway/examples/budget.yaml`
