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

package websocket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
)

var spanRecorder = tracetest.NewSpanRecorder()

func TestMain(m *testing.M) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder)))
	os.Exit(m.Run())
}

func TestConnect_SpanCoversTheHandshake(t *testing.T) {
	from := spansFrom()
	srv, _ := startReceiver(t, "/ws-connect", &traceDriver{})
	dial(t, srv, "/ws-connect", "prices")

	s := waitForSpan(t, from, "connect ws-connect/prices")
	a := attrs(s)
	if s.SpanKind() != trace.SpanKindServer {
		t.Errorf("span kind = %s, want server", s.SpanKind())
	}
	if got := a["http.response.status_code"].AsInt64(); got != http.StatusSwitchingProtocols {
		t.Errorf("status = %d, want 101", got)
	}
	if got := a["api_type"].AsString(); got != "WebBrokerApi" {
		t.Errorf("api_type = %q, want WebBrokerApi", got)
	}
	if got := a[attrChannel].AsString(); got != "prices" {
		t.Errorf("channel = %q, want prices", got)
	}
	if a[attrConnectionID].AsString() == "" {
		t.Error("connect span has no connection id")
	}
}

func TestConnect_UnknownChannelEndsTheSpanWith404(t *testing.T) {
	from := spansFrom()
	srv, _ := startReceiver(t, "/ws-unknown", &traceDriver{})
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws-unknown"
	if c, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"X-Channel": {"nope"}}); err == nil {
		c.Close()
		t.Fatal("dial succeeded for a channel the API does not declare")
	}

	s := waitForSpan(t, from, "connect ws-unknown")
	if got := attrs(s)["http.response.status_code"].AsInt64(); got != http.StatusNotFound {
		t.Errorf("status = %d, want 404", got)
	}
}

func TestProduce_SpanWrapsThePublish(t *testing.T) {
	from := spansFrom()
	drv := &traceDriver{published: make(chan context.Context, 1)}
	srv, _ := startReceiver(t, "/ws-produce", drv)
	client := dial(t, srv, "/ws-produce", "prices")
	connect := waitForSpan(t, from, "connect ws-produce/prices")

	if err := client.WriteMessage(websocket.TextMessage, []byte("tick")); err != nil {
		t.Fatalf("client write: %v", err)
	}
	var publishCtx context.Context
	select {
	case publishCtx = <-drv.published:
	case <-time.After(2 * time.Second):
		t.Fatal("the message was never published")
	}

	s := waitForSpan(t, from, "produce ws-produce/prices")
	if trace.SpanContextFromContext(publishCtx).SpanID() != s.SpanContext().SpanID() {
		t.Error("Publish did not run inside the produce span, so the broker's span would not nest under it")
	}
	if got := attrs(s)["messaging.destination.name"].AsString(); got != "prices-out" {
		t.Errorf("target topic = %q, want prices-out", got)
	}
	assertLinkedToConnect(t, s, connect)
}

