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

// redisHarness drives a RedisStore by hand: each reconnect attempt waits on next, and the
// waits it asked for are recorded.
type redisHarness struct {
	s         *RedisStore
	redis     *storetest.Redis
	reachable atomic.Bool // whether connecting works
	next      chan bool
	mu        sync.Mutex
	waits     []time.Duration
}

// newRedisHarness starts a RedisStore on an in-memory Redis.
func newRedisHarness(t *testing.T, reachable bool) *redisHarness {
	t.Helper()
	h := &redisHarness{redis: storetest.New(), next: make(chan bool)}
	h.reachable.Store(reachable)
	connect := func(context.Context) (*counterstore.Redis, error) {
		if !h.reachable.Load() {
			return nil, errors.New("connection refused")
		}
		return h.direct(), nil
	}
	h.s = newRedisStore(connect, testRetry, nil)
	h.s.sleep = func(d time.Duration, stop <-chan struct{}) bool {
		h.mu.Lock()
		h.waits = append(h.waits, d)
		h.mu.Unlock()
		select {
		case v := <-h.next:
			return v
		case <-stop:
			return false
		}
	}
	t.Cleanup(func() { _ = h.s.Close() })
	h.s.start()
	return h
}

// direct is a connection to the in-memory Redis that does not go through the store.
func (h *redisHarness) direct() *counterstore.Redis {
	return counterstore.NewRedisWithBackend(h.redis, "test:", time.Hour)
}

// add counts delta through the store.
func (h *redisHarness) add(reportID string, delta float64) error {
	_, err := h.s.Sync(context.Background(), "engine-1", reportID, []counterproto.Add{{Key: spendKey, Delta: delta}}, nil)
	return err
}

// inRedis is spendKey's total, read straight from Redis.
func (h *redisHarness) inRedis(t *testing.T) float64 {
	t.Helper()
	totals, err := h.direct().Sync(context.Background(), "reader", "", nil, []counterproto.Key{spendKey})
	require.NoError(t, err)
	return totals[0].Total
}

func (h *redisHarness) attempts() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.waits)
}

// retry lets the next attempt to reach Redis run and, when it should succeed, waits for it.
func (h *redisHarness) retry(t *testing.T, back bool) {
	t.Helper()
	before := h.attempts()
	h.next <- true
	if back {
		require.Eventually(t, func() bool { return h.s.Redis() != nil }, time.Second, time.Millisecond)
		return
	}
	require.Eventually(t, func() bool { return h.attempts() > before }, time.Second, time.Millisecond)
	require.Nil(t, h.s.Redis())
}

// A controller whose Redis cannot be reached at start still starts, and connects once it
// can; until then it reads and counts nothing.
func TestRedisStoreStartsWithoutRedisAndConnectsLater(t *testing.T) {
	h := newRedisHarness(t, false)
	require.Nil(t, h.s.Redis())
	assert.Error(t, h.add("r1", 10))
	_, err := h.s.Totals(context.Background(), spendKey.Namespace, spendKey.ID)
	assert.Error(t, err)

	h.retry(t, false)
	h.reachable.Store(true)
	h.retry(t, true)

	assert.Equal(t, 0.0, h.inRedis(t), "nothing was counted here to be added")
	require.NoError(t, h.add("r1", 10), "the engine sends it again")
	assert.Equal(t, 10.0, h.inRedis(t))
}

func TestRedisStoreCountsNothingItselfWhileRedisIsAway(t *testing.T) {
	h := newRedisHarness(t, true)
	require.NoError(t, h.add("r1", 100))

	h.redis.SetDown(true)
	h.reachable.Store(false)
	assert.Error(t, h.add("r2", 5))
	assert.Error(t, h.add("r3", 5))
	require.Nil(t, h.s.Redis())

	h.redis.SetDown(false)
	h.reachable.Store(true)
	h.retry(t, true)
	assert.Equal(t, 100.0, h.inRedis(t))
}

func TestRedisStoreWaitsLongerAfterEachFailedAttempt(t *testing.T) {
	h := newRedisHarness(t, false)
	for i := 0; i < 4; i++ {
		h.next <- true
	}
	require.Eventually(t, func() bool { return h.attempts() == 5 }, time.Second, time.Millisecond)
	h.mu.Lock()
	defer h.mu.Unlock()
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second}, h.waits)
}

func TestRedisStoreCloseStopsReconnecting(t *testing.T) {
	h := newRedisHarness(t, false)
	require.NoError(t, h.s.Close())
	require.NoError(t, h.s.Close())
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	assert.True(t, h.s.closed)
}
