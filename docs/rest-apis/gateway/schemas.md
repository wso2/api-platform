# Schemas

## ResourceStatus

<a id="schemaresourcestatus"></a>
<a id="schema_ResourceStatus"></a>
<a id="tocSresourcestatus"></a>
<a id="tocsresourcestatus"></a>

```json
{
  "id": "reading-list-api-v1.0",
  "state": "deployed",
  "createdAt": "2026-04-24T07:21:13Z",
  "updatedAt": "2026-04-24T07:21:13Z",
  "deployedAt": "2026-04-24T07:21:13Z",
  "warnings": [
    {
      "code": "TLS_VERIFY_HOSTNAME_DISABLED",
      "field": "spec.upstreamDefinitions[0].tls.verifyHostName",
      "message": "hostname verification is disabled for this upstream; the backend certificate's name is not checked against the target host"
    }
  ]
}

```

Server-managed lifecycle information for a resource

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|Unique identifier assigned by the server (equal to metadata.name)|
|state|string|false|none|Desired deployment state reported by the server|
|createdAt|string(date-time)|false|none|Timestamp when the resource was first created (UTC)|
|updatedAt|string(date-time)|false|none|Timestamp when the resource was last updated (UTC)|
|deployedAt|string(date-time)|false|none|Timestamp when the resource was last deployed (omitted when undeployed)|
|warnings|[[Warning](#schemawarning)]|false|read-only|Non-fatal deploy-time findings (e.g. a policy's parameters resolved to something other than what was written, such as an omitted accept list inheriting the whole client-CA pool). Present only when non-empty.|

##### Enumerated Values

|Property|Value|
|---|---|
|state|deployed|
|state|undeployed|

## Warning

<a id="schemawarning"></a>
<a id="schema_Warning"></a>
<a id="tocSwarning"></a>
<a id="tocswarning"></a>

```json
{
  "code": "TLS_VERIFY_HOSTNAME_DISABLED",
  "field": "spec.upstreamDefinitions[0].tls.verifyHostName",
  "message": "hostname verification is disabled for this upstream; the backend certificate's name is not checked against the target host"
}

```

A non-fatal, deploy-time finding attached to a resource's status.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|code|string|false|none|none|
|field|string|false|none|none|
|message|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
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

## RestAPIRequest

<a id="schemarestapirequest"></a>
<a id="schema_RestAPIRequest"></a>
<a id="tocSrestapirequest"></a>
<a id="tocsrestapirequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "RestApi",
  "metadata": {
    "name": "reading-list-api-v1.0"
  },
  "spec": {
    "displayName": "Reading-List-API",
    "version": "v1.0",
    "context": "/reading-list/$version",
    "upstream": {
      "main": {
        "url": "https://apis.bijira.dev/samples/reading-list-api-service/v1.0"
      }
    },
    "policies": [
      {
        "name": "set-headers",
        "version": "v1",
        "params": {
          "request": {
            "headers": [
              {
                "name": "x-wso2-apip-gateway-version",
                "value": "v1.0.0"
              }
            ]
          },
          "response": {
            "headers": [
              {
                "name": "x-environment",
                "value": "development"
              }
            ]
          }
        }
      }
    ],
    "operations": [
      {
        "method": "GET",
        "path": "/books"
      },
      {
        "method": "POST",
        "path": "/books"
      },
      {
        "method": "GET",
        "path": "/books/{id}"
      },
      {
        "method": "PUT",
        "path": "/books/{id}"
      },
      {
        "method": "DELETE",
        "path": "/books/{id}"
      }
    ]
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|API specification version|
|kind|string|true|none|API type|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[APIConfigData](#schemaapiconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|RestApi|

## RestAPI

<a id="schemarestapi"></a>
<a id="schema_RestAPI"></a>
<a id="tocSrestapi"></a>
<a id="tocsrestapi"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "RestApi",
  "metadata": {
    "name": "reading-list-api-v1.0"
  },
  "spec": {
    "displayName": "Reading-List-API",
    "version": "v1.0",
    "context": "/reading-list/$version",
    "upstream": {
      "main": {
        "url": "https://apis.bijira.dev/samples/reading-list-api-service/v1.0"
      }
    },
    "policies": [
      {
        "name": "set-headers",
        "version": "v1",
        "params": {
          "request": {
            "headers": [
              {
                "name": "x-wso2-apip-gateway-version",
                "value": "v1.0.0"
              }
            ]
          },
          "response": {
            "headers": [
              {
                "name": "x-environment",
                "value": "development"
              }
            ]
          }
        }
      }
    ],
    "operations": [
      {
        "method": "GET",
        "path": "/books"
      },
      {
        "method": "POST",
        "path": "/books"
      },
      {
        "method": "GET",
        "path": "/books/{id}"
      },
      {
        "method": "PUT",
        "path": "/books/{id}"
      },
      {
        "method": "DELETE",
        "path": "/books/{id}"
      }
    ]
  },
  "status": {
    "id": "reading-list-api-v1.0",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z",
    "deployedAt": "2026-04-24T07:21:13Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[RestAPIRequest](#schemarestapirequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## Metadata

<a id="schemametadata"></a>
<a id="schema_Metadata"></a>
<a id="tocSmetadata"></a>
<a id="tocsmetadata"></a>

```json
{
  "name": "reading-list-api-v1.0",
  "labels": {
    "environment": "production",
    "team": "backend",
    "version": "v1"
  },
  "annotations": {
    "gateway.api-platform.wso2.com/project-id": "019d953f-d386-7a64-aa92-1869a28292e0"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Unique handle for the resource|
|labels|object|false|none|Labels are key-value pairs for organizing and selecting APIs. Keys must not contain spaces.|
|» **additionalProperties**|string|false|none|none|
|annotations|object|false|none|Annotations are arbitrary non-identifying metadata. Use domain-prefixed keys.|
|» **additionalProperties**|string|false|none|none|

## APIConfigData

<a id="schemaapiconfigdata"></a>
<a id="schema_APIConfigData"></a>
<a id="tocSapiconfigdata"></a>
<a id="tocsapiconfigdata"></a>

```json
{
  "displayName": "Reading List API",
  "version": "v1.0",
  "context": "/reading-list/$version",
  "upstreamDefinitions": [
    {
      "name": "my-upstream-1",
      "basePath": "/api/v2",
      "timeout": {
        "connect": "5s"
      },
      "upstreams": [
        {
          "url": "http://prod-backend-1:5000",
          "weight": 80
        }
      ],
      "tls": {
        "identity": "partner-identity",
        "trustedCAs": [
          "partner-ca"
        ],
        "verifyHostName": true
      }
    }
  ],
  "upstream": {
    "main": {
      "url": "http://prod-backend:5000/api/v2",
      "ref": "string",
      "hostRewrite": "auto",
      "tls": {}
    },
    "sandbox": {
      "url": "http://prod-backend:5000/api/v2",
      "ref": "string",
      "hostRewrite": "auto",
      "tls": {}
    }
  },
  "vhosts": {
    "main": "api.example.com;docs.example.com;*.example.com",
    "sandbox": "sandbox-api.example.com"
  },
  "subscriptionPlans": [
    "Gold",
    "Silver"
  ],
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  },
  "operations": [
    {
      "method": "GET",
      "path": "/books/{id}",
      "match": {
        "method": "GET",
        "path": {
          "value": "/books/{id}",
          "type": "Exact"
        },
        "headers": [
          {
            "name": "version",
            "value": "one",
            "type": "Exact"
          }
        ]
      },
      "policies": [
        {
          "name": "cors",
          "version": "v1",
          "executionCondition": "request.metadata[authenticated] != true",
          "params": {}
        }
      ],
      "faultPolicies": [
        {
          "name": "cors",
          "version": "v1",
          "executionCondition": "request.metadata[authenticated] != true",
          "params": {}
        }
      ],
      "resilience": {
        "timeout": "15s",
        "idleTimeout": "0s"
      }
    }
  ],
  "deploymentState": "deployed"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable API name (must be URL-friendly - only letters, numbers, spaces, hyphens, underscores, and dots allowed)|
|version|string|true|none|Semantic version of the API|
|context|string|true|none|Base path for all API routes (must start with /, no trailing slash). Use $version to embed the version in the path (e.g., /reading-list/$version resolves to /reading-list/v1.0).|
|upstreamDefinitions|[[UpstreamDefinition](#schemaupstreamdefinition)]|false|none|List of reusable upstream definitions with optional timeout configurations|
|upstream|object|true|none|API-level upstream configuration|
|» main|[Upstream](#schemaupstream)|true|none|Upstream backend configuration (single target or reference)|
|» sandbox|[Upstream](#schemaupstream)|false|none|Upstream backend configuration (single target or reference)|
|vhosts|object|false|none|Custom virtual hosts/domains for the API|
|» main|string|true|none|Custom virtual host(s)/domain(s) for production traffic. One or more hostnames<br>separated by ';' — each hostname serves the main upstream (e.g. when a Gateway API<br>HTTPRoute attaches to multiple listener hostnames). The first entry is the primary<br>vhost. Each hostname may be a wildcard such as *.example.com.|
|» sandbox|string|false|none|Custom virtual host/domain for sandbox traffic|
|subscriptionPlans|[string]|false|none|List of subscription plan names available for this API|
|policies|[[Policy](#schemapolicy)]|false|none|List of API-level policies applied to all operations unless overridden|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when a request fails, over the error response. Applies to every operation.<br><br>Each entry is labelled with the source of the failure, so an entry that should see only some failures narrows with executionCondition.|
|resilience|[Resilience](#schemaresilience)|false|none|Backend/route timeout configuration. Maps to Envoy RouteAction timeouts. Can be set at the API level (applies to all routes) and/or the operation level (applies to that operation's route). When set at both levels, the operation-level value takes precedence. When unset, the gateway's global route timeout defaults apply.|
|operations|[[Operation](#schemaoperation)]|true|none|List of HTTP operations/routes|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the API is removed from router traffic but configuration, API keys, and policies are preserved for potential redeployment.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## GraphQLAPIConfigData

<a id="schemagraphqlapiconfigdata"></a>
<a id="schema_GraphQLAPIConfigData"></a>
<a id="tocSgraphqlapiconfigdata"></a>
<a id="tocsgraphqlapiconfigdata"></a>

```json
{
  "displayName": "Countries GraphQL API",
  "version": "v1.0",
  "context": "/countries/$version/graphql",
  "upstream": {
    "main": {
      "url": "http://prod-backend:5000/api/v2",
      "ref": "string",
      "hostRewrite": "auto",
      "tls": {}
    },
    "sandbox": {
      "url": "http://prod-backend:5000/api/v2",
      "ref": "string",
      "hostRewrite": "auto",
      "tls": {}
    }
  },
  "subscriptionPlans": [
    "Gold",
    "Silver"
  ],
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "deploymentState": "deployed"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable API name (must be URL-friendly - only letters, numbers, spaces, hyphens, underscores, and dots allowed)|
|version|string|true|none|Semantic version of the API. Both major-only (v1) and major.minor (v1.0) forms are accepted.|
|context|string|true|none|Base path for the single GraphQL endpoint (must start with /, no trailing slash). Use $version to embed the version in the path (e.g., /countries/$version resolves to /countries/v1.0). A GraphQLApi always exposes exactly one POST route at this path — there is no per-operation path list. Suggested (not enforced) convention: end the path with /graphql, matching how most standalone GraphQL servers name their single endpoint (e.g. /countries/$version/graphql) — this is not validated or required.|
|upstream|object|true|none|API-level upstream configuration. A GraphQLApi has exactly one logical endpoint (no per-operation paths), so upstream.main.url is the single GraphQL endpoint to proxy to. Only a direct inline url is supported — GraphQLAPIConfigData has no upstreamDefinitions list, so upstream.ref (used by RestApi to reference a predefined upstreamDefinition) cannot be resolved and is rejected.|
|» main|[Upstream](#schemaupstream)|true|none|Upstream backend configuration (single target or reference)|
|» sandbox|[Upstream](#schemaupstream)|false|none|Upstream backend configuration (single target or reference)|
|subscriptionPlans|[string]|false|none|List of subscription plan names available for this API|
|policies|[[Policy](#schemapolicy)]|false|none|List of policies applied to the GraphQL route(s). A GraphQLApi has<br>no operations[] list to add an explicit `OPTIONS` entry to the way<br>a RestApi does, so when a `cors` policy is attached, the gateway<br>synthesizes an OPTIONS route for the same path itself, sharing this<br>same policy chain — this is what lets `cors` (and every other<br>policy in this list, in declared order) answer a browser's<br>preflight request.|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the API is removed from router traffic but configuration, API keys, and policies are preserved for potential redeployment.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## GraphQLAPIRequest

<a id="schemagraphqlapirequest"></a>
<a id="schema_GraphQLAPIRequest"></a>
<a id="tocSgraphqlapirequest"></a>
<a id="tocsgraphqlapirequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "GraphQLApi",
  "metadata": {
    "name": "countries-graphql-api-v1.0"
  },
  "spec": {
    "displayName": "Countries-GraphQL-API",
    "version": "v1.0",
    "context": "/countries/$version/graphql",
    "upstream": {
      "main": {
        "url": "https://countries.trevorblades.com/graphql"
      }
    },
    "policies": [
      {
        "name": "jwt-auth",
        "version": "v1"
      }
    ]
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|API specification version|
|kind|string|true|none|API type|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[GraphQLAPIConfigData](#schemagraphqlapiconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|GraphQLApi|

## GraphQLAPI

<a id="schemagraphqlapi"></a>
<a id="schema_GraphQLAPI"></a>
<a id="tocSgraphqlapi"></a>
<a id="tocsgraphqlapi"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "GraphQLApi",
  "metadata": {
    "name": "countries-graphql-api-v1.0"
  },
  "spec": {
    "displayName": "Countries-GraphQL-API",
    "version": "v1.0",
    "context": "/countries/$version/graphql",
    "upstream": {
      "main": {
        "url": "https://countries.trevorblades.com/graphql"
      }
    },
    "policies": [
      {
        "name": "jwt-auth",
        "version": "v1"
      }
    ]
  },
  "status": {
    "id": "countries-graphql-api-v1.0",
    "state": "deployed",
    "createdAt": "2026-08-11T10:00:00Z",
    "updatedAt": "2026-08-11T10:00:00Z",
    "deployedAt": "2026-08-11T10:00:00Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[GraphQLAPIRequest](#schemagraphqlapirequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## UpstreamDefinition

<a id="schemaupstreamdefinition"></a>
<a id="schema_UpstreamDefinition"></a>
<a id="tocSupstreamdefinition"></a>
<a id="tocsupstreamdefinition"></a>

```json
{
  "name": "my-upstream-1",
  "basePath": "/api/v2",
  "timeout": {
    "connect": "5s"
  },
  "upstreams": [
    {
      "url": "http://prod-backend-1:5000",
      "weight": 80
    }
  ],
  "tls": {
    "identity": "partner-identity",
    "trustedCAs": [
      "partner-ca"
    ],
    "verifyHostName": true
  }
}

```

Reusable upstream configuration with optional timeout and load balancing settings

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Unique identifier for this upstream definition|
|basePath|string|false|none|Base path prefix for all endpoints in this upstream (e.g., /api/v2). All requests to this upstream will have this path prepended. Must start with '/' and must not end with '/'; omit for root.|
|timeout|[UpstreamTimeout](#schemaupstreamtimeout)|false|none|Timeout configuration for upstream requests|
|upstreams|[object]|true|none|List of backend targets with optional weights for load balancing|
|» url|string(uri)|true|none|Backend URL (host and port only, path comes from basePath)|
|» weight|integer|false|none|Relative weight for load balancing across multiple upstream targets. Reserved for future multi-target load balancing; not applied yet (only the first target is currently used).|
|tls|object|false|none|Optional mutual-TLS presentation and trust for this backend. `identity` (string) names a gateway identity — a certificate uploaded to POST /certificates with usage: identity — to present on the connection. `trustedCAs` (array of string) lists usage: upstream certificates to trust for this backend in place of the gateway-wide trust bundle; omit to use the gateway bundle. `verifyHostName` (boolean, default true) controls SAN/hostname verification against the target. Every target in a definition carrying `tls` must use https://. Unknown keys are rejected at deploy time.|

## BackendRequest

<a id="schemabackendrequest"></a>
<a id="schema_BackendRequest"></a>
<a id="tocSbackendrequest"></a>
<a id="tocsbackendrequest"></a>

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

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Backend specification version|
|kind|string|true|none|Resource kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[BackendConfiguration](#schemabackendconfiguration)|true|none|A gateway-wide backend. It carries the fields of an `upstreamDefinitions` entry, with its target URLs under `endpoints`. `metadata.name` names it: 3 to 40 characters matching `^[a-z0-9]+(-[a-z0-9]+)*$` (lowercase letters and digits, with single hyphens between them); an API's `upstream.main.ref` and `upstream.sandbox.ref`, and dynamic-endpoint's `targetUpstream`, refer to a Backend by it. `metadata.labels` are optional, for organizing Backends. Routing by name, through an upstream `ref` or `targetUpstream`, does not read them; a custom policy can read them to choose a Backend.|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.choreolabs.com/v1|
|kind|Backend|

## Backend

<a id="schemabackend"></a>
<a id="schema_Backend"></a>
<a id="tocSbackend"></a>
<a id="tocsbackend"></a>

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

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[BackendRequest](#schemabackendrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses. `status.id` is the Backend's `metadata.name`. Create and update responses add `status.warnings` when the Backend's `tls` settings warrant one, and an update's when it makes templated a Backend that deployed REST APIs use as their own upstream.|

## BackendConfiguration

<a id="schemabackendconfiguration"></a>
<a id="schema_BackendConfiguration"></a>
<a id="tocSbackendconfiguration"></a>
<a id="tocsbackendconfiguration"></a>

```json
{
  "displayName": "Billing backend (EU)",
  "basePath": "/v2",
  "timeout": {
    "connect": "2s"
  },
  "endpoints": [
    {
      "url": "https://billing-eu-1.internal.example.com:8443",
      "weight": 70
    },
    {
      "url": "https://billing-eu-2.internal.example.com:8443",
      "weight": 30
    }
  ],
  "tls": {
    "identity": "gateway-billing",
    "trustedCAs": [
      "billing-ca"
    ],
    "verifyHostName": true
  }
}

```

A gateway-wide backend. It carries the fields of an `upstreamDefinitions` entry, with its target URLs under `endpoints`. `metadata.name` names it: 3 to 40 characters matching `^[a-z0-9]+(-[a-z0-9]+)*$` (lowercase letters and digits, with single hyphens between them); an API's `upstream.main.ref` and `upstream.sandbox.ref`, and dynamic-endpoint's `targetUpstream`, refer to a Backend by it. `metadata.labels` are optional, for organizing Backends. Routing by name, through an upstream `ref` or `targetUpstream`, does not read them; a custom policy can read them to choose a Backend.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|false|none|Human-readable name|
|description|string|false|none|Free-form description|
|basePath|string|false|none|Base path prefixed to every request routed to this Backend, after the API context is stripped. Must start with `/`, must not end with `/`, and holds path characters only (`?`, `#` and spaces are refused); omit for root.|
|timeout|[UpstreamTimeout](#schemaupstreamtimeout)|false|none|Timeout configuration for upstream requests|
|endpoints|[object]|true|none|The Backend's endpoint URLs, with optional weights for load balancing. All endpoints of a Backend must use the same scheme, all `http://` or all `https://`, with or without `tls`; a Backend carrying `tls` must use `https://`. A templated Backend has a single endpoint whose host contains one placeholder, such as `{env}`, which each request fills with the key a custom policy computes; the dynamic-endpoint policy supplies no key.|
|» url|string|true|none|Backend URL (host and port only, path comes from `basePath`). For a templated Backend, one placeholder sits in the host's first label, between optional fixed text, followed by at least one fixed label, for example `https://api-{env}.example.com`. The Backend's author names the placeholder: a lowercase letter, then up to 31 lowercase letters, digits or underscores, in braces. The key that fills it is one lowercase DNS label, so every host the Backend reaches ends in the template's fixed domain. The expanded host must still be a valid DNS name, with a first label of at most 63 characters and at most 253 characters in all; a request whose key makes it longer gets `503`.|
|» weight|integer|false|none|Relative weight of this endpoint, from 0 to 100. Omitted or 0 counts as 1. The gateway gives this weight to each address its DNS lookup returns for the endpoint's host name, which are the name's IPv4 addresses, or its IPv6 addresses when it has none, and spreads requests across all of the Backend's addresses in proportion to their weights. Of two endpoints with the same weight, one whose name has two IPv4 addresses gets about twice the requests of one whose name has one.|
|tls|object|false|none|Optional mutual-TLS presentation and trust for this backend, with the same keys as an `upstreamDefinitions` entry: `identity`, `trustedCAs` and `verifyHostName`. Every endpoint of a Backend carrying `tls` must use `https://`. Unknown keys are rejected.|

## UpstreamTimeout

<a id="schemaupstreamtimeout"></a>
<a id="schema_UpstreamTimeout"></a>
<a id="tocSupstreamtimeout"></a>
<a id="tocsupstreamtimeout"></a>

```json
{
  "connect": "5s"
}

```

Timeout configuration for upstream requests

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|connect|string|false|none|Connection timeout duration (e.g., "5s", "500ms")|

## Resilience

<a id="schemaresilience"></a>
<a id="schema_Resilience"></a>
<a id="tocSresilience"></a>
<a id="tocsresilience"></a>

```json
{
  "timeout": "15s",
  "idleTimeout": "0s"
}

```

Backend/route timeout configuration. Maps to Envoy RouteAction timeouts. Can be set at the API level (applies to all routes) and/or the operation level (applies to that operation's route). When set at both levels, the operation-level value takes precedence. When unset, the gateway's global route timeout defaults apply.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|timeout|string|false|none|Maximum time for the entire route (request to upstream response). "0s" disables the timeout.|
|idleTimeout|string|false|none|Per-route stream idle timeout (overrides the listener stream idle timeout for this route). "0s" disables the timeout.|

## Upstream

<a id="schemaupstream"></a>
<a id="schema_Upstream"></a>
<a id="tocSupstream"></a>
<a id="tocsupstream"></a>

```json
{
  "url": "http://prod-backend:5000/api/v2",
  "ref": "string",
  "hostRewrite": "auto",
  "tls": {}
}

```

Upstream backend configuration (single target or reference)

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|url|string(uri)|false|none|Direct backend URL to route traffic to|
|ref|string|false|none|Reference to a predefined upstreamDefinition. Only in a RestApi can it name a gateway-wide Backend: there, a name that is not one of the API's `upstreamDefinitions` refers to the Backend of that name, which must exist when the API is deployed; otherwise the API is refused (`400`). An API saved with `deploymentState` `undeployed` isn't checked, so it can be saved before the Backend exists. The other kinds that use this field, such as an MCP proxy, an Agent or an LLM provider, must name one of their own `upstreamDefinitions`, and a GraphQLApi, which has none, rejects it. Requests go to the Backend's current endpoints. A templated Backend's key comes only from a policy, so a RestApi whose upstream names one deploys with a `BACKEND_TEMPLATED` warning, and requests that use that upstream get `503` unless a custom policy routes them to the Backend with a valid key. A Backend that a deployed API's upstream refers to cannot be deleted (`409`), unless the API also has an upstream definition of that name, which its upstream then names instead.|
|hostRewrite|string|false|none|Controls how the Host header is handled when routing to the upstream. `auto` delegates host rewriting to Envoy, which rewrites the Host header using the upstream cluster host. `manual` disables automatic rewriting and expects explicit configuration.|
|tls|object|false|none|Not supported on an inline upstream (a `url`-based main/sandbox entry); a tls block placed here is rejected at deploy time. Put it on the upstreamDefinitions entry referenced via `ref`.|

oneOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|

xor

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|hostRewrite|auto|
|hostRewrite|manual|

## Operation

<a id="schemaoperation"></a>
<a id="schema_Operation"></a>
<a id="tocSoperation"></a>
<a id="tocsoperation"></a>

```json
{
  "method": "GET",
  "path": "/books/{id}",
  "match": {
    "method": "GET",
    "path": {
      "value": "/books/{id}",
      "type": "Exact"
    },
    "headers": [
      {
        "name": "version",
        "value": "one",
        "type": "Exact"
      }
    ]
  },
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  }
}

```

An operation is matched either by the simple top-level method+path form, or by the richer 'match' block (method + path + headers). When 'match' is present it is authoritative and the top-level method/path are ignored. At least one form must be provided.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|method|[OperationMethod](#schemaoperationmethod)|false|none|HTTP method (simple form; ignored when 'match' is set)|
|path|string|false|none|Route path with optional {param} placeholders (simple form; ignored when 'match' is set)|
|match|[OperationMatch](#schemaoperationmatch)|false|none|Request matching criteria for an operation. Extensible with query params, cookies, etc.|
|policies|[[Policy](#schemapolicy)]|false|none|List of policies applied only to this operation (overrides or adds to API-level policies)|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Fault policies that apply only to this operation, in addition to any declared at the API level. Both levels run, operation-level entries first.|
|resilience|[Resilience](#schemaresilience)|false|none|Backend/route timeout configuration. Maps to Envoy RouteAction timeouts. Can be set at the API level (applies to all routes) and/or the operation level (applies to that operation's route). When set at both levels, the operation-level value takes precedence. When unset, the gateway's global route timeout defaults apply.|

## OperationMethod

<a id="schemaoperationmethod"></a>
<a id="schema_OperationMethod"></a>
<a id="tocSoperationmethod"></a>
<a id="tocsoperationmethod"></a>

```json
"GET"

```

HTTP method

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|string|false|none|HTTP method|

##### Enumerated Values

|Property|Value|
|---|---|
|*anonymous*|GET|
|*anonymous*|POST|
|*anonymous*|PUT|
|*anonymous*|DELETE|
|*anonymous*|PATCH|
|*anonymous*|HEAD|
|*anonymous*|OPTIONS|

## OperationMatch

<a id="schemaoperationmatch"></a>
<a id="schema_OperationMatch"></a>
<a id="tocSoperationmatch"></a>
<a id="tocsoperationmatch"></a>

```json
{
  "method": "GET",
  "path": {
    "value": "/books/{id}",
    "type": "Exact"
  },
  "headers": [
    {
      "name": "version",
      "value": "one",
      "type": "Exact"
    }
  ]
}

```

Request matching criteria for an operation. Extensible with query params, cookies, etc.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|method|[OperationMethod](#schemaoperationmethod)|true|none|HTTP method|
|path|[OperationPathMatch](#schemaoperationpathmatch)|true|none|none|
|headers|[[OperationHeaderMatch](#schemaoperationheadermatch)]|false|none|Header matchers ANDed with the path match for Envoy route selection|

## OperationPathMatch

<a id="schemaoperationpathmatch"></a>
<a id="schema_OperationPathMatch"></a>
<a id="tocSoperationpathmatch"></a>
<a id="tocsoperationpathmatch"></a>

```json
{
  "value": "/books/{id}",
  "type": "Exact"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|value|string|true|none|Route path with optional {param} placeholders|
|type|string|false|none|Path matching semantics for the operation route|

##### Enumerated Values

|Property|Value|
|---|---|
|type|Exact|
|type|PathPrefix|

## OperationHeaderMatch

<a id="schemaoperationheadermatch"></a>
<a id="schema_OperationHeaderMatch"></a>
<a id="tocSoperationheadermatch"></a>
<a id="tocsoperationheadermatch"></a>

```json
{
  "name": "version",
  "value": "one",
  "type": "Exact"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Header name (case-insensitive)|
|value|string|true|none|Header value to match|
|type|string|false|none|Header match type|

##### Enumerated Values

|Property|Value|
|---|---|
|type|Exact|
|type|RegularExpression|

## Policy

<a id="schemapolicy"></a>
<a id="schema_Policy"></a>
<a id="tocSpolicy"></a>
<a id="tocspolicy"></a>

```json
{
  "name": "cors",
  "version": "v1",
  "executionCondition": "request.metadata[authenticated] != true",
  "params": {}
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Name of the policy|
|version|string|true|none|Version of the policy. Only major-only version is allowed (e.g., v0, v1). Full semantic version (e.g., v1.0.0) is not accepted and will be rejected. The Gateway Controller resolves the major version to the single matching full version installed in the gateway image.|
|executionCondition|string|false|none|Expression controlling conditional execution of the policy|
|params|object|false|none|Arbitrary parameters for the policy (free-form key/value structure)|

## Channel

<a id="schemachannel"></a>
<a id="schema_Channel"></a>
<a id="tocSchannel"></a>
<a id="tocschannel"></a>

```json
{
  "name": "issues",
  "method": "SUB",
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ]
}

```

Channel (topic/event stream) definition for async APIs.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Channel name or topic identifier relative to API context.|
|method|string|true|none|Operation method type.|
|policies|[[Policy](#schemapolicy)]|false|none|List of policies applied only to this channel (overrides or adds to API-level policies)|

##### Enumerated Values

|Property|Value|
|---|---|
|method|SUB|

## APIKeyCreationRequest

<a id="schemaapikeycreationrequest"></a>
<a id="schema_APIKeyCreationRequest"></a>
<a id="tocSapikeycreationrequest"></a>
<a id="tocsapikeycreationrequest"></a>

```json
{
  "name": "my-production-key"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|false|none|Identifier of the API key. If not provided, a default identifier will be generated|
|apiKey|string|false|none|Optional plain-text API key value for external key injection.<br>If provided, this key will be used instead of generating a new one.<br>The key will be hashed before storage. The key can be in any format<br>(minimum 36 characters). Use this for injecting externally generated<br>API keys.|
|maskedApiKey|string|false|none|Masked version of the API key for display purposes.<br>Provided by the platform API when injecting pre-hashed keys.|
|expiresIn|object|false|none|Expiration duration for the API key|
|» unit|string|true|none|Time unit for expiration|
|» duration|integer|true|none|Duration value for expiration|
|expiresAt|string(date-time)|false|none|Expiration timestamp. If both expiresIn and expiresAt are provided, expiresAt takes precedence.|
|externalRefId|string|false|none|External reference ID for the API key.<br>This field is optional and used for tracing purposes only.<br>The gateway generates its own internal ID for tracking.|
|issuer|string|false|none|Identifies the portal that created this key. If provided, only api keys generated from<br>the same portal will be accepted. If not provided, there is no portal restriction.|

##### Enumerated Values

|Property|Value|
|---|---|
|unit|seconds|
|unit|minutes|
|unit|hours|
|unit|days|
|unit|weeks|
|unit|months|

## APIKeyCreationResponse

<a id="schemaapikeycreationresponse"></a>
<a id="schema_APIKeyCreationResponse"></a>
<a id="tocSapikeycreationresponse"></a>
<a id="tocsapikeycreationresponse"></a>

```json
{
  "status": "success",
  "message": "API key generated successfully",
  "remainingApiKeyQuota": 9,
  "apiKey": {
    "name": "my-production-key",
    "displayName": "My Production Key",
    "apiKey": "apip_1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
    "apiId": "reading-list-api-v1.0",
    "status": "active",
    "createdAt": "2026-04-01T10:30:00Z",
    "createdBy": "admin",
    "expiresAt": null,
    "source": "local"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|none|
|message|string|true|none|none|
|remainingApiKeyQuota|integer|false|none|Remaining API key quota for the user|
|apiKey|[APIKey](#schemaapikey)|false|none|Details of an API key|

## APIKey

<a id="schemaapikey"></a>
<a id="schema_APIKey"></a>
<a id="tocSapikey"></a>
<a id="tocsapikey"></a>

```json
{
  "name": "my-production-key",
  "displayName": "My Production Key",
  "apiKey": "apip_1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
  "apiId": "reading-list-api-v1.0",
  "status": "active",
  "createdAt": "2026-04-01T10:30:00Z",
  "createdBy": "admin",
  "expiresAt": null,
  "source": "local"
}

```

Details of an API key

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|URL-safe identifier for the API key (auto-generated from displayName, immutable, used as path parameter)|
|displayName|string|false|none|Human-readable name for the API key (user-provided, mutable)|
|apiKey|string|false|none|Generated API key with apip_ prefix|
|apiId|string|true|none|Unique public identifier of the API that the key is associated with|
|status|string|true|none|Status of the API key|
|createdAt|string(date-time)|true|none|Timestamp when the API key was generated|
|createdBy|string|true|none|Identifier of the user who generated the API key|
|expiresAt|string(date-time)¦null|true|none|Expiration timestamp (null if no expiration)|
|source|string|true|none|Source of the API key (local or external)|
|externalRefId|string|false|none|External reference ID for the API key|

##### Enumerated Values

|Property|Value|
|---|---|
|status|active|
|status|revoked|
|status|expired|
|source|local|
|source|external|

## APIKeyRegenerationRequest

<a id="schemaapikeyregenerationrequest"></a>
<a id="schema_APIKeyRegenerationRequest"></a>
<a id="tocSapikeyregenerationrequest"></a>
<a id="tocsapikeyregenerationrequest"></a>

```json
{}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|expiresIn|object|false|none|Expiration duration for the API key|
|» unit|string|true|none|Time unit for expiration|
|» duration|integer|true|none|Duration value for expiration|
|expiresAt|string(date-time)|false|none|Expiration timestamp|

##### Enumerated Values

|Property|Value|
|---|---|
|unit|seconds|
|unit|minutes|
|unit|hours|
|unit|days|
|unit|weeks|
|unit|months|

## APIKeyUpdateRequest

<a id="schemaapikeyupdaterequest"></a>
<a id="schema_APIKeyUpdateRequest"></a>
<a id="tocSapikeyupdaterequest"></a>
<a id="tocsapikeyupdaterequest"></a>

```json
{
  "name": "my-production-key"
}

```

#### Properties

*None*

## APIKeyRevocationResponse

<a id="schemaapikeyrevocationresponse"></a>
<a id="schema_APIKeyRevocationResponse"></a>
<a id="tocSapikeyrevocationresponse"></a>
<a id="tocsapikeyrevocationresponse"></a>

```json
{
  "status": "success",
  "message": "API key revoked successfully"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|none|
|message|string|true|none|none|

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

One condition of a subscription plan. A built-in condition (request-count, tool-call-count,
token-count) has the id its type fixes (requests, tool-calls, tokens) and
its limits as params: {"limits": [{"count", "timeAmount", "timeUnit"}], "onExceed", "tokenType"},
with timeUnit one of MINUTE, HOUR, DAY or MONTH, and tokenType for token-count only.
A custom condition has an id of its own and key-value pairs as params.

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

## SubscriptionPlanCreateRequest

<a id="schemasubscriptionplancreaterequest"></a>
<a id="schema_SubscriptionPlanCreateRequest"></a>
<a id="tocSsubscriptionplancreaterequest"></a>
<a id="tocssubscriptionplancreaterequest"></a>

```json
{
  "planName": "Gold",
  "billingPlan": "COMMERCIAL",
  "status": "ACTIVE",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 1000,
            "timeAmount": 1,
            "timeUnit": "HOUR"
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
|planName|string|true|none|none|
|billingPlan|string|false|none|none|
|stopOnQuotaReach|boolean|false|none|none|
|throttleLimitCount|integer|false|none|none|
|throttleLimitUnit|string|false|none|none|
|conditions|[[SubscriptionPlanCondition](#schemasubscriptionplancondition)]|false|none|The plan's conditions, enforced by the policies attached to an API. A plan has at most 20<br>conditions: at most one of each built-in type (request-count, tool-call-count, token-count),<br>and custom conditions for the rest. Send either conditions or the throttle limit fields, not both.|
|expiryTime|string(date-time)|false|none|none|
|status|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|throttleLimitUnit|Min|
|throttleLimitUnit|Hour|
|throttleLimitUnit|Day|
|throttleLimitUnit|Month|
|status|ACTIVE|
|status|INACTIVE|

## SubscriptionPlanUpdateRequest

<a id="schemasubscriptionplanupdaterequest"></a>
<a id="schema_SubscriptionPlanUpdateRequest"></a>
<a id="tocSsubscriptionplanupdaterequest"></a>
<a id="tocssubscriptionplanupdaterequest"></a>

```json
{
  "planName": "Gold",
  "billingPlan": "COMMERCIAL",
  "conditions": [
    {
      "id": "requests",
      "type": "request-count",
      "params": {
        "limits": [
          {
            "count": 1000,
            "timeAmount": 1,
            "timeUnit": "HOUR"
          }
        ],
        "onExceed": "reject"
      }
    }
  ]
}

```

Partial update. Fields that are omitted are left unchanged.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|planName|string|false|none|New plan name. Must not be empty or already used by another plan. APIs refer to plans<br>by name, so an API that lists the old name no longer accepts this plan after a rename.|
|billingPlan|string¦null|false|none|Send an explicit null (or an empty string) to remove the billing plan.|
|stopOnQuotaReach|boolean|false|none|none|
|throttleLimitCount|integer¦null|false|none|Set together with throttleLimitUnit. Send an explicit null for both fields to remove the<br>request limit. On a plan with conditions this removes only its request-count condition;<br>other conditions, such as tool-call-count, stay. To remove every limit, send conditions: [].|
|throttleLimitUnit|string¦null|false|none|Set together with throttleLimitCount. Send an explicit null for both fields to remove the<br>request limit (see throttleLimitCount).|
|conditions|[[SubscriptionPlanCondition](#schemasubscriptionplancondition)]|false|none|The plan's conditions, enforced by the policies attached to an API. A plan has at most 20<br>conditions: at most one of each built-in type (request-count, tool-call-count, token-count),<br>and custom conditions for the rest. An omitted conditions leaves them unchanged and [] removes them all. Send either conditions or<br>the throttle limit fields, not both. The throttle limit fields alone change only the<br>request-count condition.|
|expiryTime|string(date-time)¦null|false|none|Send an explicit null to remove the expiry time.|
|status|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|throttleLimitUnit|Min|
|throttleLimitUnit|Hour|
|throttleLimitUnit|Day|
|throttleLimitUnit|Month|
|status|ACTIVE|
|status|INACTIVE|

## SubscriptionPlanResponse

<a id="schemasubscriptionplanresponse"></a>
<a id="schema_SubscriptionPlanResponse"></a>
<a id="tocSsubscriptionplanresponse"></a>
<a id="tocssubscriptionplanresponse"></a>

```json
{
  "id": "string",
  "planName": "string",
  "billingPlan": "string",
  "stopOnQuotaReach": true,
  "throttleLimitCount": 0,
  "throttleLimitUnit": "string",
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
  "expiryTime": "2019-08-24T14:15:22Z",
  "gatewayId": "string",
  "status": "ACTIVE",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|planName|string|false|none|none|
|billingPlan|string|false|none|none|
|stopOnQuotaReach|boolean|false|none|none|
|throttleLimitCount|integer|false|none|none|
|throttleLimitUnit|string|false|none|none|
|conditions|[[SubscriptionPlanCondition](#schemasubscriptionplancondition)]|false|none|The plan's conditions. A plan saved before conditions shows its throttle limit as a<br>request-count condition. The throttle limit fields are the plan's single limit, for<br>subscription-validation v1.|
|expiryTime|string(date-time)|false|none|none|
|gatewayId|string|false|none|none|
|status|string|false|none|none|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|

## SubscriptionPlanListResponse

<a id="schemasubscriptionplanlistresponse"></a>
<a id="schema_SubscriptionPlanListResponse"></a>
<a id="tocSsubscriptionplanlistresponse"></a>
<a id="tocssubscriptionplanlistresponse"></a>

```json
{
  "subscriptionPlans": [
    {
      "id": "string",
      "planName": "string",
      "billingPlan": "string",
      "stopOnQuotaReach": true,
      "throttleLimitCount": 0,
      "throttleLimitUnit": "string",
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
      "expiryTime": "2019-08-24T14:15:22Z",
      "gatewayId": "string",
      "status": "ACTIVE",
      "createdAt": "2019-08-24T14:15:22Z",
      "updatedAt": "2019-08-24T14:15:22Z"
    }
  ],
  "count": 0
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|subscriptionPlans|[[SubscriptionPlanResponse](#schemasubscriptionplanresponse)]|false|none|none|
|count|integer|false|none|none|

## SubscriptionCreateRequest

<a id="schemasubscriptioncreaterequest"></a>
<a id="schema_SubscriptionCreateRequest"></a>
<a id="tocSsubscriptioncreaterequest"></a>
<a id="tocssubscriptioncreaterequest"></a>

```json
{
  "externalRefId": "apim-sub-7f1c2a9e",
  "apiId": "c9f2b6ae-1234-5678-9abc-def012345678",
  "subscriptionToken": "sub-token-abc123xyz",
  "applicationId": "string",
  "subscriptionPlanId": "string",
  "billingCustomerId": "string",
  "billingSubscriptionId": "string",
  "status": "ACTIVE"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|externalRefId|string|false|none|Optional caller-supplied reference ID. When provided, it is used as the subscription ID<br>instead of a gateway-generated one. Must be unique within the gateway.|
|apiId|string|true|none|API identifier (deployment ID or handle)|
|subscriptionToken|string|true|none|Opaque subscription token for API invocation (required; stored as hash only)|
|applicationId|string|false|none|Application identifier (from DevPortal/STS). Optional for token-based subscriptions.|
|subscriptionPlanId|string|false|none|Subscription plan UUID for rate limit and billing configuration.|
|billingCustomerId|string|false|none|Billing customer identifier (optional, for analytics tracking).|
|billingSubscriptionId|string|false|none|Billing subscription identifier (optional, for analytics tracking).|
|status|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|
|status|REVOKED|

## SubscriptionUpdateRequest

<a id="schemasubscriptionupdaterequest"></a>
<a id="schema_SubscriptionUpdateRequest"></a>
<a id="tocSsubscriptionupdaterequest"></a>
<a id="tocssubscriptionupdaterequest"></a>

```json
{
  "status": "ACTIVE",
  "subscriptionPlanId": "string",
  "subscriptionToken": "string"
}

```

Partial update. Fields that are omitted are left unchanged.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|false|none|none|
|subscriptionPlanId|string¦null|false|none|Subscription plan UUID. The plan must exist, be ACTIVE and be enabled for the subscribed API.<br>Send an explicit null to remove the plan from the subscription.|
|subscriptionToken|string|false|write-only|New opaque subscription token. Rotates the token in place.|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|
|status|REVOKED|

## SubscriptionResponse

<a id="schemasubscriptionresponse"></a>
<a id="schema_SubscriptionResponse"></a>
<a id="tocSsubscriptionresponse"></a>
<a id="tocssubscriptionresponse"></a>

```json
{
  "id": "string",
  "externalRefId": "string",
  "apiId": "string",
  "applicationId": "string",
  "subscriptionToken": "string",
  "subscriptionPlanId": "string",
  "billingCustomerId": "string",
  "billingSubscriptionId": "string",
  "gatewayId": "string",
  "status": "ACTIVE",
  "createdAt": "2019-08-24T14:15:22Z",
  "updatedAt": "2019-08-24T14:15:22Z"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|none|
|externalRefId|string|false|none|Caller-facing reference ID of the subscription.|
|apiId|string|false|none|none|
|applicationId|string|false|none|none|
|subscriptionToken|string|false|none|Opaque subscription token (returned only on create; use Platform-API to retrieve for existing subscriptions)|
|subscriptionPlanId|string|false|none|Subscription plan UUID|
|billingCustomerId|string|false|none|Billing customer identifier|
|billingSubscriptionId|string|false|none|Billing subscription identifier|
|gatewayId|string|false|none|none|
|status|string|false|none|none|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|ACTIVE|
|status|INACTIVE|
|status|REVOKED|

## SubscriptionListResponse

<a id="schemasubscriptionlistresponse"></a>
<a id="schema_SubscriptionListResponse"></a>
<a id="tocSsubscriptionlistresponse"></a>
<a id="tocssubscriptionlistresponse"></a>

```json
{
  "subscriptions": [
    {
      "id": "string",
      "externalRefId": "string",
      "apiId": "string",
      "applicationId": "string",
      "subscriptionToken": "string",
      "subscriptionPlanId": "string",
      "billingCustomerId": "string",
      "billingSubscriptionId": "string",
      "gatewayId": "string",
      "status": "ACTIVE",
      "createdAt": "2019-08-24T14:15:22Z",
      "updatedAt": "2019-08-24T14:15:22Z"
    }
  ],
  "count": 0
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|subscriptions|[[SubscriptionResponse](#schemasubscriptionresponse)]|false|none|none|
|count|integer|false|none|none|

## MCPProxyConfigurationRequest

<a id="schemamcpproxyconfigurationrequest"></a>
<a id="schema_MCPProxyConfigurationRequest"></a>
<a id="tocSmcpproxyconfigurationrequest"></a>
<a id="tocsmcpproxyconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Mcp",
  "metadata": {
    "name": "everything-mcp-v1.0"
  },
  "spec": {
    "displayName": "Everything",
    "version": "v1.0",
    "context": "/everything",
    "specVersions": [
      "2025-06-18"
    ],
    "upstream": {
      "url": "http://everything:3001"
    },
    "tools": [],
    "resources": [],
    "prompts": []
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|MCP Proxy specification version|
|kind|string|true|none|MCP Proxy type|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[MCPProxyConfigData](#schemamcpproxyconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Mcp|

## MCPProxyConfiguration

<a id="schemamcpproxyconfiguration"></a>
<a id="schema_MCPProxyConfiguration"></a>
<a id="tocSmcpproxyconfiguration"></a>
<a id="tocsmcpproxyconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Mcp",
  "metadata": {
    "name": "everything-mcp-v1.0"
  },
  "spec": {
    "displayName": "Everything",
    "version": "v1.0",
    "context": "/everything",
    "specVersions": [
      "2025-06-18"
    ],
    "upstream": {
      "url": "http://everything:3001"
    },
    "tools": [],
    "resources": [],
    "prompts": []
  },
  "status": {
    "id": "everything-mcp-v1.0",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z",
    "deployedAt": "2026-04-24T07:21:13Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[MCPProxyConfigurationRequest](#schemamcpproxyconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## MCPProxyConfigData

<a id="schemamcpproxyconfigdata"></a>
<a id="schema_MCPProxyConfigData"></a>
<a id="tocSmcpproxyconfigdata"></a>
<a id="tocsmcpproxyconfigdata"></a>

```json
{
  "displayName": "Everything",
  "version": "v1.0",
  "context": "/everything",
  "specVersions": [
    "2025-06-18",
    "2026-07-28"
  ],
  "vhost": "mcp1.example.com",
  "upstreamDefinitions": [
    {
      "name": "my-upstream-1",
      "basePath": "/api/v2",
      "timeout": {
        "connect": "5s"
      },
      "upstreams": [
        {
          "url": "http://prod-backend-1:5000",
          "weight": 80
        }
      ]
    }
  ],
  "upstream": {
    "url": "http://prod-backend:5000/api/v2",
    "hostRewrite": "auto",
    "auth": {
      "type": "api-key",
      "policyName": "string",
      "policyVersion": "string",
      "policyParams": {},
      "header": "string",
      "value": "string"
    }
  },
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "tools": [
    {
      "name": "string",
      "title": "string",
      "description": "string",
      "inputSchema": "string",
      "outputSchema": "string"
    }
  ],
  "resources": [
    {
      "uri": "string",
      "name": "string",
      "title": "string",
      "description": "string",
      "mimeType": "string",
      "size": 0
    }
  ],
  "prompts": [
    {
      "name": "string",
      "title": "string",
      "description": "string",
      "arguments": [
        {
          "name": "string",
          "description": "string",
          "required": true,
          "title": "string"
        }
      ]
    }
  ],
  "deploymentState": "deployed",
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable MCP Proxy display name|
|version|string|true|none|MCP Proxy version|
|context|string|false|none|MCP Proxy context path|
|specVersion|string|false|none|DEPRECATED - use specVersions. Still honoured when specVersions is absent. Cannot be used together with specVersions.|
|specVersions|[string]|false|none|MCP specification versions supported by this proxy. Versions not explicitly recognized by this gateway build are accepted and are not rejected solely on the basis of the version value. This gateway build explicitly supports MCP specification versions 2025-06-18, 2025-11-25, and 2026-07-28.|
|vhost|string|false|none|Virtual host name used for routing. Supports standard domain names, subdomains, or wildcard domains. Must follow RFC-compliant hostname rules. Wildcards are only allowed in the left-most label (e.g., *.example.com).|
|upstreamDefinitions|[[UpstreamDefinition](#schemaupstreamdefinition)]|false|none|List of reusable upstream definitions with optional timeout configurations. Referenced by upstream.ref.|
|upstream|any|true|none|The backend MCP server url and auth configurations|

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[Upstream](#schemaupstream)|false|none|Upstream backend configuration (single target or reference)|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[UpstreamAuth](#schemaupstreamauth)|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|policies|[[Policy](#schemapolicy)]|false|none|List of MCP Proxy level policies applied|
|subscriptionPlans|[string]|false|none|Names of the subscription plans this MCP proxy offers. A subscription to the proxy that names a plan must name one of them; a subscription may also have no plan, and an update can remove its plan by sending subscriptionPlanId as null. When empty, any active plan can be used.|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when a request fails, over the error response. Applies to every operation.<br><br>Each entry is labelled with the source of the failure, so an entry that should see only some failures narrows with executionCondition.|
|tools|[[MCPTool](#schemamcptool)]|false|none|none|
|resources|[[MCPResource](#schemamcpresource)]|false|none|none|
|prompts|[[MCPPrompt](#schemamcpprompt)]|false|none|none|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the MCP Proxy is removed from router traffic but configuration and policies are preserved for potential redeployment.|
|resilience|[Resilience](#schemaresilience)|false|none|API-level backend/route timeout configuration. Applies to the traffic-forwarding routes generated for this MCP proxy (GET/POST/DELETE on the MCP resource path). Supported at the API level only. Because MCP transports are long-lived streams, the route timeout defaults to disabled ("0s") for MCP unless a timeout is set here (unlike REST/LLM, which fall back to the gateway's global route timeout); the idle timeout remains the liveness guard.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## MCPTool

<a id="schemamcptool"></a>
<a id="schema_MCPTool"></a>
<a id="tocSmcptool"></a>
<a id="tocsmcptool"></a>

```json
{
  "name": "string",
  "title": "string",
  "description": "string",
  "inputSchema": "string",
  "outputSchema": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Unique identifier for the tool|
|title|string|false|none|Optional human-readable name of the tool for display purposes.|
|description|string|true|none|Human-readable description of functionality|
|inputSchema|string|true|none|JSON Schema defining expected parameters|
|outputSchema|string|false|none|Optional JSON Schema defining expected output structure|

## MCPResource

<a id="schemamcpresource"></a>
<a id="schema_MCPResource"></a>
<a id="tocSmcpresource"></a>
<a id="tocsmcpresource"></a>

```json
{
  "uri": "string",
  "name": "string",
  "title": "string",
  "description": "string",
  "mimeType": "string",
  "size": 0
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|uri|string|true|none|Unique identifier for the resource|
|name|string|true|none|The name of the resource|
|title|string|false|none|Optional human-readable name of the resource for display purposes|
|description|string|false|none|Optional description|
|mimeType|string|false|none|Optional MIME type|
|size|integer|false|none|Optional size in bytes|

## MCPPrompt

<a id="schemamcpprompt"></a>
<a id="schema_MCPPrompt"></a>
<a id="tocSmcpprompt"></a>
<a id="tocsmcpprompt"></a>

```json
{
  "name": "string",
  "title": "string",
  "description": "string",
  "arguments": [
    {
      "name": "string",
      "description": "string",
      "required": true,
      "title": "string"
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Unique identifier for the prompt|
|title|string|false|none|Optional human-readable name of the prompt for display purposes|
|description|string|false|none|Optional human-readable description|
|arguments|[object]|false|none|Optional list of arguments for customization|
|» name|string|true|none|Name of the argument|
|» description|string|false|none|Description of the argument|
|» required|boolean|false|none|Whether the argument is required|
|» title|string|false|none|Optional human-readable title of the argument|

## AgentConfigurationRequest

<a id="schemaagentconfigurationrequest"></a>
<a id="schema_AgentConfigurationRequest"></a>
<a id="tocSagentconfigurationrequest"></a>
<a id="tocsagentconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Agent",
  "metadata": {
    "name": "weather-agent-v1-0"
  },
  "spec": {
    "displayName": "Weather Agent",
    "version": "v1.0",
    "context": "/weather",
    "vhost": "agents.example.com",
    "upstream": {
      "url": "https://weather.internal"
    },
    "resilience": {
      "timeout": "30s",
      "idleTimeout": "5m"
    },
    "a2a": {
      "protocolVersion": "1.0",
      "operationConfigs": {
        "transports": [
          {
            "protocolBinding": "JSONRPC",
            "pathPrefix": "/rpc"
          },
          {
            "protocolBinding": "HTTP+JSON",
            "pathPrefix": "/rest"
          }
        ],
        "policies": [
          {
            "name": "jwt-auth",
            "version": "v1",
            "params": {
              "issuer": "https://idp.example.com",
              "requiredScopes": [
                "a2a.invoke"
              ]
            }
          }
        ],
        "operations": [
          {
            "name": "SendMessage",
            "policies": [
              {
                "name": "advanced-ratelimit",
                "version": "v1",
                "params": {
                  "quotas": [
                    {
                      "name": "send-message-limit",
                      "limits": [
                        {
                          "limit": 100,
                          "duration": "1m"
                        }
                      ]
                    }
                  ]
                }
              }
            ]
          }
        ]
      },
      "agentCard": {
        "public": {
          "mode": "managed",
          "path": "/.well-known/agent-card.json",
          "policies": [
            {
              "name": "cors",
              "version": "v1"
            }
          ],
          "content": {
            "name": "Weather Agent",
            "description": "Provides weather information",
            "version": "1.0.0",
            "supportedInterfaces": [
              {
                "protocolBinding": "JSONRPC",
                "protocolVersion": "1.0",
                "url": "https://agents.example.com/weather/rpc"
              },
              {
                "protocolBinding": "HTTP+JSON",
                "protocolVersion": "1.0",
                "url": "https://agents.example.com/weather/rest"
              }
            ],
            "capabilities": {
              "streaming": true
            },
            "securitySchemes": {
              "gateway-jwt": {
                "openIdConnectSecurityScheme": {
                  "openIdConnectUrl": "https://idp.example.com/.well-known/openid-configuration"
                }
              }
            },
            "securityRequirements": [
              {
                "schemes": {
                  "gateway-jwt": {
                    "list": [
                      "a2a.invoke"
                    ]
                  }
                }
              }
            ],
            "defaultInputModes": [
              "text/plain"
            ],
            "defaultOutputModes": [
              "text/plain"
            ],
            "skills": [
              {
                "id": "get_weather",
                "name": "Get weather",
                "description": "Gets weather information",
                "tags": [
                  "weather"
                ]
              }
            ]
          }
        }
      }
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Agent specification version|
|kind|string|true|none|Agent type|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[AgentConfigData](#schemaagentconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Agent|

## AgentConfiguration

<a id="schemaagentconfiguration"></a>
<a id="schema_AgentConfiguration"></a>
<a id="tocSagentconfiguration"></a>
<a id="tocsagentconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Agent",
  "metadata": {
    "name": "weather-agent-v1-0"
  },
  "spec": {
    "displayName": "Weather Agent",
    "version": "v1.0",
    "context": "/weather",
    "vhost": "agents.example.com",
    "upstream": {
      "url": "https://weather.internal"
    },
    "resilience": {
      "timeout": "30s",
      "idleTimeout": "5m"
    },
    "a2a": {
      "protocolVersion": "1.0",
      "operationConfigs": {
        "transports": [
          {
            "protocolBinding": "JSONRPC",
            "pathPrefix": "/rpc"
          },
          {
            "protocolBinding": "HTTP+JSON",
            "pathPrefix": "/rest"
          }
        ],
        "policies": [
          {
            "name": "jwt-auth",
            "version": "v1",
            "params": {
              "issuer": "https://idp.example.com",
              "requiredScopes": [
                "a2a.invoke"
              ]
            }
          }
        ],
        "operations": [
          {
            "name": "SendMessage",
            "policies": [
              {
                "name": "advanced-ratelimit",
                "version": "v1",
                "params": {
                  "quotas": [
                    {}
                  ]
                }
              }
            ]
          }
        ]
      },
      "agentCard": {
        "public": {
          "mode": "managed",
          "path": "/.well-known/agent-card.json",
          "policies": [
            {
              "name": "cors",
              "version": "v1"
            }
          ],
          "content": {
            "name": "Weather Agent",
            "description": "Provides weather information",
            "version": "1.0.0",
            "supportedInterfaces": [
              {
                "protocolBinding": "JSONRPC",
                "protocolVersion": "1.0",
                "url": "https://agents.example.com/weather/rpc"
              },
              {
                "protocolBinding": "HTTP+JSON",
                "protocolVersion": "1.0",
                "url": "https://agents.example.com/weather/rest"
              }
            ],
            "capabilities": {
              "streaming": true
            },
            "securitySchemes": {
              "gateway-jwt": {
                "openIdConnectSecurityScheme": {
                  "openIdConnectUrl": "https://idp.example.com/.well-known/openid-configuration"
                }
              }
            },
            "securityRequirements": [
              {
                "schemes": {
                  "gateway-jwt": {
                    "list": []
                  }
                }
              }
            ],
            "defaultInputModes": [
              "text/plain"
            ],
            "defaultOutputModes": [
              "text/plain"
            ],
            "skills": [
              {
                "id": "get_weather",
                "name": "Get weather",
                "description": "Gets weather information",
                "tags": [
                  "weather"
                ]
              }
            ]
          }
        }
      }
    }
  },
  "status": {
    "id": "reading-list-api-v1.0",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z",
    "deployedAt": "2026-04-24T07:21:13Z",
    "warnings": [
      {
        "code": "TLS_VERIFY_HOSTNAME_DISABLED",
        "field": "spec.upstreamDefinitions[0].tls.verifyHostName",
        "message": "hostname verification is disabled for this upstream; the backend certificate's name is not checked against the target host"
      }
    ]
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[AgentConfigurationRequest](#schemaagentconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## AgentConfigData

<a id="schemaagentconfigdata"></a>
<a id="schema_AgentConfigData"></a>
<a id="tocSagentconfigdata"></a>
<a id="tocsagentconfigdata"></a>

```json
{
  "displayName": "Weather Agent",
  "version": "v1.0",
  "context": "/weather",
  "vhost": "agents.example.com",
  "upstreamDefinitions": [
    {
      "name": "my-upstream-1",
      "basePath": "/api/v2",
      "timeout": {
        "connect": "5s"
      },
      "upstreams": [
        {
          "url": "http://prod-backend-1:5000",
          "weight": 80
        }
      ],
      "tls": {
        "identity": "partner-identity",
        "trustedCAs": [
          "partner-ca"
        ],
        "verifyHostName": true
      }
    }
  ],
  "upstream": {
    "url": "http://prod-backend:5000/api/v2",
    "ref": "string",
    "hostRewrite": "auto",
    "tls": {},
    "auth": {
      "type": "api-key",
      "policyName": "string",
      "policyVersion": "string",
      "policyParams": {},
      "header": "string",
      "value": "string"
    }
  },
  "deploymentState": "deployed",
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  },
  "a2a": {
    "protocolVersion": "1.0",
    "operationConfigs": {
      "transports": [
        {
          "protocolBinding": "JSONRPC",
          "pathPrefix": "/rpc"
        }
      ],
      "policies": [
        {
          "name": "cors",
          "version": "v1",
          "executionCondition": "request.metadata[authenticated] != true",
          "params": {}
        }
      ],
      "faultPolicies": [
        {
          "name": "cors",
          "version": "v1",
          "executionCondition": "request.metadata[authenticated] != true",
          "params": {}
        }
      ],
      "operations": [
        {
          "name": "SendMessage",
          "policies": [
            {
              "name": "cors",
              "version": "v1",
              "executionCondition": "request.metadata[authenticated] != true",
              "params": {}
            }
          ],
          "faultPolicies": [
            {
              "name": "cors",
              "version": "v1",
              "executionCondition": "request.metadata[authenticated] != true",
              "params": {}
            }
          ],
          "resilience": {
            "timeout": "15s",
            "idleTimeout": "0s"
          }
        }
      ]
    },
    "agentCard": {
      "public": {
        "mode": "managed",
        "content": {
          "name": "Weather Agent",
          "version": "1.0.0",
          "supportedInterfaces": [
            {
              "protocolBinding": "JSONRPC",
              "protocolVersion": "1.0",
              "url": "https://agents.example.com/weather/rpc"
            }
          ],
          "capabilities": {
            "streaming": true,
            "extendedAgentCard": true
          }
        }
      },
      "protected": {
        "mode": "managed",
        "content": {
          "name": "Weather Agent",
          "version": "1.0.0",
          "supportedInterfaces": [
            {
              "protocolBinding": "JSONRPC",
              "protocolVersion": "1.0",
              "url": "https://agents.example.com/weather/rpc"
            }
          ],
          "capabilities": {
            "streaming": true,
            "extendedAgentCard": true
          },
          "skills": [
            {
              "id": "get_forecast_history",
              "name": "Get forecast history"
            }
          ]
        }
      }
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable agent display name|
|version|string|true|none|Agent version|
|context|string|false|none|Gateway context path for the agent (must start with /, no trailing slash). Optional: when omitted the agent is served at the root of its virtual host, which is where an A2A client probes for `/.well-known/agent-card.json` during cold discovery. Every A2A route the gateway generates — the transport base paths and the Agent Card path — is relative to this value.|
|vhost|string|false|none|Virtual host name used for routing. Supports standard domain names, subdomains, or wildcard domains. Must follow RFC-compliant hostname rules. Wildcards are only allowed in the left-most label (e.g., *.example.com).|
|upstreamDefinitions|[[UpstreamDefinition](#schemaupstreamdefinition)]|false|none|List of reusable upstream definitions with optional timeout configurations. Referenced by upstream.ref.|
|upstream|any|true|none|The backend A2A agent and its auth configuration. Set exactly one of `url` (a direct backend URL) or `ref` (the name of an entry in `upstreamDefinitions`, resolved to that definition's first URL and `basePath`). The resolved URL is the base the gateway forwards A2A operation traffic to, and — in public passthrough card mode — the origin of the standard /.well-known/agent-card.json document.|

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[Upstream](#schemaupstream)|false|none|Upstream backend configuration (single target or reference)|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[UpstreamAuth](#schemaupstreamauth)|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the Agent is removed from router traffic but configuration and policies are preserved for potential redeployment.|
|resilience|[Resilience](#schemaresilience)|false|none|Agent-level backend/route timeout configuration. Applies to the traffic-forwarding routes generated for this Agent. Because A2A streaming operations are long-lived streams, the route timeout defaults to disabled ("0s") for the JSON-RPC route and for streaming HTTP+JSON routes unless a timeout is set here (unlike REST/LLM, which fall back to the gateway's global route timeout); the idle timeout remains the liveness guard.|
|a2a|[A2AConfig](#schemaa2aconfig)|true|none|A2A-specific agent configuration.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## A2AConfig

<a id="schemaa2aconfig"></a>
<a id="schema_A2AConfig"></a>
<a id="tocSa2aconfig"></a>
<a id="tocsa2aconfig"></a>

```json
{
  "protocolVersion": "1.0",
  "operationConfigs": {
    "transports": [
      {
        "protocolBinding": "JSONRPC",
        "pathPrefix": "/rpc"
      }
    ],
    "policies": [
      {
        "name": "cors",
        "version": "v1",
        "executionCondition": "request.metadata[authenticated] != true",
        "params": {}
      }
    ],
    "faultPolicies": [
      {
        "name": "cors",
        "version": "v1",
        "executionCondition": "request.metadata[authenticated] != true",
        "params": {}
      }
    ],
    "operations": [
      {
        "name": "SendMessage",
        "policies": [
          {
            "name": "cors",
            "version": "v1",
            "executionCondition": "request.metadata[authenticated] != true",
            "params": {}
          }
        ],
        "faultPolicies": [
          {
            "name": "cors",
            "version": "v1",
            "executionCondition": "request.metadata[authenticated] != true",
            "params": {}
          }
        ],
        "resilience": {
          "timeout": "15s",
          "idleTimeout": "0s"
        }
      }
    ]
  },
  "agentCard": {
    "public": {
      "mode": "managed",
      "content": {
        "name": "Weather Agent",
        "version": "1.0.0",
        "supportedInterfaces": [
          {
            "protocolBinding": "JSONRPC",
            "protocolVersion": "1.0",
            "url": "https://agents.example.com/weather/rpc"
          }
        ],
        "capabilities": {
          "streaming": true,
          "extendedAgentCard": true
        }
      }
    },
    "protected": {
      "mode": "managed",
      "content": {
        "name": "Weather Agent",
        "version": "1.0.0",
        "supportedInterfaces": [
          {
            "protocolBinding": "JSONRPC",
            "protocolVersion": "1.0",
            "url": "https://agents.example.com/weather/rpc"
          }
        ],
        "capabilities": {
          "streaming": true,
          "extendedAgentCard": true
        },
        "skills": [
          {
            "id": "get_forecast_history",
            "name": "Get forecast history"
          }
        ]
      }
    }
  }
}

```

A2A-specific agent configuration.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|protocolVersion|string|true|none|A2A protocol version exposed by the gateway. This selects the agent's operation set and HTTP+JSON bindings, the Agent Card model its managed card is validated against, and the field-presence rules used to sign that card — an agent exposes exactly one version and the gateway performs no protocol-version conversion. Managed Agent Card interfaces must advertise this version; in passthrough mode the upstream is responsible for advertising it.|
|operationConfigs|[A2AOperationConfigs](#schemaa2aoperationconfigs)|true|none|Transport exposure and common or operation-specific configuration for A2A operations. These policies and transports do not apply to public Agent Card serving.|
|agentCard|[A2AAgentCard](#schemaa2aagentcard)|false|none|Public Agent Card configuration and optional protected Agent Card configuration for the authenticated A2A GetExtendedAgentCard operation.<br>The whole block is optional, and so is `public`. When either is omitted the gateway serves the public Agent Card in `passthrough` mode at /.well-known/agent-card.json, with `rewriteUrls` disabled and no public Agent Card policies — the same configuration as writing that block out explicitly. Omitting `protected` is *not* equivalent to omitting `public`: it keeps the compatibility behaviour described on that schema and is never turned into an explicit protected configuration by defaulting.|

##### Enumerated Values

|Property|Value|
|---|---|
|protocolVersion|1.0|

## A2AOperationConfigs

<a id="schemaa2aoperationconfigs"></a>
<a id="schema_A2AOperationConfigs"></a>
<a id="tocSa2aoperationconfigs"></a>
<a id="tocsa2aoperationconfigs"></a>

```json
{
  "transports": [
    {
      "protocolBinding": "JSONRPC",
      "pathPrefix": "/rpc"
    }
  ],
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "operations": [
    {
      "name": "SendMessage",
      "policies": [
        {
          "name": "cors",
          "version": "v1",
          "executionCondition": "request.metadata[authenticated] != true",
          "params": {}
        }
      ],
      "faultPolicies": [
        {
          "name": "cors",
          "version": "v1",
          "executionCondition": "request.metadata[authenticated] != true",
          "params": {}
        }
      ],
      "resilience": {
        "timeout": "15s",
        "idleTimeout": "0s"
      }
    }
  ]
}

```

Transport exposure and common or operation-specific configuration for A2A operations. These policies and transports do not apply to public Agent Card serving.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|transports|[[A2ATransport](#schemaa2atransport)]|true|none|Ordered A2A protocol bindings and their gateway-facing path prefixes. This is runtime routing configuration, not Agent Card transformation or transport conversion.|
|policies|[[Policy](#schemapolicy)]|false|none|Ordered policies applied to every A2A operation, before operation-level policies. These policies do not apply to the public Agent Card discovery route.|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when a request fails, over the error response. Applies to every A2A operation, and like policies above it does not apply to the public Agent Card discovery route — that route declares its own under agentCard.public.faultPolicies.<br><br>Each entry is labelled with the source of the failure, so an entry that should see only some failures narrows with executionCondition.|
|operations|[[A2AOperationConfig](#schemaa2aoperationconfig)]|false|none|Optional per-operation configuration keyed by canonical A2A operation name. This array is not an allowlist: unlisted standard operations still receive spec.a2a.operationConfigs.policies. Public Agent Card discovery is configured separately.|

## A2ATransport

<a id="schemaa2atransport"></a>
<a id="schema_A2ATransport"></a>
<a id="tocSa2atransport"></a>
<a id="tocsa2atransport"></a>

```json
{
  "protocolBinding": "JSONRPC",
  "pathPrefix": "/rpc"
}

```

One A2A protocol binding exposed by the gateway and the path prefix at which that binding is served relative to spec.context.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|protocolBinding|[A2AProtocolBinding](#schemaa2aprotocolbinding)|true|none|A2A protocol binding exposed at a transport's path prefix.|
|pathPrefix|string|false|none|Gateway-facing path prefix relative to spec.context. The root value / means that no additional path segment is inserted. For JSONRPC, this is the endpoint path; for HTTP+JSON, canonical operation paths are appended below it. This field does not select or replace the generic upstream.|

## A2AProtocolBinding

<a id="schemaa2aprotocolbinding"></a>
<a id="schema_A2AProtocolBinding"></a>
<a id="tocSa2aprotocolbinding"></a>
<a id="tocsa2aprotocolbinding"></a>

```json
"JSONRPC"

```

A2A protocol binding exposed at a transport's path prefix.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|string|false|none|A2A protocol binding exposed at a transport's path prefix.|

##### Enumerated Values

|Property|Value|
|---|---|
|*anonymous*|JSONRPC|
|*anonymous*|HTTP+JSON|

## A2AOperationName

<a id="schemaa2aoperationname"></a>
<a id="schema_A2AOperationName"></a>
<a id="tocSa2aoperationname"></a>
<a id="tocsa2aoperationname"></a>

```json
"SendMessage"

```

Canonical A2A operation name. These names match the standard JSON-RPC and gRPC method names, but identify the binding-independent A2A operation. The effective set is closed and is the one defined by the agent's spec.a2a.protocolVersion; the values below are A2A 1.0's eleven operations, that being the only protocol version currently supported. A name outside the selected version's set is rejected at deploy time.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|string|false|none|Canonical A2A operation name. These names match the standard JSON-RPC and gRPC method names, but identify the binding-independent A2A operation. The effective set is closed and is the one defined by the agent's spec.a2a.protocolVersion; the values below are A2A 1.0's eleven operations, that being the only protocol version currently supported. A name outside the selected version's set is rejected at deploy time.|

##### Enumerated Values

|Property|Value|
|---|---|
|*anonymous*|SendMessage|
|*anonymous*|SendStreamingMessage|
|*anonymous*|GetTask|
|*anonymous*|ListTasks|
|*anonymous*|CancelTask|
|*anonymous*|SubscribeToTask|
|*anonymous*|CreateTaskPushNotificationConfig|
|*anonymous*|GetTaskPushNotificationConfig|
|*anonymous*|ListTaskPushNotificationConfigs|
|*anonymous*|DeleteTaskPushNotificationConfig|
|*anonymous*|GetExtendedAgentCard|

## A2AOperationConfig

<a id="schemaa2aoperationconfig"></a>
<a id="schema_A2AOperationConfig"></a>
<a id="tocSa2aoperationconfig"></a>
<a id="tocsa2aoperationconfig"></a>

```json
{
  "name": "SendMessage",
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  }
}

```

Configuration for one standard A2A 1.0 operation, identified by its canonical operation name. The gateway maps each exposed transport to this name before choosing the policy chain.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|[A2AOperationName](#schemaa2aoperationname)|true|none|Canonical A2A operation name. These names match the standard JSON-RPC and gRPC method names, but identify the binding-independent A2A operation. The effective set is closed and is the one defined by the agent's spec.a2a.protocolVersion; the values below are A2A 1.0's eleven operations, that being the only protocol version currently supported. A name outside the selected version's set is rejected at deploy time.|
|policies|[[Policy](#schemapolicy)]|false|none|Ordered policies applied after spec.a2a.operationConfigs.policies when this operation is selected.|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when this operation fails, over the error response.<br><br>Both levels run and the operation-level entries run FIRST. They are additive rather than an override: a fault entry is a handler, not a setting, so an operation-specific notification and an agent-wide audit hook both fire.|
|resilience|[Resilience](#schemaresilience)|false|none|Backend/route timeout configuration. Maps to Envoy RouteAction timeouts. Can be set at the API level (applies to all routes) and/or the operation level (applies to that operation's route). When set at both levels, the operation-level value takes precedence. When unset, the gateway's global route timeout defaults apply.|

## A2AAgentCard

<a id="schemaa2aagentcard"></a>
<a id="schema_A2AAgentCard"></a>
<a id="tocSa2aagentcard"></a>
<a id="tocsa2aagentcard"></a>

```json
{
  "public": {
    "mode": "managed",
    "content": {
      "name": "Weather Agent",
      "version": "1.0.0",
      "supportedInterfaces": [
        {
          "protocolBinding": "JSONRPC",
          "protocolVersion": "1.0",
          "url": "https://agents.example.com/weather/rpc"
        }
      ],
      "capabilities": {
        "streaming": true,
        "extendedAgentCard": true
      }
    }
  },
  "protected": {
    "mode": "managed",
    "content": {
      "name": "Weather Agent",
      "version": "1.0.0",
      "supportedInterfaces": [
        {
          "protocolBinding": "JSONRPC",
          "protocolVersion": "1.0",
          "url": "https://agents.example.com/weather/rpc"
        }
      ],
      "capabilities": {
        "streaming": true,
        "extendedAgentCard": true
      },
      "skills": [
        {
          "id": "get_forecast_history",
          "name": "Get forecast history"
        }
      ]
    }
  }
}

```

Public Agent Card configuration and optional protected Agent Card configuration for the authenticated A2A GetExtendedAgentCard operation.
The whole block is optional, and so is `public`. When either is omitted the gateway serves the public Agent Card in `passthrough` mode at /.well-known/agent-card.json, with `rewriteUrls` disabled and no public Agent Card policies — the same configuration as writing that block out explicitly. Omitting `protected` is *not* equivalent to omitting `public`: it keeps the compatibility behaviour described on that schema and is never turned into an explicit protected configuration by defaulting.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|public|[A2APublicAgentCard](#schemaa2apublicagentcard)|false|none|Public Agent Card serving. `mode` selects whether the card is proxied from the upstream (`passthrough`) or validated, stored, and served by the gateway (`managed`), and defaults to `passthrough` when omitted. Mode-specific rules are enforced at deploy time, not by this schema: `managed` requires `content`; `passthrough` accepts neither `content` nor `signing`, because the gateway does not parse or sign a proxied card, and only `passthrough` accepts `rewriteUrls`.|
|protected|[A2AProtectedAgentCard](#schemaa2aprotectedagentcard)|false|none|Authenticated extended Agent Card. It is served through the canonical GetExtendedAgentCard operation and uses that operation's policy chain — the policies in spec.a2a.operationConfigs, then any matching entry in spec.a2a.operationConfigs.operations. Public Agent Card policies never run for it, and it has no custom path or local policy list, because it is an A2A operation rather than a document at a location.<br>This block is optional, and omitting it is the same as configuring `passthrough` with `rewriteUrls` disabled: the extended Agent Card is guarded for every Agent. Writing the block out only chooses how the card is produced — whether the gateway serves a document of its own (`managed`) or forwards the authenticated request (`passthrough`) — and, for `passthrough`, whether the proxied response's interface URLs are rewritten. Unlike `public`, an omitted block is never materialized into an explicit protected configuration.<br>The gateway requires the request to have been authenticated by a policy in the Agent's own chain before the card is returned or proxied, and answers 401 otherwise. That applies in every mode and is not configurable: an Agent that attaches no authentication policy therefore fails closed instead of publishing its extended card, whether or not it declared this block. Where authentication sits among the configured policies is the Agent author's choice.<br>Unlike `public`, which is required and whose `mode` must be stated, this block defaults, because the safe reading of an author's silence about the more privileged of the two representations is to protect it.<br>Mode-specific rules are enforced at deploy time, not by this schema: `managed` requires `content`; `passthrough` accepts neither `content` nor `signing`, because the gateway does not parse or sign a proxied card, and only `passthrough` accepts `rewriteUrls`. When the public Agent Card is `managed`, it should additionally declare `capabilities.extendedAgentCard: true`, since that is what tells a client the operation exists at all. The declaration is recommended and is not enforced at deploy time.|

## A2APublicAgentCard

<a id="schemaa2apublicagentcard"></a>
<a id="schema_A2APublicAgentCard"></a>
<a id="tocSa2apublicagentcard"></a>
<a id="tocsa2apublicagentcard"></a>

```json
{
  "mode": "managed",
  "path": "/.well-known/agent-card.json",
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "rewriteUrls": true,
  "content": {
    "name": "Weather Agent",
    "description": "Provides weather information",
    "version": "1.0.0",
    "supportedInterfaces": [
      {
        "protocolBinding": "JSONRPC",
        "protocolVersion": "1.0",
        "url": "https://agents.example.com/weather/rpc"
      }
    ],
    "capabilities": {
      "streaming": true
    },
    "securitySchemes": {
      "gateway-jwt": {
        "openIdConnectSecurityScheme": {
          "openIdConnectUrl": "https://idp.example.com/.well-known/openid-configuration"
        }
      }
    },
    "securityRequirements": [
      {
        "schemes": {
          "gateway-jwt": {
            "list": [
              "a2a.invoke"
            ]
          }
        }
      }
    ],
    "defaultInputModes": [
      "text/plain"
    ],
    "defaultOutputModes": [
      "text/plain"
    ],
    "skills": [
      {
        "id": "get_weather",
        "name": "Get weather",
        "description": "Gets weather information",
        "tags": [
          "weather"
        ]
      }
    ]
  },
  "signing": {
    "enabled": false
  }
}

```

Public Agent Card serving. `mode` selects whether the card is proxied from the upstream (`passthrough`) or validated, stored, and served by the gateway (`managed`), and defaults to `passthrough` when omitted. Mode-specific rules are enforced at deploy time, not by this schema: `managed` requires `content`; `passthrough` accepts neither `content` nor `signing`, because the gateway does not parse or sign a proxied card, and only `passthrough` accepts `rewriteUrls`.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|mode|string|false|none|How the public Agent Card is produced. Defaults to `passthrough`, which is also what an omitted `public` or `agentCard` block resolves to.|
|path|[A2AAgentCardPath](#schemaa2aagentcardpath)|false|none|Exact gateway-facing Agent Card path relative to spec.context. When omitted, the gateway uses /.well-known/agent-card.json. A custom path replaces that default route rather than creating an additional alias. In passthrough mode this does not change the upstream discovery path.|
|policies|[[Policy](#schemapolicy)]|false|none|Ordered policies applied only to public Agent Card serving.|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when serving the public Agent Card fails, over the error response.<br><br>Separate from spec.a2a.operationConfigs.faultPolicies for the same reason the policies list is: discovery is reachable before any operation is invoked, and an agent that leaves its card unauthenticated while guarding its operations would otherwise have the operations' handlers fire for a discovery failure.|
|rewriteUrls|[A2ACardRewriteUrls](#schemaa2acardrewriteurls)|false|none|Whether the gateway rewrites `supportedInterfaces[].url` in a proxied Agent Card response so each entry points at the gateway endpoint serving that protocol binding, using the original request's HTTP or HTTPS scheme and the authority the client reached the gateway on.<br>Valid only in `passthrough` mode, and rejected at deploy time in `managed` mode, where the gateway already owns the document and its interfaces are validated against the configured transports instead.<br>Defaults to true. A proxied card advertises the URLs the agent is reachable at, so forwarding it unchanged tells every client to bypass the gateway that was put in front of the agent — the default therefore points those URLs at the gateway. Every interface is rewritten: one whose binding the Agent's configured transports do not expose has no gateway endpoint of its own, so it is given the endpoint of the first configured transport rather than keeping the agent's own URL. The gateway does not serve that binding, so a client selecting it is refused by the gateway instead of reaching the agent directly. The gateway buffers the card response (up to 1 MiB) and drops the upstream `signatures` block, which no longer covers the returned bytes; it never signs a passthrough card, so a rewritten card is unsigned. Enabling it does not make the card's security declarations verifiable.<br>Set it to false to forward the proxied response — signatures included — byte-for-byte, accepting that clients configured from the card will not traverse the gateway.|
|content|[A2AAgentCardDocument](#schemaa2aagentcarddocument)|false|none|Complete A2A 1.0 Agent Card represented as a structured JSON object. JSON can be embedded directly because JSON object syntax is valid YAML. The controller additionally validates this object against the complete A2A Agent Card model for spec.a2a.protocolVersion, taken from the vendored A2A protocol definition (specification/a2a.proto). The document is stored and served as supplied — the gateway never rewrites it — so extension fields are preserved.|
|signing|[A2ACardSigning](#schemaa2acardsigning)|false|none|Optional signing configuration for a managed Agent Card. Passthrough cards cannot configure gateway signing. Agent authors only enable or disable signing: the active key, its key identifier, and the JWS algorithm are selected from administrator-owned gateway system configuration at signing time, so rotating the key — including to a key using a different algorithm — requires no edit to any Agent. A card is re-signed when its Agent is next deployed, not when the key rotates; until then it keeps verifying against the retired key, which stays published while any stored card references it.|

##### Enumerated Values

|Property|Value|
|---|---|
|mode|managed|
|mode|passthrough|

## A2AProtectedAgentCard

<a id="schemaa2aprotectedagentcard"></a>
<a id="schema_A2AProtectedAgentCard"></a>
<a id="tocSa2aprotectedagentcard"></a>
<a id="tocsa2aprotectedagentcard"></a>

```json
{
  "mode": "managed",
  "rewriteUrls": true,
  "content": {
    "name": "Weather Agent",
    "description": "Provides weather information",
    "version": "1.0.0",
    "supportedInterfaces": [
      {
        "protocolBinding": "JSONRPC",
        "protocolVersion": "1.0",
        "url": "https://agents.example.com/weather/rpc"
      }
    ],
    "capabilities": {
      "streaming": true
    },
    "securitySchemes": {
      "gateway-jwt": {
        "openIdConnectSecurityScheme": {
          "openIdConnectUrl": "https://idp.example.com/.well-known/openid-configuration"
        }
      }
    },
    "securityRequirements": [
      {
        "schemes": {
          "gateway-jwt": {
            "list": [
              "a2a.invoke"
            ]
          }
        }
      }
    ],
    "defaultInputModes": [
      "text/plain"
    ],
    "defaultOutputModes": [
      "text/plain"
    ],
    "skills": [
      {
        "id": "get_weather",
        "name": "Get weather",
        "description": "Gets weather information",
        "tags": [
          "weather"
        ]
      }
    ]
  },
  "signing": {
    "enabled": false
  }
}

```

Authenticated extended Agent Card. It is served through the canonical GetExtendedAgentCard operation and uses that operation's policy chain — the policies in spec.a2a.operationConfigs, then any matching entry in spec.a2a.operationConfigs.operations. Public Agent Card policies never run for it, and it has no custom path or local policy list, because it is an A2A operation rather than a document at a location.
This block is optional, and omitting it is the same as configuring `passthrough` with `rewriteUrls` disabled: the extended Agent Card is guarded for every Agent. Writing the block out only chooses how the card is produced — whether the gateway serves a document of its own (`managed`) or forwards the authenticated request (`passthrough`) — and, for `passthrough`, whether the proxied response's interface URLs are rewritten. Unlike `public`, an omitted block is never materialized into an explicit protected configuration.
The gateway requires the request to have been authenticated by a policy in the Agent's own chain before the card is returned or proxied, and answers 401 otherwise. That applies in every mode and is not configurable: an Agent that attaches no authentication policy therefore fails closed instead of publishing its extended card, whether or not it declared this block. Where authentication sits among the configured policies is the Agent author's choice.
Unlike `public`, which is required and whose `mode` must be stated, this block defaults, because the safe reading of an author's silence about the more privileged of the two representations is to protect it.
Mode-specific rules are enforced at deploy time, not by this schema: `managed` requires `content`; `passthrough` accepts neither `content` nor `signing`, because the gateway does not parse or sign a proxied card, and only `passthrough` accepts `rewriteUrls`. When the public Agent Card is `managed`, it should additionally declare `capabilities.extendedAgentCard: true`, since that is what tells a client the operation exists at all. The declaration is recommended and is not enforced at deploy time.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|mode|string|true|none|How the protected Agent Card is produced. `managed` serves the supplied `content` from the gateway, and the request never reaches the upstream. `passthrough` forwards the authenticated request and proxies the upstream's own response, unchanged unless `rewriteUrls` is enabled.|
|rewriteUrls|[A2ACardRewriteUrls](#schemaa2acardrewriteurls)|false|none|Whether the gateway rewrites `supportedInterfaces[].url` in a proxied Agent Card response so each entry points at the gateway endpoint serving that protocol binding, using the original request's HTTP or HTTPS scheme and the authority the client reached the gateway on.<br>Valid only in `passthrough` mode, and rejected at deploy time in `managed` mode, where the gateway already owns the document and its interfaces are validated against the configured transports instead.<br>Defaults to true. A proxied card advertises the URLs the agent is reachable at, so forwarding it unchanged tells every client to bypass the gateway that was put in front of the agent — the default therefore points those URLs at the gateway. Every interface is rewritten: one whose binding the Agent's configured transports do not expose has no gateway endpoint of its own, so it is given the endpoint of the first configured transport rather than keeping the agent's own URL. The gateway does not serve that binding, so a client selecting it is refused by the gateway instead of reaching the agent directly. The gateway buffers the card response (up to 1 MiB) and drops the upstream `signatures` block, which no longer covers the returned bytes; it never signs a passthrough card, so a rewritten card is unsigned. Enabling it does not make the card's security declarations verifiable.<br>Set it to false to forward the proxied response — signatures included — byte-for-byte, accepting that clients configured from the card will not traverse the gateway.|
|content|[A2AAgentCardDocument](#schemaa2aagentcarddocument)|false|none|Complete A2A 1.0 Agent Card represented as a structured JSON object. JSON can be embedded directly because JSON object syntax is valid YAML. The controller additionally validates this object against the complete A2A Agent Card model for spec.a2a.protocolVersion, taken from the vendored A2A protocol definition (specification/a2a.proto). The document is stored and served as supplied — the gateway never rewrites it — so extension fields are preserved.|
|signing|[A2ACardSigning](#schemaa2acardsigning)|false|none|Optional signing configuration for a managed Agent Card. Passthrough cards cannot configure gateway signing. Agent authors only enable or disable signing: the active key, its key identifier, and the JWS algorithm are selected from administrator-owned gateway system configuration at signing time, so rotating the key — including to a key using a different algorithm — requires no edit to any Agent. A card is re-signed when its Agent is next deployed, not when the key rotates; until then it keeps verifying against the retired key, which stays published while any stored card references it.|

##### Enumerated Values

|Property|Value|
|---|---|
|mode|managed|
|mode|passthrough|

## A2ACardRewriteUrls

<a id="schemaa2acardrewriteurls"></a>
<a id="schema_A2ACardRewriteUrls"></a>
<a id="tocSa2acardrewriteurls"></a>
<a id="tocsa2acardrewriteurls"></a>

```json
true

```

Whether the gateway rewrites `supportedInterfaces[].url` in a proxied Agent Card response so each entry points at the gateway endpoint serving that protocol binding, using the original request's HTTP or HTTPS scheme and the authority the client reached the gateway on.
Valid only in `passthrough` mode, and rejected at deploy time in `managed` mode, where the gateway already owns the document and its interfaces are validated against the configured transports instead.
Defaults to true. A proxied card advertises the URLs the agent is reachable at, so forwarding it unchanged tells every client to bypass the gateway that was put in front of the agent — the default therefore points those URLs at the gateway. Every interface is rewritten: one whose binding the Agent's configured transports do not expose has no gateway endpoint of its own, so it is given the endpoint of the first configured transport rather than keeping the agent's own URL. The gateway does not serve that binding, so a client selecting it is refused by the gateway instead of reaching the agent directly. The gateway buffers the card response (up to 1 MiB) and drops the upstream `signatures` block, which no longer covers the returned bytes; it never signs a passthrough card, so a rewritten card is unsigned. Enabling it does not make the card's security declarations verifiable.
Set it to false to forward the proxied response — signatures included — byte-for-byte, accepting that clients configured from the card will not traverse the gateway.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|boolean|false|none|Whether the gateway rewrites `supportedInterfaces[].url` in a proxied Agent Card response so each entry points at the gateway endpoint serving that protocol binding, using the original request's HTTP or HTTPS scheme and the authority the client reached the gateway on.<br>Valid only in `passthrough` mode, and rejected at deploy time in `managed` mode, where the gateway already owns the document and its interfaces are validated against the configured transports instead.<br>Defaults to true. A proxied card advertises the URLs the agent is reachable at, so forwarding it unchanged tells every client to bypass the gateway that was put in front of the agent — the default therefore points those URLs at the gateway. Every interface is rewritten: one whose binding the Agent's configured transports do not expose has no gateway endpoint of its own, so it is given the endpoint of the first configured transport rather than keeping the agent's own URL. The gateway does not serve that binding, so a client selecting it is refused by the gateway instead of reaching the agent directly. The gateway buffers the card response (up to 1 MiB) and drops the upstream `signatures` block, which no longer covers the returned bytes; it never signs a passthrough card, so a rewritten card is unsigned. Enabling it does not make the card's security declarations verifiable.<br>Set it to false to forward the proxied response — signatures included — byte-for-byte, accepting that clients configured from the card will not traverse the gateway.|

## A2AAgentCardPath

<a id="schemaa2aagentcardpath"></a>
<a id="schema_A2AAgentCardPath"></a>
<a id="tocSa2aagentcardpath"></a>
<a id="tocsa2aagentcardpath"></a>

```json
"/.well-known/agent-card.json"

```

Exact gateway-facing Agent Card path relative to spec.context. When omitted, the gateway uses /.well-known/agent-card.json. A custom path replaces that default route rather than creating an additional alias. In passthrough mode this does not change the upstream discovery path.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|string|false|none|Exact gateway-facing Agent Card path relative to spec.context. When omitted, the gateway uses /.well-known/agent-card.json. A custom path replaces that default route rather than creating an additional alias. In passthrough mode this does not change the upstream discovery path.|

## A2AAgentCardDocument

<a id="schemaa2aagentcarddocument"></a>
<a id="schema_A2AAgentCardDocument"></a>
<a id="tocSa2aagentcarddocument"></a>
<a id="tocsa2aagentcarddocument"></a>

```json
{
  "name": "Weather Agent",
  "description": "Provides weather information",
  "version": "1.0.0",
  "supportedInterfaces": [
    {
      "protocolBinding": "JSONRPC",
      "protocolVersion": "1.0",
      "url": "https://agents.example.com/weather/rpc"
    }
  ],
  "capabilities": {
    "streaming": true
  },
  "securitySchemes": {
    "gateway-jwt": {
      "openIdConnectSecurityScheme": {
        "openIdConnectUrl": "https://idp.example.com/.well-known/openid-configuration"
      }
    }
  },
  "securityRequirements": [
    {
      "schemes": {
        "gateway-jwt": {
          "list": [
            "a2a.invoke"
          ]
        }
      }
    }
  ],
  "defaultInputModes": [
    "text/plain"
  ],
  "defaultOutputModes": [
    "text/plain"
  ],
  "skills": [
    {
      "id": "get_weather",
      "name": "Get weather",
      "description": "Gets weather information",
      "tags": [
        "weather"
      ]
    }
  ]
}

```

Complete A2A 1.0 Agent Card represented as a structured JSON object. JSON can be embedded directly because JSON object syntax is valid YAML. The controller additionally validates this object against the complete A2A Agent Card model for spec.a2a.protocolVersion, taken from the vendored A2A protocol definition (specification/a2a.proto). The document is stored and served as supplied — the gateway never rewrites it — so extension fields are preserved.

#### Properties

*None*

## A2ACardSigning

<a id="schemaa2acardsigning"></a>
<a id="schema_A2ACardSigning"></a>
<a id="tocSa2acardsigning"></a>
<a id="tocsa2acardsigning"></a>

```json
{
  "enabled": false
}

```

Optional signing configuration for a managed Agent Card. Passthrough cards cannot configure gateway signing. Agent authors only enable or disable signing: the active key, its key identifier, and the JWS algorithm are selected from administrator-owned gateway system configuration at signing time, so rotating the key — including to a key using a different algorithm — requires no edit to any Agent. A card is re-signed when its Agent is next deployed, not when the key rotates; until then it keeps verifying against the retired key, which stays published while any stored card references it.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|enabled|boolean|true|none|Whether the gateway signs the managed card it serves, using the active Agent Card signing key configured by the gateway administrator.|

## ErrorResponse

<a id="schemaerrorresponse"></a>
<a id="schema_ErrorResponse"></a>
<a id="tocSerrorresponse"></a>
<a id="tocserrorresponse"></a>

```json
{
  "status": "error",
  "message": "Configuration validation failed",
  "errors": [
    {
      "field": "spec.context",
      "message": "Context must start with / and cannot end with /"
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|none|
|message|string|true|none|High-level error description|
|errors|[[ValidationError](#schemavalidationerror)]|false|none|Detailed validation errors|

## ValidationError

<a id="schemavalidationerror"></a>
<a id="schema_ValidationError"></a>
<a id="tocSvalidationerror"></a>
<a id="tocsvalidationerror"></a>

```json
{
  "field": "spec.context",
  "message": "Context must start with / and cannot end with /"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|field|string|false|none|Field that failed validation|
|message|string|false|none|Human-readable error message|

## BudgetRequest

<a id="schemabudgetrequest"></a>
<a id="schema_BudgetRequest"></a>
<a id="tocSbudgetrequest"></a>
<a id="tocsbudgetrequest"></a>

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Budget",
  "metadata": {
    "name": "research-team-monthly"
  },
  "spec": {
    "limit": {
      "amount": "500.00",
      "period": "month",
      "action": "block",
      "blockAt": 95
    },
    "filters": [
      {
        "type": "llmProvider",
        "id": "openai"
      },
      {
        "type": "attribute",
        "expression": "'research' in request.Auth.Claims[\"groups\"]"
      }
    ]
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Budget specification version|
|kind|string|true|none|Budget kind|
|metadata|[BudgetMetadata](#schemabudgetmetadata)|true|none|none|
|spec|[BudgetSpec](#schemabudgetspec)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.choreolabs.com/v1|
|kind|Budget|

## Budget

<a id="schemabudget"></a>
<a id="schema_Budget"></a>
<a id="tocSbudget"></a>
<a id="tocsbudget"></a>

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Budget",
  "metadata": {
    "name": "research-team-monthly",
    "labels": [
      "string"
    ],
    "annotations": {
      "property1": "string",
      "property2": "string"
    }
  },
  "spec": {
    "budgetKey": "research-team-2027",
    "status": "active",
    "limit": {
      "amount": "100.00",
      "period": "day",
      "action": "block",
      "blockAt": 100,
      "splitBy": {
        "type": "llmProvider",
        "expression": "string"
      }
    },
    "filters": [
      {
        "type": "llmProvider",
        "id": "string",
        "project": "string",
        "expression": "string"
      }
    ],
    "exemptions": [
      {
        "type": "attribute",
        "expression": "string",
        "id": "string",
        "project": "string"
      }
    ]
  },
  "status": {
    "id": "team-daily",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z",
    "currentPeriod": {
      "periodStart": "2026-11-01",
      "spent": "312.40",
      "unpricedRequests": 0
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Budget specification version|
|kind|string|true|none|Budget kind|
|metadata|[BudgetMetadata](#schemabudgetmetadata)|true|none|none|
|spec|[BudgetSpec](#schemabudgetspec)|true|none|none|
|status|[BudgetStatus](#schemabudgetstatus)|false|read-only|Server-managed fields. Populated on responses.|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.choreolabs.com/v1|
|kind|Budget|

## BudgetStatus

<a id="schemabudgetstatus"></a>
<a id="schema_BudgetStatus"></a>
<a id="tocSbudgetstatus"></a>
<a id="tocsbudgetstatus"></a>

```json
{
  "id": "team-daily",
  "createdAt": "2026-04-24T07:21:13Z",
  "updatedAt": "2026-04-24T07:21:13Z",
  "currentPeriod": {
    "periodStart": "2026-11-01",
    "spent": "312.40",
    "unpricedRequests": 0
  }
}

```

Server-managed information for a budget. A budget is not deployed or undeployed: spec.status says whether it is enforced, so there is no state or deployedAt.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|Unique identifier assigned by the server (equal to metadata.name)|
|createdAt|string(date-time)|false|none|Timestamp when the budget was first created (UTC)|
|updatedAt|string(date-time)|false|none|Timestamp when the budget was last updated (UTC)|
|currentPeriod|[BudgetCurrentPeriod](#schemabudgetcurrentperiod)|false|none|Spend in the current period, as the control plane shows it: totals include every gateway sharing the counter store.|

## BudgetCurrentPeriod

<a id="schemabudgetcurrentperiod"></a>
<a id="schema_BudgetCurrentPeriod"></a>
<a id="tocSbudgetcurrentperiod"></a>
<a id="tocsbudgetcurrentperiod"></a>

```json
{
  "periodStart": "2026-11-01",
  "spent": "312.40",
  "unpricedRequests": 0
}

```

Spend in the current period, as the control plane shows it: totals include every gateway sharing the counter store.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|periodStart|string(date)|true|none|none|
|spent|string|true|none|USD, total across the budget's usages|
|unpricedRequests|integer(int64)|true|none|Requests charged $0 this period because they had no price|

## BudgetUsageListResponse

<a id="schemabudgetusagelistresponse"></a>
<a id="schema_BudgetUsageListResponse"></a>
<a id="tocSbudgetusagelistresponse"></a>
<a id="tocsbudgetusagelistresponse"></a>

```json
{
  "periodStart": "2019-08-24",
  "usages": [
    {
      "usage": {
        "property1": "string",
        "property2": "string"
      },
      "spent": "104.21",
      "unpricedRequests": 0
    }
  ],
  "total": 0,
  "limit": 0,
  "offset": 0
}

```

A page of a budget's usage, one row per usage, in the current period

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|periodStart|string(date)|true|none|none|
|usages|[[BudgetUsageEntry](#schemabudgetusageentry)]|true|none|[One usage's spend this period]|
|total|integer|true|none|none|
|limit|integer|true|none|none|
|offset|integer|true|none|none|

## BudgetUsageEntry

<a id="schemabudgetusageentry"></a>
<a id="schema_BudgetUsageEntry"></a>
<a id="tocSbudgetusageentry"></a>
<a id="tocsbudgetusageentry"></a>

```json
{
  "usage": {
    "property1": "string",
    "property2": "string"
  },
  "spent": "104.21",
  "unpricedRequests": 0
}

```

One usage's spend this period

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|usage|object|true|none|The allocated values, e.g. {"apiKey":"team-red"}; empty when shared|
|» **additionalProperties**|string|false|none|none|
|spent|string|true|none|USD|
|unpricedRequests|integer(int64)|true|none|none|

## BudgetMetadata

<a id="schemabudgetmetadata"></a>
<a id="schema_BudgetMetadata"></a>
<a id="tocSbudgetmetadata"></a>
<a id="tocsbudgetmetadata"></a>

```json
{
  "name": "research-team-monthly",
  "labels": [
    "string"
  ],
  "annotations": {
    "property1": "string",
    "property2": "string"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|The budget's handle, unique on the gateway. Lowercase letters, digits, '-' and '.'.|
|labels|[string]|false|none|One-word labels to organize and find budgets. Not used to enforce; kept with the budget. At most 10, no repeats; each 1-63 characters of letters, digits, '.', '_' or '-', starting and ending with a letter or digit (no spaces).|
|annotations|object|false|none|Non-identifying metadata, as on the gateway's other kinds. gateway.api-platform.wso2.com/artifact-id sets the budget's UUID, which cannot change afterwards; without it the gateway assigns one. Other annotations are ignored.|
|» **additionalProperties**|string|false|none|none|

## BudgetSpec

<a id="schemabudgetspec"></a>
<a id="schema_BudgetSpec"></a>
<a id="tocSbudgetspec"></a>
<a id="tocsbudgetspec"></a>

```json
{
  "budgetKey": "research-team-2027",
  "status": "active",
  "limit": {
    "amount": "100.00",
    "period": "day",
    "action": "block",
    "blockAt": 100,
    "splitBy": {
      "type": "llmProvider",
      "expression": "string"
    }
  },
  "filters": [
    {
      "type": "llmProvider",
      "id": "string",
      "project": "string",
      "expression": "string"
    }
  ],
  "exemptions": [
    {
      "type": "attribute",
      "expression": "string",
      "id": "string",
      "project": "string"
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|budgetKey|string|false|none|What the budget's spend is counted under: 1-64 letters, digits, '.', '_' or '-'. Without it, the budget's name. It cannot change afterwards, and no two budgets of the gateway may count under the same key.|
|status|string|false|none|An inactive budget is kept but matches no traffic.|
|limit|[BudgetLimit](#schemabudgetlimit)|true|none|none|
|filters|[[BudgetFilter](#schemabudgetfilter)]|false|none|Which LLM usage the budget counts. Filters of different types must all match (AND); several of one type are alternatives (OR), except attribute filters, each of which must hold. Empty means all LLM usage.|
|exemptions|[[BudgetExemption](#schemabudgetexemption)]|false|none|Matching traffic is left out of this budget.|

##### Enumerated Values

|Property|Value|
|---|---|
|status|active|
|status|inactive|

## BudgetLimit

<a id="schemabudgetlimit"></a>
<a id="schema_BudgetLimit"></a>
<a id="tocSbudgetlimit"></a>
<a id="tocsbudgetlimit"></a>

```json
{
  "amount": "100.00",
  "period": "day",
  "action": "block",
  "blockAt": 100,
  "splitBy": {
    "type": "llmProvider",
    "expression": "string"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|amount|string|true|none|A positive amount with up to 2 decimal places, such as "100.00".|
|period|string|true|none|UTC calendar day, ISO week starting Monday, or calendar month.|
|action|string|true|none|block refuses requests at the block point; allow only counts.|
|blockAt|integer|false|none|Percentage of the amount at which a block budget refuses requests.|
|splitBy|[BudgetSplit](#schemabudgetsplit)|false|none|Gives each value of the type its own limit: each LLM provider, project, agent, environment or API key, or each value of an attribute expression. Omitted means one shared limit for all matching usage. Usage with no value of the type (an environment for a request not sent through an agent's LLM proxy, say) is not counted by the budget.|

##### Enumerated Values

|Property|Value|
|---|---|
|period|day|
|period|week|
|period|month|
|action|block|
|action|allow|

## BudgetSplit

<a id="schemabudgetsplit"></a>
<a id="schema_BudgetSplit"></a>
<a id="tocSbudgetsplit"></a>
<a id="tocsbudgetsplit"></a>

```json
{
  "type": "llmProvider",
  "expression": "string"
}

```

Gives each value of the type its own limit: each LLM provider, project, agent, environment or API key, or each value of an attribute expression. Omitted means one shared limit for all matching usage. Usage with no value of the type (an environment for a request not sent through an agent's LLM proxy, say) is not counted by the budget.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|true|none|none|
|expression|string|false|none|attribute only. CEL over the request returning a string or a list of strings.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|llmProvider|
|type|project|
|type|agent|
|type|environment|
|type|apiKey|
|type|attribute|

## BudgetFilter

<a id="schemabudgetfilter"></a>
<a id="schema_BudgetFilter"></a>
<a id="tocSbudgetfilter"></a>
<a id="tocsbudgetfilter"></a>

```json
{
  "type": "llmProvider",
  "id": "string",
  "project": "string",
  "expression": "string"
}

```

One condition on the LLM usage the budget counts. Filters of different types combine with AND; several filters of the same type (not attribute) are alternatives, combined with OR: two project filters count the usage of either project. List a type either once without an id (any value), or once per value it is limited to, never both and never the same value twice; a type with named values cannot be the split. Each attribute filter is its own condition, and all of them must hold (write OR inside the expression). llmProvider is the LLM provider handle; project and agent are the project and agent of an agent's LLM proxy (its project-id and agent-id annotations); environment is the environment of an agent's LLM proxy (its environment-id annotation), named by its id (required for a filter); apiKey is the name of the API key the request authenticated with; attribute is a CEL condition over the request (token claims). A project, agent or apiKey filter without an id matches any one: requests that carry that value at all (an agent filter without an id leaves out requests sent straight to a provider).

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|true|none|none|
|id|string|false|none|The LLM provider, project, agent, API key or environment name. Required for llmProvider and environment; omitted for project, agent or apiKey means any one. Not for an attribute.|
|project|string|false|none|agent only, with id: the agent's project; agent names are unique only per project. Omit both for any agent.|
|expression|string|false|none|attribute only. CEL condition over the request, returning bool.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|llmProvider|
|type|project|
|type|agent|
|type|apiKey|
|type|environment|
|type|attribute|

## BudgetExemption

<a id="schemabudgetexemption"></a>
<a id="schema_BudgetExemption"></a>
<a id="tocSbudgetexemption"></a>
<a id="tocsbudgetexemption"></a>

```json
{
  "type": "attribute",
  "expression": "string",
  "id": "string",
  "project": "string"
}

```

Traffic left out of the budget: an attribute condition (expression), a project (id), an LLM provider, an API key or an environment (id), or an agent (id and its project).

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|true|none|none|
|expression|string|false|none|attribute only. CEL condition over the request.|
|id|string|false|none|The project, agent, LLM provider, API key or environment name.|
|project|string|false|none|agent only. The agent's project.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|attribute|
|type|project|
|type|agent|
|type|llmProvider|
|type|apiKey|
|type|environment|

## LLMProviderTemplateRequest

<a id="schemallmprovidertemplaterequest"></a>
<a id="schema_LLMProviderTemplateRequest"></a>
<a id="tocSllmprovidertemplaterequest"></a>
<a id="tocsllmprovidertemplaterequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "LlmProviderTemplate",
  "metadata": {
    "name": "openai-template"
  },
  "spec": {
    "displayName": "OpenAI",
    "promptTokens": {
      "location": "payload",
      "identifier": "$.usage.prompt_tokens"
    },
    "completionTokens": {
      "location": "payload",
      "identifier": "$.usage.completion_tokens"
    },
    "totalTokens": {
      "location": "payload",
      "identifier": "$.usage.total_tokens"
    },
    "remainingTokens": {
      "location": "header",
      "identifier": "x-ratelimit-remaining-tokens"
    },
    "requestModel": {
      "location": "payload",
      "identifier": "$.model"
    },
    "responseModel": {
      "location": "payload",
      "identifier": "$.model"
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Template specification version|
|kind|string|true|none|Template kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[LLMProviderTemplateData](#schemallmprovidertemplatedata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|LlmProviderTemplate|

## LLMProviderTemplate

<a id="schemallmprovidertemplate"></a>
<a id="schema_LLMProviderTemplate"></a>
<a id="tocSllmprovidertemplate"></a>
<a id="tocsllmprovidertemplate"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "LlmProviderTemplate",
  "metadata": {
    "name": "openai-template"
  },
  "spec": {
    "displayName": "OpenAI",
    "promptTokens": {
      "location": "payload",
      "identifier": "$.usage.prompt_tokens"
    },
    "completionTokens": {
      "location": "payload",
      "identifier": "$.usage.completion_tokens"
    },
    "totalTokens": {
      "location": "payload",
      "identifier": "$.usage.total_tokens"
    },
    "remainingTokens": {
      "location": "header",
      "identifier": "x-ratelimit-remaining-tokens"
    },
    "requestModel": {
      "location": "payload",
      "identifier": "$.model"
    },
    "responseModel": {
      "location": "payload",
      "identifier": "$.model"
    }
  },
  "status": {
    "id": "openai-template",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[LLMProviderTemplateRequest](#schemallmprovidertemplaterequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## LLMProviderTemplateData

<a id="schemallmprovidertemplatedata"></a>
<a id="schema_LLMProviderTemplateData"></a>
<a id="tocSllmprovidertemplatedata"></a>
<a id="tocsllmprovidertemplatedata"></a>

```json
{
  "displayName": "OpenAI",
  "groupId": "openai",
  "managedBy": "wso2",
  "version": "v1.0",
  "promptTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "completionTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "totalTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "remainingTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "requestModel": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "responseModel": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cachedTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cacheWriteTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cacheWrite1hTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "reasoningTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "audioInputTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "audioOutputTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "serviceTier": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "providerFields": {
    "property1": {
      "location": "payload",
      "identifier": "$.usage.inputTokens",
      "fallbackIdentifiers": [
        "$.usage.input_tokens",
        "$.usage.prompt_tokens"
      ],
      "valueMap": {
        "ON_DEMAND_PRIORITY": "priority",
        "ON_DEMAND_FLEX": "flex"
      }
    },
    "property2": {
      "location": "payload",
      "identifier": "$.usage.inputTokens",
      "fallbackIdentifiers": [
        "$.usage.input_tokens",
        "$.usage.prompt_tokens"
      ],
      "valueMap": {
        "ON_DEMAND_PRIORITY": "priority",
        "ON_DEMAND_FLEX": "flex"
      }
    }
  },
  "cacheAccounting": "inclusive",
  "resourceMappings": {
    "resources": [
      {
        "resource": "/responses",
        "promptTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "completionTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "totalTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "remainingTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "requestModel": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "responseModel": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "cachedTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "cacheWriteTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "cacheWrite1hTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "reasoningTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "audioInputTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "audioOutputTokens": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "serviceTier": {
          "location": "payload",
          "identifier": "$.usage.inputTokens",
          "fallbackIdentifiers": [
            "$.usage.input_tokens",
            "$.usage.prompt_tokens"
          ],
          "valueMap": {
            "ON_DEMAND_PRIORITY": "priority",
            "ON_DEMAND_FLEX": "flex"
          }
        },
        "cacheAccounting": "inclusive"
      }
    ]
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable LLM Template name|
|groupId|string|false|none|Stable family-grouping identifier shared by every version of this<br>template. Multiple versions with the same groupId but different<br>handles are surfaced as versions of one template. Defaults to<br>metadata.name when omitted.|
|managedBy|string|false|none|Origin of the template. Built-in templates use 'wso2'; custom<br>templates default to 'customer' and may be set to any value.|
|version|string|false|none|Template content version (e.g. v1.0). Multiple versions of the same<br>groupId can coexist; defaults to v1.0 when omitted.|
|promptTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|completionTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|totalTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|remainingTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|requestModel|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|responseModel|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cachedTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cacheWriteTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cacheWrite1hTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|reasoningTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|audioInputTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|audioOutputTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|serviceTier|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|providerFields|object|false|none|Named locations a provider-specific calculator needs but the closed<br>vocabulary does not cover. The value at each location is handed to<br>the calculator as-is; only its position is declared here.|
|» **additionalProperties**|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cacheAccounting|string|false|none|Whether the cached token count reported by the provider is already<br>part of the input token total, or additional to it. One of<br>'inclusive' or 'additive'. Defaults to inclusive when omitted.|
|resourceMappings|[LLMProviderTemplateResourceMappings](#schemallmprovidertemplateresourcemappings)|false|none|none|

## LLMProviderTemplateResourceMappings

<a id="schemallmprovidertemplateresourcemappings"></a>
<a id="schema_LLMProviderTemplateResourceMappings"></a>
<a id="tocSllmprovidertemplateresourcemappings"></a>
<a id="tocsllmprovidertemplateresourcemappings"></a>

```json
{
  "resources": [
    {
      "resource": "/responses",
      "promptTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "completionTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "totalTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "remainingTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "requestModel": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "responseModel": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "cachedTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "cacheWriteTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "cacheWrite1hTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "reasoningTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "audioInputTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "audioOutputTokens": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "serviceTier": {
        "location": "payload",
        "identifier": "$.usage.inputTokens",
        "fallbackIdentifiers": [
          "$.usage.input_tokens",
          "$.usage.prompt_tokens"
        ],
        "valueMap": {
          "ON_DEMAND_PRIORITY": "priority",
          "ON_DEMAND_FLEX": "flex"
        }
      },
      "cacheAccounting": "inclusive"
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|resources|[[LLMProviderTemplateResourceMapping](#schemallmprovidertemplateresourcemapping)]|false|none|none|

## LLMProviderTemplateResourceMapping

<a id="schemallmprovidertemplateresourcemapping"></a>
<a id="schema_LLMProviderTemplateResourceMapping"></a>
<a id="tocSllmprovidertemplateresourcemapping"></a>
<a id="tocsllmprovidertemplateresourcemapping"></a>

```json
{
  "resource": "/responses",
  "promptTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "completionTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "totalTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "remainingTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "requestModel": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "responseModel": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cachedTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cacheWriteTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cacheWrite1hTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "reasoningTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "audioInputTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "audioOutputTokens": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "serviceTier": {
    "location": "payload",
    "identifier": "$.usage.inputTokens",
    "fallbackIdentifiers": [
      "$.usage.input_tokens",
      "$.usage.prompt_tokens"
    ],
    "valueMap": {
      "ON_DEMAND_PRIORITY": "priority",
      "ON_DEMAND_FLEX": "flex"
    }
  },
  "cacheAccounting": "inclusive"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|resource|string|true|none|Resource path pattern for this mapping|
|promptTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|completionTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|totalTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|remainingTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|requestModel|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|responseModel|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cachedTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cacheWriteTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cacheWrite1hTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|reasoningTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|audioInputTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|audioOutputTokens|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|serviceTier|[ExtractionIdentifier](#schemaextractionidentifier)|false|none|none|
|cacheAccounting|string|false|none|Whether the cached token count reported by the provider is already<br>part of the input token total, or additional to it. One of<br>'inclusive' or 'additive'. Overrides the template-level setting for<br>this resource; when omitted, the template-level value is inherited.|

## ExtractionIdentifier

<a id="schemaextractionidentifier"></a>
<a id="schema_ExtractionIdentifier"></a>
<a id="tocSextractionidentifier"></a>
<a id="tocsextractionidentifier"></a>

```json
{
  "location": "payload",
  "identifier": "$.usage.inputTokens",
  "fallbackIdentifiers": [
    "$.usage.input_tokens",
    "$.usage.prompt_tokens"
  ],
  "valueMap": {
    "ON_DEMAND_PRIORITY": "priority",
    "ON_DEMAND_FLEX": "flex"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|location|string|true|none|Where to find the token information|
|identifier|string|true|none|JSONPath expression or header name to identify the token value|
|fallbackIdentifiers|[string]|false|none|Additional locations to try when the primary identifier yields no<br>value, in order. Used where one provider returns several response<br>shapes on the same path.|
|valueMap|object|false|none|Maps values this provider reports onto the vocabulary the gateway<br>bills on. A reported value that is not a key is used unchanged.<br>Used where providers name the same billing tier differently.|
|» **additionalProperties**|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|location|payload|
|location|header|
|location|queryParam|
|location|pathParam|

## LLMProviderConfigurationRequest

<a id="schemallmproviderconfigurationrequest"></a>
<a id="schema_LLMProviderConfigurationRequest"></a>
<a id="tocSllmproviderconfigurationrequest"></a>
<a id="tocsllmproviderconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "LlmProvider",
  "metadata": {
    "name": "wso2-openai-provider"
  },
  "spec": {
    "displayName": "OpenAI Provider",
    "version": "v1.0",
    "template": "openai",
    "context": "/openai/latest",
    "upstream": {
      "url": "https://api.openai.com/v1",
      "auth": {
        "type": "api-key",
        "header": "Authorization",
        "value": "Bearer sk-your-api-key"
      }
    },
    "accessControl": {
      "mode": "deny_all",
      "exceptions": [
        {
          "path": "/chat/completions",
          "methods": [
            "POST"
          ]
        },
        {
          "path": "/models",
          "methods": [
            "GET"
          ]
        },
        {
          "path": "/models/{modelId}",
          "methods": [
            "GET"
          ]
        }
      ]
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Provider specification version|
|kind|string|true|none|Provider kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[LLMProviderConfigData](#schemallmproviderconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|LlmProvider|

## LLMProviderConfiguration

<a id="schemallmproviderconfiguration"></a>
<a id="schema_LLMProviderConfiguration"></a>
<a id="tocSllmproviderconfiguration"></a>
<a id="tocsllmproviderconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "LlmProvider",
  "metadata": {
    "name": "wso2-openai-provider"
  },
  "spec": {
    "displayName": "OpenAI Provider",
    "version": "v1.0",
    "template": "openai",
    "context": "/openai/latest",
    "upstream": {
      "url": "https://api.openai.com/v1",
      "auth": {
        "type": "api-key",
        "header": "Authorization"
      }
    },
    "accessControl": {
      "mode": "deny_all",
      "exceptions": [
        {
          "path": "/chat/completions",
          "methods": [
            "POST"
          ]
        },
        {
          "path": "/models",
          "methods": [
            "GET"
          ]
        },
        {
          "path": "/models/{modelId}",
          "methods": [
            "GET"
          ]
        }
      ]
    }
  },
  "status": {
    "id": "wso2-openai-provider",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z",
    "deployedAt": "2026-04-24T07:21:13Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[LLMProviderConfigurationRequest](#schemallmproviderconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## LLMProviderConfigData

<a id="schemallmproviderconfigdata"></a>
<a id="schema_LLMProviderConfigData"></a>
<a id="tocSllmproviderconfigdata"></a>
<a id="tocsllmproviderconfigdata"></a>

```json
{
  "displayName": "WSO2 OpenAI Provider",
  "version": "v1.0",
  "context": "/openai",
  "vhost": "api.openai.com",
  "template": "openai",
  "exposure": "route",
  "upstreamDefinitions": [
    {
      "name": "my-upstream-1",
      "basePath": "/api/v2",
      "timeout": {
        "connect": "5s"
      },
      "upstreams": [
        {
          "url": "http://prod-backend-1:5000",
          "weight": 80
        }
      ],
      "tls": {
        "identity": "partner-identity",
        "trustedCAs": [
          "partner-ca"
        ],
        "verifyHostName": true
      }
    }
  ],
  "upstream": {
    "url": "http://prod-backend:5000/api/v2",
    "ref": "string",
    "hostRewrite": "auto",
    "tls": {},
    "auth": {
      "type": "api-key",
      "policyName": "string",
      "policyVersion": "string",
      "policyParams": {},
      "header": "string",
      "value": "string"
    },
    "apiVersion": "2024-10-21"
  },
  "accessControl": {
    "mode": "deny_all",
    "exceptions": [
      {
        "path": "/chat/completions",
        "methods": [
          "GET"
        ]
      }
    ]
  },
  "globalPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "operationPolicies": [
    {
      "name": "token-based-ratelimit",
      "version": "v1",
      "executionCondition": "string",
      "paths": [
        {
          "path": "/chat/completions",
          "methods": [
            "GET"
          ],
          "params": {}
        }
      ]
    }
  ],
  "policies": [
    {
      "name": "llm-cost-based-ratelimit",
      "version": "v1",
      "paths": [
        {
          "path": "/chat/completions",
          "methods": [
            "GET"
          ],
          "params": {}
        }
      ]
    }
  ],
  "globalFaultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "operationFaultPolicies": [
    {
      "name": "token-based-ratelimit",
      "version": "v1",
      "executionCondition": "string",
      "paths": [
        {
          "path": "/chat/completions",
          "methods": [
            "GET"
          ],
          "params": {}
        }
      ]
    }
  ],
  "deploymentState": "deployed",
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable LLM Provider name|
|version|string|true|none|Semantic version of the LLM Provider|
|context|string|false|none|Base path for all API routes (must start with /, no trailing slash)|
|vhost|string|false|none|Virtual host name used for routing. Supports standard domain names, subdomains, or wildcard domains. Must follow RFC-compliant hostname rules. Wildcards are only allowed in the left-most label (e.g., *.example.com).|
|template|string|true|none|Template name to use for this LLM Provider|
|exposure|string|false|none|Whether the provider is published as a route of its own. `route` (the default) serves the provider at its context, as it always has. `none` publishes no route: the provider is reachable only through the Models that target it, which call its upstream directly with its upstream credential. A provider with `exposure: none` takes no context, vhost, accessControl, policies or fault policies, and issues no API keys.|
|upstreamDefinitions|[[UpstreamDefinition](#schemaupstreamdefinition)]|false|none|List of reusable upstream definitions with optional timeout configurations. Referenced by upstream.ref.|
|upstream|any|true|none|none|

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[Upstream](#schemaupstream)|false|none|Upstream backend configuration (single target or reference)|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[UpstreamAuth](#schemaupstreamauth)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» *anonymous*|[LLMUpstreamVersion](#schemallmupstreamversion)|false|none|none|

continued

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|accessControl|[LLMAccessControl](#schemallmaccesscontrol)|false|none|Required when `exposure` is `route`; rejected when it is `none`.|
|globalPolicies|[[Policy](#schemapolicy)]|false|none|Global (api-level) policies applied across ALL operations as one shared scope, evaluated before operation-level policies.|
|operationPolicies|[[OperationPolicy](#schemaoperationpolicy)]|false|none|Operation-level policies scoped to specific paths/methods, evaluated after global policies.|
|policies|[[LLMPolicy](#schemallmpolicy)]|false|none|DEPRECATED - use operationPolicies. Still honoured (treated identically to operationPolicies).|
|globalFaultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when a request fails, over the error response. Applies to every operation.<br><br>Each entry is labelled with the source of the failure, so an entry that should see only some failures narrows with executionCondition.|
|operationFaultPolicies|[[OperationPolicy](#schemaoperationpolicy)]|false|none|Fault policies that apply only to this operation, in addition to any declared at the API level. Both levels run, operation-level entries first.|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the LLM Provider is removed from router traffic but configuration and policies are preserved for potential redeployment.|
|resilience|[Resilience](#schemaresilience)|false|none|API-level backend/route timeout configuration. Applies to all routes generated for this LLM Provider (the routes that forward traffic upstream). Supported at the API level only - LLM routes are synthesized by the gateway, so there is no operation-level override.|

##### Enumerated Values

|Property|Value|
|---|---|
|exposure|route|
|exposure|none|
|deploymentState|deployed|
|deploymentState|undeployed|

## UpstreamAuth

<a id="schemaupstreamauth"></a>
<a id="schema_UpstreamAuth"></a>
<a id="tocSupstreamauth"></a>
<a id="tocsupstreamauth"></a>

```json
{
  "auth": {
    "type": "api-key",
    "policyName": "string",
    "policyVersion": "string",
    "policyParams": {},
    "header": "string",
    "value": "string"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|auth|object|false|none|none|
|» type|string|true|none|"api-key" attaches the built-in set-headers policy by default (overridable via policyName) and accepts either the generic policyParams bucket or its own deprecated header/value fields below. "oauth2" attaches the built-in oauth2-generator policy by default (overridable via policyName) and always requires policyParams - there is no typed-field fallback for it. "other" attaches any policy by name - policyName and policyParams are both required in that case, since there is no built-in default or typed-field fallback for a non-built-in auth scheme. "none": no upstream authentication - the gateway attaches no auth policy of its own; auth (if any) is handled entirely by user-attached policies elsewhere.|
|» policyName|string|false|none|Name of the policy that implements this upstream auth. Optional for "api-key"/"oauth2" (defaults to the built-in policy for that type - api-key -> set-headers, oauth2 -> oauth2-generator); set it to point at your own fork or a newer major version's replacement instead. Required when type is "other".|
|» policyVersion|string|false|none|Major version of policyName to attach (e.g. "v1"), same format and resolution rules as Policy.version. Optional - defaults to the highest version available in the gateway image when omitted. If set, it must match a version actually loaded in this gateway build, or config validation fails.|
|» policyParams|object|false|none|Parameters passed verbatim to policyName (or the built-in default for type). Required when type is "oauth2" or "other" - oauth2 has no typed fields at all, only this bucket (e.g. {tokenEndpoint: ..., clientId: ..., clientSecret: ...} for the token-endpoint path, or {bearerToken: ...} for a directly-supplied credential). For "api-key", optional: replaces the deprecated header/value fields below when set; do not set both at once.|
|» header|string|false|none|Deprecated: use policyParams (e.g. {request: {headers: [{name: ..., value: ...}]}} - the set-headers policy's own param shape) instead. HTTP header to set on outbound requests. Applies when type is api-key. Still honored when policyParams is omitted, for backward compatibility.|
|» value|string|false|write-only|Deprecated: use policyParams instead. Upstream credential. Applies when type is api-key. Still honored when policyParams is omitted, for backward compatibility. Write-only: accepted on create/update and never returned by the management API on a read, for any role. Supply either a literal value or a secret reference (e.g. a `secret` template expression); either way the field is omitted from management API response bodies. An update that omits it inherits the stored value; set `type: none` to remove auth.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|api-key|
|type|oauth2|
|type|other|
|type|none|

## LLMUpstreamVersion

<a id="schemallmupstreamversion"></a>
<a id="schema_LLMUpstreamVersion"></a>
<a id="tocSllmupstreamversion"></a>
<a id="tocsllmupstreamversion"></a>

```json
{
  "apiVersion": "2024-10-21"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|false|none|The provider API version the gateway speaks when it translates a Model request for this provider — the Azure OpenAI `api-version` (required for an Azure OpenAI provider that Models target), the Gemini API version (default `v1beta`), or the Anthropic version header (default `2023-06-01`). Not used by the provider's own route.|

## LLMUpstreamAuth

<a id="schemallmupstreamauth"></a>
<a id="schema_LLMUpstreamAuth"></a>
<a id="tocSllmupstreamauth"></a>
<a id="tocsllmupstreamauth"></a>

```json
{
  "type": "api-key",
  "policyName": "string",
  "policyVersion": "string",
  "policyParams": {},
  "header": "string",
  "value": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|true|none|"api-key" attaches the built-in set-headers policy by default (overridable via policyName) and accepts either the generic policyParams bucket or its own deprecated header/value fields below. "oauth2" attaches the built-in oauth2-generator policy by default (overridable via policyName) and always requires policyParams - there is no typed-field fallback for it. "other" attaches any policy by name - policyName and policyParams are both required in that case, since there is no built-in default or typed-field fallback for a non-built-in auth scheme. "none": no upstream authentication - the gateway attaches no auth policy of its own; auth (if any) is handled entirely by user-attached policies elsewhere.|
|policyName|string|false|none|Name of the policy that implements this upstream auth. Optional for "api-key"/"oauth2" (defaults to the built-in policy for that type - api-key -> set-headers, oauth2 -> oauth2-generator); set it to point at your own fork or a newer major version's replacement instead. Required when type is "other".|
|policyVersion|string|false|none|Major version of policyName to attach (e.g. "v1"), same format and resolution rules as Policy.version. Optional - defaults to the highest version available in the gateway image when omitted. If set, it must match a version actually loaded in this gateway build, or config validation fails.|
|policyParams|object|false|none|Parameters passed verbatim to policyName (or the built-in default for type). Required when type is "oauth2" or "other" - oauth2 has no typed fields at all, only this bucket (e.g. {tokenEndpoint: ..., clientId: ..., clientSecret: ...} for the token-endpoint path, or {bearerToken: ...} for a directly-supplied credential). For "api-key", optional: replaces the deprecated header/value fields below when set; do not set both at once.|
|header|string|false|none|Deprecated: use policyParams (e.g. {request: {headers: [{name: ..., value: ...}]}} - the set-headers policy's own param shape) instead. HTTP header to set on outbound requests. Applies when type is api-key. Still honored when policyParams is omitted, for backward compatibility.|
|value|string|false|write-only|Deprecated: use policyParams instead. Upstream credential. Applies when type is api-key. Still honored when policyParams is omitted, for backward compatibility. Write-only: accepted on create/update and never returned by the management API on a read, for any role. An update that omits it inherits the stored value; set `type: none` to remove auth.|

##### Enumerated Values

|Property|Value|
|---|---|
|type|api-key|
|type|oauth2|
|type|other|
|type|none|

## LLMProxyProvider

<a id="schemallmproxyprovider"></a>
<a id="schema_LLMProxyProvider"></a>
<a id="tocSllmproxyprovider"></a>
<a id="tocsllmproxyprovider"></a>

```json
{
  "id": "wso2-openai-provider",
  "as": "openai-upstream",
  "auth": {
    "type": "api-key",
    "policyName": "string",
    "policyVersion": "string",
    "policyParams": {},
    "header": "string",
    "value": "string"
  },
  "transformer": {
    "type": "openai-to-anthropic",
    "version": "v1",
    "params": {}
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|Unique id of a deployed llm provider|
|as|string|false|none|Logical LLM Provider name used by policies to select this provider. Must be unique across the primary and all additional providers. Defaults to `id` when omitted.|
|auth|[LLMUpstreamAuth](#schemallmupstreamauth)|false|none|none|
|transformer|[LLMProxyTransformer](#schemallmproxytransformer)|false|none|Request/response translator applied when this provider is the selected upstream. The proxy injects the translator as a conditional policy whose execution condition matches this provider, so it runs only when the provider is selected. The provider's `as` name (defaults to `id`) is passed to the translator as its target upstream.|

## LLMProxyProviderEntry

<a id="schemallmproxyproviderentry"></a>
<a id="schema_LLMProxyProviderEntry"></a>
<a id="tocSllmproxyproviderentry"></a>
<a id="tocsllmproxyproviderentry"></a>

```json
{
  "id": "anthropic-provider",
  "alias": "anthropic-upstream",
  "isPrimary": true,
  "auth": {
    "type": "api-key",
    "policyName": "string",
    "policyVersion": "string",
    "policyParams": {},
    "header": "string",
    "value": "string"
  },
  "transformer": {
    "type": "openai-to-anthropic",
    "version": "v1",
    "params": {}
  }
}

```

One provider attached to this proxy in the canonical `providers` list. Every entry is uniform: exactly one carries `isPrimary: true` and becomes the proxy's provider identity and default upstream; the rest are selectable upstreams. Equivalent to the legacy `provider` plus `additionalProviders` shape, which remains supported.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|Unique id of a deployed llm provider|
|alias|string|false|none|Logical LLM Provider name used by policies to select this provider. Must be unique within the proxy. Defaults to `id` when omitted. The same field as `as` in the legacy shape.|
|isPrimary|boolean|true|none|Marks this entry as the proxy's primary provider. Exactly one entry in the list must set it to true.|
|auth|[LLMUpstreamAuth](#schemallmupstreamauth)|false|none|none|
|transformer|[LLMProxyTransformer](#schemallmproxytransformer)|false|none|Request/response translator applied when this provider is the selected upstream. The proxy injects the translator as a conditional policy whose execution condition matches this provider, so it runs only when the provider is selected. The provider's `as` name (defaults to `id`) is passed to the translator as its target upstream.|

## LLMProxyAdditionalProvider

<a id="schemallmproxyadditionalprovider"></a>
<a id="schema_LLMProxyAdditionalProvider"></a>
<a id="tocSllmproxyadditionalprovider"></a>
<a id="tocsllmproxyadditionalprovider"></a>

```json
{
  "id": "anthropic-provider",
  "as": "anthropic-upstream",
  "auth": {
    "type": "api-key",
    "policyName": "string",
    "policyVersion": "string",
    "policyParams": {},
    "header": "string",
    "value": "string"
  },
  "transformer": {
    "type": "openai-to-anthropic",
    "version": "v1",
    "params": {}
  }
}

```

Additional LLM provider attached to this proxy as a selectable upstream. Policies route to it by referring to the `as` name (defaults to `id`). Optional auth config is used by the proxy when calling a protected LlmProvider over the internal loopback route. When a proxy has more than one provider, api-key auth that uses the default set-headers policy is applied after the request body is processed, so a policy may select the provider from the request body. Other auth policies (for example oauth2) are still applied in the request-header phase.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|Unique id of a deployed llm provider|
|as|string|false|none|Logical LLM Provider name used by policies to select this provider. Must be unique within the proxy. Defaults to `id` when omitted.|
|auth|[LLMUpstreamAuth](#schemallmupstreamauth)|false|none|none|
|transformer|[LLMProxyTransformer](#schemallmproxytransformer)|false|none|Request/response translator applied when this provider is the selected upstream. The proxy injects the translator as a conditional policy whose execution condition matches this provider, so it runs only when the provider is selected. The provider's `as` name (defaults to `id`) is passed to the translator as its target upstream.|

## LLMProxyTransformer

<a id="schemallmproxytransformer"></a>
<a id="schema_LLMProxyTransformer"></a>
<a id="tocSllmproxytransformer"></a>
<a id="tocsllmproxytransformer"></a>

```json
{
  "type": "openai-to-anthropic",
  "version": "v1",
  "params": {}
}

```

Request/response translator applied when this provider is the selected upstream. The proxy injects the translator as a conditional policy whose execution condition matches this provider, so it runs only when the provider is selected. The provider's `as` name (defaults to `id`) is passed to the translator as its target upstream.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|type|string|true|none|Translator policy name (for example openai-to-anthropic).|
|version|string|true|none|Major-only translator policy version (for example v1). The Gateway Controller resolves it to the installed full version.|
|params|object|false|none|Translator-specific parameters (for example model, apiVersion).|

## LLMAccessControl

<a id="schemallmaccesscontrol"></a>
<a id="schema_LLMAccessControl"></a>
<a id="tocSllmaccesscontrol"></a>
<a id="tocsllmaccesscontrol"></a>

```json
{
  "mode": "deny_all",
  "exceptions": [
    {
      "path": "/chat/completions",
      "methods": [
        "GET"
      ]
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|mode|string|true|none|Access control mode|
|exceptions|[[RouteException](#schemarouteexception)]|false|none|Path exceptions to the access control mode|

##### Enumerated Values

|Property|Value|
|---|---|
|mode|allow_all|
|mode|deny_all|

## RouteException

<a id="schemarouteexception"></a>
<a id="schema_RouteException"></a>
<a id="tocSrouteexception"></a>
<a id="tocsrouteexception"></a>

```json
{
  "path": "/chat/completions",
  "methods": [
    "GET"
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|path|string|true|none|Path pattern|
|methods|[string]|true|none|HTTP methods|

## LLMPolicy

<a id="schemallmpolicy"></a>
<a id="schema_LLMPolicy"></a>
<a id="tocSllmpolicy"></a>
<a id="tocsllmpolicy"></a>

```json
{
  "name": "llm-cost-based-ratelimit",
  "version": "v1",
  "paths": [
    {
      "path": "/chat/completions",
      "methods": [
        "GET"
      ],
      "params": {}
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|none|
|version|string|true|none|none|
|paths|[[LLMPolicyPath](#schemallmpolicypath)]|true|none|none|

## LLMPolicyPath

<a id="schemallmpolicypath"></a>
<a id="schema_LLMPolicyPath"></a>
<a id="tocSllmpolicypath"></a>
<a id="tocsllmpolicypath"></a>

```json
{
  "path": "/chat/completions",
  "methods": [
    "GET"
  ],
  "params": {}
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|path|string|true|none|none|
|methods|[string]|true|none|none|
|params|object|true|none|JSON Schema describing the parameters accepted by this policy. This itself is a JSON Schema document.|

## OperationPolicy

<a id="schemaoperationpolicy"></a>
<a id="schema_OperationPolicy"></a>
<a id="tocSoperationpolicy"></a>
<a id="tocsoperationpolicy"></a>

```json
{
  "name": "token-based-ratelimit",
  "version": "v1",
  "executionCondition": "string",
  "paths": [
    {
      "path": "/chat/completions",
      "methods": [
        "GET"
      ],
      "params": {}
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|none|
|version|string|true|none|none|
|executionCondition|string|false|none|Expression controlling conditional execution of the policy|
|paths|[[OperationPolicyPath](#schemaoperationpolicypath)]|true|none|none|

## OperationPolicyPath

<a id="schemaoperationpolicypath"></a>
<a id="schema_OperationPolicyPath"></a>
<a id="tocSoperationpolicypath"></a>
<a id="tocsoperationpolicypath"></a>

```json
{
  "path": "/chat/completions",
  "methods": [
    "GET"
  ],
  "params": {}
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|path|string|true|none|none|
|methods|[string]|true|none|none|
|params|object|true|none|JSON Schema describing the parameters accepted by this policy. This itself is a JSON Schema document.|

## LLMProxyConfigurationRequest

<a id="schemallmproxyconfigurationrequest"></a>
<a id="schema_LLMProxyConfigurationRequest"></a>
<a id="tocSllmproxyconfigurationrequest"></a>
<a id="tocsllmproxyconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "LlmProxy",
  "metadata": {
    "name": "openai-proxy"
  },
  "spec": {
    "displayName": "OpenAI Proxy",
    "version": "v1.0",
    "context": "/openai-proxy",
    "provider": {
      "id": "wso2-openai-provider"
    },
    "policies": []
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Proxy specification version|
|kind|string|true|none|Proxy kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[LLMProxyConfigData](#schemallmproxyconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|LlmProxy|

## LLMProxyConfiguration

<a id="schemallmproxyconfiguration"></a>
<a id="schema_LLMProxyConfiguration"></a>
<a id="tocSllmproxyconfiguration"></a>
<a id="tocsllmproxyconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "LlmProxy",
  "metadata": {
    "name": "openai-proxy"
  },
  "spec": {
    "displayName": "OpenAI Proxy",
    "version": "v1.0",
    "context": "/openai-proxy",
    "provider": {
      "id": "wso2-openai-provider"
    },
    "policies": []
  },
  "status": {
    "id": "openai-proxy",
    "state": "deployed",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z",
    "deployedAt": "2026-04-24T07:21:13Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[LLMProxyConfigurationRequest](#schemallmproxyconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## LLMProxyConfigData

<a id="schemallmproxyconfigdata"></a>
<a id="schema_LLMProxyConfigData"></a>
<a id="tocSllmproxyconfigdata"></a>
<a id="tocsllmproxyconfigdata"></a>

```json
{
  "displayName": "OpenAI Proxy",
  "version": "v1.0",
  "context": "/openai",
  "vhost": "api.openai.com",
  "provider": {
    "id": "wso2-openai-provider",
    "as": "openai-upstream",
    "auth": {
      "type": "api-key",
      "policyName": "string",
      "policyVersion": "string",
      "policyParams": {},
      "header": "string",
      "value": "string"
    },
    "transformer": {
      "type": "openai-to-anthropic",
      "version": "v1",
      "params": {}
    }
  },
  "providers": [
    {
      "id": "anthropic-provider",
      "alias": "anthropic-upstream",
      "isPrimary": true,
      "auth": {
        "type": "api-key",
        "policyName": "string",
        "policyVersion": "string",
        "policyParams": {},
        "header": "string",
        "value": "string"
      },
      "transformer": {
        "type": "openai-to-anthropic",
        "version": "v1",
        "params": {}
      }
    }
  ],
  "inboundTemplate": "openai",
  "globalPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "operationPolicies": [
    {
      "name": "token-based-ratelimit",
      "version": "v1",
      "executionCondition": "string",
      "paths": [
        {
          "path": "/chat/completions",
          "methods": [
            "GET"
          ],
          "params": {}
        }
      ]
    }
  ],
  "additionalProviders": [
    {
      "id": "anthropic-provider",
      "as": "anthropic-upstream",
      "auth": {
        "type": "api-key",
        "policyName": "string",
        "policyVersion": "string",
        "policyParams": {},
        "header": "string",
        "value": "string"
      },
      "transformer": {
        "type": "openai-to-anthropic",
        "version": "v1",
        "params": {}
      }
    }
  ],
  "policies": [
    {
      "name": "llm-cost-based-ratelimit",
      "version": "v1",
      "paths": [
        {
          "path": "/chat/completions",
          "methods": [
            "GET"
          ],
          "params": {}
        }
      ]
    }
  ],
  "globalFaultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "operationFaultPolicies": [
    {
      "name": "token-based-ratelimit",
      "version": "v1",
      "executionCondition": "string",
      "paths": [
        {
          "path": "/chat/completions",
          "methods": [
            "GET"
          ],
          "params": {}
        }
      ]
    }
  ],
  "deploymentState": "deployed",
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable LLM proxy name (must be URL-friendly - only letters, numbers, spaces, hyphens, underscores, and dots allowed)|
|version|string|true|none|Semantic version of the LLM proxy|
|context|string|false|none|Base path for all API routes (must start with /, no trailing slash)|
|vhost|string|false|none|Virtual host name used for routing. Supports standard domain names, subdomains, or wildcard domains. Must follow RFC-compliant hostname rules. Wildcards are only allowed in the left-most label (e.g., *.example.com).|
|provider|[LLMProxyProvider](#schemallmproxyprovider)|false|none|none|
|providers|[[LLMProxyProviderEntry](#schemallmproxyproviderentry)]|false|none|Canonical list of providers attached to this proxy. Each entry is uniform and exactly one carries `isPrimary: true`. Mutually exclusive with the legacy `provider` plus `additionalProviders` pair - supplying both is rejected. The legacy shape remains supported indefinitely.|
|inboundTemplate|string|false|none|Handle of the provider template describing the wire format this proxy accepts from clients. Drives the extraction fields (model and token locations) merged into every attached policy. When omitted, the primary provider's own template is used, preserving existing behaviour.|
|globalPolicies|[[Policy](#schemapolicy)]|false|none|Global (api-level) policies applied across ALL operations as one shared scope, evaluated before operation-level policies.|
|operationPolicies|[[OperationPolicy](#schemaoperationpolicy)]|false|none|Operation-level policies scoped to specific paths/methods, evaluated after global policies.|
|additionalProviders|[[LLMProxyAdditionalProvider](#schemallmproxyadditionalprovider)]|false|none|Optional list of additional LLM providers attached to this proxy as selectable upstreams. Policies (e.g. an OpenAI translator) can route requests to any of these by setting the upstream name. The primary `provider` field above remains the default upstream and the FK target.|
|policies|[[LLMPolicy](#schemallmpolicy)]|false|none|DEPRECATED - use operationPolicies. Still honoured (treated identically to operationPolicies).|
|globalFaultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when a request fails, over the error response. Applies to every operation.<br><br>Each entry is labelled with the source of the failure, so an entry that should see only some failures narrows with executionCondition.|
|operationFaultPolicies|[[OperationPolicy](#schemaoperationpolicy)]|false|none|Fault policies that apply only to this operation, in addition to any declared at the API level. Both levels run, operation-level entries first.|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the LLM Proxy is removed from router traffic but configuration and policies are preserved for potential redeployment.|
|resilience|[Resilience](#schemaresilience)|false|none|API-level backend/route timeout configuration. Applies to all routes generated for this LLM Proxy (the routes that forward traffic upstream). Supported at the API level only - LLM routes are synthesized by the gateway, so there is no operation-level override.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## ModelEndpointConfigurationRequest

<a id="schemamodelendpointconfigurationrequest"></a>
<a id="schema_ModelEndpointConfigurationRequest"></a>
<a id="tocSmodelendpointconfigurationrequest"></a>
<a id="tocsmodelendpointconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "ModelEndpoint",
  "metadata": {
    "name": "partners"
  },
  "spec": {
    "displayName": "Partner Model Endpoint",
    "version": "v1.0",
    "context": "/partners/v1",
    "policies": [
      {
        "name": "api-key-auth",
        "version": "v1",
        "params": {
          "key": "Authorization",
          "in": "header",
          "valuePrefix": "Bearer"
        }
      }
    ]
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Model endpoint specification version|
|kind|string|true|none|Model endpoint kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[ModelEndpointConfigData](#schemamodelendpointconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|ModelEndpoint|

## ModelEndpointConfiguration

<a id="schemamodelendpointconfiguration"></a>
<a id="schema_ModelEndpointConfiguration"></a>
<a id="tocSmodelendpointconfiguration"></a>
<a id="tocsmodelendpointconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "ModelEndpoint",
  "metadata": {
    "name": "partners"
  },
  "spec": {
    "displayName": "Partner Model Endpoint",
    "version": "v1.0",
    "context": "/partners/v1",
    "policies": [
      {
        "name": "api-key-auth",
        "version": "v1",
        "params": {
          "key": "Authorization",
          "in": "header",
          "valuePrefix": "Bearer"
        }
      }
    ]
  },
  "status": {
    "id": "partners",
    "state": "deployed",
    "createdAt": "2026-10-28T09:12:44Z",
    "updatedAt": "2026-10-28T09:40:02Z",
    "deployedAt": "2026-10-28T09:40:02Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[ModelEndpointConfigurationRequest](#schemamodelendpointconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## ModelEndpointConfigData

<a id="schemamodelendpointconfigdata"></a>
<a id="schema_ModelEndpointConfigData"></a>
<a id="tocSmodelendpointconfigdata"></a>
<a id="tocsmodelendpointconfigdata"></a>

```json
{
  "displayName": "Partner Model Endpoint",
  "version": "v1.0",
  "context": "/partners/v1",
  "vhost": "partners-ai.example.com",
  "inboundTemplate": "openai",
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "transformers": [
    {
      "template": "anthropic",
      "type": "openai-to-anthropic-transformer",
      "version": "v1",
      "params": {},
      "upstreamPaths": [
        "/v1/messages"
      ]
    }
  ],
  "resilience": {
    "timeout": "15s",
    "idleTimeout": "0s"
  },
  "deploymentState": "deployed"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable endpoint name, unique among the gateway's model endpoints (API-level rate-limit counters key on it). Only letters, numbers, spaces, hyphens, underscores and dots.|
|version|string|true|none|Semantic version of the endpoint|
|context|string|false|none|Base path the endpoint is served at (must start with /, no trailing slash). Required for every endpoint but the provisioned `openai`, whose context is set by `controller.models.endpoint.context`. The context and vhost must not clash with any other artifact on the gateway.|
|vhost|string|false|none|Virtual host the endpoint is served on; the gateway's default vhost when absent. Wildcards are only allowed in the left-most label.|
|inboundTemplate|string|false|none|Handle of the provider template describing the wire format clients send, as on an LLM proxy. The model is read where the template's `requestModel` says. `openai` (the default), `anthropic` and `gemini` are accepted: the formats the gateway has an inbound profile for, which fixes the endpoint's operations, catalog and error bodies.|
|policies|[[Policy](#schemapolicy)]|false|none|Endpoint-wide policies, run first in every Model chain and in the catalog chain. Attached at API level, so an endpoint rate limit is shared by every Model. When omitted, defaults to api-key-auth on `Authorization: Bearer <key>`. An explicit list is used as given, so an empty list serves the endpoint without authentication.|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Policies executed when any request on the endpoint fails, over the error response; run after a Model's own fault policies.|
|transformers|[[ModelEndpointTransformer](#schemamodelendpointtransformer)]|false|none|The transformers that convert this endpoint's inbound format to a provider's. There are no built-in defaults: a provider whose template is the endpoint's inbound template needs none, and any other provider needs an entry here, matched by provider handle first and template second. Saving a deployed Model with a provider no entry matches is refused with 400, and a change to this list that would stop the endpoint serving a deployed Model is refused with 409.|
|resilience|[Resilience](#schemaresilience)|false|none|Route timeouts for the endpoint's dispatch and catalog operations.|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. An undeployed endpoint serves nothing; its Models and keys are kept, and Models keep serving on their other endpoints.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## ModelEndpointTransformer

<a id="schemamodelendpointtransformer"></a>
<a id="schema_ModelEndpointTransformer"></a>
<a id="tocSmodelendpointtransformer"></a>
<a id="tocsmodelendpointtransformer"></a>

```json
{
  "template": "anthropic",
  "type": "openai-to-anthropic-transformer",
  "version": "v1",
  "params": {},
  "upstreamPaths": [
    "/v1/messages"
  ]
}

```

One transformer entry: the LLM proxy `transformer` fields (`type`, `version`, `params`), plus which providers it applies to and the paths it writes. Exactly one of `provider` or `template` is set.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|provider|string|false|none|LLM provider handle this entry applies to. Wins over a `template` entry.|
|template|string|false|none|Provider template handle or template group this entry applies to.|
|type|string|true|none|An installed transformer policy name, or `none` for no transformer (a provider that already speaks the endpoint's format).|
|version|string|false|none|Major-only policy version, required unless `type` is `none`.|
|params|object|false|none|Parameters passed to the transformer. `providerId` is injected by the gateway and cannot be set. String values may use `{apiVersion}` or `{apiVersion:<default>}`, filled from the provider's `spec.upstream.apiVersion`.|
|upstreamPaths|[string]|false|none|The paths the transformer writes upstream, with `{upstreamModel}` (the target's `name`) and `{apiVersion}` placeholders. Used only to check that a provider reached through its own route allows them (accessControl).|

## ModelConfigurationRequest

<a id="schemamodelconfigurationrequest"></a>
<a id="schema_ModelConfigurationRequest"></a>
<a id="tocSmodelconfigurationrequest"></a>
<a id="tocsmodelconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Model",
  "metadata": {
    "name": "gpt-4o"
  },
  "spec": {
    "displayName": "GPT-4o",
    "version": "v1.0",
    "modelName": "gpt-4o",
    "endpoints": [
      "openai"
    ],
    "targets": [
      {
        "name": "gpt-4o",
        "provider": "wso2-openai-provider",
        "alias": "openai"
      }
    ]
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Model specification version|
|kind|string|true|none|Model kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[ModelConfigData](#schemamodelconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Model|

## ModelConfiguration

<a id="schemamodelconfiguration"></a>
<a id="schema_ModelConfiguration"></a>
<a id="tocSmodelconfiguration"></a>
<a id="tocsmodelconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Model",
  "metadata": {
    "name": "gpt-4o"
  },
  "spec": {
    "displayName": "GPT-4o",
    "version": "v1.0",
    "modelName": "gpt-4o",
    "endpoints": [
      "openai"
    ],
    "targets": [
      {
        "name": "gpt-4o",
        "provider": "wso2-openai-provider",
        "alias": "openai"
      }
    ]
  },
  "status": {
    "id": "gpt-4o",
    "state": "deployed",
    "createdAt": "2026-10-21T07:21:13Z",
    "updatedAt": "2026-10-21T07:21:13Z",
    "deployedAt": "2026-10-21T07:21:13Z"
  }
}

```

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[ModelConfigurationRequest](#schemamodelconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## ModelConfigData

<a id="schemamodelconfigdata"></a>
<a id="schema_ModelConfigData"></a>
<a id="tocSmodelconfigdata"></a>
<a id="tocsmodelconfigdata"></a>

```json
{
  "displayName": "GPT-4o",
  "version": "v1.0",
  "modelName": "gpt-4o",
  "endpoints": [
    "openai"
  ],
  "targets": [
    {
      "name": "claude-haiku-5-5",
      "provider": "acme-anthropic",
      "alias": "claude",
      "auth": {
        "type": "api-key",
        "policyName": "string",
        "policyVersion": "string",
        "policyParams": {},
        "header": "string",
        "value": "string"
      }
    }
  ],
  "routing": {
    "policy": {
      "name": "model-round-robin",
      "version": "v1"
    },
    "params": {}
  },
  "policies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "faultPolicies": [
    {
      "name": "cors",
      "version": "v1",
      "executionCondition": "request.metadata[authenticated] != true",
      "params": {}
    }
  ],
  "deploymentState": "deployed"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable Model name|
|version|string|true|none|Semantic version of the Model|
|modelName|string|true|none|The name clients send for this Model, wherever the endpoint's inbound format carries the model (the `model` field for OpenAI and Anthropic, the path for Gemini). Unique across Models on this gateway. Matched exactly and case-sensitively.|
|endpoints|[string]|true|none|Handles of the model endpoints that serve this Model. Required, with no implicit default. Each must name a model endpoint on this gateway, deployed or not; a save naming one that does not exist is refused with 400. A Model saved as deployed is also refused with 400 when a named endpoint cannot serve it, for example when it has no transformer for one of the Model's providers.|
|targets|[[ModelTarget](#schemamodeltarget)]|true|none|The upstream models this Model can be served by. Each target is a pair of a deployed LLM provider and the model name that provider knows it by, and the pair is unique within the Model. With more than one target, `routing` is required to choose between them. The first target is the default: it serves a request the routing policy did not place.|
|routing|[ModelRouting](#schemamodelrouting)|false|none|The routing policy that chooses a target per request. Any model routing policy can be used (round-robin, weighted round-robin, semantic, cost-based, time-based, intelligent routing, header routing). Its parameters are the policy's own, written as the policy defines them. A parameter that names a model (`model`, `defaultModel`, `modelName`) may give a target's `alias` or its `name`; one that names a provider gives a provider handle. At request time the gateway matches the policy's choice to one of the Model's targets, and a choice that matches none is served by the first target.|
|policies|[[Policy](#schemapolicy)]|false|none|Policies applied to every request for this Model, after the endpoint's own policies (authentication) and before routing. Policies here see the request and response in each endpoint's inbound format.|
|faultPolicies|[[Policy](#schemapolicy)]|false|none|Ordered list of policies executed only when a request for this Model fails, over the error response. Run before the endpoint's own fault policies.|
|deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. An undeployed Model stops resolving on every endpoint but its configuration is kept.|

##### Enumerated Values

|Property|Value|
|---|---|
|deploymentState|deployed|
|deploymentState|undeployed|

## ModelTarget

<a id="schemamodeltarget"></a>
<a id="schema_ModelTarget"></a>
<a id="tocSmodeltarget"></a>
<a id="tocsmodeltarget"></a>

```json
{
  "name": "claude-haiku-5-5",
  "provider": "acme-anthropic",
  "alias": "claude",
  "auth": {
    "type": "api-key",
    "policyName": "string",
    "policyVersion": "string",
    "policyParams": {},
    "header": "string",
    "value": "string"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|The model name sent to the provider, as the provider knows it. For an Azure OpenAI provider this is the deployment name. A routing policy's model fields (`model`, `defaultModel`, `modelName`) may name the target by this name or by its `alias`.|
|provider|string|true|none|Handle of a deployed LLM provider|
|alias|string|false|none|A short name a routing policy's model fields may use for this target, in place of its `name`. Defaults to `name`, and unique within the Model, so two targets serving the same model through different providers need an alias on at least one of them.|
|auth|[LLMUpstreamAuth](#schemallmupstreamauth)|false|none|Credential the gateway presents to a provider reached through its own route (`exposure: route`) — the same field, with the same rules, as `auth` on an LLM proxy's provider. Required when that provider's route authenticates with api-key-auth; rejected for a provider with `exposure: none`, which is called directly with the provider's own upstream credential. Write-only values are never returned and are inherited on an update that omits them.|

## ModelRouting

<a id="schemamodelrouting"></a>
<a id="schema_ModelRouting"></a>
<a id="tocSmodelrouting"></a>
<a id="tocsmodelrouting"></a>

```json
{
  "policy": {
    "name": "model-round-robin",
    "version": "v1"
  },
  "params": {}
}

```

The routing policy that chooses a target per request. Any model routing policy can be used (round-robin, weighted round-robin, semantic, cost-based, time-based, intelligent routing, header routing). Its parameters are the policy's own, written as the policy defines them. A parameter that names a model (`model`, `defaultModel`, `modelName`) may give a target's `alias` or its `name`; one that names a provider gives a provider handle. At request time the gateway matches the policy's choice to one of the Model's targets, and a choice that matches none is served by the first target.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|policy|[ModelRoutingPolicy](#schemamodelroutingpolicy)|true|none|none|
|params|object|false|none|Parameters for the routing policy, exactly as the policy defines them, and checked against its parameter schema on save.|

## ModelRoutingPolicy

<a id="schemamodelroutingpolicy"></a>
<a id="schema_ModelRoutingPolicy"></a>
<a id="tocSmodelroutingpolicy"></a>
<a id="tocsmodelroutingpolicy"></a>

```json
{
  "name": "model-round-robin",
  "version": "v1"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Routing policy name|
|version|string|true|none|Major-only routing policy version|

## SecretConfigurationRequest

<a id="schemasecretconfigurationrequest"></a>
<a id="schema_SecretConfigurationRequest"></a>
<a id="tocSsecretconfigurationrequest"></a>
<a id="tocssecretconfigurationrequest"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Secret",
  "metadata": {
    "name": "database-password"
  },
  "spec": {
    "displayName": "Database Password",
    "description": "PostgreSQL main database password",
    "value": "sup3rs3cr3t!"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Secret specification version|
|kind|string|true|none|Secret resource kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[SecretConfigData](#schemasecretconfigdata)|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Secret|

## SecretConfiguration

<a id="schemasecretconfiguration"></a>
<a id="schema_SecretConfiguration"></a>
<a id="tocSsecretconfiguration"></a>
<a id="tocssecretconfiguration"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Secret",
  "metadata": {
    "name": "database-password"
  },
  "spec": {
    "displayName": "Database Password",
    "description": "PostgreSQL main database password",
    "value": "sup3rs3cr3t!"
  },
  "status": {
    "id": "database-password",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z"
  }
}

```

Composite of request fields plus a generic k8s-style `status` for documentation.
For actual HTTP response shapes, use `SecretConfigurationResponseCreateUpdate`,
`SecretConfigurationResponseRetrieved`, or `SecretListItem` (see
`SecretResourceServiceStatus` for the id/timestamp-only status on secret APIs).

#### Properties

allOf

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|[SecretConfigurationRequest](#schemasecretconfigurationrequest)|false|none|none|

and

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|*anonymous*|object|false|none|none|
|» status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|

## SecretConfigData

<a id="schemasecretconfigdata"></a>
<a id="schema_SecretConfigData"></a>
<a id="tocSsecretconfigdata"></a>
<a id="tocssecretconfigdata"></a>

```json
{
  "displayName": "Database Password",
  "description": "PostgreSQL main database password",
  "value": "sup3rs3cr3t!"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable secret name (must be URL-friendly - only letters, numbers, spaces, hyphens, underscores, and dots allowed)|
|description|string|false|none|Description of the secret|
|value|string(password)|true|none|Secret value (stored encrypted)|

## SecretConfigListData

<a id="schemasecretconfiglistdata"></a>
<a id="schema_SecretConfigListData"></a>
<a id="tocSsecretconfiglistdata"></a>
<a id="tocssecretconfiglistdata"></a>

```json
{
  "displayName": "Database Password",
  "description": "PostgreSQL main database password"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|displayName|string|true|none|Human-readable secret name (must be URL-friendly - only letters, numbers, spaces, hyphens, underscores, and dots allowed)|
|description|string|false|none|Description of the secret, if the server includes it|

## SecretListItem

<a id="schemasecretlistitem"></a>
<a id="schema_SecretListItem"></a>
<a id="tocSsecretlistitem"></a>
<a id="tocssecretlistitem"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Secret",
  "metadata": {
    "name": "database-password"
  },
  "spec": {
    "displayName": "Database Password"
  },
  "status": {
    "id": "database-password",
    "createdAt": "2026-04-24T07:21:13Z",
    "updatedAt": "2026-04-24T07:21:13Z"
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|Secret specification version|
|kind|string|true|none|Secret resource kind|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[SecretConfigListData](#schemasecretconfiglistdata)|true|none|none|
|status|[ResourceStatus](#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Omitted in list items may vary; the secret value is never included here.|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Secret|

## CertificateUploadRequest

<a id="schemacertificateuploadrequest"></a>
<a id="schema_CertificateUploadRequest"></a>
<a id="tocScertificateuploadrequest"></a>
<a id="tocscertificateuploadrequest"></a>

```json
{
  "name": "partner-a-root",
  "usage": "downstream",
  "certificate": "-----BEGIN CERTIFICATE-----\nMIIDXTCCAkWgAwIBAgIJAKL0UG+mRKtjMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNV\n...\n-----END CERTIFICATE-----\n"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|name|string|true|none|Unique name for the certificate. Must be unique across all certificates, regardless of usage.|
|certificate|string|true|none|PEM-encoded X.509 certificate(s). Can contain multiple certificates.|
|usage|string|false|none|What the certificate is for: backend trust used to verify HTTPS<br>upstream connections (upstream, the default), a pooled client<br>certificate authority that authenticates mutual-TLS callers<br>(downstream), or a gateway identity (identity): a certificate chain,<br>leaf first, plus its private key, presented to backends that<br>require mutual TLS.|
|role|string|false|none|How the gateway uses the certificate. With usage downstream,<br>"client" (the default) means the authority validates a client<br>certificate presented directly on the mTLS connection; "relay"<br>means it validates a client certificate relayed via a header<br>(e.g. from a terminating load balancer) instead. With usage<br>identity, "default" makes this the identity presented to HTTPS<br>backends whose upstream definition names no tls identity, when<br>router.upstream.tls.present_default_identity is on; at most one<br>identity has it. Any other combination of role and usage is<br>rejected. The role cannot be changed after upload.|
|match|[CertificateMatch](#schemacertificatematch)|false|none|Only valid for role: relay. Narrows which connections<br>authenticated as this relay entry can make a relayed header<br>believed. Omit to accept any connection presenting a certificate<br>from this authority, with no further narrowing.|
|privateKey|string|false|write-only|Required (and only valid) when usage is identity: a PEM-encoded, unencrypted private key matching the leaf certificate (RSA/ECDSA/Ed25519, PKCS#8/PKCS#1/SEC1). Encrypted at rest by the gateway; never returned by any response.|

##### Enumerated Values

|Property|Value|
|---|---|
|usage|upstream|
|usage|downstream|
|usage|identity|
|role|client|
|role|relay|
|role|default|

## CertificateMatch

<a id="schemacertificatematch"></a>
<a id="schema_CertificateMatch"></a>
<a id="tocScertificatematch"></a>
<a id="tocscertificatematch"></a>

```json
{
  "dnsSANs": [
    "lb.corp.test"
  ],
  "uriSANs": [
    "urn:partner-a:edge-lb"
  ]
}

```

Narrows a role: relay pool entry to the connections it vouches for.
Each list, when present, must name at least one non-empty SAN.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|dnsSANs|[string]|false|none|none|
|uriSANs|[string]|false|none|none|

## CertificateResponse

<a id="schemacertificateresponse"></a>
<a id="schema_CertificateResponse"></a>
<a id="tocScertificateresponse"></a>
<a id="tocscertificateresponse"></a>

```json
{
  "id": "550e8400-e29b-41d4-a716-446655440000",
  "name": "partner-a-root",
  "subject": "CN=Partner A Root,O=Partner A,C=US",
  "issuer": "CN=Partner A Root,O=Partner A,C=US",
  "notAfter": "2026-11-26 06:07:26",
  "count": 1,
  "usage": "downstream",
  "role": "client",
  "isLeaf": false,
  "referencedByApis": 0,
  "message": "Certificate uploaded and SDS updated successfully",
  "status": "success"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|false|none|Unique identifier (UUID) for the certificate|
|name|string|false|none|Name of the certificate|
|subject|string|false|none|Certificate subject DN (identity certificate, for a client-CA bundle)|
|issuer|string|false|none|Certificate issuer DN (identity certificate, for a client-CA bundle)|
|notAfter|string(date-time)|false|none|Certificate expiration date (identity certificate, for a client-CA bundle)|
|count|integer|false|none|Number of certificates in the file|
|usage|string|false|none|Whether this is upstream/backend trust, a pooled client certificate authority, or a gateway identity.|
|role|string|false|none|Present for usage downstream: whether the authority validates a<br>directly-presented (client) or header-relayed (relay) client<br>certificate. Present for usage identity only as "default", on<br>the identity presented to backends whose upstream definition<br>names no tls identity.|
|match|[CertificateMatch](#schemacertificatematch)|false|none|Only present for role relay entries that were stored with a narrowing match.|
|isLeaf|boolean|false|none|True when the identity certificate is not itself a certificate authority (pooled as a one-member authority).|
|keyAlgorithm|string|false|none|Only present for usage identity. The leaf private key's algorithm (RSA, ECDSA or Ed25519).|
|chainLength|integer|false|none|Only present for usage identity. Number of certificates in the uploaded chain.|
|warnings|[[CertificateWarning](#schemacertificatewarning)]|false|none|Non-fatal findings about the upload (e.g. leaf certificate, not yet valid). Omitted when there are none.|
|referencedByApis|integer|false|none|Number of deployed APIs referencing this certificate — a client authority (accept/pool) or a gateway identity (upstreamDefinitions[].tls.identity). Only present for usage downstream or identity.|
|message|string|false|none|Success or informational message|
|status|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|usage|upstream|
|usage|downstream|
|usage|identity|
|role|client|
|role|relay|
|role|default|
|status|success|
|status|error|

## CertificateWarning

<a id="schemacertificatewarning"></a>
<a id="schema_CertificateWarning"></a>
<a id="tocScertificatewarning"></a>
<a id="tocscertificatewarning"></a>

```json
{
  "code": "CLIENT_CA_IS_LEAF",
  "field": "certificate",
  "message": "the certificate is not a certificate authority; it is pooled as a one-member authority that trusts exactly this certificate"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|code|string|false|none|none|
|field|string|false|none|none|
|message|string|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|code|CLIENT_CA_IS_LEAF|
|code|CLIENT_CA_NOT_YET_VALID|
|code|CERT_EXPIRES_SOON|
|code|IDENTITY_NO_CLIENTAUTH_EKU|

## CertificateListResponse

<a id="schemacertificatelistresponse"></a>
<a id="schema_CertificateListResponse"></a>
<a id="tocScertificatelistresponse"></a>
<a id="tocscertificatelistresponse"></a>

```json
{
  "certificates": [
    {
      "id": "550e8400-e29b-41d4-a716-446655440000",
      "name": "partner-a-root",
      "subject": "CN=Partner A Root,O=Partner A,C=US",
      "issuer": "CN=Partner A Root,O=Partner A,C=US",
      "notAfter": "2026-11-26 06:07:26",
      "count": 1,
      "usage": "downstream",
      "role": "client",
      "isLeaf": false,
      "referencedByApis": 0,
      "message": "Certificate uploaded and SDS updated successfully",
      "status": "success"
    }
  ],
  "totalCount": 3,
  "totalBytes": 221599,
  "status": "success"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|certificates|[[CertificateResponse](#schemacertificateresponse)]|false|none|none|
|totalCount|integer|false|none|Total number of certificate files|
|totalBytes|integer|false|none|Total bytes of all certificate files|
|status|string|false|none|none|

## APIKeyListResponse

<a id="schemaapikeylistresponse"></a>
<a id="schema_APIKeyListResponse"></a>
<a id="tocSapikeylistresponse"></a>
<a id="tocsapikeylistresponse"></a>

```json
{
  "apiKeys": [
    {
      "name": "my-production-key",
      "displayName": "My Production Key",
      "apiKey": "apip_1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
      "apiId": "reading-list-api-v1.0",
      "status": "active",
      "createdAt": "2026-04-01T10:30:00Z",
      "createdBy": "admin",
      "expiresAt": null,
      "source": "local"
    }
  ],
  "totalCount": 3,
  "status": "success"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiKeys|[[APIKey](#schemaapikey)]|false|none|[Details of an API key]|
|totalCount|integer|false|none|Total number of API keys|
|status|string|false|none|none|

## SecretListResponse

<a id="schemasecretlistresponse"></a>
<a id="schema_SecretListResponse"></a>
<a id="tocSsecretlistresponse"></a>
<a id="tocssecretlistresponse"></a>

```json
{
  "status": "success",
  "count": 5,
  "secrets": [
    {
      "apiVersion": "gateway.api-platform.wso2.com/v1",
      "kind": "Secret",
      "metadata": {
        "name": "database-password"
      },
      "spec": {
        "displayName": "Database Password"
      },
      "status": {
        "id": "database-password",
        "createdAt": "2026-04-24T07:21:13Z",
        "updatedAt": "2026-04-24T07:21:13Z"
      }
    }
  ]
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|false|none|none|
|count|integer|false|none|Total number of secrets|
|secrets|[[SecretListItem](#schemasecretlistitem)]|false|none|List of secrets. For security, the spec.value field is omitted for every item in the list; retrieve a single secret by id to obtain the decrypted value.|

## SecretResourceServiceStatus

<a id="schemasecretresourceservicestatus"></a>
<a id="schema_SecretResourceServiceStatus"></a>
<a id="tocSsecretresourceservicestatus"></a>
<a id="tocssecretresourceservicestatus"></a>

```json
{
  "id": "database-password",
  "createdAt": "2026-01-05T10:30:00Z",
  "updatedAt": "2026-01-05T10:30:00Z"
}

```

Id and optional timestamps. Not the full ResourceStatus model (no `state` or
`deployedAt`).

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|id|string|true|none|Same as metadata.name / secret handle|
|createdAt|string(date-time)|false|none|none|
|updatedAt|string(date-time)|false|none|none|

## SecretConfigurationResponseCreateUpdate

<a id="schemasecretconfigurationresponsecreateupdate"></a>
<a id="schema_SecretConfigurationResponseCreateUpdate"></a>
<a id="tocSsecretconfigurationresponsecreateupdate"></a>
<a id="tocssecretconfigurationresponsecreateupdate"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Secret",
  "metadata": {
    "name": "database-password"
  },
  "spec": {
    "displayName": "Database Password",
    "description": "PostgreSQL main database password"
  },
  "status": {
    "id": "database-password",
    "createdAt": "2026-01-05T10:30:00Z",
    "updatedAt": "2026-01-05T10:30:00Z"
  }
}

```

POST/PUT /secrets response. `spec.value` is not returned; see SecretConfigurationRequest for create/update request bodies.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|none|
|kind|string|true|none|none|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[SecretConfigListData](#schemasecretconfiglistdata)|true|none|none|
|status|[SecretResourceServiceStatus](#schemasecretresourceservicestatus)|true|none|Id and optional timestamps. Not the full ResourceStatus model (no `state` or<br>`deployedAt`).|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Secret|

## SecretConfigurationResponseRetrieved

<a id="schemasecretconfigurationresponseretrieved"></a>
<a id="schema_SecretConfigurationResponseRetrieved"></a>
<a id="tocSsecretconfigurationresponseretrieved"></a>
<a id="tocssecretconfigurationresponseretrieved"></a>

```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "Secret",
  "metadata": {
    "name": "database-password"
  },
  "spec": {
    "displayName": "Database Password",
    "description": "PostgreSQL main database password",
    "value": "sup3rs3cr3t!"
  },
  "status": {
    "id": "database-password",
    "createdAt": "2026-01-05T10:30:00Z",
    "updatedAt": "2026-01-05T10:30:00Z"
  }
}

```

GET /secrets/{id} response including decrypted `spec.value`.

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|apiVersion|string|true|none|none|
|kind|string|true|none|none|
|metadata|[Metadata](#schemametadata)|true|none|none|
|spec|[SecretConfigData](#schemasecretconfigdata)|true|none|none|
|status|[SecretResourceServiceStatus](#schemasecretresourceservicestatus)|true|none|Id and optional timestamps. Not the full ResourceStatus model (no `state` or<br>`deployedAt`).|

##### Enumerated Values

|Property|Value|
|---|---|
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Secret|

## HealthResponse

<a id="schemahealthresponse"></a>
<a id="schema_HealthResponse"></a>
<a id="tocShealthresponse"></a>
<a id="tocshealthresponse"></a>

```json
{
  "status": "healthy",
  "timestamp": "2019-08-24T14:15:22Z",
  "checks": {
    "property1": {
      "status": "up",
      "error": "string",
      "since": "2019-08-24T14:15:22Z",
      "warning": "string"
    },
    "property2": {
      "status": "up",
      "error": "string",
      "since": "2019-08-24T14:15:22Z",
      "warning": "string"
    }
  }
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|Health status ("healthy" when every check is up, otherwise "unhealthy")|
|timestamp|string(date-time)|true|none|Timestamp of the health check|
|checks|object|false|none|Result of each dependency check, keyed by check name (for example `database`)|
|» **additionalProperties**|[HealthCheck](#schemahealthcheck)|false|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|healthy|
|status|unhealthy|

## HealthForbiddenResponse

<a id="schemahealthforbiddenresponse"></a>
<a id="schema_HealthForbiddenResponse"></a>
<a id="tocShealthforbiddenresponse"></a>
<a id="tocshealthforbiddenresponse"></a>

```json
{
  "status": "forbidden"
}

```

Answer to a client outside the allowed set; it carries no check detail

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|none|

##### Enumerated Values

|Property|Value|
|---|---|
|status|forbidden|

## HealthCheck

<a id="schemahealthcheck"></a>
<a id="schema_HealthCheck"></a>
<a id="tocShealthcheck"></a>
<a id="tocshealthcheck"></a>

```json
{
  "status": "up",
  "error": "string",
  "since": "2019-08-24T14:15:22Z",
  "warning": "string"
}

```

#### Properties

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|status|string|true|none|Whether the dependency is usable|
|error|string|false|none|Generic reason the check is down; present only when down|
|since|string(date-time)|false|none|When the check started failing; present only when down|
|warning|string|false|none|Generic note on a check that is up but under strain, such as an exhausted connection pool; present only while it applies, and never makes the check down|

##### Enumerated Values

|Property|Value|
|---|---|
|status|up|
|status|down|
