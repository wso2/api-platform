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

const https = require('https');
const http = require('http');
const { URL } = require('url');
const { config } = require('../../config/configLoader');
const db = require('../../db/driver');
const { parseJsonColumn } = require('../../db/rows');
const eventDao = require('../../dao/eventDao');
const { getSubscriber } = require('./subscriberRegistry');
const { sign } = require('./signer');
const { secretHash, encryptField, SEALED_WITH_KEY } = require('./envelopeCrypto');
const { openAtRest, SEALED_AT_REST_KEY } = require('./fieldAtRest');
const logger = require('../../config/logger');
const orgContext = require('../../utils/orgContext');
const { buildOutboundAgents } = require('../../config/httpClientOptions');
const {
    createGuardedLookup,
    assertUserUrl,
    getAccessControl,
    effectiveAllowPrivate,
} = require('../../utils/destinationGuard');

let running = false;
// Keyed by whether TLS verification is skipped.
const deliveryAgents = new Map();

/*
 * Webhook delivery's agents. Subscriber URLs come from tenant input, so these
 * agents carry the guarded lookup: a target hostname is checked against the
 * address ranges and [api_portal.server.network_security.access_control] at the
 * moment it resolves. Private networks are permitted unless access control
 * denies them; link-local and cloud-metadata addresses never are. tlsSkipVerify
 * only affects these agents, so the shared ones keep verifying certificates.
 * Built once, so deliveries to the same subscriber reuse connections.
 */
function agentsFor(cfg) {
    const skipVerify = cfg.webhooks?.delivery?.tlsSkipVerify === true;
    if (!deliveryAgents.has(skipVerify)) {
        const { tlsOptions, pooling } = buildOutboundAgents(cfg);
        const accessControl = getAccessControl();
        const lookup = createGuardedLookup({ allowPrivate: effectiveAllowPrivate(true, accessControl), accessControl });
        deliveryAgents.set(skipVerify, {
            http: new http.Agent({ ...pooling, lookup }),
            https: new https.Agent({ ...pooling, ...tlsOptions, lookup, rejectUnauthorized: !skipVerify }),
        });
    }
    return deliveryAgents.get(skipVerify);
}

// Kept for the TLS tests: the HTTPS agent a delivery uses.
function deliveryHttpsAgent(cfg) {
    return agentsFor(cfg).https;
}

/*
 * The error a failed delivery records. The delivery record is shown to admins, and a
 * socket error's message names the address it was dialling (e.g. "connect
 * ECONNREFUSED 10.0.0.5:6379"), so the record gets a fixed category from the error
 * code and the full message stays in the log.
 */
const TIMEOUT_CODES = new Set(['ETIMEDOUT', 'ESOCKETTIMEDOUT', 'ABORT_ERR']);
function deliveryErrorCategory(err) {
    const code = (err && err.code) || '';
    if (code === 'ECONNREFUSED') return 'connection refused';
    if (code === 'ENOTFOUND' || code === 'EAI_AGAIN') return 'host not found';
    if (TIMEOUT_CODES.has(code) || (err && err.name === 'AbortError')) return 'timed out';
    if (/^ERR_(TLS|SSL)_|CERT|^UNABLE_TO_/.test(code)) return 'TLS error';
    return 'delivery failed';
}

/** The organization to claim work for, or null for every organization (multi-organization mode). */
async function claimScope() {
    return orgContext.isMultiOrganizationEnabled() ? null : orgContext.getOrgUuid();
}
let intervalHandle = null;
// True while a batch is in progress, so a batch that outlasts the poll interval
// (each delivery can wait up to its subscriber's timeout) isn't overlapped by the
// next tick competing for the same rows.
let batchInProgress = false;
// The batch in progress, for stop() to wait on.
let currentBatch = null;

/**
 * POST a single delivery to the subscriber's target URL.
 *
 * Payload shape:
 * {
 *   event_id, event_type, occurred_at,
 *   org: { ref_id },          — CP_REF_ID, falls back to internal ORG_UUID
 *   encrypted_fields: [],     — names of fields in `data` that carry an encrypted envelope
 *   secret_hash,   — hash of the subscriber secret that signs and encrypts this
 *                               delivery; present only when the subscriber has a secret
 *   data: {
 *     ...event payload,
 *     [fieldName]: { iv, tag, ciphertext }  — per encrypted field
 *   }
 * }
 *
 * event.CP_REF_ID must be set by the caller (runBatch) before calling this function.
 *
 * Returns { ok, status, error }, plus `detail` (the raw message, for the log only) on a socket error.
 */
