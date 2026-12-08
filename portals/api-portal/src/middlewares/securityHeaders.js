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

// One year, the usual value for HSTS.
const HSTS_VALUE = 'max-age=31536000';

/**
 * Standard response headers for every portal response.
 * - X-Content-Type-Options: the browser keeps the declared content type.
 * - Referrer-Policy: other sites get only the portal's origin, never a full URL.
 * - X-Frame-Options: only the portal's own pages can frame it.
 * - Strict-Transport-Security: only on HTTPS requests (req.secure follows the trusted
 *   proxy's X-Forwarded-Proto), so a plain-HTTP local run is not pinned to HTTPS.
 * Routes that need a stricter value (theme SVG assets) set it later and win.
 */
function securityHeaders(req, res, next) {
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.setHeader('Referrer-Policy', 'strict-origin-when-cross-origin');
    res.setHeader('X-Frame-Options', 'SAMEORIGIN');
    if (req.secure) {
        res.setHeader('Strict-Transport-Security', HSTS_VALUE);
    }
    next();
}

module.exports = { securityHeaders, HSTS_VALUE };
