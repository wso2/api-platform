# Key Manager Integration

A key manager is the OAuth2 authorization server used to issue access tokens for OAuth2-secured APIs. The API Portal does not create or register OAuth applications — developers create their OAuth application directly in the key manager, then link its client ID to an application in the portal. The portal only proxies `client_credentials` token requests to the key manager's token endpoint.

## Prerequisites

No encryption key is required for key manager configuration — the portal never stores a client secret or other key manager credential. (The encryption key in `config.toml` is still used for other secrets, such as webhook signing secrets.)

## Add a Key Manager

> **Authentication:** The examples below use a `$TOKEN` variable. Obtain a Bearer token first:
> ```bash
> TOKEN=$(curl -sk -X POST "https://localhost:9243/api/portal/v0.9/auth/login" \
>   -d "username=<admin-username>&password=<admin-password>" | jq -r .token)
> ```

Use the `KeyManager` manifest format:

```yaml
# keymanager.yaml
apiVersion: api-portal.api-platform.wso2.com/v1
kind: KeyManager

metadata:
  name: asgardeo-prod

spec:
  displayName: Asgardeo
  enabled: true
  tokenEndpoint: https://api.asgardeo.io/t/myorg/oauth2/token
```

```bash
curl -k -X POST https://localhost:9543/api-portal/api/v0.9/key-managers \
  -H "Authorization: Bearer $TOKEN" \
  -F "keymanager=@keymanager.yaml"
```

| Field | Required | Description |
|---|---|---|
| `metadata.name` | Yes | Unique handle for the key manager (used internally, e.g. in route segments) |
| `spec.displayName` | Yes | Display name shown to developers |
| `spec.tokenEndpoint` | Yes | OAuth2 token endpoint. The portal proxies `client_credentials` token requests here using the client ID/secret the developer supplies |
| `spec.enabled` | No | Whether the key manager is active. Defaults to `true` |

Every key manager is treated as a generic OAuth2 `client_credentials` provider.

## List Key Managers

```bash
curl -k https://localhost:9543/api-portal/api/v0.9/key-managers -H "Authorization: Bearer $TOKEN"
```

## Get a Key Manager

```bash
curl -k https://localhost:9543/api-portal/api/v0.9/key-managers/{kmId} -H "Authorization: Bearer $TOKEN"
```

## Update a Key Manager

```yaml
# keymanager-update.yaml
apiVersion: api-portal.api-platform.wso2.com/v1
kind: KeyManager

metadata:
  name: Asgardeo

spec:
  tokenEndpoint: https://api.asgardeo.io/t/myorg/oauth2/token
```

```bash
curl -k -X PUT https://localhost:9543/api-portal/api/v0.9/key-managers/{kmId} \
  -H "Authorization: Bearer $TOKEN" \
  -F "keymanager=@keymanager-update.yaml"
```

## Delete a Key Manager

```bash
curl -k -X DELETE https://localhost:9543/api-portal/api/v0.9/key-managers/{kmId} \
  -H "Authorization: Bearer $TOKEN"
```

> **Warning:** Deleting a key manager that has applications linked to it will prevent those applications from generating new tokens through it. Existing tokens issued by the key manager remain valid until they expire.

## Keys for AI Agents

AI agent keys are off by default. Turn them on in `config.toml` (or `config.agentKeys.enabled` in the Helm chart):

```toml
[api_portal.agent_keys]
enabled = true
```

Run the database upgrade that adds agent keys first: on PostgreSQL and SQL Server, the steps in
`migrations/storage/next/`; SQLite upgrades itself when the portal starts. While agent keys are off the portal doesn't
use that upgrade at all: application keys and key managers work as before, and agent keys and the agent settings below
are refused (`400`, or a failed start for `config.toml`). Turn them off only while no agent keys exist: while off,
existing agent keys are treated as application keys.

Developers can also get OAuth2 keys for the AI agents they build, on a key manager an administrator marks as supporting
AI agents (`supportsAgents`). Agent keys are managed through the REST API: `/oauth2-keys` with `subjectType: AGENT`. What
developers can do depends on the key manager:

- **Applications managed in the portal (ThunderID):** the portal creates the agent and its key. This needs the **agent
  registration endpoint**, ThunderID's agent API. The token endpoint and the portal's credential are shared; only where
  the client is registered differs. Other types can't make agent keys.
- **Applications managed in the identity server (Provision):** developers **link** agents that already exist (made in
  ThunderID or Agent Manager), as existing applications are imported: the same `client_name` and `consumerKey`
  properties, with `subjectType: AGENT`. The portal records the client ID and checks nothing; it never changes a linked
  agent in the identity server.

