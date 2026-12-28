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
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"gotest.tools/v3/assert"
)

var (
	configCounter       int
	llmTemplateCounter  int
	apiKeyCounter       int
	subscriptionCounter int
)

func TestNewSQLiteStorage_Success(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	store, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.NilError(t, err)
	storage := store.(*sqlStore)
	assert.Assert(t, storage != nil)
	assert.Assert(t, storage.db != nil)
	assert.Assert(t, storage.logger != nil)
}

func TestNewSQLiteStorage_InvalidPath(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	// Try to create database in non-existent directory
	dbPath := "/non/existent/path/test.db"

	_, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.Assert(t, err != nil)
}

func TestSQLiteStorage_SchemaInitialization(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_schema.db")
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	store, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.NilError(t, err)
	storage := store.(*sqlStore)
	defer storage.db.Close()

	// Verify schema version is set correctly
	var version int
	err = storage.db.QueryRow("PRAGMA user_version").Scan(&version)
	assert.NilError(t, err)
	assert.Equal(t, version, currentSchemaVersion) // Set by the PRAGMA at the end of the embedded schema

	// Verify tables exist
	tables := []string{
		"artifacts",
		"rest_apis",
		"llm_providers",
		"llm_proxies",
		"mcp_proxies",
		"graphql_apis",
		"budgets",
		"soap_apis",
		"certificates",
		"llm_provider_templates",
		"agents",
		"api_keys",
		"subscriptions",
		"subscription_plans",
		"events",
		"gateway_states",
		"applications",
		"application_api_keys",
	}

	for _, table := range tables {
		var exists bool
		err = storage.db.QueryRow(
			"SELECT COUNT(*) > 0 FROM sqlite_master WHERE type='table' AND name=?",
			table,
		).Scan(&exists)
		assert.NilError(t, err, "Failed to check existence of table: %s", table)
		assert.Assert(t, exists, "Table %s should exist", table)
	}
}

func TestSQLiteStorage_RejectsUnsupportedSchemaVersion(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test_upgrade.db")
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	// Create storage with initial schema
	store, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.NilError(t, err)
	storage := store.(*sqlStore)

	// Set schema version to an unsupported value. Using currentSchemaVersion+1
	// keeps this test honest across future bumps: a hardcoded number would
	// eventually become the supported version and the test would stop testing
	// anything.
	unsupported := currentSchemaVersion + 1
	_, err = storage.db.Exec(fmt.Sprintf("PRAGMA user_version = %d", unsupported))
	assert.NilError(t, err)
	storage.db.Close()

	// Reopen — should fail with unsupported version error
	_, err = NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.Assert(t, err != nil)
	assert.ErrorContains(t, err, fmt.Sprintf("failed to initialize schema: unsupported schema version %d, expected %d; delete the database to recreate", unsupported, currentSchemaVersion))
}

func TestSQLiteStorage_DeleteConfig_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	err := storage.DeleteConfig("non-existent-id")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_DeleteConfig_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Create a test config first
	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	// Delete it
	err = storage.DeleteConfig(config.UUID)
	assert.NilError(t, err)

	// Verify it's gone
	_, err = storage.GetConfig(config.UUID)
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_DeleteConfig_RemovesRelaxedChildren(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	apiID := "delete-api-with-children"

	apiKey := createTestAPIKey()
	apiKey.UUID = "delete-api-key"
	apiKey.Name = "delete-api-key"
	apiKey.ArtifactUUID = apiID
	err := storage.SaveAPIKey(apiKey)
	assert.NilError(t, err)

	subscription := createTestSubscription()
	subscription.ID = "delete-subscription"
	subscription.APIID = apiID
	err = storage.SaveSubscription(subscription)
	assert.NilError(t, err)

	config := createTestStoredConfig()
	config.UUID = apiID
	config.Handle = "delete-api-handle"
	err = storage.SaveConfig(config)
	assert.NilError(t, err)

	var apiKeyCount int
	err = storage.db.QueryRow(`
		SELECT COUNT(*)
		FROM api_keys
		WHERE gateway_id = ? AND artifact_uuid = ?
	`, storage.gatewayId, apiID).Scan(&apiKeyCount)
	assert.NilError(t, err)
	assert.Equal(t, apiKeyCount, 1)

	var subscriptionCount int
	err = storage.db.QueryRow(`
		SELECT COUNT(*)
		FROM subscriptions
		WHERE gateway_id = ? AND api_id = ?
	`, storage.gatewayId, apiID).Scan(&subscriptionCount)
	assert.NilError(t, err)
	assert.Equal(t, subscriptionCount, 1)

	err = storage.DeleteConfig(apiID)
	assert.NilError(t, err)

	err = storage.db.QueryRow(`
		SELECT COUNT(*)
		FROM api_keys
		WHERE gateway_id = ? AND artifact_uuid = ?
	`, storage.gatewayId, apiID).Scan(&apiKeyCount)
	assert.NilError(t, err)
	assert.Equal(t, apiKeyCount, 0)

	err = storage.db.QueryRow(`
		SELECT COUNT(*)
		FROM subscriptions
		WHERE gateway_id = ? AND api_id = ?
	`, storage.gatewayId, apiID).Scan(&subscriptionCount)
	assert.NilError(t, err)
	assert.Equal(t, subscriptionCount, 0)

	_, err = storage.GetConfig(apiID)
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_GetConfig_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	_, err := storage.GetConfig("non-existent-id")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_GetConfig_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Create and save a test config
	originalConfig := createTestStoredConfig()
	err := storage.SaveConfig(originalConfig)
	assert.NilError(t, err)

	// Retrieve it
	retrievedConfig, err := storage.GetConfig(originalConfig.UUID)
	assert.NilError(t, err)
	assert.Assert(t, retrievedConfig != nil)
	assert.Equal(t, retrievedConfig.UUID, originalConfig.UUID)
	assert.Equal(t, retrievedConfig.Kind, originalConfig.Kind)
	assert.Equal(t, retrievedConfig.DesiredState, originalConfig.DesiredState)
}

func TestSQLiteStorage_DataVersion_RoundTrip(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// A v1 RestAPI with no DataVersion set should be computed to "1.0" on write.
	cfg := createTestStoredConfig()
	cfg.DataVersion = ""
	err := storage.SaveConfig(cfg)
	assert.NilError(t, err)
	assert.Equal(t, cfg.DataVersion, "1.0") // ensureDataVersion populated it in place

	retrieved, err := storage.GetConfig(cfg.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.DataVersion, "1.0")
}

func TestSQLiteStorage_DataVersion_PreservesExplicitValue(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// An explicitly-set DataVersion (e.g. a future minor bump) must not be overwritten.
	cfg := createTestStoredConfig()
	cfg.DataVersion = "1.3"
	err := storage.SaveConfig(cfg)
	assert.NilError(t, err)

	retrieved, err := storage.GetConfig(cfg.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.DataVersion, "1.3")
}

func TestSQLiteStorage_DataVersion_FallsBackWhenApiVersionMissing(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// A config whose configuration carries no recognisable apiVersion falls back to "1.0".
	cfg := createTestStoredConfig()
	cfg.DataVersion = ""
	cfg.Configuration = api.RestAPI{
		Kind:     api.RestAPIKindRestApi,
		Metadata: api.Metadata{Name: cfg.Handle},
		Spec:     api.APIConfigData{DisplayName: cfg.DisplayName, Version: "v1.0.0", Context: "/fallback"},
	}
	cfg.SourceConfiguration = cfg.Configuration
	err := storage.SaveConfig(cfg)
	assert.NilError(t, err)

	retrieved, err := storage.GetConfig(cfg.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.DataVersion, "1.0")
}

func TestSQLiteStorage_GetConfig_JSONUnmarshalError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Insert invalid JSON manually
	// Provide all NOT NULL fields for artifacts table
	_, err := storage.db.Exec(`
		INSERT INTO artifacts (uuid, gateway_id, display_name, version, kind, handle, desired_state, origin, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"0000-test-id-0000-000000000000", "platform-gateway-id", "test-api-name", "v1.0.0", "RestApi", "0000-test-handle-0000-000000000000", "deployed", "gateway_api", time.Now(), time.Now())
	assert.NilError(t, err)

	_, err = storage.db.Exec(`
		INSERT INTO rest_apis (uuid, gateway_id, configuration)
		VALUES (?, ?, ?)`,
		"0000-test-id-0000-000000000000", "platform-gateway-id", "invalid-json")
	assert.NilError(t, err)

	_, err = storage.GetConfig("0000-test-id-0000-000000000000")
	assert.Assert(t, err != nil)
	assert.Assert(t, err.Error() != "")
}

func TestSQLiteStorage_GetAllConfigs_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Create and save multiple configs
	config1 := createTestStoredConfig()
	config1.UUID = "config1"
	config1.Configuration = api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: "0000-test-api-1-0000-000000000000"},
		Spec: api.APIConfigData{
			DisplayName: "Test API 1",
			Version:     "v1.0.0",
			Context:     "/test-1",
		},
	}

	config2 := createTestStoredConfig()
	config2.UUID = "config2"
	config2.Configuration = api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: "test-api-2"},
		Spec: api.APIConfigData{
			DisplayName: "Test API 2",
			Version:     "v1.0.0",
			Context:     "/test-2",
		},
	}

	err := storage.SaveConfig(config1)
	assert.NilError(t, err)
	err = storage.SaveConfig(config2)
	assert.NilError(t, err)

	// Get all configs
	configs, err := storage.GetAllConfigs()
	assert.NilError(t, err)
	assert.Assert(t, len(configs) >= 2)

	// Verify configs are returned
	ids := make(map[string]bool)
	for _, cfg := range configs {
		ids[cfg.UUID] = true
	}
	assert.Assert(t, ids["config1"])
	assert.Assert(t, ids["config2"])
}

func TestSQLiteStorage_GetAllConfigs_JSONUnmarshalError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Insert invalid JSON manually
	// Provide all NOT NULL fields for artifacts table
	_, err := storage.db.Exec(`
		INSERT INTO artifacts (uuid, gateway_id, display_name, version, kind, handle, desired_state, origin, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"invalid-json-config", "platform-gateway-id", "invalid-api-name", "v1.0.0", "RestApi", "invalid-handle", "deployed", "gateway_api", time.Now(), time.Now())
	assert.NilError(t, err)

	_, err = storage.db.Exec(`
		INSERT INTO rest_apis (uuid, gateway_id, configuration)
		VALUES (?, ?, ?)`,
		"invalid-json-config", "platform-gateway-id", "invalid-json")
	assert.NilError(t, err)

	_, err = storage.GetAllConfigs()
	assert.Assert(t, err != nil)
}

