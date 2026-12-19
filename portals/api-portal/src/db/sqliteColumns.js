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

const { tableExists, columnExists } = require('./schemaProbe');

/*
 * Columns added to tables that SQLite databases from earlier releases already have. The startup
 * schema script (database/schema.sqlite.sql) only creates missing tables, and SQLite has no
 * ADD COLUMN IF NOT EXISTS, so each column here is added when the table lacks it. PostgreSQL and
 * SQL Server get the same columns from this release's migration steps (migrations/storage).
 */
const ADDED_COLUMNS = Object.freeze([
    { table: 'subscription_plans', column: 'deprecated_at', definition: 'DATETIME' },
    { table: 'subscriptions', column: 'display_name', definition: 'VARCHAR(255)' },
]);

/**
 * Adds each column of `columns` its table lacks. Resolves to the columns added, as `table.column`.
 * A table that doesn't exist is skipped: the schema file creates it with the column.
 *
 * Two portals that start together on one database file can both find a column missing; the second
 * ALTER TABLE then fails. A failed ALTER TABLE is therefore accepted when the column is there
 * afterwards, and any other failure is thrown.
 */
async function ensureColumns(db, columns = ADDED_COLUMNS) {
    const added = [];
    for (const { table, column, definition } of columns) {
        if (!await tableExists(db, table, 'sqlite') || await columnExists(db, table, column, 'sqlite')) continue;
        try {
            await db.execute(`ALTER TABLE ${table} ADD COLUMN ${column} ${definition}`);
        } catch (err) {
            if (await columnExists(db, table, column, 'sqlite')) continue;
            throw err;
        }
        added.push(`${table}.${column}`);
    }
    return added;
}

module.exports = { ADDED_COLUMNS, ensureColumns };
