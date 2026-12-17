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
 */
/*
 * Tag: Agent Keys
 *
 * API keys for agents, as mcpServerKeysHandler does for MCP servers: these wrappers alias the
 * `agentId` path param to `apiId` (what apiKeyController reads) and mark the request as
 * agent-scoped, so handle resolution matches only agents. Every operation answers 404 while
 * agents are not enabled, as the rest of /agents does.
 *
 * Mutating ops are CSRF-protected.
 */
const apiKeyController = require('../../../controllers/apiKeyController');
const { requireCsrfForMutatingApi } = require('../../../middlewares/csrfProtection');
const { requireArtifactTypeForApi } = require('../../../utils/util');
const { compose } = require('./compose');
const constants = require('../../../utils/constants');

const agentsEnabled = requireArtifactTypeForApi('agents');

function asAgentRequest(req) {
    req.__forceApiType = constants.API_TYPE.AGENT;
    req.params.apiId = req.params.agentId;
    return req;
}

function delegate(fn) {
    return (req, res) => fn(asAgentRequest(req), res);
}

module.exports = {
    generateAgentApiKey: compose(agentsEnabled, requireCsrfForMutatingApi, delegate(apiKeyController.generateApiKey)),
    listAgentApiKeys: compose(agentsEnabled, delegate(apiKeyController.listApiKeys)),
    regenerateAgentApiKey: compose(agentsEnabled, requireCsrfForMutatingApi, delegate(apiKeyController.regenerateApiKey)),
    revokeAgentApiKey: compose(agentsEnabled, requireCsrfForMutatingApi, delegate(apiKeyController.revokeApiKey)),
    associateAgentApiKeyApplication: compose(agentsEnabled, requireCsrfForMutatingApi,
        delegate(apiKeyController.associateApiKeyApplication)),
    removeAgentApiKeyApplication: compose(agentsEnabled, requireCsrfForMutatingApi,
        delegate(apiKeyController.removeApiKeyApplication)),
};
