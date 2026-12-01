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
 * ThunderID identity server — RFC 7591 Dynamic Client Registration, with
 * RFC 7592 read/update/delete of an already-registered client.
 *
 * Activated by `type = "thunderid"` in an [[api_portal.key_manager]] entry.
 */

const { register } = require('../core/registry');
const {
    KeyManager, prop, opt, toDcrBody, toKey,
} = require('../core/keyManager');
const { AGENT_KEYS, withAgentOperations } = require('./thunderidAgents');

class ThunderIdKeyManager extends KeyManager {
    constructor(cfg, authRequest) {
        super(cfg);
        this.type = 'thunderid';
        this.authRequest = authRequest;
        this.agentKeys = AGENT_KEYS;
    }

    /*
     * A deliberately short list: the members needed to register a working client,
     * and nothing else.
     *
     * RFC 7591 defines more — `scope`, `contacts`, `client_uri`, `logo_uri`,
     * `tos_uri`, `policy_uri` — and they were offered here until it became clear
     * they were form noise for this key manager rather than settings anyone set.
     * They are not gone from the portal: `custom.js` declares the full RFC 7591
     * set, which is the driver to reach for against a key manager that uses them.
     *
     * Nothing stops an API caller sending one anyway — `toDcrBody` passes the whole
     * properties bag through, so this list governs what the form offers, not what
     * the endpoint accepts.
     */
    metadata() {
        return this._metaEnvelope([
            prop('client_name', 'Application name', 'string',
                'Shown to end users on the consent screen.', true),
            // RFC 7591 §2 requires redirect_uris only for "clients using flows with
            // redirection". A client_credentials client never redirects, so demanding
            // one from it is wrong — hence the conditional rule rather than required.
            prop('redirect_uris', 'Callback URLs', 'string_list',
                'Where the key manager sends the user after login. Absolute URIs, no fragment. '
                + 'Needed only for the authorization code grant.', false, null,
                { property: 'grant_types', anyOf: ['authorization_code'] }),
            prop('grant_types', 'Grant types', 'multiselect',
                'OAuth2 grants this application may use.', true, [
                    opt('authorization_code', 'Authorization code'),
                    opt('refresh_token', 'Refresh token'),
                    opt('client_credentials', 'Client credentials'),
                ]),
            prop('response_types', 'Response types', 'multiselect',
                'Authorization endpoint response types. Must match the selected grants.', false, [
                    opt('code', 'code'),
                    opt('token', 'token'),
                    opt('id_token', 'id_token'),
                ]),
            prop('token_endpoint_auth_method', 'Client authentication method', 'select',
                'How the application authenticates at the token endpoint.', false, [
                    opt('client_secret_basic', 'Client secret (Basic header)'),
                    opt('client_secret_post', 'Client secret (POST body)'),
                    opt('none', 'Public client (no secret)'),
                ]),
        ]);
    }

    async createKey(properties) {
        const dcr = await this._call('POST', this.registrationEndpoint, toDcrBody(properties), [200, 201]);
        return toKey(this, properties, dcr || {});
    }

    async getKey(consumerKey, registration) {
        const dcr = await this._call(
            'GET', this._clientUrl(consumerKey, registration), null, [200], registration
        );
        return toKey(this, this._propertiesFromDcr(dcr || {}), dcr || {});
    }

    /**
     * Update, carrying the client's own id in the body.
     *
     * RFC 7592 §2.2 requires `client_id` in every update request, and ThunderID
     * refuses a PUT without it ("The request body must include a client_id that
     * matches the client being updated") even once the request is authenticated.
     * Set from the key being updated rather than taken from `properties`, so a
     * caller cannot move a client onto another id by putting one in the bag.
     */
    async updateKey(consumerKey, properties, registration) {
        const body = { ...toDcrBody(properties), client_id: consumerKey };
        const dcr = await this._call(
            'PUT', this._clientUrl(consumerKey, registration), body, [200], registration
        );
        return toKey(this, properties, dcr || {});
    }

    async deleteKey(consumerKey, registration) {
        await this._call(
            'DELETE', this._clientUrl(consumerKey, registration), null, [200, 202, 204], registration
        );
    }

    /**
     * The RFC 7592 client configuration endpoint.
     *
     * The registration response's own `registration_client_uri` is authoritative
     * when present — RFC 7592 §3 says to use it rather than construct one. The
     * `<registration_endpoint>/<client_id>` fallback covers a key manager that
     * omits it.
     */
    _clientUrl(consumerKey, registration) {
        if (registration && registration.clientUri) {
            return registration.clientUri;
        }
        return `${this.registrationEndpoint}/${encodeURIComponent(consumerKey)}`;
    }

    /**
     * A GET returns the client's current metadata; strip the response-only
     * members so what's left is the `properties` bag the API defines.
     */
    _propertiesFromDcr(dcr) {
        const {
            client_id: _clientId,
            client_secret: _clientSecret,
            client_id_issued_at: _issuedAt,
            client_secret_expires_at: _expiresAt,
            registration_client_uri: _clientUri,
            registration_access_token: _accessToken,
            ...properties
        } = dcr;
        // RFC 7591 carries scope as a space-delimited string; the API takes an
        // array, so convert back on the way out.
        if (typeof properties.scope === 'string') {
            properties.scope = properties.scope.split(/\s+/).filter(Boolean);
        }
        return properties;
    }
}

withAgentOperations(ThunderIdKeyManager);

register('thunderid', (cfg, authRequest) => new ThunderIdKeyManager(cfg, authRequest), 'ThunderID');

module.exports = { ThunderIdKeyManager };
