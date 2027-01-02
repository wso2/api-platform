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
@RTRDBG @router-debug
Feature: Look inside a running Router with envoy-debug
  As a gateway operator
  I want to change the log level, take heap dumps and read the configuration of a running Router
  So that I can investigate a problem without a restart that would clear it

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @RTRDBG-001
  Scenario: The Router logs more detail until the level is reset
    Given I generate a unique value from "router-debug" and store it as "apiName"
    And I generate a unique API context from "/router-debug" and store it as "apiContext"
    And I generate a unique value from "client-s3cret" and store it as "clientCredential"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}           |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}                   |
      | spec.upstream.main.url | http://testbench:3000/api/v2        |
      | spec.operations        | [{"method":"GET","path":"/health"}] |
    Then the response should be successful
    And I send a "GET" request to "${CTX:apiContext}/health" until status 200
    When I run envoy-debug "log-level set debug --for 10m"
    Then envoy-debug should print "Log level: info, changed until"
    Given I set header "X-Client-Key" to "${CTX:clientCredential}"
    When I send a "GET" request to "${CTX:apiContext}/health?level=debug" until status 200
    Then the "gateway-runtime" log since the latest request should contain "[debug][connection]"
    And the "gateway-runtime" log since the latest request should contain "${CTX:apiContext}/health?level=debug"
    And the "gateway-runtime" service logs should not contain "${CTX:clientCredential}"
    When I run envoy-debug "log-level reset"
    Then envoy-debug should print "Log level: info (as Envoy started)"
    When I send a "GET" request to "${CTX:apiContext}/health?level=info" until status 200
    Then the "gateway-runtime" log since the latest request should contain "${CTX:apiContext}/health?level=info"
    And the "gateway-runtime" log since the latest request should not contain "[debug]"

  @RTRDBG-002
  Scenario: A logger that prints request headers has to be allowed
    Given I generate a unique value from "router-debug-headers" and store it as "apiName"
    And I generate a unique API context from "/router-debug-headers" and store it as "apiContext"
    And I generate a unique value from "client-header" and store it as "clientHeader"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}           |
      | name                   | ${CTX:apiName}                      |
      | spec.displayName       | ${CTX:apiName}                      |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:apiContext}                   |
      | spec.upstream.main.url | http://testbench:3000/api/v2        |
      | spec.operations        | [{"method":"GET","path":"/health"}] |
    Then the response should be successful
    And envoy-debug "log-level set debug --loggers http" should fail with "Add --allow-sensitive"
    When I run envoy-debug "log-level set debug --loggers http --allow-sensitive --for 10m"
    Then envoy-debug should print "debug: http"
    Given I set header "X-Client-Key" to "${CTX:clientHeader}"
    When I send a "GET" request to "${CTX:apiContext}/health" until status 200
    Then the "gateway-runtime" log since the latest request should contain "${CTX:clientHeader}"

  @RTRDBG-003
  Scenario: A changed log level ends by itself
    When I run envoy-debug "log-level set debug --for 3s"
    Then envoy-debug should print "Log level: info, changed until"
    And the Router should go back to the log level it started with by itself

  @RTRDBG-004 @type:negative
  Scenario Outline: A log level that cannot be used changes nothing
    Then envoy-debug "log-level set <arguments>" should fail with "<message>"
    When I run envoy-debug "log-level get"
    Then envoy-debug should print "Log level: info (as Envoy started)"

    Examples:
      | arguments      | message                                               |
      | verbose        | there is no log level                                 |
      | debug --for 2h | must be a duration such as 15m                        |
      | info           | must be more detailed than the one Envoy started with |

  @RTRDBG-005
  Scenario Outline: Heap dumps come from the running Router
    Then envoy-debug "get <page>" should return a complete gzip file

    Examples:
      | page            |
      | /heap_dump      |
      | /peak_heap_dump |

  @RTRDBG-006 @type:negative
  Scenario Outline: The admin port refuses what is for the socket only
    When I send a "GET" request to the "envoy-admin" service at "/clusters"
    Then the response status should be 200
    When I send a "<method>" request to the "envoy-admin" service at "<page>"
    Then the response status should be 403

    Examples:
      | method | page                 |
      | POST   | /logging             |
      | POST   | /logging?level=debug |
      | GET    | /heap_dump           |
      | GET    | /peak_heap_dump      |

  @RTRDBG-007
  Scenario: The config dump masks a header value a route matches on
    Given I generate a unique value from "router-debug-config" and store it as "apiName"
    And I generate a unique API context from "/router-debug-config" and store it as "apiContext"
    And I generate a unique value from "tenant-s3cret" and store it as "tenantKey"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                                                                                                                                 |
      | name                   | ${CTX:apiName}                                                                                                                                                            |
      | spec.displayName       | ${CTX:apiName}                                                                                                                                                            |
      | spec.version           | v1.0                                                                                                                                                                      |
      | spec.context           | ${CTX:apiContext}                                                                                                                                                         |
      | spec.upstream.main.url | http://testbench:3000/api/v2                                                                                                                                              |
      | spec.operations        | [{"match":{"method":"GET","path":{"type":"Exact","value":"/health"},"headers":[{"name":"X-Tenant-Key","type":"Exact","value":"${CTX:tenantKey}"}]}}]                     |
    Then the response should be successful
    Given I set header "X-Tenant-Key" to "${CTX:tenantKey}"
    When I send a "GET" request to "${CTX:apiContext}/health" until status 200
    Then the Router's config dump should contain "${CTX:apiContext}" and mask "${CTX:tenantKey}"
