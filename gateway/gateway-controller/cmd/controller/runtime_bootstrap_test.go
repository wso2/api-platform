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

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/encryption"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/encryption/aesgcm"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/secrets"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault/openbao"
	"github.com/wso2/api-platform/httpkit/netguard"
)

type fakeSecretResolver struct {
	errors map[string]error
}

func (f *fakeSecretResolver) Resolve(handle string) (string, error) {
	if f.errors != nil {
		if err, ok := f.errors[handle]; ok {
			return "", err
		}
	}
	return "resolved-" + handle, nil
}

// configWithTemplateSpec is a minimal struct that marshals to JSON with a "spec" field
// containing template expressions, used to trigger template rendering failures in tests.
type configWithTemplateSpec struct {
	Spec map[string]any `json:"spec"`
}

type fakeRuntimeTransformer struct {
	calls []string
}

func (f *fakeRuntimeTransformer) Transform(cfg *models.StoredConfig) (*models.RuntimeDeployConfig, error) {
	f.calls = append(f.calls, storage.Key(cfg.Kind, cfg.Handle))
	return &models.RuntimeDeployConfig{
		Metadata: models.Metadata{
			UUID:        cfg.UUID,
			Kind:        cfg.Kind,
			Handle:      cfg.Handle,
			DisplayName: cfg.DisplayName,
			Version:     cfg.Version,
		},
	}, nil
}

func newDiscardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestLoadRuntimeConfigsFromExistingAPIConfigurations_LoadsFromDatabase(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	transformer := &fakeRuntimeTransformer{}

	configs := []*models.StoredConfig{
		{UUID: "rest-1", Kind: models.KindRestApi, Handle: "rest-api", DisplayName: "Rest API", Version: "v1"},
		{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", DisplayName: "Provider A", Version: "v1"},
		{UUID: "proxy-1", Kind: models.KindLlmProxy, Handle: "proxy-a", DisplayName: "Proxy A", Version: "v1"},
		{UUID: "ignored-1", Kind: "UnknownKind", Handle: "ignored", DisplayName: "Ignored", Version: "v1"},
	}

	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		configs,
		runtimeStore,
		nil,
		transformer,
		newDiscardLogger(),
		false,
		nil,
	)

	assert.NoError(t, err)
	assert.Equal(t, 3, loadedCount)
	assert.ElementsMatch(t, []string{
		storage.Key(models.KindRestApi, "rest-api"),
		storage.Key(models.KindLlmProvider, "provider-a"),
		storage.Key(models.KindLlmProxy, "proxy-a"),
	}, transformer.calls)

	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "rest-api"))
	assert.True(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindLlmProvider, "provider-a"))
	assert.True(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindLlmProxy, "proxy-a"))
	assert.True(t, ok)
	_, ok = runtimeStore.Get(storage.Key("UnknownKind", "ignored"))
	assert.False(t, ok)
}

// A model endpoint is compiled at startup like any API, so a restarted controller
// serves it without waiting for an event; a Model has no runtime config of its own.
func TestLoadRuntimeConfigsFromExistingAPIConfigurations_LoadsModelEndpoints(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	transformer := &fakeRuntimeTransformer{}

	configs := []*models.StoredConfig{
		{UUID: "endpoint-1", Kind: models.KindModelEndpoint, Handle: "openai", DisplayName: "OpenAI", Version: "v1.0"},
		{UUID: "model-1", Kind: models.KindModel, Handle: "gpt", DisplayName: "GPT", Version: "v1.0"},
	}
	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(configs, runtimeStore, nil, transformer,
		newDiscardLogger(), false, nil)

	assert.NoError(t, err)
	assert.Equal(t, 1, loadedCount)
	assert.Equal(t, []string{storage.Key(models.KindModelEndpoint, "openai")}, transformer.calls)
	_, ok := runtimeStore.Get(storage.Key(models.KindModelEndpoint, "openai"))
	assert.True(t, ok)
}

func TestLoadRuntimeConfigsFromExistingAPIConfigurations_SkipsWebSubAPI(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	transformer := &fakeRuntimeTransformer{}

	configs := []*models.StoredConfig{
		{UUID: "websub-1", Kind: models.KindWebSubApi, Handle: "websub-api", DisplayName: "WebSub API", Version: "v1"},
		{UUID: "rest-1", Kind: models.KindRestApi, Handle: "rest-api", DisplayName: "Rest API", Version: "v1"},
	}

	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		configs,
		runtimeStore,
		nil,
		transformer,
		newDiscardLogger(),
		false,
		nil,
	)

	assert.NoError(t, err)
	assert.Equal(t, 1, loadedCount)
	assert.Equal(t, []string{storage.Key(models.KindRestApi, "rest-api")}, transformer.calls)

	_, ok := runtimeStore.Get(storage.Key(models.KindWebSubApi, "websub-api"))
	assert.False(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindRestApi, "rest-api"))
	assert.True(t, ok)
}

