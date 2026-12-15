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

@backend-access-control @GWBE
Feature: Network access control for Backends
  As a platform administrator who restricts where the gateway may connect
  I want a Backend held to the same rules as any upstream when it is saved
  So that neither a fixed endpoint nor a templated host can name a refused host or address

  # The block refuses private networks and hosts under blocked.example
  # (overlays/backend-access-control.toml).
  Background:
    Given the gateway services are running
    And I authenticate using basic auth as "admin"

  @GWBE-009 @type:negative
  Scenario: A Backend is refused when saved for a host or address access control refuses
    Given I generate a unique resource name from "ep-blocked" and store it as "blockedName"
    And I generate a unique resource name from "ep-private" and store it as "backendName"
    And I generate a unique resource name from "ep-fixed" and store it as "fixedName"

    # The template's fixed domain is denied by name. GWBE-008 saves the same template with 201 on a
    # gateway without network access control, so only this rule refuses it here.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:blockedName}                           |
      | spec.endpoints       | [{"url":"http://api-{key}.blocked.example"}]  |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints[0].url"
    And the response body should contain "not permitted by the gateway's network access control"

    # testbench resolves only to a private address on the container network: as a fixed
    # endpoint, which the gateway resolves when it is saved, it is refused.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:fixedName}                             |
      | spec.endpoints       | [{"url":"http://testbench:3000"}]             |
    Then the response status code should be 400
    And the response body should contain "spec.endpoints[0].url"
    And the response body should contain "not permitted by the gateway's network access control"

    # A template outside the denied domain is permitted. Its hosts are known only per request, so
    # they are checked then, by name and by the addresses they resolve to.
    When I create Backend from "resources/templates/backend.yaml" with values:
      | apiVersion           | ${CTX:backendSpecVersion}                     |
      | name                 | ${CTX:backendName}                           |
      | spec.endpoints       | [{"url":"http://env-{key}.testbench:3000"}]   |
    Then the response status code should be 201

    When I delete the Backend "${CTX:backendName}"
    Then the response status code should be 200
