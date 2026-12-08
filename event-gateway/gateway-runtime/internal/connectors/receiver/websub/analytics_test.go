// --------------------------------------------------------------------
// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.
// --------------------------------------------------------------------

package websub

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
)

var ordersAnalyticsAPI = analytics.API{ID: "api-1", Name: "orders", Version: "v1", Context: "/orders", Type: "WebSubApi"}

type eventRecorder struct {
	mu     sync.Mutex
	events []analytics.Event
}

func (r *eventRecorder) Publish(ev analytics.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

// recordEvents makes a recorder the default publisher for the test and returns
// a function that reports what was recorded.
func recordEvents(t *testing.T) func() []analytics.Event {
	t.Helper()
	rec := &eventRecorder{}
	analytics.SetDefault(rec)
	t.Cleanup(func() { analytics.SetDefault() })
	return func() []analytics.Event {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		return rec.events
	}
}

func onlyEvent(t *testing.T, events []analytics.Event) analytics.Event {
	t.Helper()
	if len(events) != 1 {
		t.Fatalf("recorded %d events, want 1: %+v", len(events), events)
	}
	ev := events[0]
	ev.Time = time.Time{}
	return ev
}

// answering parses the form, as the hub does, and replies with status.
func answering(status int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.WriteHeader(status)
	})
}

func hubRequest(form string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/orders/v1/hub", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func TestRecordHubRequests_RecordsASubscribeWithoutTheCallbackQuery(t *testing.T) {
	recorded := recordEvents(t)
	form := "hub.mode=subscribe&hub.topic=created&hub.lease_seconds=120&hub.callback=https://sub.example/hook%3Ftoken%3DSECRET"

	recordHubRequests(ordersAnalyticsAPI, 3600, answering(http.StatusAccepted)).ServeHTTP(httptest.NewRecorder(), hubRequest(form))

	want := analytics.Event{
		Kind:         analytics.KindSubscribe,
		API:          ordersAnalyticsAPI,
		Path:         "/orders/v1/hub",
		Topic:        "created",
		CallbackURL:  "https://sub.example/hook",
		LeaseSeconds: 120,
		StatusCode:   http.StatusAccepted,
		Outcome:      analytics.OutcomeSuccess,
	}
	if got := onlyEvent(t, recorded()); got != want {
		t.Errorf("event =\n%+v\nwant\n%+v", got, want)
	}
}

func TestRecordHubRequests_UsesTheDefaultLeaseWhenNoneIsSent(t *testing.T) {
	recorded := recordEvents(t)
	form := "hub.mode=subscribe&hub.topic=created&hub.callback=https://sub.example/hook"

	recordHubRequests(ordersAnalyticsAPI, 3600, answering(http.StatusAccepted)).ServeHTTP(httptest.NewRecorder(), hubRequest(form))

	if got := onlyEvent(t, recorded()).LeaseSeconds; got != 3600 {
		t.Errorf("lease = %d, want the default 3600", got)
	}
}

func TestRecordHubRequests_RecordsAFailedUnsubscribeWithoutALease(t *testing.T) {
	recorded := recordEvents(t)
	form := "hub.mode=unsubscribe&hub.topic=created&hub.lease_seconds=120&hub.callback=https://sub.example/hook"

	recordHubRequests(ordersAnalyticsAPI, 3600, answering(http.StatusNotFound)).ServeHTTP(httptest.NewRecorder(), hubRequest(form))

	got := onlyEvent(t, recorded())
	if got.Kind != analytics.KindUnsubscribe || got.StatusCode != http.StatusNotFound || got.Outcome != analytics.OutcomeFailed {
		t.Errorf("event = %s %d %s, want unsubscribe 404 failed", got.Kind, got.StatusCode, got.Outcome)
	}
	if got.LeaseSeconds != 0 {
		t.Errorf("lease = %d, want none on an unsubscribe", got.LeaseSeconds)
	}
}

func TestRecordHubRequests_SkipsAnUnknownMode(t *testing.T) {
	recorded := recordEvents(t)

	recordHubRequests(ordersAnalyticsAPI, 3600, answering(http.StatusBadRequest)).ServeHTTP(httptest.NewRecorder(), hubRequest("hub.mode=publish&hub.topic=created"))

	if got := recorded(); len(got) != 0 {
		t.Errorf("recorded %+v, want nothing", got)
	}
}