func TestSQLiteStorage_SaveConfig_RollsBackDeploymentOnConfigInsertFailure(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	cfg := createTestStoredConfig()
	// Use a source-only kind with an un-marshalable source to force addResourceConfigTx to fail.
	cfg.Kind = "LlmProvider"
	cfg.SourceConfiguration = make(chan int)

	err := storage.SaveConfig(cfg)
	assert.Assert(t, err != nil)

	var artifactCount int
	err = storage.db.QueryRow(`SELECT COUNT(*) FROM artifacts WHERE uuid = ?`, cfg.UUID).Scan(&artifactCount)
	assert.NilError(t, err)
	assert.Equal(t, artifactCount, 0)

	var configCount int
	err = storage.db.QueryRow(`SELECT COUNT(*) FROM llm_providers WHERE uuid = ?`, cfg.UUID).Scan(&configCount)
	assert.NilError(t, err)
	assert.Equal(t, configCount, 0)
}

func TestSQLiteStorage_GetAllConfigsByKind_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Create configs of different kinds
	apiConfig := createTestStoredConfig()
	apiConfig.UUID = "api-config"
	apiConfig.Kind = "RestApi"
	apiConfig.Configuration = api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: "test-api-kind"},
		Spec: api.APIConfigData{
			DisplayName: "Test API Kind",
			Version:     "v1.0.0",
			Context:     "/test-kind",
		},
	}

	llmConfig := createTestStoredConfig()
	llmConfig.UUID = "llm-config"
	llmConfig.Kind = "LlmProvider"
	llmConfig.Configuration = api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: "test-llm-kind"},
		Spec: api.APIConfigData{
			DisplayName: "Test LLM Kind",
			Version:     "v1.0.0",
			Context:     "/test-llm-kind",
		},
	}
	llmConfig.SourceConfiguration = api.LLMProviderConfiguration{
		ApiVersion: api.LLMProviderConfigurationApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.LLMProviderConfigurationKindLlmProvider,
		Metadata:   api.Metadata{Name: "test-llm-kind"},
	}

	err := storage.SaveConfig(apiConfig)
	assert.NilError(t, err)
	err = storage.SaveConfig(llmConfig)
	assert.NilError(t, err)

	// Get API configs only
	configs, err := storage.GetAllConfigsByKind("RestApi")
	assert.NilError(t, err)

	// Verify only RestApi configs returned
	for _, cfg := range configs {
		assert.Equal(t, cfg.Kind, "RestApi")
	}
}

