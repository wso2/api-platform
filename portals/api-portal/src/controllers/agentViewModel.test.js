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
const { buildAgentViewModel, asyncApiSummary, kindBadges, protocolsOf } = require('./agentViewModel');

const URL = 'https://agents.example.com/a';
const CARD = {
    name: 'Card', version: '1.0.0', description: 'From the card',
    supportedInterfaces: [{ url: `${URL}/rpc`, protocolBinding: 'JSONRPC', protocolVersion: '1.0' },
        { url: `${URL}/rest`, protocolBinding: 'HTTP+JSON', protocolVersion: '1.0' }],
    securitySchemes: { key: { apiKeySecurityScheme: { location: 'header', name: 'X-API-Key' } } },
    securityRequirements: [{ schemes: { key: { list: [] } } }],
    skills: [{ id: 'triage', name: 'Triage', description: 'Sorts invoices' }],
    extendedAgentCard: { url: 'https://secret.example.com' },
};
const OPENAPI = 'openapi: 3.1.0\ninfo: {title: t, version: "1"}\npaths:\n  /chat:\n    post: {summary: Chat}\n';
const ASYNCAPI_V3 = JSON.stringify({
    asyncapi: '3.0.0', info: { title: 'Invoices', version: '1' },
    servers: { prod: { host: 'kafka.example.com:9092', protocol: 'kafka' } },
    channels: { received: { address: 'invoices.received', messages: { InvoiceReceived: { payload: { type: 'object' } } } },
        triaged: { address: 'invoices.triaged', messages: { InvoiceTriaged: { payload: { type: 'object' } } } } },
    operations: {
        sendInvoice: { action: 'receive', channel: { $ref: '#/channels/received' } },
        publishDecision: { action: 'send', channel: { $ref: '#/channels/triaged' } },
    },
});

const agent = (fields) => ({ name: 'Agent', agent: fields });
const cardDef = (card) => ({ AGENT_CARD: { type: 'AGENT_CARD', content: Buffer.from(JSON.stringify(card)) } });
const openApiDef = (doc) => ({ API_DEFINITION: { type: 'API_DEFINITION', content: JSON.stringify(doc) } });
const restAgent = (extra = {}) => agent({ types: ['API'], interfaces: [{ type: 'REST', endpoints: { productionUrl: URL } }], ...extra });

test('one tab per interface in document order, then Run it yourself', () => {
    const vm = buildAgentViewModel(agent({
        types: ['API', 'EVENT', 'LOCAL'],
        interfaces: [
            { type: 'REST', endpoints: { productionUrl: URL } },
            { type: 'A2A', endpoints: { productionUrl: URL } },
            { type: 'EVENT' },
        ],
    }), {});
    assert.deepEqual(vm.tabs.map((t) => t.label), ['REST', 'A2A', 'Events', 'Run it yourself']);
    assert.deepEqual(vm.tabs.map((t) => t.tabId), ['agent-use-REST', 'agent-use-A2A', 'agent-use-EVENT', 'agent-run']);
    assert.equal(vm.tabs[0].isFirst, true);
    assert.equal(vm.tabsMany, true);
    assert.deepEqual(vm.badges.map((b) => b.label), ['REST', 'A2A', 'Events', 'Run it yourself']);
    assert.deepEqual(vm.badges.map((b) => b.icon), ['bi-braces', 'bi-diagram-3', 'bi-broadcast', 'bi-terminal']);
    // The portal's badge colours: REST as for REST APIs, Events as for async APIs.
    assert.deepEqual(vm.badges.map((b) => b.badgeClass), ['dp-badge--rest', 'dp-badge--a2a', 'dp-badge--ws', 'dp-badge--local']);
});

test('authentication and the example request: one panel per callable way, after Skills', () => {
    const vm = buildAgentViewModel(agent({
        types: ['API', 'EVENT', 'LOCAL'],
        interfaces: [
            { type: 'REST', endpoints: { productionUrl: URL } },
            { type: 'A2A', endpoints: { productionUrl: URL } },
            { type: 'EVENT' },
        ],
    }), cardDef(CARD));
    assert.deepEqual(vm.accessTabs.map((t) => t.label), ['REST', 'A2A']);
    assert.deepEqual(vm.accessTabs.map((t) => t.accessId), ['agent-use-REST-access', 'agent-use-A2A-access']);
    assert.equal(vm.accessTabs[0].isFirstAccess, true);
    assert.equal(vm.accessTabs[1].isFirstAccess, false);
    assert.equal(vm.accessTabsMany, true);
    assert.ok(vm.accessTabs.every((t) => t.snippet));
    assert.ok(vm.accessTabs.every((t) => !vm.tabs.some((u) => u.tabId === t.accessId)));
});

