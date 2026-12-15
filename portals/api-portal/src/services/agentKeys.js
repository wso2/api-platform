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
const { agentKeysEnabled } = require('../config/agentKeysSwitch');

const SUBJECT = Object.freeze({ APPLICATION: 'APPLICATION', AGENT: 'AGENT' });

// A new agent key is linked on a key manager that records existing clients, as an application key is imported there.
const isLinkKeyManager = (km) => Boolean(km && km.keyCreation === 'provide');

// A stored agent key is linked when the portal holds no agent ID for it, whatever its key manager is now.
const isLinked = (agent) => Boolean(agent) && !agent.agentId;

// Whether these grants let the agent act for users, by the driver's own grant list.
function actsForUsersWith(km, grants) {
    const offered = (km && km.agentKeys && km.agentKeys.grantTypes) || [];
    return grants.some((g) => (offered.find((o) => o.value === g) || {}).forUsers === true);
}

// With agent keys off nothing is read from the agent key table: every key is an application key.
const findByKey = async (keyId) => (agentKeysEnabled() ? keyAgentMappingDao.getByKey(keyId) : null);

const findByKeys = async (keyIds) => (agentKeysEnabled() ? keyAgentMappingDao.getByKeys(keyIds) : new Map());

const findByClient = async (orgId, clientId) => (agentKeysEnabled()
    ? keyAgentMappingDao.listByClient(orgId, clientId) : []);

function markSubject(dto, agent) {
    dto.subjectType = agent ? SUBJECT.AGENT : SUBJECT.APPLICATION;
    if (!agent) return dto;
    if (agent.agentId) dto.agentId = agent.agentId;
    if (agent.actsForUsers) dto.actsForUsers = true;
    if (isLinked(agent)) dto.linked = true;
    return dto;
}

// When the identity server can't be asked: the name only, since its grants aren't known here.
function clientProperties(record) {
    return { client_name: record.name || '' };
}

// What the identity server holds for the agent. Not asked for a linked agent, which the portal
// doesn't manage, nor on a key manager that no longer makes agent keys.
async function readClient(km, agent, record) {
    if (isLinked(agent) || !km.agentKeysEnabled()) return { properties: clientProperties(record) };
    return km.getAgent(agent.agentId);
}

module.exports = {
    SUBJECT, isLinkKeyManager, isLinked, actsForUsersWith, findByKey, findByKeys, findByClient, markSubject,
    clientProperties, readClient,
};
