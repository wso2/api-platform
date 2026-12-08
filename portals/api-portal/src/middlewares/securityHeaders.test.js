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

const test = require('node:test');
const assert = require('node:assert');
const { securityHeaders, HSTS_VALUE } = require('./securityHeaders');

function run(req) {
    const headers = {};
    const res = { setHeader: (name, value) => { headers[name.toLowerCase()] = value; } };
    let calledNext = false;
    securityHeaders(req, res, () => { calledNext = true; });
    return { headers, calledNext };
}

test('sets the standard headers and calls next', () => {
    const { headers, calledNext } = run({ secure: true });
    assert.strictEqual(calledNext, true);
    assert.strictEqual(headers['x-content-type-options'], 'nosniff');
    assert.strictEqual(headers['referrer-policy'], 'strict-origin-when-cross-origin');
    assert.strictEqual(headers['x-frame-options'], 'SAMEORIGIN');
    assert.strictEqual(headers['strict-transport-security'], HSTS_VALUE);
});

test('sends HSTS only on HTTPS requests', () => {
    const { headers, calledNext } = run({ secure: false });
    assert.strictEqual(calledNext, true);
    assert.strictEqual(headers['strict-transport-security'], undefined);
    assert.strictEqual(headers['x-content-type-options'], 'nosniff');
});