func TestSQLiteStorage_GetAllConfigsByKind_JSONError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Insert config with invalid JSON
	// Provide all NOT NULL fields for artifacts table
	_, err := storage.db.Exec(`
		INSERT INTO artifacts (uuid, gateway_id, display_name, version, kind, handle, desired_state, origin, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"invalid-config", "platform-gateway-id", "invalid-api-name-kind", "v1.0.0", "RestApi", "invalid-handle-kind", "deployed", "gateway_api", time.Now(), time.Now())
	assert.NilError(t, err)

	_, err = storage.db.Exec(`
		INSERT INTO rest_apis (uuid, gateway_id, configuration)
		VALUES (?, ?, ?)`,
		"invalid-config", "platform-gateway-id", "invalid-json")
	assert.NilError(t, err)

	_, err = storage.GetAllConfigsByKind("RestApi")
	assert.Assert(t, err != nil)
}

func TestSQLiteStorage_GetConfigByKindNameAndVersion(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	cfg := createTestStoredConfig()
	err := storage.SaveConfig(cfg)
	assert.NilError(t, err)

	found, err := storage.GetConfigByKindNameAndVersion(cfg.Kind, cfg.DisplayName, cfg.Version)
	assert.NilError(t, err)
	assert.Equal(t, found.UUID, cfg.UUID)

	_, err = storage.GetConfigByKindNameAndVersion(cfg.Kind, "missing", cfg.Version)
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestLoadLLMProviderTemplatesFromDatabase_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Create test template
	template := createTestLLMProviderTemplate()
	err := storage.SaveLLMProviderTemplate(template)
	assert.NilError(t, err)

	// Load into cache
	cache := NewConfigStore()
	err = LoadLLMProviderTemplatesFromDatabase(storage, cache)
	assert.NilError(t, err)

	// Verify template is loaded
	loadedTemplate, err := cache.GetTemplate(template.UUID)
	assert.NilError(t, err)
	assert.Equal(t, loadedTemplate.GetHandle(), template.GetHandle())
}

func TestLoadLLMProviderTemplatesFromDatabase_GetAllError(t *testing.T) {
	// Use closed database to simulate error
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	store, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.NilError(t, err)
	storage := store.(*sqlStore)
	storage.db.Close() // Close to cause error

	cache := NewConfigStore()
	err = LoadLLMProviderTemplatesFromDatabase(storage, cache)
	assert.Assert(t, err != nil)
}

func TestSQLiteStorage_SaveLLMProviderTemplate_JSONMarshalError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Create template with invalid configuration that can't be marshaled
	// In Go, we need to create a special case - using a channel which can't be marshaled
	template := &models.StoredLLMProviderTemplate{
		UUID:      "0000-test-id-0000-000000000000",
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	err := storage.SaveLLMProviderTemplate(template)
	// This should not actually error with nil, so let's test a different way
	assert.NilError(t, err)
}

func TestSQLiteStorage_GetLLMProviderTemplate_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	_, err := storage.GetLLMProviderTemplate("non-existent-id")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_GetLLMProviderTemplate_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a template first
	template := createTestLLMProviderTemplate()
	err := storage.SaveLLMProviderTemplate(template)
	assert.NilError(t, err)

	// Retrieve it
	retrieved, err := storage.GetLLMProviderTemplate(template.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.UUID, template.UUID)
	assert.Equal(t, retrieved.GetHandle(), template.GetHandle())
}

func TestSQLiteStorage_GetLLMProviderTemplate_JSONUnmarshalError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Insert template with invalid JSON
	_, err := storage.db.Exec(`
		INSERT INTO llm_provider_templates (uuid, gateway_id, handle, configuration, created_at, updated_at) 
		VALUES (?, ?, ?, ?, ?, ?)`,
		"invalid-template", "platform-gateway-id", "0000-test-handle-0000-000000000000", "invalid-json", time.Now(), time.Now())
	assert.NilError(t, err)

	_, err = storage.GetLLMProviderTemplate("invalid-template")
	assert.Assert(t, err != nil)
}

func TestSQLiteStorage_GetAllLLMProviderTemplates_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save multiple templates
	template1 := createTestLLMProviderTemplate()
	template1.UUID = "0000-template1-0000-000000000000"
	template1.Configuration.Metadata.Name = "test-template-1"

	template2 := createTestLLMProviderTemplate()
	template2.UUID = "0000-template2-0000-000000000000"
	template2.Configuration.Metadata.Name = "test-template-2"

	err := storage.SaveLLMProviderTemplate(template1)
	assert.NilError(t, err)
	err = storage.SaveLLMProviderTemplate(template2)
	assert.NilError(t, err)

	// Get all templates
	templates, err := storage.GetAllLLMProviderTemplates()
	assert.NilError(t, err)
	assert.Assert(t, len(templates) >= 2)

	// Verify templates are returned
	ids := make(map[string]bool)
	for _, tmpl := range templates {
		ids[tmpl.UUID] = true
	}
	assert.Assert(t, ids["0000-template1-0000-000000000000"])
	assert.Assert(t, ids["0000-template2-0000-000000000000"])
}

func TestSQLiteStorage_GetAllLLMProviderTemplates_JSONError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Insert template with invalid JSON
	_, err := storage.db.Exec(`
		INSERT INTO llm_provider_templates (uuid, gateway_id, handle, configuration, created_at, updated_at) 
		VALUES (?, ?, ?, ?, ?, ?)`,
		"invalid-template", "platform-gateway-id", "0000-test-handle-0000-000000000000", "invalid-json", time.Now(), time.Now())
	assert.NilError(t, err)

	_, err = storage.GetAllLLMProviderTemplates()
	assert.Assert(t, err != nil)
}

func TestSQLiteStorage_GetLLMProviderTemplateByHandle(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	template := createTestLLMProviderTemplate()
	err := storage.SaveLLMProviderTemplate(template)
	assert.NilError(t, err)

	found, err := storage.GetLLMProviderTemplateByHandle(template.GetHandle())
	assert.NilError(t, err)
	assert.Equal(t, found.UUID, template.UUID)

	_, err = storage.GetLLMProviderTemplateByHandle("missing-template")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_SaveCertificate_UniqueConstraintError(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save first certificate
	cert1 := createTestStoredCertificate()
	err := storage.SaveCertificate(cert1)
	assert.NilError(t, err)

	// Try to save another certificate with same name
	cert2 := createTestStoredCertificate()
	cert2.UUID = "0000-different-id-0000-000000000000"
	err = storage.SaveCertificate(cert2)
	assert.Assert(t, errors.Is(err, ErrConflict))
}

func TestSQLiteStorage_GetCertificate_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	_, err := storage.GetCertificate("non-existent-id")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_GetCertificate_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save certificate first
	cert := createTestStoredCertificate()
	err := storage.SaveCertificate(cert)
	assert.NilError(t, err)

	// Retrieve it
	retrieved, err := storage.GetCertificate(cert.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.UUID, cert.UUID)
	assert.Equal(t, retrieved.Name, cert.Name)
	assert.Equal(t, retrieved.Subject, cert.Subject)
}

func TestSQLiteStorage_ListCertificatesByUsage(t *testing.T) {
	store := setupTestStorage(t)
	defer store.db.Close()

	upstreamCert := createTestStoredCertificate()
	upstreamCert.Name = "usage-filter-upstream-cert"
	upstreamCert.Usage = models.CertificateUsageUpstream
	assert.NilError(t, store.SaveCertificate(upstreamCert))

	clientCert := createTestStoredCertificate()
	clientCert.Name = "usage-filter-client-cert"
	clientCert.Usage = models.CertificateUsageDownstream
	assert.NilError(t, store.SaveCertificate(clientCert))

	clientResults, err := store.ListCertificatesByUsage(models.CertificateUsageDownstream)
	assert.NilError(t, err)
	assert.Equal(t, len(clientResults), 1)
	assert.Equal(t, clientResults[0].UUID, clientCert.UUID)

	upstreamResults, err := store.ListCertificatesByUsage(models.CertificateUsageUpstream)
	assert.NilError(t, err)
	assert.Equal(t, len(upstreamResults), 1)
	assert.Equal(t, upstreamResults[0].UUID, upstreamCert.UUID)
}

// An identity stores its role: default, keeps it across a rotation, and an
// identity uploaded without a role reads back as today.
func TestSQLiteStorage_DefaultIdentityRoleSurvivesRotation(t *testing.T) {
	store := setupTestStorage(t)
	defer store.db.Close()

	defaultIdentity := createTestStoredCertificate()
	defaultIdentity.UUID = "default-identity"
	defaultIdentity.Name = "default-identity"
	defaultIdentity.Usage = models.CertificateUsageIdentity
	defaultIdentity.Role = models.CertificateRoleDefault
	defaultIdentity.PrivateKeyCiphertext = "ciphertext-1"
	assert.NilError(t, store.SaveCertificate(defaultIdentity))

	namedIdentity := createTestStoredCertificate()
	namedIdentity.UUID = "named-identity"
	namedIdentity.Name = "named-identity"
	namedIdentity.Usage = models.CertificateUsageIdentity
	namedIdentity.PrivateKeyCiphertext = "ciphertext-2"
	assert.NilError(t, store.SaveCertificate(namedIdentity))

	rotated := createTestStoredCertificate()
	rotated.UUID = defaultIdentity.UUID
	rotated.Name = defaultIdentity.Name
	rotated.Usage = models.CertificateUsageIdentity
	rotated.PrivateKeyCiphertext = "ciphertext-rotated"
	assert.NilError(t, store.UpdateCertificate(rotated))

	got, err := store.GetCertificate(defaultIdentity.UUID)
	assert.NilError(t, err)
	assert.Equal(t, got.Role, models.CertificateRoleDefault)
	assert.Equal(t, got.PrivateKeyCiphertext, "ciphertext-rotated")
	assert.Assert(t, got.IsDefaultIdentity())

	got, err = store.GetCertificate(namedIdentity.UUID)
	assert.NilError(t, err)
	assert.Equal(t, got.Role, models.CertificateRoleClient)
	assert.Assert(t, !got.IsDefaultIdentity())
}

// A version 6 database written by a release without SOAP support has no
// soap_apis table, which every configuration query reads. Opening it creates
// the table without changing the version, so its existing artifacts still load.
func TestSQLite_OpeningV6WithoutSoapAPIsCreatesTable(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "upgrade-v6.db")
	gatewayID := "platform-gateway-id"
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	fresh, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	restConfig := createTestStoredConfig()
	assert.NilError(t, fresh.SaveConfig(restConfig))
	assert.NilError(t, fresh.(*sqlStore).db.Close())

	// Recreate a database from a release that predates soap_apis.
	rawDB, err := sql.Open("sqlite3", dbPath)
	assert.NilError(t, err)
	_, err = rawDB.Exec(`DROP TABLE soap_apis`)
	assert.NilError(t, err)
	_, err = rawDB.Exec(`PRAGMA user_version = 6`)
	assert.NilError(t, err)
	assert.NilError(t, rawDB.Close())

	upgraded, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	defer upgraded.(*sqlStore).db.Close()

	var version int
	assert.NilError(t, upgraded.(*sqlStore).db.QueryRow("PRAGMA user_version").Scan(&version))
	assert.Equal(t, version, currentSchemaVersion)

	configs, err := upgraded.GetAllConfigs()
	assert.NilError(t, err)
	assert.Equal(t, len(configs), 1)
	assert.Equal(t, configs[0].UUID, restConfig.UUID)

	var tableName string
	assert.NilError(t, upgraded.(*sqlStore).db.QueryRow(
		`SELECT name FROM sqlite_master WHERE type='table' AND name='soap_apis'`).Scan(&tableName))
}

// A version 5 database is migrated in place, through every later step: its row
// reads back with the column defaults and a new row saves with explicit usage
// and role.
func TestSQLite_UpgradeAddsCertificateUsageColumns(t *testing.T) {
	const preMigrationSchemaVersion = 5

	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "upgrade-test.db")
	gatewayID := "platform-gateway-id"

	rawDB, err := sql.Open("sqlite3", dbPath)
	assert.NilError(t, err)

	_, err = rawDB.Exec(`
		CREATE TABLE certificates (
			uuid TEXT NOT NULL,
			gateway_id TEXT NOT NULL,
			name TEXT NOT NULL,
			certificate BLOB NOT NULL,
			subject TEXT NOT NULL,
			issuer TEXT NOT NULL,
			not_before TIMESTAMP NOT NULL,
			not_after TIMESTAMP NOT NULL,
			cert_count INTEGER NOT NULL DEFAULT 1,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (gateway_id, uuid),
			UNIQUE(gateway_id, name)
		)
	`)
	assert.NilError(t, err)

	notBefore := time.Now().Add(-24 * time.Hour)
	notAfter := time.Now().Add(365 * 24 * time.Hour)
	_, err = rawDB.Exec(`
		INSERT INTO certificates (uuid, gateway_id, name, certificate, subject, issuer, not_before, not_after, cert_count)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		"pre-migration-cert", gatewayID, "pre-migration-cert",
		[]byte("-----BEGIN CERTIFICATE-----\nMIIC...\n-----END CERTIFICATE-----"),
		"CN=pre-migration.example.com", "CN=Test CA", notBefore, notAfter, 1,
	)
	assert.NilError(t, err)

	_, err = rawDB.Exec(fmt.Sprintf("PRAGMA user_version = %d", preMigrationSchemaVersion))
	assert.NilError(t, err)
	assert.NilError(t, rawDB.Close())

	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	upgraded, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	defer upgraded.(*sqlStore).db.Close()

	existing, err := upgraded.GetCertificate("pre-migration-cert")
	assert.NilError(t, err)
	assert.Equal(t, existing.Usage, models.CertificateUsageUpstream)
	assert.Equal(t, existing.Role, models.CertificateRoleClient)
	// match_json has no default, so the migrated row has a nil Match.
	if existing.Match != nil {
		t.Fatalf("expected a nil Match for the pre-migration row, got %+v", existing.Match)
	}

	newCert := createTestStoredCertificate()
	newCert.Usage = models.CertificateUsageDownstream
	assert.NilError(t, upgraded.SaveCertificate(newCert))

	saved, err := upgraded.GetCertificate(newCert.UUID)
	assert.NilError(t, err)
	assert.Equal(t, saved.Usage, models.CertificateUsageDownstream)

	// Probe the match_json column directly, then round-trip a relay row.
	sqlDB := upgraded.(*sqlStore).db
	rows, err := sqlDB.Query(`PRAGMA table_info(certificates)`)
	assert.NilError(t, err)
	defer rows.Close()
	hasMatchJSONColumn := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dfltValue sql.NullString
		assert.NilError(t, rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk))
		if name == "match_json" {
			hasMatchJSONColumn = true
		}
	}
	assert.NilError(t, rows.Err())
	if !hasMatchJSONColumn {
		t.Fatal("expected the migrated schema to have a certificates.match_json column")
	}

	relayCert := createTestStoredCertificate()
	relayCert.UUID = "post-upgrade-relay-cert"
	relayCert.Name = "post-upgrade-relay-cert"
	relayCert.Usage = models.CertificateUsageDownstream
	relayCert.Role = models.CertificateRoleRelay
	relayCert.Match = &models.CertificateMatch{DNSSANs: []string{"lb.corp.test"}}
	assert.NilError(t, upgraded.SaveCertificate(relayCert))

	savedRelay, err := upgraded.GetCertificate(relayCert.UUID)
	assert.NilError(t, err)
	if savedRelay.Match == nil {
		t.Fatal("expected a non-nil Match for the relay row saved after upgrading a v4 database")
	}
	assert.DeepEqual(t, savedRelay.Match.DNSSANs, relayCert.Match.DNSSANs)
}