func TestLoadRuntimeConfigsFromExistingAPIConfigurations_ContinuesAfterRenderFailureWhenSkippingInvalid(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	secretResolver := &fakeSecretResolver{
		errors: map[string]error{
			"bad-key": fmt.Errorf("secret not found"),
		},
	}
	transformer := &fakeRuntimeTransformer{}

	configs := []*models.StoredConfig{
		{
			UUID: "rest-1", Kind: models.KindRestApi, Handle: "bad-rest", DisplayName: "Bad Rest API", Version: "v1",
			Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "bad-key" }}`}},
		},
		{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", DisplayName: "Provider A", Version: "v1"},
	}

	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		configs,
		runtimeStore,
		secretResolver,
		transformer,
		newDiscardLogger(),
		true,
		nil,
	)

	assert.NoError(t, err)
	assert.Equal(t, 1, loadedCount)
	assert.Equal(t, []string{storage.Key(models.KindLlmProvider, "provider-a")}, transformer.calls)

	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "bad-rest"))
	assert.False(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindLlmProvider, "provider-a"))
	assert.True(t, ok)
}

func TestLoadRuntimeConfigsFromExistingAPIConfigurations_FailsFastOnRenderFailureByDefault(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	secretResolver := &fakeSecretResolver{
		errors: map[string]error{
			"bad-key": fmt.Errorf("secret not found"),
		},
	}
	transformer := &fakeRuntimeTransformer{}

	configs := []*models.StoredConfig{
		{
			UUID: "rest-1", Kind: models.KindRestApi, Handle: "bad-rest", DisplayName: "Bad Rest API", Version: "v1",
			Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "bad-key" }}`}},
		},
		{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", DisplayName: "Provider A", Version: "v1"},
	}

	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		configs,
		runtimeStore,
		secretResolver,
		transformer,
		newDiscardLogger(),
		false,
		nil,
	)

	assert.Equal(t, 0, loadedCount)
	assert.ErrorContains(t, err, "failed to render config for startup rest-1")
	assert.Empty(t, transformer.calls)

	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "bad-rest"))
	assert.False(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindLlmProvider, "provider-a"))
	assert.False(t, ok)
}

func TestHydrateStoredConfigsFromDatabaseOnStartup_FailsFastByDefault(t *testing.T) {
	configStore := storage.NewConfigStore()
	err := configStore.Add(&models.StoredConfig{
		UUID:                "mcp-1",
		Kind:                models.KindMcp,
		Handle:              "bad-mcp",
		DisplayName:         "Bad MCP",
		Version:             "v1",
		SourceConfiguration: struct{}{},
	})
	assert.NoError(t, err)

	err = hydrateStoredConfigsFromDatabaseOnStartup(
		configStore,
		nil,
		nil,
		nil,
		nil,
		newDiscardLogger(),
		false,
	)

	assert.ErrorContains(t, err, "failed to hydrate stored MCP proxy configuration")
}

func TestHydrateStoredConfigsFromDatabaseOnStartup_SkipsInvalidConfigsWhenEnabled(t *testing.T) {
	configStore := storage.NewConfigStore()
	err := configStore.Add(&models.StoredConfig{
		UUID:                "mcp-1",
		Kind:                models.KindMcp,
		Handle:              "bad-mcp",
		DisplayName:         "Bad MCP",
		Version:             "v1",
		SourceConfiguration: struct{}{},
	})
	assert.NoError(t, err)

	err = hydrateStoredConfigsFromDatabaseOnStartup(
		configStore,
		nil,
		nil,
		nil,
		nil,
		newDiscardLogger(),
		true,
	)

	assert.NoError(t, err)
}

// restrictTemplateEnv installs an env access allow list for the test and
// restores the previous policy afterwards.
func restrictTemplateEnv(t *testing.T, names ...string) {
	t.Helper()
	policy, err := funcs.NewEnvAccessPolicy(names)
	require.NoError(t, err)
	prev := funcs.SetEnvAccessPolicy(policy)
	t.Cleanup(func() { funcs.SetEnvAccessPolicy(prev) })
}

func refusedEnvRestAPI(uuid, handle string, state models.DesiredState) *models.StoredConfig {
	return &models.StoredConfig{
		UUID: uuid, Kind: models.KindRestApi, Handle: handle, DisplayName: handle, Version: "v1",
		DesiredState:  state,
		Configuration: configWithTemplateSpec{Spec: map[string]any{"header": `{{ env "STARTUP_REFUSED_SECRET" }}`}},
	}
}

// An artifact that reads a refused variable is undeployed and its undeploy is
// handed to the callback, whether or not invalid deployments are skipped; the
// other artifacts still load.
func TestLoadRuntimeConfigsFromExistingAPIConfigurations_UndeploysEnvRefusedArtifact(t *testing.T) {
	restrictTemplateEnv(t, "BACKEND_URL")
	t.Setenv("STARTUP_REFUSED_SECRET", "s3cr3t")

	for _, skipInvalid := range []bool{false, true} {
		t.Run(fmt.Sprintf("skipInvalid=%v", skipInvalid), func(t *testing.T) {
			runtimeStore := storage.NewRuntimeConfigStore()
			transformer := &fakeRuntimeTransformer{}
			refused := refusedEnvRestAPI("rest-refused", "refused-api", models.StateDeployed)
			valid := &models.StoredConfig{UUID: "rest-ok", Kind: models.KindRestApi, Handle: "ok-api", DisplayName: "OK", Version: "v1", DesiredState: models.StateDeployed}

			var undeployed []string
			loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
				[]*models.StoredConfig{refused, valid},
				runtimeStore,
				&fakeSecretResolver{},
				transformer,
				newDiscardLogger(),
				skipInvalid,
				func(cfg *models.StoredConfig) error {
					undeployed = append(undeployed, cfg.UUID)
					return nil
				},
			)

			require.NoError(t, err)
			assert.Equal(t, 1, loadedCount)
			assert.Equal(t, []string{"rest-refused"}, undeployed)
			assert.Equal(t, models.StateUndeployed, refused.DesiredState)
			assert.Equal(t, models.StateDeployed, valid.DesiredState)
			_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "refused-api"))
			assert.False(t, ok, "a refused artifact must not get a policy chain")
			_, ok = runtimeStore.Get(storage.Key(models.KindRestApi, "ok-api"))
			assert.True(t, ok)
		})
	}
}

