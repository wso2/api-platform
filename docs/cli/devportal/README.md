# DevPortal CLI Reference

This guide covers the DevPortal-related commands currently implemented under `cli/src/cmd/devportal`.

Available command groups:

- `ap devportal`
- `ap devportal rest-api`
- `ap devportal org`
- `ap devportal api-key`
- `ap devportal application`
- `ap devportal subscription`
- `ap devportal sub-plan`

## Prerequisites

- Add at least one DevPortal configuration before using commands that contact a DevPortal server.
- DevPortal configurations are stored in the CLI config file managed by `ap devportal add`.
- Commands that use an active DevPortal resolve the platform first, then the active DevPortal under that platform.

## Authentication

Supported DevPortal auth types:

- `basic`
- `oauth`
- `api-key`

Environment variables override credentials stored in the CLI config.

| Auth type | Environment variables |
| --- | --- |
| `basic` | `WSO2AP_DEVPORTAL_USERNAME`, `WSO2AP_DEVPORTAL_PASSWORD` |
| `oauth` | `WSO2AP_DEVPORTAL_TOKEN` |
| `api-key` | `WSO2AP_DEVPORTAL_API_KEY` |

## Connection Notes

- Commands that call the DevPortal API support `--insecure` when certificate verification must be skipped for local or self-signed HTTPS endpoints.
- When a command accepts `--display-name` and `--platform`, it resolves the DevPortal explicitly.
- When `--display-name` is provided without `--platform`, the command looks in the `default` platform.
- When `--display-name` is not provided, the command uses the active DevPortal in the resolved platform.

## Commands

### `ap devportal add`

Adds a DevPortal configuration to the CLI config file.

```shell
ap devportal add --display-name <name> --server <server-url> --auth <basic|oauth|api-key> [--platform <platform>] [--no-interactive]
```

Examples:

```shell
ap devportal add
ap devportal add --display-name my-portal --server https://devportal.example.com --auth basic
ap devportal add --display-name my-portal --server https://devportal.example.com --auth oauth
ap devportal add --display-name my-portal --server https://devportal.example.com --auth api-key
ap devportal add --display-name my-portal --platform eu --server https://devportal.example.com --auth api-key --no-interactive
```

Notes:

- Interactive mode prompts for missing values.
- Supplying credentials as flags is supported, but interactive mode or environment variables are preferred.
- If credentials are omitted, runtime commands expect the corresponding environment variables.

### `ap devportal list`

Lists DevPortal configurations for a platform.

```shell
ap devportal list [--platform <platform>]
```

Example:

```shell
ap devportal list
ap devportal list --platform eu
```

Notes:

- If `--platform` is omitted, the current platform is used.
- The active DevPortal is marked in the output table.

### `ap devportal remove`

Removes a DevPortal configuration from a platform.

```shell
ap devportal remove --display-name <name> [--platform <platform>]
```

Example:

```shell
ap devportal remove --display-name my-portal
```

### `ap devportal use`

Sets the active DevPortal for a platform.

```shell
ap devportal use --display-name <name> [--platform <platform>]
```

Example:

```shell
ap devportal use --display-name my-portal
ap devportal use --display-name my-portal --platform eu
```

Notes:

- If `--platform` is omitted, the current platform is used.
- The command reports whether credentials will come from environment variables or the stored config.

### `ap devportal current`

Shows the active DevPortal for a platform.

```shell
ap devportal current [--platform <platform>]
```

Example:

```shell
ap devportal current
```

### `ap devportal health`

Calls the DevPortal health endpoint using the active DevPortal for the resolved platform.

```shell
ap devportal health [--platform <platform>]
```

Example:

```shell
ap devportal health
ap devportal health --platform eu
```

### `ap devportal build`

Builds DevPortal deployment artifacts from an API project.

```shell
ap devportal build [-f <api-project-directory>]
```

Examples:

```shell
ap devportal build
ap devportal build -f /path/to/project
```

Behavior:

- If `-f` is omitted, the current directory is treated as the API project root.
- The command expects an API project with a `.api-platform/config.yaml`.
- If `devportals` configuration is missing in the API project config, a default `devportal/` structure is created and added to the config.
- The `build/` directory is cleaned before new artifacts are written.
- One zip is generated per configured DevPortal entry.
- The zip uses the API Portal's artifact layout: the manifest is packed as `metadata.yaml`, the definition as `definition.yaml`, the docs folder as `docs/`, and the content folder as `web/` (which holds `api-content.md` or `api-content.hbs` and images).
- `--reference-id` sets `spec.referenceId` in the packed manifest. A manifest that still uses the older `spec.referenceID` key is packed with `spec.referenceId`, and a blank `spec.referenceId` is left out so the API keeps its current reference; the source file is not changed.

Generated artifact names:

- `default` DevPortal config: `build/devportal.zip`
- named DevPortal config: `build/devportal_<name>.zip`

## Apply Command

### `ap devportal apply`

**Creates** or **updates** a DevPortal resource from a **single file**, aligning with `ap gateway apply` and `ap ai-workspace apply`. Because a project can contain multiple DevPortal resources, you point `-f` at the **exact file** — a YAML CR or a built REST API artifact zip — not at the project directory.

```shell
ap devportal apply -f <file> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

The target endpoint is selected from the resource **kind**. For a YAML CR the top-level `kind` is read directly; for a `.zip` the `kind` is read from the artifact's top-level `metadata.yaml` (or `api.yaml`). The target organization is resolved server-side from the DevPortal credentials, so there is **no `--org` flag**.

For kinds that are addressable by their handle (`metadata.name`) and expose a `PUT` — `Organization` and `RestApi` — apply first **checks whether the resource exists** (`GET {resource}/{handle}`, like `ap gateway apply`) and then **updates** it (`PUT`, reported as `updated`) or **creates** it (`POST`, reported as `applied`). Subscription plans are sent to `PUT /subscription-plans`, which creates or updates each plan by `metadata.name`, so applying the same file again updates the plan.

| Kind (source) | Input | Create / update |
| --- | --- | --- |
| `Organization` (YAML CR) | `.yaml` | `GET /api/v0.9/organizations/{name}` → `PUT /api/v0.9/organizations/{name}` or `POST /api/v0.9/organizations` |
| `SubscriptionPlan` / `SubscriptionPlanList` (YAML CR) | `.yaml` | `PUT /api/v0.9/subscription-plans` (upsert; YAML in the `subscriptionPlan` multipart part) |
| `RestApi` (artifact `metadata.yaml`) | `.zip` | `GET /api/v0.9/apis/{name}` → `PUT /api/v0.9/apis/{name}` or `POST /api/v0.9/apis` |

Examples:

```shell

# Subscription plan(s) — single (kind: SubscriptionPlan) or bulk (kind: SubscriptionPlanList)
ap devportal apply -f sub_plan.yaml

# REST API from a built artifact zip (kind: RestApi read from metadata.yaml)
ap devportal apply -f build/devportal.zip

