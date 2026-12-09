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
 * Control plane keys: shared keys an organization's admin creates for the control
 * planes that publish into that organization. Keys live in groups: a group is the
 * named credential given to one control plane, and holds one key, or two while it is
 * being rotated (the admin adds a key, switches the control plane to it, then removes
 * the old one). Only the SHA3-256 hex of each key is stored, so a database leak does
 * not leak usable keys.
 */

const crypto = require('crypto');
const db = require('../db/driver');
const { NotFoundError } = require('../utils/errors/customErrors');
const { getPortalId } = require('../utils/orgContext');
const { ERROR_MESSAGE } = require('../utils/constants');

const GROUPS = 'control_plane_key_groups';
const KEYS = 'control_plane_keys';

// How often a key's last_used_at is refreshed. Every control-plane call is
// authenticated, so writing on each one would turn reads into writes.
const LAST_USED_REFRESH_MS = 5 * 60 * 1000;

const KEY_COLUMNS = 'uuid, group_uuid, key_hint, last_used_at, created_by, created_at';

// A key with its organization, which only its group records.
const SELECT_KEY_WITH_ORG = `SELECT k.uuid, k.group_uuid, g.org_uuid, k.key_hint, k.last_used_at, k.created_by, k.created_at
           FROM ${KEYS} k JOIN ${GROUPS} g ON g.portal_id = k.portal_id AND g.uuid = k.group_uuid`;

/** SHA3-256 of the raw key, lowercase hex: the only form of a key the portal keeps. */
function hashKey(rawKey) {
    return crypto.createHash('sha3-256').update(String(rawKey), 'utf8').digest('hex');
}

// What every key looks like (controlPlaneKeyService.generateKey: 32 random bytes as hex).
// Anything else can't be a key, so it is refused without a database lookup.
const KEY_SHAPE = /^[0-9a-f]{64}$/;

/**
 * A timestamp column as an ISO-8601 UTC string. Postgres and SQL Server return Date
 * objects; SQLite returns its CURRENT_TIMESTAMP text form ("YYYY-MM-DD HH:MM:SS", UTC).
 */
function toIso(value) {
    if (value === null || value === undefined) return null;
    if (value instanceof Date) return value.toISOString();
    const text = String(value);
    const parsed = new Date(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}/.test(text) ? `${text.replace(' ', 'T')}Z` : text);
    return Number.isNaN(parsed.getTime()) ? null : parsed.toISOString();
}

function toKey(row) {
    if (!row) return row;
    return { ...row, created_at: toIso(row.created_at), last_used_at: toIso(row.last_used_at) };
}

/** Keys of the given groups, newest first, as { groupUuid: [key, ...] }. */
async function keysByGroup(groupIds) {
    const byGroup = {};
    if (groupIds.length === 0) return byGroup;
    const marks = groupIds.map(() => '?').join(', ');
    const rows = await db.query(
        `SELECT ${KEY_COLUMNS} FROM ${KEYS}
          WHERE portal_id = ? AND group_uuid IN (${marks}) ORDER BY created_at DESC, uuid DESC`,
        [getPortalId(), ...groupIds]
    );
    for (const row of rows) (byGroup[row.group_uuid] = byGroup[row.group_uuid] || []).push(toKey(row));
    return byGroup;
}

function toGroup(row, keys) {
    return { ...row, created_at: toIso(row.created_at), keys: keys || [] };
}

async function insertKey(exec, groupId, rawKey, createdBy) {
    const uuid = crypto.randomUUID();
    await exec.execute(
        `INSERT INTO ${KEYS} (uuid, group_uuid, portal_id, key_hash, key_hint, created_by, created_at)
         VALUES (?, ?, ?, ?, ?, ?, ?)`,
        // created_at from here, with milliseconds: the database default has whole seconds on
        // SQLite, and a rotation's new key must sort after the old one.
        [uuid, groupId, getPortalId(), hashKey(rawKey), String(rawKey).slice(-4), createdBy, new Date()]
    );
    return uuid;
}

/**
 * Lock an organization's row for the rest of the transaction (a no-op update, as
 * lockGroup), so two creations in one organization run one after the other and each
 * counts the groups the other made. Returns false when the organization is unknown.
 */
