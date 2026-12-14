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

@GWAUD @audit
Feature: Audit records of management API changes
  As a gateway operator
  I want every change made through the management API recorded
  So that I can tell who changed what, when, and whether it was applied

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"
    And I generate a unique value from "audit-api" and store it as "apiName"
    And I generate a unique API version from "audit" and store it as "apiVersion"
    And I generate a unique API context from "/audit" and store it as "apiContext"
    And I generate a unique value from "audit-correlation" and store it as "correlationId"
    And I set header "X-Correlation-ID" to "${CTX:correlationId}"

  @GWAUD-001
  Scenario: Every change is recorded in every output
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}           |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | ${CTX:apiVersion}                   |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url | http://testbench:3000/api/v2        |
      | spec.operations        | [{"method":"GET","path":"/health"}] |
    Then the response should be successful
    When I update API "${CTX:apiName}" from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                           |
      | name                   | ${CTX:apiName}                                                      |
      | spec.displayName       | ${CTX:apiName}                                                      |
      | spec.version           | ${CTX:apiVersion}                                                   |
      | spec.context           | ${CTX:apiContext}/$version                                          |
      | spec.upstream.main.url | http://testbench:3000/api/v2                                        |
      | spec.operations        | [{"method":"GET","path":"/health"},{"method":"GET","path":"/test"}] |
    Then the response should be successful
    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    And the gateway-controller log should have exactly these audit records for "${CTX:apiName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
    And the gateway audit file should have exactly these audit records for "${CTX:apiName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
    And the gateway audit receiver should have exactly these audit records for "${CTX:apiName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | rest_api     | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | rest_api     | succeeded | admin       | ${CTX:correlationId} |

  @GWAUD-002
  Scenario: Reads and rejected requests are not recorded
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}           |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | ${CTX:apiVersion}                   |
      | spec.context           | ${CTX:apiContext}/$version          |
      | spec.upstream.main.url | http://testbench:3000/api/v2        |
      | spec.operations        | [{"method":"GET","path":"/health"}] |
    Then the response should be successful
    When I send a "GET" request to the "gateway-controller" service at "/rest-apis/${CTX:apiName}"
    Then the response status should be 200
    When I send a "PUT" request to the "gateway-controller" service at "/rest-apis/${CTX:apiName}" with body:
      """
      {"kind":"RestApi"}
      """
    Then the response status should be 400
    When I delete the API "${CTX:apiName}"
    Then the response should be successful
    When I send a "DELETE" request to the "gateway-controller" service at "/rest-apis/${CTX:apiName}"
    Then the response status should be 404
    And the gateway-controller log should have exactly these audit records for "${CTX:apiName}":
      | action | outcome   |
      | CREATE | succeeded |
      | DELETE | succeeded |
    And the gateway audit file should have exactly these audit records for "${CTX:apiName}":
      | action | outcome   |
      | CREATE | succeeded |
      | DELETE | succeeded |
    And the gateway audit receiver should have exactly these audit records for "${CTX:apiName}":
      | action | outcome   |
      | CREATE | succeeded |
      | DELETE | succeeded |

  @GWAUD-004
  Scenario: Budget changes are recorded in every output
    Given I generate a unique resource name from "audit-budget" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion   | ${CTX:budgetSpecVersion} |
      | name         | ${CTX:budgetName}        |
      | amount       | "500.00"                 |
      | period       | month                    |
      | action       | block                    |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the response status code should be 201
    When I update Budget "${CTX:budgetName}" from "resources/templates/budget.yaml" with values:
      | apiVersion   | ${CTX:budgetSpecVersion} |
      | name         | ${CTX:budgetName}        |
      | amount       | "650.00"                 |
      | period       | month                    |
      | action       | block                    |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the response status code should be 200
    When I delete the Budget "${CTX:budgetName}"
    Then the response should be successful
    And the gateway-controller log should have exactly these audit records for "${CTX:budgetName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | budget       | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | budget       | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | budget       | succeeded | admin       | ${CTX:correlationId} |
    And the gateway audit file should have exactly these audit records for "${CTX:budgetName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | budget       | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | budget       | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | budget       | succeeded | admin       | ${CTX:correlationId} |
    And the gateway audit receiver should have exactly these audit records for "${CTX:budgetName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | budget       | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | budget       | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | budget       | succeeded | admin       | ${CTX:correlationId} |

  @GWAUD-005
  Scenario: Backend changes are recorded in every output
    Given I generate a unique resource name from "audit-backend" and store it as "backendName"
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the response status code should be 201
    When I update Backend "${CTX:backendName}" from "resources/templates/backend.yaml" with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /v2                               |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the response status code should be 200
    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200
    And the gateway-controller log should have exactly these audit records for "${CTX:backendName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | backend      | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | backend      | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | backend      | succeeded | admin       | ${CTX:correlationId} |
    And the gateway audit file should have exactly these audit records for "${CTX:backendName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | backend      | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | backend      | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | backend      | succeeded | admin       | ${CTX:correlationId} |
    And the gateway audit receiver should have exactly these audit records for "${CTX:backendName}":
      | action | resourceType | outcome   | performedBy | correlationId        |
      | CREATE | backend      | succeeded | admin       | ${CTX:correlationId} |
      | UPDATE | backend      | succeeded | admin       | ${CTX:correlationId} |
      | DELETE | backend      | succeeded | admin       | ${CTX:correlationId} |
