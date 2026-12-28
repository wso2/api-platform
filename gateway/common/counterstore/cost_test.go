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

package counterstore_test

import (
	"context"
	"slices"
	"testing"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

// Cost is taken off the list as running totals. A hash keeps its ID while it holds data,
// and gets a new one when it is made again, as after Redis lost its data.
func TestChangedCostIsTakenAsRunningTotals(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			const who = "llmProvider=openai|model=ft%3Ax"
			cost := counterproto.KeyFor("cost", who, november)
			missing := counterproto.KeyFor("cost-missing-price", who, november)
			unavailable := counterproto.KeyFor("cost-usage-unavailable", who, november)
			spend := counterproto.KeyFor("budget", "team:all", november)
			add := func(report string, adds ...counterproto.Add) {
				t.Helper()
				if _, err := r.store.Sync(ctx, "engine", report, adds, nil); err != nil {
					t.Fatal(err)
				}
			}
			take := func(store *counterstore.Redis) []counterstore.Cost {
				t.Helper()
				taken, err := store.TakeChangedCost(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return taken
			}
			add("1", counterproto.Add{Key: cost, Delta: 1.5}, counterproto.Add{Key: missing, Delta: 2},
				counterproto.Add{Key: unavailable, Delta: 1}, counterproto.Add{Key: spend, Delta: 9})

			first := take(r.store)
			if len(first) != 1 || first[0].Source == "" {
				t.Fatalf("taken %+v", first)
			}
			source := first[0].Source
			want := counterstore.Cost{ID: who, Window: november.Unix(), Source: source, USD: 1.5, MissingPrice: 2, UsageUnavailable: 1}
			if first[0] != want {
				t.Fatalf("taken %+v, want %+v", first[0], want)
			}
			if got := r.changed(); !slices.Equal(got, []string{r.store.Key(spend)}) {
				t.Fatalf("changed %v: only the budget's hash is left", got)
			}
			if again := take(r.store); len(again) != 0 {
				t.Fatalf("taken twice: %+v", again)
			}

			add("2", counterproto.Add{Key: cost, Delta: 0.25})
			add("2", counterproto.Add{Key: cost, Delta: 0.25}) // sent again: counted once
			want.USD = 1.75
			if got := take(r.again()); !slices.Equal(got, []counterstore.Cost{want}) {
				t.Fatalf("another controller takes the total: %+v", got)
			}

			if err := r.store.ListCost(ctx, []counterstore.Cost{want}); err != nil {
				t.Fatal(err)
			}
			if got := take(r.store); !slices.Equal(got, []counterstore.Cost{want}) {
				t.Fatalf("listed again: %+v", got)
			}
			if err := r.store.ListAllCost(ctx); err != nil {
				t.Fatal(err)
			}
			if got := take(r.store); !slices.Equal(got, []counterstore.Cost{want}) {
				t.Fatalf("all listed: %+v", got)
			}

			r.lose()
			add("3", counterproto.Add{Key: cost, Delta: 0.5})
			got := take(r.store)
			if len(got) != 1 || got[0].USD != 0.5 || got[0].Source == "" || got[0].Source == source {
				t.Fatalf("after the data was lost: %+v, was source %s", got, source)
			}
		})
	}
}

// A budget usage's spend and its unpriced requests share one hash, so a Redis holds one key
// for it and one for each combination of cost values.
func TestOneHashPerUsageAndPerCostCombination(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			adds := []counterproto.Add{
				{Key: counterproto.KeyFor("budget", "team:all", november), Delta: 1},
				{Key: counterproto.KeyFor("budget-unpriced", "team:all", november), Delta: 1},
				{Key: counterproto.KeyFor("cost", "llmProvider=openai", november), Delta: 1},
				{Key: counterproto.KeyFor("cost-missing-price", "llmProvider=openai", november), Delta: 1},
				{Key: counterproto.KeyFor("cost-usage-unavailable", "llmProvider=openai", november), Delta: 1},
			}
			if _, err := r.store.Sync(ctx, "engine", "1", adds, nil); err != nil {
				t.Fatal(err)
			}
			want := []string{r.prefix + "budget:team:all:2026-11-01", r.prefix + "cost:llmProvider=openai:2026-11-01"}
			if got := sorted(r.changed()); !slices.Equal(got, want) {
				t.Fatalf("changed %v, want %v", got, want)
			}
			read := []counterproto.Key{adds[1].Key, adds[3].Key, counterproto.KeyFor("budget", "other:all", november)}
			totals, err := r.store.Sync(ctx, "engine", "", nil, read)
			if err != nil {
				t.Fatal(err)
			}
			if want := []counterproto.Total{{Key: read[0], Total: 1}, {Key: read[1], Total: 1}, {Key: read[2], Total: 0}}; !slices.Equal(totals, want) {
				t.Fatalf("totals %+v", totals)
			}
		})
	}
}
