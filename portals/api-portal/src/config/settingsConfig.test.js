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
 * [api_portal.settings] hidden_sections: empty by default, set from the file or (comma-separated)
 * from its environment variable, and the refusal to start with an unknown entry.
 * Driven through a child process because the loader runs its startup checks at module load.
 */

const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..', '..');

const BASE_CONFIG = `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.auth.authorization]
role_to_scope_mapping = ${JSON.stringify(path.join(PROJECT_ROOT, 'resources', 'role-to-scope-mapping.yaml'))}
`;

let tmpDir;
let fixtures = 0;
function fixture(name, contents) {
    if (!tmpDir) tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-settings-config-'));
    const file = path.join(tmpDir, `${++fixtures}-${name}`);
    fs.writeFileSync(file, contents);
    return file;
}

const SETTING = 'SETTING ';

function boot(overlay, variables = {}) {
    const args = ['--config', fixture('base.toml', BASE_CONFIG)];
    if (overlay !== undefined) args.push('--config', fixture('overlay.toml', overlay));
    const runner = fixture('runner.js', `
        const { config } = require(${JSON.stringify(path.join(__dirname, 'configLoader.js'))});
        process.stdout.write(${JSON.stringify(SETTING)} + JSON.stringify(config.settings.hiddenSections) + '\\n');
    `);
    const env = { PATH: process.env.PATH, HOME: process.env.HOME, ...variables };
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [runner, ...args], { cwd: tmpDir, encoding: 'utf8', env });
    const line = result.stdout.split('\n').find((l) => l.startsWith(SETTING));
    return { status: result.status, hidden: line ? JSON.parse(line.slice(SETTING.length)) : null, stderr: result.stderr };
}

test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

test('no section is hidden by default, also with an empty [api_portal.settings] table', () => {
    for (const overlay of [undefined, '[api_portal.settings]\n']) {
        const { status, hidden } = boot(overlay);
        assert.equal(status, 0);
        assert.deepEqual(hidden, []);
    }
});

test('one section or both can be hidden from the file', () => {
    assert.deepEqual(boot('[api_portal.settings]\nhidden_sections = ["webhooks"]\n').hidden, ['webhooks']);
    assert.deepEqual(boot('[api_portal.settings]\nhidden_sections = ["portal-access-keys", "webhooks"]\n').hidden,
        ['portal-access-keys', 'webhooks']);
});

test('the list can come, comma-separated, from its environment variable', () => {
    const overlay = `[api_portal.settings]\nhidden_sections = '{{ env "APIP_AP_SETTINGS_HIDDEN_SECTIONS" "" }}'\n`;
    const hidden = (value) => boot(overlay, { APIP_AP_SETTINGS_HIDDEN_SECTIONS: value }).hidden;
    assert.deepEqual(boot(overlay).hidden, []);
    assert.deepEqual(hidden('webhooks'), ['webhooks']);
    assert.deepEqual(hidden('webhooks, portal-access-keys'), ['webhooks', 'portal-access-keys']);
});

test('an unknown entry, or a value that is not a list, stops the portal from starting', () => {
    for (const [value, message] of [
        ['["webhook"]', /contains unknown entry: "webhook"\. Valid entries are "webhooks", "portal-access-keys"/],
        ['"webhooks,keys"', /contains unknown entry: "keys"/],
        ['true', /must be a list, got true/],
    ]) {
        const { status, stderr } = boot(`[api_portal.settings]\nhidden_sections = ${value}\n`);
        assert.equal(status, 1, value);
        assert.match(stderr, message, value);
    }
});
