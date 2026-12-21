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

@APIPORTAL
Feature: API Portal applications, subscriptions and API keys
  Journey APIPUI-015: a developer creates, edits and deletes applications and associates API keys
  with them.
  Journey APIPUI-013: a developer subscribes to an API and manages the subscription: its token,
  suspension, plan and unsubscription.
  Journey APIPUI-014: a developer generates and manages API keys for an API.
  Journey APIPUI-021: a developer imports an OAuth2 client, gets tokens with it, links it to an
  application and deletes it.
  Journey APIPUI-022: a developer manages an MCP server's API key from the Keys overview.
  Journey APIPUI-023: an administrator adds a key manager that registers clients, and a developer
  generates, updates, uses and deletes an OAuth2 key with it.
  Calling an API with the token or key needs a gateway, which this stack does not run.

  Background:
    Given the user is signed in to the API Portal
    And the API Portal has an API with two free plans and API key security

  @APIP-014
  Scenario: Journey: a developer creates, edits and deletes an application and associates an API key with it
    When the developer signs in to the API Portal
    Then the developer's Applications page invites them to create their first application
    And the application form refuses an empty name and stops a name at 100 characters
    Given the API Portal has an application fixture
    And the developer has an API key for that API
    When the developer associates that API key with the application, then removes it
    Then the API key is still listed on the API's API Keys page
    And the application detail shows the key association sections
    And the user creates edits and deletes the application

  @APIP-025
  Scenario: Journey: a developer subscribes to an API and manages the subscription
    When a signed-out visitor who clicks Subscribe on that API is sent to sign in
    And the developer subscribes to the Bronze plan on the API page and sees the token once
    Then the API page offers to switch to the Silver plan
    When the developer reveals, regenerates, suspends and resumes the subscription in Subscriptions
    And the developer switches the subscription to the Silver plan, which keeps its token
    And the developer unsubscribes in Subscriptions
    Then the developer's Subscriptions page has no subscriptions
    And subscribing again gives the developer a new token

  @APIP-026
  Scenario: Journey: a developer generates, associates, regenerates and revokes an API key
    When the developer signs in to the API Portal
    And the API Portal has an application fixture
    When the developer generates an API key with an expiry on the API's API Keys page and sees it once
    Then the API key is listed with its name, status, expiry and no application
    When the developer associates the API key with the application from the API Keys page
    Then filtering the API Keys page by that application lists the key
    When the developer regenerates the API key and sees a new key once
    Then the Keys overview lists the API key with its API
    When the developer revokes the API key
    Then the API key is listed as revoked, without regenerate or revoke actions

  @APIP-016
  Scenario: Journey: a developer imports an OAuth2 client, gets a token with it, links it to an application and deletes it
    Given the API Portal has a key manager that issues tokens from the test identity provider
    And the developer signs in to the API Portal
    And the API Portal has an application fixture
    When the developer imports the test identity provider's client on the OAuth2 Keys page
    Then the OAuth2 key is listed with its key manager and no application
    And the OAuth2 key's details open read-only and show no secret
    And a token request for the OAuth2 key with a wrong consumer secret is refused
    When the developer gets an access token for the OAuth2 key with its consumer secret and copies it
    And the developer links the OAuth2 key to the application, and the key is listed with it
    And the developer unlinks the OAuth2 key, and the key is listed with no application
    And the developer links the OAuth2 key from the application's page, and removes it there
    When the administrator disables that key manager, and it is no longer offered to the developer
    Then the OAuth2 key's details still open, and the key offers no update
    When the administrator enables that key manager, and it is again offered to the developer
    Then the developer deletes the OAuth2 key, and the OAuth2 Keys page no longer lists it

  @APIP-018
  Scenario: Journey: a developer regenerates, links and revokes an MCP server key from the Keys overview
    Given the API Portal has an MCP server the developer can get API keys for
    And the developer signs in to the API Portal
    And the API Portal has an application fixture
    And the developer has an API key for that MCP server
    When the developer regenerates the MCP server key with an expiry on the Keys overview, sees a new key once and copies it
    Then the Keys overview lists the MCP server key with its MCP server, its expiry and no application
    And the developer links the MCP server key to the application on the Keys overview, and the key is listed with it
    And the developer unlinks the MCP server key on the Keys overview, and the key is listed with no application
    And the developer revokes the MCP server key on the Keys overview, and it is listed as revoked without regenerate or revoke actions

  @APIP-015 @APIP-016
  Scenario: Journey: an administrator adds a key manager that registers clients, and a developer generates, updates, uses and deletes an OAuth2 key with it
    When the administrator adds a key manager that registers clients, with its endpoints read from the test identity provider's discovery document
    And the developer signs in to the API Portal
    And the developer generates an OAuth2 key with a callback URL and two scopes, and copies its secret from the dialog that shows it once
    Then the OAuth2 key is listed with its key manager and no application
    And a token request for the OAuth2 key with a wrong consumer secret is refused
    And the developer gets an access token for the OAuth2 key with its consumer secret
    When the developer updates the OAuth2 key's name and drops a scope, and the key is listed with the new name
    Then the developer gets an access token for the OAuth2 key with its consumer secret
    And the developer deletes the OAuth2 key, and the OAuth2 Keys page no longer lists it
