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

/* eslint-disable no-undef */
const path = require('path');
const fs = require('fs');
const marked = require('marked');
const Handlebars = require('handlebars');
const logger = require('../config/logger');
const { CustomError, NotFoundError, ValidationError, ConflictError } = require('../utils/errors/customErrors');
const { validateTemplateAttributes } = require('./themeTemplateCheck');
const { renderStoredTemplate, storedPartial } = require('./storedTemplates');
const orgDao = require('../dao/organizationDao');
const constants = require('../utils/constants');
const unzipper = require('unzipper');
const zlib = require('zlib');
const { config } = require('../config/configLoader');
const { body, param, query } = require('express-validator');
const db = require('../db/driver');
const apiDao = require('../dao/apiDao');
const subscriptionPlanDao = require('../dao/subscriptionPlanDao');
const subscriptionPlanDTO = require('../dto/subscriptionPlanDto');
const planConditions = require('./subscriptionPlanConditions');
const billingVisibility = require('../services/billing/billingVisibility');
const { currentRequest } = require('./requestContext');
const { pagePartials } = require('./pagePartials');
const { pageAccess } = require('./pageAccess');
const billingConfigurationDao = require('../dao/billingConfigurationDao');
const filePrefix = '/src/defaultContent/';

// Function to load and convert markdown file to HTML
async function loadMarkdown(filename, dirName) {

    const filePath = path.join(process.cwd(), dirName, filename);
    if (fs.existsSync(filePath)) {
        const fileContent = fs.readFileSync(filePath, constants.CHARSET_UTF8);
        return marked.parse(fileContent);
    } else {
        return null;
    }
};


/**
 * In design mode, if a template/layout file doesn't exist at the given path
 * (which may be under a custom pathToLayout), fall back to the same relative
 * path under src/defaultContent/.
 */
function resolveDesignFallback(filePath) {
    if (!config.designMode?.enabled) return filePath;
    // Resolve relative to cwd so both relative and absolute pathToLayout values work
    const abs = path.resolve(process.cwd(), filePath);
    if (fs.existsSync(abs)) return abs;
    const designRoot = path.resolve(process.cwd(), config.designMode.pathToLayout);
    if (abs.startsWith(designRoot)) {
        // Strip the leading path separator so the relative part doesn't look absolute
        const relative = abs.slice(designRoot.length).replace(/^[/\\]/, '');
        return path.resolve(process.cwd(), './src/defaultContent', relative);
    }
    return abs;
}

// Matches the mount-prefix token the templates write in front of an absolute asset
// path (`{{basePath}}/styles/main.css`, see helpers/handlebarsHelpers.js). Optional, so
// the same pattern also matches a theme authored before the prefix existed, whose
// references are bare (`/styles/main.css`). Tolerates the `{{ basePath }}` spacing a
// hand-written theme may use.
//
// Every rewrite below CONSUMES this token rather than matching after it: the
// replacement is built from constants.API_PORTAL_API.orgPath(), which already begins
// with ROUTE.BASE_PATH, so leaving the token in place would emit the prefix twice
// (`/api-portal/api-portal/api/v0.9/...`) and 404 the asset.
const BASE_PATH_TOKEN_RE = '(?:\\{\\{\\s*basePath\\s*\\}\\})?';

/** `<BASE_PATH>/api/v0.9/views/<view>/asset?` — the view's public theme-asset endpoint. */
function viewAssetEndpoint(orgId, viewName) {
    return `${constants.API_PORTAL_API.orgPath(orgId)}/views/${viewName}/asset?`;
}

/**
 * `orgId=<org>&` when an organization is known, else nothing. orgPath() ignores its
 * argument, so the organization travels only in this parameter. Without it, an asset that a
 * stylesheet references resolves against the session or configured organization, not the
 * organization whose page is being rendered (see orgContext.resolvePublicContentOrg).
 */
function viewAssetOrgQuery(orgId) {
    return orgId ? `orgId=${encodeURIComponent(orgId)}&` : '';
}

/**
 * Rewrite `{{basePath}}/styles/` (or a legacy bare `/styles/`) reference in a layout
 * or stylesheet to the view asset endpoint, carrying orgId so the PUBLIC endpoint can
 * resolve the view's theme even without a session — e.g. anonymous view pages and the
 * pre-auth login page.
 *
 * Centralised on purpose: this rewrite used to be hand-written at every render
 * and upload site, and any site that omitted orgId served the default stylesheet
 * to logged-out users. Route all `/styles/` rewrites through here so theming
 * stays consistent across every page instead of breaking one scenario at a time.
 */
function rewriteViewStyles(content, orgId, viewName) {
    // orgId/viewName are identifiers interpolated into the layout string that is later
    // passed to Handlebars.compile() (see renderTemplateWithView / renderTemplateFromAPI).
    // Handlebars metacharacters ({ }) would turn a crafted viewName into live template
    // code (SSTI), and .escape() upstream does not neutralize braces — so reject them
    // here at the single choke point. A null byte is never legitimate either.
    for (const [label, value] of [['orgId', orgId], ['viewName', viewName]]) {
        if (typeof value === 'string' && /[{}\0]/.test(value)) {
            throw new CustomError(400, constants.ERROR_CODE[400], `Invalid ${label}: illegal characters`);
        }
    }
    return content.replace(
        new RegExp(`${BASE_PATH_TOKEN_RE}/styles/`, 'g'),
        `${viewAssetEndpoint(orgId, viewName)}orgId=${orgId}&fileType=style&fileName=`
    );
}

/**
 * Rewrite every sibling-stylesheet `@import` in an uploaded theme's main.css to the
 * view asset endpoint.
 *
 * main.css is itself served from `…/asset?fileType=style&fileName=main.css`, so a
 * relative `@import "home.css"` resolves against THAT url's directory
 * (`…/views/<view>/home.css`) and 404s, while a root-absolute `/styles/home.css`
 * resolves to the built-in static mount — quietly serving the default stylesheet in
 * place of the uploaded theme's own copy. Every spelling therefore routes through the
 * endpoint, and every import does, not just the three that used to be listed here.
 *
 * Only a bare quoted path is matched, so a remote import written the other legal way
 * (`@import url("https://fonts.googleapis.com/…")`) is left untouched. The captured
 * name is restricted to a flat basename, so nothing that could escape the query
 * parameter — a quote, a brace, a path separator — can reach the rewritten URL.
 */
function rewriteViewStyleImports(content, orgId, viewName) {
    const pattern = new RegExp(
        `@import\\s*(['"])${BASE_PATH_TOKEN_RE}(?:\\.{0,2}/styles/|\\./)?([A-Za-z0-9._-]+\\.css)\\1\\s*;`,
        'g'
    );
    return content.replace(pattern, (_match, _quote, fileName) =>
        `@import url("${viewAssetEndpoint(orgId, viewName)}${viewAssetOrgQuery(orgId)}fileType=style&fileName=${fileName}");`);
}

/**
 * Rewrite quoted image references in an uploaded theme to the view asset endpoint, so
 * the theme's own uploaded images win over the built-in defaults.
 *
 * Both spellings a theme can use are matched: the absolute `{{basePath}}/images/<file>`
 * that templates write, and the stylesheet-relative `../images/<file>` that a CSS file
 * under styles/ writes. The relative form MUST be rewritten rather than left alone —
 * the stylesheet is itself served from `…/asset?fileName=<sheet>.css`, so `../images/x`
 * would resolve to `…/views/<view>/images/x`, which is not a route at all. Sending it
 * through the endpoint instead degrades to the packaged default asset when the theme
 * doesn't carry that image (see apiPortalService.getOrgContent), which is exactly what
 * a root-absolute `/images/x` used to do off the static mount.
 */
function rewriteViewImages(content, orgId, viewName) {
    const target = `${viewAssetEndpoint(orgId, viewName)}${viewAssetOrgQuery(orgId)}fileType=image&fileName=$1`;
    let out = content;
    for (const quote of ['"', "'"]) {
        out = out.replace(
            new RegExp(`${quote}(?:${BASE_PATH_TOKEN_RE}|\\.{1,2})/images/([^${quote}]+)`, 'g'),
            `${quote}${target}`
        );
    }
    return out;
}

// Human-readable name per artifact type, used to build the landing-page copy.
const ARTIFACT_TYPE_LABELS = {
    'apis': 'APIs',
    'mcp-servers': 'MCP servers',
    'api-workflows': 'workflows',
    'agents': 'agents',
};

const artifactTypeEnabled = (type) => (config.artifacts?.enabledTypes || []).includes(type);

/**
 * Per-artifact-type flags every page render carries, derived from
 * [api_portal.artifacts]. Templates branch on these booleans rather than on a
 * single mode value, so the types stay independent and adding one is a new entry
 * rather than a new enum member.
 *
 * artifactTypesLabel is built here rather than branched in Handlebars: with N
 * independent types the hero copy would otherwise need a branch per combination.
 * It follows the configured order, so an operator listing "mcp-servers" first
 * sees it first.
 */
function artifactFlags() {
    const labels = (config.artifacts?.enabledTypes || [])
        .map((t) => ARTIFACT_TYPE_LABELS[t])
        .filter(Boolean);
    const artifactTypesLabel = labels.length > 1
        ? `${labels.slice(0, -1).join(', ')} & ${labels[labels.length - 1]}`
        : (labels[0] || '');

    return {
        showApisNav: artifactTypeEnabled('apis'),
        showMcpServersNav: artifactTypeEnabled('mcp-servers'),
        showApiWorkflowsNav: artifactTypeEnabled('api-workflows'),
        showAgentsNav: artifactTypeEnabled('agents'),
        artifactTypesLabel,
    };
}

