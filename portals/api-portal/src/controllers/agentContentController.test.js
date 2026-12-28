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
let docTypes;      // the agent's documents, by type
let storedDoc;     // the row getDocByName returns
let subs;          // the signed-in user's subscriptions
let samples;       // design mode's sample agents
let page;          // design mode: [page, layout] and the model handed to it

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
    appendSubscriptionPlanDetails: async (_org, plans) => (plans || []).map((plan) => ({ id: plan.id || plan, displayName: 'Gold' })),
    renderTemplate: (pagePath, layoutPath, content) => { page = { pagePath, layoutPath, content }; return '<html></html>'; },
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
    getDocByName: async (type, name) => (storedDoc && `${type}/${name}` === storedDoc.key ? storedDoc.row : null),
});
stub(local('../dao/subscriptionDao.js'), {
    list: async () => { if (subs instanceof Error) throw subs; return subs; },
});
stub(local('../services/billing/planPresentation.js'), { decoratePlans: async () => {} });
stub(local('../services/apiMetadataService.js'), {
    getMetadataFromDB: async () => metadata,
    getMetadataListFromDB: async () => listed,
    getAPIDocTypes: async () => docTypes,
});
stub(local('./apiContentController.js'), {
    replaceEndpointParams: (doc, prod) => ({ ...doc, servers: prod ? [{ url: prod }] : [] }),
});
stub(local('../utils/sampleAgentLoader.js'), {
    loadAll: () => samples,
    loadOne: (handle) => samples.find((sample) => sample.metadata.handle === handle) || null,
});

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
    docTypes = [];
    storedDoc = null;
    subs = [];
    samples = [];
    page = null;
    delete portalConfig.designMode;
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

// ── Signed-in pages, documents and design mode ──────────────────────────────

const signedIn = (params, user = { firstName: 'Alice', isAdmin: true }) => ({
    ...req(params), isAuthenticated: () => true, user,
});
const withPlans = () => ({ ...restAgent(), subscriptionPlans: [{ id: 'gold' }] });

test('a signed-in developer sees their subscription to the agent, with its token masked', async () => {
    metadata = withPlans();
    subs = [{ uuid: 'sub-1', status: 'ACTIVE', token: 'abcd1234wxyz', subscription_plan: { handle: 'gold', display_name: 'Gold' } }];
    const { error } = await run(controller.loadAgent, signedIn({}));
    assert.equal(error, undefined);
    assert.deepEqual(rendered.subscriptions, [{ subscriptionId: 'sub-1', policyName: 'gold', subscriptionPlanName: 'Gold',
        status: 'ACTIVE', subscriptionToken: 'abcd1234wxyz', maskedToken: 'abcd****wxyz', customerName: null }]);
    assert.equal(rendered.showSubscriptionsNav, true);
    assert.equal(rendered.profile.firstName, 'Alice');
    assert.equal(rendered.profile.isAdmin, true);
});

test('an agent page still opens when the subscriptions cannot be read; an administrator of another organization is no admin here', async () => {
    metadata = withPlans();
    subs = new Error('database down');
    const request = signedIn({});
    request.foreignOrgSession = true;
    const { error } = await run(controller.loadAgent, request);
    assert.equal(error, undefined);
    assert.deepEqual(rendered.subscriptions, []);
    assert.equal(rendered.profile.isAdmin, false);
});

test('the agent listing marks the agents the signed-in user subscribes to', async () => {
    listed = [listedAgent('mine', {}, { subscriptionPlans: [{ id: 'gold' }] }), listedAgent('other', {}, { subscriptionPlans: [{ id: 'gold' }] })];
    subs = [{ api_metadata: { handle: 'mine' } }];
    await run(controller.loadAgents, signedIn({}));
    assert.deepEqual(rendered.apiMetadata.map((agent) => [agent.id, agent.hasSubscription]), [['mine', true], ['other', false]]);
    subs = new Error('database down');
    await run(controller.loadAgents, signedIn({}));
    assert.ok(rendered.apiMetadata.every((agent) => !agent.hasSubscription));
});

test('the docs home opens the first definition, else the first document, else says there is nothing', async () => {
    definitions = [{ type: 'API_DEFINITION', file_content: Buffer.from('openapi: 3.0.0\ninfo: {title: t, version: "1"}\npaths: {}\n') }];
    let { response } = await run(controller.loadAgentDocsHome, req({}));
    assert.match(response.redirectedTo, /\/agent\/known\/docs\/specification\/openapi$/);

    definitions = [];
    metadata = { ...restAgent(), agent: { types: ['LOCAL'], interfaces: [] } };
    docTypes = [{ type: 'Other', names: ['Guide.md'] }];
    ({ response } = await run(controller.loadAgentDocsHome, req({})));
    assert.match(response.redirectedTo, /\/docs\/Other\/Guide$/);

    docTypes = [];
    ({ response } = await run(controller.loadAgentDocsHome, signedIn({})));
    assert.equal(response.redirectedTo, undefined);
    assert.equal(rendered.isEmpty, true);
    assert.equal(rendered.profile.firstName, 'Alice');
});