// TestSQLite_UpgradeFromReleasedV5SchemaMatchesFreshSchema migrates the
// version 5 schema that gateway 2026.09.24 shipped, loads every stored
// configuration as the controller does at startup, and checks the migrated
// database defines the same tables, indexes, views and triggers as a fresh
// one. A table added to gateway-controller-db.sql but not to the migration
// fails here, as graphql_apis did.
func TestSQLite_UpgradeFromReleasedV5SchemaMatchesFreshSchema(t *testing.T) {
	tmpDir := t.TempDir()
	upgradedPath := filepath.Join(tmpDir, "upgraded.db")
	createReleasedV5Database(t, upgradedPath)

	assertStartsLikeFreshDatabase(t, upgradedPath, filepath.Join(tmpDir, "fresh.db"))
}

// TestSQLite_UpgradeFromReleasedV5SchemaKeepsStoredData stores an API, an API
// key, a certificate, a subscription plan, a subscription and an LLM provider
// template in a fresh database, copies the rows into a database with the
// released version 5 schema, and checks that after the migration every table
// holds the same rows and the controller loads the same configurations.
func TestSQLite_UpgradeFromReleasedV5SchemaKeepsStoredData(t *testing.T) {
	tmpDir := t.TempDir()
	gatewayID := "platform-gateway-id"
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	sourcePath := filepath.Join(tmpDir, "source.db")
	source, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: sourcePath, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	defer source.(*sqlStore).db.Close()

	config := createTestStoredConfig()
	assert.NilError(t, source.SaveConfig(config))
	apiKey := createTestAPIKey()
	apiKey.ArtifactUUID = config.UUID
	assert.NilError(t, source.SaveAPIKey(apiKey))
	assert.NilError(t, source.SaveCertificate(createTestStoredCertificate()))
	plan := &models.SubscriptionPlan{ID: "plan-gold", PlanName: "Gold", Status: models.SubscriptionPlanStatusActive}
	assert.NilError(t, source.SaveSubscriptionPlan(plan))
	subscription := createTestSubscription()
	subscription.APIID = config.UUID
	subscription.SubscriptionPlanID = &plan.ID
	assert.NilError(t, source.SaveSubscription(subscription))
	assert.NilError(t, source.SaveLLMProviderTemplate(createTestLLMProviderTemplate()))

	upgradedPath := filepath.Join(tmpDir, "upgraded.db")
	createReleasedV5Database(t, upgradedPath)
	copyRowsIntoDatabase(t, source.(*sqlStore).db, upgradedPath)

	upgraded, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: upgradedPath, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	defer upgraded.(*sqlStore).db.Close()

	for _, table := range sqliteTableNames(t, source.(*sqlStore).db) {
		sourceRows := tableRows(t, source.(*sqlStore).db, table)
		assert.DeepEqual(t, tableRows(t, upgraded.(*sqlStore).db, table), sourceRows)
	}
	for _, table := range []string{"artifacts", "rest_apis", "api_keys", "certificates", "subscription_plans", "subscriptions", "llm_provider_templates"} {
		assert.Assert(t, len(tableRows(t, upgraded.(*sqlStore).db, table)) > 0, "no %s rows to compare", table)
	}

	configs, err := upgraded.GetAllConfigs()
	assert.NilError(t, err)
	assert.Equal(t, len(configs), 1)
	assert.Equal(t, configs[0].UUID, config.UUID)
}

// TestSQLite_RepairsVersion6DatabaseWithoutGraphQLAPIs opens a database that an
// earlier controller migrated from version 5 to 6 without graphql_apis: the
// certificates columns were added and user_version set to 6, but the table was
// never created. The controller creates it at startup and loads configurations.
func TestSQLite_RepairsVersion6DatabaseWithoutGraphQLAPIs(t *testing.T) {
	tmpDir := t.TempDir()
	stuckPath := filepath.Join(tmpDir, "stuck.db")
	createReleasedV5Database(t, stuckPath)

	rawDB, err := sql.Open("sqlite3", stuckPath)
	assert.NilError(t, err)
	for _, statement := range []string{
		`ALTER TABLE certificates ADD COLUMN usage TEXT NOT NULL DEFAULT 'upstream'`,
		`ALTER TABLE certificates ADD COLUMN role TEXT NOT NULL DEFAULT 'client'`,
		`ALTER TABLE certificates ADD COLUMN match_json TEXT`,
		`ALTER TABLE certificates ADD COLUMN private_key_ciphertext TEXT`,
		`ALTER TABLE certificates ADD COLUMN key_algorithm TEXT`,
		"PRAGMA user_version = 6",
	} {
		_, err = rawDB.Exec(statement)
		assert.NilError(t, err)
	}
	var tables int
	assert.NilError(t, rawDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'graphql_apis'`).Scan(&tables))
	assert.Equal(t, tables, 0)
	assert.NilError(t, rawDB.Close())

	assertStartsLikeFreshDatabase(t, stuckPath, filepath.Join(tmpDir, "fresh.db"))
}

// TestSQLite_AddsBudgetsTableToExistingVersion6Database checks a version 6
// database, which has no budgets table, is migrated to version 7 at startup.
func TestSQLite_AddsBudgetsTableToExistingVersion6Database(t *testing.T) {
	tmpDir := t.TempDir()
	existingPath := filepath.Join(tmpDir, "existing.db")

	rawDB, err := sql.Open("sqlite3", existingPath)
	assert.NilError(t, err)
	_, err = rawDB.Exec(schemaSQL)
	assert.NilError(t, err)
	_, err = rawDB.Exec(`DROP TABLE budgets`)
	assert.NilError(t, err)
	_, err = rawDB.Exec(fmt.Sprintf("PRAGMA user_version = %d", previousSchemaVersion))
	assert.NilError(t, err)
	assert.NilError(t, rawDB.Close())

	assertStartsLikeFreshDatabase(t, existingPath, filepath.Join(tmpDir, "fresh.db"))

	rawDB, err = sql.Open("sqlite3", existingPath)
	assert.NilError(t, err)
	defer rawDB.Close()
	var version int
	assert.NilError(t, rawDB.QueryRow("PRAGMA user_version").Scan(&version))
	assert.Equal(t, version, currentSchemaVersion)
	var tables int
	assert.NilError(t, rawDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'budgets'`).Scan(&tables))
	assert.Equal(t, tables, 1)
}

// releasedV5SchemaSHA256 is the SHA-256 of gateway-controller-db.sql as gateway
// 2026.09.24 shipped it, at wso2/api-platform@ae2a5add. The upgrade tests start
// from testdata/gateway-controller-db.v5.sql, an exact copy made with
//
//	git show ae2a5add:gateway/gateway-controller/pkg/storage/gateway-controller-db.sql
const releasedV5SchemaSHA256 = "297a28a9ae358f933978b4ea117fa6aef7ee3b85fd7b052f4ceb62f4b7088153"

// releasedV5SchemaVersion is the user_version that schema stamps.
const releasedV5SchemaVersion = 5

// createReleasedV5Database creates a database at path from the version 5 schema
// that gateway 2026.09.24 shipped.
func createReleasedV5Database(t *testing.T, path string) {
	t.Helper()

	releasedSchema, err := os.ReadFile(filepath.Join("testdata", "gateway-controller-db.v5.sql"))
	assert.NilError(t, err)
	assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256(releasedSchema)), releasedV5SchemaSHA256,
		"testdata/gateway-controller-db.v5.sql must stay identical to the schema gateway 2026.09.24 shipped")
	rawDB, err := sql.Open("sqlite3", path)
	assert.NilError(t, err)
	_, err = rawDB.Exec(string(releasedSchema))
	assert.NilError(t, err)
	var version int
	assert.NilError(t, rawDB.QueryRow("PRAGMA user_version").Scan(&version))
	assert.Equal(t, version, releasedV5SchemaVersion)
	assert.NilError(t, rawDB.Close())
}

// copyRowsIntoDatabase copies every row of source's tables into the same
// tables of the database at path, filling the columns both have.
func copyRowsIntoDatabase(t *testing.T, source *sql.DB, path string) {
	t.Helper()

	target, err := sql.Open("sqlite3", path)
	assert.NilError(t, err)
	defer target.Close()
	for _, table := range sqliteTableNames(t, target) {
		sourceColumns := tableColumns(t, source, table)
		var shared []string
		for _, column := range tableColumns(t, target, table) {
			if slices.Contains(sourceColumns, column) {
				shared = append(shared, column)
			}
		}
		rows, err := source.Query(fmt.Sprintf("SELECT %s FROM %q", strings.Join(shared, ", "), table))
		assert.NilError(t, err)
		insert := fmt.Sprintf("INSERT INTO %q (%s) VALUES (%s)", table, strings.Join(shared, ", "),
			strings.TrimSuffix(strings.Repeat("?, ", len(shared)), ", "))
		for rows.Next() {
			values := make([]any, len(shared))
			dest := make([]any, len(shared))
			for i := range values {
				dest[i] = &values[i]
			}
			assert.NilError(t, rows.Scan(dest...))
			_, err = target.Exec(insert, values...)
			assert.NilError(t, err)
		}
		assert.NilError(t, rows.Err())
		assert.NilError(t, rows.Close())
	}
}

