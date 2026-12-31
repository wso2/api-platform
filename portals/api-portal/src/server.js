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

const http = require('http');
const https = require('https');
const fs = require('fs');
const path = require('path');
const logger = require('./config/logger');
const { config } = require('./config/configLoader');

// Read the TLS certificate and key before anything below loads the database
// driver (db/driver opens SQLite as soon as it is required, and the webhook
// modules require it too), so a missing certificate stops startup with a clear
// message before any database is opened or created.
const { readServerCertificateOrExit } = require('./config/serverCertificate');
const serverCertificate = readServerCertificateOrExit(config, logger);
const { buildTLSOptions } = require('./config/tlsOptions');
const { buildOutboundAgents } = require('./config/httpClientOptions');
const webhookDispatcher = require('./services/webhooks/dispatcher');
const webhookDeliveryWorker = require('./services/webhooks/deliveryWorker');
const db = require('./db/driver');
const sqliteColumns = require('./db/sqliteColumns');
const sessionStore = require('./db/sessionStoreConfig');
const { seedDefaultOrg } = require('./services/seederService');
const orgContext = require('./utils/orgContext');
const orgDao = require('./dao/organizationDao');
const subscriptionDao = require('./dao/subscriptionDao');
const constants = require('./utils/constants');
const app = require('./app');
const { createShutdown } = require('./shutdown');
const { version: PORTAL_VERSION } = require('../package.json');

const liveReload = process.env.NODE_ENV === 'development' ? require('./liveReload') : null;

const PORT = process.env.PORT || config.server.port;

// Multi-organization mode serves, and delivers webhooks for, every organization under
// this portal_id, so any other deployment started with the same portal_id would have
// its organizations served by this one too (portals under other portal_ids are
// unaffected). That can't be detected reliably from here — an auto-provisioned
// organization and another deployment's configured one look alike — so state the
// assumption and list what this instance will serve, for the operator to check.
// Informational only.
async function logMultiOrganizationMode() {
    if (!orgContext.isMultiOrganizationEnabled()) return;
    let orgs = [];
    try {
        orgs = await orgDao.list();
    } catch (err) {
        logger.warn('Multi-organization: could not list organizations', { error: err.message });
    }
    logger.info('Multi-organization mode: serving every organization under this portal_id. This deployment must own ' +
        'the portal_id — other instances may use it only as replicas with identical configuration ' +
        '(including security.encryption_key).', {
        portalId: orgContext.getPortalId(),
        configured: orgContext.getHandle(),
        organizations: orgs.map((o) => o.handle),
    });
    // Sign-ins naming a shared idp_ref_id are refused as ambiguous, so none of these
    // organizations can be used until the data is fixed. The identifier itself is left
    // out of the log (it is the IDP's organization id); the handles are enough to find it.
    for (const { handles } of orgContext.findSharedIdpRefIds(orgs)) {
        logger.error('Multi-organization: organizations share an idp_ref_id — sign-ins to them are refused as ambiguous ' +
            'until one is changed (see docs/administer/multi-organization.md)', { organizations: handles });
    }
}

function startBackgroundServices() {
    if (config.designMode?.enabled) return;
    try {
        webhookDispatcher.start();
        webhookDeliveryWorker.start();
        logger.info('Services: webhook dispatcher + delivery worker started ✓');
    } catch (error) {
        logger.warn('Could not start webhook workers', {
            error: error.message,
            stack: error.stack
        });
    }
}

// Prints a startup banner horizontally centered in an 80-column terminal, with
// blank-line padding above and below the title — matches ai-workspace/bff/main.go's
// printBanner(). Written directly to stdout (not through the structured logger) so
// timestamp/level prefixes don't break the centering.
function printBanner(visitUrl) {
    const termWidth = 80;
    const lines = [
        '='.repeat(40),
        '',
        '',
        'API Portal & MCP Hub Started',
        '',
        `Visit Portal: ${visitUrl}`,
        '',
        '',
        '='.repeat(40),
    ];
    console.log();
    for (const line of lines) {
        const pad = Math.max(0, Math.floor((termWidth - line.length) / 2));
        console.log(' '.repeat(pad) + line);
    }
    console.log();
}

function logStartupBanner() {
    // The whole portal is mounted under BASE_PATH, so every printed URL carries it.
    // Non-design mode: the bare org URL (${BASE_PATH}/{handle}) redirects server-side to
    // ${BASE_PATH}/{handle}/views/default (orgContentRoute.js). Design mode has no
    // organization segment and no such redirect, so point straight at the default view —
    // the bare prefix root 404s there (only /views/* is served).
    const basePath = constants.ROUTE.BASE_PATH;
    const landingPath = config.designMode?.enabled ? `${basePath}/views/default` : `${basePath}/${orgContext.getHandle()}`;
    const scheme = config.server.https.enabled && !config.designMode?.enabled ? 'https' : 'http';
    const visitUrl = `${scheme}://localhost:${PORT}${landingPath}`;
    printBanner(visitUrl);
}

// Strips full-line `--` comments, then splits on `;` into individual statements.
// Comments are stripped whole-line-first (not just filtered post-split) because a
// naive split(';') would otherwise fracture on a semicolon that appears inside
// comment prose (e.g. this file's own license header) and hand a comment fragment
// to db.execute() as if it were SQL.
function splitSchemaStatements(schemaSql) {
    const withoutComments = schemaSql
        .split('\n')
        .filter((line) => !line.trim().startsWith('--'))
        .join('\n');
    return withoutComments
        .split(';')
        .map((statement) => statement.trim())
        .filter((statement) => statement.length > 0);
}

