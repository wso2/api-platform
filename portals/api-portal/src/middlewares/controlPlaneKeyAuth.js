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
 * Control plane keys (docs/administer/control-plane-keys.md): a SharedKey call whose key
 * is not the instance key in config.toml is looked up among the keys organization
 * admins created (any key of any group; during a rotation both keys of a group work). The key's group is the only thing that decides the organization: no
 * header or body can move the call to another one.
 *
 * The principal is a shared-key service identity like the instance key (same mode,
 * so the per-operation scope check, CSRF exemption and echo suppression treat both
 * alike) and the same role, platform-api-system: a control plane key may do what the
 * instance key may, in its own organization.
 */

const sharedKeyAuth = require('./sharedKeyAuth');
const controlPlaneKeyDao = require('../dao/controlPlaneKeyDao');
const portalAccessKeys = require('../utils/portalAccessKeys');
const logger = require('../config/logger');
const { CONTROL_PLANE_KEY_ACTOR_PREFIX } = require('./auditLogger');

/**
 * Looks the request's SharedKey up among the control plane keys.
 * Returns null when no key matches, or when Portal Access Keys are off or their tables
 * are missing (src/utils/portalAccessKeys.js): only the instance key works then, as
 * before the feature. { orgId, auth } when one matches. Throws when the lookup itself
 * fails, so the caller can fail closed.
 */
async function authenticate(req) {
    const parsed = sharedKeyAuth.parseAuthorizationScheme(req?.headers?.authorization);
    if (!parsed || parsed.scheme !== sharedKeyAuth.SHARED_KEY_SCHEME || !parsed.value) return null;
    if (!(await portalAccessKeys.isAvailable())) return null;

    const key = await controlPlaneKeyDao.findByRawKey(parsed.value);
    if (!key) return null;

    const auth = sharedKeyAuth.synthesiseSharedKeyPrincipal();
    auth.controlPlaneKeyId = key.uuid;
    auth.controlPlaneKeyGroupId = key.group_uuid;
    auth.rawSub = `${CONTROL_PLANE_KEY_ACTOR_PREFIX}${key.group_uuid}`; // as the audit actor (auditLogger.auditActor)
    return { orgId: key.org_uuid, auth, key };
}

/**
 * Records that an accepted key was used (its Last used). Called only once the call is
 * let through, so a refused key's Last used doesn't move. Not awaited.
 */
function recordUse(key) {
    controlPlaneKeyDao.touchLastUsed(key).catch((err) => {
        logger.warn('Could not record control plane key use', { keyId: key.uuid, error: err.message });
    });
}

module.exports = { authenticate, recordUse };
