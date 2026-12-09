<h1 id="wso2-api-portal-and-mcp-hub-portal-access-keys">Portal Access Keys</h1>

Portal Access Keys: keys an organization admin creates for the control planes that publish into the organization. In this API a Portal Access Key is a key group (`/control-plane-key-groups`): it holds one key, or two while the key is being rotated. The /control-plane-key-groups operations answer 404 when Portal Access Keys are turned off ([api_portal.portal_access_keys] enabled = false) or the database lacks their tables; /control-plane/connection is always available.

## Check a control plane's connection

<a id="opIdcheckControlPlaneConnection"></a>

`GET /control-plane/connection`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/control-plane/connection \
  -H 'Authorization: SharedKey {key}' \
  -H 'Accept: application/json'

```

Lets a control plane (an AI Control Plane or a Platform API) check that its URL and key work. Answers 204, with no body, when the caller's `Authorization: SharedKey <key>` is valid here: a Portal Access Key (Settings → Portal Access Keys) or the instance key from `config.toml`. An unknown key gets 401, as on every operation; a caller that is not a control plane (a browser session or an OAuth token) gets 403.

### Authentication

<aside class="warning">
This operation requires a <strong>SharedKey</strong> (a Portal Access Key or the instance key) in the <code>Authorization</code> header. A Bearer token gets 403.

Required scope: `dp:control_plane:read`, which the key has through the `platform-api-system` role.

</aside>

> Example responses
>
> 403 Response

```json
{
  "status": "error",
  "code": "FORBIDDEN",
  "message": "Forbidden"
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

<h3 id="check-a-control-plane's-connection-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|The key is valid in this portal.|None|
|401|[Unauthorized](https://tools.ietf.org/html/rfc7235#section-3.1)|The SharedKey is missing, unknown or revoked (or the key's organization is not reachable here).|None|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Create a Portal Access Key

<a id="opIdcreateControlPlaneKeyGroup"></a>

`POST /control-plane-key-groups`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/control-plane-key-groups \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Creates a Portal Access Key (a key group) with its first key, for a control plane (an AI Control Plane or a Platform API) that publishes into this organization. The control plane sends the key as `Authorization: SharedKey <key>`, and every such call acts in this organization: the key decides it, not a header or the body. The raw key is in this response only; the portal keeps just its SHA3-256 hash. To rotate, add a second key to the Portal Access Key, switch the control plane to it, then remove the old one. A Portal Access Key can only use the operations the `platform-api-system` role grants (publishing APIs and MCP servers, their content, subscription plans, meters and webhook subscribers, across the whole organization); it cannot manage Portal Access Keys. An organization can have up to 10 Portal Access Keys; creating one more answers 409.

> Payload

```json
{
  "displayName": "AI Control Plane (production)"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:control_plane_key:create`, `dp:control_plane_key:manage`

</aside>

<h3 id="create-a-portal-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[ControlPlaneKeyGroupRequest](schemas.md#schemacontrolplanekeygrouprequest)|true|none|

> Example responses
>
> 201 Response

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

<h3 id="create-a-portal-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The Portal Access Key and its first key were created. `key` is the raw key, returned only here.|[ControlPlaneKeyCreatedResponse](schemas.md#schemacontrolplanekeycreatedresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="create-a-portal-access-key-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## List Portal Access Keys

<a id="opIdgetControlPlaneKeyGroups"></a>

`GET /control-plane-key-groups`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/control-plane-key-groups \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the organization's Portal Access Keys (key groups) with their keys. Raw keys are never included.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:control_plane_key:read`, `dp:control_plane_key:manage`

</aside>

<h3 id="list-portal-access-keys-parameters">Parameters</h3>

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
  ],
  "count": 1,
  "pagination": {
    "total": 42,
    "limit": 20,
    "offset": 0
  }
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

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="list-portal-access-keys-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The organization's Portal Access Keys.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-portal-access-keys-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[ControlPlaneKeyGroupResponse](schemas.md#schemacontrolplanekeygroupresponse)]|false|none|[A Portal Access Key (a key group): the named credential given to one control plane, with its keys (one, or two during a rotation, newest first).]|
|»» id|string|false|none|none|
|»» orgId|string|false|none|none|
|»» displayName|string|false|none|none|
|»» keys|[[ControlPlaneKeyResponse](schemas.md#schemacontrolplanekeyresponse)]|false|none|[One key of a Portal Access Key. The raw key is never included.]|
|»»» id|string|false|none|none|
|»»» keyHint|string|false|none|The key's last four characters, to tell keys apart.|
|»»» lastUsedAt|string(date-time)¦null|false|none|When a control plane last called the portal with the key (refreshed at most every five minutes); null if never.|
|»»» createdBy|string|false|none|Display name of the user who created this key (with the Portal Access Key, or in a rotation).|
|»»» createdAt|string(date-time)|false|none|none|
|»» createdBy|string|false|none|Who created the Portal Access Key, or `deleted_user` if that user no longer exists.|
|»» createdAt|string(date-time)|false|none|none|
|» count|integer|false|none|Number of items returned in this page.|
|» pagination|[Pagination](schemas.md#schemapagination)|false|none|Standard pagination metadata returned with collection responses.|
|»» total|integer|true|none|Total number of records matching the query.|
|»» limit|integer|true|none|Maximum number of records returned in this response.|
|»» offset|integer|true|none|Number of records skipped before this page.|

## Get a Portal Access Key

<a id="opIdgetControlPlaneKeyGroup"></a>

`GET /control-plane-key-groups/{controlPlaneKeyGroupId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/control-plane-key-groups/{controlPlaneKeyGroupId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns one Portal Access Key (key group) with its keys. Raw keys are never included.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:control_plane_key:read`, `dp:control_plane_key:manage`

</aside>

<h3 id="get-a-portal-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|controlPlaneKeyGroupId|path|string|true|The Portal Access Key's `id` (its key group).|

> Example responses
>
> 200 Response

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

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="get-a-portal-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The Portal Access Key.|[ControlPlaneKeyGroupResponse](schemas.md#schemacontrolplanekeygroupresponse)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Delete a Portal Access Key

<a id="opIddeleteControlPlaneKeyGroup"></a>

`DELETE /control-plane-key-groups/{controlPlaneKeyGroupId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/control-plane-key-groups/{controlPlaneKeyGroupId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes a Portal Access Key and every key in it. Calls made with those keys are refused from then on. What the control plane already published stays.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:control_plane_key:delete`, `dp:control_plane_key:manage`

</aside>

<h3 id="delete-a-portal-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|controlPlaneKeyGroupId|path|string|true|The Portal Access Key's `id` (its key group).|

> Example responses
>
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

> 500 Response

```json
{
  "status": "error",
  "code": "INTERNAL_SERVER_ERROR",
  "message": "An unexpected error occurred."
}
```

<h3 id="delete-a-portal-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|The Portal Access Key and its keys were deleted.|None|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Add a key to a Portal Access Key (rotate)

<a id="opIdaddControlPlaneKey"></a>

`POST /control-plane-key-groups/{controlPlaneKeyGroupId}/keys`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/control-plane-key-groups/{controlPlaneKeyGroupId}/keys \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Adds a new key to a Portal Access Key, so the control plane can switch to it without downtime: both keys work until one is removed. A Portal Access Key holds at most two keys. The raw key is in this response only.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:control_plane_key:create`, `dp:control_plane_key:manage`

</aside>

<h3 id="add-a-key-to-a-portal-access-key-(rotate)-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|controlPlaneKeyGroupId|path|string|true|The Portal Access Key's `id` (its key group).|

> Example responses
>
> 201 Response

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

<h3 id="add-a-key-to-a-portal-access-key-(rotate)-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The key was added. `key` is the raw key, returned only here.|[ControlPlaneKeyCreatedResponse](schemas.md#schemacontrolplanekeycreatedresponse)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Remove a key from a Portal Access Key

<a id="opIddeleteControlPlaneKey"></a>

`DELETE /control-plane-key-groups/{controlPlaneKeyGroupId}/keys/{controlPlaneKeyId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/control-plane-key-groups/{controlPlaneKeyGroupId}/keys/{controlPlaneKeyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Removes (revokes) one key of a Portal Access Key, typically the old key after a rotation. Calls made with it are refused from then on. The last key can't be removed (409): delete the Portal Access Key instead.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:control_plane_key:delete`, `dp:control_plane_key:manage`

</aside>

<h3 id="remove-a-key-from-a-portal-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|controlPlaneKeyGroupId|path|string|true|The Portal Access Key's `id` (its key group).|
|controlPlaneKeyId|path|string|true|The `id` of one key in the Portal Access Key (from its `keys`).|

> Example responses
>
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

<h3 id="remove-a-key-from-a-portal-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|The key was removed.|None|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
