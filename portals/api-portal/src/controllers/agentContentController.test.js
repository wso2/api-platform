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
 * The agent pages' handlers: the listing's search and filters, the definition download
 * with public addresses, and the audit entry an agent page records.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const stub = (file, exports) => {
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
const local = (relative) => path.resolve(__dirname, relative);

const PROD = 'https://gw.example.com/agents/a';
let listed;        // what the view lists
let metadata;      // the agent getMetadataFromDB returns
let definitions;   // its stored definition rows
let rendered;      // the model handed to the template
let audits;        // logUserAction calls

stub(local('../config/logger.js'), { warn: () => {}, error: () => {}, info: () => {}, debug: () => {} });
let aiOff;         // views whose AI access is off
let multiOrg;      // whether the portal serves several organizations
const portalConfig = { server: { baseUrl: 'https://portal.example.com' } };
stub(local('../config/configLoader.js'), { config: portalConfig });
stub(local('../utils/util.js'), {
    renderTemplateFromAPI: async (content) => { rendered = content; return '<html></html>'; },
    renderMarkdownTemplateFromAPI: async (content) => { rendered = content; return '# md'; },
    isAiDisabledForPortal: async (_org, viewName) => aiOff.has(viewName),
    docNameParam: (request) => request.params.docName,
    resolveActor: () => 'alice',
    pageErrorStatus: () => 500,
});
stub(local('../dao/viewDao.js'), { list: async () => [{ handle: 'partners' }, { handle: 'default' }] });
stub(local('../utils/orgContext.js'), {
    getFallbackViewHandle: async () => 'default',
    isMultiOrganizationEnabled: () => multiOrg,
    getHandle: () => 'acme',
});
stub(local('../middlewares/auditLogger.js'), { logUserAction: (action, _req, data) => audits.push({ action, ...data }) });
stub(local('../dao/organizationDao.js'), { get: async (handle) => ({ uuid: 'org-1', handle, display_name: 'Acme' }) });
stub(local('../dao/apiDao.js'), {
    getIdInView: async (_org, handle) => (handle === 'known' ? 'api-1' : listed.some((a) => a.id === handle) ? `id-${handle}` : null),
});
stub(local('../dao/apiFileDao.js'), {
    listAgentDefinitions: async () => definitions,
    listDocs: async () => [],
    get: async () => null,
});
stub(local('../dao/subscriptionDao.js'), { list: async () => [] });
stub(local('../services/billing/planPresentation.js'), { decoratePlans: async () => {} });
stub(local('../services/apiMetadataService.js'), {
    getMetadataFromDB: async () => metadata,
    getMetadataListFromDB: async () => listed,
    getAPIDocTypes: async () => [],
});
stub(local('./apiContentController.js'), {
    replaceEndpointParams: (doc, prod) => ({ ...doc, servers: prod ? [{ url: prod }] : [] }),
});
stub(local('../utils/sampleAgentLoader.js'), {});

const controller = require('./agentContentController');

const req = (params, query = {}) => ({
    params: { orgName: 'acme', viewName: 'default', apiHandle: 'known', ...params },
    query,
    isAuthenticated: () => false,
    protocol: 'http',
    hostname: 'localhost',
    get: () => 'localhost:3000',
});
const res = () => {
    const out = { headers: {}, statusCode: 200, body: undefined };
    out.setHeader = (name, value) => { out.headers[name] = value; };
    out.status = (code) => { out.statusCode = code; return out; };
    out.send = (body) => { out.body = body; return out; };
    out.json = (body) => { out.body = body; return out; };
    out.redirect = (url) => { out.redirectedTo = url; };
    return out;
};
const run = async (handler, request) => {
    const response = res();
    let error;
    await handler(request, response, (err) => { error = err; });
    return { response, error };
};

const restAgent = () => ({
    id: 'known', name: 'Agent',
    agent: { types: ['API'], interfaces: [{ type: 'REST', endpoints: { productionUrl: PROD } }] },
});
const listedAgent = (id, fields, extra = {}) => ({ id, name: id, description: '', tags: [], agent: fields, ...extra });

test.beforeEach(() => {
    listed = [];
    metadata = restAgent();
    definitions = [];
    rendered = null;
    audits = [];
    aiOff = new Set();
    multiOrg = false;
    portalConfig.server.baseUrl = 'https://portal.example.com';
});

test('an OpenAPI download shows the public address, also for JSON a YAML parser refuses', async () => {
    // A repeated key: valid for JSON.parse (which uploads use), refused by a YAML parser.
    definitions = [{ type: 'API_DEFINITION', file_content: Buffer.from('{"openapi":"3.0.0","info":{"title":"t","version":"1"},'
        + '"servers":[{"url":"http://10.0.0.7:8080/internal"}],"paths":{},"x-note":1,"x-note":2}') }];
    const { response, error } = await run(controller.loadAgentSpecificationFile, req({ specKey: 'openapi' }));
    assert.equal(error, undefined);
    assert.match(response.headers['Content-Disposition'], /filename="openapi\.json"/);
    assert.equal(response.headers['Content-Type'], 'application/json');
    assert.ok(!response.body.includes('10.0.0.7'), 'the backend address must not be served');
    assert.deepEqual(JSON.parse(response.body).servers, [{ url: PROD }]);
});

test('a YAML OpenAPI download stays YAML, with the public address', async () => {
    definitions = [{ type: 'API_DEFINITION', file_content: 'openapi: 3.0.0\ninfo: {title: t, version: "1"}\n'
        + 'servers: [{url: "http://10.0.0.7:8080/internal"}]\npaths: {}\n' }];
    const { response } = await run(controller.loadAgentSpecificationFile, req({ specKey: 'openapi' }));
    assert.match(response.headers['Content-Disposition'], /filename="openapi\.yaml"/);
    assert.ok(!response.body.includes('10.0.0.7'));
    assert.ok(response.body.includes(PROD));
});

test('a definition the agent does not have, or an unknown agent, is a 404', async () => {
    const missing = await run(controller.loadAgentSpecificationFile, req({ specKey: 'agent-card' }));
    assert.equal(missing.error?.status, 404);
    const unknownKey = await run(controller.loadAgentSpecificationFile, req({ specKey: '../etc' }));
    assert.equal(unknownKey.error?.status, 404);
    const unknownAgent = await run(controller.loadAgentSpecificationFile, req({ apiHandle: 'other', specKey: 'openapi' }));
    assert.equal(unknownAgent.error?.status, 404);
});

test('an agent page records an audit entry, as an API page does', async () => {
    await run(controller.loadAgent, req({}));
    assert.deepEqual(audits, [{ action: 'API_ACCESS', orgName: 'acme', apiHandle: 'known', apiId: 'api-1' }]);
});

test('the listing is newest first, and the way-of-use filter shows agents offering any ticked way', async () => {
    listed = [
        listedAgent('old-rest', { types: ['API'], interfaces: [{ type: 'REST' }] }, { createdAt: '2026-01-01T00:00:00Z' }),
        listedAgent('new-local', { types: ['LOCAL'] }, { createdAt: '2026-03-01T00:00:00Z' }),
        listedAgent('mid-event', { types: ['EVENT'], interfaces: [{ type: 'EVENT' }] }, { createdAt: '2026-02-01T00:00:00Z' }),
    ];
    await run(controller.loadAgents, req({}));
    assert.deepEqual(rendered.apiMetadata.map((a) => a.id), ['new-local', 'mid-event', 'old-rest']);
    assert.equal(rendered.filters.active, false);

    await run(controller.loadAgents, req({}, { type: ['REST', 'LOCAL', 'NOT_A_WAY'] }));
    assert.deepEqual(rendered.apiMetadata.map((a) => a.id), ['new-local', 'old-rest']);
    assert.equal(rendered.filters.active, true);
    assert.equal(rendered.typeSummary, 'REST, Run it yourself');
});

test('search finds skills and says which skill matched; tags filter; nothing found is not "no agents"', async () => {
    listed = [
        listedAgent('triage', { types: ['API'], interfaces: [{ type: 'REST' }],
            skills: [{ id: 's', name: 'Sort invoices', description: 'Routes them' }] }, { tags: ['finance'] }),
        listedAgent('writer', { types: ['LOCAL'] }, { description: 'Writes invoices', tags: ['docs'] }),
    ];
    await run(controller.loadAgents, req({}, { query: 'sort' }));
    assert.deepEqual(rendered.apiMetadata.map((a) => [a.id, a.matchedSkill]), [['triage', 'Sort invoices']]);

    await run(controller.loadAgents, req({}, { query: 'invoices' }));
    const byId = Object.fromEntries(rendered.apiMetadata.map((a) => [a.id, a.matchedSkill]));
    assert.equal(byId.writer, undefined, 'a hit in the description names no skill');

    await run(controller.loadAgents, req({}, { tags: 'docs' }));
    assert.deepEqual(rendered.apiMetadata.map((a) => a.id), ['writer']);

    await run(controller.loadAgents, req({}, { query: 'nothing-matches' }));
    assert.deepEqual(rendered.apiMetadata, []);
    assert.equal(rendered.noAgents, false);
    assert.equal(rendered.filters.active, true);
});

test('a repeated search parameter is ignored rather than failing the page', async () => {
    listed = [listedAgent('a', { types: ['LOCAL'] })];
    const { error } = await run(controller.loadAgents, req({}, { query: ['x', 'y'] }));
    assert.equal(error, undefined);
    assert.deepEqual(rendered.apiMetadata.map((a) => a.id), ['a']);
});

const { ROUTE } = require('../utils/constants');
const a2aAgent = (id, extra = {}) => listedAgent(id, {
    types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: 'https://gw.example.com/sales/' } }],
}, { version: 'v1', ...extra });
const ardOf = async (handler = controller.loadOrgArdManifest) => {
    const { response } = await run(handler, req({}));
    return { response, manifest: typeof response.body === 'string' ? JSON.parse(response.body) : response.body };
};
const urn = (name) => `urn:air:portal.example.com:acme/${name}:agent`;

