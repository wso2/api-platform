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

const subscriptionPlanDao = require('../dao/subscriptionPlanDao');
const { ValidationError } = require('../utils/errors/customErrors');

/**
 * Resolves the `subscriptionPlans` of an API payload to plan UUID mappings.
 *
 * Entries are matched on the plan's `id` (its handle), never its display name; plans
 * created in the UI get a generated UUID as their id. Every entry is checked before
 * failing so the client sees all unknown ids at once, not just the first.
 *
 * @throws {ValidationError} when the value is not an array, an entry has no usable id,
 *         or any referenced plan does not exist.
 */
// A plan id comes from the request and is echoed in the error message, which the logger writes out with
// the error's stack. Control characters (a newline in particular) are shown as U+FFFD so an id cannot
// start a line of its own in the log.
function printable(planId) {
    return planId.replace(/[\p{Cc}\u2028\u2029]/gu, '\uFFFD');
}

async function resolveApiSubscriptionPlans(orgId, apiId, apiSubscriptionPlans, t) {
    if (!Array.isArray(apiSubscriptionPlans)) {
        throw new ValidationError("Missing or Invalid fields in the request payload");
    }
    const mappings = [];
    const missing = [];
    const seenIds = new Set();
    for (const plan of apiSubscriptionPlans) {
        const planId = plan?.id;
        if (typeof planId !== 'string' || planId.trim() === '') {
            throw new ValidationError(
                'Each entry in subscriptionPlans must be an object with a non-empty plan id, e.g. {"id": "gold"}'
            );
        }
        if (seenIds.has(planId)) {
            continue;
        }
        seenIds.add(planId);
        const subscriptionPlan = await subscriptionPlanDao.getByName(orgId, planId, t);
        if (!subscriptionPlan) {
            missing.push(printable(planId));
        } else {
            mappings.push({ apiId: apiId, planId: subscriptionPlan.uuid });
        }
    }
    if (missing.length > 0) {
        throw new ValidationError(
            `Subscription plans not found: ${missing.join(', ')}. ` +
            "subscriptionPlans takes plan IDs (not display names); see GET /subscription-plans."
        );
    }
    return mappings;
}

module.exports = { resolveApiSubscriptionPlans };
