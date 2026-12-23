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

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/common/webhooksecret"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/adminserver"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/apikeyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/encryption"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/encryption/aesgcm"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/eventlistener"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/lazyresourcexds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/secrets"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/subscriptionxds"

	"github.com/wso2/api-platform/common/authenticators"
	commonmodels "github.com/wso2/api-platform/common/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/handlers"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/middleware"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/certmetrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/controlplane"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/counters"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/immutable"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/logger"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/policyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/agent"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/budget"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/restapi"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage/observe"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/transform"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/version"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xds"
	"github.com/wso2/api-platform/httpkit/httpclient"
	gohttpkit "github.com/wso2/api-platform/httpkit/middleware"
)

// API base paths for the gateway-controller HTTP surfaces.
// These must stay in sync with the `servers.url` values in the OpenAPI specs
// (api/management-openapi.yaml and api/admin-openapi.yaml).
const (
	managementAPIBasePath = "/api/management/v1"
	adminAPIBasePath      = "/api/admin/v1"
)

func toBackendConfig(cfg *config.Config) storage.BackendConfig {
	pg := cfg.Controller.Storage.EffectivePostgresConfig()
	ms := cfg.Controller.Storage.EffectiveSQLServerConfig()
	return storage.BackendConfig{
		Type:       cfg.Controller.Storage.Type,
		SQLitePath: cfg.Controller.Storage.EffectiveSQLitePath(),
		Postgres: storage.PostgresConnectionConfig{
			DSN:             pg.DSN,
			Host:            pg.Host,
			Port:            pg.Port,
			Database:        pg.Database,
			User:            pg.User,
			Password:        pg.Password,
			SSLMode:         pg.SSLMode,
			ConnectTimeout:  pg.ConnectTimeout,
			MaxOpenConns:    pg.MaxOpenConns,
			MaxIdleConns:    pg.MaxIdleConns,
			ConnMaxLifetime: pg.ConnMaxLifetime,
			ConnMaxIdleTime: pg.ConnMaxIdleTime,
			ApplicationName: pg.ApplicationName,
		},
		SQLServer: storage.SQLServerConnectionConfig{
			DSN:                    ms.DSN,
			Host:                   ms.Host,
			Port:                   ms.Port,
			Database:               ms.Database,
			User:                   ms.User,
			Password:               ms.Password,
			Encrypt:                cfg.Controller.Storage.SQLServerEncrypt(),
			TrustServerCertificate: cfg.Controller.Storage.SQLServerTrustServerCertificate(),
			ConnectTimeout:         ms.ConnectTimeout,
			MaxOpenConns:           ms.MaxOpenConns,
			MaxIdleConns:           ms.MaxIdleConns,
			ConnMaxLifetime:        ms.ConnMaxLifetime,
			ConnMaxIdleTime:        ms.ConnMaxIdleTime,
			ApplicationName:        ms.ApplicationName,
		},
		GatewayID: cfg.Controller.Server.GatewayID,
	}
}

