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
 * Agent intake around validation: reading the request, loading what is stored, and
 * storing definition files. The DAOs are stubbed, so the tests check what intake
 * reads and writes.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-intake-storage-'));
test.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));
const cfgFile = path.join(tmpDir, 'config.toml');
fs.writeFileSync(cfgFile, `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"
`);
process.argv.push('--config', cfgFile);

const stub = (file, exports) => {
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
const local = (relative) => path.resolve(__dirname, relative);

let storedRows = [];   // what apiFileDao.listAgentDefinitions returns
let apiRow = null;     // what apiDao.get returns for the agent
let calls = [];        // every DAO write, in order
const warnings = [];

stub(local('../dao/apiFileDao.js'), {
    listAgentDefinitions: async (orgId, apiId, t, options) => {
        calls.push(['list', orgId, apiId, options]);
        return storedRows;
    },
    deleteAll: async (type, orgId, apiId) => { calls.push(['delete', type, orgId, apiId]); },
    store: async (buffer, fileName, apiId, type, userId) => {
        calls.push(['store', fileName, apiId, type, userId, buffer.toString()]);
    },
});
stub(local('../dao/apiDao.js'), { get: async () => (apiRow ? [apiRow] : []) });
const logger = require('../config/logger');
logger.warn = (message, meta) => { warnings.push([message, meta]); };

const constants = require('../utils/constants');
const {
    mapAgentJsonMetadata, flatToAgentDocument, publicAgentView, collectAgentUploads, loadExistingAgentState,
    storeAgentDefinitions,
} = require('./agentIntake');

const { AGENT_CARD, API_DEFINITION, AGENT_EVENT_DEFINITION, AGENT_LOCAL_DEFINITION } = constants.DOC_TYPES;

test.beforeEach(() => {
    storedRows = [];
    apiRow = null;
    calls = [];
    warnings.length = 0;
});

test('JSON metadata carrying a kind is refused: the kind: Agent document comes as a file or in a ZIP', () => {
    for (const parsed of [{ kind: 'Agent', metadata: { name: 'a' } }, { id: 'a', kind: 'RestApi' }, { id: 'a', kind: null }]) {
        assert.throws(() => mapAgentJsonMetadata(parsed, () => assert.fail('mapped a document sent as JSON text')),
            { message: "Field 'kind' is not allowed in JSON metadata. Upload the kind: Agent document as a file "
                + '(agent.yaml) or in a ZIP, or send the flat JSON form.' });
    }
});

test('JSON metadata that is not an object is refused', () => {
    for (const parsed of [null, [], 'Agent', 1]) {
        assert.throws(() => mapAgentJsonMetadata(parsed, () => assert.fail('mapped a non-object')),
            { message: "Field 'metadata' must be a JSON object." });
    }
});

test('deeply nested JSON metadata is refused before it is mapped', () => {
    const parsed = JSON.parse(`${'{"x":'.repeat(5000)}1${'}'.repeat(5000)}`);
    parsed.id = 'deep-agent';
    assert.throws(() => mapAgentJsonMetadata(parsed, () => assert.fail('mapped a deeply nested document')),
        (err) => err.name === 'ValidationError' && err.message === 'The agent document is nested too deeply.');
});

test('JSON metadata with too much text is refused before it is mapped', () => {
    const parsed = { id: 'long-agent', description: 'z'.repeat(1000001) };
    assert.throws(() => mapAgentJsonMetadata(parsed, () => assert.fail('mapped an oversized document')),
        (err) => err.statusCode === 413);
});

test('JSON metadata with no kind is the flat form, mapped as a kind: Agent document', () => {
    const flat = {
        id: 'invoice-agent',
        name: 'Invoice agent',
        version: '1.0.0',
        refId: 'ref-1',
        subscriptionPlans: [{ id: 'Gold' }, { id: 'Silver' }],
        agent: { types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: 'https://a.example.com' } }] },
    };
    const mapped = flatToAgentDocument(flat);
    assert.deepEqual(mapped, {
        apiVersion: constants.AGENT_API_VERSION,
        kind: 'Agent',
        metadata: { name: 'invoice-agent' },
        spec: {
            displayName: 'Invoice agent',
            version: '1.0.0',
            referenceId: 'ref-1',
            subscriptionPlans: ['Gold', 'Silver'],
            interfaces: flat.agent.interfaces,
            types: ['API'],
        },
    });
    assert.deepEqual(flatToAgentDocument({}).spec, {});
    // Wrong-typed fields are passed on as they are, for the validator to name.
    const wrong = flatToAgentDocument({ id: 'a', tags: 'finance', agent: { types: 'API', skills: {} } });
    assert.equal(wrong.spec.tags, 'finance');
    assert.equal(wrong.spec.types, 'API');
    assert.deepEqual(wrong.spec.skills, {});
});

