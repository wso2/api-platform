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
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/wso2/api-platform/common/authenticators"
	commonmodels "github.com/wso2/api-platform/common/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/adminserver"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health/dbcheck"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

const (
	// startupRetryInitial is the delay before the database is checked again during the
	// startup wait; it doubles after every failed check up to startupRetryMax.
	startupRetryInitial = time.Second
	// startupRetryMax caps the delay between database checks during the startup wait,
	// which bounds how long readiness lags behind the database coming back.
	startupRetryMax = 10 * time.Second
)

var (
	// errStartupWaitExpired is returned when the database is still unreachable at the
	// end of the startup wait.
	errStartupWaitExpired = errors.New("database not reachable within the startup wait")
	// errStartupDatabaseRejected is returned when the database answers during the
	// startup wait but rejects the connection in a way retrying cannot fix, such as
	// wrong credentials or a database that does not exist.
	errStartupDatabaseRejected = errors.New("database rejected the connection; check the database settings")
	// errStartupInterrupted is returned when a shutdown signal arrives while startup is
	// still waiting for the database.
	errStartupInterrupted = errors.New("shutdown signal received during startup")
)

// errStarting is the startup check's reason until every server has started.
var errStarting = health.Reason("starting")

// errStopping is the startup check's reason once shutdown has begun.
var errStopping = health.Reason("stopping")

// startupGate keeps health down until the controller has started every server, so a
// probe never sees it healthy while its APIs cannot yet be reached, and again once
// shutdown has begun, so load balancers stop sending it requests while it stops.
type startupGate struct {
	started  atomic.Bool
	stopping atomic.Bool
	// invalidate drops the health checker's cached result. A result cached during the
	// startup phase reports startup as down, and would otherwise outlive it by up to the
	// cache TTL.
	invalidate func()
}

// check is the startup health check. It is registered unlogged: it fails on every
// start, so its failure is not news.
func (g *startupGate) check(context.Context) error {
	if g.stopping.Load() {
		return errStopping
	}
	if g.started.Load() {
		return nil
	}
	return errStarting
}

// markStarted ends the startup phase; health then depends on the other checks alone.
func (g *startupGate) markStarted() {
	g.started.Store(true)
	if g.invalidate != nil {
		g.invalidate()
	}
}

// markStopping reports the controller down from now on, without waiting out the
// health checker's cached result.
func (g *startupGate) markStopping() {
	g.stopping.Store(true)
	if g.invalidate != nil {
		g.invalidate()
	}
}

// newHealthChecker builds the checker behind the admin health endpoints. It reports check
// failures and recoveries to the controller's log, and answers only the clients in
// controller.health.allowed_clients.
func newHealthChecker(cfg *config.Config, log *slog.Logger) (*health.Checker, error) {
	hc := cfg.Controller.Health
	allowed, err := health.ParseAllowedClients("controller.health", hc.AllowedClients)
	if err != nil {
		return nil, err
	}
	return health.NewChecker(health.Options{
		HealthyStatus:  "healthy",
		CacheTTL:       hc.CacheTTL,
		Logger:         log,
		DebugLogger:    log,
		AllowedClients: allowed,
	}), nil
}

// databaseWait waits at startup for the database health check to pass, retrying with
// backoff, for at most wait. Only the database check counts: the startup check stays
// down until startup has finished, so it cannot be part of the wait.
type databaseWait struct {
	evaluate func() health.Result
	wait     time.Duration
	// stop delivers a shutdown signal; receiving one ends the wait.
	stop  <-chan os.Signal
	log   *slog.Logger
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
	// refresh, when set, runs before each retry so the retry pings the database afresh
	// instead of repeating a still-standing earlier decision.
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
	log *slog.Logger) *databaseWait {
	return &databaseWait{
		evaluate: evaluate,
		wait:     wait,
		stop:     stop,
		log:      log,
		now:      time.Now,
		after:    time.After,
		fatal:    observe.IsMisconfiguration,
	}
}

