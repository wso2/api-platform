# Troubleshoot a running gateway

Change the log level, take a profile or read the loaded configuration of a gateway while it runs. Nothing restarts, so the problem is still there when you look.

This page is for the platform administrator who operates the gateway.

## How it works

The policy engine and the gateway controller each serve a small debug API on a unix socket, a file inside their container. It is on no port, so nothing outside the container can call it, and neither can an API whose backend is `localhost`. Only the gateway's own user can open the file, so there is no password.

You call it with the gateway's own binary, run inside the container with `docker compose exec` or `kubectl exec`. The command makes one call, prints the answer and exits; it does not start another gateway.

| Process | Container | Command |
|---|---|---|
| Policy engine | `gateway-runtime` | `/app/policy-engine debug` |
| Gateway controller | `gateway-controller` | `/app/controller debug` |
| Router (Envoy) | `gateway-runtime` | `curl` on the Router's own admin socket |

The first two take the same commands:

| Command | What it does |
|---|---|
| `debug log-level get` | Shows the current level, and when a change ends |
| `debug log-level set <level> [--for 15m]` | Logs more detail for a limited time |
| `debug log-level reset` | Goes back to the configured level now |
| `debug profile get <type> [--seconds 30]` | Writes a profile for `go tool pprof` |
| `debug config dump [--show-values]` | Writes the loaded configuration as JSON |

The examples use Kubernetes. With Docker Compose, replace `kubectl exec <pod> --` with `docker compose exec -T gateway-runtime` or `docker compose exec -T gateway-controller`. A command reaches one process, so with several replicas run it in each pod.

A command needs about 10 MB of memory in the container while it runs. If the container is close to its memory limit, run one command at a time: going over the limit can restart the gateway.

## Change the log level

```bash
kubectl exec <runtime-pod> -- /app/policy-engine debug log-level set debug --for 15m
```

The process goes back to its configured level by itself: after 15 minutes if you leave out `--for`, and after one hour at most. You can only ask for more detail than the configured level, so a change never hides errors. A restart ends the change too.

The debug level writes a lot, including details of every request, so keep the time short. Policies write to the same log, and some log the values they work with, such as a rate limit key taken from a request header. Check who can read the logs before you turn it on.

The Router keeps a new level until you set it back:

```bash
kubectl exec <runtime-pod> -- curl -s -X POST --unix-socket /var/run/api-platform/envoy-admin.sock "http://localhost/logging?paths=upstream:debug,connection:debug"
```

To set it back, use the level the Router started with: the `LOG_LEVEL` environment variable, `info` by default.

```bash
kubectl exec <runtime-pod> -- curl -s -X POST --unix-socket /var/run/api-platform/envoy-admin.sock "http://localhost/logging?paths=upstream:info,connection:info"
```

> **Warning:** Do not set the Router's `http`, `router` or `ext_proc` loggers to debug, and do not use `level=debug`, which sets all of them. They print request headers, including access tokens.

The Python executor's level is the `LOG_LEVEL` environment variable, and changing it needs a restart.

## Take a profile

```bash
kubectl exec <runtime-pod> -- /app/policy-engine debug profile get heap > heap.pprof
go tool pprof -http=: heap.pprof
```

| Type | Use it for | How long it takes |
|---|---|---|
| `heap` | Growing memory | At once |
| `goroutine` | Hanging requests | At once |
| `cpu` | High CPU | Records for `--seconds` |
| `block`, `mutex` | Slow because of waiting or locks | Records for `--seconds` |

`--seconds` is 30 by default and 120 at most. One profile is taken at a time. A profile is binary, so do not add `-t` to `kubectl exec`.

For the Router's own memory, get a heap dump from its admin socket. `/peak_heap_dump` shows the moment it used the most:

```bash
kubectl exec <runtime-pod> -- curl -s --unix-socket /var/run/api-platform/envoy-admin.sock http://localhost/heap_dump > envoy-heap.pprof
```

## Read the loaded configuration

```bash
kubectl exec <controller-pod> -- /app/controller debug config dump > controller.json
kubectl exec <runtime-pod> -- /app/policy-engine debug config dump > policy-engine.json
```

The configuration goes from the controller to the policy engine, so compare the two to see where a change stopped. With one controller, `xds_sync.policy_chain_version` is the same in both when the policy engine has the latest version. With several, each controller counts its own versions, so compare the APIs and policies instead.

Values that can hold a credential, such as policy parameters, are masked. `--show-values` shows them. A value that comes from a gateway secret is always redacted, with one exception: if a secret holds a whole upstream URL, the policy engine's dump still shows its host and path.

## Turn it off

Set `enabled = false` in `config.toml`, or `gateway.config.controller.debug_socket.enabled` and `gateway.config.policy_engine.debug_socket.enabled` in the Helm chart:

```toml
[controller.debug_socket]
enabled = false

[policy_engine.debug_socket]
enabled = false
```

The API behind the commands is described in [openapi.yaml](../../gateway/common/debugapi/openapi.yaml).
