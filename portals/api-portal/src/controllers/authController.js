/*
 * Copyright (c) 2024, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
 * Version 2.0 (the "License"); you may not use this file except
 * in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing,
 * software distributed under the License is distributed on an
 * "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
 
const passport = require('passport');
const axios = require('axios');
const https = require('https');
const logger = require('../config/logger');
const { setAccessErrorCode } = require('../utils/accessErrorCode');
const { logUserAction } = require('../middlewares/auditLogger');
const { config } = require('../config/configLoader');
const { buildOutboundAgents } = require('../config/httpClientOptions');
const constants = require('../utils/constants');
const util = require('../utils/util');
const orgDao = require('../dao/organizationDao');
const orgContext = require('../utils/orgContext');
const { validationResult } = require('express-validator');
const { verifyPlatformJwtClaims } = require('../utils/platformJwt');
const { portalRoles, rolesFromClaims } = require('../middlewares/authorization');
const { clearPortalCookies } = require('../utils/sessionCookies');

// Memoized once (not per-login) so tls_skip_verify logins still get bounded
// connection pooling from the shared pooling options — a fresh https.Agent
// per login would otherwise pay a new TCP+TLS handshake for every attempt.
// auth.local.tlsSkipVerify is static config, so one cached agent per process
// is correct; it's rebuilt only across a require cache reset (tests).
let insecureLocalLoginAgent = null;

// rejectUnauthorized varies per-config (auth.local.tlsSkipVerify): when it's
// disabled, the shared pooled httpsAgent already matches (rejectUnauthorized
// defaults to true) and is reused outright; when enabled, a separate agent is
// memoized with the same pooling + tlsOptions but rejectUnauthorized: false,
// since an Agent's TLS options are fixed at construction time.
function getLocalLoginHttpsAgent(cfg) {
    const { httpsAgent, tlsOptions, pooling } = buildOutboundAgents(cfg);
    if (!cfg.auth.local?.tlsSkipVerify) {
        return httpsAgent;
    }
    if (!insecureLocalLoginAgent) {
        insecureLocalLoginAgent = new https.Agent({ ...pooling, ...tlsOptions, rejectUnauthorized: false });
    }
    return insecureLocalLoginAgent;
}

// Longest `?org=` login hint forwarded to the IDP — generous for any organization id or
// handle, and keeps an arbitrary query string from being passed through unbounded.
const MAX_ORG_HINT_LENGTH = 255;

// Bounds the IDP error fields written to the log, since they arrive on the query string.
const MAX_IDP_ERROR_LENGTH = 500;

/**
 * The organization hint (the authorize request's `org` parameter) for a login started
 * from `orgName`'s page, or undefined for none.
 *
 * Default mode: that organization's idp_ref_id, as always.
 *
 * Multi-organization mode:
 *   - an explicit `?org=<id>` on the login URL wins — a direct sign-in link for one
 *     organization, whatever page it is opened from;
 *   - otherwise the configured organization's page sends NO hint: a user whose
 *     organization this portal hasn't seen yet can only start from there (unknown
 *     handles 404), and a hint would pin their login to the configured organization's
 *     user store. Without one the IDP runs its own login and organization selection;
 *   - any other organization's page sends that organization's idp_ref_id.
 */
async function loginOrgHint(req, orgName) {
    const orgDetails = await orgDao.get(orgName);
    if (!orgContext.isMultiOrganizationEnabled()) return orgDetails?.idp_ref_id;

    const explicit = typeof req.query.org === 'string' ? req.query.org.trim() : '';
    if (explicit) return explicit.length <= MAX_ORG_HINT_LENGTH ? explicit : undefined;
    if (!orgDetails || orgDetails.uuid === await orgContext.getOrgUuid()) return undefined;
    return orgDetails.idp_ref_id || undefined;
}

/**
 * Multi-organization mode: where to land after a login that resolved to organization
 * `orgUuid`. Every login returns through the one configured callback URL, which sits
 * under the configured organization, so the captured return path can belong to a
 * different organization than the one the user actually signed in to — e.g. signing
 * in to a newly provisioned organization from the configured one's page. Keep the
 * return path only when it is inside the user's own organization; otherwise land on
 * that organization's default view.
 */
async function landingForOrg(orgUuid, returnTo) {
    const org = await orgDao.getByUuid(orgUuid);
    const orgBase = `${constants.ROUTE.BASE_PATH}/${org.handle}`;
    // Handles are stored lowercase but page URLs resolve in any case (orgGuard), so
    // compare lowercased and keep the path as the user had it.
    if (typeof returnTo === 'string') {
        const path = returnTo.toLowerCase();
        if (path === orgBase || path.startsWith(`${orgBase}/`)) return returnTo;
    }
    return `${orgBase}${constants.ROUTE.VIEWS_PATH}${await orgContext.getFallbackViewHandle(orgUuid)}`;
}