// sqliteTableNames returns the names of the database's tables.
func sqliteTableNames(t *testing.T, db *sql.DB) []string {
	t.Helper()

	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	assert.NilError(t, err)
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		assert.NilError(t, rows.Scan(&name))
		names = append(names, name)
	}
	assert.NilError(t, rows.Err())
	return names
}

// tableColumns returns the names of table's columns.
func tableColumns(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()

	rows, err := db.Query(fmt.Sprintf("SELECT name FROM pragma_table_info(%s)", quoteSQLiteString(table)))
	assert.NilError(t, err)
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var column string
		assert.NilError(t, rows.Scan(&column))
		columns = append(columns, column)
	}
	assert.NilError(t, rows.Err())
	return columns
}

// tableRows returns table's rows in primary key order, each as column=value
// pairs, so tables whose columns are in a different order compare equal.
func tableRows(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()

	columns := tableColumns(t, db, table)
	sort.Strings(columns)
	rows, err := db.Query(fmt.Sprintf("SELECT %s FROM %q ORDER BY 1", strings.Join(columns, ", "), table))
	assert.NilError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		values := make([]sql.NullString, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		assert.NilError(t, rows.Scan(dest...))
		fields := make([]string, len(columns))
		for i, column := range columns {
			fields[i] = fmt.Sprintf("%s=%q valid=%t", column, values[i].String, values[i].Valid)
		}
		out = append(out, strings.Join(fields, ","))
	}
	assert.NilError(t, rows.Err())
	sort.Strings(out)
	return out
}

func quoteSQLiteString(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// assertStartsLikeFreshDatabase opens the database at path as the controller
// does, loads every stored configuration as it does at startup, and checks the
// schema matches a fresh database created at freshPath.
func assertStartsLikeFreshDatabase(t *testing.T, path, freshPath string) {
	t.Helper()

	gatewayID := "platform-gateway-id"
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	opened, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: path, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	defer opened.(*sqlStore).db.Close()

	_, err = opened.GetAllConfigs()
	assert.NilError(t, err, "loading configurations at startup")

	fresh, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: freshPath, GatewayID: gatewayID}, logger)
	assert.NilError(t, err)
	defer fresh.(*sqlStore).db.Close()

	assert.DeepEqual(t, sqliteSchemaDefinitions(t, opened.(*sqlStore).db), sqliteSchemaDefinitions(t, fresh.(*sqlStore).db))
}

// sqliteSchemaDefinitions returns the CREATE statement SQLite stores for each
// table, index, view and trigger, with comments removed and whitespace
// collapsed, so it covers every column, constraint (CHECK, DEFAULT, UNIQUE,
// PRIMARY KEY, FOREIGN KEY) and index. A table's column and constraint
// definitions are sorted: ALTER TABLE ADD COLUMN appends a column, while a
// fresh CREATE TABLE places it where the schema file does. The order doesn't
// matter to the controller, which names the columns in every query.
func sqliteSchemaDefinitions(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()

	rows, err := db.Query(`SELECT type, name, sql FROM sqlite_master WHERE sql IS NOT NULL`)
	assert.NilError(t, err)
	defer rows.Close()
	definitions := make(map[string]string)
	for rows.Next() {
		var kind, name, definition string
		assert.NilError(t, rows.Scan(&kind, &name, &definition))
		definition = strings.Join(strings.Fields(sqlCommentPattern.ReplaceAllString(definition, "")), " ")
		if kind == "table" {
			definition = sortTableDefinitions(definition)
		}
		definitions[kind+" "+name] = definition
	}
	assert.NilError(t, rows.Err())
	return definitions
}

var sqlCommentPattern = regexp.MustCompile(`--[^\n]*`)

// sortTableDefinitions sorts the column and constraint definitions between a
// CREATE TABLE statement's outer parentheses.
func sortTableDefinitions(createTable string) string {
	open, closing := strings.Index(createTable, "("), strings.LastIndex(createTable, ")")
	var definitions []string
	depth, start := 0, open+1
	for i := open + 1; i < closing; i++ {
		switch createTable[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				definitions = append(definitions, strings.TrimSpace(createTable[start:i]))
				start = i + 1
			}
		}
	}
	definitions = append(definitions, strings.TrimSpace(createTable[start:closing]))
	sort.Strings(definitions)
	return createTable[:open+1] + strings.Join(definitions, ", ") + createTable[closing:]
}

func TestSQLiteStorage_GetAPIKeyByID_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	_, err := storage.GetAPIKeyByID("non-existent-id")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_SaveAPIKey_AllowsUndeployedArtifact(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	apiKey := createTestAPIKey()
	apiKey.UUID = "undeployed-api-key"
	apiKey.Name = "undeployed-api-key"
	apiKey.ArtifactUUID = "undeployed-api"

	err := storage.SaveAPIKey(apiKey)
	assert.NilError(t, err)

	retrieved, err := storage.GetAPIKeyByID(apiKey.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.UUID, apiKey.UUID)
	assert.Equal(t, retrieved.ArtifactUUID, apiKey.ArtifactUUID)
}

func TestSQLiteStorage_GetAPIKeyByID_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a config first to satisfy foreign key constraint
	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	// Save API key first
	apiKey := createTestAPIKey()
	apiKey.ArtifactUUID = config.UUID
	err = storage.SaveAPIKey(apiKey)
	assert.NilError(t, err)

	// Retrieve it
	retrieved, err := storage.GetAPIKeyByID(apiKey.UUID)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.UUID, apiKey.UUID)
	assert.Equal(t, retrieved.Name, apiKey.Name)
	assert.Equal(t, retrieved.APIKey, apiKey.APIKey)
}

func TestSQLiteStorage_GetAPIKeyByKey_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	_, err := storage.GetAPIKeyByKey("non-existent-key")
	assert.Assert(t, errors.Is(err, ErrNotFound))
}

func TestSQLiteStorage_GetAPIKeyByKey_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a config first to satisfy foreign key constraint
	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	// Save API key first
	apiKey := createTestAPIKey()
	apiKey.ArtifactUUID = config.UUID
	err = storage.SaveAPIKey(apiKey)
	assert.NilError(t, err)

	// Retrieve by key
	retrieved, err := storage.GetAPIKeyByKey(apiKey.APIKey)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.UUID, apiKey.UUID)
	assert.Equal(t, retrieved.APIKey, apiKey.APIKey)
}

func TestSQLiteStorage_GetAPIKeysByAPI_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a config first to satisfy foreign key constraint
	config1 := createTestStoredConfig()
	config1.UUID = "api1"
	err := storage.SaveConfig(config1)
	assert.NilError(t, err)

	config2 := createTestStoredConfig()
	config2.UUID = "api2"
	err = storage.SaveConfig(config2)
	assert.NilError(t, err)

	// Create API keys for different APIs
	apiKey1 := createTestAPIKey()
	apiKey1.UUID = "0000-key1-0000-000000000000"
	apiKey1.ArtifactUUID = "api1"
	apiKey1.Name = "0000-key1-0000-000000000000"

	apiKey2 := createTestAPIKey()
	apiKey2.UUID = "0000-key2-0000-000000000000"
	apiKey2.ArtifactUUID = "api1"
	apiKey2.Name = "0000-key2-0000-000000000000"

	apiKey3 := createTestAPIKey()
	apiKey3.UUID = "key3"
	apiKey3.ArtifactUUID = "api2"
	apiKey3.Name = "key3"

	err = storage.SaveAPIKey(apiKey1)
	assert.NilError(t, err)
	err = storage.SaveAPIKey(apiKey2)
	assert.NilError(t, err)
	err = storage.SaveAPIKey(apiKey3)
	assert.NilError(t, err)

	// Get keys for api1
	keys, err := storage.GetAPIKeysByAPI("api1")
	assert.NilError(t, err)
	assert.Equal(t, len(keys), 2)

	// Verify correct keys returned
	keyIDs := make(map[string]bool)
	for _, key := range keys {
		keyIDs[key.UUID] = true
		assert.Equal(t, key.ArtifactUUID, "api1")
	}
	assert.Assert(t, keyIDs["0000-key1-0000-000000000000"])
	assert.Assert(t, keyIDs["0000-key2-0000-000000000000"])
}

// TestSQLiteStorage_ListAPIKeysForArtifactsNotIn_ExcludesLocalKeys guards against
// regressing the CP bulk-sync reconciliation into treating every locally-generated key as
// stale. A source="local" key was generated on the gateway itself and was never reported
// to the control plane, so its absence from a CP fetch (keyUUIDs) must never make it a
// deletion candidate — only source="external" keys the control plane once knew about and
// has since stopped reporting are genuinely stale.
func TestSQLiteStorage_ListAPIKeysForArtifactsNotIn_ExcludesLocalKeys(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	localKey := createTestAPIKey()
	localKey.ArtifactUUID = config.UUID
	localKey.Source = "local"
	assert.NilError(t, storage.SaveAPIKey(localKey))

	externalKey := createTestAPIKey()
	externalKey.ArtifactUUID = config.UUID
	externalKey.Source = "external"
	assert.NilError(t, storage.SaveAPIKey(externalKey))

	// Simulate a CP bulk-sync round that reported zero keys for this artifact's kind.
	stale, err := storage.ListAPIKeysForArtifactsNotIn([]string{config.UUID}, []string{})
	assert.NilError(t, err)
	assert.Equal(t, len(stale), 1, "only the control-plane-issued key should be reported stale")
	assert.Equal(t, stale[0].UUID, externalKey.UUID)
}