// A Model is not loaded on its own at startup, so it gets its own check: a deployed
// Model that reads a refused variable is undeployed and handed to the callback
// before its endpoints compile. A Model that reads none, or is already undeployed,
// is left alone, and no Model gets a runtime config of its own.
func TestLoadRuntimeConfigsFromExistingAPIConfigurations_UndeploysEnvRefusedModel(t *testing.T) {
	restrictTemplateEnv(t, "BACKEND_URL")
	t.Setenv("STARTUP_REFUSED_SECRET", "s3cr3t")

	model := func(uuid string, state models.DesiredState, spec map[string]any) *models.StoredConfig {
		return &models.StoredConfig{
			UUID: uuid, Kind: models.KindModel, Handle: uuid, DisplayName: uuid, Version: "v1.0",
			DesiredState: state, SourceConfiguration: configWithTemplateSpec{Spec: spec},
		}
	}
	refused := model("model-refused", models.StateDeployed,
		map[string]any{"targets": []any{map[string]any{"name": `{{ env "STARTUP_REFUSED_SECRET" }}`}}})
	plain := model("model-plain", models.StateDeployed, map[string]any{"modelName": "gpt"})
	alreadyUndeployed := model("model-undeployed", models.StateUndeployed,
		map[string]any{"modelName": `{{ env "STARTUP_REFUSED_SECRET" }}`})

	runtimeStore := storage.NewRuntimeConfigStore()
	transformer := &fakeRuntimeTransformer{}
	var undeployed []string
	_, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		[]*models.StoredConfig{refused, plain, alreadyUndeployed},
		runtimeStore, &fakeSecretResolver{}, transformer, newDiscardLogger(), false,
		func(cfg *models.StoredConfig) error {
			undeployed = append(undeployed, cfg.UUID)
			return nil
		},
	)

	require.NoError(t, err)
	assert.Equal(t, []string{"model-refused"}, undeployed)
	assert.Equal(t, models.StateUndeployed, refused.DesiredState)
	assert.Equal(t, models.StateDeployed, plain.DesiredState)
	assert.Empty(t, transformer.calls, "a Model has no runtime config of its own")
}

func TestLoadRuntimeConfigsFromExistingAPIConfigurations_AlreadyUndeployedEnvRefusedArtifactIsLeftAlone(t *testing.T) {
	restrictTemplateEnv(t, "BACKEND_URL")
	refused := refusedEnvRestAPI("rest-refused", "refused-api", models.StateUndeployed)

	called := false
	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		[]*models.StoredConfig{refused},
		storage.NewRuntimeConfigStore(),
		&fakeSecretResolver{},
		&fakeRuntimeTransformer{},
		newDiscardLogger(),
		false,
		func(*models.StoredConfig) error { called = true; return nil },
	)

	require.NoError(t, err)
	assert.Zero(t, loadedCount)
	assert.False(t, called)
	assert.Equal(t, models.StateUndeployed, refused.DesiredState)
}

// A failure to persist the undeploy is logged; the artifact stays undeployed for
// this run and loading continues.
func TestLoadRuntimeConfigsFromExistingAPIConfigurations_ContinuesWhenUndeployCannotBePersisted(t *testing.T) {
	restrictTemplateEnv(t, "BACKEND_URL")
	refused := refusedEnvRestAPI("rest-refused", "refused-api", models.StateDeployed)
	valid := &models.StoredConfig{UUID: "rest-ok", Kind: models.KindRestApi, Handle: "ok-api", DisplayName: "OK", Version: "v1"}

	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		[]*models.StoredConfig{refused, valid},
		storage.NewRuntimeConfigStore(),
		&fakeSecretResolver{},
		&fakeRuntimeTransformer{},
		newDiscardLogger(),
		false,
		func(*models.StoredConfig) error { return fmt.Errorf("database unavailable") },
	)

	require.NoError(t, err)
	assert.Equal(t, 1, loadedCount)
	assert.Equal(t, models.StateUndeployed, refused.DesiredState)
}

