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

const { isDeepStrictEqual } = require('util');
const constants = require('../utils/constants');
const yaml = require('../utils/yaml');
const { cardLocation } = require('../utils/agentCardUrl');
const { renderPublisherMarkdown } = require('../utils/publisherContent');

const { A2A, REST } = constants.AGENT_INTERFACE_TYPES;
const EVENT = constants.AGENT_INTERFACE_TYPES.EVENT;
const { AGENT_CARD, API_DEFINITION, AGENT_EVENT_DEFINITION, AGENT_LOCAL_DEFINITION } = constants.DOC_TYPES;
const DEFINITION_DOC_TYPE = {
    [constants.AGENT_INTERFACE_TYPES.A2A]: constants.DOC_TYPES.AGENT_CARD,
    [constants.AGENT_INTERFACE_TYPES.REST]: constants.DOC_TYPES.API_DEFINITION,
    [constants.AGENT_INTERFACE_TYPES.EVENT]: constants.DOC_TYPES.AGENT_EVENT_DEFINITION,
};
const OPENAPI_METHODS = ['get', 'post', 'put', 'patch', 'delete', 'head', 'options'];

const isPlainObject = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const asArray = (value) => (Array.isArray(value) ? value : []);
const asString = (value) => (typeof value === 'string' ? value : undefined);
const domId = (value) => String(value).replace(/[^A-Za-z0-9_-]/g, '-');

function protocolLabel(protocol) {
    if (typeof protocol !== 'string' || !protocol) {
        return null;
    }
    const known = constants.AGENT_PROTOCOL_LABELS[protocol.toUpperCase()];
    return { label: known || protocol, raw: protocol, recognized: Boolean(known) };
}

function parseDefinition(bytes) {
    if (bytes === null || bytes === undefined) {
        return null;
    }
    const text = Buffer.isBuffer(bytes) ? bytes.toString(constants.CHARSET_UTF8) : String(bytes);
    try {
        return { text, parsed: JSON.parse(text) };
    } catch {
        try {
            return { text, parsed: yaml.load(text) };
        } catch {
            return { text, parsed: null };
        }
    }
}

// Follows a local `#/a/b` reference only.
function resolveRef(doc, value, depth = 0) {
    if (!isPlainObject(value) || typeof value.$ref !== 'string' || depth > 5) {
        return value;
    }
    const match = /^#\/(.+)$/.exec(value.$ref);
    if (!match) {
        return value;
    }
    let node = doc;
    for (const key of match[1].split('/').map((k) => k.replace(/~1/g, '/').replace(/~0/g, '~'))) {
        node = isPlainObject(node) ? node[key] : undefined;
    }
    return node === undefined ? value : resolveRef(doc, node, depth + 1);
}

function messageItem(doc, message, fallbackName) {
    const m = resolveRef(doc, message);
    if (!isPlainObject(m)) {
        return null;
    }
    return {
        name: asString(m.name) || asString(m.title) || fallbackName || 'message',
        summary: asString(m.summary) || asString(m.description) || '',
    };
}

function v2Messages(doc, message) {
    const m = resolveRef(doc, message);
    if (isPlainObject(m) && Array.isArray(m.oneOf)) {
        return m.oneOf.map((x) => messageItem(doc, x)).filter(Boolean);
    }
    const item = messageItem(doc, m);
    return item ? [item] : [];
}

