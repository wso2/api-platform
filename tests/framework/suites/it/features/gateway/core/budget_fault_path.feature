# --------------------------------------------------------------------
# Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
#
# Choreo Labs LLC licenses this file to you under the Apache License,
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

# Budgets on a gateway where policy_engine.fault_policies.handle_upstream_faults is on, with fault
# policies declared on the provider. A backend error then runs only the provider's fault policies,
# and a budget refusal, which the gateway itself produces, reaches them too. The refusal keeps its
# status and Retry-After, and tells the fault policies what it is: a throttling failure, code 900806.
@budget-fault-path @BUDGET
Feature: Budgets and fault policies
  As a gateway administrator
  I want fault policies on an LLM provider to see budget refusals and backend errors
  So that failures are handled in one place without changing what a budget does

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @BUDGET-037
  Scenario: A backend error and a budget refusal both reach the provider's fault policies and the budget is unaffected
    Given I generate a unique resource name from "bgt-fault-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-fault" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-fault" and store it as "providerContext"
    And I generate a unique resource name from "bgt-fault" and store it as "budgetName"
    And I generate a unique resource name from "bgt-fault-script" and store it as "scriptId"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion            | ${CTX:gatewaySpecVersion}  |
      | name                  | ${CTX:providerName}        |
      | displayName           | ${CTX:providerName}        |
      | version               | ${CTX:providerVersion}     |
      | template              | openai                     |
      | spec.context          | ${CTX:providerContext}     |
      | spec.upstream.url     | http://testbench:3026/${CTX:testbenchPartition}/${CTX:scriptId} |
      | accessControl.mode    | allow_all                  |
      | spec.globalFaultPolicies | [{"name":"error-response-formatter","version":"v1","params":{"preset":"canonical","headersToSet":[{"name":"x-fault-handled","value":"yes"},{"name":"x-error-code","value":"${Code}"}]}}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 10                        |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    # No script is stored yet, so the proxy answers 404, which is itself a backend error: the
    # provider's fault policy has handled it once the route is live.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until header "x-fault-handled" is "yes" with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "PUT" request to the "fault-injection" service at "/test/scripts/${CTX:scriptId}" with body:
      """
      {"forwardPort": 3008, "steps": [{"status": 500}]}
      """
    Then the response status code should be 200
    # The backend error runs the fault policies, which see it as the backend's.
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 500
    And the response header "x-fault-handled" should be "yes"
    # Successes run no fault policy.
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    And the response header "x-fault-handled" should not exist
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    # The budget's refusal is a failure the gateway produced: it keeps its status and Retry-After,
    # and the fault policies read it as a throttling failure.
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response header "Retry-After" should exist
    And the response header "x-should-retry" should be "false"
    And the response header "x-fault-handled" should be "yes"
    And the response header "x-error-code" should be "900806"
    And the response should be valid JSON
    # The backend error was not charged, and the refusal added nothing.
    # The controller learns the spend on the next sync, so the read waits for it.
    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}" until the JSON field "status.currentPeriod.spent" is "0.00175"
    Then the response status code should be 200
    And the JSON response field "status.currentPeriod.unpricedRequests" should be "0"
