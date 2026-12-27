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

# The router's JSON access log says who decided each response. Its block turns the JSON format on;
# router_access_log_text.feature covers the default text format.
@RLOG @router-access-log
Feature: Router access log names who returned a response
  As a gateway operator
  I want each access log line to say whether a policy, the gateway, the router or the backend decided the response
  So that I look for the cause of an error in the right place

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @RLOG-001
  Scenario: A policy that refuses a request is named
    Given I generate a unique value from "rlog-refuse-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-refuse" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/secured","policies":[{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "GET" request to "${CTX:apiContext}/secured" until status 401
    And I send a "GET" request to "${CTX:apiContext}/secured"
    Then the response status code should be 401
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/secured" with:
      | "respCdDtl":""                          |
      | "gwDtl":"policy_response{api-key-auth}" |
      | "plcy":"api-key-auth"                   |
      | "plcyPhase":"request_headers"           |
      | "origRespCd":null                       |
      | "upHost":null                           |

  @RLOG-002
  Scenario: A response guardrail is named instead of the backend whose response it rejected
    Given I generate a unique value from "rlog-guardrail-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-guardrail" and store it as "apiContext"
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
    And I send a "GET" request to "${CTX:apiContext}/anything"
    Then the response status code should be 200
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything" with:
      | "respCdDtl":"via_upstream" |
      | "gwDtl":null               |
      | "plcy":null                |
      | "plcyPhase":null           |
      | "origRespCd":null          |
    When I send a "GET" request to "${CTX:apiContext}/json" until status 422
    And I send a "GET" request to "${CTX:apiContext}/json"
    Then the response status code should be 422
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/json" with:
      | "respCd":422                                    |
      | "respCdDtl":"via_upstream"                      |
      | "gwDtl":"policy_response{word-count-guardrail}" |
      | "plcy":"word-count-guardrail"                   |
      | "plcyPhase":"response_body"                     |
      | "origRespCd":200                                |
      | not "upHost":null                               |
      | "replyOwner":null                               |

  @RLOG-003
  Scenario: A policy that answers a request itself is named
    Given I generate a unique value from "rlog-answer-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-answer" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/mock","policies":[{"name":"respond","version":"v1","params":{"statusCode":200,"body":"OK"}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "GET" request to "${CTX:apiContext}/mock" until status 200
    And I send a "GET" request to "${CTX:apiContext}/mock"
    Then the response status code should be 200
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/mock" with:
      | "respCdDtl":""                     |
      | "gwDtl":"policy_response{respond}" |
      | "plcy":"respond"                   |
      | "origRespCd":null                  |
      | "upHost":null                      |

  @RLOG-004
  Scenario Outline: A policy that sets the status of a failed backend response is named beside the backend's status
    Given I generate a unique value from "rlog-override-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-override" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/status/{code}","policies":[{"name":"interceptor-service","version":"v1","params":{"endpoint":"http://testbench:3003/scripted/${CTX:apiName}","response":{"includeRequestHeaders":true}}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    # A 200 comes only from the backend. The gateway answers a 500 itself until the API's policies arrive.
    When I send a "GET" request to "${CTX:apiContext}/status/200" until status 200
    And I send a "GET" request to "${CTX:apiContext}/status/500"
    Then the response status code should be 500
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/status/500" with:
      | "respCdDtl":"via_upstream" |
      | "gwDtl":null               |
      | "plcy":null                |
      | "plcyPhase":null           |
      | "origRespCd":null          |
    # Its own path, because the line of the request before can still arrive after this one is sent.
    When I set header "X-Testbench-Interceptor-Response-Reply" to "<reply>"
    And I send a "GET" request to "${CTX:apiContext}/status/500?reply=<status>"
    Then the response status code should be <status>
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/status/500?reply=<status>" with:
      | "respCd":<status>                              |
      | "respCdDtl":"via_upstream"                     |
      | "gwDtl":"policy_response{interceptor-service}" |
      | "plcy":"interceptor-service"                   |
      | "origRespCd":500                               |

    # Each reply is base64 of {"responseCode":<status>}.
    Examples:
      | status | reply                        |
      | 503    | eyJyZXNwb25zZUNvZGUiOjUwM30= |
      | 500    | eyJyZXNwb25zZUNvZGUiOjUwMH0= |
      | 200    | eyJyZXNwb25zZUNvZGUiOjIwMH0= |

  @RLOG-005
  Scenario: A guardrail that cuts a streamed response is named although the client got a 200
    Given I generate a unique value from "rlog-stream-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-stream" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3008/openai/v1 |
      | spec.operations        | [{"method":"POST","path":"/chat/completions","policies":[{"name":"word-count-guardrail","version":"v1","params":{"response":{"enabled":true,"min":0,"max":2}}}]}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I set header "Content-Type" to "application/json"
    When I send a "POST" request to "${CTX:apiContext}/chat/completions" until status 200 with body:
      """
      {"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}
      """
    And I send a "POST" request to "${CTX:apiContext}/chat/completions" with body:
      """
      {"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}
      """
    Then the response status code should be 200
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/chat/completions" with:
      | "respCd":200                                           |
      | "respCdDtl":"via_upstream"                             |
      | "gwDtl":"policy_response{word-count-guardrail\|fault}" |
      | "plcy":"word-count-guardrail"                          |
      | "plcyPhase":"response_body_stream"                     |
      | "origRespCd":200                                       |

  @RLOG-006
  Scenario: A request the gateway itself refuses carries the gateway's reason and no policy
    Given I generate a unique value from "rlog-engine-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-engine" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"POST","path":"/anything","policies":[{"name":"word-count-guardrail","version":"v1","params":{"request":{"min":1,"max":5,"jsonPath":""}}}]}] |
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
      | "respCdDtl":"via_upstream" |
      | "gwDtl":null               |
      | "plcy":null                |
      | "plcyPhase":null           |
      | "origRespCd":null          |
    # Its own path, because the line of the request before can still arrive after this one is sent.
    When I set header "Content-Encoding" to "gzip"
    And I send a "POST" request to "${CTX:apiContext}/anything?encoded=gzip" with body:
      """
      not gzip
      """
    Then the response status code should be 400
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything?encoded=gzip" with:
      | "respCdDtl":""                                |
      | "gwDtl":"gateway_error{unsupported_encoding}" |
      | "plcy":null                                   |
      | "plcyPhase":null                              |
      | "origRespCd":null                             |

  @RLOG-007
  Scenario: A failure to reach the backend stays the router's
    Given I generate a unique value from "rlog-unreachable-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-unreachable" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}             |
      | name                   | ${CTX:apiName}                        |
      | spec.displayName       | ${CTX:apiName}                        |
      | spec.version           | v1.0                                  |
      | spec.context           | ${CTX:apiContext}                     |
      | spec.upstream.main.url | http://testbench:1                    |
      | spec.operations        | [{"method":"GET","path":"/anything"}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "GET" request to "${CTX:apiContext}/anything" until status 503
    And I send a "GET" request to "${CTX:apiContext}/anything"
    Then the response status code should be 503
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/anything" with:
      | "respCdDtl":"upstream_reset_before_response_started{ |
      | "gwDtl":null                                         |
      | "replyOwner":"envoy.filters.http.router"             |
      | "plcy":null                                          |
      | "plcyPhase":null                                     |
      | "origRespCd":null                                    |

  @RLOG-008
  Scenario Outline: A fault policy that reshapes a rejection does not hide the policy that rejected
    Given I generate a unique value from "rlog-formatter-api" and store it as "apiName"
    And I generate a unique API context from "/rlog-formatter" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion} |
      | name                   | ${CTX:apiName}            |
      | spec.displayName       | ${CTX:apiName}            |
      | spec.version           | v1.0                      |
      | spec.context           | ${CTX:apiContext}         |
      | spec.upstream.main.url | http://testbench:3002     |
      | spec.operations        | [{"method":"GET","path":"/json","policies":[{"name":"word-count-guardrail","version":"v1","params":{"response":{"enabled":true,"min":1,"max":2,"jsonPath":"$.slideshow.title"}}}]}] |
      | spec.faultPolicies     | [{"name":"error-response-formatter","version":"v1","params":{"preset":"canonical","statusCode":<status>}}] |
    Then the response should be successful
    And the resource creation response should indicate successful deployment
    When I send a "GET" request to "${CTX:apiContext}/json" until status <status>
    And I send a "GET" request to "${CTX:apiContext}/json"
    Then the response status code should be <status>
    And the "gateway-runtime" access log since the latest request should show a line for "${CTX:apiContext}/json" with:
      | "respCd":<status>                     |
      | "respCdDtl":"via_upstream"            |
      | "gwDtl":"policy_response{<labelled>}" |
      | "plcy":"word-count-guardrail"         |
      | "origRespCd":200                      |

    # The status hides the rejection only in the second case, so only that one is marked.
    Examples:
      | status | labelled                    |
      | 400    | word-count-guardrail        |
      | 200    | word-count-guardrail\|fault |
