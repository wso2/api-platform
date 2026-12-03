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

# Agents take subscriptions the way REST APIs and MCP proxies do, so this file follows
# mcp/mcp_subscriptions.feature with the MCP proxy swapped for an Agent. Data-plane readiness
# is polled on an operation route: 403 without a key proves the subscription-validation chain
# is bound, and 200 with a key proves the subscription reached the policy engine.

@GWPLAN @agent-subscriptions
Feature: Agent subscriptions
  As an external control plane managing subscriptions through the gateway management API
  I want Agents to take subscriptions the way REST APIs and MCP proxies do
  So that subscription-validation protects and rate limits A2A traffic by plan

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @GWPLAN-007 @type:smoke
  Scenario: A subscription key opens an Agent, its plan rate limits it, and revoke, resume, plan change, token rotation and delete apply in place
    Given I generate a unique value from "agent-sub-small" and store it as "smallPlanName"
    When I send a "POST" request to the "gateway-controller" service at "/subscription-plans" with body:
      """
      {"planName":"${CTX:smallPlanName}","throttleLimitCount":3,"throttleLimitUnit":"Min"}
      """
    Then the response status should be 201
    And I store the JSON response field "id" as "smallPlanId"
    And I register the "subscription-plan" "${CTX:smallPlanId}" for cleanup
    Given I generate a unique value from "agent-sub-large" and store it as "largePlanName"
    When I send a "POST" request to the "gateway-controller" service at "/subscription-plans" with body:
      """
      {"planName":"${CTX:largePlanName}","throttleLimitCount":100,"throttleLimitUnit":"Min"}
      """
    Then the response status should be 201
    And I store the JSON response field "id" as "largePlanId"
    And I register the "subscription-plan" "${CTX:largePlanId}" for cleanup

    Given I generate a unique resource name from "agent-sub" and store it as "agentName"
    And I generate a unique API context from "/agent-sub" and store it as "agentContext"
    When I create Agent from "resources/templates/agent.yaml" with values:
      | apiVersion                         | ${CTX:gatewaySpecVersion}                                                                                 |
      | name                               | ${CTX:agentName}                                                                                          |
      | displayName                        | Agent Subscriptions                                                                                       |
      | context                            | ${CTX:agentContext}                                                                                       |
      | upstreamUrl                        | http://a2a-trip-planner:9099                                                                              |
      | transports                         | [{"protocolBinding":"HTTP+JSON","pathPrefix":"/v1"}]                                                      |
      | spec.a2a.operationConfigs.policies | [{"name":"subscription-validation","version":"v1","params":{"subscriptionKeyHeader":"Subscription-Key"}}] |
      | spec.a2a.agentCard                 | {"public":{"mode":"passthrough"}}                                                                         |
      | spec.subscriptionPlans             | ["${CTX:smallPlanName}","${CTX:largePlanName}"]                                                           |
    Then the response should be successful
    When I send a "GET" request to the "gateway-controller" service at "/agents/${CTX:agentName}"
    Then the response status code should be 200
    And the response body should contain "${CTX:smallPlanName}"

    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 403

    Given I clear all headers
    And I authenticate using basic auth as "admin"
    And I generate a unique value from "agent-sub" and store it as "subRef"
    And I generate a unique value from "agent-sub-token" and store it as "subToken"
    And I generate a unique value from "agent-sub-token-new" and store it as "newToken"
    When I send a "POST" request to the "gateway-controller" service at "/subscriptions" with body:
      """
      {"externalRefId":"${CTX:subRef}","apiId":"${CTX:agentName}","subscriptionPlanId":"${CTX:smallPlanId}","subscriptionToken":"${CTX:subToken}"}
      """
    Then the response status should be 201
    And I register the "subscription" "${CTX:subRef}" for cleanup
    When I send a "GET" request to the "gateway-controller" service at "/subscriptions?apiId=${CTX:agentName}"
    Then the response status should be 200
    And the JSON response field "count" should be 1

    # The key opens the Agent, and the small plan's limit of 3 a minute throttles it.
    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I set header "Subscription-Key" to "${CTX:subToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 200
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 429

    # Moving to the large plan lifts the limit.
    Given I clear all headers
    And I authenticate using basic auth as "admin"
    When I send a "PUT" request to the "gateway-controller" service at "/subscriptions/${CTX:subRef}" with body:
      """
      {"subscriptionPlanId":"${CTX:largePlanId}"}
      """
    Then the response status should be 200
    And the JSON response field "subscriptionPlanId" should be "${CTX:largePlanId}"
    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I set header "Subscription-Key" to "${CTX:subToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 200

    # Revoking closes it; resuming opens it again.
    Given I clear all headers
    And I authenticate using basic auth as "admin"
    When I send a "PUT" request to the "gateway-controller" service at "/subscriptions/${CTX:subRef}" with body:
      """
      {"status":"INACTIVE"}
      """
    Then the response status should be 200
    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I set header "Subscription-Key" to "${CTX:subToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 403
    Given I clear all headers
    And I authenticate using basic auth as "admin"
    When I send a "PUT" request to the "gateway-controller" service at "/subscriptions/${CTX:subRef}" with body:
      """
      {"status":"ACTIVE"}
      """
    Then the response status should be 200
    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I set header "Subscription-Key" to "${CTX:subToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 200

    # Rotating the token closes the old key and opens the new one.
    Given I clear all headers
    And I authenticate using basic auth as "admin"
    When I send a "PUT" request to the "gateway-controller" service at "/subscriptions/${CTX:subRef}" with body:
      """
      {"subscriptionToken":"${CTX:newToken}"}
      """
    Then the response status should be 200
    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I set header "Subscription-Key" to "${CTX:subToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 403
    When I set header "Subscription-Key" to "${CTX:newToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 200

    # Deleting the subscription closes it.
    Given I clear all headers
    And I authenticate using basic auth as "admin"
    When I send a "DELETE" request to the "gateway-controller" service at "/subscriptions/${CTX:subRef}"
    Then the response status should be 204
    And I deregister the "subscription" "${CTX:subRef}" from cleanup
    When I clear all headers
    And I set header "A2A-Version" to "1.0"
    And I set header "Subscription-Key" to "${CTX:newToken}"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 403

    Given I clear all headers
    And I authenticate using basic auth as "admin"
    When I delete the Agent "${CTX:agentName}"
    Then the response should be successful

  @GWPLAN-008
  Scenario: An Agent accepts only the plans it offers, and deleting it removes its subscriptions
    Given I generate a unique value from "agent-sub-offered" and store it as "offeredPlanName"
    When I send a "POST" request to the "gateway-controller" service at "/subscription-plans" with body:
      """
      {"planName":"${CTX:offeredPlanName}","throttleLimitCount":100,"throttleLimitUnit":"Min"}
      """
    Then the response status should be 201
    And I store the JSON response field "id" as "offeredPlanId"
    And I register the "subscription-plan" "${CTX:offeredPlanId}" for cleanup
    Given I generate a unique value from "agent-sub-other" and store it as "otherPlanName"
    When I send a "POST" request to the "gateway-controller" service at "/subscription-plans" with body:
      """
      {"planName":"${CTX:otherPlanName}","throttleLimitCount":100,"throttleLimitUnit":"Min"}
      """
    Then the response status should be 201
    And I store the JSON response field "id" as "otherPlanId"
    And I register the "subscription-plan" "${CTX:otherPlanId}" for cleanup

    Given I generate a unique resource name from "agent-sub-plans" and store it as "agentName"
    And I generate a unique API context from "/agent-sub-plans" and store it as "agentContext"
    When I create Agent from "resources/templates/agent.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                            |
      | name                   | ${CTX:agentName}                                     |
      | displayName            | Agent Subscription Plans                             |
      | context                | ${CTX:agentContext}                                  |
      | upstreamUrl            | http://a2a-trip-planner:9099                         |
      | transports             | [{"protocolBinding":"HTTP+JSON","pathPrefix":"/v1"}] |
      | spec.a2a.agentCard     | {"public":{"mode":"passthrough"}}                    |
      | spec.subscriptionPlans | ["${CTX:offeredPlanName}"]                           |
    Then the response should be successful

    Given I generate a unique value from "agent-sub-plans-token" and store it as "otherToken"
    When I send a "POST" request to the "gateway-controller" service at "/subscriptions" with body:
      """
      {"apiId":"${CTX:agentName}","subscriptionPlanId":"${CTX:otherPlanId}","subscriptionToken":"${CTX:otherToken}"}
      """
    Then the response status should be 400
    And the response body should contain "is not enabled for this API"

    Given I generate a unique value from "agent-sub-plans" and store it as "subRef"
    And I generate a unique value from "agent-sub-plans-token-ok" and store it as "subToken"
    When I send a "POST" request to the "gateway-controller" service at "/subscriptions" with body:
      """
      {"externalRefId":"${CTX:subRef}","apiId":"${CTX:agentName}","subscriptionPlanId":"${CTX:offeredPlanId}","subscriptionToken":"${CTX:subToken}"}
      """
    Then the response status should be 201
    And I register the "subscription" "${CTX:subRef}" for cleanup

    When I delete the Agent "${CTX:agentName}"
    Then the response should be successful
    When I send a "GET" request to the "gateway-controller" service at "/subscriptions/${CTX:subRef}" until status 404
    And I deregister the "subscription" "${CTX:subRef}" from cleanup