/**
 * Whether the portal's AI features (AI Ready chips, "Try with AI"/"Discover with AI"
 * prompts) should render for this org+view. Backed by the LLM Instructions config's
 * `aiEnabled` toggle — the actual AI switch. These used to be gated on
 * showApiWorkflowsNav (`artifactTypeEnabled('api-workflows')`), which meant turning
 * off the API Workflows artifact type also silently removed every AI affordance.
 *
 * Fails open (AI shown) if the lookup errors: the toggle is a presentation choice,
 * so a transient read failure must not blank the page's primary actions.
 */
async function resolveAiEnabled(orgId, viewName) {
    if (!orgId || !viewName) return true; // design mode / no view context — nothing to opt out of
    try {
        return !(await isAiDisabledForPortal(orgId, viewName));
    } catch (err) {
        logger.warn('Could not resolve AI enablement; defaulting to enabled', {
            orgId, viewName, error: err.message
        });
        return true;
    }
}

/**
 * Whether the organization sells paid plans, that is, has a billing configuration. The sidebar shows
 * the Billing pages (Invoices and Usage) only then.
 */
async function resolveBillingEnabled(orgId) {
    if (!orgId) return false;
    try {
        return Boolean(await billingConfigurationDao.get(orgId));
    } catch (err) {
        logger.warn('Could not resolve whether billing is enabled; hiding billing pages', { orgId, error: err.message });
        return false;
    }
}

/**
 * What the user of the page being rendered may do (utils/pageAccess), so that the page shows only
 * the account actions the REST API will allow. Nothing for a page rendered outside a request.
 */
async function resolvePageAccess() {
    return pageAccess(currentRequest());
}

function renderTemplate(templatePath, layoutPath, templateContent, isTechnical) {

    let completeTemplatePath;
    if (isTechnical) {
        completeTemplatePath = path.join(require.main.filename, templatePath);
    } else {
        completeTemplatePath = resolveDesignFallback(templatePath);
    }

    const templateResponse = fs.readFileSync(completeTemplatePath, constants.CHARSET_UTF8);
    const completeLayoutPath = resolveDesignFallback(layoutPath);
    const layoutResponse = fs.readFileSync(completeLayoutPath, constants.CHARSET_UTF8)

    const template = Handlebars.compile(templateResponse.toString());
    const layout = Handlebars.compile(layoutResponse.toString());

    const partials = pagePartials();
    const slots = {};
    const flags = artifactFlags();
    // Design mode renders from disk with no organization, so there is no per-view
    // llms-config to consult — show the AI affordances so designers can style them.
    const enrichedContent = { ...flags, aiEnabled: true, ...templateContent, slots };
    return layout({
        ...enrichedContent,
        body: template(enrichedContent, { partials }),
        apiPortalApiConfig: {
            basePath: constants.ROUTE.BASE_PATH,
            base: constants.API_PORTAL_API.BASE_SEGMENT,
            version: constants.API_PORTAL_API.VERSION,
        },
        devReloadEnabled: process.env.NODE_ENV === 'development',
    }, { partials });
}

/**
 * Like renderTemplate, but applies the active view's uploaded theme: when the
 * view has a custom main.css, the layout's `/styles/` references are rewritten to
 * the view asset endpoint, so themed CSS loads (and inherited stylesheets resolve
 * via the endpoint's defaultContent fallback). Used by logged-in "technical" pages
 * (subscriptions, API keys) and the login page so they match the view theme
 * instead of always rendering the packaged default stylesheet.
 */
async function renderTemplateWithView(templatePath, layoutPath, templateContent, isTechnical, orgId, viewName) {
    const completeTemplatePath = isTechnical
        ? path.join(require.main.filename, templatePath)
        : resolveDesignFallback(templatePath);
    const templateResponse = fs.readFileSync(completeTemplatePath, constants.CHARSET_UTF8);

    const completeLayoutPath = resolveDesignFallback(layoutPath);
    let layoutResponse = fs.readFileSync(completeLayoutPath, constants.CHARSET_UTF8);

    if (orgId && viewName) {
        const styleContent = await orgDao.getContent({ orgId, fileType: 'style', viewName, fileName: 'main.css' });
        if (styleContent) {
            // Carry orgId so the (public) asset endpoint can resolve the view's theme even
            // when there's no session yet — e.g. the pre-auth login page.
            layoutResponse = rewriteViewStyles(layoutResponse, orgId, viewName);
        }
    }

    const template = Handlebars.compile(templateResponse.toString());
    const layout = Handlebars.compile(layoutResponse.toString());

    const partials = pagePartials();
    const slots = {};
    const flags = artifactFlags();
    const aiEnabled = await resolveAiEnabled(orgId, viewName);
    const billingEnabled = await resolveBillingEnabled(orgId);
    const access = await resolvePageAccess();
    const enrichedContent = { ...flags, ...templateContent, aiEnabled, billingEnabled, access, slots };
    return layout({
        ...enrichedContent,
        body: template(enrichedContent, { partials }),
        apiPortalApiConfig: {
            basePath: constants.ROUTE.BASE_PATH,
            base: constants.API_PORTAL_API.BASE_SEGMENT,
            version: constants.API_PORTAL_API.VERSION,
        },
        devReloadEnabled: process.env.NODE_ENV === 'development',
    }, { partials });
}

async function loadLayoutFromAPI(orgId, viewName) {

    var layoutContent = await orgDao.getContent({
        orgId: orgId,
        fileType: constants.FILE_TYPE.LAYOUT,
        fileName: constants.FILE_NAME.MAIN,
        viewName: viewName
    });
    if (layoutContent) {
        return layoutContent.file_content.toString(constants.CHARSET_UTF8);
    } else {
        return "";
    }
}

async function loadTemplateFromAPI(orgId, filePath, viewName) {

    var templateContent = await orgDao.getContent({
        orgId: orgId,
        filePath: filePath,
        fileType: constants.FILE_TYPE.TEMPLATE,
        fileName: constants.FILE_NAME.PAGE,
        viewName: viewName
    });
    return templateContent ? templateContent.file_content.toString(constants.CHARSET_UTF8) : "";
}

async function renderTemplateFromAPI(templateContent, orgId, orgName, filePath, viewName) {

    const templateResponse = fs.readFileSync(path.join(process.cwd(), filePrefix + filePath + '/page.hbs'), constants.CHARSET_UTF8);
    const completeLayoutPath = path.join(process.cwd(), filePrefix + 'layout/main.hbs');

    layoutResponse = fs.readFileSync(completeLayoutPath, constants.CHARSET_UTF8);
    const styleContent = await orgDao.getContent({ orgId: orgId, fileType: 'style', viewName: viewName, fileName: 'main.css' });
    if (styleContent) {
        layoutResponse = rewriteViewStyles(layoutResponse, orgId, viewName);
    }

    const template = Handlebars.compile(templateResponse.toString());
    const layout = Handlebars.compile(layoutResponse.toString());

    const partials = pagePartials();
    const slots = {};
    const flags = artifactFlags();
    const aiEnabled = await resolveAiEnabled(orgId, viewName);
    const billingEnabled = await resolveBillingEnabled(orgId);
    const access = await resolvePageAccess();
    // The organization's ARD manifest, linked from every page head (rel="ard").
    const ardUrl = flags.showAgentsNav && orgName
        ? `${constants.ROUTE.BASE_PATH}/${encodeURIComponent(orgName)}/.well-known/ard.json` : null;
    const enrichedContent = { ...flags, ...templateContent, aiEnabled, billingEnabled, access, slots, ardUrl };
    return layout({
        ...enrichedContent,
        body: template(enrichedContent, { partials }),
        apiPortalApiConfig: {
            basePath: constants.ROUTE.BASE_PATH,
            base: constants.API_PORTAL_API.BASE_SEGMENT,
            version: constants.API_PORTAL_API.VERSION,
        },
        devReloadEnabled: process.env.NODE_ENV === 'development',
    }, { partials });

}

/**
 * Renders a text page (Markdown, llms.txt). The partial that holds its content is the view's
 * stored one, or the default one when it has none.
 */
function renderTextPage(pagePath, content, name, stored, defaultPath) {
    const read = (file) => fs.readFileSync(path.join(process.cwd(), filePrefix + file), constants.CHARSET_UTF8);
    const partial = stored
        ? storedPartial(stored.file_content.toString(constants.CHARSET_UTF8), () => read(defaultPath), (error) => {
            logger.warn('Stored text template could not be rendered, using the default one', { partial: name, error: error.message });
        })
        : read(defaultPath);
    return Handlebars.compile(read(pagePath))(content, { partials: { ...pagePartials(), [name]: partial } });
}

async function renderLlmsTxt(templateContent, orgId, viewName) {

    const dbPartial = await orgDao.getContent({
        orgId: orgId,
        fileType: 'partial',
        viewName: viewName,
        fileName: 'llms-txt.hbs'
    });
    return renderTextPage('pages/llms-txt/page.hbs', templateContent,
        'llms-txt', dbPartial, 'pages/llms-txt/partials/llms-txt.hbs');
}

async function renderMarkdownTemplateFromAPI(templateContent, orgId, filePath, viewName) {

    const partialName = path.basename(filePath) + '-md';
    const dbPartial = await orgDao.getContent({
        orgId: orgId,
        fileType: 'partial',
        viewName: viewName,
        fileName: partialName + '.hbs'
    });
    return renderTextPage(filePath + '/page-md.hbs', templateContent,
        partialName, dbPartial, filePath + '/partials/' + partialName + '.hbs');
}

