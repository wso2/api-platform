<h1 id="wso2-api-platform-platform-api-subscriptionplans">SubscriptionPlans</h1>

Subscription plan management operations — rate-limit tiers that subscriptions are created against

## Create subscription plan

<a id="opIdCreateSubscriptionPlan"></a>

`POST /subscription-plans`

> Code samples

```shell

curl -X POST https://localhost:9243/api/v0.9/subscription-plans \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Creates an organization-scoped subscription plan. A paid plan is created with its `pricing`, checked against the API Portal's rules and the organization's meters and stored with the plan; a plan created without it is free. Pricing is set only here: it cannot be updated once the plan exists. Returns `400` for pricing that breaks the rules or names an unknown meter. A plan's name must differ from every other plan of the organization, deprecated ones included, since gateways keep plans by name: `409` SUBSCRIPTION_PLAN_NAME_EXISTS.

> Payload

```json
{
  "id": "gold",
  "displayName": "Gold",
  "description": "100 requests per minute and 10,000 tool calls per day",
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
          },
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "DAY"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "timeUnit": "HOUR",
      "timeAmount": 1,
      "limitCount": 10000,
      "limitCountUnit": "string",
      "stopOnQuotaReach": true
    }
  ],
  "expiryTime": "2019-08-24T14:15:22Z",
  "status": "ACTIVE",
  "pricing": {
    "pricingType": "FLAT_RATE",
    "currency": "str",
    "billingPeriod": "MONTH",
    "flatAmount": "string",
    "prices": [
      {
        "meterId": "string",
        "filters": [
          {
            "field": "Status code",
            "operator": "EQUALS",
            "values": [
              "string"
            ]
          }
        ],
        "pricingModel": "PER_UNIT",
        "unitAmount": "string",
        "unitQuantity": 1,
        "tiers": [
          {
            "upTo": 0,
            "unitAmount": "string",
            "flatAmount": "string"
          }
        ]
      }
    ]
  }
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:create`, `ap:subscription_plan:manage`

</aside>

<h3 id="create-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[CreateSubscriptionPlanRequest](schemas.md#schemacreatesubscriptionplanrequest)|true|none|

> Example responses
>
> 201 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "100 requests per minute and 10,000 tool calls per day",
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
          },
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "DAY"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "timeUnit": "HOUR",
      "timeAmount": 1,
      "limitCount": 10000,
      "limitCountUnit": "string",
      "stopOnQuotaReach": true
    }
  ],
  "expiryTime": "2019-08-24T14:15:22Z",
  "organizationId": "acme",
  "status": "ACTIVE",
  "createdBy": "john.doe",
  "updatedBy": "john.doe",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z",
  "pricing": {
    "subscriptionPlanId": "string",
    "pricingType": "FLAT_RATE",
    "currency": "string",
    "billingPeriod": "MONTH",
    "flatAmount": "string",
    "prices": [
      {
        "meterId": "string",
        "filters": [
          {
            "field": "Status code",
            "operator": "EQUALS",
            "values": [
              "string"
            ]
          }
        ],
        "pricingModel": "PER_UNIT",
        "unitAmount": "string",
        "unitQuantity": 1,
        "tiers": [
          {
            "upTo": 0,
            "unitAmount": "string",
            "flatAmount": "string"
          }
        ]
      }
    ],
    "updatedAt": "2019-08-24T14:15:22Z"
  },
  "origin": "control-plane",
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "usage": {
    "inUse": true,
    "nameLocked": true,
    "conditionsLocked": true,
    "restApis": 0,
    "mcpProxies": 0,
    "drafts": 0,
    "publications": 0,
    "subscriptions": 0
  }
}
```

> 400 Response

```json
{
  "status": "error",
  "code": "VALIDATION_FAILED",
  "message": "The request failed validation.",
  "errors": [
    {
      "field": "<name of the offending field>",
      "message": "<reason this field failed validation>"
    }
  ]
}
```

> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 403 Response

```json
{
  "status": "error",
  "code": "FORBIDDEN",
  "message": "You do not have permission to perform this action."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "The request conflicts with the current state of the resource."
}
```

> 413 Response

