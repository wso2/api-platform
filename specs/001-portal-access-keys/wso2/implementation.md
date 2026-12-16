# **Portal Access Keys - Implementation**

# **1\. Overview**

All changes are in the API Portal (`portals/api-portal`). A control plane already sends a shared key, so its protocol does not change.

* **Authentication**: a shared key that is not the instance key is looked up among the Portal Access Keys.
* **Management**: a REST API and a Settings panel to create, rotate and revoke keys.
* **Storage**: two new tables in each of the three schema files.

On an existing PostgreSQL or SQL Server database the operator must run the schema file and restart the portal before the feature can be used.

# **2\. Authentication**

## **2.1 Key format**

A key is 32 random bytes from `crypto.randomBytes`, written as 64 lowercase hexadecimal characters. The instance key has the same form, so a control plane handles both alike.

## **2.2 Entry points**

| Area | Function | Purpose |
| :---- | :---- | :---- |
| `src/middlewares/authMiddleware.js` | `authResolver` | Checks the instance key first, then the Portal Access Keys, and sets the organization of the request. |
| `src/middlewares/portalAccessKeyAuth.js` | `authenticate`, `recordUse` | Finds the key and builds the caller's identity; records its last use. |
| `src/utils/portalAccessKeys.js` | `isAvailable`, `checkAtStartup` | The one place that says whether the feature is on and its tables exist. |

## **2.3 Behaviour**

* A shared key that matches nothing is refused; the request never falls through to another way of signing in.
* An accepted key has the role `platform-api-system`, as the instance key has. The rights of that role are in `resources/role-to-scope-mapping.yaml`.
* The organization comes from the key's row. No header is read.
* With multi-organization off, only keys of the portal's own organization are accepted.
* The last use is recorded only for accepted calls, without delaying them.

```
Authorization: SharedKey <64 hexadecimal characters>
```

# **3\. Management**

## **3.1 API Changes**

Six new endpoints under `/portal-access-keys`. The full contract is in the REST APIs document.

## **3.2 Request Validation**

| Validation | Expected behavior |
| :---- | :---- |
| `displayName` missing, empty or only spaces | Reject with 400. |
| `displayName` over 255 characters | Reject with 400. |
| Unknown Portal Access Key, or one of another organization | Reject with 404. |
| Unknown key of a Portal Access Key | Reject with 404. |
| Eleventh Portal Access Key of an organization | Reject with 409. |
| Rotating at the key limit | Reject with 409 and the code `PORTAL_ACCESS_KEY_ROTATION_LIMIT`. |
| Removing the only key | Reject with 409. |

Two Portal Access Keys may have the same name.

## **3.3 Storage Model**

One table holds the Portal Access Keys and one holds their keys. Only the first names the organization, so a key cannot disagree with its Portal Access Key. The full DDL is in the Proposed DB Schema document, §2.

## **3.4 Create, Rotate, Remove and Delete Request Handling**

1. Answer 404 if the feature is off or its tables are missing.
2. Refuse any shared key caller, and any browser session that is not an administrator's. Check the CSRF token of a changing request.
3. In one transaction, lock the organization (create) or the Portal Access Key (the others), check the limit, and write.
4. Write the audit entry, set `Location` on create and rotate, and answer.

The raw key is in the response of create and rotate, and nowhere else. These calls are not idempotent: repeating one makes another key.

## **3.5 Error Handling**

| Condition | Status | Client-facing behaviour | Logged internally |
| :---- | :---- | :---- | :---- |
| Key unknown, removed, or of an organization not served | 401 | "Authentication required", the same for each cause | For an organization not served: the key's id and organization |
| Caller may not manage keys | 403 | Generic, or that only an administrator can manage keys | - |
| Limit reached, or the only key | 409 | What to do next | - |
| Key lookup fails | 500 | Generic | The error message |
| A management operation fails | 500 | Generic, naming the operation | The error message |

## **3.6 Concurrency, Retries and Failure Modes**

* Two creations in one organization run one after the other, so they cannot pass the limit of 10 together. The same holds for rotations and removals of one Portal Access Key.
* Rotate, remove and delete take their locks in the same order, so they cannot deadlock.
* If a response with a new key is lost, the key cannot be read again: remove it and rotate once more. For a lost first key, rotate.
* A failed write of the last use is logged as a warning and does not fail the call.

# **4\. Configuration**

| Key | Type | Default | Component | Description |
| :---- | :---- | :---- | :---- | :---- |
| `api_portal.portal_access_keys.enabled` | bool | `true` | API Portal | Turns the feature on. Off: keys are refused and kept, and the panel and routes are gone. Any other value stops the portal at startup. |
| `api_portal.portal_access_keys.max_keys_per_group` | int | `3` | API Portal | The most keys one Portal Access Key can hold. A whole number, at least 2; anything else stops the portal at startup. |
| `api_portal.settings.hidden_sections` | list of strings | `[]` | API Portal | Leaves `webhooks`, `portal-access-keys` or both out of Settings. Display only. An unknown value stops the portal at startup. |

The feature is on by default, but no key exists until an administrator creates one.

# **5\. Security Considerations**

* **Authorization**: `dp:portal_access_key:create`, `:read`, `:delete`, or `:manage` for all. The shipped roles give `:manage` to organization administrators only.
* **Tenant isolation**: every query of a Portal Access Key filters by the caller's organization, in `src/dao/portalAccessKeyDao.js`.
* **Secrets**: SHA3-256 hashes are stored. A fast hash is enough because a key is 256 random bits, not a password.
* **Blast radius**: a leaked key can change all published content of its organization until it is removed, but cannot manage keys.

# **6\. Observability**

* **Logs**: one warning at startup if the tables are missing; a warning for a key of an organization not served; a warning if the last use cannot be recorded. No raw key is logged.
* **Audit**: `PORTAL_ACCESS_KEY_GROUP_CREATED`, `PORTAL_ACCESS_KEY_GROUP_DELETED`, `PORTAL_ACCESS_KEY_CREATED` and `PORTAL_ACCESS_KEY_DELETED`, each recorded against the Portal Access Key. Entries of calls made with a key name the actor `portal-access-key:<id>`.
* **Metrics**: none.

# **7\. Testing Plan**

| Test area | Required coverage |
| :---- | :---- |
| Authentication | Both kinds of shared key, unknown and removed keys, organization isolation, multi-organization off |
| Management | Each operation, each limit, who may call |
| Configuration | Defaults, invalid values, feature off, tables missing |
| Settings panel | Key shown once, copy, rotate, remove, delete, limits |

The cases are in the Test Scenarios document.

# **8\. Rollout**

* **Phasing**: one pull request, https://github.com/wso2/api-platform/pull/4639.
* **Default state**: on. Off on an existing PostgreSQL or SQL Server database until its schema file is run.
* **Rollback**: set `enabled = false`, or run the previous release, which does not read the new tables. Control planes that use a Portal Access Key are then refused.

# **9\. Future Work**

* Migration steps for existing PostgreSQL and SQL Server databases. The portal has no migrations folder yet.
