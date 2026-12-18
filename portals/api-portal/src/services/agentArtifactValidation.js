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

// Validates a kind: Agent document and its definition files. No config, DB or logger access.

const constants = require('../utils/constants');
const yaml = require('../utils/yaml');
const { ValidationError, CustomError } = require('../utils/errors/customErrors');

const { API, EVENT, LOCAL } = constants.AGENT_USE_TYPES;
const { A2A, REST } = constants.AGENT_INTERFACE_TYPES;
const EVENT_INTERFACE = constants.AGENT_INTERFACE_TYPES.EVENT;
const INTERFACE_TYPES = Object.values(constants.AGENT_INTERFACE_TYPES);
const USE_TYPES = Object.values(constants.AGENT_USE_TYPES);
const LIMITS = constants.AGENT_FIELD_LIMITS;
const { AGENT_CARD, API_DEFINITION, AGENT_EVENT_DEFINITION, AGENT_LOCAL_DEFINITION } = constants.DOC_TYPES;

const DEFINITION_FIELDS = {
    [A2A]: { field: 'a2aDefinition', docType: AGENT_CARD },
    [REST]: { field: 'restDefinition', docType: API_DEFINITION },
    [EVENT_INTERFACE]: { field: 'eventDefinition', docType: AGENT_EVENT_DEFINITION },
    [LOCAL]: { field: 'localDefinition', docType: AGENT_LOCAL_DEFINITION },
};
const UPLOAD_FIELDS = Object.values(DEFINITION_FIELDS).map((entry) => entry.field);

