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
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

// hashSubscriptionToken computes a SHA-256 hash of the token for secure storage.
// The same token always produces the same hash for deterministic lookups.
func hashSubscriptionToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

type sqlStore struct {
	db *sql.DB

	// lockDB, when set, is the pool the route lock takes its connection from (route_lock.go):
	// a separate one, so holding the lock never starves the work it protects of a connection
	// from db, as it would with max_open_conns = 1.
	lockDB *sql.DB

	logger *slog.Logger

	gatewayId string

	rebindQuery func(string) string

	isUniqueViolation func(error) bool

	backendName string

	// ctx is the store lifecycle context passed to every DB call. It is
	// cancelled by Close(), so in-flight queries are interrupted on shutdown
	// rather than blocking db.Close(). Request-scoped cancellation would
	// require threading a context through the Storage interface methods.
	ctx    context.Context
	cancel context.CancelFunc
}

func newSQLStore(db *sql.DB, logger *slog.Logger, backendName string, gatewayId string) *sqlStore {
	ctx, cancel := context.WithCancel(context.Background())
	return &sqlStore{
		db:          db,
		logger:      logger,
		gatewayId:   gatewayId,
		backendName: backendName,
		ctx:         ctx,
		cancel:      cancel,
		// Defaults are identity/false; backends can override.
		rebindQuery:       func(query string) string { return query },
		isUniqueViolation: func(error) bool { return false },
	}
}

func (s *sqlStore) bind(query string) string {
	if s.rebindQuery == nil {
		return query
	}
	return s.rebindQuery(query)
}

func (s *sqlStore) exec(query string, args ...interface{}) (sql.Result, error) {
	return s.db.ExecContext(s.ctx, s.bind(query), args...)
}

func (s *sqlStore) queryRow(query string, args ...interface{}) *sql.Row {
	return s.db.QueryRowContext(s.ctx, s.bind(query), args...)
}

func (s *sqlStore) query(query string, args ...interface{}) (*sql.Rows, error) {
	return s.db.QueryContext(s.ctx, s.bind(query), args...)
}

func (s *sqlStore) prepare(query string) (*sql.Stmt, error) {
	return s.db.PrepareContext(s.ctx, s.bind(query))
}

// ExecQ / QueryRowQ let *sqlStore satisfy rowExecer so the same helpers
// (e.g. upsert) work both standalone and inside a transaction (*sqlStoreTx).
func (s *sqlStore) ExecQ(query string, args ...interface{}) (sql.Result, error) {
	return s.exec(query, args...)
}

func (s *sqlStore) QueryRowQ(query string, args ...interface{}) *sql.Row {
	return s.queryRow(query, args...)
}

// rowExecer is implemented by both *sqlStore and *sqlStoreTx, letting query
// helpers run either standalone or within a transaction.
type rowExecer interface {
	ExecQ(query string, args ...interface{}) (sql.Result, error)
	QueryRowQ(query string, args ...interface{}) *sql.Row
}

// upsertSpec describes a portable INSERT-or-UPDATE. All SQL it generates is
// plain ANSI (INSERT / UPDATE / SELECT with `?` placeholders), so it runs
// unchanged on SQLite, PostgreSQL and SQL Server — no ON CONFLICT / MERGE /
// RETURNING. Where the previous ON CONFLICT clauses referenced excluded.<col>
// (the incoming row), callers pass that value as a bound parameter instead;
// references to the existing row stay as bare column names.
type upsertSpec struct {
	table        string        // target table
	columns      []string      // INSERT column list
	insertValues []interface{} // values for the INSERT (len == len(columns))
	keyColumns   []string      // unique/conflict key columns (UPDATE & SELECT WHERE)
	keyValues    []interface{} // values for keyColumns
	setClauses   []string      // UPDATE assignments, e.g. "display_name = ?"
	setValues    []interface{} // values for the `?` in setClauses (in order)
	guard        string        // optional extra UPDATE predicate, e.g. "(deployed_at IS NULL OR deployed_at < ?)"
	guardValues  []interface{} // values for the `?` in guard
}

// upsert performs a portable insert-or-update. It first runs a guarded UPDATE;
// if no row matches it checks existence and INSERTs only when absent. This
// preserves the previous ON CONFLICT ... WHERE <guard> semantics:
// didWrite is false only when the row already exists and the guard rejected the
// update (e.g. a newer row is already stored).
func (s *sqlStore) upsert(e rowExecer, spec upsertSpec) (didWrite bool, err error) {
	whereSQL := equalityPredicate(spec.keyColumns)

	update := fmt.Sprintf("UPDATE %s SET %s WHERE %s",
		spec.table, strings.Join(spec.setClauses, ", "), whereSQL)
	updateArgs := make([]interface{}, 0, len(spec.setValues)+len(spec.keyValues)+len(spec.guardValues))
	updateArgs = append(updateArgs, spec.setValues...)
	updateArgs = append(updateArgs, spec.keyValues...)
	if spec.guard != "" {
		update += " AND " + spec.guard
		updateArgs = append(updateArgs, spec.guardValues...)
	}

	res, err := e.ExecQ(update, updateArgs...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}

	// No row updated: either the row is absent, or it exists but the guard
	// rejected the update. Only INSERT when it is genuinely absent.
	exists, err := s.rowExists(e, spec.table, whereSQL, spec.keyValues)
	if err != nil {
		return false, err
	}
	if exists {
		return false, nil // guard rejected; keep the existing row
	}

	insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		spec.table, strings.Join(spec.columns, ", "), repeatPlaceholders(len(spec.columns)))
	if _, ierr := e.ExecQ(insert, spec.insertValues...); ierr != nil {
		if !s.isUniqueViolation(ierr) {
			return false, ierr
		}
		// Lost a race with a concurrent insert, or a different unique
		// constraint collided. Retry the guarded UPDATE against the key.
		res2, uerr := e.ExecQ(update, updateArgs...)
		if uerr != nil {
			return false, uerr
		}
		if n2, _ := res2.RowsAffected(); n2 > 0 {
			return true, nil
		}
		// Key row now exists but the guard rejected it → keep existing.
		// Otherwise the violation came from another unique constraint → surface it.
		if again, _ := s.rowExists(e, spec.table, whereSQL, spec.keyValues); again {
			return false, nil
		}
		return false, ierr
	}
	return true, nil
}

// rowExists reports whether a row matching whereSQL (built from key columns)
// exists, using portable SELECT 1.
func (s *sqlStore) rowExists(e rowExecer, table, whereSQL string, keyValues []interface{}) (bool, error) {
	var one int
	err := e.QueryRowQ(fmt.Sprintf("SELECT 1 FROM %s WHERE %s", table, whereSQL), keyValues...).Scan(&one)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// equalityPredicate joins columns into "c1 = ? AND c2 = ?".
func equalityPredicate(columns []string) string {
	parts := make([]string, len(columns))
	for i, c := range columns {
		parts[i] = c + " = ?"
	}
	return strings.Join(parts, " AND ")
}

// repeatPlaceholders returns "?, ?, ..." with n placeholders.
func repeatPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

func (s *sqlStore) begin() (*sqlStoreTx, error) {
	tx, err := s.db.BeginTx(s.ctx, nil)
	if err != nil {
		return nil, err
	}
	return &sqlStoreTx{tx: tx, store: s}, nil
}

type sqlStoreTx struct {
	tx    *sql.Tx
	store *sqlStore
}

func (t *sqlStoreTx) ExecQ(query string, args ...interface{}) (sql.Result, error) {
	return t.tx.ExecContext(t.store.ctx, t.store.bind(query), args...)
}

func (t *sqlStoreTx) QueryRowQ(query string, args ...interface{}) *sql.Row {
	return t.tx.QueryRowContext(t.store.ctx, t.store.bind(query), args...)
}

func (t *sqlStoreTx) QueryQ(query string, args ...interface{}) (*sql.Rows, error) {
	return t.tx.QueryContext(t.store.ctx, t.store.bind(query), args...)
}

func (t *sqlStoreTx) Commit() error {
	return t.tx.Commit()
}

func (t *sqlStoreTx) Rollback() error {
	return t.tx.Rollback()
}

func (s *sqlStore) rollbackTx(tx *sqlStoreTx, reason string) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		s.logger.Warn("Failed to rollback transaction",
			slog.String("reason", reason),
			slog.Any("error", err))
	}
}

// kindToResourceTable maps a kind string to its per-type table name.
func kindToResourceTable(kind string) (string, error) {
	switch kind {
	case "RestApi":
		return "rest_apis", nil
	case "LlmProvider":
		return "llm_providers", nil
	case "LlmProviderTemplate":
		return "llm_provider_templates", nil
	case "LlmProxy":
		return "llm_proxies", nil
	case "Mcp":
		return "mcp_proxies", nil
	case "Agent":
		return agentsResourceTable, nil
	case "GraphQLApi":
		return "graphql_apis", nil
	case "Model":
		return modelsResourceTable, nil
	case "ModelEndpoint":
		return modelEndpointsResourceTable, nil
	case "SoapApi":
		return "soap_apis", nil
	default:
		if table, ok := extraResourceTables[kind]; ok {
			return table, nil
		}
		return "", fmt.Errorf("unknown kind: %s", kind)
	}
}

// modelsResourceTable holds Model artifacts.
const modelsResourceTable = "models"

// modelEndpointsResourceTable holds ModelEndpoint artifacts.
const modelEndpointsResourceTable = "model_endpoints"

// extraResourceTables holds kind->table entries for kinds not known to core
// (e.g. "WebSubApi"/"WebBrokerApi") — registered by an event-gateway-controller
// binary via RegisterKindResourceTable. This mirrors kindUnmarshalers below:
// core's own schema scripts never define these tables (see
// event-gateway/gateway-controller/pkg/dbschema), only the module that
// registers a kind here knows which table backs it.
var extraResourceTables = map[string]string{}

// builtinResourceTables lists the per-kind tables core defines natively.
// GetAllConfigs unions these with every table in extraResourceTables so
// cross-kind listing also covers kinds registered by an external module.
var builtinResourceTables = []string{"rest_apis", "llm_providers", "llm_proxies", "mcp_proxies", agentsResourceTable, "graphql_apis", "soap_apis",
	modelsResourceTable, modelEndpointsResourceTable}

// agentsResourceTable holds Agent artifacts. Like llm_proxies, it carries
// columns beyond (uuid, gateway_id, configuration) — here the signed Agent Card
// documents the gateway produces at deploy time — but unlike llm_proxies'
// provider_uuid, which is only ever written, those columns are also read back,
// so the read paths have to recognise the table too. It is named once here
// rather than spelled out at each of them.
const agentsResourceTable = "agents"

// RegisterKindResourceTable registers the resource table name for an artifact
// kind not known to core. Intended to be called from an init() (or equivalent
// startup wiring) in a binary that links in support for that kind, before any
// Storage method for that kind is used.
func RegisterKindResourceTable(kind, table string) {
	extraResourceTables[kind] = table
}

// kindUnmarshalers holds JSON-unmarshaling functions for artifact kinds not
// known to core — registered by an event-gateway-controller binary (e.g. for
// "WebSubApi"/"WebBrokerApi") via RegisterKindUnmarshaler. This mirrors the
// self-registering init() idiom already used by pkg/templateengine/funcs.
var kindUnmarshalers = map[string]func(cfg *models.StoredConfig, jsonData string) error{}

// RegisterKindUnmarshaler registers a JSON-unmarshaling function for an
// artifact kind not known to core. Intended to be called from an init() in a
// binary that links in support for that kind (e.g. event-gateway-controller).
func RegisterKindUnmarshaler(kind string, fn func(cfg *models.StoredConfig, jsonData string) error) {
	kindUnmarshalers[kind] = fn
}

// unmarshalSourceConfig unmarshals JSON into the correct typed struct for the given kind.
// RestApi rows can populate Configuration directly because the stored
// payload is already the deployable shape. LLM provider/proxy rows only restore
// SourceConfiguration; their derived RestAPI form is rebuilt later by the
// deployment/event-listener layer once templates and policies are available.
func unmarshalSourceConfig(cfg *models.StoredConfig, jsonData string) error {
	switch cfg.Kind {
	case "RestApi":
		var config api.RestAPI
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "LlmProviderTemplate":
		var config api.LLMProviderTemplate
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "LlmProvider":
		var config api.LLMProviderConfiguration
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "LlmProxy":
		var config api.LLMProxyConfiguration
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "Mcp":
		var config api.MCPProxyConfiguration
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
	case "Agent":
		// Agent follows the RestApi lane, not the MCP one: the stored payload is
		// already the deployable shape, so Configuration is populated here and
		// there is no hydrate step to rebuild a derived form later. Anything
		// reading Configuration after a restart therefore finds it non-nil.
		var config api.AgentConfiguration
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "Model":
		// The stored payload is the authored Model. A Model compiles into its
		// endpoints' configs rather than one of its own, so there is no derived form
		// to rebuild and Configuration is the source.
		var config api.ModelConfiguration
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "ModelEndpoint":
		// The stored payload is the authored endpoint. It compiles from itself and
		// the Models naming it, so Configuration is the source, as for a Model.
		var config api.ModelEndpointConfiguration
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal source configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "GraphQLApi":
		// GraphQLApi rows can populate Configuration directly, same as RestApi: the
		// stored payload is already the deployable shape (see graphql.go's Transform,
		// which type-asserts cfg.Configuration.(api.GraphQLAPI) directly).
		var config api.GraphQLAPI
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	case "SoapApi":
		// Like GraphQLApi, the stored SoapApi payload is already the deployable shape.
		var config api.SoapAPI
		if err := json.Unmarshal([]byte(jsonData), &config); err != nil {
			return fmt.Errorf("failed to unmarshal configuration: %w", err)
		}
		cfg.SourceConfiguration = config
		cfg.Configuration = config
	default:
		if fn, ok := kindUnmarshalers[cfg.Kind]; ok {
			return fn(cfg, jsonData)
		}
		return fmt.Errorf("unknown kind: %s", cfg.Kind)
	}
	return nil
}

// ensureDataVersion derives and sets cfg.DataVersion when it has not already
// been populated, so every artifact write path records a data_version without
// each caller having to compute it. See models.ComputeDataVersion.
func ensureDataVersion(cfg *models.StoredConfig) {
	if cfg.DataVersion == "" {
		cfg.DataVersion = models.ComputeDataVersion(cfg.Kind, cfg.GetApiVersion())
	}
}

func (s *sqlStore) SaveConfig(cfg *models.StoredConfig) error {
	if cfg.Handle == "" {
		return fmt.Errorf("handle (metadata.name) is required and cannot be empty")
	}
	ensureDataVersion(cfg)

	query := `
		INSERT INTO artifacts (
			uuid, gateway_id, display_name, version, data_version, kind, handle,
			desired_state, deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`

	tx, err := s.begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	stmt, err := tx.tx.PrepareContext(s.ctx, s.bind(query))
	if err != nil {
		return fmt.Errorf("failed to prepare statement: %w", err)
	}
	defer stmt.Close()

	now := time.Now()
	var deploymentID interface{}
	if cfg.DeploymentID != "" {
		deploymentID = cfg.DeploymentID
	}
	var deployedAt interface{}
	if cfg.DeployedAt != nil && !cfg.DeployedAt.IsZero() {
		deployedAt = *cfg.DeployedAt
	}
	var cpSyncStatus interface{}
	if cfg.CPSyncStatus != "" {
		cpSyncStatus = cfg.CPSyncStatus
	}
	var cpSyncInfo interface{}
	if cfg.CPSyncInfo != "" {
		cpSyncInfo = cfg.CPSyncInfo
	}
	var cpArtifactID interface{}
	if cfg.CPArtifactID != "" {
		cpArtifactID = cfg.CPArtifactID
	}
	_, err = stmt.ExecContext(
		s.ctx,
		cfg.UUID,
		s.gatewayId,
		cfg.DisplayName,
		cfg.Version,
		cfg.DataVersion,
		cfg.Kind,
		cfg.Handle,
		cfg.DesiredState,
		deploymentID,
		cfg.Origin,
		now,
		now,
		deployedAt,
		cpSyncStatus,
		cpSyncInfo,
		cpArtifactID,
	)

	if err != nil {
		// Check for unique constraint violation
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: configuration with displayName '%s' and version '%s' already exists", ErrConflict, cfg.DisplayName, cfg.Version)
		}
		return fmt.Errorf("failed to insert configuration: %w", err)
	}

	_, err = s.addResourceConfigTx(tx, cfg)
	if err != nil {
		return fmt.Errorf("failed to add resource configuration: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit configuration transaction: %w", err)
	}
	committed = true

	s.logger.Info("Configuration saved",
		slog.String("uuid", cfg.UUID),
		slog.String("kind", cfg.Kind),
		slog.String("handle", cfg.Handle))

	return nil
}

