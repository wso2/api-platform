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

package dbcheck

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

// pingFunc adapts a function to the Pool interface, with a pool that is never
// saturated.
type pingFunc func(ctx context.Context) error

func (f pingFunc) PingContext(ctx context.Context) error { return f(ctx) }

func (f pingFunc) Stats() sql.DBStats { return sql.DBStats{} }

// databaseSettings returns the default database check settings with the given check
// timeout.
func databaseSettings(checkTimeout time.Duration) config.HealthDatabaseConfig {
	return config.HealthDatabaseConfig{
		CheckTimeout:   checkTimeout,
		StartupWait:    5 * time.Minute,
		FailureWindow:  30 * time.Second,
		FailureRatio:   0.5,
		MinAttempts:    5,
		IdlePeriod:     10 * time.Second,
		PoolSaturation: 0.9,
		PoolWaitLimit:  5 * time.Second,
	}
}

// idleClock returns a clock that moves past the idle period on every reading, so each
// evaluation of a database check without traffic pings.
func idleClock() func() time.Time {
	var mu sync.Mutex
	t := time.Date(2026, 10, 29, 9, 0, 0, 0, time.UTC)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		t = t.Add(time.Minute)
		return t
	}
}

// newIdleDatabaseCheck returns a database check with no traffic, which pings on every
// call.
func newIdleDatabaseCheck(db Pool, checkTimeout time.Duration) health.CheckFunc {
	return New(db, nil, databaseSettings(checkTimeout), idleClock()).Check
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestChecker returns a checker, evaluating on demand, with only the database check,
// a short timeout and no caching, so every evaluation pings.
func newTestChecker(db Pool) *health.Checker {
	c := health.NewChecker(health.Options{
		HealthyStatus: "healthy",
		CacheTTL:      time.Nanosecond,
	})
	c.Register("database", newIdleDatabaseCheck(db, 200*time.Millisecond), health.WithTimeout(200*time.Millisecond))
	return c
}

type renderedCheck struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Since  string `json:"since"`
}

type renderedBody struct {
	Status string                   `json:"status"`
	Checks map[string]renderedCheck `json:"checks"`
}

func evaluate(t *testing.T, c *health.Checker) (renderedBody, string) {
	t.Helper()
	raw, err := health.RenderBody(c.Evaluate())
	require.NoError(t, err)
	var b renderedBody
	require.NoError(t, json.Unmarshal(raw, &b))
	return b, string(raw)
}

// testClock is a manually advanced clock, safe for concurrent use.
type testClock struct {
	mu    sync.Mutex
	start time.Time
	t     time.Time
}

func newTestClock() *testClock {
	start := time.Date(2026, 10, 29, 9, 0, 0, 0, time.UTC)
	return &testClock{start: start, t: start}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// Elapsed is how far the clock has been advanced.
func (c *testClock) Elapsed() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t.Sub(c.start)
}

// fakePool is a database pool whose ping result and statistics the test controls.
type fakePool struct {
	mu      sync.Mutex
	pingErr error
	stats   sql.DBStats
	pings   atomic.Int32
}

func (p *fakePool) PingContext(context.Context) error {
	p.pings.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pingErr
}

func (p *fakePool) Stats() sql.DBStats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stats
}

func (p *fakePool) setPingErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pingErr = err
}

func (p *fakePool) setUsage(inUse, maxOpen int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.InUse, p.stats.MaxOpenConnections = inUse, maxOpen
}

// wait records n more callers having waited for a connection.
func (p *fakePool) wait(n int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stats.WaitCount += n
}

// checkFixture is a database check over a fake pool and a window driven by a test clock.
type checkFixture struct {
	clk    *testClock
	pool   *fakePool
	window *observe.Window
	check  health.CheckFunc
}

func newCheckFixture() *checkFixture {
	clk := newTestClock()
	settings := databaseSettings(2 * time.Second)
	f := &checkFixture{clk: clk, pool: &fakePool{}, window: observe.NewWindow(settings.FailureWindow, clk.Now)}
	f.check = New(f.pool, f.window, settings, clk.Now).Check
	return f
}

// traffic records n application operations ending with err.
func (f *checkFixture) traffic(n int, err error) {
	for i := 0; i < n; i++ {
		f.window.Record(context.Background(), err)
	}
}

func (f *checkFixture) evaluate() error {
	return f.check(context.Background())
}

func TestDatabaseCheckBusyInstanceNeverPings(t *testing.T) {
	f := newCheckFixture()
	for i := 0; i < 40; i++ {
		f.traffic(10, nil)
		require.NoError(t, f.evaluate())
		f.clk.Advance(3 * time.Second)
	}
	assert.Zero(t, f.pool.pings.Load(), "health must add no database calls while traffic flows")
}

