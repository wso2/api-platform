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

package controlplane

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
)

// sharedCost is a Redis that policy engines add cost to and gateway-controllers send from.
type sharedCost struct {
	redis *storetest.Redis
	store *counterstore.Redis
	away  atomic.Bool // the controllers cannot reach it
}

func newSharedCost() *sharedCost {
	mock := storetest.New()
	return &sharedCost{redis: mock, store: counterstore.NewRedisWithBackend(mock, "{apip}:", time.Hour)}
}

// engineAdds adds micros of cost and missing-price requests as a policy engine writes them.
func (s *sharedCost) engineAdds(t *testing.T, id string, micros int64, missing int) {
	t.Helper()
	who := budgetspend.Who(costValuesOf(id))
	adds := []counterproto.Add{{Key: counterproto.KeyFor(budgetspend.NamespaceCost, who, costMonth), Delta: float64(micros) / 1e6}}
	if missing > 0 {
		adds = append(adds, counterproto.Add{Key: counterproto.KeyFor(budgetspend.NamespaceCostMissingPrice, who, costMonth), Delta: float64(missing)})
	}
	_, err := s.store.Sync(context.Background(), "engine", fmt.Sprintf("r%d", costReportCounter.Add(1)), adds, nil)
	require.NoError(t, err)
}

// drained reports whether nothing waits in Redis: no batch, and no cost making a row.
func (s *sharedCost) drained() bool {
	ctx := context.Background()
	batch, err := s.store.CostBatch(ctx)
	if err != nil || batch != nil {
		return false
	}
	unsent, err := s.store.UnsentCost(ctx)
	if err != nil {
		return false
	}
	rows, _ := counters.CostIncrements(unsent, costMaxRows, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return len(rows) == 0
}

// controller starts a gateway-controller sending the cost in s to cp, with fast timing.
// stop ends it as a shutdown does.
func (s *sharedCost) controller(t *testing.T, cp *stubCP) (stop func()) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	link := &testLink{url: cp.url()}
	r := NewStoredCostReporter(func() *counterstore.Redis {
		if s.away.Load() {
			return nil
		}
		return s.store
	}, link.send, link.connected, func() bool { return true }, logger)
	r.interval, r.ackTimeout, r.backoffMin, r.backoffMax = 10*time.Millisecond, 150*time.Millisecond, 10*time.Millisecond, 80*time.Millisecond
	link.r = r
	link.connect(t)
	done, finished := make(chan struct{}), make(chan struct{})
	go func() { defer close(finished); r.Run(done) }()
	stop = sync.OnceFunc(func() { close(done); <-finished; link.drop() })
	t.Cleanup(stop)
	return stop
}

func TestStoredCost_IsSentOnceAndLeavesRedis(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.engineAdds(t, "k1", 1_500_000, 2)
	shared.controller(t, cp)

	require.Eventually(t, shared.drained, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(1_500_000), cp.total("k1"))
	assert.Equal(t, uint64(2), cp.missing[costKeyOf("k1")])
	assert.Empty(t, shared.redis.Members(shared.store.ChangedKey()), "nothing is left to look at")

	shared.engineAdds(t, "k1", 250_000, 0)
	require.Eventually(t, func() bool { return cp.total("k1") == 1_750_000 && shared.drained() }, 5*time.Second, 10*time.Millisecond)
	got := cp.receipts()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].source, got[1].source)
	assert.Equal(t, []uint64{1, 2}, []uint64{got[0].seq, got[1].seq}, "numbered on in Redis")
}

func TestStoredCost_LostAckResendGetsDuplicate(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	cp.rule = func(n int, _ CostReportMessage) stubAction { return stubAction{swallow: n == 1} }
	shared.engineAdds(t, "k1", 1_000_000, 0)
	shared.controller(t, cp)

	require.Eventually(t, shared.drained, 5*time.Second, 10*time.Millisecond)
	got := cp.receipts()
	require.Len(t, got, 2)
	assert.Equal(t, got[0].body, got[1].body)
	assert.Equal(t, int64(1_000_000), cp.total("k1"))
}

