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
 * KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */
'use strict';

// How long the whole shutdown may take before the process exits anyway.
const FORCE_EXIT_AFTER_MS = 3000;

// What is logged about a failed step: the error's code or name only, as its message
// can carry driver detail such as a host or a user.
const errorCode = (err) => err?.code || err?.name || 'unknown';

/**
 * Builds the handler for SIGTERM, SIGINT and SIGUSR2. In order, it:
 *   1. stops accepting connections and closes the open ones (server.close),
 *   2. stops everything that queries the database in the background — the health
 *      refresher, the webhook dispatcher and the delivery worker — and waits for the
 *      work each has in progress, together, so one slow stop does not delay the others,
 *   3. stops the session store's prune timer,
 *   4. closes the database pool, and waits for it,
 *   5. exits 0.
 * Whatever happens, the process exits after FORCE_EXIT_AFTER_MS, with 1. A second
 * signal while a shutdown is running is logged and otherwise ignored.
 *
 * `getServer` returns the HTTP(S) server, or nothing when the process is stopped
 * before it listens. Startup asks the handler's isShuttingDown() before it listens, as a
 * server created after step 1 would not be closed. Any of the background services may be
 * missing (design mode has none of them); the steps for those are skipped.
 */
function createShutdown({
    getServer = () => null,
    healthChecker,
    dispatcher,
    deliveryWorker,
    sessionStore,
    db,
    logger,
    exit = (code) => process.exit(code),
    forceExitAfterMs = FORCE_EXIT_AFTER_MS,
}) {
    let shuttingDown = false;

    function closeServer() {
        const server = getServer();
        if (!server) return Promise.resolve();
        return new Promise((resolve) => {
            // Close keep-alive connections immediately so server.close() doesn't hang.
            server.closeAllConnections();
            server.close(() => resolve());
        });
    }

    async function run() {
        await closeServer();
        const stops = [
            ['health checker', healthChecker],
            ['webhook dispatcher', dispatcher],
            ['webhook delivery worker', deliveryWorker],
        ].filter(([, service]) => service).map(([name, service]) =>
            Promise.resolve()
                .then(() => service.stop())
                .catch((err) => logger.warn('Could not stop service cleanly', { service: name, error: errorCode(err) })));
        await Promise.all(stops);
        if (typeof sessionStore?.close === 'function') sessionStore.close();
        if (db) await db.close();
    }

    function shutdown(signal) {
        if (shuttingDown) {
            logger.info('Shutdown already in progress', { signal });
            return Promise.resolve();
        }
        shuttingDown = true;
        logger.info('Graceful shutdown initiated...', {
            signal,
            message: `Received ${signal}. Gracefully shutting down...`,
        });

        // Force-exit if graceful close hangs (e.g. long-polling connections, or a
        // database that no longer answers).
        const forceExit = setTimeout(() => {
            logger.warn('Graceful shutdown timed out — forcing exit');
            exit(1);
        }, forceExitAfterMs);
        forceExit.unref();

        return run().then(() => {
            clearTimeout(forceExit);
            logger.info('Application shutdown complete');
            exit(0);
        }, (err) => {
            clearTimeout(forceExit);
            logger.error('Graceful shutdown failed', { error: errorCode(err) });
            exit(1);
        });
    }
    /** Whether a shutdown has begun. */
    shutdown.isShuttingDown = () => shuttingDown;
    return shutdown;
}

module.exports = { createShutdown, FORCE_EXIT_AFTER_MS };
