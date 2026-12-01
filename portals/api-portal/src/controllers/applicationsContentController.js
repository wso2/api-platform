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
 
const { renderTemplate, renderGivenTemplate, loadLayoutFromAPI, resolveActor, pageErrorStatus } = require('../utils/util');
const { config } = require('../config/configLoader');
const logger = require('../config/logger');
const constants = require('../utils/constants');
const path = require('path');
const fs = require('fs');
const orgDao = require('../dao/organizationDao');
const appDao = require('../dao/applicationDao');
const { ApplicationDTO } = require('../dto/applicationDto');
const sampleApiLoader = require('../utils/sampleApiLoader');
const kmDao = require('../dao/keyManagerDao');
const adminService = require('../services/adminService');
const apiKeyService = require('../services/apiKeyService');
const oauth2KeyDao = require('../dao/oauth2ConsumerKeyDao');
const keyAppMappingDao = require('../dao/oauth2KeyAppMappingDao');
const kmRegistry = require('../services/keyManagerRegistry');
const { CustomError } = require('../utils/errors/customErrors');

const orgIDValue = async (orgName) => {
    const organization = await orgDao.get(orgName);
    return organization.uuid;
}

const templateResponseValue = async (pageName) => {
    const completeTemplatePath = path.join(require.main.filename, '..', 'pages', pageName, 'page.hbs');
    return fs.readFileSync(completeTemplatePath, constants.CHARSET_UTF8);
}

const buildProfile = (req) => {
    if (!req?.user) {
        return null;
    }
    return {
        imageURL: req.user.imageURL,
        firstName: req.user.firstName,
        lastName: req.user.lastName,
        email: req.user.email,
        isAdmin: req.user.isAdmin && !req.foreignOrgSession,
    };
};

/**
 * Shared data loader for the application page.
 */
const loadApplicationData = async (req, orgName, applicationHandle, viewName) => {
    const orgId = await orgIDValue(orgName);

    const userId = req[constants.USER_ID]
    const appRecord = await appDao.getId(orgId, userId, applicationHandle);
    if (!appRecord) {
        throw new CustomError(404, "Records Not Found", 'Application not found');
    }
    const applicationId = appRecord.uuid;
    const applicationList = await adminService.getApplicationKeyMap(orgId, applicationId, userId);

    let applicationKeyList;
    if (Array.isArray(applicationList.appKeyMappings) && applicationList.appKeyMappings.length > 0) {
        try {
            const localMappings = await appDao.getKeyMappings(orgId, applicationId);
            const keyList = [];
            for (const mapping of localMappings) {
                if (mapping.as_client_id && mapping.km_uuid) {
                    try {
                        const km = await kmDao.get(orgId, mapping.km_uuid);
                        keyList.push({
                            keyManager: km.handle,
                            consumerKey: mapping.as_client_id,
                            keyMappingId: mapping.uuid,
                            keyType: mapping.type || constants.KEY_TYPE.PRODUCTION,
                        });
                    } catch (mappingErr) {
                        logger.warn('Skipping key mapping due to error', {
                            mappingId: mapping.uuid, error: mappingErr.message
                        });
                    }
                }
            }
            if (keyList.length) {
                applicationKeyList = { list: keyList };
            }
        } catch (keyError) {
            logger.warn('Failed to build application keys from local DB', {
                error: keyError.message, stack: keyError.stack
            });
        }
    }

    let kMmetaData = [];
    try {
        const dbKeyManagers = await kmDao.listEnabled(orgId);
        for (const km of dbKeyManagers) {
            kMmetaData.push({
                id: km.handle,
                name: km.display_name,
                enabled: true,
                tokenEndpoint: km.token_endpoint,
            });
        }
    } catch (kmError) {
        logger.warn('Failed to fetch key managers from DB', { error: kmError.message });
    }

    let productionKeys = [];
    let sandboxKeys = [];

    applicationKeyList?.list?.map(key => {
        let keyData = {
            keyManager: key.keyManager,
            consumerKey: key.consumerKey,
            keyMappingId: key.keyMappingId,
            keyType: key.keyType,
            // This key set's own client id. Previously appKeyMappings[0].asClientId,
            // which stamped the first key manager's client id onto every key manager's
            // card once an organization had more than one.
            appRefId: key.consumerKey
        };
        if (key.keyType === constants.KEY_TYPE.PRODUCTION) {
            productionKeys.push(keyData);
        } else {
            sandboxKeys.push(keyData);
        }
        return keyData;
    }) || [];

    kMmetaData.forEach(keyManager => {
        productionKeys.forEach(productionKey => {
            if (productionKey.keyManager === keyManager.id) {
                keyManager.productionKeys = productionKey;
            }
        });
        sandboxKeys.forEach(sandboxKey => {
            if (sandboxKey.keyManager === keyManager.id) {
                keyManager.sandboxKeys = sandboxKey;
            }
        });
        // Build applicationKeys per keyManager with single objects (not arrays)
        keyManager.applicationKeys = [
            {
                keys: keyManager.productionKeys || {},
                keyType: 'PRODUCTION'
            },
            {
                keys: keyManager.sandboxKeys || {},
                keyType: 'SANDBOX'
            }
        ];
    });

    let subscriptionScopes = [];

    const profile = buildProfile(req);

    return {
        orgId,
        applicationId,
        applicationList,
        keyManagersMetadata: kMmetaData,
        productionKeys,
        sandboxKeys,
        subscriptionScopes,
        profile
    };
};