/**
 * Renders a page inside the given layout, which can be the view's stored one. The default layout is
 * used when that one cannot be rendered.
 *
 * orgId, when given, decides whether the sidebar shows the subscriber's Billing pages.
 */
async function renderGivenTemplate(templatePage, layoutPage, templateContent, orgId) {

    const template = Handlebars.compile(templatePage.toString());
    const partials = pagePartials();
    const slots = {};
    const flags = artifactFlags();
    // No view is threaded through here (applications, settings, api-workflows), so
    // the per-view AI toggle can't be resolved. Default to enabled rather than leaving
    // it undefined, which would silently hide AI affordances on those pages — none of
    // them gate on it today, and a falsy default would make that a trap later.
    const billingEnabled = await resolveBillingEnabled(orgId);
    const access = await resolvePageAccess();
    const enrichedContent = { ...flags, aiEnabled: true, ...templateContent, billingEnabled, access, slots };
    const layoutContent = {
        ...enrichedContent,
        body: template(enrichedContent, { partials }),
        apiPortalApiConfig: {
            basePath: constants.ROUTE.BASE_PATH,
            base: constants.API_PORTAL_API.BASE_SEGMENT,
            version: constants.API_PORTAL_API.VERSION,
        },
        devReloadEnabled: process.env.NODE_ENV === 'development',
    };
    try {
        return renderStoredTemplate(layoutPage.toString(), layoutContent, { partials });
    } catch (error) {
        logger.warn('Layout could not be rendered, using the default one', { orgId, error: error.message });
        const defaultLayout = fs.readFileSync(path.join(process.cwd(), filePrefix + 'layout/main.hbs'), constants.CHARSET_UTF8);
        return Handlebars.compile(defaultLayout)(layoutContent, { partials });
    }
}

const HTTP_CODE_TO_CATALOG = {
    400: 'COMMON_VALIDATION_ERROR',
    401: 'UNAUTHORIZED',
    403: 'FORBIDDEN',
    404: 'RESOURCE_NOT_FOUND',
    405: 'METHOD_NOT_ALLOWED',
    409: 'CONFLICT',
    413: 'PAYLOAD_TOO_LARGE',
    500: 'INTERNAL_SERVER_ERROR',
};

function getErrors(errors) {
    const errorList = [];
    errors.errors.forEach(element => {
        errorList.push({ field: element.path || element.param || undefined, message: element.msg });
    });
    return errorList;
}

// Page controllers hand the central error handler (src/app.js) a status on
// `error.status`, but a DAO-level CustomError carries its HTTP status on
// `statusCode` instead. Forcing 500 in every catch turned a genuinely
// client-side failure — most visibly a URL naming a view that doesn't exist,
// where viewDao.getId throws CustomError(404) — into the "Oops! Something went
// wrong" 500 page. Preserve only the statuses the error page actually renders;
// anything else really is a 500.
const PAGE_ERROR_STATUSES = new Set([400, 403, 404]);

function pageErrorStatus(error) {
    const status = error?.statusCode ?? error?.status;
    return PAGE_ERROR_STATUSES.has(status) ? status : 500;
}

function handleError(res, error) {
    if (db.isDuplicateKeyError(error)) {
        // Raw driver messages (pg/sqlite/mssql) can echo internal constraint/table
        // names — unlike Sequelize's own UniqueConstraintError#errors[], there's no
        // structured field-level message to surface, so keep the response generic
        // per this repo's error-handling rules (never leak raw DB error text).
        return res.status(409).json({
            status: 'error',
            code: 'CONFLICT',
            message: 'Conflict',
            errors: [{ message: 'A record with these values already exists.' }],
        });
    } else if (error instanceof ConflictError) {
        return sendError(res, 409, 'Conflict', { code: 'CONFLICT', errors: error.errors });
    } else if (error instanceof ValidationError) {
        return res.status(400).json({
            status: 'error',
            code: 'COMMON_VALIDATION_ERROR',
            message: 'Bad Request',
            errors: error.errors || [{ message: error.message }],
        });
    } else if (error instanceof NotFoundError) {
        return res.status(404).json({
            status: 'error',
            code: 'RESOURCE_NOT_FOUND',
            message: 'Resource Not Found',
            errors: [],
        });
    } else if (error instanceof CustomError) {
        const code = error.catalogCode || HTTP_CODE_TO_CATALOG[error.statusCode] || 'INTERNAL_SERVER_ERROR';
        return res.status(error.statusCode).json({
            status: 'error',
            code,
            message: error.message,
            errors: error.description ? [{ message: error.description }] : [],
        });
    } else {
        return res.status(500).json({
            status: 'error',
            code: 'INTERNAL_SERVER_ERROR',
            message: 'Internal Server Error',
            errors: [],
        });
    }
}

/**
 * Emit a standard error response body:
 *   { status: 'error', code, message, errors, [details], [trackingId] }
 * `code` defaults to the HTTP-status catalog entry; pass opts.code to override
 * with a resource-specific code. `errors` is always present (empty array when
 * there are no field-level errors), matching handleError's shape.
 */
function sendError(res, statusCode, message, opts = {}) {
    const body = {
        status: 'error',
        code: opts.code || HTTP_CODE_TO_CATALOG[statusCode] || 'INTERNAL_SERVER_ERROR',
        message,
        errors: opts.errors || [],
    };
    if (opts.details) body.details = opts.details;
    if (opts.trackingId) body.trackingId = opts.trackingId;
    return res.status(statusCode).json(body);
}

/**
 * Wrap a fully-materialized list in the standard collection envelope:
 *   { count, list, pagination: { limit, offset, total } }
 * `total` is the grand total across all pages; `count` is the number of items
 * returned in this page. limit/offset are applied here (in-memory) so every
 * list endpoint paginates consistently.
 */
function toPaginatedList(list, req) {
    const total = list.length;
    const limit = Math.min(Math.max(parseInt((req.query && req.query.limit) || '20', 10) || 20, 0), 100);
    const offset = Math.max(parseInt((req.query && req.query.offset) || '0', 10) || 0, 0);
    const page = list.slice(offset, offset + limit);
    return {
        count: page.length,
        list: page,
        pagination: { limit, offset, total },
    };
}

/**
 * Resolve the acting user identity from a request for audit columns
 * (CREATED_BY / UPDATED_BY). Covers every auth mode wired in the portal:
 *   - OpenAPI router (authResolver): oauth2 / platform-jwt set req.auth.userId
 *   - enforceSecurity router (e.g. MCP registry): sets req[constants.USER_ID]
 *   - session/passport users: req.user.sub
 * Machine credentials (API key, mTLS) carry no user identity, so fall back to
 * the SYSTEM actor to keep the NOT NULL audit columns satisfiable instead of
 * throwing a constraint violation.
 */
function resolveActor(req) {
    return req?.auth?.userId
        || req?.[constants.USER_ID]
        || req?.user?.[constants.USER_ID]
        || constants.SYSTEM_ACTOR;
}

// CRC-32 lookup table (IEEE 802.3 polynomial) used by the ZIP writer below.
const CRC32_TABLE = (() => {
    const table = new Int32Array(256);
    for (let n = 0; n < 256; n++) {
        let c = n;
        for (let k = 0; k < 8; k++) {
            c = c & 1 ? 0xEDB88320 ^ (c >>> 1) : c >>> 1;
        }
        table[n] = c;
    }
    return table;
})();

function crc32(buf) {
    let crc = -1;
    for (let i = 0; i < buf.length; i++) {
        crc = (crc >>> 8) ^ CRC32_TABLE[(crc ^ buf[i]) & 0xFF];
    }
    return (crc ^ -1) >>> 0;
}

// Builds a ZIP archive entirely in memory (no filesystem writes), using DEFLATE
// via the built-in zlib. `entries` is an array of { path, content } where path is
// the forward-slash entry name and content is a Buffer. Returns the archive Buffer.
function createZipBuffer(entries) {
    const localParts = [];
    const centralParts = [];
    let offset = 0;

    for (const entry of entries) {
        const nameBuf = Buffer.from(entry.path, constants.CHARSET_UTF8);
        const content = Buffer.isBuffer(entry.content) ? entry.content : Buffer.from(entry.content);
        const crc = crc32(content);
        const compressed = zlib.deflateRawSync(content);
        const method = 8; // DEFLATE

        const local = Buffer.alloc(30);
        local.writeUInt32LE(0x04034b50, 0);   // local file header signature
        local.writeUInt16LE(20, 4);           // version needed to extract
        local.writeUInt16LE(0x0800, 6);       // general purpose flag: UTF-8 filename (bit 11)
        local.writeUInt16LE(method, 8);
        local.writeUInt16LE(0, 10);           // mod time
        local.writeUInt16LE(0x21, 12);        // mod date (1980-01-01)
        local.writeUInt32LE(crc, 14);
        local.writeUInt32LE(compressed.length, 18);
        local.writeUInt32LE(content.length, 22);
        local.writeUInt16LE(nameBuf.length, 26);
        local.writeUInt16LE(0, 28);           // extra field length
        localParts.push(local, nameBuf, compressed);

        const central = Buffer.alloc(46);
        central.writeUInt32LE(0x02014b50, 0);  // central directory header signature
        central.writeUInt16LE(20, 4);          // version made by
        central.writeUInt16LE(20, 6);          // version needed to extract
        central.writeUInt16LE(0x0800, 8);      // general purpose flag: UTF-8 filename
        central.writeUInt16LE(method, 10);
        central.writeUInt16LE(0, 12);          // mod time
        central.writeUInt16LE(0x21, 14);       // mod date
        central.writeUInt32LE(crc, 16);
        central.writeUInt32LE(compressed.length, 20);
        central.writeUInt32LE(content.length, 24);
        central.writeUInt16LE(nameBuf.length, 28);
        central.writeUInt16LE(0, 30);          // extra field length
        central.writeUInt16LE(0, 32);          // file comment length
        central.writeUInt16LE(0, 34);          // disk number start
        central.writeUInt16LE(0, 36);          // internal file attributes
        central.writeUInt32LE(0, 38);          // external file attributes
        central.writeUInt32LE(offset, 42);     // relative offset of local header
        centralParts.push(central, nameBuf);

        offset += local.length + nameBuf.length + compressed.length;
    }

    const localBuf = Buffer.concat(localParts);
    const centralBuf = Buffer.concat(centralParts);

    const end = Buffer.alloc(22);
    end.writeUInt32LE(0x06054b50, 0);          // end of central directory signature
    end.writeUInt16LE(0, 4);                   // number of this disk
    end.writeUInt16LE(0, 6);                   // disk with central directory start
    end.writeUInt16LE(entries.length, 8);      // central dir records on this disk
    end.writeUInt16LE(entries.length, 10);     // total central dir records
    end.writeUInt32LE(centralBuf.length, 12);  // size of central directory
    end.writeUInt32LE(localBuf.length, 16);    // offset of central directory
    end.writeUInt16LE(0, 20);                  // comment length

    return Buffer.concat([localBuf, centralBuf, end]);
}