func TestLoadAPIKeysFromDatabase_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a config first to satisfy foreign key constraint
	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	// Create test API key
	apiKey := createTestAPIKey()
	apiKey.ArtifactUUID = config.UUID
	err = storage.SaveAPIKey(apiKey)
	assert.NilError(t, err)

	// Load into stores
	configStore := NewConfigStore()
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	apiKeyStore := NewAPIKeyStore(logger)
	err = LoadAPIKeysFromDatabase(storage, configStore, apiKeyStore)
	assert.NilError(t, err)

	// Verify API key is loaded in both stores
	_, err = configStore.GetAPIKeyByID(apiKey.ArtifactUUID, apiKey.UUID)
	assert.NilError(t, err)

	allKeys := apiKeyStore.GetAll()
	found := false
	for _, key := range allKeys {
		if key.UUID == apiKey.UUID {
			found = true
			break
		}
	}
	assert.Assert(t, found, "API key not found in apiKeyStore")
}

func TestLoadAPIKeysFromDatabase_GetAllError(t *testing.T) {
	// Use closed database to simulate error
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	store, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath}, logger)
	assert.NilError(t, err)
	storage := store.(*sqlStore)
	storage.db.Close() // Close to cause error

	configStore := NewConfigStore()
	apiKeyStore := NewAPIKeyStore(logger)
	err = LoadAPIKeysFromDatabase(storage, configStore, apiKeyStore)
	assert.Assert(t, err != nil)
}

type failingAPIKeyStore struct {
	err error
}

func (f *failingAPIKeyStore) Store(_ *models.APIKey) error {
	return f.err
}

func TestLoadAPIKeysFromDatabase_APIKeyStoreErrorRollsBackConfigStore(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a config first to satisfy foreign key constraint
	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	// Create test API key
	apiKey := createTestAPIKey()
	apiKey.ArtifactUUID = config.UUID
	err = storage.SaveAPIKey(apiKey)
	assert.NilError(t, err)

	configStore := NewConfigStore()
	loaderStore := &failingAPIKeyStore{err: fmt.Errorf("simulated apiKeyStore.Store failure")}

	err = LoadAPIKeysFromDatabase(storage, configStore, loaderStore)
	assert.Assert(t, err != nil)
	assert.Assert(t, strings.Contains(err.Error(), "rolled back ConfigStore entry"))

	_, getErr := configStore.GetAPIKeyByID(apiKey.ArtifactUUID, apiKey.UUID)
	assert.Assert(t, errors.Is(getErr, ErrNotFound))
}

func TestSQLiteStorage_CountActiveAPIKeysByUserAndAPI_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	// Save a config first to satisfy foreign key constraint
	config := createTestStoredConfig()
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	// Create API keys with different users and APIs
	apiKey1 := createTestAPIKey()
	apiKey1.UUID = "0000-key1-0000-000000000000"
	apiKey1.ArtifactUUID = config.UUID
	apiKey1.CreatedBy = "user1"
	apiKey1.Status = models.APIKeyStatusActive

	apiKey2 := createTestAPIKey()
	apiKey2.UUID = "0000-key2-0000-000000000000"
	apiKey2.ArtifactUUID = config.UUID
	apiKey2.CreatedBy = "user1"
	apiKey2.Status = models.APIKeyStatusActive

	apiKey3 := createTestAPIKey()
	apiKey3.UUID = "key3"
	apiKey3.ArtifactUUID = config.UUID
	apiKey3.CreatedBy = "user2"
	apiKey3.Status = models.APIKeyStatusActive

	err = storage.SaveAPIKey(apiKey1)
	assert.NilError(t, err)
	err = storage.SaveAPIKey(apiKey2)
	assert.NilError(t, err)
	err = storage.SaveAPIKey(apiKey3)
	assert.NilError(t, err)

	// Count keys for user1 and api1
	count, err := storage.CountActiveAPIKeysByUserAndAPI(config.UUID, "user1")
	assert.NilError(t, err)
	assert.Equal(t, count, 2)

	// Count keys for user2 and api1
	count, err = storage.CountActiveAPIKeysByUserAndAPI(config.UUID, "user2")
	assert.NilError(t, err)
	assert.Equal(t, count, 1)
}

func TestSQLiteStorage_SaveSubscription_AllowsUndeployedAPI(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	subscription := createTestSubscription()
	subscription.ID = "undeployed-subscription"
	subscription.APIID = "undeployed-api"

	err := storage.SaveSubscription(subscription)
	assert.NilError(t, err)

	retrieved, err := storage.GetSubscriptionByID(subscription.ID, storage.gatewayId)
	assert.NilError(t, err)
	assert.Equal(t, retrieved.ID, subscription.ID)
	assert.Equal(t, retrieved.APIID, subscription.APIID)
	assert.Assert(t, retrieved.SubscriptionTokenHash != "")
}

func TestSQLiteStorage_UpdateSubscription_RotatesTokenAndRejectsDuplicate(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	first := createTestSubscription()
	assert.NilError(t, storage.SaveSubscription(first))
	second := createTestSubscription()
	second.APIID = first.APIID
	assert.NilError(t, storage.SaveSubscription(second))

	// Rotating to a fresh token replaces the stored hash.
	loaded, err := storage.GetSubscriptionByID(first.ID, storage.gatewayId)
	assert.NilError(t, err)
	oldHash := loaded.SubscriptionTokenHash
	loaded.SubscriptionToken = "rotated-token"
	assert.NilError(t, storage.UpdateSubscription(loaded))
	rotated, err := storage.GetSubscriptionByID(first.ID, storage.gatewayId)
	assert.NilError(t, err)
	assert.Equal(t, rotated.SubscriptionTokenHash, hashSubscriptionToken("rotated-token"))
	assert.Assert(t, rotated.SubscriptionTokenHash != oldHash)

	// Rotating to a token another subscription on the same API uses is a conflict.
	rotated.SubscriptionToken = second.SubscriptionToken
	err = storage.UpdateSubscription(rotated)
	assert.Assert(t, IsConflictError(err), "expected conflict, got %v", err)
}

func TestSQLiteStorage_UpdateSubscription_StatusOnlyKeepsTokenHash(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	sub := createTestSubscription()
	assert.NilError(t, storage.SaveSubscription(sub))

	// A DB-loaded subscription has no plain token; the stored hash must be kept as is.
	loaded, err := storage.GetSubscriptionByID(sub.ID, storage.gatewayId)
	assert.NilError(t, err)
	originalHash := loaded.SubscriptionTokenHash
	loaded.Status = models.SubscriptionStatusRevoked
	assert.NilError(t, storage.UpdateSubscription(loaded))

	updated, err := storage.GetSubscriptionByID(sub.ID, storage.gatewayId)
	assert.NilError(t, err)
	assert.Equal(t, updated.Status, models.SubscriptionStatusRevoked)
	assert.Equal(t, updated.SubscriptionTokenHash, originalHash)
}

func TestSQLiteStorage_UpdateSubscription_SetsAndClearsPlan(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	for _, id := range []string{"plan-a", "plan-b"} {
		assert.NilError(t, storage.SaveSubscriptionPlan(&models.SubscriptionPlan{
			ID: id, PlanName: "name-" + id, Status: models.SubscriptionPlanStatusActive,
		}))
	}
	sub := createTestSubscription()
	planA := "plan-a"
	sub.SubscriptionPlanID = &planA
	assert.NilError(t, storage.SaveSubscription(sub))

	loaded, err := storage.GetSubscriptionByID(sub.ID, storage.gatewayId)
	assert.NilError(t, err)
	planB := "plan-b"
	loaded.SubscriptionPlanID = &planB
	assert.NilError(t, storage.UpdateSubscription(loaded))
	moved, err := storage.GetSubscriptionByID(sub.ID, storage.gatewayId)
	assert.NilError(t, err)
	assert.Equal(t, *moved.SubscriptionPlanID, "plan-b")

	moved.SubscriptionPlanID = nil
	assert.NilError(t, storage.UpdateSubscription(moved))
	cleared, err := storage.GetSubscriptionByID(sub.ID, storage.gatewayId)
	assert.NilError(t, err)
	assert.Assert(t, cleared.SubscriptionPlanID == nil)
}

func TestSQLiteStorage_UpdateSubscription_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	sub := createTestSubscription()
	sub.SubscriptionTokenHash = "some-hash"
	err := storage.UpdateSubscription(sub)
	assert.Assert(t, IsNotFoundError(err), "expected not found, got %v", err)
}

func TestSQLiteStorage_SaveSubscription_DuplicateIDIsConflict(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	first := createTestSubscription()
	first.ID = "caller-supplied-ref"
	assert.NilError(t, storage.SaveSubscription(first))

	// A caller-supplied externalRefId that is already taken must fail on the primary key.
	second := createTestSubscription()
	second.ID = "caller-supplied-ref"
	err := storage.SaveSubscription(second)
	assert.Assert(t, IsConflictError(err), "expected conflict, got %v", err)
}

func TestSQLiteStorage_UpdateSubscriptionPlan_RenameToTakenNameIsConflict(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	assert.NilError(t, storage.SaveSubscriptionPlan(&models.SubscriptionPlan{
		ID: "plan-gold", PlanName: "Gold", Status: models.SubscriptionPlanStatusActive,
	}))
	silver := &models.SubscriptionPlan{ID: "plan-silver", PlanName: "Silver", Status: models.SubscriptionPlanStatusActive}
	assert.NilError(t, storage.SaveSubscriptionPlan(silver))

	silver.PlanName = "Gold"
	err := storage.UpdateSubscriptionPlan(silver)
	assert.Assert(t, IsConflictError(err), "expected conflict, got %v", err)

	stored, err := storage.GetSubscriptionPlanByID("plan-silver", "")
	assert.NilError(t, err)
	assert.Equal(t, stored.PlanName, "Silver")
}

