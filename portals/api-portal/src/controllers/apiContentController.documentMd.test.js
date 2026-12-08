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
 * The raw Markdown document route
 * (`/{orgName}/views/{viewName}/api/{apiHandle}/docs/{docType}/{docName}.md`) is
 * view-scoped like the raw specification route: a document is served only for an API
 * that is published and included in the view named by the URL. Anything else gets the
 * same 404 an unknown handle gets.
 *
 * Storage is stubbed: `apiDao.getIdInView` stands in for the view/status predicates,
 * `apiDao.getId` for the org-wide lookup that ignores them.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const stub = (file, exports) => {
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
const local = (relative) => path.resolve(__dirname, relative);

// handle -> { uuid, status, views }
const CATALOGUE = {
    orders: { uuid: 'uuid-orders', status: 'PUBLISHED', views: ['default'] },
    drafts: { uuid: 'uuid-drafts', status: 'CREATED', views: ['default'] },
};
const DOC_BODY = '# Getting started\n';

let docLookups;

stub(local('../config/logger.js'), {
    warn: () => {}, error: () => {}, info: () => {}, debug: () => {},
});
stub(local('../config/configLoader.js'), { config: {} });
stub(local('../middlewares/auditLogger.js'), { logUserAction: () => {} });
stub(local('../dao/apiDao.js'), {
    getId: async (_orgId, handle) => CATALOGUE[handle]?.uuid,
    getIdInView: async (_orgId, handle, viewName) => {
        const api = CATALOGUE[handle];
        return api && api.status === 'PUBLISHED' && api.views.includes(viewName) ? api.uuid : undefined;
    },
});
stub(local('../utils/util.js'), {
    renderTemplate: () => '',
    renderTemplateFromAPI: async () => '',
    isAiDisabledForPortal: async () => false,
    pageErrorStatus: (error) => ([400, 403, 404].includes(error?.statusCode ?? error?.status) ? (error.statusCode ?? error.status) : 500),
    // Same contract as the real resolver: the uuid, or a 404.
    resolveApiIdInView: async (orgId, apiHandle, viewName) => {
        const apiId = await require(local('../dao/apiDao.js')).getIdInView(orgId, apiHandle, viewName);
        if (!apiId) {
            throw Object.assign(new Error('API not found in this view'), { status: 404 });
        }
        return apiId;
    },
});
stub(local('../dao/organizationDao.js'), { get: async () => ({ uuid: 'org-1' }), getId: async () => 'org-1' });
stub(local('../dao/apiFileDao.js'), {
    getDocByName: async (_type, _name, _orgId, apiId) => {
        docLookups.push(apiId);
        return { file_content: Buffer.from(DOC_BODY) };
    },
});
stub(local('../dao/viewDao.js'), {});
stub(local('../dao/subscriptionDao.js'), {});
stub(local('../services/billing/planPresentation.js'), {});
stub(local('../services/apiMetadataService.js'), { getMetadataFromDB: async () => ({}) });
stub(local('../utils/sampleApiLoader.js'), {});
stub(local('../services/apiWorkflowService.js'), {});

const { loadDocumentMd } = require('./apiContentController');

async function fetchDoc({ apiHandle, viewName }) {
    docLookups = [];
    const req = {
        params: { orgName: 'acme', viewName, apiType: 'api', apiHandle, docType: 'Other', docName: 'getting-started' },
    };
    const res = {
        statusCode: 200,
        headers: {},
        body: undefined,
        setHeader(name, value) { this.headers[name.toLowerCase()] = value; },
        status(code) { this.statusCode = code; return this; },
        send(body) { this.body = body; return this; },
    };
    await loadDocumentMd(req, res);
    return res;
}

test('a document of a published API in the view is served', async () => {
    const res = await fetchDoc({ apiHandle: 'orders', viewName: 'default' });

    assert.equal(res.statusCode, 200);
    assert.equal(res.body, DOC_BODY);
    assert.deepEqual(docLookups, ['uuid-orders']);
});

test('a document of an API the view does not include is not served', async () => {
    const res = await fetchDoc({ apiHandle: 'orders', viewName: 'partner' });

    assert.equal(res.statusCode, 404);
    assert.match(res.body, /^# Not Found/);
    assert.deepEqual(docLookups, []);
});

test('a document of an unpublished API is not served', async () => {
    const res = await fetchDoc({ apiHandle: 'drafts', viewName: 'default' });

    assert.equal(res.statusCode, 404);
    assert.match(res.body, /^# Not Found/);
    assert.deepEqual(docLookups, []);
});

test('an unknown handle gets the same 404', async () => {
    const res = await fetchDoc({ apiHandle: 'missing', viewName: 'default' });

    assert.equal(res.statusCode, 404);
    assert.match(res.body, /^# Not Found/);
    assert.deepEqual(docLookups, []);
});