```json
{
  "status": "error",
  "code": "PAYLOAD_TOO_LARGE",
  "message": "The uploaded file exceeds the maximum allowed size."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="create-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Subscription plan created successfully|[SubscriptionPlan](schemas.md#schemasubscriptionplan)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad Request. Invalid request or validation error.|[Error](schemas.md#schemaerror)|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Forbidden. The authenticated user does not have permission to access this resource.|[Error](schemas.md#schemaerror)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict. The request conflicts with the current state of the resource.|[Error](schemas.md#schemaerror)|
|413|[Payload Too Large](https://tools.ietf.org/html/rfc7231#section-6.5.11)|Payload Too Large. The uploaded file exceeds the maximum allowed size.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the newly created resource.|

## List subscription plans

<a id="opIdListSubscriptionPlans"></a>

`GET /subscription-plans`

> Code samples

```shell

curl -X GET https://localhost:9243/api/v0.9/subscription-plans \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns subscription plans for the organization.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:read`, `ap:subscription_plan:manage`

</aside>

<h3 id="list-subscription-plans-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|limit|query|integer|false|Maximum number of items to return per page.|
|offset|query|integer|false|Zero-based index of the first item to return.|
|query|query|string|false|Case-insensitive substring filter matched against the resource display name and id (handle).|
|status|query|string|false|Only the plans with this status (ACTIVE, INACTIVE)|

#### Enumerated Values

|Parameter|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|

> Example responses
>
> 200 Response

```json
{
  "list": [
    {
      "id": "string",
      "displayName": "string",
      "description": "100 requests per minute and 10,000 tool calls per day",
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
              },
              {
                "count": 10000,
                "timeAmount": 1,
                "timeUnit": "DAY"
              }
            ],
            "onExceed": "reject"
          }
        }
      ],
      "limits": [
        {
          "limitType": "REQUEST_COUNT",
          "timeUnit": "HOUR",
          "timeAmount": 1,
          "limitCount": 10000,
          "limitCountUnit": "string",
          "stopOnQuotaReach": true
        }
      ],
      "expiryTime": "2019-08-24T14:15:22Z",
      "organizationId": "acme",
      "status": "ACTIVE",
      "createdBy": "john.doe",
      "updatedBy": "john.doe",
      "createdAt": "2019-08-24T14:15:22Z",
      "updatedAt": "2019-08-24T14:15:22Z",
      "pricing": {
        "subscriptionPlanId": "string",
        "pricingType": "FLAT_RATE",
        "currency": "string",
        "billingPeriod": "MONTH",
        "flatAmount": "string",
        "prices": [
          {
            "meterId": "string",
            "filters": [
              {
                "field": "Status code",
                "operator": "EQUALS",
                "values": [
                  "string"
                ]
              }
            ],
            "pricingModel": "PER_UNIT",
            "unitAmount": "string",
            "unitQuantity": 1,
            "tiers": [
              {
                "upTo": 0,
                "unitAmount": "string",
                "flatAmount": "string"
              }
            ]
          }
        ],
        "updatedAt": "2019-08-24T14:15:22Z"
      },
      "origin": "control-plane",
      "deprecated": true,
      "deprecatedAt": "2019-08-24T14:15:22Z",
      "usage": {
        "inUse": true,
        "nameLocked": true,
        "conditionsLocked": true,
        "restApis": 0,
        "mcpProxies": 0,
        "drafts": 0,
        "publications": 0,
        "subscriptions": 0
      }
    }
  ],
  "count": 0,
  "pagination": {
    "total": 10,
    "offset": 0,
    "limit": 10
  }
}
```

> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="list-subscription-plans-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of subscription plans|[SubscriptionPlanListResponse](schemas.md#schemasubscriptionplanlistresponse)|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|

## Get subscription plan by ID

<a id="opIdGetSubscriptionPlan"></a>

`GET /subscription-plans/{subscriptionPlanId}`

> Code samples

```shell

curl -X GET https://localhost:9243/api/v0.9/subscription-plans/{subscriptionPlanId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:read`, `ap:subscription_plan:manage`

</aside>

<h3 id="get-subscription-plan-by-id-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|subscriptionPlanId|path|string|true|none|

