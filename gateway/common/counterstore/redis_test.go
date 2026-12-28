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
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/common/counterstore/storetest"
)

var november = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

// target is a store to test: the in-memory double, and a real Redis when
// COUNTERS_TEST_REDIS_ADDR names one.
type target struct {
	store  *counterstore.Redis
	prefix string
	// changed lists the set of changed counters; forget empties it of a member.
	changed func() []string
	forget  func(member string)
	// again is another controller's store on the same data; lose drops all the data.
	again func() *counterstore.Redis
	lose  func()
	// seed writes a budget counter as it was made before counters had a source.
	seed func(key counterproto.Key, spent string)
	// client is set for a real Redis.
	client *redis.Client
}

func targets(t *testing.T) map[string]func(*testing.T) target {
	t.Helper()
	return map[string]func(*testing.T) target{
		"double": func(t *testing.T) target {
			mock := storetest.New()
			store := counterstore.NewRedisWithBackend(mock, "{apip}:", time.Hour)
			return target{
				store: store, prefix: "{apip}:",
				changed: func() []string { return mock.Members(store.ChangedKey()) },
				forget:  func(m string) { _ = mock.SRem(context.Background(), store.ChangedKey(), m) },
				again:   func() *counterstore.Redis { return counterstore.NewRedisWithBackend(mock, "{apip}:", time.Hour) },
				lose:    mock.Flush,
				seed: func(k counterproto.Key, spent string) {
					mock.Put(store.Key(k), map[string]string{"spent": spent}, time.Hour)
				},
			}
		},
		"redis": func(t *testing.T) target {
			addr := os.Getenv("COUNTERS_TEST_REDIS_ADDR")
			if addr == "" {
				t.Skip("COUNTERS_TEST_REDIS_ADDR is not set")
			}
			ctx := context.Background()
			prefix := fmt.Sprintf("{apip-test-%d}:", time.Now().UnixNano())
			open := func() *counterstore.Redis {
				store, err := counterstore.NewRedis(counterstore.Config{Address: addr, KeyPrefix: prefix}, time.Hour)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = store.Close() })
				return store
			}
			store := open()
			client := redis.NewClient(&redis.Options{Addr: addr})
			lose := func() {
				if keys, err := client.Keys(ctx, prefix+"*").Result(); err == nil && len(keys) > 0 {
					client.Del(ctx, keys...)
				}
			}
			t.Cleanup(func() {
				lose()
				_ = client.Close()
			})
			return target{
				store: store, prefix: prefix, client: client,
				changed: func() []string { return client.SMembers(ctx, store.ChangedKey()).Val() },
				forget:  func(m string) { client.SRem(ctx, store.ChangedKey(), m) },
				again:   open,
				lose:    lose,
				seed: func(k counterproto.Key, spent string) {
					client.HSet(ctx, store.Key(k), "spent", spent)
					client.Expire(ctx, store.Key(k), time.Hour)
				},
			}
		},
	}
}

func sorted(s []string) []string {
	slices.Sort(s)
	return s
}

// Counters are held under the contract's keys; those added to are listed as changed, and
// a report sent again neither adds nor lists anything.
func TestKeysAndChangedList(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			added := counterproto.KeyFor("budget", "online-shop-monthly:agent=online-shop/support-assistant|llmProvider=openai", november)
			cost := counterproto.KeyFor("cost", "llmProvider=openai|model=gpt-4o", november)
			read := counterproto.KeyFor("budget", "online-shop-team:all", november)
			adds := []counterproto.Add{{Key: added, Delta: 0.0135}, {Key: cost, Delta: 0.0135}}

			if got, want := r.store.Key(added), r.prefix+"budget:online-shop-monthly:agent=online-shop/support-assistant|llmProvider=openai:2026-11-01"; got != want {
				t.Fatalf("key %s, want %s", got, want)
			}
			totals, err := r.store.Sync(ctx, "engine", "1", adds, []counterproto.Key{added, read})
			if err != nil {
				t.Fatal(err)
			}
			if want := []counterproto.Total{{Key: added, Total: 0.0135}, {Key: read, Total: 0}}; !slices.Equal(totals, want) {
				t.Fatalf("totals %+v", totals)
			}
			if got, want := sorted(r.changed()), sorted([]string{r.store.Key(added), r.store.Key(cost)}); !slices.Equal(got, want) {
				t.Fatalf("changed %v, want %v", got, want)
			}

			r.forget(r.store.Key(added)) // as once it is sent on
			totals, err = r.store.Sync(ctx, "engine", "1", adds, []counterproto.Key{added})
			if err != nil {
				t.Fatal(err)
			}
			if totals[0].Total != 0.0135 || !slices.Equal(r.changed(), []string{r.store.Key(cost)}) {
				t.Fatalf("a report sent again: totals %+v, changed %v", totals, r.changed())
			}

			if r.client != nil {
				marker := r.client.TTL(ctx, r.prefix+"report:engine/1").Val()
				counter := r.client.TTL(ctx, r.store.Key(added)).Val()
				list := r.client.TTL(ctx, r.store.ChangedKey()).Val()
				if marker <= 9*time.Minute || marker > counterstore.AppliedReportTTL || counter <= 59*time.Minute || list <= 59*time.Minute {
					t.Fatalf("expiries: marker %v, counter %v, changed list %v", marker, counter, list)
				}
			}
		})
	}
}

