/*
 * Copyright (c) 2025, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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

const logger = require('../config/logger');
const auditDao = require('../dao/auditDao');
const util = require('../utils/util');
const constants = require('../utils/constants');
const { SENSITIVE_FIELDS, redactObject, redactQuery, redactUrl, sessionRef } = require('../utils/logRedaction');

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
                userId: req.user ? (req.user[constants.USER_ID] || 'unknown') : 'anonymous',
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
    auditMiddleware,
    logUserAction
};
