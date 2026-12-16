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
 * The access log writes one line per request: the route pattern, never the URL, and nothing the
 * request carries. The middleware's logger is replaced, so the tests read the lines it writes.
 */

const test = require('node:test');
const assert = require('node:assert');
const path = require('node:path');
const express = require('express');

const stub = (relative, exports) => {
    const file = path.resolve(__dirname, relative);
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};
let lines = [];
stub('../config/logger.js', { access: (message, line) => lines.push({ message, line }) });

const { accessLogMiddleware, accessLogMount } = require('./accessLog');
const { setAccessErrorCode } = require('../utils/accessErrorCode');

const BP = '/devportal';

/**
 * A portal-shaped app: the access log at the app level, a base-path router holding a page router
 * and a router mounted on a path with parameters.
 */
async function start({ trustProxy = false, includeClientIp = false, user, auth } = {}) {
    lines = [];
    const app = express();
    app.set('trust proxy', trustProxy);
    app.use(accessLogMiddleware({ excludePaths: ['/health', `${BP}/styles`], includeClientIp }));
    app.use(express.json());
    app.use((req, res, next) => {
        if (user) req.user = user;
        if (auth) req.auth = auth;
        next();
    });
    app.get('/health', (req, res) => res.end('ok'));
    // What the REST API's OpenAPI validator leaves when it refuses a request before any route
    // handler runs: the matched operation's full pattern, and no req.route.
    app.post(`${BP}/api/v0.9/organizations/:orgId/apps`, (req, res, next) => next('route'));
    app.use(`${BP}/api/v0.9`, (req, res) => {
        req.openapi = { expressRoute: `${BP}/api/v0.9/organizations/:orgId/apps` };
        req.route = undefined;
        res.status(400).json({ code: 'COMMON_VALIDATION_ERROR' });
    });

    const portal = express.Router();
    const pages = express.Router();
    const registry = express.Router();
    registry.get('/servers/:serverId', (req, res) => res.json({}));
    pages.get('/:orgName/applications/:appId', (req, res) => res.end('page'));
    pages.post('/:orgName/applications', (req, res) => res.status(201).json({ ok: true }));
    pages.get('/:orgName/sign-in/callback', (req, res) => {
        setAccessErrorCode(res, 'IDP_LOGIN_REJECTED');
        res.status(401).end('refused');
    });
    pages.get('/:orgName/broken/:thing', (req, res, next) => next(new Error('boom')));
    registry.get('/broken', (req, res, next) => next(new Error('boom')));
    pages.get('/:orgName/slow', async (req, res) => {
        await new Promise((resolve) => setTimeout(resolve, 20));
        res.end('done');
    });
    portal.use('/registry/:orgHandle', accessLogMount(`${BP}/registry/:orgHandle`), registry);
    portal.use('/', pages);
    portal.get('/styles/main.css', (req, res) => res.end('css'));
    app.use(BP, portal);
    // The app's central error handler answers errors a route passed on, after Express has
    // left the routers (and restored req.baseUrl).
    app.use((err, req, res, next) => res.status(500).json({ error: 'failed' }));

    const server = await new Promise((resolve) => {
        const s = app.listen(0, '127.0.0.1', () => resolve(s));
    });
    const base = `http://127.0.0.1:${server.address().port}`;
    // The line is written on 'finish', which can follow the client reading the response.
    const settle = () => new Promise((resolve) => setImmediate(resolve));
    const close = () => new Promise((resolve) => server.close(resolve));
    return { base, settle, close };
}

test('writes the route pattern, the status and the duration, not the URL', async (t) => {
    const app = await start();
    t.after(app.close);
    const res = await fetch(`${app.base}${BP}/acme/applications/app-42?code=secret-code&q=x`);
    assert.equal(res.status, 200);
    await app.settle();
    assert.equal(lines.length, 1);
    const { message, line } = lines[0];
    assert.deepStrictEqual(Object.keys(line).sort(), ['durationMs', 'logType', 'method', 'route', 'status']);
    assert.equal(line.logType, 'access');
    assert.equal(line.method, 'GET');
    assert.equal(line.route, `${BP}/:orgName/applications/:appId`);
    assert.equal(line.status, 200);
    assert.ok(Number.isInteger(line.durationMs) && line.durationMs >= 0);
    assert.equal(message, `GET ${BP}/:orgName/applications/:appId 200 ${line.durationMs}ms`);
    const written = JSON.stringify(lines);
    for (const value of ['acme', 'app-42', 'secret-code']) {
        assert.ok(!written.includes(value), `${value} must not reach the access log`);
    }
});

test('never writes the request body', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/applications`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ name: 'Private App', ownerEmail: 'person@example.com' }),
    });
    await app.settle();
    assert.equal(lines.length, 1);
    assert.equal(lines[0].line.status, 201);
    assert.equal(lines[0].line.route, `${BP}/:orgName/applications`);
    const written = JSON.stringify(lines);
    assert.ok(!written.includes('Private App') && !written.includes('person@example.com'));
});

test('logs a router mounted on a path with parameters under its pattern', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}${BP}/registry/acme/servers/s1`);
    await app.settle();
    assert.equal(lines.length, 1);
    assert.equal(lines[0].line.route, `${BP}/registry/:orgHandle/servers/:serverId`);
});

