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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

'use strict';

/*
 * [api_portal.agent_keys] enabled, left at its default (off), on a database that hasn't had the agent key
 * upgrade: no key_managers.supports_agents column and no oauth2_consumer_key_agent_mappings table. Key
 * managers, application keys, an application's keys and deleting an organization must all work, and agent
 * key requests are refused instead of failing on the missing table.
 *
 * The services run in a child process, as configLoader needs --config at load.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const ORG = 'org-uuid-1';

const SECURITY = `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"
`;

const CONFIG = (dbFile, extra = '') => `${SECURITY}
[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(dbFile)}
${extra}
[[api_portal.key_manager]]
id   = "from-config"
name = "Config KM"
type = "provision"
token_endpoint        = "https://idp.example.com/oauth2/token"
registration_endpoint = "https://idp.example.com/oauth2/register"

  [api_portal.key_manager.auth]
  method        = "client_credentials"
  client_id     = "inert"
  client_secret = "inert"
`;

const PROBE = (root) => `
const path = require('path');
const root = ${JSON.stringify(root)};
const kmSvc = require(path.join(root, 'src/services/keyManagerService'));
const keySvc = require(path.join(root, 'src/services/oauth2KeyService'));
const agentSvc = require(path.join(root, 'src/services/agentKeyService'));
const orgDao = require(path.join(root, 'src/dao/organizationDao'));
const db = require(path.join(root, 'src/db/driver'));
const util = require(path.join(root, 'src/utils/util'));
const { agentKeysEnabled } = require(path.join(root, 'src/config/agentKeysSwitch'));
const out = { enabled: agentKeysEnabled() };

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200, headers: {},
            status(c) { this.statusCode = c; return this; },
            setHeader(k, v) { this.headers[k] = v; },
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}
const as = (extra) => Object.assign({ orgId: ${JSON.stringify(ORG)}, user: { sub: 'dev-1', isAdmin: true },
    baseUrl: '/api', path: '/oauth2-keys', query: {}, params: {}, body: {} }, extra || {});
const km = (extra) => ({ displayName: 'Imports', tokenEndpoint: 'https://idp.example.com/oauth2/token', ...extra });

(async () => {
    // Key managers
    out.kmCreated = await call(kmSvc.createKeyManager, as({ body: km({ id: 'imports' }) }));
    out.kmCreatedFalse = await call(kmSvc.createKeyManager, as({ body: km({ id: 'imports-2', supportsAgents: false }) }));
    out.kmCreateAgents = await call(kmSvc.createKeyManager, as({ body: km({ id: 'imports-3', supportsAgents: true }) }));
    out.kmCreateEndpoint = await call(kmSvc.createKeyManager, as({ body: km({ id: 'thunder', provisioning: {
        type: 'thunderid', registrationEndpoint: 'https://idp.example.com/oauth2/dcr/register',
        agentRegistrationEndpoint: 'https://idp.example.com/agents',
        auth: { method: 'client_credentials', clientId: 'c', clientSecret: 's' } } }) }));
    out.kmUpdated = await call(kmSvc.updateKeyManager, as({ params: { kmId: 'imports' }, body: km({ displayName: 'Imports 2' }) }));
    out.kmUpdateFalse = await call(kmSvc.updateKeyManager, as({ params: { kmId: 'imports' }, body: km({ supportsAgents: false }) }));
    out.kmUpdateAgents = await call(kmSvc.updateKeyManager, as({ params: { kmId: 'imports' }, body: km({ supportsAgents: true }) }));
    out.kmGet = await call(kmSvc.getKeyManager, as({ params: { kmId: 'imports' } }));
    out.kmList = await call(kmSvc.getKeyManagers, as());
    out.metadata = await call(keySvc.getKeyManagerMetadata, as());
    out.metadataAgents = await call(keySvc.getKeyManagerMetadata, as({ query: { subjectType: 'AGENT' } }));

    // Application keys
    out.keyCreated = await call(keySvc.createOAuth2Key, as({ body: { keyManagerId: 'imports',
        properties: { client_name: 'shop', consumerKey: 'shop-client' } } }));
    const keyId = out.keyCreated.body && out.keyCreated.body.keyId;
    out.keyList = await call(keySvc.listOAuth2Keys, as());
    out.keyListAgents = await call(keySvc.listOAuth2Keys, as({ query: { subjectType: 'AGENT' } }));
    out.keyGet = await call(keySvc.getOAuth2Key, as({ params: { keyId } }));
    out.keyUpdate = await call(agentSvc.updateOAuth2Key, as({ params: { keyId }, body: { properties: { client_name: 'shop' } } }));
    const actor = util.resolveActor(as());
    await db.execute(\`INSERT INTO applications (uuid, org_uuid, portal_id, created_by, display_name, handle, updated_by)
        VALUES (?,?,?,?,?,?,?)\`, ['app-1', ${JSON.stringify(ORG)}, 'test-portal', actor, 'Shop', 'shop-app', actor]);
    out.associated = await call(keySvc.associateOAuth2KeyApplication, as({ params: { keyId }, body: { applicationId: 'shop-app' } }));
    out.appKeys = await call(keySvc.listApplicationOAuth2Keys, as({ params: { applicationId: 'shop-app' } }));
    out.dissociated = await call(keySvc.dissociateOAuth2KeyApplication, as({ params: { keyId } }));
    out.keyDeleted = await call(keySvc.deleteOAuth2Key, as({ params: { keyId } }));

    // An organization holding a key is deleted without touching the agent key table.
    await call(keySvc.createOAuth2Key, as({ body: { keyManagerId: 'imports',
        properties: { client_name: 'left', consumerKey: 'left-client' } } }));
    try {
        await db.withTransaction(async (t) => orgDao.delete("default", t));
        out.orgDeleted = 'ok';
    } catch (e) {
        out.orgDeleted = String(e && e.message);
    }

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

/*
 * Seeds a database from the current schema, then takes away the agent key column and table, as on a
 * database that predates them. Returns the probe's output for a config with the given extra settings.
 */
