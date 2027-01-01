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

// Copied from gateway-controller (core) cmd/controller/runtime_bootstrap.go —
// unexported helpers in package main can't be imported across module
// boundaries. Generic startup hydration for RestApi/Mcp/LlmProvider/LlmProxy
// kinds only (WebSubApi/WebBrokerApi are excluded here exactly as in core;
// this binary's own kinds don't need runtime-config bootstrap hydration).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
)

func hydrateStoredConfigsFromDatabaseOnStartup(
	configStore *storage.ConfigStore,
	db storage.Storage,
	routerConfig *config.RouterConfig,
	policyDefinitions map[string]models.PolicyDefinition,
	policyVersionResolver utils.PolicyVersionResolver,
	log *slog.Logger,
	skipInvalidDeployments bool,
) error {
	if configStore == nil {
		return nil
	}

	if err := hydrateConfigsByKindForStartup(
		configStore.GetAllByKind(string(api.MCPProxyConfigurationKindMcp)),
		"stored MCP proxy configuration",
		log,
		skipInvalidDeployments,
		func(cfg *models.StoredConfig) error {
			return utils.HydrateStoredMCPConfig(cfg, policyVersionResolver)
		},
	); err != nil {
		return err
	}

	if err := hydrateConfigsByKindForStartup(
		configStore.GetAllByKind(string(api.LLMProviderConfigurationKindLlmProvider)),
		"stored LLM provider configuration",
		log,
		skipInvalidDeployments,
		func(cfg *models.StoredConfig) error {
			return utils.HydrateLLMConfig(cfg, configStore, db, routerConfig, policyDefinitions)
		},
	); err != nil {
		return err
	}

	return hydrateConfigsByKindForStartup(
		configStore.GetAllByKind(string(api.LLMProxyConfigurationKindLlmProxy)),
		"stored LLM proxy configuration",
		log,
		skipInvalidDeployments,
		func(cfg *models.StoredConfig) error {
			return utils.HydrateLLMConfig(cfg, configStore, db, routerConfig, policyDefinitions)
		},
	)
}

func hydrateConfigsByKindForStartup(
	configs []*models.StoredConfig,
	description string,
	log *slog.Logger,
	skipInvalidDeployments bool,
	hydrate func(*models.StoredConfig) error,
) error {
	for _, storedCfg := range configs {
		if err := hydrate(storedCfg); err != nil {
			if log != nil {
				logFn := log.Error
				message := "Failed to hydrate " + description
				if skipInvalidDeployments {
					logFn = log.Warn
					message = "Skipping invalid " + description + " during startup"
				}
				logFn(message,
					slog.String("id", storedCfg.UUID),
					slog.String("handle", storedCfg.Handle),
					slog.Any("error", err))
			}
			if !skipInvalidDeployments {
				return fmt.Errorf("failed to hydrate %s: %w", description, err)
			}
		}
	}

	return nil
}

type startupSecretResolver struct {
	ctx   context.Context
	vault *vault.Router
}

func (r startupSecretResolver) Resolve(reference string) (string, error) {
	if vault.IsExternalRef(reference) && r.ctx.Err() != nil {
		return "", fmt.Errorf("%w: startup secret read: %w", vault.ErrUnavailable, r.ctx.Err())
	}
	return r.vault.Get(r.ctx, reference)
}

