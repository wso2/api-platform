<h1 id="wso2-api-portal-and-mcp-hub-agent-content">Agent Content</h1>

## Add agent content

<a id="opIdcreateAgentContent"></a>

`POST /agents/{agentId}/assets`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/agents/{agentId}/assets \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: multipart/form-data' \
  -H 'Accept: application/json' \
  -F 'content=string' \
  -F 'docMetadata=[{"type":"DOC_LINK","links":[{"displayName":"External guide","url":"https://example.com/docs/guide"}]}]' \
  -F 'imageMetadata={"api-icon":"icon.png"}'

```

Adds new content (documents, landing page, images) to an agent; existing content is never changed or removed, and any clash rejects the whole request with `409`. The agent page shows `web/api-content.md` as its landing page; `web/api-content.hbs` is stored but not shown. Mirrors `POST /api-portal/api/v0.9/mcp-servers/{mcpServerId}/assets`.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent_content:create`, `dp:agent_content:manage`

</aside>

<h3 id="add-agent-content-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|API content ZIP upload.|
|» content|body|string(binary)|true|ZIP upload field named `content`.|
|» docMetadata|body|string|false|Optional JSON array of document links, grouped by type. Each `type` must be `DOC_<Category>`. A link is stored as `LINK_<displayName>` under that type.|
|» imageMetadata|body|string|false|Optional JSON object mapping an image slot to an uploaded file name, overriding the slot taken from the file name. Each named file must be in the upload and fills one slot. Two images whose names differ only by extension take the same slot, so one of them must be named here.|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

#### Detailed descriptions

**body**: API content ZIP upload.

Each path in the ZIP gets one outcome, from the first rule that matches:
- If the ZIP breaks an extraction limit or holds an unsafe path, the whole upload is rejected.
- If the only top-level entry is one folder other than `web/` or `docs/`, the ZIP is read from inside it.
- A path with a part starting with `.` (`.gitkeep`, `.git/`, `._A.md`, `.DS_Store`), or under `__MACOSX/`, is
  ignored.
- A path that appears more than once is rejected.
- `web/api-content.md` and `web/api-content.hbs` are the landing page.
- `web/<name>` ending in `.png`, `.jpg`, `.jpeg`, `.gif`, `.svg` or `.ico` (any letter case) is an image. It
  fills the slot named by its file name without the extension, unless `imageMetadata` names another;
  any image named `api-icon` is the thumbnail.
- `docs/<name>.md` is a document stored as `DOC_Other`, and `docs/<Category>/<name>.md` (one folder level) as
  `DOC_<Category>`. The `.md` extension is lowercase.
- Anything else is rejected, including an unknown top-level folder that is empty.

If any path is rejected, the upload is rejected with `400` and nothing is stored; `errors` lists every rejected
path, sorted, as `<path>: <reason>`. An upload with no content is accepted by `PUT` (it removes all content)
and rejected by `POST`. Links in `docMetadata` count as content.

`docMetadata` and `imageMetadata` are JSON strings because they are submitted as multipart form fields;
text that isn't valid JSON, or of the wrong shape, is rejected with `400`.

> Example responses
>
> 201 Response

```json
{
  "message": "string"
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
  "message": "Conflict",
  "errors": [
    {
      "message": "Content already exists: A.md (DOC_HowTo)"
    },
    {
      "message": "Content already exists: image slot api-icon"
    }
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

<h3 id="add-agent-content-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|JSON message response.|[MessageResponse](schemas.md#schemamessageresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Some of the uploaded content already exists. Nothing was stored; every clash is listed.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="add-agent-content-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Replace agent content

<a id="opIdreplaceAgentContent"></a>

`PUT /agents/{agentId}/assets`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/agents/{agentId}/assets \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: multipart/form-data' \
  -H 'Accept: application/json' \
  -F 'content=string' \
  -F 'docMetadata=[{"type":"DOC_LINK","links":[{"displayName":"External guide","url":"https://example.com/docs/guide"}]}]' \
  -F 'imageMetadata={"api-icon":"icon.png"}'

```

Replaces all of an agent's content (documents, landing page, images) with the upload; anything not in it is removed, and an empty ZIP with no `docMetadata` links removes all content. The definition files are never changed. Returns `201` when the agent had no content and the upload adds some, and `200` otherwise. Mirrors the MCP server operation.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent_content:update`, `dp:agent_content:manage`

</aside>

<h3 id="replace-agent-content-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|object|true|API content ZIP upload.|
|» content|body|string(binary)|true|ZIP upload field named `content`.|
|» docMetadata|body|string|false|Optional JSON array of document links, grouped by type. Each `type` must be `DOC_<Category>`. A link is stored as `LINK_<displayName>` under that type.|
|» imageMetadata|body|string|false|Optional JSON object mapping an image slot to an uploaded file name, overriding the slot taken from the file name. Each named file must be in the upload and fills one slot. Two images whose names differ only by extension take the same slot, so one of them must be named here.|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

#### Detailed descriptions

