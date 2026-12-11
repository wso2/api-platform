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
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/database"
	"github.com/wso2/api-platform/platform-api/internal/database/observe"
	"github.com/wso2/api-platform/platform-api/internal/health"
)

const (
	// startupRetryInitial is the delay before the database is checked again during the
	// startup wait; it doubles after every failed check up to startupRetryMax.
	startupRetryInitial = time.Second
	// startupRetryMax caps the delay between database checks during the startup wait,
	// which bounds how long readiness lags behind the database coming back.
	startupRetryMax = 10 * time.Second
)

// ErrStartupInterrupted is returned when a shutdown signal arrives while startup is
// still waiting for the database. It is a clean stop, not a failure.
var ErrStartupInterrupted = errors.New("shutdown signal received during startup")

// errStartupWaitExpired is returned when the database is still unreachable at the end
// of the startup wait.
var errStartupWaitExpired = errors.New("database not reachable within the startup wait")

// errStartupDatabaseRejected is returned when the database answers during the startup
// wait but rejects the connection in a way retrying cannot fix, such as wrong
// credentials or a database that does not exist.
var errStartupDatabaseRejected = errors.New("database rejected the connection; check the database settings")

// errStarting is the startup check's reason until the full API serves.
var errStarting = health.Reason("starting")

// serving is what startup acquires before the full server is built: the health
// checker and its background refresher, the database pool, the bound listeners, the
// channel that receives shutdown signals, and the flag that ends the health check's
// startup phase.
type serving struct {
	health *health.Checker
	// stopHealth stops the health checker's background refresher and waits for it to
	// exit; nil until the refresher has started.
	stopHealth func()
	db         *database.DB
	listeners  *listenerSet
	quit       chan os.Signal
	// started is set once the full API serves on the listeners; until then the startup
	// check keeps health down.
	started *atomic.Bool
}

// startServing opens the database pool, starts the health checker's background
// refresher, binds the listeners and waits for the database to answer. The listeners are
// bound before the wait, so health probes get a real answer (503) while it lasts instead
// of a refused connection; every other request gets 503 until the full server takes
// over. Probes read the refresher's latest result, so none waits on the database. Health
// stays down, through the startup check, until the caller sets started. On any failure,
// everything acquired so far is released again.
func (s *Server) startServing(cfg *config.Server) (*serving, error) {
	checker, err := newHealthChecker(cfg, s.logger)
	if err != nil {
		return nil, err
	}
	sv := &serving{health: checker, quit: make(chan os.Signal, 1), started: new(atomic.Bool)}
	sv.health.RegisterUnlogged("startup", newStartupCheck(sv.started))
	// Shutdown signals are caught from here on, so one arriving during the wait stops
	// startup cleanly; Start keeps receiving them afterwards.
	signal.Notify(sv.quit, syscall.SIGINT, syscall.SIGTERM)

	started := false
	defer func() {
		if !started {
			sv.release()
		}
	}()

	// Opening the pool does not connect; whether the database answers is decided by
	// the health check.
	window := observe.NewWindow(cfg.Health.Database.FailureWindow, nil)
	db, err := database.Open(&cfg.Database, window, s.logger)
	if err != nil {
		s.logger.Error("Failed to open database", "error", err)
		return nil, err
	}
	sv.db = db
	dbCheck := buildDatabaseCheck(db, db.Window(), cfg.Health.Database, time.Now)
	sv.health.Register("database", dbCheck.check, health.WithTimeout(cfg.Health.Database.CheckTimeout))
	// From here on the checks run in the background, every cache_ttl at most, and
	// probes only read the latest result.
	sv.stopHealth, err = sv.health.Start(context.Background(), cfg.Health.CacheTTL)
	if err != nil {
		return nil, err
	}

	tlsConfig, err := s.preflightListeners(cfg.Listeners)
	if err != nil {
		return nil, err
	}
	sv.listeners, err = bindListeners(cfg.Listeners, cfg.Listeners.Timeouts, tlsConfig,
		newStartupHandler(sv.health), s.logger)
	if err != nil {
		s.logger.Error("Failed to start listeners", "error", err)
		return nil, err
	}

	// Each poll of the wait takes a run of the checks that started after it, so the wait
	// sees the database come up at once instead of a result from before its last retry.
	wait := newDatabaseWait(sv.health.Refresh, cfg.Health.Database.StartupWait, sv.quit, s.logger)
	wait.refresh = dbCheck.forget
	wait.cause = dbCheck.lastPingError
	if err := wait.run(); err != nil {
		if errors.Is(err, ErrStartupInterrupted) {
			s.logger.Info("Received shutdown signal during startup")
		}
		return nil, err
	}
	if err := db.VerifyConnection(context.Background()); err != nil {
		s.logger.Error("Failed to verify database connection", "error", err)
		return nil, err
	}

	started = true
	return sv, nil
}

