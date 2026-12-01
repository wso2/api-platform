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

// No org_uuid, as in oauth2_consumer_key_app_mappings: callers resolve the org-scoped key row first.

const db = require('../db/driver');
const { getPortalId } = require('../utils/orgContext');

const TABLE = 'oauth2_consumer_key_agent_mappings';

// agentId is null for a linked agent.
const create = async (keyId, agentId, actor, actsForUsers = false) => {
    await db.execute(
        `INSERT INTO ${TABLE} (key_uuid, portal_id, agent_id, acts_for_users, created_by)
         VALUES (?, ?, ?, ?, ?)`,
        [keyId, getPortalId(), agentId || null, actsForUsers ? 1 : 0, actor]
    );
};

const setActsForUsers = async (keyId, actsForUsers) => {
    await db.execute(
        `UPDATE ${TABLE} SET acts_for_users = ? WHERE portal_id = ? AND key_uuid = ?`,
        [actsForUsers ? 1 : 0, getPortalId(), keyId]
    );
};

const toAgent = (row) => ({
    agentId: row.agent_id || null,
    actsForUsers: Number(row.acts_for_users) === 1,
});

const getByKey = async (keyId) => {
    const row = await db.queryOne(
        `SELECT agent_id, acts_for_users FROM ${TABLE} WHERE portal_id = ? AND key_uuid = ?`,
        [getPortalId(), keyId]
    );
    return row ? toAgent(row) : null;
};

const getByKeys = async (keyIds) => {
    const result = new Map();
    if (!keyIds || !keyIds.length) return result;
    const placeholders = keyIds.map(() => '?').join(', ');
    const rows = await db.query(
        `SELECT key_uuid, agent_id, acts_for_users FROM ${TABLE} WHERE portal_id = ? AND key_uuid IN (${placeholders})`,
        [getPortalId(), ...keyIds]
    );
    for (const row of rows || []) {
        result.set(row.key_uuid, toAgent(row));
    }
    return result;
};

const listByClient = async (orgId, clientId) => {
    const rows = await db.query(
        `SELECT m.key_uuid, m.agent_id FROM ${TABLE} m
           JOIN oauth2_consumer_keys k ON k.portal_id = m.portal_id AND k.uuid = m.key_uuid
          WHERE m.portal_id = ? AND k.org_uuid = ? AND k.consumer_key = ?`,
        [getPortalId(), orgId, clientId]
    );
    return (rows || []).map((row) => ({ keyId: row.key_uuid, agentId: row.agent_id || null }));
};

const countByKeyManager = async (orgId, keyManagerId) => {
    const row = await db.queryOne(
        `SELECT COUNT(*) AS total FROM ${TABLE} m
           JOIN oauth2_consumer_keys k ON k.portal_id = m.portal_id AND k.uuid = m.key_uuid
          WHERE m.portal_id = ? AND k.org_uuid = ? AND k.key_manager_id = ?`,
        [getPortalId(), orgId, keyManagerId]
    );
    // COUNT comes back as a string on some drivers and a number on others.
    return Number((row && row.total) || 0);
};

module.exports = { create, setActsForUsers, getByKey, getByKeys, listByClient, countByKeyManager };