func TestStartup_ResolvesExistingEncryptedSecretThroughVault(t *testing.T) {
	metrics.Init()
	dir := t.TempDir()
	logger := newDiscardLogger()
	keyPath := filepath.Join(dir, "v1.key")
	key := make([]byte, aesgcm.AESKeySize)
	_, err := rand.Read(key)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(keyPath, key, 0o600))
	provider, err := aesgcm.NewAESGCMProvider([]aesgcm.KeyConfig{{Version: "v1", FilePath: keyPath}}, logger)
	require.NoError(t, err)
	encryptionManager, err := encryption.NewProviderManager([]encryption.EncryptionProvider{provider}, logger)
	require.NoError(t, err)

	dbConfig := storage.BackendConfig{Type: "sqlite", SQLitePath: filepath.Join(dir, "gateway.db")}
	db, err := storage.NewStorage(dbConfig, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	const handle = "platform-test-credential-1"
	const original = "value-before-upgrade"
	require.NoError(t, secrets.NewSecretsService(db, encryptionManager, logger).UpsertFromPlatform(handle, "Test credential", original))
	existing, err := db.GetSecret(handle)
	require.NoError(t, err)

	artifact := storedRestAPI("vault-api", "", nil)
	rest := artifact.Configuration.(api.RestAPI)
	upstream := `http://backend/{{ secret "platform-test-credential-1" }}`
	rest.Spec.Upstream.Main.Url = &upstream
	artifact.Configuration, artifact.SourceConfiguration = rest, rest
	artifact.DisplayName, artifact.Version = "Vault API", "v1.0.0"
	artifact.DesiredState = models.StateDeployed
	require.NoError(t, db.SaveConfig(artifact))
	require.NoError(t, db.Close())

	reopened, err := storage.NewStorage(dbConfig, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.Close() })

	service := secrets.NewSecretsService(reopened, encryptionManager, logger)
	resolver := vault.NewDBAdapter(service)
	configs, err := reopened.GetAllConfigs()
	require.NoError(t, err)
	require.Len(t, configs, 1)
	loaded, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		configs, storage.NewRuntimeConfigStore(), resolver, &fakeRuntimeTransformer{}, logger, false, nil,
	)
	require.NoError(t, err)
	require.Equal(t, 1, loaded)
	rendered := configs[0].Configuration.(api.RestAPI)
	require.Equal(t, "http://backend/"+original, *rendered.Spec.Upstream.Main.Url)
	persisted, err := reopened.GetSecret(handle)
	require.NoError(t, err)
	require.Equal(t, existing.Ciphertext, persisted.Ciphertext)

	const rotated = "value-after-upgrade"
	require.NoError(t, resolver.UpsertFromPlatform(handle, "Test credential", rotated))
	value, err := service.Resolve(handle)
	require.NoError(t, err)
	require.Equal(t, rotated, value)
}

func TestStartup_RendersTemplatesWithoutSecretStore(t *testing.T) {
	restrictTemplateEnv(t, "BACKEND_HOST")
	t.Setenv("BACKEND_HOST", "backend.example.test")
	artifact := storedRestAPI("vault-disabled-api", "", nil)
	rest := artifact.Configuration.(api.RestAPI)
	upstream := `http://{{ env "BACKEND_HOST" }}`
	rest.Spec.Upstream.Main.Url = &upstream
	artifact.Configuration = rest
	artifact.DesiredState = models.StateDeployed

	resolver := vault.NewDBAdapter(nil)
	loaded, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		[]*models.StoredConfig{artifact}, storage.NewRuntimeConfigStore(), resolver,
		&fakeRuntimeTransformer{}, newDiscardLogger(), false, nil,
	)
	require.NoError(t, err)
	require.Equal(t, 1, loaded)
	rendered := artifact.Configuration.(api.RestAPI)
	require.Equal(t, "http://backend.example.test", *rendered.Spec.Upstream.Main.Url)
	_, err = resolver.Resolve("missing")
	require.ErrorContains(t, err, "local secret store is not configured")
}

