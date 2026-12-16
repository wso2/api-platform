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

/**
 * The reason a request failed, for the access log line.
 *
 * A handler that knows why a request failed for a reason the portal's operator can act on (the
 * identity provider refused a sign-in, a key manager refused a call, an uploaded theme was
 * rejected) names it here, and the access log middleware writes it on that request's line as
 * `errorCode`. The code is a fixed constant, never text taken from an error or a request, so the
 * line carries no upstream detail, secret or personal data: the detail stays in the handler's own
 * log line.
 *
 * Kept free of other portal modules so anything can require it.
 */

// Upper-case words joined by underscores, as the REST API's own error codes are.
const CODE_PATTERN = /^[A-Z][A-Z0-9_]{0,63}$/;

/**
 * Names why this request failed. A later call replaces an earlier one: the code closest to the
 * response wins. A value that is not a code is ignored, so a mistake here never reaches the log.
 *
 * @param {object} res Express response
 * @param {string} code e.g. 'IDP_LOGIN_REJECTED'
 */
function setAccessErrorCode(res, code) {
    if (!res || !res.locals || typeof code !== 'string' || !CODE_PATTERN.test(code)) return;
    res.locals.accessErrorCode = code;
}

/** @returns {string|undefined} the code set for this request, if any */
function accessErrorCodeOf(res) {
    return res && res.locals ? res.locals.accessErrorCode : undefined;
}

module.exports = { setAccessErrorCode, accessErrorCodeOf };
