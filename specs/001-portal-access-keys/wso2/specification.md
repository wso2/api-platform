# **Portal Access Keys - Specification**

# 1. Scope

**In scope**

* Portal Access Keys of an organization: create, list, read, rotate, remove one key, delete.
* Authenticating a control plane with a Portal Access Key, in the key's organization.
* A Settings panel and a REST API to manage the keys.
* Configuration to turn the feature off, set the key limit, and hide the Settings panel.

**Out of scope**

* Expiry: a key works until it is removed.
* Per-key permissions: every key has the role the instance key has.
* Limiting a key to what it created. Two control planes that must be kept apart need separate organizations.
* Changes to the instance key, which is still set by the operator.
* A connection check endpoint: the first publish shows whether the key works.
* How a control plane stores the key.

# 2. Scenarios

## 2.1 Give a control plane access (Priority: P1)

An organization's administrator creates a Portal Access Key and gives it to a control plane, which publishes into that organization.

**Why this priority**: without it there is no feature; every other story needs a key.

**Independent test**: create a key, publish an API with it, and read the API as the administrator.

**Acceptance scenarios**

1. **Given** an administrator, **When** they create a Portal Access Key with a name, **Then** the key is shown once, and later reads show only its last four characters.
2. **Given** a key of organization A, **When** a control plane publishes with it, **Then** the API is created in organization A.
3. **Given** a key of organization A, **When** a call with it names organization B in a header, **Then** the call still acts in organization A.

## 2.2 Replace a key without downtime (Priority: P1)

The administrator rotates a Portal Access Key, moves the control plane to the new key, then removes the old one.

**Why this priority**: a key that cannot be replaced safely will not be replaced.

**Independent test**: rotate, call with both keys, remove the old key, and call with both again.

**Acceptance scenarios**

1. **Given** a Portal Access Key, **When** it is rotated, **Then** a new key is shown once and both keys work.
2. **Given** two keys, **When** the old one is removed, **Then** it is refused at once and the new one still works.
3. **Given** a Portal Access Key with the most keys it can hold, **When** it is rotated, **Then** the rotation is refused and no key is added.

## 2.3 Cut a control plane off (Priority: P1)

The administrator deletes a Portal Access Key.

**Why this priority**: it is the response to a leaked key.

**Independent test**: delete the key, then call with it.

**Acceptance scenarios**

1. **Given** a Portal Access Key, **When** it is deleted, **Then** calls with any of its keys get 401, and what it published stays.

## 2.4 Operate the feature (Priority: P2)

The operator upgrades the portal, turns the feature off, or hides its panel.

**Why this priority**: the defaults work without it.

**Independent test**: start the portal with each setting, and against a database without the tables.

**Acceptance scenarios**

1. **Given** a database without the tables, **When** the portal starts, **Then** it runs with the feature off and logs one warning.
2. **Given** the feature is turned off, **When** a control plane calls with a Portal Access Key, **Then** it gets 401, and the key works again once the feature is on.

## Edge Cases

* The only key of a Portal Access Key cannot be removed; the Portal Access Key is deleted instead.
* Lowering the key limit removes no keys. Rotation is refused until the Portal Access Key is below the new limit.
* A value that is not 64 lowercase hexadecimal characters is refused without a database lookup.
* If the new key is saved but its details cannot be read back, the response still carries the key.
* Deleting an organization deletes its keys, also while the feature is off.

# 3. Requirements

| ID | Requirement | Priority | Notes |
| :---- | :---- | :---- | :---- |
| FR-001 | An organization administrator MUST be able to create a named Portal Access Key. | Must | The name is at most 255 characters. |
| FR-002 | The system MUST return a raw key only in the response that created it, and store only its hash. | Must | |
| FR-003 | A call with a Portal Access Key MUST act in the key's organization only, whatever else the request names. | Must | |
| FR-004 | Rotating MUST add a key and leave the existing keys working. | Must | |
| FR-005 | A Portal Access Key MUST hold no more keys than the configured limit. | Must | Default 3. |
| FR-006 | An administrator MUST be able to remove one key, except the only one. | Must | |
| FR-007 | Deleting a Portal Access Key MUST revoke all its keys. | Must | Published content stays. |
| FR-008 | An organization MUST have no more than 10 Portal Access Keys. | Must | Fixed, not configurable. |
| FR-009 | A shared key MUST NOT be able to manage Portal Access Keys. | Must | Also when authorization is disabled. |
| FR-010 | Keys of one organization MUST NOT be visible to, or changeable by, another. | Must | Answered as not found. |
| FR-011 | With multi-organization off, keys of other organizations MUST be refused. | Must | |
| FR-012 | The instance key MUST keep working as before. | Must | |
| FR-013 | An operator MUST be able to turn the feature off, and to hide its panel. | Must | |
| FR-014 | A portal whose database lacks the tables MUST run with the feature off. | Must | |
| FR-015 | The system MUST show when each key was last used. | Must | Accurate to five minutes. |
| FR-016 | Audit entries of calls made with a key MUST name its Portal Access Key. | Must | |

# 4. Key Entities

| Entity / Term | Definition |
| :---- | :---- |
| Portal Access Key | A named credential of one organization, given to one control plane. Holds one or more keys. Called a key group in the code and database. |
| Key | One secret of a Portal Access Key: 64 hexadecimal characters. |
| Key hint | A key's last four characters, shown to tell keys apart. |
| Instance key | The shared key whose hash the operator sets in `config.toml`. It acts in the configured organization. |
| Control plane | A system that publishes into the portal: the Platform API or an AI Control Plane. |

# 5. Success Criteria

| ID | Outcome | Target |
| :---- | :---- | :---- |
| SC-001 | A control plane publishes into an organization other than the configured one. | Possible with only a key its administrator created |
| SC-002 | Calls refused because of a rotation. | None, when the old key is removed after the control plane has moved |
| SC-003 | A removed key is accepted. | Never, from the next call on |
| SC-004 | Calls that reach another organization with a key. | None |

# 6. Assumptions

* A control plane can be given a new key without a restart of the portal - if it cannot, rotation still works but takes longer.
* The administrator trusts a control plane with the whole organization's listings - if not, the organization must be split.
* The operator runs the schema file on PostgreSQL and SQL Server when upgrading - until then the feature stays off.

# 7. Open Questions

| Question | Owner | Target date | Status |
| :---- | :---- | :---- | :---- |
| When are migration steps for existing PostgreSQL and SQL Server databases added? The repository rule asks for them with each new table, and the portal has no migrations folder yet. | NOT ANSWERED | NOT ANSWERED | Open |
| Which GitHub issue tracks this feature? | NOT ANSWERED | NOT ANSWERED | Open |
