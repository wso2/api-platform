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
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/wso2/api-platform/gateway/common/counterproto"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

// flushTimeout bounds adding what was counted during an outage to Redis.
const flushTimeout = 10 * time.Second

// Failover is the Redis store that keeps counting in this controller's memory while Redis
// cannot be reached, at start or later. Memory starts from the last totals read from Redis,
// by this controller or by an engine (StartFrom), so a limit is not reset by an outage. Meanwhile it reconnects, waiting longer after each
// failed attempt (counters.redis.retry_config). Once Redis is back, what was counted meanwhile is
// added to it once and Redis is used again.
//
// Each controller adds only what its own policy engines reported, so totals are right
// again after every controller has caught up; until then a controller sees only its own
// engines' spend on top of the last totals.
type Failover struct {
	connect func(ctx context.Context) (*counterstore.Redis, error)
	retry   config.CountersRedisRetryConfig
	logger  *slog.Logger
	now     func() time.Time
	// sleep waits d or until stop is closed; it reports whether to go on.
	sleep func(d time.Duration, stop <-chan struct{}) bool

	mu           sync.Mutex
	redis        *counterstore.Redis // nil until the first connection
	down         bool
	reconnecting bool
	stop         chan struct{}
	closed       bool

	// last holds the latest total read from Redis for each key, and when it was heard of.
	last map[counterproto.Key]memoryCounter
	// queued are reports to add to Redis, in order, each under its own report ID so a
	// report Redis applied before failing is not applied twice.
	queued []queuedReport
	// held sums the adds reported while Redis was down that are not queued yet.
	held map[counterproto.Key]float64
	// deletes are clears made while Redis was down, applied to it before what was
	// counted meanwhile.
	deletes []prefixDelete
	// applied remembers the reports counted in memory, so a resent one is counted once.
	applied   map[string]time.Time
	retention time.Duration
	lastSweep time.Time
}

type prefixDelete struct{ namespace, idPrefix string }

type queuedReport struct {
	source, reportID string
	adds             []counterproto.Add
}

// failoverSource marks the report that adds what a controller counted while Redis was down.
const failoverSource = "failover"

// NewFailover connects to Redis and returns the store. When Redis cannot be reached it
// still returns the store, counting in memory and reconnecting in the background.
func NewFailover(cfg config.CountersRedisConfig, retention time.Duration, logger *slog.Logger) *Failover {
	f := newFailover(func(context.Context) (*counterstore.Redis, error) { return counterstore.NewRedis(cfg, retention) }, cfg.Retry, retention, logger)
	f.start()
	return f
}

func newFailover(connect func(context.Context) (*counterstore.Redis, error), retry config.CountersRedisRetryConfig, retention time.Duration, logger *slog.Logger) *Failover {
	if retention <= 0 {
		retention = DefaultRetention
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Failover{
		connect:   connect,
		retry:     retry,
		logger:    logger,
		now:       time.Now,
		sleep:     sleepOrStop,
		stop:      make(chan struct{}),
		last:      map[counterproto.Key]memoryCounter{},
		held:      map[counterproto.Key]float64{},
		applied:   map[string]time.Time{},
		retention: retention,
	}
}

// start makes the first connection, or counts in memory and reconnects in the background.
func (f *Failover) start() {
	r, err := f.connect(context.Background())
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		f.logger.Warn("Redis cannot be reached: counting in memory until it can",
			slog.Any("error", err))
		f.goDownLocked()
		return
	}
	f.redis = r
}

// Sync applies adds once per (source, reportID) and returns the totals of keys: from Redis,
// or from memory while Redis cannot be reached. It fails only after Close.
func (f *Failover) Sync(ctx context.Context, source, reportID string, adds []counterproto.Add, keys []counterproto.Key) ([]counterproto.Total, error) {
	f.mu.Lock()
	r, down := f.redis, f.down
	f.mu.Unlock()
	if !down && r != nil {
		totals, err := r.Sync(ctx, source, reportID, adds, keys)
		if err == nil {
			f.remember(totals)
			return totals, nil
		}
		f.mu.Lock()
		if !f.down {
			f.logger.Warn("Redis cannot be reached: counting in memory until it can",
				slog.Any("error", err))
			f.goDownLocked()
		}
		// Redis may have applied it before failing: queue it under its own ID so it is
		// added once, and count it in memory.
		f.queueLocked(source, reportID, adds)
		f.mu.Unlock()
		return f.memoryTotals(keys), nil
	}

	f.mu.Lock()
	now := f.now()
	f.sweepLocked(now)
	if len(adds) > 0 {
		marker := source + "\x00" + reportID
		if _, done := f.applied[marker]; !done {
			f.applied[marker] = now
			for _, add := range adds {
				f.held[add.Key] += add.Delta
			}
		}
	}
	f.mu.Unlock()
	return f.memoryTotals(keys), nil
}

