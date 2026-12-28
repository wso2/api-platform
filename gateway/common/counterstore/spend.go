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
	"strconv"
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
	ID     string
	Window int64
	// Source is the hash's own ID; empty for a hash made before hashes had one.
	Source   string
	Spent    float64
	Unpriced float64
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
	taken, err := r.takeChanged(ctx, spendHash)
	if err != nil {
		return nil, err
	}
	usages := make([]Spend, 0, len(taken))
	for _, h := range taken {
		usages = append(usages, Spend{
			ID: h.key.ID, Window: h.key.Window, Source: h.fields[sourceField],
			Spent: h.number(spendFieldSpent), Unpriced: h.number(spendFieldUnpriced),
		})
	}
	return usages, nil
}

// ListSpend lists usages as changed again, as when their totals could not be sent on.
func (r *Redis) ListSpend(ctx context.Context, usages []Spend) error {
	return r.listHashes(ctx, spendHash, usages)
}

// ListAllSpend lists every budget usage as changed, so that all totals are sent on again.
func (r *Redis) ListAllSpend(ctx context.Context) error {
	return r.listAll(ctx, spendHash)
}

// hash is one stored hash: whose it is, and its fields.
type hash struct {
	key    counterproto.Key
	fields map[string]string
}

// number is the field's amount, 0 when it has none.
func (h hash) number(field string) float64 {
	v, err := strconv.ParseFloat(h.fields[field], 64)
	if err != nil {
		return 0
	}
	return v
}

// takeChanged takes the hashes of name off the list of changed counters and reads them.
// Those that are gone, as expired ones, are left out.
func (r *Redis) takeChanged(ctx context.Context, name string) ([]hash, error) {
	// A list being read is kept; one nothing reads expires.
	if err := r.backend.Expire(ctx, r.ChangedKey(), r.changedFor); err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	changed, err := r.backend.SetScan(ctx, r.ChangedKey(), r.pattern(name, ""))
	if err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	var taken []hash
	for len(changed) > 0 {
		n := min(len(changed), scanCount)
		if err := r.backend.SRem(ctx, r.ChangedKey(), changed[:n]...); err != nil {
			return nil, fmt.Errorf("counter store: %w", err)
		}
		hashes, err := r.read(ctx, changed[:n])
		if err != nil {
			return nil, err
		}
		taken = append(taken, hashes...)
		changed = changed[n:]
	}
	return taken, nil
}

// listHashes lists the hashes of name that hold usages' totals as changed.
func (r *Redis) listHashes(ctx context.Context, name string, usages []Spend) error {
	keys := make([]string, len(usages))
	for i, u := range usages {
		keys[i] = r.hashKey(name, u.ID, u.Window)
	}
	return r.list(ctx, keys)
}

// listAll lists every hash of name as changed.
func (r *Redis) listAll(ctx context.Context, name string) error {
	keys, err := r.backend.Scan(ctx, r.pattern(name, ""))
	if err != nil {
		return fmt.Errorf("counter store: %w", err)
	}
	return r.list(ctx, keys)
}

// list adds hashes to the list of changed ones.
func (r *Redis) list(ctx context.Context, keys []string) error {
	for len(keys) > 0 {
		n := min(len(keys), scanCount)
		if err := r.backend.SAdd(ctx, r.ChangedKey(), r.changedFor, keys[:n]...); err != nil {
			return fmt.Errorf("counter store: %w", err)
		}
		keys = keys[n:]
	}
	return nil
}
