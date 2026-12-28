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
 * Page partials for agent pages: an agent page never registers uploaded API templates, and API
 * pages never resolve an agent's handle.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const stub = (file, exports) => {
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
const local = (relative) => path.resolve(__dirname, relative);

let lookups;   // getIdInView calls
let found;     // what getIdInView answers
let doc;       // what getDocByName answers
stub(local('../config/configLoader.js'), { config: {} });
stub(local('../config/logger.js'), { warn: () => {}, error: () => {}, info: () => {}, debug: () => {} });
stub(local('../dao/organizationDao.js'), { getId: async () => 'org-1', getContent: async () => [] });
stub(local('../dao/apiDao.js'), {
    getIdInView: async (orgId, handle, viewName, filter) => { lookups.push({ handle, viewName, filter }); return found; },
    get: async () => [{ type: 'REST' }],
});
stub(local('../dao/apiFileDao.js'), { get: async () => null, getDocByName: async () => doc });
stub(local('../utils/orgContext.js'), { getFallbackViewHandle: async () => 'default' });
stub(local('../services/apiMetadataService.js'), { getMetadataFromDB: async () => '' });
stub(local('../utils/util.js'), {
    validateRequestParameters: () => [],
    getErrors: () => ({}),
    docNameParam: (req) => req.params.docName,
    pageErrorStatus: () => 500,
    apiImageUrl: () => '',
});
// The portal's own page partials are found next to its main module. (This file is the main module,
// so its own relative requires resolve from there afterwards.)
require.main.filename = path.resolve(__dirname, '../server.js');
const registerPartials = require(local('./registerPartials.js'));

const run = async (url, params) => {
    const req = {
        originalUrl: url, session: {}, orgId: 'org-1', protocol: 'http', get: () => 'localhost',
        params: { orgName: 'acme', viewName: 'default', ...params },
    };
    let passed;
    await registerPartials(req, { status: () => ({ json: () => {} }) }, (err) => { passed = err ?? null; });
    return passed;
};

test.beforeEach(() => {
    lookups = [];
    found = 'api-1';
    doc = null;
});

test('an agent page and its documents register no uploaded templates', async () => {
    assert.equal(await run('/api-portal/acme/views/default/agent/helper', { apiHandle: 'helper' }), null);
    assert.equal(await run('/api-portal/acme/views/default/agent/helper/docs/Other/guide',
        { apiHandle: 'helper', docType: 'Other', docName: 'guide' }), null);
    assert.equal(await run('/api-portal/acme/views/default/agents?type=A2A', {}), null);
    assert.deepEqual(lookups, []);
});

test('an API page looks up APIs only, and an agent handle there is a 404', async () => {
    assert.equal(await run('/api-portal/acme/views/default/api/pets', { apiHandle: 'pets' }), null);
    found = null;
    const err = await run('/api-portal/acme/views/default/api/helper', { apiHandle: 'helper' });
    assert.equal(err.status, 404);
    assert.deepEqual(lookups.map((l) => l.filter), [{ excludeType: 'Agent' }, { excludeType: 'Agent' }]);
});

test('an API document looks up APIs only; a missing API is a 404 and a missing document keeps the default', async () => {
    doc = { file_content: Buffer.from('# Setup') };
    const params = { apiHandle: 'pets', docType: 'How', docName: 'setup' };
    assert.equal(await run('/api-portal/acme/views/default/api/pets/docs/How/setup', params), null);
    doc = null;
    assert.equal(await run('/api-portal/acme/views/default/api/pets/docs/How/setup', params), null);
    found = null;
    const err = await run('/api-portal/acme/views/default/api/helper/docs/How/setup', { ...params, apiHandle: 'helper' });
    assert.equal(err.status, 404);
    assert.ok(lookups.every((l) => l.filter.excludeType === 'Agent'));
});