// Redis is the store in Redis while it can be reached, and nil while this controller
// counts in memory.
func (f *Failover) Redis() *counterstore.Redis {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return nil
	}
	return f.redis
}

// StartFrom takes totals an engine last read from Redis, where it counts itself while it
// can reach it, as places to count from if this controller cannot reach Redis either. The
// higher of the two readings is kept; whatever Redis answers replaces it.
func (f *Failover) StartFrom(inRedis []counterproto.Total) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	for _, t := range inRedis {
		total := t.Total
		if known, ok := f.last[t.Key]; ok {
			total = max(total, known.total)
		}
		f.last[t.Key] = memoryCounter{total: total, touched: now}
	}
}

// Totals returns the matching counters: from Redis, or from memory while it cannot be
// reached.
func (f *Failover) Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error) {
	f.mu.Lock()
	r, down := f.redis, f.down
	f.mu.Unlock()
	if !down && r != nil {
		if totals, err := r.Totals(ctx, namespace, idPrefix); err == nil {
			return totals, nil
		}
	}
	f.mu.Lock()
	keys := map[counterproto.Key]bool{}
	for key := range f.last {
		keys[key] = true
	}
	for key := range f.held {
		keys[key] = true
	}
	for _, q := range f.queued {
		for _, add := range q.adds {
			keys[add.Key] = true
		}
	}
	var wanted []counterproto.Key
	for key := range keys {
		if matches(key, namespace, idPrefix) {
			wanted = append(wanted, key)
		}
	}
	f.mu.Unlock()
	return f.memoryTotals(wanted), nil
}

// Delete removes the matching counters from memory and from Redis; while Redis cannot be
// reached the delete is kept and applied to it first when it is back.
func (f *Failover) Delete(ctx context.Context, namespace, idPrefix string) error {
	f.mu.Lock()
	for key := range f.last {
		if matches(key, namespace, idPrefix) {
			delete(f.last, key)
		}
	}
	for key := range f.held {
		if matches(key, namespace, idPrefix) {
			delete(f.held, key)
		}
	}
	for i := range f.queued {
		kept := f.queued[i].adds[:0:0]
		for _, add := range f.queued[i].adds {
			if !matches(add.Key, namespace, idPrefix) {
				kept = append(kept, add)
			}
		}
		f.queued[i].adds = kept
	}
	r, down := f.redis, f.down
	if down || r == nil {
		f.deletes = append(f.deletes, prefixDelete{namespace, idPrefix})
		f.mu.Unlock()
		return nil
	}
	f.mu.Unlock()
	if err := r.Delete(ctx, namespace, idPrefix); err != nil {
		f.mu.Lock()
		f.deletes = append(f.deletes, prefixDelete{namespace, idPrefix})
		if !f.down {
			f.logger.Warn("Redis cannot be reached: counting in memory until it can", slog.Any("error", err))
			f.goDownLocked()
		}
		f.mu.Unlock()
	}
	return nil
}

// Close stops reconnecting and closes the Redis connection.
func (f *Failover) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	close(f.stop)
	if f.redis != nil {
		return f.redis.Close()
	}
	return nil
}

// remember keeps totals Redis returned, the base for memory if Redis goes away.
func (f *Failover) remember(totals []counterproto.Total) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	for _, t := range totals {
		f.last[t.Key] = memoryCounter{total: t.Total, touched: now}
	}
	f.sweepLocked(now)
}

// memoryTotals is the last Redis total of each key plus what is waiting to be added.
func (f *Failover) memoryTotals(keys []counterproto.Key) []counterproto.Total {
	f.mu.Lock()
	defer f.mu.Unlock()
	totals := make([]counterproto.Total, 0, len(keys))
	for _, key := range keys {
		total := f.last[key].total + f.held[key]
		for _, q := range f.queued {
			for _, add := range q.adds {
				if add.Key == key {
					total += add.Delta
				}
			}
		}
		totals = append(totals, counterproto.Total{Key: key, Total: total})
	}
	return totals
}

