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

package database

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/database/observe"

	"github.com/jackc/pgx/v5/pgconn"
	mssql "github.com/microsoft/go-mssqldb"
)

// TestIsValueTooLongError covers each driver's refusal of a value longer than its
// column, wrapped as the repositories wrap it, and errors that are not one.
func TestIsValueTooLongError(t *testing.T) {
	db := &DB{}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"postgres value too long", &pgconn.PgError{Code: "22001"}, true},
		{"postgres value too long, wrapped", fmt.Errorf("insert: %w", &pgconn.PgError{Code: "22001"}), true},
		{"postgres duplicate key", &pgconn.PgError{Code: "23505"}, false},
		{"sql server truncation", mssql.Error{Number: 8152}, true},
		{"sql server truncation naming the column", mssql.Error{Number: 2628}, true},
		{"sql server duplicate key", mssql.Error{Number: 2627}, false},
		{"other error", errors.New("connection refused"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := db.IsValueTooLongError(tt.err); got != tt.want {
				t.Errorf("IsValueTooLongError(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// TestSplitSQLStatements_SemicolonInLineComment ensures a semicolon inside a
// "--" line comment is not treated as a statement terminator. This guards the
// Postgres/SQL Server schema loader against comment text leaking out as SQL.
func TestSplitSQLStatements_SemicolonInLineComment(t *testing.T) {
	sql := `
-- limit_type values (REQUEST_COUNT, BANDWIDTH, ...); the quota window is
-- (time_amount x time_unit); limit_count_unit (KB/MB/GB) is only set for BANDWIDTH.
CREATE TABLE foo (id INT);
CREATE TABLE bar (id INT);
`
	stmts := splitSQLStatements(sql)
	if len(stmts) != 2 {
		t.Fatalf("want 2 statements, got %d: %#v", len(stmts), stmts)
	}
	for _, s := range stmts {
		if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(s)), "CREATE TABLE") {
			t.Fatalf("comment leaked into SQL, got statement: %q", s)
		}
	}
}

// TestSplitSQLStatements_SemicolonInInlineComment covers a trailing "--" comment
// on the same line as real SQL.
func TestSplitSQLStatements_SemicolonInInlineComment(t *testing.T) {
	sql := `CREATE TABLE foo (
    a INT, -- inline note with a ; semicolon
    b INT
);`
	stmts := splitSQLStatements(sql)
	if len(stmts) != 1 {
		t.Fatalf("want 1 statement, got %d: %#v", len(stmts), stmts)
	}
}

// TestSplitSQLStatements_SemicolonInStringLiteral ensures string-literal
// semicolons are still preserved (existing behaviour must not regress).
func TestSplitSQLStatements_SemicolonInStringLiteral(t *testing.T) {
	sql := `INSERT INTO t (v) VALUES ('a;b');
INSERT INTO t (v) VALUES ('c');`
	stmts := splitSQLStatements(sql)
	if len(stmts) != 2 {
		t.Fatalf("want 2 statements, got %d: %#v", len(stmts), stmts)
	}
	if !strings.Contains(stmts[0], "'a;b'") {
		t.Fatalf("string-literal semicolon was split: %q", stmts[0])
	}
}

// TestNewConnection_SQLiteForeignKeysSurviveConnectionRecycling verifies FK
// enforcement survives connection recycling; SetMaxIdleConns(0) forces a
// fresh connection to simulate a ConnMaxLifetime recycle deterministically.
func TestNewConnection_SQLiteForeignKeysSurviveConnectionRecycling(t *testing.T) {
	dir := t.TempDir()
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	db, err := NewConnection(&config.Database{
		Driver:          DriverSQLite,
		Path:            filepath.Join(dir, "test.db"),
		MaxOpenConns:    1,
		MaxIdleConns:    1,
		ConnMaxLifetime: 300,
	}, slogger)
	if err != nil {
		t.Fatalf("NewConnection() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	// Force every subsequent query onto a freshly-opened connection.
	db.DB.SetMaxIdleConns(0)

	var enabled int
	if err := db.QueryRow("PRAGMA foreign_keys").Scan(&enabled); err != nil {
		t.Fatalf("PRAGMA foreign_keys query: %v", err)
	}
	if enabled != 1 {
		t.Fatalf("foreign_keys = %d on a freshly-opened connection, want 1", enabled)
	}

	schemaPath := filepath.Join("schema.sqlite.sql")
	if err := db.InitSchema(schemaPath, slogger); err != nil {
		t.Fatalf("InitSchema() error = %v", err)
	}

	const orgUUID, artifactUUID, policyUUID = "org-fk-recycle", "artifact-fk-recycle", "policy-fk-recycle"
	if _, err := db.Exec(`INSERT INTO organizations (uuid, handle, display_name, region, idp_organization_ref_uuid, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'idp-ref', datetime('now'), datetime('now'))`, orgUUID, "fk-recycle-org", "FK Recycle Org", "default"); err != nil {
		t.Fatalf("insert organization: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO artifacts (uuid, type, organization_uuid) VALUES (?, ?, ?)`,
		artifactUUID, "LlmProvider", orgUUID); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO gateway_custom_policies (uuid, organization_uuid, name, version, policy_definition, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, datetime('now'), datetime('now'))`,
		policyUUID, orgUUID, "fk-recycle-policy", "v1.0.0", []byte("{}")); err != nil {
		t.Fatalf("insert custom policy: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO gateway_custom_policy_usages (policy_uuid, artifact_uuid) VALUES (?, ?)`,
		policyUUID, artifactUUID); err != nil {
		t.Fatalf("insert usage: %v", err)
	}

	if _, err := db.Exec(`DELETE FROM artifacts WHERE uuid = ?`, artifactUUID); err != nil {
		t.Fatalf("delete artifact: %v", err)
	}

	var usageCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM gateway_custom_policy_usages WHERE artifact_uuid = ?`, artifactUUID).Scan(&usageCount); err != nil {
		t.Fatalf("count usages: %v", err)
	}
	if usageCount != 0 {
		t.Fatalf("usage rows after artifact delete = %d, want 0 (ON DELETE CASCADE did not fire)", usageCount)
	}
}

// TestSplitSQLStatements_RealSchemas parses the dialect schema files that go
// through the splitter (Postgres and SQL Server) and asserts every produced
// statement begins with a real SQL keyword — i.e. no comment fragment leaked.
func TestSplitSQLStatements_RealSchemas(t *testing.T) {
	validPrefixes := []string{"CREATE", "IF", "ALTER", "INSERT", "DROP", "UPDATE", "DELETE", "SELECT", "WITH", "BEGIN", "SET", "GO"}
	for _, f := range []string{"schema.postgres.sql", "schema.sqlserver.sql", "schema.sql", "schema.sqlite.sql"} {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		for _, stmt := range splitSQLStatements(string(data)) {
			up := strings.ToUpper(strings.TrimSpace(stmt))
			ok := false
			for _, p := range validPrefixes {
				if strings.HasPrefix(up, p) {
					ok = true
					break
				}
			}
			if !ok {
				preview := stmt
				if len(preview) > 120 {
					preview = preview[:120]
				}
				t.Fatalf("%s: statement does not start with a SQL keyword (comment leak?):\n%q", f, preview)
			}
		}
	}
}

// An SQLite database created by a release before subscription_plans.description gets the column
// when this release starts on it; starting again leaves it as it is.
func TestInitSchema_SQLiteAddsMissingColumns(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := NewConnection(&config.Database{Driver: DriverSQLite, Path: filepath.Join(t.TempDir(), "test.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slogger)
	if err != nil {
		t.Fatalf("NewConnection() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.InitSchema("schema.sqlite.sql", slogger); err != nil {
		t.Fatalf("InitSchema() error = %v", err)
	}
	if _, err := db.Exec(`ALTER TABLE subscription_plans DROP COLUMN description`); err != nil {
		t.Fatalf("drop the column, as an earlier release had the table: %v", err)
	}
	if has, err := db.HasColumn("subscription_plans", "description"); err != nil || has {
		t.Fatalf("HasColumn after the drop = %v, %v; want false, nil", has, err)
	}

	for i := 0; i < 2; i++ {
		if err := db.InitSchema("schema.sqlite.sql", slogger); err != nil {
			t.Fatalf("InitSchema() run %d error = %v", i+1, err)
		}
		if has, err := db.HasColumn("subscription_plans", "description"); err != nil || !has {
			t.Fatalf("run %d: subscription_plans has no description column", i+1)
		}
	}
	conditions, err1 := db.HasTable("subscription_plan_conditions")
	legacy, err2 := db.HasTable("subscription_plan_limits")
	if err1 != nil || err2 != nil || !conditions || !legacy {
		t.Fatal("this release creates subscription_plan_conditions, and keeps subscription_plan_limits for the previous release")
	}
}

// A check that can't run returns an error, so callers don't read it as a missing table or column.
func TestHasTableAndColumn_FailedCheckIsAnError(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := NewConnection(&config.Database{Driver: DriverSQLite, Path: filepath.Join(t.TempDir(), "test.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slogger)
	if err != nil {
		t.Fatalf("NewConnection() error = %v", err)
	}
	if err := db.InitSchema("schema.sqlite.sql", slogger); err != nil {
		t.Fatalf("InitSchema() error = %v", err)
	}
	if has, err := db.HasTable("no_such_table"); err != nil || has {
		t.Fatalf("missing table: %v, %v; want false, nil", has, err)
	}
	db.Close()
	if _, err := db.HasTable("subscription_plan_conditions"); err == nil {
		t.Fatal("HasTable on a closed database returned no error")
	}
	if _, err := db.HasColumn("subscription_plans", "description"); err == nil {
		t.Fatal("HasColumn on a closed database returned no error")
	}
}

// A column that can't be added, or columns that can't be read, fail the start with the table named.
func TestAddMissingSQLiteColumns_Failures(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := NewConnection(&config.Database{Driver: DriverSQLite, Path: filepath.Join(t.TempDir(), "test.db"), MaxOpenConns: 1, MaxIdleConns: 1}, slogger)
	if err != nil {
		t.Fatalf("NewConnection() error = %v", err)
	}
	if err := db.addMissingSQLiteColumns(); err == nil || !strings.Contains(err.Error(), "failed to add column subscription_plans.description") {
		t.Fatalf("no subscription_plans table: err = %v", err)
	}
	db.Close()
	if err := db.addMissingSQLiteColumns(); err == nil || !strings.Contains(err.Error(), "failed to read the columns of subscription_plans") {
		t.Fatalf("closed database: err = %v", err)
	}
}

// closedPort returns a local TCP port with nothing listening on it, so a dial to it
// is refused at once.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	return port
}

func TestOpen_DoesNotConnect(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	port := closedPort(t)

	for _, driver := range []string{DriverPostgres, DriverSQLServer} {
		t.Run(driver, func(t *testing.T) {
			window := observe.NewWindow(time.Minute, nil)
			db, err := Open(&config.Database{
				Driver:       driver,
				Host:         "127.0.0.1",
				Port:         port,
				Name:         "platform",
				User:         "user",
				Password:     "secret",
				SSLMode:      "disable",
				MaxOpenConns: 2,
				MaxIdleConns: 1,
			}, window, slogger)
			if err != nil {
				t.Fatalf("Open() against an unreachable database error = %v, want nil", err)
			}
			t.Cleanup(func() { db.Close() })
			if got := window.Snapshot(time.Now()); got.Attempts != 0 {
				t.Fatalf("Open() made %d database attempts, want none", got.Attempts)
			}

			if err := db.PingContext(context.Background()); err == nil {
				t.Fatal("PingContext() succeeded, want an error from the unreachable database")
			}
			if got := window.Snapshot(time.Now()); got.Failures == 0 || got.Failures != got.Attempts {
				t.Fatalf("window after a failed connect = %+v, want only failures", got)
			}
			if err := db.VerifyConnection(context.Background()); err != nil {
				t.Fatalf("VerifyConnection() = %v, want nil for a non-SQLite driver", err)
			}
		})
	}
}

func TestOpen_UnsupportedDriver(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := Open(&config.Database{Driver: "oracle"}, nil, slogger); err == nil {
		t.Fatal("Open() with an unsupported driver succeeded, want an error")
	}
}

func TestNewConnection_UnreachableDatabase(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	_, err := NewConnection(&config.Database{
		Driver:  DriverPostgres,
		Host:    "127.0.0.1",
		Port:    closedPort(t),
		Name:    "platform",
		User:    "user",
		SSLMode: "disable",
	}, slogger)
	if err == nil || !strings.Contains(err.Error(), "failed to ping database") {
		t.Fatalf("NewConnection() error = %v, want a ping failure", err)
	}
}

func TestVerifyConnection_SQLite(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := Open(&config.Database{
		Driver: DriverSQLite,
		Path:   filepath.Join(t.TempDir(), "verify.db"),
	}, nil, slogger)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if err := db.VerifyConnection(context.Background()); err != nil {
		t.Fatalf("VerifyConnection() = %v, want foreign keys enforced", err)
	}
}

func TestNewConnection_UnsupportedDriver(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))

	if _, err := NewConnection(&config.Database{Driver: "oracle"}, slogger); err == nil {
		t.Fatal("NewConnection() with an unsupported driver succeeded, want an error")
	}
}

func TestVerifyConnection_SQLiteUnavailable(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := Open(&config.Database{
		Driver: DriverSQLite,
		Path:   filepath.Join(t.TempDir(), "closed.db"),
	}, nil, slogger)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	db.Close()

	if err := db.VerifyConnection(context.Background()); err == nil ||
		!strings.Contains(err.Error(), "failed to verify foreign key enforcement") {
		t.Fatalf("VerifyConnection() on a closed pool = %v, want a verification error", err)
	}
}

// Foreign keys stay enforced on every connection of an observed SQLite pool, and its
// operations are recorded.
func TestOpen_ObservedSQLiteKeepsForeignKeysAcrossConnections(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	window := observe.NewWindow(time.Minute, nil)
	db, err := Open(&config.Database{Driver: DriverSQLite, Path: filepath.Join(t.TempDir(), "observed.db")},
		window, slogger)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if db.Window() != window {
		t.Fatal("Window() does not return the window the pool was opened with")
	}
	db.DB.SetMaxIdleConns(0)

	for i := 0; i < 2; i++ {
		if err := db.VerifyConnection(context.Background()); err != nil {
			t.Fatalf("VerifyConnection() on connection %d = %v", i, err)
		}
	}
	if got := window.Snapshot(time.Now()); got.Attempts < 4 || got.Failures != 0 {
		t.Fatalf("window = %+v, want the connects and queries recorded without failures", got)
	}
	if got := window.Snapshot(time.Now()); got.LastActivity.IsZero() {
		t.Fatal("application queries were not recorded as activity")
	}
}

// A SQLite database that cannot be opened, here a directory, is a recorded connection
// failure.
func TestOpen_ObservedSQLiteUnopenableFileIsCounted(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	window := observe.NewWindow(time.Minute, nil)
	db, err := Open(&config.Database{Driver: DriverSQLite, Path: t.TempDir()}, window, slogger)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { db.Close() })

	if err := db.PingContext(context.Background()); err == nil {
		t.Fatal("PingContext() on an unopenable file succeeded")
	}
	if got := window.Snapshot(time.Now()); got.Failures == 0 {
		t.Fatalf("window = %+v, want the failed open counted", got)
	}
}

func TestOpen_InvalidSQLServerDSN(t *testing.T) {
	slogger := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, err := Open(&config.Database{Driver: DriverSQLServer, Host: "127.0.0.1", Port: 1433, Name: "platform",
		User: "user", Password: "secret", SSLMode: "verify-full", SSLRootCert: filepath.Join(t.TempDir(), "missing.pem")},
		nil, slogger)
	if err == nil || !strings.Contains(err.Error(), "failed to open sqlserver database") {
		t.Fatalf("Open() with an invalid DSN = %v, want an open error", err)
	}
}

// A DB built without Open, or a nil DB, has no window.
func TestWindow_NilWithoutObservation(t *testing.T) {
	var nilDB *DB
	if nilDB.Window() != nil {
		t.Fatal("Window() on a nil DB is not nil")
	}
	if (&DB{}).Window() != nil {
		t.Fatal("Window() on a DB opened without a window is not nil")
	}
}
