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
 * Whether Portal Access Keys (docs/administer/control-plane-keys.md) are available: the
 * one place every caller asks (the SharedKey lookup, the key routes, the Settings panel).
 *
 * Available = [api_portal.portal_access_keys] enabled is true AND the database has both
 * key tables. Postgres and SQL Server databases get new tables only when an operator
 * re-runs the schema file, so a portal can be running new code on a database that
 * lacks them. The portal then works as before the feature existed: only the instance
 * key, no panel, the key routes answer 404.
 *
 * The tables are looked for once per process, at startup (checkAtStartup) or on the
 * first question, and the answer is kept: tables added later take effect on the next
 * restart. With the switch off, or in design mode (no database), nothing is looked up and
 * nothing is logged.
 */

const { config } = require('../config/configLoader');
const db = require('../db/driver');
const logger = require('../config/logger');

const KEY_TABLES = ['control_plane_key_groups', 'control_plane_keys'];

// Promise of the tables check (true / false), kept once it settles to an answer. A
// failure that isn't "table not found" is not kept, so the next question asks again.
let tablesCheck = null;

/**
 * Whether the switch in config.toml is on. Always off in design mode: it has no database
 * to keep keys in (a wrong SharedKey then gets 401, as before the feature, not a failed
 * lookup's 500).
 */
function enabledInConfig() {
    return config.portalAccessKeys?.enabled === true && !config.designMode?.enabled;
}

async function lookForTables() {
    for (const table of KEY_TABLES) {
        try {
            // Returns no rows on any dialect; fails only when the table is missing (or the
            // database can't be reached). Outside any ambient transaction, so a failure
            // here can't abort a caller's transaction.
            await db.runDetached(() => db.query(`SELECT 1 FROM ${table} WHERE 1 = 0`));
        } catch (err) {
            if (db.isMissingTableError(err)) return false;
            throw err;
        }
    }
    return true;
}

/** Whether the database has both key tables. Asks once; see the header. */
function tablesPresent() {
    if (!tablesCheck) {
        tablesCheck = lookForTables().catch((err) => {
            tablesCheck = null;
            throw err;
        });
    }
    return tablesCheck;
}

/**
 * Whether Portal Access Keys may be used. False without a database lookup when the
 * switch is off. Rejects when the database can't be asked, so callers fail closed.
 */
async function isAvailable() {
    if (!enabledInConfig()) return false;
    return tablesPresent();
}

/**
 * Startup: with the switch on, looks for the tables and warns once when they are
 * missing. Rejects when the database can't be asked, like the rest of startup.
 */
async function checkAtStartup() {
    if (!enabledInConfig()) return;
    if (!(await tablesPresent())) {
        logger.warn('Portal Access Keys are enabled but the database has no tables for them, so they are off. ' +
            `Run database/schema.${db.getDialect() === 'mssql' ? 'sqlserver' : db.getDialect()}.sql against the ` +
            'database, then restart the portal.', { tables: KEY_TABLES });
    }
}

/** Tests only: forget the kept answer. */
function resetForTests() {
    tablesCheck = null;
}

module.exports = { enabledInConfig, tablesPresent, isAvailable, checkAtStartup, resetForTests, KEY_TABLES };
