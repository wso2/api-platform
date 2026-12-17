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

# The traffic log line of a request is found by its API's context and read since the latest
# request, so each scenario sends one request and then reads that request's line. The block's
# overlay turns the traffic log on. The testbench /data endpoint answers the rewritten requests.
@TLOG @traffic-log-client-fields
Feature: Traffic log client fields
  As a gateway operator
  I want the traffic log to keep the request id and path the client sent
  So that a log line matches the client's own request even when policies change them

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @TLOG-001
  Scenario: A rewritten path and a removed request id keep the client's id and path in the traffic log
    Given I generate a unique value from "tlog-rewrite" and store it as "api"
    And I generate a unique API context from "/tlog-rewrite" and store it as "ctx"
    And I generate a unique value from "tlog-id" and store it as "rid"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:api}                        |
      | spec.displayName       | TLOG-Rewrite                      |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:ctx}                        |
      | spec.upstream.main.url | http://testbench:3000             |
      | spec.policies          | [{"name":"remove-headers","version":"v1","params":{"request":{"headers":[{"name":"x-request-id"}]}}}] |
      | spec.operations        | [{"method":"GET","path":"/items","policies":[{"name":"request-rewrite","version":"v1","params":{"pathRewrite":{"type":"ReplaceFullPath","replaceFullPath":"/data"}}}]}] |
    Then the response should be successful
    When I clear all headers
    And I set header "x-request-id" to "${CTX:rid}"
    And I send a "GET" request to "${CTX:ctx}/items" until status 200
    Then the "gateway-runtime" access log since the latest request should show a line for API context "${CTX:ctx}" with:
      | "correlationId":"${CTX:rid}"      |
      | "path":"${CTX:ctx}/items"         |

  @TLOG-002
  Scenario: A request without an id still has a correlation id in the traffic log
    Given I generate a unique value from "tlog-noid" and store it as "api"
    And I generate a unique API context from "/tlog-noid" and store it as "ctx"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:api}                        |
      | spec.displayName       | TLOG-NoId                         |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:ctx}                        |
      | spec.upstream.main.url | http://testbench:3000             |
      | spec.policies          | [{"name":"remove-headers","version":"v1","params":{"request":{"headers":[{"name":"x-request-id"}]}}}] |
      | spec.operations        | [{"method":"GET","path":"/items","policies":[{"name":"request-rewrite","version":"v1","params":{"pathRewrite":{"type":"ReplaceFullPath","replaceFullPath":"/data"}}}]}] |
    Then the response should be successful
    When I clear all headers
    And I send a "GET" request to "${CTX:ctx}/items" until status 200
    Then the "gateway-runtime" access log since the latest request should show a line for API context "${CTX:ctx}" with:
      | "correlationId":"                 |
      | "path":"${CTX:ctx}/items"         |

  @TLOG-003
  Scenario: An API with no rewrite keeps the path as sent in the traffic log
    Given I generate a unique value from "tlog-plain" and store it as "api"
    And I generate a unique API context from "/tlog-plain" and store it as "ctx"
    And I generate a unique value from "tlog-id" and store it as "rid"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:api}                        |
      | spec.displayName       | TLOG-Plain                        |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:ctx}                        |
      | spec.upstream.main.url | http://testbench:3000             |
      | spec.operations        | [{"method":"GET","path":"/data"}] |
    Then the response should be successful
    When I clear all headers
    And I set header "x-request-id" to "${CTX:rid}"
    And I send a "GET" request to "${CTX:ctx}/data" until status 200
    Then the "gateway-runtime" access log since the latest request should show a line for API context "${CTX:ctx}" with:
      | "correlationId":"${CTX:rid}"      |
      | "path":"${CTX:ctx}/data"          |

  @TLOG-004
  Scenario: The query string is left out of the client path in the traffic log
    Given I generate a unique value from "tlog-query" and store it as "api"
    And I generate a unique API context from "/tlog-query" and store it as "ctx"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:api}                        |
      | spec.displayName       | TLOG-Query                        |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:ctx}                        |
      | spec.upstream.main.url | http://testbench:3000             |
      | spec.operations        | [{"method":"GET","path":"/items","policies":[{"name":"request-rewrite","version":"v1","params":{"pathRewrite":{"type":"ReplaceFullPath","replaceFullPath":"/data"}}}]}] |
    Then the response should be successful
    When I clear all headers
    And I send a "GET" request to "${CTX:ctx}/items?token=dummy-secret&a=1" until status 200
    Then the "gateway-runtime" access log since the latest request should show a line for API context "${CTX:ctx}" with:
      | "path":"${CTX:ctx}/items"         |

  @TLOG-005
  Scenario: A request no API owns still reports the path sent in the traffic log
    Given I generate a unique value from "tlog-ctrl" and store it as "api"
    And I generate a unique API context from "/tlog-ctrl" and store it as "ownedCtx"
    And I generate a unique API context from "/tlog-none" and store it as "ctx"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:api}                        |
      | spec.displayName       | TLOG-Control                      |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:ownedCtx}                   |
      | spec.upstream.main.url | http://testbench:3000             |
      | spec.operations        | [{"method":"GET","path":"/data"}] |
    Then the response should be successful
    When I clear all headers
    And I send a "GET" request to "${CTX:ownedCtx}/data" until status 200
    And I send a "GET" request to "${CTX:ctx}/missing?token=dummy-secret" until status 404
    Then the "gateway-runtime" log since the latest request should contain "\"method\":\"GET\",\"path\":\"${CTX:ctx}/missing\""

  @TLOG-006
  Scenario: A client-supplied original path header does not change the path in the traffic log
    Given I generate a unique value from "tlog-ctrl" and store it as "api"
    And I generate a unique API context from "/tlog-ctrl" and store it as "ownedCtx"
    And I generate a unique API context from "/tlog-forged" and store it as "ctx"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:api}                        |
      | spec.displayName       | TLOG-Control                      |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:ownedCtx}                   |
      | spec.upstream.main.url | http://testbench:3000             |
      | spec.operations        | [{"method":"GET","path":"/data"}] |
    Then the response should be successful
    When I clear all headers
    And I send a "GET" request to "${CTX:ownedCtx}/data" until status 200
    And I set header "x-envoy-original-path" to "/forged/path"
    And I send a "GET" request to "${CTX:ctx}/missing" until status 404
    Then the "gateway-runtime" log since the latest request should contain "\"method\":\"GET\",\"path\":\"${CTX:ctx}/missing\""
