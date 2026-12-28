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

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	coreconfig "github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health/dbcheck"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

// loadTestConfig loads a configuration file holding only extra, the way main does, so
// every key it leaves out takes the core default.
func loadTestConfig(t *testing.T, extra string) *coreconfig.Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(extra), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := coreconfig.LoadConfig(path)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

// fastHealthConfig returns the default configuration with a short refresh interval and
// idle period, so a change in the database is seen within milliseconds.
func fastHealthConfig(t *testing.T) *coreconfig.Config {
	t.Helper()
	cfg := loadTestConfig(t, "")
	cfg.Controller.Health.CacheTTL = 10 * time.Millisecond
	cfg.Controller.Health.Database.IdlePeriod = 10 * time.Millisecond
	cfg.Controller.Health.Database.CheckTimeout = 500 * time.Millisecond
	return cfg
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// startHealthHandler builds the health checker on pool as main does, starts it for the
// duration of the test, and returns its handler.
func startHealthHandler(t *testing.T, cfg *coreconfig.Config, pool dbcheck.Pool, window *observe.Window) http.Handler {
	t.Helper()
	checker, err := newHealthChecker(cfg, pool, window, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if err := checker.Start(context.Background(), cfg.Controller.Health.CacheTTL); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(checker.Stop)
	return checker.Handler()
}

// probe sends one request to h and returns the answer.
func probe(h http.Handler, method, remoteAddr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/admin/v1/health", nil)
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// waitForStatus probes h until it answers status, failing the test after two seconds.
func waitForStatus(t *testing.T, h http.Handler, status int) *httptest.ResponseRecorder {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rec := probe(h, http.MethodGet, "")
		if rec.Code == status {
			return rec
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %d, want %d; body %s", rec.Code, status, rec.Body.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type probeBody struct {
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
	Checks    map[string]struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	} `json:"checks"`
}

func decodeProbe(t *testing.T, rec *httptest.ResponseRecorder) probeBody {
	t.Helper()
	var b probeBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	return b
}

// switchPool is a database pool whose ping result the test switches.
type switchPool struct {
	mu  sync.Mutex
	err error
}

func (p *switchPool) PingContext(context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *switchPool) Stats() sql.DBStats { return sql.DBStats{} }

func (p *switchPool) set(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

// The event gateway loads the core configuration, so the controller.health defaults the
// database check depends on apply without any health keys in the file.
func TestLoadConfigAppliesHealthDefaults(t *testing.T) {
	h := loadTestConfig(t, "").Controller.Health

	if h.CacheTTL != 3*time.Second {
		t.Errorf("cache_ttl = %s, want 3s", h.CacheTTL)
	}
	want := coreconfig.HealthDatabaseConfig{
		CheckTimeout:   2 * time.Second,
		StartupWait:    5 * time.Minute,
		FailureWindow:  30 * time.Second,
		FailureRatio:   0.5,
		MinAttempts:    5,
		IdlePeriod:     10 * time.Second,
		PoolSaturation: 0.9,
		PoolWaitLimit:  5 * time.Second,
	}
	if h.Database != want {
		t.Errorf("database = %+v, want %+v", h.Database, want)
	}
}

// With a working database the probe is healthy, and once the database pool fails it
// answers 503 with the safe reason only.
func TestHealthCheckerReportsTheDatabase(t *testing.T) {
	cfg := fastHealthConfig(t)
	window := observe.NewWindow(cfg.Controller.Health.Database.FailureWindow, nil)
	db, err := storage.NewStorage(storage.BackendConfig{Type: "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "eg.db"), Window: window}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := startHealthHandler(t, cfg, db.GetDB(), window)

	rec := waitForStatus(t, h, http.StatusOK)
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	b := decodeProbe(t, rec)
	if b.Status != "healthy" || b.Checks["database"].Status != "up" {
		t.Fatalf("body = %s, want healthy with the database up", rec.Body.String())
	}
	if _, err := time.Parse(time.RFC3339, b.Timestamp); err != nil {
		t.Fatalf("timestamp %q is not RFC 3339: %v", b.Timestamp, err)
	}

	// Closing the pool makes every ping fail, as a lost database would.
	if err := db.GetDB().Close(); err != nil {
		t.Fatal(err)
	}
	rec = waitForStatus(t, h, http.StatusServiceUnavailable)
	b = decodeProbe(t, rec)
	if b.Status != "unhealthy" || b.Checks["database"].Status != "down" ||
		b.Checks["database"].Error != "database unreachable" {
		t.Fatalf("body = %s, want the database down as unreachable", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "closed") {
		t.Fatalf("body %s leaks the driver error", rec.Body.String())
	}
}

// A database that comes back is reported healthy again at a later refresh.
func TestHealthCheckerSeesTheDatabaseRecover(t *testing.T) {
	cfg := fastHealthConfig(t)
	pool := &switchPool{err: errors.New("dial tcp 10.0.0.5:5432: connect: connection refused")}
	h := startHealthHandler(t, cfg, pool, nil)

	rec := waitForStatus(t, h, http.StatusServiceUnavailable)
	if strings.Contains(rec.Body.String(), "10.0.0.5") {
		t.Fatalf("body %s leaks the driver error", rec.Body.String())
	}
	pool.set(nil)
	waitForStatus(t, h, http.StatusOK)
}

// Only GET and HEAD are answered, as on the gateway controller.
func TestHealthHandlerMethods(t *testing.T) {
	h := startHealthHandler(t, fastHealthConfig(t), &switchPool{}, nil)
	waitForStatus(t, h, http.StatusOK)

	if rec := probe(h, http.MethodPost, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want %d", rec.Code, http.StatusMethodNotAllowed)
	} else if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Fatalf("Allow = %q, want GET, HEAD", allow)
	}
	if rec := probe(h, http.MethodHead, ""); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("HEAD status = %d with %d body bytes, want 200 and no body", rec.Code, rec.Body.Len())
	}
}

// A client outside controller.health.allowed_clients gets 403; an allowed one the health
// answer.
func TestHealthHandlerHonoursAllowedClients(t *testing.T) {
	cfg := fastHealthConfig(t)
	cfg.Controller.Health.AllowedClients = coreconfig.ClientList{"10.0.0.0/8"}
	h := startHealthHandler(t, cfg, &switchPool{}, nil)
	deadline := time.Now().Add(2 * time.Second)
	for probe(h, http.MethodGet, "10.1.2.3:4000").Code != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatal("an allowed client never got the healthy answer")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if rec := probe(h, http.MethodGet, "192.168.1.5:4000"); rec.Code != http.StatusForbidden {
		t.Errorf("refused client: status = %d, want %d", rec.Code, http.StatusForbidden)
	} else if rec.Body.String() != `{"status":"forbidden"}` {
		t.Errorf("refused client: body = %s, want the fixed forbidden body", rec.Body.String())
	}
}

func TestNewHealthCheckerRejectsInvalidAllowedClients(t *testing.T) {
	cfg := fastHealthConfig(t)
	cfg.Controller.Health.AllowedClients = coreconfig.ClientList{"*", "10.0.0.0/8"}

	checker, err := newHealthChecker(cfg, &switchPool{}, nil, discardLogger())
	if checker != nil || err == nil {
		t.Fatalf("newHealthChecker = %v, %v; want an error", checker, err)
	}
}
