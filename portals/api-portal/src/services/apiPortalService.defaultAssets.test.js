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

/* The public view-asset endpoint's fallback to packaged default content: a stylesheet
   served that way must not carry URLs that only resolve beside its source file. */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-default-assets-'));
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

const orgContext = require('../utils/orgContext');
const { getOrgContent } = require('./apiPortalService');

// No organization resolves, so every request falls through to the packaged files.
orgContext.resolvePublicContentOrg = async () => null;

const fetchAsset = async (viewId, fileType, fileName) => {
    const res = {
        statusCode: 0, body: null, headers: {},
        status(code) { this.statusCode = code; return this; },
        send(body) { this.body = body; return this; },
        set(k, v) { this.headers[k] = v; return this; },
        setHeader(k, v) { this.headers[k] = v; },
        type() { return this; },
        attachment() { return this; },
    };
    await getOrgContent({ query: { fileType, fileName }, params: { viewId } }, res);
    return res;
};
const text = (res) => Buffer.from(res.body).toString('utf-8');
const ENDPOINT = '/api-portal/api/v0.9/views/default/asset?';

test('a packaged stylesheet\'s ../images/ URLs go through the view asset endpoint', async () => {
    const res = await fetchAsset('default', 'style', 'components.css');
    assert.strictEqual(res.statusCode, 200);
    const css = text(res);
    assert.ok(!css.includes('../images/'), 'no stylesheet-relative image URL is left');
    assert.ok(css.includes(`url("${ENDPOINT}fileType=image&fileName=mcp-icon.svg")`));
});

test('a packaged main.css imports its sibling sheets through the view asset endpoint', async () => {
    const css = text(await fetchAsset('default', 'style', 'main.css'));
    assert.ok(css.includes(`@import url("${ENDPOINT}fileType=style&fileName=components.css");`));
    assert.ok(!/@import\s+"components\.css"/.test(css));
    // External imports are left alone.
    assert.ok(css.includes('@import url("https://fonts.googleapis.com/'));
});

test('the view name is URL-encoded, so a crafted path cannot break out of the CSS string', async () => {
    const css = text(await fetchAsset('x")}body{', 'style', 'components.css'));
    assert.ok(css.includes('/views/x%22)%7Dbody%7B/asset?fileType=image&fileName=mcp-icon.svg'));
    assert.ok(!css.includes('x")}body{'));
});

test('when an organization resolves, the rewritten image and import URLs name it', async () => {
    // Multi-organization mode: ?orgId=B picks organization B. Its stylesheet's assets
    // must be requested for B too, not for the session or configured organization.
    // That organization has no stored copy, so the packaged sheet is served.
    const saved = orgContext.resolvePublicContentOrg;
    orgContext.resolvePublicContentOrg = async () => 'org b&x';
    try {
        const css = text(await fetchAsset('default', 'style', 'components.css'));
        assert.ok(css.includes(`url("${ENDPOINT}orgId=org%20b%26x&fileType=image&fileName=mcp-icon.svg")`));
        const main = text(await fetchAsset('default', 'style', 'main.css'));
        assert.ok(main.includes(`@import url("${ENDPOINT}orgId=org%20b%26x&fileType=style&fileName=components.css");`));
    } finally {
        orgContext.resolvePublicContentOrg = saved;
    }
});

test('a packaged image is served byte for byte', async () => {
    const res = await fetchAsset('default', 'image', 'mcp-icon.svg');
    assert.strictEqual(res.statusCode, 200);
    assert.deepStrictEqual(Buffer.from(res.body),
        fs.readFileSync(path.join(process.cwd(), 'src', 'defaultContent', 'images', 'mcp-icon.svg')));
});