// Direction is the caller's: 2.x `publish` and 3.x `receive` mean "you send".
function asyncApiSummary(doc) {
    if (!isPlainObject(doc) || typeof doc.asyncapi !== 'string') {
        return null;
    }
    const v3 = doc.asyncapi.startsWith('3.');
    const servers = Object.entries(isPlainObject(doc.servers) ? doc.servers : {}).filter(([, v]) => isPlainObject(v))
        .map(([name, server]) => ({
            name,
            url: v3 ? `${asString(server.host) || ''}${asString(server.pathname) || ''}` : (asString(server.url) || ''),
            protocol: [asString(server.protocol), asString(server.protocolVersion)].filter(Boolean).join(' '),
            description: asString(server.description) || '',
        }));
    const channels = [];
    const rawChannels = isPlainObject(doc.channels) ? doc.channels : {};
    if (v3) {
        // An operation that names a root channel (`#/channels/<id>`) belongs to that channel only, even
        // when other root channels point at the same component, and even through a long $ref chain.
        // An operation that names a component channel belongs to every root channel resolving to it.
        const operationsByChannel = new Map();
        const rootKey = (ref) => {
            const match = /^#\/channels\/([^/]+)$/.exec(ref);
            if (!match) return null;
            let id = match[1];
            try {
                id = decodeURIComponent(id);
            } catch {
                // Not percent-encoded: used as written.
            }
            return `root:${id.replace(/~1/g, '/').replace(/~0/g, '~')}`;
        };
        const index = (key, entry) => {
            if (!operationsByChannel.has(key)) operationsByChannel.set(key, []);
            operationsByChannel.get(key).push(entry);
        };
        Object.entries(isPlainObject(doc.operations) ? doc.operations : {}).forEach(([opId, op], order) => {
            if (!isPlainObject(op)) return;
            const entry = [opId, op, order];
            const root = typeof op.channel?.$ref === 'string' ? rootKey(op.channel.$ref) : null;
            if (root) {
                index(root, entry);
                return;
            }
            const target = resolveRef(doc, op.channel);
            if (isPlainObject(target)) index(target, entry);
        });
        const operationsFor = (key, channel) => {
            const found = new Set([
                ...(operationsByChannel.get(`root:${key}`) || []),
                ...(operationsByChannel.get(channel) || []),
            ]);
            return [...found].sort((a, b) => a[2] - b[2]);
        };
        for (const [key, rawChannel] of Object.entries(rawChannels)) {
            const channel = resolveRef(doc, rawChannel);
            if (!isPlainObject(channel)) {
                continue;
            }
            const channelMessages = Object.entries(isPlainObject(channel.messages) ? channel.messages : {})
                .map(([name, m]) => messageItem(doc, m, name)).filter(Boolean);
            const ops = operationsFor(key, channel).map(([opId, op]) => {
                const msgs = asArray(op.messages).map((m) => messageItem(doc, m)).filter(Boolean);
                return {
                    direction: op.action === 'receive' ? 'You send' : 'You receive',
                    summary: asString(op.summary) || asString(op.description) || opId,
                    messages: msgs.length ? msgs : channelMessages,
                };
            });
            channels.push({
                address: asString(channel.address) || key,
                description: asString(channel.description) || '',
                operations: ops.length ? ops : [{ direction: 'Messages', summary: '', messages: channelMessages }],
            });
        }
    } else {
        for (const [address, rawChannel] of Object.entries(rawChannels)) {
            const channel = resolveRef(doc, rawChannel);
            if (!isPlainObject(channel)) {
                continue;
            }
            const ops = [];
            for (const [key, direction] of [['publish', 'You send'], ['subscribe', 'You receive']]) {
                if (isPlainObject(channel[key])) {
                    const op = channel[key];
                    ops.push({
                        direction,
                        summary: asString(op.summary) || asString(op.description) || asString(op.operationId) || '',
                        messages: v2Messages(doc, op.message),
                    });
                }
            }
            channels.push({ address, description: asString(channel.description) || '', operations: ops });
        }
    }
    return {
        version: doc.asyncapi,
        title: asString(doc.info?.title) || '',
        description: asString(doc.info?.description) || '',
        servers,
        channels,
    };
}

// Extended-card keys, checked only at the top level and in `capabilities`.
const isExtendedCardKey = (key) => /extended/i.test(key);