test('each interface uses the definition file of its type; skills come from the card', () => {
    const vm = buildAgentViewModel(agent({
        types: ['API'],
        interfaces: [
            { type: 'A2A', endpoints: { productionUrl: URL } },
            { type: 'REST', endpoints: { productionUrl: URL } },
        ],
    }), {
        AGENT_CARD: { type: 'AGENT_CARD', content: Buffer.from(JSON.stringify(CARD)) },
        API_DEFINITION: { type: 'API_DEFINITION', content: OPENAPI },
    });
    const [a2a, chat] = vm.tabs;
    assert.equal(vm.skills.source, 'card');
    assert.deepEqual(vm.skills.items.map((s) => s.name), ['Triage']);
    assert.deepEqual(a2a.bindings, ['JSONRPC', 'HTTP+JSON']);
    assert.ok(a2a.a2aInfo.endsWith('Transports: JSON-RPC, HTTP+JSON'), a2a.a2aInfo);
    // No cardUrl in the YAML: the A2A well-known path under the production address (A2A section 8.2).
    assert.equal(a2a.cardUrl, 'https://agents.example.com/a/.well-known/agent-card.json');
    assert.ok(!a2a.rawDefinition.text.includes('secret.example.com'), 'extended card is never shown');
    assert.ok(a2a.snippet.includes(`"${URL}/rpc"`));
    assert.ok(a2a.snippet.includes('X-API-Key: <your-key>'));
    assert.equal(chat.resources.source, 'openapi');
    assert.deepEqual(chat.resources.items.map((r) => `${r.method} ${r.path}`), ['POST /chat']);
});

test('transports come from the card, preferred first, with URLs under the endpoint only', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const [tab] = buildAgentViewModel(a2aAgent, cardDef(CARD)).tabs;
    assert.deepEqual(tab.transports, [
        { binding: 'JSONRPC', name: 'JSON-RPC', url: `${URL}/rpc`, preferred: true, version: '1.0' },
        { binding: 'HTTP+JSON', name: 'HTTP+JSON', url: `${URL}/rest`, preferred: false, version: '1.0' },
    ]);
    assert.deepEqual(tab.a2aBadges, ['A2A 1.0']);
    // A card URL outside the endpoint is replaced by the endpoint.
    const elsewhere = buildAgentViewModel(a2aAgent, cardDef({ ...CARD,
        supportedInterfaces: [{ url: 'http://internal.local:9000/rpc', protocolBinding: 'JSONRPC', protocolVersion: '1.0' }] })).tabs[0];
    assert.equal(elsewhere.transports[0].url, URL);
    assert.ok(!JSON.stringify(elsewhere.transports).includes('internal.local'));
});

test('the example request follows the preferred transport', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const httpFirst = buildAgentViewModel(a2aAgent, cardDef({ ...CARD,
        supportedInterfaces: [CARD.supportedInterfaces[1], CARD.supportedInterfaces[0]] })).tabs[0];
    assert.ok(httpFirst.snippet.startsWith(`curl -X POST "${URL}/rest/message:send"`), httpFirst.snippet);
    assert.ok(httpFirst.snippet.includes('A2A-Version: 1.0'));
    assert.equal(httpFirst.grpcPreferred, false);

    const grpcFirst = buildAgentViewModel(a2aAgent, cardDef({ ...CARD,
        supportedInterfaces: [{ url: `${URL}/grpc`, protocolBinding: 'GRPC', protocolVersion: '1.0' }, ...CARD.supportedInterfaces] }));
    // gRPC first: the example uses the next transport curl can call.
    assert.ok(grpcFirst.tabs[0].snippet.startsWith(`curl -X POST "${URL}/rpc"`), grpcFirst.tabs[0].snippet);
    assert.equal(grpcFirst.tabs[0].grpcPreferred, true);

    const grpcOnly = buildAgentViewModel(a2aAgent, cardDef({ ...CARD,
        supportedInterfaces: [{ url: `${URL}/grpc`, protocolBinding: 'GRPC', protocolVersion: '1.0' }] }));
    assert.equal(grpcOnly.tabs[0].snippet, null);
    assert.equal(grpcOnly.tabs[0].grpcPreferred, true);
    assert.equal(grpcOnly.accessTabs.length, 1);
});

