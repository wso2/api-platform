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

@APIPORTAL
Feature: Portal Access Keys while multi-organization is off

  # A portal that serves one organization refuses the keys other organizations made while it
  # served them. Runs in the api-portal-foreign-org block, whose "api-portal" serves "default".

  @APIP-058 @type:security
  Scenario: A single-organization portal accepts its own Portal Access Keys and refuses another organization's
    # Its own key works
    Given I generate a unique value from "Own key" and store it as "displayName"
    And a unique API Portal resource is created at "/portal-access-keys" as "admin" with values and stored as "accessKeyId":
      | displayName | ${CTX:displayName} |
    Then the response status code should be 201
    And I store the JSON response field "key" as "ownKey"
    When I send an API Portal "GET" request to "/apis" using portal "api-portal" with shared key "${CTX:ownKey}"
    Then the response status code should be 200

    # A key of an organization it does not serve is refused as an unknown key is
    Given a Portal Access Key of an organization portal "api-portal" does not serve is seeded and stored as "foreignKey"
    When I send an API Portal "GET" request to "/apis" using portal "api-portal" with shared key "${CTX:foreignKey}"
    Then the response status code should be 401
