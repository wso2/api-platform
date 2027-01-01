<h1 id="gateway-controller-management-api-agent-management">Agent Management</h1>

CRUD operations for A2A Agents

## Create a new Agent

<a id="opIdcreateAgent"></a>

`POST /agents`

> Code samples

```shell

curl -X POST http://localhost:9090/api/management/v1/agents \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Add a new A2A Agent to the Gateway.

> Payload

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

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

<h3 id="create-a-new-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|body|body|[AgentConfigurationRequest](schemas.md#schemaagentconfigurationrequest)|true|none|

> Example responses
>
> 201 Response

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

<h3 id="create-a-new-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|Agent created successfully|[AgentConfiguration](schemas.md#schemaagentconfiguration)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict - Agent with same name and version already exists|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## List all Agents

<a id="opIdlistAgents"></a>

`GET /agents`

> Code samples

```shell

curl -X GET http://localhost:9090/api/management/v1/agents \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

List Agents registered in the Gateway, optionally filtered by name, version, context, or status.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

<h3 id="list-all-agents-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|displayName|query|string|false|Filter by agent display name|
|version|query|string|false|Filter by agent version|
|context|query|string|false|Filter by agent context/path|
|status|query|string|false|Filter by deployment status|

#### Enumerated Values

|Parameter|Value|
|---|---|
|status|deployed|
|status|undeployed|

> Example responses
>
> 200 Response

```json
{
  "status": "success",
  "count": 5,
  "agents": [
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
                    "params": {}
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
                    "openIdConnectSecurityScheme": {}
                  }
                },
                "securityRequirements": [
                  {
                    "schemes": {}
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
                    "tags": []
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
  ]
}
```

<h3 id="list-all-agents-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of Agents|Inline|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="list-all-agents-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» status|string|false|none|none|
|» count|integer|false|none|none|
|» agents|[allOf]|false|none|none|

