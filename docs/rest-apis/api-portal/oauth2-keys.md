<h1 id="wso2-api-portal-and-mcp-hub-oauth2-keys">OAuth2 Keys</h1>

## Generate an OAuth2 key

<a id="opIdcreateOAuth2Key"></a>

`POST /oauth2-keys`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/oauth2-keys \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Registers a new OAuth2 application on the selected key manager through a Dynamic Client Registration (RFC 7591) call and returns the issued credentials. This is the only response that carries `consumerSecret` — the key manager does not hand it back afterwards.

Accepted property names come from `GET /key-managers/metadata` for the chosen `keyManagerId`. A required property that is missing, or a property that key manager does not declare, is rejected with `400`, the offending property paths listed in the error's `errors` array. Unlike `POST /applications/{applicationId}/generate-keys`, which only records a client_id created out-of-band, this operation creates the OAuth2 application itself.

> Payload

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
    "contacts": [
      "platform-team@example.com"
    ]
  }
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:create`, `dp:oauth2_key:manage`

</aside>

<h3 id="generate-an-oauth2-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[OAuth2KeyRequest](schemas.md#schemaoauth2keyrequest)|true|OAuth2 key generation payload. `keyManagerId` selects the key manager to register on; `properties` carries the client metadata, keyed by the property names that key manager declares in `GET /key-managers/metadata`.|

> Example responses
>
> 201 Response

```json
{
  "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
  "keyManagerId": "asgardeo-prod",
  "keyManagerName": "Asgardeo",
  "consumerKey": "s6BhdRkqt3",
  "consumerSecret": "cf136dc3c1fc93f31185e5885805d",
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
    "token_endpoint_auth_method": "client_secret_basic"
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

> 415 Response

```json
{
  "status": "error",
  "code": "UNSUPPORTED_MEDIA_TYPE",
  "message": "Content-Type must be application/json."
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

<h3 id="generate-an-oauth2-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Key generated. The consumer secret is returned here and nowhere else.|[OAuth2KeyResponseSchema](schemas.md#schemaoauth2keyresponseschema)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|415|[Unsupported Media Type](https://tools.ietf.org/html/rfc7231#section-6.5.13)|Unsupported request media type.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="generate-an-oauth2-key-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the created OAuth2 key.|

## List the caller's OAuth2 keys

<a id="opIdlistOAuth2Keys"></a>

`GET /oauth2-keys`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/oauth2-keys \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the OAuth2 keys the authenticated caller owns, newest first, across every key manager. List items omit the per-key property set and carry an empty `consumerSecret` — use `GET /oauth2-keys/{keyId}` for a single key's full properties.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:read`, `dp:oauth2_key:manage`

</aside>

<h3 id="list-the-caller's-oauth2-keys-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|keyManagerId|query|string|false|Optional key manager handle used to return only the OAuth2 keys issued by that key manager.|
|limit|query|integer|false|Maximum number of records to return.|
|offset|query|integer|false|Number of records to skip before returning results.|

> Example responses
>
> 200 Response

```json
{
  "list": [
    {
      "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
      "keyManagerId": "asgardeo-prod",
      "keyManagerName": "Asgardeo",
      "consumerKey": "s6BhdRkqt3",
      "consumerSecret": "",
      "application": {
        "id": "my-weather-app",
        "displayName": "Weather App"
      }
    }
  ],
  "count": 1,
  "pagination": {
    "total": 1,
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

<h3 id="list-the-caller's-oauth2-keys-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of OAuth2 key summaries.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-the-caller's-oauth2-keys-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[OAuth2KeyListItemResponseSchema](schemas.md#schemaoauth2keylistitemresponseschema)]|false|none|[Summary of one OAuth2 key. Use `GET /oauth2-keys/{keyId}` for a key's full property set.]|
|»» keyId|string|false|none|Opaque handle to pass to the detail, update, delete and association operations.|
|»» name|string|false|none|What the developer called this key when creating it, taken from the `client_name` property. Empty when the driver did not collect one — clients should fall back to the consumer key.|
|»» keyManagerId|string|false|none|none|
|»» keyType|string|false|none|The environment this key belongs to, stamped from its key manager when it was created. A historical fact about the credential: it does not change, and is not re-read from the key manager.|
|»» keyManagerName|string|false|none|none|
|»» consumerKey|string|false|none|none|
|»» consumerSecret|string|false|none|Always an empty string on list items. See `OAuth2KeyResponseSchema.consumerSecret` for how to tell a public client from a secret that cannot be read back.|
|»» application|[OAuth2KeyApplication](schemas.md#schemaoauth2keyapplication)|false|none|The application this key is associated with. Omitted when the key is not associated with one.|
|»»» id|string|false|none|The application's handle (unique per org). Not the internal database uuid.|
|»»» displayName|string|false|none|none|
|»» createdBy|string|false|none|Identity of the user who created this key, or `deleted_user` if that user's IDP reference no longer exists.|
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
|keyType|PRODUCTION|
|keyType|SANDBOX|

## Get an OAuth2 key

<a id="opIdgetOAuth2Key"></a>

`GET /oauth2-keys/{keyId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/oauth2-keys/{keyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns the full property set of a single OAuth2 key. A key owned by another caller is answered identically to one that does not exist, so the response cannot be used to discover what keys the organization holds.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:read`, `dp:oauth2_key:manage`

</aside>

<h3 id="get-an-oauth2-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|keyId|path|string|true|The OAuth2 key's handle, generated when the key is created. Not the consumer key. Treat it as an opaque string — it is a UUID today, and nothing should depend on that.|

> Example responses
>
> 200 Response

```json
{
  "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
  "keyManagerId": "asgardeo-prod",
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
    "token_endpoint_auth_method": "client_secret_basic"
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

<h3 id="get-an-oauth2-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|OAuth2 key with its full property set. `consumerSecret` is an empty string outside the create response — see the schema for how to tell a public client from a secret that cannot be read back.|[OAuth2KeyResponseSchema](schemas.md#schemaoauth2keyresponseschema)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Update an OAuth2 key

<a id="opIdupdateOAuth2Key"></a>

`PUT /oauth2-keys/{keyId}`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/oauth2-keys/{keyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Replaces the client metadata of an existing key through an RFC 7592 update call. Not every key manager offers an update operation; one that does not is answered with `409`.

Send the complete set as returned by `GET /oauth2-keys/{keyId}`. The portal issues this as a full replacement rather than a merge, which is what RFC 7592 §2.2 defines: a property omitted from the body is offered to the key manager as a deletion.

Whether it is actually deleted is the key manager's own behaviour, and not all of them replace. Some merge, preserving members the request left out; the portal cannot tell the difference from the response, and does not try to force the outcome by clearing members it does not model. So treat an omission as a request to clear, never as a guarantee — read the key back if you need to know what the key manager kept.

`keyManagerId` is immutable and is not accepted here; to move a key to another key manager, delete it and generate a new one.

> Payload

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

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:update`, `dp:oauth2_key:manage`

</aside>

<h3 id="update-an-oauth2-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[OAuth2KeyUpdateRequest](schemas.md#schemaoauth2keyupdaterequest)|true|Full replacement of the key's client metadata. Every property the key should keep must be present: an omitted one is offered to the key manager as a deletion, though whether it is actually deleted is that key manager's own behaviour — see the operation description. `keyManagerId` is immutable and is not accepted here.|
|keyId|path|string|true|The OAuth2 key's handle, generated when the key is created. Not the consumer key. Treat it as an opaque string — it is a UUID today, and nothing should depend on that.|

> Example responses
>
> 200 Response

```json
{
  "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
  "keyManagerId": "asgardeo-prod",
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
    "token_endpoint_auth_method": "client_secret_basic"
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

> 415 Response

```json
{
  "status": "error",
  "code": "UNSUPPORTED_MEDIA_TYPE",
  "message": "Content-Type must be application/json."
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

<h3 id="update-an-oauth2-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|OAuth2 key with its full property set. `consumerSecret` is an empty string outside the create response — see the schema for how to tell a public client from a secret that cannot be read back.|[OAuth2KeyResponseSchema](schemas.md#schemaoauth2keyresponseschema)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|415|[Unsupported Media Type](https://tools.ietf.org/html/rfc7231#section-6.5.13)|Unsupported request media type.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="update-an-oauth2-key-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Delete an OAuth2 key

<a id="opIddeleteOAuth2Key"></a>

`DELETE /oauth2-keys/{keyId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/oauth2-keys/{keyId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes the OAuth2 application at the key manager and removes the portal's own record of it. Not every key manager offers a delete operation; one that does not is answered with `409`.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:delete`, `dp:oauth2_key:manage`

</aside>

<h3 id="delete-an-oauth2-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|keyId|path|string|true|The OAuth2 key's handle, generated when the key is created. Not the consumer key. Treat it as an opaque string — it is a UUID today, and nothing should depend on that.|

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

<h3 id="delete-an-oauth2-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|OAuth2 key deleted successfully.|None|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Generate an access token for an OAuth2 key

<a id="opIdgenerateOAuth2KeyToken"></a>

`POST /oauth2-keys/{keyId}/generate-token`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/oauth2-keys/{keyId}/generate-token \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Exchanges this key's credentials for an access token at its key manager's token endpoint, using the `client_credentials` grant, and returns the token.

The consumer secret must be supplied in the request. The portal does not store it — the key manager returns it once, at registration, and never again — so it cannot mint a token without being given the secret each time. Nothing about the secret is retained: it is used for this one request and never written to a log or a response.

A token this returns is a live credential for the caller's own client, so treat the response the way you would the credential itself.

> Payload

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

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:read`, `dp:oauth2_key:manage`

</aside>

<h3 id="generate-an-access-token-for-an-oauth2-key-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[OAuth2KeyTokenRequest](schemas.md#schemaoauth2keytokenrequest)|true|none|
|keyId|path|string|true|The OAuth2 key's handle, generated when the key is created. Not the consumer key. Treat it as an opaque string — it is a UUID today, and nothing should depend on that.|

> Example responses
>
> 200 Response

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

> 415 Response

```json
{
  "status": "error",
  "code": "UNSUPPORTED_MEDIA_TYPE",
  "message": "Content-Type must be application/json."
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

<h3 id="generate-an-access-token-for-an-oauth2-key-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Access token issued by the key manager.|[OAuth2KeyTokenResponse](schemas.md#schemaoauth2keytokenresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|This key cannot be used to request a token. The key and the caller are both fine; the client's own registration is what rules it out — it is a public client with no secret, it authenticates with a method the portal cannot present on its behalf, it is not registered for the `client_credentials` grant, its key manager has been disabled, or that key manager does not implement token requests at all.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|415|[Unsupported Media Type](https://tools.ietf.org/html/rfc7231#section-6.5.13)|Unsupported request media type.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="generate-an-access-token-for-an-oauth2-key-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Associate an OAuth2 key with an application

<a id="opIdassociateOAuth2KeyApplication"></a>

`POST /oauth2-keys/{keyId}/associate`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/oauth2-keys/{keyId}/associate \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Associates, or re-associates, an existing OAuth2 key with an application in this organization. A key belongs to at most one application, and an application holds at most one key per key type — one PRODUCTION and one SANDBOX. Associating a key whose type the application already has is refused with 409; dissociate the existing key first. Re-associating a key to the application it is already on succeeds unchanged.

> Payload

```json
{
  "applicationId": "my-weather-app"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:update`, `dp:oauth2_key:manage`

</aside>

<h3 id="associate-an-oauth2-key-with-an-application-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[OAuth2KeyAssociateRequest](schemas.md#schemaoauth2keyassociaterequest)|true|Identifies the application the OAuth2 key should belong to.|
|keyId|path|string|true|The OAuth2 key's handle, generated when the key is created. Not the consumer key. Treat it as an opaque string — it is a UUID today, and nothing should depend on that.|

> Example responses
>
> 200 Response

```json
{
  "application": {
    "id": "my-weather-app",
    "displayName": "Weather App"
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

> 415 Response

```json
{
  "status": "error",
  "code": "UNSUPPORTED_MEDIA_TYPE",
  "message": "Content-Type must be application/json."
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

<h3 id="associate-an-oauth2-key-with-an-application-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The application the OAuth2 key is now associated with.|[OAuth2KeyApplicationResponseSchema](schemas.md#schemaoauth2keyapplicationresponseschema)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|415|[Unsupported Media Type](https://tools.ietf.org/html/rfc7231#section-6.5.13)|Unsupported request media type.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="associate-an-oauth2-key-with-an-application-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Remove an OAuth2 key's application association

<a id="opIddissociateOAuth2KeyApplication"></a>

`POST /oauth2-keys/{keyId}/dissociate`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/oauth2-keys/{keyId}/dissociate \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Removes the application association from the key. Succeeds whether or not the key was associated with an application; the OAuth2 application at the key manager is left untouched.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:update`, `dp:oauth2_key:manage`

</aside>

<h3 id="remove-an-oauth2-key's-application-association-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|keyId|path|string|true|The OAuth2 key's handle, generated when the key is created. Not the consumer key. Treat it as an opaque string — it is a UUID today, and nothing should depend on that.|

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

<h3 id="remove-an-oauth2-key's-application-association-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Association removed, or none existed.|None|
|403|[Forbidden](https://tools.ietf.org/html/rfc7231#section-6.5.3)|Request is forbidden — because the caller lacks the required permission, because the current runtime mode disallows the operation (read-only mode), or because an organization was named that is not the single one this instance serves. In that last case an organization that does not exist is answered identically to one belonging to someone else, so the response cannot be used to discover what a shared database holds.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## List OAuth2 keys associated with an application

<a id="opIdlistApplicationOAuth2Keys"></a>

`GET /applications/{applicationId}/oauth2-keys`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/applications/{applicationId}/oauth2-keys \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Lists the OAuth2 keys currently associated with the given application, across every key manager. Unlike `listOAuth2Keys`, the results are scoped to one application rather than to everything the caller owns.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:oauth2_key:read`, `dp:oauth2_key:manage`

</aside>

<h3 id="list-oauth2-keys-associated-with-an-application-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|limit|query|integer|false|Maximum number of records to return.|
|offset|query|integer|false|Number of records to skip before returning results.|
|applicationId|path|string|true|The application's handle (unique per org).|

> Example responses
>
> 200 Response

```json
{
  "list": [
    {
      "keyId": "3f8a1c42-6d5e-4b70-9a1f-2c8e0d7b4a61",
      "keyManagerId": "asgardeo-prod",
      "keyManagerName": "Asgardeo",
      "consumerKey": "s6BhdRkqt3",
      "consumerSecret": "",
      "application": {
        "id": "my-weather-app",
        "displayName": "Weather App"
      }
    }
  ],
  "count": 1,
  "pagination": {
    "total": 1,
    "limit": 20,
    "offset": 0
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

<h3 id="list-oauth2-keys-associated-with-an-application-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of OAuth2 key summaries.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-oauth2-keys-associated-with-an-application-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[OAuth2KeyListItemResponseSchema](schemas.md#schemaoauth2keylistitemresponseschema)]|false|none|[Summary of one OAuth2 key. Use `GET /oauth2-keys/{keyId}` for a key's full property set.]|
|»» keyId|string|false|none|Opaque handle to pass to the detail, update, delete and association operations.|
|»» name|string|false|none|What the developer called this key when creating it, taken from the `client_name` property. Empty when the driver did not collect one — clients should fall back to the consumer key.|
|»» keyManagerId|string|false|none|none|
|»» keyType|string|false|none|The environment this key belongs to, stamped from its key manager when it was created. A historical fact about the credential: it does not change, and is not re-read from the key manager.|
|»» keyManagerName|string|false|none|none|
|»» consumerKey|string|false|none|none|
|»» consumerSecret|string|false|none|Always an empty string on list items. See `OAuth2KeyResponseSchema.consumerSecret` for how to tell a public client from a secret that cannot be read back.|
|»» application|[OAuth2KeyApplication](schemas.md#schemaoauth2keyapplication)|false|none|The application this key is associated with. Omitted when the key is not associated with one.|
|»»» id|string|false|none|The application's handle (unique per org). Not the internal database uuid.|
|»»» displayName|string|false|none|none|
|»» createdBy|string|false|none|Identity of the user who created this key, or `deleted_user` if that user's IDP reference no longer exists.|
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
|keyType|PRODUCTION|
|keyType|SANDBOX|
