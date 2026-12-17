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
 * Deprecating a subscription plan (POST /subscription-plans/deprecate), and deleting one (DELETE
 * /subscription-plans/{planId}, only a plan nothing uses), against a real database. A deprecated plan
 * is kept with its conditions, offers and subscriptions,
 * which keep working; it can't be edited, subscribed to or newly offered by an API, and one
 * subscription_plan.deprecated event tells the Platform API, which deprecates it too. A database not
 * upgraded yet (no subscription_plans.deprecated_at) reads every plan as current and refuses to
 * deprecate one with 503, until the column is added.
 *
 * Same setup as billing/billing.handlers.test.js: a temporary SQLite file built from the shipped
 * schema, driven through one child process so later calls see what earlier ones did.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');
const PLAN_SERVICE = path.join(__dirname, 'apiMetadataService.js');
const SUBSCRIPTION_SERVICE = path.join(__dirname, 'subscriptionService.js');
const UTIL = path.join(__dirname, '..', 'utils', 'util.js');
const DB_DRIVER = path.join(__dirname, '..', 'db', 'driver.js');
const SQLITE_COLUMNS = path.join(__dirname, '..', 'db', 'sqliteColumns.js');
const SCHEMA = path.join(PROJECT_ROOT, 'database', 'schema.sqlite.sql');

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

const PROBE_HEAD = `
const plans = require(${JSON.stringify(PLAN_SERVICE)});
const subscriptions = require(${JSON.stringify(SUBSCRIPTION_SERVICE)});
const util = require(${JSON.stringify(UTIL)});
const portalDb = require(${JSON.stringify(DB_DRIVER)});
const sqliteColumns = require(${JSON.stringify(SQLITE_COLUMNS)});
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

const as = (extra) => Object.assign(
    { orgId: ${JSON.stringify(ORG)}, auth: { userId: 'admin-1' }, baseUrl: '/api/v0.9', query: {}, params: {}, body: {} },
    extra || {}
);
const asUser = (userId, extra) => as({ ...extra, auth: { userId } });
const platformApi = (extra) => as({ ...extra, auth: { mode: 'shared-key', userId: null } });

const db = new Database(DB_FILE);
const count = (q, ...p) => db.prepare(q).get(...p).n;
const deprecatedEvents = () => count("SELECT COUNT(*) AS n FROM events WHERE type = 'subscription_plan.deprecated'");
const deletedEvents = () => count("SELECT COUNT(*) AS n FROM events WHERE type = 'subscription_plan.deleted'");
const deprecate = (planId, req) => call(plans.deprecateSubscriptionPlan, (req || as)({ body: { id: planId } }));
const remove = (planId, req) => call(plans.deleteSubscriptionPlan, (req || as)({ params: { planId } }));
// Reads the plan back; a mutation answers before its transaction commits, and this waits for it.
const getPlan = (planId) => call(plans.getSubscriptionPlan, as({ params: { planId } }));
const subscribe = (userId, planId) => call(subscriptions.createSubscription,
    asUser(userId, { body: { artifactId: 'weather-v1', subscriptionPlanId: planId } }));
const offer = (apiHandle, ...planIds) => call(plans.updateAPIMetadata, as({ params: { apiId: apiHandle }, files: {},
    body: { metadata: JSON.stringify({ name: apiHandle, version: 'v1', type: 'RestApi',
        endPoints: { productionURL: 'https://backend.example.com', sandboxURL: 'https://backend.example.com' },
        subscriptionPlans: planIds.map((id) => ({ id })) }) } }));
const publishNew = (...planIds) => call(plans.createAPIMetadata, as({ body: { metadata: JSON.stringify({
    id: 'news', name: 'News API', version: 'v1', type: 'RestApi', status: 'PUBLISHED', labels: [],
    endPoints: { productionURL: 'https://news.example.com' },
    subscriptionPlans: planIds.map((id) => ({ id })),
}) }, files: { definition: [{ originalname: 'openapi.json',
    buffer: Buffer.from(JSON.stringify({ openapi: '3.0.3', info: { title: 'News API', version: 'v1' }, paths: {} })) }] } }));
const offeredBy = (apiUuid) => db.prepare('SELECT sp.handle FROM api_subscription_plan_mappings m JOIN subscription_plans sp '
    + 'ON sp.uuid = m.plan_uuid WHERE m.api_uuid = ? ORDER BY sp.handle').all(apiUuid).map((r) => r.handle);
`;

