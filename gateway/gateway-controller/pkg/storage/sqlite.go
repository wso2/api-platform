/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/mattn/go-sqlite3"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
)

//go:embed gateway-controller-db.sql
var schemaSQL string

// SQLiteStorage implements the Storage interface using SQLite
type SQLiteStorage struct {
	db     *sql.DB
	logger *slog.Logger
}

// newSQLiteStorage creates a new SQLite storage instance. Database operation outcomes are
// recorded in window.
func newSQLiteStorage(dbPath string, window *observe.Window, logger *slog.Logger) (*SQLiteStorage, error) {
	// Build connection string with SQLite pragmas for optimal performance
	dsn := fmt.Sprintf("file:%s?_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL&_cache_size=2000&_foreign_keys=ON", dbPath)

	db := sql.OpenDB(observe.Wrap(observe.DSNConnector(&sqlite3.SQLiteDriver{}, dsn), window))

	// CRITICAL: Prevents "database is locked" errors with concurrent access
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	storage := &SQLiteStorage{
		db:     db,
		logger: logger,
	}

	// Initialize schema if needed
	if err := storage.initSchema(); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			return nil, fmt.Errorf("failed to initialize schema: %w", errors.Join(err, closeErr))
		}
		return nil, fmt.Errorf("failed to initialize schema: %w", err)
	}

	logger.Info("SQLite storage initialized",
		slog.String("database_path", dbPath),
		slog.String("journal_mode", "WAL"))

	return storage, nil
}

const currentSchemaVersion = 7

// previousSchemaVersion is the oldest schema version this binary migrates in
// place, through each later version. Any older stored version is refused.
const previousSchemaVersion = 5

// conditionsSchemaVersion is the version before subscription_plans.conditions.
const conditionsSchemaVersion = 6

// initSchema creates the database schema if it doesn't exist, migrates a
// previous-version schema in place, and creates anything a current-version
// schema lacks. Every statement in gateway-controller-db.sql is CREATE ... IF
// NOT EXISTS, so running it against an existing database only adds what is
// missing.
func (s *SQLiteStorage) initSchema() error {
	var version int
	err := s.db.QueryRow("PRAGMA user_version").Scan(&version)
	if err != nil {
		return fmt.Errorf("failed to query schema version: %w", err)
	}

	switch version {
	case 0:
		s.logger.Info("Initializing database schema", slog.Int("version", currentSchemaVersion))
		if _, err := s.db.Exec(schemaSQL); err != nil {
			return fmt.Errorf("failed to create schema: %w", err)
		}
		s.logger.Info("Database schema initialized successfully")
	case previousSchemaVersion, conditionsSchemaVersion:
		s.logger.Info("Migrating database schema",
			slog.Int("from_version", version), slog.Int("to_version", currentSchemaVersion))
		if version == previousSchemaVersion {
			if err := s.migrateSchemaV5ToV6(); err != nil {
				return fmt.Errorf("failed to migrate schema from version %d to %d: %w", version, conditionsSchemaVersion, err)
			}
		}
		if err := s.migrateSchemaV6ToV7(); err != nil {
			return fmt.Errorf("failed to migrate schema from version %d to %d: %w", conditionsSchemaVersion, currentSchemaVersion, err)
		}
		s.logger.Info("Database schema migrated successfully")
	case currentSchemaVersion:
		if err := s.createMissingSchemaObjects(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported schema version %d, expected %d; delete the database to recreate", version, currentSchemaVersion)
	}

	s.logger.Info("Database schema up to date", slog.Int("version", currentSchemaVersion))
	return nil
}

// migrateSchemaV5ToV6 adds the certificates usage, role, match_json,
// private_key_ciphertext and key_algorithm columns to a version 5 database,
// then runs the schema to create the tables and indexes version 6 added, such
// as graphql_apis, and sets user_version to 6. usage and role are defaulted;
// the rest are nullable. No existing column changes. graphql_apis must exist
// before the controller starts: GetAllConfigs reads every builtin resource
// table, so loading configurations fails without it.
func (s *SQLiteStorage) migrateSchemaV5ToV6() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin migration transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.Exec(`ALTER TABLE certificates ADD COLUMN usage TEXT NOT NULL DEFAULT 'upstream'`); err != nil {
		return fmt.Errorf("failed to add certificates.usage column: %w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE certificates ADD COLUMN role TEXT NOT NULL DEFAULT 'client'`); err != nil {
		return fmt.Errorf("failed to add certificates.role column: %w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE certificates ADD COLUMN match_json TEXT`); err != nil {
		return fmt.Errorf("failed to add certificates.match_json column: %w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE certificates ADD COLUMN private_key_ciphertext TEXT`); err != nil {
		return fmt.Errorf("failed to add certificates.private_key_ciphertext column: %w", err)
	}
	if _, err := tx.Exec(`ALTER TABLE certificates ADD COLUMN key_algorithm TEXT`); err != nil {
		return fmt.Errorf("failed to add certificates.key_algorithm column: %w", err)
	}
	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("failed to create the tables and indexes added in version %d: %w", conditionsSchemaVersion, err)
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", conditionsSchemaVersion)); err != nil {
		return fmt.Errorf("failed to set schema version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit migration: %w", err)
	}
	return nil
}

// migrateSchemaV6ToV7 adds the nullable subscription_plans.conditions column,
// runs the schema to create anything else missing, and sets user_version to 7.
func (s *SQLiteStorage) migrateSchemaV6ToV7() error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin migration transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// The schema first: it creates any missing table, subscription_plans included (with the column).
	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("failed to create the tables and indexes added in version %d: %w", currentSchemaVersion, err)
	}
	// An existing subscription_plans gets the column; it may already have it.
	var hasConditions int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('subscription_plans') WHERE name = 'conditions'`).Scan(&hasConditions); err != nil {
		return fmt.Errorf("failed to read the subscription_plans columns: %w", err)
	}
	if hasConditions == 0 {
		if _, err := tx.Exec(`ALTER TABLE subscription_plans ADD COLUMN conditions TEXT`); err != nil {
			return fmt.Errorf("failed to add subscription_plans.conditions column: %w", err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", currentSchemaVersion)); err != nil {
		return fmt.Errorf("failed to set schema version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit migration: %w", err)
	}
	return nil
}

// createMissingSchemaObjects runs the schema against a current-version
// database, creating any table or index it lacks, and logs what it created.
// Earlier controllers migrated version 5 databases to version 6 without
// graphql_apis, which left them unable to load configurations at startup.
func (s *SQLiteStorage) createMissingSchemaObjects() error {
	before, err := s.schemaObjectNames()
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(schemaSQL); err != nil {
		return fmt.Errorf("failed to create missing schema objects: %w", err)
	}
	after, err := s.schemaObjectNames()
	if err != nil {
		return err
	}
	if created := slices.DeleteFunc(after, func(name string) bool { return slices.Contains(before, name) }); len(created) > 0 {
		s.logger.Warn("Created tables and indexes missing from the database",
			slog.Any("created", created), slog.Int("version", currentSchemaVersion))
	}
	return nil
}

// schemaObjectNames returns the names of the database's tables and indexes.
func (s *SQLiteStorage) schemaObjectNames() ([]string, error) {
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type IN ('table', 'index') AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return nil, fmt.Errorf("failed to list schema objects: %w", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("failed to list schema objects: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list schema objects: %w", err)
	}
	return names, nil
}

func isSQLiteUniqueConstraintError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed:")
}
