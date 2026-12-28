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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
)

var (
	november = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	december = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
)

// stores runs a test against every Store.
func stores(t *testing.T) map[string]Store {
	t.Helper()
	return map[string]Store{
		"memory": NewMemory(0),
		"redis":  counterstore.NewRedisWithBackend(storetest.New(), "test:", time.Hour),
	}
}

func TestStoreAppliesEachReportOnceAndReturnsTotals(t *testing.T) {
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			a := counterproto.KeyFor("budget", "alice", november)
			b := counterproto.KeyFor("budget", "bob", november)
			adds := []counterproto.Add{{Key: a, Delta: 0.5}, {Key: b, Delta: 1.25}}

			totals, err := store.Sync(ctx, "engine-1", "r1", adds, []counterproto.Key{a, b})
			require.NoError(t, err)
			assert.Equal(t, []counterproto.Total{{Key: a, Total: 0.5}, {Key: b, Total: 1.25}}, totals)

			// A resent report is not applied again.
			totals, err = store.Sync(ctx, "engine-1", "r1", adds, []counterproto.Key{a})
			require.NoError(t, err)
			assert.Equal(t, 0.5, totals[0].Total)

			// Another engine's report with the same ID is its own.
			totals, err = store.Sync(ctx, "engine-2", "r1", []counterproto.Add{{Key: a, Delta: 0.25}}, []counterproto.Key{a})
			require.NoError(t, err)
			assert.Equal(t, 0.75, totals[0].Total)

			// Reading only.
			totals, err = store.Sync(ctx, "engine-3", "", nil, []counterproto.Key{a, counterproto.KeyFor("budget", "alice", december)})
			require.NoError(t, err)
			assert.Equal(t, 0.75, totals[0].Total)
			assert.Equal(t, 0.0, totals[1].Total, "a new window starts at zero")
		})
	}
}

func TestStoreKeepsKeysApart(t *testing.T) {
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			// IDs that could run together once joined into one string.
			a := counterproto.Key{Namespace: "budget", ID: "x:1"}
			b := counterproto.Key{Namespace: "budget:x", ID: "1"}

			totals, err := store.Sync(ctx, "e", "r1", []counterproto.Add{{Key: a, Delta: 1}}, []counterproto.Key{a, b})

			require.NoError(t, err)
			assert.Equal(t, 1.0, totals[0].Total)
			assert.Equal(t, 0.0, totals[1].Total)
		})
	}
}

func TestRedisKeysExpireAfterRetention(t *testing.T) {
	mock := storetest.New()
	store := counterstore.NewRedisWithBackend(mock, "test:", time.Hour)
	key := counterproto.KeyFor("budget", "alice", november)

	_, err := store.Sync(context.Background(), "e", "r1", []counterproto.Add{{Key: key, Delta: 1}}, nil)
	require.NoError(t, err)

	assert.Equal(t, time.Hour, mock.TTL(store.Key(key)), "the script sets the retention as the counter's expiry")
	mock.Advance(time.Hour + time.Second)
	totals, err := store.Sync(context.Background(), "e", "", nil, []counterproto.Key{key})
	require.NoError(t, err)
	assert.Equal(t, 0.0, totals[0].Total)
}

func TestMemoryForgetsIdleCounters(t *testing.T) {
	store := NewMemory(time.Hour)
	now := november
	store.now = func() time.Time { return now }
	key := counterproto.KeyFor("budget", "alice", november)
	_, _ = store.Sync(context.Background(), "e", "r1", []counterproto.Add{{Key: key, Delta: 1}}, nil)

	now = now.Add(2 * time.Hour)
	totals, _ := store.Sync(context.Background(), "e", "", nil, []counterproto.Key{key})

	assert.Equal(t, 0.0, totals[0].Total)
}

// Totals finds a budget's counters by their ID prefix, in every window, and leaves other
// budgets and other namespaces out.
func TestStoreTotalsByPrefix(t *testing.T) {
	for name, store := range stores(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			gone1 := counterproto.KeyFor("budget", "a/1", november)
			gone2 := counterproto.KeyFor("budget", "a/2:x", december)
			kept := counterproto.KeyFor("budget", "b/1", november)
			otherNamespace := counterproto.KeyFor("budget-unpriced", "a/1", november)
			adds := []counterproto.Add{{Key: gone1, Delta: 1}, {Key: gone2, Delta: 2}, {Key: kept, Delta: 3}, {Key: otherNamespace, Delta: 4}}
			_, err := store.Sync(ctx, "engine-1", "r1", adds, nil)
			require.NoError(t, err)

			totals, err := store.Totals(ctx, "budget", "a/")
			require.NoError(t, err)
			assert.ElementsMatch(t, []counterproto.Total{{Key: gone1, Total: 1}, {Key: gone2, Total: 2}}, totals)
		})
	}
}