func TestDatabaseCheckFailureRatio(t *testing.T) {
	f := newCheckFixture()
	f.traffic(2, driver.ErrBadConn)
	f.traffic(2, nil)
	require.NoError(t, f.evaluate(), "below min_attempts with no decision yet, the check pings")
	assert.Equal(t, int32(1), f.pool.pings.Load())

	f.clk.Advance(time.Second)
	f.traffic(1, nil)
	assert.NoError(t, f.evaluate(), "two failures in five attempts is below the ratio")

	f.clk.Advance(time.Second)
	f.traffic(1, driver.ErrBadConn)
	assert.Equal(t, ErrUnreachable, f.evaluate(), "three failures in six attempts reaches the ratio")
	assert.Equal(t, int32(1), f.pool.pings.Load(), "decided from traffic alone")
}

func TestDatabaseCheckTimeoutReason(t *testing.T) {
	f := newCheckFixture()
	f.traffic(5, &pgconn.ConnectError{Config: &pgconn.Config{}})
	f.traffic(1, &netTimeout{})

	err := f.evaluate()

	assert.EqualError(t, err, "timed out after 2s")
	var reason health.Reason
	assert.ErrorAs(t, err, &reason)
}

func TestDatabaseCheckRecoversAsFailuresAgeOut(t *testing.T) {
	f := newCheckFixture()
	f.traffic(10, driver.ErrBadConn)
	require.Error(t, f.evaluate())

	for i := 0; i < 11; i++ {
		f.clk.Advance(3 * time.Second)
		f.traffic(5, nil)
	}
	assert.NoError(t, f.evaluate())
	assert.Zero(t, f.pool.pings.Load())
}

func TestDatabaseCheckQueryErrorsNeverCount(t *testing.T) {
	f := newCheckFixture()
	f.traffic(20, &pgconn.PgError{Code: "23505"})
	f.traffic(20, sql.ErrNoRows)
	f.traffic(20, context.DeadlineExceeded)

	assert.NoError(t, f.evaluate())
}

func TestDatabaseCheckIdlePingsOncePerIdlePeriod(t *testing.T) {
	f := newCheckFixture()
	f.pool.setPingErr(errors.New("connection refused"))

	assert.ErrorIs(t, f.evaluate(), ErrUnreachable)
	for i := 0; i < 3; i++ {
		f.clk.Advance(3 * time.Second)
		assert.ErrorIs(t, f.evaluate(), ErrUnreachable, "the last decision stands between pings")
	}
	assert.Equal(t, int32(1), f.pool.pings.Load())

	f.pool.setPingErr(nil)
	f.clk.Advance(time.Second)
	assert.NoError(t, f.evaluate(), "the next idle period pings again")
	assert.Equal(t, int32(2), f.pool.pings.Load())
}

// Traffic too thin to decide from does not keep a decision standing: the check still
// pings once per idle period, so it sees both an outage and a recovery.
func TestDatabaseCheckThinTrafficStillPingsEachIdlePeriod(t *testing.T) {
	f := newCheckFixture()
	require.NoError(t, f.evaluate(), "the first ping decides up")
	require.Equal(t, int32(1), f.pool.pings.Load())

	// The database dies; one failing query every 8 s never reaches min_attempts.
	f.pool.setPingErr(driver.ErrBadConn)
	for i := 0; i < 4; i++ {
		f.clk.Advance(8 * time.Second)
		f.traffic(1, driver.ErrBadConn)
		f.evaluate()
	}
	assert.ErrorIs(t, f.evaluate(), ErrUnreachable)
	pings := f.pool.pings.Load()
	assert.Equal(t, int32(3), pings, "one ping per idle period, not one per evaluation")

	// It recovers; one successful query every 8 s still lets a ping see it.
	f.pool.setPingErr(nil)
	for i := 0; i < 2; i++ {
		f.clk.Advance(8 * time.Second)
		f.traffic(1, nil)
		f.evaluate()
	}
	assert.NoError(t, f.evaluate())
}

// With enough traffic to decide from, the check adds no pings.
func TestDatabaseCheckBusyTrafficAddsNoPings(t *testing.T) {
	f := newCheckFixture()
	for i := 0; i < 4; i++ {
		f.traffic(5, nil)
		require.NoError(t, f.evaluate())
		f.clk.Advance(11 * time.Second)
	}
	assert.Zero(t, f.pool.pings.Load())
}

