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

# Runs a real gateway on this machine, so it needs Docker and runs in the apip-cloud-self-hosted
# block, never in apip-cloud.
@apip-cloud @apip-cloud-self-hosted @SELF-HOSTED-GATEWAY
Feature: APIP cloud self-hosted gateway connected to the cloud control plane
  As an APIP cloud user
  I want a gateway I run myself to connect to the cloud with its registration token
  So that the APIs I deploy to it in the console are served by my gateway

  @ID_APIP_SELF_HOSTED_GATEWAY_003
  Scenario: A local gateway connects with its registration token and serves the API deployed to it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    Then the self-hosted APIP gateway should be retrievable and awaiting connection
    When I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I use the local self-hosted APIP gateway as the active gateway
    And I create a synthetic REST API in the APIP test project
    And I request a deployment of the synthetic REST API with:
      | environment | ${CTX:cloudGatewayEnvironment} |
      | gatewayId   | ${CTX:cloudGatewayID}          |
    Then the cloud API response status code should be 201
    And the deployment response should list the active gateway
    And the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I undeploy the synthetic REST API
    Then the synthetic REST API deployment should become UNDEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 404
    When I stop the local self-hosted APIP gateway
    Then the self-hosted APIP gateway should become inactive

  # The cloud counterpart of on-premises DEPLC-007's RestApi example. The two gateways are the
  # organisation's managed gateway and a local self-hosted gateway the scenario starts, so the API's
  # deployments are only this scenario's. Both gateways are in one environment, which runs one build
  # of an API at a time, so the self-hosted gateway takes the build the managed one runs.
  @ID_APIP_SELF_HOSTED_GATEWAY_007 @type:negative
  Scenario: A REST API's deployments on two gateways are listed, and filtered by gateway and by status
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I keep the active APIP gateway as the first gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I create a synthetic REST API in the APIP test project
    And I use the first gateway as the active gateway
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I keep the synthetic REST API deployment as "deployedId"
    When I use the local self-hosted APIP gateway as the active gateway
    And I deploy the synthetic REST API to the active gateway with the build its first gateway runs
    Then the synthetic REST API deployment should become DEPLOYED
    And I keep the synthetic REST API deployment as "undeployedId"
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I undeploy the synthetic REST API
    Then the synthetic REST API deployment should become UNDEPLOYED
    When I list the deployments of the synthetic REST API
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 2 items
    And the cloud API response's "list" item with "deploymentId" "${CTX:deployedId}" should report:
      | gatewayId | ${CTX:cloudFirstGatewayID} |
      | status    | DEPLOYED                     |
    And the cloud API response's "list" item with "deploymentId" "${CTX:undeployedId}" should report:
      | gatewayId | ${CTX:cloudSelfHostedGatewayID} |
      | status    | UNDEPLOYED                        |
    When I list the deployments of the synthetic REST API filtered by gatewayId "${CTX:cloudFirstGatewayID}"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:deployedId}"
    When I list the deployments of the synthetic REST API filtered by gatewayId "${CTX:cloudSelfHostedGatewayID}"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:undeployedId}"
    When I list the deployments of the synthetic REST API filtered by status "DEPLOYED"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:deployedId}"
    When I list the deployments of the synthetic REST API filtered by status "UNDEPLOYED"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:undeployedId}"
    When I list the deployments of the synthetic REST API filtered by status "RUNNING"
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DEPLOYMENT_INVALID_STATUS"
    When I stop the local self-hosted APIP gateway
    Then the self-hosted APIP gateway should become inactive

  # The cloud counterpart of on-premises DEPLC-007's GraphQL example. The two gateways are the
  # organisation's managed gateway and a local self-hosted gateway the scenario starts, so the API's
  # deployments are only this scenario's. Both gateways are in one environment, which runs one build
  # of an API at a time, so the self-hosted gateway takes the build the managed one runs.
  @ID_APIP_SELF_HOSTED_GATEWAY_008 @type:negative
  Scenario: A GraphQL API's deployments on two gateways are listed, and filtered by gateway and by status
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I keep the active APIP gateway as the first gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I create a synthetic GraphQL API in the APIP test project
    And I use the first gateway as the active gateway
    And I deploy the synthetic GraphQL API to the active gateway
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I keep the synthetic GraphQL API deployment as "deployedId"
    When I use the local self-hosted APIP gateway as the active gateway
    And I deploy the synthetic GraphQL API to the active gateway with the build its first gateway runs
    Then the synthetic GraphQL API deployment should become DEPLOYED
    And I keep the synthetic GraphQL API deployment as "undeployedId"
    And I send the GraphQL request "{ hello }" to the synthetic GraphQL API until status 200
    When I undeploy the synthetic GraphQL API
    Then the synthetic GraphQL API deployment should become UNDEPLOYED
    When I list the deployments of the synthetic GraphQL API
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 2 items
    And the cloud API response's "list" item with "deploymentId" "${CTX:deployedId}" should report:
      | gatewayId | ${CTX:cloudFirstGatewayID} |
      | status    | DEPLOYED                     |
    And the cloud API response's "list" item with "deploymentId" "${CTX:undeployedId}" should report:
      | gatewayId | ${CTX:cloudSelfHostedGatewayID} |
      | status    | UNDEPLOYED                        |
    When I list the deployments of the synthetic GraphQL API filtered by gatewayId "${CTX:cloudFirstGatewayID}"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:deployedId}"
    When I list the deployments of the synthetic GraphQL API filtered by gatewayId "${CTX:cloudSelfHostedGatewayID}"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:undeployedId}"
    When I list the deployments of the synthetic GraphQL API filtered by status "DEPLOYED"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:deployedId}"
    When I list the deployments of the synthetic GraphQL API filtered by status "UNDEPLOYED"
    Then the cloud API response status code should be 200
    And the cloud API response's "list" should hold 1 item
    And the cloud API response's "list" should hold an item with "deploymentId" "${CTX:undeployedId}"
    When I list the deployments of the synthetic GraphQL API filtered by status "RUNNING"
    Then the cloud API response status code should be 400
    And the cloud API error code should be "DEPLOYMENT_INVALID_STATUS"
    When I stop the local self-hosted APIP gateway
    Then the self-hosted APIP gateway should become inactive

  # The cloud counterpart of on-premises "An API deployed to two gateways is served by both, and
  # undeploy is isolated" (multigateway.feature, which carries no scenario ID), with the
  # organisation's managed gateway and a local self-hosted gateway the scenario starts.
  @ID_APIP_SELF_HOSTED_GATEWAY_009
  Scenario: An API deployed to two gateways is served by both, and an undeploy from one leaves the other serving it
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I keep the active APIP gateway as the first gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I create a synthetic REST API in the APIP test project
    And I use the first gateway as the active gateway
    And I deploy the synthetic REST API to the active gateway
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudFirstGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I use the local self-hosted APIP gateway as the active gateway
    And I deploy the synthetic REST API to the active gateway with the build its first gateway runs
    Then the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    And I send a "GET" request to "${CTX:cloudFirstGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I undeploy the synthetic REST API
    Then the synthetic REST API deployment should become UNDEPLOYED
    And I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 404
    And I send a "GET" request to "${CTX:cloudFirstGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I stop the local self-hosted APIP gateway
    Then the self-hosted APIP gateway should become inactive

  @ID_APIP_SELF_HOSTED_GATEWAY_010
  Scenario: A REST API created on a self-hosted gateway is pushed to the cloud as a read-only API of its project, deployed on that gateway
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I create a REST API on the local self-hosted APIP gateway in the APIP test project
    Then the cloud should hold the REST API from the local gateway as a read-only API of the APIP test project
    And the REST API from the local gateway should be deployed on the self-hosted APIP gateway in the cloud
    And I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200

  @ID_APIP_SELF_HOSTED_GATEWAY_011
  Scenario: Deleting a REST API on the self-hosted gateway that created it undeploys it in the cloud
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I create a REST API on the local self-hosted APIP gateway in the APIP test project
    Then the cloud should hold the REST API from the local gateway as a read-only API of the APIP test project
    And the REST API from the local gateway should be deployed on the self-hosted APIP gateway in the cloud
    And I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I delete the REST API on the local self-hosted APIP gateway
    Then the REST API from the local gateway should be undeployed on the self-hosted APIP gateway in the cloud
    And I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 404

  @ID_APIP_SELF_HOSTED_GATEWAY_012 @type:negative
  Scenario: A self-hosted gateway with its sync turned off serves a REST API created on it without pushing it to the cloud
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token and its sync with the control plane turned off
    Then the self-hosted APIP gateway should become active
    When I create a REST API on the local self-hosted APIP gateway in the APIP test project
    Then I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    And the cloud should not hold the REST API from the local gateway within 60 seconds
    # Positive control: the same lookup finds a REST API the cloud holds
    When I create a synthetic REST API in the APIP test project
    And I read the synthetic REST API
    Then the cloud API response status code should be 200

  @ID_APIP_SELF_HOSTED_GATEWAY_013 @type:negative
  Scenario: A definition uploaded in the cloud for a REST API a self-hosted gateway created is stored, but its operations do not change and it cannot be deployed from the cloud
    Given I obtain an APIP cloud console token
    And I find the APIP test project
    And I find an active APIP gateway
    And I select the active APIP gateway's environment for a self-hosted gateway
    When I create a synthetic self-hosted APIP gateway
    And I start a local APIP gateway connected to the cloud control plane with a new registration token
    Then the self-hosted APIP gateway should become active
    When I use the local self-hosted APIP gateway as the active gateway
    And I create a REST API on the local self-hosted APIP gateway in the APIP test project
    Then the cloud should hold the REST API from the local gateway as a read-only API of the APIP test project
    When I replace the definition of the synthetic REST API with the spec fixture "petstore-v1.yaml"
    Then the stored definition of the synthetic REST API should be the spec fixture "petstore-v1.yaml"
    When I read the synthetic REST API
    Then the cloud API response's "operations" should hold 1 item
    When I request a deployment of the synthetic REST API with:
      | environment | ${CTX:cloudGatewayEnvironment} |
      | gatewayId   | ${CTX:cloudGatewayID}          |
    Then the cloud API response status code should be 403
    And the cloud API response should report:
      | code | ARTIFACT_READ_ONLY |
    And I send a "GET" request to "${CTX:cloudLocalGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    # Positive control: the same deployment request deploys a REST API created in the cloud to the same gateway
    When I create a synthetic REST API in the APIP test project
    And I request a deployment of the synthetic REST API with:
      | environment | ${CTX:cloudGatewayEnvironment} |
      | gatewayId   | ${CTX:cloudGatewayID}          |
    Then the cloud API response status code should be 201
    And the synthetic REST API deployment should become DEPLOYED
    And I send a "GET" request to "${CTX:cloudGatewayEndpoint}/${CTX:cloudAPIID}/v1/posts/1" until status 200
    When I undeploy the synthetic REST API
    Then the synthetic REST API deployment should become UNDEPLOYED