// UpdateConfig updates an existing deployment configuration
func (s *sqlStore) UpdateConfig(cfg *models.StoredConfig) error {
	startTime := time.Now()
	table := "artifacts"

	// Check if configuration exists
	_, err := s.GetConfig(cfg.UUID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
			metrics.StorageErrorsTotal.WithLabelValues("update", "not_found").Inc()
			return fmt.Errorf("cannot update non-existent configuration: %w", err)
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "database_error").Inc()
		return err
	}

	if cfg.Handle == "" {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "validation_error").Inc()
		return fmt.Errorf("handle (metadata.name) is required and cannot be empty")
	}
	ensureDataVersion(cfg)

	query := `
		UPDATE artifacts
		SET display_name = ?, version = ?, data_version = ?, kind = ?, handle = ?,
			desired_state = ?, deployment_id = ?, origin = ?, updated_at = ?, deployed_at = ?,
			cp_sync_status = ?, cp_sync_info = ?, cp_artifact_id = ?
		WHERE uuid = ? AND gateway_id = ?
	`

	tx, err := s.begin()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "tx_begin_error").Inc()
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	stmt, err := tx.tx.PrepareContext(s.ctx, s.bind(query))
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "prepare_error").Inc()
		return fmt.Errorf("failed to prepare statement: %w", err)
	}
	defer stmt.Close()

	var updateDeploymentID interface{}
	if cfg.DeploymentID != "" {
		updateDeploymentID = cfg.DeploymentID
	}
	var updateDeployedAt interface{}
	if cfg.DeployedAt != nil && !cfg.DeployedAt.IsZero() {
		updateDeployedAt = *cfg.DeployedAt
	}
	var updateCPSyncStatus interface{}
	if cfg.CPSyncStatus != "" {
		updateCPSyncStatus = cfg.CPSyncStatus
	}
	var updateCPSyncInfo interface{}
	if cfg.CPSyncInfo != "" {
		updateCPSyncInfo = cfg.CPSyncInfo
	}
	var updateCPArtifactID interface{}
	if cfg.CPArtifactID != "" {
		updateCPArtifactID = cfg.CPArtifactID
	}
	result, err := stmt.ExecContext(
		s.ctx,
		cfg.DisplayName,
		cfg.Version,
		cfg.DataVersion,
		cfg.Kind,
		cfg.Handle,
		cfg.DesiredState,
		updateDeploymentID,
		cfg.Origin,
		time.Now(),
		updateDeployedAt,
		updateCPSyncStatus,
		updateCPSyncInfo,
		updateCPArtifactID,
		cfg.UUID,
		s.gatewayId,
	)

	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "exec_error").Inc()
		return fmt.Errorf("failed to update configuration: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "rows_affected_error").Inc()
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rows == 0 {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "not_found").Inc()
		return fmt.Errorf("%w: uuid=%s", ErrNotFound, cfg.UUID)
	}

	_, err = s.updateResourceConfigTx(tx, cfg)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "resource_config_error").Inc()
		return fmt.Errorf("failed to update resource configuration: %w", err)
	}

	if err := tx.Commit(); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "commit_error").Inc()
		return fmt.Errorf("failed to commit configuration transaction: %w", err)
	}
	committed = true

	// Record successful metrics
	metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("update", table).Observe(time.Since(startTime).Seconds())

	s.logger.Info("Configuration updated",
		slog.String("uuid", cfg.UUID),
		slog.String("displayName", cfg.DisplayName),
		slog.String("version", cfg.Version))

	return nil
}

// UpsertConfig performs a timestamp-guarded insert-or-update.
// The artifact row is only written if no existing row has a newer deployed_at.
// Returns (true, nil) when the DB was actually modified, (false, nil) when a
// newer version already exists (stale event), or (false, error) on failure.
func (s *sqlStore) UpsertConfig(cfg *models.StoredConfig) (bool, error) {
	startTime := time.Now()
	table := "artifacts"

	if cfg.Handle == "" {
		return false, fmt.Errorf("handle (metadata.name) is required and cannot be empty")
	}
	ensureDataVersion(cfg)

	tx, err := s.begin()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("upsert", table, "error").Inc()
		return false, fmt.Errorf("failed to begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	now := time.Now()
	var deploymentID interface{}
	if cfg.DeploymentID != "" {
		deploymentID = cfg.DeploymentID
	}

	var upsertCPSyncStatus interface{}
	if cfg.CPSyncStatus != "" {
		upsertCPSyncStatus = cfg.CPSyncStatus
	}
	var upsertCPSyncInfo interface{}
	if cfg.CPSyncInfo != "" {
		upsertCPSyncInfo = cfg.CPSyncInfo
	}
	var upsertCPArtifactID interface{}
	if cfg.CPArtifactID != "" {
		upsertCPArtifactID = cfg.CPArtifactID
	}

	// Portable insert-or-update guarded by deployed_at: only overwrite when the
	// incoming deployed_at is strictly newer (or the stored value is NULL).
	// cp_artifact_id and created_at are written on INSERT only — preserved on update
	// cp_sync_status is reset on update; cp_sync_info is kept when the incoming config carries
	// none, so the APIM id, revision and a previous version still to be undeployed survive an edit
	didWrite, err := s.upsert(tx, upsertSpec{
		table: "artifacts",
		columns: []string{
			"uuid", "gateway_id", "display_name", "version", "data_version", "kind", "handle",
			"desired_state", "deployment_id", "origin", "created_at", "updated_at", "deployed_at",
			"cp_sync_status", "cp_sync_info", "cp_artifact_id",
		},
		insertValues: []interface{}{
			cfg.UUID, s.gatewayId, cfg.DisplayName, cfg.Version, cfg.DataVersion, cfg.Kind, cfg.Handle,
			cfg.DesiredState, deploymentID, cfg.Origin, now, now, cfg.DeployedAt,
			upsertCPSyncStatus, upsertCPSyncInfo, upsertCPArtifactID,
		},
		keyColumns: []string{"gateway_id", "uuid"},
		keyValues:  []interface{}{s.gatewayId, cfg.UUID},
		setClauses: []string{
			"display_name = ?", "version = ?", "data_version = ?", "kind = ?", "handle = ?",
			"desired_state = ?", "deployment_id = ?", "origin = ?",
			"updated_at = ?", "deployed_at = ?",
			"cp_sync_status = ?", "cp_sync_info = COALESCE(?, cp_sync_info)",
		},
		setValues: []interface{}{
			cfg.DisplayName, cfg.Version, cfg.DataVersion, cfg.Kind, cfg.Handle,
			cfg.DesiredState, deploymentID, cfg.Origin, now, cfg.DeployedAt,
			upsertCPSyncStatus, upsertCPSyncInfo,
		},
		guard:       "(deployed_at IS NULL OR deployed_at < ?)",
		guardValues: []interface{}{cfg.DeployedAt},
	})
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("upsert", table, "error").Inc()
		return false, fmt.Errorf("failed to upsert artifact: %w", err)
	}

	if !didWrite {
		// Stale event — existing row has a newer deployed_at. No-op.
		_ = tx.Rollback()
		committed = true // prevent double-rollback in defer
		metrics.DatabaseOperationsTotal.WithLabelValues("upsert", table, "skipped").Inc()
		s.logger.Info("Upsert skipped (stale event)",
			slog.String("uuid", cfg.UUID),
			slog.String("deployment_id", cfg.DeploymentID))
		return false, nil
	}

	// Upsert the per-resource-type table (configuration JSON).
	if err := s.upsertResourceConfigTx(tx, cfg); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("upsert", table, "error").Inc()
		return false, fmt.Errorf("failed to upsert resource configuration: %w", err)
	}

	if err := tx.Commit(); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("upsert", table, "error").Inc()
		return false, fmt.Errorf("failed to commit upsert transaction: %w", err)
	}
	committed = true

	metrics.DatabaseOperationsTotal.WithLabelValues("upsert", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("upsert", table).Observe(time.Since(startTime).Seconds())

	s.logger.Info("Configuration upserted",
		slog.String("uuid", cfg.UUID),
		slog.String("kind", cfg.Kind),
		slog.String("handle", cfg.Handle),
		slog.String("deployment_id", cfg.DeploymentID))

	return true, nil
}

// DeleteConfig removes an artifact configuration by UUID
func (s *sqlStore) DeleteConfig(id string) error {
	startTime := time.Now()
	table := "artifacts"
	tx, err := s.begin()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "begin_error").Inc()
		return fmt.Errorf("failed to begin delete transaction: %w", err)
	}

	committed := false
	defer func() {
		if !committed {
			s.rollbackTx(tx, "delete configuration transaction not committed")
		}
	}()

	if _, err := tx.ExecQ(`DELETE FROM subscriptions WHERE gateway_id = ? AND api_id = ?`, s.gatewayId, id); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "cleanup_subscriptions_error").Inc()
		return fmt.Errorf("failed to delete subscriptions for configuration: %w", err)
	}

	if _, err := tx.ExecQ(`DELETE FROM api_keys WHERE gateway_id = ? AND artifact_uuid = ?`, s.gatewayId, id); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "cleanup_api_keys_error").Inc()
		return fmt.Errorf("failed to delete API keys for configuration: %w", err)
	}

	result, err := tx.ExecQ(`DELETE FROM artifacts WHERE uuid = ? AND gateway_id = ?`, id, s.gatewayId)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "exec_error").Inc()
		return fmt.Errorf("failed to delete configuration: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "rows_affected_error").Inc()
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rows == 0 {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "not_found").Inc()
		return fmt.Errorf("%w: id=%s", ErrNotFound, id)
	}

	if err := tx.Commit(); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "commit_error").Inc()
		return fmt.Errorf("failed to commit delete transaction: %w", err)
	}
	committed = true

	// Record successful metrics
	metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("delete", table).Observe(time.Since(startTime).Seconds())

	s.logger.Info("Configuration deleted", slog.String("uuid", id))

	return nil
}

