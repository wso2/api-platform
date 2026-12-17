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

 
const express = require('express');
const { engine } = require('express-handlebars');
const passport = require('passport');
const session = require('express-session');
const path = require('path');
const logger = require('./config/logger');
const { auditMiddleware } = require('./middlewares/auditLogger');
const { SENSITIVE_FIELDS, redactUrl } = require('./utils/logRedaction');
const authRoute = require('./routes/pages/authRoute');
const orgContent = require('./routes/pages/orgContentRoute');
const apiContent = require('./routes/pages/apiContentRoute');
const applicationContent = require('./routes/pages/applicationsContentRoute');
const customContent = require('./routes/pages/customPageRoute');
const subscriptionsContent = require('./routes/pages/subscriptionsContentRoute');
const usageContent = require('./routes/pages/usageContentRoute');
const billingContent = require('./routes/pages/billingContentRoute');
const apiKeysOverviewContent = require('./routes/pages/apiKeysOverviewRoute');
const oauth2KeysContent = require('./routes/pages/oauth2KeysRoute');
const mcpRegistryRoute = require('./routes/pages/mcpRegistryRoute');
const { config, ORG_HANDLE_PATTERN } = require('./config/configLoader');
const { loadOrgArdManifest, loadRootArdManifest } = require('./controllers/agentContentController');
const { orgGuardMiddleware } = require('./middlewares/orgGuard');
const Handlebars = require('handlebars');
const constants = require("./utils/constants");
const designRoute = require('./routes/pages/designModeRoute');
const settingsRoute = require('./routes/pages/settingsRoute');
const apiWorkflowsRoute = require('./routes/pages/apiWorkflowsRoute');
const crypto = require('crypto');
const util = require('./utils/util');
const orgContext = require('./utils/orgContext');
const sessionStore = require('./db/sessionStoreConfig');
const sessionCookies = require('./utils/sessionCookies');
const { registerHelpers } = require('./helpers/handlebarsHelpers');
const { configurePassport } = require('./middlewares/passportConfig');
const { HealthChecker } = require('./health/checker');
const { createDatabaseCheck } = require('./health/databaseCheck');
const { parseAllowedClients } = require('./health/allowedClients');
const { registerHealthRoutes } = require('./health/routes');
const { securityHeaders } = require('./middlewares/securityHeaders');

const app = express();
// Do not advertise Express in response headers.
app.disable('x-powered-by');
// TLS is often terminated in front of the portal (kgateway in the cloud, where
// server.https.enabled is false). Trusting that one hop lets req.secure and req.protocol
// follow its X-Forwarded-Proto, which the session and XSRF cookies' Secure flag rely on.
app.set('trust proxy', sessionCookies.TRUSTED_PROXY_HOPS);
// Standard security headers on every response, set before any route can answer.
app.use(securityHeaders);
const sessionSecret = config.security.sessionSecret;

const SERVER_ID = crypto.randomUUID();

app.engine('.hbs', engine({
    extname: '.hbs'
}));

app.set('view engine', 'hbs');

registerHelpers();

// Session, passport and the XSRF cookie are mounted at BASE_PATH rather than app-wide,
// and that placement is load-bearing rather than tidiness.
//
// express-session skips itself entirely when the request path falls outside its cookie's
// `path` ("pathname mismatch" — it calls next() without creating req.session). With the
// cookie scoped to BASE_PATH, that means req.session is undefined for every true-root
// request. passport.session() then errors with "Login sessions require session support",
// so any unmatched root path — `/nope`, and `/favicon.ico`, which browsers fetch on their
// own — answered 500 with a logged stack trace instead of a plain 404. Confining all three
// to the prefix keeps the root a clean 404 (and keeps healthcheck probes off the session
// store entirely).
//
// The routes that DO answer at the root — /health, /ready, /, /robots.txt, /llms.txt — are
// registered below and need no session, so they are unaffected either way.
const sessionMiddleware = session({
    store: sessionStore,
    secret: sessionSecret,
    // Spelled out rather than left to the library default, so the logout path can expire
    // this exact cookie (utils/sessionCookies.js).
    name: sessionCookies.SESSION_COOKIE_NAME,
    resave: false,
    saveUninitialized: true,
    // Path must match the paths the browser actually requests — see the note above on
    // why the mount matches it.
    cookie: sessionCookies.sessionCookieOptions({ designMode: config.designMode?.enabled }),
});

