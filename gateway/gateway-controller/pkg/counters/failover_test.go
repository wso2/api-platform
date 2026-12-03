/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package counters

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

var testRetry = config.CountersRedisRetryConfig{InitialDuration: time.Second, ProgressionFactor: 2, MaxDuration: 5 * time.Second}

var spendKey = counterproto.Key{Namespace: "budget", ID: "project-x-monthly", Window: november.Unix()}

// failoverHarness drives a Failover by hand: each reconnect attempt waits on next, and
// the waits it asked for are recorded.
type failoverHarness struct {
	f     *Failover
	redis *storetest.Redis
	next  chan bool
	mu    sync.Mutex
	waits []time.Duration
}

// newFailoverHarness starts a Failover on an in-memory Redis. reachable says whether connecting
// works; a test flips it to bring Redis back.
func newFailoverHarness(t *testing.T, reachable *atomic.Bool) *failoverHarness {
	t.Helper()
	h := &failoverHarness{redis: storetest.New(), next: make(chan bool)}
	connect := func(context.Context) (*counterstore.Redis, error) {
		if !reachable.Load() {
			return nil, errors.New("connection refused")
		}
		return counterstore.NewRedisWithBackend(h.redis, "test:", time.Hour), nil
	}
	h.f = newFailover(connect, testRetry, time.Hour, nil)
	h.f.sleep = func(d time.Duration, stop <-chan struct{}) bool {
		h.mu.Lock()
		h.waits = append(h.waits, d)
		h.mu.Unlock()
		select {
		case go_ := <-h.next:
			return go_
		case <-stop:
			return false
		}
	}
	t.Cleanup(func() { _ = h.f.Close() })
	h.f.start()
	return h
}

func (h *failoverHarness) sync(t *testing.T, reportID string, delta float64) float64 {
	t.Helper()
	var adds []counterproto.Add
	if delta != 0 {
		adds = []counterproto.Add{{Key: spendKey, Delta: delta}}
	}
	totals, err := h.f.Sync(context.Background(), "engine-1", reportID, adds, []counterproto.Key{spendKey})
	require.NoError(t, err)
	require.Len(t, totals, 1)
	return totals[0].Total
}

func (h *failoverHarness) isDown() bool {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	return h.f.down
}

// redisTotal reads the total straight from Redis.
func (h *failoverHarness) redisTotal(t *testing.T) float64 {
	t.Helper()
	h.redis.SetDown(false) // read even while the store is taken away
	r := counterstore.NewRedisWithBackend(h.redis, "test:", time.Hour)
	totals, err := r.Sync(context.Background(), "reader", "", nil, []counterproto.Key{spendKey})
	require.NoError(t, err)
	return totals[0].Total
}

// A controller whose Redis cannot be reached at start still starts: it counts in memory
// and, once Redis can be reached, adds what it counted.
func TestFailoverStartsInMemoryWhenRedisIsAway(t *testing.T) {
	var reachable atomic.Bool
	h := newFailoverHarness(t, &reachable)
	require.True(t, h.isDown())

	assert.Equal(t, 10.0, h.sync(t, "r1", 10))
	assert.Equal(t, 15.0, h.sync(t, "r2", 5))

	h.next <- true // Redis still away
	require.Eventually(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.waits) >= 2 }, time.Second, time.Millisecond)
	assert.True(t, h.isDown())

	reachable.Store(true)
	h.next <- true
	require.Eventually(t, func() bool { return !h.isDown() }, time.Second, time.Millisecond)

	assert.Equal(t, 15.0, h.redisTotal(t), "what was counted in memory is added to Redis")
	assert.Equal(t, 18.0, h.sync(t, "r3", 3), "and Redis is used again")
	assert.Equal(t, 18.0, h.redisTotal(t))
}

