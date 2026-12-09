/*
 * Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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
 * When Portal Access Keys are available: [api_portal.portal_access_keys] enabled and the
 * database has their tables. Each case runs against its own throwaway SQLite database in a
 * child process (the config loader reads its files at module load):
 *
 *   - tables missing (an upgraded database): the portal works as before the feature, warns
 *     once at startup, and still deletes organizations;
 *   - switched off: no lookup and no log; keys already made stop working, are kept, are
 *     still removed with their organization, and work again once switched back on;
 *   - a database failure while looking: fails closed and is asked again, not kept as "off";
 *   - design mode (no database): off, with no lookup.
 */

const test = require('node:test');
const assert = require('node:assert');
const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const MAPPING = path.join(PROJECT_ROOT, 'resources', 'role-to-scope-mapping.yaml');
const MOD = (rel) => JSON.stringify(path.join(PROJECT_ROOT, 'src', rel));

const ORG_A = 'org-uuid-a';
const ORG_B = 'org-uuid-b';
const INSTANCE_RAW = 'instance-key-for-portal-access-key-switch-tests-xxxxxxxxxxxxxx';
const INSTANCE_HASH = crypto.createHash('sha256').update(INSTANCE_RAW, 'utf8').digest('hex');

const DESIGN_MODE = `
[api_portal.design_mode]
enabled = true
path_to_layout = "./src/defaultContent/"
api_samples_path = "./samples/apis/"
mcp_samples_path = "./samples/mcps/"
subscription_plans_path = "./samples/subscription-plans.yaml"
applications_path = "./samples/applications.yaml"
`;

const CONFIG = (dbFile, enabled, designMode) => `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(dbFile)}

[api_portal.internal_auth]
hash = "${INSTANCE_HASH}"

[api_portal.auth.authorization]
mode = "role"
role_to_scope_mapping = ${JSON.stringify(MAPPING)}

[api_portal.portal_access_keys]
enabled = ${enabled}
${designMode ? DESIGN_MODE : ''}`;

// Shared by every case: helpers, and spies on the logger and on the tables lookup.
const PRELUDE = `
const logger = require(${MOD('config/logger.js')});
const warnings = [];
const realWarn = logger.warn.bind(logger);
logger.warn = (msg, meta) => { warnings.push(String(msg)); return realWarn(msg, meta); };

const db = require(${MOD('db/driver.js')});
let lookups = 0;
let failNextLookup = false;
const realQuery = db.query;
db.query = (sql, params) => {
    if (/WHERE 1 = 0/.test(sql)) {
        lookups++;
        if (failNextLookup) { failNextLookup = false; return Promise.reject(new Error('connection refused')); }
    }
    return realQuery(sql, params);
};

const pak = require(${MOD('utils/portalAccessKeys.js')});
const svc = require(${MOD('services/controlPlaneKeyService.js')});
const handler = require(${MOD('routes/api/handlers/portalAccessKeysHandler.js')});
const orgDao = require(${MOD('dao/organizationDao.js')});
const { authResolver } = require(${MOD('middlewares/authMiddleware.js')});
const { config } = require(${MOD('config/configLoader.js')});
const out = {};

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            headersSent: false,
            status(c) { this.statusCode = c; return this; },
            json(b) { this.headersSent = true; resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { this.headersSent = true; resolve({ status: this.statusCode, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res, (err) => resolve({ status: err ? (err.status || 'ERR') : 'NEXT' })))
            .catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}
const admin = (orgId, extra) => Object.assign({ orgId, auth: { userId: 'admin-1' }, user: { sub: 'admin-1' },
    query: {}, params: {}, body: {}, headers: {} }, extra || {});
function resolve(authorization) {
    const req = { headers: { authorization } };
    return new Promise((done) => authResolver(req, {}, (err) => done({ status: err ? err.status : 200, req })));
}
const count = async (table, orgId) => (await realQuery('SELECT COUNT(*) AS n FROM ' + table + ' WHERE org_uuid = ?', [orgId]))[0].n;
// Keys by the ids their groups had, so a key left behind without its group is counted too.
const groupIds = async (orgId) => (await realQuery('SELECT uuid FROM control_plane_key_groups WHERE org_uuid = ?', [orgId])).map((g) => g.uuid);
const countKeys = async (ids) => (await realQuery('SELECT COUNT(*) AS n FROM control_plane_keys WHERE group_uuid IN ('
    + ids.map(() => '?').join(', ') + ')', ids))[0].n;
const finish = () => { process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n'); process.exit(0); };
`;

