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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { createSqliteAdapter } = require('./adapters/sqliteAdapter');
const { ADDED_COLUMNS, addMissingColumns } = require('./sqliteColumnUpgrades');

async function withDb(fn) {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'sqlite-columns-'));
    const db = createSqliteAdapter({ database: { path: path.join(dir, 'test.db') } });
    try {
        await fn(db);
    } finally {
        await db.close();
        fs.rmSync(dir, { recursive: true, force: true });
    }
}

const columnNames = async (db, table) =>
    (await db.query('SELECT name FROM pragma_table_info(?)', [table])).map((row) => row.name);

test('a key_managers table made before supports_agents gets the column, off for existing rows', async () => {
    await withDb(async (db) => {
        await db.execute('CREATE TABLE key_managers (uuid VARCHAR(40) PRIMARY KEY, handle VARCHAR(255) NOT NULL)');
        await db.execute("INSERT INTO key_managers (uuid, handle) VALUES ('km-1', 'thunder')");

        assert.deepEqual(await addMissingColumns(db), ['key_managers.supports_agents']);

        assert.ok((await columnNames(db, 'key_managers')).includes('supports_agents'));
        const row = await db.queryOne("SELECT supports_agents FROM key_managers WHERE uuid = 'km-1'");
        assert.equal(row.supports_agents, 0);
    });
});

test('a second run changes nothing', async () => {
    await withDb(async (db) => {
        await db.execute('CREATE TABLE key_managers (uuid VARCHAR(40) PRIMARY KEY)');
        await addMissingColumns(db);
        const before = await columnNames(db, 'key_managers');

        assert.deepEqual(await addMissingColumns(db), []);
        assert.deepEqual(await columnNames(db, 'key_managers'), before);
    });
});

test('a table that already has the column is left alone', async () => {
    await withDb(async (db) => {
        await db.execute('CREATE TABLE key_managers (uuid VARCHAR(40) PRIMARY KEY, supports_agents SMALLINT NOT NULL DEFAULT 0)');
        assert.deepEqual(await addMissingColumns(db), []);
    });
});

test('every added column is in each schema file and in the Postgres and SQL Server upgrade steps', () => {
    const read = (...parts) => fs.readFileSync(path.join(__dirname, '../..', ...parts), 'utf8');
    for (const { table, column } of ADDED_COLUMNS) {
        for (const dialect of ['sqlite', 'postgres', 'sqlserver']) {
            const schema = read('database', `schema.${dialect}.sql`);
            const body = schema.slice(schema.search(new RegExp(`CREATE TABLE [^(]*\\b${table} \\(`))).split('\n);')[0];
            assert.match(body, new RegExp(`^\\s+${column} `, 'm'), `schema.${dialect}.sql declares ${table}.${column}`);
        }
        assert.match(read('migrations/storage/next/postgres.sql'),
            new RegExp(`ALTER TABLE ${table} ADD COLUMN IF NOT EXISTS ${column} `));
        assert.match(read('migrations/storage/next/sqlserver.sql'),
            new RegExp(`IF COL_LENGTH\\('dbo\\.${table}', '${column}'\\) IS NULL\\s+ALTER TABLE dbo\\.${table} ADD ${column} `));
    }
});
