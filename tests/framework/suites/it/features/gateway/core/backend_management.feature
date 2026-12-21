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

@backend-management @GWBE
Feature: Global backend management
  As a platform administrator managing gateway-wide Backends through the management API
  I want to create, read, update and delete Backends, and have the gateway refuse unsafe changes
  So that APIs reach shared backends by name without being edited or redeployed

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @GWBE-001
  Scenario: A Backend is created, read, listed, updated and deleted
    Given I generate a unique resource name from "ep-crud" and store it as "backendName"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                                       |
      | name                 | ${CTX:backendName}                                             |
      | metadata.labels      | {"team":"orders"}                                               |
      | spec.displayName     | Orders backend                                                  |
      | spec.basePath        | /v1                                                             |
      | spec.timeout         | {"connect":"2s"}                                                |
      | spec.endpoints       | [{"url":"http://testbench:3000","weight":80},{"url":"http://testbench:3000","weight":20}] |
    Then the response status code should be 201
    And the response header "Location" should match pattern "/backends/${CTX:backendName}$"
    And the JSON response field "status.id" should be "${CTX:backendName}"
    And the JSON response field "spec.basePath" should be "/v1"

    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 200
    And the JSON response field "metadata.labels.team" should be "orders"
    And the JSON response field "spec.timeout.connect" should be "2s"
    And the JSON response array field "spec.endpoints" should have 2 items
    And the JSON response field "spec.endpoints[0].weight" should be 80
    And the JSON response field "spec.endpoints[1].weight" should be 20

    When I send a "GET" request to the "gateway-controller" service at "/backends"
    Then the response status should be 200
    And the JSON response array "backends" should contain an item with "metadata.name" equal to "${CTX:backendName}"

    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                                       |
      | name                 | ${CTX:backendName}                                             |
      | metadata.labels      | {"team":"billing"}                                              |
      | spec.basePath        | /v2                                                             |
      | spec.endpoints       | [{"url":"http://testbench:3000","weight":50}]                   |
    Then the response status code should be 200
    And the JSON response field "spec.basePath" should be "/v2"
    And the JSON response field "metadata.labels.team" should be "billing"

    # The update replaced the endpoints rather than merging them.
    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 200
    And the JSON response array field "spec.endpoints" should have 1 item
    And the JSON response field "spec.endpoints[0].url" should be "http://testbench:3000"
    And the JSON response field "spec.endpoints[0].weight" should be 50

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200
    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 404

  @GWBE-002 @type:negative
  Scenario: An invalid Backend is rejected with the field at fault
    Given I generate a unique resource name from "ep-invalid" and store it as "backendName"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:gatewaySpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 400
    And the response body should contain "apiVersion"
    And the response body should contain "${CTX:backendSpecVersion}"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | Not_A_Valid_Name                          |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 400
    And the response body should contain "metadata.name"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"https://testbench:3443"},{"url":"http://testbench:3000"}] |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints"
    And the response body should contain "mixes https and http"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /v1/                                      |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 400
    And the response body should contain "spec.basePath"

    # The base path is put in front of the request path as it is, so it can't carry a query.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /v1?tenant=a                              |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 400
    And the response body should contain "spec.basePath"
    And the response body should contain "only path characters are allowed"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints"

    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 404

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /v1                                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201
    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 200

  @GWBE-003 @type:negative
  Scenario: A duplicate name is refused, and a Backend cannot be renamed
    Given I generate a unique resource name from "ep-dup" and store it as "backendName"
    And I generate a unique resource name from "ep-other" and store it as "otherName"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 409

    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:otherName}                          |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 400
    And the response body should contain "cannot be renamed"

    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /v2                                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 200
    And the JSON response field "spec.basePath" should be "/v2"

    When I update Backend "${CTX:otherName}" from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:otherName}                          |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 404

  @GWBE-004 @type:negative
  Scenario: Developers can read Backends, and only administrators can change them
    Given I generate a unique resource name from "ep-roles" and store it as "backendName"
    And I generate a unique resource name from "ep-roles-dev" and store it as "developerBackend"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201

    When I authenticate using basic auth as "developer"
    And I get the Backend "${CTX:backendName}"
    Then the response status code should be 200

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:developerBackend}                  |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 403

    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /v2                                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 403

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 403

    When I authenticate using basic auth as "admin"
    And I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:developerBackend}                  |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201

    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /v2                                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 200

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  @GWBE-005 @type:negative
  Scenario: A Backend a deployed API names as its fixed target cannot be deleted until the API is gone
    Given I generate a unique resource name from "ep-pinned" and store it as "backendName"
    And I generate a unique value from "backend-pinned-api" and store it as "apiName"
    And I generate a unique API context from "/backend-pinned" and store it as "apiContext"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /pinned                                   |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url | http://testbench:3000               |
      | spec.operations        | [{"method":"GET","path":"/items","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 200
    And the JSON response field "path" should be "/pinned/items"

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 409
    And the response body should contain "${CTX:apiName}"
    And the response body should contain "spec.operations[0].policies[0].params.targetUpstream"

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  @GWBE-006
  Scenario: An API's own upstream definition takes precedence over a Backend of the same name
    Given I generate a unique resource name from "ep-shadow" and store it as "backendName"
    And I generate a unique value from "backend-shadow-api" and store it as "apiName"
    And I generate a unique API context from "/backend-shadow" and store it as "apiContext"
    And I generate a unique value from "backend-control-api" and store it as "controlName"
    And I generate a unique API context from "/backend-control" and store it as "controlContext"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /shared                                   |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201
    # This API defines an upstream of the Backend's name, so targetUpstream resolves to it.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion}          |
      | name                     | ${CTX:apiName}                      |
      | spec.displayName         | ${CTX:apiName}                      |
      | spec.version             | v1.0                                |
      | spec.context             | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url   | http://testbench:3000               |
      | spec.upstreamDefinitions | [{"name":"${CTX:backendName}","basePath":"/own","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.operations          | [{"method":"GET","path":"/items","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |
    Then the response should be successful
    # The control API has no such definition, so the same targetUpstream reaches the Backend.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:controlName}                  |
      | spec.displayName       | ${CTX:controlName}                  |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:controlContext}/$version      |
      | spec.upstream.main.url | http://testbench:3000               |
      | spec.operations        | [{"method":"GET","path":"/items","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |
    Then the response should be successful
    And I send a "GET" request to "${CTX:controlContext}/v1.0/items" until status 200
    And the JSON response field "path" should be "/shared/items"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 200
    And the JSON response field "path" should be "/own/items"

    # Only the control API holds the Backend: the API whose own definition shadows it doesn't.
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 409
    And the response body should contain "${CTX:controlName}"
    And the response body should not contain "${CTX:apiName}"

    When I delete the API "${CTX:controlName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200
    When I send a "GET" request to "${CTX:apiContext}/v1.0/items"
    Then the response status code should be 200
    And the JSON response field "path" should be "/own/items"

  # The Backend's endpoints tell the revisions apart by the status they answer: testbench:3000
  # reflects the request with 200, and testbench:3002 answers /status/202 with 202. A status the
  # earlier revision can't give is one the new revision served, with the API left as it was.
  @GWBE-016
  Scenario Outline: A change to a Backend reaches the API that routes to it by <chosen by>, without changing the API
    Given I generate a unique resource name from "ep-update" and store it as "backendName"
    And I generate a unique value from "backend-update-api" and store it as "apiName"
    And I generate a unique API context from "/backend-update" and store it as "apiContext"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /before                           |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the response status code should be 201
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion       | ${CTX:gatewaySpecVersion}  |
      | name             | ${CTX:apiName}             |
      | spec.displayName | ${CTX:apiName}             |
      | spec.version     | v1.0                       |
      | spec.context     | ${CTX:apiContext}/$version |
      | spec.upstream    | <upstream>                 |
      | spec.operations  | <operations>               |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 200
    And the JSON response field "path" should be "/before/202"

    # New endpoints and a new base path: a new revision of the Backend.
    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /status                           |
      | spec.endpoints | [{"url":"http://testbench:3002"}] |
    Then the response status code should be 200
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 202

    # And back, to a base path the first revision didn't have.
    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /after                            |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the response status code should be 200
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 200
    And the JSON response field "path" should be "/after/202"

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

    Examples:
      | chosen by         | upstream                                 | operations |
      | upstream.main.ref | {"main":{"ref":"${CTX:backendName}"}}    | [{"method":"GET","path":"/202"}] |
      | targetUpstream    | {"main":{"url":"http://testbench:3000"}} | [{"method":"GET","path":"/202","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |

  # The API's main upstream reflects every request with 200. The Backend's endpoint answers
  # /status/202 with 202, so a 202 is a request the Backend's own endpoint served.
  @GWBE-017 @type:negative
  Scenario: A targetUpstream that names a Backend not created yet gets 503 until the Backend exists
    Given I generate a unique resource name from "ep-late" and store it as "backendName"
    And I generate a unique value from "backend-late-api" and store it as "apiName"
    And I generate a unique API context from "/backend-late" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url | http://testbench:3000               |
      | spec.operations        | [{"method":"GET","path":"/202","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |
    Then the response should be successful

    # The request fails closed: it never falls back to the API's main upstream. The reply is the
    # policy engine's own, whose body carries the same error ID as the x-error-id header.
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 503
    And the response header "x-error-id" should exist
    And I store the response header "x-error-id" as "errorId"
    And the JSON response field "error" should be "Service Unavailable"
    And the JSON response field "error_id" should be "${CTX:errorId}"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /status                           |
      | spec.endpoints | [{"url":"http://testbench:3002"}] |
    Then the response status code should be 201
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 202

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  @GWBE-008 @type:negative
  Scenario: A templated Backend is checked when saved, and an API that names it without a key gets 503
    Given I generate a unique resource name from "ep-env" and store it as "backendName"
    And I generate a unique value from "backend-templated-api" and store it as "apiName"
    And I generate a unique API context from "/backend-templated" and store it as "apiContext"
    And I generate a unique value from "backend-templated-policy-api" and store it as "policyApiName"
    And I generate a unique API context from "/backend-templated-policy" and store it as "policyApiContext"

    # A template that breaks a rule is refused with the field and the rule.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://{env}:3000"}]             |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints[0].url"
    And the response body should contain "first label"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://env-{env}.testbench:3000"},{"url":"http://testbench:3000"}] |
    Then the response status code should be 400
    And the response body should contain "only endpoint"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.basePath        | /tmpl                                     |
      | spec.endpoints       | [{"url":"http://env-{env}.testbench:3000"}] |
    Then the response status code should be 201
    And the JSON response field "spec.endpoints[0].url" should be "http://env-{env}.testbench:3000"

    # The template that a gateway with network access control refuses for its blocked domain
    # (GWBE-009) is saved here, where no such rule applies: only access control refuses it.
    Given I generate a unique resource name from "ep-open" and store it as "openName"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:openName}                               |
      | spec.endpoints       | [{"url":"http://api-{key}.blocked.example"}]  |
    Then the response status code should be 201
    When I delete the Backend "${CTX:openName}"
    Then the response status code should be 200

    # Only a custom policy can supply the key a templated Backend's host needs. An API whose own
    # upstream names it deploys with a warning, and its requests get the gateway's generic 503.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.ref | ${CTX:backendName}                  |
      | spec.operations        | [{"method":"GET","path":"/items"}]  |
    Then the response should be successful
    And the response should include a warning with code "BACKEND_TEMPLATED" for field "spec.upstream.main.ref"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503
    And the response body should contain "The request could not be processed."
    And the response header "x-error-id" should exist

    # dynamic-endpoint supplies no key either.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:policyApiName}                |
      | spec.displayName       | ${CTX:policyApiName}                |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:policyApiContext}/$version    |
      | spec.upstream.main.url | http://testbench:3000               |
      | spec.operations        | [{"method":"GET","path":"/items","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |
    Then the response should be successful
    And I send a "GET" request to "${CTX:policyApiContext}/v1.0/items" until status 503
    And the response body should contain "The request could not be processed."
    And the response header "x-error-id" should exist

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the API "${CTX:policyApiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  @GWBE-010 @type:negative
  Scenario: An API whose own upstream refers to a Backend is refused until the Backend exists, then routes to it and holds it
    Given I generate a unique resource name from "ep-main" and store it as "backendName"
    And I generate a unique value from "backend-main-api" and store it as "apiName"
    And I generate a unique API context from "/backend-main" and store it as "apiContext"

    # A ref that names neither an upstream definition nor a Backend is refused, as an unknown
    # upstream definition always was, and nothing is deployed.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.ref | ${CTX:backendName}                  |
      | spec.operations        | [{"method":"GET","path":"/items"}]  |
    Then the response status code should be 400
    And the response body should contain "spec.upstream.main.ref"
    And the response body should contain "no Backend named '${CTX:backendName}' exists"
    When I get the API "${CTX:apiName}"
    Then the response status code should be 404

    # A Backend without a base path receives the API-relative path as it is.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                 |
      | name                 | ${CTX:backendName}                       |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]         |
    Then the response status code should be 201
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.ref | ${CTX:backendName}                  |
      | spec.operations        | [{"method":"GET","path":"/items"}]  |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 200
    And the JSON response field "path" should be "/items"
    When I get the API "${CTX:apiName}"
    Then the response status code should be 200

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 409
    And the response body should contain "${CTX:apiName}"
    And the response body should contain "spec.upstream.main.ref"
    When I send a "GET" request to "${CTX:apiContext}/v1.0/items"
    Then the response status code should be 200

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  # The sandbox Backend's endpoint answers /status/202 with 202, and the main upstream reflects
  # every request with 200, so the status says which of the two served the request.
  @GWBE-015 @type:negative
  Scenario: An API's sandbox upstream refers to a Backend, which serves only sandbox requests and is held by the API
    Given I generate a unique resource name from "ep-sandbox" and store it as "backendName"
    And I generate a unique value from "backend-sandbox-api" and store it as "apiName"
    And I generate a unique API context from "/backend-sandbox" and store it as "apiContext"
    And I generate a unique resource name from "backend-sandbox" and store it as "sandboxLabel"

    # A sandbox ref that names no Backend is refused like a main one, and nothing is deployed.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion                | ${CTX:gatewaySpecVersion}          |
      | name                      | ${CTX:apiName}                      |
      | spec.displayName          | ${CTX:apiName}                      |
      | spec.version              | v1.0                                |
      | spec.context              | ${CTX:apiContext}/$version          |
      | spec.vhosts.sandbox       | ${CTX:sandboxLabel}.example         |
      | spec.upstream.main.url    | http://testbench:3000               |
      | spec.upstream.sandbox.ref | ${CTX:backendName}                  |
      | spec.operations           | [{"method":"GET","path":"/202"}]    |
    Then the response status code should be 400
    And the response body should contain "spec.upstream.sandbox.ref"
    And the response body should contain "no Backend named '${CTX:backendName}' exists"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /status                           |
      | spec.endpoints | [{"url":"http://testbench:3002"}] |
    Then the response status code should be 201
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion                | ${CTX:gatewaySpecVersion}          |
      | name                      | ${CTX:apiName}                      |
      | spec.displayName          | ${CTX:apiName}                      |
      | spec.version              | v1.0                                |
      | spec.context              | ${CTX:apiContext}/$version          |
      | spec.vhosts.sandbox       | ${CTX:sandboxLabel}.example         |
      | spec.upstream.main.url    | http://testbench:3000               |
      | spec.upstream.sandbox.ref | ${CTX:backendName}                  |
      | spec.operations           | [{"method":"GET","path":"/202"}]    |
    Then the response should be successful

    # Production requests keep the main upstream.
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 200
    And the JSON response field "path" should be "/202"
    # Sandbox requests reach the Backend.
    When I set request host to "${CTX:sandboxLabel}.example"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/202" until status 202
    And I reset the request

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 409
    And the response body should contain "${CTX:apiName}"
    And the response body should contain "spec.upstream.sandbox.ref"

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  # The API's context with nothing after it is a request for the Backend's root. With no base path
  # to put in front of it, the Backend receives /, and the query string the client sent.
  @GWBE-012
  Scenario Outline: A root request keeps its query string on its way to a Backend with no base path, chosen by <chosen by>
    Given I generate a unique resource name from "ep-root" and store it as "backendName"
    And I generate a unique value from "backend-root-api" and store it as "apiName"
    And I generate a unique API context from "/backend-root" and store it as "apiContext"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the response status code should be 201
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion       | ${CTX:gatewaySpecVersion} |
      | name             | ${CTX:apiName}            |
      | spec.displayName | ${CTX:apiName}            |
      | spec.version     | v1.0                      |
      | spec.context     | ${CTX:apiContext}         |
      | spec.upstream    | <upstream>                |
      | spec.operations  | <operations>              |
    Then the response should be successful

    When I send a "GET" request to "${CTX:apiContext}?limit=10" until status 200
    Then the JSON response field "path" should be "/"
    And the JSON response field "query" should be "limit=10"

    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

    Examples:
      | chosen by         | upstream                                         | operations |
      | upstream.main.ref | {"main":{"ref":"${CTX:backendName}"}}            | [{"method":"GET","path":"/"}] |
      | targetUpstream    | {"main":{"url":"http://testbench:3000/default"}} | [{"method":"GET","path":"/","policies":[{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}"}}]}] |
