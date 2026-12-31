# Platform API

Backend service that powers the API Platform portals, gateways, and automation flows.

## Quick Start

### Prerequisites

Before using the Platform API, obtain a bearer token for authentication. In `file` auth mode you can obtain a token from the login endpoint. In `internal_token` mode the token is minted by another trusted platform component, signed with the RSA private key matching `platform_api.auth.jwt.public_key_file`. In `idp` mode, obtain a token from your identity provider. See [Configuration](#configuration) below.

### Build and Run

```bash
# Build
cd platform-api
go build ./cmd/main.go
```

`-config` is always required — there is no default path, and Platform API fails closed rather than
guessing one. Which config file (and which secrets) you point it at depends on how you're running it:

#### Option A — Fully standalone (no Docker)

The quickest way to run Platform API entirely on its own, with no docker-compose, no other portal
involved, and no mounted `/etc/platform-api/...` paths:

```bash
cd platform-api
make setup-local-dev   # one-time: generates a TLS cert, JWT keypair, encryption key,
                        # and admin credentials, all under ./resources (gitignored)
make run-local          # runs `go run ./cmd/main.go -config config/config.local.toml`
                        # with those secrets exported
```

`setup-local-dev.sh` prints the generated admin username/password once at the end — copy it before
it scrolls away; it's only stored bcrypt-hashed afterward. Re-running the script is safe (idempotent
by default); pass `--force` to rotate the TLS cert/JWT keypair/admin credentials, or
`--rotate-encryption-key` to (destructively) rotate the at-rest encryption key. See
[`scripts/setup-local-dev.sh`](scripts/setup-local-dev.sh) and
[`config/config.local.toml`](config/config.local.toml) for the details — the config file is
otherwise identical to `config/config.toml` below, just pointed at `./resources/...` instead of
`/etc/platform-api/...`.

Listens on `https://localhost:9243` (self-signed cert). If a previous run is still bound to that
port, `lsof -ti:9243 | xargs -r kill -9` before restarting — `go run` spawns a child binary that
outlives a plain `pkill`/Ctrl-C on the wrapper process.

#### Option B — Alongside the AI Workspace / API Portal quickstarts

`config/config.toml` is the config those docker-compose quickstarts mount directly, also using
`platform_api.auth.mode = "file"` (username/password login backed by the organization/user block in
that file). It's the one Platform API config shared by every quickstart, so its admin user is
granted the `ap_admin` role from the mounted
[`resources/role-to-scope-mapping.yaml`](resources/role-to-scope-mapping.yaml), which covers both
the `ap:*` (Platform API) and `dp:*` (API Portal) namespaces. That one role is the whole grant —
replace it, name more roles alongside it, or edit what it grants in `role-to-scope-mapping.yaml`.

There is no default admin credential: `APIP_CP_ADMIN_USERNAME` and `APIP_CP_ADMIN_PASSWORD_HASH` are
**required** in this mode, and startup fails closed if either is unset or empty. `portals/scripts/setup.sh`
provisions both (and the `/etc/platform-api/...`-mounted TLS cert/JWT keypair/encryption key) for the
quickstarts, printing the generated password once — see `portals/ai-workspace/README.md` or
`portals/api-portal/README.md`. To set the admin credential yourself instead, generate a hash with
`htpasswd -nBC 12 "" | tr -d ':\n'`, which prompts for the password instead of taking it as an
argument — a password on the command line lands in shell history, `ps` output, and CI logs.
Alternatively set
`platform_api.auth.mode = "internal_token"`
for locally-signed RS256 JWTs with no local users — see
[`config/config-template.toml`](config/config-template.toml) for the full reference.

```bash
cd platform-api
go run ./cmd/main.go -config config/config.toml
```

### Database Configuration

Platform API supports `sqlite3` (default), `postgres`, and `sqlserver`. Configure the driver
under `[platform_api.database]` in your config file, e.g. for SQL Server:

```toml
[platform_api.database]
driver   = "sqlserver"
host     = "sqlserver.example.internal"
port     = "1433"
name     = "platform_api"
username = "sa"
password = '{{ env "DB_PASSWORD" }}'   # or '{{ file "/secrets/platform-api/db_password" }}'
ssl_mode = "disable"
```

SQLite databases are created and upgraded on startup. A PostgreSQL or SQL Server database is not:

- For a new database, run the matching schema script (`internal/database/schema.postgres.sql` or
  `internal/database/schema.sqlserver.sql`) before the first start.
