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

const { applyAudit } = require('./dtoUtils');

/**
 * One key of a control plane key group, as the API returns it. The raw key is never
 * part of it: it is returned once, as `key`, by the call that made it.
 */
class ControlPlaneKeyDTO {
    /** names: user uuid → display name (userIdpReferenceDao.resolveDisplayNames); optional. */
    constructor(row, names) {
        this.id = row.uuid;
        this.keyHint = row.key_hint;
        this.lastUsedAt = row.last_used_at || null;
        this.createdAt = row.created_at;
        if (names) this.createdBy = names.get(row.created_by);
    }
}

/**
 * A control plane key group: the named credential an organization's admin gives to one
 * control plane, with its keys (one, or two during a rotation).
 */
class ControlPlaneKeyGroupDTO {
    constructor(row, audit, names) {
        this.id = row.uuid;
        this.orgId = row.org_uuid;
        this.displayName = row.display_name;
        this.keys = (row.keys || []).map((k) => new ControlPlaneKeyDTO(k, names));
        this.createdAt = row.created_at;
        applyAudit(this, audit);
    }
}

module.exports = { ControlPlaneKeyDTO, ControlPlaneKeyGroupDTO };
