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
 * Columns added to tables that SQLite databases from earlier releases already have. The startup
 * schema script (database/schema.sqlite.sql) only creates missing tables, and SQLite has no
 * ADD COLUMN IF NOT EXISTS, so each column here is added when the table lacks it. PostgreSQL and
 * SQL Server get the same columns from this release's migration steps (migrations/storage).
 */
const ADDED_COLUMNS = Object.freeze([
    { table: 'subscription_plans', column: 'deprecated_at', definition: 'DATETIME' },
]);

/** Adds each column of `columns` its table lacks. Resolves to the columns added, as `table.column`. */
async function ensureColumns(db, columns = ADDED_COLUMNS) {
    const added = [];
    for (const { table, column, definition } of columns) {
        const found = await db.queryOne(
            'SELECT 1 AS found FROM pragma_table_info(?) WHERE name = ?', [table, column]);
        if (found) continue;
        await db.execute(`ALTER TABLE ${table} ADD COLUMN ${column} ${definition}`);
        added.push(`${table}.${column}`);
    }
    return added;
}

module.exports = { ADDED_COLUMNS, ensureColumns };
