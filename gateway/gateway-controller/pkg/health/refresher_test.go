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
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// startChecker starts c for the duration of the test.
func startChecker(t *testing.T, c *Checker, interval time.Duration) {
	t.Helper()
	require.NoError(t, c.Start(context.Background(), interval))
	t.Cleanup(c.Stop)
}

// syncBuffer is a log sink safe for the refresher goroutine and the test to share.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A probe on a started Checker is answered from the latest result at once, even while a
// check blocks; before the first run completes, the answer is 503 with every check pending.
func TestStartedProbeNeverWaitsOnABlockedCheck(t *testing.T) {
	c := NewChecker(testOptions())
	release := make(chan struct{})
	c.Register("database", func(ctx context.Context) error {
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, WithTimeout(time.Minute))
	startChecker(t, c, time.Hour)
	defer close(release)

	start := time.Now()
	rec := serve(c, http.MethodGet)
	assert.Less(t, time.Since(start), 100*time.Millisecond, "the probe must not wait on the check")
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	var b body
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &b))
	assert.Equal(t, UnhealthyStatus, b.Status)
	assert.Equal(t, checkBody{Status: StatusDown, Error: "not yet checked"}, b.Checks["database"])

	start = time.Now()
	res := c.Evaluate()
	assert.Less(t, time.Since(start), 100*time.Millisecond)
	assert.False(t, res.Healthy)
}

// Once the first run completes, its result is served, and a change is seen one interval
// after the run that last saw the old state.
func TestStartedRefreshesEveryInterval(t *testing.T) {
	var logs syncBuffer
	opts := testOptions()
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	c := NewChecker(opts)
	var down atomic.Bool
	down.Store(true)
	c.Register("database", func(context.Context) error {
		if down.Load() {
			return Reason("database unreachable")
		}
		return nil
	})
	startChecker(t, c, 20*time.Millisecond)

	require.Eventually(t, func() bool {
		return c.Evaluate().Checks["database"].Error == "database unreachable"
	}, 2*time.Second, 5*time.Millisecond, "the first run is served")
	failedSince := c.Evaluate().Checks["database"].Since
	assert.False(t, failedSince.IsZero())
	assert.Equal(t, http.StatusServiceUnavailable, serve(c, http.MethodGet).Code)

	down.Store(false)
	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, 5*time.Millisecond,
		"a recovery is seen at the next run")
	assert.Equal(t, http.StatusOK, serve(c, http.MethodGet).Code)
	assert.Equal(t, 1, strings.Count(logs.String(), "health check failed"), logs.String())
	assert.Equal(t, 1, strings.Count(logs.String(), "health check recovered"), logs.String())
}

// Runs never overlap: while one run is blocked, the refresher starts no other, however
// many intervals pass or Invalidate calls arrive.
func TestStartedRunsNeverOverlap(t *testing.T) {
	c := NewChecker(testOptions())
	var running, maxRunning, runs atomic.Int32
	release := make(chan struct{})
	c.Register("database", func(context.Context) error {
		n := running.Add(1)
		defer running.Add(-1)
		for {
			m := maxRunning.Load()
			if n <= m || maxRunning.CompareAndSwap(m, n) {
				break
			}
		}
		if runs.Add(1) == 1 {
			<-release
		}
		return nil
	}, WithTimeout(time.Minute))
	startChecker(t, c, time.Millisecond)

	require.Eventually(t, func() bool { return runs.Load() == 1 }, time.Second, time.Millisecond)
	for i := 0; i < 5; i++ {
		c.Invalidate()
	}
	time.Sleep(30 * time.Millisecond)
	assert.Equal(t, int32(1), runs.Load(), "no run starts while one is in progress")

	close(release)
	require.Eventually(t, func() bool { return runs.Load() >= 3 }, 2*time.Second, time.Millisecond)
	assert.Equal(t, int32(1), maxRunning.Load())
}

