/*
 * Copyright (c) 2024-2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

const path = require('node:path');

// Hardcoded URL prefix the whole portal mounts itself under (see ROUTE.BASE_PATH).
// Single-sourced here so the invocation-URL builders below and the route mount in
// app.js can't disagree about it.
const PORTAL_BASE_PATH = '/api-portal';
// API Portal API base segment and version — single source of truth for the
// invocation prefix `/api/v0.9`. Change these two to bump the base segment
// (e.g. apiv2) or version (e.g. v2) everywhere.
const API_PORTAL_BASE_SEGMENT = 'api';
const API_PORTAL_VERSION = 'v0.9';
// Express route prefix for API Portal REST routes, e.g. '/api/v0.9' (relative to the
// mount prefix). Kept prefix-free: it names the version base only.
const API_PORTAL_BASE_PATH = `/${API_PORTAL_BASE_SEGMENT}/${API_PORTAL_VERSION}`;
// Builder for the fully-qualified API Portal base path used in server-side URL
// generation — includes the mount prefix, so URLs it builds are reachable through the
// reverse proxy (e.g. `/api-portal/api/v0.9`). The orgId argument is accepted for
// backward-compatibility but not used — org context is resolved from the
// token/session, not the URL.
const apiPortalOrgPath = (_orgId) => `${PORTAL_BASE_PATH}/${API_PORTAL_BASE_SEGMENT}/${API_PORTAL_VERSION}`;
// The API Portal OpenAPI spec. It is read at runtime (routing, request validation,
// scope checks), so it lives under resources/, not docs/. Resolved from this file
// rather than process.cwd() so it is found whatever the working folder is.
const OPENAPI_SPEC_PATH = path.join(
    __dirname, '..', '..', 'resources', 'openapi', 'api-portal-openapi-spec-v0.9.yaml'
);

module.exports = {
    OPENAPI_SPEC_PATH,
    // Allowed algorithms for IdP JWT verification.
    JWT_ASYMMETRIC_ALGORITHMS: ['RS256', 'RS384', 'RS512', 'PS256'],
    API_PORTAL_API: {
        BASE_SEGMENT: API_PORTAL_BASE_SEGMENT,
        VERSION: API_PORTAL_VERSION,
        BASE_PATH: API_PORTAL_BASE_PATH,
        orgPath: apiPortalOrgPath,
    },
    IMAGE: 'image',
    STYLE: 'style',
    TEXT: 'text',
    CHARSET_UTF8: 'utf-8',
    FILE_NAME_PARAM: '&fileName=',
    ORG_ID_PARAM: '&orgId=',
    API_ICON: 'api-icon',
    API_TEMPLATE_FILE_NAME: '/assets?type=IMAGE&fileName=',
    API_TYPE_QUERY: '/assets?type=',
    BASE_URL: 'https://localhost:',
    BASE_URL_NAME: 'baseUrl',
    ORG_ID: 'orgId',
    ORG_IDENTIFIER: 'idpRefId',
    ORG_HANDLE: 'orgHandle',
    ACCESS_TOKEN: 'accessToken',
    REFRESH_TOKEN: 'refreshToken',
    USER_ID: 'sub',
    SYSTEM_ACTOR: 'system',
    BASIC_HEADER: 'basicAuthHeader',
    API_STATUS: {
        PUBLISHED: "PUBLISHED",
        DEPRECATED: "DEPRECATED"
    },
    API_WORKFLOW_STATUS: {
        DRAFT: "DRAFT",
        PUBLISHED: "PUBLISHED",
    },
    API_WORKFLOW_CONTENT_TYPE: {
        ARAZZO: "ARAZZO",
        MD: "MD",
    },
    AGENT_VISIBILITY: {
        VISIBLE: "VISIBLE",
        HIDDEN: "HIDDEN",
    },
    SUBSCRIPTION_STATUS: {
        ACTIVE: "ACTIVE",
        INACTIVE: "INACTIVE",
    },
    API_KEY_STATUS: {
        ACTIVE: "ACTIVE",
        REVOKED: "REVOKED",
    },
    API_TYPE: {
        REST: "RestApi",
        SOAP: "SOAP",
        MCP: "Mcp",
        WS: "WS",
        WEBSUB: "WebSubApi",
        GRAPHQL: "GRAPHQL",
        AGENT: "Agent",
    },
    // Types with their own REST family (/mcp-servers, /agents). /apis never serves them.
    DEDICATED_FAMILY_TYPES: ["Mcp", "Agent"],
    // kind: Agent values. spec.types says how an agent is used; an interface type says
    // how it is called.
    AGENT_USE_TYPES: {
        API: "API",
        EVENT: "EVENT",
        LOCAL: "LOCAL",
    },
    AGENT_INTERFACE_TYPES: {
        A2A: "A2A",
        REST: "REST",
        EVENT: "EVENT",
    },
    // kind: Agent document format version.
    AGENT_API_VERSION: "api-portal.api-platform.wso2.com/v1alpha1",
    // Display labels for well-known REST agent protocols, matched case-insensitively.
    // Presentation only: an unknown protocol is accepted and shown as written.
    AGENT_PROTOCOL_LABELS: {
        OPENAI_CHAT_COMPLETIONS: "OpenAI Chat Completions",
        OPENAI_CHAT: "OpenAI Chat Completions",
        OPENAI_RESPONSES: "OpenAI Responses",
        AGENT_PROTOCOL: "Agent Protocol",
        AG_UI: "AG-UI",
    },
    // Length limits for kind: Agent fields (columns or display). Never echoed in errors.
    AGENT_FIELD_LIMITS: {
        handle: 255,
        skillId: 128,
        displayName: 255,
        version: 30,
        description: 1023,
        url: 255,
        protocol: 64,
        protocolVersion: 32,
        modelField: 128,
        referenceId: 255,
        agentId: 255,
        // Most values walked in one document (scalars included), counting each alias expansion.
        documentNodes: 100000,
        // Deepest nesting allowed in the agent document.
        documentDepth: 64,
        // Total length of all keys and text values in the agent document, each alias copy counted.
        documentText: 1000000,
    },
    DOC_TYPES: {
        DOC_ID: 'DOC_',
        DOCLINK_ID: 'LINK_',
        API_LANDING: 'MARKETING',
        API_DEFINITION: 'API_DEFINITION',
        SCHEMA_DEFINITION: 'SCHEMA_DEFINITION',
        // A2A Agent Card of an agent interface (stored as uploaded).
        AGENT_CARD: 'AGENT_CARD',
        // AsyncAPI document of an agent's EVENT interface (stored as uploaded).
        AGENT_EVENT_DEFINITION: 'AGENT_EVENT_DEFINITION',
        // Markdown that says how to run a LOCAL agent yourself (upload field localDefinition).
        AGENT_LOCAL_DEFINITION: 'AGENT_LOCAL_DEFINITION',
        IMAGES: 'IMAGE',
        DOCUMENT: 'DOCUMENT',
        LINK: "DOC_LINK",
        DOCS: {
            HOW_TO: 'HowTo',
            SAMPLES: 'Samples',
            PUBLIC_FORUM: 'PublicForum',
            SUPPORT_FORUM: 'SupportForum',
            OTHER: 'Other',
            API_DEFINITION: 'Specification'
        }
    },
    // Types the /assets endpoints may write or delete; API_DEFINITION and SCHEMA_DEFINITION are never content.
    CONTENT_TYPES: {
        FIXED: ['MARKETING', 'IMAGE'],
        // Any category name, as an upload stores it from docs/<Folder>/; the match is exact, so no wildcards.
        DOC_PATTERN: /^DOC_.+$/s,
    },
    MIME_TYPES: {
        HTML: 'text/html',
        TEXT: 'text/plain',
        JSON: 'application/json',
        YAML: 'application/x-yaml',
        XML: 'application/xml',
        CSS: 'text/css',
        JAVASCRIPT: 'application/javascript',
        PNG: 'image/png',
        JPEG: 'image/jpeg',
        SVG: 'image/svg+xml',
        ICO: 'image/x-icon',
        PDF: 'application/pdf',
        CONYEMT_TYPE_OCT: 'application/octet-stream',
        CONYEMT_TYPE: 'Content-Type',
        CONTENT_DISPOSITION: 'Content-Disposition',
        Cache_Control: 'Cache-Control',
    },

    SCOPES: {
        ADMIN: 'admin',
        DEVELOPER: 'dev',
        // Same any-of scope groups the admin `/api/v0.9/mcp-servers*` OpenAPI security
        // requirements declare per operation (resources/openapi/api-portal-openapi-spec-v0.9.yaml) — reused
        // here so the MCP registry protocol routes (mcpRegistryRoute.js) grant access to
        // exactly the same principals as the equivalent admin CRUD operation.
        MCP_CREATE: ['dp:mcp_server:create', 'dp:mcp_server:manage'],
        MCP_UPDATE: ['dp:mcp_server:update', 'dp:mcp_server:manage'],
        MCP_DELETE: ['dp:mcp_server:delete', 'dp:mcp_server:manage'],
    },

    FILE_EXTENSIONS: {
        HTML: '.html',
        JSON: '.json',
        CSS: '.css',
        JAVASCRIPT: '.js',
        PNG: '.png',
        JPEG: '.jpeg',
        JPG: '.jpg',
        SVG: '.svg',
        ICO: '.ico',
        PDF: '.pdf',
        HBS: '.hbs',
        MD: '.md',
        GIF: '.gif',
        YAML: '.yaml',
        YML: '.yml',
        XML: '.xml'
    },
    KEY_MANAGERS: {
        INTERNAL_KEY_MANAGER: '_internal_key_manager',
        RESIDENT_KEY_MANAGER: 'Resident Key Manager',
        APP_DEV_STS_KEY_MANAGER: '_appdev_sts_key_manager_',
    },
    TOKEN_TYPES: {
        API_KEY: 'API_KEY',
        OAUTH: 'OAUTH',
        BASIC: 'BASIC'
    },
    ROUTE: {
        // Hardcoded URL prefix the whole portal mounts itself under. A reverse proxy
        // forwards only `${BASE_PATH}/*` to this service, so every server-generated
        // route, static mount, cookie path, redirect target, OpenAPI server base, and
        // asset URL is scoped under it. Referenced everywhere — never repeat the literal.
        // Kept out of `organization.handle` (and every other root path segment) by the
        // reserved-word check in src/config/configLoader.js so an org can never shadow it.
        BASE_PATH: PORTAL_BASE_PATH,
        STYLES: '/styles',
        TECHNICAL_STYLES: '/technical-styles',
        TECHNICAL_SCRIPTS: '/technical-scripts',
        IMAGES: '/images',
        IMAGES_PATH: '/images/',
        DEFAULT: '/',
        MOCK: '/mock',
        API_LISTING_PAGE: '/apis',
        API_FILE_PATH: '/apis/',
        API_LANDING_PAGE_PATH: '/api/',
        API_DOCS_PATH: '/docs/',
        API_PORTAL_CONFIGURE: ['/*/settings'],
        API_PORTAL_API_LISTING: '/*/apis',
        API_PORTAL_TECHNICAL_PAGES: ['*/application'],
        VIEWS_PATH: "/views/",
        // Fixed page-access gates enforced by ensureAuthenticated.js — not user-configurable.
        // config.pageAccessRules.authenticated/authorized (deployer-supplied, via config.toml)
        // are merged on TOP of these, never replace them.
        SYSTEM_AUTHENTICATED_PAGES: [
            '**/applications',
            '**/applications/**',
            '**/api-keys',
            '**/api-keys?**',
            '**/oauth2-keys',
            '**/oauth2-keys?**',
            '**/subscriptions',
            '**/usage',
            '**/billing',
            '**/billing/**',
            '/*/settings',
            // The settings page's view-scoped LLM instruction endpoints (settingsRoute.js).
            '/*/views/*/llms-config',
            '/*/views/*/llms.txt/preview',
        ],
        SYSTEM_AUTHORIZED_PAGES: [
            '**/applications',
            '**/applications/**',
            '**/api-keys',
            '**/api-keys?**',
            '**/oauth2-keys',
            '**/oauth2-keys?**',
            '**/subscriptions',
            '**/usage',
            '**/billing',
            '**/billing/**',
            '/*/settings',
            // The settings page's view-scoped LLM instruction endpoints (settingsRoute.js).
            '/*/views/*/llms-config',
            '/*/views/*/llms.txt/preview',
        ],
    },
    ROLES: {
        ADMIN: 'admin',
        SUBSCRIBER: 'subscriber',
        ROLE_CLAIM: 'roles',
        GROUP_CLAIM: 'groups',
        ORGANIZATION_CLAIM: 'orgClaimName'
    },
    FILE_TYPE: {
        LAYOUT: 'layout',
        TEMPLATE: 'template',
        LLMS_CONFIG: 'llms-config',
    },
    // The literal fileType values util.readFilesInDirectory assigns when unzipping an
    // uploaded theme (style/layout/partial/markDown/template/image) — used to scope
    // theme reset/replace to just these rows, leaving llms-config untouched.
    THEME_FILE_TYPES: ['style', 'layout', 'partial', 'markDown', 'template', 'image'],
    KEY_TYPE: {
        PRODUCTION: 'PRODUCTION',
        SANDBOX: 'SANDBOX',
    },
    FILE_NAME: {
        MAIN: 'main.hbs',
        PAGE: 'page.hbs',
        API_MD_CONTENT_FILE_NAME: 'api-content.md',
        API_HBS_CONTENT_FILE_NAME: 'api-content.hbs',
        API_DOC_MD: 'api-doc.md',
        API_DOC_HBS: 'api-doc.hbs',
        API_CONTENT_PARTIAL_NAME: "api-content",
        API_DOC_PARTIAL_NAME: "api-doc",
        API_DEFINITION_FILE_NAME: 'definition.json',
        API_DEFINITION_YAML_FILE_NAME: 'definition.yaml',
        SCHEMA_DEFINITION_FILE_NAME: 'definition.json',
        SCHEMA_DEFINITION_YAML_FILE_NAME: 'definition.yaml',
        API_SPECIFICATION_PATH: 'specification',
        API_DEFINITION_GRAPHQL: 'definition.graphql',
        API_DEFINITION_XML: 'definition.xml',
        LLMS_CONFIG: 'llms-config.json',
    },
    ARTIFACT_DIR: {
        WEB: 'web',
        DOCS: 'docs',
    },
    // Created for each new organization when auto_create_subscription_plans is on. A plan with no
    // conditions is unlimited.
    DEFAULT_SUBSCRIPTION_PLANS: [
        {
            "handle": "Bronze",
            "displayName": "Bronze",
            "description": "Allows 1000 requests per minute",
            "conditions": [
                { "id": "requests", "type": "request-count", "params": { "limits": [{ "count": 1000, "timeAmount": 1, "timeUnit": "MINUTE" }], "onExceed": "reject" } },
            ],
        },
        {
            "handle": "Silver",
            "displayName": "Silver",
            "description": "Allows 2000 requests per minute",
            "conditions": [
                { "id": "requests", "type": "request-count", "params": { "limits": [{ "count": 2000, "timeAmount": 1, "timeUnit": "MINUTE" }], "onExceed": "reject" } },
            ],
        },
        {
            "handle": "Gold",
            "displayName": "Gold",
            "description": "Allows 5000 requests per minute",
            "conditions": [
                { "id": "requests", "type": "request-count", "params": { "limits": [{ "count": 5000, "timeAmount": 1, "timeUnit": "MINUTE" }], "onExceed": "reject" } },
            ],
        },
        {
            "handle": "Unlimited",
            "displayName": "Unlimited",
            "description": "Allows unlimited requests",
            "conditions": [],
        },
        {
            "handle": "AsyncUnlimited",
            "displayName": "AsyncUnlimited",
            "description": "Allows unlimited requests for Async APIs",
            "conditions": [],
        }
    ],
    ERROR_MESSAGE: {
        ORG_NOT_FOUND: "Failed to load organization",
        ORG_CREATE_ERROR: "Error while creating organization",
        ORG_UPDATE_ERROR: "Error while updating organization",
        ORG_DELETE_ERROR: "Erro while deleting organization",
        ORG_CONTENT_NOT_FOUND: "Organization content not found",
        ORG_CONTENT_UPDATE_ERROR: "Error while updating organization content",
        ORG_CONTENT_DELETE_ERROR: "Error while deleting organization content",
        ORG_CONTENT_CREATE_ERROR: "Error while creating organization content",
        API_CREATE_ERROR: "Error while creating API",
        API_UPDATE_ERROR: "Error while updating API",
        API_DELETE_ERROR: "Error while deleting API",
        API_CONTENT_NOT_FOUND: "API content not found",
        API_CONTENT_UPDATE_ERROR: "Error while updating API content",
        API_CONTENT_DELETE_ERROR: "Error while deleting API content",
        API_CONTENT_CREATE_ERROR: "Error while creating API content",
        API_DOCS_LIST_ERROR: "Error while fetching API docs",
        API_LISTING_LOAD_ERROR: "Error while loading API listing",
        IDP_NOT_FOUND: "Failed to load IDP",
        IDP_CREATE_ERROR: "Error while creating IDP",
        IDP_UPDATE_ERROR: "Error while updating IDP",
        IDP_DELETE_ERROR: "Error while deleting IDP",
        API_NOT_IN_ORG: "API does not belong to given organization",
        UNAUTHENTICATED: "Unauthorized access, please log in again",
        FORBIDDEN: "You do not have permission to access this resource",
        LABEL_DELETE_ERROR: "Error while deleting label",
        LABEL_RETRIEVE_ERROR: "Error while deleting label",
        LABEL_CREATE_ERROR: "Error while creating labels",
        LABEL_UPDATE_ERROR: "Error while updating labels",
        VIEW_CREATE_ERROR: "Error while creating view",
        VIEW_UPDATE_ERROR: "Error while updating view",
        VIEW_DELETE_ERROR: "Error while deleting view",
        VIEW_RETRIEVE_ERROR: "Error while fetching view",
        SUBSCRIPTION_PLAN_CREATE_ERROR: "Error while creating subscription plan",
        SUBSCRIPTION_PLAN_NOT_FOUND: "Subscription plan not found",
        APPLICATION_CREATE_ERROR: "Error while creating application",
        APPLICATION_UPDATE_ERROR: "Error while updating application",
        APPLICATION_DELETE_ERROR: "Error while deleting application",
        APPLICATION_RETRIEVE_ERROR: "Error while fetching application",
        SUBSCRIPTION_CREATE_ERROR: "Error while creating subscription",
        SUBSCRIPTION_RETRIEVE_ERROR: "Error while retrieving subscription",
        SUBSCRIPTION_DELETE_ERROR: "Error while deleting subscription",
        KEY_MAPPING_CREATE_ERROR: "Error while creating key mapping",
        KEY_MAPPING_RETRIEVE_ERROR: "Error while retrieving key mapping",
        KEY_MAPPING_DELETE_ERROR: "Error while deleting key mapping",
        KEY_MANAGER_CREATE_ERROR: "Error while creating key manager",
        KEY_MANAGER_UPDATE_ERROR: "Error while updating key manager",
        KEY_MANAGER_DELETE_ERROR: "Error while deleting key manager",
        KEY_MANAGER_RETRIEVE_ERROR: "Error while retrieving key manager",
        KEY_MANAGER_NOT_FOUND: "Key manager not found",
        OAUTH2_KEY_CREATE_ERROR: "Error while generating OAuth2 key",
        OAUTH2_KEY_UPDATE_ERROR: "Error while updating OAuth2 key",
        OAUTH2_KEY_DELETE_ERROR: "Error while deleting OAuth2 key",
        OAUTH2_KEY_RETRIEVE_ERROR: "Error while retrieving OAuth2 key",
        OAUTH2_KEY_NOT_FOUND: "OAuth2 key not found",
        // An application holds at most one key per key type. The sentence says what
        // to do about it rather than only that it failed. The key type is left out
        // on purpose: the picker already disables the choices that would land here,
        // so by the time anyone reads this they are looking at a direct API call.
        OAUTH2_KEY_ALREADY_ASSOCIATED: "A key is already associated with this application. Remove it to associate another.",
        APPLICATION_NOT_FOUND: "Application not found",
        OAUTH2_KEY_OPERATION_UNSUPPORTED: "The key manager does not support this operation",
        OAUTH2_KEY_TOKEN_ERROR: "Error while generating the access token",
        WEBHOOK_SUBSCRIBER_CREATE_ERROR: "Error while creating webhook subscriber",
        WEBHOOK_SUBSCRIBER_UPDATE_ERROR: "Error while updating webhook subscriber",
        WEBHOOK_SUBSCRIBER_DELETE_ERROR: "Error while deleting webhook subscriber",
        WEBHOOK_SUBSCRIBER_RETRIEVE_ERROR: "Error while retrieving webhook subscriber",
        WEBHOOK_SUBSCRIBER_NOT_FOUND: "Webhook subscriber not found",
        ACCESS_KEY_CREATE_ERROR: "Error while creating the Access Key",
        ACCESS_KEY_DELETE_ERROR: "Error while deleting the Access Key",
        ACCESS_KEY_RETRIEVE_ERROR: "Error while retrieving Access Keys",
        ACCESS_KEY_NOT_FOUND: "Key not found in this Access Key",
        ACCESS_KEY_GROUP_NOT_FOUND: "Access Key not found",
        ACCESS_KEY_ORG_NOT_FOUND: "Organization not found",
        ERR_SUB_EXIST: "ERR_SUB_EXIST",
        ERR_KEY_EXIST: "ERR_KEY_EXIST",
        ERR_BILLING_CATALOG: "ERR_BILLING_CATALOG",
        ERR_WORKFLOW_EXIST: "ERR_WORKFLOW_EXIST",
        UNAUTHORIZED_ORG: "You are not authorized to access this organization",
        UNAUTHORIZED_API: "You are not authorized to access this API",
        API_NOT_FOUND: "Requested API not found",
        API_WORKFLOW_CREATE_ERROR: "Error while creating API workflow",
        API_WORKFLOW_UPDATE_ERROR: "Error while updating API workflow",
        API_WORKFLOW_DELETE_ERROR: "Error while deleting API workflow",
        API_WORKFLOW_RETRIEVE_ERROR: "Error while fetching API workflow",
        API_WORKFLOW_NOT_FOUND: "API workflow not found",
        COMMON_AUTH_ERROR_MESSAGE: "User is not authenticated to perform this request",
        COMMON_ERROR_MESSAGE: "Oops! Something went wrong",
        COMMON_PAGE_NOT_FOUND_ERROR_MESSAGE: "Requested page not found!"
    },
    ERROR_CODE: {
        400: "Bad Request",
        401: "Unauthenticated",
        403: "Forbidden",
        404: "Not Found",
        500: "Internal Server Error"
    },
    CUSTOMIZABLE_FILES: [
        'header',
        'footer',
        'main',
        'home',
        'api-listing',
        'api-detail-banner',
        'api-content',
        'apis-md',
        'api-landing-md',
        'llms-txt',
    ],
    DEFAULT_PROFILE_IMAGE_URL: 'https://raw.githubusercontent.com/wso2/docs-bijira/refs/heads/main/en/devportal-theming/profile.svg',
}
