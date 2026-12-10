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
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

type outageResolver struct{ unavailable map[string]bool }

func (r outageResolver) Resolve(handle string) (string, error) {
	if r.unavailable[handle] {
		return "", fmt.Errorf("%w: request to openbao failed", vault.ErrUnavailable)
	}
	return "resolved-" + handle, nil
}

type specConfig struct {
	Spec map[string]any `json:"spec"`
}

type recordingTransformer struct{}

func (recordingTransformer) Transform(cfg *models.StoredConfig) (*models.RuntimeDeployConfig, error) {
	return &models.RuntimeDeployConfig{Metadata: models.Metadata{UUID: cfg.UUID, Kind: cfg.Kind, Handle: cfg.Handle}}, nil
}

func TestLoadRuntimeConfigs_DefersArtifactsWhenSecretStoreIsUnavailable(t *testing.T) {
	runtimeStore := storage.NewRuntimeConfigStore()
	configs := []*models.StoredConfig{
		{
			UUID: "rest-1", Kind: models.KindRestApi, Handle: "needs-bao", Version: "v1",
			Configuration: specConfig{Spec: map[string]any{"displayName": `{{ secret "kv://bao/apps/backend" }}`}},
		},
		{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", Version: "v1"},
	}
	var deferred []*models.StoredConfig

	// skip_invalid_deployments_on_startup is off: an outage must still not stop startup.
	loaded, err := loadRuntimeConfigsFromExistingAPIConfigurations(configs, runtimeStore,
		outageResolver{unavailable: map[string]bool{"kv://bao/apps/backend": true}}, recordingTransformer{},
		slog.New(slog.NewTextHandler(io.Discard, nil)), false, nil,
		func(c *models.StoredConfig) { deferred = append(deferred, c) })

	if err != nil {
		t.Fatalf("startup load failed on a secret store outage: %v", err)
	}
	if loaded != 1 {
		t.Fatalf("loaded = %d, want 1", loaded)
	}
	if len(deferred) != 1 || deferred[0].UUID != "rest-1" {
		t.Fatalf("deferred = %v, want only rest-1", deferred)
	}
	if _, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "needs-bao")); ok {
		t.Fatal("the deferred artifact was loaded unresolved")
	}
	if _, ok := runtimeStore.Get(storage.Key(models.KindLlmProvider, "provider-a")); !ok {
		t.Fatal("unrelated artifacts must keep loading")
	}
}

func TestLoadRuntimeConfigs_OtherRenderErrorsStillFailStartup(t *testing.T) {
	configs := []*models.StoredConfig{{
		UUID: "rest-1", Kind: models.KindRestApi, Handle: "broken", Version: "v1",
		Configuration: specConfig{Spec: map[string]any{"displayName": `{{ secret "missing" `}},
	}}
	deferred := 0
	_, err := loadRuntimeConfigsFromExistingAPIConfigurations(configs, storage.NewRuntimeConfigStore(),
		outageResolver{}, recordingTransformer{}, slog.New(slog.NewTextHandler(io.Discard, nil)), false, nil,
		func(*models.StoredConfig) { deferred++ })
	if err == nil {
		t.Fatal("a malformed template must still fail startup")
	}
	if deferred != 0 {
		t.Fatal("only secret store outages are deferred")
	}
}
