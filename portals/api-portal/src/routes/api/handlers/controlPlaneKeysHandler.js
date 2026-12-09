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

/*
 * Tag: Portal Access Keys
 */
const controlPlaneKeyService = require('../../../services/controlPlaneKeyService');
const { compose } = require('./compose');
const { requireCsrfForMutatingApi } = require('../../../middlewares/csrfProtection');
const { SHARED_KEY_AUTH_MODE } = require('../../../middlewares/sharedKeyAuth');
const util = require('../../../utils/util');

/*
 * Keys are never managed with a shared key: a SharedKey caller (the instance key or a
 * Portal Access Key) is refused here whatever the scope check says, so a leaked key can't
 * mint itself a replacement that outlives its revocation (scope checks are skipped when
 * auth.authorization.enabled is false). Other callers need dp:control_plane_key:manage,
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
 * The mirror image: only a control plane (a SharedKey caller, with a Portal Access
 * Key or the instance key) may check its connection. A browser session or OAuth token is a
 * person, not a control plane, and gets 403.
 */
function requireSharedKeyCaller(req, res, next) {
    if (req.auth?.mode !== SHARED_KEY_AUTH_MODE) {
        return util.sendError(res, 403, 'Only a control plane (SharedKey) caller may call this operation.');
    }
    return next();
}

module.exports = {
    checkControlPlaneConnection: compose(requireSharedKeyCaller, controlPlaneKeyService.checkControlPlaneConnection),
    createControlPlaneKeyGroup: compose(refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        controlPlaneKeyService.createControlPlaneKeyGroup),
    getControlPlaneKeyGroups: compose(refuseSharedKeyCaller, requireAdminSession,
        controlPlaneKeyService.getControlPlaneKeyGroups),
    getControlPlaneKeyGroup: compose(refuseSharedKeyCaller, requireAdminSession,
        controlPlaneKeyService.getControlPlaneKeyGroup),
    deleteControlPlaneKeyGroup: compose(refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        controlPlaneKeyService.deleteControlPlaneKeyGroup),
    addControlPlaneKey: compose(refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        controlPlaneKeyService.addControlPlaneKey),
    deleteControlPlaneKey: compose(refuseSharedKeyCaller, requireAdminSession, requireCsrfForMutatingApi,
        controlPlaneKeyService.deleteControlPlaneKey),
    refuseSharedKeyCaller,
    requireAdminSession,
    requireSharedKeyCaller,
};
