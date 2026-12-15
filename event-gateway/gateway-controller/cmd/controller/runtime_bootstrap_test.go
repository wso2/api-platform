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
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

type outageResolver struct{ failures map[string]error }

func (r outageResolver) Resolve(handle string) (string, error) {
	if err := r.failures[handle]; err != nil {
		return "", err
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
			Configuration: specConfig{Spec: map[string]any{"displayName": `{{ secret "vault://bao/apps/backend" }}`}},
		},
		{UUID: "provider-1", Kind: models.KindLlmProvider, Handle: "provider-a", Version: "v1"},
	}
	var deferred []*models.StoredConfig
	resolver := outageResolver{failures: map[string]error{"vault://bao/apps/backend": vault.ErrUnavailable}}

	// skip_invalid_deployments_on_startup is off: an outage must still not stop startup.
	loaded, err := loadRuntimeConfigsFromExistingAPIConfigurations(configs, runtimeStore,
		resolver, recordingTransformer{},
		slog.New(slog.NewTextHandler(io.Discard, nil)), false, nil,
		func(c *models.StoredConfig) { deferred = append(deferred, c) }, nil)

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

	delete(resolver.failures, "vault://bao/apps/backend")
	loaded, err = loadRuntimeConfigsFromExistingAPIConfigurations(deferred, runtimeStore,
		resolver, recordingTransformer{}, nil, false, nil, nil, nil)
	if err != nil || loaded != 1 {
		t.Fatalf("after recovery loaded %d, error %v; want the deferred artifact loaded", loaded, err)
	}
	if _, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "needs-bao")); !ok {
		t.Fatal("the deferred artifact must load after the resolver recovers")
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
		func(*models.StoredConfig) { deferred++ }, nil)
	if err == nil {
		t.Fatal("a malformed template must still fail startup")
	}
	if deferred != 0 {
		t.Fatal("only secret store outages are deferred")
	}
}

func TestLoadRuntimeConfigs_HoldsBackMissingOrUnreadableExternalSecret(t *testing.T) {
	for _, secretErr := range []error{vault.ErrNotFound, vault.ErrAccessDenied, vault.ErrResolverNotConfigured} {
		t.Run(secretErr.Error(), func(t *testing.T) {
			configs := []*models.StoredConfig{
				{
					UUID: "rest-1", Kind: models.KindRestApi, Handle: "missing-secret", Version: "v1",
					Configuration: specConfig{Spec: map[string]any{"displayName": `{{ secret "vault://bao/apps/backend" }}`}},
				},
				{UUID: "rest-2", Kind: models.KindRestApi, Handle: "unrelated", Version: "v1"},
			}
			runtimeStore := storage.NewRuntimeConfigStore()
			var held []*models.StoredConfig
			loaded, err := loadRuntimeConfigsFromExistingAPIConfigurations(configs, runtimeStore,
				outageResolver{failures: map[string]error{"vault://bao/apps/backend": secretErr}},
				recordingTransformer{}, nil, false, nil,
				func(*models.StoredConfig) { t.Fatal("a missing or denied reference must not be retried as an outage") },
				func(c *models.StoredConfig) { held = append(held, c) })
			if err != nil || loaded != 1 || len(held) != 1 || held[0] != configs[0] {
				t.Fatalf("loaded %d, held %v, error %v; want only the unrelated artifact loaded", loaded, held, err)
			}
			if _, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "missing-secret")); ok {
				t.Fatal("the affected artifact must not get a runtime route")
			}
			if _, ok := runtimeStore.Get(storage.Key(models.KindRestApi, "unrelated")); !ok {
				t.Fatal("the unrelated artifact must still get a runtime route")
			}
		})
	}
}

func TestLoadRuntimeConfigs_LocalMissingSecretRemainsAnError(t *testing.T) {
	configs := []*models.StoredConfig{{
		UUID: "rest-1", Kind: models.KindRestApi, Handle: "missing-local-secret", Version: "v1",
		Configuration: specConfig{Spec: map[string]any{"displayName": `{{ secret "missing-local-secret" }}`}},
	}}
	_, err := loadRuntimeConfigsFromExistingAPIConfigurations(configs, storage.NewRuntimeConfigStore(),
		outageResolver{failures: map[string]error{"missing-local-secret": vault.ErrNotFound}}, recordingTransformer{},
		nil, false, nil, nil, func(*models.StoredConfig) { t.Fatal("only external references are held back") })
	if !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("got %v, want missing local secret error", err)
	}
}

func TestStartupSecretResolver_DefersExternalReadsAtZeroWait(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now())
	defer cancel()
	// The resolver is deliberately missing. Zero wait should defer the read
	// without entering the vault or classifying it as a missing resolver.
	resolver := startupSecretResolver{ctx: ctx, vault: vault.New(nil, nil, nil)}
	_, err := resolver.Resolve("vault://bao/backend")
	if !errors.Is(err, vault.ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want a deferred external read", err)
	}
}
