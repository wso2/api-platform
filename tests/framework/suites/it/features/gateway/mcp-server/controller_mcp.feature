# --------------------------------------------------------------------
# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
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

@gateway-controller-mcp @GWMCP
Feature: Gateway controller management MCP endpoint
  As an operator using an MCP client
  I want to manage the gateway through the controller's management MCP endpoint
  So that resources deployed through MCP are validated, routed and authorized like REST deployments

  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @GWMCP-001
  Scenario: tools/list advertises the management tools
    When I send an MCP "tools/list" request to the "gateway-controller" service
    Then the response status code should be 200
    And the response header "Content-Type" should contain "text/event-stream"
    And the response should be valid JSON
    And the JSON response array field "result.tools" should have 12 items
    And the response body should contain "wso2_apip_gw_deploy_api"
    And the response body should contain "wso2_apip_gw_undeploy_api"
    And the response body should contain "wso2_apip_gw_get_resource"

  @GWMCP-002
  Scenario: An API deployed through MCP routes traffic and is readable through MCP
    Given I generate a unique resource name from "mcp-tool-api" and store it as "apiName"
    And I generate a unique value from "mcp-tool-api" and store it as "apiDisplayName"
    And I generate a unique API version from "mcp-tool-api" and store it as "apiVersion"
    And I generate a unique API context from "/mcp-tool-api" and store it as "apiContext"
    When I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | ${CTX:apiDisplayName}             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.status" should be "success"
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "RestApi"
    And the JSON response field "result.structuredContent.resource.metadata.name" should be "${CTX:apiName}"
    When I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/us/seattle" until status 200
    Then the response should be successful
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.id" should be "${CTX:apiName}"
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:apiDisplayName}"

  @GWMCP-003
  Scenario: An API updated through MCP serves the new operation
    Given I generate a unique resource name from "mcp-tool-update" and store it as "apiName"
    And I generate a unique value from "mcp-tool-update" and store it as "apiDisplayName"
    And I generate a unique API version from "mcp-tool-update" and store it as "apiVersion"
    And I generate a unique API context from "/mcp-tool-update" and store it as "apiContext"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | ${CTX:apiDisplayName}             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    And the JSON response field "result.structuredContent.status" should be "success"
    When I update API "${CTX:apiName}" through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | ${CTX:apiDisplayName}             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"},{"method":"GET","path":"/alerts/active"}] |
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.status" should be "success"
    And the JSON response field "result.structuredContent.operation" should be "update"
    And the JSON response field "result.structuredContent.id" should be "${CTX:apiName}"
    When I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/alerts/active" until status 200
    Then the response should be successful

  @GWMCP-004
  Scenario: An API undeployed through MCP stops routing and can no longer be read
    Given I generate a unique resource name from "mcp-tool-undeploy" and store it as "apiName"
    And I generate a unique value from "mcp-tool-undeploy" and store it as "apiDisplayName"
    And I generate a unique API version from "mcp-tool-undeploy" and store it as "apiVersion"
    And I generate a unique API context from "/mcp-tool-undeploy" and store it as "apiContext"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | ${CTX:apiDisplayName}             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/us/seattle" until status 200
    When I undeploy API "${CTX:apiName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.status" should be "success"
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/us/seattle" until status 404
    Then the response status code should be 404
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-005
  Scenario: A GraphQL API deployed through MCP routes traffic, is readable and can be undeployed through MCP
    Given I generate a unique resource name from "mcp-tool-graphql" and store it as "graphqlName"
    And I generate a unique value from "mcp-tool-graphql" and store it as "graphqlDisplayName"
    And I generate a unique API version from "mcp-tool-graphql" and store it as "graphqlVersion"
    And I generate a unique API context from "/mcp-tool-graphql" and store it as "graphqlContext"
    When I deploy GraphQL API through MCP from "resources/templates/graphql-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}     |
      | name                   | ${CTX:graphqlName}            |
      | spec.displayName       | ${CTX:graphqlDisplayName}     |
      | spec.version           | ${CTX:graphqlVersion}         |
      | spec.context           | ${CTX:graphqlContext}         |
      | spec.upstream.main.url | http://testbench:3000/graphql |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "GraphQLApi"
    And the JSON response field "result.structuredContent.resource.metadata.name" should be "${CTX:graphqlName}"
    When I send a "POST" request to "${CTX:graphqlContext}" until status 200 with body:
      """
      {"query":"{ countries { code name } }"}
      """
    Then the response should be successful
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:graphqlDisplayName}"
    When I call the MCP tool "wso2_apip_gw_undeploy_api" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}","confirm":true}
      """
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-006
  Scenario: An invalid manifest is returned as a tool error and nothing is deployed
    Given I generate a unique resource name from "mcp-tool-invalid" and store it as "apiName"
    And I generate a unique API context from "/mcp-tool-invalid" and store it as "apiContext"
    When I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion               | ${CTX:gatewaySpecVersion}         |
      | name                     | ${CTX:apiName}                    |
      | spec.displayName         | MCP-Invalid-Upstream-API          |
      | spec.version             | v1.0                              |
      | spec.context             | ${CTX:apiContext}/$version        |
      | spec.upstreamDefinitions | [{"name":"backend-default","basePath":"/api-main","upstreams":[{"url":"http://testbench:3000?region=eu"}]}] |
      | spec.upstream.main.ref   | backend-default                   |
      | spec.operations          | [{"method":"GET","path":"/endpoint"}] |
    Then the response status code should be 200
    And the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "failed to create RestApi: Configuration validation failed"
    And the JSON response field "result.content[0].text" should contain "spec.upstreamDefinitions[0].upstreams[0].url"
    And the JSON response field "result.content[0].text" should contain "URL must not include a query string"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-007
  Scenario: A developer may deploy a REST API through MCP
    Given I authenticate using basic auth as "developer"
    And I generate a unique resource name from "mcp-tool-developer" and store it as "apiName"
    And I generate a unique value from "mcp-tool-developer" and store it as "apiDisplayName"
    And I generate a unique API version from "mcp-tool-developer" and store it as "apiVersion"
    And I generate a unique API context from "/mcp-tool-developer" and store it as "apiContext"
    When I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | ${CTX:apiDisplayName}             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.status" should be "success"

  @GWMCP-008
  Scenario: A consumer is refused a REST API deploy at the HTTP layer with a step-up challenge
    Given I authenticate using basic auth as "consumer"
    And I generate a unique resource name from "mcp-tool-consumer" and store it as "apiName"
    And I generate a unique API context from "/mcp-tool-consumer" and store it as "apiContext"
    When I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | MCP-Consumer-Denied-API           |
      | spec.version           | v1.0                              |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    Then the response status code should be 403
    And the response header "WWW-Authenticate" should match pattern "^Bearer error=.insufficient_scope., .*scope=.admin developer.$"
    And the JSON response field "code" should be "insufficient_scope"

  @GWMCP-009
  Scenario: A request without credentials is rejected before reaching MCP
    Given I clear all headers
    When I send an MCP "tools/list" request to the "gateway-controller" service
    Then the response status code should be 401
    And the JSON response field "code" should be "skip_authz"
    And the JSON response field "message" should be "no valid authentication credentials provided"

  @GWMCP-010
  Scenario: A body that is not a single JSON-RPC message is rejected
    When I send a "POST" request to the "gateway-controller" service at "/mcp" with body:
      """
      {"jsonrpc":
      """
    Then the response status code should be 400
    And the JSON response field "message" should be "Request body must be a single JSON-RPC message."

  @GWMCP-014
  Scenario: An MCP proxy deployed through MCP serves its tools, is readable and can be undeployed through MCP
    Given I generate a unique resource name from "mcp-tool-mcpproxy" and store it as "mcpName"
    And I generate a unique value from "mcp-tool-mcpproxy" and store it as "mcpDisplayName"
    And I generate a unique API version from "mcp-tool-mcpproxy" and store it as "mcpVersion"
    And I generate a unique API context from "/mcp-tool-mcpproxy" and store it as "mcpContext"
    When I deploy MCP proxy through MCP from "resources/templates/mcp.yaml" with values:
      | apiVersion        | ${CTX:gatewaySpecVersion}                          |
      | name              | ${CTX:mcpName}                                     |
      | displayName       | ${CTX:mcpDisplayName}                              |
      | version           | ${CTX:mcpVersion}                                  |
      | context           | ${CTX:mcpContext}                                  |
      | specVersion       | 2025-06-18                                         |
      | spec.upstream.url | http://testbench:3009${CTX:gatewayMCPUpstreamPath} |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "Mcp"
    And the JSON response field "result.structuredContent.resource.metadata.name" should be "${CTX:mcpName}"
    When I set header "Content-Type" to "application/json"
    And I set header "Accept" to "application/json, text/event-stream"
    And I send a "POST" request to "${CTX:mcpContext}/mcp" until status 200 with body:
      """
      {"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"warmup","version":"1.0.0"}}}
      """
    When I use the MCP Client to send an initialize request to "${CTX:mcpContext}/mcp"
    Then the response should be successful
    When I use the MCP Client to send "add" tools/call request to "${CTX:mcpContext}/mcp"
    Then the response should be successful
    And the JSON response field "result.content[0].text" should contain "The sum of 40 and 60 is 100."
    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Mcp","id":"${CTX:mcpName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:mcpDisplayName}"
    When I undeploy MCP proxy "${CTX:mcpName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I send a "GET" request to "${CTX:mcpContext}/mcp" until status 404
    Then the response status code should be 404
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Mcp","id":"${CTX:mcpName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-015
  Scenario: An LLM provider template applied through MCP is readable and can be deleted through MCP
    Given I generate a unique resource name from "mcp-tool-template" and store it as "templateName"
    And I generate a unique value from "mcp-tool-template" and store it as "templateDisplayName"
    When I apply LLM provider template through MCP from "resources/templates/llm-provider-template.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion} |
      | name        | ${CTX:templateName}       |
      | displayName | ${CTX:templateDisplayName} |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "LlmProviderTemplate"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProviderTemplate","id":"${CTX:templateName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:templateDisplayName}"
    When I delete LLM provider template "${CTX:templateName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProviderTemplate","id":"${CTX:templateName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-016
  Scenario: An LLM provider deployed through MCP routes chat completions, is readable and can be undeployed through MCP
    Given I generate a unique resource name from "mcp-tool-provider-template" and store it as "templateName"
    And I generate a unique value from "mcp-tool-provider-template" and store it as "templateDisplayName"
    And I generate a unique resource name from "mcp-tool-provider" and store it as "providerName"
    And I generate a unique value from "mcp-tool-provider" and store it as "providerDisplayName"
    And I generate a unique API version from "mcp-tool-provider" and store it as "providerVersion"
    And I generate a unique API context from "/mcp-tool-provider" and store it as "providerContext"
    And I apply LLM provider template through MCP from "resources/templates/llm-provider-template.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion}  |
      | name        | ${CTX:templateName}        |
      | displayName | ${CTX:templateDisplayName} |
    When I deploy LLM provider through MCP from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerDisplayName} |
      | version            | ${CTX:providerVersion}     |
      | template           | ${CTX:templateName}        |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3002      |
      | accessControl.mode | allow_all                  |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "LlmProvider"
    And the JSON response field "result.structuredContent.resource.metadata.name" should be "${CTX:providerName}"
    When I set header "Content-Type" to "application/json"
    And I send a "POST" request to "${CTX:providerContext}/chat/completions" until status 200 with body:
      """
      {"model":"gpt-4","messages":[{"role":"user","content":"Hello"}]}
      """
    Then the response should be successful
    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProvider","id":"${CTX:providerName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:providerDisplayName}"
    When I undeploy LLM provider "${CTX:providerName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I send a "GET" request to "${CTX:providerContext}/chat/completions" until status 404
    Then the response status code should be 404
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProvider","id":"${CTX:providerName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-017
  Scenario: An LLM proxy deployed through MCP routes chat completions to its provider, is readable and can be undeployed through MCP
    Given I generate a unique resource name from "mcp-tool-proxy-template" and store it as "templateName"
    And I generate a unique value from "mcp-tool-proxy-template" and store it as "templateDisplayName"
    And I generate a unique resource name from "mcp-tool-proxy-backend" and store it as "backendName"
    And I generate a unique value from "mcp-tool-proxy-backend" and store it as "backendDisplayName"
    And I generate a unique API version from "mcp-tool-proxy-backend" and store it as "backendVersion"
    And I generate a unique API context from "/mcp-tool-proxy-backend" and store it as "backendContext"
    And I generate a unique resource name from "mcp-tool-proxy" and store it as "proxyName"
    And I generate a unique value from "mcp-tool-proxy" and store it as "proxyDisplayName"
    And I generate a unique API version from "mcp-tool-proxy" and store it as "proxyVersion"
    And I generate a unique API context from "/mcp-tool-proxy" and store it as "proxyContext"
    And I apply LLM provider template through MCP from "resources/templates/llm-provider-template.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion}  |
      | name        | ${CTX:templateName}        |
      | displayName | ${CTX:templateDisplayName} |
    And I deploy LLM provider through MCP from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion} |
      | name               | ${CTX:backendName}        |
      | displayName        | ${CTX:backendDisplayName} |
      | version            | ${CTX:backendVersion}     |
      | template           | ${CTX:templateName}       |
      | spec.context       | ${CTX:backendContext}     |
      | spec.upstream.url  | http://testbench:3002     |
      | accessControl.mode | allow_all                 |
    When I deploy LLM proxy through MCP from "resources/templates/llm-proxy.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion} |
      | name        | ${CTX:proxyName}          |
      | displayName | ${CTX:proxyDisplayName}   |
      | version     | ${CTX:proxyVersion}       |
      | context     | ${CTX:proxyContext}       |
      | provider.id | ${CTX:backendName}        |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "LlmProxy"
    And the JSON response field "result.structuredContent.resource.metadata.name" should be "${CTX:proxyName}"
    When I send a "GET" request to "${CTX:proxyContext}/chat/completions" until status 200
    Then the response should be successful
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProxy","id":"${CTX:proxyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:proxyDisplayName}"
    When I undeploy LLM proxy "${CTX:proxyName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I send a "GET" request to "${CTX:proxyContext}/chat/completions" until status 404
    Then the response status code should be 404
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProxy","id":"${CTX:proxyName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-018
  Scenario: An Agent deployed through MCP serves A2A requests, is readable and can be undeployed through MCP
    Given I generate a unique resource name from "mcp-tool-agent" and store it as "agentName"
    And I generate a unique value from "mcp-tool-agent" and store it as "agentDisplayName"
    And I generate a unique API context from "/mcp-tool-agent" and store it as "agentContext"
    When I deploy Agent through MCP from "resources/templates/agent.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion}                                                                           |
      | name        | ${CTX:agentName}                                                                                    |
      | displayName | ${CTX:agentDisplayName}                                                                             |
      | context     | ${CTX:agentContext}                                                                                 |
      | upstreamUrl | http://a2a-trip-planner:9099                                                                        |
      | transports  | [{"protocolBinding":"JSONRPC","pathPrefix":"/"},{"protocolBinding":"HTTP+JSON","pathPrefix":"/v1"}] |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "Agent"
    And the JSON response field "result.structuredContent.resource.metadata.name" should be "${CTX:agentName}"
    When I set header "A2A-Version" to "1.0"
    And I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 200
    Then the response should be successful
    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Agent","id":"${CTX:agentName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "${CTX:agentDisplayName}"
    When I undeploy Agent "${CTX:agentName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I send a "GET" request to "${CTX:agentContext}/v1/tasks" until status 404
    Then the response status code should be 404
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Agent","id":"${CTX:agentName}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-019
  Scenario: A Secret applied through MCP is read only after a reveal or redact choice and can be deleted through MCP
    Given I generate a unique resource name from "mcp-tool-secret" and store it as "secretName"
    When I apply Secret through MCP from "resources/templates/secret.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion} |
      | name        | ${CTX:secretName}         |
      | displayName | MCP Tool Secret           |
      | value       | mcp-tool-secret-value     |
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.kind" should be "Secret"
    And the JSON response field "result.structuredContent.resource.spec.value" should not exist
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Secret","id":"${CTX:secretName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "its value is a credential"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Secret","id":"${CTX:secretName}","secretValue":"redact"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.displayName" should be "MCP Tool Secret"
    And the JSON response field "result.structuredContent.resource.spec.value" should not exist
    And the JSON response field "result.structuredContent.notice" should contain "spec.value was left out"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Secret","id":"${CTX:secretName}","secretValue":"reveal"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.spec.value" should be "mcp-tool-secret-value"
    When I delete Secret "${CTX:secretName}" through MCP
    Then the response status code should be 200
    And the JSON response field "result.structuredContent.message" should contain "deleted successfully"
    When I call the MCP tool "wso2_apip_gw_get_resource" on the "gateway-controller" service with arguments:
      """
      {"kind":"Secret","id":"${CTX:secretName}","secretValue":"redact"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "not found"

  @GWMCP-020
  Scenario: An undeploy through MCP that is not confirmed is refused and the API keeps serving
    Given I generate a unique resource name from "mcp-tool-noconfirm" and store it as "apiName"
    And I generate a unique API context from "/mcp-tool-noconfirm" and store it as "apiContext"
    And I generate a unique API version from "mcp-tool-noconfirm" and store it as "apiVersion"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | MCP-No-Confirm-API                |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/us/seattle" until status 200
    When I call the MCP tool "wso2_apip_gw_undeploy_api" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}","confirm":false}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "confirm the kind and id with the user"
    When I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/us/seattle"
    Then the response status code should be 200

  @GWMCP-021
  Scenario: Listing one kind through MCP returns the full manifests of its resources
    Given I generate a unique resource name from "mcp-tool-list" and store it as "apiName"
    And I generate a unique value from "mcp-tool-list" and store it as "apiDisplayName"
    And I generate a unique API context from "/mcp-tool-list" and store it as "apiContext"
    And I generate a unique API version from "mcp-tool-list" and store it as "apiVersion"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | ${CTX:apiDisplayName}             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    When I call the MCP tool "wso2_apip_gw_list_resources" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.kind" should be "RestApi"
    And the JSON response should have field "result.structuredContent.count"
    And the response body should contain "${CTX:apiName}"
    And the response body should contain "${CTX:apiDisplayName}"

  @GWMCP-022
  Scenario: Listing through MCP without a kind returns an inventory across kinds
    Given I generate a unique resource name from "mcp-tool-inventory" and store it as "apiName"
    And I generate a unique API context from "/mcp-tool-inventory" and store it as "apiContext"
    And I generate a unique API version from "mcp-tool-inventory" and store it as "apiVersion"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | MCP-Inventory-API                 |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    When I call the MCP tool "wso2_apip_gw_list_resources" on the "gateway-controller" service with arguments:
      """
      {}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response should have field "result.structuredContent.total"
    And the JSON response should have field "result.structuredContent.kinds.RestApi.count"
    And the response body should contain "${CTX:apiName}"

  @GWMCP-023
  Scenario: An API key issued through MCP authenticates traffic, is listed masked, and stops working once rotated and revoked
    Given I generate a unique resource name from "mcp-tool-keys" and store it as "apiName"
    And I generate a unique API context from "/mcp-tool-keys" and store it as "apiContext"
    And I generate a unique API version from "mcp-tool-keys" and store it as "apiVersion"
    And I generate a unique resource name from "mcp-tool-key" and store it as "keyName"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}                                                           |
      | name                   | ${CTX:apiName}                                                                      |
      | spec.displayName       | MCP-Keys-API                                                                        |
      | spec.version           | ${CTX:apiVersion}                                                                   |
      | spec.context           | ${CTX:apiContext}/$version                                                          |
      | spec.upstream.main.url | http://testbench:3002                                                               |
      | spec.policies          | [{"name":"api-key-auth","version":"v1","params":{"key":"X-API-Key","in":"header"}}] |
      | spec.operations        | [{"method":"GET","path":"/probe"}]                                                  |
    When I call the MCP tool "wso2_apip_gw_issue_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}","keyName":"${CTX:keyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "generate"
    And I store the JSON response field "result.structuredContent.result.apiKey.apiKey" as "firstKey"
    When I clear all headers
    And I set header "X-API-Key" to "${CTX:firstKey}"
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 200
    Then the response should be successful

    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:keyName}"
    And the response body should not contain "${CTX:firstKey}"

    When I call the MCP tool "wso2_apip_gw_rotate_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}","keyName":"${CTX:keyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "regenerate"
    And I store the JSON response field "result.structuredContent.result.apiKey.apiKey" as "secondKey"
    When I clear all headers
    And I set header "X-API-Key" to "${CTX:firstKey}"
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 401
    Then the response status code should be 401
    When I set header "X-API-Key" to "${CTX:secondKey}"
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 200
    Then the response should be successful

    When I clear all headers
    And I authenticate using basic auth as "admin"
    And I call the MCP tool "wso2_apip_gw_revoke_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"RestApi","id":"${CTX:apiName}","keyName":"${CTX:keyName}","confirm":true}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.status" should be "success"
    When I clear all headers
    And I set header "X-API-Key" to "${CTX:secondKey}"
    And I send a "GET" request to "${CTX:apiContext}/${CTX:apiVersion}/probe" until status 401
    Then the response status code should be 401

  @GWMCP-024
  Scenario: An API key can be issued, listed and revoked through MCP on a GraphQL API
    Given I generate a unique resource name from "mcp-tool-gqlkeys" and store it as "graphqlName"
    And I generate a unique API version from "mcp-tool-gqlkeys" and store it as "graphqlVersion"
    And I generate a unique API context from "/mcp-tool-gqlkeys" and store it as "graphqlContext"
    And I generate a unique resource name from "mcp-tool-gqlkey" and store it as "keyName"
    And I deploy GraphQL API through MCP from "resources/templates/graphql-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}     |
      | name                   | ${CTX:graphqlName}            |
      | spec.displayName       | MCP-GraphQL-Keys-API          |
      | spec.version           | ${CTX:graphqlVersion}         |
      | spec.context           | ${CTX:graphqlContext}         |
      | spec.upstream.main.url | http://testbench:3000/graphql |
    When I call the MCP tool "wso2_apip_gw_issue_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}","keyName":"${CTX:keyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.kind" should be "GraphQLApi"
    And the JSON response should have field "result.structuredContent.result.apiKey.apiKey"
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:keyName}"
    When I call the MCP tool "wso2_apip_gw_revoke_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}","keyName":"${CTX:keyName}","confirm":true}
      """
    Then the JSON response field "result.isError" should not exist
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"GraphQLApi","id":"${CTX:graphqlName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should not contain "${CTX:keyName}"

  @GWMCP-025
  Scenario: An API key can be issued, listed and revoked through MCP on an LLM provider
    Given I generate a unique resource name from "mcp-tool-provkeys-template" and store it as "templateName"
    And I generate a unique value from "mcp-tool-provkeys-template" and store it as "templateDisplayName"
    And I generate a unique resource name from "mcp-tool-provkeys" and store it as "providerName"
    And I generate a unique value from "mcp-tool-provkeys" and store it as "providerDisplayName"
    And I generate a unique API version from "mcp-tool-provkeys" and store it as "providerVersion"
    And I generate a unique API context from "/mcp-tool-provkeys" and store it as "providerContext"
    And I generate a unique resource name from "mcp-tool-provkey" and store it as "keyName"
    And I apply LLM provider template through MCP from "resources/templates/llm-provider-template.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion}  |
      | name        | ${CTX:templateName}        |
      | displayName | ${CTX:templateDisplayName} |
    And I deploy LLM provider through MCP from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion}  |
      | name               | ${CTX:providerName}        |
      | displayName        | ${CTX:providerDisplayName} |
      | version            | ${CTX:providerVersion}     |
      | template           | ${CTX:templateName}        |
      | spec.context       | ${CTX:providerContext}     |
      | spec.upstream.url  | http://testbench:3002      |
      | accessControl.mode | allow_all                  |
    When I call the MCP tool "wso2_apip_gw_issue_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProvider","id":"${CTX:providerName}","keyName":"${CTX:keyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.kind" should be "LlmProvider"
    And the JSON response should have field "result.structuredContent.result.apiKey.apiKey"
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProvider","id":"${CTX:providerName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:keyName}"
    When I call the MCP tool "wso2_apip_gw_revoke_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProvider","id":"${CTX:providerName}","keyName":"${CTX:keyName}","confirm":true}
      """
    Then the JSON response field "result.isError" should not exist
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProvider","id":"${CTX:providerName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should not contain "${CTX:keyName}"

  @GWMCP-026
  Scenario: An API key can be issued, listed and revoked through MCP on an LLM proxy
    Given I generate a unique resource name from "mcp-tool-pxkeys-template" and store it as "templateName"
    And I generate a unique value from "mcp-tool-pxkeys-template" and store it as "templateDisplayName"
    And I generate a unique resource name from "mcp-tool-pxkeys-backend" and store it as "backendName"
    And I generate a unique value from "mcp-tool-pxkeys-backend" and store it as "backendDisplayName"
    And I generate a unique API version from "mcp-tool-pxkeys-backend" and store it as "backendVersion"
    And I generate a unique API context from "/mcp-tool-pxkeys-backend" and store it as "backendContext"
    And I generate a unique resource name from "mcp-tool-pxkeys" and store it as "proxyName"
    And I generate a unique value from "mcp-tool-pxkeys" and store it as "proxyDisplayName"
    And I generate a unique API version from "mcp-tool-pxkeys" and store it as "proxyVersion"
    And I generate a unique API context from "/mcp-tool-pxkeys" and store it as "proxyContext"
    And I generate a unique resource name from "mcp-tool-pxkey" and store it as "keyName"
    And I apply LLM provider template through MCP from "resources/templates/llm-provider-template.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion}  |
      | name        | ${CTX:templateName}        |
      | displayName | ${CTX:templateDisplayName} |
    And I deploy LLM provider through MCP from "resources/templates/llm-provider.yaml" with values:
      | apiVersion         | ${CTX:gatewaySpecVersion} |
      | name               | ${CTX:backendName}        |
      | displayName        | ${CTX:backendDisplayName} |
      | version            | ${CTX:backendVersion}     |
      | template           | ${CTX:templateName}       |
      | spec.context       | ${CTX:backendContext}     |
      | spec.upstream.url  | http://testbench:3002     |
      | accessControl.mode | allow_all                 |
    And I deploy LLM proxy through MCP from "resources/templates/llm-proxy.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion} |
      | name        | ${CTX:proxyName}          |
      | displayName | ${CTX:proxyDisplayName}   |
      | version     | ${CTX:proxyVersion}       |
      | context     | ${CTX:proxyContext}       |
      | provider.id | ${CTX:backendName}        |
    When I call the MCP tool "wso2_apip_gw_issue_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProxy","id":"${CTX:proxyName}","keyName":"${CTX:keyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.kind" should be "LlmProxy"
    And the JSON response should have field "result.structuredContent.result.apiKey.apiKey"
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProxy","id":"${CTX:proxyName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:keyName}"
    When I call the MCP tool "wso2_apip_gw_revoke_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProxy","id":"${CTX:proxyName}","keyName":"${CTX:keyName}","confirm":true}
      """
    Then the JSON response field "result.isError" should not exist
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"LlmProxy","id":"${CTX:proxyName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should not contain "${CTX:keyName}"

  @GWMCP-027
  Scenario: An API key can be issued, listed and revoked through MCP on an Agent
    Given I generate a unique resource name from "mcp-tool-agentkeys" and store it as "agentName"
    And I generate a unique API context from "/mcp-tool-agentkeys" and store it as "agentContext"
    And I generate a unique resource name from "mcp-tool-agentkey" and store it as "keyName"
    And I deploy Agent through MCP from "resources/templates/agent.yaml" with values:
      | apiVersion  | ${CTX:gatewaySpecVersion}                                                                           |
      | name        | ${CTX:agentName}                                                                                    |
      | displayName | MCP Agent Keys                                                                                      |
      | context     | ${CTX:agentContext}                                                                                 |
      | upstreamUrl | http://a2a-trip-planner:9099                                                                        |
      | transports  | [{"protocolBinding":"JSONRPC","pathPrefix":"/"},{"protocolBinding":"HTTP+JSON","pathPrefix":"/v1"}] |
    When I call the MCP tool "wso2_apip_gw_issue_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"Agent","id":"${CTX:agentName}","keyName":"${CTX:keyName}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.kind" should be "Agent"
    And the JSON response should have field "result.structuredContent.result.apiKey.apiKey"
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"Agent","id":"${CTX:agentName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:keyName}"
    When I call the MCP tool "wso2_apip_gw_revoke_api_key" on the "gateway-controller" service with arguments:
      """
      {"kind":"Agent","id":"${CTX:agentName}","keyName":"${CTX:keyName}","confirm":true}
      """
    Then the JSON response field "result.isError" should not exist
    When I call the MCP tool "wso2_apip_gw_list_api_keys" on the "gateway-controller" service with arguments:
      """
      {"kind":"Agent","id":"${CTX:agentName}"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should not contain "${CTX:keyName}"

  @GWMCP-028
  Scenario: A certificate applied through MCP is listed, survives a reload and can be deleted through MCP
    Given I generate a unique value from "mcp-tool-cert" and store it as "certName"
    When I apply the certificate fixture "ca-a" as "${CTX:certName}" through MCP with usage "upstream"
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.operation" should be "create"
    And the JSON response field "result.structuredContent.certificate.name" should be "${CTX:certName}"
    And I store the JSON response field "result.structuredContent.certificate.id" as "certId"
    When I call the MCP tool "wso2_apip_gw_manage_certificates" on the "gateway-controller" service with arguments:
      """
      {"action":"list"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:certName}"
    When I call the MCP tool "wso2_apip_gw_manage_certificates" on the "gateway-controller" service with arguments:
      """
      {"action":"reload","confirm":true}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.status" should be "success"
    When I call the MCP tool "wso2_apip_gw_manage_certificates" on the "gateway-controller" service with arguments:
      """
      {"action":"list"}
      """
    Then the response body should contain "${CTX:certName}"
    When I call the MCP tool "wso2_apip_gw_manage_certificates" on the "gateway-controller" service with arguments:
      """
      {"action":"delete","id":"${CTX:certId}","confirm":true}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.status" should be "success"
    When I call the MCP tool "wso2_apip_gw_manage_certificates" on the "gateway-controller" service with arguments:
      """
      {"action":"list"}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should not contain "${CTX:certName}"

  @GWMCP-029
  Scenario: A subscription plan and a subscription applied through MCP are readable and can be deleted through MCP
    Given I generate a unique resource name from "mcp-tool-subs" and store it as "apiName"
    And I generate a unique API context from "/mcp-tool-subs" and store it as "apiContext"
    And I generate a unique API version from "mcp-tool-subs" and store it as "apiVersion"
    And I generate a unique value from "mcp-tool-plan" and store it as "planName"
    And I generate a unique value from "mcp-tool-sub-token" and store it as "subToken"
    And I deploy API through MCP from "resources/templates/rest-api.yaml" with values:
      | apiVersion             | ${CTX:gatewaySpecVersion}         |
      | name                   | ${CTX:apiName}                    |
      | spec.displayName       | MCP-Subscriptions-API             |
      | spec.version           | ${CTX:apiVersion}                 |
      | spec.context           | ${CTX:apiContext}/$version        |
      | spec.upstream.main.url | http://testbench:3000/api/v2       |
      | spec.operations        | [{"method":"GET","path":"/{country_code}/{city}"}] |
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"SubscriptionPlan","action":"apply","spec":{"planName":"${CTX:planName}","throttleLimitCount":100,"throttleLimitUnit":"Min"}}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.planName" should be "${CTX:planName}"
    And I store the JSON response field "result.structuredContent.resource.id" as "planId"
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"Subscription","action":"apply","spec":{"apiId":"${CTX:apiName}","subscriptionPlanId":"${CTX:planId}","subscriptionToken":"${CTX:subToken}"}}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.subscriptionToken" should be "${CTX:subToken}"
    And I store the JSON response field "result.structuredContent.resource.id" as "subId"
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"Subscription","action":"get","id":"${CTX:subId}"}
      """
    Then the response status code should be 200
    And the JSON response field "result.isError" should not exist
    And the JSON response field "result.structuredContent.resource.id" should be "${CTX:subId}"
    And the JSON response field "result.structuredContent.resource.subscriptionPlanId" should be "${CTX:planId}"
    And the JSON response field "result.structuredContent.resource.subscriptionToken" should not exist
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"Subscription","action":"list","spec":{"apiId":"${CTX:apiName}"}}
      """
    Then the JSON response field "result.isError" should not exist
    And the response body should contain "${CTX:subId}"
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"Subscription","action":"delete","id":"${CTX:subId}","confirm":true}
      """
    Then the JSON response field "result.isError" should not exist
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"Subscription","action":"get","id":"${CTX:subId}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "no Subscription with id"
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"SubscriptionPlan","action":"delete","id":"${CTX:planId}","confirm":true}
      """
    Then the JSON response field "result.isError" should not exist
    When I call the MCP tool "wso2_apip_gw_manage_subscriptions" on the "gateway-controller" service with arguments:
      """
      {"type":"SubscriptionPlan","action":"get","id":"${CTX:planId}"}
      """
    Then the JSON response field "result.isError" should be "true"
    And the JSON response field "result.content[0].text" should contain "no SubscriptionPlan with id"
