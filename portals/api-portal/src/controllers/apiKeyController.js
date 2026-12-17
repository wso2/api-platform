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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
const apiKeyService = require('../services/apiKeyService');
const apiKeyDao = require('../dao/apiKeyDao');
const applicationDao = require('../dao/applicationDao');
const apiDao = require('../dao/apiDao');
const userIdpReferenceDao = require('../dao/userIdpReferenceDao');
const logger = require('../config/logger');
const { logUserAction } = require('../middlewares/auditLogger');
const util = require('../utils/util');
const constants = require('../utils/constants');

function errorStatus(err) {
    return err.status || 500;
}

/**
 * Normalizes an optional id-like field the same way apiId is handled: absent/empty is
 * fine (no filter/association), but if present it must be a non-empty string.
 */
function normalizeOptionalId(value) {
    if (value === undefined || value === null || value === '') return { ok: true, value: undefined };
    if (typeof value !== 'string' || !value.trim()) return { ok: false };
    return { ok: true, value: value.trim() };
}

/**
 * Resolves a handle to its uuid, scoped by the resource family the caller is on:
 * `/apis` excludes every type with its own family (MCP servers, agents); a family's
 * own key handlers (such as `/mcp-servers`) set `req.__forceApiType` and match only
 * their own type.
 */
async function resolveApiId(orgId, apiHandle, req) {
    return constants.DEDICATED_FAMILY_TYPES.includes(req?.__forceApiType)
        ? apiDao.getIdByType(orgId, apiHandle, req.__forceApiType)
        : apiDao.getIdExcludingType(orgId, apiHandle, constants.DEDICATED_FAMILY_TYPES);
}

// What a missing artifact is called: "Agent" on the /agents key routes, as on the rest of /agents.
const notFoundMessage = (req) => `${req?.__forceApiType === constants.API_TYPE.AGENT ? 'Agent' : 'API'} not found`;

async function resolveApiIdOrRespond(orgId, apiHandle, res, req) {
    const apiId = await resolveApiId(orgId, apiHandle, req);
    if (!apiId) {
        util.sendError(res, 404, 'Not Found', { errors: [{ message: notFoundMessage(req) }] });
        return null;
    }
    return apiId;
}

// Platform API's API key webhook does not accept WebSub APIs, so a key generated for one
// would be returned to the user but never reach the gateway. Refuse it up front; listing
// and revoking existing keys stay available.
async function rejectIfWebSubOrRespond(orgId, apiHandle, res) {
    const webSubId = await apiDao.getIdByType(orgId, apiHandle, constants.API_TYPE.WEBSUB);
    if (webSubId) {
        util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'API keys are not supported for WebSub APIs' }] });
        return true;
    }
    return false;
}

// Returns undefined when no handle was given, null when the handle didn't resolve, or the uuid.
async function resolveAppId(orgId, userId, appHandle) {
    if (!appHandle) return undefined;
    const app = await applicationDao.getId(orgId, userId, appHandle);
    return app ? app.uuid : null;
}

// Resolves an API key's handle (as sent in `keyId` in request bodies) to its uuid, scoped to
// apiId and to the calling user.
async function resolveKeyId(orgId, apiId, keyHandle, createdBy) {
    return apiKeyDao.getIdByHandle(orgId, apiId, keyHandle, createdBy);
}

async function resolveKeyIdOrRespond(orgId, apiId, keyHandle, res, req) {
    const keyId = await resolveKeyId(orgId, apiId, keyHandle, util.resolveActor(req));
    if (!keyId) {
        util.sendError(res, 404, 'Not Found', { errors: [{ message: 'API key not found' }] });
        return null;
    }
    return keyId;
}

function mapKey(k, audit) {
    const app = k.api_key_app_mapping?.application;
    return {
        id: k.handle,
        displayName: k.display_name,
        status: k.status,
        expiresAt: k.expires_at,
        createdAt: k.created_at,
        revokedAt: k.revoked_at || undefined,
        apiId: k.api_metadata?.handle || k.api_uuid,
        appId: app ? app.handle : null,
        appDisplayName: app ? app.display_name : null,
        ...audit,
    };
}

async function mapKeysWithAudit(keys) {
    const auditList = await userIdpReferenceDao.buildListAuditFields(keys);
    return keys.map((k, i) => mapKey(k, auditList[i]));
}

