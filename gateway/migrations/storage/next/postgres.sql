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
-- Guard every statement: ADD COLUMN IF NOT EXISTS, CREATE ... IF NOT EXISTS.

-- Models: the authored Model as JSON, kind 'Model'.
CREATE TABLE IF NOT EXISTS models (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);
-- Postgres: the creating role owns this table. If a DBA applies the migration
-- rather than the controller's own database user, grant it to that user or
-- the gateway cannot read it.

-- Model endpoints: the authored endpoint as JSON, kind 'ModelEndpoint'.
CREATE TABLE IF NOT EXISTS model_endpoints (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);
-- Postgres: the creating role owns this table. If a DBA applies the migration
-- rather than the controller's own database user, grant it to that user or
-- the gateway cannot read it.

-- subscription_plans.conditions: the plan's conditions as a JSON array; NULL for a plan synced before conditions.
ALTER TABLE subscription_plans ADD COLUMN IF NOT EXISTS conditions BYTEA;

-- Budgets: spend limits on LLM traffic.
-- configuration is the Budget kind as JSON; cp_updated_at is when the control plane
-- last changed a budget it owns.
CREATE TABLE IF NOT EXISTS budgets (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    origin VARCHAR(20) NOT NULL,
    configuration BYTEA NOT NULL,
    cp_updated_at TIMESTAMPTZ,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE (gateway_id, handle)
);
-- Postgres: the creating role owns this table. If a DBA applies the migration
-- rather than the controller's own database user, grant it to that user or
-- the gateway cannot read it.

-- Global Backends: gateway-wide backends that APIs route to. Each row has an artifacts row.
-- configuration is the Backend kind as JSON.
CREATE TABLE IF NOT EXISTS backends (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    configuration BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);
-- Postgres: the creating role owns this table. If a DBA applies the migration
-- rather than the controller's own database user, grant it to that user or
-- the gateway cannot read it.
