# **REST APIs**

All endpoints are on the API Portal's REST API, base path `/api-portal/api/v0.9`, and are called by an organization's administrator.

# 1. Summary of Changes

| Endpoint | Method | Change | Breaking? |
| :---- | :---- | :---- | :---- |
| `/portal-access-keys` | POST | New | No |
| `/portal-access-keys` | GET | New | No |
| `/portal-access-keys/{portalAccessKeyId}` | GET | New | No |
| `/portal-access-keys/{portalAccessKeyId}` | DELETE | New | No |
| `/portal-access-keys/{portalAccessKeyId}/rotate` | POST | New | No |
| `/portal-access-keys/{portalAccessKeyId}/keys/{keyId}` | DELETE | New | No |

**These hold for every endpoint below**

| | |
| :---- | :---- |
| Audience | Admin |
| Authentication | OAuth2 bearer token, or an administrator's browser session (a changing request then needs the `X-CSRF-Token` header). A shared key is always refused with 403. |
| Tenant scoping | The organization the portal resolved for the signed-in caller. No path or body field selects it. |

Every error has the body `{"status": "error", "code": "...", "message": "...", "errors": []}`, with these exceptions, which come from the portal's shared middleware:

* An error raised before the endpoint runs (401, a scope 403) has no `status`.
* A missing or wrong `X-CSRF-Token` answers 403 with only `description` and `message`.
* A request the OpenAPI validation refuses answers 400 with a numeric `code`, `message` and `errors`, and no `status`.

# 2. Create a Portal Access Key

Creates a Portal Access Key with its first key.

```
POST /api-portal/api/v0.9/portal-access-keys
```

**Required scope**: `dp:portal_access_key:create` or `dp:portal_access_key:manage`

**Request**

```json
{
  "displayName": "AI Control Plane (production)"
}
```

| Field | Type | Required | Description |
| :---- | :---- | :---- | :---- |
| `displayName` | string | Yes | At most 255 characters. Does not have to be unique. |

**Response** — `201 Created`, with `Location: /api-portal/api/v0.9/portal-access-keys/{portalAccessKeyId}`

```json
{
  "id": "5d2e8a10-7c4b-4f3e-a1b2-9c8d7e6f5a43",
  "orgId": "org-12345",
  "displayName": "AI Control Plane (production)",
  "keys": [
    {
      "id": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33",
      "keyHint": "9f3a",
      "lastUsedAt": null,
      "createdBy": "admin",
      "createdAt": "2026-12-16T10:00:00Z"
    }
  ],
  "createdBy": "admin",
  "createdAt": "2026-12-16T10:00:00Z",
  "key": "<64 hexadecimal characters>",
  "keyId": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33"
}
```

`key` is the raw key. It is returned only here.

If the key was made but the portal couldn't read the Portal Access Key back, the answer is still `201`, with only `id`, `displayName`, `key` and `keyId`. The key works: keep it, and read the Portal Access Key again for the rest. Rotate (§5) does the same.

**Error responses**

| Status | Condition |
| :---- | :---- |
| 400 | `displayName` is missing, empty or over 255 characters |
| 403 | The caller may not manage keys |
| 404 | The feature is off |
| 409 | The organization already has 10 Portal Access Keys |
| 500 | The operation failed |

# 3. List Portal Access Keys

Lists the organization's Portal Access Keys, newest first.

```
GET /api-portal/api/v0.9/portal-access-keys
```

**Required scope**: `dp:portal_access_key:read` or `dp:portal_access_key:manage`

**Response** — `200 OK`

The portal's list envelope (`list`, `count`, `pagination`) of the objects in §4. It never holds a raw key.

**Error responses**

| Status | Condition |
| :---- | :---- |
| 403 | The caller may not manage keys |
| 404 | The feature is off |
| 500 | The operation failed |

# 4. Get a Portal Access Key

Reads one Portal Access Key with its keys, newest first.