test('an agent document opens as Markdown or as text; a definition type or unknown document is a 404', async () => {
    docTypes = [{ type: 'Other', names: ['Guide.md', 'notes.txt'] }];
    storedDoc = { key: 'DOC_Other/Guide.md', row: { file_content: Buffer.from('# Guide') } };
    let { error } = await run(controller.loadAgentDocument, req({ docType: 'Other', docName: 'Guide' }));
    assert.equal(error, undefined);
    assert.match(rendered.docHtml, /<h1[^>]*>Guide<\/h1>/);

    storedDoc = { key: 'DOC_Other/notes.txt', row: { file_content: Buffer.from('plain <b>text</b>') } };
    ({ error } = await run(controller.loadAgentDocument, req({ docType: 'Other', docName: 'notes.txt' })));
    assert.equal(error, undefined);
    assert.equal(rendered.docText, 'plain <b>text</b>');
    assert.equal(rendered.docHtml, '');

    ({ error } = await run(controller.loadAgentDocument, req({ docType: 'Other', docName: 'missing' })));
    assert.equal(error.status, 404);
    ({ error } = await run(controller.loadAgentDocument, req({ docType: 'AGENT_CARD', docName: 'x' })));
    assert.equal(error.status, 404);
});

test('a definition opens on the docs page; one the agent does not have is a 404', async () => {
    definitions = [{ type: 'API_DEFINITION', file_content: Buffer.from('openapi: 3.0.0\ninfo: {title: t, version: "1"}\npaths: {}\n') }];
    let { error } = await run(controller.loadAgentDocument, req({ docType: 'specification', docName: 'openapi' }));
    assert.equal(error, undefined);
    assert.equal(rendered.isSpec, true);
    assert.equal(rendered.spec.key, 'openapi');
    ({ error } = await run(controller.loadAgentDocument, req({ docType: 'specification', docName: 'agent-card' })));
    assert.equal(error.status, 404);
});

test('an agent Markdown document is served as written; one that is not Markdown, or a definition, is a 404', async () => {
    docTypes = [{ type: 'Other', names: ['Guide.md', 'notes.txt'] }];
    storedDoc = { key: 'DOC_Other/Guide.md', row: { file_content: Buffer.from('# Guide\n\n<b>as written</b>') } };
    let { response } = await run(controller.loadAgentDocumentMd, req({ docType: 'Other', docName: 'Guide' }));
    assert.equal(response.statusCode, 200);
    assert.equal(response.body, '# Guide\n\n<b>as written</b>');
    assert.equal(response.headers['Content-Type'], 'text/markdown; charset=utf-8');

    storedDoc = { key: 'DOC_Other/notes.txt', row: { file_content: Buffer.from('x') } };
    ({ response } = await run(controller.loadAgentDocumentMd, req({ docType: 'Other', docName: 'notes.txt' })));
    assert.equal(response.statusCode, 404);
    ({ response } = await run(controller.loadAgentDocumentMd, req({ docType: 'AGENT_CARD', docName: 'x' })));
    assert.equal(response.statusCode, 404);
    metadata = { ...restAgent(), agentVisibility: 'HIDDEN' };
    ({ response } = await run(controller.loadAgentDocumentMd, req({ docType: 'Other', docName: 'Guide' })));
    assert.equal(response.statusCode, 404);
});

// Design mode reads sample agents from disk instead of the database.
const fs = require('node:fs');
const os = require('node:os');
const sampleDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-design-'));
test.after(() => fs.rmSync(sampleDir, { recursive: true, force: true }));
const sample = (handle, fields, docs = []) => ({
    metadata: { id: handle, handle, name: handle, version: 'v1', description: `About ${handle}`, tags: [], agent: fields,
        subscriptionPlans: [{ id: 'gold' }] },
    definitions: {},
    docs: docs.map(([type, name, text]) => {
        const file = path.join(sampleDir, `${handle}-${name}`);
        fs.writeFileSync(file, text);
        return { type, name, file };
    }),
});
const designMode = () => {
    portalConfig.designMode = { enabled: true, pathToLayout: './layout/' };
    samples = [
        sample('local-one', { types: ['LOCAL'], interfaces: [] }, [['Other', 'Guide.md', '# Guide'], ['Other', 'notes.txt', 'plain']]),
        sample('rest-one', { types: ['API'], interfaces: [{ type: 'REST', endpoints: { productionUrl: PROD } }] }),
        sample('bare', { types: ['LOCAL'], interfaces: [] }),
    ];
    samples[1].definitions = { API_DEFINITION: { type: 'API_DEFINITION', content: Buffer.from('openapi: 3.0.0\ninfo: {title: t, version: "1"}\npaths: {}\n') } };
};
const design = (params, query) => ({ ...req({ viewName: 'default', ...params }, query) });

