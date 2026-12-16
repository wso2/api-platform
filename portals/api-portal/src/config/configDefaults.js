/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

'use strict';

/**
 * DEFAULTS is the source of truth for the config shape and its default values.
 * Every value here mirrors what configs/config-template.toml documents. Keys are
 * camelCase — configs/config.toml uses snake_case and is converted to camelCase
 * on load (see configLoader.js) before being merged over this struct.
 *
 * Effective config precedence: DEFAULTS  →  configs/config.toml (with any
 * {{ env }} / {{ file }} references resolved — see configLoader.js). There is
 * no separate, automatic APIP_AP_* env-var override layer; an env var only
 * takes effect where config.toml explicitly references it.
 */
const DEFAULTS = {
    server: {
        port: 9543,
        // Canonical public origin (scheme://host[:port]) of this portal. Used
        // ONLY to build the absolute URLs embedded in a generated agent prompt,
        // so those URLs don't depend on the request's (forgeable) Host header.
        // Empty = fall back to the request origin.
        baseUrl: 'https://localhost:9543',
        // Single listener on server.port; https.enabled toggles whether it
        // terminates TLS. enabled=false serves plain HTTP on that port — for when
        // a trusted upstream terminates TLS. cert_file/key_file are required only
        // when enabled=true (no self-signed fallback).
        https: {
            enabled: false,
            certFile: './resources/security/client-truststore.pem',
            keyFile: './resources/security/private-key.pem',
            // Same field names/shape as platform-api's and ai-workspace's
            // HTTPSListener (Go) for cross-component consistency, even though
            // this listener is served by Node's own tls stack. minimumProtocolVersion
            // / maximumProtocolVersion use the "TLS1_2".."TLS1_3" vocabulary; ciphers
            // and ecdhCurves are comma-separated (converted to Node's colon-delimited
            // `ciphers`/`ecdhCurve` options in tlsOptions.js) rather than Node-native
            // colon-delimited strings directly in config.
            minimumProtocolVersion: 'TLS1_2',
            maximumProtocolVersion: 'TLS1_3',
            // Empty means Node's own default cipher set/order applies. Only affects
            // TLS 1.2 and below — TLS 1.3 suite selection is not configurable.
            ciphers: '',
            // Classical curves only by default. Prepend the hybrid post-quantum
            // group "X25519MLKEM768" (FIPS 203 ML-KEM-768 + X25519, Node 22+/
            // OpenSSL 3.2+) as an explicit opt-in once clients reaching this
            // listener are confirmed to support it, e.g.
            // "X25519MLKEM768,X25519,P-256" — a client that doesn't offer the
            // hybrid group falls back to a later classical entry in this same
            // list, so opting in never breaks a legacy peer. See
            // js-post-quantum-cryptography.md.
            ecdhCurves: 'X25519,P-256',
        },
        // Outbound access control for destinations that come from tenant or user
        // input: try-it targets, key managers created through the API, webhook
        // subscriber URLs and the developer token proxy. Destinations configured in
        // this file (IdP, Platform API, billing, [[key_manager]] entries) are never
        // subject to it. See utils/destinationGuard.js.
        networkSecurity: {
            accessControl: {
                enabled: true,
                mode: 'deny',           // deny: listed hosts refused; allow: only listed hosts permitted
                hostnames: [],          // RE2 patterns, matched against the whole hostname
                // Tightens, never widens, each feature's own allow_private_endpoints.
                denyPrivateNetworks: false,
                // The portal follows no redirects on these calls; kept for parity
                // with the other components' access_control sections.
                maxRedirects: 0,
                allowedSchemes: ['http', 'https'],
            },
        },
    },
    logging: {
        level: 'info',   // debug | info | warn | error
        format: 'text',  // text | json
        consoleOnly: true,
    },
    // Outbound HTTP(S) client settings for this portal's own server-side calls to
    // other services: Platform API login, IDP/key-manager token endpoints, and
    // webhook delivery. See src/config/httpClientOptions.js. The "Try It" proxy
    // (tryout.* above/below) keeps its own destination-guarded client but layers this
    // same tls block on top — see tryoutProxyService.js.
    httpClient: {
        // Reuse TCP+TLS handshakes across requests to the same host instead of
        // paying a fresh one per call.
        keepAlive: true,
        maxSockets: 50,
        maxFreeSockets: 10,
        timeoutMs: 10000,
        tls: {
            // Same field names/shape/vocabulary as server.https above — see that
            // block's comments. Enforced by Node's tls stack on the OUTBOUND side
            // here rather than the inbound listener.
            minimumProtocolVersion: 'TLS1_2',
            maximumProtocolVersion: 'TLS1_3',
            ciphers: '',
            ecdhCurves: 'X25519,P-256',
        },
    },
    // driver selects the dialect adapter in db/driver.js. Aliases are accepted
    // and normalized at startup (see db/rebind.js DRIVER_ALIASES), so any spelling
    // platform-api takes works here too: sqlite3 -> sqlite, postgresql/pgx ->
    // postgres, sqlserver -> mssql.
    database: {
        driver: 'sqlite',        // sqlite | postgres | mssql
        path: './api-portal.db', // SQLite only
        // Connection settings below apply to both server-backed dialects
        // (PostgreSQL and SQL Server); SQLite uses `path` instead.
        host: 'localhost',
        port: 5432,              // 1433 for SQL Server
        name: 'api_portal',
        user: '',
        password: '',
        // TLS: disable | require | verify-ca | verify-full (PostgreSQL). On SQL Server, verify-full maps to
        // encrypt + server-certificate verification (see db/adapters/mssqlAdapter.js).
        sslMode: 'disable',
        sslRootCert: './resources/security/ca.pem',  // CA cert — used by verify-ca / verify-full
        // Connection pool — PostgreSQL / MSSQL only. Same defaults both adapters
        // used before this was configurable.
        maxOpenConns: 50,  // matches platform-api's max_open_conns naming
        minOpenConns: 2,
        poolIdleTimeoutMs: 10000,
        poolConnectionTimeoutMs: 30000,
        poolRequestTimeoutMs: 30000,  // MSSQL only — per-query execution timeout
    },
    // The /health and /ready endpoints (see src/health/). Durations use the Go
    // notation ("3s", "500ms") the other components' health settings use; the
    // loader adds a parsed millisecond twin (cacheTtlMs, checkTimeoutMs, ...) for
    // each one.
    health: {
        // How often the checks run in the background; a probe is answered from the
        // latest result, and one older than 2 x cacheTtl + the longest check timeout is
        // reported as stalled.
        cacheTtl: '3s',
        // Peer addresses (IP or CIDR) allowed to call the endpoints. Empty, or "*"
        // alone, allows every client. A comma-separated string
        // is accepted too, so one env var can carry the list.
        allowedClients: [],
        database: {
            checkTimeout: '2s',   // bound on the check's own round trip
            failureWindow: '30s', // how far back outcomes of real queries count
            failureRatio: 0.5,    // failed share of attempts that means "down"
            minAttempts: 5,       // attempts needed before the ratio decides
            idlePeriod: '10s',    // with too few queries to decide, the check pings once per period
            poolSaturation: 0.9,  // share of the pool in use, with callers waiting
            poolWaitLimit: '5s',  // how long saturation may last before "down"
        },
    },
    security: {
        encryptionKey: '',
        sessionSecret: '',
    },
    // Shared-key S2S auth for platform-api publishing + self-registration calls.
    // Portal compares sha256(raw) against `hash`; a match grants only the
    // platform-api-system role's dp:*:manage scopes (see role-to-scope-mapping.yaml).
    // Empty disables the instance key; OAuth / session paths keep working. Portal Access
    // Keys (portalAccessKeys below) are SharedKeys too: turning off all shared-key auth
    // also needs portalAccessKeys.enabled = false.
    internalAuth: {
        hash: '',
    },
    // Authentication — HOW a token is verified: a mode gate plus the two backends it
    // selects between, local (default) and idp. What a verified token may DO is
    // authorization, which lives in its own mode-independent section below.
    auth: {
        // "local" — username/password validated against the Platform API control
        // plane (auth.local below). "idp" — external OIDC IDP (auth.idp below).
        mode: 'local',   // local | idp
        // The org identifier the IdP asserts at SSO login — the expected VALUE of the
        // claim named by claimMappings.organization below, which is what incoming
        // tokens are matched against (ensureAuthenticated.belongsToTargetOrg). Stored
        // on the organization row as idp_ref_id, where token claims are compared
        // against it.
        //
        // Applied at startup only: seeded with the organization and re-applied on
        // every later boot (seederService.reconcileIdpOrgId), which makes this setting
        // the single writer of that field — the admin API refuses to change it. Empty
        // means "use organization.handle" for a fresh organization (the common case,
        // incl. the platform-api-managed mode where the org_handle claim IS the
        // handle) and "leave the stored value alone" for an existing one, so dropping
        // the setting never silently resets it. Matched verbatim against the claim, so
        // it is NOT lowercased, unlike the handle.
        idpOrgId: '',
        // JWT claim name mappings — which token claim carries each field.
        // Dot-notation supported for nested claims (e.g. "realm_access.roles").
        claimMappings: {
            organization: 'org_name',   // claim carrying the org ID
            // Optional claim carrying the organization's human-readable name. Used only
            // when an organization is provisioned from a claim (multi-organization mode):
            // its URL handle and display name are derived from it. Empty — or absent from
            // the token — derives both from the organization claim above instead.
            orgName: '',
            // Optional claim carrying the organization's URL handle (e.g. WSO2 IS's
            // org_handle). Provisioning uses it as the handle as-is when it is a valid,
            // unreserved one; otherwise the handle is derived as above.
            orgHandle: '',
            roles: 'roles',             // claim carrying the user's roles
            groups: 'groups',
            // Claim carrying the user's human-readable name (OIDC "name"), stored beside
            // the user's IdP id; responses show it as createdBy/updatedBy. Optional: a
            // token without it still works, and responses fall back to the IdP id.
            displayName: 'name',
        },
        // Authorization — what a VERIFIED token may do. Deliberately outside both
        // auth.local and auth.idp: a token carries the same roles claim whether the
        // portal verified it against a JWKS endpoint or against the Platform API's
        // public key, so these settings apply in every auth mode. (They used to live
        // as auth.role_validation and auth.idp.roles, which made role configuration
        // reachable only in idp mode even though both branches of
        // ensureAuthenticated read it.)
        authorization: {
            // Master switch for REST-API (/api/v0.9) authorization. When false, an
            // authenticated caller satisfies every operation's declared scope list —
            // an explicit development opt-out, never the default.
            enabled: true,
            // How a REST request's effective scopes are derived:
            //   "role"  — (default) by expanding the token's roles claim through
            //             roleToScopeMapping. Works for every issuer: an external IDP
            //             emits the roles its estate is organized around and has no
            //             reason to mint dp:* scopes, and the Platform API mints its
            //             own ap_* role names, which the shipped table aliases.
            //   "scope" — from the token's own scope claim. Use this when the issuer
            //             mints dp:* scopes directly (an Asgardeo tenant set up with
            //             production/scripts/register_asgardeo_scopes.sh, or the
            //             Platform API in local auth mode).
            mode: 'role',   // scope | role
            // Path to the role-to-scope grant table (YAML). Required when
            // mode = "role", so it has a default rather than being empty: the shipped
            // table is baked into the image at ./resources (Dockerfile's COPY . .,
            // WORKDIR /app), and the same relative path resolves for `npm start` from
            // the project root. docker-compose.yaml points this at the mounted,
            // operator-editable copy under /etc/api-portal instead.
            roleToScopeMapping: './resources/role-to-scope-mapping.yaml',
            // Per-page role-tier gating (ensurePermission in ensureAuthenticated.js):
            // requires the caller's roles claim to name the tier a page demands.
            // Distinct from `enabled` above, which governs REST scopes — collapsing
            // the two would mean an operator turning page gating off also silently
            // turned REST scope enforcement off.
            pageRoleValidation: false,   // was: auth.role_validation
            // Which role name, as it appears in the token's roles claim, grants each
            // of the portal's two access tiers. Was auth.idp.roles, despite being read in
            // local mode too (authController.js's login). A third tier, superAdmin, used
            // to gate the earlier api portal's /portal pages; those are not served here, so
            // it guarded nothing and was removed.
            portalRoles: {
                admin: 'admin',
                subscriber: 'Internal/subscriber',
            },
        },
        // Local auth backend (the Platform API control plane) — used when
        // mode = "local". Validates username/password and verifies its JWTs.
        local: {
            platformApiUrl: '',
            // Filesystem path to the Platform API's RS256 public key PEM
            // ([platform_api.auth.jwt].public_key) — the portal reads this file
            // to verify Platform API-issued tokens.
            publicKeyPath: '',
            tlsSkipVerify: false,
        },
        // OIDC identity provider — used when mode = "idp".
        idp: {
            // The OIDC endpoints below have NO default on purpose. They describe whichever
            // identity provider a deployment actually uses, so there is no value that is
            // right anywhere but one specific machine — and a wrong-but-present default is
            // worse than an absent one: it applies silently. These used to ship pointing at
            // https://localhost:9443 (a WSO2 IS on the same host) and http://localhost:9543,
            // so an operator who set auth.mode = "idp" and missed one key got a portal that
            // booted normally and then failed the login round-trip against a host that was
            // never there, with nothing naming the key that was missing.
            //
            // Left empty, they are caught at startup instead — see validateIdpConfig in
            // configLoader.js, which refuses to boot in idp mode without them.
            issuer: '',
            authorizationUrl: '',
            tokenUrl: '',
            userInfoUrl: '',
            clientId: '',
            clientSecret: '',
            audience: '',
            callbackUrl: '',
            scope: 'openid profile email',
            signUpUrl: '',
            logoutUrl: '',
            logoutRedirectUri: '',
            certificate: '',
            jwksUrl: '',
            // Development only: accept a plain-http jwks_url on localhost or *.localhost.
            allowLocalHttpJwks: false,
            // Multi-organization mode, for IDPs that issue each organization's tokens
            // under its own issuer and signing keys. issuerTemplate is the per-organization
            // issuer with the organization's id as {org}, e.g.
            // "https://idp.example.com/o/{org}/oauth2/token"; a bearer token whose `iss`
            // fits it is verified against jwksUrlTemplate with the same {org} filled in
            // (or jwksUrl when that is empty), and the claim named by templateOrgClaim
            // (claimMappings.organization when empty) must equal that {org}. Both
            // templates empty — the default — means a single issuer: every token must
            // match `issuer` above and is verified against jwksUrl.
            issuerTemplate: '',
            jwksUrlTemplate: '',
            templateOrgClaim: '',
            tokenRefreshTimeoutMs: 10000,
            silentSso: true,     // was: advanced.disableSilentSSO, inverted
            orgCallback: false,  // was: advanced.disableOrgCallback, inverted
            // Maps ?fidp=<key> query param to IDP identifier for federated login hints
            // (authController.js#login -> passportConfig.js's authorizationParams). Only
            // takes effect in OIDC mode. Kept out of config-template.toml since it's not
            // part of the default experience.
            fidp: {
                google: 'google',
                github: 'github',
                microsoft: 'microsoft',
                enterprise: 'EnterpriseIDP',
                email: 'LOCAL',
            },
        },
    },
    // Deployer-supplied ADDITIONS to the fixed system page-access lists — merged on top
    // of constants.js's ROUTE.SYSTEM_AUTHENTICATED_PAGES/SYSTEM_AUTHORIZED_PAGES by
    // ensureAuthenticated.js, never a replacement for them. Empty by default.
    pageAccessRules: {
        authenticated: [],
        authorized: [],
    },
    // The single organization this portal instance serves. One shared database can
    // hold many organizations, each served by its own portal instance, but a given
    // instance is pinned to exactly one: every page route, REST request, and
    // background worker is scoped to `handle`, and anything resolving to a different
    // organization is rejected. See src/utils/orgContext.js. The organization is
    // seeded on first startup if it doesn't exist yet (src/services/seederService.js).
    organization: {
        // Handle (URL slug) of this instance's organization — the {orgHandle}
        // segment of /{orgHandle}/views/{viewName}. Mirrors platform-api's
        // [platform_api.auth.file.organization] id/display_name pair; in local-auth
        // mode this MUST match that `id`, since it is what the Platform API puts in
        // the org_handle claim of the tokens this portal verifies.
        //
        // Deliberately EMPTY rather than 'default': configLoader.js refuses to start
        // when it is unset (design mode excepted). A shipped default would make that
        // check unreachable and turn a deployment that forgot to configure its
        // organization — the shared-database case this pin exists for — into one that
        // silently adopts, and seeds, an organization named 'default'. The packaged
        // configs/config.toml supplies the value for a normal single-tenant install.
        handle: '',
        // Display name used only when seeding the organization for the first time.
        // Never overwrites an existing organization's name, so an admin's later edit
        // via the settings UI survives restarts. Empty means "use the handle"
        // (orgContext.getDisplayName) — a fixed default here would seed an
        // organization named 'Default' whatever its handle is.
        displayName: '',
        // Deprecated alias for `handle`, kept so an existing config.toml setting
        // default_name keeps working. Resolved (with a warning) in configLoader.js.
        defaultName: '',
        autoCreateSubscriptionPlans: true,
        // API Portal identifier this portal instance is pinned to.
        // Resolved by the config.toml template before reaching this default.
        // Set APIP_AP_ORGANIZATION_PORTAL_ID for cloud/K8s deployments, or override
        // organization.portal_id in a local config file for on-premise. When neither
        // is set the template resolves to 'portal_id'.
        portalId: '',
    },
    // Multi-organization mode. Off (the default) — the portal serves only the
    // organization above, exactly as described there. On — one portal serves every
    // organization under its portal_id: page URLs, org claims and the organization APIs
    // resolve to whichever organization they name, not only the configured one (which
    // stays the default and fallback). Takes effect in auth.mode = "idp" only; local
    // auth stays single-organization.
    //
    // Assumes this deployment owns its portal_id: several instances may share it only
    // as replicas with identical configuration, since any instance may serve any
    // organization under it. Other deployments may share the database under a
    // different portal_id. See src/utils/orgContext.js.
    multiOrganization: {
        enabled: false,
    },
    // Portal Access Keys (docs/administer/portal-access-keys.md): keys organization admins
    // make in Settings for their control planes. Also off, whatever this says, while the
    // database lacks their tables (an upgraded Postgres or SQL Server database the schema
    // file has not been re-run on); see src/utils/portalAccessKeys.js.
    portalAccessKeys: {
        enabled: true,
        // How many keys one Portal Access Key may hold at once: the one in use, plus new ones
        // added by rotating it. At least 2, or a key could never be rotated.
        maxKeysPerGroup: 3,
    },
    // Sections the Settings page leaves out: 'webhooks', 'portal-access-keys'
    // (SETTINGS_SECTIONS in configLoader.js). Display only: webhook deliveries, keys already
    // made and the REST API keep working. To turn the keys themselves off, see
    // portalAccessKeys above.
    settings: {
        hiddenSections: [],
    },
    // Which artifact types this portal serves. An allowlist: a type not listed here
    // gets no nav entry, no landing-page section, and 404s on its routes. Any
    // combination is valid, and a new artifact type is a new entry rather than a
    // new enum value. Defaults to all of them — an operator narrows, never widens.
    // Unknown entries are rejected at startup (see configLoader) so a typo can't
    // silently drop a type.
    artifacts: {
        enabledTypes: ['apis', 'mcp-servers', 'api-workflows'],
    },
    designMode: {
        enabled: false,
        pathToLayout: './src/defaultContent/',
        apiSamplesPath: './samples/apis/',
        mcpSamplesPath: './samples/mcps/',
        subscriptionPlansPath: './samples/subscription-plans.yaml',
        applicationsPath: './samples/applications.yaml',
    },
    webhooks: {
        delivery: {
            pollIntervalMs: 2000,
            batchSize: 50,
            signatureToleranceSec: 300,
            // Skips certificate verification for webhook delivery only, e.g. to a
            // self-signed subscriber. Development only.
            tlsSkipVerify: false,
        },
    },
    // When true, Settings hides the Monetization section (Billing, Meters, Usage & Revenue) and the
    // plan dialog's Paid plan option. Billing already set up keeps working.
    monetization: {
        disabled: false,
    },
    // Billing providers (Stripe, Moesif). The keys are entered in Settings › Billing, not here.
    billing: {
        stripe: {
            baseUrl: 'https://api.stripe.com',
            // Every request and every webhook endpoint the portal creates is pinned to this
            // version, so the shape of Stripe's objects and events does not change under it.
            apiVersion: '2024-06-20',
            // How old, in seconds, the signature of a Stripe event sent to the portal may be. An
            // older event is refused, so a processed one cannot be sent again later.
            webhookSignatureToleranceSec: 300,
        },
        moesif: {
            baseUrl: 'https://api.moesif.com',
            // Moesif's own endpoint for Stripe events, registered in Stripe alongside the portal's.
            stripeWebhookUrl: 'https://api.moesif.net/v1/partners/stripe',
            // How many plan prices this portal instance creates in Moesif at the same time, when a
            // paid plan is offered on an API. Lower it if Moesif refuses calls as too many (it
            // allows 500 management calls a minute).
            maxParallelPrices: 4,
            // Moesif keys set for the whole portal instead of in billing setup. Both or neither;
            // not allowed in multi-organization mode.
            collectorApplicationId: '',
            managementKey: '',
        },
        // Limits for calls to Stripe and Moesif.
        client: {
            timeoutMs: 15000,
            maxRequestBytes: 1048576,   // 1 MiB
            maxResponseBytes: 5242880,  // 5 MiB
            // Whether Stripe and Moesif may be reached on a private or loopback address. OFF by
            // default, as both are public services; a deployment that reaches them through a
            // stand-in on its own network opts in. Link-local and cloud-metadata addresses stay
            // blocked either way.
            allowPrivateEndpoints: false,
        },
    },
    // Upload and archive-extraction limits.
    uploads: {
        maxBytes: 10485760,     // 10 MiB — single upload / single archive entry
        maxTotalBytes: 52428800, // 50 MiB — total extracted per archive
        maxZipEntries: 500,
        maxDepth: 10,
    },
    // API "Try It" proxy — see src/services/tryoutProxyService.js.
    tryout: {
        enabled: true,
        // Whether http:// (not just https://) registered endpoints may be called.
        // Registered endpoints are operator-controlled, and self-hosted gateways
        // are commonly plain http behind a TLS-terminating ingress.
        allowHttpEndpoints: true,
        // Whether an endpoint resolving into a private/loopback range may be
        // called. OFF by default — deny-by-default: the registered-endpoint
        // allowlist cannot protect against an endpoint that was itself
        // registered to point at an internal service, so the IP denylist is the
        // only control for that case and an operator must opt in explicitly.
        //
        // Self-hosted gateways commonly do live on a private address
        // (docker-compose service name, cluster IP, localhost); such a
        // deployment sets allow_private_endpoints = true after confirming that
        // only intended services are reachable from the portal.
        //
        // Link-local and cloud-metadata addresses stay blocked either way.
        allowPrivateEndpoints: false,
        // Skip TLS verification for the upstream endpoint. Development only.
        tlsSkipVerify: false,
        timeoutMs: 15000,
        maxRequestBytes: 1048576,   // 1 MiB
        maxResponseBytes: 5242880,  // 5 MiB
    },
    // OAuth2 key generation via Dynamic Client Registration — the key managers
    // the portal may register clients on. An array of tables in TOML:
    //
    //   [[api_portal.key_manager]]
    //   id = "thunder-local"; name = "ThunderID"; type = "thunderid"
    //   registration_endpoint / token_endpoint / authorize_endpoint = "..."
    //     [api_portal.key_manager.auth]
    //     method = "client_credentials"; client_id = "..."
    //     client_secret = '{{ env "THUNDER_CLIENT_SECRET" }}'
    //
    // Empty by default: no key manager means GET /key-managers/metadata returns
    // an empty list and POST /oauth2-keys has nothing to register against, which
    // is the correct posture for a portal whose operator has not configured one.
    // Validated at startup by src/config/keyManagerConfig.js — see
    // src/keymanagers/ for the drivers each `type` activates.
    keyManager: [],
    // Deployment-wide resource bounds for key manager calls (the provisioning
    // token request and the DCR calls alike).
    //
    // Only bounds live here. Whether a given key manager may be reached over
    // plain http, on a private/loopback address, or without TLS verification is
    // set per key manager — `allow_http_endpoints`, `allow_private_endpoints`
    // and `insecure_skip_verify` on its own [[api_portal.key_manager]] entry.
    // Each describes one host, so a global value would hand the loosest setting
    // to every key manager configured.
    keyManagerClient: {
        timeoutMs: 10000,
        maxRequestBytes: 1048576,   // 1 MiB
        maxResponseBytes: 1048576,  // 1 MiB — a DCR response is small
    },
    // The outbound posture for key managers created through the REST API / the
    // Settings UI, which — unlike an [[api_portal.key_manager]] entry — cannot
    // set their own.
    //
    // Global rather than per key manager, which is the opposite of how the TOML
    // entries work, and deliberately so: these hosts are chosen by whoever holds
    // an admin token, not by whoever deployed the portal. Letting each row widen
    // its own reach would make the address guard something an API caller can
    // switch off, on exactly the endpoints that guard exists for. All three
    // default off, so an API-created key manager must use https on a public
    // address with a valid certificate until an operator says otherwise —
    // typically to point a development portal at an identity server on localhost.
    keyManagerProvisioning: {
        allowPrivateEndpoints: false,
        allowHttpEndpoints: false,
        insecureSkipVerify: false,
    },
    developer: {
        // Internal/debug knob for the /portal REST router's response validation
        // strictness (express-openapi-validator) — 'off' | 'strict' | 'log-only'. Not
        // meant for typical deployment config, so kept out of config-template.toml.
        // See src/routes/api/apiPortalRouter.js#resolveValidateResponsesOpt.
        openApiResponseValidation: 'off',
    },
};

module.exports = { DEFAULTS };