/**
 * The OAuth authorization error the IDP sent back on the callback, as
 * { error, errorDescription }, or null when the failure is not one. passport-oauth2
 * raises an AuthorizationError for most codes but reports `access_denied` as a plain
 * failure with no error object, so the query is checked too.
 */
function idpAuthorizationError(req, err) {
    const queryError = typeof req.query?.error === 'string' ? req.query.error : null;
    if (err?.name !== 'AuthorizationError' && !(err == null && queryError)) return null;
    const description = typeof req.query?.error_description === 'string' ? req.query.error_description : '';
    // passport copies the query value into err.code as is, and a repeated parameter
    // arrives as an array, so both values are made strings before they are bounded.
    return {
        error: String(err?.code || queryError || 'unknown').slice(0, MAX_IDP_ERROR_LENGTH),
        errorDescription: String(description || err?.message || '').slice(0, MAX_IDP_ERROR_LENGTH),
    };
}

// The IDP's description is not shown to the user; the error page carries a generic message.
function signInFailure(code) {
    const failure = new Error('Sign-in did not complete');
    failure.status = code === 'access_denied' ? 403 : 400;
    failure.errorType = 'signin';
    return failure;
}

const login = async (req, res, next) => {
    const orgName = req.params.orgName;
    const baseUrl = constants.ROUTE.BASE_PATH + '/' + orgName + constants.ROUTE.VIEWS_PATH + req.params.viewName;
    if (!req.isAuthenticated()) {
        const fidp = req.query.fidp;
        const fidpMap = config.auth.idp?.fidp || {};
        if (config.auth.mode === 'idp') {
            // IDP mode: redirect directly to the IDP, no intermediate login page
            delete req.session.silentLoginInFlight;
            const orgIdentifier = await loginOrgHint(req, orgName);
            if (fidp && fidpMap[fidp]) {
                if (fidp === 'enterprise' && req.query.username) {
                    req.session.username = req.query.username;
                    await passport.authenticate('oauth2', { fidp: fidpMap[fidp], username: req.query.username, ...(orgIdentifier && { org: orgIdentifier }) })(req, res, next);
                } else {
                    await passport.authenticate('oauth2', { fidp: fidpMap[fidp], ...(orgIdentifier && { org: orgIdentifier }) })(req, res, next);
                }
            } else {
                await passport.authenticate('oauth2', { ...(orgIdentifier && { org: orgIdentifier }) })(req, res, next);
            }
        } else {
            // Local auth mode: show username/password form, themed with the active
            // view's uploaded layout (falls back to the default styles otherwise).
            const orgDetails = await orgDao.get(orgName);
            const templateContent = {
                baseUrl: constants.ROUTE.BASE_PATH + '/' + orgName + constants.ROUTE.VIEWS_PATH + req.params.viewName,
                localAuthEnabled: true,
                loginError: req.query.error || null,
            };
            const html = await util.renderTemplateWithView('../pages/login-page/page.hbs',
                'src/pages/login-page/layout.hbs', templateContent, true, orgDetails?.uuid, req.params.viewName);
            res.send(html);
        }
    } else {
        res.redirect(baseUrl);
    }     
};

const handleCallback = async (req, res, next) => {
    if (config.auth.mode !== 'idp') return next();
    const rules = util.validateRequestParameters();
    for (const validation of rules) {
        await validation.run(req);
    }
    const errors = validationResult(req);
    if (!errors.isEmpty()) {
        return res.status(400).json(util.getErrors(errors));
    }
    await passport.authenticate(
        'oauth2',
        {
            failureRedirect: `${constants.ROUTE.BASE_PATH}/login`
        },
        (err, user) => {
            if (err || !user) {
                if (err?.name === 'AuthorizationError' && err?.code === 'login_required') {
                    return res.redirect(req.session.returnTo);
                }
                const idpError = idpAuthorizationError(req, err);
                if (idpError) {
                    logger.warn('Identity provider returned an authorization error on login callback', idpError);
                    setAccessErrorCode(res, 'IDP_LOGIN_REJECTED');
                    return next(signInFailure(idpError.error));
                }
                return next(err || new Error('Authentication failed'));
            }
            req.logIn(user, (err) => {
                if (err) {
                    return next(err);
                }
                res.set('Cache-Control', 'no-store');
                let returnTo = req.user.returnTo;
                if (config.auth.idp?.orgCallback && returnTo == null) {
                    returnTo = `${constants.ROUTE.BASE_PATH}/${req.params.orgName}`;
                }
                returnTo = returnTo || `${constants.ROUTE.BASE_PATH}/${req.params.orgName}`;
                delete req.session.returnTo;
                req.session.portalId = orgContext.getPortalId();
                logUserAction('USER_LOGIN', req, { orgName: req.params.orgName });
                // A silent sign-in happened while the visitor was browsing a page, which
                // they may keep reading (public pages are open to every organization) —
                // it stays where it was rather than jumping to the user's own organization.
                const landing = req.user.loginOrgUuid && !req.user.silentLogin
                    ? landingForOrg(req.user.loginOrgUuid, req.user.returnTo).catch((landingErr) => {
                        logger.error('Could not resolve the post-login organization', { error: landingErr.message });
                        return returnTo;
                    })
                    : Promise.resolve(returnTo);
                landing.then((target) => req.session.save((saveErr) => {
                    if (saveErr) {
                        logger.error('Session save failed after login', { error: saveErr.message });
                    }
                    res.redirect(target);
                }));
            });
        })(req, res, next);
};

