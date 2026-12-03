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
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// AI cost waits in its counters until the control plane has it: their values are what is
// not sent yet. One gateway-controller at a time sends it, the holder of "cost-lease", as
// batches numbered under the source in "cost-sender". Taking a batch moves its amounts out
// of the counters into "cost-batch", in one step, where it stays until it is acknowledged,
// so it outlives the controller that took it.

const (
	costLease  = "cost-lease"
	costBatch  = "cost-batch"
	costSender = "cost-sender"
)

// costPrefix begins the namespaces of the AI cost counters (see common/budgetspend).
const costPrefix = "cost"

// leaseScript takes the lease at KEYS[1] for ARGV[1], or renews it, for ARGV[2] ms.
var leaseScript = redis.NewScript(`
local holder = redis.call('GET', KEYS[1])
if holder == false or holder == ARGV[1] then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', tonumber(ARGV[2]))
  return 1
end
return 0
`)

// deleteIfScript deletes KEYS[1] while it still holds ARGV[1].
var deleteIfScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

// senderScript returns the batch source and last batch number at KEYS[1], making ARGV[1]
// the source when there is none.
var senderScript = redis.NewScript(`
redis.call('HSETNX', KEYS[1], 'source', ARGV[1])
return {redis.call('HGET', KEYS[1], 'source'), redis.call('HGET', KEYS[1], 'seq') or '0'}
`)

// takeScript moves a batch out of the counters, only for the lease holder, with no batch
// kept yet and the batch next in number.
//
// KEYS[1] is the lease, KEYS[2] the batch, KEYS[3] the sender, KEYS[4] the set of changed
// counters and KEYS[5..] the counters taken from. ARGV[1] is the holder, ARGV[2] the batch's
// number, ARGV[3] the batch and ARGV[4..] the amounts taken. A counter left with nothing is
// removed; one that expired since it was read is left alone.
var takeScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] or redis.call('EXISTS', KEYS[2]) == 1 then
  return 0
end
if tonumber(redis.call('HGET', KEYS[3], 'seq') or '0') ~= tonumber(ARGV[2]) - 1 then
  return 0
end
for i = 5, #KEYS do
  if redis.call('EXISTS', KEYS[i]) == 1 then
    local left = tonumber(redis.call('INCRBYFLOAT', KEYS[i], '-' .. ARGV[i - 1]))
    if math.abs(left) < 1e-12 then
      redis.call('DEL', KEYS[i])
      redis.call('SREM', KEYS[4], KEYS[i])
    end
  end
