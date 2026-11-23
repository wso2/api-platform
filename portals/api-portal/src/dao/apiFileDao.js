/*
 * Copyright (c) 2024, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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

const crypto = require('crypto');
const db = require('../db/driver');
const { groupBy, toBlobBuffer } = require('../db/rows');
const constants = require('../utils/constants');
const { getPortalId } = require('../utils/orgContext');

const CONTENT_TABLE = 'api_contents';
const API_METADATA_TABLE = 'api_metadata';

// Every content row is tenant-scoped through the API it belongs to — this
// correlated EXISTS clause (not a JOIN alias, which sqlite's UPDATE grammar
// doesn't support portably) is appended to UPDATE/DELETE statements that need
// to verify org ownership. Requires org_uuid then getPortalId() as the last two bind params.
const TENANT_SCOPE_EXISTS =
    `EXISTS (SELECT 1 FROM ${API_METADATA_TABLE} m WHERE m.uuid = ${CONTENT_TABLE}.api_uuid AND m.org_uuid = ? AND m.portal_id = ${CONTENT_TABLE}.portal_id AND m.portal_id = ?)`;

const store = async (apiFile, fileName, apiId, type, createdBy, t, key) => {
    const exec = t || db;
    const uuid = crypto.randomUUID();
    const content = toBlobBuffer(apiFile);
    const portalId = getPortalId();
    await exec.execute(
        `INSERT INTO ${CONTENT_TABLE} (uuid, portal_id, file_content, file_name, api_uuid, type, lookup_key, created_by, updated_by)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        [uuid, portalId, content, fileName, apiId, type, key ?? null, createdBy, createdBy]
    );
    return {
        uuid, file_content: content, file_name: fileName, api_uuid: apiId, type,
        lookup_key: key ?? null, created_by: createdBy, updated_by: createdBy,
    };
};

const storeMany = async (files, apiId, createdBy, t) => {
    const exec = t || db;
    const created = [];
    const portalId = getPortalId();
    for (const file of files) {
        const uuid = crypto.randomUUID();
        const content = toBlobBuffer(file.content);
        await exec.execute(
            `INSERT INTO ${CONTENT_TABLE} (uuid, portal_id, file_content, file_name, type, api_uuid, lookup_key, created_by, updated_by)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
            [uuid, portalId, content, file.fileName, file.type, apiId, file.key ?? null, createdBy, createdBy]
        );
        created.push({
            uuid, file_content: content, file_name: file.fileName, type: file.type,
            api_uuid: apiId, lookup_key: file.key ?? null, created_by: createdBy, updated_by: createdBy,
        });
    }
    return created;
};

const get = async (fileName, type, orgId, apiId, t) => {
    const exec = t || db;
    return exec.queryOne(
        `SELECT c.* FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.file_name = ? AND c.api_uuid = ? AND c.type = ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [fileName, apiId, type, orgId, getPortalId()]
    );
};

const getByType = async (type, orgId, apiId, t) => {
    const exec = t || db;
    return exec.queryOne(
        `SELECT c.* FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid = ? AND c.type = ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [apiId, type, orgId, getPortalId()]
    );
};

/**
 * Find a single content row by its lookup_key (e.g. a named image slot like 'api-icon').
 */
const getByKey = async (key, apiId, t) => {
    const exec = t || db;
    return exec.queryOne(
        `SELECT * FROM ${CONTENT_TABLE} WHERE api_uuid = ? AND type = ? AND lookup_key = ? AND portal_id = ?`,
        [apiId, constants.DOC_TYPES.IMAGES, key, getPortalId()]
    );
};

/**
 * Delete a single content row by its lookup_key (e.g. a named image slot like 'api-icon').
 */
const deleteByKey = async (key, apiId, t) => {
    const exec = t || db;
    const { rowCount } = await exec.execute(
        `DELETE FROM ${CONTENT_TABLE} WHERE api_uuid = ? AND type = ? AND lookup_key = ? AND portal_id = ?`,
        [apiId, constants.DOC_TYPES.IMAGES, key, getPortalId()]
    );
    return rowCount;
};

