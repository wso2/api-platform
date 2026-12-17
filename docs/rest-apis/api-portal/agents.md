<h1 id="wso2-api-portal-and-mcp-hub-agents">Agents</h1>

## The flat JSON form

The `metadata` JSON string of `POST /agents` and `PUT /agents/{agentId}` is the flat form, as for
`/mcp-servers`. It maps onto the `kind: Agent` document like this:

|Flat field|Document field|
|---|---|
|`id`|`metadata.name`|
|`name`|`spec.displayName`|
|`version`, `description`, `status`, `agentVisibility`, `labels`, `tags`|the `spec` field of the same name|
|`referenceId` (or `refId`)|`spec.referenceId`|
|`owners`|`spec.businessInformation`|
|`subscriptionPlans` (`{ "id" }` objects, as for MCP servers)|`spec.subscriptionPlans`|
|`agent.types`, `agent.interfaces`, `agent.skills`, `agent.models`, `agent.provider`, `agent.agentId`|the `spec` field of the same name|
|`agent.annotations`|`metadata.annotations`|

As for MCP servers:

- Unknown top-level fields and read-only response fields (`type`, `title`, `remotes`, `apiImageMetadata`,
  `endPoints`, audit fields, `dataSource`) are ignored, and `refId` is read as `referenceId`, so a
  `GET /agents/{agentId}` response can be sent back as is. A `type` other than `Agent` is rejected.
- `id` is optional. On create the handle is made from `name` and `version`; on update it is the agent's.
- `docsToRemove` and `removeThumbnail` may be sent in the JSON.
- Without `subscriptionPlans`, an update keeps the agent's plans.

For agents, `docsToRemove` and `removeThumbnail` may also be sent as their own form fields.

An unknown field under `agent` is rejected, and so is `kind`: the `kind: Agent` document is uploaded as a
file or in a ZIP, not sent as a JSON string. A name, version, description or provider that the Agent Card
filled and that is sent back unchanged stays filled from the card; when the update also sends a new Agent
Card, a name, version or description sent with it is kept. Both forms are checked by the same rules. Errors in the flat form name the fields as they were sent (`id`, `name`, `owners`, `agent.types`).

## Create an agent

<a id="opIdcreateAgent"></a>

