# Gateway Runtime

The Gateway Runtime is responsible for handling all API traffic. It consists of two cooperating processes: the **Router** (Envoy Proxy) and the **Policy Engine** (Envoy ext_proc). Both are configured dynamically by the Gateway Controller via xDS without requiring restarts.

## Architecture

### Go Policy Execution

Go policies are compiled directly into the Policy Engine binary at build time via the Gateway Builder. No additional process is involved at runtime.

```text
API Consumer
     ↓  HTTP/HTTPS
  Router (Envoy Proxy)          ← xDS config from Gateway Controller (:18000)
     ↓  ext_proc (gRPC)
  Policy Engine                 ← xDS config from Gateway Controller (:18001)
     │  (Go policies run in-process — no extra hop)
     ↓
  Upstream Service
```

### Python Policy Execution

Python policies run in a separate executor process. The Policy Engine delegates to it over a local gRPC socket, keeping the Go runtime isolated from the Python interpreter.

```text
API Consumer
     ↓  HTTP/HTTPS
  Router (Envoy Proxy)          ← xDS config from Gateway Controller (:18000)
     ↓  ext_proc (gRPC)
  Policy Engine                 ← xDS config from Gateway Controller (:18001)
     ↓  gRPC (Unix socket)
  Python Executor               ← Python-based policy execution
     ↓
  Upstream Service
```

**Request flow:**
1. Router receives the incoming HTTP/HTTPS request
2. Router delegates to Policy Engine via the Envoy `ext_proc` filter
3. Policy Engine runs the configured policy chain (auth, rate limiting, header manipulation, etc.)
   - **Go policies** execute in-process within the Policy Engine
   - **Python policies** are forwarded to the Python Executor over a local gRPC socket
4. Router forwards the request to the upstream service and returns the response

## Components

### Router (Envoy Proxy)
Based on `envoyproxy/envoy:v1.39.0`. Handles all inbound traffic, performs dynamic routing, and delegates request/response processing to the Policy Engine via the `ext_proc` filter.

Connects to the Gateway Controller on port `18000` to receive listener, route, and cluster configuration via xDS (ADS protocol).

### Policy Engine
A Go service that implements Envoy's `ext_proc` gRPC protocol. It receives every request and response from the Router and executes a chain of policies in order.

**Key characteristics:**
- Ships with **zero built-in policies** — all policies are compiled in at build time via the Gateway Builder
- Policies are configured per-route via xDS from the Gateway Controller (port `18001`)
- Supports conditional execution using CEL expressions
- Supports both Go and Python policy implementations
- Zero-downtime policy updates via xDS

### Python Executor
An optional gRPC sidecar that the Policy Engine delegates to when a Python-based policy is configured. It manages a pool of Python workers and handles isolation between policy executions.

### Gateway Builder
A **build-time tool** (not a runtime component) that discovers, validates, and compiles custom policies into the Policy Engine binary. Policies must be compiled via the Builder before they are available at runtime.

## Building

### Prerequisites

- Go 1.26.11+
- Docker with Buildx
- Make

### Build Docker Image

```bash
# Build and run tests
make build

# Build debug image (with dlv debugger on port 2346)
make build-debug

# Build and push multi-arch (amd64 + arm64)
make build-and-push-multiarch
```

### Run Tests

```bash
# Go policy engine unit tests
make test-go

# Python executor unit tests
make test-python

# All tests
make test
```

### Regenerate Protobuf Bindings

```bash
make proto
```

## Running

See the [Gateway README](../README.md) for how to run the full gateway stack including the Gateway Controller and Gateway Runtime together.

## Configuration

Configuration is via environment variables. The `docker-entrypoint.sh` script applies them before starting each process.

### Environment Variables

