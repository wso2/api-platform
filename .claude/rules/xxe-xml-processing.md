---
paths:
  - "**/*.go"
---

# Rule: Go XML External Entity (XXE) Prevention

Go code parsing XML from a user-supplied source: WSDL/SOAP import, XML spec upload, payload transformation or schema validation in the gateway/policy engine, or any `Decoder`/`Unmarshal` fed by a request, upload or fetched URL. Today the repo only *emits* XML (`xml.Marshal` in policy-engine `faultformat`). Apply this rule from the first line that parses it.

1. **`encoding/xml` isn't automatically safe.** It has no DTD/entity engine but no depth or size bound either, and other linked libraries (cgo `libxml2`) may expand entities. Audit each XML dependency. If a DTD-aware library is used, turn off DTD loading, entity expansion and network access, and assert that in a test. Reject any `<!DOCTYPE` before parsing.
2. **Bound the parse.** Read through a config-sourced `io.LimitReader` (`file-access.md` directive 5), track element depth via the streaming `Token()` API, and wrap read+parse in a `context` deadline tighter than the request timeout, checking `ctx.Err()` per token.
3. **Server-bundled schemas only.** Validate WSDL/XSD/SOAP against a `go:embed`-loaded schema map. Never resolve `xsi:schemaLocation` or any in-document URI (an SSRF vector, see `ssrf-prevention.md`). Ignore or strip such hints.
4. **Every source and every caller alike.** Import-by-URL carries fetch-time SSRF risk on top of parse-time XXE. Harden both, whether the caller is anonymous or an admin.