// GetConfig retrieves an artifact configuration by UUID
func (s *sqlStore) GetConfig(id string) (*models.StoredConfig, error) {
	startTime := time.Now()
	table := "artifacts"

	// Step 1: Get artifact base record
	artifactQuery := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state, deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE uuid = ? AND gateway_id = ?
	`

	var cfg models.StoredConfig
	var deployedAt sql.NullTime
	var deploymentID sql.NullString
	var cpSyncStatus sql.NullString
	var cpSyncInfo sql.NullString
	var cpArtifactID sql.NullString

	err := s.queryRow(artifactQuery, id, s.gatewayId).Scan(
		&cfg.UUID,
		&cfg.Kind,
		&cfg.Handle,
		&cfg.DisplayName,
		&cfg.Version,
		&cfg.DataVersion,
		&cfg.DesiredState,
		&deploymentID,
		&cfg.Origin,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
		&deployedAt,
		&cpSyncStatus,
		&cpSyncInfo,
		&cpArtifactID,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
			metrics.StorageErrorsTotal.WithLabelValues("read", "not_found").Inc()
			return nil, fmt.Errorf("%w: id=%s", ErrNotFound, id)
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "query_error").Inc()
		return nil, fmt.Errorf("failed to query configuration: %w", err)
	}

	if deployedAt.Valid {
		cfg.DeployedAt = &deployedAt.Time
	}
	if deploymentID.Valid {
		cfg.DeploymentID = deploymentID.String
	}
	if cpSyncStatus.Valid {
		cfg.CPSyncStatus = models.CPSyncStatus(cpSyncStatus.String)
	}
	if cpSyncInfo.Valid {
		cfg.CPSyncInfo = cpSyncInfo.String
	}
	if cpArtifactID.Valid {
		cfg.CPArtifactID = cpArtifactID.String
	}

	// Step 2: Get configuration from the correct type table
	if err := s.loadResourceConfig(&cfg); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "unmarshal_error").Inc()
		return nil, err
	}

	// Record successful metrics
	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())

	return &cfg, nil
}

// GetConfigByKindAndHandle retrieves a deployment configuration by kind and handle (metadata.name)
func (s *sqlStore) GetConfigByKindAndHandle(kind string, handle string) (*models.StoredConfig, error) {
	artifactQuery := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state, deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE kind = ? AND handle = ? AND gateway_id = ?
	`

	var cfg models.StoredConfig
	var deployedAt sql.NullTime
	var deploymentID sql.NullString
	var cpSyncStatus sql.NullString
	var cpSyncInfo sql.NullString
	var cpArtifactID sql.NullString

	err := s.queryRow(artifactQuery, kind, handle, s.gatewayId).Scan(
		&cfg.UUID,
		&cfg.Kind,
		&cfg.Handle,
		&cfg.DisplayName,
		&cfg.Version,
		&cfg.DataVersion,
		&cfg.DesiredState,
		&deploymentID,
		&cfg.Origin,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
		&deployedAt,
		&cpSyncStatus,
		&cpSyncInfo,
		&cpArtifactID,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: handle=%s", ErrNotFound, handle)
		}
		return nil, fmt.Errorf("failed to query configuration: %w", err)
	}

	if deployedAt.Valid {
		cfg.DeployedAt = &deployedAt.Time
	}
	if deploymentID.Valid {
		cfg.DeploymentID = deploymentID.String
	}
	if cpSyncStatus.Valid {
		cfg.CPSyncStatus = models.CPSyncStatus(cpSyncStatus.String)
	}
	if cpSyncInfo.Valid {
		cfg.CPSyncInfo = cpSyncInfo.String
	}
	if cpArtifactID.Valid {
		cfg.CPArtifactID = cpArtifactID.String
	}

	if err := s.loadResourceConfig(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// GetConfigByKindNameAndVersion retrieves a deployment configuration by kind, display name, and version.
func (s *sqlStore) GetConfigByKindNameAndVersion(kind, displayName, version string) (*models.StoredConfig, error) {
	artifactQuery := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state, deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE kind = ? AND display_name = ? AND version = ? AND gateway_id = ?
	`

	var cfg models.StoredConfig
	var deployedAt sql.NullTime
	var deploymentID sql.NullString
	var cpSyncStatus sql.NullString
	var cpSyncInfo sql.NullString
	var cpArtifactID sql.NullString

	err := s.queryRow(artifactQuery, kind, displayName, version, s.gatewayId).Scan(
		&cfg.UUID,
		&cfg.Kind,
		&cfg.Handle,
		&cfg.DisplayName,
		&cfg.Version,
		&cfg.DataVersion,
		&cfg.DesiredState,
		&deploymentID,
		&cfg.Origin,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
		&deployedAt,
		&cpSyncStatus,
		&cpSyncInfo,
		&cpArtifactID,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: display_name=%s version=%s", ErrNotFound, displayName, version)
		}
		return nil, fmt.Errorf("failed to query configuration: %w", err)
	}

	if deployedAt.Valid {
		cfg.DeployedAt = &deployedAt.Time
	}
	if deploymentID.Valid {
		cfg.DeploymentID = deploymentID.String
	}
	if cpSyncStatus.Valid {
		cfg.CPSyncStatus = models.CPSyncStatus(cpSyncStatus.String)
	}
	if cpSyncInfo.Valid {
		cfg.CPSyncInfo = cpSyncInfo.String
	}
	if cpArtifactID.Valid {
		cfg.CPArtifactID = cpArtifactID.String
	}

	if err := s.loadResourceConfig(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// getAllConfigsColumns is the shared SELECT list every per-table block in
// GetAllConfigs uses, so scanConfigRows sees a consistent column order
// regardless of which table (built-in or externally-registered) a row came from.
const getAllConfigsColumns = `a.uuid, a.kind, a.handle, a.display_name, a.version, a.data_version, r.configuration, a.desired_state,
			a.deployment_id, a.origin, a.created_at, a.updated_at, a.deployed_at,
			a.cp_sync_status, a.cp_sync_info, a.cp_artifact_id`

// signedCardColumnsFor projects the two signed Agent Card columns for the
// agents table, and NULL placeholders for every other resource table.
//
// The placeholders keep every query feeding scanConfigRows the same arity, so a
// row can be scanned without knowing which table produced it. This is the path
// a controller restart reads through, and it is the reason the projection is
// not simply omitted elsewhere: an Agent loaded at startup has to arrive with
// the signature it was deployed with, because signing happens only on deploy.
func signedCardColumnsFor(table string) string {
	if table == agentsResourceTable {
		return "r.signed_public_card, r.signed_protected_card"
	}
	// Untyped NULLs. In the UNION in GetAllConfigs they resolve against the
	// agents branch, which is always present because agents is a built-in
	// resource table; in a single-table query there is nothing to resolve
	// against and nothing that needs it, since the values are only ever read
	// back into a sql.NullString.
	return "NULL, NULL"
}

// GetAllConfigs retrieves all artifact configurations.
// TODO: (renuka) Remove this method once the in memory cache is removed.
func (s *sqlStore) GetAllConfigs() ([]*models.StoredConfig, error) {
	// Union every built-in resource table with every externally-registered one
	// (see RegisterKindResourceTable) so cross-kind listing also covers kinds
	// core doesn't know about natively (e.g. WebSubApi/WebBrokerApi).
	tables := append([]string{}, builtinResourceTables...)
	for _, table := range extraResourceTables {
		tables = append(tables, table)
	}
	sort.Strings(tables)

	blocks := make([]string, len(tables))
	args := make([]interface{}, len(tables))
	for i, table := range tables {
		blocks[i] = fmt.Sprintf(`
			SELECT %s, %s
			FROM artifacts a
			JOIN %s r ON a.uuid = r.uuid AND a.gateway_id = r.gateway_id
			WHERE a.gateway_id = ?`, getAllConfigsColumns, signedCardColumnsFor(table), table)
		args[i] = s.gatewayId
	}
	query := strings.Join(blocks, "\n\n\t\tUNION ALL\n") + "\n\t\tORDER BY created_at DESC"

	rows, err := s.query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query configurations: %w", err)
	}
	defer rows.Close()

	return s.scanConfigRows(rows)
}

// GetAllConfigsByKind retrieves all artifact configurations of a specific kind
func (s *sqlStore) GetAllConfigsByKind(kind string) ([]*models.StoredConfig, error) {
	resourceTable, err := kindToResourceTable(kind)
	if err != nil {
		return nil, err
	}

	query := fmt.Sprintf(`
			SELECT %s, %s
			FROM artifacts a
			JOIN %s r ON a.uuid = r.uuid AND a.gateway_id = r.gateway_id
			WHERE a.kind = ? AND a.gateway_id = ?
			ORDER BY a.created_at DESC
		`, getAllConfigsColumns, signedCardColumnsFor(resourceTable), resourceTable)

	rows, err := s.query(query, kind, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query configurations: %w", err)
	}
	defer rows.Close()

	return s.scanConfigRows(rows)
}

// scanConfigRows scans rows from a query that returns (uuid, kind, handle, display_name, version, data_version, configuration, desired_state, deployment_id, origin, created_at, updated_at, deployed_at, enable_cp_sync, cp_sync_status, cp_sync_info)
func (s *sqlStore) scanConfigRows(rows *sql.Rows) ([]*models.StoredConfig, error) {
	var configs []*models.StoredConfig

	for rows.Next() {
		var cfg models.StoredConfig
		var configJSON sql.NullString
		var deployedAt sql.NullTime
		var deploymentID sql.NullString
		var cpSyncStatus sql.NullString
		var cpSyncInfo sql.NullString
		var cpArtifactID sql.NullString
		var signedPublicCard sql.NullString
		var signedProtectedCard sql.NullString

		err := rows.Scan(
			&cfg.UUID,
			&cfg.Kind,
			&cfg.Handle,
			&cfg.DisplayName,
			&cfg.Version,
			&cfg.DataVersion,
			&configJSON,
			&cfg.DesiredState,
			&deploymentID,
			&cfg.Origin,
			&cfg.CreatedAt,
			&cfg.UpdatedAt,
			&deployedAt,
			&cpSyncStatus,
			&cpSyncInfo,
			&cpArtifactID,
			&signedPublicCard,
			&signedProtectedCard,
		)

		if err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		if deployedAt.Valid {
			cfg.DeployedAt = &deployedAt.Time
		}
		if deploymentID.Valid {
			cfg.DeploymentID = deploymentID.String
		}
		if cpSyncStatus.Valid {
			cfg.CPSyncStatus = models.CPSyncStatus(cpSyncStatus.String)
		}
		if cpSyncInfo.Valid {
			cfg.CPSyncInfo = cpSyncInfo.String
		}
		if cpArtifactID.Valid {
			cfg.CPArtifactID = cpArtifactID.String
		}
		applySignedCards(&cfg, signedPublicCard, signedProtectedCard)

		if configJSON.Valid && configJSON.String != "" {
			if err := unmarshalSourceConfig(&cfg, configJSON.String); err != nil {
				return nil, err
			}
		}

		configs = append(configs, &cfg)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return configs, nil
}

// GetAllConfigsByOrigin retrieves artifact metadata (without full configuration) for all
// configs with the given origin. Queries only the artifacts table — no resource-table JOINs —
// so Configuration/SourceConfiguration will be nil.
func (s *sqlStore) GetAllConfigsByOrigin(origin models.Origin) ([]*models.StoredConfig, error) {
	query := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state,
			deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE origin = ? AND gateway_id = ?
		ORDER BY created_at DESC
	`

	rows, err := s.query(query, string(origin), s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query configurations by origin: %w", err)
	}
	defer rows.Close()

	return scanArtifactMetadataRows(rows)
}

// GetPendingCPSyncArtifacts returns artifacts-table metadata for all gateway-originated
// artifacts whose control-plane sync is incomplete (cp_sync_status IN ('pending','failed')).
func (s *sqlStore) GetPendingCPSyncArtifacts() ([]*models.StoredConfig, error) {
	query := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state,
			deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE gateway_id = ? AND origin = ? AND cp_sync_status IN (?, ?)
		ORDER BY created_at DESC
	`

	rows, err := s.query(query, s.gatewayId, string(models.OriginGatewayAPI),
		string(models.CPSyncStatusPending), string(models.CPSyncStatusFailed))
	if err != nil {
		return nil, fmt.Errorf("failed to query pending CP-sync artifacts: %w", err)
	}
	defer rows.Close()

	return scanArtifactMetadataRows(rows)
}

// GetGatewayOriginArtifactsForSync returns artifacts-table metadata for all gateway-originated
// artifacts regardless of cp_sync_status.
func (s *sqlStore) GetGatewayOriginArtifactsForSync() ([]*models.StoredConfig, error) {
	query := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state,
			deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE gateway_id = ? AND origin = ?
		ORDER BY created_at DESC
	`

	rows, err := s.query(query, s.gatewayId, string(models.OriginGatewayAPI))
	if err != nil {
		return nil, fmt.Errorf("failed to query gateway-origin artifacts for sync: %w", err)
	}
	defer rows.Close()

	return scanArtifactMetadataRows(rows)
}

// scanArtifactMetadataRows scans rows from a query selecting the artifacts-table metadata
// columns (no resource-table JOIN, so Configuration is left nil): uuid, kind, handle,
// display_name, version, desired_state, deployment_id, origin, created_at, updated_at,
// deployed_at, cp_sync_status, cp_sync_info, cp_artifact_id.
func scanArtifactMetadataRows(rows *sql.Rows) ([]*models.StoredConfig, error) {
	var configs []*models.StoredConfig
	for rows.Next() {
		var cfg models.StoredConfig
		var deployedAt sql.NullTime
		var deploymentID sql.NullString
		var cpSyncStatus sql.NullString
		var cpSyncInfo sql.NullString
		var cpArtifactID sql.NullString

		err := rows.Scan(
			&cfg.UUID,
			&cfg.Kind,
			&cfg.Handle,
			&cfg.DisplayName,
			&cfg.Version,
			&cfg.DataVersion,
			&cfg.DesiredState,
			&deploymentID,
			&cfg.Origin,
			&cfg.CreatedAt,
			&cfg.UpdatedAt,
			&deployedAt,
			&cpSyncStatus,
			&cpSyncInfo,
			&cpArtifactID,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		if deployedAt.Valid {
			cfg.DeployedAt = &deployedAt.Time
		}
		if deploymentID.Valid {
			cfg.DeploymentID = deploymentID.String
		}
		if cpSyncStatus.Valid {
			cfg.CPSyncStatus = models.CPSyncStatus(cpSyncStatus.String)
		}
		if cpSyncInfo.Valid {
			cfg.CPSyncInfo = cpSyncInfo.String
		}
		if cpArtifactID.Valid {
			cfg.CPArtifactID = cpArtifactID.String
		}

		configs = append(configs, &cfg)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return configs, nil
}

// UpdateCPSyncStatusIfUnchanged is the compare-and-set form of UpdateCPSyncStatus: the row is
// written only if updated_at still equals expectedUpdatedAt. The new updated_at is truncated to
// microseconds, which every supported database stores exactly, so the caller can use it as the
// expected value of its next conditional write without reading the row back.
func (s *sqlStore) UpdateCPSyncStatusIfUnchanged(uuid, cpArtifactID string, status models.CPSyncStatus, reason string, expectedUpdatedAt time.Time) (time.Time, bool, error) {
	query := `
		UPDATE artifacts
		SET cp_sync_status = ?, cp_sync_info = ?, cp_artifact_id = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ? AND updated_at = ?
	`
	var reasonVal interface{}
	if reason != "" {
		reasonVal = reason
	}
	var cpArtifactIDVal interface{}
	if cpArtifactID != "" {
		cpArtifactIDVal = cpArtifactID
	}
	now := time.Now().Truncate(time.Microsecond)
	result, err := s.exec(query, string(status), reasonVal, cpArtifactIDVal, now, uuid, s.gatewayId, expectedUpdatedAt)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("failed to update cp_sync_status: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return time.Time{}, false, fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return time.Time{}, false, nil
	}
	return now, true, nil
}

// UpdateCPSyncStatus updates the cp_sync_status, cp_sync_info, cp_artifact_id, and updated_at
// fields for an artifact. Used by the bottom-up sync engine to record sync outcomes without
// reloading the full config. Pass an empty cpArtifactID when no CP UUID is known (e.g. on
// failure paths or pre-sync).
func (s *sqlStore) UpdateCPSyncStatus(uuid, cpArtifactID string, status models.CPSyncStatus, reason string) error {
	query := `
		UPDATE artifacts
		SET cp_sync_status = ?, cp_sync_info = ?, cp_artifact_id = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ?
	`
	var reasonVal interface{}
	if reason != "" {
		reasonVal = reason
	}
	var cpArtifactIDVal interface{}
	if cpArtifactID != "" {
		cpArtifactIDVal = cpArtifactID
	}
	result, err := s.exec(query, string(status), reasonVal, cpArtifactIDVal, time.Now(), uuid, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to update cp_sync_status: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: uuid=%s", ErrNotFound, uuid)
	}
	return nil
}

// GetConfigByCPArtifactID looks up a config by the APIM/Control Plane UUID assigned during
// bottom-up sync. Returns ErrNotFound if no match.
func (s *sqlStore) GetConfigByCPArtifactID(cpArtifactID string) (*models.StoredConfig, error) {
	artifactQuery := `
		SELECT uuid, kind, handle, display_name, version, data_version, desired_state, deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		FROM artifacts
		WHERE gateway_id = ? AND cp_artifact_id = ?
	`

	var cfg models.StoredConfig
	var deployedAt sql.NullTime
	var deploymentID sql.NullString
	var cpSyncStatus sql.NullString
	var cpSyncInfo sql.NullString
	var cpArtifactIDCol sql.NullString

	err := s.queryRow(artifactQuery, s.gatewayId, cpArtifactID).Scan(
		&cfg.UUID,
		&cfg.Kind,
		&cfg.Handle,
		&cfg.DisplayName,
		&cfg.Version,
		&cfg.DataVersion,
		&cfg.DesiredState,
		&deploymentID,
		&cfg.Origin,
		&cfg.CreatedAt,
		&cfg.UpdatedAt,
		&deployedAt,
		&cpSyncStatus,
		&cpSyncInfo,
		&cpArtifactIDCol,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: cp_artifact_id=%s", ErrNotFound, cpArtifactID)
		}
		return nil, fmt.Errorf("failed to query configuration by cp_artifact_id: %w", err)
	}

	if deployedAt.Valid {
		cfg.DeployedAt = &deployedAt.Time
	}
	if deploymentID.Valid {
		cfg.DeploymentID = deploymentID.String
	}
	if cpSyncStatus.Valid {
		cfg.CPSyncStatus = models.CPSyncStatus(cpSyncStatus.String)
	}
	if cpSyncInfo.Valid {
		cfg.CPSyncInfo = cpSyncInfo.String
	}
	if cpArtifactIDCol.Valid {
		cfg.CPArtifactID = cpArtifactIDCol.String
	}

	if err := s.loadResourceConfig(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// GetPendingBottomUpAPIs returns all RestApi artifacts that originated from the gateway REST API
// and have a cp_sync_status of 'pending' or 'failed', except rows that failed with a
// permanent error (those are returned again once an update sets them back to 'pending').
// Used by the bottom-up sync to determine which APIs need to be pushed to the control plane.
func (s *sqlStore) GetPendingBottomUpAPIs() ([]*models.StoredConfig, error) {
	query := fmt.Sprintf(`
		SELECT %s, %s
		FROM artifacts a
		JOIN rest_apis r ON a.uuid = r.uuid AND a.gateway_id = r.gateway_id
		WHERE a.gateway_id = ?
		  AND a.origin = 'gateway_api'
		  AND a.cp_sync_status IN ('pending', 'failed')
		ORDER BY a.created_at ASC
	`, getAllConfigsColumns, signedCardColumnsFor("rest_apis"))

	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query pending bottom-up APIs: %w", err)
	}
	defer rows.Close()

	configs, err := s.scanConfigRows(rows)
	if err != nil {
		return nil, err
	}

	// Rows that failed with a permanent error stay out of the pending set until the artifact
	// is updated (an update sets the status back to 'pending'). Filtered here rather than in
	// SQL so the query stays identical for SQLite and PostgreSQL.
	pending := configs[:0]
	for _, cfg := range configs {
		if cfg.CPSyncStatus == models.CPSyncStatusFailed && models.ParseCPSyncInfo(cfg.CPSyncInfo).Permanent {
			continue
		}
		pending = append(pending, cfg)
	}
	return pending, nil
}

// loadResourceConfig loads the configuration from the correct type table into the StoredConfig.
// cfg.UUID and cfg.Kind must already be populated.
func (s *sqlStore) loadResourceConfig(cfg *models.StoredConfig) error {
	resourceTable, err := kindToResourceTable(cfg.Kind)
	if err != nil {
		return err
	}

	var configJSON, publicCard, protectedCard sql.NullString

	// Only the agents table carries the signed-card columns, so the projection
	// and the scan targets have to match the table being read.
	if resourceTable == agentsResourceTable {
		query := fmt.Sprintf(`SELECT configuration, signed_public_card, signed_protected_card FROM %s WHERE uuid = ? AND gateway_id = ?`, resourceTable)
		err = s.queryRow(query, cfg.UUID, s.gatewayId).Scan(&configJSON, &publicCard, &protectedCard)
	} else {
		query := fmt.Sprintf(`SELECT configuration FROM %s WHERE uuid = ? AND gateway_id = ?`, resourceTable)
		err = s.queryRow(query, cfg.UUID, s.gatewayId).Scan(&configJSON)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("resource config not found for uuid=%s in table %s", cfg.UUID, resourceTable)
		}
		return fmt.Errorf("failed to query resource config: %w", err)
	}

	applySignedCards(cfg, publicCard, protectedCard)

	if configJSON.Valid && configJSON.String != "" {
		if err := unmarshalSourceConfig(cfg, configJSON.String); err != nil {
			return err
		}
	}

	return nil
}

// applySignedCards copies the signed Agent Card columns onto cfg.
//
// cfg.Agent is allocated only when a column is non-NULL, so a nil Agent means
// one thing consistently: no gateway-generated cards. That covers every
// non-Agent row, and any Agent whose card is unsigned or proxied.
func applySignedCards(cfg *models.StoredConfig, publicCard, protectedCard sql.NullString) {
	if !publicCard.Valid && !protectedCard.Valid {
		return
	}

	agent := &models.AgentArtifact{}
	if publicCard.Valid {
		card := publicCard.String
		agent.SignedPublicCard = &card
	}
	if protectedCard.Valid {
		card := protectedCard.String
		agent.SignedProtectedCard = &card
	}
	cfg.Agent = agent
}

// signedCardValues returns the two card columns to bind for cfg, as nil
// pointers when it carries none. A nil pointer binds as SQL NULL.
func signedCardValues(cfg *models.StoredConfig) (publicCard, protectedCard *string) {
	if cfg.Agent == nil {
		return nil, nil
	}
	return cfg.Agent.SignedPublicCard, cfg.Agent.SignedProtectedCard
}

// addResourceConfigTx inserts the resource config into the correct type table.
func (s *sqlStore) addResourceConfigTx(tx *sqlStoreTx, cfg *models.StoredConfig) (bool, error) {
	resourceTable, err := kindToResourceTable(cfg.Kind)
	if err != nil {
		return false, err
	}

	configJSON, err := json.Marshal(cfg.SourceConfiguration)
	if err != nil {
		return false, fmt.Errorf("failed to marshal configuration: %w", err)
	}

	var query string
	var args []interface{}

	switch cfg.Kind {
	case "LlmProxy":
		// Proxies persist both the raw JSON payload and the resolved provider UUID
		// so relational lookups do not depend on parsing the configuration blob.
		proxyConfig, ok := cfg.SourceConfiguration.(api.LLMProxyConfiguration)
		if !ok {
			return false, fmt.Errorf("expected LLMProxyConfiguration but got %T", cfg.SourceConfiguration)
		}
		providerUUID, err := s.resolveProviderUUID(tx, primaryProviderID(proxyConfig.Spec))
		if err != nil {
			return false, fmt.Errorf("failed to resolve provider: %w", err)
		}
		query = fmt.Sprintf(`INSERT INTO %s (uuid, gateway_id, configuration, provider_uuid) VALUES (?, ?, ?, ?)`, resourceTable)
		args = []interface{}{cfg.UUID, s.gatewayId, string(configJSON), providerUUID}
	case "Agent":
		// Agents also persist the signed Agent Card documents the gateway
		// produced for this deployment.
		publicCard, protectedCard := signedCardValues(cfg)
		query = fmt.Sprintf(`INSERT INTO %s (uuid, gateway_id, configuration, signed_public_card, signed_protected_card) VALUES (?, ?, ?, ?, ?)`, resourceTable)
		args = []interface{}{cfg.UUID, s.gatewayId, string(configJSON), publicCard, protectedCard}
	default:
		query = fmt.Sprintf(`INSERT INTO %s (uuid, gateway_id, configuration) VALUES (?, ?, ?)`, resourceTable)
		args = []interface{}{cfg.UUID, s.gatewayId, string(configJSON)}
	}

	stmt, err := tx.tx.PrepareContext(s.ctx, s.bind(query))
	if err != nil {
		return false, fmt.Errorf("failed to prepare statement: %w", err)
	}
	defer stmt.Close()

	_, err = stmt.ExecContext(s.ctx, args...)
	if err != nil {
		return false, fmt.Errorf("failed to insert resource configuration: %w", err)
	}

	return true, nil
}

// updateResourceConfigTx updates the resource config in the correct type table.
func (s *sqlStore) updateResourceConfigTx(tx *sqlStoreTx, cfg *models.StoredConfig) (bool, error) {
	resourceTable, err := kindToResourceTable(cfg.Kind)
	if err != nil {
		return false, err
	}

	configJSON, err := json.Marshal(cfg.SourceConfiguration)
	if err != nil {
		return false, fmt.Errorf("failed to marshal configuration: %w", err)
	}

	var query string
	var args []interface{}

	switch cfg.Kind {
	case "LlmProxy":
		// Keep the provider UUID in sync with the latest handle->UUID resolution
		// so proxy reads can follow a stable foreign key instead of JSON content.
		proxyConfig, ok := cfg.SourceConfiguration.(api.LLMProxyConfiguration)
		if !ok {
			return false, fmt.Errorf("expected LLMProxyConfiguration but got %T", cfg.SourceConfiguration)
		}
		providerUUID, err := s.resolveProviderUUID(tx, primaryProviderID(proxyConfig.Spec))
		if err != nil {
			return false, fmt.Errorf("failed to resolve provider: %w", err)
		}
		query = fmt.Sprintf(`UPDATE %s SET configuration = ?, provider_uuid = ? WHERE uuid = ? AND gateway_id = ?`, resourceTable)
		args = []interface{}{string(configJSON), providerUUID, cfg.UUID, s.gatewayId}
	case "Agent":
		// The signed cards are overwritten with whatever this update carries,
		// including NULL. That is deliberate: a signature is only valid for the
		// exact card bytes it was computed over, so an update that changes the
		// card and forgets to re-sign must drop the old signature rather than
		// keep serving one that verifies against content nobody is served.
		publicCard, protectedCard := signedCardValues(cfg)
		query = fmt.Sprintf(`UPDATE %s SET configuration = ?, signed_public_card = ?, signed_protected_card = ? WHERE uuid = ? AND gateway_id = ?`, resourceTable)
		args = []interface{}{string(configJSON), publicCard, protectedCard, cfg.UUID, s.gatewayId}
	default:
		query = fmt.Sprintf(`UPDATE %s SET configuration = ? WHERE uuid = ? AND gateway_id = ?`, resourceTable)
		args = []interface{}{string(configJSON), cfg.UUID, s.gatewayId}
	}

	stmt, err := tx.tx.PrepareContext(s.ctx, s.bind(query))
	if err != nil {
		return false, fmt.Errorf("failed to prepare statement: %w", err)
	}
	defer stmt.Close()

	result, err := stmt.ExecContext(s.ctx, args...)
	if err != nil {
		return false, fmt.Errorf("failed to update resource configuration: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return false, fmt.Errorf("no resource config found for uuid=%s", cfg.UUID)
	}

	return true, nil
}

// upsertResourceConfigTx performs a portable insert-or-update for the
// per-resource-type table. Uses the shared upsert helper so it runs unchanged
// on SQLite, PostgreSQL and SQL Server.
func (s *sqlStore) upsertResourceConfigTx(tx *sqlStoreTx, cfg *models.StoredConfig) error {
	resourceTable, err := kindToResourceTable(cfg.Kind)
	if err != nil {
		return err
	}

	configJSON, err := json.Marshal(cfg.SourceConfiguration)
	if err != nil {
		return fmt.Errorf("failed to marshal configuration: %w", err)
	}

	spec := upsertSpec{
		table:        resourceTable,
		columns:      []string{"uuid", "gateway_id", "configuration"},
		insertValues: []interface{}{cfg.UUID, s.gatewayId, string(configJSON)},
		keyColumns:   []string{"gateway_id", "uuid"},
		keyValues:    []interface{}{s.gatewayId, cfg.UUID},
		setClauses:   []string{"configuration = ?"},
		setValues:    []interface{}{string(configJSON)},
	}

	switch cfg.Kind {
	case "LlmProxy":
		proxyConfig, ok := cfg.SourceConfiguration.(api.LLMProxyConfiguration)
		if !ok {
			return fmt.Errorf("expected LLMProxyConfiguration but got %T", cfg.SourceConfiguration)
		}
		providerUUID, err := s.resolveProviderUUID(tx, primaryProviderID(proxyConfig.Spec))
		if err != nil {
			return fmt.Errorf("failed to resolve provider: %w", err)
		}
		spec.columns = []string{"uuid", "gateway_id", "configuration", "provider_uuid"}
		spec.insertValues = []interface{}{cfg.UUID, s.gatewayId, string(configJSON), providerUUID}
		spec.setClauses = []string{"configuration = ?", "provider_uuid = ?"}
		spec.setValues = []interface{}{string(configJSON), providerUUID}
	case "Agent":
		// Same overwrite semantics as updateResourceConfigTx: the stored
		// signature never outlives the card bytes it was computed over.
		publicCard, protectedCard := signedCardValues(cfg)
		spec.columns = []string{"uuid", "gateway_id", "configuration", "signed_public_card", "signed_protected_card"}
		spec.insertValues = []interface{}{cfg.UUID, s.gatewayId, string(configJSON), publicCard, protectedCard}
		spec.setClauses = []string{"configuration = ?", "signed_public_card = ?", "signed_protected_card = ?"}
		spec.setValues = []interface{}{string(configJSON), publicCard, protectedCard}
	}

	if _, err := s.upsert(tx, spec); err != nil {
		return fmt.Errorf("failed to upsert resource configuration: %w", err)
	}

	return nil
}

// resolveProviderUUID looks up the provider UUID from the database by provider handle and gateway ID.
// Must use the transaction to avoid deadlock (SQLite has MaxOpenConns=1).
func (s *sqlStore) resolveProviderUUID(tx *sqlStoreTx, providerHandle string) (string, error) {
	var uuid string
	query := s.bind(`SELECT a.uuid FROM artifacts a WHERE a.handle = ? AND a.gateway_id = ? AND a.kind = 'LlmProvider'`)
	err := tx.tx.QueryRowContext(s.ctx, query, providerHandle, s.gatewayId).Scan(&uuid)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("provider '%s' not found for gateway '%s'", providerHandle, s.gatewayId)
		}
		return "", fmt.Errorf("failed to look up provider UUID: %w", err)
	}
	return uuid, nil
}

// SaveLLMProviderTemplate persists a new LLM provider template. It writes both the
// llm_provider_templates row (the configuration) and an artifacts tracking row (for DP->CP
// sync) in a single transaction.
func (s *sqlStore) SaveLLMProviderTemplate(template *models.StoredLLMProviderTemplate) error {
	// Serialize configuration to JSON
	configJSON, err := json.Marshal(template.Configuration)
	if err != nil {
		return fmt.Errorf("failed to marshal template configuration: %w", err)
	}

	handle := template.GetHandle()

	tx, err := s.begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	now := time.Now()

	if err := s.insertTemplateArtifactRow(tx, template.UUID, handle, now); err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: template with handle '%s' already exists", ErrConflict, handle)
		}
		return fmt.Errorf("failed to insert template artifact row: %w", err)
	}

	templateQuery := `
		INSERT INTO llm_provider_templates (
			uuid, gateway_id, handle, configuration, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?)
	`
	if _, err := tx.ExecQ(templateQuery, template.UUID, s.gatewayId, handle, string(configJSON), now, now); err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: template with handle '%s' already exists", ErrConflict, handle)
		}
		return fmt.Errorf("failed to insert template: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit template transaction: %w", err)
	}
	committed = true

	s.logger.Info("LLM provider template saved",
		slog.String("uuid", template.UUID),
		slog.String("handle", handle))

	return nil
}

