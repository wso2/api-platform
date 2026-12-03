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

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

// With Redis set up, policy engines write budget spend there themselves, so it is read
// there and sent on, and nothing is kept in this controller. Redis lists the usages whose
// totals changed; they are looked for every second. A (re)connect, or a failure that may
// have lost track of changes, lists them all again, so the next send is a snapshot. Only
// while Redis cannot be reached is spend sent from what this controller counts in memory.

const (
	// usagePollInterval is how often changed spend is looked for in Redis.
	usagePollInterval = time.Second
	// usageStoreTimeout bounds one round of reading spend from Redis and sending it.
	usageStoreTimeout = 30 * time.Second
)

// SetRedis makes the reporter send budget spend from Redis while redis returns a store.
// Call before Start.
func (r *BudgetUsageReporter) SetRedis(redis func() *counterstore.Redis) {
	r.redis = redis
}

// inRedis is the store spend is sent from now; nil while it is sent from memory.
func (r *BudgetUsageReporter) inRedis() *counterstore.Redis {
	if r.redis == nil {
		return nil
	}
	return r.redis()
}

// sendStored sends the spend that changed in Redis. What cannot be sent stays listed
// there and is tried again after usageRetryInterval, or on the next connect.
func (r *BudgetUsageReporter) sendStored(store *counterstore.Redis, send func([]byte) error) {
	r.mu.Lock()
	clear(r.entries) // what was counted in memory while Redis was away is in Redis now
	if r.now().Before(r.retryAt) {
		r.mu.Unlock()
		return
	}
	snapshot := r.snapshot
	r.snapshot = false
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), usageStoreTimeout)
	defer cancel()
	if snapshot {
		if err := store.ListAllSpend(ctx); err != nil {
			r.storeFailed(err)
			return
		}
	}
	usages, err := store.TakeChangedSpend(ctx)
	if err != nil {
		r.storeFailed(err)
		return
	}
	for start := 0; start < len(usages); start += usageMaxPerMessage {
		var entries []UsageEntry
		for _, u := range usages[start:min(start+usageMaxPerMessage, len(usages))] {
			budget, values, ok := budgetspend.ParseCounterID(u.ID)
			if !ok {
				continue
			}
			entries = append(entries, newUsageEntry(budget, u.Window, budgetspend.UsageUUID(budget, values),
				budgetspend.Labels(values), u.Spent, u.Unpriced))
		}
		if len(entries) == 0 {
			continue
		}
		if err := r.sendEntries(entries, send); err != nil {
			r.logger.Debug("Usage not sent; will retry", slog.Any("error", err))
			if err := store.ListSpend(ctx, usages[start:]); err != nil {
				r.storeFailed(err)
				return
			}
			r.retryLater()
			return
		}
	}
}

// storeFailed waits before the next try, which lists all spend again: changes taken off
// the list may not have been sent.
func (r *BudgetUsageReporter) storeFailed(err error) {
	r.logger.Warn("Budget spend could not be read from Redis; will retry", slog.Any("error", err))
	r.mu.Lock()
	r.snapshot = true
	r.mu.Unlock()
	r.retryLater()
}

func (r *BudgetUsageReporter) retryLater() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.retryAt = r.now().Add(usageRetryInterval)
}
