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

/*
 * Auth pipeline for the spec-driven API Portal REST router (/api/v0.9).
 *
 *   authResolver  →  OpenAPI validator (calls OAuth2Security / apiKeyAuth)  →  handler
 *
 * `authResolver` runs once per API Portal REST request and resolves credentials in the
 * order: local session → bearer → api-key → mTLS. It populates `req.auth` with
 * `{ mode, scopes, preauthorized, userId, rawSub }` but does NOT enforce scopes —
 * that is the job of `OAuth2Security`, which the validator invokes with the
 * operation-declared scope list. `userId` is the durable user_idp_references uuid
 * (what flows into created_by/updated_by); `rawSub` is the original, unresolved
 * IDP `sub` claim, kept around for telemetry/analytics that need the real identity
 * rather than the internal bookkeeping uuid.
 *
 */

const { safeDecodeJwt, getNestedClaim } = require('../utils/jwtDecode');
const { jwtVerify } = require('jose');
const { getJwksResolver } = require('../utils/jwksResolver');

const { config } = require('../config/configLoader');
const constants = require('../utils/constants');
const logger = require('../config/logger');
const { verifyPlatformJwtClaims, decodePlatformJwtClaims } = require('../utils/platformJwt');
const { accessTokenPresent, refreshAccessToken, verifyWithCertificate, resolveOrgIdp } = require('../utils/tokenUtil');
const orgDao = require('../dao/organizationDao');
const orgContext = require('../utils/orgContext');
const { matchOrgIssuer } = require('../utils/orgIssuer');
const userIdpReferenceDao = require('../dao/userIdpReferenceDao');
const { effectiveScopes, isAuthorizationEnabled, isRoleMode } = require('./authorization');
const { CustomError, NotFoundError } = require('../utils/errors/customErrors');
const userOrganizationMappingDao = require('../dao/userOrganizationMappingDao');
const sharedKeyAuth = require('./sharedKeyAuth');
// Portal Access Keys are loaded on first use (a SharedKey that isn't the instance key),
// so this module doesn't open the database driver when it is loaded.
let portalAccessKeyAuthModule;
const portalAccessKeyAuth = () => {
    if (!portalAccessKeyAuthModule) portalAccessKeyAuthModule = require('./portalAccessKeyAuth');
    return portalAccessKeyAuthModule;
};

// In-process cache so an already-known (sub, org) pair doesn't re-hit the DB on
// every request from the same session — resolveUserUuid runs on every
// authenticated request, including plain GETs. Bounded and TTL'd: entries expire
// after USER_UUID_CACHE_TTL_MS, and the cache is cleared outright once it grows
// past USER_UUID_CACHE_MAX_ENTRIES rather than tracking per-entry recency.
const USER_UUID_CACHE_TTL_MS = 5 * 60 * 1000;
const USER_UUID_CACHE_MAX_ENTRIES = 5000;
const userUuidCache = new Map(); // sub -> { uuid, displayName, expiresAt }
const orgMappingCache = new Map(); // `${userUuid}:${orgId}` -> expiresAt
const pendingUserUuidLookups = new Map(); // `${sub}\0${displayName}` -> in-flight resolveReference() promise

function getCached(cache, key) {
    const entry = cache.get(key);
    if (entry === undefined) return undefined;
    if (entry.expiresAt <= Date.now()) {
        cache.delete(key);
        return undefined;
    }
    return entry;
}

function setCached(cache, key, entry, maxEntries) {
    if (cache.size >= maxEntries) cache.clear();
    cache.set(key, { ...entry, expiresAt: Date.now() + USER_UUID_CACHE_TTL_MS });
}

/**
 * The configured display-name claim from a decoded token, or undefined.
 * Never required: the claim is for display only.
 */
function displayNameClaim(decoded) {
    const claim = config.auth.claimMappings?.displayName;
    return claim && decoded ? getNestedClaim(decoded, claim) : undefined;
}

