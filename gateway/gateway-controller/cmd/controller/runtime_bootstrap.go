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
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/transform"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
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

type startupEndpoints struct{ store *storage.RuntimeConfigStore }

func (s startupEndpoints) Transform(cfg *models.StoredConfig) (*models.RuntimeDeployConfig, error) {
	if rdc, ok := s.store.Get(storage.Key(cfg.Kind, cfg.Handle)); ok {
		return rdc, nil
	}
	// A skipped invalid endpoint must have no routes in the first snapshot.
	return &models.RuntimeDeployConfig{}, nil
}

// startupSecretResolver binds external reads to the startup budget.
type startupSecretResolver struct {
	ctx   context.Context
	vault *vault.Router
}

func (r startupSecretResolver) Resolve(reference string) (string, error) {
	value, _, _, err := r.ResolveTracked(reference)
	return value, err
}

func (r startupSecretResolver) ResolveTracked(reference string) (string, string, string, error) {
	if vault.IsExternalRef(reference) && r.ctx.Err() != nil {
		return "", "", "", fmt.Errorf("%w: startup secret read: %w", vault.ErrUnavailable, r.ctx.Err())
	}
	return r.vault.GetTracked(r.ctx, reference)
}

// loadStartupRuntimeConfigs loads the stored artifacts into runtimeStore at
// startup and logs what the loaded set implies. It runs before the initial
// router snapshot: loading renders each artifact, and one the gateway
// configuration refuses (an environment variable outside policy_engine.env_access,
// or a URL network access control does not permit) is undeployed and handed to
// onRefused to persist, so the first snapshot never routes it. One whose
// vault:// secret is gone or no longer readable is handed to onHeldBack.
func loadStartupRuntimeConfigs(
	loadedAPIs []*models.StoredConfig,
	runtimeStore *storage.RuntimeConfigStore,
	secretResolver funcs.SecretResolver,
	transformer models.ConfigTransformer,
	routerConfig *config.RouterConfig,
	gatewayJWKSEnabled bool,
	skipInvalidDeployments bool,
	onRefused func(*models.StoredConfig) error,
	onHeldBack func(*models.StoredConfig),
	log *slog.Logger,
) ([]*models.StoredConfig, error) {
	refused, heldBack := 0, 0
	var deferred []*models.StoredConfig
	loadedCount, err := loadRuntimeConfigs(
		loadedAPIs, runtimeStore, secretResolver, transformer, log, skipInvalidDeployments,
		func(c *models.StoredConfig) error {
			refused++
			if onRefused == nil {
				return nil
			}
			return onRefused(c)
		},
		func(c *models.StoredConfig) { deferred = append(deferred, c) },
		func(c *models.StoredConfig) {
			heldBack++
			if onHeldBack != nil {
				onHeldBack(c)
			}
		},
	)
	if err != nil {
		return nil, err
	}
	if log == nil {
		return deferred, nil
	}
	log.Info("Loaded runtime configs from API configurations",
		slog.Int("total_apis", len(loadedAPIs)),
		slog.Int("configs_loaded", loadedCount),
		slog.Int("undeployed_as_refused", refused),
		slog.Int("deferred_secret_store_unavailable", len(deferred)),
		slog.Int("held_back_external_secret_gone", heldBack))
	warnMtlsAPIsWithoutDedicatedHostname(loadedAPIs, routerConfig, log)
	if gatewayJWKSEnabled && runtimeStore != nil {
		if conflicts := transform.GatewayJWKSConflicts(runtimeStore.GetAll()); len(conflicts) > 0 {
			log.Warn("Deployed routes use the gateway JWKS path and are shadowed by the gateway JWKS endpoint; "+
				"move them to another path, or set [signing] jwks_endpoint_enabled = false to keep serving them",
				slog.String("path", constants.GatewayJWKSPath),
				slog.Any("routes", conflicts))
		}
	}
	return deferred, nil
}

// externalRefGone reports whether err is a vault:// reference whose entry no
// longer exists, cannot be read, or names a resolver no longer configured. Local
// handles are not covered: a missing local secret still fails as before.
func externalRefGone(err error) bool {
	var se *funcs.SecretError
	if !errors.As(err, &se) || !vault.IsExternalRef(se.Key) {
		return false
	}
	return errors.Is(err, vault.ErrNotFound) || errors.Is(err, vault.ErrAccessDenied) ||
		errors.Is(err, vault.ErrResolverNotConfigured)
}

func loadRuntimeConfigsFromExistingAPIConfigurations(
	loadedConfigs []*models.StoredConfig,
	runtimeStore *storage.RuntimeConfigStore,
	secretResolver funcs.SecretResolver,
	transformer models.ConfigTransformer,
	log *slog.Logger,
	skipInvalidDeployments bool,
	onEnvRefused func(*models.StoredConfig) error,
) (int, error) {
	return loadRuntimeConfigs(loadedConfigs, runtimeStore, secretResolver, transformer, log,
		skipInvalidDeployments, onEnvRefused, nil, nil)
}

