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

/*
 * Tag: Portal Access Keys
 */
const portalAccessKeyService = require('../../../services/portalAccessKeyService');
const { compose } = require('./compose');
const { requireCsrfForMutatingApi } = require('../../../middlewares/csrfProtection');
const { SHARED_KEY_AUTH_MODE } = require('../../../middlewares/sharedKeyAuth');
const util = require('../../../utils/util');
const portalAccessKeys = require('../../../utils/portalAccessKeys');

/*
 * Keys are never managed with a shared key: a SharedKey caller (the instance key or a
 * Portal Access Key) is refused here whatever the scope check says, so a leaked key can't
 * mint itself a replacement that outlives its revocation (scope checks are skipped when
 * auth.authorization.enabled is false). Other callers need dp:portal_access_key:manage,
 * which the shipped role mappings give only to the organization admin roles.
 */
function refuseSharedKeyCaller(req, res, next) {
    if (req.auth?.mode === SHARED_KEY_AUTH_MODE) {
        return util.sendError(res, 403, 'Portal Access Keys can only be managed by an organization admin, not with a shared key.');
    }
    return next();
}

/*
 * A browser session must belong to an organization admin, as for the Settings page that
 * shows these keys (settingsRoute.js requireAdmin). The operation's scope check alone isn't
 * enough here: in scope mode a session's operations are not scope-checked
 * (authMiddleware: preauthorized), and a key outlives the session that made it. Tokens
 * (API clients) are checked by their scopes as usual.
 */
function requireAdminSession(req, res, next) {
    const isSession = typeof req.isAuthenticated === 'function' && req.isAuthenticated() && req.user;
    if (isSession && !req.user.isAdmin) {
        return util.sendError(res, 403, 'Portal Access Keys can only be managed by an organization admin.');
    }
    return next();
}

/*
 * These routes exist only while Portal Access Keys are available (switch on and
 * tables present, src/utils/portalAccessKeys.js); otherwise 404, as for an artifact type
 * the portal doesn't serve.
 */
async function requirePortalAccessKeys(req, res, next) {
    if (!(await portalAccessKeys.isAvailable())) {
        return util.sendError(res, 404, 'Not Found');
    }
    return next();
}

module.exports = {
    createPortalAccessKey: compose(requirePortalAccessKeys, refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        portalAccessKeyService.createPortalAccessKey),
    getPortalAccessKeys: compose(requirePortalAccessKeys, refuseSharedKeyCaller, requireAdminSession,
        portalAccessKeyService.getPortalAccessKeys),
    getPortalAccessKey: compose(requirePortalAccessKeys, refuseSharedKeyCaller, requireAdminSession,
        portalAccessKeyService.getPortalAccessKey),
    deletePortalAccessKey: compose(requirePortalAccessKeys, refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        portalAccessKeyService.deletePortalAccessKey),
    rotatePortalAccessKey: compose(requirePortalAccessKeys, refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        portalAccessKeyService.rotatePortalAccessKey),
    removeKeyFromPortalAccessKey: compose(requirePortalAccessKeys, refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        portalAccessKeyService.removeKeyFromPortalAccessKey),
    refuseSharedKeyCaller,
    requireAdminSession,
    requirePortalAccessKeys,
};