const CASES = {
    // The database fails under each key operation: every handler answers 500 with its own
    // message (no key, no stack), and a failed "last used" write is only logged.
    dbFails: { enabled: true, body: `
    const dao = require(${MOD('dao/controlPlaneKeyDao.js')});
    const cpAuth = require(${MOD('middlewares/controlPlaneKeyAuth.js')});
    const created = await call(svc.createControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, { body: { displayName: 'CP A' } }));
    const gid = created.body.id;
    const boom = async () => { throw new Error('database down'); };
    // The key's organization can't be checked (multi-organization off): fail closed with 500.
    {
        const orgContext = require(${MOD('utils/orgContext.js')});
        const realPinned = orgContext.isPinnedOrg;
        orgContext.isPinnedOrg = boom;
        try { out.orgCheckFails = (await resolve('SharedKey ' + created.body.key)).status; }
        finally { orgContext.isPinnedOrg = realPinned; }
    }
    const saved = {};
    for (const name of ['createGroup', 'listGroups', 'getGroup', 'deleteGroup', 'addKey', 'deleteKey', 'touchLastUsed']) {
        saved[name] = dao[name]; dao[name] = boom;
    }
    try {
        const p = { params: { controlPlaneKeyGroupId: gid, controlPlaneKeyId: 'k' } };
        out.create = await call(svc.createControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, { body: { displayName: 'CP B' } }));
        out.list = await call(svc.getControlPlaneKeyGroups, admin(${JSON.stringify(ORG_A)}));
        out.get = await call(svc.getControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, p));
        out.del = await call(svc.deleteControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, p));
        out.rotate = await call(svc.addControlPlaneKey, admin(${JSON.stringify(ORG_A)}, p));
        out.remove = await call(svc.deleteControlPlaneKey, admin(${JSON.stringify(ORG_A)}, p));
        warnings.length = 0;
        cpAuth.recordUse({ uuid: 'k1' });
        await new Promise((r) => setTimeout(r, 50));
        out.recordUseWarned = warnings.some((w) => w.includes('Could not record control plane key use'));
    } finally {
        Object.assign(dao, saved);
    }
    pak.resetForTests();
    out.availableAfterReset = await pak.isAvailable();
    finish();` },

    // The key is committed before its group is read back: if that read fails, the 201 still
    // carries the key (the admin can't get it any other way).
    readBackFails: { enabled: true, body: `
    const dao = require(${MOD('dao/controlPlaneKeyDao.js')});
    const realGetGroup = dao.getGroup;
    dao.getGroup = async () => { throw new Error('read failed'); };
    try {
        const created = await call(svc.createControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, { body: { displayName: 'CP A' } }));
        out.createStatus = created.status;
        out.createHasKey = typeof created.body.key === 'string' && created.body.key.length === 64;
        out.createId = !!created.body.id && !!created.body.keyId;
        out.createName = created.body.displayName;
        const rotated = await call(svc.addControlPlaneKey, admin(${JSON.stringify(ORG_A)}, { params: { controlPlaneKeyGroupId: created.body.id } }));
        out.rotateStatus = rotated.status;
        out.rotateHasKey = typeof rotated.body.key === 'string' && rotated.body.key.length === 64;
        out.keysStored = await countKeys(await groupIds(${JSON.stringify(ORG_A)}));
    } finally {
        dao.getGroup = realGetGroup;
    }
    finish();` },

    // Only the keys table missing: the organization's groups are still removed.
    keysTableMissing: { enabled: true, dropKeysTableOnly: true, body: `
    await db.execute('INSERT INTO control_plane_key_groups (uuid, org_uuid, portal_id, display_name, created_by) VALUES (?, ?, ?, ?, ?)',
        ['g-b', ${JSON.stringify(ORG_B)}, 'test-portal', 'CP B', 'test']);
    out.deleteOrg = await db.withTransaction((t) => orgDao.delete('acme', t)).then(() => 'ok', (e) => String(e && e.message));
    out.groupsOfBAfter = await count('control_plane_key_groups', ${JSON.stringify(ORG_B)});
    finish();` },

    // Design mode: no database, so no keys, whatever the switch says.
    designMode: { enabled: true, designMode: true, body: `
    await pak.checkAtStartup();
    out.startupWarnings = warnings.filter((w) => w.includes('Portal Access Keys'));
    out.available = await pak.isAvailable();
    out.lookups = lookups;
    out.unknownKey = (await resolve('SharedKey ' + 'e'.repeat(64))).status;
    out.listGroups = (await call(handler.getControlPlaneKeyGroups, admin(${JSON.stringify(ORG_A)}))).status;
    finish();` },

    // Switch on, but the database has no key tables.
    tablesMissing: { enabled: true, dropTables: true, body: `
    out.lookupsBefore = lookups;
    await pak.checkAtStartup();
    out.startupWarnings = warnings.filter((w) => w.includes('Portal Access Keys'));
    out.available = await pak.isAvailable();
    out.lookups = lookups;
    out.unknownKey = (await resolve('SharedKey ' + 'e'.repeat(64))).status;
    const inst = await resolve('SharedKey ${INSTANCE_RAW}');
    out.instanceKey = inst.status;
    out.connection = (await call(handler.checkControlPlaneConnection, inst.req)).status;
    out.listGroups = (await call(handler.getControlPlaneKeyGroups, admin(${JSON.stringify(ORG_A)}))).status;
    out.createGroup = (await call(handler.createControlPlaneKeyGroup,
        admin(${JSON.stringify(ORG_A)}, { body: { displayName: 'CP' } }))).status;
    out.deleteOrg = await db.withTransaction((t) => orgDao.delete('acme', t)).then(() => 'ok', (e) => String(e && e.message));
    out.orgBGone = (await realQuery('SELECT COUNT(*) AS n FROM organizations WHERE uuid = ?', [${JSON.stringify(ORG_B)}]))[0].n === 0;
    finish();` },

    // Switch off, with keys made while it was on.
    switchedOff: { enabled: false, body: `
    const keyA = await call(svc.createControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, { body: { displayName: 'CP A' } }));
    const keyB = await call(svc.createControlPlaneKeyGroup, admin(${JSON.stringify(ORG_B)}, { body: { displayName: 'CP B' } }));
    await pak.checkAtStartup();
    out.startupWarnings = warnings.filter((w) => w.includes('Portal Access Keys'));
    out.available = await pak.isAvailable();
    out.keyA = (await resolve('SharedKey ' + keyA.body.key)).status;
    out.unknownKey = (await resolve('SharedKey ' + 'e'.repeat(64))).status;
    const inst = await resolve('SharedKey ${INSTANCE_RAW}');
    out.instanceKey = inst.status;
    out.connection = (await call(handler.checkControlPlaneConnection, inst.req)).status;
    out.listGroups = (await call(handler.getControlPlaneKeyGroups, admin(${JSON.stringify(ORG_A)}))).status;
    out.lookups = lookups;
    out.keysOfAKept = await countKeys(await groupIds(${JSON.stringify(ORG_A)}));
    const groupsOfB = await groupIds(${JSON.stringify(ORG_B)});
    out.keysOfBBefore = await countKeys(groupsOfB);
    out.deleteOrg = await db.withTransaction((t) => orgDao.delete('acme', t)).then(() => 'ok', (e) => String(e && e.message));
    out.keysOfBAfter = await countKeys(groupsOfB);
    out.groupsOfBAfter = await count('control_plane_key_groups', ${JSON.stringify(ORG_B)});
    // Switched back on (a restart with enabled = true): the kept key works again.
    config.portalAccessKeys.enabled = true;
    out.keyAAfterOn = (await resolve('SharedKey ' + keyA.body.key)).status;
    out.listGroupsAfterOn = (await call(handler.getControlPlaneKeyGroups, admin(${JSON.stringify(ORG_A)}))).status;
    finish();` },

    // Switch on and tables present, but the first lookup fails for another reason.
    lookupFails: { enabled: true, body: `
    const keyA = await call(svc.createControlPlaneKeyGroup, admin(${JSON.stringify(ORG_A)}, { body: { displayName: 'CP A' } }));
    failNextLookup = true;
    out.firstCall = (await resolve('SharedKey ' + keyA.body.key)).status;
    out.secondCall = (await resolve('SharedKey ' + keyA.body.key)).status;
    out.thirdCall = (await resolve('SharedKey ' + keyA.body.key)).status;
    out.lookups = lookups;
    await pak.checkAtStartup();
    out.startupWarnings = warnings.filter((w) => w.includes('Portal Access Keys'));
    out.instanceKey = (await resolve('SharedKey ${INSTANCE_RAW}')).status;
    finish();` },
};

