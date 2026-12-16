/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

'use strict';

/*
 * The Settings page with and without Portal Access Keys (showPortalAccessKeys: the switch is
 * on and the database has their tables): the menu link, the panel, its script, its data and its
 * dialogs. Rendered as in settingsMonetization.test.js: the menu as it is, the other partials
 * replaced by markers.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const configLoader = path.resolve(__dirname, '../config/configLoader.js');
require.cache[configLoader] = { id: configLoader, filename: configLoader, loaded: true,
    exports: { config: { designMode: { enabled: false } } } };

const Handlebars = require('handlebars');
const { registerHelpers } = require('../helpers/handlebarsHelpers');

registerHelpers();

const SETTINGS = path.resolve(__dirname, '../pages/settings');
const read = (relative) => fs.readFileSync(path.join(SETTINGS, relative), 'utf8');
const page = read('page.hbs');
const modals = read('partials/cfg-modals.hbs');
for (const source of [page, modals]) {
    for (const [, name] of source.matchAll(/{{>\s*([\w-]+)/g)) {
        Handlebars.registerPartial(name, `[partial ${name}]`);
    }
}
Handlebars.registerPartial('cfg-nav', read('partials/cfg-nav.hbs'));
Handlebars.registerPartial('cfg-modals', modals);
const renderPage = Handlebars.compile(page);

function render(showPortalAccessKeys) {
    const context = { basePath: '/portal', slots: {}, showMonetization: true, showIntegrations: true, showWebhooks: true, showPortalAccessKeys, portalAccessKeys: [] };
    const html = renderPage(context);
    return { html, scripts: context.slots.scripts || '' };
}

const PARTS = ['data-panel="cfg-access-keys"', '[partial cfg-access-keys-panel]', '[partial cfg-access-keys-modals]', 'id="cfg-access-keys-data"'];

test('with Portal Access Keys available, Settings has their menu link, panel, data, script and dialogs', () => {
    const { html, scripts } = render(true);
    for (const part of PARTS) assert.ok(html.includes(part), part);
    assert.ok(scripts.includes('/technical-scripts/settings-access-keys.js'));
});

test('without them, Settings leaves all of that out and the rest is unchanged', () => {
    const shown = render(true);
    const hidden = render(false);
    for (const part of PARTS) assert.ok(!hidden.html.includes(part), part);
    assert.ok(!hidden.scripts.includes('settings-access-keys.js'));
    for (const panel of ['cfg-organizations', 'cfg-plans', 'cfg-webhooks', 'cfg-keymanagers']) {
        assert.ok(hidden.html.includes(`data-panel="${panel}"`), panel);
    }
    const others = (scripts) => scripts.split('\n').filter((line) => !line.includes('settings-access-keys.js'));
    assert.deepEqual(others(hidden.scripts), others(shown.scripts));
});

test('the panel states the per-organization limit and names each Delete button', () => {
    const panel = Handlebars.compile(read('partials/cfg-access-keys-panel.hbs'));
    const html = panel({ portalAccessKeyLimit: 10, portalAccessKeys: [{ id: 'g1', displayName: 'AI CP <prod>', createdAt: null }] });
    assert.match(html, /Up to 10 per organization/);
    assert.match(html, /data-limit="10"/);
    assert.match(html, /aria-label="Delete AI CP &lt;prod&gt;"/);
});

test('a failed read says so (as the Revenue panel does), instead of "No keys yet"; Create is off', () => {
    const panel = Handlebars.compile(read('partials/cfg-access-keys-panel.hbs'));
    const failed = panel({ portalAccessKeyLimit: 10, portalAccessKeys: [], portalAccessKeysLoadError: true });
    assert.match(failed, /The keys could not be loaded\. Try again later\./);
    assert.doesNotMatch(failed, /No keys yet/);
    assert.match(failed, /id="cfg-add-access-key-btn"[^>]*disabled/);
    const empty = panel({ portalAccessKeyLimit: 10, portalAccessKeys: [] });
    assert.match(empty, /No keys yet/);
    assert.doesNotMatch(empty, /id="cfg-add-access-key-btn"[^>]*disabled/);
});

test('rotating happens in the key dialog: Rotate, then the new key, then the keys; no confirm dialog', () => {
    const html = Handlebars.compile(read('partials/cfg-access-keys-modals.hbs'))({});
    const order = ['id="cfg-access-key-detail-rotate"', 'id="access-key-rotated-value"', 'id="cfg-access-key-detail-keys"'].map((part) => html.indexOf(part));
    assert.ok(order.every((at) => at > 0));
    assert.deepEqual(order, [...order].sort((a, b) => a - b));
    assert.doesNotMatch(html, /cfg-rotate-access-key-modal/);
    // The API holds the key limit, so Rotate is never off for it.
    assert.doesNotMatch(html, /id="cfg-access-key-detail-rotate"[^>]*disabled/);
});
