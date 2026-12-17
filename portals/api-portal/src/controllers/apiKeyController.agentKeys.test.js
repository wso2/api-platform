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
 * Agent API keys go through the shared key handlers with the request marked as agent-scoped
 * (agentKeysHandler), as MCP server keys are: the handle matches only an agent, and a missing
 * one is called an Agent, as on the rest of /agents.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const stub = (file, exports) => {
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
const local = (relative) => path.resolve(__dirname, relative);

let stored;           // { type: handle } of the artifacts that exist
let lookups;          // DAO lookups made
let serviceCalls;     // apiKeyService calls made

stub(local('../config/logger.js'), { warn: () => {}, error: () => {}, info: () => {}, debug: () => {} });
stub(local('../middlewares/auditLogger.js'), { logUserAction: () => {} });
stub(local('../utils/util.js'), {
    resolveActor: () => 'alice',
    sendError: (res, status, message, body) => res.status(status).json({ message, ...body }),
});
stub(local('../dao/apiDao.js'), {
    getIdExcludingType: async (_org, handle, types) => {
        lookups.push(['excluding', types]);
        return stored.REST === handle ? 'rest-1' : undefined;
    },
    getIdByType: async (_org, handle, type) => {
        lookups.push(['byType', type]);
        return stored[type] === handle ? `${type}-1` : undefined;
    },
});
stub(local('../dao/apiKeyDao.js'), { getIdByHandle: async () => 'key-1' });
stub(local('../dao/applicationDao.js'), { getId: async () => undefined });
stub(local('../dao/userIdpReferenceDao.js'), {});
stub(local('../services/apiKeyService.js'), {
    generate: async ({ apiId }) => { serviceCalls.push(['generate', apiId]); return { keyId: 'k', id: 'key' }; },
    list: async ({ apiId } = {}) => { serviceCalls.push(['list', apiId]); return []; },
});

const constants = require('../utils/constants');
const { generateApiKey, listApiKeys } = require('./apiKeyController');

function call(handler, { forceType, handle, body = {} }) {
    const res = {
        statusCode: 0, body: undefined,
        status(code) { this.statusCode = code; return this; },
        json(b) { this.body = b; return this; },
        set() { return this; },
        location() { return this; },
    };
    const req = { orgId: 'org-1', params: { apiId: handle }, query: {}, body, user: {}, __forceApiType: forceType };
    return handler(req, res).then(() => res);
}

function reset(artifacts) {
    stored = artifacts; lookups = []; serviceCalls = [];
}

test('an agent key is generated for the agent the handle names, looked up among agents only', async () => {
    reset({ Agent: 'triage' });
    const res = await call(generateApiKey, { forceType: constants.API_TYPE.AGENT, handle: 'triage', body: { id: 'key' } });
    assert.equal(res.statusCode, 201);
    assert.deepEqual(lookups[0], ['byType', constants.API_TYPE.AGENT]);
    assert.deepEqual(serviceCalls, [['generate', 'Agent-1']]);
});

test('a missing agent is called an Agent, and nothing is generated', async () => {
    reset({ Mcp: 'triage' });
    const res = await call(generateApiKey, { forceType: constants.API_TYPE.AGENT, handle: 'triage', body: { id: 'key' } });
    assert.equal(res.statusCode, 404);
    assert.equal(res.body.errors[0].message, 'Agent not found');
    assert.deepEqual(serviceCalls, []);
    const list = await call(listApiKeys, { forceType: constants.API_TYPE.AGENT, handle: 'triage' });
    assert.equal(list.statusCode, 404);
    assert.equal(list.body.errors[0].message, 'Agent not found');
});

test('MCP server and REST API keys keep their own lookups and messages', async () => {
    reset({});
    const mcp = await call(generateApiKey, { forceType: constants.API_TYPE.MCP, handle: 'weather', body: { id: 'key' } });
    assert.equal(mcp.statusCode, 404);
    assert.equal(mcp.body.errors[0].message, 'API not found');
    reset({ Agent: 'triage' });
    const rest = await call(generateApiKey, { handle: 'triage', body: { id: 'key' } });
    assert.equal(rest.statusCode, 404, 'an agent is not reachable through /apis');
    assert.equal(rest.body.errors[0].message, 'API not found');
    assert.deepEqual(lookups[0], ['excluding', constants.DEDICATED_FAMILY_TYPES]);
});
