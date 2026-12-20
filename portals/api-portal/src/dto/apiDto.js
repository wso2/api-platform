
/*
 * Copyright (c) 2024-2026, Choreo Labs LLC. (https://choreolabs.com).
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

const constants = require('../utils/constants');
const { applyAudit } = require('./dtoUtils');
const { parseJsonColumn } = require('../db/rows');
const { publicAgentView } = require('../services/agentIntake');

class APIDTO {
    constructor(api, audit) {
        this.id = api.handle;
        this.refId = api.ref_id;
        this.dataSource = api.DATA_SOURCE;
        const info = new APIInfo(api);
        Object.assign(this, info);
        if (info.agentCardSkills) {
            // Object.assign skips the non-enumerable field, so carry it over the same way.
            Object.defineProperty(this, 'agentCardSkills', { value: info.agentCardSkills, enumerable: false });
        }
        this.endPoints = new Endpoints(api);

        if (api.subscription_plans) {
            this.subscriptionPlans = api.subscription_plans.map(plan => new APISubscriptionPlan(plan));
        }

        applyAudit(this, audit);
    }

    setResponseData(data) {
        this.data = data;
    }

    getResponseData() {
        return this.data;
    }
}

class APIInfo {
    constructor(apiInfo) {
        this.name = apiInfo.name;
        this.title = apiInfo.metadata_search?.title || null;
        this.remotes = apiInfo.metadata_search?.remotes || [];
        this.version = apiInfo.version;
        this.description = apiInfo.description;
        this.type = apiInfo.type;
        this.status = apiInfo.status;
        this.agentVisibility = apiInfo.agent_visibility || 'VISIBLE';
        if (apiInfo.addedLabels) {
            this.addedLabels = apiInfo.addedLabels;
        }
        if (apiInfo.removedLabels) {
            this.removedLabels = apiInfo.removedLabels;
        }
        if (apiInfo.business_owner || apiInfo.technical_owner
            || apiInfo.business_owner_email || apiInfo.technical_owner_email) {
            this.owners = new Owner(apiInfo);
        }
        if (apiInfo.api_contents) {
            const images = apiInfo.api_contents.filter(content => content.type === constants.DOC_TYPES.IMAGES);
            this.apiImageMetadata = getAPIImages(images);
        }
        if (apiInfo.tags) {
            this.tags = apiInfo.tags.map(tag => tag.name);
        }
        if (apiInfo.labels) {
            this.labels = apiInfo.labels.map(label => label.handle);
        }
        if (apiInfo.type === constants.API_TYPE.AGENT) {
            const agent = parseJsonColumn(apiInfo.metadata_search)?.agent;
            this.agent = publicAgentView(agent);
            // For the agent listing's skill search only: not enumerable, so never in a REST response.
            Object.defineProperty(this, 'agentCardSkills', {
                value: Array.isArray(agent?.cardSkills) ? agent.cardSkills : [],
                enumerable: false,
            });
        }
    }
}

class APISubscriptionPlan {
    constructor(apiSubscriptionPlan) {
        this.displayName = apiSubscriptionPlan.display_name;
        this.id = apiSubscriptionPlan.handle;
        this.description = apiSubscriptionPlan.description;
        this.limits = (apiSubscriptionPlan.limits || []).map(l => ({
            limitType:  l.limit_type,
            timeUnit:   l.time_unit ?? null,
            timeAmount: l.time_amount,
            limitCount: Number(l.limit_count),
        }));
        this.conditions = (apiSubscriptionPlan.conditions || []).map(c => ({ id: c.id, type: c.type, params: c.params }));
    }
}

class Owner {
    constructor(api) {
        this.technicalOwner = api.technical_owner;
        this.businessOwner = api.business_owner;
        if (api.business_owner_email) {
            this.businessOwnerEmail = api.business_owner_email;
        }
        if (api.technical_owner_email) {
            this.technicalOwnerEmail = api.technical_owner_email;
        }
    }
}

class Endpoints {
    constructor(api) {
        this.sandboxURL = api.sandbox_url;
        this.productionURL = api.production_url;
    }
}

class APIImages {
    constructor(data = {}) {
        Object.assign(this, data);
    }
}

const getAPIImages = (apiImages) => {
    let images = {}
    apiImages.forEach(element => {
        images[element.lookup_key] = element.file_name;
    });
    return new APIImages(images);
}

module.exports = APIDTO;
