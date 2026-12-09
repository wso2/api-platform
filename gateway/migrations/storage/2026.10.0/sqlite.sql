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
-- signed_*_card are signed at deploy time; NULL when signing is off or in passthrough.
CREATE TABLE IF NOT EXISTS agents (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    signed_public_card TEXT,
    signed_protected_card TEXT,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- GraphQL API artifacts.
CREATE TABLE IF NOT EXISTS graphql_apis (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Mutual TLS columns on certificates.
-- usage: upstream trust, downstream client CA, or identity (chain + encrypted key).
-- match_json narrows a role: relay entry; NULL means unnarrowed.
-- private_key_ciphertext and key_algorithm apply to usage: identity only.
ALTER TABLE certificates ADD COLUMN usage TEXT NOT NULL DEFAULT 'upstream';
ALTER TABLE certificates ADD COLUMN role TEXT NOT NULL DEFAULT 'client';
ALTER TABLE certificates ADD COLUMN match_json TEXT;
ALTER TABLE certificates ADD COLUMN private_key_ciphertext TEXT;
ALTER TABLE certificates ADD COLUMN key_algorithm TEXT;
