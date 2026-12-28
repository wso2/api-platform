<h1 id="wso2-api-portal-and-mcp-hub-access-keys">Access Keys</h1>

Access Keys: keys an organization admin creates for the control planes that publish into the organization. In this API an Access Key is a key group (`/access-keys`): it holds one key, or more while the key is being rotated. These operations answer 404 when Access Keys are turned off ([api_portal.access_keys] enabled = false).

## Create an Access Key

<a id="opIdcreateAccessKey"></a>

`POST /access-keys`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/access-keys \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Creates an Access Key (a key group) with its first key, for a control plane (an AI Control Plane or a Platform API) that publishes into this organization. The control plane sends the key as `Authorization: SharedKey <key>`, and every such call acts in this organization: the key decides it, not a header or the body. The raw key is in this response only; the portal keeps just its SHA3-256 hash. To replace a key, rotate it (both the old and the new key work), switch the control plane to it, then remove the old one. An Access Key can only use the operations the `platform-api-system` role grants (publishing APIs and MCP servers, their content, subscription plans, meters and webhook subscribers, across the whole organization); it cannot manage Access Keys. An organization can have up to 10 Access Keys; creating one more answers 409.

> Payload

```json
{
  "displayName": "AI Control Plane (production)"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:access_key:create`, `dp:access_key:manage`

</aside>

<h3 id="create-an-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[AccessKeyRequest](schemas.md#schemaaccesskeyrequest)|true|none|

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

<h3 id="create-an-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The Access Key and its first key were created. `key` is the raw key, returned only here.|[AccessKeyCreatedResponse](schemas.md#schemaaccesskeycreatedresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="create-an-access-key-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the created Access Key.|

## List Access Keys

<a id="opIdgetAccessKeys"></a>

`GET /access-keys`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/access-keys \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the organization's Access Keys (key groups) with their keys. Raw keys are never included.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:access_key:read`, `dp:access_key:manage`

</aside>

<h3 id="list-access-keys-parameters">Parameters</h3>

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

<h3 id="list-access-keys-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The organization's Access Keys.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-access-keys-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[AccessKeyResponse](schemas.md#schemaaccesskeyresponse)]|false|none|[An Access Key (a key group): the named credential given to one control plane, with its keys (one, or more during a rotation, newest first).]|
|»» id|string|false|none|none|
|»» orgId|string|false|none|none|
|»» displayName|string|false|none|none|
|»» keys|[[AccessKeyKeyResponse](schemas.md#schemaaccesskeykeyresponse)]|false|none|[One key of an Access Key. The raw key is never included.]|
|»»» id|string|false|none|none|
|»»» keyHint|string|false|none|The key's last four characters, to tell keys apart.|
|»»» lastUsedAt|string(date-time)¦null|false|none|When a control plane last called the portal with the key (refreshed at most every five minutes); null if never.|
|»»» createdBy|string|false|none|Display name of the user who created this key (with the Access Key, or in a rotation).|
|»»» createdAt|string(date-time)|false|none|none|
|»» createdBy|string|false|none|Who created the Access Key, or `deleted_user` if that user no longer exists.|
|»» createdAt|string(date-time)|false|none|none|
|» count|integer|false|none|Number of items returned in this page.|
|» pagination|[Pagination](schemas.md#schemapagination)|false|none|Standard pagination metadata returned with collection responses.|
|»» total|integer|true|none|Total number of records matching the query.|
|»» limit|integer|true|none|Maximum number of records returned in this response.|
|»» offset|integer|true|none|Number of records skipped before this page.|

## Get an Access Key

<a id="opIdgetAccessKey"></a>

`GET /access-keys/{accessKeyId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/access-keys/{accessKeyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns one Access Key (key group) with its keys. Raw keys are never included.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:access_key:read`, `dp:access_key:manage`

</aside>

<h3 id="get-an-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|accessKeyId|path|string|true|The Access Key's `id` (its key group).|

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

<h3 id="get-an-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The Access Key.|[AccessKeyResponse](schemas.md#schemaaccesskeyresponse)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Delete an Access Key

<a id="opIddeleteAccessKey"></a>

`DELETE /access-keys/{accessKeyId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/access-keys/{accessKeyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes an Access Key and every key in it. Calls made with those keys are refused from then on. What the control plane already published stays.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:access_key:delete`, `dp:access_key:manage`

</aside>

<h3 id="delete-an-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|accessKeyId|path|string|true|The Access Key's `id` (its key group).|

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

<h3 id="delete-an-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|The Access Key and its keys were deleted.|None|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Rotate an Access Key

<a id="opIdrotateAccessKey"></a>

`POST /access-keys/{accessKeyId}/rotate`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/access-keys/{accessKeyId}/rotate \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Adds a new key to an Access Key, so the control plane can switch to it without downtime: every key works until it is removed. An Access Key holds at most three keys by default ([api_portal.access_keys] max_keys_per_group); rotating a full one answers 409. The raw key is in this response only.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:access_key:create`, `dp:access_key:manage`

</aside>

<h3 id="rotate-an-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|accessKeyId|path|string|true|The Access Key's `id` (its key group).|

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
  "code": "ACCESS_KEY_ROTATION_LIMIT",
  "message": "\"AI Control Plane (production)\" already has 3 keys, the most it can hold. Remove one the control plane no longer uses first."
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

<h3 id="rotate-an-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|The key was added. `key` is the raw key, returned only here.|[AccessKeyCreatedResponse](schemas.md#schemaaccesskeycreatedresponse)|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The Access Key already holds the most keys it can. Code `ACCESS_KEY_ROTATION_LIMIT`. Remove a key first.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the Access Key the key was added to.|

## Remove a key from an Access Key

<a id="opIdremoveKeyFromAccessKey"></a>

`DELETE /access-keys/{accessKeyId}/keys/{keyId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/access-keys/{accessKeyId}/keys/{keyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Removes (revokes) one key of an Access Key, typically the old key after a rotation. Calls made with it are refused from then on. The last key can't be removed (409): delete the Access Key instead.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:access_key:delete`, `dp:access_key:manage`

</aside>

<h3 id="remove-a-key-from-an-access-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|accessKeyId|path|string|true|The Access Key's `id` (its key group).|
|keyId|path|string|true|The `id` of one key in the Access Key (from its `keys`).|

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

<h3 id="remove-a-key-from-an-access-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|The key was removed.|None|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