const MEDIA_TYPE = /^[A-Za-z0-9!#$&^_.+-]+\/[A-Za-z0-9!#$&^_.+*-]+(\s*;.*)?$/;
const HANDLE = /^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$/;
const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

const METADATA_KEYS = new Set(['name', 'annotations']);
const SPEC_KEYS = new Set(['types', 'displayName', 'version', 'description', 'provider', 'referenceId', 'agentId',
    'status', 'agentVisibility', 'labels', 'tags', 'businessInformation', 'models', 'skills', 'subscriptionPlans',
    'interfaces']);
const INTERFACE_KEYS = {
    [A2A]: new Set(['type', 'cardUrl', 'endpoints']),
    [REST]: new Set(['type', 'protocol', 'endpoints']),
    [EVENT_INTERFACE]: new Set(['type']),
};
const SKILL_KEYS = new Set(['id', 'name', 'description', 'tags', 'examples', 'inputModes', 'outputModes']);

const isPresent = (value) => value !== undefined && value !== null;
const isPlainObject = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const isNonEmptyString = (value) => typeof value === 'string' && value.trim() !== '';

// A field name from the request, shortened for an error message.
const MAX_SHOWN_NAME = 64;
const shownName = (name) => {
    const text = String(name);
    return text.length > MAX_SHOWN_NAME ? `${text.slice(0, MAX_SHOWN_NAME)}...` : text;
};

// Limit YAML size after aliases are expanded. Every value counts, scalars included.
// maxDepth, when given, also limits nesting, so later recursive steps cannot run out of stack.
// maxText, when given, limits the total length of all keys and text values, each copy counted,
// because the stored document is written out in full.
function assertDocumentSize(value, budget = LIMITS.documentNodes, maxDepth = Infinity, maxText = Infinity) {
    const tooLarge = () => new CustomError(413, 'Payload Too Large', 'The agent document is too large.');
    let seen = 0;
    let text = 0;
    const stack = [[value, 0]];
    while (stack.length) {
        const [node, depth] = stack.pop();
        seen += 1;
        if (seen > budget) {
            throw tooLarge();
        }
        if (typeof node === 'string') {
            text += node.length;
            if (text > maxText) {
                throw tooLarge();
            }
            continue;
        }
        if (node === null || typeof node !== 'object') {
            continue;
        }
        if (depth >= maxDepth) {
            throw new ValidationError('The agent document is nested too deeply.');
        }
        let children = node;
        if (!Array.isArray(node)) {
            const keys = Object.keys(node);
            for (const key of keys) {
                text += key.length;
            }
            if (text > maxText) {
                throw tooLarge();
            }
            children = keys.map((key) => node[key]);
        }
        if (seen + stack.length + children.length > budget) {
            throw tooLarge();
        }
        for (const child of children) {
            stack.push([child, depth + 1]);
        }
    }
}

// `bearer: []` in a security requirement means "no scopes", not absent.
const KEEP_WHOLE = new Set(['security', 'scopes', 'annotations']);

function pruneEmpty(value) {
    if (Array.isArray(value)) {
        return value.map((item) => (isPlainObject(item) || Array.isArray(item) ? pruneEmpty(item) : item));
    }
    if (!isPlainObject(value)) {
        return value;
    }
    const out = {};
    for (const [key, raw] of Object.entries(value)) {
        let item = raw;
        if (!KEEP_WHOLE.has(key) && (isPlainObject(raw) || Array.isArray(raw))) {
            item = pruneEmpty(raw);
        }
        if (item === null || item === undefined) {
            continue;
        }
        if (typeof item === 'string' && item.trim() === '') {
            continue;
        }
        if (Array.isArray(item) && item.length === 0) {
            continue;
        }
        if (isPlainObject(item) && Object.keys(item).length === 0) {
            continue;
        }
        // defineProperty stores `__proto__` as a plain key, so the unknown-field check rejects it.
        Object.defineProperty(out, key, { value: item, enumerable: true, writable: true, configurable: true });
    }
    return out;
}

class Problems {
    constructor() {
        this.list = [];
        // A set beside the list: a document with many unknown fields must not make each add scan them all.
        this.seen = new Set();
    }

    add(message) {
        if (!this.seen.has(message)) {
            this.seen.add(message);
            this.list.push(message);
        }
    }

    required(field) { this.add(`Field '${field}' is required.`); }

    invalid(field) { this.add(`Field '${field}' is invalid.`); }

    tooLong(field) { this.add(`Field '${field}' is too long.`); }

    unique(field) { this.add(`Field '${field}' must be unique.`); }

    notAllowed(field) {
        this.add(`Field '${shownName(field)}' is not allowed. Remove it.`);
    }

    notWithCard(field) {
        this.add(`Field '${field}' cannot be used when an agent card is provided. Remove it; the card supplies it.`);
    }

    unknownKeys(object, allowed, at) {
        for (const key of Object.keys(object)) {
            if (!allowed.has(key)) {
                this.notAllowed(at ? `${at}.${key}` : key);
            }
        }
    }

    throwIfAny() {
        if (this.list.length) {
            throw new ValidationError(this.list[0], this.list.map((message) => ({ message })));
        }
    }
}

function checkHttpUrl(problems, value, field) {
    if (typeof value !== 'string') {
        problems.invalid(field);
        return;
    }
    if (value.length > LIMITS.url) {
        problems.tooLong(field);
        return;
    }
    let parsed;
    try {
        parsed = new URL(value);
    } catch {
        problems.invalid(field);
        return;
    }
    // Only http(s), with no credentials in the URL.
    if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || parsed.username || parsed.password) {
        problems.invalid(field);
    }
}

// The same rule as checkHttpUrl, as a yes or no.
function isAllowedHttpUrl(value) {
    const problems = new Problems();
    checkHttpUrl(problems, value, 'url');
    return problems.list.length === 0;
}

function checkString(problems, value, field, maxLength) {
    if (!isPresent(value)) {
        return;
    }
    if (typeof value !== 'string') {
        problems.invalid(field);
    } else if (maxLength && value.length > maxLength) {
        problems.tooLong(field);
    }
}

