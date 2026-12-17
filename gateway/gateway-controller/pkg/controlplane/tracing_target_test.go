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

package controlplane

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// targets records what it is handed.
type targets struct {
	got [][2]string
}

func (r *targets) Set(endpoint, token string) error {
	r.got = append(r.got, [2]string{endpoint, token})
	return nil
}

// tracingClient is a test client with tracing on that logs everything into the returned buffer.
func tracingClient(t *testing.T, sink TracingTargetSink) (*Client, *bytes.Buffer) {
	t.Helper()
	c := createTestClient(t)
	c.systemConfig.TracingConfig.Enabled = true
	logs := &bytes.Buffer{}
	c.logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if sink != nil {
		c.SetTracingTargets(sink)
	}
	return c, logs
}

// sendTracingUpdated hands the client a tracing.updated message with payload.
func sendTracingUpdated(t *testing.T, c *Client, payload map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"type": TracingUpdatedEvent, "payload": payload,
		"timestamp": time.Now().Format(time.RFC3339), "correlationId": "corr-tracing",
	})
	require.NoError(t, err)
	c.handleMessage(websocket.TextMessage, raw)
}

// The connect request lists tracing.updated only when the client hands it on.
func TestConnectHeadersListTracingUpdatedOnlyWhenTaken(t *testing.T) {
	without, _ := tracingClient(t, nil)
	assert.Empty(t, without.connectHeaders().Values(AcceptEventsHeader))
	assert.Equal(t, "test-token", without.connectHeaders().Get("api-key"))

	with, _ := tracingClient(t, &targets{})
	assert.Equal(t, []string{TracingUpdatedEvent}, with.connectHeaders().Values(AcceptEventsHeader))
	assert.Equal(t, "test-token", with.connectHeaders().Get("api-key"))
}

// The event's address and key reach the policy engine's publisher, and so does an event
// naming no collector; the key is never logged.
func TestTracingUpdatedReachesThePolicyEngine(t *testing.T) {
	key := "test-" + rand.Text()
	sink := &targets{}
	c, logs := tracingClient(t, sink)

	sendTracingUpdated(t, c, map[string]any{"endpoint": "https://collector.example.com:4319", "token": key})
	sendTracingUpdated(t, c, map[string]any{"endpoint": ""})

	assert.Equal(t, [][2]string{{"https://collector.example.com:4319", key}, {"", ""}}, sink.got)
	assert.NotContains(t, logs.String(), key)
	assert.Contains(t, logs.String(), "REDACTED")
}

// An event whose endpoint is not http(s)://host:port changes nothing.
func TestTracingUpdatedWithABadEndpointIsIgnored(t *testing.T) {
	key := "test-" + rand.Text()
	sink := &targets{}
	c, logs := tracingClient(t, sink)

	for _, endpoint := range []string{
		"collector.example.com:4319", "ftp://collector.example.com:4319", "http://collector.example.com",
		"http://user@collector.example.com:4319", "http://collector.example.com:4319/v1/traces",
		"http://collector.example.com:4319?x=1",
	} {
		sendTracingUpdated(t, c, map[string]any{"endpoint": endpoint, "token": key})
	}
	assert.Empty(t, sink.got)
	assert.NotContains(t, logs.String(), key)
}

// A client that doesn't hand the event on ignores it, and logs no key.
func TestTracingUpdatedWithoutASinkIsIgnored(t *testing.T) {
	key := "test-" + rand.Text()
	c, logs := tracingClient(t, nil)
	sendTracingUpdated(t, c, map[string]any{"endpoint": "http://otel-collector:4319", "token": key})
	assert.NotContains(t, logs.String(), key)
}

// With [tracing] off the client takes no sink: it doesn't list tracing.updated and ignores
// the event.
func TestTracingOffTakesNoTracingTargets(t *testing.T) {
	c := createTestClient(t)
	require.False(t, c.systemConfig.TracingConfig.Enabled)
	sink := &targets{}
	c.SetTracingTargets(sink)

	assert.Empty(t, c.connectHeaders().Values(AcceptEventsHeader))
	sendTracingUpdated(t, c, map[string]any{"endpoint": "http://otel-collector:4319", "token": "test-" + rand.Text()})
	assert.Empty(t, sink.got)
}
