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

@budget-management @BUDGET
Feature: Budget management
  As a gateway administrator
  I want to manage budgets through the management API
  So that I can cap what consumers spend on LLM providers

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @BUDGET-001 @BUDGET-002 @BUDGET-003 @BUDGET-004 @BUDGET-005
  Scenario: A budget on one provider is created with defaults, read, listed, updated and deleted
    Given I generate a unique resource name from "bgt-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-provider" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-provider" and store it as "providerContext"
    And I generate a unique resource name from "bgt-lifecycle" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}       |
      | name               | ${CTX:providerName}             |
      | displayName        | ${CTX:providerName}             |
      | version            | ${CTX:providerVersion}          |
      | template           | openai                          |
      | spec.context       | ${CTX:providerContext}          |
      | spec.upstream.url  | http://testbench:3008/openai/v1 |
      | accessControl.mode | allow_all                       |
    Then the response status code should be 201

    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "500.00"                  |
      | period              | month                     |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"},{"type":"attribute","expression":"'research' in request.Auth.Claims[\"groups\"]"}] |
    Then the response status code should be 201
    And the JSON response field "status.id" should be "${CTX:budgetName}"
    And the JSON response field "status.state" should not exist
    And the JSON response field "status.deployedAt" should not exist
    And the JSON response field "spec.status" should be "active"
    And the JSON response field "spec.limit.blockAt" should be 100

    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the response status code should be 200
    And the JSON response field "spec.limit.amount" should be "500.00"
    And the JSON response field "spec.filters[0].id" should be "${CTX:providerName}"
    And the JSON response field "spec.filters[1].type" should be "attribute"

    When I send a "GET" request to the "gateway-controller" service at "/budgets"
    Then the response status code should be 200
    And the JSON response array "budgets" should contain an item with "metadata.name" equal to "${CTX:budgetName}"

    When I update Budget "${CTX:budgetName}" from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "750.00"                  |
      | period              | month                     |
      | action              | allow                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"},{"type":"attribute","expression":"'research' in request.Auth.Claims[\"groups\"]"}] |
      | spec.status         | inactive                  |
      | spec.exemptions     | [{"type":"attribute","expression":"request.Auth.Claims[\"sub\"] == \"admin\""}] |
    Then the response status code should be 200

    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the response status code should be 200
    And the JSON response field "spec.limit.amount" should be "750.00"
    And the JSON response field "spec.limit.action" should be "allow"
    And the JSON response field "spec.status" should be "inactive"
    And the JSON response array field "spec.exemptions" should have 1 item

    When I delete the Budget "${CTX:budgetName}"
    Then the response status code should be 200
    And the JSON response field "message" should be "Budget deleted successfully"

    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the response status code should be 404

  @BUDGET-006 @type:negative
  Scenario: Changing a budget's period is refused and the budget keeps its period
    Given I generate a unique resource name from "bgt-fixed" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "100.00"                  |
      | period              | week                      |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"llmProvider"} |
    Then the response status code should be 201

    When I update Budget "${CTX:budgetName}" from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "100.00"                  |
      | period              | day                       |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"llmProvider"} |
    Then the response status code should be 400
    And the JSON response field "errors[0].field" should be "spec.limit.period"

    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the JSON response field "spec.limit.period" should be "week"

  @BUDGET-007 @type:negative
  Scenario: An invalid budget is rejected with every failing field and nothing is stored
    Given I generate a unique resource name from "bgt-invalid" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "-5"                      |
      | period              | year                      |
      | action              | block                     |
      | spec.limit.blockAt  | 101                       |
    Then the response status code should be 400
    And the response body should contain "spec.limit.amount"
    And the response body should contain "spec.limit.period"
    And the response body should contain "spec.limit.blockAt"

    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the response status code should be 404

  @BUDGET-008 @type:negative
  Scenario: A budget whose name is taken is refused
    Given I generate a unique resource name from "bgt-duplicate" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "10"                      |
      | period              | day                       |
      | action              | block                     |
    Then the response status code should be 201

    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "20"                      |
      | period              | day                       |
      | action              | block                     |
    Then the response status code should be 409

  @BUDGET-009 @type:negative
  Scenario: A budget naming a provider the gateway does not have is rejected
    Given I generate a unique resource name from "bgt-noprovider" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "10"                      |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"no-such-provider"}] |
    Then the response status code should be 400
    And the JSON response field "errors[0].field" should be "spec.filters[0].id"

  @BUDGET-010 @BUDGET-011 @BUDGET-012 @BUDGET-013
  Scenario: An active budget reaches the policy engine, follows its edits and is withdrawn when deactivated or deleted
    Given I generate a unique resource name from "bgt-xds" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "500.00"                  |
      | period              | month                     |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"attribute","expression":"request.Auth.Claims[\"sub\"]"} |
      | spec.limit.blockAt  | 95                        |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the JSON response array "lazy_resources.resources_by_type.Budget" item with "id" equal to "${CTX:budgetName}" should have "resource.limit.amount" equal to "500.00"
    And the JSON response array "lazy_resources.resources_by_type.Budget" item with "id" equal to "${CTX:budgetName}" should have "resource.limit.blockAt" equal to "95"
    And the JSON response array "lazy_resources.resources_by_type.Budget" item with "id" equal to "${CTX:budgetName}" should have "resource.resource.allocation" equal to "shared"
    And the JSON response array "lazy_resources.resources_by_type.Budget" item with "id" equal to "${CTX:budgetName}" should have "resource.consumers[0].allocation" equal to "separate"

    When I update Budget "${CTX:budgetName}" from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "650.00"                  |
      | period              | month                     |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"attribute","expression":"request.Auth.Claims[\"sub\"]"} |
      | spec.limit.blockAt  | 95                        |
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" has "limit.amount" equal to "650.00"
    Then the response status code should be 200

    When I update Budget "${CTX:budgetName}" from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "650.00"                  |
      | period              | month                     |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"attribute","expression":"request.Auth.Claims[\"sub\"]"} |
      | spec.status         | inactive                  |
      | spec.limit.blockAt  | 95                        |
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is absent
    Then the response status code should be 200

    When I update Budget "${CTX:budgetName}" from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "650.00"                  |
      | period              | month                     |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"attribute","expression":"request.Auth.Claims[\"sub\"]"} |
      | spec.limit.blockAt  | 95                        |
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200

    When I delete the Budget "${CTX:budgetName}"
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is absent
    Then the response status code should be 200

  # Each chat-cached call costs $0.00065; a $0.01 budget blocking at 1% is used up by one call.
  @BUDGET-014
  Scenario: A Block budget refuses requests once its block point is spent
    Given I generate a unique resource name from "bgt-block-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-block" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-block" and store it as "providerContext"
    And I generate a unique resource name from "bgt-block" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    # A request without a model is not priced, so it shows the route is live without spending.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200

    # The charge lands when the response ends, so the next request may still be admitted.
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "code" should be "900806"
    And the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"
    And the JSON response field "budgets[0].limit" should be "0.01"
    And the JSON response field "budgets[0].period" should be "day"
    And the response header "Retry-After" should exist

  @BUDGET-015
  Scenario: An Allow budget never refuses
    Given I generate a unique resource name from "bgt-allow-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-allow" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-allow" and store it as "providerContext"
    And I generate a unique resource name from "bgt-allow" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | allow                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    # A request without a model is not priced, so it shows the route is live without spending.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200

  @BUDGET-016
  Scenario: An inactive budget neither refuses nor reaches the policy engine
    Given I generate a unique resource name from "bgt-inactive-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-inactive" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-inactive" and store it as "providerContext"
    And I generate a unique resource name from "bgt-inactive" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
      | spec.status         | inactive                  |
    Then the response status code should be 201
    # A request without a model is not priced, so it shows the route is live without spending.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump"
    Then the lazy resources should not contain resource "${CTX:budgetName}" of type "Budget"

  @BUDGET-017 @BUDGET-018
  Scenario: Separate allowances are used up one by one and exempt traffic is never refused
    Given I generate a unique resource name from "bgt-separate-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-separate" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-separate" and store it as "providerContext"
    And I generate a unique resource name from "bgt-separate" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.limit.splitBy  | {"type":"attribute","expression":"request.Headers[\"x-team\"][0]"} |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
      | spec.exemptions     | [{"type":"attribute","expression":"request.Headers[\"x-budget-exempt\"][0] == \"yes\""}] |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    Given I set header "x-team" to "team-a"
    # A request without a model is not priced, so it shows the route is live without spending.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"

    # Another team has its own allowance.
    Given I set header "x-team" to "team-b"
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200

    # Exempt traffic is left out of the budget.
    Given I set header "x-team" to "team-a"
    And I set header "x-budget-exempt" to "yes"
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200

  @BUDGET-019
  Scenario: A provider without llm-cost attached is still priced and its budget enforced
    Given I generate a unique resource name from "bgt-priced-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-priced" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-priced" and store it as "providerContext"
    And I generate a unique resource name from "bgt-priced" and store it as "budgetName"
    # No llm-cost attached: the gateway adds it to every LLM provider route.
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    # A request without a model is not priced, so it shows the route is live without spending.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"

  # $0.01 blocking at 10% refuses from $0.001: one $0.00065 call stays under it, a call
  # counted twice ($0.0013) would not.
  @BUDGET-020
  Scenario: A call through an LLM proxy is charged once, on its provider's budget
    Given I generate a unique resource name from "bgt-proxy-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-proxy" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-proxy" and store it as "providerContext"
    And I generate a unique resource name from "bgt-proxy" and store it as "budgetName"
    And I generate a unique resource name from "bgt-proxy-proxy" and store it as "proxyName"
    And I generate a unique API version from "bgt-proxy-proxy" and store it as "proxyVersion"
    And I generate a unique API context from "/bgt-proxy-proxy" and store it as "proxyContext"
    # No llm-cost attached: the gateway adds it to every LLM provider route.
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
    Then the response status code should be 201
    When I create LLM proxy from "resources/templates/llm-proxy.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion} |
      | name        | ${CTX:proxyName}          |
      | displayName | ${CTX:proxyName}          |
      | version     | ${CTX:proxyVersion}       |
      | context     | ${CTX:proxyContext}       |
      | provider.id | ${CTX:providerName}       |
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
    # A request without a model is not priced, so it shows the route is live without spending.
    And I send a "POST" request to "${CTX:proxyContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:proxyContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:proxyContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:proxyContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"

  @BUDGET-029
  Scenario: A Budget copied from the control plane keeps its control-plane-only fields out of the gateway
    Given I generate a unique resource name from "bgt-cp-fields" and store it as "budgetName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion       | ${CTX:budgetSpecVersion} |
      | name             | ${CTX:budgetName}         |
      | amount           | "100.00"                  |
      | period           | month                     |
      | action           | allow                     |
      | spec.displayName | Research monthly          |
      | spec.description | Research team's LLM spend |
      | spec.warnings    | {"thresholds":[80,100],"channels":["finance-webhook"]} |
    Then the response status code should be 201
    And the JSON response field "spec.displayName" should not exist
    And the JSON response field "spec.description" should not exist
    And the JSON response field "spec.warnings" should not exist
    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the response status code should be 200
    And the JSON response field "spec.displayName" should not exist
    And the JSON response field "spec.description" should not exist
    And the JSON response field "spec.warnings" should not exist
    When I delete the Budget "${CTX:budgetName}"
    Then the response status code should be 200

  @BUDGET-030
  Scenario: A Budget naming two providers counts the traffic of both together and leaves a third provider alone
    Given I generate a unique resource name from "bgt-or-a" and store it as "providerA"
    And I generate a unique API version from "bgt-or-a" and store it as "versionA"
    And I generate a unique API context from "/bgt-or-a" and store it as "contextA"
    And I generate a unique resource name from "bgt-or-b" and store it as "providerB"
    And I generate a unique API version from "bgt-or-b" and store it as "versionB"
    And I generate a unique API context from "/bgt-or-b" and store it as "contextB"
    And I generate a unique resource name from "bgt-or-c" and store it as "providerC"
    And I generate a unique API version from "bgt-or-c" and store it as "versionC"
    And I generate a unique API context from "/bgt-or-c" and store it as "contextC"
    And I generate a unique resource name from "bgt-or" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerA}           |
      | displayName        | ${CTX:providerA}           |
      | version            | ${CTX:versionA}            |
      | template           | openai                     |
      | spec.context       | ${CTX:contextA}            |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerB}           |
      | displayName        | ${CTX:providerB}           |
      | version            | ${CTX:versionB}            |
      | template           | openai                     |
      | spec.context       | ${CTX:contextB}            |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerC}           |
      | displayName        | ${CTX:providerC}           |
      | version            | ${CTX:versionC}            |
      | template           | openai                     |
      | spec.context       | ${CTX:contextC}            |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201

    # Two llmProvider filters are alternatives: the budget counts providers A and B, one total.
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerA}"},{"type":"llmProvider","id":"${CTX:providerB}"}] |
      | spec.limit.blockAt  | 1                         |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    And I send a "POST" request to "${CTX:contextA}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    And I send a "POST" request to "${CTX:contextB}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    And I send a "POST" request to "${CTX:contextC}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """

    # Spending through provider A uses up the one budget.
    When I send a "POST" request to "${CTX:contextA}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:contextA}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "code" should be "900806"
    And the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"

    # Provider B is refused by the same total; provider C is not covered.
    When I send a "POST" request to "${CTX:contextB}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"
    When I send a "POST" request to "${CTX:contextC}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200

  # Deleting a budget erases nothing: made again under its name, the first request is
  # already refused.
  @BUDGET-031
  Scenario: A used-up budget made again under its name keeps its spend
    Given I generate a unique resource name from "bgt-kept-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-kept" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-kept" and store it as "providerContext"
    And I generate a unique resource name from "bgt-kept" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "code" should be "900806"

    When I delete the Budget "${CTX:budgetName}"
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is absent
    Then the response status code should be 200

    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 429
    And the JSON response field "budgets[0].budget" should be "${CTX:budgetName}"

  @BUDGET-032
  Scenario: A used-up budget made again with a new budget key starts from nothing
    Given I generate a unique resource name from "bgt-fresh-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-fresh" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-fresh" and store it as "providerContext"
    And I generate a unique resource name from "bgt-fresh" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
      | spec.policies      | [{"name":"llm-cost","version":"v1","paths":[{"path":"/*","methods":["*"]}]}] |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 200 with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "code" should be "900806"

    When I delete the Budget "${CTX:budgetName}"
    Then the response status code should be 200
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is absent
    Then the response status code should be 200

    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:providerName}"}] |
      | spec.limit.blockAt  | 1                         |
      | metadata.annotations | {"gateway.api-platform.wso2.com/budget-key":"${CTX:budgetName}-2"} |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}"
    Then the JSON response field "status.currentPeriod.spent" should be "0"
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200

  @BUDGET-033 @type:negative
  Scenario: A budget key that is in use or not well formed is refused
    Given I generate a unique resource name from "bgt-key-first" and store it as "firstName"
    And I generate a unique resource name from "bgt-key-second" and store it as "secondName"
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion           | ${CTX:budgetSpecVersion} |
      | name                 | ${CTX:firstName}         |
      | amount               | "10"                     |
      | period               | day                      |
      | action               | block                    |
      | metadata.annotations | {"gateway.api-platform.wso2.com/budget-key":"${CTX:firstName}-key"} |
    Then the response status code should be 201

    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion           | ${CTX:budgetSpecVersion} |
      | name                 | ${CTX:secondName}        |
      | amount               | "10"                     |
      | period               | day                      |
      | action               | block                    |
      | metadata.annotations | {"gateway.api-platform.wso2.com/budget-key":"${CTX:firstName}-key"} |
    Then the response status code should be 409
    And the JSON response field "errors[0].field" should be "metadata.annotations.gateway.api-platform.wso2.com/budget-key"
    And the JSON response field "errors[0].message" should be "Budget key is already in use"

    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion           | ${CTX:budgetSpecVersion} |
      | name                 | ${CTX:secondName}        |
      | amount               | "10"                     |
      | period               | day                      |
      | action               | block                    |
      | metadata.annotations | {"gateway.api-platform.wso2.com/budget-key":"not a key"} |
    Then the response status code should be 400
    And the JSON response field "errors[0].field" should be "metadata.annotations.gateway.api-platform.wso2.com/budget-key"
    And the JSON response field "errors[0].message" should be "Budget key is invalid"
