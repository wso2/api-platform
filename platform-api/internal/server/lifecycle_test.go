/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/platform-api/internal/health"
	"github.com/wso2/api-platform/platform-api/internal/service"
	"github.com/wso2/api-platform/platform-api/internal/websocket"
)

// syncBuffer is a bytes.Buffer safe for the concurrent writes of a logger.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Once startServing returns, probes are answered from the health refresher's latest
// result: a run stuck on a hanging check does not hold them, and releasing what startup
// acquired stops the refresher without waiting out that check.
func TestStartServingProbesDoNotWaitOnChecks(t *testing.T) {
	cfg := servingConfig(t, sqliteDatabase(t))
	cfg.Health.CacheTTL = time.Hour
	sv, err := testServer().startServing(cfg)
	if err != nil {
		t.Fatalf("startServing: %v", err)
	}
	entered := make(chan struct{}, 1)
	sv.health.Register("hanging", func(ctx context.Context) error {
		entered <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}, health.WithTimeout(time.Minute))
	sv.health.Invalidate()
	<-entered

	client := &http.Client{Timeout: 5 * time.Second}
	start := time.Now()
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", cfg.Listeners.HTTP.Port))
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Errorf("/health took %v while a check hung, want an immediate answer", elapsed)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), `"database":{"status":"up"}`) {
		t.Errorf("/health = %d %s, want the result taken before the hanging run", resp.StatusCode, body)
	}

	start = time.Now()
	sv.release()
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("release took %v, want the refresher stopped without waiting out the check", elapsed)
	}
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
}

// With the refresher running on a long interval, every poll of the startup wait still
// sees a run that started after it, so the wait ends as soon as the database answers.
func TestDatabaseWaitSeesFreshResultsFromStartedChecker(t *testing.T) {
	checker := health.NewChecker(health.Options{HealthyStatus: "ok", CacheTTL: time.Hour})
	checker.RegisterUnlogged("startup", newStartupCheck(new(atomic.Bool)))
	var failures atomic.Int32
	failures.Store(3)
	checker.Register("database", newDatabaseCheck(pingFunc(func(context.Context) error {
		if failures.Add(-1) >= 0 {
			return errors.New("connection refused")
		}
		return nil
	}), nil, testDatabaseSettings(), time.Now), health.WithTimeout(time.Second))
	stop, err := checker.Start(context.Background(), time.Hour)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	w := newDatabaseWait(checker.Refresh, time.Minute, nil, discardLogger())
	var polls int
	w.after = func(time.Duration) <-chan time.Time {
		polls++
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}

	done := make(chan error, 1)
	go func() { done <- w.run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run() = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the startup wait never saw the database come up")
	}
	if polls > 3 {
		t.Errorf("waited %d times, want at most one retry per failed ping", polls)
	}
}

// recordingBackend is an event hub backend that records, when it is closed, whether
// the database pool was still open.
type recordingBackend struct {
	ping    func() error
	closed  bool
	pingErr error
}

func (b *recordingBackend) Initialize() error                               { return nil }
func (b *recordingBackend) RegisterGateway(string) error                    { return nil }
func (b *recordingBackend) Publish(string, eventhub.Event) error            { return nil }
func (b *recordingBackend) Subscribe(string) (<-chan eventhub.Event, error) { return nil, nil }
func (b *recordingBackend) Unsubscribe(string, <-chan eventhub.Event) error { return nil }
func (b *recordingBackend) UnsubscribeAll(string) error                     { return nil }
func (b *recordingBackend) Cleanup(time.Duration) error                     { return nil }
func (b *recordingBackend) CleanupRange(string, time.Time) error            { return nil }
func (b *recordingBackend) Close() error {
	b.closed = true
	b.pingErr = b.ping()
	return nil
}

// teardown stops the health refresher and closes the database pool, after the event
// hub, which may use it until it stops.
func TestTeardownStopsHealthAndClosesTheDatabaseLast(t *testing.T) {
	cfg := servingConfig(t, sqliteDatabase(t))
	sv, err := testServer().startServing(cfg)
	if err != nil {
		t.Fatalf("startServing: %v", err)
	}
	t.Cleanup(func() { signal.Stop(sv.quit) })
	var runs atomic.Int32
	sv.health.Register("counted", func(context.Context) error {
		runs.Add(1)
		return nil
	})
	backend := &recordingBackend{ping: sv.db.Ping}
	hub := eventhub.NewWithBackend(backend, discardLogger())
	ws := websocket.NewManager(websocket.ManagerConfig{HeartbeatInterval: time.Second, HeartbeatTimeout: time.Second},
		discardLogger())
	s := &Server{
		logger:     discardLogger(),
		listeners:  sv.listeners,
		wsManager:  ws,
		dispatcher: service.NewEventDispatcher(hub, ws, discardLogger()),
		eventHub:   hub,
		stopHealth: sv.stopHealth,
		db:         sv.db,
	}

	s.teardown()

	if !backend.closed {
		t.Fatal("teardown did not close the event hub")
	}
	if backend.pingErr != nil {
		t.Errorf("the database pool was closed before the event hub: %v", backend.pingErr)
	}
	if err := sv.db.PingContext(context.Background()); err == nil || err.Error() != "sql: database is closed" {
		t.Errorf("database ping after teardown = %v, want sql: database is closed", err)
	}
	before := runs.Load()
	sv.health.Refresh()
	time.Sleep(50 * time.Millisecond)
	if after := runs.Load(); after != before {
		t.Errorf("checks ran %d more times after teardown, want the refresher stopped", after-before)
	}
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
}

// A startup that fails after the event hub has started stops it, and the WebSocket
// manager, before the database pool is released, so its poll and cleanup loops do not
// keep running against a closed pool.
func TestStartPlatformAPIServerStopsEventHubOnLaterFailure(t *testing.T) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg := servingConfig(t, sqliteDatabase(t))
	cfg.DBSchemaPath = "../database/schema.sql"
	cfg.EventHub.PollInterval = time.Hour
	cfg.EventHub.CleanupInterval = time.Hour
	cfg.EventHub.RetentionPeriod = time.Hour
	// No encryption key: construction fails well after the event hub has started.
	cfg.Security.EncryptionKey = ""

	srv, err := StartPlatformAPIServer(cfg, logger, nil, nil)

	if srv != nil || err == nil || !strings.Contains(err.Error(), "invalid encryption key") {
		t.Fatalf("StartPlatformAPIServer = %v, %v; want the encryption key error", srv, err)
	}
	out := logs.String()
	if !strings.Contains(out, "SQL event hub backend initialized") {
		t.Fatalf("the event hub never started, so the test does not cover it:\n%s", out)
	}
	if !strings.Contains(out, "SQL event hub backend closed") {
		t.Errorf("the event hub was not closed after the failed startup:\n%s", out)
	}
	if !strings.Contains(out, "WebSocket manager shutdown complete") {
		t.Errorf("the WebSocket manager was not shut down after the failed startup:\n%s", out)
	}
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
}