test('a GET response sent back as flat JSON gives the document it was made from', () => {
    const doc = {
        apiVersion: constants.AGENT_API_VERSION,
        kind: 'Agent',
        metadata: { name: 'invoice-agent', annotations: { team: 'finance' } },
        spec: {
            displayName: 'Invoice agent',
            version: '1.0.0',
            description: 'Sorts invoices',
            provider: { organization: 'Example' },
            referenceId: 'ref-1',
            agentId: 'agent-123',
            status: 'PUBLISHED',
            agentVisibility: 'VISIBLE',
            labels: ['default'],
            tags: ['finance'],
            businessInformation: { businessOwner: 'Ann', businessOwnerEmail: 'ann@example.com' },
            models: [{ name: 'model-a' }],
            skills: [{ id: 'triage', name: 'Triage' }],
            subscriptionPlans: ['Gold'],
            interfaces: [{ type: 'REST', protocol: 'HTTP', endpoints: { productionUrl: 'https://a.example.com' } }],
            types: ['API'],
        },
    };
    const getResponse = {
        id: 'invoice-agent',
        refId: 'ref-1',
        dataSource: undefined,
        name: 'Invoice agent',
        title: null,
        remotes: [],
        version: '1.0.0',
        description: 'Sorts invoices',
        type: 'Agent',
        status: 'PUBLISHED',
        agentVisibility: 'VISIBLE',
        owners: { technicalOwner: null, businessOwner: 'Ann', businessOwnerEmail: 'ann@example.com' },
        apiImageMetadata: { 'api-icon': 'api-icon.png' },
        tags: ['finance'],
        labels: ['default'],
        agent: {
            types: ['API'],
            interfaces: doc.spec.interfaces,
            skills: doc.spec.skills,
            models: doc.spec.models,
            provider: doc.spec.provider,
            agentId: 'agent-123',
            annotations: { team: 'finance' },
        },
        endPoints: { productionURL: 'https://a.example.com' },
        subscriptionPlans: [{ id: 'Gold', displayName: 'Gold', limits: [] }],
        createdBy: 'admin',
        updatedBy: 'admin',
        createdAt: '2026-01-01T00:00:00Z',
        updatedAt: '2026-01-01T00:00:00Z',
    };
    assert.deepEqual(flatToAgentDocument(JSON.parse(JSON.stringify(getResponse))), doc);
    const mapped = mapAgentJsonMetadata(JSON.parse(JSON.stringify(getResponse)), (parsed) => ({ ...parsed }));
    assert.equal(mapped.type, 'Agent');
    assert.deepEqual(mapped.spec, doc.spec);
});

const asMetadata = (doc) => ({ doc, subscriptionPlans: (doc.spec.subscriptionPlans || []).map((id) => ({ id })) });

test('flat JSON passes its type on to be checked as for MCP servers, and keeps docs and thumbnail changes', () => {
    const flat = { id: 'a', type: 'RestApi', docsToRemove: ['guide.md'], removeThumbnail: true };
    const mapped = mapAgentJsonMetadata(flat, asMetadata);
    assert.equal(mapped.type, 'RestApi');
    assert.deepEqual(mapped.docsToRemove, ['guide.md']);
    assert.equal(mapped.removeThumbnail, true);
    const plain = mapAgentJsonMetadata({ id: 'a' }, asMetadata);
    assert.equal(plain.type, undefined);
    assert.equal('docsToRemove' in plain, false);
    assert.equal('removeThumbnail' in plain, false);
});

