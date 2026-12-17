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
 * Rules of the shared create/update code that agents add to: the /agents scopes in the
 * OpenAPI spec, the shared YAML mapper's handling of agentVisibility and lists, and
 * docsToRemove sent in flat agent JSON. Driven directly, with the DAOs replaced.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const jsYaml = require('js-yaml');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-agent-rules-'));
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
`);
process.argv.push('--config', cfgFile);

const constants = require('../utils/constants');
const apiDao = require('../dao/apiDao');
const agentIntake = require('./agentIntake');
const { parseApiMetadataFromYamlFile, updateAPIMetadata } = require('./apiMetadataService');

const yamlFile = (name, doc) => [name, Buffer.from(jsYaml.dump(doc))];

test('every /agents operation accepts only agent scopes', () => {
    const spec = jsYaml.load(fs.readFileSync(constants.OPENAPI_SPEC_PATH, 'utf8'));
    const agentPaths = Object.keys(spec.paths).filter((p) => p === '/agents' || p.startsWith('/agents/'));
    assert.ok(agentPaths.length >= 3);
    let operations = 0;
    for (const p of agentPaths) {
        for (const [method, operation] of Object.entries(spec.paths[p])) {
            if (!['get', 'post', 'put', 'delete', 'patch'].includes(method)) {
                continue;
            }
            const scopes = (operation.security || []).flatMap((entry) => Object.values(entry).flat());
            if (scopes.length === 0) {
                // Only a file read is public (security: []), as on /mcp-servers.
                assert.equal(method, 'get', `${method.toUpperCase()} ${p} declares no scopes`);
                assert.deepEqual(operation.security, []);
            }
            for (const scope of scopes) {
                assert.match(scope, /^dp:agent(_content)?:(create|read|update|delete|manage)$|^dp:agent_key:(create|read|update|revoke|manage)$/,
                    `${method.toUpperCase()} ${p} accepts ${scope}`);
            }
            operations += 1;
        }
    }
    assert.ok(operations >= 9);
});

test('an API document keeps refusing an agentVisibility that is blank', () => {
    const api = (agentVisibility) => yamlFile('api.yaml', { kind: 'RestApi', metadata: { name: 'a' },
        spec: { displayName: 'A', version: '1', agentVisibility } });
    assert.throws(() => parseApiMetadataFromYamlFile(...api('   ')), { name: 'ValidationError' });
    assert.throws(() => parseApiMetadataFromYamlFile(...api('secret')), { name: 'ValidationError' });
    assert.equal(parseApiMetadataFromYamlFile(...api('hidden')).agentVisibility, 'HIDDEN');
    assert.equal(parseApiMetadataFromYamlFile(...api(undefined)).agentVisibility, 'VISIBLE');
});

test('an agent document leaves an odd agentVisibility and odd list items to the agent validator', () => {
    const doc = {
        apiVersion: constants.AGENT_API_VERSION, kind: 'Agent', metadata: { name: 'a' },
        spec: {
            types: ['LOCAL'], agentVisibility: ['HIDDEN'],
            tags: ['ok', { toString: 0 }, [['nested']], 1], labels: [' default ', { a: 1 }],
            subscriptionPlans: ['Gold', ['x']],
        },
    };
    const mapped = parseApiMetadataFromYamlFile(...yamlFile('agent.yaml', doc));
    assert.equal(mapped.agentVisibility, 'VISIBLE');
    assert.deepEqual(mapped.tags, ['ok']);
    assert.deepEqual(mapped.labels, ['default']);
    assert.deepEqual(mapped.subscriptionPlans, [{ id: 'Gold' }]);
    // The raw lists still reach the validator, which refuses them.
    assert.deepEqual(mapped.agentSpec.tags, doc.spec.tags);
});

function call(handler, req) {
    return new Promise((resolve) => {
        const res = {
            statusCode: 200,
            status(code) { this.statusCode = code; return this; },
            json(payload) { resolve({ status: this.statusCode, body: payload }); return this; },
            send(payload) { resolve({ status: this.statusCode, body: payload }); return this; },
        };
        Promise.resolve(handler(req, res)).catch((error) => resolve({ status: 'THREW', body: error.message }));
    });
}

test('docsToRemove sent as text in flat agent JSON is refused, as it is in the form field', async (t) => {
    t.mock.method(apiDao, 'getIdByType', async () => 'agent-uuid');
    t.mock.method(apiDao, 'getByCondition', async () => [{ handle: 'a', type: constants.API_TYPE.AGENT }]);
    t.mock.method(agentIntake, 'loadExistingAgentState', async () => null);
    const update = (body) => call(updateAPIMetadata, {
        orgId: 'org-1', user: { sub: 'admin-1' }, query: {}, params: { apiId: 'a' }, files: {}, body,
        __forceApiType: constants.API_TYPE.AGENT,
    });
    const flat = { id: 'a', name: 'A', version: '1', agent: { types: ['LOCAL'] } };

    for (const body of [
        { metadata: JSON.stringify({ ...flat, docsToRemove: 'overview.md' }) },
        { metadata: JSON.stringify(flat), docsToRemove: 'overview.md' },
    ]) {
        const res = await update(body);
        assert.equal(res.status, 400);
        assert.match(JSON.stringify(res.body), /Field 'docsToRemove' must be a JSON list/);
    }
});