func TestConsume_SpanContinuesTheBrokersTrace(t *testing.T) {
	from := spansFrom()
	drv := &traceDriver{}
	srv, _ := startReceiver(t, "/ws-consume", drv)
	client := dial(t, srv, "/ws-consume", "prices")
	connect := waitForSpan(t, from, "connect ws-consume/prices")

	brokerCtx, brokerSpan := otel.Tracer("test").Start(context.Background(), "broker receive")
	if err := drv.waitForHandler(t)(brokerCtx, &connectors.Message{Value: []byte("tick"), Topic: "prices-in"}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	brokerSpan.End()

	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, got, err := client.ReadMessage(); err != nil || string(got) != "tick" {
		t.Fatalf("client read = %q, %v; want tick", got, err)
	}

	s := waitForSpan(t, from, "consume ws-consume/prices")
	if s.Parent().SpanID() != brokerSpan.SpanContext().SpanID() {
		t.Errorf("consume span's parent = %s, want the broker's span %s", s.Parent().SpanID(), brokerSpan.SpanContext().SpanID())
	}
	if got := attrs(s)["messaging.destination.name"].AsString(); got != "prices-in" {
		t.Errorf("source topic = %q, want prices-in", got)
	}
	assertLinkedToConnect(t, s, connect)
}

func assertLinkedToConnect(t *testing.T, s, connect sdktrace.ReadOnlySpan) {
	t.Helper()
	if len(s.Links()) != 1 || s.Links()[0].SpanContext.SpanID() != connect.SpanContext().SpanID() {
		t.Errorf("%s is not linked to its connect span", s.Name())
	}
	if attrs(s)[attrConnectionID] != attrs(connect)[attrConnectionID] {
		t.Errorf("%s has connection id %q, want the connect span's %q",
			s.Name(), attrs(s)[attrConnectionID].AsString(), attrs(connect)[attrConnectionID].AsString())
	}
	if got := attrs(s)["api_type"].AsString(); got != "WebBrokerApi" {
		t.Errorf("%s api_type = %q, want WebBrokerApi", s.Name(), got)
	}
}

func startReceiver(t *testing.T, apiContext string, drv *traceDriver) (*httptest.Server, *WebBrokerApiReceiver) {
	t.Helper()
	mux := http.NewServeMux()
	r, err := NewBrokerApiReceiver(connectors.ReceiverConfig{
		Channel: connectors.ChannelInfo{
			Name:    strings.TrimPrefix(apiContext, "/"),
			Mode:    "protocol-mediation",
			Context: apiContext,
			Version: "v1",
			Metadata: map[string]interface{}{
				"channelNames":  []string{"prices"},
				"channelTopics": map[string]map[string]string{"prices": {"produceTo": "prices-out", "consumeFrom": "prices-in"}},
			},
		},
		Processor:    traceProcessor{},
		BrokerDriver: drv,
		Mux:          mux,
	}, BrokerApiOptions{ConsumerGroupPrefix: "trace"})
	if err != nil {
		t.Fatalf("NewBrokerApiReceiver: %v", err)
	}
	receiver := r.(*WebBrokerApiReceiver)
	if err := receiver.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, receiver
}

func dial(t *testing.T, srv *httptest.Server, path, channel string) *websocket.Conn {
	t.Helper()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path, http.Header{"X-Channel": {channel}})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

func spansFrom() int { return len(spanRecorder.Ended()) }

func waitForSpan(t *testing.T, from int, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, s := range spanRecorder.Ended()[from:] {
			if s.Name() == name {
				return s
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no ended span named %q", name)
	return nil
}

func attrs(s sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	out := make(map[attribute.Key]attribute.Value)
	for _, kv := range s.Attributes() {
		out[kv.Key] = kv.Value
	}
	return out
}

type traceProcessor struct{}

func (traceProcessor) ProcessSubscribe(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessUnsubscribe(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessInbound(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessOutbound(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessConnectionInit(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessProduce(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessConsume(_ context.Context, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}
func (traceProcessor) ProcessByChainKey(_ context.Context, _, _ string, m *connectors.Message) (*connectors.Message, bool, error) {
	return m, false, nil
}

// traceDriver records what the receiver hands the broker.
type traceDriver struct {
	mu        sync.Mutex
	handler   connectors.MessageHandler
	published chan context.Context
}

func (d *traceDriver) waitForHandler(t *testing.T) connectors.MessageHandler {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		d.mu.Lock()
		h := d.handler
		d.mu.Unlock()
		if h != nil {
			return h
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the receiver never subscribed")
	return nil
}

func (*traceDriver) Type() string { return "fake" }
func (d *traceDriver) Publish(ctx context.Context, _ string, _ *connectors.Message) error {
	if d.published != nil {
		d.published <- ctx
	}
	return nil
}
func (d *traceDriver) Subscribe(_ string, _ []string, h connectors.MessageHandler) (connectors.Receiver, error) {
	d.mu.Lock()
	d.handler = h
	d.mu.Unlock()
	return nopReceiver{}, nil
}
func (*traceDriver) SubscribeManual(string, []string, connectors.MessageHandler) (connectors.Receiver, error) {
	return nopReceiver{}, nil
}
func (*traceDriver) Replay(context.Context, string, connectors.MessageHandler) error { return nil }
func (*traceDriver) Watch(context.Context, string, string, connectors.MessageHandler) (connectors.Receiver, error) {
	return nopReceiver{}, nil
}
func (*traceDriver) TopicExists(context.Context, string) (bool, error) { return true, nil }
func (*traceDriver) EnsureTopics(context.Context, []string, map[string]map[string]string) error {
	return nil
}
func (*traceDriver) EnsureCompactedTopic(context.Context, string) error { return nil }
func (*traceDriver) DeleteTopics(context.Context, []string) error       { return nil }
func (*traceDriver) Close() error                                       { return nil }

type nopReceiver struct{}

func (nopReceiver) Start(context.Context) error { return nil }
func (nopReceiver) Stop(context.Context) error  { return nil }
