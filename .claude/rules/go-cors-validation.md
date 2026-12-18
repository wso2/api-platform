---
paths:
  - "**/*cors*"
  - "**/cors/**"
---

# Rule: Go CORS Origin Validation

Go code that matches the `Origin` header against a configured allowlist and reflects it into `Access-Control-Allow-Origin`: `httpkit/middleware/cors.go`, and the gateway `cors` policy (in the separate `gateway-controllers` repo).

1. **Exact-match plain origins.** A literal entry (`https://app.example.com`) matches by case-insensitive equality (`strings.EqualFold`), never as an unanchored `regexp` with `MatchString`, which also accepts `https://app.example.com.evil.com`, `https://evil.com/?x=https://app.example.com` and `https://appXexample.com`. Add a regression test that superstring and substring variants do not match.
2. **Regex origins get their own field and full anchoring.** Keep `allowedOrigins` (exact) separate from `allowedOriginPatterns`. Always compile patterns as `^(?:pattern)$` and reject unparseable ones at policy validation.
3. **`allowCredentials: true` needs a single exact origin.** Reject at validation time any credentials policy with a wildcard, a pattern, or anything other than one exact-match origin.
