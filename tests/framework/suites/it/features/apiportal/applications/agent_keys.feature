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

@APIPORTAL @apiportal-agent-keys
Feature: Developers get keys for their AI agents from a ThunderID key manager
  As a developer
  I want an AI agent key: a ThunderID agent with an OAuth client of its own
  So that my agent can get tokens, act for users when I allow it, and be rotated or removed

  # Scenarios APIPORTAL (scenarios/on-prem/APIPORTAL.yaml) at the API level. Key managers point at
  # this scenario's partition of the testbench OAuth2 service, which also answers ThunderID's agent
  # API (/agents) as ThunderID does. The portal's provisioning credential is the service's fixed
  # mock client "test-client" / "test-secret"; agents it creates are "agent-<n>" with clients
  # "agent-client-<n>". A key manager with supportsAgents and an agentRegistrationEndpoint makes agent
  # keys; one with supportsAgents whose clients are created elsewhere links agents.

  Background:
    Given I generate a unique resource name from "portal-km-agents" and store it as "kmId"
    And I generate a unique resource name from "portal-km-plain" and store it as "plainKmId"
    And a unique API Portal resource is created at "/key-managers" as "admin" with body and stored as "kmId":
      """
      {"id": "${CTX:kmId}", "displayName": "Thunder Agents", "supportsAgents": true,
       "tokenEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/oauth2/token",
       "provisioning": {"type": "thunderid",
         "registrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/register",
         "agentRegistrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/agents",
         "auth": {"method": "client_credentials", "clientId": "test-client", "clientSecret": "test-secret"}}}
      """
    And a unique API Portal resource is created at "/key-managers" as "admin" with values and stored as "plainKmId":
      | id            | ${CTX:plainKmId}                                                   |
      | displayName   | Thunder Plain                                                      |
      | tokenEndpoint | http://testbench:3011/${CTX:apiPortalRunnerPartition}/oauth2/token |
      | provisioning  | {"type":"thunderid","registrationEndpoint":"http://testbench:3011/${CTX:apiPortalRunnerPartition}/register","auth":{"method":"client_credentials","clientId":"test-client","clientSecret":"test-secret"}} |

  @APIP-067 @type:smoke
  Scenario: A developer creates an agent key, gets tokens with its secret, rotates it and deletes it
    # Only a key manager that supports AI agents, with an agent endpoint, is offered for agent keys
    When I send an authenticated API Portal "GET" request to "/key-managers/${CTX:kmId}" as "admin"
    Then the response status code should be 200
    And the JSON response field "supportsAgents" should be true
    And the JSON response field "provisioning.type" should be "thunderid"
    And the JSON response field "provisioning.agentRegistrationEndpoint" should be "http://testbench:3011/${CTX:apiPortalRunnerPartition}/agents"
    When I send an authenticated API Portal "GET" request to "/key-managers/metadata" as "developer"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:kmId}"
    And the JSON response array "list" should contain an item with "id" equal to "${CTX:plainKmId}"
    When I send an authenticated API Portal "GET" request to "/key-managers/metadata?subjectType=AGENT" as "developer"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:kmId}"
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:plainKmId}"
    And the JSON response array "list" item with "id" equal to "${CTX:kmId}" should have "keyCreation" equal to "register"
    And the response body should contain "urn:ietf:params:oauth:grant-type:token-exchange"

    # The key is a new ThunderID agent named after it, with a client_credentials client; its secret is shown once
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "keyId":
      | keyManagerId | ${CTX:kmId}                   |
      | subjectType  | AGENT                         |
      | properties   | {"client_name":"invoice-bot"} |
    Then the response status code should be 201
    And the JSON response field "subjectType" should be "AGENT"
    And the JSON response field "agentId" should be "agent-1"
    And the JSON response field "consumerKey" should be "agent-client-1"
    And the JSON response field "consumerSecret" should match pattern "^agent-secret-1-"
    And the JSON response field "name" should be "invoice-bot"
    And I store the JSON response field "consumerSecret" as "secret"
    And the API Portal key manager mock should have received 1 agent registration
    And the API Portal key manager mock agent "agent-1" should have "attributes.name" equal to '"invoice-bot"'
    And the API Portal key manager mock agent "agent-1" should have "type" equal to '"default"'
    And the API Portal key manager mock agent "agent-1" should have "ouId" equal to '"ou-system"'
    And the API Portal key manager mock agent "agent-1" should have "delegated" equal to 'false'
    And the API Portal key manager mock agent "agent-1" should have "inboundAuthConfig[0].config.grantTypes" equal to '["client_credentials"]'

    # List and read never carry the secret
    When I send an authenticated API Portal "GET" request to "/oauth2-keys" as "developer"
    Then the JSON response array "list" item with "keyId" equal to "${CTX:keyId}" should have "subjectType" equal to "AGENT"
    And the JSON response array "list" item with "keyId" equal to "${CTX:keyId}" should have "agentId" equal to "agent-1"
    And the JSON response array "list" item with "keyId" equal to "${CTX:keyId}" should have "consumerSecret" equal to ""
    When I send an authenticated API Portal "GET" request to "/oauth2-keys/${CTX:keyId}" as "developer"
    Then the response status code should be 200
    And the JSON response field "consumerSecret" should be ""
    And the JSON response field "properties.client_name" should be "invoice-bot"
    And the JSON response field "properties.grant_types" should be "[client_credentials]"
    And the response body should not contain "${CTX:secret}"

    # The secret gets a token; rotating replaces it at once, and the agent keeps its other settings
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:keyId}/generate-token" as "developer" with JSON values:
      | consumerSecret | ${CTX:secret} |
    Then the response status code should be 200
    And the response body should contain "mock-token"
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:keyId}/rotate-secret" as "developer" with JSON values:
      | reason | rotation |
    Then the response status code should be 200
    And the JSON response field "consumerSecret" should not equal "${CTX:secret}"
    And I store the JSON response field "consumerSecret" as "rotatedSecret"
    And the API Portal key manager mock agent "agent-1" should have "inboundAuthConfig[0].config.scopeClaims" equal to '{"roles":["roles"]}'
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:keyId}/generate-token" as "developer" with JSON values:
      | consumerSecret | ${CTX:secret} |
    Then the response status code should be 400
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:keyId}/generate-token" as "developer" with JSON values:
      | consumerSecret | ${CTX:rotatedSecret} |
    Then the response status code should be 200

    # An agent key's grants are updated in place; its name, the agent's name in ThunderID, stays
    When I send an authenticated API Portal "PUT" request to "/oauth2-keys/${CTX:keyId}" as "developer" with JSON values:
      | properties | {"client_name":"renamed"} |
    Then the response status code should be 400
    And the JSON response field "message" should be "An agent key's name can't be changed: it is the agent's name in the key manager."
    When I send an authenticated API Portal "PUT" request to "/oauth2-keys/${CTX:keyId}" as "developer" with JSON values:
      | properties | {"grant_types":["urn:ietf:params:oauth:grant-type:token-exchange"]} |
    Then the response status code should be 200
    And the JSON response field "actsForUsers" should be true
    And the JSON response field "consumerSecret" should be ""
    When I send an authenticated API Portal "PUT" request to "/oauth2-keys/${CTX:keyId}" as "developer" with JSON values:
      | properties | {"grant_types":["client_credentials","authorization_code","refresh_token"],"redirect_uris":["https://agent.example.com/cb"]} |
    Then the response status code should be 200
    And the JSON response field "actsForUsers" should be true
    When I send an authenticated API Portal "PUT" request to "/oauth2-keys/${CTX:keyId}" as "developer" with JSON values:
      | properties | {"grant_types":[]} |
    Then the response status code should be 200

    # Deleting the key deletes the ThunderID agent, then the key
    Then the API Portal key manager mock should hold the agent "agent-1"
    When I send an authenticated API Portal "DELETE" request to "/oauth2-keys/${CTX:keyId}" as "developer"
    Then the response status code should be 204
    And I deregister API Portal resource "${CTX:keyId}" at "/oauth2-keys" from cleanup
    And the API Portal key manager mock should not hold the agent "agent-1"
    When I send an authenticated API Portal "GET" request to "/oauth2-keys/${CTX:keyId}" as "developer"
    Then the response status code should be 404

  @APIP-067
  Scenario: An agent key acts for users with the grants chosen, and reads them back
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "keyId":
      | keyManagerId | ${CTX:kmId} |
      | subjectType  | AGENT       |
      | properties   | {"client_name":"web-bot","grant_types":["authorization_code","urn:ietf:params:oauth:grant-type:token-exchange"],"redirect_uris":["https://bot.example.com/callback"]} |
    Then the response status code should be 201
    And the JSON response field "actsForUsers" should be true
    And the API Portal key manager mock agent "agent-1" should have "delegated" equal to 'true'
    And the API Portal key manager mock agent "agent-1" should have "inboundAuthConfig[0].config.grantTypes" equal to '["client_credentials","authorization_code","urn:ietf:params:oauth:grant-type:token-exchange","refresh_token"]'
    And the API Portal key manager mock agent "agent-1" should have "inboundAuthConfig[0].config.redirectUris" equal to '["https://bot.example.com/callback"]'
    When I send an authenticated API Portal "GET" request to "/oauth2-keys/${CTX:keyId}" as "developer"
    Then the JSON response field "properties.redirect_uris" should be "[https://bot.example.com/callback]"
    And the JSON response field "properties.grant_types" should contain "urn:ietf:params:oauth:grant-type:token-exchange"
    When I send an authenticated API Portal "GET" request to "/oauth2-keys" as "developer"
    Then the JSON response array "list" item with "keyId" equal to "${CTX:keyId}" should have "actsForUsers" equal to "true"

  @APIP-067 @type:negative
  Scenario: Agent keys are refused on a key manager that does not support AI agents, for a bad or taken name and for settings they do not take
    # The positive control: the agent key manager makes a key for a good name
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "keyId":
      | keyManagerId | ${CTX:kmId}                |
      | subjectType  | AGENT                      |
      | properties   | {"client_name":"twin-bot"} |
    Then the response status code should be 201
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:plainKmId}           |
      | subjectType  | AGENT                      |
      | properties   | {"client_name":"nope-bot"} |
    Then the response status code should be 400
    And the JSON response field "message" should be "This key manager does not issue keys for AI agents."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                 |
      | subjectType  | AGENT                       |
      | properties   | {"client_name":"bad name!"} |
    Then the response status code should be 400
    And the JSON response field "message" should be "Give the agent key a name of up to 63 letters, digits, dots, underscores or dashes, starting with a letter or digit."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                |
      | subjectType  | AGENT                      |
      | properties   | {"client_name":"twin-bot"} |
    Then the response status code should be 409
    And the response body should contain "already exists in the key manager. Choose another name."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                                   |
      | subjectType  | AGENT                                         |
      | properties   | {"client_name":"x-bot","scope":["openid"]} |
    Then the response status code should be 400
    And the JSON response field "message" should be "An AI agent key does not take: scope. It takes client_name, grant_types, redirect_uris."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                                                      |
      | subjectType  | AGENT                                                            |
      | properties   | {"client_name":"y-bot","grant_types":["authorization_code"]} |
    Then the response status code should be 400
    And the JSON response field "message" should match pattern "^The authorization code grant needs at least one callback URL \(.redirect_uris.\)\.$"
    And the API Portal key manager mock should have received 1 agent registration

    # Agent support can't be turned off while a developer holds an agent key there
    When I send an authenticated API Portal "PUT" request to "/key-managers/${CTX:kmId}" as "admin" with JSON body:
      """
      {"supportsAgents": false}
      """
    Then the response status code should be 409
    And the response body should contain "must keep supporting AI agents"

    # A key manager type that cannot make agent keys refuses agent support
    Given I generate a unique resource name from "portal-km-wso2is" and store it as "isKmId"
    When I send an authenticated API Portal "POST" request to "/key-managers" as "admin" with JSON body:
      """
      {"id": "${CTX:isKmId}", "displayName": "WSO2 IS Agents", "supportsAgents": true,
       "tokenEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/oauth2/token",
       "provisioning": {"type": "wso2is",
         "registrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/register",
         "agentRegistrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/agents",
         "auth": {"method": "client_credentials", "clientId": "test-client", "clientSecret": "test-secret"}}}
      """
    Then the response status code should be 400
    And the response body should contain "not available for this key manager type"
    When I send an authenticated API Portal "GET" request to "/key-managers/${CTX:isKmId}" as "admin"
    Then the response status code should be 404

    # An agent endpoint without agent support is refused
    Given I generate a unique resource name from "portal-km-endpoint-only" and store it as "endpointOnlyKmId"
    When I send an authenticated API Portal "POST" request to "/key-managers" as "admin" with JSON values:
      | id            | ${CTX:endpointOnlyKmId}                                            |
      | displayName   | Endpoint Only                                                      |
      | tokenEndpoint | http://testbench:3011/${CTX:apiPortalRunnerPartition}/oauth2/token |
      | provisioning  | {"type":"thunderid","registrationEndpoint":"http://testbench:3011/${CTX:apiPortalRunnerPartition}/register","agentRegistrationEndpoint":"http://testbench:3011/${CTX:apiPortalRunnerPartition}/agents","auth":{"method":"client_credentials","clientId":"test-client","clientSecret":"test-secret"}} |
    Then the response status code should be 400
    And the response body should contain "used only when supportsAgents is on"
    When I send an authenticated API Portal "GET" request to "/key-managers/${CTX:endpointOnlyKmId}" as "admin"
    Then the response status code should be 404

  @APIP-067
  Scenario: An administrator limits the grants agent keys take, and turns agent support off and on
    # Token exchange is offered to agents until the administrator's list leaves it out. The update leaves
    # the agent endpoint out, so the stored one is kept
    When I send an authenticated API Portal "PUT" request to "/key-managers/${CTX:kmId}" as "admin" with JSON body:
      """
      {"provisioning": {"type": "thunderid",
         "registrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/register",
         "supportedGrantTypes": ["client_credentials", "authorization_code"],
         "auth": {"method": "client_credentials", "clientId": "test-client"}}}
      """
    Then the response status code should be 200
    And the JSON response field "supportsAgents" should be true
    And the JSON response field "provisioning.agentRegistrationEndpoint" should be "http://testbench:3011/${CTX:apiPortalRunnerPartition}/agents"
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                                                                                   |
      | subjectType  | AGENT                                                                                         |
      | properties   | {"client_name":"tx-bot","grant_types":["urn:ietf:params:oauth:grant-type:token-exchange"]} |
    Then the response status code should be 400
    And the API Portal key manager mock should have received 0 agent registrations

    # Refresh tokens come with authorization code only when the list names them
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "codeKeyId":
      | keyManagerId | ${CTX:kmId} |
      | subjectType  | AGENT       |
      | properties   | {"client_name":"code-bot","grant_types":["authorization_code"],"redirect_uris":["https://bot.example.com/callback"]} |
    Then the response status code should be 201
    And the API Portal key manager mock agent "agent-1" should have "inboundAuthConfig[0].config.grantTypes" equal to '["client_credentials","authorization_code"]'
    When I send an authenticated API Portal "DELETE" request to "/oauth2-keys/${CTX:codeKeyId}" as "developer"
    Then the response status code should be 204
    And I deregister API Portal resource "${CTX:codeKeyId}" at "/oauth2-keys" from cleanup

    # Named in the list, agents can use it; application keys are never offered it
    When I send an authenticated API Portal "PUT" request to "/key-managers/${CTX:kmId}" as "admin" with JSON body:
      """
      {"provisioning": {"type": "thunderid",
         "registrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/register",
         "supportedGrantTypes": ["client_credentials", "urn:ietf:params:oauth:grant-type:token-exchange"],
         "auth": {"method": "client_credentials", "clientId": "test-client"}}}
      """
    Then the response status code should be 200
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "keyId":
      | keyManagerId | ${CTX:kmId}                                                                                   |
      | subjectType  | AGENT                                                                                         |
      | properties   | {"client_name":"tx-bot","grant_types":["urn:ietf:params:oauth:grant-type:token-exchange"]} |
    Then the response status code should be 201
    And the JSON response field "actsForUsers" should be true
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                                                                                   |
      | properties   | {"client_name":"tx-app","grant_types":["urn:ietf:params:oauth:grant-type:token-exchange"]} |
    Then the response status code should be 400

    # With no agent keys left, agent support goes off, with its endpoint and its grant, and comes back
    When I send an authenticated API Portal "DELETE" request to "/oauth2-keys/${CTX:keyId}" as "developer"
    Then the response status code should be 204
    And I deregister API Portal resource "${CTX:keyId}" at "/oauth2-keys" from cleanup
    When I send an authenticated API Portal "PUT" request to "/key-managers/${CTX:kmId}" as "admin" with JSON body:
      """
      {"supportsAgents": false}
      """
    Then the response status code should be 200
    And the JSON response field "supportsAgents" should be false
    And the JSON response field "provisioning.agentRegistrationEndpoint" should not exist
    And the JSON response field "provisioning.supportedGrantTypes" should be "[client_credentials]"
    When I send an authenticated API Portal "GET" request to "/key-managers/metadata?subjectType=AGENT" as "developer"
    Then the JSON response array "list" should not contain an item with "id" equal to "${CTX:kmId}"
    When I send an authenticated API Portal "PUT" request to "/key-managers/${CTX:kmId}" as "admin" with JSON body:
      """
      {"supportsAgents": true,
       "provisioning": {"type": "thunderid",
         "registrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/register",
         "agentRegistrationEndpoint": "http://testbench:3011/${CTX:apiPortalRunnerPartition}/agents",
         "auth": {"method": "client_credentials", "clientId": "test-client"}}}
      """
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/key-managers/metadata?subjectType=AGENT" as "developer"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:kmId}"

  @APIP-067
  Scenario: An agent made outside the portal is linked by its client ID, gets tokens, and is only unlinked
    Given an agent named "outside-bot" is registered directly in the API Portal key manager mock and stored as "outside"
    And I generate a unique resource name from "portal-km-imports" and store it as "importKmId"
    And a unique API Portal resource is created at "/key-managers" as "admin" with values and stored as "importKmId":
      | id            | ${CTX:importKmId}                                                  |
      | displayName   | Thunder Imports                                                    |
      | tokenEndpoint | http://testbench:3011/${CTX:apiPortalRunnerPartition}/oauth2/token |
    # Without agent support: not offered for agents, and linking on it is refused
    When I send an authenticated API Portal "GET" request to "/key-managers/metadata?subjectType=AGENT" as "developer"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:kmId}"
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:importKmId}"
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:importKmId}                     |
      | subjectType  | AGENT                                 |
      | properties   | {"client_name":"switched-off","consumerKey":"${CTX:outsideClientId}"} |
    Then the response status code should be 400
    And the JSON response field "message" should be "This key manager does not support AI agents."
    When I send an authenticated API Portal "PUT" request to "/key-managers/${CTX:importKmId}" as "admin" with JSON body:
      """
      {"supportsAgents": true}
      """
    Then the response status code should be 200
    And the JSON response field "supportsAgents" should be true
    When I send an authenticated API Portal "GET" request to "/key-managers/metadata?subjectType=AGENT" as "developer"
    Then the JSON response array "list" item with "id" equal to "${CTX:importKmId}" should have "keyCreation" equal to "provide"

    # Linking takes what an application import takes: no consumer key on the key manager that creates agents,
    # no secret, and a consumer key
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:kmId}                                                       |
      | subjectType  | AGENT                                                             |
      | properties   | {"client_name":"on-creator","consumerKey":"${CTX:outsideClientId}"} |
    Then the response status code should be 400
    And the JSON response field "message" should be "An AI agent key does not take: consumerKey. It takes client_name, grant_types, redirect_uris."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:importKmId}                                                                                      |
      | subjectType  | AGENT                                                                                                  |
      | properties   | {"client_name":"old-shape","consumerKey":"${CTX:outsideClientId}","clientSecret":"${CTX:outsideClientSecret}"} |
    Then the response status code should be 400
    And the JSON response field "message" should be "This key manager does not accept the property: clientSecret."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:importKmId}         |
      | subjectType  | AGENT                     |
      | properties   | {"client_name":"no-key"}  |
    Then the response status code should be 400
    And the JSON response field "message" should be "Missing required property: consumerKey."

    # Linking by client ID sends nothing upstream, and the agent's own secret gets a token
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "keyId":
      | keyManagerId | ${CTX:importKmId}                     |
      | subjectType  | AGENT                                 |
      | properties   | {"client_name":"outside-bot","consumerKey":"${CTX:outsideClientId}"} |
    Then the response status code should be 201
    And the JSON response field "linked" should be true
    And the JSON response field "agentId" should not exist
    And the JSON response field "consumerSecret" should be ""
    And the API Portal key manager mock should have received 1 agent registration
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:keyId}/generate-token" as "developer" with JSON values:
      | consumerSecret | ${CTX:outsideClientSecret} |
    Then the response status code should be 200
    When I send an authenticated API Portal "POST" request to "/oauth2-keys" as "developer" with JSON values:
      | keyManagerId | ${CTX:importKmId}                     |
      | subjectType  | AGENT                                 |
      | properties   | {"client_name":"again","consumerKey":"${CTX:outsideClientId}"} |
    Then the response status code should be 409
    And the JSON response field "message" should be "You have already linked this agent."

    # A linked agent is not updated or rotated, and deleting the key only unlinks it
    When I send an authenticated API Portal "PUT" request to "/oauth2-keys/${CTX:keyId}" as "developer" with JSON values:
      | properties | {"grant_types":[]} |
    Then the response status code should be 409
    And the JSON response field "message" should be "This agent was linked, not created by the portal: change it where it is managed."
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:keyId}/rotate-secret" as "developer" with JSON values:
      | reason | rotation |
    Then the response status code should be 409
    And the JSON response field "message" should be "This agent was linked, not created by the portal: rotate its secret where it is managed."
    When I send an authenticated API Portal "DELETE" request to "/oauth2-keys/${CTX:keyId}" as "developer"
    Then the response status code should be 204
    And I deregister API Portal resource "${CTX:keyId}" at "/oauth2-keys" from cleanup
    And the API Portal key manager mock should hold the agent "${CTX:outsideAgentId}"

  @APIP-067 @type:negative
  Scenario: Only agent keys have their secret rotated
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "agentKeyId":
      | keyManagerId | ${CTX:kmId}                  |
      | subjectType  | AGENT                        |
      | properties   | {"client_name":"rotate-bot"} |
    Then the response status code should be 201
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:agentKeyId}/rotate-secret" as "developer" with JSON values:
      | reason | rotation |
    Then the response status code should be 200
    Given I generate a unique resource name from "portal-km-app-imports" and store it as "appKmId"
    And a unique API Portal resource is created at "/key-managers" as "admin" with values and stored as "appKmId":
      | id            | ${CTX:appKmId}                                                     |
      | displayName   | Application Imports                                                |
      | tokenEndpoint | http://testbench:3011/${CTX:apiPortalRunnerPartition}/oauth2/token |
    When a unique API Portal resource is created at "/oauth2-keys" as "developer" with values and stored as "appKeyId":
      | keyManagerId | ${CTX:appKmId}                                           |
      | properties   | {"client_name":"Imported client","consumerKey":"test-client"} |
    Then the response status code should be 201
    And the JSON response field "subjectType" should be "APPLICATION"
    When I send an authenticated API Portal "POST" request to "/oauth2-keys/${CTX:appKeyId}/rotate-secret" as "developer" with JSON values:
      | reason | rotation |
    Then the response status code should be 409
    And the JSON response field "message" should be "Only an AI agent key can have its secret rotated here."
