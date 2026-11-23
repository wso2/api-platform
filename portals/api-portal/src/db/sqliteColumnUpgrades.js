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

// Columns added to tables that already exist in deployed databases. The guarded
// CREATE TABLE in schema.sqlite.sql leaves an existing table as it is, and SQLite has
// no ADD COLUMN IF NOT EXISTS, so each column is added here when the table lacks it.
// schema.postgres.sql and schema.sqlserver.sql carry the same columns as guarded
// ALTER TABLE statements. Each definition must be nullable or defaulted.
const ADDED_COLUMNS = [
    { table: 'key_managers', column: 'supports_agents', definition: 'SMALLINT NOT NULL DEFAULT 0' },
];

/**
 * Adds every column in ADDED_COLUMNS that its table lacks. Runs after the schema file,
 * so each table exists. Returns the columns it added, as "table.column".
 */
async function addMissingColumns(db, columns = ADDED_COLUMNS) {
    const added = [];
    for (const { table, column, definition } of columns) {
        const existing = await db.query('SELECT name FROM pragma_table_info(?)', [table]);
        if (existing.some((row) => row.name === column)) continue;
        // Identifiers come from the constant list above, never from input.
        await db.execute(`ALTER TABLE ${table} ADD COLUMN ${column} ${definition}`);
        added.push(`${table}.${column}`);
    }
    return added;
}

module.exports = { ADDED_COLUMNS, addMissingColumns };
