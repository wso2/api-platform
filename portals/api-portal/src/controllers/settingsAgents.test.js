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
 * Settings → Agents through the real Settings page: loadSettingsPage with the page's own
 * templates and partials over HTTP, against a throwaway SQLite database, in a child process.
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

const CONFIG = (dbFile, types) => `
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

[api_portal.artifacts]
enabled_types = ${JSON.stringify(types)}
`;

// Two agents (the newer one with an icon) and an API, which is not listed among the agents.
const PROBE = `
require.main.filename = ${MOD('server.js')};
const express = require(${JSON.stringify(require.resolve('express'))});
const db = require(${MOD('db/driver.js')});

(async () => {
    await db.execute('INSERT INTO organizations (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
        ['${ORG}', 'test-portal', 'Default', 'default', 'idp-a', '{}', 'test', 'test']);
    await db.execute('INSERT INTO views (uuid, org_uuid, portal_id, handle, display_name, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?)',
        ['view-1', '${ORG}', 'test-portal', 'default', 'Default', 'test', 'test']);
    const artifact = (uuid, handle, type, metadataSearch, createdAt) => db.execute(
        'INSERT INTO api_metadata (uuid, name, status, version, type, metadata_search, handle, org_uuid, portal_id, created_by, updated_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)',
        [uuid, handle + ' name', 'PUBLISHED', 'v1', type, metadataSearch, handle, '${ORG}', 'test-portal', 'test', 'test', createdAt]);
    await artifact('a-old', 'older-agent', 'Agent', JSON.stringify({ agent: { types: ['LOCAL'] } }), '2026-01-01 00:00:00');
    await artifact('a-new', 'newer-agent', 'Agent',
        JSON.stringify({ agent: { types: ['API', 'EVENT'], interfaces: [{ type: 'A2A' }, { type: 'EVENT' }] } }), '2026-06-01 00:00:00');
    await artifact('api-1', 'plain-api', 'REST', null, '2026-03-01 00:00:00');
    await db.execute('INSERT INTO api_contents (uuid, api_uuid, portal_id, file_content, type, file_name, lookup_key, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)',
        ['c-1', 'a-new', 'test-portal', Buffer.from('png'), 'IMAGE', 'icon.png', 'api-icon', 'test', 'test']);

    require(${MOD('helpers/handlebarsHelpers.js')}).registerHelpers();
    const registerPartials = require(${MOD('middlewares/registerPartials.js')});
    const { loadSettingsPage } = require(${MOD('controllers/viewConfigureController.js')});
    const app = express();
    app.use((req, res, next) => { req.orgId = '${ORG}'; req.session = {}; req.user = { sub: 'admin-1', isAdmin: true }; req.isAuthenticated = () => true; next(); });
    app.get('/api-portal/:orgName/settings', registerPartials, loadSettingsPage);
    const server = app.listen(0, '127.0.0.1');
    await new Promise((resolve) => server.once('listening', resolve));
    const res = await fetch('http://127.0.0.1:' + server.address().port + '/api-portal/default/settings');
    require('node:fs').writeFileSync(process.env.PROBE_OUT, JSON.stringify({ status: res.status, html: await res.text() }));
    process.exit(0);
})().catch((e) => { console.error(e); process.exit(1); });
`;

let tmpDir;
const load = (name, types) => {
    const file = (f) => path.join(tmpDir, `${name}-${f}`);
    const { DatabaseSync } = require('node:sqlite');
    const db = new DatabaseSync(file('portal.db'));
    db.exec(fs.readFileSync(SCHEMA, 'utf8'));
    db.close();
    fs.writeFileSync(file('config.toml'), CONFIG(file('portal.db'), types));
    fs.writeFileSync(file('probe.js'), PROBE);
    const env = { PATH: process.env.PATH, HOME: process.env.HOME, PROBE_OUT: file('out.json') };
    // Keeps the child's coverage in the parent run's report.
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [file('probe.js'), '--config', file('config.toml')],
        { cwd: PROJECT_ROOT, encoding: 'utf8', env });
    assert.equal(result.status, 0, `probe failed: ${result.stderr}\n${result.stdout}`);
    return JSON.parse(fs.readFileSync(file('out.json'), 'utf8'));
};

test.before(() => { tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-settings-agents-')); });
test.after(() => { if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true }); });

test('Settings lists the agents newest first, with their ways of use and icon, and not the APIs', () => {
    const { status, html } = load('on', ['apis', 'mcp-servers', 'agents']);
    assert.equal(status, 200);
    assert.ok(html.includes('data-panel="cfg-agents"'));
    const rows = [...html.matchAll(/id="cfg-agent-row-([^"]+)"/g)].map((m) => m[1]);
    assert.deepEqual(rows, ['newer-agent', 'older-agent']);
    const data = JSON.parse(/<script type="application\/json" id="cfg-agents-data">([\s\S]*?)<\/script>/.exec(html)[1]);
    assert.deepEqual(data.map((agent) => agent.apiHandle), ['newer-agent', 'older-agent']);
    assert.equal(data[0].kinds, 'A2A + Events');
    assert.equal(data[0].thumbnailFileName, 'icon.png');
    assert.match(data[0].thumbnailUrl, /\/agents\/newer-agent\/assets\?/);
    assert.equal(data[1].thumbnailUrl, '');
});

test('Settings has no Agents panel while agents are off', () => {
    const { status, html } = load('off', ['apis', 'mcp-servers']);
    assert.equal(status, 200);
    assert.ok(!html.includes('data-panel="cfg-agents"'));
    assert.ok(!html.includes('id="cfg-agents-data"'));
});
