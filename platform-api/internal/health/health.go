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

// Package health runs platform-api's dependency checks and turns them into the health
// answer served to probes and load balancers: every check runs in parallel under its own
// deadline, the overall result is cached briefly, and a failure never exposes raw error
// text. Once started, a background refresher runs the checks on its own schedule, so a
// probe is answered from the latest result and never waits on a dependency.
package health

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// CheckStatus is the state of a single check.
type CheckStatus string

const (
	// StatusUp means the check passed.
	StatusUp CheckStatus = "up"
	// StatusDown means the check failed, timed out or panicked.
	StatusDown CheckStatus = "down"
)

// UnhealthyStatus is the overall status value reported when any check is down.
const UnhealthyStatus = "unhealthy"

// errCheckPanicked stands in for a check that panicked. It carries no Reason, so it is
// reported with the generic failure text.
var errCheckPanicked = errors.New("health check panicked")

// CheckFunc tests one dependency. It must return promptly once ctx is done; a nil error
// means the dependency is usable.
type CheckFunc func(ctx context.Context) error

// defaultCheckTimeout bounds a check registered without WithTimeout. Such checks only
// read in-process state, so the bound is fixed rather than configurable.
const defaultCheckTimeout = 2 * time.Second

// CheckOption adjusts how a registered check runs.
type CheckOption func(*namedCheck)

// WithTimeout bounds each run of the check by d. A check registered without it is
// bounded by a fixed internal deadline of 2s.
func WithTimeout(d time.Duration) CheckOption {
	return func(nc *namedCheck) { nc.timeout = d }
}

// Options configures a Checker.
type Options struct {
	// HealthyStatus is the overall status value reported when every check passes.
	HealthyStatus string
	// CacheTTL is how long an evaluated result is reused before the checks run again. It
	// applies while the Checker runs its checks on demand; once Start is called, the
	// refresh interval passed to it takes over.
	CacheTTL time.Duration
	// Logger receives a line when a check starts failing and when it recovers. Nil
	// disables health logging.
	Logger *slog.Logger
	// DebugLogger receives raw check error details at debug level. Nil disables them.
	DebugLogger *slog.Logger
	// AllowedClients is the set of clients the health answer is served to; every other
	// client is refused. Nil serves every client.
	AllowedClients *AllowedClients
}

// CheckResult is the outcome of one check in an evaluation.
type CheckResult struct {
	Status CheckStatus
	// Error is the safe failure reason. Empty when the check is up.
	Error string
	// Since is when the current failure started. Zero when the check is up.
	Since time.Time
	// cause is the raw check error, kept for debug logging only. It is never rendered.
	cause error
	// unlogged marks a check registered with RegisterUnlogged; the health logger skips it.
	unlogged bool
}

// Result is the outcome of one evaluation of every registered check. A Result is shared
// by every caller served from the same evaluation and must not be modified.
type Result struct {
	Healthy     bool
	Status      string
	EvaluatedAt time.Time
	Checks      map[string]CheckResult
}

type namedCheck struct {
	name    string
	fn      CheckFunc
	timeout time.Duration
}

func newNamedCheck(name string, fn CheckFunc, opts []CheckOption) namedCheck {
	nc := namedCheck{name: name, fn: fn, timeout: defaultCheckTimeout}
	for _, opt := range opts {
		opt(&nc)
	}
	return nc
}

// evaluation is one run of the checks. done is closed once result is set, so callers
// that arrived while it was running can share its result.
type evaluation struct {
	done   chan struct{}
	result Result
}

// Checker runs the registered checks and caches the overall result. Until Start is
// called it runs them on demand, on the goroutine of the caller that finds the cached
// result too old; once started, a background goroutine runs them and Evaluate only
// reads the latest result.
type Checker struct {
	opts Options
	now  func() time.Time

	mu       sync.Mutex
	checks   []namedCheck
	cached   *evaluation
	cachedAt time.Time
	inflight *evaluation
	// refresher is the background refresher; nil until Start is called.
	refresher *refresher
	// since records when each currently failing check started failing, so the start
	// time survives across evaluations for as long as the check stays down.
	since map[string]time.Time
	// unlogged holds the names of checks whose failures and recoveries are not logged.
	unlogged map[string]bool
	// logger writes state-change lines; nil when health logging is disabled.
	logger *transitionLogger
}

// NewChecker returns a Checker with no checks registered.
func NewChecker(opts Options) *Checker {
	c := &Checker{
		opts:     opts,
		now:      time.Now,
		since:    make(map[string]time.Time),
		unlogged: make(map[string]bool),
	}
	if opts.Logger != nil {
		debug := opts.DebugLogger
		if debug == nil {
			debug = slog.New(slog.DiscardHandler)
		}
		c.logger = newTransitionLogger(opts.Logger, debug)
	}
	return c
}

// Register adds a named check. Checks are normally registered during startup, before
// the health endpoint is served.
func (c *Checker) Register(name string, fn CheckFunc, opts ...CheckOption) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks = append(c.checks, newNamedCheck(name, fn, opts))
}