// A budget counter in memory has a source, as one in Redis has: spent and unpriced requests of
// the same counter share it, it is kept while the counter lives and is new once the counter
// was forgotten. Other counters have none.
func TestMemoryGivesBudgetCountersASource(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	m := NewMemory(time.Hour)
	m.now = func() time.Time { return now }
	spent := counterproto.KeyFor("budget", "team:all", november)
	unpriced := counterproto.KeyFor("budget-unpriced", "team:all", november)
	other := counterproto.KeyFor("budget", "research:all", november)
	cost := counterproto.KeyFor("cost", "agent=a", november)
	sync := func(id string, keys ...counterproto.Key) {
		t.Helper()
		adds := make([]counterproto.Add, len(keys))
		for i, k := range keys {
			adds[i] = counterproto.Add{Key: k, Delta: 1}
		}
		_, err := m.Sync(context.Background(), "engine", id, adds, nil)
		require.NoError(t, err)
	}

	assert.Empty(t, m.SourceOf(spent), "nothing counted yet")
	sync("1", unpriced) // the unpriced count comes first, as for a request with no price
	sync("2", spent, other)
	first := m.SourceOf(spent)
	assert.NotEmpty(t, first)
	assert.Equal(t, first, m.SourceOf(unpriced), "spent and unpriced requests of one counter share it")
	assert.NotEqual(t, first, m.SourceOf(other))
	assert.Empty(t, m.SourceOf(cost), "only budget counters have one")

	sync("3", spent)
	assert.Equal(t, first, m.SourceOf(spent), "kept while the counter lives")

	now = now.Add(2 * time.Hour) // longer than the retention, with nothing added
	sync("4", other)
	sync("5", spent)
	assert.NotEqual(t, first, m.SourceOf(spent), "a counter forgotten and made again is told apart")
}

// A budget counter's spend, unpriced requests and source are forgotten together: spend alone
// going would let the next spend be reported under the old source, which the control plane
// already holds a higher total for.
func TestMemoryForgetsABudgetCounterWhole(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	m := NewMemory(time.Hour)
	m.now = func() time.Time { return now }
	spent := counterproto.KeyFor("budget", "team:all", november)
	unpriced := counterproto.KeyFor("budget-unpriced", "team:all", november)
	other := counterproto.KeyFor("budget", "research:all", november)
	report := 0
	add := func(key counterproto.Key) {
		t.Helper()
		report++
		_, err := m.Sync(context.Background(), "engine", strconv.Itoa(report), []counterproto.Add{{Key: key, Delta: 1}}, nil)
		require.NoError(t, err)
	}
	total := func(key counterproto.Key) float64 {
		t.Helper()
		report++
		got, err := m.Sync(context.Background(), "engine", strconv.Itoa(report), nil, []counterproto.Key{key})
		require.NoError(t, err)
		return got[0].Total
	}

	add(spent)
	first := m.SourceOf(spent)
	now = now.Add(40 * time.Minute)
	add(unpriced)
	now = now.Add(21 * time.Minute) // over an hour since the spend, not since the unpriced request
	add(other)
	assert.Equal(t, float64(1), total(spent), "kept while the counter is in use")
	assert.Equal(t, first, m.SourceOf(spent))

	now = now.Add(2 * time.Hour)
	add(other)
	assert.Zero(t, total(spent))
	assert.Zero(t, total(unpriced))
	add(spent)
	assert.NotEqual(t, first, m.SourceOf(spent), "made again, told apart")
}

// A restarted controller counts from nothing under a new source, so the control plane adds its
// totals to the ones of before: 10 and then 3 is 13 there, not 10.
func TestMemoryAfterARestartHasANewSource(t *testing.T) {
	spent := counterproto.KeyFor("budget", "team:all", november)
	run := func(delta float64) (float64, string) {
		t.Helper()
		m := NewMemory(time.Hour)
		got, err := m.Sync(context.Background(), "engine", "1", []counterproto.Add{{Key: spent, Delta: delta}}, []counterproto.Key{spent})
		require.NoError(t, err)
		return got[0].Total, m.SourceOf(spent)
	}
	before, beforeSource := run(10)
	after, afterSource := run(3)
	assert.Equal(t, []float64{10, 3}, []float64{before, after})
	assert.NotEqual(t, beforeSource, afterSource)
}