async function lockOrg(tx, orgId) {
    const { rowCount } = await tx.execute(
        'UPDATE organizations SET handle = handle WHERE uuid = ? AND portal_id = ?',
        [orgId, getPortalId()]
    );
    return rowCount > 0;
}

/**
 * Create a group with its first key, unless the organization already has `maxGroups`
 * (then returns null). The caller generates the raw key and shows it once; only its hash
 * and last four characters are written here.
 */
const createGroup = async (orgId, { displayName, rawKey }, createdBy, maxGroups) => {
    const groupId = crypto.randomUUID();
    let keyId;
    const created = await db.withTransaction(async (tx) => {
        if (!(await lockOrg(tx, orgId))) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_ORG_NOT_FOUND);
        if (maxGroups !== undefined) {
            const row = await tx.queryOne(
                `SELECT COUNT(*) AS n FROM ${GROUPS} WHERE org_uuid = ? AND portal_id = ?`,
                [orgId, getPortalId()]
            );
            if (Number(row ? row.n : 0) >= maxGroups) return false;
        }
        await tx.execute(
            `INSERT INTO ${GROUPS} (uuid, org_uuid, portal_id, display_name, created_by) VALUES (?, ?, ?, ?, ?)`,
            [groupId, orgId, getPortalId(), displayName, createdBy]
        );
        keyId = await insertKey(tx, groupId, rawKey, createdBy);
        return true;
    });
    if (!created) return null;
    // The caller reads the group back itself (best effort): the key is committed and must be
    // shown even if that read fails.
    return { groupId, keyId };
};

/** Every group of an organization with its keys, newest first. */
const listGroups = async (orgId) => {
    const rows = await db.query(
        `SELECT uuid, org_uuid, display_name, created_by, created_at
           FROM ${GROUPS} WHERE org_uuid = ? AND portal_id = ? ORDER BY created_at DESC, uuid DESC`,
        [orgId, getPortalId()]
    );
    const keys = await keysByGroup(rows.map((r) => r.uuid));
    // A group always has a key (created with one; its last key can't be removed), so one
    // without keys is being deleted between these two reads: leave it out.
    return rows.filter((r) => keys[r.uuid]).map((r) => toGroup(r, keys[r.uuid]));
};

/** Number of groups an organization has. */
const countGroups = async (orgId) => {
    const row = await db.queryOne(
        `SELECT COUNT(*) AS n FROM ${GROUPS} WHERE org_uuid = ? AND portal_id = ?`,
        [orgId, getPortalId()]
    );
    return Number(row ? row.n : 0);
};

/** One group of an organization with its keys; a group of another organization is not found. */
const getGroup = async (orgId, groupId) => {
    const row = await db.queryOne(
        `SELECT uuid, org_uuid, display_name, created_by, created_at
           FROM ${GROUPS} WHERE uuid = ? AND org_uuid = ? AND portal_id = ?`,
        [groupId, orgId, getPortalId()]
    );
    if (!row) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
    const keys = await keysByGroup([groupId]);
    // No keys: deleted between the two reads (see listGroups).
    if (!keys[groupId]) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
    return toGroup(row, keys[groupId]);
};

/**
 * Delete a group and, with it, every key in it. The group is locked first, as in addKey and
 * deleteKey, so all three take their locks in the same order (on SQL Server, deleting the
 * keys before locking the group could deadlock with a rotation of the same group).
 */
const deleteGroup = async (orgId, groupId) => {
    let rowCount = 0;
    await db.withTransaction(async (tx) => {
        if (!(await lockGroup(tx, orgId, groupId))) return;
        await tx.execute(
            `DELETE FROM ${KEYS} WHERE group_uuid = ? AND portal_id = ?`,
            [groupId, getPortalId()]
        );
        ({ rowCount } = await tx.execute(
            `DELETE FROM ${GROUPS} WHERE uuid = ? AND org_uuid = ? AND portal_id = ?`,
            [groupId, orgId, getPortalId()]
        ));
    });
    if (rowCount < 1) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
    return rowCount;
};

/**
 * Lock a group's row for the rest of the transaction (a no-op update takes a row lock on
 * Postgres and SQL Server, and the write lock on SQLite), so two rotations or removals of
 * the same group run one after the other and each counts the keys the other left.
 * Returns false when the group is not in this organization.
 */
