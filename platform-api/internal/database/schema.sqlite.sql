-- Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
--
-- Choreo Labs licenses this file to you under the Apache License,
-- Version 2.0 (the "License"); you may not use this file except
-- in compliance with the License.
-- You may obtain a copy of the License at
--
-- http://www.apache.org/licenses/LICENSE-2.0
--
-- Unless required by applicable law or agreed to in writing,
-- software distributed under the License is distributed on an
-- "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
-- KIND, either express or implied.  See the License for the
-- specific language governing permissions and limitations
-- under the License.

-- Organizations table
CREATE TABLE IF NOT EXISTS organizations (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) UNIQUE NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    region VARCHAR(63) NOT NULL,
    idp_organization_ref_uuid VARCHAR(40) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);


-- Projects table
CREATE TABLE IF NOT EXISTS projects (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Applications table
CREATE TABLE IF NOT EXISTS applications (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    project_uuid VARCHAR(40),
    organization_uuid VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    type VARCHAR(50) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Artifacts table
CREATE TABLE IF NOT EXISTS artifacts (
    uuid VARCHAR(40) PRIMARY KEY,
    type VARCHAR(20) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    -- Ensure (uuid, organization_uuid) pairs are unique so they can be safely
    -- referenced from subscriptions to enforce API–organization consistency.
    UNIQUE(organization_uuid, uuid)
);

-- REST APIs table
CREATE TABLE IF NOT EXISTS rest_apis (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    lifecycle_status VARCHAR(20) NOT NULL DEFAULT 'CREATED',
    configuration BLOB NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Subscription plans table (organization-scoped rate/billing plans)
-- A plan's limits are in subscription_plan_conditions.
CREATE TABLE IF NOT EXISTS subscription_plans (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    expiry_time DATETIME,
    organization_uuid VARCHAR(40) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    -- Where the plan was made: control-plane, or api-portal for a plan an API Portal sent; NULL reads as control-plane.
    origin VARCHAR(20),
    -- When the plan last changed at the API Portal that sent it, by the portal's clock; an older event changes nothing.
    source_changed_at DATETIME,
    -- When the plan was deprecated; NULL while it is current. Plans are deprecated, never deleted.
    deprecated_at DATETIME,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Legacy plan limits, from releases before plan conditions. Kept so the previous release keeps
-- working against this database and its plans are still read. This release writes conditions to
-- subscription_plan_conditions and never adds rows here.
CREATE TABLE IF NOT EXISTS subscription_plan_limits (
    uuid VARCHAR(40) PRIMARY KEY,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    limit_type VARCHAR(20) NOT NULL DEFAULT 'REQUEST_COUNT',
    time_unit VARCHAR(20) NOT NULL,
    time_amount INTEGER NOT NULL DEFAULT 1,
    limit_count BIGINT NOT NULL,
    limit_count_unit VARCHAR(10),
    stop_on_quota_reach SMALLINT NOT NULL DEFAULT 1,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    UNIQUE(subscription_plan_uuid, limit_type, time_amount, time_unit)
);

-- Subscription plan conditions (one row per condition, in sort_order). condition_type is
-- request-count, tool-call-count, token-count or custom. params is JSON, for example
-- {"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}.
-- Replaces subscription_plan_limits; a plan with no rows here is read from that table.
CREATE TABLE IF NOT EXISTS subscription_plan_conditions (
    uuid VARCHAR(40) PRIMARY KEY,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    condition_id VARCHAR(63) NOT NULL,
    condition_type VARCHAR(40) NOT NULL,
    params BLOB NOT NULL,
    sort_order INTEGER NOT NULL DEFAULT 0,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(subscription_plan_uuid, condition_id)
);
CREATE INDEX IF NOT EXISTS idx_subscription_plan_conditions_org ON subscription_plan_conditions(organization_uuid, condition_id);

-- Records which subscription plans an API (artifact) offers/supports: one artifact can
CREATE TABLE IF NOT EXISTS artifact_subscription_plans (
    artifact_uuid VARCHAR(40) NOT NULL,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (artifact_uuid, subscription_plan_uuid),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE
);

-- API Portals table (registration of an API Portal instance for an organization).
-- Positioned here (before api_publications) rather than further down with the
-- other artifact-adjacent tables, because api_publications' composite FK to
-- this table requires it to already exist — kept consistent with postgres/
-- sqlserver even though SQLite itself tolerates forward references.
-- UNIQUE(organization_uuid, uuid) is that composite FK's target;
-- api_portals' own single-column PK doesn't satisfy a composite FK.
CREATE TABLE IF NOT EXISTS api_portals (
    uuid              VARCHAR(40)  PRIMARY KEY,
    organization_uuid VARCHAR(40)  NOT NULL,
    handle            VARCHAR(40)  NOT NULL,
    display_name      VARCHAR(255) NOT NULL,
    description       VARCHAR(1023),
    url               VARCHAR(500),
    status            VARCHAR(20)  NOT NULL DEFAULT 'pending',
    internal_auth_key BLOB         NOT NULL,
    metadata          BLOB,
    data_version      VARCHAR(20)  NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_by        VARCHAR(200),
    updated_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE (organization_uuid, handle)
);

-- A guarded index, not an inline UNIQUE: api_portals already exists on upgraded databases.
CREATE UNIQUE INDEX IF NOT EXISTS uq_api_portals_org_uuid ON api_portals(organization_uuid, uuid);

-- =====================================================================
-- api_publications: one API's publication state on one API Portal. Each
-- (API, portal) pair has at most one live row (is_draft = 0) and one draft row
-- (is_draft = 1). status is set only on live rows.
-- =====================================================================
CREATE TABLE IF NOT EXISTS api_publications (
    uuid              VARCHAR(40)  PRIMARY KEY,
    organization_uuid VARCHAR(40)  NOT NULL,
    artifact_uuid     VARCHAR(40)  NOT NULL,
    api_portal_uuid   VARCHAR(40)  NOT NULL,
    is_draft          INTEGER      NOT NULL DEFAULT 0,  -- 0 = live row, 1 = draft row
    status            VARCHAR(20),                       -- PUBLISHED | DEPRECATED; set only when is_draft = 0
    display_name      VARCHAR(255) NOT NULL,
    version           VARCHAR(30)  NOT NULL,
    description       VARCHAR(1023),
    tags              BLOB,                         -- serialized string array; no tag catalog exists
    labels            BLOB,                         -- serialized array of API Portal label handles
    agent_visibility  VARCHAR(20)  NOT NULL DEFAULT 'VISIBLE',    -- VISIBLE | HIDDEN
    production_url    VARCHAR(255),
    sandbox_url       VARCHAR(255),
    -- Author-entered, like the two URLs above: Platform API stores no owner of
    -- its own, and omitting them from a push would null the portal's columns.
    business_owner        VARCHAR(255),
    business_owner_email  VARCHAR(255),
    technical_owner        VARCHAR(255),
    technical_owner_email  VARCHAR(255),
    data_version      VARCHAR(20)  NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200) NOT NULL,
    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_by        VARCHAR(200) NOT NULL,
    updated_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    -- At most one live row and one draft row per pairing.
    UNIQUE (organization_uuid, artifact_uuid, api_portal_uuid, is_draft),
    -- Lets the satellite tables prove their publication_uuid is in the same org.
    UNIQUE (organization_uuid, uuid),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid, organization_uuid)
        REFERENCES artifacts(uuid, organization_uuid) ON DELETE CASCADE,
    FOREIGN KEY (api_portal_uuid, organization_uuid)
        REFERENCES api_portals(uuid, organization_uuid) ON DELETE CASCADE
);

-- =====================================================================
-- api_publication_contents: the definition, landing page and thumbnail of a
-- publication row; one row per type (API_DEFINITION, MARKETING, IMAGE).
-- =====================================================================
CREATE TABLE IF NOT EXISTS api_publication_contents (
    uuid              VARCHAR(40)  PRIMARY KEY,
    organization_uuid VARCHAR(40)  NOT NULL,
    publication_uuid  VARCHAR(40)  NOT NULL,        -- the api_publications row this belongs to, draft or live
    type              VARCHAR(20)  NOT NULL,        -- IMAGE | API_DEFINITION | MARKETING
    file_name         VARCHAR(255),                 -- API_DEFINITION: canonical name recording the serialization.
                                                      -- IMAGE: the uploader's own file name. Null for MARKETING.
    content_type      VARCHAR(100),                 -- sniffed at upload, not the client's declared type. Null for MARKETING.
    content           BLOB         NOT NULL,
    data_version      VARCHAR(20)  NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_by        VARCHAR(200),
    updated_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (organization_uuid, publication_uuid, type),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (publication_uuid, organization_uuid)
        REFERENCES api_publications(uuid, organization_uuid) ON DELETE CASCADE
);

-- Documents table for storing API-related documents (e.g. OpenAPI spec definitions).
CREATE TABLE IF NOT EXISTS api_documents (
    uuid              VARCHAR(40)  PRIMARY KEY,
    artifact_uuid     VARCHAR(40)  NOT NULL,
    organization_uuid VARCHAR(40)  NOT NULL,
    type              VARCHAR(20)  NOT NULL,
    handle            VARCHAR(40)  NOT NULL,
    display_name      VARCHAR(255) NOT NULL,
    file_name         VARCHAR(255),
    content_type      VARCHAR(100),
    content           BLOB         NOT NULL,
    data_version      VARCHAR(20)   NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(255),
    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    updated_by        VARCHAR(255),
    updated_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (artifact_uuid)     REFERENCES artifacts(uuid)      ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid)  ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_api_documents_artifact ON api_documents(artifact_uuid, type);
CREATE UNIQUE INDEX IF NOT EXISTS uq_api_documents_artifact_handle ON api_documents(artifact_uuid, handle);

-- =====================================================================
-- api_publication_doc_mappings: the documents selected for a publication row.
-- doc_uuid is a pointer, not a foreign key, so deleting a document leaves the
-- selection intact. doc_handle and display_name are copies taken at
-- the last save or publish. A selection whose pointer matches no api_documents
-- row is reported as deleted.
-- =====================================================================
CREATE TABLE IF NOT EXISTS api_publication_doc_mappings (
    organization_uuid VARCHAR(40)  NOT NULL,
    publication_uuid  VARCHAR(40)  NOT NULL,        -- the api_publications row this belongs to, draft or live
    doc_uuid          VARCHAR(40)  NOT NULL,
    doc_handle        VARCHAR(40)  NOT NULL,
    display_name      VARCHAR(255) NOT NULL,
    created_by        VARCHAR(200) NOT NULL,
    created_at        DATETIME     DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (organization_uuid, publication_uuid, doc_uuid),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (publication_uuid, organization_uuid)
        REFERENCES api_publications(uuid, organization_uuid) ON DELETE CASCADE
);

-- =====================================================================
-- api_publication_plan_mappings: the subscription plans selected for a
-- publication row. subscription_plan_uuid is a pointer, not a foreign key, so
-- deleting a plan leaves the selection intact. plan_handle and display_name are
-- copies taken at the last save or publish. A selection whose pointer matches
-- no subscription_plans row is reported as deleted.
-- =====================================================================
CREATE TABLE IF NOT EXISTS api_publication_plan_mappings (
    organization_uuid      VARCHAR(40)  NOT NULL,
    publication_uuid       VARCHAR(40)  NOT NULL,   -- the api_publications row this belongs to, draft or live
    subscription_plan_uuid VARCHAR(40)  NOT NULL,
    plan_handle            VARCHAR(40)  NOT NULL,
    display_name           VARCHAR(255) NOT NULL,
    created_by             VARCHAR(200) NOT NULL,
    created_at             DATETIME     DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (organization_uuid, publication_uuid, subscription_plan_uuid),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (publication_uuid, organization_uuid)
        REFERENCES api_publications(uuid, organization_uuid) ON DELETE CASCADE
);

-- API Publication indexes
CREATE INDEX IF NOT EXISTS idx_api_publications_artifact
    ON api_publications(artifact_uuid);
CREATE INDEX IF NOT EXISTS idx_api_publications_portal
    ON api_publications(api_portal_uuid);

CREATE INDEX IF NOT EXISTS idx_api_publication_contents_publication
    ON api_publication_contents(publication_uuid);

CREATE INDEX IF NOT EXISTS idx_api_publication_doc_mappings_publication
    ON api_publication_doc_mappings(publication_uuid);
CREATE INDEX IF NOT EXISTS idx_api_publication_doc_mappings_doc
    ON api_publication_doc_mappings(doc_uuid);

CREATE INDEX IF NOT EXISTS idx_api_publication_plan_mappings_publication
    ON api_publication_plan_mappings(publication_uuid);
CREATE INDEX IF NOT EXISTS idx_api_publication_plan_mappings_plan
    ON api_publication_plan_mappings(subscription_plan_uuid);

-- Subscriptions table (application-level subscriptions for any artifact type)
-- subscription_token: encrypted value (AES-256-GCM) for retrieval (legacy rows have hash)
-- subscription_token_hash: SHA-256 hash for uniqueness and gateway sync
CREATE TABLE IF NOT EXISTS subscriptions (
    uuid VARCHAR(40) PRIMARY KEY,
    artifact_uuid VARCHAR(40) NOT NULL,
    subscriber_id VARCHAR(255) NOT NULL,
    application_id VARCHAR(255),
    subscription_token VARCHAR(512) NOT NULL,
    subscription_token_hash VARCHAR(255) NOT NULL,
    subscription_plan_uuid VARCHAR(40),
    organization_uuid VARCHAR(40) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid),
    FOREIGN KEY (artifact_uuid, organization_uuid)
      REFERENCES artifacts(uuid, organization_uuid) ON DELETE CASCADE,
    UNIQUE(artifact_uuid, subscription_token_hash)
);
CREATE INDEX IF NOT EXISTS idx_subscriptions_token ON subscriptions(subscription_token_hash);
-- Supports list/count filters: WHERE organization_uuid = ? AND subscriber_id = ? (no artifact_uuid).
-- The unique constraint on (organization_uuid, artifact_uuid, application_id) is not ordered for this access path.
CREATE INDEX IF NOT EXISTS idx_subscriptions_org_subscriber ON subscriptions(organization_uuid, subscriber_id);
-- Enforce one subscription per application per artifact per org. Filtered to exclude NULL application_id
-- (token-based subscriptions) so all backends behave identically — SQL Server treats NULLs as equal
-- in a plain UNIQUE constraint, which would block multiple token-based subscriptions on the same artifact.
CREATE UNIQUE INDEX IF NOT EXISTS uq_subscriptions_org_artifact_app ON subscriptions(organization_uuid, artifact_uuid, application_id) WHERE application_id IS NOT NULL;

-- Gateways table (scoped to organizations)
-- Must be created before deployments which references it
CREATE TABLE IF NOT EXISTS gateways (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    version VARCHAR(30) NOT NULL DEFAULT '1.0',
    gateway_functionality_type VARCHAR(20) DEFAULT 'regular' NOT NULL,
    properties BLOB NOT NULL,
    manifest BLOB,
    is_active INTEGER DEFAULT 0,
    is_critical INTEGER DEFAULT 0,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Gateway Endpoints table (links network endpoints to gateways)
CREATE TABLE IF NOT EXISTS gateway_endpoints (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    gateway_uuid VARCHAR(40) NOT NULL,
    url VARCHAR(255) NOT NULL,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_gateway_endpoints_gateway_uuid ON gateway_endpoints(gateway_uuid);

-- Artifact Gateway Mapping table (links artifacts to gateways)
CREATE TABLE IF NOT EXISTS artifact_gateway_mappings (
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    gateway_uuid VARCHAR(40) NOT NULL,
    metadata BLOB,
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (organization_uuid, artifact_uuid, gateway_uuid),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE
);

-- Gateway Custom Policies table (org-scoped custom policies synced from gateway manifests)
CREATE TABLE IF NOT EXISTS gateway_custom_policies (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    name VARCHAR(255) NOT NULL,
    display_name VARCHAR(255),
    version VARCHAR(30) NOT NULL,
    description VARCHAR(1023),
    policy_definition BLOB,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, name, version)
);

-- Gateway Custom Policy Usages table (tracks which APIs use each custom policy)
CREATE TABLE IF NOT EXISTS gateway_custom_policy_usages (
    policy_uuid VARCHAR(40) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    PRIMARY KEY (policy_uuid, artifact_uuid),
    FOREIGN KEY (policy_uuid) REFERENCES gateway_custom_policies(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE
);

-- Gateway Tokens table
CREATE TABLE IF NOT EXISTS gateway_tokens (
    uuid VARCHAR(40) PRIMARY KEY,
    gateway_uuid VARCHAR(40) NOT NULL,
    token_hash VARCHAR(255) NOT NULL,
    salt VARCHAR(255) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    revoked_by VARCHAR(200),
    revoked_at DATETIME,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE
);

-- Builds table (immutable rendered snapshots of an API's definition)
CREATE TABLE IF NOT EXISTS builds (
    uuid VARCHAR(40) PRIMARY KEY,
    build_id VARCHAR(40) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    content BLOB NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    metadata BLOB,
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (artifact_uuid, build_id),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);

-- Artifact Deployments table (immutable deployment artifacts)
CREATE TABLE IF NOT EXISTS deployments (
    uuid VARCHAR(40) PRIMARY KEY,
    display_name VARCHAR(255) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    gateway_uuid VARCHAR(40) NOT NULL,
    base_deployment_uuid VARCHAR(40),
    build_uuid VARCHAR(40),
    content BLOB NOT NULL,
    metadata BLOB,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (build_uuid) REFERENCES builds(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE,
    FOREIGN KEY (base_deployment_uuid) REFERENCES deployments(uuid) ON DELETE SET NULL
);

-- Artifact Deployment Status table (current deployment state per artifact+Gateway)
CREATE TABLE IF NOT EXISTS deployment_status (
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    gateway_uuid VARCHAR(40) NOT NULL,
    deployment_uuid VARCHAR(40) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'DEPLOYED',
    status_desired VARCHAR(20),
    performed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    performed_by VARCHAR(200),
    status_reason VARCHAR(50),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (organization_uuid, artifact_uuid, gateway_uuid),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE,
    FOREIGN KEY (deployment_uuid) REFERENCES deployments(uuid) ON DELETE CASCADE
);

-- LLM Provider Templates table
CREATE TABLE IF NOT EXISTS llm_provider_templates (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    group_id VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    managed_by VARCHAR(255) NOT NULL DEFAULT 'organization',
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    description VARCHAR(1023),
    configuration BLOB NOT NULL,
    openapi_spec BLOB,
    is_latest INTEGER NOT NULL DEFAULT 1,
    enabled INTEGER NOT NULL DEFAULT 1,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, group_id, version),
    UNIQUE(organization_uuid, handle)
);

-- LLM Providers table
CREATE TABLE IF NOT EXISTS llm_providers (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    description VARCHAR(1023),
    template_uuid VARCHAR(40) NOT NULL,
    openapi_spec BLOB,
    model_list BLOB,
    configuration BLOB NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (template_uuid) REFERENCES llm_provider_templates(uuid),
    UNIQUE(organization_uuid, handle)
);

-- LLM Proxies table
CREATE TABLE IF NOT EXISTS llm_proxies (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    provider_uuid VARCHAR(40) NOT NULL,
    openapi_spec BLOB,
    configuration BLOB NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    FOREIGN KEY (provider_uuid) REFERENCES llm_providers(uuid),
    UNIQUE(organization_uuid, handle)
);

-- MCP Proxies table
CREATE TABLE IF NOT EXISTS mcp_proxies (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40),
    description VARCHAR(1023),
    configuration BLOB NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Agent Proxies table
CREATE TABLE IF NOT EXISTS agent_proxies (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    project_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    protocol VARCHAR(20) NOT NULL,
    description VARCHAR(1023),
    configuration BLOB NOT NULL,
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(organization_uuid, handle),
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE
);

-- GraphQL APIs table (core kind, same shape as rest_apis minus operations/channels)
CREATE TABLE IF NOT EXISTS graphql_apis (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    configuration BLOB NOT NULL,       -- JSON: SDL + upstream + policies
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- API Keys table (stores API keys for artifacts with hashes as JSON string)
CREATE TABLE IF NOT EXISTS api_keys (
    uuid VARCHAR(40) PRIMARY KEY,
    artifact_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    masked_api_key VARCHAR(8) NOT NULL,
    api_key_hashes BLOB NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_by VARCHAR(200),
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    expires_at DATETIME,
    issuer VARCHAR(255) NULL DEFAULT NULL,
    allowed_targets VARCHAR(255) NOT NULL DEFAULT 'ALL',
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    UNIQUE(artifact_uuid, handle)
);

-- Application API Key mappings table
CREATE TABLE IF NOT EXISTS application_api_key_mappings (
    application_uuid VARCHAR(40) NOT NULL,
    api_key_id VARCHAR(40) NOT NULL,
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (application_uuid, api_key_id),
    FOREIGN KEY (application_uuid) REFERENCES applications(uuid) ON DELETE CASCADE,
    FOREIGN KEY (api_key_id) REFERENCES api_keys(uuid) ON DELETE CASCADE
);

-- Application to artifacts mapping table
CREATE TABLE IF NOT EXISTS application_artifact_mappings (
    application_uuid VARCHAR(40) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    created_by VARCHAR(200),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (application_uuid, artifact_uuid),
    FOREIGN KEY (application_uuid) REFERENCES applications(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE
);

-- Indexes for better performance
CREATE INDEX IF NOT EXISTS idx_projects_organization_id ON projects(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_rest_apis_project_id ON rest_apis(project_uuid);
CREATE INDEX IF NOT EXISTS idx_subscriptions_artifact_uuid ON subscriptions(artifact_uuid);
CREATE INDEX IF NOT EXISTS idx_subscriptions_application_id ON subscriptions(application_id);
CREATE INDEX IF NOT EXISTS idx_subscriptions_organization_uuid ON subscriptions(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_subscriptions_status ON subscriptions(status);
CREATE INDEX IF NOT EXISTS idx_subscriptions_plan ON subscriptions(subscription_plan_uuid);
CREATE INDEX IF NOT EXISTS idx_gateways_org ON gateways(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_gateway_tokens_status ON gateway_tokens(gateway_uuid, status);
CREATE INDEX IF NOT EXISTS idx_artifact_deployments_created_at ON deployments(artifact_uuid, gateway_uuid, created_at);
CREATE INDEX IF NOT EXISTS idx_artifact_gw_created ON deployments(organization_uuid, artifact_uuid, gateway_uuid, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_deployments_base_id ON deployments(base_deployment_uuid) WHERE base_deployment_uuid IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_deployment_status_deployment ON deployment_status(deployment_uuid);
CREATE INDEX IF NOT EXISTS idx_deployment_status_status ON deployment_status(status);
CREATE INDEX IF NOT EXISTS idx_artifacts_org ON artifacts(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_artifacts_org_uuid ON artifacts(organization_uuid, uuid);
CREATE INDEX IF NOT EXISTS idx_gateway_tokens_hash ON gateway_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_gateway_custom_policies_org ON gateway_custom_policies(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_gateway_custom_policy_usages_artifact ON gateway_custom_policy_usages(artifact_uuid);
CREATE INDEX IF NOT EXISTS idx_llm_provider_templates_org ON llm_provider_templates(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_llm_provider_templates_group ON llm_provider_templates(organization_uuid, group_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_llm_provider_templates_latest ON llm_provider_templates(organization_uuid, group_id) WHERE is_latest = 1;
CREATE INDEX IF NOT EXISTS idx_llm_providers_template ON llm_providers(template_uuid);
CREATE INDEX IF NOT EXISTS idx_llm_providers_org ON llm_providers(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_llm_proxies_project ON llm_proxies(project_uuid);
CREATE INDEX IF NOT EXISTS idx_llm_proxies_provider_uuid ON llm_proxies(provider_uuid);
CREATE INDEX IF NOT EXISTS idx_llm_proxies_org ON llm_proxies(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_mcp_proxies_project ON mcp_proxies(project_uuid);
CREATE INDEX IF NOT EXISTS idx_mcp_proxies_org ON mcp_proxies(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_agent_proxies_project ON agent_proxies(project_uuid);
CREATE INDEX IF NOT EXISTS idx_api_portals_org ON api_portals(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_graphql_apis_project ON graphql_apis(project_uuid);
CREATE INDEX IF NOT EXISTS idx_graphql_apis_org ON graphql_apis(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_api_keys_artifact ON api_keys(artifact_uuid);
CREATE INDEX IF NOT EXISTS idx_rest_apis_org ON rest_apis(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_applications_org ON applications(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_applications_project_id ON applications(organization_uuid, project_uuid);
CREATE INDEX IF NOT EXISTS idx_application_api_key_mappings_app_id ON application_api_key_mappings(application_uuid);
CREATE INDEX IF NOT EXISTS idx_application_api_key_mappings_key_id ON application_api_key_mappings(api_key_id);
CREATE INDEX IF NOT EXISTS idx_application_artifact_mappings_app_id ON application_artifact_mappings(application_uuid);
CREATE INDEX IF NOT EXISTS idx_application_artifact_mappings_artifact_id ON application_artifact_mappings(artifact_uuid);
CREATE INDEX IF NOT EXISTS idx_api_keys_status ON api_keys(status);
CREATE INDEX IF NOT EXISTS idx_api_keys_expires_at ON api_keys(expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_rest_apis_lifecycle_status ON rest_apis(lifecycle_status);
CREATE INDEX IF NOT EXISTS idx_subscription_plans_org    ON subscription_plans(organization_uuid);
CREATE INDEX IF NOT EXISTS idx_subscription_plans_status ON subscription_plans(status);
CREATE INDEX IF NOT EXISTS idx_subscription_plan_limits_plan ON subscription_plan_limits(subscription_plan_uuid);

CREATE INDEX IF NOT EXISTS idx_artifact_subscription_plans_plan ON artifact_subscription_plans(subscription_plan_uuid);
CREATE INDEX IF NOT EXISTS idx_builds_artifact ON builds(artifact_uuid, organization_uuid, created_at);
CREATE INDEX IF NOT EXISTS idx_deployments_build ON deployments(build_uuid);

-- EventHub tables for multi-replica HA sync
CREATE TABLE IF NOT EXISTS gateway_states (
    gateway_id VARCHAR(40) PRIMARY KEY,
    version_id VARCHAR(255) NOT NULL DEFAULT '',
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (gateway_id) REFERENCES gateways(uuid) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS events (
    gateway_id VARCHAR(40) NOT NULL,
    processed_timestamp DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    originated_timestamp DATETIME NOT NULL,
    entity_type VARCHAR(255) NOT NULL,
    action VARCHAR(20) NOT NULL,
    entity_id VARCHAR(255) NOT NULL,
    event_id VARCHAR(64) NOT NULL,
    event_data TEXT NOT NULL,
    PRIMARY KEY (gateway_id, event_id),
    FOREIGN KEY (gateway_id) REFERENCES gateway_states(gateway_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_events_gateway_id_processed_timestamp ON events(gateway_id, processed_timestamp);
CREATE INDEX IF NOT EXISTS idx_events_entity ON events(entity_type, entity_id);
CREATE INDEX IF NOT EXISTS idx_artifact_gateway_mappings_artifact_uuid ON artifact_gateway_mappings(artifact_uuid);
CREATE INDEX IF NOT EXISTS idx_artifact_gateway_mappings_gateway_uuid ON artifact_gateway_mappings(gateway_uuid);

CREATE TABLE IF NOT EXISTS audit (
   uuid VARCHAR(40) PRIMARY KEY,
   action VARCHAR(50) NOT NULL,
   resource_uuid VARCHAR(40) NOT NULL,
   resource_type VARCHAR(50),
   organization_uuid VARCHAR(40) NOT NULL,
   performed_by VARCHAR(200),
   performed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
   FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_audit_org ON audit(organization_uuid);

-- Secrets table for encrypted secret management
CREATE TABLE IF NOT EXISTS secrets (
    uuid              VARCHAR(40)   PRIMARY KEY,
    organization_uuid VARCHAR(40)   NOT NULL,
    handle            VARCHAR(40)   NOT NULL,
    display_name      VARCHAR(255)  NOT NULL,
    description       VARCHAR(1023),
    ciphertext        BLOB          NOT NULL,
    hash              VARCHAR(255)  NOT NULL,
    data_version      VARCHAR(20)   NOT NULL DEFAULT '1.0',
    type              VARCHAR(20)   NOT NULL DEFAULT 'GENERIC',
    provider          VARCHAR(20)   NOT NULL DEFAULT 'IN_BUILT',
    status            VARCHAR(20)   NOT NULL DEFAULT 'ACTIVE',
    created_at        DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    created_by        VARCHAR(255),
    updated_at        DATETIME      NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_by        VARCHAR(255),
    UNIQUE (organization_uuid, handle),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_secrets_updated_at ON secrets(updated_at);

CREATE TABLE IF NOT EXISTS secret_scopes (
    secret_uuid VARCHAR(40)  NOT NULL,
    scope       VARCHAR(30)  NOT NULL, -- 'org' | 'project' | 'artifact'
    scope_value VARCHAR(40)  NOT NULL, -- org_id / project_uuid / artifact_uuid
    PRIMARY KEY (secret_uuid, scope, scope_value),
    FOREIGN KEY (secret_uuid) REFERENCES secrets(uuid) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_secret_scopes_scope ON secret_scopes(scope, scope_value);

-- Org-level managed secret metadata (e.g. per API portal webhook secret).
-- The secret values themselves live in webhook_secrets, one row per rotation version.
CREATE TABLE IF NOT EXISTS webhook_secrets_metadata (
    uuid              VARCHAR(40)   PRIMARY KEY,
    organization_uuid VARCHAR(40)   NOT NULL,
    handle            VARCHAR(40)   NOT NULL,
    name              VARCHAR(255)  NOT NULL,
    type              VARCHAR(20)   NOT NULL DEFAULT 'PORTAL',
    last_version      INTEGER       NOT NULL DEFAULT 0,
    data_version      VARCHAR(20)   NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME      DEFAULT CURRENT_TIMESTAMP,
    updated_by        VARCHAR(200),
    updated_at        DATETIME      DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (organization_uuid, handle),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);

-- Versioned, encrypted webhook secret values. Rows are immutable once written
-- (rotation inserts a new version), so there are no updated_* columns.
CREATE TABLE IF NOT EXISTS webhook_secrets (
    uuid              VARCHAR(40)   PRIMARY KEY,
    secret_uuid  VARCHAR(40)   NOT NULL,
    secret_version    INTEGER       NOT NULL,
    secret_enc        BLOB          NOT NULL,
    secret_hash       VARCHAR(255)  NOT NULL,
    masked_secret     VARCHAR(255)  NOT NULL,
    data_version      VARCHAR(20)   NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME      DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (secret_uuid, secret_version),
    FOREIGN KEY (secret_uuid) REFERENCES webhook_secrets_metadata(uuid) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_webhook_secrets_secret_hash ON webhook_secrets(secret_hash);

-- Pre-computed secret handle references per deployed artifact per gateway.
-- Populated at deploy time (status→DEPLOYED) and cleared at undeploy time.
-- Eliminates the 6-table JOIN + application-level regex on every GW secret sync.
CREATE TABLE IF NOT EXISTS artifact_secret_refs (
    organization_uuid VARCHAR(40)  NOT NULL,
    artifact_uuid     VARCHAR(40)  NOT NULL,
    secret_handle     VARCHAR(40)  NOT NULL,
    gateway_id        VARCHAR(40)  NOT NULL DEFAULT '', -- empty string = artifact-level (current config), gateway UUID = deployed
    created_at        DATETIME     NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (organization_uuid, artifact_uuid, secret_handle, gateway_id),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid)     REFERENCES artifacts(uuid)     ON DELETE CASCADE
);

-- Fast delete-protection lookups: does any row reference this secret?
CREATE INDEX IF NOT EXISTS idx_asr_org_handle
    ON artifact_secret_refs(organization_uuid, secret_handle);

-- Fast gateway sync lookups: which handles does this gateway need?
CREATE INDEX IF NOT EXISTS idx_asr_org_gateway
    ON artifact_secret_refs(organization_uuid, gateway_id);

-- Maps our internal user UUID to the IdP actor identity. Audit columns store the
-- UUID; events resolve it back to idp_id, responses to display_name (else idp_id).
-- No FK; no empty-idp_id rows.
-- display_name is the user's human-readable name, taken from the configured token
-- claim (auth.claim_mappings.display_name) for display only; NULL until a token
-- carries it, and never used for matching or authorization.
CREATE TABLE IF NOT EXISTS user_idp_references (
    uuid         VARCHAR(40)  PRIMARY KEY,
    idp_id       VARCHAR(255) NOT NULL,
    created_at   DATETIME     DEFAULT CURRENT_TIMESTAMP,
    display_name VARCHAR(255),
    UNIQUE(idp_id)
);

-- User-to-organization membership, populated on org onboarding.
CREATE TABLE IF NOT EXISTS user_organization_mappings (
    user_uuid  VARCHAR(40) NOT NULL,
    org_uuid   VARCHAR(40) NOT NULL,
    created_at DATETIME    DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_uuid, org_uuid),
    FOREIGN KEY (user_uuid) REFERENCES user_idp_references(uuid) ON DELETE CASCADE,
    FOREIGN KEY (org_uuid)  REFERENCES organizations(uuid)       ON DELETE CASCADE
);

-- Meters (monetization): what a paid plan charges for. A meter made in the Management Portal is
-- kept here and sent to an API Portal when a plan that charges for it is published there. A meter
-- made in an API Portal is a copy, kept current by that portal's meter.* webhook events.
--   - type REQUEST_COUNT counts API requests; type TOKENS adds up a number from the events of AI
--     API requests, read at type_key (NULL for REQUEST_COUNT).
--   - filter_fields lists the properties the meter's prices may filter on, each a name and the
--     event field it reads (a JSON array of {field, event_key}; [] for none). A meter has no
--     filters of its own: each price gives its own.
--   - source_updated_at is when the meter last changed where it was made: the time of the request
--     for a meter made here, the event's occurred_at for a copy. An older, late event is ignored.
CREATE TABLE IF NOT EXISTS meters (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    type VARCHAR(20) NOT NULL,
    type_key VARCHAR(255),
    filter_fields BLOB NOT NULL,
    source_updated_at DATETIME NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Pricing of paid subscription plans (monetization); a plan without a row is free. A plan created
-- through this REST API (the Management Portal) or in an API Portal (its subscription_plan.created
-- webhook event) is stored with its pricing, in the same transaction, and the pricing never
-- changes.
-- prices is a JSON array, in order, that holds what the plan charges:
--   - a flat rate plan: one entry, {pricing_model: FLAT, amount}, the amount charged every billing
--     period;
--   - a usage based plan: 1 to 20 usage prices. Each names its meter by handle, its filters
--     ([{field, operator, values}], none to count every request of the meter) and one pricing
--     model: PER_UNIT, VOLUME or GRADUATED.
-- Amounts are decimal strings.
-- created_at is when the pricing was set: the time of the request for a plan created through this
-- REST API, the event's occurred_at for a plan created in an API Portal.
CREATE TABLE IF NOT EXISTS subscription_plan_pricing (
    subscription_plan_uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    currency VARCHAR(3) NOT NULL,
    billing_period VARCHAR(20) NOT NULL,
    prices BLOB NOT NULL,
    created_at DATETIME NOT NULL,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_subscription_plan_pricing_org ON subscription_plan_pricing(organization_uuid);

-- Billing state of a paid subscription (monetization), from the API Portal, which sends it with
-- subscription.created and every subscription.billing_updated event. A free subscription has no
-- row. billing_updated_at is the occurred_at of the event last applied, so a late event is
-- ignored.
CREATE TABLE IF NOT EXISTS subscription_billing (
    subscription_uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    billing_status VARCHAR(20) NOT NULL,
    billing_customer_id VARCHAR(255) NOT NULL,
    billing_subscription_id VARCHAR(255) NOT NULL,
    billing_updated_at DATETIME NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    FOREIGN KEY (subscription_uuid) REFERENCES subscriptions(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_subscription_billing_org ON subscription_billing(organization_uuid);

-- Service accounts: non-human identities that exchange a client ID and secret
-- for a short-lived platform JWT. client_id is globally unique because the
-- token endpoint receives no organization. Roles are expanded at each exchange.
CREATE TABLE IF NOT EXISTS service_accounts (
    uuid                   VARCHAR(40)   PRIMARY KEY,
    organization_uuid      VARCHAR(40)   NOT NULL,
    handle                 VARCHAR(40)   NOT NULL,
    name                   VARCHAR(255)  NOT NULL,
    version                VARCHAR(30)   NOT NULL DEFAULT 'v1.0',
    description            VARCHAR(1023) NOT NULL,
    client_id              VARCHAR(255)  NOT NULL,
    client_secret_hash     VARCHAR(255)  NOT NULL,
    masked_secret          VARCHAR(8)    NOT NULL,
    roles                  VARCHAR(1023) NOT NULL,
    status                 VARCHAR(20)   NOT NULL DEFAULT 'active',
    token_version          INTEGER       NOT NULL DEFAULT 1,
    last_used_at           DATETIME,
    last_used_ip           VARCHAR(45),
    secret_regenerated_at  DATETIME,
    secret_regenerated_by  VARCHAR(200),
    data_version           VARCHAR(20)   NOT NULL DEFAULT '1.0',
    created_by             VARCHAR(200),
    created_at             DATETIME   DEFAULT CURRENT_TIMESTAMP,
    updated_by             VARCHAR(200),
    updated_at             DATETIME   DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(organization_uuid, handle),
    UNIQUE(client_id),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_service_accounts_org    ON service_accounts(organization_uuid);

-- Revocation watermarks for service-account tokens: one row per account, not
-- per token. Every revoke bumps service_accounts.token_version, and a token
-- carrying a version below min_token_version is rejected.
-- DELIBERATE: no FOREIGN KEY to service_accounts or organizations. The row must
-- outlive a hard delete of either, or a token minted just before the delete
-- would pass on any replica that loaded its cache afterwards. Pruned by expires_at.
CREATE TABLE IF NOT EXISTS service_account_revocations (
    account_uuid       VARCHAR(40)  PRIMARY KEY,
    organization_uuid  VARCHAR(40)  NOT NULL,
    min_token_version  INTEGER       NOT NULL,
    expires_at         DATETIME  NOT NULL,
    revoked_by         VARCHAR(200),
    revoked_at         DATETIME  DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_service_account_revocations_expires_at ON service_account_revocations(expires_at);
