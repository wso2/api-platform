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

-- Global Backends: gateway-wide backends that APIs route to. Each row has an artifacts row.
IF OBJECT_ID(N'dbo.backends', N'U') IS NULL
CREATE TABLE dbo.backends (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    handle NVARCHAR(255) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);