async function lockGroup(tx, orgId, groupId) {
    const { rowCount } = await tx.execute(
        `UPDATE ${GROUPS} SET display_name = display_name WHERE uuid = ? AND org_uuid = ? AND portal_id = ?`,
        [groupId, orgId, getPortalId()]
    );
    return rowCount > 0;
}

async function countKeys(tx, groupId) {
    const row = await tx.queryOne(
        `SELECT COUNT(*) AS n FROM ${KEYS} WHERE group_uuid = ? AND portal_id = ?`,
        [groupId, getPortalId()]
    );
    return Number(row ? row.n : 0);
}

/**
 * Add a key to a group (a rotation) unless it already has `maxKeys`. Returns the new
 * key's id, or null when the group is full. Throws NotFoundError for an unknown group.
 */
const addKey = async (orgId, groupId, rawKey, createdBy, maxKeys) => db.withTransaction(async (tx) => {
    if (!(await lockGroup(tx, orgId, groupId))) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
    if (await countKeys(tx, groupId) >= maxKeys) return null;
    return insertKey(tx, groupId, rawKey, createdBy);
});

/**
 * Remove (revoke) one key of a group, unless it is the group's last key. Returns true
 * when removed, false when it was the last one. Throws NotFoundError for an unknown
 * group or key.
 */
const deleteKey = async (orgId, groupId, keyId) => db.withTransaction(async (tx) => {
    if (!(await lockGroup(tx, orgId, groupId))) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
    const key = await tx.queryOne(
        `SELECT uuid FROM ${KEYS} WHERE uuid = ? AND group_uuid = ? AND portal_id = ?`,
        [keyId, groupId, getPortalId()]
    );
    if (!key) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_NOT_FOUND);
    if (await countKeys(tx, groupId) <= 1) return false;
    await tx.execute(
        `DELETE FROM ${KEYS} WHERE uuid = ? AND group_uuid = ? AND portal_id = ?`,
        [keyId, groupId, getPortalId()]
    );
    return true;
});

/**
 * The key a raw value belongs to, with its group's organization, in this portal, or null.
 * Looked up by hash, so the raw value is never compared or stored.
 */
const findByRawKey = async (rawKey) => {
    if (typeof rawKey !== 'string' || !KEY_SHAPE.test(rawKey)) return null;
    const row = await db.queryOne(
        `${SELECT_KEY_WITH_ORG} WHERE k.key_hash = ? AND k.portal_id = ?`,
        [hashKey(rawKey), getPortalId()]
    );
    return row ? toKey(row) : null;
};

/** One key by id, in an organization (used by tests and the settings page). */
const getKey = async (orgId, keyId) => {
    const row = await db.queryOne(
        `${SELECT_KEY_WITH_ORG} WHERE k.uuid = ? AND g.org_uuid = ? AND k.portal_id = ?`,
        [keyId, orgId, getPortalId()]
    );
    if (!row) throw new NotFoundError(ERROR_MESSAGE.CONTROL_PLANE_KEY_NOT_FOUND);
    return toKey(row);
};

/**
 * Record that a key was used, at most once per LAST_USED_REFRESH_MS. Best effort: the
 * caller does not wait for it, and a failure only leaves the timestamp older. The
 * condition is in the UPDATE too, so a burst of calls that all read an old value writes
 * once. Returns whether this call wrote it.
 */
const touchLastUsed = async (key, now = Date.now()) => {
    const last = key.last_used_at ? Date.parse(key.last_used_at) : NaN;
    if (!Number.isNaN(last) && now - last < LAST_USED_REFRESH_MS) return false;
    const { rowCount } = await db.execute(
        `UPDATE ${KEYS} SET last_used_at = ?
          WHERE uuid = ? AND portal_id = ? AND (last_used_at IS NULL OR last_used_at < ?)`,
        [new Date(now), key.uuid, getPortalId(), new Date(now - LAST_USED_REFRESH_MS)]
    );
    return rowCount > 0;
};

module.exports = {
    hashKey,
    createGroup,
    listGroups,
    countGroups,
    getGroup,
    deleteGroup,
    addKey,
    deleteKey,
    getKey,
    findByRawKey,
    touchLastUsed,
    LAST_USED_REFRESH_MS,
};