test('flat JSON refuses unknown agent fields by name and ignores unknown top-level fields', () => {
    assert.throws(() => mapAgentJsonMetadata({ id: 'a', agent: { types: ['API'], skils: [] } }, asMetadata),
        { message: "Field 'agent.skils' is not allowed. Remove it." });
    assert.throws(() => mapAgentJsonMetadata(JSON.parse('{"id":"a","agent":{"__proto__":{}}}'), asMetadata),
        { message: "Field 'agent.__proto__' is not allowed. Remove it." });
    assert.throws(() => mapAgentJsonMetadata({ id: 'a', agent: 'API' }, asMetadata),
        { message: "Field 'agent' is invalid." });
    const long = `x${'y'.repeat(100)}`;
    assert.throws(() => mapAgentJsonMetadata({ id: 'a', agent: { [long]: 1 } }, asMetadata),
        { message: `Field '${`agent.${long}`.slice(0, 64)}...' is not allowed. Remove it.` });
    assert.equal(mapAgentJsonMetadata({ id: 'a', somethingElse: 1, agent: null }, asMetadata).doc.metadata.name, 'a');
});

test('flat JSON without plans leaves them unset, so an update keeps them', () => {
    assert.equal(mapAgentJsonMetadata({ id: 'a' }, asMetadata).subscriptionPlans, undefined);
    assert.deepEqual(mapAgentJsonMetadata({ id: 'a', subscriptionPlans: [] }, asMetadata).subscriptionPlans, []);
    assert.deepEqual(mapAgentJsonMetadata({ id: 'a', subscriptionPlans: [{ id: 'Gold' }] }, asMetadata).subscriptionPlans,
        [{ id: 'Gold' }]);
    // As for APIs and MCP servers, a plan is an { "id" } object, never a bare name.
    for (const plans of [['Gold'], [{}], [{ id: ' ' }], [null]]) {
        assert.throws(() => mapAgentJsonMetadata({ id: 'a', subscriptionPlans: plans }, asMetadata),
            { message: 'Each entry in subscriptionPlans must be an object with a non-empty plan id, e.g. {"id": "gold"}' });
    }
});

test('flat JSON without an id uses the agent being updated, or on create a handle from name and version', () => {
    assert.equal(flatToAgentDocument({ name: 'x' }, { id: 'stored-agent' }).metadata.name, 'stored-agent');
    assert.equal(flatToAgentDocument({ id: 'sent', name: 'x' }, { id: 'stored-agent' }).metadata.name, 'sent');
    assert.equal(flatToAgentDocument({ name: 'Invoice Agent', version: '1.0.0' }).metadata.name, 'invoiceagent-v1.0.0');
    assert.equal(flatToAgentDocument({ name: 'Invoice Agent', version: 2 }).metadata.name, 'invoiceagent-v2');
    assert.throws(() => mapAgentJsonMetadata({ name: 'Invoice agent' }, asMetadata), { message: "Field 'id' is required." });
    assert.throws(() => mapAgentJsonMetadata({ id: '', version: '1.0' }, asMetadata), { message: "Field 'id' is required." });
});

test('values the card filled and sent back unchanged stay filled from the card', () => {
    const stored = {
        definitions: { [constants.DOC_TYPES.AGENT_CARD]: { docType: constants.DOC_TYPES.AGENT_CARD, card: {} } },
        fromCard: ['displayName', 'version', 'description', 'provider'],
        listing: { displayName: 'Invoice agent', version: '1.0.0', description: 'Sorts', provider: { organization: 'Example' } },
    };
    const interfaces = [{ type: 'A2A' }];
    const same = flatToAgentDocument({ id: 'a', name: 'Invoice agent', version: '1.0.0', description: 'Sorts',
        agent: { provider: { organization: 'Example' }, interfaces } }, { stored });
    assert.deepEqual(same.spec, { interfaces });
    const changed = flatToAgentDocument({ id: 'a', name: 'New name', version: '1.0.0', description: 'Sorts',
        agent: { provider: { organization: 'Other' }, interfaces } }, { stored });
    assert.deepEqual(changed.spec, { displayName: 'New name', provider: { organization: 'Other' }, interfaces });
    // A value written in the document is kept even when it equals the stored one.
    const written = flatToAgentDocument({ id: 'a', name: 'Invoice agent' }, { stored: { ...stored, fromCard: [] } });
    assert.deepEqual(written.spec, { displayName: 'Invoice agent' });
});

