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
	"math"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// quickAnswer bounds how long a probe may take while the refresher runs. A probe only
// reads the latest result, so this is generous slack for a loaded race-enabled run.
const quickAnswer = 100 * time.Millisecond

// startRefresher starts c's refresher and stops it when the test ends.
func startRefresher(t *testing.T, c *Checker, interval time.Duration) (stop func()) {
	t.Helper()
	stop, err := c.Start(context.Background(), interval)
	require.NoError(t, err)
	t.Cleanup(stop)
	return stop
}

// waitForResult polls Evaluate until ok accepts its result.
func waitForResult(t *testing.T, c *Checker, ok func(Result) bool) Result {
	t.Helper()
	var res Result
	require.Eventually(t, func() bool {
		res = c.Evaluate()
		return ok(res)
	}, 2*time.Second, 5*time.Millisecond)
	return res
}

func checkedUp(res Result) bool { return res.Healthy }

func TestStartRejectsInvalidUse(t *testing.T) {
	c := NewChecker(testOptions())
	_, err := c.Start(context.Background(), 0)
	require.Error(t, err)

	startRefresher(t, c, time.Hour)
	_, err = c.Start(context.Background(), time.Hour)
	require.Error(t, err, "a second Start must not launch a second refresher")
}

// Before the first run ends, nothing is served as healthy: every check is down as not
// yet checked, and the answer is 503 at once.
func TestStartedAnswersUnhealthyBeforeFirstRun(t *testing.T) {
	c, _ := newTestChecker(testOptions())
	release := make(chan struct{})
	defer close(release)
	c.Register("database", func(context.Context) error {
		<-release
		return nil
	}, WithTimeout(10*time.Second))
	c.RegisterUnlogged("startup", passing)
	startRefresher(t, c, time.Hour)

	start := time.Now()
	res := c.Evaluate()
	rec := serve(c, http.MethodGet)
	elapsed := time.Since(start)

	assert.Less(t, elapsed, quickAnswer)
	assert.False(t, res.Healthy)
	assert.Equal(t, UnhealthyStatus, res.Status)
	require.Len(t, res.Checks, 2)
	for name, chk := range res.Checks {
		assert.Equal(t, StatusDown, chk.Status, name)
		assert.Equal(t, "not yet checked", chk.Error, name)
		assert.True(t, chk.Since.IsZero(), name)
	}
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.JSONEq(t, `{"status":"unhealthy","timestamp":"2026-10-13T09:00:00Z","checks":{
		"database":{"status":"down","error":"not yet checked"},
		"startup":{"status":"down","error":"not yet checked"}}}`, rec.Body.String())
}

// Once started, a probe never runs the checks: while a run is stuck on a hanging check,
// the previous result is served at once.
func TestStartedProbeDoesNotWaitOnHangingCheck(t *testing.T) {
	c := NewChecker(testOptions())
	var hang atomic.Bool
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	defer close(release)
	c.Register("database", func(context.Context) error {
		if hang.Load() {
			entered <- struct{}{}
			<-release
		}
		return nil
	}, WithTimeout(10*time.Second))
	startRefresher(t, c, time.Hour)
	first := waitForResult(t, c, checkedUp)

	hang.Store(true)
	c.Invalidate()
	<-entered

	for range 5 {
		start := time.Now()
		res := c.Evaluate()
		rec := serve(c, http.MethodGet)
		elapsed := time.Since(start)

		assert.Less(t, elapsed, quickAnswer)
		assert.True(t, res.Healthy)
		assert.Equal(t, first.EvaluatedAt, res.EvaluatedAt, "the result before the stuck run is served")
		assert.Equal(t, http.StatusOK, rec.Code)
	}
}