// run returns nil once the database is reachable, errStartupWaitExpired when it is
// still unreachable after the wait, errStartupDatabaseRejected as soon as the database
// rejects the connection in a way retrying cannot fix, and errStartupInterrupted on a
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
	w.log.Warn("waiting for the database before completing startup",
		slog.Duration("startup_wait", w.wait), slog.String("cause", w.noteCause()))

	deadline := w.now().Add(w.wait)
	interval := startupRetryInitial
	for {
		remaining := deadline.Sub(w.now())
		if remaining <= 0 {
			w.log.Error(errStartupWaitExpired.Error(), slog.Duration("startup_wait", w.wait),
				slog.String("cause", w.causeText()))
			return errStartupWaitExpired
		}
		select {
		case <-w.stop:
			return errStartupInterrupted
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
			w.log.Warn("database still not reachable", slog.String("cause", w.noteCause()))
		}
		interval = min(2*interval, startupRetryMax)
	}
}

// interrupted returns errStartupInterrupted when a shutdown signal arrived while the database
// was being checked, so a signal that comes during a successful check stops startup
// instead of waiting until the whole server has started; otherwise nil.
func (w *databaseWait) interrupted() error {
	select {
	case <-w.stop:
		return errStartupInterrupted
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
		w.log.Error(errStartupDatabaseRejected.Error(), slog.String("cause", w.causeText()))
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
	return health.RedactSecrets(err.Error())
}

// noteCause returns causeText and remembers it as logged.
func (w *databaseWait) noteCause() string {
	w.loggedCause = w.causeText()
	return w.loggedCause
}

// databaseUp evaluates health and reports whether the database check passed.
func (w *databaseWait) databaseUp() bool {
	return w.evaluate().Checks["database"].Status == health.StatusUp
}

// serveHealthWhileWaiting registers the database check on db, deciding from the
// operation outcomes recorded in window, and the startup check on gate, starts the
// checker's background refresher, starts the admin server so health is served at once,
// and waits for the database to answer. Health stays down until the caller marks gate
// started. It returns the admin server (nil when disabled) and ok once the database is
// reachable; the caller must then Stop the checker before closing db. When the wait ends
// without the database it has already stopped the checker and released db and the admin
// server, and returns the exit code the controller must stop with.
func serveHealthWhileWaiting(cfg *config.Config, log *slog.Logger, checker *health.Checker,
	db storage.Storage, window *observe.Window, gate *startupGate, authMiddleware func(http.Handler) http.Handler,
	quit <-chan os.Signal) (*adminserver.Server, int, bool) {
	settings := cfg.Controller.Health.Database
	dbCheck := dbcheck.New(db.GetDB(), window, settings, time.Now)
	checker.Register("database", dbCheck.Check, health.WithTimeout(settings.CheckTimeout))
	checker.RegisterUnlogged("startup", gate.check)
	gate.invalidate = checker.Invalidate
	// From here on the checks run on the checker's own goroutine, once per cache_ttl, and
	// probes are answered from its latest result, so a probe never waits on the database.
	if err := checker.Start(context.Background(), cfg.Controller.Health.CacheTTL); err != nil {
		log.Error("Failed to start health checks", slog.Any("error", err))
		return nil, endStartupWithoutDatabase(err, nil, cfg.Controller.Server.ShutdownTimeout, log, db), false
	}
	// Serve health before waiting, so probes get a real answer (503) during the wait
	// instead of a refused connection.
	admin := startAdminServer(cfg, checker.Handler(), authMiddleware, log)
	// Each look at the database waits for a run that began after it asked, so the wait
	// never reads a result from before its previous retry.
	wait := newDatabaseWait(func() health.Result { return checker.EvaluateFresh(context.Background()) },
		settings.StartupWait, quit, log)
	wait.refresh = dbCheck.Forget
	wait.cause = dbCheck.LastPingError
	if err := wait.run(); err != nil {
		checker.Stop()
		return nil, endStartupWithoutDatabase(err, admin, cfg.Controller.Server.ShutdownTimeout, log, db), false
	}
	return admin, 0, true
}

// withManagementHealth answers the management API's health and readiness paths with
// the controller's health handler, ahead of the management middlewares: probes and
// load balancers carry no credentials, and a probe every few seconds would otherwise
// fill the access log and the API metrics. Paths match exactly, as on the admin
// server, so no other path can be mistaken for a probe; everything else goes to next.
func withManagementHealth(next, healthHandler http.Handler) http.Handler {
	healthPath := managementAPIBasePath + "/health"
	readyPath := managementAPIBasePath + "/ready"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == healthPath || r.URL.Path == readyPath {
			healthHandler.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// startAdminServer starts the controller admin server, when enabled, serving the health
// probe at once; its debug endpoints become available once SetAPIServer is called. It
// returns nil when the admin server is disabled.
func startAdminServer(cfg *config.Config, healthHandler http.Handler,
	authMiddleware func(http.Handler) http.Handler, log *slog.Logger) *adminserver.Server {
	// Enable block/mutex profiling sampling when pprof is enabled. These are the
	// only profiles that need explicit rate setup; 0 leaves them disabled. Gated so
	// the sampling overhead is never paid unless pprof is deliberately turned on.
	if cfg.Controller.AdminServer.Pprof.Enabled {
		runtime.SetBlockProfileRate(cfg.Controller.AdminServer.Pprof.BlockProfileRate)
		runtime.SetMutexProfileFraction(cfg.Controller.AdminServer.Pprof.MutexProfileFraction)
	}
	if !cfg.Controller.AdminServer.Enabled {
		return nil
	}

	// Gate the admin/debug server behind the same authentication middleware as
	// the management API, plus a deny-by-default admin-role authorization check.
	// The health probe stays public; every other admin
	// endpoint (config_dump, xds_sync_status, pprof) requires an authenticated
	// caller from controller.auth.basic who also holds the "admin" role.
	// Authentication runs first (outermost) to populate the auth context, then
	// authorization consumes it — the same ordering the management API uses.
	adminAuthz := authenticators.AuthorizationMiddleware(
		commonmodels.AuthConfig{ResourceRoles: adminResourceRoles()}, log)
	adminProtect := func(next http.Handler) http.Handler {
		return authMiddleware(adminAuthz(next))
	}
	server := adminserver.NewServer(&cfg.Controller.AdminServer, healthHandler, adminProtect, log)
	go func() {
		if err := server.Start(); err != nil {
			log.Error("Controller admin server failed", slog.Any("error", err))
			os.Exit(1)
		}
	}()
	return server
}

// endStartupWithoutDatabase releases what startup acquired before the database wait
// ended without the database, and returns the process exit code: 0 when a shutdown
// signal ended the wait, 1 when the wait expired or the database rejected the
// connection.
func endStartupWithoutDatabase(waitErr error, admin *adminserver.Server, shutdownTimeout time.Duration,
	log *slog.Logger, closers ...io.Closer) int {
	interrupted := errors.Is(waitErr, errStartupInterrupted)
	if interrupted {
		log.Info("Received shutdown signal during startup")
	}
	if admin != nil {
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := admin.Stop(ctx); err != nil {
			log.Error("Failed to stop controller admin server", slog.Any("error", err))
		}
	}
	for _, c := range closers {
		_ = c.Close()
	}
	if interrupted {
		return 0
	}
	return 1
}

// listenOrExit binds addr for the named server, exiting the controller when the address
// cannot be bound, the same way a failed ListenAndServe does.
func listenOrExit(addr, name string, log *slog.Logger) net.Listener {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Error("Failed to start "+name, slog.String("addr", addr), slog.Any("error", err))
		os.Exit(1)
	}
	return ln
}
