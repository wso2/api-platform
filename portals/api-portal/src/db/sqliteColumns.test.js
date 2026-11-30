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
 * The columns SQLite adds at startup to tables from an earlier release, against a real database:
 * a table without the column gets it, keeping its rows; one that has it is left as it is; and the
 * shipped schema already has every column, so a new database needs none added.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const { DatabaseSync } = require('node:sqlite');
const { ADDED_COLUMNS, ensureColumns } = require('./sqliteColumns');

const SCHEMA = path.join(__dirname, '..', '..', 'database', 'schema.sqlite.sql');

/** The driver's queryOne/execute over an in-memory database. */
function driverFor(database) {
    return {
        queryOne: async (sql, params = []) => database.prepare(sql).get(...params) || null,
        execute: async (sql, params = []) => ({ rowCount: database.prepare(sql).run(...params).changes }),
    };
}

const columnsOf = (database, table) => database.prepare(`SELECT name FROM pragma_table_info('${table}')`).all().map((c) => c.name);

test('subscription_plans.deprecated_at is added to a table from an earlier release, keeping its rows', async () => {
    const database = new DatabaseSync(':memory:');
    database.exec('CREATE TABLE subscription_plans (uuid VARCHAR(40) NOT NULL, handle VARCHAR(255) NOT NULL)');
    database.exec("INSERT INTO subscription_plans (uuid, handle) VALUES ('p1', 'gold')");

    assert.deepStrictEqual(await ensureColumns(driverFor(database)), ['subscription_plans.deprecated_at']);
    assert.ok(columnsOf(database, 'subscription_plans').includes('deprecated_at'));
    assert.deepStrictEqual(database.prepare('SELECT handle, deprecated_at FROM subscription_plans').all()
        .map((r) => ({ ...r })), [{ handle: 'gold', deprecated_at: null }]);

    // Run again, as at every startup: nothing more to add.
    assert.deepStrictEqual(await ensureColumns(driverFor(database)), []);
});

test('the shipped schema already has every added column', async () => {
    const database = new DatabaseSync(':memory:');
    database.exec(fs.readFileSync(SCHEMA, 'utf8'));
    for (const { table, column } of ADDED_COLUMNS) {
        assert.ok(columnsOf(database, table).includes(column), `${table}.${column}`);
    }
    assert.deepStrictEqual(await ensureColumns(driverFor(database)), []);
});
