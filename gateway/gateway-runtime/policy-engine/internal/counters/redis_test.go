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
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
	sdkcounters "github.com/wso2/api-platform/sdk/core/counters"
)

var costKey = sdkcounters.Key{Namespace: "cost", ID: "llmProvider=openai|model=gpt-4o", Window: november}

func newRedisDouble() (*storetest.Redis, *counterstore.Redis) {
	mock := storetest.New()
	return mock, counterstore.NewRedisWithBackend(mock, "{apip}:", time.Hour)
}

// stored is a counter's value in Redis.
func stored(t *testing.T, store *counterstore.Redis, k sdkcounters.Key) float64 {
	t.Helper()
	totals, err := store.Totals(context.Background(), k.Namespace, k.ID)
	require.NoError(t, err)
	var total float64
	for _, found := range totals {
		total += found.Total
	}
	return total
}

func total(s *Service, k sdkcounters.Key) float64 {
	v, _ := s.Total(k)
	return v
}

func TestARedisDropKeepsEverythingForRedis(t *testing.T) {
	ctx := context.Background()
	mock, store := newRedisDouble()
	s := NewService("engine-1", 0)
	syncer := &Syncer{Service: s, Timeout: time.Second}

	s.Add(key("a"), 1)
	s.Add(costKey, 0.5)
	require.NoError(t, syncer.syncRedis(ctx, store))
	assert.Equal(t, 1.0, total(s, key("a")))

	mock.SetDown(true)
	s.Add(key("a"), 2)
	s.Add(costKey, 0.25)
	require.Error(t, syncer.syncRedis(ctx, store)) // this report waits
	s.Add(key("a"), 4)
	s.Add(costKey, 0.125)
	require.Error(t, syncer.syncRedis(ctx, store), "still down")
	assert.Equal(t, 7.0, total(s, key("a")), "what is not in Redis yet still counts here")

	mock.SetDown(false)
	require.NoError(t, syncer.syncRedis(ctx, store)) // the report that waited
	require.NoError(t, syncer.syncRedis(ctx, store)) // what was counted since
	assert.Equal(t, 7.0, stored(t, store, key("a")))
	assert.Equal(t, 0.875, stored(t, store, costKey))
	assert.Equal(t, 7.0, total(s, key("a")))
}

// lostReply applies a report and then fails, as a reply lost on the way does.
type lostReply struct {
	*counterstore.Redis
	lose bool
}

func (l *lostReply) Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	totals, err := l.Redis.Sync(ctx, source, reportID, adds, keys)
	if l.lose && len(adds) > 0 {
		l.lose = false
		return nil, errors.New("i/o timeout")
	}
	return totals, err
}

func TestAReportRedisAppliedBeforeFailingIsCountedOnce(t *testing.T) {
	ctx := context.Background()
	_, store := newRedisDouble()
	s := NewService("engine-1", 0)
	syncer := &Syncer{Service: s, Timeout: time.Second}
	flaky := &lostReply{Redis: store, lose: true}

	s.Add(key("a"), 1)
	s.Add(costKey, 0.5)
	require.Error(t, syncer.syncRedis(ctx, flaky))
	require.NoError(t, syncer.syncRedis(ctx, flaky))

	assert.Equal(t, 1.0, stored(t, store, key("a")))
	assert.Equal(t, 0.5, stored(t, store, costKey))
	assert.Equal(t, 1.0, total(s, key("a")))
}

// With Redis set up an engine never connects to the controller, not even while Redis does
// not answer: what it counts meanwhile waits for Redis.
func TestWithRedisSetUpNothingGoesToTheController(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}}
	dialer := startStub(t, stub)
	mock, store := newRedisDouble()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var dials atomic.Int32
	engines := []*Service{NewService("engine-1", 0), NewService("engine-2", 0)}
	for _, s := range engines {
		syncer := &Syncer{
			Service: s, ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
			Interval: 5 * time.Millisecond, Timeout: time.Second, MaxBackoff: 20 * time.Millisecond,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			dialer: func(ctx context.Context, addr string) (net.Conn, error) {
				dials.Add(1)
				return dialer(ctx, addr)
			},
			Redis:      func(context.Context) (RedisStore, error) { return store, nil },
			RedisRetry: counterstore.RetryConfig{InitialDuration: 10 * time.Millisecond, ProgressionFactor: 1, MaxDuration: 10 * time.Millisecond},
		}
		go syncer.Run(ctx)
	}
	allSee := func(want float64) func() bool {
		return func() bool { return total(engines[0], key("a")) == want && total(engines[1], key("a")) == want }
	}

	engines[0].Add(key("a"), 0.75)
	engines[1].Add(key("a"), 0.25)
	require.Eventually(t, allSee(1), 5*time.Second, 5*time.Millisecond, "shared through Redis")

	mock.SetDown(true)
	engines[0].Add(key("a"), 1)
	time.Sleep(100 * time.Millisecond) // many syncs and retries
	engines[0].Add(key("a"), 2)
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 4.0, total(engines[0], key("a")), "the last shared total and its own since")
	assert.Equal(t, 1.0, total(engines[1], key("a")))
	assert.Zero(t, dials.Load(), "no connection to the controller")
	assert.Zero(t, stub.requests())

	mock.SetDown(false)
	require.Eventually(t, allSee(4), 5*time.Second, 5*time.Millisecond, "added once Redis answers")
	assert.Equal(t, 4.0, stored(t, store, key("a")))
	assert.Zero(t, dials.Load())
}

