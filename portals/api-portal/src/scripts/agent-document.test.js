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
 * The flat JSON Settings → Agents builds from its form. Every request built here is mapped by the
 * server's own flat-JSON mapping and run through its validator, so the form can't drift from the rules.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-document-'));
// Importing the intake module opens the configured database, so point it at one in tmpDir and close it at the end.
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

const { formFromAgent, applyForm, withStatus, errorMessages, skillId, fieldFor, defaultCardUrl } = require('./agent-document');
const { validateAgentArtifact } = require('../services/agentArtifactValidation');
const { flatToAgentDocument } = require('../services/agentIntake');

const CARD = { name: 'Card name', version: '1.0.0', description: 'From the card', skills: [{ id: 's', name: 'S', description: 'd' }] };
const file = (content) => ({ fileName: 'x', buffer: Buffer.from(typeof content === 'string' ? content : JSON.stringify(content)) });
const ASYNCAPI = 'asyncapi: 3.0.0\ninfo: {title: t, version: "1"}\n';
const OPENAPI = 'openapi: 3.1.0\ninfo: {title: t, version: "1"}\npaths: {}\n';

function valid(flat, uploads = {}, existing) {
    const doc = flatToAgentDocument(flat);
    return validateAgentArtifact(doc.metadata, doc.spec, uploads, { maxDefinitionBytes: 1 << 20, existing });
}

const blank = () => ({ ...formFromAgent(null), handle: 'triage', displayName: 'Triage', version: 'v1', description: 'Triages.' });

// A GET /agents/{id} response, as the server sends it.
const response = (extra = {}) => ({
    id: 'triage', type: 'Agent', name: 'Triage', version: 'v1', description: 'Triages.', status: 'PUBLISHED',
    agentVisibility: 'VISIBLE', labels: ['default'], tags: [], subscriptionPlans: [], owners: {},
    agent: { types: ['API'], interfaces: [{ type: 'REST', protocol: 'CUSTOM', endpoints: { productionUrl: 'https://r.example.com' } }] },
    ...extra,
});

test('a new A2A agent sends only its URLs; the card supplies transports, auth and skills', () => {
    const form = { ...blank(), a2a: { productionUrl: 'https://a.example.com' },
        skills: [{ name: 'X', description: 'y' }], subscriptionPlans: ['Gold'] };
    const flat = applyForm(null, form);
    assert.equal(flat.type, 'Agent');
    assert.deepEqual(flat.agent.types, ['API']);
    assert.deepEqual(flat.agent.interfaces, [{ type: 'A2A', endpoints: { productionUrl: 'https://a.example.com' } }]);
    assert.equal(flat.agent.skills, undefined);
    assert.deepEqual(flat.subscriptionPlans, [{ id: 'Gold' }]);
    assert.ok(valid(flat, { a2aDefinition: file(CARD) }));
});

test('without A2A, skills are written in the request', () => {
    const form = { ...blank(), rest: { productionUrl: 'https://r.example.com' },
        skills: [{ name: 'Triage an invoice', description: 'Checks it.', examples: ['INV-9', ' '] }] };
    const flat = applyForm(null, form);
    assert.deepEqual(flat.agent.skills, [{ id: 'triage-an-invoice', name: 'Triage an invoice', description: 'Checks it.', examples: ['INV-9'] }]);
    assert.ok(valid(flat, { restDefinition: file(OPENAPI) }));
});

test('every way at once, with the required files', () => {
    const form = { ...blank(), a2a: { productionUrl: 'https://a.example.com' }, rest: { productionUrl: 'https://r.example.com', protocol: 'OPENAI_CHAT' },
        event: true, local: true, skills: [{ name: 'S', description: 'd' }] };
    const flat = applyForm(null, form);
    assert.deepEqual(flat.agent.types, ['API', 'EVENT', 'LOCAL']);
    assert.deepEqual(flat.agent.interfaces.map((i) => i.type), ['A2A', 'REST', 'EVENT']);
    assert.ok(valid(flat, { a2aDefinition: file(CARD), restDefinition: file(OPENAPI), eventDefinition: file(ASYNCAPI),
        localDefinition: file('# Run it\n') }));
});