// markStarted ends the health check's startup phase. It also refreshes the checker's
// result before returning: the one taken during the startup wait reports startup as
// down, and would otherwise be served for up to the refresh interval.
func (sv *serving) markStarted() {
	sv.started.Store(true)
	sv.health.Refresh()
}

// release stops everything startServing acquired, for a startup that fails after it.
func (sv *serving) release() {
	signal.Stop(sv.quit)
	if sv.listeners != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		sv.listeners.shutdown(shutdownCtx)
	}
	if sv.stopHealth != nil {
		sv.stopHealth()
	}
	if sv.db != nil {
		_ = sv.db.Close()
	}
}

// registerHealthRoutes serves the health answer on the full API mux: /health for
// liveness and /ready for readiness. Both come from the same checker, so one evaluation
// answers both and they always agree.
func registerHealthRoutes(mux *http.ServeMux, checker *health.Checker) {
	h := checker.Handler()
	mux.Handle("GET /health", h)
	mux.Handle("GET /ready", h)
}

// newStartupCheck reports the platform as starting until started is set. It is
// registered unlogged: it fails on every start, so its failure is not news.
func newStartupCheck(started *atomic.Bool) health.CheckFunc {
	return func(context.Context) error {
		if started.Load() {
			return nil
		}
		return errStarting
	}
}

// newHealthChecker builds the checker behind /health and /ready. Check failures and
// recoveries are logged to the main log, and the answer is served only to the
// configured allowed clients.
func newHealthChecker(cfg *config.Server, slogger *slog.Logger) (*health.Checker, error) {
	allowed, err := health.ParseAllowedClients("platform_api.health", cfg.Health.AllowedClients)
	if err != nil {
		return nil, err
	}
	return health.NewChecker(health.Options{
		HealthyStatus:  "ok",
		CacheTTL:       cfg.Health.CacheTTL,
		Logger:         slogger,
		DebugLogger:    slogger,
		AllowedClients: allowed,
	}), nil
}

// waitForStop blocks until a listener fails or a shutdown signal arrives. It returns
// the listener's error, or nil for a signal.
func (s *Server) waitForStop() error {
	select {
	case err := <-s.listeners.errs:
		// A graceful Shutdown surfaces http.ErrServerClosed on the listener
		// goroutine; that is a clean exit, not a startup failure.
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case sig := <-s.quit:
		s.logger.Info("Received shutdown signal", "signal", sig)
		return nil
	}
}

// preflightListeners validates the listener configuration and builds the TLS config
// before anything is bound, so a misconfiguration fails startup at once.
func (s *Server) preflightListeners(listeners config.ServerListeners) (*tls.Config, error) {
	httpCfg := listeners.HTTP
	httpsCfg := listeners.HTTPS
	if !httpCfg.Enabled && !httpsCfg.Enabled {
		s.logger.Error("No listeners enabled")
		return nil, fmt.Errorf("no listeners enabled: set server.http.enabled=true and/or server.https.enabled=true in config")
	}
	if httpCfg.Enabled && (httpCfg.Port <= 0 || httpCfg.Port > 65535) {
		return nil, fmt.Errorf("HTTP listener enabled but server.http.port is invalid (got %d)", httpCfg.Port)
	}
	if !httpsCfg.Enabled {
		return nil, nil
	}
	if httpsCfg.Port <= 0 || httpsCfg.Port > 65535 {
		return nil, fmt.Errorf("HTTPS listener enabled but server.https.port is invalid (got %d)", httpsCfg.Port)
	}
	return s.buildTLSConfig(httpsCfg)
}

// listenerSet is the running HTTP and HTTPS listeners. Every listener serves whichever
// handler was set last, so the same ports can answer during startup and then switch
// to the full API without being rebound.
type listenerSet struct {
	logger  *slog.Logger
	handler atomic.Pointer[http.Handler]
	// maxBodyBytes caps every request body; 0 leaves bodies uncapped.
	maxBodyBytes int64
	servers      []*http.Server
	addrs        []net.Addr
	// errs receives what each listener's Serve returns; it is buffered for every
	// listener so a failing listener never blocks.
	errs chan error
}

