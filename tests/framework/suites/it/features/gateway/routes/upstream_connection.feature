# --------------------------------------------------------------------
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
# KIND, either express or implied. See the License for the
# specific language governing permissions and limitations
# under the License.
# --------------------------------------------------------------------

@UPCONN
Feature: Upstream connections
  As a gateway operator
  I want the router to look after the connections it keeps open to backends
  So that a request is not sent on a connection that the network has already dropped

  # testbench:3002 is this feature's own upstream in its block: the router names the cluster
  # after the host and port, so its settings and counters belong to these scenarios only.

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"
    And I generate a unique value from "upstream-connection" and store it as "apiName"
    And I generate a unique API context from "/upstream-connection" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}       |
      | name                   | ${CTX:apiName}                  |
      | spec.displayName       | ${CTX:apiName}                  |
      | spec.version           | v1.0                            |
      | spec.context           | ${CTX:apiContext}/$version      |
      | spec.upstream.main.url | http://testbench:3002           |
      | spec.operations        | [{"method":"GET","path":"/json"}] |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/v1.0/json" until status 200

  @UPCONN-001
  Scenario: Backend connections use TCP keepalive by default
    When I send a "GET" request to the "envoy-admin" service at "/config_dump?resource=dynamic_active_clusters&name_regex=upstream_main_testbench_3002"
    Then the response status code should be 200
    And the response body should match pattern "keepalive_time\W+60\b"
    And the response body should match pattern "keepalive_interval\W+10\b"
    And the response body should match pattern "keepalive_probes\W+3\b"
    When I delete the API "${CTX:apiName}"
    Then the response should be successful

  @UPCONN-002
  Scenario: The router closes a backend connection that stays idle for the pool idle timeout
    # The backend keeps idle connections for 120s, so only the router can close one here.
    When I send a "GET" request to the "envoy-admin" service at "/stats?filter=upstream_main_testbench_3002.upstream_cx_idle_timeout" until the response body does not contain "upstream_cx_idle_timeout: 0"
    Then the response body should match pattern "upstream_cx_idle_timeout: [1-9]"
    When I send a "GET" request to "${CTX:apiContext}/v1.0/json"
    Then the response status code should be 200
    When I delete the API "${CTX:apiName}"
    Then the response should be successful
