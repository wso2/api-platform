<h1 id="wso2-api-portal-and-mcp-hub-subscription-plans">Subscription Plans</h1>

## List subscription plans

<a id="opIdlistSubscriptionPlans"></a>

`GET /subscription-plans`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/subscription-plans \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Lists subscription plans for an organization, ordered by handle. When `name` is supplied, only the matching plan (if any) is returned. Plan names are unique within an organization. Use `limit` and `offset` to page.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:read`, `dp:subscription_plan:manage`

</aside>

<h3 id="list-subscription-plans-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|name|query|string|false|Filter by exact plan name. Returns an array of zero or one items.|
|limit|query|integer|false|Maximum number of records to return.|
|offset|query|integer|false|Number of records to skip before returning results.|

> Example responses
>
> 200 Response

```json
{
  "list": [
    {
      "id": "string",
      "displayName": "string",
      "description": "string",
      "limits": [
        {
          "limitType": "REQUEST_COUNT",
          "limitCount": 10000,
          "timeUnit": "MONTH",
          "timeAmount": 1
        }
      ],
      "refId": "string",
      "orgId": "string",
      "createdBy": "alice@example.com",
      "createdAt": "2026-05-07T08:30:00Z",
      "updatedAt": "2026-05-07T08:30:00Z"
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

<h3 id="list-subscription-plans-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of subscription plan DTOs. Empty array when no plans match.|Inline|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-subscription-plans-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[SubscriptionPlanResponse](schemas.md#schemasubscriptionplanresponse)]|false|none|none|
|»» id|string|false|none|The plan's handle (unique per org). Not the internal database uuid.|
|»» displayName|string|false|none|none|
|»» description|string|false|none|none|
|»» conditions|[[SubscriptionPlanCondition](schemas.md#schemasubscriptionplancondition)]|false|none|The plan's conditions. A plan saved before conditions shows its REQUEST_COUNT limits as its request-count condition and its TOTAL_TOKEN_COUNT limits as a token-count condition.|
|»»» id|string|false|none|none|
|»»» type|string|true|none|none|
|»»» params|object|true|none|none|
|»» limits|[object]|false|none|The windows of the plan's request-count condition as REQUEST_COUNT limits, kept for older clients. Empty when the plan has no request-count condition.|
|»»» limitType|string|false|none|none|
|»»» limitCount|any|false|none|Returned as a string when the stored count exceeds the safe integer range, otherwise a number. Unlimited plans have no limit entries — the `limits` array is empty.|

*oneOf*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»» *anonymous*|integer|false|none|none|

*xor*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»» *anonymous*|string|false|none|none|

*continued*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»» timeUnit|string¦null|false|none|none|
|»»» timeAmount|integer|false|none|none|
|»» refId|string¦null|false|none|Platform API subscription plan UUID associated with this plan.|
|»» orgId|string|false|none|none|
|»» paid|boolean|false|none|Whether subscribers pay for this plan. A paid plan has `pricing`.|
|»» pricing|[PlanPricing](schemas.md#schemaplanpricing)|false|none|What the plan costs; absent for a free plan. Given when the plan is created and can't be updated after that.|
|»»» pricingType|string|true|none|none|
|»»» currency|string|true|none|ISO 4217 currency code (three letters) of a currency with two decimal places. Currencies with no or three decimal places (such as JPY or KWD) are refused.|
|»»» billingPeriod|string|false|none|none|
|»»» flatAmount|string¦null|false|none|FLAT_RATE only, and required for it: the amount charged every billing period, more than 0, with up to 12 digits before the point and up to 12 after it. Null in a response for a usage based plan.|
|»»» prices|[[PlanPrice](schemas.md#schemaplanprice)]|false|none|USAGE_BASED only, and 1 to 20 for it: the usage prices. Always present in a response; empty for a flat rate plan.|
|»»»» meterId|string|true|none|The `id` of the meter that counts the units, one of the organization's meters (`GET /meters`).|
|»»»» filters|[[PriceFilter](schemas.md#schemapricefilter)]|false|none|The requests of the meter this price counts: those that match every filter, each on a property the meter's `filterFields` lists; at most 20 in all. Empty or absent to count everything the meter counts. Always present in a response.|
|»»»»» field|string|true|none|The name of one of the meter's `filterFields`, matched ignoring case and stored with the meter's spelling.|
|»»»»» operator|string|true|none|none|
|»»»»» values|[string]|true|none|One value for `EQUALS`, `NOT_EQUALS`, `STARTS_WITH` and the comparisons; 1 to 20 for `IN` and `NOT_IN`. Each value is 1 to 255 characters; a comparison's value is a whole number from 0 to 1000000000000.|
|»»»» pricingModel|string|true|none|none|
|»»»» unitAmount|string¦null|false|none|PER_UNIT only. The price per `unitQuantity` units: a decimal amount with up to 12 digits before the point and up to 12 after it.|
|»»»» unitQuantity|integer¦null|false|none|PER_UNIT only (default 1). A whole number from 1 to 1000000000.|
|»»»» tiers|[[PriceTier](schemas.md#schemapricetier)]¦null|false|none|VOLUME and GRADUATED only, and 1 to 10 for them. In ascending order; the last tier has no `upTo`.|
|»»»»» upTo|integer¦null|false|none|The last unit of the tier, greater than the tier before it; null on the last tier.|
|»»»»» unitAmount|string¦null|false|none|The price of each unit in the tier: a decimal amount with up to 12 digits before the point and up to 12 after it.|
|»»»»» flatAmount|string¦null|false|none|The flat fee of the tier: a decimal amount with up to 12 digits before the point and up to 12 after it.|
|»»» createdBy|string|false|read-only|Who created the plan, and with it the pricing.|
|»»» createdAt|string(date-time)|false|read-only|none|
|»» deprecated|boolean|false|none|Whether the plan is deprecated (`POST /subscription-plans/deprecate`). A deprecated plan is kept, read-only, for its subscriptions and the APIs that offer it; it is not offered for new subscriptions.|
|»» deprecatedAt|string(date-time)|false|none|When the plan was deprecated; absent for a current plan.|
|»» createdBy|string|false|none|Identity of the user who created this subscription plan, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|»» updatedBy|string|false|none|Identity of the user who last updated this subscription plan, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|»» createdAt|string(date-time)|false|none|none|
|»» updatedAt|string(date-time)|false|none|none|
|» count|integer|false|none|Number of items returned in this page.|
|» pagination|[Pagination](schemas.md#schemapagination)|false|none|Standard pagination metadata returned with collection responses.|
|»» total|integer|true|none|Total number of records matching the query.|
|»» limit|integer|true|none|Maximum number of records returned in this response.|
|»» offset|integer|true|none|Number of records skipped before this page.|

#### Enumerated Values

|Property|Value|
|---|---|
|type|request-count|
|type|tool-call-count|
|type|token-count|
|type|custom|
|limitType|REQUEST_COUNT|
|limitType|EVENT_COUNT|
|limitType|BANDWIDTH|
|limitType|TOTAL_TOKEN_COUNT|
|timeUnit|MINUTE|
|timeUnit|HOUR|
|timeUnit|DAY|
|timeUnit|MONTH|
|timeUnit|null|
|pricingType|FLAT_RATE|
|pricingType|USAGE_BASED|
|billingPeriod|MONTH|
|billingPeriod|YEAR|
|operator|EQUALS|
|operator|NOT_EQUALS|
|operator|IN|
|operator|NOT_IN|
|operator|STARTS_WITH|
|operator|GREATER_THAN|
|operator|GREATER_THAN_OR_EQUAL|
|operator|LESS_THAN|
|operator|LESS_THAN_OR_EQUAL|
|pricingModel|PER_UNIT|
|pricingModel|VOLUME|
|pricingModel|GRADUATED|

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Create subscription plans

<a id="opIdaddSubscriptionPlans"></a>

`POST /subscription-plans`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/subscription-plans \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Creates one subscription plan when the request body is an object, or multiple subscription plans when the body is an array. A paid plan is created with its `pricing` in the same request; the plan and its pricing are saved together, or neither is. Pricing is given only when a plan is created and can't be updated after that. Returns `409` when a plan with the same `id` already exists.

> Payload

```json
{
  "id": "Gold",
  "refId": "string",
  "displayName": "string",
  "description": "string",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "MINUTE"
          }
        ],
        "onExceed": "reject"
      }
    }
  ]
}
```

```yaml
id: Gold
refId: string
displayName: string
description: string
conditions:
  - id: requests
    type: request-count
    params:
      limits:
        - count: 10000
          timeAmount: 1
          timeUnit: MINUTE
      onExceed: reject

```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:create`, `dp:subscription_plan:manage`

</aside>

<h3 id="create-subscription-plans-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|any|true|Subscription plan payload. Send a single object for single create/upsert, or a non-empty array for bulk create/upsert; each object carries its rate/quota rules in `limits`. Alternatively, upload a YAML file in the `subscriptionPlan` multipart field; use `kind: SubscriptionPlan` for a single plan or `kind: SubscriptionPlanList` with an `items` array for bulk operations. YAML uploads may use the legacy `type: requestcount` shorthand, which is converted into `limits` before storage (a per-minute request-count condition); `type: eventcount` has no condition and is not read. A paid plan's `spec.pricing` takes the same fields as `pricing` in JSON and follows the same rules. A plan without a `displayName` (`spec.displayName` in YAML), or a multipart request without the `subscriptionPlan` field, is refused with `400`.|

> Example responses
>
> 201 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "string",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 100,
            "timeAmount": 1,
            "timeUnit": "MINUTE"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "limitCount": 10000,
      "timeUnit": "MINUTE",
      "timeAmount": 1
    }
  ],
  "refId": "string",
  "orgId": "string",
  "paid": true,
  "pricing": {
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
  },
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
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

<h3 id="create-subscription-plans-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Subscription plan create/update response for single or bulk operations.|Inline|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="create-subscription-plans-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|type|request-count|
|type|tool-call-count|
|type|token-count|
|type|custom|
|limitType|REQUEST_COUNT|
|limitType|EVENT_COUNT|
|limitType|BANDWIDTH|
|limitType|TOTAL_TOKEN_COUNT|
|timeUnit|MINUTE|
|timeUnit|HOUR|
|timeUnit|DAY|
|timeUnit|MONTH|
|timeUnit|null|
|pricingType|FLAT_RATE|
|pricingType|USAGE_BASED|
|billingPeriod|MONTH|
|billingPeriod|YEAR|
|operator|EQUALS|
|operator|NOT_EQUALS|
|operator|IN|
|operator|NOT_IN|
|operator|STARTS_WITH|
|operator|GREATER_THAN|
|operator|GREATER_THAN_OR_EQUAL|
|operator|LESS_THAN|
|operator|LESS_THAN_OR_EQUAL|
|pricingModel|PER_UNIT|
|pricingModel|VOLUME|
|pricingModel|GRADUATED|

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Upsert subscription plans

<a id="opIdputSubscriptionPlans"></a>

`PUT /subscription-plans`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/subscription-plans \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Upserts one subscription plan when the request body is an object, or multiple plans when the body is an array. A single plan update returns `200` when an existing plan is updated and `201` when a new plan is created. A bulk update returns `200` when every plan already existed and `201` when at least one plan was created. A plan created here may carry its `pricing`, saved with it in the same transaction. Pricing is given only when a plan is created: a plan that already exists keeps its pricing when it is updated without `pricing`, and the request is refused with `409` and code `PLAN_PRICING_LOCKED` when `pricing` is sent for a plan that already exists, with `409` and code `PLAN_DEPRECATED` when the plan is deprecated, and with `409` and code `PLAN_SUBSCRIBED` when the plan has subscriptions and the request changes anything but its description (its display name, `refId` or conditions).

> Payload

```json
{
  "id": "Gold",
  "refId": "string",
  "displayName": "string",
  "description": "string",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "MINUTE"
          }
        ],
        "onExceed": "reject"
      }
    }
  ]
}
```

```yaml
id: Gold
refId: string
displayName: string
description: string
conditions:
  - id: requests
    type: request-count
    params:
      limits:
        - count: 10000
          timeAmount: 1
          timeUnit: MINUTE
      onExceed: reject

```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:update`, `dp:subscription_plan:manage`

</aside>

<h3 id="upsert-subscription-plans-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|any|true|Subscription plan payload. Send a single object for single create/upsert, or a non-empty array for bulk create/upsert; each object carries its rate/quota rules in `limits`. Alternatively, upload a YAML file in the `subscriptionPlan` multipart field; use `kind: SubscriptionPlan` for a single plan or `kind: SubscriptionPlanList` with an `items` array for bulk operations. YAML uploads may use the legacy `type: requestcount` shorthand, which is converted into `limits` before storage (a per-minute request-count condition); `type: eventcount` has no condition and is not read. A paid plan's `spec.pricing` takes the same fields as `pricing` in JSON and follows the same rules. A plan without a `displayName` (`spec.displayName` in YAML), or a multipart request without the `subscriptionPlan` field, is refused with `400`.|

> Example responses
>
> 200 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "string",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 100,
            "timeAmount": 1,
            "timeUnit": "MINUTE"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "limitCount": 10000,
      "timeUnit": "MINUTE",
      "timeAmount": 1
    }
  ],
  "refId": "string",
  "orgId": "string",
  "paid": true,
  "pricing": {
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
  },
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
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

> The request conflicts with an existing plan. Code `PLAN_PRICING_LOCKED` when `pricing` is sent for a plan that already exists, `PLAN_DEPRECATED` when the plan is deprecated and so can't be edited, and `PLAN_SUBSCRIBED` when the plan has subscriptions and the request changes anything but its description.

```json
{
  "status": "error",
  "code": "PLAN_PRICING_LOCKED",
  "message": "The plan gold already exists; its pricing can't be updated once a plan is created."
}
```

```json
{
  "status": "error",
  "code": "PLAN_DEPRECATED",
  "message": "The plan Gold is deprecated and can't be edited."
}
```

```json
{
  "status": "error",
  "code": "PLAN_SUBSCRIBED",
  "message": "The plan Gold has subscriptions, so only its description can be changed."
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

<h3 id="upsert-subscription-plans-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Subscription plan update response. Bulk updates may return a list, and some configurations return a message.|Inline|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Subscription plan create/update response for single or bulk operations.|Inline|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing plan. Code `PLAN_PRICING_LOCKED` when `pricing` is sent for a plan that already exists, `PLAN_DEPRECATED` when the plan is deprecated and so can't be edited, and `PLAN_SUBSCRIBED` when the plan has subscriptions and the request changes anything but its description.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="upsert-subscription-plans-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|type|request-count|
|type|tool-call-count|
|type|token-count|
|type|custom|
|limitType|REQUEST_COUNT|
|limitType|EVENT_COUNT|
|limitType|BANDWIDTH|
|limitType|TOTAL_TOKEN_COUNT|
|timeUnit|MINUTE|
|timeUnit|HOUR|
|timeUnit|DAY|
|timeUnit|MONTH|
|timeUnit|null|
|pricingType|FLAT_RATE|
|pricingType|USAGE_BASED|
|billingPeriod|MONTH|
|billingPeriod|YEAR|
|operator|EQUALS|
|operator|NOT_EQUALS|
|operator|IN|
|operator|NOT_IN|
|operator|STARTS_WITH|
|operator|GREATER_THAN|
|operator|GREATER_THAN_OR_EQUAL|
|operator|LESS_THAN|
|operator|LESS_THAN_OR_EQUAL|
|pricingModel|PER_UNIT|
|pricingModel|VOLUME|
|pricingModel|GRADUATED|

#### Enumerated Values

|Property|Value|
|---|---|
|type|request-count|
|type|tool-call-count|
|type|token-count|
|type|custom|
|limitType|REQUEST_COUNT|
|limitType|EVENT_COUNT|
|limitType|BANDWIDTH|
|limitType|TOTAL_TOKEN_COUNT|
|timeUnit|MINUTE|
|timeUnit|HOUR|
|timeUnit|DAY|
|timeUnit|MONTH|
|timeUnit|null|
|pricingType|FLAT_RATE|
|pricingType|USAGE_BASED|
|billingPeriod|MONTH|
|billingPeriod|YEAR|
|operator|EQUALS|
|operator|NOT_EQUALS|
|operator|IN|
|operator|NOT_IN|
|operator|STARTS_WITH|
|operator|GREATER_THAN|
|operator|GREATER_THAN_OR_EQUAL|
|operator|LESS_THAN|
|operator|LESS_THAN_OR_EQUAL|
|pricingModel|PER_UNIT|
|pricingModel|VOLUME|
|pricingModel|GRADUATED|

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Get a subscription plan

<a id="opIdgetSubscriptionPlan"></a>

`GET /subscription-plans/{planId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/subscription-plans/{planId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Retrieves a single subscription plan by `planId`.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:read`, `dp:subscription_plan:manage`

</aside>

<h3 id="get-a-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|planId|path|string|true|The subscription plan's handle (unique per org).|

> Example responses
>
> 200 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "string",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 100,
            "timeAmount": 1,
            "timeUnit": "MINUTE"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "limitCount": 10000,
      "timeUnit": "MINUTE",
      "timeAmount": 1
    }
  ],
  "refId": "string",
  "orgId": "string",
  "paid": true,
  "pricing": {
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
  },
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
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

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-a-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Subscription plan DTO.|[SubscriptionPlanResponse](schemas.md#schemasubscriptionplanresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="get-a-subscription-plan-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Delete a subscription plan

<a id="opIddeleteSubscriptionPlan"></a>

`DELETE /subscription-plans/{planId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/subscription-plans/{planId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes a subscription plan by `planId`, only while nothing uses it: no API offers it and it has no subscriptions. Otherwise the plan is kept and the answer is `409` with code `PLAN_IN_USE`; deprecate such a plan instead (`POST /subscription-plans/deprecate`). A deletion is reported with a `subscription_plan.deleted` webhook event. A request from the Platform API (shared key) is the undo of a failed publish and publishes nothing.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:delete`, `dp:subscription_plan:manage`

</aside>

<h3 id="delete-a-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|planId|path|string|true|The subscription plan's handle (unique per org).|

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
  "code": "ORG_NOT_FOUND",
  "message": "string",
  "errors": [
    {
      "field": "string",
      "message": "string"
    }
  ],
  "trackingId": "6a1bc5a7-6121-41fb-a6b1-f82fd5e64d69",
  "details": [
    "string"
  ]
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

<h3 id="delete-a-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Subscription plan deleted.|None|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The plan is offered by an API or has subscriptions, so it is kept (`PLAN_IN_USE`).|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="delete-a-subscription-plan-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Deprecate a subscription plan

<a id="opIddeprecateSubscriptionPlan"></a>

`POST /subscription-plans/deprecate`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/subscription-plans/deprecate \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Deprecates the subscription plan named by `id` in the body: the `planId` that GET and DELETE `/subscription-plans/{planId}` take. A deprecated plan is kept with its conditions, pricing, API offers and subscriptions, which keep working. It can't be edited (`409` with code `PLAN_DEPRECATED`), subscribed to, or added to an API that doesn't offer it yet, and it is listed after the current plans with `deprecated: true`. Deprecating a deprecated plan changes nothing. A deprecation is reported with a `subscription_plan.deprecated` webhook event. Returns `503` when the database has not been upgraded for deprecation yet.

> Payload

```json
{
  "id": "gold"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:subscription_plan:delete`, `dp:subscription_plan:manage`

</aside>

<h3 id="deprecate-a-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|none|
|» id|body|string|true|The plan's id, as in GET and DELETE `/subscription-plans/{planId}`.|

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

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

> 503 Response

```json
{
  "status": "error",
  "code": "ORG_NOT_FOUND",
  "message": "string",
  "errors": [
    {
      "field": "string",
      "message": "string"
    }
  ],
  "trackingId": "6a1bc5a7-6121-41fb-a6b1-f82fd5e64d69",
  "details": [
    "string"
  ]
}
```

<h3 id="deprecate-a-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Subscription plan deprecated, or already deprecated.|None|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|503|[Service Unavailable](https://tools.ietf.org/html/rfc7231#section-6.6.4)|The database has no `subscription_plans.deprecated_at` column yet: run this release's database schema script.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="deprecate-a-subscription-plan-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|