const handleSignUp = async (req, res) => {
    const rules = util.validateRequestParameters();
    for (let validation of rules) {
        await validation.run(req);
    }
    const errors = validationResult(req);
    if (!errors.isEmpty()) {
        return res.status(400).json(util.getErrors(errors));
    }
    const authJsonContent = config.auth.idp;
    if (authJsonContent?.signUpUrl) {
        res.redirect(authJsonContent.signUpUrl);
    } else {
        const returnTo = req.session.returnTo || `${constants.ROUTE.BASE_PATH}/${req.params.orgName}`;
        delete req.session.returnTo;
        res.redirect(returnTo);
    }
};

const handleLogOut = async (req, res) => {
    const rules = util.validateRequestParameters();
    for (let validation of rules) {
        await validation.run(req);
    }
    const errors = validationResult(req);
    if (!errors.isEmpty()) {
        return res.status(400).json(util.getErrors(errors));
    }
    const authJsonContent = config.auth.idp;
    let idToken = ''
    if (req.user != null) {
        idToken = req.user.idToken;
    }
    const currentPathURI = req.originalUrl.replace('/logout', '');
    res.set('Cache-Control', 'no-store');
    if (req.user?.isLocalAuth) {
        // Local-auth users have no IDP — destroy session and redirect to login
        req.logout((err) => {
            if (err) {
                logger.error('Logout error (local-auth)', {
                    userId: req.user?.id || 'unknown',
                    orgName: req.params.orgName,
                    error: err.message,
                });
            }
            logUserAction('USER_LOGOUT', req, { orgName: req.params.orgName });
            req.session.destroy((destroyErr) => {
                if (destroyErr) {
                    logger.error('Session destroy failed on local-auth logout', { error: destroyErr.message });
                }
                clearPortalCookies(res);
                res.redirect(req.originalUrl.replace('/logout', '/login'));
            });
        });
    } else if (req.user && req.user.accessToken) {
        const referer = req.get('referer');
        const regex = /(.+\/views\/[^/]+)\/?/;
        const match = referer ? referer.match(regex) : null;
        const logoutURL = match ? match[1] : null;
        req.logout((err) => {
            if (err) {
                logger.error("Logout error", {
                    userId: req.user?.id || 'unknown',
                    orgName: req.params.orgName,
                    error: err.message,
                    stack: err.stack
                });
            }
            logUserAction('USER_LOGOUT', req, {
                orgName: req.params.orgName,
                logoutURL: logoutURL
            });
            req.session.currentPathURI = currentPathURI;
            req.session.save((saveErr) => {
                if (saveErr) {
                    logger.error('Session save failed before IDP logout redirect', { error: saveErr.message });
                }
                res.redirect(`${authJsonContent.logoutUrl}?post_logout_redirect_uri=${authJsonContent.logoutRedirectUri}&id_token_hint=${idToken}`);
            });
        });
    } else {
        // Unauthenticated or session already gone — original behaviour
        res.redirect(req.originalUrl.replace('/logout', ''));
    }
};

const handleLogOutLanding = async (req, res) => {
    const currentPathURI = req.session.currentPathURI || constants.ROUTE.BASE_PATH;
    req.session.destroy((err) => {
        if (err) {
            logger.error('Session destroy failed on logout landing', { error: err.message });
        }
        // The IDP round-trip ends here, so this is the one place an idp-mode session is
        // actually torn down — clear its cookies at every path they may exist at.
        clearPortalCookies(res);
        res.redirect(currentPathURI);
    });
}