func TestDatabaseCheckPoolExhaustion(t *testing.T) {
	f := newCheckFixture()
	f.traffic(10, nil)
	require.NoError(t, f.evaluate(), "sets the wait baseline")
	f.pool.setUsage(9, 10)
	f.pool.wait(1)

	assert.NoError(t, f.evaluate(), "saturation has only just started")
	f.clk.Advance(4 * time.Second)
	f.traffic(10, nil)
	f.pool.wait(1)
	assert.NoError(t, f.evaluate(), "a burst shorter than the wait limit")
	f.clk.Advance(time.Second)
	f.pool.wait(1)
	assert.Equal(t, ErrPoolExhausted, f.evaluate(), "a warning, not a failure (see health.Warning)")
	f.pool.wait(1)
	assert.EqualError(t, f.evaluate(), "database connection pool exhausted")

	f.pool.setUsage(8, 10)
	f.pool.wait(1)
	assert.NoError(t, f.evaluate(), "recovered once usage drops below the threshold")
	f.pool.setUsage(10, 10)
	f.pool.wait(1)
	require.NoError(t, f.evaluate())
	f.clk.Advance(4 * time.Second)
	f.pool.wait(1)
	assert.NoError(t, f.evaluate(), "a new saturation starts a new wait")
}

// A busy pool that still serves every caller at once is not exhausted, however long it
// stays busy; once callers stop waiting, the wait starts over.
func TestDatabaseCheckPoolSaturationNeedsWaiters(t *testing.T) {
	f := newCheckFixture()
	f.traffic(10, nil)
	f.pool.setUsage(10, 10)
	f.pool.wait(7) // waits from before the first evaluation are only the baseline
	require.NoError(t, f.evaluate())
	for i := 0; i < 3; i++ {
		f.clk.Advance(3 * time.Second)
		f.traffic(10, nil)
		assert.NoError(t, f.evaluate(), "no caller is waiting")
	}

	f.pool.wait(1)
	require.NoError(t, f.evaluate())
	f.clk.Advance(3 * time.Second)
	f.pool.wait(1)
	require.NoError(t, f.evaluate())
	f.clk.Advance(3 * time.Second)
	assert.NoError(t, f.evaluate(), "no new waiters, so the saturation timer resets")
	f.pool.wait(1)
	assert.NoError(t, f.evaluate(), "a new saturation starts a new wait")
}

func TestSaturationThresholdToleratesFloatError(t *testing.T) {
	assert.Equal(t, 7, saturationThreshold(0.7, 10))
	assert.Equal(t, 8, saturationThreshold(0.71, 10))
	assert.Equal(t, 23, saturationThreshold(0.9, 25))
}

func TestDatabaseCheckPoolRuleSkippedForSingleAndUnlimitedPools(t *testing.T) {
	for _, maxOpen := range []int{0, 1} {
		f := newCheckFixture()
		f.traffic(10, nil)
		f.pool.setUsage(maxOpen, maxOpen)
		require.NoError(t, f.evaluate())
		f.clk.Advance(time.Minute)
		f.traffic(10, nil)
		assert.NoError(t, f.evaluate(), "max open %d", maxOpen)
	}
}

func TestDatabaseCheckPoolRuleKeepsConnectionReason(t *testing.T) {
	f := newCheckFixture()
	f.pool.setUsage(10, 10)
	require.NoError(t, f.evaluate())
	f.pool.wait(1)
	require.NoError(t, f.evaluate())
	f.clk.Advance(6 * time.Second)
	f.pool.wait(1)
	f.traffic(10, driver.ErrBadConn)

	assert.Equal(t, ErrUnreachable, f.evaluate())
}

// With a real pool, the check's own ping marks the shared window's last ping time
// without looking like application traffic or counting as an attempt.
func TestDatabaseCheckOwnPingIsNotTraffic(t *testing.T) {
	clk := newTestClock()
	settings := databaseSettings(2 * time.Second)
	window := observe.NewWindow(settings.FailureWindow, clk.Now)
	db, err := storage.Open(storage.BackendConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "gw.db"),
		Window: window}, discardLogger())
	require.NoError(t, err)
	defer db.Close()
	clk.Advance(time.Minute)
	check := New(db.GetDB(), window, settings, clk.Now).Check

	before := window.Snapshot(clk.Now())
	require.NoError(t, check(context.Background()))
	after := window.Snapshot(clk.Now())

	assert.Equal(t, before.Attempts, after.Attempts)
	assert.Equal(t, before.LastActivity, after.LastActivity)
	assert.Equal(t, clk.Now(), after.LastPing)

	clk.Advance(3 * time.Second)
	require.NoError(t, check(context.Background()))
	assert.Equal(t, after.LastPing, window.Snapshot(clk.Now()).LastPing, "no second ping within the idle period")
}

// netTimeout is a network error that reports a timeout.
type netTimeout struct{}

func (*netTimeout) Error() string   { return "i/o timeout" }
func (*netTimeout) Timeout() bool   { return true }
func (*netTimeout) Temporary() bool { return true }

