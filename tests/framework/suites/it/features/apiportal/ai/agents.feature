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

@APIPORTAL @apiportal-agents
Feature: Agents are managed through the API Portal's /agents API
  As an API publisher
  I want to add agents (kind: Agent) with their definition files, in any intake form
  So that developers find each agent and how to use it, and nothing else is mistaken for one

  # Agents come from resources/templates/api-portal-agent.yaml and are sent to /agents as a
  # metadata.json file (JSON form), an agent.yaml file (YAML form) or a ZIP. Flat JSON form sends
  # JSON text in the metadata field, as for MCP servers. Definition files are given as "field=fixture":
  # a2aDefinition (Agent Card), restDefinition (OpenAPI), eventDefinition (AsyncAPI) and
  # localDefinition (run-it-yourself Markdown). A ZIP holds them at its root under fixed names.
  # The block's overlay (api-portal-agents.toml) enables agents.

  @APIP-056 @type:smoke
  Scenario Outline: A publisher adds a <shape> agent from <form>, and it reads back with its ways of use
    Given I generate a unique resource name from "portal-agent" and store it as "agentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in <form> form with files "<files>" with values:
      | name                   | ${CTX:agentId}       |
      | spec.displayName       | Agent ${CTX:agentId} |
      | spec.version           | v1.0                 |
      | types                  | <types>              |
      | spec.subscriptionPlans | <plans>              |
      | spec.skills            | <skills>             |
      | spec.interfaces        | <interfaces>         |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response field "id" should be "${CTX:agentId}"
    And the JSON response field "name" should be "Agent ${CTX:agentId}"
    And the JSON response field "type" should be "Agent"
    And the JSON response field "agent.types" should be "<typesText>"
    And the JSON response field "<firstInterface>" should be "<firstInterfaceType>"
    And the JSON response field "<middleInterface>" should be "<middleInterfaceType>"
    And the JSON response field "<lastInterface>" should be "<lastInterfaceType>"
    And the JSON response field "<noInterface>" should not exist

    Examples:
      | shape    | form | types                   | typesText         | plans    | skills                                                                 | interfaces                                                                                                                                                                                                            | files                                                                                             | firstInterface           | firstInterfaceType | middleInterface          | middleInterfaceType | lastInterface            | lastInterfaceType | noInterface         |
      | A2A      | JSON | ["API"]                 | [API]             | ["Gold"] | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]                                                                                                                               | a2aDefinition=card                                                                                | agent.interfaces[0].type | A2A                | agent.interfaces[0].type | A2A                 | agent.interfaces[0].type | A2A               | agent.interfaces[1] |
      | A2A      | YAML | ["API"]                 | [API]             | ["Gold"] | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]                                                                                                                               | a2aDefinition=card                                                                                | agent.interfaces[0].type | A2A                | agent.interfaces[0].type | A2A                 | agent.interfaces[0].type | A2A               | agent.interfaces[1] |
      | A2A      | ZIP  | ["API"]                 | [API]             | ["Gold"] | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]                                                                                                                               | a2aDefinition=card                                                                                | agent.interfaces[0].type | A2A                | agent.interfaces[0].type | A2A                 | agent.interfaces[0].type | A2A               | agent.interfaces[1] |
      | A2A 0.3  | JSON | ["API"]                 | [API]             | null     | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]                                                                                                                               | a2aDefinition=card 0.3                                                                            | agent.interfaces[0].type | A2A                | agent.interfaces[0].type | A2A                 | agent.interfaces[0].type | A2A               | agent.interfaces[1] |
      | A2A 0.3  | YAML | ["API"]                 | [API]             | null     | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]                                                                                                                               | a2aDefinition=card 0.3                                                                            | agent.interfaces[0].type | A2A                | agent.interfaces[0].type | A2A                 | agent.interfaces[0].type | A2A               | agent.interfaces[1] |
      | A2A 0.3  | ZIP  | ["API"]                 | [API]             | null     | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]                                                                                                                               | a2aDefinition=card 0.3                                                                            | agent.interfaces[0].type | A2A                | agent.interfaces[0].type | A2A                 | agent.interfaces[0].type | A2A               | agent.interfaces[1] |
      | REST     | JSON | ["API"]                 | [API]             | ["Gold"] | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"}] | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}]                                                                                                   | restDefinition=openapi responses                                                                  | agent.interfaces[0].type | REST               | agent.interfaces[0].type | REST                | agent.interfaces[0].type | REST              | agent.interfaces[1] |
      | REST     | YAML | ["API"]                 | [API]             | ["Gold"] | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"}] | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}]                                                                                                   | restDefinition=openapi responses                                                                  | agent.interfaces[0].type | REST               | agent.interfaces[0].type | REST                | agent.interfaces[0].type | REST              | agent.interfaces[1] |
      | REST     | ZIP  | ["API"]                 | [API]             | ["Gold"] | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"}] | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}]                                                                                                   | restDefinition=openapi responses                                                                  | agent.interfaces[0].type | REST               | agent.interfaces[0].type | REST                | agent.interfaces[0].type | REST              | agent.interfaces[1] |
      | EVENT    | JSON | ["EVENT"]               | [EVENT]           | null     | null                                                                   | [{"type":"EVENT"}]                                                                                                                                                                                                    | eventDefinition=asyncapi                                                                          | agent.interfaces[0].type | EVENT              | agent.interfaces[0].type | EVENT               | agent.interfaces[0].type | EVENT             | agent.interfaces[1] |
      | EVENT    | YAML | ["EVENT"]               | [EVENT]           | null     | null                                                                   | [{"type":"EVENT"}]                                                                                                                                                                                                    | eventDefinition=asyncapi                                                                          | agent.interfaces[0].type | EVENT              | agent.interfaces[0].type | EVENT               | agent.interfaces[0].type | EVENT             | agent.interfaces[1] |
      | EVENT    | ZIP  | ["EVENT"]               | [EVENT]           | null     | null                                                                   | [{"type":"EVENT"}]                                                                                                                                                                                                    | eventDefinition=asyncapi                                                                          | agent.interfaces[0].type | EVENT              | agent.interfaces[0].type | EVENT               | agent.interfaces[0].type | EVENT             | agent.interfaces[1] |
      | multiple | JSON | ["API","EVENT","LOCAL"] | [API EVENT LOCAL] | ["Gold"] | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}},{"type":"REST","protocol":"OPENAI_CHAT","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}},{"type":"EVENT"}] | a2aDefinition=card, restDefinition=openapi, eventDefinition=asyncapi, localDefinition=run locally | agent.interfaces[0].type | A2A                | agent.interfaces[1].type | REST                | agent.interfaces[2].type | EVENT             | agent.interfaces[3] |
      | multiple | YAML | ["API","EVENT","LOCAL"] | [API EVENT LOCAL] | ["Gold"] | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}},{"type":"REST","protocol":"OPENAI_CHAT","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}},{"type":"EVENT"}] | a2aDefinition=card, restDefinition=openapi, eventDefinition=asyncapi, localDefinition=run locally | agent.interfaces[0].type | A2A                | agent.interfaces[1].type | REST                | agent.interfaces[2].type | EVENT             | agent.interfaces[3] |
      | multiple | ZIP  | ["API","EVENT","LOCAL"] | [API EVENT LOCAL] | ["Gold"] | null                                                                   | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}},{"type":"REST","protocol":"OPENAI_CHAT","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}},{"type":"EVENT"}] | a2aDefinition=card, restDefinition=openapi, eventDefinition=asyncapi, localDefinition=run locally | agent.interfaces[0].type | A2A                | agent.interfaces[1].type | REST                | agent.interfaces[2].type | EVENT             | agent.interfaces[3] |
      | LOCAL    | JSON | ["LOCAL"]               | [LOCAL]           | null     | null                                                                   | null                                                                                                                                                                                                                  | localDefinition=run locally                                                                       | agent.types[0]           | LOCAL              | agent.types[0]           | LOCAL               | agent.types[0]           | LOCAL             | agent.interfaces    |
      | LOCAL    | YAML | ["LOCAL"]               | [LOCAL]           | null     | null                                                                   | null                                                                                                                                                                                                                  | localDefinition=run locally                                                                       | agent.types[0]           | LOCAL              | agent.types[0]           | LOCAL               | agent.types[0]           | LOCAL             | agent.interfaces    |
      | LOCAL    | ZIP  | ["LOCAL"]               | [LOCAL]           | null     | null                                                                   | null                                                                                                                                                                                                                  | localDefinition=run locally                                                                       | agent.types[0]           | LOCAL              | agent.types[0]           | LOCAL               | agent.types[0]           | LOCAL             | agent.interfaces    |

  @APIP-057
  Scenario: An agent's definition files are stored byte for byte, follow every update, and go with the agent
    # Each definition is read back through /assets by type, exactly as uploaded
    Given I generate a unique resource name from "portal-agent-files" and store it as "agentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "a2aDefinition=card, restDefinition=openapi, eventDefinition=asyncapi, localDefinition=run locally" with values:
      | name                   | ${CTX:agentId}          |
      | spec.displayName       | Agent ${CTX:agentId}    |
      | spec.version           | v1.0                    |
      | types                  | ["API","EVENT","LOCAL"] |
      | spec.subscriptionPlans | ["Gold"]                |
      | spec.interfaces        | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}},{"type":"REST","protocol":"OPENAI_CHAT","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}},{"type":"EVENT"}] |
    Then the response status code should be 201
    And the JSON response field "id" should be "${CTX:agentId}"
    And the JSON response field "type" should be "Agent"
    And the JSON response field "agent.types" should be "[API EVENT LOCAL]"
    And the JSON response field "agent.interfaces[0].type" should be "A2A"
    And the JSON response field "agent.interfaces[1].type" should be "REST"
    And the JSON response field "agent.interfaces[2].type" should be "EVENT"
    And the JSON response field "endPoints.productionURL" should be "https://agents.example.invalid/invoice"
    And the JSON response field "agent.fromCard" should not exist
    And the JSON response field "agent.cardSkills" should not exist
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_CARD" as "publisher"
    Then the response status code should be 200
    And the response header "Content-Type" should contain "application/json"
    And the response header "X-Content-Type-Options" should be "nosniff"
    And the response body should equal the API Portal agent file "card"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=API_DEFINITION" as "publisher"
    Then the response status code should be 200
    And the response header "Content-Type" should contain "yaml"
    And the response body should equal the API Portal agent file "openapi"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_EVENT_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "asyncapi"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response status code should be 200
    And the response header "Content-Type" should contain "text/markdown"
    And the response header "X-Content-Type-Options" should be "nosniff"
    And the response body should equal the API Portal agent file "run locally"

    # A ZIP stores the same files from its fixed names
    Given I generate a unique resource name from "portal-agent-zip" and store it as "zipAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in ZIP form with files "a2aDefinition=card, localDefinition=run locally" with values:
      | name             | ${CTX:zipAgentId}       |
      | spec.displayName | Agent ${CTX:zipAgentId} |
      | spec.version     | v1.0                    |
      | types            | ["API","LOCAL"]         |
      | spec.interfaces  | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:zipAgentId}/assets?type=AGENT_CARD" as "publisher"
    Then the response body should equal the API Portal agent file "card"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:zipAgentId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "run locally"

    # Replacing only the OpenAPI keeps every other stored file
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "restDefinition=openapi v2" with values:
      | name                   | ${CTX:agentId}          |
      | spec.displayName       | Agent ${CTX:agentId}    |
      | spec.version           | v1.0                    |
      | spec.description       | Changed.                |
      | types                  | ["API","EVENT","LOCAL"] |
      | spec.subscriptionPlans | ["Gold"]                |
      | spec.interfaces        | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}},{"type":"REST","protocol":"OPENAI_CHAT","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}},{"type":"EVENT"}] |
    Then the response status code should be 200
    And the JSON response field "description" should be "Changed."
    And the JSON response field "agent.interfaces[1].type" should be "REST"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=API_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "openapi v2"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_CARD" as "publisher"
    Then the response body should equal the API Portal agent file "card"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_EVENT_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "asyncapi"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "run locally"

    # Replacing the agent's content keeps its definition files and interfaces
    When I PUT API Portal content "guide" for agent "${CTX:agentId}" as "publisher"
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_CARD" as "publisher"
    Then the response body should equal the API Portal agent file "card"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=API_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "openapi v2"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_EVENT_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "asyncapi"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "run locally"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "agent.interfaces[0].type" should be "A2A"
    And the JSON response field "agent.interfaces[1].type" should be "REST"
    And the JSON response field "agent.interfaces[2].type" should be "EVENT"

    # Removing the REST interface or the LOCAL type removes its file
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with values:
      | name                   | ${CTX:agentId}       |
      | spec.displayName       | Agent ${CTX:agentId} |
      | spec.version           | v1.0                 |
      | types                  | ["API","EVENT"]      |
      | spec.subscriptionPlans | ["Gold"]             |
      | spec.interfaces        | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}},{"type":"EVENT"}] |
    Then the response status code should be 200
    And the JSON response field "agent.types" should be "[API EVENT]"
    And the JSON response field "agent.interfaces[0].type" should be "A2A"
    And the JSON response field "agent.interfaces[1].type" should be "EVENT"
    And the JSON response field "agent.interfaces[2]" should not exist
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=API_DEFINITION" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_CARD" as "publisher"
    Then the response body should equal the API Portal agent file "card"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_EVENT_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "asyncapi"

    # Deleting the agent removes it and its files
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And I deregister API Portal resource "${CTX:agentId}" at "/agents" from cleanup
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher" until status 404
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_CARD" as "publisher"
    Then the response status code should be 404

  @APIP-058
  Scenario: An agent's YAML document and its GET response can each be sent back unchanged, and the card fills in what the document leaves out
    # The YAML document is sent again unchanged, and the agent is unchanged
    Given I generate a unique resource name from "portal-agent-trip" and store it as "agentId"
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "restDefinition=openapi responses" with values:
      | name                   | ${CTX:agentId}                                                        |
      | spec.displayName       | Agent ${CTX:agentId}                                                  |
      | spec.version           | v1.0                                                                  |
      | types                  | ["API"]                                                               |
      | spec.subscriptionPlans | ["Gold"]                                                              |
      | spec.skills            | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"}] |
      | spec.models            | [{"provider":"Anthropic","name":"claude-sonnet-4-5"}]                 |
      | spec.agentId           | 2f9c4e1a-7b3d-4c8e-9a61-5d2b0e8f4c17                                  |
      | spec.tags              | ["agents-it"]                                                         |
      | spec.interfaces        | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    And the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "type" should be "Agent"
    And the JSON response field "agent.agentId" should be "2f9c4e1a-7b3d-4c8e-9a61-5d2b0e8f4c17"
    And the JSON response field "agent.skills[0].id" should be "draft"
    And the JSON response field "agent.models[0].name" should be "claude-sonnet-4-5"
    And the JSON response field "subscriptionPlans[0].id" should be "Gold"
    And the JSON response field "agent.skillIds" should not exist
    And I store the JSON response field "agent" as "agent"
    And I store the JSON response field "name" as "agentName"
    And I store the JSON response field "version" as "agentVersion"
    And the JSON response field "tags[0]" should be "agents-it"
    And I store the JSON response field "tags" as "agentTags"
    And I store the JSON response field "subscriptionPlans" as "agentPlans"
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with values:
      | name                   | ${CTX:agentId}                                                        |
      | spec.displayName       | Agent ${CTX:agentId}                                                  |
      | spec.version           | v1.0                                                                  |
      | types                  | ["API"]                                                               |
      | spec.subscriptionPlans | ["Gold"]                                                              |
      | spec.skills            | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"}] |
      | spec.models            | [{"provider":"Anthropic","name":"claude-sonnet-4-5"}]                 |
      | spec.agentId           | 2f9c4e1a-7b3d-4c8e-9a61-5d2b0e8f4c17                                  |
      | spec.tags              | ["agents-it"]                                                         |
      | spec.interfaces        | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "agent" should equal stored "agent"
    And the JSON response field "subscriptionPlans" should equal stored "agentPlans"

    # The GET response is sent back as flat JSON metadata, and the agent is unchanged
    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "publisher"
    Then the response status code should be 200
    And the JSON response field "agent" should equal stored "agent"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "agent" should equal stored "agent"
    And the JSON response field "name" should equal stored "agentName"
    And the JSON response field "version" should equal stored "agentVersion"
    And the JSON response field "tags" should equal stored "agentTags"
    And the JSON response field "subscriptionPlans" should equal stored "agentPlans"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=API_DEFINITION" as "publisher"
    Then the response body should equal the API Portal agent file "openapi responses"

    # A new skill is added after the one already there
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with values:
      | name                   | ${CTX:agentId}       |
      | spec.displayName       | Agent ${CTX:agentId} |
      | spec.version           | v1.0                 |
      | types                  | ["API"]              |
      | spec.subscriptionPlans | ["Gold"]             |
      | spec.skills            | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"},{"id":"summarise","name":"Summarise","description":"Summarises a thread"}] |
      | spec.interfaces        | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "agent.skills[0].id" should be "draft"
    And the JSON response field "agent.skills[1].id" should be "summarise"
    And the JSON response field "agent.skillIds" should not exist

    # A PUT whose metadata.name names another agent is refused
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with values:
      | name             | ${CTX:agentId}-other |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    Then the response status code should be 400
    And the response body should contain "Field 'metadata.name' must match the agent being updated."

    # displayName, version and description come from the card when the document leaves them out
    Given I generate a unique resource name from "portal-agent-card" and store it as "cardAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "a2aDefinition=card" with values:
      | name            | ${CTX:cardAgentId} |
      | types           | ["API"]            |
      | spec.interfaces | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:cardAgentId}" as "publisher"
    Then the JSON response field "name" should be "Invoice Triage Agent"
    And the JSON response field "version" should be "1.2.0"
    And the JSON response field "description" should be "Reads invoices and flags anything wrong."
    And the JSON response field "agent.provider.organization" should be "Acme Finance"

    # The description is optional, with or without an Agent Card
    Given I generate a unique resource name from "portal-agent-nodesc" and store it as "noDescAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:noDescAgentId}       |
      | spec.displayName | Agent ${CTX:noDescAgentId} |
      | spec.version     | v1.0                       |
      | types            | ["API"]                    |
      | spec.interfaces  | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:noDescAgentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response field "name" should be "Agent ${CTX:noDescAgentId}"
    And the JSON response field "description" should be null

    # The reference id comes only from spec.referenceId, and an unknown protocol label is accepted
    Given I generate a unique resource name from "portal-agent-ref" and store it as "refAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:refAgentId}       |
      | spec.displayName | Agent ${CTX:refAgentId} |
      | spec.version     | v1.0                    |
      | types            | ["LOCAL"]               |
      | spec.referenceId | proxy-${CTX:refAgentId} |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:refAgentId}" as "publisher"
    Then the JSON response field "refId" should be "proxy-${CTX:refAgentId}"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "refId" should be null
    Given I generate a unique resource name from "portal-agent-proto" and store it as "protoAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:protoAgentId}       |
      | spec.displayName | Agent ${CTX:protoAgentId} |
      | spec.version     | v1.0                      |
      | types            | ["API"]                   |
      | spec.interfaces  | [{"type":"REST","protocol":"MY_HOMEGROWN_PROTOCOL","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 201

  @APIP-059
  Scenario: Agents are listed in the MCP server shape with their agent fields, filtered by way of use and protocol
    Given I generate a unique resource name from "portal-agent-list-rest" and store it as "restId"
    And I generate a unique resource name from "portal-agent-list-local" and store it as "localId"
    And I generate a unique resource name from "portal-agent-list-a2a" and store it as "a2aId"
    And I generate a unique resource name from "portal-agent-list-chat" and store it as "chatId"
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:restId}       |
      | spec.displayName | Agent ${CTX:restId} |
      | spec.version     | v1.0                |
      | types            | ["API"]             |
      | spec.skills      | [{"id":"draft","name":"Draft a reply","description":"Writes a reply"}] |
      | spec.interfaces  | [{"type":"REST","protocol":"OPENAI_RESPONSES","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    And the response status code should be 201
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi" with values:
      | name             | ${CTX:chatId}       |
      | spec.displayName | Agent ${CTX:chatId} |
      | spec.version     | v1.0                |
      | types            | ["API"]             |
      | spec.interfaces  | [{"type":"REST","protocol":"OPENAI_CHAT","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    And the response status code should be 201
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:localId}       |
      | spec.displayName | Agent ${CTX:localId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    And the response status code should be 201
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "a2aDefinition=card 0.3" with values:
      | name             | ${CTX:a2aId}       |
      | spec.displayName | Agent ${CTX:a2aId} |
      | spec.version     | v1.0               |
      | types            | ["API"]            |
      | spec.interfaces  | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    And the response status code should be 201

    When I send an authenticated API Portal "GET" request to "/agents?limit=100" as "publisher"
    Then the response status code should be 200
    And the JSON response array "list" item with "id" equal to "${CTX:restId}" should have "type" equal to "Agent"
    And the JSON response array "list" item with "id" equal to "${CTX:restId}" should have "name" equal to "Agent ${CTX:restId}"
    And the JSON response array "list" item with "id" equal to "${CTX:restId}" should have "agent.interfaces[0].type" equal to "REST"
    And the JSON response array "list" item with "id" equal to "${CTX:restId}" should have "agent.interfaces[0].protocol" equal to "OPENAI_RESPONSES"
    And the JSON response array "list" item with "id" equal to "${CTX:restId}" should have "agent.skills[0].id" equal to "draft"
    And the JSON response array "list" item with "id" equal to "${CTX:restId}" should not have field "agent.skillIds"
    And the JSON response array "list" item with "id" equal to "${CTX:a2aId}" should not have field "agent.cardSkills"
    When I send an authenticated API Portal "GET" request to "/agents?type=LOCAL&limit=100" as "publisher"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:localId}"
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:restId}"
    When I send an authenticated API Portal "GET" request to "/agents?type=A2A&limit=100" as "publisher"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:a2aId}"
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:restId}"
    When I send an authenticated API Portal "GET" request to "/agents?type=REST&limit=100" as "publisher"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:restId}"
    And the JSON response array "list" should contain an item with "id" equal to "${CTX:chatId}"
    When I send an authenticated API Portal "GET" request to "/agents?protocol=openai_responses&limit=100" as "publisher"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:restId}"
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:chatId}"
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:localId}"

  @APIP-060
  Scenario: Documents named in docsToRemove are removed when an agent is updated
    Given I generate a unique resource name from "portal-agent-docs" and store it as "agentId"
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in ZIP form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    And the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=DOC_Other&fileName=overview.md" as "publisher"
    Then the response status code should be 200

    # A value that is not a JSON list is refused, and the document stays
    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "publisher" with form field "docsToRemove" set to 'overview.md'
    Then the response status code should be 400
    And the response body should contain "Field 'docsToRemove' must be a JSON list of document file names or { fileName, type } entries."
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=DOC_Other&fileName=overview.md" as "publisher"
    Then the response status code should be 200

    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "publisher" with form field "docsToRemove" set to '["overview.md"]'
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=DOC_Other&fileName=overview.md" as "publisher"
    Then the response status code should be 404

  @APIP-061 @type:negative
  Scenario: Invalid agent documents are refused with every problem named, and store nothing
    # An unknown field is named, never its value, and nothing is stored
    Given I generate a unique resource name from "portal-agent-bad" and store it as "agentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}                         |
      | spec.displayName | Agent ${CTX:agentId}                   |
      | spec.version     | v1.0                                   |
      | types            | ["LOCAL"]                              |
      | spec.colour      | https://leak-marker.example.invalid    |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.colour' is not allowed. Remove it."
    And the response body should not contain "leak-marker"
    And the response body should not contain "stack"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 404

    # Every problem is listed at once
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | types            | ["API"]              |
      | spec.colour      | blue                 |
      | spec.interfaces  | [{"type":"REST","protocolBinding":"JSONRPC","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.colour' is not allowed. Remove it."
    And the response body should contain "Field 'spec.version' is required."
    And the response body should contain "Field 'spec.interfaces[0].protocolBinding' is not allowed. Remove it."

    # Another apiVersion, a missing types and plans without API are refused
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}                      |
      | apiVersion       | api-portal.api-platform.wso2.com/v1 |
      | spec.displayName | Agent ${CTX:agentId}                |
      | spec.version     | v1.0                                |
      | types            | ["LOCAL"]                           |
    Then the response status code should be 400
    And the response body should contain "Field 'apiVersion' is invalid."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | null                 |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.types' is required."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API","LOCAL"]      |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.types' includes API, so an A2A or REST interface is required. Add one to spec.interfaces, or remove API."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name                   | ${CTX:agentId}       |
      | spec.displayName       | Agent ${CTX:agentId} |
      | spec.version           | v1.0                 |
      | types                  | ["LOCAL"]            |
      | spec.subscriptionPlans | ["Gold"]             |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.subscriptionPlans' is allowed only when spec.types includes API. Remove the plans, or add API and an interface."

    # Skills beside a card, and transports, auth or operations in the document are refused
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "a2aDefinition=card" with values:
      | name             | ${CTX:agentId}                             |
      | spec.displayName | Agent ${CTX:agentId}                       |
      | spec.version     | v1.0                                       |
      | types            | ["API"]                                    |
      | spec.skills      | [{"id":"x","name":"x","description":"x"}] |
      | spec.interfaces  | [{"type":"A2A","protocolVersion":"1.0","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.skills' cannot be used when an agent card is provided. Remove it; the card supplies it."
    And the response body should contain "Field 'spec.interfaces[0].protocolVersion' is not allowed. Remove it."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","protocol":"OPENAI_RESPONSES","resources":[{"method":"GET","path":"/x"}],"endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.interfaces[0].resources' is not allowed. Remove it."

    # One interface per type, no file without its interface, and no definition field in the document
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}},{"type":"REST","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.interfaces[1].type' must be unique: an agent has at most one REST interface."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "restDefinition=openapi responses, a2aDefinition=card" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'a2aDefinition' was uploaded, but spec.interfaces has no A2A interface. Add one, or don't upload the file."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "a2aDefinition=card" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"A2A","definition":"agent-card.json","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.interfaces[0].definition' is not allowed. Remove it."

    # The API's definition field is refused with the fields to use, instead of dropping the file
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "definition=card" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'definition' is not allowed. Send the Agent Card as 'a2aDefinition', the OpenAPI as 'restDefinition', the AsyncAPI as 'eventDefinition' and the run-it-yourself Markdown as 'localDefinition'."
    And the response body should contain "Field 'a2aDefinition' is required with an A2A interface. Upload its Agent Card."

    # A file whose content does not fit its field is refused
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form with files "restDefinition=asyncapi" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","protocol":"AGENT_PROTOCOL","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'restDefinition' must be an OpenAPI document."

    # Each way of use needs its file
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","endpoints":{"productionUrl":"https://agents.example.invalid/rest"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'restDefinition' is required with a REST interface. Upload its OpenAPI document."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["EVENT"]            |
      | spec.interfaces  | [{"type":"EVENT"}]   |
    Then the response status code should be 400
    And the response body should contain "Field 'eventDefinition' is required with an EVENT interface. Upload its AsyncAPI document."
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    Then the response status code should be 400
    And the response body should contain "Field 'localDefinition' is required when spec.types includes LOCAL. Upload a Markdown file that says how to run the agent."

    # A URL with credentials is refused without echoing them
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","endpoints":{"productionUrl":"https://user:secret-marker@agents.example.invalid/x"}}] |
    Then the response status code should be 400
    And the response body should contain "Field 'spec.interfaces[0].endpoints.productionUrl' is invalid."
    And the response body should not contain "secret-marker"

    # The positive control: the same agent, valid, is stored
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 404
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "restDefinition=openapi responses" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"REST","endpoints":{"productionUrl":"https://agents.example.invalid/x"}}] |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200

  @APIP-062 @type:negative @type:security
  Scenario: Agents and APIs never resolve through each other's endpoints, and a user without agent write scopes cannot change agents
    Given I generate a unique resource name from "portal-agent-family-api" and store it as "apiId"
    And I create an API Portal API from "resources/templates/api-portal-api.yaml" as "publisher" with values:
      | id   | ${CTX:apiId} |
      | name | ${CTX:apiId} |
    And the response status code should be 201
    And I generate a unique resource name from "portal-agent-family" and store it as "agentId"
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "a2aDefinition=card 0.3" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["API"]              |
      | spec.interfaces  | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    And the response status code should be 201

    # An agent resolves only under /agents, and an API only under /apis
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/apis/${CTX:apiId}" as "publisher"
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/apis/${CTX:agentId}" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/mcp-servers/${CTX:agentId}" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:apiId}" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents?name=Agent%20${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response array "list" should contain an item with "id" equal to "${CTX:agentId}"
    When I send an authenticated API Portal "GET" request to "/apis?name=${CTX:apiId}" as "publisher"
    Then the response status code should be 200
    And the JSON response array "list" should contain an item with "id" equal to "${CTX:apiId}"
    When I send an authenticated API Portal "GET" request to "/agents?name=${CTX:apiId}" as "publisher"
    Then the response status code should be 200
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:apiId}"
    When I send an authenticated API Portal "GET" request to "/apis?name=Agent%20${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:agentId}"
    When I send an authenticated API Portal "GET" request to "/mcp-servers?name=Agent%20${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response array "list" should not contain an item with "id" equal to "${CTX:agentId}"

    # A kind: Agent document is refused through /apis, and an API through /agents
    Given I generate a unique resource name from "portal-agent-via-apis" and store it as "viaApisId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in YAML form at "/apis" with values:
      | name             | ${CTX:viaApisId}       |
      | spec.displayName | Agent ${CTX:viaApisId} |
      | spec.version     | v1.0                   |
      | types            | ["LOCAL"]              |
    Then the response status code should be 400
    And the response body should contain "Agents must be created via /api/v0.9/agents"
    When I send an authenticated API Portal "GET" request to "/apis/${CTX:viaApisId}" as "publisher"
    Then the response status code should be 404
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:viaApisId}       |
      | kind             | RestApi                |
      | spec.displayName | Agent ${CTX:viaApisId} |
      | spec.version     | v1.0                   |
      | types            | ["LOCAL"]              |
    Then the response status code should be 400
    And the response body should contain "Only type 'Agent' is allowed via this endpoint"
    # JSON text in the metadata field is the flat form: a kind: Agent document sent as text is refused
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in flat JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:viaApisId}       |
      | spec.displayName | Agent ${CTX:viaApisId} |
      | spec.version     | v1.0                   |
      | types            | ["LOCAL"]              |
    Then the response status code should be 400
    And the response body should contain "Field 'kind' is not allowed in JSON metadata."
    # An API's flat JSON is refused by its type, as on /mcp-servers
    When I create an API Portal agent from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with values:
      | id   | ${CTX:viaApisId} |
      | name | ${CTX:viaApisId} |
    Then the response status code should be 400
    And the response body should contain "Only type 'Agent' is allowed via this endpoint"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:viaApisId}" as "publisher"
    Then the response status code should be 404
    # The same flat JSON form with type Agent and its agent fields is accepted
    Given I generate a unique resource name from "portal-agent-flat" and store it as "flatAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with files "localDefinition=run locally" with values:
      | id    | ${CTX:flatAgentId}   |
      | name  | ${CTX:flatAgentId}   |
      | type  | Agent                |
      | agent | {"types":["LOCAL"]}  |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:flatAgentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response field "type" should be "Agent"
    And the JSON response field "agent.types" should be "[LOCAL]"

    # A handle another kind of artifact uses is refused with a generic conflict
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "a2aDefinition=card 0.3" with values:
      | name             | ${CTX:apiId}       |
      | spec.displayName | Agent ${CTX:apiId} |
      | spec.version     | v1.0               |
      | types            | ["API"]            |
      | spec.interfaces  | [{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}] |
    Then the response status code should be 409
    And the response body should contain "A record with these values already exists."
    And the response body should not contain "${CTX:apiId}"

    # An anonymous caller is refused; a developer (dp:agent:read only) reads agents but cannot change them
    When I send an authenticated API Portal "GET" request to "/agents" as "publisher"
    Then the response status code should be 200
    When I send an unauthenticated API Portal "GET" request to "/agents"
    Then the response status code should be 401
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "developer"
    Then the response status code should be 200
    Given I generate a unique resource name from "portal-agent-dev" and store it as "devAgentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "developer" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:devAgentId}       |
      | spec.displayName | Agent ${CTX:devAgentId} |
      | spec.version     | v1.0                    |
      | types            | ["LOCAL"]               |
    Then the response status code should be 403
    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "developer"
    Then the response status code should be 403
    When I PUT API Portal content "guide" for agent "${CTX:agentId}" as "developer"
    Then the response status code should be 403
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}" as "developer"
    Then the response status code should be 403
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:devAgentId}" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    # A user who manages APIs but only reads agents can write an API, yet no agent
    Given I generate a unique resource name from "portal-agent-writer-api" and store it as "writerApiId"
    When I create an API Portal API from "resources/templates/api-portal-api.yaml" as "api-writer" with values:
      | id   | ${CTX:writerApiId} |
      | name | ${CTX:writerApiId} |
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "api-writer"
    Then the response status code should be 200
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "api-writer" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:devAgentId}       |
      | spec.displayName | Agent ${CTX:devAgentId} |
      | spec.version     | v1.0                    |
      | types            | ["LOCAL"]               |
    Then the response status code should be 403
    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "api-writer"
    Then the response status code should be 403
    When I PUT API Portal content "guide" for agent "${CTX:agentId}" as "api-writer"
    Then the response status code should be 403
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}" as "api-writer"
    Then the response status code should be 403
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:devAgentId}" as "publisher"
    Then the response status code should be 404

    # The same requests succeed for the publisher
    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "publisher"
    Then the response status code should be 200
    When I PUT API Portal content "guide" for agent "${CTX:agentId}" as "publisher"
    Then the response status code should be 201
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:devAgentId}       |
      | spec.displayName | Agent ${CTX:devAgentId} |
      | spec.version     | v1.0                    |
      | types            | ["LOCAL"]               |
    Then the response status code should be 201
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:devAgentId}" as "publisher"
    Then the response status code should be 200
    And I deregister API Portal resource "${CTX:devAgentId}" at "/agents" from cleanup
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And I deregister API Portal resource "${CTX:agentId}" at "/agents" from cleanup

  @APIP-069
  Scenario: An agent's content is added and removed as an MCP server's is, and only its images are public
    Given I generate a unique resource name from "portal-agent-content" and store it as "agentId"
    And I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    And the response status code should be 201
    When I POST API Portal content "default" for agent "${CTX:agentId}" as "publisher"
    Then the response status code should be 201
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=MARKETING&fileName=api-content.hbs" as "publisher"
    Then the response status code should be 200
    And the response body should contain "API Portal content"
    # A second POST of the same content clashes and changes nothing
    When I POST API Portal content "default" for agent "${CTX:agentId}" as "publisher"
    Then the response status code should be 409
    # Like an MCP server's, an agent's images are public; its other content needs a signed-in caller
    When I send an unauthenticated API Portal public "GET" request to "/agents/${CTX:agentId}/assets?type=IMAGE&fileName=api-icon.png"
    Then the response status code should be 200
    When I send an unauthenticated API Portal public "GET" request to "/agents/${CTX:agentId}/assets?type=MARKETING&fileName=api-content.hbs"
    Then the response status code should be 401
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=IMAGE&fileName=api-icon.png" as "developer"
    Then the response status code should be 200
    And the response header "Content-Type" should contain "image"
    When I POST API Portal content "default" for agent "${CTX:agentId}" as "developer"
    Then the response status code should be 403
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}/assets?type=IMAGE&fileName=api-icon.png" as "publisher"
    Then the response status code should be 204
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=IMAGE&fileName=api-icon.png" as "publisher"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=MARKETING&fileName=api-content.hbs" as "publisher"
    Then the response status code should be 200

  @APIP-070 @type:negative
  Scenario: Updating or deleting an agent that does not exist answers 404, and adding an agent twice answers 409
    Given I generate a unique resource name from "portal-agent-missing" and store it as "missingId"
    When I update the API Portal agent "${CTX:missingId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:missingId}       |
      | spec.displayName | Agent ${CTX:missingId} |
      | spec.version     | v1.0                   |
      | types            | ["LOCAL"]              |
    Then the response status code should be 404
    And the response body should contain "Agent not found"
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:missingId}" as "publisher"
    Then the response status code should be 404
    And the response body should contain "Agent not found"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:missingId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response status code should be 404
    And the response body should contain "Agent not found"
    # The same requests on an agent that exists succeed, and a second add of it is refused
    Given I generate a unique resource name from "portal-agent-twice" and store it as "agentId"
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    Then the response status code should be 201
    When I create an API Portal agent from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.0                 |
      | types            | ["LOCAL"]            |
    Then the response status code should be 409
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-agent.yaml" as "publisher" in JSON form with files "localDefinition=run locally" with values:
      | name             | ${CTX:agentId}       |
      | spec.displayName | Agent ${CTX:agentId} |
      | spec.version     | v1.1                 |
      | types            | ["LOCAL"]            |
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/assets?type=AGENT_LOCAL_DEFINITION" as "publisher"
    Then the response status code should be 200
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And I deregister API Portal resource "${CTX:agentId}" at "/agents" from cleanup

  @APIP-073
  Scenario: An A2A agent without a card URL shows its default one, which follows its production address until the publisher sets one
    Given I generate a unique resource name from "portal-agent-cardurl" and store it as "agentId"
    And I create an API Portal agent from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with files "a2aDefinition=card" with values:
      | id    | ${CTX:agentId} |
      | name  | ${CTX:agentId} |
      | type  | Agent          |
      | agent | {"types":["API"],"interfaces":[{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/invoice"}}]} |
    And the response status code should be 201
    # The default card URL is the A2A well-known path under the production address
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And the JSON response field "agent.interfaces[0].cardUrl" should be "https://agents.example.invalid/invoice/.well-known/agent-card.json"
    When I send the API Portal agent "${CTX:agentId}" GET response back as flat JSON metadata as "publisher"
    Then the response status code should be 200
    And the JSON response field "agent.interfaces[0].cardUrl" should be "https://agents.example.invalid/invoice/.well-known/agent-card.json"

    # Sending the default back with a new production address does not keep the old one
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with values:
      | id    | ${CTX:agentId} |
      | name  | ${CTX:agentId} |
      | type  | Agent          |
      | agent | {"types":["API"],"interfaces":[{"type":"A2A","cardUrl":"https://agents.example.invalid/invoice/.well-known/agent-card.json","endpoints":{"productionUrl":"https://gw.example.invalid/invoice","sandboxUrl":"https://agents.example.invalid/invoice"}}]} |
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "agent.interfaces[0].cardUrl" should be "https://gw.example.invalid/invoice/.well-known/agent-card.json"

    # A card URL the publisher sets is kept as set, also when the production address changes
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with values:
      | id    | ${CTX:agentId} |
      | name  | ${CTX:agentId} |
      | type  | Agent          |
      | agent | {"types":["API"],"interfaces":[{"type":"A2A","cardUrl":"https://cards.example.invalid/invoice.json","endpoints":{"productionUrl":"https://gw.example.invalid/invoice","sandboxUrl":"https://agents.example.invalid/invoice"}}]} |
    Then the response status code should be 200
    When I update the API Portal agent "${CTX:agentId}" from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with values:
      | id    | ${CTX:agentId} |
      | name  | ${CTX:agentId} |
      | type  | Agent          |
      | agent | {"types":["API"],"interfaces":[{"type":"A2A","cardUrl":"https://cards.example.invalid/invoice.json","endpoints":{"productionUrl":"https://gw2.example.invalid/invoice","sandboxUrl":"https://agents.example.invalid/invoice"}}]} |
    Then the response status code should be 200
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}" as "publisher"
    Then the JSON response field "agent.interfaces[0].cardUrl" should be "https://cards.example.invalid/invoice.json"

  @APIP-074
  Scenario: An agent key is listed, regenerated, linked to an application and revoked for good, as an MCP server key is
    # Keys and applications belong to the user who created them, so one administrator owns both here;
    # another user's application is not found.
    Given I generate a unique resource name from "portal-keyed-agent" and store it as "agentId"
    And I generate a unique resource name from "portal-agent-key" and store it as "keyId"
    And I generate a unique resource name from "portal-agent-key-app" and store it as "appId"
    And I generate a unique resource name from "portal-agent-foreign-app" and store it as "foreignAppId"
    And I create an API Portal agent from "resources/templates/api-portal-api.yaml" as "publisher" in flat JSON form with files "a2aDefinition=card" with values:
      | id    | ${CTX:agentId} |
      | name  | ${CTX:agentId} |
      | type  | Agent          |
      | agent | {"types":["API"],"interfaces":[{"type":"A2A","endpoints":{"productionUrl":"https://agents.example.invalid/keyed"}}]} |
    And the response status code should be 201
    And a unique API Portal resource is created at "/applications" as "admin" with values and stored as "appId":
      | id          | ${CTX:appId}          |
      | displayName | Agent Key Application |
      | description | Holds an agent key    |
    And a unique API Portal resource is created at "/applications" as "developer" with values and stored as "foreignAppId":
      | id          | ${CTX:foreignAppId}    |
      | displayName | Another User's App     |
      | description | Owned by the developer |
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/generate" as "admin" with JSON values:
      | id          | ${CTX:keyId}    |
      | displayName | Agent Key       |
    Then the response status code should be 201
    And the JSON response field "status" should be "ACTIVE"
    And I store the JSON response field "key" as "originalKey"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/api-keys" as "admin"
    Then the response status code should be 200
    And the JSON response array "list" should contain an item with "id" equal to "${CTX:keyId}"
    And the JSON response array "list" item with "id" equal to "${CTX:keyId}" should have "status" equal to "ACTIVE"
    And the JSON response array "list" item with "id" equal to "${CTX:keyId}" should not have field "key"
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/regenerate" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
    Then the response status code should be 200
    And the JSON response field "key" should not equal "${CTX:originalKey}"
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/associate" as "admin" with JSON values:
      | keyId | ${CTX:keyId}        |
      | appId | ${CTX:foreignAppId} |
    Then the response status code should be 404
    And the response body should not contain "stack"
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/associate" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
      | appId | ${CTX:appId} |
    Then the response status code should be 200
    And the JSON response field "application.id" should be "${CTX:appId}"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/api-keys?appId=${CTX:appId}" as "admin"
    Then the JSON response array "list" should contain an item with "id" equal to "${CTX:keyId}"
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/dissociate" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
    Then the response status code should be 204
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/api-keys?appId=${CTX:appId}" as "admin"
    Then the JSON response array "list" should not contain an item with "id" equal to "${CTX:keyId}"

    # The key belongs to the agent only: other families' key routes do not find it, a missing agent
    # is called an Agent, and a user without agent key scopes is refused
    When I send an authenticated API Portal "GET" request to "/apis/${CTX:agentId}/api-keys" as "admin"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/mcp-servers/${CTX:agentId}/api-keys" as "admin"
    Then the response status code should be 404
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}-missing/api-keys" as "admin"
    Then the response status code should be 404
    And the response body should contain "Agent not found"
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/api-keys" as "developer"
    Then the response status code should be 403
    When I send an authenticated API Portal "GET" request to "/agents/${CTX:agentId}/api-keys" as "publisher"
    Then the response status code should be 200

    # A revoked key stays revoked
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/revoke" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
    Then the response status code should be 204
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/revoke" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
    Then the response status code should be 409
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/regenerate" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
    Then the response status code should be 409
    When I send an authenticated API Portal "POST" request to "/agents/${CTX:agentId}/api-keys/associate" as "admin" with JSON values:
      | keyId | ${CTX:keyId} |
      | appId | ${CTX:appId} |
    Then the response status code should be 409
    When I send an authenticated API Portal "DELETE" request to "/agents/${CTX:agentId}" as "publisher"
    Then the response status code should be 200
    And I deregister API Portal resource "${CTX:agentId}" at "/agents" from cleanup
