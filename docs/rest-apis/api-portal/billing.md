<h1 id="wso2-api-portal-and-mcp-hub-billing">Billing</h1>

## Get the pricing of a subscription plan

<a id="opIdgetPlanPricing"></a>

`GET /subscription-plans/{planId}/pricing`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/subscription-plans/{planId}/pricing \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns what a paid plan costs: the currency, the billing period, and either a flat rate or the usage prices. The pricing is given when the plan is created (`pricing` in the body of `POST` or `PUT /subscription-plans`) and can't be updated after that. Returns `404` for a free plan, which has no pricing.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:pricing:read`, `dp:subscription_plan:read`, `dp:subscription_plan:manage`

</aside>

<h3 id="get-the-pricing-of-a-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|planId|path|string|true|The subscription plan's handle (unique per org).|

> Example responses
>
> 200 Response

```json
{
  "pricingType": "FLAT_RATE",
  "currency": "USD",
  "billingPeriod": "MONTH",
  "flatAmount": "20.00",
  "prices": [
    {
      "meterId": "llm-input",
      "filters": [
        {
          "field": "API type",
          "operator": "EQUALS",
          "values": [
            "RestApi"
          ]
        }
      ],
      "pricingModel": "PER_UNIT",
      "unitAmount": "2.50",
      "unitQuantity": 1000000,
      "tiers": [
        {
          "upTo": 10000,
          "unitAmount": "0.002",
          "flatAmount": "string"
        }
      ]
    }
  ],
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-the-pricing-of-a-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The pricing of a paid subscription plan.|[PlanPricing](schemas.md#schemaplanpricing)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Get the billing configuration

<a id="opIdgetBillingConfiguration"></a>

`GET /billing-configuration`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/billing-configuration \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the Moesif and Stripe connection paid plans are sold through. No key is returned, in whole or in part. `mode` is `TEST` while the Stripe key is a test key. Returns `404` when billing is not set up.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:billing_configuration:read`, `dp:billing_configuration:manage`

</aside>

> Example responses
>
> 200 Response