`POST /agents`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/agents \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: multipart/form-data' \
  -H 'Accept: application/json' \
  -F 'artifact=string' \
  -F 'metadata={"id":"invoice-agent","name":"Invoice agent","version":"1.0.0","description":"Sorts invoices.","agentVisibility":"VISIBLE","status":"PUBLISHED","tags":["finance"], "labels":["default"],"subscriptionPlans":[{"id":"Gold"}],"agent":{"types":["API"], "interfaces":[{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.com/invoice"}}]}}' \
  -F 'a2aDefinition=string' \
  -F 'restDefinition=string' \
  -F 'eventDefinition=string' \
  -F 'localDefinition=string' \
  -F 'docs=string' \
  -F 'docsToRemove=string' \
  -F 'thumbnail=string' \
  -F 'removeThumbnail=true'

```

Creates an agent from a `metadata` JSON string in the flat form `/mcp-servers` takes, with the agent fields under `agent`, or from a `kind: Agent` document (apiVersion `api-portal.api-platform.wso2.com/v1alpha1`) uploaded as a `metadata` file (`agent.yaml`) or in an `artifact` ZIP. An agent has at most one interface per type (A2A, REST, EVENT). Definition files are uploaded beside the document, one field per kind (see the request body): an Agent Card for A2A, an OpenAPI document for REST, an AsyncAPI 2/3 document for EVENT (required there), and for LOCAL a Markdown file that says how to run it yourself (required there). Unknown fields are rejected and every problem is listed in `errors`, naming the field. As for APIs and MCP servers, `spec.subscriptionPlans` names the plans the agent is offered with (allowed only when `spec.types` includes API). Responds with the same shape as MCP servers, plus an `agent` object. Answers 404 when agents are not enabled on the portal, once the request has passed the usual checks (sign-in, scopes, request shape), which fail first with 401, 403 or 400.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:create`, `dp:agent:manage`

</aside>

<h3 id="create-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|Agent upload, in exactly one form: a `metadata` JSON string (the flat form); a `metadata` file holding the `kind: Agent` document (`agent.yaml`, `agent.yml`, `metadata.yaml`, `metadata.json`); or an `artifact` ZIP holding `agent.yaml`, the definition files at the ZIP root under fixed names (`agent-card.json`; `openapi.yaml`, `openapi.yml` or `openapi.json`; `asyncapi.yaml`, `asyncapi.yml` or `asyncapi.json`; `run-locally.md`), and optional `docs/` and `web/` folders. With the first two forms, send each definition file in the field for its kind; every interface needs its file: `a2aDefinition` (Agent Card, with an A2A interface), `restDefinition` (OpenAPI, with a REST interface), `eventDefinition` (AsyncAPI, with an EVENT interface) and `localDefinition` (Markdown, when `spec.types` has LOCAL). A file needs its interface (or LOCAL). On update, a field not sent keeps the stored file; removing an interface removes its file.|
|» artifact|body|string(binary)|false|Full agent ZIP artifact.|
|» metadata|body|string|false|The agent, as a JSON string in the flat form `/mcp-servers` takes, with the agent fields under `agent` (see [The flat JSON form](#the-flat-json-form)), or as an uploaded YAML or JSON file holding the `kind: Agent` document.|
|» a2aDefinition|body|string(binary)|false|The A2A interface's Agent Card (JSON). Required with an A2A interface.|
|» restDefinition|body|string(binary)|false|The REST interface's OpenAPI document (YAML or JSON). Required with a REST interface.|
|» eventDefinition|body|string(binary)|false|The EVENT interface's AsyncAPI 2 or 3 document (YAML or JSON).|
|» localDefinition|body|string(binary)|false|The Markdown file that says how to run the agent yourself (LOCAL).|
|» docs|body|any|false|Markdown (`.md`) document files to add. Repeat the part for several documents. Each is stored as a document of category Other; a file with the name of an existing document replaces it. Any other file is rejected with `400`, naming it, and nothing is saved.|
|» thumbnail|body|string(binary)|false|The agent's thumbnail, PNG or JPEG. The type is read from the file's content; the file name is not used, and the thumbnail is stored as `api-icon.png` or `api-icon.jpg`. It replaces the current thumbnail. At most one part; a part with no file name (an empty file input) is ignored. Cannot be sent with `removeThumbnail: true`.|
|» removeThumbnail|body|string|false|`true` or `false`. `true` deletes the thumbnail on update and has no effect on create. Sending a `thumbnail` part together with `removeThumbnail: true` is a `400`.|
|» docsToRemove|body|string|false|On update, a JSON list of documents to delete: a file name removes it from every category, `{ "fileName", "type" }` only from that `DOC_<Category>`, e.g. `["overview.md"]`.|

#### Enumerated Values

|Parameter|Value|
|---|---|
|» removeThumbnail|true|
|» removeThumbnail|false|

> Example responses
>
> 201 Response

```json
{
  "id": "invoice-agent",
  "name": "Invoice agent",
  "version": "1.0.0",
  "description": "Sorts invoices.",
  "type": "Agent",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "labels": [
    "default"
  ],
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
    ],
    "provider": {
      "organization": "Example Corp"
    }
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

<h3 id="create-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The created agent, in the MCP server shape plus an `agent` object. Always typed `Agent`.|[ApiMetadataCreateResponse](schemas.md#schemaapimetadatacreateresponse) plus `agent` ([AgentInfo](schemas.md#schemaagentinfo))|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|413|[Payload Too Large](https://tools.ietf.org/html/rfc7231#section-6.5.11)|An uploaded file or document is larger than the portal accepts.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="create-an-agent-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## List agents

<a id="opIdgetAllAgentsForOrganization"></a>

`GET /agents`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/agents \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Lists the organization's agents. Mirrors `GET /api-portal/api/v0.9/mcp-servers`; each item also carries an `agent` object.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:read`, `dp:agent:manage`

</aside>

<h3 id="list-agents-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|query|query|string|false|Free-text API metadata search term.|
|name|query|string|false|Exact API name filter.|
|version|query|string|false|Exact API version filter.|
|tags|query|string|false|Comma-separated tag names. Matches APIs tagged with any of the given names.|
|view|query|string|false|The view's handle (unique per org), used to filter visible APIs. Not the view's display name, and not the internal database uuid.|
|type|query|string|false|Only agents with this use type (API, EVENT, LOCAL) or interface type (A2A, REST; EVENT matches both).|
|protocol|query|string|false|Only agents with a REST interface of this protocol label (matched case-insensitively).|
|limit|query|integer|false|Maximum number of records to return.|
|offset|query|integer|false|Number of records to skip before returning results.|

#### Enumerated Values

|Parameter|Value|
|---|---|
|type|API|
|type|EVENT|
|type|LOCAL|
|type|A2A|
|type|REST|

> Example responses
>
> 200 Response

```json
{
  "list": [
    {
      "id": "invoice-agent",
      "refId": null,
      "name": "Invoice agent",
      "title": null,
      "remotes": [],
      "version": "1.0.0",
      "description": "Sorts invoices.",
      "type": "Agent",
      "status": "PUBLISHED",
      "agentVisibility": "VISIBLE",
      "labels": [
        "default"
      ],
      "endPoints": {
        "productionURL": "https://agents.example.com/invoice"
      },
      "subscriptionPlans": [],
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
        ],
        "provider": {
          "organization": "Example Corp"
        }
      },
      "createdBy": "admin",
      "updatedBy": "admin",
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

<h3 id="list-agents-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|A page of agents, each in the MCP server shape plus an `agent` object.|Inline|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-agents-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[AgentResponse](schemas.md#schemaagentresponse)]|false|none|An agent, in the MCP server shape plus an `agent` object.|
|» count|integer|false|none|Number of items returned in this page.|
|» pagination|[Pagination](schemas.md#schemapagination)|false|none|Standard pagination metadata returned with collection responses.|
|»» total|integer|true|none|Total number of records matching the query.|
|»» limit|integer|true|none|Maximum number of records returned in this response.|
|»» offset|integer|true|none|Number of records skipped before this page.|

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Get an agent

<a id="opIdgetAgent"></a>

`GET /agents/{agentId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/agents/{agentId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Retrieves an agent, in the same shape as an MCP server plus an `agent` object. The response can be sent back as the `metadata` JSON string of `PUT /agents/{agentId}`.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:read`, `dp:agent:manage`

</aside>

<h3 id="get-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

> Example responses
>
> 200 Response

```json
{
  "id": "invoice-agent",
  "refId": null,
  "name": "Invoice agent",
  "title": null,
  "remotes": [],
  "version": "1.0.0",
  "description": "Sorts invoices.",
  "type": "Agent",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "labels": [
    "default"
  ],
  "endPoints": {
    "productionURL": "https://agents.example.com/invoice"
  },
  "subscriptionPlans": [],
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
    ],
    "provider": {
      "organization": "Example Corp"
    }
  },
  "createdBy": "admin",
  "updatedBy": "admin",
  "createdAt": "2026-05-07T08:30:00Z",
  "updatedAt": "2026-05-07T08:30:00Z"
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

<h3 id="get-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|An agent, in the MCP server shape plus an `agent` object. Always typed `Agent`.|[AgentResponse](schemas.md#schemaagentresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="get-an-agent-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Update an agent

<a id="opIdupdateAgent"></a>

`PUT /agents/{agentId}`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/agents/{agentId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: multipart/form-data' \
  -H 'Accept: application/json' \
  -F 'artifact=string' \
  -F 'metadata={"id":"invoice-agent","name":"Invoice agent","version":"1.0.0","description":"Sorts invoices.","agentVisibility":"VISIBLE","status":"PUBLISHED","tags":["finance"], "labels":["default"],"subscriptionPlans":[{"id":"Gold"}],"agent":{"types":["API"], "interfaces":[{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.com/invoice"}}]}}' \
  -F 'a2aDefinition=string' \
  -F 'restDefinition=string' \
  -F 'eventDefinition=string' \
  -F 'localDefinition=string' \
  -F 'docs=string' \
  -F 'docsToRemove=string' \
  -F 'thumbnail=string' \
  -F 'removeThumbnail=true'

```

Replaces an agent's document, in the same formats as create. `metadata.name` (`id` in the flat form) must be the agent's handle. A definition field not sent keeps the stored file; removing an interface (or LOCAL) removes its file.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:update`, `dp:agent:manage`

</aside>

<h3 id="update-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|Agent upload, in exactly one form: a `metadata` JSON string (the flat form); a `metadata` file holding the `kind: Agent` document (`agent.yaml`, `agent.yml`, `metadata.yaml`, `metadata.json`); or an `artifact` ZIP holding `agent.yaml`, the definition files at the ZIP root under fixed names (`agent-card.json`; `openapi.yaml`, `openapi.yml` or `openapi.json`; `asyncapi.yaml`, `asyncapi.yml` or `asyncapi.json`; `run-locally.md`), and optional `docs/` and `web/` folders. With the first two forms, send each definition file in the field for its kind; every interface needs its file: `a2aDefinition` (Agent Card, with an A2A interface), `restDefinition` (OpenAPI, with a REST interface), `eventDefinition` (AsyncAPI, with an EVENT interface) and `localDefinition` (Markdown, when `spec.types` has LOCAL). A file needs its interface (or LOCAL). On update, a field not sent keeps the stored file; removing an interface removes its file.|
|» artifact|body|string(binary)|false|Full agent ZIP artifact.|
|» metadata|body|string|false|The agent, as a JSON string in the flat form `/mcp-servers` takes, with the agent fields under `agent` (see [The flat JSON form](#the-flat-json-form)), or as an uploaded YAML or JSON file holding the `kind: Agent` document.|
|» a2aDefinition|body|string(binary)|false|The A2A interface's Agent Card (JSON). Required with an A2A interface.|
|» restDefinition|body|string(binary)|false|The REST interface's OpenAPI document (YAML or JSON). Required with a REST interface.|
|» eventDefinition|body|string(binary)|false|The EVENT interface's AsyncAPI 2 or 3 document (YAML or JSON).|
|» localDefinition|body|string(binary)|false|The Markdown file that says how to run the agent yourself (LOCAL).|
|» docs|body|any|false|Markdown (`.md`) document files to add. Repeat the part for several documents. Each is stored as a document of category Other; a file with the name of an existing document replaces it. Any other file is rejected with `400`, naming it, and nothing is saved.|
|» thumbnail|body|string(binary)|false|The agent's thumbnail, PNG or JPEG. The type is read from the file's content; the file name is not used, and the thumbnail is stored as `api-icon.png` or `api-icon.jpg`. It replaces the current thumbnail. At most one part; a part with no file name (an empty file input) is ignored. Cannot be sent with `removeThumbnail: true`.|
|» removeThumbnail|body|string|false|`true` or `false`. `true` deletes the thumbnail on update and has no effect on create. Sending a `thumbnail` part together with `removeThumbnail: true` is a `400`.|
|» docsToRemove|body|string|false|On update, a JSON list of documents to delete: a file name removes it from every category, `{ "fileName", "type" }` only from that `DOC_<Category>`, e.g. `["overview.md"]`.|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

#### Enumerated Values

|Parameter|Value|
|---|---|
|» removeThumbnail|true|
|» removeThumbnail|false|

> Example responses
>
> 200 Response

```json
{
  "id": "invoice-agent",
  "refId": null,
  "name": "Invoice agent",
  "title": null,
  "remotes": [],
  "version": "1.0.0",
  "description": "Sorts invoices.",
  "type": "Agent",
  "status": "PUBLISHED",
  "agentVisibility": "VISIBLE",
  "labels": [
    "default"
  ],
  "endPoints": {
    "productionURL": "https://agents.example.com/invoice"
  },
  "subscriptionPlans": [],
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
    ],
    "provider": {
      "organization": "Example Corp"
    }
  },
  "createdBy": "admin",
  "updatedBy": "admin",
  "createdAt": "2026-05-07T08:30:00Z",
  "updatedAt": "2026-05-07T08:30:00Z"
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

<h3 id="update-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|An agent, in the MCP server shape plus an `agent` object. Always typed `Agent`.|[AgentResponse](schemas.md#schemaagentresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|413|[Payload Too Large](https://tools.ietf.org/html/rfc7231#section-6.5.11)|An uploaded file or document is larger than the portal accepts.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="update-an-agent-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Delete an agent

<a id="opIddeleteAgent"></a>

`DELETE /agents/{agentId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/agents/{agentId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: text/plain'

```

Deletes agent metadata when the agent has no active subscriptions.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:delete`, `dp:agent:manage`

</aside>

<h3 id="delete-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

> Example responses
>
> 200 Response

```
"string"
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

<h3 id="delete-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Plain text success response.|string|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="delete-an-agent-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|
