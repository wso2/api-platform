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
 * A bearer token issued in local-auth mode always leaves authResolver with an organization:
 * the one its org_handle names, if that is this portal's, or else the configured one — never
 * none, which would let tenant-scoped queries run unscoped. The organization lookups and the
 * signature check are replaced by minimal versions, so no configuration or database is needed.
 */

const test = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path');

const stub = (relative, exports) => {
    const file = path.resolve(__dirname, relative);
    require.cache[file] = { id: file, filename: file, loaded: true, exports };
};

const CONFIGURED_ORG = 'org-configured';
const ORGS_BY_HANDLE = { default: CONFIGURED_ORG, other: 'org-other' };

stub('../config/configLoader.js', { config: { auth: { mode: 'local', local: { publicKeyPath: '/unused' } } } });
stub('../config/logger.js', { info() {}, warn() {}, error() {}, debug() {} });
stub('../dao/userIdpReferenceDao.js', {
    normalizeDisplayName: (name) => name || undefined,
    resolveReference: async (sub) => ({ uuid: `uuid-${sub}`, displayNameSaved: false }),
});
stub('../dao/userOrganizationMappingDao.js', { ensureMapping: async () => {} });
stub('../dao/organizationDao.js', { getId: async (handle) => ORGS_BY_HANDLE[handle] });
stub('../utils/orgContext.js', {
    getPortalId: () => 'portal-a',
    getHandle: () => 'default',
    getOrgUuid: async () => CONFIGURED_ORG,
    isPinnedOrg: async (uuid) => uuid === CONFIGURED_ORG,
    isMultiOrganizationEnabled: () => false,
});
stub('../utils/orgIssuer.js', { matchOrgIssuer: () => null });
stub('../utils/jwksResolver.js', { getJwksResolver: () => null });
stub('../utils/platformJwt.js', {
    decodePlatformJwtClaims: () => ({ scopes: [] }),
    verifyPlatformJwtClaims: async () => ({ scopes: [] }),
});
stub('../utils/tokenUtil.js', {
    accessTokenPresent: (req) => (req.headers.authorization || '').replace(/^Bearer /, '') || null,
    refreshAccessToken: async () => { throw new Error('unused'); },
    verifyWithCertificate: async () => { throw new Error('unused'); },
    resolveOrgIdp: () => ({}),
});
stub('./authorization.js', {
    effectiveScopes: (scopes) => scopes,
    isAuthorizationEnabled: () => true,
    isRoleMode: () => false,
});
stub('./sharedKeyAuth.js', { tryAuthenticate: () => ({ matched: false }), SHARED_KEY_AUTH_MODE: 'shared-key' });

const { authResolver } = require('./authMiddleware');

/** A bearer request with an unsigned JWT carrying `claims` — the stubs stand in for the signature check. */
function bearer(claims) {
    const part = (o) => Buffer.from(JSON.stringify(o)).toString('base64url');
    return { headers: { authorization: `Bearer ${part({ alg: 'none' })}.${part(claims)}.` } };
}

/** Runs authResolver and returns the error it passed to next (null for none). */
function resolve(req) {
    return new Promise((done, fail) => {
        Promise.resolve(authResolver(req, {}, (err) => done(err || null))).catch(fail);
    });
}

test('a local token without org_handle is scoped to the configured organization', async () => {
    const req = bearer({ sub: 'user-1' });
    assert.equal(await resolve(req), null);
    assert.equal(req.orgId, CONFIGURED_ORG);
    assert.equal(req.auth.userId, 'uuid-user-1');
});

test('a local token naming this organization is scoped to it', async () => {
    const req = bearer({ sub: 'user-2', org_handle: 'default' });
    assert.equal(await resolve(req), null);
    assert.equal(req.orgId, CONFIGURED_ORG);
});

test('a local token naming another organization is still refused', async () => {
    const req = bearer({ sub: 'user-3', org_handle: 'other' });
    const err = await resolve(req);
    assert.equal(err?.status, 403);
    assert.equal(req.orgId, undefined);
    assert.equal(req.auth, undefined);
});
