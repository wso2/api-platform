# Webhook Integration

The API Portal publishes real-time webhook events to your configured endpoint(s) whenever API key or subscription state changes. The portal itself does not talk to a gateway — it only delivers a signed HTTP POST to whatever URL you register as a webhook subscriber. What happens next is up to the receiving system: typically that's a small handler you run which reacts to the event by updating the actual API Gateway (or cache, key store, etc.) so access is enforced immediately — for example, rejecting a key the moment a developer revokes it in the portal.

## How It Works

```
API Portal
       │
       │  POST (signed + optionally encrypted)
       ▼
Your webhook subscriber endpoint
       │
       │  your handler decides what to do —
       │  e.g. update the API Gateway's routing / key store
       ▼
  Gateway enforces new state on next request
```

The portal fires events in the background via a delivery worker. Each delivery is attempted exactly once — there is no retry. Your subscriber endpoint never needs a reverse connection into the portal — it just needs to be a reachable HTTPS endpoint that accepts the POST and does whatever is appropriate on your side (e.g. registering the change with your gateway).

In [multi-organization mode](multi-organization.md#webhooks) one portal delivers every organization's events; each organization's subscribers receive only that organization's events.

## Webhook Events

| Event | Description | Sensitive field |
|---|---|---|
| `apikey.generated` | A new API key was generated for a subscription | API key secret (`key`) |
| `apikey.regenerated` | An existing API key was rotated | New API key secret (`key`) |
| `apikey.revoked` | An API key was revoked | — |
| `apikey.application_updated` | A key's application association changed | — |
| `subscription.created` | A developer subscribed to an API | Subscription token (`token`) |
| `subscription.updated` | A subscription's status changed (ACTIVE ↔ INACTIVE) or it was renamed | — |
| `subscription.plan_changed` | A subscription's plan was changed in-place | — |
| `subscription.token_regenerated` | A subscription token was regenerated | New subscription token (`token`) |
| `subscription.billing_updated` | The billing status of a paid subscription changed (Stripe confirmed or failed a payment, or ended the subscription) | — |
| `subscription.deleted` | A developer unsubscribed | — |
| `application.created` | A developer created an application | — |
| `application.updated` | An application was renamed or its details changed | — |
| `application.deleted` | An application was deleted | — |
| `subscription_plan.created` | An administrator created a subscription plan | — |
| `subscription_plan.updated` | A subscription plan's name, description or limits changed | — |
| `subscription_plan.deprecated` | A subscription plan was deprecated | — |
| `subscription_plan.deleted` | A subscription plan nothing used was deleted | — |
| `meter.created` | An administrator created a meter | — |
| `meter.updated` | A meter's name, description, type, event key or filter fields changed | — |
| `meter.deleted` | A meter was deleted | — |

The `subscription_plan.*` and `meter.*` events are not sent for a change the Platform API made in the portal (a request with its shared key): the Platform API already has the plan or meter it sent, so it would only get its own change back.

For events that carry a sensitive field, the value is **encrypted with AES-256-GCM** under a key derived from the subscriber's shared secret, and placed directly in `data` under its field name (e.g. `data.key`, `data.token`). It is never included in plaintext. The top-level `encrypted_fields` array always lists which `data` fields are encrypted. When the subscriber has a secret, the top-level `secret_hash` identifies which secret signed and encrypted the delivery (see [Field encryption](#field-encryption)).

## Configure a Webhook Subscriber

Webhook subscribers are **per-organization** and managed through the Webhook Subscribers API — not through `config.toml`. Each organization registers its own endpoint(s); secrets are stored encrypted at rest (AES-256-GCM) in the devportal database, keyed to the organization.

Only delivery tuning, which applies globally across all organizations, remains in `config.toml`. Each delivery is attempted exactly once — there is no retry:

```toml
[webhooks.delivery]
poll_interval_ms = 2000
batch_size = 50
signature_tolerance_sec = 300
```

### Create a subscriber

```bash
curl -k -X POST "https://localhost:9543/api-portal/api/v0.9/webhook-subscribers" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "displayName": "Production listener",
    "targetUrl": "https://your-service.example.com/devportal/events",
    "secret": "change-me-minimum-32-chars",
    "events": ["apikey.*", "subscription.*"],
    "timeoutMs": 5000
  }'
```

The response carries the assigned `id` (here `production-listener`, slugified from
`displayName`) — that is the identifier every later request uses, so capture it. Pass
your own `id` instead if you need a specific, stable value.

The response never includes the secret. That one `secret` value does double duty: it signs every delivery (see [Signature verification](#signature-verification)) **and** it encrypts sensitive fields (see [Field encryption](#field-encryption)) — so set it even if you don't intend to verify signatures, or sensitive fields will not be delivered at all.

### Subscriber fields

| Field | Required | Description |
|---|---|---|
| `id` | No | Handle for the webhook subscriber (unique per org), stored as-is. Generated from `displayName` when omitted — a numeric suffix (`-2`, `-3`) if that handle is taken, then a random one — so reusing a display name never fails. Supply it only when you need a specific, stable identifier: it is the id used in the resource path, and a collision on a handle you supplied is returned as `409` rather than silently renamed |
| `displayName` | Yes | Human-readable name, and the basis for the generated handle |
| `targetUrl` | Yes | HTTPS endpoint that receives webhook POSTs (e.g. a handler in front of your gateway). |
| `secret` | Recommended | Minimum 32-character string, used for **both** signing each event with HMAC-SHA256 and deriving the AES-256-GCM key that encrypts sensitive fields in `apikey.generated`, `apikey.regenerated`, `subscription.created`, and `subscription.token_regenerated` events. Stored encrypted; never returned in API responses. If omitted, deliveries are sent unsigned (no `X-Api-Portal-Signature` header) **and** sensitive fields are omitted from `data` entirely |
| `events` | No | Event type allowlist. Wildcards supported (`apikey.*`). Omit or leave empty to receive all events |
| `enabled` | No | Defaults to `true`. Disable a subscriber without deleting it |
| `timeoutMs` | No | HTTP request timeout in milliseconds (default: 5000) |

### List, update, and delete subscribers

```bash
# List
curl -k "https://localhost:9543/api-portal/api/v0.9/webhook-subscribers" -H "Authorization: Bearer $TOKEN"

# Get one
curl -k "https://localhost:9543/api-portal/api/v0.9/webhook-subscribers/{subscriberId}" -H "Authorization: Bearer $TOKEN"

# Update (only supplied fields are changed; omitted fields keep their stored values)
curl -k -X PUT "https://localhost:9543/api-portal/api/v0.9/webhook-subscribers/{subscriberId}" \
  -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"enabled": false}'

# Delete
curl -k -X DELETE "https://localhost:9543/api-portal/api/v0.9/webhook-subscribers/{subscriberId}" \
  -H "Authorization: Bearer $TOKEN"
```

These endpoints require the `dp:webhook_subscriber:read`, `dp:webhook_subscriber:create`, `dp:webhook_subscriber:update`, `dp:webhook_subscriber:delete`, or `dp:webhook_subscriber:manage` OAuth2 scopes (see the OpenAPI spec for the exact scope per operation).

## Webhook Request Format

Every event is delivered as an HTTP POST with a JSON body and the following headers:

| Header | Description |
|---|---|
| `X-Api-Portal-Event` | Event type (e.g. `apikey.generated`) |
| `X-Api-Portal-Event-Id` | UUID of the event — use for idempotency |
| `X-Api-Portal-Delivery-Id` | UUID of this specific delivery attempt |
| `X-Api-Portal-Signature` | HMAC-SHA256 signature (see [Signature Verification](#signature-verification)). Omitted if the subscriber has no secret configured |
| `Content-Type` | `application/json` |

### Envelope structure

All events share this top-level shape:

```json
{
  "event_id": "a1b2c3d4-...",
  "event_type": "apikey.generated",
  "occurred_at": "2026-05-29T10:00:00.000Z",
  "org": {
    "ref_id": "cp-org-ref-id"
  },
  "encrypted_fields": ["key"],
  "data": { ... }
}
```

- `org.ref_id` is the control-plane reference for the organisation; falls back to the internal org UUID when the org has not yet been linked to the control plane.
- `encrypted_fields` lists the names of fields within `data` that carry an encrypted envelope. Always present — empty (`[]`) for events with no sensitive fields.
- `data.api.type` uses the same Kind naming as the control plane: `RestApi`, `Mcp`, `WebSubApi`, `SOAP`, `WS`, or `GRAPHQL`.

The `data` field varies by event type and is described below.

---

## Event Payloads

### `apikey.generated`

Fired when a developer generates a new API key for an API.

```json
{
  "event_id": "a1b2c3d4-...",
  "event_type": "apikey.generated",
  "occurred_at": "2026-05-29T10:00:00.000Z",
  "org": { "ref_id": "cp-org-ref-id" },
  "encrypted_fields": ["key"],
  "data": {
    "key_id": "key-uuid",
    "handle": "my-key",
    "display_name": "My Key",
    "expires_at": "2027-01-01T00:00:00.000Z",
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    },
    "subscription": {
      "ref_id": "sub-uuid",
      "plan_ref_id": "plan-uuid",
      "plan_name": "Gold"
    },
    "application": {
      "id": "app-uuid",
      "display_name": "My Mobile App",
      "handle": "my-mobile-app"
    },
    "key": {
      "iv": "<base64>",
      "tag": "<base64>",
      "ciphertext": "<base64>"
    }
  }
}
```

- `subscription` and `application` are absent when the key is not bound to one
- `key` and its entry in `encrypted_fields` are present only when a secret is configured for the subscriber (see [Field encryption](#field-encryption)); if no secret is configured, the secret is not delivered
- `expires_at` is `null` for non-expiring keys

### `apikey.regenerated`

Fired when a developer rotates an existing key. The `key_id`, `handle`, and `display_name` are unchanged; the new secret is delivered in `key`.

```json
{
  "event_type": "apikey.regenerated",
  "encrypted_fields": ["key"],
  "data": {
    "key_id": "key-uuid",
    "handle": "my-key",
    "display_name": "My Key",
    "expires_at": null,
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    },
    "key": {
      "iv": "<base64>",
      "tag": "<base64>",
      "ciphertext": "<base64>"
    }
  }
}
```

- `subscription` and `application` are absent when the key is not bound to one

### `apikey.revoked`

Fired when a developer revokes a key. Your subscriber should reject any request presenting this `key_id` (typically by propagating the revocation to your gateway).

```json
{
  "event_type": "apikey.revoked",
  "encrypted_fields": [],
  "data": {
    "key_id": "key-uuid",
    "handle": "my-key",
    "display_name": "My Key",
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    },
    "subscription": {
      "ref_id": "sub-uuid",
      "plan_ref_id": "plan-uuid",
      "plan_name": "Gold"
    }
  }
}
```

- `subscription` is absent when the key was not bound to a subscription

### `apikey.application_updated`

Fired whenever a single key's application association changes: the key is associated with an app, dissociated, or its app is deleted. This is a **per-key** event — like `apikey.generated`/`apikey.regenerated`/`apikey.revoked`, `key_id` identifies the one key affected. The association is optional and exists for analytics attribution only — it has no effect on key validity or authorization.

```json
{
  "event_type": "apikey.application_updated",
  "encrypted_fields": [],
  "data": {
    "key_id": "key-uuid",
    "handle": "my-key",
    "display_name": "My Key",
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    },
    "application": {
      "id": "app-uuid",
      "display_name": "My App",
      "handle": "my-app"
    }
  }
}
```

- `application` is `null` when the key's association was removed, or when the key's app was deleted
- Renaming an app does **not** fire this event — the key-to-application association is unchanged, only the app's own `display_name`/`handle` change; see [`application.updated`](#applicationupdated)
- Deleting an app fires this event once per key currently associated with it, each with `application: null` — there is no separate "deleted" variant

### `subscription.created`

Fired when a developer subscribes to an API. The subscription token is delivered in `token` — it is never included in plaintext.

```json
{
  "event_type": "subscription.created",
  "encrypted_fields": ["token"],
  "data": {
    "subscription_id": "sub-uuid",
    "subscriber_id": "user@example.com",
    "name": "Mobile app",
    "status": "ACTIVE",
    "subscription_plan": {
      "ref_id": "plan-uuid",
      "name": "Gold"
    },
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    },
    "token": {
      "iv": "<base64>",
      "tag": "<base64>",
      "ciphertext": "<base64>"
    }
  }
}
```

- `subscriber_id` is the **IdP subject** (`sub` claim) of the user who created the subscription — the same identity the REST API returns as `createdBy`. Its exact format depends on your identity provider (e.g. an email like `user@example.com`, or an opaque subject such as `auth0|abc123`). For subscriptions created by a machine credential (API key / mTLS, which carry no user identity) the value is the literal string `"system"`
- `status` is the subscription's current state (`ACTIVE` / `INACTIVE`) — present on every subscription event, not only `subscription.updated`
- A developer may hold several subscriptions to the same API, even on the same plan, each with its own token. Identify a subscription by `subscription_id`, never by the subscriber and API together
- `name` is the developer's own label for the subscription, or `null` when it has none. It is not unique and plays no part in access control. It is present on every subscription event; renaming a subscription fires `subscription.updated`, so the value is always the current name
- `token` decrypts to the subscription token — the value developers must include as `X-Subscription-Token` on APIs that use token-based subscription enforcement
- `token` and its entry in `encrypted_fields` are present only when a secret is configured for the subscriber; if no secret is configured, the token is not delivered
- `billing` is present for a subscription to a paid plan, which is created only after Stripe confirms the checkout: `{ "status": "ACTIVE", "customer_id": "cus_...", "subscription_id": "sub_..." }`. `customer_id` is the Stripe customer, which the gateway also reports usage to Moesif under. See [`subscription.billing_updated`](#subscriptionbilling_updated) for the statuses

### `subscription.updated`

Fired when a subscription's status changes (ACTIVE ↔ INACTIVE) or it is renamed. `status` is the current status, unchanged for a rename. No encrypted fields are included.

```json
{
  "event_type": "subscription.updated",
  "encrypted_fields": [],
  "data": {
    "subscription_id": "sub-uuid",
    "subscriber_id": "user@example.com",
    "name": "Mobile app",
    "status": "INACTIVE",
    "subscription_plan": {
      "ref_id": "plan-uuid",
      "name": "Gold"
    },
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    }
  }
}
```

### `subscription.plan_changed`

Fired when a developer switches their subscription to a different plan. The subscription UUID and token are unchanged — only the plan association is updated. Your subscriber should update the rate-limit or quota tier for this `subscription_id` without revoking access.

```json
{
  "event_type": "subscription.plan_changed",
  "encrypted_fields": [],
  "data": {
    "subscription_id": "sub-uuid",
    "subscriber_id": "user@example.com",
    "name": "Mobile app",
    "status": "ACTIVE",
    "subscription_plan": {
      "ref_id": "new-plan-uuid",
      "name": "Platinum"
    },
    "previous_plan": {
      "ref_id": "old-plan-uuid",
      "name": "Gold"
    },
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    }
  }
}
```

- `subscription_plan` reflects the **new** plan; `previous_plan` is the plan that was in effect before the change
- The subscription token is not rotated — existing integrations continue to work without any credential update

### `subscription.token_regenerated`

Fired when a developer regenerates a subscription token. The old token is immediately invalidated; `token` carries the new value encrypted under the key derived from the subscriber's secret. Your subscriber must replace the stored credential for this `subscription_id` at the gateway before the next request arrives.

```json
{
  "event_type": "subscription.token_regenerated",
  "encrypted_fields": ["token"],
  "data": {
    "subscription_id": "sub-uuid",
    "subscriber_id": "user@example.com",
    "name": "Mobile app",
    "status": "ACTIVE",
    "subscription_plan": {
      "ref_id": "plan-uuid",
      "name": "Gold"
    },
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    },
    "token": {
      "iv": "<base64>",
      "tag": "<base64>",
      "ciphertext": "<base64>"
    }
  }
}
```

- `token` decrypts to the new subscription token — use the same decryption steps as `subscription.created`
- `token` and its entry in `encrypted_fields` are present only when a secret is configured for the subscriber; if no secret is configured, the new token is not delivered via webhook
- This is the only event that carries a new token secret after creation — if decryption fails, the developer must regenerate again

### `subscription.billing_updated`

Fired when the billing status of a paid subscription changes. The portal reads the status from Stripe after each payment, failed payment or subscription change, and fires this only when the status is different. `data` is the same subscription object as `subscription.created`, without `token`, with the new `billing`.

```json
{
  "event_type": "subscription.billing_updated",
  "encrypted_fields": [],
  "data": {
    "subscription_id": "sub-uuid",
    "subscriber_id": "user@example.com",
    "name": "Mobile app",
    "status": "ACTIVE",
    "subscription_plan": { "ref_id": "gold", "name": "Gold" },
    "api": { "name": "Order API", "version": "v1.0", "ref_id": "cp-api-uuid", "type": "RestApi" },
    "billing": { "status": "UNPAID", "customer_id": "cus_...", "subscription_id": "sub_..." }
  }
}
```

`billing.status` is `ACTIVE`, `PAST_DUE` (a payment failed and Stripe is retrying it; calls are still served), `UNPAID` (Stripe's retries ended without payment) or `CANCELLED`. Gateways refuse calls while the status is `UNPAID` or `CANCELLED`. Use the event's `occurred_at` to ignore an event older than one already applied.

### `subscription.deleted`

Fired when a developer unsubscribes. Your subscriber should revoke access for the corresponding subscription.

```json
{
  "event_type": "subscription.deleted",
  "encrypted_fields": [],
  "data": {
    "subscription_id": "sub-uuid",
    "subscriber_id": "user@example.com",
    "name": "Mobile app",
    "status": "ACTIVE",
    "subscription_plan": {
      "ref_id": "plan-uuid",
      "name": "Gold"
    },
    "api": {
      "name": "Order API",
      "version": "v1.0",
      "ref_id": "cp-api-uuid",
      "type": "RestApi"
    }
  }
}
```

Your subscriber identifies the affected subscription via `subscription_id`. No token is included.

### `application.created`

Fired when a developer creates an application.

```json
{
  "event_type": "application.created",
  "encrypted_fields": [],
  "data": {
    "application_id": "app-uuid",
    "display_name": "My Mobile App",
    "handle": "my-mobile-app",
    "description": "Application used to call Weather APIs.",
    "type": "web"
  }
}
```

`type` is always `"web"` — applications no longer have a configurable type.

### `application.updated`

Fired when a developer renames an application or changes its details. `data` carries the full current representation (not a delta).

```json
{
  "event_type": "application.updated",
  "encrypted_fields": [],
  "data": {
    "application_id": "app-uuid",
    "display_name": "My Mobile App (renamed)",
    "handle": "my-mobile-app",
    "description": "Application used to call Weather APIs.",
    "type": "web"
  }
}
```

`type` is always `"web"` — applications no longer have a configurable type.

Unlike `application.deleted`, this does **not** fan out to a per-key `apikey.application_updated` event — the key-to-application association is unchanged by a rename, so a subscriber that keys its own records off `application_id` can pick up the new name from this single event.

### `application.deleted`

Fired when a developer deletes an application, after the application has been removed.

```json
{
  "event_type": "application.deleted",
  "encrypted_fields": [],
  "data": {
    "application_id": "app-uuid",
    "display_name": "My Mobile App",
    "handle": "my-mobile-app"
  }
}
```

Your subscriber identifies the affected application via `application_id`. If the application had API keys associated with it, one [`apikey.application_updated`](#apikeyapplication_updated) event (with `application: null`) is fired per associated key alongside this event.

### `subscription_plan.created` / `subscription_plan.updated`

Fired when a subscription plan is created or changed in the portal. The Platform API uses these events to keep the plan and send it to the gateways, so the Platform API subscriber should include `subscription_plan.*`.

Both events carry the plan's [`pricing`](#pricing), or `null` for a free plan. Pricing is given only when a plan is created and never changes after that, so every event of a plan carries the same pricing, and a subscriber that missed the created event gets it with the next update.

```json
{
  "event_type": "subscription_plan.created",
  "encrypted_fields": [],
  "data": {
    "handle": "gold",
    "display_name": "Gold",
    "description": "Allows 5000 requests per minute",
    "limits": [
      { "limit_type": "REQUEST_COUNT", "limit_count": 5000, "time_unit": "MINUTE", "time_amount": 1 }
    ],
    "conditions": [
      {
        "id": "requests",
        "type": "request-count",
        "params": { "limits": [{ "count": 5000, "timeAmount": 1, "timeUnit": "MINUTE" }], "onExceed": "reject" }
      }
    ],
    "pricing": null
  }
}
```

`handle` is the plan's Platform API handle: the plan's `refId` when it has one, otherwise its portal handle, which then becomes its `refId`. `conditions` are the plan's [conditions](subscription-plans.md#conditions); a plan saved before conditions sends its request and total token limits as request-count and token-count conditions. `limits` are the windows of the request-count condition as `REQUEST_COUNT` limits, kept for subscribers that predate conditions. An unlimited plan has no conditions and no `limits`.

#### Pricing

The `pricing` of a paid plan, as the plan events carry it:

```json
{
  "pricing": {
    "pricing_type": "USAGE_BASED",
    "currency": "USD",
    "billing_period": "MONTH",
    "flat_amount": null,
    "prices": [
      {
        "meter_handle": "llm-input",
        "filters": [
          { "field": "API type", "operator": "EQUALS", "values": ["LlmProvider"] }
        ],
        "pricing_model": "PER_UNIT",
        "unit_amount": "2.50",
        "unit_quantity": 1000000,
        "tiers": null
      },
      {
        "meter_handle": "llm-input",
        "filters": [
          { "field": "API type", "operator": "EQUALS", "values": ["LlmProxy"] }
        ],
        "pricing_model": "PER_UNIT",
        "unit_amount": "0.15",
        "unit_quantity": 1000000,
        "tiers": null
      },
      {
        "meter_handle": "api-calls",
        "filters": [
          { "field": "Status code", "operator": "IN", "values": ["200", "201"] },
          { "field": "Resource", "operator": "STARTS_WITH", "values": ["/orders"] }
        ],
        "pricing_model": "GRADUATED",
        "unit_amount": null,
        "unit_quantity": null,
        "tiers": [
          { "up_to": 10000, "unit_amount": "0", "flat_amount": null },
          { "up_to": null, "unit_amount": "0.001", "flat_amount": null }
        ]
      }
    ]
  }
}
```

A paid plan is either a flat rate or usage based. Amounts are decimal strings in the currency's main unit.

- `pricing_type` is `FLAT_RATE` or `USAGE_BASED`. `billing_period` is `MONTH` or `YEAR`.
- A flat rate plan has `flat_amount`, the amount charged every billing period, and an empty `prices`.
- A usage based plan has `flat_amount` null and 1 to 20 `prices`, in order. Each price is on the meter `meter_handle` and counts the requests of that meter that match all its `filters` (everything the meter counts when `filters` is empty). A request that no price counts is not charged.
- A meter may have several prices in a plan, but two prices on one meter never count the same request: they differ on a property that either filters on.
- A price has no name of its own: subscribers see the meter's name followed by its filters, such as "LLM input tokens · LlmProvider", "API calls · not DELETE, OPTIONS", "API calls · /orders…" or "LLM input tokens · Prompt tokens > 333".
- A price is sold on every API its plan is offered on, whatever its filters.
- Each filter names one of the meter's properties (see `filter_fields` under [`meter.created`](#metercreated--meterupdated)) in its `field`, with the meter's spelling, and reads that property's event key. A filter has no `event_key` of its own. `filters` has at most 20 filters.
- Any operator works on any property. `EQUALS`, `NOT_EQUALS` and `STARTS_WITH` filters have one text value; `IN` and `NOT_IN` filters have 1 to 20. Text values are matched exactly as written, case included, and `STARTS_WITH` is a plain text prefix (`/orders` also matches `/orders-archive`). `NOT_EQUALS` and `NOT_IN` count only the requests that have the property.
- `GREATER_THAN`, `GREATER_THAN_OR_EQUAL`, `LESS_THAN` and `LESS_THAN_OR_EQUAL` compare the property as a number with one whole number from 0 to 1000000000000, written without leading zeros: `{ "field": "Prompt tokens", "operator": "GREATER_THAN", "values": ["333"] }`.
- On one property, a price has either one filter with `EQUALS`, `NOT_EQUALS`, `IN`, `NOT_IN` or `STARTS_WITH`, or one or two comparisons that can all be true together, such as more than 100 and at most 500.
- Values are not checked against what the property holds. A filter that can't match the event field, such as text on a number field, counts nothing. Our gateway's API types are `RestApi`, `WebSubApi`, `LlmProvider`, `LlmProxy`, `Mcp` and `Agent`, and an MCP method is a JSON-RPC method such as `tools/call`.
- `pricing_model` is `PER_UNIT`, `VOLUME` or `GRADUATED`. `PER_UNIT` charges `unit_amount` per `unit_quantity` units. The tiered models carry `tiers` as `[{ "up_to", "unit_amount", "flat_amount" }]`, with `up_to` null on the last tier; `VOLUME` prices all the units at the tier their total falls in, and `GRADUATED` prices the units in each tier at that tier's price.

### `subscription_plan.deprecated`

Fired when a subscription plan is deprecated (`POST /subscription-plans/deprecate` with `{"id": "<planId>"}`): the plan is kept for its subscriptions and no longer offered for new ones. The Platform API deprecates the plan too. `data` carries only `handle`.

### `subscription_plan.deleted`

Fired when a subscription plan is deleted (`DELETE /subscription-plans/{planId}`), which the portal allows only while no API offers the plan and it has no subscriptions. The Platform API deletes the plan too. `data` carries only `handle`.

The two are separate events: a subscriber gets each only if it selected it, `subscription_plan.*`, or all events.

### `meter.created` / `meter.updated`

Fired when a meter is created or changed. A meter defines what a paid plan charges for. The Platform API keeps a copy, so the Platform API subscriber should include `meter.*`.

```json
{
  "event_type": "meter.created",
  "encrypted_fields": [],
  "data": {
    "handle": "llm-input",
    "display_name": "LLM input tokens",
    "description": null,
    "type": "TOKENS",
    "type_key": "metadata.aiTokenUsage.promptTokens",
    "filter_fields": [
      { "field": "API type", "event_key": "metadata.apiType" },
      { "field": "Prompt tokens", "event_key": "metadata.aiTokenUsage.promptTokens" }
    ]
  }
}
```

`type` is `REQUEST_COUNT` (requests: each request counts 1) or `TOKENS` (the tokens of AI API requests). A `TOKENS` meter adds up the number in each event at `type_key`; it is null for `REQUEST_COUNT`. The meter's name says what it counts, such as "Input tokens". A meter has no conditions: each plan price on it picks the requests it counts with its own `filters` (see [Pricing](#pricing)), on the properties that `filter_fields` lists.

Each of `filter_fields` is a property: a name the administrator chooses (`field`, 1 to 40 characters, unique within the meter ignoring case) and the event field it reads (`event_key`, unique within the meter). A meter has at most 10. A property may read the meter's own `type_key`, so prices can compare the number the meter adds up. `filter_fields` is empty when the meter's prices cannot filter.

Event keys are set by the administrator as full paths in the Moesif event, 1 to 255 characters with no spaces, so a meter also works with a gateway that names its analytics fields differently. The meter forms offer our gateway's properties, with names and keys that can be changed:

| Property | Event key |
|---|---|
| Status code | `response.status` |
| HTTP method | `request.verb` |
| Resource | `request.route` |
| API type | `metadata.apiType` |
| MCP method | `metadata.mcpAnalytics.jsonRpcMethod` |
| Tool | `metadata.mcpAnalytics.capabilityName` |
| Prompt tokens | `metadata.aiTokenUsage.promptTokens` |
| Completion tokens | `metadata.aiTokenUsage.completionTokens` |
| Total tokens | `metadata.aiTokenUsage.totalTokens` |

Resource is the route Moesif records for each call: the request path, with the API's context, and its IDs as `:id`, such as `/shop/v1.0/items/:id`.

A new `TOKENS` meter is offered `metadata.aiTokenUsage.promptTokens` as its `type_key`.

### `meter.deleted`

Fired when a meter is deleted. `data` carries only `handle`.

---

## Event Security

### Signature verification

If the subscriber has a secret configured, every POST includes an `X-Api-Portal-Signature` header. The format is:

```
t=<unix_seconds>,v1=<hex_hmac>
```

The HMAC-SHA256 is computed over the canonical string `<unix_seconds>.<raw_body>` using the subscriber's `secret`. If no secret is configured for the subscriber, the header is omitted and the payload is delivered unsigned.

**Verification steps:**

1. Extract `t` and `v1` from the header.
2. Check that `|now - t| <= 300` seconds (configurable via `webhooks.delivery.signatureToleranceSec`, TOML `[webhooks.delivery] signature_tolerance_sec`). Reject if outside the window — this prevents replay attacks.
3. Compute `HMAC-SHA256(secret, "<t>.<raw_request_body>")`.
4. Compare the result with `v1` using a timing-safe comparison. Reject the request if they do not match.

**Example (Node.js):**

```js
const crypto = require('crypto');

function verifySignature(secret, rawBody, signatureHeader) {
    const parts = Object.fromEntries(
        signatureHeader.split(',').map(p => p.split('='))
    );
    const t = parseInt(parts.t, 10);
    if (Math.abs(Date.now() / 1000 - t) > 300) return false; // replay window

    const expected = crypto
        .createHmac('sha256', secret)
        .update(`${t}.${rawBody}`)
        .digest('hex');

    return crypto.timingSafeEqual(
        Buffer.from(expected),
        Buffer.from(parts.v1)
    );
}
```

### Field encryption

Every delivery to a subscriber that has a secret carries a top-level `secret_hash`: the lowercase hex SHA3-256 of `api-portal-webhook-secret-hash-v1:` followed by the secret. It is inside the signed body and identifies which secret signed and encrypted the delivery, so a receiver that accepts several secrets (for example during rotation) can select the right one without trying each. It is a one-way identifier — the signing and encryption keys are not derived from it. The field is omitted when the subscriber has no secret.

Events that carry sensitive fields include them directly in `data` under their field name (e.g. `data.key`, `data.token`). The top-level `encrypted_fields` array lists which fields are encrypted — check it before processing `data` so you know which fields need decryption.

**Encryption scheme:** AES-256-GCM, under a key derived from your subscriber's `secret` — the same secret that signs the request. No key pair is involved: because you already hold the secret, you can decrypt without registering or storing any additional key material.

```
{
  iv          — 12-byte AES-GCM nonce (base64)
  tag         — 16-byte AES-GCM authentication tag (base64)
  ciphertext  — AES-256-GCM encrypted secret value (base64)
}
```

**Decryption steps:**

1. Derive the AES key: `HKDF-SHA3-256(ikm = secret, salt = "" (empty), info = "api-portal-webhook-field-encryption-v1", length = 32)`
2. AES-256-GCM decrypt `ciphertext` using that key, `iv`, and `tag` → plaintext secret

The key is derived rather than using the secret's raw bytes so that the encryption key is domain-separated from the HMAC signing key, even though both come from the same secret. The empty salt is intentional — HKDF substitutes 32 zero bytes (RFC 5869), which is what makes the derivation reproducible on your side without any extra shared state.

**Example (Node.js):**

```js
const crypto = require('crypto');

const FIELD_KEY_INFO = 'api-portal-webhook-field-encryption-v1';

function deriveFieldKey(secret) {
    return Buffer.from(
        crypto.hkdfSync('sha3-256', secret, Buffer.alloc(0), FIELD_KEY_INFO, 32)
    );
}

function decryptField(secret, envelope) {
    const decipher = crypto.createDecipheriv(
        'aes-256-gcm', deriveFieldKey(secret), Buffer.from(envelope.iv, 'base64')
    );
    decipher.setAuthTag(Buffer.from(envelope.tag, 'base64'));
    return Buffer.concat([
        decipher.update(Buffer.from(envelope.ciphertext, 'base64')),
        decipher.final()
    ]).toString('utf8');
}

// Usage — decrypt all encrypted fields from a webhook payload:
for (const fieldName of payload.encrypted_fields) {
    payload.data[fieldName] = decryptField(secret, payload.data[fieldName]);
}
```

If no secret is configured for the subscriber, sensitive fields are omitted from `data` and `encrypted_fields` is empty — the plaintext value is never sent unencrypted. Configure a secret before going to production.

## Delivery Attempts

Each delivery is attempted exactly once. If your subscriber endpoint is unavailable or returns a non-2xx response, the delivery is marked `FAILED` immediately — there is no retry or dead-letter queue. Make sure your endpoint is reliable and fast (see `timeoutMs`), since a missed event is not redelivered automatically.

## Monitoring Event Deliveries

> **Authentication:** The examples below use a `$TOKEN` variable. Obtain a Bearer token first via your configured OIDC provider, or via local auth if enabled.

### List recent events

```bash
curl -k https://localhost:9543/api-portal/api/v0.9/webhook-events -H "Authorization: Bearer $TOKEN"
```

### Get event details

```bash
curl -k https://localhost:9543/api-portal/api/v0.9/webhook-events/{eventId} -H "Authorization: Bearer $TOKEN"
```
