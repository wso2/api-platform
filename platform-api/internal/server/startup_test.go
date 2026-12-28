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
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/health"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func textHandler(body string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	})
}

// freePort returns a TCP port that nothing is listening on.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func httpOnly(port int) config.ServerListeners {
	var l config.ServerListeners
	l.HTTP.Enabled = true
	l.HTTP.Port = port
	return l
}

func bindForTest(t *testing.T, listeners config.ServerListeners, tlsConfig *tls.Config, h http.Handler) *listenerSet {
	t.Helper()
	ls, err := bindListeners(listeners, config.Timeouts{ReadHeader: time.Second}, tlsConfig, h, discardLogger())
	if err != nil {
		t.Fatalf("bindListeners: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		ls.shutdown(ctx)
	})
	return ls
}

func getBody(t *testing.T, client *http.Client, url string) string {
	t.Helper()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func TestPreflightListeners(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing")
	tests := []struct {
		name    string
		mutate  func(l *config.ServerListeners)
		wantErr string
	}{
		{"no listener enabled", func(l *config.ServerListeners) {}, "no listeners enabled"},
		{"invalid HTTP port", func(l *config.ServerListeners) { l.HTTP.Enabled = true; l.HTTP.Port = 70000 },
			"server.http.port is invalid"},
		{"invalid HTTPS port", func(l *config.ServerListeners) { l.HTTPS.Enabled = true; l.HTTPS.Port = 0 },
			"server.https.port is invalid"},
		{"HTTPS without certificates", func(l *config.ServerListeners) {
			l.HTTPS.Enabled = true
			l.HTTPS.Port = 9243
			l.HTTPS.CertFile = filepath.Join(missing, "cert.pem")
			l.HTTPS.KeyFile = filepath.Join(missing, "key.pem")
		}, "certificate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var l config.ServerListeners
			tt.mutate(&l)
			_, err := testServer().preflightListeners(l)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}

	tlsConfig, err := testServer().preflightListeners(httpOnly(9090))
	if err != nil || tlsConfig != nil {
		t.Fatalf("HTTP only: tlsConfig = %v, err = %v, want no TLS config and no error", tlsConfig, err)
	}
}

func TestBindListenersServesAndSwapsHandler(t *testing.T) {
	ls := bindForTest(t, httpOnly(0), nil, textHandler("starting"))
	url := fmt.Sprintf("http://%s/anything", ls.addrs[0])

	if got := getBody(t, http.DefaultClient, url); got != "starting" {
		t.Fatalf("before the swap: body = %q, want starting", got)
	}
	ls.useHandler(textHandler("ready"))
	if got := getBody(t, http.DefaultClient, url); got != "ready" {
		t.Fatalf("after the swap: body = %q, want ready", got)
	}
}

func TestBindListenersCapsRequestBody(t *testing.T) {
	// The handler reads with no limit of its own, as an uncapped decoder does.
	readAll := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	post := func(t *testing.T, url string, size int) int {
		t.Helper()
		resp, err := http.Post(url, "application/json", bytes.NewReader(make([]byte, size)))
		if err != nil {
			t.Fatalf("POST %d bytes: %v", size, err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	capped := httpOnly(0)
	capped.MaxRequestBodyBytes = 16
	ls := bindForTest(t, capped, nil, readAll)
	url := fmt.Sprintf("http://%s/anything", ls.addrs[0])
	if got := post(t, url, 16); got != http.StatusOK {
		t.Errorf("body at the cap: status = %d, want 200", got)
	}
	if got := post(t, url, 17); got != http.StatusRequestEntityTooLarge {
		t.Errorf("body over the cap: status = %d, want 413", got)
	}

	uncapped := bindForTest(t, httpOnly(0), nil, readAll)
	if got := post(t, fmt.Sprintf("http://%s/anything", uncapped.addrs[0]), 1<<20); got != http.StatusOK {
		t.Errorf("no cap configured: status = %d, want 200", got)
	}
}

func TestBindListenersServesTLS(t *testing.T) {
	certDir := t.TempDir()
	writeTestCertPair(t, certDir)
	var l config.ServerListeners
	l.HTTPS.Enabled = true
	l.HTTPS.CertFile = filepath.Join(certDir, "cert.pem")
	l.HTTPS.KeyFile = filepath.Join(certDir, "key.pem")
	l.HTTPS.MinimumProtocolVersion = "TLS1_2"
	l.HTTPS.MaximumProtocolVersion = "TLS1_3"
	l.HTTPS.EcdhCurves = "X25519,P-256"
	tlsConfig, err := testServer().buildTLSConfig(l.HTTPS)
	if err != nil {
		t.Fatalf("buildTLSConfig: %v", err)
	}

	ls := bindForTest(t, l, tlsConfig, textHandler("secure"))
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}

	if got := getBody(t, client, fmt.Sprintf("https://%s/", ls.addrs[0])); got != "secure" {
		t.Fatalf("body = %q, want secure", got)
	}
}

func TestBindListenersFailsWhenPortInUse(t *testing.T) {
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer busy.Close()
	busyPort := busy.Addr().(*net.TCPAddr).Port

	// The HTTP listener binds first; the HTTPS port is taken, so startup must fail and
	// release the HTTP port again.
	httpPort := freePort(t)
	l := httpOnly(httpPort)
	l.HTTPS.Enabled = true
	l.HTTPS.Port = busyPort

	if _, err := bindListeners(l, config.Timeouts{}, &tls.Config{}, textHandler("x"), discardLogger()); err == nil {
		t.Fatal("bindListeners succeeded on a port that is in use")
	}
	again, err := net.Listen("tcp", fmt.Sprintf(":%d", httpPort))
	if err != nil {
		t.Fatalf("HTTP port was not released after the failed start: %v", err)
	}
	again.Close()
}

func TestListenerSetShutdown(t *testing.T) {
	ls, err := bindListeners(httpOnly(0), config.Timeouts{}, nil, textHandler("x"), discardLogger())
	if err != nil {
		t.Fatalf("bindListeners: %v", err)
	}
	addr := ls.addrs[0].String()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ls.shutdown(ctx)

	select {
	case err := <-ls.errs:
		if !errors.Is(err, http.ErrServerClosed) {
			t.Fatalf("serve returned %v, want http.ErrServerClosed", err)
		}
	case <-time.After(time.Second):
		t.Fatal("listener did not report closing")
	}
	if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		conn.Close()
		t.Fatal("listener still accepts connections after shutdown")
	}
}

func TestStartupHandler(t *testing.T) {
	c := newTestChecker(pingFunc(func(context.Context) error { return errors.New("connection refused") }))
	h := newStartupHandler(c)
	serve := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}

	for _, path := range []string{"/health", "/ready"} {
		rec := serve(http.MethodGet, path)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"database":{"status":"down"`) {
			t.Errorf("GET %s: got %d %s, want 503 with database down", path, rec.Code, rec.Body.String())
		}
		if rec := serve(http.MethodHead, path); rec.Code != http.StatusServiceUnavailable || rec.Body.Len() != 0 {
			t.Errorf("HEAD %s: got %d with %d body bytes, want 503 and no body", path, rec.Code, rec.Body.Len())
		}
		if rec := serve(http.MethodPost, path); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: got %d, want 405", path, rec.Code)
		}
	}
	for _, path := range []string{"/", "/api/internal/v1/gateways", "/api/portal/v0.9/auth/login"} {
		rec := serve(http.MethodGet, path)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"code":"SERVICE_UNAVAILABLE"`) {
			t.Errorf("GET %s: got %d %s, want 503 SERVICE_UNAVAILABLE", path, rec.Code, rec.Body.String())
		}
	}
}

func TestHealthRoutesFollowDatabase(t *testing.T) {
	var dbErr error
	mux := http.NewServeMux()
	registerHealthRoutes(mux, newTestChecker(pingFunc(func(context.Context) error { return dbErr })))
	get := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}

	for _, path := range []string{"/health", "/ready"} {
		if rec := get(http.MethodGet, path); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
			t.Errorf("GET %s with the database up: got %d %s, want 200 ok", path, rec.Code, rec.Body.String())
		}
		if rec := get(http.MethodHead, path); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
			t.Errorf("HEAD %s: got %d with %d body bytes, want 200 and no body", path, rec.Code, rec.Body.Len())
		}
		if rec := get(http.MethodPost, path); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: got %d, want 405", path, rec.Code)
		}
	}
	dbErr = errors.New("connection refused")
	for _, path := range []string{"/health", "/ready"} {
		rec := get(http.MethodGet, path)
		if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"database":{"status":"down"`) {
			t.Errorf("GET %s with the database down: got %d %s, want 503 with database down", path, rec.Code, rec.Body.String())
		}
	}
}

func TestHealthRoutesShareOneEvaluation(t *testing.T) {
	var calls atomic.Int32
	c := health.NewChecker(health.Options{HealthyStatus: "ok", CacheTTL: time.Minute})
	c.Register("database", func(context.Context) error {
		calls.Add(1)
		return nil
	})
	mux := http.NewServeMux()
	registerHealthRoutes(mux, c)

	var bodies []string
	for _, path := range []string{"/health", "/ready", "/health", "/ready"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		bodies = append(bodies, rec.Body.String())
	}

	if n := calls.Load(); n != 1 {
		t.Errorf("check ran %d times, want once within the cache TTL", n)
	}
	for i, b := range bodies {
		if b != bodies[0] {
			t.Errorf("answer %d = %s, want the same answer as the first: %s", i, b, bodies[0])
		}
	}
}

// fakeWait drives a databaseWait with a scripted health sequence and a fake clock that
// advances by each requested delay.
type fakeWait struct {
	healthy []bool
	calls   int
	clock   time.Time
	delays  []time.Duration
	logs    bytes.Buffer
}

func (f *fakeWait) newWait(wait time.Duration, stop <-chan os.Signal) *databaseWait {
	f.clock = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	w := newDatabaseWait(func() health.Result {
		ok := false
		if f.calls < len(f.healthy) {
			ok = f.healthy[f.calls]
		}
		f.calls++
		return databaseResult(ok)
	}, wait, stop, slog.New(slog.NewTextHandler(&f.logs, nil)))
	w.now = func() time.Time { return f.clock }
	w.after = func(d time.Duration) <-chan time.Time {
		f.delays = append(f.delays, d)
		f.clock = f.clock.Add(d)
		ch := make(chan time.Time, 1)
		ch <- f.clock
		return ch
	}
	return w
}

// databaseResult is a health result whose database check is up or down, with the
// startup check always down, as during a real startup wait.
func databaseResult(up bool) health.Result {
	db := health.CheckResult{Status: health.StatusDown}
	if up {
		db = health.CheckResult{Status: health.StatusUp}
	}
	return health.Result{Checks: map[string]health.CheckResult{
		"database": db,
		"startup":  {Status: health.StatusDown, Error: "starting"},
	}}
}

func TestStartupCheck(t *testing.T) {
	started := new(atomic.Bool)
	check := newStartupCheck(started)

	if err := check(context.Background()); !errors.Is(err, errStarting) {
		t.Fatalf("before start: %v, want errStarting", err)
	}
	started.Store(true)
	if err := check(context.Background()); err != nil {
		t.Fatalf("after start: %v, want nil", err)
	}
}

func TestDatabaseWaitHealthyAtOnce(t *testing.T) {
	f := &fakeWait{healthy: []bool{true}}

	if err := f.newWait(5*time.Minute, nil).run(); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	if len(f.delays) != 0 || f.logs.Len() != 0 {
		t.Fatalf("delays = %v, logs = %q; want no wait and no log line", f.delays, f.logs.String())
	}
}

func TestDatabaseWaitRetriesWithBackoff(t *testing.T) {
	f := &fakeWait{healthy: []bool{false, false, false, true}}

	if err := f.newWait(5*time.Minute, nil).run(); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}
	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}; !reflect.DeepEqual(f.delays, want) {
		t.Fatalf("delays = %v, want %v", f.delays, want)
	}
	if !strings.Contains(f.logs.String(), `msg="waiting for the database before completing startup" startup_wait=5m0s`) {
		t.Fatalf("missing the wait line: %q", f.logs.String())
	}
}

func TestDatabaseWaitExpires(t *testing.T) {
	f := &fakeWait{}

	err := f.newWait(time.Minute, nil).run()

	if !errors.Is(err, errStartupWaitExpired) {
		t.Fatalf("run() = %v, want errStartupWaitExpired", err)
	}
	s := time.Second
	want := []time.Duration{s, 2 * s, 4 * s, 8 * s, 10 * s, 10 * s, 10 * s, 10 * s, 5 * s}
	if !reflect.DeepEqual(f.delays, want) {
		t.Fatalf("delays = %v, want %v (doubling, capped, then the remainder)", f.delays, want)
	}
	if f.calls != len(want)+1 {
		t.Fatalf("health evaluated %d times, want %d (once more after the last delay)", f.calls, len(want)+1)
	}
	if !strings.Contains(f.logs.String(), `level=ERROR msg="database not reachable within the startup wait" startup_wait=1m0s`) {
		t.Fatalf("missing the expiry line: %q", f.logs.String())
	}
}

func TestDatabaseWaitStopsOnSignal(t *testing.T) {
	f := &fakeWait{}
	stop := make(chan os.Signal, 1)
	stop <- syscall.SIGTERM
	w := f.newWait(time.Minute, stop)
	w.after = func(time.Duration) <-chan time.Time { return nil } // never fires

	if err := w.run(); !errors.Is(err, ErrStartupInterrupted) {
		t.Fatalf("run() = %v, want ErrStartupInterrupted", err)
	}
}

// A shutdown signal that arrives while a successful check runs stops startup, instead of
// waiting until the whole server has started.
func TestDatabaseWaitStopsOnSignalDuringASuccessfulCheck(t *testing.T) {
	stop := make(chan os.Signal, 1)
	f := &fakeWait{healthy: []bool{true}}
	w := f.newWait(time.Minute, stop)
	evaluate := w.evaluate
	w.evaluate = func() health.Result {
		stop <- syscall.SIGTERM
		return evaluate()
	}

	if err := w.run(); !errors.Is(err, ErrStartupInterrupted) {
		t.Fatalf("run() = %v, want ErrStartupInterrupted", err)
	}
}

func TestDatabaseWaitUsesRealClock(t *testing.T) {
	w := newDatabaseWait(func() health.Result { return health.Result{} }, 30*time.Millisecond, nil, discardLogger())

	start := time.Now()
	err := w.run()

	if !errors.Is(err, errStartupWaitExpired) {
		t.Fatalf("run() = %v, want errStartupWaitExpired", err)
	}
	if elapsed := time.Since(start); elapsed < 30*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("wait took %v, want about 30ms", elapsed)
	}
}

// servingConfig returns a configuration for startServing with a plain-HTTP listener on
// a free port and the given database.
func servingConfig(t *testing.T, db config.Database) *config.Server {
	t.Helper()
	cfg := &config.Server{Database: db}
	cfg.Listeners = httpOnly(freePort(t))
	// The refresh interval startServing starts the health checker with: short, so a
	// change shows quickly, without running the checks back to back.
	cfg.Health = config.Health{CacheTTL: 20 * time.Millisecond, Database: testDatabaseSettings()}
	cfg.Health.Database.CheckTimeout = 100 * time.Millisecond
	return cfg
}

func sqliteDatabase(t *testing.T) config.Database {
	return config.Database{Driver: "sqlite3", Path: filepath.Join(t.TempDir(), "platform.db")}
}

// unreachablePostgres points at a local port nothing listens on.
func unreachablePostgres(t *testing.T) config.Database {
	return config.Database{Driver: "postgres", Host: "127.0.0.1", Port: freePort(t), Name: "platform",
		User: "user", SSLMode: "disable", MaxOpenConns: 2, MaxIdleConns: 1}
}

func assertPortReleased(t *testing.T, port int) {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		t.Fatalf("port %d is still bound: %v", port, err)
	}
	ln.Close()
}

func TestStartServingWithReachableDatabase(t *testing.T) {
	cfg := servingConfig(t, sqliteDatabase(t))
	// A result cached during the wait, with startup down, must not outlive the startup phase.
	cfg.Health.CacheTTL = time.Minute

	sv, err := testServer().startServing(cfg)
	if err != nil {
		t.Fatalf("startServing: %v", err)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", cfg.Listeners.HTTP.Port)

	resp, err := http.Get(base + "/health")
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), `"database":{"status":"up"}`) ||
		!strings.Contains(string(body), `"startup":{"status":"down","error":"starting"`) {
		t.Errorf("/health before the full API serves = %d %s, want 503 with database up and startup down",
			resp.StatusCode, body)
	}
	resp, err = http.Get(base + "/ready")
	if err != nil {
		t.Fatalf("GET /ready: %v", err)
	}
	ready, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(ready), `"startup":{"status":"down","error":"starting"`) {
		t.Errorf("/ready before the full API serves = %d %s, want 503 with startup down", resp.StatusCode, ready)
	}
	sv.markStarted()
	for _, path := range []string{"/health", "/ready"} {
		if body := getBody(t, http.DefaultClient, base+path); !strings.Contains(body, `"status":"ok"`) ||
			!strings.Contains(body, `"startup":{"status":"up"}`) {
			t.Errorf("%s once started = %s, want ok with startup up", path, body)
		}
	}
	if body := getBody(t, http.DefaultClient, base+"/api/internal/v1/gateways"); !strings.Contains(body, "SERVICE_UNAVAILABLE") {
		t.Errorf("other paths before the full server takes over = %s, want 503 SERVICE_UNAVAILABLE", body)
	}
	if err := sv.db.Ping(); err != nil {
		t.Errorf("database pool not usable: %v", err)
	}

	sv.release()
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
	if err := sv.db.Ping(); err == nil {
		t.Error("database pool still open after release")
	}
}

func TestStartServingRejectsInvalidAllowedClients(t *testing.T) {
	cfg := servingConfig(t, sqliteDatabase(t))
	cfg.Health.AllowedClients = []string{"*", "127.0.0.1"}

	_, err := testServer().startServing(cfg)

	if err == nil || err.Error() != `platform_api.health.allowed_clients: "*" cannot be combined with other entries` {
		t.Fatalf("startServing = %v, want the allowed_clients error", err)
	}
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
}

func TestHealthCheckerServesOnlyAllowedClients(t *testing.T) {
	cfg := servingConfig(t, sqliteDatabase(t))
	cfg.Health.AllowedClients = []string{"127.0.0.1", "::1"}
	// Not started and not cached, so every served request runs the checks.
	cfg.Health.CacheTTL = time.Nanosecond
	checker, err := newHealthChecker(cfg, discardLogger())
	if err != nil {
		t.Fatalf("newHealthChecker: %v", err)
	}
	var calls atomic.Int32
	checker.Register("database", func(context.Context) error {
		calls.Add(1)
		return nil
	})
	full := http.NewServeMux()
	registerHealthRoutes(full, checker)
	serve := func(h http.Handler, path, remoteAddr string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = remoteAddr
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, h := range []http.Handler{newStartupHandler(checker), full} {
		for _, path := range []string{"/health", "/ready"} {
			rec := serve(h, path, "203.0.113.9:51000")
			if rec.Code != http.StatusForbidden || rec.Body.String() != `{"status":"forbidden"}` {
				t.Errorf("GET %s from outside the allowed set: got %d %s, want 403 forbidden", path, rec.Code, rec.Body.String())
			}
			if rec := serve(h, path, "127.0.0.1:51000"); rec.Code != http.StatusOK {
				t.Errorf("GET %s from loopback: got %d %s, want 200", path, rec.Code, rec.Body.String())
			}
		}
	}
	if n := calls.Load(); n != 4 {
		t.Errorf("check ran %d times, want only for the 4 allowed requests", n)
	}
}

func TestStartupWaitLogsDatabaseFailureOnce(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	cfg := servingConfig(t, sqliteDatabase(t))
	// Not started and not cached, so every poll of the wait runs the checks.
	cfg.Health.CacheTTL = time.Nanosecond
	checker, err := newHealthChecker(cfg, logger)
	if err != nil {
		t.Fatalf("newHealthChecker: %v", err)
	}
	checker.RegisterUnlogged("startup", newStartupCheck(new(atomic.Bool)))
	failures := 3
	checker.Register("database", newDatabaseCheck(pingFunc(func(context.Context) error {
		if failures > 0 {
			failures--
			return errors.New("connection refused")
		}
		return nil
	}), nil, cfg.Health.Database, time.Now))
	w := newDatabaseWait(checker.Evaluate, time.Minute, nil, logger)
	w.after = func(time.Duration) <-chan time.Time {
		ch := make(chan time.Time, 1)
		ch <- time.Now()
		return ch
	}

	if err := w.run(); err != nil {
		t.Fatalf("run() = %v, want nil", err)
	}

	out := logs.String()
	if n := strings.Count(out, `msg="health check failed" check=database`); n != 1 {
		t.Errorf("logged %d failure lines, want 1:\n%s", n, out)
	}
	if n := strings.Count(out, `msg="health check recovered" check=database`); n != 1 {
		t.Errorf("logged %d recovery lines, want 1:\n%s", n, out)
	}
	if strings.Contains(out, "check=startup") {
		t.Errorf("the startup check was logged:\n%s", out)
	}
}

func TestStartServingGivesUpAfterStartupWait(t *testing.T) {
	cfg := servingConfig(t, unreachablePostgres(t))
	cfg.Health.Database.StartupWait = 300 * time.Millisecond

	start := time.Now()
	_, err := testServer().startServing(cfg)

	if !errors.Is(err, errStartupWaitExpired) {
		t.Fatalf("startServing = %v, want errStartupWaitExpired", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("gave up after %v, want about the startup wait", elapsed)
	}
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
}

func TestStartServingAnswersHealthWhileWaiting(t *testing.T) {
	cfg := servingConfig(t, unreachablePostgres(t))
	cfg.Health.Database.StartupWait = 3 * time.Second
	done := make(chan error, 1)
	go func() {
		_, err := testServer().startServing(cfg)
		done <- err
	}()

	url := fmt.Sprintf("http://127.0.0.1:%d/health", cfg.Listeners.HTTP.Port)
	var resp *http.Response
	deadline := time.Now().Add(2 * time.Second)
	for {
		var err error
		if resp, err = http.Get(url); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("health endpoint not reachable during the startup wait: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()

	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), `"database":{"status":"down"`) {
		t.Errorf("during the wait: got %d %s, want 503 with database down", resp.StatusCode, body)
	}
	if resp, err := http.Get(strings.TrimSuffix(url, "/health") + "/ready"); err != nil {
		t.Errorf("GET /ready during the wait: %v", err)
	} else {
		ready, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(ready), `"startup":{"status":"down","error":"starting"`) {
			t.Errorf("/ready during the wait: got %d %s, want 503 with startup down", resp.StatusCode, ready)
		}
	}
	if err := <-done; !errors.Is(err, errStartupWaitExpired) {
		t.Fatalf("startServing = %v, want errStartupWaitExpired", err)
	}
}

func TestStartServingStopsOnSignalDuringWait(t *testing.T) {
	cfg := servingConfig(t, unreachablePostgres(t))
	done := make(chan error, 1)
	go func() {
		_, err := testServer().startServing(cfg)
		done <- err
	}()

	// The listeners are bound after the signal handler is installed, so once they
	// answer the signal is caught by startup rather than ending the test process.
	addr := fmt.Sprintf("127.0.0.1:%d", cfg.Listeners.HTTP.Port)
	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("listener never came up: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}

	select {
	case err := <-done:
		if !errors.Is(err, ErrStartupInterrupted) {
			t.Fatalf("startServing = %v, want ErrStartupInterrupted", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("startup did not stop on the shutdown signal")
	}
	assertPortReleased(t, cfg.Listeners.HTTP.Port)
}

func TestStartServingFailsFast(t *testing.T) {
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer busy.Close()

	tests := []struct {
		name   string
		mutate func(cfg *config.Server)
	}{
		{"unsupported database driver", func(cfg *config.Server) { cfg.Database.Driver = "oracle" }},
		{"no listener enabled", func(cfg *config.Server) { cfg.Listeners.HTTP.Enabled = false }},
		{"port in use", func(cfg *config.Server) { cfg.Listeners.HTTP.Port = busy.Addr().(*net.TCPAddr).Port }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := servingConfig(t, sqliteDatabase(t))
			tt.mutate(cfg)

			start := time.Now()
			if _, err := testServer().startServing(cfg); err == nil {
				t.Fatal("startServing succeeded, want an error")
			}
			if elapsed := time.Since(start); elapsed > time.Second {
				t.Errorf("failed after %v, want an immediate failure without waiting", elapsed)
			}
		})
	}
}

func TestWaitForStop(t *testing.T) {
	newServer := func() *Server {
		s := testServer()
		s.listeners = &listenerSet{errs: make(chan error, 1)}
		s.quit = make(chan os.Signal, 1)
		return s
	}

	s := newServer()
	s.quit <- syscall.SIGTERM
	if err := s.waitForStop(); err != nil {
		t.Errorf("on a signal: err = %v, want nil", err)
	}

	s = newServer()
	s.listeners.errs <- http.ErrServerClosed
	if err := s.waitForStop(); err != nil {
		t.Errorf("on a graceful close: err = %v, want nil", err)
	}

	s = newServer()
	failure := errors.New("listener failed")
	s.listeners.errs <- failure
	if err := s.waitForStop(); !errors.Is(err, failure) {
		t.Errorf("on a listener failure: err = %v, want %v", err, failure)
	}
}

// The wait logs the driver's cause at WARN when it starts and again only when the cause
// changes, and at ERROR with the cause when the wait expires, so an operator sees why
// without debug logging.
func TestDatabaseWaitLogsTheCause(t *testing.T) {
	f := &fakeWait{}
	w := f.newWait(10*time.Second, nil)
	refused := fmt.Errorf("%w: dial tcp 10.0.0.5:5432: connect: connection refused", errDatabaseUnreachable)
	causes := []error{refused, refused, context.DeadlineExceeded, context.DeadlineExceeded}
	w.cause = func() error {
		if i := f.calls - 1; i < len(causes) {
			return causes[i]
		}
		return causes[len(causes)-1]
	}

	if err := w.run(); !errors.Is(err, errStartupWaitExpired) {
		t.Fatalf("run = %v, want errStartupWaitExpired", err)
	}
	logs := f.logs.String()
	for _, want := range []string{
		`level=WARN msg="waiting for the database before completing startup" startup_wait=10s cause="database unreachable: dial tcp 10.0.0.5:5432: connect: connection refused"`,
		`level=WARN msg="database still not reachable" cause="database ping timed out"`,
		`level=ERROR msg="database not reachable within the startup wait" startup_wait=10s cause="database ping timed out"`,
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs lack %s:\n%s", want, logs)
		}
	}
	if n := strings.Count(logs, "connection refused\"\n"); n != 1 {
		t.Errorf("the same cause logged %d times, want once:\n%s", n, logs)
	}
	if n := strings.Count(logs, `msg="database still not reachable"`); n != 1 {
		t.Errorf("cause changes logged %d times, want once:\n%s", n, logs)
	}
}

// A cause retrying cannot fix ends the wait at once, with the cause at ERROR.
func TestDatabaseWaitFailsFastWhenTheDatabaseRejectsTheConnection(t *testing.T) {
	authFailed := &pgconn.PgError{Severity: "FATAL", Code: "28P01",
		Message: `password authentication failed for user "platform"`}
	for name, firstFatal := range map[string]int{"at once": 0, "after a retry": 1} {
		t.Run(name, func(t *testing.T) {
			f := &fakeWait{}
			w := f.newWait(time.Minute, nil)
			w.cause = func() error {
				if f.calls-1 < firstFatal {
					return fmt.Errorf("%w: connection refused", errDatabaseUnreachable)
				}
				return fmt.Errorf("%w: %w", errDatabaseUnreachable, authFailed)
			}

			if err := w.run(); !errors.Is(err, errStartupDatabaseRejected) {
				t.Fatalf("run = %v, want errStartupDatabaseRejected", err)
			}
			if f.calls != firstFatal+1 {
				t.Errorf("checks = %d, want %d: no retry after the rejection", f.calls, firstFatal+1)
			}
			logs := f.logs.String()
			if !strings.Contains(logs, `level=ERROR msg="database rejected the connection; check the database settings"`) ||
				!strings.Contains(logs, "password authentication failed for user") {
				t.Errorf("logs lack the rejection and its cause:\n%s", logs)
			}
		})
	}
}

func TestRedactDatabaseCause(t *testing.T) {
	for in, want := range map[string]string{
		`cannot parse "host=db password=s3cret user=gw"`:          `cannot parse "host=db password=xxxxx user=gw"`,
		`cannot parse "server=db;user id=sa;Password='a b';"`:     `cannot parse "server=db;user id=sa;Password=xxxxx;"`,
		`dial postgres://gw:s3cret@db:5432/gw failed`:             `dial postgres://gw:xxxxx@db:5432/gw failed`,
		`sqlserver://sa:p%40ss@db:1433?database=gw: login failed`: `sqlserver://sa:xxxxx@db:1433?database=gw: login failed`,
		`password = 'ab\'secret' connect_timeout=invalid`:         `password = xxxxx connect_timeout=invalid`,
		`host=db password="ab\"secret" user=gw`:                   `host=db password=xxxxx user=gw`,
		`server=db;Password='a''secret';user id=sa`:               `server=db;Password=xxxxx;user id=sa`,
		`server=db;Password={a;b}}secret};user id=sa`:             `server=db;Password=xxxxx;user id=sa`,
		`password authentication failed for user "gw" (28P01)`:    `password authentication failed for user "gw" (28P01)`,
		`dial tcp 10.0.0.5:5432: connect: connection refused`:     `dial tcp 10.0.0.5:5432: connect: connection refused`,
	} {
		if got := redactDatabaseCause(in); got != want {
			t.Errorf("redactDatabaseCause(%q) = %q, want %q", in, got, want)
		}
	}
}

// A config built in code without health settings (platform.WithConfig) starts with the
// health defaults instead of a database check that has no time to answer and a startup
// wait of zero; out-of-range values are still rejected.
func TestValidateServerConfigAppliesHealthDefaults(t *testing.T) {
	cfg := &config.Server{}
	if err := validateServerConfig(cfg); err != nil {
		t.Fatalf("validateServerConfig() = %v, want nil", err)
	}
	if got := cfg.Health.Database.CheckTimeout; got != 2*time.Second {
		t.Errorf("check_timeout = %s, want the 2s default", got)
	}
	if got := cfg.Health.Database.StartupWait; got != 5*time.Minute {
		t.Errorf("startup_wait = %s, want the 5m default", got)
	}

	cfg = &config.Server{}
	cfg.Health.Database.FailureWindow = 8760 * time.Hour
	if err := validateServerConfig(cfg); err == nil || !strings.Contains(err.Error(), "failure_window") {
		t.Fatalf("validateServerConfig() = %v, want a failure_window error", err)
	}
}

// A config built in code (platform.WithConfig) gets the loader's feature-usage
// limits, so an oversized queue is rejected before the reporter is built.
func TestValidateServerConfigAppliesFeatureUsageLimits(t *testing.T) {
	cfg := &config.Server{}
	cfg.FeatureUsage = config.FeatureUsage{
		Enabled:        true,
		CollectorURL:   "http://collector.example",
		Token:          config.FeatureUsageToken{TokenURL: "http://idp.example/token", ClientID: "id", ClientSecret: "s3cr3t-value"},
		QueueSize:      1 << 30,
		Workers:        2,
		RequestTimeout: time.Second,
		MaxAttempts:    3,
		OverallTimeout: 10 * time.Second,
	}
	err := validateServerConfig(cfg)
	if err == nil || !strings.Contains(err.Error(), "feature_usage.queue_size") {
		t.Fatalf("validateServerConfig() = %v, want a feature_usage.queue_size error", err)
	}
	if strings.Contains(err.Error(), "s3cr3t-value") {
		t.Error("the validation error must not echo the client secret")
	}

	// Left off, the section is not checked.
	if err := validateServerConfig(&config.Server{}); err != nil {
		t.Fatalf("validateServerConfig() with reporting off = %v, want nil", err)
	}
}

// The reporter's flush never takes more than half of what is left of the
// shutdown deadline, so the plugins after it keep a usable context.
func TestFeatureUsageShutdownBudget(t *testing.T) {
	for name, tc := range map[string]struct {
		remaining time.Duration
		max       time.Duration
	}{
		"plenty of time left":   {10 * time.Second, featureUsageShutdownTimeout},
		"less than 2x the cap":  {4 * time.Second, 2 * time.Second},
		"almost nothing left":   {100 * time.Millisecond, 50 * time.Millisecond},
		"deadline already past": {-time.Second, 0},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), tc.remaining)
			defer cancel()
			got := featureUsageShutdownBudget(ctx)
			if got > tc.max || (tc.remaining > 0 && got <= 0) {
				t.Errorf("budget = %s with %s left, want at most %s and positive", got, tc.remaining, tc.max)
			}
			if deadline, _ := ctx.Deadline(); tc.remaining > 0 && got > time.Until(deadline)/2+time.Millisecond {
				t.Errorf("budget %s leaves the plugins less than half of what is left", got)
			}
		})
	}
	if got := featureUsageShutdownBudget(context.Background()); got != featureUsageShutdownTimeout {
		t.Errorf("budget without a deadline = %s, want %s", got, featureUsageShutdownTimeout)
	}
}
