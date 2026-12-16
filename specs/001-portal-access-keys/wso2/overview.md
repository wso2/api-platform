# **Portal Access Keys**

| | |
| :---- | :---- |
| Author(s) | Shamly Shanawaz |
| Status | Under review |
| Last updated | 2026-12-16 |
| GitHub issue | NOT ANSWERED |
| Related docs | Pull request https://github.com/wso2/api-platform/pull/4639; in this set: Portal Access Keys - Specification, Feature Capabilities, Portal Access Keys - Implementation, REST APIs, Proposed DB Schema, UIs, Test Scenarios, Security Impact Review Questionnaire, R&D Task Completion Questionnaire |

# What is the problem we are trying to solve?

A control plane (the Platform API, or an AI Control Plane) publishes into the API Portal with a shared key: `Authorization: SharedKey <key>`. Before this feature the portal accepted one such key, the instance key, whose hash the operator sets in `config.toml`. Every call made with it acts in the one organization the portal is configured with.

The problem has two main parts:

* **No way into another organization**

  On a portal that serves several organizations, a control plane cannot publish into any organization except the configured one.

* **The organization's administrator has no control**

  Only the operator can set the key, with a configuration change and a restart. An administrator cannot give a control plane access, see which control plane called, or cut one off.

# Why should it be solved?

* **Publishing into any organization** - Each organization of a multi-organization portal can receive what its own control planes publish.
* **Self-service access** - An administrator gives access, replaces a key and revokes it in Settings, without the operator.
* **No downtime when a key changes** - The old and the new key both work until the administrator removes the old one.
* **Traceability** - Each control plane has its own named key, so the portal shows when it last called and the audit log names it.

# Proposed Solution

An organization's administrator creates a **Portal Access Key** for each control plane, under **Settings → Portal Access Keys**. The administrator copies the key, which is shown once, and enters it in the control plane with the portal's URL. The portal looks up the key on each call, and the key alone decides the organization the call acts in.

A Portal Access Key is a named group that holds one key, or more while it is being rotated.

**API Portal responsibilities**

* Create, list, rotate and revoke keys for the administrator's own organization, through Settings and a REST API.
* Authenticate control planes with these keys, and keep accepting the instance key as before.
* Store only a hash of each key, and record when each was last used.

**Control plane responsibilities**

* Keep the key it is given, and send it in the `Authorization` header. The protocol is the one the instance key already uses, so a control plane needs no change to send it.

**Design principles**

* **The key decides the organization** - No header, path or body field can move a call to another organization.
* **A key cannot manage keys** - A leaked key cannot create its own replacement.
* **Existing deployments keep working** - The instance key is unchanged, and a portal whose database lacks the new tables runs as it did before.

## **Rotating a key**

1. The administrator rotates the Portal Access Key. A new key is added and shown once; the old one still works.
2. The administrator enters the new key in the control plane.
3. When the new key's **Last used** updates, the administrator removes the old key.

## **Key Behaviours**

* **Same rights as the instance key** - A Portal Access Key can change or remove anything a control plane may publish in its organization, not only what it created itself.
* **Revoking does not unpublish** - What a deleted key published stays in the portal.
* **Multi-organization off** - Keys of organizations the portal does not serve are refused, and work again if it is turned back on.

# Challenges and solutions

| Challenge | Solution |
| :---- | :---- |
| Replacing a key in two systems would cause an outage if only one key could exist. | A Portal Access Key holds several keys at once (three by default), and all of them work. |
| PostgreSQL and SQL Server databases get new tables only when the operator runs the schema file, so new code can run on an old database. | The portal looks for the tables at startup. Without them the feature is off and one warning names the file to run. |
| Recording each use would turn every read into a database write. | The last use is written at most every five minutes per key. |
| Parallel requests could pass a limit, or remove a key's last key. | Each change counts and writes in one transaction that first locks the organization or the Portal Access Key. |

# Out of Scope

* Keys that expire, keys limited to some operations, and managing these keys from a control plane. The full list is in the Specification document, §1.

# Future Works

* Migration steps for existing PostgreSQL and SQL Server databases (Proposed DB Schema document, §5).
