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
const { SENSITIVE_FIELDS, redactObject, redactQuery, redactUrl, sessionRef } = require('../utils/logRedaction');

// performed_by / userId of an audit entry made with a portal access key: this prefix + its key group's id.
const CONTROL_PLANE_KEY_ACTOR_PREFIX = 'control-plane-key:';

/**
 * Middleware for audit logging user interactions
 * @param {Object} options - Configuration options for audit logging
 * @param {Array} options.excludePaths - Paths to exclude from audit logging (e.g., health checks)
 * @param {Array} options.sensitiveFields - Fields to redact from the request body, query and URL
 */
function auditMiddleware(options = {}) {
    const { 
        excludePaths = ['/health', '/ready', '/metrics', '/favicon.ico'],
        sensitiveFields = SENSITIVE_FIELDS
    } = options;

    return (req, res, next) => {
        const startTime = Date.now();
        
        // Skip audit logging for excluded paths
        if (excludePaths.some(path => req.path.startsWith(path))) {
            return next();
        }

        // Capture original end method
        const originalEnd = res.end;
        
        // Override res.end to capture response data
        res.end = function(chunk, encoding) {
            const endTime = Date.now();
            const duration = endTime - startTime;
            
            // Redact sensitive information from the request body, the query and the URL (an OAuth
            // sign-in callback carries its authorization code in the query).
            const sanitizedBody = redactObject(req.body || {}, sensitiveFields);

            // Create and log audit log entry
            const auditEntry = {
                userId: auditActor(req, req.user ? (req.user[constants.USER_ID] || 'unknown') : 'anonymous'),
                ...controlPlaneKeyFields(req),
                sessionId: sessionRef(req.sessionID),
                ip: getClientIP(req),
                requestBody: Object.keys(sanitizedBody).length > 0 ? sanitizedBody : "",
                queryParams: Object.keys(req.query || {}).length > 0 ? redactQuery(req.query, sensitiveFields) : "",
            };
            logger.audit(`${req.method} ${redactUrl(req.originalUrl || req.url, sensitiveFields)} - ${res.statusCode} - ${duration}ms`,
                auditEntry);
            
            // Call original end method
            originalEnd.call(this, chunk, encoding);
        };
        next();
    };
}

/**
 * Get client IP address. Uses req.ip, which Express derives from X-Forwarded-For only as far as
 * the 'trust proxy' setting allows, so a caller cannot forge the recorded address by sending the
 * header itself.
 * @param {Object} req - Express request object
 * @returns {string} Client IP address
 */
function getClientIP(req) {
    return req.ip || req.socket?.remoteAddress || 'unknown';
}

/**
 * Who a request acts as, for the audit trail. A call made with a portal access key
 * (a control plane key) is named after its key group, so changes made by different
 * control planes can be told apart; the row's created_by stays the system actor.
 */
function auditActor(req, fallback) {
    const groupId = req?.auth?.controlPlaneKeyGroupId;
    return groupId ? `${CONTROL_PLANE_KEY_ACTOR_PREFIX}${groupId}` : fallback;
}

/** The key's ids, added to audit entries of calls made with a portal access key. */
function controlPlaneKeyFields(req) {
    const auth = req?.auth;
    if (!auth?.controlPlaneKeyGroupId) return {};
    return { controlPlaneKeyGroupId: auth.controlPlaneKeyGroupId, controlPlaneKeyId: auth.controlPlaneKeyId };
}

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
    const userId = auditActor(req, req.user ? (req.user[constants.USER_ID] || 'unknown') : 'anonymous');
    const auditEntry = {
        action: action,
        userId: userId,
        ...controlPlaneKeyFields(req),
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
        auditDao.record(action, resourceUuid, resourceType, auditOrgUuid, auditActor(req, util.resolveActor(req)))
            .catch((err) => logger.warn('Failed to persist audit record', { error: err.message, action }));
    }
}

module.exports = {
    auditMiddleware,
    logUserAction,
    auditActor,
    CONTROL_PLANE_KEY_ACTOR_PREFIX,
};
