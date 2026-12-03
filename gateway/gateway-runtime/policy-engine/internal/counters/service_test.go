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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	sdkcounters "github.com/wso2/api-platform/sdk/core/counters"
)

var november = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

func key(id string) sdkcounters.Key {
	return sdkcounters.Key{Namespace: "budget", ID: id, Window: november}
}

func TestTotalCombinesSharedInflightAndPending(t *testing.T) {
	s := NewService("engine-1", 0)
	s.Add(key("a"), 1)

	total, ok := s.Total(key("a"))
	assert.Equal(t, 1.0, total)
	assert.False(t, ok, "no shared total has come back yet")

	req := s.nextRequest()
	require.Equal(t, "engine-1/1", req.ID)
	require.Equal(t, map[string]counterproto.Counter{text(key("a")): {Add: 1}}, req.Counters)
	s.Add(key("a"), 2) // while the report is in flight

	total, _ = s.Total(key("a"))
	assert.Equal(t, 3.0, total, "in flight and pending both count")

	// The controller applied the report and other engines' spend: total 10.
	s.apply(viaController, &counterproto.SyncResponse{ID: req.ID, OK: true, Totals: map[string]float64{text(key("a")): 10}})

	total, ok = s.Total(key("a"))
	assert.Equal(t, 12.0, total, "shared 10 plus the 2 not yet reported")
	assert.True(t, ok)
}

func TestForgetDropsTotalsPendingAndInflight(t *testing.T) {
	s := NewService("engine-1", 0)
	s.Add(key("gone/1"), 1)
	s.Add(key("kept/1"), 1)
	req := s.nextRequest() // both in flight
	s.apply(viaController, &counterproto.SyncResponse{OK: true, Totals: map[string]float64{text(key("gone/1")): 7, text(key("kept/1")): 7}})
	s.Add(key("gone/1"), 2) // pending

	s.Forget("budget", "gone/")

	total, ok := s.Total(key("gone/1"))
	assert.Equal(t, 0.0, total, "a forgotten counter starts again from nothing")
	assert.False(t, ok)
	total, _ = s.Total(key("kept/1"))
	assert.Equal(t, 8.0, total, "other counters keep their totals and in-flight adds")

	again := s.nextRequest()
	assert.Equal(t, req.ID, again.ID, "the report in flight keeps its ID")
	assert.Zero(t, again.Counters[text(key("gone/1"))].Add, "the forgotten counter's adds are not sent")
}

func TestForgetEndsAReportLeftEmpty(t *testing.T) {
	s := NewService("engine-1", 0)
	s.Add(key("gone/1"), 1)
	s.nextRequest()
	s.Forget("budget", "gone/")
	s.Add(key("kept/1"), 1)
	next := s.nextRequest()
	assert.Equal(t, "engine-1/2", next.ID, "a new report, not an empty one resent")
}

func TestReportIsResentUntilAcknowledged(t *testing.T) {
	s := NewService("engine-1", 0)
	s.Add(key("a"), 1)
	first := s.nextRequest()

	s.Add(key("a"), 5)
	s.apply(viaController, &counterproto.SyncResponse{ID: first.ID}) // the store failed: not counted
	again := s.nextRequest()

	assert.Equal(t, first.ID, again.ID)
	assert.Equal(t, first.Counters, again.Counters, "the same adds, so the store counts them once")

	s.apply(viaController, &counterproto.SyncResponse{ID: again.ID, OK: true})
	next := s.nextRequest()
	assert.Equal(t, "engine-1/2", next.ID)
	assert.Equal(t, 5.0, next.Counters[text(key("a"))].Add)
}

func TestIdleCountersStopBeingSynced(t *testing.T) {
	s := NewService("engine-1", 0)
	now := november
	s.now = func() time.Time { return now }
	s.Total(key("a"))
	assert.Len(t, s.nextRequest().Counters, 1)

	now = now.Add(DefaultIdleTimeout + time.Second)

	assert.Empty(t, s.nextRequest().Counters)
}

func TestKeysForTheSameWindowAreEqual(t *testing.T) {
	s := NewService("engine-1", 0)
	s.Add(sdkcounters.Key{Namespace: "budget", ID: "a", Window: november.In(time.FixedZone("x", 3600))}, 1)
	total, _ := s.Total(key("a"))
	assert.Equal(t, 1.0, total)
}

