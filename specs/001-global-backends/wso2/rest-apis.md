# **REST APIs**

All endpoints are on the gateway controller's management API, base path `/api/management/v1` (port 9090 by default). The gateway management API authorizes by role (`admin`, `developer`), not by OAuth2 scope, and has no organization: a gateway controller serves one gateway, and every query is scoped to that gateway's own ID, which the controller takes from its configuration, never from the request.

# 1. Summary of Changes

| Endpoint | Method | Change | Breaking? |
| :---- | :---- | :---- | :---- |
| `/backends` | POST | New | No |
| `/backends` | GET | New | No |
| `/backends/{id}` | GET | New | No |
| `/backends/{id}` | PUT | New | No |
| `/backends/{id}` | DELETE | New | No |
| `/rest-apis`, `/rest-apis/{id}` | POST, PUT | Modified: `upstream.main.ref` and `upstream.sandbox.ref` may name a Backend; new warning code `BACKEND_TEMPLATED` | No (see §7) |
| `/certificates/{id}` | DELETE | Modified: also refused with 409 while a Backend's `tls` names the certificate | No (see §7) |

# 2. Create a Backend

Adds a gateway-wide Backend. Called by gateway administrators, the `ap` CLI (`ap gateway apply`) and the Kubernetes operator. (The immutable-gateway loader uses the same service in process, not this endpoint.)

```
POST /api/management/v1/backends
```

**Audience**: Admin

**Authorization**

| | |
| :---- | :---- |
| Authentication | HTTP Basic (users under `[controller.auth.basic]`) or a JWT bearer token from the configured IDP (`[controller.auth.idp]`; roles come from the configured roles claim and role mapping). |
| Required scope(s) | None; the API authorizes by role. Role: `admin` |
| Tenant scoping | No organization. Rows are filtered by the controller's own `gateway_id`, taken from its configuration; nothing in the path, query or body selects it. |

**Request**

```
Headers:
  Authorization: Basic {credentials} | Bearer {token}
  Content-Type: application/yaml | application/json

Path parameters:
  none

Query parameters:
  none
```

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": {
    "name": "billing-eu",
    "labels": { "team": "billing" }
  },
  "spec": {
    "displayName": "Billing backend (EU)",
    "basePath": "/v2",
    "timeout": { "connect": "2s" },
    "endpoints": [
      { "url": "https://billing-eu-1.internal.example.com:8443", "weight": 70 },
      { "url": "https://billing-eu-2.internal.example.com:8443", "weight": 30 }
    ],
    "tls": {
      "identity": "gateway-billing",
      "trustedCAs": ["billing-ca"],
      "verifyHostName": true
    }
  }
}
```

| Field | Type | Required | Description |
| :---- | :---- | :---- | :---- |
| `apiVersion` | string | Yes | Exactly `gateway.choreolabs.com/v1`. |
| `kind` | string | Yes | Exactly `Backend`. |
| `metadata.name` | string | Yes | 3-40 characters, `^[a-z0-9]+(-[a-z0-9]+)*$`. Unique on the gateway. Never changes after creation. APIs refer to the Backend by it. |
| `metadata.labels` | map of string | No | Keys must not contain whitespace. Built-in routing by name never reads labels; a custom policy can (`MatchesLabels`). |
| `metadata.annotations` | map of string | No | Arbitrary non-identifying metadata. |
| `spec.displayName` | string | No | At most 253 characters. |
| `spec.description` | string | No | At most 1023 characters. |
| `spec.basePath` | string | No | Prefixed to every request routed to the Backend after the API context is stripped. Starts with `/`, does not end with `/`, and holds path characters only (`?`, `#` and spaces are refused). Omit for root. |
| `spec.timeout.connect` | string | No | Connection timeout, for example `2s` or `500ms`. |
| `spec.endpoints` | array | Yes | One or more. |
| `spec.endpoints[].url` | string | Yes | `scheme://host[:port]`, `http` or `https`. No path, query, fragment or user info. All endpoints use one scheme; a Backend with `tls` uses `https`. A templated Backend has exactly one endpoint whose first host label holds one placeholder, for example `https://api-{env}.example.com`. |
| `spec.endpoints[].weight` | integer | No | 0-100. Omitted or 0 counts as 1. The weight applies to each address the endpoint's host name resolves to. |
| `spec.tls` | object | No | `identity` (client certificate name), `trustedCAs` (certificate names), `verifyHostName`. The named certificates must exist on the gateway. Unknown keys are rejected. |

