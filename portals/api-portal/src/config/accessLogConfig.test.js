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
 * logging.access_log.include_client_ip defaults to true, with or without its table, and false
 * turns it off. Driven through a child process because the loader runs its startup checks at
 * module load. The same child checks that util.sendError hands its chosen code to the access log.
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
`;

let tmpDir;
function fixture(name, contents) {
    if (!tmpDir) tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-access-log-config-'));
    const file = path.join(tmpDir, name);
    fs.writeFileSync(file, contents);
    return file;
}

function boot(name, overlay, script) {
    const args = ['--config', fixture('base.toml', BASE_CONFIG)];
    if (overlay !== undefined) args.push('--config', fixture(`${name}.toml`, overlay));
    const runner = fixture(`${name}-runner.js`, script);
    const env = { PATH: process.env.PATH, HOME: process.env.HOME };
    // Keeps the child's coverage in the parent run's report.
    if (process.env.NODE_V8_COVERAGE) env.NODE_V8_COVERAGE = process.env.NODE_V8_COVERAGE;
    const result = spawnSync(process.execPath, [runner, ...args], { cwd: PROJECT_ROOT, encoding: 'utf8', env });
    const out = result.stdout.split('\n').find((l) => l.startsWith('RESULT '));
    assert.ok(out, `child did not finish: ${result.stderr}`);
    return JSON.parse(out.slice('RESULT '.length));
}

const READ_SETTING = `
    const { config } = require(${JSON.stringify(path.join(__dirname, 'configLoader.js'))});
    process.stdout.write('RESULT ' + JSON.stringify(config.logging.accessLog.includeClientIp) + '\\n');
`;

test('include_client_ip is true when the logging table is left out', () => {
    assert.strictEqual(boot('none', undefined, READ_SETTING), true);
});

test('include_client_ip is true when the logging table is there without it', () => {
    assert.strictEqual(boot('logging', '[api_portal.logging]\nlevel = "info"\n', READ_SETTING), true);
});

test('include_client_ip is true when its own table is empty', () => {
    assert.strictEqual(boot('empty', '[api_portal.logging.access_log]\n', READ_SETTING), true);
});

test('include_client_ip = false turns the client address off', () => {
    assert.strictEqual(boot('off', '[api_portal.logging.access_log]\ninclude_client_ip = false\n', READ_SETTING), false);
});

test('sendError hands a chosen code to the access log, and not the status-derived one', () => {
    const result = boot('send-error', undefined, `
        const util = require(${JSON.stringify(path.join(PROJECT_ROOT, 'src', 'utils', 'util.js'))});
        const response = () => ({ locals: {}, status() { return this; }, json() { return this; } });
        const chosen = response();
        util.sendError(chosen, 400, 'Key refused', { code: 'BILLING_KEY_INVALID' });
        const derived = response();
        util.sendError(derived, 404, 'Not found');
        process.stdout.write('RESULT ' + JSON.stringify([chosen.locals.accessErrorCode, derived.locals.accessErrorCode ?? null]) + '\\n');
        process.exit(0);
    `);
    assert.deepStrictEqual(result, ['BILLING_KEY_INVALID', null]);
});