// nextRequest is the first request of a sync, the only one while the counters are few.
func (s *Service) nextRequest() *counterproto.SyncRequest {
	if batches := s.batches(viaController); len(batches) > 0 {
		return s.request(viaController, batches[0])
	}
	return &counterproto.SyncRequest{}
}

// text is the key text of a counter, as messages name it.
func text(k sdkcounters.Key) string { return wire(k).Text() }

// stubController is a counter store behind a real gRPC stream.
type stubController struct {
	mu      sync.Mutex
	totals  map[counterproto.Key]float64
	applied map[string]bool
	drop    int // acknowledgements to drop
	seen    int // sync requests received
	largest int // the most counters one request carried
}

func (c *stubController) requests() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen
}

func (c *stubController) sync(_ any, stream grpc.ServerStream) error {
	for {
		req := &counterproto.SyncRequest{}
		if err := stream.RecvMsg(req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		c.mu.Lock()
		c.seen++
		c.largest = max(c.largest, len(req.Counters))
		hasAdds := false
		for _, counter := range req.Counters {
			hasAdds = hasAdds || counter.Add != 0
		}
		resp := &counterproto.SyncResponse{ID: req.ID, OK: true, Totals: map[string]float64{}}
		for keyText, counter := range req.Counters {
			k, ok := counterproto.ParseKey(keyText)
			if !ok {
				c.mu.Unlock()
				return fmt.Errorf("unreadable key %q", keyText)
			}
			if !c.applied[req.ID] {
				c.totals[k] += counter.Add
			}
			resp.Totals[keyText] = c.totals[k]
		}
		c.applied[req.ID] = true
		if c.drop > 0 && hasAdds {
			c.drop--
			resp = &counterproto.SyncResponse{}
		}
		c.mu.Unlock()
		if err := stream.SendMsg(resp); err != nil {
			return err
		}
	}
}

func startStub(t *testing.T, stub *stubController) func(context.Context, string) (net.Conn, error) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: counterproto.ServiceName,
		HandlerType: (*any)(nil),
		Streams:     []grpc.StreamDesc{{StreamName: counterproto.SyncMethod, Handler: stub.sync, ServerStreams: true, ClientStreams: true}},
	}, stub)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	return func(context.Context, string) (net.Conn, error) { return listener.Dial() }
}

func TestTwoEnginesShareTotalsThroughTheController(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}, drop: 1}
	dialer := startStub(t, stub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	engines := []*Service{NewService("engine-1", 0), NewService("engine-2", 0)}
	for _, s := range engines {
		syncer := &Syncer{
			Service: s, ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
			Interval: 20 * time.Millisecond, Timeout: time.Second, MaxBackoff: 100 * time.Millisecond,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), dialer: dialer,
		}
		go syncer.Run(ctx)
	}

	engines[0].Add(key("a"), 0.75)
	engines[1].Add(key("a"), 0.25)

	require.Eventually(t, func() bool {
		for _, s := range engines {
			if total, ok := s.Total(key("a")); !ok || total != 1.0 {
				return false
			}
		}
		return true
	}, 5*time.Second, 20*time.Millisecond, "both engines see 1.0, the first report counted once although its acknowledgement was lost")
}

func insecureCredentials() (credentials.TransportCredentials, error) {
	return insecure.NewCredentials(), nil
}

func TestAnEngineWithNothingToReportStillGetsTotals(t *testing.T) {
	s := NewService("engine-1", 0)
	_, known := s.Total(key("a")) // used, but never added to
	require.False(t, known)
	req := s.nextRequest()
	require.Equal(t, map[string]counterproto.Counter{text(key("a")): {}}, req.Counters, "read, nothing added")

	s.apply(viaController, &counterproto.SyncResponse{ID: req.ID, OK: true, Totals: map[string]float64{text(key("a")): 9}})
	total, known := s.Total(key("a"))
	assert.True(t, known)
	assert.Equal(t, 9.0, total, "another gateway's spend arrives without this engine adding")

	s.apply(viaController, &counterproto.SyncResponse{ID: s.nextRequest().ID})
	total, _ = s.Total(key("a"))
	assert.Equal(t, 9.0, total, "a failed sync keeps the last total")
}