// insertTemplateArtifactRow inserts the artifacts-table tracking row for an LLM provider
// template within the given transaction. Templates are organization-level and always
// gateway-originated, so the row is marked origin gateway_api with cp_sync_status pending.
// This makes templates participate in DP->CP sync tracking and the connect/reconnect retry,
// mirroring how LLM providers and other deployable artifacts are tracked. Templates carry no
// version, so version is stored empty and display_name mirrors the handle. The template is not
// a deployable runtime artifact and has no row in any of the type tables joined by
// GetAllConfigs, so it never enters the runtime/xDS hydration path.
func (s *sqlStore) insertTemplateArtifactRow(tx *sqlStoreTx, uuid, handle string, now time.Time) error {
	query := `
		INSERT INTO artifacts (
			uuid, gateway_id, display_name, version, kind, handle,
			desired_state, deployment_id, origin, created_at, updated_at, deployed_at,
			cp_sync_status, cp_sync_info, cp_artifact_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	_, err := tx.ExecQ(query,
		uuid,
		s.gatewayId,
		handle, // display_name
		"",     // version (templates are unversioned)
		string(models.KindLlmProviderTemplate),
		handle,
		string(models.StateDeployed),
		nil, // deployment_id
		string(models.OriginGatewayAPI),
		now,
		now,
		nil, // deployed_at
		string(models.CPSyncStatusPending),
		nil, // cp_sync_info
		nil, // cp_artifact_id
	)
	return err
}

// UpdateLLMProviderTemplate updates an existing LLM provider template
func (s *sqlStore) UpdateLLMProviderTemplate(template *models.StoredLLMProviderTemplate) error {
	// Check if template exists
	_, err := s.GetLLMProviderTemplate(template.UUID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("cannot update non-existent template: %w", err)
		}
		return err
	}

	// Serialize configuration to JSON
	configJSON, err := json.Marshal(template.Configuration)
	if err != nil {
		return fmt.Errorf("failed to marshal template configuration: %w", err)
	}

	handle := template.GetHandle()

	tx, err := s.begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	now := time.Now()

	result, err := tx.ExecQ(`
		UPDATE llm_provider_templates
		SET handle = ?, configuration = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ?
	`, handle, string(configJSON), now, template.UUID, s.gatewayId)
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: template with handle '%s' already exists", ErrConflict, handle)
		}
		return fmt.Errorf("failed to update template: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: uuid=%s", ErrNotFound, template.UUID)
	}

	// Reset the tracking row's CP sync state to pending so the change re-syncs to the control
	// plane (and is retried on reconnect). Insert the row if it is missing, which covers
	// templates created before artifacts-table tracking existed.
	artResult, err := tx.ExecQ(`
		UPDATE artifacts
		SET display_name = ?, updated_at = ?, cp_sync_status = ?, cp_sync_info = NULL
		WHERE uuid = ? AND gateway_id = ? AND kind = ?
	`, handle, now, string(models.CPSyncStatusPending), template.UUID, s.gatewayId, string(models.KindLlmProviderTemplate))
	if err != nil {
		return fmt.Errorf("failed to update template artifact row: %w", err)
	}
	artRows, err := artResult.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if artRows == 0 {
		if err := s.insertTemplateArtifactRow(tx, template.UUID, handle, now); err != nil {
			return fmt.Errorf("failed to insert template artifact row: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit template transaction: %w", err)
	}
	committed = true

	s.logger.Info("LLM provider template updated",
		slog.String("uuid", template.UUID),
		slog.String("handle", handle))

	return nil
}

// DeleteLLMProviderTemplate removes an LLM provider template by UUID, deleting both the
// llm_provider_templates row and its artifacts tracking row in a single transaction.
func (s *sqlStore) DeleteLLMProviderTemplate(id string) error {
	tx, err := s.begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	result, err := tx.ExecQ(`DELETE FROM llm_provider_templates WHERE uuid = ? AND gateway_id = ?`, id, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to delete template: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: uuid=%s", ErrNotFound, id)
	}

	// Remove the tracking row too. Best-effort row count: templates created before
	// artifacts-table tracking existed may not have one, which is not an error.
	if _, err := tx.ExecQ(`DELETE FROM artifacts WHERE uuid = ? AND gateway_id = ? AND kind = ?`,
		id, s.gatewayId, string(models.KindLlmProviderTemplate)); err != nil {
		return fmt.Errorf("failed to delete template artifact row: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit template transaction: %w", err)
	}
	committed = true

	s.logger.Info("LLM provider template deleted", slog.String("uuid", id))

	return nil
}

// GetLLMProviderTemplate retrieves an LLM provider template by UUID
func (s *sqlStore) GetLLMProviderTemplate(id string) (*models.StoredLLMProviderTemplate, error) {
	query := `
		SELECT uuid, configuration, created_at, updated_at
		FROM llm_provider_templates
		WHERE uuid = ? AND gateway_id = ?
	`

	var template models.StoredLLMProviderTemplate
	var configJSON string

	err := s.queryRow(query, id, s.gatewayId).Scan(
		&template.UUID,
		&configJSON,
		&template.CreatedAt,
		&template.UpdatedAt,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: uuid=%s", ErrNotFound, id)
		}
		return nil, fmt.Errorf("failed to query template: %w", err)
	}

	// Deserialize JSON configuration
	if err := json.Unmarshal([]byte(configJSON), &template.Configuration); err != nil {
		return nil, fmt.Errorf("failed to unmarshal template configuration: %w", err)
	}

	return &template, nil
}

// GetAllLLMProviderTemplates retrieves all LLM provider templates
func (s *sqlStore) GetAllLLMProviderTemplates() ([]*models.StoredLLMProviderTemplate, error) {
	query := `
		SELECT uuid, configuration, created_at, updated_at
		FROM llm_provider_templates
		WHERE gateway_id = ?
		ORDER BY created_at DESC
	`

	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query templates: %w", err)
	}
	defer rows.Close()

	var templates []*models.StoredLLMProviderTemplate

	for rows.Next() {
		var template models.StoredLLMProviderTemplate
		var configJSON string

		err := rows.Scan(
			&template.UUID,
			&configJSON,
			&template.CreatedAt,
			&template.UpdatedAt,
		)

		if err != nil {
			return nil, fmt.Errorf("failed to scan row: %w", err)
		}

		// Deserialize JSON configuration
		if err := json.Unmarshal([]byte(configJSON), &template.Configuration); err != nil {
			return nil, fmt.Errorf("failed to unmarshal template configuration: %w", err)
		}

		templates = append(templates, &template)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return templates, nil
}

// GetLLMProviderTemplateByHandle retrieves an LLM provider template by handle.
func (s *sqlStore) GetLLMProviderTemplateByHandle(handle string) (*models.StoredLLMProviderTemplate, error) {
	query := `
		SELECT uuid, configuration, created_at, updated_at
		FROM llm_provider_templates
		WHERE gateway_id = ? AND handle = ?
	`

	var template models.StoredLLMProviderTemplate
	var configJSON string

	err := s.queryRow(query, s.gatewayId, handle).Scan(
		&template.UUID,
		&configJSON,
		&template.CreatedAt,
		&template.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: handle=%s", ErrNotFound, handle)
		}
		return nil, fmt.Errorf("failed to query template: %w", err)
	}

	if err := json.Unmarshal([]byte(configJSON), &template.Configuration); err != nil {
		return nil, fmt.Errorf("failed to unmarshal template configuration: %w", err)
	}

	return &template, nil
}

// certificateMatchToJSON marshals a CertificateMatch into the match_json
// column. A nil match persists as SQL NULL, never the string "null".
func certificateMatchToJSON(match *models.CertificateMatch) (sql.NullString, error) {
	if match == nil {
		return sql.NullString{}, nil
	}
	b, err := json.Marshal(match)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("failed to encode certificate match: %w", err)
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

// certificateMatchFromJSON reverses certificateMatchToJSON. A NULL or empty
// value decodes to a nil match.
func certificateMatchFromJSON(ns sql.NullString) (*models.CertificateMatch, error) {
	if !ns.Valid || ns.String == "" {
		return nil, nil
	}
	var match models.CertificateMatch
	if err := json.Unmarshal([]byte(ns.String), &match); err != nil {
		return nil, fmt.Errorf("failed to decode stored certificate match: %w", err)
	}
	return &match, nil
}

// BudgetStore stores budgets in their own table: a budget is not an artifact. The SQL
// backends implement it. It is kept apart from Storage, which only the budget feature
// would otherwise grow. A budget is returned as a StoredConfig of kind Budget, whose
// DeployedAt is when the control plane last changed a budget it owns.
type BudgetStore interface {
	// SaveBudget stores a new budget; ErrConflict when its name or ID is taken.
	SaveBudget(cfg *models.StoredConfig) error
	// UpdateBudget replaces a stored budget's configuration; its name and origin are fixed.
	UpdateBudget(cfg *models.StoredConfig) error
	// DeleteBudget removes a budget by ID.
	DeleteBudget(id string) error
	// GetBudget returns the budget with the ID; ErrNotFound when there is none.
	GetBudget(id string) (*models.StoredConfig, error)
	// GetBudgetByHandle returns the budget with the name; ErrNotFound when there is none.
	GetBudgetByHandle(handle string) (*models.StoredConfig, error)
	// GetAllBudgets returns this gateway's budgets, newest first.
	GetAllBudgets() ([]*models.StoredConfig, error)
}

var _ BudgetStore = (*sqlStore)(nil)

// budgetColumns is the column list of every budget SELECT, so the scan order cannot drift.
const budgetColumns = `uuid, handle, origin, configuration, cp_updated_at, data_version, created_at, updated_at`

// budgetRow encodes what a budget's row holds beyond its identity.
func budgetRow(cfg *models.StoredConfig) (configuration []byte, cpUpdatedAt interface{}, err error) {
	configuration, err = json.Marshal(cfg.SourceConfiguration)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to marshal budget configuration: %w", err)
	}
	if cfg.DeployedAt != nil && !cfg.DeployedAt.IsZero() {
		cpUpdatedAt = cfg.DeployedAt.UTC()
	}
	cfg.DataVersion = models.ComputeDataVersion(models.KindBudget, cfg.GetApiVersion())
	return configuration, cpUpdatedAt, nil
}

func (s *sqlStore) SaveBudget(cfg *models.StoredConfig) error {
	if cfg.Handle == "" {
		return fmt.Errorf("handle (metadata.name) is required and cannot be empty")
	}
	configuration, cpUpdatedAt, err := budgetRow(cfg)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = s.exec(`
		INSERT INTO budgets (
			uuid, gateway_id, handle, origin, configuration, cp_updated_at, data_version,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, cfg.UUID, s.gatewayId, cfg.Handle, string(cfg.Origin), configuration, cpUpdatedAt, cfg.DataVersion, now, now)
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: budget '%s' already exists", ErrConflict, cfg.Handle)
		}
		return fmt.Errorf("failed to insert budget: %w", err)
	}
	cfg.CreatedAt, cfg.UpdatedAt = now, now
	return nil
}

func (s *sqlStore) UpdateBudget(cfg *models.StoredConfig) error {
	configuration, cpUpdatedAt, err := budgetRow(cfg)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	result, err := s.exec(`
		UPDATE budgets
		SET configuration = ?, cp_updated_at = ?, data_version = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ?
	`, configuration, cpUpdatedAt, cfg.DataVersion, now, cfg.UUID, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to update budget: %w", err)
	}
	if err := oneBudgetRow(result, cfg.UUID); err != nil {
		return err
	}
	cfg.UpdatedAt = now
	return nil
}

func (s *sqlStore) DeleteBudget(id string) error {
	result, err := s.exec(`DELETE FROM budgets WHERE uuid = ? AND gateway_id = ?`, id, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to delete budget: %w", err)
	}
	return oneBudgetRow(result, id)
}