| Variable | Default | Description |
|---|---|---|
| `GATEWAY_CONTROLLER_HOST` | `gateway-controller` | Hostname of the Gateway Controller for xDS |
| `ROUTER_XDS_PORT` | `18000` | xDS port on the Gateway Controller for the Router |
| `POLICY_ENGINE_XDS_PORT` | `18001` | xDS port on the Gateway Controller for the Policy Engine |
| `LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, `error` |
| `ROUTER_CONCURRENCY` | `0` (auto) | Envoy worker threads. Unset or `0` means one per available CPU (the cgroup CPU limit when one is set) |
| `GOMAXPROCS` | half the available CPUs, minimum 2 | Max Go CPU cores for the Policy Engine |
| `ROUTER_ADMIN_SOCKET_PATH` | `/var/run/api-platform/envoy-admin.sock` | Unix socket of the Router admin interface, inside the container |
| `ROUTER_ADMIN_ENABLED` | `false` | Expose the read-only views of the Router admin interface on a port, over plain HTTP, with basic auth unless `ROUTER_ADMIN_AUTH_ENABLED=false`. See [Router admin interface](#router-admin-interface) |
| `ROUTER_ADMIN_HOST` / `ROUTER_ADMIN_PORT` | `127.0.0.1` / `9901` | Address of that listener |
| `ROUTER_ADMIN_HTPASSWD_FILE` | — | htpasswd file (`{SHA}` entries) for that listener. Preferred over the two below |
| `ROUTER_ADMIN_USERNAME` / `ROUTER_ADMIN_PASSWORD` | — | Credential for that listener, when no htpasswd file is given. The username may contain only letters, digits, `.`, `_` and `-`, and the password must not start or end with whitespace; otherwise the container exits at startup |
| `ROUTER_ADMIN_AUTH_ENABLED` | `true` | `false` serves that listener without authentication, and no credential is needed. For local and test stacks only |
| `ROUTER_DRAIN_TIME_SECONDS` | `5` | How long shutdown waits for in-flight requests, in whole seconds; `0` skips the drain, and any other value that is not a whole number falls back to `5` with a warning. The container's stop timeout (Docker 10 s, Kubernetes 30 s by default) must cover this plus up to 3 s for the drain request and the time the processes take to exit |
| `PYTHON_POLICY_WORKERS` | `4` | Python Executor gRPC worker pool size |
| `PYTHON_POLICY_MAX_CONCURRENT` | `100` | Max concurrent Python policy executions |
| `PYTHON_POLICY_TIMEOUT` | `30` | Python policy execution timeout (seconds) |

> These are read directly by the container entrypoint. Policy-engine settings (metrics, logging,
> analytics, etc.) are **not** configured via `APIP_GW_` environment variables — that prefix override
> was removed. Configure them in the mounted `config.toml`, where values can be wired to environment
> variables through `{{ env "NAME" "default" }}` interpolation tokens.

### Per-Process CLI Arguments

Arguments can be passed to individual processes using a prefix:

```bash
# Pass concurrency flag to Router (Envoy)
docker run gateway-runtime --rtr.concurrency 4

# Pass log format flag to Policy Engine
docker run gateway-runtime --pol.log-format text

