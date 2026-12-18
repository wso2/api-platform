---
paths:
  - "portals/api-portal/**/*.js"
---

# Rule: JavaScript XML External Entity (XXE) Prevention

`portals/api-portal` code parsing XML from a user source: WSDL/SOAP upload or import by URL, XML doc preview, any XML parser fed by `req.file.buffer`, a request body or a fetched URL. The portal has no XML parser dependency today, so apply this rule before adding one. Counterpart of `xxe-xml-processing.md`.

1. **Prefer a parser without an entity engine** (`fast-xml-parser`). A DTD-aware library (`libxmljs2`) needs entity expansion, network access and DTD loading off, asserted in a unit test. `xml2js`/`sax` don't expand entities but have no depth or size bound.
2. **Bound the parse.** Check a config-sourced byte ceiling on the buffer before parsing (independent of multer, because URL imports bypass it). Reject any `<!DOCTYPE`. Cap depth where possible, and parse untrusted documents in a `worker_threads` worker with its own timeout.
3. **Server-bundled schemas only.** Never resolve `xsi:schemaLocation` or any in-document hint (XXE and SSRF, see `js-ssrf-prevention.md`).
4. **Every source and caller alike.** URL import adds fetch-time SSRF to parse-time XXE. Harden both, whether or not the caller is privileged.