// A controller that stops before the acknowledgement leaves the batch in Redis; the next
// one sends it again unchanged, so the control plane adds it once.
func TestStoredCost_TheNextControllerSendsTheSameBatch(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	var swallow atomic.Bool
	swallow.Store(true)
	cp.rule = func(int, CostReportMessage) stubAction { return stubAction{swallow: swallow.Load()} }
	shared.engineAdds(t, "k1", 1_000_000, 0)
	stop := shared.controller(t, cp)
	require.Eventually(t, func() bool { return len(cp.receipts()) >= 1 }, 5*time.Second, 5*time.Millisecond)
	shared.engineAdds(t, "k1", 2_000_000, 0) // counted while the batch is unacknowledged
	stop()
	swallow.Store(false)
	before := len(cp.receipts())

	shared.controller(t, cp)

	require.Eventually(t, shared.drained, 5*time.Second, 10*time.Millisecond)
	got := cp.receipts()
	assert.Equal(t, got[0].body, got[before].body, "the same batch, from the next controller, at once")
	assert.Equal(t, int64(3_000_000), cp.total("k1"), "each increment once")
}

// Only the holder of the lease sends; when it dies without giving it up, another takes over
// once it runs out.
func TestStoredCost_ADeadControllersLeaseRunsOut(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	held, err := shared.store.HoldCostLease(context.Background(), "dead", costLeaseTTL)
	require.NoError(t, err)
	require.True(t, held)
	shared.engineAdds(t, "k1", 1_000_000, 0)
	shared.controller(t, cp)
	time.Sleep(100 * time.Millisecond)
	assert.Empty(t, cp.receipts())

	shared.redis.Advance(costLeaseTTL + time.Second)

	require.Eventually(t, shared.drained, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(1_000_000), cp.total("k1"))
}

func TestStoredCost_TwoControllersAddEachIncrementOnce(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.controller(t, cp)
	stopSecond := shared.controller(t, cp)
	var want int64
	for i := range 200 {
		shared.engineAdds(t, "k1", int64(1000+i), 0)
		want += int64(1000 + i)
		time.Sleep(time.Millisecond)
	}
	require.Eventually(t, func() bool { return shared.drained() && cp.total("k1") == want }, 5*time.Second, 10*time.Millisecond)
	stopSecond()
	shared.engineAdds(t, "k1", 5, 0)
	require.Eventually(t, func() bool { return cp.total("k1") == want+5 }, 5*time.Second, 10*time.Millisecond)
	sources := map[string]bool{}
	for _, r := range cp.receipts() {
		sources[r.source] = true
	}
	assert.Len(t, sources, 1)
}

// The acknowledgement arrives while Redis cannot be reached: the batch is removed once it
// can, and nothing is added twice.
func TestStoredCost_AcknowledgedWhileRedisIsAway(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	cp.rule = func(n int, _ CostReportMessage) stubAction {
		if n == 1 {
			shared.redis.SetDown(true)
		}
		return stubAction{}
	}
	shared.engineAdds(t, "k1", 1_000_000, 0)
	shared.controller(t, cp)
	require.Eventually(t, func() bool { return len(cp.receipts()) == 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(100 * time.Millisecond)

	shared.redis.SetDown(false)

	require.Eventually(t, shared.drained, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, int64(1_000_000), cp.total("k1"))
}

// A Redis that lost its data numbers batches from 1 again, so it is also a new source:
// under the old one the control plane would take them for repeats and drop the cost.
func TestStoredCost_RedisThatLostItsDataSendsAsANewSource(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.engineAdds(t, "k1", 1_000_000, 0)
	shared.controller(t, cp)
	require.Eventually(t, shared.drained, 5*time.Second, 10*time.Millisecond)

	shared.redis.Flush()
	shared.engineAdds(t, "k1", 250_000, 0)

	require.Eventually(t, func() bool { return cp.total("k1") == 1_250_000 && shared.drained() }, 5*time.Second, 10*time.Millisecond)
	got := cp.receipts()
	require.Len(t, got, 2)
	assert.NotEqual(t, got[0].source, got[1].source)
	assert.Equal(t, []uint64{1, 1}, []uint64{got[0].seq, got[1].seq})
}

func TestStoredCost_ALargeBacklogGoesInBatches(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	for i := range 1200 {
		shared.engineAdds(t, fmt.Sprintf("many-%d", i), 10, 0)
	}
	shared.controller(t, cp)

	require.Eventually(t, shared.drained, 10*time.Second, 10*time.Millisecond)
	got := cp.receipts()
	require.Len(t, got, 3)
	assert.Equal(t, []int{500, 500, 200}, []int{got[0].rows, got[1].rows, got[2].rows})
	assert.Zero(t, cp.overlap, "one batch at a time")
	assert.Equal(t, int64(10), cp.total("many-1199"))
}