// End to end against a real SQLite store: an API deployed before the allow list
// was set, whose upstream reads a now-refused variable, is persisted as
// undeployed (pending sync for a gateway-originated API) when the controller
// next starts, while a valid API still loads. A later startup leaves it alone.
func TestStartup_PersistsUndeployOfEnvRefusedAPI(t *testing.T) {
	metrics.Init()
	db, err := storage.NewStorage(storage.BackendConfig{
		Type:       "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "gateway.db"),
		GatewayID:  "platform-gateway-id",
	}, newDiscardLogger())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	refused := storedRestAPI("refused-api", "", nil)
	refusedAPI := refused.Configuration.(api.RestAPI)
	leakURL := `http://backend/{{ env "STARTUP_REFUSED_SECRET" }}`
	refusedAPI.Spec.Upstream.Main.Url = &leakURL
	refused.Configuration, refused.SourceConfiguration = refusedAPI, refusedAPI
	refused.DisplayName, refused.Version = "refused-api", "v1.0.0"
	refused.DesiredState, refused.Origin = models.StateDeployed, models.OriginGatewayAPI
	require.NoError(t, db.SaveConfig(refused))

	valid := storedRestAPI("valid-api", "", nil)
	validAPI := valid.Configuration.(api.RestAPI)
	okURL := "http://backend"
	validAPI.Spec.Upstream.Main.Url = &okURL
	valid.Configuration, valid.SourceConfiguration = validAPI, validAPI
	valid.DisplayName, valid.Version = "valid-api", "v1.0.0"
	valid.DesiredState, valid.Origin = models.StateDeployed, models.OriginGatewayAPI
	require.NoError(t, db.SaveConfig(valid))

	restrictTemplateEnv(t, "BACKEND_URL")
	t.Setenv("STARTUP_REFUSED_SECRET", "s3cr3t")

	startup := func() (int, *storage.RuntimeConfigStore) {
		configs, err := db.GetAllConfigs()
		require.NoError(t, err)
		runtimeStore := storage.NewRuntimeConfigStore()
		loaded, err := loadRuntimeConfigsFromExistingAPIConfigurations(
			configs, runtimeStore, &fakeSecretResolver{}, &fakeRuntimeTransformer{}, newDiscardLogger(),
			false, utils.NewEnvRefusedUndeployer(db, nil, "platform-gateway-id", newDiscardLogger()),
		)
		require.NoError(t, err)
		return loaded, runtimeStore
	}

	loaded, runtimeStore := startup()
	assert.Equal(t, 1, loaded)
	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "valid-api"))
	assert.True(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindRestApi, "refused-api"))
	assert.False(t, ok)

	persisted, err := db.GetConfig(refused.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.StateUndeployed, persisted.DesiredState)
	assert.Equal(t, models.CPSyncStatusPending, persisted.CPSyncStatus)
	source := persisted.SourceConfiguration.(api.RestAPI)
	assert.Equal(t, leakURL, *source.Spec.Upstream.Main.Url, "the stored definition stays unrendered")

	stillValid, err := db.GetConfig(valid.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.StateDeployed, stillValid.DesiredState)

	// The next startup finds it already undeployed and leaves it as it is.
	loaded, _ = startup()
	assert.Equal(t, 1, loaded)
	persisted, err = db.GetConfig(refused.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.StateUndeployed, persisted.DesiredState)
}

// A stored artifact whose upstream URL network access control now refuses (the
// configuration changed and the controller restarted) is undeployed and handed to
// the persist callback, like an env-refused one; the other artifacts still load.
func TestLoadRuntimeConfigsFromExistingAPIConfigurations_UndeploysAccessControlRefusedArtifact(t *testing.T) {
	policy, err := netguard.GuardConfig{Enabled: true}.Build()
	require.NoError(t, err)
	templateengine.SetPostRenderCheck(upstreamguard.New(policy, nil, newDiscardLogger()).CheckArtifact)
	t.Cleanup(func() { templateengine.SetPostRenderCheck(nil) })

	upstream := func(u string) configWithTemplateSpec {
		return configWithTemplateSpec{Spec: map[string]any{"upstream": map[string]any{"main": map[string]any{"url": u}}}}
	}
	refused := &models.StoredConfig{UUID: "rest-metadata", Kind: models.KindRestApi, Handle: "metadata-api", DisplayName: "M", Version: "v1",
		DesiredState: models.StateDeployed, Configuration: upstream("http://169.254.169.254/latest")}
	valid := &models.StoredConfig{UUID: "rest-private", Kind: models.KindRestApi, Handle: "private-api", DisplayName: "P", Version: "v1",
		DesiredState: models.StateDeployed, Configuration: upstream("http://10.0.0.5:8080")}

	runtimeStore := storage.NewRuntimeConfigStore()
	var undeployed []string
	loadedCount, err := loadRuntimeConfigsFromExistingAPIConfigurations(
		[]*models.StoredConfig{refused, valid},
		runtimeStore,
		&fakeSecretResolver{},
		&fakeRuntimeTransformer{},
		newDiscardLogger(),
		false,
		func(cfg *models.StoredConfig) error {
			undeployed = append(undeployed, cfg.UUID)
			return nil
		},
	)

	require.NoError(t, err)
	assert.Equal(t, 1, loadedCount)
	assert.Equal(t, []string{"rest-metadata"}, undeployed)
	assert.Equal(t, models.StateUndeployed, refused.DesiredState)
	assert.Equal(t, models.StateDeployed, valid.DesiredState)
	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "metadata-api"))
	assert.False(t, ok, "a refused artifact must not get a policy chain")
}

func TestLoadStartupRuntimeConfigs_ZeroBudgetSkipsExternalSecretIO(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	logger := newDiscardLogger()
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"data":{"data":{"value":"example"}}}`))
	}))
	t.Cleanup(backend.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("test-token"), 0o600))
	adapter, err := openbao.New(openbao.Config{Name: "bao", Address: backend.URL, TokenFile: tokenFile}, logger)
	require.NoError(t, err)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()
	secretResolver := startupSecretResolver{ctx: ctx, vault: vault.New(nil, map[string]vault.Adapter{"bao": adapter}, logger)}
	configs := []*models.StoredConfig{
		{
			UUID: "rest-1", Kind: models.KindRestApi, Handle: "needs-bao", DisplayName: "Needs Bao", Version: "v1",
			Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "vault://bao/apps/llm" }}`}},
		},
		{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", DisplayName: "Provider A", Version: "v1"},
	}

	// skip_invalid_deployments_on_startup is off: an outage must still not stop startup.
	deferred, err := loadStartupRuntimeConfigs(configs, runtimeStore, secretResolver, &fakeRuntimeTransformer{},
		&config.RouterConfig{}, false, false, nil, nil, newDiscardLogger())

	require.NoError(t, err)
	require.Len(t, deferred, 1)
	assert.Zero(t, requests.Load(), "zero startup wait sends no OpenBao request")
	assert.Equal(t, "rest-1", deferred[0].UUID)
	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "needs-bao"))
	assert.False(t, ok, "the deferred artifact is not loaded unresolved")
	_, ok = runtimeStore.Get(storage.Key(models.KindLlmProvider, "provider-a"))
	assert.True(t, ok, "unrelated artifacts keep loading")
}

