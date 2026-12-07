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

-- SOAP API artifacts.
CREATE TABLE IF NOT EXISTS soap_apis (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);
-- Postgres: the creating role owns this table. If a DBA applies the migration
-- rather than the controller's own database user, grant it to that user or
-- the gateway cannot read it.