/**
 * POST /api/v0.9/apis/:apiId/api-keys/generate
 * Body: { id, displayName?, expiresAt?, subscriptionId?, appId? }
 */
async function generateApiKey(req, res) {
    const orgId = req.orgId;
    const apiHandle = req.params.apiId;
    const { id, displayName, expiresAt, subscriptionId, appId: appHandle } = req.body || {};

    const appIdResult = normalizeOptionalId(appHandle);
    if (!appIdResult.ok) {
        return util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'appId must be a non-empty string' }] });
    }

    try {
        const apiId = await resolveApiIdOrRespond(orgId, apiHandle, res, req);
        if (!apiId) return;
        if (await rejectIfWebSubOrRespond(orgId, apiHandle, res)) return;
        const appId = await resolveAppId(orgId, util.resolveActor(req), appIdResult.value);
        if (appIdResult.value && !appId) {
            return util.sendError(res, 404, 'Not Found', { errors: [{ message: 'Application not found' }] });
        }
        const result = await apiKeyService.generate({
            orgId, apiId, subscriptionId, appId, handle: id, displayName, expiresAt,
            actor: util.resolveActor(req), userToken: req.user?.accessToken,
        });
        logUserAction('API_KEY_GENERATED', req, { orgId, apiId: apiHandle, keyId: result.keyId, resourceUuid: result.keyId, resourceType: 'api_key' });
        const { keyId: _uuid, ...body } = result;
        return res.status(201).json(body);
    } catch (err) {
        logger.error('Failed to generate API key', { error: err.message, orgId, apiId: apiHandle });
        return util.sendError(res, errorStatus(err), 'Failed to generate API key');
    }
}

/**
 * GET /api/v0.9/apis/:apiId/api-keys
 * Query: subscriptionId (optional), status (optional), appId (optional)
 */
async function listApiKeys(req, res) {
    const orgId = req.orgId;
    const apiHandle = req.params.apiId;
    const { subscriptionId, status, appId: appHandle } = req.query;

    const appIdResult = normalizeOptionalId(appHandle);
    if (!appIdResult.ok) {
        return res.status(400).json({
            status: 'error', code: 'COMMON_VALIDATION_ERROR', message: 'Bad Request',
            errors: [{ field: 'appId', message: 'appId must be a non-empty string' }],
        });
    }
    if (status && !Object.values(constants.API_KEY_STATUS).includes(status)) {
        return res.status(400).json({
            status: 'error', code: 'COMMON_VALIDATION_ERROR', message: 'Bad Request',
            errors: [{ field: 'status', message: `status must be one of: ${Object.values(constants.API_KEY_STATUS).join(', ')}` }],
        });
    }

    try {
        const apiId = await resolveApiId(orgId, apiHandle, req);
        if (!apiId) {
            return res.status(404).json({
                status: 'error', code: 'RESOURCE_NOT_FOUND', message: 'Not Found', errors: [{ field: 'apiId', message: notFoundMessage(req) }],
            });
        }
        const appId = await resolveAppId(orgId, util.resolveActor(req), appIdResult.value);
        if (appIdResult.value && !appId) {
            return res.status(404).json({
                status: 'error', code: 'RESOURCE_NOT_FOUND', message: 'Not Found', errors: [{ field: 'appId', message: 'Application not found' }],
            });
        }
        const keys = await apiKeyService.list(orgId, {
            apiId,
            subscriptionId: subscriptionId || undefined,
            appId,
            status: status || undefined,
            createdBy: util.resolveActor(req),
        });
        const mapped = await mapKeysWithAudit(keys);
        return res.status(200).json(util.toPaginatedList(mapped, req));
    } catch (err) {
        logger.error('Failed to list API keys', { error: err.message, orgId });
        return res.status(errorStatus(err)).json({
            status: 'error',
            code: 'INTERNAL_SERVER_ERROR',
            message: 'Failed to list API keys',
            errors: [],
        });
    }
}

/**
 * GET /api/v0.9/api-keys
 * Lists every API key created by the authenticated user across all APIs in the org.
 * Powers the API Portal's global "API Keys" page (client-rendered). Each item
 * carries the owning API's name/version/type in addition to the standard metadata so
 * the page can render and link without a second call. Secret material is never returned.
 */
