# Backend DNS lookups

The gateway's Router looks up the host name of every API backend itself. It repeats each lookup every 5 seconds and keeps using the last known addresses in between. The defaults suit most deployments. Change them when backends fail because of DNS, or when the gateway sends too many DNS queries.

The settings apply to API backends only. The gateway's own connections, such as those to the gateway controller, the policy engine and the tracing collector, are not affected.

## Settings

Set these in the gateway's `config.toml` and restart the gateway controller. The values shown are the defaults:

```toml
[router.upstream.dns]
lookup_family = "V4_PREFERRED"
refresh_rate_ms = 5000
failure_refresh_rate_ms = 0
failure_refresh_max_ms = 0
jitter_ms = 0
respect_ttl = false
min_ttl_refresh_rate_ms = 0

[router.upstream.dns.resolver]
servers = []
use_tcp = false
enable_search_domains = true
max_queries_per_socket = 100
```

With the Helm chart, set the same keys under `gateway.config.router.upstream.dns`.

| Setting | When to change it |
|---|---|
| `lookup_family` | Set `V4_ONLY` when all your backends have IPv4 addresses. The Router then keeps the known addresses of a backend when its IPv4 lookup fails. It still drops them when the DNS server answers that the name does not exist or has no IPv4 records. A backend that has only IPv6 addresses stops working with this value. |
| `refresh_rate_ms` | Raise it to send fewer DNS queries. The Router then takes up to this long to notice that a backend's address changed. |
| `failure_refresh_rate_ms`, `failure_refresh_max_ms` | Set them to retry failed lookups at a different pace. The interval grows from the first value up to the second. If the second is `0`, the limit is 10 times the first. |
| `jitter_ms` | Set it when many lookups at the same moment are a problem for your DNS server. It raises the Router's CPU use slightly. |
| `respect_ttl` | Set it to repeat a lookup when the DNS record expires, instead of every `refresh_rate_ms`. Backends with a long TTL then take longer to switch to a new address, and there is no upper limit. |
| `min_ttl_refresh_rate_ms` | Set it together with `respect_ttl`, so that a record with a very short TTL is not looked up too often. |
| `resolver.servers` | List DNS servers, as `ip` or `ip:port`, to use instead of those in `/etc/resolv.conf`. |
| `resolver.use_tcp` | Set it when DNS over UDP is unreliable or blocked in your network. |
| `resolver.enable_search_domains` | Set it to `false` only if every backend uses a full host name. Short Kubernetes names such as `my-service` stop resolving. |
| `resolver.max_queries_per_socket` | Limits how many lookups use the same UDP source port, so the Router moves on from a port whose traffic is being dropped. `0` removes the limit. |

Each interval must be between `1000` and `3600000` milliseconds, or `0` where that is the default. `jitter_ms` can be any value up to `3600000`, and `resolver.max_queries_per_socket` any value up to `2147483647`. The gateway controller refuses to start if a value is not valid, and names the setting in the error.

## Reduce DNS queries on Kubernetes

Kubernetes sets `ndots` to 5 in every pod. The Router therefore tries each search domain before the real name, which usually means four queries for each lookup of a name such as `api.example.com`.

To send one query for names with two or more dots, set `ndots` for the gateway runtime pods in the Helm values:

```yaml
gateway:
  gatewayRuntime:
    deployment:
      dnsConfig:
        options:
          - name: ndots
            value: "2"
```

Short names such as `my-service` and `my-service.my-namespace` still work. A value of `4` helps only full service names such as `my-service.my-namespace.svc.cluster.local`.

## Recognize a DNS problem

A request fails with status `503` and the body `no healthy upstream` when the Router has no address for the backend. DNS is one possible cause. It happens when the DNS server answers that the name does not exist, or, with `V4_PREFERRED`, when the IPv4 lookup fails and the IPv6 lookup returns no records.

If the DNS server does not answer at all, the Router keeps using the last known addresses. With `V4_PREFERRED`, a few requests can still fail with `503` while the DNS server recovers.

To confirm the cause, enable the Router's admin interface with `ROUTER_ADMIN_ENABLED=true` and read its statistics from inside the gateway runtime container, at `http://localhost:9901/stats`:

| Statistic | What it tells you |
|---|---|
| `cluster.<name>.membership_total` | The number of known addresses of a backend. `0` means that requests to it fail with `503`. |
| `cluster.<name>.update_failure` | Lookups that failed. The last known addresses stay in use. |
| `dns.cares.not_found` | Lookups that returned "no such name" or "no records". |
| `dns.cares.timeouts` | Lookups that the DNS server did not answer in time. |
| `dns.cares.get_addr_failure` | Lookups that failed for another reason, such as an error from the DNS server. |

`cluster.<name>.update_success` also counts the "no such name" and "no records" answers, so a rising value does not prove that DNS is healthy.
