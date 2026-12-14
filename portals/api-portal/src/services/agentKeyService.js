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

'use strict';

const db = require('../db/driver');
const oauth2KeyDao = require('../dao/oauth2ConsumerKeyDao');
const keyAgentMappingDao = require('../dao/oauth2KeyAgentMappingDao');
const keyAppMappingDao = require('../dao/oauth2KeyAppMappingDao');
const applicationDao = require('../dao/applicationDao');
const constants = require('../utils/constants');
const util = require('../utils/util');
const logger = require('../config/logger');
const { logUserAction } = require('../middlewares/auditLogger');
const kmRegistry = require('./keyManagerRegistry');
const agentKeys = require('./agentKeys');
const oauth2KeyService = require('./oauth2KeyService');

const { forAgentKeys } = oauth2KeyService;

const { toDetailDto, sendKeyManagerError, effectiveMetadata } = forAgentKeys;
const { SUBJECT } = agentKeys;

const AGENT_KEY_NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/;
const MAX_LINK_NAME_LENGTH = 255;
const AGENT_KEY_PROPERTIES = Object.freeze(['client_name', 'grant_types', 'redirect_uris']);

async function _agentKeyManager(orgId, keyManagerId) {
    const km = await kmRegistry.resolveDriver(orgId, keyManagerId);
    if (!km) return { error: [404, constants.ERROR_MESSAGE.KEY_MANAGER_NOT_FOUND] };
    if (!km.agentKeysEnabled()) {
        return { error: [400, 'This key manager does not issue keys for AI agents.'] };
    }
    return { km };
}

const MAX_REDIRECT_URIS = 10;
const MAX_URI_LENGTH = 2048;

// Client credentials is always included: Get token uses it.
function _checkAgentGrants(offered, properties) {
    const sent = properties.grant_types === undefined ? [] : properties.grant_types;
    if (!Array.isArray(sent) || sent.some((g) => typeof g !== 'string')) {
        return { error: '"grant_types" must be a list of grant type names.' };
    }
    // The driver adds refresh_token with authorization code, so a key read back and sent again carries it.
    const asked = sent.filter((g) => g !== 'refresh_token' || !sent.includes('authorization_code'));
    const permitted = offered.map((g) => g.value);
    const rejected = asked.filter((g) => !permitted.includes(g));
    if (rejected.length) {
        return { error: `"grant_types" does not accept: ${rejected.join(', ')}. Permitted here: ${permitted.join(', ')}.` };
    }
    const grants = ['client_credentials', ...new Set(asked.filter((g) => g !== 'client_credentials'))];

    const uris = properties.redirect_uris === undefined ? [] : properties.redirect_uris;
    if (!Array.isArray(uris) || uris.some((u) => typeof u !== 'string')) {
        return { error: '"redirect_uris" must be a list of URLs.' };
    }
    const needsCallback = grants.includes('authorization_code');
    if (needsCallback && !uris.length) {
        return { error: 'The authorization code grant needs at least one callback URL ("redirect_uris").' };
    }
    if (!needsCallback && uris.length) {
        return { error: 'Callback URLs ("redirect_uris") are used only with the authorization code grant.' };
    }
    if (uris.length > MAX_REDIRECT_URIS) {
        return { error: `Give at most ${MAX_REDIRECT_URIS} callback URLs.` };
    }
    for (const uri of uris) {
        let parsed;
        try {
            parsed = uri.length <= MAX_URI_LENGTH ? new URL(uri) : null;
        } catch {
            parsed = null;
        }
        if (!parsed || !['http:', 'https:'].includes(parsed.protocol) || uri.includes('#')) {
            return { error: 'Each callback URL must be an absolute http or https URL without a fragment.' };
        }
    }
    const forUsers = grants.some((g) => (offered.find((o) => o.value === g) || {}).forUsers === true);
    return { grants, redirectUris: uris, forUsers };
}

