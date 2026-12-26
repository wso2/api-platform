---
paths:
  - "portals/api-portal/**/*.js"
---

# Rule: JavaScript (Express) Error & Payload Standards

`portals/api-portal` route handlers, error middleware and response construction. Counterpart of `error-handling.md`. Directive numbers are cited from code; keep them stable.

1. **No leaked internals.** Never send DB-driver errors, `err.message`, `err.stack`, `err.sql`, internal service names or paths to the client. Handlers call `next(err)`. One last-registered `(err, req, res, next)` middleware logs the detail with a tracking ID and responds with `err.clientMessage` or a generic message.
2. **No vendor headers.** `app.disable('x-powered-by')`. Never set or forward `X-Amz-*`, `X-Vercel-*`, `Cf-Ray`, `Server` and the like. Use standard headers plus `X-Request-ID`.
3. **Random tracking IDs.** `crypto.randomUUID()`. Never embed a file, line, function or environment, and never use a bare `Date.now()`.
4. **Unified authentication failures.** Every auth failure returns the same `401` with `{"error": "unauthorized", "message": "Invalid or expired credentials."}`. Log the specific reason via Winston only.