test('a response shows only the public agent fields', () => {
    const stored = {
        types: ['API'], interfaces: [{ type: 'A2A' }], skills: undefined, models: [], provider: { organization: 'X' },
        agentId: 'id-1', annotations: { a: 'b' },
        fromCard: ['displayName'], cardSkills: [{ name: 'Triage' }], skillIds: { triage: 'uuid' },
    };
    assert.deepEqual(publicAgentView(stored), {
        types: ['API'], interfaces: [{ type: 'A2A' }], models: [], provider: { organization: 'X' },
        agentId: 'id-1', annotations: { a: 'b' },
    });
    assert.deepEqual(publicAgentView(undefined), {});
    assert.deepEqual(publicAgentView('not an object'), {});
});

test('definition files come from the ZIP bundle when there is one', () => {
    const fromZip = { a2aDefinition: { fileName: 'agent-card.json', buffer: Buffer.from('{}') } };
    const files = { a2aDefinition: [{ originalname: 'other.json', buffer: Buffer.from('x') }] };
    assert.equal(collectAgentUploads(files, { agentDefinitions: fromZip }), fromZip);
});

test('multipart definition parts are collected by field, with only the base file name', () => {
    const uploads = collectAgentUploads({
        a2aDefinition: [{ originalname: '../../cards/agent-card.json', buffer: Buffer.from('{}') }],
        restDefinition: [{ originalname: 'openapi.yaml', buffer: Buffer.from('openapi: 3.0.0') }],
        definition: [{ originalname: 'legacy.json', buffer: Buffer.from('{}') }],
        metadata: [{ originalname: 'agent.yaml', buffer: Buffer.from('kind: Agent') }],
        docs: [{ originalname: 'guide.md', buffer: Buffer.from('# Guide') }],
        eventDefinition: [],
        localDefinition: 'not a list',
    });

    assert.deepEqual(Object.keys(uploads).sort(), ['a2aDefinition', 'definition', 'restDefinition']);
    assert.equal(uploads.a2aDefinition.fileName, 'agent-card.json');
    assert.equal(uploads.restDefinition.buffer.toString(), 'openapi: 3.0.0');
});

test('a definition field with two files is refused, and no files means no uploads', () => {
    assert.throws(() => collectAgentUploads({
        restDefinition: [{ originalname: 'a.yaml', buffer: Buffer.from('') }, { originalname: 'b.yaml', buffer: Buffer.from('') }],
    }), { message: "Field 'restDefinition' takes one file." });
    const long = `${'x'.repeat(100)}Definition`;
    assert.throws(() => collectAgentUploads({
        [long]: [{ originalname: 'a', buffer: Buffer.from('') }, { originalname: 'b', buffer: Buffer.from('') }],
    }), { message: `Field '${long.slice(0, 64)}...' takes one file.` });

    assert.deepEqual(collectAgentUploads(undefined), {});
    assert.deepEqual(collectAgentUploads([]), {});
    assert.deepEqual(collectAgentUploads({}, { agentDefinitions: 'not an object' }), {});
});

test('the stored state has each definition type, the parsed card and the skill ids', async () => {
    const card = { name: 'Invoice agent', skills: [{ id: 'triage' }] };
    storedRows = [
        { type: AGENT_CARD, file_content: Buffer.from(JSON.stringify(card)) },
        { type: API_DEFINITION, file_content: Buffer.from('openapi: 3.0.0') },
    ];
    apiRow = { metadata_search: JSON.stringify({ agent: { skillIds: { triage: 'skill-uuid-1' } } }) };

    const state = await loadExistingAgentState('org-1', 'api-1');

    assert.deepEqual(state.definitions[AGENT_CARD], { docType: AGENT_CARD, card });
    assert.deepEqual(state.definitions[API_DEFINITION], { docType: API_DEFINITION, card: null });
    assert.deepEqual(state.skillIds, { triage: 'skill-uuid-1' });
    assert.deepEqual(state.fromCard, []);
    assert.deepEqual(calls[0].slice(0, 3), ['list', 'org-1', 'api-1']);
});