// Refresh tokens come with authorization code, unless the administrator's list leaves them out.
function _refreshTokensAllowed(metadata) {
    const grants = (metadata.properties || []).find((p) => p.name === 'grant_types');
    return !grants || !Array.isArray(grants.options) || grants.options.some((o) => o.value === 'refresh_token');
}

// On a key manager that records existing clients an agent key is linked, as an application key is imported there.
const createAgentKey = async (req, res) => {
    let linkKm = null;
    try {
        const km = await kmRegistry.resolveDriver(req.orgId, req.body.keyManagerId);
        if (agentKeys.isLinkKeyManager(km)) linkKm = km;
    } catch (error) {
        if (sendKeyManagerError(res, error, constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR,
            { orgId: req.orgId, keyManagerId: req.body.keyManagerId, operation: 'createAgent' })) {
            return undefined;
        }
        logger.error(constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR);
    }
    if (linkKm) return linkAgentKey(req, res, linkKm);
    return makeAgentKey(req, res);
};

const makeAgentKey = async (req, res) => {
    const orgId = req.orgId;
    const actor = util.resolveActor(req);
    const { keyManagerId } = req.body;
    const properties = req.body.properties && typeof req.body.properties === 'object' ? req.body.properties : {};
    const keyName = typeof properties.client_name === 'string' ? properties.client_name.trim() : '';
    try {
        const extra = Object.keys(properties).filter((k) => !AGENT_KEY_PROPERTIES.includes(k));
        if (extra.length) {
            return util.sendError(res, 400, `An AI agent key does not take: ${extra.join(', ')}. `
                + `It takes ${AGENT_KEY_PROPERTIES.join(', ')}.`);
        }
        if (!AGENT_KEY_NAME.test(keyName)) {
            return util.sendError(res, 400, 'Give the agent key a name of up to 63 letters, digits, dots, '
                + 'underscores or dashes, starting with a letter or digit.');
        }
        const { km, error } = await _agentKeyManager(orgId, keyManagerId);
        if (error) return util.sendError(res, error[0], error[1]);
        const metadata = await effectiveMetadata(orgId, km, keyManagerId);
        const offered = metadata.agentKeys;
        const checked = _checkAgentGrants((offered && offered.grantTypes) || [], properties);
        if (checked.error) return util.sendError(res, 400, checked.error);
        const actsForUsers = checked.forUsers;

        let created;
        try {
            created = await km.createAgent({
                name: keyName, description: `API Portal key ${keyName}`,
                grantTypes: checked.grants, redirectUris: checked.redirectUris,
                refreshTokens: _refreshTokensAllowed(metadata),
            });
        } catch (error) {
            // Agent names are unique across the identity server, so this is usually someone else's agent.
            if (error && error.publicReason === 'conflict') {
                return util.sendError(res, 409, `An agent named "${keyName}" already exists in the key manager. `
                    + 'Choose another name.');
            }
            throw error;
        }

        // Logged before the write, so an agent orphaned by a crash can still be found.
        logger.info('Agent created at the key manager; recording its key', {
            orgId, keyManagerId: km.id, agentId: created.agentId,
        });
        let record;
        try {
            record = await db.withTransaction(async () => {
                const row = await oauth2KeyDao.create({
                    orgId,
                    keyManagerId: km.id,
                    consumerKey: created.consumerKey,
                    name: keyName,
                    keyType: km.keyType || constants.KEY_TYPE.PRODUCTION,
                    createdBy: actor,
                    registration: null,
                });
                await keyAgentMappingDao.create(row.keyId, created.agentId, actor, actsForUsers);
                return row;
            });
        } catch (dbError) {
            logger.error('Failed to record a new agent key; deleting the agent at the key manager', {
                orgId, keyManagerId: km.id, agentId: created.agentId, error: dbError.message,
            });
            try {
                await km.deleteAgent(created.agentId);
            } catch (rollbackError) {
                logger.error('ORPHANED AGENT: created at the key manager, not recorded by the portal, and '
                    + 'could not be deleted. It must be deleted at the key manager by hand.', {
                    orgId, keyManagerId: km.id, agentId: created.agentId, rollbackError: rollbackError.message,
                });
            }
            throw dbError;
        }

        logUserAction('OAUTH2_KEY_CREATED', req, {
            orgId, keyId: record.keyId, keyManagerId: km.id, subjectType: SUBJECT.AGENT, agentId: created.agentId,
            actsForUsers, resourceUuid: record.keyId, resourceType: 'oauth2_key',
        });
        res.setHeader('Location', `${req.baseUrl}${req.path}/${encodeURIComponent(record.keyId)}`);
        const agent = { agentId: created.agentId, actsForUsers };
        const keyProperties = { client_name: keyName,
            grant_types: Array.isArray(created.grantTypes) ? created.grantTypes : checked.grants };
        if (checked.redirectUris.length) keyProperties.redirect_uris = checked.redirectUris;
        return res.status(201).json(toDetailDto(record, km, {
            secret: created.consumerSecret,
            properties: keyProperties,
            agent,
        }));
    } catch (error) {
        if (sendKeyManagerError(res, error, constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR,
            { orgId, keyManagerId, operation: 'createAgent' })) {
            return undefined;
        }
        logger.error(constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR);
    }
};

