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
'use strict';

/*
 * The SQLite schema is applied at every startup with CREATE TABLE IF NOT EXISTS, so a database
 * created by an older portal keeps its old tables. These tests run that upgrade against a real
 * in-memory database.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { DatabaseSync } = require('node:sqlite');
const { addMissingSqliteColumns } = require('./sqliteAddedColumns');

const SCHEMA_PATH = path.resolve(__dirname, '../../database/schema.sqlite.sql');

// The subscriptions table as portals before display_name created it.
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

// The same statement split server.js applies to the schema file.
function schemaStatements() {
    return fs.readFileSync(SCHEMA_PATH, 'utf8')
        .split('\n')
        .filter((line) => !line.trim().startsWith('--'))
        .join('\n')
        .split(';')
        .map((s) => s.trim())
        .filter((s) => s.length > 0);
}

// The query/execute surface of src/db/driver.js, over a node:sqlite handle.
function wrap(conn) {
    return {
        query: async (sql) => conn.prepare(sql).all(),
        execute: async (sql) => { conn.prepare(sql).run(); return { rowCount: 0 }; },
    };
}

const silentLogger = { info: () => {} };

function columnNames(conn, table) {
    return conn.prepare(`PRAGMA table_info(${table})`).all().map((c) => c.name);
}

test('adds display_name to a subscriptions table created before it, keeping its rows', async () => {
    const conn = new DatabaseSync(':memory:');
    conn.exec(OLD_SUBSCRIPTIONS_TABLE);
    conn.prepare(`INSERT INTO subscriptions (uuid, created_by, api_uuid, org_uuid, token, updated_by)
                  VALUES ('s1', 'alice', 'api-1', 'org-1', 'tok-1', 'alice')`).run();

    const db = wrap(conn);
    await addMissingSqliteColumns(db, silentLogger);
    for (const statement of schemaStatements()) await db.execute(statement);

    assert.ok(columnNames(conn, 'subscriptions').includes('display_name'));
    // node:sqlite returns null-prototype rows; copy them into plain objects to compare.
    const kept = conn.prepare('SELECT uuid, token, display_name FROM subscriptions').all().map((r) => ({ ...r }));
    assert.deepStrictEqual(kept, [{ uuid: 's1', token: 'tok-1', display_name: null }]);
    conn.close();
});

test('runs again without changes once the column exists', async () => {
    const conn = new DatabaseSync(':memory:');
    const db = wrap(conn);
    for (let run = 0; run < 2; run++) {
        await addMissingSqliteColumns(db, silentLogger);
        for (const statement of schemaStatements()) await db.execute(statement);
    }
    const names = columnNames(conn, 'subscriptions');
    assert.strictEqual(names.filter((n) => n === 'display_name').length, 1);
    conn.close();
});

test('accepts a column that another process added after the check', async () => {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'portal-sqlite-'));
    const file = path.join(dir, 'portal.db');
    const mine = new DatabaseSync(file);
    const other = new DatabaseSync(file);
    try {
        mine.exec(OLD_SUBSCRIPTIONS_TABLE);
        const db = wrap(mine);
        const query = db.query;
        let raced = false;
        // The other process adds the column between this one's check and its ALTER TABLE.
        db.query = async (sql) => {
            const rows = await query(sql);
            if (!raced) {
                raced = true;
                other.exec('ALTER TABLE subscriptions ADD COLUMN display_name VARCHAR(255)');
            }
            return rows;
        };
        await addMissingSqliteColumns(db, silentLogger);
        assert.strictEqual(raced, true);
        assert.strictEqual(columnNames(mine, 'subscriptions').filter((n) => n === 'display_name').length, 1);
    } finally {
        mine.close();
        other.close();
        fs.rmSync(dir, { recursive: true, force: true });
    }
});

test('throws a failed ALTER TABLE when the column is still missing', async () => {
    const conn = new DatabaseSync(':memory:');
    conn.exec(OLD_SUBSCRIPTIONS_TABLE);
    const db = wrap(conn);
    db.execute = async () => { throw new Error('database is locked'); };
    await assert.rejects(addMissingSqliteColumns(db, silentLogger), /database is locked/);
    assert.ok(!columnNames(conn, 'subscriptions').includes('display_name'));
    conn.close();
});

test('skips a table that does not exist yet', async () => {
    const conn = new DatabaseSync(':memory:');
    await addMissingSqliteColumns(wrap(conn), silentLogger);
    assert.deepStrictEqual(columnNames(conn, 'subscriptions'), []);
    conn.close();
});

test('every added column is in the schema file, so a fresh database has it too', () => {
    const { SQLITE_ADDED_COLUMNS } = require('./sqliteAddedColumns');
    const conn = new DatabaseSync(':memory:');
    for (const statement of schemaStatements()) conn.exec(statement);
    for (const { table, column } of SQLITE_ADDED_COLUMNS) {
        assert.ok(columnNames(conn, table).includes(column), `${table}.${column} is missing from the schema file`);
    }
    conn.close();
});
