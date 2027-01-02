# Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

# The router's JSON access log has the time each request spent in policies, per step. Its block turns
# the JSON format on. A time is a whole number of microseconds.
@PTIME @router-access-log-policy-time
Feature: Router access log shows the time spent in policies
  As a gateway operator
  I want each access log line to show how long the policies took
  So that I can tell a slow policy from a slow backend

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @PTIME-001
  Scenario: Policies that read the body are timed in the body steps
    Given I generate a unique value from "ptime-body-api" and store it as "apiName"
    And I generate a unique API context from "/ptime-body" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"POST","path":"/anything","policies":[{"name":"word-count-guardrail","version":"v1","params":{"request":{"min":1,"max":5,"jsonPath":""},"response":{"enabled":true,"min":1,"max":2,"jsonPath":"$.path"}}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "POST" request to "${CTX:apiContext}/anything" until status 200 with body:
      """
      two words
      """
    And I send a "POST" request to "${CTX:apiContext}/anything" with body:
      """
      two words
      """
    Then the response status code should be 200
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything" with:
      | number in "polReqHUs"  |
      | number in "polReqBUs"  |
      | number in "polRespHUs" |
      | number in "polRespBUs" |
      | number in "upSvcT"     |

  @PTIME-002
  Scenario: Policies that only work on headers leave the body steps empty
    Given I generate a unique value from "ptime-header-api" and store it as "apiName"
    And I generate a unique API context from "/ptime-header" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/anything","policies":[{"name":"set-headers","version":"v1","params":{"request":{"headers":[{"name":"X-Ptime","value":"1"}]},"response":{"headers":[{"name":"X-Ptime","value":"1"}]}}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "GET" request to "${CTX:apiContext}/anything" until status 200
    And I send a "GET" request to "${CTX:apiContext}/anything"
    Then the response status code should be 200
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything" with:
      | number in "polReqHUs"  |
      | "polReqBUs":null       |
      | number in "polRespHUs" |
      | "polRespBUs":null      |

  @PTIME-003 @type:negative
  Scenario: A refused request has no response steps
    Given I generate a unique value from "ptime-refuse-api" and store it as "apiName"
    And I generate a unique API context from "/ptime-refuse" and store it as "apiContext"
    And I generate a unique value from "ptime-key" and store it as "keyName"
    And I generate a unique value from "ptime-secret-api-key-0123456789" and store it as "keyValue"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/anything","policies":[{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "POST" request to the "gateway-controller" service at "/rest-apis/${CTX:apiName}/api-keys" with body:
      """
      {
        "name": "${CTX:keyName}",
        "apiKey": "${CTX:keyValue}"
      }
      """
    Then the response status should be 201
    # With its key the operation works, so the refusal below is for the missing key.
    When I clear all headers
    And I set header "X-API-Key" to "${CTX:keyValue}"
    And I send a "GET" request to "${CTX:apiContext}/anything" until status 200
    # Its own path, because the line of the request before can still arrive after this one is sent.
    When I clear all headers
    And I send a "GET" request to "${CTX:apiContext}/anything?key=none"
    Then the response status code should be 401
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything?key=none" with:
      | number in "polReqHUs" |
      | "polReqBUs":null      |
      | "polRespHUs":null     |
      | "polRespBUs":null     |
      | "upSvcT":null         |

  @PTIME-004 @type:negative
  Scenario: A request that no API serves has no policy time
    Given I generate a unique API context from "/ptime-unknown" and store it as "apiContext"
    When I send a "GET" request to "${CTX:apiContext}/anything"
    Then the response status code should be 404
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything" with:
      | "respCd":404      |
      | "polReqHUs":null  |
      | "polReqBUs":null  |
      | "polRespHUs":null |
      | "polRespBUs":null |