test('design mode lists the sample agents and filters them by way of use', async () => {
    designMode();
    let { error } = await run(controller.loadAgents, design({}));
    assert.equal(error, undefined);
    assert.equal(page.pagePath, './layout/pages/agents/page.hbs');
    assert.equal(page.content.devMode, true);
    assert.deepEqual(page.content.apiMetadata.map((agent) => agent.id).sort(), ['bare', 'local-one', 'rest-one']);
    ({ error } = await run(controller.loadAgents, design({}, { type: 'REST' })));
    assert.equal(error, undefined);
    assert.deepEqual(page.content.apiMetadata.map((agent) => agent.id), ['rest-one']);
});

test('design mode shows a sample agent with its plans and documents; an unknown one is a 404', async () => {
    designMode();
    let { error } = await run(controller.loadAgentDesign, design({ apiHandle: 'local-one' }));
    assert.equal(error, undefined);
    assert.equal(page.pagePath, './layout/pages/agent-landing/page.hbs');
    assert.equal(page.content.apiMetadata.handle, 'local-one');
    assert.deepEqual(page.content.docs.map((doc) => doc.name), ['Guide.md', 'notes.txt']);
    ({ error } = await run(controller.loadAgentDesign, design({ apiHandle: 'rest-one' })));
    assert.equal(error, undefined);
    assert.equal(page.content.subscriptionPlans.length, 1);
    ({ error } = await run(controller.loadAgentDesign, design({ apiHandle: 'nope' })));
    assert.equal(error.status, 404);
});

test('design mode docs home opens the first definition or document, or the empty page', async () => {
    designMode();
    let { response } = await run(controller.loadAgentDocsHomeDesign, design({ apiHandle: 'rest-one' }));
    assert.match(response.redirectedTo, /\/agent\/rest-one\/docs\/specification\/openapi$/);
    ({ response } = await run(controller.loadAgentDocsHomeDesign, design({ apiHandle: 'local-one' })));
    assert.match(response.redirectedTo, /\/agent\/local-one\/docs\/Other\/Guide$/);
    ({ response } = await run(controller.loadAgentDocsHomeDesign, design({ apiHandle: 'bare' })));
    assert.equal(response.redirectedTo, undefined);
    assert.equal(page.content.isEmpty, true);
    const { error } = await run(controller.loadAgentDocsHomeDesign, design({ apiHandle: 'nope' }));
    assert.equal(error.status, 404);
});

test('design mode opens a sample definition and its documents, Markdown or text; anything else is a 404', async () => {
    designMode();
    let { error } = await run(controller.loadAgentDocumentDesign, design({ apiHandle: 'rest-one', docType: 'specification', docName: 'openapi' }));
    assert.equal(error, undefined);
    assert.equal(page.content.isSpec, true);
    ({ error } = await run(controller.loadAgentDocumentDesign, design({ apiHandle: 'rest-one', docType: 'specification', docName: 'agent-card' })));
    assert.equal(error.status, 404);

    ({ error } = await run(controller.loadAgentDocumentDesign, design({ apiHandle: 'local-one', docType: 'Other', docName: 'Guide' })));
    assert.equal(error, undefined);
    assert.match(page.content.docHtml, /<h1[^>]*>Guide<\/h1>/);
    assert.equal(page.content.currentDocName, 'Guide');
    ({ error } = await run(controller.loadAgentDocumentDesign, design({ apiHandle: 'local-one', docType: 'Other', docName: 'notes.txt' })));
    assert.equal(error, undefined);
    assert.equal(page.content.docText, 'plain');
    assert.equal(page.content.docHtml, '');

    ({ error } = await run(controller.loadAgentDocumentDesign, design({ apiHandle: 'local-one', docType: 'Other', docName: 'missing' })));
    assert.equal(error.status, 404);
    ({ error } = await run(controller.loadAgentDocumentDesign, design({ apiHandle: 'nope', docType: 'Other', docName: 'Guide' })));
    assert.equal(error.status, 404);
});
