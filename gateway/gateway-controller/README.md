# Gateway-Controller

The Gateway-Controller is the xDS control plane that manages API configurations and dynamically configures the Router (Envoy Proxy).

## Features

- **REST API**: Submit, update, delete, and query API configurations via HTTP
- **Validation**: Comprehensive validation with field-level error messages
- **Persistence**: Embedded SQLite database for configuration storage
- **In-Memory Cache**: Fast access with thread-safe operations
- **xDS Server**: gRPC server implementing xDS State-of-the-World protocol to serve Envoy
- **Zero-Downtime Updates**: Configuration changes applied without dropping connections (restarts)

## Architecture

```
REST API (Port 9090)
      ↓
  Validation
      ↓
Persistence (SQLite) + In-Memory Cache
      ↓
  xDS Translator
      ↓
xDS gRPC Server (Port 18000)
      ↓
  Router (Envoy)
```

## Building

### Prerequisites

- Go 1.26.11+
- Make
- Docker buildx
   - brew install docker-buildx
   - mkdir -p ~/.docker/cli-plugins  
   - ln -sfn /opt/homebrew/opt/docker-buildx/bin/docker-buildx ~/.docker/cli-plugins/docker-buildx  
   - docker buildx version # 

### Build from Source

```bash
# Generate API code from OpenAPI spec
make generate

# Build binary
make build

# Run tests
make test

# Build Docker image
make docker
```

## Running

### Local Development

```bash
# Run with default settings
make run

# Or run the binary directly
./bin/controller
```

### Docker

```bash
docker run -p 9090:9090 -p 18000:18000 \
  -v $(pwd)/data:/data \
  wso2/gateway-controller:latest
```

## Configuration

The Gateway-Controller is configured from a TOML config file (`--config <path>`, default
`/etc/gateway-controller/config.toml`) layered over built-in defaults.