let tmpDir;
test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

const cache = {};
function run(name) {
    if (cache[name]) return cache[name];
    const c = CASES[name];
    tmpDir = tmpDir || fs.mkdtempSync(path.join(os.tmpdir(), 'ap-pak-'));
    const dir = fs.mkdtempSync(path.join(tmpDir, name + '-'));
    const dbFile = path.join(dir, 'portal.db');
    const seed = path.join(dir, 'seed.js');
    fs.writeFileSync(seed, `
        const fs = require('fs');
        const db = new (require('node:sqlite').DatabaseSync)(${JSON.stringify(dbFile)});
        db.exec(fs.readFileSync(${JSON.stringify(SCHEMA)}, 'utf8'));
        ${c.dropTables ? "db.exec('DROP TABLE control_plane_keys; DROP TABLE control_plane_key_groups;');" : ''}
        ${c.dropKeysTableOnly ? "db.exec('DROP TABLE control_plane_keys;');" : ''}
        const ins = db.prepare(\`INSERT INTO organizations
            (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by)
            VALUES (?,?,?,?,?,?,?,?)\`);
        ins.run(${JSON.stringify(ORG_A)}, 'test-portal', 'Default', 'default', 'idp-a', '{}', 'test', 'test');
        ins.run(${JSON.stringify(ORG_B)}, 'test-portal', 'Acme', 'acme', 'idp-b', '{}', 'test', 'test');
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);
    const cfgFile = path.join(dir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile, c.enabled, c.designMode));
    const probe = path.join(dir, 'probe.js');
    fs.writeFileSync(probe, PRELUDE + '\n(async () => {' + c.body + '\n})();\n');
    const env = { PATH: process.env.PATH, HOME: process.env.HOME };
    // Keeps the child's coverage in the parent run's report.
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [probe, '--config', cfgFile], { cwd: PROJECT_ROOT, encoding: 'utf8', env });
    assert.equal(result.status, 0, `probe failed: ${result.stderr}\n${result.stdout}`);
    const line = result.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${result.stdout}\n${result.stderr}`);
    cache[name] = JSON.parse(line.slice('PROBE_JSON:'.length));
    return cache[name];
}

