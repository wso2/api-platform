-- --------------------------------------------------------------------
-- Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
--
-- Choreo Labs LLC. licenses this file to you under the Apache License,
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
-- Guard every statement: IF COL_LENGTH(...) IS NULL, IF OBJECT_ID(...) IS NULL.

-- Models: the authored Model as JSON, kind 'Model'.
IF OBJECT_ID(N'dbo.models', N'U') IS NULL
CREATE TABLE dbo.models (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Model endpoints: the authored endpoint as JSON, kind 'ModelEndpoint'.
IF OBJECT_ID(N'dbo.model_endpoints', N'U') IS NULL
CREATE TABLE dbo.model_endpoints (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- subscription_plans.conditions: the plan's conditions as a JSON array; NULL for a plan synced before conditions.
IF COL_LENGTH('dbo.subscription_plans', 'conditions') IS NULL
ALTER TABLE dbo.subscription_plans ADD conditions NVARCHAR(MAX) NULL;
