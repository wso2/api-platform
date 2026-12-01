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

const { renderTemplateWithView, resolveActor, pageErrorStatus } = require('../utils/util');
const logger = require('../config/logger');
const constants = require('../utils/constants');
const orgDao = require('../dao/organizationDao');
const oauth2KeyDao = require('../dao/oauth2ConsumerKeyDao');
const keyAppMappingDao = require('../dao/oauth2KeyAppMappingDao');
const applicationDao = require('../dao/applicationDao');
const agentKeys = require('../services/agentKeys');
const kmRegistry = require('../services/keyManagerRegistry');

const loadAgentKeys = async (req, res, next) => {
    const { orgName, viewName } = req.params;

    try {
        const orgDetails = await orgDao.get(orgName);
        const orgId = orgDetails.uuid;

        if (!req.user) {
            return res.redirect(`${constants.ROUTE.BASE_PATH}/${orgName}${constants.ROUTE.VIEWS_PATH}${viewName}/login`);
        }

        const keyManagerNames = new Map();
        const keyManagerEnabled = new Map();
        let canGenerate = false;
        let canLink = false;
        try {
            for (const km of await kmRegistry.list(orgId, { includeDisabled: true })) {
                keyManagerNames.set(km.handle, km.display_name || km.handle);
                keyManagerEnabled.set(km.handle, Boolean(km.enabled));
                if (km.enabled) {
                    const driver = await kmRegistry.resolveDriver(orgId, km.handle).catch(() => null);
                    canGenerate = canGenerate || Boolean(driver && driver.agentKeysEnabled && driver.agentKeysEnabled());
                    canLink = canLink || Boolean(driver && driver.agentLinksEnabled && driver.agentLinksEnabled());
                }
            }
        } catch (kmError) {
            logger.warn('Failed to resolve key managers for the agent keys page', { error: kmError.message, orgId });
        }

        let keys = [];
        let keysLoadError = false;
        let applications = [];
        try {
            const actor = resolveActor(req);
            const records = await oauth2KeyDao.listByCreator(orgId, actor);
            const agentByKey = await agentKeys.findByKeys((records || []).map((k) => k.keyId));
            const appByKey = await keyAppMappingDao.getByKeys((records || []).map((k) => k.keyId));
            const appNames = new Map();
            for (const appUuid of new Set(appByKey.values())) {
                const app = await applicationDao.get(orgId, appUuid, actor);
                if (app) appNames.set(appUuid, { id: app.handle, displayName: app.display_name });
            }
            const agentKmIds = (records || []).filter((k) => agentByKey.has(k.keyId)).map((k) => k.keyManagerId);
            const linking = await agentKeys.linkKeyManagerIds(orgId, agentKmIds);
            // What each key manager's driver can do to an existing agent.
            const abilities = new Map();
            for (const id of new Set(agentKmIds)) {
                const km = await kmRegistry.resolveDriver(orgId, id, { allowDisabled: true }).catch(() => null);
                abilities.set(id, km && km.agentKeysEnabled && km.agentKeysEnabled() ? km.agentKeys || {} : {});
            }
            keys = (records || []).filter((k) => agentByKey.has(k.keyId)).map((k) => {
                const agent = agentByKey.get(k.keyId);
                const app = appNames.get(appByKey.get(k.keyId));
                return {
                    keyId: k.keyId,
                    name: k.name || '',
                    keyType: k.keyType || 'PRODUCTION',
                    keyManagerId: k.keyManagerId,
                    keyManagerName: keyManagerNames.get(k.keyManagerId) || k.keyManagerId,
                    keyManagerEnabled: keyManagerEnabled.has(k.keyManagerId)
                        ? keyManagerEnabled.get(k.keyManagerId)
                        : true,
                    consumerKey: k.consumerKey,
                    agentId: agent.agentId,
                    actsForUsers: agent.actsForUsers,
                    linked: linking.has(k.keyManagerId),
                    canUpdate: Boolean(abilities.get(k.keyManagerId).update),
                    canRotate: Boolean(abilities.get(k.keyManagerId).rotate),
                    createdAt: k.createdAt,
                    applicationId: app ? app.id : '',
                    applicationName: app ? app.displayName : '',
                };
            });

            // Any key, app or agent, takes an application's slot for its key type.
            const takenByApp = new Map();
            for (const k of records || []) {
                const handle = (appNames.get(appByKey.get(k.keyId)) || {}).id;
                if (!handle) continue;
                if (!takenByApp.has(handle)) takenByApp.set(handle, []);
                takenByApp.get(handle).push(k.keyType || 'PRODUCTION');
            }
            applications = (await applicationDao.list(orgId, actor) || []).map((a) => ({
                id: a.handle,
                displayName: a.display_name,
                takenTypes: takenByApp.get(a.handle) || [],
            }));
        } catch (dbError) {
            keysLoadError = true;
            logger.warn('Failed to load agent keys', { error: dbError.message, orgId });
        }

        const templateContent = {
            baseUrl: constants.ROUTE.BASE_PATH + '/' + orgName + constants.ROUTE.VIEWS_PATH + viewName,
            profile: {
                firstName: req.user.firstName,
                lastName: req.user.lastName,
                email: req.user.email,
                imageURL: req.user.picture || req.user.imageURL || constants.DEFAULT_PROFILE_IMAGE_URL,
                isAdmin: req.user.isAdmin,
            },
            orgId,
            agentKeys: keys,
            canGenerate,
            canLink,
            applications,
            keysLoadError,
        };

        const html = await renderTemplateWithView('../pages/agent-keys/page.hbs',
            './src/defaultContent/layout/main.hbs', templateContent, true, orgId, viewName);
        return res.send(html);
    } catch (error) {
        logger.error('Error loading the agent keys page', { error: error.message, stack: error.stack, orgName });
        error.status = pageErrorStatus(error);
        return next(error);
    }
};

module.exports = { loadAgentKeys };