// Invalidate wakes the refresher at once, and until that run completes nothing from
// before the call is served.
func TestStartedInvalidateTriggersAnImmediateRun(t *testing.T) {
	c := NewChecker(testOptions())
	var runs atomic.Int32
	second := make(chan struct{})
	c.Register("startup", func(context.Context) error {
		if runs.Add(1) == 2 {
			<-second
		}
		return nil
	}, WithTimeout(time.Minute))
	startChecker(t, c, time.Hour)

	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, time.Millisecond)
	assert.Equal(t, int32(1), runs.Load())

	c.Invalidate()
	require.Eventually(t, func() bool { return runs.Load() == 2 }, 2*time.Second, time.Millisecond,
		"Invalidate must not wait out the hour-long interval")
	res := c.Evaluate()
	assert.False(t, res.Healthy, "the result from before Invalidate must not be served")
	assert.Equal(t, "not yet checked", res.Checks["startup"].Error)

	close(second)
	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, time.Millisecond)
}

// A run that began before Invalidate is discarded when it completes; the run Invalidate
// asked for decides the answer, and the discarded run leaves no failure behind.
func TestStartedRunOvertakenByInvalidateIsNotServed(t *testing.T) {
	var logs syncBuffer
	opts := testOptions()
	opts.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	c := NewChecker(opts)
	var runs atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	c.Register("database", func(context.Context) error {
		if runs.Add(1) == 1 {
			close(entered)
			<-release
			return Reason("database unreachable")
		}
		return nil
	}, WithTimeout(time.Minute))
	startChecker(t, c, time.Hour)

	<-entered
	c.Invalidate()
	close(release)

	require.Eventually(t, func() bool { return runs.Load() == 2 }, 2*time.Second, time.Millisecond)
	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, time.Millisecond)
	assert.NotContains(t, logs.String(), "health check failed", "an overtaken run is neither served nor logged")
	assert.True(t, c.Evaluate().Checks["database"].Since.IsZero())
}

// EvaluateFresh returns a result from a run that began after the call.
func TestEvaluateFreshWaitsForANewerRun(t *testing.T) {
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
	startChecker(t, c, time.Hour)

	assert.False(t, c.EvaluateFresh(context.Background()).Healthy)
	before := runs.Load()
	up.Store(true)
	assert.True(t, c.EvaluateFresh(context.Background()).Healthy, "the change is seen at once, not after the interval")
	assert.Greater(t, runs.Load(), before, "a run began after the call")
}

func TestEvaluateFreshReturnsOnContextDone(t *testing.T) {
	c := NewChecker(testOptions())
	release := make(chan struct{})
	defer close(release)
	c.Register("database", func(context.Context) error {
		<-release
		return nil
	}, WithTimeout(time.Minute))
	startChecker(t, c, time.Hour)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	res := c.EvaluateFresh(ctx)
	assert.False(t, res.Healthy)
	assert.Equal(t, "not yet checked", res.Checks["database"].Error)
}

func TestEvaluateFreshOnACheckerNeverStartedRunsOnDemand(t *testing.T) {
	c, _ := newTestChecker(testOptions())
	var runs atomic.Int32
	c.Register("database", func(context.Context) error {
		runs.Add(1)
		return nil
	})

	require.True(t, c.Evaluate().Healthy)
	require.True(t, c.EvaluateFresh(context.Background()).Healthy)
	assert.Equal(t, int32(2), runs.Load(), "the cached result is not reused")
}

// A result older than two intervals plus the longest check timeout is reported as
// stalled, so a stuck refresher never keeps a healthy answer alive.
func TestStartedStallGuard(t *testing.T) {
	c, clk := newTestChecker(testOptions())
	c.Register("database", passing, WithTimeout(5*time.Second))
	c.RegisterUnlogged("startup", passing)
	startChecker(t, c, time.Minute)
	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, time.Millisecond)

	clk.Advance(2*time.Minute + 5*time.Second)
	assert.True(t, c.Evaluate().Healthy, "at the limit the result is still served")

	clk.Advance(time.Millisecond)
	res := c.Evaluate()
	assert.False(t, res.Healthy)
	assert.Equal(t, UnhealthyStatus, res.Status)
	assert.Equal(t, CheckResult{Status: StatusDown, Error: "health check stalled"}, res.Checks["database"])
	assert.Equal(t, "health check stalled", res.Checks["startup"].Error)
	assert.Equal(t, http.StatusServiceUnavailable, serve(c, http.MethodGet).Code)
}

