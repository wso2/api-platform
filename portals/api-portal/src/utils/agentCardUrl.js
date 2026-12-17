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
'use strict';

/*
 * Where an A2A agent's card is. A card URL the publisher gives is used as is; without one, the card is at
 * the A2A well-known path under the agent's production address (A2A section 8.2), which is where the
 * gateway serves it.
 */
const { safeHref } = require('./safeHref');
const constants = require('./constants');

const { A2A } = constants.AGENT_INTERFACE_TYPES;
const WELL_KNOWN_CARD_PATH = '/.well-known/agent-card.json';

const isPlainObject = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);
const httpHref = (value) => {
    const href = safeHref(value);
    return /^https?:/i.test(href) ? href : '';
};

// The card URL an A2A interface gets when the publisher gives none, or null without a production address.
function defaultCardUrl(entry) {
    if (!isPlainObject(entry) || entry.type !== A2A) return null;
    const production = httpHref(entry.endpoints?.productionUrl);
    if (!production) return null;
    // The path only: a query or fragment belongs to the endpoint, not to the card.
    const { origin, pathname } = new URL(production);
    return `${origin}${pathname.replace(/\/+$/, '')}${WELL_KNOWN_CARD_PATH}`;
}

// The card URL of an A2A interface: the one given, else the default; null for other interfaces.
function cardLocation(entry) {
    if (!isPlainObject(entry) || entry.type !== A2A) return null;
    return httpHref(entry.cardUrl) || defaultCardUrl(entry);
}

// The interfaces as a response shows them: an A2A interface without a card URL shows the default one.
function withCardUrls(interfaces) {
    if (!Array.isArray(interfaces)) return interfaces;
    return interfaces.map((entry) => {
        const fallback = !isPlainObject(entry) || entry.cardUrl ? null : defaultCardUrl(entry);
        return fallback ? { ...entry, cardUrl: fallback } : entry;
    });
}

// The interfaces as stored: a card URL equal to the default one (from this production address, or the
// stored one when the stored interface had none) is dropped, so a response sent back stays automatic.
function withoutDefaultCardUrls(interfaces, storedInterfaces) {
    if (!Array.isArray(interfaces)) return interfaces;
    const stored = Array.isArray(storedInterfaces)
        ? storedInterfaces.find((entry) => isPlainObject(entry) && entry.type === A2A) : null;
    const storedDefault = stored && !stored.cardUrl ? defaultCardUrl(stored) : null;
    return interfaces.map((entry) => {
        if (!isPlainObject(entry) || entry.type !== A2A || typeof entry.cardUrl !== 'string') return entry;
        const sent = entry.cardUrl.trim();
        if (sent !== defaultCardUrl(entry) && sent !== storedDefault) return entry;
        const { cardUrl: _dropped, ...rest } = entry;
        return rest;
    });
}

module.exports = { WELL_KNOWN_CARD_PATH, defaultCardUrl, cardLocation, withCardUrls, withoutDefaultCardUrls };
