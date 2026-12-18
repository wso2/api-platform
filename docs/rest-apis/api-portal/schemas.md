# Schemas

## Pagination

<a id="schemapagination"></a>
<a id="schema_Pagination"></a>
<a id="tocSpagination"></a>
<a id="tocspagination"></a>

```json
{
  "total": 42,
  "limit": 20,
  "offset": 0
}

```

Standard pagination metadata returned with collection responses.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|total|integer|true|none|Total number of records matching the query.|
|limit|integer|true|none|Maximum number of records returned in this response.|
|offset|integer|true|none|Number of records skipped before this page.|

## MessageResponse

<a id="schemamessageresponse"></a>
<a id="schema_MessageResponse"></a>
<a id="tocSmessageresponse"></a>
<a id="tocsmessageresponse"></a>

```json
{
  "message": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|message|string|true|none|none|

## GenericValue

<a id="schemagenericvalue"></a>
<a id="schema_GenericValue"></a>
<a id="tocSgenericvalue"></a>
<a id="tocsgenericvalue"></a>

```json
{}

```

#### Properties

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[any]|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|string|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|number|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|boolean|false|none|none|

## GenericObject

<a id="schemagenericobject"></a>
<a id="schema_GenericObject"></a>
<a id="tocSgenericobject"></a>
<a id="tocsgenericobject"></a>

```json
{}