// loadRuntimeConfigs renders and transforms each stored artifact into
// runtimeStore. An artifact whose secrets could not be read because a secret
// store was unavailable is handed to onUnavailable and left out, whatever
// skipInvalidDeployments says: one store outage must not stop the gateway or
// take unrelated APIs offline. With a nil onUnavailable it is treated like any
// other render failure.
func loadRuntimeConfigs(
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

	// A Model is compiled into its endpoints rather than loaded on its own, so the
	// loop below never renders one. A Model the gateway configuration refuses is
	// undeployed first, so its endpoints compile without it and the undeploy is
	// persisted like any other artifact's.
	if secretResolver != nil {
		prepareStartupModels(loadedConfigs, secretResolver, onEnvRefused, onUnavailable, onHeldBack, log)
	}

	loadedCount := 0
	for _, apiConfig := range loadedConfigs {
		if apiConfig == nil || !supportsRuntimeBootstrapKind(apiConfig.Kind) {
			continue
		}
		// An undeployed artifact gets no route or policy chain, so it is not
		// rendered: a retired or unreadable secret it still references must
		// not block startup.
		if apiConfig.DesiredState == models.StateUndeployed {
			continue
		}

		if secretResolver != nil {
			if err := templateengine.RenderSpec(apiConfig, secretResolver, log); err != nil {
				// A stored artifact the gateway configuration now refuses — it reads
				// an environment variable outside the env access allow list, or names
				// a URL network access control does not permit — is undeployed rather
				// than failing startup or being left with a route but no policy chain,
				// whatever skipInvalidDeployments says. Other artifacts keep loading.
				if upstreamguard.IsArtifactRefusal(err) {
					utils.UndeployRefusedAtStartup(apiConfig, onEnvRefused, upstreamguard.RefusalReason(err), log)
					continue
				}
				// The control plane retires an external entry once it has sent a
				// revision that no longer names it, so a gateway that was offline
				// meanwhile still holds the old reference. Holding the artifact
				// back lets the gateway start and receive the current revision,
				// instead of exiting before it can connect. It is not an outage,
				// so it is not waited for.
				if onHeldBack != nil && externalRefGone(err) {
					if log != nil {
						log.Warn("An external secret the stored artifact names is gone or no longer readable; holding the artifact back until the control plane sends a current revision",
							slog.String("api_id", apiConfig.UUID),
							slog.String("kind", apiConfig.Kind),
							slog.Any("error", err))
					}
					onHeldBack(apiConfig)
					continue
				}
				if onUnavailable != nil && errors.Is(err, vault.ErrUnavailable) {
					if log != nil {
						log.Warn("Secret store unavailable during startup load; deferring the artifact until it recovers",
							slog.String("api_id", apiConfig.UUID),
							slog.String("kind", apiConfig.Kind),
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
			if onUnavailable != nil && errors.Is(err, vault.ErrUnavailable) {
				// Retry from the source, never from a rendered copy.
				if apiConfig.Kind == models.KindModelEndpoint && apiConfig.SourceConfiguration != nil {
					apiConfig.Configuration = apiConfig.SourceConfiguration
				}
				onUnavailable(apiConfig)
				continue
			}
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

// prepareStartupModels runs before endpoint compilation. Models have no
// independent runtime config but need the same retry and refusal handling.
func prepareStartupModels(configs []*models.StoredConfig, secretResolver funcs.SecretResolver,
	onRefused func(*models.StoredConfig) error, onUnavailable, onHeldBack func(*models.StoredConfig), log *slog.Logger) {
	for _, cfg := range configs {
		if cfg == nil || cfg.Kind != models.KindModel || cfg.DesiredState != models.StateDeployed {
			continue
		}
		source := cfg.SourceConfiguration
		if source == nil {
			source = cfg.Configuration
		}
		holder := &models.StoredConfig{UUID: cfg.UUID, Kind: cfg.Kind, Handle: cfg.Handle, Configuration: source}
		if err := templateengine.RenderSpec(holder, secretResolver, nil); err != nil && upstreamguard.IsArtifactRefusal(err) {
			utils.UndeployRefusedAtStartup(cfg, onRefused, upstreamguard.RefusalReason(err), log)
		} else if errors.Is(err, vault.ErrUnavailable) && onUnavailable != nil {
			onUnavailable(cfg)
		} else if err != nil && onHeldBack != nil && externalRefGone(err) {
			onHeldBack(cfg)
		} else if err == nil {
			cfg.SecretRevisions = holder.SecretRevisions
		}
	}
}

// supportsRuntimeBootstrapKind reports whether a stored kind compiles into a
// runtime config of its own at startup. A model endpoint does, from the Models
// naming it, which the store has loaded by then; a Model contributes to its
// endpoints' configs and has none of its own.
func supportsRuntimeBootstrapKind(kind string) bool {
	switch kind {
	case models.KindRestApi, models.KindMcp, models.KindLlmProvider, models.KindLlmProxy, models.KindAgent, models.KindGraphQLApi,
		models.KindModelEndpoint:
		return true
	default:
		return false
	}
}

// warnMtlsAPIsWithoutDedicatedHostname logs one warning per stored mtls-auth
// API that router.downstream_tls.mtls_requires_dedicated_hostname would refuse
// to deploy. Such an API keeps being served. Pass rendered configurations.
// With client_certificate_request all_connections the requirement has no
// effect, and one warning says so instead.
func warnMtlsAPIsWithoutDedicatedHostname(configs []*models.StoredConfig, routerConfig *config.RouterConfig, log *slog.Logger) {
	if log == nil || routerConfig == nil || !routerConfig.DownstreamTLS.MtlsRequiresDedicatedHostname {
		return
	}
	if routerConfig.DownstreamTLS.AsksAllConnections() {
		log.Warn("router.downstream_tls.mtls_requires_dedicated_hostname has no effect while " +
			"router.downstream_tls.client_certificate_request is all_connections")
		return
	}
	if !routerConfig.HTTPSEnabled {
		return
	}
	for _, cfg := range configs {
		if cfg == nil || cfg.Kind != models.KindRestApi {
			continue
		}
		restCfg, ok := cfg.Configuration.(api.RestAPI)
		if !ok {
			continue
		}
		found := config.UndedicatedHostnames(restCfg, routerConfig.VHosts)
		if len(found) == 0 {
			continue
		}
		settings := make([]string, 0, len(found))
		for _, h := range found {
			settings = append(settings, h.Setting)
		}
		log.Warn(fmt.Sprintf("mtls-auth API %s has no dedicated hostname; the HTTPS listener asks every connection "+
			"for a client certificate; update it to set %s", cfg.Handle, strings.Join(settings, " and ")),
			slog.String("handle", cfg.Handle),
			slog.String("id", cfg.UUID))
	}
}

// installArtifactAccessControl installs controller.server.network_security.access_control
// as RenderSpec's post-render check, or clears the check when it is disabled. It
// returns an error for an invalid configuration, which cfg.Validate has normally
// rejected already.
func installArtifactAccessControl(cfg *config.Config, policyDefinitions map[string]models.PolicyDefinition, log *slog.Logger) error {
	policy, enabled, err := cfg.ArtifactAccessControlPolicy()
	if err != nil {
		return err
	}
	if !enabled {
		templateengine.SetPostRenderCheck(nil)
		log.Info("Network access control for artifact URLs is disabled")
		return nil
	}
	guard := upstreamguard.New(policy, policyDefinitions, log)
	templateengine.SetPostRenderCheck(guard.CheckArtifact)
	ac := cfg.Controller.Server.NetworkSecurity.AccessControl
	log.Info("Network access control for artifact URLs is enabled",
		slog.String("mode", ac.Mode),
		slog.Int("hostname_patterns", len(ac.Hostnames)),
		slog.Bool("deny_private_networks", ac.DenyPrivateNetworks))
	return nil
}

// deferredStartupWait retries the artifacts the startup load deferred because
// a secret store was unavailable, before the controller serves xDS. Until xDS
// is served, a router and policy engine that were already running keep the
// configuration they last received, so a controller restart during a short
// store outage leaves those routes serving instead of replacing them with a
// snapshot that lacks them. After the wait the controller starts anyway, and
// the event listener applies whatever is still deferred once the store
// recovers.
type deferredStartupWait struct {
	wait  time.Duration
	stop  <-chan os.Signal
	log   *slog.Logger
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
	// retry renders the given artifacts into the runtime store again and
	// returns the ones still deferred.
	retry func([]*models.StoredConfig) ([]*models.StoredConfig, error)
}

// run returns the artifacts still deferred when the wait ends. It returns
// errStartupInterrupted on a shutdown signal, and the error of a retry that
// failed the way a startup load fails.
func (w *deferredStartupWait) run(deferred []*models.StoredConfig) ([]*models.StoredConfig, error) {
	if len(deferred) == 0 || w.wait <= 0 {
		return deferred, nil
	}
	if w.log != nil {
		w.log.Warn("Waiting for the secret store before serving xDS; connected routers keep their last configuration meanwhile",
			slog.Int("deferred", len(deferred)), slog.Duration("startup_wait", w.wait))
	}
	deadline := w.now().Add(w.wait)
	interval := startupRetryInitial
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
			return deferred, errStartupInterrupted
		case <-w.after(min(interval, remaining)):
		}
		interval = min(interval*2, startupRetryMax)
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
