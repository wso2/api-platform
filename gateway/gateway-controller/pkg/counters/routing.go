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
	"errors"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// isCostNamespace reports whether namespace holds AI cost counters: kept in this
// controller only, never in the shared store.
func isCostNamespace(namespace string) bool {
	switch namespace {
	case budgetspend.NamespaceCost, budgetspend.NamespaceCostMissingPrice, budgetspend.NamespaceCostUsageUnavailable:
		return true
	}
	return false
}

// Routing sends the AI cost counters to the controller-local pending accumulator (memory
// only) and every other counter (budget spend) to the configured store (Redis or memory).
// Cost never reaches the shared store, and a failure of the shared store never reaches cost.
type Routing struct {
	shared Store
	cost   Store
}

// NewRouting returns a Store that keeps cost counters in cost and the rest in shared.
func NewRouting(shared, cost Store) *Routing {
	return &Routing{shared: shared, cost: cost}
}

// Sync applies each store's adds and reads each store's keys. When the shared store
// fails, the whole report fails so the engine sends it again: the cost store applies a
// report once, so the resend adds nothing twice.
func (r *Routing) Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	var sharedAdds, costAdds []counterproto.Add
	var sharedKeys, costKeys []counterproto.Key
	for _, a := range adds {
		if isCostNamespace(a.Key.Namespace) {
			costAdds = append(costAdds, a)
		} else {
			sharedAdds = append(sharedAdds, a)
		}
	}
	for _, k := range keys {
		if isCostNamespace(k.Namespace) {
			costKeys = append(costKeys, k)
		} else {
			sharedKeys = append(sharedKeys, k)
		}
	}
	var totals []counterproto.Total
	if len(costAdds) > 0 || len(costKeys) > 0 {
		t, err := r.cost.Sync(ctx, source, reportID, costAdds, costKeys)
		if err != nil {
			return nil, err
		}
		totals = append(totals, t...)
	}
	if len(sharedAdds) > 0 || len(sharedKeys) > 0 {
		t, err := r.shared.Sync(ctx, source, reportID, sharedAdds, sharedKeys)
		if err != nil {
			// Cost was already added to the pending accumulator and the engine resends the
			// whole report, so the cost store must (and does) apply a report ID once.
			return totals, err
		}
		totals = append(totals, t...)
	}
	return totals, nil
}

// Totals reads from the store that holds namespace.
func (r *Routing) Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error) {
	return r.storeOf(namespace).Totals(ctx, namespace, idPrefix)
}

// Delete deletes from the store that holds namespace.
func (r *Routing) Delete(ctx context.Context, namespace, idPrefix string) error {
	return r.storeOf(namespace).Delete(ctx, namespace, idPrefix)
}

// Close closes both stores.
func (r *Routing) Close() error {
	return errors.Join(r.cost.Close(), r.shared.Close())
}

func (r *Routing) storeOf(namespace string) Store {
	if isCostNamespace(namespace) {
		return r.cost
	}
	return r.shared
}
