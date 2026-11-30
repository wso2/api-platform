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
 * resolveApiSubscriptionPlans: the API payload's `subscriptionPlans` entries are plan
 * IDs; unknown ones must fail with a 400-class ValidationError that names all of them.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const { ValidationError, NotFoundError } = require('../utils/errors/customErrors');

const PLAN_DAO = path.resolve(__dirname, '../dao/subscriptionPlanDao.js');
const MODULE = path.resolve(__dirname, './apiSubscriptionPlans.js');

function load(existing) {
    const lookups = [];
    const exports = {
        getByName: async (orgId, planId, t) => {
            lookups.push({ orgId, planId, t });
            return existing[planId] ? { uuid: existing[planId] } : null;
        },
    };
    require.cache[PLAN_DAO] = { id: PLAN_DAO, filename: PLAN_DAO, loaded: true, exports };
    delete require.cache[MODULE];
    return { resolve: require(MODULE).resolveApiSubscriptionPlans, lookups };
}

const EXISTING = { Gold: 'uuid-gold', Silver: 'uuid-silver', '3c20232b-d6bd-417d-8c75-f514d068624a': 'uuid-small' };

test('all plans exist: returns one mapping per plan, using the given transaction', async () => {
    const { resolve, lookups } = load(EXISTING);
    const tx = { tx: true };
    const out = await resolve('org-1', 'api-1', [{ id: 'Gold' }, { id: 'Silver' }], tx);
    assert.deepEqual(out, [
        { apiId: 'api-1', planId: 'uuid-gold' },
        { apiId: 'api-1', planId: 'uuid-silver' },
    ]);
    assert.ok(lookups.every((l) => l.t === tx && l.orgId === 'org-1'));
});

test('empty array: no mappings, no lookups', async () => {
    const { resolve, lookups } = load(EXISTING);
    assert.deepEqual(await resolve('org-1', 'api-1', [], null), []);
    assert.equal(lookups.length, 0);
});

test('one unknown plan: ValidationError (not NotFoundError) naming it and the ids-not-names hint', async () => {
    const { resolve } = load(EXISTING);
    await assert.rejects(
        () => resolve('org-1', 'api-1', [{ id: 'small' }], null),
        (err) => {
            assert.ok(err instanceof ValidationError);
            assert.ok(!(err instanceof NotFoundError));
            assert.match(err.message, /Subscription plans not found: small\./);
            assert.match(err.message, /plan IDs \(not display names\)/);
            assert.match(err.message, /GET \/subscription-plans/);
            return true;
        }
    );
});

test('several unknown plans among valid ones: all unknown ids listed, valid ones are not', async () => {
    const { resolve } = load(EXISTING);
    await assert.rejects(
        () => resolve('org-1', 'api-1', [{ id: 'Gold' }, { id: 'small' }, { id: 'medium' }, { id: 'large' }], null),
        (err) => {
            assert.ok(err instanceof ValidationError);
            assert.match(err.message, /not found: small, medium, large\./);
            assert.doesNotMatch(err.message, /Gold/);
            return true;
        }
    );
});

test('a typo among valid entries is identified', async () => {
    const { resolve } = load(EXISTING);
    await assert.rejects(
        () => resolve('org-1', 'api-1', [{ id: '3c20232b-d6bd-417d-8c75-f514d068624a' }, { id: 'mediumm' }], null),
        (err) => /not found: mediumm\./.test(err.message)
    );
});

test('duplicate ids are looked up once and reported once', async () => {
    const { resolve, lookups } = load(EXISTING);
    await assert.rejects(
        () => resolve('org-1', 'api-1', [{ id: 'x' }, { id: 'x' }], null),
        (err) => /not found: x\./.test(err.message)
    );
    assert.equal(lookups.length, 1);
    const ok = await resolve('org-1', 'api-1', [{ id: 'Gold' }, { id: 'Gold' }], null);
    assert.equal(ok.length, 1);
});

test('non-array subscriptionPlans is rejected as invalid payload', async () => {
    const { resolve } = load(EXISTING);
    for (const bad of ['Gold', { id: 'Gold' }, 5]) {
        await assert.rejects(() => resolve('org-1', 'api-1', bad, null), ValidationError);
    }
});

test('a bare string entry (YAML-style list sent as JSON) gets an actionable message', async () => {
    const { resolve } = load(EXISTING);
    await assert.rejects(
        () => resolve('org-1', 'api-1', ['Gold'], null),
        (err) => err instanceof ValidationError && /object with a non-empty plan id/.test(err.message) && err.message.includes('{"id": "gold"}')
    );
});

test('entries without a usable id are rejected before any lookup', async () => {
    const { resolve, lookups } = load(EXISTING);
    for (const bad of [{}, { id: '' }, { id: '   ' }, { id: 42 }, null, 'Gold']) {
        await assert.rejects(() => resolve('org-1', 'api-1', [bad], null), ValidationError);
    }
    assert.equal(lookups.length, 0);
});

test('control characters in an unknown id are not echoed raw, so an id cannot forge a log line', async () => {
    const { resolve } = load(EXISTING);
    for (const bad of ['x\n[AUDIT] forged', 'x\r\nforged', 'a\u0000b', 'a\u2028b', 'a\u001b[31mb']) {
        await assert.rejects(resolve('org-1', 'api-1', [{ id: bad }]), (err) => {
            assert.ok(err instanceof ValidationError);
            assert.doesNotMatch(err.message, /[\p{Cc}\u2028\u2029]/u, JSON.stringify(err.message));
            assert.match(err.message, /^Subscription plans not found: /);
            return true;
        });
    }
});

test('an ordinary unknown id, including non-ASCII, is shown unchanged', async () => {
    const { resolve } = load(EXISTING);
    await assert.rejects(resolve('org-1', 'api-1', [{ id: 'планы-1' }, { id: "x' OR '1'='1" }]), (err) => {
        assert.match(err.message, /Subscription plans not found: планы-1, x' OR '1'='1\./);
        return true;
    });
});
