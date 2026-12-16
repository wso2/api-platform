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
 * End-to-end tests for Portal Access Keys, against a real database: the admin
 * handlers (create, list, get, rotate, remove a key, delete a group), the key lookup that SharedKey calls fall back to,
 * and the auth middleware that turns a key into an organization.
 *
 * Same harness as keyManagerService.handlers.test.js: a throwaway sqlite file built
 * from the shipped schema, driven through one child process so that later calls see
 * what earlier ones did. Each test asserts one step of that run.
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
const SHIPPED_MAPPING_PATH = path.join(PROJECT_ROOT, 'resources', 'role-to-scope-mapping.yaml');
const MOD = (rel) => JSON.stringify(path.join(PROJECT_ROOT, 'src', rel));

const ORG_A = 'org-uuid-a';
const ORG_B = 'org-uuid-b';
const ADMIN = 'admin-1';
const INSTANCE_RAW = 'instance-key-for-portal-access-key-tests-xxxxxxxxxxxxxxxxxxxx';
const INSTANCE_HASH = crypto.createHash('sha256').update(INSTANCE_RAW, 'utf8').digest('hex');

let tmpDir;
test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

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

[api_portal.internal_auth]
hash = "${INSTANCE_HASH}"

[api_portal.auth.claim_mappings]
roles = "roles"

[api_portal.auth.authorization]
mode = "role"
role_to_scope_mapping = ${JSON.stringify(SHIPPED_MAPPING_PATH)}
`;

const PROBE = `
const svc = require(${MOD('services/portalAccessKeyService.js')});
const dao = require(${MOD('dao/portalAccessKeyDao.js')});
const db = require(${MOD('db/driver.js')});
const { authResolver, OAuth2Security } = require(${MOD('middlewares/authMiddleware.js')});
const auditLogger = require(${MOD('middlewares/auditLogger.js')});
const orgDao = require(${MOD('dao/organizationDao.js')});
const out = {};

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            status(c) { this.statusCode = c; return this; },
            setHeader() {},
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}

const as = (orgId, extra) => Object.assign(
    { orgId, auth: { userId: ${JSON.stringify(ADMIN)} }, user: { sub: ${JSON.stringify(ADMIN)} }, query: {}, params: {}, body: {},
      baseUrl: '/api-portal/api/v0.9', path: '/portal-access-keys' },
    extra || {}
);

// Runs authResolver on a request with the given Authorization header.
function resolve(authorization, headers) {
    const req = { headers: Object.assign({ authorization }, headers || {}) };
    return new Promise((done) => {
        authResolver(req, {}, (err) => done({
            status: err ? err.status : 200,
            orgId: req.orgId || null,
            mode: req.auth ? req.auth.mode : null,
            keyId: req.auth ? (req.auth.portalAccessKeyId || null) : null,
            req,
        }));
    });
}

async function allowed(req, scopes) {
    try { await OAuth2Security(req, scopes); return true; } catch (e) { return e.status || 'error'; }
}

