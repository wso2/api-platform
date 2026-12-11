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
 * Editing a subscription plan that has subscriptions (PUT /subscription-plans), against a real
 * database. Its subscribers keep what they subscribed to: an administrator can change only its
 * description, and a change to its name, reference or conditions is refused (409 PLAN_SUBSCRIBED)
 * with nothing saved. A plan with no subscriptions is edited as before, and the Platform API's own
 * updates are applied (it locks the same fields on its side).
 *
 * Same setup as apiMetadataService.planDeprecate.handlers.test.js.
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
const deletedEvents = () => count("SELECT COUNT(*) AS n FROM events WHERE type = 'subscription_plan.deleted'");
const deprecate = (planId, req) => call(plans.deleteSubscriptionPlan, (req || as)({ params: { planId } }));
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

const PROBE = `
(async () => {
    const put = (body, req) => call(plans.putSubscriptionPlans, (req || as)({ body }));
    const saved = (await getPlan('gold')).body;

    out.descriptionOnly = await put({ id: 'gold', displayName: 'Gold', description: 'For production' });
    // What the editor sends: every field as it was read, with a new description.
    out.roundTrip = await put({ id: 'gold', displayName: saved.displayName, refId: saved.refId,
        description: 'For production traffic', conditions: saved.conditions });
    out.goldAfterDescription = (await getPlan('gold')).body;

    out.rename = await put({ id: 'gold', displayName: 'Gold 2' });
    out.newConditions = await put({ id: 'gold', displayName: 'Gold', conditions: [{ id: 'requests', type: 'request-count',
        params: { limits: [{ count: 5, timeAmount: 1, timeUnit: 'MINUTE' }], onExceed: 'reject' } }] });
    out.unlimited = await put({ id: 'gold', displayName: 'Gold', conditions: [] });
    out.newRefId = await put({ id: 'gold', displayName: 'Gold', refId: 'other' });
    out.inBulk = await put([{ id: 'bronze', displayName: 'Bronze' }, { id: 'gold', displayName: 'Gold 2' }]);
    out.bronzeRows = count("SELECT COUNT(*) AS n FROM subscription_plans WHERE handle = 'bronze'");
    out.goldAfterRefusals = (await getPlan('gold')).body;

    out.silverRenamed = await put({ id: 'silver', displayName: 'Silver 2', conditions: [] });
    out.platformRename = await put({ id: 'gold', displayName: 'Gold (legacy)' }, platformApi);
    out.goldAfterPlatform = (await getPlan('gold')).body;

    process.stdout.write('\\nPROBE_JSON:' + JSON.stringify(out) + '\\n');
    process.exit(0);
})();
`;

const SEED = `
    INSERT INTO api_metadata (uuid, org_uuid, portal_id, name, status, version, type, handle, ref_id, created_by, updated_by)
        VALUES ('api-1', '${ORG}', '${PORTAL}', 'weather-v1', 'PUBLISHED', 'v1', 'RestApi', 'weather-v1', 'weather-v1', 'test', 'test');
    INSERT INTO subscription_plans (uuid, org_uuid, portal_id, handle, display_name, ref_id, created_by, updated_by) VALUES
        ('plan-gold', '${ORG}', '${PORTAL}', 'gold', 'Gold', 'gold', 'test', 'test'),
        ('plan-silver', '${ORG}', '${PORTAL}', 'silver', 'Silver', 'silver', 'test', 'test');
    INSERT INTO api_subscription_plan_mappings (uuid, api_uuid, plan_uuid, portal_id, created_by) VALUES
        ('map-gold', 'api-1', 'plan-gold', '${PORTAL}', 'test'),
        ('map-silver', 'api-1', 'plan-silver', '${PORTAL}', 'test');
    INSERT INTO subscriptions (uuid, created_by, updated_by, api_uuid, plan_uuid, org_uuid, portal_id, token, status) VALUES
        ('sub-g1', 'user-1', 'user-1', 'api-1', 'plan-gold', '${ORG}', '${PORTAL}', 'token-g1', 'ACTIVE');
    INSERT INTO subscription_plan_conditions (uuid, plan_uuid, portal_id, condition_id, condition_type, params, sort_order)
        VALUES ('c1', 'plan-gold', '${PORTAL}', 'requests', 'request-count',
            CAST('{"onExceed":"reject","limits":[{"timeUnit":"MINUTE","count":100,"timeAmount":1}]}' AS BLOB), 0);
`;

function runProbe(name, seedSql, probe) {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), `ap-plan-subscribed-edit-${name}-`));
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

let results;
const probe = () => results || (results = runProbe('edit', SEED, PROBE));
const REFUSED = /has subscriptions, so only its description can be changed/;

test('a plan with subscriptions takes a new description', () => {
    const out = probe();
    assert.equal(out.descriptionOnly.status, 200, JSON.stringify(out.descriptionOnly));
    assert.equal(out.roundTrip.status, 200, JSON.stringify(out.roundTrip));
    assert.equal(out.goldAfterDescription.description, 'For production traffic');
});

test('its name, conditions and reference are refused, and nothing is saved', () => {
    const out = probe();
    for (const key of ['rename', 'newConditions', 'unlimited', 'newRefId', 'inBulk']) {
        assert.equal(out[key].status, 409, `${key}: ${JSON.stringify(out[key])}`);
        assert.match(JSON.stringify(out[key].body), REFUSED, key);
    }
    assert.equal(out.bronzeRows, 0);
    assert.equal(out.goldAfterRefusals.displayName, 'Gold');
    assert.equal(out.goldAfterRefusals.refId, 'gold');
    assert.equal(out.goldAfterRefusals.conditions.length, 1);
    assert.equal(out.goldAfterRefusals.conditions[0].params.limits[0].count, 100);
});

test('a plan without subscriptions is edited as before', () => {
    const out = probe();
    assert.equal(out.silverRenamed.status, 200, JSON.stringify(out.silverRenamed));
});

test("the Platform API's update is applied", () => {
    const out = probe();
    assert.equal(out.platformRename.status, 200, JSON.stringify(out.platformRename));
    assert.equal(out.goldAfterPlatform.displayName, 'Gold (legacy)');
});
