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

@model-failover-verdict-sink
Feature: Grading a post-commitment failure without the collector
  The gateway has two access-log sinks and installs exactly one. When analytics or traffic
  logging is on, failover grading rides the collector's sink, which is filtered by PATH. When
  neither is on, the gateway emits a failover-only sink filtered by RESPONSE FLAG instead, so a
  deployment that never enables analytics can still suspend a provider that truncates every
  stream (FR-030o).

  Every other block in this suite runs with analytics enabled, because the shared
  gateway-analytics overlay turns it on for every platform-gateway component. This block disables
  it, and is the only place the second sink is exercised at all.

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  Scenario: A truncated stream suspends its target when only the failover sink exists
    # Deliberately a ONE-member chain. Nothing here is testing chain traversal — that is covered
    # at length in model_failover_chain.feature — and a single member makes the assertion depend
    # on the verdict and nothing else: the response phase cannot grade a truncation (headers said
    # 200, FR-030n), there is no later attempt to infer a failure from, so the ONLY thing that can
    # suspend this member is a verdict arriving off the access-log stream.
    Given I generate a unique resource name from "sink-vendor" and store it as "vendorName"
    And I generate a unique API version from "sink-vendor" and store it as "vendorVersion"
    And I generate a unique API context from "/sink-vendor" and store it as "vendorContext"
    When I create LLM provider from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}            |
      | name               | ${CTX:vendorName}                    |
      | displayName        | ${CTX:vendorName}                    |
      | version            | ${CTX:vendorVersion}                 |
      | template           | openai                               |
      | spec.context       | ${CTX:vendorContext}                 |
      | spec.upstream.url  | http://testbench:3030/sink-upstream  |
      | accessControl.mode | allow_all                            |
    Then the response should be successful

    # One failure suspends, and the window is long enough that it cannot expire mid-scenario.
    Given I generate a unique resource name from "sink-proxy" and store it as "proxyName"
    And I generate a unique API version from "sink-proxy" and store it as "proxyVersion"
    And I generate a unique API context from "/sink-proxy" and store it as "proxyContext"
    When I create LLM proxy from "resources/templates/llm-proxy.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                                                                                                                              |
      | name                   | ${CTX:proxyName}                                                                                                                                                       |
      | displayName            | ${CTX:proxyName}                                                                                                                                                       |
      | version                | ${CTX:proxyVersion}                                                                                                                                                    |
      | context                | ${CTX:proxyContext}                                                                                                                                                    |
      | provider.id            | ${CTX:vendorName}                                                                                                                                                      |
      | spec.providers         | [{"id":"${CTX:vendorName}","isPrimary":true}]                                                                                                                          |
      | spec.operationPolicies | [{"name":"model-failover","version":"v0","paths":[{"path":"/chat/completions","methods":["POST"],"params":{"suspendDuration":300,"suspendAfterFailures":1,"targets":[{"model":"gpt-4o"}]}}]}] |
    Then the response should be successful

    # Warm up FIRST, and the scenario does not work without it. suspendAfterFailures is 1 over a
    # one-member chain, so the truncation below is single-shot: it suspends the only member for
    # 300s, and any poll after it is answered 960100 rather than a cut-off body. A request that
    # merely arrives before the route has propagated would therefore burn the one chance. This
    # step waits for the route to be live, and records nothing against health — a streamed
    # response is provisional, so the response phase banks no success either way (FR-030p).
    When I set header "Content-Type" to "application/json"
    And I set header "x-stream-fault" to "plain"
    And I send a "POST" request to "${CTX:proxyContext}/chat/completions" until status 200 with body:
      """
      {"model": "gpt-4o", "messages": [{"role": "user", "content": "Warm up"}]}
      """
    Then the response status code should be 200

    # The stream commits 200 and then dies mid-body: invisible to every phase the policy runs in.
    When I set header "x-stream-fault" to "truncate"
    And I send a "POST" request to "${CTX:proxyContext}/chat/completions" until the response body is cut off with body:
      """
      {"model": "gpt-4o", "messages": [{"role": "user", "content": "Hello"}]}
      """
    Then the response status code should be 200
    And the response body should have been cut off

    # THE ASSERTION. The verdict rides the flag-filtered sink a moment later and charges the
    # truncation to gpt-4o, which suspends it. With the only member out, the policy answers
    # without attempting anything. If the second sink were never emitted — the branch this block
    # exists to reach — no verdict would arrive, the member would stay healthy, and this poll
    # would keep being served 200 until it gives up.
    When I set header "x-stream-fault" to "plain"
    And I send a "POST" request to "${CTX:proxyContext}/chat/completions" until status 503 with body:
      """
      {"model": "gpt-4o", "messages": [{"role": "user", "content": "Hello"}]}
      """
    Then the response status code should be 503
    And the response body should contain "960100"

    When I delete the LLM proxy "${CTX:proxyName}"
    Then the response should be successful
    When I delete the LLM provider "${CTX:vendorName}"
    Then the response should be successful
