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

/*
 * getIdInAnyView: the handle lookup a public read uses when it names no view. It
 * applies what getIdInView applies — published or deprecated, the optional type
 * predicate — and requires a label of one of the organization's own views.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');

const PATHS = {
    driver: path.resolve(__dirname, '../db/driver.js'),
    orgContext: path.resolve(__dirname, '../utils/orgContext.js'),
    logger: path.resolve(__dirname, '../config/logger.js'),
    dao: path.resolve(__dirname, './apiDao.js'),
};

function loadDao(queries, row) {
    const stubs = {
        driver: {
            execute: async () => ({ rowCount: 1 }),
            queryOne: async (sql, params) => { queries.push({ sql, params }); return row; },
            query: async () => [],
        },
        orgContext: { getPortalId: () => 'portal-a' },
        logger: { error: () => {}, warn: () => {}, info: () => {}, debug: () => {} },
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

const squash = (sql) => sql.replace(/\s+/g, ' ');

test('requires a published status and a label of one of the organization\'s views', async () => {
    const queries = [];
    const uuid = await loadDao(queries, { uuid: 'api-1' }).getIdInAnyView('org-1', 'pets');
    assert.strictEqual(uuid, 'api-1');
    const { sql, params } = queries[0];
    assert.match(squash(sql), /WHERE handle = \? AND org_uuid = \? AND portal_id = \? AND status IN \(\?, \?\) AND EXISTS/);
    assert.match(squash(sql), /JOIN view_label_mappings vlm ON vlm\.label_uuid = alm\.label_uuid AND vlm\.portal_id = alm\.portal_id/);
    assert.match(squash(sql), /JOIN views v ON v\.uuid = vlm\.view_uuid AND v\.portal_id = vlm\.portal_id/);
    assert.match(squash(sql), /WHERE alm\.api_uuid = api_metadata\.uuid AND v\.org_uuid = \? AND v\.portal_id = \?\)/);
    assert.deepStrictEqual(params, ['pets', 'org-1', 'portal-a', 'PUBLISHED', 'DEPRECATED', 'org-1', 'portal-a']);
});

test('narrows to a type, or away from one, like getIdInView', async () => {
    const only = [];
    await loadDao(only, { uuid: 'mcp-1' }).getIdInAnyView('org-1', 'pets', { type: 'MCP' });
    assert.match(squash(only[0].sql), /AND type = \? AND EXISTS/);
    assert.deepStrictEqual(only[0].params, ['pets', 'org-1', 'portal-a', 'PUBLISHED', 'DEPRECATED', 'MCP', 'org-1', 'portal-a']);

    const except = [];
    await loadDao(except, { uuid: 'api-1' }).getIdInAnyView('org-1', 'pets', { excludeType: 'MCP' });
    assert.match(squash(except[0].sql), /AND type NOT IN \(\?\) AND EXISTS/);
    assert.deepStrictEqual(except[0].params, ['pets', 'org-1', 'portal-a', 'PUBLISHED', 'DEPRECATED', 'MCP', 'org-1', 'portal-a']);
});

test('answers undefined when no row matches', async () => {
    assert.strictEqual(await loadDao([], undefined).getIdInAnyView('org-1', 'pets'), undefined);
});