const UPGRADED_PROBE = `
(async () => {
    const eventsBefore = count('SELECT COUNT(*) AS n FROM events');

    // --- a plan with subscriptions and an API offering it is deprecated ------
    out.goldDeprecated = await deprecate('gold');
    out.goldAfter = await getPlan('gold');
    out.goldRow = db.prepare("SELECT deprecated_at, updated_by FROM subscription_plans WHERE handle = 'gold'").get();
    out.goldConditionRows = count("SELECT COUNT(*) AS n FROM subscription_plan_conditions WHERE plan_uuid = 'plan-gold'");
    out.goldSubs = db.prepare("SELECT uuid, plan_uuid, status FROM subscriptions WHERE plan_uuid = 'plan-gold' ORDER BY uuid").all();
    out.offeredByWeather = offeredBy('api-1');
    out.deprecatedEventsAfterGold = deprecatedEvents();
    out.deletedEventsAfterGold = deletedEvents();
    out.lastEvent = db.prepare('SELECT type, aggregate_type, aggregate_uuid, payload FROM events ORDER BY rowid DESC LIMIT 1').get();

    // --- again: nothing changes ---------------------------------------------
    out.goldAgain = await deprecate('gold');
    out.deprecatedAtAfterAgain = db.prepare("SELECT deprecated_at FROM subscription_plans WHERE handle = 'gold'").get().deprecated_at;
    out.deprecatedEventsAfterAgain = deprecatedEvents();
    out.missing = await deprecate('no-such-plan');
    out.noId = await call(plans.deprecateSubscriptionPlan, as({ body: {} }));

    // --- listed after the current plans --------------------------------------
    out.list = await call(plans.listSubscriptionPlans, as());

    // --- read-only to administrators; the Platform API's update keeps it deprecated ---
    out.edit = await call(plans.putSubscriptionPlans, as({ body: { id: 'gold', displayName: 'Gold 2' } }));
    out.editInBulk = await call(plans.putSubscriptionPlans, as({ body: [
        { id: 'bronze', displayName: 'Bronze' }, { id: 'gold', displayName: 'Gold 2' },
    ] }));
    out.bronzeRows = count("SELECT COUNT(*) AS n FROM subscription_plans WHERE handle = 'bronze'");
    const eventsBeforePlatform = count('SELECT COUNT(*) AS n FROM events');
    out.platformUpdate = await call(plans.putSubscriptionPlans, platformApi({ body: { id: 'gold', displayName: 'Gold (legacy)' } }));
    out.goldAfterPlatform = await getPlan('gold');
    out.platformEvents = count('SELECT COUNT(*) AS n FROM events') - eventsBeforePlatform;

    // --- not offered for new subscriptions -----------------------------------
    out.offeredOnPage = (await util.appendSubscriptionPlanDetails(${JSON.stringify(ORG)},
        [{ id: 'free' }, { id: 'gold' }, { id: 'silver' }], 'api-1')).map((p) => p.id);
    out.shownToSubscriber = (await util.appendSubscriptionPlanDetails(${JSON.stringify(ORG)},
        [{ id: 'free' }, { id: 'gold' }, { id: 'silver' }], 'api-1', ['gold']))
        .map((p) => ({ id: p.id, deprecated: p.deprecated }));
    out.subscribeGold = await subscribe('user-9', 'gold');
    out.subscribeSilver = await subscribe('user-9', 'silver');
    const silverSub = db.prepare("SELECT uuid FROM subscriptions WHERE created_by = 'user-9'").get();
    out.changeToGold = await call(subscriptions.changePlan, asUser('user-9', {
        params: { subId: silverSub.uuid }, body: { artifactId: 'weather-v1', planId: 'gold' } }));
    out.user9Plan = db.prepare('SELECT plan_uuid FROM subscriptions WHERE uuid = ?').get(silverSub.uuid).plan_uuid;

    // --- existing subscriptions keep working ---------------------------------
    out.existingSub = await call(subscriptions.getSubscription, asUser('user-1', { params: { subId: 'sub-g1' } }));
    out.regenerated = await call(subscriptions.regenerateSubscriptionToken, asUser('user-1', { params: { subId: 'sub-g1' } }));
    out.tokenChanged = db.prepare("SELECT token FROM subscriptions WHERE uuid = 'sub-g1'").get().token !== 'token-g1';
    out.stayOnGold = await call(subscriptions.changePlan, asUser('user-1', {
        params: { subId: 'sub-g1' }, body: { artifactId: 'weather-v1', planId: 'gold' } }));

    // --- not newly offered by an API; one that offers it keeps it -------------
    out.addToMaps = await offer('maps-v1', 'gold');
    out.offeredByMaps = offeredBy('api-2');
    out.republishWeather = await offer('weather-v1', 'free', 'gold', 'silver');
    out.offeredByWeatherAfter = offeredBy('api-1');
    out.publishNewWithGold = await publishNew('gold');
    out.newsRows = count("SELECT COUNT(*) AS n FROM api_metadata WHERE handle = 'news'");

    // --- the Platform API's DELETE undoes a failed publish: it removes a plan it created that nothing
    // --- uses, and keeps one an API offers ---------------------------------------------------------
    out.tempCreated = await call(plans.addSubscriptionPlans, platformApi({ body: { id: 'temp', displayName: 'Temp' } }));
    const eventsBeforeUndo = count('SELECT COUNT(*) AS n FROM events');
    out.tempRemoved = await remove('temp', platformApi);
    out.tempRows = count("SELECT COUNT(*) AS n FROM subscription_plans WHERE handle = 'temp'");
    out.silverByPlatform = await remove('silver', platformApi);
    out.silverAfter = await getPlan('silver');
    out.undoEvents = count('SELECT COUNT(*) AS n FROM events') - eventsBeforeUndo;
    out.deprecatedEventsAfterSilver = deprecatedEvents();

    // --- an administrator's DELETE deletes a plan nothing uses, with one deleted event, and refuses one
    // --- an API offers (deprecate it instead) ---------------------------------------------------------
    out.spareCreated = await call(plans.addSubscriptionPlans, as({ body: { id: 'spare', displayName: 'Spare' } }));
    const deletedBefore = deletedEvents();
    out.spareDeleted = await remove('spare');
    out.spareRows = count("SELECT COUNT(*) AS n FROM subscription_plans WHERE handle = 'spare'");
    out.spareDeletedEvents = deletedEvents() - deletedBefore;
    out.silverByAdmin = await remove('silver');
    out.silverAfterAdmin = await getPlan('silver');
    out.deletedEventsAfterSilver = deletedEvents() - deletedBefore;
    out.eventsTotal = count('SELECT COUNT(*) AS n FROM events') - eventsBefore;

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

// A PostgreSQL or SQL Server database from an earlier release before its migration steps are applied:
// no subscription_plans.deprecated_at yet.
const NOT_UPGRADED_PROBE = `
(async () => {
    out.list = await call(plans.listSubscriptionPlans, as());
    out.refused = await deprecate('gold');
    out.goldAfterRefusal = await getPlan('gold');
    out.eventsAfterRefusal = deprecatedEvents();
    out.subscribeSilver = await subscribe('user-9', 'silver');
    // What SQLite does at startup; the migration steps add the column on the other databases.
    out.added = await sqliteColumns.ensureColumns(portalDb);
    out.addedAgain = await sqliteColumns.ensureColumns(portalDb);
    out.deprecatedOnceUpgraded = await deprecate('gold');
    out.goldAfterUpgrade = await getPlan('gold');

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

const SEED = `
    INSERT INTO api_metadata (uuid, org_uuid, portal_id, name, status, version, type, handle, ref_id, created_by, updated_by)
        VALUES ('api-1', '${ORG}', '${PORTAL}', 'weather-v1', 'PUBLISHED', 'v1', 'RestApi', 'weather-v1', 'weather-v1', 'test', 'test');
    INSERT INTO api_metadata (uuid, org_uuid, portal_id, name, status, version, type, handle, ref_id, created_by, updated_by)
        VALUES ('api-2', '${ORG}', '${PORTAL}', 'maps-v1', 'PUBLISHED', 'v1', 'RestApi', 'maps-v1', 'maps-v1', 'test', 'test');
    INSERT INTO subscription_plans (uuid, org_uuid, portal_id, handle, display_name, ref_id, created_by, updated_by) VALUES
        ('plan-gold', '${ORG}', '${PORTAL}', 'gold', 'Gold', 'gold', 'test', 'test'),
        ('plan-silver', '${ORG}', '${PORTAL}', 'silver', 'Silver', 'silver', 'test', 'test'),
        ('plan-free', '${ORG}', '${PORTAL}', 'free', 'Free', 'free', 'test', 'test');
    INSERT INTO api_subscription_plan_mappings (uuid, api_uuid, plan_uuid, portal_id, created_by) VALUES
        ('map-free', 'api-1', 'plan-free', '${PORTAL}', 'test'),
        ('map-gold', 'api-1', 'plan-gold', '${PORTAL}', 'test'),
        ('map-silver', 'api-1', 'plan-silver', '${PORTAL}', 'test');
    INSERT INTO subscriptions (uuid, created_by, updated_by, api_uuid, plan_uuid, org_uuid, portal_id, token, status) VALUES
        ('sub-g1', 'user-1', 'user-1', 'api-1', 'plan-gold', '${ORG}', '${PORTAL}', 'token-g1', 'ACTIVE'),
        ('sub-g2', 'user-2', 'user-2', 'api-1', 'plan-gold', '${ORG}', '${PORTAL}', 'token-g2', 'INACTIVE');
`;

const GOLD_CONDITION = `
    INSERT INTO subscription_plan_conditions (uuid, plan_uuid, portal_id, condition_id, condition_type, params)
        VALUES ('c1', 'plan-gold', '${PORTAL}', 'requests', 'request-count',
            CAST('{"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}' AS BLOB));
`;

function runProbe(name, seedSql, probe) {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), `ap-plan-deprecate-${name}-`));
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
        db.exec(${JSON.stringify(seedSql)});
    `);
    const seeded = spawnSync(process.execPath, [seed], { cwd: PROJECT_ROOT, encoding: 'utf8' });
    assert.equal(seeded.status, 0, `seeding failed: ${seeded.stderr}`);

    const cfgFile = path.join(tmpDir, 'config.toml');
    fs.writeFileSync(cfgFile, CONFIG(dbFile));
    const runner = path.join(tmpDir, 'probe.js');
    fs.writeFileSync(runner, PROBE_HEAD.replace('DB_FILE', JSON.stringify(dbFile)) + probe);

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

let upgradedResults;
const upgraded = () => upgradedResults || (upgradedResults = runProbe('upgraded', SEED + GOLD_CONDITION, UPGRADED_PROBE));

let notUpgradedResults;
const notUpgraded = () => notUpgradedResults || (notUpgradedResults = runProbe('not-upgraded',
    `${SEED}; ALTER TABLE subscription_plans DROP COLUMN deprecated_at;`, NOT_UPGRADED_PROBE));

// ---------------------------------------------------------------------------
// deprecating
// ---------------------------------------------------------------------------

test('deleting a plan with subscriptions deprecates it: 204, and the plan is kept, marked deprecated', () => {
    const r = upgraded();
    assert.equal(r.goldDeprecated.status, 204, JSON.stringify(r.goldDeprecated.body));
    assert.equal(r.goldAfter.status, 200);
    assert.equal(r.goldAfter.body.id, 'gold');
    assert.equal(r.goldAfter.body.deprecated, true);
    assert.ok(!Number.isNaN(Date.parse(r.goldAfter.body.deprecatedAt)), r.goldAfter.body.deprecatedAt);
    assert.ok(r.goldRow.deprecated_at);
    assert.equal(r.goldRow.updated_by, 'admin-1');
});

test('a deprecated plan keeps its conditions, its subscriptions and the APIs that offer it', () => {
    const r = upgraded();
    assert.equal(r.goldConditionRows, 1);
    assert.deepEqual(r.goldAfter.body.conditions.map((c) => c.type), ['request-count']);
    assert.deepEqual(r.goldSubs, [
        { uuid: 'sub-g1', plan_uuid: 'plan-gold', status: 'ACTIVE' },
        { uuid: 'sub-g2', plan_uuid: 'plan-gold', status: 'INACTIVE' },
    ]);
    assert.deepEqual(r.offeredByWeather, ['free', 'gold', 'silver']);
});

test('deprecating a plan publishes one subscription_plan.deprecated event and no deleted event', () => {
    const r = upgraded();
    assert.equal(r.deprecatedEventsAfterGold, 1);
    assert.equal(r.deletedEventsAfterGold, 0);
    assert.equal(r.lastEvent.type, 'subscription_plan.deprecated');
    assert.equal(r.lastEvent.aggregate_type, 'subscription_plan');
    assert.equal(r.lastEvent.aggregate_uuid, 'plan-gold');
    assert.deepEqual(JSON.parse(r.lastEvent.payload), { handle: 'gold' });
});

test('deprecating a deprecated plan answers 204 and changes nothing', () => {
    const r = upgraded();
    assert.equal(r.goldAgain.status, 204);
    assert.equal(r.deprecatedAtAfterAgain, r.goldRow.deprecated_at);
    assert.equal(r.deprecatedEventsAfterAgain, 1);
});

test('deprecating a plan that does not exist answers 404', () => {
    assert.equal(upgraded().missing.status, 404);
});

test('deprecating without an id in the body answers 400', () => {
    assert.equal(upgraded().noId.status, 400);
});

test('plan lists show deprecated plans after the current ones', () => {
    const r = upgraded().list;
    assert.equal(r.status, 200);
    assert.deepEqual(r.body.list.map((p) => [p.id, p.deprecated]), [['free', false], ['silver', false], ['gold', true]]);
    assert.equal(r.body.list[0].deprecatedAt, undefined);
});

test('the Platform API\'s DELETE (the undo of a failed publish) removes a plan nothing uses, and sends nothing back', () => {
    const r = upgraded();
    assert.equal(r.tempCreated.status, 201);
    assert.equal(r.tempRemoved.status, 204);
    assert.equal(r.tempRows, 0, 'removed, not deprecated: a publish retried later creates it again');
    assert.equal(r.undoEvents, 0);
});

test('the Platform API\'s DELETE keeps a plan an API offers, as it is: 409 PLAN_IN_USE', () => {
    const r = upgraded();
    assert.equal(r.silverByPlatform.status, 409);
    assert.equal(r.silverByPlatform.body.code, 'PLAN_IN_USE');
    assert.equal(r.silverAfter.body.deprecated, false);
    assert.equal(r.deprecatedEventsAfterSilver, 1, 'only gold\'s deprecation was sent');
});

test('an administrator\'s DELETE deletes a plan nothing uses and publishes subscription_plan.deleted', () => {
    const r = upgraded();
    assert.equal(r.spareCreated.status, 201);
    assert.equal(r.spareDeleted.status, 204, JSON.stringify(r.spareDeleted.body));
    assert.equal(r.spareRows, 0);
    assert.equal(r.spareDeletedEvents, 1);
});

test('an administrator\'s DELETE refuses a plan an API offers: 409 PLAN_IN_USE, kept and not deprecated', () => {
    const r = upgraded();
    assert.equal(r.silverByAdmin.status, 409);
    assert.equal(r.silverByAdmin.body.code, 'PLAN_IN_USE');
    assert.match(r.silverByAdmin.body.description || r.silverByAdmin.body.message || '', /Deprecate it instead/);
    assert.equal(r.silverAfterAdmin.body.deprecated, false);
    assert.equal(r.deletedEventsAfterSilver, 1, 'only the spare plan\'s deletion was sent');
});

// ---------------------------------------------------------------------------
// read-only
// ---------------------------------------------------------------------------

test('an administrator can\'t edit a deprecated plan: 409 PLAN_DEPRECATED', () => {
    const r = upgraded().edit;
    assert.equal(r.status, 409);
    assert.equal(r.body.code, 'PLAN_DEPRECATED');
    assert.equal(r.body.message, 'The plan Gold is deprecated and can\'t be edited.');
});

test('a bulk update with a deprecated plan is refused as a whole', () => {
    const r = upgraded();
    assert.equal(r.editInBulk.status, 409);
    assert.equal(r.editInBulk.body.code, 'PLAN_DEPRECATED');
    assert.equal(r.bronzeRows, 0);
});

test('the Platform API\'s update of a deprecated plan is applied, and the plan stays deprecated', () => {
    const r = upgraded();
    assert.equal(r.platformUpdate.status, 200, JSON.stringify(r.platformUpdate.body));
    assert.equal(r.goldAfterPlatform.body.displayName, 'Gold (legacy)');
    assert.equal(r.goldAfterPlatform.body.deprecated, true);
    assert.equal(r.platformEvents, 0);
});

// ---------------------------------------------------------------------------
// not offered for new subscriptions
// ---------------------------------------------------------------------------

test('API and MCP pages leave a deprecated plan out', () => {
    assert.deepEqual(upgraded().offeredOnPage, ['free', 'silver']);
});

test('the page keeps a deprecated plan the user is subscribed to, marked deprecated', () => {
    assert.deepEqual(upgraded().shownToSubscriber, [
        { id: 'free', deprecated: false },
        { id: 'gold', deprecated: true },
        { id: 'silver', deprecated: false },
    ]);
});

test('subscribing to a deprecated plan is refused with 409 PLAN_DEPRECATED; a current plan of the API still works', () => {
    const r = upgraded();
    assert.equal(r.subscribeGold.status, 409);
    assert.equal(r.subscribeGold.body.code, 'PLAN_DEPRECATED');
    assert.equal(r.subscribeGold.body.message, 'The plan Gold (legacy) is deprecated and can\'t be subscribed to.');
    assert.equal(r.subscribeSilver.status, 201, JSON.stringify(r.subscribeSilver.body));
});

test('a subscription can\'t move onto a deprecated plan', () => {
    const r = upgraded();
    assert.equal(r.changeToGold.status, 409);
    assert.equal(r.changeToGold.body.code, 'PLAN_DEPRECATED');
    assert.equal(r.user9Plan, 'plan-silver');
});

test('a subscription on a deprecated plan keeps working', () => {
    const r = upgraded();
    assert.equal(r.existingSub.status, 200, JSON.stringify(r.existingSub.body));
    assert.equal(r.existingSub.body.subscriptionPlanName, 'Gold (legacy)');
    assert.equal(r.existingSub.body.status, 'ACTIVE');
    assert.equal(r.regenerated.status, 200, JSON.stringify(r.regenerated.body));
    assert.ok(r.tokenChanged);
    assert.equal(r.stayOnGold.status, 200, JSON.stringify(r.stayOnGold.body));
});

// ---------------------------------------------------------------------------
// API listings
// ---------------------------------------------------------------------------

test('a deprecated plan can\'t be added to an API that doesn\'t offer it', () => {
    const r = upgraded();
    assert.equal(r.addToMaps.status, 409);
    assert.equal(r.addToMaps.body.code, 'PLAN_DEPRECATED');
    assert.equal(r.addToMaps.body.message, 'The plan Gold (legacy) is deprecated and can\'t be added to an API.');
    assert.deepEqual(r.offeredByMaps, []);
    assert.equal(r.publishNewWithGold.status, 409);
    assert.equal(r.publishNewWithGold.body.code, 'PLAN_DEPRECATED');
    assert.equal(r.newsRows, 0);
});

test('an API that offers a deprecated plan keeps it when it is published again', () => {
    const r = upgraded();
    assert.equal(r.republishWeather.status, 200, JSON.stringify(r.republishWeather.body));
    assert.deepEqual(r.offeredByWeatherAfter, ['free', 'gold', 'silver']);
});

// ---------------------------------------------------------------------------
// a database not upgraded yet
// ---------------------------------------------------------------------------

test('without deprecated_at every plan reads as current', () => {
    const r = notUpgraded();
    assert.equal(r.list.status, 200);
    assert.deepEqual(r.list.body.list.map((p) => [p.id, p.deprecated]), [['free', false], ['gold', false], ['silver', false]]);
    assert.equal(r.subscribeSilver.status, 201, JSON.stringify(r.subscribeSilver.body));
});

test('without deprecated_at deprecating is refused with 503, keeping the plan as it was', () => {
    const r = notUpgraded();
    assert.equal(r.refused.status, 503);
    assert.match(r.refused.body.errors[0].message, /apply this release's database migration steps/);
    assert.equal(r.goldAfterRefusal.status, 200);
    assert.equal(r.goldAfterRefusal.body.deprecated, false);
    assert.equal(r.eventsAfterRefusal, 0);
});

test('once the column is added (SQLite: at startup) plans can be deprecated', () => {
    const r = notUpgraded();
    assert.deepEqual(r.added, ['subscription_plans.deprecated_at']);
    assert.deepEqual(r.addedAgain, []);
    assert.equal(r.deprecatedOnceUpgraded.status, 204, JSON.stringify(r.deprecatedOnceUpgraded.body));
    assert.equal(r.goldAfterUpgrade.body.deprecated, true);
});