// oneBudgetRow is ErrNotFound when a write by ID matched no budget.
func oneBudgetRow(result sql.Result, id string) error {
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: uuid=%s", ErrNotFound, id)
	}
	return nil
}

func (s *sqlStore) GetBudget(id string) (*models.StoredConfig, error) {
	cfg, err := scanBudget(s.queryRow(`SELECT `+budgetColumns+` FROM budgets WHERE uuid = ? AND gateway_id = ?`,
		id, s.gatewayId))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: uuid=%s", ErrNotFound, id)
	}
	return cfg, err
}

func (s *sqlStore) GetBudgetByHandle(handle string) (*models.StoredConfig, error) {
	cfg, err := scanBudget(s.queryRow(`SELECT `+budgetColumns+` FROM budgets WHERE handle = ? AND gateway_id = ?`,
		handle, s.gatewayId))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: budget '%s'", ErrNotFound, handle)
	}
	return cfg, err
}

func (s *sqlStore) GetAllBudgets() ([]*models.StoredConfig, error) {
	rows, err := s.query(`SELECT `+budgetColumns+` FROM budgets WHERE gateway_id = ? ORDER BY created_at DESC`,
		s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query budgets: %w", err)
	}
	defer rows.Close()
	var budgets []*models.StoredConfig
	for rows.Next() {
		cfg, err := scanBudget(rows)
		if err != nil {
			return nil, err
		}
		budgets = append(budgets, cfg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating budget rows: %w", err)
	}
	return budgets, nil
}

// budgetRowScanner is a *sql.Row or *sql.Rows.
type budgetRowScanner interface {
	Scan(dest ...interface{}) error
}

// scanBudget reads one row of budgetColumns.
func scanBudget(row budgetRowScanner) (*models.StoredConfig, error) {
	cfg := &models.StoredConfig{Kind: models.KindBudget, DesiredState: models.StateDeployed}
	var configuration []byte
	var cpUpdatedAt sql.NullTime
	if err := row.Scan(&cfg.UUID, &cfg.Handle, &cfg.Origin, &configuration, &cpUpdatedAt,
		&cfg.DataVersion, &cfg.CreatedAt, &cfg.UpdatedAt); err != nil {
		return nil, fmt.Errorf("failed to read budget: %w", err)
	}
	var budget api.BudgetRequest
	if err := json.Unmarshal(configuration, &budget); err != nil {
		return nil, fmt.Errorf("failed to unmarshal budget configuration: %w", err)
	}
	cfg.SourceConfiguration, cfg.Configuration = budget, budget
	if cpUpdatedAt.Valid {
		changed := cpUpdatedAt.Time.UTC()
		cfg.DeployedAt = &changed
	}
	return cfg, nil
}

// certificateCommonColumns is the column list of every certificate SELECT,
// so the scan order cannot drift from the scanners.
const certificateCommonColumns = `uuid, name, certificate, subject, issuer,
	       not_before, not_after, cert_count, usage, role, match_json,
	       private_key_ciphertext, key_algorithm, created_at, updated_at`

// SaveCertificate persists a certificate to the database
func (s *sqlStore) SaveCertificate(cert *models.StoredCertificate) error {
	usage := cert.EffectiveUsage()
	role := cert.EffectiveRole()
	matchJSON, err := certificateMatchToJSON(cert.Match)
	if err != nil {
		return err
	}
	privateKeyCiphertext := nullableString(cert.PrivateKeyCiphertext)
	keyAlgorithm := nullableString(cert.KeyAlgorithm)

	query := `
		INSERT INTO certificates (
			uuid, gateway_id, name, certificate, subject, issuer,
			not_before, not_after, cert_count, usage, role, match_json,
			private_key_ciphertext, key_algorithm, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`

	_, err = s.exec(query,
		cert.UUID,
		s.gatewayId,
		cert.Name,
		cert.Certificate,
		cert.Subject,
		cert.Issuer,
		cert.NotBefore,
		cert.NotAfter,
		cert.CertCount,
		usage,
		role,
		matchJSON,
		privateKeyCiphertext,
		keyAlgorithm,
		cert.CreatedAt,
		cert.UpdatedAt,
	)

	if err != nil {
		// Check for unique constraint violation
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: certificate with name '%s' already exists", ErrConflict, cert.Name)
		}
		return fmt.Errorf("failed to save certificate: %w", err)
	}

	return nil
}

// GetCertificate retrieves a certificate by UUID
func (s *sqlStore) GetCertificate(id string) (*models.StoredCertificate, error) {
	query := `SELECT ` + certificateCommonColumns + `
		FROM certificates
		WHERE uuid = ? AND gateway_id = ?
	`

	cert, err := scanOneCertificate(s.queryRow(query, id, s.gatewayId))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: id=%s", ErrNotFound, id)
		}
		return nil, fmt.Errorf("failed to get certificate: %w", err)
	}
	return cert, nil
}

// GetCertificateByName retrieves a certificate by name
func (s *sqlStore) GetCertificateByName(name string) (*models.StoredCertificate, error) {
	query := `SELECT ` + certificateCommonColumns + `
		FROM certificates
		WHERE name = ? AND gateway_id = ?
	`

	cert, err := scanOneCertificate(s.queryRow(query, name, s.gatewayId))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("failed to get certificate by name: %w", err)
	}
	return cert, nil
}

// ListCertificates retrieves all certificates
func (s *sqlStore) ListCertificates() ([]*models.StoredCertificate, error) {
	query := `SELECT ` + certificateCommonColumns + `
		FROM certificates
		WHERE gateway_id = ?
		ORDER BY created_at DESC
	`

	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to list certificates: %w", err)
	}
	defer rows.Close()

	certs, err := scanCertificateRows(rows)
	if err != nil {
		return nil, err
	}

	return certs, nil
}

// ListCertificatesByUsage retrieves certificates matching the given usage value.
func (s *sqlStore) ListCertificatesByUsage(usage string) ([]*models.StoredCertificate, error) {
	query := `SELECT ` + certificateCommonColumns + `
		FROM certificates
		WHERE gateway_id = ? AND usage = ?
		ORDER BY created_at DESC
	`

	rows, err := s.query(query, s.gatewayId, usage)
	if err != nil {
		return nil, fmt.Errorf("failed to list certificates by usage: %w", err)
	}
	defer rows.Close()

	certs, err := scanCertificateRows(rows)
	if err != nil {
		return nil, err
	}

	return certs, nil
}

// nullableString converts an empty string to SQL NULL.
func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

// certificateRowScanner is satisfied by both *sql.Row and *sql.Rows.
type certificateRowScanner interface {
	Scan(dest ...interface{}) error
}

// scanOneCertificate scans one row selected with certificateCommonColumns.
func scanOneCertificate(row certificateRowScanner) (*models.StoredCertificate, error) {
	var cert models.StoredCertificate
	var matchJSON, privateKeyCiphertext, keyAlgorithm sql.NullString
	if err := row.Scan(
		&cert.UUID,
		&cert.Name,
		&cert.Certificate,
		&cert.Subject,
		&cert.Issuer,
		&cert.NotBefore,
		&cert.NotAfter,
		&cert.CertCount,
		&cert.Usage,
		&cert.Role,
		&matchJSON,
		&privateKeyCiphertext,
		&keyAlgorithm,
		&cert.CreatedAt,
		&cert.UpdatedAt,
	); err != nil {
		return nil, err
	}
	match, err := certificateMatchFromJSON(matchJSON)
	if err != nil {
		return nil, err
	}
	cert.Match = match
	cert.PrivateKeyCiphertext = privateKeyCiphertext.String
	cert.KeyAlgorithm = keyAlgorithm.String
	return &cert, nil
}

// scanCertificateRows scans rows selected with certificateCommonColumns.
func scanCertificateRows(rows *sql.Rows) ([]*models.StoredCertificate, error) {
	var certs []*models.StoredCertificate
	for rows.Next() {
		cert, err := scanOneCertificate(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan certificate: %w", err)
		}
		certs = append(certs, cert)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating certificate rows: %w", err)
	}

	return certs, nil
}

// DeleteCertificate deletes a certificate by UUID
func (s *sqlStore) DeleteCertificate(id string) error {
	query := `DELETE FROM certificates WHERE uuid = ? AND gateway_id = ?`

	result, err := s.exec(query, id, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to delete certificate: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rows == 0 {
		s.logger.Debug("Certificate not found for deletion", slog.String("uuid", id))
		return ErrNotFound
	}

	s.logger.Info("Certificate deleted", slog.String("uuid", id))

	return nil
}

// UpdateCertificate replaces an existing certificate's material. Name and
// usage are immutable.
func (s *sqlStore) UpdateCertificate(cert *models.StoredCertificate) error {
	query := `
		UPDATE certificates
		SET certificate = ?, subject = ?, issuer = ?, not_before = ?, not_after = ?,
		    cert_count = ?, private_key_ciphertext = ?, key_algorithm = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ?
	`

	result, err := s.exec(query,
		cert.Certificate,
		cert.Subject,
		cert.Issuer,
		cert.NotBefore,
		cert.NotAfter,
		cert.CertCount,
		nullableString(cert.PrivateKeyCiphertext),
		nullableString(cert.KeyAlgorithm),
		cert.UpdatedAt,
		cert.UUID,
		s.gatewayId,
	)
	if err != nil {
		return fmt.Errorf("failed to update certificate: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: id=%s", ErrNotFound, cert.UUID)
	}

	return nil
}

// API Key Storage Methods

// SaveAPIKey persists a new API key to the database or updates existing one
// if an API key with the same artifact_uuid and name already exists
func (s *sqlStore) SaveAPIKey(apiKey *models.APIKey) error {

	// Begin transaction to ensure atomicity
	tx, err := s.begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	// Ensure transaction is properly handled
	defer func() {
		if p := recover(); p != nil {
			s.rollbackTx(tx, "panic while saving API key")
			panic(p) // Re-throw panic after rollback
		}
	}()

	// First, check if an API key with the same artifact_uuid and name exists
	checkQuery := `SELECT uuid FROM api_keys WHERE artifact_uuid = ? AND name = ? AND gateway_id = ?`
	var existingUUID string
	err = tx.QueryRowQ(checkQuery, apiKey.ArtifactUUID, apiKey.Name, s.gatewayId).Scan(&existingUUID)

	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.rollbackTx(tx, "failed to check existing API key")
		return fmt.Errorf("failed to check existing API key: %w", err)
	}

	if errors.Is(err, sql.ErrNoRows) {
		// No existing record, insert new API key
		insertQuery := `
			INSERT INTO api_keys (
				uuid, gateway_id, name, api_key, masked_api_key, artifact_uuid, status,
				created_at, created_by, updated_at, expires_at,
				source, external_ref_id, issuer
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`

		_, err := tx.ExecQ(insertQuery,
			apiKey.UUID,
			s.gatewayId,
			apiKey.Name,
			apiKey.APIKey,
			apiKey.MaskedAPIKey,
			apiKey.ArtifactUUID,
			apiKey.Status,
			apiKey.CreatedAt,
			apiKey.CreatedBy,
			apiKey.UpdatedAt,
			apiKey.ExpiresAt,
			apiKey.Source,
			apiKey.ExternalRefId,
			apiKey.Issuer,
		)

		if err != nil {
			s.rollbackTx(tx, "failed to insert API key")
			// Check for unique constraint violation on api_key field
			if s.isUniqueViolation(err) {
				return fmt.Errorf("%w: API key value already exists", ErrConflict)
			}
			return fmt.Errorf("failed to insert API key: %w", err)
		}

	} else {
		// Existing record found, return conflict error that API Key name already exists
		s.rollbackTx(tx, "api key name already exists for API")
		s.logger.Error("API key name already exists for the API",
			slog.String("name", apiKey.Name),
			slog.String("artifact_uuid", apiKey.ArtifactUUID),
			slog.Any("error", ErrConflict))
		return fmt.Errorf("%w: API key name already exists for the API: %s", ErrConflict, apiKey.Name)
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	s.logger.Info("API key inserted successfully",
		slog.String("name", apiKey.Name),
		slog.String("created_by", apiKey.CreatedBy))

	return nil
}

// UpsertAPIKey inserts or conditionally updates an API key.
//
// The conflict target is the unique composite key (gateway_id, artifact_uuid, name).
// The DO UPDATE only fires when the stored updated_at is strictly older than the incoming one,
// so a racing WebSocket event that already wrote a newer record is never overwritten.
// source is preserved from the existing row when it is already set.
// external_ref_id falls back to the existing value when the incoming one is NULL.
func (s *sqlStore) UpsertAPIKey(apiKey *models.APIKey) error {
	// Portable upsert keyed on (gateway_id, artifact_uuid, name), guarded so a
	// racing event that already wrote a newer record is never overwritten.
	// On update: source/issuer keep the existing value when already set, and
	// external_ref_id falls back to the existing value when the incoming is NULL.
	_, err := s.upsert(s, upsertSpec{
		table: "api_keys",
		columns: []string{
			"uuid", "gateway_id", "name", "api_key", "masked_api_key", "artifact_uuid", "status",
			"created_at", "created_by", "updated_at", "expires_at",
			"source", "external_ref_id", "issuer",
		},
		insertValues: []interface{}{
			apiKey.UUID, s.gatewayId, apiKey.Name, apiKey.APIKey, apiKey.MaskedAPIKey, apiKey.ArtifactUUID, apiKey.Status,
			apiKey.CreatedAt, apiKey.CreatedBy, apiKey.UpdatedAt, apiKey.ExpiresAt,
			apiKey.Source, apiKey.ExternalRefId, apiKey.Issuer,
		},
		keyColumns: []string{"gateway_id", "artifact_uuid", "name"},
		keyValues:  []interface{}{s.gatewayId, apiKey.ArtifactUUID, apiKey.Name},
		setClauses: []string{
			"uuid = ?",
			"api_key = ?",
			"masked_api_key = ?",
			"status = ?",
			"updated_at = ?",
			"expires_at = ?",
			"source = CASE WHEN source != '' THEN source ELSE ? END",
			"external_ref_id = COALESCE(?, external_ref_id)",
			"issuer = CASE WHEN issuer != '' THEN issuer ELSE ? END",
		},
		setValues: []interface{}{
			apiKey.UUID, apiKey.APIKey, apiKey.MaskedAPIKey, apiKey.Status, apiKey.UpdatedAt, apiKey.ExpiresAt,
			apiKey.Source, apiKey.ExternalRefId, apiKey.Issuer,
		},
		guard:       "updated_at < ?",
		guardValues: []interface{}{apiKey.UpdatedAt},
	})
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: API key value already exists", ErrConflict)
		}
		return fmt.Errorf("failed to upsert API key: %w", err)
	}

	s.logger.Debug("API key upserted",
		slog.String("name", apiKey.Name),
		slog.String("artifact_uuid", apiKey.ArtifactUUID))

	return nil
}

// GetAPIKeyByID retrieves an API key by its UUID
func (s *sqlStore) GetAPIKeyByID(id string) (*models.APIKey, error) {
	query := `
		SELECT ak.uuid, ak.name, ak.api_key, ak.masked_api_key, ak.artifact_uuid, ak.status,
		       ak.created_at, ak.created_by, ak.updated_at, ak.expires_at, ak.source, ak.external_ref_id,
		       ak.issuer, app.application_uuid, app.application_name
		FROM api_keys ak
		LEFT JOIN application_api_keys aak
		  ON aak.api_key_id = ak.uuid AND aak.gateway_id = ak.gateway_id
		LEFT JOIN applications app
		  ON app.application_uuid = aak.application_uuid AND app.gateway_id = aak.gateway_id
		WHERE ak.uuid = ? AND ak.gateway_id = ?
	`

	var apiKey models.APIKey
	var expiresAt sql.NullTime
	var externalRefId sql.NullString
	var issuer sql.NullString
	var applicationID sql.NullString
	var applicationName sql.NullString

	err := s.queryRow(query, id, s.gatewayId).Scan(
		&apiKey.UUID,
		&apiKey.Name,
		&apiKey.APIKey,
		&apiKey.MaskedAPIKey,
		&apiKey.ArtifactUUID,
		&apiKey.Status,
		&apiKey.CreatedAt,
		&apiKey.CreatedBy,
		&apiKey.UpdatedAt,
		&expiresAt,
		&apiKey.Source,
		&externalRefId,
		&issuer,
		&applicationID,
		&applicationName,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: key not found", ErrNotFound)
		}
		return nil, fmt.Errorf("failed to query API key: %w", err)
	}

	if expiresAt.Valid {
		apiKey.ExpiresAt = &expiresAt.Time
	}
	if externalRefId.Valid {
		apiKey.ExternalRefId = &externalRefId.String
	}
	if issuer.Valid {
		apiKey.Issuer = &issuer.String
	}
	if applicationID.Valid {
		apiKey.ApplicationID = applicationID.String
	}
	if applicationName.Valid {
		apiKey.ApplicationName = applicationName.String
	}

	return &apiKey, nil
}

// GetAPIKeyByUUID retrieves an API key by its platform UUID
func (s *sqlStore) GetAPIKeyByUUID(uuid string) (*models.APIKey, error) {
	query := `
		SELECT uuid, name, api_key, masked_api_key, artifact_uuid, status,
		       created_at, created_by, updated_at, expires_at, source, external_ref_id,
		       issuer
		FROM api_keys
		WHERE uuid = ? AND gateway_id = ?
	`

	var apiKey models.APIKey
	var expiresAt sql.NullTime
	var externalRefId sql.NullString
	var issuer sql.NullString

	err := s.queryRow(query, uuid, s.gatewayId).Scan(
		&apiKey.UUID,
		&apiKey.Name,
		&apiKey.APIKey,
		&apiKey.MaskedAPIKey,
		&apiKey.ArtifactUUID,
		&apiKey.Status,
		&apiKey.CreatedAt,
		&apiKey.CreatedBy,
		&apiKey.UpdatedAt,
		&expiresAt,
		&apiKey.Source,
		&externalRefId,
		&issuer,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: key not found", ErrNotFound)
		}
		return nil, fmt.Errorf("failed to query API key by UUID: %w", err)
	}

	if expiresAt.Valid {
		apiKey.ExpiresAt = &expiresAt.Time
	}
	if externalRefId.Valid {
		apiKey.ExternalRefId = &externalRefId.String
	}
	if issuer.Valid {
		apiKey.Issuer = &issuer.String
	}

	return &apiKey, nil
}