async function listAllApiKeys(req, res) {
    const orgId = req.orgId;
    const { status } = req.query;

    if (status && !Object.values(constants.API_KEY_STATUS).includes(status)) {
        return res.status(400).json({
            status: 'error', code: 'COMMON_VALIDATION_ERROR', message: 'Bad Request',
            errors: [{ field: 'status', message: `status must be one of: ${Object.values(constants.API_KEY_STATUS).join(', ')}` }],
        });
    }

    try {
        const keys = await apiKeyService.list(orgId, {
            status: status || undefined,
            createdBy: util.resolveActor(req),
        });
        const auditList = await userIdpReferenceDao.buildListAuditFields(keys);
        const mapped = keys.map((k, i) => {
            const m = mapKey(k, auditList[i]);
            return {
                ...m,
                apiName: k.api_metadata?.name || '',
                apiVersion: k.api_metadata?.version || '',
                apiType: k.api_metadata?.type || '',
            };
        });
        return res.status(200).json(util.toPaginatedList(mapped, req));
    } catch (err) {
        logger.error('Failed to list all API keys', { error: err.message, orgId });
        return util.sendError(res, errorStatus(err), 'Failed to list API keys');
    }
}

/**
 * POST /api/v0.9/apis/:apiId/api-keys/regenerate
 * Body: { keyId, expiresAt? } — keyId is the key's handle (the `id` returned by generate/list).
 */
async function regenerateApiKey(req, res) {
    const orgId = req.orgId;
    const apiHandle = req.params.apiId;
    const { keyId: keyHandle, expiresAt } = req.body || {};

    if (!keyHandle || typeof keyHandle !== 'string' || !keyHandle.trim()) {
        return util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'keyId is required' }] });
    }

    try {
        const apiId = await resolveApiIdOrRespond(orgId, apiHandle, res, req);
        if (!apiId) return;
        if (await rejectIfWebSubOrRespond(orgId, apiHandle, res)) return;
        const keyId = await resolveKeyIdOrRespond(orgId, apiId, keyHandle.trim(), res, req);
        if (!keyId) return;
        const result = await apiKeyService.regenerate({
            orgId, apiId, keyId, expiresAt, actor: util.resolveActor(req), userToken: req.user?.accessToken,
        });
        logUserAction('API_KEY_REGENERATED', req, { orgId, apiId: apiHandle, keyId, resourceUuid: keyId, resourceType: 'api_key' });
        const { keyId: _uuid, ...body } = result;
        return res.status(200).json(body);
    } catch (err) {
        logger.error('Failed to regenerate API key', { error: err.message, orgId, apiId: apiHandle, keyHandle });
        return util.sendError(res, errorStatus(err), 'Failed to regenerate API key');
    }
}

/**
 * POST /api/v0.9/apis/:apiId/api-keys/revoke
 * Body: { keyId } — keyId is the key's handle (the `id` returned by generate/list).
 */
async function revokeApiKey(req, res) {
    const orgId = req.orgId;
    const apiHandle = req.params.apiId;
    const { keyId: keyHandle } = req.body || {};

    if (!keyHandle || typeof keyHandle !== 'string' || !keyHandle.trim()) {
        return util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'keyId is required' }] });
    }

    try {
        const apiId = await resolveApiIdOrRespond(orgId, apiHandle, res, req);
        if (!apiId) return;
        const keyId = await resolveKeyIdOrRespond(orgId, apiId, keyHandle.trim(), res, req);
        if (!keyId) return;
        await apiKeyService.revoke({ orgId, apiId, keyId, actor: util.resolveActor(req), userToken: req.user?.accessToken });
        logUserAction('API_KEY_REVOKED', req, { orgId, apiId: apiHandle, keyId, resourceUuid: keyId, resourceType: 'api_key' });
        return res.status(204).send();
    } catch (err) {
        logger.error('Failed to revoke API key', { error: err.message, orgId, apiId: apiHandle, keyHandle });
        return util.sendError(res, errorStatus(err), 'Failed to revoke API key');
    }
}

/**
 * POST /api/v0.9/apis/:apiId/api-keys/associate
 * Body: { keyId, appId } — keyId is the key's handle (the `id` returned by generate/list).
 */