// /health and /ready, registered at BOTH the true root and under the prefix, because the
// two ways they get probed see different paths: a container HEALTHCHECK or a Kubernetes
// probe dials the pod directly, with no ingress to add the prefix, while anything routed
// through the ingress that fronts a shared host only ever sees `${BASE_PATH}/*`.
// Registered up here, ahead of session, passport, audit and CSRF handling, so a probe
// never touches the session store (a probe every few seconds otherwise churns a row per
// check) and never writes an audit entry. Design mode has no database, so it registers
// no database check and always answers healthy.
//
// The checks run in the background every cache_ttl, and a probe is answered from the
// latest result, so a probe never waits on the database (a SELECT 1 can take up to
// check_timeout). Design mode, with no checks to run, stays on demand. server.js stops
// the refresher on shutdown, before it closes the database.
const healthChecker = new HealthChecker({ cacheTtlMs: config.health.cacheTtlMs });
if (!config.designMode?.enabled) {
    const db = require('./db/driver');
    const dbHealth = config.health.database;
    healthChecker.register('database', createDatabaseCheck({
        window: db.outcomeWindow,
        ping: db.healthPing,
        poolStats: db.poolStats,
        settings: dbHealth,
    }), { timeoutMs: dbHealth.checkTimeoutMs });
    healthChecker.start(config.health.cacheTtlMs);
}
registerHealthRoutes(app, {
    checker: healthChecker,
    allowedClients: parseAllowedClients('api_portal.health', config.health.allowedClients),
    basePath: constants.ROUTE.BASE_PATH,
});

// Convenience redirect for anyone hitting the container's true root directly (a
// path-routing proxy only ever forwards ${BASE_PATH}/*, so this never fires behind one):
// send / into the portal, which then resolves to the org's default view. Needs no session
// of its own, and deliberately gets none — see the sessionMiddleware note above.
app.get('/', (req, res) => res.redirect(constants.ROUTE.BASE_PATH + '/'));

// An organization's ARD manifest (Agentic Resource Discovery), which lists its agents for AI clients.
const ardManifestPath = (orgHandle) => `${constants.ROUTE.BASE_PATH}/${orgHandle}/.well-known/ard.json`;
// A portal of several organizations names none of them here: each is found from its own pages.
const singleOrgArd = () => util.artifactTypeEnabled('agents') && !orgContext.isMultiOrganizationEnabled();

app.get('/robots.txt', (req, res) => {
    res.type('text/plain').send(
        'User-agent: *\nAllow: /\n\n' +
        `# AI agent guidance: ${constants.ROUTE.BASE_PATH}/${orgContext.getHandle()}/views/{viewName}/llms.txt\n` +
        // ARD section 5.1: an entry-source directive.
        (singleOrgArd()
            ? `Agentmap: ${req.protocol}://${req.get('host')}${ardManifestPath(orgContext.getHandle())}\n`
            : '')
    );
});

app.get('/llms.txt', (req, res) => {
    const baseUrl = `${req.protocol}://${req.get('host')}`;
    // This portal serves exactly one organization, so name it outright rather than
    // asking the agent to supply a handle it would have to guess.
    const orgHandle = orgContext.getHandle();
    res.type('text/plain').send(
        `# API Portal & MCP Hub — AI Agent Entry Point\n\n` +
        `This portal serves a single organization, \`${orgHandle}\`, whose APIs, MCP servers,\n` +
        `and API workflows are organized into views.\n` +
        `The portal host is the origin you fetched this file from: ${baseUrl}\n\n` +
        `## Exploring APIs\n\n` +
        `To discover APIs, MCP servers, and API workflows published in a view, fetch the\n` +
        `view-specific index:\n\n` +
        `  ${baseUrl}${constants.ROUTE.BASE_PATH}/${orgHandle}/views/{viewName}/llms.txt\n\n` +
        `If the user has provided a URL that contains the view name, extract it from there.\n` +
        `If the view name is not specified, use \`default\`.\n` +
        (singleOrgArd()
            ? `\n## Discovering agents\n\nThe ARD manifest (Agentic Resource Discovery) lists the agents published ` +
              `for AI clients:\n\n  ${baseUrl}${ardManifestPath(orgHandle)}\n`
            : '')
    );
});

// ARD consumers look for a domain's manifest here (section 5.1). Only a single-organization portal
// answers; behind a proxy that forwards only the base path, the organization's own path still does.
const ardAgentsEnabled = (req, res, next) => (util.artifactTypeEnabled('agents')
    ? next() : res.status(404).json({ error: 'not_found' }));
