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

// Turns a kind: Agent document into an api_metadata row and its stored definition files.

const crypto = require('crypto');
const path = require('path');
const { isDeepStrictEqual } = require('util');
const apiFileDao = require('../dao/apiFileDao');
const apiDao = require('../dao/apiDao');
const constants = require('../utils/constants');
const logger = require('../config/logger');
const { config } = require('../config/configLoader');
const { parseJsonColumn } = require('../db/rows');
const { withCardUrls, withoutDefaultCardUrls } = require('../utils/agentCardUrl');
const { ValidationError, CustomError } = require('../utils/errors/customErrors');
const {
    validateAgentArtifact, isPlainObject, shownName, isAllowedHttpUrl, toText, assertDocumentSize,
} = require('./agentArtifactValidation');

const { A2A, REST } = constants.AGENT_INTERFACE_TYPES;
const USE_API = constants.AGENT_USE_TYPES.API;
const LIMITS = constants.AGENT_FIELD_LIMITS;
const DEFAULT_MAX_AGENT_DEFINITION_BYTES = 1048576;
const DEFAULT_MAX_AGENT_MARKDOWN_BYTES = 102400;

const maxMarkdownBytes = () => config.uploads?.maxAgentMarkdownBytes || DEFAULT_MAX_AGENT_MARKDOWN_BYTES;

/**
 * Refuses an agent's Markdown (its landing page and .md documents) over the size limit, since
 * the agent pages render it on each visit.
 * @param {Array<{fileName?: string, type?: string, content?: Buffer|string, buffer?: Buffer|string}>} files
 */
function assertAgentMarkdownSize(files) {
    const limit = maxMarkdownBytes();
    for (const file of files || []) {
        const name = String(file?.fileName || file?.originalname || '');
        const markdown = file?.type === constants.DOC_TYPES.API_LANDING || /\.(md|markdown)$/i.test(name);
        const body = file?.content ?? file?.buffer ?? '';
        if (markdown && Buffer.byteLength(body) > limit) {
            throw new CustomError(413, 'Payload Too Large', `The Markdown file '${shownName(path.basename(name))}' is too large.`);
        }
    }
}

const cardString = (card, key) => (isPlainObject(card) && typeof card[key] === 'string' && card[key].trim()
    ? card[key].trim()
    : undefined);

const withoutEmpty = (object) => Object.fromEntries(Object.entries(object)
    .filter(([, value]) => value !== undefined && value !== null));

const PUBLIC_AGENT_KEYS = ['types', 'interfaces', 'skills', 'models', 'provider', 'agentId', 'annotations'];

const isGiven = (value) => value !== undefined && value !== null && value !== '';

// The handle a create gives an API or MCP server sent without one.
function derivedHandle(flat) {
    if (typeof flat.name !== 'string' || !flat.name.trim() || !['string', 'number'].includes(typeof flat.version)
        || String(flat.version) === '') {
        return undefined;
    }
    return `${flat.name.toLowerCase().replace(/\s+/g, '')}-v${flat.version}`;
}

const sameValue = (sent, stored) => isDeepStrictEqual(sent, stored)
    || (['string', 'number'].includes(typeof sent) && ['string', 'number'].includes(typeof stored)
        && String(sent) === String(stored));