function withoutExtendedCard(card) {
    if (!isPlainObject(card)) {
        return card;
    }
    const copy = Object.fromEntries(Object.entries(card).filter(([key]) => !isExtendedCardKey(key)));
    if (isPlainObject(copy.capabilities)) {
        copy.capabilities = Object.fromEntries(Object.entries(copy.capabilities)
            .filter(([key]) => !isExtendedCardKey(key)));
    }
    return copy;
}

function toSkill(entry) {
    return {
        name: asString(entry.name) || asString(entry.id) || '',
        description: asString(entry.description) || '',
        tags: asArray(entry.tags).filter((tag) => typeof tag === 'string'),
        examples: asArray(entry.examples).filter((example) => typeof example === 'string'),
    };
}

function schemeTypeLabel(type, body) {
    if (type === 'http') {
        const scheme = String(body?.scheme || '').toLowerCase();
        if (scheme === 'bearer') return 'HTTP bearer';
        if (scheme === 'basic') return 'HTTP basic';
        return 'HTTP auth';
    }
    if (type === 'basic') {
        // Swagger 2.0 names HTTP basic auth on its own.
        return 'HTTP basic';
    }
    if (type === 'apiKey') {
        return 'API key';
    }
    return { oauth2: 'OAuth 2.0', openIdConnect: 'OpenID Connect', mutualTLS: 'Client certificate' }[type] || type || 'Other';
}

const FLOW_NAMES = {
    clientCredentials: 'Client credentials', authorizationCode: 'Authorization code', implicit: 'Implicit',
    password: 'Password', deviceCode: 'Device code',
};
const KEY_LOCATIONS = { header: 'Header', query: 'Query parameter', cookie: 'Cookie' };

// A2A 1.0 cards wrap each scheme (`httpAuthSecurityScheme`, ...); OpenAPI uses the flat `{ type }` shape.
function normaliseScheme(name, scheme) {
    if (!isPlainObject(scheme)) {
        return { name, type: 'unknown', typeLabel: 'Other', details: [] };
    }
    const wrappers = {
        httpAuthSecurityScheme: 'http',
        apiKeySecurityScheme: 'apiKey',
        oauth2SecurityScheme: 'oauth2',
        openIdConnectSecurityScheme: 'openIdConnect',
        mtlsSecurityScheme: 'mutualTLS',
    };
    let type = scheme.type;
    let body = scheme;
    for (const [wrapper, wrappedType] of Object.entries(wrappers)) {
        if (isPlainObject(scheme[wrapper])) {
            type = wrappedType;
            body = scheme[wrapper];
            break;
        }
    }
    const details = [];
    let location;
    const push = (label, value, kind = 'text', extra = {}) => {
        if (typeof value === 'string' && value) {
            details.push({ label, value, kind, isUrl: kind === 'url', isMono: kind === 'mono', isTags: kind === 'tags', ...extra });
        }
    };
    if (type === 'http') {
        push('Bearer format', body.bearerFormat);
    } else if (type === 'apiKey') {
        const where = String(body.in || body.location || '').toLowerCase();
        location = where || undefined;
        push('Sent in', KEY_LOCATIONS[where] || where);
        push('Name', body.name, 'mono');
    } else if (type === 'oauth2') {
        for (const [flowName, flow] of Object.entries(isPlainObject(body.flows) ? body.flows : {})) {
            if (!isPlainObject(flow)) {
                continue;
            }
            push('Flow', FLOW_NAMES[flowName] || flowName);
            push('Token URL', flow.tokenUrl, 'url');
            push('Authorization URL', flow.authorizationUrl, 'url');
            const scopes = isPlainObject(flow.scopes) ? Object.keys(flow.scopes) : [];
            if (scopes.length) {
                push('Scopes', scopes.join(', '), 'tags', { tags: scopes });
            }
        }
    } else if (type === 'openIdConnect') {
        push('Discovery URL', body.openIdConnectUrl, 'url');
    }
    push('Description', body.description);
    return { name, type: type || 'unknown', typeLabel: schemeTypeLabel(type, body), details, location };
}