app.get('/.well-known/ard.json', ardAgentsEnabled, loadRootArdManifest);

// Bound JSON/urlencoded body size (config-sourced).
const bodyLimit = config.uploads?.maxBytes || 10485760;

// The try-it proxy relays its request body verbatim, so neither parser may run
// for it — either one would consume the stream and leave only a re-serialised
// approximation of what the caller actually sent. Skipping them here (rather
// than mounting the proxy ahead of them) lets the proxy be registered after
// passport, so it can apply the same authentication gate as the page it serves.
// The pattern is owned by the route module so it tracks that route's mount path.
const tryoutProxy = require('./routes/pages/tryoutProxyRoute');
const skipForTryoutProxy = (parser) => (req, res, next) =>
    (tryoutProxy.BODY_PARSER_SKIP_PATTERN.test(req.path) ? next() : parser(req, res, next));

// Stripe webhook events: raw body, no session, verified by Stripe's signature. Registered
// ahead of the parsers below so they never consume the body it verifies.
require('./routes/billingWebhookRoute').mount(app);

app.use(skipForTryoutProxy(express.json({ limit: bodyLimit })));
app.use(skipForTryoutProxy(express.urlencoded({ extended: true, limit: bodyLimit })));

// Add audit logging middleware. Runs at the app level (before the BASE_PATH parent
// router strips the prefix), so the static-asset exclude paths carry BASE_PATH to match
// the real request paths; /health, /ready and /metrics stay at the true root.
const BP = constants.ROUTE.BASE_PATH;
app.use(auditMiddleware({
    excludePaths: ['/health', '/ready', '/metrics', '/favicon.ico', `${BP}/health`, `${BP}/ready`,
        `${BP}/styles`, `${BP}/scripts`, `${BP}/images`, `${BP}/technical-styles`, `${BP}/technical-scripts`],
    sensitiveFields: SENSITIVE_FIELDS,
}));

// An organization's own ARD manifest. Answered before the session and XSRF middleware below: it is
// publicly cacheable, so it must not carry a visitor's cookies. Design mode has no organization.
if (!config.designMode?.enabled) {
    app.get(ardManifestPath(':orgName'), ardAgentsEnabled,
        orgGuardMiddleware('orgName', (res, err) => res.status(err.status || 500)
            .json({ error: err.status === 404 ? 'not_found' : 'internal_error' })),
        loadOrgArdManifest);
}

// Session and everything that reads it stay scoped to BASE_PATH. passport.session()
// throws outright without req.session, and the XSRF cookie below is bound to the same
// path, so all three must share the session middleware's mount rather than sitting
// app-wide above it.
app.use(constants.ROUTE.BASE_PATH, sessionMiddleware);
app.use(constants.ROUTE.BASE_PATH, passport.initialize());
app.use(constants.ROUTE.BASE_PATH, passport.session());

// Expose the per-session CSRF token as a browser-readable cookie (double-submit
// pattern). Mutating fetches echo it back as X-CSRF-Token; the value matches
// what requireCsrfForMutatingApi expects (getSessionCsrfToken).
const { getSessionCsrfToken } = require('./middlewares/csrfProtection');
app.use(constants.ROUTE.BASE_PATH, (req, res, next) => {
    if (req.session) {
        res.cookie(sessionCookies.CSRF_COOKIE_NAME, getSessionCsrfToken(req),
            sessionCookies.csrfCookieOptions(req, { designMode: config.designMode?.enabled }));
    }
    next();
});


configurePassport(SERVER_ID);

// Everything below is mounted on a single parent router at BASE_PATH: a reverse proxy
// forwards only `${BASE_PATH}/*` here, so the portal mounts *itself* under the prefix.
// Inside `portal`, req.path/req.url are already stripped of BASE_PATH (Express strips a
// mount path), so the sub-routers below keep their bare paths ('/', '/:orgName/...') and
// need no knowledge of the prefix. Only the app-level middleware above (session, body
// parsers, passport, XSRF) — plus /health, /robots.txt, /llms.txt — stay at the true
// root; /health in particular is probed unprefixed by the Docker/compose healthchecks.
const portal = express.Router();

// API try-it proxy (Stoplight Elements `tryItCorsProxy`). Mounted first, after
// passport.initialize()/passport.session() (app-level), so req.user and
// req.isAuthenticated() are populated and the route can apply the same authentication
// gate the specification page it serves goes through. Its raw body survives because the
// parsers above skip this path (BODY_PARSER_SKIP_PATTERN includes BASE_PATH).
portal.use(constants.ROUTE.DEFAULT, tryoutProxy.router);