test('an A2A 0.3 card: url and preferredTransport, then additionalInterfaces; 0.3 request shape', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const card = { name: 'Old', version: '1', protocolVersion: '0.3.0', url: `${URL}/rpc`, preferredTransport: 'JSONRPC',
        additionalInterfaces: [{ url: `${URL}/rpc`, transport: 'JSONRPC' }, { url: `${URL}/http`, transport: 'HTTP+JSON' }],
        skills: [] };
    const [tab] = buildAgentViewModel(a2aAgent, cardDef(card)).tabs;
    assert.deepEqual(tab.transports.map((t) => [t.name, t.url, t.preferred]),
        [['JSON-RPC', `${URL}/rpc`, true], ['HTTP+JSON', `${URL}/http`, false]]);
    assert.deepEqual(tab.a2aBadges, ['A2A 0.3.0']);
    assert.ok(tab.snippet.includes('"method":"message/send"'), tab.snippet);
    assert.ok(tab.snippet.includes('"kind":"text"'));
    assert.ok(!tab.snippet.includes('A2A-Version'), tab.snippet);
});

test('card interfaces under the sandbox address keep it, in Transports and in the shown card', () => {
    const SANDBOX = 'https://sandbox.example.com/a';
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL, sandboxUrl: SANDBOX } }] });
    const card = { ...CARD, supportedInterfaces: [
        { url: `${URL}/rpc`, protocolBinding: 'JSONRPC', protocolVersion: '1.0' },
        { url: `${SANDBOX}/rest`, protocolBinding: 'HTTP+JSON', protocolVersion: '1.0' },
        { url: 'http://internal.local:9000/grpc', protocolBinding: 'GRPC', protocolVersion: '1.0' }] };
    const [tab] = buildAgentViewModel(a2aAgent, cardDef(card)).tabs;
    assert.deepEqual(tab.transports.map((t) => t.url), [`${URL}/rpc`, `${SANDBOX}/rest`, URL]);
    const shown = JSON.parse(tab.rawDefinition.text).supportedInterfaces.map((i) => i.url);
    assert.deepEqual(shown, [`${URL}/rpc`, `${SANDBOX}/rest`, URL]);
});

test('an A2A 1.0 requirement with no schemes means no credential is needed', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const open = buildAgentViewModel(a2aAgent, cardDef({ ...CARD, securityRequirements: [{ schemes: {} }] })).tabs[0];
    assert.equal(open.auth.noneRequired, true);
    assert.ok(!open.snippet.includes('X-API-Key'), open.snippet);
    const keyed = buildAgentViewModel(a2aAgent, cardDef(CARD)).tabs[0];
    assert.equal(keyed.auth.noneRequired, false);
    assert.ok(keyed.snippet.includes('X-API-Key'), keyed.snippet);
});

test('without its definition file an interface shows no operations, transports or auth', () => {
    const rest = buildAgentViewModel(restAgent(), {});
    assert.equal(rest.tabs[0].resources, null);
    assert.equal(rest.tabs[0].rawDefinition, null);
    assert.equal(rest.tabs[0].auth, null);
    const a2a = buildAgentViewModel(agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] }), {});
    assert.deepEqual(a2a.tabs[0].bindings, []);
    assert.equal(a2a.tabs[0].protocolVersion, null);
    assert.ok(!/Authorization|api-key|X-API-Key/i.test(a2a.tabs[0].snippet), a2a.tabs[0].snippet);
});

test('A2A protocol features are listed only when true, from the card', () => {
    const cardVm = buildAgentViewModel(agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] }), {
        AGENT_CARD: { type: 'AGENT_CARD', content: Buffer.from(JSON.stringify({ ...CARD,
            capabilities: { streaming: true, pushNotifications: false, extensions: [{ uri: 'urn:x' }] } })) },
    });
    assert.deepEqual(cardVm.tabs[0].a2aFeatures.map((f) => f.label), ['Streaming']);
    assert.ok(cardVm.tabs[0].a2aFeatures[0].description);
    assert.ok(!cardVm.tabs[0].a2aBadges.includes('Streaming'), cardVm.tabs[0].a2aBadges.join());

    // Anything but a strict true shows nothing.
    const offVm = buildAgentViewModel(agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] }),
        cardDef({ ...CARD, capabilities: { streaming: 'yes' } }));
    assert.deepEqual(offVm.tabs[0].a2aFeatures, []);
});

