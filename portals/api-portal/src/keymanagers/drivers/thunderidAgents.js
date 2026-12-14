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
 * The `thunderid` driver's agent operations, through Thunder's agent API
 * (`agentRegistrationEndpoint`, e.g. https://<thunder>/agents); DCR only makes applications.
 */

const { KeyManagerCallError } = require('../core/keyManager');

// RFC 8693: how an agent swaps a user's token for one that acts on that user's behalf.
const TOKEN_EXCHANGE_GRANT = 'urn:ietf:params:oauth:grant-type:token-exchange';
// The agent type Thunder creates at startup; its schema requires a unique `name`.
const AGENT_TYPE = 'default';
// Grants that let an agent act for a user. Thunder refuses a `delegated` agent without
// one (AGT-1044) and forgets `delegated` unless a replace sends it again.
const USER_GRANTS = new Set([
    'authorization_code', TOKEN_EXCHANGE_GRANT, 'urn:openid:params:grant-type:ciba',
    'urn:ietf:params:oauth:grant-type:device_code', 'urn:ietf:params:oauth:grant-type:jwt-bearer',
]);
// Read-only fields of a GET, left out of the rotation PUT.
const AGENT_READ_ONLY_FIELDS = new Set([
    'id', 'ouHandle', 'display', 'clientId', 'status', 'lastLoginAt', 'lifespan', 'isReadOnly', 'isOwnedByOU',
]);
// Thunder's answer when a control plane deployed the agent: only it can change or delete it.
const MANAGED_AGENT_CODE = 'AGT-1063';
// CIBA, device code and jwt-bearer need extra Thunder setup, so they are not offered.
const AGENT_KEYS = Object.freeze({
    grantTypes: Object.freeze([
        Object.freeze({ value: 'client_credentials', label: 'Client credentials', forUsers: false }),
        Object.freeze({ value: 'authorization_code', label: 'Authorization code', forUsers: true }),
        Object.freeze({ value: TOKEN_EXCHANGE_GRANT, label: 'Token exchange', forUsers: true }),
    ]),
    rotate: true,
    update: true,
});

// As Thunder sets up delegated agents: authorization code brings refresh tokens (unless the
// administrator left them out), `code` responses and PKCE.
function grantConfig(grantTypes, redirectUris, refreshTokens) {
    const grants = ['client_credentials', ...grantTypes.filter((g) => g !== 'client_credentials')];
    const config = { grantTypes: grants };
    if (grants.includes('authorization_code')) {
        if (refreshTokens) config.grantTypes = [...grants, 'refresh_token'];
        config.redirectUris = redirectUris;
        config.responseTypes = ['code'];
        config.pkceRequired = true;
    }
    return config;
}

// Methods copied onto the driver by withAgentOperations; `this` is the ThunderID key manager.
class AgentOperations {
    _agentUrl(agentId) {
        const base = String(this.agentRegistrationEndpoint || '').replace(/\/+$/, '');
        return agentId ? `${base}/${encodeURIComponent(agentId)}` : base;
    }

    async createAgent({ name, description, grantTypes = [], redirectUris = [], refreshTokens = true }) {
        const oauth = { tokenEndpointAuthMethod: 'client_secret_basic', ...grantConfig(grantTypes, redirectUris, refreshTokens) };
        const grants = oauth.grantTypes;
        const body = {
            type: AGENT_TYPE,
            attributes: { name },
            inboundAuthConfig: [{ type: 'oauth2', config: oauth }],
        };
        if (grants.some((grant) => USER_GRANTS.has(grant))) body.delegated = true;
        if (description) body.description = description;
        const created = await this._call('POST', this._agentUrl(), body, [200, 201]);
        const config = created && Array.isArray(created.inboundAuthConfig) && created.inboundAuthConfig[0]
            ? created.inboundAuthConfig[0].config || {}
            : {};
        if (!created || !created.id || !config.clientId || !config.clientSecret) {
            if (created && created.id) {
                await this.deleteAgent(created.id).catch((cleanupError) => {
                    throw new KeyManagerCallError('upstream_error',
                        `thunderid: agent ${created.id} was created without client credentials and could not `
                        + `be deleted (${cleanupError.message}); delete it in ThunderID by hand`, null);
                });
            }
            throw new KeyManagerCallError('upstream_error', 'thunderid: agent created without client credentials', null);
        }
        // The grants as registered, refresh_token included when authorization code brings one.
        return { agentId: created.id, consumerKey: config.clientId, consumerSecret: config.clientSecret, grantTypes: grants };
    }

    async getAgent(agentId) {
        const current = await this._managedCall('GET', this._agentUrl(agentId), null, [200]);
        const auth = (current && Array.isArray(current.inboundAuthConfig) ? current.inboundAuthConfig : [])
            .find((entry) => entry && entry.type === 'oauth2');
        return {
            clientId: (auth && auth.config && auth.config.clientId) || '',
            properties: this._agentProperties(current),
        };
    }

    _agentProperties(agent) {
        const auth = (agent && Array.isArray(agent.inboundAuthConfig) ? agent.inboundAuthConfig : [])
            .find((entry) => entry && entry.type === 'oauth2');
        const config = (auth && auth.config) || {};
        const properties = {
            client_name: (agent && agent.attributes && agent.attributes.name) || '',
            grant_types: Array.isArray(config.grantTypes) ? config.grantTypes : [],
        };
        if (Array.isArray(config.redirectUris) && config.redirectUris.length) {
            properties.redirect_uris = config.redirectUris;
        }
        return properties;
    }

    // PUT replaces the whole agent, so read it and send it back with only the OAuth client changed.
    // A replace without `clientSecret` keeps the agent's secret.
    async _replaceAgentClient(agentId, change) {
        const url = this._agentUrl(agentId);
        const current = await this._managedCall('GET', url, null, [200]);
        const auth = (current && Array.isArray(current.inboundAuthConfig) ? current.inboundAuthConfig : [])
            .find((entry) => entry && entry.type === 'oauth2');
        if (!auth || !auth.config || !auth.config.clientId) {
            throw new KeyManagerCallError('upstream_error', 'thunderid: agent has no OAuth client', null);
        }
        const config = change({ ...auth.config });
        const body = {};
        for (const [field, value] of Object.entries(current)) {
            if (!AGENT_READ_ONLY_FIELDS.has(field)) body[field] = value;
        }
        body.inboundAuthConfig = current.inboundAuthConfig.map((entry) => (entry === auth ? { ...entry, config } : entry));
        // `delegated` is write-only, so the replace must send it again.
        delete body.delegated;
        const grants = Array.isArray(config.grantTypes) ? config.grantTypes : [];
        if (grants.some((grant) => USER_GRANTS.has(grant))) body.delegated = true;
        await this._managedCall('PUT', url, body, [200]);
        return this._agentProperties({ ...current, inboundAuthConfig: [{ type: 'oauth2', config }] });
    }

    // ThunderID makes the new secret and returns it this once; tokens the old one issued are revoked.
    async rotateAgentSecret(agentId) {
        const regenerated = await this._managedCall('POST', `${this._agentUrl(agentId)}/client-secret/regenerate`,
            null, [200]);
        if (!regenerated || typeof regenerated.clientSecret !== 'string' || !regenerated.clientSecret) {
            throw new KeyManagerCallError('upstream_error', 'thunderid: no new secret in the regenerate response', null);
        }
        // The secret is already in force and can't be read again, so a failed read-back must not lose it.
        const properties = await this.getAgent(agentId).then((agent) => agent.properties, () => undefined);
        return {
            consumerSecret: regenerated.clientSecret, properties,
            revocationIncomplete: regenerated.revocationIncomplete === true,
        };
    }

    async updateAgent(agentId, { grantTypes = [], redirectUris = [], refreshTokens = true }) {
        const properties = await this._replaceAgentClient(agentId, (config) => {
            const next = { ...config };
            delete next.clientSecret;
            delete next.redirectUris;
            delete next.responseTypes;
            delete next.pkceRequired;
            return { ...next, ...grantConfig(grantTypes, redirectUris, refreshTokens) };
        });
        return { properties };
    }

    async deleteAgent(agentId) {
        await this._managedCall('DELETE', this._agentUrl(agentId), null, [200, 202, 204]);
    }

    async _managedCall(method, url, body, okStatuses) {
        try {
            return await this._call(method, url, body, okStatuses);
        } catch (err) {
            if (err instanceof KeyManagerCallError && err.upstreamStatus === 403
                && String(err.detail || '').includes(MANAGED_AGENT_CODE)) {
                throw new KeyManagerCallError('managed_elsewhere', err.detail, err.upstreamStatus);
            }
            throw err;
        }
    }
}

function withAgentOperations(DriverClass) {
    for (const name of Object.getOwnPropertyNames(AgentOperations.prototype)) {
        if (name === 'constructor') continue;
        Object.defineProperty(DriverClass.prototype, name,
            Object.getOwnPropertyDescriptor(AgentOperations.prototype, name));
    }
    return DriverClass;
}

module.exports = { AGENT_KEYS, withAgentOperations };
