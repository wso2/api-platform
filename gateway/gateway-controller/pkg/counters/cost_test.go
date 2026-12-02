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
	"io"
	"log/slog"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
)

var (
	quiet      = slog.New(slog.NewTextHandler(io.Discard, nil))
	costKey    = counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: "c-1", Window: november.Unix()}
	costLabels = map[string]string{"agent": "support-agent", "llmProvider": "openai", "model": "gpt-4o"}
)

// Every process start is a new source: the control plane keeps its de-duplication per source.
func TestCostStoreSourceIsNewPerProcess(t *testing.T) {
	a, b := NewCostStore(quiet), NewCostStore(quiet)
	assert.NotEqual(t, a.Source(), b.Source())
	assert.Len(t, a.Source(), 36)
	assert.Equal(t, a.Source(), a.Source(), "stable while the process runs")
}

// (l) An engine report sent again with the same report id is added once.
func TestCostStoreAppliesAReportOnce(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	adds := []counterproto.Add{{Key: costKey, Delta: 1.5, Labels: costLabels}}
	for i := 0; i < 3; i++ {
		totals, err := s.Sync(ctx, "engine", "r1", adds, []counterproto.Key{costKey})
		require.NoError(t, err)
		assert.Empty(t, totals, "cost is not read back: there are no running totals")
	}
	rows := s.Take(500)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(1_500_000), rows[0].Micros)
	assert.Equal(t, "2026-11-01", rows[0].Month)
	assert.Equal(t, "c-1", rows[0].CostKey)
	assert.Equal(t, "support-agent", rows[0].Agent)
	assert.Equal(t, "openai", rows[0].LLMProvider)
	assert.Empty(t, rows[0].Project, "unknown dimensions are empty")

	// Another engine with the same report id is not a resend.
	_, _ = s.Sync(ctx, "engine-2", "r1", adds, nil)
	assert.Len(t, s.Take(500), 1)
}

// Taking releases the keys: a second Take finds nothing, and what is added afterwards forms
// the next increment, not a total.
func TestCostStoreTakeHandsOverIncrementsOnly(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	missing := counterproto.Key{Namespace: budgetspend.NamespaceCostMissingPrice, ID: "c-1", Window: november.Unix()}
	unavail := counterproto.Key{Namespace: budgetspend.NamespaceCostUsageUnavailable, ID: "c-1", Window: november.Unix()}
	_, _ = s.Sync(ctx, "e", "r1", []counterproto.Add{
		{Key: costKey, Delta: 2, Labels: costLabels}, {Key: missing, Delta: 3, Labels: costLabels},
		{Key: unavail, Delta: 1, Labels: costLabels},
	}, nil)
	rows := s.Take(500)
	require.Len(t, rows, 1)
	assert.Equal(t, uint64(3), rows[0].MissingPriceRequests)
	assert.Equal(t, uint64(1), rows[0].UsageUnavailableRequests)
	assert.Zero(t, s.Len())
	assert.Empty(t, s.Take(500))

	_, _ = s.Sync(ctx, "e", "r2", []counterproto.Add{{Key: costKey, Delta: 0.5, Labels: costLabels}}, nil)
	rows = s.Take(500)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(500_000), rows[0].Micros, "an increment since the last take, not 2.5")
}

func TestCostStoreTakesAtMostMaxKeys(t *testing.T) {
	s := NewCostStore(quiet)
	for i := 0; i < 7; i++ {
		_, _ = s.Sync(context.Background(), "e", string(rune('a'+i)), []counterproto.Add{
			{Key: counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: string(rune('a' + i)), Window: november.Unix()}, Delta: 1, Labels: costLabels},
		}, nil)
	}
	assert.Len(t, s.Take(3), 3)
	assert.Equal(t, 4, s.Len())
	assert.Len(t, s.Take(500), 4)
	assert.Zero(t, s.Len())
}

func TestCostStoreIgnoresBadAdds(t *testing.T) {
	s := NewCostStore(quiet)
	_, _ = s.Sync(context.Background(), "e", "r1", []counterproto.Add{
		{Key: costKey, Delta: math.NaN(), Labels: costLabels}, {Key: costKey, Delta: math.Inf(1), Labels: costLabels},
		{Key: costKey, Delta: -1, Labels: costLabels}, {Key: costKey, Delta: 1},
	}, nil)
	assert.Zero(t, s.Len())
}

// (i) Rounding never drifts: with very many tiny adds, the micro-dollar amounts handed out plus
// what is still pending equal the sum of the adds.
func TestCostStoreRoundingKeepsTheRemainder(t *testing.T) {
	ctx := context.Background()
	for seed := int64(1); seed <= 5; seed++ {
		rng := rand.New(rand.NewSource(seed))
		s := NewCostStore(quiet)
		var added, handed float64
		for i := 0; i < 50_000; i++ {
			delta := rng.Float64() * 3e-6 // below, around and above one micro-dollar
			added += delta
			id := string(rune('a' + rng.Intn(3)))
			_, err := s.Sync(ctx, "e", time.Duration(i).String()+"/"+id, []counterproto.Add{
				{Key: counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: id, Window: november.Unix()}, Delta: delta, Labels: costLabels},
			}, nil)
			require.NoError(t, err)
			if i%97 == 0 {
				for _, row := range s.Take(500) {
					handed += float64(row.Micros) / 1e6
				}
			}
		}
		for _, row := range s.Take(500) {
			handed += float64(row.Micros) / 1e6
		}
		var remainder float64
		s.mu.Lock()
		for _, p := range s.pending {
			remainder += p.cost
			assert.Less(t, math.Abs(p.cost), 0.5e-6+1e-12, "what stays is below half a micro-dollar")
		}
		s.mu.Unlock()
		assert.InDelta(t, added, handed+remainder, 1e-9, "seed %d", seed)
	}
}

