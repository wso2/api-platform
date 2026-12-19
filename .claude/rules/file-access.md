---
paths:
  - "**/*.go"
---

# Rule: Go File Access Security Standards

Go code that reads or uploads files, extracts archives, stores file metadata, decompresses bodies, or consumes user-supplied byte streams. Directive numbers are cited from code; keep them stable.

1. **Path traversal.** Before any `os.Open`, reject null bytes and encoded traversal (`%2e%2e`, `%2f`), then resolve and prove containment with a separator-suffixed prefix check (so `/allowed/dir` can't match `/allowed/dir-other`):
   ```go
   cleaned := filepath.Clean(filepath.Join(root, filepath.FromSlash(path.Clean("/"+userInput))))
   if !strings.HasPrefix(cleaned, filepath.Clean(root)+string(filepath.Separator)) { return "", errEscapes }
   ```
2. **Filename only in storage.** Persist `filepath.Base()` only. At runtime re-derive the path by joining a server-controlled root, and never open a stored value as-is.
3. **In-memory processing.** Stream through `bytes.Buffer`/`io.Reader`. Use `os.CreateTemp` only when a library requires a path, with an OS-generated name and `defer os.Remove`, and never a user-supplied filename.
4. **Archives (zip-slip, zip bombs).** Validate every entry name before extracting anything. Reject an absolute path or `..` with an error, never a skip, so extraction is never partial. For a single needed file, match the exact normalized path and ignore the rest. Cap the entry count, and bound each entry's decompressed size at `min(CompressedSize64 × maxRatio, maxUploadBytes)` read via `io.LimitReader(rc, max+1)`.
5. **Configurable size limits.** Wrap every inbound `io.Reader` in `io.LimitReader` (or `http.MaxBytesReader`) before reading into memory. The ceiling comes from config with a safe default, never hardcoded. On overflow return a generic `413` that doesn't echo the limit.
6. **Content allowlisting; no dynamic code execution.** Sniff bytes with `http.DetectContentType` against an allowlist and never trust the declared `Content-Type` or extension. Never evaluate a user-supplied script, expression or template against the full runtime. Run it only in an engine gated by an explicit allowlist of reachable symbols (a blocklist is never enough). That includes builtins: scope `{{ env }}` to an allowlisted variable set and `{{ secret }}` to an ACL check against the resource's own owner, not tenant-wide reachability. Admin-only features are still untrusted input.
7. **Streaming decompression bombs.** Any gzip/br/deflate decoding (proxy transform, `ext_proc`, response rewrite) bounds the *decompressed* output from config. Never use an unbounded `io.ReadAll`. Check the ratio (compressed × max ratio) up front, and on chunked/streaming paths track *cumulative* emitted bytes across the whole stream, not only the first chunk.
