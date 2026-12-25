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
 * Page partials of requests that are handled at the same time: each page is rendered with the
 * partials of its own view and its own API.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const { AsyncLocalStorage } = require('node:async_hooks');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-page-partials-'));
test.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));

const cfgFile = path.join(tmpDir, 'config.toml');
fs.writeFileSync(cfgFile, `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "acme"
portal_id = "test-portal"

[api_portal.database]
type = "sqlite"
path = ${JSON.stringify(path.join(tmpDir, 'portal.db'))}
`);
process.argv.push('--config', cfgFile);

const local = (relative) => path.resolve(__dirname, relative);
const stub = (file, exports) => {
    require.cache[local(file)] = { id: local(file), filename: local(file), loaded: true, exports };
};
const file = (name, content) => ({ file_name: name, file_content: Buffer.from(content) });

// Stored theme partials by view, and stored landing pages by API.
const THEMES = {
    first: [file('header.hbs', '<header>first {{baseUrl}}</header>')],
    second: [file('header.hbs', '<header>second {{baseUrl}}</header>')],
    twice: [file('header.hbs', '<header>twice</header>'), file('header.hbs', '{{> no-such-partial}}')],
    broken: [file('header.hbs', '{{#pageHead}}<style>.unused{}</style>{{/pageHead}}{{> no-such-partial}}')],
};
const LANDING = { pets: '<p>about pets</p>', cats: '<p>about cats</p>' };

stub('../config/logger.js', { warn: () => {}, error: () => {}, info: () => {}, debug: () => {} });
stub('../dao/organizationDao.js', {
    getId: async () => 'org-1',
    getContent: async ({ viewName, fileType, fileName }) => {
        if (fileType === 'style') return viewName === 'first' ? file(fileName, 'body {}') : null;
        const theme = fileType === 'partial' ? THEMES[viewName] || [] : [];
        return fileName ? theme.find((f) => f.file_name === fileName) || null : theme;
    },
});
stub('../dao/apiDao.js', { getIdInView: async (orgId, handle) => handle, get: async () => [{ type: 'REST' }] });
stub('../dao/apiFileDao.js', {
    get: async (name, type, orgId, apiId) => (name.endsWith('.hbs') ? file(name, LANDING[apiId]) : null),
    getDocByName: async (type, name) => file(name, `# ${name}`),
});
stub('../dao/billingConfigurationDao.js', { get: async () => null });
stub('../utils/orgContext.js', { getFallbackViewHandle: async () => 'first', isMultiOrganizationEnabled: () => false });
stub('../services/apiMetadataService.js', { getMetadataFromDB: async () => '' });

require.main.filename = local('../server.js');
require(local('../helpers/handlebarsHelpers.js')).registerHelpers();
const requestContext = require(local('../utils/requestContext.js'));
const registerPartials = require(local('./registerPartials.js'));
const util = require(local('../utils/util.js'));

const LAYOUT = '<head>{{{slots.head}}}</head>{{> header}}<main>{{{body}}}</main>';

/** Handles a page request up to the point where its page can be rendered. Returns the renderer. */
function open(url, params = {}) {
    const req = {
        originalUrl: `/api-portal/acme${url}`, session: {}, orgId: 'org-1', protocol: 'http', get: () => 'localhost',
        params: { orgName: 'acme', ...params },
    };
    return new Promise((resolve, reject) => {
        requestContext.middleware(req, {}, () => {
            const inRequest = AsyncLocalStorage.snapshot();
            registerPartials(req, {}, (error) => (error ? reject(error) : resolve(
                (page) => inRequest(() => util.renderGivenTemplate(page, LAYOUT, { baseUrl: url }, 'org-1')))));
        });
    });
}
const view = (viewName, rest = '', params = {}) => open(`/views/${viewName}${rest}`, { viewName, ...params });

test('pages of two views rendered at the same time show their own theme', async () => {
    const first = await view('first');
    const second = await view('second');
    assert.match(await first('page'), /<header>first \/views\/first<\/header>/);
    assert.match(await second('page'), /<header>second \/views\/second<\/header>/);
});

test('pages of two views rendered at the same time link their own styles', async () => {
    const [first, second] = await Promise.all(['first', 'second'].map(
        (viewName) => util.renderTemplateFromAPI({ baseUrl: '/b' }, 'org-1', 'acme', 'pages/home', viewName)));
    assert.match(first, /views\/first\/asset/);
    assert.doesNotMatch(second, /views\/first\/asset/);
});

test('pages of two APIs rendered at the same time show their own content', async () => {
    const pets = await view('first', '/api/pets', { apiHandle: 'pets' });
    const cats = await view('first', '/api/cats', { apiHandle: 'cats' });
    assert.match(await pets('{{> api-content}}'), /about pets/);
    assert.match(await cats('{{> api-content}}'), /about cats/);

    const doc = (apiHandle, docName) => view('first', `/api/${apiHandle}/docs/How/${docName}`, { apiHandle, docType: 'How', docName });
    const setup = await doc('pets', 'setup');
    const usage = await doc('cats', 'usage');
    assert.match(await setup('{{> api-doc}}'), /setup\.md/);
    assert.match(await usage('{{> api-doc}}'), /usage\.md/);
});

test('a view without a theme shows the default one after a themed page', async () => {
    await view('first');
    const html = await (await view('plain'))('page');
    assert.doesNotMatch(html, /<header>first/);
    assert.match(html, /<main>page<\/main>/);
});

test('the settings page shows the theme of the view it falls back to', async () => {
    assert.match(await (await open('/settings'))('page'), /<header>first/);
});

test('a theme with two partials of the same name falls back to the default one', async () => {
    const html = await (await view('twice'))('page');
    assert.match(html, /<header>\s*<nav class="navbar/);
    assert.match(html, /<main>page<\/main>/);
});

test('a theme partial that cannot be rendered leaves nothing in the page head', async () => {
    const html = await (await view('broken'))('{{#pageHead}}<meta name="page">{{/pageHead}}{{> header}}');
    assert.match(html, /<head><meta name="page"><\/head>/);
    assert.doesNotMatch(html, /unused/);
});
