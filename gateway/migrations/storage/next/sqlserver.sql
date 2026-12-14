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
ALTER TABLE dbo.subscription_plans ADD conditions VARBINARY(MAX) NULL;

-- Budgets: spend limits on LLM traffic.
-- configuration is the Budget kind as JSON; cp_updated_at is when the control plane
-- last changed a budget it owns.
IF OBJECT_ID(N'dbo.budgets', N'U') IS NULL
CREATE TABLE dbo.budgets (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    origin VARCHAR(20) NOT NULL,
    configuration VARBINARY(MAX) NOT NULL,
    cp_updated_at DATETIME2(7),
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE (gateway_id, handle)
);

-- Global Backends: gateway-wide backends that APIs route to. Each row has an artifacts row.
-- configuration is the Backend kind as JSON.
-- uuid and gateway_id keep dbo.artifacts' NVARCHAR(64): SQL Server requires a foreign key's
-- columns to have the same type and length as the columns they reference.
IF OBJECT_ID(N'dbo.backends', N'U') IS NULL
CREATE TABLE dbo.backends (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    configuration VARBINARY(MAX) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);