portal.use(constants.ROUTE.TECHNICAL_STYLES, express.static(path.join(require.main.filename, '../styles')));
portal.use(constants.ROUTE.TECHNICAL_SCRIPTS, express.static(path.join(require.main.filename, '../scripts')));

// Dev live-reload SSE endpoint — must be registered before org-resolution routes
if (process.env.NODE_ENV === 'development') {
    require('./liveReload').setup(portal);
}

// Redirect unrecognised prefix-level paths (e.g. ${BASE_PATH}/sitemap.xml) before
// the /:orgName route can treat them as org IDs. Redirects to the portal front door.
portal.use((req, res, next) => {
    const segments = req.path.split('/').filter(Boolean);
    if (segments.length === 1 && segments[0].includes('.')) {
        return res.redirect(constants.ROUTE.BASE_PATH + '/');
    }
    next();
});

//backend routes
// Spec-driven portal router (express-openapi-validator): request validation +
// fine-grained OAuth2 scope enforcement, dispatching by operationId to
// src/routes/api/handlers (/api/v0.9/..., /organizations, /login, ...).
// Registered before the page route tree so unmatched requests fall through to it.
const apiPortalRouter = require('./routes/api/apiPortalRouter');
portal.use(constants.ROUTE.DEFAULT, apiPortalRouter);

// The page renderers are not given the request. This keeps it available to them while a page
// request runs, so they offer only the account actions the signed-in user may take (utils/pageAccess).
portal.use(require('./utils/requestContext').middleware);

// Every page of an organization points AI clients at its ARD manifest (section 5.1, link relation).
portal.use((req, res, next) => {
    const orgHandle = /^\/([^/]+)\/views\//.exec(req.path)?.[1];
    if (req.method === 'GET' && orgHandle && ORG_HANDLE_PATTERN.test(orgHandle) && util.artifactTypeEnabled('agents')) {
        res.append('Link', `<${ardManifestPath(orgHandle)}>; rel="ard"; type="application/ai-catalog+json"`);
    }
    next();
});

// MCP Server Registry (OpenAPI v0.1)
portal.use('/registry/:orgHandle', mcpRegistryRoute);
portal.use('/:orgHandle/registry', mcpRegistryRoute);

if (config.designMode?.enabled) {
    const sampleApiLoader = require('./utils/sampleApiLoader');
    const layoutPath = config.designMode.pathToLayout;
    // Serve styles/images from pathToLayout first, fall back to src/defaultContent/
    portal.use(constants.ROUTE.STYLES, express.static(path.resolve(process.cwd(), layoutPath, 'styles')));
    portal.use(constants.ROUTE.STYLES, express.static(path.join(process.cwd(), './src/defaultContent/styles')));
    portal.use(constants.ROUTE.IMAGES, express.static(path.resolve(process.cwd(), layoutPath, 'images')));
    portal.use(constants.ROUTE.IMAGES, express.static(path.join(process.cwd(), './src/defaultContent/images')));
    portal.use(constants.ROUTE.MOCK, express.static(path.join(process.cwd(), config.designMode.apiSamplesPath)));
    // Serve API definition files by resolving the handle to the actual directory
    portal.get('/mock/:apiHandle/definition.yml', (req, res) => {
        const content = sampleApiLoader.getDefinition(req.params.apiHandle, config.designMode.apiSamplesPath);
        if (!content) return res.status(404).send('Not found');
        res.type('text/yaml').send(content);
    });
    portal.use(constants.ROUTE.DEFAULT, designRoute);
} else {
    portal.use(constants.ROUTE.STYLES, express.static(path.join(process.cwd(), './src/defaultContent/' + 'styles')));
    portal.use(constants.ROUTE.IMAGES, express.static(path.join(process.cwd(), './src/defaultContent/' + 'images')));
    portal.use(constants.ROUTE.DEFAULT, authRoute);
    portal.use(constants.ROUTE.DEFAULT, apiContent);
    portal.use(constants.ROUTE.DEFAULT, applicationContent);
    portal.use(constants.ROUTE.DEFAULT, orgContent);
    portal.use(constants.ROUTE.DEFAULT, settingsRoute);
    portal.use(constants.ROUTE.DEFAULT, apiWorkflowsRoute);
    portal.use(constants.ROUTE.DEFAULT, subscriptionsContent);
    portal.use(constants.ROUTE.DEFAULT, usageContent);
    portal.use(constants.ROUTE.DEFAULT, billingContent);
    portal.use(constants.ROUTE.DEFAULT, apiKeysOverviewContent);
    portal.use(constants.ROUTE.DEFAULT, oauth2KeysContent);
    // customContent is the catch-all page router and must stay last.
    portal.use(constants.ROUTE.DEFAULT, customContent);
}

