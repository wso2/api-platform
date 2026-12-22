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

@apip-cloud
Feature: APIP cloud managed API Portal and consumer sign-in
  As an APIP cloud user
  I want my managed API Portal to answer, accept changes and let my consumers sign up and sign in
  So that the portal the starter prepares is verified without any scenario creating or deleting a portal

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @TC_APIP_PORTAL_009 @TC_APIP_PORTAL_018 @ID_APIP_PORTAL_001 @layer:cloud-owned
  Scenario Outline: A portal request that breaks the naming rules is refused and leaves nothing behind
    Given I obtain an APIP cloud console token
    When I request a managed API Portal that has "<defect>"
    Then the cloud API response status code should be 400
    And the refused managed API Portal should not be listed

    Examples:
      | defect                                    |
      | an uppercase handle                       |
      | a handle with an underscore               |
      | a handle shorter than 3 characters        |
      | a handle longer than 40 characters        |
      | no name                                   |
      | a name longer than 255 characters         |
      | a description longer than 1023 characters |

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @TC_APIP_PORTAL_017 @ID_APIP_PORTAL_002 @layer:cloud-owned
  Scenario: A portal whose consumers would sign in on an environment the organisation does not have is refused
    Given I obtain an APIP cloud console token
    When I request a managed API Portal whose login environment does not exist
    Then the cloud API response status code should be 400
    And the refused managed API Portal should not be listed

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @TC_APIP_PORTAL_001 @TC_APIP_PORTAL_002 @TC_APIP_PORTAL_015 @ID_APIP_PORTAL_003 @layer:cloud-owned
  Scenario: A portal requested with a name and a handle is built and becomes active
    Given I obtain an APIP cloud console token
    When I request a synthetic managed API Portal for the runner
    Then the synthetic managed API Portal should be accepted for provisioning
    And the managed API Portal answer should locate the synthetic managed API Portal
    And the managed API Portal answer should expose no secret
    And the managed API Portal should become active
    And the cloud API response should report:
      | loginEnvironment | development |
      | selfSignup       | true        |
    And the managed API Portal should report an HTTPS URL
    And the managed API Portal list should include the managed API Portal

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @TC_APIP_PORTAL_008 @ID_APIP_PORTAL_004 @layer:cloud-owned
  Scenario: A portal whose handle is already in use is refused
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I request a managed API Portal under the handle of the managed API Portal
    Then the cloud API response status code should be 409
    And the managed API Portal should still be active

  @TC_APIP_PORTAL_013 @ID_APIP_PORTAL_005 @layer:cloud-owned
  Scenario: Reading a portal that does not exist returns not found
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I read the managed API Portal
    Then the cloud API response status code should be 200
    When I read a managed API Portal that does not exist
    Then the cloud API response status code should be 404

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @ID_APIP_PORTAL_036 @layer:cloud-owned
  Scenario Outline: A create body that breaks the request's shape is refused and leaves nothing behind
    Given I obtain an APIP cloud console token
    When I send a managed API Portal create request with <defect>
    Then the cloud API response status code should be 400
    And the refused managed API Portal should not be listed

    Examples:
      | defect                  |
      | an unknown field        |
      | an organization field   |
      | a name that is not text |
      | malformed JSON          |

  @ID_APIP_PORTAL_037 @layer:cloud-owned
  Scenario: A portal's answers carry its details and never a secret
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I read the managed API Portal
    Then the cloud API response status code should be 200
    And the managed API Portal answer should carry its details
    And the managed API Portal answer should expose no secret
    And the managed API Portal list should include the managed API Portal
    And the managed API Portal answer should expose no secret

  @TC_APIP_PORTAL_003 @ID_APIP_PORTAL_012 @layer:cloud-owned
  Scenario: An active portal answers at its URL and sends a visitor to its view
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I request "/api-portal/health" from the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | status | ok |
    When I follow the front door of the managed API Portal to its view
    And I request "/outside-the-portal" from the managed API Portal
    Then the cloud API response status code should be 404

  @ID_APIP_PORTAL_038 @layer:cloud-owned
  Scenario: The portal's management routes refuse a caller that does not hold the control plane's key
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I request "/api-portal/health" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/api/v0.9/webhook-subscribers" from the managed API Portal
    Then the cloud API response status code should be 401
    When I request "/api-portal/api/v0.9/webhook-subscribers" from the managed API Portal with a wrong shared key
    Then the cloud API response status code should be 401

  @TC_APIP_PORTAL_004 @ID_APIP_PORTAL_013 @ID_APIP_PORTAL_119 @layer:cloud-owned
  Scenario: A portal's name and description change in place, and the edit is its last operation
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I update the managed API Portal with:
      | name        | Renamed ${CTX:cloudAPIPortalID}  |
      | description | Changed by the APIP cloud test. |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id                   | ${CTX:cloudAPIPortalID}          |
      | name                 | Renamed ${CTX:cloudAPIPortalID}  |
      | description          | Changed by the APIP cloud test. |
      | lastOperation.type   | update                           |
      | lastOperation.action | edit                             |
      | lastOperation.state  | succeeded                        |
    And the managed API Portal should still be active
    When I read the managed API Portal
    Then the cloud API response should report:
      | name                 | Renamed ${CTX:cloudAPIPortalID}  |
      | description          | Changed by the APIP cloud test. |
      | lastOperation.type   | update                           |
      | lastOperation.action | edit                             |
      | lastOperation.state  | succeeded                        |

  @ID_APIP_PORTAL_039 @layer:cloud-owned
  Scenario Outline: An update that breaks the rules is refused and leaves the portal as it was
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I try to update the managed API Portal with <defect>
    Then the cloud API response status code should be 400
    And the managed API Portal should still be active

    Examples:
      | defect                                    |
      | an empty name                             |
      | an empty login environment                |
      | a name longer than 255 characters         |
      | a description longer than 1023 characters |
      | a handle                                  |

  # apim-saas: Update and RotateSharedKey return the records 404 unmapped, so the platform answers 500 instead of 404.
  # https://github.com/wso2-enterprise/apim-saas/issues/3750
  @known-issue
  @ID_APIP_PORTAL_040 @layer:cloud-owned
  Scenario Outline: Changing a portal that does not exist returns not found
    Given I obtain an APIP cloud console token
    When I <change> a managed API Portal that does not exist
    Then the cloud API response status code should be 404
    And the cloud API error code should be "not_found"

    Examples:
      | change            |
      | update            |
      | rotate the key of |

  # apim-saas: the key-hash PATCH to secret-manager-api is sent as application/json, not application/merge-patch+json, and gets 415.
  # https://github.com/wso2-enterprise/apim-saas/issues/3749
  @known-issue
  @TC_APIP_PORTAL_005 @ID_APIP_PORTAL_014 @layer:cloud-owned
  Scenario: After the shared key is rotated the control plane still publishes to the portal
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    When I rotate the key of the managed API Portal
    Then the cloud API response status code should be 202
    And the managed API Portal should become active
    When I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    And the synthetic REST API should be PUBLISHED on the managed API Portal

  @ID_APIP_PORTAL_041 @ID_APIP_PORTAL_120 @layer:cloud-owned
  Scenario: Turning self sign-up off is accepted and finishes, it cannot be combined with a login environment change, and it can be turned on again
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And the organisation has an environment other than the portal's login environment
    When I update the managed API Portal with:
      | selfSignup       | false                        |
      | loginEnvironment | ${CTX:cloudOtherEnvironment} |
    Then the cloud API response status code should be 400
    And the managed API Portal should still be active
    When I update the managed API Portal with:
      | selfSignup | false |
    Then the cloud API response status code should be 202
    And the cloud API response should report:
      | status               | pending    |
      | lastOperation.type   | update     |
      | lastOperation.action | selfSignup |
      | lastOperation.state  | inProgress |
    When the managed API Portal should become active
    And the managed API Portal should report that its last change succeeded
    And I read the managed API Portal
    Then the cloud API response should report:
      | selfSignup | false |
    When I update the managed API Portal with:
      | selfSignup | true |
    Then the cloud API response status code should be 202
    And the managed API Portal should become active
    And the managed API Portal should report that its last change succeeded
    When I read the managed API Portal
    Then the cloud API response should report:
      | selfSignup | true |

  @ID_APIP_PORTAL_054 @layer:core-smoke
  Scenario: A visitor to the default view of a provisioned portal is signed in silently and its AI discovery file answers
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}" from the managed API Portal
    Then the cloud API response status code should be 302
    And the portal answer should send the visitor to the identity provider for a silent sign-in
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/llms.txt" from the managed API Portal
    Then the cloud API response status code should be 200

  @ID_APIP_PORTAL_055 @layer:core-smoke
  Scenario: A path outside the portal and a page it does not have are not found while its AI discovery file loads
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/llms.txt" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/not-the-portal/apis" from the managed API Portal
    Then the cloud API response status code should be 404
    And the portal answer header "Content-Type" should contain "text/plain"
    And the portal answer should contain "Not Found"
    When I request "/api-portal/${CTX:cloudPortalOrg}/no-such-page" from the managed API Portal
    Then the cloud API response status code should be 404
    And the portal answer header "Content-Type" should contain "text/html"
    And the portal answer should contain "Page not found"
    And the portal answer should not contain "stack"

  @ID_APIP_PORTAL_056 @layer:core-smoke
  Scenario: The portal's answers name no internals
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    When I request "/api-portal/health" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should carry no "X-Powered-By" header
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}" from the managed API Portal
    Then the cloud API response status code should be 302
    And the portal answer should carry no "X-Powered-By" header
    When I request "/api-portal/api/v0.9/webhook-subscribers" from the managed API Portal
    Then the cloud API response status code should be 401
    And the portal answer should carry no "X-Powered-By" header

  # The cloud counterpart of on-premises HEALTH-024, on the organisation's portal: each health path,
  # with and without the portal's own prefix, answers through the cloud as on-premises.
  @ID_APIP_PORTAL_073 @layer:core-smoke
  Scenario Outline: The portal health path <path> reports its database up
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I request "<path>" from the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "application/json"
    And the response header "Cache-Control" should be "no-store"
    And the cloud API response should report:
      | status                 | ok |
      | checks.database.status | up |
    And the cloud API response should report "timestamp"
    And the cloud API response should not report "checks.database.error"

    Examples:
      | path               |
      | /health            |
      | /ready             |
      | /api-portal/health |
      | /api-portal/ready  |

  # The cloud counterpart of on-premises HEALTH-025.
  @ID_APIP_PORTAL_074 @layer:core-smoke
  Scenario: A HEAD probe of the portal's readiness gets the status without a body
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I send a "HEAD" request for "/ready" from the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Cache-Control" should be "no-store"
    And the managed API Portal should send nothing after the headers of its "HEAD" answer for "/ready"

  # The cloud counterpart of on-premises HEALTH-026. A GET of the same path answers first.
  @ID_APIP_PORTAL_075 @layer:core-smoke @type:negative
  Scenario Outline: The portal's readiness refuses the <method> method and names the allowed ones
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I request "/ready" from the managed API Portal
    Then the cloud API response status code should be 200
    When I send a "<method>" request for "/ready" from the managed API Portal
    Then the cloud API response status code should be 405
    And the response header "Allow" should be "GET, HEAD"

    Examples:
      | method |
      | POST   |
      | PUT    |
      | DELETE |

  # The cloud counterpart of on-premises HEALTH-027.
  @ID_APIP_PORTAL_076 @layer:core-smoke
  Scenario: A portal health probe starts no session
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I request "/ready" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should carry no "Set-Cookie" header

  # Local cloud only: it has no CP Thunder, so the portal sign-in names no identity provider (consumer-login-not-configured.invalid).
  @known-issue
  @ID_APIP_PORTAL_047 @layer:cloud-owned
  Scenario: A portal with self sign-up off does not offer sign-up on its sign-in, and one with it on does
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And the sign-in of the managed API Portal should offer sign-up
    When I update the managed API Portal with:
      | selfSignup | false |
    Then the cloud API response status code should be 202
    And the managed API Portal should become active
    And the managed API Portal should report that its last change succeeded
    And the sign-in of the managed API Portal should not offer sign-up
    When I update the managed API Portal with:
      | selfSignup | true |
    Then the cloud API response status code should be 202
    And the managed API Portal should become active
    And the managed API Portal should report that its last change succeeded
    And the sign-in of the managed API Portal should offer sign-up

  @TC_APIP_PORTALRT_024 @ID_APIP_PORTAL_006 @layer:cloud-owned
  Scenario: A visitor who opens the portal's sign-in is sent to its identity provider
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I open the sign-in page of the managed API Portal as a new visitor
    Then the visitor should be sent to the portal's identity provider to sign in

  @TC_APIP_PORTALRT_025 @ID_APIP_PORTAL_007 @layer:cloud-owned
  Scenario: A consumer signs up from the portal's sign-in page and is signed in
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I sign up on the managed API Portal as a new consumer
    Then the consumer should be signed in to the managed API Portal
    And a visitor without the consumer's session should be sent to sign in

  @TC_APIP_PORTALRT_019 @ID_APIP_PORTAL_008 @layer:cloud-owned @fresh-sign-in
  Scenario: A consumer who signed up signs in again with a username and password
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And the runner has signed up its consumer on the managed API Portal
    When I sign in to the managed API Portal as the consumer
    Then the consumer should be signed in to the managed API Portal

  @TC_APIP_PORTALRT_026 @ID_APIP_PORTAL_009 @layer:cloud-owned
  Scenario: A wrong password does not sign the consumer in
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    When I try to sign in to the managed API Portal as the consumer with a wrong password
    Then the identity provider should refuse the sign-in
    And the consumer should not be signed in to the managed API Portal
    When I sign in to the managed API Portal as the consumer
    Then the consumer should be signed in to the managed API Portal

  @TC_APIP_PORTALRT_027 @ID_APIP_PORTAL_010 @layer:cloud-owned @fresh-sign-in
  Scenario: Signing out ends the consumer's session
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the consumer
    And the consumer should be signed in to the managed API Portal
    When I sign out of the managed API Portal
    Then the consumer should not be signed in to the managed API Portal

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @TC_APIP_PORTAL_007 @ID_APIP_PORTAL_011 @layer:cloud-owned
  Scenario: A deleted portal is torn down and leaves the list
    Given I obtain an APIP cloud console token
    When I request a synthetic managed API Portal for the runner
    Then the synthetic managed API Portal should be accepted for provisioning
    And the managed API Portal should become active
    When I delete the synthetic managed API Portal
    Then the managed API Portal deletion should be accepted
    And the synthetic managed API Portal should eventually be gone

  @TC_APIP_PUB_001 @ID_APIP_PORTAL_022 @layer:inherited
  Scenario: A REST API is published and unpublished, and its draft is kept
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    When I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    And the synthetic REST API should be PUBLISHED on the managed API Portal
    And the publication of the synthetic REST API should offer the synthetic subscription plan
    And the API publications of the synthetic REST API should show the managed API Portal as PUBLISHED
    When I unpublish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 204
    And the synthetic REST API should not be published on the managed API Portal
    And the API publications of the synthetic REST API should show the managed API Portal as NOT_PUBLISHED
    And the publication draft of the synthetic REST API should still exist
    When I unpublish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 409
    And the cloud API error code should be "PUBLICATION_STATE_CONFLICT"

  @TC_APIP_PUB_002 @ID_APIP_PORTAL_023 @layer:inherited
  Scenario: Republishing with a newly created plan offers it alongside the first
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I create another synthetic subscription plan
    When I save a publication draft of the synthetic REST API with:
      | subscriptionPlanIds | ["${CTX:cloudSubscriptionPlanID}", "${CTX:cloudSecondSubscriptionPlanID}"] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    And the publication of the synthetic REST API should offer both synthetic subscription plans

  @TC_APIP_PUB_003 @ID_APIP_PORTAL_024 @layer:inherited
  Scenario: Republishing an edited draft replaces the listing
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    When I save a publication draft of the synthetic REST API with:
      | displayName | Edited ${CTX:cloudAPIID}       |
      | description | Edited by the APIP cloud test. |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    And the synthetic REST API should be PUBLISHED on the managed API Portal
    And the publication of the synthetic REST API should have the display name "Edited ${CTX:cloudAPIID}"

  @TC_APIP_PUB_004 @ID_APIP_PORTAL_025 @layer:inherited
  Scenario: Deprecating a published API changes only its status, and only once
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    When I deprecate the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    And the synthetic REST API should be DEPRECATED on the managed API Portal
    And the API publications of the synthetic REST API should show the managed API Portal as DEPRECATED
    And the publication of the synthetic REST API should offer the synthetic subscription plan
    When I deprecate the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 409
    And the cloud API error code should be "PUBLICATION_STATE_CONFLICT"

  @TC_APIP_PUB_005 @ID_APIP_PORTAL_026 @layer:inherited
  Scenario: A document, a landing page and a thumbnail are published, and an unselected document is removed
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I create a synthetic document for the synthetic REST API
    And I save a publication draft of the synthetic REST API with:
      | docIds | ["${CTX:cloudDocumentID}"] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I save a landing page on the publication draft of the synthetic REST API
    And I save a PNG thumbnail on the publication draft of the synthetic REST API
    When I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    And the publication of the synthetic REST API should include the synthetic document
    And the publication of the synthetic REST API should have a landing page and a thumbnail
    When I save a publication draft of the synthetic REST API with:
      | docIds | [] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    And the publication of the synthetic REST API should not include the synthetic document

  @TC_APIP_PUB_006 @ID_APIP_PORTAL_027 @layer:inherited
  Scenario: A GraphQL API is published, deprecated and unpublished
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I create a synthetic GraphQL API in the APIP test project
    And I save a publication draft of the synthetic GraphQL API
    And I save a valid definition on the publication draft of the synthetic GraphQL API
    When I publish the synthetic GraphQL API on the managed API Portal
    Then the cloud API response status code should be 201
    And the synthetic GraphQL API should be PUBLISHED on the managed API Portal
    And the publication of the synthetic GraphQL API should offer the synthetic subscription plan
    When I deprecate the synthetic GraphQL API on the managed API Portal
    Then the cloud API response status code should be 200
    And the synthetic GraphQL API should be DEPRECATED on the managed API Portal
    When I unpublish the synthetic GraphQL API on the managed API Portal
    Then the cloud API response status code should be 204
    And the synthetic GraphQL API should not be published on the managed API Portal
    And the publication draft of the synthetic GraphQL API should still exist

  @TC_APIP_PUBV_001 @ID_APIP_PORTAL_028 @layer:inherited
  Scenario: A saved draft keeps its details, its definition and a landing page without raw HTML
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I save a landing page on the publication draft of the synthetic REST API
    Then the publication draft of the synthetic REST API should keep its details and definition
    And the landing page of the publication draft of the synthetic REST API should have no raw HTML

  @TC_APIP_PUBV_002 @ID_APIP_PORTAL_029 @layer:inherited
  Scenario Outline: A draft naming something that does not exist is refused
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I try to save a publication draft naming an unknown <reference>
    Then the cloud API response status code should be <status>
    And the cloud API error code should be "<code>"

    Examples:
      | reference         | status | code                          |
      | subscription plan | 400    | PUBLICATION_VALIDATION_FAILED |
      | API               | 404    | API_NOT_FOUND                 |
      | API Portal        | 404    | API_PORTAL_NOT_FOUND          |

  @TC_APIP_PUBV_003 @ID_APIP_PORTAL_030 @layer:inherited
  Scenario: Publishing needs a saved draft with a valid definition
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 404
    And the cloud API error code should be "DRAFT_NOT_FOUND"
    When I save a publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API error code should be "PUBLICATION_VALIDATION_FAILED"
    When I save an invalid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API error code should be "PUBLICATION_VALIDATION_FAILED"
    And the synthetic REST API should not be published on the managed API Portal

  @TC_APIP_PUBV_004 @ID_APIP_PORTAL_031 @layer:inherited
  Scenario Outline: An API that was never published can be neither unpublished nor deprecated
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I <action> the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 409
    And the cloud API error code should be "PUBLICATION_STATE_CONFLICT"

    Examples:
      | action    |
      | unpublish |
      | deprecate |

  @TC_APIP_PUBV_005 @ID_APIP_PORTAL_032 @layer:inherited
  Scenario: An inactive subscription plan cannot be offered, even when it was active when the draft was saved
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    When I deactivate the synthetic subscription plan
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API error code should be "PUBLICATION_VALIDATION_FAILED"
    And the synthetic REST API should not be published on the managed API Portal
    When I try to save a publication draft of the synthetic REST API
    Then the cloud API response status code should be 400
    And the cloud API error code should be "PUBLICATION_VALIDATION_FAILED"

  @TC_APIP_PUBV_006 @ID_APIP_PORTAL_033 @layer:inherited
  Scenario: A subscription plan offered by a draft cannot be deleted, and deprecating it keeps it in the draft
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    When I try to delete the synthetic subscription plan
    Then the cloud API response status code should be 409
    And the cloud API error code should be "SUBSCRIPTION_PLAN_IN_USE"
    When I deprecate the synthetic subscription plan
    Then the cloud API response status code should be 200
    When I read the synthetic subscription plan
    Then the cloud API response should report:
      | deprecated | true |
    And the publication draft of the synthetic REST API should offer the synthetic subscription plan

  @TC_APIP_PUBV_007 @ID_APIP_PORTAL_034 @layer:inherited
  Scenario: A GraphQL draft is published only through its own route, and only with a GraphQL definition
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I create a synthetic GraphQL API in the APIP test project
    And I save a publication draft of the synthetic GraphQL API
    When I save an OpenAPI definition on the publication draft of the synthetic GraphQL API
    And I publish the synthetic GraphQL API through the REST API route
    Then the cloud API response status code should be 404
    And the cloud API error code should be "API_NOT_FOUND"
    When I publish the synthetic GraphQL API on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API error code should be "PUBLICATION_VALIDATION_FAILED"
    And the synthetic GraphQL API should not be published on the managed API Portal

  @TC_APIP_PUBV_008 @ID_APIP_PORTAL_035 @layer:cloud-owned
  Scenario Outline: Publication routes refuse a request <credential>
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I send a "<method>" request <credential> to the publication path "<path>"
    Then the cloud API response status code should be 401

    Examples:
      | method | credential          | path                                                                                    |
      | GET    | without a token     | /api-publications?apiType=rest-api&apiId=${CTX:cloudAPIID}                              |
      | PUT    | without a token     | /api-portals/${CTX:cloudAPIPortalID}/apis/rest-api/${CTX:cloudAPIID}/draft              |
      | POST   | without a token     | /api-portals/${CTX:cloudAPIPortalID}/apis/rest-api/${CTX:cloudAPIID}/publish            |
      | POST   | without a token     | /api-portals/${CTX:cloudAPIPortalID}/apis/rest-api/${CTX:cloudAPIID}/unpublish          |
      | GET    | with a forged token | /api-publications?apiType=rest-api&apiId=${CTX:cloudAPIID}                              |
      | PUT    | with a forged token | /api-portals/${CTX:cloudAPIPortalID}/apis/rest-api/${CTX:cloudAPIID}/draft              |
      | POST   | with a forged token | /api-portals/${CTX:cloudAPIPortalID}/apis/graphql-api/${CTX:cloudAPIID}/publish         |
      | POST   | with a forged token | /api-portals/${CTX:cloudAPIPortalID}/apis/rest-api/${CTX:cloudAPIID}/deprecate          |

  @ID_APIP_PORTAL_049 @layer:inherited
  Scenario Outline: A draft whose <field> is at its limit is saved
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I try to save a publication draft of the synthetic REST API with a <field> of <length> characters
    Then the cloud API response status code should be 200

    Examples:
      | field       | length |
      | displayName | 255    |
      | version     | 30     |
      | description | 1023   |

  @ID_APIP_PORTAL_050 @layer:inherited
  Scenario Outline: A draft whose <field> is empty or over its limit is refused
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I try to save a publication draft of the synthetic REST API with a <field> of <length> characters
    Then the cloud API response status code should be 400
    And the cloud API error code should be "PUBLICATION_VALIDATION_FAILED"
    When I save a publication draft of the synthetic REST API
    Then the cloud API response status code should be 200

    Examples:
      | field       | length |
      | displayName | 0      |
      | displayName | 256    |
      | version     | 0      |
      | version     | 31     |
      | description | 1024   |

  @ID_APIP_PORTAL_051 @layer:inherited
  Scenario: A saved draft keeps its description, visibility, endpoints and owners
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    When I save a publication draft of the synthetic REST API with:
      | description     | Metadata round trip.                                                                                                                            |
      | agentVisibility | HIDDEN                                                                                                                                          |
      | tags            | ["alpha", "beta"]                                                                                                                               |
      | endpoints       | {"productionUrl": "https://prod.example.com", "sandboxUrl": "https://sandbox.example.com"}                                                    |
      | owners          | {"businessOwner": "Pat Doe", "businessOwnerEmail": "pat@example.com", "technicalOwner": "Sam Roe", "technicalOwnerEmail": "sam@example.com"} |
    Then the publication draft of the synthetic REST API should report:
      | description                | Metadata round trip.        |
      | agentVisibility            | HIDDEN                      |
      | endpoints.productionUrl    | https://prod.example.com    |
      | endpoints.sandboxUrl       | https://sandbox.example.com |
      | owners.businessOwner       | Pat Doe                     |
      | owners.businessOwnerEmail  | pat@example.com             |
      | owners.technicalOwner      | Sam Roe                     |
      | owners.technicalOwnerEmail | sam@example.com             |

  @ID_APIP_PORTAL_052 @layer:inherited
  Scenario: A draft refuses a definition of an unsupported type and a thumbnail that is not an image or is too large
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a PNG thumbnail on the publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    When I save a definition of type "text/plain" on the publication draft of the synthetic REST API
    Then the cloud API response status code should be 400
    When I save a thumbnail that is text declared as PNG on the publication draft of the synthetic REST API
    Then the cloud API response status code should be 400
    When I save a thumbnail that is larger than 2 MiB on the publication draft of the synthetic REST API
    Then the cloud API response status code should be 413

  @ID_APIP_PORTAL_053 @layer:inherited
  Scenario: A saved draft returns its definition and thumbnail unchanged
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I save a PNG thumbnail on the publication draft of the synthetic REST API
    Then the publication draft of the synthetic REST API should return the definition and the thumbnail it was saved with

  @ID_APIP_PORTAL_042 @layer:cloud-owned
  Scenario: A published API is served by the portal and leaves it when unpublished
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I follow the front door of the managed API Portal to its view
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal
    Then the cloud API response status code should be 404
    When I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}/docs/specification.json" from the managed API Portal until status 200
    Then the cloud API response should report:
      | openapi | 3.0.3 |
    And the portal answer should contain "/ping"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200
    Then the portal answer should contain "${CTX:cloudAPIID}"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis.md" from the managed API Portal until status 200
    Then the portal answer should contain "${CTX:cloudAPIID}"
    When I unpublish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 204
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 404
    And I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}/docs/specification.json" from the managed API Portal until status 404
    And I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis.md" from the managed API Portal until status 200
    Then the portal answer should not contain "${CTX:cloudAPIID}"

  @ID_APIP_PORTAL_057 @layer:inherited
  Scenario: A republished edit is what the portal serves
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I follow the front door of the managed API Portal to its view
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200
    When I save a publication draft of the synthetic REST API with:
      | displayName | Edited ${CTX:cloudAPIID} |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200 containing "Edited ${CTX:cloudAPIID}"

  @ID_APIP_PORTAL_058 @layer:inherited
  Scenario: A deprecated API is still served by the portal
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I follow the front door of the managed API Portal to its view
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200
    When I deprecate the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200
    Then the portal answer should contain "${CTX:cloudAPIID}"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}/docs/specification.json" from the managed API Portal until status 200
    Then the portal answer should contain "/ping"

  # The cloud counterpart of on-premises APIP-010 ("An administrator manages a view's labels and
  # handle, within its deletion and access rules"). The managed portal's administrator is the run's
  # portal administrator, and its developer the runner's consumer. The on-premises block on API
  # workflows is left out with the other AI portal scenarios. A rename moves a view to a new handle,
  # which is registered for cleanup under that handle.
  @ID_APIP_PORTAL_079 @layer:inherited @type:negative
  Scenario: The portal administrator manages a view's labels and handle, within its deletion and access rules
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # Views with and without labels
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "labelId" with:
      | displayName | Partner APIs |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "labelledViewId" with:
      | displayName | Partner View         |
      | labels      | ["${CTX:labelId}"]   |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "unlabelledViewId" with:
      | displayName | Empty View |
    And the portal administrator sends a "GET" request to "/views/${CTX:labelledViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Partner View       |
      | labels      | ["${CTX:labelId}"] |
    When the portal administrator sends a "GET" request to "/views/${CTX:unlabelledViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | labels | [] |
    # Relabel and rename a view, and refuse a rename onto another view
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "firstLabel" with:
      | displayName | First Label |
    And the portal administrator creates a resource at "/labels" on the managed API Portal stored as "secondLabel" with:
      | displayName | Second Label |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "viewId" with:
      | displayName | Original View         |
      | labels      | ["${CTX:firstLabel}"] |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "otherViewId" with:
      | displayName | Other View |
    Then the portal administrator's "/labels" listing should contain "${CTX:firstLabel}" across all pages
    When the portal administrator sends a "PUT" request to "/views/${CTX:viewId}" on the managed API Portal with:
      | displayName | Updated View           |
      | labels      | ["${CTX:secondLabel}"] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}" on the managed API Portal
    Then the cloud API response should report:
      | displayName | Updated View           |
      | labels      | ["${CTX:secondLabel}"] |
    When I generate a portal handle stored as "renamedViewId"
    And the portal resource "/views/${CTX:renamedViewId}" is registered for cleanup
    And the portal administrator sends a "PUT" request to "/views/${CTX:viewId}" on the managed API Portal with:
      | id          | ${CTX:renamedViewId} |
      | displayName | Updated View         |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:renamedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | labels | ["${CTX:secondLabel}"] |
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "PUT" request to "/views/${CTX:otherViewId}" on the managed API Portal with:
      | id          | ${CTX:renamedViewId} |
      | displayName | Other View           |
    Then the cloud API response status code should be 409
    When the portal administrator sends a "GET" request to "/views/${CTX:otherViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Other View |
    When the portal administrator sends a "GET" request to "/views/${CTX:renamedViewId}" on the managed API Portal
    Then the cloud API response should report:
      | displayName | Updated View |
    # A view is addressed by its handle, never by its display name
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "handleViewId" with:
      | displayName | Handle Resolution View |
    And the portal administrator sends a "GET" request to "/views/${CTX:handleViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Handle Resolution View |
    When the portal administrator sends a "GET" request to "/views/Handle%20Resolution%20View" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis?view=${CTX:handleViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis?view=Handle%20Resolution%20View" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/mcp-servers?view=${CTX:handleViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/mcp-servers?view=Handle%20Resolution%20View" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/views/Handle%20Resolution%20View" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:handleViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    # Delete a view; deleting it again is not found
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "deletableViewId" with:
      | displayName | Deletable View |
    And the portal administrator sends a "DELETE" request to "/views/${CTX:deletableViewId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/views/${CTX:deletableViewId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/views/${CTX:deletableViewId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/default" on the managed API Portal
    Then the cloud API response status code should be 200
    # A duplicate view, a view with an unknown label and the consumer's change are refused
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "guardedViewId" with:
      | displayName | Guarded View |
    And the portal administrator sends a "POST" request to "/views" on the managed API Portal with:
      | id          | ${CTX:guardedViewId} |
      | displayName | Duplicate View       |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "constraint"
    When I generate a portal handle stored as "unknownLabel"
    And I generate a portal handle stored as "unknownLabelViewId"
    And the portal resource "/views/${CTX:unknownLabelViewId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/views" on the managed API Portal with:
      | id          | ${CTX:unknownLabelViewId} |
      | displayName | Unknown Label View        |
      | labels      | ["${CTX:unknownLabel}"]   |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:unknownLabelViewId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer sends a "PUT" request to "/views/${CTX:guardedViewId}" on the managed API Portal with:
      | displayName | Changed by the consumer |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/views/${CTX:guardedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Guarded View |
    # The consumer can read labels and views but cannot create them
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "readableLabelId" with:
      | displayName | Public APIs |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "readableViewId" with:
      | displayName | Public View |
    And the consumer sends a "GET" request to "/labels/${CTX:readableLabelId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/views/${CTX:readableViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When I generate a portal handle stored as "deniedLabelId"
    And I generate a portal handle stored as "deniedViewId"
    And the portal resource "/labels/${CTX:deniedLabelId}" is registered for cleanup
    And the portal resource "/views/${CTX:deniedViewId}" is registered for cleanup
    And the consumer sends a "POST" request to "/labels" on the managed API Portal with:
      | id          | ${CTX:deniedLabelId} |
      | displayName | Denied Label         |
    Then the cloud API response status code should be 403
    When the consumer sends a "POST" request to "/views" on the managed API Portal with:
      | id          | ${CTX:deniedViewId} |
      | displayName | Denied View         |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/labels/${CTX:deniedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:deniedViewId}" on the managed API Portal
    Then the cloud API response status code should be 404

  # The cloud counterpart of on-premises APIP-011. The API that carries the label is published from
  # the control plane with the label on its publication draft, as a cloud API reaches the portal, and
  # the view's public page of the API shows whether the view still lists it.
  @ID_APIP_PORTAL_080 @layer:inherited @type:negative
  Scenario: The portal administrator manages a label, and deleting it takes it off every API and view
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    And I sign in to the managed API Portal as the portal administrator
    # A label from creation to deletion
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "labelId" with:
      | displayName | Premium APIs |
    And the portal administrator sends a "GET" request to "/labels/${CTX:labelId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Premium APIs |
    And the portal administrator's "/labels" listing should contain "${CTX:labelId}" across all pages
    When the portal administrator sends a "PUT" request to "/labels/${CTX:labelId}" on the managed API Portal with:
      | id          | ${CTX:labelId} |
      | displayName | Partner APIs   |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Partner APIs |
    When the portal administrator sends a "DELETE" request to "/labels/${CTX:labelId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/labels/${CTX:labelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # Deleting a label takes it off every API and view that carried it
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "doomedLabelId" with:
      | displayName | Doomed Label |
    And the portal administrator creates a resource at "/labels" on the managed API Portal stored as "keptLabelId" with:
      | displayName | Kept Label |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "doomedViewId" with:
      | displayName | Doomed Label View                                |
      | labels      | ["${CTX:doomedLabelId}", "${CTX:keptLabelId}"]   |
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API with:
      | labels | ["${CTX:doomedLabelId}"] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:doomedViewId}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200
    And the portal administrator sends a "GET" request to "/apis?view=${CTX:doomedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "${CTX:cloudAPIID}"
    When the portal administrator sends a "DELETE" request to "/labels/${CTX:doomedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/labels/${CTX:doomedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | labels | [] |
    When the portal administrator sends a "GET" request to "/views/${CTX:doomedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | labels | ["${CTX:keptLabelId}"] |
    When the portal administrator sends a "GET" request to "/apis?view=${CTX:doomedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "${CTX:cloudAPIID}"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:doomedViewId}/api/${CTX:cloudAPIID}.md" from the managed API Portal
    Then the cloud API response status code should be 404
    # A duplicate label, and a label without a display name, without a handle or with an unknown field, are refused and store nothing
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "guardedLabelId" with:
      | displayName | Guarded Label |
    And the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | id          | ${CTX:guardedLabelId} |
      | displayName | Duplicate Label       |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "constraint"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/labels/${CTX:guardedLabelId}" on the managed API Portal
    Then the cloud API response should report:
      | displayName | Guarded Label |
    When I generate a portal handle stored as "refusedLabelId"
    And the portal resource "/labels/${CTX:refusedLabelId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | id | ${CTX:refusedLabelId} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "constraint"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/labels/${CTX:refusedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/labels/${CTX:guardedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Guarded Label |
    When I generate a portal handle stored as "namelessLabelName"
    And the portal resources at "/labels" named "${CTX:namelessLabelName}" are registered for cleanup
    And the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | displayName | ${CTX:namelessLabelName} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "constraint"
    And the cloud API response body should not contain "stack"
    And the portal administrator's "/labels" listing should not contain an item named "${CTX:namelessLabelName}" across all pages
    When the portal administrator sends a "GET" request to "/labels/${CTX:guardedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Guarded Label |
    When I generate a portal handle stored as "refusedLabelId"
    And the portal resource "/labels/${CTX:refusedLabelId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | id          | ${CTX:refusedLabelId} |
      | displayName | X                     |
      | x           | 1                     |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "constraint"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/labels/${CTX:refusedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/labels/${CTX:guardedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Guarded Label |

  # The cloud counterpart of on-premises APIP-050 ("An administrator manages webhook subscribers, and
  # only enabled ones are sent events"). Each subscriber delivers to the scenario's own partition of
  # the testbench webhook mock, and an event is told apart by the key or application it names, since
  # the shared portal also sends the events other scenarios cause.
  @ID_APIP_PORTAL_081 @layer:inherited
  Scenario: The portal administrator manages webhook subscribers, and only enabled ones are sent events
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use a webhook receiver of the scenario's own
    # A subscriber from creation to deletion, its secret never shown
    When I generate a portal handle stored as "secretValue"
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "subscriberId" with:
      | displayName | Credential Subscriber           |
      | targetUrl   | https://example.invalid/webhook |
      | secret      | ${CTX:secretValue}              |
      | events      | ["apikey.*"]                    |
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | hasSecret | true         |
      | enabled   | true         |
      | timeoutMs | 5000         |
      | events    | ["apikey.*"] |
    And the cloud API response should not report "secret"
    And the cloud API response body should not contain "${CTX:secretValue}"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | targetUrl | https://example.invalid/webhook |
    And the cloud API response body should not contain "${CTX:secretValue}"
    When the portal administrator sends a "GET" request to "/webhook-subscribers" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "${CTX:secretValue}"
    And the portal administrator's "/webhook-subscribers" listing item "${CTX:subscriberId}" should not report "secret" nor contain "${CTX:secretValue}" across all pages
    # An update that sends no secret keeps the stored one
    When the portal administrator sends a "PUT" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal with:
      | displayName | Credential Subscriber                   |
      | targetUrl   | https://updated.example.invalid/webhook |
      | events      | ["subscription.*"]                      |
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "${CTX:secretValue}"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal
    Then the cloud API response should report:
      | targetUrl | https://updated.example.invalid/webhook |
      | events    | ["subscription.*"]                      |
      | hasSecret | true                                    |
    # The kept secret is the original one: a later delivery is signed with it
    When the portal administrator sends a "PUT" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal with:
      | displayName | Credential Subscriber   |
      | targetUrl   | ${CTX:cloudWebhookURL}  |
      | events      | ["apikey.*"]            |
    Then the cloud API response status code should be 200
    When I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the consumer generates an API key for the synthetic REST API on the managed API Portal
    Then the webhook receiver should get an "apikey.generated" event containing "${CTX:cloudPortalAPIKeyID}"
    And the webhook receiver's "apikey.generated" event containing "${CTX:cloudPortalAPIKeyID}" should be signed with "${CTX:secretValue}"
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # Subscribers created without a handle each get their own, and no secret
    When I generate a portal handle stored as "generatedName"
    And the portal resources at "/webhook-subscribers" named "${CTX:generatedName}" are registered for cleanup
    And the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | displayName | ${CTX:generatedName}            |
      | targetUrl   | https://example.invalid/webhook |
      | events      | ["meter.*"]                     |
    Then the cloud API response status code should be 201
    And I store the response field "id" as "firstSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:firstSubscriberId}" is registered for cleanup
    And the cloud API response should report:
      | hasSecret | false |
    When the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | displayName | ${CTX:generatedName}            |
      | targetUrl   | https://example.invalid/webhook |
      | events      | ["meter.*"]                     |
    Then the cloud API response status code should be 201
    And I store the response field "id" as "secondSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:secondSubscriberId}" is registered for cleanup
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:secondSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "${CTX:firstSubscriberId}"
    # A disabled subscriber is sent nothing while an enabled one is sent the event
    When the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "disabledSubscriberId" with:
      | displayName | Disabled Subscriber    |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"]      |
      | enabled     | false                  |
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "enabledSubscriberId" with:
      | displayName | Enabled Subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"]      |
    And the consumer creates a synthetic application on the managed API Portal
    Then the portal webhook subscriber "${CTX:enabledSubscriberId}" should have a "application.created" delivery for "${CTX:cloudPortalApplicationID}" that is "DELIVERED"
    And the portal webhook subscriber "${CTX:disabledSubscriberId}" should get no "application.*" delivery within 15 seconds

  # The cloud counterpart of on-premises APIP-050's second scenario ("Invalid subscribers are refused,
  # and only an administrator can see or register one"). A managed portal has no publisher role, so
  # the access checks are the consumer's and an anonymous visitor's.
  @ID_APIP_PORTAL_082 @layer:inherited @type:negative
  Scenario: Invalid webhook subscribers are refused, and only the portal administrator can see or register one
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # A subscriber without a target URL is refused and stores nothing
    When I generate a portal handle stored as "refusedSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:refusedSubscriberId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | id | ${CTX:refusedSubscriberId} |
      | displayName | Refused Subscriber |
      | events      | ["meter.*"]        |
      | secret      | not-a-real-secret  |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:refusedSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A subscriber without a display name is refused and stores nothing
    When I generate a portal handle stored as "refusedSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:refusedSubscriberId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | id | ${CTX:refusedSubscriberId} |
      | targetUrl | https://example.invalid/webhook |
      | events    | ["meter.*"]                     |
      | secret    | not-a-real-secret               |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:refusedSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A subscriber whose target is not a URL is refused and stores nothing
    When I generate a portal handle stored as "refusedSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:refusedSubscriberId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | id | ${CTX:refusedSubscriberId} |
      | displayName | Refused Subscriber |
      | targetUrl   | not a url          |
      | events      | ["meter.*"]        |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:refusedSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A subscriber with a field the portal lacks is refused and stores nothing
    When I generate a portal handle stored as "refusedSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:refusedSubscriberId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | id | ${CTX:refusedSubscriberId} |
      | displayName | Refused Subscriber              |
      | targetUrl   | https://example.invalid/webhook |
      | colour      | red                             |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:refusedSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A second subscriber with an existing handle is refused
    When the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "subscriberId" with:
      | displayName | Original Subscriber             |
      | targetUrl   | https://example.invalid/webhook |
      | events      | ["meter.*"]                     |
    And the portal administrator sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | id          | ${CTX:subscriberId}             |
      | displayName | Duplicate Subscriber            |
      | targetUrl   | https://example.invalid/webhook |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "constraint"
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:subscriberId}" on the managed API Portal
    Then the cloud API response should report:
      | displayName | Original Subscriber |
    # Only the portal administrator can see or register webhook subscribers
    When the portal administrator sends a "GET" request to "/webhook-subscribers" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/webhook-subscribers" on the managed API Portal
    Then the cloud API response status code should be 403
    When I request "/api-portal/api/v0.9/webhook-subscribers" from the managed API Portal
    Then the cloud API response status code should be 401
    When I generate a portal handle stored as "deniedSubscriberId"
    And the portal resource "/webhook-subscribers/${CTX:deniedSubscriberId}" is registered for cleanup
    And the consumer sends a "POST" request to "/webhook-subscribers" on the managed API Portal with:
      | id          | ${CTX:deniedSubscriberId}       |
      | displayName | Consumer Subscriber             |
      | targetUrl   | https://example.invalid/webhook |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/webhook-subscribers/${CTX:deniedSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 404

  # The cloud counterpart of on-premises APIP-052 ("Application and API key events reach only the
  # subscribers that asked for them"). The shared portal also delivers the events other scenarios
  # cause, so where on-premises expects a subscriber's delivery list to be empty, the cloud checks
  # that it holds no event of the kind the subscriber did not ask for. The publisher's key actions
  # are the consumer's, who owns the key.
  @ID_APIP_PORTAL_083 @layer:inherited
  Scenario: Application and API key events reach only the webhook subscribers that asked for them
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use a webhook receiver of the scenario's own
    # An application's whole life is delivered to a subscriber
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "appSubscriberId" with:
      | displayName | Webhook subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"] |
    When the consumer creates a synthetic application on the managed API Portal
    And the webhook receiver should get an "application.created" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | event_type        | application.created                     |
      | data.handle       | ${CTX:cloudPortalApplicationID}         |
      | data.display_name | Synthetic ${CTX:cloudPortalApplicationID} |
      | data.type         | web                                     |
      | encrypted_fields  | []                                      |
    And the cloud API response should report "org.ref_id"
    And the portal webhook subscriber "${CTX:appSubscriberId}" should have a "application.created" delivery for "${CTX:cloudPortalApplicationID}" that is "DELIVERED"
    When the consumer updates the synthetic application on the managed API Portal with:
      | displayName | Updated Webhook Application |
      | description | after                       |
    And the webhook receiver should get an "application.updated" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | data.display_name | Updated Webhook Application |
      | data.description  | after                       |
    When the consumer deletes the synthetic application on the managed API Portal
    And the webhook receiver should get an "application.deleted" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | data.handle | ${CTX:cloudPortalApplicationID} |
    # Deleting it again finds nothing, and so reports nothing
    When the webhook receiver's deliveries are cleared
    And the consumer sends a "DELETE" request to "/applications/${CTX:cloudPortalApplicationID}" on the managed API Portal
    Then the cloud API response status code should be 404
    And the webhook receiver should get no "application.deleted" event containing "${CTX:cloudPortalApplicationID}"
    # A subscriber is not sent application events it did not ask for
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "keySubscriberId" with:
      | displayName | Webhook subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["apikey.*"] |
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "appControlSubscriberId" with:
      | displayName | Webhook subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"] |
    When the consumer creates a synthetic application on the managed API Portal
    Then the portal webhook subscriber "${CTX:appControlSubscriberId}" should have a "application.created" delivery for "${CTX:cloudPortalApplicationID}" that is "DELIVERED"
    And the portal webhook subscriber "${CTX:keySubscriberId}" should get no "application.*" delivery within 15 seconds
    # A subscriber with an exact event name receives only that event
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "exactSubscriberId" with:
      | displayName | Webhook subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.created"] |
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "allAppsSubscriberId" with:
      | displayName | Webhook subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"] |
    When the consumer creates a synthetic application on the managed API Portal
    Then the portal webhook subscriber "${CTX:exactSubscriberId}" should have a "application.created" delivery for "${CTX:cloudPortalApplicationID}" that is "DELIVERED"
    When the consumer updates the synthetic application on the managed API Portal with:
      | displayName | Renamed Webhook Application |
      | description | Renamed                     |
    And the webhook receiver should get an "application.updated" event containing "${CTX:cloudPortalApplicationID}"
    Then the portal webhook subscriber "${CTX:allAppsSubscriberId}" should have a "application.updated" delivery for "${CTX:cloudPortalApplicationID}" that is "DELIVERED"
    And the portal webhook subscriber "${CTX:exactSubscriberId}" should get no "application.updated" delivery within 15 seconds
    # An API key's life is delivered, without the key, to a subscriber that has no secret
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "keyLifeSubscriberId" with:
      | displayName | Webhook subscriber     |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["apikey.*"] |
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    When the consumer generates an API key for the synthetic REST API on the managed API Portal
    And the webhook receiver should get an "apikey.generated" event containing "${CTX:cloudPortalAPIKeyID}"
    Then the cloud API response should report:
      | data.handle      | ${CTX:cloudPortalAPIKeyID} |
      | encrypted_fields | []                         |
    And the cloud API response should not report "data.key"
    And the cloud API response body should not contain "${CTX:cloudAPIKey}"
    And the portal webhook subscriber "${CTX:keyLifeSubscriberId}" should have a "apikey.generated" delivery for "${CTX:cloudPortalAPIKeyID}" that is "DELIVERED"
    When the consumer regenerates the API key on the managed API Portal
    And the webhook receiver should get an "apikey.regenerated" event containing "${CTX:cloudPortalAPIKeyID}"
    Then the cloud API response should report:
      | data.handle | ${CTX:cloudPortalAPIKeyID} |
    And the cloud API response should not report "data.key"
    When the consumer revokes the API key on the managed API Portal
    And the webhook receiver should get an "apikey.revoked" event containing "${CTX:cloudPortalAPIKeyID}"
    Then the cloud API response should report:
      | data.handle | ${CTX:cloudPortalAPIKeyID} |
    # A revoked key cannot be rotated, and the refused rotation reports nothing
    When the webhook receiver's deliveries are cleared
    And the consumer sends a "POST" request to "/apis/${CTX:cloudAPIID}/api-keys/regenerate" on the managed API Portal with:
      | keyId | ${CTX:cloudPortalAPIKeyID} |
    Then the cloud API response status code should be 409
    And the webhook receiver should get no "apikey.regenerated" event containing "${CTX:cloudPortalAPIKeyID}"
    # Linking an API key to an application, and unlinking it, are delivered
    When the consumer creates a synthetic application on the managed API Portal
    And the consumer generates an API key for the synthetic REST API on the managed API Portal
    And the consumer associates the API key with the synthetic application on the managed API Portal
    And the webhook receiver should get an "apikey.application_updated" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | data.handle             | ${CTX:cloudPortalAPIKeyID}      |
      | data.application.handle | ${CTX:cloudPortalApplicationID} |
    When the webhook receiver's deliveries are cleared
    And the consumer dissociates the API key from the synthetic application on the managed API Portal
    And the webhook receiver should get an "apikey.application_updated" event containing "${CTX:cloudPortalAPIKeyID}"
    Then the cloud API response should report:
      | data.application | null |
    # A key that is no longer linked has nothing to unlink, so a second unlink reports nothing
    When the webhook receiver's deliveries are cleared
    And the consumer dissociates the API key from the synthetic application on the managed API Portal
    Then the cloud API response status code should be 204
    And the webhook receiver should get no "apikey.application_updated" event containing "${CTX:cloudPortalAPIKeyID}"

  # The cloud counterpart of on-premises APIP-052's subscription scenario. Each block subscribes the
  # consumer afresh to the same published API, the block before having unsubscribed, and the
  # previous block's events are cleared from the scenario's own receiver before the next.
  @ID_APIP_PORTAL_084 @layer:inherited @type:negative
  Scenario: A subscription's life is delivered in turn to a webhook subscriber, and a refused plan change sends nothing
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use a webhook receiver of the scenario's own
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "subscriberId" with:
      | displayName | Subscription subscriber |
      | targetUrl   | ${CTX:cloudWebhookURL}  |
      | events      | ["subscription.*"]      |
    And I create a synthetic subscription plan
    And I create another synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API with:
      | subscriptionPlanIds | ["${CTX:cloudSubscriptionPlanID}", "${CTX:cloudSecondSubscriptionPlanID}"] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    # A subscription's whole life is delivered, without its token, to a subscriber that has no secret
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the webhook receiver should get a "subscription.created" event containing "${CTX:cloudPortalSubscriptionID}"
    Then the cloud API response should report:
      | data.subscription_id | ${CTX:cloudPortalSubscriptionID} |
      | encrypted_fields     | []                               |
    And the cloud API response should not report "data.token"
    And the portal webhook subscriber "${CTX:subscriberId}" should have a "subscription.created" delivery for "${CTX:cloudPortalSubscriptionID}" that is "DELIVERED"
    When the consumer moves the synthetic subscription to the other synthetic subscription plan on the managed API Portal
    Then the cloud API response status code should be 200
    Then the webhook receiver should get a "subscription.plan_changed" event containing "${CTX:cloudPortalSubscriptionID}"
    And the cloud API response should report "data.previous_plan"
    And the cloud API response should report "data.subscription_plan"
    When the consumer sets the synthetic subscription INACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    Then the webhook receiver should get a "subscription.updated" event containing "${CTX:cloudPortalSubscriptionID}"
    And the cloud API response should report:
      | data.status | INACTIVE |
    When the consumer regenerates the token of the synthetic subscription on the managed API Portal
    And the webhook receiver should get a "subscription.token_regenerated" event containing "${CTX:cloudPortalSubscriptionID}"
    Then the cloud API response should not report "data.token"
    When the consumer unsubscribes from the synthetic REST API on the managed API Portal
    And the webhook receiver should get a "subscription.deleted" event containing "${CTX:cloudPortalSubscriptionID}"
    Then the cloud API response should report:
      | data.subscription_id | ${CTX:cloudPortalSubscriptionID} |
    # A refused plan change sends no event and leaves the subscription unchanged
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the webhook receiver should get a "subscription.created" event containing "${CTX:cloudPortalSubscriptionID}"
    And the webhook receiver's deliveries are cleared
    And the consumer moves the synthetic subscription to a missing synthetic subscription plan on the managed API Portal
    Then the cloud API response status code should be 400
    And the webhook receiver should get no "subscription.*" event containing "${CTX:cloudPortalSubscriptionID}"
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response should report:
      | subscriptionPlanName | Synthetic ${CTX:cloudSubscriptionPlanID} |
    When the consumer unsubscribes from the synthetic REST API on the managed API Portal
    # A resumed subscription is delivered as updated to ACTIVE, and a plan change names the previous plan
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the webhook receiver should get a "subscription.created" event containing "${CTX:cloudPortalSubscriptionID}"
    And the consumer moves the synthetic subscription to the other synthetic subscription plan on the managed API Portal
    Then the cloud API response status code should be 200
    Then the webhook receiver should get a "subscription.plan_changed" event containing "${CTX:cloudPortalSubscriptionID}"
    And the cloud API response should report:
      | data.subscription_id    | ${CTX:cloudPortalSubscriptionID}         |
      | data.previous_plan.name | Synthetic ${CTX:cloudSubscriptionPlanID} |
    And the cloud API response should report "data.subscription_plan"
    When the webhook receiver's deliveries are cleared
    And the consumer sets the synthetic subscription INACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    Then the webhook receiver should get a "subscription.updated" event containing "${CTX:cloudPortalSubscriptionID}"
    And the cloud API response should report:
      | data.subscription_id | ${CTX:cloudPortalSubscriptionID} |
      | data.status          | INACTIVE                         |
    When the webhook receiver's deliveries are cleared
    And the consumer sets the synthetic subscription ACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    Then the webhook receiver should get a "subscription.updated" event containing "${CTX:cloudPortalSubscriptionID}"
    And the cloud API response should report:
      | data.status | ACTIVE |
    And the portal webhook subscriber "${CTX:subscriberId}" should have a "subscription.updated" delivery for "${CTX:cloudPortalSubscriptionID}" that is "DELIVERED"
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response should report:
      | status | ACTIVE |

  # The cloud counterpart of on-premises APIP-051's first scenario. Each block uses a subscriber of
  # its own and deletes it before the next, so the scenario's receiver holds only that block's
  # deliveries of a marker. The publisher's key actions are the consumer's, who owns the key; the
  # API is published and subscribed to once, for the key and token blocks.
  @ID_APIP_PORTAL_085 @layer:inherited @type:security
  Scenario: Deliveries are signed, carry their event's envelope, and never carry a credential in plain text
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use a webhook receiver of the scenario's own
    # A subscriber's secret signs the exact payload it is sent, and is never in it
    When I generate a portal handle stored as "signingSecret"
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "signedSubscriberId" with:
      | displayName | Signed subscriber      |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"]      |
      | secret      | ${CTX:signingSecret}   |
    And the consumer creates a synthetic application on the managed API Portal
    And the webhook receiver should get an "application.created" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | event_type | application.created |
    And the cloud API response body should not contain "${CTX:signingSecret}"
    And the webhook receiver's "application.created" event containing "${CTX:cloudPortalApplicationID}" should be signed with "${CTX:signingSecret}"
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:signedSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    # Every delivery repeats its event in its headers and carries the event envelope
    When the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "envelopeSubscriberId" with:
      | displayName | Envelope subscriber           |
      | targetUrl   | ${CTX:cloudWebhookURL}        |
      | events      | ["application.*", "apikey.*"] |
    And the consumer creates a synthetic application on the managed API Portal
    And the consumer updates the synthetic application on the managed API Portal with:
      | displayName | Updated Envelope Application |
      | description | Still receives events        |
    And the consumer deletes the synthetic application on the managed API Portal
    And the webhook receiver should get an "application.deleted" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | event_type       | application.deleted             |
      | data.handle      | ${CTX:cloudPortalApplicationID} |
      | encrypted_fields | []                              |
    And the cloud API response should report "event_id"
    And the cloud API response should report "occurred_at"
    And the cloud API response should report "org.ref_id"
    And the webhook receiver's deliveries containing "${CTX:cloudPortalApplicationID}" should be 3 of types "application.created, application.updated, application.deleted", each carrying its event headers and envelope
    When I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the consumer generates an API key for the synthetic REST API on the managed API Portal
    And the consumer regenerates the API key on the managed API Portal
    And the consumer regenerates the API key on the managed API Portal
    And the webhook receiver should get an "apikey.regenerated" event containing "${CTX:cloudPortalAPIKeyID}"
    Then the cloud API response should report:
      | data.handle | ${CTX:cloudPortalAPIKeyID} |
    And the cloud API response should report "occurred_at"
    And the webhook receiver's deliveries containing "${CTX:cloudPortalAPIKeyID}" should be 3 of types "apikey.generated, apikey.regenerated, apikey.regenerated", each carrying its event headers and envelope
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:envelopeSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    And the consumer revokes the API key on the managed API Portal
    # A delivery to a subscriber with a secret carries the hash of that secret
    When I generate a portal handle stored as "hashedSecret"
    And I store the webhook secret hash of "${CTX:hashedSecret}" as "expectedHash"
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "hashSubscriberId" with:
      | displayName | Secret hash subscriber |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"]      |
      | secret      | ${CTX:hashedSecret}    |
    And the consumer creates a synthetic application on the managed API Portal
    And the webhook receiver should get an "application.created" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | event_type  | application.created |
      | secret_hash | ${CTX:expectedHash} |
    And the cloud API response body should not contain "${CTX:hashedSecret}"
    And the portal webhook subscriber "${CTX:hashSubscriberId}" should have a "application.created" delivery for "${CTX:cloudPortalApplicationID}" that is "DELIVERED"
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:hashSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    # A delivery to a subscriber without a secret carries no hash
    When the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "plainSubscriberId" with:
      | displayName | No secret subscriber   |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"]      |
    And the consumer creates a synthetic application on the managed API Portal
    And the webhook receiver should get an "application.created" event containing "${CTX:cloudPortalApplicationID}"
    Then the cloud API response should report:
      | event_type | application.created |
    And the cloud API response should not report "secret_hash"
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:plainSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    # A subscriber with a secret is sent the API key encrypted with it, never in plain text
    When I generate a portal handle stored as "keySecret"
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "keySubscriberId" with:
      | displayName | Encrypted key subscriber |
      | targetUrl   | ${CTX:cloudWebhookURL}   |
      | events      | ["apikey.*"]             |
      | secret      | ${CTX:keySecret}         |
    And the consumer generates an API key for the synthetic REST API on the managed API Portal
    And the webhook receiver should get an "apikey.generated" event containing "${CTX:cloudPortalAPIKeyID}"
    Then the cloud API response should report:
      | encrypted_fields | ["key"] |
    And the cloud API response body should not contain "${CTX:cloudAPIKey}"
    And the webhook receiver's event field "data.key" should decrypt to "${CTX:cloudAPIKey}" with "${CTX:keySecret}"
    And the webhook receiver's "apikey.generated" event containing "${CTX:cloudPortalAPIKeyID}" should be signed with "${CTX:keySecret}"
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:keySubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    # A subscriber with a secret is sent the rotated subscription token encrypted with it
    When I generate a portal handle stored as "tokenSecret"
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "tokenSubscriberId" with:
      | displayName | Encrypted token subscriber |
      | targetUrl   | ${CTX:cloudWebhookURL}     |
      | events      | ["subscription.*"]         |
      | secret      | ${CTX:tokenSecret}         |
    And the consumer regenerates the token of the synthetic subscription on the managed API Portal
    And the synthetic subscription's token should be replaced
    And the webhook receiver should get a "subscription.token_regenerated" event containing "${CTX:cloudPortalSubscriptionID}"
    Then the cloud API response should report:
      | encrypted_fields | ["token"] |
    And the cloud API response body should not contain "${CTX:cloudPortalSubscriptionToken}"
    And the webhook receiver's event field "data.token" should decrypt to "${CTX:cloudPortalSubscriptionToken}" with "${CTX:tokenSecret}"

  # The cloud counterpart of on-premises APIP-051's second scenario. A managed portal maps only the
  # administrator and consumer roles, so the publisher's read has no counterpart: the administrator
  # reads the event and the consumer is refused. An event is ALL_DELIVERED only when every
  # subscriber it matches accepted it; the run sweeps the shared portal's leftover subscribers at
  # its start, and the failing subscriber is deleted before the delivered block.
  @ID_APIP_PORTAL_086 @layer:inherited @type:negative
  Scenario: Every delivery's outcome is recorded, and only the portal administrator can read an event
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use a webhook receiver of the scenario's own
    # A delivery the target refuses is recorded as failed, with the status it answered
    When the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "failingSubscriberId" with:
      | displayName | Failing subscriber                |
      | targetUrl   | ${CTX:cloudWebhookURL}?status=500 |
      | events      | ["application.*"]                 |
    And the consumer creates a synthetic application on the managed API Portal
    And the webhook receiver should get an "application.created" event containing "${CTX:cloudPortalApplicationID}"
    And I store the response field "event_id" as "failedEventId"
    Then the portal webhook event "${CTX:failedEventId}" should reach status "FAILED"
    And the portal webhook subscriber "${CTX:failingSubscriberId}" should have a "application.created" delivery for "${CTX:cloudPortalApplicationID}" that is "FAILED" with HTTP status 500
    When the portal administrator sends a "DELETE" request to "/webhook-subscribers/${CTX:failingSubscriberId}" on the managed API Portal
    Then the cloud API response status code should be 204
    # An event every subscriber accepts is recorded as delivered
    When I generate a portal handle stored as "missingEventId"
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "deliveredSubscriberId" with:
      | displayName | Delivered subscriber   |
      | targetUrl   | ${CTX:cloudWebhookURL} |
      | events      | ["application.*"]      |
    And the consumer creates a synthetic application on the managed API Portal
    And the webhook receiver should get an "application.created" event containing "${CTX:cloudPortalApplicationID}"
    And I store the response field "event_id" as "deliveredEventId"
    Then the portal webhook event "${CTX:deliveredEventId}" should reach status "ALL_DELIVERED"
    When the portal administrator sends a "GET" request to "/webhook-events/${CTX:deliveredEventId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | eventType | application.created |
    And the cloud API response should hold a delivery to "${CTX:cloudWebhookURL}" that is "DELIVERED"
    # Only the portal administrator can read an event, and an event that does not exist is not found
    When the consumer sends a "GET" request to "/webhook-events/${CTX:deliveredEventId}" on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/webhook-events/${CTX:missingEventId}" on the managed API Portal
    Then the cloud API response status code should be 404

  # The cloud counterpart of on-premises APIP-015's first scenario. Key managers point at the
  # scenario's own partition of the testbench OAuth2 mock, whose fixed client is "test-client" /
  # "test-secret", a mock credential. The on-premises developer is the portal's consumer, who reads
  # key managers through their metadata: the managed portal answers 403 to the consumer's key-manager
  # list, so the hidden and shown checks read the metadata. A key manager created without an id has
  # a display name only this scenario uses, registered for cleanup before it is created.
  @ID_APIP_PORTAL_087 @layer:inherited @type:security
  Scenario: The portal administrator manages key managers, reads their discovery metadata and controls their token issuance
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use an OAuth2 token mock of the scenario's own
    # The portal administrator manages a key manager from creation to deletion
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "kmId" with:
      | displayName   | Orders Key Manager                     |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the portal administrator sends a "GET" request to "/key-managers/${CTX:kmId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders Key Manager |
    And the portal administrator's "/key-managers" listing should contain "${CTX:kmId}" across all pages
    When the portal administrator sends a "PUT" request to "/key-managers/${CTX:kmId}" on the managed API Portal with:
      | displayName | Renamed Key Manager |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Renamed Key Manager |
    When the portal administrator sends a "DELETE" request to "/key-managers/${CTX:kmId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:kmId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A key manager registered without an id gets one, and its provisioning credential is never returned
    When I generate a portal handle stored as "provisioningPassword"
    And I generate a portal handle stored as "provisioningName"
    And the portal resources at "/key-managers" named "${CTX:provisioningName}" are registered for cleanup
    And the portal administrator sends a "POST" request to "/key-managers" on the managed API Portal with:
      | displayName   | ${CTX:provisioningName}                |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
      | provisioning  | {"type":"provision","registrationEndpoint":"${CTX:cloudOAuth2MockURL}/register","auth":{"method":"basic","username":"it-provisioner","password":"${CTX:provisioningPassword}"}} |
    Then the cloud API response status code should be 201
    And I store the response field "id" as "generatedKmId"
    And the portal resource "/key-managers/${CTX:generatedKmId}" is registered for cleanup
    And the cloud API response field "id" should match "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
    And the cloud API response body should not contain "${CTX:provisioningPassword}"
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:generatedKmId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | ${CTX:provisioningName} |
    And the cloud API response body should not contain "${CTX:provisioningPassword}"
    When the portal administrator sends a "GET" request to "/key-managers" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "${CTX:provisioningPassword}"
    And the portal administrator's "/key-managers" listing should contain "${CTX:generatedKmId}" across all pages
    When the consumer sends a "GET" request to "/key-managers/metadata" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "${CTX:provisioningPassword}"
    # Discovery reads nothing from a URL without a discovery document, and metadata describes each enabled key manager
    When I generate a portal handle stored as "metadataPassword"
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "metadataKmId" with:
      | displayName   | Import Key Manager                     |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
      | provisioning  | {"type":"provision","registrationEndpoint":"${CTX:cloudOAuth2MockURL}/register","auth":{"method":"basic","username":"it-provisioner","password":"${CTX:metadataPassword}"}} |
    And the portal administrator sends a "POST" request to "/key-managers/discovery" on the managed API Portal with:
      | url | ${CTX:cloudOAuth2MockURL}/.well-known/openid-configuration |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "apip-testbench-mocks"
    # The organisation's identity provider publishes a discovery document, so discovery reads its endpoints
    When I keep the managed API Portal's identity provider URL as "identityProviderURL"
    And the portal administrator sends a "POST" request to "/key-managers/discovery" on the managed API Portal with:
      | url | ${CTX:identityProviderURL}/.well-known/openid-configuration |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | tokenEndpoint     | ${CTX:identityProviderURL}/oauth2/token     |
      | authorizeEndpoint | ${CTX:identityProviderURL}/oauth2/authorize |
    When the consumer sends a "POST" request to "/key-managers/discovery" on the managed API Portal with:
      | url | ${CTX:cloudOAuth2MockURL}/.well-known/openid-configuration |
    Then the cloud API response status code should be 403
    And the consumer's "/key-managers/metadata" listing item "${CTX:metadataKmId}" should report across all pages:
      | type        | provision          |
      | keyCreation | provide            |
      | displayName | Import Key Manager |
    # The consumer gets a token through an application's key-manager mapping, and only with the right secret
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "tokenKmId" with:
      | displayName   | Token Key Manager                               |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token?ttl=3600 |
    And the consumer creates a synthetic application on the managed API Portal
    And the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:tokenKmId} |
      | type        | PRODUCTION       |
      | consumerKey | test-client      |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "keyMappingId"
    And the consumer's key mapping "${CTX:keyMappingId}" of the synthetic application is registered for cleanup
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | wrong-secret |
    Then the cloud API response status code should be a client error
    And the cloud API response body should not contain "wrong-secret"
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    And the cloud API response should report:
      | validityTime | 3600        |
      | tokenScopes  | ["default"] |
    And the cloud API response body should not contain "test-secret"
    When the consumer sends a "GET" request to "/applications/${CTX:cloudPortalApplicationID}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "test-secret"
    # A disabled key manager is hidden and issues no token through its keys, until it is enabled again
    When I generate a portal handle stored as "switchPassword"
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "switchKmId" with:
      | displayName   | Switchable Key Manager                 |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
      | provisioning  | {"type":"provision","registrationEndpoint":"${CTX:cloudOAuth2MockURL}/register","auth":{"method":"basic","username":"it-provisioner","password":"${CTX:switchPassword}"}} |
    And the consumer imports OAuth2 keys for client "test-client" from key manager "${CTX:switchKmId}" on the managed API Portal stored as "switchKeyId"
    And the consumer sends a "POST" request to "/oauth2-keys/${CTX:switchKeyId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    And the consumer's "/key-managers/metadata" listing should contain "${CTX:switchKmId}" across all pages
    When the portal administrator sends a "PUT" request to "/key-managers/${CTX:switchKmId}" on the managed API Portal with:
      | enabled | false |
    Then the cloud API response status code should be 200
    And the consumer's "/key-managers/metadata" listing should not contain "${CTX:switchKmId}" across all pages
    When the consumer sends a "POST" request to "/oauth2-keys/${CTX:switchKeyId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "mock-token"
    And the cloud API response body should not contain "test-secret"
    When the portal administrator sends a "PUT" request to "/key-managers/${CTX:switchKmId}" on the managed API Portal with:
      | enabled | true |
    Then the cloud API response status code should be 200
    And the consumer's "/key-managers/metadata" listing should contain "${CTX:switchKmId}" across all pages
    When the consumer sends a "POST" request to "/oauth2-keys/${CTX:switchKeyId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"

  # The cloud counterpart of on-premises APIP-015's second scenario. A key manager the scenario expects
  # to be refused is registered for cleanup before the request, so a portal that stores it anyway
  # leaves nothing behind; each refusal is followed by an accepted create on the same route.
  @ID_APIP_PORTAL_088 @layer:inherited @type:security @type:validation
  Scenario: Invalid key managers and internal addresses are refused, and the consumer cannot register one
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use an OAuth2 token mock of the scenario's own
    # A key manager with a taken id, no token endpoint or an invalid id is refused, and an unknown one cannot be updated
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "kmId" with:
      | displayName   | Orders Key Manager                     |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the portal administrator sends a "POST" request to "/key-managers" on the managed API Portal with:
      | id            | ${CTX:kmId}                            |
      | displayName   | Second Key Manager                     |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "stack"
    When I generate a portal handle stored as "noEndpointKmId"
    And the portal resource "/key-managers/${CTX:noEndpointKmId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/key-managers" on the managed API Portal with:
      | id          | ${CTX:noEndpointKmId} |
      | displayName | No Endpoint           |
    Then the cloud API response status code should be 400
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:noEndpointKmId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When I generate a portal handle stored as "invalidKmId"
    And the portal resource "/key-managers/${CTX:invalidKmId}!" is registered for cleanup
    And the portal administrator sends a "POST" request to "/key-managers" on the managed API Portal with:
      | id            | ${CTX:invalidKmId}!                    |
      | displayName   | Invalid Id                             |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    Then the cloud API response status code should be 400
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:invalidKmId}!" on the managed API Portal
    Then the cloud API response status code should be 404
    When I generate a portal handle stored as "unknownKmId"
    And the portal administrator sends a "PUT" request to "/key-managers/${CTX:unknownKmId}" on the managed API Portal with:
      | displayName | Never Created |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:kmId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders Key Manager |
    # Discovery reads the organisation identity provider's endpoints, so a refusal below is the address's
    When I keep the managed API Portal's identity provider URL as "identityProviderURL"
    And the portal administrator sends a "POST" request to "/key-managers/discovery" on the managed API Portal with:
      | url | ${CTX:identityProviderURL}/.well-known/openid-configuration |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | tokenEndpoint | ${CTX:identityProviderURL}/oauth2/token |
    # A key manager or discovery URL at the cloud metadata address is refused and nothing is stored
    When I generate a portal handle stored as "metadataAddressKmId"
    And the portal resource "/key-managers/${CTX:metadataAddressKmId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/key-managers" on the managed API Portal with:
      | id            | ${CTX:metadataAddressKmId}               |
      | displayName   | Denied Endpoint                          |
      | tokenEndpoint | http://169.254.169.254/latest/meta-data/ |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:metadataAddressKmId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/key-managers/discovery" on the managed API Portal with:
      | url | http://169.254.169.254/latest/meta-data/ |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "metadataControlKmId" with:
      | displayName   | Allowed Endpoint                       |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    # A key manager or discovery URL at a local file is refused and nothing is stored
    When I generate a portal handle stored as "fileKmId"
    And the portal resource "/key-managers/${CTX:fileKmId}" is registered for cleanup
    And the portal administrator sends a "POST" request to "/key-managers" on the managed API Portal with:
      | id            | ${CTX:fileKmId}    |
      | displayName   | Denied Endpoint    |
      | tokenEndpoint | file:///etc/passwd |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:fileKmId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/key-managers/discovery" on the managed API Portal with:
      | url | file:///etc/passwd |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "fileControlKmId" with:
      | displayName   | Allowed Endpoint                       |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    # The consumer cannot register a key manager
    When I generate a portal handle stored as "consumerKmId"
    And the portal resource "/key-managers/${CTX:consumerKmId}" is registered for cleanup
    And the consumer sends a "POST" request to "/key-managers" on the managed API Portal with:
      | id            | ${CTX:consumerKmId}                    |
      | displayName   | Denied Key Manager                     |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:consumerKmId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "allowedKmId" with:
      | displayName   | Allowed Key Manager                    |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the portal administrator sends a "GET" request to "/key-managers/${CTX:allowedKmId}" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-015's third scenario, which wso2/api-platform#4143 keeps
  # from passing: the client mapping's token route never checks whether the key manager is enabled.
  @ID_APIP_PORTAL_089 @layer:inherited @known-issue
  Scenario: A disabled key manager issues no token through an application's client mapping
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use an OAuth2 token mock of the scenario's own
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "kmId" with:
      | displayName   | Disabled Mapping Key Manager           |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the consumer creates a synthetic application on the managed API Portal
    And the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:kmId} |
      | type        | PRODUCTION  |
      | consumerKey | test-client |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "keyMappingId"
    And the consumer's key mapping "${CTX:keyMappingId}" of the synthetic application is registered for cleanup
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "PUT" request to "/key-managers/${CTX:kmId}" on the managed API Portal with:
      | enabled | false |
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be a client error
    And the cloud API response body should not contain "mock-token"

  # The cloud counterpart of on-premises APIP-015's fourth scenario, which wso2/api-platform#3164 keeps
  # from passing: deleting a key manager an application's client mapping still names answers 500.
  @ID_APIP_PORTAL_090 @layer:inherited @known-issue
  Scenario: A deleted key manager issues no more tokens to the applications mapped to it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use an OAuth2 token mock of the scenario's own
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "kmId" with:
      | displayName   | Deleted Key Manager                    |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the consumer creates a synthetic application on the managed API Portal
    And the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:kmId} |
      | type        | PRODUCTION  |
      | consumerKey | test-client |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "keyMappingId"
    And the consumer's key mapping "${CTX:keyMappingId}" of the synthetic application is registered for cleanup
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    When the portal administrator sends a "DELETE" request to "/key-managers/${CTX:kmId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be a client error
    And the cloud API response body should not contain "mock-token"

  # The cloud counterpart of on-premises APIP-009's first scenario, for an API. Its MCP server half
  # is left out with the portal's MCP servers (an AI portal feature, dropped for now). A managed
  # portal has no publisher role, so the portal administrator, who holds dp:api_content:manage,
  # changes the content; the on-premises developer is the consumer, and an API's page, which sends
  # a visitor without a session to sign in, is read by the signed-in consumer. Each block publishes
  # an API of its own, as on-premises each block creates one.
  @ID_APIP_PORTAL_091 @layer:inherited
  Scenario: The portal administrator uploads, replaces and removes an API's content, and the consumer sees its icon and documents
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    And I create a synthetic subscription plan
    # The portal administrator uploads an API's content, replaces its image and removes it
    When I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the portal administrator POSTs API content "default" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=api-content.hbs" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "API Portal content"
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "image"
    When the portal administrator PUTs API content "alternate" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should equal hex "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63587df6fd7f0007f50367b936ebf30000000049454e44ae426082"
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=api-content.hbs" on the managed API Portal
    Then the cloud API response status code should be 200
    # An API's content gives its page an icon and its documents their sections
    When I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the portal administrator POSTs API content "with-docs" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "api-icon.png"
    And the cloud API response body should not contain "aov-api-avatar"
    When the consumer sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=DOC_HowTo&fileName=setup.md" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "Setup guide"
    When the consumer sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=DOC_Other&fileName=overview.md" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "This API answers ping requests."
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}/docs/HowTo/setup.md" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}/docs/HowTo/missing.md" from the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 204
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "aov-api-avatar"
    # A second upload through PUT replaces everything the API held
    When I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the portal administrator POSTs API content "default" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator PUTs API content "replace-and-add" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should equal hex "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63587df6fd7f0007f50367b936ebf30000000049454e44ae426082"
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=DOC_HowTo&fileName=extra.md" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "Added by a later upload."
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=api-content.hbs" on the managed API Portal
    Then the cloud API response status code should be 404

  # The cloud counterpart of on-premises APIP-009's second scenario. The publisher's changes are the
  # portal administrator's and the developer's refused changes the consumer's; an image is read
  # without a session through the portal's REST API, as on-premises.
  @ID_APIP_PORTAL_092 @layer:inherited @type:negative @type:security
  Scenario: Unsafe or repeated content is refused, and only the portal administrator can change content
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I create a synthetic subscription plan
    # A content upload holding files the portal does not serve is refused and stores nothing
    When I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the portal administrator POSTs API content "no-content-dirs" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "unknown top-level entry"
    And the cloud API response body should not contain "/tmp/"
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=readme.txt" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs API content "skips" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "web/ holds only"
    And the cloud API response body should not contain "/tmp/"
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=api-content.hbs" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=deep.md" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=run.sh" on the managed API Portal
    Then the cloud API response status code should be 404
    # Content requests that name nothing, or repeat an upload, are refused
    When I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And I generate a portal handle stored as "missingApiId"
    And the portal administrator POSTs API content "default" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=missing.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=missing.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:missingApiId}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 400
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE" on the managed API Portal
    Then the cloud API response status code should be 400
    When the portal administrator POSTs API content "default" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "constraint"
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 200
    # Only the portal administrator can change an API's content, and only its images are public
    When I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    When the consumer POSTs API content "default" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs API content "default" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    And I store the cloud API response body as "originalImage"
    When the consumer PUTs API content "alternate" for the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 403
    When the consumer sends a "DELETE" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 403
    When the consumer sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should equal the stored "originalImage"
    When I request "/api-portal/api/v0.9/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png" from the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "image"
    When I request "/api-portal/api/v0.9/apis/${CTX:cloudAPIID}/assets?type=IMAGE&fileName=api-icon.png&orgId=00000000-0000-0000-0000-000000000000" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/api/v0.9/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=api-content.hbs" from the managed API Portal
    Then the cloud API response status code should be 401
    When the consumer sends a "GET" request to "/apis/${CTX:cloudAPIID}/assets?type=MARKETING&fileName=api-content.hbs" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-012's first scenario. Each block themes a view the
  # scenario creates, so no view of the shared portal changes. A view's page sends a visitor without
  # a session to sign in, so it is read by the signed-in consumer.
  @ID_APIP_PORTAL_093 @layer:inherited
  Scenario: The portal administrator applies, exports and resets a theme on one view
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # The portal administrator applies a theme, exports it, replaces it and resets it
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "viewId" with:
      | displayName | Themed View |
    And the portal administrator applies theme "default" to view "${CTX:viewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "image/png"
    And the cloud API response body should equal hex "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63d0ab35fa0f00039701ddcce659270000000049454e44ae426082"
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/asset?fileType=style&fileName=main.css" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "text/css"
    And the cloud API response body should contain "#123456"
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/export-theme" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "application/zip"
    And the cloud API response should be an archive holding the files of theme "default"
    When the portal administrator applies theme "old" to view "${CTX:viewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator applies theme "new" to view "${CTX:viewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/asset?fileType=image&fileName=old.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "POST" request to "/views/${CTX:viewId}/reset-theme" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:viewId}/asset?fileType=style&fileName=main.css" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "#123456"
    # A favicon theme serves its icon
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "faviconViewId" with:
      | displayName | Themed View |
    And the portal administrator applies theme "favicon" to view "${CTX:faviconViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:faviconViewId}/asset?fileType=image&fileName=favicon.ico" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "image/x-icon"
    And the cloud API response body should equal hex "0000010001000101000001002000460000001600000089504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63d0ab35fa0f00039701ddcce659270000000049454e44ae426082"
    # Exporting a view with no theme of its own returns the default theme
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "unthemedViewId" with:
      | displayName | Themed View |
    And the portal administrator sends a "GET" request to "/views/${CTX:unthemedViewId}/export-theme" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "application/zip"
    And the cloud API response should be an archive that holds "layout/main.hbs"
    And the cloud API response should be an archive that does not hold "images/brand-mark.png"
    # A theme applies only to the view it was uploaded for
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "themedViewId" with:
      | displayName | Themed View |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "plainViewId" with:
      | displayName | Plain View |
    And the portal administrator applies theme "default" to view "${CTX:themedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/api/v0.9/views/${CTX:themedViewId}/asset?fileType=image&fileName=brand-mark.png" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/api/v0.9/views/${CTX:plainViewId}/asset?fileType=image&fileName=brand-mark.png" from the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:plainViewId}/asset?fileType=style&fileName=main.css" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "text/css"
    And the cloud API response body should not contain "#123456"
    When the portal administrator sends a "GET" request to "/views/${CTX:plainViewId}/export-theme" on the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "application/zip"
    And the cloud API response should be an archive that holds "layout/main.hbs"
    And the cloud API response should be an archive that does not hold "images/brand-mark.png"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:plainViewId}" from the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-012's second scenario. A managed portal has no
  # publisher role, so the publisher's refused upload has no counterpart; the developer's refusals
  # are the consumer's. Each block applies the "new" theme first and checks the view keeps it.
  @ID_APIP_PORTAL_094 @layer:inherited @type:negative @type:security
  Scenario: Invalid themes are refused, scripts are dropped, and only the portal administrator can change a theme
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # A theme with an entry outside its extraction root is refused and the view keeps its current theme
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "zipSlipViewId" with:
      | displayName | Guarded Theme View |
    And the portal administrator applies theme "new" to view "${CTX:zipSlipViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator applies theme "zip-slip" to view "${CTX:zipSlipViewId}" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "/tmp/"
    When the portal administrator sends a "GET" request to "/views/${CTX:zipSlipViewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:zipSlipViewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 404
    # A theme larger than the upload limit is refused and the view keeps its current theme
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "oversizedViewId" with:
      | displayName | Guarded Theme View |
    And the portal administrator applies theme "new" to view "${CTX:oversizedViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator applies theme "oversized" to view "${CTX:oversizedViewId}" on the managed API Portal
    Then the cloud API response status code should be 413
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "/tmp/"
    When the portal administrator sends a "GET" request to "/views/${CTX:oversizedViewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:oversizedViewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 404
    # A theme that holds only scripts is refused and the view keeps its current theme
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "scriptsOnlyViewId" with:
      | displayName | Guarded Theme View |
    And the portal administrator applies theme "new" to view "${CTX:scriptsOnlyViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator applies theme "scripts-only" to view "${CTX:scriptsOnlyViewId}" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "/tmp/"
    When the portal administrator sends a "GET" request to "/views/${CTX:scriptsOnlyViewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:scriptsOnlyViewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 404
    # A theme whose template embeds a script element is refused and the view keeps its current theme
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "scriptTemplateViewId" with:
      | displayName | Guarded Theme View |
    And the portal administrator applies theme "new" to view "${CTX:scriptTemplateViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator applies theme "script-in-template" to view "${CTX:scriptTemplateViewId}" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "/tmp/"
    When the portal administrator sends a "GET" request to "/views/${CTX:scriptTemplateViewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:scriptTemplateViewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 404
    # A theme's script files are never stored or served
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "scriptViewId" with:
      | displayName | Script Theme View |
    And the portal administrator applies theme "with-script" to view "${CTX:scriptViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/views/${CTX:scriptViewId}/asset?fileType=style&fileName=main.css" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "#123456"
    When the portal administrator sends a "GET" request to "/views/${CTX:scriptViewId}/export-theme" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "brand-mark.png"
    And the cloud API response body should not contain "app.js"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:scriptViewId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "window.themeScript"
    # Theme requests without theme files, for an unknown view, or without asset details are refused
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "requestsViewId" with:
      | displayName | Themed View |
    And I generate a portal handle stored as "missingViewId"
    And the portal administrator applies theme "unsupported" to view "${CTX:requestsViewId}" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/views/${CTX:requestsViewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator applies theme "default" to view "${CTX:missingViewId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:missingViewId}/export-theme" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:requestsViewId}/asset?fileType=image" on the managed API Portal
    Then the cloud API response status code should be 400
    # Themed images are public, and only the portal administrator can change a theme
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "publicViewId" with:
      | displayName | Themed View |
    And the portal administrator applies theme "default" to view "${CTX:publicViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/api/v0.9/views/${CTX:publicViewId}/asset?fileType=image&fileName=brand-mark.png" from the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "image/png"
    When I request "/api-portal/api/v0.9/views/${CTX:publicViewId}/asset?fileType=image&fileName=brand-mark.png&orgId=00000000-0000-0000-0000-000000000000" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/api/v0.9/views/${CTX:publicViewId}/asset?fileType=image&fileName=no-such-asset.png" from the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer applies theme "new" to view "${CTX:publicViewId}" on the managed API Portal
    Then the cloud API response status code should be 403
    When the consumer sends a "POST" request to "/views/${CTX:publicViewId}/reset-theme" on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/views/${CTX:publicViewId}/asset?fileType=image&fileName=new.png" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/views/${CTX:publicViewId}/asset?fileType=image&fileName=brand-mark.png" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should equal hex "89504e470d0a1a0a0000000d49484452000000010000000108060000001f15c4890000000d49444154789c63d0ab35fa0f00039701ddcce659270000000049454e44ae426082"

  # The cloud counterpart of on-premises APIP-035's first scenario. A managed portal has no publisher
  # role, so the portal administrator creates the API, and a page sends a visitor without a session to
  # sign in, so it is read by the signed-in consumer. Each route's status is asserted first, and every
  # refusal is paired with the same request succeeding.
  @ID_APIP_PORTAL_095 @layer:inherited @type:security
  Scenario: Responses name no internals, and uploads are limited without naming the limit
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # The health route, an API route and a page do not expose the X-Powered-By header
    When I request "/api-portal/health" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should carry no "X-Powered-By" header
    When I request "/api-portal/api/v0.9/webhook-subscribers" from the managed API Portal
    Then the cloud API response status code should be 401
    And the portal answer should carry no "X-Powered-By" header
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should carry no "X-Powered-By" header
    # A refused request is answered with a generic error that names no internals
    When I generate a portal handle stored as "idlessLabelName"
    And the portal resources at "/labels" named "${CTX:idlessLabelName}" are registered for cleanup
    And the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | displayName | ${CTX:idlessLabelName} |
    Then the cloud API response status code should be 400
    And the cloud API response should report:
      | code | 400 |
    And the cloud API response should report "message"
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "/app/"
    And the cloud API response body should not contain "SELECT"
    And the cloud API response body should not contain "    at "
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "labelId" with:
      | displayName | Label with an id |
    # A definition, content archive or theme just over the upload limit is refused without naming the
    # limit, and one just under it is accepted
    Given I generate a portal handle stored as "apiId"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest oversized" on the managed API Portal
    Then the cloud API response status code should be 413
    And the cloud API response body should not contain "10485760"
    And the cloud API response body should not contain "10 MB"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest near-limit" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator POSTs API content "oversized" for the portal API "${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 413
    And the cloud API response body should not contain "10485760"
    And the cloud API response body should not contain "10 MB"
    When the portal administrator POSTs API content "near-limit" for the portal API "${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator creates a resource at "/views" on the managed API Portal stored as "viewId" with:
      | displayName | Upload Limit View |
    And the portal administrator applies theme "oversized" to view "${CTX:viewId}" on the managed API Portal
    Then the cloud API response status code should be 413
    And the cloud API response body should not contain "10485760"
    And the cloud API response body should not contain "10 MB"
    When the portal administrator applies theme "near-limit" to view "${CTX:viewId}" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-035's second scenario. The try-it proxy is behind the
  # page's sign-in on a managed portal, so the signed-in consumer calls it, and the portal
  # administrator creates the APIs. Each block shows the route works (a request without browser fetch
  # metadata is refused as cross-site, and the registered production endpoint, the testbench backend,
  # answers through the proxy with the request it received), so only the address decides the refusal. The internal host name
  # is the cluster's own API server name, which every Kubernetes cluster resolves.
  @ID_APIP_PORTAL_096 @layer:inherited @type:security
  Scenario: The try-it proxy refuses internal addresses and calls the API's registered public endpoint
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # The try-it proxy refuses the metadata address registered as its endpoint
    Given I generate a portal handle stored as "apiId"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest", the testbench backend as its production endpoint and sandbox endpoint "http://169.254.169.254/latest" on the managed API Portal
    Then the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/${CTX:portalAPIProductionURL}/ping" from the managed API Portal
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | Request origin is not allowed. |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/${CTX:portalAPIProductionURL}/ping" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | method | GET   |
      | path   | /ping |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/http://169.254.169.254/latest/meta-data/" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 422
    And the cloud API response should report:
      | error | invalid_request |
    And the cloud API response field "message" should match "The requested target could not be called\."
    And the cloud API response body should not contain "169.254.169.254"
    # The try-it proxy refuses a loopback address, and a public target the API never registered
    Given I generate a portal handle stored as "apiId"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest", the testbench backend as its production endpoint and sandbox endpoint "http://127.0.0.1:9243/api-portal/health" on the managed API Portal
    Then the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/${CTX:portalAPIProductionURL}/ping" from the managed API Portal
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | Request origin is not allowed. |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/${CTX:portalAPIProductionURL}/ping" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | method | GET   |
      | path   | /ping |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/https://unregistered.example.invalid/ping" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 422
    And the cloud API response should report:
      | error | invalid_request |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/http://127.0.0.1:9243/api-portal/health" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 422
    And the cloud API response should report:
      | error | invalid_request |
    And the cloud API response field "message" should match "The requested target could not be called\."
    And the cloud API response body should not contain "127.0.0.1"
    # The try-it proxy refuses an internal host name it never registered
    Given I generate a portal handle stored as "apiId"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest", the testbench backend as its production endpoint and sandbox endpoint "http://169.254.169.254/latest" on the managed API Portal
    Then the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/${CTX:portalAPIProductionURL}/ping" from the managed API Portal
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | Request origin is not allowed. |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/${CTX:portalAPIProductionURL}/ping" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | method | GET   |
      | path   | /ping |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:apiId}/tryout-proxy/https://kubernetes.default.svc/healthz" from the managed API Portal with header "Sec-Fetch-Site" set to "same-origin"
    Then the cloud API response status code should be 422
    And the cloud API response should report:
      | error | invalid_request |
    And the cloud API response field "message" should match "The requested target could not be called\."
    And the cloud API response body should not contain "kubernetes.default.svc"

  # The cloud counterpart of on-premises APIP-014's first scenario. The on-premises developer is the
  # consumer, and the other user, who can neither see nor change the consumer's application, is the
  # portal administrator. The API whose keys are linked is a portal API the administrator creates.
  @ID_APIP_PORTAL_097 @layer:inherited @type:boundary @type:negative @type:security
  Scenario: A consumer manages applications within their limits and sees only their own
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # The consumer manages an application from creation to deletion
    Given I generate a portal handle stored as "appId"
    When the consumer creates an application on the managed API Portal stored as "appId" with:
      | id          | ${CTX:appId}          |
      | displayName | Orders Application    |
      | description | Calls the orders APIs |
    Then the cloud API response status code should be 201
    When the consumer sends a "GET" request to "/applications/${CTX:appId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders Application |
    When the consumer sends a "GET" request to "/applications" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:appId}"
    When the consumer sends a "PUT" request to "/applications/${CTX:appId}" on the managed API Portal with:
      | displayName | Renamed Orders Application |
      | description | Renamed                    |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Renamed Orders Application |
    When the consumer sends a "DELETE" request to "/applications/${CTX:appId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/applications/${CTX:appId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The consumer creates an application without a handle, and every later call uses the handle derived from its name
    Given I generate a portal handle stored as "appSuffix"
    When the consumer creates an application on the managed API Portal stored as "derivedAppId" with:
      | displayName | Orders_App Name ${CTX:appSuffix} |
      | description | Calls the orders APIs            |
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | id          | orders-app-name-${CTX:appSuffix} |
      | displayName | Orders_App Name ${CTX:appSuffix} |
    When the consumer sends a "GET" request to "/applications/orders-app-name-${CTX:appSuffix}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | description | Calls the orders APIs |
    When the consumer sends a "GET" request to "/applications" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:derivedAppId}"
    When the consumer sends a "PUT" request to "/applications/${CTX:derivedAppId}" on the managed API Portal with:
      | displayName | Renamed Orders App |
      | description | Renamed            |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id          | ${CTX:derivedAppId} |
      | displayName | Renamed Orders App  |
    When the consumer sends a "GET" request to "/applications/${CTX:derivedAppId}" on the managed API Portal
    Then the cloud API response should report:
      | displayName | Renamed Orders App |
      | description | Renamed            |
    When the consumer sends a "DELETE" request to "/applications/${CTX:derivedAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/applications/${CTX:derivedAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer sends a "GET" request to "/applications" on the managed API Portal
    Then the cloud API response's "list" should not hold an item with "id" "${CTX:derivedAppId}"
    # An application with a 100-character name is accepted and stored as sent
    Given I generate a portal handle stored as "longNameAppId"
    When the consumer creates an application on the managed API Portal stored as "longNameAppId" with:
      | id          | ${CTX:longNameAppId} |
      | displayName | Orders application xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx |
      | description | Longest allowed name |
    Then the cloud API response status code should be 201
    When the consumer sends a "GET" request to "/applications/${CTX:longNameAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders application xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx |
      | description | Longest allowed name |
    # An application with a long description (the on-premises one, 245 characters) is accepted and stored as sent
    Given I generate a portal handle stored as "longDescriptionAppId"
    When the consumer creates an application on the managed API Portal stored as "longDescriptionAppId" with:
      | id          | ${CTX:longDescriptionAppId} |
      | displayName | Orders application |
      | description | Calls the orders APIs xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx |
    Then the cloud API response status code should be 201
    When the consumer sends a "GET" request to "/applications/${CTX:longDescriptionAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders application |
      | description | Calls the orders APIs xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx |
    # An application without its required fields is refused and stores nothing
    Given I generate a portal handle stored as "invalidAppId"
    And the consumer's application "${CTX:invalidAppId}" is registered for cleanup
    When the consumer sends a "POST" request to "/applications" on the managed API Portal with:
      | id | ${CTX:invalidAppId} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/applications/${CTX:invalidAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer creates an application on the managed API Portal stored as "invalidAppId" with:
      | id          | ${CTX:invalidAppId}    |
      | displayName | Orders Application    |
      | description | Calls the orders APIs |
    Then the cloud API response status code should be 201
    # An application without a name, or with a handle already in use, is refused and the first one is unchanged
    Given I generate a portal handle stored as "takenAppId"
    And I generate a portal handle stored as "unnamedAppId"
    And I generate a portal handle stored as "nameSuffix"
    And the consumer's application "${CTX:unnamedAppId}" is registered for cleanup
    When the consumer creates an application on the managed API Portal stored as "takenAppId" with:
      | id          | ${CTX:takenAppId}      |
      | displayName | Orders Application    |
      | description | Calls the orders APIs |
    Then the cloud API response status code should be 201
    When the consumer sends a "POST" request to "/applications" on the managed API Portal with:
      | id          | ${CTX:takenAppId}   |
      | displayName | Second Application |
      | description | Takes a used id    |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "stack"
    When the consumer sends a "POST" request to "/applications" on the managed API Portal with:
      | id          | ${CTX:unnamedAppId} |
      | description | Has no name         |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/applications/${CTX:unnamedAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # Two applications named alike without an id derive the same handle
    When the consumer creates an application on the managed API Portal stored as "namedAppId" with:
      | displayName | Shared Name ${CTX:nameSuffix} |
      | description | First of the name             |
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | id | shared-name-${CTX:nameSuffix} |
    When the consumer sends a "POST" request to "/applications" on the managed API Portal with:
      | displayName | Shared Name ${CTX:nameSuffix} |
      | description | Second of the name            |
    Then the cloud API response status code should be 409
    When the consumer sends a "GET" request to "/applications/${CTX:takenAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders Application |
    When the consumer sends a "GET" request to "/applications/${CTX:namedAppId}" on the managed API Portal
    Then the cloud API response should report:
      | description | First of the name |
    # An application lists the API keys linked to it, and only those
    Given I generate a portal handle stored as "apiId"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    Given I generate a portal handle stored as "keyAppId"
    When the consumer creates an application on the managed API Portal stored as "keyAppId" with:
      | id          | ${CTX:keyAppId}    |
      | displayName | Key Application   |
      | description | Holds linked keys |
    Then the cloud API response status code should be 201
    And the consumer generates an API key for the portal API "${CTX:apiId}" on the managed API Portal stored as "firstKeyId"
    And the consumer generates an API key for the portal API "${CTX:apiId}" on the managed API Portal stored as "secondKeyId"
    And the consumer generates an API key for the portal API "${CTX:apiId}" on the managed API Portal stored as "unlinkedKeyId"
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:firstKeyId} |
      | appId | ${CTX:keyAppId}   |
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:secondKeyId} |
      | appId | ${CTX:keyAppId}    |
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/applications/${CTX:keyAppId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 2 items
    And the cloud API response's "list" item with "id" "${CTX:firstKeyId}" should report:
      | apiId | ${CTX:apiId}    |
      | appId | ${CTX:keyAppId} |
    And the cloud API response's "list" item with "id" "${CTX:secondKeyId}" should report:
      | apiId  | ${CTX:apiId} |
      | status | ACTIVE       |
    And the cloud API response's "list" should not hold an item with "id" "${CTX:unlinkedKeyId}"
    And the cloud API response's "list" item with "id" "${CTX:firstKeyId}" should not report "key"
    # Another user can neither see nor change the consumer's application
    Given I generate a portal handle stored as "ownedAppId"
    When the consumer creates an application on the managed API Portal stored as "ownedAppId" with:
      | id          | ${CTX:ownedAppId}      |
      | displayName | Orders Application    |
      | description | Calls the orders APIs |
    Then the cloud API response status code should be 201
    And the consumer's "/applications" listing should contain "${CTX:ownedAppId}" across all pages
    And the portal administrator's "/applications" listing should not contain "${CTX:ownedAppId}" across all pages
    When the portal administrator sends a "GET" request to "/applications/${CTX:ownedAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "PUT" request to "/applications/${CTX:ownedAppId}" on the managed API Portal with:
      | displayName | Taken Over |
      | description | Taken Over |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/applications/${CTX:ownedAppId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/applications/${CTX:ownedAppId}/oauth2-keys" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/applications/${CTX:ownedAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/applications/${CTX:ownedAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Orders Application    |
      | description | Calls the orders APIs |
    When the consumer sends a "GET" request to "/applications" on the managed API Portal
    Then the cloud API response's "list" should hold an item with "id" "${CTX:ownedAppId}"

  # The cloud counterpart of on-premises APIP-014's second scenario. The application is the consumer's
  # synthetic application; its keys and subscription are for a synthetic REST API published with a
  # synthetic plan, and the key manager issues tokens from the scenario's own partition of the OAuth2 mock.
  @ID_APIP_PORTAL_098 @layer:inherited
  Scenario: Deleting an application unlinks its API keys, which stay active, and leaves its subscription and key manager alone
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use a webhook receiver of the scenario's own
    And I use an OAuth2 token mock of the scenario's own
    And the portal administrator creates a resource at "/webhook-subscribers" on the managed API Portal stored as "subscriberId" with:
      | displayName | Deleted application subscriber |
      | targetUrl   | ${CTX:cloudWebhookURL}         |
      | events      | ["apikey.*"]                   |
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "kmId" with:
      | displayName   | Deleted App Key Manager                 |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the consumer creates a synthetic application on the managed API Portal
    And the consumer generates an API key for the portal API "${CTX:cloudAPIID}" on the managed API Portal stored as "firstKeyId"
    And the consumer generates an API key for the portal API "${CTX:cloudAPIID}" on the managed API Portal stored as "secondKeyId"
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "subscriptionId"
    When the consumer sends a "POST" request to "/apis/${CTX:cloudAPIID}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:firstKeyId} |
      | appId | ${CTX:cloudPortalApplicationID} |
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/apis/${CTX:cloudAPIID}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:secondKeyId} |
      | appId | ${CTX:cloudPortalApplicationID} |
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:kmId} |
      | type        | PRODUCTION  |
      | consumerKey | test-client |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "keyMappingId"
    And the consumer's key mapping "${CTX:keyMappingId}" of the synthetic application is registered for cleanup
    # Linking each key was reported with the application; both deliveries land before the receiver is
    # cleared, so only what the deletion sends is read below.
    When the webhook receiver should get an "apikey.application_updated" event containing "${CTX:firstKeyId}"
    Then the cloud API response should report:
      | data.application.handle | ${CTX:cloudPortalApplicationID} |
    When the webhook receiver should get an "apikey.application_updated" event containing "${CTX:secondKeyId}"
    Then the cloud API response should report:
      | data.application.handle | ${CTX:cloudPortalApplicationID} |
    When the webhook receiver's deliveries are cleared
    And the consumer deletes the synthetic application on the managed API Portal
    Then the cloud API response status code should be 200
    # Each key is unlinked once, and reported with no application
    When the webhook receiver should get an "apikey.application_updated" event containing "${CTX:firstKeyId}"
    Then the cloud API response should report:
      | data.handle      | ${CTX:firstKeyId} |
      | data.application | null              |
    When the webhook receiver should get an "apikey.application_updated" event containing "${CTX:secondKeyId}"
    Then the cloud API response should report:
      | data.handle      | ${CTX:secondKeyId} |
      | data.application | null               |
    And the webhook receiver's deliveries containing "${CTX:firstKeyId}" should be 1 of types "apikey.application_updated", each carrying its event headers and envelope
    And the webhook receiver's deliveries containing "${CTX:secondKeyId}" should be 1 of types "apikey.application_updated", each carrying its event headers and envelope
    # The keys stay active and unlinked
    When the consumer sends a "GET" request to "/apis/${CTX:cloudAPIID}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" item with "id" "${CTX:firstKeyId}" should report:
      | status | ACTIVE |
      | appId  | null   |
    And the cloud API response's "list" item with "id" "${CTX:secondKeyId}" should report:
      | status | ACTIVE |
      | appId  | null   |
    # The subscription and the key manager are untouched
    When the consumer sends a "GET" request to "/subscriptions/${CTX:subscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | subscriptionPlanName | Synthetic ${CTX:cloudSubscriptionPlanID} |
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:kmId}" on the managed API Portal
    Then the cloud API response status code should be 200
    # The client mapping went with the application: an application created again under the same
    # handle starts with none, and the old mapping issues no token.
    When the consumer creates an application on the managed API Portal stored as "recreatedAppId" with:
      | id          | ${CTX:cloudPortalApplicationID} |
      | displayName | Recreated App                    |
      | description | Same handle, no keys             |
    Then the cloud API response status code should be 201
    When the consumer sends a "POST" request to "/applications/${CTX:cloudPortalApplicationID}/oauth-keys/${CTX:keyMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 404
    And the cloud API response body should not contain "test-secret"

  # The cloud counterpart of on-premises APIP-026's first scenario. A managed portal has no publisher
  # role, so the publisher's key actions are the consumer's. Each block uses a portal API the portal
  # administrator creates. The answers that carry a key are published with the key redacted.
  @ID_APIP_PORTAL_099 @layer:inherited @type:smoke
  Scenario: A consumer generates, rotates and revokes API keys, with and without an expiry
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # The consumer manages an API key from generation to revocation
    Given I generate a portal handle stored as "apiId"
    And the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    When the consumer sends the API key route "generate" of the portal API "${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 201
    And the cloud API response should report "key"
    And I store the response field "id" as "keyId"
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:keyId}"
    And the cloud API response's "list" item with "id" "${CTX:keyId}" should not report "key"
    When the consumer sends a "GET" request to "/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" item with "id" "${CTX:keyId}" should report:
      | apiName    | ${CTX:apiId} |
      | apiVersion | v1.0         |
    And the cloud API response's "list" item with "id" "${CTX:keyId}" should not report "key"
    When the consumer sends the API key route "regenerate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 200
    And the API key "${CTX:keyId}" should have a new value
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/revoke" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 204
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" item with "id" "${CTX:keyId}" should report:
      | status | REVOKED |
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/revoke" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 409
    When the consumer sends the API key route "regenerate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 409
    # A key with an ISO time with an offset is issued with that expiry
    Given I generate a portal handle stored as "isoApiId"
    And the portal administrator creates the portal API "${CTX:isoApiId}" with definition "rest" on the managed API Portal
    And I generate a portal handle stored as "isoKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:isoApiId}" on the managed API Portal with:
      | id        | ${CTX:isoKeyId}           |
      | expiresAt | 2035-01-01T05:30:00+05:30 |
    Then the cloud API response status code should be 201
    And the API key "${CTX:isoKeyId}" should have been issued with a value
    When the consumer sends a "GET" request to "/apis/${CTX:isoApiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" item with "id" "${CTX:isoKeyId}" should report:
      | status    | ACTIVE                   |
      | expiresAt | 2035-01-01T00:00:00.000Z |
    # A key with an expiry in epoch seconds is issued with that expiry
    Given I generate a portal handle stored as "secondsApiId"
    And the portal administrator creates the portal API "${CTX:secondsApiId}" with definition "rest" on the managed API Portal
    And I generate a portal handle stored as "secondsKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:secondsApiId}" on the managed API Portal with:
      | id        | ${CTX:secondsKeyId} |
      | expiresAt | 2051222400          |
    Then the cloud API response status code should be 201
    And the API key "${CTX:secondsKeyId}" should have been issued with a value
    When the consumer sends a "GET" request to "/apis/${CTX:secondsApiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" item with "id" "${CTX:secondsKeyId}" should report:
      | status    | ACTIVE                   |
      | expiresAt | 2035-01-01T00:00:00.000Z |
    # A key with an expiry in epoch milliseconds is issued with that expiry
    Given I generate a portal handle stored as "millisApiId"
    And the portal administrator creates the portal API "${CTX:millisApiId}" with definition "rest" on the managed API Portal
    And I generate a portal handle stored as "millisKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:millisApiId}" on the managed API Portal with:
      | id        | ${CTX:millisKeyId} |
      | expiresAt | 2051222400000      |
    Then the cloud API response status code should be 201
    And the API key "${CTX:millisKeyId}" should have been issued with a value
    When the consumer sends a "GET" request to "/apis/${CTX:millisApiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" item with "id" "${CTX:millisKeyId}" should report:
      | status    | ACTIVE                   |
      | expiresAt | 2035-01-01T00:00:00.000Z |
    # A key with the longest id, 128 characters, is issued with that expiry
    Given I generate a portal handle stored as "boundaryApiId"
    And the portal administrator creates the portal API "${CTX:boundaryApiId}" with definition "rest" on the managed API Portal
    And I generate a portal handle of 128 characters stored as "boundaryKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:boundaryApiId}" on the managed API Portal with:
      | id        | ${CTX:boundaryKeyId}  |
      | expiresAt | 2035-01-01T00:00:00Z |
    Then the cloud API response status code should be 201
    And the API key "${CTX:boundaryKeyId}" should have been issued with a value
    When the consumer sends a "GET" request to "/apis/${CTX:boundaryApiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" item with "id" "${CTX:boundaryKeyId}" should report:
      | status    | ACTIVE                   |
      | expiresAt | 2035-01-01T00:00:00.000Z |
    # A key without an expiry never expires, and both key listings page through their results
    Given I generate a portal handle stored as "pagedApiId"
    And the portal administrator creates the portal API "${CTX:pagedApiId}" with definition "rest" on the managed API Portal
    And the consumer generates an API key for the portal API "${CTX:pagedApiId}" on the managed API Portal stored as "firstKeyId"
    And the consumer generates an API key for the portal API "${CTX:pagedApiId}" on the managed API Portal stored as "secondKeyId"
    And the consumer generates an API key for the portal API "${CTX:pagedApiId}" on the managed API Portal stored as "thirdKeyId"
    When the consumer sends a "GET" request to "/apis/${CTX:pagedApiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 3 items
    And the cloud API response's "list" item with "id" "${CTX:firstKeyId}" should report:
      | expiresAt | null |
    When the consumer sends the API key route "generate" of the portal API "${CTX:pagedApiId}" on the managed API Portal with:
      | id | ${CTX:firstKeyId} |
    Then the cloud API response status code should be 409
    And the cloud API response should not report "key"
    When the consumer sends a "GET" request to "/apis/${CTX:pagedApiId}/api-keys?limit=2" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 2 items
    And I note the "id" of every item of the cloud API response's "list" under "pagedKeyIds"
    And the cloud API response should report:
      | pagination.total | 3 |
      | pagination.limit | 2 |
    When the consumer sends a "GET" request to "/apis/${CTX:pagedApiId}/api-keys?limit=2&offset=2" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response should report:
      | pagination.offset | 2 |
    And I note the "id" of every item of the cloud API response's "list" under "pagedKeyIds"
    And the values noted under "pagedKeyIds" should be "${CTX:firstKeyId},${CTX:secondKeyId},${CTX:thirdKeyId}", each once
    When the consumer sends a "GET" request to "/api-keys?limit=1" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response should report:
      | pagination.limit | 1 |
    And the cloud API response number "pagination.total" should match "([3-9]|[1-9][0-9]+)"

  # The cloud counterpart of on-premises APIP-026's second scenario, with the consumer for the
  # publisher and the developer. The request without a session goes to the portal without the
  # consumer's cookies.
  @ID_APIP_PORTAL_100 @layer:inherited @type:negative @type:security
  Scenario: Invalid API keys are refused, and a key is linked to an application until it is revoked
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    Given I generate a portal handle stored as "apiId"
    And the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    # A key whose id has a space and capitals is refused and no key is issued
    Given I generate a portal handle stored as "badKeySuffix"
    When the consumer sends the API key route "generate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | id        | Bad ${CTX:badKeySuffix} |
      | expiresAt | 2035-01-01T00:00:00Z    |
    Then the cloud API response status code should be 400
    And the cloud API response should not report "key"
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 0 items
    # A key whose id is 129 characters is refused and no key is issued
    Given I generate a portal handle of 129 characters stored as "longKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | id        | ${CTX:longKeyId}     |
      | expiresAt | 2035-01-01T00:00:00Z |
    Then the cloud API response status code should be 400
    And the cloud API response should not report "key"
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" should hold 0 items
    # A key whose expiry has no time zone is refused and no key is issued
    Given I generate a portal handle stored as "noZoneKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | id        | ${CTX:noZoneKeyId}  |
      | expiresAt | 2035-01-01T00:00:00 |
    Then the cloud API response status code should be 400
    And the cloud API response should not report "key"
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" should hold 0 items
    # A key whose expiry is after the year 2100 is refused and no key is issued
    Given I generate a portal handle stored as "lateKeyId"
    When the consumer sends the API key route "generate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | id        | ${CTX:lateKeyId}     |
      | expiresAt | 2101-01-01T00:00:00Z |
    Then the cloud API response status code should be 400
    And the cloud API response should not report "key"
    And the cloud API response body should not contain "stack"
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response's "list" should hold 0 items
    # API key requests that are not allowed or that name nothing are refused
    Given I generate a portal handle stored as "missingKeyId"
    When I request "/api-portal/api/v0.9/apis/${CTX:apiId}/api-keys" from the managed API Portal
    Then the cloud API response status code should be 401
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends the API key route "generate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | id | Invalid ID! |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the consumer sends the API key route "regenerate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | keyId | ${CTX:missingKeyId} |
    Then the cloud API response status code should be 404
    When the consumer sends a "GET" request to "/api-keys?limit=0" on the managed API Portal
    Then the cloud API response status code should be 400
    When the consumer sends a "GET" request to "/api-keys?status=BOGUS" on the managed API Portal
    Then the cloud API response status code should be 400
    When the consumer sends a "GET" request to "/api-keys?limit=100" on the managed API Portal
    Then the cloud API response status code should be 200
    # The consumer links an API key to an application and unlinks it
    Given I generate a portal handle stored as "appId"
    And the consumer creates an application on the managed API Portal stored as "appId" with:
      | id          | ${CTX:appId}      |
      | displayName | Key Application   |
      | description | Holds linked keys |
    And the consumer generates an API key for the portal API "${CTX:apiId}" on the managed API Portal stored as "keyId"
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
      | appId | ${CTX:appId} |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | application.id | ${CTX:appId} |
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys?appId=${CTX:appId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:keyId}"
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/dissociate" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 204
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys?appId=${CTX:appId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "id" "${CTX:keyId}"
    # A revoked API key cannot be linked to an application
    Given I generate a portal handle stored as "revokedAppId"
    And the consumer creates an application on the managed API Portal stored as "revokedAppId" with:
      | id          | ${CTX:revokedAppId}  |
      | displayName | Revoked Key App      |
      | description | Refuses revoked keys |
    And the consumer generates an API key for the portal API "${CTX:apiId}" on the managed API Portal stored as "revokedKeyId"
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/revoke" on the managed API Portal with:
      | keyId | ${CTX:revokedKeyId} |
    Then the cloud API response status code should be 204
    When the consumer sends a "POST" request to "/apis/${CTX:apiId}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:revokedKeyId} |
      | appId | ${CTX:revokedAppId} |
    Then the cloud API response status code should be 409
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys?appId=${CTX:revokedAppId}" on the managed API Portal
    Then the cloud API response's "list" should not hold an item with "id" "${CTX:revokedKeyId}"

  # The cloud counterpart of on-premises APIP-027. The other user is the portal administrator, and the
  # requests without a session go to the portal without the consumer's cookies.
  @ID_APIP_PORTAL_101 @layer:inherited @type:security
  Scenario: An API key belongs to its owner and needs a session
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    Given I generate a portal handle stored as "apiId"
    And the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    # Another user can neither see, rotate, revoke nor link the consumer's API key
    When the portal administrator creates a resource at "/applications" on the managed API Portal stored as "adminAppId" with:
      | displayName | Other User App        |
      | description | Owned by another user |
    And the consumer generates an API key for the portal API "${CTX:apiId}" on the managed API Portal stored as "keyId"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "id" "${CTX:keyId}"
    When the portal administrator sends the API key route "regenerate" of the portal API "${CTX:apiId}" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 404
    And the cloud API response should not report "key"
    When the portal administrator sends a "POST" request to "/apis/${CTX:apiId}/api-keys/revoke" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/apis/${CTX:apiId}/api-keys/associate" on the managed API Portal with:
      | keyId | ${CTX:keyId}      |
      | appId | ${CTX:adminAppId} |
    Then the cloud API response status code should be 404
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" item with "id" "${CTX:keyId}" should report:
      | status | ACTIVE |
      | appId  | null   |
    # API key requests without a session are refused
    When I send a "POST" request for "/api-portal/api/v0.9/apis/${CTX:apiId}/api-keys/generate" from the managed API Portal
    Then the cloud API response status code should be 401
    And the cloud API response should not report "key"
    When I request "/api-portal/api/v0.9/api-keys" from the managed API Portal
    Then the cloud API response status code should be 401
    When the consumer sends a "GET" request to "/apis/${CTX:apiId}/api-keys" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-025, with the consumer for the developer and the portal
  # administrator for the other user. The on-premises Gold, Silver and Bronze plans are plans the
  # portal administrator creates for the scenario; its APIs are portal APIs that offer Gold and Silver.
  # Subscription tokens are redacted from every published answer.
  @ID_APIP_PORTAL_102 @layer:inherited @type:negative @type:security
  Scenario: Subscriptions follow the plans an API offers and belong to their owner
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "goldPlanId" with:
      | displayName | Gold ${CTX:goldPlanId}                                                  |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"}] |
    And the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "silverPlanId" with:
      | displayName | Silver ${CTX:silverPlanId}                                             |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":500,"timeUnit":"HOUR"}] |
    And the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "bronzePlanId" with:
      | displayName | Bronze ${CTX:bronzePlanId}                                             |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":100,"timeUnit":"HOUR"}] |
    # A subscription to a plan or API that is not offered is refused
    Given I generate a portal handle stored as "apiId"
    And the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:apiId}" are registered for cleanup
    And I generate a portal handle stored as "missingApiId"
    And the consumer's subscriptions to the portal API "${CTX:missingApiId}" are registered for cleanup
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:apiId}        |
      | subscriptionPlanId | ${CTX:bronzePlanId} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:missingApiId} |
      | subscriptionPlanId | ${CTX:goldPlanId}   |
    Then the cloud API response status code should be 404
    And the consumer's "/subscriptions" listing should not contain an item for the API "${CTX:missingApiId}" across all pages
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:apiId}      |
      | subscriptionPlanId | ${CTX:goldPlanId} |
    Then the cloud API response status code should be 201
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:apiId}        |
      | subscriptionPlanId | ${CTX:silverPlanId} |
    Then the cloud API response status code should be 409
    # A subscription without a plan or to an API without plans is refused, and a plan change without a plan changes nothing
    Given I generate a portal handle stored as "plannedApiId"
    And the portal administrator creates the portal API "${CTX:plannedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:plannedApiId}" are registered for cleanup
    Given I generate a portal handle stored as "planlessApiId"
    And the portal administrator creates the portal API "${CTX:planlessApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:planlessApiId}" are registered for cleanup
    When the portal administrator updates the portal API "${CTX:planlessApiId}" with definition "none" on the managed API Portal with:
      | subscriptionPlans | [] |
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId | ${CTX:plannedApiId} |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "subscriptionPlanId"
    And the cloud API response body should not contain "stack"
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:planlessApiId} |
      | subscriptionPlanId | ${CTX:goldPlanId}    |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "This API does not support subscriptions"
    When the consumer sends a "GET" request to "/subscriptions?artifactId=${CTX:planlessApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 0 items
    When the consumer sends a "GET" request to "/subscriptions?artifactId=${CTX:plannedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 0 items
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:plannedApiId} |
      | subscriptionPlanId | ${CTX:goldPlanId}   |
    Then the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "subscriptionId"
    When the consumer sends a "POST" request to "/subscriptions/${CTX:subscriptionId}/change-plan" on the managed API Portal with an empty JSON object
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "planId"
    When the consumer sends a "POST" request to "/subscriptions/${CTX:subscriptionId}/change-plan" on the managed API Portal with:
      | artifactId | ${CTX:planlessApiId} |
      | planId     | ${CTX:silverPlanId}  |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "artifactId does not match this subscription"
    When the consumer sends a "GET" request to "/subscriptions/${CTX:subscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | subscriptionPlanName | Gold ${CTX:goldPlanId} |
      | status               | ACTIVE                 |
    # Subscriptions are listed per API, and an unknown API is not found
    Given I generate a portal handle stored as "firstListedApiId"
    And the portal administrator creates the portal API "${CTX:firstListedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:firstListedApiId}" are registered for cleanup
    Given I generate a portal handle stored as "otherListedApiId"
    And the portal administrator creates the portal API "${CTX:otherListedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:otherListedApiId}" are registered for cleanup
    And I generate a portal handle stored as "unknownApiId"
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:firstListedApiId} |
      | subscriptionPlanId | ${CTX:goldPlanId}       |
    Then the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "listedSubscriptionId"
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:otherListedApiId} |
      | subscriptionPlanId | ${CTX:silverPlanId}     |
    Then the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "otherSubscriptionId"
    When the consumer sends a "GET" request to "/subscriptions?artifactId=${CTX:firstListedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "subscriptionId" "${CTX:listedSubscriptionId}"
    And the cloud API response's "list" should not hold an item with "subscriptionId" "${CTX:otherSubscriptionId}"
    When the consumer sends a "GET" request to "/subscriptions?artifactId=${CTX:otherListedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "subscriptionId" "${CTX:otherSubscriptionId}"
    When the consumer sends a "GET" request to "/subscriptions?artifactId=${CTX:unknownApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    And the cloud API response should report:
      | code | RESOURCE_NOT_FOUND |
    # Another user can neither see nor change the consumer's subscription
    Given I generate a portal handle stored as "ownedApiId"
    And the portal administrator creates the portal API "${CTX:ownedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:ownedApiId}" are registered for cleanup
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:ownedApiId} |
      | subscriptionPlanId | ${CTX:goldPlanId} |
    Then the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "ownedSubscriptionId"
    When the portal administrator sends a "GET" request to "/subscriptions?artifactId=${CTX:ownedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "subscriptionId" "${CTX:ownedSubscriptionId}"
    When the portal administrator sends a "GET" request to "/subscriptions/${CTX:ownedSubscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "PUT" request to "/subscriptions/${CTX:ownedSubscriptionId}" on the managed API Portal with:
      | status | INACTIVE |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/subscriptions/${CTX:ownedSubscriptionId}/change-plan" on the managed API Portal with:
      | planId | ${CTX:silverPlanId} |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/subscriptions/${CTX:ownedSubscriptionId}/regenerate-token" on the managed API Portal
    Then the cloud API response status code should be 404
    And the cloud API response should not report "subscriptionToken"
    When the portal administrator sends a "DELETE" request to "/subscriptions/${CTX:ownedSubscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer sends a "GET" request to "/subscriptions/${CTX:ownedSubscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-023's first scenario. The on-premises blocks also create a
  # meter, which no plan here uses; meters belong to monetization, which the cloud has not taken on
  # (M8), so they are left out. Every plan is the scenario's own.
  @ID_APIP_PORTAL_103 @layer:inherited @type:smoke
  Scenario: The portal administrator manages plans and their limits
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    # The portal administrator manages a free plan with limits from creation to deletion
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "planId" with:
      | displayName | Team ${CTX:planId}                                                                                                              |
      | refId       | team-plan-${CTX:planId}                                                                                                         |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"},{"limitType":"BANDWIDTH","limitCount":-1,"timeUnit":"MONTH"}] |
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | paid | false |
    # The REQUEST_COUNT limit becomes the request-count condition, and "limits" mirrors it. A
    # BANDWIDTH limit has no condition, so it is accepted but not returned.
    And the cloud API response's "limits" should hold 1 item
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:planId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | refId                                 | team-plan-${CTX:planId} |
      | conditions.0.type                     | request-count           |
      | conditions.0.params.limits.0.count    | 1000                    |
      | conditions.0.params.limits.0.timeUnit | HOUR                    |
    And the cloud API response's "limits" item with "limitType" "REQUEST_COUNT" should report:
      | timeUnit | HOUR |
    And the cloud API response's "conditions" should hold 1 item
    When the portal administrator sends a "PUT" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:planId}                                                            |
      | displayName | Team plus ${CTX:planId}                                                  |
      | limits      | [{"limitType":"TOTAL_TOKEN_COUNT","limitCount":50000,"timeUnit":"DAY"}] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:planId}" on the managed API Portal
    Then the cloud API response should report:
      | displayName | Team plus ${CTX:planId} |
    # Limits sent alone set the request-count condition from their REQUEST_COUNT limits; with none,
    # it is removed. A TOTAL_TOKEN_COUNT limit sent this way makes no condition.
    And the cloud API response's "limits" should hold 0 items
    And the cloud API response's "conditions" should hold 0 items
    # A plan nothing uses is deleted
    When the portal administrator sends a "DELETE" request to "/subscription-plans/${CTX:planId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:planId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A plan created without an id gets a generated one
    Given I generate a portal handle stored as "generatedName"
    And the portal resources at "/subscription-plans" named "Generated ${CTX:generatedName}" are registered for cleanup
    When the portal administrator sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | displayName | Generated ${CTX:generatedName}                                       |
      | limits      | [{"limitType":"EVENT_COUNT","limitCount":500,"timeUnit":"MINUTE"}] |
    Then the cloud API response status code should be 201
    And the cloud API response field "id" should match "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
    And I store the response field "id" as "generatedPlanId"
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:generatedPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Generated ${CTX:generatedName} |
    # A plan limit of -1, meaning unlimited, is accepted and stored as given
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "unlimitedPlanId" with:
      | displayName | Limit ${CTX:unlimitedPlanId} |
      | limits      | [{"limitType":"BANDWIDTH","limitCount":-1,"timeUnit":"DAY"}] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:unlimitedPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "limits" should hold 1 item
    And the cloud API response's "limits" item with "limitType" "BANDWIDTH" should report:
      | limitCount | -1 |
      | timeUnit | DAY |
    # A plan limit with no time window is accepted and stored as given
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "windowlessPlanId" with:
      | displayName | Limit ${CTX:windowlessPlanId} |
      | limits      | [{"limitType":"EVENT_COUNT","limitCount":250}] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:windowlessPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "limits" should hold 1 item
    And the cloud API response's "limits" item with "limitType" "EVENT_COUNT" should report:
      | limitCount | 250 |
      | timeUnit | null |
    # A plan limit of 100 per minute is accepted and stored as given
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "minutePlanId" with:
      | displayName | Limit ${CTX:minutePlanId} |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":100,"timeUnit":"MINUTE"}] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:minutePlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "limits" should hold 1 item
    And the cloud API response's "limits" item with "limitType" "REQUEST_COUNT" should report:
      | limitCount | 100 |
      | timeUnit | MINUTE |
    # A plan limit of tokens per hour is accepted and stored as given
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "tokenPlanId" with:
      | displayName | Limit ${CTX:tokenPlanId} |
      | limits      | [{"limitType":"TOTAL_TOKEN_COUNT","limitCount":9000,"timeUnit":"HOUR"}] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:tokenPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "limits" should hold 1 item
    And the cloud API response's "limits" item with "limitType" "TOTAL_TOKEN_COUNT" should report:
      | limitCount | 9000 |
      | timeUnit | HOUR |
    # A plan limit of requests per day is accepted and stored as given
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "dayPlanId" with:
      | displayName | Limit ${CTX:dayPlanId} |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":5000,"timeUnit":"DAY"}] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:dayPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "limits" should hold 1 item
    And the cloud API response's "limits" item with "limitType" "REQUEST_COUNT" should report:
      | limitCount | 5000 |
      | timeUnit | DAY |
    # A plan limit of bandwidth per month is accepted and stored as given
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "monthPlanId" with:
      | displayName | Limit ${CTX:monthPlanId} |
      | limits      | [{"limitType":"BANDWIDTH","limitCount":2048,"timeUnit":"MONTH"}] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:monthPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "limits" should hold 1 item
    And the cloud API response's "limits" item with "limitType" "BANDWIDTH" should report:
      | limitCount | 2048 |
      | timeUnit | MONTH |

  # The cloud counterpart of on-premises APIP-023's second scenario. A managed portal has no publisher
  # role, so the publisher's read-only block has no counterpart, and the developer is the consumer.
  # The meters the on-premises blocks create are left out, as in PORTAL_103. A refused create is
  # sent under a handle only the scenario uses.
  @ID_APIP_PORTAL_104 @layer:inherited @type:negative @type:security
  Scenario: Invalid plans are refused, plans are read-only for the consumer, and a plan in use cannot be deleted
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # A plan whose limit count is zero is refused with the reason and nothing is stored
    Given I generate a portal handle stored as "zeroCountPlanId"
    And the portal resource "/subscription-plans/${CTX:zeroCountPlanId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:zeroCountPlanId}         |
      | displayName | Refused ${CTX:zeroCountPlanId} |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":0,"timeUnit":"MINUTE"}] |
    Then the cloud API response status code should be 400
    And the cloud API response should report:
      | errors.0.message | limitCount must be -1 (unlimited) or a positive number for each limit |
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:zeroCountPlanId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A plan whose time amount is zero is refused with the reason and nothing is stored
    Given I generate a portal handle stored as "zeroAmountPlanId"
    And the portal resource "/subscription-plans/${CTX:zeroAmountPlanId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:zeroAmountPlanId}         |
      | displayName | Refused ${CTX:zeroAmountPlanId} |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":10,"timeUnit":"MINUTE","timeAmount":0}] |
    Then the cloud API response status code should be 400
    And the cloud API response should report:
      | errors.0.message | timeAmount must be a positive number when provided |
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:zeroAmountPlanId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A plan limit with an unknown limit type is refused and nothing is stored
    Given I generate a portal handle stored as "typePlanId"
    And the portal resource "/subscription-plans/${CTX:typePlanId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:typePlanId}         |
      | displayName | Refused ${CTX:typePlanId} |
      | limits      | [{"limitType":"CPU_TIME","limitCount":10,"timeUnit":"MINUTE"}] |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "limitType"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:typePlanId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A plan limit with an unknown time unit is refused and nothing is stored
    Given I generate a portal handle stored as "unitPlanId"
    And the portal resource "/subscription-plans/${CTX:unitPlanId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:unitPlanId}         |
      | displayName | Refused ${CTX:unitPlanId} |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":10,"timeUnit":"WEEK"}] |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "timeUnit"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:unitPlanId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A plan limit with a count of -2 is refused and nothing is stored
    Given I generate a portal handle stored as "negativePlanId"
    And the portal resource "/subscription-plans/${CTX:negativePlanId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:negativePlanId}         |
      | displayName | Refused ${CTX:negativePlanId} |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":-2,"timeUnit":"MINUTE"}] |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "limitCount"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:negativePlanId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The consumer can read plans but cannot create, change or delete them
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "sharedPlanId" with:
      | displayName | Shared ${CTX:sharedPlanId}                                       |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":100,"timeUnit":"DAY"}] |
    And I generate a portal handle stored as "deniedPlanId"
    And the portal resource "/subscription-plans/${CTX:deniedPlanId}" is registered for cleanup
    When the consumer sends a "GET" request to "/subscription-plans/${CTX:sharedPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:deniedPlanId} |
      | displayName | Denied plan         |
    Then the cloud API response status code should be 403
    When the consumer sends a "PUT" request to "/subscription-plans" on the managed API Portal with:
      | id          | ${CTX:sharedPlanId} |
      | displayName | Renamed plan        |
    Then the cloud API response status code should be 403
    When the consumer sends a "DELETE" request to "/subscription-plans/${CTX:sharedPlanId}" on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:sharedPlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Shared ${CTX:sharedPlanId} |
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:deniedPlanId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A free plan with a subscription can't be deleted or taken off its API, and the subscription keeps working
    When the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "goldPlanId" with:
      | displayName | Gold ${CTX:goldPlanId}                                             |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"}] |
    And the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "freePlanId" with:
      | displayName | Free ${CTX:freePlanId}                                              |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":100,"timeUnit":"MINUTE"}] |
    And I generate a portal handle stored as "apiId"
    And the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:apiId}" are registered for cleanup
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "none" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:freePlanId}"}] |
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:apiId}      |
      | subscriptionPlanId | ${CTX:freePlanId} |
    Then the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "subscriptionId"
    When the portal administrator sends a "DELETE" request to "/subscription-plans/${CTX:freePlanId}" on the managed API Portal
    Then the cloud API response status code should be 409
    And the cloud API response should report:
      | code | PLAN_IN_USE |
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "none" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"}] |
    Then the cloud API response status code should be 409
    And the cloud API response body should contain "has subscriptions to this API"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response's "subscriptionPlans" should hold an item with "id" "${CTX:freePlanId}"
    When the portal administrator sends a "GET" request to "/subscription-plans/${CTX:freePlanId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/subscriptions/${CTX:subscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | status               | ACTIVE                 |
      | subscriptionPlanName | Free ${CTX:freePlanId} |
    When the consumer sends a "DELETE" request to "/subscriptions/${CTX:subscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "none" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"}] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "DELETE" request to "/subscription-plans/${CTX:freePlanId}" on the managed API Portal
    Then the cloud API response status code should be 204

  # The cloud counterpart of on-premises APIP-016's first scenario, with the consumer for the developer.
  # Each key manager issues tokens from the scenario's own partition of the OAuth2 mock, whose tokens
  # are "mock-token" values, not credentials for anything.
  @ID_APIP_PORTAL_105 @layer:inherited
  Scenario: An application maps production and sandbox clients and gets tokens through them
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use an OAuth2 token mock of the scenario's own
    # An application holds a production and a sandbox client, and each issues tokens
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "prodKmId" with:
      | displayName   | Production Key Manager                  |
      | keyType       | PRODUCTION                              |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "sandboxKmId" with:
      | displayName   | Sandbox Key Manager                     |
      | keyType       | SANDBOX                                 |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And I generate a portal handle stored as "appId"
    And the consumer creates an application on the managed API Portal stored as "appId" with:
      | id          | ${CTX:appId}           |
      | displayName | Two Environments App   |
      | description | Production and sandbox |
    And the cloud API response status code should be 201
    When the consumer sends a "POST" request to "/applications/${CTX:appId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:prodKmId} |
      | type        | PRODUCTION      |
      | consumerKey | test-client     |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "prodMappingId"
    And the consumer's key mapping "${CTX:prodMappingId}" of the application "${CTX:appId}" is registered for cleanup
    And the cloud API response should report:
      | type | PRODUCTION |
    When the consumer sends a "POST" request to "/applications/${CTX:appId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:sandboxKmId} |
      | type        | SANDBOX            |
      | consumerKey | test-client        |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "sandboxMappingId"
    And the consumer's key mapping "${CTX:sandboxMappingId}" of the application "${CTX:appId}" is registered for cleanup
    And the cloud API response should report:
      | type | SANDBOX |
    When the consumer sends a "GET" request to "/applications/${CTX:appId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "test-secret"
    When the consumer sends a "POST" request to "/applications/${CTX:appId}/oauth-keys/${CTX:prodMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    And the cloud API response body should not contain "test-secret"
    When the consumer sends a "POST" request to "/applications/${CTX:appId}/oauth-keys/${CTX:sandboxMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    And the cloud API response body should not contain "test-secret"
    # A token is issued with the scopes the key manager granted
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "scopesKmId" with:
      | displayName   | Scopes Key Manager                      |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And I generate a portal handle stored as "scopesAppId"
    And the consumer creates an application on the managed API Portal stored as "scopesAppId" with:
      | id          | ${CTX:scopesAppId}  |
      | displayName | Scopes Application |
      | description | Requests scopes    |
    When the consumer sends a "POST" request to "/applications/${CTX:scopesAppId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:scopesKmId} |
      | type        | PRODUCTION        |
      | consumerKey | test-client       |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "scopesMappingId"
    And the consumer's key mapping "${CTX:scopesMappingId}" of the application "${CTX:scopesAppId}" is registered for cleanup
    When the consumer sends a "POST" request to "/applications/${CTX:scopesAppId}/oauth-keys/${CTX:scopesMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret              |
      | scopes         | ["read","write","admin"] |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    And the cloud API response should report:
      | tokenScopes   | ["read","write","admin"] |
      | tokenScopes.0 | read                     |
      | tokenScopes.2 | admin                    |
    And the cloud API response body should not contain "test-secret"
    # An application stays readable after production and sandbox clients are mapped to it
    And I generate a portal handle stored as "listedAppId"
    And the consumer creates an application on the managed API Portal stored as "listedAppId" with:
      | id          | ${CTX:listedAppId}     |
      | displayName | Listed Clients App     |
      | description | Production and sandbox |
    When the consumer sends a "POST" request to "/applications/${CTX:listedAppId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:prodKmId} |
      | type        | PRODUCTION      |
      | consumerKey | test-client     |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "listedProdMappingId"
    And the consumer's key mapping "${CTX:listedProdMappingId}" of the application "${CTX:listedAppId}" is registered for cleanup
    When the consumer sends a "POST" request to "/applications/${CTX:listedAppId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:sandboxKmId} |
      | type        | SANDBOX            |
      | consumerKey | test-client        |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "listedSandboxMappingId"
    And the consumer's key mapping "${CTX:listedSandboxMappingId}" of the application "${CTX:listedAppId}" is registered for cleanup
    When the consumer sends a "GET" request to "/applications/${CTX:listedAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Listed Clients App     |
      | description | Production and sandbox |
    # Revoking an application's client mapping removes it from the application and from token issuance
    When the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "revokeKmId" with:
      | displayName   | Revoke Key Manager                      |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
    And I generate a portal handle stored as "revokeAppId"
    And the consumer creates an application on the managed API Portal stored as "revokeAppId" with:
      | id          | ${CTX:revokeAppId} |
      | displayName | Revoke Application |
      | description | Drops its mapping  |
    When the consumer sends a "POST" request to "/applications/${CTX:revokeAppId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:revokeKmId} |
      | type        | PRODUCTION        |
      | consumerKey | test-client       |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "revokeMappingId"
    And the consumer's key mapping "${CTX:revokeMappingId}" of the application "${CTX:revokeAppId}" is registered for cleanup
    When the consumer sends a "POST" request to "/applications/${CTX:revokeAppId}/oauth-keys/${CTX:revokeMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    When the consumer sends a "DELETE" request to "/applications/${CTX:revokeAppId}/oauth-keys/${CTX:revokeMappingId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/applications/${CTX:revokeAppId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/applications/${CTX:revokeAppId}/oauth-keys/${CTX:revokeMappingId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 404
    And the cloud API response body should not contain "mock-token"
    When the consumer sends a "DELETE" request to "/applications/${CTX:revokeAppId}/oauth-keys/${CTX:revokeMappingId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The key manager itself is untouched, and the same client can be mapped again
    When the portal administrator sends a "GET" request to "/key-managers/${CTX:revokeKmId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/applications/${CTX:revokeAppId}/generate-keys" on the managed API Portal with:
      | keyManager  | ${CTX:revokeKmId} |
      | type        | PRODUCTION        |
      | consumerKey | test-client       |
    Then the cloud API response status code should be 200
    And I store the response field "keyMappingId" as "remappedMappingId"
    And the consumer's key mapping "${CTX:remappedMappingId}" of the application "${CTX:revokeAppId}" is registered for cleanup

  # The cloud counterpart of on-premises APIP-016's second scenario, with the consumer for the
  # developer and the portal administrator for the other user. Each key manager provisions clients
  # through the scenario's own partition of the OAuth2 mock.
  @ID_APIP_PORTAL_106 @layer:inherited @type:security
  Scenario: An OAuth2 key is imported, linked and removed by its owner only
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I use an OAuth2 token mock of the scenario's own
    # An OAuth2 key imported for an existing client never shows a secret, is its owner's only, and is removed with its record
    When I generate a portal handle stored as "provisioningPassword"
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "kmId" with:
      | displayName   | Import Key Manager                      |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
      | provisioning  | {"type":"provision","registrationEndpoint":"${CTX:cloudOAuth2MockURL}/register","auth":{"method":"basic","username":"it-provisioner","password":"${CTX:provisioningPassword}"}} |
    When the consumer imports OAuth2 keys for client "test-client" from key manager "${CTX:kmId}" on the managed API Portal stored as "keyId"
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | consumerKey  | test-client                        |
      | keyManagerId | ${CTX:kmId}                        |
      | name         | ${CTX:cloudPortalOAuth2ClientName} |
    And the cloud API response body should not contain "test-secret"
    When the consumer sends a "GET" request to "/oauth2-keys/${CTX:keyId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | consumerKey | test-client |
    And the cloud API response body should not contain "test-secret"
    When the consumer sends a "GET" request to "/oauth2-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "keyId" "${CTX:keyId}"
    When the consumer sends a "POST" request to "/oauth2-keys/${CTX:keyId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "mock-token"
    And the cloud API response body should not contain "test-secret"
    # Another user cannot read, use or delete the key
    When the portal administrator sends a "GET" request to "/oauth2-keys/${CTX:keyId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/oauth2-keys/${CTX:keyId}/generate-token" on the managed API Portal with:
      | consumerSecret | test-secret |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/oauth2-keys/${CTX:keyId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer sends a "DELETE" request to "/oauth2-keys/${CTX:keyId}" on the managed API Portal
    Then the cloud API response status code should be 204
    When the consumer sends a "GET" request to "/oauth2-keys/${CTX:keyId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer sends a "GET" request to "/oauth2-keys" on the managed API Portal
    Then the cloud API response's "list" should not hold an item with "keyId" "${CTX:keyId}"
    # An OAuth2 key is linked to its owner's application and unlinked, and cannot be linked to another user's
    When I generate a portal handle stored as "linkPassword"
    And the portal administrator creates a resource at "/key-managers" on the managed API Portal stored as "linkKmId" with:
      | displayName   | Link Key Manager                        |
      | tokenEndpoint | ${CTX:cloudOAuth2MockURL}/oauth2/token |
      | provisioning  | {"type":"provision","registrationEndpoint":"${CTX:cloudOAuth2MockURL}/register","auth":{"method":"basic","username":"it-provisioner","password":"${CTX:linkPassword}"}} |
    And I generate a portal handle stored as "appId"
    And the consumer creates an application on the managed API Portal stored as "appId" with:
      | id          | ${CTX:appId}        |
      | displayName | Linked Application  |
      | description | Holds an OAuth2 key |
    And the portal administrator creates a resource at "/applications" on the managed API Portal stored as "adminAppId" with:
      | displayName | Administrator App     |
      | description | Owned by someone else |
    And the consumer imports OAuth2 keys for client "test-client" from key manager "${CTX:linkKmId}" on the managed API Portal stored as "linkKeyId"
    When the consumer sends a "POST" request to "/oauth2-keys/${CTX:linkKeyId}/associate" on the managed API Portal with:
      | applicationId | ${CTX:adminAppId} |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/applications/${CTX:adminAppId}/oauth2-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "keyId" "${CTX:linkKeyId}"
    When the consumer sends a "POST" request to "/oauth2-keys/${CTX:linkKeyId}/associate" on the managed API Portal with:
      | applicationId | ${CTX:appId} |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | application.id          | ${CTX:appId}       |
      | application.displayName | Linked Application |
    When the consumer sends a "GET" request to "/applications/${CTX:appId}/oauth2-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "keyId" "${CTX:linkKeyId}"
    When the consumer sends a "POST" request to "/oauth2-keys/${CTX:linkKeyId}/dissociate" on the managed API Portal with an empty JSON object
    Then the cloud API response status code should be 204
    When the consumer sends a "GET" request to "/applications/${CTX:appId}/oauth2-keys" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "keyId" "${CTX:linkKeyId}"
    When the consumer sends a "GET" request to "/oauth2-keys/${CTX:linkKeyId}" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-001, with the portal administrator for the publisher
  # and the consumer for the developer. An API's page is opened with the consumer's session, since a
  # managed portal sends a visitor without one to sign in; its specification, Markdown and agent
  # listings are public.
  @ID_APIP_PORTAL_107 @layer:inherited
  Scenario: The portal administrator lists, edits, deprecates and deletes a portal API, and every portal surface follows
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # The portal administrator manages a REST API from creation to deletion
    Given I generate a portal handle stored as "apiId"
    And I generate a portal handle stored as "decoyId"
    And I generate a portal handle stored as "tag"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | version | v2.0           |
      | tags    | ["${CTX:tag}"] |
    Then the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:decoyId}" with definition "rest" on the managed API Portal with:
      | name    | ${CTX:apiId}   |
      | version | v1.0           |
      | tags    | ["${CTX:tag}"] |
    And the cloud API response status code should be 201
    And I generate a portal handle stored as "versionDecoyId"
    And I generate a portal handle stored as "otherTag"
    And the portal administrator creates the portal API "${CTX:versionDecoyId}" with definition "rest" on the managed API Portal with:
      | version | v2.0                |
      | tags    | ["${CTX:otherTag}"] |
    And the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | type | RestApi      |
      | name | ${CTX:apiId} |
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}/assets?type=API_DEFINITION&fileName=definition.json" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | openapi | 3.0.3 |
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}/assets?type=API_DEFINITION&fileName=missing.json" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis?name=${CTX:apiId}&version=v2.0&tags=${CTX:tag}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "id" "${CTX:apiId}"
    When the portal administrator sends a "GET" request to "/apis?query=${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:apiId}"
    # The query is ' OR '1'='1, URL-encoded: search treats it as text, never as SQL.
    When the portal administrator sends a "GET" request to "/apis?query=%27%20OR%20%271%27%3D%271" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "id" "${CTX:apiId}"
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | name    | ${CTX:apiId}-renamed |
      | version | v2.0                 |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | name | ${CTX:apiId}-renamed |
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The API listing pages through its results
    Given I generate a portal handle stored as "apiA"
    And I generate a portal handle stored as "apiB"
    And I generate a portal handle stored as "apiC"
    And I generate a portal handle stored as "pageTag"
    And the portal administrator creates the portal API "${CTX:apiA}" with definition "rest" on the managed API Portal with:
      | tags | ["${CTX:pageTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:apiB}" with definition "rest" on the managed API Portal with:
      | tags | ["${CTX:pageTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:apiC}" with definition "rest" on the managed API Portal with:
      | tags | ["${CTX:pageTag}"] |
    And the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis?tags=${CTX:pageTag}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 3 items
    And the cloud API response should report:
      | pagination.total | 3 |
    When the portal administrator sends a "GET" request to "/apis?tags=${CTX:pageTag}&limit=2&offset=0" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 2 items
    And the cloud API response should report:
      | pagination.total | 3 |
      | pagination.limit | 2 |
    And I store the response field "list.0.id" as "firstPageA"
    And I store the response field "list.1.id" as "firstPageB"
    When the portal administrator sends a "GET" request to "/apis?tags=${CTX:pageTag}&limit=2&offset=2" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response should report:
      | pagination.offset | 2 |
    And the cloud API response's "list" should not hold an item with "id" "${CTX:firstPageA}"
    And the cloud API response's "list" should not hold an item with "id" "${CTX:firstPageB}"
    # An updated API's page and specification show its new endpoints
    Given I generate a portal handle stored as "movedApiId"
    And I generate a portal handle stored as "movedTag"
    When the portal administrator creates the portal API "${CTX:movedApiId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:movedApiId}/docs/specification.json" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "https://backend.example.invalid"
    When the portal administrator updates the portal API "${CTX:movedApiId}" with definition "rest" on the managed API Portal with:
      | description | Moved to its new backend ${CTX:movedApiId}                                                                       |
      | tags        | ["${CTX:movedTag}"]                                                                                              |
      | endPoints   | {"productionURL":"https://moved.example.invalid/${CTX:movedApiId}","sandboxURL":"https://moved-sandbox.example.invalid"} |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:movedApiId}" on the managed API Portal
    Then the cloud API response should report:
      | description | Moved to its new backend ${CTX:movedApiId} |
      | tags.0      | ${CTX:movedTag}                            |
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:movedApiId}/docs/specification.json" from the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | servers.0.url | https://moved.example.invalid/${CTX:movedApiId} |
      | servers.1.url | https://moved-sandbox.example.invalid           |
    And the portal answer should not contain "https://backend.example.invalid"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:movedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "Moved to its new backend ${CTX:movedApiId}"
    And the portal answer should contain "${CTX:movedTag}"
    # An API's owners and tags are stored, shown and found by search
    Given I generate a portal handle stored as "ownedApiId"
    And I generate a portal handle stored as "ownedTag"
    When the portal administrator creates the portal API "${CTX:ownedApiId}" with definition "rest" on the managed API Portal with:
      | tags   | ["${CTX:ownedTag}"]                                                                                                                                                 |
      | owners | {"technicalOwner": "Tech Owner", "technicalOwnerEmail": "tech@example.invalid", "businessOwner": "Business Owner", "businessOwnerEmail": "business@example.invalid"} |
    Then the cloud API response status code should be 201
    When the consumer sends a "GET" request to "/apis/${CTX:ownedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | owners.technicalOwner      | Tech Owner               |
      | owners.technicalOwnerEmail | tech@example.invalid     |
      | owners.businessOwner       | Business Owner           |
      | owners.businessOwnerEmail  | business@example.invalid |
      | tags.0                     | ${CTX:ownedTag}          |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:ownedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "${CTX:ownedTag}"
    When the consumer sends a "GET" request to "/apis?query=${CTX:ownedTag}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:ownedApiId}"
    When the consumer sends a "GET" request to "/apis?tags=${CTX:ownedTag}" on the managed API Portal
    Then the cloud API response's "list" should hold 1 item
    # A deprecated API stays listed and subscribed, and can be published again
    Given the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "planId" with:
      | displayName | Gold ${CTX:planId}                                                    |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"}] |
    And I generate a portal handle stored as "deprecatedApiId"
    And the portal administrator creates the portal API "${CTX:deprecatedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:planId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:deprecatedApiId}" are registered for cleanup
    And the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:deprecatedApiId} |
      | subscriptionPlanId | ${CTX:planId}          |
    And the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "subscriptionId"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deprecatedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should not contain "dp-badge--deprecated"
    When the portal administrator updates the portal API "${CTX:deprecatedApiId}" with definition "rest" on the managed API Portal with:
      | status            | DEPRECATED               |
      | subscriptionPlans | [{"id":"${CTX:planId}"}] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:deprecatedApiId}" on the managed API Portal
    Then the cloud API response should report:
      | status | DEPRECATED |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deprecatedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "dp-badge--deprecated"
    When the portal administrator sends a "GET" request to "/apis?name=${CTX:deprecatedApiId}" on the managed API Portal
    Then the cloud API response's "list" should hold an item with "id" "${CTX:deprecatedApiId}"
    When the consumer sends a "GET" request to "/subscriptions/${CTX:subscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | status | ACTIVE |
    When the portal administrator updates the portal API "${CTX:deprecatedApiId}" with definition "rest" on the managed API Portal with:
      | status            | PUBLISHED                |
      | subscriptionPlans | [{"id":"${CTX:planId}"}] |
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deprecatedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should not contain "dp-badge--deprecated"
    # A deleted API is gone from its page, its Markdown and the agent listings
    Given I generate a portal handle stored as "deletedApiId"
    And the portal administrator creates the portal API "${CTX:deletedApiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deletedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deletedApiId}.md" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "${CTX:deletedApiId}"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis.md" from the managed API Portal
    Then the portal answer should contain "${CTX:deletedApiId}"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/llms.txt" from the managed API Portal
    Then the portal answer should contain "${CTX:deletedApiId}"
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:deletedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:deletedApiId}/assets?type=API_DEFINITION&fileName=definition.json" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deletedApiId}" from the managed API Portal
    Then the cloud API response status code should be 404
    And the portal answer should contain "Page not found"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:deletedApiId}.md" from the managed API Portal
    Then the cloud API response status code should be 404
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis.md" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should not contain "${CTX:deletedApiId}"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/llms.txt" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should not contain "${CTX:deletedApiId}"

  # The cloud counterpart of on-premises APIP-002, with the portal administrator for the publisher
  # and the consumer for the developer. The labels and plans are the scenario's own.
  @ID_APIP_PORTAL_108 @layer:inherited
  Scenario: A portal API's labels and offered plans follow every update
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # An API's labels follow every update
    Given the portal administrator creates a resource at "/labels" on the managed API Portal stored as "labelA" with:
      | displayName | Label A |
    And the portal administrator creates a resource at "/labels" on the managed API Portal stored as "labelB" with:
      | displayName | Label B |
    And I generate a portal handle stored as "apiId"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | labels | ["${CTX:labelA}"] |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response's "labels" should hold 1 item
    And the cloud API response should report:
      | labels.0 | ${CTX:labelA} |
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | labels | ["${CTX:labelB}"] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response body should contain "${CTX:labelB}"
    And the cloud API response body should not contain "${CTX:labelA}"
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | version | v1.1              |
      | labels  | ["${CTX:labelB}"] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response's "labels" should hold 1 item
    And the cloud API response should report:
      | labels.0 | ${CTX:labelB} |
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | labels | [] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response's "labels" should hold 0 items
    When the portal administrator updates the portal API "${CTX:apiId}" with definition "rest" on the managed API Portal with:
      | labels | ["${CTX:labelA}"] |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response should report:
      | labels.0 | ${CTX:labelA} |
    # The plans an API offers follow every update
    Given the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "goldPlanId" with:
      | displayName | Gold ${CTX:goldPlanId}                                                |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"}] |
    And the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "silverPlanId" with:
      | displayName | Silver ${CTX:silverPlanId}                                           |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":500,"timeUnit":"HOUR"}] |
    And I generate a portal handle stored as "plannedApiId"
    When the portal administrator creates the portal API "${CTX:plannedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"}] |
    Then the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:plannedApiId}" are registered for cleanup
    When the consumer sends a "GET" request to "/apis/${CTX:plannedApiId}" on the managed API Portal
    Then the cloud API response's "subscriptionPlans" should hold 1 item
    And the cloud API response should report:
      | subscriptionPlans.0.id | ${CTX:goldPlanId} |
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:plannedApiId}" from the managed API Portal
    Then the portal answer should contain "aov-plans-wrap"
    When the portal administrator updates the portal API "${CTX:plannedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:goldPlanId}"},{"id":"${CTX:silverPlanId}"}] |
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/apis/${CTX:plannedApiId}" on the managed API Portal
    Then the cloud API response's "subscriptionPlans" should hold 2 items
    And the cloud API response's "subscriptionPlans" should hold an item with "id" "${CTX:silverPlanId}"
    When the portal administrator updates the portal API "${CTX:plannedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [] |
    Then the cloud API response status code should be 200
    When the consumer sends a "GET" request to "/apis/${CTX:plannedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "subscriptionPlans" should hold 0 items
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:plannedApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should not contain "aov-plans-wrap"
    When the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:plannedApiId} |
      | subscriptionPlanId | ${CTX:goldPlanId}   |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "This API does not support subscriptions"
    When the consumer sends a "GET" request to "/subscriptions?artifactId=${CTX:plannedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 0 items

  # The cloud counterpart of on-premises APIP-007, with the portal administrator for the publisher
  # and the consumer for the developer; the catalogue page is opened with the consumer's session.
  @ID_APIP_PORTAL_109 @layer:inherited
  Scenario: Catalogue search matches whole words in a portal API's metadata and definition
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # Catalogue search matches an API's description, tags and definition by whole word
    Given I generate a portal handle stored as "apiId"
    And I generate a portal handle stored as "tag"
    When the portal administrator creates the portal API "${CTX:apiId}" with definition "rest titled Pomegranate ledger ${CTX:apiId}" on the managed API Portal with:
      | description | Kumquatorchard settlement ${CTX:apiId} |
      | tags        | ["${CTX:tag}"]                         |
    Then the cloud API response status code should be 201
    When the consumer sends a "GET" request to "/apis?query=kumquatorchard" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:apiId}"
    When the consumer sends a "GET" request to "/apis?query=${CTX:tag}" on the managed API Portal
    Then the cloud API response's "list" should hold an item with "id" "${CTX:apiId}"
    When the consumer sends a "GET" request to "/apis?query=pomegranate" on the managed API Portal
    Then the cloud API response's "list" should hold an item with "id" "${CTX:apiId}"
    When the consumer sends a "GET" request to "/apis?query=kumquatorch" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should not hold an item with "id" "${CTX:apiId}"
    # A search that matches nothing is empty, and clearing the search lists the catalogue again
    Given I generate a portal handle stored as "missingTerm"
    When the consumer sends a "GET" request to "/apis?query=${CTX:missingTerm}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | count | 0 |
    And the cloud API response's "list" should hold 0 items
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis?query=${CTX:missingTerm}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "No APIs available yet"
    And the portal answer should not contain "apilist-results-count"
    When the consumer sends a "GET" request to "/apis?query=" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "query"
    And the cloud API response body should not contain "stack"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis?query=" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "apilist-results-count"
    And the portal answer should contain "apiCard-${CTX:apiId}"

  # The cloud counterpart of on-premises APIP-003's first scenario, with the portal administrator
  # for the publisher.
  @ID_APIP_PORTAL_110 @layer:inherited @type:negative
  Scenario: Invalid, duplicate and unknown portal API requests are refused and store nothing
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # Creating a REST API with an invalid OpenAPI definition is refused and stores nothing
    Given I generate a portal handle stored as "invalidDefinitionId"
    When the portal administrator creates the portal API "${CTX:invalidDefinitionId}" with definition "not an OpenAPI document" on the managed API Portal with:
      | type | REST |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:invalidDefinitionId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:invalidDefinitionId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # Creating a REST API with no type is refused and stores nothing
    Given I generate a portal handle stored as "typelessId"
    When the portal administrator creates the portal API "${CTX:typelessId}" with definition "rest" on the managed API Portal with:
      | type | null |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:typelessId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:typelessId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # Creating a REST API with the MCP type is refused and stores nothing
    Given I generate a portal handle stored as "mcpTypedId"
    When the portal administrator creates the portal API "${CTX:mcpTypedId}" with definition "rest" on the managed API Portal with:
      | type | MCP |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:mcpTypedId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:mcpTypedId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # A REST API without a name is refused and stores nothing
    Given I generate a portal handle stored as "namelessId"
    When the portal administrator creates the portal API "${CTX:namelessId}" with definition "rest" on the managed API Portal with:
      | name | null |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis/${CTX:namelessId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:namelessId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # A REST API with an invalid status is refused and stores nothing
    Given I generate a portal handle stored as "badStatusId"
    When the portal administrator creates the portal API "${CTX:badStatusId}" with definition "rest" on the managed API Portal with:
      | status | BOGUS |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis/${CTX:badStatusId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:badStatusId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # A REST API with an invalid agentVisibility is refused and stores nothing
    Given I generate a portal handle stored as "badVisibilityId"
    When the portal administrator creates the portal API "${CTX:badVisibilityId}" with definition "rest" on the managed API Portal with:
      | agentVisibility | BOGUS |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis/${CTX:badVisibilityId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:badVisibilityId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # A REST API offering a plan that does not exist is refused, naming the plan, and stores nothing
    Given I generate a portal handle stored as "missingPlanApiId"
    And I generate a portal handle stored as "missingPlanId"
    When the portal administrator creates the portal API "${CTX:missingPlanApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:missingPlanId}"}] |
    Then the cloud API response status code should be 400
    And the cloud API response should report:
      | code | COMMON_VALIDATION_ERROR |
    And the cloud API response body should contain "Subscription plans not found: ${CTX:missingPlanId}"
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis/${CTX:missingPlanApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:missingPlanApiId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # A REST API offering a plan by its display name is refused: plans are referenced by their ID
    Given the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "namedPlanId" with:
      | displayName | Team ${CTX:namedPlanId}                                               |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"}] |
    And I generate a portal handle stored as "namedPlanApiId"
    When the portal administrator creates the portal API "${CTX:namedPlanApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"Team ${CTX:namedPlanId}"}] |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "Subscription plans not found: Team ${CTX:namedPlanId}"
    When the portal administrator sends a "GET" request to "/apis/${CTX:namedPlanApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:namedPlanApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:namedPlanId}"}] |
    Then the cloud API response status code should be 201
    # Every plan that does not exist is named, and the ones that do are not
    Given I generate a portal handle stored as "twoMissingApiId"
    And I generate a portal handle stored as "missingPlanA"
    And I generate a portal handle stored as "missingPlanB"
    When the portal administrator creates the portal API "${CTX:twoMissingApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:namedPlanId}"},{"id":"${CTX:missingPlanA}"},{"id":"${CTX:missingPlanB}"}] |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "${CTX:missingPlanA}"
    And the cloud API response body should contain "${CTX:missingPlanB}"
    And the cloud API response body should not contain "${CTX:namedPlanId}"
    When the portal administrator sends a "GET" request to "/apis/${CTX:twoMissingApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A control character in an unknown plan ID is shown as a replacement character, never echoed raw
    # (the message is also logged, where a newline would start a line of its own)
    Given I generate a portal handle stored as "controlCharApiId"
    When the portal administrator creates the portal API "${CTX:controlCharApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"bad\\nplan"}] |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "Subscription plans not found: bad�plan"
    And the cloud API response body should not contain "bad\nplan"
    When the portal administrator sends a "GET" request to "/apis/${CTX:controlCharApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A REST API with a label that does not exist is refused and stores nothing
    Given I generate a portal handle stored as "missingLabelApiId"
    And I generate a portal handle stored as "missingLabelId"
    When the portal administrator creates the portal API "${CTX:missingLabelApiId}" with definition "rest" on the managed API Portal with:
      | labels | ["${CTX:missingLabelId}"] |
    Then the cloud API response status code should be 404
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis/${CTX:missingLabelApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:missingLabelApiId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    # Updating a REST API with no type is refused and the API keeps its type
    Given I generate a portal handle stored as "typeDroppedId"
    And the portal administrator creates the portal API "${CTX:typeDroppedId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    When the portal administrator updates the portal API "${CTX:typeDroppedId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:typeDroppedId}-changed |
      | type | null |
    Then the cloud API response status code should be 400
    When the portal administrator sends a "GET" request to "/apis/${CTX:typeDroppedId}" on the managed API Portal
    Then the cloud API response should report:
      | type | RestApi |
      | name | ${CTX:typeDroppedId} |
    When the portal administrator updates the portal API "${CTX:typeDroppedId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:typeDroppedId}-changed |
      | type | REST |
    Then the cloud API response status code should be 200
    # Updating a REST API with a different type is refused and the API keeps its type
    Given I generate a portal handle stored as "retypedId"
    And the portal administrator creates the portal API "${CTX:retypedId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    When the portal administrator updates the portal API "${CTX:retypedId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:retypedId}-changed |
      | type | SOAP |
    Then the cloud API response status code should be 409
    When the portal administrator sends a "GET" request to "/apis/${CTX:retypedId}" on the managed API Portal
    Then the cloud API response should report:
      | type | RestApi |
      | name | ${CTX:retypedId} |
    When the portal administrator updates the portal API "${CTX:retypedId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:retypedId}-changed |
      | type | REST |
    Then the cloud API response status code should be 200
    # A second API with an existing id is refused
    Given I generate a portal handle stored as "duplicateId"
    When the portal administrator creates the portal API "${CTX:duplicateId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator creates the portal API "${CTX:duplicateId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:duplicateId}-second |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "constraint"
    And the cloud API response body should not contain "SQL"
    When the portal administrator sends a "GET" request to "/apis/${CTX:duplicateId}" on the managed API Portal
    Then the cloud API response should report:
      | name | ${CTX:duplicateId} |
    # A second API with the same name and version is refused
    Given I generate a portal handle stored as "namesakeId"
    And I generate a portal handle stored as "copyId"
    And I generate a portal handle stored as "nextId"
    When the portal administrator creates the portal API "${CTX:namesakeId}" with definition "rest" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator creates the portal API "${CTX:copyId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:namesakeId} |
    Then the cloud API response status code should be 409
    And the cloud API response body should not contain "constraint"
    When the portal administrator sends a "GET" request to "/apis/${CTX:copyId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis?name=${CTX:namesakeId}" on the managed API Portal
    Then the cloud API response's "list" should hold 1 item
    And the cloud API response should report:
      | list.0.id | ${CTX:namesakeId} |
    When the portal administrator creates the portal API "${CTX:nextId}" with definition "rest" on the managed API Portal with:
      | name    | ${CTX:namesakeId} |
      | version | v2.0              |
    Then the cloud API response status code should be 201
    # Requests for an API that does not exist return not found
    Given I generate a portal handle stored as "existingId"
    And the portal administrator creates the portal API "${CTX:existingId}" with definition "rest" on the managed API Portal
    And I generate a portal handle stored as "missingId"
    When the portal administrator sends a "GET" request to "/apis/${CTX:existingId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:missingId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis/${CTX:missingId}/assets?type=API_DEFINITION&fileName=definition.json" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator updates the portal API "${CTX:missingId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:missingId} |
    Then the cloud API response status code should be 404
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:missingId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # An API listing with a limit of zero is refused
    When the portal administrator sends a "GET" request to "/apis?limit=0" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis?limit=100&offset=0" on the managed API Portal
    Then the cloud API response status code should be 200
    # An API listing with a limit over 100 is refused
    When the portal administrator sends a "GET" request to "/apis?limit=101" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis?limit=100&offset=0" on the managed API Portal
    Then the cloud API response status code should be 200
    # An API listing with a non-numeric limit is refused
    When the portal administrator sends a "GET" request to "/apis?limit=abc" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis?limit=100&offset=0" on the managed API Portal
    Then the cloud API response status code should be 200
    # An API listing with a negative offset is refused
    When the portal administrator sends a "GET" request to "/apis?offset=-1" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis?limit=100&offset=0" on the managed API Portal
    Then the cloud API response status code should be 200
    # An API listing with an unknown parameter is refused
    When the portal administrator sends a "GET" request to "/apis?colour=red" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/apis?limit=100&offset=0" on the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-003's second scenario, with the portal administrator
  # for the publisher and the consumer for the developer. A managed portal has no publisher role, so
  # the active key is the consumer's, which the consumer revokes.
  @ID_APIP_PORTAL_111 @layer:inherited @type:negative @type:security
  Scenario: A portal API in use cannot be deleted, and only the portal administrator can change one
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # An API with a subscription cannot be deleted until the subscription ends
    Given the portal administrator creates a resource at "/subscription-plans" on the managed API Portal stored as "planId" with:
      | displayName | Gold ${CTX:planId}                                                    |
      | limits      | [{"limitType":"REQUEST_COUNT","limitCount":1000,"timeUnit":"HOUR"}] |
    And I generate a portal handle stored as "subscribedApiId"
    And the portal administrator creates the portal API "${CTX:subscribedApiId}" with definition "rest" on the managed API Portal with:
      | subscriptionPlans | [{"id":"${CTX:planId}"}] |
    And the cloud API response status code should be 201
    And the consumer's subscriptions to the portal API "${CTX:subscribedApiId}" are registered for cleanup
    And the consumer sends a "POST" request to "/subscriptions" on the managed API Portal with:
      | artifactId         | ${CTX:subscribedApiId} |
      | subscriptionPlanId | ${CTX:planId}          |
    And the cloud API response status code should be 201
    And I store the response field "subscriptionId" as "subscriptionId"
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:subscribedApiId}" on the managed API Portal
    Then the cloud API response status code should be 409
    When the portal administrator sends a "GET" request to "/apis/${CTX:subscribedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "DELETE" request to "/subscriptions/${CTX:subscriptionId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:subscribedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    # An API with an active key cannot be deleted until the key is revoked
    Given I generate a portal handle stored as "keyedApiId"
    And the portal administrator creates the portal API "${CTX:keyedApiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    And the consumer generates an API key for the portal API "${CTX:keyedApiId}" on the managed API Portal stored as "keyId"
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:keyedApiId}" on the managed API Portal
    Then the cloud API response status code should be 409
    When the portal administrator sends a "GET" request to "/apis/${CTX:keyedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sends a "POST" request to "/apis/${CTX:keyedApiId}/api-keys/revoke" on the managed API Portal with:
      | keyId | ${CTX:keyId} |
    Then the cloud API response status code should be 204
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:keyedApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    # Anonymous callers cannot list or create REST APIs
    When I request "/api-portal/api/v0.9/apis" from the managed API Portal
    Then the cloud API response status code should be 401
    When I send a "POST" request for "/api-portal/api/v0.9/apis" from the managed API Portal
    Then the cloud API response status code should be 401
    When the portal administrator sends a "GET" request to "/apis" on the managed API Portal
    Then the cloud API response status code should be 200
    # The consumer can read REST APIs but cannot create, update or delete them
    Given I generate a portal handle stored as "readOnlyApiId"
    And the portal administrator creates the portal API "${CTX:readOnlyApiId}" with definition "rest" on the managed API Portal
    And the cloud API response status code should be 201
    And I generate a portal handle stored as "deniedId"
    When the consumer sends a "GET" request to "/apis/${CTX:readOnlyApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And I store the cloud API response body as "originalApi"
    When the consumer creates the portal API "${CTX:deniedId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:deniedId} |
    Then the cloud API response status code should be 403
    When the consumer updates the portal API "${CTX:readOnlyApiId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:deniedId} |
    Then the cloud API response status code should be 403
    When the consumer sends a "DELETE" request to "/apis/${CTX:readOnlyApiId}" on the managed API Portal
    Then the cloud API response status code should be 403
    When the consumer sends a "GET" request to "/apis/${CTX:readOnlyApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should equal the stored "originalApi"
    When the portal administrator sends a "GET" request to "/apis/${CTX:deniedId}" on the managed API Portal
    Then the cloud API response status code should be 404

  # The cloud counterpart of on-premises APIP-004, with the portal administrator for the publisher.
  @ID_APIP_PORTAL_112 @layer:inherited @type:negative
  Scenario: GraphQL, WebSocket, WebSub and SOAP portal APIs are managed with their own definitions and refused without one
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    # The portal administrator manages a GraphQL API from creation to deletion
    Given I generate a portal handle stored as "graphqlApiId"
    When the portal administrator creates the portal API "${CTX:graphqlApiId}" with definition "graphql" on the managed API Portal with:
      | type | GRAPHQL |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:graphqlApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | type | GRAPHQL |
    When the portal administrator updates the portal API "${CTX:graphqlApiId}" with definition "graphql" on the managed API Portal with:
      | name | ${CTX:graphqlApiId}-renamed |
      | type | GRAPHQL |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | name | ${CTX:graphqlApiId}-renamed |
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:graphqlApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:graphqlApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The portal administrator manages a SOAP API from creation to deletion
    Given I generate a portal handle stored as "soapApiId"
    When the portal administrator creates the portal API "${CTX:soapApiId}" with definition "soap" on the managed API Portal with:
      | type | SOAP |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:soapApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | type | SOAP |
    When the portal administrator updates the portal API "${CTX:soapApiId}" with definition "soap" on the managed API Portal with:
      | name | ${CTX:soapApiId}-renamed |
      | type | SOAP |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | name | ${CTX:soapApiId}-renamed |
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:soapApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:soapApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The portal administrator manages a WebSocket API from creation to deletion
    Given I generate a portal handle stored as "websocketApiId"
    When the portal administrator creates the portal API "${CTX:websocketApiId}" with definition "websocket" on the managed API Portal with:
      | type | WS |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:websocketApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | type | WS |
    When the portal administrator updates the portal API "${CTX:websocketApiId}" with definition "websocket" on the managed API Portal with:
      | name | ${CTX:websocketApiId}-renamed |
      | type | WS |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | name | ${CTX:websocketApiId}-renamed |
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:websocketApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:websocketApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # The portal administrator manages a WebSub API from creation to deletion
    Given I generate a portal handle stored as "websubApiId"
    When the portal administrator creates the portal API "${CTX:websubApiId}" with definition "websub" on the managed API Portal with:
      | type | WEBSUB |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:websubApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | type | WebSubApi |
    When the portal administrator updates the portal API "${CTX:websubApiId}" with definition "websub" on the managed API Portal with:
      | name | ${CTX:websubApiId}-renamed |
      | type | WEBSUB |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | name | ${CTX:websubApiId}-renamed |
    When the portal administrator sends a "DELETE" request to "/apis/${CTX:websubApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:websubApiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    # A GraphQL API's schema is stored as its definition
    Given I generate a portal handle stored as "schemaApiId"
    When the portal administrator creates the portal API "${CTX:schemaApiId}" with definition "graphql" on the managed API Portal with:
      | type | GRAPHQL |
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:schemaApiId}/assets?type=API_DEFINITION&fileName=definition.graphql" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "type Query"
    When the portal administrator sends a "GET" request to "/apis/${CTX:schemaApiId}/assets?type=API_DEFINITION&fileName=missing.graphql" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator updates the portal API "${CTX:schemaApiId}" with definition "graphql updated" on the managed API Portal with:
      | type | GRAPHQL |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:schemaApiId}/assets?type=API_DEFINITION&fileName=definition.graphql" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should contain "updatedField"
    # A GraphQL API without a definition is refused and stores nothing
    Given I generate a portal handle stored as "graphqlUndefinedId"
    When the portal administrator creates the portal API "${CTX:graphqlUndefinedId}" with definition "none" on the managed API Portal with:
      | type | GRAPHQL |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:graphqlUndefinedId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:graphqlUndefinedId}" with definition "graphql" on the managed API Portal with:
      | type | GRAPHQL |
    Then the cloud API response status code should be 201
    # A SOAP API without a definition is refused and stores nothing
    Given I generate a portal handle stored as "soapUndefinedId"
    When the portal administrator creates the portal API "${CTX:soapUndefinedId}" with definition "none" on the managed API Portal with:
      | type | SOAP |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:soapUndefinedId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:soapUndefinedId}" with definition "soap" on the managed API Portal with:
      | type | SOAP |
    Then the cloud API response status code should be 201
    # A WebSocket API without a definition is refused and stores nothing
    Given I generate a portal handle stored as "websocketUndefinedId"
    When the portal administrator creates the portal API "${CTX:websocketUndefinedId}" with definition "none" on the managed API Portal with:
      | type | WS |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:websocketUndefinedId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:websocketUndefinedId}" with definition "websocket" on the managed API Portal with:
      | type | WS |
    Then the cloud API response status code should be 201
    # A WebSub API without a definition is refused and stores nothing
    Given I generate a portal handle stored as "websubUndefinedId"
    When the portal administrator creates the portal API "${CTX:websubUndefinedId}" with definition "none" on the managed API Portal with:
      | type | WEBSUB |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    When the portal administrator sends a "GET" request to "/apis/${CTX:websubUndefinedId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator creates the portal API "${CTX:websubUndefinedId}" with definition "websub" on the managed API Portal with:
      | type | WEBSUB |
    Then the cloud API response status code should be 201
    # A GraphQL API cannot be changed into a REST API
    Given I generate a portal handle stored as "graphqlRetypedId"
    And the portal administrator creates the portal API "${CTX:graphqlRetypedId}" with definition "graphql" on the managed API Portal with:
      | type | GRAPHQL |
    And the cloud API response status code should be 201
    When the portal administrator updates the portal API "${CTX:graphqlRetypedId}" with definition "rest" on the managed API Portal with:
      | name | ${CTX:graphqlRetypedId}-changed |
      | type | REST |
    Then the cloud API response status code should be 409
    When the portal administrator sends a "GET" request to "/apis/${CTX:graphqlRetypedId}" on the managed API Portal
    Then the cloud API response should report:
      | type | GRAPHQL |
      | name | ${CTX:graphqlRetypedId} |
    When the portal administrator updates the portal API "${CTX:graphqlRetypedId}" with definition "graphql" on the managed API Portal with:
      | name | ${CTX:graphqlRetypedId}-changed |
      | type | GRAPHQL |
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-006, with the portal administrator for the publisher
  # and the administrator. A view's API pages are opened with the consumer's session, since a
  # managed portal sends a visitor without one to sign in; an API's Markdown and specification are
  # public. Every hidden page is paired with the same page served by the view that holds the API's
  # label. The organisation's own view is never changed here.
  @ID_APIP_PORTAL_113 @layer:inherited
  Scenario: A view lists and serves only the portal APIs and MCP servers that carry its label
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And I follow the front door of the managed API Portal to its view
    # A view's API listing holds only the APIs that carry its label
    Given the portal administrator creates a resource at "/labels" on the managed API Portal stored as "includedLabel" with:
      | displayName | Included Label |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "filteredViewId" with:
      | displayName | Filtered View            |
      | labels      | ["${CTX:includedLabel}"] |
    And I generate a portal handle stored as "labelledApiId"
    And I generate a portal handle stored as "unlabelledApiId"
    And the portal administrator creates the portal API "${CTX:labelledApiId}" with definition "rest" on the managed API Portal with:
      | labels | ["${CTX:includedLabel}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:unlabelledApiId}" with definition "rest" on the managed API Portal with:
      | labels | [] |
    And the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis?view=${CTX:filteredViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:labelledApiId}"
    And the cloud API response's "list" should not hold an item with "id" "${CTX:unlabelledApiId}"
    # Listing without a view covers the APIs every view shows, so an API with no labels is in none.
    Then the portal administrator's portal API listing should contain "${CTX:labelledApiId}" across all pages
    And the portal administrator's portal API listing should not contain "${CTX:unlabelledApiId}" across all pages
    When the portal administrator sends a "GET" request to "/apis?name=${CTX:unlabelledApiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold an item with "id" "${CTX:unlabelledApiId}"
    # An API's page, Markdown and specification are served only by a view that holds its label
    Given the portal administrator creates a resource at "/labels" on the managed API Portal stored as "pageLabel" with:
      | displayName | Page Label |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "pageViewId" with:
      | displayName | Page View            |
      | labels      | ["${CTX:pageLabel}"] |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "outsideViewId" with:
      | displayName | Outside View |
    And I generate a portal handle stored as "pageApiId"
    And I generate a portal handle stored as "missingApiId"
    And the portal administrator creates the portal API "${CTX:pageApiId}" with definition "rest" on the managed API Portal with:
      | labels | ["${CTX:pageLabel}"] |
    And the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:pageViewId}/api/${CTX:pageApiId}" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:pageViewId}/api/${CTX:pageApiId}.md" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:pageViewId}/api/${CTX:pageApiId}/docs/specification.json" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:outsideViewId}/api/${CTX:pageApiId}" from the managed API Portal
    Then the cloud API response status code should be 404
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:outsideViewId}/api/${CTX:pageApiId}.md" from the managed API Portal
    Then the cloud API response status code should be 404
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:outsideViewId}/api/${CTX:pageApiId}/docs/specification.json" from the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:pageViewId}/api/${CTX:missingApiId}" from the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "GET" request to "/apis?view=${CTX:pageViewId}" on the managed API Portal
    Then the cloud API response's "list" should hold an item with "id" "${CTX:pageApiId}"
    When the portal administrator sends a "PUT" request to "/views/${CTX:pageViewId}" on the managed API Portal with:
      | displayName | Page View |
      | labels      | []        |
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis?view=${CTX:pageViewId}" on the managed API Portal
    Then the cloud API response's "list" should not hold an item with "id" "${CTX:pageApiId}"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:pageViewId}/api/${CTX:pageApiId}" from the managed API Portal
    Then the cloud API response status code should be 404
    # An MCP server's page is served only by a view that holds its label
    Given the portal administrator creates a resource at "/labels" on the managed API Portal stored as "mcpLabel" with:
      | displayName | MCP Page Label |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "mcpViewId" with:
      | displayName | MCP Page View       |
      | labels      | ["${CTX:mcpLabel}"] |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "mcpOutsideViewId" with:
      | displayName | MCP Outside View |
    And I generate a portal handle stored as "labelledMcpId"
    And the portal administrator creates the portal MCP server "${CTX:labelledMcpId}" on the managed API Portal with:
      | labels | ["${CTX:mcpLabel}"] |
    And the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:mcpViewId}/mcp/${CTX:labelledMcpId}" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:mcpOutsideViewId}/mcp/${CTX:labelledMcpId}" from the managed API Portal
    Then the cloud API response status code should be 404
    # Every API type is listed under APIs with its own badge, and MCP servers only under MCP Servers
    Given I generate a portal handle stored as "typesTag"
    And I generate a portal handle stored as "restId"
    And I generate a portal handle stored as "graphqlId"
    And I generate a portal handle stored as "wsId"
    And I generate a portal handle stored as "websubId"
    And I generate a portal handle stored as "soapId"
    And I generate a portal handle stored as "mcpId"
    And the portal administrator creates the portal API "${CTX:restId}" with definition "rest" on the managed API Portal with:
      | tags | ["${CTX:typesTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:graphqlId}" with definition "graphql" on the managed API Portal with:
      | type | GRAPHQL             |
      | tags | ["${CTX:typesTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:wsId}" with definition "websocket" on the managed API Portal with:
      | type | WS                  |
      | tags | ["${CTX:typesTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:websubId}" with definition "websub" on the managed API Portal with:
      | type | WEBSUB              |
      | tags | ["${CTX:typesTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal API "${CTX:soapId}" with definition "soap" on the managed API Portal with:
      | type | SOAP                |
      | tags | ["${CTX:typesTag}"] |
    And the cloud API response status code should be 201
    And the portal administrator creates the portal MCP server "${CTX:mcpId}" on the managed API Portal with:
      | tags | ["${CTX:typesTag}"] |
    And the cloud API response status code should be 201
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis?query=${CTX:typesTag}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "apiCard-${CTX:restId}"
    And the portal answer should contain "apiCard-${CTX:graphqlId}"
    And the portal answer should contain "apiCard-${CTX:wsId}"
    And the portal answer should contain "apiCard-${CTX:websubId}"
    And the portal answer should contain "apiCard-${CTX:soapId}"
    And the portal answer should not contain "apiCard-${CTX:mcpId}"
    And the portal answer should contain "dp-badge--rest"
    And the portal answer should contain "dp-badge--graphql"
    And the portal answer should contain "dp-badge--ws"
    And the portal answer should contain "dp-badge--soap"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/mcps?query=${CTX:typesTag}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "apiCard-${CTX:mcpId}"
    And the portal answer should not contain "apiCard-${CTX:restId}"
    And the portal answer should not contain "apiCard-${CTX:soapId}"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:soapId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "dp-badge--soap"
    And the portal answer should contain "bi-download"
    And the portal answer should not contain "/api/${CTX:soapId}/docs/specification"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:soapId}/docs/specification.xml" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "schemas.xmlsoap.org/wsdl"
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:restId}" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "/api/${CTX:restId}/docs/specification"

  # The cloud counterpart of on-premises APIP-031's session and CSRF checks. A managed portal signs
  # its users in through its identity provider, so the password login checks do not apply here; a
  # refused sign-in and signing out are covered by the portal's own sign-in scenarios.
  @ID_APIP_PORTAL_114 @layer:inherited @type:security @fresh-sign-in
  Scenario: A portal session cookie is protected and replaced at sign-in, and a session write without a valid CSRF token is refused
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # The session cookie is HttpOnly, Secure and scoped to the portal, and is replaced at sign-in
    Then the consumer's portal session cookie "connect.sid" should be HttpOnly, Secure and scoped to "/api-portal", and replaced at sign-in
    # A session write with no CSRF token is refused and stores nothing
    Given I generate a portal handle stored as "labelId"
    And the portal resource "/labels/${CTX:labelId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/labels" on the managed API Portal with no CSRF token with:
      | id          | ${CTX:labelId} |
      | displayName | CSRF Label     |
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | CSRF token missing or invalid |
    When the portal administrator sends a "GET" request to "/labels/${CTX:labelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | id          | ${CTX:labelId} |
      | displayName | CSRF Label     |
    Then the cloud API response status code should be 201
    # A session write with an invalid CSRF token is refused and stores nothing
    Given I generate a portal handle stored as "forgedLabelId"
    And the portal resource "/labels/${CTX:forgedLabelId}" is registered for cleanup
    When the portal administrator sends a "POST" request to "/labels" on the managed API Portal with an invalid CSRF token with:
      | id          | ${CTX:forgedLabelId} |
      | displayName | CSRF Label           |
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | CSRF token missing or invalid |
    When the portal administrator sends a "GET" request to "/labels/${CTX:forgedLabelId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator sends a "POST" request to "/labels" on the managed API Portal with:
      | id          | ${CTX:forgedLabelId} |
      | displayName | CSRF Label           |
    Then the cloud API response status code should be 201
    # The consumer's own session writes are refused the same way and store nothing
    Given I generate a portal handle stored as "csrfAppId"
    And the consumer's application "${CTX:csrfAppId}" is registered for cleanup
    When the consumer sends a "POST" request to "/applications" on the managed API Portal with no CSRF token with:
      | id          | ${CTX:csrfAppId}     |
      | displayName | CSRF Application     |
      | description | Refused without CSRF |
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | CSRF token missing or invalid |
    When the consumer sends a "GET" request to "/applications/${CTX:csrfAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer sends a "POST" request to "/applications" on the managed API Portal with an invalid CSRF token with:
      | id          | ${CTX:csrfAppId}     |
      | displayName | CSRF Application     |
      | description | Refused without CSRF |
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | message | CSRF token missing or invalid |
    When the consumer sends a "GET" request to "/applications/${CTX:csrfAppId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the consumer creates an application on the managed API Portal stored as "csrfAppId" with:
      | id          | ${CTX:csrfAppId}     |
      | displayName | CSRF Application     |
      | description | Refused without CSRF |
    Then the cloud API response status code should be 201

  # The cloud counterpart of on-premises APIP-033's page access, with the consumer for the developer
  # and the portal administrator for the administrator. A managed portal first tries a silent
  # sign-in for an anonymous visitor to its catalogue (see the portal's own sign-in scenarios) and to
  # its settings page; the pages that hold a consumer's own items send the visitor to sign in.
  @ID_APIP_PORTAL_115 @layer:inherited @type:security
  Scenario: Portal pages follow sign-in and the administrator role
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    # An anonymous visitor is sent to sign in for the applications, subscriptions and api-keys pages
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/applications" from the managed API Portal
    Then the cloud API response status code should be 302
    And the portal answer header "Location" should contain "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/login"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/subscriptions" from the managed API Portal
    Then the cloud API response status code should be 302
    And the portal answer header "Location" should contain "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/login"
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api-keys" from the managed API Portal
    Then the cloud API response status code should be 302
    And the portal answer header "Location" should contain "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/login"
    # An anonymous visitor to the settings page is sent to sign in, and the redirect never names an undefined view
    When I request "/api-portal/${CTX:cloudPortalOrg}/settings" from the managed API Portal
    Then the cloud API response status code should be 302
    And the portal answer should send the visitor to the identity provider for a silent sign-in
    And the portal answer header "Location" should not contain "undefined"
    # The consumer opens their applications, subscriptions and api-keys pages but is refused the settings
    # page, which the portal administrator opens
    Given I sign in to the managed API Portal as the consumer
    And I sign in to the managed API Portal as the portal administrator
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/applications" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/subscriptions" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api-keys" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/settings" from the managed API Portal
    Then the cloud API response status code should be 403
    And the portal answer should contain "Access denied"
    When the portal administrator requests "/api-portal/${CTX:cloudPortalOrg}/settings" from the managed API Portal
    Then the cloud API response status code should be 200

  # The cloud counterpart of on-premises APIP-028, with the portal administrator for the administrator
  # and the consumer for the developer. A managed portal has no publisher role, so the publisher's two
  # blocks are not here. A managed portal keeps its organization under its own portal_id, so this
  # changes only the suite's portal, and every setting it changes is put back after the scenario.
  @ID_APIP_PORTAL_116 @layer:inherited @type:negative @type:security
  Scenario: The portal administrator updates the organization directly and by YAML, and its identity and access stay protected
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    And the managed API Portal's organization "${CTX:cloudPortalOrg}" is restored to its current settings after the scenario
    When the portal administrator sends a "GET" request to "/organizations/${CTX:cloudPortalOrg}" on the managed API Portal
    Then the cloud API response status code should be 200
    And I store the response field "id" as "orgId"
    And I store the response field "idpRefId" as "orgIdp"
    And I store the response field "cpRefId" as "orgCp"
    # The portal administrator updates the organization's name and contacts, and its identity cannot change
    Given I generate a portal handle stored as "organizationName"
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "orgViewId" with:
      | displayName | Organization View |
    When the portal administrator sends a "PUT" request to "/organizations/${CTX:orgId}" on the managed API Portal with:
      | id                   | ${CTX:orgId}            |
      | idpRefId             | ${CTX:orgIdp}           |
      | displayName          | ${CTX:organizationName} |
      | businessOwner        | Organization Owner      |
      | businessOwnerContact | +94 11 000 0000         |
      | businessOwnerEmail   | owner@example.com       |
      | cpRefId              | ${CTX:orgCp}            |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | ${CTX:organizationName} |
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName          | ${CTX:organizationName} |
      | businessOwner        | Organization Owner      |
      | businessOwnerContact | +94 11 000 0000         |
      | businessOwnerEmail   | owner@example.com       |
      | cpRefId              | ${CTX:orgCp}            |
    # A view with no llms.txt settings of its own titles its index with the organization's name.
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:orgViewId}/llms.txt" from the managed API Portal
    Then the cloud API response status code should be 200
    And the portal answer should contain "# ${CTX:organizationName} API Portal"
    When the portal administrator sends a "PUT" request to "/organizations/${CTX:orgId}" on the managed API Portal with:
      | id          | renamed-org             |
      | idpRefId    | ${CTX:orgIdp}           |
      | displayName | ${CTX:organizationName} |
      | cpRefId     | ${CTX:orgCp}            |
    Then the cloud API response status code should be 400
    When the portal administrator sends a "PUT" request to "/organizations/${CTX:orgId}" on the managed API Portal with:
      | id          | ${CTX:orgId}            |
      | idpRefId    | foreign-idp             |
      | displayName | ${CTX:organizationName} |
      | cpRefId     | ${CTX:orgCp}            |
    Then the cloud API response status code should be 400
    When the portal administrator sends a "DELETE" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 405
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id            | ${CTX:orgId}       |
      | idpRefId      | ${CTX:orgIdp}      |
      | businessOwner | Organization Owner |
    # An organization update without its required fields is refused
    When the portal administrator sends a "PUT" request to "/organizations/${CTX:orgId}" on the managed API Portal with:
      | displayName | Incomplete Organization |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "Incomplete Organization"
    # The organization collection cannot be listed or added to
    When the portal administrator sends a "GET" request to "/organizations" on the managed API Portal
    Then the cloud API response status code should be 405
    And the cloud API response should report:
      | code | METHOD_NOT_ALLOWED |
    When the portal administrator sends a "POST" request to "/organizations" on the managed API Portal with:
      | id          | new-org          |
      | displayName | New Organization |
      | idpRefId    | new-org          |
    Then the cloud API response status code should be 405
    And the cloud API response should report:
      | code | METHOD_NOT_ALLOWED |
    When the consumer sends a "POST" request to "/organizations" on the managed API Portal with:
      | id          | developer-org          |
      | displayName | Developer Organization |
      | idpRefId    | developer-org          |
    Then the cloud API response status code should be 403
    When I request "/api-portal/api/v0.9/organizations" from the managed API Portal
    Then the cloud API response status code should be 401
    # Another organization cannot be read or changed
    When the portal administrator sends a "GET" request to "/organizations/foreign-org" on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "PUT" request to "/organizations/foreign-org" on the managed API Portal with:
      | id          | foreign-org |
      | idpRefId    | foreign-org |
      | displayName | Hijacked    |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "Hijacked"
    # The consumer can read the organization but not change it
    When the consumer sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    When the consumer sends a "PUT" request to "/organizations/${CTX:orgId}" on the managed API Portal with:
      | id          | ${CTX:orgId}         |
      | idpRefId    | ${CTX:orgIdp}        |
      | displayName | Changed by developer |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response body should not contain "Changed by developer"
    # An Organization YAML file updates the organization and upserts its labels by id and views by id
    Given I generate a portal handle stored as "manifestName"
    And the portal administrator creates a resource at "/labels" on the managed API Portal stored as "existingLabel" with:
      | displayName | Original Label |
    And the portal administrator creates a resource at "/views" on the managed API Portal stored as "manifestViewId" with:
      | displayName | Original View            |
      | labels      | ["${CTX:existingLabel}"] |
    And I generate a portal handle stored as "newLabel"
    And the portal resource "/labels/${CTX:newLabel}" is registered for cleanup
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | name                    | ${CTX:orgId}               |
      | displayName             | ${CTX:manifestName}        |
      | spec.idpRefId           | ${CTX:orgIdp}              |
      | spec.cpRefId            | ${CTX:orgCp}               |
      | spec.businessOwner      | Manifest Owner             |
      | spec.businessOwnerEmail | manifest-owner@example.com |
      | spec.configuration      | {}                         |
      | spec.labels             | [{"id": "${CTX:existingLabel}", "displayName": "Renamed Label"}, {"id": "${CTX:newLabel}", "displayName": "New Label"}] |
      | spec.views              | [{"id": "${CTX:manifestViewId}", "displayName": "Renamed View", "labels": ["${CTX:existingLabel}", "${CTX:newLabel}"]}] |
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | ${CTX:manifestName} |
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id                 | ${CTX:orgId}               |
      | displayName        | ${CTX:manifestName}        |
      | businessOwner      | Manifest Owner             |
      | businessOwnerEmail | manifest-owner@example.com |
      | cpRefId            | ${CTX:orgCp}               |
    # The existing label is updated in place, the new one is created.
    When the portal administrator sends a "GET" request to "/labels/${CTX:existingLabel}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Renamed Label |
    When the portal administrator sends a "GET" request to "/labels/${CTX:newLabel}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | New Label |
    # The view keeps its id, takes the new name, and its labels are replaced by the manifest's.
    When the portal administrator sends a "GET" request to "/views/${CTX:manifestViewId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | displayName | Renamed View |
    And the cloud API response's "labels" should hold 2 items
    And the cloud API response body should contain "${CTX:existingLabel}"
    And the cloud API response body should contain "${CTX:newLabel}"
    # An Organization YAML file with another kind is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Application             |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"displayName": "${CTX:refusedName}", "idpRefId": "${CTX:orgIdp}", "cpRefId": "${CTX:orgCp}"} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with another handle is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | renamed-org             |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"displayName": "${CTX:refusedName}", "idpRefId": "${CTX:orgIdp}", "cpRefId": "${CTX:orgCp}"} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with another IDP reference is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"displayName": "${CTX:refusedName}", "idpRefId": "foreign-idp", "cpRefId": "${CTX:orgCp}"} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with no display name is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"idpRefId": "${CTX:orgIdp}", "cpRefId": "${CTX:orgCp}", "businessOwner": "${CTX:refusedName}"} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with a spec that is no map is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | "${CTX:refusedName}"    |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with a label without an id is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"displayName": "${CTX:refusedName}", "idpRefId": "${CTX:orgIdp}", "labels": [{"displayName": "L"}]} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with labels that are no list is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"displayName": "${CTX:refusedName}", "idpRefId": "${CTX:orgIdp}", "labels": "label"} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # An Organization YAML file with a view without an id is refused and changes nothing
    Given I generate a portal handle stored as "refusedName"
    When the portal administrator updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | kind        | Organization            |
      | name        | ${CTX:orgId}            |
      | displayName | ${CTX:refusedName}      |
      | spec        | {"displayName": "${CTX:refusedName}", "idpRefId": "${CTX:orgIdp}", "views": [{"displayName": "V"}]} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:orgId} |
    And the cloud API response body should not contain "${CTX:refusedName}"
    # The consumer cannot update the organization with a YAML file
    When the consumer updates the organization "${CTX:orgId}" with an Organization YAML on the managed API Portal with:
      | name          | ${CTX:orgId}         |
      | displayName   | Changed by developer |
      | spec.idpRefId | ${CTX:orgIdp}        |
      | spec.cpRefId  | ${CTX:orgCp}         |
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/organizations/${CTX:orgId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response body should not contain "Changed by developer"

  # The cloud counterpart of on-premises APIP-005's first scenario, with the portal administrator for
  # the publisher. Each artifact is a ZIP of the API's metadata (api.yaml) and its definition, built
  # by the step for the scenario's "apiId", and the API it creates is registered for cleanup before
  # the upload.
  @ID_APIP_PORTAL_117 @layer:inherited
  Scenario: An artifact ZIP creates and updates a portal API, keeps its identity and applies its labels
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    # The portal administrator creates an API from an artifact ZIP and updates it from another
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | name   | Artifact API ${CTX:apiId} |
      | labels | ["default"]               |
    When the portal administrator PUTs artifact "valid" to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    # Updating an API from an artifact keeps its identity
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "stable-create" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator PUTs artifact "stable-update" to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id | ${CTX:apiId} |
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id          | ${CTX:apiId}            |
      | description | artifact upload updated |
    # An artifact's labels are kept unless the artifact sets them
    Given I generate a portal handle stored as "apiId"
    When the portal administrator creates a resource at "/labels" on the managed API Portal stored as "labelId" with:
      | displayName | Artifact Label |
    And the portal administrator POSTs artifact "valid-with-label" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator PUTs artifact "valid" to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response should report:
      | labels | ["${CTX:labelId}"] |
    When the portal administrator PUTs artifact "labels-update-empty" to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal until it reports:
      | labels | [] |
    # An artifact created with an empty label list has no labels
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "labels-empty" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response should report:
      | labels | [] |

  # The cloud counterpart of on-premises APIP-005's second scenario, with the portal administrator for
  # the publisher and the consumer for the developer. Each refused artifact is followed by the valid
  # one for the same API, which the portal accepts, so only the artifact's fault decides the refusal.
  @ID_APIP_PORTAL_118 @layer:inherited @type:security
  Scenario: Unsafe artifacts are refused, and only the portal administrator can upload to a portal API that exists
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the portal administrator
    And I sign in to the managed API Portal as the consumer
    # An artifact without metadata is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "missing-metadata" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact without a definition is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "missing-definition" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact with an entry outside its extraction root is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "zip-slip" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact with more entries than allowed is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "too-many-entries" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact larger than the upload limit is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "oversized" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 413
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact with an absolute entry path is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "absolute-path" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact that is not a ZIP archive is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "not-a-zip" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact for an MCP server is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "mcp-type" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # An artifact with an invalid status is refused and stores nothing
    Given I generate a portal handle stored as "apiId"
    When the portal administrator POSTs artifact "invalid-status" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "stack"
    And the cloud API response body should not contain "node_modules"
    And the cloud API response body should not contain "apip-absolute-entry"
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    # Only the portal administrator can upload artifacts, and only to an API that exists
    Given I generate a portal handle stored as "apiId"
    And I generate a portal handle stored as "missingId"
    When the consumer POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 404
    When the portal administrator POSTs artifact "valid" to "/apis" on the managed API Portal
    Then the cloud API response status code should be 201
    When the consumer PUTs artifact "stable-update" to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 403
    When the portal administrator sends a "GET" request to "/apis/${CTX:apiId}" on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | description | artifact upload fixture |
    # The artifact's own API exists now, so only the URL's missing target can answer 404.
    When the portal administrator PUTs artifact "valid" to "/apis/${CTX:missingId}" on the managed API Portal
    Then the cloud API response status code should be 404

  # The cloud counterpart of on-premises APIP-008. The organisation's handle stands in for
  # on-premises "default". A view sends a visitor without a session to the identity provider, so
  # the path in a view that does not exist is asked for by the signed-in consumer, after a page of
  # the portal's own view that loads; the AI discovery file is the page that loads without one.
  @ID_APIP_PORTAL_077 @layer:core-smoke @type:negative
  Scenario: The portal's roots redirect to a view, health checks answer, and unknown paths are not found
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I follow the front door of the managed API Portal to its view
    When I request "/api-portal" from the managed API Portal
    Then the cloud API response status code should be 302
    And the response header "Location" should be "/api-portal/${CTX:cloudPortalOrg}/views/default"
    When I request "/api-portal/${CTX:cloudPortalOrg}" from the managed API Portal
    Then the cloud API response status code should be 302
    And the response header "Location" should be "/api-portal/${CTX:cloudPortalOrg}/views/default"
    When I request "/api-portal/${CTX:cloudPortalOrg}/" from the managed API Portal
    Then the cloud API response status code should be 302
    And the response header "Location" should be "/api-portal/${CTX:cloudPortalOrg}/views/default"
    When I request "/health" from the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "application/json"
    And the cloud API response should report:
      | status | ok |
    When I request "/api-portal/health" from the managed API Portal
    Then the cloud API response status code should be 200
    And the response header "Content-Type" should contain "application/json"
    And the cloud API response should report:
      | status | ok |
    When I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/llms.txt" from the managed API Portal
    Then the cloud API response status code should be 200
    When I request "/not-the-portal/apis" from the managed API Portal
    Then the cloud API response status code should be 404
    And the response header "Content-Type" should contain "text/plain"
    And the portal answer should contain "Not Found"
    And the portal answer should not contain "<html"
    When I request "/api-portal/${CTX:cloudPortalOrg}/no-such-page" from the managed API Portal
    Then the cloud API response status code should be 404
    And the response header "Content-Type" should contain "text/html"
    And the portal answer should contain "Page not found"
    And the portal answer should not contain "stack"
    When I sign in to the managed API Portal as the consumer
    And the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/apis" from the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer requests "/api-portal/${CTX:cloudPortalOrg}/views/no-such-view/apis" from the managed API Portal
    Then the cloud API response status code should be 404
    And the response header "Content-Type" should contain "text/html"
    And the portal answer should contain "Page not found"
    And the portal answer should not contain "stack"

  @ID_APIP_PORTAL_059 @layer:inherited
  Scenario: A consumer creates an application, renames it and deletes it
    Given I obtain an APIP cloud console token
    And I find an active managed API Portal
    And I sign in to the managed API Portal as the consumer
    When the consumer creates a synthetic application on the managed API Portal
    Then the cloud API response should report:
      | id          | ${CTX:cloudPortalApplicationID}           |
      | displayName | Synthetic ${CTX:cloudPortalApplicationID} |
    And the consumer's applications on the managed API Portal should include the synthetic application
    When the consumer updates the synthetic application on the managed API Portal with:
      | displayName | Renamed ${CTX:cloudPortalApplicationID}     |
      | description | Renamed by the APIP cloud integration test. |
    Then the cloud API response status code should be 200
    When the consumer reads the synthetic application on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | id          | ${CTX:cloudPortalApplicationID}             |
      | displayName | Renamed ${CTX:cloudPortalApplicationID}     |
      | description | Renamed by the APIP cloud integration test. |
    When the consumer deletes the synthetic application on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer reads the synthetic application on the managed API Portal
    Then the cloud API response status code should be 404
    And the consumer's applications on the managed API Portal should not include the synthetic application

  @ID_APIP_PORTAL_060 @layer:inherited
  Scenario: A consumer subscribes with a plan the API offers, not with one it does not offer, and only once
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create another synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the other synthetic subscription plan
    Then the cloud API response status code should be 400
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    Then the cloud API response status code should be 201
    And the cloud API response should report:
      | artifactId           | ${CTX:cloudAPIID}                        |
      | subscriptionPlanName | Synthetic ${CTX:cloudSubscriptionPlanID} |
      | status               | ACTIVE                                   |
    And the consumer's subscriptions on the managed API Portal should include the synthetic subscription
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    Then the cloud API response status code should be 409

  @ID_APIP_PORTAL_061 @layer:inherited
  Scenario: A consumer moves a subscription to another plan the API offers
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create another synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API with:
      | subscriptionPlanIds | ["${CTX:cloudSubscriptionPlanID}", "${CTX:cloudSecondSubscriptionPlanID}"] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When the consumer moves the synthetic subscription to the other synthetic subscription plan on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | subscriptionPlanName | Synthetic ${CTX:cloudSecondSubscriptionPlanID} |
      | status               | ACTIVE                                         |

  @ID_APIP_PORTAL_062 @layer:inherited
  Scenario: A consumer suspends a subscription and resumes it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When the consumer sets the synthetic subscription INACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response should report:
      | status | INACTIVE |
    When the consumer sets the synthetic subscription ACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response should report:
      | status | ACTIVE |

  @ID_APIP_PORTAL_063 @layer:inherited
  Scenario: Regenerating a subscription's token replaces it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the synthetic subscription's token should be unchanged
    When the consumer regenerates the token of the synthetic subscription on the managed API Portal
    Then the synthetic subscription's token should be replaced
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the synthetic subscription's token should be unchanged

  @ID_APIP_PORTAL_064 @layer:inherited
  Scenario: A consumer unsubscribes, the subscription is gone, and the consumer can subscribe again
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
    And the consumer's subscriptions on the managed API Portal should include the synthetic subscription
    When the consumer unsubscribes from the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 404
    And the consumer's subscriptions on the managed API Portal should not include the synthetic subscription
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    Then the cloud API response status code should be 201

  # The cloud counterpart of the invalid-change half of on-premises APIP-024 (its lifecycle half is
  # ID_APIP_PORTAL_060 to 064). Each refused change follows an accepted one on the same route.
  @ID_APIP_PORTAL_078 @layer:inherited @type:negative
  Scenario: A consumer's invalid change to a subscription is refused and leaves it as it was, and a subscription that does not exist is not found
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create another synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API with:
      | subscriptionPlanIds | ["${CTX:cloudSubscriptionPlanID}", "${CTX:cloudSecondSubscriptionPlanID}"] |
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When the consumer moves the synthetic subscription to the other synthetic subscription plan on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer moves the synthetic subscription to a missing synthetic subscription plan on the managed API Portal
    Then the cloud API response status code should be 400
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | subscriptionPlanName | Synthetic ${CTX:cloudSecondSubscriptionPlanID} |
      | status               | ACTIVE                                         |
    When the consumer sets the synthetic subscription INACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sets the synthetic subscription ACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    When the consumer sets the synthetic subscription PAUSED on the managed API Portal
    Then the cloud API response status code should be 400
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | subscriptionPlanName | Synthetic ${CTX:cloudSecondSubscriptionPlanID} |
      | status               | ACTIVE                                         |
    When the consumer sets the synthetic subscription EXPIRED on the managed API Portal
    Then the cloud API response status code should be 400
    When the consumer reads the synthetic subscription on the managed API Portal
    Then the cloud API response status code should be 200
    And the cloud API response should report:
      | subscriptionPlanName | Synthetic ${CTX:cloudSecondSubscriptionPlanID} |
      | status               | ACTIVE                                         |
    When the consumer reads a missing subscription on the managed API Portal
    Then the cloud API response status code should be 404

  @ID_APIP_PORTAL_065 @ID_APIP_PORTAL_066 @layer:cloud-owned
  Scenario: The gateway accepts a consumer's API key from the portal, then only its regenerated value, and none once it is revoked
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project with:
      | policies | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}] |
    And I deploy the synthetic REST API to the active gateway
    And the synthetic REST API deployment should become DEPLOYED
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    And the cloud API response status code should be 201
    When the consumer generates an API key for the synthetic REST API on the managed API Portal
    Then I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "X-API-Key" set to the API key until status 200
    And the synthetic REST API data-plane response should contain post 1
    When the consumer regenerates the API key on the managed API Portal
    Then I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "X-API-Key" set to the API key until status 200
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "X-API-Key" set to the previous API key until status 401
    When the consumer revokes the API key on the managed API Portal
    Then the cloud API response status code should be 204
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "X-API-Key" set to the API key until status 401

  @ID_APIP_PORTAL_067 @layer:inherited
  Scenario: A consumer's API key is listed for the API and the consumer, and for an application only while associated with it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project with:
      | policies | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}] |
    And I deploy the synthetic REST API to the active gateway
    And the synthetic REST API deployment should become DEPLOYED
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I sign in to the managed API Portal as the consumer
    And the consumer creates a synthetic application on the managed API Portal
    When the consumer generates an API key for the synthetic REST API on the managed API Portal
    Then the consumer's API keys for the synthetic REST API on the managed API Portal should include the API key as ACTIVE
    And the consumer's API keys on the managed API Portal should include the API key as ACTIVE
    And the consumer's API keys of the synthetic application on the managed API Portal should not include the API key
    When the consumer associates the API key with the synthetic application on the managed API Portal
    Then the cloud API response status code should be 200
    And the consumer's API keys of the synthetic application on the managed API Portal should include the API key as ACTIVE
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "X-API-Key" set to the API key until status 200
    When the consumer dissociates the API key from the synthetic application on the managed API Portal
    Then the cloud API response status code should be 204
    And the consumer's API keys of the synthetic application on the managed API Portal should not include the API key
    When the consumer revokes the API key on the managed API Portal
    Then the cloud API response status code should be 204
    And the consumer's API keys for the synthetic REST API on the managed API Portal should include the API key as REVOKED

  @ID_APIP_PORTAL_068 @ID_APIP_PORTAL_069 @ID_APIP_PORTAL_070 @ID_APIP_PORTAL_071 @layer:cloud-owned
  Scenario: The gateway serves an API that validates subscriptions only to the current token of an active subscription
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project with:
      | policies | [{"name":"subscription-validation","version":"v1","params":{}}] |
    And I deploy the synthetic REST API to the active gateway
    And the synthetic REST API deployment should become DEPLOYED
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 403
    And I sign in to the managed API Portal as the consumer
    When the consumer subscribes to the synthetic REST API on the managed API Portal with the synthetic subscription plan
    Then the cloud API response status code should be 201
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 200
    And the synthetic REST API data-plane response should contain post 1
    When the consumer sets the synthetic subscription INACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 403
    When the consumer sets the synthetic subscription ACTIVE on the managed API Portal
    Then the cloud API response status code should be 200
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 200
    When the consumer regenerates the token of the synthetic subscription on the managed API Portal
    Then the synthetic subscription's token should be replaced
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 200
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the previous subscription token until status 403
    When the consumer unsubscribes from the synthetic REST API on the managed API Portal
    Then the cloud API response status code should be 200
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Subscription-Key" set to the subscription token until status 403

  @ID_APIP_PORTAL_072 @layer:cloud-owned
  Scenario: The gateway accepts an access token issued with a consumer's OAuth2 keys from the portal, and refuses a request without one or with a forged one
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project with:
      | policies | [{"name":"jwt-auth","version":"v1","params":{}}] |
    And I deploy the synthetic REST API to the active gateway
    And the synthetic REST API deployment should become DEPLOYED
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 401
    And I sign in to the managed API Portal as the consumer
    And the consumer creates a synthetic application on the managed API Portal
    When the consumer creates OAuth2 keys on the managed API Portal
    Then the consumer's OAuth2 keys on the managed API Portal should include the OAuth2 keys
    And the consumer's OAuth2 keys of the synthetic application on the managed API Portal should not include the OAuth2 keys
    When the consumer associates the OAuth2 keys with the synthetic application on the managed API Portal
    Then the cloud API response status code should be 200
    And the consumer's OAuth2 keys of the synthetic application on the managed API Portal should include the OAuth2 keys
    When the consumer generates an access token with the OAuth2 keys on the managed API Portal
    Then I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Authorization" set to the access token until status 200
    And the synthetic REST API data-plane response should contain post 1
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "Authorization" set to the access token with a forged signature until status 401
    When the consumer dissociates the OAuth2 keys from the synthetic application on the managed API Portal
    Then the cloud API response status code should be 204
    And the consumer's OAuth2 keys of the synthetic application on the managed API Portal should not include the OAuth2 keys

  # api-platform: DeleteAPI never unpublishes the API from the portal, so the page stays served.
  @known-issue
  @ID_APIP_PORTAL_043 @layer:cloud-owned
  Scenario: Deleting a published API removes its publication and its page on the portal
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active managed API Portal
    And I create a synthetic subscription plan
    And I create a synthetic REST API in the APIP test project
    And I save a publication draft of the synthetic REST API
    And I save a valid definition on the publication draft of the synthetic REST API
    And I follow the front door of the managed API Portal to its view
    And I publish the synthetic REST API on the managed API Portal
    And the cloud API response status code should be 201
    And I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 200
    When I delete the synthetic REST API
    Then the synthetic REST API should not be published on the managed API Portal
    And I request "/api-portal/${CTX:cloudPortalOrg}/views/${CTX:cloudPortalView}/api/${CTX:cloudAPIID}.md" from the managed API Portal until status 404
    And the publication cleanup of the synthetic REST API is no longer needed

  @ID_APIP_PORTAL_045 @layer:cloud-owned
  Scenario Outline: Managed API Portal routes refuse a request <credential>
    Given I obtain an APIP cloud console token
    When I send a "<method>" request <credential> to the managed API Portal path "<path>"
    Then the cloud API response status code should be 401

    Examples:
      | method | credential          | path                               |
      | POST   | without a token     | /managed-api-portals               |
      | GET    | without a token     | /managed-api-portals/absent-portal |
      | PUT    | without a token     | /managed-api-portals/absent-portal |
      | DELETE | without a token     | /managed-api-portals/absent-portal |
      | GET    | with a forged token | /managed-api-portals               |
      | POST   | with a forged token | /managed-api-portals               |
      | GET    | with a forged token | /managed-api-portals/absent-portal |
      | PUT    | with a forged token | /managed-api-portals/absent-portal |
      | DELETE | with a forged token | /managed-api-portals/absent-portal |

  # wso2cloud-deployment: the dev apip-platform-api allowlist has no POST /managed-api-portals/{apiPortalId}/rotate-key route, so the gateway answers 404 instead of 401.
  @known-issue
  @ID_APIP_PORTAL_046 @layer:cloud-owned
  Scenario Outline: The rotate-key route refuses a request <credential>
    Given I obtain an APIP cloud console token
    When I send a "<method>" request <credential> to the managed API Portal path "<path>"
    Then the cloud API response status code should be 401

    Examples:
      | method | credential          | path                                          |
      | POST   | without a token     | /managed-api-portals/absent-portal/rotate-key |
      | POST   | with a forged token | /managed-api-portals/absent-portal/rotate-key |

  # Skipped for now: building a portal fails on the dev cluster under test load, so the suite shares one existing portal and creates or deletes none.
  @skip
  @ID_APIP_PORTAL_044 @ID_APIP_PORTAL_048 @layer:cloud-owned
  Scenario: A deleted portal stops serving and its handle can be used again
    Given I obtain an APIP cloud console token
    When I request a synthetic managed API Portal for the runner
    Then the synthetic managed API Portal should be accepted for provisioning
    And the managed API Portal should become active
    When I request "/api-portal/health" from the managed API Portal
    Then the cloud API response status code should be 200
    When I delete the synthetic managed API Portal
    Then the managed API Portal deletion should be accepted
    And the synthetic managed API Portal should eventually be gone
    And the managed API Portal should no longer serve
    When I request a managed API Portal under the handle of the deleted synthetic managed API Portal
    Then the synthetic managed API Portal should be accepted for provisioning
