---
paths:
  - "**/*.go"
---

# Rule: Go Outbound Request Destination Validation (SSRF)

Go code making an outbound request to a destination derived from tenant or user input. Examples: WebSub/webhook callbacks (`event-gateway/gateway-runtime/internal/subscription`, `.../connectors/receiver/websub`), the gateway's REST/MCP/LLM upstream validators (`gateway/gateway-controller/pkg/config/{api,mcp,llm}_validator.go`), try-it/test-invoke, spec import by URL, WS-Addressing `ReplyTo`/`FaultTo`, and URLs taken from proxied or LLM-generated content.

Out of scope: destinations an operator sets in `config.toml` (control plane, IdP, collectors, proxy, policy system parameters, `[[key_manager]]`). They are trusted, and in-cluster private endpoints there must keep working. Do not add a guard to them. Directive numbers are cited from code; keep them stable.

1. **Every tenant/user-supplied URL is untrusted.** Never hand it straight to `http.Client`. Allow `http`/`https`, reject `file`, `gopher`, `ftp`, `dict`. Validate the resolved IP, not the hostname string (DNS rebinding).
2. **Deny private, loopback, link-local and metadata ranges at dial time.** RFC 1918, `127.0.0.0/8`, `::1`, `169.254.0.0/16`, `fe80::/10`, `169.254.169.254`, `fd00:ec2::254`. Enforce in `net.Dialer.Control`/`DialContext`, not a one-time pre-check. Don't auto-follow redirects (`CheckRedirect` → `http.ErrUseLastResponse`). If one must be followed, re-validate each hop.
3. **Webhooks: validate at registration and before every delivery.** DNS can change in between. Bound each delivery with connect/read timeouts and a response-size cap.
4. **No second request steered by a header, body or redirect.** "Reply to this address" fields get the full directive 1–2 validation, or are rejected if the feature isn't required. A per-request backend override is checked against that API's configured backend allowlist.
5. **Config, not hardcoding; generic rejection.** Ship the denylist as a built-in default that operators may extend. Widening it needs an explicit, off-by-default admin opt-in. The config lives under `[<component>.server.network_security.access_control]`: never put "SSRF" in a config key, table or template comment. A rejection is a generic `400`/`422` that never says why. Log the resolved IP internally only.
6. **One shared helper.** Implement the scheme/IP/metadata checks once (`httpkit/netguard`, `httpkit/httpclient`; the platform-api client is in `internal/utils/guarded_http_client.go`) and call it from every validator: REST, MCP, LLM provider/proxy, WebSub. A new upstream kind reuses it. Add a rejection test per upstream kind covering loopback, RFC 1918, link-local and metadata.
