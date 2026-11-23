<h1 id="wso2-api-portal-and-mcp-hub-agents">Agents</h1>

## Onboard an agent

<a id="opIdcreateAgent"></a>

`POST /agents`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/agents \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: multipart/form-data' \
  -H 'Accept: application/json' \
  -F 'artifact=string' \
  -F 'metadata=string' \
  -F 'a2aDefinition=string' \
  -F 'restDefinition=string' \
  -F 'eventDefinition=string' \
  -F 'localDefinition=string' \
  -F 'docsToRemove=string' \
  -F 'thumbnail=string' \
  -F 'removeThumbnail=true'

```

Creates an agent from a `kind: Agent` document (apiVersion `api-portal.api-platform.wso2.com/v1alpha1`), sent as a `metadata` JSON string, a `metadata` file (`agent.yaml`), or an `artifact` ZIP. An agent has at most one interface per type (A2A, REST, EVENT). Definition files are uploaded beside the document, one field per kind (see the request body): an Agent Card for A2A, an OpenAPI document for REST, an AsyncAPI 2/3 document for EVENT (required there), and for LOCAL a Markdown file that says how to run it yourself (required there). Unknown fields are rejected and every problem is listed in `errors`, naming the field. As for APIs and MCP servers, `spec.subscriptionPlans` decides whether developers can subscribe and get keys (allowed only when `spec.types` includes API). Answers 404 when agents are not enabled on the portal.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:create`, `dp:agent:manage`

</aside>

<h3 id="onboard-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|Agent upload, in exactly one form: a `metadata` JSON string (the `kind: Agent` document as JSON); a `metadata` file (`agent.yaml`, `agent.yml`, `metadata.yaml`); or an `artifact` ZIP holding `agent.yaml`, the definition files at the ZIP root under fixed names (`agent-card.json`, `openapi.yaml|yml|json`, `asyncapi.yaml|yml|json`, `run-locally.md`), and optional `docs/` and `web/` folders. With the first two forms, send each definition file in the field for its kind; every interface needs its file: `a2aDefinition` (Agent Card, with an A2A interface), `restDefinition` (OpenAPI, with a REST interface), `eventDefinition` (AsyncAPI, with an EVENT interface) and `localDefinition` (Markdown, when `spec.types` has LOCAL). A file needs its interface (or LOCAL). On update, a field not sent keeps the stored file; removing an interface removes its file. Optional `docs` parts (Markdown) add documents or replace them by file name; `docs` is left undeclared, as on the API body.|
|» artifact|body|string(binary)|false|Full agent ZIP artifact.|
|» metadata|body|string|false|The `kind: Agent` document, as a JSON string or an uploaded YAML/JSON file.|
|» a2aDefinition|body|string(binary)|false|The A2A interface's Agent Card (JSON). Required with an A2A interface.|
|» restDefinition|body|string(binary)|false|The REST interface's OpenAPI document (YAML or JSON). Required with a REST interface.|
|» eventDefinition|body|string(binary)|false|The EVENT interface's AsyncAPI 2 or 3 document (YAML or JSON).|
|» localDefinition|body|string(binary)|false|The Markdown file that says how to run the agent yourself (LOCAL).|
|» docsToRemove|body|string|false|On update, a JSON list of document file names to remove, e.g. `["overview.md"]`.|
|» thumbnail|body|string(binary)|false|The agent's thumbnail, PNG or JPEG, as for MCP servers: stored as `api-icon.png` or `api-icon.jpg` and replacing the current one. At most one part. Cannot be sent with `removeThumbnail: true`.|
|» removeThumbnail|body|string|false|On update, `true` deletes the thumbnail.|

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
  "id": "string",
  "displayName": "string",
  "version": "string",
  "description": "string",
  "types": [
    "API"
  ],
  "interfaceTypes": [
    "A2A"
  ],
  "protocols": [
    "string"
  ],
  "status": "string",
  "tags": [
    "string"
  ],
  "agentVisibility": "string",
  "labels": [
    "string"
  ],
  "subscriptionPlans": [
    "string"
  ],
  "referenceId": "string",
  "agentId": "string",
  "annotations": {
    "property1": "string",
    "property2": "string"
  },
  "provider": {},
  "models": [
    {}
  ],
  "skills": [
    {}
  ],
  "skillIds": {
    "property1": "string",
    "property2": "string"
  },
  "interfaces": [
    {
      "type": "A2A",
      "hasDefinition": true
    }
  ],
  "businessInformation": {},
  "document": {}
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

<h3 id="onboard-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|An agent, in the agent shape (also returned by create and update).|[AgentMetadata](schemas.md#schemaagentmetadata)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|413|[Payload Too Large](https://tools.ietf.org/html/rfc7231#section-6.5.11)|An uploaded file or document is larger than the portal accepts.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="onboard-an-agent-responseschema">Response Schema</h3>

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

