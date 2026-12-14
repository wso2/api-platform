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
 * Key manager settings, checked the same way for the REST `provisioning` block and a
 * config file's [api_portal.key_manager.settings] table. No logger or configLoader:
 * this runs during configLoader's bootstrap.
 */

const { getDriver, declaresAgentKeys, registeredTypeOptions } = require('./registry');

const SETTINGS_KEYS = Object.freeze(['supportedGrantTypes', 'agentRegistrationEndpoint', 'supportsAgents']);

const MAX_ENDPOINT_LENGTH = 255;

// [] when the driver declares no grant_types: no restriction is expressible.
function declaredGrantTypes(type) {
    try {
        const create = getDriver(type);
        if (!create) return [];
        const instance = create({});
        const meta = typeof instance.metadata === 'function' ? instance.metadata() : null;
        const grantProp = ((meta && meta.properties) || []).find((p) => p.name === 'grant_types');
        if (!grantProp || !Array.isArray(grantProp.options)) return [];
        return grantProp.options.map((o) => o.value).filter(Boolean);
    } catch (_error) {
        // Left unvalidated rather than blocking the key manager.
        return [];
    }
}

// Grants only an agent key can hold (token exchange), which an administrator may also name.
function agentOnlyGrantTypes(type) {
    try {
        const instance = getDriver(type)({});
        const offered = (instance.agentKeys && instance.agentKeys.grantTypes) || [];
        const declared = declaredGrantTypes(type);
        return offered.map((g) => g.value).filter((value) => !declared.includes(value));
    } catch (_error) {
        return [];
    }
}

// A type whose clients are created in the identity server links existing agents: no endpoint.
function recordsExistingClients(type) {
    const option = registeredTypeOptions().find((o) => o.value === type);
    return Boolean(option && option.keyCreation === 'provide');
}

// For a key manager that registers clients: the agent endpoint goes with the switch, both ways.
function checkAgentSupport(type, supportsAgents, agentRegistrationEndpoint, name = (key) => key) {
    if (recordsExistingClients(type)) {
        return agentRegistrationEndpoint
            ? `${name('agentRegistrationEndpoint')} is not available for this key manager type: it links existing agents.`
            : null;
    }
    if (supportsAgents && !declaresAgentKeys(type)) {
        return `${name('supportsAgents')} is not available for this key manager type: it can't make agent keys.`;
    }
    if (supportsAgents && !agentRegistrationEndpoint) {
        return `${name('agentRegistrationEndpoint')} is required when ${name('supportsAgents')} is on: `
            + 'it is where agents are registered.';
    }
    if (!supportsAgents && agentRegistrationEndpoint) {
        return `${name('agentRegistrationEndpoint')} is used only when ${name('supportsAgents')} is on. `
            + 'Turn it on, or remove the endpoint.';
    }
    return null;
}

/**
 * @param {object} [opts]
 * @param {boolean} [opts.closed]  reject unknown keys (config file only)
 * @param {boolean} [opts.agentSupport]  read and check `supportsAgents` from the bag (config file
 *        only; REST sends it top-level)
 * @returns {{settings: object} | {error: string}}
 */
function validateSettings(type, raw, { closed = false, name = (key) => key, agentSupport = false } = {}) {
    const bag = raw && typeof raw === 'object' && !Array.isArray(raw) ? raw : {};
    if (closed) {
        const unknown = Object.keys(bag).filter((k) => !SETTINGS_KEYS.includes(k));
        if (unknown.length) {
            return { error: `unknown setting(s) ${unknown.map(name).join(', ')}; allowed: ${SETTINGS_KEYS.map(name).join(', ')}` };
        }
    }

    let agentRegistrationEndpoint = '';
    const agentEndpoint = bag.agentRegistrationEndpoint;
    if (agentEndpoint !== undefined && agentEndpoint !== null && agentEndpoint !== '') {
        if (typeof agentEndpoint !== 'string') {
            return { error: `${name('agentRegistrationEndpoint')} must be a URL.` };
        }
        agentRegistrationEndpoint = agentEndpoint.trim();
        if (agentRegistrationEndpoint && !declaresAgentKeys(type)) {
            return { error: `${name('agentRegistrationEndpoint')} is not available for this key manager type: it can't make agent keys.` };
        }
        if (agentRegistrationEndpoint.length > MAX_ENDPOINT_LENGTH) {
            return { error: `${name('agentRegistrationEndpoint')} is longer than ${MAX_ENDPOINT_LENGTH} characters.` };
        }
    }

    // A grant the driver never offers would leave an empty dropdown.
    let supportedGrantTypes = [];
    const grants = bag.supportedGrantTypes;
    if (grants !== undefined && grants !== null) {
        if (!Array.isArray(grants)) {
            return { error: `${name('supportedGrantTypes')} must be an array of grant type names.` };
        }
        supportedGrantTypes = grants.filter((g) => typeof g === 'string' && g.trim()).map((g) => g.trim());
        const declared = declaredGrantTypes(type);
        if (declared.length) {
            const permitted = agentRegistrationEndpoint ? [...declared, ...agentOnlyGrantTypes(type)] : declared;
            const unknown = supportedGrantTypes.filter((g) => !permitted.includes(g));
            if (unknown.length) {
                return {
                    error: `${name('supportedGrantTypes')} contains grant type(s) this key manager `
                        + `does not offer: ${unknown.join(', ')}. It offers: ${permitted.join(', ')}.`,
                };
            }
            // Application keys are narrowed by the same list, so it can't leave them without a grant.
            if (supportedGrantTypes.length && !supportedGrantTypes.some((g) => declared.includes(g))) {
                return {
                    error: `${name('supportedGrantTypes')} must include at least one grant type application keys `
                        + `can use: ${declared.join(', ')}.`,
                };
            }
        }
    }

    let supportsAgents = false;
    if (agentSupport) {
        const flag = bag.supportsAgents;
        if (flag !== undefined && flag !== null) {
            if (typeof flag !== 'boolean') return { error: `${name('supportsAgents')} must be true or false.` };
            supportsAgents = flag;
        }
        const problem = checkAgentSupport(type, supportsAgents, agentRegistrationEndpoint, name);
        if (problem) return { error: problem };
    }

    return { settings: { supportedGrantTypes, agentRegistrationEndpoint, supportsAgents } };
}

module.exports = { SETTINGS_KEYS, declaredGrantTypes, agentOnlyGrantTypes, validateSettings, checkAgentSupport };
