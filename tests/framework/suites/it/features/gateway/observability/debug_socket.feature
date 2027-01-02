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

@GWDBG @debug-socket
Feature: Look inside a running gateway over its debug sockets
  As a gateway operator
  I want to change the log level, take profiles and read the loaded configuration of a running gateway
  So that I can investigate a problem without a restart that would clear it

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @GWDBG-001
  Scenario: The policy engine logs more detail until the level is reset
    Given I generate a unique value from "debug-before" and store it as "detailedName"
    And I generate a unique API context from "/debug-before" and store it as "detailedContext"
    And I generate a unique value from "debug-after" and store it as "quietName"
    And I generate a unique API context from "/debug-after" and store it as "quietContext"
    When I run the debug command "log-level set debug --for 10m" in the policy engine
    Then the debug command should print "Log level: debug until"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}           |
      | name                   | ${CTX:detailedName}                 |
      | spec.displayName       | ${CTX:detailedName}                 |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:detailedContext}              |
      | spec.upstream.main.url | http://testbench:3000/api/v2        |
      | spec.operations        | [{"method":"GET","path":"/health"}] |
    Then the response should be successful
    When I send a "GET" request to "${CTX:detailedContext}/health" until status 200
    Then the "gateway-runtime" service log event containing "${CTX:detailedContext}" should contain "level=DEBUG"
    When I run the debug command "log-level reset" in the policy engine
    Then the debug command should print "Log level: info (as configured)"
    When I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}           |
      | name                   | ${CTX:quietName}                    |
      | spec.displayName       | ${CTX:quietName}                    |
      | spec.version           | v1.0                                |
      | spec.context           | ${CTX:quietContext}                 |
      | spec.upstream.main.url | http://testbench:3000/api/v2        |
      | spec.operations        | [{"method":"GET","path":"/health"}] |
    Then the response should be successful
    When I send a "GET" request to "${CTX:quietContext}/health" until status 200
    Then the "gateway-runtime" service log event containing "${CTX:quietContext}" should not contain "level=DEBUG"

  @GWDBG-002
  Scenario: The gateway controller logs more detail until the level is reset
    Given I generate a unique value from "debug-before" and store it as "detailedRequest"
    And I generate a unique value from "debug-after" and store it as "quietRequest"
    When I run the debug command "log-level set debug" in the gateway controller
    Then the debug command should print "Log level: debug until"
    Given I set header "X-Correlation-ID" to "${CTX:detailedRequest}"
    When I send a "GET" request to the "gateway-controller" service at "/secrets"
    Then the response status should be 200
    And the "gateway-controller" service log event containing "${CTX:detailedRequest}" should contain "level=DEBUG"
    When I run the debug command "log-level reset" in the gateway controller
    Then the debug command should print "Log level: info (as configured)"
    Given I set header "X-Correlation-ID" to "${CTX:quietRequest}"
    When I send a "GET" request to the "gateway-controller" service at "/secrets"
    Then the response status should be 200
    And the "gateway-controller" service log event containing "${CTX:quietRequest}" should not contain "level=DEBUG"

  @GWDBG-003
  Scenario Outline: A changed log level ends by itself
    When I run the debug command "log-level set debug --for 3s" in the <process>
    Then the debug command should print "Log level: debug until"
    And the <process> should go back to its configured log level by itself

    Examples:
      | process            |
      | policy engine      |
      | gateway controller |

  @GWDBG-004 @type:negative
  Scenario Outline: A log level that cannot be used changes nothing
    Then the debug command "log-level set <arguments>" in the <process> should fail with "<message>"
    When I run the debug command "log-level get" in the <process>
    Then the debug command should print "Log level: info (as configured)"

    Examples:
      | process            | arguments      | message                             |
      | policy engine      | verbose        | must be debug, info, warn or error  |
      | policy engine      | debug --for 2h | must be a duration such as 15m      |
      | gateway controller | error          | must be at least as detailed as     |

  @GWDBG-005
  Scenario: Credentials stay out of the debug log and the config dumps
    Given I generate a unique value from "debug-credential" and store it as "apiName"
    And I generate a unique API context from "/debug-credential" and store it as "apiContext"
    And I generate a unique value from "policy-s3cret" and store it as "policyCredential"
    And I generate a unique value from "client-s3cret" and store it as "clientCredential"
    When I run the debug command "log-level set debug --for 10m" in the policy engine
    And I run the debug command "log-level set debug --for 10m" in the gateway controller
    And I create API from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                                                                                                                                                 |
      | name                   | ${CTX:apiName}                                                                                                                                                                            |
      | spec.displayName       | ${CTX:apiName}                                                                                                                                                                            |
      | spec.version           | v1.0                                                                                                                                                                                      |
      | spec.context           | ${CTX:apiContext}                                                                                                                                                                         |
      | spec.upstream.main.url | http://testbench:3000/api/v2                                                                                                                                                              |
      | spec.operations        | [{"method":"GET","path":"/health","policies":[{"name":"set-headers","version":"v1","params":{"request":{"headers":[{"name":"x-backend-key","value":"${CTX:policyCredential}"}]}}}]}]       |
    Then the response should be successful
    And the "gateway-controller" log since the latest request should contain "level=DEBUG"
    Given I set header "X-Client-Key" to "${CTX:clientCredential}"
    When I send a "GET" request to "${CTX:apiContext}/health" until status 200
    Then the "gateway-runtime" log since the latest request should contain "x-client-key"
    And the "gateway-runtime" service log event containing "${CTX:apiContext}" should contain "level=DEBUG"
    And the "gateway-runtime" service logs should not contain "${CTX:clientCredential}"
    And the "gateway-runtime" service logs should not contain "${CTX:policyCredential}"
    And the config dump of the policy engine should contain "${CTX:apiContext}" and mask "${CTX:policyCredential}"
    And the config dump of the gateway controller should contain "${CTX:apiContext}" and mask "${CTX:policyCredential}"

  @GWDBG-006
  Scenario Outline: Profiles come over a socket only the gateway's user can open
    Then only the user of the <process> should be able to open its debug socket
    And the <process> should return a heap profile
    And the <process> should return a goroutine profile

    Examples:
      | process            |
      | policy engine      |
      | gateway controller |