// A string, or a number written without quotes (YAML reads `1.0` as a number).
function checkVersionLike(problems, value, field, maxLength) {
    if (!isPresent(value)) {
        return;
    }
    if (typeof value !== 'string' && typeof value !== 'number') {
        problems.invalid(field);
    } else if (String(value).length > maxLength) {
        problems.tooLong(field);
    }
}

function checkStringList(problems, value, field) {
    if (!isPresent(value)) {
        return;
    }
    if (!Array.isArray(value) || value.some((item) => !isNonEmptyString(item))) {
        problems.invalid(field);
    }
}

function checkMediaTypes(problems, value, field) {
    if (!isPresent(value)) {
        return;
    }
    if (!Array.isArray(value) || value.some((item) => typeof item !== 'string' || !MEDIA_TYPE.test(item))) {
        problems.invalid(field);
    }
}

const toBuffer = (upload) => (Buffer.isBuffer(upload.buffer)
    ? upload.buffer
    : Buffer.from(String(upload.buffer ?? ''), constants.CHARSET_UTF8));

// The file is stored as uploaded; a UTF-8 byte order mark is skipped only for parsing.
const UTF8_BOM = Buffer.from([0xEF, 0xBB, 0xBF]);
const toText = (buffer) => (buffer.subarray(0, 3).equals(UTF8_BOM) ? buffer.subarray(3) : buffer)
    .toString(constants.CHARSET_UTF8);

function parseJsonOrYaml(text) {
    try {
        return JSON.parse(text);
    } catch {
        try {
            return yaml.load(text);
        } catch {
            return null;
        }
    }
}

function parseDefinition(problems, interfaceType, upload, field, maxDefinitionBytes) {
    const buffer = toBuffer(upload);
    if (buffer.length > maxDefinitionBytes) {
        throw new CustomError(413, 'Payload Too Large', 'The agent definition is too large.');
    }
    const text = toText(buffer);
    let parsed;
    if (interfaceType === A2A) {
        try {
            parsed = JSON.parse(text);
        } catch {
            parsed = null;
        }
        if (!isPlainObject(parsed)) {
            problems.add(`Field '${field}' must be an agent card (a JSON object).`);
            return null;
        }
    } else {
        parsed = parseJsonOrYaml(text);
        if (interfaceType === REST && (!isPlainObject(parsed) || (!isPresent(parsed.openapi) && !isPresent(parsed.swagger)))) {
            problems.add(`Field '${field}' must be an OpenAPI document.`);
            return null;
        }
        if (interfaceType === EVENT_INTERFACE
            && (!isPlainObject(parsed) || typeof parsed.asyncapi !== 'string' || !/^[23]\./.test(parsed.asyncapi))) {
            problems.add(`Field '${field}' must be an AsyncAPI 2 or 3 document.`);
            return null;
        }
    }
    try {
        // The same nesting limit as the agent document: the pages read definitions recursively.
        assertDocumentSize(parsed, LIMITS.documentNodes, LIMITS.documentDepth);
    } catch (error) {
        if (!(error instanceof ValidationError)) {
            throw error;
        }
        problems.add(`Field '${field}' is nested too deeply (at most ${LIMITS.documentDepth} levels).`);
        return null;
    }
    return { buffer, parsed };
}

function parseLocalDefinition(problems, upload, field, maxDefinitionBytes, maxMarkdownBytes = Infinity) {
    const buffer = toBuffer(upload);
    if (buffer.length > maxDefinitionBytes) {
        throw new CustomError(413, 'Payload Too Large', 'The agent definition is too large.');
    }
    if (buffer.length > maxMarkdownBytes) {
        const name = String(upload?.fileName || field).split(/[\\/]/).pop();
        throw new CustomError(413, 'Payload Too Large', `The Markdown file '${shownName(name)}' is too large.`);
    }
    const text = toText(buffer);
    if (text.includes('\u0000') || text.includes('\ufffd') || !text.trim()) {
        problems.add(`Field '${field}' must be a Markdown text file.`);
        return null;
    }
    return { buffer };
}