// ***** Load Applications *****

const loadApplications = async (req, res, next) => {

    const viewName = req.params.viewName;

    if (config.designMode?.enabled) {
        const templateContent = {
            applicationsMetadata: sampleApiLoader.loadApplications(),
            baseUrl: constants.ROUTE.BASE_PATH + constants.ROUTE.VIEWS_PATH + viewName,
            devMode: true,
        };
        const html = renderTemplate('../pages/applications/page.hbs', config.designMode.pathToLayout + 'layout/main.hbs', templateContent, true);
        return res.send(html);
    }

    const orgName = req.params.orgName;
    const orgDetails = await orgDao.get(orgName);
    let html, templateContent;
    try {
        const orgName = req.params.orgName;
        const orgId = await orgIDValue(orgName);
        const applications = await appDao.list(orgId, resolveActor(req))
        const metaData = applications.map(application => new ApplicationDTO(application));
        let profile = null;
        if (req.user) {
            profile = {
                imageURL: req.user.imageURL,
                firstName: req.user.firstName,
                lastName: req.user.lastName,
                email: req.user.email,
                isAdmin: req.user.isAdmin && !req.foreignOrgSession,
            }
        }

        templateContent = {
            orgId,
            applicationsMetadata: metaData,
            baseUrl: constants.ROUTE.BASE_PATH + '/' + orgName + constants.ROUTE.VIEWS_PATH + viewName,
            profile: req.isAuthenticated() ? profile : null,
        }
        const templateResponse = await templateResponseValue('applications');
        const layoutResponse = await loadLayoutFromAPI(orgId, viewName);
        if (layoutResponse === "") {
            html = renderTemplate('../pages/applications/page.hbs', "./src/defaultContent/" + 'layout/main.hbs', templateContent, true);
        } else {
            html = await renderGivenTemplate(templateResponse, layoutResponse, templateContent, orgId);
        }
    } catch (error) {
        logger.error("Error occurred while loading Applications", {
            orgName: orgName,
            error: error.message,
            stack: error.stack
        });
        error.status = pageErrorStatus(error);
        return next(error);
    }
    res.send(html);
}

// ***** Load Application *****

