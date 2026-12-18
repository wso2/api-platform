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
const { setAssetHeaders } = require('./assetHeaders');

function fakeRes() {
    const headers = {};
    return {
        headers,
        set(name, value) { headers[name.toLowerCase()] = value; return this; },
        attachment(name) { headers['content-disposition'] = `attachment; filename="${name}"`; return this; },
    };
}

test('a theme SVG is sent as a download that cannot run script', () => {
    const res = fakeRes();
    setAssetHeaders(res, 'image/svg+xml', 'logo.svg');
    assert.strictEqual(res.headers['content-type'], 'image/svg+xml');
    assert.strictEqual(res.headers['x-content-type-options'], 'nosniff');
    assert.match(res.headers['content-security-policy'], /default-src 'none'/);
    assert.match(res.headers['content-security-policy'], /sandbox/);
    assert.doesNotMatch(res.headers['content-security-policy'], /script-src/);
    assert.strictEqual(res.headers['content-disposition'], 'attachment; filename="logo.svg"');
});

test('a theme SVG with a path in its name downloads under its base name', () => {
    const res = fakeRes();
    setAssetHeaders(res, 'image/svg+xml', 'images/../logo.svg');
    assert.strictEqual(res.headers['content-disposition'], 'attachment; filename="logo.svg"');
});

test('other theme assets keep their type and are not downloads', () => {
    for (const type of ['image/png', 'text/css']) {
        const res = fakeRes();
        setAssetHeaders(res, type, 'x');
        assert.strictEqual(res.headers['content-type'], type);
        assert.strictEqual(res.headers['x-content-type-options'], 'nosniff');
        assert.strictEqual(res.headers['content-security-policy'], undefined);
        assert.strictEqual(res.headers['content-disposition'], undefined);
    }
});