test('writes a null route when nothing matched', async (t) => {
    const app = await start();
    t.after(app.close);
    const res = await fetch(`${app.base}${BP}/no/such/page/here`);
    assert.equal(res.status, 404);
    await app.settle();
    assert.equal(lines.length, 1);
    assert.strictEqual(lines[0].line.route, null);
    assert.equal(lines[0].line.status, 404);
    assert.equal(lines[0].message, 'GET - 404 ' + lines[0].line.durationMs + 'ms');
});

test('times the request to the response being sent', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/slow`);
    await app.settle();
    assert.ok(lines[0].line.durationMs >= 15, `durationMs ${lines[0].line.durationMs}`);
});

test('skips the excluded paths', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}/health`);
    await fetch(`${app.base}${BP}/styles/main.css`);
    // Positive control: a page in the same run is logged.
    await fetch(`${app.base}${BP}/acme/applications/a1`);
    await app.settle();
    assert.equal(lines.length, 1);
    assert.equal(lines[0].line.route, `${BP}/:orgName/applications/:appId`);
});

test('writes the error code a handler named', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/sign-in/callback`);
    await app.settle();
    assert.equal(lines[0].line.status, 401);
    assert.equal(lines[0].line.errorCode, 'IDP_LOGIN_REJECTED');
});

test('writes the identity provider subject of a signed-in user', async (t) => {
    const app = await start({ user: { sub: 'idp-sub-1', displayName: 'Someone', email: 'someone@example.com' } });
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/applications/a1`);
    await app.settle();
    assert.equal(lines[0].line.actorId, 'idp-sub-1');
    const written = JSON.stringify(lines);
    assert.ok(!written.includes('Someone') && !written.includes('someone@example.com'));
});

test('writes the token subject of an API caller, not its internal user id', async (t) => {
    const app = await start({ auth: { mode: 'platform-jwt', userId: 'internal-uuid', rawSub: 'token-sub-1' } });
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/applications/a1`);
    await app.settle();
    assert.equal(lines[0].line.actorId, 'token-sub-1');
    assert.ok(!JSON.stringify(lines).includes('internal-uuid'));
});

test('writes no client address unless asked to', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/applications/a1`);
    await app.settle();
    assert.ok(!('clientIp' in lines[0].line));
});

test('records the socket address when there is no trusted proxy', async (t) => {
    const app = await start({ includeClientIp: true });
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/applications/a1`);
    await app.settle();
    assert.equal(lines[0].line.clientIp, '127.0.0.1');
});

test('ignores a forged X-Forwarded-For when no proxy is trusted', async (t) => {
    const app = await start({ includeClientIp: true });
    t.after(app.close);
    await fetch(`${app.base}${BP}/acme/applications/a1`, {
        headers: { 'X-Forwarded-For': '203.0.113.7', 'X-Real-IP': '203.0.113.8' },
    });
    await app.settle();
    assert.equal(lines[0].line.clientIp, '127.0.0.1');
});

test('takes the client address from the trusted hop only', async (t) => {
    const app = await start({ includeClientIp: true, trustProxy: 1 });
    t.after(app.close);
    // The client forged the first entry; the trusted proxy appended the real one.
    await fetch(`${app.base}${BP}/acme/applications/a1`, { headers: { 'X-Forwarded-For': '203.0.113.7, 198.51.100.4' } });
    await app.settle();
    assert.equal(lines[0].line.clientIp, '198.51.100.4');
});

test('writes the operation pattern of a REST API request the validator refused', async (t) => {
    const app = await start();
    t.after(app.close);
    await fetch(`${app.base}${BP}/api/v0.9/organizations/org-7/apps`, { method: 'POST' });
    await app.settle();
    assert.equal(lines.length, 1);
    assert.equal(lines[0].line.status, 400);
    assert.equal(lines[0].line.route, `${BP}/api/v0.9/organizations/:orgId/apps`);
    assert.ok(!JSON.stringify(lines).includes('org-7'));
});

test('keeps the full route pattern when a route passes an error to the app error handler', async (t) => {
    const app = await start();
    t.after(app.close);
    const res = await fetch(`${app.base}${BP}/acme/broken/b1`);
    assert.equal(res.status, 500);
    await app.settle();
    assert.equal(lines.length, 1);
    assert.equal(lines[0].line.route, `${BP}/:orgName/broken/:thing`);
});

test('keeps a parameter mount\'s pattern when its route passes an error on', async (t) => {
    const app = await start();
    t.after(app.close);
    const res = await fetch(`${app.base}${BP}/registry/acme/broken`);
    assert.equal(res.status, 500);
    await app.settle();
    assert.equal(lines[0].line.route, `${BP}/registry/:orgHandle/broken`);
    assert.ok(!JSON.stringify(lines).includes('acme'));
});