// When Redis goes away, counting goes on in memory from the last totals Redis returned,
// so the limit is not reset; when it is back, what was counted meanwhile is added once.
func TestFailoverKeepsCountingFromTheLastTotalsWhenRedisGoesAway(t *testing.T) {
	var reachable atomic.Bool
	reachable.Store(true)
	h := newFailoverHarness(t, &reachable)
	require.False(t, h.isDown())
	assert.Equal(t, 100.0, h.sync(t, "r1", 100))

	h.redis.SetDown(true)
	reachable.Store(false)
	assert.Equal(t, 120.0, h.sync(t, "r2", 20), "counted from the last Redis total")
	require.True(t, h.isDown())
	assert.Equal(t, 125.0, h.sync(t, "r3", 5))
	assert.Equal(t, 125.0, h.sync(t, "r3", 5), "a resent report is counted once")
	assert.Equal(t, 125.0, h.sync(t, "", 0), "a read only returns the total")

	h.redis.SetDown(false)
	reachable.Store(true)
	h.next <- true
	require.Eventually(t, func() bool { return !h.isDown() }, time.Second, time.Millisecond)

	assert.Equal(t, 125.0, h.redisTotal(t), "Redis has every report once")
	assert.Equal(t, 126.0, h.sync(t, "r4", 1))
}

// A report Redis applied just before the connection failed is added again under its own
// report ID, so Redis does not count it twice.
func TestFailoverDoesNotAddAReportRedisAlreadyHas(t *testing.T) {
	var reachable atomic.Bool
	reachable.Store(true)
	h := newFailoverHarness(t, &reachable)
	assert.Equal(t, 40.0, h.sync(t, "r1", 40))

	// Redis applied r2, but the controller saw the call fail.
	h.f.mu.Lock()
	_, err := h.f.redis.Sync(context.Background(), "engine-1", "r2", []counterproto.Add{{Key: spendKey, Delta: 2}}, nil)
	require.NoError(t, err)
	h.f.goDownLocked()
	h.f.queueLocked("engine-1", "r2", []counterproto.Add{{Key: spendKey, Delta: 2}})
	h.f.mu.Unlock()

	h.next <- true
	require.Eventually(t, func() bool { return !h.isDown() }, time.Second, time.Millisecond)
	assert.Equal(t, 42.0, h.redisTotal(t))
}

// The wait before each attempt starts at initial_duration and is multiplied by
// progression_factor, up to max_duration.
func TestFailoverWaitsLongerAfterEachFailedAttempt(t *testing.T) {
	var reachable atomic.Bool
	h := newFailoverHarness(t, &reachable)
	for i := 0; i < 4; i++ {
		h.next <- true
	}
	require.Eventually(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.waits) == 5 }, time.Second, time.Millisecond)
	h.mu.Lock()
	defer h.mu.Unlock()
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}, h.waits)
}

// Close stops reconnecting.
func TestFailoverCloseStopsReconnecting(t *testing.T) {
	var reachable atomic.Bool
	h := newFailoverHarness(t, &reachable)
	require.NoError(t, h.f.Close())
	require.NoError(t, h.f.Close())
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	assert.True(t, h.f.closed)
}

// A budget cleared while Redis is away is cleared in memory at once and in Redis when it
// is back, before what was counted afterwards is added.
func TestFailoverDeleteWhileRedisIsAway(t *testing.T) {
	var reachable atomic.Bool
	reachable.Store(true)
	h := newFailoverHarness(t, &reachable)
	assert.Equal(t, 100.0, h.sync(t, "r1", 100))

	h.redis.SetDown(true)
	reachable.Store(false)
	assert.Equal(t, 105.0, h.sync(t, "r2", 5))
	require.True(t, h.isDown())

	require.NoError(t, h.f.Delete(context.Background(), spendKey.Namespace, spendKey.ID))
	assert.Equal(t, 0.0, h.sync(t, "", 0), "cleared in memory at once")
	assert.Equal(t, 2.0, h.sync(t, "r3", 2), "counting starts again from nothing")

	h.redis.SetDown(false)
	reachable.Store(true)
	h.next <- true
	require.Eventually(t, func() bool { return !h.isDown() }, time.Second, time.Millisecond)
	assert.Equal(t, 2.0, h.redisTotal(t), "Redis was cleared, then given what came after")
}

