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

// listed is how many totals wait in Redis to be sent.
func (s *sharedCost) listed() int { return len(s.redis.Members(s.store.ChangedKey())) }

// controller starts a gateway-controller sending the cost in s to cp, with fast timing.
// stop ends it as a shutdown does.
func (s *sharedCost) controller(t *testing.T, cp *stubCP) (link *testLink, stop func()) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	link = &testLink{url: cp.url()}
	r := NewCostReporter(counters.NewCostStore(logger), link.send, link.connected, func() bool { return true }, logger)
	r.redis = func() *counterstore.Redis {
		if s.away.Load() {
			return nil
		}
		return s.store
	}
	r.interval, r.retryInterval = 10*time.Millisecond, 50*time.Millisecond
	link.r = r
	link.connect(t)
	done, finished := make(chan struct{}), make(chan struct{})
	go func() { defer close(finished); r.Run(done) }()
	stop = sync.OnceFunc(func() { close(done); <-finished; link.drop() })
	t.Cleanup(stop)
	return link, stop
}

func TestStoredCost_IsSentAsTotalsAndStaysInRedis(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.engineAdds(t, "k1", 1_500_000, 2)
	shared.controller(t, cp)

	eventually(t, func() bool { return cp.total("k1") == 1_500_000 && shared.listed() == 0 })
	time.Sleep(50 * time.Millisecond)
	require.Len(t, cp.receipts(), 1, "nothing is sent while nothing changes")

	shared.engineAdds(t, "k1", 250_000, 0)
	eventually(t, func() bool { return cp.total("k1") == 1_750_000 })
	sum, sources := cp.sum("k1")
	assert.Equal(t, stubTotal{micros: 1_750_000, missing: 2}, sum)
	assert.Equal(t, 1, sources)
}

// A message the control plane loses is made up on the next connect, by any controller.
func TestStoredCost_ARestartedControllerSendsEveryTotalAgain(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	cp.lose = func(n int) bool { return n == 1 }
	shared.engineAdds(t, "k1", 1_000_000, 0)
	_, stop := shared.controller(t, cp)
	eventually(t, func() bool { return len(cp.receipts()) == 1 })
	assert.Zero(t, cp.total("k1"))
	stop()

	shared.controller(t, cp)

	eventually(t, func() bool { return cp.total("k1") == 1_000_000 })
	_, sources := cp.sum("k1")
	assert.Equal(t, 1, sources, "the source is Redis's, not the controller's")
}

func TestStoredCost_TwoControllersSendOneTotal(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.controller(t, cp)
	_, stopSecond := shared.controller(t, cp)
	var want int64
	for i := range 200 {
		shared.engineAdds(t, "k1", int64(1000+i), 0)
		want += int64(1000 + i)
		time.Sleep(time.Millisecond)
	}
	eventually(t, func() bool { return cp.total("k1") == want })
	stopSecond()
	shared.engineAdds(t, "k1", 5, 0)
	eventually(t, func() bool { return cp.total("k1") == want+5 })
	_, sources := cp.sum("k1")
	assert.Equal(t, 1, sources)
}

// A controller without a control-plane connection leaves the totals listed, so it holds
// nothing up for one that is connected.
func TestStoredCost_ADisconnectedControllerBlocksNothing(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	link, _ := shared.controller(t, cp)
	link.drop()
	shared.engineAdds(t, "k1", 1_000_000, 0)
	time.Sleep(60 * time.Millisecond)
	assert.Equal(t, 1, shared.listed())

	shared.controller(t, cp)

	eventually(t, func() bool { return cp.total("k1") == 1_000_000 })
}

// Redis that lost its data starts a new total under a new source, which the control plane
// adds to what it has.
func TestStoredCost_RedisThatLostItsDataStartsANewSource(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.engineAdds(t, "k1", 1_000_000, 0)
	shared.controller(t, cp)
	eventually(t, func() bool { return cp.total("k1") == 1_000_000 })

	shared.redis.Flush()
	shared.engineAdds(t, "k1", 250_000, 0)

	eventually(t, func() bool { return cp.total("k1") == 1_250_000 })
	_, sources := cp.sum("k1")
	assert.Equal(t, 2, sources)
}

func TestStoredCost_WhatCannotBeReadIsSentOnceRedisIsBack(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	shared.engineAdds(t, "k1", 1_000_000, 0)
	shared.redis.SetDown(true)
	shared.controller(t, cp)
	time.Sleep(60 * time.Millisecond)
	assert.Empty(t, cp.receipts())

	shared.redis.SetDown(false)

	eventually(t, func() bool { return cp.total("k1") == 1_000_000 })
}

func TestStoredCost_ALargeBacklogGoesInSeveralMessages(t *testing.T) {
	cp, shared := newStubCP(t), newSharedCost()
	for i := range 1200 {
		shared.engineAdds(t, fmt.Sprintf("many-%d", i), 10, 0)
	}
	shared.controller(t, cp)

	eventually(t, func() bool { return len(cp.receipts()) >= 3 })
	var sizes []int
	for _, r := range cp.receipts()[:3] {
		sizes = append(sizes, len(r.rows))
	}
	assert.Equal(t, []int{500, 500, 200}, sizes)
	eventually(t, func() bool { return cp.total("many-1199") == 10 })
}
