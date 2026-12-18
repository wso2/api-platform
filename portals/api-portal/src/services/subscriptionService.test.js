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
 * A user may hold several subscriptions to the same API and plan, each with an optional `name`.
 * The name is stored, returned, and sent to webhook subscribers as `name`; renaming publishes
 * subscription.updated with the unchanged status. These tests load the service against fakes of its data access, database and webhook
 * publisher.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const SERVICE_PATH = path.resolve(__dirname, './subscriptionService.js');
const dep = (rel) => path.resolve(__dirname, rel);

const API = {
    uuid: 'api-uuid-1', handle: 'orders-api', name: 'Orders', version: 'v1', ref_id: 'cp-orders', type: 'RestApi',
    subscription_plans: [{ uuid: 'plan-uuid-gold', handle: 'Gold', display_name: 'Gold Tier', ref_id: 'cp-gold' }],
};

/**
 * Loads subscriptionService with fakes. `stored` holds the subscription rows the fake database
 * has after each create() (sub-1, sub-2, ...). `actor` is the calling user, `createError` makes
 * create() throw, and `paidSubscriptions` lists the subscriptions that have billing. A
 * `state.beforeWrite(row)` hook runs before each update, standing in for another request that
 * changes the row after the handler first read it.
 */
function loadService({ createError, subscriptionNames = true, paidSubscriptions = [] } = {}) {
    const calls = { create: [], list: [], published: [], updateName: [], updateStatus: [], audit: [] };
    const stored = new Map();
    const state = { actor: 'user-uuid-1' };
    const withRefs = (row) => ({ ...row, api_metadata: API, subscription_plan: API.subscription_plans[0] });
    const owned = (subId, createdBy) => stored.has(subId) && (!createdBy || stored.get(subId).created_by === createdBy);
    const concurrentChange = (subId) => { if (state.beforeWrite && stored.has(subId)) state.beforeWrite(stored.get(subId)); };
    const subDao = {
        create: async (orgId, apiId, planId, createdBy, t, opts = {}) => {
            calls.create.push({ orgId, apiId, planId, createdBy, opts });
            if (createError) throw createError;
            const n = stored.size + 1;
            const row = {
                uuid: `sub-${n}`, created_by: createdBy, org_uuid: orgId, api_uuid: apiId, plan_uuid: planId,
                token: `tok-${n}`, status: 'ACTIVE', display_name: opts.name || null,
            };
            stored.set(row.uuid, row);
            return { ...row };
        },
        get: async (orgId, subId, createdBy) => (owned(subId, createdBy) ? withRefs(stored.get(subId)) : null),
        list: async (orgId, filters) => {
            calls.list.push(filters);
            return [...stored.values()].filter((r) => !filters.createdBy || r.created_by === filters.createdBy).map(withRefs);
        },
        updateStatus: async (orgId, subId, status, createdBy) => {
            calls.updateStatus.push({ subId, status });
            concurrentChange(subId);
            if (!owned(subId, createdBy)) return false;
            stored.get(subId).status = status;
            return true;
        },
        updateName: async (orgId, subId, name, updatedBy) => {
            calls.updateName.push({ subId, name });
            concurrentChange(subId);
            if (!owned(subId, updatedBy)) return false;
            stored.get(subId).display_name = name;
            return true;
        },
        updatePlan: async (orgId, subId, planId) => {
            concurrentChange(subId);
            if (!stored.has(subId)) return false;
            stored.get(subId).plan_uuid = planId;
            return true;
        },
        regenerateToken: async () => 'tok-regenerated',
        delete: async () => true,
        supportsSubscriptionNames: () => subscriptionNames,
    };
    const fakes = {
        '../dao/apiDao': { getId: async () => API.uuid, get: async () => [API] },
        '../dao/subscriptionDao': subDao,
        '../dao/userIdpReferenceDao': {
            resolveDisplay: async () => 'alice@example.com',
            buildSingleAuditFields: async () => ({}),
            buildListAuditFields: async (rows) => rows.map(() => ({})),
        },
        '../dao/planPricingDao': { getByPlan: async () => null },
        '../dao/subscriptionPlanDao': { isDeprecated: (plan) => Boolean(plan && plan.deprecated_at) },
        '../dao/billingSubscriptionDao': {
            getBySubscription: async (subId) => (paidSubscriptions.includes(subId) ? { subscription_uuid: subId } : null),
            setEndsAt: async () => {},
        },
        './billing/subscriptionBillingService': {
            endInProvider: async () => ({ removeNow: true }),
            SubscriptionBillingError: class extends Error {},
        },
        '../db/driver': {
            withTransaction: async (fn) => fn({}),
            isDuplicateKeyError: (err) => Boolean(err && err.duplicate),
        },
        './webhooks/eventPublisher': {
            publish: async (eventType, payload) => { calls.published.push({ eventType, payload }); },
        },
        '../utils/util': {
            resolveActor: () => state.actor,
            sendError: (res, status, message, opts) => res.status(status).json({ message, ...opts }),
            // As util.handleError does: a duplicate key is 409, anything else 500.
            handleError: (res, err) => (err.duplicate
                ? res.status(409).json({ code: 'CONFLICT' })
                : res.status(500).json({ message: err.message })),
            toPaginatedList: (list) => ({ list, count: list.length }),
        },
        '../config/logger': { error: () => {}, warn: () => {}, info: () => {} },
        '../middlewares/auditLogger': { logUserAction: (action, req, details) => { calls.audit.push({ action, details }); } },
    };
    const injected = Object.keys(fakes).map(dep);
    delete require.cache[SERVICE_PATH];
    Object.entries(fakes).forEach(([rel, exports]) => {
        const file = require.resolve(dep(rel));
        require.cache[file] = { id: file, filename: file, loaded: true, exports };
    });
    try {
        return { service: require(SERVICE_PATH), calls, state };
    } finally {
        injected.forEach((p) => delete require.cache[require.resolve(p)]);
        delete require.cache[SERVICE_PATH];
    }
}

