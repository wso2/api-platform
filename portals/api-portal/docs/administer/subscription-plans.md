# Subscription Plans

A subscription plan (also called a subscription plan) is a named usage tier that controls how much of an API a developer can consume. You attach one or more plans to each API you publish, and developers choose a plan when subscribing.

Plans can enforce:
- Request rate limits (`requestcount`)
- Event count limits (`eventcount`) for async APIs

## Default Plans

When `auto_create_subscription_plans = true` is set in `config.toml` under `[organization]` (the default), the portal automatically creates five standard plans for every new organization:

| Plan | Description |
|---|---|
| `Bronze` | 1,000 requests per minute |
| `Silver` | 2,000 requests per minute |
| `Gold` | 5,000 requests per minute |
| `Unlimited` | Unlimited requests |
| `AsyncUnlimited` | Unlimited events, for async/webhook APIs |

You can create additional custom plans alongside these defaults.

## Create a Subscription Plan

> **Authentication:** The examples below use a `$TOKEN` variable. Obtain a Bearer token first:
> ```bash
> TOKEN=$(curl -sk -X POST "https://localhost:9243/api/portal/v0.9/auth/login" \
>   -d "username=<admin-username>&password=<admin-password>" | jq -r .token)
> ```

Use the `SubscriptionPlan` manifest format:

```yaml
# plan.yaml
apiVersion: api-portal.api-platform.wso2.com/v1
kind: SubscriptionPlan

metadata:
  name: Enterprise

spec:
  displayName: Enterprise Plan
  type: requestcount
  requestCount: 10000
  description: Dedicated capacity for enterprise customers
```

```bash
curl -k -X POST https://localhost:9543/api-portal/api/v0.9/subscription-plans \
  -H "Authorization: Bearer $TOKEN" \
  -F "subscriptionPlan=@plan.yaml"
```

| Field | Required | Description |
|---|---|---|
| `metadata.name` | Yes | Unique plan identifier (used in API `subscriptionPlans` lists) |
| `spec.displayName` | Yes | Human-friendly name shown to developers in the portal |
| `spec.type` | Yes | `requestcount` (rate-limited) or `eventcount` |
| `spec.requestCount` | No | Maximum requests allowed. Use `-1` for unlimited |
| `spec.description` | No | Additional description shown to developers |
| `spec.pricing` | No | A paid plan's pricing: the same fields as `pricing` in JSON, under the same rules. A plan without it is free |

A paid plan carries its pricing in `spec.pricing`. Pricing is given only when the plan is created and can't be updated after that. Write amounts as quoted decimals, as in JSON. A usage price names an existing meter by its id in `meterId`; create the meter first.

```yaml
# paid-plans.yaml
apiVersion: api-portal.api-platform.wso2.com/v1
kind: SubscriptionPlanList
items:
  - metadata:
      name: starter
    spec:
      displayName: Starter
      type: requestcount
      requestCount: 10000
      pricing:
        pricingType: FLAT_RATE
        currency: USD
        billingPeriod: MONTH
        flatAmount: "29.00"
  - metadata:
      name: pay-as-you-go
    spec:
      displayName: Pay as you go
      pricing:
        pricingType: USAGE_BASED
        currency: USD
        billingPeriod: MONTH
        prices:
          - meterId: successful-calls
            pricingModel: PER_UNIT
            unitAmount: "0.002"
            filters:
              - field: HTTP method
                operator: IN
                values: [GET, POST]
```

### Bulk Create

To create multiple plans in one request, use the `SubscriptionPlanList` kind:

```yaml
# plans.yaml
apiVersion: api-portal.api-platform.wso2.com/v1
kind: SubscriptionPlanList

items:
  - metadata:
      name: Starter
    spec:
      displayName: Starter

      type: requestcount
      requestCount: 500
      description: Allows 500 requests per minute

  - metadata:
      name: Pro
    spec:
      displayName: Pro

      type: requestcount
      requestCount: 20000
      description: Allows 20000 requests per minute
```

```bash
curl -k -X POST https://localhost:9543/api-portal/api/v0.9/subscription-plans \
  -H "Authorization: Bearer $TOKEN" \
  -F "subscriptionPlan=@plans.yaml"
```

## List Subscription Plans

```bash
curl -k https://localhost:9543/api-portal/api/v0.9/subscription-plans -H "Authorization: Bearer $TOKEN"
```

## Get a Subscription Plan

```bash
curl -k https://localhost:9543/api-portal/api/v0.9/subscription-plans/{planId} \
  -H "Authorization: Bearer $TOKEN"
```

## Update a Subscription Plan

```yaml
# plan-update.yaml
apiVersion: api-portal.api-platform.wso2.com/v1
kind: SubscriptionPlan

metadata:
  name: Enterprise

spec:
  displayName: Enterprise Plan
  type: requestcount
  requestCount: 20000
  description: Updated capacity for enterprise customers
```

```bash
curl -k -X PUT https://localhost:9543/api-portal/api/v0.9/subscription-plans \
  -H "Authorization: Bearer $TOKEN" \
  -F "subscriptionPlan=@plan-update.yaml"
```

## Delete a Subscription Plan

```bash
curl -k -X DELETE "https://localhost:9543/api-portal/api/v0.9/subscription-plans/{planId}" \
  -H "Authorization: Bearer $TOKEN"
```

> **Note:** A plan that has subscriptions cannot be deleted. The request is refused with `409` and code `PLAN_IN_USE`, for example "The plan Gold is in use and can't be deleted." Suspended subscriptions, and paid subscriptions that run until the end of their billing period, still count.

---

## Attaching Plans to APIs

When you [publish an API](../publish-apis/publishing-apis.md), specify which subscription plans are available for it in the `spec.subscriptionPlans` list. Developers see these plans when they subscribe. If no plans are specified, the API is accessible without a subscription plan.

Entries in `spec.subscriptionPlans` are plan **IDs**, not display names. The ID of each plan is shown in the **ID** column of the Subscription Plans page and returned by `GET /subscription-plans`. When you add a plan in the portal, the **ID** field is suggested from the plan name (for example `Gold Plan` becomes `gold-plan`); you can edit it (up to 40 characters), or clear it to have the portal generate a UUID. An ID can't be changed after the plan is created. The built-in plans use their name as the ID (for example `Gold`). If an API references a plan ID that does not exist, publishing fails with a `400` error that lists every unknown plan ID.

