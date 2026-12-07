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
Feature: APIP cloud REST API lifecycle
  As an APIP cloud user
  I want to create, deploy, invoke, and delete a REST API
  So that both the control plane and gateway data plane are verified

  @TC_APIP_API_001 @TC_APIP_API_002 @TC_APIP_API_003 @TC_APIP_API_004 @TC_APIP_API_005 @TC_APIP_API_006 @TC_APIP_API_007 @TC_APIP_API_008 @ID_APIP_BASIC_001
  Scenario: A REST API can be deployed and invoked through the gateway
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    And the synthetic REST API data-plane response should contain post 1
    When I delete the synthetic REST API
    Then the synthetic REST API should eventually be absent

  @TC_APIP_API_009 @ID_APIP_BASIC_002
  Scenario: Creating an API whose name and version are already in use is rejected
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I create a synthetic REST API in the APIP test project
    And I submit a synthetic REST API creation request with:
      | displayName | Synthetic ${CTX:cloudAPIID} |
      | version     | 1.0.0                       |
    Then the cloud API response status code should be 409

  @TC_APIP_API_010 @ID_APIP_BASIC_003
  Scenario Outline: Creating an API with an invalid context or version is rejected
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I submit a synthetic REST API creation request with:
      | <field> | <value> |
    Then the cloud API response status code should be 400

    Examples:
      | field   | value        |
      | context | no-slash     |
      | context | /bad context |
      | version | 1 0          |
      | version | 1/0          |

  @TC_APIP_API_011 @ID_APIP_BASIC_004
  Scenario: An API deployed with security enabled refuses an unauthenticated call
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project with:
      | policies | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}] |
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 401

  @TC_APIP_API_012 @ID_APIP_BASIC_005
  Scenario: An API deployed with security enabled accepts a valid API key
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project with:
      | policies | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}] |
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    When I create an API key for the synthetic REST API
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" with header "X-API-Key" set to the API key until status 200
    Then the synthetic REST API data-plane response should contain post 1

  @TC_APIP_API_013 @ID_APIP_BASIC_006
  Scenario: A request to a path the API does not expose is answered with not found by the gateway
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/2" until status 404

  @TC_APIP_API_014 @ID_APIP_BASIC_007
  Scenario: A new version of an API routes independently of the previous version
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project with:
      | operations | [{"name":"getPostOne","request":{"method":"GET","path":"/posts/1"}}] |
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    When I create a new version "2.0.0" of the synthetic REST API with:
      | operations | [{"name":"getPostTwo","request":{"method":"GET","path":"/posts/2"}}] |
    And I deploy the new API version to the active gateway
    Then the new API version deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    And the synthetic REST API data-plane response should contain post 1
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudVersionAPIID}/2.0.0/posts/2" until status 200
    And the synthetic REST API data-plane response should contain post 2
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/2" until status 404

  @TC_APIP_API_015 @ID_APIP_BASIC_008
  Scenario: Undeploying an API stops the gateway serving it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I undeploy the synthetic REST API
    Then the synthetic REST API deployment should become UNDEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 404

  @TC_APIP_API_016 @ID_APIP_BASIC_009
  Scenario: Redeploying an API serves the updated definition without interrupting traffic
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I update the synthetic REST API with:
      | operations | [{"name":"getPostOne","request":{"method":"GET","path":"/posts/1"}},{"name":"getPostTwo","request":{"method":"GET","path":"/posts/2"}}] |
    And I redeploy the synthetic REST API to the active gateway
    Then a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" should keep returning 200 until the redeployment is DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/2" until status 200
    And the synthetic REST API data-plane response should contain post 2

  @ID_APIP_BASIC_010
  Scenario: An API imported from an OpenAPI file has the definition's operations and stored definition, and the gateway serves them
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I import a synthetic REST API from the spec fixture "petstore-v1.yaml"
    Then the synthetic REST API should have the operations of the spec fixture "petstore-v1.yaml"
    And the stored definition of the synthetic REST API should be the spec fixture "petstore-v1.yaml"
    When I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/pets/42" until status 200
    And the echo backend should have received a request for "/pets/42"
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/store/orders" until status 404

  @ID_APIP_BASIC_011
  Scenario: A second version imported under the same name keeps its own operations and definition
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I import a synthetic REST API from the spec fixture "petstore-v1.yaml"
    And I import a new version "2.0.0" of the synthetic REST API from the spec fixture "inventory.yaml"
    Then the new API version should have the synthetic REST API's display name and the version "2.0.0"
    And the synthetic REST API should have the operations of the spec fixture "petstore-v1.yaml"
    And the new API version should have the operations of the spec fixture "inventory.yaml"
    And the stored definition of the synthetic REST API should be the spec fixture "petstore-v1.yaml"
    And the stored definition of the new API version should be the spec fixture "inventory.yaml"

  @ID_APIP_BASIC_012
  Scenario: Deleting an imported API removes its definition, and the same API can be imported again with another definition
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I import a synthetic REST API from the spec fixture "petstore-v1.yaml"
    Then the stored definition of the synthetic REST API should be the spec fixture "petstore-v1.yaml"
    When I delete the synthetic REST API
    Then the synthetic REST API should eventually be absent
    And the synthetic REST API should have no stored definition
    When I import the deleted synthetic REST API again from the spec fixture "inventory.yaml"
    Then the synthetic REST API should have the operations of the spec fixture "inventory.yaml"
    And the stored definition of the synthetic REST API should be the spec fixture "inventory.yaml"

  @ID_APIP_BASIC_013 @type:negative
  Scenario: Importing with both a file and a URL, or with neither, is refused and creates nothing
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And an echo backend is available for deployment overrides
    When I submit a synthetic REST API import with:
      | file | @spec:petstore-v1.yaml       |
      | url  | ${CTX:cloudEchoBackendURL} |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "either"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | description | Neither a file nor a URL |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "either"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | file | @spec:petstore-v1.yaml |
    Then the cloud API response status code should be 201
    And the submitted synthetic REST API should exist

  @ID_APIP_BASIC_014 @type:negative
  Scenario Outline: Importing a file that is not a usable OpenAPI 3.x definition is refused with its reason and creates nothing
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I submit a synthetic REST API import with:
      | file | @spec:<fixture> |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "<reason>"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | file | @spec:petstore-v1.yaml |
    Then the cloud API response status code should be 201
    And the submitted synthetic REST API should exist

    Examples:
      | fixture          | reason                     |
      | empty-paths.yaml | at least one operation     |
      | invalid.yaml     | get.responses              |
      | swagger2.yaml    | Swagger 2.x is not allowed |

  # 5242880 bytes (5 MiB) is the platform's default definition size limit.
  @ID_APIP_BASIC_015 @type:boundary
  Scenario: A definition over the size limit is refused as too large and creates nothing
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I submit a synthetic REST API import with:
      | file | @generated-spec:5242881 |
    Then the cloud API response status code should be 413
    And the cloud API error code should be "PAYLOAD_TOO_LARGE"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | file | @spec:petstore-v1.yaml |
    Then the cloud API response status code should be 201
    And the submitted synthetic REST API should exist

  @ID_APIP_BASIC_016 @type:negative
  Scenario: Importing from the cloud metadata address or a file URL is refused and creates nothing
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And an echo backend is available for deployment overrides
    When I submit a synthetic REST API import with:
      | url | http://169.254.169.254/latest/meta-data/ |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DESTINATION_NOT_ALLOWED"
    And the cloud API response body should not contain "169.254"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | url | file:///etc/passwd |
    Then the cloud API response status code should be 400
    And the cloud API response body should contain "failed to fetch OpenAPI spec from the provided URL"
    And the cloud API response body should not contain "/etc/passwd"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | url | ${CTX:cloudEchoBackendURL} |
    Then the cloud API response status code should be 400
    And the cloud API response body should not contain "failed to fetch"
    And the submitted synthetic REST API should not exist
    When I submit a synthetic REST API import with:
      | file | @spec:petstore-v1.yaml |
    Then the cloud API response status code should be 201
    And the submitted synthetic REST API should exist

  @ID_APIP_BASIC_017
  Scenario: A new definition adds and removes operations, an operation it keeps keeps its policy, and a redeploy serves the result
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I import a synthetic REST API from the spec fixture "petstore-v1.yaml"
    And I add a header policy to the "listPets" operation of the synthetic REST API
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/pets" until status 200
    And the echoed request should carry the header policy's header
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/store/inventory" until status 200
    When I replace the definition of the synthetic REST API with the spec fixture "petstore-v2.yaml"
    Then the synthetic REST API should have the operations of the spec fixture "petstore-v2.yaml"
    And the "listPets" operation of the synthetic REST API should keep the header policy
    And the stored definition of the synthetic REST API should be the spec fixture "petstore-v2.yaml"
    When I redeploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/pets/42/photos" until status 200
    And the echo backend should have received a request for "/pets/42/photos"
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/store/inventory" until status 404
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/pets" until status 200
    And the echoed request should carry the header policy's header

  @ID_APIP_BASIC_018
  Scenario: A definition that renames an operation's path gives the renamed operation no policy, and it is served without it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I import a synthetic REST API from the spec fixture "petstore-v1.yaml"
    And I add a header policy to the "listPets" operation of the synthetic REST API
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/pets" until status 200
    And the echoed request should carry the header policy's header
    When I replace the definition of the synthetic REST API with the spec fixture "petstore-renamed.yaml"
    Then the synthetic REST API should have the operations of the spec fixture "petstore-renamed.yaml"
    And the "listAnimals" operation of the synthetic REST API should not have the header policy
    When I redeploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/animals" until status 200
    And the echo backend should have received a request for "/animals"
    And the echoed request should not carry the header policy's header

  @ID_APIP_BASIC_019
  Scenario: Validating an invalid OpenAPI file lists its errors and returns its content, and a valid file has none
    Given I obtain an APIP cloud console token
    When I validate the spec fixture "invalid.yaml"
    Then the OpenAPI validation should list the errors and return the definition
    When I validate the spec fixture "petstore-v1.yaml"
    Then the OpenAPI validation should find no errors

  @ID_APIP_BASIC_020
  Scenario: A changed context and version are kept, and a redeploy serves the API at the new context and no longer at the old one
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic REST API in the APIP test project
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I update the synthetic REST API with:
      | context | /${CTX:cloudAPIID}/v2 |
      | version | 2.0.0                 |
    And I read the synthetic REST API
    Then the cloud API response should report:
      | context | /${CTX:cloudAPIID}/v2 |
      | version | 2.0.0                 |
    When I redeploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v2/posts/1" until status 200
    And the synthetic REST API data-plane response should contain post 1
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 404

  @ID_APIP_BASIC_021 @type:negative
  Scenario: A REST API whose upstream is the cloud metadata address is refused on create and on update, while a permitted upstream is kept
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I submit a synthetic REST API creation request with:
      | upstreamUrl | http://169.254.169.254/latest |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DESTINATION_NOT_ALLOWED"
    And the cloud API error should name the field "upstream.main.url"
    And the cloud API response body should not contain "169.254"
    And the submitted synthetic REST API should not exist
    When I create a synthetic REST API in the APIP test project
    And an echo backend is available for deployment overrides
    And I update the synthetic REST API with:
      | upstreamUrl | ${CTX:cloudEchoBackendURL} |
    Then the cloud API response status code should be 200
    And the synthetic REST API's main upstream should be the echo backend
    When I try to update the synthetic REST API with:
      | upstreamUrl | http://169.254.169.254/latest |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DESTINATION_NOT_ALLOWED"
    And the cloud API error should name the field "upstream.main.url"
    And the synthetic REST API's main upstream should be the echo backend

  # The cloud counterpart of on-premises APIDEF-011. The URL that is no definition is the
  # testbench backend, which answers JSON, and it has to be public: the cloud fetches tenant URLs
  # only from public addresses. A URL the platform cannot fetch is answered 400, so the
  # validation result proves the URL was fetched. The cloud publishes no spec files to validate
  # by URL, so the valid definition is validated as a file.
  @ID_APIP_BASIC_022
  Scenario: Validating a URL that serves no OpenAPI definition lists its errors and returns no content, while a valid definition validates
    Given I obtain an APIP cloud console token
    When I validate the OpenAPI definition at the testbench backend URL
    Then the OpenAPI validation should list the errors and return no content
    When I validate the spec fixture "petstore-v1.yaml"
    Then the OpenAPI validation should find no errors

  # The cloud counterpart of on-premises CPLIM-001, at the cloud's request body cap: platform-api's
  # 10 MiB default, which the cloud does not change. The padding is a field the definition does not
  # define, so a body's size is all that sets the two requests apart.
  @ID_APIP_BASIC_023 @type:negative
  Scenario: A REST API create over the cloud's request body cap is refused, and one under it is created
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I create a synthetic REST API in the APIP test project with:
      | paddingBytes | 9437184 |
    Then the cloud API response status code should be 201
    And I read the synthetic REST API
    When I submit a synthetic REST API creation request with:
      | paddingBytes | 11534336 |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "VALIDATION_FAILED"
    And the submitted synthetic REST API should not exist

  # The cloud counterpart of on-premises "The REST API list is filtered by project" (platform-api
  # artifact management, which carries no scenario ID). The suite's two projects are shared with the
  # other runners' scenarios, so each list is checked for this scenario's two APIs, read page by
  # page, and not for its size. The second API goes in the suite's other project.
  @ID_APIP_BASIC_024 @type:negative
  Scenario: The REST API list of a project holds that project's APIs and not another project's
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I create a synthetic REST API in the APIP test project
    And I create a synthetic REST API in the other APIP test project
    Then the REST APIs listed for the APIP test project should contain the synthetic REST API
    And the REST APIs listed for the APIP test project should not contain the synthetic REST API of the other project
    And the REST APIs listed for the other APIP test project should contain the synthetic REST API of the other project
    And the REST APIs listed for the other APIP test project should not contain the synthetic REST API
    When I list the REST APIs of an APIP project that does not exist
    Then the cloud API response status code should be 404
