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
 *
 * Tag: Agent Keys
 *
 * API keys for agents, as mcpServerKeysHandler does for MCP servers. New keys need the
 * agent to have subscription plans; existing keys stay manageable after the plans go.
 * Every operation answers 404 while agents are not enabled.
 *
 * Mutating ops are CSRF-protected.
 */
const apiKeyController = require('../../../controllers/apiKeyController');
const apiDao = require('../../../dao/apiDao');
const util = require('../../../utils/util');
const constants = require('../../../utils/constants');
const { requireCsrfForMutatingApi } = require('../../../middlewares/csrfProtection');
const { compose } = require('./compose');

const agentsEnabled = util.requireArtifactTypeForApi('agents');

function asAgentRequest(req) {
    req.__forceApiType = constants.API_TYPE.AGENT;
    req.params.apiId = req.params.agentId;
    return req;
}

async function agentRow(orgId, handle) {
    const apiId = await apiDao.getIdByType(orgId, handle, constants.API_TYPE.AGENT);
    if (!apiId) {
        return null;
    }
    const [row] = await apiDao.getByCondition({ orgId, uuid: apiId });
    return row || null;
}

function delegate(fn, { needsPlans = false } = {}) {
    return async (req, res) => {
        try {
            const row = await agentRow(req.orgId, req.params.agentId);
            if (!row) {
                return util.sendError(res, 404, 'Agent not found');
            }
            if (needsPlans && !(Array.isArray(row.subscription_plans) && row.subscription_plans.length)) {
                return util.sendError(res, 409, 'This agent has no subscription plans, so it takes no new API keys.');
            }
            return fn(asAgentRequest(req), res);
        } catch (error) {
            return util.handleError(res, error);
        }
    };
}

module.exports = {
    generateAgentApiKey: compose(agentsEnabled, requireCsrfForMutatingApi, delegate(apiKeyController.generateApiKey, { needsPlans: true })),
    listAgentApiKeys: compose(agentsEnabled, delegate(apiKeyController.listApiKeys)),
    regenerateAgentApiKey: compose(agentsEnabled, requireCsrfForMutatingApi, delegate(apiKeyController.regenerateApiKey)),
    revokeAgentApiKey: compose(agentsEnabled, requireCsrfForMutatingApi, delegate(apiKeyController.revokeApiKey)),
    associateAgentApiKeyApplication: compose(agentsEnabled, requireCsrfForMutatingApi,
        delegate(apiKeyController.associateApiKeyApplication)),
    removeAgentApiKeyApplication: compose(agentsEnabled, requireCsrfForMutatingApi,
        delegate(apiKeyController.removeApiKeyApplication)),
};