> Example responses
>
> 200 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "100 requests per minute and 10,000 tool calls per day",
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
          },
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "DAY"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "timeUnit": "HOUR",
      "timeAmount": 1,
      "limitCount": 10000,
      "limitCountUnit": "string",
      "stopOnQuotaReach": true
    }
  ],
  "expiryTime": "2019-08-24T14:15:22Z",
  "organizationId": "acme",
  "status": "ACTIVE",
  "createdBy": "john.doe",
  "updatedBy": "john.doe",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z",
  "pricing": {
    "subscriptionPlanId": "string",
    "pricingType": "FLAT_RATE",
    "currency": "string",
    "billingPeriod": "MONTH",
    "flatAmount": "string",
    "prices": [
      {
        "meterId": "string",
        "filters": [
          {
            "field": "Status code",
            "operator": "EQUALS",
            "values": [
              "string"
            ]
          }
        ],
        "pricingModel": "PER_UNIT",
        "unitAmount": "string",
        "unitQuantity": 1,
        "tiers": [
          {
            "upTo": 0,
            "unitAmount": "string",
            "flatAmount": "string"
          }
        ]
      }
    ],
    "updatedAt": "2019-08-24T14:15:22Z"
  },
  "origin": "control-plane",
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "usage": {
    "inUse": true,
    "nameLocked": true,
    "conditionsLocked": true,
    "restApis": 0,
    "mcpProxies": 0,
    "drafts": 0,
    "publications": 0,
    "subscriptions": 0
  }
}
```

> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "NOT_FOUND",
  "message": "The specified resource does not exist."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="get-subscription-plan-by-id-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Subscription plan details|[SubscriptionPlan](schemas.md#schemasubscriptionplan)|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Not Found. The specified resource does not exist.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|

## Update subscription plan

<a id="opIdUpdateSubscriptionPlan"></a>

`PUT /subscription-plans/{subscriptionPlanId}`

> Code samples

```shell

curl -X PUT https://localhost:9243/api/v0.9/subscription-plans/{subscriptionPlanId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Updates the plan's name, description, conditions, status and expiry. What a plan is offered on locks parts of it, as its `usage` (GET /subscription-plans/{subscriptionPlanId}) reports: - the name can't change while an API Portal publication draft or publication offers the plan, or it has
  subscriptions (`usage.nameLocked`);
- the conditions and the expiry can't change while a publication offers the plan, or it has subscriptions
  (`usage.conditionsLocked`).
A change to a locked field gets `409` SUBSCRIPTION_PLAN_IN_USE, such as "The plan Gold is published or has subscriptions. To change its conditions or expiry, create a new plan." Attaching a plan to an API locks nothing. The description and status can always change. A deprecated plan can't change: `409` SUBSCRIPTION_PLAN_DEPRECATED. Leave `pricing` out: it is the only part of a plan that never changes once the plan is created, and a body that carries it gets `409` SUBSCRIPTION_PLAN_PRICING_LOCKED. A changed plan is sent to the gateways that already hold it, those of APIs with subscriptions on it; other gateways get it with their first subscription. A new name must differ from every other plan of the organization, deprecated ones included: `409` SUBSCRIPTION_PLAN_NAME_EXISTS.

> Payload

```json
{
  "id": "string",
  "displayName": "string",
  "description": "100 requests per minute and 10,000 tool calls per day",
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
          },
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "DAY"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "timeUnit": "HOUR",
      "timeAmount": 1,
      "limitCount": 10000,
      "limitCountUnit": "string",
      "stopOnQuotaReach": true
    }
  ],
  "expiryTime": "2019-08-24T14:15:22Z",
  "organizationId": "acme",
  "status": "ACTIVE",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:update`, `ap:subscription_plan:manage`

</aside>