const loadApplication = async (req, res, next) => {
    let html, templateContent, metaData;
    const viewName = req.params.viewName;
    const orgName = req.params.orgName;
    const orgDetails = await orgDao.get(orgName);
    try {
        const applicationHandle = req.params.applicationId;
        const data = await loadApplicationData(req, orgName, applicationHandle, viewName);
        metaData = data.applicationList;
        const actor = resolveActor(req);
        const { associatedApiKeys, availableKeysByApi } = await loadApplicationApiKeysData(data.orgId, data.applicationId, actor);
        const { associatedOAuth2Keys, availableOAuth2Keys, oauth2KeysElsewhere } = await loadApplicationOAuth2KeysData(data.orgId, data.applicationId, actor);

        // productionKeys / sandboxKeys / applicationKeys / keyManagersMetadata /
        // subscriptionScopes fed the removed "Manage Keys" section and nothing else
        // on this page, so they are no longer passed to the template.
        templateContent = {
            orgId: data.orgId,
            applicationMetadata: metaData,
            baseUrl: constants.ROUTE.BASE_PATH + '/' + orgName + constants.ROUTE.VIEWS_PATH + viewName,
            profile: req.isAuthenticated() ? data.profile : null,
            associatedApiKeys,
            availableKeysByApi,
            associatedOAuth2Keys,
            availableOAuth2Keys,
            oauth2KeysElsewhere
        }
        const templateResponse = await templateResponseValue('application');
        const layoutResponse = await loadLayoutFromAPI(data.orgId, viewName);
        if (layoutResponse === "") {
            html = renderTemplate('../pages/application/page.hbs', "./src/defaultContent/" + 'layout/main.hbs', templateContent, true);
        } else {
            html = await renderGivenTemplate(templateResponse, layoutResponse, templateContent, data.orgId);
        }
    } catch (error) {
        logger.error("Error occurred while loading application", {
            orgName: orgName,
            applicationId: req?.params?.applicationId,
            error: error.message,
            stack: error.stack
        });
        if (Number(error?.statusCode) === 401) {
            const err = Object.assign(new Error(constants.ERROR_MESSAGE.COMMON_AUTH_ERROR_MESSAGE), { status: 401 });
            return next(err);
        } else {
            error.status = error.statusCode || error.status || 500;
            return next(error);
        }
    }
    res.send(html);
}

/**
 * Loads the keys currently associated with this app, plus a by-API grouping of keys
 * that could be associated instead (anything not already associated with this app).
 */
function formatApiDisplayName(apiMetadata, fallbackId) {
    if (!apiMetadata) return fallbackId;
    const namePart = [apiMetadata.name, apiMetadata.version].filter(Boolean).join(' ');
    return apiMetadata.handle ? `${namePart} (${apiMetadata.handle})` : namePart;
}

/**
 * The OAuth2 keys on this application, plus the caller's other keys that could be
 * associated instead.
 *
 * "Available" is only keys attached to nothing. Three kinds are left out: keys
 * already on THIS application, since associating one again is a no-op; keys whose
 * key type this application already holds, since the server refuses those with a
 * 409; and keys on ANOTHER application.
 *
 * That last one used to be offered, on the grounds that a key belongs to one
 * application so picking it here simply moves it. But detaching a live credential
 * from an application the caller is not even looking at is exactly the side
 * effect the 409 exists to prevent within one application — refusing it there and
 * performing it silently here was one rule pointing two ways. Moving a key is the
 * OAuth2 Keys page's job: that picker is key-centric, names the application the
 * key is on, and offers `— None —` to detach it. The modal hint here says so, so
 * a key missing from this list is explained rather than simply absent.
 */