func TestSyncerReloadsCredentialsAndResetsBackoff(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}}
	dialer := startStub(t, stub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var loads atomic.Int32
	syncer := &Syncer{
		Service: NewService("engine-1", 0), ServerAddress: "passthrough:///bufnet",
		Credentials: func() (credentials.TransportCredentials, error) {
			loads.Add(1)
			return insecure.NewCredentials(), nil
		},
		Interval: 10 * time.Millisecond, Timeout: 50 * time.Millisecond, MaxBackoff: time.Hour,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		dialer: func(ctx context.Context, addr string) (net.Conn, error) {
			conn, err := dialer(ctx, addr)
			if err != nil {
				return nil, err
			}
			// Break every connection after a short while, as a controller restart does.
			time.AfterFunc(40*time.Millisecond, func() { _ = conn.Close() })
			return conn, nil
		},
	}
	// A counter in use, so every interval has something to sync: an engine that counts
	// nothing sends nothing and so never notices a broken stream until it does.
	syncer.Service.Add(key("a"), 0.5)
	go syncer.Run(ctx)

	// With MaxBackoff an hour, a backoff that kept doubling across healthy streams would
	// stall reconnects; reset after each working stream, they keep happening.
	require.Eventually(t, func() bool { return loads.Load() >= 5 }, 5*time.Second, 10*time.Millisecond,
		"each reconnect loads the credentials again and comes back quickly")
}

func TestIdleTimeoutIsConfigurableAndUsePushesItForward(t *testing.T) {
	s := NewService("engine-1", time.Minute)
	now := november
	s.now = func() time.Time { return now }
	s.Total(key("a"))

	now = now.Add(50 * time.Second)
	s.Total(key("a")) // used again: expiry moves to 50s + 1m
	now = now.Add(50 * time.Second)
	assert.Len(t, s.nextRequest().Counters, 1, "still in use 50s after its last use")

	now = now.Add(11 * time.Second)
	assert.Empty(t, s.nextRequest().Counters, "forgotten a minute after its last use")
	_, synced := s.Total(key("a"))
	assert.False(t, synced, "a forgotten counter starts again without a shared total")
}

func TestAnExpiredCounterWithUnreportedSpendIsKept(t *testing.T) {
	s := NewService("engine-1", time.Minute)
	now := november
	s.now = func() time.Time { return now }
	s.Add(key("a"), 1)
	first := s.nextRequest()
	require.Equal(t, 1.0, first.Counters[text(key("a"))].Add)

	now = now.Add(2 * time.Minute)
	again := s.nextRequest() // not acknowledged yet
	assert.Equal(t, first.ID, again.ID)
	assert.Len(t, again.Counters, 1, "kept until its spend is acknowledged")

	s.apply(viaController, &counterproto.SyncResponse{ID: again.ID, OK: true})
	assert.Empty(t, s.nextRequest().Counters)
}

// Counters are named by their key text, whichever policy counts them.
func TestRequestsNameCountersByTheirKeyText(t *testing.T) {
	s := NewService("engine-1", time.Minute)
	s.Add(sdkcounters.Key{Namespace: "budget", ID: "per-agent:agent=api-platform/support-agent", Window: november}, 0.5)
	s.Add(sdkcounters.Key{Namespace: "ratelimit", ID: "x"}, 1)

	assert.Equal(t, map[string]counterproto.Counter{
		"budget:per-agent:agent=api-platform/support-agent:2026-11-01": {Add: 0.5},
		"ratelimit:x:0": {Add: 1},
	}, s.nextRequest().Counters)
}