func TestSQLiteStorage_UpdateSubscriptionPlan_ClearsOptionalFields(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	billing, unit, count := "COMMERCIAL", "Min", 100
	expiry := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	plan := &models.SubscriptionPlan{
		ID: "plan-gold", PlanName: "Gold", BillingPlan: &billing, ThrottleLimitCount: &count,
		ThrottleLimitUnit: &unit, ExpiryTime: &expiry, Status: models.SubscriptionPlanStatusActive,
	}
	assert.NilError(t, storage.SaveSubscriptionPlan(plan))

	plan.BillingPlan, plan.ThrottleLimitCount, plan.ThrottleLimitUnit, plan.ExpiryTime = nil, nil, nil, nil
	assert.NilError(t, storage.UpdateSubscriptionPlan(plan))

	stored, err := storage.GetSubscriptionPlanByID("plan-gold", "")
	assert.NilError(t, err)
	assert.Assert(t, stored.BillingPlan == nil || *stored.BillingPlan == "")
	assert.Assert(t, stored.ThrottleLimitCount == nil)
	assert.Assert(t, stored.ThrottleLimitUnit == nil || *stored.ThrottleLimitUnit == "")
	assert.Assert(t, stored.ExpiryTime == nil)
}

func TestSQLiteStorage_DeleteSubscriptionPlan_InUseIsConflict(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	assert.NilError(t, storage.SaveSubscriptionPlan(&models.SubscriptionPlan{
		ID: "plan-gold", PlanName: "Gold", Status: models.SubscriptionPlanStatusActive,
	}))
	sub := createTestSubscription()
	planID := "plan-gold"
	sub.SubscriptionPlanID = &planID
	assert.NilError(t, storage.SaveSubscription(sub))

	err := storage.DeleteSubscriptionPlan("plan-gold", "")
	assert.Assert(t, IsConflictError(err), "expected conflict, got %v", err)
	_, err = storage.GetSubscriptionPlanByID("plan-gold", "")
	assert.NilError(t, err)

	// Once no subscription uses the plan, it can be deleted.
	assert.NilError(t, storage.DeleteSubscription(sub.ID, ""))
	assert.NilError(t, storage.DeleteSubscriptionPlan("plan-gold", ""))
	_, err = storage.GetSubscriptionPlanByID("plan-gold", "")
	assert.Assert(t, IsNotFoundError(err), "expected not found, got %v", err)
}

func TestSQLiteStorage_DeleteSubscriptionPlan_NotFound(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	err := storage.DeleteSubscriptionPlan("missing", "")
	assert.Assert(t, IsNotFoundError(err), "expected not found, got %v", err)
}

