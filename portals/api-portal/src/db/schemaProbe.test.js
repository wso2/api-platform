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
 * The schema probe: against a real SQLite database, and the catalog query each other dialect gets.
 */

const test = require('node:test');
const assert = require('node:assert');
const { DatabaseSync } = require('node:sqlite');

const { tableExists, columnExists } = require('./schemaProbe');

function sqlite() {
    const raw = new DatabaseSync(':memory:');
    raw.exec('CREATE TABLE subscription_plans (uuid TEXT, deprecated_at DATETIME)');
    return { queryOne: async (sql, params) => raw.prepare(sql).get(...params) };
}

function recorder() {
    const calls = [];
    return { calls, queryOne: async (sql, params) => { calls.push({ sql, params }); return undefined; } };
}

test('tableExists finds a table and not a missing one (SQLite)', async () => {
    const exec = sqlite();
    assert.strictEqual(await tableExists(exec, 'subscription_plans', 'sqlite'), true);
    assert.strictEqual(await tableExists(exec, 'subscription_plan_conditions', 'sqlite'), false);
});

test('columnExists finds a column and not a missing one (SQLite)', async () => {
    const exec = sqlite();
    assert.strictEqual(await columnExists(exec, 'subscription_plans', 'deprecated_at', 'sqlite'), true);
    assert.strictEqual(await columnExists(exec, 'subscription_plans', 'origin', 'sqlite'), false);
    assert.strictEqual(await columnExists(exec, 'missing_table', 'deprecated_at', 'sqlite'), false);
});

test('PostgreSQL and SQL Server read their own catalogs, with the names as parameters', async () => {
    const pg = recorder();
    assert.strictEqual(await columnExists(pg, 'subscription_plans', 'deprecated_at', 'postgres'), false);
    assert.match(pg.calls[0].sql, /information_schema\.columns .*current_schema\(\)/);
    assert.deepStrictEqual(pg.calls[0].params, ['subscription_plans', 'deprecated_at']);

    const ms = recorder();
    await tableExists(ms, 'subscription_plan_conditions', 'mssql');
    assert.match(ms.calls[0].sql, /sys\.tables/);
    assert.deepStrictEqual(ms.calls[0].params, ['subscription_plan_conditions']);
});

test('an unknown dialect is an error, not a silent false', async () => {
    await assert.rejects(tableExists(recorder(), 't', 'oracle'), /Unsupported database dialect: oracle/);
});