test('agent Markdown views follow the API rules: AI access on, and not hidden', async () => {
    let { response } = await run(controller.loadAgentMd, req({}));
    assert.equal(response.statusCode, 200);
    assert.equal(response.headers['Content-Type'], 'text/markdown; charset=utf-8');
    assert.equal(response.headers['X-Content-Type-Options'], 'nosniff');

    metadata = { ...restAgent(), agentVisibility: 'HIDDEN' };
    ({ response } = await run(controller.loadAgentMd, req({})));
    assert.equal(response.statusCode, 404);

    metadata = restAgent();
    aiOff = new Set(['default']);
    ({ response } = await run(controller.loadAgentMd, req({})));
    assert.equal(response.statusCode, 404);
    ({ response } = await run(controller.loadAgentsMd, req({})));
    assert.equal(response.statusCode, 404);
});

test('the Markdown view shows the public address, also for JSON a YAML parser refuses', async () => {
    definitions = [{ type: 'API_DEFINITION', file_content: Buffer.from('{"openapi":"3.0.0","info":{"title":"t","version":"1"},'
        + '"servers":[{"url":"http://10.0.0.7:8080/internal"}],"paths":{},"x-note":1,"x-note":2}') }];
    await run(controller.loadAgentMd, req({}));
    const { text } = rendered.agentView.tabs.find((tab) => tab.isRest).rawDefinition;
    assert.ok(!text.includes('10.0.0.7'), 'the backend address must not be served');
    assert.deepEqual(JSON.parse(text).servers, [{ url: PROD }]);
});

