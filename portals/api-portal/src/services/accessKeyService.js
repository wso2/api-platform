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
 * Access Keys (docs/administer/access-keys.md). An organization admin
 * creates a key group here and gives its key to a control plane (an AI Control Plane,
 * a Platform API), which sends it as `Authorization: SharedKey <key>`. The key decides
 * the organization those calls act in. A group holds one key, or more while it is being
 * rotated (up to access_keys.max_keys_per_group): rotating adds a key, all of them
 * work, and once the control plane uses the new one the admin removes the old one. A raw key
 * is returned once, by the call that made it; the portal keeps only its hash.
 */

const crypto = require('crypto');
const accessKeyDao = require('../dao/accessKeyDao');
const { AccessKeyGroupDTO } = require('../dto/accessKeyDto');
const userIdpReferenceDao = require('../dao/userIdpReferenceDao');
const { NotFoundError } = require('../utils/errors/customErrors');
const { config } = require('../config/configLoader');
const constants = require('../utils/constants');
const util = require('../utils/util');
const logger = require('../config/logger');
const { logUserAction } = require('../middlewares/auditLogger');

const MAX_DISPLAY_NAME_LENGTH = 255;

// One group per control plane is the intended use.
const MAX_GROUPS_PER_ORG = 10;

/** How many keys a group may hold at once ([api_portal.access_keys] max_keys_per_group). */
const maxKeysPerGroup = () => config.accessKeys.maxKeysPerGroup;

/**
 * A new raw key: 32 random bytes as 64 lowercase hex characters, the same shape as the
 * instance key in config.toml, so control planes accept either.
 */
function generateKey() {
    return crypto.randomBytes(32).toString('hex');
}

/**
 * Groups as DTOs with who made them: the group's creator (audit fields) and each key's,
 * resolved to display names in one lookup.
 */
async function toDtos(rows) {
    const audits = await userIdpReferenceDao.buildListAuditFields(rows);
    const names = await userIdpReferenceDao.resolveDisplayNames(
        rows.flatMap((r) => (r.keys || []).map((k) => k.created_by)));
    return rows.map((row, i) => new AccessKeyGroupDTO(row, audits[i], names));
}

async function toDto(row) {
    const [dto] = await toDtos([row]);
    return dto;
}

/**
 * The group a key was just issued in, as a DTO for the 201. The key is already committed, so
 * this is best effort: if reading it back fails, the reply still carries the key, with the
 * group's id (and name when known) instead of the full group.
 */
async function issuedGroupDto(orgId, groupId, fallback) {
    try {
        return await toDto(await accessKeyDao.getGroup(orgId, groupId));
    } catch (error) {
        logger.warn('Issued an Access Key but could not read its group back', { groupId, error: error.message });
        return { id: groupId, ...fallback };
    }
}

const createAccessKey = async (req, res) => {
    try {
        const orgId = req.orgId;
        const body = (req.body && typeof req.body === 'object' && !Array.isArray(req.body)) ? req.body : {};
        const displayName = typeof body.displayName === 'string' ? body.displayName.trim() : '';
        if (!displayName) {
            return util.sendError(res, 400, 'displayName is required.');
        }
        if (displayName.length > MAX_DISPLAY_NAME_LENGTH) {
            return util.sendError(res, 400, `displayName must be at most ${MAX_DISPLAY_NAME_LENGTH} characters.`);
        }
        const rawKey = generateKey();
        // The limit is checked inside the creating transaction (dao.createGroup), so
        // creations racing in one organization can't pass it together.
        const created = await accessKeyDao.createGroup(
            orgId, { displayName, rawKey }, util.resolveActor(req), MAX_GROUPS_PER_ORG);
        if (!created) {
            return util.sendError(res, 409,
                `This organization already has ${MAX_GROUPS_PER_ORG} Access Keys. Delete one you no longer use first.`);
        }
        const { groupId, keyId } = created;
        logUserAction('ACCESS_KEY_GROUP_CREATED', req, {
            orgId, keyId, resourceUuid: groupId, resourceType: 'access_key_group',
        });
        const dto = await issuedGroupDto(orgId, groupId, { displayName });
        res.setHeader('Location', `${req.baseUrl}${req.path.replace(/\/$/, '')}/${encodeURIComponent(groupId)}`);
        // The only time the raw key leaves the portal.
        return res.status(201).json({ ...dto, key: rawKey, keyId });
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.ACCESS_KEY_ORG_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.ACCESS_KEY_CREATE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.ACCESS_KEY_CREATE_ERROR);
    }
};