/**
 * Resolves the durable user_idp_references uuid for this sub claim, and
 * records that the user has been seen in the current org (if known). This
 * uuid — not the raw sub — is what flows into created_by/updated_by columns.
 *
 * A failed lookup is logged and returns undefined. Callers refuse the request
 * when that happens (identityUnavailable): with no user uuid, resolveActor
 * would fall back to the raw sub or the shared SYSTEM actor, so the request
 * would run, and own what it writes, as the wrong user. A failure to record
 * the org mapping is only logged; the identity itself is still known.
 *
 * displayName is the configured display-name claim, if the token carried one. It
 * is stored on the reference row for display only; when absent nothing about the
 * lookup changes. A name the cache has not seen for this sub costs one more
 * lookup, which stores it; the cache records a name only once it is saved, so a
 * failed save is retried on the next request.
 */
async function resolveUserUuid(req, sub, displayName) {
    if (!sub) return undefined;

    const name = userIdpReferenceDao.normalizeDisplayName(displayName);
    const cached = getCached(userUuidCache, sub);
    let userUuid = cached?.uuid;
    if (userUuid === undefined || (name && cached.displayName !== name)) {
        const pendingKey = `${sub}\0${name}`;
        let pending = pendingUserUuidLookups.get(pendingKey);
        if (!pending) {
            pending = userIdpReferenceDao.resolveReference(sub, name).finally(() => {
                pendingUserUuidLookups.delete(pendingKey);
            });
            pendingUserUuidLookups.set(pendingKey, pending);
        }
        let displayNameSaved;
        try {
            ({ uuid: userUuid, displayNameSaved } = await pending);
        } catch (err) {
            logger.error('Failed to resolve user identity reference', {
                error: err.message, operation: 'resolveUserUuid',
            });
            return undefined;
        }
        const knownName = name && displayNameSaved ? name : cached?.displayName;
        setCached(userUuidCache, sub, { uuid: userUuid, displayName: knownName }, USER_UUID_CACHE_MAX_ENTRIES);
    }

    if (req.orgId) {
        const mappingKey = `${userUuid}:${req.orgId}`;
        if (!getCached(orgMappingCache, mappingKey)) {
            try {
                await userOrganizationMappingDao.ensureMapping(userUuid, req.orgId);
                setCached(orgMappingCache, mappingKey, {}, USER_UUID_CACHE_MAX_ENTRIES);
            } catch (err) {
                logger.error('Failed to record user-organization mapping; continuing', {
                    error: err.message, operation: 'resolveUserUuid',
                });
            }
        }
    }

    return userUuid;
}

/**
 * The error for a caller whose subject could not be resolved to a user uuid
 * (resolveUserUuid returned nothing for a non-empty sub), or null when there is
 * nothing to refuse. Fails closed rather than letting the request run under a
 * fallback identity.
 */
function identityUnavailable(sub, userUuid) {
    if (!sub || userUuid) return null;
    const err = new Error('User identity unavailable');
    err.status = 503;
    return err;
}

/**
 * Multi-organization mode: when the token names a per-organization issuer
 * (orgIssuer.js), the key set and exact issuer to verify it against, plus the
 * organization the token must then carry. null — the single-issuer path — otherwise.
 */
function perOrgVerification(token) {
    if (!orgContext.isMultiOrganizationEnabled()) return null;
    const unverifiedIss = safeDecodeJwt(token)?.iss;
    if (!unverifiedIss || unverifiedIss === config.auth.idp?.issuer) return null;
    return matchOrgIssuer(unverifiedIss);
}