function fakeResponse() {
    const res = { statusCode: null, body: null };
    res.status = (code) => { res.statusCode = code; return res; };
    res.json = (body) => { res.body = body; return res; };
    return res;
}

const request = (body = {}, query = {}) => ({ orgId: 'org-1', body, query, params: {} });
const forSub = (subId, body = {}, query = {}) => ({ ...request(body, query), params: { subId } });

const create = (service, body) => {
    const res = fakeResponse();
    return service.createSubscription(request({ artifactId: 'orders-api', subscriptionPlanId: 'Gold', ...body }), res)
        .then(() => res);
};
const update = async (service, subId, body) => {
    const res = fakeResponse();
    await service.updateSubscription(forSub(subId, body), res);
    return res;
};

test('parseSubscriptionName accepts an absent or null value and trims a string', () => {
    const { service } = loadService();
    assert.deepStrictEqual(service.parseSubscriptionName(undefined), { value: null });
    assert.deepStrictEqual(service.parseSubscriptionName(null), { value: null });
    assert.deepStrictEqual(service.parseSubscriptionName('  Gold 2  '), { value: 'Gold 2' });
    assert.deepStrictEqual(service.parseSubscriptionName('x'.repeat(255)), { value: 'x'.repeat(255) });
});

test('parseSubscriptionName rejects blank, non-string and over-long values', () => {
    const { service } = loadService();
    for (const bad of ['', '   ', 42, true, {}, ['Gold']]) {
        assert.ok(service.parseSubscriptionName(bad).error, `expected an error for ${JSON.stringify(bad)}`);
    }
    assert.match(service.parseSubscriptionName('x'.repeat(256)).error, /at most 255/);
});

test('the same plan twice without a name creates two subscriptions, each with its own token', async () => {
    const { service, calls } = loadService();
    const first = await create(service, {});
    const second = await create(service, {});

    assert.strictEqual(first.statusCode, 201);
    assert.strictEqual(second.statusCode, 201);
    assert.notStrictEqual(first.body.subscriptionId, second.body.subscriptionId);
    assert.notStrictEqual(first.body.subscriptionToken, second.body.subscriptionToken);
    assert.strictEqual(first.body.name, null);
    assert.strictEqual(first.body.subscriptionPlanId, 'Gold', 'the plan ID, as subscriptionPlanId is sent on create');
    assert.strictEqual(first.body.subscriptionPlanName, 'Gold Tier');
    assert.deepStrictEqual(calls.create.map((c) => c.opts), [{ name: null }, { name: null }]);
    assert.deepStrictEqual(calls.published.map((p) => [p.eventType, p.payload.subscription_id, p.payload.name]),
        [['subscription.created', 'sub-1', null], ['subscription.created', 'sub-2', null]]);
});

test('subscriptions on the same plan may share a name, and the name travels with the event', async () => {
    const { service, calls } = loadService();
    const first = await create(service, { name: ' Mobile ' });
    const second = await create(service, { name: 'Mobile' });

    assert.strictEqual(first.statusCode, 201);
    assert.strictEqual(second.statusCode, 201);
    assert.strictEqual(first.body.name, 'Mobile');
    assert.strictEqual(second.body.name, 'Mobile');
    assert.deepStrictEqual(calls.create.map((c) => c.opts.name), ['Mobile', 'Mobile']);
    assert.deepStrictEqual(calls.published.map((p) => p.payload.name), ['Mobile', 'Mobile']);
});

