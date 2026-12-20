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
 * An admin manages every subscription in the organization through the same endpoints a subscriber
 * uses: list, read, change plan, suspend and resume, and unsubscribe. An admin is a portal admin
 * session (the role that opens Settings) or a token with dp:organization_subscription:manage; an admin
 * session of another organization is not. A token with only dp:organization_subscription:read reads every
 * subscription but changes only its own. Another user's token is never returned, and only a subscription's
 * owner regenerates it. Everyone else still sees and changes only their own subscriptions.
 *
 * Same setup as apiMetadataService.planDeprecate.handlers.test.js: a temporary SQLite file built from
 * the shipped schema, driven through one child process so later calls see what earlier ones did.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const SUBSCRIPTION_SERVICE = path.join(__dirname, 'subscriptionService.js');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');
const ROLE_MAPPING = path.join(PROJECT_ROOT, 'resources', 'role-to-scope-mapping.yaml');
const SPEC = path.join(PROJECT_ROOT, 'resources', 'openapi', 'api-portal-openapi-spec-v0.9.yaml');

const ORG = 'org-uuid-1';
const PORTAL = 'test-portal';

const tmpDirs = [];
test.after(() => {
    for (const dir of tmpDirs) fs.rmSync(dir, { recursive: true, force: true });
});

const CONFIG = (dbFile) => `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "${PORTAL}"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(dbFile)}
`;

const SEED = `
    INSERT INTO api_metadata (uuid, org_uuid, portal_id, name, status, version, type, handle, ref_id, created_by, updated_by) VALUES
        ('api-1', '${ORG}', '${PORTAL}', 'Weather API', 'PUBLISHED', 'v1', 'RestApi', 'weather-v1', 'weather-v1', 'test', 'test'),
        ('api-2', '${ORG}', '${PORTAL}', 'Docs MCP', 'PUBLISHED', 'v1', 'Mcp', 'docs-mcp', 'docs-mcp', 'test', 'test');
    INSERT INTO subscription_plans (uuid, org_uuid, portal_id, handle, display_name, ref_id, created_by, updated_by) VALUES
        ('plan-free', '${ORG}', '${PORTAL}', 'free', 'Free', 'free', 'test', 'test'),
        ('plan-silver', '${ORG}', '${PORTAL}', 'silver', 'Silver', 'silver', 'test', 'test'),
        ('plan-gold', '${ORG}', '${PORTAL}', 'gold', 'Gold', 'gold', 'test', 'test');
    INSERT INTO api_subscription_plan_mappings (uuid, api_uuid, plan_uuid, portal_id, created_by) VALUES
        ('map-1-free', 'api-1', 'plan-free', '${PORTAL}', 'test'),
        ('map-1-silver', 'api-1', 'plan-silver', '${PORTAL}', 'test'),
        ('map-1-gold', 'api-1', 'plan-gold', '${PORTAL}', 'test'),
        ('map-2-free', 'api-2', 'plan-free', '${PORTAL}', 'test');
    -- The users: created_by holds their uuid; user:<user> matches the IdP subject or the display name. user-3
    -- shares user-1's display name and has no subscriptions.
    INSERT INTO user_idp_references (portal_id, uuid, idp_id, display_name) VALUES
        ('${PORTAL}', 'user-1', 'sub-alice', 'Alice'),
        ('${PORTAL}', 'user-2', 'sub-bob', 'Bob'),
        ('${PORTAL}', 'user-3', 'sub-alice-2', 'alice'),
        ('${PORTAL}', 'admin-1', 'sub-admin', 'Admin');
`;

