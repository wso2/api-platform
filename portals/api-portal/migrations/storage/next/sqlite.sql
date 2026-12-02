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
-- SQLite has no ADD COLUMN IF NOT EXISTS, so a column step here cannot be guarded. The portal applies
-- these itself at startup (src/db/sqliteColumns.js and the schema file's CREATE ... IF NOT EXISTS);
-- the steps are kept for parity with the other dialects.

-- subscription_plans.deprecated_at: set when a plan is deprecated; NULL while it is current.
ALTER TABLE subscription_plans ADD COLUMN deprecated_at DATETIME;

-- Plan conditions. subscription_plan_limits is left in place: a plan with no conditions is read from it.
CREATE TABLE IF NOT EXISTS subscription_plan_conditions (
    uuid VARCHAR(40) NOT NULL,
    plan_uuid VARCHAR(40) NOT NULL,
    portal_id VARCHAR(255) NOT NULL DEFAULT 'portal_id',
    condition_id VARCHAR(63) NOT NULL,
    condition_type VARCHAR(40) NOT NULL,
    params BLOB NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (portal_id, uuid),
    FOREIGN KEY (portal_id, plan_uuid) REFERENCES subscription_plans(portal_id, uuid) ON DELETE CASCADE
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_subscription_plan_conditions
    ON subscription_plan_conditions(plan_uuid, condition_id, portal_id);
