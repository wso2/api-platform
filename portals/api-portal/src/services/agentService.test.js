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

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-service-'));
// Importing the module opens the configured database, so point it at one in tmpDir and close it at the end.
test.after(async () => {
    await require('../db/driver').close();
    fs.rmSync(tmpDir, { recursive: true, force: true });
});
const cfgFile = path.join(tmpDir, 'config.toml');
fs.writeFileSync(cfgFile, `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(path.join(tmpDir, 'portal.db'))}
`);
process.argv.push('--config', cfgFile);

const { matchesAgentFilters } = require('./agentService');

const a2a = { agent: { types: ['API'], interfaces: [{ type: 'A2A' }] } };
const rest = { agent: { types: ['API', 'EVENT'], interfaces: [{ type: 'REST', protocol: 'MCP' }, { type: 'EVENT' }] } };
const local = { agent: { types: ['LOCAL'] } };

test('no filter matches every agent', () => {
    for (const api of [a2a, rest, local, {}]) {
        assert.equal(matchesAgentFilters(api), true);
    }
});

test('type matches an agent type or an interface type', () => {
    assert.equal(matchesAgentFilters(a2a, 'A2A'), true);
    assert.equal(matchesAgentFilters(a2a, 'API'), true);
    assert.equal(matchesAgentFilters(a2a, 'REST'), false);
    assert.equal(matchesAgentFilters(rest, 'EVENT'), true);
    assert.equal(matchesAgentFilters(local, 'LOCAL'), true);
    assert.equal(matchesAgentFilters(local, 'API'), false);
    assert.equal(matchesAgentFilters({}, 'API'), false);
});

test('protocol matches a REST interface protocol, ignoring case', () => {
    assert.equal(matchesAgentFilters(rest, undefined, 'mcp'), true);
    assert.equal(matchesAgentFilters(rest, 'REST', 'MCP'), true);
    assert.equal(matchesAgentFilters(rest, 'A2A', 'MCP'), false);
    assert.equal(matchesAgentFilters(rest, undefined, 'HTTP'), false);
    assert.equal(matchesAgentFilters(a2a, undefined, 'MCP'), false);
});