const PROBE = `
const subscriptions = require(${JSON.stringify(SUBSCRIPTION_SERVICE)});
const Database = require('node:sqlite').DatabaseSync;
const out = {};

function call(fn, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            setHeader() {},
            status(c) { this.statusCode = c; return this; },
            json(b) { resolve({ status: this.statusCode, body: b }); return this; },
            send(b) { resolve({ status: this.statusCode, body: b === undefined ? null : b }); return this; },
        };
        Promise.resolve(fn(req, res)).catch((e) => resolve({ status: 'THREW', body: String(e && e.message) }));
    });
}

const base = (auth, extra) => Object.assign(
    { orgId: ${JSON.stringify(ORG)}, auth, baseUrl: '/api/v0.9', query: {}, params: {}, body: {} }, extra || {});
const user = (userId, extra) => base({ userId, scopes: ['dp:subscription:manage'] }, extra);
// A portal admin's browser session: the role that opens Settings.
const adminSession = (extra) => base({ userId: 'admin-1', scopes: [] }, { ...extra, user: { isAdmin: true } });
// A token granted dp:organization_subscription:manage (dp_admin in role-to-scope-mapping.yaml).
const adminToken = (extra) => base({ userId: 'admin-2', scopes: ['dp:subscription:manage', 'dp:organization_subscription:manage'] }, extra);
// A token that reads every subscription in the organization but manages only its own.
const readerToken = (extra) => base({ userId: 'reader-1', scopes: ['dp:subscription:manage', 'dp:organization_subscription:read'] }, extra);
// An admin of another organization, signed in here.
const foreignAdmin = (extra) => base({ userId: 'admin-3', scopes: [] }, { ...extra, user: { isAdmin: true }, foreignOrgSession: true });

const db = new Database(DB_FILE);
const row = (id) => db.prepare('SELECT plan_uuid, status, display_name, created_by, updated_by FROM subscriptions WHERE uuid = ?').get(id);
const lastEvent = () => db.prepare('SELECT type, aggregate_uuid, payload FROM events ORDER BY rowid DESC LIMIT 1').get();
const ids = (r) => (r.body.list || []).map((s) => s.subscriptionId).sort();
const sub = (userId, artifactId, planId) => call(subscriptions.createSubscription,
    user(userId, { body: { artifactId, subscriptionPlanId: planId } }));

(async () => {
    const s1 = (await sub('user-1', 'weather-v1', 'free')).body.subscriptionId;
    const s2 = (await sub('user-2', 'weather-v1', 'silver')).body.subscriptionId;
    const s3 = (await sub('user-2', 'docs-mcp', 'free')).body.subscriptionId;
    out.ids = { s1, s2, s3 };
    const createdEvent = db.prepare("SELECT payload FROM events WHERE type = 'subscription.created' AND aggregate_uuid = ?").get(s2);
    out.ownerSubscriberId = JSON.parse(createdEvent.payload).subscriber_id;

    // --- list ------------------------------------------------------------------------------
    out.listUser1 = await call(subscriptions.listSubscriptions, user('user-1'));
    out.listAdminSession = await call(subscriptions.listSubscriptions, adminSession());
    out.listAdminToken = await call(subscriptions.listSubscriptions, adminToken());
    out.listForeignAdmin = await call(subscriptions.listSubscriptions, foreignAdmin());
    out.listAdminFiltered = await call(subscriptions.listSubscriptions, adminSession({ query: { artifactId: 'docs-mcp' } }));
    const listAs = (req) => call(subscriptions.listSubscriptions, req);
    const q = (query, extra) => ({ query: { query, ...extra } });
    out.byQuery = {
        meUser2: await listAs(user('user-2', q('user:@me'))),
        meAdminSession: await listAs(adminSession(q('user:@me'))),
        meAdminToken: await listAs(adminToken(q(' user:@me '))),
        meAdminFiltered: await listAs(adminSession(q('user:@me', { artifactId: 'weather-v1' }))),
        adminBySubject: await listAs(adminSession(q('user:sub-bob'))),
        adminByName: await listAs(adminToken(q('user:BOB'))),
        adminBySharedName: await listAs(adminSession(q('user:Alice'))),
        adminByNameFiltered: await listAs(adminSession(q('user:Bob', { artifactId: 'docs-mcp' }))),
        adminUnknown: await listAs(adminSession(q('user:nobody'))),
        adminPlainMe: await listAs(adminSession(q('user:me'))),
        userOwnName: await listAs(user('user-2', q('user:bob'))),
        userOther: await listAs(user('user-2', q('user:Alice'))),
        userUnknown: await listAs(user('user-2', q('user:nobody'))),
        badForm: await listAs(adminSession(q('author:Bob'))),
        emptyUser: await listAs(adminSession(q('user:'))),
    };
    for (const [k, v] of Object.entries(out.byQuery)) out.byQuery[k] = { status: v.status, ids: ids(v) };
    out.listIds = {
        user1: ids(out.listUser1), adminSession: ids(out.listAdminSession), adminToken: ids(out.listAdminToken),
        foreignAdmin: ids(out.listForeignAdmin), adminFiltered: ids(out.listAdminFiltered),
    };

    // --- read --------------------------------------------------------------------------------
    out.getOthersAsUser = await call(subscriptions.getSubscription, user('user-1', { params: { subId: s2 } }));
    out.getAsAdmin = await call(subscriptions.getSubscription, adminSession({ params: { subId: s2 } }));
    out.getOwnAsOwner = await call(subscriptions.getSubscription, user('user-2', { params: { subId: s2 } }));

    // --- a read-only token reads every subscription and changes none of them ----------------------
    const listReader = await listAs(readerToken());
    out.listReader = { status: listReader.status, ids: ids(listReader) };
    const byNameReader = await listAs(readerToken(q('user:Bob')));
    out.byNameReader = { status: byNameReader.status, ids: ids(byNameReader) };
    out.getAsReader = await call(subscriptions.getSubscription, readerToken({ params: { subId: s2 } }));
    out.suspendAsReader = await call(subscriptions.updateSubscription, readerToken({ params: { subId: s2 }, body: { status: 'INACTIVE' } }));
    out.changeAsReader = await call(subscriptions.changePlan, readerToken({ params: { subId: s2 }, body: { artifactId: 'weather-v1', planId: 'free' } }));
    out.afterReader = row(s2);
    out.deleteAsReader = await call(subscriptions.deleteSubscription, readerToken({ params: { subId: s3 } }));
    out.afterReaderDelete = row(s3) || null;

    // --- suspend and resume ------------------------------------------------------------------
    out.suspendOthersAsUser = await call(subscriptions.updateSubscription, user('user-1', { params: { subId: s2 }, body: { status: 'INACTIVE' } }));
    out.afterUserSuspend = row(s2);
    out.suspendAsAdmin = await call(subscriptions.updateSubscription, adminSession({ params: { subId: s2 }, body: { status: 'INACTIVE' } }));
    out.afterAdminSuspend = row(s2);
    out.suspendEvent = lastEvent();
    out.resumeAsAdminToken = await call(subscriptions.updateSubscription, adminToken({ params: { subId: s2 }, body: { status: 'ACTIVE' } }));
    out.afterResume = row(s2);

    // --- rename ------------------------------------------------------------------------------------
    out.renameOthersAsUser = await call(subscriptions.updateSubscription, user('user-1', { params: { subId: s2 }, body: { name: 'Not mine' } }));
    out.afterUserRename = row(s2);
    out.renameAsAdmin = await call(subscriptions.updateSubscription, adminSession({ params: { subId: s2 }, body: { name: 'Admin label' } }));
    out.afterAdminRename = row(s2);
    out.renameEvent = lastEvent();
    out.renameWithStatusAsAdminToken = await call(subscriptions.updateSubscription, adminToken({ params: { subId: s2 }, body: { status: 'INACTIVE', name: 'Paused by admin' } }));
    out.afterAdminTokenRename = row(s2);
    out.resumeAfterRename = await call(subscriptions.updateSubscription, adminToken({ params: { subId: s2 }, body: { status: 'ACTIVE' } }));
    out.renameAsReader = await call(subscriptions.updateSubscription, readerToken({ params: { subId: s2 }, body: { name: 'Reader label' } }));
    out.renameAsOwner = await call(subscriptions.updateSubscription, user('user-2', { params: { subId: s2 }, body: { name: 'Owner label' } }));
    out.afterOwnerRename = row(s2);

    // --- change plan ---------------------------------------------------------------------------
    out.changeOthersAsUser = await call(subscriptions.changePlan, user('user-1', { params: { subId: s2 }, body: { artifactId: 'weather-v1', planId: 'free' } }));
    out.changeAsAdmin = await call(subscriptions.changePlan, adminSession({ params: { subId: s2 }, body: { artifactId: 'weather-v1', planId: 'free' } }));
    out.afterChange = row(s2);
    out.changeEvent = lastEvent();

    // --- regenerate stays the owner's ----------------------------------------------------------
    out.regenerateAsAdmin = await call(subscriptions.regenerateSubscriptionToken, adminSession({ params: { subId: s2 } }));
    out.regenerateAsOwner = await call(subscriptions.regenerateSubscriptionToken, user('user-2', { params: { subId: s2 } }));

    // --- unsubscribe -----------------------------------------------------------------------------
    out.deleteOthersAsUser = await call(subscriptions.deleteSubscription, user('user-1', { params: { subId: s3 } }));
    out.afterUserDelete = row(s3) || null;
    out.deleteForeignAdmin = await call(subscriptions.deleteSubscription, foreignAdmin({ params: { subId: s3 } }));
    out.deleteAsAdmin = await call(subscriptions.deleteSubscription, adminSession({ params: { subId: s3 } }));
    out.afterAdminDelete = row(s3) || null;
    out.deleteEvent = lastEvent();

    // --- Settings > Subscriptions data ---------------------------------------------------------
    out.settingsList = await subscriptions.listAllForAdmin(${JSON.stringify(ORG)}, 'admin-1');

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

function runProbe() {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-subscription-admin-'));
    tmpDirs.push(tmpDir);
    const dbFile = path.join(tmpDir, 'portal.db');

    const seed = path.join(tmpDir, 'seed.js');
    fs.writeFileSync(seed, `
        const fs = require('fs');
        const Database = require('node:sqlite').DatabaseSync;
        const db = new Database(${JSON.stringify(dbFile)});
        db.exec(fs.readFileSync(${JSON.stringify(SCHEMA)}, 'utf8'));
        db.prepare(\`INSERT INTO organizations
            (uuid, portal_id, display_name, handle, idp_ref_id, configuration, created_by, updated_by)
            VALUES (?,?,?,?,?,?,?,?)\`)
            .run(${JSON.stringify(ORG)}, ${JSON.stringify(PORTAL)}, 'Default', 'default', 'idp-1', '{}', 'test', 'test');
        db.exec(${JSON.stringify(SEED)});
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);

    const cfgFile = path.join(tmpDir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile));
    const runner = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(runner, PROBE.replace('DB_FILE', JSON.stringify(dbFile)));

    const run = spawnSync(process.execPath, [runner, '--config', cfgFile], {
        cwd: PROJECT_ROOT,
        encoding: 'utf8',
        env: { PATH: process.env.PATH, HOME: process.env.HOME },
    });
    assert.equal(run.status, 0, `probe failed: ${run.stderr}`);
    const line = run.stdout.split('\n').find((l) => l.startsWith('PROBE_JSON:'));
    assert.ok(line, `no PROBE_JSON in stdout: ${run.stdout}\n${run.stderr}`);
    return JSON.parse(line.slice('PROBE_JSON:'.length));
}

let results;
const r = () => results || (results = runProbe());

test('a subscriber lists only their own subscriptions, with their token', () => {
    const { listUser1, listIds, ids } = r();
    assert.equal(listUser1.status, 200);
    assert.deepEqual(listIds.user1, [ids.s1]);
    assert.ok(listUser1.body.list[0].subscriptionToken, 'the owner gets their token');
});

test('an admin session and a dp:organization_subscription:manage token list every subscription in the organization', () => {
    const { listIds, ids } = r();
    const all = [ids.s1, ids.s2, ids.s3].sort();
    assert.deepEqual(listIds.adminSession, all);
    assert.deepEqual(listIds.adminToken, all);
    assert.deepEqual(listIds.adminFiltered, [ids.s3], 'artifactId still filters');
});

test('query=user:@me lists only the caller\'s own subscriptions, for an admin too', () => {
    const { byQuery: b, ids: i } = r();
    assert.equal(b.meUser2.status, 200);
    assert.deepEqual(b.meUser2.ids, [i.s2, i.s3].sort());
    assert.deepEqual(b.meAdminSession.ids, [], 'an admin session gets its own (none), not the organization\'s');
    assert.deepEqual(b.meAdminToken.ids, [], 'so does a dp:organization_subscription:manage token');
    assert.deepEqual(b.meAdminFiltered.ids, [], 'with artifactId too');
});

test('an admin lists one user\'s subscriptions by IdP subject or display name', () => {
    const { byQuery: b, ids: i } = r();
    assert.deepEqual(b.adminBySubject.ids, [i.s2, i.s3].sort(), 'by IdP subject');
    assert.deepEqual(b.adminByName.ids, [i.s2, i.s3].sort(), 'by display name, ignoring case');
    assert.deepEqual(b.adminBySharedName.ids, [i.s1], 'users who share a display name all match');
    assert.deepEqual(b.adminByNameFiltered.ids, [i.s3], 'with artifactId too');
    assert.equal(b.adminUnknown.status, 200);
    assert.deepEqual(b.adminUnknown.ids, [], 'an unknown user lists nothing');
    assert.deepEqual(b.adminPlainMe.ids, [], 'user:me is a user named me, not the caller');
});

test('anyone else lists only their own, by any of their names; another user\'s is 403', () => {
    const { byQuery: b, ids: i } = r();
    assert.deepEqual(b.userOwnName.ids, [i.s2, i.s3].sort());
    assert.equal(b.userOther.status, 403);
    assert.equal(b.userUnknown.status, 403, 'whether the user exists is not told');
});

test('a query of any other form is 400', () => {
    const { byQuery: b } = r();
    assert.equal(b.badForm.status, 400);
    assert.equal(b.emptyUser.status, 400);
});

test('an admin session of another organization is not an admin here', () => {
    assert.deepEqual(r().listIds.foreignAdmin, []);
    assert.equal(r().deleteForeignAdmin.status, 404);
});

test('an admin never gets another user\'s token', () => {
    const { listAdminSession, getAsAdmin, getOwnAsOwner } = r();
    for (const s of listAdminSession.body.list) assert.equal(s.subscriptionToken, null);
    assert.equal(getAsAdmin.status, 200);
    assert.equal(getAsAdmin.body.subscriptionToken, null);
    assert.ok(getOwnAsOwner.body.subscriptionToken, 'the owner still reads their token');
});

test('subscriptions carry the artifact name and type, and the plan handle', () => {
    const { listAdminSession, ids } = r();
    const byId = Object.fromEntries(listAdminSession.body.list.map((s) => [s.subscriptionId, s]));
    assert.equal(byId[ids.s2].artifactName, 'Weather API');
    assert.equal(byId[ids.s2].artifactType, 'RestApi');
    assert.equal(byId[ids.s2].subscriptionPlanId, 'silver');
    assert.equal(byId[ids.s3].artifactType, 'Mcp');
});

test('a subscriber can\'t read, suspend, move or unsubscribe someone else\'s subscription', () => {
    const o = r();
    assert.equal(o.getOthersAsUser.status, 404);
    assert.equal(o.suspendOthersAsUser.status, 404);
    assert.equal(o.afterUserSuspend.status, 'ACTIVE');
    assert.equal(o.changeOthersAsUser.status, 404);
    assert.equal(o.deleteOthersAsUser.status, 404);
    assert.ok(o.afterUserDelete, 'the subscription is still there');
});

test('an admin suspends and resumes any subscription; it stays the owner\'s, and the event names the owner', () => {
    const o = r();
    assert.equal(o.suspendAsAdmin.status, 200);
    assert.equal(o.suspendAsAdmin.body.status, 'INACTIVE');
    assert.deepEqual({ status: o.afterAdminSuspend.status, created_by: o.afterAdminSuspend.created_by, updated_by: o.afterAdminSuspend.updated_by },
        { status: 'INACTIVE', created_by: 'user-2', updated_by: 'admin-1' });
    assert.equal(o.suspendEvent.type, 'subscription.updated');
    assert.equal(JSON.parse(o.suspendEvent.payload).subscriber_id, o.ownerSubscriberId);
    assert.equal(o.resumeAsAdminToken.status, 200);
    assert.equal(o.afterResume.status, 'ACTIVE');
    assert.equal(o.afterResume.updated_by, 'admin-2');
});

test('an admin renames any subscription; it stays the owner\'s, and the event names the owner', () => {
    const o = r();
    assert.equal(o.renameOthersAsUser.status, 404);
    assert.equal(o.afterUserRename.display_name, null);

    assert.equal(o.renameAsAdmin.status, 200);
    assert.equal(o.renameAsAdmin.body.name, 'Admin label');
    assert.deepStrictEqual(
        { display_name: o.afterAdminRename.display_name, created_by: o.afterAdminRename.created_by, updated_by: o.afterAdminRename.updated_by },
        { display_name: 'Admin label', created_by: 'user-2', updated_by: 'admin-1' });
    assert.equal(o.renameEvent.type, 'subscription.updated');
    const payload = JSON.parse(o.renameEvent.payload);
    assert.deepStrictEqual([payload.name, payload.subscriber_id], ['Admin label', o.ownerSubscriberId]);

    assert.equal(o.renameWithStatusAsAdminToken.status, 200);
    assert.deepStrictEqual({ status: o.afterAdminTokenRename.status, display_name: o.afterAdminTokenRename.display_name },
        { status: 'INACTIVE', display_name: 'Paused by admin' });
    assert.equal(o.resumeAfterRename.status, 200);

    assert.equal(o.renameAsReader.status, 404, 'a read-only token renames only its own subscriptions');
    assert.equal(o.renameAsOwner.status, 200);
    assert.equal(o.afterOwnerRename.display_name, 'Owner label');
    assert.equal(o.afterOwnerRename.updated_by, 'user-2');
});

test('an admin moves any subscription to another plan the API offers', () => {
    const o = r();
    assert.equal(o.changeAsAdmin.status, 200);
    assert.equal(o.afterChange.plan_uuid, 'plan-free');
    assert.equal(o.afterChange.created_by, 'user-2');
    assert.equal(o.afterChange.updated_by, 'admin-1');
    assert.equal(o.changeEvent.type, 'subscription.plan_changed');
    assert.equal(JSON.parse(o.changeEvent.payload).subscriber_id, o.ownerSubscriberId);
});

test('only the owner regenerates a subscription token, admins included', () => {
    assert.equal(r().regenerateAsAdmin.status, 404);
    assert.equal(r().regenerateAsOwner.status, 200);
});

test('an admin unsubscribes any subscription, and the control planes are told', () => {
    const o = r();
    assert.equal(o.deleteAsAdmin.status, 200);
    assert.equal(o.afterAdminDelete, null);
    assert.equal(o.deleteEvent.type, 'subscription.deleted');
    assert.equal(o.deleteEvent.aggregate_uuid, o.ids.s3);
});

test('Settings > Subscriptions lists every subscription, without tokens, with whether it is paid', () => {
    const o = r();
    assert.deepEqual(o.settingsList.map((s) => s.subscriptionId).sort(), [o.ids.s1, o.ids.s2].sort());
    for (const s of o.settingsList) {
        assert.equal(s.subscriptionToken, null);
        assert.equal(s.paid, false);
        assert.equal(s.endsAt, null);
        assert.ok(s.createdBy, 'the subscriber is shown');
    }
});

test('a dp:organization_subscription:read token reads every subscription but changes none of them', () => {
    const o = r();
    const all = [o.ids.s1, o.ids.s2, o.ids.s3].sort();
    assert.deepEqual(o.listReader.ids, all, 'lists every subscription in the organization');
    assert.deepEqual(o.byNameReader.ids, [o.ids.s2, o.ids.s3].sort(), 'lists another user\'s by name');
    assert.equal(o.getAsReader.status, 200, 'reads another user\'s subscription');
    assert.equal(o.getAsReader.body.subscriptionToken, null, 'without their token');
    assert.equal(o.suspendAsReader.status, 404);
    assert.equal(o.changeAsReader.status, 404);
    assert.equal(o.afterReader.status, 'ACTIVE', 'not suspended');
    assert.equal(o.afterReader.plan_uuid, 'plan-silver', 'plan not changed');
    assert.equal(o.deleteAsReader.status, 404);
    assert.ok(o.afterReaderDelete, 'not deleted');
});

test('dp:organization_subscription:manage is granted to admins only, and both scopes are declared in the API spec', () => {
    const mapping = fs.readFileSync(ROLE_MAPPING, 'utf8');
    const grant = (role) => {
        const start = mapping.indexOf(`- name: ${role}\n`);
        const next = mapping.indexOf('\n  - name:', start + 1);
        return mapping.slice(start, next === -1 ? undefined : next);
    };
    assert.match(grant('dp_admin'), /- dp:organization_subscription:manage\n/);
    assert.doesNotMatch(grant('dp_subscriber'), /dp:organization_subscription:/);
    const spec = fs.readFileSync(SPEC, 'utf8');
    assert.match(spec, /\n {12}dp:organization_subscription:read: /);
    assert.match(spec, /\n {12}dp:organization_subscription:manage: /);
});
