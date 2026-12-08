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

package setup

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/analytics"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/config"
)

type receivedBatch struct {
	path   string
	appID  string
	events []map[string]interface{}
}

// fakeMoesif stands in for api.moesif.net and hands each batch it receives to
// the test.
func fakeMoesif(t *testing.T) (*httptest.Server, <-chan receivedBatch) {
	t.Helper()
	batches := make(chan receivedBatch, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := io.Reader(r.Body)
		if r.Header.Get("Content-Encoding") == "gzip" {
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				t.Errorf("gzip body: %v", err)
				return
			}
			body = gz
		}
		var events []map[string]interface{}
		if err := json.NewDecoder(body).Decode(&events); err != nil {
			t.Errorf("decode batch: %v", err)
		}
		batches <- receivedBatch{path: r.URL.Path, appID: r.Header.Get("X-Moesif-Application-Id"), events: events}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(srv.Close)
	return srv, batches
}

func enabledConfig(baseURL string) config.AnalyticsConfig {
	cfg := config.DefaultConfig().Analytics
	cfg.Enabled = true
	cfg.Publishers.Moesif.ApplicationID = "test-app-id"
	cfg.Publishers.Moesif.BaseURL = baseURL
	// Large enough that only the shutdown flush sends anything.
	cfg.Publishers.Moesif.BatchSize = 1000
	cfg.Publishers.Moesif.TimerWakeupSeconds = 3600
	cfg.Publishers.Moesif.PublishInterval = 7200
	return cfg
}

func TestInit_DisabledBuildsNoPublisher(t *testing.T) {
	cfg := config.DefaultConfig().Analytics // disabled, and without an application ID

	stop, err := Init(cfg)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	stop()
}

func TestInit_RefusesAnUnknownPublisher(t *testing.T) {
	cfg := enabledConfig("http://127.0.0.1:1")
	cfg.EnabledPublishers = []string{"datadog"}

	if _, err := Init(cfg); err == nil {
		t.Fatal("Init succeeded, want an error")
	}
}

func TestInit_StopSendsRecordedEventsToMoesif(t *testing.T) {
	srv, batches := fakeMoesif(t)
	t.Cleanup(func() { analytics.SetDefault() })

	stop, err := Init(enabledConfig(srv.URL))
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	analytics.Record(analytics.Event{
		Kind:  analytics.KindSubscribe,
		API:   analytics.API{ID: "api-1", Name: "orders", Version: "v1.0", Context: "/orders/v1.0", Type: "WebSubApi"},
		Topic: "orders.created",
	})
	stop()

	select {
	case got := <-batches:
		if got.path != "/v1/events/batch" {
			t.Errorf("path = %q, want /v1/events/batch", got.path)
		}
		if got.appID != "test-app-id" {
			t.Errorf("application ID header = %q, want test-app-id", got.appID)
		}
		if len(got.events) != 1 {
			t.Fatalf("batch has %d events, want 1", len(got.events))
		}
		md, _ := got.events[0]["metadata"].(map[string]interface{})
		if md["eventType"] != "subscribe" || md["apiName"] != "orders" || md["topic"] != "orders.created" {
			t.Errorf("metadata = %v, want the subscribe event for orders", md)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no batch reached Moesif after stop")
	}
}
