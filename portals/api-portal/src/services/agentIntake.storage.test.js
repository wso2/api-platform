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
 * The parts of agent intake around validation: reading the request's metadata and
 * files, loading what is stored for an agent, and storing its definition files.
 * The DAOs are replaced, so what is asserted is what intake reads and writes.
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
    mapAgentJsonMetadata, collectAgentUploads, loadExistingAgentState, storeAgentDefinitions,
} = require('./agentIntake');

const { AGENT_CARD, API_DEFINITION, AGENT_EVENT_DEFINITION, AGENT_LOCAL_DEFINITION } = constants.DOC_TYPES;

test.beforeEach(() => {
    storedRows = [];
    apiRow = null;
    calls = [];
    warnings.length = 0;
});

test('JSON metadata must be an Agent document before it is mapped', () => {
    const mapped = mapAgentJsonMetadata({ kind: 'Agent', metadata: { name: 'a' } }, (doc) => ({ mapped: doc.metadata.name }));
    assert.deepEqual(mapped, { mapped: 'a' });

    for (const parsed of [null, [], 'Agent', { kind: 'RestApi' }, {}]) {
        assert.throws(() => mapAgentJsonMetadata(parsed, () => assert.fail('mapped a non-agent')),
            { message: "Field 'kind' must be 'Agent'." });
    }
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
    assert.deepEqual(calls[0].slice(0, 3), ['list', 'org-1', 'api-1']);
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
