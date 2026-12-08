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
 * A generated API key can only be bound to a subscription the caller holds for the
 * same API. Another user's subscription, a subscription to a different API, and an
 * unknown id all get the same 404, and nothing is written or published.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const stub = (file, exports) => {
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
const local = (relative) => path.resolve(__dirname, relative);

const ACTOR = 'alice';
const API_ID = 'api-1';

// uuid -> subscription row as subDao.getById returns it
const SUBSCRIPTIONS = {
    'sub-own': { uuid: 'sub-own', created_by: ACTOR, api_uuid: API_ID, subscription_plan: { ref_id: 'gold-ref', display_name: 'Gold' } },
    'sub-foreign': { uuid: 'sub-foreign', created_by: 'bob', api_uuid: API_ID, subscription_plan: { ref_id: 'gold-ref', display_name: 'Gold' } },
    'sub-other-api': { uuid: 'sub-other-api', created_by: ACTOR, api_uuid: 'api-2', subscription_plan: { ref_id: 'gold-ref', display_name: 'Gold' } },
};

let created;     // apiKeyDao.create inputs
let published;   // [eventType, payload] pairs

stub(local('../config/logger.js'), { warn: () => {}, error: () => {}, info: () => {}, debug: () => {} });
stub(local('../db/driver.js'), {
    withTransaction: async (fn) => fn({}),
    isDuplicateKeyError: () => false,
});
stub(local('../dao/apiKeyDao.js'), {
    getIdByHandle: async () => null,
    create: async (data) => { created.push(data); return { uuid: 'key-uuid-1' }; },
});
stub(local('../dao/apiDao.js'), {
    get: async (_orgId, apiId) => (apiId === API_ID
        ? [{ uuid: API_ID, name: 'Weather', version: 'v1', ref_id: 'weather-ref', type: 'REST' }]
        : []),
});
stub(local('../dao/applicationDao.js'), { get: async () => null });
stub(local('../dao/userIdpReferenceDao.js'), { buildSingleAuditFields: async () => ({}) });
stub(local('./webhooks/eventPublisher.js'), {
    publish: async (eventType, payload) => { published.push([eventType, payload]); },
});
stub(local('../dao/subscriptionDao.js'), {
    getById: async (_orgId, subId) => SUBSCRIPTIONS[subId] || null,
});

const { generate } = require('./apiKeyService');

function generateFor(subscriptionId) {
    created = [];
    published = [];
    return generate({ orgId: 'org-1', apiId: API_ID, subscriptionId, handle: 'my-key', actor: ACTOR });
}

const notFound = (err) => {
    assert.equal(err.status, 404);
    assert.equal(err.message, 'Subscription not found');
    return true;
};

test('a key is bound to the caller\'s own subscription for the same API', async () => {
    const result = await generateFor('sub-own');

    assert.equal(result.id, 'my-key');
    assert.equal(created.length, 1);
    assert.equal(created[0].subscriptionId, 'sub-own');
    const [eventType, payload] = published[0];
    assert.equal(eventType, 'apikey.generated');
    assert.deepEqual(payload.subscription, { ref_id: 'sub-own', plan_ref_id: 'gold-ref', plan_name: 'Gold' });
});

test('another user\'s subscription is refused', async () => {
    await assert.rejects(generateFor('sub-foreign'), notFound);
    assert.deepEqual(created, []);
    assert.deepEqual(published, []);
});

test('the caller\'s subscription to another API is refused', async () => {
    await assert.rejects(generateFor('sub-other-api'), notFound);
    assert.deepEqual(created, []);
    assert.deepEqual(published, []);
});

test('an unknown subscription is refused with a 404, not left to the foreign key', async () => {
    await assert.rejects(generateFor('sub-missing'), notFound);
    assert.deepEqual(created, []);
    assert.deepEqual(published, []);
});

test('a key without a subscription is unaffected', async () => {
    await generateFor(undefined);

    assert.equal(created.length, 1);
    assert.equal(created[0].subscriptionId, undefined);
    assert.equal('subscription' in published[0][1], false);
});