// GetAPIKeyByKey retrieves an API key by its key value
func (s *sqlStore) GetAPIKeyByKey(key string) (*models.APIKey, error) {
	query := `
		SELECT uuid, name, api_key, masked_api_key, artifact_uuid, status,
		       created_at, created_by, updated_at, expires_at, source, external_ref_id,
		       issuer
		FROM api_keys
		WHERE api_key = ? AND gateway_id = ?
	`

	var apiKey models.APIKey
	var expiresAt sql.NullTime
	var externalRefId sql.NullString
	var issuer sql.NullString

	err := s.queryRow(query, key, s.gatewayId).Scan(
		&apiKey.UUID,
		&apiKey.Name,
		&apiKey.APIKey,
		&apiKey.MaskedAPIKey,
		&apiKey.ArtifactUUID,
		&apiKey.Status,
		&apiKey.CreatedAt,
		&apiKey.CreatedBy,
		&apiKey.UpdatedAt,
		&expiresAt,
		&apiKey.Source,
		&externalRefId,
		&issuer,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: key not found", ErrNotFound)
		}
		return nil, fmt.Errorf("failed to query API key: %w", err)
	}

	// Handle nullable fields
	if expiresAt.Valid {
		apiKey.ExpiresAt = &expiresAt.Time
	}
	if externalRefId.Valid {
		apiKey.ExternalRefId = &externalRefId.String
	}
	if issuer.Valid {
		apiKey.Issuer = &issuer.String
	}

	return &apiKey, nil
}

// GetAPIKeysByAPI retrieves all API keys for a specific API
func (s *sqlStore) GetAPIKeysByAPI(apiId string) ([]*models.APIKey, error) {
	query := `
		SELECT ak.uuid, ak.name, ak.api_key, ak.masked_api_key, ak.artifact_uuid, ak.status,
		       ak.created_at, ak.created_by, ak.updated_at, ak.expires_at, ak.source, ak.external_ref_id,
		       ak.issuer, app.application_uuid, app.application_name
		FROM api_keys ak
		LEFT JOIN application_api_keys aak
		  ON aak.api_key_id = ak.uuid AND aak.gateway_id = ak.gateway_id
		LEFT JOIN applications app
		  ON app.application_uuid = aak.application_uuid AND app.gateway_id = aak.gateway_id
		WHERE ak.artifact_uuid = ? AND ak.gateway_id = ?
		ORDER BY ak.created_at DESC
	`

	rows, err := s.query(query, apiId, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query API keys: %w", err)
	}
	defer rows.Close()

	return s.scanAPIKeyRows(rows)
}

// GetAPIKeysByApplicationUUID retrieves all active API keys mapped to a specific application UUID.
func (s *sqlStore) GetAPIKeysByApplicationUUID(applicationUUID string) ([]*models.APIKey, error) {
	query := `
		SELECT ak.uuid, ak.name, ak.api_key, ak.masked_api_key, ak.artifact_uuid, ak.status,
		       ak.created_at, ak.created_by, ak.updated_at, ak.expires_at, ak.source, ak.external_ref_id,
		       ak.issuer, app.application_uuid, app.application_name
		FROM api_keys ak
		INNER JOIN application_api_keys aak
		  ON aak.api_key_id = ak.uuid AND aak.gateway_id = ak.gateway_id
		INNER JOIN applications app
		  ON app.application_uuid = aak.application_uuid AND app.gateway_id = aak.gateway_id
		WHERE aak.application_uuid = ? AND ak.status = 'active' AND ak.gateway_id = ?
		ORDER BY ak.created_at DESC
	`

	rows, err := s.query(query, applicationUUID, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query API keys by application UUID: %w", err)
	}
	defer rows.Close()

	return s.scanAPIKeyRows(rows)
}

// GetAPIKeysByAPIAndName retrieves an API key by its artifact_uuid and name
func (s *sqlStore) GetAPIKeysByAPIAndName(apiId, name string) (*models.APIKey, error) {
	query := `
		SELECT uuid, name, api_key, masked_api_key, artifact_uuid, status,
		       created_at, created_by, updated_at, expires_at, source, external_ref_id,
		       issuer
		FROM api_keys
		WHERE artifact_uuid = ? AND name = ? AND gateway_id = ?
	`

	var apiKey models.APIKey
	var expiresAt sql.NullTime
	var externalRefId sql.NullString
	var issuer sql.NullString

	err := s.queryRow(query, apiId, name, s.gatewayId).Scan(
		&apiKey.UUID,
		&apiKey.Name,
		&apiKey.APIKey,
		&apiKey.MaskedAPIKey,
		&apiKey.ArtifactUUID,
		&apiKey.Status,
		&apiKey.CreatedAt,
		&apiKey.CreatedBy,
		&apiKey.UpdatedAt,
		&expiresAt,
		&apiKey.Source,
		&externalRefId,
		&issuer,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("failed to query API key by name: %w", err)
	}

	// Handle nullable fields
	if expiresAt.Valid {
		apiKey.ExpiresAt = &expiresAt.Time
	}
	if externalRefId.Valid {
		apiKey.ExternalRefId = &externalRefId.String
	}
	if issuer.Valid {
		apiKey.Issuer = &issuer.String
	}

	return &apiKey, nil
}

// UpdateAPIKey updates an existing API key
func (s *sqlStore) UpdateAPIKey(apiKey *models.APIKey) error {

	// Begin transaction to ensure atomicity
	tx, err := s.begin()
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	// Ensure transaction is properly handled
	defer func() {
		if p := recover(); p != nil {
			s.rollbackTx(tx, "panic while updating API key")
			panic(p) // Re-throw panic after rollback
		}
	}()

	updateQuery := `
			UPDATE api_keys
			SET api_key = ?, masked_api_key = ?, status = ?, created_by = ?, updated_at = ?, expires_at = ?,
			    source = ?, external_ref_id = ?
			WHERE artifact_uuid = ? AND name = ? AND gateway_id = ?
		`

	_, err = tx.ExecQ(updateQuery,
		apiKey.APIKey,
		apiKey.MaskedAPIKey,
		apiKey.Status,
		apiKey.CreatedBy,
		apiKey.UpdatedAt,
		apiKey.ExpiresAt,
		apiKey.Source,
		apiKey.ExternalRefId,
		apiKey.ArtifactUUID,
		apiKey.Name,
		s.gatewayId,
	)

	if err != nil {
		s.rollbackTx(tx, "failed to update API key")
		// Check for unique constraint violation on api_key field
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: API key value already exists", ErrConflict)
		}
		return fmt.Errorf("failed to update API key: %w", err)
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	s.logger.Info("API key updated successfully",
		slog.String("name", apiKey.Name),
		slog.String("artifact_uuid", apiKey.ArtifactUUID),
		slog.String("created_by", apiKey.CreatedBy))

	return nil
}

// DeleteAPIKey removes an API key by its key value
func (s *sqlStore) DeleteAPIKey(key string) error {
	query := `DELETE FROM api_keys WHERE api_key = ? AND gateway_id = ?`

	result, err := s.exec(query, key, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to delete API key: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("%w: API key not found", ErrNotFound)
	}

	s.logger.Info("API key deleted successfully", slog.String("key_prefix", key[:min(8, len(key))]+"***"))

	return nil
}

// RemoveAPIKeysAPI removes an API keys by artifact_uuid
func (s *sqlStore) RemoveAPIKeysAPI(apiId string) error {
	query := `DELETE FROM api_keys WHERE artifact_uuid = ? AND gateway_id = ?`

	_, err := s.exec(query, apiId, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to remove API keys for API: %w", err)
	}

	s.logger.Info("API keys removed successfully",
		slog.String("artifact_uuid", apiId))

	return nil
}

// RemoveAPIKeyAPIAndName removes an API key by its artifact_uuid and name
func (s *sqlStore) RemoveAPIKeyAPIAndName(apiId, name string) error {
	query := `DELETE FROM api_keys WHERE artifact_uuid = ? AND name = ? AND gateway_id = ?`

	result, err := s.exec(query, apiId, name, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to remove API key: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("%w: API key not found", ErrNotFound)
	}

	s.logger.Info("API key removed successfully",
		slog.String("artifact_uuid", apiId),
		slog.String("name", name))

	return nil
}

// ReplaceApplicationAPIKeyMappings atomically replaces all API key mappings for an application.
func (s *sqlStore) ReplaceApplicationAPIKeyMappings(application *models.StoredApplication, mappings []*models.ApplicationAPIKeyMapping) ([]string, error) {
	if application == nil || application.ApplicationUUID == "" || application.ApplicationID == "" || application.ApplicationName == "" || application.ApplicationType == "" {
		return nil, fmt.Errorf("invalid application payload")
	}

	tx, err := s.begin()
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}

	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()

	seen := make(map[string]struct{})
	incomingKeyIDs := make(map[string]struct{}, len(mappings))
	removedKeyIDs := make([]string, 0)
	now := time.Now()

	rows, err := tx.QueryQ(`
		SELECT api_key_id
		FROM application_api_keys
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, s.gatewayId)
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("failed to query existing application mappings: %w", err)
	}

	existingKeyIDs := make(map[string]struct{})
	for rows.Next() {
		var apiKeyID string
		if err = rows.Scan(&apiKeyID); err != nil {
			rows.Close()
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to scan existing application mapping: %w", err)
		}
		if apiKeyID == "" {
			continue
		}
		existingKeyIDs[apiKeyID] = struct{}{}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		_ = tx.Rollback()
		return nil, fmt.Errorf("failed to iterate existing application mappings: %w", err)
	}
	rows.Close()

	if _, err = s.upsert(tx, upsertSpec{
		table:        "applications",
		columns:      []string{"application_uuid", "gateway_id", "application_id", "application_name", "application_type", "created_at", "updated_at"},
		insertValues: []interface{}{application.ApplicationUUID, s.gatewayId, application.ApplicationID, application.ApplicationName, application.ApplicationType, now, now},
		keyColumns:   []string{"gateway_id", "application_uuid"},
		keyValues:    []interface{}{s.gatewayId, application.ApplicationUUID},
		setClauses:   []string{"application_id = ?", "application_name = ?", "application_type = ?", "updated_at = ?"},
		setValues:    []interface{}{application.ApplicationID, application.ApplicationName, application.ApplicationType, now},
	}); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("failed to upsert application metadata: %w", err)
	}

	if _, err = tx.ExecQ(`
		DELETE FROM application_api_keys
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, s.gatewayId); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("failed to clear application mappings: %w", err)
	}

	for _, mapping := range mappings {
		if mapping == nil {
			continue
		}
		if mapping.ApplicationUUID == "" || mapping.APIKeyID == "" {
			_ = tx.Rollback()
			return nil, fmt.Errorf("invalid application mapping payload")
		}
		if mapping.ApplicationUUID != application.ApplicationUUID {
			_ = tx.Rollback()
			return nil, fmt.Errorf("application mapping UUID mismatch")
		}

		composite := mapping.ApplicationUUID + ":" + mapping.APIKeyID
		if _, exists := seen[composite]; exists {
			continue
		}
		seen[composite] = struct{}{}
		incomingKeyIDs[mapping.APIKeyID] = struct{}{}

		if _, err = tx.ExecQ(`
			INSERT INTO application_api_keys (
				application_uuid, api_key_id, gateway_id, created_at, updated_at
			)
			VALUES (?, ?, ?, ?, ?)
		`, mapping.ApplicationUUID, mapping.APIKeyID, s.gatewayId, now, now); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to insert application mapping: %w", err)
		}
	}

	for apiKeyID := range existingKeyIDs {
		if _, exists := incomingKeyIDs[apiKeyID]; exists {
			continue
		}
		removedKeyIDs = append(removedKeyIDs, apiKeyID)
	}
	sort.Strings(removedKeyIDs)

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit application mapping transaction: %w", err)
	}

	return removedKeyIDs, nil
}

// Close closes the database connection
func (s *sqlStore) GetDB() *sql.DB {
	return s.db
}

func (s *sqlStore) Close() error {
	backend := s.backendName
	if backend == "" {
		backend = "SQL"
	}
	s.logger.Info("Closing storage", slog.String("backend", backend))
	// Cancel the lifecycle context first so any in-flight queries are
	// interrupted instead of blocking the underlying db.Close().
	if s.cancel != nil {
		s.cancel()
	}
	if s.lockDB != nil {
		_ = s.lockDB.Close()
	}
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("failed to close database: %w", err)
	}
	return nil
}

// GetAllAPIKeys retrieves all active API keys from the database.
func (s *sqlStore) GetAllAPIKeys() ([]*models.APIKey, error) {
	query := `
		SELECT ak.uuid, ak.name, ak.api_key, ak.masked_api_key, ak.artifact_uuid, ak.status,
		       ak.created_at, ak.created_by, ak.updated_at, ak.expires_at, ak.source, ak.external_ref_id,
		       ak.issuer, app.application_uuid, app.application_name
		FROM api_keys ak
		LEFT JOIN application_api_keys aak
		  ON aak.api_key_id = ak.uuid AND aak.gateway_id = ak.gateway_id
		LEFT JOIN applications app
		  ON app.application_uuid = aak.application_uuid AND app.gateway_id = aak.gateway_id
		WHERE ak.status = 'active' AND ak.gateway_id = ?
		ORDER BY ak.created_at DESC
	`

	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to query all API keys: %w", err)
	}
	defer rows.Close()

	return s.scanAPIKeyRows(rows)
}

// scanAPIKeyRows scans rows from a query that returns API key columns
func (s *sqlStore) scanAPIKeyRows(rows *sql.Rows) ([]*models.APIKey, error) {
	var apiKeys []*models.APIKey

	for rows.Next() {
		var apiKey models.APIKey
		var expiresAt sql.NullTime
		var externalRefId sql.NullString
		var issuer sql.NullString
		var applicationID sql.NullString
		var applicationName sql.NullString

		err := rows.Scan(
			&apiKey.UUID,
			&apiKey.Name,
			&apiKey.APIKey,
			&apiKey.MaskedAPIKey,
			&apiKey.ArtifactUUID,
			&apiKey.Status,
			&apiKey.CreatedAt,
			&apiKey.CreatedBy,
			&apiKey.UpdatedAt,
			&expiresAt,
			&apiKey.Source,
			&externalRefId,
			&issuer,
			&applicationID,
			&applicationName,
		)

		if err != nil {
			return nil, fmt.Errorf("failed to scan API key row: %w", err)
		}

		// Handle nullable fields
		if expiresAt.Valid {
			apiKey.ExpiresAt = &expiresAt.Time
		}
		if externalRefId.Valid {
			apiKey.ExternalRefId = &externalRefId.String
		}
		if issuer.Valid {
			apiKey.Issuer = &issuer.String
		}
		if applicationID.Valid {
			apiKey.ApplicationID = applicationID.String
		}
		if applicationName.Valid {
			apiKey.ApplicationName = applicationName.String
		}

		apiKeys = append(apiKeys, &apiKey)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating API key rows: %w", err)
	}

	return apiKeys, nil
}

// CountActiveAPIKeysByUserAndAPI counts active API keys for a specific user and API
func (s *sqlStore) CountActiveAPIKeysByUserAndAPI(apiId, userID string) (int, error) {
	query := `
		SELECT COUNT(*)
		FROM api_keys
		WHERE artifact_uuid = ? AND created_by = ? AND status = ? AND gateway_id = ?
	`

	var count int
	err := s.queryRow(query, apiId, userID, models.APIKeyStatusActive, s.gatewayId).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count active API keys for user %s and API %s: %w", userID, apiId, err)
	}

	return count, nil
}

// ========================================
// Subscription Plan Methods
// ========================================

