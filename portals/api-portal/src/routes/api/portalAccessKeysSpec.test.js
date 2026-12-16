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
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
'use strict';

/*
 * The portal access key routes (/portal-access-keys) as the
 * request validator sees them: the paths and methods exist in the OpenAPI spec, and a group
 * is created only with a name of 1 to 255 characters.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');
const express = require('express');
const OpenApiValidator = require('express-openapi-validator');

const { OPENAPI_SPEC_PATH: SPEC_PATH } = require('../../utils/constants');
const BASE = '/api-portal/api/v0.9';
const GROUPS = `${BASE}/portal-access-keys`;

let server;

// Same request-validation settings as apiPortalRouter, minus auth and handlers.
test.before(async () => {
    const app = express();
    app.use(express.json());
    app.use(OpenApiValidator.middleware({
        apiSpec: SPEC_PATH,
        validateRequests: { allowUnknownQueryParameters: false },
        validateResponses: false,
        validateSecurity: false,
    }));
    app.all(/.*/, (req, res) => res.json({}));
    app.use((err, req, res, next) => res.status(err.status || 500).json({ message: err.message }));
    await new Promise((resolve) => { server = app.listen(0, resolve); });
});

test.after(() => server.close());

function send(method, path, body) {
    return new Promise((resolve, reject) => {
        const data = body === undefined ? undefined : JSON.stringify(body);
        const req = http.request({
            port: server.address().port, method, path,
            headers: data ? { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(data) } : {},
        }, (res) => {
            res.resume();
            res.on('end', () => resolve(res.statusCode));
        });
        req.on('error', reject);
        if (data) req.write(data);
        req.end();
    });
}

test('every portal access key route is in the spec', async () => {
    assert.equal(await send('GET', GROUPS), 200);
    assert.equal(await send('GET', `${GROUPS}/g1`), 200);
    assert.equal(await send('DELETE', `${GROUPS}/g1`), 200);
    assert.equal(await send('POST', `${GROUPS}/g1/rotate`), 200);
    assert.equal(await send('DELETE', `${GROUPS}/g1/keys/k1`), 200);
});

test('a group is created with a name of 1 to 255 characters', async () => {
    assert.equal(await send('POST', GROUPS, { displayName: 'AI Control Plane' }), 200);
    assert.equal(await send('POST', GROUPS, { displayName: 'x'.repeat(255) }), 200);
});

test('a group without a usable name is refused before it reaches the handler', async () => {
    assert.equal(await send('POST', GROUPS, {}), 400);
    assert.equal(await send('POST', GROUPS, { displayName: '' }), 400);
    assert.equal(await send('POST', GROUPS, { displayName: 'x'.repeat(256) }), 400);
    assert.equal(await send('POST', GROUPS, { displayName: 42 }), 400);
});

test('an operation the spec does not list is not a route', async () => {
    assert.equal(await send('GET', `${BASE}/control-plane/connection`), 404);
    assert.equal(await send('GET', `${BASE}/control-plane-key-groups`), 404);
    assert.notEqual(await send('PUT', `${GROUPS}/g1`, { displayName: 'renamed' }), 200);
});
