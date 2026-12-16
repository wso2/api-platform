# Portal Access Keys

A control plane publishes into the portal: the Platform API publishes APIs and MCP servers, and an AI
Control Plane publishes its MCP servers. It calls the portal with a shared key in the `Authorization`
header:

```
Authorization: SharedKey <key>
```

The portal accepts two kinds of shared key:

| Key | Made by | Lands in | Use it for |
|---|---|---|---|
| **Portal Access Key** | An organization's admin, on **Settings → Portal Access Keys** | That organization | Any portal, and the only way to publish into an organization other than `organization.handle` on a multi-organization portal |
| **Instance key** | The operator, as a hash in `config.toml` (`[api_portal.internal_auth] hash`) | `organization.handle` | A single-organization portal set up before Portal Access Keys existed |

A Portal Access Key decides the organization by itself: the portal looks the key up and acts in the
organization it belongs to. No header or body field can move the call to another organization, so a
key holder can only ever publish into the organization whose admin gave out the key.

The key is tied to a portal organization, not to a control plane: any control plane (or any of its
organizations) that holds the key publishes into that portal organization.

## Give a control plane a key

1. Sign in to the portal as an admin of the organization the control plane should publish into.
2. Open **Settings → Portal Access Keys** and choose **Create key**.
3. Name the key after the control plane that will use it (for example, `AI Control Plane (production)`)
   and choose **Create key**.
4. Copy the key. It is shown once: the portal keeps only its SHA3-256 hash and can't show it again.
   If the key is lost, rotate it (below) and enter the new key in the control plane.
5. In the control plane, add the portal with its URL and paste the key as its **Portal access key**.

Give each control plane its own key. Then you can see which one called last (**Last used**) and
cut one off without touching the others.

## Rotate a key

Keys don't expire. Each named key on the page is a *key group* that holds one key, or more while
you rotate it. To replace a key without downtime:

1. Choose the key in the list to open it, then **Rotate**. A new key is created and shown once, above the list of
   its keys; the old key keeps working.
2. In the control plane, edit the portal and enter the new key.
3. When the new key shows a **Last used** time (and the old one stops changing), choose **Remove**
   on the old key.

A group holds at most three keys (the default), and its last key can't be removed: delete the whole key
instead. To change the limit, set it in `config.toml` (a whole number, at least 2) and restart the portal:

```toml
[api_portal.portal_access_keys]
max_keys_per_group = 3
```

(or `APIP_AP_PORTAL_ACCESS_KEYS_MAX_KEYS_PER_GROUP=3` with the shipped `config.toml`). Lowering it removes
no keys: a group over the new limit keeps its keys, and can be rotated again once it is below it.

## Revoke a key

To cut a control plane off, delete its key (the group and all its keys): calls with them are refused
(`401`) from then on. What it already published stays in the portal.

An organization can have up to 10 Portal Access Keys (groups).

## What a Portal Access Key can do

What the instance key can do: a Portal Access Key authenticates with the same role,
`platform-api-system` in `role-to-scope-mapping.yaml`. That is publishing APIs and MCP servers and
their content, subscription plans and meters, and webhook subscribers. A key can't create, list or
delete Portal Access Keys, even when `auth.authorization.enabled` is false. It can't do anything
else an admin does either, as long as authorization is on: with `auth.authorization.enabled = false`
scopes aren't checked, so a key can reach the other admin operations of its organization.

These rights cover the whole organization, not only what this key created: a key can change or
remove listings and webhook subscribers that another control plane, or an admin, made in the same
organization. Give a key only to a control plane you trust with the organization's listings, and
use a separate portal organization to keep two control planes apart.

A plan or meter change made with any SharedKey (the instance key or a Portal Access Key) raises no
`subscription_plan.*` or `meter.*` webhook event at all, for any subscriber, the same as for the
instance key. Other control planes in the organization don't hear about it either.