const BEARER_OPENAPI = { openapi: '3.1.0', info: { title: 't', version: '1' }, paths: {},
    components: { securitySchemes: { bearer: { type: 'http', scheme: 'bearer' } } }, security: [{ bearer: [] }] };

test('a bearer scheme in the OpenAPI gives a bearer placeholder, never a value', () => {
    const vm = buildAgentViewModel(restAgent(), openApiDef(BEARER_OPENAPI));
    assert.ok(vm.tabs[0].snippet.includes('Authorization: Bearer <your-token>'));
});

test('auth schemes are shown in words: title, flow, URLs to copy, scopes as tags', () => {
    const vm = buildAgentViewModel(restAgent(), openApiDef({ openapi: '3.1.0', info: { title: 't', version: '1' }, paths: {},
        components: { securitySchemes: {
            oauth: { type: 'oauth2', flows: { clientCredentials: { tokenUrl: 'https://idp.example.com/token',
                scopes: { 'invoices:read': 'Read', 'invoices:write': 'Write' } } } },
            key: { type: 'apiKey', in: 'query', name: 'key' },
            basic: { type: 'http', scheme: 'basic' },
        } },
        security: [{ oauth: [] }, { key: [] }] }));
    const [oauth, key, basic] = vm.tabs[0].auth.schemes;
    assert.equal(oauth.typeLabel, 'OAuth 2.0');
    assert.deepEqual(oauth.details.map((d) => [d.label, d.kind]), [['Flow', 'text'], ['Token URL', 'url'], ['Scopes', 'tags']]);
    assert.equal(oauth.details[0].value, 'Client credentials');
    assert.deepEqual(oauth.details[2].tags, ['invoices:read', 'invoices:write']);
    assert.equal(key.typeLabel, 'API key');
    assert.deepEqual(key.details.map((d) => [d.label, d.value]), [['Sent in', 'Query parameter'], ['Name', 'key']]);
    assert.equal(basic.typeLabel, 'HTTP basic');
});

test('the Run it yourself tab renders the Markdown sanitized', () => {
    const md = '# Run it\n\n<script>alert(1)</script>\n\n```bash\nnpx tool\n```\n\n[x](javascript:alert(1))\n';
    const vm = buildAgentViewModel(agent({ types: ['LOCAL'] }),
        { AGENT_LOCAL_DEFINITION: { type: 'AGENT_LOCAL_DEFINITION', content: Buffer.from(md) } });
    const [tab] = vm.tabs;
    assert.equal(tab.isLocal, true);
    assert.ok(tab.localHtml.includes('<h1'));
    assert.ok(tab.localHtml.includes('npx tool'));
    assert.ok(!/<script|javascript:/i.test(tab.localHtml), tab.localHtml);
});

test('EVENT tabs summarise AsyncAPI 3 from the developer side', () => {
    const vm = buildAgentViewModel(agent({ types: ['EVENT'], interfaces: [{ type: 'EVENT' }] }),
        { AGENT_EVENT_DEFINITION: { type: 'AGENT_EVENT_DEFINITION', content: ASYNCAPI_V3 } });
    const { summary } = vm.tabs[0].events;
    assert.equal(summary.servers[0].url, 'kafka.example.com:9092');
    assert.deepEqual(summary.channels.map((c) => [c.address, c.operations[0].direction]),
        [['invoices.received', 'You send'], ['invoices.triaged', 'You receive']]);
});

test('AsyncAPI 2 publish is "you send", subscribe is "you receive"', () => {
    const summary = asyncApiSummary({ asyncapi: '2.6.0', channels: { a: { publish: { message: { name: 'A' } } },
        b: { subscribe: { message: { name: 'B' } } } } });
    assert.deepEqual(summary.channels.map((c) => c.operations[0].direction), ['You send', 'You receive']);
});

test('badges and protocol labels for the listing', () => {
    const fields = { types: ['API', 'LOCAL'], interfaces: [
        { type: 'REST', protocol: 'openai_responses' }, { type: 'REST', protocol: 'MY_OWN' }] };
    assert.deepEqual(kindBadges(fields).map((b) => b.key), ['REST', 'LOCAL']);
    assert.deepEqual(protocolsOf(fields).map((p) => [p.label, p.recognized]), [['OpenAI Responses', true], ['MY_OWN', false]]);
});

