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
 * Whether AI agent keys are turned on ([api_portal.agent_keys] enabled). Off by default. While off the
 * portal never reads or writes the agent key column (key_managers.supports_agents) or table
 * (oauth2_consumer_key_agent_mappings), so it runs on a database that hasn't had their upgrade.
 *
 * Read when called, not when loaded, so a module that requires this one doesn't need the configuration
 * loaded first.
 */
function agentKeysEnabled() {
    const { config } = require('./configLoader');
    return Boolean(config && config.agentKeys && config.agentKeys.enabled === true);
}

const AGENT_KEYS_OFF_MESSAGE = 'AI agent keys are not enabled in this portal.';

module.exports = { agentKeysEnabled, AGENT_KEYS_OFF_MESSAGE };