**Response** - `201 Created`

Header `Location: /api/management/v1/backends/billing-eu`.

```json
{
  "apiVersion": "gateway.choreolabs.com/v1",
  "kind": "Backend",
  "metadata": { "name": "billing-eu", "labels": { "team": "billing" } },
  "spec": { "displayName": "Billing backend (EU)", "basePath": "/v2", "...": "as sent" },
  "status": {
    "id": "billing-eu",
    "state": "deployed",
    "createdAt": "2026-12-14T07:21:13Z",
    "updatedAt": "2026-12-14T07:21:13Z"
  }
}
```

`status.warnings` is added when the Backend warrants one, for example `TLS_NO_TRUST_SOURCE` when the gateway trust bundle is empty and the Backend lists no `trustedCAs`.

**Error responses**

Management API errors use `{"status":"error","message":"...","errors":[{"field":"...","message":"..."}]}`. Authentication and authorization failures come from the shared middleware and use `{"code":"...","message":"..."}`.

| Status | Condition | Body |
| :---- | :---- | :---- |
| 400 | Invalid definition, an endpoint refused by the network access control, or a create that would take the gateway's Backends over 8 MiB of published records together | `message` "Backend configuration validation failed"; one `errors` entry per field. An access-control refusal names the field only, never the URL. The size refusal names `spec`. |
| 401 | No credentials, or invalid credentials | `{"code":"skip_authz","message":"no valid authentication credentials provided"}` when no authenticator applies; `{"code":"authentication_failed","message":"authentication failed"}` when credentials fail. Existing shared behaviour, unchanged by this feature. |
| 403 | Caller lacks the `admin` role | `{"code":"forbidden","message":"forbidden"}` |
| 409 | A Backend of that name already exists | `message` naming the conflict. |
| 413 | Body larger than 256 KiB | `message` "Request body too large". |
| 500 | Unexpected failure | `message` "Failed to create backend". |
| 503 | The gateway's storage cannot hold Backends | `message` "Global backends are not available on this gateway". |

**Notes**

* No pagination or idempotency key. A retried `POST` after a lost response gets 409.
* Each change to endpoints, weights, base path, TLS or timeout becomes a new revision with its own Envoy cluster, `backend_{name}_{revision}`.
* A templated Backend is reachable only through a custom policy that supplies a valid key per request.

# 3. List Backends

Lists the gateway's Backends, so API developers can see the names their APIs can route to.

```
GET /api/management/v1/backends
```

**Audience**: Admin, API developer

**Authorization**

| | |
| :---- | :---- |
| Authentication | HTTP Basic or IDP JWT, as in §2 |
| Required scope(s) | None; the API authorizes by role. Role: `admin` or `developer` |
| Tenant scoping | No organization. Rows are filtered by the controller's own `gateway_id`, taken from its configuration; nothing in the path, query or body selects it. |

**Request**

```
Headers:
  Authorization: Basic {credentials} | Bearer {token}

Path parameters:
  none

Query parameters:
  none
```

**Response** - `200 OK`

```json
{
  "status": "success",
  "count": 1,
  "backends": [ { "apiVersion": "gateway.choreolabs.com/v1", "kind": "Backend", "metadata": { "name": "billing-eu" }, "spec": { "...": "..." }, "status": { "id": "billing-eu", "state": "deployed" } } ]
}
```

**Error responses**

| Status | Condition | Body |
| :---- | :---- | :---- |
| 401 | No credentials, or invalid credentials | As in §2. |
| 403 | Caller has neither role | `{"code":"forbidden","message":"forbidden"}` |
| 500 | Unexpected failure | `message` "Failed to list backends". |
| 503 | Storage cannot hold Backends | As in §2. |

**Notes**

