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
 * Columns added to a table after the table first shipped. database/schema.sqlite.sql creates
 * every table with CREATE TABLE IF NOT EXISTS, which leaves an existing table unchanged, and
 * SQLite's ALTER TABLE has no IF NOT EXISTS. So each column listed here is added at startup when
 * its table exists without it. PostgreSQL and SQL Server get the same columns from the steps in
 * migrations/, which the operator applies.
 */
const SQLITE_ADDED_COLUMNS = [
    { table: 'subscriptions', column: 'display_name', definition: 'VARCHAR(255)' },
];

/**
 * Adds each column of `columns` that its table lacks. A table that doesn't exist yet is skipped:
 * the schema file creates it with the column.
 */
async function addMissingSqliteColumns(db, logger, columns = SQLITE_ADDED_COLUMNS) {
    for (const { table, column, definition } of columns) {
        const existing = await db.query(`PRAGMA table_info(${table})`);
        if (existing.length === 0 || existing.some((c) => c.name === column)) continue;
        await db.execute(`ALTER TABLE ${table} ADD COLUMN ${column} ${definition}`);
        logger.info('Database: added missing column', { table, column });
    }
}

module.exports = { SQLITE_ADDED_COLUMNS, addMissingSqliteColumns };
