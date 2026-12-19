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

const crypto = require('crypto');
const db = require('../db/driver');
const { indexBy } = require('../db/rows');
const { columnExists } = require('../db/schemaProbe');
const { createCryptoUtil } = require('../utils/cryptoUtil');
const { config } = require('../config/configLoader');
const logger = require('../config/logger');
const { getPortalId } = require('../utils/orgContext');

const subCrypto = createCryptoUtil(config.security.encryptionKey);

const SUBSCRIPTIONS_TABLE = 'subscriptions';
const API_METADATA_TABLE = 'api_metadata';
const SUBSCRIPTION_PLANS_TABLE = 'subscription_plans';

// Matches the previous include's `attributes:` restriction on each association.
const API_METADATA_COLUMNS = 'uuid, name, version, handle, ref_id, type';
// Every column, so deprecated_at is read where the database has it (a row without it reads as current).
const SUBSCRIPTION_PLAN_COLUMNS = '*';

function encryptToken(token) {
    return subCrypto.encrypt(token);
}

function decryptToken(value) {
    if (!value) return value;
    try {
        return subCrypto.decrypt(value);
    } catch (e) {
        logger.warn('Failed to decrypt subscription token — key mismatch or stale record', { error: e.message });
        return null;
    }
}

function decryptSubRecord(sub) {
    if (!sub) return sub;
    if (sub.token) sub.token = decryptToken(sub.token);
    return sub;
}

function generateSubToken() {
    return crypto.randomBytes(32).toString('hex');
}

/**
 * App-side "eager load" of each subscription's API and plan, mirroring the
 * previous INCLUDE_API_AND_PLAN shape: one query for the distinct API rows
 * and one for the distinct plan rows referenced by the batch, attached under
 * the same property names the old Sequelize associations produced —
 * `api_metadata` (explicit `as:` alias) and `subscription_plan`
 * (default singular association name, no `as:` was set on that belongsTo).
 * Both are `required: false` in the old include, so a subscription with no
 * matching row (e.g. plan_uuid is null) simply gets `undefined` attached.
 */
async function attachApiAndPlan(subs) {
    if (subs.length === 0) return subs;

    const apiIds = [...new Set(subs.map(s => s.api_uuid).filter(Boolean))];
    const planIds = [...new Set(subs.map(s => s.plan_uuid).filter(Boolean))];

    let apiByUuid = new Map();
    if (apiIds.length > 0) {
        const placeholders = apiIds.map(() => '?').join(', ');
        const apis = await db.query(
            `SELECT ${API_METADATA_COLUMNS} FROM ${API_METADATA_TABLE} WHERE uuid IN (${placeholders}) AND portal_id = ?`,
            [...apiIds, getPortalId()]
        );
        apiByUuid = indexBy(apis, 'uuid');
    }

    let planByUuid = new Map();
    if (planIds.length > 0) {
        const placeholders = planIds.map(() => '?').join(', ');
        const plans = await db.query(
            `SELECT ${SUBSCRIPTION_PLAN_COLUMNS} FROM ${SUBSCRIPTION_PLANS_TABLE} WHERE uuid IN (${placeholders}) AND portal_id = ?`,
            [...planIds, getPortalId()]
        );
        planByUuid = indexBy(plans, 'uuid');
    }

    for (const sub of subs) {
        sub.api_metadata = apiByUuid.get(sub.api_uuid);
        sub.subscription_plan = planByUuid.get(sub.plan_uuid);
    }
    return subs;
}

/*
 * `subscriptions.display_name`, the name the subscriber gives a subscription, was added after the
 * table first shipped. SQLite always has it: the portal adds it at startup (src/db/sqliteColumns.js).
 * On PostgreSQL and SQL Server the operator applies the release's migration step
 * (migrations/storage), so it can be missing. checkSubscriptionColumns() looks for it once at
 * startup. Without it the portal starts with naming disabled: subscriptions are stored and listed
 * without names, and a request that sets a name is refused. Applying the step and restarting the
 * portal enables it.
 */
const NAMES_DISABLED_MESSAGE = 'naming subscriptions is disabled: the subscriptions table is missing the display_name column. '
    + 'Apply the database migration step of this release and restart the API Portal';

let subscriptionNamesUnavailable = false;

/**
 * Looks for subscriptions.display_name on PostgreSQL and SQL Server, and disables naming when it is
 * missing. Called once at startup; a failed check fails startup.
 */
async function checkSubscriptionColumns() {
    const dialect = db.getDialect();
    if (dialect === 'sqlite') return;
    let present;
    try {
        present = await columnExists(db, SUBSCRIPTIONS_TABLE, 'display_name', dialect);
    } catch (err) {
        throw new Error(`failed to read the subscriptions table columns: ${err.message}`, { cause: err });
    }
    subscriptionNamesUnavailable = !present;
    if (!present) logger.warn(NAMES_DISABLED_MESSAGE);
}

/** Whether subscriptions can be named: false when the display_name column is missing. */
function supportsSubscriptionNames() {
    return !subscriptionNamesUnavailable;
}