async function associateApiKeyApplication(req, res) {
    const orgId = req.orgId;
    const apiHandle = req.params.apiId;
    const { keyId: keyHandle, appId: appHandle } = req.body || {};

    if (!keyHandle || typeof keyHandle !== 'string' || !keyHandle.trim()) {
        return util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'keyId is required' }] });
    }
    if (!appHandle || typeof appHandle !== 'string' || !appHandle.trim()) {
        return util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'appId is required' }] });
    }

    try {
        const apiId = await resolveApiIdOrRespond(orgId, apiHandle, res, req);
        if (!apiId) return;
        const keyId = await resolveKeyIdOrRespond(orgId, apiId, keyHandle.trim(), res, req);
        if (!keyId) return;
        const appId = await resolveAppId(orgId, util.resolveActor(req), appHandle.trim());
        if (!appId) {
            return util.sendError(res, 404, 'Not Found', { errors: [{ message: 'Application not found' }] });
        }
        const result = await apiKeyService.associateApplication({
            orgId, apiId, keyId, appId, actor: util.resolveActor(req),
        });
        logUserAction('API_KEY_APP_ASSOCIATED', req, { orgId, apiId: apiHandle, keyId, appId: appHandle, resourceUuid: keyId, resourceType: 'api_key' });
        const { keyId: _uuid, ...body } = result;
        return res.status(200).json(body);
    } catch (err) {
        logger.error('Failed to associate application with API key', { error: err.message, orgId, apiId: apiHandle, keyHandle });
        return util.sendError(res, errorStatus(err), 'Failed to associate application with API key');
    }
}

/**
 * POST /api/v0.9/apis/:apiId/api-keys/dissociate
 * Body: { keyId } — keyId is the key's handle (the `id` returned by generate/list).
 */
async function removeApiKeyApplication(req, res) {
    const orgId = req.orgId;
    const apiHandle = req.params.apiId;
    const { keyId: keyHandle } = req.body || {};

    if (!keyHandle || typeof keyHandle !== 'string' || !keyHandle.trim()) {
        return util.sendError(res, 400, 'Bad Request', { errors: [{ message: 'keyId is required' }] });
    }

    try {
        const apiId = await resolveApiIdOrRespond(orgId, apiHandle, res, req);
        if (!apiId) return;
        const keyId = await resolveKeyIdOrRespond(orgId, apiId, keyHandle.trim(), res, req);
        if (!keyId) return;
        await apiKeyService.removeApplicationAssociation({ orgId, apiId, keyId, actor: util.resolveActor(req) });
        logUserAction('API_KEY_APP_DISASSOCIATED', req, { orgId, apiId: apiHandle, keyId, resourceUuid: keyId, resourceType: 'api_key' });
        return res.status(204).send();
    } catch (err) {
        logger.error('Failed to remove application association from API key', { error: err.message, orgId, apiId: apiHandle, keyHandle });
        return util.sendError(res, errorStatus(err), 'Failed to remove application association from API key');
    }
}

/**
 * GET /api/v0.9/applications/:applicationId/api-keys
 * Lists all API keys (across every API) currently associated with an app.
 */
async function listApplicationApiKeys(req, res) {
    const orgId = req.orgId;
    const { applicationId: applicationHandle } = req.params;

    try {
        const appRecord = await applicationDao.getId(orgId, util.resolveActor(req), applicationHandle);
        if (!appRecord) {
            return util.sendError(res, 404, 'Application not found');
        }
        const applicationId = appRecord.uuid;
        const keys = await apiKeyService.list(orgId, { appId: applicationId });
        return res.status(200).json(util.toPaginatedList(await mapKeysWithAudit(keys), req));
    } catch (err) {
        logger.error('Failed to list application API keys', { error: err.message, orgId, applicationId: applicationHandle });
        return res.status(errorStatus(err)).json({
            status: 'error',
            code: 'INTERNAL_SERVER_ERROR',
            message: 'Failed to list application API keys',
            errors: [],
        });
    }
}

module.exports = {
    generateApiKey, listApiKeys, listAllApiKeys, regenerateApiKey, revokeApiKey,
    associateApiKeyApplication, removeApiKeyApplication, listApplicationApiKeys
};