(async () => {
    const A = ${JSON.stringify(ORG_A)};
    const B = ${JSON.stringify(ORG_B)};
    const gid = (r) => r.body.id;

    // --- create ---------------------------------------------------------------
    out.createdA = await call(svc.createPortalAccessKey, as(A, { body: { displayName: '  AI Control Plane  ' } }));
    out.createdA2 = await call(svc.createPortalAccessKey, as(A, { body: { displayName: 'Second CP' } }));
    out.createdB = await call(svc.createPortalAccessKey, as(B, { body: { displayName: 'Other org CP' } }));
    out.noName = await call(svc.createPortalAccessKey, as(A, { body: { displayName: '   ' } }));
    out.longName = await call(svc.createPortalAccessKey, as(A, { body: { displayName: 'x'.repeat(256) } }));

    // What is stored: the hash, never the key.
    const rawA = out.createdA.body.key;
    out.storedA = await db.queryOne('SELECT * FROM portal_access_keys WHERE uuid = ?', [out.createdA.body.keyId]);
    out.expectedHashA = dao.hashKey(rawA);
    out.rawInAnyColumn = Object.values(out.storedA).some((v) => String(v).includes(rawA));

    // --- list / get -----------------------------------------------------------
    out.listA = await call(svc.getPortalAccessKeys, as(A));
    out.listB = await call(svc.getPortalAccessKeys, as(B));
    out.getA = await call(svc.getPortalAccessKey, as(A, { params: { portalAccessKeyId: gid(out.createdA) } }));
    out.getAFromB = await call(svc.getPortalAccessKey, as(B, { params: { portalAccessKeyId: gid(out.createdA) } }));

    // --- lookup + auth ----------------------------------------------------------
    out.lookupA = await dao.findByRawKey(rawA);
    out.lookupUnknown = await dao.findByRawKey('f'.repeat(64));
    // A value that can't be a key (not 64 lowercase hex) is refused without a database lookup.
    {
        const realQueryOne = db.queryOne;
        let queries = 0;
        db.queryOne = (...args) => { queries++; return realQueryOne(...args); };
        try {
            out.oddShapes = [];
            for (const v of ['short', 'F'.repeat(64), 'g'.repeat(64), rawA + 'x', ' ' + rawA, undefined]) {
                out.oddShapes.push(await dao.findByRawKey(v));
            }
            out.oddShapeQueries = queries;
            out.realShapeFound = !!(await dao.findByRawKey(rawA));
            out.realShapeQueries = queries;
        } finally {
            db.queryOne = realQueryOne;
        }
    }
    out.sha3OfA = require('crypto').createHash('sha3-256').update(rawA, 'utf8').digest('hex');
    out.unknownOrgCreate = await call(svc.createPortalAccessKey, as('no-such-org', { body: { displayName: 'x' } }));

    const authA = await resolve('SharedKey ' + rawA);
    out.authA = { status: authA.status, orgId: authA.orgId, mode: authA.mode, keyId: authA.keyId,
        groupId: authA.req.auth ? authA.req.auth.portalAccessKeyGroupId : null };
    out.authAPublish = await allowed(authA.req, ['dp:mcp_server:manage']);
    out.authAManageKeys = await allowed(authA.req, ['dp:portal_access_key:create', 'dp:portal_access_key:manage']);

    {
        // A key never manages keys, even where the scope check would let it through.
        const handler = require(${MOD('routes/api/handlers/portalAccessKeysHandler.js')});
        const asKey = as(A, { auth: { mode: 'shared-key' } });
        out.keyCallerList = await call(handler.getPortalAccessKeys, asKey);
        out.adminCallerList = await call(handler.getPortalAccessKeys, as(A));
        // A browser session must be an admin's, whatever the scope check said (scope mode
        // doesn't check a session's operations).
        const session = (isAdmin, extra) => as(A, Object.assign({ isAuthenticated: () => true,
            user: { sub: ${JSON.stringify(ADMIN)}, isAdmin } }, extra || {}));
        out.nonAdminSessionList = await call(handler.getPortalAccessKeys, session(false));
        out.nonAdminSessionCreate = await call(handler.createPortalAccessKey,
            session(false, { body: { displayName: 'sneaky' } }));
        out.adminSessionList = await call(handler.getPortalAccessKeys, session(true));
        // A group with no keys is one being deleted between two reads: not listed, not found.
        await db.execute('INSERT INTO portal_access_key_groups (uuid, org_uuid, portal_id, display_name, created_by) VALUES (?, ?, ?, ?, ?)',
            ['half-deleted', A, 'test-portal', 'Half deleted', 'test']);
        out.halfDeletedListed = (await dao.listGroups(A)).some((g) => g.uuid === 'half-deleted');
        out.halfDeletedGet = await call(svc.getPortalAccessKey, as(A, { params: { portalAccessKeyId: 'half-deleted' } }));
        await db.execute('DELETE FROM portal_access_key_groups WHERE uuid = ?', ['half-deleted']);
    }
    // This harness runs single-organization (the pinned org is A): a key made in B
    // earlier, while multi-organization was on, must not reach B now.
    const authBSingleOrg = await resolve('SharedKey ' + out.createdB.body.key);
    out.authBSingleOrg = { status: authBSingleOrg.status, orgId: authBSingleOrg.orgId };
    // A refused key's Last used doesn't move.
    await new Promise((r) => setTimeout(r, 150));
    out.lastUsedBAfterRefusal = (await dao.getKey(B, out.createdB.body.keyId)).last_used_at;
    {
        const { config } = require(${MOD('config/configLoader.js')});
        const saved = { multi: config.multiOrganization, auth: config.auth };
        config.multiOrganization = { ...(config.multiOrganization || {}), enabled: true };
        config.auth = { ...(config.auth || {}), mode: 'idp' };
        try {
            const authB = await resolve('SharedKey ' + out.createdB.body.key);
            out.authB = { status: authB.status, orgId: authB.orgId };
        } finally {
            config.multiOrganization = saved.multi;
            config.auth = saved.auth;
        }
    }

    // The organization header cannot move a Portal Access Key to another organization.
    const authAWithHeader = await resolve('SharedKey ' + rawA, { organization: 'some-other-org' });
    out.authAWithHeader = { status: authAWithHeader.status, orgId: authAWithHeader.orgId };

    const authUnknown = await resolve('SharedKey ' + 'e'.repeat(64));
    out.authUnknown = { status: authUnknown.status, orgId: authUnknown.orgId };

    // The instance key in config.toml still works, in the configured organization.
    const authInstance = await resolve('SharedKey ${INSTANCE_RAW}');
    out.authInstance = { status: authInstance.status, mode: authInstance.mode, keyId: authInstance.keyId };

    // last_used_at is written by the first use (in the background) and not rewritten right after.
    await new Promise((r) => setTimeout(r, 200));
    out.lastUsedAfterAuth = (await dao.getKey(A, out.createdA.body.keyId)).last_used_at;
    out.touchAgain = await dao.touchLastUsed(await dao.getKey(A, out.createdA.body.keyId));
    // A caller holding a stale copy (as every call of a burst does) doesn't write either:
    // the UPDATE itself checks the stored value.
    out.touchStaleCopy = await dao.touchLastUsed({ ...(await dao.getKey(A, out.createdA.body.keyId)), last_used_at: null });

    // --- audit: who did it ------------------------------------------------------------
    {
        const authKey = await resolve('SharedKey ' + rawA);
        const authInst = await resolve('SharedKey ${INSTANCE_RAW}');
        auditLogger.logUserAction('TEST_BY_KEY', authKey.req, { resourceUuid: 'res-key', resourceType: 'test', orgUuid: A });
        auditLogger.logUserAction('TEST_BY_INSTANCE', authInst.req, { resourceUuid: 'res-inst', resourceType: 'test', orgUuid: A });
        auditLogger.logUserAction('TEST_BY_ADMIN', as(A), { resourceUuid: 'res-admin', resourceType: 'test', orgUuid: A });
        await new Promise((r) => setTimeout(r, 200));
        const by = async (res) => (await db.queryOne('SELECT performed_by FROM audit WHERE resource_uuid = ?', [res])).performed_by;
        out.auditByKey = await by('res-key');
        out.auditByInstance = await by('res-inst');
        out.auditByAdmin = await by('res-admin');
        out.auditActorExpected = auditLogger.PORTAL_ACCESS_KEY_ACTOR_PREFIX + gid(out.createdA);

        // Rotating and removing a key are recorded against its Portal Access Key.
        const made = await call(svc.createPortalAccessKey, as(A, { body: { displayName: 'Audited' } }));
        const params = { portalAccessKeyId: made.body.id };
        await call(svc.rotatePortalAccessKey, as(A, { params }));
        await call(svc.removeKeyFromPortalAccessKey, as(A, { params: { ...params, keyId: made.body.keyId } }));
        await call(svc.deletePortalAccessKey, as(A, { params }));
        await new Promise((r) => setTimeout(r, 200));
        out.auditOfGroup = (await db.query('SELECT action, resource_type FROM audit WHERE resource_uuid = ?', [made.body.id]))
            .map((row) => row.action + ' ' + row.resource_type).sort();
    }

    // --- rotate -----------------------------------------------------------------
    const pA = { params: { portalAccessKeyId: gid(out.createdA) } };
    out.rotateFromOtherOrg = await call(svc.rotatePortalAccessKey, as(B, pA));
    out.rotated = await call(svc.rotatePortalAccessKey, as(A, pA));
    out.rotateThird = await call(svc.rotatePortalAccessKey, as(A, pA));
    out.rotateFourth = await call(svc.rotatePortalAccessKey, as(A, pA));
    const rawA2 = out.rotated.body.key;
    const authOld = await resolve('SharedKey ' + rawA);
    const authNew = await resolve('SharedKey ' + rawA2);
    const authThird = await resolve('SharedKey ' + out.rotateThird.body.key);
    out.allWork = { old: [authOld.status, authOld.orgId], new: [authNew.status, authNew.orgId, authNew.keyId],
        third: [authThird.status, authThird.orgId, authThird.keyId] };

    // Remove the old key: from another org (404), unknown key (404), then for real.
    const oldKey = { portalAccessKeyId: gid(out.createdA), keyId: out.createdA.body.keyId };
    out.removeFromOtherOrg = await call(svc.removeKeyFromPortalAccessKey, as(B, { params: oldKey }));
    out.removeUnknown = await call(svc.removeKeyFromPortalAccessKey, as(A, { params: { ...oldKey, keyId: 'nope' } }));
    // A key of another group of the same org is not this group's key.
    out.removeOtherGroupsKey = await call(svc.removeKeyFromPortalAccessKey, as(A, { params: {
        portalAccessKeyId: gid(out.createdA), keyId: out.createdA2.body.keyId } }));
    out.removeOld = await call(svc.removeKeyFromPortalAccessKey, as(A, { params: oldKey }));
    const authOldAfter = await resolve('SharedKey ' + rawA);
    const authNewAfter = await resolve('SharedKey ' + rawA2);
    out.afterRemove = { old: authOldAfter.status, new: [authNewAfter.status, authNewAfter.orgId] };
    out.removeThird = await call(svc.removeKeyFromPortalAccessKey, as(A, { params: {
        portalAccessKeyId: gid(out.createdA), keyId: out.rotateThird.body.keyId } }));
    out.removeLast = await call(svc.removeKeyFromPortalAccessKey, as(A, { params: {
        portalAccessKeyId: gid(out.createdA), keyId: out.rotated.body.keyId } }));
    out.groupAfterRotation = (await call(svc.getPortalAccessKey, as(A, pA))).body;

    // The limit is the configured one.
    {
        const { config } = require(${MOD('config/configLoader.js')});
        const before = config.portalAccessKeys.maxKeysPerGroup;
        config.portalAccessKeys.maxKeysPerGroup = 2;
        const limited = await call(svc.createPortalAccessKey, as(A, { body: { displayName: 'Limited' } }));
        const p = { params: { portalAccessKeyId: limited.body.id } };
        out.limitTwo = [(await call(svc.rotatePortalAccessKey, as(A, p))).status];
        const refused = await call(svc.rotatePortalAccessKey, as(A, p));
        out.limitTwo.push(refused.status, refused.body.code);
        config.portalAccessKeys.maxKeysPerGroup = before;
        await call(svc.deletePortalAccessKey, as(A, p));
    }

    // --- delete group -------------------------------------------------------------
    out.deleteFromOtherOrg = await call(svc.deletePortalAccessKey, as(B, pA));
    out.deleteA = await call(svc.deletePortalAccessKey, as(A, pA));
    out.deleteAgain = await call(svc.deletePortalAccessKey, as(A, pA));
    const authAfterDelete = await resolve('SharedKey ' + rawA2);
    out.authAfterDelete = { status: authAfterDelete.status, orgId: authAfterDelete.orgId };
    out.keysLeftForA = (await db.queryOne('SELECT COUNT(*) AS n FROM portal_access_keys WHERE group_uuid = ?', [gid(out.createdA)])).n;
    const authA2 = await resolve('SharedKey ' + out.createdA2.body.key);
    out.authA2AfterDelete = { status: authA2.status, orgId: authA2.orgId };

    // --- limit ------------------------------------------------------------------
    for (let i = 0; i < svc.MAX_GROUPS_PER_ORG; i++) {
        await call(svc.createPortalAccessKey, as(B, { body: { displayName: 'bulk ' + i } }));
    }
    out.overLimit = await call(svc.createPortalAccessKey, as(B, { body: { displayName: 'one too many' } }));
    out.countB = await dao.countGroups(B);
    out.max = svc.MAX_GROUPS_PER_ORG;

    // Creations racing in one organization can't pass the limit together.
    {
        const before = await dao.countGroups(A);
        const tries = svc.MAX_GROUPS_PER_ORG - before + 3;
        const replies = await Promise.all(Array.from({ length: tries }, (_, i) =>
            call(svc.createPortalAccessKey, as(A, { body: { displayName: 'race ' + i } }))));
        out.raceCreated = replies.filter((r) => r.status === 201).length;
        out.raceRefused = replies.filter((r) => r.status === 409).length;
        out.raceExpectedCreated = svc.MAX_GROUPS_PER_ORG - before;
        out.raceCountA = await dao.countGroups(A);
    }

    // --- deleting an organization removes its keys ---------------------------------
    // By the ids its groups had, so a key left behind without its group is counted too.
    const groupsOfB = (await dao.listGroups(B)).map((g) => g.uuid);
    const keysOfB = async () => (await db.queryOne('SELECT COUNT(*) AS n FROM portal_access_keys WHERE group_uuid IN ('
        + groupsOfB.map(() => '?').join(', ') + ')', groupsOfB)).n;
    out.keysOfBBefore = await keysOfB();
    out.deleteOrgB = await db.withTransaction((t) => orgDao.delete('acme', t)).then(() => 'ok', (e) => String(e && e.message));
    out.keysOfBAfter = await keysOfB();
    out.groupsOfBAfter = (await db.queryOne('SELECT COUNT(*) AS n FROM portal_access_key_groups WHERE org_uuid = ?', [B])).n;
    out.authBAfterOrgDelete = (await resolve('SharedKey ' + out.createdB.body.key)).status;

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

let _results;
function results() {
    if (_results) return _results;
    tmpDir = tmpDir || fs.mkdtempSync(path.join(os.tmpdir(), 'ap-cpk-'));
    const dbFile = path.join(tmpDir, 'portal.db');

    const seed = path.join(tmpDir, 'seed.js');
    fs.writeFileSync(seed, `
        const fs = require('fs');
        const Database = require('node:sqlite').DatabaseSync;
        const db = new Database(${JSON.stringify(dbFile)});
        db.exec(fs.readFileSync(${JSON.stringify(SCHEMA)}, 'utf8'));
        const ins = db.prepare(\`INSERT INTO organizations
            (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by)
            VALUES (?,?,?,?,?,?,?,?)\`);
        ins.run(${JSON.stringify(ORG_A)}, 'test-portal', 'Default', 'default', 'idp-a', '{}', 'test', 'test');
        ins.run(${JSON.stringify(ORG_B)}, 'test-portal', 'Acme', 'acme', 'idp-b', '{}', 'test', 'test');
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);

    const cfgFile = path.join(tmpDir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile));
    const runner = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(runner, PROBE);

    const env = { PATH: process.env.PATH, HOME: process.env.HOME };
    // Keeps the child's coverage in the parent run's report.
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const run = spawnSync(process.execPath, [runner, '--config', cfgFile], { cwd: PROJECT_ROOT, encoding: 'utf8', env });
    assert.equal(run.status, 0, `probe failed: ${run.stderr}\n${run.stdout}`);
    const line = run.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${run.stdout}\n${run.stderr}`);
    _results = JSON.parse(line.slice('PROBE_JSON:'.length));
    return _results;
}

// ---------------------------------------------------------------------------
// create
// ---------------------------------------------------------------------------

test('createPortalAccessKey answers 201 with the group, its first key and the raw key, once', () => {
    const r = results().createdA;
    assert.equal(r.status, 201);
    assert.match(r.body.key, /^[0-9a-f]{64}$/);
    assert.equal(r.body.displayName, 'AI Control Plane', 'name is trimmed');
    assert.equal(r.body.orgId, ORG_A);
    assert.equal(r.body.keys.length, 1);
    assert.equal(r.body.keys[0].id, r.body.keyId);
    assert.equal(r.body.keys[0].keyHint, r.body.key.slice(-4));
    assert.equal(r.body.keys[0].lastUsedAt, null);
    // Who made each key is part of the reply, as a display name (auditable).
    assert.equal(typeof r.body.keys[0].createdBy, 'string');
    assert.ok(r.body.createdAt);
});

test('createPortalAccessKey makes a different key every time', () => {
    const { createdA, createdA2, createdB } = results();
    assert.equal(new Set([createdA.body.key, createdA2.body.key, createdB.body.key]).size, 3);
});

test('only values shaped like a key are looked up; the key hash is SHA3-256', () => {
    const r = results();
    assert.deepEqual(r.oddShapes, [null, null, null, null, null, null]);
    assert.equal(r.oddShapeQueries, 0);
    assert.equal(r.realShapeFound, true);
    assert.equal(r.realShapeQueries, 1);
    assert.equal(r.storedA.key_hash, r.sha3OfA);
});

test('creating a key in an organization that does not exist answers 404', () => {
    assert.equal(results().unknownOrgCreate.status, 404);
});

test('createPortalAccessKey stores only the hash of the key', () => {
    const { storedA, expectedHashA, rawInAnyColumn } = results();
    assert.equal(storedA.key_hash, expectedHashA);
    // The organization is recorded only on the key's group.
    assert.equal('org_uuid' in storedA, false);
    assert.equal(rawInAnyColumn, false);
});

test('createPortalAccessKey refuses a missing or too long name with 400', () => {
    assert.equal(results().noName.status, 400);
    assert.equal(results().longName.status, 400);
});

test('createPortalAccessKey refuses more than the per-organization limit with 409', () => {
    const { overLimit, countB, max } = results();
    assert.equal(overLimit.status, 409);
    const r = results();
    assert.equal(r.raceCreated, r.raceExpectedCreated, 'parallel creations stop at the limit');
    assert.equal(r.raceRefused, 3);
    assert.equal(r.raceCountA, max);
    assert.equal(countB, max);
});

// ---------------------------------------------------------------------------
// list / get
// ---------------------------------------------------------------------------

test('getPortalAccessKeys lists only the organization\'s own groups, without the key', () => {
    const { listA, listB, createdA, createdA2, createdB } = results();
    assert.equal(listA.status, 200);
    assert.deepEqual(listA.body.list.map((g) => g.id).sort(), [createdA.body.id, createdA2.body.id].sort());
    assert.deepEqual(listB.body.list.map((g) => g.id), [createdB.body.id]);
    for (const g of [...listA.body.list, ...listB.body.list]) {
        assert.equal(g.key, undefined);
        for (const k of g.keys) {
            assert.equal(k.key, undefined);
            assert.equal(k.keyHash, undefined);
            assert.equal(k.key_hash, undefined);
        }
    }
});

test('getPortalAccessKey returns the group in its organization, 404 elsewhere', () => {
    const { getA, getAFromB, createdA } = results();
    assert.equal(getA.status, 200);
    assert.equal(getA.body.id, createdA.body.id);
    assert.equal(getA.body.keys.length, 1);
    assert.equal(getAFromB.status, 404);
});

// ---------------------------------------------------------------------------
// auth
// ---------------------------------------------------------------------------

test('a browser session must be an organization admin to manage keys', () => {
    const r = results();
    assert.equal(r.nonAdminSessionList.status, 403);
    assert.equal(r.nonAdminSessionCreate.status, 403);
    assert.equal(r.adminSessionList.status, 200);
});

test('a group caught without keys (being deleted) is neither listed nor found', () => {
    const r = results();
    assert.equal(r.halfDeletedListed, false);
    assert.equal(r.halfDeletedGet.status, 404);
});

test('a Portal Access Key authenticates into its own organization only', () => {
    const { authA, authB, createdA } = results();
    assert.deepEqual(authA, { status: 200, orgId: ORG_A, mode: 'shared-key', keyId: createdA.body.keyId, groupId: createdA.body.id });
    assert.deepEqual(authB, { status: 200, orgId: ORG_B });
});

test('a SharedKey caller is refused key management with 403; an admin is not', () => {
    assert.equal(results().keyCallerList.status, 403);
    assert.equal(results().adminCallerList.status, 200);
});

test('with multi-organization off, a key of another organization is refused with 401', () => {
    // Positive control: the same key reaches its organization while multi-organization is on (test above).
    assert.deepEqual(results().authBSingleOrg, { status: 401, orgId: null });
});

test('the organization header does not move a Portal Access Key to another organization', () => {
    assert.deepEqual(results().authAWithHeader, { status: 200, orgId: ORG_A });
});

test('a Portal Access Key may publish but not manage Portal Access Keys', () => {
    assert.equal(results().authAPublish, true);
    assert.equal(results().authAManageKeys, 403);
});

test('an unknown key is refused with 401', () => {
    assert.deepEqual(results().authUnknown, { status: 401, orgId: null });
    assert.equal(results().lookupUnknown, null);
});

test('the instance key from config.toml still authenticates', () => {
    assert.deepEqual(results().authInstance, { status: 200, mode: 'shared-key', keyId: null });
});

test('using a key records when it was last used, at most once per interval', () => {
    const { lastUsedAfterAuth, touchAgain } = results();
    assert.ok(lastUsedAfterAuth, 'last_used_at set after a call');
    assert.ok(!Number.isNaN(Date.parse(lastUsedAfterAuth)));
    assert.equal(touchAgain, false, 'not rewritten within the refresh interval');
});

test('a burst of calls writes Last used once: the UPDATE checks the stored value too', () => {
    assert.equal(results().touchStaleCopy, false);
});

test('a refused key\'s Last used does not move', () => {
    assert.equal(results().authBSingleOrg.status, 401);
    assert.equal(results().lastUsedBAfterRefusal, null);
});

// ---------------------------------------------------------------------------
// rotate
// ---------------------------------------------------------------------------

test('rotatePortalAccessKey adds keys, each shown once, up to three; a fourth is refused with 409', () => {
    const { rotated, rotateThird, rotateFourth, createdA } = results();
    assert.equal(rotated.status, 201);
    assert.match(rotated.body.key, /^[0-9a-f]{64}$/);
    assert.notEqual(rotated.body.key, createdA.body.key);
    // Newest first: the rotation's key, then the original.
    assert.deepEqual(rotated.body.keys.map((k) => k.id), [rotated.body.keyId, createdA.body.keyId]);
    assert.equal(rotateThird.status, 201);
    assert.equal(rotateThird.body.keys.length, 3);
    assert.equal(rotateFourth.status, 409);
    assert.match(rotateFourth.body.message, /already has 3 keys/);
});

test('portal_access_keys.max_keys_per_group sets how many keys a group may hold', () => {
    assert.deepEqual(results().limitTwo, [201, 409, 'PORTAL_ACCESS_KEY_ROTATION_LIMIT']);
});

test('rotatePortalAccessKey cannot add to another organization\'s group', () => {
    assert.equal(results().rotateFromOtherOrg.status, 404);
});

test('during a rotation every key of a group works, in the same organization', () => {
    const { allWork, rotated, rotateThird } = results();
    assert.deepEqual(allWork, { old: [200, ORG_A], new: [200, ORG_A, rotated.body.keyId], third: [200, ORG_A, rotateThird.body.keyId] });
});

test('removeKeyFromPortalAccessKey refuses another organization, an unknown key and another group\'s key with 404', () => {
    assert.equal(results().removeFromOtherOrg.status, 404);
    assert.equal(results().removeUnknown.status, 404);
    assert.equal(results().removeOtherGroupsKey.status, 404);
});

test('removing the old key revokes it; the new key keeps working', () => {
    const { removeOld, afterRemove } = results();
    assert.equal(removeOld.status, 204);
    assert.deepEqual(afterRemove, { old: 401, new: [200, ORG_A] });
});

test('a group\'s last key cannot be removed (409)', () => {
    const { removeThird, removeLast, groupAfterRotation, rotated } = results();
    assert.equal(removeThird.status, 204);
    assert.equal(removeLast.status, 409);
    assert.deepEqual(groupAfterRotation.keys.map((k) => k.id), [rotated.body.keyId]);
});

// ---------------------------------------------------------------------------
// delete group
// ---------------------------------------------------------------------------

test('deletePortalAccessKey cannot delete another organization\'s group', () => {
    assert.equal(results().deleteFromOtherOrg.status, 404);
});

test('deletePortalAccessKey answers 204, then 404', () => {
    assert.equal(results().deleteA.status, 204);
    assert.equal(results().deleteAgain.status, 404);
});

test('deleting a group revokes its keys; the organization\'s other groups keep working', () => {
    assert.deepEqual(results().authAfterDelete, { status: 401, orgId: null });
    assert.equal(Number(results().keysLeftForA), 0);
    assert.deepEqual(results().authA2AfterDelete, { status: 200, orgId: ORG_A });
});

// ---------------------------------------------------------------------------
// audit
// ---------------------------------------------------------------------------

test('an audit entry made with a portal access key names its key group', () => {
    const { auditByKey, auditActorExpected } = results();
    assert.equal(auditByKey, auditActorExpected);
    assert.match(auditByKey, /^portal-access-key:/);
});

test('creating, rotating, removing a key and deleting are recorded against the portal access key', () => {
    assert.deepEqual(results().auditOfGroup, [
        'PORTAL_ACCESS_KEY_CREATED portal_access_key_group',
        'PORTAL_ACCESS_KEY_DELETED portal_access_key_group',
        'PORTAL_ACCESS_KEY_GROUP_CREATED portal_access_key_group',
        'PORTAL_ACCESS_KEY_GROUP_DELETED portal_access_key_group',
    ]);
});

test('audit entries of the instance key and of a person are as before', () => {
    assert.equal(results().auditByInstance, 'system');
    assert.equal(results().auditByAdmin, ADMIN);
});

// ---------------------------------------------------------------------------
// organization deletion
// ---------------------------------------------------------------------------

test('deleting an organization deletes its keys, and they stop working', () => {
    const r = results();
    assert.ok(r.keysOfBBefore > 0, 'the organization had keys');
    assert.equal(r.deleteOrgB, 'ok');
    assert.equal(r.keysOfBAfter, 0);
    assert.equal(r.groupsOfBAfter, 0);
    assert.equal(r.authBAfterOrgDelete, 401);
});
