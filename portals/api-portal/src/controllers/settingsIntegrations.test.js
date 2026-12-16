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
 * [api_portal.settings] hidden_sections, as the Settings page shows it: Webhooks and Portal
 * Access Keys can each be left out (showWebhooks, showPortalAccessKeys), and the Integrations
 * heading goes when both are (showIntegrations). Rendered as in settingsMonetization.test.js.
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

function render({ webhooks, keys }) {
    const context = { basePath: '/portal', slots: {}, showMonetization: true, showWebhooks: webhooks,
        showPortalAccessKeys: keys, showIntegrations: webhooks || keys, webhookSubscribers: [], portalAccessKeys: [] };
    const html = renderPage(context);
    return html + (context.slots.scripts || '');
}

const HEADING = '>INTEGRATIONS<';
const WEBHOOKS = ['data-panel="cfg-webhooks"', '[partial cfg-webhooks-panel]', 'id="cfg-webhooks-data"',
    'id="cfg-delete-webhook-modal"', '/technical-scripts/settings-webhooks.js'];
const KEYS = ['data-panel="cfg-access-keys"', '[partial cfg-access-keys-panel]', '[partial cfg-access-keys-modals]',
    'id="cfg-access-keys-data"', '/technical-scripts/settings-access-keys.js'];
const links = (out) => [...out.matchAll(/data-panel="([^"]+)"/g)].map((m) => m[1]);

for (const webhooks of [true, false]) {
    for (const keys of [true, false]) {
        test(`Settings with Webhooks ${webhooks ? 'shown' : 'hidden'} and Portal Access Keys ${keys ? 'shown' : 'hidden'}`, () => {
            const out = render({ webhooks, keys });
            for (const part of WEBHOOKS) assert.equal(out.includes(part), webhooks, part);
            for (const part of KEYS) assert.equal(out.includes(part), keys, part);
            assert.equal(out.includes(HEADING), webhooks || keys, 'the heading');
            // Every other menu link stays.
            const gone = [!webhooks && 'cfg-webhooks', !keys && 'cfg-access-keys'];
            assert.deepEqual(links(out), links(render({ webhooks: true, keys: true })).filter((id) => !gone.includes(id)));
        });
    }
}
