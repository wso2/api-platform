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