`supportsAgents` is a top-level field, and the endpoint is `agentRegistrationEndpoint` in the provisioning block, sent
as JSON to `POST /key-managers` (or `PUT /key-managers/{kmId}`):

```json
{
  "id": "thunder",
  "displayName": "ThunderID",
  "tokenEndpoint": "https://thunder.example.com/oauth2/token",
  "supportsAgents": true,
  "provisioning": {
    "type": "thunderid",
    "registrationEndpoint": "https://thunder.example.com/oauth2/dcr/register",
    "agentRegistrationEndpoint": "https://thunder.example.com/agents",
    "auth": { "method": "client_credentials", "clientId": "<provisioner>", "clientSecret": "<secret>", "scopes": ["system"] }
  }
}
```

A key manager declared in `config.toml` sets both in an optional settings table, with the same checks:

```toml
[[api_portal.key_manager]]
id   = "thunder"
type = "thunderid"
# ... endpoints and [api_portal.key_manager.auth] as usual ...

  [api_portal.key_manager.settings]
  supports_agents             = true
  agent_registration_endpoint = "https://thunder.example.com/agents"
  supported_grant_types       = ["client_credentials", "authorization_code"]   # optional
```

On a key manager that registers clients, `supportsAgents` and the endpoint go together: one without the other is refused
(`400`, or a failed boot for `config.toml`), and so is `supportsAgents` on a type that can't make agent keys. The endpoint
goes through the same address checks as the other endpoints. An update that leaves the endpoint out keeps the stored one,
and sending `supportsAgents: false` removes it. Agent support can't be turned off while developers hold agent keys on that
key manager (`409`); delete those keys first.

`supported_grant_types` (or `supportedGrantTypes` through the API) limits agent keys as it limits application keys. With
agents supported it may also name token exchange, `urn:ietf:params:oauth:grant-type:token-exchange`, which only agent
keys use; a list that leaves it out means agents can't use token exchange. A list that leaves out `refresh_token` means
authorization code brings agents no refresh tokens. With no list (or an empty one) nothing is restricted, token exchange
and refresh tokens included. An agent's own client credentials grant is always kept, and the list must leave
application keys at least one grant. A change to the list applies to keys created or updated afterwards; an agent
keeps the grants it already holds until its key is updated.

The same key manager still issues application keys on the OAuth2 Keys page, which doesn't list agent keys.

Creating an agent key creates a ThunderID **agent** through ThunderID's `/agents` API:

- the agent is named with the key name, as DCR names an application, and is created as DCR creates applications: in
  ThunderID's system organization unit, owned by the provisioning client. Agent names are unique in ThunderID, so a taken
  name is refused (`409`) as a taken application name is;
- its client always has the `client_credentials` grant (the agent's own identity). The developer may add grants that let
  the agent act **on behalf of users**: authorization code (with callback URLs; PKCE required) and token exchange.
  Tokens the agent gets for a user name the user as `sub` and the agent as `act.sub`;
- the developer sees the consumer key, the secret (once) and the **agent ID**. The agent's own tokens carry the agent ID as
  `sub` and `sub_type: agent`, so gateways and logs can tell its calls apart;
- updating the key changes the agent's grants and callback URLs in ThunderID, keeping its ID, client and secret;
- rotating the secret (`POST /oauth2-keys/{keyId}/rotate-secret`) asks ThunderID to regenerate the agent's secret: the
  new one is shown once and the old one stops working. ThunderID also revokes the tokens the old secret issued; if it
  reports that it couldn't revoke them all, the portal logs a warning and still returns the new secret;
- deleting the key deletes the agent in ThunderID first. If ThunderID can't be reached, the key stays, so no working
  credential is left behind that the portal can't see;
- an agent deployed to ThunderID by a control plane can only be changed there: updating, rotating or deleting it is
  refused.

This needs a ThunderID release after 1.1.0 whose agent API has `POST /agents/{id}/client-secret/regenerate`. The provisioning
client needs the `system` scope.

## How Developers Use Key Managers

1. The developer creates an OAuth application directly in the key manager's own console (outside the portal) and obtains a client ID.
2. In the portal, the developer opens their application's **Manage Keys** view, picks a key manager, and pastes the client ID. The portal stores only the client ID — never a secret.
3. To get an access token, the developer clicks **Generate access token**, enters the client secret when prompted, and the portal proxies a `client_credentials` token request to the key manager's token endpoint. The secret is never stored.
4. The **cURL** tab shows the equivalent `curl` command so the developer can request tokens directly without going through the portal.

When an application is deleted, the portal removes the stored client ID mappings. It does not contact the key manager — the OAuth application itself is owned and managed there independently.
