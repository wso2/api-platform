---
paths:
  - "**/*.toml"
  - "**/values*.yaml"
  - "**/config/**/*.go"
  - "**/*config*.go"
---

# Rule: Boolean Configuration Keys Are Named Positively

Adding a boolean to product config: a `config.toml` / `config-template.toml` key and its `koanf:"…"` struct field, a Helm `values.yaml` value, or an environment variable mapped to one.

1. **Name the feature, not its absence.** Use `enable_<feature>`, or `enabled` inside the feature's own table (`[router.access_logs] enabled = true`). Never `disable_`, `no_`, `skip_` or `_disabled`.
2. **Express an opt-out through the default.** A feature that's on unless turned off is `enable_<feature> = true` in the template, and the opt-out is `false`.
3. **Set a `true` default explicitly** in the config package's defaults (e.g. `defaultConfig()`), not via Go's `false` zero value. Test both a config without the key and one with its table present but empty, and assert both read `true`.
4. **Shipped negative keys stay.** `disable_keep_alives`, `disable_ssl_verification` and `disable_path_normalization` are in customer files. Renaming one needs a migration: accept the new positive key, keep reading the old one with a deprecation warning, and document both. Never rename as a drive-by. List-valued keys following an external convention (`no_proxy`) are out of scope.