const handleSilentSSO = async (req, res, next) => {
    // Skip if no IDP configured or silent SSO is disabled
    if (config.auth.mode !== 'idp' || !config.auth.idp?.silentSso) return next();

    if (req.isAuthenticated() || req.session.silentAuthRedirected) {
        return next();
    }

    // Multi-organization mode: the same hint an explicit login from this page would
    // send, so a silent sign-in only succeeds for the organization being browsed (or,
    // from the configured organization's pages, whichever one the IDP session belongs
    // to).
    let org;
    if (orgContext.isMultiOrganizationEnabled()) {
        try {
            org = await loginOrgHint(req, req.params.orgName);
        } catch (err) {
            logger.warn('Skipping silent SSO: organization lookup failed', { error: err.message });
            return next();
        }
    }

    req.session.returnTo = req.originalUrl;
    req.session.silentAuthRedirected = true;
    // Marks this particular round trip as silent (see passportConfig's silentLogin).
    // Unlike silentAuthRedirected, which stays set to stop repeat attempts, an explicit
    // login clears it, so a later Login click is never mistaken for a silent sign-in.
    req.session.silentLoginInFlight = true;
    req.session.save((err) => {
        if (err) {
            logger.error('Session save failed during silent SSO', { error: err.message });
            return next();
        }
        passport.authenticate('oauth2', { prompt: 'none', ...(org && { org }) })(req, res, next);
    });
};