- On an upgrade, apply the release's migration step (`migrations/storage/next/postgres.sql` or
  `migrations/storage/next/sqlserver.sql`) before starting the new release. The schema script alone
  is not enough: it only creates what is missing, so it never adds a column to an existing table.
  Every statement in a step is guarded, so it is safe to run again.

Until the step is applied, the release can't store what the old schema has no place for, such as a
subscription plan's conditions.

```bash
cd platform-api
go run ./cmd/main.go -config config/config.toml
```

### Step-by-Step Workflow

Across the API, resources with a handle expose it as `id` (an immutable, URL-safe
slug), with a separate human-readable `displayName`. Path parameters are
handle-based, not UUIDs — e.g. `{projectId}`, `{gatewayId}`, `{restApiId}` are
all handles. See [`src/resources/openapi.yaml`](src/resources/openapi.yaml)
for the full contract.

**1. Register an Organization**

```bash
curl -k -X POST https://localhost:9243/api/v0.9/organizations \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <your-token>' \
  -d '{"id":"acme","displayName":"ACME Corporation","region":"us-east-1"}'
```

**2. Create a Project**

```bash
curl -k -X POST https://localhost:9243/api/v0.9/projects \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <your-token>' \
  -d '{
    "displayName": "Production APIs"
  }'
```

Response includes the project handle, auto-generated from `displayName` if `id` is omitted:
```json
{
  "id": "production-apis",
  "displayName": "Production APIs",
  "organizationId": "acme",
  "createdAt": "2026-06-21T15:12:44+05:30",
  "updatedAt": "2026-06-21T15:12:44+05:30"
}
```

**3. Create a Gateway**

```bash
curl -k -X POST https://localhost:9243/api/v0.9/gateways \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -H 'Authorization: Bearer <your-token>' \
  -d '{
    "id": "prod-gateway-01",
    "displayName": "Production Gateway 01",
    "endpoints": ["https://prod-gateway-01.example.com:8443/api/v1"],
    "functionalityType": "regular"
  }'
```

Response includes the gateway handle (used as `{gatewayId}` in all subsequent calls):
```json
{
  "id": "prod-gateway-01",
  "displayName": "Production Gateway 01",
  "organizationId": "acme",
  "endpoints": ["https://prod-gateway-01.example.com:8443/api/v1"],
  "functionalityType": "regular",
  "isCritical": false,
  "version": "1.0",
  "isActive": false,
  "createdAt": "2026-06-21T15:12:44+05:30",
  "updatedAt": "2026-06-21T15:12:44+05:30"
}
```

**4. Generate Gateway Token**

```bash
curl -k -X POST https://localhost:9243/api/v0.9/gateways/prod-gateway-01/tokens \
  -H 'Accept: application/json' \
  -H 'Authorization: Bearer <your-token>'
```

Response includes the gateway authentication token:
```json
{
  "id": "7ed55286-66a4-43ae-9271-bd1ead475a55",
  "token": "QY8Rnm9bJ-incsGU0xtFz2vx16I1IVhEf0Ma_4O5F9s",
  "createdAt": "2026-06-21T15:12:57+05:30",
  "message": "New token generated successfully. Old token remains active until revoked."
}
```

**List Gateway Tokens:**
```bash
curl -k https://localhost:9243/api/v0.9/gateways/prod-gateway-01/tokens \
  -H 'Authorization: Bearer <your-token>'
```

Returns a bare array of token summaries (`[{"id": "...", "status": "active", "createdAt": "...", "revokedAt": null}]`) — token hashes are never exposed.

**5. Connect Gateway to Platform (WebSocket)**

Install wscat if not already installed:
```bash
npm install -g wscat
```

Connect using the gateway token:
```bash
wscat -n -c wss://localhost:9243/api/internal/v1/ws/gateways/connect \
  -H "api-key: <gateway-token>"
```

Expected output:
```
Connected (press CTRL+C to quit)
< {"type":"connection.ack","gatewayId":"4dac93bd-07ba-417e-aef8-353cebe3ba73","connectionId":"3150a8b6-649d-4d12-8512-7d72e8ec7f13","timestamp":"2026-06-21T14:42:13+05:30"}
```

Note: `gatewayId` on WebSocket events is the gateway's internal UUID, not the
handle returned by the REST API — the gateway itself doesn't need to know its
handle.

Keep this connection open to receive real-time deployment events.

**6. Create an API**

```bash
curl -k -X POST 'https://localhost:9243/api/v0.9/rest-apis' \
  -H 'Content-Type: application/json' \
  -H 'Authorization: Bearer <your-token>' \
  -d '{
      "id": "weather-api",
      "displayName": "Weather API",
      "description": "Weather API with main and sandbox upstreams",
      "context": "weather",
      "version": "1.0.0",
      "projectId": "production-apis",
      "lifeCycleStatus": "CREATED",
      "transport": ["http","https"],
      "upstream": {
         "main": { "url": "http://sample-backend:5000" },
         "sandbox": { "url": "http://sample-backend:5000/sandbox" }
       }
    }'
```

