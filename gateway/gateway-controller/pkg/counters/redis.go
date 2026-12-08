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
	"log/slog"
	"sync"
	"time"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

// reconnectTimeout bounds one attempt to get back to Redis.
const reconnectTimeout = 10 * time.Second

// errRedisAway is returned while Redis cannot be reached.
var errRedisAway = errors.New("Redis cannot be reached")

// RedisStore is this controller's connection to the counters in Redis. Policy engines count
// there themselves; the controller reads spend and cost. While Redis cannot be reached, at
// start or later, nothing is counted here: it reconnects, waiting longer after each failed
// attempt (counterstore.DefaultRetry).
type RedisStore struct {
	connect func(ctx context.Context) (*counterstore.Redis, error)
	retry   counterstore.RetryConfig
	logger  *slog.Logger
	// sleep waits d or until stop is closed; it reports whether to go on.
	sleep func(d time.Duration, stop <-chan struct{}) bool

	mu           sync.Mutex
	redis        *counterstore.Redis // nil until the first connection
	down         bool
	reconnecting bool
	stop         chan struct{}
	closed       bool
}

// NewRedisStore connects to Redis and returns the store. When Redis cannot be reached it
// still returns the store, which reconnects in the background.
func NewRedisStore(cfg config.CountersRedisConfig, retention time.Duration, logger *slog.Logger) *RedisStore {
	if retention <= 0 {
		retention = DefaultRetention
	}
	s := newRedisStore(func(context.Context) (*counterstore.Redis, error) { return counterstore.NewRedis(cfg, retention) }, counterstore.DefaultRetry, logger)
	s.start()
	return s
}

func newRedisStore(connect func(context.Context) (*counterstore.Redis, error), retry counterstore.RetryConfig, logger *slog.Logger) *RedisStore {
	if logger == nil {
		logger = slog.Default()
	}
	return &RedisStore{connect: connect, retry: retry, logger: logger, sleep: sleepOrStop, stop: make(chan struct{})}
}

// start makes the first connection, or reconnects in the background.
func (s *RedisStore) start() {
	r, err := s.connect(context.Background())
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.goDownLocked(err)
		return
	}
	s.redis = r
}

// Sync applies adds once per (source, reportID) in Redis and returns the totals of keys.
// While Redis cannot be reached it fails, so the sender sends the report again.
func (s *RedisStore) Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	r := s.Redis()
	if r == nil {
		return nil, errRedisAway
	}
	totals, err := r.Sync(ctx, source, reportID, adds, keys)
	if err != nil {
		s.mu.Lock()
		s.goDownLocked(err)
		s.mu.Unlock()
		return nil, err
	}
	return totals, nil
}

// Redis is the store in Redis while it can be reached, and nil otherwise.
func (s *RedisStore) Redis() *counterstore.Redis {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return nil
	}
	return s.redis
}

// Totals returns the matching counters from Redis.
func (s *RedisStore) Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error) {
	r := s.Redis()
	if r == nil {
		return nil, errRedisAway
	}
	return r.Totals(ctx, namespace, idPrefix)
}

// Close stops reconnecting and closes the Redis connection.
func (s *RedisStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	close(s.stop)
	if s.redis != nil {
		return s.redis.Close()
	}
	return nil
}

// goDownLocked stops using Redis and starts reconnecting, once.
func (s *RedisStore) goDownLocked(cause error) {
	if !s.down {
		s.logger.Warn("Redis cannot be reached: reconnecting", slog.Any("error", cause))
	}
	s.down = true
	if s.reconnecting || s.closed {
		return
	}
	s.reconnecting = true
	go s.reconnect()
}

// reconnect tries Redis again until it is back, waiting longer after each failed attempt.
func (s *RedisStore) reconnect() {
	wait := s.retry.InitialDuration
	for attempt := 1; ; attempt++ {
		if !s.sleep(wait, s.stop) {
			return
		}
		err := s.recover()
		if err == nil {
			s.logger.Info("Redis is back", slog.Int("attempts", attempt))
			return
		}
		next := time.Duration(float64(wait) * s.retry.ProgressionFactor)
		if next > s.retry.MaxDuration {
			next = s.retry.MaxDuration
		}
		s.logger.Warn("Redis still cannot be reached",
			slog.Int("attempt", attempt), slog.String("next_retry_in", next.String()), slog.Any("error", err))
		wait = next
	}
}

// recover connects if needed and checks Redis answers; on success Redis is used again. It
// does not hold the lock during Redis calls.
func (s *RedisStore) recover() error {
	ctx, cancel := context.WithTimeout(context.Background(), reconnectTimeout)
	defer cancel()
	s.mu.Lock()
	r, closed := s.redis, s.closed
	s.mu.Unlock()
	if closed {
		return nil
	}
	if r == nil {
		var err error
		if r, err = s.connect(ctx); err != nil {
			return err
		}
	} else if err := r.Ping(ctx); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		if s.redis == nil {
			_ = r.Close()
		}
		return nil
	}
	s.redis = r
	s.down = false
	s.reconnecting = false
	return nil
}

func sleepOrStop(d time.Duration, stop <-chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-stop:
		return false
	}
}
