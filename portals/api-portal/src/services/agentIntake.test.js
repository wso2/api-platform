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

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-intake-'));
// Importing the module opens the configured database, so point it at one in tmpDir and close it at the end.
test.after(async () => {
    await require('../db/driver').close();
    fs.rmSync(tmpDir, { recursive: true, force: true });
});
const cfgFile = path.join(tmpDir, 'config.toml');
fs.writeFileSync(cfgFile, `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(path.join(tmpDir, 'portal.db'))}
`);
process.argv.push('--config', cfgFile);

const constants = require('../utils/constants');
const { prepareAgentArtifact, assertAgentMarkdownSize } = require('./agentIntake');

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

test('a default card URL sent back is dropped before its length is checked; a given one is still checked', () => {
    const productionUrl = `${URL}/${'p'.repeat(255 - URL.length - 1)}`;
    const withCard = (cardUrl) => ({ agentSpec: { types: ['API'], interfaces: [{ type: 'A2A', cardUrl, endpoints: { productionUrl } }] } });
    const card = { ...CARD, supportedInterfaces: [{ ...CARD.supportedInterfaces[0], url: productionUrl }] };
    const meta = prepare(withCard(`${productionUrl}/.well-known/agent-card.json`), card);
    assert.equal(meta.agent.interfaces[0].cardUrl, undefined);
    assert.throws(() => prepare(withCard(`${productionUrl}/card.json`), card), /cardUrl.*too long/);
});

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

test('on create, empty labels stay empty, as for APIs; an empty reference id counts as absent', () => {
    const meta = prepare({ labels: [], referenceId: '  ' });
    assert.deepEqual(meta.labels, []);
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

test('card name and version length errors come with the other problems, in one response', () => {
    const badEndpoint = {
        agentSpec: { types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: 'ftp://agents.example.com/a' } }] },
    };
    assert.throws(() => prepare(badEndpoint, { ...CARD, name: 'n'.repeat(256), version: '1'.repeat(31) }), (err) => {
        const messages = err.errors.map((entry) => entry.message);
        assert.ok(messages.some((message) => message.includes("'spec.interfaces[0].endpoints.productionUrl'")), messages.join(' | '));
        assert.ok(messages.includes("Field 'spec.displayName' is too long."), messages.join(' | '));
        assert.ok(messages.includes("Field 'spec.version' is too long."), messages.join(' | '));
        return true;
    });
    // A name and version given in the spec win, so the card's long ones are not checked.
    const named = {
        agentSpec: { types: ['API'], displayName: 'Invoice agent', version: '2.0.0',
            interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] },
    };
    assert.equal(prepare(named, { ...CARD, name: 'n'.repeat(256), version: '1'.repeat(31) }).name, 'Invoice agent');
});

test('an empty object or list in a text field is stored as absent, not as "{}" or "[]"', () => {
    for (const existing of [null, { definitions: {}, skillIds: {} }]) {
        const meta = prepare({
            agentSpec: { types: ['API'], referenceId: {}, status: [],
                businessInformation: { businessOwner: [], businessOwnerEmail: {}, technicalOwner: 'Tech' },
                interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] },
            referenceId: {}, status: [],
            owners: { businessOwner: [], businessOwnerEmail: {}, technicalOwner: 'Tech', technicalOwnerEmail: undefined },
        }, CARD, existing);
        assert.equal(meta.referenceId, undefined);
        assert.equal(meta.status, undefined);
        assert.equal(meta.owners.businessOwner, undefined);
        assert.equal(meta.owners.businessOwnerEmail, undefined);
        assert.equal(meta.owners.technicalOwner, 'Tech');
    }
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

test('flat JSON errors name the fields as the caller sent them, not the document fields', () => {
    const { mapAgentJsonMetadata } = require('./agentIntake');
    const local = { localDefinition: { fileName: 'run-locally.md', buffer: Buffer.from('# Run') } };
    const messagesOf = (flat) => {
        try {
            prepareAgentArtifact(mapAgentJsonMetadata(flat, mapDocument), local, null);
        } catch (error) {
            return [error.message, ...(error.errors || []).map((entry) => entry.message)].join(' | ');
        }
        assert.fail('expected a validation error');
    };
    const long = messagesOf({ id: 'invoice-agent', name: 'n'.repeat(256), version: '1'.repeat(31), agent: { types: ['LOCAL'] } });
    assert.ok(long.includes("Field 'name' is too long."), long);
    assert.ok(long.includes("Field 'version' is too long."), long);
    assert.ok(!long.includes('spec.'), long);

    const types = messagesOf({ id: 'invoice-agent', name: 'x', version: '1', agent: { types: ['API'] } });
    assert.ok(types.includes("'agent.types'") && types.includes('agent.interfaces'), types);
    assert.ok(!types.includes('spec.'), types);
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

    // With a new card, the name and version sent are kept; one left out comes from that card.
    const newCard = flatToAgentDocument({ ...withCard, version: undefined }, { id: 'a', stored, newCard: true });
    assert.equal(newCard.spec.displayName, 'Card name');
    assert.equal(newCard.spec.version, undefined);

    const mapped = mapAgentJsonMetadata(restOnly, mapDocument, { id: 'a', stored });
    assert.equal(mapped.subscriptionPlans, undefined);
});

test('agent Markdown (landing page and .md documents) may be at most 100 KiB; other files are not limited here', () => {
    const LIMIT = 102400;
    const big = 'a'.repeat(LIMIT + 1);
    assertAgentMarkdownSize([
        { fileName: 'guide.md', content: Buffer.from('a'.repeat(LIMIT)) },
        { fileName: 'diagram.png', content: Buffer.from(big) },
        { fileName: 'notes.pdf', buffer: Buffer.from(big) },
    ]);
    const tooLarge = (files, name) => assert.throws(() => assertAgentMarkdownSize(files), (err) => {
        assert.equal(err.statusCode ?? err.code, 413);
        assert.match(err.description || err.message, new RegExp(`'${name}' is too large`));
        return true;
    });
    tooLarge([{ fileName: 'guide.md', content: Buffer.from(big) }], 'guide.md');
    tooLarge([{ fileName: 'landing.hbs', type: constants.DOC_TYPES.API_LANDING, content: big }], 'landing.hbs');
    tooLarge([{ originalname: 'docs/Setup.MARKDOWN', buffer: Buffer.from(big) }], 'Setup.MARKDOWN');
});
