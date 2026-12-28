# Stoplight Elements

Vendored copy of [`@stoplight/elements`](https://www.npmjs.com/package/@stoplight/elements) 9.0.30 (Apache-2.0), used by
`src/pages/partials/api-specification.hbs` to show REST API definitions. `styles.min.css` is unmodified.

## Change from upstream

Links in API descriptions are shown as links. Upstream replaces links to some sites (gists, videos and so on) with
embedded content. In `web-components.min.js` the embed step is removed from the Markdown pipeline:

```diff
-,HE)).use(BE).use(
+,HE)).use(
```

A second banner line at the top of the file records the change.

## Updating

1. Download `web-components.min.js`, `web-components.min.js.LICENSE.txt`, `LICENSE` and `styles.min.css` for the new version.
2. Remove the embed step again. The minified names change between versions: look for the plugin that visits `a` elements
   and calls the provider list containing `provider_name:"GitHub"`, and remove its single `.use(...)` call.
3. Add the banner line, and update the version here and the checksum in `src/utils/apiSpecViewer.test.js`.
