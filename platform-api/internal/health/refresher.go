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

package health

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"time"
)

// refresher is the state of a Checker's background refresher. Its counters are guarded
// by the Checker's mutex; its channels are set once, when it is created.
type refresher struct {
	interval time.Duration
	// trigger asks for an immediate run. It holds at most one request, so requests made
	// while one is pending collapse into it.
	trigger chan struct{}
	// invalidations counts Invalidate calls. A run during which it changed may have run
	// its checks before the change Invalidate announced, so its result is dropped.
	invalidations uint64
	// runs counts the runs started; cachedRun is the number of the run whose result is
	// cached.
	runs      uint64
	cachedRun uint64
	// runEnded is closed, and replaced, whenever a run ends.
	runEnded chan struct{}
	// done is closed once the refresher goroutine has exited.
	done chan struct{}
}

// request asks for an immediate run without blocking.
func (r *refresher) request() {
	select {
	case r.trigger <- struct{}{}:
	default:
	}
}

// Start launches the background refresher: one goroutine that runs the checks at once,
// and again after each run ends, waiting at most interval (and at least half of it, the
// exact wait drawn at random so replicas started together do not check their shared
// dependencies in step). Runs never overlap, so a dependency that hangs ties up at most
// one run, each of its checks bounded by its own timeout. From then on Evaluate never
// runs the checks; it returns the refresher's latest result.
//
// The refresher stops when ctx is done or when stop is called. stop returns once the
// goroutine has exited, cutting a run in progress short; it may be called more than once.
// Start fails if interval is not positive or the refresher has already been started.
func (c *Checker) Start(ctx context.Context, interval time.Duration) (stop func(), err error) {
	if interval <= 0 {
		return nil, fmt.Errorf("health refresh interval must be positive, got %s", interval)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refresher != nil {
		return nil, errors.New("health refresher already started")
	}
	r := &refresher{
		interval: interval,
		trigger:  make(chan struct{}, 1),
		runEnded: make(chan struct{}),
		done:     make(chan struct{}),
	}
	c.refresher = r
	// A result evaluated on demand before Start is not served afterwards, and neither is
	// one still being evaluated: the refresher's own runs decide from here on.
	c.cached = nil
	c.inflight = nil

	ctx, cancel := context.WithCancel(ctx)
	go c.refreshLoop(ctx, r)
	return func() {
		cancel()
		<-r.done
	}, nil
}

// Refresh returns the result of a run of the checks that started after the call, so the
// caller sees any change made before it. Once started, it asks the refresher for an
// immediate run and waits for it, or returns the latest result if the refresher stops
// first; before that, it is Invalidate followed by Evaluate. It blocks for up to one run
// of the checks, so it is for startup code that must see a change at once, never for a
// probe.
func (c *Checker) Refresh() Result {
	c.mu.Lock()
	r := c.refresher
	if r == nil {
		c.cached = nil
		c.inflight = nil
		c.mu.Unlock()
		return c.Evaluate()
	}
	after := r.runs
	r.request()
	for {
		if c.cached != nil && r.cachedRun > after {
			res := c.cached.result
			c.mu.Unlock()
			return res
		}
		ended := r.runEnded
		c.mu.Unlock()
		select {
		case <-ended:
		case <-r.done:
			return c.Evaluate()
		}
		c.mu.Lock()
	}
}

// refreshLoop is the refresher goroutine. The next run is scheduled only once the
// previous one has ended.
func (c *Checker) refreshLoop(ctx context.Context, r *refresher) {
	defer close(r.done)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-r.trigger:
		}
		// select picks at random among ready cases, so a run is not started once
		// stopping has been asked for, including before the first run when Start was
		// given a context that had already ended.
		if ctx.Err() != nil {
			return
		}
		c.refreshOnce(ctx, r)
		timer.Reset(refreshDelay(r.interval))
	}
}

// refreshDelay returns the wait before the next run: between half of interval and all
// of it, at random.
func refreshDelay(interval time.Duration) time.Duration {
	if half := interval / 2; half > 0 {
		return interval - rand.N(half)
	}
	return interval
}

// refreshOnce runs every check once and caches the result, logging the state changes it
// implies exactly as Evaluate does. A run cut short by stopping the refresher, or
// overtaken by Invalidate, is dropped; an overtaken run is followed at once by the run
// Invalidate asked for.
func (c *Checker) refreshOnce(ctx context.Context, r *refresher) {
	c.mu.Lock()
	r.runs++
	run := r.runs
	invalidations := r.invalidations
	checks := append([]namedCheck(nil), c.checks...)
	c.mu.Unlock()

	started := c.now()
	outcomes := c.run(ctx, checks)

	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() == nil && r.invalidations == invalidations {
		ev := &evaluation{done: make(chan struct{})}
		ev.result = c.buildResult(started, checks, outcomes, true)
		close(ev.done)
		c.cached = ev
		c.cachedAt = c.now()
		r.cachedRun = run
		if c.logger != nil {
			c.logger.observe(ev.result, c.cachedAt)
		}
	}
	close(r.runEnded)
	r.runEnded = make(chan struct{})
}

// snapshot is Evaluate's answer once the refresher is started: its latest result, except
//
//   - before its first run has ended, every registered check is reported down as not
//     yet checked, so nothing is served as healthy before it has been checked;
//   - once the latest result is older than stallLimit, every check is reported down as
//     stalled, since the refresher is no longer keeping the answer current.
//
// The caller must hold c.mu.
func (c *Checker) snapshot() Result {
	now := c.now()
	if c.cached == nil {
		res := Result{Status: UnhealthyStatus, EvaluatedAt: now, Checks: make(map[string]CheckResult, len(c.checks))}
		for _, chk := range c.checks {
			res.Checks[chk.name] = CheckResult{
				Status:   StatusDown,
				Error:    string(errNotYetChecked),
				unlogged: c.unlogged[chk.name],
			}
		}
		return res
	}
	if now.Sub(c.cachedAt) > c.stallLimit() {
		return stalledResult(c.cached.result)
	}
	return c.cached.result
}

// stallLimit is the oldest the refresher's latest result can be while the refresher
// keeps running: a wait of at most one interval and a run bounded by the longest check
// timeout, doubled in the interval for slack. The caller must hold c.mu.
func (c *Checker) stallLimit() time.Duration {
	var longest time.Duration
	for _, chk := range c.checks {
		longest = max(longest, chk.timeout)
	}
	return addSaturating(addSaturating(c.refresher.interval, c.refresher.interval), longest)
}

// addSaturating returns a+b for non-negative durations, capped at the largest Duration
// instead of wrapping negative, so very long configured timeouts cannot turn the stall
// limit negative and report every fresh result as stalled.
func addSaturating(a, b time.Duration) time.Duration {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// stalledResult reports every check in res as down for errHealthStalled. A check that
// was already down keeps the time its failure started.
func stalledResult(res Result) Result {
	out := Result{
		Status:      UnhealthyStatus,
		EvaluatedAt: res.EvaluatedAt,
		Checks:      make(map[string]CheckResult, len(res.Checks)),
	}
	for name, chk := range res.Checks {
		out.Checks[name] = CheckResult{
			Status:   StatusDown,
			Error:    string(errHealthStalled),
			Since:    chk.Since,
			unlogged: chk.unlogged,
		}
	}
	return out
}
