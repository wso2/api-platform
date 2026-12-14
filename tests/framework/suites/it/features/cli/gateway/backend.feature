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

@ap-cli-gateway @GWBE
Feature: ap CLI gateway apply for Backends
  As a CLI user
  I want to apply gateway-wide Backend definitions with the ap CLI
  So that I can create and change Backends without calling the management API myself

  # The CLI has no Backend commands besides apply, so each scenario reads the stored Backend
  # through the management API.
  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"
    And the "ap" CLI is available
    And the CLI uses the platform gateway as "backend-gw"

  @GWBE-013
  Scenario: A Backend is created and then updated with ap gateway apply
    Given I generate a unique resource name from "cli-backend" and store it as "backendName"
    When I apply Backend from "resources/templates/backend.yaml" through the CLI with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /v1                               |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the CLI command should succeed
    And the CLI output should contain "Backend applied successfully"
    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 200
    And the JSON response field "spec.basePath" should be "/v1"

    When I apply Backend from "resources/templates/backend.yaml" through the CLI with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /v2                               |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the CLI command should succeed
    And the CLI output should contain "Backend updated successfully"
    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 200
    And the JSON response field "spec.basePath" should be "/v2"

  # A valid apply comes first, so the refusal is not an apply that fails for every input.
  @GWBE-014 @type:negative
  Scenario: A Backend the gateway refuses is not applied, and the stored Backend keeps its base path
    Given I generate a unique resource name from "cli-backend-bad" and store it as "backendName"
    When I apply Backend from "resources/templates/backend.yaml" through the CLI with values:
      | apiVersion     | ${CTX:backendSpecVersion}         |
      | name           | ${CTX:backendName}                |
      | spec.basePath  | /v1                               |
      | spec.endpoints | [{"url":"http://testbench:3000"}] |
    Then the CLI command should succeed
    When I apply Backend from "resources/templates/backend.yaml" through the CLI with values:
      | apiVersion     | ${CTX:backendSpecVersion}                                           |
      | name           | ${CTX:backendName}                                                  |
      | spec.basePath  | /v2                                                                 |
      | spec.endpoints | [{"url":"http://testbench:3000"},{"url":"https://testbench:3001"}] |
    Then the CLI command should fail
    And the CLI error output should contain "it mixes https and http"
    When I get the Backend "${CTX:backendName}"
    Then the response status code should be 200
    And the JSON response field "spec.basePath" should be "/v1"
