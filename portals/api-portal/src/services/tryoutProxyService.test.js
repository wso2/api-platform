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
 * selectAllowedTarget: a try-it target must be a registered endpoint of the API,
 * and must pass the address ranges and network access control.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const destinationGuard = require('../utils/destinationGuard');

const r = (p) => path.resolve(__dirname, p);
// The defaults stand in for a loaded config.toml (the try-it client reads its TLS
// settings from it); each test sets its own tryout section.
const portalConfig = { ...structuredClone(require('../config/configDefaults').DEFAULTS), tryout: {} };
const STUBBED = {
    [r('../config/configLoader.js')]: { config: portalConfig },
    [r('../config/logger.js')]: { info: () => {}, warn: () => {}, error: () => {}, debug: () => {} },
    [r('../dao/organizationDao.js')]: {},
    [r('../dao/apiDao.js')]: {},
    [r('./apiMetadataService.js')]: {},
};
for (const [p, exports] of Object.entries(STUBBED)) {
    require.cache[p] = { id: p, filename: p, loaded: true, exports };
}
const { selectAllowedTarget, resolveAllowedEndpoints, proxyTryout, relayableResponseHeaders } = require('./tryoutProxyService');

function setup(t, tryout, accessControl) {
    portalConfig.tryout = tryout;
    destinationGuard.setAccessControl(destinationGuard.compileAccessControl(accessControl));
    t.after(() => destinationGuard.setAccessControl(null));
}

const refused = (fn) => assert.throws(fn, (err) => err.statusCode === 422);

test('private endpoints stay refused unless allow_private_endpoints is set to true', (t) => {
    const endpoints = ['http://10.0.0.5:8080/pizza'];

    setup(t, {}, { enabled: true });
    refused(() => selectAllowedTarget('http://10.0.0.5:8080/pizza/menu', endpoints)); // unset denies (was fail-open)

    setup(t, { allowPrivateEndpoints: true }, { enabled: true });
    assert.equal(selectAllowedTarget('http://10.0.0.5:8080/pizza/menu', endpoints).hostname, '10.0.0.5');

    setup(t, { allowPrivateEndpoints: true }, { enabled: true, denyPrivateNetworks: true });
    refused(() => selectAllowedTarget('http://10.0.0.5:8080/pizza/menu', endpoints)); // access control tightens
});

test('the host rule applies on top of the registered-endpoint check', (t) => {
    const endpoints = ['https://gw.example.com/pizza', 'https://gw.internal.example/pizza'];
    setup(t, {}, { enabled: true, mode: 'deny', hostnames: ['[a-z.]+\\.internal\\.example'] });

    assert.equal(selectAllowedTarget('https://gw.example.com/pizza/menu', endpoints).hostname, 'gw.example.com');
    refused(() => selectAllowedTarget('https://gw.internal.example/pizza/menu', endpoints));
});

test('the metadata address is refused whatever the configuration', (t) => {
    setup(t, { allowPrivateEndpoints: true }, { enabled: false });
    refused(() => selectAllowedTarget('http://169.254.169.254/latest', ['http://169.254.169.254/']));
});

// A try-it target is connected to directly, so an HTTP(S)_PROXY from the environment
// cannot carry it past the guarded lookup (which would then check the proxy's address).
test('the try-it client is not routed through an environment proxy', async (t) => {
    const http = require('node:http');
    const listen = (body, onRequest = () => {}) => new Promise((resolve) => {
        const server = http.createServer((req, res) => { onRequest(req); res.end(body); });
        server.listen(0, '127.0.0.1', () => resolve(server.address().port));
        t.after(() => server.close());
    });
    let proxied = 0;
    const proxyPort = await listen('via proxy', () => { proxied += 1; });
    const targetPort = await listen('direct');
    const saved = { HTTP_PROXY: process.env.HTTP_PROXY, NO_PROXY: process.env.NO_PROXY, no_proxy: process.env.no_proxy };
    delete process.env.NO_PROXY;
    delete process.env.no_proxy;
    process.env.HTTP_PROXY = `http://127.0.0.1:${proxyPort}`;
    t.after(() => {
        for (const [name, value] of Object.entries(saved)) {
            if (value === undefined) delete process.env[name];
            else process.env[name] = value;
        }
    });
    setup(t, { allowPrivateEndpoints: true }, { enabled: false });

    const { getClient } = require('./tryoutProxyService');
    const res = await getClient().get(`http://localhost:${targetPort}/`);
    assert.equal(Buffer.from(res.data).toString(), 'direct');
    assert.equal(proxied, 0, 'the try-it request went to the proxy');
});

test('upstream responses do not replace the portal\'s own response headers', () => {
    const relayed = relayableResponseHeaders({
        'Content-Type': 'application/json',
        'Strict-Transport-Security': 'max-age=0',
        'Referrer-Policy': 'unsafe-url',
        'X-Frame-Options': 'ALLOWALL',
        'X-Request-Id': 'abc',
    });
    assert.deepEqual(relayed, { 'Content-Type': 'application/json', 'X-Request-Id': 'abc' });
});

/*
 * The allowlist is resolved within the view named by the URL, like the spec page: an
 * API the view does not include (or that is not published) has no endpoints, so the
 * proxy refuses it on the existing 422 path before any outbound call.
 */
function catalogue(t) {
    const orgDao = STUBBED[r('../dao/organizationDao.js')];
    const apiDao = STUBBED[r('../dao/apiDao.js')];
    const apiMetadataService = STUBBED[r('./apiMetadataService.js')];
    const metadataLookups = [];
    orgDao.getId = async () => 'org-1';
    // The org-wide lookup ignores the view; only the view-aware one may be used.
    apiDao.getId = async (_orgId, handle) => (handle === 'pizza' ? 'uuid-pizza' : undefined);
    apiDao.getIdInView = async (_orgId, handle, viewName) =>
        (handle === 'pizza' && viewName === 'default' ? 'uuid-pizza' : undefined);
    apiMetadataService.getMetadataFromDB = async (_orgId, apiId) => {
        metadataLookups.push(apiId);
        return { endPoints: { productionURL: 'https://gw.example.com/pizza', sandboxURL: '' } };
    };
    t.after(() => {
        for (const stubbed of [orgDao, apiDao, apiMetadataService]) {
            for (const key of Object.keys(stubbed)) delete stubbed[key];
        }
    });
    return metadataLookups;
}

test('the endpoints of an API in the view are allowed', async (t) => {
    const metadataLookups = catalogue(t);
    assert.deepEqual(await resolveAllowedEndpoints('acme', 'pizza', 'default'), ['https://gw.example.com/pizza']);
    assert.deepEqual(metadataLookups, ['uuid-pizza']);
});

test('an API the view does not include has no allowed endpoints', async (t) => {
    const metadataLookups = catalogue(t);
    assert.deepEqual(await resolveAllowedEndpoints('acme', 'pizza', 'partner'), []);
    assert.deepEqual(metadataLookups, []);
});

test('a try-it call through a view that does not include the API is refused with 422', async (t) => {
    const metadataLookups = catalogue(t);
    setup(t, {}, { enabled: false });
    await assert.rejects(
        proxyTryout({
            orgName: 'acme', viewName: 'partner', apiHandle: 'pizza',
            rawTarget: 'https://gw.example.com/pizza/menu', method: 'GET', headers: {},
        }),
        (err) => err.statusCode === 422,
    );
    assert.deepEqual(metadataLookups, []);
});
