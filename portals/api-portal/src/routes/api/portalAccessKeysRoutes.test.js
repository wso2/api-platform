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
 * The Portal Access Key operations over HTTP through the real API router, so the router's own
 * choice of handler file (by the operation's OpenAPI tag, apiPortalRouter.tagToFileName) is
 * covered: a tag without a matching file answers 501, which tests that call the handlers
 * directly can't see. Runs in a child process against a throwaway SQLite database.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..', '..');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const MAPPING = path.join(PROJECT_ROOT, 'resources', 'role-to-scope-mapping.yaml');
const MOD = (rel) => JSON.stringify(path.join(PROJECT_ROOT, 'src', rel));
const DEP = (name) => JSON.stringify(require.resolve(name));
const INSTANCE_RAW = 'instance-key-for-portal-access-key-route-tests-xxxxxxxxxxxxxx';
const INSTANCE_HASH = crypto.createHash('sha256').update(INSTANCE_RAW, 'utf8').digest('hex');

const CONFIG = (dir) => `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(path.join(dir, 'portal.db'))}

[api_portal.internal_auth]
hash = "${INSTANCE_HASH}"

[api_portal.auth]
mode = "local"

[api_portal.auth.local]
public_key_path = ${JSON.stringify(path.join(dir, 'jwt.pub.pem'))}

[api_portal.auth.authorization]
mode = "scope"
role_to_scope_mapping = ${JSON.stringify(MAPPING)}
`;

const PROBE = (dir) => `
const fs = require('node:fs');
const express = require(${DEP('express')});
const { generateKeyPair, exportSPKI, SignJWT } = require(${DEP('jose')});

(async () => {
    const { publicKey, privateKey } = await generateKeyPair('RS256');
    fs.writeFileSync(${JSON.stringify(path.join(dir, 'jwt.pub.pem'))}, await exportSPKI(publicKey));
    const token = await new SignJWT({ scope: 'dp:portal_access_key:manage', org_handle: 'default' })
        .setProtectedHeader({ alg: 'RS256' }).setSubject('admin-1').setIssuedAt().setExpirationTime('5m').sign(privateKey);

    const db = require(${MOD('db/driver.js')});
    await db.execute('INSERT INTO organizations (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by) VALUES (?, ?, ?, ?, ?, ?, ?, ?)',
        ['org-uuid-a', 'test-portal', 'Default', 'default', 'idp-a', '{}', 'test', 'test']);

    const { ROUTE } = require(${MOD('utils/constants.js')});
    const app = express();
    app.use(express.json());
    // Mounted as app.js does.
    app.use(ROUTE.BASE_PATH, require(${MOD('routes/api/apiPortalRouter.js')}));
    const server = app.listen(0, '127.0.0.1');
    await new Promise((resolve) => server.once('listening', resolve));
    const base = 'http://127.0.0.1:' + server.address().port + '/api-portal/api/v0.9';

    const out = {};
    async function send(method, url, authorization, body) {
        const headers = { authorization };
        if (body !== undefined) headers['content-type'] = 'application/json';
        const res = await fetch(base + url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
        const text = await res.text();
        return { status: res.status, location: res.headers.get('location'), body: text ? JSON.parse(text) : null };
    }
    const admin = 'Bearer ' + token;
    const GROUPS = '/portal-access-keys';

    out.callInstanceKey = await send('GET', '/webhook-subscribers', 'SharedKey ${INSTANCE_RAW}');
    out.callWrongKey = await send('GET', '/webhook-subscribers', 'SharedKey ' + 'e'.repeat(64));
    out.create = await send('POST', GROUPS, admin, { displayName: 'AI Control Plane' });
    const group = GROUPS + '/' + (out.create.body || {}).id;
    const key = (out.create.body || {}).key;
    out.callAccessKey = await send('GET', '/webhook-subscribers', 'SharedKey ' + key);
    out.keyManagesKeys = await send('GET', GROUPS, 'SharedKey ' + key);
    out.list = await send('GET', GROUPS, admin);
    out.get = await send('GET', group, admin);
    out.rotate = await send('POST', group + '/rotate', admin);
    out.removeOld = await send('DELETE', group + '/keys/' + (out.create.body || {}).keyId, admin);
    out.removeLast = await send('DELETE', group + '/keys/' + (out.rotate.body || {}).keyId, admin);
    out.deleteGroup = await send('DELETE', group, admin);
    out.callAfterDelete = await send('GET', '/webhook-subscribers', 'SharedKey ' + (out.rotate.body || {}).key);

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})().catch((e) => { console.error(e); process.exit(1); });
`;

let tmpDir;
let results;

test.before(() => {
    tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-cpk-routes-'));
    const { DatabaseSync } = require('node:sqlite');
    const db = new DatabaseSync(path.join(tmpDir, 'portal.db'));
    db.exec(fs.readFileSync(SCHEMA, 'utf8'));
    db.close();
    fs.writeFileSync(path.join(tmpDir, 'config.toml'), CONFIG(tmpDir));
    const probe = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(probe, PROBE(tmpDir));
    const env = { PATH: process.env.PATH, HOME: process.env.HOME };
    // Keeps the child's coverage in the parent run's report.
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [probe, '--config', path.join(tmpDir, 'config.toml')],
        { cwd: PROJECT_ROOT, encoding: 'utf8', env });
    assert.equal(result.status, 0, `probe failed: ${result.stderr}\n${result.stdout}`);
    const line = result.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${result.stdout}\n${result.stderr}`);
    results = JSON.parse(line.slice('PROBE_JSON:'.length));
});

test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

test('a control plane calls the portal with the instance key or a Portal Access Key', () => {
    assert.equal(results.callInstanceKey.status, 200);
    assert.equal(results.callAccessKey.status, 200);
    assert.equal(results.callWrongKey.status, 401);
});

test('an admin creates, lists, reads, rotates, removes and deletes keys', () => {
    assert.equal(results.create.status, 201);
    assert.match(results.create.body.key, /^[0-9a-f]{64}$/);
    const url = `/api-portal/api/v0.9/portal-access-keys/${results.create.body.id}`;
    assert.equal(results.create.location, url);
    assert.equal(results.list.status, 200);
    assert.equal(results.list.body.list.length, 1);
    assert.equal(results.get.status, 200);
    assert.equal(results.get.body.displayName, 'AI Control Plane');
    assert.equal(results.rotate.status, 201);
    // A single key has no URL: rotate answers with the URL of the Portal Access Key.
    assert.equal(results.rotate.location, url);
    assert.equal(results.removeOld.status, 204);
    assert.equal(results.removeLast.status, 409);
    assert.equal(results.deleteGroup.status, 204);
    assert.equal(results.callAfterDelete.status, 401);
});

test('a Portal Access Key cannot manage keys', () => {
    assert.equal(results.keyManagesKeys.status, 403);
});
