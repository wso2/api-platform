/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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

const logger = require('../config/logger');
const auditDao = require('../dao/auditDao');
const util = require('../utils/util');
const constants = require('../utils/constants');
const { sessionRef } = require('../utils/logRedaction');

/**
 * Enhanced audit logging for specific actions
 * @param {string} action - Action being performed
 * @param {Object} req - Express request object
 * @param {Object} additionalData - Additional data to include in audit log.
 *   Include `resourceUuid`/`resourceType` to also persist a audit row —
 *   both those and an org uuid (req.orgId, or `orgUuid` for org-lifecycle
 *   actions where req.orgId isn't populated, e.g. creating a brand new org)
 *   are required, mirroring platform-api's audit table, which only tracks
 *   resource-scoped mutations.
 */
function logUserAction(action, req, additionalData = {}) {
    const userId = req.user ? (req.user[constants.USER_ID] || 'unknown') : 'anonymous';
    const auditEntry = {
        action: action,
        userId: userId,
        sessionId: sessionRef(req.sessionID),
        timestamp: new Date().toISOString(),
        ...additionalData
    };
    logger.audit(`USER_ACTION: ${action} - User: ${userId}`, auditEntry);

    // Best-effort DB persistence — never blocks or fails the caller's response,
    // mirroring platform-api's ignored-error `_ = auditRepo.Record(...)` pattern.
    const { resourceUuid, resourceType, orgUuid } = additionalData;
    const auditOrgUuid = orgUuid || req.orgId;
    if (resourceUuid && auditOrgUuid) {
        auditDao.record(action, resourceUuid, resourceType, auditOrgUuid, util.resolveActor(req))
            .catch((err) => logger.warn('Failed to persist audit record', { error: err.message, action }));
    }
}

module.exports = {
    logUserAction
};