function requirementSchemeNames(requirement) {
    if (!isPlainObject(requirement)) {
        return [];
    }
    return Object.keys(isPlainObject(requirement.schemes) ? requirement.schemes : requirement);
}

function buildAuth(schemes, requirements, source) {
    const schemeList = isPlainObject(schemes)
        ? Object.entries(schemes).map(([name, scheme]) => normaliseScheme(name, scheme))
        : [];
    const requirementList = asArray(requirements).filter(isPlainObject);
    if (!schemeList.length) {
        return null;
    }
    return {
        schemes: schemeList,
        anyOf: requirementList.length > 1,
        source,
        firstRequirement: requirementSchemeNames(requirementList[0]),
        // `security: []` or a first requirement of `{}`: the definition says no credential is needed.
        noneRequired: Array.isArray(requirements)
            && (!requirementList.length || !requirementSchemeNames(requirementList[0]).length),
    };
}

function openApiResources(document) {
    const items = [];
    for (const [path, operations] of Object.entries(isPlainObject(document?.paths) ? document.paths : {})) {
        if (!isPlainObject(operations)) {
            continue;
        }
        for (const method of OPENAPI_METHODS) {
            const operation = operations[method];
            if (isPlainObject(operation)) {
                items.push({
                    method: method.toUpperCase(),
                    path,
                    summary: asString(operation.summary) || asString(operation.operationId) || '',
                    description: asString(operation.description) || '',
                    // An operation's own requirements replace the document's.
                    security: Array.isArray(operation.security) ? operation.security : undefined,
                });
            }
        }
    }
    return items;
}

function buildModels(models) {
    const items = asArray(models).filter(isPlainObject)
        .map((model) => ({ label: [asString(model.provider), asString(model.name)].filter(Boolean).join(' · ') }))
        .filter((model) => model.label);
    return items.length ? items : null;
}

const BEARER_HEADER = ' \\\n  -H "Authorization: Bearer <your-token>"';

const SAFE_KEY_NAME = /^[A-Za-z0-9._-]+$/;

// Publisher values go inside double quotes in a command developers paste into a shell.
const shellQuoted = (value) => `"${String(value).replace(/[\\"$`]/g, '\\$&')}"`;

const BEARER_LABELS = new Set(['HTTP bearer', 'OAuth 2.0', 'OpenID Connect']);

// The auth for one operation: its own requirements when it has them, else the document's.
function withRequirements(auth, requirements) {
    if (!auth || !Array.isArray(requirements)) {
        return auth;
    }
    const requirementList = requirements.filter(isPlainObject);
    const firstRequirement = requirementSchemeNames(requirementList[0]);
    return { ...auth, firstRequirement, noneRequired: !firstRequirement.length };
}

function authHeader(auth) {
    if (auth?.noneRequired) {
        return '';
    }
    const schemes = auth?.schemes || [];
    const named = (auth?.firstRequirement || []).map((name) => schemes.find((s) => s.name === name)).filter(Boolean);
    // OpenAPI: a scheme that no requirement names is not needed. A card keeps its first scheme.
    const chosen = named.length || auth?.source === 'openapi' ? named : schemes.slice(0, 1);
    const several = chosen.length > 1;
    const lines = [];
    for (const scheme of chosen) {
        let line = null;
        const where = scheme.location || 'header';
        const name = scheme.details.find((d) => d.label === 'Name')?.value;
        // Only a plain name goes into the copyable shell command.
        if (scheme.type === 'apiKey' && name && SAFE_KEY_NAME.test(name)) {
            const placeholder = several ? `<your-${name.toLowerCase().replace(/[^a-z0-9]+/g, '-')}>` : '<your-key>';
            const flag = { header: `-H "${name}: ${placeholder}"`, query: `--url-query "${name}=${placeholder}"`,
                cookie: `-b "${name}=${placeholder}"` }[where];
            line = flag ? ` \\\n  ${flag}` : null;
        } else if (scheme.typeLabel === 'HTTP basic') {
            line = ' \\\n  -u "<user>:<password>"';
        } else if (BEARER_LABELS.has(scheme.typeLabel)) {
            line = BEARER_HEADER;
        }
        if (line && !lines.includes(line)) {
            lines.push(line);
        }
    }
    return lines.join('');
}

