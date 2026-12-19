/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"hash/fnv"
	"time"
)

// RouteLocker serialises the route-ownership check of a deployment with the write that
// follows it, so two deployments cannot both pass the check and then both claim the same
// route. A storage backend that supports it holds the lock across every replica sharing the
// database; LockRoutes blocks until the lock is held, or fails after a timeout.
type RouteLocker interface {
	LockRoutes(ctx context.Context) (unlock func(), err error)
}

// routeLockTimeout bounds how long a deployment waits for another one's check and write.
const routeLockTimeout = 30 * time.Second

// routeUnlockTimeout bounds the release of a database route lock. The acquisition deadline
// has passed by then, and a release that hangs would hold the lock connection forever.
const routeUnlockTimeout = 5 * time.Second

// localRouteLock is the lock for a backend with no cross-process lock (SQLite, which one
// controller process owns), and for storage that does not implement RouteLocker. It holds
// one token while locked, so a wait for it can give up like the database locks do.
var localRouteLock = make(chan struct{}, 1)

// acquireLocalRouteLock waits for localRouteLock until ctx ends or routeLockTimeout elapses.
// The release it returns must run exactly once.
func acquireLocalRouteLock(ctx context.Context) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, routeLockTimeout)
	defer cancel()
	select {
	case localRouteLock <- struct{}{}:
		return func() { <-localRouteLock }, nil
	case <-ctx.Done():
		return nil, fmt.Errorf("failed to acquire the route lock: %w", ctx.Err())
	}
}

// LockRoutes acquires the route lock of db: db's own when it implements RouteLocker,
// otherwise a process-wide one. Callers hold it from the route check to the write.
func LockRoutes(ctx context.Context, db Storage) (func(), error) {
	if locker, ok := db.(RouteLocker); ok {
		return locker.LockRoutes(ctx)
	}
	return acquireLocalRouteLock(ctx)
}

// routeLockName names the lock for one gateway, so gateways that share a database do not
// wait on each other.
func (s *sqlStore) routeLockName() string {
	return "api-platform/gateway-routes/" + s.gatewayId
}

// LockRoutes implements RouteLocker. PostgreSQL and SQL Server take a session-level lock on a
// connection held for the duration, so every replica on the database waits for it, and a
// replica that dies releases it with its session. The connection comes from lockDB, a pool
// of its own, so the queries the lock protects still get one from db. SQLite is owned by
// one process, where a process-wide lock is enough.
func (s *sqlStore) LockRoutes(ctx context.Context) (func(), error) {
	switch s.backendName {
	case "postgres", "sqlserver":
	default:
		return acquireLocalRouteLock(ctx)
	}

	ctx, cancel := context.WithTimeout(ctx, routeLockTimeout)
	defer cancel()
	pool := s.lockDB
	if pool == nil {
		pool = s.db
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get a connection for the route lock: %w", err)
	}

	name := s.routeLockName()
	var release func(context.Context) error
	switch s.backendName {
	case "postgres":
		key := routeLockKey(name)
		if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("failed to acquire the route lock: %w", err)
		}
		release = func(ctx context.Context) error {
			var released bool
			if err := conn.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1)", key).Scan(&released); err != nil {
				return err
			}
			if !released {
				return fmt.Errorf("pg_advisory_unlock reported the lock was not held")
			}
			return nil
		}
	case "sqlserver":
		var status int
		err := conn.QueryRowContext(ctx,
			"DECLARE @r int; EXEC @r = sp_getapplock @Resource = @p1, @LockMode = 'Exclusive', @LockOwner = 'Session', @LockTimeout = @p2; SELECT @r",
			name, int(routeLockTimeout/time.Millisecond)).Scan(&status)
		if err != nil || status < 0 {
			_ = conn.Close()
			if err == nil {
				err = fmt.Errorf("sp_getapplock returned %d", status)
			}
			return nil, fmt.Errorf("failed to acquire the route lock: %w", err)
		}
		release = func(ctx context.Context) error {
			var status int
			if err := conn.QueryRowContext(ctx,
				"DECLARE @r int; EXEC @r = sp_releaseapplock @Resource = @p1, @LockOwner = 'Session'; SELECT @r",
				name).Scan(&status); err != nil {
				return err
			}
			if status < 0 {
				return fmt.Errorf("sp_releaseapplock returned %d", status)
			}
			return nil
		}
	}
	return func() { releaseRouteLockConn(conn, release) }, nil
}

// releaseRouteLockConn releases a database route lock within routeUnlockTimeout, then gives
// the connection back. A session-level lock outlives the pool's session reset, so when the
// release cannot be confirmed the physical connection is discarded rather than pooled: the
// server then drops the session and the lock with it.
func releaseRouteLockConn(conn *sql.Conn, release func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), routeUnlockTimeout)
	defer cancel()
	if err := release(ctx); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	_ = conn.Close()
}

// routeLockKey maps a lock name onto the 64-bit key pg_advisory_lock takes.
func routeLockKey(name string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(name))
	return int64(h.Sum64())
}
