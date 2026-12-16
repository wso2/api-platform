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
 * [api_portal.settings] hidden_sections through the real Settings page: loadSettingsPage with
 * the page's own templates and partials over HTTP, against a throwaway SQLite database, in a
 * child process. settingsConfig.test.js covers reading the setting and
 * settingsIntegrations.test.js the templates; this covers the controller between them, also when
 * a section's data can't be read.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const MAPPING = path.join(PROJECT_ROOT, 'resources', 'role-to-scope-mapping.yaml');
const MOD = (rel) => JSON.stringify(path.join(PROJECT_ROOT, 'src', rel));
const ORG = 'org-uuid-a';

const CONFIG = (dbFile) => `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(dbFile)}

[api_portal.auth.authorization]
role_to_scope_mapping = ${JSON.stringify(MAPPING)}
`;

const PROBE = `
// The page and its partials are found next to the main module, which is src/server.js in the portal.
require.main.filename = ${MOD('server.js')};
const express = require(${JSON.stringify(require.resolve('express'))});
const { config } = require(${MOD('config/configLoader.js')});
const db = require(${MOD('db/driver.js')});
const keyDao = require(${MOD('dao/portalAccessKeyDao.js')});
const whDao = require(${MOD('dao/webhookSubscriberDao.js')});
const portalAccessKeys = require(${MOD('utils/portalAccessKeys.js')});

(async () => {
    await db.execute('INSERT INTO organizations (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
        ['${ORG}', 'test-portal', 'Default', 'default', 'idp-a', '{}', 'test', 'test']);
    await db.execute('INSERT INTO views (uuid, org_uuid, portal_id, handle, display_name, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?)',
        ['view-1', '${ORG}', 'test-portal', 'default', 'Default', 'test', 'test']);
    await keyDao.createGroup('${ORG}', { displayName: 'Named control plane', rawKey: 'a'.repeat(64) }, 'test', 10);

    // Counts each section's reads.
    const reads = {};
    for (const [dao, name, as] of [[whDao, 'list', 'webhooks'], [keyDao, 'listGroups', 'keys']]) {
        const real = dao[name];
        dao[name] = (...args) => { reads[as]++; return real(...args); };
    }

    require(${MOD('helpers/handlebarsHelpers.js')}).registerHelpers();
    const registerPartials = require(${MOD('middlewares/registerPartials.js')});
    const { loadSettingsPage } = require(${MOD('controllers/viewConfigureController.js')});
    const app = express();
    app.use((req, res, next) => { req.orgId = '${ORG}'; req.session = {}; req.user = { sub: 'admin-1', isAdmin: true }; req.isAuthenticated = () => true; next(); });
    app.get('/api-portal/:orgName/settings', registerPartials, loadSettingsPage);
    const server = app.listen(0, '127.0.0.1');
    await new Promise((resolve) => server.once('listening', resolve));

    const load = async () => {
        const res = await fetch('http://127.0.0.1:' + server.address().port + '/api-portal/default/settings');
        return { status: res.status, html: await res.text() };
    };
    const out = {};
    for (const hidden of [[], ['webhooks'], ['portal-access-keys'], ['webhooks', 'portal-access-keys']]) {
        config.settings.hiddenSections = hidden;
        Object.assign(reads, { webhooks: 0, keys: 0 });
        out[hidden.join()] = { ...await load(), reads: { ...reads } };
    }
    // Nothing hidden, and one read failing at a time.
    config.settings.hiddenSections = [];
    for (const [name, target, fn] of [['webhooksFail', whDao, 'list'], ['keysFail', keyDao, 'listGroups'],
        ['availabilityFails', portalAccessKeys, 'isAvailable']]) {
        const real = target[fn];
        target[fn] = async () => { throw new Error('database down'); };
        out[name] = await load();
        target[fn] = real;
    }
    require('node:fs').writeFileSync(process.env.PROBE_OUT, JSON.stringify(out));
    process.exit(0);
})().catch((e) => { console.error(e); process.exit(1); });
`;

let tmpDir;
let pages;

test.before(() => {
    tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-hidden-sections-'));
    const file = (name) => path.join(tmpDir, name);
    const { DatabaseSync } = require('node:sqlite');
    const db = new DatabaseSync(file('portal.db'));
    db.exec(fs.readFileSync(SCHEMA, 'utf8'));
    db.close();
    fs.writeFileSync(file('config.toml'), CONFIG(file('portal.db')));
    fs.writeFileSync(file('probe.js'), PROBE);
    const env = { PATH: process.env.PATH, HOME: process.env.HOME, PROBE_OUT: file('out.json') };
    // Keeps the child's coverage in the parent run's report.
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [file('probe.js'), '--config', file('config.toml')],
        { cwd: PROJECT_ROOT, encoding: 'utf8', env });
    assert.equal(result.status, 0, `probe failed: ${result.stderr}\n${result.stdout}`);
    pages = JSON.parse(fs.readFileSync(file('out.json'), 'utf8'));
});

test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

const WEBHOOKS = ['data-panel="cfg-webhooks"', 'id="cfg-webhooks"', 'id="cfg-webhooks-data"', 'settings-webhooks.js'];
const KEYS = ['data-panel="cfg-access-keys"', 'id="cfg-access-keys"', 'id="cfg-access-keys-data"', 'settings-access-keys.js', 'Named control plane'];

for (const hidden of [[], ['webhooks'], ['portal-access-keys'], ['webhooks', 'portal-access-keys']]) {
    test(`Settings with hidden_sections = ${JSON.stringify(hidden)}`, () => {
        const { status, html, reads } = pages[hidden.join()];
        const webhooks = !hidden.includes('webhooks');
        const keys = !hidden.includes('portal-access-keys');
        assert.equal(status, 200);
        for (const part of WEBHOOKS) assert.equal(html.includes(part), webhooks, part);
        for (const part of KEYS) assert.equal(html.includes(part), keys, part);
        assert.equal(html.includes('>INTEGRATIONS<'), webhooks || keys, 'the heading');
        assert.ok(html.includes('id="cfg-organizations"'), 'the rest of the page');
        // A hidden section's data isn't read.
        assert.deepEqual(reads, { webhooks: webhooks ? 1 : 0, keys: keys ? 1 : 0 });
    });
}

test('Settings still loads when the webhooks or the keys cannot be read', () => {
    const { webhooksFail, keysFail, availabilityFails } = pages;
    const FAILED = 'The keys could not be loaded. Try again later.';
    for (const page of [webhooksFail, keysFail, availabilityFails]) {
        assert.equal(page.status, 200);
        assert.ok(page.html.includes('id="cfg-webhooks"'));
        assert.ok(!page.html.includes('database down'), 'no error details on the page');
    }
    // Webhooks: an empty list; the keys are unaffected.
    assert.ok(webhooksFail.html.includes('Named control plane'));
    // Keys: the panel says the read failed.
    assert.ok(keysFail.html.includes('id="cfg-access-keys"') && keysFail.html.includes(FAILED));
    assert.ok(!pages[''].html.includes(FAILED));
    // Can't tell whether keys are available: no panel.
    assert.ok(!availabilityFails.html.includes('id="cfg-access-keys"'));
});
