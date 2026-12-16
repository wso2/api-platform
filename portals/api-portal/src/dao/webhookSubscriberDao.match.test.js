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
 * Which subscribers an event goes to, by their stored event patterns. A subscriber that chose
 * subscription_plan.deleted, offered before plans were deprecated instead, gets the deprecations.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const DAO_PATH = path.resolve(__dirname, './webhookSubscriberDao.js');
const DRIVER_PATH = path.resolve(__dirname, '../db/driver.js');
const CONFIG_PATH = path.resolve(__dirname, '../config/configLoader.js');
const ORG_PATH = path.resolve(__dirname, '../utils/orgContext.js');

function loadDao(rows) {
    const stubs = {
        [DRIVER_PATH]: { query: async () => rows, queryOne: async () => null, getDialect: () => 'sqlite' },
        [CONFIG_PATH]: { config: { security: { encryptionKey: 'a'.repeat(64) } } },
        [ORG_PATH]: { getPortalId: () => 'portal-1' },
    };
    for (const [p, exports] of Object.entries(stubs)) {
        require.cache[p] = { id: p, filename: p, loaded: true, exports };
    }
    delete require.cache[DAO_PATH];
    try {
        return require(DAO_PATH);
    } finally {
        for (const p of [...Object.keys(stubs), DAO_PATH]) delete require.cache[p];
    }
}

const row = (handle, patterns) => ({ handle, uuid: handle, org_uuid: 'org-1', event_patterns: JSON.stringify(patterns), enabled: 1 });

test('a stored subscription_plan.deleted also covers subscription_plan.deprecated, and nothing else', () => {
    const { patternMatches } = loadDao([]);
    assert.strictEqual(patternMatches('subscription_plan.deleted', 'subscription_plan.deprecated'), true);
    assert.strictEqual(patternMatches('subscription_plan.deleted', 'subscription_plan.deleted'), true);
    assert.strictEqual(patternMatches('subscription_plan.deleted', 'subscription_plan.updated'), false);
    assert.strictEqual(patternMatches('subscription_plan.deprecated', 'subscription_plan.deleted'), false);
    assert.strictEqual(patternMatches('subscription.deleted', 'subscription_plan.deprecated'), false);
    assert.strictEqual(patternMatches('subscription_plan.*', 'subscription_plan.deprecated'), true);
});

test('a deprecation goes to subscribers of .deleted, .deprecated, subscription_plan.* and all events', async () => {
    const dao = loadDao([
        row('ticked-deleted', ['subscription_plan.created', 'subscription_plan.updated', 'subscription_plan.deleted']),
        row('ticked-deprecated', ['subscription_plan.deprecated']),
        row('wildcard', ['subscription_plan.*']),
        row('all', []),
        row('keys-only', ['apikey.*']),
    ]);
    const matched = await dao.matchSubscribers('org-1', 'subscription_plan.deprecated');
    assert.deepStrictEqual(matched.map((s) => s.handle).sort(), ['all', 'ticked-deleted', 'ticked-deprecated', 'wildcard']);
});
