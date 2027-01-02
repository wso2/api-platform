# API Platform Gateway

A complete API gateway system consisting of Gateway-Controller (xDS control plane), Router (Envoy Proxy data plane), Policy Engine (request/response processing), and Policy Builder (policy compilation tooling).

For end-user documentation, see [docs/gateway/](../docs/gateway/).

## Components

| Component | Technology | Ports |
|-----------|------------|-------|
| **Gateway-Controller** | Go, Gin, oapi-codegen, bbolt, go-control-plane | 9090 (REST), 18000 (xDS) |
| **Router** | Envoy Proxy 1.35.3 | 8080 (HTTP), 8443 (HTTPS) |
| **Policy Engine** | Go, gRPC, ext_proc, xDS, CEL | 9002 (Admin) |
| **Policy Builder** | Go, Docker | Build-time only |

## Prerequisites

- Docker + Docker Compose
- Go 1.26.11+
- Make

## Development

### Build

```bash
# Build all components
make build

# Build individual components
make build-controller
make build-gateway-runtime
make build-gateway-builder
```

### Run

Run the one-time setup (generates `api-platform.env`, the router listener TLS certificate, the AES-256
encryption key, and the gateway-controller admin credentials), then start the stack:

```bash
./scripts/setup.sh
docker compose up
```

`docker compose up` runs in the foreground — leave it running and check that the controller is ready
from a second terminal:

```bash
curl http://localhost:9094/api/admin/v1/ready
```

Health endpoints answer every client by default (`allowed_clients`). To restrict them, list the
allowed IPs or CIDRs; any other caller gets `403`. A call from the host through a published port
arrives from the Docker network, so keep that network in the list. For example, add these lines to
`api-platform.env` and restart the stack:

```bash
APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS=127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7
APIP_GW_ROUTER_HEALTH_ALLOWED_CLIENTS=127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7
```

On Windows, use the PowerShell counterpart (same flags and generated files; requires `openssl`
and either `htpasswd` or `docker`):

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\setup.ps1
docker compose up
```

The setup script prints the admin password **once** — copy it. The username defaults to `admin`; set
`ADMIN_USERNAME`/`ADMIN_PASSWORD` up front for non-interactive runs. Only the bcrypt hash is stored (in
`api-platform.env`), and — because basic auth is enabled in the shipped config — the controller refuses
to start if the credential is missing.

`setup.sh` is idempotent (rerun with `--force` to rotate certs, the encryption key, and the admin
password, and rewrite `api-platform.env`).

For the full setup reference — flags (`--force`, `--certs-only`), control-plane
connection, at-rest encryption, and how configuration is delivered — see
[docs/gateway/quick-start-guide.md](../docs/gateway/quick-start-guide.md).

### Test

```bash
# Unit tests
make test

# Integration tests: the gateway-core block of the integration framework (tests/framework)
# on SQLite. The framework builds the gateway images from source; build the testbench image and
# the ap CLI it also needs first (see tests/framework/README.md for the rest of the suite).
make -C ../tests/framework testbench ap-cli
make test-integration

# The whole integration framework suite (every block and database)
make test-integration-all

# Build coverage-instrumented images only
make build-coverage
```

For integration test details, see [tests/framework/README.md](../tests/framework/README.md).

### Clean

```bash
make clean
```

## Configuration

### Gateway-Controller & Policy-Engine

Configuration is read from a TOML config file (mounted at `/etc/gateway-controller/config.toml`
and `/etc/policy-engine/config.toml`) layered over built-in defaults. **Environment variables do
not override config keys directly.** An environment value reaches a setting only through an explicit
`{{ env "NAME" "default" }}` interpolation token in the config file, resolved at load time; a field
with no token always takes its literal TOML value or the built-in default. Secrets can also be read
from a mounted file with `{{ file "PATH" }}`.

The sample composes deliver these values from `api-platform.env` via docker-compose `env_file:`
(generate it with `./scripts/setup.sh`). The shipped
`configs/config.toml` already carries `{{ env "APIP_GW_..." }}` tokens for the common settings —
`APIP_GW_` is a naming convention on the token argument, not a prefix that auto-maps to config keys:

| Environment variable (token argument) | Config key | Description |
|----------|----------|-------------|
| `APIP_GW_CONTROLLER_STORAGE_TYPE` | `controller.storage.type` | `sqlite`, `postgres`, `sqlserver`, or `memory` |
| `APIP_GW_CONTROLLER_STORAGE_SQLITE_PATH` | `controller.storage.sqlite.path` | Path to SQLite database |
| `APIP_GW_CONTROLLER_STORAGE_DATABASE_DSN` | `controller.storage.database.dsn` | SQL Server DSN (when storage type is `sqlserver`) |
| `APIP_GW_CONTROLLER_CONTROLPLANE_HOST` | `controller.controlplane.host` | Control plane endpoint |
| `APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN` | `controller.controlplane.token` | Control plane registration token |
| `APIP_GW_CONTROLLER_LOGGING_LEVEL` | `controller.logging.level` | `debug`, `info`, `warn`, `error` |

See [gateway-controller/README.md](gateway-controller/README.md) and `configs/config-template.toml`
for the full set of tokens and configuration options.

### Gateway Runtime

| Variable | Description |
|----------|-------------|
| `GATEWAY_CONTROLLER_HOST` | Gateway-Controller hostname (default: `gateway-controller`). The well-known xDS ports (18000 for Router, 18001 for Policy Engine) are derived automatically. |

See the [Gateway Runtime README](gateway-runtime/README.md#environment-variables) for the rest.

### Router admin interface

The Router's (Envoy) admin interface is not exposed on a port by default, and needs no credential.
Read it over its unix socket inside the container:

```bash
docker compose exec gateway-runtime \
  curl -s --unix-socket /var/run/api-platform/envoy-admin.sock http://localhost/config_dump
```

To serve it on `http://localhost:9901`, and to include the Router's own metrics in Prometheus, choose
a password and add the override file:

```bash
export ROUTER_ADMIN_PASSWORD='<password>'
docker compose -f docker-compose.yaml -f docker-compose.router-admin.yaml --profile metrics up
curl -u "admin:$ROUTER_ADMIN_PASSWORD" http://localhost:9901/stats/prometheus
```

For a local stack only, you can serve it without authentication instead. The password is then ignored,
but must not be empty:

```bash
export ROUTER_ADMIN_AUTH_ENABLED=false ROUTER_ADMIN_PASSWORD=unused
```

### Troubleshoot a running gateway

The controller and the policy engine each serve a debug API on a unix socket inside their container, and on
no port. Change the log level, take a profile or read the loaded configuration without a restart:

```bash
docker compose exec -T gateway-runtime /app/policy-engine debug log-level set debug --for 15m
docker compose exec -T gateway-runtime /app/policy-engine debug profile get heap > heap.pprof
docker compose exec -T gateway-controller /app/controller debug config dump > controller.json
```

See [Troubleshoot a running gateway](../docs/gateway/troubleshoot-a-running-gateway.md) for every command, and
[openapi.yaml](common/debugapi/openapi.yaml) for the API.

## Component Documentation

- [gateway-controller/](gateway-controller/) - Control plane
- [router/](router/) - Envoy data plane
- [policy-engine/](policy-engine/) - Request/response processing
- [gateway-builder/](gateway-builder/) - Policy compilation tooling

## Examples

See [examples/](examples/) for sample API configurations.
