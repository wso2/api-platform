# Contract: Policy SDK additions for Backends

- **Module**: `github.com/wso2/api-platform/sdk/core`
- **Package**: `policy/v1alpha2`
- **Delivered in**: wso2/api-platform#4264, released as `sdk/core` **v0.6.0**. The version is
  assumed; it is not tagged yet, and the latest tag is `sdk/core/v0.5.6-alpha`.
- **Source**: `sdk/core/policy/v1alpha2/backend.go`, `action.go`, `fault_codes.go`.

This is the surface a policy (built-in or custom) uses to route a request to a Backend. The
controller and the policy engine hard-code no policy name: any policy that uses this contract
gets the same behaviour.

## 1. Routing directives (policy → engine)

These fields are on `UpstreamRequestHeaderModifications` (header phase) and
`UpstreamRequestModifications` (body phase):

| Field | Type | Meaning |
|---|---|---|
| `BackendName` | `*string` | Route to the global Backend of this name. `nil` means no change. |
| `BackendClusterName` | `*string` | Used with `BackendName`. It is the `ClusterName` of the record the policy checked, which pins the request to that revision. `nil` means any revision. |
| `BackendKey` | `*string` | Used with `BackendName`. It fills a templated Backend's placeholder, and must pass `IsValidBackendKey`. It is ignored when the request is routed anywhere else. |
| `UpstreamName` | `*string` | Existing field: route to one of the API's upstream definitions. |

Rules:

- `UpstreamName` and `BackendName` share one last-write-wins slot across the policy chain.
- A result that sets both routes to the API's upstream definition named `UpstreamName` when the
  route has one, and otherwise to the Backend named `BackendName`.
- A Backend the gateway does not hold fails closed with the generic 503 (fault code `905008`,
  which the response does not carry). The request never falls back to another upstream.
- On a route with one fixed upstream (a GraphQL API's, or an Agent's without upstream
  definitions), a result that sets both keeps the API's own upstream, and one that sets only
  `BackendName` fails closed (`fixed_route`).
- With `BackendClusterName` set, the request reaches the Backend only while its record still
  names that cluster. Otherwise it fails closed (`revision_changed`). A change to labels or the
  display name keeps the cluster name, so a check on labels is not pinned.
- A templated Backend without a valid `BackendKey` fails closed (`key_rejected`).

## 2. Lookup (engine → policy)

```go
func LookupBackend(name string) (BackendInfo, bool)                       // shared lazy resource store
func (lrs *LazyResourceStore) LookupBackend(name string) (BackendInfo, bool)

type BackendInfo struct {
    Name        string             // metadata.name
    ClusterName string             // "backend_" + Name + "_" + revision
    BasePath    string             // prefixed after the API context is stripped
    Labels      map[string]string  // shared; do not modify
    URLTemplate BackendURLTemplate // set only for a templated Backend
    HostRule    *BackendHostRule   // templated only; nil when no hostname rule applies
}
func (e BackendInfo) Templated() bool
func (e BackendInfo) AllowsHost(authority string) bool              // see section 3
func (e BackendInfo) MatchesLabels(matchLabels map[string]string) bool
```

The store holds one lazy resource per Backend, of type `LazyResourceTypeBackend` (`"Backend"`),
with these keys:

| Constant | Key |
|---|---|
| `BackendResourceKeyName` | `name` |
| `BackendResourceKeyClusterName` | `clusterName` |
| `BackendResourceKeyBasePath` | `basePath` |
| `BackendResourceKeyLabels` | `labels` |
| `BackendResourceKeyURLTemplate` | `urlTemplate` |
| `BackendResourceKeyHostRule` | `hostRule` |

Parsed records are cached per store version, so a lookup per request does not re-parse them.

## 3. Templated Backends and the host check

```go
func IsValidBackendName(name string) bool  // 3–40 chars, ^[a-z0-9]+(-[a-z0-9]+)*$
func IsValidBackendKey(key string) bool    // one DNS label: ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$
func ParseBackendURLTemplate(raw string) (BackendURLTemplate, bool)
func (t BackendURLTemplate) Expand(key string) (url, authority string, ok bool)
func (t BackendURLTemplate) Scheme() string
func (t BackendURLTemplate) String() string

type BackendHostRule struct { Mode string; Hostnames []string } // "deny" | "allow"; RE2, whole hostname
type BackendHostCheck func(rule *BackendHostRule, authority string) bool
func SetBackendHostCheck(check BackendHostCheck) // the policy engine registers the gateway's check
```

- A template is `scheme://host[:port]` with `http` or `https`.
  - The first host label holds exactly one placeholder: `{` + a lowercase letter + up to 31 of
    `[a-z0-9_]` + `}`. Fixed text around it is optional.
  - At least one fixed label follows, and the last label contains a letter.
  - The template is refused if it leaves no room for a one-character key: the first label must
    stay within 63 characters and the host within 253.
- `Expand` fills the placeholder with the key, whatever the placeholder is called. Every host a
  template reaches therefore ends in its fixed domain.
- `AllowsHost` behaves as follows:
  - with no `HostRule`, it is always true;
  - with a rule, it applies the registered check;
  - with a rule and no registered check, as outside the policy engine, it is false.

## 4. Constants

| Constant | Value | Use |
|---|---|---|
| `BackendClusterPrefix` | `"backend_"` | Reserved cluster prefix. It must match the controller's `models.BackendClusterPrefix`. |
| `LazyResourceTypeBackend` | `"Backend"` | Lazy resource type of Backend records. |
| `FaultCodeBackendUnavailable` | `"905008"` | The engine failed to reach a Backend that a policy or the route chose. |
| `FaultCodeNoBackendAvailable` | `"960007"` | A routing policy could route the request to no Backend it may use. It is paired with `FaultTypeMediation` and `DirectionRequest`. The value was `960006` in the PR descriptions and the design; see plan.md. |

## 5. Policy definition annotation (policy → controller)

A policy parameter whose JSON schema carries `x-choreolabs-backend-routing` tells the controller
that the parameter names Backends:

| Value | Meaning | Effect in the controller |
|---|---|---|
| `name` | A fixed target, such as dynamic-endpoint's `targetUpstream`. | The route becomes divertible, and the value counts as a fixed-target reference for the delete guard. |
| `expression` | A per-request choice, such as `backendExpression` in the reference implementation (wso2/gateway-controllers#414). | The route becomes divertible; the value is not counted by the delete guard. |

A route becomes divertible this way on the kinds deployed as REST APIs (RestApi, MCP proxy, LLM
provider, LLM proxy). A GraphQL API's route, and an Agent's without upstream definitions, keeps
its one fixed upstream.

A policy's `systemParameters` can also make a route divertible. The controller validates such
parameters against the policy's JSON schema only. For example, an expression that does not
compile is accepted at deploy, and the route answers 500 (`905005`) until it is fixed.

## 6. Built-in consumer: dynamic-endpoint v1.1.0

Delivered in wso2/gateway-controllers#508, at `policies/dynamic-endpoint/`.

- The only parameter is `targetUpstream`, annotated `x-choreolabs-backend-routing: name` and
  `x-wso2-policy-advanced-param: true`, with `additionalProperties: false`.
- The policy sets `UpstreamName` and `BackendName` to the same value. It drops space around
  `targetUpstream`; names otherwise match exactly, including case.
- `go.mod` requires `sdk/core v0.6.0`.
