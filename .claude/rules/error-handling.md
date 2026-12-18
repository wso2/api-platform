---
paths:
  - "**/*.go"
---

# Rule: Go Error & Payload Validation Standards

Go code that builds HTTP/gRPC responses, errors, middleware or payloads. Directive numbers are cited from code; keep them stable.

1. **Zero internal exposure.** Never return raw DB errors (`sql.ErrNoRows`), stack traces, internal service names, network topology or file paths to a client. Wrap with `fmt.Errorf("...: %w", err)` for internal logs and map to a sterile user-facing error before marshaling.
2. **No vendor/infrastructure headers.** Never set or forward `X-Amz-*`, `X-Cloudflare-*`, `Cf-Ray`, `X-Vercel-*` and the like. Use standard headers plus `X-Request-ID`.
3. **No source-tagged IDs.** Tracking IDs, error tokens and correlation keys come from a high-entropy source (UUIDv4, `crypto/rand`, ULID). Never embed a file, function, line, environment or timestamp (`"AUTH_FAILED_LINE_82_"+ts`).
4. **Unified authentication failures.** Every auth failure (invalid, expired, missing or revoked credential) returns the same `401` with `{"error": "unauthorized", "message": "Invalid or expired credentials."}`. Log the specific reason internally. The response writer never branches on it.
5. **Don't disclose a secret/resource handle on lookup failure.** Never echo the handle, or any part of it, in the response, because it confirms the resource exists. In standard logs write a keyed hash (HMAC-SHA256, key from config) and keep the raw handle for a restricted audit sink. Where practical, make the response shape and latency identical for "doesn't exist" and "exists but failed to resolve".