// An engine whose policies count nothing does not connect to its controller; the first
// counter a policy uses starts the syncs.
func TestSyncerConnectsOnlyOnceACounterIsUsed(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}}
	dialer := startStub(t, stub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var dials atomic.Int32
	syncer := &Syncer{
		Service: NewService("engine-1", 0), ServerAddress: "passthrough:///bufnet",
		Credentials: func() (credentials.TransportCredentials, error) { return insecure.NewCredentials(), nil },
		Interval:    5 * time.Millisecond, Timeout: time.Second, MaxBackoff: time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		dialer: func(ctx context.Context, addr string) (net.Conn, error) {
			dials.Add(1)
			return dialer(ctx, addr)
		},
	}
	go syncer.Run(ctx)
	time.Sleep(100 * time.Millisecond)
	assert.Zero(t, dials.Load(), "no counters in use: no connection")
	assert.Zero(t, stub.requests(), "and no syncs")

	syncer.Service.Add(key("a"), 1)
	require.Eventually(t, func() bool { return stub.requests() > 0 }, 5*time.Second, 5*time.Millisecond,
		"the first counter starts the syncs")
}

// An idle counter is no longer synced but keeps its last total for the rest of its
// window, so a used-up budget with rare traffic is still used up on its next request.
func TestAnIdleCounterKeepsItsTotalForItsWindow(t *testing.T) {
	s := NewService("engine-1", time.Minute)
	now := november
	s.now = func() time.Time { return now }
	s.Total(key("a"))
	req := s.nextRequest()
	s.apply(viaController, &counterproto.SyncResponse{ID: req.ID, OK: true, Totals: map[string]float64{text(key("a")): 12.5}})

	now = now.Add(2 * time.Minute)
	assert.Empty(t, s.nextRequest().Counters, "idle: no longer synced")
	total, synced := s.Total(key("a"))
	assert.True(t, synced, "its last total is still known")
	assert.Equal(t, 12.5, total)
	assert.Len(t, s.nextRequest().Counters, 1, "used again: synced again")

	now = november.Add(keepIdleTotalsFor + time.Hour)
	assert.Empty(t, s.nextRequest().Counters)
	_, synced = s.Total(key("a"))
	assert.False(t, synced, "forgotten once its window can no longer be current")
}

// A connection that cannot be opened ends the attempt after ConnectTimeout, so a hung
// controller is retried, and the first wait after it is InitialBackoff.
func TestSyncerGivesUpOnAConnectionThatDoesNotOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var attempts atomic.Int32
	syncer := &Syncer{
		Service: NewService("engine-1", 0), ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
		Interval: time.Hour, ConnectTimeout: 50 * time.Millisecond, Timeout: time.Second,
		InitialBackoff: 10 * time.Millisecond, MaxBackoff: 10 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		dialer: func(ctx context.Context, _ string) (net.Conn, error) {
			attempts.Add(1)
			<-ctx.Done() // never connects
			return nil, ctx.Err()
		},
	}
	syncer.Service.Add(key("a"), 1)
	go syncer.Run(ctx)

	require.Eventually(t, func() bool { return attempts.Load() >= 3 }, 5*time.Second, 10*time.Millisecond,
		"each attempt should end after ConnectTimeout and be retried after InitialBackoff, not wait for the hour-long Interval")
}

// One request and response for all of these would be over gRPC's 4 MiB default, which the
// engine and the stub controller keep.
func TestManyCountersSyncInBatches(t *testing.T) {
	stub := &stubController{totals: map[counterproto.Key]float64{}, applied: map[string]bool{}, drop: 1}
	dialer := startStub(t, stub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewService("engine-1", 0)
	keys := make([]sdkcounters.Key, 30000)
	for i := range keys {
		keys[i] = key(fmt.Sprintf("per-user-monthly/%0200d", i))
		s.Add(keys[i], 0.25)
	}
	syncer := &Syncer{
		Service: s, ServerAddress: "passthrough:///bufnet", Credentials: insecureCredentials,
		Interval: 20 * time.Millisecond, Timeout: 5 * time.Second, MaxBackoff: 100 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), dialer: dialer,
	}
	go syncer.Run(ctx)

	require.Eventually(t, func() bool {
		for _, k := range keys {
			if total, ok := s.Total(k); !ok || total != 0.25 {
				return false
			}
		}
		stub.mu.Lock()
		defer stub.mu.Unlock()
		return len(stub.totals) == len(keys)
	}, 20*time.Second, 100*time.Millisecond, "every counter is added once, although an acknowledgement was lost")
	stub.mu.Lock()
	defer stub.mu.Unlock()
	assert.Equal(t, maxBatch, stub.largest)
	for _, k := range keys {
		require.Equal(t, 0.25, stub.totals[wire(k)])
	}
}