<h3 id="update-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|subscriptionPlanId|path|string|true|none|
|body|body|[SubscriptionPlan](schemas.md#schemasubscriptionplan)|true|none|

> Example responses
>
> 200 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "100 requests per minute and 10,000 tool calls per day",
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
          },
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "DAY"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "timeUnit": "HOUR",
      "timeAmount": 1,
      "limitCount": 10000,
      "limitCountUnit": "string",
      "stopOnQuotaReach": true
    }
  ],
  "expiryTime": "2019-08-24T14:15:22Z",
  "organizationId": "acme",
  "status": "ACTIVE",
  "createdBy": "john.doe",
  "updatedBy": "john.doe",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z",
  "pricing": {
    "subscriptionPlanId": "string",
    "pricingType": "FLAT_RATE",
    "currency": "string",
    "billingPeriod": "MONTH",
    "flatAmount": "string",
    "prices": [
      {
        "meterId": "string",
        "filters": [
          {
            "field": "Status code",
            "operator": "EQUALS",
            "values": [
              "string"
            ]
          }
        ],
        "pricingModel": "PER_UNIT",
        "unitAmount": "string",
        "unitQuantity": 1,
        "tiers": [
          {
            "upTo": 0,
            "unitAmount": "string",
            "flatAmount": "string"
          }
        ]
      }
    ],
    "updatedAt": "2019-08-24T14:15:22Z"
  },
  "origin": "control-plane",
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "usage": {
    "inUse": true,
    "nameLocked": true,
    "conditionsLocked": true,
    "restApis": 0,
    "mcpProxies": 0,
    "drafts": 0,
    "publications": 0,
    "subscriptions": 0
  }
}
```

> 400 Response

```json
{
  "status": "error",
  "code": "VALIDATION_FAILED",
  "message": "The request failed validation.",
  "errors": [
    {
      "field": "<name of the offending field>",
      "message": "<reason this field failed validation>"
    }
  ]
}
```

> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 403 Response

```json
{
  "status": "error",
  "code": "FORBIDDEN",
  "message": "You do not have permission to perform this action."
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "NOT_FOUND",
  "message": "The specified resource does not exist."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "The request conflicts with the current state of the resource."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="update-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Updated subscription plan|[SubscriptionPlan](schemas.md#schemasubscriptionplan)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad Request. Invalid request or validation error.|[Error](schemas.md#schemaerror)|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Forbidden. The authenticated user does not have permission to access this resource.|[Error](schemas.md#schemaerror)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Not Found. The specified resource does not exist.|[Error](schemas.md#schemaerror)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict. The request conflicts with the current state of the resource.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|

## Delete subscription plan

<a id="opIdDeleteSubscriptionPlan"></a>

`DELETE /subscription-plans/{subscriptionPlanId}`

> Code samples

```shell

curl -X DELETE https://localhost:9243/api/v0.9/subscription-plans/{subscriptionPlanId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes the plan, only while nothing offers or uses it: no REST API or MCP proxy offers it, no API Portal publication draft or publication offers it, and it has no subscriptions. Otherwise the answer is `409` SUBSCRIPTION_PLAN_IN_USE; deprecate such a plan instead (POST /subscription-plans/deprecate). The organization's gateways are told the plan is deleted.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:delete`, `ap:subscription_plan:manage`

</aside>

<h3 id="delete-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|subscriptionPlanId|path|string|true|none|

> Example responses
>
> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 403 Response

```json
{
  "status": "error",
  "code": "FORBIDDEN",
  "message": "You do not have permission to perform this action."
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "NOT_FOUND",
  "message": "The specified resource does not exist."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "The request conflicts with the current state of the resource."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="delete-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Subscription plan deleted (no content)|None|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Forbidden. The authenticated user does not have permission to access this resource.|[Error](schemas.md#schemaerror)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Not Found. The specified resource does not exist.|[Error](schemas.md#schemaerror)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict. The request conflicts with the current state of the resource.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|

## Deprecate subscription plan

<a id="opIdDeprecateSubscriptionPlan"></a>

`POST /subscription-plans/deprecate`

> Code samples

```shell

curl -X POST https://localhost:9243/api/v0.9/subscription-plans/deprecate \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Deprecates the plan named by `id` in the body (its id, as in GET and DELETE /subscription-plans/{subscriptionPlanId}), so the subscriptions on it keep working. A deprecated plan stays, read only, and is listed after the current ones; it can't be changed, attached to an API, offered in a publication or subscribed to again. The APIs and publications that already offer it keep it until it is removed from them. Gateways aren't told: they keep the plan for its subscriptions. Deprecating a deprecated plan changes nothing. A plan nothing uses can be deleted instead (DELETE /subscription-plans/{subscriptionPlanId}).

> Payload

```json
{
  "id": "gold"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:delete`, `ap:subscription_plan:manage`

</aside>

<h3 id="deprecate-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[DeprecateSubscriptionPlanRequest](schemas.md#schemadeprecatesubscriptionplanrequest)|true|none|

> Example responses
>
> 200 Response

```json
{
  "id": "string",
  "displayName": "string",
  "description": "100 requests per minute and 10,000 tool calls per day",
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
          },
          {
            "count": 10000,
            "timeAmount": 1,
            "timeUnit": "DAY"
          }
        ],
        "onExceed": "reject"
      }
    }
  ],
  "limits": [
    {
      "limitType": "REQUEST_COUNT",
      "timeUnit": "HOUR",
      "timeAmount": 1,
      "limitCount": 10000,
      "limitCountUnit": "string",
      "stopOnQuotaReach": true
    }
  ],
  "expiryTime": "2019-08-24T14:15:22Z",
  "organizationId": "acme",
  "status": "ACTIVE",
  "createdBy": "john.doe",
  "updatedBy": "john.doe",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z",
  "pricing": {
    "subscriptionPlanId": "string",
    "pricingType": "FLAT_RATE",
    "currency": "string",
    "billingPeriod": "MONTH",
    "flatAmount": "string",
    "prices": [
      {
        "meterId": "string",
        "filters": [
          {
            "field": "Status code",
            "operator": "EQUALS",
            "values": [
              "string"
            ]
          }
        ],
        "pricingModel": "PER_UNIT",
        "unitAmount": "string",
        "unitQuantity": 1,
        "tiers": [
          {
            "upTo": 0,
            "unitAmount": "string",
            "flatAmount": "string"
          }
        ]
      }
    ],
    "updatedAt": "2019-08-24T14:15:22Z"
  },
  "origin": "control-plane",
  "deprecated": true,
  "deprecatedAt": "2019-08-24T14:15:22Z",
  "usage": {
    "inUse": true,
    "nameLocked": true,
    "conditionsLocked": true,
    "restApis": 0,
    "mcpProxies": 0,
    "drafts": 0,
    "publications": 0,
    "subscriptions": 0
  }
}
```

> 400 Response

```json
{
  "status": "error",
  "code": "VALIDATION_FAILED",
  "message": "The request failed validation.",
  "errors": [
    {
      "field": "<name of the offending field>",
      "message": "<reason this field failed validation>"
    }
  ]
}
```

> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 403 Response

```json
{
  "status": "error",
  "code": "FORBIDDEN",
  "message": "You do not have permission to perform this action."
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "NOT_FOUND",
  "message": "The specified resource does not exist."
}
```

> 409 Response

```json
{
  "status": "error",
  "code": "CONFLICT",
  "message": "The request conflicts with the current state of the resource."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="deprecate-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The deprecated subscription plan|[SubscriptionPlan](schemas.md#schemasubscriptionplan)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad Request. Invalid request or validation error.|[Error](schemas.md#schemaerror)|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Forbidden. The authenticated user does not have permission to access this resource.|[Error](schemas.md#schemaerror)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Not Found. The specified resource does not exist.|[Error](schemas.md#schemaerror)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict. The request conflicts with the current state of the resource.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|

## Get the pricing of a subscription plan

<a id="opIdGetSubscriptionPlanPricing"></a>

`GET /subscription-plans/{subscriptionPlanId}/pricing`

> Code samples

```shell

curl -X GET https://localhost:9243/api/v0.9/subscription-plans/{subscriptionPlanId}/pricing \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the pricing of a paid plan; a free plan has none (404). A plan's pricing is set when the plan is created, here or in an API Portal (and copied here from its webhook event), and does not change.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `ap:subscription_plan:pricing:read`, `ap:subscription_plan:read`, `ap:subscription_plan:manage`

</aside>

<h3 id="get-the-pricing-of-a-subscription-plan-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|subscriptionPlanId|path|string|true|The plan's id (handle), as returned in `id` by GET /subscription-plans.|

> Example responses
>
> 200 Response

```json
{
  "subscriptionPlanId": "string",
  "pricingType": "FLAT_RATE",
  "currency": "string",
  "billingPeriod": "MONTH",
  "flatAmount": "string",
  "prices": [
    {
      "meterId": "string",
      "filters": [
        {
          "field": "Status code",
          "operator": "EQUALS",
          "values": [
            "string"
          ]
        }
      ],
      "pricingModel": "PER_UNIT",
      "unitAmount": "string",
      "unitQuantity": 1,
      "tiers": [
        {
          "upTo": 0,
          "unitAmount": "string",
          "flatAmount": "string"
        }
      ]
    }
  ],
  "updatedAt": "2019-08-24T14:15:22Z"
}
```

> 401 Response

```json
{
  "status": "error",
  "code": "UNAUTHORIZED",
  "message": "Authorization header is required, or the token is invalid or expired."
}
```

> 404 Response

```json
{
  "status": "error",
  "code": "NOT_FOUND",
  "message": "The specified resource does not exist."
}
```

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_ERROR",
  "message": "An unexpected error occurred.",
  "trackingId": "4f1c6f2e-8a4b-4c93-b1de-9f2f6f0c2a11"
}
```

<h3 id="get-the-pricing-of-a-subscription-plan-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The plan's pricing|[SubscriptionPlanPricing](schemas.md#schemasubscriptionplanpricing)|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|Unauthorized. Authentication credentials are missing or invalid.|[Error](schemas.md#schemaerror)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Not Found. The specified resource does not exist.|[Error](schemas.md#schemaerror)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal Server Error.|[Error](schemas.md#schemaerror)|
