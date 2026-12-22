# AI cost management

A **budget** is a spend limit on LLM traffic, in US dollars, per day, week or month. The gateway
adds up what each LLM response cost, and refuses further requests once a budget is used up. This
page shows you how to turn budgets on, enforce them through the management API, and see what was
spent.

This page is for the **platform administrator** who decides how much may be spent, and by whom.
Every budget operation, reading included, needs the `admin` role.

## Before you start

The examples send requests to the management API at `http://localhost:9090/api/management/v1` as
the `admin` user. Replace *`<password>`* with that user's password.

- **An LLM provider must be deployed** before a budget can name it. The examples use
  `openai-provider` from `gateway/examples/openai-provider.yaml`, which authenticates callers by
  API key.
- **Costs come from the pricing file** the `llm-cost` policy reads
  (`[policy_configurations.llm_cost_v1]`).
- **On PostgreSQL or SQL Server,** apply the release's storage migration
  (`gateway/migrations/storage/`) before you turn budgets on. SQLite upgrades itself.

## Turn on budgets

Add this to `configs/config.toml` and restart the gateway:

```toml
[ai_cost.budgets]
enabled = true
```

With the Helm chart, set `gateway.config.ai_cost.budgets.enabled`.

The gateway then checks budgets on every LLM provider, and on every LLM proxy that uses a single
provider. You attach no policy yourself.

A second switch, `[ai_cost.tracking]`, reports what all LLM traffic costs to a control
plane. Budgets don't need it.

## Create a budget that blocks

This budget lets all traffic to `openai-provider` spend $100 a day, and refuses requests once $90
has been spent:

```bash
curl -s -X POST http://localhost:9090/api/management/v1/budgets \
  -u admin:<password> \
  -H "Content-Type: application/yaml" \
  --data-binary @- <<'EOF'
apiVersion: gateway.choreolabs.com/v1
kind: Budget
metadata:
  name: openai-daily
spec:
  limit:
    amount: "100.00"
    period: day
    action: block
    blockAt: 90
  filters:
    - type: llmProvider
      id: openai-provider
EOF
```

A successful request returns `201` with the budget and a `status` that holds the current period's
spend. The budget applies to new requests within a few seconds, with no redeployment.

- `amount` is a positive number with up to two decimal places, written as text.
- `period` is `day`, `week` (from Monday) or `month`, in UTC.
- `blockAt` is the percentage of the amount at which requests are refused, 100 by default.
- Without `filters`, the budget counts all LLM traffic through the gateway.

## Give each caller its own limit

`splitBy` gives every value its own allowance. This budget lets each API key spend $5 a day:

```bash
curl -s -X POST http://localhost:9090/api/management/v1/budgets \
  -u admin:<password> \
  -H "Content-Type: application/yaml" \
  --data-binary @- <<'EOF'
apiVersion: gateway.choreolabs.com/v1
kind: Budget
metadata:
  name: per-key-daily
spec:
  limit:
    amount: "5.00"
    period: day
    action: block
    splitBy:
      type: apiKey
  filters:
    - type: llmProvider
      id: openai-provider
EOF
```

You can split by `llmProvider`, `apiKey`, `project`, `agent`, `environment`, or by an
`attribute`: a CEL expression over the request, such as a token claim or a header.

A request that has no value to split by, such as a request without an API key here, isn't counted
by that budget.

`project`, `agent` and `environment` are known only for an agent's LLM proxy, from annotations a
control plane sets on it.

## Count without blocking, and leave traffic out

With `action: allow`, a budget counts spend and never refuses. `exemptions` leaves matching
traffic out of a budget. This one counts everything a team spends in a month, except requests its
platform engineers send:

```bash
curl -s -X POST http://localhost:9090/api/management/v1/budgets \
  -u admin:<password> \
  -H "Content-Type: application/yaml" \
  --data-binary @- <<'EOF'
apiVersion: gateway.choreolabs.com/v1
kind: Budget
metadata:
  name: research-monthly
spec:
  limit:
    amount: "500.00"
    period: month
    action: allow
  filters:
    - type: attribute
      expression: "'x-team' in request.Headers && request.Headers['x-team'][0] == 'research'"
  exemptions:
    - type: attribute
      expression: "'x-role' in request.Headers && request.Headers['x-role'][0] == 'platform'"
EOF
```

Filters of different types must all match. Several filters of one type are alternatives, except
`attribute` filters, which must all hold.

A header a caller sets is only as trustworthy as the caller, and a caller can send a different
value with every request, each getting its own allowance. To enforce a limit, prefer a token claim
or an API key. A split by an expression keeps counters for at most 100,000 different values in a
period in each gateway runtime; the spend of values beyond that is counted together.

## What a caller gets at the limit

When a `block` budget is used up, the gateway answers `429` without calling the provider:

```http
HTTP/1.1 429 Too Many Requests
Content-Type: application/json
Retry-After: 49192
x-should-retry: false

{
  "error": {
    "message": "Budget used up. Retry after budget(s) resets.",
    "type": "insufficient_quota",
    "param": null,
    "code": "900806",
    "budgets": [
      {"budget": "openai-daily", "limit": "100.00", "period": "day", "resetsAt": "2026-12-09T00:00:00Z"}
    ]
  }
}
```

