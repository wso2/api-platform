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
