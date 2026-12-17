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

const { config } = require('../config/configLoader');

/**
 * Whether Portal Access Keys (docs/administer/portal-access-keys.md) are on: the one place
 * every caller asks (the SharedKey lookup, the key routes, the Settings panel). Always off in
 * design mode: it has no database to keep keys in, and a wrong SharedKey then gets 401, not a
 * failed lookup's 500.
 */
function isEnabled() {
    return config.portalAccessKeys?.enabled === true && !config.designMode?.enabled;
}

module.exports = { isEnabled };
