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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
)

var (
	quiet      = slog.New(slog.NewTextHandler(io.Discard, nil))
	costValues = []budgetspend.Value{{Type: "agent", Value: "support-agent"}, {Type: "llmProvider", Value: "openai"}, {Type: "model", Value: "gpt-4o"}}
	costID     = budgetspend.Who(costValues)
	costKey    = counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: costID, Window: november.Unix()}
	// costRowKey is the key the control plane knows that cost by.
	costRowKey = budgetspend.CostID(budgetspend.Labels(costValues))
)

// A store holds running totals. What changed is returned until it is marked sent, and a
// total keeps its own source for as long as it is kept.
func TestCostStoreHoldsRunningTotals(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	missing := counterproto.Key{Namespace: budgetspend.NamespaceCostMissingPrice, ID: costID, Window: november.Unix()}
	unavail := counterproto.Key{Namespace: budgetspend.NamespaceCostUsageUnavailable, ID: costID, Window: november.Unix()}
	_, _ = s.Sync(ctx, "e", "r1", []counterproto.Add{{Key: costKey, Delta: 2}, {Key: missing, Delta: 3}, {Key: unavail, Delta: 1}}, nil)

	first := s.Changed()
	require.Len(t, first, 1)
	assert.Equal(t, int64(2_000_000), first[0].Micros)
	assert.Equal(t, uint64(3), first[0].MissingPriceRequests)
	assert.Equal(t, uint64(1), first[0].UsageUnavailableRequests)
	assert.Equal(t, "2026-11-01", first[0].Month)
	assert.Equal(t, costRowKey, first[0].CostKey)
	assert.Equal(t, "support-agent", first[0].Agent)
	assert.Equal(t, "openai", first[0].LLMProvider)
	assert.Empty(t, first[0].Project, "unknown dimensions are empty")
	assert.Len(t, first[0].Source, 36)
	assert.Equal(t, first, s.Changed(), "not marked sent: returned again")

	s.Sent(first)
	assert.Empty(t, s.Changed())

	_, _ = s.Sync(ctx, "e", "r2", []counterproto.Add{{Key: costKey, Delta: 0.5}}, nil)
	second := s.Changed()
	require.Len(t, second, 1)
	assert.Equal(t, int64(2_500_000), second[0].Micros, "the total, not the increment")
	assert.Equal(t, first[0].Source, second[0].Source)

	s.Sent(second)
	s.ResendAll()
	assert.Equal(t, second, s.Changed(), "all totals again")
}

func TestCostStoreKeepsATotalThatGrewWhileItWasSent(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	_, _ = s.Sync(ctx, "e", "r1", []counterproto.Add{{Key: costKey, Delta: 1}}, nil)
	sending := s.Changed()
	_, _ = s.Sync(ctx, "e", "r2", []counterproto.Add{{Key: costKey, Delta: 1}}, nil)
	s.Sent(sending)
	rows := s.Changed()
	require.Len(t, rows, 1)
	assert.Equal(t, int64(2_000_000), rows[0].Micros)
}

// Two controller processes never share a source, so the control plane adds their totals up.
func TestCostStoreSourcesDiffer(t *testing.T) {
	sources := map[string]bool{}
	for range 2 {
		s := NewCostStore(quiet)
		_, _ = s.Sync(context.Background(), "e", "r1", []counterproto.Add{{Key: costKey, Delta: 1}}, nil)
		sources[s.Changed()[0].Source] = true
	}
	assert.Len(t, sources, 2)
}

// (l) An engine report sent again with the same report id is added once.
func TestCostStoreAppliesAReportOnce(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	adds := []counterproto.Add{{Key: costKey, Delta: 1.5}}
	for i := 0; i < 3; i++ {
		totals, err := s.Sync(ctx, "engine", "r1", adds, []counterproto.Key{costKey})
		require.NoError(t, err)
		assert.Empty(t, totals, "cost is not read back")
	}
	assert.Equal(t, int64(1_500_000), s.Changed()[0].Micros)

	// Another engine with the same report id is not a resend.
	_, _ = s.Sync(ctx, "engine-2", "r1", adds, nil)
	assert.Equal(t, int64(3_000_000), s.Changed()[0].Micros)
}