func loadRuntimeConfigsFromExistingAPIConfigurations(
	loadedConfigs []*models.StoredConfig,
	runtimeStore *storage.RuntimeConfigStore,
	secretResolver funcs.SecretResolver,
	transformer models.ConfigTransformer,
	log *slog.Logger,
	skipInvalidDeployments bool,
	onEnvRefused func(*models.StoredConfig) error,
	onUnavailable func(*models.StoredConfig),
	onHeldBack func(*models.StoredConfig),
) (int, error) {
	if runtimeStore == nil || transformer == nil {
		return 0, nil
	}

	loadedCount := 0
	for _, apiConfig := range loadedConfigs {
		if apiConfig == nil || !supportsRuntimeBootstrapKind(apiConfig.Kind) {
			continue
		}

		if apiConfig.DesiredState == models.StateUndeployed {
			continue
		}

		if secretResolver != nil {
			if err := templateengine.RenderSpec(apiConfig, secretResolver, log); err != nil {
				// Same as core: an artifact that reads an environment variable outside
				// the env access allow list is undeployed; other artifacts keep loading.
				if funcs.IsEnvAccessError(err) {
					utils.UndeployEnvRefusedAtStartup(apiConfig, onEnvRefused, log)
					continue
				}
				var secretErr *funcs.SecretError
				if onHeldBack != nil && errors.As(err, &secretErr) && vault.IsExternalRef(secretErr.Key) &&
					(errors.Is(err, vault.ErrNotFound) || errors.Is(err, vault.ErrAccessDenied) ||
						errors.Is(err, vault.ErrResolverNotConfigured)) {
					if log != nil {
						log.Warn("An external secret is missing or unreadable; holding back the artifact",
							slog.String("api_id", apiConfig.UUID), slog.Any("error", err))
					}
					onHeldBack(apiConfig)
					continue
				}
				// A secret store outage is not a bad config: hold the artifact
				// back and let the caller retry it once the store recovers.
				if onUnavailable != nil && errors.Is(err, vault.ErrUnavailable) {
					if log != nil {
						log.Warn("Secret store unavailable during startup load; deferring the artifact",
							slog.String("api_id", apiConfig.UUID),
							slog.Any("error", err))
					}
					onUnavailable(apiConfig)
					continue
				}
				if log != nil {
					if skipInvalidDeployments {
						log.Warn("Template rendering failed during startup load, skipping",
							slog.String("api_id", apiConfig.UUID),
							slog.Any("error", err),
						)
					} else {
						log.Error("Template rendering failed during startup load",
							slog.String("api_id", apiConfig.UUID),
							slog.Any("error", err),
						)
					}
				}
				if skipInvalidDeployments {
					continue
				}
				return loadedCount, fmt.Errorf("failed to render config for startup %s: %w", apiConfig.UUID, err)
			}
		}

		rdc, err := transformer.Transform(apiConfig)
		if err != nil {
			if log != nil {
				if skipInvalidDeployments {
					log.Warn("Failed to transform API config at startup",
						slog.String("api_id", apiConfig.UUID),
						slog.String("kind", apiConfig.Kind),
						slog.Any("error", err))
				} else {
					log.Error("Failed to transform API config at startup",
						slog.String("api_id", apiConfig.UUID),
						slog.String("kind", apiConfig.Kind),
						slog.Any("error", err))
				}
			}
			if skipInvalidDeployments {
				continue
			}
			return loadedCount, fmt.Errorf(
				"failed to transform startup config %s (%s): %w",
				apiConfig.UUID,
				apiConfig.Kind,
				err,
			)
		}

		runtimeStore.Set(storage.Key(apiConfig.Kind, apiConfig.Handle), rdc)
		loadedCount++
	}

	return loadedCount, nil
}

func supportsRuntimeBootstrapKind(kind string) bool {
	switch kind {
	case models.KindRestApi, models.KindMcp, models.KindLlmProvider, models.KindLlmProxy:
		return true
	default:
		return false
	}
}

const (
	deferredRetryInitial = time.Second
	deferredRetryMax     = 10 * time.Second
)

// deferredStartupWait retries the artifacts the startup load deferred because
// a secret store was unavailable, before the controller serves xDS. Until xDS
// is served, a router and policy engine that were already running keep the
// configuration they last received, so a controller restart during a short
// store outage leaves those routes serving instead of replacing them with a
// snapshot that lacks them. After the wait the controller starts anyway, and
// the event listener applies whatever is still deferred once the store
// recovers. Mirrors the core gateway-controller's wait.
type deferredStartupWait struct {
	wait  time.Duration
	stop  <-chan struct{}
	log   *slog.Logger
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
	// retry renders the given artifacts into the runtime store again and
	// returns the ones still deferred.
	retry func([]*models.StoredConfig) ([]*models.StoredConfig, error)
}

// run returns the artifacts still deferred when the wait ends, or the error
// of a retry that failed the way a startup load fails.
func (w *deferredStartupWait) run(deferred []*models.StoredConfig) ([]*models.StoredConfig, error) {
	if len(deferred) == 0 || w.wait <= 0 {
		return deferred, nil
	}
	if w.log != nil {
		w.log.Warn("Waiting for the secret store before serving xDS; connected routers keep their last configuration meanwhile",
			slog.Int("deferred", len(deferred)), slog.Duration("startup_wait", w.wait))
	}
	deadline := w.now().Add(w.wait)
	interval := deferredRetryInitial
	for {
		remaining := deadline.Sub(w.now())
		if remaining <= 0 {
			if w.log != nil {
				w.log.Warn("Secret store still unavailable after the startup wait; serving xDS without the deferred artifacts",
					slog.Int("deferred", len(deferred)), slog.Duration("startup_wait", w.wait))
			}
			return deferred, nil
		}
		select {
		case <-w.stop:
			return deferred, context.Canceled
		case <-w.after(min(interval, remaining)):
		}
		interval = min(interval*2, deferredRetryMax)
		still, err := w.retry(deferred)
		if err != nil {
			return still, err
		}
		if len(still) < len(deferred) && w.log != nil {
			w.log.Info("Deferred artifacts loaded after the secret store recovered",
				slog.Int("loaded", len(deferred)-len(still)), slog.Int("still_deferred", len(still)))
		}
		deferred = still
		if len(deferred) == 0 {
			return nil, nil
		}
	}
}