test('details: agent ID and models as given; the provider is not shown', () => {
    const vm = buildAgentViewModel(agent({ types: ['LOCAL'], agentId: 'abc-123',
        provider: { organization: 'Acme', url: 'javascript:alert(1)' }, models: [{ provider: 'Anthropic', name: 'claude' }] }));
    assert.equal(vm.provider, undefined);
    assert.equal(vm.agentId, 'abc-123');
    assert.deepEqual(vm.models, [{ label: 'Anthropic · claude' }]);
});

test("auth comes only from the agent's own definition, with or without plans", () => {
    const vm = buildAgentViewModel({ name: 'Agent', subscriptionPlans: [{ id: 'Gold' }], agent: {
        types: ['API', 'EVENT'],
        interfaces: [
            { type: 'REST', endpoints: { productionUrl: URL } },
            { type: 'EVENT' },
        ] } }, openApiDef(BEARER_OPENAPI));
    const [rest] = vm.tabs;
    assert.equal(vm.offersCredentials, true);
    assert.equal(vm.accessHasAuth, true);
    assert.ok(rest.auth.schemes.length > 0);
    assert.ok(rest.snippet.includes('Authorization: Bearer'), rest.snippet);
    // The portal adds no credential of its own.
    assert.ok(!/Subscription-Key|api-key/i.test(rest.snippet), rest.snippet);
    const own = buildAgentViewModel(restAgent(), openApiDef(BEARER_OPENAPI));
    assert.deepEqual(own.tabs[0].auth, rest.auth);
    assert.equal(own.tabs[0].snippet, rest.snippet);
});

test('an API key goes where the scheme says: header, query parameter or cookie', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const snippet = (scheme) => buildAgentViewModel(a2aAgent, cardDef({
        ...CARD, securitySchemes: { key: { apiKeySecurityScheme: scheme } },
    })).tabs[0].snippet;
    assert.ok(snippet({ location: 'header', name: 'X-Key' }).includes('-H "X-Key: <your-key>"'));
    assert.ok(snippet({ location: 'query', name: 'key' }).includes('--url-query "key=<your-key>"'));
    assert.ok(snippet({ location: 'cookie', name: 'sid' }).includes('-b "sid=<your-key>"'));
    assert.ok(!snippet({ location: 'query', name: 'key' }).includes('-H "key:'));
    // A name that isn't a plain token never goes into the copyable command.
    assert.ok(!snippet({ location: 'header', name: 'x"; rm -rf ~; "' }).includes('rm -rf'));
});

test('only the extended card fields are hidden, not schemes whose names mention it', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const [tab] = buildAgentViewModel(a2aAgent, cardDef({
        ...CARD,
        capabilities: { streaming: true, extendedAgentCard: true },
        securitySchemes: { protectedBearer: { httpAuthSecurityScheme: { scheme: 'Bearer' } } },
        securityRequirements: [{ schemes: { protectedBearer: { list: [] } } }],
    })).tabs;
    assert.ok(tab.snippet.includes('Authorization: Bearer'), tab.snippet);
    assert.ok(!tab.rawDefinition.text.includes('secret.example.com'));
    assert.ok(!tab.rawDefinition.text.includes('extendedAgentCard'));
});

test('a card changed for display drops its signatures; an unchanged one keeps them', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const SIG = [{ protected: 'eyJhbGciOiJFUzI1NiJ9', signature: 'c2ln' }];
    const shown = (card) => JSON.parse(buildAgentViewModel(a2aAgent, cardDef(card)).tabs[0].rawDefinition.text);
    const { extendedAgentCard: _e, ...plain } = CARD;
    // Nothing changed: the publisher's signature still covers the card.
    assert.deepEqual(shown({ ...plain, signatures: SIG }).signatures, SIG);
    // A backend address replaced by the production URL.
    const backend = { ...plain, supportedInterfaces: [{ url: 'http://10.0.0.7:8080/rpc', protocolBinding: 'JSONRPC' }], signatures: SIG };
    assert.equal(shown(backend).signatures, undefined);
    assert.equal(shown(backend).supportedInterfaces[0].url, URL);
    // Extended-card fields left out.
    assert.equal(shown({ ...CARD, signatures: SIG }).signatures, undefined);
});

