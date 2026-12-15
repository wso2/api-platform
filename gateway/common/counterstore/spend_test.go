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
	"cmp"
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

func TestChangedSpendIsTakenAndListedAgain(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			team := counterproto.KeyFor("budget", "team:all", november)
			unpriced := counterproto.KeyFor("budget-unpriced", "team:all", november)
			onlyUnpriced := counterproto.KeyFor("budget-unpriced", "research:all", november)
			cost := counterproto.KeyFor("cost", "llmProvider=openai", november)
			if _, err := r.store.Sync(ctx, "engine", "1", []counterproto.Add{
				{Key: team, Delta: 1.5}, {Key: unpriced, Delta: 2}, {Key: onlyUnpriced, Delta: 1}, {Key: cost, Delta: 1.5},
			}, nil); err != nil {
				t.Fatal(err)
			}
			take := func() []counterstore.Spend {
				t.Helper()
				taken, err := r.store.TakeChangedSpend(ctx)
				if err != nil {
					t.Fatal(err)
				}
				slices.SortFunc(taken, func(a, b counterstore.Spend) int { return cmp.Compare(a.ID, b.ID) })
				for i := range taken {
					taken[i].Source = "" // this test is about what is listed, not where it was counted
				}
				return taken
			}
			all := []counterstore.Spend{
				{ID: "research:all", Window: november.Unix(), Unpriced: 1},
				{ID: "team:all", Window: november.Unix(), Spent: 1.5, Unpriced: 2},
			}
			first := take()
			if !slices.Equal(first, all) {
				t.Fatalf("taken %+v", first)
			}
			if got := r.changed(); !slices.Equal(got, []string{r.store.Key(cost)}) {
				t.Fatalf("changed %v: only the cost counter is left", got)
			}
			if again := take(); len(again) != 0 {
				t.Fatalf("taken twice: %+v", again)
			}

			if err := r.store.ListSpend(ctx, first[1:]); err != nil {
				t.Fatal(err)
			}
			if got := take(); !slices.Equal(got, all[1:]) {
				t.Fatalf("listed again: %+v", got)
			}
			if err := r.store.ListAllSpend(ctx); err != nil {
				t.Fatal(err)
			}
			if got := take(); !slices.Equal(got, all) {
				t.Fatalf("all listed: %+v", got)
			}
			if r.client != nil {
				if err := r.store.ListAllSpend(ctx); err != nil {
					t.Fatal(err)
				}
				if ttl := r.client.TTL(ctx, r.store.ChangedKey()).Val(); ttl <= 0 {
					t.Fatalf("the changed list is kept for ever: %v", ttl)
				}
			}
		})
	}
}

// A budget counter gets a source when it is made, as a cost counter does, and keeps it; a
// counter that Redis lost, or one made before counters had a source, is told apart or has none.
func TestBudgetCounterHasASource(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			spent := counterproto.KeyFor("budget", "team:all", november)
			unpriced := counterproto.KeyFor("budget-unpriced", "team:all", november)
			other := counterproto.KeyFor("budget", "research:all", november)
			old := counterproto.KeyFor("budget", "legacy:all", november)
			r.seed(old, "7")
			sync := func(id string, keys ...counterproto.Key) {
				t.Helper()
				adds := make([]counterproto.Add, len(keys))
				for i, k := range keys {
					adds[i] = counterproto.Add{Key: k, Delta: 1}
				}
				if _, err := r.store.Sync(ctx, "engine", id, adds, nil); err != nil {
					t.Fatal(err)
				}
			}
			sources := func() map[string]string {
				t.Helper()
				if err := r.store.ListAllSpend(ctx); err != nil {
					t.Fatal(err)
				}
				taken, err := r.store.TakeChangedSpend(ctx)
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]string{}
				for _, s := range taken {
					out[s.ID] = s.Source
				}
				return out
			}

			sync("1", spent, unpriced)
			sync("2", other)
			sync("3", old)
			first := sources()
			if first["team:all"] == "" || first["research:all"] == "" || first["team:all"] == first["research:all"] {
				t.Fatalf("sources of counters made in different reports: %v", first)
			}
			if first["legacy:all"] != "" {
				t.Fatalf("a counter made before sources has the source %q, want none", first["legacy:all"])
			}

			sync("4", spent, unpriced, old)
			if again := sources(); !maps.Equal(again, first) {
				t.Fatalf("sources changed with more spend: %v, was %v", again, first)
			}

			r.lose()
			sync("5", spent)
			if lost := sources(); lost["team:all"] == "" || lost["team:all"] == first["team:all"] {
				t.Fatalf("a counter made again after Redis lost it has the source %q, was %q", lost["team:all"], first["team:all"])
			}
		})
	}
}
