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

/* The Handlebars expression check on uploaded theme templates (util.validateTemplateExpressions). */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-theme-expr-'));
test.after(() => fs.rmSync(tmpDir, { recursive: true, force: true }));

// util.js loads the portal config on require.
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

const { validateTemplateExpressions } = require('./util');

const DEFAULT_THEME_DIR = path.join(__dirname, '..', 'defaultContent');

function templates(dir) {
    let out = [];
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const full = path.join(dir, entry.name);
        if (entry.isDirectory()) out = out.concat(templates(full));
        else if (entry.name.endsWith('.hbs')) out.push(full);
    }
    return out;
}

const refused = (tpl) => assert.throws(() => validateTemplateExpressions(tpl), (err) => err.statusCode === 400, tpl);
const accepted = (tpl) => assert.doesNotThrow(() => validateTemplateExpressions(tpl), tpl);

test('every template of the packaged default theme passes', () => {
    const files = templates(DEFAULT_THEME_DIR);
    assert.ok(files.length > 10, 'default theme templates found');
    for (const file of files) {
        assert.doesNotThrow(() => validateTemplateExpressions(fs.readFileSync(file, 'utf8')), file);
    }
});

test('a loop over the whole context is refused', () => {
    refused('{{#each this}}{{@key}}={{this}}{{/each}}');
    refused('{{#each .}}{{this}}{{/each}}');
    refused('{{#each @root}}{{this}}{{/each}}');
    refused('{{#each docs}}{{#each ..}}{{this}}{{/each}}{{/each}}');
    refused('{{#each docs}}{{#each ../..}}{{this}}{{/each}}{{/each}}');
    refused('{{#each this as |value key|}}{{key}}{{/each}}');
});

test('loops over named lists are accepted', () => {
    accepted('{{#each docs}}{{this.name}}{{/each}}');
    accepted('{{#each this.sourcesPreview}}{{this}}{{/each}}');
    accepted('{{#each @root.subscriptionPlans}}{{displayName}}{{/each}}');
    accepted('{{#each limits}}{{#each this.rows}}{{this}}{{/each}}{{/each}}');
});

test('the existing whole-context helper rule still applies', () => {
    refused('{{{jsonBeautify this}}}');
    refused('{{lookup this "csrfToken"}}');
    accepted('{{#with (lookup limits 0)}}{{this}}{{/with}}');
});