// The flat JSON form (as /mcp-servers takes, agent fields under `agent`) as a kind: Agent document.
// Read-only response fields are ignored, so a GET response can be sent back as is.
// options.id is the agent being updated; options.stored is its stored state, so values the card
// filled and sent back unchanged stay filled from the card. options.newCard says the update brings
// another card: a name, version or description sent with it is then kept, not taken from that card.
function flatToAgentDocument(flat, options = {}) {
    const agent = isPlainObject(flat.agent) ? flat.agent : {};
    const owners = isPlainObject(flat.owners) ? withoutEmpty(flat.owners) : flat.owners;
    // As for APIs and MCP servers, each plan is an { "id" } object.
    if (Array.isArray(flat.subscriptionPlans) && flat.subscriptionPlans.some((plan) =>
        !isPlainObject(plan) || typeof plan.id !== 'string' || !plan.id.trim())) {
        throw new ValidationError(
            'Each entry in subscriptionPlans must be an object with a non-empty plan id, e.g. {"id": "gold"}');
    }
    const plans = Array.isArray(flat.subscriptionPlans)
        ? flat.subscriptionPlans.map((plan) => plan.id)
        : flat.subscriptionPlans;
    const listing = {
        displayName: flat.name,
        version: flat.version,
        description: flat.description,
        provider: agent.provider,
    };
    const stored = options.stored;
    // Only while the agent keeps its A2A interface and a card, which fills the value again.
    const keepsCard = Array.isArray(agent.interfaces)
        && agent.interfaces.some((entry) => entry?.type === constants.AGENT_INTERFACE_TYPES.A2A)
        && Boolean(stored?.definitions?.[constants.DOC_TYPES.AGENT_CARD]);
    for (const key of keepsCard && Array.isArray(stored?.fromCard) ? stored.fromCard : []) {
        if (options.newCard && key !== 'provider') continue;
        if (Object.hasOwn(listing, key) && isGiven(listing[key]) && sameValue(listing[key], stored.listing?.[key])) {
            listing[key] = undefined;
        }
    }
    const name = [flat.id, flat.handle].find(isGiven) ?? options.id ?? derivedHandle(flat);
    return {
        apiVersion: constants.AGENT_API_VERSION,
        kind: constants.API_TYPE.AGENT,
        metadata: withoutEmpty({ name, annotations: agent.annotations }),
        spec: withoutEmpty({
            ...listing,
            referenceId: flat.referenceId ?? flat.refId,
            agentId: agent.agentId,
            status: flat.status,
            agentVisibility: flat.agentVisibility,
            labels: flat.labels,
            tags: flat.tags,
            businessInformation: owners,
            models: agent.models,
            skills: agent.skills,
            subscriptionPlans: plans,
            interfaces: agent.interfaces,
            types: agent.types,
        }),
    };
}

// Unknown top-level keys are ignored, as for MCP servers; unknown `agent` keys are refused.
function checkFlatAgent(flat) {
    if (flat.agent === undefined || flat.agent === null) {
        return;
    }
    if (!isPlainObject(flat.agent)) {
        throw new ValidationError("Field 'agent' is invalid.");
    }
    const problems = Object.keys(flat.agent)
        .filter((key) => !PUBLIC_AGENT_KEYS.includes(key))
        .map((key) => `Field '${shownName(`agent.${key}`)}' is not allowed. Remove it.`);
    if (problems.length) {
        throw new ValidationError(problems[0], problems.map((message) => ({ message })));
    }
}

function mapFlatAgent(flat, mapDocument, options) {
    checkFlatAgent(flat);
    const doc = flatToAgentDocument(flat, options);
    if (!doc.metadata.name) {
        throw new ValidationError("Field 'id' is required.");
    }
    const mapped = mapDocument(doc);
    // Checked with the request's type, as for MCP servers.
    if (flat.type !== undefined) {
        mapped.type = flat.type;
    }
    // No plans in an update keeps the current ones.
    if (flat.subscriptionPlans === undefined || flat.subscriptionPlans === null) {
        mapped.subscriptionPlans = undefined;
    }
    for (const key of ['docsToRemove', 'removeThumbnail']) {
        if (flat[key] !== undefined) {
            mapped[key] = flat[key];
        }
    }
    Object.defineProperty(mapped, 'agentFlat', { value: true, enumerable: false });
    return mapped;
}