const upsertMany = async (files, apiId, orgId, updatedBy, t) => {
    const exec = t || db;
    const filesToCreate = [];
    const uploadedImages = new Set(files.filter((file) => file.key).map((file) => file.fileName));

    for (const file of files) {
        // A file already stored under this name is updated and keeps its slot: the upload has no
        // way to say otherwise, and a second row with the name would break the unique index.
        // Otherwise a keyed file (e.g. a named image slot) takes over its slot, since its
        // file_name can change between uploads, unless the upload also carries that slot's file.
        const sameName = await get(file.fileName, file.type, orgId, apiId, t);
        const slotRow = !sameName && file.key ? await getByKey(file.key, apiId, t) : null;
        const slotKept = !!slotRow && uploadedImages.has(slotRow.file_name);
        const existing = sameName ?? (slotKept ? null : slotRow);

        if (existing == null) {
            filesToCreate.push({
                file_content: toBlobBuffer(file.content), file_name: file.fileName, api_uuid: apiId, type: file.type,
                lookup_key: slotKept ? null : file.key ?? null, created_by: updatedBy, updated_by: updatedBy,
            });
        } else {
            const updatedAt = new Date();
            const { rowCount } = await exec.execute(
                `UPDATE ${CONTENT_TABLE}
                 SET file_content = ?, file_name = ?, lookup_key = ?, updated_by = ?, updated_at = ?
                 WHERE api_uuid = ? AND file_name = ? AND type = ? AND ${TENANT_SCOPE_EXISTS}`,
                [
                    toBlobBuffer(file.content), file.fileName, sameName ? existing.lookup_key : file.key, updatedBy, updatedAt,
                    apiId, existing.file_name, existing.type, orgId, getPortalId(),
                ]
            );
            if (!rowCount) {
                throw new Error('Error while updating API files');
            }
        }
    }

    const portalId = getPortalId();
    for (const file of filesToCreate) {
        const uuid = crypto.randomUUID();
        await exec.execute(
            `INSERT INTO ${CONTENT_TABLE} (uuid, portal_id, file_content, file_name, api_uuid, type, lookup_key, created_by, updated_by)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
            [uuid, portalId, file.file_content, file.file_name, file.api_uuid, file.type, file.lookup_key, file.created_by, file.updated_by]
        );
    }
};

const upsert = async (apiFile, fileName, apiId, orgId, type, updatedBy, t, key) => {
    const exec = t || db;
    const existing = await getByType(type, orgId, apiId, t);
    const content = toBlobBuffer(apiFile);

    if (existing == null) {
        const uuid = crypto.randomUUID();
        const portalId = getPortalId();
        await exec.execute(
            `INSERT INTO ${CONTENT_TABLE} (uuid, portal_id, file_content, file_name, api_uuid, type, lookup_key, created_by, updated_by)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
            [uuid, portalId, content, fileName, apiId, type, key ?? null, updatedBy, updatedBy]
        );
        return {
            uuid, file_content: content, file_name: fileName, api_uuid: apiId, type,
            lookup_key: key ?? null, created_by: updatedBy, updated_by: updatedBy,
        };
    }

    const updatedAt = new Date();
    const { rowCount } = await exec.execute(
        `UPDATE ${CONTENT_TABLE}
         SET file_content = ?, file_name = ?, lookup_key = ?, updated_by = ?, updated_at = ?
         WHERE api_uuid = ? AND type = ? AND ${TENANT_SCOPE_EXISTS}`,
        [content, fileName, key ?? existing.lookup_key, updatedBy, updatedAt, apiId, type, orgId, getPortalId()]
    );
    return rowCount;
};