async function verifyJwksWithRefresh(token, jwksURL, req) {
    try {
        // Multi-org mode: route per-org issuers to their own JWKS URL; everything
        // else goes to the config-driven URL. getJwksResolver caches per URL, so
        // both paths reuse keys across requests and bound their total entries.
        const perOrg = perOrgVerification(token);
        const jwks = getJwksResolver(perOrg ? perOrg.jwksUrl : jwksURL);
        const jwtVerifyOptions = { algorithms: constants.JWT_ASYMMETRIC_ALGORITHMS };
        if (perOrg) jwtVerifyOptions.issuer = perOrg.issuer;
        else if (config.auth.idp?.issuer) jwtVerifyOptions.issuer = config.auth.idp.issuer;
        if (config.auth.idp?.audience) jwtVerifyOptions.audience = config.auth.idp.audience;
        const { payload } = await jwtVerify(token, jwks, jwtVerifyOptions);
        if (perOrg && !tokenClaimsOrg(payload, perOrg.org)) {
            // Signed by one organization's keys but claiming another organization.
            logger.warn('Rejected bearer token whose org claim does not match its issuer\'s organization', {
                operation: 'verifyJwksWithRefresh',
            });
            return { valid: false, scopes: '' };
        }
        const rawScope = payload.scope ?? payload.scp;
        const scopes = Array.isArray(rawScope) ? rawScope.join(' ') : (rawScope || '');
        return { valid: true, scopes };
    } catch (err) {
        if (err.code === 'ERR_JWT_EXPIRED' && req.user && req.user.refreshToken) {
            try {
                logger.info('Access token expired during API Portal REST request, refreshing');
                const refreshed = await refreshAccessToken(req.user.refreshToken);
                req.user[constants.ACCESS_TOKEN] = refreshed.access_token;
                req.user[constants.REFRESH_TOKEN] = refreshed.refresh_token;
                return { valid: true, scopes: refreshed.scope || '', refreshed };
            } catch (refreshErr) {
                logger.error('Refresh token flow failed', {
                    error: refreshErr.message,
                    stack: refreshErr.stack,
                    operation: 'refreshAccessToken',
                });
                return { valid: false, scopes: '' };
            }
        }
        logger.error('Bearer token validation failed', {
            error: err.message,
            operation: 'verifyJwksWithRefresh',
        });
        return { valid: false, scopes: '' };
    }
}

/**
 * True when a token verified against `org`'s own issuer is bound to that organization:
 * the claim named by auth.idp.template_org_claim (the organization
 * claim when unset) equals `org`. The token must also carry the organization claim
 * itself — a token without one would otherwise fall back to the configured organization,
 * letting one organization's issuer vouch for a credential acting in another.
 */
function tokenClaimsOrg(payload, org) {
    const orgKey = config.auth.claimMappings?.organization;
    const bindingKey = config.auth.idp?.templateOrgClaim || orgKey;
    try {
        if (!orgKey || !orgContext.normalizeOrgClaim(getNestedClaim(payload, orgKey))) return false;
        return orgContext.normalizeOrgClaim(bindingKey ? getNestedClaim(payload, bindingKey) : undefined) === org;
    } catch {
        return false;
    }
}

async function verifyBearerToken(token, req) {
    const idp = resolveOrgIdp();
    if (config.auth.mode !== 'idp') {
        // Local auth mode: verify the Platform API JWT against its RS256 public key.
        // Fail closed if no key path is configured — never accept an unverified token.
        const publicKeyPath = config.auth.local?.publicKeyPath;
        if (!publicKeyPath) return { valid: false, scopes: '' };
        const claims = await verifyPlatformJwtClaims(token, publicKeyPath);
        if (!claims) return { valid: false, scopes: '' };
        return { valid: true, scopes: claims.scopes?.join(' ') ?? '' };
    }
    if (idp.certificate) {
        return verifyWithCertificate(token, idp.certificate);
    }
    if (idp.jwksUrl) {
        return verifyJwksWithRefresh(token, idp.jwksUrl, req);
    }
    return { valid: false, scopes: '' };
}

/**
 * Resolves a caller-supplied organization identifier and sets req.orgId — but only
 * if it names the single organization this instance serves.
 *
 * The database is shared across organizations, so a token minted by a trusted IDP
 * for a *different* organization still passes signature, expiry, and audience
 * checks. Without this comparison, "the IDP is trusted" would collapse into "any
 * token it issues is valid here", and the holder would read and write this
 * organization's data under their own tenant's credentials.
 *
 * The resolved uuid is compared rather than the raw identifier: `identifier` may be
 * a handle, a display name, or an idp_ref_id depending on which claim it came from,
 * and orgDao resolves all three. Comparing after resolution makes every spelling of
 * this organization match and every spelling of any other organization not match.
 *
 * In multi-organization mode (orgContext.isMultiOrganizationEnabled) a credential's org
 * claim is resolved by orgContext.resolveClaimOrg instead, which accepts whichever
 * organization the claim names. `fromClaim: false` keeps the pinned-org rule regardless:
 * the `organization` header of an mTLS or shared-key caller is a request header, not
 * something a verified credential asserted. For shared-key calls this is what keeps
 * platform-api publishing in the configured organization in multi-organization mode: the
 * portal holds one shared key for every caller, so it can't vouch for which organization
 * a call is for.
 *
 * @returns {Promise<Error|null>} null on success, or an Error with .status
 */
