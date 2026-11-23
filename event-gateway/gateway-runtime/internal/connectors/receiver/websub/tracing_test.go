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

package websub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/subscription"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

var spanRecorder = tracetest.NewSpanRecorder()

func TestMain(m *testing.M) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	os.Exit(m.Run())
}

func TestDeliver_TracesEveryAttemptAndSendsItsTraceparent(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, r.Header.Get("Traceparent"))
		if len(sent) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	d := &Deliverer{
		config:        DeliveryConfig{MaxRetries: 3, InitialDelayMs: 1, MaxDelayMs: 2},
		client:        srv.Client(),
		apiAttrs:      tracing.APIAttributes("orders", "v1", "/orders", "websub"),
		topicChannels: map[string]string{"trace-deliver": "created"},
	}
	stale := "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	msg := &connectors.Message{Value: []byte("x"), Topic: "trace-deliver", Headers: map[string][]string{"Traceparent": {stale}}}
	ctx := tracing.WithLabel(context.Background(), "orders/v1/created")
	if err := d.Deliver(ctx, srv.URL+"/hook?token=secret", "", msg); err != nil {
		t.Fatalf("Deliver returned %v, want success on the third attempt", err)
	}

	host := strings.TrimPrefix(srv.URL, "http://")
	deliver := endedSpan(t, func(s sdktrace.ReadOnlySpan) bool {
		return s.Name() == "deliver orders/v1/created → "+host
	})
	if got := attrs(deliver)[attrAttempts].AsInt64(); got != 3 {
		t.Errorf("attempts = %d, want 3", got)
	}
	if got := attrs(deliver)["url.full"].AsString(); strings.Contains(got, "token") {
		t.Errorf("url.full = %q leaks the callback's query", got)
	}
	if got := attrs(deliver)[attrChannel].AsString(); got != "created" {
		t.Errorf("channel = %q, want the readable channel created", got)
	}
	if got := attrs(deliver)["api_name"].AsString(); got != "orders" {
		t.Errorf("api_name = %q, want orders", got)
	}

	var tries []sdktrace.ReadOnlySpan
	for _, s := range spanRecorder.Ended() {
		if s.Parent().SpanID() == deliver.SpanContext().SpanID() {
			tries = append(tries, s)
		}
	}
	if len(tries) != 3 {
		t.Fatalf("got %d attempt spans under deliver, want 3", len(tries))
	}
	wantStatus := []int64{503, 503, 200}
	for i, s := range tries {
		a := attrs(s)
		if s.SpanKind() != trace.SpanKindClient || s.Name() != "POST "+host {
			t.Errorf("attempt %d is %s %q, want a client POST span", i, s.SpanKind(), s.Name())
		}
		if got := a["http.response.status_code"].AsInt64(); got != wantStatus[i] {
			t.Errorf("attempt %d status = %d, want %d", i, got, wantStatus[i])
		}
		if got := a["http.request.resend_count"].AsInt64(); got != int64(i) {
			t.Errorf("attempt %d resend_count = %d, want %d", i, got, i)
		}
		if !strings.Contains(sent[i], s.SpanContext().SpanID().String()) {
			t.Errorf("attempt %d sent traceparent %q, want its own span id %s", i, sent[i], s.SpanContext().SpanID())
		}
	}
}

func TestTraceRequests_ContinuesTheCallersTrace(t *testing.T) {
	const callerTrace, callerSpan = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	route := "/trace-api/v1.0/webhook-receiver"
	apiAttrs := tracing.APIAttributes("trace-api", "v1.0", "/trace-api", "websub")
	h := traceRequests(route, apiAttrs, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))

	req := httptest.NewRequest(http.MethodPost, route+"?topic=issues", nil)
	req.Header.Set("Traceparent", "00-"+callerTrace+"-"+callerSpan+"-01")
	h.ServeHTTP(httptest.NewRecorder(), req)

	s := endedSpan(t, func(s sdktrace.ReadOnlySpan) bool { return s.Name() == "POST "+route })
	if s.SpanKind() != trace.SpanKindServer {
		t.Errorf("span kind = %s, want server", s.SpanKind())
	}
	if s.SpanContext().TraceID().String() != callerTrace || s.Parent().SpanID().String() != callerSpan {
		t.Errorf("span is in trace %s under %s, want the caller's %s under %s",
			s.SpanContext().TraceID(), s.Parent().SpanID(), callerTrace, callerSpan)
	}
	if got := attrs(s)["http.response.status_code"].AsInt64(); got != http.StatusAccepted {
		t.Errorf("status = %d, want 202", got)
	}
	if got := attrs(s)["api_type"].AsString(); got != "WebSubApi" {
		t.Errorf("api_type = %q, want WebSubApi", got)
	}
}

