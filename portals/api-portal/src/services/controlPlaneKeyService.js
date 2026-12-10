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
 * Control plane keys (docs/administer/control-plane-keys.md). An organization admin
 * creates a key group here and gives its key to a control plane (an AI Control Plane,
 * a Platform API), which sends it as `Authorization: SharedKey <key>`. The key decides
 * the organization those calls act in. A group holds one key, or two while it is being
 * rotated: rotating adds a key (both work), and once the control plane uses the new one
 * the admin removes the old one. A raw key is returned once, by the call that made it;
 * the portal keeps only its hash.
 */

const crypto = require('crypto');
const controlPlaneKeyDao = require('../dao/controlPlaneKeyDao');
const { ControlPlaneKeyGroupDTO } = require('../dto/controlPlaneKeyDto');
const userIdpReferenceDao = require('../dao/userIdpReferenceDao');
const { NotFoundError } = require('../utils/errors/customErrors');
const constants = require('../utils/constants');
const util = require('../utils/util');
const logger = require('../config/logger');
const { logUserAction } = require('../middlewares/auditLogger');

const MAX_DISPLAY_NAME_LENGTH = 255;

// One group per control plane is the intended use.
const MAX_GROUPS_PER_ORG = 10;

// The key in use and its replacement, during a rotation.
const MAX_KEYS_PER_GROUP = 2;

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
    return rows.map((row, i) => new ControlPlaneKeyGroupDTO(row, audits[i], names));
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
        return await toDto(await controlPlaneKeyDao.getGroup(orgId, groupId));
    } catch (error) {
        logger.warn('Issued a Portal Access Key but could not read its group back', { groupId, error: error.message });
        return { id: groupId, ...fallback };
    }
}

const createControlPlaneKeyGroup = async (req, res) => {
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
        const created = await controlPlaneKeyDao.createGroup(
            orgId, { displayName, rawKey }, util.resolveActor(req), MAX_GROUPS_PER_ORG);
        if (!created) {
            return util.sendError(res, 409,
                `This organization already has ${MAX_GROUPS_PER_ORG} Portal Access Keys. Delete one you no longer use first.`);
        }
        const { groupId, keyId } = created;
        logUserAction('CONTROL_PLANE_KEY_GROUP_CREATED', req, {
            orgId, keyId, resourceUuid: groupId, resourceType: 'control_plane_key_group',
        });
        const dto = await issuedGroupDto(orgId, groupId, { displayName });
        // The only time the raw key leaves the portal.
        return res.status(201).json({ ...dto, key: rawKey, keyId });
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_ORG_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_CREATE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_CREATE_ERROR);
    }
};

const getControlPlaneKeyGroups = async (req, res) => {
    try {
        const dtos = await toDtos(await controlPlaneKeyDao.listGroups(req.orgId));
        return res.status(200).json(util.toPaginatedList(dtos, req));
    } catch (error) {
        logger.error(constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_RETRIEVE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_RETRIEVE_ERROR);
    }
};

const getControlPlaneKeyGroup = async (req, res) => {
    try {
        const row = await controlPlaneKeyDao.getGroup(req.orgId, req.params.controlPlaneKeyGroupId);
        return res.status(200).json(await toDto(row));
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_RETRIEVE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_RETRIEVE_ERROR);
    }
};

const deleteControlPlaneKeyGroup = async (req, res) => {
    try {
        const orgId = req.orgId;
        const groupId = req.params.controlPlaneKeyGroupId;
        await controlPlaneKeyDao.deleteGroup(orgId, groupId);
        logUserAction('CONTROL_PLANE_KEY_GROUP_DELETED', req, {
            orgId, resourceUuid: groupId, resourceType: 'control_plane_key_group',
        });
        return res.status(204).send();
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_DELETE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_DELETE_ERROR);
    }
};

/** Rotation, step 1: add a second key to a group. Both keys work until one is removed. */
const addControlPlaneKey = async (req, res) => {
    try {
        const orgId = req.orgId;
        const groupId = req.params.controlPlaneKeyGroupId;
        const rawKey = generateKey();
        // Counted and written under a lock on the group, so two Rotates at once can't
        // leave three keys.
        const keyId = await controlPlaneKeyDao.addKey(
            orgId, groupId, rawKey, util.resolveActor(req), MAX_KEYS_PER_GROUP);
        if (!keyId) {
            const group = await controlPlaneKeyDao.getGroup(orgId, groupId);
            return util.sendError(res, 409,
                `"${group.display_name}" already has ${MAX_KEYS_PER_GROUP} keys. Remove the one the control plane no longer uses first.`);
        }
        logUserAction('CONTROL_PLANE_KEY_CREATED', req, {
            orgId, keyId, resourceUuid: keyId, resourceType: 'control_plane_key',
        });
        const dto = await issuedGroupDto(orgId, groupId, {});
        // The only time the raw key leaves the portal.
        return res.status(201).json({ ...dto, key: rawKey, keyId });
    } catch (error) {
        if (error instanceof NotFoundError) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND);
        }
        logger.error(constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_CREATE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_CREATE_ERROR);
    }
};

/**
 * Rotation, step 2: remove (revoke) one key of a group. The last key can't be removed:
 * a group without keys would be a name nothing can use; delete the group instead.
 */
const deleteControlPlaneKey = async (req, res) => {
    try {
        const orgId = req.orgId;
        const groupId = req.params.controlPlaneKeyGroupId;
        const keyId = req.params.controlPlaneKeyId;
        // Checked and removed under a lock on the group, so two removals at once can't
        // leave a group with no key.
        const removed = await controlPlaneKeyDao.deleteKey(orgId, groupId, keyId);
        if (!removed) {
            const group = await controlPlaneKeyDao.getGroup(orgId, groupId);
            return util.sendError(res, 409,
                `This is the only key of "${group.display_name}". Delete the Portal Access Key instead, or rotate it first.`);
        }
        logUserAction('CONTROL_PLANE_KEY_DELETED', req, {
            orgId, keyId, resourceUuid: keyId, resourceType: 'control_plane_key',
        });
        return res.status(204).send();
    } catch (error) {
        if (error instanceof NotFoundError) {
            const message = error.message === constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_NOT_FOUND
                ? constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_NOT_FOUND
                : constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_GROUP_NOT_FOUND;
            return util.sendError(res, 404, message);
        }
        logger.error(constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_DELETE_ERROR, { error: error.message });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.CONTROL_PLANE_KEY_DELETE_ERROR);
    }
};

/*
 * Lets a control plane check its connection: the portal answers 204 when the caller's key
 * (a Portal Access Key or the instance key from config.toml) is valid here. The auth
 * middleware has already verified the key; an unknown one never reaches this handler (401).
 */
const checkControlPlaneConnection = async (req, res) => res.status(204).send();

module.exports = {
    checkControlPlaneConnection,
    createControlPlaneKeyGroup,
    getControlPlaneKeyGroups,
    getControlPlaneKeyGroup,
    deleteControlPlaneKeyGroup,
    addControlPlaneKey,
    deleteControlPlaneKey,
    generateKey,
    toDtos,
    MAX_GROUPS_PER_ORG,
    MAX_KEYS_PER_GROUP,
};
