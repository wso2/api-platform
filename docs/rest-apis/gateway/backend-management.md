<h1 id="gateway-controller-management-api-backend-management">Backend Management</h1>

Create, read, update, and delete gateway-wide Backends. A REST API routes to a Backend by naming it in `upstream.main.ref` or `upstream.sandbox.ref`. An API can also route to one through the dynamic-endpoint policy.

## Create a global backend

<a id="opIdcreateBackend"></a>

`POST /backends`

> Code samples

```shell

curl -X POST http://localhost:9090/api/management/v1/backends \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Add a gateway-wide Backend. The gateway turns it into an Envoy cluster, `backend_<name>_<revision>`. A REST API routes to the Backend when its `upstream.main.ref` or `upstream.sandbox.ref` names it, and an API routes to it through the dynamic-endpoint policy when `targetUpstream` names it. A GraphQL API, and an Agent with no upstream definitions, has one fixed upstream, so a policy can't route its requests to a Backend. Deploying a REST API whose upstream names a Backend that doesn't exist is refused (`400`), so create the Backend first; an API saved as undeployed isn't checked. Changing the Backend later needs no change to those APIs. An API's own upstream definition comes first: when the API has one of the same name, its upstream and `targetUpstream` name that definition, so creating the Backend doesn't change where the API sends its requests. A templated Backend, whose endpoint host has a placeholder, is reached only through a custom policy that supplies a valid key for the request. A REST API whose upstream names a templated Backend deploys with a `BACKEND_TEMPLATED` warning. Requests that use that upstream (main or sandbox) get `503`, unless a custom policy routes them to the Backend with a valid key; requests that use the API's other upstream are not affected. Each change to the Backend's endpoints, weights, base path, TLS settings or timeout is a new revision with its own cluster. The Backends of one gateway reach the policy engine together, and that configuration must stay under 8 MiB: a create or update that would take it over is refused (`400` on `spec`).

> Payload

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": {
    "name": "tenant-a",
    "labels": {
      "team": "orders"
    }
  },
  "spec": {
    "displayName": "Orders backend for tenant A",
    "basePath": "/v1",
    "endpoints": [
      {
        "url": "http://orders-tenant-a:9080"
      }
    ],
    "timeout": {
      "connect": "2s"
    }
  }
}
```

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`

</aside>

<h3 id="create-a-global-backend-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[BackendRequest](schemas.md#schemabackendrequest)|true|none|

> Example responses
>
> 201 Response

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": {
    "name": "tenant-a",
    "labels": {
      "team": "orders"
    }
  },
  "spec": {
    "displayName": "Orders backend for tenant A",
    "basePath": "/v1",
    "endpoints": [
      {
        "url": "http://orders-tenant-a:9080"
      }
    ],
    "timeout": {
      "connect": "2s"
    }
  },
  "status": {
    "id": "tenant-a",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z"
  }
}
```

