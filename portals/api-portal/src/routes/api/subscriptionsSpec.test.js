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

// The REST API's request validation of a subscription's name: the service reads `name`, so the
// OpenAPI document must let it through on create and update.

const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');
const express = require('express');
const OpenApiValidator = require('express-openapi-validator');

const { OPENAPI_SPEC_PATH: SPEC_PATH } = require('../../utils/constants');
const SUBS_PATH = '/api-portal/api/v0.9/subscriptions';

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
    app.post(SUBS_PATH, (req, res) => res.status(201).json({}));
    app.put(`${SUBS_PATH}/:subId`, (req, res) => res.json({}));
    app.use((err, req, res, next) => res.status(err.status || 500).json({}));
    await new Promise((resolve) => { server = app.listen(0, resolve); });
});

test.after(() => server.close());

function send(method, path, body) {
    return new Promise((resolve, reject) => {
        const data = JSON.stringify(body);
        const req = http.request({
            port: server.address().port, path, method,
            headers: { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(data) },
        }, (res) => {
            res.resume();
            res.on('end', () => resolve(res.statusCode));
        });
        req.on('error', reject);
        req.end(data);
    });
}

const create = (body) => send('POST', SUBS_PATH, body);
const update = (body) => send('PUT', `${SUBS_PATH}/sub-1`, body);
const base = { artifactId: 'weather-api-v1', subscriptionPlanId: 'Gold' };

test('creating a subscription accepts a name, no name, or a null name', async () => {
    assert.equal(await create(base), 201);
    assert.equal(await create({ ...base, name: 'Mobile app' }), 201);
    assert.equal(await create({ ...base, name: null }), 201);
    assert.equal(await create({ ...base, name: 'x'.repeat(255) }), 201);
});

test('creating a subscription refuses an empty, too long or non-string name', async () => {
    for (const name of ['', 'x'.repeat(256), 42, ['a']]) {
        assert.equal(await create({ ...base, name }), 400, JSON.stringify(name));
    }
});

test('creating a subscription still refuses unknown fields', async () => {
    assert.equal(await create({ ...base, displayName: 'Mobile app' }), 400);
});

test('updating a subscription accepts a status, a name, both, or a null name', async () => {
    for (const body of [{ status: 'INACTIVE' }, { name: 'Mobile app' }, { status: 'ACTIVE', name: 'Mobile app' }, { name: null }]) {
        assert.equal(await update(body), 200, JSON.stringify(body));
    }
});

test('updating a subscription refuses an empty body, a bad name or an unknown field', async () => {
    for (const body of [{}, { name: '' }, { name: 'x'.repeat(256) }, { status: 'REVOKED' }, { plan: 'Gold' }]) {
        assert.equal(await update(body), 400, JSON.stringify(body));
    }
});