test('the example request escapes publisher values for the shell', () => {
    const risky = 'https://agents.example.com/$(id)/`whoami`/"x"';
    const rest = buildAgentViewModel(
        agent({ types: ['API'], interfaces: [{ type: 'REST', endpoints: { productionUrl: risky } }] }), {}).tabs[0];
    assert.ok(rest.snippet.startsWith('curl "https://agents.example.com/\\$(id)/\\`whoami\\`/\\"x\\""'), rest.snippet);
});

test('the example request uses the A2A version of the interface it calls', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const [tab] = buildAgentViewModel(a2aAgent, cardDef({ ...CARD, supportedInterfaces: [
        { url: `${URL}/grpc`, protocolBinding: 'GRPC', protocolVersion: '1.0' },
        { url: `${URL}/rpc`, protocolBinding: 'JSONRPC', protocolVersion: '0.3' }] })).tabs;
    assert.ok(tab.snippet.includes('"method":"message/send"'), tab.snippet);
    assert.ok(!tab.snippet.includes('A2A-Version'), tab.snippet);
});

test('the example request uses -u for HTTP basic, and Bearer for bearer', () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const withScheme = (scheme) => buildAgentViewModel(a2aAgent, cardDef({ ...CARD,
        securitySchemes: { s: { httpAuthSecurityScheme: { scheme } } },
        securityRequirements: [{ schemes: { s: { list: [] } } }] })).tabs[0].snippet;
    assert.ok(withScheme('Basic').includes('-u "<user>:<password>"'), withScheme('Basic'));
    assert.ok(!withScheme('Basic').includes('Bearer'));
    assert.ok(withScheme('Bearer').includes('Authorization: Bearer'), withScheme('Bearer'));
});

test('AsyncAPI channels that are not maps are skipped, and message $refs resolve only inside the document', () => {
    const v2 = asyncApiSummary({ asyncapi: '2.6.0', components: { messages: { Known: { name: 'Known' } } }, channels: {
        bad: 'x',
        a: { publish: { message: { oneOf: [{ name: 'A1' }, 'x'] } } },
        r: { subscribe: { message: { $ref: 'https://elsewhere.example.com/m' } } },
        k: { subscribe: { message: { $ref: '#/components/messages/Known' } } },
    } });
    const names = (summary) => summary.channels.map((c) => [c.address, c.operations.flatMap((o) => o.messages.map((m) => m.name))]);
    assert.deepEqual(names(v2), [['a', ['A1']], ['r', ['message']], ['k', ['Known']]]);

    const v3 = asyncApiSummary({ asyncapi: '3.0.0', channels: { bad: 'x', good: { address: 'orders', messages: { m: { name: 'M' } } } } });
    assert.deepEqual(names(v3), [['orders', ['M']]]);
});

test('AsyncAPI 3: two root channels sharing a component each keep the operations that name them', () => {
    const summary = asyncApiSummary({ asyncapi: '3.0.0',
        components: { channels: { shared: { address: 'events' } } },
        channels: { orders: { $ref: '#/components/channels/shared' }, sales: { $ref: '#/components/channels/shared' },
            'a/b': { address: 'slashed' } },
        operations: {
            toOrders: { action: 'send', summary: 'to orders', channel: { $ref: '#/channels/orders' } },
            toShared: { action: 'receive', summary: 'to shared', channel: { $ref: '#/components/channels/shared' } },
            toSlashed: { action: 'send', summary: 'to slashed', channel: { $ref: '#/channels/a~1b' } },
        } });
    const ops = (i) => summary.channels[i].operations.map((op) => op.summary);
    assert.deepEqual(ops(0), ['to orders', 'to shared']);
    assert.deepEqual(ops(1), ['to shared']);
    assert.deepEqual(ops(2), ['to slashed']);
});

test('an OpenAPI security scheme that refers to another is shown, and used in the example call', () => {
    const doc = { openapi: '3.0.0', info: { title: 't', version: '1' }, paths: { '/chat': { post: {} } },
        security: [{ keyAlias: [] }],
        components: { securitySchemes: { keyAlias: { $ref: '#/components/securitySchemes/key' },
            key: { type: 'apiKey', in: 'header', name: 'X-Key' } } } };
    const [tab] = buildAgentViewModel(restAgent(), openApiDef(doc)).tabs;
    const alias = tab.auth.schemes.find((s) => s.name === 'keyAlias');
    assert.equal(alias.type, 'apiKey');
    assert.ok(tab.snippet.includes('-H "X-Key: <your-key>"'), tab.snippet);
});

