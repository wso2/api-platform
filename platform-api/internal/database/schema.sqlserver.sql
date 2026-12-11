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
IF OBJECT_ID(N'dbo.organizations', N'U') IS NULL
CREATE TABLE dbo.organizations (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) UNIQUE NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    region VARCHAR(63) NOT NULL,
    idp_organization_ref_uuid VARCHAR(40) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME()
);

-- Projects table
IF OBJECT_ID(N'dbo.projects', N'U') IS NULL
CREATE TABLE dbo.projects (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Applications table
IF OBJECT_ID(N'dbo.applications', N'U') IS NULL
CREATE TABLE dbo.applications (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    project_uuid VARCHAR(40),
    organization_uuid VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    type VARCHAR(50) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Artifacts table
IF OBJECT_ID(N'dbo.artifacts', N'U') IS NULL
CREATE TABLE dbo.artifacts (
    uuid VARCHAR(40) PRIMARY KEY,
    type VARCHAR(20) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    -- Ensure (uuid, organization_uuid) pairs are unique so they can be safely
    -- referenced from subscriptions to enforce API-organization consistency.
    UNIQUE(uuid, organization_uuid)
);

-- REST APIs table
IF OBJECT_ID(N'dbo.rest_apis', N'U') IS NULL
CREATE TABLE dbo.rest_apis (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    lifecycle_status VARCHAR(20) NOT NULL DEFAULT 'CREATED',
    configuration VARBINARY(MAX) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785).
    -- Rows are removed via the artifact CASCADE edge.
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Subscription plans table (organization-scoped rate/billing plans)
-- A plan's limits are in subscription_plan_conditions.
IF OBJECT_ID(N'dbo.subscription_plans', N'U') IS NULL
CREATE TABLE dbo.subscription_plans (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    expiry_time DATETIME2(7),
    organization_uuid VARCHAR(40) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    -- Where the plan was made: control-plane, or api-portal for a plan an API Portal sent; NULL reads as control-plane.
    origin VARCHAR(20),
    -- When the plan last changed at the API Portal that sent it, by the portal's clock; an older event changes nothing.
    source_changed_at DATETIME2(7),
    -- When the plan was deprecated; NULL while it is current. Plans are deprecated, never deleted.
    deprecated_at DATETIME2(7),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Legacy plan limits, from releases before plan conditions. Kept so the previous release keeps
-- working against this database and its plans are still read. This release writes conditions to
-- subscription_plan_conditions and never adds rows here.
IF OBJECT_ID(N'dbo.subscription_plan_limits', N'U') IS NULL
CREATE TABLE dbo.subscription_plan_limits (
    uuid VARCHAR(40) PRIMARY KEY,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    limit_type VARCHAR(20) NOT NULL DEFAULT 'REQUEST_COUNT',
    time_unit VARCHAR(20) NOT NULL,
    time_amount INT NOT NULL DEFAULT 1,
    limit_count BIGINT NOT NULL,
    limit_count_unit VARCHAR(10),
    stop_on_quota_reach SMALLINT NOT NULL DEFAULT 1,
    -- Cleanup happens via the subscription_plan_uuid -> subscription_plans CASCADE edge
    -- (plans themselves cascade from organizations).
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    UNIQUE(subscription_plan_uuid, limit_type, time_amount, time_unit)
);

-- Subscription plan conditions (one row per condition, in sort_order). condition_type is
-- request-count, tool-call-count, token-count or custom. params is JSON, for example
-- {"limits":[{"count":100,"timeAmount":1,"timeUnit":"MINUTE"}],"onExceed":"reject"}.
-- Replaces subscription_plan_limits; a plan with no rows here is read from that table.
-- organization_uuid uses NO ACTION (multiple cascade paths); deleting an
-- organization still removes these rows via subscription_plans.
IF OBJECT_ID(N'dbo.subscription_plan_conditions', N'U') IS NULL
CREATE TABLE dbo.subscription_plan_conditions (
    uuid VARCHAR(40) PRIMARY KEY,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    condition_id VARCHAR(63) NOT NULL,
    condition_type VARCHAR(40) NOT NULL,
    params VARBINARY(MAX) NOT NULL,
    sort_order INT NOT NULL DEFAULT 0,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    UNIQUE(subscription_plan_uuid, condition_id)
);

-- API supported subscription plans (many-to-many): which subscription plans an API (artifact) offers.
IF OBJECT_ID(N'dbo.artifact_subscription_plans', N'U') IS NULL
CREATE TABLE dbo.artifact_subscription_plans (
    artifact_uuid VARCHAR(40) NOT NULL,
    subscription_plan_uuid VARCHAR(40) NOT NULL,
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (artifact_uuid, subscription_plan_uuid),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE
);

-- API Portals table (registration of an API Portal instance for an organization).
-- Positioned here (before api_publications) rather than further down with the
-- other artifact-adjacent tables, because api_publications' composite FK to
-- this table requires it to already exist — SQL Server resolves FKs in
-- statement order. UNIQUE(uuid, organization_uuid) is that composite FK's
-- target; api_portals' own single-column PK doesn't satisfy a composite FK.
-- Single FK edge, no SQL Server cascade-path convergence to resolve.
IF OBJECT_ID(N'dbo.api_portals', N'U') IS NULL
CREATE TABLE dbo.api_portals (
    uuid              VARCHAR(40)    PRIMARY KEY,
    organization_uuid VARCHAR(40)   NOT NULL,
    handle            VARCHAR(40)   NOT NULL,
    display_name      VARCHAR(255)  NOT NULL,
    description       VARCHAR(1023),
    url               VARCHAR(500),
    status            VARCHAR(20)    NOT NULL DEFAULT 'pending',
    internal_auth_key VARBINARY(MAX) NOT NULL,
    metadata          VARBINARY(MAX),
    data_version      VARCHAR(20)    NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    updated_by        VARCHAR(200),
    updated_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE (organization_uuid, handle)
);

-- A guarded index, not an inline UNIQUE: api_portals already exists on upgraded databases.
-- Column order must match api_publications' FK reference (uuid, organization_uuid).
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'uq_api_portals_uuid_org' AND object_id = OBJECT_ID(N'dbo.api_portals'))
CREATE UNIQUE INDEX uq_api_portals_uuid_org ON dbo.api_portals(uuid, organization_uuid);

-- =====================================================================
-- api_publications: one API's publication state on one API Portal. Each
-- (API, portal) pair has at most one live row (is_draft = 0) and one draft row
-- (is_draft = 1). status is set only on live rows.
--
-- The artifact and portal foreign keys use NO ACTION (SQL Server error 1785,
-- multiple cascade paths): delete an API's or portal's publications before the
-- API or portal itself. Deleting an organization still cascades.
-- =====================================================================
IF OBJECT_ID(N'dbo.api_publications', N'U') IS NULL
CREATE TABLE dbo.api_publications (
    uuid              VARCHAR(40)  PRIMARY KEY,
    organization_uuid VARCHAR(40)  NOT NULL,
    artifact_uuid     VARCHAR(40)  NOT NULL,
    api_portal_uuid   VARCHAR(40)  NOT NULL,
    is_draft          SMALLINT     NOT NULL DEFAULT 0,  -- 0 = live row, 1 = draft row
    status            VARCHAR(20),                       -- PUBLISHED | DEPRECATED; set only when is_draft = 0
    display_name      VARCHAR(255) NOT NULL,
    version           VARCHAR(30)  NOT NULL,
    description       VARCHAR(1023),
    tags              VARBINARY(MAX),               -- serialized string array; no tag catalog exists
    labels            VARBINARY(MAX),               -- serialized array of API Portal label handles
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
    created_at        DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by        VARCHAR(200) NOT NULL,
    updated_at        DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    -- At most one live row and one draft row per pairing.
    UNIQUE (organization_uuid, artifact_uuid, api_portal_uuid, is_draft),
    -- Lets the satellite tables prove their publication_uuid is in the same org.
    -- Column order must match the satellite tables' FK reference (uuid, organization_uuid) —
    -- SQL Server, unlike Postgres/SQLite, requires exact column-order match against a unique constraint.
    UNIQUE (uuid, organization_uuid),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid, organization_uuid)
        REFERENCES artifacts(uuid, organization_uuid) ON DELETE NO ACTION,
    FOREIGN KEY (api_portal_uuid, organization_uuid)
        REFERENCES api_portals(uuid, organization_uuid) ON DELETE NO ACTION
);

-- =====================================================================
-- api_publication_contents: the definition, landing page and thumbnail of a
-- publication row; one row per type (API_DEFINITION, MARKETING, IMAGE).
--
-- organization_uuid uses NO ACTION (multiple cascade paths); deleting an
-- organization still removes these rows via api_publications.
-- =====================================================================
IF OBJECT_ID(N'dbo.api_publication_contents', N'U') IS NULL
CREATE TABLE dbo.api_publication_contents (
    uuid              VARCHAR(40)  PRIMARY KEY,
    organization_uuid VARCHAR(40)  NOT NULL,
    publication_uuid  VARCHAR(40)  NOT NULL,        -- the api_publications row this belongs to, draft or live
    type              VARCHAR(20)  NOT NULL,        -- IMAGE | API_DEFINITION | MARKETING
    file_name         VARCHAR(255),                 -- API_DEFINITION: canonical name recording the serialization.
                                                      -- IMAGE: the uploader's own file name. Null for MARKETING.
    content_type      VARCHAR(100),                 -- sniffed at upload, not the client's declared type. Null for MARKETING.
    content           VARBINARY(MAX) NOT NULL,
    data_version      VARCHAR(20)  NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by        VARCHAR(200),
    updated_at        DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    UNIQUE (organization_uuid, publication_uuid, type),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (publication_uuid, organization_uuid)
        REFERENCES api_publications(uuid, organization_uuid) ON DELETE CASCADE
);

-- Documents table for storing API-related documents (e.g. OpenAPI spec definitions).
IF OBJECT_ID(N'dbo.api_documents', N'U') IS NULL
CREATE TABLE dbo.api_documents (
    uuid              VARCHAR(40)    NOT NULL,
    artifact_uuid     VARCHAR(40)    NOT NULL,
    organization_uuid VARCHAR(40)    NOT NULL,
    type              VARCHAR(20)    NOT NULL,
    handle            VARCHAR(40)    NOT NULL,
    display_name      VARCHAR(255)   NOT NULL,
    file_name         VARCHAR(255),
    content_type      VARCHAR(100),
    content           VARBINARY(MAX) NOT NULL,
    data_version      VARCHAR(20)    NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(255),
    created_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    updated_by        VARCHAR(255),
    updated_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    CONSTRAINT pk_api_documents          PRIMARY KEY (uuid),
    CONSTRAINT fk_api_documents_artifact FOREIGN KEY (artifact_uuid)     REFERENCES dbo.artifacts(uuid)      ON DELETE CASCADE,
    CONSTRAINT fk_api_documents_org      FOREIGN KEY (organization_uuid) REFERENCES dbo.organizations(uuid)  ON DELETE NO ACTION
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_documents_artifact' AND object_id = OBJECT_ID(N'dbo.api_documents'))
CREATE INDEX idx_api_documents_artifact ON dbo.api_documents(artifact_uuid, type);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'uq_api_documents_artifact_handle' AND object_id = OBJECT_ID(N'dbo.api_documents'))
CREATE UNIQUE INDEX uq_api_documents_artifact_handle ON dbo.api_documents(artifact_uuid, handle);

-- =====================================================================
-- api_publication_doc_mappings: the documents selected for a publication row.
-- doc_uuid is a pointer, not a foreign key, so deleting a document leaves the
-- selection intact. doc_handle and display_name are copies taken at
-- the last save or publish. A selection whose pointer matches no api_documents
-- row is reported as deleted.
--
-- organization_uuid uses NO ACTION (multiple cascade paths); deleting an
-- organization still removes these rows via api_publications.
-- =====================================================================
IF OBJECT_ID(N'dbo.api_publication_doc_mappings', N'U') IS NULL
CREATE TABLE dbo.api_publication_doc_mappings (
    organization_uuid VARCHAR(40)  NOT NULL,
    publication_uuid  VARCHAR(40)  NOT NULL,        -- the api_publications row this belongs to, draft or live
    doc_uuid          VARCHAR(40)  NOT NULL,
    doc_handle        VARCHAR(40)  NOT NULL,
    display_name      VARCHAR(255) NOT NULL,
    created_by        VARCHAR(200) NOT NULL,
    created_at        DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (organization_uuid, publication_uuid, doc_uuid),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (publication_uuid, organization_uuid)
        REFERENCES api_publications(uuid, organization_uuid) ON DELETE CASCADE
);

-- =====================================================================
-- api_publication_plan_mappings: the subscription plans selected for a
-- publication row. subscription_plan_uuid is a pointer, not a foreign key, so
-- deleting a plan leaves the selection intact. plan_handle and display_name are
-- copies taken at the last save or publish. A selection whose pointer matches
-- no subscription_plans row is reported as deleted.
--
-- organization_uuid uses NO ACTION (multiple cascade paths); deleting an
-- organization still removes these rows via api_publications.
-- =====================================================================
IF OBJECT_ID(N'dbo.api_publication_plan_mappings', N'U') IS NULL
CREATE TABLE dbo.api_publication_plan_mappings (
    organization_uuid      VARCHAR(40)  NOT NULL,
    publication_uuid       VARCHAR(40)  NOT NULL,   -- the api_publications row this belongs to, draft or live
    subscription_plan_uuid VARCHAR(40)  NOT NULL,
    plan_handle            VARCHAR(40)  NOT NULL,
    display_name           VARCHAR(255) NOT NULL,
    created_by             VARCHAR(200) NOT NULL,
    created_at             DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (organization_uuid, publication_uuid, subscription_plan_uuid),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (publication_uuid, organization_uuid)
        REFERENCES api_publications(uuid, organization_uuid) ON DELETE CASCADE
);

-- API Publication indexes
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publications_artifact' AND object_id = OBJECT_ID(N'dbo.api_publications'))
CREATE INDEX idx_api_publications_artifact ON dbo.api_publications(artifact_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publications_portal' AND object_id = OBJECT_ID(N'dbo.api_publications'))
CREATE INDEX idx_api_publications_portal ON dbo.api_publications(api_portal_uuid);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publication_contents_publication' AND object_id = OBJECT_ID(N'dbo.api_publication_contents'))
CREATE INDEX idx_api_publication_contents_publication ON dbo.api_publication_contents(publication_uuid);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publication_doc_mappings_publication' AND object_id = OBJECT_ID(N'dbo.api_publication_doc_mappings'))
CREATE INDEX idx_api_publication_doc_mappings_publication ON dbo.api_publication_doc_mappings(publication_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publication_doc_mappings_doc' AND object_id = OBJECT_ID(N'dbo.api_publication_doc_mappings'))
CREATE INDEX idx_api_publication_doc_mappings_doc ON dbo.api_publication_doc_mappings(doc_uuid);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publication_plan_mappings_publication' AND object_id = OBJECT_ID(N'dbo.api_publication_plan_mappings'))
CREATE INDEX idx_api_publication_plan_mappings_publication ON dbo.api_publication_plan_mappings(publication_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_publication_plan_mappings_plan' AND object_id = OBJECT_ID(N'dbo.api_publication_plan_mappings'))
CREATE INDEX idx_api_publication_plan_mappings_plan ON dbo.api_publication_plan_mappings(subscription_plan_uuid);

-- Subscriptions table (application-level subscriptions for any artifact type)
-- subscription_token: encrypted value (AES-256-GCM) for retrieval (legacy rows have hash)
-- subscription_token_hash: SHA-256 hash for uniqueness and gateway sync
IF OBJECT_ID(N'dbo.subscriptions', N'U') IS NULL
CREATE TABLE dbo.subscriptions (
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
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION on the organization and artifact+org edges to avoid the SQL Server
    -- multiple-cascade-paths restriction (error 1785). Subscriptions are still
    -- removed via the artifact_uuid -> artifacts CASCADE edge (which itself cascades
    -- from projects/organizations), so cleanup behavior is preserved.
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (artifact_uuid, organization_uuid)
        REFERENCES artifacts(uuid, organization_uuid) ON DELETE NO ACTION,
    UNIQUE(artifact_uuid, subscription_token_hash)
);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_token' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_token ON dbo.subscriptions(subscription_token_hash);
-- Supports list/count filters: WHERE organization_uuid = ? AND subscriber_id = ? (no artifact_uuid).
-- The unique constraint on (organization_uuid, artifact_uuid, application_id) is not ordered for this access path.
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_org_subscriber' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_org_subscriber ON dbo.subscriptions(organization_uuid, subscriber_id);
-- Enforce one subscription per application per artifact per org. Filtered to exclude NULL application_id
-- (token-based subscriptions) so all backends behave identically — SQL Server treats NULLs as equal
-- in a plain UNIQUE constraint, which would block multiple token-based subscriptions on the same artifact.
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'uq_subscriptions_org_artifact_app' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE UNIQUE INDEX uq_subscriptions_org_artifact_app ON dbo.subscriptions(organization_uuid, artifact_uuid, application_id) WHERE application_id IS NOT NULL;

-- Gateways table (scoped to organizations)
-- Must be created before deployments which references it
IF OBJECT_ID(N'dbo.gateways', N'U') IS NULL
CREATE TABLE dbo.gateways (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    version VARCHAR(30) NOT NULL DEFAULT '1.0',
    gateway_functionality_type VARCHAR(20) DEFAULT 'regular' NOT NULL,
    properties VARBINARY(MAX) NOT NULL,
    manifest VARBINARY(MAX),
    is_active SMALLINT DEFAULT 0,
    is_critical SMALLINT DEFAULT 0,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Gateway Endpoints table (links network endpoints to gateways)
IF OBJECT_ID(N'dbo.gateway_endpoints', N'U') IS NULL
CREATE TABLE dbo.gateway_endpoints (
    id INT IDENTITY(1,1) PRIMARY KEY,
    gateway_uuid VARCHAR(40) NOT NULL,
    url VARCHAR(255) NOT NULL,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE
);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_gateway_endpoints_gateway_uuid' AND object_id = OBJECT_ID(N'dbo.gateway_endpoints'))
CREATE INDEX idx_gateway_endpoints_gateway_uuid ON dbo.gateway_endpoints(gateway_uuid);

-- Artifact Gateway Mapping table (links artifacts to gateways)
IF OBJECT_ID(N'dbo.artifact_gateway_mappings', N'U') IS NULL
CREATE TABLE dbo.artifact_gateway_mappings (
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    gateway_uuid VARCHAR(40) NOT NULL,
    metadata VARBINARY(MAX),
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (organization_uuid, artifact_uuid, gateway_uuid),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785).
    -- Rows are cleaned up via the artifact CASCADE edge.
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE NO ACTION
);

-- Gateway Custom Policies table (org-scoped custom policies synced from gateway manifests)
IF OBJECT_ID(N'dbo.gateway_custom_policies', N'U') IS NULL
CREATE TABLE dbo.gateway_custom_policies (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    name VARCHAR(255) NOT NULL,
    display_name VARCHAR(255),
    version VARCHAR(30) NOT NULL,
    description VARCHAR(1023),
    policy_definition VARBINARY(MAX),
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, name, version)
);

-- Gateway Custom Policy Usages table (tracks which APIs use each custom policy)
IF OBJECT_ID(N'dbo.gateway_custom_policy_usages', N'U') IS NULL
CREATE TABLE dbo.gateway_custom_policy_usages (
    policy_uuid VARCHAR(40) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    PRIMARY KEY (policy_uuid, artifact_uuid),
    FOREIGN KEY (policy_uuid) REFERENCES gateway_custom_policies(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE
);

-- Gateway Tokens table
IF OBJECT_ID(N'dbo.gateway_tokens', N'U') IS NULL
CREATE TABLE dbo.gateway_tokens (
    uuid VARCHAR(40) PRIMARY KEY,
    gateway_uuid VARCHAR(40) NOT NULL,
    token_hash VARCHAR(255) NOT NULL,
    salt VARCHAR(255) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    revoked_by VARCHAR(200),
    revoked_at DATETIME2(7),
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE
);

-- Builds table (immutable rendered snapshots of an API's definition)
IF OBJECT_ID(N'dbo.builds', N'U') IS NULL
CREATE TABLE dbo.builds (
    uuid VARCHAR(40) PRIMARY KEY,
    build_id VARCHAR(40) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    content VARBINARY(MAX) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    metadata VARBINARY(MAX),
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    UNIQUE (artifact_uuid, build_id),
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid the SQL Server multiple-cascade-paths restriction
    -- (error 1785); organization deletes still reach builds through
    -- organizations -> artifacts -> builds.
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION
);

-- Artifact Deployments table (immutable deployment artifacts)
IF OBJECT_ID(N'dbo.deployments', N'U') IS NULL
CREATE TABLE dbo.deployments (
    uuid VARCHAR(40) PRIMARY KEY,
    display_name VARCHAR(255) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    gateway_uuid VARCHAR(40) NOT NULL,
    base_deployment_uuid VARCHAR(40),
    build_uuid VARCHAR(40),
    content VARBINARY(MAX) NOT NULL,
    metadata VARBINARY(MAX),
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    -- NO ACTION, with references cleared explicitly before a build is pruned:
    -- cleanup here is done in code, in dependency order, rather than left to the
    -- database (SQL Server also forbids further cascade paths onto this table).
    FOREIGN KEY (build_uuid) REFERENCES builds(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid the SQL Server multiple-cascade-paths restriction
    -- (error 1785). Organization deletes still reach deployments through
    -- organizations -> gateways -> deployments.
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE CASCADE,
    -- NO ACTION (not SET NULL): SQL Server forbids cascade actions on a
    -- self-referencing FK (error 1785, "may cause cycles"). Deployments for an
    -- artifact/gateway are deleted together in a single statement (or via the
    -- artifact/gateway CASCADE), so the referenced base row is removed in the
    -- same operation and no dangling reference remains.
    FOREIGN KEY (base_deployment_uuid) REFERENCES deployments(uuid) ON DELETE NO ACTION
);

-- Artifact Deployment Status table (current deployment state per artifact+Gateway)
IF OBJECT_ID(N'dbo.deployment_status', N'U') IS NULL
CREATE TABLE dbo.deployment_status (
    artifact_uuid VARCHAR(40) NOT NULL,
    organization_uuid VARCHAR(40) NOT NULL,
    gateway_uuid VARCHAR(40) NOT NULL,
    deployment_uuid VARCHAR(40) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'DEPLOYED',
    status_desired VARCHAR(20),
    performed_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    performed_by VARCHAR(200),
    status_reason VARCHAR(50),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (organization_uuid, artifact_uuid, gateway_uuid),
    -- Only the deployment_uuid edge cascades. The artifact/organization/gateway
    -- edges are NO ACTION to avoid the SQL Server multiple-cascade-paths
    -- restriction (error 1785). A status row is always removed when its
    -- referenced deployment is deleted, and deletes of an artifact, gateway or
    -- organization funnel through deployments
    -- (artifact/gateway -> deployments -> deployment_status), so no cleanup is lost.
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (gateway_uuid) REFERENCES gateways(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (deployment_uuid) REFERENCES deployments(uuid) ON DELETE CASCADE
);

-- LLM Provider Templates table
IF OBJECT_ID(N'dbo.llm_provider_templates', N'U') IS NULL
CREATE TABLE dbo.llm_provider_templates (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    group_id VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    managed_by VARCHAR(255) NOT NULL DEFAULT 'organization',
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    description VARCHAR(1023),
    configuration VARBINARY(MAX) NOT NULL,
    openapi_spec VARBINARY(MAX),
    is_latest SMALLINT NOT NULL DEFAULT 1,
    enabled SMALLINT NOT NULL DEFAULT 1,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, group_id, version),
    UNIQUE(organization_uuid, handle)
);

-- LLM Providers table
IF OBJECT_ID(N'dbo.llm_providers', N'U') IS NULL
CREATE TABLE dbo.llm_providers (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    description VARCHAR(1023),
    template_uuid VARCHAR(40) NOT NULL,
    openapi_spec VARBINARY(MAX),
    model_list VARBINARY(MAX),
    configuration VARBINARY(MAX) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785).
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (template_uuid) REFERENCES llm_provider_templates(uuid) ON DELETE NO ACTION,
    UNIQUE(organization_uuid, handle)
);

-- LLM Proxies table
IF OBJECT_ID(N'dbo.llm_proxies', N'U') IS NULL
CREATE TABLE dbo.llm_proxies (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    provider_uuid VARCHAR(40) NOT NULL,
    openapi_spec VARBINARY(MAX),
    configuration VARBINARY(MAX) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785).
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    FOREIGN KEY (provider_uuid) REFERENCES llm_providers(uuid) ON DELETE NO ACTION,
    UNIQUE(organization_uuid, handle)
);

-- MCP Proxies table
IF OBJECT_ID(N'dbo.mcp_proxies', N'U') IS NULL
CREATE TABLE dbo.mcp_proxies (
    uuid VARCHAR(40) PRIMARY KEY,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40),
    description VARCHAR(1023),
    configuration VARBINARY(MAX) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    organization_uuid VARCHAR(40) NOT NULL,
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785).
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

-- Agent Proxies table
IF OBJECT_ID(N'dbo.agent_proxies', N'U') IS NULL
CREATE TABLE dbo.agent_proxies (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    project_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    protocol VARCHAR(20) NOT NULL,
    description VARCHAR(1023),
    configuration VARBINARY(MAX) NOT NULL,
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    UNIQUE(organization_uuid, handle),
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785):
    -- organizations -> projects -> agent_proxies already cascades.
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE
);

-- GraphQL APIs table (core kind, same shape as rest_apis minus operations/channels)
IF OBJECT_ID(N'dbo.graphql_apis', N'U') IS NULL
CREATE TABLE dbo.graphql_apis (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    version VARCHAR(30) NOT NULL DEFAULT 'v1.0',
    project_uuid VARCHAR(40) NOT NULL,
    description VARCHAR(1023),
    configuration VARBINARY(MAX) NOT NULL,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    origin VARCHAR(20) NOT NULL DEFAULT 'control_plane',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    -- NO ACTION to avoid SQL Server multiple-cascade-paths restriction (error 1785).
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION,
    FOREIGN KEY (project_uuid) REFERENCES projects(uuid) ON DELETE CASCADE,
    UNIQUE(organization_uuid, handle)
);

IF OBJECT_ID(N'dbo.api_keys', N'U') IS NULL
CREATE TABLE dbo.api_keys (
    uuid VARCHAR(40) PRIMARY KEY,
    artifact_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    masked_api_key VARCHAR(8) NOT NULL,
    api_key_hashes VARBINARY(MAX) NOT NULL,
    status VARCHAR(20) NOT NULL DEFAULT 'active',
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    updated_by VARCHAR(200),
    updated_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    expires_at DATETIME2(7),
    issuer VARCHAR(255) NULL DEFAULT NULL,
    allowed_targets VARCHAR(255) NOT NULL DEFAULT 'ALL',
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE,
    UNIQUE(artifact_uuid, handle)
);

-- Application API Key mappings table
IF OBJECT_ID(N'dbo.application_api_key_mappings', N'U') IS NULL
CREATE TABLE dbo.application_api_key_mappings (
    application_uuid VARCHAR(40) NOT NULL,
    api_key_id VARCHAR(40) NOT NULL,
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (application_uuid, api_key_id),
    FOREIGN KEY (application_uuid) REFERENCES applications(uuid) ON DELETE CASCADE,
    FOREIGN KEY (api_key_id) REFERENCES api_keys(uuid) ON DELETE CASCADE
);

-- Application to artifacts mapping table
IF OBJECT_ID(N'dbo.application_artifact_mappings', N'U') IS NULL
CREATE TABLE dbo.application_artifact_mappings (
    application_uuid VARCHAR(40) NOT NULL,
    artifact_uuid VARCHAR(40) NOT NULL,
    created_by VARCHAR(200),
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    PRIMARY KEY (application_uuid, artifact_uuid),
    FOREIGN KEY (application_uuid) REFERENCES applications(uuid) ON DELETE CASCADE,
    FOREIGN KEY (artifact_uuid) REFERENCES artifacts(uuid) ON DELETE CASCADE
);

-- Indexes for better performance
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_projects_organization_id' AND object_id = OBJECT_ID(N'dbo.projects'))
CREATE INDEX idx_projects_organization_id ON dbo.projects(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_rest_apis_project_id' AND object_id = OBJECT_ID(N'dbo.rest_apis'))
CREATE INDEX idx_rest_apis_project_id ON dbo.rest_apis(project_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_artifact_uuid' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_artifact_uuid ON dbo.subscriptions(artifact_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_application_id' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_application_id ON dbo.subscriptions(application_id);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_organization_uuid' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_organization_uuid ON dbo.subscriptions(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_status' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_status ON dbo.subscriptions(status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscriptions_plan' AND object_id = OBJECT_ID(N'dbo.subscriptions'))
CREATE INDEX idx_subscriptions_plan ON dbo.subscriptions(subscription_plan_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_gateways_org' AND object_id = OBJECT_ID(N'dbo.gateways'))
CREATE INDEX idx_gateways_org ON dbo.gateways(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_gateway_tokens_status' AND object_id = OBJECT_ID(N'dbo.gateway_tokens'))
CREATE INDEX idx_gateway_tokens_status ON dbo.gateway_tokens(gateway_uuid, status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_gateway_tokens_hash' AND object_id = OBJECT_ID(N'dbo.gateway_tokens'))
CREATE INDEX idx_gateway_tokens_hash ON dbo.gateway_tokens(token_hash);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifact_deployments_created_at' AND object_id = OBJECT_ID(N'dbo.deployments'))
CREATE INDEX idx_artifact_deployments_created_at ON dbo.deployments(artifact_uuid, gateway_uuid, created_at);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifact_gw_created' AND object_id = OBJECT_ID(N'dbo.deployments'))
CREATE INDEX idx_artifact_gw_created ON dbo.deployments(organization_uuid, artifact_uuid, gateway_uuid, created_at DESC);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_deployments_base_id' AND object_id = OBJECT_ID(N'dbo.deployments'))
CREATE INDEX idx_deployments_base_id ON dbo.deployments(base_deployment_uuid) WHERE base_deployment_uuid IS NOT NULL;
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_deployment_status_deployment' AND object_id = OBJECT_ID(N'dbo.deployment_status'))
CREATE INDEX idx_deployment_status_deployment ON dbo.deployment_status(deployment_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_deployment_status_status' AND object_id = OBJECT_ID(N'dbo.deployment_status'))
CREATE INDEX idx_deployment_status_status ON dbo.deployment_status(status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifacts_org' AND object_id = OBJECT_ID(N'dbo.artifacts'))
CREATE INDEX idx_artifacts_org ON dbo.artifacts(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifacts_org_uuid' AND object_id = OBJECT_ID(N'dbo.artifacts'))
CREATE INDEX idx_artifacts_org_uuid ON dbo.artifacts(organization_uuid, uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_gateway_custom_policies_org' AND object_id = OBJECT_ID(N'dbo.gateway_custom_policies'))
CREATE INDEX idx_gateway_custom_policies_org ON dbo.gateway_custom_policies(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_gateway_custom_policy_usages_artifact' AND object_id = OBJECT_ID(N'dbo.gateway_custom_policy_usages'))
CREATE INDEX idx_gateway_custom_policy_usages_artifact ON dbo.gateway_custom_policy_usages(artifact_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_provider_templates_org' AND object_id = OBJECT_ID(N'dbo.llm_provider_templates'))
CREATE INDEX idx_llm_provider_templates_org ON dbo.llm_provider_templates(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_provider_templates_group' AND object_id = OBJECT_ID(N'dbo.llm_provider_templates'))
CREATE INDEX idx_llm_provider_templates_group ON dbo.llm_provider_templates(organization_uuid, group_id);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_provider_templates_latest' AND object_id = OBJECT_ID(N'dbo.llm_provider_templates'))
CREATE UNIQUE INDEX idx_llm_provider_templates_latest ON dbo.llm_provider_templates(organization_uuid, group_id) WHERE is_latest = 1;
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_providers_template' AND object_id = OBJECT_ID(N'dbo.llm_providers'))
CREATE INDEX idx_llm_providers_template ON dbo.llm_providers(template_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_providers_org' AND object_id = OBJECT_ID(N'dbo.llm_providers'))
CREATE INDEX idx_llm_providers_org ON dbo.llm_providers(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_proxies_project' AND object_id = OBJECT_ID(N'dbo.llm_proxies'))
CREATE INDEX idx_llm_proxies_project ON dbo.llm_proxies(project_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_proxies_provider_uuid' AND object_id = OBJECT_ID(N'dbo.llm_proxies'))
CREATE INDEX idx_llm_proxies_provider_uuid ON dbo.llm_proxies(provider_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_llm_proxies_org' AND object_id = OBJECT_ID(N'dbo.llm_proxies'))
CREATE INDEX idx_llm_proxies_org ON dbo.llm_proxies(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_mcp_proxies_project' AND object_id = OBJECT_ID(N'dbo.mcp_proxies'))
CREATE INDEX idx_mcp_proxies_project ON dbo.mcp_proxies(project_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_mcp_proxies_org' AND object_id = OBJECT_ID(N'dbo.mcp_proxies'))
CREATE INDEX idx_mcp_proxies_org ON dbo.mcp_proxies(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_agent_proxies_project' AND object_id = OBJECT_ID(N'dbo.agent_proxies'))
CREATE INDEX idx_agent_proxies_project ON dbo.agent_proxies(project_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_portals_org' AND object_id = OBJECT_ID(N'dbo.api_portals'))
CREATE INDEX idx_api_portals_org ON dbo.api_portals(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_graphql_apis_project' AND object_id = OBJECT_ID(N'dbo.graphql_apis'))
CREATE INDEX idx_graphql_apis_project ON dbo.graphql_apis(project_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_graphql_apis_org' AND object_id = OBJECT_ID(N'dbo.graphql_apis'))
CREATE INDEX idx_graphql_apis_org ON dbo.graphql_apis(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_keys_artifact' AND object_id = OBJECT_ID(N'dbo.api_keys'))
CREATE INDEX idx_api_keys_artifact ON dbo.api_keys(artifact_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_keys_status' AND object_id = OBJECT_ID(N'dbo.api_keys'))
CREATE INDEX idx_api_keys_status ON dbo.api_keys(status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_api_keys_expires_at' AND object_id = OBJECT_ID(N'dbo.api_keys'))
CREATE INDEX idx_api_keys_expires_at ON dbo.api_keys(expires_at) WHERE expires_at IS NOT NULL;
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_rest_apis_org' AND object_id = OBJECT_ID(N'dbo.rest_apis'))
CREATE INDEX idx_rest_apis_org ON dbo.rest_apis(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_applications_org' AND object_id = OBJECT_ID(N'dbo.applications'))
CREATE INDEX idx_applications_org ON dbo.applications(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_applications_project_id' AND object_id = OBJECT_ID(N'dbo.applications'))
CREATE INDEX idx_applications_project_id ON dbo.applications(organization_uuid, project_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_application_api_key_mappings_app_id' AND object_id = OBJECT_ID(N'dbo.application_api_key_mappings'))
CREATE INDEX idx_application_api_key_mappings_app_id ON dbo.application_api_key_mappings(application_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_application_api_key_mappings_key_id' AND object_id = OBJECT_ID(N'dbo.application_api_key_mappings'))
CREATE INDEX idx_application_api_key_mappings_key_id ON dbo.application_api_key_mappings(api_key_id);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_application_artifact_mappings_app_id' AND object_id = OBJECT_ID(N'dbo.application_artifact_mappings'))
CREATE INDEX idx_application_artifact_mappings_app_id ON dbo.application_artifact_mappings(application_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_application_artifact_mappings_artifact_id' AND object_id = OBJECT_ID(N'dbo.application_artifact_mappings'))
CREATE INDEX idx_application_artifact_mappings_artifact_id ON dbo.application_artifact_mappings(artifact_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_rest_apis_lifecycle_status' AND object_id = OBJECT_ID(N'dbo.rest_apis'))
CREATE INDEX idx_rest_apis_lifecycle_status ON dbo.rest_apis(lifecycle_status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_plans_org' AND object_id = OBJECT_ID(N'dbo.subscription_plans'))
CREATE INDEX idx_subscription_plans_org    ON dbo.subscription_plans(organization_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_plans_status' AND object_id = OBJECT_ID(N'dbo.subscription_plans'))
CREATE INDEX idx_subscription_plans_status ON dbo.subscription_plans(status);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_plan_limits_plan' AND object_id = OBJECT_ID(N'dbo.subscription_plan_limits'))
CREATE INDEX idx_subscription_plan_limits_plan ON dbo.subscription_plan_limits(subscription_plan_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_plan_conditions_org' AND object_id = OBJECT_ID(N'dbo.subscription_plan_conditions'))
CREATE INDEX idx_subscription_plan_conditions_org ON dbo.subscription_plan_conditions(organization_uuid, condition_id);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifact_subscription_plans_plan' AND object_id = OBJECT_ID(N'dbo.artifact_subscription_plans'))
CREATE INDEX idx_artifact_subscription_plans_plan ON dbo.artifact_subscription_plans(subscription_plan_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_builds_artifact' AND object_id = OBJECT_ID(N'dbo.builds'))
CREATE INDEX idx_builds_artifact ON dbo.builds(artifact_uuid, organization_uuid, created_at);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_deployments_build' AND object_id = OBJECT_ID(N'dbo.deployments'))
CREATE INDEX idx_deployments_build ON dbo.deployments(build_uuid);

-- EventHub tables for multi-replica HA sync and gateway event propagation.
-- Keyed columns are bounded NVARCHAR to stay within SQL Server index-key limits.
IF OBJECT_ID(N'dbo.gateway_states', N'U') IS NULL
CREATE TABLE dbo.gateway_states (
    gateway_id VARCHAR(40) PRIMARY KEY,
    version_id NVARCHAR(255) NOT NULL DEFAULT '',
    updated_at DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (gateway_id) REFERENCES dbo.gateways(uuid) ON DELETE CASCADE
);

IF OBJECT_ID(N'dbo.events', N'U') IS NULL
CREATE TABLE dbo.events (
    gateway_id VARCHAR(40) NOT NULL,
    processed_timestamp DATETIME2(7) NOT NULL DEFAULT SYSUTCDATETIME(),
    originated_timestamp DATETIME2(7) NOT NULL,
    entity_type NVARCHAR(255) NOT NULL,
    action NVARCHAR(20) NOT NULL CHECK(action IN ('CREATE', 'UPDATE', 'DELETE')),
    entity_id NVARCHAR(255) NOT NULL,
    event_id NVARCHAR(64) NOT NULL,
    event_data NVARCHAR(MAX) NOT NULL,
    PRIMARY KEY (gateway_id, event_id),
    FOREIGN KEY (gateway_id) REFERENCES dbo.gateway_states(gateway_id) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_events_gateway_id_processed_timestamp' AND object_id = OBJECT_ID(N'dbo.events'))
CREATE INDEX idx_events_gateway_id_processed_timestamp ON dbo.events(gateway_id, processed_timestamp);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_events_entity' AND object_id = OBJECT_ID(N'dbo.events'))
CREATE INDEX idx_events_entity ON dbo.events(entity_type, entity_id);

-- Audit table
IF OBJECT_ID(N'dbo.audit', N'U') IS NULL
CREATE TABLE dbo.audit (
    uuid VARCHAR(40) PRIMARY KEY,
    action VARCHAR(50) NOT NULL,
    resource_uuid VARCHAR(40) NOT NULL,
    resource_type VARCHAR(50),
    organization_uuid VARCHAR(40) NOT NULL,
    performed_by VARCHAR(200),
    performed_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifact_gateway_mappings_artifact' AND object_id = OBJECT_ID(N'dbo.artifact_gateway_mappings'))
CREATE INDEX idx_artifact_gateway_mappings_artifact ON dbo.artifact_gateway_mappings(artifact_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_artifact_gateway_mappings_gateway' AND object_id = OBJECT_ID(N'dbo.artifact_gateway_mappings'))
CREATE INDEX idx_artifact_gateway_mappings_gateway ON dbo.artifact_gateway_mappings(gateway_uuid);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_audit_org' AND object_id = OBJECT_ID(N'dbo.audit'))
CREATE INDEX idx_audit_org ON dbo.audit(organization_uuid);

-- Secrets table for encrypted secret management
IF OBJECT_ID(N'dbo.secrets', N'U') IS NULL
CREATE TABLE dbo.secrets (
    uuid              VARCHAR(40)    NOT NULL PRIMARY KEY,
    organization_uuid VARCHAR(40)    NOT NULL,
    handle            VARCHAR(40)    NOT NULL,
    display_name              VARCHAR(255)   NOT NULL,
    description       VARCHAR(1023),
    ciphertext        VARBINARY(MAX) NOT NULL,
    hash              VARCHAR(255)   NOT NULL,
    data_version      VARCHAR(20)    NOT NULL DEFAULT '1.0',
    type              VARCHAR(20)    NOT NULL DEFAULT 'GENERIC',
    provider          VARCHAR(20)    NOT NULL DEFAULT 'IN_BUILT',
    status            VARCHAR(20)    NOT NULL DEFAULT 'ACTIVE',
    created_at        DATETIME2(7)   NOT NULL DEFAULT SYSUTCDATETIME(),
    created_by        VARCHAR(255),
    updated_at        DATETIME2(7)   NOT NULL DEFAULT SYSUTCDATETIME(),
    updated_by        VARCHAR(255),
    CONSTRAINT uq_secrets_org_handle UNIQUE (organization_uuid, handle),
    CONSTRAINT fk_secrets_org FOREIGN KEY (organization_uuid) REFERENCES dbo.organizations(uuid) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_secrets_updated_at' AND object_id = OBJECT_ID(N'dbo.secrets'))
CREATE INDEX idx_secrets_updated_at ON dbo.secrets(updated_at);

IF OBJECT_ID(N'dbo.secret_scopes', N'U') IS NULL
CREATE TABLE dbo.secret_scopes (
    secret_uuid VARCHAR(40) NOT NULL,
    scope       VARCHAR(30) NOT NULL,
    scope_value VARCHAR(40) NOT NULL,
    CONSTRAINT pk_secret_scopes PRIMARY KEY (secret_uuid, scope, scope_value),
    CONSTRAINT fk_secret_scopes_secret FOREIGN KEY (secret_uuid) REFERENCES dbo.secrets(uuid) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_secret_scopes_scope' AND object_id = OBJECT_ID(N'dbo.secret_scopes'))
CREATE INDEX idx_secret_scopes_scope ON dbo.secret_scopes(scope, scope_value);

-- Org-level managed secret metadata (e.g. per API portal webhook secret).
-- The secret values themselves live in webhook_secrets, one row per rotation version.
IF OBJECT_ID(N'dbo.webhook_secrets_metadata', N'U') IS NULL
CREATE TABLE dbo.webhook_secrets_metadata (
    uuid              VARCHAR(40)    NOT NULL PRIMARY KEY,
    organization_uuid VARCHAR(40)    NOT NULL,
    handle            VARCHAR(40)    NOT NULL,
    name              VARCHAR(255)   NOT NULL,
    type              VARCHAR(20)    NOT NULL DEFAULT 'PORTAL',
    last_version      INT            NOT NULL DEFAULT 0,
    data_version      VARCHAR(20)    NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    updated_by        VARCHAR(200),
    updated_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    CONSTRAINT uq_webhook_secrets_metadata_org_handle UNIQUE (organization_uuid, handle),
    CONSTRAINT fk_webhook_secrets_metadata_org FOREIGN KEY (organization_uuid) REFERENCES dbo.organizations(uuid) ON DELETE CASCADE
);

-- Versioned, encrypted webhook secret values. Rows are immutable once written
-- (rotation inserts a new version), so there are no updated_* columns.
IF OBJECT_ID(N'dbo.webhook_secrets', N'U') IS NULL
CREATE TABLE dbo.webhook_secrets (
    uuid              VARCHAR(40)    NOT NULL PRIMARY KEY,
    secret_uuid  VARCHAR(40)    NOT NULL,
    secret_version    INTEGER        NOT NULL,
    secret_enc        VARBINARY(MAX) NOT NULL,
    secret_hash       VARCHAR(255)   NOT NULL,
    masked_secret     VARCHAR(255)   NOT NULL,
    data_version      VARCHAR(20)    NOT NULL DEFAULT '1.0',
    created_by        VARCHAR(200),
    created_at        DATETIME2(7)   DEFAULT SYSUTCDATETIME(),
    CONSTRAINT uq_webhook_secrets_secret_version UNIQUE (secret_uuid, secret_version),
    CONSTRAINT fk_webhook_secrets_secret FOREIGN KEY (secret_uuid) REFERENCES dbo.webhook_secrets_metadata(uuid) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_webhook_secrets_secret_hash' AND object_id = OBJECT_ID(N'dbo.webhook_secrets'))
CREATE INDEX idx_webhook_secrets_secret_hash ON dbo.webhook_secrets(secret_hash);

-- Pre-computed secret handle references per deployed artifact per gateway.
IF OBJECT_ID(N'dbo.artifact_secret_refs', N'U') IS NULL
CREATE TABLE dbo.artifact_secret_refs (
    organization_uuid VARCHAR(40)   NOT NULL,
    artifact_uuid     VARCHAR(40)   NOT NULL,
    secret_handle     VARCHAR(40)   NOT NULL,
    gateway_id        VARCHAR(40)   NOT NULL DEFAULT '',
    created_at        DATETIME2(7)  NOT NULL DEFAULT SYSUTCDATETIME(),
    CONSTRAINT pk_artifact_secret_refs PRIMARY KEY (organization_uuid, artifact_uuid, secret_handle, gateway_id),
    CONSTRAINT fk_asr_org     FOREIGN KEY (organization_uuid) REFERENCES dbo.organizations(uuid) ON DELETE NO ACTION,
    CONSTRAINT fk_asr_artifact FOREIGN KEY (artifact_uuid)    REFERENCES dbo.artifacts(uuid)     ON DELETE NO ACTION
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_asr_org_handle' AND object_id = OBJECT_ID(N'dbo.artifact_secret_refs'))
CREATE INDEX idx_asr_org_handle ON dbo.artifact_secret_refs(organization_uuid, secret_handle);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_asr_org_gateway' AND object_id = OBJECT_ID(N'dbo.artifact_secret_refs'))
CREATE INDEX idx_asr_org_gateway ON dbo.artifact_secret_refs(organization_uuid, gateway_id);

-- Maps our internal user UUID to the IdP actor identity. Audit columns store the
-- UUID; events resolve it back to idp_id, responses to display_name (else idp_id).
-- No FK; no empty-idp_id rows.
-- display_name is the user's human-readable name, taken from the configured token
-- claim (auth.claim_mappings.display_name) for display only; NULL until a token
-- carries it, and never used for matching or authorization.
IF OBJECT_ID(N'dbo.user_idp_references', N'U') IS NULL
CREATE TABLE dbo.user_idp_references (
    uuid         VARCHAR(40)   PRIMARY KEY,
    idp_id       VARCHAR(255)  NOT NULL UNIQUE,
    created_at   DATETIME2(7)  DEFAULT SYSUTCDATETIME(),
    display_name NVARCHAR(255) NULL
);

-- User-to-organization membership, populated on org onboarding.
IF OBJECT_ID(N'dbo.user_organization_mappings', N'U') IS NULL
CREATE TABLE dbo.user_organization_mappings (
    user_uuid  VARCHAR(40)  NOT NULL,
    org_uuid   VARCHAR(40)  NOT NULL,
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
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
IF OBJECT_ID(N'dbo.meters', N'U') IS NULL
CREATE TABLE dbo.meters (
    uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    handle VARCHAR(40) NOT NULL,
    display_name VARCHAR(255) NOT NULL,
    description VARCHAR(1023),
    type VARCHAR(20) NOT NULL,
    type_key VARCHAR(255),
    filter_fields VARBINARY(MAX) NOT NULL,
    source_updated_at DATETIME2(7) NOT NULL,
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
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
-- organization_uuid uses NO ACTION (multiple cascade paths); deleting an
-- organization still removes these rows via subscription_plans.
IF OBJECT_ID(N'dbo.subscription_plan_pricing', N'U') IS NULL
CREATE TABLE dbo.subscription_plan_pricing (
    subscription_plan_uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    currency VARCHAR(3) NOT NULL,
    billing_period VARCHAR(20) NOT NULL,
    prices VARBINARY(MAX) NOT NULL,
    created_at DATETIME2(7) NOT NULL,
    FOREIGN KEY (subscription_plan_uuid) REFERENCES subscription_plans(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION
);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_plan_pricing_org' AND object_id = OBJECT_ID(N'dbo.subscription_plan_pricing'))
CREATE INDEX idx_subscription_plan_pricing_org ON dbo.subscription_plan_pricing(organization_uuid);

-- Billing state of a paid subscription (monetization), from the API Portal, which sends it with
-- subscription.created and every subscription.billing_updated event. A free subscription has no
-- row. billing_updated_at is the occurred_at of the event last applied, so a late event is
-- ignored.
-- organization_uuid uses NO ACTION (multiple cascade paths); deleting an
-- organization still removes these rows via subscriptions.
IF OBJECT_ID(N'dbo.subscription_billing', N'U') IS NULL
CREATE TABLE dbo.subscription_billing (
    subscription_uuid VARCHAR(40) PRIMARY KEY,
    organization_uuid VARCHAR(40) NOT NULL,
    billing_status VARCHAR(20) NOT NULL,
    billing_customer_id VARCHAR(255) NOT NULL,
    billing_subscription_id VARCHAR(255) NOT NULL,
    billing_updated_at DATETIME2(7) NOT NULL,
    created_at DATETIME2(7) DEFAULT SYSUTCDATETIME(),
    FOREIGN KEY (subscription_uuid) REFERENCES subscriptions(uuid) ON DELETE CASCADE,
    FOREIGN KEY (organization_uuid) REFERENCES organizations(uuid) ON DELETE NO ACTION
);
IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_subscription_billing_org' AND object_id = OBJECT_ID(N'dbo.subscription_billing'))
CREATE INDEX idx_subscription_billing_org ON dbo.subscription_billing(organization_uuid);

-- Service accounts: non-human identities that exchange a client ID and secret
-- for a short-lived platform JWT. client_id is globally unique because the
-- token endpoint receives no organization. Roles are expanded at each exchange.
IF OBJECT_ID(N'dbo.service_accounts', N'U') IS NULL
CREATE TABLE dbo.service_accounts (
    uuid                   VARCHAR(40)   NOT NULL PRIMARY KEY,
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
    last_used_at           DATETIME2(7),
    last_used_ip           VARCHAR(45),
    secret_regenerated_at  DATETIME2(7),
    secret_regenerated_by  VARCHAR(200),
    data_version           VARCHAR(20)   NOT NULL DEFAULT '1.0',
    created_by             VARCHAR(200),
    created_at             DATETIME2(7)  DEFAULT SYSUTCDATETIME(),
    updated_by             VARCHAR(200),
    updated_at             DATETIME2(7)  DEFAULT SYSUTCDATETIME(),
    CONSTRAINT uq_service_accounts_org_handle UNIQUE (organization_uuid, handle),
    CONSTRAINT uq_service_accounts_client_id UNIQUE (client_id),
    CONSTRAINT fk_service_accounts_org FOREIGN KEY (organization_uuid) REFERENCES dbo.organizations(uuid) ON DELETE CASCADE
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_service_accounts_org' AND object_id = OBJECT_ID(N'dbo.service_accounts'))
CREATE INDEX idx_service_accounts_org ON dbo.service_accounts(organization_uuid);

-- Revocation watermarks for service-account tokens: one row per account, not
-- per token. Every revoke bumps service_accounts.token_version, and a token
-- carrying a version below min_token_version is rejected.
-- DELIBERATE: no FOREIGN KEY to service_accounts or organizations. The row must
-- outlive a hard delete of either, or a token minted just before the delete
-- would pass on any replica that loaded its cache afterwards. Pruned by expires_at.
IF OBJECT_ID(N'dbo.service_account_revocations', N'U') IS NULL
CREATE TABLE dbo.service_account_revocations (
    account_uuid       VARCHAR(40)   NOT NULL PRIMARY KEY,
    organization_uuid  VARCHAR(40)   NOT NULL,
    min_token_version  INTEGER       NOT NULL,
    expires_at         DATETIME2(7)  NOT NULL,
    revoked_by         VARCHAR(200),
    revoked_at         DATETIME2(7)  DEFAULT SYSUTCDATETIME()
);

IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = N'idx_service_account_revocations_expires_at' AND object_id = OBJECT_ID(N'dbo.service_account_revocations'))
CREATE INDEX idx_service_account_revocations_expires_at ON dbo.service_account_revocations(expires_at);
