# Copyright (c) 2027, Choreo Labs LLC. (https://choreolabs.com).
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

# The scenarios stop the gateway runtime, so they run in a block whose other runners never run at
# the same time.
@GWSHUT
Feature: Graceful shutdown of the gateway runtime
  As a platform operator
  I want the gateway runtime to ask clients to close their connections before it stops
  So that a rolling restart or a pod eviction does not cut them off

  The block sets the shortest wait at shutdown to 2 seconds and keeps the default longest one, 20.

  @GWSHUT-001
  Scenario: Every kept-alive connection is asked to close before the runtime stops
    Given I authenticate using basic auth as "admin"
    And I generate a unique value from "gw-shutdown-api" and store it as "apiName"
    And I generate a unique API context from "/gw-shutdown" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}            |
      | name                   | ${CTX:apiName}                       |
      | spec.displayName       | ${CTX:apiName}                       |
      | spec.version           | v1.0                                 |
      | spec.context           | ${CTX:apiContext}/$version           |
      | spec.upstream.main.url | http://testbench:3002                |
      | spec.operations        | [{"method":"GET","path":"/health"}]  |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/v1.0/health" until status 200
    When I stop the gateway service "gateway-runtime" while 10 kept-alive HTTPS connections for "localhost" keep sending GET requests to "${CTX:apiContext}/v1.0/health"
    Then the gateway should have asked every one of those connections to close
    When I start the gateway service "gateway-runtime"
    And I send a "GET" request to the gateway runtime health path "/_gateway-health/ready" until status 200
    And I send a "GET" request to "${CTX:apiContext}/v1.0/health" until status 200

  @GWSHUT-002
  Scenario: A request that outlasts the shortest wait is answered before the runtime stops
    Given I authenticate using basic auth as "admin"
    And I generate a unique value from "gw-shutdown-slow-api" and store it as "apiName"
    And I generate a unique API context from "/gw-shutdown-slow" and store it as "apiContext"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                         |
      | name                   | ${CTX:apiName}                                                    |
      | spec.displayName       | ${CTX:apiName}                                                    |
      | spec.version           | v1.0                                                              |
      | spec.context           | ${CTX:apiContext}/$version                                        |
      | spec.upstream.main.url | http://testbench:3000                                             |
      | spec.operations        | [{"method":"GET","path":"/get"},{"method":"GET","path":"/delay/4"}] |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/v1.0/get" until status 200
    When I stop the gateway service "gateway-runtime" while a GET request to "${CTX:apiContext}/v1.0/delay/4" for "localhost" is running
    Then the response status code should be 200
    When I start the gateway service "gateway-runtime"
    And I send a "GET" request to the gateway runtime health path "/_gateway-health/ready" until status 200
    And I send a "GET" request to "${CTX:apiContext}/v1.0/get" until status 200