test('a stored card that starts with a byte-order mark is read like an uploaded one', async () => {
    const card = { name: 'Invoice agent' };
    storedRows = [{ type: AGENT_CARD, file_content: Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), Buffer.from(JSON.stringify(card))]) }];

    const state = await loadExistingAgentState('org-1', 'api-1');

    assert.deepEqual(state.definitions[AGENT_CARD], { docType: AGENT_CARD, card });
});

test('a stored card that is not JSON is kept as a definition without a card, and logged', async () => {
    storedRows = [{ type: AGENT_CARD, file_content: Buffer.from('not json') }];

    const state = await loadExistingAgentState('org-1', 'api-1');

    assert.deepEqual(state.definitions[AGENT_CARD], { docType: AGENT_CARD, card: null });
    assert.equal(warnings.length, 1);
    assert.deepEqual(warnings[0][1], { apiId: 'api-1' });
});

test('an agent with no stored metadata has no skill ids', async () => {
    assert.deepEqual((await loadExistingAgentState('org-1', 'api-1')).skillIds, {});

    apiRow = { metadata_search: JSON.stringify({ agent: { skillIds: ['not', 'a', 'map'] } }) };
    assert.deepEqual((await loadExistingAgentState('org-1', 'api-1')).skillIds, {});
});

test('nothing is stored when there is nothing prepared', async () => {
    await storeAgentDefinitions(null, 'api-1', 'org-1', 'admin', {});
    assert.deepEqual(calls, []);
});

test('stored definitions that are replaced or no longer kept are deleted first', async () => {
    storedRows = [
        { type: AGENT_CARD },              // replaced by a new upload
        { type: API_DEFINITION },          // kept, no new upload
        { type: AGENT_EVENT_DEFINITION },  // dropped: its interface was removed
    ];
    const prepared = {
        definitions: [{ docType: AGENT_CARD, fileName: 'card.json', buffer: Buffer.from('{"name":"x"}') }],
        keep: new Set([AGENT_CARD, API_DEFINITION]),
    };

    await storeAgentDefinitions(prepared, 'api-1', 'org-1', 'admin', {});

    assert.deepEqual(calls[0], ['list', 'org-1', 'api-1', { withContent: false }]);
    assert.deepEqual(calls.filter((c) => c[0] === 'delete').map((c) => c[1]), [AGENT_CARD, AGENT_EVENT_DEFINITION]);
    assert.deepEqual(calls.at(-1), ['store', 'agent-card.json', 'api-1', AGENT_CARD, 'admin', '{"name":"x"}']);
});

test('each definition is stored under its fixed name, as JSON or YAML', async () => {
    const definition = (docType, fileName, content) => ({ docType, fileName, buffer: Buffer.from(content) });
    const prepared = {
        definitions: [
            definition(AGENT_LOCAL_DEFINITION, 'setup.md', '# Run it'),
            definition(API_DEFINITION, 'spec.JSON', '{}'),
            definition(API_DEFINITION, 'spec.yml', '{"looks":"like json"}'),
            definition(AGENT_EVENT_DEFINITION, 'events.yaml', 'asyncapi: 3.0.0'),
            definition(AGENT_EVENT_DEFINITION, 'events', '  {"asyncapi":"3.0.0"}'),
            definition(API_DEFINITION, '', 'openapi: 3.0.0'),
        ],
        keep: new Set(),
    };

    await storeAgentDefinitions(prepared, 'api-1', 'org-1', 'admin', {});

    assert.deepEqual(calls.filter((c) => c[0] === 'store').map((c) => c[1]), [
        'run-locally.md', 'openapi.json', 'openapi.yaml', 'asyncapi.yaml', 'asyncapi.json', 'openapi.yaml',
    ]);
});
