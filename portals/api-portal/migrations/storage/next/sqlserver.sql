-- Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
--
-- Choreo Labs licenses this file to you under the Apache License,
-- Version 2.0 (the "License"); you may not use this file except
-- in compliance with the License.
-- You may obtain a copy of the License at
--
-- http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing,
-- software distributed under the License is distributed on an
-- "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
-- KIND, either express or implied.  See the License for the
-- specific language governing permissions and limitations
-- under the License.

-- Steps for the next release. Append below; leave this header in place.
-- Guard every statement: COL_LENGTH for a column, OBJECT_ID / sys.indexes for a table or index.

-- subscription_plans.deprecated_at: set when a plan is deprecated; NULL while it is current.
IF COL_LENGTH(N'dbo.subscription_plans', N'deprecated_at') IS NULL
ALTER TABLE dbo.subscription_plans ADD deprecated_at DATETIME2(7) NULL;

-- Plan conditions. subscription_plan_limits is left in place: a plan with no conditions is read from it.
IF OBJECT_ID(N'dbo.subscription_plan_conditions', N'U') IS NULL
CREATE TABLE dbo.subscription_plan_conditions (
    uuid VARCHAR(40) NOT NULL,
    plan_uuid VARCHAR(40) NOT NULL,
    portal_id VARCHAR(255) NOT NULL DEFAULT 'portal_id',
    condition_id VARCHAR(63) NOT NULL,
    condition_type VARCHAR(40) NOT NULL,
    params VARBINARY(MAX) NOT NULL,
    PRIMARY KEY (portal_id, uuid),
    FOREIGN KEY (portal_id, plan_uuid) REFERENCES subscription_plans(portal_id, uuid) ON DELETE CASCADE
);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'uq_subscription_plan_conditions' AND object_id = OBJECT_ID(N'dbo.subscription_plan_conditions'))
CREATE UNIQUE INDEX uq_subscription_plan_conditions ON dbo.subscription_plan_conditions(plan_uuid, condition_id, portal_id);

-- subscriptions.display_name: the optional name a subscriber gives a subscription.
IF COL_LENGTH(N'dbo.subscriptions', N'display_name') IS NULL
ALTER TABLE dbo.subscriptions ADD display_name NVARCHAR(255) NULL;