test('a duplicate key on create is an error, not an existing subscription', async () => {
    const err = Object.assign(new Error('UNIQUE constraint failed: subscriptions.token'), { duplicate: true });
    const { service, calls } = loadService({ createError: err });
    const res = await create(service, {});
    assert.strictEqual(res.statusCode, 409);
    assert.strictEqual(res.body.code, 'CONFLICT');
    assert.strictEqual(calls.published.length, 0);
});

test('createSubscription rejects an invalid name before creating anything', async () => {
    const { service, calls } = loadService();
    const res = await create(service, { name: '   ' });
    assert.strictEqual(res.statusCode, 400);
    assert.strictEqual(calls.create.length, 0);
    assert.strictEqual(calls.published.length, 0);
});

test('renaming changes only the name, publishes subscription.updated with the status unchanged, and is audited', async () => {
    const { service, calls } = loadService();
    await create(service, { name: 'Gold' });
    calls.published.length = 0;
    calls.audit.length = 0;

    const res = await update(service, 'sub-1', { name: ' Team A ' });

    assert.strictEqual(res.statusCode, 200);
    assert.strictEqual(res.body.name, 'Team A');
    assert.strictEqual(res.body.status, 'ACTIVE');
    assert.deepStrictEqual(calls.updateName, [{ subId: 'sub-1', name: 'Team A' }]);
    assert.strictEqual(calls.updateStatus.length, 0);
    assert.deepStrictEqual(calls.published.map((p) => [p.eventType, p.payload.subscription_id, p.payload.status, p.payload.name]),
        [['subscription.updated', 'sub-1', 'ACTIVE', 'Team A']]);
    assert.deepStrictEqual(calls.audit.map((a) => a.action), ['SUBSCRIPTION_RENAMED']);
});

test('a null name clears it', async () => {
    const { service } = loadService();
    await create(service, { name: 'Gold' });
    const res = await update(service, 'sub-1', { name: null });
    assert.strictEqual(res.statusCode, 200);
    assert.strictEqual(res.body.name, null);
});

test('a status-only update works as before and its event carries the name', async () => {
    const { service, calls } = loadService();
    await create(service, { name: 'Gold' });
    const res = await update(service, 'sub-1', { status: 'INACTIVE' });

    assert.strictEqual(res.statusCode, 200);
    assert.strictEqual(calls.updateName.length, 0);
    const updated = calls.published.find((p) => p.eventType === 'subscription.updated');
    assert.strictEqual(updated.payload.status, 'INACTIVE');
    assert.strictEqual(updated.payload.name, 'Gold');
});

test('status and name together update both, and the event carries the new name', async () => {
    const { service, calls } = loadService();
    await create(service, {});
    await update(service, 'sub-1', { status: 'INACTIVE', name: 'Paused' });
    const updated = calls.published.find((p) => p.eventType === 'subscription.updated');
    assert.strictEqual(updated.payload.name, 'Paused');
    assert.strictEqual(updated.payload.status, 'INACTIVE');
});

test('a rename\'s event carries the status another request set after the handler read the subscription', async () => {
    const { service, calls, state } = loadService();
    await create(service, { name: 'Gold' });
    state.beforeWrite = (row) => { row.status = 'INACTIVE'; };
    const res = await update(service, 'sub-1', { name: 'Renamed' });

    assert.strictEqual(res.statusCode, 200);
    const updated = calls.published.find((p) => p.eventType === 'subscription.updated');
    assert.deepStrictEqual([updated.payload.status, updated.payload.name], ['INACTIVE', 'Renamed']);
});

test('a status change\'s event carries the name another request set after the handler read the subscription', async () => {
    const { service, calls, state } = loadService();
    await create(service, { name: 'Gold' });
    state.beforeWrite = (row) => { row.display_name = 'Renamed meanwhile'; };
    const res = await update(service, 'sub-1', { status: 'INACTIVE' });

    assert.strictEqual(res.statusCode, 200);
    const updated = calls.published.find((p) => p.eventType === 'subscription.updated');
    assert.deepStrictEqual([updated.payload.status, updated.payload.name], ['INACTIVE', 'Renamed meanwhile']);
});

test('a plan change\'s event carries the status and name the subscription has when it moves', async () => {
    const { service, calls, state } = loadService();
    await create(service, { name: 'Gold' });
    state.beforeWrite = (row) => { row.status = 'INACTIVE'; row.display_name = 'Renamed meanwhile'; };
    const res = fakeResponse();
    await service.changePlan(forSub('sub-1', { artifactId: 'orders-api', planId: 'Gold' }), res);

    assert.strictEqual(res.statusCode, 200, JSON.stringify(res.body));
    const changed = calls.published.find((p) => p.eventType === 'subscription.plan_changed');
    assert.deepStrictEqual([changed.payload.status, changed.payload.name], ['INACTIVE', 'Renamed meanwhile']);
});

