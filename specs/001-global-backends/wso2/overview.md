# **Global Backends (phase 1, gateway)**

| | |
| :---- | :---- |
| Author(s) | Feature developer, gateway team (name to be filled by the author) |
| Status | Draft |
| Last updated | 2026-12-14 |
| GitHub issue | [https://github.com/wso2/api-platform/issues/4269](https://github.com/wso2/api-platform/issues/4269) |
| Related docs | Design discussion [wso2/api-platform discussion #4177](https://github.com/wso2/api-platform/discussions/4177); in this set: Global Backends (phase 1, gateway) - Specification, Feature Capabilities, Global Backends (phase 1, gateway) - Implementation, REST APIs, Proposed DB Schema, Test Scenarios, Security Impact Review Questionnaire, R&D Task Completion Questionnaire |

# What is the problem we are trying to solve?

Each API on the gateway carries its own copy of its backend's URL, TLS settings and timeout. Many APIs often share one backend, and the gateway has no way to define that backend once. The built-in dynamic routing policy can only pick among the upstreams declared inside the same API.

The problem has three main parts:

* **No shared upstream**

  When ten APIs use one backend, moving it, rotating its certificates or changing its timeout means editing and redeploying ten APIs, with a window in which they disagree.

* **Routing is confined to one API**

  The dynamic-endpoint policy cannot send an operation, or a tenant's requests, to a backend that the API itself does not declare.

* **Silent routing failures**

  A `targetUpstream` that names no definition deploys fine, and every request then gets an empty 503. On an API with no upstream definitions and no sandbox, the policy is ignored and requests reach the main upstream.

# Why should it be solved?

* **One change, every API** - Operations change a backend once; every API that routes to it follows without being edited or redeployed.
* **Shared routing targets** - API developers route a whole API, one operation, or (through a custom policy) each request to a backend the platform team maintains.
* **Clear failures** - A reference to a missing backend is refused at deploy, and a request that cannot be routed gets one generic 503 with an error ID that ties it to the gateway log.

# Proposed Solution

A **Backend** (`kind: Backend`, `apiVersion: gateway.choreolabs.com/v1`) is a named upstream that the gateway holds once, outside any API: endpoints with weights, a base path, a connection timeout, TLS settings and labels. APIs refer to it by name in one of three ways: a REST API's own `upstream.main.ref` or `upstream.sandbox.ref`; the dynamic-endpoint policy's fixed `targetUpstream` (v1.1.0); or a custom policy built on the policy SDK, per request. The gateway controller stores Backends, turns each Backend version into its own Envoy cluster, and publishes a Backend record to the policy engine, which decides per request which cluster a request goes to, or fails it closed. In phase 1 Backends are local to each gateway; the control plane does not see them.

**Gateway controller responsibilities**

* Manage Backends through the management API, the CLI, immutable files and the Kubernetes operator, with validation, network access control and audit.
* Turn each Backend revision into a cluster, add the new cluster before the record points to it, and remove the old one after.
* Refuse a deploy whose upstream reference names a missing Backend, and refuse to delete a Backend (or a certificate) that deployed APIs still name.
* Keep replicas in step through the event hub.

**Policy engine and SDK responsibilities**

* Give policies a Backend lookup and routing directives, including a revision pin and a key for templated Backends.
* Route each request to one revision only, and answer every unroutable request with the same generic 503.

**Design principles**

* **An API's own definitions always win** - A Backend never redirects an API that declares an upstream of the same name, so creating a Backend cannot change an existing API.
* **Fail closed, never fall back** - A request that cannot reach its Backend is refused; it never reaches the API's own upstream or another backend.
* **Nothing changes for APIs that name no Backend** - Their generated routes stay identical.
* **The client never chooses the host** - A templated Backend's key fills one DNS label inside a fixed domain, and every host is checked against the gateway's access control.

## **Defining and using a Backend**

A Backend is created once by an administrator and named by APIs. The endpoints, validation and errors are in the REST APIs document; storage is in the Proposed DB Schema document.

```yaml
apiVersion: gateway.choreolabs.com/v1
kind: Backend
metadata:
  name: orders
spec:
  basePath: /v1
  endpoints:
    - url: https://orders-1.internal.example.com:8443
      weight: 70
    - url: https://orders-2.internal.example.com:8443
      weight: 30
---
# A REST API that routes to it (no upstreamDefinitions entry named "orders")
spec:
  upstream:
    main:
      ref: orders
```

## **Key Behaviours**

* **Missing Backend, two answers** - An upstream reference to a missing Backend is refused at deploy (400). A `targetUpstream` naming one deploys, answers 503 (`905008`) per request, and starts routing as soon as the Backend is created.
* **dynamic-endpoint behaviour change** - v1.1.0 reaches every API that uses the policy as `v1`. An API with no upstream definitions and no sandbox whose `targetUpstream` names nothing now gets 503 instead of reaching its main upstream. A GraphQL API, and an Agent with no upstream definitions, keeps the v1.0 behaviour: `targetUpstream` is ignored there.
* **Brief update window** - During a Backend update a request can get the router's own 503 (no fault code from the engine by default, except an OpenAI error body with `101599` on an LLM provider or proxy with a policy that reads the response body or with fault policies attached; fault policies see `101599`, never `905008`, only when `handle_upstream_faults` is on) while the router and the policy engine catch up. It never reaches the wrong revision.
* **Only REST APIs take a reference** - Other API kinds reach a Backend only through a policy. A GraphQL API, and an Agent with no upstream definitions, has one fixed upstream, so a policy cannot route it to a Backend.
* **Labels do not route** - Name routing ignores labels; a custom policy can read them.

# Challenges and solutions

| Challenge | Solution |
| :---- | :---- |
| A change applied in two places (router clusters, engine records) can mix versions mid-update. | One cluster per revision; the new cluster is pushed before the record names it, the old removed after, and each request is pinned to one revision. |
| A templated host chosen per request could turn the gateway into an open forwarder. | The key fills one DNS label of a fixed domain; hosts are checked per request by the engine and the DNS cache filter; the DNS cache is bounded and fails rather than evicts. |
| Existing code treats every row of the API tables as an API. | A separate `backends` table plus an `artifacts` row, kept out of the API bootstrap. |
| A deleted Backend would break every API that names it. | The delete is refused while a deployed API names it as a fixed target; per-request choices fail closed instead. |
| Kubernetes resources and immutable files arrive in any order. | The operator retries a REST API refused for a missing Backend once the Backend is programmed; the immutable loader creates Backends first. |

# Out of Scope

* The control plane (phase 2), expression routing in the built-in policy (a custom-policy capability), other API kinds' upstream references (phase 3) and per-Backend resilience (phase 4). The full list is in the Specification document, §1.

# Future Works

* Phase 2: platform-api and the portal create Backends and deploy them per gateway or to all gateways. Whether to refuse an API deploy until its Backend is on that gateway is still open.
* An acknowledgement-gated cutover to close the update window; dial-time address checks; atomic guards across replicas. The full list is in the Implementation document, §9.
* Open before release: performance targets and a perf-lab run, the dynamic-endpoint behaviour change, and the security and architecture reviews (Specification document, §7). A rollback was tested on SQLite and PostgreSQL on 2026-12-14.