func TestStartupSecretResolver_CancelsInFlightExternalRead(t *testing.T) {
	logger := newDiscardLogger()
	requestStarted := make(chan struct{})
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-r.Context().Done()
	}))
	t.Cleanup(backend.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte("test-token"), 0o600))
	adapter, err := openbao.New(openbao.Config{Name: "bao", Address: backend.URL, TokenFile: tokenFile}, logger)
	require.NoError(t, err)
	startup, stop := context.WithCancel(context.Background())
	defer stop()
	ctx, cancel := context.WithTimeout(startup, time.Minute)
	defer cancel()
	resolver := startupSecretResolver{ctx: ctx, vault: vault.New(nil, map[string]vault.Adapter{"bao": adapter}, logger)}
	result := make(chan error, 1)
	go func() {
		_, err := resolver.Resolve("vault://bao/backend")
		result <- err
	}()

	select {
	case <-requestStarted:
	case <-time.After(time.Second):
		t.Fatal("OpenBao request did not start")
	}
	stop()
	select {
	case err := <-result:
		require.ErrorIs(t, err, vault.ErrUnavailable)
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("shutdown did not cancel the OpenBao request")
	}
}

func TestLoadStartupRuntimeConfigs_HoldsBackUnknownResolver(t *testing.T) {
	logger := newDiscardLogger()
	resolver := vault.New(nil, nil, logger)
	runtimeStore := storage.NewRuntimeConfigStore()
	unavailable := deferredRestAPI("removed", "removed", "vault://removed/key")
	healthy := &models.StoredConfig{UUID: "healthy", Kind: models.KindRestApi, Handle: "healthy"}
	var heldBack []string
	deferred, err := loadStartupRuntimeConfigs([]*models.StoredConfig{unavailable, healthy}, runtimeStore, resolver,
		&fakeRuntimeTransformer{}, &config.RouterConfig{}, false, false, nil,
		func(cfg *models.StoredConfig) { heldBack = append(heldBack, cfg.UUID) }, logger)
	require.NoError(t, err)
	assert.Empty(t, deferred)
	assert.Equal(t, []string{unavailable.UUID}, heldBack)
	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, healthy.Handle))
	assert.True(t, ok)
}

func TestLoadStartupRuntimeConfigs_DoesNotRenderUndeployedArtifacts(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	secretResolver := &fakeSecretResolver{errors: map[string]error{
		"vault://bao/retired": fmt.Errorf("%w: no entry", vault.ErrNotFound),
	}}
	configs := []*models.StoredConfig{
		{
			UUID: "rest-off", Kind: models.KindRestApi, Handle: "disabled", DisplayName: "Disabled", Version: "v1",
			DesiredState:  models.StateUndeployed,
			Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "vault://bao/retired" }}`}},
		},
		{UUID: "rest-on", Kind: models.KindRestApi, Handle: "healthy", DisplayName: "Healthy", Version: "v1",
			DesiredState: models.StateDeployed},
	}

	deferred, err := loadStartupRuntimeConfigs(configs, runtimeStore, secretResolver, &fakeRuntimeTransformer{},
		&config.RouterConfig{}, false, false, nil, nil, newDiscardLogger())

	require.NoError(t, err, "a disabled API with a retired secret must not block startup")
	assert.Empty(t, deferred)
	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "healthy"))
	assert.True(t, ok)
	_, ok = runtimeStore.Get(storage.Key(models.KindRestApi, "disabled"))
	assert.False(t, ok)
}

// testDeferredWait builds a wait on a test clock: every timer fires at once and
// moves the clock forward by its duration. It counts the retries.
func testDeferredWait(wait time.Duration, retry func([]*models.StoredConfig) ([]*models.StoredConfig, error)) (*deferredStartupWait, *int, *[]time.Duration) {
	clock := time.Unix(0, 0)
	retries := 0
	var delays []time.Duration
	return &deferredStartupWait{
		wait: wait,
		log:  newDiscardLogger(),
		now:  func() time.Time { return clock },
		after: func(d time.Duration) <-chan time.Time {
			delays = append(delays, d)
			clock = clock.Add(d)
			ch := make(chan time.Time, 1)
			ch <- clock
			return ch
		},
		retry: func(c []*models.StoredConfig) ([]*models.StoredConfig, error) {
			retries++
			return retry(c)
		},
	}, &retries, &delays
}

func deferredRestAPI(uuid, handle, ref string) *models.StoredConfig {
	return &models.StoredConfig{
		UUID: uuid, Kind: models.KindRestApi, Handle: handle, DisplayName: handle, Version: "v1",
		Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "` + ref + `" }}`}},
	}
}

