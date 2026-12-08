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

package controlplane

import (
	"context"
	"log/slog"
	"time"

	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
)

// With Redis set up, policy engines add AI cost to counters there, so it is read there and
// sent on as budget spend is (budget_usage_store.go): Redis lists the totals that changed,
// and a (re)connect, or a failure that may have lost track of changes, lists them all
// again. Any gateway-controller sharing the Redis may send a total; the control plane keeps
// the higher.

// costStoreTimeout bounds one round of reading cost from Redis and sending it.
const costStoreTimeout = 30 * time.Second

// sendStored sends the cost totals that changed in Redis. What cannot be sent stays listed
// there and is tried again after costRetryInterval, or on the next connect.
func (r *CostReporter) sendStored(store *counterstore.Redis) {
	r.mu.Lock()
	snapshot := r.snapshot
	r.snapshot = false
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), costStoreTimeout)
	defer cancel()
	if snapshot {
		if err := store.ListAllCost(ctx); err != nil {
			r.storeFailed(err)
			return
		}
	}
	costs, err := store.TakeChangedCost(ctx)
	if err != nil {
		r.storeFailed(err)
		return
	}
	for start := 0; start < len(costs); start += costMaxRows {
		var rows []counters.CostRow
		for _, c := range costs[start:min(start+costMaxRows, len(costs))] {
			if row, ok := counters.NewCostRow(c.ID, c.Window, c.Source, c.USD, c.MissingPrice, c.UsageUnavailable); ok {
				rows = append(rows, row)
			}
		}
		if len(rows) == 0 {
			continue
		}
		if err := r.sendRows(rows); err != nil {
			r.logger.Debug("AI cost not sent; will retry", slog.Any("error", err))
			if err := store.ListCost(ctx, costs[start:]); err != nil {
				r.storeFailed(err)
				return
			}
			r.retryLater()
			return
		}
	}
}

// storeFailed waits before the next try, which lists all cost again: changes taken off the
// list may not have been sent.
func (r *CostReporter) storeFailed(err error) {
	r.logger.Warn("AI cost could not be read from Redis; will retry", slog.Any("error", err))
	r.mu.Lock()
	r.snapshot = true
	r.mu.Unlock()
	r.retryLater()
}

// ReportStoredCost makes the client also send the AI cost totals kept in the store redis
// returns. Call after ReportCost and before Start.
func (c *Client) ReportStoredCost(redis func() *counterstore.Redis) {
	c.costReporter.redis = redis
}
