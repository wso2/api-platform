/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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

// Package dbcheck is the health check of the gateway controller's storage database. It
// decides from the outcomes of the controller's own database operations, recorded in an
// observe.Window, and pings the database itself only when that traffic is too thin to
// decide from.
package dbcheck

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

// ErrUnreachable is the reason reported when the database answers a ping with an error.
// Health answers are served without authentication, so the driver error itself, which
// can name hosts, users or DSN fragments, is kept only as the wrapped cause.
var ErrUnreachable = health.Reason("database unreachable")

// Pool is the part of a database pool the check needs; *sql.DB satisfies it.
type Pool interface {
	PingContext(ctx context.Context) error
	Stats() sql.DBStats
}

// ErrPoolExhausted is the warning reported when the connection pool has stayed saturated
// for longer than the configured limit. It is a warning, not a failure: a full pool on a
// healthy database is load, and taking busy controllers out of service would only push
// that load onto the others.
var ErrPoolExhausted = health.Warning("database connection pool exhausted")

// Check is the health check of a gateway controller's storage database. It decides
// from the outcomes of the controller's own database operations, recorded in window by
// every pool, so it adds no database calls while traffic flows:
//
//  1. With at least min_attempts operations in the window, the database is down when
//     the share of connection failures reaches failure_ratio.
//  2. With fewer operations than that, the check pings the database once per
//     idle_period, bounded by check_timeout, and the ping decides. It pings even while
//     the controller uses the database, since traffic too thin for rule 1 cannot show
//     an outage or a recovery, and a decision left standing would never expire.
//  3. Between those pings the last decided state stands; with none yet, the check pings.
//
// A database that is up carries a pool-exhaustion warning, without being reported down,
// once the main pool has stayed saturated, with callers waiting for a connection, for
// pool_wait_limit.
type Check struct {
	pool     Pool
	window   *observe.Window
	settings config.HealthDatabaseConfig
	now      func() time.Time
	// timeoutReason is reported when the deciding failure was a timeout.
	timeoutReason health.Reason
	// pinging is set while an own ping is in flight. A driver that ignores its context
	// could otherwise leave one ping per evaluation stuck on the database, so probes
	// against a hung database would pile up pooled connections; while an earlier ping is
	// still running, the check reports a timeout without starting another.
	pinging atomic.Bool

	mu sync.Mutex
	// decided is the outcome of the last decision; hasDecided is false until one is made.
	decided    error
	hasDecided bool
	// generation counts Forget calls. A ping records the generation it began in and
	// decides only while no Forget has come after it, so a ping still in flight when
	// Forget runs cannot restore the decision Forget dropped.
	generation uint64
	// lastPing is when the check last started a ping of its own.
	lastPing time.Time
	// lastPingErr is the error of the check's latest own ping, nil when it succeeded.
	// The health answer never carries it; the startup wait logs it.
	lastPingErr error
	// saturatedSince is when the pool became saturated; zero while it is not.
	saturatedSince time.Time
	// waitCount is the pool's WaitCount at the previous evaluation, the baseline for
	// telling whether callers have waited since; hasWaitCount is false until it is set.
	waitCount    int64
	hasWaitCount bool
}

// New returns the database health check for pool, deciding from the operation outcomes
// recorded in window with settings. now supplies the current time. A nil window means no
// traffic is ever seen, so the check decides from its own pings alone.
func New(pool Pool, window *observe.Window, settings config.HealthDatabaseConfig, now func() time.Time) *Check {
	return &Check{
		pool:          pool,
		window:        window,
		settings:      settings,
		now:           now,
		timeoutReason: health.Reason(fmt.Sprintf("timed out after %s", settings.CheckTimeout)),
	}
}

// Forget drops the last decided state, so the next evaluation pings the database
// instead of repeating it.
func (c *Check) Forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.decided, c.hasDecided = nil, false
	c.generation++
}

