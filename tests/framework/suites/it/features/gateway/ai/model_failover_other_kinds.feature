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

@model-failover-other-kinds
Feature: Failover on a kind that is not an LlmProxy
  Applicability is decided by whether a target RESOLVES, not by a list of permitted kinds.
  On an LlmProxy a target's provider names an alias from the proxy's providers list; on a
  RestApi it names an upstreamDefinition. Name them the same and the policy block is byte-for-byte
  identical - only the wrapper around it differs, because that is each kind's own
  attachment schema and not part of the failover configuration.

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  Scenario: The same failover configuration behaves the same on a RestApi
    # The dead upstream here REFUSES rather than failing DNS, and that difference is the
    # point rather than an incidental choice. A RestApi has no loopback hop: Envoy answers
    # an unresolvable host locally with no_healthy_upstream, which is terminal, and no
    # failover occurs. On an LlmProxy the same name fails on the provider's inner route and
    # returns a retriable 503. A refused connection is retriable on both, so it is the
    # failure mode that lets one configuration be compared across the two kinds at all.
    #
    # The two definitions carry DIFFERENT basePaths deliberately. Selecting the fallback
    # cluster and sending it the fallback's own base path are separate mechanisms: the
    # first is Envoy's priority_group and was always kind-agnostic, the second runs in the
    # per-attempt upstream filter chain. That chain used to be built for an LlmProxy only,
    # so a RestApi fallback was reached but served on the PRIMARY's base path - a 200 from
    # the wrong resource, with no error anywhere. Give both definitions the same basePath
    # and this scenario passes either way, which is exactly why it must not.
    Given I generate a unique resource name from "rest-failover" and store it as "apiName"
    And I generate a unique API version from "rest-failover" and store it as "apiVersion"
    And I generate a unique API context from "/rest-failover" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion}                                                                                                                                              |
      | name                     | ${CTX:apiName}                                                                                                                                                         |
      | spec.displayName         | ${CTX:apiName}                                                                                                                                                         |
      | spec.version             | ${CTX:apiVersion}                                                                                                                                                      |
      | spec.context             | ${CTX:apiContext}/$version                                                                                                                                             |
      | spec.upstreamDefinitions | [{"name":"primary","basePath":"/rest-dead-upstream","upstreams":[{"url":"http://testbench:9998"}]},{"name":"alive","basePath":"/rest-alive-upstream","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream.main.ref   | primary                                                                                                                                                                |
      | spec.operations          | [{"method":"POST","path":"/chat/completions","policies":[{"name":"model-failover","version":"v0","params":{"suspendDuration":0,"targets":[{"model":"gpt-4o","fallbacks":[{"model":"claude-sonnet-4-5-20250929","provider":"alive"}]}]}}]}] |
    Then the response should be successful

    # Identical outcome to the LlmProxy scenarios: the first target refuses, the second
    # answers, and the client sees one success after two attempts.
    When I set header "Content-Type" to "application/json"
    And I send a "POST" request to "${CTX:apiContext}/${CTX:apiVersion}/chat/completions" until status 200 with body:
      """
      {"model": "gpt-4o", "messages": [{"role": "user", "content": "Hello"}]}
      """
    Then the response status code should be 200
    And the response header "x-envoy-attempt-count" should be "2"
    And the response body should contain "/rest-alive-upstream"

    When I delete the API "${CTX:apiName}"
    Then the response should be successful

  Scenario: A model-less request on a RestApi is re-attempted onto the fallback's own resource
    # FR-030b says a policy that cannot steer a request must be inert. Only half of that holds,
    # and this scenario measures the other half on a RestApi. FR-060 makes the POLICY publish
    # nothing for a body that names no model, but the ROUTE still carries the cluster specifier
    # and the retry policy, so the request is re-attempted anyway. model_failover_chain.feature
    # measures that on an LlmProxy, where attempt 2 is byte-identical to attempt 1 and the
    # re-attempt therefore reads as a rescue.
    #
    # On a RestApi it is NOT byte-identical, which is why the measurement has to exist for this
    # kind separately. The engine re-points every attempt at the serving cluster's own basePath
    # before that attempt's chain runs, whether or not any policy asked for it, so the fallback
    # answers on ITS resource and not the primary's. A request that named no model is served a
    # DIFFERENT resource than the one it addressed - ungraded, with no suspension and no
    # exhaustion error, because the policy stayed inert throughout.
    #
    # Pinned rather than fixed, for the reason the LlmProxy scenario records: the same re-attempt
    # also rescues a request whose primary is merely down, and the one lever that would stop the
    # fan-out, x-envoy-max-retries: 0, would remove both at once.
    Given I generate a unique resource name from "rest-modelless" and store it as "mlName"
    And I generate a unique API version from "rest-modelless" and store it as "mlVersion"
    And I generate a unique API context from "/rest-modelless" and store it as "mlContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion}                                                                                                                                              |
      | name                     | ${CTX:mlName}                                                                                                                                                          |
      | spec.displayName         | ${CTX:mlName}                                                                                                                                                          |
      | spec.version             | ${CTX:mlVersion}                                                                                                                                                       |
      | spec.context             | ${CTX:mlContext}/$version                                                                                                                                              |
      | spec.upstreamDefinitions | [{"name":"primary","basePath":"/rest-dead-upstream","upstreams":[{"url":"http://testbench:9998"}]},{"name":"alive","basePath":"/rest-alive-upstream","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream.main.ref   | primary                                                                                                                                                                |
      | spec.operations          | [{"method":"POST","path":"/chat/completions","policies":[{"name":"model-failover","version":"v0","params":{"suspendDuration":0,"targets":[{"model":"gpt-4o","fallbacks":[{"model":"claude-sonnet-4-5-20250929","provider":"alive"}]}]}}]}] |
    Then the response should be successful

    When I set header "Content-Type" to "application/json"
    And I send a "POST" request to "${CTX:mlContext}/${CTX:mlVersion}/chat/completions" until status 200 with body:
      """
      {"prompt": "no model key at all"}
      """
    Then the response status code should be 200
    And the response header "x-envoy-attempt-count" should be "2"
    And the response body should contain "/rest-alive-upstream"

    When I delete the API "${CTX:mlName}"
    Then the response should be successful

    # CONTROL. The same two definitions and the same request with NO failover policy attached.
    # This is what "behaves the same as without failover" would have to mean, and it does not.
    Given I generate a unique resource name from "rest-nofailover" and store it as "nfName"
    And I generate a unique API version from "rest-nofailover" and store it as "nfVersion"
    And I generate a unique API context from "/rest-nofailover" and store it as "nfContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion}                                                                                                                                              |
      | name                     | ${CTX:nfName}                                                                                                                                                          |
      | spec.displayName         | ${CTX:nfName}                                                                                                                                                          |
      | spec.version             | ${CTX:nfVersion}                                                                                                                                                       |
      | spec.context             | ${CTX:nfContext}/$version                                                                                                                                              |
      | spec.upstreamDefinitions | [{"name":"primary","basePath":"/rest-dead-upstream","upstreams":[{"url":"http://testbench:9998"}]},{"name":"alive","basePath":"/rest-alive-upstream","upstreams":[{"url":"http://testbench:3000"}]}] |
      | spec.upstream.main.ref   | primary                                                                                                                                                                |
      | spec.operations          | [{"method":"POST","path":"/chat/completions"}]                                                                                                                         |
    Then the response should be successful

    When I set header "Content-Type" to "application/json"
    And I send a "POST" request to "${CTX:nfContext}/${CTX:nfVersion}/chat/completions" until status 503 with body:
      """
      {"prompt": "no model key at all"}
      """
    Then the response status code should be 503
    And the response should report one upstream attempt

    When I delete the API "${CTX:nfName}"
    Then the response should be successful