test('an update with neither status nor name is a 400', async () => {
    const { service } = loadService();
    await create(service, {});
    const res = await update(service, 'sub-1', {});
    assert.strictEqual(res.statusCode, 400);
});

test('an invalid name on update is a 400 and changes nothing', async () => {
    const { service, calls } = loadService();
    await create(service, { name: 'Gold' });
    const res = await update(service, 'sub-1', { name: '' });
    assert.strictEqual(res.statusCode, 400);
    assert.strictEqual(calls.updateName.length, 0);
});

test('renaming another user\'s subscription is a 404 and changes nothing', async () => {
    const { service, calls, state } = loadService();
    await create(service, { name: 'Gold' });
    state.actor = 'user-uuid-2';
    const res = await update(service, 'sub-1', { name: 'Mine now' });

    assert.strictEqual(res.statusCode, 404);
    assert.strictEqual(calls.updateName.length, 0);
    state.actor = 'user-uuid-1';
    const list = fakeResponse();
    await service.listSubscriptions(request({}, {}), list);
    assert.strictEqual(list.body.list[0].name, 'Gold');
});

test('renaming one subscription of a plan leaves the others unchanged', async () => {
    const { service } = loadService();
    await create(service, { name: 'A' });
    await create(service, { name: 'B' });
    await update(service, 'sub-2', { name: 'C' });

    const res = fakeResponse();
    await service.listSubscriptions(request({}, {}), res);
    assert.deepStrictEqual(res.body.list.map((s) => [s.subscriptionId, s.name]), [['sub-1', 'A'], ['sub-2', 'C']]);
});

test('a paid subscription can be renamed but not suspended', async () => {
    const { service, calls } = loadService({ paidSubscriptions: ['sub-1'] });
    await create(service, {});

    const rename = await update(service, 'sub-1', { name: 'Production' });
    assert.strictEqual(rename.statusCode, 200);
    assert.strictEqual(rename.body.name, 'Production');

    const suspend = await update(service, 'sub-1', { status: 'INACTIVE' });
    assert.strictEqual(suspend.statusCode, 409);
    assert.strictEqual(calls.updateStatus.length, 0);
});

test('every later subscription event carries the stored name', async () => {
    const { service, calls } = loadService();
    await create(service, { name: 'Team A' });

    await service.updateSubscription(forSub('sub-1', { status: 'INACTIVE' }), fakeResponse());
    await service.changePlan(forSub('sub-1', { planId: 'Gold' }), fakeResponse());
    await service.regenerateSubscriptionToken(forSub('sub-1'), fakeResponse());
    await service.deleteSubscription(forSub('sub-1'), fakeResponse());

    assert.deepStrictEqual(calls.published.map((p) => [p.eventType, p.payload.name]), [
        ['subscription.created', 'Team A'],
        ['subscription.updated', 'Team A'],
        ['subscription.plan_changed', 'Team A'],
        ['subscription.token_regenerated', 'Team A'],
        ['subscription.deleted', 'Team A'],
    ]);
});

// A PostgreSQL or SQL Server database without subscriptions.display_name disables names.
// Subscriptions still work, including several on one plan, and a name is refused.
test('with names disabled, a named create is refused and nothing is created', async () => {
    const { service, calls } = loadService({ subscriptionNames: false });
    const res = await create(service, { name: 'Gold 2' });

    assert.strictEqual(res.statusCode, 400);
    assert.strictEqual(res.body.message, 'naming subscriptions is disabled on this API Portal');
    assert.match(res.body.errors[0].message, /database has not been updated[\s\S]*restart the API Portal/);
    assert.strictEqual(calls.create.length, 0);
    assert.strictEqual(calls.published.length, 0);
});

test('with names disabled, unnamed subscriptions are still created, two on one plan', async () => {
    const { service } = loadService({ subscriptionNames: false });
    const first = await create(service, {});
    const second = await create(service, {});
    assert.strictEqual(first.statusCode, 201);
    assert.strictEqual(second.statusCode, 201);
    assert.strictEqual(second.body.name, null);
});

test('with names disabled, a rename is refused and a status update still works', async () => {
    const { service, calls } = loadService({ subscriptionNames: false });
    await create(service, {});
    const rename = await update(service, 'sub-1', { name: 'X' });
    assert.strictEqual(rename.statusCode, 400);
    assert.strictEqual(calls.updateName.length, 0);

    const status = await update(service, 'sub-1', { status: 'INACTIVE' });
    assert.strictEqual(status.statusCode, 200);
});
