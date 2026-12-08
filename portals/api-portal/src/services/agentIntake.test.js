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

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-intake-'));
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

const constants = require('../utils/constants');
const { prepareAgentArtifact } = require('./agentIntake');

const URL = 'https://agents.example.com/a';
const CARD = {
    name: 'Invoice agent', version: '1.0.0', description: 'Sorts invoices',
    supportedInterfaces: [{ url: `${URL}/rpc`, protocolBinding: 'JSONRPC', protocolVersion: '1.0' }],
    skills: [
        { id: 'triage', name: 'Triage', description: 'Sorts invoices', tags: ['finance', ' '] },
        { id: 'nameless' },
        'not a skill',
    ],
};
const upload = (content) => ({ fileName: 'agent-card.json', buffer: Buffer.from(JSON.stringify(content)) });

function prepare(extra = {}, card = CARD, existing = null) {
    const apiMetadata = {
        agentDocumentMetadata: { name: 'invoice-agent' },
        agentSpec: { types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] },
        ...extra,
    };
    prepareAgentArtifact(apiMetadata, { a2aDefinition: upload(card) }, existing);
    return apiMetadata;
}

test('the card fills the listing and its skills are kept on the agent for the listing', () => {
    const meta = prepare();
    assert.equal(meta.name, 'Invoice agent');
    assert.deepEqual(meta.agent.fromCard, ['displayName', 'version', 'description']);
    assert.deepEqual(meta.agent.cardSkills, [
        { name: 'Triage', description: 'Sorts invoices', tags: ['finance'] },
        { name: 'nameless' },
    ]);
    // The agent's own skills stay YAML skills only.
    assert.equal(meta.agent.skills, undefined);
});

test('a card without skills keeps no card skills', () => {
    assert.equal(prepare({}, { ...CARD, skills: [] }).agent.cardSkills, undefined);
});

test('on update, empty labels and reference id clear them', () => {
    const meta = prepare({ labels: [], referenceId: '' }, CARD, { definitions: {}, skillIds: {} });
    assert.deepEqual(meta.labels, []);
    assert.equal(meta.referenceId, '');
});

test('on create, empty labels and reference id count as absent', () => {
    const meta = prepare({ labels: [], referenceId: '  ' });
    assert.equal(meta.labels, undefined);
    assert.equal(meta.referenceId, undefined);
    const kept = prepare({ labels: ['partners'], referenceId: 'ref-1' });
    assert.deepEqual(kept.labels, ['partners']);
    assert.equal(kept.referenceId, 'ref-1');
});

test('a request without an agent spec is refused as not an Agent document', () => {
    assert.throws(() => prepareAgentArtifact({ agentDocumentMetadata: { name: 'x' } }, {}, null),
        { message: "Field 'kind' must be 'Agent'." });
});

test('a card name or version too long for the listing is refused, naming the YAML field', () => {
    assert.throws(() => prepare({}, { ...CARD, name: 'n'.repeat(256) }), { message: "Field 'spec.displayName' is too long." });
    assert.throws(() => prepare({}, { ...CARD, version: '1'.repeat(31) }), { message: "Field 'spec.version' is too long." });
    assert.throws(() => prepare({}, { ...CARD, name: 'n'.repeat(256), version: '1'.repeat(31) }), (err) => {
        assert.deepEqual(err.errors.map((entry) => entry.message),
            ["Field 'spec.displayName' is too long.", "Field 'spec.version' is too long."]);
        return true;
    });
});

test('a card description too long for the listing is shortened, not refused', () => {
    const meta = prepare({}, { ...CARD, description: 'd'.repeat(2000) });
    assert.equal(meta.description, 'd'.repeat(1023));
});

test('an agent accepted with warnings is logged with them', (t) => {
    const info = t.mock.method(require('../config/logger'), 'info', () => {});
    const elsewhere = { ...CARD, supportedInterfaces: [{ url: 'https://elsewhere.example.com/rpc', protocolBinding: 'JSONRPC', protocolVersion: '1.0' }] };
    prepare({ handle: 'invoice-agent' }, elsewhere);
    const call = info.mock.calls.find((c) => c.arguments[0] === 'Agent accepted with warnings');
    assert.ok(call, 'logged');
    assert.equal(call.arguments[1].handle, 'invoice-agent');
    assert.deepEqual(call.arguments[1].warnings, ['The agent card has URLs outside the A2A interface endpoints.']);
});

test('a card provider URL that is not http(s), or has credentials, is left out with a warning', (t) => {
    const info = t.mock.method(require('../config/logger'), 'info', () => {});
    for (const url of ['javascript:alert(1)', 'https://user:pass@example.com', `https://example.com/${'p'.repeat(2048)}`]) {
        info.mock.resetCalls();
        const meta = prepare({ handle: 'invoice-agent' }, { ...CARD, provider: { organization: 'Example', url } });
        assert.deepEqual(meta.agent.provider, { organization: 'Example' });
        assert.deepEqual(meta.agent.fromCard, ['displayName', 'version', 'description', 'provider']);
        const call = info.mock.calls.find((c) => c.arguments[0] === 'Agent accepted with warnings');
        assert.ok(call, `warned for ${url.slice(0, 30)}`);
        assert.ok(call.arguments[1].warnings.some((w) => w.includes('provider URL')));
    }
    const kept = prepare({}, { ...CARD, provider: { organization: 'Example', url: 'https://example.com' } });
    assert.deepEqual(kept.agent.provider, { organization: 'Example', url: 'https://example.com' });
});

