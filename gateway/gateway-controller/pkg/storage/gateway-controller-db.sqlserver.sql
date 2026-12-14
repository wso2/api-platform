-- SQL Server Schema for Gateway-Controller API Configurations
-- Version: 8
--
-- Portable counterpart of gateway-controller-db.postgres.sql. Type mapping:
--   TEXT (keyed)      -> NVARCHAR(64)/NVARCHAR(255)  (NVARCHAR(MAX) cannot be indexed;
--                        composite key columns are kept small to stay under SQL Server's
--                        900-byte clustered / 1700-byte nonclustered index-key limits)
--   TEXT (free/JSON)  -> NVARCHAR(MAX)
--   BYTEA             -> VARBINARY(MAX)
--   TIMESTAMPTZ       -> DATETIME2(7) DEFAULT SYSUTCDATETIME()
--   BOOLEAN           -> BIT
--   INTEGER           -> INT
-- Every object is guarded by IF NOT EXISTS so the batch is idempotent.
--
-- The filtered indexes below (CREATE INDEX ... WHERE ...) require the seven
-- SET options SQL Server mandates for filtered indexes to be correct. The Go
-- database/sql driver connects with them correct, so the old in-controller
-- ExecContext path applied this script cleanly; sqlcmd/ODBC connects with
-- QUOTED_IDENTIFIER OFF, so applying via sqlcmd fails with
-- "Msg 1934 ... CREATE INDEX failed ... 'QUOTED_IDENTIFIER'" and aborts the batch.
-- Set all seven explicitly so the script applies identically regardless of the
-- client's session defaults (see MS docs: SET options required for filtered indexes).
SET QUOTED_IDENTIFIER ON;
SET ANSI_NULLS ON;
SET ANSI_PADDING ON;
SET ANSI_WARNINGS ON;
SET ARITHABORT ON;
SET CONCAT_NULL_YIELDS_NULL ON;
SET NUMERIC_ROUNDABORT OFF;

-- Base table for all artifact types
IF OBJECT_ID(N'dbo.artifacts', N'U') IS NULL
CREATE TABLE dbo.artifacts (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    display_name NVARCHAR(255) NOT NULL,
    version NVARCHAR(64) NOT NULL,
    data_version NVARCHAR(20) NOT NULL DEFAULT '1.0',
    kind NVARCHAR(64) NOT NULL,
    handle NVARCHAR(255) NOT NULL,
    desired_state NVARCHAR(20) NOT NULL CHECK(desired_state IN ('deployed', 'undeployed')),
    deployment_id NVARCHAR(255),
    origin NVARCHAR(255) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    deployed_at DATETIME2(7),
    cp_sync_status  NVARCHAR(20) CHECK(cp_sync_status IN ('pending', 'success', 'failed')),
    cp_sync_info    NVARCHAR(MAX),
    cp_artifact_id  NVARCHAR(255),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, kind, display_name, version),
    UNIQUE(gateway_id, kind, handle)
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifacts_cp_artifact_id' AND object_id = OBJECT_ID(N'dbo.artifacts'))
CREATE INDEX idx_artifacts_cp_artifact_id ON dbo.artifacts(gateway_id, cp_artifact_id) WHERE cp_artifact_id IS NOT NULL;

-- Per-resource-type tables