func TestTinyAmountsAddUp(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			key := counterproto.KeyFor("budget", "team:all", november)
			for i := range 2000 {
				if _, err := r.store.Sync(ctx, "engine", fmt.Sprint(i), []counterproto.Add{{Key: key, Delta: 0.000001}}, nil); err != nil {
					t.Fatal(err)
				}
			}
			totals, err := r.store.Sync(ctx, "engine", "", nil, []counterproto.Key{key})
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(totals[0].Total-0.002) > 1e-12 {
				t.Fatalf("total %v, want 0.002", totals[0].Total)
			}
		})
	}
}

// A budget's counters are found by their ID prefix, whatever characters it has.
func TestTotalsByPrefix(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			gone := counterproto.KeyFor("budget", "a*[1]:all", november)
			kept := counterproto.KeyFor("budget", "a1:all", november)
			unpriced := counterproto.KeyFor("budget-unpriced", "a*[1]:all", november)
			if _, err := r.store.Sync(ctx, "engine", "1",
				[]counterproto.Add{{Key: gone, Delta: 1}, {Key: kept, Delta: 2}, {Key: unpriced, Delta: 3}}, nil); err != nil {
				t.Fatal(err)
			}
			totals, err := r.store.Totals(ctx, "budget", "a*[1]:")
			if err != nil {
				t.Fatal(err)
			}
			if want := []counterproto.Total{{Key: gone, Total: 1}}; !slices.Equal(totals, want) {
				t.Fatalf("totals %+v", totals)
			}
		})
	}
}

// changedList is a store on the in-memory double, with a budget and a cost counter to add to.
type changedList struct {
	t           *testing.T
	mock        *storetest.Redis
	store       *counterstore.Redis
	spend, cost counterproto.Key
	reports     int
}

func newChangedList(t *testing.T) *changedList {
	mock := storetest.New()
	return &changedList{t: t, mock: mock, store: counterstore.NewRedisWithBackend(mock, "{apip}:", 40*24*time.Hour),
		spend: counterproto.KeyFor("budget", "team:all", november), cost: counterproto.KeyFor("cost", "agent=a", november)}
}

func (c *changedList) add(keys ...counterproto.Key) {
	c.t.Helper()
	adds := make([]counterproto.Add, len(keys))
	for i, k := range keys {
		adds[i] = counterproto.Add{Key: k, Delta: 1}
	}
	c.reports++
	if _, err := c.store.Sync(context.Background(), "engine", fmt.Sprint(c.reports), adds, nil); err != nil {
		c.t.Fatal(err)
	}
}

func (c *changedList) expect(ttl time.Duration, keys ...counterproto.Key) {
	c.t.Helper()
	want := []string{}
	for _, k := range keys {
		want = append(want, c.store.Key(k))
	}
	if got := c.mock.Members(c.store.ChangedKey()); !slices.Equal(sorted(got), sorted(want)) {
		c.t.Fatalf("listed %v, want %v", got, want)
	}
	if got := c.mock.TTL(c.store.ChangedKey()); got != ttl {
		c.t.Fatalf("the list is kept for %v more, want %v", got, ttl)
	}
}

// The list of changed counters expires unless a controller reads it: adding to it does not
// renew it. The counters stay, and can all be listed again.
func TestChangedListExpiresUnlessRead(t *testing.T) {
	c := newChangedList(t)
	c.add(c.spend)
	c.expect(time.Hour, c.spend)
	c.mock.Advance(40 * time.Minute)
	c.add(c.cost)
	c.expect(20*time.Minute, c.spend, c.cost)
	c.mock.Advance(20 * time.Minute)
	c.expect(0)

	c.add(c.cost)
	c.expect(time.Hour, c.cost)
	if err := c.store.ListAllSpend(context.Background()); err != nil {
		t.Fatal(err)
	}
	spend, err := c.store.TakeChangedSpend(context.Background())
	if err != nil || len(spend) != 1 || spend[0].Spent != 1 {
		t.Fatalf("the budget counter after the list expired: %+v, %v", spend, err)
	}
}

// Reading the list renews it, and so does listing on it.
func TestReadingTheChangedListKeepsIt(t *testing.T) {
	ctx := context.Background()
	c := newChangedList(t)
	c.add(c.spend, c.cost)
	c.mock.Advance(40 * time.Minute)
	spend, err := c.store.TakeChangedSpend(ctx)
	if err != nil || len(spend) != 1 {
		t.Fatalf("%+v, %v", spend, err)
	}
	c.expect(time.Hour, c.cost)

	c.mock.Advance(40 * time.Minute)
	if err := c.store.ListSpend(ctx, spend); err != nil {
		t.Fatal(err)
	}
	c.expect(time.Hour, c.spend, c.cost)
}
