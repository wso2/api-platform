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

// Document names are looked up as stored, after the page check has HTML-escaped the route
// parameters, and the docs sidebar links to them with the name URL-encoded.

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const Handlebars = require('handlebars');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-doc-name-'));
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

const util = require('./util');

const NAMES = ['Setup & FAQ', "Tom's guide", 'Say "hi"', 'a<b>c', 'back\\slash', 'tick`s', 'Notes (v2)', 'plain',
    'already &amp; literal'];

test('a document name reads back as stored after the page check escapes it', async () => {
    for (const name of NAMES) {
        const req = { params: { docName: name }, query: {} };
        for (const rule of util.validateRequestParameters()) {
            await rule.run(req);
        }
        assert.equal(util.docNameParam(req), name);
    }
    assert.equal(util.docNameParam({ params: {} }), undefined);
});

test('the docs sidebar URL-encodes the document name in its links', () => {
    require('../helpers/handlebarsHelpers').registerHelpers();
    const nav = fs.readFileSync(path.join(__dirname, '..', 'defaultContent', 'pages', 'docs', 'partials', 'docs-nav.hbs'), 'utf8');
    const html = Handlebars.compile(nav)({ baseDocUrl: '/views/default/api/pets', docTypes: [
        { type: 'How To', names: ['Setup & FAQ.md', 'a#b?c.md', 'plain.md'] },
    ] });
    const hrefs = [...html.matchAll(/href="([^"]+)"/g)].map((m) => m[1]);
    assert.deepEqual(hrefs.filter((h) => h.includes('/docs/How')), [
        '/views/default/api/pets/docs/How%20To/Setup%20%26%20FAQ',
        '/views/default/api/pets/docs/How%20To/a%23b%3Fc',
        '/views/default/api/pets/docs/How%20To/plain',
    ]);
});
