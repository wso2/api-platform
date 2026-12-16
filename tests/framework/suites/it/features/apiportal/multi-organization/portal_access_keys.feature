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
Feature: API Portal access keys for control planes

  # An organization's administrator gives each control plane a Portal Access Key. The key alone
  # decides the organization a call acts in, and it is replaced without downtime by rotating it.
  # Runs against the portal in multi-organization mode, on each database the block lists.

  @APIP-056
  Scenario: A control plane publishes with a Portal Access Key that is rotated, removed and deleted
    # The key is returned once, when it is created
    Given I generate a unique resource name from "keys" and store it as "org"
    And the API Portal "api-portal-multi-organization" organization with IDP reference "${CTX:org}" is removed after the scenario
    And I mint an API Portal IDP token stored as "admin" with claims:
      | sub      | kim |
      | org_id   | ${CTX:org} |
      | org_name | Keys ${CTX:org} |
      | roles    | ["ap_admin"] |
    When a Portal Access Key is created in portal "api-portal-multi-organization" with token "admin", its id stored as "accessKeyId" and its key as "firstKey"
    Then the response header "Location" should be "/api-portal/api/v0.9/portal-access-keys/${CTX:accessKeyId}"
    And the JSON response array field "keys" should have 1 item
    And I store the JSON response field "keyId" as "firstKeyId"
    When I send an API Portal "GET" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 200
    And the response body should not contain "${CTX:firstKey}"
    When I send an API Portal "GET" request to "/portal-access-keys" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 200
    And the JSON response array "list" should contain an item with "id" equal to "${CTX:accessKeyId}"
    And the response body should not contain "${CTX:firstKey}"

    # A control plane publishes with it, into the key's organization
    When I publish a unique REST API to API Portal "api-portal-multi-organization" with Portal Access Key "${CTX:firstKey}", removed with token "admin", and store its id as "firstApi"
    Then the response status code should be 201
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 200

    # The only key cannot be removed
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}/keys/${CTX:firstKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 409
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with shared key "${CTX:firstKey}"
    Then the response status code should be 200

    # After rotating, the old and the new key both work
    When I send an API Portal "POST" request to "/portal-access-keys/${CTX:accessKeyId}/rotate" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 201
    And the response header "Location" should be "/api-portal/api/v0.9/portal-access-keys/${CTX:accessKeyId}"
    And the JSON response array field "keys" should have 2 items
    And I store the JSON response field "key" as "secondKey"
    And I store the JSON response field "keyId" as "secondKeyId"
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with shared key "${CTX:firstKey}"
    Then the response status code should be 200
    When I publish a unique REST API to API Portal "api-portal-multi-organization" with Portal Access Key "${CTX:secondKey}", removed with token "admin", and store its id as "secondApi"
    Then the response status code should be 201

    # A Portal Access Key holds three keys at most
    When I send an API Portal "POST" request to "/portal-access-keys/${CTX:accessKeyId}/rotate" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 201
    And I store the JSON response field "keyId" as "thirdKeyId"
    When I send an API Portal "POST" request to "/portal-access-keys/${CTX:accessKeyId}/rotate" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 409
    And the JSON response field "code" should be "PORTAL_ACCESS_KEY_ROTATION_LIMIT"
    When I send an API Portal "GET" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 200
    And the JSON response array field "keys" should have 3 items

    # A removed key stops working at once, and the others keep working
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}/keys/${CTX:thirdKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 204
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}/keys/${CTX:firstKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 204
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with shared key "${CTX:firstKey}"
    Then the response status code should be 401
    When I publish a unique REST API to API Portal "api-portal-multi-organization" with Portal Access Key "${CTX:firstKey}", removed with token "admin", and store its id as "refusedApi"
    Then the response status code should be 401
    When I send an API Portal "GET" request to "/apis/${CTX:refusedApi}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 404
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with shared key "${CTX:secondKey}"
    Then the response status code should be 200

    # Deleting the Portal Access Key ends its last key too; what it published stays
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 204
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with shared key "${CTX:secondKey}"
    Then the response status code should be 401
    When I send an API Portal "GET" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 404
    When I send an API Portal "GET" request to "/apis/${CTX:firstApi}" using portal "api-portal-multi-organization" with token "admin"
    Then the response status code should be 200

  @APIP-057 @type:security
  Scenario: A Portal Access Key acts only in its organization, and only an administrator manages keys
    Given I generate a unique resource name from "keys-a" and store it as "orgA"
    And the API Portal "api-portal-multi-organization" organization with IDP reference "${CTX:orgA}" is removed after the scenario
    And I generate a unique resource name from "keys-b" and store it as "orgB"
    And the API Portal "api-portal-multi-organization" organization with IDP reference "${CTX:orgB}" is removed after the scenario
    And I mint an API Portal IDP token stored as "adminA" with claims:
      | sub      | ann |
      | org_id   | ${CTX:orgA} |
      | org_name | Keys ${CTX:orgA} |
      | roles    | ["ap_admin"] |
    And I mint an API Portal IDP token stored as "adminB" with claims:
      | sub      | ben |
      | org_id   | ${CTX:orgB} |
      | org_name | Keys ${CTX:orgB} |
      | roles    | ["ap_admin"] |
    And I mint an API Portal IDP token stored as "subscriberA" with claims:
      | sub      | sue |
      | org_id   | ${CTX:orgA} |
      | org_name | Keys ${CTX:orgA} |
      | roles    | ["ap_subscriber"] |
    And a Portal Access Key is created in portal "api-portal-multi-organization" with token "adminA", its id stored as "accessKeyId" and its key as "keyA"
    And I store the JSON response field "keyId" as "keyId"
    And a unique API Portal REST API is created in portal "api-portal-multi-organization" with token "adminB" and stored as "apiB"

    # The key reads and publishes in its own organization only
    When I publish a unique REST API to API Portal "api-portal-multi-organization" with Portal Access Key "${CTX:keyA}", removed with token "adminA", and store its id as "apiA"
    Then the response status code should be 201
    When I send an API Portal "GET" request to "/apis/${CTX:apiA}" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 200
    When I send an API Portal "GET" request to "/apis/${CTX:apiB}" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 404
    When I send an API Portal "DELETE" request to "/apis/${CTX:apiB}" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 404
    When I send an API Portal "GET" request to "/apis/${CTX:apiB}" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 200

    # Naming another organization in a header does not move the call there
    When I publish a unique REST API to API Portal "api-portal-multi-organization" with Portal Access Key "${CTX:keyA}" and header "organization" set to "${CTX:orgB}", removed with token "adminA", and store its id as "namedApi"
    Then the response status code should be 201
    When I send an API Portal "GET" request to "/apis/${CTX:namedApi}" using portal "api-portal-multi-organization" with token "adminA"
    Then the response status code should be 200
    When I send an API Portal "GET" request to "/apis/${CTX:namedApi}" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 404

    # A Portal Access Key cannot manage Portal Access Keys
    When I send an API Portal "GET" request to "/portal-access-keys" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 403
    When I send an API Portal "POST" request to "/portal-access-keys/${CTX:accessKeyId}/rotate" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 403
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 403

    # Neither can a subscriber, nor another organization's administrator
    When I send an API Portal "GET" request to "/portal-access-keys" using portal "api-portal-multi-organization" with token "subscriberA"
    Then the response status code should be 403
    When I send an API Portal "POST" request to "/portal-access-keys/${CTX:accessKeyId}/rotate" using portal "api-portal-multi-organization" with token "subscriberA"
    Then the response status code should be 403
    When I send an API Portal "GET" request to "/portal-access-keys" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 200
    And the JSON response array field "list" should have 0 items
    When I send an API Portal "GET" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 404
    When I send an API Portal "POST" request to "/portal-access-keys/${CTX:accessKeyId}/rotate" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 404
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}/keys/${CTX:keyId}" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 404
    When I send an API Portal "DELETE" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "adminB"
    Then the response status code should be 404

    # The refused calls changed nothing
    When I send an API Portal "GET" request to "/portal-access-keys/${CTX:accessKeyId}" using portal "api-portal-multi-organization" with token "adminA"
    Then the response status code should be 200
    And the JSON response array field "keys" should have 1 item
    When I send an API Portal "GET" request to "/apis/${CTX:apiA}" using portal "api-portal-multi-organization" with shared key "${CTX:keyA}"
    Then the response status code should be 200
