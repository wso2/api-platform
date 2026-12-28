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
// have lost track of changes, lists them all again, so the next send is a snapshot. While
// Redis cannot be reached nothing is sent: policy engines keep their spend until it is back.

const (
	// usagePollInterval is how often changed spend is looked for in Redis.
	usagePollInterval = time.Second
	// usageStoreTimeout bounds one round of reading spend from Redis and sending it.
	usageStoreTimeout = 30 * time.Second
)

// SetRedis makes the reporter send budget spend from Redis, which redis returns while it
// can be reached. Call before Start.
func (r *BudgetUsageReporter) SetRedis(redis func() *counterstore.Redis) {
	r.redis = redis
}

// sendStored sends the spend that changed in Redis. What cannot be sent stays listed
// there and is tried again after usageRetryInterval, or on the next connect.
func (r *BudgetUsageReporter) sendStored(store *counterstore.Redis, send func([]byte) error) {
	// Left listed for a controller that can send it; the (re)connect sends everything.
	if r.connected != nil && !r.connected() {
		return
	}
	r.mu.Lock()
	if r.now().Before(r.retryAt) {
		r.mu.Unlock()
		return
	}
	snapshot := r.snapshot
	r.snapshot = false
	var resend []string
	for name := range r.resend {
		resend = append(resend, name)
	}
	clear(r.resend)
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), usageStoreTimeout)
	defer cancel()
	if snapshot {
		if err := store.ListAllSpend(ctx); err != nil {
			r.storeFailed(err)
			return
		}
	}
	// A snapshot covers the resends; a failure here is followed by one.
	if !snapshot && len(resend) > 0 {
		if err := r.listCurrent(ctx, store, resend); err != nil {
			r.storeFailed(err)
			return
		}
	}
	usages, err := store.TakeChangedSpend(ctx)
	if err != nil {
		r.storeFailed(err)
		return
	}
	_, nameOf := r.readBudgets()
	for start := 0; start < len(usages); start += usageMaxPerMessage {
		var entries []UsageEntry
		for _, u := range usages[start:min(start+usageMaxPerMessage, len(usages))] {
			budgetKey, values, ok := budgetspend.ParseCounterID(u.ID)
			if !ok {
				continue
			}
			entries = append(entries, newUsageEntry(nameOf, budgetKey, u.Source, values, u.Window, u.Spent, u.Unpriced))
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

// listCurrent lists the current period's totals of the named budgets' keys as changed.
func (r *BudgetUsageReporter) listCurrent(ctx context.Context, store *counterstore.Redis, names []string) error {
	byName, _ := r.readBudgets()
	var usages []counterstore.Spend
	for _, name := range names {
		b, ok := byName[name]
		if !ok {
			continue // gone meanwhile
		}
		for _, namespace := range []string{budgetspend.NamespaceSpend, budgetspend.NamespaceUnpriced} {
			totals, err := store.Totals(ctx, namespace, budgetspend.CounterIDPrefix(b.key))
			if err != nil {
				return err
			}
			for _, t := range totals {
				if t.Key.Window == b.window {
					usages = append(usages, counterstore.Spend{ID: t.Key.ID, Window: b.window})
				}
			}
		}
	}
	return store.ListSpend(ctx, usages)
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