const update = async (apiFile, fileName, apiId, orgId, type, updatedBy, t, key) => {
    const exec = t || db;
    const existing = await get(fileName, type, orgId, apiId, t);
    const content = toBlobBuffer(apiFile);

    if (existing == null) {
        const uuid = crypto.randomUUID();
        const portalId = getPortalId();
        await exec.execute(
            `INSERT INTO ${CONTENT_TABLE} (uuid, portal_id, file_content, file_name, api_uuid, type, lookup_key, created_by, updated_by)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
            [uuid, portalId, content, fileName, apiId, type, key ?? null, updatedBy, updatedBy]
        );
        return {
            uuid, file_content: content, file_name: fileName, api_uuid: apiId, type,
            lookup_key: key ?? null, created_by: updatedBy, updated_by: updatedBy,
        };
    }

    const updatedAt = new Date();
    const { rowCount } = await exec.execute(
        `UPDATE ${CONTENT_TABLE}
         SET file_content = ?, file_name = ?, lookup_key = ?, updated_by = ?, updated_at = ?
         WHERE api_uuid = ? AND file_name = ? AND type = ? AND ${TENANT_SCOPE_EXISTS}`,
        [content, fileName, key ?? existing.lookup_key, updatedBy, updatedAt, apiId, fileName, type, orgId, getPortalId()]
    );
    return rowCount;
};

const deleteFile = async (fileName, type, orgId, apiId, t) => {
    const exec = t || db;
    const { rowCount } = await exec.execute(
        `DELETE FROM ${CONTENT_TABLE} WHERE file_name = ? AND api_uuid = ? AND type = ? AND portal_id = ? AND ${TENANT_SCOPE_EXISTS}`,
        [fileName, apiId, type, getPortalId(), orgId, getPortalId()]
    );
    return rowCount;
};

const deleteAll = async (type, orgId, apiId, t) => {
    const exec = t || db;
    const { rowCount } = await exec.execute(
        `DELETE FROM ${CONTENT_TABLE} WHERE api_uuid = ? AND type = ? AND portal_id = ? AND ${TENANT_SCOPE_EXISTS}`,
        [apiId, type, getPortalId(), orgId, getPortalId()]
    );
    return rowCount;
};

/**
 * Delete all content of an API — every row except its definition files (an API's
 * definition and schema, an agent's definition files) — so a replace also clears rows
 * saved under types that are no longer accepted.
 */
const deleteAllContent = async (apiId, t) => {
    const exec = t || db;
    const DEFINITION_TYPES = [...new Set([constants.DOC_TYPES.API_DEFINITION, constants.DOC_TYPES.SCHEMA_DEFINITION,
        ...AGENT_DEFINITION_TYPES])];
    const { rowCount } = await exec.execute(
        `DELETE FROM ${CONTENT_TABLE} WHERE api_uuid = ? AND portal_id = ? AND type NOT IN (${DEFINITION_TYPES.map(() => '?').join(', ')})`,
        [apiId, getPortalId(), ...DEFINITION_TYPES]
    );
    return rowCount;
};

/**
 * Return the items that already exist for the API: same type and file name, or, for a
 * keyed image, the same slot. These are the two unique indexes the insert would hit.
 */
const findExisting = async (items, apiId, t) => {
    const exec = t || db;
    const existing = [];
    for (const item of items) {
        const found = await exec.queryOne(
            `SELECT uuid FROM ${CONTENT_TABLE} WHERE api_uuid = ? AND type = ? AND (file_name = ? OR lookup_key = ?) AND portal_id = ?`,
            [apiId, item.type, item.fileName, item.key ?? null, getPortalId()]
        );
        if (found) {
            existing.push(item);
        }
    }
    return existing;
};

const getDoc = async (type, orgId, apiId, t) => {
    const exec = t || db;
    return exec.queryOne(
        `SELECT c.* FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid = ? AND c.type = ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [apiId, type, orgId, getPortalId()]
    );
};

const getDocByName = async (type, name, orgId, apiId, t) => {
    const exec = t || db;
    return exec.queryOne(
        `SELECT c.* FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid = ? AND c.type = ? AND c.file_name = ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [apiId, type, name, orgId, getPortalId()]
    );
};

/**
 * Per-type file name lists, one row per `type` with a `file_names` array —
 * `file_name` is text, so aggregating it as a delimited string (then splitting)
 * is safe on every dialect. postgres uses ARRAY_AGG directly; sqlite/mssql
 * concat with a separator unlikely to appear in a file name and split it back.
 */
const getDocTypes = async (orgId, apiId) => {
    const dialect = db.getDialect();
    const whereSql = 'c.api_uuid = ? AND (c.type LIKE ? OR c.type LIKE ?) AND m.org_uuid = ? AND m.portal_id = ?';
    const params = [apiId, 'DOC_%', constants.DOC_TYPES.API_DEFINITION, orgId, getPortalId()];

    if (dialect === 'postgres') {
        return db.query(
            `SELECT c.type AS type, ARRAY_AGG(c.file_name) AS file_names
             FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
             WHERE ${whereSql} GROUP BY c.type`,
            params
        );
    }

    const aggFn = dialect === 'mssql' ? 'STRING_AGG' : 'GROUP_CONCAT';
    const rows = await db.query(
        `SELECT c.type AS type, ${aggFn}(c.file_name, '|||') AS file_names
         FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE ${whereSql} GROUP BY c.type`,
        params
    );
    for (const row of rows) {
        row.file_names = row.file_names ? row.file_names.split('|||') : [];
    }
    return rows;
};

/**
 * Per-type { file_names, api_files } groups. file_content is BLOB/BYTEA — never
 * delimiter-concatenate binary data, so the sqlite/mssql path fetches flat rows
 * and groups them in app code instead of using GROUP_CONCAT/STRING_AGG. postgres
 * can aggregate both columns directly since ARRAY_AGG produces a real array,
 * not a concatenated string.
 */
const getDocs = async (orgId, apiId) => {
    const dialect = db.getDialect();
    const whereSql = 'c.api_uuid = ? AND (c.type LIKE ? OR c.file_name LIKE ?) AND m.org_uuid = ? AND m.portal_id = ?';
    const params = [apiId, 'DOC_%', 'LINK_%', orgId, getPortalId()];

    if (dialect === 'postgres') {
        return db.query(
            `SELECT c.type AS type,
                    ARRAY_AGG(c.file_name) AS file_names,
                    ARRAY_AGG(c.file_content) AS api_files
             FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
             WHERE ${whereSql} GROUP BY c.type`,
            params
        );
    }

    const rows = await db.query(
        `SELECT c.type AS type, c.file_name AS file_name, c.file_content AS file_content
         FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE ${whereSql}`,
        params
    );
    const grouped = groupBy(rows, 'type');
    return Array.from(grouped.entries()).map(([type, groupRows]) => ({
        type,
        file_names: groupRows.map((r) => r.file_name),
        api_files: groupRows.map((r) => r.file_content),
    }));
};

/** Same shape as getDocs, scoped to file_name LIKE 'LINK_%' only. */
const getDocLinks = async (orgId, apiId) => {
    const dialect = db.getDialect();
    const whereSql = "c.api_uuid = ? AND c.file_name LIKE ? AND m.org_uuid = ? AND m.portal_id = ?";
    const params = [apiId, 'LINK_%', orgId, getPortalId()];

    if (dialect === 'postgres') {
        return db.query(
            `SELECT c.type AS type,
                    ARRAY_AGG(c.file_name) AS file_names,
                    ARRAY_AGG(c.file_content) AS api_files
             FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
             WHERE ${whereSql} GROUP BY c.type`,
            params
        );
    }

    const rows = await db.query(
        `SELECT c.type AS type, c.file_name AS file_name, c.file_content AS file_content
         FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE ${whereSql}`,
        params
    );
    const grouped = groupBy(rows, 'type');
    return Array.from(grouped.entries()).map(([type, groupRows]) => ({
        type,
        file_names: groupRows.map((r) => r.file_name),
        api_files: groupRows.map((r) => r.file_content),
    }));
};

const listDocNames = async (orgId, apiId) => {
    const rows = await db.query(
        `SELECT c.file_name AS file_name
         FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid = ? AND c.type LIKE ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [apiId, `${constants.DOC_TYPES.DOC_ID}%`, orgId, getPortalId()]
    );
    return rows.map((r) => r.file_name);
};

const listDocNamesForApis = async (orgId, apiIds) => {
    const docNamesByApiId = {};
    for (const apiId of apiIds) docNamesByApiId[apiId] = [];
    if (apiIds.length === 0) return docNamesByApiId;

    const placeholders = apiIds.map(() => '?').join(', ');
    const rows = await db.query(
        `SELECT c.file_name AS file_name, c.type AS type, c.api_uuid AS api_uuid
         FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid IN (${placeholders}) AND c.type LIKE ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [...apiIds, `${constants.DOC_TYPES.DOC_ID}%`, orgId, getPortalId()]
    );
    for (const row of rows) {
        docNamesByApiId[row.api_uuid].push({ name: row.file_name, type: row.type });
    }
    return docNamesByApiId;
};

const listThumbnailNamesForApis = async (orgId, apiIds) => {
    const thumbnailByApiId = {};
    if (apiIds.length === 0) return thumbnailByApiId;

    const placeholders = apiIds.map(() => '?').join(', ');
    const rows = await db.query(
        `SELECT c.file_name AS file_name, c.api_uuid AS api_uuid
         FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid IN (${placeholders}) AND c.type = ? AND c.lookup_key = ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [...apiIds, constants.DOC_TYPES.IMAGES, constants.API_ICON, orgId, getPortalId()]
    );
    for (const row of rows) {
        thumbnailByApiId[row.api_uuid] = row.file_name;
    }
    return thumbnailByApiId;
};

const deleteByFileName = async (fileName, orgId, apiId, t) => {
    const exec = t || db;
    // Scope to document rows only (type LIKE 'DOC_%'), matching listDocNames. Without this,
    // a non-doc row (image, spec) that happens to share the file_name would also be deleted.
    const contentsToDelete = await exec.query(
        `SELECT c.* FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.file_name = ? AND c.api_uuid = ? AND c.type LIKE ? AND m.org_uuid = ? AND m.portal_id = ?`,
        [fileName, apiId, `${constants.DOC_TYPES.DOC_ID}%`, orgId, getPortalId()]
    );
    for (const content of contentsToDelete) {
        await exec.execute(
            `DELETE FROM ${CONTENT_TABLE} WHERE api_uuid = ? AND file_name = ? AND type = ? AND portal_id = ?`,
            [apiId, content.file_name, content.type, content.portal_id]
        );
    }
};

// An agent has at most one row of each of these types.
const AGENT_DEFINITION_TYPES = [
    constants.DOC_TYPES.AGENT_CARD,
    constants.DOC_TYPES.API_DEFINITION,
    constants.DOC_TYPES.AGENT_EVENT_DEFINITION,
    constants.DOC_TYPES.AGENT_LOCAL_DEFINITION,
];

// `withContent: false` returns only the type and file name.
const listAgentDefinitions = async (orgId, apiId, t, { types = AGENT_DEFINITION_TYPES, withContent = true } = {}) => {
    const exec = t || db;
    const wanted = types.filter((type) => AGENT_DEFINITION_TYPES.includes(type));
    if (!wanted.length) {
        return [];
    }
    const columns = withContent ? 'c.*' : 'c.type, c.file_name';
    return exec.query(
        `SELECT ${columns} FROM ${CONTENT_TABLE} c JOIN ${API_METADATA_TABLE} m ON c.api_uuid = m.uuid AND c.portal_id = m.portal_id
         WHERE c.api_uuid = ? AND c.type IN (${wanted.map(() => '?').join(', ')}) AND m.org_uuid = ? AND m.portal_id = ?`,
        [apiId, ...wanted, orgId, getPortalId()]
    );
};

module.exports = {
    store,
    listAgentDefinitions,
    storeMany,
    upsertMany,
    get,
    getByType,
    getByKey,
    deleteByKey,
    upsert,
    update,
    delete: deleteFile,
    deleteAll,
    deleteAllContent,
    findExisting,
    getDoc,
    getDocByName,
    getDocTypes,
    getDocs,
    getDocLinks,
    listDocNames,
    listDocNamesForApis,
    listThumbnailNamesForApis,
    deleteByFileName,
};