test('the agents Markdown index leaves out agents hidden from AI', async () => {
    listed = [listedAgent('shown', { interfaces: [] }), listedAgent('secret', { interfaces: [] }, { agentVisibility: 'HIDDEN' })];
    await run(controller.loadAgentsMd, req({}));
    assert.deepEqual(rendered.agents.map((agent) => agent.id), ['shown']);
});

test('ARD: an A2A agent points at its card; others at their Markdown view', async () => {
    listed = [
        a2aAgent('sales'),
        listedAgent('weather', { types: ['API'], interfaces: [{ type: 'REST', endpoints: { productionUrl: PROD } }] }, { version: 'v2' }),
        listedAgent('local', { types: ['LOCAL'], interfaces: [] }, { version: 'v1' }),
    ];
    const { response, manifest } = await ardOf();
    assert.equal(response.headers['Content-Type'], 'application/ai-catalog+json; charset=utf-8');
    assert.equal(manifest.specVersion, '1.0');
    assert.deepEqual(manifest.host, { displayName: 'Acme' });
    const byId = Object.fromEntries(manifest.entries.map((entry) => [entry.identifier, entry]));
    assert.deepEqual(Object.keys(byId), [urn('sales'), urn('weather'), urn('local')]);
    assert.equal(byId[urn('sales')].type, 'application/a2a-agent-card+json');
    assert.equal(byId[urn('sales')].url, 'https://gw.example.com/sales/.well-known/agent-card.json');
    assert.equal(byId[urn('weather')].type, 'text/markdown');
    assert.equal(byId[urn('weather')].url, `https://portal.example.com${ROUTE.BASE_PATH}/acme/views/default/agent/weather.md`);
    assert.equal(byId[urn('local')].type, 'text/markdown');
});