// A dependency that comes back is reported healthy within one interval, and the outage
// is logged once when it starts and once when it ends, as with on-demand evaluation.
func TestStartedSeesRecoveryWithinOneInterval(t *testing.T) {
	logs := &logCapture{}
	c := NewChecker(logs.options())
	var down atomic.Bool
	down.Store(true)
	c.Register("database", func(context.Context) error {
		if down.Load() {
			return Reason("database unreachable")
		}
		return nil
	})
	const interval = 50 * time.Millisecond
	stop := startRefresher(t, c, interval)

	failed := waitForResult(t, c, func(r Result) bool { return r.Checks["database"].Error != "not yet checked" })
	assert.Equal(t, "database unreachable", failed.Checks["database"].Error)
	assert.False(t, failed.Checks["database"].Since.IsZero())

	down.Store(false)
	start := time.Now()
	waitForResult(t, c, checkedUp)
	assert.Less(t, time.Since(start), interval+4*quickAnswer, "recovery must show within one interval")

	stop()
	lines := logs.healthLines()
	assert.Equal(t, 1, countContaining(lines, "health check failed"), lines)
	assert.Equal(t, 1, countContaining(lines, "health check recovered"), lines)
}

func TestStartedInvalidateRunsAtOnce(t *testing.T) {
	c := NewChecker(testOptions())
	var runs atomic.Int32
	var up atomic.Bool
	c.Register("startup", func(context.Context) error {
		runs.Add(1)
		if up.Load() {
			return nil
		}
		return Reason("starting")
	})
	startRefresher(t, c, time.Hour)
	waitForResult(t, c, func(r Result) bool { return r.Checks["startup"].Error == "starting" })

	up.Store(true)
	c.Invalidate()

	waitForResult(t, c, checkedUp)
	assert.Equal(t, int32(2), runs.Load(), "Invalidate must cause exactly one immediate run")
}

// A run in progress when Invalidate is called may have run its checks before the change,
// so its result is neither served nor logged; the run Invalidate asked for replaces it.
func TestStartedInvalidateDropsRunInProgress(t *testing.T) {
	logs := &logCapture{}
	c := NewChecker(logs.options())
	var started atomic.Bool
	var runs atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	c.Register("startup", func(context.Context) error {
		wasStarted := started.Load()
		if runs.Add(1) == 1 {
			close(entered)
			<-release
		}
		if wasStarted {
			return nil
		}
		return Reason("starting")
	})
	stop := startRefresher(t, c, time.Hour)

	<-entered
	started.Store(true)
	c.Invalidate()
	close(release)

	res := waitForResult(t, c, func(r Result) bool { return r.Checks["startup"].Error != "not yet checked" })
	assert.True(t, res.Healthy, "the overtaken run's result must not be served")
	assert.Equal(t, int32(2), runs.Load())
	stop()
	assert.Zero(t, countContaining(logs.healthLines(), "health check failed"), "the overtaken run must not be logged")
}

func TestRefreshReturnsAFreshRun(t *testing.T) {
	c := NewChecker(testOptions())
	var runs atomic.Int32
	var up atomic.Bool
	c.Register("database", func(context.Context) error {
		runs.Add(1)
		if up.Load() {
			return nil
		}
		return Reason("database unreachable")
	})
	startRefresher(t, c, time.Hour)

	assert.False(t, c.Refresh().Healthy)
	up.Store(true)
	before := runs.Load()
	assert.True(t, c.Refresh().Healthy, "Refresh must see a change made before it")
	assert.Greater(t, runs.Load(), before)
}

func TestRefreshBeforeStartRunsTheChecks(t *testing.T) {
	c, _ := newTestChecker(testOptions())
	var runs atomic.Int32
	c.Register("database", func(context.Context) error {
		runs.Add(1)
		return nil
	})

	c.Evaluate()
	c.Refresh()

	assert.Equal(t, int32(2), runs.Load(), "Refresh must not reuse a cached result")
}

