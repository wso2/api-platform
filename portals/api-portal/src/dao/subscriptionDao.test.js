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
 * subscriptionDao stores the optional display_name of a subscription. On a PostgreSQL or SQL
 * Server database without the column, subscriptions still work, without names.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const DAO_PATH = path.resolve(__dirname, './subscriptionDao.js');
const dep = (rel) => require.resolve(path.resolve(__dirname, rel));

/** Insert parameter positions: uuid, created_by, updated_by, org_uuid, portal_id, api_uuid, plan_uuid, token, display_name. */
const TOKEN_PARAM = 7;
const NAME_PARAM = 8;

/**
 * Loads the DAO against a fake driver. `dialect` is the database, `columnRows` what the
 * added-columns check returns, and `checkError` makes it fail.
 */
function loadDao({ executeError, dialect = 'sqlite', columnRows = [{ name: 'display_name' }], checkError } = {}) {
    const calls = [];
    const checks = [];
    const fakeDriver = {
        getDialect: () => dialect,
        execute: async (sql, params) => {
            calls.push({ sql, params });
            if (executeError) throw executeError;
            return { rowCount: 1 };
        },
        query: async (sql, params) => {
            calls.push({ sql, params });
            return [];
        },
        // The column check (db/schemaProbe.js) is the only queryOne the DAO makes here.
        queryOne: async (sql, params) => {
            checks.push({ sql, params });
            if (checkError) throw checkError;
            return columnRows.length ? { found: 1 } : null;
        },
        isDuplicateKeyError: (err) => Boolean(err && err.duplicate),
    };
    const fakes = {
        '../db/driver': fakeDriver,
        '../config/configLoader': { config: { security: { encryptionKey: 'k' } } },
        '../utils/cryptoUtil': { createCryptoUtil: () => ({ encrypt: (v) => `enc:${v}`, decrypt: (v) => v }) },
        '../config/logger': { warn: () => {}, error: () => {}, info: () => {} },
        '../utils/orgContext': { getPortalId: () => 'portal-1' },
    };
    delete require.cache[DAO_PATH];
    for (const [rel, exports] of Object.entries(fakes)) {
        const file = dep(rel);
        require.cache[file] = { id: file, filename: file, loaded: true, exports };
    }
    try {
        return { dao: require(DAO_PATH), calls, checks };
    } finally {
        Object.keys(fakes).forEach((rel) => delete require.cache[dep(rel)]);
        delete require.cache[DAO_PATH];
    }
}

test('create writes display_name, and null when there is none', async () => {
    const { dao, calls } = loadDao();
    const named = await dao.create('org-1', 'api-1', 'plan-1', 'alice', null, { name: 'Gold 2' });
    const unnamed = await dao.create('org-1', 'api-1', 'plan-1', 'alice', null);

    assert.match(calls[0].sql, /\btoken, display_name, status\b/);
    assert.strictEqual(calls[0].params[4], 'portal-1');
    assert.strictEqual(calls[0].params[NAME_PARAM], 'Gold 2');
    assert.strictEqual(calls[1].params[NAME_PARAM], null);
    assert.strictEqual(named.display_name, 'Gold 2');
    assert.strictEqual(unnamed.display_name, null);
});

test('create with a supplied token also writes display_name', async () => {
    const { dao, calls } = loadDao();
    const sub = await dao.create('org-1', 'api-1', null, 'alice', null, { subToken: 'given', name: 'Team A' });
    assert.strictEqual(calls[0].params[TOKEN_PARAM], 'enc:given');
    assert.strictEqual(calls[0].params[NAME_PARAM], 'Team A');
    assert.strictEqual(sub.token, 'given');
    assert.strictEqual(sub.display_name, 'Team A');
});

test('create retries a token collision, then gives up', async () => {
    const err = Object.assign(new Error('UNIQUE constraint failed: subscriptions.token'), { duplicate: true });
    const { dao, calls } = loadDao({ executeError: err });
    await assert.rejects(dao.create('org-1', 'api-1', 'plan-1', 'alice', null), err);
    assert.strictEqual(calls.length, 3);
});

test('create does not retry an error that is not a duplicate key', async () => {
    const err = new Error('connection lost');
    const { dao, calls } = loadDao({ executeError: err });
    await assert.rejects(dao.create('org-1', 'api-1', 'plan-1', 'alice', null), err);
    assert.strictEqual(calls.length, 1);
});

test('list returns subscriptions oldest first', async () => {
    const { dao, calls } = loadDao();
    await dao.list('org-1', { apiId: 'api-1', createdBy: 'alice' });
    assert.match(calls[0].sql, /ORDER BY created_at ASC, uuid ASC/);
    assert.deepStrictEqual(calls[0].params, ['org-1', 'portal-1', 'api-1', 'alice']);
});