With `[api_portal.multi_organization]` off, only keys of this instance's own organization
(`organization.handle`) are accepted; keys made in other organizations while it was on are refused
(401) until it is turned back on.

## Turn Portal Access Keys off

Portal Access Keys are on by default. To turn them off, set in `config.toml`:

```toml
[api_portal.portal_access_keys]
enabled = false
```

(or `APIP_AP_PORTAL_ACCESS_KEYS_ENABLED=false` with the shipped `config.toml`) and restart the portal.
Then:

- only the instance key is accepted; a Portal Access Key is refused (`401`);
- **Settings** has no **Portal Access Keys** panel, and the `/portal-access-keys` routes answer `404`;
- keys already made are kept, and work again once the setting is `true`. Deleting an organization still
  deletes its keys.

### Hide the panel only

To keep the keys working but leave their panel out of **Settings**:

```toml
[api_portal.settings]
hidden_sections = ["portal-access-keys"]
```

(or `APIP_AP_SETTINGS_HIDDEN_SECTIONS=portal-access-keys` with the shipped `config.toml`) and restart the
portal. Add `"webhooks"` to the list (comma-separated in the environment variable) to hide **Webhooks** too.
This changes only the page: keys already made are still accepted, webhooks are still delivered, and both
can still be managed through the REST API.

## Upgrading an existing database

The keys live in two tables, `portal_access_key_groups` and `portal_access_keys`. A SQLite portal
creates them at startup. A PostgreSQL or SQL Server database gets them only when you run its schema file
(`database/schema.postgres.sql` or `database/schema.sqlserver.sql`; every statement in it is guarded, so
running it again on an existing database adds only what is missing).

Until the tables are there, the portal runs as if Portal Access Keys were turned off (see above), and
logs one warning at startup naming the schema file to run. After running it, restart the portal: the
tables are looked for once, at startup. With `enabled = false` the portal doesn't look for them and
logs nothing.

## Storage

Groups are stored in `portal_access_key_groups` (name, organization, who created it and when) and
keys in `portal_access_keys`: the key's SHA3-256 hex (`key_hash`), its last four characters
(`key_hint`), its group, who created it and when, and when it was last used (updated at most
every five minutes). A key's organization is its group's; it isn't stored on the key.

## REST API

Admins (scope `dp:portal_access_key:manage`, granted to `dp_admin` / `ap_admin`) manage keys through:

| Method and path | Does |
|---|---|
| `POST /portal-access-keys` with `{"displayName": "..."}` | Creates a group with its first key. The response has the raw key as `key` (and its id as `keyId`); this is the only time it is returned. `409` if the organization already has 10 |
| `GET /portal-access-keys` | Lists the organization's groups, each with its `keys`: last four characters (`keyHint`), created, last used. Never the key |
| `GET /portal-access-keys/{portalAccessKeyId}` | One group with its keys |
| `POST /portal-access-keys/{portalAccessKeyId}/rotate` | Rotates: adds a new key, returned once as `key`. `409` (`PORTAL_ACCESS_KEY_ROTATION_LIMIT`) if the group already holds `max_keys_per_group` keys |
| `DELETE /portal-access-keys/{portalAccessKeyId}/keys/{keyId}` | Removes (revokes) one key. `409` for the group's last key |
| `DELETE /portal-access-keys/{portalAccessKeyId}` | Deletes the group and revokes all its keys |

With `auth.authorization.mode = "scope"` these scopes come from the identity provider's token. On
Asgardeo, `production/scripts/register_asgardeo_scopes.sh` registers them when it creates the API
resource; a resource registered by an earlier release doesn't have them. Add
`dp:portal_access_key:read`, `dp:portal_access_key:create`, `dp:portal_access_key:delete`
and `dp:portal_access_key:manage` to it in Asgardeo (API Resources → Scopes)
and assign them to the role. The default `role` mode needs nothing: the scopes come from
`role-to-scope-mapping.yaml`.