*allOf*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|[AgentConfigurationRequest](schemas.md#schemaagentconfigurationrequest)|false|none|none|
|»»» apiVersion|string|true|none|Agent specification version|
|»»» kind|string|true|none|Agent type|
|»»» metadata|[Metadata](schemas.md#schemametadata)|true|none|none|
|»»»» name|string|true|none|Unique handle for the resource|
|»»»» labels|object|false|none|Labels are key-value pairs for organizing and selecting APIs. Keys must not contain spaces.|
|»»»»» **additionalProperties**|string|false|none|none|
|»»»» annotations|object|false|none|Annotations are arbitrary non-identifying metadata. Use domain-prefixed keys.|
|»»»»» **additionalProperties**|string|false|none|none|
|»»» spec|[AgentConfigData](schemas.md#schemaagentconfigdata)|true|none|none|
|»»»» displayName|string|true|none|Human-readable agent display name|
|»»»» version|string|true|none|Agent version|
|»»»» context|string|false|none|Gateway context path for the agent (must start with /, no trailing slash). Optional: when omitted the agent is served at the root of its virtual host, which is where an A2A client probes for `/.well-known/agent-card.json` during cold discovery. Every A2A route the gateway generates — the transport base paths and the Agent Card path — is relative to this value.|
|»»»» vhost|string|false|none|Virtual host name used for routing. Supports standard domain names, subdomains, or wildcard domains. Must follow RFC-compliant hostname rules. Wildcards are only allowed in the left-most label (e.g., *.example.com).|
|»»»» upstreamDefinitions|[[UpstreamDefinition](schemas.md#schemaupstreamdefinition)]|false|none|List of reusable upstream definitions with optional timeout configurations. Referenced by upstream.ref.|
|»»»»» name|string|true|none|Unique identifier for this upstream definition|
|»»»»» basePath|string|false|none|Base path prefix for all endpoints in this upstream (e.g., /api/v2). All requests to this upstream will have this path prepended. Must start with '/' and must not end with '/'; omit for root.|
|»»»»» timeout|[UpstreamTimeout](schemas.md#schemaupstreamtimeout)|false|none|Timeout configuration for upstream requests|
|»»»»»» connect|string|false|none|Connection timeout duration (e.g., "5s", "500ms")|
|»»»»» upstreams|[object]|true|none|List of backend targets with optional weights for load balancing|
|»»»»»» url|string(uri)|true|none|Backend URL (host and port only, path comes from basePath)|
|»»»»»» weight|integer|false|none|Relative weight for load balancing across multiple upstream targets. Reserved for future multi-target load balancing; not applied yet (only the first target is currently used).|
|»»»»» tls|object|false|none|Optional mutual-TLS presentation and trust for this backend. `identity` (string) names a gateway identity — a certificate uploaded to POST /certificates with usage: identity — to present on the connection. `trustedCAs` (array of string) lists usage: upstream certificates to trust for this backend in place of the gateway-wide trust bundle; omit to use the gateway bundle. `verifyHostName` (boolean, default true) controls SAN/hostname verification against the target. Every target in a definition carrying `tls` must use https://. Unknown keys are rejected at deploy time.|
|»»»» upstream|any|true|none|The backend A2A agent and its auth configuration. Set exactly one of `url` (a direct backend URL) or `ref` (the name of an entry in `upstreamDefinitions`, resolved to that definition's first URL and `basePath`). The resolved URL is the base the gateway forwards A2A operation traffic to, and — in public passthrough card mode — the origin of the standard /.well-known/agent-card.json document.|

*allOf*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»»» *anonymous*|[Upstream](schemas.md#schemaupstream)|false|none|Upstream backend configuration (single target or reference)|
|»»»»»» url|string(uri)|false|none|Direct backend URL to route traffic to|
|»»»»»» ref|string|false|none|Reference to a predefined upstreamDefinition. Only in a RestApi can it name a gateway-wide Backend: there, a name that is not one of the API's `upstreamDefinitions` refers to the Backend of that name, which must exist when the API is deployed; otherwise the API is refused (`400`). An API saved with `deploymentState` `undeployed` isn't checked, so it can be saved before the Backend exists. The other kinds that use this field, such as an MCP proxy, an Agent or an LLM provider, must name one of their own `upstreamDefinitions`, and a GraphQLApi, which has none, rejects it. Requests go to the Backend's current endpoints. A templated Backend's key comes only from a policy, so a RestApi whose upstream names one deploys with a `BACKEND_TEMPLATED` warning, and requests that use that upstream get `503` unless a custom policy routes them to the Backend with a valid key. A Backend that a deployed API's upstream refers to cannot be deleted (`409`), unless the API also has an upstream definition of that name, which its upstream then names instead.|
|»»»»»» hostRewrite|string|false|none|Controls how the Host header is handled when routing to the upstream. `auto` delegates host rewriting to Envoy, which rewrites the Host header using the upstream cluster host. `manual` disables automatic rewriting and expects explicit configuration.|
|»»»»»» tls|object|false|none|Not supported on an inline upstream (a `url`-based main/sandbox entry); a tls block placed here is rejected at deploy time. Put it on the upstreamDefinitions entry referenced via `ref`.|

*oneOf*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»»»» *anonymous*|object|false|none|none|

*xor*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»»»» *anonymous*|object|false|none|none|

*and*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»»» *anonymous*|[UpstreamAuth](schemas.md#schemaupstreamauth)|false|none|none|
|»»»»»» auth|object|false|none|none|
|»»»»»»» type|string|true|none|"api-key" attaches the built-in set-headers policy by default (overridable via policyName) and accepts either the generic policyParams bucket or its own deprecated header/value fields below. "oauth2" attaches the built-in oauth2-generator policy by default (overridable via policyName) and always requires policyParams - there is no typed-field fallback for it. "other" attaches any policy by name - policyName and policyParams are both required in that case, since there is no built-in default or typed-field fallback for a non-built-in auth scheme. "none": no upstream authentication - the gateway attaches no auth policy of its own; auth (if any) is handled entirely by user-attached policies elsewhere.|
|»»»»»»» policyName|string|false|none|Name of the policy that implements this upstream auth. Optional for "api-key"/"oauth2" (defaults to the built-in policy for that type - api-key -> set-headers, oauth2 -> oauth2-generator); set it to point at your own fork or a newer major version's replacement instead. Required when type is "other".|
|»»»»»»» policyVersion|string|false|none|Major version of policyName to attach (e.g. "v1"), same format and resolution rules as Policy.version. Optional - defaults to the highest version available in the gateway image when omitted. If set, it must match a version actually loaded in this gateway build, or config validation fails.|
|»»»»»»» policyParams|object|false|none|Parameters passed verbatim to policyName (or the built-in default for type). Required when type is "oauth2" or "other" - oauth2 has no typed fields at all, only this bucket (e.g. {tokenEndpoint: ..., clientId: ..., clientSecret: ...} for the token-endpoint path, or {bearerToken: ...} for a directly-supplied credential). For "api-key", optional: replaces the deprecated header/value fields below when set; do not set both at once.|
|»»»»»»» header|string|false|none|Deprecated: use policyParams (e.g. {request: {headers: [{name: ..., value: ...}]}} - the set-headers policy's own param shape) instead. HTTP header to set on outbound requests. Applies when type is api-key. Still honored when policyParams is omitted, for backward compatibility.|
|»»»»»»» value|string|false|write-only|Deprecated: use policyParams instead. Upstream credential. Applies when type is api-key. Still honored when policyParams is omitted, for backward compatibility. Write-only: accepted on create/update and never returned by the management API on a read, for any role. Supply either a literal value or a secret reference (e.g. a `secret` template expression); either way the field is omitted from management API response bodies. An update that omits it inherits the stored value; set `type: none` to remove auth.|

*continued*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»»»» deploymentState|string|false|none|Desired deployment state - 'deployed' (default) or 'undeployed'. When set to 'undeployed', the Agent is removed from router traffic but configuration and policies are preserved for potential redeployment.|
|»»»» resilience|[Resilience](schemas.md#schemaresilience)|false|none|Backend/route timeout configuration. Maps to Envoy RouteAction timeouts. Can be set at the API level (applies to all routes) and/or the operation level (applies to that operation's route). When set at both levels, the operation-level value takes precedence. When unset, the gateway's global route timeout defaults apply.|
|»»»»» timeout|string|false|none|Maximum time for the entire route (request to upstream response). "0s" disables the timeout.|
|»»»»» idleTimeout|string|false|none|Per-route stream idle timeout (overrides the listener stream idle timeout for this route). "0s" disables the timeout.|
|»»»» a2a|[A2AConfig](schemas.md#schemaa2aconfig)|true|none|A2A-specific agent configuration.|
|»»»»» protocolVersion|string|true|none|A2A protocol version exposed by the gateway. This selects the agent's operation set and HTTP+JSON bindings, the Agent Card model its managed card is validated against, and the field-presence rules used to sign that card — an agent exposes exactly one version and the gateway performs no protocol-version conversion. Managed Agent Card interfaces must advertise this version; in passthrough mode the upstream is responsible for advertising it.|
|»»»»» operationConfigs|[A2AOperationConfigs](schemas.md#schemaa2aoperationconfigs)|true|none|Transport exposure and common or operation-specific configuration for A2A operations. These policies and transports do not apply to public Agent Card serving.|
|»»»»»» transports|[[A2ATransport](schemas.md#schemaa2atransport)]|true|none|Ordered A2A protocol bindings and their gateway-facing path prefixes. This is runtime routing configuration, not Agent Card transformation or transport conversion.|
|»»»»»»» protocolBinding|[A2AProtocolBinding](schemas.md#schemaa2aprotocolbinding)|true|none|A2A protocol binding exposed at a transport's path prefix.|
|»»»»»»» pathPrefix|string|false|none|Gateway-facing path prefix relative to spec.context. The root value / means that no additional path segment is inserted. For JSONRPC, this is the endpoint path; for HTTP+JSON, canonical operation paths are appended below it. This field does not select or replace the generic upstream.|
|»»»»»» policies|[[Policy](schemas.md#schemapolicy)]|false|none|Ordered policies applied to every A2A operation, before operation-level policies. These policies do not apply to the public Agent Card discovery route.|
|»»»»»»» name|string|true|none|Name of the policy|
|»»»»»»» version|string|true|none|Version of the policy. Only major-only version is allowed (e.g., v0, v1). Full semantic version (e.g., v1.0.0) is not accepted and will be rejected. The Gateway Controller resolves the major version to the single matching full version installed in the gateway image.|
|»»»»»»» executionCondition|string|false|none|Expression controlling conditional execution of the policy|
|»»»»»»» params|object|false|none|Arbitrary parameters for the policy (free-form key/value structure)|
|»»»»»» faultPolicies|[[Policy](schemas.md#schemapolicy)]|false|none|Ordered list of policies executed only when a request fails, over the error response. Applies to every A2A operation, and like policies above it does not apply to the public Agent Card discovery route — that route declares its own under agentCard.public.faultPolicies.<br><br>Each entry is labelled with the source of the failure, so an entry that should see only some failures narrows with executionCondition.|
|»»»»»» operations|[[A2AOperationConfig](schemas.md#schemaa2aoperationconfig)]|false|none|Optional per-operation configuration keyed by canonical A2A operation name. This array is not an allowlist: unlisted standard operations still receive spec.a2a.operationConfigs.policies. Public Agent Card discovery is configured separately.|
|»»»»»»» name|[A2AOperationName](schemas.md#schemaa2aoperationname)|true|none|Canonical A2A operation name. These names match the standard JSON-RPC and gRPC method names, but identify the binding-independent A2A operation. The effective set is closed and is the one defined by the agent's spec.a2a.protocolVersion; the values below are A2A 1.0's eleven operations, that being the only protocol version currently supported. A name outside the selected version's set is rejected at deploy time.|
|»»»»»»» policies|[[Policy](schemas.md#schemapolicy)]|false|none|Ordered policies applied after spec.a2a.operationConfigs.policies when this operation is selected.|
|»»»»»»» faultPolicies|[[Policy](schemas.md#schemapolicy)]|false|none|Ordered list of policies executed only when this operation fails, over the error response.<br><br>Both levels run and the operation-level entries run FIRST. They are additive rather than an override: a fault entry is a handler, not a setting, so an operation-specific notification and an agent-wide audit hook both fire.|
|»»»»»»» resilience|[Resilience](schemas.md#schemaresilience)|false|none|Backend/route timeout configuration. Maps to Envoy RouteAction timeouts. Can be set at the API level (applies to all routes) and/or the operation level (applies to that operation's route). When set at both levels, the operation-level value takes precedence. When unset, the gateway's global route timeout defaults apply.|
|»»»»» agentCard|[A2AAgentCard](schemas.md#schemaa2aagentcard)|false|none|Public Agent Card configuration and optional protected Agent Card configuration for the authenticated A2A GetExtendedAgentCard operation.<br>The whole block is optional, and so is `public`. When either is omitted the gateway serves the public Agent Card in `passthrough` mode at /.well-known/agent-card.json, with `rewriteUrls` disabled and no public Agent Card policies — the same configuration as writing that block out explicitly. Omitting `protected` is *not* equivalent to omitting `public`: it keeps the compatibility behaviour described on that schema and is never turned into an explicit protected configuration by defaulting.|
|»»»»»» public|[A2APublicAgentCard](schemas.md#schemaa2apublicagentcard)|false|none|Public Agent Card serving. `mode` selects whether the card is proxied from the upstream (`passthrough`) or validated, stored, and served by the gateway (`managed`), and defaults to `passthrough` when omitted. Mode-specific rules are enforced at deploy time, not by this schema: `managed` requires `content`; `passthrough` accepts neither `content` nor `signing`, because the gateway does not parse or sign a proxied card, and only `passthrough` accepts `rewriteUrls`.|
|»»»»»»» mode|string|false|none|How the public Agent Card is produced. Defaults to `passthrough`, which is also what an omitted `public` or `agentCard` block resolves to.|
|»»»»»»» path|[A2AAgentCardPath](schemas.md#schemaa2aagentcardpath)|false|none|Exact gateway-facing Agent Card path relative to spec.context. When omitted, the gateway uses /.well-known/agent-card.json. A custom path replaces that default route rather than creating an additional alias. In passthrough mode this does not change the upstream discovery path.|
|»»»»»»» policies|[[Policy](schemas.md#schemapolicy)]|false|none|Ordered policies applied only to public Agent Card serving.|
|»»»»»»» faultPolicies|[[Policy](schemas.md#schemapolicy)]|false|none|Ordered list of policies executed only when serving the public Agent Card fails, over the error response.<br><br>Separate from spec.a2a.operationConfigs.faultPolicies for the same reason the policies list is: discovery is reachable before any operation is invoked, and an agent that leaves its card unauthenticated while guarding its operations would otherwise have the operations' handlers fire for a discovery failure.|
|»»»»»»» rewriteUrls|[A2ACardRewriteUrls](schemas.md#schemaa2acardrewriteurls)|false|none|Whether the gateway rewrites `supportedInterfaces[].url` in a proxied Agent Card response so each entry points at the gateway endpoint serving that protocol binding, using the original request's HTTP or HTTPS scheme and the authority the client reached the gateway on.<br>Valid only in `passthrough` mode, and rejected at deploy time in `managed` mode, where the gateway already owns the document and its interfaces are validated against the configured transports instead.<br>Defaults to true. A proxied card advertises the URLs the agent is reachable at, so forwarding it unchanged tells every client to bypass the gateway that was put in front of the agent — the default therefore points those URLs at the gateway. Every interface is rewritten: one whose binding the Agent's configured transports do not expose has no gateway endpoint of its own, so it is given the endpoint of the first configured transport rather than keeping the agent's own URL. The gateway does not serve that binding, so a client selecting it is refused by the gateway instead of reaching the agent directly. The gateway buffers the card response (up to 1 MiB) and drops the upstream `signatures` block, which no longer covers the returned bytes; it never signs a passthrough card, so a rewritten card is unsigned. Enabling it does not make the card's security declarations verifiable.<br>Set it to false to forward the proxied response — signatures included — byte-for-byte, accepting that clients configured from the card will not traverse the gateway.|
|»»»»»»» content|[A2AAgentCardDocument](schemas.md#schemaa2aagentcarddocument)|false|none|Complete A2A 1.0 Agent Card represented as a structured JSON object. JSON can be embedded directly because JSON object syntax is valid YAML. The controller additionally validates this object against the complete A2A Agent Card model for spec.a2a.protocolVersion, taken from the vendored A2A protocol definition (specification/a2a.proto). The document is stored and served as supplied — the gateway never rewrites it — so extension fields are preserved.|
|»»»»»»» signing|[A2ACardSigning](schemas.md#schemaa2acardsigning)|false|none|Optional signing configuration for a managed Agent Card. Passthrough cards cannot configure gateway signing. Agent authors only enable or disable signing: the active key, its key identifier, and the JWS algorithm are selected from administrator-owned gateway system configuration at signing time, so rotating the key — including to a key using a different algorithm — requires no edit to any Agent. A card is re-signed when its Agent is next deployed, not when the key rotates; until then it keeps verifying against the retired key, which stays published while any stored card references it.|
|»»»»»»»» enabled|boolean|true|none|Whether the gateway signs the managed card it serves, using the active Agent Card signing key configured by the gateway administrator.|
|»»»»»» protected|[A2AProtectedAgentCard](schemas.md#schemaa2aprotectedagentcard)|false|none|Authenticated extended Agent Card. It is served through the canonical GetExtendedAgentCard operation and uses that operation's policy chain — the policies in spec.a2a.operationConfigs, then any matching entry in spec.a2a.operationConfigs.operations. Public Agent Card policies never run for it, and it has no custom path or local policy list, because it is an A2A operation rather than a document at a location.<br>This block is optional, and omitting it is the same as configuring `passthrough` with `rewriteUrls` disabled: the extended Agent Card is guarded for every Agent. Writing the block out only chooses how the card is produced — whether the gateway serves a document of its own (`managed`) or forwards the authenticated request (`passthrough`) — and, for `passthrough`, whether the proxied response's interface URLs are rewritten. Unlike `public`, an omitted block is never materialized into an explicit protected configuration.<br>The gateway requires the request to have been authenticated by a policy in the Agent's own chain before the card is returned or proxied, and answers 401 otherwise. That applies in every mode and is not configurable: an Agent that attaches no authentication policy therefore fails closed instead of publishing its extended card, whether or not it declared this block. Where authentication sits among the configured policies is the Agent author's choice.<br>Unlike `public`, which is required and whose `mode` must be stated, this block defaults, because the safe reading of an author's silence about the more privileged of the two representations is to protect it.<br>Mode-specific rules are enforced at deploy time, not by this schema: `managed` requires `content`; `passthrough` accepts neither `content` nor `signing`, because the gateway does not parse or sign a proxied card, and only `passthrough` accepts `rewriteUrls`. When the public Agent Card is `managed`, it should additionally declare `capabilities.extendedAgentCard: true`, since that is what tells a client the operation exists at all. The declaration is recommended and is not enforced at deploy time.|
|»»»»»»» mode|string|true|none|How the protected Agent Card is produced. `managed` serves the supplied `content` from the gateway, and the request never reaches the upstream. `passthrough` forwards the authenticated request and proxies the upstream's own response, unchanged unless `rewriteUrls` is enabled.|
|»»»»»»» rewriteUrls|[A2ACardRewriteUrls](schemas.md#schemaa2acardrewriteurls)|false|none|Whether the gateway rewrites `supportedInterfaces[].url` in a proxied Agent Card response so each entry points at the gateway endpoint serving that protocol binding, using the original request's HTTP or HTTPS scheme and the authority the client reached the gateway on.<br>Valid only in `passthrough` mode, and rejected at deploy time in `managed` mode, where the gateway already owns the document and its interfaces are validated against the configured transports instead.<br>Defaults to true. A proxied card advertises the URLs the agent is reachable at, so forwarding it unchanged tells every client to bypass the gateway that was put in front of the agent — the default therefore points those URLs at the gateway. Every interface is rewritten: one whose binding the Agent's configured transports do not expose has no gateway endpoint of its own, so it is given the endpoint of the first configured transport rather than keeping the agent's own URL. The gateway does not serve that binding, so a client selecting it is refused by the gateway instead of reaching the agent directly. The gateway buffers the card response (up to 1 MiB) and drops the upstream `signatures` block, which no longer covers the returned bytes; it never signs a passthrough card, so a rewritten card is unsigned. Enabling it does not make the card's security declarations verifiable.<br>Set it to false to forward the proxied response — signatures included — byte-for-byte, accepting that clients configured from the card will not traverse the gateway.|
|»»»»»»» content|[A2AAgentCardDocument](schemas.md#schemaa2aagentcarddocument)|false|none|Complete A2A 1.0 Agent Card represented as a structured JSON object. JSON can be embedded directly because JSON object syntax is valid YAML. The controller additionally validates this object against the complete A2A Agent Card model for spec.a2a.protocolVersion, taken from the vendored A2A protocol definition (specification/a2a.proto). The document is stored and served as supplied — the gateway never rewrites it — so extension fields are preserved.|
|»»»»»»» signing|[A2ACardSigning](schemas.md#schemaa2acardsigning)|false|none|Optional signing configuration for a managed Agent Card. Passthrough cards cannot configure gateway signing. Agent authors only enable or disable signing: the active key, its key identifier, and the JWS algorithm are selected from administrator-owned gateway system configuration at signing time, so rotating the key — including to a key using a different algorithm — requires no edit to any Agent. A card is re-signed when its Agent is next deployed, not when the key rotates; until then it keeps verifying against the retired key, which stays published while any stored card references it.|

*and*

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|»» *anonymous*|object|false|none|none|
|»»» status|[ResourceStatus](schemas.md#schemaresourcestatus)|false|read-only|Server-managed lifecycle fields. Populated on responses.|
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
|apiVersion|gateway.api-platform.wso2.com/v1|
|kind|Agent|
|hostRewrite|auto|
|hostRewrite|manual|
|type|api-key|
|type|oauth2|
|type|other|
|type|none|
|deploymentState|deployed|
|deploymentState|undeployed|
|protocolVersion|1.0|
|protocolBinding|JSONRPC|
|protocolBinding|HTTP+JSON|
|name|SendMessage|
|name|SendStreamingMessage|
|name|GetTask|
|name|ListTasks|
|name|CancelTask|
|name|SubscribeToTask|
|name|CreateTaskPushNotificationConfig|
|name|GetTaskPushNotificationConfig|
|name|ListTaskPushNotificationConfigs|
|name|DeleteTaskPushNotificationConfig|
|name|GetExtendedAgentCard|
|mode|managed|
|mode|passthrough|
|mode|managed|
|mode|passthrough|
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

## Get Agent by id

<a id="opIdgetAgentById"></a>

`GET /agents/{id}`

> Code samples

```shell

curl -X GET http://localhost:9090/api/management/v1/agents/{id} \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

Get an Agent by its ID.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

<h3 id="get-agent-by-id-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent.|

#### Detailed descriptions

**id**: Unique public identifier of the Agent.

> Example responses
>
> 200 Response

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

<h3 id="get-agent-by-id-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Agent details|[AgentConfiguration](schemas.md#schemaagentconfiguration)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Update an existing Agent

<a id="opIdupdateAgent"></a>

`PUT /agents/{id}`

> Code samples

```shell

curl -X PUT http://localhost:9090/api/management/v1/agents/{id} \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Update an existing Agent in the Gateway.

> Payload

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

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

<h3 id="update-an-existing-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent to update.|
|body|body|[AgentConfigurationRequest](schemas.md#schemaagentconfigurationrequest)|true|none|

#### Detailed descriptions

**id**: Unique public identifier of the Agent to update.

> Example responses
>
> 200 Response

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

<h3 id="update-an-existing-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Agent updated successfully|[AgentConfiguration](schemas.md#schemaagentconfiguration)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Delete an Agent

<a id="opIddeleteAgent"></a>

`DELETE /agents/{id}`

> Code samples

```shell

curl -X DELETE http://localhost:9090/api/management/v1/agents/{id} \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

Delete an Agent from the Gateway.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `developer`

</aside>

<h3 id="delete-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent to delete.|

#### Detailed descriptions

**id**: Unique public identifier of the Agent to delete.

> Example responses
>
> 200 Response

```json
{
  "status": "success",
  "message": "Agent deleted successfully",
  "id": "weather-agent-v1.0"
}
```

<h3 id="delete-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|Agent deleted successfully|Inline|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

<h3 id="delete-an-agent-responseschema">Response Schema</h3>

Status Code **200**

|Name|Type|Required|Restrictions|Description|
|---|---|---|---|---|
|» status|string|false|none|none|
|» message|string|false|none|none|
|» id|string|false|none|none|

## Create a new API key for an Agent

<a id="opIdcreateAgentAPIKey"></a>

`POST /agents/{id}/api-keys`

> Code samples

```shell

curl -X POST http://localhost:9090/api/management/v1/agents/{id}/api-keys \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Generate a new API key for an Agent in the Gateway. The key is a 32-byte random value encoded in hexadecimal, prefixed with `apip_`. Use the API Key policy on the Agent to validate incoming requests with this key.

> Payload

```json
{
  "name": "my-production-key"
}
```

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `consumer`

</aside>

<h3 id="create-a-new-api-key-for-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent to generate the key for|
|body|body|[APIKeyCreationRequest](schemas.md#schemaapikeycreationrequest)|true|none|

> Example responses
>
> 201 Response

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

<h3 id="create-a-new-api-key-for-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|201|[Created](https://tools.ietf.org/html/rfc7231#section-6.3.2)|API key created successfully|[APIKeyCreationResponse](schemas.md#schemaapikeycreationresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict (duplicate key or conflicting update)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Get the list of API keys for an Agent

<a id="opIdlistAgentAPIKeys"></a>

`GET /agents/{id}/api-keys`

> Code samples

```shell

curl -X GET http://localhost:9090/api/management/v1/agents/{id}/api-keys \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

List all API keys for an Agent in the Gateway.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `consumer`

</aside>

<h3 id="get-the-list-of-api-keys-for-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent to retrieve the keys for|

> Example responses
>
> 200 Response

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

<h3 id="get-the-list-of-api-keys-for-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|List of API keys|[APIKeyListResponse](schemas.md#schemaapikeylistresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Regenerate API key for an Agent

<a id="opIdregenerateAgentAPIKey"></a>

`POST /agents/{id}/api-keys/{apiKeyName}/regenerate`

> Code samples

```shell

curl -X POST http://localhost:9090/api/management/v1/agents/{id}/api-keys/{apiKeyName}/regenerate \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Regenerate an existing API key for an Agent in the Gateway. The previous key is revoked and replaced with a new 32-byte random value encoded in hexadecimal, prefixed with `apip_`.

> Payload

```json
{}
```

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `consumer`

</aside>

<h3 id="regenerate-api-key-for-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent|
|apiKeyName|path|string|true|Name of the API key to regenerate|
|body|body|[APIKeyRegenerationRequest](schemas.md#schemaapikeyregenerationrequest)|true|none|

> Example responses
>
> 200 Response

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

<h3 id="regenerate-api-key-for-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|API key rotated successfully|[APIKeyCreationResponse](schemas.md#schemaapikeycreationresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent or API key not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Update an API key for an Agent

<a id="opIdupdateAgentAPIKey"></a>

`PUT /agents/{id}/api-keys/{apiKeyName}`

> Code samples

```shell

curl -X PUT http://localhost:9090/api/management/v1/agents/{id}/api-keys/{apiKeyName} \
  -u {username}:{password} \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -d @payload.json

```

Update an API key with a custom value instead of auto-generating one.

> Payload

```json
{
  "name": "my-production-key"
}
```

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `consumer`

</aside>

<h3 id="update-an-api-key-for-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent|
|apiKeyName|path|string|true|Name of the API key to update|
|body|body|[APIKeyUpdateRequest](schemas.md#schemaapikeyupdaterequest)|true|none|

> Example responses
>
> 200 Response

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

<h3 id="update-an-api-key-for-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|API key updated successfully|[APIKeyCreationResponse](schemas.md#schemaapikeycreationresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid request (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent or API key not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|409|[Conflict](https://tools.ietf.org/html/rfc7231#section-6.5.8)|Conflict (duplicate key or conflicting update)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|

## Revoke an API key for an Agent

<a id="opIdrevokeAgentAPIKey"></a>

`DELETE /agents/{id}/api-keys/{apiKeyName}`

> Code samples

```shell

curl -X DELETE http://localhost:9090/api/management/v1/agents/{id}/api-keys/{apiKeyName} \
  -u {username}:{password} \
  -H 'Accept: application/json'

```

Revoke an API key. Once revoked, it can no longer be used to authenticate requests.

### Authentication

<aside class="warning">
This operation requires <strong>Basic Auth</strong> authentication.

Required roles: `admin`, `consumer`

</aside>

<h3 id="revoke-an-api-key-for-an-agent-parameters">Parameters</h3>

|Name|In|Type|Required|Description|
|---|---|---|---|---|
|id|path|string|true|Unique public identifier of the Agent to revoke the key for|
|apiKeyName|path|string|true|Name of the API key to revoke|

> Example responses
>
> 200 Response

```json
{
  "status": "success",
  "message": "API key revoked successfully"
}
```

<h3 id="revoke-an-api-key-for-an-agent-responses">Responses</h3>

|Status|Meaning|Description|Schema|
|---|---|---|---|
|200|[OK](https://tools.ietf.org/html/rfc7231#section-6.3.1)|API key revoked successfully|[APIKeyRevocationResponse](schemas.md#schemaapikeyrevocationresponse)|
|400|[Bad Request](https://tools.ietf.org/html/rfc7231#section-6.5.1)|Invalid configuration (validation failed)|[ErrorResponse](schemas.md#schemaerrorresponse)|
|404|[Not Found](https://tools.ietf.org/html/rfc7231#section-6.5.4)|Agent or API key not found|[ErrorResponse](schemas.md#schemaerrorresponse)|
|500|[Internal Server Error](https://tools.ietf.org/html/rfc7231#section-6.6.1)|Internal server error|[ErrorResponse](schemas.md#schemaerrorresponse)|
