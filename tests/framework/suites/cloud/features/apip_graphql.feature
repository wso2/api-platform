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

@apip-cloud @GRAPHQL
Feature: APIP cloud GraphQL API lifecycle
  As an APIP cloud user
  I want to create, deploy, change and secure a GraphQL API
  So that the gateway serves it the way its definition and its builds say

  @ID_APIP_GRAPHQL_001
  Scenario: A GraphQL API created with its schema and deployed answers a query with the backend's data
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200
    And the GraphQL response should come from the GraphQL backend

  @ID_APIP_GRAPHQL_002
  Scenario: A mutation goes through the same route as a query and reaches the backend unchanged
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200
    And I send the GraphQL request "mutation { deletePost(id: 1) }" to the synthetic GraphQL API until status 200
    And the GraphQL response should come from the GraphQL backend

  @ID_APIP_GRAPHQL_003
  Scenario: After its upstream changes and it is redeployed, the gateway sends a GraphQL API's requests to the new upstream
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And an echo backend is available for deployment overrides
    When I create a synthetic GraphQL API in the APIP test project
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until the GraphQL backend answers
    When I update the synthetic GraphQL API with:
      | upstream | ${CTX:cloudEchoBackendURL} |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until the echo backend answers

  @ID_APIP_GRAPHQL_004
  Scenario: Replacing a GraphQL API's schema stores it, and the API returns the new schema
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I create a synthetic GraphQL API in the APIP test project
    Then the synthetic GraphQL API should have the schema "type Query { hello: String }"
    When I update the synthetic GraphQL API with:
      | sdl | type Query { hello: String ping: String } |
    Then the synthetic GraphQL API should have the schema "type Query { hello: String ping: String }"

  @ID_APIP_GRAPHQL_005
  Scenario: Schema validation resolves a valid schema and reports an invalid one as unresolved with its errors
    Given I obtain an APIP cloud console token
    When I validate the GraphQL schema "type Query { hello: String }"
    Then the GraphQL schema should be reported as resolved
    When I validate the GraphQL schema "type Query {"
    Then the GraphQL schema should be reported as not resolved

  @ID_APIP_GRAPHQL_006 @type:negative
  Scenario: A GraphQL API whose schema does not match its schema source or does not parse is refused and not created, and one whose schema URL cannot be fetched is created with no schema
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And an echo backend is available for deployment overrides
    When I submit a synthetic GraphQL API creation request with:
      | schemaSource | inline                     |
      | sdlUrl       | ${CTX:cloudEchoBackendURL} |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "VALIDATION_FAILED"
    And the submitted GraphQL API should not exist
    When I submit a synthetic GraphQL API creation request with:
      | sdl | type Query { |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "VALIDATION_FAILED"
    And the cloud API response body should contain "could not be parsed"
    And the submitted GraphQL API should not exist
    When I submit a synthetic GraphQL API creation request with:
      | schemaSource | url                                   |
      | sdlUrl       | ${CTX:cloudEchoBackendURL}/status/404 |
    Then the cloud API response status code should be 201
    And the submitted GraphQL API should exist
    And the submitted GraphQL API should have an empty schema

  @ID_APIP_GRAPHQL_007
  Scenario: Deploying a GraphQL API's build serves it, deploying an earlier build serves that one again, and undeploying stops it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And an echo backend is available for deployment overrides
    When I create a synthetic GraphQL API in the APIP test project
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until the GraphQL backend answers
    When I update the synthetic GraphQL API with:
      | upstream | ${CTX:cloudEchoBackendURL} |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until the echo backend answers
    When I deploy build 1 of the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until the GraphQL backend answers
    When I undeploy the synthetic GraphQL API
    Then the synthetic GraphQL API deployment should become UNDEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 404

  @ID_APIP_GRAPHQL_008
  Scenario: A GraphQL API with API key security refuses a request without a key, accepts its keys, and refuses a revoked key while another key still works
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project with:
      | policies | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}] |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 401
    When I create an API key for the synthetic GraphQL API
    And I create another API key for the synthetic GraphQL API
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API with header "X-API-Key" set to the API key until status 200
    Then the GraphQL response should come from the GraphQL backend
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API with header "X-API-Key" set to the other API key until status 200
    When I revoke the API key of the synthetic GraphQL API
    Then I send the GraphQL request "{ hello }" to the synthetic GraphQL API with header "X-API-Key" set to the API key until status 401
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API with header "X-API-Key" set to the other API key until status 200
    And the GraphQL response should come from the GraphQL backend

  @ID_APIP_GRAPHQL_009 @type:negative
  Scenario: A GraphQL API whose SDL URL is the cloud metadata address is refused before the SDL is fetched, while one with an inline SDL is created
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    When I submit a synthetic GraphQL API creation request with:
      | schemaSource | url                                   |
      | sdlUrl       | http://169.254.169.254/schema.graphql |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DESTINATION_NOT_ALLOWED"
    And the cloud API error should name the field "sdlUrl"
    And the cloud API response body should not contain "169.254"
    And the submitted GraphQL API should not exist
    When I submit a synthetic GraphQL API creation request with:
      | schemaSource | inline                       |
      | sdl          | type Query { hello: String } |
    Then the cloud API response status code should be 201
    And the submitted GraphQL API should exist

  # The cloud publishes no mock that serves a schema file or answers introspection, so the permitted
  # SDL URL and introspection endpoint are the echo backend. The SDL URL's errors prove its text was
  # fetched. The platform answers a failed introspection with a message alone, so the permitted
  # endpoint proves only that it was not refused, where a refused one is an error.
  @ID_APIP_GRAPHQL_010 @type:negative
  Scenario: Validating a GraphQL schema from a refused SDL URL or introspection endpoint is refused, while a permitted SDL URL is fetched
    Given I obtain an APIP cloud console token
    And an echo backend is available for deployment overrides
    When I validate a GraphQL schema with:
      | schemaSource | url                                   |
      | sdlUrl       | http://169.254.169.254/schema.graphql |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DESTINATION_NOT_ALLOWED"
    And the cloud API error should name the field "sdlUrl"
    And the cloud API response body should not contain "169.254"
    When I validate a GraphQL schema with:
      | schemaSource | introspection                  |
      | upstreamUrl  | http://169.254.169.254/graphql |
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DESTINATION_NOT_ALLOWED"
    And the cloud API error should name the field "upstream.main.url"
    When I validate a GraphQL schema with:
      | schemaSource | url                        |
      | sdlUrl       | ${CTX:cloudEchoBackendURL} |
    Then the GraphQL schema should be reported as not resolved with SDL errors
    When I validate a GraphQL schema with:
      | schemaSource | introspection              |
      | upstreamUrl  | ${CTX:cloudEchoBackendURL} |
    Then the GraphQL schema should be reported as not resolved

  # The cloud counterpart of on-premises "A GraphQL API exposes exactly one POST route - other methods
  # to the same context are not routed".
  @ID_APIP_GRAPHQL_011 @type:negative
  Scenario: A GraphQL API serves only POST on its context
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200
    When I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudGraphQLAPIID}/v1"
    Then the cloud API response status code should be 404
    When I send the GraphQL request "{ hello }" to the synthetic GraphQL API
    Then the cloud API response status code should be 200
    And the GraphQL response should come from the GraphQL backend

  # The cloud counterpart of on-premises "A GraphQL API with set-headers correctly mutates the proxied
  # response".
  @ID_APIP_GRAPHQL_012
  Scenario: A set-headers policy on a GraphQL API adds its header to the answer
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project with:
      | policies | [{"name":"set-headers","version":"v1","params":{"response":{"headers":[{"name":"X-GraphQL-Test-Marker","value":"graphql-policy-works"}]}}}] |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200
    When I send the GraphQL request "{ hello }" to the synthetic GraphQL API
    Then the cloud API response status code should be 200
    And the response header "X-GraphQL-Test-Marker" should be "graphql-policy-works"

  # The cloud counterpart of on-premises "A GraphQL API with cors answers a preflight request", which
  # accepts any successful status; the gateway answers a preflight with 204.
  @ID_APIP_GRAPHQL_013
  Scenario: A GraphQL API with a CORS policy answers a preflight request from its allowed origin
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project with:
      | policies | [{"name":"cors","version":"v1","params":{"allowedOrigins":["https://app.example.com"],"allowedMethods":["POST"],"allowedHeaders":["Content-Type"]}}] |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200
    When I send a "OPTIONS" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudGraphQLAPIID}/v1" with the headers:
      | Origin                        | https://app.example.com |
      | Access-Control-Request-Method | POST                    |
    Then the cloud API response status code should be 204
    And the response header "Access-Control-Allow-Origin" should be "https://app.example.com"

  # The cloud counterpart of on-premises "A GraphQL API with basic-ratelimit enforces its configured
  # limit". The request that finds the route ready is the first of the three the limit allows, and a
  # readiness request whose answer is lost fails the scenario rather than being sent again, since the
  # gateway may have counted it.
  @ID_APIP_GRAPHQL_014 @type:negative
  Scenario: A basic rate limit on a GraphQL API refuses the request past its limit
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    When I create a synthetic GraphQL API in the APIP test project with:
      | policies | [{"name":"basic-ratelimit","version":"v1","params":{"limits":[{"requests":3,"duration":"1h"}]}}] |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200, never repeating a request whose answer was lost
    When I send the GraphQL request "{ hello }" to the synthetic GraphQL API
    Then the cloud API response status code should be 200
    When I send the GraphQL request "{ hello }" to the synthetic GraphQL API
    Then the cloud API response status code should be 200
    When I send the GraphQL request "{ hello }" to the synthetic GraphQL API
    Then the cloud API response status code should be 429

  # The cloud counterpart of on-premises "A GraphQL API with jwt-auth rejects requests without a token
  # and accepts a valid one". The issuer jwt-auth trusts is a key manager in the gateway's own
  # configuration, so the scenario sets it on a synthetic managed gateway of its runner, never on the
  # shared one, and deploys the API there.
  @ID_APIP_GRAPHQL_015 @type:negative
  Scenario: A GraphQL API with jwt-auth refuses a request without a token and serves one with a valid token
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I choose a synthetic managed APIP gateway name
    When I request a synthetic managed APIP gateway that lasts for the runner with:
      | environment | ${CTX:cloudGatewayEnvironment} |
      | displayName | ${CTX:cloudManagedGatewayName} |
      | handle      | ${CTX:cloudManagedGatewayName} |
    Then the managed gateway request should be accepted
    And synthetic managed APIP gateway 1 should become active
    Given I work with the configuration of synthetic managed APIP gateway 1
    And the configuration of the selected gateway should become readable
    When I trust the testbench token issuer on the selected gateway as "testbench-issuer"
    And I use synthetic managed APIP gateway 1 as the active gateway
    And I create a synthetic GraphQL API in the APIP test project with:
      | policies | [{"name":"jwt-auth","version":"v1","params":{"issuers":["testbench-issuer"]}}] |
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 401
    When I obtain a token from the testbench token issuer
    Then I send the GraphQL request "{ hello }" to the synthetic GraphQL API with the header "Authorization" set to "Bearer ${CTX:cloudIssuerToken}" until status 200