// ---------------------------------------------------------------------------
// tables missing
// ---------------------------------------------------------------------------

test('tables missing: one warning at startup, and Portal Access Keys are off', () => {
    const r = run('tablesMissing');
    assert.equal(r.startupWarnings.length, 1);
    assert.match(r.startupWarnings[0], /schema\.sqlite\.sql/);
    assert.equal(r.available, false);
    // Looked up once (both tables' first, which is missing), not again on later questions.
    assert.equal(r.lookupsBefore, 0);
    assert.equal(r.lookups, 1);
});

test('tables missing: a wrong SharedKey is refused with 401, not 500; the instance key works', () => {
    const r = run('tablesMissing');
    assert.equal(r.unknownKey, 401);
    assert.equal(r.instanceKey, 200);
    assert.equal(r.connection, 204);
});

test('tables missing: the key routes answer 404', () => {
    const r = run('tablesMissing');
    assert.equal(r.listGroups, 404);
    assert.equal(r.createGroup, 404);
});

test('tables missing: an organization can still be deleted', () => {
    const r = run('tablesMissing');
    assert.equal(r.deleteOrg, 'ok');
    assert.equal(r.orgBGone, true);
});

test('a database failure under any key operation answers 500 without details; a failed "last used" write is logged', () => {
    const r = run('dbFails');
    for (const op of ['create', 'list', 'get', 'del', 'rotate', 'remove']) {
        assert.equal(r[op].status, 500, op);
        assert.doesNotMatch(JSON.stringify(r[op].body), /database down/, op);
    }
    assert.equal(r.recordUseWarned, true);
    assert.equal(r.orgCheckFails, 500);
    assert.equal(r.availableAfterReset, true);
});

