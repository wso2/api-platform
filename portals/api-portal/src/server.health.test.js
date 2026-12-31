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
 * When the portal starts its health checks, and when it listens: server.js in a child process, against a throwaway
 * SQLite database.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PROJECT_ROOT = path.join(__dirname, '..');
const MOD = (rel) => JSON.stringify(path.join(__dirname, rel));

// The preloads below are loaded before server.js, and write what they saw to PROBE_OUT.

// Notes the state in which the checks start, and the result they have when the portal starts
// listening.
const NOTE_START_AND_LISTEN = `
const { HealthChecker } = require(${MOD('health/checker.js')});
const http = require('node:http');
const seen = {};
const start = HealthChecker.prototype.start;
let checker;
HealthChecker.prototype.start = function (...args) {
    checker = this;
    seen.loadedAtStart = require.cache[${MOD('server.js')}].loaded;
    return start.apply(this, args);
};
const listen = http.Server.prototype.listen;
http.Server.prototype.listen = function (...args) {
    Promise.resolve(checker?.evaluate()).then((result) => {
        seen.resultAtListen = result;
        require('node:fs').writeFileSync(process.env.PROBE_OUT, JSON.stringify(seen));
        process.exit(0);
    });
    return this;
};
`;

// Stops the portal while it waits for its first check, and notes whether it still listens.
const STOP_DURING_FIRST_CHECK = `
const { HealthChecker } = require(${MOD('health/checker.js')});
const http = require('node:http');
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const seen = { listened: false };
HealthChecker.prototype.start = async () => {
    process.kill(process.pid, 'SIGTERM');
    await wait(50);
};
// Keeps the shutdown running until well after the check is done.
HealthChecker.prototype.stop = () => wait(300);
http.Server.prototype.listen = function () { seen.listened = true; return this; };
process.on('exit', () => require('node:fs').writeFileSync(process.env.PROBE_OUT, JSON.stringify(seen)));
`;

/** Runs server.js with a preload. Returns what the preload wrote, and the exit code. */
function runServer(preload) {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'ap-server-health-'));
    try {
        const file = (name) => path.join(tmpDir, name);
        fs.writeFileSync(file('preload.js'), preload);
        fs.writeFileSync(file('config.toml'), `
[api_portal.security]
encryption_key = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
session_secret = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

[api_portal.server.https]
enabled = false

[api_portal.organization]
handle = "default"
portal_id = "test-portal"

[api_portal.database]
driver = "sqlite"
path = ${JSON.stringify(file('portal.db'))}
`);
        const child = spawnSync(process.execPath,
            ['--require', file('preload.js'), path.join(__dirname, 'server.js'), '--config', file('config.toml')],
            { cwd: PROJECT_ROOT, encoding: 'utf8', timeout: 60000, env: { ...process.env, PROBE_OUT: file('out.json') } });
        assert.ok(fs.existsSync(file('out.json')), `the portal did not start: ${child.stdout}${child.stderr}`);
        return { seen: JSON.parse(fs.readFileSync(file('out.json'), 'utf8')), exitCode: child.status };
    } finally {
        fs.rmSync(tmpDir, { recursive: true, force: true });
    }
}

test('the health checks start once the portal is loaded, and have a result when it starts listening', () => {
    const { seen } = runServer(NOTE_START_AND_LISTEN);
    assert.equal(seen.loadedAtStart, true);
    assert.deepEqual(seen.resultAtListen?.checks, { database: { status: 'up' } });
});

test('a portal that is stopped before it listens does not start listening', () => {
    assert.deepEqual(runServer(STOP_DURING_FIRST_CHECK), { seen: { listened: false }, exitCode: 0 });
});