IF OBJECT_ID(N'dbo.rest_apis', N'U') IS NULL
CREATE TABLE dbo.rest_apis (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Note: websub_apis, webbroker_apis, and webhook_secrets tables are NOT defined
-- here. They are event-gateway-specific and owned by the event-gateway-controller
-- module (event-gateway/gateway-controller/pkg/dbschema), which applies its own
-- supplemental DDL against this same database at startup.

IF OBJECT_ID(N'dbo.llm_providers', N'U') IS NULL
CREATE TABLE dbo.llm_providers (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

IF OBJECT_ID(N'dbo.llm_proxies', N'U') IS NULL
CREATE TABLE dbo.llm_proxies (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    provider_uuid NVARCHAR(64) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE,
    FOREIGN KEY(gateway_id, provider_uuid) REFERENCES dbo.llm_providers(gateway_id, uuid) ON DELETE NO ACTION
);

IF OBJECT_ID(N'dbo.mcp_proxies', N'U') IS NULL
CREATE TABLE dbo.mcp_proxies (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- A2A Agents table (added in schema version 5)
IF OBJECT_ID(N'dbo.agents', N'U') IS NULL
CREATE TABLE dbo.agents (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    -- Signed public Agent Card, produced by the controller at deploy time.
    -- NULL when signing is disabled, or in passthrough mode. Persisted rather
    -- than recomputed: signatures are produced only on deploy, never at startup.
    signed_public_card NVARCHAR(MAX) NULL,
    -- Signed protected (extended) Agent Card, on the same terms as the public
    -- one above. The two representations are validated, stored, and signed
    -- independently, so an Agent may have either, both, or neither. Nothing
    -- writes this column until card signing lands; the protected card itself
    -- ships unsigned in its managed representation's configuration.
    signed_protected_card NVARCHAR(MAX) NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- GraphQL is not a separate product the way event-gateway is (see the websub_apis/
-- webbroker_apis note above), so graphql_apis is defined directly here as a
-- one-column-identical clone of rest_apis, instead of being owned by a separate
-- supplemental-DDL module.
IF OBJECT_ID(N'dbo.graphql_apis', N'U') IS NULL
CREATE TABLE dbo.graphql_apis (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Models (added in schema version 7). A Model is served on the model endpoints it
-- names and compiled into each one's config; the row holds the authored Model as
-- JSON, like every other per-kind table.
IF OBJECT_ID(N'dbo.models', N'U') IS NULL
CREATE TABLE dbo.models (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Model endpoints (added in schema version 7): the client-facing endpoints that
-- serve Models, kind 'ModelEndpoint'. The row holds the authored endpoint as JSON.
IF OBJECT_ID(N'dbo.model_endpoints', N'U') IS NULL
CREATE TABLE dbo.model_endpoints (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES dbo.artifacts(gateway_id, uuid) ON DELETE CASCADE
);

-- Budgets: spend limits on LLM traffic (added in schema version 7).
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

-- Table for custom TLS certificates
IF OBJECT_ID(N'dbo.certificates', N'U') IS NULL
CREATE TABLE dbo.certificates (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    name NVARCHAR(255) NOT NULL,
    certificate VARBINARY(MAX) NOT NULL,
    subject NVARCHAR(MAX) NOT NULL,
    issuer NVARCHAR(MAX) NOT NULL,
    not_before DATETIME2(7) NOT NULL,
    not_after DATETIME2(7) NOT NULL,
    cert_count INT NOT NULL DEFAULT 1,
    -- usage separates backend/upstream trust, a pooled client certificate
    -- authority (mTLS), and (usage: identity) a gateway identity — a
    -- certificate chain plus its encrypted private key presented to a
    -- backend requiring mutual TLS on outbound connections; the three
    -- purposes never share a trust bundle. role client and relay apply to
    -- usage: downstream, and role default to usage: identity.
    -- private_key_ciphertext/key_algorithm only apply to usage: identity and
    -- stay NULL for every other usage.
    usage NVARCHAR(20) NOT NULL DEFAULT 'upstream',
    role NVARCHAR(20) NOT NULL DEFAULT 'client',
    -- match_json narrows a role: relay entry to the connections it vouches
    -- for (JSON-encoded {"dnsSANs": [...], "uriSANs": [...]}); NULL means
    -- unnarrowed. Only meaningful for role: relay.
    match_json NVARCHAR(MAX) NULL,
    private_key_ciphertext NVARCHAR(MAX) NULL,
    key_algorithm NVARCHAR(32) NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, name)
);

-- LLM Provider Templates table
IF OBJECT_ID(N'dbo.llm_provider_templates', N'U') IS NULL
CREATE TABLE dbo.llm_provider_templates (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    handle NVARCHAR(255) NOT NULL,
    configuration NVARCHAR(MAX) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle)
);

-- Global Backends table (gateway-wide backends that APIs reach through an upstream ref or a policy)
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

-- Table for API keys
IF OBJECT_ID(N'dbo.api_keys', N'U') IS NULL
CREATE TABLE dbo.api_keys (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    name NVARCHAR(255) NOT NULL,
    api_key NVARCHAR(255) NOT NULL,
    masked_api_key NVARCHAR(255) NOT NULL,
    artifact_uuid NVARCHAR(64) NOT NULL,
    status NVARCHAR(20) NOT NULL CHECK(status IN ('active', 'revoked', 'expired')) DEFAULT 'active',
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    created_by NVARCHAR(255) NOT NULL DEFAULT 'system',
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    expires_at DATETIME2(7) NULL,
    source NVARCHAR(64) NOT NULL DEFAULT 'local',
    external_ref_id NVARCHAR(255) NULL,
    issuer NVARCHAR(255) NULL DEFAULT NULL,
    PRIMARY KEY (gateway_id, api_key),
    CONSTRAINT uq_api_keys_artifact_name UNIQUE (gateway_id, artifact_uuid, name),
    CONSTRAINT uq_api_keys_uuid UNIQUE (gateway_id, uuid)
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_key_status' AND object_id = OBJECT_ID(N'dbo.api_keys'))
CREATE INDEX idx_api_key_status ON dbo.api_keys(status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_created_by' AND object_id = OBJECT_ID(N'dbo.api_keys'))
CREATE INDEX idx_created_by ON dbo.api_keys(created_by);

-- Subscription plans table (organization-scoped rate/billing plans)
IF OBJECT_ID(N'dbo.subscription_plans', N'U') IS NULL
CREATE TABLE dbo.subscription_plans (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    plan_name NVARCHAR(255) NOT NULL,
    billing_plan NVARCHAR(MAX),
    stop_on_quota_reach BIT DEFAULT 1,
    throttle_limit_count INT,
    throttle_limit_unit NVARCHAR(64),
    -- The plan's conditions as a JSON array (added in schema version 8); NULL for a plan synced before conditions.
    conditions VARBINARY(MAX) NULL,
    expiry_time DATETIME2(7),
    status NVARCHAR(20) NOT NULL CHECK(status IN ('ACTIVE', 'INACTIVE')) DEFAULT 'ACTIVE',
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, plan_name)
);

-- Subscriptions table (application-level subscriptions for REST APIs, even before deployment)
IF OBJECT_ID(N'dbo.subscriptions', N'U') IS NULL
CREATE TABLE dbo.subscriptions (
    uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    api_id NVARCHAR(255) NOT NULL,
    application_id NVARCHAR(255),
    subscription_token_hash NVARCHAR(64) NOT NULL,
    subscription_plan_id NVARCHAR(64),
    billing_customer_id NVARCHAR(255),
    billing_subscription_id NVARCHAR(255),
    status NVARCHAR(20) NOT NULL CHECK(status IN ('ACTIVE', 'INACTIVE', 'REVOKED')) DEFAULT 'ACTIVE',
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY (gateway_id, subscription_plan_id) REFERENCES dbo.subscription_plans(gateway_id, uuid),
    UNIQUE(gateway_id, api_id, subscription_token_hash)
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_application_id' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_application_id ON dbo.subscriptions(application_id);

-- Table for gateway states (used by eventhub for multi-replica sync)
IF OBJECT_ID(N'dbo.gateway_states', N'U') IS NULL
CREATE TABLE dbo.gateway_states (
    gateway_id NVARCHAR(64) NOT NULL PRIMARY KEY,
    version_id NVARCHAR(255) NOT NULL DEFAULT '',
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME()
);

-- Table for events (used by eventhub for multi-replica sync)
IF OBJECT_ID(N'dbo.events', N'U') IS NULL
CREATE TABLE dbo.events (
    gateway_id NVARCHAR(64) NOT NULL,
    processed_timestamp DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    originated_timestamp DATETIME2(7) NOT NULL,
    entity_type NVARCHAR(64) NOT NULL,
    action NVARCHAR(20) NOT NULL CHECK(action IN ('CREATE', 'UPDATE', 'DELETE')),
    entity_id NVARCHAR(255) NOT NULL,
    event_id NVARCHAR(64) NOT NULL,
    event_data NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, event_id),
    FOREIGN KEY (gateway_id) REFERENCES dbo.gateway_states(gateway_id) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_events_gateway_id_processed_timestamp' AND object_id = OBJECT_ID(N'dbo.events'))
CREATE INDEX idx_events_gateway_id_processed_timestamp ON dbo.events(gateway_id, processed_timestamp);

-- Applications
IF OBJECT_ID(N'dbo.applications', N'U') IS NULL
CREATE TABLE dbo.applications (
    application_uuid NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    application_id NVARCHAR(255) NOT NULL,
    application_name NVARCHAR(255) NOT NULL,
    application_type NVARCHAR(255) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, application_uuid)
);

-- Application to API key mappings
IF OBJECT_ID(N'dbo.application_api_keys', N'U') IS NULL
CREATE TABLE dbo.application_api_keys (
    application_uuid NVARCHAR(64) NOT NULL,
    api_key_id NVARCHAR(64) NOT NULL,
    gateway_id NVARCHAR(64) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, application_uuid, api_key_id),
    FOREIGN KEY (gateway_id, application_uuid) REFERENCES dbo.applications(gateway_id, application_uuid) ON DELETE CASCADE,
    FOREIGN KEY (gateway_id, api_key_id) REFERENCES dbo.api_keys(gateway_id, uuid) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_app_api_keys_apikey' AND object_id = OBJECT_ID(N'dbo.application_api_keys'))
CREATE INDEX idx_app_api_keys_apikey ON dbo.application_api_keys(gateway_id, api_key_id);

-- Table for encrypted secrets (gateway_id + handle form the composite PK)
IF OBJECT_ID(N'dbo.secrets', N'U') IS NULL
CREATE TABLE dbo.secrets (
    gateway_id NVARCHAR(64) NOT NULL,
    handle NVARCHAR(255) NOT NULL,
    display_name NVARCHAR(255) NOT NULL,
    description NVARCHAR(MAX),
    ciphertext VARBINARY(MAX) NOT NULL,
    created_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (gateway_id, handle)
);

-- Note: webhook_secrets (per-API HMAC secrets for the websub-hmac-auth policy)
-- is also owned by event-gateway/gateway-controller/pkg/dbschema — see note above.
