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

/*
 * Type-scoped wrapper around apiMetadataService for the /agents resource family, as
 * mcpServerService is for /mcp-servers. Responses are APIDTOs with an `agent` object.
 */
const apiMetadataService = require('./apiMetadataService');
const apiDao = require('../dao/apiDao');
const apiFileDao = require('../dao/apiFileDao');
const util = require('../utils/util');
const constants = require('../utils/constants');
const logger = require('../config/logger');

const { REST } = constants.AGENT_INTERFACE_TYPES;

function asAgentRequest(req) {
    req.__forceApiType = constants.API_TYPE.AGENT;
    req.params.apiId = req.params.agentId;
    return req;
}

const createAgent = async (req, res) => {
    return apiMetadataService.createAPIMetadata(asAgentRequest(req), res);
};

const getAgent = async (req, res) => {
    return apiMetadataService.getAPIMetadata(asAgentRequest(req), res);
};

const updateAgent = async (req, res) => {
    return apiMetadataService.updateAPIMetadata(asAgentRequest(req), res);
};

const deleteAgent = async (req, res) => {
    return apiMetadataService.deleteAPIMetadata(asAgentRequest(req), res);
};

// `type` matches an agent type or an interface type; `protocol` matches a REST interface's protocol.
function matchesAgentFilters(api, type, protocol) {
    const agent = api.agent || {};
    const interfaces = Array.isArray(agent.interfaces) ? agent.interfaces : [];
    if (type && !(Array.isArray(agent.types) && agent.types.includes(type))
        && !interfaces.some((entry) => entry?.type === type)) {
        return false;
    }
    if (protocol) {
        const wanted = String(protocol).toUpperCase();
        return interfaces.some((entry) => entry?.type === REST && typeof entry.protocol === 'string'
            && entry.protocol.toUpperCase() === wanted);
    }
    return true;
}

const getAllAgentsForOrganization = async (req, res) => {
    try {
        const orgId = req.orgId;
        const { query: searchTerm, name, version, tags, view, type, protocol } = req.query;
        const agents = await apiMetadataService.getMetadataListFromDB(orgId, searchTerm, tags, name, version, view,
            { include: constants.API_TYPE.AGENT });
        const matching = agents.filter((api) => matchesAgentFilters(api, type, protocol));
        res.status(200).json(util.toPaginatedList(matching, req));
    } catch (error) {
        logger.error('Agent list retrieval failed', { error: error.message, orgId: req.orgId });
        util.handleError(res, error);
    }
};

const createAgentContent = async (req, res) => {
    return apiMetadataService.createAPIContent(asAgentRequest(req), res);
};

const replaceAgentContent = async (req, res) => {
    return apiMetadataService.updateAPIContent(asAgentRequest(req), res);
};

const DEFINITION_CONTENT_TYPES = {
    [constants.DOC_TYPES.AGENT_CARD]: () => constants.MIME_TYPES.JSON,
    [constants.DOC_TYPES.API_DEFINITION]: (name) => (/\.json$/i.test(name) ? constants.MIME_TYPES.JSON : constants.MIME_TYPES.YAML),
    [constants.DOC_TYPES.AGENT_EVENT_DEFINITION]: (name) => (/\.json$/i.test(name) ? constants.MIME_TYPES.JSON : constants.MIME_TYPES.YAML),
    [constants.DOC_TYPES.AGENT_LOCAL_DEFINITION]: () => 'text/markdown; charset=utf-8',
};

const getAgentContentFile = async (req, res) => {
    const contentTypeOf = DEFINITION_CONTENT_TYPES[req.query.type];
    if (!contentTypeOf) {
        if (!req.query.fileName) {
            return util.sendError(res, 400, "Query parameter 'fileName' is required for this type.");
        }
        return apiMetadataService.getAPIFile(asAgentRequest(req), res);
    }
    const orgId = req.orgId;
    if (!orgId) {
        return util.sendError(res, 401, 'Authentication required');
    }
    try {
        const apiId = await apiDao.getIdByType(orgId, req.params.agentId, constants.API_TYPE.AGENT);
        if (!apiId) {
            return util.sendError(res, 404, 'Agent not found');
        }
        const row = await apiFileDao.getByType(req.query.type, orgId, apiId);
        if (!row) {
            return util.sendError(res, 404, 'Agent definition not found');
        }
        res.set('Content-Type', contentTypeOf(String(row.file_name)));
        res.set('X-Content-Type-Options', 'nosniff');
        return res.status(200).send(Buffer.from(row.file_content));
    } catch (error) {
        logger.error('Agent definition retrieval failed', { error: error.message, orgId });
        return util.handleError(res, error);
    }
};

const deleteAgentContentFile = async (req, res) => {
    return apiMetadataService.deleteAPIFile(asAgentRequest(req), res);
};

module.exports = {
    asAgentRequest,
    matchesAgentFilters,
    createAgent,
    getAgent,
    getAllAgentsForOrganization,
    updateAgent,
    deleteAgent,
    createAgentContent,
    replaceAgentContent,
    getAgentContentFile,
    deleteAgentContentFile,
};