// Stop waits for a run in progress and the goroutine to return; nothing runs afterwards.
func TestStopWaitsForTheRefresherToExit(t *testing.T) {
	// In a synctest bubble, synctest.Wait returns only once every other goroutine is
	// blocked, so the assertion that Stop has not returned cannot run before a broken Stop
	// would have returned.
	synctest.Test(t, func(t *testing.T) {
		c := NewChecker(testOptions())
		var runs atomic.Int32
		entered := make(chan struct{})
		release := make(chan struct{})
		c.Register("database", func(context.Context) error {
			if runs.Add(1) == 1 {
				close(entered)
				<-release
			}
			return nil
		}, WithTimeout(time.Minute))
		require.NoError(t, c.Start(context.Background(), time.Millisecond))
		<-entered

		stopped := make(chan struct{})
		go func() {
			c.Stop()
			close(stopped)
		}()
		synctest.Wait()
		select {
		case <-c.bg.ctx.Done():
		default:
			t.Fatal("Stop never cancelled the refresher")
		}
		select {
		case <-stopped:
			t.Fatal("Stop returned while a run was still in progress")
		default:
		}
		close(release)
		<-stopped

		c.Invalidate()
		synctest.Wait()
		assert.Equal(t, int32(1), runs.Load(), "no run after Stop")
		c.Stop() // a second Stop is a no-op
	})
}

func TestStartedRefresherStopsWithItsContext(t *testing.T) {
	c := NewChecker(testOptions())
	c.Register("database", passing)
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, c.Start(ctx, time.Millisecond))
	t.Cleanup(c.Stop)
	cancel()

	// Without calling Stop: the goroutine must end on its parent context alone.
	select {
	case <-c.bg.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the refresher did not stop with its context")
	}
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
	require.NoError(t, c.Start(ctx, time.Millisecond))
	t.Cleanup(c.Stop)

	select {
	case <-c.bg.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the refresher did not stop with its ended context")
	}
	assert.Zero(t, runs.Load(), "no check runs once the context has ended")
}

// Very long check timeouts must not overflow the stall limit and report a result that
// was just published as stalled.
func TestStallLimitDoesNotOverflow(t *testing.T) {
	c := NewChecker(testOptions())
	c.Register("database", passing, WithTimeout(time.Duration(math.MaxInt64)))
	startChecker(t, c, 3*time.Second)

	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, time.Millisecond,
		"a fresh result is served, not reported as stalled")
	c.mu.Lock()
	limit := c.stallAfterLocked()
	c.mu.Unlock()
	assert.Equal(t, time.Duration(math.MaxInt64), limit)
}

func TestStopOnACheckerNeverStartedDoesNothing(t *testing.T) {
	c := NewChecker(testOptions())
	c.Register("database", passing)
	c.Stop()
	assert.True(t, c.Evaluate().Healthy, "a Checker never started still evaluates on demand")
}

func TestStartRejectsNonPositiveInterval(t *testing.T) {
	c := NewChecker(testOptions())
	assert.ErrorIs(t, c.Start(context.Background(), 0), errInvalidInterval)
	assert.ErrorIs(t, c.Start(context.Background(), -time.Second), errInvalidInterval)
	c.Register("database", passing)
	assert.True(t, c.Evaluate().Healthy, "a rejected Start leaves the Checker evaluating on demand")
}

func TestStartTwiceKeepsOneRefresher(t *testing.T) {
	c := NewChecker(testOptions())
	var runs atomic.Int32
	c.Register("database", func(context.Context) error {
		runs.Add(1)
		return nil
	})
	startChecker(t, c, time.Hour)
	c.mu.Lock()
	first := c.bg
	c.mu.Unlock()
	require.NoError(t, c.Start(context.Background(), time.Millisecond))

	c.mu.Lock()
	second := c.bg
	c.mu.Unlock()
	assert.Same(t, first, second, "the second Start keeps the running refresher")
	assert.Equal(t, time.Hour, second.interval, "the second Start leaves the interval unchanged")
	require.Eventually(t, func() bool { return c.Evaluate().Healthy }, 2*time.Second, time.Millisecond)
	assert.Equal(t, int32(1), runs.Load(), "one run, from the one refresher")
}