test('AsyncAPI 3 operations that name a channel directly stay on it, even through a long $ref chain', () => {
    const chain = {};
    for (let i = 1; i < 7; i++) {
        chain[`c${i}`] = { $ref: `#/components/channels/c${i + 1}` };
    }
    chain.c7 = { address: 'deep' };
    const summary = asyncApiSummary({ asyncapi: '3.0.0', components: { channels: chain },
        channels: { deep: { $ref: '#/components/channels/c1' }, flat: { address: 'flat' } },
        operations: {
            first: { action: 'send', summary: 'first', channel: { $ref: '#/channels/deep' } },
            other: { action: 'send', summary: 'other', channel: { $ref: '#/channels/flat' } },
            second: { action: 'receive', summary: 'second', channel: { $ref: '#/channels/deep' } },
        } });
    assert.deepEqual(summary.channels.map((c) => [c.address, c.operations.map((o) => [o.summary, o.direction])]), [
        ['deep', [['first', 'You receive'], ['second', 'You send']]],
        ['flat', [['other', 'You receive']]],
    ]);
});

test('OpenID Connect shows its discovery URL, and an OAuth flow that is not a map is skipped', () => {
    const vm = buildAgentViewModel(restAgent(), openApiDef({ openapi: '3.1.0', info: { title: 't', version: '1' }, paths: {},
        components: { securitySchemes: {
            oidc: { type: 'openIdConnect', openIdConnectUrl: 'https://idp.example.com/.well-known/openid-configuration' },
            oauth: { type: 'oauth2', flows: { implicit: 'x', clientCredentials: { tokenUrl: 'https://idp.example.com/token' } } },
        } },
        security: ['x', { oidc: [] }] }));
    assert.deepEqual(vm.tabs[0].auth.schemes.map((s) => [s.typeLabel, s.details.map((d) => d.label)]),
        [['OpenID Connect', ['Discovery URL']], ['OAuth 2.0', ['Flow', 'Token URL']]]);
});

test('an OpenAPI path that is not a map is skipped, and an OpenAPI file that does not parse still gives the tab', () => {
    const vm = buildAgentViewModel(restAgent(), openApiDef({ openapi: '3.1.0', info: { title: 't', version: '1' },
        paths: { '/x': 'y', '/chat': { post: { summary: 'Chat' } } } }));
    const resources = JSON.stringify(vm.tabs[0].resources);
    assert.ok(resources.includes('/chat'));
    assert.ok(!resources.includes('"/x"'));

    const broken = buildAgentViewModel(restAgent(), { API_DEFINITION: { type: 'API_DEFINITION', content: 'openapi: [unclosed' } });
    assert.equal(broken.tabs.length, 1);
    assert.equal(broken.tabs[0].isRest, true);
});

test('A2A 1.0 security schemes are named in words, unknown ones as Other', () => {
    const card = { ...CARD,
        securitySchemes: { w: 'x', b: { httpAuthSecurityScheme: { scheme: 'basic' } },
            d: { httpAuthSecurityScheme: { scheme: 'digest' } }, br: { httpAuthSecurityScheme: { scheme: 'Bearer' } } },
        securityRequirements: ['x', { schemes: { b: { list: [] } } }] };
    const vm = buildAgentViewModel(agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] }), cardDef(card));
    assert.deepEqual(vm.tabs[0].auth.schemes.map((s) => [s.name, s.typeLabel]),
        [['w', 'Other'], ['b', 'HTTP basic'], ['d', 'HTTP auth'], ['br', 'HTTP bearer']]);
});

test('card interfaces without a binding, cards that are not maps and unknown interface types are left out', () => {
    const a2a = { type: 'A2A', endpoints: { productionUrl: URL } };
    const card = { ...CARD, supportedInterfaces: [{ url: `${URL}/rpc`, protocolBinding: 'JSONRPC', protocolVersion: '1.0' }, { url: `${URL}/x` }] };
    assert.deepEqual(buildAgentViewModel(agent({ types: ['API'], interfaces: [a2a] }), cardDef(card)).tabs[0].transports
        .map((t) => t.binding), ['JSONRPC']);

    const listCard = buildAgentViewModel(agent({ types: ['API'], interfaces: [a2a] }),
        { AGENT_CARD: { type: 'AGENT_CARD', content: Buffer.from('[1,2]') } });
    assert.deepEqual(listCard.tabs[0].transports, []);

    const unknown = buildAgentViewModel(agent({ types: ['API'], interfaces: [{ type: 'GRPC' }, a2a] }), cardDef(CARD));
    assert.equal(unknown.tabs.length, 1);
    assert.equal(unknown.tabs[0].isA2A, true);
});