// A2A 1.0 supportedInterfaces, else the 0.3 top-level url.
function cardUrls(card) {
    if (!isPlainObject(card)) {
        return [];
    }
    const interfaces = Array.isArray(card.supportedInterfaces) ? card.supportedInterfaces.filter(isPlainObject) : [];
    const urls = interfaces.map((entry) => entry.url).filter((url) => typeof url === 'string' && url);
    if (urls.length) {
        return urls;
    }
    return typeof card.url === 'string' && card.url ? [card.url] : [];
}

const trimSlash = (url) => String(url).replace(/\/+$/, '');

function cardMatchesEndpoints(card, endpoints) {
    const bases = [endpoints?.productionUrl, endpoints?.sandboxUrl].filter(isNonEmptyString).map(trimSlash);
    const urls = cardUrls(card);
    if (!bases.length || !urls.length) {
        return true;
    }
    return urls.every((url) => {
        const target = trimSlash(url);
        return bases.some((base) => target === base || target.startsWith(`${base}/`));
    });
}

function validateMetadata(problems, metadata) {
    problems.unknownKeys(metadata, METADATA_KEYS, 'metadata');
    if (!isNonEmptyString(metadata.name)) {
        problems.required('metadata.name');
    } else if (metadata.name.length > LIMITS.handle) {
        problems.tooLong('metadata.name');
    } else if (!HANDLE.test(metadata.name)) {
        problems.invalid('metadata.name');
    }
    if (isPresent(metadata.annotations)) {
        if (!isPlainObject(metadata.annotations)
            || Object.values(metadata.annotations).some((value) => typeof value !== 'string')) {
            problems.invalid('metadata.annotations');
        }
    }
}

function validateListing(problems, spec) {
    checkString(problems, spec.displayName, 'spec.displayName', LIMITS.displayName);
    checkVersionLike(problems, spec.version, 'spec.version', LIMITS.version);
    checkString(problems, spec.description, 'spec.description', LIMITS.description);
    if (isPresent(spec.provider)) {
        if (!isPlainObject(spec.provider)) {
            problems.invalid('spec.provider');
        } else {
            problems.unknownKeys(spec.provider, new Set(['organization', 'url']), 'spec.provider');
            if (!isNonEmptyString(spec.provider.organization)) {
                problems.required('spec.provider.organization');
            }
            checkString(problems, spec.provider.organization, 'spec.provider.organization', LIMITS.displayName);
            if (isPresent(spec.provider.url)) {
                checkHttpUrl(problems, spec.provider.url, 'spec.provider.url');
            }
        }
    }
    checkString(problems, spec.referenceId, 'spec.referenceId', LIMITS.referenceId);
    checkString(problems, spec.agentId, 'spec.agentId', LIMITS.agentId);
    if (isPresent(spec.status) && ![constants.API_STATUS.PUBLISHED, constants.API_STATUS.DEPRECATED].includes(spec.status)) {
        problems.invalid('spec.status');
    }
    if (isPresent(spec.agentVisibility) && (typeof spec.agentVisibility !== 'string'
        || !Object.values(constants.AGENT_VISIBILITY).includes(spec.agentVisibility.toUpperCase()))) {
        problems.invalid('spec.agentVisibility');
    }
    checkStringList(problems, spec.labels, 'spec.labels');
    checkStringList(problems, spec.tags, 'spec.tags');
    if (isPresent(spec.businessInformation)) {
        const info = spec.businessInformation;
        if (!isPlainObject(info)) {
            problems.invalid('spec.businessInformation');
        } else {
            problems.unknownKeys(info, new Set(['businessOwner', 'businessOwnerEmail', 'technicalOwner',
                'technicalOwnerEmail']), 'spec.businessInformation');
            for (const key of ['businessOwner', 'technicalOwner']) {
                checkString(problems, info[key], `spec.businessInformation.${key}`, LIMITS.displayName);
            }
            for (const key of ['businessOwnerEmail', 'technicalOwnerEmail']) {
                if (isPresent(info[key]) && (typeof info[key] !== 'string' || !EMAIL.test(info[key])
                    || info[key].length > LIMITS.displayName)) {
                    problems.invalid(`spec.businessInformation.${key}`);
                }
            }
        }
    }
    if (isPresent(spec.models)) {
        if (!Array.isArray(spec.models)) {
            problems.invalid('spec.models');
        } else {
            spec.models.forEach((model, i) => {
                const at = `spec.models[${i}]`;
                if (!isPlainObject(model)) {
                    problems.invalid(at);
                    return;
                }
                problems.unknownKeys(model, new Set(['provider', 'name']), at);
                if (!isNonEmptyString(model.provider) && !isNonEmptyString(model.name)) {
                    problems.add(`Field '${at}' needs a provider or a name. Add at least one of them.`);
                }
                checkString(problems, model.provider, `${at}.provider`, LIMITS.modelField);
                checkString(problems, model.name, `${at}.name`, LIMITS.modelField);
            });
        }
    }
}

