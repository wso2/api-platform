# Find a stale gateway replica

When you run several gateway replicas, one of them can keep serving old configuration while the others are up to date. Clients then see intermittent errors, such as a 404 for an API you just deployed or a 403 for a key you just created, depending on which replica answers.

The gateway controller records which configuration it sent to each replica and which one the replica accepted, so you can name the stale replica without comparing pod logs.

## Check the replicas

Call the sync status endpoint on the controller's admin port, with a user that has the `admin` role:

```bash
curl -s -u "$ADMIN_USER:$ADMIN_PASSWORD" http://localhost:9092/api/admin/v1/xds_sync_status
```

The local Docker Compose setup publishes this port as `9094`. On Kubernetes, forward the port from the controller pod.

To list only the replicas that need attention:

```bash
curl -s -u "$ADMIN_USER:$ADMIN_PASSWORD" http://localhost:9092/api/admin/v1/xds_sync_status |
  jq '.replicas[] | select(.state != "in_sync") | {name, component, state, behind_since}'
```

A replica that rejected a route update looks like this:

```json
{
  "name": "gateway-runtime-7c9d8b6f5-x2k4p",
  "component": "router",
  "address": "10.1.4.17",
  "state": "rejected",
  "behind_since": "2026-12-28T14:06:12Z",
  "connected_at": "2026-12-28T13:58:03Z",
  "resources": [
    {
      "type_url": "type.googleapis.com/envoy.config.route.v3.RouteConfiguration",
      "state": "rejected",
      "behind_since": "2026-12-28T14:06:12Z",
      "sent_version": "9",
      "sent_at": "2026-12-28T14:06:40Z",
      "accepted_version": "7",
      "accepted_at": "2026-12-28T14:05:51Z",
      "rejected_version": "9",
      "rejected_at": "2026-12-28T14:06:40Z",
      "last_error": "regex '...' RE2 program size of 78 > max program size of 60 ..."
    }
  ]
}
```

A replica has one entry for its router and one for its policy engine, with the same `name`. The router serves the routes, so a stale router usually shows up as 404s. The policy engine holds the policies, API keys and subscriptions, so a stale policy engine usually shows up as 401s or 403s.

| State | Meaning | What to do |
|-------|---------|------------|
| `in_sync` | The replica accepted everything it was sent. | Nothing. |
| `updating` | The replica has not answered an update sent less than 30 seconds ago. | Nothing. This is normal right after a change. |
| `behind` | The replica has not answered an update for 30 seconds or longer. | Check the replica's CPU, memory and logs. Restart it if it does not recover. |
| `rejected` | The replica rejected an update and keeps its old configuration. Later changes do not reach it either until the cause is fixed. | Read `last_error`, or the replica's log for a policy engine. Fix or remove the API that causes it. |
| `disconnected` | The replica lost its connection to this controller. If it is still running, it keeps serving its old configuration. | Check whether the replica still exists. If it does, check the network between it and the controller. |

A disconnected replica stays in the list for 15 minutes, or until it connects again. After a rollout or a scale-down, the replicas that were removed are therefore listed as `disconnected` for that long.

## Get an alert

The controller exposes this metric for each connected replica:

```text
gateway_controller_xds_replica_behind_since_timestamp_seconds{server, replica, type_url}
```

The value is the time at which the oldest update the replica has not accepted was sent, or `0` when the replica is up to date. `server` is `main` for the router and `policy` for the policy engine. This expression fires when a replica has been behind for more than 5 minutes:

```promql
gateway_controller_xds_replica_behind_since_timestamp_seconds > 0
  and time() - gateway_controller_xds_replica_behind_since_timestamp_seconds > 300
```

The series of a replica are removed when it disconnects, so this alert does not cover a replica that lost its connection. To catch that, compare `sum(gateway_controller_xds_clients_connected)`, the number of connected routers, with the number of replicas you run.

The controller also logs a warning that names the replica when it falls behind or rejects an update, and an informational message when it is up to date again.

## Run several controllers

Each controller reports only the replicas connected to it, and names itself in the `controller` field. Ask every controller pod directly, not through the Service, which picks one of them.

- The router and the policy engine of one replica can be connected to different controllers.
- Each controller numbers its versions on its own. Do not compare versions from two controllers.

## Name the replicas

A replica sends its name in the `GATEWAY_REPLICA_NAME` environment variable. The name can contain letters, digits, `.`, `_` and `-`.

- On Kubernetes, the Helm chart sets it to the pod name.
- Elsewhere, it defaults to the hostname. In Docker Compose that is the container ID, so set the variable if you want a readable name.

A gateway runtime from a release without this setting still receives its configuration, and is listed by its IP address.
