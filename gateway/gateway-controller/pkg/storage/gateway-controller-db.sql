-- SQLite Schema for Gateway-Controller API Configurations
-- Version: 8

-- Base table for all artifact types (REST APIs, WebSub APIs, LLM Providers, LLM Proxies, MCP Proxies, Agents)
CREATE TABLE IF NOT EXISTS artifacts (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    display_name TEXT NOT NULL,
    version TEXT NOT NULL,
    data_version TEXT NOT NULL DEFAULT '1.0',
    kind TEXT NOT NULL,
    handle TEXT NOT NULL,
    desired_state TEXT NOT NULL CHECK(desired_state IN ('deployed', 'undeployed')),
    deployment_id TEXT,
    origin TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deployed_at TIMESTAMP, -- NULL until first deployment
    -- NEW COLUMNS: cp_sync_status, cp_artifact_id and cp_sync_info must be added 
    -- to existing deployments via ALTER TABLE migration.
    cp_sync_status TEXT CHECK(cp_sync_status IN ('pending', 'success', 'failed')),
    cp_sync_info TEXT,
    cp_artifact_id TEXT,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, kind, display_name, version),
    UNIQUE(gateway_id, kind, handle)
);
CREATE INDEX IF NOT EXISTS idx_artifacts_cp_artifact_id ON artifacts(gateway_id, cp_artifact_id) WHERE cp_artifact_id IS NOT NULL;

-- Per-resource-type tables (each stores source configuration as JSON)