const getAccessKeys = async (req, res) => {
    try {
        const dtos = await toDtos(await accessKeyDao.listGroups(req.orgId));
        return res.status(200).json(util.toPaginatedList(dtos, req));
    } catch (error) {
        logger.error(constants.ERROR_MESSAGE.ACCESS_KEY_RETRIEVE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.ACCESS_KEY_RETRIEVE_ERROR);
    }
};

const getAccessKey = async (req, res) => {
    try {
        const row = await accessKeyDao.getGroup(req.orgId, req.params.accessKeyId);
        return res.status(200).json(await toDto(row));
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.ACCESS_KEY_GROUP_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.ACCESS_KEY_RETRIEVE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.ACCESS_KEY_RETRIEVE_ERROR);
    }
};

const deleteAccessKey = async (req, res) => {
    try {
        const orgId = req.orgId;
        const groupId = req.params.accessKeyId;
        await accessKeyDao.deleteGroup(orgId, groupId);
        logUserAction('ACCESS_KEY_GROUP_DELETED', req, {
            orgId, resourceUuid: groupId, resourceType: 'access_key_group',
        });
        return res.status(204).send();
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.ACCESS_KEY_GROUP_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.ACCESS_KEY_DELETE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.ACCESS_KEY_DELETE_ERROR);
    }
};

/** Rotation, step 1: add a new key to a group. Every key of the group works until it is removed. */
const rotateAccessKey = async (req, res) => {
    try {
        const orgId = req.orgId;
        const groupId = req.params.accessKeyId;
        const rawKey = generateKey();
        // Counted and written under a lock on the group, so Rotates racing on one
        // group can't pass the limit together.
        const maxKeys = maxKeysPerGroup();
        const keyId = await accessKeyDao.addKey(
            orgId, groupId, rawKey, util.resolveActor(req), maxKeys);
        if (!keyId) {
            const group = await accessKeyDao.getGroup(orgId, groupId);
            return util.sendError(res, 409,
                `"${group.display_name}" already has ${maxKeys} keys, the most it can hold. Remove one the control plane no longer uses first.`,
                { code: 'ACCESS_KEY_ROTATION_LIMIT' });
        }
        logUserAction('ACCESS_KEY_CREATED', req, {
            orgId, keyId, resourceUuid: groupId, resourceType: 'access_key_group',
        });
        const dto = await issuedGroupDto(orgId, groupId, {});
        // A single key has no URL of its own: this is the Access Key it was added to.
        res.setHeader('Location', `${req.baseUrl}${req.path.replace(/\/rotate\/?$/, '')}`);
        // The only time the raw key leaves the portal.
        return res.status(201).json({ ...dto, key: rawKey, keyId });
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.ACCESS_KEY_GROUP_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.ACCESS_KEY_CREATE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.ACCESS_KEY_CREATE_ERROR);
    }
};

/**
 * Rotation, step 2: remove (revoke) one key of a group. The last key can't be removed:
 * a group without keys would be a name nothing can use; delete the group instead.
 */
const removeKeyFromAccessKey = async (req, res) => {
    try {
        const orgId = req.orgId;
        const groupId = req.params.accessKeyId;
        const keyId = req.params.keyId;
        // Checked and removed under a lock on the group, so two removals at once can't
        // leave a group with no key.
        const removed = await accessKeyDao.deleteKey(orgId, groupId, keyId);
        if (!removed) {
            const group = await accessKeyDao.getGroup(orgId, groupId);
            return util.sendError(res, 409,
                `This is the only key of "${group.display_name}". Delete the Access Key instead, or rotate it first.`);
        }
        logUserAction('ACCESS_KEY_DELETED', req, {
            orgId, keyId, resourceUuid: groupId, resourceType: 'access_key_group',
        });
        return res.status(204).send();
    } catch (error) {
        if (error instanceof NotFoundError) {
            const message = error.message === constants.ERROR_MESSAGE.ACCESS_KEY_NOT_FOUND
                ? constants.ERROR_MESSAGE.ACCESS_KEY_NOT_FOUND
                : constants.ERROR_MESSAGE.ACCESS_KEY_GROUP_NOT_FOUND;
            return util.sendError(res, 404, message);
        }
        logger.error(constants.ERROR_MESSAGE.ACCESS_KEY_DELETE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.ACCESS_KEY_DELETE_ERROR);
    }
};

module.exports = {
    createAccessKey,
    getAccessKeys,
    getAccessKey,
    deleteAccessKey,
    rotateAccessKey,
    removeKeyFromAccessKey,
    generateKey,
    toDtos,
    MAX_GROUPS_PER_ORG,
};