const trimSlash = (url) => String(url).replace(/\/+$/, '');
// `{id}` becomes `<id>`: curl reads braces as a URL pattern.
const joinUrl = (base, path) => (path ? `${trimSlash(base)}${path.replace(/\{([^{}]*)\}/g, '<$1>')}` : base);

// A card URL is shown only when it sits under the publisher's productionUrl; otherwise productionUrl is used.
// True when the URL is the base or sits under it.
function isUnder(url, base) {
    return Boolean(base) && (url === base || url.startsWith(`${base}/`));
}

function buildTransports(card, productionUrl, sandboxUrl) {
    if (!isPlainObject(card)) {
        return [];
    }
    let entries = asArray(card.supportedInterfaces).filter(isPlainObject)
        .map((i) => ({ url: asString(i.url), binding: asString(i.protocolBinding), version: asString(i.protocolVersion) }));
    if (!entries.length && asString(card.url)) {
        entries = [{ url: card.url, binding: asString(card.preferredTransport) || 'JSONRPC' }]
            .concat(asArray(card.additionalInterfaces).filter(isPlainObject)
                .map((i) => ({ url: asString(i.url), binding: asString(i.transport) })));
    }
    const base = productionUrl ? trimSlash(productionUrl) : null;
    const sandbox = sandboxUrl ? trimSlash(sandboxUrl) : null;
    const seen = new Set();
    const transports = [];
    for (const entry of entries) {
        if (!entry.binding) {
            continue;
        }
        const binding = entry.binding.toUpperCase();
        const cardUrl = entry.url ? trimSlash(entry.url) : null;
        const url = base && cardUrl && (isUnder(cardUrl, base) || isUnder(cardUrl, sandbox)) ? cardUrl : base;
        const key = `${binding} ${url}`;
        if (seen.has(key)) {
            continue;
        }
        seen.add(key);
        transports.push({
            binding, name: BINDING_NAMES[binding] || entry.binding, url, preferred: transports.length === 0,
            ...(entry.version ? { version: entry.version } : {}),
        });
    }
    return transports;
}

// The card as developers see it: an interface URL outside the production and sandbox URLs is
// the publisher's backend, so it is shown as the production URL, as the Transports list does
// (and as an API's docs page replaces its definition's servers).
function withPublicUrls(card, productionUrl, sandboxUrl) {
    if (!productionUrl) {
        return card;
    }
    const base = trimSlash(productionUrl);
    const sandbox = sandboxUrl ? trimSlash(sandboxUrl) : null;
    const publicUrl = (url) => {
        if (typeof url !== 'string') return url;
        const own = trimSlash(url);
        return isUnder(own, base) || isUnder(own, sandbox) ? url : base;
    };
    const copy = { ...card };
    if ('url' in copy) copy.url = publicUrl(copy.url);
    for (const key of ['supportedInterfaces', 'additionalInterfaces']) {
        if (Array.isArray(copy[key])) {
            copy[key] = copy[key].map((i) => (isPlainObject(i) && 'url' in i ? { ...i, url: publicUrl(i.url) } : i));
        }
    }
    return copy;
}

// A card the portal changed for display keeps no signatures: they cover the publisher's original
// only, so an unsigned card is shown rather than a falsely signed one (as the gateway does).
// An unchanged card keeps them.
function withHonestSignatures(original, shown) {
    if (!isPlainObject(shown) || !('signatures' in shown) || isDeepStrictEqual(original, shown)) {
        return shown;
    }
    const { signatures: _dropped, ...unsigned } = shown;
    return unsigned;
}