const handleLocalLogin = async (req, res) => {
    const { username, password } = req.body;
    const orgName = req.params.orgName;
    const viewName = req.params.viewName;
    // orgName/viewName come from the URL and are echoed into the redirect targets
    // below; constrain them to safe handle characters so a crafted value (e.g. one
    // containing a backslash) can't turn a relative redirect into an off-site /
    // protocol-relative one. Fall back to a server-controlled login path otherwise.
    const SAFE_HANDLE = /^[a-zA-Z0-9_-]+$/;
    const baseUrl = (SAFE_HANDLE.test(orgName || '') && SAFE_HANDLE.test(viewName || ''))
        ? `${constants.ROUTE.BASE_PATH}/${orgName}${constants.ROUTE.VIEWS_PATH}${viewName}`
        : constants.ROUTE.BASE_PATH;

    if (config.auth.mode === 'idp') {
        return res.status(404).send('Not found');
    }
    if (!username || !password) {
        return res.redirect(`${baseUrl}/login?error=Username+and+password+are+required`);
    }

    const platformApiUrl = config.auth.local?.platformApiUrl;
    if (!platformApiUrl) {
        logger.error('Local auth attempted but auth.local.platform_api_url is not configured');
        return res.redirect(`${baseUrl}/login?error=Authentication+service+not+configured`);
    }

    let platformToken;
    try {
        const response = await axios.post(
            `${platformApiUrl}/api/portal/v0.9/auth/login`,
            new URLSearchParams({ username, password }).toString(),
            {
                headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
                httpsAgent: getLocalLoginHttpsAgent(config),
                timeout: 10000,
            }
        );
        platformToken = response.data.token;
    } catch (error) {
        if (error.response?.status === 401) {
            logger.warn('Platform API login failed: invalid credentials', { orgName });
            logUserAction('USER_LOGIN_FAILED', req, { orgName, reason: 'invalid_credentials' });
            return res.redirect(`${baseUrl}/login?error=Invalid+username+or+password`);
        }
        logger.error('Platform API login request failed', { error: error.message, orgName });
        return res.redirect(`${baseUrl}/login?error=Login+failed%2C+please+try+again`);
    }

    // Cryptographically verify the Platform API JWT against its RS256 public key
    // before trusting any claims — do not rely on the transport alone, since
    // auth.local.tls_skip_verify may be enabled. Fail closed if no key is configured.
    const publicKeyPath = config.auth.local?.publicKeyPath;
    if (!publicKeyPath) {
        logger.error('Local auth attempted but auth.local.public_key_path is not configured');
        return res.redirect(`${baseUrl}/login?error=Authentication+service+not+configured`);
    }
    const claims = await verifyPlatformJwtClaims(platformToken, publicKeyPath);
    if (!claims) {
        logger.error('Failed to verify platform API token');
        return res.redirect(`${baseUrl}/login?error=Login+failed%2C+please+try+again`);
    }

    // The credential is valid, but it belongs to a different organization than the one
    // this portal serves. authResolver would reject every subsequent API call anyway;
    // stopping here means the user gets a login error instead of a session that
    // silently 403s on every page. Reported as a plain credential failure — whether
    // this portal's organization is the caller's is not something to disclose.
    if (claims.org_handle && claims.org_handle.toLowerCase() !== orgContext.getHandle()) {
        logger.warn('Rejected login for a user outside this portal\'s organization', {
            expected: orgContext.getHandle(),
        });
        logUserAction('USER_LOGIN_FAILED', req, { orgName, reason: 'organization_mismatch' });
        setAccessErrorCode(res, 'LOGIN_ORG_MISMATCH');
        return res.redirect(`${baseUrl}/login?error=Invalid+username+or+password`);
    }

    // Role tiers come from the mode-independent authorization section — this is local
    // auth mode, where the old auth.idp.roles placement meant configuring the portal's
    // role names inside a block the docs describe as idp-only.
    const { admin: adminRole, subscriber: subscriberRole } = portalRoles();
    // Prefer the token's own roles claim: since authentication and authorization were
    // split, the Platform API expands a file-mode user's roles into both the scope claim
    // and a roles claim, so the portal can read the roles it was actually granted
    // instead of inferring a tier from the scopes they happened to expand into. The
    // scope heuristic below remains as a fallback for a Platform API predating that.
    const claimedRoles = rolesFromClaims(claims);
    const normalizedRoles = Array.isArray(claimedRoles)
        ? claimedRoles.filter(r => typeof r === 'string' && r.trim())
        : String(claimedRoles || '').split(/[\s,]+/).filter(Boolean);
    // Only honour the claim when it names a tier this portal was configured to
    // recognise. The Platform API's shipped roles are named for the platform
    // ("ap_admin"), not for the portal's tiers, so a claim carrying them would
    // otherwise resolve to no tier at all and silently demote an admin — the operator
    // opts in by pointing portal_roles at their role names.
    const configuredTiers = [adminRole, subscriberRole].filter(Boolean);
    const recognisedRoles = normalizedRoles.filter(r => configuredTiers.includes(r));
    let roles;
    let isAdmin;
    if (recognisedRoles.length) {
        roles = recognisedRoles;
        isAdmin = roles.includes(adminRole);
    } else {
        // Users with any dp: manage scope are treated as admins in the API Portal.
        isAdmin = claims.scopes.some(s => s.startsWith('dp:') && s.endsWith(':manage'));
        roles = isAdmin ? [adminRole] : [subscriberRole];
    }

    const returnTo = req.session.returnTo;
    let view = viewName;
    if (returnTo) {
        const startIndex = returnTo.indexOf('/views/') + 7;
        const endIndex = returnTo.indexOf('/', startIndex) !== -1
            ? returnTo.indexOf('/', startIndex)
            : returnTo.length;
        view = returnTo.substring(startIndex, endIndex) || viewName;
    }

    const profile = {
        firstName: claims.username || username,
        lastName: '',
        email: claims.email || username,
        imageURL: 'https://raw.githubusercontent.com/wso2/docs-bijira/refs/heads/main/en/devportal-theming/profile.svg',
        view,
        idToken: null,
        [constants.ROLES.ORGANIZATION_CLAIM]: claims.org_handle || orgName,
        returnTo: returnTo || baseUrl,
        accessToken: platformToken,
        refreshToken: null,
        authorizedOrgs: [claims.org_handle || orgName],
        [constants.ROLES.ROLE_CLAIM]: roles,
        [constants.ROLES.GROUP_CLAIM]: [],
        isAdmin,
        [constants.USER_ID]: claims.sub || username,
        userOrg: claims.org_handle || orgName,
        isLocalAuth: true,
    };

    req.session.regenerate((err) => {
        if (err) {
            logger.error('Session regeneration failed (platform-auth)', { error: err.message, stack: err.stack });
            return res.redirect(`${baseUrl}/login?error=Login+failed%2C+please+try+again`);
        }
        req.logIn(profile, (loginErr) => {
            if (loginErr) {
                logger.error('Platform-auth login session error', { error: loginErr.message, stack: loginErr.stack });
                return res.redirect(`${baseUrl}/login?error=Login+failed%2C+please+try+again`);
            }
            req.session.portalId = orgContext.getPortalId();
            logUserAction('USER_LOGIN', req, { orgName, isLocalAuth: true });
            res.set('Cache-Control', 'no-store');
            const redirectTo = returnTo || baseUrl;
            req.session.save((saveErr) => {
                if (saveErr) {
                    logger.error('Session save failed after local login', { error: saveErr.message });
                }
                res.redirect(redirectTo);
            });
        });
    });
};

module.exports = {
    login,
    handleCallback,
    handleSignUp,
    handleLogOut,
    handleLogOutLanding,
    handleSilentSSO,
    handleLocalLogin,
};