func TestHubSpan_RecordsTheCallbackWithoutItsQueryAndTheLease(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	for _, tc := range []struct {
		name, lease string
		want        int64
	}{
		{"sent", "120", 120},
		{"default", "", 3600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := subscription.NewInMemoryStore("rt-trace")
			h := &HubHandler{
				topics:       registryWith("loginSuccess"),
				store:        store,
				processor:    passThroughProcessor{},
				brokerDriver: stubDriver{exists: true},
				channels:     map[string]string{"loginSuccess": "topic-hash"},
				defaultLease: 3600,
				verifier:     &Verifier{store: store, timeout: time.Second, client: &http.Client{}},
			}
			route := "/lease-" + tc.name + "/v1/hub"
			form := "hub.mode=subscribe&hub.topic=loginSuccess&hub.callback=" + srv.URL + "/hook%3Ftoken%3DSECRET123"
			if tc.lease != "" {
				form += "&hub.lease_seconds=" + tc.lease
			}
			req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(form))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			traceRequests(route, nil, h).ServeHTTP(httptest.NewRecorder(), req)

			s := endedSpan(t, func(s sdktrace.ReadOnlySpan) bool { return s.Name() == "POST "+route })
			if got := attrs(s)[attrCallback].AsString(); got != srv.URL+"/hook" {
				t.Errorf("callback = %q, want %q without the query", got, srv.URL+"/hook")
			}
			if got := attrs(s)[attrLeaseSeconds].AsInt64(); got != tc.want {
				t.Errorf("lease = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestVerifySubscribe_RecordsAFailedCheck(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	store := subscription.NewInMemoryStore("rt-trace")
	sub := &subscription.Subscription{Topic: "issues", CallbackURL: srv.URL + "/verify-hook", State: subscription.StatePending}
	if err := store.Add(sub); err != nil {
		t.Fatalf("store.Add: %v", err)
	}
	v := &Verifier{store: store, timeout: time.Second, client: srv.Client()}
	if err := v.VerifySubscribe(context.Background(), sub); err == nil {
		t.Fatal("VerifySubscribe succeeded against a subscriber returning 500")
	}

	host := strings.TrimPrefix(srv.URL, "http://")
	s := endedSpan(t, func(s sdktrace.ReadOnlySpan) bool { return s.Name() == "verify "+host })
	if s.Status().Code != codes.Error {
		t.Errorf("span status = %v, want Error", s.Status().Code)
	}
	if got := attrs(s)["http.response.status_code"].AsInt64(); got != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", got)
	}
}

func TestVerifySubscribe_KeepsCallbackSecretsOutOfTheSpan(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens, so the request fails with a url.Error

	store := subscription.NewInMemoryStore("rt-trace")
	sub := &subscription.Subscription{Topic: "issues", CallbackURL: srv.URL + "/hook?token=SECRET123", State: subscription.StatePending}
	if err := store.Add(sub); err != nil {
		t.Fatalf("store.Add: %v", err)
	}
	v := &Verifier{store: store, timeout: time.Second, client: &http.Client{}}
	if err := v.VerifySubscribe(context.Background(), sub); err == nil {
		t.Fatal("VerifySubscribe succeeded against a closed server")
	}

	host := strings.TrimPrefix(srv.URL, "http://")
	s := endedSpan(t, func(s sdktrace.ReadOnlySpan) bool { return s.Name() == "verify "+host })
	texts := []string{s.Status().Description}
	for _, e := range s.Events() {
		for _, kv := range e.Attributes {
			texts = append(texts, kv.Value.Emit())
		}
	}
	for _, text := range texts {
		if strings.Contains(text, "SECRET123") || strings.Contains(text, "hub.challenge") {
			t.Errorf("span leaks the callback query: %q", text)
		}
	}
}

func endedSpan(t *testing.T, match func(sdktrace.ReadOnlySpan) bool) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, s := range spanRecorder.Ended() {
		if match(s) {
			return s
		}
	}
	t.Fatal("no matching ended span")
	return nil
}

func attrs(s sdktrace.ReadOnlySpan) map[attribute.Key]attribute.Value {
	out := make(map[attribute.Key]attribute.Value)
	for _, kv := range s.Attributes() {
		out[kv.Key] = kv.Value
	}
	return out
}