CREATE TABLE IF NOT EXISTS rest_apis (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Note: websub_apis, webbroker_apis, and webhook_secrets tables are NOT defined
-- here. They are event-gateway-specific and owned by the event-gateway-controller
-- module (event-gateway/gateway-controller/pkg/dbschema), which applies its own
-- supplemental DDL against this same database at startup.

CREATE TABLE IF NOT EXISTS llm_providers (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS llm_proxies (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    provider_uuid TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE,
    FOREIGN KEY(gateway_id, provider_uuid) REFERENCES llm_providers(gateway_id, uuid) ON DELETE RESTRICT
);

CREATE TABLE IF NOT EXISTS mcp_proxies (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- A2A Agents table (added in schema version 5)
CREATE TABLE IF NOT EXISTS agents (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    -- Signed public Agent Card, produced by the controller at deploy time.
    -- NULL when signing is disabled, or in passthrough mode. Persisted rather
    -- than recomputed: signatures are produced only on deploy, never at
    -- startup. For ES256/ES384/PS256 (randomized) recomputing would also change
    -- the served signature and ETag with no user-visible cause; RS256 is
    -- deterministic, so that particular symptom would not appear, but the
    -- no-startup-signing rule holds for every algorithm.
    signed_public_card TEXT,
    -- Signed protected (extended) Agent Card, on the same terms as the public
    -- one above. The two representations are validated, stored, and signed
    -- independently, so an Agent may have either, both, or neither. Nothing
    -- writes this column until card signing lands; the protected card itself
    -- ships unsigned in its managed representation's configuration.
    signed_protected_card TEXT,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- GraphQL is not a separate product the way event-gateway is (see the websub_apis/
-- webbroker_apis note above), so graphql_apis is defined directly here as a
-- one-column-identical clone of rest_apis, instead of being owned by a separate
-- supplemental-DDL module.
CREATE TABLE IF NOT EXISTS graphql_apis (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Models (added in schema version 7). A Model is served on the model endpoints it
-- names and compiled into each one's config; the row holds the authored Model as
-- JSON, like every other per-kind table.
CREATE TABLE IF NOT EXISTS models (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Model endpoints (added in schema version 7): the client-facing endpoints that
-- serve Models, kind 'ModelEndpoint'. The row holds the authored endpoint as JSON.
CREATE TABLE IF NOT EXISTS model_endpoints (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Budgets: spend limits on LLM traffic (added in schema version 7).
-- configuration is the Budget kind as JSON; cp_updated_at is when the control plane
-- last changed a budget it owns.
CREATE TABLE IF NOT EXISTS budgets (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    origin VARCHAR(20) NOT NULL,
    configuration BLOB NOT NULL,
    cp_updated_at DATETIME,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE (gateway_id, handle)
);

-- Note: Policy definitions are no longer stored in the database.
-- They are loaded from files at controller startup (see policies/ directory).
-- The policy_definitions table has been removed as of schema version 3.

-- Table for custom TLS certificates
CREATE TABLE IF NOT EXISTS certificates (
    -- Primary identifier (UUID)
    uuid TEXT NOT NULL,

    -- Gateway identifier
    gateway_id TEXT NOT NULL,

    -- Human-readable name for the certificate
    name TEXT NOT NULL,

    -- PEM-encoded certificate(s) as BLOB
    certificate BLOB NOT NULL,

    -- Certificate metadata (extracted from first cert in bundle)
    subject TEXT NOT NULL,
    issuer TEXT NOT NULL,
    not_before TIMESTAMP NOT NULL,
    not_after TIMESTAMP NOT NULL,
    cert_count INTEGER NOT NULL DEFAULT 1,

    -- Usage separates backend/upstream trust (the original purpose of this
    -- table), a pooled client certificate authority used for mutual TLS, and
    -- (usage: identity) a gateway identity — a certificate chain plus its
    -- encrypted private key the gateway presents to a backend requiring
    -- mutual TLS on outbound connections. The three purposes never share a
    -- trust bundle. Role client and relay apply to usage: downstream, and
    -- role default to usage: identity. match_json narrows a
    -- role: relay entry to the connections it vouches for (JSON-encoded
    -- {"dnsSANs": [...], "uriSANs": [...]}); NULL means unnarrowed, and it is
    -- only meaningful for role: relay. private_key_ciphertext (the
    -- encryption package's marshalled payload) and key_algorithm are only
    -- meaningful for usage: identity and stay NULL for every other usage.
    -- All five added in schema version 6; already-provisioned databases get
    -- them via the ALTER TABLE path in sqlite.go's initSchema.
    usage TEXT NOT NULL DEFAULT 'upstream',
    role TEXT NOT NULL DEFAULT 'client',
    match_json TEXT,
    private_key_ciphertext TEXT,
    key_algorithm TEXT,

    -- Timestamps
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY (gateway_id, uuid),

    -- Certificate names are one namespace across usages, unique per gateway
    UNIQUE(gateway_id, name)
);

-- LLM Provider Templates table (added in schema version 4)
CREATE TABLE IF NOT EXISTS llm_provider_templates (
    -- Primary identifier (UUID)
    uuid TEXT NOT NULL,

    -- Gateway identifier
    gateway_id TEXT NOT NULL,

    -- Template handle (must be unique within a gateway)
    handle TEXT NOT NULL,

    -- Full template configuration as JSON
    configuration TEXT NOT NULL,

    -- Timestamps
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,

    -- Template handles must be unique per gateway
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle)
);

-- Global Backends table: gateway-wide backends that APIs route to through the
-- dynamic-endpoint policy. Each row also has an artifacts row (kind 'Backend').
CREATE TABLE IF NOT EXISTS backends (
    -- Primary identifier (UUID)
    uuid VARCHAR(40) NOT NULL,

    -- Gateway identifier
    gateway_id VARCHAR(64) NOT NULL,

    -- Backend name (metadata.name), unique within a gateway
    handle VARCHAR(255) NOT NULL,

    -- Full Backend configuration as JSON
    configuration BLOB NOT NULL,

    -- Timestamps
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Table for API keys
CREATE TABLE IF NOT EXISTS api_keys (
    -- UUID v7 from platform API, or locally generated if not provided
    uuid TEXT NOT NULL,

    -- Gateway identifier
    gateway_id TEXT NOT NULL,

    -- Human-readable name for the API key
    name TEXT NOT NULL,

    -- The generated API key (hashed)
    api_key TEXT NOT NULL,

    -- Masked version of the API key for display purposes
    masked_api_key TEXT NOT NULL,

    -- Artifact association (the API may not be deployed locally yet)
    artifact_uuid TEXT NOT NULL,

    -- Key status
    status TEXT NOT NULL CHECK(status IN ('active', 'revoked', 'expired')) DEFAULT 'active',

    -- Timestamps
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,

    -- User who generated the API key
    created_by TEXT NOT NULL DEFAULT 'system',

    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at TIMESTAMP NULL,  -- NULL means no expiration

    -- External API key support (added in schema version 6)
    source TEXT NOT NULL DEFAULT 'local',  -- 'local' or 'external'
    external_ref_id TEXT NULL,  -- external reference

    -- Portal and target tracking
    issuer TEXT NULL DEFAULT NULL,               -- developer portal identifier; NULL means not specified

    -- Composite unique constraint (artifact + api key name must be unique)
    UNIQUE (gateway_id, artifact_uuid, name),

    -- API key UUID must be unique within a gateway for cross-table references
    UNIQUE (gateway_id, uuid),

    -- Composite primary key
    PRIMARY KEY (gateway_id, api_key)
);

-- Indexes for API key lookups
CREATE INDEX IF NOT EXISTS idx_api_key_status ON api_keys(status);
CREATE INDEX IF NOT EXISTS idx_created_by ON api_keys(created_by);

-- Subscription plans table (organization-scoped rate/billing plans)
CREATE TABLE IF NOT EXISTS subscription_plans (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    plan_name TEXT NOT NULL,
    billing_plan TEXT,
    stop_on_quota_reach INTEGER DEFAULT 1,
    throttle_limit_count INTEGER,
    throttle_limit_unit TEXT,
    -- The plan's conditions as a JSON array (added in schema version 8); NULL for a plan synced before conditions.
    conditions BLOB,
    expiry_time TIMESTAMP,
    status TEXT NOT NULL CHECK(status IN ('ACTIVE', 'INACTIVE')) DEFAULT 'ACTIVE',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, plan_name)
);

-- Subscriptions table (application-level subscriptions for REST APIs, even before deployment)
-- subscription_token_hash: for xDS validation and request validation (Platform-API stores original token)
CREATE TABLE IF NOT EXISTS subscriptions (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    api_id TEXT NOT NULL,
    application_id TEXT,
    subscription_token_hash TEXT NOT NULL,
    subscription_plan_id TEXT,
    -- NEW COLUMNS: billing_customer_id and billing_subscription_id must be added
    -- to existing deployments via ALTER TABLE migration.
    billing_customer_id TEXT,
    billing_subscription_id TEXT,
    status TEXT NOT NULL CHECK(status IN ('ACTIVE', 'INACTIVE', 'REVOKED')) DEFAULT 'ACTIVE',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY (gateway_id, subscription_plan_id) REFERENCES subscription_plans(gateway_id, uuid),
    UNIQUE(gateway_id, api_id, subscription_token_hash)
);
CREATE INDEX IF NOT EXISTS idx_subscriptions_application_id ON subscriptions(application_id);

-- Table for gateway states (used by eventhub for multi-replica sync)
CREATE TABLE IF NOT EXISTS gateway_states (
    gateway_id TEXT PRIMARY KEY,
    version_id TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Table for events (used by eventhub for multi-replica sync)
CREATE TABLE IF NOT EXISTS events (
    gateway_id TEXT NOT NULL,
    processed_timestamp TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    originated_timestamp TIMESTAMP NOT NULL,
    entity_type TEXT NOT NULL,
    action TEXT NOT NULL CHECK(action IN ('CREATE', 'UPDATE', 'DELETE')),
    entity_id TEXT NOT NULL,
    event_id TEXT NOT NULL,
    event_data TEXT NOT NULL,
    PRIMARY KEY (gateway_id, event_id),
    FOREIGN KEY (gateway_id) REFERENCES gateway_states(gateway_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_events_gateway_id_processed_timestamp ON events(gateway_id, processed_timestamp);

-- Applications
CREATE TABLE IF NOT EXISTS applications (
    application_uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    application_id TEXT NOT NULL,
    application_name TEXT NOT NULL,
    application_type TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, application_uuid)
);
-- Application to API key mappings
CREATE TABLE IF NOT EXISTS application_api_keys (
    application_uuid TEXT NOT NULL,
    api_key_id TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, application_uuid, api_key_id),
    FOREIGN KEY (gateway_id, application_uuid) REFERENCES applications(gateway_id, application_uuid) ON DELETE CASCADE,
    FOREIGN KEY (gateway_id, api_key_id) REFERENCES api_keys(gateway_id, uuid) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_app_api_keys_apikey ON application_api_keys(gateway_id, api_key_id);

-- Table for encrypted secrets
CREATE TABLE IF NOT EXISTS secrets (
    gateway_id TEXT NOT NULL,           -- gateway identifier
    handle TEXT NOT NULL,               -- secret identifier (e.g., wso2-openai-api-key)
    display_name TEXT NOT NULL,         -- human-readable name for list views
    description TEXT,                   -- optional human-readable description
    ciphertext BLOB NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, handle)
);

-- Note: webhook_secrets (per-API HMAC secrets for the websub-hmac-auth policy)
-- is also owned by event-gateway/gateway-controller/pkg/dbschema — see note above.

PRAGMA user_version = 8;