function validateSkills(problems, skills) {
    if (!Array.isArray(skills)) {
        problems.invalid('spec.skills');
        return;
    }
    const ids = new Set();
    skills.forEach((skill, i) => {
        const at = `spec.skills[${i}]`;
        if (!isPlainObject(skill)) {
            problems.invalid(at);
            return;
        }
        problems.unknownKeys(skill, SKILL_KEYS, at);
        for (const key of ['id', 'name', 'description']) {
            if (!isNonEmptyString(skill[key])) {
                problems.required(`${at}.${key}`);
            }
        }
        checkString(problems, skill.id, `${at}.id`, LIMITS.skillId);
        checkString(problems, skill.name, `${at}.name`, LIMITS.displayName);
        checkString(problems, skill.description, `${at}.description`, LIMITS.description);
        if (isNonEmptyString(skill.id)) {
            if (ids.has(skill.id)) {
                problems.unique(`${at}.id`);
            }
            ids.add(skill.id);
        }
        checkStringList(problems, skill.tags, `${at}.tags`);
        checkStringList(problems, skill.examples, `${at}.examples`);
        checkMediaTypes(problems, skill.inputModes, `${at}.inputModes`);
        checkMediaTypes(problems, skill.outputModes, `${at}.outputModes`);
    });
}

function validateEndpoints(problems, entry, at) {
    if (!isPlainObject(entry.endpoints) || !isPresent(entry.endpoints.productionUrl)) {
        problems.required(`${at}.endpoints.productionUrl`);
        return;
    }
    problems.unknownKeys(entry.endpoints, new Set(['productionUrl', 'sandboxUrl']), `${at}.endpoints`);
    checkHttpUrl(problems, entry.endpoints.productionUrl, `${at}.endpoints.productionUrl`);
    if (isPresent(entry.endpoints.sandboxUrl)) {
        checkHttpUrl(problems, entry.endpoints.sandboxUrl, `${at}.endpoints.sandboxUrl`);
    }
}

function validateInterface(problems, entry, at) {
    problems.unknownKeys(entry, INTERFACE_KEYS[entry.type], at);
    const normalized = { ...entry };
    if (entry.type === EVENT_INTERFACE) {
        return normalized;
    }
    validateEndpoints(problems, entry, at);
    if (entry.type === A2A) {
        if (isPresent(entry.cardUrl)) {
            checkHttpUrl(problems, entry.cardUrl, `${at}.cardUrl`);
        }
        return normalized;
    }
    checkString(problems, entry.protocol, `${at}.protocol`, LIMITS.protocol);
    return normalized;
}

/**
 * @param {Object<string, {fileName?: string, buffer: Buffer|string}>} uploads definition files by upload field
 * @param {{maxDefinitionBytes: number, maxMarkdownBytes?: number, existing?: {definitions?: object}}} options
 *     existing: stored files by content type
 * @returns `definitions` to store, `keep` content types whose stored file stays, `card` the Agent Card in force.
 */