// JSON metadata is the flat form, as for MCP servers. A kind: Agent document comes as a file or in a ZIP.
function mapAgentJsonMetadata(parsed, mapDocument, options = {}) {
    if (!isPlainObject(parsed)) {
        throw new ValidationError("Field 'metadata' must be a JSON object.");
    }
    if (parsed.kind !== undefined) {
        throw new ValidationError("Field 'kind' is not allowed in JSON metadata. Upload the kind: Agent document "
            + "as a file (agent.yaml) or in a ZIP, or send the flat JSON form.");
    }
    assertDocumentSize(parsed, LIMITS.documentNodes, LIMITS.documentDepth, LIMITS.documentText);
    return mapFlatAgent(parsed, mapDocument, options);
}

// The stored agent fields a response shows; internal bookkeeping is left out. An A2A interface stored
// without a card URL shows the one it gets by default.
function publicAgentView(agent) {
    const source = isPlainObject(agent) ? agent : {};
    return Object.fromEntries(PUBLIC_AGENT_KEYS
        .filter((key) => source[key] !== undefined)
        .map((key) => [key, key === 'interfaces' ? withCardUrls(source[key]) : source[key]]));
}

// Unknown `*Definition` parts are passed on so the validator rejects them by name.
function collectAgentUploads(files, fullApiBundle) {
    if (isPlainObject(fullApiBundle?.agentDefinitions)) {
        return fullApiBundle.agentDefinitions;
    }
    const uploads = {};
    for (const [field, parts] of Object.entries(isPlainObject(files) ? files : {})) {
        if (!/(^d|D)efinition$/.test(field) || !Array.isArray(parts) || !parts.length) {
            continue;
        }
        if (parts.length > 1) {
            throw new ValidationError(`Field '${shownName(field)}' takes one file.`);
        }
        uploads[field] = { fileName: path.basename(String(parts[0].originalname || '')), buffer: parts[0].buffer };
    }
    return uploads;
}

async function loadExistingAgentState(orgId, apiId) {
    const rows = await apiFileDao.listAgentDefinitions(orgId, apiId);
    const definitions = {};
    for (const row of rows) {
        const entry = { docType: row.type, card: null };
        if (row.type === constants.DOC_TYPES.AGENT_CARD && row.file_content) {
            try {
                // Read as on upload: a leading byte-order mark is skipped.
                entry.card = JSON.parse(toText(Buffer.from(row.file_content)));
            } catch {
                logger.warn('Stored agent card could not be parsed', { apiId });
            }
        }
        definitions[row.type] = entry;
    }
    const [api] = await apiDao.get(orgId, apiId);
    const agent = parseJsonColumn(api?.metadata_search)?.agent;
    return {
        definitions,
        skillIds: isPlainObject(agent?.skillIds) ? agent.skillIds : {},
        fromCard: Array.isArray(agent?.fromCard) ? agent.fromCard : [],
        interfaces: Array.isArray(agent?.interfaces) ? agent.interfaces : [],
        listing: { displayName: api?.name, version: api?.version, description: api?.description, provider: agent?.provider },
    };
}

// The card's skill names, descriptions and tags, copied so the listing can search them.
function cardSkillSummary(card) {
    const text = (value) => (typeof value === 'string' && value.trim() ? value.trim() : undefined);
    const skills = (isPlainObject(card) && Array.isArray(card.skills) ? card.skills : [])
        .filter(isPlainObject)
        .map((skill) => {
            const tags = (Array.isArray(skill.tags) ? skill.tags : []).map(text).filter(Boolean);
            return Object.fromEntries(Object.entries({
                name: text(skill.name) || text(skill.id),
                description: text(skill.description),
                tags: tags.length ? tags : undefined,
            }).filter(([, value]) => value !== undefined));
        })
        .filter((skill) => skill.name);
    return skills.length ? skills : undefined;
}