func TestDeferredStartupWait_LoadsArtifactsOnceTheStoreRecovers(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	resolver := &fakeSecretResolver{errors: map[string]error{
		"vault://bao/a": fmt.Errorf("%w: down", vault.ErrUnavailable),
	}}
	configs := []*models.StoredConfig{deferredRestAPI("rest-1", "needs-bao", "vault://bao/a")}
	deferred, err := loadStartupRuntimeConfigs(configs, runtimeStore, resolver, &fakeRuntimeTransformer{},
		&config.RouterConfig{}, false, false, nil, nil, newDiscardLogger())
	require.NoError(t, err)
	require.Len(t, deferred, 1)

	w, retries, _ := testDeferredWait(time.Minute, func(c []*models.StoredConfig) ([]*models.StoredConfig, error) {
		var still []*models.StoredConfig
		_, err := loadRuntimeConfigs(c, runtimeStore, resolver, &fakeRuntimeTransformer{}, newDiscardLogger(), false, nil,
			func(s *models.StoredConfig) { still = append(still, s) }, nil)
		delete(resolver.errors, "vault://bao/a") // the store comes back after the first retry
		return still, err
	})
	still, err := w.run(deferred)

	require.NoError(t, err)
	assert.Empty(t, still)
	assert.Equal(t, 2, *retries)
	_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "needs-bao"))
	assert.True(t, ok, "the recovered artifact is in the first snapshot")
}

func TestDeferredStartupWait_GivesUpAfterTheWaitWithBackoff(t *testing.T) {
	configs := []*models.StoredConfig{deferredRestAPI("rest-1", "needs-bao", "vault://bao/a")}
	w, retries, delays := testDeferredWait(30*time.Second, func(c []*models.StoredConfig) ([]*models.StoredConfig, error) {
		return c, nil
	})
	still, err := w.run(configs)

	require.NoError(t, err)
	assert.Len(t, still, 1, "what is still deferred is handed to the event listener")
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 5 * time.Second}, *delays)
	assert.Equal(t, 6, *retries)
}

func TestDeferredStartupWait_NoWaitWithoutDeferredArtifactsOrWhenDisabled(t *testing.T) {
	w, retries, _ := testDeferredWait(time.Minute, func(c []*models.StoredConfig) ([]*models.StoredConfig, error) { return c, nil })
	still, err := w.run(nil)
	require.NoError(t, err)
	assert.Empty(t, still)
	assert.Zero(t, *retries)

	configs := []*models.StoredConfig{deferredRestAPI("rest-1", "needs-bao", "vault://bao/a")}
	w, retries, _ = testDeferredWait(0, func(c []*models.StoredConfig) ([]*models.StoredConfig, error) { return c, nil })
	still, err = w.run(configs)
	require.NoError(t, err)
	assert.Len(t, still, 1)
	assert.Zero(t, *retries, "startup_wait = 0 serves at once")
}

func TestDeferredStartupWait_ReturnsALoadFailure(t *testing.T) {
	configs := []*models.StoredConfig{deferredRestAPI("rest-1", "needs-bao", "vault://bao/a")}
	w, _, _ := testDeferredWait(time.Minute, func(c []*models.StoredConfig) ([]*models.StoredConfig, error) {
		return nil, errors.New("render failed")
	})
	_, err := w.run(configs)
	require.EqualError(t, err, "render failed")
}

func TestDeferredStartupWait_StopsOnShutdownSignal(t *testing.T) {
	configs := []*models.StoredConfig{deferredRestAPI("rest-1", "needs-bao", "vault://bao/a")}
	stop := make(chan os.Signal, 1)
	stop <- os.Interrupt
	w := &deferredStartupWait{
		wait: time.Minute, stop: stop, log: newDiscardLogger(), now: time.Now,
		after: func(time.Duration) <-chan time.Time { return nil },
		retry: func(c []*models.StoredConfig) ([]*models.StoredConfig, error) { return c, nil },
	}
	_, err := w.run(configs)
	require.ErrorIs(t, err, errStartupInterrupted)
}