function validateAgentArtifact(metadataIn, specIn, uploads, { maxDefinitionBytes, maxMarkdownBytes = Infinity, existing } = {}) {
    if (!isPlainObject(specIn)) {
        throw new ValidationError("Field 'spec' is invalid.");
    }
    assertDocumentSize({ metadataIn, specIn }, LIMITS.documentNodes, LIMITS.documentDepth, LIMITS.documentText);
    const metadata = pruneEmpty(isPlainObject(metadataIn) ? metadataIn : {});
    const spec = pruneEmpty(specIn);
    const problems = new Problems();
    const warnings = [];
    const stored = isPlainObject(existing?.definitions) ? existing.definitions : {};
    const files = isPlainObject(uploads) ? uploads : {};

    validateMetadata(problems, metadata);
    problems.unknownKeys(spec, SPEC_KEYS, 'spec');
    validateListing(problems, spec);

    let types = [];
    if (!isPresent(spec.types)) {
        problems.required('spec.types');
    } else if (!Array.isArray(spec.types)) {
        problems.invalid('spec.types');
    } else {
        types = spec.types;
        if (types.some((type) => !USE_TYPES.includes(type))) {
            problems.add(`Field 'spec.types' must list one or more of ${USE_TYPES.join(', ')}.`);
        }
        if (new Set(types).size !== types.length) {
            problems.unique('spec.types');
        }
    }

    const entries = [];
    if (isPresent(spec.interfaces) && !Array.isArray(spec.interfaces)) {
        problems.invalid('spec.interfaces');
    } else if (Array.isArray(spec.interfaces)) {
        const seen = new Set();
        spec.interfaces.forEach((entry, index) => {
            const at = `spec.interfaces[${index}]`;
            if (!isPlainObject(entry)) {
                problems.invalid(at);
                return;
            }
            if (!isPresent(entry.type)) {
                problems.required(`${at}.type`);
                return;
            }
            if (!INTERFACE_TYPES.includes(entry.type)) {
                problems.add(`Field '${at}.type' must be one of ${INTERFACE_TYPES.join(', ')}.`);
                return;
            }
            if (seen.has(entry.type)) {
                problems.add(`Field '${at}.type' must be unique: an agent has at most one ${entry.type} interface.`);
                return;
            }
            seen.add(entry.type);
            entries.push({ entry, at });
        });
    }
    const interfaceOf = (type) => entries.find(({ entry }) => entry.type === type) || null;

    for (const name of Object.keys(files)) {
        if (name === 'definition') {
            problems.add("Field 'definition' is not allowed. Send the Agent Card as 'a2aDefinition', the OpenAPI as 'restDefinition', the AsyncAPI as 'eventDefinition' and the run-it-yourself Markdown as 'localDefinition'.");
        } else if (!UPLOAD_FIELDS.includes(name)) {
            problems.notAllowed(name);
        }
    }
    const definitions = [];
    const keep = [];
    const inForce = {};
    let card = null;
    for (const [kind, { field, docType }] of Object.entries(DEFINITION_FIELDS)) {
        const owned = kind === LOCAL ? types.includes(LOCAL) : Boolean(interfaceOf(kind));
        const upload = files[field];
        if (upload) {
            if (!owned) {
                problems.add(kind === LOCAL
                    ? `Field '${field}' was uploaded, but spec.types does not include LOCAL. Add LOCAL, or don't upload the file.`
                    : `Field '${field}' was uploaded, but spec.interfaces has no ${kind} interface. Add one, or don't upload the file.`);
                continue;
            }
            const parsed = kind === LOCAL
                ? parseLocalDefinition(problems, upload, field, maxDefinitionBytes, maxMarkdownBytes)
                : parseDefinition(problems, kind, upload, field, maxDefinitionBytes);
            if (parsed) {
                definitions.push({ docType, fileName: String(upload.fileName || ''), buffer: parsed.buffer,
                    parsed: parsed.parsed ?? null });
                inForce[kind] = true;
                if (kind === A2A) {
                    card = parsed.parsed;
                }
            } else {
                inForce[kind] = true;
            }
        } else if (owned && isPlainObject(stored[docType])) {
            keep.push(docType);
            inForce[kind] = true;
            if (kind === A2A) {
                card = isPlainObject(stored[docType].card) ? stored[docType].card : null;
            }
        }
    }
    if (interfaceOf(A2A) && !inForce[A2A]) {
        problems.add("Field 'a2aDefinition' is required with an A2A interface. Upload its Agent Card.");
    }
    if (interfaceOf(REST) && !inForce[REST]) {
        problems.add("Field 'restDefinition' is required with a REST interface. Upload its OpenAPI document.");
    }
    if (interfaceOf(EVENT_INTERFACE) && !inForce[EVENT_INTERFACE]) {
        problems.add("Field 'eventDefinition' is required with an EVENT interface. Upload its AsyncAPI document.");
    }
    if (types.includes(LOCAL) && !inForce[LOCAL]) {
        problems.add("Field 'localDefinition' is required when spec.types includes LOCAL. Upload a Markdown file that says how to run the agent.");
    }

    const interfaces = entries.map(({ entry, at }) => validateInterface(problems, entry, at));

    const callable = interfaces.filter((entry) => entry.type === A2A || entry.type === REST);
    if (types.includes(API) && callable.length === 0) {
        problems.add("Field 'spec.types' includes API, so an A2A or REST interface is required. Add one to spec.interfaces, or remove API.");
    }
    if (!types.includes(API) && callable.length > 0) {
        problems.add("Field 'spec.types' must include API when an A2A or REST interface is given. Add API to spec.types.");
    }
    const hasEventInterface = interfaces.some((entry) => entry.type === EVENT_INTERFACE);
    if (types.includes(EVENT) && !hasEventInterface) {
        problems.add("Field 'spec.types' includes EVENT, so an EVENT interface is required. Add one to spec.interfaces, or remove EVENT.");
    }
    if (!types.includes(EVENT) && hasEventInterface) {
        problems.add("Field 'spec.types' must include EVENT when an EVENT interface is given. Add EVENT to spec.types.");
    }

    checkStringList(problems, spec.subscriptionPlans, 'spec.subscriptionPlans');
    if (isPresent(spec.subscriptionPlans) && !types.includes(API)) {
        problems.add("Field 'spec.subscriptionPlans' is allowed only when spec.types includes API. Remove the plans, or add API and an interface.");
    }

    if (isPresent(spec.skills)) {
        if (interfaceOf(A2A)) {
            problems.notWithCard('spec.skills');
        } else {
            validateSkills(problems, spec.skills);
        }
    }

    // A name or version the spec leaves out comes from the card, under the same length limits.
    const fromCard = { displayName: ['name', LIMITS.displayName], version: ['version', LIMITS.version] };
    for (const [key, [cardKey, limit]] of Object.entries(fromCard)) {
        if (isPresent(spec[key])) {
            continue;
        }
        if (!(card && isNonEmptyString(card[cardKey]))) {
            problems.required(`spec.${key}`);
        } else if (card[cardKey].trim().length > limit) {
            problems.tooLong(`spec.${key}`);
        }
    }

    const a2a = interfaces.find((entry) => entry.type === A2A);
    if (card && a2a && !cardMatchesEndpoints(card, a2a.endpoints)) {
        warnings.push('The agent card has URLs outside the A2A interface endpoints.');
    }

    problems.throwIfAny();
    return {
        metadata,
        spec,
        types,
        interfaces,
        skills: spec.skills,
        definitions,
        keep,
        card,
        warnings,
    };
}

module.exports = {
    isPlainObject,
    shownName,
    isAllowedHttpUrl,
    toText,
    validateAgentArtifact,
    pruneEmpty,
    assertDocumentSize,
};
