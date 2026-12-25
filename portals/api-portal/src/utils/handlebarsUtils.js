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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

'use strict';

/** Keys getValue does not look up. */
const NON_DATA_KEYS = new Set(['__proto__', 'constructor', 'prototype']);

/**
 * The getValue helper: the value of an object's own property, or undefined.
 *
 * @param {*} obj The value to read from.
 * @param {string} key The property name.
 * @returns {*} The own property's value, or undefined.
 */
function ownValue(obj, key) {
    if (obj === null || obj === undefined || typeof key !== 'string' || NON_DATA_KEYS.has(key)) {
        return undefined;
    }
    return Object.prototype.hasOwnProperty.call(obj, key) ? obj[key] : undefined;
}

module.exports = { ownValue };