// A gateway that was offline while the control plane rotated a credential holds
// a stored revision naming a retired external entry. It must still start, so
// it can connect and receive the current revision, and the artifact is held
// back rather than deferred: a gone entry is not an outage to wait for.
func TestLoadStartupRuntimeConfigs_HoldsBackArtifactsWhoseExternalSecretIsGone(t *testing.T) {
	for name, cause := range map[string]error{"deleted": vault.ErrNotFound, "access revoked": vault.ErrAccessDenied} {
		t.Run(name, func(t *testing.T) {
			runtimeStore := storage.NewRuntimeConfigStore()
			secretResolver := &fakeSecretResolver{errors: map[string]error{
				"vault://shared/tenant/org/secret/old": fmt.Errorf("%w: vault://shared/tenant/org/secret/old?field=value", cause),
				"local-missing":                        fmt.Errorf("%w: local-missing", cause),
			}}
			configs := []*models.StoredConfig{
				{
					UUID: "rest-1", Kind: models.KindRestApi, Handle: "rotated", DisplayName: "Rotated", Version: "v1",
					Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "vault://shared/tenant/org/secret/old" }}`}},
				},
				{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", DisplayName: "Provider A", Version: "v1"},
			}

			var heldBack []string
			deferred, err := loadStartupRuntimeConfigs(configs, runtimeStore, secretResolver, &fakeRuntimeTransformer{},
				&config.RouterConfig{}, false, false, nil,
				func(c *models.StoredConfig) { heldBack = append(heldBack, c.UUID) }, newDiscardLogger())

			require.NoError(t, err)
			assert.Empty(t, deferred, "a gone entry is not waited for as an outage")
			assert.Equal(t, []string{"rest-1"}, heldBack)
			_, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "rotated"))
			assert.False(t, ok, "the held-back artifact gets no route")
			_, ok = runtimeStore.Get(storage.Key(models.KindLlmProvider, "provider-a"))
			assert.True(t, ok, "unrelated artifacts keep loading")

			// A missing local handle still fails startup, as before.
			local := []*models.StoredConfig{{
				UUID: "rest-2", Kind: models.KindRestApi, Handle: "local", DisplayName: "Local", Version: "v1",
				Configuration: configWithTemplateSpec{Spec: map[string]any{"displayName": `{{ secret "local-missing" }}`}},
			}}
			_, err = loadStartupRuntimeConfigs(local, storage.NewRuntimeConfigStore(), secretResolver, &fakeRuntimeTransformer{},
				&config.RouterConfig{}, false, false, nil, func(*models.StoredConfig) { t.Error("a local handle is not held back") },
				newDiscardLogger())
			assert.ErrorContains(t, err, "failed to render config for startup rest-2")
		})
	}
}

// A deployed Model whose policy names a URL network access control now refuses is
// undeployed and handed to the callback before its endpoints compile, like one
// that reads a refused variable; a Model whose URL is permitted is left alone.
func TestLoadRuntimeConfigsFromExistingAPIConfigurations_UndeploysAccessControlRefusedModel(t *testing.T) {
	params := map[string]any{"type": "object", "properties": map[string]any{
		"endpoint": map[string]any{"type": "string", "format": "uri"},
	}}
	definitions := map[string]models.PolicyDefinition{
		"callout|v1.0.0": {Name: "callout", Version: "v1.0.0", Parameters: &params},
	}
	policy, err := netguard.GuardConfig{Enabled: true}.Build()
	require.NoError(t, err)
	templateengine.SetPostRenderCheck(upstreamguard.New(policy, definitions, newDiscardLogger()).CheckArtifact)
	t.Cleanup(func() { templateengine.SetPostRenderCheck(nil) })

	model := func(uuid, endpoint string) *models.StoredConfig {
		return &models.StoredConfig{
			UUID: uuid, Kind: models.KindModel, Handle: uuid, DisplayName: uuid, Version: "v1.0",
			DesiredState: models.StateDeployed, SourceConfiguration: configWithTemplateSpec{Spec: map[string]any{
				"policies": []any{map[string]any{"name": "callout", "version": "v1", "params": map[string]any{"endpoint": endpoint}}},
			}},
		}
	}
	refused := model("model-metadata", "http://169.254.169.254/latest")
	permitted := model("model-private", "http://10.0.0.5:8080")

	transformer := &fakeRuntimeTransformer{}
	var undeployed []string
	_, err = loadRuntimeConfigsFromExistingAPIConfigurations(
		[]*models.StoredConfig{refused, permitted},
		storage.NewRuntimeConfigStore(), &fakeSecretResolver{}, transformer, newDiscardLogger(), false,
		func(cfg *models.StoredConfig) error {
			undeployed = append(undeployed, cfg.UUID)
			return nil
		},
	)

	require.NoError(t, err)
	assert.Equal(t, []string{"model-metadata"}, undeployed)
	assert.Equal(t, models.StateUndeployed, refused.DesiredState)
	assert.Equal(t, models.StateDeployed, permitted.DesiredState, "positive control")
	assert.Empty(t, transformer.calls, "a Model has no runtime config of its own")
}

func TestStartupDefersModelWithUnavailableSecret(t *testing.T) {
	const ref = "vault://bao/model"
	cfg := &models.StoredConfig{UUID: "model", Handle: "model", Kind: models.KindModel, DesiredState: models.StateDeployed,
		SourceConfiguration: configWithTemplateSpec{Spec: map[string]any{"credential": `{{ secret "vault://bao/model" }}`}}}
	resolver := &fakeSecretResolver{errors: map[string]error{ref: vault.ErrUnavailable}}
	deferred, err := loadStartupRuntimeConfigs([]*models.StoredConfig{cfg}, storage.NewRuntimeConfigStore(), resolver, &fakeRuntimeTransformer{}, nil, false, false, nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, []*models.StoredConfig{cfg}, deferred)
}

func TestStartupEndpointsReuseCompiledConfig(t *testing.T) {
	store := storage.NewRuntimeConfigStore()
	cfg := &models.StoredConfig{Kind: models.KindModelEndpoint, Handle: "gateway"}
	compiled := &models.RuntimeDeployConfig{Context: "/model"}
	store.Set(storage.Key(cfg.Kind, cfg.Handle), compiled)
	transformer := startupEndpoints{store}
	got, err := transformer.Transform(cfg)
	require.NoError(t, err)
	require.Same(t, compiled, got)
	cfg.Handle = "skipped"
	got, err = transformer.Transform(cfg)
	require.NoError(t, err)
	require.Empty(t, got.Routes)
}