function run(extraConfig) {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-aks-'));
    try {
        const dbFile = path.join(tmpDir, 'portal.db');
        const seed = path.join(tmpDir, 'seed.js');
        fs.writeFileSync(seed, `
            const fs = require('fs');
            const { DatabaseSync } = require('node:sqlite');
            const db = new DatabaseSync(${JSON.stringify(dbFile)});
            db.exec(fs.readFileSync(${JSON.stringify(SCHEMA)}, 'utf8'));
            db.exec('DROP TABLE oauth2_consumer_key_agent_mappings');
            db.exec('ALTER TABLE key_managers DROP COLUMN supports_agents');
            db.prepare(\`INSERT INTO organizations (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by)
                VALUES (?,?,?,?,?,?,?,?)\`).run(${JSON.stringify(ORG)}, 'test-portal', 'Default', 'default', 'idp-1', '{}', 'test', 'test');
            db.close();
        `);
        const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
        assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);
        const cfg = path.join(tmpDir, 'config.toml');
        fs.writeFileSync(cfg, CONFIG(dbFile, extraConfig));
        const runner = path.join(tmpDir, 'probe.js');
        fs.writeFileSync(runner, PROBE(PROJECT_ROOT));
        const result = spawnSync(process.execPath, [runner, '--config', cfg], {
            cwd: PROJECT_ROOT, encoding: 'utf8', env: { PATH: process.env.PATH, HOME: process.env.HOME },
        });
        assert.equal(result.status, 0, `probe failed: ${result.stderr}`);
        const line = result.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
        assert.ok(line, `no PROBE_JSON: ${result.stdout}\n${result.stderr}`);
        return JSON.parse(line.slice('PROBE_JSON:'.length));
    } finally {
        fs.rmSync(tmpDir, { recursive: true, force: true });
    }
}

let _off;
const off = () => { _off = _off || run(''); return _off; };
const OFF_MESSAGE = 'AI agent keys are not enabled in this portal.';
const message = (r) => r.body && r.body.message;

test('agent keys are off by default', () => {
    assert.strictEqual(off().enabled, false);
});

test('off, on a database without the agent key column: key managers are created, read and updated', () => {
    const r = off();
    for (const name of ['kmCreated', 'kmCreatedFalse']) {
        assert.strictEqual(r[name].status, 201, `${name}: ${JSON.stringify(r[name].body)}`);
        assert.strictEqual(r[name].body.supportsAgents, undefined, name);
    }
    for (const name of ['kmUpdated', 'kmUpdateFalse', 'kmGet', 'kmList']) {
        assert.strictEqual(r[name].status, 200, `${name}: ${JSON.stringify(r[name].body)}`);
    }
    assert.strictEqual(r.kmGet.body.displayName, 'Imports');
    assert.strictEqual(r.kmGet.body.supportsAgents, undefined);
});

test('off: agent settings on a key manager are refused, not stored', () => {
    const r = off();
    for (const name of ['kmCreateAgents', 'kmCreateEndpoint', 'kmUpdateAgents']) {
        assert.strictEqual(r[name].status, 400, `${name}: ${JSON.stringify(r[name].body)}`);
        assert.strictEqual(message(r[name]), OFF_MESSAGE, name);
    }
});