// Auth comes only from the agent's own definition; the portal's subscription token is
// shown once you subscribe, as for MCP servers.
function exampleRequest(entry, transports, productionUrl, protocolVersion, resources, auth) {
    const header = authHeader(entry.type === A2A ? auth : withRequirements(auth, resources?.[0]?.security));
    if (entry.type === A2A) {
        const preferred = transports.find((t) => t.binding === 'JSONRPC' || t.binding === 'HTTP+JSON');
        if (!preferred || !preferred.url) {
            return null;
        }
        const firstVersion = preferred.version
            || (protocolVersion ? String(protocolVersion).split(',')[0].trim() : '');
        const v03 = /^0\./.test(firstVersion);
        const versionHeader = firstVersion && !v03 ? ` \\\n  -H ${shellQuoted(`A2A-Version: ${firstVersion}`)}` : '';
        const message = v03
            ? { role: 'user', messageId: 'msg-1', parts: [{ kind: 'text', text: 'Hello' }] }
            : { role: 'ROLE_USER', messageId: 'msg-1', parts: [{ text: 'Hello' }] };
        if (preferred.binding === 'HTTP+JSON') {
            const path = v03 ? '/v1/message:send' : '/message:send';
            return `curl -X POST ${shellQuoted(preferred.url + path)} \\\n  -H "Content-Type: application/json"`
                + `${versionHeader}${header} \\\n  -d '${JSON.stringify({ message })}'`;
        }
        const body = JSON.stringify({ jsonrpc: '2.0', id: 1, method: v03 ? 'message/send' : 'SendMessage', params: { message } });
        return `curl -X POST ${shellQuoted(preferred.url)} \\\n  -H "Content-Type: application/json"${versionHeader}${header} \\\n  -d '${body}'`;
    }
    const first = resources?.[0];
    if (!first) {
        return `curl ${shellQuoted(productionUrl)}${header}`;
    }
    const body = ['POST', 'PUT', 'PATCH'].includes(first.method) ? ` \\\n  -d '{}'` : '';
    return `curl -X ${first.method} ${shellQuoted(joinUrl(productionUrl, first.path))} \\\n  -H "Content-Type: application/json"${header}${body}`;
}


// badgeClass: the portal's dp-badge colours; REST and Events as for REST and async APIs.
const KINDS = {
    [A2A]: { label: 'A2A', icon: 'bi-diagram-3', badgeClass: 'dp-badge--a2a' },
    [REST]: { label: 'REST', icon: 'bi-braces', badgeClass: 'dp-badge--rest' },
    [EVENT]: { label: 'Events', icon: 'bi-broadcast', badgeClass: 'dp-badge--ws' },
    LOCAL: { label: 'Run it yourself', icon: 'bi-terminal', badgeClass: 'dp-badge--local' },
};
const SELF_HOSTED = KINDS.LOCAL.label;

function kindBadges(agent) {
    const badges = [];
    for (const entry of asArray(agent?.interfaces).filter(isPlainObject)) {
        if (KINDS[entry.type] && entry.type !== 'LOCAL' && !badges.some((b) => b.key === entry.type)) {
            badges.push({ key: entry.type, ...KINDS[entry.type] });
        }
    }
    if (asArray(agent?.types).includes(constants.AGENT_USE_TYPES.LOCAL)) {
        badges.push({ key: 'LOCAL', ...KINDS.LOCAL });
    }
    return badges;
}

function protocolsOf(agent) {
    const seen = new Map();
    for (const entry of asArray(agent?.interfaces).filter((e) => isPlainObject(e) && e.type === REST)) {
        const label = protocolLabel(entry.protocol);
        if (label && !seen.has(label.raw.toUpperCase())) {
            seen.set(label.raw.toUpperCase(), label);
        }
    }
    return [...seen.values()];
}

function textOf(bytes) {
    if (bytes === null || bytes === undefined) {
        return '';
    }
    return Buffer.isBuffer(bytes) ? bytes.toString(constants.CHARSET_UTF8) : String(bytes);
}

