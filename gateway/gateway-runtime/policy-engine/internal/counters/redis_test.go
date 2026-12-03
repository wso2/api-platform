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

// throughController is what the next sync sends the controller.
func throughController(s *Service) *counterproto.SyncRequest {
	if batches := s.batches(viaController); len(batches) > 0 {
		return s.request(viaController, batches[0])
	}
	return &counterproto.SyncRequest{}
}

func TestAReportOnItsWayToRedisStaysForRedis(t *testing.T) {
	ctx := context.Background()
	mock, store := newRedisDouble()
	s := NewService("engine-1", 0)
	s.setDirect(true)
	syncer := &Syncer{Service: s, Timeout: time.Second}

	s.Add(key("a"), 1)
	s.Add(costKey, 0.5)
	require.NoError(t, syncer.syncRedis(ctx, store))
	assert.Equal(t, 1.0, total(s, key("a")))
	assert.False(t, s.controllerNeeded(), "Redis takes everything")

	s.Add(key("a"), 2)
	s.Add(costKey, 0.25)
	mock.SetDown(true)
	require.Error(t, syncer.syncRedis(ctx, store))
	s.setDirect(false)
	s.Add(key("a"), 4)
	s.Add(costKey, 0.125)

	req := throughController(s)
	inRedis := 1.0
	assert.Equal(t, map[string]counterproto.Counter{
		text(key("a")): {Add: 4, InRedis: &inRedis},
		text(costKey):  {Add: 0.125},
	}, req.Counters, "only what was added since, with the last total read from Redis")
	assert.Equal(t, 7.0, total(s, key("a")), "what waits for Redis still counts here")

	// The controller answers with its own total, which lacks what waits for Redis.
	s.apply(viaController, counterproto.Counted(req.ID, []counterproto.Total{{Key: wire(key("a")), Total: 5}}))
	assert.Equal(t, 7.0, total(s, key("a")))

	require.Error(t, syncer.syncRedis(ctx, store), "still down")
	assert.False(t, s.isDirect())

	mock.SetDown(false)
	s.Add(key("a"), 8)
	require.NoError(t, syncer.syncRedis(ctx, store))
	assert.True(t, s.isDirect())
	assert.False(t, s.controllerNeeded())
	assert.Equal(t, 11.0, stored(t, store, key("a")), "1, the 2 that waited and the 8 since; the 4 is the controller's")
	assert.Equal(t, 0.75, stored(t, store, costKey), "no cost goes both ways")
	assert.Equal(t, 11.0, total(s, key("a")))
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
	s.setDirect(true)
	syncer := &Syncer{Service: s, Timeout: time.Second}
	flaky := &lostReply{Redis: store, lose: true}

	s.Add(key("a"), 1)
	s.Add(costKey, 0.5)
	require.Error(t, syncer.syncRedis(ctx, flaky))
	s.setDirect(false)
	require.NoError(t, syncer.syncRedis(ctx, flaky))

	assert.Equal(t, 1.0, stored(t, store, key("a")))
	assert.Equal(t, 0.5, stored(t, store, costKey))
	assert.Equal(t, 1.0, total(s, key("a")))
}

func TestAReportOnItsWayToTheControllerStaysForTheController(t *testing.T) {
	ctx := context.Background()
	_, store := newRedisDouble()
	s := NewService("engine-1", 0)
	syncer := &Syncer{Service: s, Timeout: time.Second}

	s.Add(key("a"), 1)
	sent := throughController(s) // no answer yet
	s.Add(key("a"), 2)
	s.Total(key("b"))

	require.NoError(t, syncer.syncRedis(ctx, store))
	assert.Equal(t, 2.0, stored(t, store, key("a")), "what the controller has is not written")
	assert.True(t, s.controllerNeeded())

	again := throughController(s)
	assert.Equal(t, sent.ID, again.ID)
	assert.Equal(t, sent.Counters, again.Counters, "the report as it was, and nothing else")

	s.apply(viaController, counterproto.Counted(again.ID, []counterproto.Total{{Key: wire(key("a")), Total: 99}}))
	assert.False(t, s.controllerNeeded())
	assert.Equal(t, 2.0, total(s, key("a")), "Redis' totals are the ones used")
}

// An engine that reaches Redis syncs with it and never connects to the controller; when
// Redis goes away it uses the controller, and when Redis returns it goes back and closes
// the stream.
func TestSyncerUsesTheControllerOnlyWhileRedisCannotBeReached(t *testing.T) {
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
	quiet := func(requests func() int) bool {
		before := requests()
		time.Sleep(50 * time.Millisecond)
		return requests() == before
	}
	require.Eventually(t, func() bool { return quiet(stub.requests) }, 5*time.Second, 5*time.Millisecond)
	connected, requests := dials.Load(), stub.requests()
	engines[0].Add(key("a"), 1)
	require.Eventually(t, allSee(2), 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, connected, dials.Load(), "no connection to the controller while Redis is up")
	assert.Equal(t, requests, stub.requests())

	mock.SetDown(true)
	require.Eventually(t, func() bool { return !engines[0].isDirect() && stub.requests() > requests }, 5*time.Second, 5*time.Millisecond,
		"the controller takes over")

	mock.SetDown(false)
	require.Eventually(t, func() bool { return engines[0].isDirect() && engines[1].isDirect() }, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return quiet(stub.requests) }, 5*time.Second, 5*time.Millisecond, "and the stream is left")
}

func TestAnEngineThatCannotConnectToRedisUsesTheControllerUntilItCan(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}}
	dialer := startStub(t, stub)
	_, store := newRedisDouble()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reachable atomic.Bool
	s := NewService("engine-1", 0)
	syncer := &Syncer{
		Service: s, ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
		Interval: 5 * time.Millisecond, Timeout: time.Second, MaxBackoff: 20 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), dialer: dialer,
		Redis: func(context.Context) (RedisStore, error) {
			if !reachable.Load() {
				return (*counterstore.Redis)(nil), errors.New("connection refused")
			}
			return store, nil
		},
		RedisRetry: counterstore.RetryConfig{InitialDuration: 10 * time.Millisecond, ProgressionFactor: 1, MaxDuration: 10 * time.Millisecond},
	}
	s.Add(key("a"), 0.5)
	go syncer.Run(ctx)

	require.Eventually(t, func() bool {
		v, synced := s.Total(key("a"))
		return synced && v == 0.5
	}, 5*time.Second, 5*time.Millisecond, "counted by the controller")

	reachable.Store(true)
	require.Eventually(t, s.isDirect, 5*time.Second, 5*time.Millisecond)
	s.Add(key("b"), 2)
	require.Eventually(t, func() bool {
		totals, err := store.Totals(context.Background(), "budget", "b")
		return err == nil && len(totals) == 1 && totals[0].Total == 2
	}, 5*time.Second, 5*time.Millisecond, "and with Redis once it can be reached")
}
