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
 * [api_portal.portal_access_keys] enabled: on by default, off from the file or from its
 * environment variable, and the refusal to start with a value that is not true or false.
 * max_keys_per_group: 3 by default, and a whole number of at least 2.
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
    if (!tmpDir) tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-pak-config-'));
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
        process.stdout.write(${JSON.stringify(SETTING)} + JSON.stringify(config.portalAccessKeys) + '\\n');
    `);
    const env = { PATH: process.env.PATH, HOME: process.env.HOME, ...variables };
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [runner, ...args], { cwd: tmpDir, encoding: 'utf8', env });
    const line = result.stdout.split('\n').find((l) => l.startsWith(SETTING));
    const setting = line ? JSON.parse(line.slice(SETTING.length)) : {};
    return { status: result.status, enabled: setting.enabled ?? null, maxKeys: setting.maxKeysPerGroup ?? null, stderr: result.stderr };
}

test.after(() => {
    if (tmpDir) fs.rmSync(tmpDir, { recursive: true, force: true });
});

test('Portal Access Keys are on by default', () => {
    const { status, enabled } = boot();
    assert.equal(status, 0);
    assert.equal(enabled, true);
});

test('an empty [api_portal.portal_access_keys] table leaves them on', () => {
    const { status, enabled } = boot('[api_portal.portal_access_keys]\n');
    assert.equal(status, 0);
    assert.equal(enabled, true);
});

test('Portal Access Keys can be turned off', () => {
    const { status, enabled } = boot('[api_portal.portal_access_keys]\nenabled = false\n');
    assert.equal(status, 0);
    assert.equal(enabled, false);
});

test('portal_access_keys.enabled can come from its environment variable', () => {
    const overlay = `[api_portal.portal_access_keys]\nenabled = '{{ env "APIP_AP_PORTAL_ACCESS_KEYS_ENABLED" "true" }}'\n`;
    assert.equal(boot(overlay).enabled, true);
    assert.equal(boot(overlay, { APIP_AP_PORTAL_ACCESS_KEYS_ENABLED: 'false' }).enabled, false);
});

test('a portal_access_keys.enabled that is not true or false stops the portal from starting', () => {
    for (const value of ['"false"', '0', `'{{ env "APIP_AP_PORTAL_ACCESS_KEYS_ENABLED" "no" }}'`]) {
        const { status, stderr } = boot(`[api_portal.portal_access_keys]\nenabled = ${value}\n`);
        assert.equal(status, 1, value);
        assert.match(stderr, /\[FATAL\] portal_access_keys\.enabled must be true or false/, value);
    }
});

const MAX_FROM_ENV = `[api_portal.portal_access_keys]\nmax_keys_per_group = '{{ env "APIP_AP_PORTAL_ACCESS_KEYS_MAX_KEYS_PER_GROUP" "3" }}'\n`;

test('a Portal Access Key holds three keys by default, and the limit is configurable', () => {
    assert.equal(boot().maxKeys, 3);
    assert.equal(boot('[api_portal.portal_access_keys]\nmax_keys_per_group = 5\n').maxKeys, 5);
    assert.equal(boot(MAX_FROM_ENV).maxKeys, 3);
    assert.equal(boot(MAX_FROM_ENV, { APIP_AP_PORTAL_ACCESS_KEYS_MAX_KEYS_PER_GROUP: '4' }).maxKeys, 4);
});

test('a max_keys_per_group that is not a whole number of at least 2 stops the portal from starting', () => {
    for (const value of ['1', '0', '-3', '2.5', '"many"', 'true']) {
        const { status, stderr } = boot(`[api_portal.portal_access_keys]\nmax_keys_per_group = ${value}\n`);
        assert.equal(status, 1, value);
        assert.match(stderr, /\[FATAL\] portal_access_keys\.max_keys_per_group must be a whole number, at least 2/, value);
    }
});
