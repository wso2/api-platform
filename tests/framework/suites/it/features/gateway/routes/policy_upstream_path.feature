# Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

@policy-upstream-path @UPATH
Feature: The path a request reaches its upstream with after a policy rewrites or redirects it
  As an API developer whose policy rewrites a request's path or sends it to another upstream definition
  I want the upstream to receive its base path followed by the request path after the API context
  So that a policy never makes the upstream serve a path it did not ask for

  # In each API one operation carries the policy under test, and a set-headers policy that marks
  # the answers its chain handled; an operation without policies is the control. The testbench
  # echoes the path it received.
  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @UPATH-001
  Scenario: A redirected request whose upstream base path begins with the API context reaches that base path once
    Given I generate a unique value from "upath-base-api" and store it as "apiName"
    And I generate a unique API context from "/upath-base" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:apiName}            |
      | spec.displayName         | ${CTX:apiName}            |
      | spec.version             | v1.0                      |
      | spec.context             | ${CTX:apiContext}         |
      | spec.upstreamDefinitions | [{"name":"default","basePath":"/default","upstreams":[{"url":"http://testbench:3000"}]},{"name":"accounts","basePath":"${CTX:apiContext}-svc/v1","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"default"}} |
      | spec.operations          | [{"method":"GET","path":"/accounts/{id}","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"accounts"}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]},{"method":"GET","path":"/plain/{id}"}] |
    Then the response should be successful

    # The operation without the policy reaches the API's own upstream: its base path, then the
    # path after the context.
    When I send a "GET" request to "${CTX:apiContext}/plain/7" until status 200 and the response body contains "/default/plain/7" with body:
      """
      """
    Then the JSON response field "path" should be "/default/plain/7"

    # The redirected operation reaches "accounts" the same way. That base path begins with the API
    # context, and the route's rewrite must not apply to it again (which forwarded
    # /default-svc/v1/accounts/42). The policy chain reaches the policy engine separately from the
    # route; its set-headers policy marks the answers the chain handled.
    When I send a "GET" request to "${CTX:apiContext}/accounts/42" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "${CTX:apiContext}-svc/v1/accounts/42"

  @UPATH-002
  Scenario: A redirected request whose operation path begins with the API context reaches that operation path
    Given I generate a unique value from "upath-op-api" and store it as "apiName"
    And I generate a unique API context from "/upath-op" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:apiName}            |
      | spec.displayName         | ${CTX:apiName}            |
      | spec.version             | v1.0                      |
      | spec.context             | ${CTX:apiContext}         |
      | spec.upstreamDefinitions | [{"name":"default","basePath":"/default","upstreams":[{"url":"http://testbench:3000"}]},{"name":"root","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"default"}} |
      | spec.operations          | [{"method":"GET","path":"${CTX:apiContext}-items/{id}","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"root"}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]},{"method":"GET","path":"/plain/{id}"}] |
    Then the response should be successful

    When I send a "GET" request to "${CTX:apiContext}/plain/7" until status 200 and the response body contains "/default/plain/7" with body:
      """
      """
    Then the JSON response field "path" should be "/default/plain/7"

    # "root" has no base path, so the redirected request reaches it with the path after the context:
    # the operation's path, which begins with the API context (the route's rewrite applied again
    # forwarded /default-items/42).
    When I send a "GET" request to "${CTX:apiContext}${CTX:apiContext}-items/42" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "${CTX:apiContext}-items/42"

  @UPATH-003
  Scenario: A rewritten request reaches the upstream URL's base path followed by the rewritten path
    Given I generate a unique value from "upath-url-api" and store it as "apiName"
    And I generate a unique API context from "/upath-url" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}  |
      | name                   | ${CTX:apiName}             |
      | spec.displayName       | ${CTX:apiName}             |
      | spec.version           | v1.0                       |
      | spec.context           | ${CTX:apiContext}/$version |
      | spec.upstream.main.url | http://testbench:3000/base |
      | spec.operations        | [{"method":"GET","path":"/legacy/orders","policies":[{"name":"request-rewrite","version":"v1","params":{"pathRewrite":{"type":"ReplacePrefixMatch","replacePrefixMatch":"/v2/orders"}}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]},{"method":"GET","path":"/plain/{id}"}] |
    Then the response should be successful

    When I send a "GET" request to "${CTX:apiContext}/v1.0/plain/7" until status 200 and the response body contains "/base/plain/7" with body:
      """
      """
    Then the JSON response field "path" should be "/base/plain/7"

    # The API has no upstream definitions, so the policy engine sends the rewritten path without
    # the API context, and the route's own rewrite maps it: the context stripped, the URL's base
    # path prepended.
    When I send a "GET" request to "${CTX:apiContext}/v1.0/legacy/orders" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "/base/v2/orders"

  @UPATH-004
  Scenario: A rewritten request whose upstream base path begins with the API context reaches that base path once
    Given I generate a unique value from "upath-def-api" and store it as "apiName"
    And I generate a unique API context from "/upath-def" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:apiName}            |
      | spec.displayName         | ${CTX:apiName}            |
      | spec.version             | v1.0                      |
      | spec.context             | ${CTX:apiContext}         |
      | spec.upstreamDefinitions | [{"name":"own","basePath":"${CTX:apiContext}-svc","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"own"}} |
      | spec.operations          | [{"method":"GET","path":"/legacy/orders","policies":[{"name":"request-rewrite","version":"v1","params":{"pathRewrite":{"type":"ReplacePrefixMatch","replacePrefixMatch":"/v2/orders"}}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]},{"method":"GET","path":"/plain/{id}"}] |
    Then the response should be successful

    When I send a "GET" request to "${CTX:apiContext}/plain/7" until status 200 and the response body contains "-svc/plain/7" with body:
      """
      """
    Then the JSON response field "path" should be "${CTX:apiContext}-svc/plain/7"

    # The API routes through an upstream definition, so the policy engine sends the API context
    # with the rewritten path, and the path is complete before the route's rewrite, which must
    # not apply to it again (that forwarded <context>-svc-svc/v2/orders).
    When I send a "GET" request to "${CTX:apiContext}/legacy/orders" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "${CTX:apiContext}-svc/v2/orders"

  @UPATH-005
  Scenario: A redirected MCP request reaches the upstream's MCP endpoint path
    Given I generate a unique value from "upath-mcp" and store it as "mcpName"
    And I generate a unique API context from "/upath-mcp" and store it as "mcpContext"
    When I create MCP proxy from "resources/templates/mcp.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:mcpName}            |
      | displayName              | ${CTX:mcpName}            |
      | version                  | v1.0                      |
      | context                  | ${CTX:mcpContext}         |
      | specVersion              | 2025-06-18                |
      | spec.upstreamDefinitions | [{"name":"main","basePath":"${CTX:mcpContext}","upstreams":[{"url":"http://testbench:3000"}]},{"name":"twin","basePath":"${CTX:mcpContext}","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"ref":"main"} |
      | spec.policies            | [{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"twin"}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}] |
    Then the response should be successful

    # An MCP proxy forwards its endpoint to exactly the upstream's path, without "/mcp", and the
    # route's own rewrite keeps doing so for a redirected request. The path the request
    # transformation script computes appends "/mcp"; written back after the route's rewrite, it
    # forwarded <context>/mcp.
    When I set header "Content-Type" to "application/json"
    And I send a "POST" request to "${CTX:mcpContext}/mcp" until header "X-Upath-Chain" is "applied" with body:
      """
      {"jsonrpc":"2.0","id":1,"method":"ping"}
      """
    Then the response status code should be 200
    And the JSON response field "path" should be "${CTX:mcpContext}"

  @UPATH-006
  Scenario: A redirected request to the root operation with a query string reaches the upstream's root path
    Given I generate a unique value from "upath-root-api" and store it as "apiName"
    And I generate a unique API context from "/upath-root" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:apiName}            |
      | spec.displayName         | ${CTX:apiName}            |
      | spec.version             | v1.0                      |
      | spec.context             | ${CTX:apiContext}         |
      | spec.upstreamDefinitions | [{"name":"default","basePath":"/default","upstreams":[{"url":"http://testbench:3000"}]},{"name":"root","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"default"}} |
      | spec.operations          | [{"method":"GET","path":"/","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"root"}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]},{"method":"GET","path":"/plain/{id}"}] |
    Then the response should be successful

    When I send a "GET" request to "${CTX:apiContext}/plain/7?limit=10" until status 200 and the response body contains "/default/plain/7" with body:
      """
      """
    Then the JSON response field "path" should be "/default/plain/7"
    And the JSON response field "query" should be "limit=10"

    # Stripping the context from "<context>?limit=10" leaves only the query; the path keeps its
    # slash (it forwarded "?limit=10", which is no path at all), and the query reaches the upstream.
    When I send a "GET" request to "${CTX:apiContext}?limit=10" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "/"
    And the JSON response field "query" should be "limit=10"

  @UPATH-007
  Scenario: A redirected request on an API with a root context reaches the target's base path once
    # The API has the root context on its own host, so its routes match no other API's requests.
    Given I generate a unique value from "upath-rootctx-api" and store it as "apiName"
    And I generate a unique resource name from "upath-rootctx" and store it as "rootLabel"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:apiName}            |
      | spec.displayName         | ${CTX:apiName}            |
      | spec.version             | v1.0                      |
      | spec.context             | /                         |
      | spec.vhosts.main         | ${CTX:rootLabel}.example  |
      | spec.upstreamDefinitions | [{"name":"default","basePath":"/default","upstreams":[{"url":"http://testbench:3000"}]},{"name":"accounts","basePath":"/svc/v1","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"default"}} |
      | spec.operations          | [{"method":"GET","path":"/accounts/{id}","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"accounts"}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]},{"method":"GET","path":"/plain/{id}"}] |
    Then the response should be successful

    When I set request host to "${CTX:rootLabel}.example"
    And I send a "GET" request to "/plain/7" until status 200 and the response body contains "/default/plain/7" with body:
      """
      """
    Then the JSON response field "path" should be "/default/plain/7"

    # A root context leaves nothing to strip, and the route's rewrite for it matches every path:
    # it must not add the API's own base path to the redirected path (which forwarded
    # /default/svc/v1/accounts/42).
    When I send a "GET" request to "/accounts/42" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "/svc/v1/accounts/42"
    And I reset the request

  @UPATH-008
  Scenario: A redirected request to the bare API context on a wildcard operation reaches the target's base path without a slash
    Given I generate a unique value from "upath-bare-api" and store it as "apiName"
    And I generate a unique API context from "/upath-bare" and store it as "apiContext"
    And I generate a unique value from "upath-bare-control" and store it as "controlName"
    And I generate a unique API context from "/upath-bare-control" and store it as "controlContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:controlName}        |
      | spec.displayName         | ${CTX:controlName}        |
      | spec.version             | v1.0                      |
      | spec.context             | ${CTX:controlContext}     |
      | spec.upstreamDefinitions | [{"name":"default","basePath":"/default","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"default"}} |
      | spec.operations          | [{"method":"GET","path":"/*"}] |
    Then the response should be successful
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion} |
      | name                     | ${CTX:apiName}            |
      | spec.displayName         | ${CTX:apiName}            |
      | spec.version             | v1.0                      |
      | spec.context             | ${CTX:apiContext}         |
      | spec.upstreamDefinitions | [{"name":"default","basePath":"/default","upstreams":[{"url":"http://testbench:3000"}]},{"name":"v2","basePath":"/v2","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream            | {"main":{"ref":"default"}} |
      | spec.operations          | [{"method":"GET","path":"/*","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"v2"}},{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-Upath-Chain","value":"applied"}]}}}]}] |
    Then the response should be successful

    # The control: a wildcard operation's own route forwards the bare context as its upstream's
    # base path, with no slash added.
    When I send a "GET" request to "${CTX:controlContext}" until status 200 and the response body contains "/default" with body:
      """
      """
    Then the JSON response field "path" should be "/default"

    When I send a "GET" request to "${CTX:apiContext}/items/7" until header "X-Upath-Chain" is "applied"
    Then the response status code should be 200
    And the JSON response field "path" should be "/v2/items/7"

    # A path completed for the bare context matches what the route itself forwards: the target's
    # base path with nothing added (it forwarded "/v2/"), with or without a query. A trailing slash
    # the client sent stays.
    When I send a "GET" request to "${CTX:apiContext}"
    Then the response status code should be 200
    And the response header "X-Upath-Chain" should be "applied"
    And the JSON response field "path" should be "/v2"
    When I send a "GET" request to "${CTX:apiContext}?limit=10"
    Then the response status code should be 200
    And the JSON response field "path" should be "/v2"
    And the JSON response field "query" should be "limit=10"
    When I send a "GET" request to "${CTX:apiContext}/"
    Then the response status code should be 200
    And the JSON response field "path" should be "/v2/"
