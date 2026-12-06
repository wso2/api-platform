<h1 id="wso2-api-portal-and-mcp-hub-key-managers">Key Managers</h1>

## Create a key manager

<a id="opIdcreateKeyManager"></a>

`POST /key-managers`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/key-managers \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Creates a key manager configuration for the organization. If `id` is omitted, the service generates a UUID handle. A supplied `id` that a configuration-declared key manager already claims is rejected with `409`, since both sources share one id space. Accepts either a `application/json` body or a `multipart/form-data` upload with a `keymanager` field containing the KeyManager YAML file. OAuth applications are created directly in the key manager itself, outside the portal — the portal only needs the token endpoint to proxy `client_appKeyMappings` token requests.

> Payload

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

```yaml
displayName: Asgardeo
id: asgardeo-prod
enabled: true
keyType: SANDBOX
tokenEndpoint: https://api.asgardeo.io/t/myorg/oauth2/token
provisioning:
  type: thunderid
  registrationEndpoint: https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register
  authorizeEndpoint: https://api.asgardeo.io/t/myorg/oauth2/authorize
  supportedGrantTypes:
    - client_credentials
  auth:
    method: client_credentials
    clientId: portal-provisioning-app
    clientSecret: pa$$word
    username: string
    password: pa$$word
    scopes:
      - internal_client_management
    resource: string
    headerName: Authorization
    scheme: Bearer
    apiKey: 00aBcDeFgHiJkLmNoPqRsTuVwXyZ

```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:create`, `dp:key_manager:manage`

</aside>

<h3 id="create-a-key-manager-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[KeyManagerRequest](schemas.md#schemakeymanagerrequest)|false|Key manager configuration payload. Submit as `application/json` or as `multipart/form-data` with a `keymanager` field containing a KeyManager YAML file.|

> Example responses
>
> 201 Response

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

<h3 id="create-a-key-manager-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Key manager configuration response.|[KeyManagerResponseSchema](schemas.md#schemakeymanagerresponseschema)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="create-a-key-manager-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string|uri|URL of the created key manager.|

## List key managers

<a id="opIdgetKeyManagers"></a>

`GET /key-managers`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/key-managers \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns key manager configurations for the organization. Admins receive the full configuration for every key manager, including disabled ones; other callers receive the minimal, developer-facing view of enabled key managers only, with no admin credentials. Admin appKeyMappings are never included in the response.

The list merges two sources, distinguished by each item's `source`: entries declared in the portal's deployed configuration (`config`) and records created through this API (`api`). A `config` entry is read-only here — `PUT` and `DELETE` on one answer `409` — and is always reported as enabled.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:read`, `dp:application_key_mapping:read`

</aside>

<h3 id="list-key-managers-parameters">Parameters</h3>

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
      "id": "thunder-local",
      "displayName": "ThunderID",
      "enabled": true,
      "tokenEndpoint": "https://localhost:8090/oauth2/token",
      "source": "config"
    },
    {
      "id": "asgardeo-prod",
      "displayName": "Asgardeo",
      "orgId": "org-12345",
      "enabled": true,
      "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
      "source": "api",
      "createdBy": "alice@example.com",
      "createdAt": "2026-05-07T08:30:00Z",
      "updatedAt": "2026-05-07T08:30:00Z"
    }
  ],
  "count": 2,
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

<h3 id="list-key-managers-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of key manager configurations. Admins receive KeyManagerResponseSchema items; other callers receive the minimal KeyManagerPublicResponseSchema items.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-key-managers-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[anyOf]|false|none|none|