// slowRedis makes the first sync (the one that adds what was counted meanwhile) wait until
// released, like a slow Redis.
type slowRedis struct {
	*storetest.Redis
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (s *slowRedis) Sync(ctx context.Context, keys []string, args []any) ([]string, error) {
	s.once.Do(func() {
		close(s.entered)
		<-s.release
	})
	return s.Redis.Sync(ctx, keys, args)
}

// While the controller adds what it counted to a slow Redis, reports keep being counted
// in memory without waiting for it.
func TestFailoverKeepsCountingWhileFlushingToASlowRedis(t *testing.T) {
	var reachable atomic.Bool
	mock := storetest.New()
	slow := &slowRedis{Redis: mock, entered: make(chan struct{}), release: make(chan struct{})}
	connect := func(context.Context) (*counterstore.Redis, error) {
		if !reachable.Load() {
			return nil, errors.New("connection refused")
		}
		return counterstore.NewRedisWithBackend(slow, "test:", time.Hour), nil
	}
	f := newFailover(connect, testRetry, time.Hour, nil)
	next := make(chan bool)
	f.sleep = func(_ time.Duration, stop <-chan struct{}) bool {
		select {
		case v := <-next:
			return v
		case <-stop:
			return false
		}
	}
	t.Cleanup(func() { _ = f.Close() })
	f.start()
	sync := func(id string, delta float64) float64 {
		totals, err := f.Sync(context.Background(), "engine-1", id, []counterproto.Add{{Key: spendKey, Delta: delta}}, []counterproto.Key{spendKey})
		require.NoError(t, err)
		return totals[0].Total
	}
	require.Equal(t, 10.0, sync("r1", 10))

	reachable.Store(true)
	next <- true
	<-slow.entered // flushing, Redis is slow

	done := make(chan float64)
	go func() { done <- sync("r2", 5) }()
	select {
	case total := <-done:
		assert.Equal(t, 15.0, total)
	case <-time.After(time.Second):
		t.Error("counting waited for the flush to the slow Redis")
	}
	close(slow.release)
	require.Eventually(t, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return !f.down }, 2*time.Second, time.Millisecond)

	r := counterstore.NewRedisWithBackend(mock, "test:", time.Hour)
	totals, err := r.Sync(context.Background(), "reader", "", nil, []counterproto.Key{spendKey})
	require.NoError(t, err)
	assert.Equal(t, 15.0, totals[0].Total, "what was counted during the flush is added too")
}

// An engine that counted in Redis itself sends the totals it read there: a controller that
// cannot reach Redis counts from them, so a limit is not reset, and adds only what it
// counted to Redis once it is back.
func TestFailoverCountsFromWhatAnEngineReadInRedis(t *testing.T) {
	var reachable atomic.Bool
	h := newFailoverHarness(t, &reachable)
	engine := &service{store: NewRouting(h.f, NewCostStore(slog.Default())), logger: slog.Default()}
	read := 42.5
	count := func(id string, add float64) float64 {
		t.Helper()
		resp := engine.count(context.Background(), &counterproto.SyncRequest{ID: id,
			Counters: map[string]counterproto.Counter{spendKey.Text(): {Add: add, InRedis: &read}}})
		require.True(t, resp.OK)
		return resp.Totals[spendKey.Text()]
	}

	assert.Equal(t, 43.0, count("engine-1/1", 0.5))
	assert.Equal(t, 43.75, count("engine-1/2", 0.75), "the same reading again adds nothing")
	read = 40 // an engine that read earlier does not lower it
	assert.Equal(t, 43.75, count("engine-1/3", 0))

	reachable.Store(true)
	h.next <- true
	require.Eventually(t, func() bool { return !h.isDown() }, 5*time.Second, time.Millisecond)
	assert.Equal(t, 1.25, h.redisTotal(t), "what the engine read is already there")
}

// The outage may show first on the very report that carries the engine's reading.
func TestFailoverCountsFromTheReadingWhenTheSameReportFindsRedisGone(t *testing.T) {
	var reachable atomic.Bool
	reachable.Store(true)
	h := newFailoverHarness(t, &reachable)
	h.redis.SetDown(true)
	h.f.StartFrom([]counterproto.Total{{Key: spendKey, Total: 10}})

	assert.Equal(t, 11.0, h.sync(t, "1", 1))
}
