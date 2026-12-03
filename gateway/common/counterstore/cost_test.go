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
	"math"
	"testing"
	"time"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

func must(t *testing.T, ok bool, err error) bool {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestOneControllerHoldsTheCostLease(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			a, b := r.store, r.again()
			hold := func(held bool, err error) bool { return must(t, held, err) }
			if !hold(a.HoldCostLease(ctx, "a", time.Minute)) || hold(b.HoldCostLease(ctx, "b", time.Minute)) {
				t.Fatal("the lease is not one controller's")
			}
			if !hold(a.HoldCostLease(ctx, "a", 100*time.Millisecond)) {
				t.Fatal("the holder cannot renew")
			}
			r.wait(150 * time.Millisecond)
			if !hold(b.HoldCostLease(ctx, "b", time.Minute)) {
				t.Fatal("a lease that ran out was not taken over")
			}
			if err := a.DropCostLease(ctx, "a"); err != nil || hold(a.HoldCostLease(ctx, "a", time.Minute)) {
				t.Fatalf("dropping another's lease took it: %v", err)
			}
			if err := b.DropCostLease(ctx, "b"); err != nil || !hold(a.HoldCostLease(ctx, "a", time.Minute)) {
				t.Fatalf("a dropped lease cannot be taken at once: %v", err)
			}
		})
	}
}

// A taken batch leaves the counters and stays in the store until it is released, so
// another controller can send it unchanged; what is added meanwhile waits for the next.
func TestACostBatchOutlivesItsController(t *testing.T) {
	for name, open := range targets(t) {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			r := open(t)
			cost := counterproto.KeyFor("cost", "llmProvider=openai|model=gpt-4o", november)
			missing := counterproto.KeyFor("cost-missing-price", "llmProvider=openai|model=ft%3Ax", november)
			spend := counterproto.KeyFor("budget", "team:all", november)
			add := func(report string, adds ...counterproto.Add) {
				t.Helper()
				if _, err := r.store.Sync(ctx, "engine", report, adds, nil); err != nil {
					t.Fatal(err)
				}
			}
			unsent := func() map[counterproto.Key]float64 {
				t.Helper()
				totals, err := r.store.UnsentCost(ctx)
				if err != nil {
					t.Fatal(err)
				}
				out := map[counterproto.Key]float64{}
				for _, total := range totals {
					out[total.Key] = total.Total
				}
				return out
			}
			add("1", counterproto.Add{Key: cost, Delta: 1.5000004}, counterproto.Add{Key: missing, Delta: 2}, counterproto.Add{Key: spend, Delta: 9})
			if got := unsent(); len(got) != 2 || got[missing] != 2 || math.Abs(got[cost]-1.5000004) > 1e-12 {
				t.Fatalf("unsent %v: cost counters only", got)
			}
			source, last, err := r.store.CostSender(ctx, "source-1")
			if err != nil || source != "source-1" || last != 0 {
				t.Fatalf("sender %s %d %v", source, last, err)
			}
			taken := []counterproto.Add{{Key: cost, Delta: 1.5}, {Key: missing, Delta: 2}}
			ok, err := r.store.TakeCostBatch(ctx, "a", 1, taken, []byte("batch-1"))
			if must(t, ok, err) {
				t.Fatal("taken without the lease")
			}
			held, err := r.store.HoldCostLease(ctx, "a", time.Minute)
			must(t, held, err)
			add("2", counterproto.Add{Key: cost, Delta: 0.25}) // after the amounts were read
			ok, err = r.store.TakeCostBatch(ctx, "a", 1, taken, []byte("batch-1"))
			if !must(t, ok, err) {
				t.Fatal("not taken")
			}
			if got := unsent(); len(got) != 1 || math.Abs(got[cost]-0.2500004) > 1e-12 {
				t.Fatalf("left %v, want what was added since and what was below a micro-dollar", got)
			}
			if got := r.changed(); len(got) != 2 {
				t.Fatalf("changed %v, want the cost counter with something left and the budget's", got)
			}
			ok, err = r.store.TakeCostBatch(ctx, "a", 2, taken, []byte("batch-2"))
			if must(t, ok, err) {
				t.Fatal("taken while a batch is kept")
			}

			other := r.again()
			kept, err := other.CostBatch(ctx)
			if err != nil || string(kept) != "batch-1" {
				t.Fatalf("kept %q %v", kept, err)
			}
			if source, last, err = other.CostSender(ctx, "source-2"); err != nil || source != "source-1" || last != 1 {
				t.Fatalf("sender %s %d %v", source, last, err)
			}
			if err := other.ReleaseCostBatch(ctx, []byte("batch-0")); err != nil {
				t.Fatal(err)
			}
			if kept, _ = other.CostBatch(ctx); string(kept) != "batch-1" {
				t.Fatal("another batch's release dropped the kept one")
			}
			if err := other.ReleaseCostBatch(ctx, kept); err != nil {
				t.Fatal(err)
			}
			if kept, err = other.CostBatch(ctx); err != nil || kept != nil {
				t.Fatalf("after release %q %v", kept, err)
			}
			ok, err = r.store.TakeCostBatch(ctx, "a", 3, nil, []byte("batch-3"))
			if must(t, ok, err) {
				t.Fatal("a number was skipped")
			}
			ok, err = r.store.TakeCostBatch(ctx, "a", 2, []counterproto.Add{{Key: cost, Delta: 0.25}}, []byte("batch-2"))
			if !must(t, ok, err) {
				t.Fatal("the next batch not taken")
			}
		})
	}
}
