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
 * Deprecating a plan in the DAO: the row is kept and only deprecated_at is set, once; a database
 * without the column refuses with 503 and reads every plan as current; lists put deprecated plans
 * after the current ones.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const PATHS = {
    driver: path.resolve(__dirname, '../db/driver.js'),
    orgContext: path.resolve(__dirname, '../utils/orgContext.js'),
    logger: path.resolve(__dirname, '../config/logger.js'),
    dao: path.resolve(__dirname, './subscriptionPlanDao.js'),
};

/**
 * The DAO over a stub database. `column` says whether subscription_plans has deprecated_at;
 * `rowCount` is what the UPDATE answers; `plans` are the rows a list reads.
 */
function loadDao({ dialect = 'sqlite', column = true, rowCount = 1, plans = [] } = {}) {
    const statements = [];
    const columnChecks = [];
    const stubs = {
        driver: {
            execute: async (sql, params) => { statements.push({ sql, params }); return { rowCount }; },
            queryOne: async (sql, params) => {
                if (/pragma_table_info|information_schema\.columns|sys\.columns/.test(sql)) {
                    columnChecks.push({ sql, params });
                    return column ? { found: 1 } : null;
                }
                // The plan tables exist.
                return /sqlite_master|information_schema\.tables|sys\.tables/.test(sql) ? { found: 1 } : null;
            },
            query: async (sql) => (/FROM subscription_plans WHERE org_uuid/.test(sql) ? plans.map((p) => ({ ...p })) : []),
            getDialect: () => dialect,
            binaryParam: (value) => value,
        },
        orgContext: { getPortalId: () => 'portal-a' },
        logger: { warn() {}, info() {}, error() {}, debug() {} },
    };
    for (const [k, exports] of Object.entries(stubs)) {
        require.cache[PATHS[k]] = { id: PATHS[k], filename: PATHS[k], loaded: true, exports };
    }
    delete require.cache[PATHS.dao];
    try {
        return { dao: require(PATHS.dao), statements, columnChecks };
    } finally {
        for (const p of Object.values(PATHS)) delete require.cache[p];
    }
}

test('deprecate sets deprecated_at on a current plan only, and keeps the row', async () => {
    const { dao, statements } = loadDao();

    assert.strictEqual(await dao.deprecate('org-1', 'plan-1', 'admin'), 1);

    assert.strictEqual(statements.length, 1);
    const [{ sql, params }] = statements;
    assert.match(sql, /^UPDATE subscription_plans SET deprecated_at = \?, updated_by = \?, updated_at = \?/);
    assert.match(sql, /AND deprecated_at IS NULL/);
    assert.ok(params[0] instanceof Date);
    assert.deepStrictEqual(params.slice(1), ['admin', params[2], 'plan-1', 'org-1', 'portal-a']);
    assert.ok(!statements.some((s) => /DELETE/.test(s.sql)), 'nothing is deleted');
});

test('deprecating a deprecated plan changes no row and resolves to 0', async () => {
    const { dao } = loadDao({ rowCount: 0 });
    assert.strictEqual(await dao.deprecate('org-1', 'plan-1', 'admin'), 0);
});

test('without deprecated_at deprecate is refused with 503 and writes nothing', async () => {
    const { dao, statements } = loadDao({ column: false });
    await assert.rejects(dao.deprecate('org-1', 'plan-1', 'admin'), (error) => {
        assert.strictEqual(error.statusCode, 503);
        assert.match(error.description, /apply this release's database migration steps/);
        return true;
    });
    assert.strictEqual(statements.length, 0);
});

test('the column is looked up per dialect, and only until it is found', async () => {
    for (const [dialect, pattern] of [
        ['postgres', /information_schema\.columns/],
        ['mssql', /sys\.columns WHERE object_id = OBJECT_ID\(\?\)/],
        ['sqlite', /pragma_table_info\(\?\)/],
    ]) {
        const { dao, columnChecks } = loadDao({ dialect });
        await dao.deprecate('org-1', 'plan-1', 'admin');
        await dao.deprecate('org-1', 'plan-2', 'admin');
        assert.strictEqual(columnChecks.length, 1, dialect);
        assert.match(columnChecks[0].sql, pattern, dialect);
        assert.deepStrictEqual(columnChecks[0].params, ['subscription_plans', 'deprecated_at'], dialect);
    }
});

test('isDeprecated is true only for a row with deprecated_at', () => {
    const { dao } = loadDao();
    assert.strictEqual(dao.isDeprecated({ deprecated_at: '2026-12-01T00:00:00.000Z' }), true);
    assert.strictEqual(dao.isDeprecated({ deprecated_at: null }), false);
    // A database not upgraded yet has no column: the plan is current.
    assert.strictEqual(dao.isDeprecated({ handle: 'gold' }), false);
    assert.strictEqual(dao.isDeprecated(null), false);
});

test('list puts deprecated plans after the current ones, each kept in handle order', async () => {
    const { dao } = loadDao({ plans: [
        { uuid: 'a', handle: 'alpha', deprecated_at: '2026-11-01T00:00:00.000Z' },
        { uuid: 'b', handle: 'beta', deprecated_at: null },
        { uuid: 'c', handle: 'gamma', deprecated_at: '2026-10-01T00:00:00.000Z' },
        { uuid: 'd', handle: 'delta' },
    ] });
    const listed = await dao.list('org-1');
    assert.deepStrictEqual(listed.map((p) => p.handle), ['beta', 'delta', 'alpha', 'gamma']);
});
