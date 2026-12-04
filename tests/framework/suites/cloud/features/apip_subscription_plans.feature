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
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.
# --------------------------------------------------------------------

@apip-cloud
Feature: APIP cloud subscription plan conditions
  As an APIP cloud administrator
  I want my subscription plans to keep their conditions, and the plans I had before to keep working
  So that subscribers get the limits I set, whichever console or client saved the plan

  # Scenarios PLANS (scenarios/cloud/PLANS.yaml). The plan API's rules are tested on-premises
  # (SUBPLAN); these check that the cloud's databases and managed portal hold them.

  @ID_APIP_PLANS_001
  Scenario: A plan with conditions is stored and read back with them, and its limits show the request-count windows
    Given I obtain an APIP cloud console token
    When I create a synthetic subscription plan with:
      | description | Requests per minute and per day, and regions |
      | conditions  | [{"type":"request-count","params":{"limits":[{"count":100,"timeUnit":"MINUTE"},{"count":5000,"timeUnit":"DAY"}]}},{"id":"region-limit","type":"custom","params":{"regions":["eu","us"]}}] |
    Then the cloud API response status code should be 201
    When I read the synthetic subscription plan
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | description | Requests per minute and per day, and regions |
      | conditions  | [{"id":"requests","type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"},{"count":5000,"timeAmount":1,"timeUnit":"DAY"}],"onExceed":"reject"}},{"id":"region-limit","type":"custom","params":{"regions":["eu","us"]}}] |
      | limits      | [{"limitCount":100,"limitType":"REQUEST_COUNT","stopOnQuotaReach":true,"timeAmount":1,"timeUnit":"MINUTE"},{"limitCount":5000,"limitType":"REQUEST_COUNT","stopOnQuotaReach":true,"timeAmount":1,"timeUnit":"DAY"}] |

  @ID_APIP_PLANS_002
  Scenario: Every plan of the organisation, including those saved before plans had conditions, lists its request limits as its request-count condition
    Given I obtain an APIP cloud console token
    Then every subscription plan of the organisation should list its request limits as the windows of its request-count condition

  @ID_APIP_PLANS_003
  Scenario: A plan saved with request limits by an older client gets a request-count condition, and limits sent later keep its other conditions
    Given I obtain an APIP cloud console token
    When I create a synthetic subscription plan with:
      | limits | [{"limitType":"REQUEST_COUNT","timeUnit":"HOUR","limitCount":1000}] |
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | conditions | [{"id":"requests","type":"request-count","params":{"limits":[{"count":1000,"timeAmount":1,"timeUnit":"HOUR"}],"onExceed":"reject"}}] |
    When I update the synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":1000,"timeUnit":"HOUR"}]}},{"id":"region-limit","type":"custom","params":{"regions":["eu"]}}] |
    Then the cloud API response status code should be 200
    When I update the synthetic subscription plan with:
      | limits | [{"limitType":"REQUEST_COUNT","timeUnit":"MINUTE","limitCount":20}] |
    Then the cloud API response status code should be 200
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | conditions | [{"id":"requests","type":"request-count","params":{"limits":[{"count":20,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}},{"id":"region-limit","type":"custom","params":{"regions":["eu"]}}] |
      | limits     | [{"limitCount":20,"limitType":"REQUEST_COUNT","stopOnQuotaReach":true,"timeAmount":1,"timeUnit":"MINUTE"}] |

  @ID_APIP_PLANS_004 @type:negative
  Scenario: A plan sent with both conditions and request limits is refused and nothing is stored
    Given I obtain an APIP cloud console token
    When I try to create a synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":10,"timeUnit":"MINUTE"}]}}] |
      | limits     | [{"limitType":"REQUEST_COUNT","timeUnit":"MINUTE","limitCount":10}]                  |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "VALIDATION_FAILED"
    When I read the synthetic subscription plan
    Then the cloud API response status code should be 404
    # The positive control: the same plan with conditions alone is stored
    When I create a synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":10,"timeUnit":"MINUTE"}]}}] |
    Then the cloud API response status code should be 201

  @ID_APIP_PLANS_005
  Scenario: A consumer subscribes on the managed API Portal with a plan that has conditions
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":100,"timeUnit":"MINUTE"}]}},{"id":"region-limit","type":"custom","params":{"regions":["eu","us"]}}] |
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And the publication of the synthetic REST API should offer the synthetic subscription plan
    And I sign in to the managed API Portal as the consumer
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    Then the cloud API response status code should be 201
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
