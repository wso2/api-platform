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
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

const (
	pgUniqueViolationCode = "23505"
)

// PostgresConnectionConfig holds PostgreSQL-specific connection settings.
type PostgresConnectionConfig struct {
	DSN             string
	Host            string
	Port            int
	Database        string
	User            string
	Password        string
	SSLMode         string
	ConnectTimeout  time.Duration
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
	ApplicationName string
}

// PostgresStorage implements the Storage interface using PostgreSQL.
type PostgresStorage struct {
	db *sql.DB
	// lockDB is a one-connection pool for the route lock (route_lock.go), so the lock never
	// holds a connection the work it protects needs from db.
	lockDB *sql.DB
	logger *slog.Logger
}

// newPostgresStorage creates a new PostgreSQL storage instance and confirms the database
// answers. Database operation outcomes are recorded in window.
func newPostgresStorage(cfg PostgresConnectionConfig, window *observe.Window, logger *slog.Logger) (*PostgresStorage, error) {
	cfg = withDefaultPostgresConfig(cfg)
	storage, connConfig, err := openPostgresStorage(cfg, window, logger)
	if err != nil {
		return nil, err
	}
	db := storage.db

	pingTimeout := cfg.ConnectTimeout
	if pingTimeout <= 0 {
		pingTimeout = 5 * time.Second
	}
	pingCtx, cancel := context.WithTimeout(context.Background(), pingTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		_ = storage.lockDB.Close()
		return nil, fmt.Errorf("failed to ping postgres database: %w", err)
	}

	logPostgresStorage(logger, cfg, connConfig)

	return storage, nil
}

// logPostgresStorage logs the storage settings. The connection target is taken from the
// parsed connection config, so it is right for a supplied DSN too; the DSN itself is
// never logged, as it can carry the password in several forms.
func logPostgresStorage(logger *slog.Logger, cfg PostgresConnectionConfig, connConfig *pgx.ConnConfig) {
	attrs := []any{
		slog.String("host", connConfig.Host),
		slog.Int("port", int(connConfig.Port)),
		slog.String("database", connConfig.Database),
		slog.String("user", connConfig.User),
	}
	if strings.TrimSpace(cfg.DSN) == "" {
		attrs = append(attrs, slog.String("sslmode", cfg.SSLMode))
	}
	attrs = append(attrs,
		slog.Int("max_open_conns", cfg.MaxOpenConns),
		slog.Int("max_idle_conns", cfg.MaxIdleConns),
		slog.Duration("conn_max_lifetime", cfg.ConnMaxLifetime),
		slog.Duration("conn_max_idle_time", cfg.ConnMaxIdleTime))
	logger.Info("PostgreSQL storage initialized", attrs...)
}

// openPostgresStorage opens the PostgreSQL connection pool without connecting, so only
// configuration errors fail here. It also returns the parsed connection config, for
// logging. Database operation outcomes are recorded in window.
func openPostgresStorage(cfg PostgresConnectionConfig, window *observe.Window, logger *slog.Logger) (*PostgresStorage, *pgx.ConnConfig, error) {
	cfg = withDefaultPostgresConfig(cfg)
	dsn, err := buildPostgresDSN(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to build postgres dsn: %w", err)
	}

	// Parse the DSN here so an invalid one fails at once; the pgx driver would otherwise
	// defer parsing to the first connection, and startup would keep retrying it.
	connConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse postgres dsn: %w", err)
	}
	db := sql.OpenDB(observe.Wrap(stdlib.GetConnector(*connConfig), window))

	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	db.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)

	lockDB := sql.OpenDB(stdlib.GetConnector(*connConfig))
	lockDB.SetMaxOpenConns(1)

	storage := &PostgresStorage{
		db:     db,
		lockDB: lockDB,
		logger: logger,
	}
	return storage, connConfig, nil
}

func withDefaultPostgresConfig(cfg PostgresConnectionConfig) PostgresConnectionConfig {
	if cfg.Port == 0 {
		cfg.Port = 5432
	}
	if cfg.SSLMode == "" {
		cfg.SSLMode = "require"
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 5 * time.Second
	}
	if cfg.MaxOpenConns == 0 {
		cfg.MaxOpenConns = 25
	}
	if cfg.MaxIdleConns == 0 {
		cfg.MaxIdleConns = 5
	}
	if cfg.ConnMaxLifetime == 0 {
		cfg.ConnMaxLifetime = 30 * time.Minute
	}
	if cfg.ConnMaxIdleTime == 0 {
		cfg.ConnMaxIdleTime = 5 * time.Minute
	}
	if cfg.ApplicationName == "" {
		cfg.ApplicationName = "gateway-controller"
	}
	return cfg
}

func buildPostgresDSN(cfg PostgresConnectionConfig) (string, error) {
	if strings.TrimSpace(cfg.DSN) != "" {
		return cfg.DSN, nil
	}
	if cfg.Host == "" || cfg.Database == "" || cfg.User == "" {
		return "", fmt.Errorf("host, database and user are required when dsn is not provided")
	}
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.User, cfg.Password),
		Host:   fmt.Sprintf("%s:%d", cfg.Host, cfg.Port),
		Path:   cfg.Database,
	}
	q := u.Query()
	q.Set("sslmode", cfg.SSLMode)
	timeoutSec := int(cfg.ConnectTimeout.Seconds())
	if timeoutSec <= 0 {
		timeoutSec = 5
	}
	q.Set("connect_timeout", strconv.Itoa(timeoutSec))
	if cfg.ApplicationName != "" {
		q.Set("application_name", cfg.ApplicationName)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *PostgresStorage) rebind(query string) string {
	return sqlx.Rebind(sqlx.DOLLAR, query)
}

func (s *PostgresStorage) exec(query string, args ...interface{}) (sql.Result, error) {
	return s.db.Exec(s.rebind(query), args...)
}

func (s *PostgresStorage) queryRow(query string, args ...interface{}) *sql.Row {
	return s.db.QueryRow(s.rebind(query), args...)
}

func isPostgresUniqueConstraintError(err error) bool {
	pgErr := extractPgError(err)
	return pgErr != nil && pgErr.Code == pgUniqueViolationCode
}

func extractPgError(err error) *pgconn.PgError {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr
	}
	return nil
}