// Links an existing agent as an application key is imported: the same properties (client_name, consumerKey),
// the client ID recorded, nothing checked upstream.
const LINK_FIELD = /^[^\s]{1,255}$/;

const linkAgentKey = async (req, res, km) => {
    const orgId = req.orgId;
    const actor = util.resolveActor(req);
    const { keyManagerId } = req.body;
    const properties = req.body.properties && typeof req.body.properties === 'object' ? req.body.properties : {};
    try {
        const propertyError = oauth2KeyService._validateProperties(km.metadata(), properties);
        if (propertyError) return util.sendError(res, 400, propertyError);
        // Only a label in the portal, as for an imported application: nothing is sent to the key manager.
        const keyName = typeof properties.client_name === 'string' ? properties.client_name.trim() : '';
        if (!keyName || keyName.length > MAX_LINK_NAME_LENGTH) {
            return util.sendError(res, 400, `Give the linked agent key a name of up to ${MAX_LINK_NAME_LENGTH} characters.`);
        }
        const clientId = typeof properties.consumerKey === 'string' ? properties.consumerKey.trim() : '';
        if (!LINK_FIELD.test(clientId)) {
            return util.sendError(res, 400, 'Give the consumer key (client ID) of the agent\'s OAuth client ("consumerKey").');
        }
        if (!km.agentLinksEnabled()) {
            return util.sendError(res, 400, 'This key manager does not support AI agents.');
        }

        const held = await agentKeys.findByClient(orgId, clientId);
        if (held.some((h) => h.agentId)) {
            return util.sendError(res, 409, 'The portal created this agent, so its key is already here. '
                + 'Ask its owner, or generate a new agent key.');
        }
        for (const h of held) {
            if (await oauth2KeyDao.get(orgId, h.keyId, actor)) {
                return util.sendError(res, 409, 'You have already linked this agent.');
            }
        }

        // Unknown for a linked agent: nothing is read upstream.
        const actsForUsers = false;
        const record = await db.withTransaction(async () => {
            const row = await oauth2KeyDao.create({
                orgId,
                keyManagerId: km.id,
                consumerKey: clientId,
                name: keyName,
                keyType: km.keyType || constants.KEY_TYPE.PRODUCTION,
                createdBy: actor,
                registration: null,
            });
            await keyAgentMappingDao.create(row.keyId, null, actor, actsForUsers);
            return row;
        });

        logUserAction('OAUTH2_KEY_CREATED', req, {
            orgId, keyId: record.keyId, keyManagerId: km.id, subjectType: SUBJECT.AGENT,
            linked: true, resourceUuid: record.keyId, resourceType: 'oauth2_key',
        });
        res.setHeader('Location', `${req.baseUrl}${req.path}/${encodeURIComponent(record.keyId)}`);
        return res.status(201).json(toDetailDto(record, km, {
            properties: agentKeys.clientProperties(record),
            agent: { agentId: null, actsForUsers },
        }));
    } catch (error) {
        if (sendKeyManagerError(res, error, constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR,
            { orgId, keyManagerId, operation: 'linkAgent' })) {
            return undefined;
        }
        logger.error(constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.OAUTH2_KEY_CREATE_ERROR);
    }
};

