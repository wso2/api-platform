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
	"log/slog"
	"time"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/gateway/common/counterproto"
)

// RedisStore is the counter store in Redis (counterstore.Redis).
type RedisStore interface {
	// Sync applies adds once per (source, reportID) and returns the totals of keys.
	Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error)
	Ping(ctx context.Context) error
	Close() error
}

// runRedis syncs with Redis every Interval. While Redis cannot be reached the counters go
// through the controller, and Redis is tried again after waits that grow with each failure
// ([counters.redis.retry_config]).
func (s *Syncer) runRedis(ctx context.Context) {
	var store RedisStore
	defer func() {
		if store != nil {
			_ = store.Close()
		}
	}()
	var wait time.Duration // 0 while Redis is in use
	for ctx.Err() == nil {
		var err error
		if store == nil {
			var opened RedisStore
			if opened, err = s.Redis(ctx); err == nil {
				store = opened
			}
		}
		if err == nil {
			err = s.syncRedis(ctx, store)
		}
		if ctx.Err() != nil {
			return
		}
		pause := s.Interval
		switch {
		case err != nil:
			s.Service.setDirect(false)
			if wait == 0 {
				wait = s.RedisRetry.InitialDuration
			} else {
				wait = min(time.Duration(float64(wait)*s.RedisRetry.ProgressionFactor), s.RedisRetry.MaxDuration)
			}
			pause = wait
			s.Logger.Warn("Redis cannot be reached: counters go through the gateway-controller until it can",
				slog.Any("error", err), slog.String("retry_in", wait.String()))
		case wait != 0:
			wait = 0
			s.Logger.Info("Redis is back: counters are synced with it again")
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}

// syncRedis syncs the counters in use with Redis. Coming back from the controller, Redis
// is used again only once it answers and has taken the report that was waiting for it.
func (s *Syncer) syncRedis(ctx context.Context, store RedisStore) error {
	if !s.Service.isDirect() {
		if err := store.Ping(ctx); err != nil {
			return err
		}
		if err := s.sendRedis(ctx, store); err != nil {
			return err
		}
		s.Service.setDirect(true)
	}
	return s.sendRedis(ctx, store)
}

// sendRedis writes and reads the batches that go to Redis, one after another.
func (s *Syncer) sendRedis(ctx context.Context, store RedisStore) error {
	for _, keys := range s.Service.batches(viaRedis) {
		req := s.Service.request(viaRedis, keys)
		if len(req.Counters) == 0 {
			continue // every counter of the batch was forgotten meanwhile
		}
		adds, read, _ := req.Parts(readBack)
		var totals []counterproto.Total
		if len(adds)+len(read) > 0 {
			source, number := counterproto.SplitID(req.ID)
			callCtx, cancel := context.WithTimeout(ctx, s.Timeout)
			var err error
			totals, err = store.Sync(callCtx, source, number, adds, read)
			cancel()
			if err != nil {
				return err
			}
		}
		s.Service.apply(viaRedis, counterproto.Counted(req.ID, totals))
	}
	return nil
}

// readBack reports whether a counter's total is read: AI cost counters are only added to.
func readBack(key counterproto.Key) bool { return !budgetspend.IsCostNamespace(key.Namespace) }
