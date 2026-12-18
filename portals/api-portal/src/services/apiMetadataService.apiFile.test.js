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

/* GET /apis/{apiId}/assets for images, the one read that needs no session: a public
   read resolves the handle only to an API that is in one of the organization's views,
   while a session in that organization resolves it organization-wide, as every other
   signed-in route does. The DAOs are stubbed; the REST integration tests cover the
   database. */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-apifile-'));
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

const apiDao = require('../dao/apiDao');
const apiFileDao = require('../dao/apiFileDao');
const orgContext = require('../utils/orgContext');
const constants = require('../utils/constants');
const { getAPIFile } = require('./apiMetadataService');

const ORG = 'org-1';
const OTHER_ORG = 'org-2';
const PNG = Buffer.from([0x89, 0x50, 0x4e, 0x47]);

const originals = {
    getIdInAnyView: apiDao.getIdInAnyView,
    getIdExcludingType: apiDao.getIdExcludingType,
    getIdByType: apiDao.getIdByType,
    get: apiFileDao.get,
    getOrgUuid: orgContext.getOrgUuid,
    isMultiOrganizationEnabled: orgContext.isMultiOrganizationEnabled,
    resolvePublicContentOrg: orgContext.resolvePublicContentOrg,
};
test.after(() => {
    apiDao.getIdInAnyView = originals.getIdInAnyView;
    apiDao.getIdExcludingType = originals.getIdExcludingType;
    apiDao.getIdByType = originals.getIdByType;
    apiFileDao.get = originals.get;
    orgContext.getOrgUuid = originals.getOrgUuid;
    orgContext.isMultiOrganizationEnabled = originals.isMultiOrganizationEnabled;
    orgContext.resolvePublicContentOrg = originals.resolvePublicContentOrg;
});

/* Records every lookup the handler makes and answers with what the test configured:
   `inView` is what the view-scoped lookup finds, `orgWide` what the organization-wide
   one finds. */
function stub({ inView, orgWide, multiOrg = false } = {}) {
    const calls = { inView: [], orgWide: [], files: [] };
    apiDao.getIdInAnyView = async (orgId, handle, opts) => { calls.inView.push({ orgId, handle, opts }); return inView; };
    apiDao.getIdExcludingType = async (orgId, handle, excludeType) => { calls.orgWide.push({ orgId, handle, excludeType }); return orgWide; };
    apiDao.getIdByType = async (orgId, handle, type) => { calls.orgWide.push({ orgId, handle, type }); return orgWide; };
    apiFileDao.get = async (fileName, type, orgId, apiId) => { calls.files.push({ fileName, type, orgId, apiId }); return { file_content: PNG }; };
    orgContext.getOrgUuid = async () => ORG;
    orgContext.isMultiOrganizationEnabled = () => multiOrg;
    // Multi-organization mode: ?orgId names the organization whose icon is read.
    orgContext.resolvePublicContentOrg = async (queryOrgId, sessionOrgId) => queryOrgId || sessionOrgId || ORG;
    return calls;
}

const request = (overrides = {}) => ({
    params: { apiId: 'pets' },
    query: { fileName: 'icon.png', type: constants.DOC_TYPES.IMAGES },
    ...overrides,
});

function response() {
    const res = { statusCode: 200, headers: {} };
    res.set = (name, value) => { res.headers[name] = value; return res; };
    res.status = (code) => { res.statusCode = code; return res; };
    res.json = (body) => { res.body = body; return res; };
    res.send = (body) => { res.body = body; return res; };
    res.attachment = () => res;
    return res;
}

test('a public read of an API that is in no view is 404 and reads no file', async () => {
    const calls = stub({ inView: undefined });
    const res = response();
    await getAPIFile(request(), res);
    assert.strictEqual(res.statusCode, 404);
    assert.strictEqual(res.body.message, 'API not found');
    assert.deepStrictEqual(calls.inView, [{ orgId: ORG, handle: 'pets', opts: { excludeType: constants.DEDICATED_FAMILY_TYPES } }]);
    assert.deepStrictEqual(calls.orgWide, []);
    assert.deepStrictEqual(calls.files, []);
});

test('a public read of an API that is in a view returns its image', async () => {
    const calls = stub({ inView: 'api-1' });
    const res = response();
    await getAPIFile(request(), res);
    assert.strictEqual(res.statusCode, 200);
    assert.ok(Buffer.isBuffer(res.body) && res.body.equals(PNG));
    assert.deepStrictEqual(calls.files, [{ fileName: 'icon.png', type: constants.DOC_TYPES.IMAGES, orgId: ORG, apiId: 'api-1' }]);
    assert.deepStrictEqual(calls.orgWide, []);
});

test('a session in the organization resolves the handle organization-wide', async () => {
    const calls = stub({ orgWide: 'api-1' });
    const res = response();
    await getAPIFile(request({ orgId: ORG }), res);
    assert.strictEqual(res.statusCode, 200);
    assert.deepStrictEqual(calls.orgWide, [{ orgId: ORG, handle: 'pets', excludeType: constants.DEDICATED_FAMILY_TYPES }]);
    assert.deepStrictEqual(calls.inView, []);
    assert.strictEqual(calls.files[0].apiId, 'api-1');
});

test('a public read through the MCP server family keeps the MCP type filter', async () => {
    const calls = stub({ inView: 'mcp-1' });
    const res = response();
    await getAPIFile(request({ __forceApiType: constants.API_TYPE.MCP }), res);
    assert.strictEqual(res.statusCode, 200);
    assert.deepStrictEqual(calls.inView, [{ orgId: ORG, handle: 'pets', opts: { type: constants.API_TYPE.MCP } }]);
});

test('a public read through the agent family matches agents only', async () => {
    const calls = stub({ inView: undefined });
    const res = response();
    await getAPIFile(request({ __forceApiType: constants.API_TYPE.AGENT }), res);
    assert.strictEqual(res.statusCode, 404);
    assert.strictEqual(res.body.message, 'Agent not found');
    assert.deepStrictEqual(calls.inView, [{ orgId: ORG, handle: 'pets', opts: { type: constants.API_TYPE.AGENT } }]);
});

test('in multi-organization mode a session in another organization is a public read of this one', async () => {
    const calls = stub({ inView: undefined, orgWide: 'api-1', multiOrg: true });
    const res = response();
    await getAPIFile(request({ orgId: OTHER_ORG, query: { fileName: 'icon.png', type: constants.DOC_TYPES.IMAGES, orgId: ORG } }), res);
    assert.strictEqual(res.statusCode, 404);
    assert.deepStrictEqual(calls.inView, [{ orgId: ORG, handle: 'pets', opts: { excludeType: constants.DEDICATED_FAMILY_TYPES } }]);
    assert.deepStrictEqual(calls.orgWide, []);
    assert.deepStrictEqual(calls.files, []);
});

test('a public read of a non-image type is still refused before any lookup', async () => {
    const calls = stub({ inView: 'api-1', orgWide: 'api-1' });
    const res = response();
    await getAPIFile(request({ query: { fileName: 'guide.md', type: constants.DOC_TYPES.DOCS || 'DOC_Other' } }), res);
    assert.strictEqual(res.statusCode, 401);
    assert.deepStrictEqual(calls.inView, []);
    assert.deepStrictEqual(calls.orgWide, []);
});