// Recursively reads every file under rootDir, returning { relativePath, content } entries
// with forward-slash relative paths. Used to bundle the on-disk default theme for download.
function readDirTree(rootDir, baseDir = '') {
    const out = [];
    const entries = fs.readdirSync(rootDir, { withFileTypes: true });
    for (const entry of entries) {
        if (entry.name === '.DS_Store' || entry.name === '__MACOSX') continue;
        const abs = path.join(rootDir, entry.name);
        const rel = baseDir ? `${baseDir}/${entry.name}` : entry.name;
        if (entry.isDirectory()) {
            out.push(...readDirTree(abs, rel));
        } else if (entry.isFile()) {
            out.push({ relativePath: rel, content: fs.readFileSync(abs) });
        }
    }
    return out;
}

const ZIP_END_RECORD = Buffer.from([0x50, 0x4b, 0x05, 0x06]);
const ZIP_END_RECORD_SIZE = 22;
const ZIP_MAX_COMMENT_SIZE = 0xFFFF;
const ZIP64_LOCATOR_SIGNATURE = 0x07064b50;
const ZIP64_LOCATOR_SIZE = 20;
const ZIP64_RECORD_SIGNATURE = 0x06064b50;
const ZIP64_RECORD_SIZE = 56;

/**
 * The entry count an archive declares, or null if it has no valid end record. Only the end records
 * are read, because the count is attacker-controlled: walking the central directory allocates per
 * declared entry, which a few hundred bytes can make exhaust the heap.
 */
const readDeclaredEntryCount = async (zipPath) => {
    const file = await fs.promises.open(zipPath);
    try {
        const { size } = await file.stat();
        const tail = Buffer.alloc(Math.min(size, ZIP_END_RECORD_SIZE + ZIP_MAX_COMMENT_SIZE));
        await file.read(tail, 0, tail.length, size - tail.length);
        const end = tail.lastIndexOf(ZIP_END_RECORD);
        if (end < 0 || end + ZIP_END_RECORD_SIZE > tail.length) {
            return null;
        }
        const count = tail.readUInt16LE(end + 10);
        if (count !== 0xFFFF) {
            return count;
        }
        const locator = end - ZIP64_LOCATOR_SIZE;
        if (locator < 0 || tail.readUInt32LE(locator) !== ZIP64_LOCATOR_SIGNATURE) {
            return null;
        }
        const record = Buffer.alloc(ZIP64_RECORD_SIZE);
        const { bytesRead } = await file.read(record, 0, record.length, tail.readBigUInt64LE(locator + 8));
        if (bytesRead < record.length || record.readUInt32LE(0) !== ZIP64_RECORD_SIGNATURE) {
            return null;
        }
        return Number(record.readBigUInt64LE(32));
    } finally {
        await file.close();
    }
};

const unzipDirectory = async (zipPath, extractPath, { allowEmpty = false } = {}) => {
    if (typeof zipPath !== 'string' || typeof extractPath !== 'string' || !zipPath || !extractPath) {
        throw new CustomError(400, 'Error unzipping directory', 'Invalid zip path or extract path.');
    }
    const listed = await readDeclaredEntryCount(zipPath).catch(() => null);
    const extractedFiles = [];
    // Archive-extraction limits (config-sourced, with safe defaults).
    const maxFileSize = config.uploads?.maxBytes || 10485760;      // per-entry byte ceiling
    const maxTotalSize = config.uploads?.maxTotalBytes || 52428800; // total extracted ceiling
    const maxDepth = config.uploads?.maxDepth || 10;                // nesting guard
    const maxEntries = config.uploads?.maxZipEntries || 500;        // entry-count guard
    let totalExtractedSize = 0; // Total extracted data size (measured from bytes actually read)
    let entryCount = 0;
    let entriesRead = 0;

    const writers = new Map(); // open write stream -> the entry feeding it
    const streams = [];
    const source = fs.createReadStream(zipPath);
    const parser = unzipper.Parse();
    let failure = null;
    let settleFailure;

    // Stops on the first rejection and settles only once no write is open, because the caller
    // removes the extraction folder as soon as this rejects.
    const fail = (err) => {
        if (failure) {
            return;
        }
        failure = err;
        source.unpipe(parser);
        source.destroy();
        parser.destroy();
        for (const [out, entry] of writers) {
            entry.unpipe(out);
            entry.destroy();
            out.destroy();
        }
        Promise.all(streams).then(() => settleFailure(err));
    };

    // Streams each entry to disk, capping on bytes actually read rather than the
    // declared header size. Fails the extraction on the first violation.
    const writeEntryWithLimit = (entry, destPath, perEntryLimit) => new Promise((resolveWrite) => {
        let bytesWritten = 0;
        const out = fs.createWriteStream(destPath);
        writers.set(out, entry);
        entry.on('data', chunk => {
            bytesWritten += chunk.length;
            if (bytesWritten > perEntryLimit || totalExtractedSize + bytesWritten > maxTotalSize) {
                fail(new CustomError(400, 'Error unzipping directory', 'Archive entry exceeded the allowed size.'));
            }
        });
        out.on('error', err => fail(new Error(`Unzip failed: ${err.message}`)));
        out.on('finish', () => {
            totalExtractedSize += bytesWritten;
        });
        out.on('close', () => {
            writers.delete(out);
            resolveWrite();
        });
        entry.pipe(out);
    });

    return new Promise((resolve, reject) => {
        settleFailure = reject;
        source.on('error', err => fail(new Error(`Unzip failed: ${err.message}`)));
        source.pipe(parser)
            .on('entry', entry => {
                if (failure) {
                    entry.autodrain();
                    return;
                }
                entriesRead += 1;
                try {
                    const entryPath = entry.path;
                    const entrySize = entry.size;
                    const entryDepth = entryPath.split(path.sep).length;

                    if (!entryPath.split(/[\\/]/).includes('__MACOSX')) {
                        // Reject absolute paths, null bytes, and traversal sequences in entry names.
                        if (path.isAbsolute(entryPath) || entryPath.includes('..') || entryPath.includes('\0')) {
                            entry.autodrain();
                            return fail(new CustomError(400, 'Error unzipping directory'
                                , 'File access outside working directory detected.'));
                        }

                        const filePath = path.resolve(extractPath, entryPath);
                        // Ensure the resolved path stays within the extraction root (trailing
                        // separator avoids matching a sibling dir with the same prefix).
                        const normalizedFilePath = path.normalize(filePath);
                        const rootWithSep = path.resolve(extractPath) + path.sep;
                        if (normalizedFilePath !== path.resolve(extractPath)
                            && !normalizedFilePath.startsWith(rootWithSep)) {
                            entry.autodrain();
                            return fail(new CustomError(400, 'Error unzipping directory'
                                , 'File access outside working directory detected.'));
                        }

                        // Cap the entry count.
                        entryCount += 1;
                        if (entryCount > maxEntries) {
                            entry.autodrain();
                            return fail(new CustomError(400, 'Error unzipping directory'
                                , 'Archive exceeded the maximum entry count.'));
                        }

                        // Early reject on declared depth/size; real-byte enforcement below is authoritative.
                        if ((entryDepth > maxDepth) || (entrySize > maxFileSize)
                            || (totalExtractedSize + entrySize > maxTotalSize)) {
                            entry.autodrain();
                            return fail(new CustomError(400, 'Error unzipping directory'
                                , 'Archive entry exceeded the allowed size.'));
                        }

                        if (entry.type === 'Directory') {
                            fs.mkdirSync(normalizedFilePath, { recursive: true });
                            entry.autodrain();
                        } else {
                            fs.mkdirSync(path.dirname(normalizedFilePath), { recursive: true });
                            extractedFiles.push(normalizedFilePath);
                            streams.push(writeEntryWithLimit(entry, normalizedFilePath, maxFileSize));
                        }
                    } else {
                        entry.autodrain();
                    }
                } catch (err) {
                    logger.error("Error processing entry", { error: err.message, stack: err.stack });
                    entry.autodrain();
                    fail(new Error('Error processing entry.'));
                }
            })
            .on('close', async () => {
                await Promise.all(streams); // Wait for all files to finish writing
                if (failure) {
                    return;
                }
                // An archive whose central directory lists entries the stream never read is damaged, not empty.
                if (listed !== entriesRead) {
                    return reject(new CustomError(400, 'Error unzipping directory', 'The archive is damaged.'));
                }
                extractedFiles.length > 0 || allowEmpty ? resolve(extractedFiles) : reject(new Error('No files were extracted'));
            })
            .on('error', err => fail(new Error(`Unzip failed: ${err.message}`)));
    });
}