```

#### Properties

*None*

## ErrorResponse

<a id="schemaerrorresponse"></a>
<a id="schema_ErrorResponse"></a>
<a id="tocSerrorresponse"></a>
<a id="tocserrorresponse"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|Always "error" for error responses.|
|code|string|true|none|Machine-readable SCREAMING_SNAKE_CASE catalog code.|
|message|string|true|none|Human-readable error message.|
|errors|[object]|false|none|Optional details, one per problem. `field` names the request field when the problem is about one.|
|» field|string|false|none|none|
|» message|string|true|none|none|
|trackingId|string(uuid)|false|none|Correlation id for this failure, present when the cause was recorded in the server log rather than described here. Quote it when reporting the problem — the log entry under the same id carries the detail, which is deliberately not in this response.|
|details|[string]|false|none|Optional additional context. Like `errors`, never populated with internal detail (upstream URLs, response bodies, stack traces) — those go to the server log only.|

##### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## OrganizationResponse

<a id="schemaorganizationresponse"></a>
<a id="schema_OrganizationResponse"></a>
<a id="tocSorganizationresponse"></a>
<a id="tocsorganizationresponse"></a>

```json
{
  "id": "acme",
  "displayName": "Acme Corporation",
  "businessOwner": "string",
  "businessOwnerContact": "string",
  "businessOwnerEmail": "user@example.com",
  "idpRefId": "string",
  "cpRefId": "string",
  "configuration": {},
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The organization's handle (unique). Not the internal database uuid.|
|displayName|string|false|none|none|
|businessOwner|string¦null|false|none|none|
|businessOwnerContact|string¦null|false|none|none|
|businessOwnerEmail|string(email)¦null|false|none|none|
|idpRefId|string|false|none|The organization claim value asserted by the configured Identity Provider at SSO login. On every login, the portal matches the authenticated user's org claim against this value to resolve which organization they belong to — it must exactly match the IDP's claim, or login fails for that org's users. Distinct from `cpRefId`, which is unrelated to authentication.|
|cpRefId|string¦null|false|none|Control Plane reference ID. Included in outbound webhook event payloads so subscribers can correlate this organization with its Control Plane (Platform API) counterpart. Not used for authentication or org resolution.|
|configuration|object|false|none|Free-form organization configuration set by the caller. Which artifact types the portal serves is operator configuration ([api_portal.artifacts]), not part of this.|
|createdAt|string(date-time)¦null|false|none|none|
|updatedAt|string(date-time)¦null|false|none|none|

## OrganizationContentUploadResponse

<a id="schemaorganizationcontentuploadresponse"></a>
<a id="schema_OrganizationContentUploadResponse"></a>
<a id="tocSorganizationcontentuploadresponse"></a>
<a id="tocsorganizationcontentuploadresponse"></a>

```json
{
  "id": "string",
  "fileName": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|none|
|fileName|string|true|none|Original ZIP file name uploaded in the `file` multipart field.|

## OrganizationContentListItemResponse

<a id="schemaorganizationcontentlistitemresponse"></a>
<a id="schema_OrganizationContentListItemResponse"></a>
<a id="tocSorganizationcontentlistitemresponse"></a>
<a id="tocsorganizationcontentlistitemresponse"></a>

```json
{
  "id": "string",
  "fileName": "string",
  "fileContent": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|fileName|string|false|none|none|
|fileContent|string¦null|false|none|UTF-8 content string returned for stored organization content records.|

## ApiMetadataCreateResponse

<a id="schemaapimetadatacreateresponse"></a>
<a id="schema_ApiMetadataCreateResponse"></a>
<a id="tocSapimetadatacreateresponse"></a>
<a id="tocsapimetadatacreateresponse"></a>

```json
{
  "name": "string",
  "title": "string",
  "remotes": [
    {}
  ],
  "version": "string",
  "status": "PUBLISHED",
  "description": "string",
  "type": "RestApi",
  "referenceId": "string",
  "agentVisibility": "VISIBLE",
  "addedLabels": [
    "string"
  ],
  "removedLabels": [
    "string"
  ],
  "owners": {
    "technicalOwner": "string",
    "businessOwner": "string",
    "businessOwnerEmail": "string",
    "technicalOwnerEmail": "string"
  },
  "apiImageMetadata": {
    "property1": "string",
    "property2": "string"
  },
  "tags": [
    "string"
  ],
  "labels": [
    "string"
  ],
  "id": "string",
  "refId": "string",
  "endPoints": {
    "sandboxURL": "string",
    "productionURL": "string"
  },
  "subscriptionPlans": [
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
  ]
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[ApiInfoResponse](#schemaapiinforesponse)|false|none|Fields are returned at the root of ApiMetadataResponse / ApiMetadataCreateResponse (not nested under an `apiInfo` key) — this schema exists only to share the field set between the two via `allOf`.|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» id|string|false|none|The API's handle (unique per org). Not the internal database uuid.|
|» refId|string¦null|false|none|Platform API (Control Plane) reference ID for this API. Used for MCP registry visibility filtering and included in outbound webhook event payloads. Null/absent for APIs that exist only in the API Portal and are not registered with the Platform API — e.g. MCP servers published via the registry.|
|» endPoints|[ApiEndpointsResponse](#schemaapiendpointsresponse)|false|none|none|
|» subscriptionPlans|[[SubscriptionPlanResponse](#schemasubscriptionplanresponse)]|false|none|none|

## ApiMetadataResponse

<a id="schemaapimetadataresponse"></a>
<a id="schema_ApiMetadataResponse"></a>
<a id="tocSapimetadataresponse"></a>
<a id="tocsapimetadataresponse"></a>

```json
{
  "name": "string",
  "title": "string",
  "remotes": [
    {}
  ],
  "version": "string",
  "status": "PUBLISHED",
  "description": "string",
  "type": "RestApi",
  "referenceId": "string",
  "agentVisibility": "VISIBLE",
  "addedLabels": [
    "string"
  ],
  "removedLabels": [
    "string"
  ],
  "owners": {
    "technicalOwner": "string",
    "businessOwner": "string",
    "businessOwnerEmail": "string",
    "technicalOwnerEmail": "string"
  },
  "apiImageMetadata": {
    "property1": "string",
    "property2": "string"
  },
  "tags": [
    "string"
  ],
  "labels": [
    "string"
  ],
  "id": "string",
  "refId": "string",
  "dataSource": "string",
  "planId": "string",
  "endPoints": {
    "sandboxURL": "string",
    "productionURL": "string"
  },
  "subscriptionPlans": [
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
  ],
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2026-05-07T08:30:00Z",
  "updatedAt": "2026-05-07T08:30:00Z"
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[ApiInfoResponse](#schemaapiinforesponse)|false|none|Fields are returned at the root of ApiMetadataResponse / ApiMetadataCreateResponse (not nested under an `apiInfo` key) — this schema exists only to share the field set between the two via `allOf`.|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» id|string|false|none|The API's handle (unique per org). Not the internal database uuid.|
|» refId|string¦null|false|none|Platform API (Control Plane) reference ID for this API. Used for MCP registry visibility filtering and included in outbound webhook event payloads. Null/absent for APIs that exist only in the API Portal and are not registered with the Platform API — e.g. MCP servers published via the registry.|
|» dataSource|string¦null|false|none|Indicates which content matched the search term: `METADATA` if the match was in the API's own metadata, or a content type (e.g. a value from the API Content `type` field) if the match was inside an uploaded content file. Only computed by getAllApiMetadataForOrganization when both the `query` search parameter is supplied and the database is PostgreSQL — absent on SQLite (the dev default) and absent from every other operation (get/create/update single API).|
|» planId|string|false|none|none|
|» endPoints|[ApiEndpointsResponse](#schemaapiendpointsresponse)|false|none|none|
|» subscriptionPlans|[[SubscriptionPlanResponse](#schemasubscriptionplanresponse)]|false|none|none|
|» createdBy|string|false|none|Identity of the user who created this API, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|» updatedBy|string|false|none|Identity of the user who last updated this API, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|» createdAt|string(date-time)|false|none|none|
|» updatedAt|string(date-time)|false|none|none|

## ApiInfoResponse

<a id="schemaapiinforesponse"></a>
<a id="schema_ApiInfoResponse"></a>
<a id="tocSapiinforesponse"></a>
<a id="tocsapiinforesponse"></a>

```json
{
  "name": "string",
  "title": "string",
  "remotes": [
    {}
  ],
  "version": "string",
  "status": "PUBLISHED",
  "description": "string",
  "type": "RestApi",
  "referenceId": "string",
  "agentVisibility": "VISIBLE",
  "addedLabels": [
    "string"
  ],
  "removedLabels": [
    "string"
  ],
  "owners": {
    "technicalOwner": "string",
    "businessOwner": "string",
    "businessOwnerEmail": "string",
    "technicalOwnerEmail": "string"
  },
  "apiImageMetadata": {
    "property1": "string",
    "property2": "string"
  },
  "tags": [
    "string"
  ],
  "labels": [
    "string"
  ]
}

```

Fields are returned at the root of ApiMetadataResponse / ApiMetadataCreateResponse (not nested under an `apiInfo` key) — this schema exists only to share the field set between the two via `allOf`.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|false|none|none|
|title|string¦null|false|none|none|
|remotes|[object]|false|none|none|
|version|string|false|none|none|
|status|string|false|none|API lifecycle status.|
|description|string|false|none|none|
|type|string|false|none|The stored/returned type constant (src/utils/constants.js API_TYPE) — distinct from the request-time keyword accepted on create/update (see `type` in ApiMetadataMultipartBody: REST, SOAP, MCP, WS, WEBSUB, GRAPHQL). REST maps to `RestApi` and WEBSUB maps to `WebSubApi`; the rest are returned unchanged.|
|referenceId|string¦null|false|none|External reference ID. Present when the API was created from a YAML artifact whose `spec` block sets `referenceId` — the create response echoes the parsed YAML back.|
|agentVisibility|string|false|none|none|
|addedLabels|[string]|false|none|none|
|removedLabels|[string]|false|none|none|
|owners|[ApiOwnersResponse](#schemaapiownersresponse)|false|none|none|
|apiImageMetadata|[ApiImageMetadataResponse](#schemaapiimagemetadataresponse)|false|none|none|
|tags|[string]|false|none|none|
|labels|[string]|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|PUBLISHED|
|status|DEPRECATED|
|type|RestApi|
|type|SOAP|
|type|Mcp|
|type|WS|
|type|WebSubApi|
|type|GRAPHQL|
|type|Agent|
|agentVisibility|VISIBLE|
|agentVisibility|HIDDEN|

## ApiOwnersResponse

<a id="schemaapiownersresponse"></a>
<a id="schema_ApiOwnersResponse"></a>
<a id="tocSapiownersresponse"></a>
<a id="tocsapiownersresponse"></a>

```json
{
  "technicalOwner": "string",
  "businessOwner": "string",
  "businessOwnerEmail": "string",
  "technicalOwnerEmail": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|technicalOwner|string|false|none|none|
|businessOwner|string|false|none|none|
|businessOwnerEmail|string|false|none|none|
|technicalOwnerEmail|string|false|none|none|

## ApiEndpointsResponse

<a id="schemaapiendpointsresponse"></a>
<a id="schema_ApiEndpointsResponse"></a>
<a id="tocSapiendpointsresponse"></a>
<a id="tocsapiendpointsresponse"></a>

```json
{
  "sandboxURL": "string",
  "productionURL": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|sandboxURL|string|false|none|none|
|productionURL|string|false|none|none|

## ApiImageMetadataResponse

<a id="schemaapiimagemetadataresponse"></a>
<a id="schema_ApiImageMetadataResponse"></a>
<a id="tocSapiimagemetadataresponse"></a>
<a id="tocsapiimagemetadataresponse"></a>

```json
{
  "property1": "string",
  "property2": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|**additionalProperties**|string|false|none|none|

## AgentResponse

<a id="schemaagentresponse"></a>
<a id="schema_AgentResponse"></a>
<a id="tocSagentresponse"></a>
<a id="tocsagentresponse"></a>

```json
{
  "id": "invoice-agent",
  "name": "Invoice agent",
  "version": "1.0.0",
  "type": "Agent",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "agent": {
    "types": [
      "API"
    ],
    "interfaces": [
      {
        "type": "A2A",
        "endpoints": {
          "productionUrl": "https://agents.example.com/invoice"
        }
      }
    ]
  }
}

```

An agent, in the MCP server shape plus an `agent` object.

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[ApiMetadataResponse](#schemaapimetadataresponse)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» agent|[AgentInfo](#schemaagentinfo)|false|none|The agent's own fields, from the `kind: Agent` document's `spec` (and `metadata.annotations`). Keys with no value are left out.|

## AgentInfo

<a id="schemaagentinfo"></a>
<a id="schema_AgentInfo"></a>
<a id="tocSagentinfo"></a>
<a id="tocsagentinfo"></a>

```json
{
  "types": [
    "API"
  ],
  "interfaces": [
    {
      "type": "A2A"
    }
  ],
  "skills": [
    {}
  ],
  "models": [
    {}
  ],
  "provider": {},
  "agentId": "string",
  "annotations": {
    "property1": "string",
    "property2": "string"
  }
}

```

The agent's own fields, from the `kind: Agent` document's `spec` (and `metadata.annotations`). Keys with no value are left out.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|types|[string]|false|none|How the agent is used. API (call it), EVENT (exchange events), LOCAL (run it yourself).|
|interfaces|[object]|false|none|`spec.interfaces`, at most one per type. Read an interface's definition file with `GET /agents/{agentId}/assets?type=AGENT_CARD`, `API_DEFINITION` or `AGENT_EVENT_DEFINITION`.|
|» type|string|false|none|none|
|skills|[object]|false|none|none|
|models|[object]|false|none|none|
|provider|object|false|none|none|
|agentId|string|false|none|The agent's own ID in its identity provider (`spec.agentId`). Shown only.|
|annotations|object|false|none|none|
|» **additionalProperties**|string|false|none|none|

#### Enumerated Values

|Property|Value|
|---|---|
|types|API|
|types|EVENT|
|types|LOCAL|
|type|A2A|
|type|REST|
|type|EVENT|

## SubscriptionPlanResponse

<a id="schemasubscriptionplanresponse"></a>
<a id="schema_SubscriptionPlanResponse"></a>
<a id="tocSsubscriptionplanresponse"></a>
<a id="tocssubscriptionplanresponse"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The plan's handle (unique per org). Not the internal database uuid.|
|displayName|string|false|none|none|
|description|string|false|none|none|
|conditions|[[SubscriptionPlanCondition](#schemasubscriptionplancondition)]|false|none|The plan's conditions. A plan saved before conditions shows its REQUEST_COUNT limits as its request-count condition and its TOTAL_TOKEN_COUNT limits as a token-count condition.|
|limits|[object]|false|none|The windows of the plan's request-count condition as REQUEST_COUNT limits, kept for older clients. Empty when the plan has no request-count condition.|
|» limitType|string|false|none|none|
|» limitCount|any|false|none|Returned as a string when the stored count exceeds the safe integer range, otherwise a number. Unlimited plans have no limit entries — the `limits` array is empty.|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|integer|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|string|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» timeUnit|string¦null|false|none|none|
|» timeAmount|integer|false|none|none|
|refId|string¦null|false|none|Platform API subscription plan UUID associated with this plan.|
|orgId|string|false|none|none|
|paid|boolean|false|none|Whether subscribers pay for this plan. A paid plan has `pricing`.|
|pricing|[PlanPricing](#schemaplanpricing)|false|none|What the plan costs; absent for a free plan. Given when the plan is created and can't be updated after that.|
|deprecated|boolean|false|none|Whether the plan is deprecated (`POST /subscription-plans/deprecate`). A deprecated plan is kept, read-only, for its subscriptions and the APIs that offer it; it is not offered for new subscriptions.|
|deprecatedAt|string(date-time)|false|none|When the plan was deprecated; absent for a current plan.|
|createdBy|string|false|none|Identity of the user who created this subscription plan, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|updatedBy|string|false|none|Identity of the user who last updated this subscription plan, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|limitType|REQUEST_COUNT|
|limitType|EVENT_COUNT|
|limitType|BANDWIDTH|
|limitType|TOTAL_TOKEN_COUNT|
|timeUnit|MINUTE|
|timeUnit|HOUR|
|timeUnit|DAY|
|timeUnit|MONTH|
|timeUnit|null|

## LabelResponse

<a id="schemalabelresponse"></a>
<a id="schema_LabelResponse"></a>
<a id="tocSlabelresponse"></a>
<a id="tocslabelresponse"></a>

```json
{
  "id": "premium",
  "displayName": "Premium APIs"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The label's handle (unique per org). Not the internal database uuid.|
|displayName|string|false|none|none|

## ApplicationResponse

<a id="schemaapplicationresponse"></a>
<a id="schema_ApplicationResponse"></a>
<a id="tocSapplicationresponse"></a>
<a id="tocsapplicationresponse"></a>

```json
{
  "id": "my-weather-app",
  "displayName": "Weather App",
  "description": "Application used to call Weather APIs.",
  "appKeyMappings": [
    {
      "asClientId": "asgardeo-client-abc123",
      "kmId": "km-uuid-12345",
      "type": "PRODUCTION"
    }
  ],
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2026-05-07T08:30:00Z",
  "updatedAt": "2026-05-07T08:30:00Z"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The application's handle (unique per org). Not the internal database uuid.|
|displayName|string|false|none|none|
|description|string|false|none|none|
|appKeyMappings|[[ApplicationKeyMappingSummary](#schemaapplicationkeymappingsummary)]|false|none|[OAuth client ID mapping entry attached to an application.]|
|createdBy|string|false|none|Identity of the user who created this application, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|updatedBy|string|false|none|Identity of the user who last updated this application, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

## ApplicationKeyMappingSummary

<a id="schemaapplicationkeymappingsummary"></a>
<a id="schema_ApplicationKeyMappingSummary"></a>
<a id="tocSapplicationkeymappingsummary"></a>
<a id="tocsapplicationkeymappingsummary"></a>

```json
{
  "asClientId": "asgardeo-client-abc123",
  "kmId": "km-uuid-12345",
  "type": "PRODUCTION"
}

```

OAuth client ID mapping entry attached to an application.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|asClientId|string|false|none|OAuth client ID, created directly in the key manager and linked to this application.|
|kmId|string|false|none|UUID of the key manager this client ID is linked to.|
|type|string|false|none|Key type for this mapping.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|PRODUCTION|
|type|SANDBOX|

## ViewResponse

<a id="schemaviewresponse"></a>
<a id="schema_ViewResponse"></a>
<a id="tocSviewresponse"></a>
<a id="tocsviewresponse"></a>

```json
{
  "id": "partner-apis",
  "displayName": "Partner APIs",
  "labels": [
    "partner",
    "public"
  ],
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|The view's handle (unique per org). Not the internal database uuid.|
|displayName|string|true|none|none|
|labels|[string]|true|none|none|
|createdBy|string|false|none|Identity of the user who created this view, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|updatedBy|string|false|none|Identity of the user who last updated this view, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

## OrganizationCreateRequest

<a id="schemaorganizationcreaterequest"></a>
<a id="schema_OrganizationCreateRequest"></a>
<a id="tocSorganizationcreaterequest"></a>
<a id="tocsorganizationcreaterequest"></a>

```json
{
  "displayName": "Acme Corporation",
  "businessOwner": "string",
  "businessOwnerContact": "string",
  "businessOwnerEmail": "user@example.com",
  "id": "acme",
  "idpRefId": "string",
  "cpRefId": "string",
  "configuration": {}
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|none|
|businessOwner|string|false|none|none|
|businessOwnerContact|string|false|none|none|
|businessOwnerEmail|string(email)|false|none|none|
|id|string|true|none|Desired handle for the organization (unique), stored as-is. Used in portal URLs.|
|idpRefId|string|true|none|The organization claim value asserted by the configured Identity Provider at SSO login. Must exactly match the IDP's org claim for that org's users, or login will fail. Distinct from `cpRefId`.|
|cpRefId|string¦null|false|none|Control Plane reference ID, included in outbound webhook event payloads. Not used for authentication.|
|configuration|object|false|none|Free-form organization configuration.|

## OrganizationUpdateRequest

<a id="schemaorganizationupdaterequest"></a>
<a id="schema_OrganizationUpdateRequest"></a>
<a id="tocSorganizationupdaterequest"></a>
<a id="tocsorganizationupdaterequest"></a>

```json
{
  "displayName": "Acme Corporation",
  "businessOwner": "string",
  "businessOwnerContact": "string",
  "businessOwnerEmail": "user@example.com",
  "id": "acme",
  "idpRefId": "string",
  "cpRefId": "string",
  "configuration": {}
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|none|
|businessOwner|string|false|none|none|
|businessOwnerContact|string|false|none|none|
|businessOwnerEmail|string(email)|false|none|none|
|id|string|true|none|Desired handle for the organization (unique), stored as-is. Used in portal URLs.|
|idpRefId|string|true|none|The organization claim value asserted by the configured Identity Provider at SSO login. Must exactly match the IDP's org claim for that org's users, or login will fail. Distinct from `cpRefId`.|
|cpRefId|string¦null|false|none|Control Plane reference ID, included in outbound webhook event payloads. Not used for authentication.|
|configuration|object|false|none|Free-form organization configuration.|

## SubscriptionPlanCondition

<a id="schemasubscriptionplancondition"></a>
<a id="schema_SubscriptionPlanCondition"></a>
<a id="tocSsubscriptionplancondition"></a>
<a id="tocssubscriptionplancondition"></a>

```json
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

```

One condition of a subscription plan. A built-in condition (request-count, tool-call-count, token-count) has the id its type fixes (requests, tool-calls, tokens) and its windows as params: `{"limits": [{"count", "timeAmount", "timeUnit"}], "onExceed", "tokenType"}`, with timeUnit one of MINUTE, HOUR, DAY or MONTH, onExceed reject (default) or allow, and tokenType total (default), prompt or completion for a token-count condition only. A custom condition has an id of its own (lowercase letters, digits and hyphens) and key-value pairs as params, at most 4 KB.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|type|string|true|none|none|
|params|object|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|type|request-count|
|type|tool-call-count|
|type|token-count|
|type|custom|

## SubscriptionPlanRequest

<a id="schemasubscriptionplanrequest"></a>
<a id="schema_SubscriptionPlanRequest"></a>
<a id="tocSsubscriptionplanrequest"></a>
<a id="tocssubscriptionplanrequest"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|Optional desired handle for the plan (unique per org), stored as-is. When omitted, the server generates a UUID handle. When the plan is created from a SubscriptionPlan YAML artifact instead, the handle is always taken from `metadata.name`. A new plan's handle is at most 40 characters, the most the Platform API keeps; a longer one is refused with `400` "id must be at most 40 characters". A plan that already has a longer handle keeps it.|
|refId|string|false|none|Platform API subscription plan UUID to associate with this plan.|
|pricing|[PlanPricing](#schemaplanpricing)|false|none|Optional, and only when the request creates the plan: the plan and this pricing are saved together, or neither is. Refused with `400` for an unknown meter or values the meter does not take. Pricing can't change once a plan is created: sent for a plan that already exists, it is refused with `409` and code `PLAN_PRICING_LOCKED`. Leave it out to keep the plan's pricing. When the portal's config disables monetization (`monetization.disabled`), only the Platform API creates plans with pricing; any other caller gets `409` with code `MONETIZATION_DISABLED`.|
|displayName|string|true|none|none|
|description|string|false|none|none|
|conditions|[[SubscriptionPlanCondition](#schemasubscriptionplancondition)]|false|none|The plan's conditions: at most one of each built-in type (request-count, tool-call-count, token-count) and any number of custom conditions, up to 20. Replaces all of them on update, and [] removes them all; omit it to keep them.|
|limits|[object]|false|none|Kept for older clients: use `conditions` instead. Sent without `conditions`, the REQUEST_COUNT limits that have a timeUnit set the plan's request-count condition, and its other conditions are kept; with no such limits the request-count condition is removed. Unlimited (-1) limits and other limit types are not kept. Ignored when `conditions` is sent.|
|» limitType|string|false|none|none|
|» limitCount|integer|true|none|Use -1 for unlimited, otherwise a positive number.|
|» timeUnit|string¦null|false|none|Omit for a limit with no time window.|
|» timeAmount|integer|false|none|Size of the time window, in `timeUnit` units.|
|type|string|false|none|Legacy shorthand accepted only via SubscriptionPlan/SubscriptionPlanList YAML upload (`multipart/form-data`); converted into `limits` before storage. Ignored for JSON requests — use `limits` instead.|
|requestCount|any|false|none|Legacy YAML shorthand paired with `type: requestcount`. Use -1 for unlimited.|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|integer|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|string|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|eventCount|any|false|none|Legacy YAML shorthand paired with `type: eventcount`. Not read: there is no event-count condition.|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|integer|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|limitType|REQUEST_COUNT|
|limitType|EVENT_COUNT|
|limitType|BANDWIDTH|
|limitType|TOTAL_TOKEN_COUNT|
|timeUnit|MINUTE|
|timeUnit|HOUR|
|timeUnit|DAY|
|timeUnit|MONTH|
|timeUnit|null|
|type|requestcount|
|type|eventcount|

## LabelRequest

<a id="schemalabelrequest"></a>
<a id="schema_LabelRequest"></a>
<a id="tocSlabelrequest"></a>
<a id="tocslabelrequest"></a>

```json
{
  "id": "premium",
  "displayName": "Premium APIs"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|Desired handle for the label (unique per org), stored as-is.|
|displayName|string|true|none|none|

## ApplicationRequest

<a id="schemaapplicationrequest"></a>
<a id="schema_ApplicationRequest"></a>
<a id="tocSapplicationrequest"></a>
<a id="tocsapplicationrequest"></a>

```json
{
  "displayName": "Weather App",
  "id": "my-weather-app",
  "description": "Application used to call Weather APIs."
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|none|
|id|string|false|none|Immutable, org-scoped slug for the application, stored as its handle. Optional — defaults to the application's `displayName` when omitted.|
|description|string|true|none|none|

## SubscriptionCreateRequest

<a id="schemasubscriptioncreaterequest"></a>
<a id="schema_SubscriptionCreateRequest"></a>
<a id="tocSsubscriptioncreaterequest"></a>
<a id="tocssubscriptioncreaterequest"></a>

```json
{
  "artifactId": "weather-api-v1",
  "subscriptionPlanId": "Gold",
  "name": "Mobile app"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|artifactId|string|true|none|API ID.|
|subscriptionPlanId|string|true|none|API Portal subscription plan ID.|
|name|string¦null|false|none|Optional name that tells the subscriber's subscriptions apart, such as the application that uses it. At most 255 characters, and need not be unique. Surrounding spaces are removed; a name of only spaces is refused with `400`. Omitted or null, the subscription has no name.|

## SubscriptionUpdateRequest

<a id="schemasubscriptionupdaterequest"></a>
<a id="schema_SubscriptionUpdateRequest"></a>
<a id="tocSsubscriptionupdaterequest"></a>
<a id="tocssubscriptionupdaterequest"></a>

```json
{
  "status": "ACTIVE",
  "name": "Mobile app (production)"
}

```

Give `status`, `name`, or both.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|false|none|none|
|name|string¦null|false|none|The subscription's new name. At most 255 characters, and need not be unique. Surrounding spaces are removed; a name of only spaces is refused with `400`. Null removes the name.|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|

## SubscriptionChangePlanRequest

<a id="schemasubscriptionchangeplanrequest"></a>
<a id="schema_SubscriptionChangePlanRequest"></a>
<a id="tocSsubscriptionchangeplanrequest"></a>
<a id="tocssubscriptionchangeplanrequest"></a>

```json
{
  "artifactId": "weather-api-v1",
  "planId": "Gold"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|artifactId|string|false|none|API ID the subscription belongs to. Optional — if provided, it is validated against the API derived from the existing subscription record and the request is rejected with 400 if they don't match. It is never used as a fallback: if the API cannot be derived from the subscription record, the request fails with 400 regardless of this value.|
|planId|string|true|none|API Portal subscription plan ID to switch to.|

## SubscriptionResponse

<a id="schemasubscriptionresponse"></a>
<a id="schema_SubscriptionResponse"></a>
<a id="tocSsubscriptionresponse"></a>
<a id="tocssubscriptionresponse"></a>

```json
{
  "subscriptionId": "sub-12345",
  "artifactId": "weather-api-v1",
  "subscriptionToken": "a3f1e8b2c4d6e8f0a1b3c5d7e9f10b2c4d6e8f0a1b3c5d7e9f10b2c4d6e8f0a1",
  "name": "Mobile app",
  "subscriptionPlanName": "Gold",
  "subscriptionPlanId": "gold",
  "artifactName": "Weather API",
  "artifactType": "RestApi",
  "subscriptionPlanDeprecated": false,
  "status": "ACTIVE",
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

Subscription payload.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|subscriptionId|string|false|none|none|
|artifactId|string|false|none|API ID.|
|subscriptionToken|string¦null|false|none|Plaintext subscription token, decrypted on every read (not just on create). Null if decryption fails (e.g. the encryption key changed since the token was stored).|
|name|string¦null|false|none|The subscriber's name for the subscription, or null when it has none.|
|subscriptionPlanName|string|false|none|Display name of the subscription plan.|
|subscriptionPlanId|string¦null|false|none|Handle of the subscription's plan.|
|artifactName|string¦null|false|none|Name of the subscribed API or MCP server.|
|artifactType|string¦null|false|none|Type of the subscribed artifact, such as `RestApi` or `Mcp`.|
|subscriptionPlanDeprecated|boolean|false|none|Whether the plan is deprecated; the subscription keeps working on it.|
|status|string|false|none|none|
|createdBy|string|false|none|Identity of the user who created the subscription, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|updatedBy|string|false|none|Identity of the user who last updated the subscription, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|

## ApiKeyRequest

<a id="schemaapikeyrequest"></a>
<a id="schema_ApiKeyRequest"></a>
<a id="tocSapikeyrequest"></a>
<a id="tocsapikeyrequest"></a>

```json
{
  "id": "weather_prod_key",
  "displayName": "Weather Prod Key",
  "subscriptionId": "sub-abc123",
  "appId": "my-weather-app",
  "expiresAt": "2026-12-31T23:59:59Z"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|Optional handle for the key. When provided it must match the pattern and be unique for this API; when omitted, the server generates a UUID handle.|
|displayName|string|false|none|Optional human-readable name for the key. Defaults to `id` when omitted.|
|subscriptionId|string|false|none|Optional subscription ID to associate the key with.|
|appId|string|false|none|Optional application ID to associate the key with, for analytics attribution only — it has no effect on the key's validity or authorization. Must belong to the same organization and be owned by the caller.|
|expiresAt|any|false|none|Optional ISO-8601 datetime with timezone, epoch seconds, or epoch milliseconds.|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|string(date-time)|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|number|false|none|none|

## ApiKeyMetadataResponse

<a id="schemaapikeymetadataresponse"></a>
<a id="schema_ApiKeyMetadataResponse"></a>
<a id="tocSapikeymetadataresponse"></a>
<a id="tocsapikeymetadataresponse"></a>

```json
{
  "id": "weather_prod_key",
  "displayName": "Weather Prod Key",
  "apiId": "weather-api-v1",
  "appId": "my-weather-app",
  "appDisplayName": "My Mobile App",
  "status": "ACTIVE",
  "expiresAt": "2026-12-31T23:59:59Z",
  "createdAt": "2019-08-24T14:15:22Z",
  "revokedAt": "2019-08-24T14:15:22Z"
}

```

API key metadata returned by list operations. Secret material is omitted.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|displayName|string|false|none|none|
|apiId|string|false|none|API ID the key belongs to.|
|appId|string¦null|false|none|ID of the application this key is associated with, if any. Analytics attribution only.|
|appDisplayName|string¦null|false|none|Display name of the associated application, if any.|
|status|string|false|none|none|
|expiresAt|string(date-time)¦null|false|none|none|
|createdAt|string(date-time)|false|none|none|
|revokedAt|string(date-time)¦null|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|REVOKED|

## ApiKeyResponse

<a id="schemaapikeyresponse"></a>
<a id="schema_ApiKeyResponse"></a>
<a id="tocSapikeyresponse"></a>
<a id="tocsapikeyresponse"></a>

```json
{
  "id": "weather_prod_key",
  "displayName": "Weather Prod Key",
  "key": "ak_dGhpcyBpcyBub3QgYSByZWFsIGtleQ",
  "expiresAt": "2026-12-31T23:59:59Z",
  "status": "ACTIVE"
}

```

API key response returned by generate/regenerate only. Unlike ApiKeyMetadataResponse, this does not include apiId, appId, appDisplayName, createdAt, or revokedAt — generate/regenerate return only these five fields.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|displayName|string|false|none|none|
|key|string|false|none|One-time plaintext API key secret.|
|expiresAt|string(date-time)¦null|false|none|none|
|status|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|REVOKED|

## ApiKeyApplicationResponse

<a id="schemaapikeyapplicationresponse"></a>
<a id="schema_ApiKeyApplicationResponse"></a>
<a id="tocSapikeyapplicationresponse"></a>
<a id="tocsapikeyapplicationresponse"></a>

```json
{
  "application": {
    "id": "my-weather-app",
    "displayName": "My Mobile App"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|application|object|false|none|none|
|» id|string|false|none|none|
|» displayName|string|false|none|none|

## KeyManagerDiscoveryRequest

<a id="schemakeymanagerdiscoveryrequest"></a>
<a id="schema_KeyManagerDiscoveryRequest"></a>
<a id="tocSkeymanagerdiscoveryrequest"></a>
<a id="tocskeymanagerdiscoveryrequest"></a>

```json
{
  "url": "https://api.asgardeo.io/t/myorg/oauth2/token/.well-known/openid-configuration"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|url|string(uri)|true|none|The discovery document's own URL — the full `.well-known` address, not the issuer it describes. Nothing is appended to it.|

## KeyManagerDiscoveryResponse

<a id="schemakeymanagerdiscoveryresponse"></a>
<a id="schema_KeyManagerDiscoveryResponse"></a>
<a id="tocSkeymanagerdiscoveryresponse"></a>
<a id="tocskeymanagerdiscoveryresponse"></a>

```json
{
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
  "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register"
}

```

Endpoints read out of the discovery document, named as the key manager payload names them rather than as the document does. Every field is optional: a server that declares no registration endpoint simply omits it, and the form leaves that field for the operator to fill in. Nothing else from the document is returned — every value here has been parsed as an absolute http/https URL, and a member that is not one is dropped.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|tokenEndpoint|string(uri)|false|none|From `token_endpoint`.|
|authorizeEndpoint|string(uri)|false|none|From `authorization_endpoint`.|
|registrationEndpoint|string(uri)|false|none|From `registration_endpoint`. Its presence means the server advertises Dynamic Client Registration; its absence does not prove the server lacks it, only that the document does not say so.|

## KeyManagerRequest

<a id="schemakeymanagerrequest"></a>
<a id="schema_KeyManagerRequest"></a>
<a id="tocSkeymanagerrequest"></a>
<a id="tocskeymanagerrequest"></a>

```json
{
  "displayName": "Asgardeo",
  "id": "asgardeo-prod",
  "enabled": true,
  "keyType": "SANDBOX",
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "provisioning": {
    "type": "thunderid",
    "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register",
    "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
    "supportedGrantTypes": [
      "client_credentials"
    ],
    "auth": {
      "method": "client_credentials",
      "clientId": "portal-provisioning-app",
      "clientSecret": "pa$$word",
      "username": "string",
      "password": "pa$$word",
      "scopes": [
        "internal_client_management"
      ],
      "resource": "string",
      "headerName": "Authorization",
      "scheme": "Bearer",
      "apiKey": "00aBcDeFgHiJkLmNoPqRsTuVwXyZ"
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|none|
|id|string|false|none|Optional desired handle for the key manager (unique per org), stored as-is. When omitted, the server generates a UUID handle. A collision on a handle you supply yourself is reported as 409.|
|enabled|boolean|false|none|none|
|keyType|string|false|none|Which environment this key manager issues keys for. Every key created on it inherits this value, so a deployment runs one key manager per environment rather than choosing per key. Accepted case-insensitively.<br><br>**Fixed at creation.** A `PUT` may repeat the stored value, so an unchanged round-trip succeeds, but changing it answers `409`: the keys already issued were created as that kind and reclassifying the key manager cannot change what they are.|
|tokenEndpoint|string(uri)|true|none|OAuth2 token endpoint, where a client exchanges its credentials for an access token. Required for every key manager. On its own it is all the portal needs to proxy token requests for an OAuth application created out of band; `provisioning` is what additionally lets the portal create those applications.|
|provisioning|[KeyManagerProvisioningRequest](#schemakeymanagerprovisioningrequest)|false|none|What the portal needs in order to register OAuth applications on this key manager itself, over Dynamic Client Registration (RFC 7591). Supply it and `POST /oauth2-keys` can create clients here; omit it and the key manager is still valid — it just holds a token endpoint, and applications must be created directly in the key manager as before.<br><br>Not accepted for a key manager declared in the portal configuration: those carry their own equivalent in the deployed TOML, and are read-only through this API.<br><br>The TLS and address-range escapes available in configuration (`insecure_skip_verify`, `allow_private_endpoints`, `allow_http_endpoints`) are deliberately absent here. They relax the outbound address guard, and an endpoint set through an authenticated API is precisely the case that guard exists for — so a key manager configured this way must use `https` and a public address, unless the deployment's own `[api_portal.key_manager_provisioning]` settings say otherwise.|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|

## KeyManagerUpdateRequest

<a id="schemakeymanagerupdaterequest"></a>
<a id="schema_KeyManagerUpdateRequest"></a>
<a id="tocSkeymanagerupdaterequest"></a>
<a id="tocskeymanagerupdaterequest"></a>

```json
{
  "displayName": "Asgardeo",
  "id": "asgardeo-prod",
  "keyType": "SANDBOX",
  "enabled": true,
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "provisioning": {
    "type": "thunderid",
    "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register",
    "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
    "supportedGrantTypes": [
      "client_credentials"
    ],
    "auth": {
      "method": "client_credentials",
      "clientId": "portal-provisioning-app",
      "clientSecret": "pa$$word",
      "username": "string",
      "password": "pa$$word",
      "scopes": [
        "internal_client_management"
      ],
      "resource": "string",
      "headerName": "Authorization",
      "scheme": "Bearer",
      "apiKey": "00aBcDeFgHiJkLmNoPqRsTuVwXyZ"
    }
  }
}

```

Partial update payload for a key manager. All fields are optional; only supplied fields are applied. Omitted fields retain their stored values.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|false|none|none|
|id|string|false|none|Desired handle for the key manager (unique per org), stored as-is.|
|keyType|string|false|none|Accepted only when it matches the stored value — sending the key manager back unchanged works, changing it answers `409`. See `keyType` on `KeyManagerRequest`.|
|enabled|boolean|false|none|none|
|tokenEndpoint|string(uri)|false|none|none|
|provisioning|[KeyManagerProvisioningRequest](#schemakeymanagerprovisioningrequest)|false|none|What the portal needs in order to register OAuth applications on this key manager itself, over Dynamic Client Registration (RFC 7591). Supply it and `POST /oauth2-keys` can create clients here; omit it and the key manager is still valid — it just holds a token endpoint, and applications must be created directly in the key manager as before.<br><br>Not accepted for a key manager declared in the portal configuration: those carry their own equivalent in the deployed TOML, and are read-only through this API.<br><br>The TLS and address-range escapes available in configuration (`insecure_skip_verify`, `allow_private_endpoints`, `allow_http_endpoints`) are deliberately absent here. They relax the outbound address guard, and an endpoint set through an authenticated API is precisely the case that guard exists for — so a key manager configured this way must use `https` and a public address, unless the deployment's own `[api_portal.key_manager_provisioning]` settings say otherwise.|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|

## KeyManagerResponseSchema

<a id="schemakeymanagerresponseschema"></a>
<a id="schema_KeyManagerResponseSchema"></a>
<a id="tocSkeymanagerresponseschema"></a>
<a id="tocskeymanagerresponseschema"></a>

```json
{
  "id": "asgardeo-prod",
  "displayName": "Asgardeo",
  "orgId": "org-12345",
  "enabled": true,
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "keyType": "SANDBOX",
  "source": "config",
  "type": "asgardeo",
  "canGenerateKeys": true,
  "provisioning": {
    "type": "thunderid",
    "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register",
    "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
    "supportedGrantTypes": [
      "client_credentials"
    ],
    "authMethod": "client_credentials",
    "headerName": "Authorization",
    "scheme": "Bearer",
    "clientId": "portal-provisioning-app",
    "username": "string",
    "scopes": [
      "string"
    ],
    "resource": "string",
    "hasClientSecret": true,
    "hasPassword": false,
    "hasApiKey": false
  },
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

Key manager configuration.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The key manager's handle (unique per org). Not the internal database uuid.|
|displayName|string|false|none|none|
|orgId|string|false|none|none|
|enabled|boolean|false|none|none|
|tokenEndpoint|string(uri)|false|none|none|
|keyType|string|false|none|Which environment this key manager issues keys for. Always present; `PRODUCTION` for a key manager created before this field existed.|
|source|string|false|none|Where this key manager is declared. `config` entries come from the portal's deployed configuration and are read-only through this API — `PUT` and `DELETE` on one answer `409`. `api` entries are stored records, created through this API, and are fully mutable. A `config` entry carries no `orgId` or audit fields, because it is declared per portal in a file rather than created by a user.|
|type|string|false|none|Which built-in driver handles this key manager, fixed when it is created. A DCR driver registers OAuth applications here; `provision` registers nothing, and its applications are created at the identity server and recorded by client id. A key manager with no provisioning configuration resolves to `provision`, which is what the portal actually uses for it — so this is always populated. The accepted values are the drivers shipped in this build.|
|canGenerateKeys|boolean|false|none|Whether `POST /oauth2-keys` can register an OAuth application on this key manager. True for a config-declared entry, and for an `api` entry that has a `provisioning` configuration. False means the key manager is usable for token requests against an application created elsewhere, but the portal cannot create one for you. Equivalent to `type` being anything other than `provision`; retained because it states the consequence directly.|
|provisioning|[KeyManagerProvisioningResponse](#schemakeymanagerprovisioningresponse)|false|none|The stored provisioning configuration, with every credential omitted. `hasClientSecret`, `hasPassword` and `hasApiKey` report whether one is held, which is what a form needs in order to offer "leave blank to keep the current value" without ever receiving the value itself. Only the one matching `authMethod` can be true.|
|createdBy|string|false|none|Identity of the user who created this key manager, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items, and omitted for a `config` entry, which no user created.|
|updatedBy|string|false|none|Identity of the user who last updated this key manager, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|
|source|config|
|source|api|

## KeyManagerPublicResponseSchema

<a id="schemakeymanagerpublicresponseschema"></a>
<a id="schema_KeyManagerPublicResponseSchema"></a>
<a id="tocSkeymanagerpublicresponseschema"></a>
<a id="tocskeymanagerpublicresponseschema"></a>

```json
{
  "id": "asgardeo-prod",
  "displayName": "Asgardeo",
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "keyType": "SANDBOX",
  "source": "config"
}

```

Minimal developer-facing key manager view.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The key manager's handle (unique per org). Not the internal database uuid.|
|displayName|string|false|none|none|
|tokenEndpoint|string(uri)|false|none|none|
|keyType|string|false|none|The environment keys created here will belong to. Present in the developer-facing view because choosing a key manager is how a developer chooses that.|
|source|string|false|none|Where this key manager is declared. `config` entries come from the portal's deployed configuration and are read-only through this API — `PUT` and `DELETE` on one answer `409`. `api` entries are stored records, created through this API, and are fully mutable. A `config` entry carries no `orgId` or audit fields, because it is declared per portal in a file rather than created by a user.|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|
|source|config|
|source|api|

## WebhookSubscriberRequest

<a id="schemawebhooksubscriberrequest"></a>
<a id="schema_WebhookSubscriberRequest"></a>
<a id="tocSwebhooksubscriberrequest"></a>
<a id="tocswebhooksubscriberrequest"></a>

```json
{
  "id": "production-gateway",
  "displayName": "Production Gateway",
  "targetUrl": "https://gateway.example.com/api-portal-webhook",
  "secret": "<shared-secret>",
  "events": [
    "apikey.*",
    "subscription.*"
  ],
  "enabled": true,
  "timeoutMs": 5000
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|Optional handle for the webhook subscriber (unique per org), stored as-is. When omitted, the server generates a UUID handle. Supply it only when you need a specific, stable identifier — it is the id used in the resource path, and a collision on a handle you supplied yourself is reported as 409.|
|displayName|string|true|none|Display name for the webhook subscriber.|
|targetUrl|string(uri)|true|none|Target URL events are POSTed to.|
|secret|string|false|none|Shared secret, used for two purposes: signing outgoing payloads (HMAC-SHA256), and deriving the AES-256-GCM key that encrypts sensitive fields in secret event payloads (apikey.*, subscription.*) so only the subscriber can read the plaintext value. Stored encrypted; never returned in responses.|
|events|[string]|false|none|Glob-style event type allowlist (only a trailing `*` wildcard is supported, e.g. `apikey.*`). Omit or leave empty to receive all event types.|
|enabled|boolean|false|none|none|
|timeoutMs|integer|false|none|none|

## BillingConfigurationRequest

<a id="schemabillingconfigurationrequest"></a>
<a id="schema_BillingConfigurationRequest"></a>
<a id="tocSbillingconfigurationrequest"></a>
<a id="tocsbillingconfigurationrequest"></a>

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

The billing engine, the payment provider it bills through, and their keys: the Moesif Collector Application Id, the Moesif management key, the Stripe key and the Stripe publishable key. When the portal's config sets the Moesif keys, only the Stripe keys are sent, and a request that sends a Moesif key is refused with `400` (`BILLING_INPUT_INVALID`); otherwise all four are required. The billing engine and payment provider default to MOESIF and STRIPE.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|provider|string|false|none|The billing engine, which meters usage and keeps plans and prices.|
|paymentProvider|string|false|none|The payment provider the billing engine bills through.|
|moesifCollectorApplicationId|string|false|write-only|The Moesif Collector Application ID.|
|moesifManagementKey|string|false|write-only|A Moesif management API key with read and write access to plans, prices and billing meters.|
|stripeApiKey|string|true|write-only|A Stripe restricted (or secret) key. A test key puts the portal in test mode. Restricted keys need write access to Customers, Checkout Sessions, Subscriptions, Customer portal and Webhook Endpoints, and read access to Invoices, Products and Prices.|
|stripePublishableKey|string|true|write-only|The Stripe publishable key of the same account and mode as the API key. The subscriber's browser starts Stripe's checkout with it; it is public by design.|
|webhookBaseUrl|string|false|none|The public https address Stripe reaches the portal at, such as `https://portal.example.com`; a path is kept, for a portal behind a proxy. The portal's webhook endpoint is registered under it. Defaults to the portal's own address (`server.base_url`).|

##### Enumerated Values

|Property|Value|
|---|---|
|provider|MOESIF|
|paymentProvider|STRIPE|

## BillingWebhookEndpointRequest

<a id="schemabillingwebhookendpointrequest"></a>
<a id="schema_BillingWebhookEndpointRequest"></a>
<a id="tocSbillingwebhookendpointrequest"></a>
<a id="tocsbillingwebhookendpointrequest"></a>

```json
{
  "webhookBaseUrl": "string"
}

```

The public address to move the portal's Stripe webhook endpoint to.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|webhookBaseUrl|string|true|none|The public https address Stripe reaches the portal at, such as `https://portal.example.com`; a path is kept, for a portal behind a proxy.|

## BillingConfiguration

<a id="schemabillingconfiguration"></a>
<a id="schema_BillingConfiguration"></a>
<a id="tocSbillingconfiguration"></a>
<a id="tocsbillingconfiguration"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|provider|string|false|none|The billing engine: MOESIF meters usage and keeps the billing catalog, which Moesif syncs to the payment provider.|
|paymentProvider|string|false|none|The payment provider the billing engine bills through, which holds customers, subscriptions and payments.|
|mode|string|false|none|From the Stripe key.|
|webhookEndpointUrl|string(uri)|false|none|Where Stripe sends this portal's events; the address ends with the organization's id.|
|webhookBaseUrl|string(uri)|false|none|The public address the webhook endpoint is under; change it with `PUT /billing-configuration/webhook-endpoint`.|
|webhookRegistered|boolean|false|none|Whether the portal holds the signing secret of its endpoint, which Stripe returns when the portal registers the endpoint.|
|createdBy|string|false|none|Who set billing up.|
|createdAt|string(date-time)|false|none|When billing was set up. A billing configuration is not updated; it is removed and set up again.|

##### Enumerated Values

|Property|Value|
|---|---|
|provider|MOESIF|
|paymentProvider|STRIPE|
|mode|TEST|
|mode|LIVE|

## CheckoutSession

<a id="schemacheckoutsession"></a>
<a id="schema_CheckoutSession"></a>
<a id="tocScheckoutsession"></a>
<a id="tocscheckoutsession"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|status|string|false|none|OPEN until Stripe confirms the payment (COMPLETED) or the checkout ends unpaid (EXPIRED). A checkout that ends unpaid is deleted: EXPIRED is returned once, by the request that finds it ended, and the checkout is not found after that.|
|artifactId|string¦null|false|none|none|
|subscriptionPlanId|string¦null|false|none|none|
|subscriptionId|string¦null|false|none|The subscription created when the checkout completed.|
|clientSecret|string|false|none|Returned when a checkout is started or resumed: what the browser mounts the open checkout with (Stripe Embedded Checkout). Only the checkout's subscriber receives it.|
|publishableKey|string|false|none|Returned with clientSecret. The payment provider's public key the browser starts its checkout with.|

##### Enumerated Values

|Property|Value|
|---|---|
|status|OPEN|
|status|COMPLETED|
|status|EXPIRED|

## BillingAmountLine

<a id="schemabillingamountline"></a>
<a id="schema_BillingAmountLine"></a>
<a id="tocSbillingamountline"></a>
<a id="tocsbillingamountline"></a>

```json
{
  "description": "string",
  "usage": true,
  "quantity": 0,
  "amount": "string",
  "amountText": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|description|string|false|none|The plan's fee ("Monthly fee"), or what a usage charge counts ("Billable calls").|
|usage|boolean|false|none|True for a usage charge.|
|quantity|number¦null|false|none|none|
|amount|string|false|none|Decimal amount in the currency.|
|amountText|string|false|none|none|

## BillingEstimate

<a id="schemabillingestimate"></a>
<a id="schema_BillingEstimate"></a>
<a id="tocSbillingestimate"></a>
<a id="tocsbillingestimate"></a>

```json
{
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
}

```

The charges of the current billing period so far, from the billing provider's preview of the next invoice.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|currency|string|false|none|none|
|periodStart|string(date-time)¦null|false|none|none|
|periodEnd|string(date-time)¦null|false|none|none|
|lines|[[BillingAmountLine](#schemabillingamountline)]|false|none|none|
|total|string|false|none|none|
|totalText|string|false|none|none|

## SubscriptionBilling

<a id="schemasubscriptionbilling"></a>
<a id="schema_SubscriptionBilling"></a>
<a id="tocSsubscriptionbilling"></a>
<a id="tocssubscriptionbilling"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|subscriptionId|string|false|none|none|
|endsAt|string(date-time)¦null|false|none|When the subscription ends, after the subscriber unsubscribed from a flat rate plan.|
|byUsage|boolean|false|none|True when the plan is charged by usage: unsubscribing ends it now. A flat rate plan runs to the end of the period already paid for.|
|status|string|false|none|PAST_DUE while the billing provider retries a failed payment (calls still work). PAYMENT_PENDING once the retries have ended unpaid: the gateway refuses calls (403) until the invoice is paid. This is the same whatever the Stripe account is set to do after the last failed retry, including leaving the subscription past due.|
|billingStatus|string|false|none|none|
|currentPeriod|object|false|none|none|
|» start|string(date-time)¦null|false|none|none|
|» end|string(date-time)¦null|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|PAST_DUE|
|status|PAYMENT_PENDING|
|billingStatus|ACTIVE|
|billingStatus|PAST_DUE|
|billingStatus|UNPAID|
|billingStatus|CANCELLED|

## Usage

<a id="schemausage"></a>
<a id="schema_Usage"></a>
<a id="tocSusage"></a>
<a id="tocsusage"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|subscriptions|[object]|false|none|The caller's usage-based subscriptions.|
|» id|string|false|none|none|
|» apiName|string|false|none|none|
|» apiVersion|string|false|none|none|
|» planName|string|false|none|none|
|subscriptionId|string¦null|false|none|none|
|period|string|false|none|none|
|from|string(date-time)¦null|false|none|none|
|to|string(date-time)¦null|false|none|none|
|status|string¦null|false|none|none|
|usage|object¦null|false|none|The subscription's billable usage, per usage price; null when the caller has no usage based subscription, or none of its prices can be counted.|
|» interval|string|false|none|How the usage is grouped.|
|» intervals|[string]|false|none|The groupings this period can be shown in.|
|» prices|[object]|false|none|The usage of each usage price the subscription was sold with.|
|»» name|string|false|none|The price's name ("Successful calls · 200").|
|»» unit|string|false|none|What is counted, singular ("request", "token").|
|»» total|number¦null|false|none|The usage over the range; null when it could not be read.|
|»» buckets|[object]¦null|false|none|Every hour, day or week of the range, oldest first; null when the usage could not be read.|
|»»» start|string(date-time)|false|none|none|
|»»» value|number¦null|false|none|The usage in the bucket; null for one still to come.|
|estimate|[BillingEstimate](#schemabillingestimate)¦null|false|none|The charges of the current billing period so far, from the billing provider's preview of the next invoice.|
|usageAvailable|boolean|false|none|False when usage could not be read from the billing provider.|

##### Enumerated Values

|Property|Value|
|---|---|
|interval|HOUR|
|interval|DAY|
|interval|WEEK|

## BillingInvoiceList

<a id="schemabillinginvoicelist"></a>
<a id="schema_BillingInvoiceList"></a>
<a id="tocSbillinginvoicelist"></a>
<a id="tocsbillinginvoicelist"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|period|string|false|none|none|
|canManageBilling|boolean|false|none|Whether the caller can open the billing provider's billing page, where they manage payment methods (they have a customer there).|
|invoicesAvailable|boolean|false|none|False when the invoices could not be read from the billing provider.|
|nextCursor|string¦null|false|none|Pass as `after` for the next page; null on the last page.|
|invoices|[object]|false|none|none|
|» id|string|false|none|none|
|» number|string¦null|false|none|none|
|» date|string(date-time)¦null|false|none|none|
|» subscription|string¦null|false|none|The API and plan the invoice is for ("Weather API v1 · Gold").|
|» amount|string|false|none|none|
|» amountText|string|false|none|none|
|» status|string|false|none|none|
|» statusText|string|false|none|none|
|» url|string¦null|false|none|none|
|» pdfUrl|string¦null|false|none|none|

## RevenueReport

<a id="schemarevenuereport"></a>
<a id="schema_RevenueReport"></a>
<a id="tocSrevenuereport"></a>
<a id="tocsrevenuereport"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|configured|boolean|false|none|False when billing is not set up; no other field is then given.|
|billingSince|string(date-time)|false|none|When billing was set up, the start of "all time" for the report.|
|paidSubscriptions|integer|false|none|none|
|paidApis|integer|false|none|none|
|paymentIssues|object|false|none|none|
|» pastDue|integer|false|none|none|
|» paymentPending|integer|false|none|none|

## RevenueInvoiceList

<a id="schemarevenueinvoicelist"></a>
<a id="schema_RevenueInvoiceList"></a>
<a id="tocSrevenueinvoicelist"></a>
<a id="tocsrevenueinvoicelist"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|invoicesAvailable|boolean|false|none|False when the invoices could not be read from the billing provider.|
|nextCursor|string¦null|false|none|Pass as `after` for the next page; null on the last page.|
|invoices|[object]|false|none|none|
|» number|string¦null|false|none|none|
|» created|string(date-time)¦null|false|none|none|
|» currency|string|false|none|The three-letter currency code (USD).|
|» total|string|false|none|What the invoice charges in all, in the currency's main unit ("49.00").|
|» paid|boolean|false|none|False for an invoice still unpaid (open or uncollectible).|
|» subscriber|object|false|none|none|
|»» name|string¦null|false|none|none|
|»» email|string¦null|false|none|none|
|» subscriptionId|string¦null|false|none|The portal subscription the invoice bills, when the portal still has it.|
|» api|string¦null|false|none|The API and its version ("Weather API v1.0"); null when no line is one of the plan's prices.|
|» plan|string¦null|false|none|none|
|» items|[object]|false|none|The invoice's lines for the plan's prices.|
|»» name|string|false|none|The price's name ("Successful calls · 200"), or the fee's ("Monthly fee").|
|»» amount|string|false|none|none|
|»» quantity|integer¦null|false|none|The units a usage price charged for; null for the fee.|
|»» unit|string¦null|false|none|What a unit is (request, token); null for the fee.|
|»» countsRequests|boolean|false|none|True for a usage price whose meter counts requests.|

## Meter

<a id="schemameter"></a>
<a id="schema_Meter"></a>
<a id="tocSmeter"></a>
<a id="tocsmeter"></a>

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

What a paid plan charges for. A meter has no conditions: each plan price on it picks the requests it counts with its own filters, on the properties `filterFields` lists. The event fields a meter reads are stored on it as full paths in the Moesif event, so a gateway that names its analytics fields differently can be metered too. An event key is 1 to 255 characters with no spaces. Every event must also carry the billing customer and subscription ids, as `metadata.billingCustomerId` and `metadata.billingSubscriptionId`: a gateway that does not send them can be metered, but not billed. A meter that a plan prices can neither change nor be deleted, its event keys included.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The meter's handle: 3 to 40 lowercase letters, digits or hyphens. Derived from `displayName` when omitted on create.|
|displayName|string|true|none|none|
|description|string¦null|false|none|none|
|type|string|true|none|What is counted: requests (`REQUEST_COUNT`, each request counts 1), or the tokens of AI API requests (`TOKENS`, which add up the number at `typeKey`). The meter's name says what it counts, such as "Input tokens". Cannot change once a plan prices the meter.|
|typeKey|string¦null|false|none|The event field whose number a `TOKENS` meter adds up, such as `metadata.aiTokenUsage.promptTokens`. Our gateway also sends `metadata.aiTokenUsage.completionTokens` and `metadata.aiTokenUsage.totalTokens`. 1 to 255 characters with no spaces. Required for a `TOKENS` meter and refused for any other. Always present in a response; null for `REQUEST_COUNT`. Cannot change once a plan prices the meter.|
|filterFields|[[MeterFilterField](#schemameterfilterfield)]|false|none|The properties this meter's prices can filter on, each a name and the event key it reads: at most 10, with names unique ignoring case and keys unique. Empty or absent for none. Cannot change once a plan prices the meter (`409` with code `METER_IN_USE`). Always present in a response.|
|planCount|integer|false|read-only|How many plans have a price on this meter. While it is above 0, the meter can't be updated or deleted.|
|createdBy|string|false|read-only|none|
|updatedBy|string|false|read-only|none|
|createdAt|string(date-time)|false|read-only|none|
|updatedAt|string(date-time)|false|read-only|none|

##### Enumerated Values

|Property|Value|
|---|---|
|type|REQUEST_COUNT|
|type|TOKENS|

## MeterFilterField

<a id="schemameterfilterfield"></a>
<a id="schema_MeterFilterField"></a>
<a id="tocSmeterfilterfield"></a>
<a id="tocsmeterfilterfield"></a>

```json
{
  "field": "API type",
  "eventKey": "metadata.apiType"
}

```

A property the prices of a meter can filter on: a name the administrator chooses and the event field it reads. A property may read the meter's own `typeKey`, so prices can compare the number the meter adds up.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|field|string|true|none|The property's name, 1 to 40 characters, unique within the meter ignoring case ("Region" and "region" are the same name). Stored as written.|
|eventKey|string|true|none|The event field the property reads: 1 to 255 characters with no spaces, unique within the meter. Our gateway's events have `response.status`, `request.verb`, `metadata.apiType`, `metadata.mcpAnalytics.jsonRpcMethod`, `metadata.mcpAnalytics.capabilityName`, and the token counts `metadata.aiTokenUsage.promptTokens`, `metadata.aiTokenUsage.completionTokens` and `metadata.aiTokenUsage.totalTokens`, and Moesif adds `request.route`, the request path with its IDs as `:id`.|

## PriceTier

<a id="schemapricetier"></a>
<a id="schema_PriceTier"></a>
<a id="tocSpricetier"></a>
<a id="tocspricetier"></a>

```json
{
  "upTo": 10000,
  "unitAmount": "0.002",
  "flatAmount": "string"
}

```

One tier of a `VOLUME` or `GRADUATED` price. Every tier but the last has an `upTo` greater than the tier before it; the last has none. Each tier has a `unitAmount`, a `flatAmount` or both.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|upTo|integer¦null|false|none|The last unit of the tier, greater than the tier before it; null on the last tier.|
|unitAmount|string¦null|false|none|The price of each unit in the tier: a decimal amount with up to 12 digits before the point and up to 12 after it.|
|flatAmount|string¦null|false|none|The flat fee of the tier: a decimal amount with up to 12 digits before the point and up to 12 after it.|

## PriceFilter

<a id="schemapricefilter"></a>
<a id="schema_PriceFilter"></a>
<a id="tocSpricefilter"></a>
<a id="tocspricefilter"></a>

```json
{
  "field": "API type",
  "operator": "EQUALS",
  "values": [
    "RestApi"
  ]
}

```

A filter of a price: the price counts only the requests whose property `field` matches. Any operator works on any property. `EQUALS`, `NOT_EQUALS` and `STARTS_WITH` take one text value; `IN` and `NOT_IN` take 1 to 20, repeats dropped and the order kept. Text values are matched exactly as written, case included. `STARTS_WITH` is a plain text prefix: `/orders` also matches `/orders-archive`. `NOT_EQUALS` and `NOT_IN` count the requests that have the property with another value: a request without it is not counted. `GREATER_THAN`, `GREATER_THAN_OR_EQUAL`, `LESS_THAN` and `LESS_THAN_OR_EQUAL` compare the property as a number with one whole number from 0 to 1000000000000, stored without leading zeros. On one property, a price has either one filter with `EQUALS`, `NOT_EQUALS`, `IN`, `NOT_IN` or `STARTS_WITH`, or one or two comparisons that can all be true together, such as more than 100 and at most 500. Values are not checked against what the property holds: a filter that can't match the event field, such as text on a number, counts nothing. Our gateway's API types are `RestApi`, `WebSubApi`, `LlmProvider`, `LlmProxy`, `Mcp` and `Agent`. A batched JSON-RPC request (an array of messages) has no MCP method in its event. A price is sold on every API its plan is offered on, whatever its filters.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|field|string|true|none|The name of one of the meter's `filterFields`, matched ignoring case and stored with the meter's spelling.|
|operator|string|true|none|none|
|values|[string]|true|none|One value for `EQUALS`, `NOT_EQUALS`, `STARTS_WITH` and the comparisons; 1 to 20 for `IN` and `NOT_IN`. Each value is 1 to 255 characters; a comparison's value is a whole number from 0 to 1000000000000.|

##### Enumerated Values

|Property|Value|
|---|---|
|operator|EQUALS|
|operator|NOT_EQUALS|
|operator|IN|
|operator|NOT_IN|
|operator|STARTS_WITH|
|operator|GREATER_THAN|
|operator|GREATER_THAN_OR_EQUAL|
|operator|LESS_THAN|
|operator|LESS_THAN_OR_EQUAL|

## PlanPrice

<a id="schemaplanprice"></a>
<a id="schema_PlanPrice"></a>
<a id="tocSplanprice"></a>
<a id="tocsplanprice"></a>

```json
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

```

One usage price of a plan: what the units its meter counts cost. PER_UNIT charges `unitAmount` per `unitQuantity` units; VOLUME prices all the units at the tier their total falls in; GRADUATED prices the units in each tier at that tier's price. Fields of another model are refused. A price has no name of its own: subscribers see the meter's name followed by each filter, separated by " · ": the values of an `EQUALS` or `IN` filter joined with ", ", "not" and the values of a `NOT_EQUALS` or `NOT_IN` filter, the value of a `STARTS_WITH` filter followed by "…", and the property's name, sign and value of a comparison. Examples: "LLM input tokens · LlmProvider", "API calls · not DELETE, OPTIONS", "API calls · /orders…", "LLM input tokens · Prompt tokens > 333", "API calls".

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|meterId|string|true|none|The `id` of the meter that counts the units, one of the organization's meters (`GET /meters`).|
|filters|[[PriceFilter](#schemapricefilter)]|false|none|The requests of the meter this price counts: those that match every filter, each on a property the meter's `filterFields` lists; at most 20 in all. Empty or absent to count everything the meter counts. Always present in a response.|
|pricingModel|string|true|none|none|
|unitAmount|string¦null|false|none|PER_UNIT only. The price per `unitQuantity` units: a decimal amount with up to 12 digits before the point and up to 12 after it.|
|unitQuantity|integer¦null|false|none|PER_UNIT only (default 1). A whole number from 1 to 1000000000.|
|tiers|[[PriceTier](#schemapricetier)]¦null|false|none|VOLUME and GRADUATED only, and 1 to 10 for them. In ascending order; the last tier has no `upTo`.|

##### Enumerated Values

|Property|Value|
|---|---|
|pricingModel|PER_UNIT|
|pricingModel|VOLUME|
|pricingModel|GRADUATED|

## PlanPricing

<a id="schemaplanpricing"></a>
<a id="schema_PlanPricing"></a>
<a id="tocSplanpricing"></a>
<a id="tocsplanpricing"></a>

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

What a paid subscription plan costs, in one currency and billing period. A plan is either a flat rate (`FLAT_RATE`: `flatAmount` every billing period, no prices) or usage based (`USAGE_BASED`: 1 to 20 prices, no `flatAmount`). A meter may have several prices in a plan, but two prices on one meter may not count the same request: they must differ on a property that either filters on, where a property only one of them filters on matches any value for the other. On one property, two prices' filters can match the same value when: two `EQUALS` or `IN` filters share a value; some value of an `EQUALS` or `IN` filter is not excluded by a `NOT_EQUALS` or `NOT_IN` filter, or starts with the value of a `STARTS_WITH` filter; the value of one `STARTS_WITH` filter starts with the other's; their comparisons' whole-number ranges overlap; some value of an `EQUALS` or `IN` filter is a whole number in the range of comparisons; and always for a `NOT_EQUALS` or `NOT_IN` filter with another such filter, a `STARTS_WITH` filter or comparisons, and for a `STARTS_WITH` filter with comparisons. Requests that no price counts are not charged. `prices` is returned sorted by price name. Amounts are decimal strings in the currency's main unit (`"0.01"` is one cent in USD). The pricing is given when the plan is created and can't be updated after that, so a field the pricing, a price, a filter or a tier does not take is refused rather than ignored.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|pricingType|string|true|none|none|
|currency|string|true|none|ISO 4217 currency code (three letters) of a currency with two decimal places. Currencies with no or three decimal places (such as JPY or KWD) are refused.|
|billingPeriod|string|false|none|none|
|flatAmount|string¦null|false|none|FLAT_RATE only, and required for it: the amount charged every billing period, more than 0, with up to 12 digits before the point and up to 12 after it. Null in a response for a usage based plan.|
|prices|[[PlanPrice](#schemaplanprice)]|false|none|USAGE_BASED only, and 1 to 20 for it: the usage prices. Always present in a response; empty for a flat rate plan.|
|createdBy|string|false|read-only|Who created the plan, and with it the pricing.|
|createdAt|string(date-time)|false|read-only|none|

##### Enumerated Values

|Property|Value|
|---|---|
|pricingType|FLAT_RATE|
|pricingType|USAGE_BASED|
|billingPeriod|MONTH|
|billingPeriod|YEAR|

## AccessKeyRequest

<a id="schemaaccesskeyrequest"></a>
<a id="schema_AccessKeyRequest"></a>
<a id="tocSaccesskeyrequest"></a>
<a id="tocsaccesskeyrequest"></a>

```json
{
  "displayName": "AI Control Plane (production)"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|A name that says which control plane uses the key.|

## AccessKeyKeyResponse

<a id="schemaaccesskeykeyresponse"></a>
<a id="schema_AccessKeyKeyResponse"></a>
<a id="tocSaccesskeykeyresponse"></a>
<a id="tocsaccesskeykeyresponse"></a>

```json
{
  "id": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33",
  "keyHint": "9f3a",
  "lastUsedAt": "2019-08-24T14:15:22Z",
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z"
}

```

One key of an Access Key. The raw key is never included.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|keyHint|string|false|none|The key's last four characters, to tell keys apart.|
|lastUsedAt|string(date-time)¦null|false|none|When a control plane last called the portal with the key (refreshed at most every five minutes); null if never.|
|createdBy|string|false|none|Display name of the user who created this key (with the Access Key, or in a rotation).|
|createdAt|string(date-time)|false|none|none|

## AccessKeyResponse

<a id="schemaaccesskeyresponse"></a>
<a id="schema_AccessKeyResponse"></a>
<a id="tocSaccesskeyresponse"></a>
<a id="tocsaccesskeyresponse"></a>

```json
{
  "id": "5d2e8a10-7c4b-4f3e-a1b2-9c8d7e6f5a43",
  "orgId": "org-12345",
  "displayName": "AI Control Plane (production)",
  "keys": [
    {
      "id": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33",
      "keyHint": "9f3a",
      "lastUsedAt": "2019-08-24T14:15:22Z",
      "createdBy": "string",
      "createdAt": "2019-08-24T14:15:22Z"
    }
  ],
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z"
}

```

An Access Key (a key group): the named credential given to one control plane, with its keys (one, or more during a rotation, newest first).

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|orgId|string|false|none|none|
|displayName|string|false|none|none|
|keys|[[AccessKeyKeyResponse](#schemaaccesskeykeyresponse)]|false|none|[One key of an Access Key. The raw key is never included.]|
|createdBy|string|false|none|Who created the Access Key, or `deleted_user` if that user no longer exists.|
|createdAt|string(date-time)|false|none|none|

## AccessKeyCreatedResponse

<a id="schemaaccesskeycreatedresponse"></a>
<a id="schema_AccessKeyCreatedResponse"></a>
<a id="tocSaccesskeycreatedresponse"></a>
<a id="tocsaccesskeycreatedresponse"></a>

```json
{
  "id": "5d2e8a10-7c4b-4f3e-a1b2-9c8d7e6f5a43",
  "orgId": "org-12345",
  "displayName": "AI Control Plane (production)",
  "keys": [
    {
      "id": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33",
      "keyHint": "9f3a",
      "lastUsedAt": "2019-08-24T14:15:22Z",
      "createdBy": "string",
      "createdAt": "2019-08-24T14:15:22Z"
    }
  ],
  "createdBy": "string",
  "createdAt": "2019-08-24T14:15:22Z",
  "key": "ae99168811f41b62a3c6c64f08523f40ab7094155f06c2854839be483bca9f3a",
  "keyId": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33"
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[AccessKeyResponse](#schemaaccesskeyresponse)|false|none|An Access Key (a key group): the named credential given to one control plane, with its keys (one, or more during a rotation, newest first).|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» key|string|true|none|The new raw key (64 hexadecimal characters). Shown once; the portal cannot show it again.|
|» keyId|string|true|none|The `id` of the new key in `keys`.|

## WebhookSubscriberResponseSchema

<a id="schemawebhooksubscriberresponseschema"></a>
<a id="schema_WebhookSubscriberResponseSchema"></a>
<a id="tocSwebhooksubscriberresponseschema"></a>
<a id="tocswebhooksubscriberresponseschema"></a>

```json
{
  "id": "production-gateway",
  "orgId": "org-12345",
  "displayName": "Production Gateway",
  "targetUrl": "https://gateway.example.com/api-portal-webhook",
  "enabled": true,
  "events": [
    "apikey.*",
    "subscription.*"
  ],
  "timeoutMs": 5000,
  "hasSecret": true,
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

Webhook subscriber configuration. The secret is never included.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The webhook subscriber's handle (unique per org). Not the internal database uuid.|
|orgId|string|false|none|none|
|displayName|string|false|none|none|
|targetUrl|string(uri)|false|none|none|
|enabled|boolean|false|none|none|
|events|[string]|false|none|none|
|timeoutMs|integer|false|none|none|
|hasSecret|boolean|false|none|Whether a secret is configured. The same secret both HMAC-signs outgoing payloads and encrypts sensitive fields in secret event payloads.|
|createdBy|string|false|none|Identity of the user who created this webhook subscriber, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items.|
|updatedBy|string|false|none|Identity of the user who last updated this webhook subscriber, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

## WebhookSubscriberDeliverySummary

<a id="schemawebhooksubscriberdeliverysummary"></a>
<a id="schema_WebhookSubscriberDeliverySummary"></a>
<a id="tocSwebhooksubscriberdeliverysummary"></a>
<a id="tocswebhooksubscriberdeliverysummary"></a>

```json
{
  "deliveryId": "del-abc123",
  "eventType": "apikey.generated",
  "occurredAt": "2019-08-24T14:15:22Z",
  "status": "DELIVERED",
  "lastHttpStatus": 200,
  "lastError": "string",
  "lastAttemptAt": "2019-08-24T14:15:22Z",
  "deliveredAt": "2019-08-24T14:15:22Z"
}

```

A single delivery attempt made to a webhook subscriber.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|deliveryId|string|false|none|none|
|eventType|string¦null|false|none|none|
|occurredAt|string(date-time)¦null|false|none|none|
|status|string|false|none|none|
|lastHttpStatus|integer¦null|false|none|none|
|lastError|string¦null|false|none|none|
|lastAttemptAt|string(date-time)¦null|false|none|none|
|deliveredAt|string(date-time)¦null|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|PENDING|
|status|IN_FLIGHT|
|status|DELIVERED|
|status|FAILED|

## AppKeyMappingRequest

<a id="schemaappkeymappingrequest"></a>
<a id="schema_AppKeyMappingRequest"></a>
<a id="tocSappkeymappingrequest"></a>
<a id="tocsappkeymappingrequest"></a>

```json
{
  "keyManager": "Resident Key Manager",
  "type": "PRODUCTION",
  "consumerKey": "consumer-key-123"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|keyManager|string|true|none|none|
|type|string|false|none|none|
|consumerKey|string|true|none|The OAuth client_id, created directly in the key manager. The portal does not store or persist the client secret — it is supplied per-request when generating a token and is only seen transiently during that request.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|PRODUCTION|
|type|SANDBOX|

## ViewCreateRequest

<a id="schemaviewcreaterequest"></a>
<a id="schema_ViewCreateRequest"></a>
<a id="tocSviewcreaterequest"></a>
<a id="tocsviewcreaterequest"></a>

```json
{
  "id": "partner-apis",
  "displayName": "Partner APIs",
  "labels": [
    "partner",
    "public"
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|Desired handle for the view (unique per org), stored as-is.|
|displayName|string|false|none|Optional display name. Defaults to the handle when omitted.|
|labels|[string]|false|none|Label names to attach to the view. Optional — omit or pass an empty array to create a view with no labels, which surfaces no APIs until labels are attached later via the update endpoint.|

## ViewUpdateRequest

<a id="schemaviewupdaterequest"></a>
<a id="schema_ViewUpdateRequest"></a>
<a id="tocSviewupdaterequest"></a>
<a id="tocsviewupdaterequest"></a>

```json
{
  "id": "partner-apis",
  "displayName": "Partner and Public APIs",
  "labels": [
    "partner",
    "premium"
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|New handle for the view (unique per org). Omit to leave the handle unchanged. The view keeps its identity, so its labels, assets and API workflows follow the rename — but every portal URL embeds the handle, so links to the old one stop resolving. Returns 409 if another view already uses it.|
|displayName|string|false|none|none|
|labels|[string]|false|none|Full desired set of label names for the view. Labels present here but not currently attached are attached; labels currently attached but absent here are detached. Omit to leave labels unchanged.|

## OAuthGenerateTokenRequest

<a id="schemaoauthgeneratetokenrequest"></a>
<a id="schema_OAuthGenerateTokenRequest"></a>
<a id="tocSoauthgeneratetokenrequest"></a>
<a id="tocsoauthgeneratetokenrequest"></a>

```json
{
  "consumerSecret": "my-consumer-secret",
  "scopes": [
    "weather.read"
  ],
  "validityPeriod": 3600
}

```

OAuth access token generation payload. `consumerSecret` is required — the portal uses it to call the Authorization Server token endpoint directly.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|consumerSecret|string|true|none|Client secret for the OAuth application. Not stored by the portal — the caller must supply it on each token generation request.|
|scopes|[string]|false|none|none|
|validityPeriod|integer|false|none|none|

## ApplicationOAuthKeyResponse

<a id="schemaapplicationoauthkeyresponse"></a>
<a id="schema_ApplicationOAuthKeyResponse"></a>
<a id="tocSapplicationoauthkeyresponse"></a>
<a id="tocsapplicationoauthkeyresponse"></a>

```json
{
  "keyMappingId": "km-12345",
  "keyManager": "Resident Key Manager",
  "type": "PRODUCTION",
  "consumerKey": "consumer-key-123",
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token"
}

```

OAuth key mapping payload.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|keyMappingId|string|false|none|none|
|keyManager|string|false|none|none|
|type|string|false|none|none|
|consumerKey|string|false|none|none|
|tokenEndpoint|string(uri)|false|none|none|

## OAuthTokenResponse

<a id="schemaoauthtokenresponse"></a>
<a id="schema_OAuthTokenResponse"></a>
<a id="tocSoauthtokenresponse"></a>
<a id="tocsoauthtokenresponse"></a>

```json
{
  "accessToken": "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.example",
  "validityTime": 3600,
  "tokenScopes": [
    "weather.read"
  ]
}

```

Access token response proxied from the key manager's token endpoint. Field names are the portal's own camelCase, not the underlying OAuth2 token response's snake_case.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|accessToken|string|false|none|none|
|validityTime|integer¦null|false|none|Token lifetime in seconds, as reported by the key manager (`expires_in`).|
|tokenScopes|[string]|false|none|none|

## APIWorkflowCreateResponse

<a id="schemaapiworkflowcreateresponse"></a>
<a id="schema_APIWorkflowCreateResponse"></a>
<a id="tocSapiworkflowcreateresponse"></a>
<a id="tocsapiworkflowcreateresponse"></a>

```json
{
  "id": "workflow-12345",
  "displayName": "Weather onboarding",
  "status": "PUBLISHED"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|displayName|string|false|none|none|
|status|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|DRAFT|
|status|PUBLISHED|

## APIWorkflowResponse

<a id="schemaapiworkflowresponse"></a>
<a id="schema_APIWorkflowResponse"></a>
<a id="tocSapiworkflowresponse"></a>
<a id="tocsapiworkflowresponse"></a>

```json
{
  "id": "workflow-12345",
  "displayName": "Weather onboarding",
  "description": "string",
  "agentPrompt": "string",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "contentType": "ARAZZO",
  "apiWorkflowDefinition": "string",
  "markdownContent": "string",
  "createdAt": "May 7, 2026",
  "updatedAt": "string",
  "createdBy": "string",
  "updatedBy": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The workflow's handle (unique per org and view). Not the internal database uuid.|
|displayName|string|false|none|none|
|description|string|false|none|none|
|agentPrompt|string|false|none|none|
|status|string|false|none|none|
|agentVisibility|string|false|none|none|
|contentType|string|false|none|none|
|apiWorkflowDefinition|string¦null|false|none|none|
|markdownContent|string¦null|false|none|none|
|createdAt|string|false|none|none|
|updatedAt|string¦null|false|none|none|
|createdBy|string¦null|false|none|none|
|updatedBy|string¦null|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|DRAFT|
|status|PUBLISHED|
|agentVisibility|VISIBLE|
|agentVisibility|HIDDEN|
|contentType|ARAZZO|
|contentType|MD|

## APIWorkflowPromptResponse

<a id="schemaapiworkflowpromptresponse"></a>
<a id="schema_APIWorkflowPromptResponse"></a>
<a id="tocSapiworkflowpromptresponse"></a>
<a id="tocsapiworkflowpromptresponse"></a>

```json
{
  "agentPrompt": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|agentPrompt|string|false|none|none|

## APIWorkflowCreateRequest

<a id="schemaapiworkflowcreaterequest"></a>
<a id="schema_APIWorkflowCreateRequest"></a>
<a id="tocSapiworkflowcreaterequest"></a>
<a id="tocsapiworkflowcreaterequest"></a>

```json
{
  "displayName": "Weather onboarding",
  "id": "weather-onboarding",
  "description": "Guides users through the Weather API onboarding workflow.",
  "agentPrompt": "Follow this workflow to onboard a Weather API user.",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "contentType": "ARAZZO",
  "apiWorkflowDefinition": {},
  "markdownContent": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|none|
|id|string|false|none|Desired handle for the workflow (unique per org and view), stored as-is.|
|description|string|true|none|none|
|agentPrompt|string|false|none|none|
|status|string|false|none|none|
|agentVisibility|string|false|none|none|
|contentType|string|false|none|none|
|apiWorkflowDefinition|any|false|none|JSON/YAML Arazzo content when `contentType` is `ARAZZO`.|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|object|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|string|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|markdownContent|string|false|none|Markdown content when `contentType` is `MD`.|

##### Enumerated Values

|Property|Value|
|---|---|
|status|DRAFT|
|status|PUBLISHED|
|agentVisibility|VISIBLE|
|agentVisibility|HIDDEN|
|contentType|ARAZZO|
|contentType|MD|

## APIWorkflowUpdateRequest

<a id="schemaapiworkflowupdaterequest"></a>
<a id="schema_APIWorkflowUpdateRequest"></a>
<a id="tocSapiworkflowupdaterequest"></a>
<a id="tocsapiworkflowupdaterequest"></a>

```json
{
  "displayName": "Weather onboarding v2",
  "id": "weather-onboarding-v2",
  "description": "Updated Weather API onboarding workflow.",
  "agentPrompt": "string",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "contentType": "ARAZZO",
  "apiWorkflowDefinition": {},
  "markdownContent": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|false|none|none|
|id|string|false|none|Desired handle for the workflow (unique per org and view), stored as-is.|
|description|string|false|none|none|
|agentPrompt|string|false|none|none|
|status|string|false|none|none|
|agentVisibility|string|false|none|none|
|contentType|string|false|none|none|
|apiWorkflowDefinition|any|false|none|none|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|object|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|string|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|markdownContent|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|DRAFT|
|status|PUBLISHED|
|agentVisibility|VISIBLE|
|agentVisibility|HIDDEN|
|contentType|ARAZZO|
|contentType|MD|

## APIWorkflowPromptRequest

<a id="schemaapiworkflowpromptrequest"></a>
<a id="schema_APIWorkflowPromptRequest"></a>
<a id="tocSapiworkflowpromptrequest"></a>
<a id="tocsapiworkflowpromptrequest"></a>

```json
{
  "displayName": "Weather onboarding",
  "description": "Guides users through the Weather API onboarding workflow.",
  "apis": [
    {}
  ],
  "orgHandle": "acme",
  "viewName": "default",
  "id": "weather-onboarding"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|none|
|description|string|true|none|none|
|apis|[object]|false|none|none|
|orgHandle|string|false|none|none|
|viewName|string|false|none|none|
|id|string|false|none|The workflow's (would-be) handle, used only to build the workflow detail URL referenced in the generated prompt.|

## WebhookEventDelivery

<a id="schemawebhookeventdelivery"></a>
<a id="schema_WebhookEventDelivery"></a>
<a id="tocSwebhookeventdelivery"></a>
<a id="tocswebhookeventdelivery"></a>

```json
{
  "deliveryId": "del-abc123",
  "subscriberId": "sub-xyz789",
  "targetUrl": "https://example.com/webhook",
  "status": "DELIVERED",
  "lastHttpStatus": 200,
  "lastError": "string",
  "lastAttemptAt": "2019-08-24T14:15:22Z",
  "deliveredAt": "2019-08-24T14:15:22Z"
}

```

A single webhook delivery attempt.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|deliveryId|string|false|none|none|
|subscriberId|string|false|none|none|
|targetUrl|string¦null|false|none|none|
|status|string|false|none|none|
|lastHttpStatus|integer¦null|false|none|none|
|lastError|string¦null|false|none|none|
|lastAttemptAt|string(date-time)¦null|false|none|none|
|deliveredAt|string(date-time)¦null|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|PENDING|
|status|IN_FLIGHT|
|status|DELIVERED|
|status|FAILED|

## WebhookEvent

<a id="schemawebhookevent"></a>
<a id="schema_WebhookEvent"></a>
<a id="tocSwebhookevent"></a>
<a id="tocswebhookevent"></a>

```json
{
  "eventId": "evt-abc123",
  "eventType": "apikey.generated",
  "orgId": "org-default",
  "aggregateType": "apikey",
  "aggregateId": "key-12345",
  "status": "ALL_DELIVERED",
  "occurredAt": "2019-08-24T14:15:22Z",
  "deliveries": [
    {
      "deliveryId": "del-abc123",
      "subscriberId": "sub-xyz789",
      "targetUrl": "https://example.com/webhook",
      "status": "DELIVERED",
      "lastHttpStatus": 200,
      "lastError": "string",
      "lastAttemptAt": "2019-08-24T14:15:22Z",
      "deliveredAt": "2019-08-24T14:15:22Z"
    }
  ]
}

```

A webhook event with its delivery rows.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|eventId|string|false|none|none|
|eventType|string|false|none|none|
|orgId|string|false|none|none|
|aggregateType|string|false|none|none|
|aggregateId|string|false|none|none|
|status|string|false|none|none|
|occurredAt|string(date-time)|false|none|none|
|deliveries|[[WebhookEventDelivery](#schemawebhookeventdelivery)]|false|none|[A single webhook delivery attempt.]|

##### Enumerated Values

|Property|Value|
|---|---|
|status|PENDING|
|status|DISPATCHED|
|status|ALL_DELIVERED|
|status|FAILED|

## KeyManagerMetadataResponseSchema

<a id="schemakeymanagermetadataresponseschema"></a>
<a id="schema_KeyManagerMetadataResponseSchema"></a>
<a id="tocSkeymanagermetadataresponseschema"></a>
<a id="tocskeymanagermetadataresponseschema"></a>

```json
{
  "id": "asgardeo-prod",
  "displayName": "Asgardeo",
  "keyType": "SANDBOX",
  "type": "asgardeo",
  "keyCreation": "register",
  "description": "Asgardeo organization for myorg.",
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
  "properties": [
    {
      "name": "redirect_uris",
      "label": "Callback URLs",
      "description": "Where the key manager sends the user after login.",
      "type": "string_list",
      "options": [
        {
          "value": "authorization_code",
          "label": "Authorization code"
        }
      ],
      "required": true,
      "requiredWhen": {
        "property": "grant_types",
        "anyOf": [
          "authorization_code"
        ]
      }
    }
  ]
}

```

One key manager available for OAuth2 key generation, and the properties it accepts. Carries no key manager credentials — this view is reachable by any caller who may generate a key.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The key manager's handle, sent back as `keyManagerId` when generating a key. Distinct from `displayName` so the label can change without breaking callers.|
|displayName|string|false|none|Display name for the key manager selector.|
|keyType|string|false|none|The environment a key created on this key manager will belong to. Present here because this is the listing a developer picks from.|
|type|string|false|none|The backend driver handling this key manager. Several key managers may share a type — two Asgardeo organizations, for instance.|
|keyCreation|string|false|none|What creating a key on this key manager does. `register` means the portal creates the application and returns credentials the developer has not seen before; `provide` means the application already exists and the developer supplies its client id, with no secret issued. Prefer this over branching on `type`, which is a driver identifier rather than a statement about behaviour.|
|description|string|false|none|One-line explanation shown under the display name.|
|tokenEndpoint|string(uri)|false|none|The key manager's OAuth2 token endpoint, where a client exchanges the issued `consumerKey` and `consumerSecret` for an access token. Show it alongside the credentials; they are unusable without it.|
|authorizeEndpoint|string(uri)|false|none|The key manager's OAuth2 authorization endpoint, where the user is sent to log in and consent. Present only for key managers offering an interactive grant; omitted for one that issues `client_credentials` tokens alone.|
|properties|[[KeyManagerPropertyDescriptor](#schemakeymanagerpropertydescriptor)]|false|none|Every property this key manager accepts, in render order — RFC 7591 client metadata and key-manager-specific properties in one list. A property absent here is not accepted by this key manager.|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|
|keyCreation|register|
|keyCreation|provide|

## OAuth2KeyTokenRequest

<a id="schemaoauth2keytokenrequest"></a>
<a id="schema_OAuth2KeyTokenRequest"></a>
<a id="tocSoauth2keytokenrequest"></a>
<a id="tocsoauth2keytokenrequest"></a>

```json
{
  "consumerSecret": "pa$$word",
  "scopes": [
    "read"
  ],
  "resources": [
    "https://api.example.com/orders"
  ],
  "validityPeriod": 3600
}

```

What the key manager needs in order to issue a token for this key.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|consumerSecret|string(password)|true|none|The secret issued alongside this key's consumer key. Required every time: the portal never stores it, so there is nothing for it to remember.|
|scopes|[string]|false|none|Scopes to request. Omit to let the key manager decide what this client is entitled to; a scope the client may not have is the key manager's to refuse.|
|resources|[string]|false|none|RFC 8707 resource indicators — the APIs this token is for, each given as the API's canonical URI. An authorization server that supports them SHOULD restrict the issued token's audience accordingly, so a resource server checking `aud` refuses a token minted for something else. That is a request, not a guarantee: a server without RFC 8707 support may ignore the parameter or reject the request outright, and RFC 8707 leaves the restriction at SHOULD even where it is supported. Confirm the issued token's audience before relying on it. Each entry must be an absolute URI with no fragment — a host is not required, so an abstract identifier such as `urn:example:orders` is valid; `400` otherwise.|
|validityPeriod|integer(int32)|false|none|Requested lifetime in seconds. A hint only — the key manager sets the real lifetime and may ignore this entirely, which is why the response carries the value that actually applies.|

## OAuth2KeyTokenResponse

<a id="schemaoauth2keytokenresponse"></a>
<a id="schema_OAuth2KeyTokenResponse"></a>
<a id="tocSoauth2keytokenresponse"></a>
<a id="tocsoauth2keytokenresponse"></a>

```json
{
  "accessToken": "string",
  "tokenType": "Bearer",
  "validityTime": 3600,
  "tokenScopes": [
    "string"
  ]
}

```

The token the key manager issued. `validityTime` and `tokenScopes` are what the key manager actually granted, which may differ from what was asked for.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|accessToken|string|false|none|The access token. A live credential — handle it as one.|
|tokenType|string|false|none|none|
|validityTime|integer(int32)|false|none|Lifetime in seconds, as granted by the key manager.|
|tokenScopes|[string]|false|none|Scopes actually granted, which may be narrower than those requested.|

## KeyManagerProvisioningRequest

<a id="schemakeymanagerprovisioningrequest"></a>
<a id="schema_KeyManagerProvisioningRequest"></a>
<a id="tocSkeymanagerprovisioningrequest"></a>
<a id="tocskeymanagerprovisioningrequest"></a>

```json
{
  "type": "thunderid",
  "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register",
  "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
  "supportedGrantTypes": [
    "client_credentials"
  ],
  "auth": {
    "method": "client_credentials",
    "clientId": "portal-provisioning-app",
    "clientSecret": "pa$$word",
    "username": "string",
    "password": "pa$$word",
    "scopes": [
      "internal_client_management"
    ],
    "resource": "string",
    "headerName": "Authorization",
    "scheme": "Bearer",
    "apiKey": "00aBcDeFgHiJkLmNoPqRsTuVwXyZ"
  }
}

```

What the portal needs in order to register OAuth applications on this key manager itself, over Dynamic Client Registration (RFC 7591). Supply it and `POST /oauth2-keys` can create clients here; omit it and the key manager is still valid — it just holds a token endpoint, and applications must be created directly in the key manager as before.

Not accepted for a key manager declared in the portal configuration: those carry their own equivalent in the deployed TOML, and are read-only through this API.

The TLS and address-range escapes available in configuration (`insecure_skip_verify`, `allow_private_endpoints`, `allow_http_endpoints`) are deliberately absent here. They relax the outbound address guard, and an endpoint set through an authenticated API is precisely the case that guard exists for — so a key manager configured this way must use `https` and a public address, unless the deployment's own `[api_portal.key_manager_provisioning]` settings say otherwise.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|true|none|Which built-in driver handles this key manager. The accepted values are the drivers shipped in this build; an unknown one is rejected with `400` listing what is available.|
|registrationEndpoint|string(uri)|true|none|RFC 7591 client registration endpoint.|
|authorizeEndpoint|string(uri)|false|none|OAuth2 authorization endpoint, where the user is sent to log in and consent. Omit it for a key manager offering only non-interactive grants.|
|supportedGrantTypes|[string]|false|none|Restricts which of this key manager's grant types a portal user may choose when creating a key. Omitted or empty means no restriction — whatever the driver offers.<br><br>This is an administrator's policy, not a statement of capability: the key manager may well support more. It narrows the options `GET /key-managers/metadata` returns **and** is enforced on `POST`/`PUT /oauth2-keys`, since a dropdown narrowed in the browser would not restrain a request sent by hand. A value the driver does not declare is rejected with `400`, listing the ones it does.|
|auth|[KeyManagerProvisioningAuth](#schemakeymanagerprovisioningauth)|true|none|How the portal authenticates ITSELF to this key manager when registering a client. This is the portal's own provisioning credential, not an end user's, and it is never returned by any response.|

## KeyManagerProvisioningAuth

<a id="schemakeymanagerprovisioningauth"></a>
<a id="schema_KeyManagerProvisioningAuth"></a>
<a id="tocSkeymanagerprovisioningauth"></a>
<a id="tocskeymanagerprovisioningauth"></a>

```json
{
  "method": "client_credentials",
  "clientId": "portal-provisioning-app",
  "clientSecret": "pa$$word",
  "username": "string",
  "password": "pa$$word",
  "scopes": [
    "internal_client_management"
  ],
  "resource": "string",
  "headerName": "Authorization",
  "scheme": "Bearer",
  "apiKey": "00aBcDeFgHiJkLmNoPqRsTuVwXyZ"
}

```

How the portal authenticates ITSELF to this key manager when registering a client. This is the portal's own provisioning credential, not an end user's, and it is never returned by any response.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|method|string|true|none|`client_credentials` mints a token from the key manager's token endpoint; `basic` sends a static Authorization header; `api_key` sends a fixed, long-lived key in a named header. Mutual TLS is available in configuration only — it needs certificate files on the server, which is not something an API caller can supply.|
|clientId|string|false|none|Required for `client_credentials`.|
|clientSecret|string(password)|false|none|Required for `client_credentials` on create. Write-only: it is encrypted at rest and never returned. On update, omit it to keep the stored one — an empty value means "unchanged", not "clear it".|
|username|string|false|none|Required for `basic`.|
|password|string(password)|false|none|Required for `basic` on create. Write-only, encrypted at rest, never returned; omit on update to keep the stored one.|
|scopes|[string]|false|none|Scopes requested when minting the provisioning token. `client_credentials` only.|
|resource|string|false|none|RFC 8707 resource indicator, sent with the token request. Some key managers will not issue a token their registration endpoint accepts without it.|
|headerName|string|false|none|Which header the key travels in, for `api_key`. Defaults to `Authorization`. Must be a single HTTP header name; `Host`, `Content-Length`, `Transfer-Encoding` and `Connection` are refused, because they decide where a request goes rather than who is making it.|
|scheme|string|false|none|The word before the key in that header, for `api_key` — `Bearer` for a static bearer token, or whatever scheme the key manager expects. Omit it for a bare key such as `X-API-Key: <key>`. Held apart from the key so it is not encrypted with it, and so rotating the key does not mean retyping the scheme.|
|apiKey|string(password)|false|none|Required for `api_key` on create. Write-only: encrypted at rest and never returned. On update, omit it to keep the stored one. Unlike a minted token this one does not expire on its own, so revoking it is an action taken at the key manager.|

##### Enumerated Values

|Property|Value|
|---|---|
|method|client_credentials|
|method|basic|
|method|api_key|

## KeyManagerProvisioningResponse

<a id="schemakeymanagerprovisioningresponse"></a>
<a id="schema_KeyManagerProvisioningResponse"></a>
<a id="tocSkeymanagerprovisioningresponse"></a>
<a id="tocskeymanagerprovisioningresponse"></a>

```json
{
  "type": "thunderid",
  "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register",
  "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
  "supportedGrantTypes": [
    "client_credentials"
  ],
  "authMethod": "client_credentials",
  "headerName": "Authorization",
  "scheme": "Bearer",
  "clientId": "portal-provisioning-app",
  "username": "string",
  "scopes": [
    "string"
  ],
  "resource": "string",
  "hasClientSecret": true,
  "hasPassword": false,
  "hasApiKey": false
}

```

The stored provisioning configuration, with every credential omitted. `hasClientSecret`, `hasPassword` and `hasApiKey` report whether one is held, which is what a form needs in order to offer "leave blank to keep the current value" without ever receiving the value itself. Only the one matching `authMethod` can be true.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|false|none|none|
|registrationEndpoint|string(uri)|false|none|none|
|authorizeEndpoint|string(uri)|false|none|none|
|supportedGrantTypes|[string]|false|none|The configured restriction, when one is set. Omitted entirely when there is none — an empty array would read as "no grant type is permitted".|
|authMethod|string|false|none|none|
|headerName|string|false|none|none|
|scheme|string|false|none|none|
|clientId|string|false|none|none|
|username|string|false|none|none|
|scopes|[string]|false|none|none|
|resource|string|false|none|none|
|hasClientSecret|boolean|false|none|none|
|hasPassword|boolean|false|none|none|
|hasApiKey|boolean|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|authMethod|client_credentials|
|authMethod|basic|
|authMethod|api_key|

## KeyManagerPropertyDescriptor

<a id="schemakeymanagerpropertydescriptor"></a>
<a id="schema_KeyManagerPropertyDescriptor"></a>
<a id="tocSkeymanagerpropertydescriptor"></a>
<a id="tocskeymanagerpropertydescriptor"></a>

```json
{
  "name": "redirect_uris",
  "label": "Callback URLs",
  "description": "Where the key manager sends the user after login.",
  "type": "string_list",
  "options": [
    {
      "value": "authorization_code",
      "label": "Authorization code"
    }
  ],
  "required": true,
  "requiredWhen": {
    "property": "grant_types",
    "anyOf": [
      "authorization_code"
    ]
  }
}

```

Everything needed to render and submit one key generation input. `name` is the key the value is sent under in `OAuth2KeyRequest.properties`; `label` is only ever displayed.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Key the value is sent under in the request's `properties` object. For RFC 7591 client metadata this is the specification's own member name, so it stays snake_case rather than being camelCased.|
|label|string|true|none|Field label shown to the user.|
|description|string|false|none|Explanatory text shown under the input.|
|type|string|true|none|Input widget to render, and the JSON type of the submitted value:<br><br>* `string`, `textarea`, `uri`, `email` — string<br>* `number` — number<br>* `boolean` — boolean<br>* `select` — string, one of `options[].value`<br>* `multiselect` — array of strings drawn from `options[].value`<br>* `string_list` — array of free-text strings|
|options|[[KeyManagerPropertyOption](#schemakeymanagerpropertyoption)]|false|none|Allowed values. Present for `select` and `multiselect`, omitted otherwise.|
|required|boolean|true|none|Whether the property must always be supplied. A property whose necessity depends on another choice carries `false` here and a `requiredWhen` rule instead. Enforced on submission as well — this is a rendering hint, not the validation boundary.|
|requiredWhen|object|false|none|Conditional requirement: this property must be supplied only when another property's submitted value includes one of `anyOf`. `redirect_uris` is the standard case — RFC 7591 requires it only for a client using a redirect-based grant, so demanding it from a `client_credentials` client would be wrong.<br><br>Present only when `required` is `false`. A renderer that does not understand this field treats the property as optional, which is the safe reading: the key manager remains the authority and rejects a registration that genuinely needed it.|
|» property|string|true|none|Name of the deciding property, from this same `properties` list.|
|» anyOf|[string]|true|none|Values of that property which make this one required. Compared against the submitted value — a single string for `select`, an array for `multiselect` — and satisfied when any one matches.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|string|
|type|textarea|
|type|uri|
|type|email|
|type|number|
|type|boolean|
|type|select|
|type|multiselect|
|type|string_list|

## KeyManagerPropertyOption

<a id="schemakeymanagerpropertyoption"></a>
<a id="schema_KeyManagerPropertyOption"></a>
<a id="tocSkeymanagerpropertyoption"></a>
<a id="tocskeymanagerpropertyoption"></a>

```json
{
  "value": "authorization_code",
  "label": "Authorization code"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|value|string|true|none|Value submitted in the request.|
|label|string|true|none|Text shown to the user.|

## OAuth2KeyProperties

<a id="schemaoauth2keyproperties"></a>
<a id="schema_OAuth2KeyProperties"></a>
<a id="tocSoauth2keyproperties"></a>
<a id="tocsoauth2keyproperties"></a>

```json
{
  "client_name": "Partner Portal",
  "redirect_uris": [
    "https://portal.example.com/callback"
  ],
  "grant_types": [
    "authorization_code",
    "refresh_token"
  ],
  "response_types": [
    "code"
  ],
  "scope": [
    "openid",
    "profile"
  ],
  "token_endpoint_auth_method": "client_secret_basic",
  "application_type": "web",
  "contacts": [
    "platform-team@example.com"
  ],
  "client_uri": "http://example.com",
  "logo_uri": "http://example.com",
  "tos_uri": "http://example.com",
  "policy_uri": "http://example.com",
  "jwks_uri": "http://example.com",
  "software_id": "27caa3f5-790d-4c74-b6eb-c82815d170bb",
  "software_version": "2.4.1"
}

```

An OAuth2 key's client metadata, keyed by property name.

These names are deliberately snake_case, unlike every other field in this API: they are RFC 7591 wire member names passed through to the key manager verbatim, and they are the same strings `GET /key-managers/metadata` returns in `properties[].name`. Camel-casing them here would break that correspondence.

The RFC 7591 members are declared below and validated by this schema. Key-manager-specific properties are not declared — their names differ per key manager — so they are accepted here and validated on submission against the target key manager's own descriptors. A name that key manager does not declare is rejected with `400`.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|client_name|string|false|none|Human-readable name shown to end users on the consent screen.|
|redirect_uris|[string]|false|none|Absolute redirection URIs. Required when `grant_types` contains `authorization_code` or `implicit`. Must not contain a fragment.|
|grant_types|[string]|false|none|OAuth2 grant types the application may use.|
|response_types|[string]|false|none|Authorization endpoint response types. Must be consistent with `grant_types` — `code` pairs with `authorization_code`.|
|scope|[string]|false|none|Scopes the application may request. Sent as an array here; it is joined into the space-delimited string RFC 7591 requires when the key manager is called.|
|token_endpoint_auth_method|string|false|none|How the application authenticates at the token endpoint. `none` marks a public client: no secret is issued and `consumerSecret` stays empty.|
|application_type|string|false|none|Client profile. Constrains which redirect URI schemes the key manager allows.|
|contacts|[string]|false|none|Email addresses of the people responsible for the application.|
|client_uri|string(uri)|false|none|Home page of the application.|
|logo_uri|string(uri)|false|none|Logo displayed on the consent screen.|
|tos_uri|string(uri)|false|none|Terms of service page shown on the consent screen.|
|policy_uri|string(uri)|false|none|Privacy policy page shown on the consent screen.|
|jwks_uri|string(uri)|false|none|URL of the application's JSON Web Key Set. Required when `token_endpoint_auth_method` is `private_key_jwt`.|
|software_id|string(uuid)|false|none|Stable identifier for the software this application runs, constant across deployments and registrations.|
|software_version|string|false|none|Version of the software identified by `software_id`.|

##### Enumerated Values

|Property|Value|
|---|---|
|token_endpoint_auth_method|client_secret_basic|
|token_endpoint_auth_method|client_secret_post|
|token_endpoint_auth_method|client_secret_jwt|
|token_endpoint_auth_method|private_key_jwt|
|token_endpoint_auth_method|none|
|application_type|web|
|application_type|native|

## OAuth2KeyRequest

<a id="schemaoauth2keyrequest"></a>
<a id="schema_OAuth2KeyRequest"></a>
<a id="tocSoauth2keyrequest"></a>
<a id="tocsoauth2keyrequest"></a>

```json
{
  "keyManagerId": "asgardeo-prod",
  "properties": {
    "client_name": "Partner Portal",
    "redirect_uris": [
      "https://portal.example.com/callback"
    ],
    "grant_types": [
      "authorization_code",
      "refresh_token"
    ],
    "response_types": [
      "code"
    ],
    "scope": [
      "openid",
      "profile"
    ],
    "token_endpoint_auth_method": "client_secret_basic",
    "application_type": "web",
    "contacts": [
      "platform-team@example.com"
    ],
    "client_uri": "http://example.com",
    "logo_uri": "http://example.com",
    "tos_uri": "http://example.com",
    "policy_uri": "http://example.com",
    "jwks_uri": "http://example.com",
    "software_id": "27caa3f5-790d-4c74-b6eb-c82815d170bb",
    "software_version": "2.4.1"
  }
}

```

OAuth2 key generation payload.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|keyManagerId|string|true|none|Handle of the key manager to register the OAuth2 application on, as returned by `GET /key-managers/metadata`.|
|properties|[OAuth2KeyProperties](#schemaoauth2keyproperties)|true|none|An OAuth2 key's client metadata, keyed by property name.<br><br>These names are deliberately snake_case, unlike every other field in this API: they are RFC 7591 wire member names passed through to the key manager verbatim, and they are the same strings `GET /key-managers/metadata` returns in `properties[].name`. Camel-casing them here would break that correspondence.<br><br>The RFC 7591 members are declared below and validated by this schema. Key-manager-specific properties are not declared — their names differ per key manager — so they are accepted here and validated on submission against the target key manager's own descriptors. A name that key manager does not declare is rejected with `400`.|

## OAuth2KeyUpdateRequest

<a id="schemaoauth2keyupdaterequest"></a>
<a id="schema_OAuth2KeyUpdateRequest"></a>
<a id="tocSoauth2keyupdaterequest"></a>
<a id="tocsoauth2keyupdaterequest"></a>

```json
{
  "properties": {
    "client_name": "Partner Portal",
    "redirect_uris": [
      "https://portal.example.com/callback"
    ],
    "grant_types": [
      "authorization_code",
      "refresh_token"
    ],
    "response_types": [
      "code"
    ],
    "scope": [
      "openid",
      "profile"
    ],
    "token_endpoint_auth_method": "client_secret_basic",
    "application_type": "web",
    "contacts": [
      "platform-team@example.com"
    ],
    "client_uri": "http://example.com",
    "logo_uri": "http://example.com",
    "tos_uri": "http://example.com",
    "policy_uri": "http://example.com",
    "jwks_uri": "http://example.com",
    "software_id": "27caa3f5-790d-4c74-b6eb-c82815d170bb",
    "software_version": "2.4.1"
  }
}

```

Full replacement of an OAuth2 key's client metadata. `keyManagerId` is immutable and is not accepted here.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|properties|[OAuth2KeyProperties](#schemaoauth2keyproperties)|true|none|An OAuth2 key's client metadata, keyed by property name.<br><br>These names are deliberately snake_case, unlike every other field in this API: they are RFC 7591 wire member names passed through to the key manager verbatim, and they are the same strings `GET /key-managers/metadata` returns in `properties[].name`. Camel-casing them here would break that correspondence.<br><br>The RFC 7591 members are declared below and validated by this schema. Key-manager-specific properties are not declared — their names differ per key manager — so they are accepted here and validated on submission against the target key manager's own descriptors. A name that key manager does not declare is rejected with `400`.|

## OAuth2KeyAssociateRequest

<a id="schemaoauth2keyassociaterequest"></a>
<a id="schema_OAuth2KeyAssociateRequest"></a>
<a id="tocSoauth2keyassociaterequest"></a>
<a id="tocsoauth2keyassociaterequest"></a>

```json
{
  "applicationId": "my-weather-app"
}

```

Identifies the application an OAuth2 key should be associated with.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|applicationId|string|true|none|The application's handle (unique per org). Not the internal database uuid.|

## OAuth2KeyApplication

<a id="schemaoauth2keyapplication"></a>
<a id="schema_OAuth2KeyApplication"></a>
<a id="tocSoauth2keyapplication"></a>
<a id="tocsoauth2keyapplication"></a>

```json
{
  "id": "my-weather-app",
  "displayName": "Weather App"
}

```

The application an OAuth2 key is associated with. A key belongs to at most one application; an application holds at most one key per key type — one PRODUCTION and one SANDBOX.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|The application's handle (unique per org). Not the internal database uuid.|
|displayName|string|false|none|none|

## OAuth2KeyApplicationResponseSchema

<a id="schemaoauth2keyapplicationresponseschema"></a>
<a id="schema_OAuth2KeyApplicationResponseSchema"></a>
<a id="tocSoauth2keyapplicationresponseschema"></a>
<a id="tocsoauth2keyapplicationresponseschema"></a>

```json
{
  "application": {
    "id": "my-weather-app",
    "displayName": "Weather App"
  }
}

```

An OAuth2 key's application association.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|application|[OAuth2KeyApplication](#schemaoauth2keyapplication)|false|none|The application an OAuth2 key is associated with. A key belongs to at most one application; an application holds at most one key per key type — one PRODUCTION and one SANDBOX.|

## OAuth2KeyResponseSchema

<a id="schemaoauth2keyresponseschema"></a>
<a id="schema_OAuth2KeyResponseSchema"></a>
<a id="tocSoauth2keyresponseschema"></a>
<a id="tocsoauth2keyresponseschema"></a>

```json
{
  "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
  "name": "Mobile checkout",
  "keyManagerId": "asgardeo-prod",
  "keyType": "SANDBOX",
  "keyManagerName": "Asgardeo",
  "consumerKey": "s6BhdRkqt3",
  "consumerSecret": "",
  "application": {
    "id": "my-weather-app",
    "displayName": "Weather App"
  },
  "properties": {
    "client_name": "Partner Portal",
    "redirect_uris": [
      "https://portal.example.com/callback"
    ],
    "grant_types": [
      "authorization_code",
      "refresh_token"
    ],
    "response_types": [
      "code"
    ],
    "scope": [
      "openid",
      "profile"
    ],
    "token_endpoint_auth_method": "client_secret_basic",
    "application_type": "web",
    "contacts": [
      "platform-team@example.com"
    ],
    "client_uri": "http://example.com",
    "logo_uri": "http://example.com",
    "tos_uri": "http://example.com",
    "policy_uri": "http://example.com",
    "jwks_uri": "http://example.com",
    "software_id": "27caa3f5-790d-4c74-b6eb-c82815d170bb",
    "software_version": "2.4.1"
  },
  "createdBy": "alice@example.com",
  "updatedBy": "alice@example.com",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

An OAuth2 application registered on a key manager through this API.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|keyId|string|false|none|The OAuth2 key's handle (unique per org). Not the internal database uuid.|
|name|string|false|none|What the developer called this key when creating it, taken from the `client_name` property. Empty when the driver did not collect one — clients should fall back to the consumer key.|
|keyManagerId|string|false|none|Handle of the key manager that issued the credentials.|
|keyType|string|false|none|The environment this key belongs to, stamped from its key manager when it was created. A historical fact about the credential: it does not change, and is not re-read from the key manager.|
|keyManagerName|string|false|none|Display name of that key manager.|
|consumerKey|string|false|none|The OAuth2 client id the key manager issued.|
|consumerSecret|string|false|none|The OAuth2 client secret. Populated on the create response only; an empty string everywhere else, because the key manager does not hand it back.<br><br>Empty together with `token_endpoint_auth_method: none` means the key is a public client and never had a secret. Empty with any other auth method means a secret exists but cannot be read back.|
|application|[OAuth2KeyApplication](#schemaoauth2keyapplication)|false|none|The application this key is associated with. Omitted when the key is not associated with one.|
|properties|[OAuth2KeyProperties](#schemaoauth2keyproperties)|false|none|An OAuth2 key's client metadata, keyed by property name.<br><br>These names are deliberately snake_case, unlike every other field in this API: they are RFC 7591 wire member names passed through to the key manager verbatim, and they are the same strings `GET /key-managers/metadata` returns in `properties[].name`. Camel-casing them here would break that correspondence.<br><br>The RFC 7591 members are declared below and validated by this schema. Key-manager-specific properties are not declared — their names differ per key manager — so they are accepted here and validated on submission against the target key manager's own descriptors. A name that key manager does not declare is rejected with `400`.|
|createdBy|string|false|none|Identity of the user who created this key, or `deleted_user` if that user's IDP reference no longer exists.|
|updatedBy|string|false|none|Identity of the user who last updated this key, or `deleted_user` if that user's IDP reference no longer exists.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|

## OAuth2KeyListItemResponseSchema

<a id="schemaoauth2keylistitemresponseschema"></a>
<a id="schema_OAuth2KeyListItemResponseSchema"></a>
<a id="tocSoauth2keylistitemresponseschema"></a>
<a id="tocsoauth2keylistitemresponseschema"></a>

```json
{
  "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
  "name": "Mobile checkout",
  "keyManagerId": "asgardeo-prod",
  "keyType": "SANDBOX",
  "keyManagerName": "Asgardeo",
  "consumerKey": "s6BhdRkqt3",
  "consumerSecret": "",
  "application": {
    "id": "my-weather-app",
    "displayName": "Weather App"
  },
  "createdBy": "alice@example.com",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

Summary of one OAuth2 key. Use `GET /oauth2-keys/{keyId}` for a key's full property set.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|keyId|string|false|none|Opaque handle to pass to the detail, update, delete and association operations.|
|name|string|false|none|What the developer called this key when creating it, taken from the `client_name` property. Empty when the driver did not collect one — clients should fall back to the consumer key.|
|keyManagerId|string|false|none|none|
|keyType|string|false|none|The environment this key belongs to, stamped from its key manager when it was created. A historical fact about the credential: it does not change, and is not re-read from the key manager.|
|keyManagerName|string|false|none|none|
|consumerKey|string|false|none|none|
|consumerSecret|string|false|none|Always an empty string on list items. See `OAuth2KeyResponseSchema.consumerSecret` for how to tell a public client from a secret that cannot be read back.|
|application|[OAuth2KeyApplication](#schemaoauth2keyapplication)|false|none|The application this key is associated with. Omitted when the key is not associated with one.|
|createdBy|string|false|none|Identity of the user who created this key, or `deleted_user` if that user's IDP reference no longer exists.|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|keyType|PRODUCTION|
|keyType|SANDBOX|