func TestRecordReceivedMessages_RecordsTheTopicButNotTheQueryInThePath(t *testing.T) {
	recorded := recordEvents(t)
	req := httptest.NewRequest(http.MethodPost, "/orders/v1/webhook-receiver?topic=created", strings.NewReader("{}"))

	recordReceivedMessages(ordersAnalyticsAPI, answering(http.StatusAccepted)).ServeHTTP(httptest.NewRecorder(), req)

	want := analytics.Event{
		Kind:       analytics.KindMessageReceived,
		API:        ordersAnalyticsAPI,
		Path:       "/orders/v1/webhook-receiver",
		Topic:      "created",
		StatusCode: http.StatusAccepted,
		Outcome:    analytics.OutcomeSuccess,
	}
	if got := onlyEvent(t, recorded()); got != want {
		t.Errorf("event =\n%+v\nwant\n%+v", got, want)
	}
}

func TestRecordReceivedMessages_CarriesTheRequestsTraceID(t *testing.T) {
	recorded := recordEvents(t)
	const callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	route := "/orders/v1/webhook-receiver"
	h := traceRequests(route, nil, recordReceivedMessages(ordersAnalyticsAPI, answering(http.StatusAccepted)))

	req := httptest.NewRequest(http.MethodPost, route+"?topic=created", nil)
	req.Header.Set("Traceparent", "00-"+callerTrace+"-00f067aa0ba902b7-01")
	h.ServeHTTP(httptest.NewRecorder(), req)

	if got := onlyEvent(t, recorded()).TraceID; got != callerTrace {
		t.Errorf("trace ID = %q, want %q", got, callerTrace)
	}
}

func analyticsDeliverer(client *http.Client, maxRetries int) *Deliverer {
	return &Deliverer{
		config:        DeliveryConfig{MaxRetries: maxRetries, InitialDelayMs: 1, MaxDelayMs: 2},
		client:        client,
		topicChannels: map[string]string{"topic-hash": "created"},
		api:           ordersAnalyticsAPI,
	}
}

func deliveryMessage() *connectors.Message {
	return &connectors.Message{Value: []byte("x"), Topic: "topic-hash"}
}

func TestDeliver_RecordsOneEventAfterTheRetries(t *testing.T) {
	recorded := recordEvents(t)
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := analyticsDeliverer(srv.Client(), 3).Deliver(context.Background(), srv.URL+"/hook?token=SECRET", "", deliveryMessage()); err != nil {
		t.Fatalf("Deliver: %v", err)
	}

	want := analytics.Event{
		Kind:        analytics.KindDelivery,
		API:         ordersAnalyticsAPI,
		Topic:       "created",
		CallbackURL: srv.URL + "/hook",
		StatusCode:  http.StatusOK,
		Attempts:    3,
		Outcome:     analytics.OutcomeSuccess,
	}
	got := onlyEvent(t, recorded())
	got.TraceID = ""
	if got != want {
		t.Errorf("event =\n%+v\nwant\n%+v", got, want)
	}
}

func TestDeliver_RecordsWhyADeliveryFailed(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer refusing.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
	}))
	defer slow.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	tests := []struct {
		name       string
		url        string
		client     *http.Client
		wantStatus int
		wantReason string
	}{
		{"subscriber refused", refusing.URL, refusing.Client(), http.StatusServiceUnavailable, "subscriber returned 503"},
		{"subscriber too slow", slow.URL, &http.Client{Timeout: 20 * time.Millisecond}, 0, "timeout"},
		{"subscriber unreachable", closed.URL, closed.Client(), 0, "connection failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorded := recordEvents(t)

			if err := analyticsDeliverer(tt.client, 1).Deliver(context.Background(), tt.url+"/hook?token=SECRET", "", deliveryMessage()); err == nil {
				t.Fatal("Deliver succeeded, want a failure")
			}

			got := onlyEvent(t, recorded())
			if got.Outcome != analytics.OutcomeFailed || got.StatusCode != tt.wantStatus || got.FailureReason != tt.wantReason {
				t.Errorf("event = %s %d %q, want failed %d %q", got.Outcome, got.StatusCode, got.FailureReason, tt.wantStatus, tt.wantReason)
			}
			if got.Attempts != 2 {
				t.Errorf("attempts = %d, want 2", got.Attempts)
			}
			if strings.Contains(got.FailureReason, "SECRET") || strings.Contains(got.CallbackURL, "SECRET") {
				t.Errorf("event leaks the callback's query: %+v", got)
			}
		})
	}
}

func TestDeliver_SkipsADeliveryStoppedByShutdown(t *testing.T) {
	recorded := recordEvents(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_ = analyticsDeliverer(srv.Client(), 3).Deliver(ctx, srv.URL+"/hook", "", deliveryMessage())

	if got := recorded(); len(got) != 0 {
		t.Errorf("recorded %+v, want nothing for a cancelled delivery", got)
	}
}
