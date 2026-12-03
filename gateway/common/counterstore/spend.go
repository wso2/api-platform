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

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// Budget spend stays in its counters; the list of changed counters says which totals a
// gateway-controller has yet to send on. A usage is taken off the list before its totals
// are read, so a change made meanwhile puts it back.

// Spend is one budget usage's totals in one period.
type Spend struct {
	// ID is the usage counter's ID (see common/budgetspend), Window its period's start.
	ID       string
	Window   int64
	Spent    float64
	Unpriced float64
}

// The namespaces of the budget spend counters (see common/budgetspend); both begin with
// the first.
const (
	spendNamespace    = "budget"
	unpricedNamespace = "budget-unpriced"
)

func (s Spend) keys() [2]counterproto.Key {
	return [2]counterproto.Key{
		{Namespace: spendNamespace, ID: s.ID, Window: s.Window},
		{Namespace: unpricedNamespace, ID: s.ID, Window: s.Window},
	}
}

func (g goRedis) SAdd(ctx context.Context, key string, ttl time.Duration, members ...string) error {
	_, err := g.client.Pipelined(ctx, func(p redis.Pipeliner) error {
		p.SAdd(ctx, key, anys(members)...)
		p.Expire(ctx, key, ttl)
		return nil
	})
	return err
}

// TakeChangedSpend takes the budget usages changed since they were last taken off the list,
// and returns their totals now. Usages whose counters are gone are left out.
func (r *Redis) TakeChangedSpend(ctx context.Context) ([]Spend, error) {
	changed, err := r.backend.SetScan(ctx, r.ChangedKey(), globEscaper.Replace(r.prefix+spendNamespace)+"*")
	if err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	var usages []Spend
	seen := map[Spend]bool{}
	for rest := changed; len(rest) > 0; {
		n := min(len(rest), scanCount)
		if err := r.backend.SRem(ctx, r.ChangedKey(), rest[:n]...); err != nil {
			return nil, fmt.Errorf("counter store: %w", err)
		}
		for _, redisKey := range rest[:n] {
			key, ok := r.parseKey(redisKey)
			if !ok || (key.Namespace != spendNamespace && key.Namespace != unpricedNamespace) {
				continue
			}
			if usage := (Spend{ID: key.ID, Window: key.Window}); !seen[usage] {
				seen[usage] = true
				usages = append(usages, usage)
			}
		}
		rest = rest[n:]
	}
	var keys []string
	for _, u := range usages {
		for _, key := range u.keys() {
			keys = append(keys, r.Key(key))
		}
	}
	totals, _, err := r.read(ctx, keys)
	if err != nil {
		return nil, err
	}
	found := make(map[counterproto.Key]float64, len(totals))
	for _, t := range totals {
		found[t.Key] = t.Total
	}
	taken := usages[:0]
	for _, u := range usages {
		k := u.keys()
		spent, hasSpent := found[k[0]]
		unpriced, hasUnpriced := found[k[1]]
		if !hasSpent && !hasUnpriced {
			continue
		}
		u.Spent, u.Unpriced = spent, unpriced
		taken = append(taken, u)
	}
	return taken, nil
}

// ListSpend lists usages as changed again, as when their totals could not be sent on.
func (r *Redis) ListSpend(ctx context.Context, usages []Spend) error {
	var keys []string
	for _, u := range usages {
		keys = append(keys, r.Key(u.keys()[0])) // either counter names the usage
	}
	return r.list(ctx, keys)
}

// ListAllSpend lists every budget usage as changed, so that all totals are sent on again.
func (r *Redis) ListAllSpend(ctx context.Context) error {
	keys, err := r.backend.Scan(ctx, globEscaper.Replace(r.prefix+spendNamespace)+"*")
	if err != nil {
		return fmt.Errorf("counter store: %w", err)
	}
	return r.list(ctx, keys)
}

// list adds counters to the list of changed ones.
func (r *Redis) list(ctx context.Context, keys []string) error {
	for len(keys) > 0 {
		n := min(len(keys), scanCount)
		if err := r.backend.SAdd(ctx, r.ChangedKey(), r.retention, keys[:n]...); err != nil {
			return fmt.Errorf("counter store: %w", err)
		}
		keys = keys[n:]
	}
	return nil
}