async function resolveScopedOrg(req, identifier, source, { fromClaim = true, provision = false, orgNames } = {}) {
    if (!identifier) return null;
    if (fromClaim && orgContext.isMultiOrganizationEnabled()) {
        try {
            req.orgId = await orgContext.resolveClaimOrg(identifier, source, { provision, orgNames });
            return null;
        } catch (e) {
            const forbidden = e instanceof CustomError && e.statusCode === 403;
            if (!forbidden) logger.error('Org lookup failed', { error: e.message, source });
            const err = new Error(forbidden ? 'Forbidden' : 'Internal Server Error');
            err.status = forbidden ? 403 : 500;
            return err;
        }
    }
    let resolvedUuid;
    try {
        resolvedUuid = await orgDao.getId(identifier);
    } catch (e) {
        if (e instanceof NotFoundError) {
            // Same response as a known-but-foreign organization below: a caller must
            // not be able to tell "no such organization" from "not this portal's
            // organization", which would turn this into an existence oracle over
            // every tenant in the shared database.
            logger.warn('Rejected request naming an unknown organization', { source });
            const err = new Error('Forbidden');
            err.status = 403;
            return err;
        }
        logger.error('Org lookup failed', { error: e.message, source });
        const err = new Error('Internal Server Error');
        err.status = 500;
        return err;
    }

    let pinned;
    try {
        pinned = await orgContext.isPinnedOrg(resolvedUuid);
    } catch (e) {
        logger.error('Pinned org comparison failed', { error: e.message, source });
        const err = new Error('Internal Server Error');
        err.status = 500;
        return err;
    }
    if (!pinned) {
        logger.warn('Rejected credential scoped to a different organization', {
            source,
            expected: orgContext.getHandle(),
        });
        const err = new Error('Forbidden');
        err.status = 403;
        return err;
    }

    req.orgId = resolvedUuid;
    return null;
}

/**
 * Sets req.orgId for credentials that carry no organization of their own (mTLS, and
 * platform-api's shared key) —
 * they are authenticated as this portal's operator, so the only organization they
 * can be acting on is the one this instance serves.
 *
 * An `organization` header is no longer what selects the organization; it is only
 * checked for disagreement. Honouring it would let a single credential address
 * every tenant in the shared database. Rejecting a mismatch rather than ignoring
 * it keeps a caller from believing it wrote to the organization it named.
 *
 * @returns {Promise<Error|null>} null on success, or an Error with .status
 */
async function resolvePortalOrg(req) {
    const orgHeader = req.headers.organization;
    if (orgHeader) {
        return resolveScopedOrg(req, orgHeader, 'organization header', { fromClaim: false });
    }
    try {
        req.orgId = await orgContext.getOrgUuid();
        return null;
    } catch (e) {
        logger.error('Configured organization could not be resolved', {
            error: e.message,
            handle: orgContext.getHandle(),
        });
        const err = new Error('Internal Server Error');
        err.status = 500;
        return err;
    }
}

/**
 * For an IDP-mode credential carrying no organization claim: it is admitted to this
 * instance's configured organization, in either mode (docs/administer/authentication.md,
 * "Organization claims").
 *
 * @returns {Promise<Error|null>} null on success, or an Error with .status
 */
async function resolveMissingOrgClaim(req) {
    try {
        req.orgId = await orgContext.getOrgUuid();
        return null;
    } catch (e) {
        logger.error('Configured organization could not be resolved', {
            error: e.message,
            handle: orgContext.getHandle(),
        });
        const err = new Error('Internal Server Error');
        err.status = 500;
        return err;
    }
}

/**
 * Pre-validator middleware that establishes `req.auth`. Runs once per
 * API Portal REST request before the OpenAPI validator security check.
 */
