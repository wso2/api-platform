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

@ap-cli-gateway @BUDGET
Feature: ap CLI budget commands
  As a CLI user
  I want to manage budgets on the gateway
  So that I can cap AI cost without calling the management API myself

  Background:
    Given the "ap" CLI is available
    And the CLI uses the platform gateway as "budget-gw"

  # The filter matches a group nobody has, so the budget never touches other scenarios' traffic.
  @BUDGET-038
  Scenario: A budget is applied, listed, read, checked and deleted with the ap CLI
    Given I generate a unique resource name from "cli-budget" and store it as "budgetName"
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion   | ${CTX:budgetSpecVersion} |
      | name         | ${CTX:budgetName}        |
      | amount       | "500.00"                 |
      | period       | month                    |
      | action       | block                    |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the CLI command should succeed
    And the CLI output should contain "Budget applied successfully"
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion   | ${CTX:budgetSpecVersion} |
      | name         | ${CTX:budgetName}        |
      | amount       | "650.00"                 |
      | period       | month                    |
      | action       | block                    |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the CLI command should succeed
    And the CLI output should contain "Budget updated successfully"
    When I run ap with arguments "gateway budget list"
    Then the CLI command should succeed
    And the CLI output should contain "${CTX:budgetName}"
    And the CLI output should contain "650.00"
    When I run ap with arguments "gateway budget get --id ${CTX:budgetName}"
    Then the CLI command should succeed
    And the CLI output should contain "kind: Budget"
    And the CLI output should not contain "currentPeriod"
    When I run ap with arguments "gateway budget usage --id ${CTX:budgetName}"
    Then the CLI command should succeed
    And the CLI output should contain "periodStart"
    When I run ap with arguments "gateway budget delete --id ${CTX:budgetName}"
    Then the CLI command should succeed
    When I run ap with arguments "gateway budget get --id ${CTX:budgetName}"
    Then the CLI command should fail
    And the CLI error output should contain "Budget not found"

  # The next three show what a refused apply leaves behind: nothing, or the budget as it was. Each
  # applies a valid budget first, so the refusal is not an apply that fails for every input.
  @BUDGET-039 @type:negative
  Scenario: A budget with an invalid amount is refused and the stored budget keeps its amount
    Given I generate a unique resource name from "cli-budget-bad" and store it as "budgetName"
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion   | ${CTX:budgetSpecVersion}                                                                     |
      | name         | ${CTX:budgetName}                                                                            |
      | amount       | "500.00"                                                                                     |
      | period       | month                                                                                        |
      | action       | block                                                                                        |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the CLI command should succeed
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion   | ${CTX:budgetSpecVersion}                                                                     |
      | name         | ${CTX:budgetName}                                                                            |
      | amount       | "-5"                                                                                         |
      | period       | month                                                                                        |
      | action       | block                                                                                        |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the CLI command should fail
    And the CLI error output should contain "Amount is invalid"
    When I run ap with arguments "gateway budget get --id ${CTX:budgetName}"
    Then the CLI command should succeed
    And the CLI output should contain "500.00"

  @BUDGET-040 @type:negative
  Scenario: A budget whose name is not a valid handle is refused and nothing is stored
    Given I generate a unique resource name from "cli-budget-name" and store it as "budgetName"
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion   | ${CTX:budgetSpecVersion}                                                                     |
      | name         | ${CTX:budgetName}                                                                            |
      | amount       | "500.00"                                                                                     |
      | period       | month                                                                                        |
      | action       | block                                                                                        |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the CLI command should succeed
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion   | ${CTX:budgetSpecVersion}                                                                     |
      | name         | ${CTX:budgetName}_BAD                                                                        |
      | amount       | "500.00"                                                                                     |
      | period       | month                                                                                        |
      | action       | block                                                                                        |
      | spec.filters | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
    Then the CLI command should fail
    And the CLI error output should contain "Name is invalid"
    When I run ap with arguments "gateway budget list"
    Then the CLI command should succeed
    And the CLI output should contain "${CTX:budgetName}"
    And the CLI output should not contain "${CTX:budgetName}_BAD"

  @BUDGET-041 @type:negative
  Scenario: A budget whose key another budget uses is refused and nothing is stored
    Given I generate a unique resource name from "cli-budget-key1" and store it as "budgetName"
    And I generate a unique resource name from "cli-budget-key2" and store it as "otherName"
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion     | ${CTX:budgetSpecVersion}                                                                     |
      | name           | ${CTX:budgetName}                                                                            |
      | amount         | "500.00"                                                                                     |
      | period         | month                                                                                        |
      | action         | block                                                                                        |
      | spec.filters   | [{"type":"attribute","expression":"'${CTX:budgetName}' in request.Auth.Claims[\"groups\"]"}] |
      | spec.budgetKey | ${CTX:budgetName}-key                                                                        |
    Then the CLI command should succeed
    When I apply Budget from "resources/templates/budget.yaml" through the CLI with values:
      | apiVersion     | ${CTX:budgetSpecVersion}                                                                    |
      | name           | ${CTX:otherName}                                                                            |
      | amount         | "500.00"                                                                                    |
      | period         | month                                                                                       |
      | action         | block                                                                                       |
      | spec.filters   | [{"type":"attribute","expression":"'${CTX:otherName}' in request.Auth.Claims[\"groups\"]"}] |
      | spec.budgetKey | ${CTX:budgetName}-key                                                                       |
    Then the CLI command should fail
    And the CLI error output should contain "Budget key is already in use"
    When I run ap with arguments "gateway budget get --id ${CTX:budgetName}"
    Then the CLI command should succeed
    And the CLI output should contain "${CTX:budgetName}"
    When I run ap with arguments "gateway budget get --id ${CTX:otherName}"
    Then the CLI command should fail
    And the CLI error output should contain "Budget not found"