// stringSliceFlag collects a repeatable string flag into a slice, preserving the
// order in which the flags were supplied on the command line.
type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ", ") }

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func main() {
	// Parse command-line flags. -config is repeatable: files are merged in the
	// order given with last-wins precedence (a key set in a later file overrides
	// the same key from an earlier file).
	var configPaths stringSliceFlag
	flag.Var(&configPaths, "config",
		"Path to a configuration file (required; repeatable, merged in order with last-wins precedence)")
	flag.Parse()

	// Validate that at least one config file is provided
	if len(configPaths) == 0 {
		fmt.Fprintf(os.Stderr, "Error: -config flag is required\n")
		fmt.Fprintf(os.Stderr, "Usage: %s -config <path-to-config.toml> [-config <overlay.toml> ...]\n", os.Args[0])
		os.Exit(1)
	}

	// Load configuration
	cfg, err := config.LoadConfig(configPaths...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load configuration from %s: %v\n", strings.Join(configPaths, ", "), err)
		os.Exit(1)
	}

	// Initialize metrics based on configuration
	// This must be done before any metrics are used to ensure no-op behavior when disabled
	metrics.SetEnabled(cfg.Controller.Metrics.Enabled)
	metrics.Init() // Initialize metrics immediately so they're available throughout the codebase

	// Initialize logger with config
	log := logger.NewLogger(logger.Config{
		Level:  cfg.Controller.Logging.Level,
		Format: cfg.Controller.Logging.Format,
	})

	log.Info("Starting Gateway-Controller",
		slog.String("version", version.Version),
		slog.String("git_commit", version.GitCommit),
		slog.String("build_date", version.BuildDate),
		slog.Any("config_files", []string(configPaths)),
		slog.String("storage_type", cfg.Controller.Storage.Type),
		slog.Bool("access_logs_enabled", cfg.Router.AccessLogs.Enabled),
		slog.String("control_plane_host", cfg.Controller.ControlPlane.Host),
		slog.Bool("control_plane_token_configured", cfg.Controller.ControlPlane.Token != ""),
		slog.Bool("skip_invalid_deployments_on_startup", cfg.Controller.Server.SkipInvalidDeploymentsOnStartup),
	)

	// Install the {{ env }} access policy for artifact specs before anything
	// renders an artifact (startup bootstrap, REST handlers, control-plane events).
	if err := cfg.InstallArtifactEnvAccessPolicy(log); err != nil {
		log.Error("Invalid artifact env access configuration", slog.Any("error", err))
		os.Exit(1)
	}

	// The health checker answers the admin health endpoints.
	healthChecker, err := newHealthChecker(cfg, log)
	if err != nil {
		log.Error("Failed to set up health checks", slog.Any("error", err))
		os.Exit(1)
	}

	// Shutdown signals are caught from here on, so one arriving while startup waits for
	// the database stops the controller cleanly.
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	if !cfg.Controller.Auth.Basic.Enabled && !cfg.Controller.Auth.IDP.Enabled {
		log.Warn("No authentication configured: both basic auth and IDP are disabled. Gateway Controller API will allow all requests without authentication")
	}
	// Authentication depends only on configuration, so it is built up front: the admin
	// server needs it before anything that depends on the database starts.
	authConfig, authMiddleWare, err := newAuthentication(cfg, log)
	if err != nil {
		log.Error("Failed to set up authentication", slog.Any("error", err))
		os.Exit(1)
	}

	if cfg.Router.DownstreamTLS.ClientCertificateHeader.TrustAny {
		log.Warn("client certificate header is trusted from any connection (trust_any = true); " +
			"every request may impersonate any client on a network that is not fully trusted")
	}

	// In immutable mode, delete any stale SQLite files before opening the DB to
	// guarantee a fresh, reproducible state on every boot.
	if cfg.ImmutableGateway.Enabled {
		log.Info("Immutable gateway mode enabled — removing existing SQLite files for fresh start",
			slog.String("path", cfg.Controller.Storage.EffectiveSQLitePath()))
		if err := immutable.ResetSQLiteFiles(cfg.Controller.Storage.EffectiveSQLitePath(), log); err != nil {
			log.Error("Failed to reset SQLite files for immutable mode", slog.Any("error", err))
			os.Exit(1)
		}
	}

	// Initialize storage based on type. A network database is not connected to here;
	// startup waits for it below, while health is already served.
	// One window records the outcome of every database operation of the controller, on
	// the main pool and on the EventHub pool, so the database health check judges the
	// database from all of its traffic.
	dbWindow := observe.NewWindow(cfg.Controller.Health.Database.FailureWindow, nil)
	backendCfg := toBackendConfig(cfg)
	backendCfg.Window = dbWindow
	var db storage.Storage
	db, err = storage.Open(backendCfg, log)
	if err != nil {
		if strings.EqualFold(cfg.Controller.Storage.Type, "sqlite") && errors.Is(err, storage.ErrDatabaseLocked) {
			log.Error("Database is locked by another process",
				slog.String("database_path", cfg.Controller.Storage.EffectiveSQLitePath()),
				slog.String("troubleshooting", "Check if another gateway-controller instance is running or remove stale WAL files"))
			os.Exit(1)
		}
		log.Error("Failed to initialize database storage",
			slog.String("type", cfg.Controller.Storage.Type),
			slog.Any("error", err))
		os.Exit(1)
	}
	defer db.Close()
	startup := &startupGate{}
	controllerAdminServer, exitCode, ok := serveHealthWhileWaiting(cfg, log, healthChecker, db, dbWindow, startup,
		authMiddleWare, quit)
	if !ok {
		os.Exit(exitCode)
	}

	// Initialize EventHub for multi-replica sync (requires persistent storage)
	var eventHubInstance eventhub.EventHub
	var eventHubStorage storage.Storage
	// Create separate storage connection for EventHub (avoids SQLite lock contention)
	ehBackendCfg := toBackendConfig(cfg)
	ehBackendCfg.Window = dbWindow
	// Apply the EventHub-specific pool sizing to whichever SQL backend is in use
	// (a separate, smaller pool for the poller). Keep this in sync for every
	// connection-pooled backend so the override isn't silently dropped.
	ehBackendCfg.Postgres.MaxOpenConns = cfg.Controller.EventHub.Database.MaxOpenConns
	ehBackendCfg.Postgres.MaxIdleConns = cfg.Controller.EventHub.Database.MaxIdleConns
	ehBackendCfg.Postgres.ConnMaxLifetime = cfg.Controller.EventHub.Database.ConnMaxLifetime
	ehBackendCfg.Postgres.ConnMaxIdleTime = cfg.Controller.EventHub.Database.ConnMaxIdleTime
	ehBackendCfg.SQLServer.MaxOpenConns = cfg.Controller.EventHub.Database.MaxOpenConns
	ehBackendCfg.SQLServer.MaxIdleConns = cfg.Controller.EventHub.Database.MaxIdleConns
	ehBackendCfg.SQLServer.ConnMaxLifetime = cfg.Controller.EventHub.Database.ConnMaxLifetime
	ehBackendCfg.SQLServer.ConnMaxIdleTime = cfg.Controller.EventHub.Database.ConnMaxIdleTime
	eventHubStorage, err = storage.NewStorage(ehBackendCfg, log)
	if err != nil {
		log.Error("Failed to initialize EventHub storage", slog.Any("error", err))
		os.Exit(1)
	}
	eventHubDB := eventHubStorage.GetDB()

	gatewayID := strings.TrimSpace(cfg.Controller.Server.GatewayID)
	if eventHubDB == nil {
		log.Error("EventHub storage returned nil database handle")
		os.Exit(1)
	}
	if gatewayID == "" {
		log.Error("EventHub requires non-empty gateway ID")
		os.Exit(1)
	}
	eventHubInstance = eventhub.New(eventHubDB, log, eventhub.Config{
		PollInterval:    cfg.Controller.EventHub.PollInterval,
		CleanupInterval: cfg.Controller.EventHub.CleanupInterval,
		RetentionPeriod: cfg.Controller.EventHub.RetentionPeriod,
	})
	if err := eventHubInstance.Initialize(); err != nil {
		log.Error("Failed to initialize EventHub", slog.Any("error", err))
		os.Exit(1)
	}
	if err := eventHubInstance.RegisterGateway(gatewayID); err != nil {
		log.Error("Failed to register gateway with EventHub", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("EventHub initialized for multi-replica sync",
		slog.String("gateway_id", gatewayID))

	// Initialize in-memory config store
	configStore := storage.NewConfigStore()

	// Initialize in-memory API key store for xDS
	apiKeyStore := storage.NewAPIKeyStore(log)
	apiKeySnapshotManager := apikeyxds.NewAPIKeySnapshotManager(apiKeyStore, log)
	// A Model's keys are sent under each endpoint serving it, scoped to the Model.
	apiKeySnapshotManager.SetScopeResolver(utils.ModelKeyScopes(configStore))
	apiKeyXDSManager := apikeyxds.NewAPIKeyStateManager(apiKeyStore, apiKeySnapshotManager, log)

	// Initialize in-memory lazy resource store and components for xDS
	lazyResourceStore := storage.NewLazyResourceStore(log)
	lazyResourceSnapshotManager := lazyresourcexds.NewLazyResourceSnapshotManager(lazyResourceStore, log)
	lazyResourceXDSManager := lazyresourcexds.NewLazyResourceStateManager(lazyResourceStore, lazyResourceSnapshotManager, log)

	// Initialize encryption providers for secret management
	var encryptionProviderManager *encryption.ProviderManager
	var secretsService *secrets.SecretService

	// Load configurations from database on startup
	log.Info("Loading configurations from database")
	if err := storage.LoadFromDatabase(db, configStore); err != nil {
		log.Error("Failed to load configurations from database", slog.Any("error", err))
		os.Exit(1)
	}
	if err := storage.LoadLLMProviderTemplatesFromDatabase(db, configStore); err != nil {
		log.Error("Failed to load llm provider template configurations from database", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("Loaded configurations", slog.Int("count", len(configStore.GetAll())))

	// Load API keys from database into both in-memory stores
	log.Info("Loading API keys from database")
	if err := storage.LoadAPIKeysFromDatabase(db, configStore, apiKeyStore); err != nil {
		log.Error("Failed to load API keys from database", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("Loaded API keys", slog.Int("count", apiKeyXDSManager.GetAPIKeyCount()))

	log.Info("Loading encryption providers")
	if len(cfg.Controller.Encryption.Providers) > 0 {
		log.Info("Initializing encryption providers", slog.Int("provider_count", len(cfg.Controller.Encryption.Providers)))

		// Initialize encryption providers
		var providers []encryption.EncryptionProvider
		for _, providerConfig := range cfg.Controller.Encryption.Providers {
			switch providerConfig.Type {
			case "aesgcm":
				// Convert config keys to AES-GCM key configs
				var keyConfigs []aesgcm.KeyConfig
				for _, keyConf := range providerConfig.Keys {
					keyConfigs = append(keyConfigs, aesgcm.KeyConfig{
						Version:  keyConf.Version,
						FilePath: keyConf.FilePath,
					})
				}

				provider, err := aesgcm.NewAESGCMProvider(keyConfigs, log)
				if err != nil {
					log.Error("Failed to initialize AES-GCM provider", slog.Any("error", err))
					os.Exit(1)
				}
				providers = append(providers, provider)

			default:
				log.Error("Unsupported encryption provider type", slog.String("type", providerConfig.Type))
				os.Exit(1)
			}
		}

		// Create provider manager
		encryptionProviderManager, err = encryption.NewProviderManager(providers, log)
		if err != nil {
			log.Error("Failed to initialize provider manager", slog.Any("error", err))
			os.Exit(1)
		}
		// Create secrets service
		secretsService = secrets.NewSecretsService(db, encryptionProviderManager, log)
	}
	log.Info("Loaded encryption providers")

	// Load policy definitions from files before any startup hydration or policy derivation.
	policyLoader := utils.NewPolicyLoader(log)
	policyDir := cfg.Controller.Policies.DefinitionsPath
	log.Info("Loading policy definitions from directory", slog.String("directory", policyDir))
	policyDefinitions, err := policyLoader.LoadPoliciesFromDirectory(policyDir)
	if err != nil {
		log.Error("Failed to load policy definitions", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("Policy definitions loaded", slog.Int("count", len(policyDefinitions)))

	// Detect custom policies from build-manifest.yaml.
	localPolicies, err := policyLoader.GetCustomPolicyNames(cfg.Controller.Policies.BuildManifestPath)
	if err != nil {
		log.Warn("Could not read build-manifest.yaml, Custom policies will not be marked in the gateway manifest",
			slog.String("path", cfg.Controller.Policies.BuildManifestPath),
			slog.Any("error", err))
	}
	for key, def := range policyDefinitions {
		def.ManagedBy = "wso2"
		if localPolicies[def.Name+"|"+def.Version] {
			def.ManagedBy = "organization"
		}
		policyDefinitions[key] = def
	}

	// Built early so the startup rehydration below can use it too.
	policyVersionResolver := utils.NewLoadedPolicyVersionResolver(policyDefinitions)

	// Install network access control for artifact URLs before anything renders an
	// artifact: every render (startup load, REST handlers, control-plane events, replica
	// sync) then refuses an upstream or policy URL it does not permit.
	if err := installArtifactAccessControl(cfg, policyDefinitions, log); err != nil {
		log.Error("Invalid network access control configuration", slog.Any("error", err))
		os.Exit(1)
	}

	// MCP proxies and LLM artifacts are stored in source form and need to be
	// rehydrated into their derived RestAPI representations before startup
	// snapshot and policy work.
	if err := hydrateStoredConfigsFromDatabaseOnStartup(
		configStore,
		db,
		&cfg.Router,
		policyDefinitions,
		policyVersionResolver,
		log,
		cfg.Controller.Server.SkipInvalidDeploymentsOnStartup,
	); err != nil {
		log.Error("Failed to hydrate stored configurations required for startup", slog.Any("error", err))
		os.Exit(1)
	}

	// The default model endpoint is provisioned only where it takes over nothing an
	// operator already owns: when another artifact serves the context it is about to
	// take, the check logs a warning and the endpoint is neither provisioned nor moved,
	// rather than shadowing the artifact or keeping the gateway from starting.
	provisionDefaultModelEndpoint := utils.CheckModelEndpointStartup(configStore, cfg.Controller.Models, log)

	// A stored mtls-auth API that can never authenticate a caller is a
	// startup failure.
	if err := config.ValidateMTLSStartupInvariant(configStore.GetAll(), cfg.Router.HTTPSEnabled,
		cfg.Router.DownstreamTLS.ClientCertificateHeader.TrustAny); err != nil {
		log.Error("Refusing to start", slog.Any("error", err))
		os.Exit(1)
	}

	// Initialize xDS snapshot manager with router config. A certificate store
	// that fails to load is a startup failure.
	snapshotManager, err := xds.NewSnapshotManager(configStore, log, &cfg.Router, db, cfg)
	if err != nil {
		log.Error("Refusing to start: certificate store failed to initialize", slog.Any("error", err))
		os.Exit(1)
	}

	// Publish the client authority pool so the mtls-auth policy holds it
	// before any API is served.
	clientAuthorities := utils.NewClientAuthorityPublisher(db, lazyResourceXDSManager)
	if err := clientAuthorities.Publish(""); err != nil {
		log.Error("Refusing to start: client certificate authorities could not be published", slog.Any("error", err))
		os.Exit(1)
	}

	// Publish the stored active budgets so a restart enforces them before any
	// request is served, with or without the control plane.
	budgets := utils.NewBudgetPublisher(db.(storage.BudgetStore), lazyResourceXDSManager)
	if cfg.AICost.Budgets.Enabled {
		if err := budgets.Publish(""); err != nil {
			log.Error("Refusing to start: budgets could not be published", slog.Any("error", err))
			os.Exit(1)
		}
	} else {
		log.Info("Budgets are disabled (ai_cost.budgets.enabled): LLM routes carry no AI cost policy")
	}

	// The SDS secret manager serves the listener certificate, gateway
	// identities and the upstream trust bundle from the certificate store.
	// Without an encryption provider, gateway identity secrets fail to build
	// rather than serve an undecrypted key.
	translator := snapshotManager.GetTranslator()
	certStore := translator.GetCertStore()
	certStore.SetEncryptionManager(encryptionProviderManager)
	// Same cache and node ID as the main xDS, so Envoy fetches secrets on the
	// same stream.
	sdsSecretManager := xds.NewSDSSecretManager(
		certStore,
		snapshotManager.GetCache(),
		"router-node",
		log,
		cfg.Router.DownstreamTLS.CertPath,
		cfg.Router.DownstreamTLS.KeyPath,
		cfg.Router.HTTPSEnabled,
	)
	if err := sdsSecretManager.UpdateSecrets(); err != nil {
		log.Error("Refusing to start: SDS secrets could not be initialized", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("SDS secret manager initialized successfully")
	snapshotManager.SetSDSSecretManager(sdsSecretManager)

	// Build transformer registry for StoredConfig → RuntimeDeployConfig conversion
	// (policyVersionResolver is hoisted above for the startup rehydration path).
	// This MUST happen before the initial xDS snapshot below: the Envoy translator
	// and the policy engine must agree on cluster names ("upstream_<name>_<host>_<port>"
	// from the transformer path). With no transformers wired the translator silently
	// falls back to the legacy path, which names clusters "cluster_<scheme>_<host>" —
	// the policy engine then routes to upstream_* clusters that don't exist in Envoy,
	// and every API returns 503 cluster_not_found until it is redeployed
	restTransformer := transform.NewRestAPITransformer(&cfg.Router, cfg, policyDefinitions)
	llmTransformer := transform.NewLLMTransformer(configStore, db, &cfg.Router, cfg, policyDefinitions, policyVersionResolver)
	agentTransformer := transform.NewAgentTransformer(&cfg.Router, cfg, policyDefinitions)
	graphqlTransformer := transform.NewGraphQLAPITransformer(&cfg.Router, cfg, policyDefinitions)
	transformerRegistry := transform.NewRegistry(restTransformer, llmTransformer, agentTransformer, graphqlTransformer)
	// Each model endpoint is compiled from itself and the Models naming it; the
	// secret resolver renders the credentials of the providers they target.
	modelCompiler := transform.NewModelGatewayCompiler(configStore, &cfg.Router, cfg, policyDefinitions,
		llmTransformer.ProviderTransformer(), secretsService)
	transformerRegistry.SetModelEndpointTransformer(transform.NewModelEndpointTransformer(modelCompiler))

	// Wire the transformer into the Envoy xDS translator so Envoy routes are built from the
	// RuntimeDeployConfig (RDC) path — identical to how the policy engine's RouteConfig/PolicyChain
	// resources are keyed. Without this the Envoy translator falls back to the legacy per-operation
	// path, which (a) does not render header matchers and (b) names routes "method|path|vhost"
	// (3 segments), while the policy resources are keyed "method|path|vhost|<header-hash>". The
	// policy engine resolves the chain by the Envoy route name, so the mismatch makes every
	// header-matched route fail with 500 ("policy chain not found").
	//
	// This has to happen before the initial snapshot below, not merely somewhere during startup.
	// The snapshot is generated exactly once here, so a translator without its transformers at
	// this point serves a legacy-path snapshot for the whole life of the process: RestApi/Mcp
	// routes come back under the wrong names, and a kind the legacy path cannot translate at all
	// — Agent, whose Configuration is not an api.RestAPI — contributes no routes whatsoever and
	// 404s until something else triggers a snapshot update.
	//
	// The kind list is derived from the registry rather than written out here, so a kind the
	// registry learns to transform cannot be silently left off this map — WebSubApi's exclusion
	// (it keeps the async-specific legacy translation path) is declared alongside the registry's
	// own kind list instead.
	// The gateway JWKS route (/.well-known/jwks) is gateway-owned: present
	// on every virtual host whatever is deployed, its chain carried to the policy
	// engine beside the deployed ones. Both halves are decided here, once, so
	// Envoy never routes to a chain the policy engine was not given.
	//
	// [signing] jwks_endpoint_enabled = false turns it off and frees the path, for
	// a gateway where a deployed API already serves it.
	var gatewayJWKSConfig *models.RuntimeDeployConfig
	gatewayJWKSEnabled := false
	if !cfg.Signing.JWKSEndpointEnabled {
		log.Info("Gateway JWKS endpoint disabled by configuration ([signing] jwks_endpoint_enabled = false)")
	} else if gatewayJWKSConfig, gatewayJWKSEnabled = transform.GatewayJWKSRuntimeConfig(cfg, policyDefinitions); gatewayJWKSEnabled {
		log.Info("Gateway JWKS route enabled", slog.String("path", constants.GatewayJWKSPath))
	} else {
		log.Info("Gateway JWKS system policy not in this build; JWKS route disabled")
	}
	// The path is reserved only while the gateway actually serves it.
	config.SetGatewayJWKSPathReserved(gatewayJWKSEnabled)

	if translator != nil {
		translator.SetGatewayJWKSRoute(gatewayJWKSEnabled)
		envoyTransformers := make(map[string]models.ConfigTransformer)
		for _, kind := range transform.EnvoyTranslatorKinds() {
			envoyTransformers[kind] = transformerRegistry
		}
		translator.SetTransformers(envoyTransformers)
	}

	// Load runtime configs from existing API configurations on startup, before the
	// initial router snapshot. Loading renders each stored artifact, and an artifact the
	// gateway configuration now refuses (an environment variable outside
	// policy_engine.env_access, or a URL network access control does not permit) is
	// undeployed here, so the first snapshot the router receives never routes it.
	// We write directly to runtimeStore to avoid triggering N separate snapshot updates;
	// the initial snapshots below cover all of them.
	runtimeStore := storage.NewRuntimeConfigStore()
	log.Info("Loading runtime configs from existing API configurations")
	if err := loadStartupRuntimeConfigs(configStore.GetAll(), runtimeStore, secretsService, transformerRegistry,
		&cfg.Router, gatewayJWKSEnabled, cfg.Controller.Server.SkipInvalidDeploymentsOnStartup,
		utils.NewEnvRefusedUndeployer(db, eventHubInstance, gatewayID, log), log); err != nil {
		log.Error("Failed to load runtime configs from API configurations", slog.Any("error", err))
		os.Exit(1)
	}

	// Generate initial xDS snapshot
	log.Info("Generating initial xDS snapshot")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := snapshotManager.UpdateSnapshot(ctx, ""); err != nil {
		log.Warn("Failed to generate initial xDS snapshot", slog.Any("error", err))
	}
	cancel()

	// Create channels to detect when router and policy engine first connect
	routerConnected := make(chan struct{})
	policyEngineConnected := make(chan struct{})

	// Start xDS gRPC server with SDS support
	var xdsServerOpts []xds.ServerOption
	if cfg.Controller.Server.XDSTLS.Enabled {
		xdsTLSConfig, err := config.BuildXDSServerTLSConfig(cfg.Controller.Server.XDSTLS)
		if err != nil {
			log.Error("invalid server.xds_tls config, refusing to start main xDS server in plaintext", slog.Any("error", err))
			os.Exit(1)
		}
		xdsServerOpts = append(xdsServerOpts, xds.WithMTLS(xdsTLSConfig, cfg.Controller.Server.XDSTLS.AllowedClientIdentities))
	}
	xdsServer := xds.NewServer(snapshotManager, sdsSecretManager, cfg.Controller.Server.XDSPort, log, routerConnected, xdsServerOpts...)
	go func() {
		if err := xdsServer.Start(); err != nil {
			log.Error("xDS server failed", slog.Any("error", err))
			os.Exit(1)
		}
	}()

	// Generate initial API key snapshot if API keys were loaded from database
	if apiKeyXDSManager.GetAPIKeyCount() > 0 {
		log.Info("Generating initial API key snapshot for policy engine",
			slog.Int("api_key_count", apiKeyXDSManager.GetAPIKeyCount()))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := apiKeySnapshotManager.UpdateSnapshot(ctx); err != nil {
			log.Warn("Failed to generate initial API key snapshot", slog.Any("error", err))
		} else {
			log.Info("Initial API key snapshot generated successfully")
		}
		cancel()
	}

	// Initialize policy xDS server
	log.Info("Initializing Policy xDS server", slog.Int("port", cfg.Controller.PolicyServer.Port))

	// Initialize policy snapshot manager
	policySnapshotManager := policyxds.NewSnapshotManager(log)
	policySnapshotManager.SetRuntimeStore(runtimeStore)
	policySnapshotManager.SetConfigStore(configStore)
	if gatewayJWKSEnabled {
		policySnapshotManager.SetGatewayRuntimeConfigs(gatewayJWKSConfig)
	}

	// Initialize subscription snapshot manager (driven by DB storage)
	subscriptionSnapshotManager := subscriptionxds.NewSnapshotManager(db, log)

	// Initialize policy manager
	policyManager := policyxds.NewPolicyManager(policySnapshotManager, log)
	policyManager.SetRuntimeStore(runtimeStore)

	// Share the transformer registry (built earlier, before the initial xDS snapshot — see the
	// comment there for why that ordering is load-bearing rather than incidental) with the
	// policy manager so both snapshot paths key resources identically.
	policyManager.SetTransformers(transformerRegistry)

	// Generate initial policy snapshot
	log.Info("Generating initial policy xDS snapshot")
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	if err := policySnapshotManager.UpdateSnapshot(ctx); err != nil {
		log.Warn("Failed to generate initial policy xDS snapshot", slog.Any("error", err))
	}
	cancel()

	// Generate initial subscription snapshot
	log.Info("Generating initial subscription xDS snapshot")
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	if err := subscriptionSnapshotManager.UpdateSnapshot(ctx); err != nil {
		log.Warn("Failed to generate initial subscription xDS snapshot", slog.Any("error", err))
	}
	cancel()

	// Start policy xDS server in a separate goroutine
	serverOpts := []policyxds.ServerOption{
		policyxds.WithOnFirstConnect(policyEngineConnected),
	}
	if cfg.Controller.PolicyServer.TLS.Enabled {
		policyXDSTLSConfig, err := config.BuildXDSServerTLSConfig(cfg.Controller.PolicyServer.TLS)
		if err != nil {
			log.Error("invalid policy_server.tls config, refusing to start policy xDS server in plaintext", slog.Any("error", err))
			os.Exit(1)
		}
		serverOpts = append(serverOpts, policyxds.WithMTLS(policyXDSTLSConfig, cfg.Controller.PolicyServer.TLS.AllowedClientIdentities))
	}
	// The counter store: budget spend in the configured store (Redis or memory), AI cost
	// counters reported to this controller only in its process memory. With Redis, policy
	// engines write both there themselves.
	counterStore, costStore, inRedis, memory := newCounterStore(cfg, log)
	if counterStore != nil {
		defer func() { _ = counterStore.Close() }()
		serverOpts = append(serverOpts, policyxds.WithCounterStore(counterStore))
	}
	// Budget spend is reported to the control plane only when budgets are on. AI cost is
	// reported separately (cpClient.ReportCost below).
	var budgetUsage *controlplane.BudgetUsageReporter
	if cfg.AICost.Budgets.Enabled {
		budgetUsage = controlplane.NewBudgetUsageReporter(log)
		budgetUsage.SetBudgets(budgets)
		if inRedis != nil {
			budgetUsage.SetRedis(inRedis)
		}
		if memory != nil {
			budgetUsage.SetSources(memory.SourceOf)
		}
		serverOpts = append(serverOpts, policyxds.WithCounterObserver(budgetUsage))
	}
	policyXDSServer := policyxds.NewServer(policySnapshotManager, apiKeySnapshotManager, lazyResourceSnapshotManager, subscriptionSnapshotManager, nil, cfg.Controller.PolicyServer.Port, log, serverOpts...)
	go func() {
		if err := policyXDSServer.Start(); err != nil {
			log.Error("Policy xDS server failed", slog.Any("error", err))
			os.Exit(1)
		}
	}()

	// Load llm provider templates from files
	templateLoader := utils.NewLLMTemplateLoader(log)
	templateDir := cfg.Controller.LLM.TemplateDefinitionsPath
	log.Info("Loading llm provider templates from directory", slog.String("directory", templateDir))
	templateDefinitions, err := templateLoader.LoadTemplatesFromDirectory(templateDir)
	if err != nil {
		log.Error("Failed to load llm provider templates", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("Default llm provider templates loaded", slog.Int("count", len(templateDefinitions)))

	// Create validator with policy validation support
	validator := config.NewAPIValidator()
	mtlsAuthValidator := config.NewMtlsAuthValidator(db, cfg.Router.HTTPSEnabled,
		cfg.Router.DownstreamTLS.ClientCertificateHeader.TrustAny, config.MtlsAuthParameterSchema(policyDefinitions)).
		WithVHosts(cfg.Router.VHosts).
		WithDedicatedHostnameRequired(cfg.Router.DownstreamTLS.MtlsRequiresDedicatedHostname).
		WithAllConnectionsAsked(cfg.Router.DownstreamTLS.AsksAllConnections())
	policyValidator := config.NewPolicyValidator(policyDefinitions, mtlsAuthValidator)
	validator.SetPolicyValidator(policyValidator)
	upstreamTLSValidator := config.NewUpstreamTLSValidator(db, cfg.Router.Upstream.TLS.DisableSslVerification)
	validator.SetUpstreamTLSValidator(upstreamTLSValidator)
	// GraphQLApi has no dedicated deployment-service constructor to pass this through
	// (see graphql_deployment.go's KindConfigValidator registration model), so it is
	// wired via a package-level setter instead of a constructor argument.
	utils.SetGraphQLPolicyValidator(policyValidator)

	// Build the single shared outbound *http.Client used by every control-plane /
	// platform-API / on-prem-APIM call this process makes. Built once, here, and injected
	// into every constructor below instead of each one building (or caching) its own —
	// real per-operation timeout budgets are enforced via context.WithTimeout at each call
	// site, not by this client's own Timeout, which is only a generous safety-net backstop.
	sharedHTTPClientCfg, err := config.BuildHTTPClientConfig(cfg.Controller.HTTPClient, cfg.Controller.ControlPlane.InsecureSkipVerify)
	if err != nil {
		log.Error("Invalid controller.http_client configuration", slog.Any("error", err))
		os.Exit(1)
	}
	sharedHTTPClient, err := httpclient.New(sharedHTTPClientCfg)
	if err != nil {
		log.Error("Failed to build shared outbound HTTP client", slog.Any("error", err))
		os.Exit(1)
	}

	apiSvc := utils.NewAPIDeploymentService(configStore, db, snapshotManager, validator, &cfg.Router, eventHubInstance, gatewayID, secretsService, sharedHTTPClient)
	mcpSvc := utils.NewMCPDeploymentService(configStore, db, snapshotManager, policyManager, policyValidator, eventHubInstance, gatewayID, secretsService, policyVersionResolver)
	llmSvc := utils.NewLLMDeploymentService(configStore, db, snapshotManager, lazyResourceXDSManager, templateDefinitions,
		apiSvc, &cfg.Router, policyVersionResolver, policyValidator)
	llmSvc.SetModelsConfig(cfg.Controller.Models)

	// Initialize and start control plane client with dependencies for API creation and API key management
	cpClient := controlplane.NewClient(
		cfg.Controller.ControlPlane,
		log, configStore,
		db, snapshotManager,
		validator,
		&cfg.Router,
		apiKeyXDSManager, apiKeyStore,
		&cfg.APIKey,
		policyManager,
		cfg, policyDefinitions,
		lazyResourceXDSManager,
		templateDefinitions,
		subscriptionSnapshotManager,
		eventHubInstance,
		secretsService,
		webhooksecret.GetStoreInstance(),
		nil,
		sharedHTTPClient,
	)
	if budgetUsage != nil {
		cpClient.SetBudgetUsageReporter(budgetUsage)
	}
	if costStore != nil {
		cpClient.ReportCost(costStore)
		if inRedis != nil {
			cpClient.ReportStoredCost(inRedis)
		}
	}
	// A Model left off an endpoint after its deploy (by a provider or policy change) is reported to the control
	// plane, which shows it on the Model; the connect resends every Model's serving.
	cpClient.SetModelServingSource(modelCompiler)
	modelCompiler.SetServingObserver(cpClient.ReportModelServing)
	if err := cpClient.Start(); err != nil {
		log.Error("Failed to start control plane client", slog.Any("error", err))
		// Don't fail startup - gateway can run in degraded mode without control plane
	}

	// Wire the DP->CP push into the LLM/MCP deployment services so artifacts created through
	// the service layer (notably the immutable-gateway loader, which bypasses the REST
	// handlers) are pushed to the control plane, matching the REST API service behavior. The
	// control plane client's own internal services are intentionally left unwired so
	// CP-originated applies are never pushed back.
	llmSvc.SetControlPlanePusher(cpClient, cfg.Controller.ControlPlane.DeploymentSyncEnabled)
	mcpSvc.SetControlPlanePusher(cpClient, cfg.Controller.ControlPlane.DeploymentSyncEnabled)

	restAPIService := restapi.NewRestAPIService(
		configStore, db, snapshotManager, policyManager,
		apiSvc, apiKeyXDSManager,
		cpClient, &cfg.Router, cfg,
		sharedHTTPClient, config.NewParser(), validator, log,
		eventHubInstance, secretsService,
	)
	agentSvc := agent.NewAgentService(
		configStore, db, config.NewParser(),
		config.NewAgentValidator().
			WithPolicyValidator(config.NewPolicyValidator(policyDefinitions, nil)).
			WithUpstreamTLSValidator(upstreamTLSValidator),
		log, eventHubInstance, secretsService, cfg.Controller.Server.GatewayID,
	)
	agentSvc.SetControlPlanePusher(cpClient, cfg.Controller.ControlPlane.DeploymentSyncEnabled)

	igw := immutable.NewImmutableGW(cfg.ImmutableGateway, restAPIService, llmSvc, mcpSvc, agentSvc)

	// Per-route middlewares: auth runs first, then authz (needs r.Pattern set by mux).
	// The generated wrapper applies middlewares via `handler = mw(handler)`, so the
	// last entry in the slice is outermost and executes first. authMiddleWare must be
	// last so it runs before authz can inspect the auth context it populates.
	perRouteMiddlewares := []api.MiddlewareFunc{
		authenticators.AuthorizationMiddleware(authConfig, log),
		authMiddleWare,
	}

	// Initialize EventListener for multi-replica sync (consumes EventHub events)
	var evtListener *eventlistener.EventListener
	evtListener = eventlistener.NewEventListener(
		eventHubInstance,
		configStore,
		db,
		snapshotManager,
		subscriptionSnapshotManager,
		apiKeyXDSManager,
		lazyResourceXDSManager,
		clientAuthorities,
		budgets,
		policyManager,
		&cfg.Router,
		log,
		cfg,
		policyDefinitions,
		secretsService,
		policyVersionResolver,
	)
	if budgetUsage != nil {
		evtListener.SetBudgetResender(budgetUsage)
	}
	// An endpoint undeployed on any replica leaves the Models naming it unserved there; the compiler reports them.
	evtListener.SetModelServingTracker(modelCompiler)
	if err := evtListener.Start(); err != nil {
		log.Error("Failed to start event listener", slog.Any("error", err))
		os.Exit(1)
	}
	log.Info("EventListener started for multi-replica sync")

	// Provision the default model endpoint once the event listener is consuming
	// events, so its write reaches this replica's store and snapshots the same way
	// every other write does. An endpoint that cannot be provisioned — api-key-auth
	// missing, most likely — is a startup failure rather than an endpoint served open.
	// Skipped when its context is taken; CheckModelEndpointStartup logged why.
	if provisionDefaultModelEndpoint {
		if err := llmSvc.ProvisionModelEndpoint(log); err != nil {
			log.Error("Refusing to start: the default model endpoint could not be provisioned", slog.Any("error", err))
			os.Exit(1)
		}
	}

	// Initialize API server with the configured validator and API key manager
	apiServer, err := handlers.NewAPIServer(
		configStore,
		db,
		snapshotManager,
		policyManager,
		lazyResourceXDSManager,
		clientAuthorities,
		budgets,
		log,
		cpClient,
		policyDefinitions,
		templateDefinitions,
		validator,
		apiKeyXDSManager,
		cfg,
		eventHubInstance,
		subscriptionSnapshotManager,
		secretsService,
		restAPIService,
		sharedHTTPClient,
		agentSvc,
	)
	if err != nil {
		log.Error("Failed to create API server", slog.Any("error", err))
		os.Exit(1)
	}
	// Without an encryption provider, gateway identity uploads are refused.
	apiServer.SetEncryptionManager(encryptionProviderManager)
	if cfg.AICost.Budgets.Enabled {
		// Budget usage reads spend from the counter store.
		var reported budget.UsageResender
		if budgetUsage != nil {
			reported = budgetUsage
		}
		apiServer.SetBudgetSpend(counterStore, reported)
	}

	// Only changes users make through the management API are audited: the
	// control-plane client builds its own services, which never get the audit
	// service. An immutable gateway rejects every API change, and its boot
	// loader shares restAPIService and agentSvc, so nothing is audited there.
	var auditService *audit.AuditService
	if !cfg.ImmutableGateway.Enabled {
		auditService, err = audit.NewAuditService(gatewayID, cfg.Controller.Audit, log)
		if err != nil {
			log.Error("Failed to initialize audit outputs", slog.Any("error", err))
			os.Exit(1)
		}
		restAPIService.SetAuditService(auditService)
		agentSvc.SetAuditService(auditService)
		apiServer.SetAuditService(auditService)
	}

	// Recompute certificate metrics and expiry warnings at startup and then
	// every 24h.
	certSweepCtx, certSweepCancel := context.WithCancel(context.Background())
	go certmetrics.Sweep(certSweepCtx, db, log)

	// Load immutable gateway artifacts from the filesystem (no-op when immutable mode is disabled).
	igw.SetBudgetService(apiServer.BudgetService())
	if err := igw.LoadArtifacts(log); err != nil {
		log.Error("Failed to load immutable gateway artifacts", slog.Any("error", err))
		os.Exit(1)
	}

	// Ensure initial lazy resource snapshot includes default templates loaded from files.
	// At this point, the API server initialization has already persisted/published OOB templates.
	if lazyResourceStore.Count() > 0 {
		log.Info("Generating initial lazy resource snapshot for policy engine (including templates)",
			slog.Int("lazy_resource_count", lazyResourceStore.Count()))
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if err := lazyResourceSnapshotManager.UpdateSnapshot(ctx); err != nil {
			log.Warn("Failed to generate initial lazy resource snapshot", slog.Any("error", err))
		} else {
			log.Info("Initial lazy resource snapshot generated successfully")
		}
		cancel()
	}

	// Register API routes into a shared mux. Both registrations target the
	// same mux — HandlerWithOptions registers routes on the BaseRouter in-place.
	mux := http.NewServeMux()

	// MCP endpoint wiring. Built before route registration because the
	// challenge middleware needs the resolved scope sets.
	var (
		mcpChallenge        api.MiddlewareFunc
		mcpResourceMetadata string
	)

	var mcpRoutePatterns = map[string]bool{
		"POST " + managementAPIBasePath + "/mcp": true,
	}

	if cfg.Controller.Server.MCPServer.Enabled {
		// Trimmed as validateMCPServerConfig trims it, so the published URLs use
		// the value that passed validation.
		base := strings.TrimRight(strings.TrimSpace(cfg.Controller.Server.ExternalBaseURL), "/")
		const mcpRelPath = "/mcp"
		mcpResource := base + managementAPIBasePath + mcpRelPath
		// OAuth discovery (RFC 9728 metadata and the Bearer challenge) is only
		// meaningful when an IdP issues the tokens. With basic auth alone there is
		// no authorization server to name, and the MCP spec requires the metadata
		// document to list at least one, so neither is published.
		oauthDiscovery := cfg.Controller.Auth.IDP.Enabled
		if oauthDiscovery {
			// RFC 9728 path-insertion form, for a resource whose URI has a path.
			mcpResourceMetadata = base + "/.well-known/oauth-protected-resource" +
				managementAPIBasePath + mcpRelPath
		}

		roleMapping := cfg.Controller.Auth.IDP.RoleMapping
		mcpHandler := apiServer.EnableMCP(authConfig.ResourceRoles, roleMapping, mcpResourceMetadata)

		// Translated once here. Everything downstream - the metadata document
		// and both challenge middlewares receives IdP scope names only.
		advertisedScopes := resolveAdvertisedScopes(
			"management", "controller.server.mcp_server.advertised_scopes",
			cfg.Controller.Server.MCPServer.AdvertisedScopes,
			mcpHandler.MCPBaselineRoles(), roleMapping, log)

		if oauthDiscovery {
			mcpChallenge = onlyForPatterns(
				handlers.MCPChallengeMiddleware(mcpResourceMetadata, advertisedScopes),
				mcpRoutePatterns)

			// Unauthenticated discovery document. Registered directly on the mux,
			// outside every auth middleware: a client with no token must be able to
			// read it to begin the OAuth flow. Exact patterns, not a prefix, so
			// metadata is never served for some other path.
			prHandler := handlers.NewProtectedResourceMetadataHandler(handlers.ProtectedResourceMetadata{
				Resource:               mcpResource,
				AuthorizationServers:   []string{cfg.Controller.Auth.IDP.Issuer},
				ScopesSupported:        advertisedScopes,
				BearerMethodsSupported: []string{"header"},
			})
			mux.HandleFunc("GET /.well-known/oauth-protected-resource"+managementAPIBasePath+mcpRelPath, prHandler)
			mux.HandleFunc("GET /.well-known/oauth-protected-resource", prHandler)
		}
	}

	// Per-route middleware. The generated wrapper applies these as
	// `handler = mw(handler)`, so the LAST entry is outermost and runs first.
	// Order, outermost inward: MCP challenge -> immutable -> authn -> authz.
	// Slices are built explicitly rather than appended to a shared base, so the
	// two registrations cannot alias one backing array.
	versionedMW := []api.MiddlewareFunc{
		authenticators.AuthorizationMiddleware(authConfig, log),
		authMiddleWare,
		exceptPatterns(igw.Middleware(), mcpRoutePatterns),
	}

	if mcpChallenge != nil {
		versionedMW = append(versionedMW, mcpChallenge)
	}

	// Versioned routes under managementAPIBasePath.
	api.HandlerWithOptions(apiServer, api.StdHTTPServerOptions{
		BaseURL:     managementAPIBasePath,
		BaseRouter:  mux,
		Middlewares: versionedMW,
	})

	// Legacy unprefixed routes — deprecated; responses include RFC 8594 headers.
	// Remove once all known clients have switched to the versioned base path.
	api.HandlerWithOptions(apiServer, api.StdHTTPServerOptions{
		BaseURL:    "",
		BaseRouter: mux,
		Middlewares: append(perRouteMiddlewares,
			igw.Middleware(),
			deprecatedManagementPathMiddleware(managementAPIBasePath),
		),
	})

	// Outer middleware wraps the entire mux. CorrelationID must be outermost
	// so every downstream middleware gets a correlation-aware logger.
	outerMiddlewares := []func(http.Handler) http.Handler{
		middleware.CorrelationIDMiddleware(log),
		middleware.ErrorHandlingMiddleware(log),
		middleware.LoggingMiddleware(log),
	}
	if cfg.Controller.Metrics.Enabled {
		outerMiddlewares = append(outerMiddlewares, middleware.MetricsMiddleware())
	}
	handler := gohttpkit.Chain(outerMiddlewares...)(mux)
	// The management API's health and readiness paths are answered ahead of every
	// middleware above, by the same handler the admin server serves.
	handler = withManagementHealth(handler, healthChecker.Handler())

	// The admin server has been serving health since startup; its debug endpoints
	// become available now that the controller is running.
	if controllerAdminServer != nil {
		controllerAdminServer.SetAPIServer(apiServer)

		// Administrative MCP endpoint. Its handler is built from the API server, so it is
		// handed to the already running admin server here, after SetAPIServer.
		if cfg.Controller.AdminServer.MCPServer.Enabled {
			// Trimmed as validateAdminMCPServerConfig trims it.
			base := strings.TrimRight(strings.TrimSpace(cfg.Controller.AdminServer.ExternalBaseURL), "/")
			const adminMcpRelPath = "/mcp"
			adminMcpRoutePatterns := map[string]bool{
				"POST " + adminAPIBasePath + adminMcpRelPath: true,
			}
			adminMcpResource := base + adminAPIBasePath + adminMcpRelPath
			// As on the management endpoint: OAuth discovery only when an IdP
			// issues the tokens.
			oauthDiscovery := cfg.Controller.Auth.IDP.Enabled
			adminMcpResourceMetadata := ""
			if oauthDiscovery {
				// RFC 9728 path-insertion form, for a resource whose URI has a path.
				adminMcpResourceMetadata = base + "/.well-known/oauth-protected-resource" +
					adminAPIBasePath + adminMcpRelPath
			}

			roleMapping := cfg.Controller.Auth.IDP.RoleMapping
			adminMcpHandler := apiServer.EnableAdminMCP(
				adminResourceRoles(), roleMapping, adminMcpResourceMetadata)

			advertisedScopes := resolveAdvertisedScopes(
				"admin", "controller.admin_server.mcp_server.advertised_scopes",
				cfg.Controller.AdminServer.MCPServer.AdvertisedScopes,
				adminMcpHandler.MCPBaselineRoles(), roleMapping, log)

			adminMcp := &adminserver.MCPConfig{Handler: adminMcpHandler}
			if oauthDiscovery {
				adminMcp.Challenge = onlyForPatterns(
					handlers.MCPChallengeMiddleware(adminMcpResourceMetadata, advertisedScopes),
					adminMcpRoutePatterns)
				adminMcp.Metadata = handlers.NewProtectedResourceMetadataHandler(handlers.ProtectedResourceMetadata{
					Resource:               adminMcpResource,
					AuthorizationServers:   []string{cfg.Controller.Auth.IDP.Issuer},
					ScopesSupported:        advertisedScopes,
					BearerMethodsSupported: []string{"header"},
				})
			}
			controllerAdminServer.SetMCP(adminMcp)
		}
	}

	// Start metrics server if enabled
	var metricsServer *metrics.Server
	var metricsCtxCancel context.CancelFunc
	if cfg.Controller.Metrics.Enabled {
		log.Info("Starting metrics server", slog.Int("port", cfg.Controller.Metrics.Port))

		// Set build info metric
		metrics.Info.WithLabelValues(version.Version, cfg.Controller.Storage.Type, version.BuildDate).Set(1)

		metricsServer = metrics.NewServer(&cfg.Controller.Metrics, log)
		if err := metricsServer.Start(); err != nil {
			log.Error("Metrics server failed", slog.Any("error", err))
			os.Exit(1)
		}

		// Start memory metrics updater with cancellable context
		var metricsCtx context.Context
		metricsCtx, metricsCtxCancel = context.WithCancel(context.Background())
		metrics.StartMemoryMetricsUpdater(metricsCtx, 15*time.Second)
	}

	// Start REST API server. When server.tls is enabled, only the TLS listener
	// is started -- plaintext management traffic (which carries credentials
	// and API-key material) must not keep flowing once an operator has
	// explicitly opted into TLS for this API. A misconfigured/missing
	// certificate at that point fails startup rather than silently falling
	// back to plaintext.
	var srv, tlsSrv *http.Server
	if cfg.Controller.Server.TLS.Enabled {
		tlsConfig, err := buildRESTAPITLSConfig(&cfg.Controller.Server.TLS)
		if err != nil {
			log.Error("invalid server.tls config", slog.Any("error", err))
			os.Exit(1)
		}
		tlsSrv = &http.Server{
			Addr:              fmt.Sprintf(":%d", cfg.Controller.Server.TLS.Port),
			Handler:           handler,
			ReadTimeout:       cfg.Controller.Server.ReadTimeout,
			ReadHeaderTimeout: cfg.Controller.Server.ReadHeaderTimeout,
			WriteTimeout:      cfg.Controller.Server.WriteTimeout,
			IdleTimeout:       cfg.Controller.Server.IdleTimeout,
			MaxHeaderBytes:    cfg.Controller.Server.MaxHeaderBytes,
			TLSConfig:         tlsConfig,
		}
		// Bound before startup is marked complete, so readiness never reports the
		// controller ready before the REST API accepts connections.
		ln := listenOrExit(tlsSrv.Addr, "REST API TLS server", log)
		go func() {
			log.Info("Starting REST API TLS server", slog.Int("port", cfg.Controller.Server.TLS.Port))
			if err := tlsSrv.ServeTLS(ln, cfg.Controller.Server.TLS.CertPath, cfg.Controller.Server.TLS.KeyPath); err != nil && err != http.ErrServerClosed {
				log.Error("REST API TLS server error", slog.Any("error", err))
				os.Exit(1)
			}
		}()
	} else {
		log.Info("Starting REST API server", slog.Int("port", cfg.Controller.Server.APIPort))
		srv = &http.Server{
			Addr:              fmt.Sprintf(":%d", cfg.Controller.Server.APIPort),
			Handler:           handler,
			ReadTimeout:       cfg.Controller.Server.ReadTimeout,
			ReadHeaderTimeout: cfg.Controller.Server.ReadHeaderTimeout,
			WriteTimeout:      cfg.Controller.Server.WriteTimeout,
			IdleTimeout:       cfg.Controller.Server.IdleTimeout,
			MaxHeaderBytes:    cfg.Controller.Server.MaxHeaderBytes,
		}
		// Bound before startup is marked complete, so readiness never reports the
		// controller ready before the REST API accepts connections.
		ln := listenOrExit(srv.Addr, "REST API server", log)
		go func() {
			if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
				log.Error("Failed to start REST API server", slog.Any("error", err))
				os.Exit(1)
			}
		}()
	}

	// Every server is running, so health may now report the controller healthy.
	startup.markStarted()
	log.Info("Gateway Controller started successfully")

	// Print banner when both router and policy engine have sent their first ACK,
	// confirming they are fully initialized. One second delay lets Docker's log
	// buffers drain so the banner is not interleaved with Envoy's startup output.
	go func() {
		<-routerConnected
		<-policyEngineConnected
		time.Sleep(1 * time.Second)
		fmt.Print("\n\n" +
			"========================================================================\n" +
			"\n" +
			"\n" +
			"                   API Platform Gateway Started\n" +
			"\n" +
			"\n" +
			"========================================================================\n" +
			"\n\n")
	}()

	// Wait for interrupt signal
	<-quit

	// Health reports the controller down from here on, so a probe during the shutdown
	// below no longer sees it as ready. Shutdown does not wait for load balancers to
	// notice; a drain delay, where one is needed, belongs in the deployment (for example
	// a preStop hook).
	startup.markStopping()
	log.Info("Shutting down Gateway-Controller")

	certSweepCancel()

	// Graceful shutdown with timeout
	ctx, cancel = context.WithTimeout(context.Background(), cfg.Controller.Server.ShutdownTimeout)
	defer cancel()

	// Stop event listener and EventHub first
	if evtListener != nil {
		evtListener.Stop()
	}
	if err := eventHubInstance.Close(); err != nil {
		log.Warn("Failed to close EventHub cleanly", slog.Any("error", err))
	}
	// The health checks stop before any database pool closes, so a last run never pings a
	// closed pool and reports the database down. The health endpoints keep answering from
	// the latest result, which already reports the controller stopping.
	healthChecker.Stop()
	if eventHubStorage != nil {
		if err := eventHubStorage.Close(); err != nil {
			log.Warn("Failed to close EventHub storage cleanly", slog.Any("error", err))
		}
	}

	// Stop control plane client
	cpClient.Stop()

	if srv != nil {
		if err := srv.Shutdown(ctx); err != nil {
			log.Error("Server forced to shutdown", slog.Any("error", err))
		}
	}

	if tlsSrv != nil {
		if err := tlsSrv.Shutdown(ctx); err != nil {
			log.Error("REST API TLS server forced to shutdown", slog.Any("error", err))
		}
	}

	// After the API servers, so records from requests that just finished are
	// flushed. Its own bound: the servers may have used the whole budget above.
	auditCtx, auditCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := auditService.Close(auditCtx); err != nil {
		log.Warn("Failed to close audit outputs cleanly", slog.Any("error", err))
	}
	auditCancel()

	xdsServer.Stop()

	// Stop policy xDS server if it was started
	if policyXDSServer != nil {
		policyXDSServer.Stop()
	}

	// Stop metrics server if it was started
	if metricsServer != nil {
		// Cancel memory metrics updater context
		if metricsCtxCancel != nil {
			metricsCtxCancel()
		}
		if err := metricsServer.Stop(ctx); err != nil {
			log.Error("Failed to stop metrics server", slog.Any("error", err))
		}
	}

	if controllerAdminServer != nil {
		if err := controllerAdminServer.Stop(ctx); err != nil {
			log.Error("Failed to stop controller admin server", slog.Any("error", err))
		}
	}

	log.Info("Gateway-Controller stopped")
}

// newAuthentication builds the authentication configuration and middleware shared by the
// management and admin APIs. It depends only on configuration.
func newAuthentication(cfg *config.Config, log *slog.Logger) (commonmodels.AuthConfig, func(http.Handler) http.Handler, error) {
	authConfig, err := generateAuthConfig(cfg)
	if err != nil {
		return commonmodels.AuthConfig{}, nil, fmt.Errorf("failed to generate auth config: %w", err)
	}
	if cfg.Controller.Auth.IDP.Enabled && len(cfg.Controller.Auth.IDP.Audience) == 0 {
		log.Warn("IDP auth is enabled but no auth.idp.audience is configured - token audience ('aud') will NOT be " +
			"validated; set auth.idp.audience to the expected audience(s) to restrict this")
	}
	authMiddleware, err := authenticators.AuthMiddleware(authConfig, log)
	if err != nil {
		return commonmodels.AuthConfig{}, nil, fmt.Errorf("failed to create auth middleware: %w", err)
	}
	return authConfig, authMiddleware, nil
}

func generateAuthConfig(config *config.Config) (commonmodels.AuthConfig, error) {
	// prefixed builds a resource key of the form "<METHOD> <managementAPIBasePath><path>"
	// matching the actual routes registered via RegisterHandlersWithOptions(BaseURL=managementAPIBasePath).
	prefixed := func(methodAndPath string) string {
		idx := strings.Index(methodAndPath, " ")
		if idx < 0 {
			return methodAndPath
		}
		return methodAndPath[:idx+1] + managementAPIBasePath + methodAndPath[idx+1:]
	}

	relativeRoles := map[string][]string{
		"POST /rest-apis":        {"admin", "developer"},
		"GET /rest-apis":         {"admin", "developer"},
		"GET /rest-apis/{id}":    {"admin", "developer"},
		"PUT /rest-apis/{id}":    {"admin", "developer"},
		"DELETE /rest-apis/{id}": {"admin", "developer"},

		"GET /certificates":         {"admin", "developer"},
		"POST /certificates":        {"admin"},
		"PUT /certificates/{id}":    {"admin"},
		"DELETE /certificates/{id}": {"admin"},
		"POST /certificates/reload": {"admin"},

		"GET /policies": {"admin", "developer"},

		"POST /mcp-proxies":        {"admin", "developer"},
		"GET /mcp-proxies":         {"admin", "developer"},
		"GET /mcp-proxies/{id}":    {"admin", "developer"},
		"PUT /mcp-proxies/{id}":    {"admin", "developer"},
		"DELETE /mcp-proxies/{id}": {"admin", "developer"},

		"POST /agents":        {"admin", "developer"},
		"GET /agents":         {"admin", "developer"},
		"GET /agents/{id}":    {"admin", "developer"},
		"PUT /agents/{id}":    {"admin", "developer"},
		"DELETE /agents/{id}": {"admin", "developer"},

		"POST /graphql-apis":        {"admin", "developer"},
		"GET /graphql-apis":         {"admin", "developer"},
		"GET /graphql-apis/{id}":    {"admin", "developer"},
		"PUT /graphql-apis/{id}":    {"admin", "developer"},
		"DELETE /graphql-apis/{id}": {"admin", "developer"},

		"POST /llm-provider-templates":        {"admin"},
		"GET /llm-provider-templates":         {"admin"},
		"GET /llm-provider-templates/{id}":    {"admin"},
		"PUT /llm-provider-templates/{id}":    {"admin"},
		"DELETE /llm-provider-templates/{id}": {"admin"},

		"POST /llm-providers":        {"admin"},
		"GET /llm-providers":         {"admin", "developer"},
		"GET /llm-providers/{id}":    {"admin", "developer"},
		"PUT /llm-providers/{id}":    {"admin"},
		"DELETE /llm-providers/{id}": {"admin"},

		"POST /llm-proxies":        {"admin", "developer"},
		"GET /llm-proxies":         {"admin", "developer"},
		"GET /llm-proxies/{id}":    {"admin", "developer"},
		"PUT /llm-proxies/{id}":    {"admin", "developer"},
		"DELETE /llm-proxies/{id}": {"admin", "developer"},

		// Only admins write Models, as only admins write LLM providers: a Model on a
		// provider with exposure none spends the provider's own credential.
		"POST /models":        {"admin"},
		"GET /models":         {"admin", "developer"},
		"GET /models/{id}":    {"admin", "developer"},
		"PUT /models/{id}":    {"admin"},
		"DELETE /models/{id}": {"admin"},

		// Model endpoints carry the policies every Model they serve runs behind, and
		// the transformers that pick each provider's wire format, so only admins
		// write them.
		"POST /model-endpoints":        {"admin"},
		"GET /model-endpoints":         {"admin", "developer"},
		"GET /model-endpoints/{id}":    {"admin", "developer"},
		"PUT /model-endpoints/{id}":    {"admin"},
		"DELETE /model-endpoints/{id}": {"admin"},

		"POST /rest-apis/{id}/api-keys":                         {"admin", "consumer"},
		"GET /rest-apis/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /rest-apis/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /rest-apis/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /rest-apis/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		"POST /graphql-apis/{id}/api-keys":                         {"admin", "consumer"},
		"GET /graphql-apis/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /graphql-apis/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /graphql-apis/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /graphql-apis/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		"POST /llm-providers/{id}/api-keys":                         {"admin", "consumer"},
		"GET /llm-providers/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /llm-providers/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /llm-providers/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /llm-providers/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		"POST /llm-proxies/{id}/api-keys":                         {"admin", "consumer"},
		"GET /llm-proxies/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /llm-proxies/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /llm-proxies/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /llm-proxies/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		"POST /model-endpoints/{id}/api-keys":                         {"admin", "consumer"},
		"GET /model-endpoints/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /model-endpoints/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /model-endpoints/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /model-endpoints/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		"POST /models/{id}/api-keys":                         {"admin", "consumer"},
		"GET /models/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /models/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /models/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /models/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		"POST /agents/{id}/api-keys":                         {"admin", "consumer"},
		"GET /agents/{id}/api-keys":                          {"admin", "consumer"},
		"PUT /agents/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
		"POST /agents/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
		"DELETE /agents/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},

		// Root-level subscription endpoints
		"POST /subscriptions":                    {"admin"},
		"GET /subscriptions":                     {"admin"},
		"GET /subscriptions/{subscriptionId}":    {"admin"},
		"PUT /subscriptions/{subscriptionId}":    {"admin"},
		"DELETE /subscriptions/{subscriptionId}": {"admin"},

		// Subscription plan endpoints
		"POST /subscription-plans":            {"admin"},
		"GET /subscription-plans":             {"admin"},
		"GET /subscription-plans/{planId}":    {"admin"},
		"PUT /subscription-plans/{planId}":    {"admin"},
		"DELETE /subscription-plans/{planId}": {"admin"},

		// Budget endpoints
		"POST /budgets":           {"admin"},
		"GET /budgets":            {"admin"},
		"GET /budgets/{id}":       {"admin"},
		"PUT /budgets/{id}":       {"admin"},
		"DELETE /budgets/{id}":    {"admin"},
		"GET /budgets/{id}/usage": {"admin"},

		"POST /secrets":        {"admin"},
		"GET /secrets":         {"admin"},
		"GET /secrets/{id}":    {"admin"},
		"PUT /secrets/{id}":    {"admin"},
		"DELETE /secrets/{id}": {"admin"},

		"POST /mcp": {"admin", "developer", "consumer"},
	}

	// Populate both the versioned and legacy (unprefixed) keys so the auth
	// middleware matches either route form. The legacy form is deprecated and
	// will be removed in a future release.
	DefaultResourceRoles := make(map[string][]string, len(relativeRoles)*2)
	for methodAndPath, roles := range relativeRoles {
		DefaultResourceRoles[prefixed(methodAndPath)] = roles
		DefaultResourceRoles[methodAndPath] = roles
	}
	basicAuth := commonmodels.BasicAuth{Enabled: false}
	idpAuth := commonmodels.IDPConfig{Enabled: false}
	var httpClient *http.Client
	if config.Controller.Auth.Basic.Enabled {
		users := make([]commonmodels.User, len(config.Controller.Auth.Basic.Users))
		for i, authUser := range config.Controller.Auth.Basic.Users {
			users[i] = commonmodels.User{
				Username:       authUser.Username,
				Password:       authUser.Password,
				PasswordHashed: authUser.PasswordHashed,
				Roles:          authUser.Roles,
			}
		}
		basicAuth = commonmodels.BasicAuth{Enabled: true, Users: users}
	}
	if config.Controller.Auth.IDP.Enabled {
		idpAuth = commonmodels.IDPConfig{Enabled: true, IssuerURL: config.Controller.Auth.IDP.Issuer,
			JWKSUrl:           config.Controller.Auth.IDP.JWKSURL,
			ScopeClaim:        config.Controller.Auth.IDP.RolesClaim,
			PermissionMapping: &config.Controller.Auth.IDP.RoleMapping,
		}
		if len(config.Controller.Auth.IDP.Audience) > 0 {
			idpAuth.Audience = &config.Controller.Auth.IDP.Audience
		}
		client, err := authenticators.NewDefaultJWKSHTTPClient()
		if err != nil {
			return commonmodels.AuthConfig{}, fmt.Errorf("failed to build JWKS HTTP client: %w", err)
		}
		httpClient = client
	}
	authConfig := commonmodels.AuthConfig{BasicAuth: &basicAuth,
		JWTConfig:     &idpAuth,
		ResourceRoles: DefaultResourceRoles,
		HTTPClient:    httpClient,
	}
	return authConfig, nil
}

// adminResourceRoles maps every non-public admin-server route to the roles allowed
// to reach it, following the same shape as generateAuthConfig: relative
// "METHOD /path" keys expanded into both the versioned (base-path-prefixed) and
// legacy (unprefixed) forms that AuthorizationMiddleware matches against r.Pattern.
// AuthorizationMiddleware denies by default, so any admin route absent from this map
// is rejected with 403 — a route added later without an entry fails closed rather
// than becoming world-readable. The health probe is intentionally omitted: it is
// exempt from auth entirely and never reaches authorization.
func adminResourceRoles() map[string][]string {
	const adminRole = "admin"

	// prefixed builds a resource key of the form "<METHOD> <adminAPIBasePath><path>"
	// matching the versioned routes registered via HandlerWithOptions(BaseURL=adminAPIBasePath),
	// mirroring the prefixed helper in generateAuthConfig.
	prefixed := func(methodAndPath string) string {
		idx := strings.Index(methodAndPath, " ")
		if idx < 0 {
			return methodAndPath
		}
		return methodAndPath[:idx+1] + adminAPIBasePath + methodAndPath[idx+1:]
	}

	relativeRoles := map[string][]string{
		"GET /config_dump":     {adminRole},
		"GET /xds_sync_status": {adminRole},
		"POST /mcp":            {adminRole},
	}

	// pprof endpoints are registered directly on the mux (not via a BaseURL), so
	// their r.Pattern carries no method and no base-path prefix — map them as-is.
	// Only registered when admin_server.pprof is enabled, but mapping them
	// unconditionally is harmless and keeps them admin-gated when it is.
	pprofRoles := map[string][]string{
		"/debug/pprof/":        {adminRole},
		"/debug/pprof/cmdline": {adminRole},
		"/debug/pprof/profile": {adminRole},
		"/debug/pprof/symbol":  {adminRole},
		"/debug/pprof/trace":   {adminRole},
	}

	// Populate both the versioned and legacy (unprefixed) keys for each relative
	// route so the authz middleware matches either form, exactly as generateAuthConfig does.
	resourceRoles := make(map[string][]string, len(relativeRoles)*2+len(pprofRoles))
	for methodAndPath, roles := range relativeRoles {
		resourceRoles[prefixed(methodAndPath)] = roles
		resourceRoles[methodAndPath] = roles
	}
	for pattern, roles := range pprofRoles {
		resourceRoles[pattern] = roles
	}

	return resourceRoles
}

// deprecatedManagementPathMiddleware marks responses served on the legacy
// unprefixed management API paths as deprecated, following RFC 8594. Adds:
//   - `Deprecation: true`
//   - `Link: <newBasePath+path>; rel="successor-version"`
//   - `Warning: 299 - "Deprecated API: use <newBasePath> prefix"`
//
// Attached only to the second (legacy) registration; versioned-path requests
// bypass it.
func deprecatedManagementPathMiddleware(newBasePath string) api.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			successor := newBasePath + r.URL.Path
			w.Header().Set("Deprecation", "true")
			w.Header().Set("Link", fmt.Sprintf("<%s>; rel=\"successor-version\"", successor))
			w.Header().Set("Warning",
				fmt.Sprintf("299 - \"Deprecated API: migrate to %s prefix\"", newBasePath))
			next.ServeHTTP(w, r)
		})
	}
}

// newCounterStore returns the counter store. Budget spend is in Redis when it is enabled:
// policy engines count there themselves, and this controller reads it and clears deleted
// budgets, reconnecting while Redis cannot be reached. Without Redis it is in memory shared
// only by this controller's policy engines, which report to it. With cost tracking on, the
// AI cost counters engines report here go to separate running totals in this controller
// process's memory (the second result), never to Redis or the controller database, and are
// sent to the control plane from there. With Redis enabled, the third result returns the
// store in Redis while it can be reached, for sending on what engines wrote there;
// otherwise it is nil. Without Redis, the fourth result is the memory store budget spend is in,
// which tells each counter's source; otherwise it is nil. With neither budgets nor cost
// tracking on, there is no store and every result is nil.
func newCounterStore(cfg *config.Config, log *slog.Logger) (counters.Store, *counters.CostStore, func() *counterstore.Redis, *counters.Memory) {
	if !cfg.AICost.AnyEnabled() {
		return nil, nil, nil, nil
	}
	var shared counters.Store
	var inRedis func() *counterstore.Redis
	var memory *counters.Memory
	if !cfg.Redis.Enabled {
		log.Info("Counters are kept in memory: shared by this controller's policy engines only and lost on restart")
		memory = counters.NewMemory(counters.DefaultRetention)
		shared = memory
	} else {
		log.Info("Counters are kept in Redis", slog.String("address", cfg.Redis.Address))
		redisStore := counters.NewRedisStore(cfg.Redis, counters.DefaultRetention, log)
		shared, inRedis = redisStore, redisStore.Redis
	}
	if !cfg.AICost.Tracking.Enabled {
		return shared, nil, inRedis, memory
	}
	costStore := counters.NewCostStore(log)
	log.Info("AI cost counters reported to this controller are kept only in its memory")
	return counters.NewRouting(shared, costStore), costStore, inRedis, memory
}

// resolveAdvertisedScopes turns an operator-configured entry set (LOCAL ROLE
// names, the same names every other authorization surface here uses) into the
// IdP scope names published as the endpoint's scopes_supported. An empty entry
// set means "every role the endpoint admits".
func resolveAdvertisedScopes(
	endpoint string,
	configKey string,
	entryRoles []string,
	baselineRoles []string,
	roleMapping map[string][]string,
	log *slog.Logger,
) []string {
	if len(entryRoles) == 0 {
		entryRoles = baselineRoles
	}
	for _, r := range entryRoles {
		if !slices.Contains(baselineRoles, r) {
			log.Error("invalid "+configKey+" entry — refusing to start; "+
				"entries must be local role names, which are translated through auth.idp.role_mapping",
				slog.String("entry", r),
				slog.Any("roles_accepted_by_mcp_operations", baselineRoles))
			os.Exit(1)
		}
	}
	scopes := authenticators.MapRolesToScopes(roleMapping, entryRoles)
	log.Info("MCP endpoint advertising scopes",
		slog.String("endpoint", endpoint),
		slog.Any("entry_roles", entryRoles),
		slog.Any("advertised_scopes", scopes))
	return scopes
}

// onlyForPatterns applies mw on the listed routes and is a pass-through on every
// other route. Used to keep the MCP OAuth challenge off the REST routes, whose
// 401s have nothing to do with the MCP endpoint's protected-resource metadata.
func onlyForPatterns(mw func(http.Handler) http.Handler, patterns map[string]bool) api.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if patterns[r.Pattern] {
				wrapped.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// exceptPatterns is used for the immutable-mode middleware, which
// rejects every POST: because every MCP message is a POST, applying it to the
// MCP route would disable reads as well as writes. The MCP write tools enforce
// immutability themselves instead.
func exceptPatterns(mw func(http.Handler) http.Handler, patterns map[string]bool) api.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if patterns[r.Pattern] {
				next.ServeHTTP(w, r)
				return
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}
