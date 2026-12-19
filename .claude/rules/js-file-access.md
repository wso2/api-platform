---
paths:
  - "portals/api-portal/**/*.js"
---

# Rule: JavaScript (Node.js/Express) File Access Security

`portals/api-portal` uploads (multer `memoryStorage()`, so bytes are in `req.file.buffer`), archive extraction (`unzipper`), disk reads, and user-supplied byte streams. Counterpart of `file-access.md`. Directive numbers are cited from code; keep them stable.

1. **Path traversal.** Strip null bytes and decode `%2e`/`%2f` before resolving, then resolve inside the root and prove containment with a separator-suffixed prefix: `path.resolve(root, path.basename(input))` must `startsWith(path.resolve(root) + path.sep)`. Never build a path by concatenation.
2. **Filename only in storage.** Persist `path.basename()` only, and re-derive the real path from a server-controlled root at read time.
3. **In-memory processing.** Work from `req.file.buffer` (`Buffer`, `stream.Readable.from`, `unzipper.Open.buffer`). Write to disk only when a library requires a path, under a `crypto.randomUUID()` name, never `req.body.filename`, and `fs.unlink` it in `finally`.
4. **Archives.** Reject (throw, never skip) any entry with an absolute path, `..` or a null byte. For a single file, match the exact normalized entry path and `autodrain()` the rest. Cap the entry count. Bound decompressed bytes at `min(compressedSize × maxZipRatio, maxUploadBytes)` with a running counter on the stream.
5. **Configurable limits.** multer `limits.fileSize`, max ZIP entries and max ZIP ratio come from the portal's `config.toml` (env overrides `APIP_AP_*`) with safe defaults, never hardcoded. Overflow returns a generic `413` that doesn't echo the limit.
6. **Content allowlisting; no code execution.** Sniff the buffer against an allowlist and never trust `req.file.mimetype` or the extension. SVG is markup: handle it per `js-output-encoding-xss.md` directive 2. Never pass user content to `eval`, `new Function`, `vm.*` or a template compile step (SSTI is RCE), even for admin-only uploads.
