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
# KIND, either express or implied. See the License for the
# specific language governing permissions and limitations
# under the License.
# --------------------------------------------------------------------

# The block's gateway lists agent-manager/project-uid, agent-manager/agent-uid and trace-tag in
# tracing.span_annotations (gateway-tracing.toml).
@TRACE @span-annotations
Feature: API annotations on the policy engine span
  As a platform that deploys APIs to the gateway
  I want the annotations I list copied onto the policy engine's request span
  So that a trace names my own resources without a lookup

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @TRACE-001
  Scenario: The listed annotations of a deployed API are on its policy engine span
    Given I generate a unique resource name from "span-ann-api" and store it as "apiName"
    And I generate a unique value from "Span-Ann-Api" and store it as "apiDisplayName"
    And I generate a unique API version from "span-ann-api" and store it as "apiVersion"
    And I generate a unique API context from "/span-ann" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                                                                                     |
      | name                   | ${CTX:apiName}                                                                                                                |
      | metadata.annotations   | {"agent-manager/project-uid":"p-${CTX:apiName}","agent-manager/agent-uid":"a-${CTX:apiName}","trace-tag":"deployed","example.com/unlisted":"x"} |
      | spec.displayName       | ${CTX:apiDisplayName}                                                                                                         |
      | spec.version           | ${CTX:apiVersion}                                                                                                             |
      | spec.context           | ${CTX:apiContext}/$version                                                                                                    |
      | spec.upstream.main.url | http://testbench:3002                                                                                                         |
      | spec.operations        | [{"method":"GET","path":"/probe"}]                                                                                            |
    Then the response status code should be 201
    And I clear all headers
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 200
    And the policy engine span for API "${CTX:apiDisplayName}" should have attributes:
      | agent-manager/project-uid | p-${CTX:apiName} |
      | agent-manager/agent-uid   | a-${CTX:apiName} |
      | trace-tag                 | deployed         |
    And the policy engine span for API "${CTX:apiDisplayName}" should not have attributes:
      | example.com/unlisted |

  @TRACE-002 @type:negative
  Scenario: A request header named like a listed annotation does not change the span
    Given I generate a unique resource name from "span-ann-hdr" and store it as "apiName"
    And I generate a unique value from "Span-Ann-Hdr" and store it as "apiDisplayName"
    And I generate a unique API version from "span-ann-hdr" and store it as "apiVersion"
    And I generate a unique API context from "/span-ann-hdr" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}            |
      | name                   | ${CTX:apiName}                       |
      | metadata.annotations   | {"trace-tag":"deployed"}             |
      | spec.displayName       | ${CTX:apiDisplayName}                |
      | spec.version           | ${CTX:apiVersion}                    |
      | spec.context           | ${CTX:apiContext}/$version           |
      | spec.upstream.main.url | http://testbench:3002                |
      | spec.operations        | [{"method":"GET","path":"/probe"}]   |
    Then the response status code should be 201
    And I clear all headers
    And I set header "trace-tag" to "forged"
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 200
    And the policy engine span for API "${CTX:apiDisplayName}" should have attributes:
      | trace-tag | deployed |

  @TRACE-003 @type:negative
  Scenario: An API without the listed annotations gets none on its span
    Given I generate a unique resource name from "span-ann-none" and store it as "apiName"
    And I generate a unique value from "Span-Ann-None" and store it as "apiDisplayName"
    And I generate a unique API version from "span-ann-none" and store it as "apiVersion"
    And I generate a unique API context from "/span-ann-none" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}            |
      | name                   | ${CTX:apiName}                       |
      | spec.displayName       | ${CTX:apiDisplayName}                |
      | spec.version           | ${CTX:apiVersion}                    |
      | spec.context           | ${CTX:apiContext}/$version           |
      | spec.upstream.main.url | http://testbench:3002                |
      | spec.operations        | [{"method":"GET","path":"/probe"}]   |
    Then the response status code should be 201
    And I clear all headers
    And I set header "trace-tag" to "forged"
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 200
    And the policy engine span for API "${CTX:apiDisplayName}" should have attributes:
      | api_name | ${CTX:apiDisplayName} |
    And the policy engine span for API "${CTX:apiDisplayName}" should not have attributes:
      | agent-manager/project-uid |
      | agent-manager/agent-uid   |
      | trace-tag                 |

  @TRACE-004 @type:negative
  Scenario: A request the API's policies refuse gets none of the listed annotations on its span
    Given I generate a unique resource name from "span-ann-401" and store it as "apiName"
    And I generate a unique value from "Span-Ann-401" and store it as "apiDisplayName"
    And I generate a unique API version from "span-ann-401" and store it as "apiVersion"
    And I generate a unique API context from "/span-ann-401" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                                                  |
      | name                   | ${CTX:apiName}                                                                             |
      | metadata.annotations   | {"agent-manager/project-uid":"p-${CTX:apiName}","agent-manager/agent-uid":"a-${CTX:apiName}","trace-tag":"deployed"} |
      | spec.displayName       | ${CTX:apiDisplayName}                                                                      |
      | spec.version           | ${CTX:apiVersion}                                                                          |
      | spec.context           | ${CTX:apiContext}/$version                                                                 |
      | spec.upstream.main.url | http://testbench:3002                                                                      |
      | spec.policies          | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}]        |
      | spec.operations        | [{"method":"GET","path":"/probe"}]                                                         |
    Then the response status code should be 201
    And I clear all headers
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 401
    And the policy engine span for API "${CTX:apiDisplayName}" should have attributes:
      | api_name | ${CTX:apiDisplayName} |
    And the policy engine span for API "${CTX:apiDisplayName}" should not have attributes:
      | agent-manager/project-uid |
      | agent-manager/agent-uid   |
      | trace-tag                 |
