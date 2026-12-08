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
 * The audit line records the client address Express derives under the app's 'trust proxy'
 * setting, so a caller cannot choose it by sending X-Forwarded-For. The audit logger's own
 * logger and database are replaced, so the test reads the entry it writes.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');
const express = require('express');

const stub = (relative, exports) => {
    const file = path.resolve(__dirname, relative);
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
let entries = [];
stub('../config/logger.js', { audit: (message, entry) => entries.push(entry) });
stub('../dao/auditDao.js', { record: async () => {} });
stub('../utils/util.js', { resolveActor: () => 'user-1' });

const { auditMiddleware } = require('./auditLogger');

/**
 * Starts an app with the audit middleware in front of a single route and records the
 * audit entries it writes.
 */
async function start({ trustProxy = false } = {}) {
    entries = [];
    const app = express();
    app.set('trust proxy', trustProxy);
    app.use(auditMiddleware());
    app.get('/ping', (req, res) => res.status(200).end('ok'));
    const server = await new Promise((resolve) => {
        const s = app.listen(0, '127.0.0.1', () => resolve(s));
    });
    const base = `http://127.0.0.1:${server.address().port}`;
    const close = () => new Promise((resolve) => server.close(resolve));
    return { base, entries: () => entries, close };
}

test('records the socket address when there is no trusted proxy', async (t) => {
    const app = await start();
    t.after(app.close);
    const res = await fetch(`${app.base}/ping`);
    assert.equal(res.status, 200);
    assert.equal(app.entries().length, 1);
    assert.equal(app.entries()[0].ip, '127.0.0.1');
});

test('ignores a forged X-Forwarded-For when no proxy is trusted', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}/ping`, {
        headers: { 'X-Forwarded-For': '203.0.113.7', 'X-Real-IP': '203.0.113.8' },
    });
    assert.equal(app.entries().length, 1);
    assert.equal(app.entries()[0].ip, '127.0.0.1');
});

test('takes the client address from the trusted hop only', async (t) => {
    const app = await start({ trustProxy: 1 });
    t.after(app.close);
    // The client forged the first entry; the trusted proxy appended the real one.
    await fetch(`${app.base}/ping`, { headers: { 'X-Forwarded-For': '203.0.113.7, 198.51.100.4' } });
    assert.equal(app.entries().length, 1);
    assert.equal(app.entries()[0].ip, '198.51.100.4');
});
