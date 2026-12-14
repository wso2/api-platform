-- --------------------------------------------------------------------
-- Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
--
-- Choreo Labs licenses this file to you under the Apache License,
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

-- AI agent keys: key managers that support AI agents.
IF COL_LENGTH('dbo.key_managers', 'supports_agents') IS NULL
ALTER TABLE dbo.key_managers ADD supports_agents SMALLINT NOT NULL DEFAULT 0;

-- AI agent keys: the agent each key belongs to.
IF OBJECT_ID(N'dbo.oauth2_consumer_key_agent_mappings', N'U') IS NULL
CREATE TABLE dbo.oauth2_consumer_key_agent_mappings (
    key_uuid VARCHAR(40) NOT NULL,
    portal_id VARCHAR(255) NOT NULL DEFAULT 'portal_id',
    -- The agent's ID in the identity server, for an agent the portal created (rotate and
    -- delete use it). NULL for a linked agent.
    agent_id VARCHAR(255),
    -- 1: the agent may act on behalf of users.
    acts_for_users SMALLINT NOT NULL DEFAULT 0,
    created_by VARCHAR(255) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (portal_id, key_uuid),
    FOREIGN KEY (portal_id, key_uuid) REFERENCES oauth2_consumer_keys(portal_id, uuid) ON DELETE CASCADE
);
