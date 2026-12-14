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

// Package health runs the gateway controller's dependency checks and turns them into the health
// answer served to probes and load balancers: every check runs in parallel under its own
// deadline, the overall result is cached briefly (or, once Start is called, refreshed on a
// background goroutine so a probe never waits on a dependency), and a failure never exposes
// raw error text.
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

// defaultCheckTimeout bounds a check registered without its own timeout. Such checks
// only read in-memory state, so the bound is fixed rather than configurable.
const defaultCheckTimeout = 2 * time.Second

// errCheckPanicked stands in for a check that panicked. It carries no Reason, so it is
// reported with the generic failure text.
var errCheckPanicked = errors.New("health check panicked")

// errCheckPending is reported for every check of a started Checker until its background
// refresher has completed a run, including after Invalidate discarded the last one.
var errCheckPending = Reason("not yet checked")

// errCheckStalled is reported for every check of a started Checker whose latest result is
// older than its background refresher can explain, so a stuck refresher never keeps a stale
// healthy answer alive.
var errCheckStalled = Reason("health check stalled")

// CheckFunc tests one dependency. It must return promptly once ctx is done; a nil error
// means the dependency is usable. A check that ignores ctx is reported as timed out, but
// its goroutine keeps running, so a check that can block past its deadline leaks one
// goroutine per evaluation unless it guards against overlapping runs itself, as the
// controller's database check does.
type CheckFunc func(ctx context.Context) error

// Options configures a Checker.
type Options struct {
	// HealthyStatus is the overall status value reported when every check passes.
	HealthyStatus string
	// CacheTTL is how long an evaluated result is reused before the checks run again, for a
	// Checker that evaluates on demand. A started Checker refreshes at the interval given
	// to Start instead.
	CacheTTL time.Duration
	// Logger receives one line when a check fails and one when it recovers. Nil
	// disables health logging.
	Logger *slog.Logger
	// DebugLogger receives raw check error details at debug level. Nil disables them.
	DebugLogger *slog.Logger
	// AllowedClients is the set of clients the health handler answers; any other client
	// is refused. Nil allows every client.
	AllowedClients *AllowedClients
}

// CheckResult is the outcome of one check in an evaluation.
type CheckResult struct {
	Status CheckStatus
	// Error is the safe failure reason. Empty when the check is up.
	Error string
	// Since is when the current failure started. Zero when the check is up.
	Since time.Time
	// Warning is the safe warning text of a check that is up but under strain. Empty
	// otherwise.
	Warning string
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

// CheckOption customises a check at registration.
type CheckOption func(*namedCheck)

// WithTimeout bounds each run of the check by d. A check registered without it, or with a
// non-positive d, is bounded by a fixed two seconds.
func WithTimeout(d time.Duration) CheckOption {
	return func(c *namedCheck) {
		if d > 0 {
			c.timeout = d
		}
	}
}

func newNamedCheck(name string, fn CheckFunc, opts []CheckOption) namedCheck {
	chk := namedCheck{name: name, fn: fn, timeout: defaultCheckTimeout}
	for _, opt := range opts {
		opt(&chk)
	}
	return chk
}

// evaluation is one run of the checks. done is closed once result is set, so callers
// that arrived while it was running can share its result.
type evaluation struct {
	done   chan struct{}
	result Result
}

// Checker runs the registered checks and caches the overall result. Until Start is called
// it evaluates on demand, on the caller's goroutine; once started, a background goroutine
// runs the checks and Evaluate only reads its latest result.
type Checker struct {
	opts Options
	now  func() time.Time

	mu       sync.Mutex
	checks   []namedCheck
	cached   *evaluation
	cachedAt time.Time
	inflight *evaluation
	// bg is the background refresher; nil until Start.
	bg *refresher
	// gen counts Invalidate calls (and Start). A background run records the generation it
	// began in, and its result is served only while no Invalidate has come after it.
	gen uint64
	// cachedGen is the generation of the background run behind cached.
	cachedGen uint64
	// published is closed, and replaced, whenever a background run completes, waking
	// EvaluateFresh callers waiting for a newer result.
	published chan struct{}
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
		opts:      opts,
		now:       time.Now,
		since:     make(map[string]time.Time),
		unlogged:  make(map[string]bool),
		published: make(chan struct{}),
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
// On a started Checker it never runs a check: it returns the background refresher's latest
// result, or an unhealthy result with every check pending until the first run completes
// (and again after Invalidate), or stalled when the latest result is older than two
// refresh intervals plus the longest check timeout.
//
// On a Checker that was never started, a result younger than the cache TTL is returned as
// is; otherwise the checks run, and callers arriving while they run wait for and share that
// single evaluation rather than starting their own.
func (c *Checker) Evaluate() Result {
	c.mu.Lock()
	if c.bg != nil {
		r := c.snapshotLocked()
		c.mu.Unlock()
		return r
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
	outcomes := c.run(checks)

	c.mu.Lock()
	// An evaluation that Invalidate overtook may have run its checks before the change
	// Invalidate announced, so its result answers only the callers already waiting on it,
	// and it leaves the failure history to the evaluations that replaced it.
	current := c.inflight == ev
	ev.result = c.buildResult(started, outcomes, current)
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

// Invalidate discards the cached result, so the next Evaluate runs the checks again. It
// is for a change the checks would report at once, such as the end of startup, that must
// not wait out the cache TTL. An evaluation still running is not shared either, since its
// checks may have run before the change.
//
// On a started Checker it wakes the background refresher for an immediate run; until that
// run completes, Evaluate reports every check pending, and a run that began before the
// call is not served at all.
func (c *Checker) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.invalidateLocked()
}

func (c *Checker) invalidateLocked() {
	c.cached = nil
	c.inflight = nil
	c.gen++
	if c.bg != nil {
		// Buffered by one: a wake-up already pending covers this one too.
		select {
		case c.bg.trigger <- struct{}{}:
		default:
		}
	}
}

type outcome struct {
	name    string
	err     error
	timeout time.Duration
}

// run executes every check in parallel, each under its own deadline, and returns each
// check's outcome (a nil error when it passed). A check that has not returned by its
// deadline is reported as timed out; its goroutine is left to finish on its own and its
// late result is discarded, so a check that ignores its context cannot stall the health
// answer.
func (c *Checker) run(checks []namedCheck) map[string]outcome {
	outcomes := make(map[string]outcome, len(checks))
	if len(checks) == 0 {
		return outcomes
	}

	results := make(chan outcome, len(checks))
	for _, chk := range checks {
		go func(chk namedCheck) {
			results <- outcome{name: chk.name, err: runCheck(chk), timeout: chk.timeout}
		}(chk)
	}
	for range checks {
		o := <-results
		outcomes[o.name] = o
	}
	return outcomes
}

// runCheck runs one check under its deadline and returns its error, a panic stand-in,
// or context.DeadlineExceeded when the check does not return in time.
func runCheck(chk namedCheck) error {
	ctx, cancel := context.WithTimeout(context.Background(), chk.timeout)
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
func (c *Checker) buildResult(started time.Time, outcomes map[string]outcome, record bool) Result {
	res := Result{
		Healthy:     true,
		Status:      c.opts.HealthyStatus,
		EvaluatedAt: started,
		Checks:      make(map[string]CheckResult, len(outcomes)),
	}
	for name, o := range outcomes {
		err := o.err
		var warning Warning
		if err == nil || errors.As(err, &warning) {
			if record {
				delete(c.since, name)
			}
			res.Checks[name] = CheckResult{Status: StatusUp, Warning: string(warning), unlogged: c.unlogged[name]}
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
			Error:    safeReason(err, o.timeout),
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