```json
{
  "provider": "MOESIF",
  "paymentProvider": "STRIPE",
  "mode": "TEST",
  "webhookEndpointUrl": "https://developer.example.com/api-portal/billing/stripe/webhooks/0b5c9a4e-1f2d-4c3b-9a8e-7d6f5e4c3b2a",
  "webhookBaseUrl": "http://example.com",
  "webhookRegistered": true,
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-the-billing-configuration-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The billing configuration.|[BillingConfiguration](schemas.md#schemabillingconfiguration)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Set up the billing configuration

<a id="opIdcreateBillingConfiguration"></a>

`POST /billing-configuration`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/billing-configuration \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Verifies the keys with Moesif and Stripe (Moesif keys set in the portal's config are used but never stored), connects the Moesif application to Stripe with the Stripe key (replacing a connection already there), registers Moesif's endpoint and the portal's webhook endpoint in Stripe, creates in Moesif each paid plan already offered on an API, and saves. When any step fails, the steps already done are undone and nothing is saved. A key Moesif or Stripe refuses returns `400` with code `BILLING_KEY_INVALID`, listing each refused key under `errors` by its request field; another step Moesif or Stripe refuses returns `400` with code `BILLING_SETUP_FAILED` or `BILLING_CATALOG_FAILED`; a provider that cannot be reached returns `502`. A billing configuration cannot be changed: when billing is already set up this returns `409`, and changing it means removing it and setting it up again. When the portal's config disables monetization (`monetization.disabled`), this returns `409` with code `MONETIZATION_DISABLED`.

> Payload

```json
{
  "provider": "MOESIF",
  "paymentProvider": "STRIPE",
  "moesifCollectorApplicationId": "string",
  "moesifManagementKey": "string",
  "stripeApiKey": "string",
  "stripePublishableKey": "string",
  "webhookBaseUrl": "string"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:billing_configuration:create`, `dp:billing_configuration:manage`

</aside>

<h3 id="set-up-the-billing-configuration-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[BillingConfigurationRequest](schemas.md#schemabillingconfigurationrequest)|true|none|

> Example responses
>
> 201 Response

```json
{
  "provider": "MOESIF",
  "paymentProvider": "STRIPE",
  "mode": "TEST",
  "webhookEndpointUrl": "https://developer.example.com/api-portal/billing/stripe/webhooks/0b5c9a4e-1f2d-4c3b-9a8e-7d6f5e4c3b2a",
  "webhookBaseUrl": "http://example.com",
  "webhookRegistered": true,
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z"
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 502 Response

```json
{
  "status": "error",
  "code": "BILLING_PROVIDER_UNAVAILABLE",
  "message": "The billing page could not be opened. Try again later."
}
```

<h3 id="set-up-the-billing-configuration-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Billing set up.|[BillingConfiguration](schemas.md#schemabillingconfiguration)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|502|[Bad Gateway](https://tools.ietf.org/html/rfc7231#section-6.6.3)|A billing provider (such as Stripe or Moesif) could not be reached or failed the request.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="set-up-the-billing-configuration-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the billing configuration.|

## Remove the billing configuration

<a id="opIddeleteBillingConfiguration"></a>

`DELETE /billing-configuration`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/billing-configuration \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Removes everything set up with the keys the administrator entered: Moesif's connection to Stripe, Moesif's endpoint in Stripe, the portal's endpoint in Stripe, and the stored keys, with the billing customers, their checkouts and the paid plans' billing records. Open checkouts are ended first, and every paid plan sold on an API is taken off sale in Moesif (its billing meters stop and its prices and plans are archived). Refused with `409` (`BILLING_SUBSCRIPTIONS_ACTIVE`) while a paid subscription is active. When a provider refuses a step, nothing is removed (`400` or `502`, `BILLING_REMOVE_FAILED`): the connection and endpoints already removed are put back, while ended checkouts and plans taken off sale stay so, and removing billing again finishes the job. When the portal's config holds the keys of a different Moesif application from the one setup used, the plans and the connection to Stripe in the earlier application can't be reached and are left there; the rest is removed.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:billing_configuration:delete`, `dp:billing_configuration:manage`

</aside>

> Example responses
>
> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 502 Response

```json
{
  "status": "error",
  "code": "BILLING_PROVIDER_UNAVAILABLE",
  "message": "The billing page could not be opened. Try again later."
}
```

<h3 id="remove-the-billing-configuration-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Billing configuration removed.|None|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|502|[Bad Gateway](https://tools.ietf.org/html/rfc7231#section-6.6.3)|A billing provider (such as Stripe or Moesif) could not be reached or failed the request.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="remove-the-billing-configuration-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Change the webhook endpoint's address

<a id="opIdupdateBillingWebhookEndpoint"></a>

`PUT /billing-configuration/webhook-endpoint`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/billing-configuration/webhook-endpoint \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Moves the portal's webhook endpoint in Stripe to another public address, for a portal Stripe reaches through another host or a proxy. Stripe keeps the endpoint and its signing secret, so events go on arriving and being verified; when Stripe no longer has the endpoint, a new one is registered. The keys and everything else stay as they are. An address that is not https, or that Stripe refuses, returns `400` with code `BILLING_INPUT_INVALID` and the error under `webhookBaseUrl`; Stripe not reachable returns `502`.

> Payload

```json
{
  "webhookBaseUrl": "string"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:billing_configuration:update`, `dp:billing_configuration:manage`

</aside>

<h3 id="change-the-webhook-endpoint's-address-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[BillingWebhookEndpointRequest](schemas.md#schemabillingwebhookendpointrequest)|true|none|

> Example responses
>
> 200 Response

```json
{
  "provider": "MOESIF",
  "paymentProvider": "STRIPE",
  "mode": "TEST",
  "webhookEndpointUrl": "https://developer.example.com/api-portal/billing/stripe/webhooks/0b5c9a4e-1f2d-4c3b-9a8e-7d6f5e4c3b2a",
  "webhookBaseUrl": "http://example.com",
  "webhookRegistered": true,
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z"
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 502 Response

```json
{
  "status": "error",
  "code": "BILLING_PROVIDER_UNAVAILABLE",
  "message": "The billing page could not be opened. Try again later."
}
```

<h3 id="change-the-webhook-endpoint's-address-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The billing configuration.|[BillingConfiguration](schemas.md#schemabillingconfiguration)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|502|[Bad Gateway](https://tools.ietf.org/html/rfc7231#section-6.6.3)|A billing provider (such as Stripe or Moesif) could not be reached or failed the request.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="change-the-webhook-endpoint's-address-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Start a checkout for a paid plan

<a id="opIdcreateCheckoutSession"></a>

`POST /checkout-sessions`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/checkout-sessions \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Starts paying for a paid subscription plan of an API, in Stripe's checkout shown inside the portal's own page (Stripe Embedded Checkout). Returns what the browser needs to show it: the checkout's `clientSecret` and the account's `publishableKey`. The subscription is created once Stripe confirms the payment. A payment method that has to leave the page brings the browser back to the API's page with `checkout` and `checkoutResult` query parameters. A free plan is subscribed to with `POST /subscriptions` instead.
A user has at most one open checkout per API. An open checkout for the same plan is returned again (`201` with the same `id`). An open checkout for another plan of the API is ended, and a new one is started. When the earlier checkout turns out to be completed, its subscription is created and the new checkout still starts. A user may hold several subscriptions to an API, paid or free: every paid checkout creates a subscription of its own, without a name, which can be named afterwards with `PUT /subscriptions/{subId}`.

> Payload

```json
{
  "artifactId": "string",
  "subscriptionPlanId": "string",
  "viewName": "string"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription:create`, `dp:subscription:manage`

</aside>

<h3 id="start-a-checkout-for-a-paid-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|none|
|» artifactId|body|string|true|The API's id.|
|» subscriptionPlanId|body|string|true|The paid plan's id.|
|» viewName|body|string|false|The view whose API page a redirecting payment method returns to. The default view when omitted or unknown.|

> Example responses
>
> 201 Response

```json
{
  "id": "string",
  "status": "string",
  "clientSecret": "string",
  "publishableKey": "string"
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 403 Response

```json
{
  "status": "error",
  "code": "FORBIDDEN",
  "message": "Forbidden"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 502 Response

```json
{
  "status": "error",
  "code": "BILLING_PROVIDER_UNAVAILABLE",
  "message": "The billing page could not be opened. Try again later."
}
```

<h3 id="start-a-checkout-for-a-paid-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The checkout is started, or the user's open checkout for the same plan is returned again.|Inline|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|502|[Bad Gateway](https://tools.ietf.org/html/rfc7231#section-6.6.3)|A billing provider (such as Stripe or Moesif) could not be reached or failed the request.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="start-a-checkout-for-a-paid-plan-responseschema">Response Schema</h3>

Status Code **201**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» id|string|false|none|none|
|» status|string|false|none|none|
|» clientSecret|string|false|none|What the browser mounts the checkout with. Only the checkout's subscriber receives it.|
|» publishableKey|string|false|none|The payment provider's public key the browser starts its checkout with.|

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the checkout.|

## Get a checkout

<a id="opIdgetCheckoutSession"></a>

`GET /checkout-sessions/{checkoutId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/checkout-sessions/{checkoutId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the caller's checkout. While it is open, the portal asks Stripe for its state first, so the subscription is created as soon as the subscriber returns from a confirmed payment. A checkout that ended unpaid is answered once with status `EXPIRED` and is then deleted, so it returns `404` after that, as it does when Stripe's event ended it first.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription:read`, `dp:subscription:manage`

</aside>

<h3 id="get-a-checkout-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|checkoutId|path|string|true|The checkout's `id`, as returned by `POST /checkout-sessions`.|

> Example responses
>
> 200 Response

```json
{
  "id": "string",
  "status": "OPEN",
  "artifactId": "string",
  "subscriptionPlanId": "string",
  "subscriptionId": "string",
  "clientSecret": "string",
  "publishableKey": "string"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 502 Response

```json
{
  "status": "error",
  "code": "BILLING_PROVIDER_UNAVAILABLE",
  "message": "The billing page could not be opened. Try again later."
}
```

<h3 id="get-a-checkout-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The checkout.|[CheckoutSession](schemas.md#schemacheckoutsession)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|502|[Bad Gateway](https://tools.ietf.org/html/rfc7231#section-6.6.3)|A billing provider (such as Stripe or Moesif) could not be reached or failed the request.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Get the usage of a paid subscription

<a id="opIdgetUsage"></a>

`GET /usage`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/usage \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the caller's usage based subscriptions (a flat rate plan has no billable usage) and, for one of them (the first when `subscriptionId` is omitted), its billable usage over the period: one entry per usage price, counted as that price counts it, per hour, day or week (UTC; weeks start on Monday). `interval` picks one of the groupings the period offers (`usage.intervals`: those that give more than one bucket and at most 800); by default a range of two days or less is per hour, up to 120 days per day, and longer per week. The current billing period is returned in full (`from` - `to` is the whole period), and its buckets still to come have a null value. For the current billing period, the charges so far are also returned, from the billing provider. Usage lags the gateway by a few minutes.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription:read`, `dp:subscription:manage`

</aside>

<h3 id="get-the-usage-of-a-paid-subscription-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|subscriptionId|query|string|false|The subscription to show, an `id` from the response's `subscriptions`. The first one when omitted.|
|period|query|string|false|The range to show (UTC). CURRENT is the subscription's current billing period and PREVIOUS the one before it. LAST_30_DAYS is the 30 days up to now, LAST_7_DAYS today and the 6 days before, and LAST_24_HOURS this hour and the 23 before.|
|interval|query|string|false|How to group the usage (per hour, day or week); one of the period's `usage.intervals`.|

#### Enumerated Values

|Parameter|Value|
|---|---|
|period|CURRENT|
|period|PREVIOUS|
|period|LAST_30_DAYS|
|period|LAST_7_DAYS|
|period|LAST_24_HOURS|
|interval|HOUR|
|interval|DAY|
|interval|WEEK|

> Example responses
>
> 200 Response

```json
{
  "subscriptions": [
    {
      "id": "string",
      "apiName": "string",
      "apiVersion": "string",
      "planName": "string"
    }
  ],
  "subscriptionId": "string",
  "period": "string",
  "from": "2019-08-24T14:15:22Z",
  "to": "2019-08-24T14:15:22Z",
  "status": "string",
  "usage": {
    "interval": "HOUR",
    "intervals": [
      "HOUR"
    ],
    "prices": [
      {
        "name": "string",
        "unit": "string",
        "total": 0,
        "buckets": [
          {
            "start": "2019-08-24T14:15:22Z",
            "value": 0
          }
        ]
      }
    ]
  },
  "estimate": {
    "currency": "string",
    "periodStart": "2019-08-24T14:15:22Z",
    "periodEnd": "2019-08-24T14:15:22Z",
    "lines": [
      {
        "description": "string",
        "usage": true,
        "quantity": 0,
        "amount": "string",
        "amountText": "string"
      }
    ],
    "total": "string",
    "totalText": "string"
  },
  "usageAvailable": true
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-the-usage-of-a-paid-subscription-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The usage.|[Usage](schemas.md#schemausage)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="get-the-usage-of-a-paid-subscription-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## List the caller's invoices

<a id="opIdlistBillingInvoices"></a>

`GET /billing/invoices`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/billing/invoices \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns one page of the caller's invoices from the billing provider across all their paid subscriptions, newest first, each named by the API and plan it is for. Pass a page's `nextCursor` as `after` for the next page. Returns `400` when `after` is not such a cursor, also when it is well formed but the billing provider does not know it ("after must be the nextCursor of a previous page").

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription:read`, `dp:subscription:manage`

</aside>

<h3 id="list-the-caller's-invoices-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|limit|query|integer|false|How many invoices a page holds.|
|after|query|string|false|The `nextCursor` of a previous page.|
|period|query|string|false|How far back the list reaches. ALL lists every invoice the billing provider keeps.|

#### Enumerated Values

|Parameter|Value|
|---|---|
|period|LAST_3_MONTHS|
|period|LAST_6_MONTHS|
|period|LAST_12_MONTHS|
|period|ALL|

> Example responses
>
> 200 Response

```json
{
  "period": "string",
  "canManageBilling": true,
  "invoicesAvailable": true,
  "nextCursor": "string",
  "invoices": [
    {
      "id": "string",
      "number": "string",
      "date": "2019-08-24T14:15:22Z",
      "subscription": "string",
      "amount": "string",
      "amountText": "string",
      "status": "string",
      "statusText": "string",
      "url": "string",
      "pdfUrl": "string"
    }
  ]
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="list-the-caller's-invoices-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The caller's invoices.|[BillingInvoiceList](schemas.md#schemabillinginvoicelist)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-the-caller's-invoices-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Open the billing provider's billing page for the caller

<a id="opIdcreateAccountBillingPortalSession"></a>

`POST /billing/billing-portal-sessions`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/billing/billing-portal-sessions \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Starts a session on the billing provider's billing page, where the caller manages their payment methods and downloads invoices, and which returns to the portal's Invoices page. Returns `409` when the caller has not bought a paid plan yet, so the billing provider has no customer for them.

> Payload

```json
{
  "viewName": "string"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription:update`, `dp:subscription:manage`

</aside>

<h3 id="open-the-billing-provider's-billing-page-for-the-caller-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|false|none|
|» viewName|body|string|false|none|

> Example responses
>
> 201 Response

```json
{
  "url": "string"
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 502 Response

```json
{
  "status": "error",
  "code": "BILLING_PROVIDER_UNAVAILABLE",
  "message": "The billing page could not be opened. Try again later."
}
```

<h3 id="open-the-billing-provider's-billing-page-for-the-caller-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The billing page's address.|Inline|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|502|[Bad Gateway](https://tools.ietf.org/html/rfc7231#section-6.6.3)|A billing provider (such as Stripe or Moesif) could not be reached or failed the request.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="open-the-billing-provider's-billing-page-for-the-caller-responseschema">Response Schema</h3>

Status Code **201**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» url|string|false|none|none|

## Get the paid subscriptions and their payment state

<a id="opIdgetRevenueReport"></a>

`GET /billing-reports/revenue`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/billing-reports/revenue \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns what the portal's own records hold about its paid subscriptions: how many there are, on how many APIs, how many have a payment issue, and when billing was set up. Revenue and usage come from the invoices, which `GET /billing-reports/invoices` lists a page at a time. `configured` is false when billing is not set up.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:billing_report:read`, `dp:billing_report:manage`

</aside>

> Example responses
>
> 200 Response

```json
{
  "configured": true,
  "billingSince": "2019-08-24T14:15:22Z",
  "paidSubscriptions": 0,
  "paidApis": 0,
  "paymentIssues": {
    "pastDue": 0,
    "paymentPending": 0
  }
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-the-paid-subscriptions-and-their-payment-state-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The report.|[RevenueReport](schemas.md#schemarevenuereport)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## List the portal's invoices for the usage and revenue report

<a id="opIdlistRevenueInvoices"></a>

`GET /billing-reports/invoices`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/billing-reports/invoices \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns one page of the invoices of the portal's paid subscriptions created from `from` up to (not including) `to`, newest first, each with the API and plan it bills, its amounts and its billable usage. Add them up for totals: the billing provider has no totals, so the report reads its invoices in pages. A page reads `limit` of the billing provider's invoices and keeps only the portal's finalized ones (open, paid or uncollectible, of a completed checkout), so it may hold fewer than `limit`, or none; keep reading while `nextCursor` is set, passing it as `after`. Returns `400` when `after` is not such a cursor. `invoicesAvailable` is false, with no invoices, when the billing provider could not be reached.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:billing_report:read`, `dp:billing_report:manage`

</aside>

<h3 id="list-the-portal's-invoices-for-the-usage-and-revenue-report-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|from|query|string|false|The earliest creation time, a date (2026-10-01, midnight UTC) or a date and time. The default is the start of the current month (UTC).|
|to|query|string|false|The time the invoices were created before, a date or a date and time. The default is now.|
|limit|query|integer|false|How many of the billing provider's invoices the page reads.|
|after|query|string|false|The `nextCursor` of a previous page.|

> Example responses
>
> 200 Response

```json
{
  "invoicesAvailable": true,
  "nextCursor": "string",
  "invoices": [
    {
      "number": "string",
      "created": "2019-08-24T14:15:22Z",
      "currency": "string",
      "total": "string",
      "paid": true,
      "subscriber": {
        "name": "string",
        "email": "string"
      },
      "subscriptionId": "string",
      "api": "string",
      "plan": "string",
      "items": [
        {
          "name": "string",
          "amount": "string",
          "quantity": 0,
          "unit": "string",
          "countsRequests": true
        }
      ]
    }
  ]
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="list-the-portal's-invoices-for-the-usage-and-revenue-report-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The page of invoices.|[RevenueInvoiceList](schemas.md#schemarevenueinvoicelist)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-the-portal's-invoices-for-the-usage-and-revenue-report-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## List meters

<a id="opIdlistMeters"></a>

`GET /meters`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/meters \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Lists the meters of the organization, ordered by id. A meter defines what a paid plan charges for: the requests the gateway allows, or their tokens. Each plan price on the meter picks the requests it counts with its own filters.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:meter:read`, `dp:meter:manage`

</aside>

<h3 id="list-meters-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|limit|query|integer|false|Maximum number of records to return.|
|offset|query|integer|false|Number of records to skip before returning results.|

> Example responses
>
> 200 Response

```json
{
  "list": [
    {
      "id": "successful-calls",
      "displayName": "Successful calls",
      "description": "string",
      "type": "REQUEST_COUNT",
      "typeKey": "metadata.aiTokenUsage.promptTokens",
      "filterFields": [
        {
          "field": "API type",
          "eventKey": "metadata.apiType"
        }
      ],
      "planCount": 0,
      "createdBy": "string",
      "updatedBy": "string",
      "createdAt": "2019-08-24T14:15:22Z",
      "updatedAt": "2019-08-24T14:15:22Z"
    }
  ],
  "count": 1,
  "pagination": {
    "total": 42,
    "limit": 20,
    "offset": 0
  }
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="list-meters-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of meters.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-meters-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[Meter](schemas.md#schemameter)]|false|none|[What a paid plan charges for. A meter has no conditions: each plan price on it picks the requests it counts with its own filters, on the properties `filterFields` lists. The event fields a meter reads are stored on it as full paths in the Moesif event, so a gateway that names its analytics fields differently can be metered too. An event key is 1 to 255 characters with no spaces. Every event must also carry the billing customer and subscription ids, as `metadata.billingCustomerId` and `metadata.billingSubscriptionId`: a gateway that does not send them can be metered, but not billed. A meter that a plan prices can neither change nor be deleted, its event keys included.]|
|»» id|string|false|none|The meter's handle: 3 to 40 lowercase letters, digits or hyphens. Derived from `displayName` when omitted on create.|
|»» displayName|string|true|none|none|
|»» description|string¦null|false|none|none|
|»» type|string|true|none|What is counted: requests (`REQUEST_COUNT`, each request counts 1), or the tokens of AI API requests (`TOKENS`, which add up the number at `typeKey`). The meter's name says what it counts, such as "Input tokens". Cannot change once a plan prices the meter.|
|»» typeKey|string¦null|false|none|The event field whose number a `TOKENS` meter adds up, such as `metadata.aiTokenUsage.promptTokens`. Our gateway also sends `metadata.aiTokenUsage.completionTokens` and `metadata.aiTokenUsage.totalTokens`. 1 to 255 characters with no spaces. Required for a `TOKENS` meter and refused for any other. Always present in a response; null for `REQUEST_COUNT`. Cannot change once a plan prices the meter.|
|»» filterFields|[[MeterFilterField](schemas.md#schemameterfilterfield)]|false|none|The properties this meter's prices can filter on, each a name and the event key it reads: at most 10, with names unique ignoring case and keys unique. Empty or absent for none. Cannot change once a plan prices the meter (`409` with code `METER_IN_USE`). Always present in a response.|
|»»» field|string|true|none|The property's name, 1 to 40 characters, unique within the meter ignoring case ("Region" and "region" are the same name). Stored as written.|
|»»» eventKey|string|true|none|The event field the property reads: 1 to 255 characters with no spaces, unique within the meter. Our gateway's events have `response.status`, `request.verb`, `metadata.apiType`, `metadata.mcpAnalytics.jsonRpcMethod`, `metadata.mcpAnalytics.capabilityName`, and the token counts `metadata.aiTokenUsage.promptTokens`, `metadata.aiTokenUsage.completionTokens` and `metadata.aiTokenUsage.totalTokens`, and Moesif adds `request.route`, the request path with its IDs as `:id`.|
|»» planCount|integer|false|read-only|How many plans have a price on this meter. While it is above 0, the meter can't be updated or deleted.|
|»» createdBy|string|false|read-only|none|
|»» updatedBy|string|false|read-only|none|
|»» createdAt|string(date-time)|false|read-only|none|
|»» updatedAt|string(date-time)|false|read-only|none|
|» count|integer|false|none|Number of items returned in this page.|
|» pagination|[Pagination](schemas.md#schemapagination)|false|none|Standard pagination metadata returned with collection responses.|
|»» total|integer|true|none|Total number of records matching the query.|
|»» limit|integer|true|none|Maximum number of records returned in this response.|
|»» offset|integer|true|none|Number of records skipped before this page.|

#### Enumerated Values

|Property|Value|
|---|---|
|type|REQUEST_COUNT|
|type|TOKENS|

## Create a meter

<a id="opIdcreateMeter"></a>

`POST /meters`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/meters \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Creates a meter. When `id` is omitted, it is derived from `displayName`. A request with `conditions`, or with any field the meter does not have, is refused. When the portal's config disables monetization (`monetization.disabled`), only the Platform API creates meters; any other caller gets `409` with code `MONETIZATION_DISABLED`.

> Payload

```json
{
  "id": "successful-calls",
  "displayName": "Successful calls",
  "description": "string",
  "type": "REQUEST_COUNT",
  "typeKey": "metadata.aiTokenUsage.promptTokens",
  "filterFields": [
    {
      "field": "API type",
      "eventKey": "metadata.apiType"
    }
  ]
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:meter:create`, `dp:meter:manage`

</aside>

<h3 id="create-a-meter-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[Meter](schemas.md#schemameter)|true|none|

> Example responses
>
> 201 Response

```json
{
  "id": "successful-calls",
  "displayName": "Successful calls",
  "description": "string",
  "type": "REQUEST_COUNT",
  "typeKey": "metadata.aiTokenUsage.promptTokens",
  "filterFields": [
    {
      "field": "API type",
      "eventKey": "metadata.apiType"
    }
  ],
  "planCount": 0,
  "createdBy": "string",
  "updatedBy": "string",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="create-a-meter-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Meter created.|[Meter](schemas.md#schemameter)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="create-a-meter-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the created meter.|

## Get a meter

<a id="opIdgetMeter"></a>

`GET /meters/{meterId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/meters/{meterId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns one meter. `planCount` says how many plans price it; while any does, the meter cannot change or be deleted.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:meter:read`, `dp:meter:manage`

</aside>

<h3 id="get-a-meter-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|meterId|path|string|true|The meter's handle (its `id` in request/response payloads), not the internal database uuid.|

> Example responses
>
> 200 Response

```json
{
  "id": "successful-calls",
  "displayName": "Successful calls",
  "description": "string",
  "type": "REQUEST_COUNT",
  "typeKey": "metadata.aiTokenUsage.promptTokens",
  "filterFields": [
    {
      "field": "API type",
      "eventKey": "metadata.apiType"
    }
  ],
  "planCount": 0,
  "createdBy": "string",
  "updatedBy": "string",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-a-meter-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|A meter.|[Meter](schemas.md#schemameter)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Update a meter

<a id="opIdupdateMeter"></a>

`PUT /meters/{meterId}`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/meters/{meterId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Replaces the name, description, type, event key and filter fields of a meter. The `id` cannot change. Once a plan prices the meter, sold or not, no field can change, the name and description included: `409` with code `METER_IN_USE`, such as "The meter is in use, so it can't be updated." Until then, every field can change.

> Payload

```json
{
  "id": "successful-calls",
  "displayName": "Successful calls",
  "description": "string",
  "type": "REQUEST_COUNT",
  "typeKey": "metadata.aiTokenUsage.promptTokens",
  "filterFields": [
    {
      "field": "API type",
      "eventKey": "metadata.apiType"
    }
  ]
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:meter:update`, `dp:meter:manage`

</aside>

<h3 id="update-a-meter-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[Meter](schemas.md#schemameter)|true|none|
|meterId|path|string|true|The meter's handle (its `id` in request/response payloads), not the internal database uuid.|

> Example responses
>
> 200 Response

```json
{
  "id": "successful-calls",
  "displayName": "Successful calls",
  "description": "string",
  "type": "REQUEST_COUNT",
  "typeKey": "metadata.aiTokenUsage.promptTokens",
  "filterFields": [
    {
      "field": "API type",
      "eventKey": "metadata.apiType"
    }
  ],
  "planCount": 0,
  "createdBy": "string",
  "updatedBy": "string",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}
```

> Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.

```json
{
  "status": "error",
  "code": "MISSING_REQUIRED_PARAMETER",
  "message": "Missing required parameter."
}
```

```json
{
  "message": "Missing or invalid fields in the request payload"
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="update-a-meter-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|A meter.|[Meter](schemas.md#schemameter)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="update-a-meter-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Delete a meter

<a id="opIddeleteMeter"></a>

`DELETE /meters/{meterId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/meters/{meterId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes a meter. Returns `409` with code `METER_IN_USE` while a plan's pricing charges for it.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:meter:delete`, `dp:meter:manage`

</aside>

<h3 id="delete-a-meter-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|meterId|path|string|true|The meter's handle (its `id` in request/response payloads), not the internal database uuid.|

> Example responses
>
> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "Conflict"
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="delete-a-meter-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Meter deleted.|None|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Get the billing of a paid subscription

<a id="opIdgetSubscriptionBilling"></a>

`GET /subscriptions/{subId}/billing`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/subscriptions/{subId}/billing \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns a paid subscription's access status, its billing status, its current billing period, when it ends (after unsubscribing from a flat rate plan) and whether it is charged by usage. Its charges are on `GET /usage` and its invoices on `GET /billing/invoices`.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription:read`, `dp:subscription:manage`

</aside>

<h3 id="get-the-billing-of-a-paid-subscription-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|subId|path|string|true|none|

> Example responses
>
> 200 Response

```json
{
  "subscriptionId": "string",
  "endsAt": "2019-08-24T14:15:22Z",
  "byUsage": true,
  "status": "ACTIVE",
  "billingStatus": "ACTIVE",
  "currentPeriod": {
    "start": "2019-08-24T14:15:22Z",
    "end": "2019-08-24T14:15:22Z"
  }
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "Organization not found."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-the-billing-of-a-paid-subscription-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The subscription's billing.|[SubscriptionBilling](schemas.md#schemasubscriptionbilling)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