// bindListeners binds every enabled listener and starts serving handler on it. The
// plain-HTTP and TLS listeners are independent: either or both may run, each on its own
// port, mirroring the gateway router's http/https listener split. Binding happens before
// this returns, so a port that is already in use fails here rather than later from a
// background goroutine.
//
// timeouts bounds connection lifetime on both listeners so a slow or idle peer cannot
// hold one open indefinitely (Slowloris). It is validated at config load.
func bindListeners(listeners config.ServerListeners, timeouts config.Timeouts, tlsConfig *tls.Config,
	handler http.Handler, logger *slog.Logger) (*listenerSet, error) {
	ls := &listenerSet{logger: logger, maxBodyBytes: listeners.MaxRequestBodyBytes}
	ls.useHandler(handler)

	type binding struct {
		ln   net.Listener
		srv  *http.Server
		tls  bool
		name string
	}
	var bindings []binding
	closeAll := func() {
		for _, b := range bindings {
			_ = b.ln.Close()
		}
	}
	bind := func(port int, useTLS bool, name string) error {
		ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err != nil {
			return fmt.Errorf("failed to bind the %s listener on port %d: %w", name, port, err)
		}
		srv := &http.Server{
			Addr:              ":" + strconv.Itoa(port),
			Handler:           ls,
			ReadHeaderTimeout: timeouts.ReadHeader,
			ReadTimeout:       timeouts.Read,
			WriteTimeout:      timeouts.Write,
			IdleTimeout:       timeouts.Idle,
		}
		if useTLS {
			srv.TLSConfig = tlsConfig
		}
		bindings = append(bindings, binding{ln: ln, srv: srv, tls: useTLS, name: name})
		return nil
	}

	// Plain-HTTP listener.
	if listeners.HTTP.Enabled {
		// Plain HTTP is only safe when something upstream terminates TLS, or for
		// internal traffic. Say so loudly.
		logger.Warn("Plain-HTTP listener is enabled (server.http.enabled=true); " +
			"terminate TLS at an ingress or service-mesh sidecar and never expose this listener " +
			"directly to untrusted networks.")
		if err := bind(listeners.HTTP.Port, false, "HTTP"); err != nil {
			closeAll()
			return nil, err
		}
	}
	// TLS listener.
	if listeners.HTTPS.Enabled {
		if err := bind(listeners.HTTPS.Port, true, "HTTPS"); err != nil {
			closeAll()
			return nil, err
		}
	}

	ls.errs = make(chan error, len(bindings))
	for _, b := range bindings {
		port := strconv.Itoa(b.ln.Addr().(*net.TCPAddr).Port)
		ls.servers = append(ls.servers, b.srv)
		ls.addrs = append(ls.addrs, b.ln.Addr())
		if b.tls {
			logger.Info("Starting HTTPS listener", "address", "https://localhost:"+port)
			go func(srv *http.Server, ln net.Listener) {
				ls.errs <- srv.ServeTLS(ln, "", "")
			}(b.srv, b.ln)
		} else {
			logger.Info("Starting HTTP listener", "address", "http://localhost:"+port)
			go func(srv *http.Server, ln net.Listener) {
				ls.errs <- srv.Serve(ln)
			}(b.srv, b.ln)
		}
	}
	return ls, nil
}

// ServeHTTP passes the request to the current handler, with its body capped.
func (ls *listenerSet) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if ls.maxBodyBytes > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, ls.maxBodyBytes)
	}
	(*ls.handler.Load()).ServeHTTP(w, r)
}

// useHandler switches every listener to h. Requests already being served finish on
// the handler they started with.
func (ls *listenerSet) useHandler(h http.Handler) {
	ls.handler.Store(&h)
}

// shutdown gracefully stops every listener, waiting for in-flight requests until ctx
// ends.
func (ls *listenerSet) shutdown(ctx context.Context) {
	for _, srv := range ls.servers {
		if err := srv.Shutdown(ctx); err != nil {
			ls.logger.Error("HTTP server shutdown error", "addr", srv.Addr, "error", err)
		}
	}
}

// newStartupHandler is what the listeners serve while startup waits for the database:
// the health answer on /health and /ready, and 503 for everything else, so no request
// is served as if the platform were ready.
func newStartupHandler(checker *health.Checker) http.Handler {
	mux := http.NewServeMux()
	h := checker.Handler()
	mux.Handle("/health", h)
	mux.Handle("/ready", h)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		apperror.WriteHTTP(w, apperror.ServiceUnavailable.New(), "")
	})
	return mux
}

// databaseWait waits at startup for the database health check to pass, retrying with
// backoff, for at most wait. Only the database check counts: the startup check stays
// down until startup has finished, so it cannot be part of the wait.
type databaseWait struct {
	// evaluate returns a health result taken after the call, never one cached from an
	// earlier poll.
	evaluate func() health.Result
	wait     time.Duration
	// stop delivers a shutdown signal; receiving one ends the wait.
	stop   <-chan os.Signal
	logger *slog.Logger
	now    func() time.Time
	after  func(time.Duration) <-chan time.Time
	// refresh, when set, runs before each retry so the retry checks the database
	// afresh instead of reading a still-standing earlier decision.
	refresh func()
	// cause, when set, returns the driver error behind the latest failed check. It is
	// logged, redacted, so an operator sees why the database is not reachable, and it
	// decides whether retrying can help at all.
	cause func() error
	// fatal reports whether a cause is one retrying cannot fix.
	fatal func(error) bool
	// loggedCause is the last cause text logged, so a retry failing the same way adds
	// no log line.
	loggedCause string
}