const rotateOAuth2KeySecret = async (req, res) => {
    const orgId = req.orgId;
    const { keyId } = req.params;
    try {
        const actor = util.resolveActor(req);
        const record = await oauth2KeyDao.get(orgId, keyId, actor);
        if (!record) {
            return util.sendError(res, 404, constants.ERROR_MESSAGE.OAUTH2_KEY_NOT_FOUND);
        }
        const agent = await agentKeys.findByKey(keyId);
        if (!agent) {
            return util.sendError(res, 409, 'Only an AI agent key can have its secret rotated here.');
        }
        if (agentKeys.isLinked(agent)) {
            return util.sendError(res, 409, 'This agent was linked, not created by the portal: rotate its secret '
                + 'where it is managed.');
        }
        const km = await kmRegistry.resolveDriver(orgId, record.keyManagerId);
        if (!km) {
            return util.sendError(res, 409, constants.ERROR_MESSAGE.OAUTH2_KEY_OPERATION_UNSUPPORTED);
        }
        if (!km.agentKeysEnabled()) {
            return util.sendError(res, 409, constants.ERROR_MESSAGE.AGENT_KEYS_TURNED_OFF);
        }
        if (!km.agentKeys.rotate) {
            return util.sendError(res, 409, constants.ERROR_MESSAGE.OAUTH2_KEY_OPERATION_UNSUPPORTED);
        }
        const { consumerSecret, properties, revocationIncomplete } = await km.rotateAgentSecret(agent.agentId);
        logUserAction('OAUTH2_KEY_SECRET_ROTATED', req, {
            orgId, keyId, keyManagerId: km.id, subjectType: SUBJECT.AGENT, agentId: agent.agentId,
            resourceUuid: keyId, resourceType: 'oauth2_key',
        });
        if (revocationIncomplete) {
            logger.warn('Agent secret rotated, but the key manager did not revoke every token the old secret issued',
                { orgId, keyId, agentId: agent.agentId });
        }
        // The new secret is already in force: nothing after this may fail the response.
        const app = await keyAppMappingDao.getByKey(keyId)
            .then((appUuid) => (appUuid ? applicationDao.get(orgId, appUuid, actor) : null))
            .catch(() => null);
        // Grants read back decide whether the agent acts for users, as on GET; otherwise the stored flag.
        const shown = properties && Array.isArray(properties.grant_types)
            ? { ...agent, actsForUsers: agentKeys.actsForUsersWith(km, properties.grant_types) }
            : agent;
        return res.status(200).json(toDetailDto(record, km, {
            secret: consumerSecret,
            properties: properties || agentKeys.clientProperties(record),
            application: app ? { id: app.handle, displayName: app.display_name } : undefined,
            agent: shown,
        }));
    } catch (error) {
        if (sendKeyManagerError(res, error, constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR,
            { orgId, keyId, operation: 'rotateAgentSecret' })) {
            return undefined;
        }
        logger.error(constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR);
    }
};

