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

package counterstore

import "context"

// AI cost is sent on as running totals, as budget spend is (spend.go): the list of changed
// counters says which totals a gateway-controller has yet to send on. A hash holds one
// month's totals for one combination of cost values, and an ID of its own (sourceField), so
// the control plane tells apart the totals of two stores, and of one store before and after
// it lost its data.

// Cost is the running total of one combination of cost values in one month.
type Cost struct {
	// ID is the cost counter's ID (see common/budgetspend), Window its month's start.
	ID     string
	Window int64
	// Source is the hash's own ID.
	Source           string
	USD              float64
	MissingPrice     float64
	UsageUnavailable float64
}

func (c Cost) usage() Spend { return Spend{ID: c.ID, Window: c.Window} }

// TakeChangedCost takes the cost totals changed since they were last taken off the list,
// and returns them as they are now. Those whose hashes are gone are left out.
func (r *Redis) TakeChangedCost(ctx context.Context) ([]Cost, error) {
	taken, err := r.takeChanged(ctx, costHash)
	if err != nil {
		return nil, err
	}
	costs := make([]Cost, 0, len(taken))
	for _, h := range taken {
		costs = append(costs, Cost{
			ID: h.key.ID, Window: h.key.Window, Source: h.fields[sourceField],
			USD:              h.number(costFieldUSD),
			MissingPrice:     h.number(costFieldMissingPrice),
			UsageUnavailable: h.number(costFieldUsageUnavailable),
		})
	}
	return costs, nil
}

// ListCost lists totals as changed again, as when they could not be sent on.
func (r *Redis) ListCost(ctx context.Context, costs []Cost) error {
	usages := make([]Spend, len(costs))
	for i, c := range costs {
		usages[i] = c.usage()
	}
	return r.listHashes(ctx, costHash, usages)
}

// ListAllCost lists every cost total as changed, so that all of them are sent on again.
func (r *Redis) ListAllCost(ctx context.Context) error {
	return r.listAll(ctx, costHash)
}