/** The error create() and updateName() throw for a name they cannot store. */
class SubscriptionNameUnsupportedError extends Error {
    constructor() {
        super('subscriptions.display_name is missing, so the subscription cannot be named');
        this.name = 'SubscriptionNameUnsupportedError';
    }
}

/**
 * Creates a subscription. `opts.subToken` supplies the token instead of generating one, and
 * `opts.name` names it (null when absent). A user may hold any number of subscriptions to the same
 * API and plan.
 */
async function create(orgId, apiId, planId, createdBy, transaction, opts = {}) {
    const exec = transaction || db;
    const now = new Date();
    const name = opts.name || null;
    const withName = supportsSubscriptionNames();
    if (name && !withName) throw new SubscriptionNameUnsupportedError();

    const columns = ['uuid', 'created_by', 'updated_by', 'org_uuid', 'portal_id', 'api_uuid', 'plan_uuid', 'token',
        ...(withName ? ['display_name'] : []), 'status', 'created_at', 'updated_at'];
    const insert = (uuid, token) => exec.execute(
        `INSERT INTO ${SUBSCRIPTIONS_TABLE}
            (${columns.join(', ')})
         VALUES (${columns.map(() => '?').join(', ')})`,
        [uuid, createdBy, createdBy, orgId, getPortalId(), apiId, planId || null, encryptToken(token),
            ...(withName ? [name] : []), 'ACTIVE', now, now]
    );
    // Expose the plaintext token to callers (never the encrypted form).
    const created = (uuid, token) => ({
        uuid,
        created_by: createdBy,
        updated_by: createdBy,
        org_uuid: orgId,
        api_uuid: apiId,
        plan_uuid: planId || null,
        token,
        display_name: name,
        status: 'ACTIVE',
        created_at: now,
        updated_at: now,
    });

    // If a token is provided externally (e.g. from Platform API), use it directly.
    if (opts.subToken) {
        const uuid = crypto.randomUUID();
        await insert(uuid, opts.subToken);
        return created(uuid, opts.subToken);
    }

    for (let attempt = 0; attempt < 3; attempt++) {
        const subToken = generateSubToken();
        const uuid = crypto.randomUUID();
        try {
            await insert(uuid, subToken);
            return created(uuid, subToken);
        } catch (err) {
            const isTokenCollision = db.isDuplicateKeyError(err);
            if (isTokenCollision && attempt < 2) continue;
            throw err;
        }
    }
}

async function list(orgId, { apiId, createdBy } = {}) {
    const where = ['org_uuid = ?', 'portal_id = ?'];
    const params = [orgId, getPortalId()];
    if (apiId) {
        where.push('api_uuid = ?');
        params.push(apiId);
    }
    if (Array.isArray(createdBy)) {
        // Several owners (users who share a display name); none matches nothing.
        if (createdBy.length === 0) return [];
        where.push(`created_by IN (${createdBy.map(() => '?').join(', ')})`);
        params.push(...createdBy);
    } else if (createdBy) {
        where.push('created_by = ?');
        params.push(createdBy);
    }
    const rows = await db.query(
        `SELECT * FROM ${SUBSCRIPTIONS_TABLE} WHERE ${where.join(' AND ')} ORDER BY created_at ASC, uuid ASC`,
        params
    );
    await attachApiAndPlan(rows);
    return rows.map(decryptSubRecord);
}

async function get(orgId, subId, createdBy) {
    const where = ['uuid = ?', 'org_uuid = ?', 'portal_id = ?'];
    const params = [subId, orgId, getPortalId()];
    if (createdBy) {
        where.push('created_by = ?');
        params.push(createdBy);
    }
    const sub = await db.queryOne(`SELECT * FROM ${SUBSCRIPTIONS_TABLE} WHERE ${where.join(' AND ')}`, params);
    if (!sub) return null;
    await attachApiAndPlan([sub]);
    return decryptSubRecord(sub);
}

/**
 * Sets the subscription's status. With `createdBy`, only that user's subscription changes; without it
 * (an admin), any in the organization. `updatedBy` defaults to `createdBy`.
 */
async function updateStatus(orgId, subId, status, createdBy, transaction, updatedBy = createdBy) {
    const exec = transaction || db;
    const where = ['uuid = ?', 'org_uuid = ?', 'portal_id = ?'];
    const params = [subId, orgId, getPortalId()];
    if (createdBy) {
        where.push('created_by = ?');
        params.push(createdBy);
    }
    const { rowCount } = await exec.execute(
        `UPDATE ${SUBSCRIPTIONS_TABLE} SET status = ?, updated_by = ?, updated_at = ? WHERE ${where.join(' AND ')}`,
        [status, updatedBy, new Date(), ...params]
    );
    return rowCount > 0;
}

/**
 * Sets or clears (null) a subscription's name. The token, plan and status are unchanged. Only
 * `createdBy`'s subscription is renamed (by default the one renaming it); a null `createdBy` (an
 * admin) renames any in the organization. Resolves to false, changing nothing, when there is no such
 * subscription or no `updatedBy`: a rename always records who made it.
 */
