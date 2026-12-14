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

// An agent key is an OAuth2 key with an oauth2_consumer_key_agent_mappings row.
// Kept free of oauth2KeyService so that service can require it.

const keyAgentMappingDao = require('../dao/oauth2KeyAgentMappingDao');

const SUBJECT = Object.freeze({ APPLICATION: 'APPLICATION', AGENT: 'AGENT' });

// Linked vs created is the key manager's to say, as imported vs registered is for app keys.
const isLinkKeyManager = (km) => Boolean(km && km.keyCreation === 'provide');

async function linkKeyManagerIds(orgId, keyManagerIds) {
    // Lazy: the unit test loads this module without the registry's configuration.
    const kmRegistry = require('./keyManagerRegistry');
    const result = new Set();
    for (const id of new Set(keyManagerIds)) {
        const km = await kmRegistry.resolveDriver(orgId, id, { allowDisabled: true }).catch(() => null);
        if (isLinkKeyManager(km)) result.add(id);
    }
    return result;
}

const findByKey = (keyId) => keyAgentMappingDao.getByKey(keyId);

const findByKeys = (keyIds) => keyAgentMappingDao.getByKeys(keyIds);

const findByClient = (orgId, clientId) => keyAgentMappingDao.listByClient(orgId, clientId);

function markSubject(dto, agent, km) {
    dto.subjectType = agent ? SUBJECT.AGENT : SUBJECT.APPLICATION;
    if (!agent) return dto;
    if (agent.agentId) dto.agentId = agent.agentId;
    if (agent.actsForUsers) dto.actsForUsers = true;
    if (isLinkKeyManager(km)) dto.linked = true;
    return dto;
}

// Fallback when the identity server can't be asked.
function clientProperties(record) {
    return { client_name: record.name || '', grant_types: ['client_credentials'] };
}

// What the identity server holds for the agent. Not asked for a linked agent, which the portal
// doesn't manage, nor on a key manager that no longer makes agent keys.
async function readClient(km, agent, record) {
    if (isLinkKeyManager(km) || !km.agentKeysEnabled()) return { properties: clientProperties(record) };
    return km.getAgent(agent.agentId);
}

module.exports = {
    SUBJECT, isLinkKeyManager, linkKeyManagerIds, findByKey, findByKeys, findByClient, markSubject, clientProperties, readClient,
};
