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
const EventEmitter = require('events');
const eventDao = require('../../dao/eventDao');
const { matchSubscribers, UNREADABLE_SECRET } = require('./subscriberRegistry');
const { sealAtRest, SEALED_AT_REST_KEY, SEALED_AT_REST_VERSION } = require('./fieldAtRest');
const logger = require('../../config/logger');

// Internal bus used to wake the dispatcher without waiting for the next poll tick.
const bus = new EventEmitter();
bus.setMaxListeners(50);

const VALID_EVENT_TYPES = new Set([
    'subscription.created',
    'subscription.updated',
    'subscription.deleted',
    'subscription.plan_changed',
    'subscription.token_regenerated',
    'subscription.billing_updated',
    'apikey.generated',
    'apikey.regenerated',
    'apikey.revoked',
    'apikey.application_updated',
    'application.created',
    'application.updated',
    'application.deleted',
    'subscription_plan.created',
    'subscription_plan.updated',
    'subscription_plan.deprecated',
    'subscription_plan.deleted',
    'meter.created',
    'meter.updated',
    'meter.deleted'
]);

// Event types the webhook settings page doesn't offer. Plans are deprecated, never deleted, so
// nothing publishes subscription_plan.deleted yet; it stays a valid type for plan sync.
const HIDDEN_EVENT_TYPES = new Set([
    'subscription_plan.deleted',
]);

/**
 * Publish a domain event inside an existing db.withTransaction() transaction handle.
 *
 * Pass `opts.secretFields` ({ [fieldName]: plaintextValue }) whenever the event carries
 * sensitive values. Each field is encrypted under the portal's own encryption key (see
 * fieldAtRest.js) and stored in EVENT_DELIVERY.ENCRYPTED_FIELDS — delivery rows are created
 * immediately inside the caller's TX so plaintext never leaves this call's stack. The
 * delivery worker re-encrypts the values under the subscriber's current secret when it sends,
 * so a secret rotation in between cannot strand a pending delivery.
 * Secret values are NOT written to EVENT.PAYLOAD.
 *
 * @param {string} eventType
 * @param {object} payload          — event data (no secret values here)
 * @param {object} opts
 * @param {object} opts.transaction — required; the `t` handle from db.withTransaction(), caller owns the TX
 * @param {string} opts.orgId
 * @param {string} [opts.aggregateType]
 * @param {string} opts.aggregateId  — PK of the primary entity (keyId, subId, etc.)
 * @param {Object.<string,string>} [opts.secretFields] — fields to encrypt per-subscriber
 * @returns {Promise<string>} eventId
 */
async function publish(eventType, payload, opts) {
    if (!VALID_EVENT_TYPES.has(eventType)) {
        throw new Error(`Unknown event type: ${eventType}`);
    }
    const { transaction, orgId, aggregateType, aggregateId, secretFields } = opts;
    if (!transaction) throw new Error('publish() requires a transaction');
    if (!orgId) throw new Error('publish() requires orgId');
    if (!aggregateId) throw new Error('publish() requires aggregateId');

    const event = await eventDao.create({
        eventType,
        orgId,
        aggregateType: aggregateType || eventType.split('.')[0],
        aggregateId,
        payload
    }, transaction);

    // When secretFields is provided, encrypt each field per subscriber and write delivery
    // rows inside the same TX so plaintext never leaves this call's stack.
    if (secretFields) {
        const { subscribers, unreadable } = await matchSubscribers(orgId, eventType);
        const perSubscriberEncrypted = {};
        // Subscribers without a secret (or where encryption fully fails) still get
        // delivered — just without the encrypted fields — per the warning logged below.
        // Only a *partial* encryption failure excludes a subscriber, since a half-encrypted
        // payload can't be trusted as either fully plaintext or fully sealed.
        const noEncryptedFieldsSubscriberIds = new Set();

        for (const sub of subscribers) {
            if (!sub.secret) {
                logger.warn('Subscriber has no secret — secret event will be delivered without encrypted fields', {
                    subscriberId: sub.id, eventType
                });
                noEncryptedFieldsSubscriberIds.add(sub.id);
                continue;
            }
            const encryptedForSub = {};
            for (const [fieldName, plaintextValue] of Object.entries(secretFields)) {
                try {
                    encryptedForSub[fieldName] = sealAtRest(fieldName, plaintextValue);
                } catch (err) {
                    logger.error('Failed to encrypt field for subscriber', {
                        subscriberId: sub.id, fieldName, error: err.message
                    });
                }
            }
            if (Object.keys(encryptedForSub).length === Object.keys(secretFields).length) {
                // Marks the values as sealed at rest, to be re-encrypted for the subscriber at send time.
                encryptedForSub[SEALED_AT_REST_KEY] = SEALED_AT_REST_VERSION;
                perSubscriberEncrypted[sub.id] = encryptedForSub;
            } else if (Object.keys(encryptedForSub).length > 0) {
                logger.error('Partial encryption for subscriber — skipping delivery', {
                    subscriberId: sub.id, eventType
                });
            } else {
                noEncryptedFieldsSubscriberIds.add(sub.id);
            }
        }

        const deliverableSubscribers = subscribers.filter(s => perSubscriberEncrypted[s.id] || noEncryptedFieldsSubscriberIds.has(s.id));
        await eventDao.recordUndeliverable(event.uuid, unreadable, UNREADABLE_SECRET, transaction);
        if (deliverableSubscribers.length > 0) {
            await eventDao.createDeliveries(event.uuid, deliverableSubscribers, perSubscriberEncrypted, transaction);
            event.status = 'DISPATCHED';
        } else {
            event.status = unreadable.length > 0 ? 'FAILED' : 'ALL_DELIVERED';
        }
        await event.save({ transaction });

        bus.emit('key_event_published');
    } else {
        // Non-sensitive events: dispatcher will fan-out and create delivery rows.
        bus.emit('event_published');
    }
    logger.info('Publishing event', {
        eventId: event.uuid, eventType, orgId, aggregateType, aggregateId,
        hasSecretFields: !!secretFields
    });

    return event.uuid;
}

/** Subscribe to wake signals from publish(). */
function onPublished(listener) {
    bus.on('event_published', listener);
    bus.on('key_event_published', listener);
}

module.exports = { publish, onPublished, VALID_EVENT_TYPES, HIDDEN_EVENT_TYPES };
