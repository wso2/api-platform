# --------------------------------------------------------------------
# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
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
# --------------------------------------------------------------------

@backend-management @GWBE
Feature: Network access control for templated Backends
  As a platform administrator who restricts where the gateway may connect
  I want a templated Backend held to the same rules as any upstream
  So that a key a request carries can never reach a refused host or address

  # The block refuses private networks, hosts under blocked.example and the host
  # env-admin.testbench (overlays/backend-access-control.toml).
  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @GWBE-009 @type:negative
  Scenario: A templated Backend is refused by host when saved and by address when a request resolves it
    Given I generate a unique resource name from "ep-blocked" and store it as "blockedName"
    And I generate a unique resource name from "ep-private" and store it as "backendName"
    And I generate a unique resource name from "ep-fixed" and store it as "fixedName"
    And I generate a unique value from "backend-private-api" and store it as "apiName"
    And I generate a unique API context from "/backend-private" and store it as "apiContext"

    # The template's fixed domain is denied by name.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:blockedName}                           |
      | spec.endpoints       | [{"url":"http://api-{key}.blocked.example"}]  |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints[0].url"

    # The template itself is permitted; the hosts it expands to resolve to private addresses.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:backendName}                           |
      | spec.endpoints       | [{"url":"http://env-{key}.testbench:3000"}]   |
    Then the response status code should be 201

    # The API's own upstream is never used: every request goes to the templated Backend. Its name
    # doesn't resolve, so access control leaves it to the router.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url | http://unused.invalid:3000          |
      | spec.policies          | [{"name":"dynamic-endpoint","version":"v1","params":{"targetUpstream":"${CTX:backendName}","backendKeyExpression":"request.Headers['env'][0]"}}] |
      | spec.operations        | [{"method":"GET","path":"/items"}]  |
    Then the response should be successful

    # env-dev.testbench resolves, but only to a private address (GWBE-009's control in
    # backend_management.feature reaches it with the same request where private networks are
    # allowed): as a fixed endpoint, which the gateway resolves when it is saved, it is refused.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:fixedName}                             |
      | spec.endpoints       | [{"url":"http://env-dev.testbench:3000"}]     |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints[0].url"

    # The template is permitted, but the key "admin" expands it to a host denied by name: the
    # policy engine routes the request to the Backend, expands the key and refuses the host before
    # any DNS lookup, with its generic 503, which carries the engine's error id.
    When I set header "env" to "admin"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503 and the response body contains "The request could not be processed." with body:
      """
      """
    Then the response body should contain "error_id"
    And the response header "x-error-id" should exist

    # The key "missing" expands it to a permitted name that doesn't resolve. The router answers
    # with its own DNS failure, the answer only the templated Backend's cluster gives: a request
    # the policy left on the API's own upstream would get "no healthy upstream" from it instead.
    # A failed lookup drops no address, so the router's count of addresses its DNS cache dropped
    # is still unused; usedonly lists a counter only once it has counted something.
    When I set header "env" to "missing"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503 and the response body contains "DNS resolution failure" with body:
      """
      """
    When I send a "GET" request to the "envoy-admin" service at "/stats?filter=dns_address_filter_out&usedonly"
    Then the response status code should be 200
    And the response body should not contain "dns_address_filter_out"

    # The key "dev" expands it to env-dev.testbench, a permitted name whose only address is
    # private. The router resolves it and its DNS cache drops that address, so the request never
    # reaches the testbench: the same DNS failure as above, but now the router has counted a
    # dropped address.
    When I set header "env" to "dev"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503 and the response body contains "DNS resolution failure" with body:
      """
      """
    Then the response body should not contain "env-dev.testbench"
    And the response body should not contain "The request could not be processed."
    When I send a "GET" request to the "envoy-admin" service at "/stats?filter=dns_address_filter_out&usedonly"
    Then the response status code should be 200
    And the response body should contain "dns_address_filter_out: "

    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200

  @GWBE-011 @type:negative
  Scenario: A templated Backend chosen by backendExpression gets the policy's answer for a key whose host is refused
    Given I generate a unique resource name from "ep-chosen" and store it as "backendName"
    And I generate a unique value from "backend-chosen-api" and store it as "apiName"
    And I generate a unique API context from "/backend-chosen" and store it as "apiContext"

    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:backendName}                           |
      | spec.endpoints       | [{"url":"http://env-{key}.testbench:3000"}]   |
    Then the response status code should be 201

    # backendExpression chooses the Backend, so the policy checks the host each key expands to
    # before it names the Backend, as the policy engine would check it.
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}          |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url | http://unused.invalid:3000          |
      | spec.policies          | [{"name":"dynamic-endpoint","version":"v1","params":{"backendExpression":"request.Headers['x-backend'][0]","availableBackends":["${CTX:backendName}"],"backendKeyExpression":"request.Headers['env'][0]"}}] |
      | spec.operations        | [{"method":"GET","path":"/items"}]  |
    Then the response should be successful

    # Control: the key "missing" expands to a permitted name that doesn't resolve, so the policy
    # names the Backend and the router answers with its own DNS failure.
    When I set header "x-backend" to "${CTX:backendName}"
    And I set header "env" to "missing"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503 and the response body contains "DNS resolution failure" with body:
      """
      """

    # The key "admin" expands to env-admin.testbench, which access control denies by name. The
    # policy refuses it with its own answer, the one an unknown Backend gets: no error id.
    When I set header "env" to "admin"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503 and the response body contains "The request could not be processed." with body:
      """
      """
    Then the response body should not contain "error_id"
    And the response header "x-error-id" should not exist

    # A Backend name the API doesn't allow gets exactly the same answer.
    When I set header "x-backend" to "${CTX:backendName}-other"
    And I send a "GET" request to "${CTX:apiContext}/v1.0/items" until status 503 and the response body contains "The request could not be processed." with body:
      """
      """
    Then the response body should not contain "error_id"
    And the response header "x-error-id" should not exist

    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200