end
redis.call('SET', KEYS[2], ARGV[3])
redis.call('HSET', KEYS[3], 'seq', ARGV[2])
return 1
`)

func (g goRedis) Lease(ctx context.Context, key, holder string, ttl time.Duration) (bool, error) {
	held, err := leaseScript.Run(ctx, g.client, []string{key}, holder, ttl.Milliseconds()).Int()
	return held == 1, err
}

func (g goRedis) DeleteIf(ctx context.Context, key, value string) error {
	return deleteIfScript.Run(ctx, g.client, []string{key}, value).Err()
}

func (g goRedis) Get(ctx context.Context, key string) (string, bool, error) {
	v, err := g.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (g goRedis) Sender(ctx context.Context, key, newSource string) ([]string, error) {
	return senderScript.Run(ctx, g.client, []string{key}, newSource).StringSlice()
}

func (g goRedis) Take(ctx context.Context, keys []string, args []any) (bool, error) {
	taken, err := takeScript.Run(ctx, g.client, keys, args...).Int()
	return taken == 1, err
}

func (g goRedis) SetScan(ctx context.Context, key, pattern string) ([]string, error) {
	var members []string
	iter := g.client.SScan(ctx, key, 0, pattern, scanCount).Iterator()
	for iter.Next(ctx) {
		members = append(members, iter.Val())
	}
	return members, iter.Err()
}

// HoldCostLease takes the right to send AI cost for holder, or keeps it, for ttl. It is
// false while another holds it.
func (r *Redis) HoldCostLease(ctx context.Context, holder string, ttl time.Duration) (bool, error) {
	held, err := r.backend.Lease(ctx, r.prefix+costLease, holder, ttl)
	if err != nil {
		return false, fmt.Errorf("counter store: %w", err)
	}
	return held, nil
}

// DropCostLease gives the right to send up, if holder has it, so another need not wait.
func (r *Redis) DropCostLease(ctx context.Context, holder string) error {
	if err := r.backend.DeleteIf(ctx, r.prefix+costLease, holder); err != nil {
		return fmt.Errorf("counter store: %w", err)
	}
	return nil
}

// CostSender returns the source batches are sent under, the same for every controller of
// this store (newSource becomes it while there is none, as after Redis lost its data), and
// the number of the last batch taken.
func (r *Redis) CostSender(ctx context.Context, newSource string) (source string, last uint64, err error) {
	out, err := r.backend.Sender(ctx, r.prefix+costSender, newSource)
	if err != nil {
		return "", 0, fmt.Errorf("counter store: %w", err)
	}
	if len(out) != 2 {
		return "", 0, fmt.Errorf("counter store: cost sender is %q", out)
	}
	if last, err = strconv.ParseUint(out[1], 10, 64); err != nil {
		return "", 0, fmt.Errorf("counter store: last cost batch number %q: %w", out[1], err)
	}
	return out[0], last, nil
}

// CostBatch returns the batch taken and not yet released; nil when there is none.
func (r *Redis) CostBatch(ctx context.Context) ([]byte, error) {
	v, found, err := r.backend.Get(ctx, r.prefix+costBatch)
	if err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	if !found {
		return nil, nil
	}
	return []byte(v), nil
}

// UnsentCost returns the AI cost counters holding something not yet taken into a batch.
func (r *Redis) UnsentCost(ctx context.Context) ([]counterproto.Total, error) {
	keys, err := r.backend.SetScan(ctx, r.ChangedKey(), globEscaper.Replace(r.prefix+costPrefix)+"*")
	if err != nil {
		return nil, fmt.Errorf("counter store: %w", err)
	}
	totals, gone, err := r.read(ctx, keys)
	if err != nil {
		return nil, err
	}
	if len(gone) > 0 { // expired: nothing left to send
		if err := r.backend.SRem(ctx, r.ChangedKey(), gone...); err != nil {
			return nil, fmt.Errorf("counter store: %w", err)
		}
	}
	return totals, nil
}

// TakeCostBatch moves taken out of the cost counters and keeps batch, numbered seq, in
// their place. It is false, changing nothing, when holder does not have the lease, a batch
// is already kept or seq does not follow the last one.
func (r *Redis) TakeCostBatch(ctx context.Context, holder string, seq uint64, taken []counterproto.Add, batch []byte) (bool, error) {
	keys := []string{r.prefix + costLease, r.prefix + costBatch, r.prefix + costSender, r.ChangedKey()}
	args := []any{holder, strconv.FormatUint(seq, 10), string(batch)}
	for _, t := range taken {
		keys = append(keys, r.Key(t.Key))
		args = append(args, strconv.FormatFloat(t.Delta, 'f', -1, 64))
	}
	ok, err := r.backend.Take(ctx, keys, args)
	if err != nil {
		return false, fmt.Errorf("counter store: %w", err)
	}
	return ok, nil
}

// ReleaseCostBatch forgets batch, once the control plane has it, if it is still the one
// kept.
func (r *Redis) ReleaseCostBatch(ctx context.Context, batch []byte) error {
	if err := r.backend.DeleteIf(ctx, r.prefix+costBatch, string(batch)); err != nil {
		return fmt.Errorf("counter store: %w", err)
	}
	return nil
}