`projectId` is the project's handle (from step 2), not its UUID.

**7. Deploy API to Gateway**

```bash
curl -k -X POST 'https://localhost:9243/api/v0.9/rest-apis/weather-api/deployments' \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json' \
  -H 'Authorization: Bearer <your-token>' \
  -d '{
    "name": "weather-v1-prod",
    "base": "current",
    "gatewayId": "prod-gateway-01",
    "metadata": {
      "vhostMain": "example.wso2.com",
      "vhostSandbox": "sand-example.wso2.com"
    }
}'
```

`gatewayId` is the gateway's handle (from step 3), not its UUID.

Expected response:
```json
{
  "deploymentId": "90d10e1c-8560-5c36-9d5a-124ecaa17485",
  "name": "weather-v1-prod",
  "gatewayId": "prod-gateway-01",
  "status": "DEPLOYED",
  "metadata": {
    "vhostMain": "example.wso2.com",
    "vhostSandbox": "sand-example.wso2.com"
  },
  "createdAt": "2026-06-21T16:15:18+05:30",
  "updatedAt": "2026-06-21T16:15:18+05:30",
  "baseDeploymentId": null
}
```

The connected gateway will receive a deployment event via WebSocket:
```
< {"type":"api.deployed","payload":{"apiId":"54588845-c860-4a56-8802-c06b03028543","deploymentId":"90d10e1c-8560-5c36-9d5a-124ecaa17485","performedAt":"2026-06-21T16:15:18+05:30"},"gatewayId":"4dac93bd-07ba-417e-aef8-353cebe3ba73","timestamp":"2026-06-21T16:15:18+05:30","correlationId":"ae7488ec-9559-4a81-bddd-b85e1391d2c0"}
```

`apiId` and `gatewayId` in the event payload are internal UUIDs, distinct from the handle-based `id` used in the REST API.

## Configuration

Configuration is read from a TOML config file (`-config <path>`), layered over built-in
defaults. **There are no fixed, prescriptive environment variable names** — a key omitted from
the file simply falls back to its built-in default, a literal value in the file is used as-is,
and the only way an environment variable (or a mounted file) affects a setting is by writing an
explicit interpolation token as that key's value:

```toml
some_key = '{{ env "ANY_VAR_NAME" "optional-default" }}'   # from an env var, with a fallback
some_key = '{{ env "ANY_VAR_NAME" }}'                        # from an env var, no fallback — unset fails config load
some_key = '{{ file "/secrets/platform-api/some-file" }}'    # from a mounted file (preferred for secrets)
```

The name inside the token (`ANY_VAR_NAME`) is a free choice — it's read via `os.LookupEnv` at
load time and isn't tied to any specific naming scheme. [`config/config-template.toml`](config/config-template.toml)
is the authoritative reference: it lists every key the binary reads, each already wrapped in an
`{{ env }}` token using the `APIP_CP_*` naming convention as one consistent example — copy it and
edit the values, or replace the tokens with plain literals. `{{ file }}` reads are restricted to
an allowlisted directory (default `/etc/platform-api`, `/secrets/platform-api`) and fail closed:
a missing/empty required source, or a missing/disallowed/oversize file, aborts startup.

### Key sections

All settings live under `[platform_api]` / `[platform_api.*]`. The main sections:

| Section | Purpose |
|---|---|
| `[platform_api]` | resource paths |
| `[platform_api.logging]` | `level`, `format` |
| `[platform_api.audit]` | `enabled` (default `false`): `true` records audit events in the `audit` table; `false` records nothing. `mask_sensitive_fields` (default `false`): `true` writes `****` instead of the sensitive fields (`actorId`, the user who made the change) in the output lines; the table is unchanged. `outputs` (default `[]`): also write each record as a JSON line to any of `"stdout"`, `"file"` and `"http"`; an output that cannot be built fails startup, and a failed write never fails the request. A line carries `"msg":"AUDIT"`, `"logger":"audit"`, `time`, `eventId`, `action`, `status` (`success` for a change), `actorId` (the identity provider's subject; the username for file-based users), `orgId` (the identity provider's organization id; with file-based auth, the organization's own id; left out when unknown), `resourceType` and `resourceId`. A request the scope check refuses (the route's required scopes are missing) is written to the outputs only (no table row) with action `ACCESS_DENIED`, status `denied`, `method` and `route` (the route pattern); a 403 a handler returns from its own checks is not recorded |
| `[platform_api.audit.file]` | `path` (absolute, required for `"file"`; created `0600` in a `0700` directory), `max_size_mb` (default `100`; the live file is renamed to `<path>.1` at this size, `0` disables rotation). One writer per file: give each replica its own volume |
| `[platform_api.audit.http]` | `endpoint` (required for `"http"`; `https://` unless `allow_insecure_transport`), `content_type` (default `application/x-ndjson`; Fluent Bit's http input needs `application/json`), batching (`batch_max_events`, `batch_max_bytes`, `flush_interval`), `queue_capacity`, `request_timeout`, `max_retries`, `retry_backoff`; `.auth` (`type` = `none`/`bearer`/`basic`/`header` with its sub-table) and `.tls` (`ca_file`, `cert_file`, `key_file`, `insecure_skip_verify`). Records go as NDJSON from an in-memory queue, so a long receiver outage loses records from this output; the table keeps them. Under Helm, set these through `configToml` and supply credentials with `{{ env }}` / `{{ file }}`, since `configToml` lands in a ConfigMap |
| `[platform_api.security]` | `encryption_key` (**required** — at-rest AES-256 key, 32 bytes as hex or base64, never auto-generated) |
| `[platform_api.security.api_key]` | `hashing_algorithms` accepted for API key verification |
| `[platform_api.database]` | `driver` (`sqlite3` / `postgres` / `sqlserver`), connection fields, pool sizing |
| `[platform_api.auth]` | `mode` — one of `internal_token`, `file`, or `idp` |
| `[platform_api.auth.authorization]` | `enabled`, `mode` (`scope` / `role`), `role_to_scope_mapping` — applies in every auth mode |
| `[platform_api.auth.jwt]` | Asymmetric (RS256) token settings: `issuer`, `public_key_file` (**required** — path to a PEM RSA public key, verifies tokens), `private_key_file` (**required in `file` mode** — path to a PEM RSA private key, signs login tokens), `token_ttl` |
| `[platform_api.auth.idp]` / `[platform_api.auth.claim_mappings]` | JWKS endpoint and issuer/audience for `idp` mode; JWT claim-name mappings (all modes) |
| `[platform_api.auth.file.organization]` / `[[platform_api.auth.file.users]]` | Local org + username/password/scope entries for `file` mode |
| `[platform_api.server.http]` / `[platform_api.server.https]` | Listener enablement, ports, and (HTTPS) `cert_file` / `key_file` paths (certificates are always required for HTTPS — no self-signed fallback) |
| `[platform_api.server.timeouts]` | Read/write/idle timeouts |
| `[platform_api.server.cors]` | `allowed_origins` for credentialed cross-origin requests |
| `[platform_api.server.websocket]` | Gateway WebSocket connection limits and rate limiting |
| `[platform_api.deployments]` | Deployment caps and stuck-deployment timeout handling |
| `[platform_api.gateway]` | Gateway registration verification toggles |
| `[platform_api.event_hub]` | Multi-replica event delivery polling/retention |
| `[platform_api.api_portal_publication]` | Time and retry limits for calls to an API Portal when publishing: `request_timeout`, `listing_request_timeout`, `content_request_timeout`, `max_retries`, `retry_backoff`, `overall_timeout` (validated together at startup). With monetization, the listing push also creates the API's paid plans with the portal's billing provider: raise `listing_request_timeout` (e.g. `85s`) and `overall_timeout` (e.g. `110s`, below `server.timeouts.write`), and set `max_retries = 0` (see the config template) |
| `[platform_api.webhook]` | API Portal webhook receiver: `enabled`, `secret` (required when enabled), signature/body limits |
| `[platform_api.read_only]` | **Temporary** (`TEMP-READ-ONLY-MODE`): freeze every organization except an allowlist during the v1 → v2 migration — see [Read-only mode](#read-only-maintenance-mode--temporary) |
| `[platform_api.mcp_server]` | MCP server at `/api/v0.9/mcp`, off by default: `enabled`, `max_request_bytes`, `public_url` (**required in `idp` mode**, for login discovery), `auth.audience` (**required in `idp` mode**; when `auth.idp.audience` is set, it must list this audience too, so REST routes then accept tokens meant for `/mcp`). `/mcp` signs in like every route; when `auth.authorization` is enabled, each tool checks the scopes of the REST routes it stands for. In read-only mode a frozen organization gets 503 on every `/mcp` call, reads included. Startup fails if a plugin overrides a route a tool uses. A reverse proxy on the same host must connect on a non-loopback address or send a loopback `Host`, or `/mcp` answers 403 |

#### Audit actions

Each audit record names an action, the changed resource's id and type, the organization and the user who acted. A change that arrives from a gateway push or an API Portal webhook carries no user, so its record has an empty `performedBy`. Machine reads of the gateway API (`/api/internal/v1`) are not recorded.

| Action | Recorded when |
|---|---|
| `CREATE`, `UPDATE`, `DELETE` | A resource is created, changed or removed. A gateway push that creates an artifact records `CREATE` |
| `REVOKE` | An API key or gateway token is revoked |
| `DEPLOY`, `UNDEPLOY`, `RESTORE` | A deployment of any artifact kind is created, taken off its gateway or put back (`DELETE` removes the deployment record) |
| `UPDATE_STATUS` | An API Portal changes provisioning status, or is reopened |
| `ENABLE`, `DISABLE` | An LLM provider template version or a service account is turned on or off |
| `REGENERATE_SECRET` | A service account's client secret is regenerated |
| `ROTATE`, `DELETE_VERSION` | A webhook secret gets a new version, or one of its versions is removed |
| `PUBLISH`, `UNPUBLISH`, `DEPRECATE` | An API is published to, removed from or deprecated on an API Portal. Saving the publication draft records `UPDATE` |
| `CHANGE_PLAN` | A subscription moves to another plan |
| `LINK`, `UNLINK` | An API key is linked to or unlinked from an application (type `api_key`), an artifact is linked to or unlinked from an application (type `application`), or gateways are linked to an API |
| `SUBSCRIPTION_TOKEN_READ`, `SUBSCRIPTION_TOKEN_READ_DENIED` | A subscription token is returned to its subscriber, or withheld from another caller on a single read |

#### Authentication modes

`platform_api.auth.mode` selects exactly one mode; only that mode's section is read:

- **`internal_token`** — verify asymmetrically-signed (RS256) JWTs (`[platform_api.auth.jwt]`); tokens are minted by another trusted platform component and signed with the matching RSA private key, verified here against `public_key_file`. Symmetric (HMAC) and unsigned (`none`) tokens are rejected.
- **`file`** — `internal_token` plus local username/password login: the login endpoint authenticates against `[platform_api.auth.file]` and issues RS256 JWTs signed with `[platform_api.auth.jwt].private_key_file`, verified with the matching `public_key_file`. Used by the AI Workspace and API Portal quickstarts.
- **`idp`** — validate tokens against an external IDP's JWKS endpoint (Thunder, Asgardeo, Keycloak, Azure AD, Okta, etc.) via `[platform_api.auth.idp]`; `jwks_url` and `issuer` are required.

The paths that bypass authentication and scope enforcement — the health probes (`/health` for
liveness and `/ready` for readiness, which answer every client unless `[platform_api.health] allowed_clients`
narrows them), metrics probes, the login endpoint, and the internal routes authenticated by
a gateway token instead of a user JWT — are not configurable: the list is a property of the
product's own routing, and a wrong entry in it is an auth bypass. Plugins declare their own public prefixes through `AuthSkipPaths()`, which are
validated at startup. Use `auth.authorization.enabled` to control authorization enforcement.
A config file still carrying `platform_api.auth.skip_paths` fails startup rather than having the
key silently ignored.

#### Role-Based Access Control (RBAC)

Per-route scope checks are enforced when `platform_api.auth.authorization.enabled = true`. The
shipped [`resources/role-to-scope-mapping.yaml`](resources/role-to-scope-mapping.yaml) defines five roles, each granting scopes in
both the `ap:*` (Platform API) and `dp:*` (Developer Portal) namespaces — one role covers a persona
across both components:

| Role | Persona | Access level |
|---|---|---|
| `ap_admin` | Platform administrator | Every resource and operation, both components |
| `ap_operator` | Platform operator / CI-CD service account | Gateways, deployments, subscription plans, key managers, webhooks; reads everything else |
| `ap_publisher` | API publisher | Full API/MCP/LLM lifecycle and its Developer Portal content; reads applications, subscriptions, plans |
| `ap_subscriber` | API consumer | Own applications, subscriptions and keys; reads the API/MCP catalog and plans |
| `ap_viewer` | Auditor | Read-only across both components |

The roles are named after the platform rather than after any one IDP's convention, since the same
file serves every auth mode — map your IDP's groups onto these names via `claim_mappings.roles`.
Edit the file to change what a role grants; it needs a server restart to take effect.

All three modes read identity fields — including scope — through the same
`[platform_api.auth.claim_mappings]` table (`scope` defaults to the `scope` claim); `file` mode's
login endpoint also signs the tokens it issues using these same claim names, so issuance and
validation never drift apart.

Authorization is configured separately from authentication, in
`[platform_api.auth.authorization]`, and applies in **every** auth mode — an enterprise IDP's token
carries the same roles claim whether the platform verifies it against a JWKS endpoint or with a
local public key:

```toml
[platform_api.auth.authorization]
enabled       = true
mode          = "role"                          # "scope" (default) or "role"
role_to_scope_mapping = "/etc/platform-api/role-to-scope-mapping.yaml"  # required when mode = "role"
```

`mode = "scope"` authorizes from the scope claim directly. `mode = "role"` expands the roles claim
named by `claim_mappings.roles` into platform scopes via the `role_to_scope_mapping` YAML file; both that
claim mapping and the file path are required in role mode, so startup fails rather than falling
back to using role names verbatim as scopes.

The mapping file is operator-owned config, not part of the image: the packs mount their editable
sample (`resources/role-to-scope-mapping.yaml`) at `/etc/platform-api/role-to-scope-mapping.yaml`.

Validation of that file is namespace-scoped. An `ap:` scope must be declared in this server's OpenAPI
spec (plus any its compiled-in plugins declare) — an unknown one fails startup rather than silently
denying requests later. A scope in
another component's namespace (`dp:*`) is checked only for shape: this server mints it into the token
but never enforces it, so it can neither confirm nor deny that it exists. That is what lets one role
describe a persona across the whole platform — and what makes a per-user scope list unnecessary.

##### Granting a file-mode user roles

A `file`-mode user is granted **only** roles — there is no per-user scope list. The login endpoint
expands them through the same `role_to_scope_mapping` file when it mints the token, unioning what
each grants:

```toml
[[platform_api.auth.file.users]]
username      = '{{ env "APIP_CP_ADMIN_USERNAME" }}'
password_hash = '{{ env "APIP_CP_ADMIN_PASSWORD_HASH" }}'
roles         = ["ap_admin"]               # expanded via auth.authorization.role_to_scope_mapping
```

`roles` is a list, so a user whose persona spans two shipped roles names both rather than needing a
sixth role defined for the combination — `roles = ["ap_publisher", "ap_subscriber"]` grants the union
of the two, most-permissive wins, with duplicate scopes collapsed.

The issued token carries **both**: the expanded scopes as the `scope` claim, and the role names as the
`roles` claim. So the same login works under either authorization mode — `scope` (the default) checks
the expanded claim, and flipping `auth.authorization.mode = "role"` re-expands the roles from the same
`role-to-scope-mapping.yaml` on every request instead. `claim_mappings.roles` defaults to the flat `roles` claim the
login endpoint signs, so that switch needs no extra claim wiring.

At least one role is required, and startup fails if a user has none or names one the mapping file
doesn't define — either way that user would authenticate successfully and then be denied every route.
Because the mapping is the only place a grant is expressed, no user can drift out of step with the
roles it names, and widening or narrowing a persona is one edit in one file. To grant something no
combination of shipped roles covers, add a role to `role-to-scope-mapping.yaml`.

This is how the shipped `config/config.toml` grants its admin user: `roles = ["ap_admin"]` and nothing
else. Changing what that user can do means editing the mounted `role-to-scope-mapping.yaml`, which makes that file the
security-relevant one to review in a pack.

### Providing secrets via the config file

Never write raw secret values into the config file, and never hardcode them as literals in a
compose file. Reference each secret (`security.encryption_key`, `database.password`,
`webhook.secret`, …) with an interpolation token, preferring a mounted file
over an env var:

```toml
[platform_api.security]
# Read from a mounted key file provisioned by scripts/setup.sh:
encryption_key = '{{ file "/etc/platform-api/keys/encryption.key" }}'
# Alternatively, from an env var supplied via a git-ignored env file:
# encryption_key = '{{ env "APIP_CP_ENCRYPTION_KEY" }}'
```

For the `{{ env }}` form, supply the value from a git-ignored env file rather than the shell or
a hardcoded literal in the compose file — the samples keep secrets in `api-platform.env` and
mount it into the container via an `env_file:` entry (`format: raw`, since a bcrypt hash can
contain `$`, which must not be treated as compose interpolation):

```yaml
services:
  platform-api:
    env_file:
      - path: api-platform.env
        required: true
        format: raw
```

### Gateway version compatibility

Platform API generates deployment artifacts in the shape the newest supported gateway expects and
adapts them, per deployment, to the release the target gateway reported in its manifest
(`model.Gateway.Version`). The code lives in `internal/gatewaytranslator`: one file per artifact
kind under `kinds/`, every gateway version literal in `gwversion/versions.go`, and the engine in
`translate/`. To see what an artifact kind gets on an older gateway, open `kinds/<kind>.go`.

This covers the LTS gateway releases `1.0.0`, `1.1.0` and `1.2.0`, which use semver. STS releases
are named after their release date (e.g. `2026.05.13`) and do not share the LTS version line, so
they are not compared against LTS releases: a gateway reporting a date is treated as a current build
and receives artifacts unchanged, as before. The event gateway is a separate product on its own
`0.x` line (`event-gateway/VERSION`) and reports that version through the same manifest field, so it
is not compared either — a `0.x` is a different line, not an early `1.x`. Per-channel handling is
tracked in [#3681](https://github.com/wso2/api-platform/issues/3681).

| Gateway release | What changes for it |
|---|---|
| `1.0.0`, `1.1.0` | CRD `apiVersion` becomes `v1alpha1`. LLM provider/proxy `globalPolicies`/`operationPolicies` are flattened into `policies`. LLM proxy `additionalProviders` are dropped. MCP upstream URLs lose their trailing `/mcp` (the gateway appends it). LLM upstream auth `type: none` becomes no auth block. `{{ secret "handle" }}` placeholders are replaced with the plaintext value when the gateway fetches the artifact, because these releases cannot pull secrets from the control plane. A handle that is not in the control plane is left as a placeholder, so 1.1.0 can resolve a secret added to the gateway through its REST API (1.0.0 cannot resolve placeholders at all). |
| `1.0.0`, `1.1.0`, `1.2.0` | MCP `specVersions` collapse to one `specVersion`. MCP upstream auth `type: none` becomes no auth block: no LTS MCP validator accepts an auth block without a header and value. |
| `1.2.0` | Everything else ships unchanged; the gateway syncs secrets itself. |

Rules the translator follows:

- A kind the gateway does not have (`Agent` on every LTS release, `WebBrokerApi` below `1.2.0`) is
  **refused** at deploy and restore time with `400 DEPLOYMENT_KIND_UNSUPPORTED_BY_GATEWAY`. Nothing
  is stored and no event is sent.
- A field the gateway does not know is stripped, and a value it cannot accept (an LLM upstream auth
  type other than `api-key` on `1.0.0`/`1.1.0`, an MCP upstream whose path does not end in `/mcp`)
  is shipped unchanged so the gateway reports it. An MCP upstream auth type `other` also ships
  unchanged with a warning: LTS releases apply it like `api-key`, with the configured header and
  value. Each such decision is logged once at `WARN` as
  `Deployment artifact adapted for older gateway`, with `kind`, `field`, `deploymentID`,
  `gatewayID` and `gatewayVersion`.
- Stored deployment content always keeps its `{{ secret }}` placeholders; plaintext is produced
  only in the response to the gateway's fetch. A handle that is not in the control plane is
  delivered as a placeholder, since the secret may have been added to the gateway through its
  REST API (`1.1.0` resolves it locally). A deployment whose secret cannot be resolved
  (deprecated, or not decryptable with this instance's `security.encryption_key`) is not
  delivered: a single fetch is refused with `422` and logged at `WARN` as
  `Refused deployment fetch: secret could not be resolved for gateway`; in a startup-sync batch
  the deployment is left out, so one bad secret cannot block the whole sync. On both paths
  its status is set to `FAILED` with reason `SECRET_RESOLUTION_FAILED`, and the gateway's own
  failed ack for that deploy event is discarded so the reason is not replaced by
  `GATEWAY_PROCESSING_ERROR` (the released gateways do not retry a missing batch entry): fix
  the secret and redeploy. A failure to look a secret up at all (the secret store unreachable)
  is not the deployment's fault and is not recorded: the single fetch is a plain `500` and a
  batch fails as a whole. A rotated secret therefore reaches a `1.0.0`/`1.1.0`
  gateway only through a redeploy, and a `1.2.0` gateway only after its controller reconnects (it
  caches each secret after the first fetch).
- A gateway with no reported version (never connected, or a non-semver dev build) is treated as a
  current build.

Known limitations: a plaintext secret containing `{{` is re-parsed by the `1.1.0` template engine;
a `1.0.0` gateway keeps only the last policy of a given name on a route, so a global and an
operation-level policy with the same name (e.g. two `set-headers`) do not both apply there;
a `1.2.0` gateway with `mcp.append_resource_path_to_backend` enabled receives a doubled `/mcp`
because Platform API cannot see that toggle.

### Read-only (maintenance) mode — temporary

> **TEMP-READ-ONLY-MODE.** This mode exists only for the Bijira v1 → v2 migration and is
> removed once the migration is complete. Every line it adds is marked with the
> `TEMP-READ-ONLY-MODE` comment token; see the removal checklist at the end of this section.

`[platform_api.read_only]` freezes **every** organization except an allowlist:

```toml
[platform_api.read_only]
enabled                = true                          # off by default
writable_organizations = ["<org-uuid>", "<org-uuid>"]  # platform UUIDs, never handles
```

While enabled, a `POST`/`PUT`/`PATCH`/`DELETE` for an organization that is not listed is
rejected with **HTTP 503** and the error code `ORGANIZATION_READ_ONLY`; `GET`/`HEAD`/`OPTIONS`
keep working, so portals stay usable. Listed organizations are unaffected. With the list empty
every organization is read-only. Entries must be platform organization UUIDs (the
`organization_uuid` every tenant-scoped table carries — the value the token's organization
claim resolves to); a non-UUID entry fails startup so a handle passed by mistake cannot
silently leave an organization read-only. The mode is a restart-time setting: give every
replica identical values — the startup log announces the mode and the list, which is how
per-replica drift shows up.

What the freeze covers, beyond the HTTP routes:

- **Gateway-token routes** (`/api/internal/v1/...`): the manifest push and the artifact import
  return 503 for a frozen organization — 503 deliberately, because the gateway-controller treats
  401/403/404/409/422 as permanent failures and exits, but retries 503. The gateway sync reads
  (`deployments/fetch-batch`, `artifacts/exists`) and every `GET` stay available, so a frozen
  organization's gateways keep running and syncing.
- **WebSocket connections**: a frozen organization's gateway may still connect, but the
  `is_active` flag is not updated and in-band `deployment.ack` messages are dropped — an
  in-flight deployment stays in its transitional status until the mode is lifted.
- **Background jobs**: the deployment timeout job and the startup LLM-template seeding skip
  frozen organizations.
- **API Portal webhook** (`/api/internal/v0.9/webhook/events`): events for a frozen
  organization are refused. Like every failed delivery, the refusal is the generic `401`
  response, so it reveals nothing about the organization; the reason is logged internally.
- **Requests without an organization** in the context pass the guard only on the auth skip
  paths (gateway token, webhook signature, login), where the handler applies the check itself
  once the organization is known; on any other route a write without an organization is
  rejected (fail closed). In `internal_token` mode the auth middleware already refuses a token
  without the organization claim, so this matters for IDP tokens that omit it.
- **Read-style POSTs** that never write stay available: `rest-apis/validate-openapi`,
  `mcp-proxies/fetch-server-info`, `agent-proxies/fetch-agent-card`, the two gateway sync reads
  above, and login. The list is
  fail-closed (an unlisted read-style POST is blocked) and checked against the registered routes
  at startup.

Deliberate exceptions: identity and membership bookkeeping rows (`user_idp_references`,
`user_organization_mappings`) may still be created on a first-seen caller's behalf, including
by `GET` requests — they are idempotent and derived from the verified token, and the membership
row is the only way a migrated user sees their organization at all. The EventHub replica-sync
tables keep churning. External `pdk` plugins call services directly and are not covered by the
guard (Bijira's cloud build runs none). `POST /organizations` is judged by the caller's token
organization, so only a writable organization's caller can register a new one.

Removal checklist (once the migration is done):

1. `grep -rn "TEMP-READ-ONLY-MODE" platform-api/`
2. Delete every file whose header carries the marker: `config/readonly.go`,
   `internal/apperror/readonly.go`, `internal/middleware/readonly.go`,
   `internal/handler/gateway_internal_readonly.go`, `internal/handler/websocket_readonly.go`,
   `internal/service/deployment_timeout_readonly.go`, `internal/webhook/receiver_readonly.go`,
   and every `*_readonly_test.go`.
3. Remove each remaining marked line/block, restoring the original statement where the comment
   names one (`config/config.go`, `config/default_config.go`,
   `internal/handler/gateway_internal.go`, `internal/handler/websocket.go`,
   `internal/service/deployment_timeout.go`, `internal/webhook/receiver.go`,
   `internal/server/server.go`).
4. Delete the `[platform_api.read_only]` section of `config/config-template.toml` and this
   README section (plus its row in the table above).
5. `go build ./... && go vet ./... && go test ./...` — the compiler flags anything missed.

---

## Documentation

See [spec/](spec/) for product, architecture, design, and implementation documentation.