func TestCostStoreIgnoresBadAdds(t *testing.T) {
	s := NewCostStore(quiet)
	_, _ = s.Sync(context.Background(), "e", "r1", []counterproto.Add{
		{Key: costKey, Delta: math.NaN()}, {Key: costKey, Delta: math.Inf(1)},
		{Key: costKey, Delta: -1},
		{Key: counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: "all", Window: november.Unix()}, Delta: 1},
		{Key: counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: "c-1", Window: november.Unix()}, Delta: 1},
	}, nil)
	assert.Empty(t, s.Changed(), "bad amounts, and counters that name nothing")
}

// Many tiny adds do not drift: the total is rounded only when it is read.
func TestCostStoreTotalOfTinyAdds(t *testing.T) {
	s := NewCostStore(quiet)
	for i := range 50_000 {
		_, _ = s.Sync(context.Background(), "e", time.Duration(i).String(), []counterproto.Add{{Key: costKey, Delta: 0.0000003}}, nil)
	}
	rows := s.Changed()
	require.Len(t, rows, 1)
	assert.Equal(t, int64(15_000), rows[0].Micros)
}

func TestNewCostRow(t *testing.T) {
	row, ok := NewCostRow(costID, november.Unix(), "src", 1.5000004, 2, 0)
	require.True(t, ok)
	assert.Equal(t, int64(1_500_000), row.Micros)
	assert.Equal(t, "src", row.Source)
	assert.Equal(t, costRowKey, row.CostKey)
	for name, nothing := range map[string]struct {
		id  string
		usd float64
	}{"counter names nothing": {"all", 1}, "not a counter ID": {"c-1", 1}, "below half a micro-dollar": {costID, 0.0000004}} {
		_, ok := NewCostRow(nothing.id, november.Unix(), "src", nothing.usd, 0, 0)
		assert.False(t, ok, name)
	}
}

// A total above what a row holds is held at the most a row holds.
func TestNewCostRowHoldsAHugeTotalAtTheMost(t *testing.T) {
	for _, usd := range []float64{1e12, 9.3e12, 1e15, 1e300} {
		row, ok := NewCostRow(costID, november.Unix(), "src", usd, 0, 0)
		require.True(t, ok, usd)
		assert.Equal(t, int64(1e18), row.Micros, usd)
	}
	row, ok := NewCostRow(costID, november.Unix(), "src", 9e11, 0, 0)
	require.True(t, ok)
	assert.Equal(t, int64(9e17), row.Micros, "below the most it is exact")
}

// Old report markers are forgotten, and old totals once they were sent.
func TestCostStoreForgetsOldMarkersAndSentTotals(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	now := november.AddDate(0, 0, 10)
	s.now = func() time.Time { return now }
	_, _ = s.Sync(ctx, "e", "r1", []counterproto.Add{{Key: costKey, Delta: 1}}, nil)
	now = now.Add(costKeptFor)
	_, _ = s.Sync(ctx, "e", "r2", nil, nil)
	s.mu.Lock()
	assert.Empty(t, s.applied)
	s.mu.Unlock()
	rows := s.Changed()
	require.Len(t, rows, 1, "an unsent total is never forgotten")

	s.Sent(rows)
	now = now.Add(costSweepInterval)
	_, _ = s.Sync(ctx, "e", "r3", nil, nil)
	s.ResendAll()
	assert.Empty(t, s.Changed())
}

// A total nothing can send (no control plane token, an on-prem control plane) must not pile up:
// it is forgotten once its month is older than the control plane keeps cost.
func TestCostStoreForgetsUnsentTotalsOnceTheyAreTooOld(t *testing.T) {
	ctx := context.Background()
	s := NewCostStore(quiet)
	now := november.AddDate(0, 0, 10)
	s.now = func() time.Time { return now }
	_, _ = s.Sync(ctx, "e", "r1", []counterproto.Add{{Key: costKey, Delta: 1}}, nil)

	now = november.Add(costUnsentKeptFor - time.Hour)
	_, _ = s.Sync(ctx, "e", "r2", nil, nil)
	require.Len(t, s.Changed(), 1, "an unsent total is kept while the control plane would still keep it")

	now = november.Add(costUnsentKeptFor + costSweepInterval)
	_, _ = s.Sync(ctx, "e", "r3", nil, nil)
	assert.Empty(t, s.Changed(), "an unsent total older than that is forgotten")
	s.mu.Lock()
	assert.Empty(t, s.totals)
	s.mu.Unlock()
}