test('a skill id named __proto__ keeps its own id', () => {
    const { assignSkillIds } = require('./agentIntake');
    const ids = assignSkillIds([{ id: '__proto__' }, { id: 'triage' }], null, JSON.parse('{"__proto__":"kept-uuid"}'));
    assert.deepEqual(Object.keys(ids), ['__proto__', 'triage']);
    assert.equal(ids.__proto__, 'kept-uuid');
    assert.deepEqual(Object.keys(JSON.parse(JSON.stringify(ids))), ['__proto__', 'triage']);
});

// The agent part of the service's document mapping.
const mapDocument = (doc) => {
    const mapped = { handle: doc.metadata.name, name: doc.spec.displayName, version: doc.spec.version,
        subscriptionPlans: (doc.spec.subscriptionPlans || []).map((id) => ({ id })) };
    Object.defineProperty(mapped, 'agentSpec', { value: doc.spec, enumerable: false });
    Object.defineProperty(mapped, 'agentDocumentMetadata', { value: doc.metadata, enumerable: false });
    return mapped;
};

test('flat JSON without plans keeps the current plans; a document without plans has none', () => {
    const { mapAgentJsonMetadata } = require('./agentIntake');
    const flat = { id: 'invoice-agent', agent: { types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] } };
    const meta = mapAgentJsonMetadata(flat, mapDocument);
    prepareAgentArtifact(meta, { a2aDefinition: upload(CARD) }, null);
    assert.equal(meta.subscriptionPlans, undefined);

    const localOnly = mapAgentJsonMetadata({ id: 'invoice-agent', name: 'Invoice agent', version: '1', agent: { types: ['LOCAL'] } }, mapDocument);
    prepareAgentArtifact(localOnly, { localDefinition: { fileName: 'run-locally.md', buffer: Buffer.from('# Run') } }, null);
    assert.deepEqual(localOnly.subscriptionPlans, []);

    const doc = mapDocument({ metadata: { name: 'invoice-agent' }, spec: { ...flat.agent } });
    doc.subscriptionPlans = undefined;
    prepareAgentArtifact(doc, { a2aDefinition: upload(CARD) }, null);
    assert.deepEqual(doc.subscriptionPlans, []);
});

test('flat JSON errors name the handle id', () => {
    const { mapAgentJsonMetadata } = require('./agentIntake');
    const meta = mapAgentJsonMetadata({ id: 'Not A Handle', name: 'x', version: '1', agent: { types: ['LOCAL'] } }, mapDocument);
    assert.throws(() => prepareAgentArtifact(meta, { localDefinition: { fileName: 'run-locally.md', buffer: Buffer.from('# Run') } }, null),
        { message: "Field 'id' is invalid." });
});

test('a GET response sent back keeps the values the card filled linked to the card', () => {
    const { mapAgentJsonMetadata, publicAgentView } = require('./agentIntake');
    const card = { ...CARD, provider: { organization: 'Example', url: 'https://example.com' } };
    const created = mapAgentJsonMetadata({ id: 'invoice-agent',
        agent: { types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] } }, mapDocument);
    prepareAgentArtifact(created, { a2aDefinition: upload(card) }, null);
    assert.deepEqual(created.agent.fromCard, ['displayName', 'version', 'description', 'provider']);

    const stored = {
        definitions: { [constants.DOC_TYPES.AGENT_CARD]: { docType: constants.DOC_TYPES.AGENT_CARD, card } },
        skillIds: created.agent.skillIds,
        fromCard: created.agent.fromCard,
        listing: { displayName: created.name, version: created.version, description: created.description,
            provider: created.agent.provider },
    };
    const getResponse = JSON.parse(JSON.stringify({
        id: 'invoice-agent', name: created.name, version: created.version, description: created.description,
        type: 'Agent', status: 'PUBLISHED', agentVisibility: 'VISIBLE', title: null, remotes: [],
        agent: publicAgentView(created.agent), endPoints: created.endPoints, subscriptionPlans: [],
        createdAt: '2026-01-01T00:00:00Z',
    }));
    const updated = mapAgentJsonMetadata(getResponse, mapDocument, { id: 'invoice-agent', stored });
    prepareAgentArtifact(updated, {}, stored);
    assert.deepEqual(updated.agent.fromCard, created.agent.fromCard);
    assert.equal(updated.name, 'Invoice agent');
    assert.deepEqual(updated.agent.provider, card.provider);
});

test('values from the card are kept when the agent drops its A2A interface or plans are null', () => {
    const { flatToAgentDocument, mapAgentJsonMetadata } = require('./agentIntake');
    const stored = {
        definitions: { [constants.DOC_TYPES.AGENT_CARD]: { docType: constants.DOC_TYPES.AGENT_CARD, card: {} } },
        fromCard: ['displayName', 'version'],
        listing: { displayName: 'Card name', version: '1.0' },
    };
    const restOnly = {
        id: 'a', name: 'Card name', version: '1.0', subscriptionPlans: null,
        agent: { types: ['API'], interfaces: [{ type: 'REST', endpoints: { productionUrl: 'https://agents.example.com/r' } }] },
    };
    const doc = flatToAgentDocument(restOnly, { id: 'a', stored });
    assert.equal(doc.spec.displayName, 'Card name');
    assert.equal(doc.spec.version, '1.0');

    const withCard = { ...restOnly, agent: { ...restOnly.agent, interfaces: [{ type: 'A2A', endpoints: { productionUrl: 'https://agents.example.com/a' } }] } };
    const linked = flatToAgentDocument(withCard, { id: 'a', stored });
    assert.equal(linked.spec.displayName, undefined);

    const mapped = mapAgentJsonMetadata(restOnly, mapDocument, { id: 'a', stored });
    assert.equal(mapped.subscriptionPlans, undefined);
});