// Once the latest result is older than the refresher can let it grow, every check is
// reported down as stalled; a failing check keeps its failure start.
func TestStartedStallGuard(t *testing.T) {
	c, clk := newTestChecker(testOptions())
	c.Register("database", passing, WithTimeout(time.Second))
	c.Register("cache", failing(Reason("cache unreachable")))
	const interval = time.Hour
	startRefresher(t, c, interval)
	// Once the first run has ended, Refresh's run is the last before the next interval.
	waitForResult(t, c, func(r Result) bool { return r.Checks["database"].Error != "not yet checked" })
	fresh := c.Refresh()
	require.Equal(t, StatusUp, fresh.Checks["database"].Status)
	failedAt := fresh.Checks["cache"].Since

	// The limit is twice the interval plus the longest check timeout (2s by default).
	clk.Advance(2*interval + defaultCheckTimeout)
	assert.Equal(t, StatusUp, c.Evaluate().Checks["database"].Status, "at the limit the result is still served")

	clk.Advance(time.Millisecond)
	res := c.Evaluate()
	rec := serve(c, http.MethodGet)

	assert.False(t, res.Healthy)
	assert.Equal(t, UnhealthyStatus, res.Status)
	assert.Equal(t, fresh.EvaluatedAt, res.EvaluatedAt)
	assert.Equal(t, CheckResult{Status: StatusDown, Error: "health check stalled"}, res.Checks["database"])
	assert.Equal(t, "health check stalled", res.Checks["cache"].Error)
	assert.Equal(t, failedAt, res.Checks["cache"].Since)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), `"database":{"status":"down","error":"health check stalled"}`)
	assert.Equal(t, StatusUp, fresh.Checks["database"].Status, "the cached result itself must not be modified")
}

// stop cuts a run in progress short and returns only once the refresher goroutine has
// exited; afterwards no check runs again, not even for a probe.
func TestStopEndsTheRefresher(t *testing.T) {
	c := NewChecker(testOptions())
	var runs atomic.Int32
	var hang atomic.Bool
	entered := make(chan struct{}, 1)
	cancelled := make(chan struct{})
	c.Register("database", func(ctx context.Context) error {
		runs.Add(1)
		if hang.Load() {
			entered <- struct{}{}
			<-ctx.Done()
			close(cancelled)
			return ctx.Err()
		}
		return nil
	}, WithTimeout(time.Minute))
	stop, err := c.Start(context.Background(), time.Hour)
	require.NoError(t, err)
	waitForResult(t, c, checkedUp)
	hang.Store(true)
	c.Invalidate()
	<-entered

	start := time.Now()
	stop()
	assert.Less(t, time.Since(start), time.Second, "stop must not wait out the check timeout")
	select {
	case <-c.refresher.done:
	default:
		t.Fatal("stop returned before the refresher goroutine exited")
	}
	<-cancelled

	before := runs.Load()
	res := c.Evaluate()
	stop()
	assert.True(t, res.Healthy, "the run cut short is not served")
	assert.Equal(t, before, runs.Load(), "a probe after stop must not run the checks")
}

func TestRefresherStopsWithItsContext(t *testing.T) {
	c := NewChecker(testOptions())
	c.Register("database", passing)
	ctx, cancel := context.WithCancel(context.Background())
	stop, err := c.Start(ctx, time.Hour)
	require.NoError(t, err)
	defer stop()

	cancel()

	select {
	case <-c.refresher.done:
	case <-time.After(time.Second):
		t.Fatal("the refresher did not exit when its context ended")
	}
}

func TestRefreshDelayStaysWithinTheInterval(t *testing.T) {
	const interval = 100 * time.Millisecond
	for range 1000 {
		d := refreshDelay(interval)
		require.Greater(t, d, interval/2)
		require.LessOrEqual(t, d, interval)
	}
	assert.Equal(t, time.Nanosecond, refreshDelay(time.Nanosecond))
}

// A Start given a context that has already ended runs no check at all.
func TestStartWithEndedContextRunsNoCheck(t *testing.T) {
	c := NewChecker(testOptions())
	var runs atomic.Int32
	c.Register("database", func(context.Context) error {
		runs.Add(1)
		return nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stop, err := c.Start(ctx, time.Millisecond)
	require.NoError(t, err)
	defer stop()

	select {
	case <-c.refresher.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the refresher did not exit with its ended context")
	}
	assert.Zero(t, runs.Load(), "no check runs once the context has ended")
}

// Very long check timeouts must not overflow the stall limit and report a result that
// was just published as stalled.
func TestStallLimitDoesNotOverflow(t *testing.T) {
	c := NewChecker(testOptions())
	c.Register("database", passing, WithTimeout(time.Duration(math.MaxInt64)))
	startRefresher(t, c, 3*time.Second)

	waitForResult(t, c, checkedUp)
	c.mu.Lock()
	limit := c.stallLimit()
	c.mu.Unlock()
	assert.Equal(t, time.Duration(math.MaxInt64), limit)
}
