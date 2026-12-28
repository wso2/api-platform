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
 * Whether a table or a column exists in the portal's database, for code that has to work on a
 * database from an earlier release until its migration steps are applied. One query per dialect,
 * so features don't each carry their own catalog SQL.
 *
 * `exec` is the database driver or a transaction handle (anything with queryOne). `dialect`
 * defaults to the driver's.
 */

const TABLE_SQL = Object.freeze({
    postgres: 'SELECT 1 AS found FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = ?',
    mssql: 'SELECT 1 AS found FROM sys.tables WHERE name = ?',
    sqlite: "SELECT 1 AS found FROM sqlite_master WHERE type = 'table' AND name = ?",
});

const COLUMN_SQL = Object.freeze({
    postgres: 'SELECT 1 AS found FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?',
    mssql: 'SELECT 1 AS found FROM sys.columns WHERE object_id = OBJECT_ID(?) AND name = ?',
    sqlite: 'SELECT 1 AS found FROM pragma_table_info(?) WHERE name = ?',
});

function sqlFor(byDialect, dialect) {
    const resolved = dialect || require('./driver').getDialect();
    const sql = byDialect[resolved];
    if (!sql) throw new Error(`Unsupported database dialect: ${resolved}`);
    return sql;
}

/** Resolves to whether `table` exists. */
async function tableExists(exec, table, dialect) {
    return Boolean(await exec.queryOne(sqlFor(TABLE_SQL, dialect), [table]));
}

/** Resolves to whether `table` has `column`. */
async function columnExists(exec, table, column, dialect) {
    return Boolean(await exec.queryOne(sqlFor(COLUMN_SQL, dialect), [table, column]));
}

module.exports = { tableExists, columnExists };
