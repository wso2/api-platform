/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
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
 * KIND, either express or implied.  See the License for the
 * specific language governing permissions and limitations
 * under the License.
 */

package subscription

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
)

// SyncProducer publishes subscription state changes to a per-API sync topic.
type SyncProducer struct {
	driver    connectors.BrokerDriver
	runtimeID string
	syncTopic string
}

// NewSyncProducer creates a new sync producer that writes to the given syncTopic.
func NewSyncProducer(driver connectors.BrokerDriver, runtimeID, syncTopic string) *SyncProducer {
	return &SyncProducer{driver: driver, runtimeID: runtimeID, syncTopic: syncTopic}
}

// EnsureSyncTopic creates the per-API subscription sync topic if it
// does not already exist. The topic is created with cleanup.policy=compact
// so that the latest subscription state per key is retained indefinitely.
func (p *SyncProducer) EnsureSyncTopic(ctx context.Context) error {
	return p.driver.EnsureCompactedTopic(ctx, p.syncTopic)
}

// PublishSubscription publishes a subscription state change synchronously.
// It blocks until the record is acknowledged by Kafka so that the data is
// durable before the caller (HTTP handler) returns.
func (p *SyncProducer) PublishSubscription(parent context.Context, sub *Subscription) error {
	sub.RuntimeID = p.runtimeID

	value, err := json.Marshal(sub)
	if err != nil {
		return fmt.Errorf("failed to marshal subscription: %w", err)
	}

	key := syncKey(sub.Topic, sub.CallbackURL)

	// Keeps the caller's trace, not its cancellation, so the record is still written.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer cancel()

	if err := p.driver.Publish(ctx, p.syncTopic, &connectors.Message{
		Key:   []byte(key),
		Value: value,
		Topic: p.syncTopic,
	}); err != nil {
		slog.Error("Failed to publish subscription sync",
			"broker", p.driver.Type(), "key", key, "error", err)
		return fmt.Errorf("failed to publish subscription sync: %w", err)
	}

	return nil
}

// PublishTombstone publishes a tombstone (deletion) for a subscription synchronously.
func (p *SyncProducer) PublishTombstone(parent context.Context, topic, callbackURL string) error {
	key := syncKey(topic, callbackURL)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 10*time.Second)
	defer cancel()

	if err := p.driver.Publish(ctx, p.syncTopic, &connectors.Message{
		Key:   []byte(key),
		Value: nil,
		Topic: p.syncTopic,
	}); err != nil {
		slog.Error("Failed to publish subscription tombstone",
			"broker", p.driver.Type(), "key", key, "error", err)
		return fmt.Errorf("failed to publish subscription tombstone: %w", err)
	}

	return nil
}

// ExistsInBroker reports whether an active subscription for the given topic and
// callbackURL is recorded in the sync topic, via the driver's own Replay — the
// compacted log on Kafka, the snapshot queue on ASB. True only when the latest
// record for that key is a non-tombstone value.
//
// Used to validate an unsubscribe that lands on an instance which never handled
// the original subscribe, and so has nothing about it in memory.
func (p *SyncProducer) ExistsInBroker(ctx context.Context, topic, callbackURL string) (bool, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}

	key := syncKey(topic, callbackURL)
	found := false
	err := p.driver.Replay(ctx, p.syncTopic, func(_ context.Context, msg *connectors.Message) error {
		if string(msg.Key) == key {
			found = msg.Value != nil
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("failed to check subscription in the broker: %w", err)
	}
	return found, nil
}

// Close flushes any buffered records and closes the sync producer.
func (p *SyncProducer) Close() {
}

func syncKey(topic, callbackURL string) string {
	return topic + ":" + callbackURL
}

func parseSyncKey(key string) []string {
	for i := 0; i < len(key); i++ {
		if key[i] == ':' {
			return []string{key[:i], key[i+1:]}
		}
	}
	return nil
}