// Changes an agent key's grants and callback URLs; its name, consumer key and secret stay.
async function updateAgentKey(req, res, record, agent) {
    const orgId = req.orgId;
    const { keyId } = req.params;
    const actor = util.resolveActor(req);
    const properties = req.body && req.body.properties && typeof req.body.properties === 'object'
        ? req.body.properties : {};
    try {
        const extra = Object.keys(properties).filter((k) => !AGENT_KEY_PROPERTIES.includes(k));
        if (extra.length) {
            return util.sendError(res, 400, `An AI agent key does not take: ${extra.join(', ')}. `
                + `It takes ${AGENT_KEY_PROPERTIES.join(', ')}.`);
        }
        if (properties.client_name !== undefined && String(properties.client_name).trim() !== (record.name || '')) {
            return util.sendError(res, 400, 'An agent key\'s name can\'t be changed: it is the agent\'s name in the '
                + 'key manager.');
        }
        if (agentKeys.isLinked(agent)) {
            return util.sendError(res, 409, 'This agent was linked, not created by the portal: change it where it is '
                + 'managed.');
        }
        const km = await kmRegistry.resolveDriver(orgId, record.keyManagerId);
        if (!km) {
            return util.sendError(res, 409, constants.ERROR_MESSAGE.OAUTH2_KEY_OPERATION_UNSUPPORTED);
        }
        if (!km.agentKeysEnabled()) {
            return util.sendError(res, 409, constants.ERROR_MESSAGE.AGENT_KEYS_TURNED_OFF);
        }
        const metadata = await effectiveMetadata(orgId, km, record.keyManagerId);
        const offered = metadata.agentKeys;
        if (!offered || !offered.update) {
            return util.sendError(res, 409, constants.ERROR_MESSAGE.OAUTH2_KEY_OPERATION_UNSUPPORTED);
        }
        const checked = _checkAgentGrants(offered.grantTypes || [], properties);
        if (checked.error) return util.sendError(res, 400, checked.error);

        const updated = await km.updateAgent(agent.agentId,
            { grantTypes: checked.grants, redirectUris: checked.redirectUris,
                refreshTokens: _refreshTokensAllowed(metadata) });
        // The change is made at the key manager: what follows must not fail the response. Written every time, so
        // an earlier failed or overtaken write doesn't stay; reading the key takes the flag from its live grants.
        await keyAgentMappingDao.setActsForUsers(keyId, checked.forUsers).catch((error) => {
            logger.warn('Agent key updated, but its on-behalf-of-users flag was not saved',
                { orgId, keyId, error: error.message });
        });
        logUserAction('OAUTH2_KEY_UPDATED', req, {
            orgId, keyId, keyManagerId: km.id, subjectType: SUBJECT.AGENT, agentId: agent.agentId,
            resourceUuid: keyId, resourceType: 'oauth2_key',
        });
        const app = await keyAppMappingDao.getByKey(keyId)
            .then((appUuid) => (appUuid ? applicationDao.get(orgId, appUuid, actor) : null))
            .catch(() => null);
        return res.status(200).json(toDetailDto(record, km, {
            properties: updated.properties,
            application: app ? { id: app.handle, displayName: app.display_name } : undefined,
            agent: { ...agent, actsForUsers: checked.forUsers },
        }));
    } catch (error) {
        if (sendKeyManagerError(res, error, constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR,
            { orgId, keyId, operation: 'updateAgent' })) {
            return undefined;
        }
        logger.error(constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR);
    }
}

// PUT /oauth2-keys/{keyId}: agent keys here, application keys in the OAuth2 keys service.
const updateOAuth2Key = async (req, res) => {
    try {
        const record = await oauth2KeyDao.get(req.orgId, req.params.keyId, util.resolveActor(req));
        const agent = record ? await agentKeys.findByKey(req.params.keyId) : null;
        if (!agent) return oauth2KeyService.updateOAuth2Key(req, res);
        return updateAgentKey(req, res, record, agent);
    } catch (error) {
        logger.error(constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR, { error });
        return util.sendError(res, 500, constants.ERROR_MESSAGE.OAUTH2_KEY_UPDATE_ERROR);
    }
};

module.exports = { createAgentKey, rotateOAuth2KeySecret, updateOAuth2Key };