// A stable UUID per skill id, kept across updates.
function assignSkillIds(skills, card, existingIds) {
    const cardSkills = isPlainObject(card) && Array.isArray(card.skills) ? card.skills : [];
    const ids = Object.create(null);
    for (const skill of [...(Array.isArray(skills) ? skills : []), ...cardSkills]) {
        const id = isPlainObject(skill) && typeof skill.id === 'string' ? skill.id : null;
        if (id && !Object.hasOwn(ids, id)) {
            ids[id] = Object.hasOwn(existingIds || {}, id) ? existingIds[id] : crypto.randomUUID();
        }
    }
    return Object.keys(ids).length ? ids : undefined;
}

// Document fields under their flat JSON names, as the caller sent them.
const FLAT_NAMES = {
    'metadata.name': 'id',
    'metadata.annotations': 'agent.annotations',
    'spec.displayName': 'name',
    'spec.businessInformation': 'owners',
    'spec.types': 'agent.types',
    'spec.interfaces': 'agent.interfaces',
    'spec.skills': 'agent.skills',
    'spec.models': 'agent.models',
    'spec.provider': 'agent.provider',
    'spec.agentId': 'agent.agentId',
};

// Errors in the flat form name the flat fields: `spec.version` is `version`, and so on.
function withFlatNames(error) {
    const rename = (message) => String(message).replace(/\b(?:spec|metadata)\.[A-Za-z]+\b/g,
        (field) => FLAT_NAMES[field] || (field.startsWith('spec.') ? field.slice('spec.'.length) : field));
    return new ValidationError(rename(error.message),
        error.errors?.map((entry) => ({ ...entry, message: rename(entry.message) })));
}

function prepareAgentArtifact(apiMetadata, uploads, existing) {
    const spec = apiMetadata.agentSpec;
    if (!spec) {
        throw new ValidationError("Field 'kind' must be 'Agent'.");
    }
    // A card URL that is only the default one is not stored, so it follows the production address. It is
    // dropped before the checks: a long production address can make it longer than a given one may be.
    const given = Array.isArray(spec.interfaces)
        ? { ...spec, interfaces: withoutDefaultCardUrls(spec.interfaces, existing?.interfaces) } : spec;
    let result;
    try {
        result = validateAgentArtifact(apiMetadata.agentDocumentMetadata, given, uploads, {
            maxDefinitionBytes: config.uploads?.maxAgentDefinitionBytes || DEFAULT_MAX_AGENT_DEFINITION_BYTES,
            maxMarkdownBytes: maxMarkdownBytes(),
            existing: existing || undefined,
        });
    } catch (error) {
        throw apiMetadata.agentFlat && error instanceof ValidationError ? withFlatNames(error) : error;
    }
    const doc = result.spec;
    const card = result.card;
    if (!existing && typeof apiMetadata.referenceId === 'string' && !apiMetadata.referenceId.trim()) {
        apiMetadata.referenceId = undefined;
    }
    // The validator counts an empty object or list as absent (any other non-text value is refused),
    // so these text fields are stored as absent too, never as the text "{}" or "[]".
    const emptyShape = (value) => typeof value === 'object' && value !== null;
    for (const key of ['referenceId', 'status']) {
        if (emptyShape(apiMetadata[key])) {
            apiMetadata[key] = undefined;
        }
    }
    for (const key of Object.keys(apiMetadata.owners || {})) {
        if (emptyShape(apiMetadata.owners[key])) {
            apiMetadata.owners[key] = undefined;
        }
    }

    // Remember which fields came from the card so a download returns the document as written.
    const fromCard = [];
    const listing = {
        name: doc.displayName,
        version: doc.version !== undefined ? String(doc.version) : undefined,
        description: doc.description,
    };
    for (const [field, cardKey, docKey] of [['name', 'name', 'displayName'], ['version', 'version', 'version'],
        ['description', 'description', 'description']]) {
        if (listing[field] === undefined && cardString(card, cardKey)) {
            listing[field] = cardString(card, cardKey);
            fromCard.push(docKey);
        }
    }
    // The validator refuses a card name or version over its limit; a long card description is cut.
    if (listing.description && listing.description.length > LIMITS.description) {
        listing.description = listing.description.slice(0, LIMITS.description);
    }
    let provider = doc.provider;
    if (!provider && cardString(card?.provider, 'organization')) {
        provider = { organization: cardString(card.provider, 'organization') };
        const url = cardString(card.provider, 'url');
        if (url && isAllowedHttpUrl(url)) {
            provider.url = url;
        } else if (url) {
            result.warnings.push("The agent card's provider URL is not an http(s) URL without credentials, so it is left out.");
        }
        fromCard.push('provider');
    }
    apiMetadata.name = listing.name;
    apiMetadata.version = listing.version;
    apiMetadata.description = listing.description || null;

    const agent = {
        types: result.types,
        annotations: result.metadata.annotations,
        agentId: doc.agentId,
        provider,
        models: doc.models,
        skills: result.skills,
        skillIds: assignSkillIds(result.skills, card, existing?.skillIds),
        interfaces: result.interfaces.length ? result.interfaces : undefined,
        fromCard: fromCard.length ? fromCard : undefined,
        cardSkills: cardSkillSummary(card),
    };
    apiMetadata.agent = Object.fromEntries(Object.entries(agent).filter(([, value]) => value !== undefined));

    const main = result.interfaces.find((entry) => entry.type === A2A || entry.type === REST);
    apiMetadata.endPoints = {
        productionURL: main?.endpoints?.productionUrl,
        sandboxURL: main?.endpoints?.sandboxUrl,
    };
    // A document lists every plan; flat JSON without plans keeps the current ones, as for MCP servers.
    if (!Array.isArray(doc.subscriptionPlans) && (!apiMetadata.agentFlat || !result.types.includes(USE_API))) {
        apiMetadata.subscriptionPlans = [];
    }
    if (result.warnings.length) {
        logger.info('Agent accepted with warnings', { handle: apiMetadata.handle, warnings: result.warnings });
    }
    return {
        definitions: result.definitions,
        keep: new Set(result.keep),
    };
}

