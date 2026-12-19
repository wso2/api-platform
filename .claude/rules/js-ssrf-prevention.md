---
paths:
  - "portals/api-portal/**/*.js"
---

# Rule: JavaScript Outbound Request Destination Validation (SSRF)

`portals/api-portal` code making an outbound `axios`/`fetch` request to a URL derived from user input: try-it proxy, spec import by URL, webhook subscribers, user-saved endpoints. The shared guard is `src/utils/destinationGuard.js`, configured under `[api_portal.server.network_security.access_control]`. Use it rather than writing a new one. URLs set by the operator in `config.toml` are trusted and not guarded. Counterpart of `ssrf-prevention.md`. Directive numbers are cited from code; keep them stable.

1. **Every user-supplied URL is untrusted.** Allow only the schemes in `allowed_schemes` (`http`/`https` at most) and reject `file:`, `data:`, `gopher:`. A hostname string check is insufficient: validate the resolved IP as close to the connection as possible.
2. **Deny private, loopback, link-local and metadata addresses at dial time and for literals.** Deny `10/8`, `172.16/12`, `192.168/16`, `127/8`, `169.254/16`, `0/8`, `::1`, `::`, `fe80::/10`, `fc00::/7`. Normalize IPv4-mapped IPv6 (`::ffff:a.b.c.d`) first. Enforce through a custom `lookup` on the `http`/`https` Agent (handle `options.all`). Node skips `lookup` for IP-literal hosts, so also check the parsed `url.hostname` (brackets stripped) with `net.isIP` + the denylist *before* the request.
3. **No auto-redirects.** `maxRedirects: 0` / `redirect: 'manual'`. Any hop that must be followed is re-validated with the same checks, one at a time, with a small cap.
4. **Bound every request** with a 5–10 s `timeout` (`AbortController` for `fetch`) and `maxContentLength`/`maxBodyLength`.
5. **No second request from response data.** Don't dereference URLs inside fetched content (`$ref`, server URLs, docs links) on the server. Return them to the browser. Don't forward upstream headers verbatim (`js-error-handling.md` directive 2).
6. **Config over hardcoding; generic rejection.** The denylist is a built-in default that config may extend. Widening it needs an explicit, off-by-default admin flag. Reject with a generic `400`/`422` and log the reason and resolved IP server-side only.