test('a run-it-yourself agent whose guide is missing still gets its tab', () => {
    const vm = buildAgentViewModel(agent({ types: ['LOCAL'] }), { AGENT_LOCAL_DEFINITION: { type: 'AGENT_LOCAL_DEFINITION', content: null } });
    assert.equal(vm.tabs.length, 1);
    assert.equal(vm.tabs[0].isLocal, true);
});

test('the REST example request follows the OpenAPI security and fills path parameters', () => {
    const snippet = (doc) => buildAgentViewModel(restAgent(), openApiDef({
        openapi: '3.0.3', info: { title: 'x', version: '1' }, paths: { '/items/{id}': { get: { summary: 'Get' } } },
        ...doc,
    })).tabs[0].snippet;
    const schemes = { components: { securitySchemes: { k: { type: 'apiKey', in: 'header', name: 'X-Key' } } } };
    // A scheme that no requirement names is not needed.
    assert.ok(!snippet(schemes).includes('X-Key'), snippet(schemes));
    const apiKey = { ...schemes, security: [{ k: [] }] };
    assert.ok(snippet(apiKey).includes('-H "X-Key: <your-key>"'));
    // The operation's own requirements replace the document's, both ways.
    const op = (security) => ({ paths: { '/items/{id}': { get: { summary: 'Get', security } } } });
    assert.ok(snippet({ ...schemes, security: [], ...op([{ k: [] }]) }).includes('-H "X-Key: <your-key>"'));
    assert.ok(!snippet({ ...apiKey, ...op([]) }).includes('X-Key'));
    // security: [] (or a first requirement of {}) means no credential is needed.
    assert.ok(!snippet({ ...apiKey, security: [] }).includes('X-Key'));
    assert.ok(!snippet({ ...apiKey, security: [{}] }).includes('X-Key'));
    // curl reads {id} as a URL pattern, so it becomes a placeholder.
    assert.ok(snippet(apiKey).includes('/items/<id>"'), snippet(apiKey));
    // Swagger 2.0 basic is HTTP basic; an HTTP scheme the portal can't spell gets no header.
    const swagger = (type) => buildAgentViewModel(restAgent(), openApiDef({
        swagger: '2.0', info: { title: 'x', version: '1' }, paths: { '/x': { get: {} } },
        securityDefinitions: { s: type }, security: [{ s: [] }],
    })).tabs[0].snippet;
    assert.ok(swagger({ type: 'basic' }).includes('-u "<user>:<password>"'));
    assert.ok(!swagger({ type: 'basic' }).includes('Bearer'));
    const digest = snippet({ components: { securitySchemes: { d: { type: 'http', scheme: 'digest' } } }, security: [{ d: [] }] });
    assert.ok(!digest.includes('Authorization'), digest);
});

test("the card shown in the docs gives the agent's public address, not the backend's", () => {
    const a2aAgent = agent({ types: ['API'], interfaces: [{ type: 'A2A', endpoints: { productionUrl: URL } }] });
    const [tab] = buildAgentViewModel(a2aAgent, cardDef({
        ...CARD,
        supportedInterfaces: [{ url: 'http://10.0.0.5:9000/a2a', protocolBinding: 'JSONRPC', protocolVersion: '1.0' },
            { url: `${URL}/rest`, protocolBinding: 'HTTP+JSON', protocolVersion: '1.0' }],
    })).tabs;
    const shown = JSON.parse(tab.rawDefinition.text);
    assert.deepEqual(shown.supportedInterfaces.map((i) => i.url), [URL, `${URL}/rest`]);
    assert.ok(!tab.rawDefinition.text.includes('10.0.0.5'));
    // A 0.3 card names its address in url and additionalInterfaces.
    const [old] = buildAgentViewModel(a2aAgent, cardDef({
        name: 'Old', protocolVersion: '0.3.0', url: 'http://10.0.0.5/a2a', preferredTransport: 'JSONRPC',
        additionalInterfaces: [{ url: 'http://10.0.0.5/rest', transport: 'HTTP+JSON' }],
    })).tabs;
    assert.ok(!old.rawDefinition.text.includes('10.0.0.5'), old.rawDefinition.text);
});