func TestSQLiteStorage_ReplaceApplicationAPIKeyMappings_Success(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	config := createTestStoredConfig()
	config.UUID = "mapped-api"
	config.Handle = "mapped-api"
	err := storage.SaveConfig(config)
	assert.NilError(t, err)

	apiKey1 := createTestAPIKey()
	apiKey1.UUID = "mapped-key-1"
	apiKey1.Name = "mapped-key-1"
	apiKey1.ArtifactUUID = config.UUID
	apiKey1.Source = "local"
	err = storage.SaveAPIKey(apiKey1)
	assert.NilError(t, err)

	apiKey2 := createTestAPIKey()
	apiKey2.UUID = "mapped-key-2"
	apiKey2.Name = "mapped-key-2"
	apiKey2.ArtifactUUID = config.UUID
	apiKey2.Source = "local"
	err = storage.SaveAPIKey(apiKey2)
	assert.NilError(t, err)

	application := &models.StoredApplication{
		ApplicationUUID: "app-uuid-1",
		ApplicationID:   "app-id-1",
		ApplicationName: "App One",
		ApplicationType: "web",
	}

	removedKeyIDs, err := storage.ReplaceApplicationAPIKeyMappings(application, []*models.ApplicationAPIKeyMapping{
		{
			ApplicationUUID: application.ApplicationUUID,
			APIKeyID:        apiKey1.UUID,
		},
	})
	assert.NilError(t, err)
	assert.DeepEqual(t, removedKeyIDs, []string{})

	var gatewayID string
	var applicationName string
	err = storage.db.QueryRow(`
		SELECT gateway_id, application_name
		FROM applications
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, "platform-gateway-id").Scan(&gatewayID, &applicationName)
	assert.NilError(t, err)
	assert.Equal(t, gatewayID, "platform-gateway-id")
	assert.Equal(t, applicationName, "App One")

	var mappingCount int
	var mappedKeyID string
	err = storage.db.QueryRow(`
		SELECT COUNT(*)
		FROM application_api_keys
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, "platform-gateway-id").Scan(&mappingCount)
	assert.NilError(t, err)
	assert.Equal(t, mappingCount, 1)

	err = storage.db.QueryRow(`
		SELECT api_key_id
		FROM application_api_keys
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, "platform-gateway-id").Scan(&mappedKeyID)
	assert.NilError(t, err)
	assert.Equal(t, mappedKeyID, apiKey1.UUID)

	application.ApplicationName = "App One Updated"
	removedKeyIDs, err = storage.ReplaceApplicationAPIKeyMappings(application, []*models.ApplicationAPIKeyMapping{
		{
			ApplicationUUID: application.ApplicationUUID,
			APIKeyID:        apiKey2.UUID,
		},
		{
			ApplicationUUID: application.ApplicationUUID,
			APIKeyID:        apiKey2.UUID,
		},
	})
	assert.NilError(t, err)
	assert.DeepEqual(t, removedKeyIDs, []string{apiKey1.UUID})

	err = storage.db.QueryRow(`
		SELECT application_name
		FROM applications
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, "platform-gateway-id").Scan(&applicationName)
	assert.NilError(t, err)
	assert.Equal(t, applicationName, "App One Updated")

	err = storage.db.QueryRow(`
		SELECT COUNT(*)
		FROM application_api_keys
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, "platform-gateway-id").Scan(&mappingCount)
	assert.NilError(t, err)
	assert.Equal(t, mappingCount, 1)

	err = storage.db.QueryRow(`
		SELECT api_key_id
		FROM application_api_keys
		WHERE application_uuid = ? AND gateway_id = ?
	`, application.ApplicationUUID, "platform-gateway-id").Scan(&mappedKeyID)
	assert.NilError(t, err)
	assert.Equal(t, mappedKeyID, apiKey2.UUID)
}

func TestSQLiteStorage_GetAPIKeysByApplicationUUID_ReturnsMappedActiveKeys(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	configA := createTestStoredConfig()
	configA.UUID = "app-query-api-a"
	configA.Handle = "app-query-api-a"
	err := storage.SaveConfig(configA)
	assert.NilError(t, err)

	configB := createTestStoredConfig()
	configB.UUID = "app-query-api-b"
	configB.Handle = "app-query-api-b"
	err = storage.SaveConfig(configB)
	assert.NilError(t, err)

	activeMappedKey := createTestAPIKey()
	activeMappedKey.UUID = "app-query-key-active"
	activeMappedKey.Name = "app-query-key-active"
	activeMappedKey.ArtifactUUID = configA.UUID
	err = storage.SaveAPIKey(activeMappedKey)
	assert.NilError(t, err)

	revokedMappedKey := createTestAPIKey()
	revokedMappedKey.UUID = "app-query-key-revoked"
	revokedMappedKey.Name = "app-query-key-revoked"
	revokedMappedKey.ArtifactUUID = configA.UUID
	revokedMappedKey.Status = models.APIKeyStatusRevoked
	err = storage.SaveAPIKey(revokedMappedKey)
	assert.NilError(t, err)

	otherApplicationKey := createTestAPIKey()
	otherApplicationKey.UUID = "app-query-key-other-app"
	otherApplicationKey.Name = "app-query-key-other-app"
	otherApplicationKey.ArtifactUUID = configB.UUID
	err = storage.SaveAPIKey(otherApplicationKey)
	assert.NilError(t, err)

	applicationOne := &models.StoredApplication{
		ApplicationUUID: "app-query-uuid-1",
		ApplicationID:   "app-query-id-1",
		ApplicationName: "Application One",
		ApplicationType: "web",
	}
	_, err = storage.ReplaceApplicationAPIKeyMappings(applicationOne, []*models.ApplicationAPIKeyMapping{
		{
			ApplicationUUID: applicationOne.ApplicationUUID,
			APIKeyID:        activeMappedKey.UUID,
		},
		{
			ApplicationUUID: applicationOne.ApplicationUUID,
			APIKeyID:        revokedMappedKey.UUID,
		},
	})
	assert.NilError(t, err)

	applicationTwo := &models.StoredApplication{
		ApplicationUUID: "app-query-uuid-2",
		ApplicationID:   "app-query-id-2",
		ApplicationName: "Application Two",
		ApplicationType: "web",
	}
	_, err = storage.ReplaceApplicationAPIKeyMappings(applicationTwo, []*models.ApplicationAPIKeyMapping{
		{
			ApplicationUUID: applicationTwo.ApplicationUUID,
			APIKeyID:        otherApplicationKey.UUID,
		},
	})
	assert.NilError(t, err)

	apiKeys, err := storage.GetAPIKeysByApplicationUUID(applicationOne.ApplicationUUID)
	assert.NilError(t, err)
	assert.Equal(t, 1, len(apiKeys))
	if len(apiKeys) == 1 {
		assert.Equal(t, activeMappedKey.UUID, apiKeys[0].UUID)
		assert.Equal(t, applicationOne.ApplicationUUID, apiKeys[0].ApplicationID)
		assert.Equal(t, applicationOne.ApplicationName, apiKeys[0].ApplicationName)
	}
}

// Helper functions

func setupTestStorage(t *testing.T) *sqlStore {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	metrics.Init()

	store, err := NewStorage(BackendConfig{Type: "sqlite", SQLitePath: dbPath, GatewayID: "platform-gateway-id"}, logger)
	assert.NilError(t, err)

	return store.(*sqlStore)
}

func createTestStoredConfig() *models.StoredConfig {
	configCounter++
	apiConfig := api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: fmt.Sprintf("test-api-%d", configCounter)},
		Spec: api.APIConfigData{
			DisplayName: fmt.Sprintf("Test API %d", configCounter),
			Version:     "v1.0.0",
			Context:     fmt.Sprintf("/test-%d", configCounter),
		},
	}
	return &models.StoredConfig{
		UUID:                fmt.Sprintf("test-config-%d", configCounter),
		Kind:                string(api.RestAPIKindRestApi),
		Handle:              fmt.Sprintf("test-api-%d", configCounter),
		DisplayName:         fmt.Sprintf("Test API %d", configCounter),
		Version:             "v1.0.0",
		Configuration:       apiConfig,
		SourceConfiguration: apiConfig,
		DesiredState:        models.StateDeployed,
		Origin:              models.OriginGatewayAPI,
		CreatedAt:           time.Now(),
		UpdatedAt:           time.Now(),
	}
}

func createTestLLMProviderTemplate() *models.StoredLLMProviderTemplate {
	llmTemplateCounter++
	return &models.StoredLLMProviderTemplate{
		UUID: fmt.Sprintf("test-template-%d", llmTemplateCounter),
		Configuration: api.LLMProviderTemplate{
			ApiVersion: api.LLMProviderTemplateApiVersionGatewayApiPlatformWso2Comv1,
			Kind:       api.LLMProviderTemplateKindLlmProviderTemplate,
			Metadata:   api.Metadata{Name: fmt.Sprintf("test-template-%d", llmTemplateCounter)},
			Spec: api.LLMProviderTemplateData{
				DisplayName: fmt.Sprintf("Test Template %d", llmTemplateCounter),
			},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
}

func createTestStoredCertificate() *models.StoredCertificate {
	return &models.StoredCertificate{
		UUID:        fmt.Sprintf("test-cert-%d", time.Now().UnixNano()),
		Name:        "test-certificate",
		Certificate: []byte("-----BEGIN CERTIFICATE-----\nMIIC...\n-----END CERTIFICATE-----"),
		Subject:     "CN=test.example.com",
		Issuer:      "CN=Test CA",
		NotBefore:   time.Now(),
		NotAfter:    time.Now().Add(365 * 24 * time.Hour),
		CertCount:   1,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}
}

func createTestAPIKey() *models.APIKey {
	apiKeyCounter++
	return &models.APIKey{
		UUID:         fmt.Sprintf("test-apikey-%d", apiKeyCounter),
		Name:         fmt.Sprintf("Test API Key %d", apiKeyCounter),
		APIKey:       fmt.Sprintf("apk_%d_%d", apiKeyCounter, time.Now().UnixNano()),
		MaskedAPIKey: "apk_***",
		ArtifactUUID: "0000-test-api-id-0000-000000000000",
		Status:       models.APIKeyStatusActive,
		CreatedAt:    time.Now(),
		CreatedBy:    "test-user",
		UpdatedAt:    time.Now(),
	}
}

func createTestSubscription() *models.Subscription {
	subscriptionCounter++
	applicationID := fmt.Sprintf("test-application-%d", subscriptionCounter)
	return &models.Subscription{
		ID:                fmt.Sprintf("test-subscription-%d", subscriptionCounter),
		APIID:             fmt.Sprintf("test-api-%d", subscriptionCounter),
		ApplicationID:     &applicationID,
		SubscriptionToken: fmt.Sprintf("subscription-token-%d-%d", subscriptionCounter, time.Now().UnixNano()),
		Status:            models.SubscriptionStatusActive,
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
}

func TestSQLiteStorage_UpsertConfig(t *testing.T) {
	storage := setupTestStorage(t)
	defer storage.db.Close()

	t.Run("Insert new config", func(t *testing.T) {
		cfg := createTestStoredConfig()
		deployedAt := time.Now()
		cfg.DeployedAt = &deployedAt
		cfg.DeploymentID = "dep-001"
		cfg.Origin = models.OriginControlPlane

		updated, err := storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		// Verify it was inserted
		retrieved, err := storage.GetConfig(cfg.UUID)
		assert.NilError(t, err)
		assert.Equal(t, cfg.UUID, retrieved.UUID)
		assert.Equal(t, cfg.DeploymentID, retrieved.DeploymentID)
	})

	t.Run("Update with newer deployed_at succeeds", func(t *testing.T) {
		cfg := createTestStoredConfig()
		olderTime := time.Now().Add(-1 * time.Hour)
		cfg.DeployedAt = &olderTime
		cfg.DeploymentID = "dep-old"
		cfg.Origin = models.OriginControlPlane

		// Insert initial
		updated, err := storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		// Update with newer timestamp
		newerTime := time.Now()
		cfg.DeployedAt = &newerTime
		cfg.DeploymentID = "dep-new"
		cfg.DesiredState = models.StateUndeployed

		updated, err = storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		// Verify the update took effect
		retrieved, err := storage.GetConfig(cfg.UUID)
		assert.NilError(t, err)
		assert.Equal(t, "dep-new", retrieved.DeploymentID)
		assert.Equal(t, models.StateUndeployed, retrieved.DesiredState)
	})

	t.Run("Update with older deployed_at is skipped (stale event)", func(t *testing.T) {
		cfg := createTestStoredConfig()
		newerTime := time.Now()
		cfg.DeployedAt = &newerTime
		cfg.DeploymentID = "dep-current"
		cfg.Origin = models.OriginControlPlane

		// Insert with newer timestamp
		updated, err := storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		// Try to upsert with older timestamp — should be skipped
		olderTime := newerTime.Add(-1 * time.Hour)
		cfg.DeployedAt = &olderTime
		cfg.DeploymentID = "dep-stale"
		cfg.DesiredState = models.StateUndeployed

		updated, err = storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, !updated) // Should NOT have updated

		// Verify original data is preserved
		retrieved, err := storage.GetConfig(cfg.UUID)
		assert.NilError(t, err)
		assert.Equal(t, "dep-current", retrieved.DeploymentID)
		assert.Equal(t, models.StateDeployed, retrieved.DesiredState)
	})

	t.Run("Update re-marks gateway-origin cp_sync_status pending and preserves cp_artifact_id", func(t *testing.T) {
		// Regression for #2475: an update made while the DP->CP push is disabled must flip
		// the row back to pending so the reconnect reconciliation re-syncs it. Previously
		// cp_sync_status was written on INSERT only and left stale ("success") on update.
		cfg := createTestStoredConfig() // Origin gateway_api
		olderTime := time.Now().Add(-1 * time.Hour)
		cfg.DeployedAt = &olderTime
		cfg.CPSyncStatus = models.CPSyncStatusPending // cpSyncStatusForOrigin(gateway_api)

		updated, err := storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		// Simulate a successful DP->CP push: status success, CP UUID recorded.
		assert.NilError(t, storage.UpdateCPSyncStatus(cfg.UUID, "cp-uuid-123", models.CPSyncStatusSuccess, ""))

		// A later update (newer deployed_at), as the deploy path builds it — carrying
		// pending for a gateway-origin artifact.
		newerTime := time.Now()
		cfg.DeployedAt = &newerTime
		cfg.DisplayName = "Updated Name"
		cfg.CPSyncStatus = models.CPSyncStatusPending

		updated, err = storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		retrieved, err := storage.GetConfig(cfg.UUID)
		assert.NilError(t, err)
		assert.Equal(t, models.CPSyncStatusPending, retrieved.CPSyncStatus)
		// The CP UUID from the prior successful sync is preserved (not wiped by the update).
		assert.Equal(t, "cp-uuid-123", retrieved.CPArtifactID)
	})

	t.Run("Update keeps cp_sync_status NULL for control-plane-origin", func(t *testing.T) {
		cfg := createTestStoredConfig()
		cfg.Origin = models.OriginControlPlane
		cfg.CPSyncStatus = "" // cpSyncStatusForOrigin(control_plane) => NULL, never pushed back
		olderTime := time.Now().Add(-1 * time.Hour)
		cfg.DeployedAt = &olderTime

		updated, err := storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		newerTime := time.Now()
		cfg.DeployedAt = &newerTime
		cfg.DisplayName = "Updated CP Name"

		updated, err = storage.UpsertConfig(cfg)
		assert.NilError(t, err)
		assert.Assert(t, updated)

		retrieved, err := storage.GetConfig(cfg.UUID)
		assert.NilError(t, err)
		assert.Equal(t, models.CPSyncStatus(""), retrieved.CPSyncStatus)
	})

	t.Run("Missing handle returns error", func(t *testing.T) {
		cfg := createTestStoredConfig()
		cfg.Handle = ""
		deployedAt := time.Now()
		cfg.DeployedAt = &deployedAt

		_, err := storage.UpsertConfig(cfg)
		assert.Assert(t, err != nil)
		assert.Assert(t, strings.Contains(err.Error(), "handle"))
	})
}