async function post(delivery, event) {
    const sub = await getSubscriber(delivery.subscriber_id);
    if (!sub) {
        return { ok: false, error: `Subscriber '${delivery.subscriber_id}' not found` };
    }

    const deliveryId = delivery.uuid;
    const timeoutMs = (sub && sub.timeoutMs) || 5000;

    const { [SEALED_WITH_KEY]: sealedWith, [SEALED_AT_REST_KEY]: sealedAtRest, ...storedFields } = delivery.encrypted_fields || {};
    let encryptedFields = storedFields;
    if (sealedAtRest) {
        // Stored under the portal key. Open and re-encrypt under the subscriber's current secret
        // here, from the same `sub` that signs below, so the fields, secret_hash and signature
        // always agree even if the secret was rotated since the event was published.
        if (!sub.secret) {
            return { ok: false, error: 'Subscriber has no secret to encrypt the event fields with' };
        }
        try {
            encryptedFields = {};
            for (const [fieldName, sealed] of Object.entries(storedFields)) {
                encryptedFields[fieldName] = encryptField(sub.secret, openAtRest(fieldName, sealed));
            }
        } catch (err) {
            logger.error('Failed to re-encrypt event fields for delivery', { deliveryId, error: err.message });
            return { ok: false, error: 'Event fields could not be re-encrypted for the subscriber' };
        }
    } else if (sealedWith && sub.secret && secretHash(sub.secret) !== sealedWith) {
        // Legacy row, sealed under the subscriber's secret of that time. If the secret has been
        // replaced since, signing with the new one would send fields the receiver cannot decrypt.
        return { ok: false, error: 'Subscriber secret changed after the event was sealed' };
    }
    const outgoing = {
        event_id: event.uuid,
        event_type: event.type,
        occurred_at: event.occurred_at,
        org: { ref_id: event.cp_ref_id || event.org_uuid },
        encrypted_fields: Object.keys(encryptedFields),
        data: { ...(event.payload || {}), ...encryptedFields }
    };

    // Inside the signed body, so a receiver can trust it to select the secret before decrypting.
    if (sub.secret) {
        outgoing.secret_hash = secretHash(sub.secret);
    }

    const body = JSON.stringify(outgoing);

    const headers = {
        'Content-Type': 'application/json',
        'Content-Length': Buffer.byteLength(body),
        'X-Api-Portal-Event': event.type,
        'X-Api-Portal-Event-Id': event.uuid,
        'X-Api-Portal-Delivery-Id': deliveryId,
    };
    if (sub.secret) {
        const { header: sigHeader } = sign(sub.secret, body);
        headers['X-Api-Portal-Signature'] = sigHeader;
    }

    // An IP-literal host never reaches the agents' lookup hook, so it (and access
    // control's host rule, and the scheme) is checked here before anything is sent.
    // The refusal reason stays in the log; the delivery record gets a generic one.
    try {
        assertUserUrl(delivery.target_url, { allowHttp: true, allowPrivate: true, accessControl: getAccessControl() });
    } catch (err) {
        logger.warn('Webhook delivery refused: destination not permitted', { deliveryId, reason: err.message });
        return { ok: false, error: 'Destination is not allowed' };
    }

    return new Promise((resolve) => {
        const parsedUrl = new URL(delivery.target_url);
        const isHttps = parsedUrl.protocol === 'https:';
        const transport = isHttps ? https : http;
        const options = {
            hostname: parsedUrl.hostname,
            port: parsedUrl.port || (isHttps ? 443 : 80),
            path: parsedUrl.pathname + parsedUrl.search,
            method: 'POST',
            headers,
            timeout: timeoutMs,
            // Pooled agents: reuse TCP+TLS handshakes across deliveries to the same
            // subscriber and carry the configured cipher/curve/version tuning.
            agent: isHttps ? agentsFor(config).https : agentsFor(config).http,
        };

        const req = transport.request(options, (res) => {
            res.resume(); // drain body
            resolve({ ok: res.statusCode >= 200 && res.statusCode < 300, status: res.statusCode });
        });

        req.on('timeout', () => { req.destroy(); resolve({ ok: false, error: 'timeout' }); });
        req.on('error', (err) => resolve({
            ok: false,
            // A guarded-lookup refusal names no address; keep it generic either way.
            error: err.code === 'DESTINATION_NOT_ALLOWED' ? 'Destination is not allowed' : deliveryErrorCategory(err),
            detail: err.message,
        }));
        req.write(body);
        req.end();
    });
}