test('ARD: the publisher\'s card URL wins, and the entry carries the card\'s own version', async () => {
    listed = [listedAgent('sales', { interfaces: [{ type: 'A2A', cardUrl: 'https://cards.example.com/sales.json',
        endpoints: { productionUrl: 'https://gw.example.com/sales' } }] }, { version: 'v1' })];
    definitions = [{ type: 'AGENT_CARD', file_content: Buffer.from(JSON.stringify({ name: 'Sales', version: '1.2.0',
        skills: [{ id: 'quote', examples: ['Quote 10 laptops', 'Quote 10 laptops', 'Price a renewal'] }] })) }];
    const [entry] = (await ardOf()).manifest.entries;
    assert.equal(entry.url, 'https://cards.example.com/sales.json');
    assert.equal(entry.version, '1.2.0');
    assert.deepEqual(entry.capabilities, ['quote']);
    assert.deepEqual(entry.representativeQueries, ['Quote 10 laptops', 'Price a renewal']);
});

test('ARD: one example query is not enough to list', async () => {
    listed = [a2aAgent('sales')];
    definitions = [{ type: 'AGENT_CARD', file_content: Buffer.from(JSON.stringify({ skills: [{ id: 'q', examples: ['only one'] }] })) }];
    const [entry] = (await ardOf()).manifest.entries;
    assert.equal(entry.representativeQueries, undefined);
    assert.deepEqual(entry.capabilities, ['q']);
});

test('ARD: hidden agents and views with AI access off are left out; an agent is listed once', async () => {
    listed = [a2aAgent('sales'), a2aAgent('secret', { agentVisibility: 'HIDDEN' })];
    let { manifest } = await ardOf();
    assert.deepEqual(manifest.entries.map((entry) => entry.identifier), [urn('sales')]);
    aiOff = new Set(['default', 'partners']);
    ({ manifest } = await ardOf());
    assert.deepEqual(manifest.entries, []);
});

test('ARD: two agents with one name and version are told apart by handle', async () => {
    listed = [a2aAgent('sales-a', { name: 'Sales' }), a2aAgent('sales-b', { name: 'Sales' })];
    const { manifest } = await ardOf();
    assert.deepEqual(manifest.entries.map((entry) => entry.identifier), [urn('sales'), urn('sales-b')]);
});

test('ARD: an agent whose handle is already another one\'s name gets a free identifier', async () => {
    listed = [a2aAgent('q', { name: 'Bar' }), a2aAgent('x', { name: 'Foo!' }), a2aAgent('bar', { name: 'Foo?' })];
    const ids = (await ardOf()).manifest.entries.map((entry) => entry.identifier);
    assert.equal(ids.length, 3);
    assert.equal(new Set(ids).size, 3);
    assert.equal(ids[2], urn('bar-2'));
});

test('ARD: a loopback base_url gives way to the request host', async () => {
    portalConfig.server.baseUrl = 'https://localhost:9543';
    listed = [a2aAgent('sales')];
    const [entry] = (await ardOf()).manifest.entries;
    assert.equal(entry.identifier, 'urn:air:localhost:acme/sales:agent');
    assert.equal(entry.url, 'https://gw.example.com/sales/.well-known/agent-card.json');
});

test('ARD: the root manifest exists only when the portal serves one organization', async () => {
    listed = [a2aAgent('sales')];
    let { response, manifest } = await ardOf(controller.loadRootArdManifest);
    assert.equal(response.statusCode, 200);
    assert.equal(manifest.entries.length, 1);
    multiOrg = true;
    ({ response } = await ardOf(controller.loadRootArdManifest));
    assert.equal(response.statusCode, 404);
});
