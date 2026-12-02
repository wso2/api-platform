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
-- Guard every statement: COL_LENGTH, OBJECT_ID, sys.indexes.

-- Subscription plan lifecycle: description, origin, source_changed_at, deprecated_at.
IF COL_LENGTH(N'dbo.subscription_plans', N'description') IS NULL
ALTER TABLE dbo.subscription_plans ADD description VARCHAR(1023);
IF COL_LENGTH(N'dbo.subscription_plans', N'origin') IS NULL
ALTER TABLE dbo.subscription_plans ADD origin VARCHAR(20);
IF COL_LENGTH(N'dbo.subscription_plans', N'source_changed_at') IS NULL
ALTER TABLE dbo.subscription_plans ADD source_changed_at DATETIME2(7);
IF COL_LENGTH(N'dbo.subscription_plans', N'deprecated_at') IS NULL
ALTER TABLE dbo.subscription_plans ADD deprecated_at DATETIME2(7);

-- Plan conditions. subscription_plan_limits is left in place: a plan with no conditions is read from it.
-- organization_uuid uses NO ACTION (multiple cascade paths); rows still go with their plan.
IF OBJECT_ID(N'dbo.subscription_plan_conditions', N'U') IS NULL
CREATE TABLE dbo.subscription_plan_conditions (
    uuid VARCHAR(40) PRIMARY KEY,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    condition_id VARCHAR(63) NOT NULL,
    condition_type VARCHAR(40) NOT NULL,
    params VARBINARY(MAX) NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    UNIQUE(subscription_plan_uuid, condition_id)
);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_plan_conditions_org' AND object_id = OBJECT_ID(N'dbo.subscription_plan_conditions'))
CREATE INDEX idx_subscription_plan_conditions_org ON dbo.subscription_plan_conditions(organization_uuid, condition_id);
