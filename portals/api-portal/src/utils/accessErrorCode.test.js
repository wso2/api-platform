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

const test = require('node:test');
const assert = require('node:assert');

const { setAccessErrorCode, accessErrorCodeOf } = require('./accessErrorCode');

test('keeps the last code set for the response', () => {
    const res = { locals: {} };
    setAccessErrorCode(res, 'KEY_MANAGER_UNAVAILABLE');
    setAccessErrorCode(res, 'BILLING_KEY_INVALID');
    assert.equal(accessErrorCodeOf(res), 'BILLING_KEY_INVALID');
});

test('ignores anything that is not a code, so no free text reaches the log', () => {
    for (const value of ['connect ECONNREFUSED 10.0.0.5:443', 'lower_case', '', 'A'.repeat(65), 42, null, undefined]) {
        const res = { locals: {} };
        setAccessErrorCode(res, value);
        assert.equal(accessErrorCodeOf(res), undefined, `accepted ${String(value)}`);
    }
    // Positive control.
    const res = { locals: {} };
    setAccessErrorCode(res, 'IDP_LOGIN_REJECTED');
    assert.equal(accessErrorCodeOf(res), 'IDP_LOGIN_REJECTED');
});

test('tolerates a response without locals', () => {
    assert.doesNotThrow(() => setAccessErrorCode({}, 'THEME_INVALID'));
    assert.equal(accessErrorCodeOf(undefined), undefined);
});