app.use(constants.ROUTE.BASE_PATH, portal);


// 404 catch-all — must come after all page routes.
//
// A path outside BASE_PATH gets a plain 404, not the portal's branded error page. The few
// root paths this service does own (/health, /, /robots.txt, /llms.txt) are answered by
// their own routes above and never reach here, so anything left is either a stray request
// or — on a host where an ingress fronts several portals under different prefixes —
// someone else's path entirely. Rendering this portal's chrome and "home" link over it
// would claim a page that isn't ours. Inside the prefix a 404 IS ours, so it still gets
// the full page.
app.use((req, res, next) => {
    const err = new Error('Not Found');
    err.status = 404;
    const BASE = constants.ROUTE.BASE_PATH;
    if (req.path !== BASE && !req.path.startsWith(BASE + '/')) {
        return res.status(404).type('text/plain').send('Not Found');
    }
    next(err);
});

// Central error handler
app.use(async (err, req, res, next) => {
    if (res.headersSent) return;
    const status = err.status || 500;

    if (status >= 500) {
        logger.error('Application error', {
            error: err.message,
            stack: err.stack,
            url: redactUrl(req.url),
            method: req.method,
            operation: 'expressErrorHandler'
        });
    }

    // Destroy session on auth errors. The cookies go with it, at every path they may have
    // been written at — express-session stops emitting Set-Cookie once req.session is gone,
    // so without this the browser keeps presenting a cookie for a session that no longer
    // exists (see utils/sessionCookies.js).
    if (status === 401 && req.session) {
        req.session.destroy(() => {});
        sessionCookies.clearPortalCookies(res);
    }

    // Ensure chrome partials exist — registered by registerPartials for normal requests,
    // but may be absent for early-pipeline errors (unmatched route, startup crash).
    ['header', 'sidebar', 'footer', 'delete-confirmation'].forEach(name => {
        if (!Handlebars.partials[name]) Handlebars.registerPartial(name, '');
    });

    const errorType = err.errorType || (status === 404 ? '404' : status === 403 ? '403' : '500');
    // Always this instance's own organization — never the first path segment of the
    // failed request. A 404 from orgGuard means that segment named some *other*
    // organization, and echoing it back would point the error page's "home" link
    // outside this portal.
    // Resolved rather than hardcoded to 'default', so the "home" link still points at a
    // view that exists after that one has been renamed or deleted. Never throws — see
    // orgContext.getFallbackViewHandle — which matters on this path above all others.
    const baseUrl = constants.ROUTE.BASE_PATH + '/' + orgContext.getHandle() + constants.ROUTE.VIEWS_PATH + await orgContext.getFallbackViewHandle();
    let profile = typeof req.isAuthenticated === 'function' && req.isAuthenticated() ? req.user : null;
    // The page's links point at the configured organization; in multi-organization mode a
    // user of another one is no administrator there (see orgGuard). Compared with the
    // stored idp_ref_id — what sign-ins are matched against, which auth.idp_org_id need
    // not equal (an unset setting leaves the stored value alone). Must not throw on this
    // path, so a failed lookup counts as foreign: a missing admin link is the safe
    // default.
    if (profile && orgContext.isMultiOrganizationEnabled()) {
        const idpRefId = await orgContext.getConfiguredOrgIdpRefId().catch(() => null);
        if (orgContext.isForeignOrgSession(profile, { idp_ref_id: idpRefId })) {
            profile = { ...profile, isAdmin: false };
        }
    }
    const templateContent = { baseUrl, errorType, profile, signUpEnabled: Boolean(config.auth?.idp?.signUpUrl) };

    const html = util.renderTemplate('../pages/error-page/page.hbs', './src/defaultContent/layout/main.hbs', templateContent, true);
    res.status(status).send(html);
});


module.exports = app;
// For server.js's shutdown sequence. A property of the app, not app.locals or a
// setting, as both of those are handed to every template.
module.exports.healthChecker = healthChecker;