// (j) A fully handed-over key leaves nothing behind.
func TestCostStoreLeavesNothingAfterTake(t *testing.T) {
	s := NewCostStore(quiet)
	for i := 0; i < 100; i++ {
		_, _ = s.Sync(context.Background(), "e", time.Duration(i).String(), []counterproto.Add{
			{Key: costKey, Delta: 0.000123, Labels: costLabels},
		}, nil)
	}
	require.Len(t, s.Take(500), 1)
	s.mu.Lock()
	defer s.mu.Unlock()
	assert.Empty(t, s.pending)
}

// Old report markers are forgotten, which is the only thing swept.
func TestCostStoreForgetsOldReportMarkers(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	now := november.AddDate(0, 0, 10)
	s.now = func() time.Time { return now }
	_, _ = s.Sync(ctx, "e", "r1", []counterproto.Add{{Key: costKey, Delta: 1, Labels: costLabels}}, nil)
	now = now.Add(appliedReportTTL + 2*time.Minute)
	_, _ = s.Sync(ctx, "e", "r2", nil, nil)
	s.mu.Lock()
	assert.Empty(t, s.applied)
	s.mu.Unlock()
	assert.Equal(t, 1, s.Len(), "cost itself is never swept")
}

// Cost never touches the shared store; budget spend never touches the cost store.
func TestRoutingKeepsCostOutOfTheSharedStore(t *testing.T) {
	ctx := context.Background()
	mock := newMockRedis()
	cost := NewCostStore(quiet)
	r := NewRouting(newRedisWithBackend(mock, "test:", time.Hour), cost)
	spend := counterproto.Key{Namespace: budgetspend.NamespaceSpend, ID: "b/u", Window: november.Unix()}

	totals, err := r.Sync(ctx, "engine", "r1", []counterproto.Add{{Key: costKey, Delta: 2, Labels: costLabels}, {Key: spend, Delta: 5}},
		[]counterproto.Key{costKey, spend})
	require.NoError(t, err)
	assert.Equal(t, []counterproto.Total{{Key: spend, Total: 5}}, totals)
	assert.NotEmpty(t, mock.values, "budget spend is in Redis")
	for key := range mock.values {
		assert.NotContains(t, key, "ai-cost", "no cost counter is written to Redis")
	}
	rows := cost.Take(500)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(2_000_000), rows[0].Micros)

	_, _ = r.Sync(ctx, "engine", "r2", []counterproto.Add{{Key: costKey, Delta: 1, Labels: costLabels}}, nil)
	require.NoError(t, budgetspend.DeleteSpend(ctx, r, "b"))
	assert.Equal(t, 1, cost.Len(), "deleting a budget's spend leaves cost alone")
}

func TestRoutingCostCountsWhileRedisIsDown(t *testing.T) {
	ctx := context.Background()
	mock := newMockRedis()
	cost := NewCostStore(quiet)
	r := NewRouting(newRedisWithBackend(mock, "test:", time.Hour), cost)
	mock.setDown(true)
	_, err := r.Sync(ctx, "engine", "r1", []counterproto.Add{{Key: costKey, Delta: 2, Labels: costLabels}}, []counterproto.Key{costKey})
	require.NoError(t, err, "a Redis failure does not reach cost")

	// A mixed report fails as before, so the engine sends it again; cost applies once.
	spend := counterproto.Key{Namespace: budgetspend.NamespaceSpend, ID: "b/u", Window: november.Unix()}
	mixed := []counterproto.Add{{Key: costKey, Delta: 1, Labels: costLabels}, {Key: spend, Delta: 5}}
	_, err = r.Sync(ctx, "engine", "r2", mixed, nil)
	require.Error(t, err)
	mock.setDown(false)
	totals, err := r.Sync(ctx, "engine", "r2", mixed, []counterproto.Key{spend})
	require.NoError(t, err)
	assert.Equal(t, []counterproto.Total{{Key: spend, Total: 5}}, totals)
	rows := cost.Take(500)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(3_000_000), rows[0].Micros, "2 + 1, the resent report added once")
}

// The environment of a request's route comes out as the row's dimension; a row without one has none.
func TestCostStoreTakeCarriesTheEnvironment(t *testing.T) {
	s := NewCostStore(quiet)
	withEnv := counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: "c-env", Window: november.Unix()}
	_, _ = s.Sync(context.Background(), "e", "r1", []counterproto.Add{
		{Key: withEnv, Delta: 1, Labels: map[string]string{"llmProvider": "openai", "environment": "production"}},
		{Key: costKey, Delta: 1, Labels: costLabels},
	}, nil)
	byKey := map[string]CostRow{}
	for _, r := range s.Take(500) {
		byKey[r.CostKey] = r
	}
	assert.Equal(t, "production", byKey["c-env"].Environment)
	assert.Empty(t, byKey["c-1"].Environment)
}
