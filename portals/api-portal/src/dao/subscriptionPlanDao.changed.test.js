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

// changedBeyondDescription: what an update changes besides the description.
const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const PATHS = {
    driver: path.resolve(__dirname, '../db/driver.js'),
    orgContext: path.resolve(__dirname, '../utils/orgContext.js'),
    logger: path.resolve(__dirname, '../config/logger.js'),
    dao: path.resolve(__dirname, './subscriptionPlanDao.js'),
};

function loadDao() {
    const stubs = {
        driver: { execute: async () => ({}), queryOne: async () => null, query: async () => [], getDialect: () => 'sqlite', binaryParam: (v) => v },
        orgContext: { getPortalId: () => 'portal-a' },
        logger: { warn() {}, info() {}, error() {}, debug() {} },
    };
    for (const [k, exports] of Object.entries(stubs)) {
        require.cache[PATHS[k]] = { id: PATHS[k], filename: PATHS[k], loaded: true, exports };
    }
    delete require.cache[PATHS.dao];
    try {
        return require(PATHS.dao);
    } finally {
        for (const p of Object.values(PATHS)) delete require.cache[p];
    }
}

const current = (conditions) => ({ display_name: 'Gold', ref_id: null, conditions });
const custom = (params) => [{ id: 'quota', type: 'custom', params }];

test('a change under a __proto__ key of a custom condition is a change', () => {
    const { changedBeyondDescription } = loadDao();
    const saved = custom(JSON.parse('{"__proto__":{"quota":1}}'));
    const update = { displayName: 'Gold', conditions: custom(JSON.parse('{"__proto__":{"quota":2}}')) };
    assert.deepEqual(changedBeyondDescription(current(saved), update), ['conditions']);
    const same = { displayName: 'Gold', conditions: custom(JSON.parse('{"__proto__":{"quota":1}}')) };
    assert.deepEqual(changedBeyondDescription(current(saved), same), []);
});

test('conditions saved before the ten-window rule can be replaced, not refused', () => {
    const { changedBeyondDescription } = loadDao();
    const windows = Array.from({ length: 11 }, (_, i) => ({ count: i + 1, timeAmount: i + 1, timeUnit: 'MINUTE' }));
    const saved = [{ id: 'requests', type: 'request-count', params: { limits: windows, onExceed: 'reject' } }];
    const update = {
        displayName: 'Gold',
        conditions: [{ type: 'request-count', params: { limits: [{ count: 5, timeAmount: 1, timeUnit: 'MINUTE' }] } }],
    };
    assert.deepEqual(changedBeyondDescription(current(saved), update), ['conditions']);
});