async function runBatch() {
    const delivery = config.webhooks && config.webhooks.delivery;
    const batchSize = (delivery && delivery.batchSize) || 50;
    // Scoped to the organization this instance serves: the deliveries table is shared
    // with every other instance on this database, and each one must only make the
    // outbound calls for its own organization's subscribers.
    // Multi-organization mode delivers for every organization under this portal_id —
    // this deployment owns it (see orgContext.isMultiOrganizationEnabled) — so the
    // claim drops the organization filter there.
    const deliveries = await eventDao.claimDueDeliveries(batchSize, await claimScope());
    if (deliveries.length === 0) return;

    const eventIds = [...new Set(deliveries.map(d => d.event_uuid))];
    const eventPlaceholders = eventIds.map(() => '?').join(', ');
    const events = await db.query(`SELECT * FROM events WHERE uuid IN (${eventPlaceholders}) AND portal_id = ?`,
        [...eventIds, orgContext.getPortalId()]);
    // payload is JSONB on postgres (auto-parsed by `pg`) but TEXT on sqlite/mssql —
    // parse it back into an object here, matching eventDao.js's own parseEventRow.
    // Without this, `{ ...event.payload }` below silently spreads a JSON STRING
    // character-by-character instead of spreading its actual fields.
    for (const event of events) {
        event.payload = parseJsonColumn(event.payload);
    }
    const eventMap = Object.fromEntries(events.map(e => [e.uuid, e]));

    const orgIds = [...new Set(events.map(e => e.org_uuid))];
    let orgCpRefIdMap = {};
    if (orgIds.length > 0) {
        const orgPlaceholders = orgIds.map(() => '?').join(', ');
        const orgs = await db.query(
            `SELECT uuid, cp_ref_id FROM organizations WHERE uuid IN (${orgPlaceholders}) AND portal_id = ?`,
            [...orgIds, orgContext.getPortalId()]
        );
        orgCpRefIdMap = Object.fromEntries(orgs.map(o => [o.uuid, o.cp_ref_id]));
    }

    for (const delivery of deliveries) {
        const event = eventMap[delivery.event_uuid];
        if (!event) {
            logger.warn('Event not found for delivery', { deliveryId: delivery.uuid });
            continue;
        }
        event.cp_ref_id = orgCpRefIdMap[event.org_uuid] ?? null;

        let result;
        try {
            result = await post(delivery, event);
        } catch (postErr) {
            await eventDao.markFailed(delivery.uuid, { httpStatus: 0, error: deliveryErrorCategory(postErr) });
            logger.error('Post threw unexpectedly', {
                deliveryId: delivery.uuid, error: postErr.message
            });
            continue;
        }

        if (result.ok) {
            await eventDao.markDelivered(delivery.uuid, result.status);
            logger.info('Delivered', {
                deliveryId: delivery.uuid, subscriberId: delivery.subscriber_id,
                eventType: event.type, status: result.status
            });
        } else {
            await eventDao.markFailed(delivery.uuid, { httpStatus: result.status, error: result.error });
            logger.warn('[deliveryWorker] failed', {
                deliveryId: delivery.uuid, subscriberId: delivery.subscriber_id,
                eventType: event.type, status: result.status, error: result.error, detail: result.detail
            });
        }
    }
}

function start() {
    if (running) return;
    running = true;

    const wdelivery = config.webhooks && config.webhooks.delivery;
    const pollMs = (wdelivery && wdelivery.pollIntervalMs) || 2000;

    async function runTick() {
        try {
            // See db.runDetached()'s doc comment (src/db/driver.js) and
            // webhooks/dispatcher.js's identical use: this poll loop only fires
            // from setInterval today, but wrapping it keeps it safe against
            // inheriting a caller's ambient transaction if it's ever also wired
            // to a synchronous wake-up signal, same as the dispatcher.
            await db.runDetached(runBatch);
        } catch (err) {
            logger.error('Batch error', { error: err.message || String(err) });
        } finally {
            batchInProgress = false;
        }
    }

    function tick() {
        // No new batch once stop() has run.
        if (!running || batchInProgress) return;
        batchInProgress = true;
        currentBatch = runTick();
    }

    intervalHandle = setInterval(tick, pollMs);
    logger.info('Delivery worker started', { pollIntervalMs: pollMs });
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

module.exports = { start, stop, deliveryHttpsAgent, post, deliveryErrorCategory };
