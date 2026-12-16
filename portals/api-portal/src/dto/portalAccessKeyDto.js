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

const { applyAudit } = require('./dtoUtils');

/**
 * One key of a Portal Access Key group, as the API returns it. The raw key is never
 * part of it: it is returned once, as `key`, by the call that made it.
 */
class PortalAccessKeyDTO {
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
 * A Portal Access Key group: the named credential an organization's admin gives to one
 * control plane, with its keys (one, or more during a rotation).
 */
class PortalAccessKeyGroupDTO {
    constructor(row, audit, names) {
        this.id = row.uuid;
        this.orgId = row.org_uuid;
        this.displayName = row.display_name;
        this.keys = (row.keys || []).map((k) => new PortalAccessKeyDTO(k, names));
        this.createdAt = row.created_at;
        applyAudit(this, audit);
    }
}

module.exports = { PortalAccessKeyDTO, PortalAccessKeyGroupDTO };