* Sorted by name. No paging and no label filter; the shape `{status, count, backends}` matches the sibling gateway resources.

# 4. Get a Backend

```
GET /api/management/v1/backends/{id}
```

**Audience**: Admin, API developer

**Authorization**

| | |
| :---- | :---- |
| Authentication | HTTP Basic or IDP JWT, as in §2 |
| Required scope(s) | None; the API authorizes by role. Role: `admin` or `developer` |
| Tenant scoping | No organization. Rows are filtered by the controller's own `gateway_id`, taken from its configuration; nothing in the path, query or body selects it. |

**Request**

```
Headers:
  Authorization: Basic {credentials} | Bearer {token}

Path parameters:
  id  string  the Backend's metadata.name
```

**Response** - `200 OK`: the Backend, as in §2.

**Error responses**

| Status | Condition | Body |
| :---- | :---- | :---- |
| 401 | No credentials, or invalid credentials | As in §2. |
| 403 | Caller has neither role | `{"code":"forbidden","message":"forbidden"}` |
| 404 | No Backend of that name | `message` "Backend 'billing-eu' not found" (echoes the requested name). |
| 500 | Unexpected failure | `message` "Failed to get backend". |
| 503 | Storage cannot hold Backends | As in §2. |

# 5. Replace a Backend

Replaces a Backend's spec and labels. Every API that routes to it follows without being edited or redeployed.

```
PUT /api/management/v1/backends/{id}
```

**Audience**: Admin

**Authorization**

| | |
| :---- | :---- |
| Authentication | HTTP Basic or IDP JWT, as in §2 |
| Required scope(s) | None; the API authorizes by role. Role: `admin` |
| Tenant scoping | No organization. Rows are filtered by the controller's own `gateway_id`, taken from its configuration; nothing in the path, query or body selects it. |

**Request**

```
Headers:
  Authorization: Basic {credentials} | Bearer {token}
  Content-Type: application/yaml | application/json

Path parameters:
  id  string  the Backend's metadata.name
```

Body and fields as in §2. `metadata.name` must equal `{id}`.

**Response** - `200 OK`: the Backend, as in §2, with `status.warnings` when warranted. An update that makes templated a Backend that deployed REST APIs use as their own upstream is accepted, with one `BACKEND_TEMPLATED` warning for each such API.

**Error responses**

| Status | Condition | Body |
| :---- | :---- | :---- |
| 400 | Invalid definition; access-control refusal; an update that would take the gateway's Backends over 8 MiB together; `metadata.name` differs from `{id}` ("a Backend cannot be renamed") | As in §2. |
| 401 | No credentials, or invalid credentials | As in §2. |
| 403 | Caller lacks the `admin` role | `{"code":"forbidden","message":"forbidden"}` |
| 404 | No Backend of that name | As in §4. |
| 413 | Body larger than 256 KiB | As in §2. |
| 500 | Unexpected failure | `message` "Failed to update backend". |
| 503 | Storage cannot hold Backends | As in §2. |

**Notes**

* A change to endpoints, weights, base path, TLS or timeout is a new revision: the new cluster is added before the record moves to it, and the old cluster is removed after. A change to labels, display name or description updates the record only.
* The gateway does not wait for Envoy and the policy engine to acknowledge each step, so during the switch a request can get Envoy's own `503` (response flag `NC`). By default a client gets that 503 with no fault code from the engine. The exception is an LLM provider or proxy with a policy that reads the response body or with fault policies attached: there the engine replaces the body with an OpenAI error carrying `101599` (`policy_engine.llm_errors.enable_openai_format`, on by default). The engine classifies the 503 as a router failure, `101599` (never `905008`): fault policies see that code only when `policy_engine.fault_policies.handle_upstream_faults` is on. No bound is set on this window.
* No optimistic-concurrency check: the last committed write wins.

# 6. Delete a Backend

```
DELETE /api/management/v1/backends/{id}
```

**Audience**: Admin

**Authorization**

| | |
| :---- | :---- |
| Authentication | HTTP Basic or IDP JWT, as in §2 |
| Required scope(s) | None; the API authorizes by role. Role: `admin` |
| Tenant scoping | No organization. Rows are filtered by the controller's own `gateway_id`, taken from its configuration; nothing in the path, query or body selects it. |