async function updateName(orgId, subId, name, updatedBy, transaction, createdBy = updatedBy) {
    if (!supportsSubscriptionNames()) throw new SubscriptionNameUnsupportedError();
    if (!updatedBy) return false;
    const exec = transaction || db;
    const where = ['uuid = ?', 'org_uuid = ?', 'portal_id = ?'];
    const params = [subId, orgId, getPortalId()];
    if (createdBy) {
        where.push('created_by = ?');
        params.push(createdBy);
    }
    const { rowCount } = await exec.execute(
        `UPDATE ${SUBSCRIPTIONS_TABLE} SET display_name = ?, updated_by = ?, updated_at = ? WHERE ${where.join(' AND ')}`,
        [name || null, updatedBy, new Date(), ...params]
    );
    return rowCount > 0;
}

/**
 * Moves the subscription to another plan. Only `createdBy`'s subscription moves (by default the one
 * changing it); a null `createdBy` (an admin) moves any in the organization.
 */
async function updatePlan(orgId, subId, planId, updatedBy, transaction, createdBy = updatedBy) {
    const exec = transaction || db;
    const where = ['uuid = ?', 'org_uuid = ?', 'portal_id = ?'];
    const params = [subId, orgId, getPortalId()];
    if (createdBy) {
        where.push('created_by = ?');
        params.push(createdBy);
    }
    const { rowCount } = await exec.execute(
        `UPDATE ${SUBSCRIPTIONS_TABLE} SET plan_uuid = ?, updated_by = ?, updated_at = ? WHERE ${where.join(' AND ')}`,
        [planId, updatedBy, new Date(), ...params]
    );
    return rowCount > 0;
}

async function regenerateToken(orgId, subId, updatedBy, transaction) {
    const exec = transaction || db;
    for (let attempt = 0; attempt < 3; attempt++) {
        const newToken = generateSubToken();
        try {
            const { rowCount } = await exec.execute(
                `UPDATE ${SUBSCRIPTIONS_TABLE} SET token = ?, updated_by = ?, updated_at = ?
                 WHERE uuid = ? AND org_uuid = ? AND portal_id = ? AND created_by = ?`,
                [encryptToken(newToken), updatedBy, new Date(), subId, orgId, getPortalId(), updatedBy]
            );
            if (rowCount === 0) return null;
            return newToken;
        } catch (err) {
            const isTokenCollision = db.isDuplicateKeyError(err);
            if (isTokenCollision && attempt < 2) continue;
            throw err;
        }
    }
}

async function deleteSubscription(orgId, subId, createdBy, transaction) {
    const exec = transaction || db;
    // Nullify nullable subscription_uuid references before deleting the subscription row.
    // The DB constraint is ON DELETE NO ACTION; application code owns the nullification.
    await exec.execute(
        'UPDATE api_keys SET subscription_uuid = NULL WHERE subscription_uuid = ? AND portal_id = ? AND org_uuid = ?',
        [subId, getPortalId(), orgId]
    );
    const where = ['uuid = ?', 'org_uuid = ?', 'portal_id = ?'];
    const params = [subId, orgId, getPortalId()];
    if (createdBy) {
        where.push('created_by = ?');
        params.push(createdBy);
    }
    const { rowCount } = await exec.execute(
        `DELETE FROM ${SUBSCRIPTIONS_TABLE} WHERE ${where.join(' AND ')}`,
        params
    );
    return rowCount > 0;
}

async function getById(orgId, subId) {
    const sub = await db.queryOne(
        `SELECT * FROM ${SUBSCRIPTIONS_TABLE} WHERE uuid = ? AND org_uuid = ? AND portal_id = ?`,
        [subId, orgId, getPortalId()]
    );
    if (!sub) return null;
    await attachApiAndPlan([sub]);
    return decryptSubRecord(sub);
}

const listByApi = async (orgId, apiId) => {
    return db.query(
        `SELECT * FROM ${SUBSCRIPTIONS_TABLE} WHERE org_uuid = ? AND portal_id = ? AND api_uuid = ?`,
        [orgId, getPortalId(), apiId]
    );
};

const listByOrg = async (orgId) => {
    return db.query(
        `SELECT * FROM ${SUBSCRIPTIONS_TABLE} WHERE org_uuid = ? AND portal_id = ?`,
        [orgId, getPortalId()]
    );
};

const listByUser = async (orgId, userId) => {
    try {
        return await db.query(
            `SELECT * FROM ${SUBSCRIPTIONS_TABLE} WHERE org_uuid = ? AND portal_id = ? AND created_by = ?`,
            [orgId, getPortalId(), userId]
        );
    } catch (error) {
        logger.error('listByUser failed', { error, orgId, userId });
        throw error;
    }
};

module.exports = {
    checkSubscriptionColumns,
    supportsSubscriptionNames,
    SubscriptionNameUnsupportedError,
    create,
    list,
    get,
    getById,
    updateStatus,
    updateName,
    updatePlan,
    regenerateToken,
    delete: deleteSubscription,
    listByApi,
    listByOrg,
    listByUser,
};
