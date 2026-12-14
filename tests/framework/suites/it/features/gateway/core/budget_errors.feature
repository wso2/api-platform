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

# Backend failures and a budget. A request the backend or the router fails never reaches the
# response phase when fault policies handle backend errors, and does when they do not: either way it
# must cost nothing, count as nothing, leave the budget as it was, and not disturb the requests
# that follow. Every scenario ends the same way: two successful calls spend $0.00175 and a third is
# refused, so the budget's spend is exactly what the successes cost.
@budget-errors @BUDGET
Feature: Budgets and backend failures
  As a gateway administrator
  I want a failed LLM request to cost nothing
  So that a budget only counts what the providers answered

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @BUDGET-034
  Scenario: Backend errors are passed on and never charged, and the budget keeps counting successes
    Given I generate a unique resource name from "bgt-err-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-err" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-err" and store it as "providerContext"
    And I generate a unique resource name from "bgt-err" and store it as "budgetName"
    And I generate a unique resource name from "bgt-err-script" and store it as "scriptId"
    # The provider's upstream is the fault-injecting proxy in front of the mock LLM.
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3026/${CTX:testbenchPartition}/${CTX:scriptId} |
      | accessControl.mode | allow_all                  |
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
    # No script is stored yet, so the proxy itself answers 404: the route is live.
    And I send a "POST" request to "${CTX:providerContext}/unknown-llm/v1/no-model-field" until status 404 and the response body contains "no script for" with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "PUT" request to the "fault-injection" service at "/test/scripts/${CTX:scriptId}" with body:
      """
      {"forwardPort": 3008, "steps": [{"status": 500}, {"status": 503}, {"status": 429}, {"status": 401}, {"status": 502}]}
      """
    Then the response status code should be 200
    # Five backend failures, one of them asked for a stream: each reaches the client as it is.
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 500
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","stream":true,"messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 503
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 429
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 401
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 502
    # The failures are used up: the proxy forwards. Two successes spend $0.00175, the third is
    # refused by the budget, not by the backend.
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
    When I send a "POST" request to "${CTX:providerContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "error.code" should be "900806"
    And the JSON response field "error.budgets[0].budget" should be "${CTX:budgetName}"
    And the response header "Retry-After" should exist
    And the response header "x-should-retry" should be "false"
    # Only the two successes were charged, and no failure counted as unpriced.
    # The controller learns the spend on the next sync, so the read waits for it.
    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}" until the JSON field "status.currentPeriod.spent" is "0.00175"
    Then the response status code should be 200
    And the JSON response field "status.currentPeriod.unpricedRequests" should be "0"

  @BUDGET-035
  Scenario: An unreachable and a timed-out backend cost nothing and do not disturb a healthy provider under the same budget
    Given I generate a unique resource name from "bgt-down-ok" and store it as "okName"
    And I generate a unique API version from "bgt-down-ok" and store it as "okVersion"
    And I generate a unique API context from "/bgt-down-ok" and store it as "okContext"
    And I generate a unique resource name from "bgt-down-dead" and store it as "deadName"
    And I generate a unique API version from "bgt-down-dead" and store it as "deadVersion"
    And I generate a unique API context from "/bgt-down-dead" and store it as "deadContext"
    And I generate a unique resource name from "bgt-down-slow" and store it as "slowName"
    And I generate a unique API version from "bgt-down-slow" and store it as "slowVersion"
    And I generate a unique API context from "/bgt-down-slow" and store it as "slowContext"
    And I generate a unique resource name from "bgt-down" and store it as "budgetName"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:okName}              |
      | displayName        | ${CTX:okName}              |
      | version            | ${CTX:okVersion}           |
      | template           | openai                     |
      | spec.context       | ${CTX:okContext}           |
      | spec.upstream.url  | http://testbench:3008      |
      | accessControl.mode | allow_all                  |
    Then the response status code should be 201
    # Nothing listens on this port: the router cannot connect.
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:deadName}            |
      | displayName        | ${CTX:deadName}            |
      | version            | ${CTX:deadVersion}         |
      | template           | openai                     |
      | spec.context       | ${CTX:deadContext}         |
      | spec.upstream.url  | http://testbench:3099      |
      | accessControl.mode | allow_all                  |
    Then the response status code should be 201
    # The backend answers after 5 s, the provider gives up after 2 s.
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion              | ${CTX:gatewaySpecVersion}  |
      | name                    | ${CTX:slowName}            |
      | displayName             | ${CTX:slowName}            |
      | version                 | ${CTX:slowVersion}         |
      | template                | openai                     |
      | spec.context            | ${CTX:slowContext}         |
      | spec.upstream.url       | http://testbench:3000      |
      | accessControl.mode      | allow_all                  |
      | spec.resilience.timeout | 2s                         |
    Then the response status code should be 201
    When I create Budget from "resources/templates/budget.yaml" with values:
      | apiVersion          | ${CTX:budgetSpecVersion} |
      | name                | ${CTX:budgetName}         |
      | amount              | "0.01"                    |
      | period              | day                       |
      | action              | block                     |
      | spec.filters        | [{"type":"llmProvider","id":"${CTX:okName}"},{"type":"llmProvider","id":"${CTX:deadName}"},{"type":"llmProvider","id":"${CTX:slowName}"}] |
      | spec.limit.blockAt  | 10                        |
    Then the response status code should be 201
    When I send a "GET" request to the "policy-engine" service at "/config_dump" until lazy resource "${CTX:budgetName}" of type "Budget" is present
    Then the response status code should be 200
    # Every route is shown live by a failure, which is never counted: a response without token
    # usage would count as unpriced and blur what the scenario checks. The mock refuses a call
    # without its key with 401, nothing listens behind the dead provider, and the slow one times out.
    And I send a "POST" request to "${CTX:okContext}/openai-keyed/v1/chat-cached" until status 401 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "POST" request to "${CTX:deadContext}/openai/v1/chat-cached" until status 503 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 503
    When I send a "GET" request to "${CTX:slowContext}/delay/5" until it times out after "2" seconds with status 504
    # The failures changed nothing: the healthy provider's two successes spend $0.00175 and the
    # third call is refused.
    When I send a "POST" request to "${CTX:okContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:okContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:okContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "error.budgets[0].budget" should be "${CTX:budgetName}"
    # The refused provider is only one of the budget's: the others are refused with it.
    When I send a "POST" request to "${CTX:deadContext}/openai/v1/chat-cached" until status 429 with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the JSON response field "error.code" should be "900806"
    # The controller learns the spend on the next sync, so the read waits for it.
    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}" until the JSON field "status.currentPeriod.spent" is "0.00175"
    Then the response status code should be 200
    And the JSON response field "status.currentPeriod.unpricedRequests" should be "0"

  @BUDGET-036
  Scenario: A backend error behind an LLM proxy is passed on and charged on neither hop
    Given I generate a unique resource name from "bgt-perr-provider" and store it as "providerName"
    And I generate a unique API version from "bgt-perr" and store it as "providerVersion"
    And I generate a unique API context from "/bgt-perr" and store it as "providerContext"
    And I generate a unique resource name from "bgt-perr-proxy" and store it as "proxyName"
    And I generate a unique API version from "bgt-perr-proxy" and store it as "proxyVersion"
    And I generate a unique API context from "/bgt-perr-proxy" and store it as "proxyContext"
    And I generate a unique resource name from "bgt-perr" and store it as "budgetName"
    And I generate a unique resource name from "bgt-perr-script" and store it as "scriptId"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerName}        |
      | version            | ${CTX:providerVersion}     |
      | template           | openai                     |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3026/${CTX:testbenchPartition}/${CTX:scriptId} |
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
    And I send a "POST" request to "${CTX:proxyContext}/unknown-llm/v1/no-model-field" until status 404 and the response body contains "no script for" with body:
      """
      {"messages":[{"role":"user","content":"Hello"}]}
      """
    When I send a "PUT" request to the "fault-injection" service at "/test/scripts/${CTX:scriptId}" with body:
      """
      {"forwardPort": 3008, "steps": [{"status": 500}, {"status": 429}]}
      """
    Then the response status code should be 200
    When I send a "POST" request to "${CTX:proxyContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 500
    When I send a "POST" request to "${CTX:proxyContext}/openai/v1/chat-cached" with body:
      """
      {"model":"gpt-4o","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response status code should be 429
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
    Then the JSON response field "error.budgets[0].budget" should be "${CTX:budgetName}"
    # The controller learns the spend on the next sync, so the read waits for it.
    When I send a "GET" request to the "gateway-controller" service at "/budgets/${CTX:budgetName}" until the JSON field "status.currentPeriod.spent" is "0.00175"
    Then the response status code should be 200
    And the JSON response field "status.currentPeriod.unpricedRequests" should be "0"
