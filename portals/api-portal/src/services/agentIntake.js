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

// Turns a kind: Agent document into an api_metadata row and its stored definition files.

const crypto = require('crypto');
const path = require('path');
const apiFileDao = require('../dao/apiFileDao');
const apiDao = require('../dao/apiDao');
const constants = require('../utils/constants');
const logger = require('../config/logger');
const { config } = require('../config/configLoader');
const { parseJsonColumn } = require('../db/rows');
const { ValidationError } = require('../utils/errors/customErrors');
const { validateAgentArtifact } = require('./agentArtifactValidation');

const { A2A, REST } = constants.AGENT_INTERFACE_TYPES;
const LIMITS = constants.AGENT_FIELD_LIMITS;
const DEFAULT_MAX_AGENT_DEFINITION_BYTES = 1048576;

const isPlainObject = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const cardString = (card, key) => (isPlainObject(card) && typeof card[key] === 'string' && card[key].trim()
    ? card[key].trim()
    : undefined);

function mapAgentJsonMetadata(parsed, mapDocument) {
    if (!isPlainObject(parsed) || parsed.kind !== constants.API_TYPE.AGENT) {
        throw new ValidationError("Field 'kind' must be 'Agent'.");
    }
    return mapDocument(parsed);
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
            throw new ValidationError(`Field '${field}' takes one file.`);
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
                entry.card = JSON.parse(Buffer.from(row.file_content).toString(constants.CHARSET_UTF8));
            } catch {
                logger.warn('Stored agent card could not be parsed', { apiId });
            }
        }
        definitions[row.type] = entry;
    }
    const [api] = await apiDao.get(orgId, apiId);
    const agent = parseJsonColumn(api?.metadata_search)?.agent;
    return { definitions, skillIds: isPlainObject(agent?.skillIds) ? agent.skillIds : {} };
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
    const ids = {};
    for (const skill of [...(Array.isArray(skills) ? skills : []), ...cardSkills]) {
        const id = isPlainObject(skill) && typeof skill.id === 'string' ? skill.id : null;
        if (id && !Object.hasOwn(ids, id)) {
            ids[id] = Object.hasOwn(existingIds || {}, id) ? existingIds[id] : crypto.randomUUID();
        }
    }
    return Object.keys(ids).length ? ids : undefined;
}

function prepareAgentArtifact(apiMetadata, uploads, existing) {
    const spec = apiMetadata.agentSpec;
    if (!spec) {
        throw new ValidationError("Field 'kind' must be 'Agent'.");
    }
    const result = validateAgentArtifact(apiMetadata.agentDocumentMetadata, spec, uploads, {
        maxDefinitionBytes: config.uploads?.maxAgentDefinitionBytes || DEFAULT_MAX_AGENT_DEFINITION_BYTES,
        existing: existing || undefined,
    });
    const doc = result.spec;
    const card = result.card;
    // On create, `labels: []` gets the default view; on update it removes every label, as for APIs.
    if (!existing && Array.isArray(apiMetadata.labels) && !apiMetadata.labels.length) {
        apiMetadata.labels = undefined;
    }
    if (!existing && typeof apiMetadata.referenceId === 'string' && !apiMetadata.referenceId.trim()) {
        apiMetadata.referenceId = undefined;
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
    const cardLimits = { name: LIMITS.displayName, version: LIMITS.version, description: LIMITS.description };
    for (const [field, limit] of Object.entries(cardLimits)) {
        if (listing[field] && listing[field].length > limit) {
            if (field === 'description') {
                listing.description = listing.description.slice(0, limit);
            } else {
                throw new ValidationError(`Field 'spec.${field === 'name' ? 'displayName' : field}' is too long.`);
            }
        }
    }
    let provider = doc.provider;
    if (!provider && cardString(card?.provider, 'organization')) {
        provider = { organization: cardString(card.provider, 'organization') };
        if (cardString(card.provider, 'url')) {
            provider.url = cardString(card.provider, 'url');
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
    if (!Array.isArray(doc.subscriptionPlans)) {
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
    collectAgentUploads,
    loadExistingAgentState,
    prepareAgentArtifact,
    storeAgentDefinitions,
    assignSkillIds,
};