const imageMapping = {
    [constants.FILE_EXTENSIONS.SVG]: constants.MIME_TYPES.SVG,
    [constants.FILE_EXTENSIONS.JPG]: constants.MIME_TYPES.JPEG,
    [constants.FILE_EXTENSIONS.JPEG]: constants.MIME_TYPES.JPEG,
    [constants.FILE_EXTENSIONS.PNG]: constants.MIME_TYPES.PNG,
    [constants.FILE_EXTENSIONS.GIF]: constants.MIME_TYPES.GIF,
    [constants.FILE_EXTENSIONS.ICO]: constants.MIME_TYPES.ICO,
};
const fileMapping = {
    [constants.FILE_EXTENSIONS.JSON]: constants.MIME_TYPES.JSON,
    [constants.FILE_EXTENSIONS.YAML]: constants.MIME_TYPES.YAML,
    [constants.FILE_EXTENSIONS.YML]: constants.MIME_TYPES.YAML,
    [constants.FILE_EXTENSIONS.XML]: constants.MIME_TYPES.XML
}

const textFiles = [
    constants.FILE_EXTENSIONS.HTML, constants.FILE_EXTENSIONS.HBS, constants.FILE_EXTENSIONS.MD,
    constants.FILE_EXTENSIONS.JSON, constants.FILE_EXTENSIONS.YAML, constants.FILE_EXTENSIONS.YML
]

const imageFiles = [
    constants.FILE_EXTENSIONS.SVG, constants.FILE_EXTENSIONS.JPG,
    constants.FILE_EXTENSIONS.JPEG, constants.FILE_EXTENSIONS.PNG,
    constants.FILE_EXTENSIONS.GIF, constants.FILE_EXTENSIONS.ICO
]

const isTextFile = (fileExtension) => {
    return textFiles.includes(fileExtension)
}

const isImageFile = (fileExtension) => {
    return imageFiles.includes(fileExtension)
}

const retrieveContentType = (fileName, fileType) => {

    if (fileType === constants.STYLE)
        return constants.MIME_TYPES.CSS;

    const extension = path.extname(fileName).toLowerCase();

    if (fileType === constants.IMAGE) {
        return imageMapping[extension] || constants.MIME_TYPES.CONYEMT_TYPE_OCT;
    }
    if (fileType === constants.TEXT) {
        return fileMapping[extension] || constants.MIME_TYPES.TEXT;
    }
    return constants.MIME_TYPES.TEXT;
};

const getAPIDocLinks = (documentMetadata) => {

    let files = [];
    documentMetadata.forEach((doc) => {
        doc.links.forEach((link) => {
            files.push({ fileName: constants.DOC_TYPES.DOCLINK_ID + link.displayName, content: link.url, type: doc.type });
        });
    });
    return files;
};

const validateIDP = () => {

    const validations = [

        body('authorizationURL')
            .notEmpty()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('authorizationURL must be a valid URL'),
        body('tokenURL')
            .notEmpty()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('tokenURL must be a valid URL'),
        body('clientId')
            .notEmpty()
            .escape(),
        body('userInfoURL')
            .optional()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('userInfoURL must be a valid URL'),
        body('callbackURL')
            .notEmpty()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('callbackURL must be a valid URL'),
        body('logoutURL')
            .notEmpty()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('logoutURL must be a valid URL'),
        body('logoutRedirectURI')
            .notEmpty()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('logoutRedirectURI must be a valid URL'),
        body('signUpURL')
            .optional()
            .isURL({
                protocols: ['http', 'https'], // Allow both http and https
                require_tld: false
            }).withMessage('signUpURL must be a valid URL'),
        body('name')
            .notEmpty()
            .escape(),
        body('*')
            .if(body('*').isString())
            .trim()
    ];
    return validations;
}