test('off: no key manager is offered for agents, and the metadata of the rest is unchanged', () => {
    const r = off();
    assert.strictEqual(r.metadata.status, 200, JSON.stringify(r.metadata.body));
    const ids = r.metadata.body.list.map((m) => m.id).sort();
    assert.deepStrictEqual(ids, ['from-config', 'imports', 'imports-2']);
    for (const entry of r.metadata.body.list) {
        assert.strictEqual(entry.supportsAgents, undefined, entry.id);
        assert.strictEqual(entry.agentKeys, undefined, entry.id);
    }
    assert.strictEqual(r.metadataAgents.status, 200);
    assert.deepStrictEqual(r.metadataAgents.body.list, []);
});

test('off, on a database without the agent key table: application keys work end to end', () => {
    const r = off();
    assert.strictEqual(r.keyCreated.status, 201, JSON.stringify(r.keyCreated.body));
    assert.strictEqual(r.keyCreated.body.subjectType, 'APPLICATION');
    assert.strictEqual(r.keyList.status, 200, JSON.stringify(r.keyList.body));
    assert.deepStrictEqual(r.keyList.body.list.map((k) => k.subjectType), ['APPLICATION']);
    assert.strictEqual(r.keyListAgents.status, 200);
    assert.deepStrictEqual(r.keyListAgents.body.list, []);
    assert.strictEqual(r.keyGet.status, 200, JSON.stringify(r.keyGet.body));
    assert.strictEqual(r.keyGet.body.subjectType, 'APPLICATION');
    assert.notStrictEqual(r.keyUpdate.status, 'THREW', JSON.stringify(r.keyUpdate.body));
    assert.notStrictEqual(r.keyUpdate.status, 500, JSON.stringify(r.keyUpdate.body));
    assert.strictEqual(r.associated.status, 200, JSON.stringify(r.associated.body));
    assert.strictEqual(r.appKeys.status, 200, JSON.stringify(r.appKeys.body));
    assert.deepStrictEqual(r.appKeys.body.list.map((k) => k.subjectType), ['APPLICATION']);
    assert.strictEqual(r.dissociated.status, 204, JSON.stringify(r.dissociated.body));
    assert.strictEqual(r.keyDeleted.status, 204, JSON.stringify(r.keyDeleted.body));
});

test('off, on a database without the agent key table: an organization holding keys is deleted', () => {
    assert.strictEqual(off().orgDeleted, 'ok');
});

test('on, the same database fails where agent keys need the upgrade: the switch is what keeps it working', () => {
    // A positive control for the tests above: with agent keys on, the missing column is written and fails.
    const r = run('\n[api_portal.agent_keys]\nenabled = true\n');
    assert.strictEqual(r.enabled, true);
    assert.strictEqual(r.kmCreated.status, 500, JSON.stringify(r.kmCreated.body));
    assert.strictEqual(r.orgDeleted === 'ok', false, 'deleting the organization uses the missing table');
});

/*
 * The startup check: [api_portal.agent_keys] takes only enabled, and only true or false. A quoted
 * "false" would otherwise read as on.
 */
function boot(extra) {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-aks-boot-'));
    try {
        const cfg = path.join(tmpDir, 'config.toml');
        fs.writeFileSync(cfg, `${SECURITY}\n${extra}\n`);
        const runner = path.join(tmpDir, 'boot.js');
        fs.writeFileSync(runner, `
            const { agentKeysEnabled } = require(${JSON.stringify(path.join(__dirname, 'agentKeysSwitch.js'))});
            process.stdout.write('ENABLED ' + agentKeysEnabled() + '\\n');
        `);
        return spawnSync(process.execPath, [runner, '--config', cfg], {
            cwd: PROJECT_ROOT, encoding: 'utf8', env: { PATH: process.env.PATH, HOME: process.env.HOME },
        });
    } finally {
        fs.rmSync(tmpDir, { recursive: true, force: true });
    }
}

test('the switch reads true and false, and refuses anything else at startup', () => {
    assert.match(boot('[api_portal.agent_keys]\nenabled = true').stdout, /ENABLED true/);
    assert.match(boot('[api_portal.agent_keys]\nenabled = false').stdout, /ENABLED false/);
    assert.match(boot('').stdout, /ENABLED false/);
    const quoted = boot('[api_portal.agent_keys]\nenabled = "false"');
    assert.strictEqual(quoted.status, 1);
    assert.match(quoted.stderr, /agent_keys\.enabled must be true or false \(unquoted\)/);
    const unknown = boot('[api_portal.agent_keys]\nenable = true');
    assert.strictEqual(unknown.status, 1);
    assert.match(unknown.stderr, /\[api_portal\.agent_keys\] has unknown setting\(s\): enable/);
});
