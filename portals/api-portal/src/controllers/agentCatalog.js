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
 * ARD (Agentic Resource Discovery, https://agenticresourcediscovery.org/spec/) entries for agents.
 * An A2A agent's entry points at its Agent Card; any other agent's at its Markdown view, since ARD
 * accepts any media type (section 3.3) and has none for REST or self-hosted agents.
 */

const constants = require('../utils/constants');
const { cardLocation } = require('../utils/agentCardUrl');

const { A2A } = constants.AGENT_INTERFACE_TYPES;
const A2A_CARD_TYPE = 'application/a2a-agent-card+json';
const MARKDOWN_TYPE = 'text/markdown';
// The manifest is an AI Catalog document (ARD section 5.1), whose schema accepts only "1.0".
const SPEC_VERSION = '1.0';
// Section 4.2: representativeQueries "SHOULD contain 2-5 examples".
const MIN_QUERIES = 2;
const MAX_QUERIES = 5;

const isPlainObject = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const asArray = (value) => (Array.isArray(value) ? value : []);
const asString = (value) => (typeof value === 'string' && value.trim() ? value.trim() : undefined);

function parseCard(definition) {
    if (!definition?.content) return null;
    try {
        const text = Buffer.isBuffer(definition.content)
            ? definition.content.toString(constants.CHARSET_UTF8) : String(definition.content);
        const parsed = JSON.parse(text);
        return isPlainObject(parsed) ? parsed : null;
    } catch {
        return null;
    }
}

// The name part of the identifier: the agent's name without its version, so every version of an
// agent shares one identifier (section 4.6). Appendix C allows unreserved characters and '/'.
function nameSlug(name) {
    return String(name || '').toLowerCase().normalize('NFKD').replace(/[^a-z0-9._-]+/g, '-')
        .replace(/^[-.]+|[-.]+$/g, '');
}

// urn:air:<publisher>:<name>:<kind> (Appendix C): the organization goes in the name, before a '/'.
function ardIdentifier(publisher, orgHandle, name) {
    return `urn:air:${publisher}:${orgHandle}/${name}:agent`;
}

/**
 * @param {object} metadata    the agent's metadata, with `.agent` from metadata_search
 * @param {object} options
 * @param {string} options.identifier  from ardIdentifier
 * @param {string} options.markdownUrl absolute URL of the agent's Markdown view
 * @param {object} [options.storedCard] the uploaded Agent Card definition, if any
 */
function ardEntry(metadata, { identifier, markdownUrl, storedCard }) {
    const agent = isPlainObject(metadata?.agent) ? metadata.agent : {};
    const a2a = asArray(agent.interfaces).find((entry) => isPlainObject(entry) && entry.type === A2A);
    const cardUrl = a2a ? cardLocation(a2a) : null;
    const card = a2a ? parseCard(storedCard) : null;

    const skills = asArray(card?.skills).length ? card.skills : asArray(agent.skills);
    const examples = [...new Set(skills.filter(isPlainObject).flatMap((skill) => asArray(skill.examples))
        .map(asString).filter(Boolean))].slice(0, MAX_QUERIES);
    const capabilities = [...new Set(skills.filter(isPlainObject).map((skill) => asString(skill.id)).filter(Boolean))];
    const entry = {
        identifier,
        displayName: asString(metadata?.name),
        type: cardUrl ? A2A_CARD_TYPE : MARKDOWN_TYPE,
        url: cardUrl || markdownUrl,
        description: asString(metadata?.description),
        // Section 4.6: the version must be the one the artifact itself declares.
        version: (cardUrl && asString(card?.version)) || asString(metadata?.version),
        tags: asArray(metadata?.tags).length ? metadata.tags : undefined,
        capabilities: capabilities.length ? capabilities : undefined,
        representativeQueries: examples.length >= MIN_QUERIES ? examples : undefined,
        updatedAt: asString(metadata?.updatedAt),
    };
    return Object.fromEntries(Object.entries(entry).filter(([, value]) => value !== undefined));
}

module.exports = {
    SPEC_VERSION,
    A2A_CARD_TYPE,
    MARKDOWN_TYPE,
    nameSlug,
    ardIdentifier,
    ardEntry,
};