const validateOrganization = () => {

    const validations = [
        body('businessOwnerEmail')
            .optional({ checkFalsy: true })
            .isEmail(),
        body().customSanitizer((value) => {
            for (const key in value) {
                if (['orgHandle', 'orgConfiguration'].includes(key)) {
                    continue;
                } else if (typeof value[key] === 'string') {
                    value[key] = value[key].replace(/[<>"'&]/g, '').trim();
                }
            }
            return value;
        })
    ]
    return validations;
}

const validateRequestParameters = () => {

    const validations = [
        param('*')
            .trim()
            .escape(),
        query('*')
            .trim()
            .escape(),
    ]
    return validations;
}

// validateRequestParameters HTML-escapes every route parameter. A document is looked up by
// the name it was stored under, so its name is read back without that escaping.
const PARAM_ESCAPES = { '&amp;': '&', '&lt;': '<', '&gt;': '>', '&quot;': '"', '&#x27;': "'", '&#x2F;': '/', '&#x5C;': '\\', '&#96;': '`' };
const docNameParam = (req) => {
    const value = req.params?.docName;
    return typeof value === 'string' ? value.replace(/&(?:amp|lt|gt|quot|#x27|#x2F|#x5C|#96);/g, (m) => PARAM_ESCAPES[m]) : value;
};

const rejectExtraProperties = (allowedKeys, payload) => {

    const extraKeys = Object.keys(payload).filter(
        (key) => !allowedKeys.includes(key)
    );
    return extraKeys;
};

const IGNORED_THEME_ENTRIES = new Set(['.DS_Store', 'Thumbs.db', 'desktop.ini', '__MACOSX']);
const isIgnoredThemeEntry = (name) => IGNORED_THEME_ENTRIES.has(name) || name.startsWith('._');

async function readFilesInDirectory(directory, orgId, protocol, host, viewName, baseDir = '') {
    try {
        const files = await fs.promises.readdir(directory, { withFileTypes: true });
        let fileDetails = [];
        for (const file of files) {
            // Checked before the isDirectory() split so `__MACOSX/` is skipped whole rather
            // than walked into.
            if (isIgnoredThemeEntry(file.name)) {
                logger.debug('Skipping OS metadata entry in uploaded theme', {
                    fileName: file.name,
                    directory,
                    orgId,
                });
                continue;
            }

            const filePath = path.join(directory, file.name);
            const relativePath = path.join(baseDir, file.name);

            // Normalize and resolve filePath to ensure it stays within the intended directory
            const resolvedFilePath = path.resolve(filePath);
            const resolvedBaseDir = path.resolve(directory);

            // Ensure the file path is within the target directory
            if (!resolvedFilePath.startsWith(resolvedBaseDir + path.sep)) {
                throw new Error(`Invalid file path: ${filePath}`);
            }

            if (file.isDirectory()) {
                const subDirContents = await readFilesInDirectory(filePath, orgId, protocol, host, viewName, relativePath);
                fileDetails = fileDetails.concat(subDirContents);
            } else {
                let content = await fs.promises.readFile(filePath);
                let strContent = await fs.promises.readFile(filePath, constants.CHARSET_UTF8);
                let dir = baseDir.replace(/^[^/]+\/?/, '') || '/';
                const fileExtension = path.extname(file.name).toLowerCase();
                let fileType;
                if (file.name.endsWith(".css")) {
                    fileType = "style"
                    if (file.name === "main.css") {
                        strContent = rewriteViewStyleImports(strContent, orgId, viewName);
                    }
                    strContent = rewriteViewImages(strContent, orgId, viewName);
                    content = Buffer.from(strContent, constants.CHARSET_UTF8);
                } else if (file.name.endsWith(".hbs") && dir.endsWith("layout")) {
                    fileType = "layout"
                    if (file.name === "main.hbs") {
                        strContent = rewriteViewStyles(strContent, orgId, viewName);
                        content = Buffer.from(strContent, constants.CHARSET_UTF8);
                    }
                    validateScripts(strContent);
                    validateTemplateAttributes(strContent);
                    validateTemplateExpressions(strContent);
                } else if (file.name.endsWith(".hbs") && dir.endsWith("partials")) {
                    strContent = rewriteViewImages(strContent, orgId, viewName);
                    content = Buffer.from(strContent, constants.CHARSET_UTF8);
                    validateScripts(strContent);
                    validateTemplateAttributes(strContent);
                    validateTemplateExpressions(strContent);
                    fileType = "partial"
                } else if (file.name.endsWith(".md") && dir.endsWith("content")) {
                    fileType = "markDown";
                } else if (file.name.endsWith(".hbs")) {
                    validateScripts(strContent);
                    validateTemplateAttributes(strContent);
                    validateTemplateExpressions(strContent);
                    fileType = "template";
                } else if (isImageFile(fileExtension)) {
                    fileType = "image";
                } else {
                    // Not something a theme is built from. Skipped rather than rejecting the
                    // whole upload: one stray file is no reason to throw away sixty good
                    // ones, and a zip built on a desktop routinely picks strays up. Warned
                    // rather than ignored so a file the author *did* mean to ship — a .js
                    // they expected to be served, say — doesn't vanish without a trace.
                    logger.warn('Skipping unsupported file in uploaded theme', {
                        fileName: file.name,
                        fileExtension: fileExtension,
                        directory: directory,
                        orgId: orgId
                    });
                    continue;
                }

                fileDetails.push({
                    filePath: dir,
                    fileName: file.name,
                    fileContent: content,
                    fileType: fileType
                });
            }
        }
        return fileDetails;
    } catch (error) {
        logger.error("Error occurred while reading files in directory", {
            directory: directory,
            orgId: orgId,
            viewName: viewName,
            error: error.message,
            description: error.description,
            stack: error.stack
        });
        throw new CustomError(error.statusCode || 500, error.message || 'Internal Server Error', error.description || 'Error reading files in directory');
    }
}


// A theme exported from src/defaultContent (exportTheme's fallback when a view has no
// custom theme) writes its own script tags as `{{basePath}}/technical-scripts/…`, while a
// theme authored before the mount prefix existed writes the bare `/technical-scripts/…`.
// Both spellings name the same vetted, server-shipped script, so each entry below is
// registered in both forms — derived here rather than listed twice by hand, so the two
// can never drift apart the way the templates and this allowlist already did once.
function withBasePathVariants(tags) {
    const expanded = new Set();
    for (const tag of tags) {
        expanded.add(tag);
        if (tag.includes('/technical-scripts/')) {
            expanded.add(tag.replace(/\/technical-scripts\//g, '{{basePath}}/technical-scripts/'));
        }
    }
    return expanded;
}

// Inline scripts are compared after collapsing whitespace runs, so a theme author who
// re-indents a shipped bootstrap block still passes. Only layout/formatting is
// normalised — the code and comments themselves must still match exactly.
const normalizeInlineScript = (script) => String(script).replace(/\s+/g, ' ').trim();

function validateScripts(strContent) {
    try {
        const allowedScripts = withBasePathVariants([
            "<script src='https://cdn.jsdelivr.net/npm/bootstrap@5.3.3/dist/js/bootstrap.bundle.min.js'></script>",
            '<script src="https://cdn.jsdelivr.net/npm/bootstrap@5.3.3/dist/js/bootstrap.bundle.min.js"></script>',
            "<script src='/technical-scripts/search.js' defer></script>",
            "<script src='/technical-scripts/filter.js' defer></script>",
            "<script src='/technical-scripts/common.js' defer></script>",
            "<script src='/technical-scripts/subscription.js' defer></script>",
            "<script src='/technical-scripts/subscription-modal.js' defer></script>",
            '<script src="/technical-scripts/oauth2-key-generation.js" defer></script>',
            "<script src='/technical-scripts/delete-confirmation-modal.js' defer></script>",
            "<script src='/technical-scripts/api-workflow-detail.js' defer></script>",
            "<script src='/technical-scripts/api-agent-prompt.js' defer></script>",
            '<script src="/technical-scripts/home-discover.js" defer></script>',
            "<script src='/technical-scripts/home-particles.js' defer></script>",
            "<script src='/technical-scripts/listing-cards.js' defer></script>",
            // Paired with listing-cards.js in both api-listing.hbs and mcp-listing.hbs.
            "<script src='/technical-scripts/paginate.js' defer></script>",
            "<script src='/technical-scripts/mcp-landing.js' defer></script>",
            "<script src='/technical-scripts/api-subscription-plans.js' defer></script>",
            "<script src='/technical-scripts/mcp-subscription-plans.js' defer></script>",
            "<script src='/technical-scripts/agent-landing.js' defer></script>",
            "<script src='/technical-scripts/dev-reload.js' defer></script>",
            '<script src="https://cdn.jsdelivr.net/npm/@jentic/arazzo-ui@1.0.0-alpha.30/dist/arazzo-ui.js" integrity="sha256-OYzURPQLK+lup5rGo+IQmVbjWOjVgjURBWDDtMHIOaw=" crossorigin="anonymous"></script>',
            '<script src="https://cdn.jsdelivr.net/npm/js-yaml@4.1.0/dist/js-yaml.min.js" integrity="sha256-Rdw90D3AegZwWiwpibjH9wkBPwS9U4bjJ51ORH8H69c=" crossorigin="anonymous"></script>',
            '<script src="https://cdn.jsdelivr.net/npm/marked@13.0.3/marked.min.js" integrity="sha256-Wt6n2O5BpwD8zBS7nVAxBPBHDMF6hK0+Fn0/UlHq4No=" crossorigin="anonymous"></script>',
            '<script src="https://cdnjs.cloudflare.com/ajax/libs/dompurify/3.2.7/purify.min.js" integrity="sha512-78KH17QLT5e55GJqP76vutp1D2iAoy06WcYBXB6iBCsmO6wWzx0Qdg8EDpm8mKXv68BcvHOyeeP4wxAL0twJGQ==" crossorigin="anonymous"></script>',
            "<script src=\"https://cdn.jsdelivr.net/npm/particles.js@2.0.0/particles.min.js\" integrity=\"sha384-oHYQNeDBTZNj6KnIfJMAzcEn2OTbeMKKXFeEwU6T+pH0oS1yTIzEBaW6BXmCtvs2\" crossorigin=\"anonymous\"></script>",
            "<script src=\"https://cdnjs.cloudflare.com/ajax/libs/highlight.js/11.9.0/highlight.min.js\" integrity=\"sha384-F/bZzf7p3Joyp5psL90p/p89AZJsndkSoGwRpXcZhleCWhd8SnRuoYo4d0yirjJp\" crossorigin=\"anonymous\"></script>",
        ]);
        const allowedInlineScripts = new Set([
            // Token-map JSON data island (api-landing/partials/api-subscription-plans.hbs)
            "<script id=\"token-map-data\" type=\"application/json\">{{{jsonSafeSubscriptions ../subscriptions}}}</script>",
            // Token-meta bootstrap (api-landing/partials/api-subscription-plans.hbs)
            "<script>\n                    (function() {\n                        var data = JSON.parse(document.getElementById('token-map-data').textContent || '[]');\n                        window.__tokenMeta = window.__tokenMeta || {};\n                        data.forEach(function(sub) {\n                            // store only non-sensitive metadata and masked token\n                            window.__tokenMeta[sub.subscriptionId] = {\n                                maskedToken: sub.maskedToken,\n                                customerName: sub.customerName,\n                                subscriptionPlanName: sub.subscriptionPlanName,\n                                status: sub.status\n                            };\n                        });\n                        // expose orgId for on-demand fetches\n                        window.__subscriptionOrgId = \"{{@root.orgId}}\";\n                    })();\n                </script>",
            // Existing-subs JSON data island (api-landing/partials/api-subscription-plans.hbs)
            "<script id=\"existing-subs-data\" type=\"application/json\">{{{json subscriptions}}}</script>",
            // API workflows JSON data island (pages/api-workflows/page.hbs)
            "<script type=\"application/json\" id=\"apiWorkflowsDataContainer\">{{{json apiWorkflows}}}</script>",
            // AI agent data island (pages/api-landing/page.hbs)
            "<script type=\"application/json\" id=\"apiAgentData\">{\"baseUrl\":\"{{baseUrl}}\",\"id\":\"{{apiMetadata.id}}\"}</script>",
            // AI agent data island, MCP variant (pages/mcp-landing/page.hbs) — same island
            // plus the resourcePath that points the prompt at /mcp/{handle}.md.
            "<script type=\"application/json\" id=\"apiAgentData\">{\"baseUrl\":\"{{baseUrl}}\",\"id\":\"{{apiMetadata.id}}\",\"resourcePath\":\"mcp\"}</script>",
            // AI agent data island, agent variant (pages/agent-landing/page.hbs).
            "<script type=\"application/json\" id=\"apiAgentData\">{\"baseUrl\":\"{{baseUrl}}\",\"id\":\"{{apiMetadata.id}}\",\"resourcePath\":\"agent\"}</script>",
            // Home discover data island (pages/home/page.hbs)
            "<script type=\"application/json\" id=\"homeDiscoverData\">{\"baseUrl\":\"{{baseUrl}}\"}</script>",
            // Existing-subs bootstrap (api-landing/partials/api-subscription-plans.hbs)
            "<script>\n                (function() {\n                    window.__subscriptionOrgId = window.__subscriptionOrgId || \"{{@root.orgId}}\";\n                    var raw = document.getElementById('existing-subs-data').textContent || '[]';\n                    try {\n                        var parsed = JSON.parse(raw);\n                        window.existingSubscriptions = parsed.map(function(sub) {\n                            return { subscriptionId: sub.subscriptionId, subscriptionPlanName: sub.subscriptionPlanName, status: sub.status };\n                        });\n                    } catch (e) {\n                        window.existingSubscriptions = [];\n                    }\n                })();\n            </script>",
            // tokenMap + orgId bootstrap (api-subscriptions/partials/api-subscription-list.hbs
            // and subscriptions/partials/subscription-list.hbs)
            "<script>\n                window.__tokenMap = window.__tokenMap || {};\n                window.__subscriptionOrgId = \"{{@root.orgId}}\";\n            </script>",
            // API config bootstrap (layout/main.hbs)
            "<script>\n      // API Portal API base segment + version, sourced from server constants.\n      // Browser scripts build invocation URLs via window.apiPortalApi (common.js).\n      window.__API_PORTAL_API__ = { basePath: \"{{apiPortalApiConfig.basePath}}\", base: \"{{apiPortalApiConfig.base}}\", version: \"{{apiPortalApiConfig.version}}\" };\n    </script>",
            // Same bootstrap as shipped BEFORE the portal gained its mount prefix (no
            // basePath field). Kept so a theme exported from an earlier release still
            // applies — window.apiPortalApi falls back to a default basePath (scripts/common.js).
            "<script>\n      // Portal API base segment + version, sourced from server constants.\n      // Browser scripts build invocation URLs via window.apiPortalApi (common.js).\n      window.__API_PORTAL_API__ = { base: \"{{apiPortalApiConfig.base}}\", version: \"{{apiPortalApiConfig.version}}\" };\n    </script>",
            // Sidebar pinned-state bootstrap (layout/main.hbs) — applied before first paint
            // so a pinned sidebar doesn't visibly collapse then re-expand.
            "<script>\n      try {\n        if (localStorage.getItem('sidebar-expanded') === '1') {\n          document.documentElement.classList.add('sidebar-pinned');\n        }\n      } catch (e) { /* storage unavailable (private mode) — fall back to collapsed */ }\n    </script>",
            // Existing-subs JSON data island (mcp-landing/partials/mcp-subscription-plans.hbs)
            "<script id=\"mcp-existing-subs-data\" type=\"application/json\">{{{json subscriptions}}}</script>",
        ].map(normalizeInlineScript));

        const scriptRegex = /<script(?:\s+[^>]*)?>[\s\S]*?<\/script>/gi;
        let match;

        while ((match = scriptRegex.exec(strContent)) !== null) {
            const script = match[0].trim();
            const openingTag = script.match(/^<script(?:\s+[^>]*)?>/i)?.[0] || '';
            const hasSrc = /\bsrc\s*=/i.test(openingTag);

            if (!hasSrc) {
                const isEmpty = /^<script[^>]*>\s*<\/script>$/i.test(script);
                if (isEmpty || allowedInlineScripts.has(normalizeInlineScript(script))) {
                    continue;
                }
                logger.error("Script validation failed: inline scripts are not allowed", { script });
                throw new CustomError(400, constants.ERROR_CODE[400], `Inline scripts are not allowed in uploaded themes: ${script}`);
            }
            if (!allowedScripts.has(script)) {
                logger.error("Script validation failed: disallowed script tag found", { script });
                throw new CustomError(400, constants.ERROR_CODE[400], `Additional scripts not allowed: ${script}`);
            }
        }
    } catch (error) {
        if (!(error instanceof CustomError)) {
            logger.error("Error occurred while validating scripts", {
                error: error.message,
                description: error.description,
                stack: error.stack,
            });
        }
        throw error;
    }
}

// Helper names that let an uploaded theme serialise/exfiltrate context (e.g. {{{json @root}}},
// {{getValue profile "csrfToken"}}). These are never used by the packaged default theme outside
// <script> data islands (which are stripped before parsing here), so rejecting them causes no
// false positives. NOTE: `lookup` is deliberately excluded — the default theme uses it benignly
// as {{#with (lookup limits 0)}}; its dangerous form ({{lookup this "csrfToken"}}) is instead
// caught by the whole-context-argument rule below.
const DISALLOWED_TEMPLATE_HELPERS = new Set(['json', 'scriptjson', 'getvalue', 'jsonsafesubscriptions']);
// Helpers that serialise or dynamically index whatever they're handed. Passing the WHOLE render
// context to one of these dumps everything (incl. csrfToken) or bypasses the path denylist —
// e.g. {{{jsonBeautify this}}}, {{lookup this "csrfToken"}}. The default theme only ever passes
// a narrowed value (this.inputSchema, lookup limits 0), so scoping the whole-context check to
// these helpers avoids flagging benign loop-item calls like {{stripMdExtension this}}.
const CONTEXT_SENSITIVE_HELPERS = new Set(['json', 'scriptjson', 'jsonbeautify', 'jsonattr', 'jsonsafesubscriptions', 'getvalue', 'lookup']);
// Context keys a theme must never echo. csrfToken is only ever injected into forms server-side;
// a template that references it is attempting to steal it. (profile / @root are intentionally
// NOT here — the default theme legitimately renders {{profile.firstName}}, {{@root.baseUrl}}, etc.)
const DISALLOWED_TEMPLATE_PATHS = new Set(['csrftoken']);

/**
 * Reject SSTI/data-exfiltration constructs in uploaded theme .hbs before it is stored and later
 * fed to Handlebars.compile() (renderGivenTemplate / renderLlmsTxt / renderMarkdownTemplateFromAPI).
 * validateScripts() only inspects <script> tags; this closes the Handlebars-expression gap.
 *
 * Complements, not replaces, validateScripts — run both. Uses the Handlebars AST (robust vs regex).
 * The denylist is deliberately tight (verified against the default theme) to avoid breaking
 * legitimate customisation; it is not exhaustive, so keep the render context minimal as well.
 */
function validateTemplateExpressions(strContent) {
    try {
        // validateScripts has already rejected any <script> not on its allowlist, so every
        // remaining script block is vetted. Strip them all so the legitimate {{{json ...}}} /
        // {{{jsonSafeSubscriptions ...}}} data islands inside them aren't re-flagged here.
        const withoutScripts = String(strContent).replace(/<script\b[^>]*>[\s\S]*?<\/script>/gi, '');

        let ast;
        try {
            ast = Handlebars.parse(withoutScripts);
        } catch (parseError) {
            throw new CustomError(400, constants.ERROR_CODE[400],
                `Invalid template syntax in uploaded theme: ${parseError.message}`);
        }

        const reject = (detail) => {
            logger.error('Template expression validation failed', { detail });
            throw new CustomError(400, constants.ERROR_CODE[400],
                `Disallowed template expression in uploaded theme: ${detail}`);
        };

        const helperHead = (node) => {
            const p = node && node.path;
            if (p && p.type === 'PathExpression' && Array.isArray(p.parts) && p.parts.length) {
                return String(p.parts[0]).toLowerCase();
            }
            return '';
        };

        // A PathExpression that refers to the ENTIRE render context: bare @root, or bare
        // this/`.` at depth 0. Passing this to a serialising/dynamic helper dumps everything
        // (incl. csrfToken), e.g. {{{jsonBeautify this}}} or {{lookup this "csrfToken"}}.
        // Legitimate use always narrows first (@root.baseUrl, this.inputSchema, lookup limits 0).
        const isWholeContextRef = (n) => n && n.type === 'PathExpression' && Array.isArray(n.parts)
            && ((n.data === true && n.parts.length === 1 && String(n.parts[0]).toLowerCase() === 'root')
                || (!n.data && n.depth === 0 && n.parts.length === 0));
        // The same, at any depth: this, `.`, `..`, `../..` or @root, with nothing after it.
        const isBareContextRef = (n) => isWholeContextRef(n)
            || (n && n.type === 'PathExpression' && !n.data && Array.isArray(n.parts) && n.parts.length === 0);

        class ExpressionGuard extends Handlebars.Visitor {
            // Covers {{helper ...}}, {{#helper ...}} and (helper ...) subexpressions.
            checkCallable(node) {
                const head = helperHead(node);
                if (head && DISALLOWED_TEMPLATE_HELPERS.has(head)) {
                    reject(`helper "${head}" is not allowed`);
                }
                if (head && CONTEXT_SENSITIVE_HELPERS.has(head)
                    && Array.isArray(node.params) && node.params.some(isWholeContextRef)) {
                    reject(`passing the whole context to helper "${head}" is not allowed`);
                }
            }
            MustacheStatement(node) { this.checkCallable(node); super.MustacheStatement(node); }
            BlockStatement(node) {
                this.checkCallable(node);
                // {{#each this}}, {{#each ..}} or {{#each @root}} walks every key of a render
                // context and prints it. The default theme only loops over named lists.
                if (helperHead(node) === 'each' && Array.isArray(node.params)
                    && node.params.some(isBareContextRef)) {
                    reject('looping over the whole context is not allowed');
                }
                super.BlockStatement(node);
            }
            SubExpression(node) { this.checkCallable(node); super.SubExpression(node); }
            // Runs for every path — output, helper argument, hash value or block param.
            PathExpression(node) {
                const head = (Array.isArray(node.parts) && node.parts.length)
                    ? String(node.parts[0]).toLowerCase() : '';
                if (head && DISALLOWED_TEMPLATE_PATHS.has(head)) {
                    reject(`reference to "${head}" is not allowed`);
                }
            }
        }
        new ExpressionGuard().accept(ast);
    } catch (error) {
        if (!(error instanceof CustomError)) {
            logger.error('Error occurred while validating template expressions', {
                error: error.message,
                stack: error.stack,
            });
        }
        throw error;
    }
}

/**
 * URL of an API's or MCP server's image. MCP servers are read from /mcp-servers, as /apis does
 * not resolve them. orgId lets the (public) image read resolve the organisation for visitors
 * with no session — mirrors getOrgAsset.
 */
function apiImageUrl(orgId, api, fileName) {
    const base = api.type === constants.API_TYPE.MCP ? '/mcp-servers/'
        : api.type === constants.API_TYPE.AGENT ? '/agents/'
            : constants.ROUTE.API_FILE_PATH;
    return `${constants.API_PORTAL_API.orgPath(orgId)}${base}${encodeURIComponent(api.id)}${constants.API_TEMPLATE_FILE_NAME}${encodeURIComponent(fileName)}${constants.ORG_ID_PARAM}${orgId}`;
}

function appendAPIImageURL(subList, req, orgId) {

    subList.forEach(element => {
        const images = element.apiImageMetadata;
        for (const key in images) {
            element.apiImageMetadata[key] = apiImageUrl(orgId, element, images[key]);
        }
    });
}

/**
 * The plans an API offers, with their details, for its pages. A deprecated plan is left out, unless
 * it is one of `subscribedPlanIds`: the user's subscription to it is shown through its card, marked
 * `deprecated` so it isn't offered. A paid plan is left out unless the API can sell it now (see
 * services/billing/billingVisibility.js) or the user is subscribed to it.
 *
 * @param {string} orgId
 * @param {Array<{id: string}>} subscriptionPlans  the API's plans, by handle
 * @param {string} [apiUuid]  the API; without it no paid plan is offered
 * @param {string[]} [subscribedPlanIds]  the plans, by handle, the user is subscribed to on the API
 */
async function appendSubscriptionPlanDetails(orgId, subscriptionPlans, apiUuid, subscribedPlanIds = []) {
    const enrichedPlans = [];
    if (subscriptionPlans) {
        let sellable;
        for (const plan of subscriptionPlans) {
            const planRow = await subscriptionPlanDao.getByName(orgId, plan.id);
            if (!planRow) {
                logger.warn('Subscription plan not found, skipping', {
                    orgId,
                    id: plan.id
                });
                continue;
            }
            const subscribed = subscribedPlanIds.includes(plan.id);
            // A deprecated plan keeps its subscriptions but is not offered for new ones.
            const deprecated = subscriptionPlanDao.isDeprecated(planRow);
            if (deprecated && !subscribed) continue;
            const subscriptionPlan = new subscriptionPlanDTO(planRow);
            if (subscriptionPlan.paid && !subscribed) {
                // Loaded once, and only when the API offers a paid plan.
                sellable = sellable || await billingVisibility.sellablePlanUuids(orgId, apiUuid);
                if (!sellable.has(planRow.uuid)) continue;
            }
            enrichedPlans.push({
                id: subscriptionPlan.id,
                displayName: subscriptionPlan.displayName,
                description: subscriptionPlan.description,
                limits: planConditions.displayLimits(subscriptionPlan.conditions),
                limitLines: planConditions.limitLines(subscriptionPlan.conditions),
                conditions: subscriptionPlan.conditions,
                paid: subscriptionPlan.paid,
                pricing: subscriptionPlan.pricing,
                deprecated,
            });
        }
    }
    // A plan the user is subscribed to that the API no longer offers: the subscription stays on it, so its
    // card is shown to them (withdrawn), but it can't be picked again.
    const listed = new Set((subscriptionPlans || []).map((plan) => plan && plan.id));
    for (const planId of new Set(subscribedPlanIds)) {
        if (!planId || listed.has(planId)) continue;
        const planRow = await subscriptionPlanDao.getByName(orgId, planId);
        if (!planRow) continue;
        const subscriptionPlan = new subscriptionPlanDTO(planRow);
        enrichedPlans.push({
            id: subscriptionPlan.id,
            displayName: subscriptionPlan.displayName,
            description: subscriptionPlan.description,
            limits: planConditions.displayLimits(subscriptionPlan.conditions),
            limitLines: planConditions.limitLines(subscriptionPlan.conditions),
            conditions: subscriptionPlan.conditions,
            paid: subscriptionPlan.paid,
            pricing: subscriptionPlan.pricing,
            deprecated: subscriptionPlanDao.isDeprecated(planRow),
            withdrawn: true,
        });
    }
    return enrichedPlans;
}

async function listFiles(path) {

    let files = [];
    fs.promises.readdir(path, (err, files) => {
        if (err) {
            logger.error('Error reading directory', {
                path: path,
                error: err.message
            });
            return;
        }
        logger.debug('Files in directory', {
            path: path,
            fileCount: files.length,
        });
    });
    return files;
}

function normalizeStringArray(value) {
    if (!Array.isArray(value)) {
        return [];
    }
    return value
        .filter(item => item !== undefined && item !== null && String(item).trim() !== '')
        .map(item => String(item).trim());
}

function resolveApiType(apiType) {
    if (!apiType || typeof apiType !== 'string') {
        return constants.API_TYPE.REST;
    }

    // Accept the stored value as-is (e.g. "RestApi", sent by portal's own UI),
    // otherwise fall back to the short authoring keyword (e.g. "REST" in an uploaded api.yaml).
    if (Object.values(constants.API_TYPE).includes(apiType)) {
        return apiType;
    }

    const keyword = apiType.replace(/\s+/g, '').toUpperCase();
    if (!Object.prototype.hasOwnProperty.call(constants.API_TYPE, keyword)) {
        throw new ValidationError(
            "Invalid api type. Supported values: REST, WS, GRAPHQL, SOAP, WEBSUB, MCP, AGENT"
        );
    }
    return constants.API_TYPE[keyword];
}

/** The path segment of an artifact's page in a view: "mcp" for an MCP server, "agent" for an agent, "api" for any API. */
function artifactPageSection(apiType) {
    if (apiType === constants.API_TYPE.MCP) {
        return 'mcp';
    }
    return apiType === constants.API_TYPE.AGENT ? 'agent' : 'api';
}

function filterAllowedAPIs(searchResults, allowedAPIs) {
    searchResults = searchResults.filter(api => {
        // MCP servers published via the registry have no referenceId
        if (api?.type === constants.API_TYPE.MCP && !api.refId) {
            return true;
        }
        return allowedAPIs.some(allowedAPI => api.refId === allowedAPI.id);
    });
    return searchResults;
}

/**
 * Resolves the API/MCP handle from a view-scoped page URL
 * (`/{orgName}/views/{viewName}/api|mcp/{apiHandle}`) to its uuid, requiring that the
 * artifact is actually visible in that view.
 *
 * Detail pages used to resolve on `handle + org_uuid` alone (apiDao.getId), so any
 * published artifact in the organization rendered under ANY view's URL — the view
 * segment was decoration, used only for theming and the base URL. Membership for
 * APIs/MCP servers is a labels join rather than a column (`api_metadata` has no
 * view_uuid, unlike `api_workflows` — which is why the workflow pages were already
 * correct), so it has to be asked for explicitly: apiDao.getIdInView applies exactly
 * the predicates the listing applies.
 *
 * Returns the uuid, or throws a 404 — the same answer a handle that doesn't exist at
 * all gets, so the response can't be used to discover artifacts in other views.
 */
const resolveApiIdInView = async (orgId, apiHandle, viewName) => {
    const apiDao = require('../dao/apiDao');
    // Agents are never resolved as an API or MCP server.
    const apiId = await apiDao.getIdInView(orgId, apiHandle, viewName, { excludeType: constants.API_TYPE.AGENT });
    if (!apiId) {
        const err = new Error('API not found in this view');
        err.status = 404;
        throw err;
    }
    return apiId;
};

/**
 * Route guard for a content type the portal can be configured not to serve.
 *
 * The capability is named explicitly by the caller rather than inferred from the
 * URL: the previous implementation substring-matched a path segment, so
 * `api-workflows` matched the `api` test and was silently gated behind the APIs
 * feature. Naming it at the mount point keeps each route's requirement obvious
 * and independent, and adding a content type needs no change here.
 *
 * A disabled type is a 404, not a 403 — the portal doesn't serve it at all, so
 * its absence shouldn't hint that it exists elsewhere.
 */
const requireArtifactType = (type) => (req, res, next) => {
    if (type && artifactTypeEnabled(type)) {
        return next();
    }
    const err = new Error('Page not found');
    err.status = 404;
    next(err);
};

/**
 * Admin REST counterpart of requireArtifactType: answers 404 for a resource family
 * whose artifact type is not in [api_portal.artifacts] enabled_types.
 */
const requireArtifactTypeForApi = (type) => (req, res, next) => {
    if (type && artifactTypeEnabled(type)) {
        return next();
    }
    return res.status(404).json({
        status: 'error',
        code: 'RESOURCE_NOT_FOUND',
        message: 'Resource Not Found',
        errors: [],
    });
};

// Artifact type carried in the path (`/{apiType}/{handle}/...`) rather than fixed
// by the route. The routes below reject anything outside this map before the guard
// runs, so an unmapped value can't reach here — but requireArtifactType treats a
// falsy type as "not served" anyway, keeping the guard fail-closed either way.
const API_TYPE_ARTIFACT = { api: 'apis', mcp: 'mcp-servers' };
const requireArtifactTypeFromPath = (req, res, next) =>
    requireArtifactType(API_TYPE_ARTIFACT[req.params.apiType])(req, res, next);

async function isAiDisabledForPortal(orgId, viewName) {
    const configAsset = await orgDao.getContent({
        orgId: orgId, fileType: constants.FILE_TYPE.LLMS_CONFIG, viewName, fileName: constants.FILE_NAME.LLMS_CONFIG
    });
    if (!configAsset) return false;
    try {
        const llmsConfig = JSON.parse(configAsset.file_content.toString('utf8'));
        return llmsConfig.aiEnabled === false;
    } catch (e) {
        return false;
    }
}

module.exports = {
    artifactTypeEnabled,
    loadMarkdown,
    rewriteViewImages,
    rewriteViewStyleImports,
    renderTemplate,
    renderTemplateWithView,
    rewriteViewStyles,
    loadLayoutFromAPI,
    loadTemplateFromAPI,
    renderTemplateFromAPI,
    renderMarkdownTemplateFromAPI,
    renderLlmsTxt,
    renderGivenTemplate,
    handleError,
    pageErrorStatus,
    resolveApiIdInView,
    sendError,
    retrieveContentType,
    getAPIDocLinks,
    isTextFile,
    validateIDP,
    validateOrganization,
    getErrors,
    validateRequestParameters,
    docNameParam,
    rejectExtraProperties,
    readFilesInDirectory,
    validateTemplateExpressions,
    appendAPIImageURL,
    apiImageUrl,
    appendSubscriptionPlanDetails,
    listFiles,
    unzipDirectory,
    createZipBuffer,
    readDirTree,
    filterAllowedAPIs,
    requireArtifactType,
    requireArtifactTypeForApi,
    artifactFlags,
    requireArtifactTypeFromPath,
    isAiDisabledForPortal,
    resolveAiEnabled,
    normalizeStringArray,
    resolveApiType,
    artifactPageSection,
    toPaginatedList,
    resolveActor,
    filePrefix,
}