test('SQLite always has the column, so no check runs', async () => {
    const { dao, checks } = loadDao({ dialect: 'sqlite', columnRows: [] });
    await dao.checkSubscriptionColumns();
    assert.strictEqual(checks.length, 0);
    assert.strictEqual(dao.supportsSubscriptionNames(), true);
});

test('updateName sets the name of the caller\'s own subscription', async () => {
    const { dao, calls } = loadDao();
    assert.strictEqual(await dao.updateName('org-1', 'sub-1', 'Team A', 'alice', null), true);
    assert.match(calls[0].sql,
        /SET display_name = \?, updated_by = \?, updated_at = \?\s+WHERE uuid = \? AND org_uuid = \? AND portal_id = \? AND created_by = \?/);
    assert.strictEqual(calls[0].params[0], 'Team A');
    assert.strictEqual(calls[0].params[1], 'alice');
    assert.deepStrictEqual(calls[0].params.slice(3), ['sub-1', 'org-1', 'portal-1', 'alice']);

    await dao.updateName('org-1', 'sub-1', null, 'alice', null);
    assert.strictEqual(calls[1].params[0], null);
});

test('updateName with a null owner (an admin) renames any subscription in the organization, as the admin', async () => {
    const { dao, calls } = loadDao();
    assert.strictEqual(await dao.updateName('org-1', 'sub-1', 'Team A', 'admin-1', null, null), true);
    assert.match(calls[0].sql,
        /SET display_name = \?, updated_by = \?, updated_at = \? WHERE uuid = \? AND org_uuid = \? AND portal_id = \?$/);
    assert.strictEqual(calls[0].params[1], 'admin-1');
    assert.deepStrictEqual(calls[0].params.slice(3), ['sub-1', 'org-1', 'portal-1']);
});

test('updateName without a caller changes nothing', async () => {
    const { dao, calls } = loadDao();
    for (const caller of [undefined, null, '']) {
        assert.strictEqual(await dao.updateName('org-1', 'sub-1', 'Team A', caller, null), false);
        assert.strictEqual(await dao.updateName('org-1', 'sub-1', 'Team A', caller, null, null), false);
    }
    assert.strictEqual(calls.length, 0);
});

const CATALOGS = [
    ['postgres', /information_schema\.columns[\s\S]*current_schema\(\)/, [{ found: 1 }]],
    ['mssql', /sys\.columns[\s\S]*OBJECT_ID\(\?\)/, [{ found: 1 }]],
];

for (const [dialect, catalog, presentRows] of CATALOGS) {
    test(`${dialect}: names stay on when the column exists`, async () => {
        const { dao, checks } = loadDao({ dialect, columnRows: presentRows });
        await dao.checkSubscriptionColumns();
        assert.match(checks[0].sql, catalog);
        assert.deepStrictEqual(checks[0].params, ['subscriptions', 'display_name']);
        assert.strictEqual(checks.length, 1);
        assert.strictEqual(dao.supportsSubscriptionNames(), true);
    });

    test(`${dialect}: without the column, subscriptions are created without names and a name is refused`, async () => {
        const { dao, calls } = loadDao({ dialect, columnRows: [] });
        await dao.checkSubscriptionColumns();
        assert.strictEqual(dao.supportsSubscriptionNames(), false);

        const generated = await dao.create('org-1', 'api-1', 'plan-1', 'alice', null);
        const supplied = await dao.create('org-1', 'api-1', null, 'alice', null, { subToken: 'given' });
        assert.strictEqual(calls.length, 2);
        for (const call of calls) {
            assert.doesNotMatch(call.sql, /display_name/);
            assert.strictEqual(call.params.length, 11);
        }
        assert.strictEqual(generated.display_name, null);
        assert.strictEqual(supplied.token, 'given');

        // A name cannot be stored, so it is refused rather than dropped.
        await assert.rejects(dao.create('org-1', 'api-1', 'plan-1', 'alice', null, { name: 'Gold 2' }),
            dao.SubscriptionNameUnsupportedError);
        await assert.rejects(dao.updateName('org-1', 'sub-1', 'X', 'alice', null), dao.SubscriptionNameUnsupportedError);
        assert.strictEqual(calls.length, 2);
    });

    test(`${dialect}: a failed column check fails startup`, async () => {
        const { dao } = loadDao({ dialect, checkError: new Error('boom') });
        await assert.rejects(dao.checkSubscriptionColumns(), /failed to read the subscriptions table columns: boom/);
    });
}
