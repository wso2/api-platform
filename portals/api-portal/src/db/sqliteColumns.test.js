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
 * The columns SQLite adds at startup to tables from an earlier release, against a real database:
 * a table without the column gets it, keeping its rows; one that has it is left as it is; and the
 * shipped schema already has every column, so a new database needs none added.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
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

// The subscriptions table as portals before subscription names created it.
const OLD_SUBSCRIPTIONS_TABLE = `CREATE TABLE subscriptions (
    uuid VARCHAR(40) NOT NULL,
    created_by VARCHAR(255) NOT NULL,
    api_uuid VARCHAR(40) NOT NULL,
    plan_uuid VARCHAR(40),
    org_uuid VARCHAR(40) NOT NULL,
    portal_id VARCHAR(255) NOT NULL DEFAULT 'portal_id',
    token VARCHAR(512),
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(255) NOT NULL,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (portal_id, uuid),
    UNIQUE(token)
)`;

test('subscriptions.display_name is added to a table from an earlier release, keeping its rows', async () => {
    const database = new DatabaseSync(':memory:');
    database.exec(OLD_SUBSCRIPTIONS_TABLE);
    database.exec(`INSERT INTO subscriptions (uuid, created_by, api_uuid, org_uuid, token, updated_by)
                   VALUES ('s1', 'alice', 'api-1', 'org-1', 'tok-1', 'alice')`);

    assert.deepStrictEqual(await ensureColumns(driverFor(database)), ['subscriptions.display_name']);
    assert.deepStrictEqual(database.prepare('SELECT uuid, token, display_name FROM subscriptions').all()
        .map((r) => ({ ...r })), [{ uuid: 's1', token: 'tok-1', display_name: null }]);
});

test('a table that does not exist yet is skipped', async () => {
    const database = new DatabaseSync(':memory:');
    assert.deepStrictEqual(await ensureColumns(driverFor(database)), []);
    assert.deepStrictEqual(columnsOf(database, 'subscriptions'), []);
});

test('a column another process added after the check is accepted', async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'portal-sqlite-'));
    const file = path.join(dir, 'portal.db');
    const mine = new DatabaseSync(file);
    const other = new DatabaseSync(file);
    try {
        mine.exec(OLD_SUBSCRIPTIONS_TABLE);
        const driver = driverFor(mine);
        const execute = driver.execute;
        let raced = false;
        // The other process adds the column between this one's check and its ALTER TABLE.
        driver.execute = async (sql, params) => {
            if (!raced) {
                raced = true;
                other.exec('ALTER TABLE subscriptions ADD COLUMN display_name VARCHAR(255)');
            }
            return execute(sql, params);
        };
        assert.deepStrictEqual(await ensureColumns(driver, [
            { table: 'subscriptions', column: 'display_name', definition: 'VARCHAR(255)' },
        ]), []);
        assert.strictEqual(raced, true);
        assert.strictEqual(columnsOf(mine, 'subscriptions').filter((n) => n === 'display_name').length, 1);
    } finally {
        mine.close();
        other.close();
        fs.rmSync(dir, { recursive: true, force: true });
    }
});

test('a failed ALTER TABLE is thrown when the column is still missing', async () => {
    const database = new DatabaseSync(':memory:');
    database.exec(OLD_SUBSCRIPTIONS_TABLE);
    const driver = driverFor(database);
    driver.execute = async () => { throw new Error('database is locked'); };
    await assert.rejects(ensureColumns(driver, [
        { table: 'subscriptions', column: 'display_name', definition: 'VARCHAR(255)' },
    ]), /database is locked/);
    assert.ok(!columnsOf(database, 'subscriptions').includes('display_name'));
});
