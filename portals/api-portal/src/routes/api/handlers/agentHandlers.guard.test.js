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

// With agents not in enabled_types, every agent handler answers 404 without reaching the service.

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-handlers-guard-'));
test.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));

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

[api_portal.artifacts]
enabled_types = ["apis", "mcp-servers"]
`);
process.argv.push('--config', cfgFile);

const serviceCalls = [];
const servicePath = path.resolve(__dirname, '../../../services/agentService.js');
require.cache[servicePath] = {
    id: servicePath,
    filename: servicePath,
    loaded: true,
    exports: new Proxy({}, {
        get: (target, name) => (req, res) => {
            serviceCalls.push(name);
            res.status(200).json({});
        },
    }),
};

// The key handlers delegate to the shared API key controller; record any call that gets through.
const keyControllerPath = path.resolve(__dirname, '../../../controllers/apiKeyController.js');
require.cache[keyControllerPath] = {
    id: keyControllerPath,
    filename: keyControllerPath,
    loaded: true,
    exports: new Proxy({}, {
        get: (target, name) => (req, res) => {
            serviceCalls.push(name);
            res.status(200).json({});
        },
    }),
};

const handlerModules = {
    agentsHandler: require('./agentsHandler'),
    agentContentHandler: require('./agentContentHandler'),
    agentKeysHandler: require('./agentKeysHandler'),
};

function call(handler, method) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            headersSent: false,
            status(code) { this.statusCode = code; return this; },
            json(body) { this.headersSent = true; resolve({ status: this.statusCode, body }); return this; },
            send(body) { this.headersSent = true; resolve({ status: this.statusCode, body }); return this; },
        };
        handler({ method, headers: {}, params: {}, body: {} }, res, (err) => resolve({ next: true, err }));
    });
}

for (const [moduleName, handlers] of Object.entries(handlerModules)) {
    test(`${moduleName}: every handler answers 404 while agents are off`, async () => {
        const names = Object.keys(handlers);
        assert.ok(names.length > 0);
        for (const name of names) {
            for (const method of ['GET', 'POST', 'PUT', 'DELETE']) {
                const result = await call(handlers[name], method);
                assert.equal(result.status, 404, `${name} ${method}`);
                assert.equal(result.body.code, 'RESOURCE_NOT_FOUND', `${name} ${method}`);
            }
        }
        assert.deepEqual(serviceCalls, []);
    });
}

test('agentKeysHandler: the agent key operations match the MCP server ones', () => {
    const mcpOps = Object.keys(require('./mcpServerKeysHandler')).map((name) => name.replace('McpServer', 'Agent')).sort();
    assert.deepEqual(Object.keys(handlerModules.agentKeysHandler).sort(), mcpOps);
});
