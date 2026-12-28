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

@apip-cloud @PLANS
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
    # The positive control: the same plan with conditions alone is stored, and reads back
    When I create a synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":10,"timeUnit":"MINUTE"}]}}] |
    Then the cloud API response status code should be 201
    When I read the synthetic subscription plan
    Then the cloud API response status code should be 200

  @ID_APIP_PLANS_005 @ID_APIP_PLANS_011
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
    # The managed API Portal's copy of the plan holds its conditions (its database has the conditions table)
    When the consumer sends a "GET" request to "/subscription-plans/${CTX:cloudSubscriptionPlanID}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "conditions" should hold 2 items
    And the cloud API response's "conditions" item with "id" "requests" should report:
      | type   | request-count                                                                        |
      | params | {"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"} |
    And the cloud API response's "conditions" item with "id" "region-limit" should report:
      | type   | custom                    |
      | params | {"regions":["eu","us"]}   |
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    Then the cloud API response status code should be 201
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200

  @ID_APIP_PLANS_006
  Scenario: The managed gateway rejects a subscriber's requests over the plan's request-count condition with 429
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I find an active managed API Portal
    And I create a synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":3,"timeUnit":"MINUTE"}]}}] |
    And I create a synthetic REST API in the APIP test project with:
      | policies          | [{"name":"subscription-validation","version":"v1","params":{}}] |
      | subscriptionPlans | [{"id":"${CTX:cloudSubscriptionPlanID}"}]                       |
    And I deploy the synthetic REST API to the active gateway
    And the synthetic REST API deployment should become DEPLOYED
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 200
    # v1 counts per gateway replica, so the 429 comes once every replica serving the API has counted 3
    Then I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 429

  @ID_APIP_PLANS_007
  Scenario: Deprecating a plan keeps its conditions, can't be edited, deprecating it again changes nothing, and an unused plan can be deleted
    Given I obtain an APIP cloud console token
    And I create a synthetic subscription plan with:
      | description | Deprecated in this scenario |
      | conditions  | [{"type":"request-count","params":{"limits":[{"count":10,"timeUnit":"MINUTE"}]}}] |
    When I deprecate the synthetic subscription plan
    Then the cloud API response status code should be 200
    When I read the synthetic subscription plan
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | deprecated  | true                        |
      | description | Deprecated in this scenario |
    And the cloud API response field "deprecatedAt" should match "^20[0-9]{2}-"
    And the cloud API response should report:
      | conditions | [{"id":"requests","type":"request-count","params":{"limits":[{"count":10,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}}] |
    And I remember the cloud API response field "deprecatedAt" as "firstDeprecatedAt"
    When I update the synthetic subscription plan with:
      | description | Changed after deprecation |
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_DEPRECATED"
    When I deprecate the synthetic subscription plan
    Then the cloud API response status code should be 200
    # The second deprecation leaves the plan as the first one left it
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | deprecated   | true                        |
      | deprecatedAt | ${CTX:firstDeprecatedAt}    |
      | description  | Deprecated in this scenario |
    # Nothing uses the plan, so it can be deleted
    When I try to delete the synthetic subscription plan
    Then the cloud API response status code should be 204
    When I read the synthetic subscription plan
    Then the cloud API response status code should be 404

  @ID_APIP_PLANS_008 @type:negative
  Scenario: A plan name can't be reused in the organisation, even the name of a deprecated plan
    Given I obtain an APIP cloud console token
    And I generate a portal handle stored as "planName"
    And I create a synthetic subscription plan with:
      | displayName | Synthetic ${CTX:planName} |
    When I try to create a synthetic subscription plan with:
      | displayName | Synthetic ${CTX:planName} |
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_NAME_EXISTS"
    When I generate a portal handle stored as "deprecatedName"
    And I create a synthetic subscription plan with:
      | displayName | Synthetic ${CTX:deprecatedName} |
    And I deprecate the synthetic subscription plan
    And the cloud API response status code should be 200
    And I try to create a synthetic subscription plan with:
      | displayName | Synthetic ${CTX:deprecatedName} |
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_NAME_EXISTS"

  @ID_APIP_PLANS_009
  Scenario: An API returns the plans it offers with their current names, and shows when a plan changed or was deprecated
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project with:
      | subscriptionPlans | [{"id":"${CTX:cloudSubscriptionPlanID}"}] |
    When I read the synthetic REST API
    Then the cloud API response status code should be 200
    And the cloud API response's "subscriptionPlans" item with "id" "${CTX:cloudSubscriptionPlanID}" should report:
      | displayName  | Synthetic ${CTX:cloudSubscriptionPlanID} |
      | sourceStatus | UNCHANGED                                |
    When I update the synthetic subscription plan with:
      | displayName | Renamed ${CTX:cloudSubscriptionPlanID} |
    And I read the synthetic REST API
    Then the cloud API response's "subscriptionPlans" item with "id" "${CTX:cloudSubscriptionPlanID}" should report:
      | displayName  | Renamed ${CTX:cloudSubscriptionPlanID} |
      | sourceStatus | UPDATED                                |
    # The API offers the plan, so it can't be deleted; it is deprecated instead
    When I try to delete the synthetic subscription plan
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_IN_USE"
    When I deprecate the synthetic subscription plan
    And I read the synthetic REST API
    Then the cloud API response's "subscriptionPlans" item with "id" "${CTX:cloudSubscriptionPlanID}" should report:
      | sourceStatus | DEPRECATED |

  @ID_APIP_PLANS_010
  Scenario: A plan with a subscriber keeps its name and conditions, and a deprecated plan keeps its subscription
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":100,"timeUnit":"MINUTE"}]}}] |
    And I create a synthetic REST API in the APIP test project with:
      | subscriptionPlans | [{"id":"${CTX:cloudSubscriptionPlanID}"}] |
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When I update the synthetic subscription plan with:
      | displayName | Renamed ${CTX:cloudSubscriptionPlanID} |
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_IN_USE"
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | displayName | Synthetic ${CTX:cloudSubscriptionPlanID} |
      | conditions  | [{"id":"requests","type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}}] |
    When I update the synthetic subscription plan with:
      | conditions | [{"type":"request-count","params":{"limits":[{"count":5,"timeUnit":"MINUTE"}]}}] |
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_IN_USE"
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | displayName | Synthetic ${CTX:cloudSubscriptionPlanID} |
      | conditions  | [{"id":"requests","type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}}] |
    When I update the synthetic subscription plan with:
      | description | Changed while subscribed |
      | conditions  | [{"type":"request-count","params":{"limits":[{"count":100,"timeUnit":"MINUTE"}]}}] |
    Then the cloud API response status code should be 200
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | displayName | Synthetic ${CTX:cloudSubscriptionPlanID} |
      | description | Changed while subscribed |
      | conditions  | [{"id":"requests","type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}}] |
    When I try to delete the synthetic subscription plan
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_IN_USE"
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | displayName | Synthetic ${CTX:cloudSubscriptionPlanID} |
      | description | Changed while subscribed |
      | conditions  | [{"id":"requests","type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}}] |
    When I deprecate the synthetic subscription plan
    Then the cloud API response status code should be 200
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | deprecated  | true |
      | conditions  | [{"id":"requests","type":"request-count","params":{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}}] |
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