Priority: **Config file > Defaults.** Environment variables do **not** override config keys
directly. An environment value reaches a setting only through an explicit `{{ env "NAME" }}`
interpolation token in the config file (see [Environment values via interpolation](#environment-values-via-interpolation)).

### Configuration File

Create a `config.yaml` file (default location: `/etc/gateway-controller/config.yaml`):

```yaml
# Server configuration
server:
  api_port: 9090          # REST API port
  xds_port: 18000         # xDS gRPC server port
  shutdown_timeout: 15s   # Graceful shutdown timeout

# Storage configuration
storage:
  type: sqlite            # "sqlite", "postgres"
  sqlite:
    path: ./data/gateway.db  # SQLite database file path
  postgres:               # Used when type=postgres
    host: localhost
    port: 5432
    database: gateway
    user: gateway
    password: ""
    sslmode: require      # disable, require, verify-ca, verify-full
    connect_timeout: 5s
    max_open_conns: 25
    max_idle_conns: 5
    conn_max_lifetime: 30m
    conn_max_idle_time: 5m
    application_name: gateway-controller

# Router (Envoy) configuration
router:
  access_logs:
    enabled: true         # Enable/disable access logs
    format: json          # "json" or "text"
  listener_port: 8080     # Envoy proxy port

# Logging configuration
logging:
  level: info             # "debug", "info", "warn", "error"
  format: json            # "json" or "text"
```

### Command-Line Flags

```bash
# Specify custom config file location
./bin/controller --config /path/to/config.yaml
```

### Environment values via interpolation

There is **no `APIP_GW_` prefix auto-override.** An environment variable affects configuration only
when the config file references it with a `{{ env "NAME" "default" }}` token, resolved at startup via
`os.LookupEnv`. A missing or empty variable falls back to the token's default; a bare token with no
default fails startup. Secrets can instead be read from a mounted file with `{{ file "PATH" }}`
(restricted to an allowlist of directories, overridable with `APIP_CONFIG_FILE_SOURCE_ALLOWLIST`).

`APIP_GW_...` is just a naming convention for the token argument (mirrors platform-api's `APIP_CP_`).
The shipped `configs/config.toml` and `configs/config-template.toml` already carry tokens for the
common settings:

```toml
[controller.storage]
type = '{{ env "APIP_GW_CONTROLLER_STORAGE_TYPE" "sqlite" }}'

[controller.storage.sqlite]
path = '{{ env "APIP_GW_CONTROLLER_STORAGE_SQLITE_PATH" "./data/gateway.db" }}'

[controller.storage.database]
dsn = '{{ env "APIP_GW_CONTROLLER_STORAGE_DATABASE_DSN" "" }}'   # SQL Server (type = "sqlserver")

[controller.controlplane]
host  = '{{ env "APIP_GW_CONTROLLER_CONTROLPLANE_HOST" "" }}'
token = '{{ env "APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN" "" }}'

[controller.logging]
level = '{{ env "APIP_GW_CONTROLLER_LOGGING_LEVEL" "info" }}'
```

Deliver the values with docker-compose `env_file: ./api-platform.env` (recommended); a
`docker compose --env-file api-platform.env up` at the CLI also works. Generate `api-platform.env`
with `./scripts/setup.sh` (or create it by hand) and edit it:

```bash
# api-platform.env
APIP_GW_CONTROLLER_STORAGE_TYPE=sqlserver
APIP_GW_CONTROLLER_STORAGE_DATABASE_DSN=sqlserver://sa:secret@sqlserver:1433?database=gateway&encrypt=disable
APIP_GW_CONTROLLER_CONTROLPLANE_HOST=connect.example.com:9243
APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN=<registration-token>
APIP_GW_CONTROLLER_LOGGING_LEVEL=debug
APIP_GW_CONTROLLER_AUTH_BASIC_ADMIN_USERNAME=admin
APIP_GW_CONTROLLER_AUTH_BASIC_ADMIN_PASSWORD_HASH=<bcrypt-hash-of-the-admin-password>
```

> When delivering the bcrypt hash through docker-compose, use `env_file` with `format: raw` (as the
> shipped composes do) so the `$` characters in the hash are not treated as compose interpolation.

To configure a key that has no token in the shipped config, add the `{{ env }}` token to your
config file for that key, or set the value in the file directly.

### Configuration Modes

#### Persistent Mode with SQLite (Default)
Use SQLite database for persistence across restarts:

```yaml
storage:
  type: sqlite
  sqlite:
    path: ./data/gateway.db
```

#### Persistent Mode with PostgreSQL
Use an external PostgreSQL server for persistence:

```yaml
storage:
  type: postgres
  postgres:
    host: postgres.example.internal
    port: 5432
    database: gateway
    user: gateway
    password: ${DB_PASSWORD}
    sslmode: require
    connect_timeout: 5s
    max_open_conns: 25
    max_idle_conns: 5
    conn_max_lifetime: 30m
    conn_max_idle_time: 5m
    application_name: gateway-controller
```

#### Persistent Mode with SQL Server
Use an external SQL Server instance for persistence:

```yaml
storage:
  type: sqlserver
  database:
    driver: sqlserver
    host: sqlserver.example.internal
    port: 1433
    database: gateway
    user: gateway
    password: ${DB_PASSWORD}
    connect_timeout: 5s
    max_open_conns: 25
    max_idle_conns: 5
    conn_max_lifetime: 30m
    conn_max_idle_time: 5m
    application_name: gateway-controller
    options:
      encrypt: disable
      trust_server_certificate: "true"
```

#### Memory-Only Mode
No persistent storage (useful for testing):

```yaml
storage:
  type: memory
```

### Access Logs

#### JSON Format (Default)
Structured logs for aggregation:

```yaml
router:
  access_logs:
    enabled: true
    format: json
```

Example output:
```json
{"start_time":"2025-10-12T15:45:00Z","method":"GET","path":"/weather/US/Seattle","response_code":200,"duration":125}
```

#### Text Format
Human-readable format:

```yaml
router:
  access_logs:
    enabled: true
    format: text
```

Example output:
```
[2025-10-12T15:45:00Z] "GET /weather/US/Seattle HTTP/1.1" 200 - 512 1024 125 "10.0.0.1" "curl/7.68.0"
```

#### Disable Access Logs
For performance or privacy:

```yaml
router:
  access_logs:
    enabled: false
```

### Example Configurations

See `config/` directory for examples:
- `config.yaml` - Default production configuration
- `config-memory-only.yaml` - Testing/development configuration

## API Reference

The Gateway-Controller exposes two REST API surfaces:

- **Management API** — for managing APIs, subscriptions, certificates, secrets, LLM proxies, etc.
- **Admin API** — for operational endpoints such as health and config dump.

### Base URLs

```
Management API: http://localhost:9090/api/management/v0.9
Admin API:      http://localhost:9092/api/admin/v0.9
```

The paths shown in the examples below are relative to these base URLs.

### Authentication

The Management API is protected by HTTP basic auth (see [authentication.md](./authentication.md)). Use the
admin credential provisioned by `scripts/setup.sh` — the username defaults to `admin` and the password is
the one setup.sh printed. Export them once and pass with `curl -u`:

```bash
export ADMIN_USERNAME=admin
export ADMIN_PASSWORD='<the password scripts/setup.sh printed>'
# then, on each management call:
#   curl -u "$ADMIN_USERNAME:$ADMIN_PASSWORD" ...
```

The Admin API (health, config dump) is reached on its own port and is governed separately.

### Endpoints

#### Health Check

The controller serves liveness and readiness on the admin server and on the management API. Both
answer without credentials, from the same evaluation, so they always agree:

```bash
# Admin server
GET http://localhost:9092/api/admin/v1/health        # liveness
GET http://localhost:9092/api/admin/v1/ready         # readiness
# Management API, TLS disabled
GET http://localhost:9090/api/management/v1/health   # liveness
GET http://localhost:9090/api/management/v1/ready    # readiness
# Management API, [controller.server.tls] enabled (replaces the plaintext listener)
GET https://localhost:9093/api/management/v1/health  # liveness
GET https://localhost:9093/api/management/v1/ready   # readiness
```

The admin server answers from the moment the controller starts, with `503` and a `starting` reason
until startup has finished. The management API listener opens only once startup has finished, so
its health endpoints refuse connections until then. The management API has no unprefixed `/health`
or `/ready` alias.

Health endpoints answer every client by default (`[controller.health] allowed_clients`). If you list
IPs or CIDRs, any other caller gets `403`, on both ports. A call from the host through a published Docker port
arrives from the Docker network (or Docker Desktop's VM), so keep the caller's network in the list,
for example with `APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS=127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7`.

Response (`200` when every check is up, `503` when any is down):
```json
{
  "status": "healthy",
  "timestamp": "2025-10-12T15:45:00Z",
  "checks": {
    "database": { "status": "up" },
    "startup": { "status": "up" }
  }
}
```

#### Create API Configuration

```bash
POST /api/management/v0.9/rest-apis
Content-Type: application/yaml

apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: weather-api-v1.0
spec:
  displayName: Weather API
  version: v1.0
  context: /weather
  upstream:
    main:
      url: http://api.weather.com/api/v2
  operations:
    - method: GET
      path: /{country}/{city}
```

Response (the server echoes back the full k8s-shaped resource with a
server-managed `status` block):
```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "RestApi",
  "metadata": { "name": "weather-api-v1.0" },
  "spec": {
    "displayName": "Weather API",
    "version": "v1.0",
    "context": "/weather",
    "upstream": { "main": { "url": "http://api.weather.com/api/v2" } },
    "operations": [ { "method": "GET", "path": "/{country}/{city}" } ]
  },
  "status": {
    "id": "weather-api-v1.0",
    "state": "deployed",
    "createdAt": "2025-10-12T15:45:00Z",
    "updatedAt": "2025-10-12T15:45:00Z",
    "deployedAt": "2025-10-12T15:45:00Z"
  }
}
```

#### List All APIs

```bash
GET /api/management/v0.9/rest-apis
```

Optionally filter with `displayName`, `version`, `context`, or `status` query parameters.

#### Get API by ID

```bash
GET /api/management/v0.9/rest-apis/{id}
```

Example:
```bash
GET /api/management/v0.9/rest-apis/weather-api-v1.0
```

#### Update API

```bash
PUT /api/management/v0.9/rest-apis/{id}
Content-Type: application/yaml

<updated configuration>
```

Example:
```bash
PUT /api/management/v0.9/rest-apis/weather-api-v1.0
Content-Type: application/yaml

apiVersion: gateway.api-platform.wso2.com/v1
kind: RestApi
metadata:
  name: weather-api-v1.0
spec:
  displayName: Weather API
  version: v1.0
  context: /weather
  upstream:
    main:
      url: http://api.weather.com/api/v3
  operations:
    - method: GET
      path: /{country}/{city}
```

#### Delete API

```bash
DELETE /api/management/v0.9/rest-apis/{id}
```

Example:
```bash
DELETE /api/management/v0.9/rest-apis/weather-api-v1.0
```

#### Create GraphQL API Configuration

The GraphQL API surface (`/graphql-apis`) mirrors the REST one operation-for-operation (create/list/get/update/delete, plus a matching `/graphql-apis/{id}/api-keys` sub-resource). A `GraphQLApi` resource has no `operations` list — every request goes through a single `POST <context>` route, since the operation is identified by the GraphQL request body, not the URL — and no `upstreamDefinitions`/`upstream.ref`, only an inline `upstream.main`/`upstream.sandbox` URL.

```bash
POST /api/management/v0.9/graphql-apis
Content-Type: application/yaml

apiVersion: gateway.api-platform.wso2.com/v1
kind: GraphQLApi
metadata:
  name: countries-graphql-api-v1.0
spec:
  displayName: Countries-GraphQL-API
  version: v1.0
  context: /countries/$version/graphql
  upstream:
    main:
      url: https://countries.trevorblades.com/graphql
```

Response shape (same k8s-shaped resource + `status` block pattern as `RestAPI`):
```json
{
  "apiVersion": "gateway.api-platform.wso2.com/v1",
  "kind": "GraphQLApi",
  "metadata": { "name": "countries-graphql-api-v1.0" },
  "spec": {
    "displayName": "Countries-GraphQL-API",
    "version": "v1.0",
    "context": "/countries/$version/graphql",
    "upstream": { "main": { "url": "https://countries.trevorblades.com/graphql" } }
  },
  "status": {
    "id": "countries-graphql-api-v1.0",
    "state": "deployed",
    "createdAt": "2025-10-12T15:45:00Z",
    "updatedAt": "2025-10-12T15:45:00Z",
    "deployedAt": "2025-10-12T15:45:00Z"
  }
}
```

#### List, Get, Update, Delete GraphQL APIs

```bash
GET    /api/management/v0.9/graphql-apis
GET    /api/management/v0.9/graphql-apis/{id}
PUT    /api/management/v0.9/graphql-apis/{id}
DELETE /api/management/v0.9/graphql-apis/{id}
```

Example:
```bash
GET /api/management/v0.9/graphql-apis/countries-graphql-api-v1.0
```

Ready-to-use `kind: GraphQLApi` samples: [`gateway/examples/countries-graphql-api.yaml`](../examples/countries-graphql-api.yaml) and [`gateway/examples/blog-graphql-api.yaml`](../examples/blog-graphql-api.yaml).

## Data Storage

The Gateway-Controller uses SQLite (embedded relational database) for persistent storage of API configurations.

### Database Schema

The SQLite database contains the following table:

- **`deployments`** - Stores API configurations with full lifecycle metadata

#### Table Structure

| Column | Type | Description |
|--------|------|-------------|
| `id` | TEXT (PRIMARY KEY) | Unique UUID identifier |
| `name` | TEXT | API name (indexed for fast lookups) |
| `version` | TEXT | API version (indexed for fast lookups) |
| `context` | TEXT | Base path (e.g., "/weather") |
| `kind` | TEXT | API type ("RestApi", "GraphQLApi", "Mcp", etc.) |
| `configuration` | TEXT | Full JSON-serialized API configuration |
| `status` | TEXT | Deployment status ("pending", "deployed", "failed") |
| `created_at` | TIMESTAMP | Record creation timestamp |
| `updated_at` | TIMESTAMP | Last modification timestamp |
| `deployed_at` | TIMESTAMP | Timestamp of successful deployment (NULL if never deployed) |
| `deployed_version` | INTEGER | xDS snapshot version number |

**Unique Constraint**: `(name, version)` - prevents duplicate API versions

### Database Configuration

SQLite is configured with the following settings for optimal performance:

- **Journal Mode**: WAL (Write-Ahead Logging) - enables concurrent reads during writes
- **Busy Timeout**: 5000ms - retries locked database for 5 seconds before failing
- **Synchronous**: NORMAL - balanced durability (faster than FULL, safer than OFF)
- **Cache Size**: 2000 pages (~2MB in-memory cache)
- **Foreign Keys**: ON - enables referential integrity

### Database Files

When using SQLite storage, the following files are created in the data directory:

- `./data/gateway.db` - Main database file
- `./data/gateway.db-wal` - Write-Ahead Log (transactions)
- `./data/gateway.db-shm` - Shared memory for WAL

### Inspecting the Database

You can inspect the SQLite database using the `sqlite3` command-line tool:

```bash
# Connect to the database
sqlite3 ./data/gateway.db

# List all API configurations
SELECT name, version, status FROM deployments;

# View specific API configuration (pretty-print JSON)
SELECT json(configuration) FROM deployments WHERE name = 'Weather API';

# Count configurations by status
SELECT status, COUNT(*) FROM deployments GROUP BY status;

# Check database size and schema
.dbinfo
.schema deployments

# Exit
.quit
```

### Database Backup

To backup the SQLite database:

```bash
# 1. Checkpoint WAL to main database file
sqlite3 ./data/gateway.db "PRAGMA wal_checkpoint(TRUNCATE);"

# 2. Copy database file
cp ./data/gateway.db ./backups/gateway-$(date +%Y%m%d-%H%M%S).db

# 3. Verify backup integrity
sqlite3 ./backups/gateway-*.db "PRAGMA integrity_check;"
```

### Troubleshooting

#### Database is Locked Error

If you encounter "database is locked" errors:

1. **Check for active connections**:
   ```bash
   lsof ./data/gateway.db
   ```

2. **Ensure only one gateway-controller instance is running**:
   SQLite with a single writer connection is designed for single-instance deployments.

3. **Restart the gateway-controller**:
   The controller will fail-fast on startup if the database is locked, with a clear error message.

4. **Force unlock** (DANGER: only if no processes are running):
   ```bash
   rm ./data/gateway.db-wal ./data/gateway.db-shm
   sqlite3 ./data/gateway.db "PRAGMA integrity_check;"
   ```

#### Empty Database on Startup

The gateway-controller automatically creates the database schema if it doesn't exist. If you see "schema initialization" in the logs, this is normal behavior on first startup.

#### Performance Issues

SQLite is optimized for up to 100+ API configurations. If you experience performance issues with larger datasets, consider:

1. **Check index usage**:
   ```bash
   sqlite3 ./data/gateway.db
   EXPLAIN QUERY PLAN SELECT * FROM deployments WHERE name = 'MyAPI' AND version = 'v1';
   ```

2. **Verify WAL mode is enabled**:
   ```bash
   sqlite3 ./data/gateway.db "PRAGMA journal_mode;"
   # Should return: wal
   ```

3. **For very large deployments** (1000+ configurations), consider migrating to PostgreSQL (future support planned)

## xDS Protocol

The Gateway-Controller implements Envoy's State-of-the-World (SotW) xDS protocol:

1. Router connects to Gateway-Controller on port 18000
2. Gateway-Controller generates complete xDS snapshot from in-memory configurations
3. On configuration change, new snapshot is created and pushed to Router
4. Router applies configuration gracefully (in-flight requests complete)

## Development

### Project Structure

```
gateway-controller/
├── cmd/
│   └── controller/
│       └── main.go           # Entry point
├── pkg/
│   ├── api/
│   │   ├── generated/        # Generated from OpenAPI spec
│   │   ├── handlers/         # REST API handlers
│   │   └── middleware/       # Logging, error handling
│   ├── config/
│   │   ├── config.go         # Configuration loader (Koanf)
│   │   ├── parser.go         # YAML/JSON parsing
│   │   └── validator.go      # Configuration validation
│   ├── models/
│   │   └── stored_config.go     # Data structures
│   ├── storage/
│   │   ├── interface.go      # Storage abstraction
│   │   ├── memory.go         # In-memory cache
│   │   └── sqlite.go         # SQLite implementation
│   ├── xds/
│   │   ├── server.go         # xDS gRPC server
│   │   ├── snapshot.go       # Snapshot manager
│   │   └── translator.go     # Config → Envoy translation
│   └── logger/
│       └── logger.go         # Zap logger setup
├── api/
│   ├── management-openapi.yaml  # OpenAPI 3.0 spec — management API (deploy/manage APIs)
│   └── admin-openapi.yaml       # OpenAPI 3.0 spec — admin API (health/debug/xDS status)
├── config/
│   ├── config.yaml           # Default configuration
│   └── config-memory-only.yaml  # Memory-only example
├── oapi-codegen.yaml         # Code generation config
├── Dockerfile
└── Makefile
```

### Code Generation

The REST API is generated from the OpenAPI specification using oapi-codegen:

```bash
make generate
```

This creates `pkg/api/generated/generated.go` with:
- `ServerInterface` - Handler interface
- Request/response types
- Route registration

### API Documentation Generation

The REST API reference docs under `docs/rest-apis/gateway/` are generated from `api/management-openapi.yaml`:

```bash
make generate-apidocs
```

By default, request/response samples in the generated docs are auto-generated from the OpenAPI schemas. If an auto-generated sample is invalid or unclear, add an explicit `example` to the relevant component inside the `components/schemas` section of `api/management-openapi.yaml`.

For example, the `RestAPI` schema includes an explicit example that shows a realistic Petstore API configuration:

```yaml
components:
  schemas:
    RestAPI:
      type: object
      required:
        - apiVersion
        - metadata
        - kind
        - spec
      properties:
        apiVersion:
          type: string
          example: gateway.api-platform.wso2.com/v1
        kind:
          type: string
          example: RestApi
        metadata:
          $ref: "#/components/schemas/Metadata"
        spec:
          $ref: "#/components/schemas/APIConfigData"
      example:
        apiVersion: gateway.api-platform.wso2.com/v1
        kind: RestApi
        metadata:
          name: petstore-api-v1.0
        spec:
          displayName: Petstore-API
          version: v1.0
          context: /petstore/$version
          upstream:
            main:
              url: https://petstore3.swagger.io/api/v3
          operations:
            - method: GET
              path: /pet/findByStatus
            - method: GET
              path: /pet/{petId}
            - method: DELETE
              path: /pet/{petId}
```

The `GraphQLAPI` schema carries its own explicit example the same way:

```yaml
    GraphQLAPI:
      allOf:
        - $ref: "#/components/schemas/GraphQLAPIRequest"
        - type: object
          properties:
            status:
              $ref: "#/components/schemas/APIStatus"
      example:
        apiVersion: gateway.api-platform.wso2.com/v1
        kind: GraphQLApi
        metadata:
          name: countries-graphql-api-v1.0
        spec:
          displayName: Countries-GraphQL-API
          version: v1.0
          context: /countries/$version/graphql
          upstream:
            main:
              url: https://countries.trevorblades.com/graphql
          policies:
            - name: jwt-auth
              version: v1
        status:
          id: countries-graphql-api-v1.0
          state: deployed
```

The `example` field at the schema level overrides auto-generation for that component. Add one per component where the auto-generated sample is inaccurate or incomplete. After editing the spec, re-run `make generate-apidocs` to regenerate the docs.

## Logging

The Gateway-Controller uses structured logging (Zap) with configurable levels.

### Debug Mode

Set `controller.logging.level = "debug"` in your config file directly, or — because the shipped
`config.toml` reads the level from an interpolation token — export the variable that token
references (setting the env var alone does nothing unless the config has the matching token):

```bash
# config.toml contains:  level = '{{ env "APIP_GW_CONTROLLER_LOGGING_LEVEL" "info" }}'
export APIP_GW_CONTROLLER_LOGGING_LEVEL=debug
./bin/controller --config configs/config.toml
```

Debug logs include:
- Complete API configuration payloads
- xDS snapshot details
- Configuration diffs for updates

## Performance

- Configuration validation: < 1 second
- xDS update push: < 5 seconds
- Supports 100+ API configurations
- Thread-safe concurrent operations

## Envoy / control-plane version requirements

The model failover policy generates a `priority_group` cluster specifier and a route retry policy
carrying `refresh_cluster_on_retry`. Both require:

| Component | Minimum | Pinned at |
|---|---|---|
| Envoy data plane | 1.40.0 | `gateway/gateway-runtime/Dockerfile` (`ARG ENVOY_VERSION`) |
| `go-control-plane/envoy` | v1.40.0 | `go.mod` |
| Go toolchain | **1.26.0** (required by `go-control-plane/envoy@v1.40.0`) | 1.26.5 in this module and in CI (`.github/workflows/gateway-integration-test.yml`) |

Verified 2026-10-23: all three modules (`gateway-controller`, `policy-engine`, `it`) declare
`go 1.26.5`, and CI pins `go-version: '1.26.5'`, so the toolchain floor is satisfied everywhere.