test('the card URL: sent only when typed; the default the response shows opens as an empty field', () => {
    const typed = 'https://gw.example.com/triage/card.json';
    const flat = applyForm(null, { ...blank(), a2a: { productionUrl: 'https://a.example.com', cardUrl: typed } });
    assert.equal(flat.agent.interfaces[0].cardUrl, typed);
    assert.ok(valid(flat, { a2aDefinition: file(CARD) }));
    // A typed URL opens as typed and is sent back.
    const withTyped = response({ agent: { types: ['API'], interfaces: [{ type: 'A2A', cardUrl: typed,
        endpoints: { productionUrl: 'https://a.example.com' } }] } });
    assert.equal(formFromAgent(withTyped).a2a.cardUrl, typed);
    assert.equal(applyForm(withTyped, formFromAgent(withTyped)).agent.interfaces[0].cardUrl, typed);
    // The default the response fills in opens empty, so it keeps following the production URL.
    const withDefault = response({ agent: { types: ['API'], interfaces: [{ type: 'A2A',
        cardUrl: 'https://a.example.com/.well-known/agent-card.json', endpoints: { productionUrl: 'https://a.example.com/' } }] } });
    assert.equal(formFromAgent(withDefault).a2a.cardUrl, '');
    assert.equal(applyForm(withDefault, formFromAgent(withDefault)).agent.interfaces[0].cardUrl, undefined);
    assert.equal(defaultCardUrl('https://a.example.com/x/'), 'https://a.example.com/x/.well-known/agent-card.json');
    assert.equal(defaultCardUrl('not a url'), '');
    assert.equal(fieldFor("Field 'agent.interfaces[0].cardUrl' must be an http or https URL.", flat), 'a2a.cardUrl');
});

test('the form and the server give the same default card URL', () => {
    const server = require('../utils/agentCardUrl').defaultCardUrl;
    for (const productionUrl of ['https://A.example.com/x/', 'https://a.example.com', 'https://a.example.com/x?r=us#f', 'http://a.example.com:8080/x//']) {
        assert.equal(defaultCardUrl(productionUrl), server({ type: 'A2A', endpoints: { productionUrl } }), productionUrl);
    }
});

test('the Status field round-trips, and anything but DEPRECATED saves as PUBLISHED', () => {
    const form = { ...blank(), rest: { productionUrl: 'https://r.example.com' }, status: 'DEPRECATED' };
    const flat = applyForm(null, form);
    assert.equal(flat.status, 'DEPRECATED');
    assert.equal(formFromAgent(flat).status, 'DEPRECATED');
    assert.equal(applyForm(flat, { ...formFromAgent(flat), status: 'PUBLISHED' }).status, 'PUBLISHED');
    assert.equal(applyForm(null, { ...form, status: 'BOGUS' }).status, 'PUBLISHED');
});

test('plans are { id } objects, and an agent that is not called sends none', () => {
    assert.deepEqual(formFromAgent(response({ subscriptionPlans: [{ id: 'Gold' }] })).subscriptionPlans, ['Gold']);
    const flat = applyForm(null, { ...blank(), local: true, subscriptionPlans: ['Gold'] });
    assert.deepEqual(flat.subscriptionPlans, []);
    assert.ok(valid(flat, { localDefinition: file('# Run\n') }));
});

test('edit keeps what the form does not show', () => {
    const base = response({ refId: 'ref-1', owners: { technicalOwner: 'Tess' },
        agent: { types: ['API'], provider: { organization: 'Acme' }, annotations: { a: 'b' },
            models: [{ provider: 'Anthropic', name: 'claude' }],
            skills: [{ id: 'draft', name: 'Draft', description: 'Drafts', tags: ['writing'] }],
            interfaces: [{ type: 'REST', protocol: 'CUSTOM', endpoints: { productionUrl: 'https://r.example.com' } }] } });
    const flat = applyForm(base, formFromAgent(base));
    assert.equal(flat.refId, 'ref-1');
    assert.deepEqual(flat.agent.provider, { organization: 'Acme' });
    assert.deepEqual(flat.agent.annotations, { a: 'b' });
    assert.deepEqual(flat.agent.skills, base.agent.skills);
    assert.deepEqual(flat.agent.models, base.agent.models);
    assert.deepEqual(flat.agent.interfaces, base.agent.interfaces);
    assert.ok(valid(flat, {}, { definitions: { API_DEFINITION: {} } }));
});

test('removing an interface removes it from the request', () => {
    const base = response({ agent: { types: ['API', 'EVENT'],
        interfaces: [{ type: 'REST', endpoints: { productionUrl: 'https://r.example.com' } }, { type: 'EVENT' }] } });
    const flat = applyForm(base, { ...formFromAgent(base), event: false });
    assert.deepEqual(flat.agent.types, ['API']);
    assert.deepEqual(flat.agent.interfaces.map((i) => i.type), ['REST']);
});