Lists the organization's agents as lightweight items, without definition content.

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
      "id": "string",
      "displayName": "string",
      "version": "string",
      "description": "string",
      "types": [
        "API"
      ],
      "interfaceTypes": [
        "A2A"
      ],
      "protocols": [
        "string"
      ],
      "status": "string",
      "tags": [
        "string"
      ],
      "agentVisibility": "string"
    }
  ],
  "count": 0,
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
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|A page of agents, as lightweight items.|Inline|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-agents-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[AgentListItem](schemas.md#schemaagentlistitem)]|false|none|[The lightweight agent shape used in listings. Never carries definition content.]|
|»» id|string|false|none|The agent's handle.|
|»» displayName|string|false|none|none|
|»» version|string|false|none|none|
|»» description|string¦null|false|none|none|
|»» types|[string]|false|none|How the agent is used. API (call it), EVENT (exchange events), LOCAL (run it yourself).|
|»» interfaceTypes|[string]|false|none|The kinds of interface the agent offers, in document order.|
|»» protocols|[string]|false|none|The REST interfaces' protocol labels (free text).|
|»» status|string|false|none|none|
|»» tags|[string]|false|none|none|
|»» agentVisibility|string|false|none|none|
|» count|integer|false|none|none|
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

Retrieves an agent: its metadata, the `kind: Agent` document as written (`document`, for GET -> edit -> PUT), and, on each A2A and REST interface, whether its definition file is stored (`interfaces[].hasDefinition`).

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
  "id": "string",
  "displayName": "string",
  "version": "string",
  "description": "string",
  "types": [
    "API"
  ],
  "interfaceTypes": [
    "A2A"
  ],
  "protocols": [
    "string"
  ],
  "status": "string",
  "tags": [
    "string"
  ],
  "agentVisibility": "string",
  "labels": [
    "string"
  ],
  "subscriptionPlans": [
    "string"
  ],
  "referenceId": "string",
  "agentId": "string",
  "annotations": {
    "property1": "string",
    "property2": "string"
  },
  "provider": {},
  "models": [
    {}
  ],
  "skills": [
    {}
  ],
  "skillIds": {
    "property1": "string",
    "property2": "string"
  },
  "interfaces": [
    {
      "type": "A2A",
      "hasDefinition": true
    }
  ],
  "businessInformation": {},
  "document": {}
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
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|An agent, in the agent shape (also returned by create and update).|[AgentMetadata](schemas.md#schemaagentmetadata)|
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
  -F 'metadata=string' \
  -F 'a2aDefinition=string' \
  -F 'restDefinition=string' \
  -F 'eventDefinition=string' \
  -F 'localDefinition=string' \
  -F 'docsToRemove=string' \
  -F 'thumbnail=string' \
  -F 'removeThumbnail=true'

```

Replaces an agent's document, in the same formats as create. `metadata.name` must be the agent's handle. A definition field not sent keeps the stored file; removing an interface (or LOCAL) removes its file.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent:update`, `dp:agent:manage`

</aside>

<h3 id="update-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|Agent upload, in exactly one form: a `metadata` JSON string (the `kind: Agent` document as JSON); a `metadata` file (`agent.yaml`, `agent.yml`, `metadata.yaml`); or an `artifact` ZIP holding `agent.yaml`, the definition files at the ZIP root under fixed names (`agent-card.json`, `openapi.yaml|yml|json`, `asyncapi.yaml|yml|json`, `run-locally.md`), and optional `docs/` and `web/` folders. With the first two forms, send each definition file in the field for its kind; every interface needs its file: `a2aDefinition` (Agent Card, with an A2A interface), `restDefinition` (OpenAPI, with a REST interface), `eventDefinition` (AsyncAPI, with an EVENT interface) and `localDefinition` (Markdown, when `spec.types` has LOCAL). A file needs its interface (or LOCAL). On update, a field not sent keeps the stored file; removing an interface removes its file. Optional `docs` parts (Markdown) add documents or replace them by file name; `docs` is left undeclared, as on the API body.|
|» artifact|body|string(binary)|false|Full agent ZIP artifact.|
|» metadata|body|string|false|The `kind: Agent` document, as a JSON string or an uploaded YAML/JSON file.|
|» a2aDefinition|body|string(binary)|false|The A2A interface's Agent Card (JSON). Required with an A2A interface.|
|» restDefinition|body|string(binary)|false|The REST interface's OpenAPI document (YAML or JSON). Required with a REST interface.|
|» eventDefinition|body|string(binary)|false|The EVENT interface's AsyncAPI 2 or 3 document (YAML or JSON).|
|» localDefinition|body|string(binary)|false|The Markdown file that says how to run the agent yourself (LOCAL).|
|» docsToRemove|body|string|false|On update, a JSON list of document file names to remove, e.g. `["overview.md"]`.|
|» thumbnail|body|string(binary)|false|The agent's thumbnail, PNG or JPEG, as for MCP servers: stored as `api-icon.png` or `api-icon.jpg` and replacing the current one. At most one part. Cannot be sent with `removeThumbnail: true`.|
|» removeThumbnail|body|string|false|On update, `true` deletes the thumbnail.|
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
  "id": "string",
  "displayName": "string",
  "version": "string",
  "description": "string",
  "types": [
    "API"
  ],
  "interfaceTypes": [
    "A2A"
  ],
  "protocols": [
    "string"
  ],
  "status": "string",
  "tags": [
    "string"
  ],
  "agentVisibility": "string",
  "labels": [
    "string"
  ],
  "subscriptionPlans": [
    "string"
  ],
  "referenceId": "string",
  "agentId": "string",
  "annotations": {
    "property1": "string",
    "property2": "string"
  },
  "provider": {},
  "models": [
    {}
  ],
  "skills": [
    {}
  ],
  "skillIds": {
    "property1": "string",
    "property2": "string"
  },
  "interfaces": [
    {
      "type": "A2A",
      "hasDefinition": true
    }
  ],
  "businessInformation": {},
  "document": {}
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
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|An agent, in the agent shape (also returned by create and update).|[AgentMetadata](schemas.md#schemaagentmetadata)|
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

Deletes an agent that has no subscriptions or active API keys.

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
