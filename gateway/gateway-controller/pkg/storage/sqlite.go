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

const currentSchemaVersion = 8

// previousSchemaVersion is the schema version immediately before
// currentSchemaVersion.
const previousSchemaVersion = 7

// conditionsSchemaVersion is the version before subscription_plans.conditions.
const conditionsSchemaVersion = 7

// oldestMigratableSchemaVersion is the oldest schema version this binary migrates
// in place, one step at a time through schemaMigrations. Any older stored version
// is refused rather than skipped.
const oldestMigratableSchemaVersion = 5

// initSchema creates the database schema if it doesn't exist, migrates an
// older schema in place one version at a time, and creates anything a
// current-version schema lacks. Every statement in gateway-controller-db.sql is CREATE ... IF
// NOT EXISTS, so running it against an existing database only adds what is
// missing.
func (s *SQLiteStorage) initSchema() error {
	var version int
	err := s.db.QueryRow("PRAGMA user_version").Scan(&version)
	if err != nil {
		return fmt.Errorf("failed to query schema version: %w", err)
	}

	switch {
	case version == 0:
		s.logger.Info("Initializing database schema", slog.Int("version", currentSchemaVersion))
		if _, err := s.db.Exec(schemaSQL); err != nil {
			return fmt.Errorf("failed to create schema: %w", err)
		}
		s.logger.Info("Database schema initialized successfully")
	case version >= oldestMigratableSchemaVersion && version < currentSchemaVersion:
		// One committed step per version, so a migration that fails part way leaves
		// the database at the last version it fully reached rather than at a version
		// it only half resembles.
		for from := version; from < currentSchemaVersion; from++ {
			s.logger.Info("Migrating database schema",
				slog.Int("from_version", from), slog.Int("to_version", from+1))
			if err := s.migrateSchemaStep(from); err != nil {
				return fmt.Errorf("failed to migrate schema from version %d to %d: %w", from, from+1, err)
			}
		}
		// A database an earlier controller migrated may lack what that migration
		// left out (graphql_apis, on a version 6 database), and the steps above add
		// only what each version introduced. The repair the current version gets
		// runs here too.
		if err := s.createMissingSchemaObjects(); err != nil {
			return err
		}
		s.logger.Info("Database schema migrated successfully")
	case version == currentSchemaVersion:
		if err := s.createMissingSchemaObjects(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported schema version %d, expected %d; delete the database to recreate", version, currentSchemaVersion)
	}

	s.logger.Info("Database schema up to date", slog.Int("version", currentSchemaVersion))
	return nil
}

// migrateSchemaStep migrates the database from version `from` to `from+1` in one
// transaction, stamping user_version as part of it.
func (s *SQLiteStorage) migrateSchemaStep(from int) error {
	var migrate func(*sql.Tx) error
	switch from {
	case 5:
		migrate = migrateSchemaV5ToV6
	case 6:
		migrate = migrateSchemaV6ToV7
	case 7:
		migrate = migrateSchemaV7ToV8
	default:
		return fmt.Errorf("no migration from schema version %d", from)
	}

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin migration transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if err := migrate(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", from+1)); err != nil {
		return fmt.Errorf("failed to set schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit migration: %w", err)
	}
	return nil
}

// migrateSchemaV6ToV7 adds the models, model_endpoints, budgets and backends tables. All are
// new tables, so nothing that exists changes; the statements are the same guarded
// CREATEs the schema file runs on a fresh database.
func migrateSchemaV6ToV7(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS models (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
)`); err != nil {
		return fmt.Errorf("failed to create models table: %w", err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS model_endpoints (
    uuid TEXT NOT NULL,
    gateway_id TEXT NOT NULL,
    configuration TEXT NOT NULL,
    PRIMARY KEY (gateway_id, uuid),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
)`); err != nil {
		return fmt.Errorf("failed to create model_endpoints table: %w", err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS budgets (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    origin VARCHAR(20) NOT NULL,
    configuration BLOB NOT NULL,
    cp_updated_at DATETIME,
    data_version VARCHAR(20) NOT NULL DEFAULT '1.0',
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE (gateway_id, handle)
)`); err != nil {
		return fmt.Errorf("failed to create budgets table: %w", err)
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS backends (
    uuid VARCHAR(40) NOT NULL,
    gateway_id VARCHAR(64) NOT NULL,
    handle VARCHAR(255) NOT NULL,
    configuration BLOB NOT NULL,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (gateway_id, uuid),
    UNIQUE(gateway_id, handle),
    FOREIGN KEY(gateway_id, uuid) REFERENCES artifacts(gateway_id, uuid) ON DELETE CASCADE
)`); err != nil {
		return fmt.Errorf("failed to create backends table: %w", err)
	}
	return nil
}

// migrateSchemaV7ToV8 adds the nullable subscription_plans.conditions column.
// A plan stored before it reads with no conditions recorded. The table may
// already have the column: the schema an earlier step ran creates a missing
// subscription_plans with it, so the column is checked before it is added.
func migrateSchemaV7ToV8(tx *sql.Tx) error {
	if _, err := tx.Exec(schemaSQL); err != nil {
		return fmt.Errorf("failed to create the tables and indexes added in version %d: %w", currentSchemaVersion, err)
	}
	var hasConditions int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('subscription_plans') WHERE name = 'conditions'`).Scan(&hasConditions); err != nil {
		return fmt.Errorf("failed to read the subscription_plans columns: %w", err)
	}
	if hasConditions == 0 {
		if _, err := tx.Exec(`ALTER TABLE subscription_plans ADD COLUMN conditions BLOB`); err != nil {
			return fmt.Errorf("failed to add subscription_plans.conditions column: %w", err)
		}
	}
	return nil
}

// migrateSchemaV5ToV6 adds the certificates usage, role, match_json,
// private_key_ciphertext and key_algorithm columns to a version 5 database,
// then runs the schema to create the tables and indexes version 6 added, such
// as graphql_apis. usage and role are defaulted; the rest are nullable. No
// existing column changes. graphql_apis must exist before the controller
// starts: GetAllConfigs reads every builtin resource table, so loading
// configurations fails without it.
//
// The schema is the current one, so this also creates what later versions add;
// every statement in it is guarded, so the later steps find their objects in
// place and change nothing. migrateSchemaStep stamps user_version afterwards,
// over the schema's own PRAGMA.
func migrateSchemaV5ToV6(tx *sql.Tx) error {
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
		return fmt.Errorf("failed to create the tables and indexes added in version 6: %w", err)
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