async function authResolver(req, res, next) {
    try {
        // Shared-key S2S runs first so a bad SharedKey token never falls through to another path.
        // Skips the portal-isolation gate: this is a service identity, not a session.
        const sharedKeyResult = sharedKeyAuth.tryAuthenticate(req);
        if (sharedKeyResult.matched) {
            if (!sharedKeyResult.auth) {
                // Not the instance key: maybe a Portal Access Key an organization admin made.
                // Its group alone decides the organization; the organization header is not read.
                let accessKey;
                try {
                    accessKey = await portalAccessKeyAuth().authenticate(req);
                } catch (e) {
                    logger.error('Portal Access Key lookup failed', { error: e.message });
                    const err = new Error('Internal Server Error');
                    err.status = 500;
                    return next(err);
                }
                if (!accessKey) {
                    const err = new Error('Authentication required');
                    err.status = 401;
                    return next(err);
                }
                // With multi-organization off only this instance's own organization is
                // reachable (docs/administer/multi-organization.md, "Turning it off"): a key
                // another organization's admin made earlier must not keep writing into it.
                let reachable;
                try {
                    reachable = orgContext.isMultiOrganizationEnabled()
                        || await orgContext.isPinnedOrg(accessKey.orgId);
                } catch (e) {
                    logger.error('Portal Access Key organization check failed', { error: e.message });
                    const err = new Error('Internal Server Error');
                    err.status = 500;
                    return next(err);
                }
                if (!reachable) {
                    logger.warn('Refused a Portal Access Key of another organization: multi-organization is off', {
                        keyId: accessKey.auth.portalAccessKeyId, orgId: accessKey.orgId,
                    });
                    const err = new Error('Authentication required');
                    err.status = 401;
                    return next(err);
                }
                req.orgId = accessKey.orgId;
                req.auth = accessKey.auth;
                portalAccessKeyAuth().recordUse(accessKey.key);
                return next();
            }
            // Service-to-service call against this instance; org is this instance's own.
            const orgErr = await resolvePortalOrg(req);
            if (orgErr) return next(orgErr);
            req.auth = sharedKeyResult.auth;
            return next();
        }

        // Portal isolation: any session-authenticated request must have been issued by this
        // portal's login flow.
        if (req.isAuthenticated && req.isAuthenticated()) {
            if (!req.session?.portalId || req.session.portalId !== orgContext.getPortalId()) {
                logger.warn('Rejected cross-portal session', { operation: 'authResolver' });
                const err = new Error('Forbidden');
                err.status = 403;
                return next(err);
            }
        }

        // 1. Local auth users (platform JWT in session, no IdP configured).
        // The session stores the org handle in the same ORGANIZATION_CLAIM slot used by IDP
        // sessions, so resolveScopedOrg works via the HANDLE lookup in orgDao.getId.
        if (req.isAuthenticated && req.isAuthenticated() &&
            req.user?.isLocalAuth && config.auth.mode !== 'idp') {
            const platformToken = req.user[constants.ACCESS_TOKEN];
            const claims = platformToken ? decodePlatformJwtClaims(platformToken) : null;
            const orgHandle = req.user[constants.ROLES.ORGANIZATION_CLAIM];
            // Fail closed on a session with no org claim, exactly as the IDP branch
            // below does. resolveScopedOrg treats a falsy identifier as "nothing to
            // check" and returns null, which would leave req.orgId undefined and let
            // every tenant-scoped query run unscoped rather than be rejected.
            if (!orgHandle) {
                const err = new Error('Missing organization claim in session');
                err.status = 403;
                return next(err);
            }
            const orgErr = await resolveScopedOrg(req, orgHandle, 'platform-jwt session');
            if (orgErr) return next(orgErr);
            const userUuid = await resolveUserUuid(req, req.user[constants.USER_ID], req.user.displayName);
            const idErr = identityUnavailable(req.user[constants.USER_ID], userUuid);
            if (idErr) return next(idErr);
            req.auth = {
                mode: 'platform-jwt',
                preauthorized: false,
                // Platform API tokens carry both a scope claim and (since the
                // authentication/authorization split) a roles claim, so either
                // authorization mode can be applied to the same token.
                scopes: effectiveScopes(claims?.scopes ?? [], claims),
                userId: userUuid,
                rawSub: req.user[constants.USER_ID],
            };
            return next();
        }

        // 2. Session fast-path: browser login via IDP.
        //
        // In "scope" mode the per-operation check is bypassed (preauthorized, same as the
        // mTLS path): the IDP mints whatever scopes its client is registered
        // for, which would mean listing all dp:* scopes in the OIDC scope config, so the
        // authorization that actually applies to these sessions is ensureAuthenticated's
        // page role check.
        //
        // In "role" mode the grant table makes the session's own roles claim sufficient to
        // derive dp:* scopes, so the operation-level check is enforced here instead of
        // bypassed — that is the gap role mode exists to close.
        if (req.isAuthenticated && req.isAuthenticated() && req.user?.grantedScopes !== undefined && config.auth.mode === 'idp') {
            // The session's org claim is populated at login from
            // config.auth.claimMappings.organization (see passportConfig) and stored
            // under ORGANIZATION_CLAIM. Resolve req.orgId from it directly — do NOT
            // gate on config.auth.idp.claims.orgId, which has no default and is unset
            // in typical IDP configs, which would leave req.orgId empty and break every
            // tenant-scoped operation (reads return the wrong scope; writes fail the
            // org_uuid foreign key).
            // No claim: admitted to the configured organization (resolveMissingOrgClaim).
            // A login without a claim already records the configured organization's
            // (passportConfig), so this covers sessions from before it did.
            const sessionOrgClaim = req.user[constants.ROLES.ORGANIZATION_CLAIM];
            const orgErr = sessionOrgClaim
                ? await resolveScopedOrg(req, sessionOrgClaim, 'idp session')
                : await resolveMissingOrgClaim(req);
            if (orgErr) return next(orgErr);
            const rawSub = req.user[constants.USER_ID];
            const userUuid = await resolveUserUuid(req, rawSub, req.user.displayName);
            const idErr = identityUnavailable(rawSub, userUuid);
            if (idErr) return next(idErr);
            req[constants.USER_ID] = userUuid;
            req.auth = {
                mode: 'oauth2',
                preauthorized: !isRoleMode(),
                scopes: effectiveScopes(req.user.grantedScopes, req.user),
                userId: userUuid,
                rawSub,
            };
            return next();
        }

        // 3. Bearer token (session-attached or Authorization header)
        const token = accessTokenPresent(req);
        if (token) {
            const { valid, scopes } = await verifyBearerToken(token, req);
            if (!valid) {
                const err = new Error('Authentication required');
                err.status = 401;
                return next(err);
            }
            const decoded = safeDecodeJwt(req.user?.[constants.ACCESS_TOKEN] || token) || {};
            // Resolve org UUID from the token's org claim. Use the same claim
            // mapping login uses (config.auth.claimMappings.organization) rather
            // than config.auth.idp.claims.orgId, which has no default and is
            // typically unset — gating on it left req.orgId empty and broke every
            // tenant-scoped operation. Only in IDP mode — local-auth and
            // platform-JWT tokens carry no org claim.
            if (config.auth.mode === 'idp') {
                const orgClaimKey = config.auth.claimMappings?.organization;
                const mappedOrgClaim = orgClaimKey ? getNestedClaim(decoded, orgClaimKey) : undefined;
                // Multi-organization mode matches claims against idp_ref_id only, so a
                // handle is never a stand-in for the organization id there; the
                // org_handle fallback stays for single-organization mode, whose lookup
                // also accepts a handle.
                let tokenOrgClaim = mappedOrgClaim
                    || (orgContext.isMultiOrganizationEnabled() ? undefined : decoded.org_handle);
                if (orgContext.isMultiOrganizationEnabled()) {
                    try {
                        tokenOrgClaim = orgContext.normalizeOrgClaim(tokenOrgClaim);
                    } catch {
                        const err = new Error('Forbidden');
                        err.status = 403;
                        return next(err);
                    }
                }
                const orgErr = tokenOrgClaim
                    ? await resolveScopedOrg(req, tokenOrgClaim, 'bearer token claim',
                        { provision: 'bearer', orgNames: orgContext.orgNameClaims(decoded) })
                    : await resolveMissingOrgClaim(req);
                if (orgErr) return next(orgErr);
            } else {
                // A locally issued token without org_handle is admitted to the configured
                // organization, as an IDP token without a claim is above — never left with
                // req.orgId unset, which would let tenant-scoped queries run unscoped.
                const orgErr = decoded.org_handle
                    ? await resolveScopedOrg(req, decoded.org_handle, 'bearer token org_handle')
                    : await resolveMissingOrgClaim(req);
                if (orgErr) return next(orgErr);
            }
            const rawSub = decoded[constants.USER_ID];
            const userUuid = await resolveUserUuid(req, rawSub, displayNameClaim(decoded));
            const idErr = identityUnavailable(rawSub, userUuid);
            if (idErr) return next(idErr);
            req[constants.USER_ID] = userUuid;
            req.auth = {
                mode: 'oauth2',
                // `decoded` is the same payload verifyBearerToken just verified, so the
                // roles claim role mode expands is a verified one — never a claim read
                // out of an unverified token.
                scopes: effectiveScopes(scopes, decoded),
                userId: userUuid,
                rawSub,
            };
            return next();
        }

        // 4. mTLS — the organization is this instance's own; resolvePortalOrg only
        // VALIDATES an `organization` header if one is present (403 on anything but
        // the pinned org), it does not let the header choose the organization.
        if (typeof req.socket?.getPeerCertificate === 'function') {
            const cert = req.socket.getPeerCertificate(true);
            if (cert && Object.keys(cert).length > 0 && req.client?.authorized) {
                const now = new Date();
                if (new Date(cert.valid_from) <= now && new Date(cert.valid_to) >= now) {
                    const orgErr = await resolvePortalOrg(req);
                    if (orgErr) return next(orgErr);
                    req.auth = { mode: 'mtls', preauthorized: true, scopes: [] };
                    return next();
                }
            }
        }

        // 5. No usable credential — pass through as anonymous so the OpenAPI
        // validator can enforce security on a per-operation basis. Operations
        // with `security: []` (public endpoints) will proceed; operations that
        // declare a security scheme will have their handler invoked by the
        // validator and throw 401 if req.auth is absent.
        req.auth = null;
        return next();
    } catch (err) {
        logger.error('authResolver failed', {
            error: err.message,
            stack: err.stack,
            operation: 'authResolver',
        });
        return res.status(500).json({ error: 'Internal Server Error' });
    }
}