test('status changes send the response back with the new status', () => {
    const base = response({ tags: ['a'] });
    const out = withStatus(base, 'DEPRECATED');
    assert.equal(out.status, 'DEPRECATED');
    assert.deepEqual(out.tags, ['a']);
    assert.equal(base.status, 'PUBLISHED');
    assert.equal(withStatus({}, 'DEPRECATED'), null);
});

test('ownership goes in owners, and an emptied field is left out', () => {
    const owners = { technicalOwner: 'Tess', technicalOwnerEmail: 'tess@example.com', businessOwner: '', businessOwnerEmail: ' ' };
    const flat = applyForm(null, { ...blank(), rest: { productionUrl: 'https://r.example.com' }, owners });
    assert.deepEqual(flat.owners, { technicalOwner: 'Tess', technicalOwnerEmail: 'tess@example.com' });
    assert.ok(valid(flat, { restDefinition: file(OPENAPI) }));
    assert.equal(formFromAgent(flat).owners.technicalOwnerEmail, 'tess@example.com');
    assert.equal(formFromAgent(flat).owners.businessOwner, '');
    assert.deepEqual(applyForm(flat, { ...formFromAgent(flat), owners: {} }).owners, {});
});

test('a server message is placed under the form field it names', () => {
    const sent = { agent: { interfaces: [{ type: 'REST' }, { type: 'A2A' }] } };
    assert.equal(fieldFor("Field 'version' is required.", sent), 'version');
    assert.equal(fieldFor("Field 'id' is invalid.", sent), 'handle');
    assert.equal(fieldFor("Field 'agent.interfaces[1].endpoints.productionUrl' is invalid.", sent), 'a2a.productionUrl');
    assert.equal(fieldFor("Field 'agent.interfaces[0].endpoints.sandboxUrl' is invalid.", sent), 'rest.sandboxUrl');
    assert.equal(fieldFor("Field 'agent.interfaces[0].protocol' is too long.", sent), 'rest.protocol');
    assert.equal(fieldFor("Field 'owners.technicalOwnerEmail' is invalid.", sent), 'owners.technicalOwnerEmail');
    assert.equal(fieldFor("Field 'agent.skills[0].name' is required.", sent), 'skills');
    assert.equal(fieldFor("Field 'subscriptionPlans[0]' names an unknown plan.", sent), 'plans');
    assert.equal(fieldFor("Field 'eventDefinition' is required with an EVENT interface.", sent), 'file.event');
    assert.equal(fieldFor('Thumbnail must be a PNG or JPEG image.', sent), 'thumbnail');
    assert.equal(fieldFor("Field 'colour' is not allowed. Remove it.", sent), null);
    assert.equal(fieldFor('Something else went wrong.', sent), null);
});

test('error messages list every problem', () => {
    assert.deepEqual(errorMessages({ errors: [{ message: 'A' }, { message: 'B' }] }), ['A', 'B']);
    assert.deepEqual(errorMessages({ description: 'Not found' }), ['Not found']);
    assert.deepEqual(errorMessages(null, 'Failed'), ['Failed']);
    assert.equal(skillId('  Route for approval! '), 'route-for-approval');
});

test('models come from the form, and an emptied row is dropped', () => {
    const base = response({ agent: { types: ['API'], models: [{ provider: 'Anthropic', name: 'claude' }],
        interfaces: [{ type: 'REST', endpoints: { productionUrl: 'https://r.example.com' } }] } });
    const form = formFromAgent(base);
    assert.deepEqual(form.models, [{ provider: 'Anthropic', name: 'claude' }]);
    const flat = applyForm(base, { ...form, models: [{ provider: ' OpenAI ', name: '' }, { provider: '', name: ' ' }] });
    assert.deepEqual(flat.agent.models, [{ provider: 'OpenAI' }]);
    assert.equal(applyForm(base, { ...form, models: [] }).agent.models, undefined);
    assert.ok(valid(flat, {}, { definitions: { API_DEFINITION: {} } }));
    assert.equal(fieldFor("Field 'agent.models[0]' needs a provider or a name. Add at least one of them."), 'models');
});

test('unticking every label or tag sends an empty list, as for MCP servers', () => {
    const base = response({ labels: ['partners'], tags: ['x'] });
    const flat = applyForm(base, { ...formFromAgent(base), labels: [], tags: [] });
    assert.deepEqual(flat.labels, []);
    assert.deepEqual(flat.tags, []);
    // No label picker on the page: labels are not sent, so the stored ones stay.
    assert.equal('labels' in applyForm(base, { ...formFromAgent(base), labels: null }), false);
});
