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

package moesif

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/moesif/moesifapi-go/models"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics"
)

type fakeClient struct {
	mu       sync.Mutex
	batches  [][]*models.EventModel
	queueErr error
	flushes  int
	hold     chan struct{}
}

func (c *fakeClient) QueueEvents(events []*models.EventModel) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.queueErr != nil {
		return c.queueErr
	}
	c.batches = append(c.batches, events)
	return nil
}

func (c *fakeClient) Flush() {
	if c.hold != nil {
		<-c.hold
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.flushes++
}

func (c *fakeClient) batchSizes() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	sizes := make([]int, len(c.batches))
	for i, b := range c.batches {
		sizes[i] = len(b)
	}
	return sizes
}

// idle is a publish interval long enough that the tick never runs in a test.
const idle = time.Hour

func closePublisher(t *testing.T, p *Publisher) {
	t.Helper()
	if err := p.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

var ordersAPI = analytics.API{
	ID:      "0193b2c4-api",
	Name:    "orders",
	Version: "v1.0",
	Context: "/orders/v1.0",
	Type:    "WebSubApi",
}

func publishOne(t *testing.T, ev analytics.Event) *models.EventModel {
	t.Helper()
	c := &fakeClient{}
	p := newPublisher(c, 1, idle)
	p.Publish(ev)
	closePublisher(t, p)
	if sizes := c.batchSizes(); len(sizes) != 1 || sizes[0] != 1 {
		t.Fatalf("client got batches of %v, want one event", sizes)
	}
	return c.batches[0][0]
}

func TestNew_RefusesAConfigTheClientCannotRunWith(t *testing.T) {
	valid := Config{ApplicationID: "app-id", PublishIntervalSeconds: 5, EventQueueSize: 10000, BatchSize: 50, TimerWakeupSeconds: 3}
	tests := map[string]func(*Config){
		"missing application ID":                  func(c *Config) { c.ApplicationID = "" },
		"blank application ID":                    func(c *Config) { c.ApplicationID = "  " },
		"zero publish interval":                   func(c *Config) { c.PublishIntervalSeconds = 0 },
		"zero queue size":                         func(c *Config) { c.EventQueueSize = 0 },
		"zero batch size":                         func(c *Config) { c.BatchSize = 0 },
		"negative timer":                          func(c *Config) { c.TimerWakeupSeconds = -1 },
		"timer not shorter than publish interval": func(c *Config) { c.TimerWakeupSeconds = 5 },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := valid
			breakIt(&cfg)
			if _, err := New(cfg); err == nil {
				t.Error("New succeeded, want an error")
			}
		})
	}
}

func TestPublish_MapsEachKindToTheRequestItStandsFor(t *testing.T) {
	tests := []struct {
		kind     analytics.Kind
		path     string
		wantVerb string
		wantURI  string
		outgoing bool
	}{
		{analytics.KindSubscribe, "/orders/v1.0/hub", "POST", "/orders/v1.0/hub", false},
		{analytics.KindUnsubscribe, "/orders/v1.0/hub", "POST", "/orders/v1.0/hub", false},
		{analytics.KindMessageReceived, "/orders/v1.0/webhook-receiver", "POST", "/orders/v1.0/webhook-receiver", false},
		{analytics.KindDelivery, "", "POST", "https://subscriber.example/cb", true},
		{analytics.KindConnectionInit, "/orders/v1.0", "GET", "/orders/v1.0", false},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			got := publishOne(t, analytics.Event{
				Kind:        tt.kind,
				API:         ordersAPI,
				Path:        tt.path,
				CallbackURL: "https://subscriber.example/cb",
			})
			if got.Request.Verb != tt.wantVerb || got.Request.Uri != tt.wantURI {
				t.Errorf("request = %s %s, want %s %s", got.Request.Verb, got.Request.Uri, tt.wantVerb, tt.wantURI)
			}
			if tt.outgoing && (got.Direction == nil || *got.Direction != "Outgoing") {
				t.Errorf("direction = %v, want Outgoing", got.Direction)
			}
			if !tt.outgoing && got.Direction != nil {
				t.Errorf("direction = %q, want unset", *got.Direction)
			}
		})
	}
}

func TestPublish_SendsTheAPIGatewayKeysAndTheEventFields(t *testing.T) {
	at := time.Date(2026, 11, 27, 9, 30, 0, 0, time.UTC)
	got := publishOne(t, analytics.Event{
		Kind:          analytics.KindDelivery,
		API:           ordersAPI,
		Topic:         "orders.created",
		CallbackURL:   "https://subscriber.example/cb",
		StatusCode:    503,
		Attempts:      3,
		Outcome:       analytics.OutcomeFailed,
		FailureReason: "subscriber returned 503",
		TraceID:       "4bf92f3577b34da6a3ce929d0e0e4736",
		Time:          at,
	})

	want := map[string]interface{}{
		"apiId":         "0193b2c4-api",
		"apiName":       "orders",
		"apiVersion":    "v1.0",
		"apiContext":    "/orders/v1.0",
		"apiType":       "WebSubApi",
		"eventType":     "delivery",
		"topic":         "orders.created",
		"callbackUrl":   "https://subscriber.example/cb",
		"attempts":      3,
		"outcome":       "failed",
		"failureReason": "subscriber returned 503",
		"traceId":       "4bf92f3577b34da6a3ce929d0e0e4736",
	}
	if !reflect.DeepEqual(got.Metadata, want) {
		t.Errorf("metadata =\n%v\nwant\n%v", got.Metadata, want)
	}
	if got.Response.Status != 503 {
		t.Errorf("response status = %d, want 503", got.Response.Status)
	}
	if !got.Request.Time.Equal(at) || !got.Response.Time.Equal(at) {
		t.Errorf("times = %v / %v, want %v", got.Request.Time, got.Response.Time, at)
	}
	if got.Request.ApiVersion == nil || *got.Request.ApiVersion != "v1.0" {
		t.Errorf("api version = %v, want v1.0", got.Request.ApiVersion)
	}
	if got.UserId == nil || *got.UserId != "anonymous" {
		t.Errorf("user = %v, want anonymous", got.UserId)
	}
}