<h3 id="create-a-global-backend-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Backend created successfully|[Backend](schemas.md#schemabackend)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict - a Backend with the same name already exists|[ErrorResponse](schemas.md#schemaerrorresponse)|
|413|[Payload Too Large](https://tools.ietf.org/html/rfc7231#section-6.5.11)|Request body exceeds the maximum allowed size (256 KiB)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|
|503|[Service Unavailable](https://tools.ietf.org/html/rfc7231#section-6.6.4)|Global Backends are not available on this gateway, because its storage cannot hold them|[ErrorResponse](schemas.md#schemaerrorresponse)|

### Response Headers

|Status|Header|Type|Format|Description|
|---|---|---|---|---|
|201|Location|string||Path of the created Backend, `/backends/{name}` under the management API's base path.|

## List global backends

<a id="opIdlistBackends"></a>

`GET /backends`

> Code samples

```shell

curl -X GET http://localhost:9090/api/management/v1/backends \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

List the gateway-wide Backends. Developers can read them to see the names their APIs can route to.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

> Example responses
>
> 200 Response

```json
{
  "status": "success",
  "count": 1,
  "backends": [
    {
      "apiVersion": "gateway.choreolabs.com/v1",
      "kind": "Backend",
      "metadata": {
        "name": "tenant-a",
        "labels": {
          "team": "orders"
        }
      },
      "spec": {
        "displayName": "Orders backend for tenant A",
        "basePath": "/v1",
        "endpoints": [
          {
            "url": "http://orders-tenant-a:9080"
          }
        ],
        "timeout": {
          "connect": "2s"
        }
      },
      "status": {
        "id": "tenant-a",
        "state": "deployed",
        "createdAt": "2026-04-24T07:21:13Z",
        "updatedAt": "2026-04-24T07:21:13Z"
      }
    }
  ]
}
```

<h3 id="list-global-backends-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of Backends|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|
|503|[Service Unavailable](https://tools.ietf.org/html/rfc7231#section-6.6.4)|Global Backends are not available on this gateway, because its storage cannot hold them|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-global-backends-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» status|string|false|none|none|
|» count|integer|false|none|none|
|» backends|[allOf]|false|none|none|

*allOf*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|[BackendRequest](schemas.md#schemabackendrequest)|false|none|none|
|»»» apiVersion|string|true|none|Backend specification version|
|»»» kind|string|true|none|Resource kind|
|»»» metadata|[Metadata](schemas.md#schemametadata)|true|none|none|
|»»»» name|string|true|none|Unique handle for the resource|
|»»»» labels|object|false|none|Labels are key-value pairs for organizing and selecting APIs. Keys must not contain spaces.|
|»»»»» **additionalProperties**|string|false|none|none|
|»»»» annotations|object|false|none|Annotations are arbitrary non-identifying metadata. Use domain-prefixed keys.|
|»»»»» **additionalProperties**|string|false|none|none|
|»»» spec|[BackendConfiguration](schemas.md#schemabackendconfiguration)|true|none|A gateway-wide backend. It carries the fields of an `upstreamDefinitions` entry, with its target URLs under `endpoints`. `metadata.name` names it: 3 to 40 characters matching `^[a-z0-9]+(-[a-z0-9]+)*$` (lowercase letters and digits, with single hyphens between them); an API's `upstream.main.ref` and `upstream.sandbox.ref`, and dynamic-endpoint's `targetUpstream`, refer to a Backend by it. `metadata.labels` are optional, for organizing Backends. Routing by name, through an upstream `ref` or `targetUpstream`, does not read them; a custom policy can read them to choose a Backend.|
|»»»» displayName|string|false|none|Human-readable name|
|»»»» description|string|false|none|Free-form description|
|»»»» basePath|string|false|none|Base path prefixed to every request routed to this Backend, after the API context is stripped. Must start with `/`, must not end with `/`, and holds path characters only (`?`, `#` and spaces are refused); omit for root.|
|»»»» timeout|[UpstreamTimeout](schemas.md#schemaupstreamtimeout)|false|none|Timeout configuration for upstream requests|
|»»»»» connect|string|false|none|Connection timeout duration (e.g., "5s", "500ms")|
|»»»» endpoints|[object]|true|none|The Backend's endpoint URLs, with optional weights for load balancing. All endpoints of a Backend must use the same scheme, all `http://` or all `https://`, with or without `tls`; a Backend carrying `tls` must use `https://`. A templated Backend has a single endpoint whose host contains one placeholder, such as `{env}`, which each request fills with the key a custom policy computes; the dynamic-endpoint policy supplies no key.|
|»»»»» url|string|true|none|Backend URL (host and port only, path comes from `basePath`). For a templated Backend, one placeholder sits in the host's first label, between optional fixed text, followed by at least one fixed label, for example `https://api-{env}.example.com`. The Backend's author names the placeholder: a lowercase letter, then up to 31 lowercase letters, digits or underscores, in braces. The key that fills it is one lowercase DNS label, so every host the Backend reaches ends in the template's fixed domain. The expanded host must still be a valid DNS name, with a first label of at most 63 characters and at most 253 characters in all; a request whose key makes it longer gets `503`.|
|»»»»» weight|integer|false|none|Relative weight of this endpoint, from 0 to 100. Omitted or 0 counts as 1. The gateway gives this weight to each address its DNS lookup returns for the endpoint's host name, which are the name's IPv4 addresses, or its IPv6 addresses when it has none, and spreads requests across all of the Backend's addresses in proportion to their weights. Of two endpoints with the same weight, one whose name has two IPv4 addresses gets about twice the requests of one whose name has one.|
|»»»» tls|object|false|none|Optional mutual-TLS presentation and trust for this backend, with the same keys as an `upstreamDefinitions` entry: `identity`, `trustedCAs` and `verifyHostName`. Every endpoint of a Backend carrying `tls` must use `https://`. Unknown keys are rejected.|

*and*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|object|false|none|none|
|»»» status|[ResourceStatus](schemas.md#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses. `status.id` is the Backend's `metadata.name`. Create and update responses add `status.warnings` when the Backend's `tls` settings warrant one, and an update's when it makes templated a Backend that deployed REST APIs use as their own upstream.|
|»»»» id|string|false|none|Unique identifier assigned by the server (equal to metadata.name)|
|»»»» state|string|false|none|Desired deployment state reported by the server|
|»»»» createdAt|string(date-time)|false|none|Timestamp when the resource was first created (UTC)|
|»»»» updatedAt|string(date-time)|false|none|Timestamp when the resource was last updated (UTC)|
|»»»» deployedAt|string(date-time)|false|none|Timestamp when the resource was last deployed (omitted when undeployed)|
|»»»» warnings|[[Warning](schemas.md#schemawarning)]|false|read-only|Non-fatal deploy-time findings (e.g. a policy's parameters resolved to something other than what was written, such as an omitted accept list inheriting the whole client-CA pool). Present only when non-empty.|
|»»»»» code|string|false|none|none|
|»»»»» field|string|false|none|none|
|»»»»» message|string|false|none|none|

#### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.choreolabs.com/v1|
|kind|Backend|
|state|deployed|
|state|undeployed|
|code|MTLS_ACCEPT_INHERITS_POOL|
|code|MTLS_ACCEPT_UNNARROWED|
|code|MTLS_AUTH_NOT_FIRST|
|code|MTLS_ACCEPT_NAMES_RELAY_AUTHORITY|
|code|MTLS_THUMBPRINT_NORMALISED|
|code|HEADER_CERT_BYPASS_ACTIVE|
|code|MTLS_HOSTNAME_NOT_SCOPED|
|code|TLS_VERIFY_HOSTNAME_DISABLED|
|code|TLS_IDENTITY_EXPIRED|
|code|TLS_NO_TRUST_SOURCE|
|code|BACKEND_TEMPLATED|

## Get a global backend

<a id="opIdgetBackendById"></a>

`GET /backends/{id}`

> Code samples

```shell

curl -X GET http://localhost:9090/api/management/v1/backends/{id} \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

Get a gateway-wide Backend by its name.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

<h3 id="get-a-global-backend-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|The Backend name (metadata.name)|

> Example responses
>
> 200 Response

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": {
    "name": "tenant-a",
    "labels": {
      "team": "orders"
    }
  },
  "spec": {
    "displayName": "Orders backend for tenant A",
    "basePath": "/v1",
    "endpoints": [
      {
        "url": "http://orders-tenant-a:9080"
      }
    ],
    "timeout": {
      "connect": "2s"
    }
  },
  "status": {
    "id": "tenant-a",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z"
  }
}
```

<h3 id="get-a-global-backend-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Backend details|[Backend](schemas.md#schemabackend)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Backend not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|
|503|[Service Unavailable](https://tools.ietf.org/html/rfc7231#section-6.6.4)|Global Backends are not available on this gateway, because its storage cannot hold them|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Update a global backend

<a id="opIdupdateBackend"></a>

`PUT /backends/{id}`

> Code samples

```shell

curl -X PUT http://localhost:9090/api/management/v1/backends/{id} \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Update a gateway-wide Backend. A change to its endpoints, weights, base path, TLS settings or timeout is a new revision: the gateway adds the new revision's cluster next to the previous one, switches the record the policy engine reads (name, cluster, base path and labels) to it, and only then removes the previous cluster, so a request never pairs one revision's base path with another's endpoints. The gateway sends each step without waiting for Envoy or the policy engine to apply the one before, so a request can name a cluster the router doesn't hold: the new one, when the policy engine applies the new record before Envoy adds its cluster, or the previous one, when Envoy removes it before the policy engine stops routing to it. Such a request gets the router's own 503 (response flag NC). How long this can last depends on how quickly Envoy and the policy engine apply configuration; the gateway sets no bound on it. A change to labels alone updates the record only. The APIs that route to the Backend pick up the change without being edited or redeployed. An update that gives the endpoint host a placeholder makes the Backend templated. It is not refused while deployed REST APIs use the Backend as their own upstream (`upstream.main.ref` or `upstream.sandbox.ref`); the response then carries a `BACKEND_TEMPLATED` warning for each such API, and requests that use that upstream get `503` unless a custom policy routes them to the Backend with a valid key.

> Payload

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": {
    "name": "tenant-a",
    "labels": {
      "team": "orders"
    }
  },
  "spec": {
    "displayName": "Orders backend for tenant A",
    "basePath": "/v1",
    "endpoints": [
      {
        "url": "http://orders-tenant-a:9080"
      }
    ],
    "timeout": {
      "connect": "2s"
    }
  }
}
```

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`

</aside>

<h3 id="update-a-global-backend-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|The Backend name (metadata.name)|
|body|body|[BackendRequest](schemas.md#schemabackendrequest)|true|none|

> Example responses
>
> 200 Response

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": {
    "name": "tenant-a",
    "labels": {
      "team": "orders"
    }
  },
  "spec": {
    "displayName": "Orders backend for tenant A",
    "basePath": "/v1",
    "endpoints": [
      {
        "url": "http://orders-tenant-a:9080"
      }
    ],
    "timeout": {
      "connect": "2s"
    }
  },
  "status": {
    "id": "tenant-a",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z"
  }
}
```

<h3 id="update-a-global-backend-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Backend updated successfully|[Backend](schemas.md#schemabackend)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Backend not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|413|[Payload Too Large](https://tools.ietf.org/html/rfc7231#section-6.5.11)|Request body exceeds the maximum allowed size (256 KiB)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|
|503|[Service Unavailable](https://tools.ietf.org/html/rfc7231#section-6.6.4)|Global Backends are not available on this gateway, because its storage cannot hold them|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Delete a global backend

<a id="opIddeleteBackend"></a>

`DELETE /backends/{id}`

> Code samples

```shell

curl -X DELETE http://localhost:9090/api/management/v1/backends/{id} \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

Delete a gateway-wide Backend. The gateway refuses the delete with `409` while a deployed API names the Backend as a fixed target, in dynamic-endpoint's `targetUpstream` or in the API's own `upstream.main.ref` or `upstream.sandbox.ref`, and has no upstream definition of that name. It also refuses the delete with `409` while a deployed API can't be read, for example because a secret its templates name no longer exists, since the gateway then can't tell whether that API names the Backend; the response names the API to fix or undeploy first. Once the policy engine applies the withdrawal of the Backend's record, a request that a custom policy routes to the deleted Backend by a name it chooses per request no longer reaches its endpoints, and gets `503` unless the policy routes it elsewhere. If sending the withdrawal fails, the delete still succeeds and the gateway controller logs "Failed to publish backend records to the policy engine". The Backend's record and cluster then stay in service until the gateway next sends the policy engine its Backend records: after the next create, update or delete of any Backend, or a restart of the gateway controller.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`

</aside>

<h3 id="delete-a-global-backend-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|The Backend name (metadata.name)|

> Example responses
>
> 200 Response

```json
{
  "status": "success",
  "message": "Backend deleted successfully",
  "id": "tenant-a"
}
```

<h3 id="delete-a-global-backend-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Backend deleted successfully|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Backend not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict - the Backend is the fixed target of deployed APIs, or a deployed API can't be read to check|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|
|503|[Service Unavailable](https://tools.ietf.org/html/rfc7231#section-6.6.4)|Global Backends are not available on this gateway, because its storage cannot hold them|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="delete-a-global-backend-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» status|string|false|none|none|
|» message|string|false|none|none|
|» id|string|false|none|none|
