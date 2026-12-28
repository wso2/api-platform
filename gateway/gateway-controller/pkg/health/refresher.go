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

package health

import (
	"context"
	"errors"
	"math"
	"time"
)

// errInvalidInterval is returned by Start for a refresh interval that is not positive.
var errInvalidInterval = errors.New("health refresh interval must be positive")

// refresher is the background goroutine of a started Checker.
type refresher struct {
	interval time.Duration
	// trigger wakes the goroutine for an immediate run. Buffered by one, so Invalidate
	// never blocks and wake-ups arriving during a run collapse into one more run.
	trigger chan struct{}
	// ctx is the goroutine's context; Stop cancels it through cancel.
	ctx    context.Context
	cancel context.CancelFunc
	// done is closed once the goroutine has returned.
	done chan struct{}
}

// Start runs the checks on one background goroutine: once at once, then interval after
// each run finishes, so runs never overlap and a hung dependency cannot pile up checks.
// From then on Evaluate only reads the latest result, so a probe never waits on a
// dependency. The goroutine stops when ctx is done or Stop is called. Checks must be
// registered before Start. A Checker starts at most once; later calls do nothing.
func (c *Checker) Start(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		return errInvalidInterval
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bg != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	c.bg = &refresher{
		interval: interval,
		trigger:  make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
	// Nothing evaluated on demand before Start is served afterwards; an evaluation still
	// running is left to the callers already waiting on it.
	c.cached = nil
	c.inflight = nil
	c.gen++
	go c.loop(ctx, c.bg)
	return nil
}

// Stop ends the background goroutine and waits for it to return, which includes waiting
// for a run in progress to finish (each check is bounded by its own timeout). It must be
// called before the resources the checks use, such as database pools, are closed.
// Evaluate keeps serving the latest result afterwards, subject to the stall guard. Stop
// does nothing on a Checker that was never started, and may be called more than once.
func (c *Checker) Stop() {
	c.mu.Lock()
	bg := c.bg
	c.mu.Unlock()
	if bg == nil {
		return
	}
	bg.cancel()
	<-bg.done
}

// EvaluateFresh returns a result from checks that began after the call. On a started
// Checker it invalidates the latest result and waits, until ctx is done, for the
// background refresher to complete a newer run; if ctx ends first or the refresher has
// stopped, it returns what Evaluate returns. On a Checker that was never started it
// invalidates and evaluates on the caller's goroutine. It is for a caller that must see
// a change at once, such as the startup wait for the database, never for probes.
func (c *Checker) EvaluateFresh(ctx context.Context) Result {
	c.mu.Lock()
	if c.bg == nil {
		c.invalidateLocked()
		c.mu.Unlock()
		return c.Evaluate()
	}
	c.invalidateLocked()
	target := c.gen
	bg := c.bg
	for {
		if c.cached != nil && c.cachedGen >= target {
			r := c.snapshotLocked()
			c.mu.Unlock()
			return r
		}
		published := c.published
		c.mu.Unlock()
		select {
		case <-published:
		case <-ctx.Done():
			return c.Evaluate()
		case <-bg.done:
			return c.Evaluate()
		}
		c.mu.Lock()
	}
}

// loop is the background goroutine: one run at once, then one interval after each run
// finishes, or at once when Invalidate asks.
func (c *Checker) loop(ctx context.Context, bg *refresher) {
	defer close(bg.done)
	timer := time.NewTimer(bg.interval)
	defer timer.Stop()
	for {
		// A run is not started once stopping has been asked for, including before the
		// first run when Start was given a context that had already ended.
		if ctx.Err() != nil {
			return
		}
		c.refresh()
		// Since Go 1.23, Reset discards a value the timer may already have sent.
		timer.Reset(bg.interval)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-bg.trigger:
		}
	}
}

// refresh runs every check once and publishes the result, with the same failure-start
// tracking and state-change logging as an on-demand evaluation. A run that Invalidate
// overtook is not published as the current result and leaves the failure history alone.
func (c *Checker) refresh() {
	c.mu.Lock()
	gen := c.gen
	checks := append([]namedCheck(nil), c.checks...)
	c.mu.Unlock()

	started := c.now()
	outcomes := c.run(checks)

	c.mu.Lock()
	defer c.mu.Unlock()
	current := c.gen == gen
	result := c.buildResult(started, outcomes, current)
	if current {
		ev := &evaluation{done: make(chan struct{}), result: result}
		close(ev.done)
		c.cached = ev
		c.cachedAt = c.now()
		c.cachedGen = gen
		if c.logger != nil {
			c.logger.observe(result, c.cachedAt)
		}
	}
	close(c.published)
	c.published = make(chan struct{})
}

// snapshotLocked returns the answer of a started Checker: the latest published result,
// or a result with every check pending or stalled. The caller must hold c.mu.
func (c *Checker) snapshotLocked() Result {
	if c.cached == nil {
		return c.placeholderLocked(errCheckPending)
	}
	if c.now().Sub(c.cachedAt) > c.stallAfterLocked() {
		return c.placeholderLocked(errCheckStalled)
	}
	return c.cached.result
}

// stallAfterLocked is the age beyond which a published result counts as stalled: two
// refresh intervals plus the longest check timeout, comfortably more than a healthy
// refresher ever leaves between two results. The caller must hold c.mu.
func (c *Checker) stallAfterLocked() time.Duration {
	longest := time.Duration(0)
	for _, chk := range c.checks {
		longest = max(longest, chk.timeout)
	}
	return addSaturating(addSaturating(c.bg.interval, c.bg.interval), longest)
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

// placeholderLocked returns an unhealthy result in which every registered check is down
// for reason. It is not a run, so it is neither logged nor recorded in the failure
// history. The caller must hold c.mu.
func (c *Checker) placeholderLocked(reason Reason) Result {
	res := Result{
		Healthy:     false,
		Status:      UnhealthyStatus,
		EvaluatedAt: c.now(),
		Checks:      make(map[string]CheckResult, len(c.checks)),
	}
	for _, chk := range c.checks {
		res.Checks[chk.name] = CheckResult{Status: StatusDown, Error: string(reason), unlogged: c.unlogged[chk.name]}
	}
	return res
}
