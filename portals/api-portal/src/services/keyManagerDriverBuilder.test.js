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
 * The driver cache key: an edited key manager must never be served its earlier driver.
 */

const test = require('node:test');
const assert = require('node:assert');

function stub(request, exports) {
    const filename = require.resolve(request);
    require.cache[filename] = { id: filename, filename, loaded: true, exports };
}

// Loading the module needs neither a database nor a configuration file here.
stub('../config/configLoader', { config: {} });
stub('../config/logger', { error() {}, warn() {}, info() {} });
stub('../dao/keyManagerConfigurationDao', {});

const { cacheKey } = require('./keyManagerDriverBuilder');

const RECORD = { keyManagerUuid: 'km-1' };

test('two edits in the same second get different keys when the database returns a Date', () => {
    const first = cacheKey('org', RECORD, new Date('2026-12-14T10:00:00.100Z'));
    const second = cacheKey('org', RECORD, new Date('2026-12-14T10:00:00.200Z'));
    assert.notStrictEqual(first, second);
    assert.strictEqual(first, cacheKey('org', RECORD, new Date('2026-12-14T10:00:00.100Z')));
});

test('a text timestamp, as SQLite returns it, is used as it is', () => {
    assert.strictEqual(cacheKey('org', RECORD, '2026-12-14T10:00:00.100Z'), 'org:km-1:2026-12-14T10:00:00.100Z');
    assert.strictEqual(cacheKey('org', RECORD, undefined), 'org:km-1:');
});
