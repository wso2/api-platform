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
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
)

// ctxRecordingDriver keeps the context Publish was called with; no other
// method is reached by these tests.
type ctxRecordingDriver struct {
	connectors.BrokerDriver
	published context.Context
	errAtCall error // read during Publish: the producer cancels its own context on return
}

func (d *ctxRecordingDriver) Publish(ctx context.Context, _ string, _ *connectors.Message) error {
	d.published = ctx
	d.errAtCall = ctx.Err()
	return nil
}

func TestSyncPublish_KeepsTheTraceButNotTheCancellation(t *testing.T) {
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	parent := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled,
	}))
	// The HTTP request may already be finished; the sync record must still go out.
	parent, cancel := context.WithCancel(parent)
	cancel()

	publishes := map[string]func(*SyncProducer) error{
		"subscription": func(p *SyncProducer) error {
			return p.PublishSubscription(parent, &Subscription{Topic: "issues", CallbackURL: "http://subscriber/"})
		},
		"tombstone": func(p *SyncProducer) error { return p.PublishTombstone(parent, "issues", "http://subscriber/") },
	}
	for name, publish := range publishes {
		t.Run(name, func(t *testing.T) {
			driver := &ctxRecordingDriver{}
			if err := publish(NewSyncProducer(driver, "rt-sync", "sync-topic")); err != nil {
				t.Fatalf("publish: %v", err)
			}
			if got := trace.SpanContextFromContext(driver.published).TraceID(); got != traceID {
				t.Errorf("published in trace %s, want the request's %s", got, traceID)
			}
			if driver.errAtCall != nil {
				t.Errorf("published with a cancelled context: %v", driver.errAtCall)
			}
		})
	}
}
