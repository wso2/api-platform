
/*
 * Copyright (c) 2024, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
const { applyAudit } = require('./dtoUtils');
const PlanPricing = require('./planPricingDto');

class SubscriptionPlan {
    constructor(subscriptionPlan, audit) {
        this.id = subscriptionPlan.handle;
        this.displayName = subscriptionPlan.display_name;
        this.description = subscriptionPlan.description;
        this.refId = subscriptionPlan.ref_id;
        this.orgId = subscriptionPlan.org_uuid;
        this.limits = (subscriptionPlan.limits || []).map(l => ({
            limitType:  l.limit_type,
            timeUnit:   l.time_unit ?? null,
            timeAmount: l.time_amount,
            limitCount: Number.isSafeInteger(Number(l.limit_count)) ? Number(l.limit_count) : String(l.limit_count),
        }));
        this.conditions = (subscriptionPlan.conditions || []).map(c => ({ id: c.id, type: c.type, params: c.params }));
        // A plan is paid when it has pricing; `pricing` is absent from rows that were not
        // fetched with it, and those read as free.
        this.paid = Boolean(subscriptionPlan.pricing);
        if (subscriptionPlan.pricing) {
            this.pricing = new PlanPricing(subscriptionPlan.pricing);
        }
        // A deprecated plan is kept for its subscriptions, read-only, and is not offered for new ones.
        this.deprecated = Boolean(subscriptionPlan.deprecated_at);
        if (subscriptionPlan.deprecated_at) {
            this.deprecatedAt = new Date(subscriptionPlan.deprecated_at).toISOString();
        }
        applyAudit(this, audit);
    }
}

module.exports = SubscriptionPlan;