---
paths:
  - "portals/**/*.{js,jsx,ts,tsx,hbs,html}"
---

# Rule: JavaScript Output Encoding & XSS Prevention

Server-rendered templates (`portals/api-portal`, Handlebars), anything reflecting request input into HTML, and anything displaying user-uploaded content (API docs, icons, SVG). It also applies to the React portals' `.ts`/`.tsx`. `httpOnly` cookies limit blast radius but don't replace encoding. Directive numbers are cited from code; keep them stable.

1. **Encode on output, by context.** Use escaping interpolation (Handlebars `{{ }}`, JSX `{}`), never the raw form (`{{{ }}}`, `dangerouslySetInnerHTML`) on a value not sanitized per directive 2. Attribute-encode in attributes, `encodeURIComponent` in URLs, and JS-string-encode (never HTML-escape) inside `<script>`. Prefer a `data-*` attribute over inline script. Reflected query, header and form values (error pages, "you searched for", pre-filled forms) get the same treatment.
2. **Sanitize rich content with an allowlist.** User HTML and Markdown-rendered HTML go through `sanitize-html`/`dompurify` with explicit tag, attribute and scheme allowlists (no `javascript:`). Markdown passes raw HTML through. Treat SVG uploads as HTML: sanitize with an SVG-aware allowlist (no `<script>`, `on*`, `foreignObject`) *and* serve with `Content-Disposition: attachment` or from a cookie-less origin. Both are required. Detect SVG from the bytes (an `<svg>` root) and persist the detected type, not the declared one.
3. **Constraining headers.** Send a restrictive CSP via helmet (`script-src 'self'`, no `unsafe-inline`/`unsafe-eval`) on HTML responses and `X-Content-Type-Options: nosniff` everywhere. Session cookies are `httpOnly` with `SameSite=Strict`/`Lax`. `Lax` doesn't stop state-changing GETs.
4. **Every reflection surface counts.** Generic error handlers that echo `req.query` or validation messages are encoded too. Fix self-XSS findings as well; they're often reachable through a shared or admin-visible surface.