test('a key is still returned when its group cannot be read back after it was saved', () => {
    const r = run('readBackFails');
    assert.equal(r.createStatus, 201);
    assert.equal(r.createHasKey, true);
    assert.equal(r.createId, true);
    assert.equal(r.createName, 'CP A');
    assert.equal(r.rotateStatus, 201);
    assert.equal(r.rotateHasKey, true);
    assert.equal(r.keysStored, 2);
});

test('only the keys table missing: deleting an organization still removes its groups', () => {
    const r = run('keysTableMissing');
    assert.equal(r.deleteOrg, 'ok');
    assert.equal(r.groupsOfBAfter, 0);
});

// ---------------------------------------------------------------------------
// switched off
// ---------------------------------------------------------------------------

test('switched off: nothing is looked up and nothing is logged', () => {
    const r = run('switchedOff');
    assert.deepEqual(r.startupWarnings, []);
    assert.equal(r.available, false);
    assert.equal(r.lookups, 0);
});

test('switched off: a key made earlier is refused with 401 and kept; the instance key works', () => {
    const r = run('switchedOff');
    assert.equal(r.keyA, 401);
    assert.equal(r.unknownKey, 401);
    assert.equal(r.instanceKey, 200);
    assert.equal(r.connection, 204);
    assert.equal(r.keysOfAKept, 1);
});

test('switched off: the key routes answer 404', () => {
    assert.equal(run('switchedOff').listGroups, 404);
});

test('switched off: deleting an organization still removes its keys', () => {
    const r = run('switchedOff');
    assert.equal(r.keysOfBBefore, 1);
    assert.equal(r.deleteOrg, 'ok');
    assert.equal(r.keysOfBAfter, 0);
    assert.equal(r.groupsOfBAfter, 0);
});

test('switched back on: the kept key works again and the routes are back', () => {
    const r = run('switchedOff');
    assert.equal(r.keyAAfterOn, 200);
    assert.equal(r.listGroupsAfterOn, 200);
});

// ---------------------------------------------------------------------------
// design mode
// ---------------------------------------------------------------------------

test('design mode (no database): keys are off without a lookup, and a wrong SharedKey gets 401, not 500', () => {
    const r = run('designMode');
    assert.equal(r.available, false);
    assert.equal(r.lookups, 0);
    assert.deepEqual(r.startupWarnings, []);
    assert.equal(r.unknownKey, 401);
    assert.equal(r.listGroups, 404);
});

// ---------------------------------------------------------------------------
// the lookup fails
// ---------------------------------------------------------------------------

test('a database failure while looking for the tables fails closed and is asked again', () => {
    const r = run('lookupFails');
    assert.equal(r.firstCall, 500);
    assert.equal(r.secondCall, 200);
    assert.equal(r.thirdCall, 200);
    // The failed lookup plus one good one (two tables); the good answer is kept.
    assert.equal(r.lookups, 3);
    assert.deepEqual(r.startupWarnings, []);
    assert.equal(r.instanceKey, 200);
});
