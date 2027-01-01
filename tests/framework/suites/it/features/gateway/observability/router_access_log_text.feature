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

# The default access log is text. The label is the last value of the line; every value before it
# stays where it was.
@RLOG @router-access-log
Feature: Router text access log names who returned a response
  As a gateway operator on the default access log format
  I want the policy that rejected a response to be named on its line
  So that I do not mistake the rejection for the backend's error

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @RLOG-009
  Scenario: The default text line names the response guardrail beside Envoy's own values
    Given I generate a unique value from "rlog-text-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-text" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/json","policies":[{"name":"word-count-guardrail","version":"v1","params":{"response":{"enabled":true,"min":1,"max":2,"jsonPath":"$.slideshow.title"}}}]},{"method":"GET","path":"/anything","policies":[{"name":"word-count-guardrail","version":"v1","params":{"response":{"enabled":true,"min":1,"max":2,"jsonPath":"$.path"}}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "GET" request to "${CTX:apiContext}/anything" until status 200
    Then the "gateway-runtime" service log event containing "GET ${CTX:apiContext}/anything HTTP/1.1" should contain " /anything HTTP/1.1 200 - via_upstream - "
    And the "gateway-runtime" service log event containing "GET ${CTX:apiContext}/anything HTTP/1.1" should not contain "policy_response"
    # Envoy's own reason stays where it was, and the policy's name is added to the same line.
    When I send a "GET" request to "${CTX:apiContext}/json" until status 422
    Then the "gateway-runtime" service log event containing "GET ${CTX:apiContext}/json HTTP/1.1" should contain " /json HTTP/1.1 422 - via_upstream - "
    And the "gateway-runtime" service log event containing "GET ${CTX:apiContext}/json HTTP/1.1" should contain " policy_response{word-count-guardrail}"