/**
 * OAuth2 security handler invoked by express-openapi-validator with the
 * scope list declared on the operation. Implements any-of semantics over
 * a single security requirement object, matching the OpenAPI spec.
 */
async function OAuth2Security(req /* , requiredScopes, schema */) {
    const requiredScopes = arguments[1] || [];
    if (!req.auth) {
        const err = new Error('Authentication required');
        err.status = 401;
        throw err;
    }
    if (req.auth.preauthorized) return true;
    // Shared-key goes through the normal scope check; its narrow scope list is what limits it.
    if (req.auth.mode !== 'oauth2' && req.auth.mode !== 'platform-jwt' && req.auth.mode !== sharedKeyAuth.SHARED_KEY_AUTH_MODE) {
        const err = new Error('Authentication required');
        err.status = 401;
        throw err;
    }
    // Authentication is still required above — only the per-operation scope check is
    // waived, and only by an explicit opt-out (auth.authorization.enabled = false,
    // which logs a warning at startup).
    if (!isAuthorizationEnabled()) return true;
    if (!requiredScopes || requiredScopes.length === 0) return true;
    const tokenScopes = req.auth.scopes || [];
    const ok = requiredScopes.some(s => tokenScopes.includes(s));
    if (!ok) {
        const err = new Error('Forbidden');
        err.status = 403;
        throw err;
    }
    return true;
}

/**
 * Handler for the spec's `apiKeyAuth` security scheme. No operation currently
 * declares that scheme, so the validator never invokes this — it stays wired up
 * so adding `security: [apiKeyAuth]` to an operation doesn't fail at startup.
 *
 * Accepts a request only when `req.auth?.preauthorized` is true. That covers mTLS
 * and, because authResolver sets `preauthorized: !isRoleMode()`, OAuth2 sessions in
 * scope mode too. It does NOT cover a role-mode session, where that flag is false
 * precisely so the per-operation scope check still runs.
 *
 * The portal's own static shared-secret header auth (`service_api_key`) was
 * removed; this is not a revival of it. Any future API key scheme needs its own
 * credential store and a real scope check here, not a config constant.
 */
async function apiKeyAuth(req /* , scopes, schema */) {
    if (req.auth?.preauthorized) return true;
    const err = new Error('Authentication required');
    err.status = 401;
    throw err;
}

module.exports = {
    authResolver,
    OAuth2Security,
    apiKeyAuth,
    resolveUserUuid,
    identityUnavailable,
    verifyBearerToken,
};
