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

package publishers

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A policy event exported through the shared OTLP path: its own scope, eventName,
// trace ids and attributes, with dotted groups flattened and []string kept as an array.
func TestPolicyEventsOTel_ExportsLogEvent(t *testing.T) {
	var (
		mu   sync.Mutex
		body []byte
	)
	done := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		body = b
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		select {
		case done <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(srv.Close)

	cfg := testOTelConfig(srv.URL + "/v1/logs")
	cfg.FlushInterval = 50 * time.Millisecond
	o, err := NewPolicyEventsOTel(&cfg)
	require.NoError(t, err)

	o.PublishLogEvent(LogEvent{
		Name:    "guardrail.evaluation",
		TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:  "00f067aa0ba902b7",
		Attrs: []slog.Attr{
			slog.String("request_id", "req-1"),
			slog.Group("aws.bedrock.guardrail", slog.String("id", "gr-abc123")),
			slog.String("guardrail.outcome", "INTERVENED"),
			slog.Any("guardrail.matched", []string{"pii:EMAIL=2"}),
			slog.Int("guardrail.count", 2),
		},
	})

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("no export received")
	}
	require.NoError(t, o.Close(context.Background()))

	mu.Lock()
	defer mu.Unlock()
	var payload otelExportRequest
	require.NoError(t, json.Unmarshal(body, &payload))
	scope := payload.ResourceLogs[0].ScopeLogs[0]
	assert.Equal(t, "wso2.policy_events", scope.Scope.Name)
	require.Len(t, scope.LogRecords, 1)
	rec := scope.LogRecords[0]
	assert.Equal(t, "guardrail.evaluation", rec.EventName)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", rec.TraceID)
	assert.Equal(t, "00f067aa0ba902b7", rec.SpanID)

	attrs := attrMap(t, &rec)
	assert.Equal(t, "guardrail.evaluation", attrs["event.name"])
	assert.Equal(t, "req-1", attrs["request_id"])
	assert.Equal(t, "gr-abc123", attrs["aws.bedrock.guardrail.id"])
	assert.Equal(t, []string{"pii:EMAIL=2"}, attrs["guardrail.matched"])
	assert.Equal(t, "2", attrs["guardrail.count"])
}