The body has OpenAI's error shape. `type` is `insufficient_quota`, which marks a used-up spending
limit rather than a rate limit, and `budgets` lists every budget that is used up.

`Retry-After` is the number of seconds until the budget resets, which can be hours or days.
`x-should-retry: false` tells LLM client libraries, such as the OpenAI and Anthropic ones, to
return the error at once instead of waiting that long and retrying. A client of your own should
do the same.

Cost is added when a response ends, so requests already in progress can take spend past the limit.
A response with status 400 or above is neither charged nor counted. A request whose cost can't be
calculated is charged $0 and counted as unpriced.

## See what was spent

Read one budget's current period:

```bash
curl -s http://localhost:9090/api/management/v1/budgets/per-key-daily/usage \
  -u admin:<password>
```

The response lists `spent` and `unpricedRequests`, one entry for each value of `splitBy`. Use
`limit` and `offset` to page through them.

To list every budget with its total spend:

```bash
curl -s http://localhost:9090/api/management/v1/budgets \
  -u admin:<password>
```

## Change or turn off a budget

Send the whole budget again. You can change its amount, `action`, `blockAt`, exemptions, labels
and `status`. Its name, `period`, `splitBy` and filters are fixed; to change those, delete the
budget and create another.

This raises the limit to $150 and turns the budget off for now:

```bash
curl -s -X PUT http://localhost:9090/api/management/v1/budgets/openai-daily \
  -u admin:<password> \
  -H "Content-Type: application/yaml" \
  --data-binary @- <<'EOF'
apiVersion: gateway.choreolabs.com/v1
kind: Budget
metadata:
  name: openai-daily
spec:
  status: inactive
  limit:
    amount: "150.00"
    period: day
    action: block
    blockAt: 90
  filters:
    - type: llmProvider
      id: openai-provider
EOF
```

An `inactive` budget is kept but matches no traffic. Budgets that came from a control plane are
read-only here; changing one returns `409`.

### With a control plane

A gateway connected to a control plane sends the budgets made on it to that control plane: after
each create and update, after each delete, and again for every such budget when the gateway
reconnects. This happens only while deployment sync is on (`deployment_sync_enabled` under
`[controller.controlplane]`), and never when the control plane is an on-premises WSO2 API
Manager. If the control plane does not import budgets, it rejects them and the rest of the push
still goes through, because a reconnect sends the budgets in a request of their own; the gateway
logs the failure, and the budgets keep working here.

A delete is sent once. If the gateway is disconnected or the push fails, the control plane never
gets it, because a reconnect sends only the budgets the gateway still has, and the control plane
keeps that gateway's copy. To clear it, create the budget again on the gateway and delete it while
connected.

## Delete a budget

```bash
curl -s -X DELETE http://localhost:9090/api/management/v1/budgets/openai-daily \
  -u admin:<password>
```

Spend is counted under the budget's name, so a budget you create again with the same name in the
same period continues from what was spent. To start from zero, use another name, or set a
different `spec.budgetKey`.

## Budgets on Kubernetes

The gateway operator turns a `Budget` resource (`gateway.choreolabs.com/v1`) into a call to a
gateway's budget API. It sends the budget to a gateway whose `apiSelector` accepts the resource's
namespace. The default scope, `Cluster`, accepts every namespace, so on a gateway that several
teams share, set the gateway's `apiSelector.scope` to `Namespaced` and list the namespaces that may
create its budgets.

## Share spend through Redis

Without Redis, spend is held in the gateway-controller's memory: gateways don't share it, and a
restart loses it. Use Redis (or Valkey) outside a first try-out, the same one for every gateway
of an organization, with persistence on and eviction off.

```toml
[redis]
enabled = true
address = "redis.example.internal:6379"
password = '{{ env "APIP_GW_REDIS_PASSWORD" "" }}'
```

With the Helm chart, set `gateway.config.redis.enabled` and `.address`, and give the
password as a Secret in `gateway.controller.redis.passwordSecretRef`. Give each organization its
own `key_prefix` if several share one Redis.

To reach Redis over TLS, add `[redis.tls]`. It takes the same keys as the rate-limit policies'
Redis: `ca_file` for a Redis with a private CA (empty uses the system trust store),
`server_name`, `cert_file` and `key_file` for mutual TLS, and `insecure_skip_verify` for tests.

```toml
[redis.tls]
enabled = true
ca_file = "/etc/gateway/redis/ca.pem"
```

The gateway-controller and the gateway runtime both read these files; with the Helm chart, set
`gateway.config.redis.tls` and mount the files at the same path in both pods.

## Related topics

- [AI cost management REST API](../rest-apis/gateway/ai-cost-management.md) — every operation,
  field and response.
- [Authentication and authorization](../rest-apis/gateway/authentication.md) — management API
  users and roles.
- [Error codes](error-codes.md) — the throttling range that code `900806` belongs to.
- `gateway/examples/budget.yaml` — a budget you can apply as it is.
