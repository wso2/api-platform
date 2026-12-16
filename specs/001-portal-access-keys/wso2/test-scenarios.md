# **Test Scenarios**

# 1. Coverage Summary

| Area | Unit | Integration | Manual | Notes |
| :---- | :---- | :---- | :---- | :---- |
| Authentication | Yes | Yes | No | API tests on PostgreSQL and SQL Server |
| Management API | Yes | Yes | No | |
| Configuration and missing tables | Yes | No | No | |
| Settings panel | Yes | Yes | Yes | Browser journeys on PostgreSQL |

# 2. Preconditions and Test Data

* **Environment**: an API Portal in multi-organization mode, and one that serves a single organization.
* **Seed data**: two organizations with an administrator each, and a subscriber.
* **Credentials/roles**: organization administrator (`ap_admin`), subscriber (`ap_subscriber`), and a control plane that has only a key.

# 3. Functional Scenarios

| ID | Requirement | Scenario | Steps | Expected result |
| :---- | :---- | :---- | :---- | :---- |
| TS-1 | FR-001, FR-002 | Create | Create a Portal Access Key, then read and list it | 201 with the key; the reads do not hold it |
| TS-2 | FR-003, SC-001 | Publish | Publish an API with the key | 201; the administrator sees it in the key's organization |
| TS-3 | FR-004, SC-002 | Rotate | Rotate, then call with both keys | 201; both keys work |
| TS-4 | FR-006, SC-003 | Remove the old key | Remove it, then call with both | The old key gets 401; the new one works |
| TS-5 | FR-007 | Delete | Delete, then call with its key and read the published API | The key gets 401; the API is still there |
| TS-6 | FR-001, FR-002, FR-004 | Settings journey | Create, copy, rotate, click outside, close, remove, delete in a browser | Each key is shown once and is gone from the page after its dialog closes |
| TS-7 | FR-008 | Settings at the limit | Open the panel with 10 Portal Access Keys, then delete one | Create key is off with a reason, then on |
| TS-8 | FR-015, FR-016 | Last use and audit | Call with a key | Its last use is set; audit entries name it |

# 4. Negative and Validation Scenarios

| ID | Scenario | Input | Expected result |
| :---- | :---- | :---- | :---- |
| TS-N1 | Name missing, empty or only spaces | `{}`, `{"displayName": "   "}` | 400 |
| TS-N2 | Name too long | 256 characters | 400 |
| TS-N3 | Unknown Portal Access Key, or one of another organization | Its id | 404 |
| TS-N4 | Unknown key | Its id | 404 |
| TS-N5 | Eleventh Portal Access Key | A valid name | 409 |
| TS-N6 | Rotate at the key limit | - | 409, `PORTAL_ACCESS_KEY_ROTATION_LIMIT`; no key is added |
| TS-N7 | Remove the only key | Its id | 409; the key still works |

# 5. Authorization and Tenant Isolation Scenarios

| ID | Scenario | Expected result |
| :---- | :---- | :---- |
| TS-A1 | Unknown or removed key | 401 |
| TS-A2 | A subscriber lists or rotates keys | 403 |
| TS-A3 | Organization B's administrator reads, rotates, removes or deletes organization A's key | 404; nothing changes |
| TS-A4 | Organization A's key reads or deletes organization B's API | 404; the API stays |
| TS-A5 | Organization A's key publishes with a header naming organization B | 201 in organization A; organization B does not see it |
| TS-A6 | A Portal Access Key lists, rotates or deletes keys | 403 |
| TS-A7 | A key of an organization the portal does not serve, multi-organization off | 401; the portal's own key works |

# 6. Failure, Retry and Recovery Scenarios

| ID | Scenario | Expected result |
| :---- | :---- | :---- |
| TS-F1 | The database fails during a lookup or an operation | 500 without details |
| TS-F2 | The new key is saved but cannot be read back | 201 with the key |
| TS-F3 | Recording the last use fails | The call succeeds; a warning is logged |

# 7. Upgrade and Compatibility Scenarios

| ID | Scenario | Expected result |
| :---- | :---- | :---- |
| TS-U1 | The portal starts on a database without the tables | It runs with the feature off and logs one warning |
| TS-U2 | The feature is turned off and on again | The key gets 401 while off and works afterwards |
| TS-U3 | A control plane uses the instance key | It works as before |

# 8. Automation

| Test suite | Location | PR |
| :---- | :---- | :---- |
| Unit | `portals/api-portal/src/**/portalAccessKey*.test.js`, `src/scripts/settings-access-keys.test.js`, `src/controllers/settingsPortalAccessKeys.test.js` | https://github.com/wso2/api-platform/pull/4639 |
| API tests | `tests/framework/suites/it/features/apiportal/multi-organization/portal_access_keys.feature`, `tests/framework/suites/it/features/apiportal/organizations/foreign_org_access_keys.feature` | https://github.com/wso2/api-platform/pull/4639 |
| Browser tests | `tests/framework/suites/ui/features/apiportal/key_managers.feature` | https://github.com/wso2/api-platform/pull/4639 |