func (f *Failover) queueLocked(source, reportID string, adds []counterproto.Add) {
	if len(adds) == 0 {
		return
	}
	f.applied[source+"\x00"+reportID] = f.now()
	f.queued = append(f.queued, queuedReport{source: source, reportID: reportID, adds: adds})
}

// goDownLocked switches to memory and starts reconnecting, once.
func (f *Failover) goDownLocked() {
	f.down = true
	if f.reconnecting || f.closed {
		return
	}
	f.reconnecting = true
	go f.reconnect()
}

// reconnect tries Redis again until it is back, waiting longer after each failed attempt.
func (f *Failover) reconnect() {
	wait := f.retry.InitialDuration
	for attempt := 1; ; attempt++ {
		if !f.sleep(wait, f.stop) {
			return
		}
		err := f.recover()
		if err == nil {
			f.logger.Info("Redis is back: counters are kept in Redis again", slog.Int("attempts", attempt))
			return
		}
		next := time.Duration(float64(wait) * f.retry.ProgressionFactor)
		if next > f.retry.MaxDuration {
			next = f.retry.MaxDuration
		}
		f.logger.Warn("Redis still cannot be reached: counting in memory",
			slog.Int("attempt", attempt), slog.String("next_retry_in", next.String()), slog.Any("error", err))
		wait = next
	}
}

// recover connects if needed and, once Redis answers, adds what was counted meanwhile;
// on success Redis is used again. It does not hold the lock during Redis calls, so reports keep
// being counted in memory, without waiting, while Redis is still away or slow.
func (f *Failover) recover() error {
	ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()
	f.mu.Lock()
	r, closed := f.redis, f.closed
	f.mu.Unlock()
	if closed {
		return nil
	}
	if r == nil {
		var err error
		if r, err = f.connect(ctx); err != nil {
			return err
		}
	} else if err := r.Ping(ctx); err != nil {
		return err
	}

	f.mu.Lock()
	if f.closed {
		if f.redis == nil {
			_ = r.Close()
		}
		f.mu.Unlock()
		return nil
	}
	f.redis = r
	f.mu.Unlock()

	// Each step takes the lock only to pick and to finish it, not across the Redis call, so
	// reports keep being counted in memory meanwhile and are added by a later step. Sync and
	// Delete only append while Redis is marked down, so the first item stays the same one.
	for {
		f.mu.Lock()
		var (
			del      *prefixDelete
			report   queuedReport
			isReport bool
		)
		if len(f.deletes) > 0 {
			// Clears made meanwhile go first, so what was counted after them is kept.
			d := f.deletes[0]
			del = &d
		} else {
			// What was summed in memory becomes one report, kept under one ID until Redis takes it.
			if len(f.held) > 0 {
				adds := make([]counterproto.Add, 0, len(f.held))
				for key, delta := range f.held {
					adds = append(adds, counterproto.Add{Key: key, Delta: delta})
				}
				f.queued = append(f.queued, queuedReport{source: failoverSource, reportID: uuid.NewString(), adds: adds})
				f.held = map[counterproto.Key]float64{}
			}
			if len(f.queued) == 0 {
				f.down = false
				f.reconnecting = false
				f.mu.Unlock()
				return nil
			}
			report, isReport = f.queued[0], true
		}
		f.mu.Unlock()

		var err error
		if isReport {
			_, err = r.Sync(ctx, report.source, report.reportID, report.adds, nil)
		} else {
			err = r.Delete(ctx, del.namespace, del.idPrefix)
		}
		if err != nil {
			return err
		}
		f.mu.Lock()
		if isReport {
			f.queued = f.queued[1:]
		} else {
			f.deletes = f.deletes[1:]
		}
		f.mu.Unlock()
	}
}

// sweepLocked forgets old report markers and idle totals, at most once a minute.
func (f *Failover) sweepLocked(now time.Time) {
	if now.Sub(f.lastSweep) < time.Minute {
		return
	}
	f.lastSweep = now
	for marker, at := range f.applied {
		if now.Sub(at) > appliedReportTTL {
			delete(f.applied, marker)
		}
	}
	for key, c := range f.last {
		if now.Sub(c.touched) > f.retention {
			delete(f.last, key)
		}
	}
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