**Request**

```
Headers:
  Authorization: Basic {credentials} | Bearer {token}

Path parameters:
  id  string  the Backend's metadata.name
```

**Response** - `200 OK`

```json
{ "status": "success", "message": "Backend deleted successfully", "id": "billing-eu" }
```

**Error responses**

| Status | Condition | Body |
| :---- | :---- | :---- |
| 401 | No credentials, or invalid credentials | As in §2. |
| 403 | Caller lacks the `admin` role | `{"code":"forbidden","message":"forbidden"}` |
| 404 | No Backend of that name | As in §4. |
| 409 | A deployed API names the Backend as a fixed target (its `upstream.main.ref` or `upstream.sandbox.ref`, or a policy parameter such as dynamic-endpoint's `targetUpstream`) and has no upstream definition of that name | `message` "Backend 'billing-eu' is the fixed target of deployed APIs: ..."; one `errors` entry per reference, with "referenced by API 'orders-api-v1.0'" and, for a RestApi or an Agent, the field path (for example `spec.upstream.main.ref`). |
| 409 | A deployed API cannot be read, for example because a secret its templates name is gone, so the gateway cannot tell whether it names the Backend | `message` "Can't verify that Backend 'billing-eu' is unused: RestApi 'orders-api-v1.0' can't be read. Fix or undeploy it, then delete the Backend"; one `errors` entry naming the API. |
| 500 | Unexpected failure | `message` "Failed to delete backend". |
| 503 | Storage cannot hold Backends | As in §2. |

**Notes**

* A Backend chosen only per request by a custom policy, or named only in gateway configuration, does not block the delete; those requests get the generic `503` afterwards.
* If sending the record withdrawal to the policy engine fails, the delete still succeeds; the record and cluster stay in service until the next Backend publish.

# 7. Changes to Existing Endpoints

**`POST /rest-apis`, `PUT /rest-apis/{id}`** - `spec.upstream.main.ref` and `spec.upstream.sandbox.ref` may name a Backend. No field is added.

```json
{
  "spec": {
    "upstream": { "main": { "ref": "billing-eu" } }
  }
}
```

* **Resolution**: an entry of the API's own `upstreamDefinitions` with that name always wins; otherwise the name must be an existing Backend, else 400 with the field and "... and no Backend named 'billing-eu' exists". Nothing is deployed on refusal. An undeploy is never refused for a missing Backend.
* **Templated Backend**: accepted with a `BACKEND_TEMPLATED` entry in `status.warnings` for that field; requests that use that upstream get `503` unless a custom policy supplies a valid key.
* **Backward compatibility**: a reference that matched an upstream definition behaves as before. A reference that matched nothing was already refused with 400; it is now accepted when a Backend of that name exists. Only REST APIs gain this; other kinds keep references to their own definitions.
* **Warning enum**: `BACKEND_TEMPLATED` is a new value of `Warning.code`. A client that validates the enum strictly sees a value it does not know.

**`DELETE /certificates/{id}`** - also refused with 409 while a Backend's `tls.identity` or `tls.trustedCAs` names the certificate, including revisions the gateway still serves. The answer names each Backend and its field and is merged with the existing deployed-API check.

* **Backward compatibility**: no Backends exist before the upgrade, so existing deletes behave as before.

# 8. OpenAPI Spec

* Spec file(s) updated: `gateway/gateway-controller/api/management-openapi.yaml` (paths `/backends`, `/backends/{id}`; schemas `BackendRequest`, `Backend`, `BackendConfiguration`; tag `Backend Management`; `BACKEND_TEMPLATED` in `Warning.code`). Reference page: `docs/rest-apis/gateway/backend-management.md`.
* Scopes declared in the spec: none; `x-basicauth-roles: [admin]` on `POST`, `PUT`, `DELETE` and `[admin, developer]` on the two `GET`s.
* CLI sync required: Partly. `ap gateway apply -f` accepts `kind: Backend` (create, or update when the name exists). There is no `ap gateway backend` command group for list, get and delete; it is a follow-up.
