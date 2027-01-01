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

@gateway-controller-admin-mcp @GWMCP
Feature: Gateway controller admin MCP endpoint
  As a gateway administrator using an MCP client
  I want read-only runtime status from the controller's admin MCP endpoint
  So that I can check gateway health without management privileges being exposed there

  Background:
    Given the gateway services are running

  @GWMCP-011
  Scenario: tools/list advertises the read-only admin tools
    Given I authenticate using basic auth as "admin"
    When I send an MCP "tools/list" request to the "gateway-controller-admin" service
    Then the response status code should be 200
    And the response should be valid JSON
    And the JSON response array field "result.tools" should have 2 items
    And the response body should contain "wso2_apip_gw_get_gateway_status"
    And the response body should contain "wso2_apip_gw_get_config_dump"

  @GWMCP-012
  Scenario: The gateway status tool reports a healthy controller
    Given I authenticate using basic auth as "admin"
    When I call the MCP tool "wso2_apip_gw_get_gateway_status" on the "gateway-controller-admin" service with arguments:
      """
      {}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.health.status" should be "healthy"
    And the JSON response should have field "result.structuredContent.xds_sync"

  @GWMCP-013
  Scenario: A non-admin caller is refused the admin MCP endpoint
    Given I authenticate using basic auth as "developer"
    When I send an MCP "tools/list" request to the "gateway-controller-admin" service
    Then the response status code should be 403
    And the JSON response field "code" should be "forbidden"

  @GWMCP-030
  Scenario: The config dump tool returns deployed resources with resolved secret values redacted
    Given I authenticate using basic auth as "admin"
    And I generate a unique resource name from "mcp-dump-secret" and store it as "secretName"
    And I generate a unique resource name from "mcp-dump-api" and store it as "apiName"
    And I generate a unique API context from "/mcp-dump-api" and store it as "apiContext"
    And I generate a unique API version from "mcp-dump-api" and store it as "apiVersion"
    And I apply Secret through MCP from "resources/templates/secret.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion} |
      | name        | ${CTX:secretName}         |
      | displayName | MCP Dump Secret           |
      | value       | mcp-dump-secret-value-123 |
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}  |
      | name                   | ${CTX:apiName}             |
      | spec.displayName       | MCP-Dump-API               |
      | spec.version           | ${CTX:apiVersion}          |
      | spec.context           | ${CTX:apiContext}/$version |
      | spec.upstream.main.url | http://testbench:3002      |
      | spec.operations        | [{"method":"GET","path":"/probe","policies":[{"name":"set-headers","version":"v1","params":{"request":{"headers":[{"name":"X-Auth-Token","value":"Bearer {{ secret \"${CTX:secretName}\" }}"}]}}}]}] |
    # The dump lags a deploy by one event-hub poll; the REST config_dump read waits until the
    # API appears, so the tool call below reads the same settled state.
    And I send a "GET" request to the "gateway-controller-admin" service at "/config_dump"
    When I call the MCP tool "wso2_apip_gw_get_config_dump" on the "gateway-controller-admin" service with arguments:
      """
      {}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:apiName}"
    And the response body should contain "Bearer ***REDACTED***"
    And the response body should not contain "mcp-dump-secret-value-123"