// Applies database/schema.sqlite.sql at startup — SQLite has no separate migration
// step in this deployment model, so the schema is ensured in-process. Postgres/MSSQL
// schemas are applied out-of-band (ops/CI step), matching the previous behavior where
// sequelize.sync() only ever ran for the sqlite dialect.
async function ensureSchema() {
    if (config.designMode?.enabled || db.getDialect() !== 'sqlite') return;
    const schemaPath = path.join(__dirname, '../database/schema.sqlite.sql');
    const schemaSql = fs.readFileSync(schemaPath, 'utf8');
    for (const statement of splitSchemaStatements(schemaSql)) {
        await db.execute(statement);
    }
    // Columns this release adds to tables a database from an earlier release already has.
    const added = await sqliteColumns.ensureColumns(db);
    if (added.length > 0) logger.info('Database: SQLite columns added', { columns: added });
    logger.info('Database: SQLite schema ensured ✓');
}

function onListening() {
    // Names the running build in the logs, so an operator can tell which version a
    // portal runs without inspecting its image.
    logger.info('API Portal started', { version: PORTAL_VERSION, node: process.version, port: PORT });
    startBackgroundServices();
    logStartupBanner();
}

let server;

async function startServer() {
    logger.info('API Portal & MCP Hub starting...');

    // Constructs (and memoizes) the shared outbound http.Agent/https.Agent pair
    // up front, so an invalid config.httpClient.tls value fails startup here —
    // same fail-closed treatment as the inbound HTTPS setup below — instead of
    // surfacing on whatever request happens to trigger the first outbound call
    // (login, token refresh, webhook delivery). Every later buildOutboundAgents()
    // call from those call sites returns this same cached pair.
    try {
        buildOutboundAgents(config);
    } catch (err) {
        logger.error('Error setting up outbound HTTP client', {
            error: err.message,
            stack: err.stack,
            operation: 'outboundHttpClientSetup'
        });
        process.exit(1);
    }

    const useHttps = serverCertificate !== null;

    await ensureSchema();

    // Seed before binding the listener, not from the 'listening' callback. This
    // portal serves exactly one organization and cannot do anything without its row:
    // every scoped lookup would 500 and both background workers scope their claim
    // queries to it. Seeding here means a failure aborts startup (see the catch on
    // the startServer() call below) rather than leaving a process that answers
    // /health 200 while being unable to serve a single page.
    //
    // Design mode renders from disk and never touches the organization tables (nor
    // any database), so there is nothing to seed — skip it, matching ensureSchema()
    // above and the designMode branch in app.js.
    if (!config.designMode?.enabled) {
        await subscriptionDao.checkSubscriptionColumns();
        await seedDefaultOrg();
        await logMultiOrganizationMode();
        // Not while the modules load: that blocks the event loop, so on a slow machine the
        // first check would time out although the database answered. Waiting for its result
        // gives the first probe an answer.
        await app.healthChecker.start(config.health.cacheTtlMs);
    }

    // A signal can arrive while the steps above are waiting.
    if (gracefulShutdown.isShuttingDown()) return;

    if (!useHttps) {
        server = http.createServer(app).listen(PORT, '0.0.0.0', onListening);
    } else {
    try {
        // TLS version bounds + ECDH/group preference list, config-gated — see
        // js-post-quantum-cryptography.md. Throws (caught below) on an invalid
        // value, so a bad config fails startup rather than silently degrading.
        const tlsOptions = buildTLSOptions(config.server.https);

        server = https.createServer({
            ...serverCertificate,
            ...tlsOptions,
        }, app).listen(PORT, onListening);

    } catch (err) {
        logger.error('Error setting up HTTPS server', {
            error: err.message,
            stack: err.stack,
            operation: 'httpsServerSetup'
        });
        process.exit(1);
    }
    }
}

startServer().catch((err) => {
    logger.error('API Portal & MCP Hub failed to start', {
        error: err.message,
        stack: err.stack,
        operation: 'startServer',
    });
    process.exit(1);
});

// Handle Uncaught Exceptions
process.on('uncaughtException', (err) => {
    logger.error('Uncaught Exception - Application will exit', {
        error: err.message,
        stack: err.stack,
        type: 'uncaughtException'
    });
    process.exit(1);
});

// Handle Unhandled Rejections
process.on('unhandledRejection', (reason, promise) => {
    logger.error('Unhandled Promise Rejection - Application will exit', {
        reason: reason?.message || reason,
        promise: promise?.toString(),
        type: 'unhandledRejection'
    });
    process.exit(1);
});

// Graceful shutdown handlers: see shutdown.js for the sequence.
const gracefulShutdown = createShutdown({
    getServer: () => server,
    healthChecker: app.healthChecker,
    dispatcher: webhookDispatcher,
    deliveryWorker: webhookDeliveryWorker,
    sessionStore,
    db,
    logger,
});

process.on('SIGTERM', () => gracefulShutdown('SIGTERM'));
process.on('SIGINT', () => gracefulShutdown('SIGINT'));
// nodemon sends SIGUSR2 to restart; process.once so the next spawned process can re-register
process.once('SIGUSR2', () => {
    if (liveReload) liveReload.notify();
    gracefulShutdown('SIGUSR2');
});
