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
-- A2A Agent artifacts.
IF OBJECT_ID(N'dbo.agents', N'U') IS NULL
CREATE TABLE dbo.agents (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    signed_public_card NVARCHAR(MAX) NULL,
    signed_protected_card NVARCHAR(MAX) NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- GraphQL API artifacts.
IF OBJECT_ID(N'dbo.graphql_apis', N'U') IS NULL
CREATE TABLE dbo.graphql_apis (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Mutual TLS columns on certificates. See the sqlite file for column meanings.
-- Replaces the ALTERs appended to gateway-controller-db.sqlserver.sql (R11-NO-ALTER).
IF COL_LENGTH('dbo.certificates', 'usage') IS NULL
ALTER TABLE dbo.certificates ADD usage NVARCHAR(20) NOT NULL DEFAULT 'upstream';
IF COL_LENGTH('dbo.certificates', 'role') IS NULL
ALTER TABLE dbo.certificates ADD role NVARCHAR(20) NOT NULL DEFAULT 'client';
IF COL_LENGTH('dbo.certificates', 'match_json') IS NULL
ALTER TABLE dbo.certificates ADD match_json NVARCHAR(MAX) NULL;
IF COL_LENGTH('dbo.certificates', 'private_key_ciphertext') IS NULL
ALTER TABLE dbo.certificates ADD private_key_ciphertext NVARCHAR(MAX) NULL;
IF COL_LENGTH('dbo.certificates', 'key_algorithm') IS NULL
ALTER TABLE dbo.certificates ADD key_algorithm NVARCHAR(32) NULL;