**body**: API content ZIP upload.

Each path in the ZIP gets one outcome, from the first rule that matches:
- If the ZIP breaks an extraction limit or holds an unsafe path, the whole upload is rejected.
- If the only top-level entry is one folder other than `web/` or `docs/`, the ZIP is read from inside it.
- A path with a part starting with `.` (`.gitkeep`, `.git/`, `._A.md`, `.DS_Store`), or under `__MACOSX/`, is
  ignored.
- A path that appears more than once is rejected.
- `web/api-content.md` and `web/api-content.hbs` are the landing page.
- `web/<name>` ending in `.png`, `.jpg`, `.jpeg`, `.gif`, `.svg` or `.ico` (any letter case) is an image. It
  fills the slot named by its file name without the extension, unless `imageMetadata` names another;
  any image named `api-icon` is the thumbnail.
- `docs/<name>.md` is a document stored as `DOC_Other`, and `docs/<Category>/<name>.md` (one folder level) as
  `DOC_<Category>`. The `.md` extension is lowercase.
- Anything else is rejected, including an unknown top-level folder that is empty.

If any path is rejected, the upload is rejected with `400` and nothing is stored; `errors` lists every rejected
path, sorted, as `<path>: <reason>`. An upload with no content is accepted by `PUT` (it removes all content)
and rejected by `POST`. Links in `docMetadata` count as content.

`docMetadata` and `imageMetadata` are JSON strings because they are submitted as multipart form fields;
text that isn't valid JSON, or of the wrong shape, is rejected with `400`.

> Example responses
>
> 200 Response

```json
{
  "message": "string"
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

<h3 id="replace-agent-content-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|JSON message response.|[MessageResponse](schemas.md#schemamessageresponse)|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|JSON message response.|[MessageResponse](schemas.md#schemamessageresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="replace-agent-content-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Get an agent content file

<a id="opIdgetAgentContentFile"></a>

`GET /agents/{agentId}/assets`

> Code samples

```shell

curl -X GET 'https://localhost:9543/api-portal/api/v0.9/agents/{agentId}/assets?type=DOC_HowTo&fileName=getting-started.md' \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: text/markdown'

```

Retrieves one stored agent content file. Image files (`type=IMAGE`) are publicly readable, as for `GET /apis/{apiId}/assets`; every other type requires a session. The definition files are read by type alone (one per agent): `AGENT_CARD`, `API_DEFINITION` (OpenAPI), `AGENT_EVENT_DEFINITION` (AsyncAPI) and `AGENT_LOCAL_DEFINITION` (Markdown), with `X-Content-Type-Options: nosniff`. Each file is stored exactly as uploaded.

<h3 id="get-an-agent-content-file-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|type|query|string|true|Stored content type, matched exactly. `MARKETING` for landing-page files, `IMAGE` for images (including the thumbnail), and `DOC_<Category>` for documents and links (for example `DOC_HowTo`, `DOC_Other`, `DOC_LINK`). Reads also accept `API_DEFINITION` and `SCHEMA_DEFINITION`; deletes do not.|
|fileName|query|string|false|The stored file name. Required except for the definition types.|
|orgId|query|string|false|Organization uuid of the image to read. Used only for `type=IMAGE`. In multi-organization mode, an `orgId` that names an existing organization selects it, even when the session belongs to another organization. An unknown `orgId` falls back to the session's organization, then to this instance's configured one. In single-organization mode it is ignored: the session's organization is used, or the configured one when there is no session.|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

> Example responses
>
> 200 Response

```yaml
openapi: 3.1.0

```

```
"<section>API overview</section>"
```

```
"https://example.com/docs/guide"
```

```json
{
  "title": "API overview"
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

<h3 id="get-an-agent-content-file-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Stored API content asset. The concrete media type depends on the stored file extension or whether the content is an external document link. An agent's definition files come as `application/json` (Agent Card, JSON OpenAPI/AsyncAPI), `application/x-yaml` (YAML OpenAPI/AsyncAPI) or `text/markdown` (run-it-yourself guide).|string|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="get-an-agent-content-file-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Delete agent content files

<a id="opIddeleteAgentContentFile"></a>

`DELETE /agents/{agentId}/assets`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/agents/{agentId}/assets?type=DOC_HowTo \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes stored agent content.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:agent_content:delete`, `dp:agent_content:manage`

</aside>

<h3 id="delete-agent-content-files-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|type|query|string|true|Stored content type, matched exactly. `MARKETING` for landing-page files, `IMAGE` for images (including the thumbnail), and `DOC_<Category>` for documents and links (for example `DOC_HowTo`, `DOC_Other`, `DOC_LINK`). Reads also accept `API_DEFINITION` and `SCHEMA_DEFINITION`; deletes do not.|
|fileName|query|string|false|File name selector used to delete a single stored API content file.|
|agentId|path|string|true|The agent's handle (`metadata.name`), unique per org.|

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

<h3 id="delete-agent-content-files-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Agent content deleted.|None|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="delete-agent-content-files-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|