```
GET /api-portal/api/v0.9/portal-access-keys/{portalAccessKeyId}
```

**Required scope**: `dp:portal_access_key:read` or `dp:portal_access_key:manage`

**Response** — `200 OK`

```json
{
  "id": "5d2e8a10-7c4b-4f3e-a1b2-9c8d7e6f5a43",
  "orgId": "org-12345",
  "displayName": "AI Control Plane (production)",
  "keys": [
    {
      "id": "0b7a5c1e-3f2d-4c8b-9a61-2d4e8f1a7c33",
      "keyHint": "9f3a",
      "lastUsedAt": "2026-12-16T14:15:22Z",
      "createdBy": "admin",
      "createdAt": "2026-12-16T10:00:00Z"
    }
  ],
  "createdBy": "admin",
  "createdAt": "2026-12-16T10:00:00Z"
}
```

`lastUsedAt` is null for a key that has not been used, and is refreshed at most every five minutes.

**Error responses**

| Status | Condition |
| :---- | :---- |
| 403 | The caller may not manage keys |
| 404 | No such Portal Access Key in this organization, or the feature is off |
| 500 | The operation failed |

# 5. Rotate a Portal Access Key

Adds a key. The existing keys keep working until they are removed.

```
POST /api-portal/api/v0.9/portal-access-keys/{portalAccessKeyId}/rotate
```

**Required scope**: `dp:portal_access_key:create` or `dp:portal_access_key:manage`

**Response** — `201 Created`, with `Location` naming the Portal Access Key, because a single key has no URL of its own

The body of §2, with the new key in `key` and its id in `keyId`.

If the key was made but the portal couldn't read the Portal Access Key back, the answer is still `201`, with only `id`, `key` and `keyId` (see §2).

**Error responses**

| Status | Condition |
| :---- | :---- |
| 403 | The caller may not manage keys |
| 404 | No such Portal Access Key in this organization, or the feature is off |
| 409 | It already holds the most keys it can; `code` is `PORTAL_ACCESS_KEY_ROTATION_LIMIT` |
| 500 | The operation failed |

**Notes**

* There is no request body.
* The call is not idempotent: each one adds a key.

# 6. Remove a key

Revokes one key of a Portal Access Key. It is refused from the next call on.

```
DELETE /api-portal/api/v0.9/portal-access-keys/{portalAccessKeyId}/keys/{keyId}
```

**Required scope**: `dp:portal_access_key:delete` or `dp:portal_access_key:manage`

**Response** — `204 No Content`. No body.

**Error responses**

| Status | Condition |
| :---- | :---- |
| 403 | The caller may not manage keys |
| 404 | No such key or Portal Access Key in this organization, or the feature is off |
| 409 | It is the only key |
| 500 | The operation failed |

# 7. Delete a Portal Access Key

Deletes a Portal Access Key and revokes all its keys. What it published stays.

```
DELETE /api-portal/api/v0.9/portal-access-keys/{portalAccessKeyId}
```

**Required scope**: `dp:portal_access_key:delete` or `dp:portal_access_key:manage`

**Response** — `204 No Content`. No body.

**Error responses**

| Status | Condition |
| :---- | :---- |
| 403 | The caller may not manage keys |
| 404 | No such Portal Access Key in this organization, or the feature is off |
| 500 | The operation failed |

# 8. Changes to Existing Endpoints

No path, request or response changes. The endpoints that accept the instance key also accept a Portal Access Key in `Authorization: SharedKey <key>`.

* **Backward compatibility**: the instance key works as before.
* **An invalid key**: 401, as before.

# 9. OpenAPI Spec

* Spec file updated: `portals/api-portal/resources/openapi/api-portal-openapi-spec-v0.9.yaml`
* Scopes declared in the spec: `dp:portal_access_key:create`, `dp:portal_access_key:read`, `dp:portal_access_key:delete`, `dp:portal_access_key:manage`
* CLI sync required: NOT ANSWERED