const STORED_BASE_NAMES = {
    [constants.DOC_TYPES.API_DEFINITION]: 'openapi',
    [constants.DOC_TYPES.AGENT_EVENT_DEFINITION]: 'asyncapi',
};

function storedFileName(definition) {
    if (definition.docType === constants.DOC_TYPES.AGENT_CARD) {
        return 'agent-card.json';
    }
    if (definition.docType === constants.DOC_TYPES.AGENT_LOCAL_DEFINITION) {
        return 'run-locally.md';
    }
    const extension = path.extname(definition.fileName || '').toLowerCase();
    const isJson = extension === '.json'
        || (!['.yaml', '.yml'].includes(extension) && Buffer.from(definition.buffer).toString('utf8').trimStart().startsWith('{'));
    return `${STORED_BASE_NAMES[definition.docType]}.${isJson ? 'json' : 'yaml'}`;
}

async function storeAgentDefinitions(prepared, apiId, orgId, userId, t) {
    if (!prepared) {
        return;
    }
    const replaced = new Set(prepared.definitions.map((entry) => entry.docType));
    for (const row of await apiFileDao.listAgentDefinitions(orgId, apiId, t, { withContent: false })) {
        if (!prepared.keep.has(row.type) || replaced.has(row.type)) {
            await apiFileDao.deleteAll(row.type, orgId, apiId, t);
        }
    }
    for (const definition of prepared.definitions) {
        await apiFileDao.store(definition.buffer, storedFileName(definition), apiId, definition.docType, userId, t);
    }
}

module.exports = {
    mapAgentJsonMetadata,
    flatToAgentDocument,
    publicAgentView,
    collectAgentUploads,
    loadExistingAgentState,
    prepareAgentArtifact,
    storeAgentDefinitions,
    assignSkillIds,
    assertAgentMarkdownSize,
};
