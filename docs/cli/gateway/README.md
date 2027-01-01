# Gateway CLI Reference

This guide covers the Gateway-related commands implemented under `cli/src/cmd/gateway`.

Available command groups:

- `ap gateway` — manage gateway connections (add, list, remove, use, current, health)
- `ap gateway apply` — create or update a resource from a file
- `ap gateway image` — build gateway images
- `ap gateway rest-api` — manage REST APIs on a gateway
- `ap gateway rest-api api-key` — manage API keys for a REST API
- `ap gateway graphql-api` — manage GraphQL APIs on a gateway
- `ap gateway graphql-api api-key` — manage API keys for a GraphQL API
- `ap gateway mcp` — manage MCP proxies on a gateway
- `ap gateway subscription-plan` — manage subscription plans on a gateway
- `ap gateway subscription` — manage subscriptions on a gateway

> **Note:** Each command supports the `--help` flag for detailed usage information.

The basic connection-management commands (`add`, `list`, `remove`, `use`, `current`, `health`) are documented in the [CLI reference](../reference.md). This guide focuses on the commands that operate against a gateway.

## Prerequisites

- You must first add and/or select a gateway in the CLI using the gateway connection commands (`ap gateway add` / `ap gateway use`). See the [CLI reference](../reference.md).
- Commands that contact a gateway resolve the platform first, then the gateway under that platform (see [Gateway selection](#gateway-selection)).
- Credentials for a gateway can come from either the gateway configuration (added with `ap gateway add`) or from environment variables. **Environment variables take precedence** over the stored configuration.

## Authentication

Supported gateway auth types:

- `none`
- `basic`
- `bearer`

Environment variables override credentials stored in the CLI config.

| Auth type | Environment variables |
| --- | --- |
| `none` | _(no credentials required)_ |
| `basic` | `WSO2AP_GW_USERNAME`, `WSO2AP_GW_PASSWORD` |
| `bearer` | `WSO2AP_GW_TOKEN` |

## Gateway selection

All commands that contact a gateway accept two optional selection flags:

- `--platform <platform>` — the platform to resolve. Defaults to the active platform.
- `--gateway <display-name>` — the gateway to use. Defaults to the active gateway for the resolved platform.

Resolution semantics:

- When neither flag is given, the command uses the **active gateway** in the **active platform**.
- When `--platform` is given without `--gateway`, the command uses the active gateway in that platform.
- When `--gateway` is given, the command uses that named gateway in the resolved platform.

> **Note:** The `health` command also routes to the gateway-controller admin API. When a gateway was added with a separate `--admin-server`, that URL is used for `health`; otherwise the management `--server` URL is reused.
> The admin server answers health requests from every client by default (`controller.health.allowed_clients`). If that list was narrowed, add the CLI host's address or network to it (for example with `APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS`) when the CLI runs on another host or reaches a container through a published port, or the command fails with status 403.

## Apply Command

### `ap gateway apply`

Creates or updates a gateway resource (REST API, GraphQL API, MCP proxy, LLM provider, LLM proxy, budget, Backend) from a YAML or JSON file. The command reads `kind` and `metadata.name` from the file, checks whether the resource already exists, and then creates (`POST`) or updates (`PUT`) it.

```shell
ap gateway apply --file <path> [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway apply --file petstore-api.yaml
ap gateway apply -f petstore-api.json
ap gateway apply -f mcp-proxy.yaml --platform eu --gateway prod
```

Notes:

- Supported kinds: `RestApi`, `Mcp`, `LlmProvider`, `LlmProxy`, `GraphQLApi`, `Budget`, and `Backend` (a gateway-wide Backend, sent to `/backends`).
- JSON input is converted to YAML before being sent.
- Ready-to-use sample CRs live in [`gateway/examples`](../../../gateway/examples): [`sample-echo-api.yaml`](../../../gateway/examples/sample-echo-api.yaml) and [`petstore-api.yaml`](../../../gateway/examples/petstore-api.yaml) (`RestApi`), [`mcp-proxy.yaml`](../../../gateway/examples/mcp-proxy.yaml) (`Mcp`), [`countries-graphql-api.yaml`](../../../gateway/examples/countries-graphql-api.yaml) and [`blog-graphql-api.yaml`](../../../gateway/examples/blog-graphql-api.yaml) (`GraphQLApi`), and [`budget.yaml`](../../../gateway/examples/budget.yaml) (`Budget`).

## REST API Commands

These commands manage REST APIs using the `/rest-apis` management endpoints. To create or update a REST API, use [`ap gateway apply`](#ap-gateway-apply) with a `kind: RestApi` file.

### `ap gateway rest-api list`

Lists REST APIs deployed on the gateway.

```shell
ap gateway rest-api list [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway rest-api list
ap gateway rest-api list --platform eu --gateway prod
```

Behavior:

- Prints a table with `ID`, `DISPLAY_NAME`, `VERSION`, `CONTEXT`, `STATE`, and `CREATED_AT`.

### `ap gateway rest-api get`

Retrieves a single REST API by ID, or by name and version.

```shell
ap gateway rest-api get --id <id> [--format <json|yaml>] [--platform <platform>] [--gateway <display-name>]
ap gateway rest-api get --display-name <name> --version <version> [--format <json|yaml>] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway rest-api get --id sample-1 --format yaml
ap gateway rest-api get --display-name "PetStore API" --version v1.0 --format json
```

Notes:

- `--display-name` here is the **API** name (not the gateway). When using `--display-name`, `--version` is required.
- `--format` defaults to `yaml`.

### `ap gateway rest-api delete`

Deletes a REST API by ID.

```shell
ap gateway rest-api delete --id <id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway rest-api delete --id sample-1
```

## API Key Commands

These commands manage API keys for a REST API using the `/rest-apis/{id}/api-keys` endpoints.

### `ap gateway rest-api api-key create`

Generates a new API key from an `ApiKey` custom resource file (YAML or JSON). The parent REST API is taken from `spec.parentRef.name` and the key name from `metadata.name`. The plaintext key is returned once in the response.

```shell
ap gateway rest-api api-key create --file <api-key.yaml> [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway rest-api api-key create -f api-key.yaml
ap gateway rest-api api-key create -f api-key.json --platform eu --gateway prod
```

`ApiKey` CR shape (`api-key.yaml`):

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: ApiKey
metadata:
  name: petstore-key-acme
spec:
  parentRef:
    kind: RestApi
    name: petstore-api-v1.0
  expiresIn:
    duration: 30
    unit: days
```

Notes:

- `metadata.name` becomes the API key name.
- `spec.parentRef.kind` must be `RestApi` (or omitted) for this command.
- All other `spec` fields (e.g. `apiKey`, `expiresIn`, `expiresAt`) are forwarded as the request body.
- Sample CR: [`gateway/examples/api-key.yaml`](../../../gateway/examples/api-key.yaml).

### `ap gateway rest-api api-key list`

Lists API keys for a REST API.

```shell
ap gateway rest-api api-key list --id <rest-api-id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway rest-api api-key list --id reading-list-api-v1.0
```

Behavior:

- Prints a table with `NAME`, `DISPLAY_NAME`, `API_ID`, `STATUS`, `CREATED_AT`, and `EXPIRES_AT`. The plaintext key value is only returned by `create`/`regenerate`.

### `ap gateway rest-api api-key regenerate`

Regenerates an API key value, replacing the previous one. The new plaintext key is returned once.

```shell
ap gateway rest-api api-key regenerate --id <rest-api-id> --key-name <name> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway rest-api api-key regenerate --id reading-list-api-v1.0 --key-name my-production-key
```

### `ap gateway rest-api api-key update`

Updates an existing API key with a new name.

```shell
ap gateway rest-api api-key update --id <rest-api-id> --key-name <current-name> --name <new-name> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway rest-api api-key update --id reading-list-api-v1.0 --key-name old-key-name --name new-key-name
```

### `ap gateway rest-api api-key revoke`

Revokes an API key so it can no longer be used for authentication.

```shell
ap gateway rest-api api-key revoke --id <rest-api-id> --key-name <name> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway rest-api api-key revoke --id reading-list-api-v1.0 --key-name my-production-key
```

## GraphQL API Commands

These commands manage GraphQL APIs using the `/graphql-apis` management endpoints. To create or update a GraphQL API, use [`ap gateway apply`](#ap-gateway-apply) with a `kind: GraphQLApi` file.

### `ap gateway graphql-api list`

Lists GraphQL APIs deployed on the gateway.

```shell
ap gateway graphql-api list [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway graphql-api list
ap gateway graphql-api list --platform eu --gateway prod
```

Behavior:

- Prints a table with `ID`, `DISPLAY_NAME`, `VERSION`, `CONTEXT`, `STATE`, and `CREATED_AT`.

### `ap gateway graphql-api get`

Retrieves a single GraphQL API by ID, or by name and version.

```shell
ap gateway graphql-api get --id <id> [--format <json|yaml>] [--platform <platform>] [--gateway <display-name>]
ap gateway graphql-api get --display-name <name> --version <version> [--format <json|yaml>] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway graphql-api get --id countries-graphql-api --format yaml
ap gateway graphql-api get --display-name "Countries GraphQL API" --version v1.0 --format json
```

Notes:

- `--display-name` here is the **API** name (not the gateway). When using `--display-name`, `--version` is required.
- `--format` defaults to `yaml`.

### `ap gateway graphql-api delete`

Deletes a GraphQL API by ID.

```shell
ap gateway graphql-api delete --id <id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway graphql-api delete --id countries-graphql-api
```

## GraphQL API Key Commands

These commands manage API keys for a GraphQL API using the `/graphql-apis/{id}/api-keys` endpoints. Unlike REST API keys, `create` and `update` take explicit flags rather than a `ApiKey` custom resource file.

### `ap gateway graphql-api api-key create`

Generates a new API key for a GraphQL API directly from flags — there is no CR file for this command. `--name` is optional (the server generates a unique name if omitted); `--expires-in-duration` and `--expires-in-unit` must be supplied together to set an expiry, or omitted together for a key that never expires. The plaintext key is returned once in the response.

```shell
ap gateway graphql-api api-key create --id <graphql-api-id> [--name <name>] [--expires-in-duration <n> --expires-in-unit <seconds|minutes|hours|days|weeks|months>] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway graphql-api api-key create --id countries-graphql-api
ap gateway graphql-api api-key create --id countries-graphql-api --name my-production-key --expires-in-duration 30 --expires-in-unit days
```

### `ap gateway graphql-api api-key list`

Lists API keys for a GraphQL API.

```shell
ap gateway graphql-api api-key list --id <graphql-api-id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway graphql-api api-key list --id countries-graphql-api
```

Behavior:

- Prints a table with `NAME`, `DISPLAY_NAME`, `API_ID`, `STATUS`, `CREATED_AT`, and `EXPIRES_AT`. The plaintext key value is only returned by `create`/`regenerate`.

### `ap gateway graphql-api api-key regenerate`

Regenerates an API key value, replacing the previous one. The new plaintext key is returned once.

```shell
ap gateway graphql-api api-key regenerate --id <graphql-api-id> --key-name <name> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway graphql-api api-key regenerate --id countries-graphql-api --key-name my-production-key
```

### `ap gateway graphql-api api-key update`

Replaces an existing API key's **secret value** with a custom plain-text value (minimum 36 characters) instead of an auto-generated one. It is hashed before storage; the plaintext is not echoed back. If `--api-key` is omitted, you are prompted for it securely instead of passing it on the command line.

```shell
ap gateway graphql-api api-key update --id <graphql-api-id> --key-name <name> [--api-key <36+ character value>] [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway graphql-api api-key update --id countries-graphql-api --key-name my-production-key
```

### `ap gateway graphql-api api-key revoke`

Revokes an API key so it can no longer be used for authentication.

```shell
ap gateway graphql-api api-key revoke --id <graphql-api-id> --key-name <name> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway graphql-api api-key revoke --id countries-graphql-api --key-name my-production-key
```

## MCP Commands

These commands manage MCP proxies using the `/mcp-proxies` management endpoints. To create or update an MCP proxy, use [`ap gateway apply`](#ap-gateway-apply) with a `kind: Mcp` file.

### `ap gateway mcp list`

Lists MCP proxies deployed on the gateway.

```shell
ap gateway mcp list [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway mcp list
```

Behavior:

- Prints a table with `ID`, `DISPLAY_NAME`, `VERSION`, `CONTEXT`, `STATE`, and `CREATED_AT`.

### `ap gateway mcp get`

Retrieves a single MCP proxy by ID, or by name and version.

```shell
ap gateway mcp get --id <id> [--format <json|yaml>] [--platform <platform>] [--gateway <display-name>]
ap gateway mcp get --display-name <name> --version <version> [--format <json|yaml>] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway mcp get --id sample-id --format json
ap gateway mcp get --display-name my-mcp --version 1.0.0 --format json
```

### `ap gateway mcp delete`

Deletes an MCP proxy by ID.

```shell
ap gateway mcp delete --id <id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway mcp delete --id sample-id
```

### `ap gateway mcp generate`

Generates an MCP configuration from a running MCP server. This command talks to the MCP server URL directly and does not require an active gateway.

```shell
ap gateway mcp generate --server <server> [--output <path>] [--header "Name: Value"]
```

Example:

```shell
ap gateway mcp generate --server http://localhost:3001/mcp --output target
```

## Subscription Plan Commands

These commands manage subscription plans using the `/subscription-plans` management endpoints. A subscription plan defines rate limits and access tiers for API subscriptions. Its limits are its `conditions`: at most 20, with at most one of each built-in type (`request-count`, `tool-call-count`, `token-count`) and custom conditions for the rest.

### `ap gateway subscription-plan create`

Creates a subscription plan from a `SubscriptionPlan` custom resource file (YAML or JSON). The resource `spec` is sent to the gateway management API.

```shell
ap gateway subscription-plan create --file <subscription-plan.yaml> [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway subscription-plan create -f subscription-plan.yaml
ap gateway subscription-plan create -f subscription-plan.json --platform eu --gateway prod
```

`SubscriptionPlan` CR shape (`subscription-plan.yaml`):

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: bronze-1k-per-min
spec:
  planName: Bronze
  status: ACTIVE
  conditions:
    - type: request-count
      params:
        limits:
          - { count: 1000, timeAmount: 1, timeUnit: MINUTE }
          - { count: 50000, timeAmount: 1, timeUnit: DAY }
        onExceed: reject
    - type: tool-call-count
      params:
        limits:
          - { count: 100, timeAmount: 1, timeUnit: HOUR }
```

Notes:

- `spec.planName` is required.
- A built-in condition's `params` hold its `limits`: 1 to 10 windows of `count`, `timeAmount` (default `1`), and `timeUnit` (`MINUTE`, `HOUR`, `DAY`, or `MONTH`), each window of a different length. `onExceed` is `reject` (the default) or `allow`, which lets requests over the limit through. A `token-count` condition also has a `tokenType`: `total` (the default), `prompt`, or `completion`. A `custom` condition has an `id` of its own and key-value pairs as `params`.
- The older `throttleLimitCount` / `throttleLimitUnit` (`Min`, `Hour`, `Day`, or `Month`) and `stopOnQuotaReach` fields still work and set the plan's `request-count` condition. Send them or `conditions`, not both; the CLI refuses both before calling the gateway.
- The `spec` fields are forwarded as the request body; `metadata.name` is the local CR handle.
- Sample CR: [`gateway/examples/subscription-plan.yaml`](../../../gateway/examples/subscription-plan.yaml).

### `ap gateway subscription-plan list`

Lists subscription plans on the gateway.

```shell
ap gateway subscription-plan list [--platform <platform>] [--gateway <display-name>]
```

Behavior:

- Prints a table with `ID`, `PLAN_NAME`, `BILLING_PLAN`, `THROTTLE_LIMIT`, `STATUS`, `CREATED_AT`, and `CONDITIONS`.
- `THROTTLE_LIMIT` shows the plan's `throttleLimitCount` and `throttleLimitUnit`, as before. On a plan with conditions
  this is a single window derived from the request-count condition, so it can be empty or show less than the plan enforces.
- `CONDITIONS` lists each condition with its limits, for example
  `requests 1000/minute, 50000/day; tool-calls 100/hour (allow); quota (custom)`, where `(allow)` marks a limit whose
  `onExceed` is `allow`. Use `get` to see a condition's full `params`. The column is empty on a gateway controller from
  before plan conditions.

### `ap gateway subscription-plan get`

Gets a subscription plan by ID.

```shell
ap gateway subscription-plan get --id <plan-id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway subscription-plan get --id gold-plan
```

### `ap gateway subscription-plan update`

Updates a subscription plan. Only the fields you provide are sent, so partial updates are supported.

```shell
ap gateway subscription-plan update --id <plan-id> \
  [--file <subscription-plan.yaml>] \
  [--plan-name <name>] [--billing-plan <plan>] [--stop-on-quota-reach] \
  [--throttle-limit-count <count>] [--throttle-limit-unit <Min|Hour|Day|Month>] \
  [--expiry-time <iso-8601>] [--status <ACTIVE|INACTIVE>] \
  [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway subscription-plan update --id gold-plan --file subscription-plan.yaml
ap gateway subscription-plan update --id gold-plan --throttle-limit-count 2000 --throttle-limit-unit Hour
ap gateway subscription-plan update --id gold-plan --status INACTIVE
```

Notes:

- `--file` takes a `SubscriptionPlan` CR (the same shape as `create`) and sends its `spec` fields. Flags given with it override the file's fields.
- `conditions` from the file replace all of the plan's conditions; `conditions: []` removes them all.
- `--throttle-limit-count` with `--throttle-limit-unit` replace the plan's `request-count` condition with that one window: the
  condition's other windows are dropped. Its other conditions stay. To keep several request windows, send `conditions` instead.
- `conditions` cannot be sent with the throttle limit fields or `stopOnQuotaReach`; the CLI refuses that before calling the gateway.
- When the gateway refuses a plan, the CLI shows the gateway's message.
- A gateway controller from before plan conditions ignores `conditions`. Before `create` or `update` sends conditions, the
  CLI reads the plan (or the plan list). When that read shows the gateway can't take conditions, the CLI stops without
  sending anything. When the read can't tell, because the gateway has no plans yet or the read fails, the CLI sends the
  request and checks the response:
  - `create`: when the plan comes back without its conditions, the CLI deletes the plan it just created and fails.
  - `update`: when the plan comes back without its conditions, the gateway has already applied the request's other
    fields, such as the name or status. The CLI fails and says the conditions are unchanged.

  `conditions: []` is sent as usual. Set the request limit with the throttle limit fields on such a gateway.

### `ap gateway subscription-plan delete`

Deletes a subscription plan by ID.

```shell
ap gateway subscription-plan delete --id <plan-id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway subscription-plan delete --id gold-plan
```

## Subscription Commands

These commands manage subscriptions using the `/subscriptions` management endpoints. A subscription binds an application to a REST API under a subscription plan.

### `ap gateway subscription create`

Creates a subscription from a `Subscription` custom resource file (YAML or JSON). The resource `spec` is sent to the gateway management API.

```shell
ap gateway subscription create --file <subscription.yaml> [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway subscription create -f subscription.yaml
ap gateway subscription create -f subscription.json --platform eu --gateway prod
```

`Subscription` CR shape (`subscription.yaml`):

```yaml
apiVersion: gateway.api-platform.wso2.com/v1
kind: Subscription
metadata:
  name: petstore-acme-bronze
spec:
  externalRefId: acme-petstore-sub-01   # optional
  apiId: petstore-api-v1.0
  subscriptionPlanId: bronze-1k-per-min
  status: ACTIVE
  subscriptionToken: a-strong-token-of-at-least-36-characters
```

Notes:

- `spec.apiId` is required.
- `spec.externalRefId` is optional. When set, the gateway uses it as the subscription ID instead of generating one, so you can `get`, `update` and `delete` the subscription by your own ID. It must be 1-64 characters of letters, digits, `.`, `_` or `-`, start with a letter or digit, and be unique on the gateway.
- `spec.subscriptionToken` must be a plain string. Secret references (`valueFrom`) are an operator-only feature and are not resolved by the CLI.
- Sample CR: [`gateway/examples/subscription.yaml`](../../../gateway/examples/subscription.yaml).

### `ap gateway subscription list`

Lists subscriptions on the gateway, with optional filtering.

```shell
ap gateway subscription list [--api-id <id>] [--application-id <id>] [--status <ACTIVE|INACTIVE|REVOKED>] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway subscription list
ap gateway subscription list --api-id reading-list-api-v1.0 --status ACTIVE
```

Behavior:

- Prints a table with `ID`, `API_ID`, `APPLICATION_ID`, `PLAN_ID`, `STATUS`, and `CREATED_AT`.

### `ap gateway subscription get`

Gets a subscription by ID.

```shell
ap gateway subscription get --id <subscription-id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway subscription get --id sub-1
```

### `ap gateway subscription update`

Updates a subscription in place. Only the fields you pass are changed.

```shell
ap gateway subscription update --id <subscription-id> \
  [--status <ACTIVE|INACTIVE|REVOKED>] \
  [--subscription-plan-id <plan-id> | --clear-subscription-plan] \
  [--rotate-token | --subscription-token <token>] \
  [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway subscription update --id sub-1 --status REVOKED
ap gateway subscription update --id sub-1 --subscription-plan-id gold-plan-id
ap gateway subscription update --id sub-1 --clear-subscription-plan
ap gateway subscription update --id sub-1 --rotate-token
```

Notes:

- Pass at least one of `--status`, `--subscription-plan-id`, `--clear-subscription-plan`, `--rotate-token` or `--subscription-token`.
- The new plan must exist, be `ACTIVE` and be enabled for the subscribed API.
- `--rotate-token` prompts for the new token with hidden input. `--subscription-token` takes it on the command line, where it can end up in shell history, so it isn't recommended. The previous token stops working as soon as the update succeeds, and the token is never returned.
- The gateway rejects a token that another subscription on the same API already uses (`409`).

### `ap gateway subscription delete`

Deletes a subscription by ID.

```shell
ap gateway subscription delete --id <subscription-id> [--platform <platform>] [--gateway <display-name>]
```

Example:

```shell
ap gateway subscription delete --id sub-1
```

## Budget Commands

These commands manage AI cost budgets using the `/budgets` management endpoints. The gateway needs budgets turned on (`[ai_cost.budgets] enabled = true`); see [AI cost management](../../gateway/ai-cost-management.md). Create or update a budget with `ap gateway apply --file <budget.yaml>`.

### `ap gateway budget list`

Lists budgets on the gateway.

```shell
ap gateway budget list [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway budget list
ap gateway budget list --platform eu --gateway prod
```

Behavior:

- Prints a table with `ID`, `AMOUNT_USD`, `PERIOD`, `ACTION`, `SPLIT_BY`, `STATUS`, and `SPENT_USD` (the current period).
- For a budget with `splitBy`, `AMOUNT_USD` is the limit of each value and `SPENT_USD` is the total of all of them; `ap gateway budget usage` shows each one.

### `ap gateway budget get`

Gets a budget by ID, without its `status` block, so the output can be applied again.

```shell
ap gateway budget get --id <budget-id> [--format yaml|json] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway budget get --id openai-daily
ap gateway budget get --id openai-daily --format json
```

### `ap gateway budget usage`

Shows what a budget has spent in its current period, one entry for each value its limit is split by.

```shell
ap gateway budget usage --id <budget-id> [--limit <number>] [--offset <number>] [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway budget usage --id openai-daily
ap gateway budget usage --id per-key-daily --limit 100 --offset 100
```

Notes:

- The gateway returns 20 entries by default, and at most 100.

### `ap gateway budget delete`

Deletes a budget by ID.

```shell
ap gateway budget delete --id <budget-id> [--platform <platform>] [--gateway <display-name>]
```

Examples:

```shell
ap gateway budget delete --id openai-daily
```

## Image Commands

### `ap gateway image build`

Builds a gateway image from a gateway project directory.

```shell
ap gateway image build \
  [--name <gateway-name>] \
  [--path <gateway-project-dir>] \
  [--repository <image-repository>] \
  [--push] \
  [--no-cache] \
  [--platform <platform>] \
  [--output-dir <output-dir>] \
  [--netrc <file> | --git-credential <host>=<username>:<ENV_VAR> ...] \
  [--go-env <KEY>[=<VALUE>] ...] \
  [--fetch-timeout <duration>] \
  [--container-engine <docker|podman|buildah>]
```

Example:

```shell
ap gateway image build
```

The gateway version, the base images, and the policies come from `build.yaml`. The flags control the rest of the build:

| Flag | Default | Description |
| --- | --- | --- |
| `--name` | Name of the directory that contains `build.yaml` | Gateway name, used in the image names. |
| `--path`, `-p` | Current directory | Directory that contains `build.yaml`. |
| `--repository` | `ghcr.io/wso2/api-platform` | Repository for the built images. Set it to a repository you can push to when you use `--push` or `--platform`. |
| `--push` | `false` | Pushes the images to the repository after the build. |
| `--no-cache` | `false` | Builds the images without the container engine's build cache. |
| `--platform` | _(none)_ | Builds the images for this platform, such as `linux/amd64`, and always pushes them. See [Target architecture](#target-architecture). |
| `--output-dir` | _(none)_ | Copies the gateway builder output, including the compiled `policy-engine` binary, to this directory. |
| `--container-engine` | `$AP_CONTAINER_ENGINE`, else `docker` | Container engine for the build: `docker`, `podman` or `buildah`. |
| `--netrc` | _(none)_ | netrc file with credentials for private Go module hosts and proxies. Can't be combined with `--git-credential`. |
| `--git-credential` | _(none)_ | Credentials for one private Go module host, as `<host>=<username>:<ENV_VAR>`. Repeat it for more hosts. |
| `--go-env` | _(none)_ | Go module setting for the gateway builder, as `KEY=VALUE`, or `KEY` to copy it from your environment. Repeatable. |
| `--fetch-timeout` | 5 minutes | How long to wait for each `gomodule` policy to download, for example `10m`. |

Behavior:

- Builds `<repository>/<name>-gateway-runtime:<version>` and `<repository>/<name>-gateway-controller:<version>`, where `<version>` is `gateway.version` from `build.yaml`.
- Writes `build-manifest.yaml` next to `build.yaml`, recording the resolved policy versions. If the file can't be written, the command prints a warning and the build still succeeds.

Notes:

- `--platform` here is the target platform of the images. It is unrelated to the `--platform` flag of the other gateway commands, which selects an API Platform, and `image build` doesn't contact a gateway.
- For policies in private Go module repositories, see [Policies from Private Go Module Repositories](../customizing-gateway-policies.md#policies-from-private-go-module-repositories).

#### Target architecture

The build runs in two stages:

1. The CLI runs the gateway builder image as a container with the selected container engine. The gateway builder compiles the `policy-engine` binary with the policies in `build.yaml`, for the architecture that the container runs on.
2. The CLI builds the gateway runtime and gateway controller images from the gateway builder output.

`--platform` applies only to the second stage. The CLI doesn't pass a platform to the gateway builder, so the container engine runs it for the build machine's architecture. With Docker, `DOCKER_DEFAULT_PLATFORM` sets another platform. `policy-engine` is architecture-specific: if its architecture doesn't match the image platform, the gateway runtime fails to start with `Exec format error`. Native code in a local (`filePath`) Python policy is architecture-specific too. The gateway builder copies the policy's files unchanged, so a prebuilt `.so` file keeps the architecture it was built for and must match the image platform. For a local Python package policy, the gateway builder runs `pip wheel`, so extensions it compiles from source match the gateway builder's architecture. The packages in a Python policy's `requirements.txt` are installed during the image build, for the image platform. The gateway builder, gateway runtime, and gateway controller images support `linux/amd64` and `linux/arm64`.

- **Build for the build machine's architecture:** omit `--platform` and `DOCKER_DEFAULT_PLATFORM`. The images are in the container engine's local image store, and `--push` pushes them after the build. An AMD64 (x86-64) CI/CD agent therefore builds `linux/amd64` images; `uname -m` prints `x86_64` on AMD64 and `aarch64` on ARM64.
- **Build for another architecture:** with Docker, set `DOCKER_DEFAULT_PLATFORM` to the target platform. Docker then runs the gateway builder and builds the images for that platform under emulation, which takes longer. Docker Desktop includes emulation; on Linux, install QEMU as described in [Docker multi-platform builds](https://docs.docker.com/build/building/multi-platform/). For example, on an Apple silicon Mac:

    ```shell
    DOCKER_DEFAULT_PLATFORM=linux/amd64 ap gateway image build \
      --repository <image-repository> \
      --push
    ```

    If the pipeline can run on agents of different architectures, set the variable on the build step. On an agent that already matches the target platform, it has no effect.

    `DOCKER_DEFAULT_PLATFORM` is a Docker setting. With Podman and Buildah, build on a machine or CI/CD agent of the target architecture.
- **`--platform`:** doesn't change the architecture of `policy-engine`. Use it for the build machine's architecture, or with Docker together with `DOCKER_DEFAULT_PLATFORM` set to the same value. With `--platform`:
    - Docker builds with `docker buildx`, which the CLI requires. Podman and Buildah build a manifest list, push it, and then remove the local list and its images;
    - the images are always pushed, even without `--push`. Podman and Buildah don't keep them in the local image store, and with Docker it depends on the buildx driver, so don't rely on a local copy. Log in to the registry first (`docker login`, `podman login` or `buildah login`) and set `--repository` to a repository you can push to;
    - specify one platform per run. The gateway builder compiles one `policy-engine` binary, so a list such as `linux/amd64,linux/arm64` produces at least one image that fails to start. To build for both, run the command once per platform with a different `--name`.
- **Check the result:** add `--output-dir <output-dir>`, then run `file <output-dir>/gateway-runtime/policy-engine`. It reports `x86-64` for `linux/amd64` and `ARM aarch64` for `linux/arm64`. If a local Python policy contains native extensions, also run `file` on its `.so` files under `<output-dir>/gateway-runtime/python-executor/policies/`.

For the `build.yaml` format and the policy types, see [Customizing the gateway by adding and removing policies](../customizing-gateway-policies.md).

## Related Commands

- `ap gateway add`
- `ap gateway use`
- `ap gateway current`
- `ap platform use`
