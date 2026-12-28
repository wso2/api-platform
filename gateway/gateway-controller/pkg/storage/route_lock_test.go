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
	"errors"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func openRouteLockTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "lock.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxIdleConns(1)
	return db
}

// A release that fails must not hand its session back to the pool, because a session-level
// lock survives the pool's reset; one that succeeds keeps the connection for reuse.
func TestReleaseRouteLockConn_DiscardsSessionOnlyWhenReleaseFails(t *testing.T) {
	cases := []struct {
		name     string
		release  func(context.Context) error
		wantIdle int
	}{
		{name: "released", release: func(context.Context) error { return nil }, wantIdle: 1},
		{name: "release failed", release: func(context.Context) error { return errors.New("unlock failed") }, wantIdle: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := openRouteLockTestDB(t)
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatalf("conn: %v", err)
			}
			releaseRouteLockConn(conn, tc.release)
			if got := db.Stats().Idle; got != tc.wantIdle {
				t.Fatalf("idle connections = %d, want %d", got, tc.wantIdle)
			}
		})
	}
}

// The release runs under its own deadline, so a lock connection that stops answering
// cannot hold the caller past routeUnlockTimeout.
func TestReleaseRouteLockConn_BoundsTheRelease(t *testing.T) {
	db := openRouteLockTestDB(t)
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	var deadline time.Time
	releaseRouteLockConn(conn, func(ctx context.Context) error {
		var ok bool
		deadline, ok = ctx.Deadline()
		if !ok {
			t.Fatal("release context has no deadline")
		}
		return nil
	})
	if remaining := time.Until(deadline); remaining > routeUnlockTimeout {
		t.Fatalf("release deadline %s away, want at most %s", remaining, routeUnlockTimeout)
	}
}
