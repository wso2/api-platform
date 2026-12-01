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
-- Control-plane sync tracking on artifacts.
-- SQLite has no ADD COLUMN IF NOT EXISTS; the version marker guards the re-run.
ALTER TABLE artifacts ADD COLUMN cp_sync_status TEXT CHECK(cp_sync_status IN ('pending', 'success', 'failed'));
ALTER TABLE artifacts ADD COLUMN cp_sync_info TEXT;
ALTER TABLE artifacts ADD COLUMN cp_artifact_id TEXT;

CREATE INDEX IF NOT EXISTS idx_artifacts_cp_artifact_id
    ON artifacts(gateway_id, cp_artifact_id) WHERE cp_artifact_id IS NOT NULL;

-- Billing identifiers on subscriptions.
ALTER TABLE subscriptions ADD COLUMN billing_customer_id TEXT;
ALTER TABLE subscriptions ADD COLUMN billing_subscription_id TEXT;