function renderLocal(bytes) {
    const text = textOf(bytes);
    return renderPublisherMarkdown(text);
}

const BINDING_NAMES = { JSONRPC: 'JSON-RPC', GRPC: 'gRPC', 'HTTP+JSON': 'HTTP+JSON' };

function a2aInfoLine(bindings, protocolVersion) {
    const names = asArray(bindings).filter(Boolean).map((b) => BINDING_NAMES[String(b).toUpperCase()] || String(b));
    const parts = [];
    if (protocolVersion) parts.push(`A2A version ${protocolVersion}`);
    if (names.length) parts.push(`${names.length > 1 ? 'Transports' : 'Transport'}: ${names.join(', ')}`);
    return parts.join(' · ') || null;
}

const A2A_FEATURES = [
    { key: 'streaming', label: 'Streaming', description: 'Updates arrive while the task runs; no need to poll for them.' },
    { key: 'pushNotifications', label: 'Push notifications', description: 'The agent can send task updates to a webhook you register.' },
];
function a2aFeatures(capabilities) {
    if (!isPlainObject(capabilities)) return [];
    return A2A_FEATURES.filter((f) => capabilities[f.key] === true).map(({ label, description }) => ({ label, description }));
}

function callableTab(entry, base, definition) {
    const productionUrl = entry.endpoints?.productionUrl || null;
    const sandboxUrl = entry.endpoints?.sandboxUrl || null;
    const parsed = definition ? parseDefinition(definition.content) : null;
    const card = entry.type === A2A && definition?.type === AGENT_CARD && isPlainObject(parsed?.parsed)
        ? withoutExtendedCard(parsed.parsed) : null;
    const openApi = entry.type === REST && definition?.type === API_DEFINITION && isPlainObject(parsed?.parsed)
        ? parsed.parsed : null;

    let protocolVersion = null;
    let transports = [];
    let features = [];
    let cardUrl = null;
    if (entry.type === A2A) {
        if (card) {
            const cardInterfaces = asArray(card.supportedInterfaces).filter(isPlainObject);
            protocolVersion = [...new Set(cardInterfaces.map((i) => i.protocolVersion).filter((v) => typeof v === 'string'))]
                .join(', ') || asString(card.protocolVersion) || null;
            transports = buildTransports(card, productionUrl, sandboxUrl);
            features = a2aFeatures(card.capabilities);
        }
        cardUrl = cardLocation(entry);
    }
    const bindings = [...new Set(transports.map((t) => t.binding))];
    const resources = openApi ? { items: openApiResources(openApi), source: 'openapi' } : null;
    let auth = null;
    if (card) {
        auth = buildAuth(card.securitySchemes, card.securityRequirements || card.security, 'card');
    } else if (openApi) {
        // A scheme may be a local $ref to another; it keeps its own name, which the requirements use.
        const schemes = openApi.components?.securitySchemes || openApi.securityDefinitions;
        const resolved = isPlainObject(schemes)
            ? Object.fromEntries(Object.entries(schemes).map(([name, scheme]) => [name, resolveRef(openApi, scheme)]))
            : schemes;
        auth = buildAuth(resolved, openApi.security, 'openapi');
    }
    let rawDefinition = null;
    if (card) {
        const shown = withHonestSignatures(parsed.parsed, withPublicUrls(card, productionUrl, sandboxUrl));
        rawDefinition = { title: 'Agent Card', text: JSON.stringify(shown, null, 2) };
    } else if (openApi) {
        rawDefinition = { title: 'OpenAPI definition', text: parsed.text };
    }
    return {
        ...base,
        productionUrl,
        sandboxUrl,
        protocolVersion,
        bindings,
        a2aInfo: entry.type === A2A ? a2aInfoLine(bindings, protocolVersion) : null,
        a2aBadges: entry.type === A2A && protocolVersion ? [`A2A ${protocolVersion}`] : [],
        transports,
        grpcPreferred: transports[0]?.binding === 'GRPC',
        a2aFeatures: features,
        cardUrl,
        protocol: entry.type === REST ? protocolLabel(entry.protocol) : null,
        resources,
        auth,
        snippet: productionUrl
            ? exampleRequest(entry, transports, productionUrl, protocolVersion, resources?.items, auth)
            : null,
        snippetId: `${base.tabId}-snippet`,
        rawDefinition,
        card,
    };
}