```

Notes:

- `--file` is required and must be an **exact file** (a `.yaml`/`.yml` CR or a `.zip` artifact), not a directory.
- A `RestApi` must be supplied as a built `.zip` (from `ap devportal build`); a CR must be supplied as YAML.
- On success it prints a `Status`/`Message`/`ID` summary — the message reports `applied` (created) or `updated` — followed by the server response body.
- This replaces the former `ap devportal org add`, `ap devportal sub-plan publish`, and `ap devportal rest-api publish` commands (which were create/publish-only).

## Application Commands

These commands manage DevPortal applications using the `/api/v0.9/applications` endpoints. The organization is resolved from the DevPortal credentials.

### `ap devportal application create`

Creates an application. Only `--name` is required; `--description` is optional. `--type` is deprecated and ignored, because the API Portal has no application type.

```shell
ap devportal application create --name <name> [--description <description>] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal application create --name "Weather App"
ap devportal application create --name "Weather App" --description "Calls the Weather APIs"
ap devportal application create --name "Weather App" --display-name my-portal --platform eu
```

Request body (`description` is sent as `""` when `--description` is not provided):

```json
{
  "displayName": "Weather App",
  "description": "Calls the Weather APIs"
}
```

### `ap devportal application get`

Lists applications in an organization, or retrieves a single application when `--app-id` is provided.

```shell
ap devportal application get [--app-id <app-id>] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal application get
ap devportal application get --app-id app_1
ap devportal application get --app-id app_1 --display-name my-portal --platform eu
```

### `ap devportal application update`

Updates an existing application. `--name` is required; `--description` is optional and replaces the current description, so leaving it out clears it. `--type` is deprecated and ignored. (`edit` is accepted as an alias.)

```shell
ap devportal application update --app-id <app-id> --name <name> [--description <description>] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal application update --app-id app_1 --name "Weather App"
ap devportal application update --app-id app_1 --name "Weather App" --description "Calls the Weather APIs"
```

### `ap devportal application delete`

Deletes an application by its application ID.

```shell
ap devportal application delete --app-id <app-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal application delete --app-id app_1
ap devportal application delete --app-id app_1 --display-name my-portal --platform eu
```

## Subscription Commands

These commands manage DevPortal platform subscriptions using the `/api/v0.9/subscriptions` endpoints. The organization is resolved from the DevPortal credentials.

### `ap devportal subscription create`

Creates a platform subscription. Only the API ID is required; the subscription plan and the subscription's name are optional. Every call creates a new subscription with its own token: you may hold several subscriptions to the same API and plan, and the name tells them apart. Names need not be unique. `--display-name` selects the DevPortal; it is not the subscription's name.

```shell
ap devportal subscription create --api-id <api-id> [--subscription-plan <plan-name>] [--subscription-name <name>] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal subscription create --api-id api_1
ap devportal subscription create --api-id api_1 --subscription-plan gold
ap devportal subscription create --api-id api_1 --subscription-plan gold --subscription-name "Mobile app"
ap devportal subscription create --api-id api_1 --subscription-plan gold --display-name my-portal --platform eu
```

Expected payload shape (`subscriptionPlanId` is omitted when `--subscription-plan` is not provided, and `name` when `--subscription-name` is not):

```json
{
  "artifactId": "api_1",
  "subscriptionPlanId": "gold",
  "name": "Mobile app"
}
```

### `ap devportal subscription edit`

Updates a platform subscription's status, its name, or both. Give at least one of `--status`, `--subscription-name` or `--clear-subscription-name`; the last two cannot be used together, and a blank `--subscription-name` is refused. A paid subscription's status cannot be changed, but it can be renamed.

```shell
ap devportal subscription edit --sub-id <subscription-id> [--status <status>] [--subscription-name <name> | --clear-subscription-name] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal subscription edit --sub-id sub_1 --status ACTIVE
ap devportal subscription edit --sub-id sub_1 --subscription-name "Mobile app (production)"
ap devportal subscription edit --sub-id sub_1 --clear-subscription-name
ap devportal subscription edit --sub-id sub_1 --status ACTIVE --display-name my-portal --platform eu
```

Expected payload shape (each field only when its flag is given; `--clear-subscription-name` sends `"name": null`):

```json
{
  "status": "ACTIVE",
  "name": "Mobile app (production)"
}
```

### `ap devportal subscription get`

Gets all platform subscriptions in an organization, or a single subscription when `--sub-id` is provided.

```shell
ap devportal subscription get [--sub-id <subscription-id>] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal subscription get
ap devportal subscription get --sub-id sub_1
ap devportal subscription get --sub-id sub_1 --display-name my-portal --platform eu
```

### `ap devportal subscription delete`

Deletes a platform subscription by ID.

```shell
ap devportal subscription delete --sub-id <subscription-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal subscription delete --sub-id sub_1
ap devportal subscription delete --sub-id sub_1 --display-name my-portal --platform eu
```

## REST API Commands

These commands manage API artifacts in a DevPortal organization.

### `ap devportal rest-api list`

Lists APIs in a DevPortal organization.

```shell
ap devportal rest-api list [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal rest-api list
ap devportal rest-api list --display-name my-portal --platform eu
```

Behavior:

- Prints a table with `ID`, `NAME`, `VERSION`, `TYPE`, and `STATUS`, reading every page of the list.
- Use the `ID` value from the table with `ap devportal rest-api get`.
- An error response from the DevPortal fails the command instead of printing an empty list.

### `ap devportal rest-api get`

Gets a single API artifact from a DevPortal organization.

```shell
ap devportal rest-api get --api-id <api-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal rest-api get --api-id api_1
ap devportal rest-api get --api-id api_1 --display-name my-portal --platform eu
```

### Publishing a REST API

A built REST API artifact zip is published with the unified [`ap devportal apply`](#ap-devportal-apply) command — `apply` reads `kind: RestApi` from the zip's `metadata.yaml` and routes it to the organization's `apis` endpoint:

```shell
ap devportal apply -f build/devportal.zip
```

Build the zip first with [`ap devportal build`](#ap-devportal-build). Use `ap devportal rest-api get`/`list`/`edit`/`delete` (below) to manage an already-published API.

### `ap devportal rest-api edit`

Updates an existing API artifact in a DevPortal organization.

```shell
ap devportal rest-api edit [--file <zip-path>] --api-id <api-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal rest-api edit --api-id api_1
ap devportal rest-api edit -f fooapi/build/devportal.zip --api-id api_1
ap devportal rest-api edit -f fooapi/build/devportal.zip --api-id api_1 --display-name my-portal --platform eu
```

Behavior:

- If `--file` is omitted, the command looks for `./devportal.zip` in the current directory.
- If neither `--file` nor `./devportal.zip` is available, the command returns an error.

### `ap devportal rest-api delete`

Deletes an API artifact from a DevPortal organization.

```shell
ap devportal rest-api delete --api-id <api-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal rest-api delete --api-id api_1
ap devportal rest-api delete --api-id api_1 --display-name my-portal --platform eu
```

Notes:

- An error response, such as `404` for an unknown ID or `409` while the API has active keys, fails the command.

## API Key Commands

These commands manage an API's keys using the `/api/v0.9/apis/{apiId}/api-keys` endpoints, so each one takes `--api-id`. The organization is resolved from the DevPortal credentials.

### `ap devportal api-key generate`

Generates an API key for an API. The plaintext secret is returned once in the response and is never persisted. Run without the required flags to be prompted interactively.

```shell
ap devportal api-key generate --api-id <api-id> --name <key-name> [--expires-at <expiry>] [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
# Provide everything via flags
ap devportal api-key generate --api-id api_1 --name weather_prod_key

# Add an expiry (ISO-8601 with timezone, epoch seconds, or epoch milliseconds)
ap devportal api-key generate --api-id api_1 --name weather_prod_key --expires-at 2026-12-31T23:59:59Z

# Interactive mode (prompts for any missing org/api-id/name/expiry)
ap devportal api-key generate

# Skip prompts and fail if a required flag is missing
ap devportal api-key generate --api-id api_1 --name weather_prod_key --no-interactive
```

Notes:

- `--name` is the API key name, sent as the key's `id`. It must match `^[a-z0-9][a-z0-9_-]{0,127}$` (lowercase letters, numbers, `_`, and `-`). The CLI validates this before sending the request.
- `--expires-at` is optional. Epoch seconds or milliseconds are sent as a number; any other value is sent as an ISO-8601 string.
- `generate` is the only API key command with interactive mode.

### `ap devportal api-key get`

Lists API keys for an API.

```shell
ap devportal api-key get --api-id <api-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal api-key get --api-id api_1
ap devportal api-key get --api-id api_1 --display-name my-portal --platform eu
```

### `ap devportal api-key regenerate`

Regenerates the secret for an existing API key. The old secret is invalidated at connected gateways and the new plaintext secret is returned once.

```shell
ap devportal api-key regenerate --api-id <api-id> --api-key-id <api-key-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal api-key regenerate --api-id api_1 --api-key-id key_1
ap devportal api-key regenerate --api-id api_1 --api-key-id key_1 --display-name my-portal --platform eu
```

### `ap devportal api-key revoke`

Revokes an existing API key. Connected gateways immediately reject requests carrying the revoked key.

```shell
ap devportal api-key revoke --api-id <api-id> --api-key-id <api-key-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal api-key revoke --api-id api_1 --api-key-id key_1
ap devportal api-key revoke --api-id api_1 --api-key-id key_1 --display-name my-portal --platform eu
```

## Subscription Plan Commands

These commands manage subscription plans using the `/api/v0.9/subscription-plans` endpoint. The organization is resolved from the DevPortal credentials.

### Publishing subscription plans

Subscription plans are published with the unified [`ap devportal apply`](#ap-devportal-apply) command from a YAML CR — either a single plan (`kind: SubscriptionPlan`) or a bulk list (`kind: SubscriptionPlanList` with an `items` array).

```shell
ap devportal apply -f sub_plan_gold.yaml     # single plan
ap devportal apply -f sub_plans.yaml         # bulk list
```

The CLI validates the CR locally before upload: `kind` must be `SubscriptionPlan` or `SubscriptionPlanList`, and each plan must have `metadata.name`. The older `SubscriptionPolicy` and `SubscriptionPolicyList` kinds are refused with a message naming the new kind. The DevPortal refuses a plan without `spec.displayName` with `400`.

Single plan CR shape (`sub_plan_gold.yaml`):

```yaml
apiVersion: devportal.api-platform.wso2.com/v1
kind: SubscriptionPlan
metadata:
  name: Gold
spec:
  displayName: Gold Plan
  billingPlan: FREE
  type: requestcount
  requestCount: 5000
  description: Allows 5000 requests per minute
  refId: cp-plan-gold           # optional external reference
```

Multiple plans in one file (`sub_plans.yaml`):

```yaml
apiVersion: devportal.api-platform.wso2.com/v1
kind: SubscriptionPlanList
items:
  - metadata:
      name: Gold
    spec:
      displayName: Gold Plan
      billingPlan: FREE
      type: requestcount
      requestCount: 5000
  - metadata:
      name: Unlimited
    spec:
      displayName: Unlimited
      billingPlan: FREE
      type: requestcount
      requestCount: -1
```

Notes:

- `type` accepts `requestcount` or `eventcount`. Use `-1` for an unlimited request/event count.

### `ap devportal sub-plan list`

Lists all subscription plans in an organization.

```shell
ap devportal sub-plan list [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal sub-plan list
ap devportal sub-plan list --display-name my-portal --platform eu
```

Notes:

- Calls `GET /api/v0.9/subscription-plans` (operationId `listSubscriptionPlans`).

### `ap devportal sub-plan get`

Gets a single subscription plan by its policy ID.

```shell
ap devportal sub-plan get --policy-id <policy-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal sub-plan get --policy-id plan_1
ap devportal sub-plan get --policy-id plan_1 --display-name my-portal --platform eu
```

Notes:

- The spec path parameter is `policyIdOrName`; this command always treats the supplied value as the policy ID.

### `ap devportal sub-plan delete`

Deletes a subscription plan by its policy ID.

```shell
ap devportal sub-plan delete --policy-id <policy-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal sub-plan delete --policy-id plan_1
ap devportal sub-plan delete --policy-id plan_1 --display-name my-portal --platform eu
```

Notes:

- The spec path parameter is `policyIdOrName`; this command always treats the supplied value as the policy ID.
- A successful delete returns `204 No Content`.
- Only a plan nothing uses can be deleted: a plan an API offers, or one with subscriptions, is refused with `409 PLAN_IN_USE`. Deprecate such a plan instead (`ap devportal sub-plan deprecate`).

### `ap devportal sub-plan deprecate`

Deprecates a subscription plan by its policy ID. A deprecated plan keeps its subscriptions, which keep working, but it can no longer be edited, subscribed to or newly offered by an API.

```shell
ap devportal sub-plan deprecate --policy-id <policy-id> [--display-name <devportal-name>] [--platform <platform>] [--insecure]
```

Examples:

```shell
ap devportal sub-plan deprecate --policy-id plan_1
ap devportal sub-plan deprecate --policy-id plan_1 --display-name my-portal --platform eu
```

Notes:

- Calls `POST /subscription-plans/deprecate` with `{"id": "<planId>"}`; a successful deprecation returns `204 No Content`, and deprecating a deprecated plan changes nothing.
- The plan's name stays taken: applying a plan with the same `metadata.name` again is refused (`409 PLAN_DEPRECATED`).
- A DevPortal from before plan deprecation has no deprecate endpoint and answers `404`.

## Related Commands

- `ap platform add`
- `ap platform use`
- `ap devportal use`
- `ap apiproject init`
