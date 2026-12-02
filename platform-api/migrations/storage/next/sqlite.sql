-- --------------------------------------------------------------------
-- Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
--
-- WSO2 LLC. licenses this file to you under the Apache License,
-- Version 2.0 (the "License"); you may not use this file except
-- in compliance with the License. You may obtain a copy of the
-- License at http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing, software
-- distributed under the License is distributed on an "AS IS" BASIS,
-- WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
-- implied. See the License for the specific language governing
-- permissions and limitations under the License.
-- --------------------------------------------------------------------
-- Steps for the next release. Append below; leave this header in place.
-- SQLite has no ADD COLUMN IF NOT EXISTS, so a column step cannot be guarded. Platform API adds
-- these columns itself at startup (internal/database/connection.go); this file is for parity.

-- Subscription plan lifecycle: description, origin, source_changed_at, deprecated_at.
ALTER TABLE subscription_plans ADD COLUMN description VARCHAR(1023);
ALTER TABLE subscription_plans ADD COLUMN origin VARCHAR(20);
ALTER TABLE subscription_plans ADD COLUMN source_changed_at DATETIME;
ALTER TABLE subscription_plans ADD COLUMN deprecated_at DATETIME;

-- Plan conditions. subscription_plan_limits is left in place: a plan with no conditions is read from it.
CREATE TABLE IF NOT EXISTS subscription_plan_conditions (
    uuid VARCHAR(40) PRIMARY KEY,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    condition_id VARCHAR(63) NOT NULL,
    condition_type VARCHAR(40) NOT NULL,
    params BLOB NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(subscription_plan_uuid, condition_id)
);
CREATE INDEX IF NOT EXISTS idx_subscription_plan_conditions_org ON subscription_plan_conditions(organization_uuid, condition_id);