// Cost never touches the shared store; budget spend never touches the cost store.
func TestRoutingKeepsCostOutOfTheSharedStore(t *testing.T) {
	ctx := context.Background()
	mock := storetest.New()
	cost := NewCostStore(quiet)
	r := NewRouting(counterstore.NewRedisWithBackend(mock, "test:", time.Hour), cost)
	spend := counterproto.Key{Namespace: budgetspend.NamespaceSpend, ID: "b:all", Window: november.Unix()}

	totals, err := r.Sync(ctx, "engine", "r1", []counterproto.Add{{Key: costKey, Delta: 2}, {Key: spend, Delta: 5}},
		[]counterproto.Key{costKey, spend})
	require.NoError(t, err)
	assert.Equal(t, []counterproto.Total{{Key: spend, Total: 5}}, totals)
	assert.NotEmpty(t, mock.Keys(), "budget spend is in Redis")
	for _, key := range mock.Keys() {
		assert.NotContains(t, key, budgetspend.NamespaceCost, "no cost counter is written to Redis")
	}
	rows := cost.Changed()
	require.Len(t, rows, 1)
	assert.Equal(t, int64(2_000_000), rows[0].Micros)
	cost.Sent(rows)
}

func TestRoutingCostCountsWhileRedisIsDown(t *testing.T) {
	ctx := context.Background()
	mock := storetest.New()
	cost := NewCostStore(quiet)
	r := NewRouting(counterstore.NewRedisWithBackend(mock, "test:", time.Hour), cost)
	mock.SetDown(true)
	_, err := r.Sync(ctx, "engine", "r1", []counterproto.Add{{Key: costKey, Delta: 2}}, []counterproto.Key{costKey})
	require.NoError(t, err, "a Redis failure does not reach cost")

	// A mixed report fails as before, so the engine sends it again; cost applies once.
	spend := counterproto.Key{Namespace: budgetspend.NamespaceSpend, ID: "b:all", Window: november.Unix()}
	mixed := []counterproto.Add{{Key: costKey, Delta: 1}, {Key: spend, Delta: 5}}
	_, err = r.Sync(ctx, "engine", "r2", mixed, nil)
	require.Error(t, err)
	mock.SetDown(false)
	totals, err := r.Sync(ctx, "engine", "r2", mixed, []counterproto.Key{spend})
	require.NoError(t, err)
	assert.Equal(t, []counterproto.Total{{Key: spend, Total: 5}}, totals)
	rows := cost.Changed()
	require.Len(t, rows, 1)
	assert.Equal(t, int64(3_000_000), rows[0].Micros, "2 + 1, the resent report added once")
}

// The environment of a request's route comes out as the row's dimension; a row without one has none.
func TestCostStoreRowCarriesTheEnvironment(t *testing.T) {
	s := NewCostStore(quiet)
	envValues := []budgetspend.Value{{Type: "environment", Value: "production"}, {Type: "llmProvider", Value: "openai"}}
	withEnv := counterproto.Key{Namespace: budgetspend.NamespaceCost, ID: budgetspend.Who(envValues), Window: november.Unix()}
	_, _ = s.Sync(context.Background(), "e", "r1", []counterproto.Add{
		{Key: withEnv, Delta: 1},
		{Key: costKey, Delta: 1},
	}, nil)
	byKey := map[string]CostRow{}
	for _, r := range s.Changed() {
		byKey[r.CostKey] = r
	}
	assert.Equal(t, "production", byKey[budgetspend.CostID(budgetspend.Labels(envValues))].Environment)
	assert.Empty(t, byKey[costRowKey].Environment)
}