func TestAnEngineThatCannotConnectToRedisCountsUntilItCan(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}}
	dialer := startStub(t, stub)
	_, store := newRedisDouble()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reachable atomic.Bool
	var attempts atomic.Int32
	s := NewService("engine-1", 0)
	syncer := &Syncer{
		Service: s, ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
		Interval: 5 * time.Millisecond, Timeout: time.Second, MaxBackoff: 20 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), dialer: dialer,
		Redis: func(context.Context) (RedisStore, error) {
			attempts.Add(1)
			if !reachable.Load() {
				return (*counterstore.Redis)(nil), errors.New("connection refused")
			}
			return store, nil
		},
		RedisRetry: counterstore.RetryConfig{InitialDuration: 10 * time.Millisecond, ProgressionFactor: 1, MaxDuration: 10 * time.Millisecond},
	}
	s.Add(key("a"), 0.5)
	go syncer.Run(ctx)

	require.Eventually(t, func() bool { return attempts.Load() > 2 }, 5*time.Second, 5*time.Millisecond, "keeps trying")
	counted, synced := s.Total(key("a"))
	assert.Equal(t, 0.5, counted)
	assert.False(t, synced, "no shared total to start from")
	assert.Zero(t, stub.requests(), "nothing goes to the controller")

	reachable.Store(true)
	require.Eventually(t, func() bool {
		totals, err := store.Totals(context.Background(), "budget", "a")
		_, synced := s.Total(key("a"))
		return err == nil && len(totals) == 1 && totals[0].Total == 0.5 && synced
	}, 5*time.Second, 5*time.Millisecond, "added once Redis can be reached")
}

// An engine whose policies count nothing never connects to anything: not to Redis when
// [redis] is set up, and not to the gateway-controller when it is not. With
// budgets and AI cost tracking off no policy counts, so the counters cost such a gateway no
// connection. The first counter used starts the sync, which is the positive control: the
// same engine then does connect.
func TestAnEngineThatCountsNothingNeverConnects(t *testing.T) {
	for _, withRedis := range []bool{false, true} {
		t.Run(fmt.Sprintf("redis=%v", withRedis), func(t *testing.T) {
			stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}}
			dialer := startStub(t, stub)
			_, store := newRedisDouble()
			var controllerDials, redisConnects atomic.Int32
			service := NewService("engine-1", 0)
			syncer := &Syncer{
				Service: service, ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
				Interval: 5 * time.Millisecond, Timeout: time.Second, MaxBackoff: 20 * time.Millisecond,
				Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
				dialer: func(ctx context.Context, addr string) (net.Conn, error) {
					controllerDials.Add(1)
					return dialer(ctx, addr)
				},
			}
			if withRedis {
				syncer.Redis = func(context.Context) (RedisStore, error) {
					redisConnects.Add(1)
					return store, nil
				}
				syncer.RedisRetry = counterstore.RetryConfig{InitialDuration: 10 * time.Millisecond, ProgressionFactor: 1, MaxDuration: 10 * time.Millisecond}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go syncer.Run(ctx)

			time.Sleep(200 * time.Millisecond) // forty sync intervals with nothing counted
			assert.Zero(t, controllerDials.Load(), "no connection to the controller")
			assert.Zero(t, redisConnects.Load(), "no connection to Redis")
			assert.Zero(t, stub.requests())

			service.Add(key("a"), 1)
			require.Eventually(t, func() bool { return controllerDials.Load()+redisConnects.Load() > 0 },
				5*time.Second, 5*time.Millisecond, "the first counter used starts the sync")
			if withRedis {
				assert.Zero(t, controllerDials.Load(), "with Redis set up, only Redis is connected")
			} else {
				assert.Zero(t, redisConnects.Load())
			}
		})
	}
}