// SaveSubscriptionPlan persists a new subscription plan.
func (s *sqlStore) SaveSubscriptionPlan(plan *models.SubscriptionPlan) error {
	if plan == nil {
		return fmt.Errorf("failed to insert subscription plan: nil plan")
	}
	plan.GatewayID = s.gatewayId
	now := time.Now()
	plan.CreatedAt = now
	plan.UpdatedAt = now
	conditions, err := conditionsColumn(plan.Conditions)
	if err != nil {
		return err
	}
	query := `
		INSERT INTO subscription_plans (uuid, gateway_id, plan_name, billing_plan, stop_on_quota_reach,
			throttle_limit_count, throttle_limit_unit, conditions, expiry_time, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	_, err = s.exec(query, plan.ID, s.gatewayId, plan.PlanName, plan.BillingPlan,
		plan.StopOnQuotaReach, plan.ThrottleLimitCount, plan.ThrottleLimitUnit, conditions,
		plan.ExpiryTime, string(plan.Status), plan.CreatedAt, plan.UpdatedAt)
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: subscription plan already exists", ErrConflict)
		}
		return fmt.Errorf("failed to insert subscription plan: %w", err)
	}
	return nil
}

// GetSubscriptionPlanByID retrieves a subscription plan by ID and gateway.
func (s *sqlStore) GetSubscriptionPlanByID(id, gatewayID string) (*models.SubscriptionPlan, error) {
	query := `
		SELECT uuid, gateway_id, plan_name, billing_plan, stop_on_quota_reach,
			throttle_limit_count, throttle_limit_unit, conditions, expiry_time, status, created_at, updated_at
		FROM subscription_plans
		WHERE uuid = ? AND gateway_id = ?
	`
	plan := &models.SubscriptionPlan{}
	var conditions []byte
	err := s.queryRow(query, id, s.gatewayId).Scan(
		&plan.ID, &plan.GatewayID, &plan.PlanName, &plan.BillingPlan,
		&plan.StopOnQuotaReach, &plan.ThrottleLimitCount, &plan.ThrottleLimitUnit, &conditions,
		&plan.ExpiryTime, &plan.Status, &plan.CreatedAt, &plan.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	s.setPlanConditions(plan, conditions)
	return plan, nil
}

// ListSubscriptionPlans returns all subscription plans for a gateway.
func (s *sqlStore) ListSubscriptionPlans(gatewayID string) ([]*models.SubscriptionPlan, error) {
	query := `
		SELECT uuid, gateway_id, plan_name, billing_plan, stop_on_quota_reach,
			throttle_limit_count, throttle_limit_unit, conditions, expiry_time, status, created_at, updated_at
		FROM subscription_plans
		WHERE gateway_id = ?
		ORDER BY created_at DESC
	`
	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		return nil, fmt.Errorf("failed to list subscription plans: %w", err)
	}
	defer rows.Close()
	var list []*models.SubscriptionPlan
	for rows.Next() {
		plan := &models.SubscriptionPlan{}
		var conditions []byte
		if err := rows.Scan(
			&plan.ID, &plan.GatewayID, &plan.PlanName, &plan.BillingPlan,
			&plan.StopOnQuotaReach, &plan.ThrottleLimitCount, &plan.ThrottleLimitUnit, &conditions,
			&plan.ExpiryTime, &plan.Status, &plan.CreatedAt, &plan.UpdatedAt,
		); err != nil {
			return nil, err
		}
		s.setPlanConditions(plan, conditions)
		list = append(list, plan)
	}
	return list, rows.Err()
}

// UpdateSubscriptionPlan updates an existing subscription plan.
func (s *sqlStore) UpdateSubscriptionPlan(plan *models.SubscriptionPlan) error {
	if plan == nil {
		return fmt.Errorf("failed to update subscription plan: nil plan")
	}
	plan.GatewayID = s.gatewayId
	plan.UpdatedAt = time.Now()
	conditions, err := conditionsColumn(plan.Conditions)
	if err != nil {
		return err
	}
	query := `
		UPDATE subscription_plans
		SET plan_name = ?, billing_plan = ?, stop_on_quota_reach = ?, throttle_limit_count = ?,
			throttle_limit_unit = ?, conditions = ?, expiry_time = ?, status = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ?
	`
	result, err := s.exec(query,
		plan.PlanName, plan.BillingPlan, plan.StopOnQuotaReach,
		plan.ThrottleLimitCount, plan.ThrottleLimitUnit, conditions, plan.ExpiryTime,
		string(plan.Status), plan.UpdatedAt,
		plan.ID, s.gatewayId,
	)
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: subscription plan name already exists", ErrConflict)
		}
		return fmt.Errorf("failed to update subscription plan: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected when updating subscription plan: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: subscription plan not found: %s", ErrNotFound, plan.ID)
	}
	return nil
}

// conditionsColumn encodes a plan's conditions for the conditions column, a binary column (BYTEA,
// BLOB, VARBINARY) like the budgets' configuration: NULL when the plan has none recorded (synced
// before conditions), else a JSON array as bytes.
//
// NULL is a nil []byte, not an untyped nil: SQL Server takes an untyped nil as an NVARCHAR NULL and
// refuses to convert it to VARBINARY(MAX).
func conditionsColumn(conditions []models.SubscriptionPlanCondition) ([]byte, error) {
	if conditions == nil {
		return []byte(nil), nil
	}
	data, err := json.Marshal(conditions)
	if err != nil {
		return nil, fmt.Errorf("failed to encode subscription plan conditions: %w", err)
	}
	return data, nil
}

// setPlanConditions sets a plan's conditions from its stored column. A column that can't be read
// leaves the plan held by its throttle fields, as on a gateway that predates conditions, and is
// logged: failing the read instead would stop the subscription snapshot (a subscription on a plan
// it can't find aborts it), and would drop the control plane's next update of the plan, the one
// that would repair it.
func (s *sqlStore) setPlanConditions(plan *models.SubscriptionPlan, column []byte) {
	conditions, err := parseConditionsColumn(column)
	if err != nil {
		s.logger.Error("Subscription plan has unreadable conditions; enforcing only its throttle limit",
			slog.String("plan_id", plan.ID), slog.Any("error", err))
		conditions = nil
	}
	plan.Conditions = conditions
}

// parseConditionsColumn decodes the conditions column; NULL (or empty) stays nil.
func parseConditionsColumn(column []byte) ([]models.SubscriptionPlanCondition, error) {
	// A driver may give an empty value back for a NULL written as a nil []byte.
	if len(column) == 0 {
		return nil, nil
	}
	conditions := []models.SubscriptionPlanCondition{}
	if err := json.Unmarshal(column, &conditions); err != nil {
		return nil, fmt.Errorf("unreadable conditions: %w", err)
	}
	return conditions, nil
}

// DeleteSubscriptionPlan removes a subscription plan by ID and gateway.
// It returns ErrConflict while any subscription still references the plan.
func (s *sqlStore) DeleteSubscriptionPlan(id, gatewayID string) error {
	query := `
		DELETE FROM subscription_plans
		WHERE uuid = ? AND gateway_id = ?
			AND NOT EXISTS (
				SELECT 1 FROM subscriptions WHERE gateway_id = ? AND subscription_plan_id = ?
			)
	`
	result, err := s.exec(query, id, s.gatewayId, s.gatewayId, id)
	if err != nil {
		return fmt.Errorf("failed to delete subscription plan: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected when deleting subscription plan: %w", err)
	}
	if rows == 0 {
		// Nothing was deleted: either the plan doesn't exist or a subscription still uses it.
		if _, err := s.GetSubscriptionPlanByID(id, ""); err != nil {
			return err
		}
		return fmt.Errorf("%w: subscription plan is in use by one or more subscriptions: %s", ErrConflict, id)
	}
	return nil
}

// DeleteSubscriptionPlansNotIn removes plans for this gateway whose IDs are not in the given set.
// Used for bulk-sync reconciliation when plans were deleted on the control plane during downtime.
func (s *sqlStore) DeleteSubscriptionPlansNotIn(ids []string) error {
	gatewayID := s.gatewayId
	if len(ids) == 0 {
		query := `DELETE FROM subscription_plans WHERE gateway_id = ?`
		_, err := s.exec(query, gatewayID)
		if err != nil {
			return fmt.Errorf("failed to delete subscription plans not in set: %w", err)
		}
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]interface{}, 0, len(ids)+1)
	args = append(args, gatewayID)
	for i := range ids {
		placeholders[i] = "?"
		args = append(args, ids[i])
	}
	query := fmt.Sprintf(`DELETE FROM subscription_plans WHERE gateway_id = ? AND uuid NOT IN (%s)`,
		strings.Join(placeholders, ","))
	_, err := s.exec(query, args...)
	if err != nil {
		return fmt.Errorf("failed to delete subscription plans not in set: %w", err)
	}
	return nil
}

// SaveSubscription persists a new subscription.
// Receives plain token from platform-api; encrypts and hashes before storage.
func (s *sqlStore) SaveSubscription(sub *models.Subscription) error {
	if sub == nil {
		return fmt.Errorf("failed to insert subscription: nil subscription")
	}
	sub.GatewayID = s.gatewayId
	plainToken := sub.SubscriptionToken
	if plainToken == "" {
		return fmt.Errorf("subscription token cannot be empty")
	}
	tokenHash := hashSubscriptionToken(plainToken)
	sub.SubscriptionTokenHash = tokenHash

	now := time.Now()
	sub.CreatedAt = now
	sub.UpdatedAt = now
	query := `
		INSERT INTO subscriptions (uuid, gateway_id, api_id, application_id, subscription_token_hash,
			subscription_plan_id, billing_customer_id, billing_subscription_id, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`
	_, err := s.exec(query, sub.ID, s.gatewayId, sub.APIID, sub.ApplicationID,
		tokenHash, sub.SubscriptionPlanID, sub.BillingCustomerID, sub.BillingSubscriptionID, string(sub.Status), sub.CreatedAt, sub.UpdatedAt)
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: subscription token already exists for this API", ErrConflict)
		}
		return fmt.Errorf("failed to insert subscription: %w", err)
	}
	return nil
}

// GetSubscriptionByID retrieves a subscription by ID and gateway.
// SubscriptionToken is not stored; use Platform-API to retrieve the original token.
func (s *sqlStore) GetSubscriptionByID(id, gatewayID string) (*models.Subscription, error) {
	query := `
		SELECT uuid, api_id, application_id, subscription_token_hash, subscription_plan_id,
			billing_customer_id, billing_subscription_id, gateway_id, status, created_at, updated_at
		FROM subscriptions
		WHERE uuid = ? AND gateway_id = ?
	`
	sub := &models.Subscription{}
	err := s.queryRow(query, id, s.gatewayId).Scan(
		&sub.ID, &sub.APIID, &sub.ApplicationID, &sub.SubscriptionTokenHash,
		&sub.SubscriptionPlanID, &sub.BillingCustomerID, &sub.BillingSubscriptionID,
		&sub.GatewayID, &sub.Status,
		&sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return sub, nil
}

// ListSubscriptionsByAPI returns subscriptions for an API with optional filters.
func (s *sqlStore) ListSubscriptionsByAPI(apiID, gatewayID string, applicationID *string, status *string) ([]*models.Subscription, error) {
	query := `
		SELECT uuid, api_id, application_id, subscription_token_hash, subscription_plan_id,
			billing_customer_id, billing_subscription_id, gateway_id, status, created_at, updated_at
		FROM subscriptions
		WHERE gateway_id = ?
	`
	args := []interface{}{s.gatewayId}
	if apiID != "" {
		query += ` AND api_id = ?`
		args = append(args, apiID)
	}
	if applicationID != nil && *applicationID != "" {
		query += ` AND application_id = ?`
		args = append(args, *applicationID)
	}
	if status != nil && *status != "" {
		query += ` AND status = ?`
		args = append(args, *status)
	}
	query += ` ORDER BY created_at DESC`
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list subscriptions: %w", err)
	}
	defer rows.Close()
	var list []*models.Subscription
	for rows.Next() {
		sub := &models.Subscription{}
		if err := rows.Scan(&sub.ID, &sub.APIID, &sub.ApplicationID, &sub.SubscriptionTokenHash,
			&sub.SubscriptionPlanID, &sub.BillingCustomerID, &sub.BillingSubscriptionID,
			&sub.GatewayID, &sub.Status, &sub.CreatedAt, &sub.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, sub)
	}
	return list, rows.Err()
}

// ListActiveSubscriptions returns all ACTIVE subscriptions for this gateway in one query.
func (s *sqlStore) ListActiveSubscriptions() ([]*models.Subscription, error) {
	query := `
		SELECT uuid, api_id, application_id, subscription_token_hash, subscription_plan_id,
			billing_customer_id, billing_subscription_id, gateway_id, status, created_at, updated_at
		FROM subscriptions
		WHERE gateway_id = ? AND status = ?
		ORDER BY created_at DESC
	`
	rows, err := s.query(query, s.gatewayId, string(models.SubscriptionStatusActive))
	if err != nil {
		return nil, fmt.Errorf("failed to list active subscriptions: %w", err)
	}
	defer rows.Close()
	var list []*models.Subscription
	for rows.Next() {
		sub := &models.Subscription{}
		if err := rows.Scan(&sub.ID, &sub.APIID, &sub.ApplicationID, &sub.SubscriptionTokenHash,
			&sub.SubscriptionPlanID, &sub.BillingCustomerID, &sub.BillingSubscriptionID,
			&sub.GatewayID, &sub.Status, &sub.CreatedAt, &sub.UpdatedAt); err != nil {
			return nil, err
		}
		list = append(list, sub)
	}
	return list, rows.Err()
}

// UpdateSubscription updates an existing subscription.
// Persists all mutable fields: application_id, subscription_token_hash, subscription_plan_id, status.
// If plainToken is set, hashes it; otherwise reuses existing SubscriptionTokenHash (for status-only updates from DB-loaded subs).
func (s *sqlStore) UpdateSubscription(sub *models.Subscription) error {
	if sub == nil {
		return fmt.Errorf("failed to update subscription: nil subscription")
	}
	sub.GatewayID = s.gatewayId
	sub.UpdatedAt = time.Now()
	plainToken := sub.SubscriptionToken
	tokenHash := sub.SubscriptionTokenHash
	if plainToken != "" {
		tokenHash = hashSubscriptionToken(plainToken)
	}
	if tokenHash == "" {
		return fmt.Errorf("subscription token hash cannot be empty")
	}
	sub.SubscriptionTokenHash = tokenHash

	query := `
		UPDATE subscriptions
		SET api_id = ?, application_id = ?, subscription_token_hash = ?,
			subscription_plan_id = ?, billing_customer_id = ?, billing_subscription_id = ?,
			status = ?, updated_at = ?
		WHERE uuid = ? AND gateway_id = ?
	`
	result, err := s.exec(query, sub.APIID, sub.ApplicationID, sub.SubscriptionTokenHash,
		sub.SubscriptionPlanID, sub.BillingCustomerID, sub.BillingSubscriptionID,
		string(sub.Status), sub.UpdatedAt, sub.ID, s.gatewayId)
	if err != nil {
		if s.isUniqueViolation(err) {
			return fmt.Errorf("%w: subscription token already exists for this API", ErrConflict)
		}
		return fmt.Errorf("failed to update subscription: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected when updating subscription: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: subscription not found: %s", ErrNotFound, sub.ID)
	}
	return nil
}

// DeleteSubscription removes a subscription by ID and gateway.
func (s *sqlStore) DeleteSubscription(id, gatewayID string) error {
	query := `DELETE FROM subscriptions WHERE uuid = ? AND gateway_id = ?`
	result, err := s.exec(query, id, s.gatewayId)
	if err != nil {
		return fmt.Errorf("failed to delete subscription: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected when deleting subscription: %w", err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: subscription not found: %s", ErrNotFound, id)
	}
	return nil
}

// DeleteSubscriptionsForAPINotIn removes subscriptions for the given API whose IDs are not in the set.
// Used for bulk-sync reconciliation when subscriptions were deleted on the control plane during downtime.
func (s *sqlStore) DeleteSubscriptionsForAPINotIn(apiID string, ids []string) error {
	gatewayID := s.gatewayId
	if apiID == "" {
		return fmt.Errorf("apiID is required for DeleteSubscriptionsForAPINotIn")
	}
	if len(ids) == 0 {
		query := `DELETE FROM subscriptions WHERE gateway_id = ? AND api_id = ?`
		_, err := s.exec(query, gatewayID, apiID)
		if err != nil {
			return fmt.Errorf("failed to delete subscriptions for API not in set: %w", err)
		}
		return nil
	}
	placeholders := make([]string, len(ids))
	args := make([]interface{}, 0, len(ids)+2)
	args = append(args, gatewayID, apiID)
	for i := range ids {
		placeholders[i] = "?"
		args = append(args, ids[i])
	}
	query := fmt.Sprintf(`DELETE FROM subscriptions WHERE gateway_id = ? AND api_id = ? AND uuid NOT IN (%s)`,
		strings.Join(placeholders, ","))
	_, err := s.exec(query, args...)
	if err != nil {
		return fmt.Errorf("failed to delete subscriptions for API not in set: %w", err)
	}
	return nil
}

// DeleteSubscriptionsOfRemovedArtifact removes the subscriptions keyed by apiID unless the artifact
// artifactUUID, or a local artifact whose ID is apiID, exists on this gateway. The second check keeps
// the subscriptions of another live artifact when apiID is the removed artifact's control-plane ID and
// that ID is also another artifact's local ID. The checks and the delete are one statement, so there is
// no gap between them: a same-ID redeployment committed first keeps its subscriptions, and
// subscriptions committed after the statement starts aren't seen by it.
func (s *sqlStore) DeleteSubscriptionsOfRemovedArtifact(apiID, artifactUUID string) error {
	if apiID == "" || artifactUUID == "" {
		return fmt.Errorf("apiID and artifactUUID are required for DeleteSubscriptionsOfRemovedArtifact")
	}
	query := `DELETE FROM subscriptions WHERE gateway_id = ? AND api_id = ?
		AND NOT EXISTS (SELECT 1 FROM artifacts WHERE uuid IN (?, ?) AND gateway_id = ?)`
	if _, err := s.exec(query, s.gatewayId, apiID, artifactUUID, apiID, s.gatewayId); err != nil {
		return fmt.Errorf("failed to delete the subscriptions of a removed artifact: %w", err)
	}
	return nil
}

// SaveSecret persists a new encrypted secret
func (s *sqlStore) SaveSecret(secret *models.Secret) error {
	startTime := time.Now()
	table := "secrets"

	query := `
	INSERT INTO secrets (gateway_id, handle, display_name, description, ciphertext, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	`

	now := time.Now().UTC()
	_, err := s.exec(query,
		s.gatewayId,
		secret.Handle,
		secret.DisplayName,
		secret.Description,
		secret.Ciphertext,
		now,
		now,
	)

	if err != nil {
		if s.isUniqueViolation(err) {
			metrics.DatabaseOperationsTotal.WithLabelValues("insert", table, "error").Inc()
			metrics.StorageErrorsTotal.WithLabelValues("insert", "conflict").Inc()
			return fmt.Errorf("%w: secret with id '%s' already exists", ErrConflict, secret.Handle)
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("insert", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("insert", "exec_error").Inc()
		s.logger.Error("Failed to save secret",
			slog.String("secret_handle", secret.Handle),
			slog.Any("error", err),
		)
		return fmt.Errorf("failed to save secret: %w", err)
	}

	// Reflect the persisted timestamps back onto the caller's struct so the
	// handler layer can surface them in the response without a round-trip read.
	secret.CreatedAt = now
	secret.UpdatedAt = now

	metrics.DatabaseOperationsTotal.WithLabelValues("insert", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("insert", table).Observe(time.Since(startTime).Seconds())

	s.logger.Debug("Secret saved successfully",
		slog.String("secret_handle", secret.Handle),
	)

	return nil
}

// GetSecrets retrieves metadata for all secrets (no ciphertext)
func (s *sqlStore) GetSecrets() ([]models.SecretMeta, error) {
	startTime := time.Now()
	table := "secrets"

	query := `SELECT handle, display_name, created_at, updated_at FROM secrets WHERE gateway_id = ? ORDER BY created_at DESC`

	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "query_error").Inc()
		return nil, fmt.Errorf("failed to query secrets: %w", err)
	}
	defer rows.Close()

	var secrets []models.SecretMeta
	for rows.Next() {
		var secret models.SecretMeta
		if err := rows.Scan(&secret.Handle, &secret.DisplayName, &secret.CreatedAt, &secret.UpdatedAt); err != nil {
			metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
			metrics.StorageErrorsTotal.WithLabelValues("read", "scan_error").Inc()
			return nil, fmt.Errorf("failed to scan secret meta: %w", err)
		}
		secrets = append(secrets, secret)
	}

	if err := rows.Err(); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "rows_error").Inc()
		return nil, fmt.Errorf("error iterating secrets: %w", err)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())

	s.logger.Debug("Secrets retrieved successfully",
		slog.Int("count", len(secrets)),
	)

	return secrets, nil
}

// GetSecret retrieves a secret by Handle
func (s *sqlStore) GetSecret(handle string) (*models.Secret, error) {
	startTime := time.Now()
	table := "secrets"

	query := `
	SELECT handle, display_name, description, ciphertext, created_at, updated_at
	FROM secrets
	WHERE gateway_id = ? AND handle = ?
	`

	var secret models.Secret
	err := s.queryRow(query, s.gatewayId, handle).Scan(
		&secret.Handle,
		&secret.DisplayName,
		&secret.Description,
		&secret.Ciphertext,
		&secret.CreatedAt,
		&secret.UpdatedAt,
	)

	if errors.Is(err, sql.ErrNoRows) {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "not_found").Inc()
		return nil, fmt.Errorf("%w: id=%s", ErrNotFound, handle)
	}

	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "query_error").Inc()
		s.logger.Error("Failed to get secret",
			slog.String("secret_handle", handle),
			slog.Any("error", err),
		)
		return nil, fmt.Errorf("failed to get secret: %w", err)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())

	s.logger.Debug("Secret retrieved successfully",
		slog.String("secret_handle", secret.Handle),
	)

	return &secret, nil
}

// UpdateSecret updates an existing secret and returns the updated model with timestamps
func (s *sqlStore) UpdateSecret(secret *models.Secret) (*models.Secret, error) {
	startTime := time.Now()
	table := "secrets"

	// Portable update-then-read (no RETURNING): UPDATE, confirm a row matched,
	// then SELECT the stored row to read back its timestamps. Both run in one
	// transaction so the row read back is exactly the one written here, rather
	// than a value a concurrent writer may have stored between the two statements.
	now := time.Now().UTC()

	tx, err := s.begin()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "exec_error").Inc()
		s.logger.Error("Failed to begin transaction to update secret",
			slog.String("secret_handle", secret.Handle),
			slog.Any("error", err),
		)
		return nil, fmt.Errorf("failed to update secret: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.ExecQ(`
		UPDATE secrets
		SET display_name = ?, description = ?, ciphertext = ?, updated_at = ?
		WHERE gateway_id = ? AND handle = ?
	`,
		secret.DisplayName,
		secret.Description,
		secret.Ciphertext,
		now,
		s.gatewayId,
		secret.Handle,
	)
	if err == nil {
		var n int64
		if n, err = res.RowsAffected(); err == nil && n == 0 {
			err = sql.ErrNoRows
		}
	}

	var updated models.Secret
	if err == nil {
		row := tx.QueryRowQ(`
			SELECT handle, display_name, description, ciphertext, created_at, updated_at
			FROM secrets WHERE gateway_id = ? AND handle = ?
		`, s.gatewayId, secret.Handle)
		err = row.Scan(&updated.Handle, &updated.DisplayName, &updated.Description, &updated.Ciphertext, &updated.CreatedAt, &updated.UpdatedAt)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
			metrics.StorageErrorsTotal.WithLabelValues("update", "not_found").Inc()
			return nil, fmt.Errorf("%w: id=%s", ErrNotFound, secret.Handle)
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "exec_error").Inc()
		s.logger.Error("Failed to update secret",
			slog.String("secret_handle", secret.Handle),
			slog.Any("error", err),
		)
		return nil, fmt.Errorf("failed to update secret: %w", err)
	}

	if err = tx.Commit(); err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("update", "exec_error").Inc()
		s.logger.Error("Failed to commit secret update",
			slog.String("secret_handle", secret.Handle),
			slog.Any("error", err),
		)
		return nil, fmt.Errorf("failed to update secret: %w", err)
	}
	committed = true

	metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("update", table).Observe(time.Since(startTime).Seconds())

	s.logger.Debug("Secret updated successfully",
		slog.String("secret_handle", secret.Handle),
	)

	return &updated, nil
}

// DeleteSecret permanently removes a secret
func (s *sqlStore) DeleteSecret(handle string) error {
	startTime := time.Now()
	table := "secrets"

	query := `DELETE FROM secrets WHERE gateway_id = ? AND handle = ?`

	result, err := s.exec(query, s.gatewayId, handle)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "exec_error").Inc()
		s.logger.Error("Failed to delete secret",
			slog.String("secret_handle", handle),
			slog.Any("error", err),
		)
		return fmt.Errorf("failed to delete secret: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "rows_affected_error").Inc()
		return fmt.Errorf("failed to check rows affected: %w", err)
	}

	if rowsAffected == 0 {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("delete", "not_found").Inc()
		return fmt.Errorf("%w: id=%s", ErrNotFound, handle)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("delete", table).Observe(time.Since(startTime).Seconds())

	s.logger.Debug("Secret deleted successfully",
		slog.String("secret_handle", handle),
	)

	return nil
}

// SecretExists checks if a secret with the given handle exists
func (s *sqlStore) SecretExists(handle string) (bool, error) {
	query := `SELECT CASE WHEN EXISTS(SELECT 1 FROM secrets WHERE gateway_id = ? AND handle = ?) THEN CAST(1 AS bit) ELSE CAST(0 AS bit) END`

	var exists bool
	err := s.queryRow(query, s.gatewayId, handle).Scan(&exists)
	if err != nil {
		s.logger.Error("Failed to check secret existence",
			slog.String("secret_handle", handle),
			slog.Any("error", err),
		)
		return false, fmt.Errorf("failed to check secret existence: %w", err)
	}

	return exists, nil
}

// ListAPIKeysForArtifactsNotIn returns uuid + artifact_uuid for keys that would be removed
// by DeleteAPIKeysForArtifactsNotIn. Call this before the delete to collect identifiers
// needed for publishing EventHub events.
//
// Only source='external' (control-plane-issued) keys are considered: this powers the CP
// bulk-sync reconciliation, whose whole premise is "delete whatever the control plane no
// longer reports for this artifact." A source='local' key was generated on the gateway
// itself and was never reported to (or known by) the control plane in the first place, so
// its absence from a CP fetch is expected, not a sign it was revoked — treating it as stale
// deleted every locally-generated key on the very next reconnect/restart.
func (s *sqlStore) ListAPIKeysForArtifactsNotIn(artifactUUIDs []string, keyUUIDs []string) ([]*models.APIKey, error) {
	if len(artifactUUIDs) == 0 {
		return nil, nil
	}
	artifactPlaceholders := make([]string, len(artifactUUIDs))
	args := make([]interface{}, 0, len(artifactUUIDs)+len(keyUUIDs)+1)
	args = append(args, s.gatewayId)
	for i, id := range artifactUUIDs {
		artifactPlaceholders[i] = "?"
		args = append(args, id)
	}
	var query string
	if len(keyUUIDs) == 0 {
		query = fmt.Sprintf(
			`SELECT uuid, artifact_uuid, name FROM api_keys WHERE gateway_id = ? AND artifact_uuid IN (%s) AND source = 'external'`,
			strings.Join(artifactPlaceholders, ","),
		)
	} else {
		keyPlaceholders := make([]string, len(keyUUIDs))
		for i, id := range keyUUIDs {
			keyPlaceholders[i] = "?"
			args = append(args, id)
		}
		query = fmt.Sprintf(
			`SELECT uuid, artifact_uuid, name FROM api_keys WHERE gateway_id = ? AND artifact_uuid IN (%s) AND uuid NOT IN (%s) AND source = 'external'`,
			strings.Join(artifactPlaceholders, ","),
			strings.Join(keyPlaceholders, ","),
		)
	}
	rows, err := s.query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list API keys for artifacts not in set: %w", err)
	}
	defer rows.Close()
	var keys []*models.APIKey
	for rows.Next() {
		k := &models.APIKey{}
		if err := rows.Scan(&k.UUID, &k.ArtifactUUID, &k.Name); err != nil {
			return nil, fmt.Errorf("failed to scan API key row: %w", err)
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// DeleteAPIKeysByUUIDs removes API keys by their UUIDs.
func (s *sqlStore) DeleteAPIKeysByUUIDs(uuids []string) error {
	if len(uuids) == 0 {
		return nil
	}
	placeholders := make([]string, len(uuids))
	args := make([]interface{}, 0, len(uuids)+1)
	args = append(args, s.gatewayId)
	for i, id := range uuids {
		placeholders[i] = "?"
		args = append(args, id)
	}
	query := fmt.Sprintf(`DELETE FROM api_keys WHERE gateway_id = ? AND uuid IN (%s)`,
		strings.Join(placeholders, ","))
	_, err := s.exec(query, args...)
	if err != nil {
		return fmt.Errorf("failed to delete API keys by UUIDs: %w", err)
	}
	return nil
}

// ============================================================
// Webhook Secret Methods
// ============================================================

// SaveWebhookSecret persists a new encrypted HMAC secret for a WebSub API.
func (s *sqlStore) SaveWebhookSecret(secret *models.WebhookSecret) error {
	startTime := time.Now()
	const table = "webhook_secrets"

	query := `
	INSERT INTO webhook_secrets (uuid, gateway_id, artifact_uuid, name, display_name, ciphertext, status, created_at, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`

	now := time.Now().UTC()
	_, err := s.exec(query,
		secret.UUID,
		s.gatewayId,
		secret.ArtifactUUID,
		secret.Name,
		secret.DisplayName,
		secret.Ciphertext,
		"active",
		now,
		now,
	)
	if err != nil {
		if s.isUniqueViolation(err) {
			metrics.DatabaseOperationsTotal.WithLabelValues("insert", table, "error").Inc()
			metrics.StorageErrorsTotal.WithLabelValues("insert", "conflict").Inc()
			return fmt.Errorf("%w: webhook secret '%s' already exists for artifact '%s'", ErrConflict, secret.Name, secret.ArtifactUUID)
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("insert", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("insert", "exec_error").Inc()
		return fmt.Errorf("failed to save webhook secret: %w", err)
	}

	secret.Status = "active"
	secret.CreatedAt = now
	secret.UpdatedAt = now

	metrics.DatabaseOperationsTotal.WithLabelValues("insert", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("insert", table).Observe(time.Since(startTime).Seconds())
	return nil
}

// GetWebhookSecretsByArtifact returns all active webhook secrets for an artifact.
func (s *sqlStore) GetWebhookSecretsByArtifact(artifactUUID string) ([]*models.WebhookSecret, error) {
	startTime := time.Now()
	const table = "webhook_secrets"

	query := `
	SELECT uuid, artifact_uuid, name, display_name, ciphertext, status, created_at, updated_at
	FROM webhook_secrets
	WHERE gateway_id = ? AND artifact_uuid = ? AND status = 'active'
	ORDER BY created_at DESC`

	rows, err := s.query(query, s.gatewayId, artifactUUID)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		metrics.StorageErrorsTotal.WithLabelValues("read", "query_error").Inc()
		return nil, fmt.Errorf("failed to query webhook secrets: %w", err)
	}
	defer rows.Close()

	var secrets []*models.WebhookSecret
	for rows.Next() {
		ws := &models.WebhookSecret{GatewayID: s.gatewayId}
		if err := rows.Scan(&ws.UUID, &ws.ArtifactUUID, &ws.Name, &ws.DisplayName, &ws.Ciphertext, &ws.Status, &ws.CreatedAt, &ws.UpdatedAt); err != nil {
			metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
			return nil, fmt.Errorf("failed to scan webhook secret: %w", err)
		}
		secrets = append(secrets, ws)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating webhook secrets: %w", err)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())
	return secrets, nil
}

// GetWebhookSecretByArtifactAndName retrieves a specific secret by artifact UUID + name.
func (s *sqlStore) GetWebhookSecretByArtifactAndName(artifactUUID, name string) (*models.WebhookSecret, error) {
	startTime := time.Now()
	const table = "webhook_secrets"

	query := `
	SELECT uuid, artifact_uuid, name, display_name, ciphertext, status, created_at, updated_at
	FROM webhook_secrets
	WHERE gateway_id = ? AND artifact_uuid = ? AND name = ?`

	ws := &models.WebhookSecret{GatewayID: s.gatewayId}
	err := s.queryRow(query, s.gatewayId, artifactUUID, name).Scan(
		&ws.UUID, &ws.ArtifactUUID, &ws.Name, &ws.DisplayName, &ws.Ciphertext, &ws.Status, &ws.CreatedAt, &ws.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		return nil, fmt.Errorf("failed to get webhook secret by artifact and name: %w", err)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())
	return ws, nil
}

// GetWebhookSecretByUUID retrieves a specific secret by its UUID.
func (s *sqlStore) GetWebhookSecretByUUID(uuid string) (*models.WebhookSecret, error) {
	startTime := time.Now()
	const table = "webhook_secrets"

	query := `
	SELECT uuid, artifact_uuid, name, display_name, ciphertext, status, created_at, updated_at
	FROM webhook_secrets
	WHERE gateway_id = ? AND uuid = ?`

	ws := &models.WebhookSecret{GatewayID: s.gatewayId}
	err := s.queryRow(query, s.gatewayId, uuid).Scan(
		&ws.UUID, &ws.ArtifactUUID, &ws.Name, &ws.DisplayName, &ws.Ciphertext, &ws.Status, &ws.CreatedAt, &ws.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		return nil, fmt.Errorf("failed to get webhook secret by UUID: %w", err)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())
	return ws, nil
}

// UpdateWebhookSecret replaces the ciphertext of an existing secret.
func (s *sqlStore) UpdateWebhookSecret(secret *models.WebhookSecret) error {
	startTime := time.Now()
	const table = "webhook_secrets"

	now := time.Now().UTC()
	query := `UPDATE webhook_secrets SET ciphertext = ?, display_name = ?, updated_at = ? WHERE gateway_id = ? AND artifact_uuid = ? AND name = ?`
	result, err := s.exec(query, secret.Ciphertext, secret.DisplayName, now, s.gatewayId, secret.ArtifactUUID, secret.Name)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "error").Inc()
		return fmt.Errorf("failed to update webhook secret: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	secret.UpdatedAt = now

	metrics.DatabaseOperationsTotal.WithLabelValues("update", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("update", table).Observe(time.Since(startTime).Seconds())
	return nil
}

// DeleteWebhookSecret permanently removes a secret identified by (artifactUUID, name).
func (s *sqlStore) DeleteWebhookSecret(artifactUUID, name string) error {
	startTime := time.Now()
	const table = "webhook_secrets"

	result, err := s.exec(
		`DELETE FROM webhook_secrets WHERE gateway_id = ? AND artifact_uuid = ? AND name = ?`,
		s.gatewayId, artifactUUID, name,
	)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "error").Inc()
		return fmt.Errorf("failed to delete webhook secret: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("delete", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("delete", table).Observe(time.Since(startTime).Seconds())
	return nil
}

// GetAllWebhookSecrets returns all active webhook secrets across all artifacts.
// Used on startup to bulk-load the in-memory plaintext store.
func (s *sqlStore) GetAllWebhookSecrets() ([]*models.WebhookSecret, error) {
	startTime := time.Now()
	const table = "webhook_secrets"

	query := `
	SELECT uuid, artifact_uuid, name, display_name, ciphertext, status, created_at, updated_at
	FROM webhook_secrets
	WHERE gateway_id = ? AND status = 'active'`

	rows, err := s.query(query, s.gatewayId)
	if err != nil {
		metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "error").Inc()
		return nil, fmt.Errorf("failed to query all webhook secrets: %w", err)
	}
	defer rows.Close()

	var secrets []*models.WebhookSecret
	for rows.Next() {
		ws := &models.WebhookSecret{GatewayID: s.gatewayId}
		if err := rows.Scan(&ws.UUID, &ws.ArtifactUUID, &ws.Name, &ws.DisplayName, &ws.Ciphertext, &ws.Status, &ws.CreatedAt, &ws.UpdatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan webhook secret: %w", err)
		}
		secrets = append(secrets, ws)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating webhook secrets: %w", err)
	}

	metrics.DatabaseOperationsTotal.WithLabelValues("read", table, "success").Inc()
	metrics.DatabaseOperationDurationSeconds.WithLabelValues("read", table).Observe(time.Since(startTime).Seconds())
	return secrets, nil
}

// primaryProviderID returns the provider id the proxy's FK target is taken
// from: the entry marked primary in the canonical `providers` list, or the
// legacy `provider` object. An unresolvable shape yields an empty id, which the
// caller's own lookup then reports.
func primaryProviderID(spec api.LLMProxyConfigData) string {
	primary, err := models.PrimaryLLMProxyAttachment(spec)
	if err != nil {
		return ""
	}
	return primary.Id
}