/**
 * @param {object} metadata     the agent's APIDTO, with `.agent` from metadata_search
 * @param {Object<string, {type: string, content: Buffer|string}>} definitions
 *        stored definition files by content type (AGENT_CARD, API_DEFINITION, ...)
 */
function buildAgentViewModel(metadata, definitions = {}) {
    const offersCredentials = asArray(metadata?.subscriptionPlans).length > 0;
    const agent = metadata?.agent || {};
    const types = asArray(agent.types);
    const interfaces = asArray(agent.interfaces).filter(isPlainObject);
    const byKey = isPlainObject(definitions) ? definitions : {};

    const tabs = [];
    let sourceCard = null;
    for (const entry of interfaces) {
        if (!KINDS[entry.type] || entry.type === 'LOCAL') {
            continue;
        }
        const base = {
            tabId: `agent-use-${domId(entry.type)}`,
            label: KINDS[entry.type].label,
            isA2A: entry.type === A2A,
            isRest: entry.type === REST,
            isEvent: entry.type === EVENT,
            isLocal: false,
        };
        const definition = byKey[DEFINITION_DOC_TYPE[entry.type]] || null;
        if (entry.type === EVENT) {
            const parsed = definition?.type === AGENT_EVENT_DEFINITION ? parseDefinition(definition.content) : null;
            const summary = asyncApiSummary(parsed?.parsed);
            tabs.push({
                ...base,
                events: {
                    summary,
                    rawText: parsed?.text || '',
                    empty: !summary || summary.channels.length === 0,
                },
            });
            continue;
        }
        const tab = callableTab(entry, base, definition);
        if (tab.card && !sourceCard) {
            sourceCard = tab.card;
        }
        delete tab.card;
        tabs.push(tab);
    }
    const isLocal = types.includes(constants.AGENT_USE_TYPES.LOCAL);
    if (isLocal) {
        const local = byKey[AGENT_LOCAL_DEFINITION];
        tabs.push({
            tabId: 'agent-run',
            label: SELF_HOSTED,
            isLocal: true,
            localHtml: local?.type === AGENT_LOCAL_DEFINITION ? renderLocal(local.content) : '',
            localText: local?.type === AGENT_LOCAL_DEFINITION ? textOf(local.content) : '',
        });
    }
    tabs.forEach((tab, i) => { tab.isFirst = i === 0; });
    const accessTabs = tabs.filter((tab) => tab.auth || tab.snippet || tab.grpcPreferred)
        .map((tab, i) => ({ ...tab, accessId: `${tab.tabId}-access`, isFirstAccess: i === 0 }));

    const skills = sourceCard
        ? { items: asArray(sourceCard.skills).filter(isPlainObject).map(toSkill), source: 'card' }
        : { items: asArray(agent.skills).filter(isPlainObject).map(toSkill), source: 'yaml' };
    const isCallable = interfaces.some((entry) => entry.type === A2A || entry.type === REST);

    return {
        types,
        badges: kindBadges(agent),
        skills,
        tabs,
        tabsMany: tabs.length > 1,
        accessTabs,
        accessTabsMany: accessTabs.length > 1,
        accessHasAuth: accessTabs.some((tab) => tab.auth),
        isCallable,
        isLocal,
        offersCredentials,
        models: buildModels(agent.models),
        agentId: asString(agent.agentId) || null,
    };
}

module.exports = {
    buildAgentViewModel,
    cardLocation,
    asyncApiSummary,
    kindBadges,
    parseDefinition,
    protocolsOf,
};