// RegisterUnlogged adds a named check that appears in the answer and decides health like
// any other check, but whose failures and recoveries are not logged. It suits a check
// that is expected to fail briefly on every start.
func (c *Checker) RegisterUnlogged(name string, fn CheckFunc, opts ...CheckOption) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checks = append(c.checks, newNamedCheck(name, fn, opts))
	c.unlogged[name] = true
}

// Evaluate returns the current health result.
//
// Once Start has been called it never runs the checks: it returns the background
// refresher's latest result (see snapshot). Before that, a result younger than the cache
// TTL is returned as is; otherwise the checks run, and callers arriving while they run
// wait for and share that single evaluation rather than starting their own.
func (c *Checker) Evaluate() Result {
	c.mu.Lock()
	if c.refresher != nil {
		res := c.snapshot()
		c.mu.Unlock()
		return res
	}
	if c.cached != nil && c.now().Sub(c.cachedAt) < c.opts.CacheTTL {
		r := c.cached.result
		c.mu.Unlock()
		return r
	}
	if ev := c.inflight; ev != nil {
		c.mu.Unlock()
		<-ev.done
		return ev.result
	}
	ev := &evaluation{done: make(chan struct{})}
	c.inflight = ev
	checks := append([]namedCheck(nil), c.checks...)
	c.mu.Unlock()

	started := c.now()
	outcomes := c.run(context.Background(), checks)

	c.mu.Lock()
	// An evaluation that Invalidate overtook may have run its checks before the change
	// Invalidate announced, so its result answers only the callers already waiting on it,
	// and it leaves the failure history to the evaluations that replaced it.
	current := c.inflight == ev
	ev.result = c.buildResult(started, checks, outcomes, current)
	if current {
		c.cached = ev
		c.cachedAt = c.now()
		if c.logger != nil {
			c.logger.observe(ev.result, c.cachedAt)
		}
		c.inflight = nil
	}
	c.mu.Unlock()
	close(ev.done)
	return ev.result
}

// Invalidate is for a change the checks would report at once, such as the end of
// startup, that must not wait out the cache TTL or the refresh interval.
//
// Before Start, it discards the cached result, so the next Evaluate runs the checks
// again; an evaluation still running is not shared either, since its checks may have
// run before the change. Once started, it asks the refresher for an immediate run and
// keeps serving the latest result until that run ends; a run still in progress is
// dropped rather than served, for the same reason.
func (c *Checker) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r := c.refresher; r != nil {
		r.invalidations++
		r.request()
		return
	}
	c.cached = nil
	c.inflight = nil
}

type outcome struct {
	name string
	err  error
}

// run executes every check in parallel, each under its own deadline, and returns each
// check's error (nil when it passed). A check that has not returned by its deadline is
// reported as timed out; its goroutine is left to finish on its own and its late result
// is discarded, so a check that ignores its context cannot stall the health answer.
// Cancelling ctx ends every check at once, so stopping the refresher never waits out a
// check's deadline.
func (c *Checker) run(ctx context.Context, checks []namedCheck) map[string]error {
	errs := make(map[string]error, len(checks))
	if len(checks) == 0 {
		return errs
	}

	results := make(chan outcome, len(checks))
	for _, chk := range checks {
		go func(chk namedCheck) {
			results <- outcome{name: chk.name, err: runCheck(ctx, chk)}
		}(chk)
	}
	for range checks {
		o := <-results
		errs[o.name] = o.err
	}
	return errs
}

// runCheck runs one check under its deadline and returns its error, a timeout once the
// deadline passes, or errCheckPanicked if the check panicked.
func runCheck(parent context.Context, chk namedCheck) error {
	ctx, cancel := context.WithTimeout(parent, chk.timeout)
	defer cancel()

	// Buffered, so a check that returns after its deadline never blocks.
	done := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				done <- errCheckPanicked
			}
		}()
		done <- chk.fn(ctx)
	}()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return context.DeadlineExceeded
	}
}

// buildResult turns raw check errors into a Result. When record is set, it also
// maintains each check's failure start time; otherwise it only reads it. The caller must
// hold c.mu.
func (c *Checker) buildResult(started time.Time, checks []namedCheck, errs map[string]error, record bool) Result {
	timeouts := make(map[string]time.Duration, len(checks))
	for _, chk := range checks {
		timeouts[chk.name] = chk.timeout
	}
	res := Result{
		Healthy:     true,
		Status:      c.opts.HealthyStatus,
		EvaluatedAt: started,
		Checks:      make(map[string]CheckResult, len(errs)),
	}
	for name, err := range errs {
		if err == nil {
			if record {
				delete(c.since, name)
			}
			res.Checks[name] = CheckResult{Status: StatusUp, unlogged: c.unlogged[name]}
			continue
		}
		since, failing := c.since[name]
		if !failing {
			since = started
			if record {
				c.since[name] = since
			}
		}
		res.Healthy = false
		res.Checks[name] = CheckResult{
			Status:   StatusDown,
			Error:    safeReason(err, timeouts[name]),
			Since:    since,
			cause:    err,
			unlogged: c.unlogged[name],
		}
	}
	if !res.Healthy {
		res.Status = UnhealthyStatus
	}
	return res
}
