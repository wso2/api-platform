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
 * When the caller's subject cannot be resolved to its user reference, the request is refused
 * with a 503 rather than run under a fallback identity (the raw sub, or the shared SYSTEM
 * actor), which would act as, and record writes against, the wrong owner. Covers every
 * authResolver branch that resolves a user and the page routes' ensureAuthenticated. The
 * user-reference DAO is replaced by one that fails on demand; the other collaborators by
 * minimal versions, so no configuration or database is needed.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');
const constants = require('../utils/constants');

const stub = (relative, exports) => {
    const file = path.resolve(__dirname, relative);
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};

const PORTAL_ID = 'portal-a';
const config = { auth: { mode: 'local', local: { publicKeyPath: '/unused' }, claimMappings: { organization: 'org' }, idp: {} } };
let lookupFails = false;

stub('../config/configLoader.js', { config });
stub('../config/logger.js', { info() {}, warn() {}, error() {}, debug() {} });
stub('../dao/userIdpReferenceDao.js', {
    normalizeDisplayName: (name) => name || undefined,
    resolveReference: async (sub) => {
        if (lookupFails) throw new Error('database unavailable');
        return { uuid: `uuid-${sub}`, displayNameSaved: false };
    },
});
stub('../dao/userOrganizationMappingDao.js', { ensureMapping: async () => {} });
stub('../dao/organizationDao.js', { getId: async () => 'org-uuid', get: async () => undefined });
stub('../utils/orgContext.js', {
    getPortalId: () => PORTAL_ID,
    getHandle: () => 'default',
    getOrgUuid: async () => 'org-uuid',
    isPinnedOrg: async () => true,
    isMultiOrganizationEnabled: () => false,
    orgNameClaims: () => undefined,
});
stub('../utils/orgIssuer.js', { matchOrgIssuer: () => null });
stub('../utils/jwksResolver.js', { getJwksResolver: () => null });
stub('../utils/platformJwt.js', {
    decodePlatformJwtClaims: () => ({ scopes: [] }),
    verifyPlatformJwtClaims: async () => ({ scopes: [] }),
});
stub('../utils/tokenUtil.js', {
    accessTokenPresent: (req) => req.user?.[constants.ACCESS_TOKEN]
        || (req.headers?.authorization || '').replace(/^Bearer /, '') || null,
    refreshAccessToken: async () => { throw new Error('unused'); },
    verifyWithCertificate: async () => ({ valid: true, scopes: '' }),
    resolveOrgIdp: () => ({ certificate: 'stub' }),
});
stub('./authorization.js', {
    effectiveScopes: (scopes) => scopes,
    isAuthorizationEnabled: () => true,
    isRoleMode: () => false,
    portalRoles: () => ({ admin: 'admin', subscriber: 'subscriber' }),
    isPageRoleValidationEnabled: () => false,
});
stub('./sharedKeyAuth.js', { tryAuthenticate: () => ({ matched: false }), SHARED_KEY_AUTH_MODE: 'shared-key' });
stub('../utils/sessionCookies.js', { clearPortalCookies() {} });
stub('../utils/util.js', { validateRequestParameters: () => [], handleError: () => { throw new Error('unused'); } });

const { authResolver } = require('./authMiddleware');
const { ensureAuthenticated } = require('./ensureAuthenticated');

/** An unsigned JWT carrying `claims` — the stubs above stand in for signature checks. */
function token(claims) {
    const part = (o) => Buffer.from(JSON.stringify(o)).toString('base64url');
    return `${part({ alg: 'none' })}.${part(claims)}.`;
}

function session(user) {
    return {
        headers: {},
        params: {},
        originalUrl: '/api-portal/default/views/default/apis',
        session: { portalId: PORTAL_ID },
        isAuthenticated: () => true,
        user,
    };
}

/** Runs a middleware and returns the error it passed to next (null for none). */
function run(middleware, req) {
    return new Promise((resolve, reject) => {
        Promise.resolve(middleware(req, {}, (err) => resolve(err || null))).catch(reject);
    });
}

function withLookup(t, { fails, mode }) {
    lookupFails = fails;
    config.auth.mode = mode;
    t.after(() => { lookupFails = false; config.auth.mode = 'local'; });
}

const assertUnavailable = (err) => {
    assert.ok(err, 'the request is refused');
    assert.equal(err.status, 503);
    assert.equal(err.message, 'User identity unavailable');
};

test('a local-auth session is refused when its user cannot be resolved', async (t) => {
    withLookup(t, { fails: true, mode: 'local' });
    const req = session({ isLocalAuth: true, sub: 'local-1', [constants.ROLES.ORGANIZATION_CLAIM]: 'default' });
    assertUnavailable(await run(authResolver, req));
    assert.equal(req.auth, undefined);
});

test('an IdP session is refused rather than run as its raw sub', async (t) => {
    withLookup(t, { fails: true, mode: 'idp' });
    const req = session({ sub: 'idp-1', grantedScopes: [], [constants.ROLES.ORGANIZATION_CLAIM]: 'default' });
    assertUnavailable(await run(authResolver, req));
    assert.equal(req.auth, undefined);
});

test('a bearer caller without a session is refused rather than run as SYSTEM', async (t) => {
    withLookup(t, { fails: true, mode: 'local' });
    const req = { headers: { authorization: `Bearer ${token({ sub: 'bearer-1', org_handle: 'default' })}` } };
    assertUnavailable(await run(authResolver, req));
    assert.equal(req.auth, undefined);
});

test('a resolved user, or a token with no subject, proceeds as before', async (t) => {
    withLookup(t, { fails: false, mode: 'local' });
    const resolved = { headers: { authorization: `Bearer ${token({ sub: 'bearer-2', org_handle: 'default' })}` } };
    assert.equal(await run(authResolver, resolved), null);
    assert.equal(resolved.auth.userId, 'uuid-bearer-2');

    lookupFails = true;
    const subjectless = { headers: { authorization: `Bearer ${token({ org_handle: 'default' })}` } };
    assert.equal(await run(authResolver, subjectless), null);
    assert.equal(subjectless.auth.userId, undefined);
});

test('a page request from a local-auth session is refused when its user cannot be resolved', async (t) => {
    withLookup(t, { fails: true, mode: 'local' });
    assertUnavailable(await run(ensureAuthenticated, session({ isLocalAuth: true, sub: 'page-1' })));
});

test('a page request from an IdP session is refused when its user cannot be resolved', async (t) => {
    withLookup(t, { fails: true, mode: 'idp' });
    const req = session({ sub: 'page-2', [constants.ACCESS_TOKEN]: token({ sub: 'page-2' }) });
    assertUnavailable(await run(ensureAuthenticated, req));
});