# Pass arguments to Python Executor
docker run gateway-runtime --py.workers 8
```

### Ports

| Port | Description |
|---|---|
| `8080` | HTTP (API traffic) |
| `8443` | HTTPS (API traffic) |
| `9901` | Envoy admin interface — only when `ROUTER_ADMIN_ENABLED=true` |
| `9002` | Policy Engine metrics |

### Router admin interface

Envoy's admin interface listens on a unix socket inside the container
(`ROUTER_ADMIN_SOCKET_PATH`), and on no port. The health check and the shutdown drain
use that socket, so neither needs any configuration. To use it yourself, run
[`envoy-debug`](#troubleshoot-a-running-router) in the container. No credential is needed.

It serves the read-only views (`/config_dump`, `/clusters`, `/listeners`, `/stats`, `/stats/prometheus`,
`/server_info`, `/certs`, `/memory`, `/runtime`) and `/ready`, and over the socket only:

- `/drain_listeners`, for the shutdown drain
- `/logging`, `/heap_dump` and `/peak_heap_dump`, for troubleshooting

Anything else, such as `/quitquitquit` or `/runtime_modify`, returns `403`. The listener below also returns
`403` for what is over the socket only, so a credential for that listener is read-only.

Set `ROUTER_ADMIN_ENABLED=true` only to reach it from outside the container, for example to scrape
Envoy's metrics with Prometheus. A credential is then required: the runtime refuses to start
without one, unless `ROUTER_ADMIN_AUTH_ENABLED=false`. The listener binds to `127.0.0.1` by default,
so also set `ROUTER_ADMIN_HOST` to an address the client can reach, such as `0.0.0.0`, and restrict
who can reach the port at the network level. It serves plain HTTP, so the credential and the
responses are not encrypted: expose it only on a trusted, isolated network or through an encrypted
channel. It accepts connections once the Router has received its first configuration from the
controller. For Docker Compose,
`docker-compose.router-admin.yaml` sets all of this up; see the
[Gateway README](../README.md#router-admin-interface).

### Troubleshoot a running Router

`/app/envoy-debug` looks inside the running Router (Envoy) over its admin socket. Nothing restarts, so the
problem is still there when you look. The examples use Kubernetes. With Docker Compose, replace
`kubectl exec <pod> --` with `docker compose exec -T gateway-runtime`.

| Command | What it does |
|---|---|
| `envoy-debug get <path>` | Prints an admin page as Envoy returns it, such as `/clusters` or `/stats`. It only reads |
| `envoy-debug log-level get` | Shows the log level, and when a change ends |
| `envoy-debug log-level set <level> [--for 15m]` | Logs more about connections and backends for a limited time |
| `envoy-debug log-level reset` | Goes back to the level the Router started with now |
| `envoy-debug config dump [--show-values]` | Prints the loaded configuration as JSON |

**Is a backend reachable and healthy?**

```bash
kubectl exec <pod> -- /app/envoy-debug get /clusters
kubectl exec <pod> -- /app/envoy-debug get "/stats?filter=upstream_cx_connect_fail"
```

**Log more for a while.** The level goes back by itself: after 15 minutes if you leave out `--for`, and after
one hour at most. You can close the terminal, the timer runs in the container.

```bash
kubectl exec <pod> -- /app/envoy-debug log-level set debug --for 15m
```

This changes the loggers `conn_handler`, `connection`, `pool` and `upstream`, which print addresses and the
reasons for failures. `--loggers` picks others. Some, such as `http`, `router` and `ext_proc`, can print request
headers and bodies, so they also need `--allow-sensitive`. Check who can read the logs before you add it.

**See what uses the memory.** `/peak_heap_dump` shows the moment the Router used the most. The files are in `pprof`
format. They show how much memory is in use, but no function names, because Envoy's own image ships without them.

```bash
kubectl exec <pod> -- /app/envoy-debug get /heap_dump > envoy-heap.pprof
```

**Read the loaded configuration.** Header values, bodies, certificates and other values that can hold a credential
are masked, and `--show-values` shows them. The path of a backend URL is always shown, so check it before you share
the file.

```bash
kubectl exec <pod> -- /app/envoy-debug config dump > envoy-config.json
```

If a change is missing there, look for `rejected` in the container's log: Envoy writes why it refused a configuration.

## Development

### Project Structure

```text
gateway-runtime/
├── Dockerfile                      # Multi-stage build
├── Makefile
├── docker-entrypoint.sh            # Process orchestration
├── docker-entrypoint-debug.sh      # Debug variant (dlv on port 2346)
├── health-check.sh                 # Liveness/readiness probe
├── admin-request.pl                # Client for the Router admin unix socket
├── api/
│   └── proto/
│       └── python_executor.proto   # gRPC contract for Python execution
├── policy-engine/                  # Go ext_proc service
├── python-executor/                # Python policy runtime
└── router/
    ├── config/
    │   ├── envoy-bootstrap.yaml    # Envoy bootstrap config
    │   └── config-override.yaml   # xDS cluster definition
    └── envoy-debug/                # Command to troubleshoot a running Router
```

### Debug Mode

See the [Gateway Debug Guide](https://github.com/wso2/api-platform/blob/main/gateway/DEBUG_GUIDE.md) for full instructions on remote and local debugging options.

### Writing a Custom Policy

All policies must be compiled into the runtime via the Gateway Builder. See the [Policy Engine README](policy-engine/README.md) for full details on writing and registering custom policies.

## Logging

Both the Router and Policy Engine emit structured logs. Set `LOG_LEVEL=debug` to see full request details, policy chain execution, and xDS snapshot updates.