*anyOf*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|[KeyManagerResponseSchema](schemas.md#schemakeymanagerresponseschema)|false|none|Key manager configuration.|
|»»» id|string|false|none|The key manager's handle (unique per org). Not the internal database uuid.|
|»»» displayName|string|false|none|none|
|»»» orgId|string|false|none|none|
|»»» enabled|boolean|false|none|none|
|»»» tokenEndpoint|string(uri)|false|none|none|
|»»» keyType|string|false|none|Which environment this key manager issues keys for. Always present; `PRODUCTION` for a key manager created before this field existed.|
|»»» source|string|false|none|Where this key manager is declared. `config` entries come from the portal's deployed configuration and are read-only through this API — `PUT` and `DELETE` on one answer `409`. `api` entries are stored records, created through this API, and are fully mutable. A `config` entry carries no `orgId` or audit fields, because it is declared per portal in a file rather than created by a user.|
|»»» type|string|false|none|Which built-in driver handles this key manager, fixed when it is created. A DCR driver registers OAuth applications here; `provision` registers nothing, and its applications are created at the identity server and recorded by client id. A key manager with no provisioning configuration resolves to `provision`, which is what the portal actually uses for it — so this is always populated. The accepted values are the drivers shipped in this build.|
|»»» canGenerateKeys|boolean|false|none|Whether `POST /oauth2-keys` can register an OAuth application on this key manager. True for a config-declared entry, and for an `api` entry that has a `provisioning` configuration. False means the key manager is usable for token requests against an application created elsewhere, but the portal cannot create one for you. Equivalent to `type` being anything other than `provision`; retained because it states the consequence directly.|
|»»» provisioning|[KeyManagerProvisioningResponse](schemas.md#schemakeymanagerprovisioningresponse)|false|none|The stored provisioning configuration, with every credential omitted. `hasClientSecret`, `hasPassword` and `hasApiKey` report whether one is held, which is what a form needs in order to offer "leave blank to keep the current value" without ever receiving the value itself. Only the one matching `authMethod` can be true.|
|»»»» type|string|false|none|none|
|»»»» registrationEndpoint|string(uri)|false|none|none|
|»»»» authorizeEndpoint|string(uri)|false|none|none|
|»»»» supportedGrantTypes|[string]|false|none|The configured restriction, when one is set. Omitted entirely when there is none — an empty array would read as "no grant type is permitted".|
|»»»» authMethod|string|false|none|none|
|»»»» headerName|string|false|none|none|
|»»»» scheme|string|false|none|none|
|»»»» clientId|string|false|none|none|
|»»»» username|string|false|none|none|
|»»»» scopes|[string]|false|none|none|
|»»»» resource|string|false|none|none|
|»»»» hasClientSecret|boolean|false|none|none|
|»»»» hasPassword|boolean|false|none|none|
|»»»» hasApiKey|boolean|false|none|none|
|»»» createdBy|string|false|none|Identity of the user who created this key manager, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses and list items, and omitted for a `config` entry, which no user created.|
|»»» updatedBy|string|false|none|Identity of the user who last updated this key manager, or `deleted_user` if that user's IDP reference no longer exists. Present on single-resource GET responses only, omitted on list items.|
|»»» createdAt|string(date-time)|false|none|none|
|»»» updatedAt|string(date-time)|false|none|none|

*or*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|[KeyManagerPublicResponseSchema](schemas.md#schemakeymanagerpublicresponseschema)|false|none|Minimal developer-facing key manager view.|
|»»» id|string|false|none|The key manager's handle (unique per org). Not the internal database uuid.|
|»»» displayName|string|false|none|none|
|»»» tokenEndpoint|string(uri)|false|none|none|
|»»» keyType|string|false|none|The environment keys created here will belong to. Present in the developer-facing view because choosing a key manager is how a developer chooses that.|
|»»» source|string|false|none|Where this key manager is declared. `config` entries come from the portal's deployed configuration and are read-only through this API — `PUT` and `DELETE` on one answer `409`. `api` entries are stored records, created through this API, and are fully mutable. A `config` entry carries no `orgId` or audit fields, because it is declared per portal in a file rather than created by a user.|

*continued*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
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
|source|config|
|source|api|
|authMethod|client_credentials|
|authMethod|basic|
|authMethod|api_key|
|keyType|PRODUCTION|
|keyType|SANDBOX|
|source|config|
|source|api|

## List key managers and the properties each accepts

<a id="opIdgetKeyManagerMetadata"></a>

`GET /key-managers/metadata`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/key-managers/metadata \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Returns one entry per key manager the caller may generate OAuth2 keys on, together with the properties that key manager accepts. An entry's `properties` list is the authority on what `POST /oauth2-keys` will accept for that key manager: a property absent from the list is rejected, and one marked `required` must be supplied. Carries no key manager credentials. Returns an empty list when the organization has no enabled key manager configured.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:metadata_read`, `dp:key_manager:read`, `dp:key_manager:manage`, `dp:application_key_mapping:read`

</aside>

<h3 id="list-key-managers-and-the-properties-each-accepts-parameters">Parameters</h3>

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
      "id": "asgardeo-prod",
      "displayName": "Asgardeo",
      "type": "asgardeo",
      "description": "Asgardeo organization for myorg.",
      "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
      "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
      "properties": [
        {
          "name": "client_name",
          "label": "Application name",
          "description": "Shown to end users on the consent screen.",
          "type": "string",
          "required": true
        },
        {
          "name": "redirect_uris",
          "label": "Callback URLs",
          "description": "Where the key manager sends the user after login. Absolute URIs, no fragment.",
          "type": "string_list",
          "required": true
        },
        {
          "name": "grant_types",
          "label": "Grant types",
          "description": "OAuth2 grants this application may use.",
          "type": "multiselect",
          "required": true,
          "options": [
            {
              "value": "authorization_code",
              "label": "Authorization code"
            },
            {
              "value": "refresh_token",
              "label": "Refresh token"
            },
            {
              "value": "client_credentials",
              "label": "Client credentials"
            }
          ]
        },
        {
          "name": "token_endpoint_auth_method",
          "label": "Client authentication method",
          "description": "How the application authenticates at the token endpoint.",
          "type": "select",
          "required": false,
          "options": [
            {
              "value": "client_secret_basic",
              "label": "Client secret (Basic header)"
            },
            {
              "value": "client_secret_post",
              "label": "Client secret (POST body)"
            },
            {
              "value": "none",
              "label": "Public client (no secret)"
            }
          ]
        }
      ]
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

<h3 id="list-key-managers-and-the-properties-each-accepts-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of key managers available for OAuth2 key generation, each with the property descriptors that drive the key generation form. Empty list when no key manager is configured.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-key-managers-and-the-properties-each-accepts-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» list|[[KeyManagerMetadataResponseSchema](schemas.md#schemakeymanagermetadataresponseschema)]|false|none|[One key manager available for OAuth2 key generation, and the properties it accepts. Carries no key manager credentials — this view is reachable by any caller who may generate a key.]|
|»» id|string|false|none|The key manager's handle, sent back as `keyManagerId` when generating a key. Distinct from `displayName` so the label can change without breaking callers.|
|»» displayName|string|false|none|Display name for the key manager selector.|
|»» keyType|string|false|none|The environment a key created on this key manager will belong to. Present here because this is the listing a developer picks from.|
|»» type|string|false|none|The backend driver handling this key manager. Several key managers may share a type — two Asgardeo organizations, for instance.|
|»» keyCreation|string|false|none|What creating a key on this key manager does. `register` means the portal creates the application and returns credentials the developer has not seen before; `provide` means the application already exists and the developer supplies its client id, with no secret issued. Prefer this over branching on `type`, which is a driver identifier rather than a statement about behaviour.|
|»» description|string|false|none|One-line explanation shown under the display name.|
|»» tokenEndpoint|string(uri)|false|none|The key manager's OAuth2 token endpoint, where a client exchanges the issued `consumerKey` and `consumerSecret` for an access token. Show it alongside the credentials; they are unusable without it.|
|»» authorizeEndpoint|string(uri)|false|none|The key manager's OAuth2 authorization endpoint, where the user is sent to log in and consent. Present only for key managers offering an interactive grant; omitted for one that issues `client_credentials` tokens alone.|
|»» properties|[[KeyManagerPropertyDescriptor](schemas.md#schemakeymanagerpropertydescriptor)]|false|none|Every property this key manager accepts, in render order — RFC 7591 client metadata and key-manager-specific properties in one list. A property absent here is not accepted by this key manager.|
|»»» name|string|true|none|Key the value is sent under in the request's `properties` object. For RFC 7591 client metadata this is the specification's own member name, so it stays snake_case rather than being camelCased.|
|»»» label|string|true|none|Field label shown to the user.|
|»»» description|string|false|none|Explanatory text shown under the input.|
|»»» type|string|true|none|Input widget to render, and the JSON type of the submitted value:<br><br>* `string`, `textarea`, `uri`, `email` — string<br>* `number` — number<br>* `boolean` — boolean<br>* `select` — string, one of `options[].value`<br>* `multiselect` — array of strings drawn from `options[].value`<br>* `string_list` — array of free-text strings|
|»»» options|[[KeyManagerPropertyOption](schemas.md#schemakeymanagerpropertyoption)]|false|none|Allowed values. Present for `select` and `multiselect`, omitted otherwise.|
|»»»» value|string|true|none|Value submitted in the request.|
|»»»» label|string|true|none|Text shown to the user.|
|»»» required|boolean|true|none|Whether the property must always be supplied. A property whose necessity depends on another choice carries `false` here and a `requiredWhen` rule instead. Enforced on submission as well — this is a rendering hint, not the validation boundary.|
|»»» requiredWhen|object|false|none|Conditional requirement: this property must be supplied only when another property's submitted value includes one of `anyOf`. `redirect_uris` is the standard case — RFC 7591 requires it only for a client using a redirect-based grant, so demanding it from a `client_credentials` client would be wrong.<br><br>Present only when `required` is `false`. A renderer that does not understand this field treats the property as optional, which is the safe reading: the key manager remains the authority and rejects a registration that genuinely needed it.|
|»»»» property|string|true|none|Name of the deciding property, from this same `properties` list.|
|»»»» anyOf|[string]|true|none|Values of that property which make this one required. Compared against the submitted value — a single string for `select`, an array for `multiselect` — and satisfied when any one matches.|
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
|keyCreation|register|
|keyCreation|provide|
|type|string|
|type|textarea|
|type|uri|
|type|email|
|type|number|
|type|boolean|
|type|select|
|type|multiselect|
|type|string_list|

## Read a key manager's endpoints from its discovery document

<a id="opIddiscoverKeyManagerEndpoints"></a>

`POST /key-managers/discovery`

> Code samples

```shell

curl -X POST https://localhost:9543/api-portal/api/v0.9/key-managers/discovery \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Fetches an OpenID Provider / OAuth 2.0 Authorization Server metadata document (RFC 8414, usually `.../.well-known/openid-configuration`) and returns the endpoints needed to configure a key manager against that server. Nothing is stored: this fills in a form, and the values are persisted only when the key manager itself is created.

The URL is dialled under the same address policy `POST /key-managers` validates its endpoints against, so a document this can read sits on a host the resulting key manager could also reach. A URL that is refused, unreachable, or does not answer with a usable JSON document is reported as `400` with a generic message — the specific cause is logged internally only, since it would otherwise describe the deployment's own network.

> Payload

```json
{
  "url": "https://api.asgardeo.io/t/myorg/oauth2/token/.well-known/openid-configuration"
}
```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:create`, `dp:key_manager:manage`

</aside>

<h3 id="read-a-key-manager's-endpoints-from-its-discovery-document-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[KeyManagerDiscoveryRequest](schemas.md#schemakeymanagerdiscoveryrequest)|true|none|

> Example responses
>
> 200 Response

```json
{
  "tokenEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/token",
  "authorizeEndpoint": "https://api.asgardeo.io/t/myorg/oauth2/authorize",
  "registrationEndpoint": "https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register"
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

<h3 id="read-a-key-manager's-endpoints-from-its-discovery-document-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|The endpoints read from the discovery document. A field the document does not declare, or declares as something other than an absolute http/https URL, is omitted rather than returned empty.|[KeyManagerDiscoveryResponse](schemas.md#schemakeymanagerdiscoveryresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="read-a-key-manager's-endpoints-from-its-discovery-document-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Get a key manager

<a id="opIdgetKeyManager"></a>

`GET /key-managers/{kmId}`

> Code samples

```shell

curl -X GET https://localhost:9543/api-portal/api/v0.9/key-managers/{kmId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Retrieves a single key manager configuration by ID, whether it is declared in the portal's deployed configuration or stored as a record created through this API. The response's `source` says which.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:read`, `dp:key_manager:manage`

</aside>

<h3 id="get-a-key-manager-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|kmId|path|string|true|The key manager's handle (its `id` in request/response payloads), not the internal database uuid.|

> Example responses
>
> 200 Response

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

<h3 id="get-a-key-manager-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Key manager configuration response.|[KeyManagerResponseSchema](schemas.md#schemakeymanagerresponseschema)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Update a key manager

<a id="opIdupdateKeyManager"></a>

`PUT /key-managers/{kmId}`

> Code samples

```shell

curl -X PUT https://localhost:9543/api-portal/api/v0.9/key-managers/{kmId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Updates an existing key manager configuration. Accepts either a `application/json` body or a `multipart/form-data` upload with a `keymanager` YAML file. Only supplied fields are updated; omitted fields retain their stored values.

Only an `api`-sourced key manager can be updated. One declared in the portal's deployed configuration answers `409`: its definition lives in that configuration, so it is changed there rather than here. Supplying an `id` that a configuration entry already claims is also `409`.

> Payload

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

```yaml
displayName: Asgardeo
id: asgardeo-prod
keyType: SANDBOX
enabled: true
tokenEndpoint: https://api.asgardeo.io/t/myorg/oauth2/token
provisioning:
  type: thunderid
  registrationEndpoint: https://api.asgardeo.io/t/myorg/api/identity/oauth2/dcr/v1.1/register
  authorizeEndpoint: https://api.asgardeo.io/t/myorg/oauth2/authorize
  supportedGrantTypes:
    - client_credentials
  auth:
    method: client_credentials
    clientId: portal-provisioning-app
    clientSecret: pa$$word
    username: string
    password: pa$$word
    scopes:
      - internal_client_management
    resource: string
    headerName: Authorization
    scheme: Bearer
    apiKey: 00aBcDeFgHiJkLmNoPqRsTuVwXyZ

```

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:update`, `dp:key_manager:manage`

</aside>

<h3 id="update-a-key-manager-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[KeyManagerUpdateRequest](schemas.md#schemakeymanagerupdaterequest)|false|Key manager update payload. All fields are optional; only supplied fields are updated. Submit as `application/json` or as `multipart/form-data` with a `keymanager` field containing a KeyManager YAML file.|
|kmId|path|string|true|The key manager's handle (its `id` in request/response payloads), not the internal database uuid.|

> Example responses
>
> 200 Response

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

<h3 id="update-a-key-manager-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Key manager configuration response.|[KeyManagerResponseSchema](schemas.md#schemakeymanagerresponseschema)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Bad request. Validation and other bad-request errors are returned as a standard error object (field-level details, when present, are carried in its `errors` array); some legacy handlers return a message-only object.|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="update-a-key-manager-responseschema">Response Schema</h3>

#### Enumerated Values

|Property|Value|
|---|---|
|status|error|

## Delete a key manager

<a id="opIddeleteKeyManager"></a>

`DELETE /key-managers/{kmId}`

> Code samples

```shell

curl -X DELETE https://localhost:9543/api-portal/api/v0.9/key-managers/{kmId} \
  -H 'Authorization: Bearer {access_token}' \
  -H 'Accept: application/json'

```

Deletes a key manager configuration by ID. Only an `api`-sourced key manager can be deleted; one declared in the portal's deployed configuration answers `409` and is removed by editing that configuration.

### Authentication

<aside class="warning">
This operation requires a <strong>Bearer JWT</strong> access token in the <code>Authorization</code> header.

Required scopes (the token must carry at least one of): `dp:key_manager:delete`, `dp:key_manager:manage`

</aside>

<h3 id="delete-a-key-manager-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|kmId|path|string|true|The key manager's handle (its `id` in request/response payloads), not the internal database uuid.|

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

<h3 id="delete-a-key-manager-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|204|[No Content](https://tools.ietf.org/html/rfc7231#section-6.3.5)|Key manager deleted successfully.|None|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Resource not found.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|The request conflicts with an existing resource.|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error.|[ErrorResponse](schemas.md#schemaerrorresponse)|
