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
 * Unit tests for agentKeys.js: how a key is marked as an application's or an agent's.
 */

const test = require('node:test');
const assert = require('node:assert');

const path = require('node:path');

// The DAO opens the database on load; these pure functions never touch it.
const daoPath = path.join(__dirname, '..', 'dao', 'oauth2KeyAgentMappingDao.js');
require.cache[daoPath] = { id: daoPath, filename: daoPath, loaded: true, exports: {} };

const { markSubject, readClient, actsForUsersWith } = require('./agentKeys');

test('markSubject: application by default; an agent with its ID and on-behalf-of flag', () => {
    assert.deepEqual(markSubject({}, null), { subjectType: 'APPLICATION' });
    assert.deepEqual(markSubject({}, { agentId: 'a1', actsForUsers: false }), { subjectType: 'AGENT', agentId: 'a1' });
    assert.deepEqual(markSubject({}, { agentId: 'a1', actsForUsers: true }),
        { subjectType: 'AGENT', agentId: 'a1', actsForUsers: true });
});

test('markSubject: an agent key with no agent ID is linked, whatever its key manager is now', () => {
    assert.deepEqual(markSubject({}, { agentId: null }), { subjectType: 'AGENT', linked: true });
    assert.deepEqual(markSubject({}, { agentId: 'a1' }), { subjectType: 'AGENT', agentId: 'a1' });
});

test('actsForUsersWith: by the driver\'s own grant list', () => {
    const km = { agentKeys: { grantTypes: [{ value: 'client_credentials', forUsers: false },
        { value: 'authorization_code', forUsers: true }] } };
    assert.strictEqual(actsForUsersWith(km, ['client_credentials']), false);
    assert.strictEqual(actsForUsersWith(km, ['client_credentials', 'authorization_code', 'refresh_token']), true);
    assert.strictEqual(actsForUsersWith({}, ['authorization_code']), false);
});

test('readClient: asks the identity server only for an agent the portal can still manage', async () => {
    const record = { name: 'bot' };
    const fallback = { properties: { client_name: 'bot' } };
    const km = (extra) => ({
        keyCreation: 'register', agentKeysEnabled: () => true,
        getAgent: async (agentId) => ({ properties: { client_name: agentId } }), ...extra,
    });
    assert.deepEqual(await readClient(km(), { agentId: 'a1' }, record), { properties: { client_name: 'a1' } });
    assert.deepEqual(await readClient(km({ agentKeysEnabled: () => false }), { agentId: 'a1' }, record), fallback);
    assert.deepEqual(await readClient(km(), { agentId: null }, record), fallback);
});