func TestDatabaseCheckUp(t *testing.T) {
	b, raw := evaluate(t, newTestChecker(pingFunc(func(context.Context) error { return nil })))

	assert.Equal(t, "healthy", b.Status)
	assert.NotContains(t, raw, "component")
	assert.Equal(t, "up", b.Checks["database"].Status)
}

func TestDatabaseCheckUnreachableHidesDriverError(t *testing.T) {
	driverErr := errors.New("failed to connect to host=gw-db.internal user=gateway password=s3cret: connection refused")

	b, raw := evaluate(t, newTestChecker(pingFunc(func(context.Context) error { return driverErr })))

	assert.Equal(t, "unhealthy", b.Status)
	db := b.Checks["database"]
	assert.Equal(t, "down", db.Status)
	assert.Equal(t, "database unreachable", db.Error)
	assert.NotEmpty(t, db.Since)
	for _, leak := range []string{"gw-db.internal", "gateway password", "s3cret", "connection refused"} {
		assert.NotContains(t, raw, leak)
	}
}

func TestDatabaseCheckKeepsDriverErrorAsCause(t *testing.T) {
	driverErr := errors.New("connection refused")

	err := newIdleDatabaseCheck(pingFunc(func(context.Context) error { return driverErr }), time.Second)(context.Background())

	assert.ErrorIs(t, err, ErrUnreachable)
	assert.ErrorIs(t, err, driverErr)
}

func TestDatabaseCheckTimeout(t *testing.T) {
	b, _ := evaluate(t, newTestChecker(pingFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return errors.New("driver: canceling query due to user request")
	})))

	assert.Equal(t, renderedCheck{Status: "down", Error: "timed out after 200ms", Since: b.Checks["database"].Since},
		b.Checks["database"])
}

func TestDatabaseCheckDoesNotStackPingsOnHungDatabase(t *testing.T) {
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseDriver := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseDriver)
	entered := make(chan struct{}, 1)
	var pings atomic.Int32
	// A driver that ignores its context: the ping blocks until released.
	check := newIdleDatabaseCheck(pingFunc(func(context.Context) error {
		if pings.Add(1) == 1 {
			entered <- struct{}{}
		}
		<-release
		return nil
	}), time.Second)
	call := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		return check(ctx)
	}

	// The second call must come while the first ping is blocked in the driver.
	first := make(chan error, 1)
	go func() { first <- call() }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the first ping never reached the driver")
	}
	assert.ErrorIs(t, call(), context.DeadlineExceeded, "second call while the first ping hangs")
	assert.ErrorIs(t, <-first, context.DeadlineExceeded, "first call")
	assert.Equal(t, int32(1), pings.Load(), "no second ping while the first is still running")

	releaseDriver()
	require.Eventually(t, func() bool { return call() == nil }, 2*time.Second, 10*time.Millisecond,
		"the check must recover once the hung ping returns")
	assert.Equal(t, int32(2), pings.Load(), "exactly one new ping after the hung one returned")
}

func TestDatabaseCheckReportsHungPingAsTimeout(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	c := newTestChecker(pingFunc(func(context.Context) error {
		<-release
		return nil
	}))

	for i := 0; i < 3; i++ {
		b, _ := evaluate(t, c)
		assert.Equal(t, "down", b.Checks["database"].Status, "evaluation %d", i)
		assert.Equal(t, "timed out after 200ms", b.Checks["database"].Error, "evaluation %d", i)
	}
}

// A ping still in flight when Forget runs must not restore the decision Forget dropped:
// otherwise the next look, inside the idle period, would repeat a stale failure without
// pinging a database that has since recovered.
func TestDatabaseCheckForgetIsNotUndoneByAPingInFlight(t *testing.T) {
	clk := newTestClock()
	settings := databaseSettings(2 * time.Second)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var pings atomic.Int32
	var down atomic.Bool
	down.Store(true)
	chk := New(pingFunc(func(context.Context) error {
		if pings.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		if down.Load() {
			return errors.New("connection refused")
		}
		return nil
	}), observe.NewWindow(settings.FailureWindow, clk.Now), settings, clk.Now)

	done := make(chan error, 1)
	go func() { done <- chk.Check(context.Background()) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("the first ping never started")
	}
	chk.Forget()
	close(release)
	select {
	case err := <-done:
		require.ErrorIs(t, err, ErrUnreachable, "the in-flight ping still reports its own result")
	case <-time.After(2 * time.Second):
		t.Fatal("the in-flight ping never returned")
	}

	down.Store(false)
	assert.NoError(t, chk.Check(context.Background()), "the look after Forget pings afresh")
	assert.Equal(t, int32(2), pings.Load(), "a fresh ping after Forget")
}