// Check is the health.CheckFunc: nil when the database is up, ErrPoolExhausted (a
// warning, so the check stays up) when the pool has stayed saturated, and otherwise a
// health.Reason, with any driver error kept only as the wrapped cause.
func (c *Check) Check(ctx context.Context) error {
	err := c.decide(ctx)
	if c.poolExhausted() && err == nil {
		return ErrPoolExhausted
	}
	return err
}

// decide applies the traffic rules and returns nil when the database is up.
func (c *Check) decide(ctx context.Context) error {
	now := c.now()
	snap := c.window.Snapshot(now)
	s := c.settings

	c.mu.Lock()
	if snap.Attempts >= s.MinAttempts {
		var err error
		if float64(snap.Failures)/float64(snap.Attempts) >= s.FailureRatio {
			err = c.failureReason(snap.LastFailure)
		}
		c.decided, c.hasDecided = err, true
		c.mu.Unlock()
		return err
	}
	lastPing := snap.LastPing
	if c.lastPing.After(lastPing) {
		lastPing = c.lastPing
	}
	if recent(lastPing, now, s.IdlePeriod) && c.hasDecided {
		err := c.decided
		c.mu.Unlock()
		return err
	}
	c.lastPing = now
	gen := c.generation
	c.mu.Unlock()

	err := c.ping(ctx)
	c.mu.Lock()
	if gen == c.generation {
		c.decided, c.hasDecided = err, true
	}
	c.lastPingErr = err
	c.mu.Unlock()
	return err
}

// LastPingError returns the error of the check's latest own ping, nil when it
// succeeded or none has run. It carries the raw driver error, so it is for logs (after
// health.RedactSecrets) and never for a health answer.
func (c *Check) LastPingError() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastPingErr
}

// failureReason returns the reason for a database found down from its traffic.
func (c *Check) failureReason(kind observe.FailureKind) error {
	if kind == observe.Timeout {
		return c.timeoutReason
	}
	return ErrUnreachable
}

// recent reports whether t lies within d before now.
func recent(t, now time.Time, d time.Duration) bool {
	return !t.IsZero() && now.Sub(t) < d
}

// ping runs one ping of the check's own, marked so it is not taken for application
// activity. A ping cut short by the check deadline is reported as a timeout; any other
// ping error as the database being unreachable, with the driver error kept only as the
// wrapped cause.
func (c *Check) ping(ctx context.Context) error {
	if !c.pinging.CompareAndSwap(false, true) {
		return context.DeadlineExceeded
	}
	// Buffered, so the ping goroutine never blocks once the check has given up.
	done := make(chan error, 1)
	go func() {
		err := c.pool.PingContext(observe.WithHealthPing(ctx))
		// Cleared before the result is handed over, so the next evaluation after this
		// one can ping again.
		c.pinging.Store(false)
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// poolExhausted reports whether the pool has stayed saturated for at least
// pool_wait_limit. The pool is saturated when at least pool_saturation of its maximum
// connections are in use and callers have waited for a connection since the previous
// evaluation; a busy pool that still serves every caller at once is not. Pools limited
// to one connection, or not limited at all, are never considered saturated.
func (c *Check) poolExhausted() bool {
	stats := c.pool.Stats()
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	waited := c.hasWaitCount && stats.WaitCount > c.waitCount
	c.waitCount, c.hasWaitCount = stats.WaitCount, true
	limit := stats.MaxOpenConnections
	if limit <= 1 || stats.InUse < saturationThreshold(c.settings.PoolSaturation, limit) || !waited {
		c.saturatedSince = time.Time{}
		return false
	}
	if c.saturatedSince.IsZero() {
		c.saturatedSince = now
	}
	return now.Sub(c.saturatedSince) >= c.settings.PoolWaitLimit
}

// saturationThreshold is the number of connections in use, out of maxOpen, at which the
// pool counts as saturated: ratio of maxOpen, rounded up. A tiny tolerance keeps float
// error such as 0.7 × 10 = 7.000000000000001 from rounding up a whole connection.
func saturationThreshold(ratio float64, maxOpen int) int {
	return int(math.Ceil(ratio*float64(maxOpen) - 1e-9))
}