async function loadApplicationOAuth2KeysData(orgId, applicationId, userId) {
    let associatedOAuth2Keys = [];
    let availableOAuth2Keys = [];
    // Counted, not listed: enough for the picker to explain an empty list without
    // naming applications this view has no other reason to load.
    let oauth2KeysElsewhere = 0;
    try {
        const names = new Map();
        try {
            for (const entry of await kmRegistry.list(orgId, { includeDisabled: true })) {
                names.set(entry.handle, entry.display_name || entry.handle);
            }
        } catch (kmError) {
            // Falls back to the raw handle below — the keys are the point here.
            logger.warn('Could not resolve key manager names for the application OAuth2 keys section', {
                error: kmError.message, orgId,
            });
        }

        const all = await oauth2KeyDao.listByCreator(orgId, userId);
        const appByKey = await keyAppMappingDao.getByKeys((all || []).map((k) => k.keyId));

        for (const key of all || []) {
            const on = appByKey.get(key.keyId);
            const row = {
                keyId: key.keyId,
                // Nullable, and blank on every key created before the column existed —
                // both surfaces below fall back to the consumer key rather than
                // rendering an empty label.
                name: key.name || '',
                // Stamped on the key at creation from its key manager. Carried here
                // so this listing marks a sandbox key the same way the OAuth2 Keys
                // page does — an application showing its keys without that
                // distinction is where a sandbox key gets attached by mistake.
                keyType: key.keyType || 'PRODUCTION',
                keyManagerName: names.get(key.keyManagerId) || key.keyManagerId,
                consumerKey: key.consumerKey,
                status: String(key.status || 'ACTIVE'),
            };
            if (on === applicationId) {
                associatedOAuth2Keys.push(row);
            } else if (!on) {
                // Attached to nothing, so it can be taken without detaching it from
                // anywhere. A key on another application is deliberately absent.
                availableOAuth2Keys.push(row);
            } else {
                oauth2KeysElsewhere += 1;
            }
        }

        // Filtered after the loop rather than inside it: a key's type is only
        // "taken" once every associated key has been seen, and the loop visits
        // them in no particular order.
        const takenTypes = new Set(associatedOAuth2Keys.map((k) => k.keyType));
        availableOAuth2Keys = availableOAuth2Keys.filter((k) => !takenTypes.has(k.keyType));
    } catch (error) {
        logger.warn('Failed to load OAuth2 keys for the application OAuth2 keys section', {
            orgId, applicationId, error: error.message,
        });
    }
    return { associatedOAuth2Keys, availableOAuth2Keys, oauth2KeysElsewhere };
}

/*
 * Where an API key's REST operations live: each artifact family has its own key
 * routes, and /apis does not match MCP servers or agents.
 */
function apiKeysResourceBase(apiMetadata) {
    if (apiMetadata?.type === constants.API_TYPE.MCP) return '/mcp-servers/';
    if (apiMetadata?.type === constants.API_TYPE.AGENT) return '/agents/';
    return '/apis/';
}

async function loadApplicationApiKeysData(orgId, applicationId, userId) {
    let associatedApiKeys = [];
    let availableKeysByApi = [];
    try {
        const associated = await apiKeyService.list(orgId, { appId: applicationId });
        associatedApiKeys = associated.map((k) => ({
            keyId: k.uuid,
            id: k.handle,
            displayName: k.display_name,
            status: String(k.status || 'ACTIVE').toLowerCase(),
            apiId: k.api_metadata?.handle,
            apiName: formatApiDisplayName(k.api_metadata, k.api_uuid),
            resourceBase: apiKeysResourceBase(k.api_metadata)
        }));

        // Capped — this just populates a UI picker of the caller's own keys, not a full export of the org's keys.
        const allKeys = await apiKeyService.list(orgId, { status: 'ACTIVE', createdBy: userId, limit: 200 });
        const byApi = new Map();
        allKeys.forEach((k) => {
            if (k.api_key_app_mapping?.app_uuid === applicationId) return;
            const apiId = k.api_metadata?.handle || k.api_uuid;
            const apiName = formatApiDisplayName(k.api_metadata, apiId);
            if (!byApi.has(apiId)) byApi.set(apiId, { apiId, apiName, resourceBase: apiKeysResourceBase(k.api_metadata), keys: [] });
            byApi.get(apiId).keys.push({ keyId: k.uuid, id: k.handle, displayName: k.display_name });
        });
        availableKeysByApi = Array.from(byApi.values());
    } catch (error) {
        logger.warn('Failed to load API keys for application API keys section', {
            orgId, applicationId, error: error.message
        });
    }
    return { associatedApiKeys, availableKeysByApi };
}

module.exports = {
    loadApplications,
    loadApplication,
};
