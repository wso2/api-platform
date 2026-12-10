/*
 * Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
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
const { config } = require('../../config/configLoader');
const eventDao = require('../../dao/eventDao');
const { matchSubscribers, UNREADABLE_SECRET } = require('./subscriberRegistry');
const { onPublished } = require('./eventPublisher');
const db = require('../../db/driver');
const logger = require('../../config/logger');
const orgContext = require('../../utils/orgContext');

// events table name — mirrors eventDao.js's EVENTS_TABLE. Kept as a raw
// db.execute() call here (rather than a new DAO export) because this is the
// only caller that needs a bare status flip outside of any of eventDao's
// existing higher-level operations.
const EVENTS_TABLE = 'events';

let running = false;

/** The organization to claim work for, or null for every organization (multi-organization mode). */
async function claimScope() {
    return orgContext.isMultiOrganizationEnabled() ? null : orgContext.getOrgUuid();
}
let intervalHandle = null;
// True while a batch is in progress. tick() fires from both the poll interval and
// every publish, so without this a burst of publishes (or a slow batch) would run
// overlapping batches that compete for the same rows.
let batchInProgress = false;
// The batch in progress, for stop() to wait on.
let currentBatch = null;

/**
 * Process one batch of this organization's PENDING (non-key) events: resolve
 * subscribers, create delivery rows, mark events as DISPATCHED.
 *
 * Claims are scoped to the organization this instance serves — the events table is
 * shared with every other instance pointed at this database, and each one dispatches
 * only its own. In multi-organization mode this instance serves every organization
 * under its portal_id, so it dispatches for all of them.
 */
async function runBatch() {
    const delivery = config.webhooks && config.webhooks.delivery;
    const batchSize = (delivery && delivery.batchSize) || 50;
    // Multi-organization mode delivers for every organization under this portal_id —
    // this deployment owns it (see orgContext.isMultiOrganizationEnabled) — so the
    // claim drops the organization filter there.
    const events = await eventDao.claimPending(batchSize, await claimScope());
    if (events.length === 0) return;

    for (const event of events) {
        try {
            const { subscribers, unreadable } = await matchSubscribers(event.org_uuid, event.type);
            if (subscribers.length === 0) {
                // Nothing to deliver: delivered to everyone, or failed when a subscriber's
                // secret couldn't be read.
                await db.withTransaction(async (tx) => {
                    await eventDao.recordUndeliverable(event.uuid, unreadable, UNREADABLE_SECRET, tx);
                    await tx.execute(`UPDATE ${EVENTS_TABLE} SET status = ? WHERE uuid = ? AND portal_id = ?`,
                        [unreadable.length > 0 ? 'FAILED' : 'ALL_DELIVERED', event.uuid, orgContext.getPortalId()]);
                });
                continue;
            }
            // One transaction, so a failure here leaves no rows behind for the retry to
            // collide with.
            await db.withTransaction(async (tx) => {
                await eventDao.recordUndeliverable(event.uuid, unreadable, UNREADABLE_SECRET, tx);
                await eventDao.createDeliveries(event.uuid, subscribers, null, tx);
            });
        } catch (err) {
            logger.error('Failed to create deliveries for event', {
                eventId: event.uuid, error: err.message
            });
            try {
                await db.execute(`UPDATE ${EVENTS_TABLE} SET status = ? WHERE uuid = ? AND portal_id = ?`,
                    ['PENDING', event.uuid, orgContext.getPortalId()]);
                logger.info('Restored event eligibility after delivery creation failure', {
                    eventId: event.uuid
                });
            } catch (restoreErr) {
                logger.error('Failed to restore event eligibility', {
                    eventId: event.uuid, error: restoreErr.message
                });
            }
        }
    }
}

function start() {
    if (running) return;
    running = true;

    const delivery = config.webhooks && config.webhooks.delivery;
    const pollMs = (delivery && delivery.pollIntervalMs) || 2000;

    async function runTick() {
        try {
            // runDetached() matters here specifically because of the onPublished(tick)
            // registration below: eventPublisher.js's bus.emit('event_published') fires
            // synchronously from inside the *publishing* caller's own db.withTransaction()
            // callback, and without this, runBatch()'s ambient db calls would inherit
            // that (possibly already-committed) transaction instead of the module-level
            // pool — see db.runDetached()'s doc comment in src/db/driver.js.
            await db.runDetached(runBatch);
        } catch (err) {
            logger.error('Batch error', { error: err.message || String(err) });
        } finally {
            batchInProgress = false;
        }
    }

    function tick() {
        // A publish can still call this after stop(): the listener stays registered.
        if (!running || batchInProgress) return;
        batchInProgress = true;
        currentBatch = runTick();
    }

    intervalHandle = setInterval(tick, pollMs);
    // Also run immediately on event_published signals (no-op if nothing pending).
    onPublished(tick);

    logger.info('Dispatcher started', { pollIntervalMs: pollMs });
}

/**
 * Stops polling. Resolves once the batch in progress, if any, has finished, so that
 * nothing is left querying the database when the caller goes on to close it.
 */
function stop() {
    running = false;
    if (intervalHandle) {
        clearInterval(intervalHandle);
        intervalHandle = null;
    }
    return currentBatch || Promise.resolve();
}

module.exports = { start, stop };