func newDatabaseWait(evaluate func() health.Result, wait time.Duration, stop <-chan os.Signal,
	logger *slog.Logger) *databaseWait {
	return &databaseWait{
		evaluate: evaluate,
		wait:     wait,
		stop:     stop,
		logger:   logger,
		now:      time.Now,
		after:    time.After,
		fatal:    observe.IsMisconfiguration,
	}
}

// run returns nil once the database is reachable, errStartupWaitExpired when it is
// still unreachable after the wait, errStartupDatabaseRejected as soon as the database
// rejects the connection in a way retrying cannot fix, and ErrStartupInterrupted on a
// shutdown signal. The health checker logs the database check once when it fails and
// once when it recovers; the wait itself logs the driver's cause, redacted, when it
// starts waiting and whenever the cause changes, so the reason the database is not
// reachable is visible without debug logging.
func (w *databaseWait) run() error {
	if w.databaseUp() {
		return w.interrupted()
	}
	if err := w.rejected(); err != nil {
		return err
	}
	w.logger.Warn("waiting for the database before completing startup",
		slog.Duration("startup_wait", w.wait), slog.String("cause", w.noteCause()))

	deadline := w.now().Add(w.wait)
	interval := startupRetryInitial
	for {
		remaining := deadline.Sub(w.now())
		if remaining <= 0 {
			w.logger.Error(errStartupWaitExpired.Error(), slog.Duration("startup_wait", w.wait),
				slog.String("cause", w.causeText()))
			return errStartupWaitExpired
		}
		select {
		case <-w.stop:
			return ErrStartupInterrupted
		case <-w.after(min(interval, remaining)):
		}
		if w.refresh != nil {
			w.refresh()
		}
		if w.databaseUp() {
			return w.interrupted()
		}
		if err := w.rejected(); err != nil {
			return err
		}
		if text := w.causeText(); text != w.loggedCause {
			w.logger.Warn("database still not reachable", slog.String("cause", w.noteCause()))
		}
		interval = min(2*interval, startupRetryMax)
	}
}

// interrupted returns ErrStartupInterrupted when a shutdown signal arrived while the database
// was being checked, so a signal that comes during a successful check stops startup
// instead of waiting until the whole server has started; otherwise nil.
func (w *databaseWait) interrupted() error {
	select {
	case <-w.stop:
		return ErrStartupInterrupted
	default:
		return nil
	}
}

// rejected returns errStartupDatabaseRejected, after logging the cause, when the latest
// failure is one retrying cannot fix.
func (w *databaseWait) rejected() error {
	if w.cause == nil || w.fatal == nil {
		return nil
	}
	if err := w.cause(); err != nil && w.fatal(err) {
		w.logger.Error(errStartupDatabaseRejected.Error(), slog.String("cause", w.causeText()))
		return errStartupDatabaseRejected
	}
	return nil
}

// causeText returns the redacted text of the latest failure's cause, or "unknown".
func (w *databaseWait) causeText() string {
	if w.cause == nil {
		return "unknown"
	}
	err := w.cause()
	if err == nil {
		return "unknown"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "database ping timed out"
	}
	return redactDatabaseCause(err.Error())
}

// noteCause returns causeText and remembers it as logged.
func (w *databaseWait) noteCause() string {
	w.loggedCause = w.causeText()
	return w.loggedCause
}

var (
	// passwordSetting matches a password key-value in a connection string. A quoted
	// value may contain backslash-escaped quotes (libpq) or doubled quotes (SQL Server),
	// and SQL Server also accepts a {braced} value with doubled closing braces; each is
	// matched to its real end so no part of the password is left behind.
	passwordSetting = regexp.MustCompile(`(?i)(password|pwd)(\s*=\s*)('(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.|"")*"|\{(?:[^}]|\}\})*\}|[^\s;]+)`)
	// urlUserinfoPassword matches the password in a URL's userinfo.
	urlUserinfoPassword = regexp.MustCompile(`(://[^:/@\s]*:)[^@\s]*@`)
)

// redactDatabaseCause removes passwords from a driver error, which can echo the
// connection string it failed to use.
func redactDatabaseCause(msg string) string {
	msg = passwordSetting.ReplaceAllString(msg, "${1}${2}xxxxx")
	return urlUserinfoPassword.ReplaceAllString(msg, "${1}xxxxx@")
}

// databaseUp evaluates health and reports whether the database check passed.
func (w *databaseWait) databaseUp() bool {
	return w.evaluate().Checks["database"].Status == health.StatusUp
}