func TestPublish_LeavesOutFieldsTheKindDoesNotHave(t *testing.T) {
	got := publishOne(t, analytics.Event{Kind: analytics.KindSubscribe, API: ordersAPI, Topic: "orders.created", LeaseSeconds: 86400})

	md := got.Metadata.(map[string]interface{})
	for _, key := range []string{"channel", "callbackUrl", "attempts", "outcome", "failureReason", "traceId"} {
		if _, ok := md[key]; ok {
			t.Errorf("metadata has %q = %v, want it left out", key, md[key])
		}
	}
	if md["leaseSeconds"] != 86400 {
		t.Errorf("leaseSeconds = %v, want 86400", md["leaseSeconds"])
	}
}

func TestPublish_HandsOverAFullBatchAtOnce(t *testing.T) {
	c := &fakeClient{}
	p := newPublisher(c, 3, idle)
	defer closePublisher(t, p)

	for i := 0; i < 4; i++ {
		p.Publish(analytics.Event{Kind: analytics.KindDelivery})
	}

	if got := c.batchSizes(); len(got) != 1 || got[0] != 3 {
		t.Errorf("client got batches of %v, want one of 3 with the 4th still waiting", got)
	}
}

func TestPublish_HandsOverAPartBatchEveryInterval(t *testing.T) {
	c := &fakeClient{}
	p := newPublisher(c, 50, 20*time.Millisecond)
	defer closePublisher(t, p)

	p.Publish(analytics.Event{Kind: analytics.KindDelivery})

	deadline := time.Now().Add(time.Second)
	for len(c.batchSizes()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a part batch was not handed over within 1s")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := c.batchSizes(); got[0] != 1 {
		t.Errorf("client got batches of %v, want one of 1", got)
	}
}

func TestPublish_CountsEveryEventInABatchTheClientRefuses(t *testing.T) {
	c := &fakeClient{queueErr: errors.New("queue is full")}
	p := newPublisher(c, 2, idle)
	defer closePublisher(t, p)

	for i := 0; i < 4; i++ {
		p.Publish(analytics.Event{Kind: analytics.KindSubscribe})
	}

	if got := p.Dropped(); got != 4 {
		t.Errorf("Dropped() = %d, want 4", got)
	}
}

func TestPublish_DropsEventsAfterClose(t *testing.T) {
	c := &fakeClient{}
	p := newPublisher(c, 1, idle)
	closePublisher(t, p)

	p.Publish(analytics.Event{Kind: analytics.KindDelivery})

	if got := p.Dropped(); got != 1 {
		t.Errorf("Dropped() = %d, want 1", got)
	}
	if got := c.batchSizes(); len(got) != 0 {
		t.Errorf("client got batches of %v after Close, want none", got)
	}
}

func TestPublish_KeepsEveryEventFromManyGoroutines(t *testing.T) {
	c := &fakeClient{}
	p := newPublisher(c, 7, time.Millisecond)

	var wg sync.WaitGroup
	for g := 0; g < 50; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				p.Publish(analytics.Event{Kind: analytics.KindDelivery})
			}
		}()
	}
	wg.Wait()
	closePublisher(t, p)

	total := 0
	for _, n := range c.batchSizes() {
		total += n
	}
	if total != 5000 || p.Dropped() != 0 {
		t.Errorf("client got %d events with %d dropped, want all 5000", total, p.Dropped())
	}
}

// The real client restarts its timer on every event, so under steady traffic
// only the publish interval gets a part batch sent. Keep this the package's only
// real client: the library holds its settings in one package-level variable.
func TestNew_SendsEventsToMoesifWhileTrafficIsSteady(t *testing.T) {
	batches := make(chan struct{}, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		batches <- struct{}{}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	p, err := New(Config{ApplicationID: "app-id", BaseURL: srv.URL, PublishIntervalSeconds: 2, EventQueueSize: 100, BatchSize: 1000, TimerWakeupSeconds: 1})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer closePublisher(t, p)

	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(6 * time.Second)
	for {
		p.Publish(analytics.Event{Kind: analytics.KindDelivery, API: ordersAPI})
		select {
		case <-batches:
			return
		case <-deadline:
			t.Fatal("no batch reached Moesif while events kept arriving every 300ms")
		case <-ticker.C:
		}
	}
}

func TestClose_HandsOverTheRestThenFlushesOnce(t *testing.T) {
	c := &fakeClient{}
	p := newPublisher(c, 50, idle)
	p.Publish(analytics.Event{Kind: analytics.KindDelivery})
	p.Publish(analytics.Event{Kind: analytics.KindDelivery})

	for i := 0; i < 2; i++ {
		if err := p.Close(context.Background()); err != nil {
			t.Fatalf("Close call %d: %v", i+1, err)
		}
	}
	if got := c.batchSizes(); len(got) != 1 || got[0] != 2 {
		t.Errorf("client got batches of %v, want the 2 waiting events", got)
	}
	if c.flushes != 1 {
		t.Errorf("client flushed %d times, want 1", c.flushes)
	}
}

func TestClose_StopsWaitingWhenTheDeadlinePasses(t *testing.T) {
	c := &fakeClient{hold: make(chan struct{})}
	defer close(c.hold)
	p := newPublisher(c, 50, idle)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := p.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Close = %v, want a deadline error", err)
	}
}
