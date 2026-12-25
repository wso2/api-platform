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

package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/client"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/database"
	"github.com/wso2/api-platform/platform-api/internal/featureusage"
	"github.com/wso2/api-platform/platform-api/internal/gatewayrelay"
	"github.com/wso2/api-platform/platform-api/internal/gatewayrelay/egress"
	"github.com/wso2/api-platform/platform-api/internal/handler"
	"github.com/wso2/api-platform/platform-api/internal/mcpserver"
	"github.com/wso2/api-platform/platform-api/internal/middleware"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/plugin"
	"github.com/wso2/api-platform/platform-api/internal/repository"
	"github.com/wso2/api-platform/platform-api/internal/router"
	"github.com/wso2/api-platform/platform-api/internal/service"
	"github.com/wso2/api-platform/platform-api/internal/utils"
	internalvault "github.com/wso2/api-platform/platform-api/internal/vault"
	"github.com/wso2/api-platform/platform-api/internal/webhook"
	"github.com/wso2/api-platform/platform-api/internal/websocket"
	"github.com/wso2/api-platform/platform-api/pdk"

	"github.com/wso2/api-platform/common/authenticators"
	"github.com/wso2/api-platform/common/eventhub"
	commonmodels "github.com/wso2/api-platform/common/models"
	gohttpkit "github.com/wso2/api-platform/httpkit/middleware"
)

type Server struct {
	mux            *http.ServeMux
	handler        http.Handler // mux wrapped with the full middleware chain
	orgRepo        repository.OrganizationRepository
	projRepo       repository.ProjectRepository
	apiRepo        repository.APIRepository
	gatewayRepo    repository.GatewayRepository
	wsManager      *websocket.Manager // WebSocket connection manager
	wsHandler      *handler.WebSocketHandler
	wsPingInterval time.Duration // also paces the gateway active-status re-assert
	timeoutService *service.DeploymentTimeoutService
	dispatcher     *service.EventDispatcher
	eventHub       eventhub.EventHub
	auditService   *service.AuditService
	logger         *slog.Logger
	plugins        []plugin.Plugin // internal plugins + wrapped external plugins
	listeners      *listenerSet    // bound during startup, before the database is reached
	quit           chan os.Signal  // shutdown signals, caught from the start of startup
	markStarted    func()          // ends the health check's startup phase once the full API serves
	stopHealth     func()          // stops the health checker's background refresher
	db             *database.DB    // the database pool, closed last on shutdown
	revocations    *service.RevocationCache
	revocationPoll time.Duration
	featureUsage   featureusage.Reporter
}

// validateServerConfig enforces request-security requirements at startup that
// are not covered by config-load validation, and gives unset health settings their
// defaults before validating them. All checks are unconditional: there is no
// relaxed/demo mode.
func validateServerConfig(cfg *config.Server) error {
	if slices.Contains(cfg.Listeners.CORS.AllowedOrigins, "*") {
		return fmt.Errorf("cors.allowed_origins must not contain \"*\"; list explicit origins, or leave it empty to disable cross-origin access")
	}
	// A config built in code (platform.WithConfig) skips the loader, so its health
	// settings may be unset; they take their defaults rather than leaving the database
	// check with no time to answer.
	config.ApplyHealthDefaults(&cfg.Health)
	if err := config.ValidateHealth(&cfg.Health); err != nil {
		return err
	}
	// The same applies to feature usage: without this, a code-built config
	// would reach the reporter without the loader's queue and worker limits.
	return config.ValidateFeatureUsage(&cfg.FeatureUsage)
}

// StartPlatformAPIServer creates a new server instance with all dependencies
// initialized. It accepts extensions in two tiers:
//
//   - internalPlugins — in-tree modules (e.g. eventgateway) that receive the full
//     plugin.Deps (raw repos, services, DB, event hub). Supplied by cmd/main.go
//     via internal/builtins.Plugins().
//   - externalPlugins — external/wrapper modules that receive only the
//     capabilities in pdk.Deps. Supplied by the platform façade from WithPlugin.
//
// Both tiers run through one startup loop and are shut down the same way; they
// differ only in the Deps each receives.
func StartPlatformAPIServer(cfg *config.Server, slogger *slog.Logger,
	internalPlugins []plugin.Plugin, externalPlugins []pdk.Plugin) (*Server, error) {
	if err := validateServerConfig(cfg); err != nil {
		slogger.Error("Invalid server configuration", "error", err)
		return nil, err
	}

	// TEMP-READ-ONLY-MODE: announce the mode up front, before any startup writer
	// runs. It is a per-process, restart-time setting, so this line is also what
	// makes per-replica config drift visible in the logs. Remove with config/readonly.go.
	if cfg.ReadOnly.Enabled {
		slogger.Warn("READ-ONLY MODE ENABLED — write operations are rejected with HTTP 503 for every organization "+
			"except the writable ones listed here",
			slog.Int("writableOrganizationCount", len(cfg.ReadOnly.WritableOrganizations)),
			slog.Any("writableOrganizations", cfg.ReadOnly.WritableOrganizations))
	} else if len(cfg.ReadOnly.WritableOrganizations) > 0 {
		slogger.Warn("read_only.writable_organizations is set but read_only.enabled is false — the list has no effect",
			slog.Int("writableOrganizationCount", len(cfg.ReadOnly.WritableOrganizations)))
	}
	// TEMP-READ-ONLY-MODE: end

	serving, err := (&Server{logger: slogger}).startServing(cfg)
	if err != nil {
		return nil, err
	}
	// Every failure path from here on must release what startServing acquired; built is
	// set only on the success path.
	built := false
	defer func() {
		if !built {
			serving.release()
		}
	}()
	db := serving.db

	// Schema DDL is executed only for SQLite, which is used for local/demo
	// deployments. For all other (server) drivers the schema must be
	// pre-provisioned by the operator; auto-running DDL against an external
	// database at startup is a security risk.
	if strings.ToLower(cfg.Database.Driver) == "sqlite3" {
		if err := db.InitSchema(cfg.DBSchemaPath, slogger); err != nil {
			slogger.Error("Failed to initialize database schema", "error", err)
			return nil, err
		}
	} else {
		slogger.Debug("Skipping schema DDL execution — schema must be pre-provisioned", "driver", cfg.Database.Driver)
	}

	// Initialize the artifact table registry. Core tables are seeded here; plugins
	// extend it during Init before any request is served.
	artifactTableRegistry := repository.NewArtifactTableRegistry()

	// Initialize repositories
	orgRepo := repository.NewOrganizationRepo(db)
	projectRepo := repository.NewProjectRepo(db)
	apiRepo := repository.NewAPIRepo(db)
	appRepo := repository.NewApplicationRepo(db, artifactTableRegistry)
	gatewayRepo := repository.NewGatewayRepo(db)
	customPolicyRepo := repository.NewCustomPolicyRepo(db)
	artifactRepo := repository.NewArtifactRepo(db, artifactTableRegistry)
	deploymentRepo := repository.NewDeploymentRepo(db, artifactTableRegistry)
	subscriptionRepo := repository.NewSubscriptionRepo(db)
	subscriptionPlanRepo := repository.NewSubscriptionPlanRepo(db)
	meterRepo := repository.NewMeterRepo(db)
	subscriptionPlanPricingRepo := repository.NewSubscriptionPlanPricingRepo(db)
	llmTemplateRepo := repository.NewLLMProviderTemplateRepo(db)
	llmProviderRepo := repository.NewLLMProviderRepo(db)
	llmProxyRepo := repository.NewLLMProxyRepo(db)
	mcpProxyRepo := repository.NewMCPProxyRepo(db)
	agentProxyRepo := repository.NewAgentProxyRepo(db)
	graphqlAPIRepo := repository.NewGraphQLAPIRepo(db, artifactTableRegistry)
	apiKeyRepo := repository.NewAPIKeyRepo(db, artifactTableRegistry)
	auditRepo := repository.NewAuditRepo(db)
	secretRepo := repository.NewSecretRepo(db, artifactTableRegistry)
	apiPortalRepo := repository.NewAPIPortalRepo(db)
	documentRepo := repository.NewDocumentRepo(db)
	userIdentityMappingRepo := repository.NewUserIdentityMappingRepo(db)
	userOrgMappingRepo := repository.NewUserOrganizationMappingRepo(db)
	publicationRepo := repository.NewPublicationRepo(db)
	serviceAccountRepo := repository.NewServiceAccountRepo(db)

	// The sa: sub prefix is reserved. Refuse to start rather than assume no
	// existing identity already uses it.
	saEnabled := cfg.Auth.ServiceAccount.Enabled
	if !saEnabled {
		slogger.Info("service accounts are disabled (auth.service_account.enabled = false)")
	} else if foreign, err := serviceAccountRepo.ForeignReservedIdentities(); err != nil {
		return nil, fmt.Errorf("failed to check reserved service-account identities: %w", err)
	} else if len(foreign) > 0 {
		return nil, fmt.Errorf("%d existing identities use the reserved %q subject prefix (e.g. %q); "+
			"rename them before enabling service accounts", len(foreign), model.ServiceAccountSubPrefix, foreign[0])
	}

	// Seed the file-based organization on startup if file auth mode is selected.
	var seededFileOrgUUID string
	if cfg.Auth.Mode == config.AuthModeFile {
		var seedErr error
		if seededFileOrgUUID, seedErr = seedFileBasedOrg(cfg, orgRepo, slogger); seedErr != nil {
			return nil, fmt.Errorf("failed to seed file-based organization: %w", seedErr)
		}
	}

	// Seed default LLM provider templates into the DB (per organization)
	cfg.LLMTemplateDefinitionsPath = strings.TrimSpace(cfg.LLMTemplateDefinitionsPath)
	defaultTemplates, err := utils.LoadLLMProviderTemplatesFromDirectory(cfg.LLMTemplateDefinitionsPath)
	if err != nil {
		slogger.Warn("Failed to load default LLM provider templates", "path", cfg.LLMTemplateDefinitionsPath, "error", err)
		cleanPath := filepath.Clean(cfg.LLMTemplateDefinitionsPath)
		fallbackPath := ""
		if cleanPath != "" && cleanPath != "." && cleanPath != "src" && !filepath.IsAbs(cleanPath) && !strings.HasPrefix(cleanPath, "src"+string(os.PathSeparator)) {
			fallbackPath = filepath.Join("src", cleanPath)
		}
		if fallbackPath != "" {
			if templates, fallbackErr := utils.LoadLLMProviderTemplatesFromDirectory(fallbackPath); fallbackErr == nil {
				defaultTemplates = templates
				cfg.LLMTemplateDefinitionsPath = fallbackPath
				err = nil
			} else {
				slogger.Warn("Failed to load default LLM provider templates", "path", fallbackPath, "error", fallbackErr)
			}
		}
		if err != nil {
			slogger.Warn("Failed to load default LLM provider templates", "path", cfg.LLMTemplateDefinitionsPath, "error", err)
		}
	}
	llmTemplateSeeder := service.NewLLMTemplateSeeder(llmTemplateRepo, defaultTemplates)
	if len(defaultTemplates) > 0 {
		const pageSize = 200
		offset := 0
		for {
			orgs, listErr := orgRepo.ListOrganizations(pageSize, offset)
			if listErr != nil {
				slogger.Warn("Failed to list organizations for LLM template seeding", "error", listErr)
				break
			}
			if len(orgs) == 0 {
				break
			}
			for _, org := range orgs {
				if org == nil || org.ID == "" {
					continue
				}
				if cfg.ReadOnly.IsReadOnlyOrg(org.ID) { // TEMP-READ-ONLY-MODE: remove with config/readonly.go
					slogger.Debug("Read-only mode: skipping LLM template seeding", "orgID", org.ID)
					continue
				}
				if seedErr := llmTemplateSeeder.SeedForOrg(org.ID); seedErr != nil {
					slogger.Warn("Failed to seed LLM templates for organization", "orgID", org.ID, "error", seedErr)
				}
			}
			offset += pageSize
		}
		slogger.Info("Seeded default LLM provider templates", "count", len(defaultTemplates))
	}

	// Initialize WebSocket manager first (needed for GatewayEventsService)
	wsConfig := websocket.ManagerConfig{
		MaxConnections:           cfg.Listeners.WebSocket.MaxConnections,
		MaxConnectionsPerGateway: cfg.Listeners.WebSocket.MaxConnectionsPerGateway,
		HeartbeatInterval:        20 * time.Second,
		HeartbeatTimeout:         time.Duration(cfg.Listeners.WebSocket.ConnectionTimeout) * time.Second,
		MetricsLogEnabled:        cfg.Listeners.WebSocket.MetricsLogEnabled,
		MetricsLogInterval:       time.Duration(cfg.Listeners.WebSocket.MetricsLogInterval) * time.Second,
	}
	wsManager := websocket.NewManager(wsConfig, slogger)
	defer func() {
		if !built {
			wsManager.Shutdown()
		}
	}()

	// Initialize EventHub for multi-replica HA event delivery.
	// Events published here are polled by all platform-api instances; each instance
	// delivers them to gateway WebSocket connections it holds locally.
	eventHub := eventhub.New(db.DB, slogger, eventhub.Config{
		PollInterval:    cfg.EventHub.PollInterval,
		CleanupInterval: cfg.EventHub.CleanupInterval,
		RetentionPeriod: cfg.EventHub.RetentionPeriod,
	})
	if err := eventHub.Initialize(); err != nil {
		return nil, fmt.Errorf("failed to initialize event hub: %w", err)
	}
	dispatcher := service.NewEventDispatcher(eventHub, wsManager, slogger)
	// The event hub now polls and cleans up against the pool through its prepared
	// statements. A startup that fails from here on stops it before the pool is closed
	// (that deferred release runs after this one), so neither outlives the failure.
	defer func() {
		if !built {
			dispatcher.Shutdown()
			if err := eventHub.Close(); err != nil {
				slogger.Error("EventHub close error during failed startup", "error", err)
			}
		}
	}()
	wsManager.SetConnectionHooks(dispatcher.OnGatewayConnected, dispatcher.OnGatewayDisconnected)

	// Initialize utilities
	apiUtil := &utils.APIUtil{}

	// Initialize services
	identityService := service.NewIdentityService(userIdentityMappingRepo)
	auditService, err := service.NewAuditService(auditRepo, identityService, orgRepo, cfg.Audit, slogger)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize audit outputs: %w", err)
	}
	orgService := service.NewOrganizationService(
		orgRepo,
		projectRepo,
		appRepo,
		apiRepo,
		gatewayRepo,
		llmProviderRepo,
		llmProxyRepo,
		mcpProxyRepo,
		llmTemplateSeeder,
		auditService,
		userOrgMappingRepo,
		identityService,
		cfg,
		slogger,
	)
	projectService := service.NewProjectService(projectRepo, orgRepo, apiRepo, graphqlAPIRepo, llmProxyRepo, mcpProxyRepo, agentProxyRepo, appRepo, auditService, identityService, cfg, slogger)
	gatewayEventsService := service.NewGatewayEventsService(eventHub, identityService, slogger)
	appService := service.NewApplicationService(appRepo, projectRepo, orgRepo, apiRepo, gatewayEventsService, auditService, identityService, slogger)
	apiService := service.NewAPIService(apiRepo, projectRepo, orgRepo, gatewayRepo, deploymentRepo,
		subscriptionPlanRepo, customPolicyRepo, gatewayEventsService, apiUtil, slogger, auditService, identityService)
	apiDocumentService := service.NewAPIDocumentService(documentRepo, artifactRepo, auditService, slogger)
	gatewayService := service.NewGatewayService(gatewayRepo, orgRepo, apiRepo, customPolicyRepo, gatewayEventsService, slogger, cfg.Gateway.EnableVersionVerification, cfg.Gateway.EnableFunctionalityTypeVerification, auditService, identityService)
	subscriptionService := service.NewSubscriptionService(apiRepo, artifactRepo, subscriptionRepo, subscriptionPlanRepo, orgRepo, gatewayEventsService, auditService, slogger)
	subscriptionBillingRepo := repository.NewSubscriptionBillingRepo(db)
	subscriptionService.SetBillingRepository(subscriptionBillingRepo)
	subscriptionPlanService := service.NewSubscriptionPlanService(subscriptionPlanRepo, gatewayRepo, orgRepo, gatewayEventsService, auditService, slogger)
	subscriptionPlanService.SetPricingRepositories(meterRepo, subscriptionPlanPricingRepo)
	orgService.SetDefaultPlanSeeder(subscriptionPlanService.SeedDefaultPlans)
	// The file-based organization is created here, not through RegisterOrganization, so it gets the
	// default plans here: only when it was just created, so a plan an administrator deleted stays deleted.
	if seededFileOrgUUID != "" && service.CreatesDefaultPlans(cfg) {
		if seedErr := subscriptionPlanService.SeedDefaultPlans(seededFileOrgUUID, ""); seedErr != nil {
			slogger.Warn("Failed to create default subscription plans for the file-based organization", "error", seedErr)
		}
	}
	monetizationService := service.NewMonetizationService(meterRepo, subscriptionPlanPricingRepo, slogger)
	monetizationService.SetAuditRepository(auditService)
	internalGatewayService := service.NewGatewayInternalAPIService(apiRepo, subscriptionRepo, subscriptionPlanRepo, llmProviderRepo, llmProxyRepo, mcpProxyRepo, agentProxyRepo, graphqlAPIRepo, deploymentRepo, gatewayRepo, orgRepo, projectRepo, apiKeyRepo, artifactRepo, secretRepo, cfg, slogger)
	internalGatewayService.SetBillingRepository(subscriptionBillingRepo)
	apiKeyService := service.NewAPIKeyService(apiRepo, artifactRepo, apiKeyRepo, gatewayEventsService, auditService, cfg.Security.APIKey.HashingAlgorithms, slogger)
	// One definition per artifact kind, indexed by the kind the artifact row
	// carries. Builds and deployments are shared across kinds; rendering is the
	// one thing that is not, so this is where each kind supplies its own.
	artifactDefinitions := service.NewArtifactDefinitions(
		service.NewRestAPIDefinition(apiRepo, apiUtil),
		service.NewMCPProxyDefinition(mcpProxyRepo, &utils.MCPUtils{}),
		service.NewLLMProxyDefinition(llmProxyRepo, llmProviderRepo, llmTemplateRepo),
		service.NewLLMProviderDefinition(llmProviderRepo, llmTemplateRepo),
		service.NewAgentProxyDefinition(agentProxyRepo, &utils.AgentProxyUtils{}),
		service.NewGraphQLAPIDefinition(graphqlAPIRepo, projectRepo),
	)
	deploymentService := service.NewDeploymentService(apiRepo, artifactRepo, deploymentRepo, gatewayRepo, orgRepo, apiKeyRepo, gatewayEventsService, auditService, apiUtil, artifactDefinitions, identityService, cfg, slogger)
	llmTemplateService := service.NewLLMProviderTemplateService(llmTemplateRepo, auditService, identityService)
	llmProviderService := service.NewLLMProviderService(llmProviderRepo, llmTemplateRepo, orgRepo, llmTemplateSeeder, deploymentRepo, gatewayRepo, gatewayEventsService, slogger, auditService, cfg, identityService)
	llmProviderService.SetCustomPolicyRepository(customPolicyRepo)
	llmProxyService := service.NewLLMProxyService(llmProxyRepo, llmProviderRepo, projectRepo, deploymentRepo, gatewayRepo, gatewayEventsService, slogger, auditService, cfg, identityService)
	mcpProxyService := service.NewMCPProxyService(mcpProxyRepo, projectRepo, deploymentRepo, gatewayRepo, gatewayEventsService, slogger, auditService, cfg, identityService)
	mcpProxyService.WithSubscriptionPlanRepository(subscriptionPlanRepo)
	agentProxyService := service.NewAgentProxyService(agentProxyRepo, projectRepo, deploymentRepo, gatewayRepo, gatewayEventsService, slogger, auditService, cfg, identityService)
	graphqlAPIService := service.NewGraphQLAPIService(graphqlAPIRepo, projectRepo, auditService, deploymentRepo, gatewayRepo, orgRepo, gatewayEventsService, identityService, slogger)
	// An API's publication drafts follow its plans: a detached plan leaves them, a newly attached one starts selected.
	apiService.SetDraftPlanSync(publicationRepo)
	graphqlAPIService.SetDraftPlanSync(publicationRepo)

	// The single configured encryption key (APIP_CP_ENCRYPTION_KEY) is used for all encrypted DB
	// columns (secrets, subscription tokens, WebSub HMAC secrets)
	dbEncryptionKey := cfg.Security.EncryptionKey
	llmProviderDeploymentService := service.NewLLMProviderDeploymentService(
		llmProviderRepo,
		llmTemplateRepo,
		deploymentRepo,
		gatewayRepo,
		orgRepo,
		apiKeyRepo,
		gatewayEventsService,
		artifactRepo,
		artifactDefinitions,
		identityService,
		cfg,
		slogger,
	)
	deploymentService.SetSubscriptionBackfiller(subscriptionService)
	llmProviderAPIKeyService := service.NewLLMProviderAPIKeyService(llmProviderRepo, apiRepo, apiKeyRepo, gatewayEventsService, auditService, identityService, slogger)
	llmProxyAPIKeyService := service.NewLLMProxyAPIKeyService(llmProxyRepo, apiRepo, apiKeyRepo, gatewayEventsService, auditService, identityService, slogger)
	agentProxyAPIKeyService := service.NewAgentProxyAPIKeyService(agentProxyRepo, apiKeyRepo, identityService)
	apiKeyUserService := service.NewAPIKeyUserService(apiKeyRepo, identityService, slogger)
	llmProxyDeploymentService := service.NewLLMProxyDeploymentService(
		llmProxyRepo,
		deploymentRepo,
		gatewayRepo,
		orgRepo,
		apiKeyRepo,
		gatewayEventsService,
		artifactRepo,
		artifactDefinitions,
		identityService,
		cfg,
		slogger,
	)
	mcpDeploymentService := service.NewMCPDeploymentService(
		mcpProxyRepo,
		deploymentRepo,
		gatewayRepo,
		orgRepo,
		artifactRepo,
		apiKeyRepo,
		gatewayEventsService,
		artifactDefinitions,
		identityService,
		cfg,
		slogger,
	)
	mcpDeploymentService.SetSubscriptionBackfiller(subscriptionService)
	agentDeploymentService := service.NewAgentDeploymentService(
		agentProxyRepo,
		deploymentRepo,
		gatewayRepo,
		artifactRepo,
		apiKeyRepo,
		gatewayEventsService,
		artifactDefinitions,
		identityService,
		cfg,
		slogger,
	)
	llmProviderDeploymentService.SetAuditRepository(auditService)
	llmProxyDeploymentService.SetAuditRepository(auditService)
	mcpDeploymentService.SetAuditRepository(auditService)
	agentDeploymentService.SetAuditRepository(auditService)
	graphqlAPIDeploymentService := service.NewGraphQLAPIDeploymentService(
		graphqlAPIRepo,
		deploymentRepo,
		gatewayRepo,
		orgRepo,
		apiKeyRepo,
		artifactRepo,
		gatewayEventsService,
		artifactDefinitions,
		identityService,
		cfg,
		slogger,
		auditService,
	)
	graphqlAPIDeploymentService.SetSubscriptionBackfiller(subscriptionService)
	// One place that knows which service serves which artifact kind, so plugins and
	// the per-kind paths reach the same code.
	deploymentsByKind := service.NewDeploymentsByKind(
		deploymentService,
		mcpDeploymentService,
		llmProxyDeploymentService,
		llmProviderDeploymentService,
		agentDeploymentService,
		graphqlAPIDeploymentService,
	)
	artifactImportService := service.NewArtifactImportService(
		apiRepo,
		llmProviderRepo,
		llmTemplateRepo,
		llmProxyRepo,
		mcpProxyRepo,
		agentProxyRepo,
		graphqlAPIRepo,
		artifactRepo,
		deploymentRepo,
		gatewayRepo,
		projectRepo,
		cfg,
		slogger,
		mcpProxyService,
		agentProxyService,
	)
	artifactImportService.SetAuditRepository(auditService)

	// Initialize secret vault and service using the single configured encryption key.
	secretKey, keyErr := utils.DeriveEncryptionKey(cfg.Security.EncryptionKey)
	if keyErr != nil {
		return nil, fmt.Errorf("invalid encryption key: %w", keyErr)
	}
	secretVault, vaultErr := internalvault.NewInHouseVault(secretKey)
	if vaultErr != nil {
		return nil, fmt.Errorf("failed to initialize secret vault: %w", vaultErr)
	}
	secretService := service.NewSecretService(secretRepo, secretVault, identityService, auditService)
	webhookSecretService := service.NewWebhookSecretService(repository.NewWebhookSecretRepo(db), secretVault, identityService, auditService, cfg.Security.WebhookSecretMaxVersions)
	apiPortalAuthRegistry := service.NewAPIPortalAuthRegistry(apiPortalRepo, secretVault)
	apiPortalService := service.NewAPIPortalService(apiPortalRepo, orgRepo, auditService, secretVault, apiPortalAuthRegistry, identityService, slogger)
	apiPortalService.SetWebhookSecrets(webhookSecretService)
	portalPublisher, err := newPortalPublisher(apiPortalAuthRegistry, &cfg.APIPortalPublication, slogger)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize API Portal publisher: %w", err)
	}
	monetizationAdminService := service.NewMonetizationAdminService(meterRepo, subscriptionPlanPricingRepo,
		subscriptionPlanRepo, slogger)
	publicationService := service.NewPublicationService(artifactRepo, apiPortalRepo, documentRepo, subscriptionPlanRepo, publicationRepo, portalPublisher, cfg.APIPortalPublication.OverallTimeout, cfg.PublicationArchiveMaxBytes, slogger)

	// Initialize handlers
	orgHandler := handler.NewOrganizationHandler(orgService, identityService, slogger)
	projectHandler := handler.NewProjectHandler(projectService, identityService, slogger)
	apiHandler := handler.NewAPIHandler(apiService, identityService, apiDocumentService, slogger, cfg)
	apiInvokeHandler, err := newAPIInvokeHandler(&cfg.GatewayRelay, cfg.Auth.Authorization, apiService, graphqlAPIService, slogger)
	if err != nil {
		return nil, err
	}
	apiDocumentHandler := handler.NewAPIDocumentHandler(apiDocumentService, identityService, slogger, cfg)
	apiThumbnailHandler := handler.NewAPIThumbnailHandler(apiDocumentService, identityService, slogger, cfg)
	gatewayHandler := handler.NewGatewayHandler(gatewayService, identityService, slogger)
	subscriptionHandler := handler.NewSubscriptionHandler(subscriptionService, subscriptionPlanService, identityService, slogger)
	subscriptionPlanHandler := handler.NewSubscriptionPlanHandler(subscriptionPlanService, identityService, slogger)
	subscriptionPlanHandler.SetPricingRepository(subscriptionPlanPricingRepo)
	publicationService.SetPricingRepository(subscriptionPlanPricingRepo)
	publicationService.SetMeterRepository(meterRepo)
	publicationService.SetAuditRepository(auditService)
	monetizationAdminService.SetAuditRepository(auditService)
	monetizationHandler := handler.NewMonetizationHandler(monetizationAdminService, identityService, slogger)
	publicationHandler := handler.NewPublicationHandler(publicationService, identityService, cfg.PublicationContentMaxBytes, cfg.PublicationThumbnailMaxBytes, slogger)
	appHandler := handler.NewApplicationHandler(appService, identityService, cfg.Auth.Authorization.Mode, slogger)
	apiPortalHandler := handler.NewAPIPortalHandler(apiPortalService, identityService, slogger)
	wsHandler := handler.NewWebSocketHandler(wsManager, gatewayService, deploymentService, cfg.Listeners.WebSocket.RateLimitPerMin, slogger)
	internalGatewayHandler := handler.NewGatewayInternalAPIHandler(gatewayService, internalGatewayService, artifactImportService, secretService, slogger)
	apiKeyHandler := handler.NewAPIKeyHandler(apiKeyService, identityService, cfg.Auth.Authorization.Mode, slogger)
	deploymentHandler := handler.NewDeploymentHandler(deploymentService, identityService, slogger)
	llmHandler := handler.NewLLMHandler(llmTemplateService, llmProviderService, llmProxyService, identityService, slogger)
	llmDeploymentHandler := handler.NewLLMProviderDeploymentHandler(llmProviderDeploymentService, identityService, slogger)
	llmProviderAPIKeyHandler := handler.NewLLMProviderAPIKeyHandler(llmProviderAPIKeyService, identityService, cfg.Auth.Authorization.Mode, slogger)
	llmProxyAPIKeyHandler := handler.NewLLMProxyAPIKeyHandler(llmProxyAPIKeyService, identityService, cfg.Auth.Authorization.Mode, slogger)
	apiKeyUserHandler := handler.NewAPIKeyUserHandler(apiKeyUserService, identityService, cfg.Auth.Authorization.Mode, slogger)
	llmProxyDeploymentHandler := handler.NewLLMProxyDeploymentHandler(llmProxyDeploymentService, identityService, slogger)
	mcpProxyHandler := handler.NewMCPProxyHandler(mcpProxyService, identityService, slogger)
	agentProxyHandler := handler.NewAgentProxyHandler(agentProxyService, identityService, slogger)
	mcpProxyDeploymentHandler := handler.NewMCPProxyDeploymentHandler(mcpDeploymentService, identityService, slogger)
	agentProxyDeploymentHandler := handler.NewAgentProxyDeploymentHandler(agentDeploymentService, identityService, slogger)
	agentProxyAPIKeyHandler := handler.NewAgentProxyAPIKeyHandler(apiKeyService, agentProxyAPIKeyService, identityService, cfg.Auth.Authorization.Mode, slogger)
	graphqlAPIHandler := handler.NewGraphQLAPIHandler(graphqlAPIService, identityService, slogger)
	graphqlAPIKeyHandler := handler.NewGraphQLAPIKeyHandler(apiKeyService, identityService, cfg.Auth.Authorization.Mode, slogger)
	graphqlAPIDeploymentHandler := handler.NewGraphQLAPIDeploymentHandler(graphqlAPIDeploymentService, identityService, slogger)
	// Wire secret placeholder validation into dependent services
	llmProviderService.SetSecretService(secretService)
	llmProviderDeploymentService.SetSecretService(secretService)
	llmProxyService.SetSecretService(secretService)
	// A provider cannot be deleted while a proxy still references it in either
	// role, and a proxy's inbound interface must resolve to a real template.
	// Both need a repository the constructors don't take.
	llmProviderService.SetProxyRepository(llmProxyRepo)
	llmProxyService.SetTemplateRepository(llmTemplateRepo)
	mcpProxyService.WithSecretService(secretService)
	agentProxyService.WithSecretService(secretService)
	apiService.SetSecretService(secretService)
	// Gateways older than the secret-sync release receive artifacts with the
	// placeholders already resolved; the internal fetch path needs the store for that.
	internalGatewayService.SetSecretService(secretService)
	graphqlAPIService.SetSecretService(secretService)
	graphqlAPIService.SetSubscriptionPlanRepo(subscriptionPlanRepo)
	graphqlAPIService.SetMaxSDLFetchBytes(cfg.OpenAPISpecMaxFetchBytes)
	secretHandler := handler.NewSecretHandler(secretService, identityService, slogger)
	webhookSecretHandler := handler.NewWebhookSecretHandler(webhookSecretService, identityService, slogger)
	// Start deployment timeout background job
	timeoutConfig := service.DeploymentTimeoutConfig{
		Enabled:  cfg.Deployments.TimeoutEnabled,
		Interval: time.Duration(cfg.Deployments.TimeoutInterval) * time.Second,
		Timeout:  time.Duration(cfg.Deployments.TimeoutDuration) * time.Second,
	}
	timeoutService := service.NewDeploymentTimeoutService(deploymentRepo, timeoutConfig, slogger)

	// TEMP-READ-ONLY-MODE: wire the read-only mode into the components that write
	// outside the HTTP guard (gateway-token routes, the WebSocket connection, the
	// timeout job; the webhook receiver is wired where it is built). Remove this
	// block together with the *_readonly.go files.
	wsHandler.SetReadOnly(&cfg.ReadOnly)
	internalGatewayHandler.SetReadOnly(&cfg.ReadOnly)
	timeoutService.SetReadOnly(&cfg.ReadOnly)
	webhookSecretService.SetReadOnly(&cfg.ReadOnly)
	// TEMP-READ-ONLY-MODE: end

	slogger.Info("Initialized all services and handlers successfully")

	// Setup mux and record all core routes.
	//
	// Core handlers register on a recorder rather than the mux directly, so a
	// plugin can claim a core pattern with a route override and the wrapped
	// handler is what gets installed. installCoreRoutes below moves every
	// recorded route onto this mux, in registration order, once the plugins have
	// declared what they decorate. Nothing serves traffic in between.
	mux := http.NewServeMux()
	core := router.NewRecorder()

	// Load the OpenAPI scope registry — source of truth for required scopes per route.
	scopeRegistry, err := middleware.LoadScopeRegistry(cfg.OpenAPISpecPath)
	if err != nil {
		slogger.Error("Failed to load OpenAPI scope registry", "path", cfg.OpenAPISpecPath, "error", err)
		return nil, fmt.Errorf("failed to load OpenAPI scope registry: %w", err)
	}
	slogger.Info("Loaded OpenAPI scope registry", "path", cfg.OpenAPISpecPath)

	if !cfg.Auth.Authorization.Enabled {
		slogger.Warn("scope validation is disabled — all authenticated requests will be allowed regardless of scope")
	}

	// Record all core routes. The public login route is recorded later, once the
	// role-to-scope mapping its tokens are signed against is loaded.
	orgHandler.RegisterRoutes(core)
	projectHandler.RegisterRoutes(core)
	appHandler.RegisterRoutes(core)
	apiPortalHandler.RegisterRoutes(core)
	apiHandler.RegisterRoutes(core)
	apiInvokeHandler.RegisterRoutes(core)
	apiDocumentHandler.RegisterRoutes(core)
	apiThumbnailHandler.RegisterRoutes(core)
	gatewayHandler.RegisterRoutes(core)
	subscriptionHandler.RegisterRoutes(core)
	subscriptionPlanHandler.RegisterRoutes(core)
	monetizationHandler.RegisterRoutes(core)
	publicationHandler.RegisterRoutes(core)
	wsHandler.RegisterRoutes(core)
	internalGatewayHandler.RegisterRoutes(core)
	apiKeyHandler.RegisterRoutes(core)
	deploymentHandler.RegisterRoutes(core)
	llmHandler.RegisterRoutes(core)
	llmDeploymentHandler.RegisterRoutes(core)
	llmProviderAPIKeyHandler.RegisterRoutes(core)
	llmProxyAPIKeyHandler.RegisterRoutes(core)
	apiKeyUserHandler.RegisterRoutes(core)
	llmProxyDeploymentHandler.RegisterRoutes(core)
	mcpProxyHandler.RegisterRoutes(core)
	mcpProxyDeploymentHandler.RegisterRoutes(core)
	agentProxyHandler.RegisterRoutes(core)
	agentProxyDeploymentHandler.RegisterRoutes(core)
	agentProxyAPIKeyHandler.RegisterRoutes(core)
	graphqlAPIHandler.RegisterRoutes(core)
	graphqlAPIKeyHandler.RegisterRoutes(core)
	graphqlAPIDeploymentHandler.RegisterRoutes(core)
	secretHandler.RegisterRoutes(core)
	webhookSecretHandler.RegisterRoutes(core)

	// Initialize plugins and register their routes.
	// Plugins contribute routes, DB schema, and OpenAPI scopes at startup.
	pluginDeps := &plugin.Deps{
		DB:                    db,
		Config:                cfg,
		Logger:                slogger,
		EventHub:              eventHub,
		ArtifactTableRegistry: artifactTableRegistry,
		GatewayRepo:           gatewayRepo,
		OrgRepo:               orgRepo,
		ProjectRepo:           projectRepo,
		ArtifactRepo:          artifactRepo,
		DeploymentRepo:        deploymentRepo,
		APIKeyRepo:            apiKeyRepo,
		AuditRepo:             auditService,
		SecretRepo:            secretRepo,
		APIRepo:               apiRepo,
		GatewayEventsService:  gatewayEventsService,
		APIKeyService:         apiKeyService,
		IdentityService:       identityService,
		AuditService:          auditService,
		DBEncryptionKey:       dbEncryptionKey,
	}

	// pdkDeps is the external tier's view: platform capabilities as public
	// interfaces only, never raw repositories. Assigning the concrete services
	// here works because they satisfy the pdk interfaces by shape, and the
	// assignment itself is the compile-time contract check: if a service method
	// signature drifts from the pdk interface, this stops building.
	pdkDeps := &pdk.Deps{
		Gateways:       gatewayService,
		Projects:       projectService,
		APIPortals:     apiPortalService,
		WebhookSecrets: webhookSecretService,
		// Read-only lookups, so a plugin can tell a brand-new API from another
		// version of an existing one — which no route answers on its own.
		APIs: apiService,
		// Kind-routed, so a plugin names the artifact kind alongside the handle and
		// reaches the same services the platform's own per-kind paths do.
		Deployments:   service.PluginDeployments{DeploymentsByKind: deploymentsByKind, Projects: artifactRepo},
		Organizations: orgService,
		Identity:      identityService,
		Config:        cfg,
		Logger:        slogger,
	}

	wiring, err := initPlugins(slogger, mux, scopeRegistry, pluginDeps, pdkDeps, internalPlugins, externalPlugins)
	if err != nil {
		return nil, err
	}
	plugins := wiring.plugins

	// From here on the plugins are running. Every remaining failure path in this
	// function must stop them again, so the cleanup is deferred rather than
	// repeated at each return — startupOK is set only on the success path.
	startupOK := false
	defer func() {
		if !startupOK {
			shutdownPlugins(slogger, plugins)
		}
	}()

	// Load and validate the role-to-scope map when role-to-scope-mapping.yaml is configured.
	// Runs after initPlugins so a role may map to a plugin-declared scope, and
	// after the defer above so a bad role-to-scope-mapping.yaml still stops the plugins.
	roleScopeMap, err := loadRoleScopeMap(cfg, scopeRegistry, slogger)
	if err != nil {
		return nil, err
	}
	if err := validateFileUserRoles(cfg, roleScopeMap); err != nil {
		return nil, err
	}

	// The login endpoint signs each user's role into the tokens it issues and
	// expands that role through the mapping loaded above, so it is recorded here
	// rather than with the other routes. It stays public because the auth
	// middleware bypasses it via cfg.Auth.SkipPaths.
	handler.NewAuthLoginHandler(cfg, roleScopeMap).RegisterPublicRoutes(core)

	// Service accounts expand their roles through the same mapping, so they are
	// wired here too.
	saCfg := cfg.Auth.ServiceAccount
	var saKeys *service.ServiceAccountKeys
	if saEnabled {
		saKeys, err = service.LoadServiceAccountKeys(cfg)
		if errors.Is(err, service.ErrNoServiceAccountSigningKey) {
			slogger.Warn("service-account token issue is disabled: no signing key", "reason", err)
			saKeys = nil
		} else if err != nil {
			return nil, fmt.Errorf("failed to load service-account signing key: %w", err)
		}
	}
	keyMap, err := buildIssuerKeyMap(cfg, saKeys)
	if err != nil {
		return nil, err
	}
	var revocations *service.RevocationCache
	if saEnabled {
		revocations = service.NewRevocationCache(serviceAccountRepo, slogger)
		// Loaded before serving: a cold cache must never read as "nothing revoked".
		// Postgres and SQL Server schemas are operator-provisioned, so a missing
		// table surfaces here on upgrade.
		if err := revocations.Load(); err != nil {
			return nil, fmt.Errorf("failed to load service-account revocations (on Postgres or SQL Server, apply "+
				"the service_accounts and service_account_revocations tables from the schema file, or set "+
				"auth.service_account.enabled = false): %w", err)
		}
		var saSigner *service.SATokenSigner
		var saPublicKeys []service.ServiceAccountKey
		if saKeys != nil {
			saSigner = service.NewSATokenSigner(saKeys, cfg)
			saPublicKeys = saKeys.Keys
		}
		serviceAccountService := service.NewServiceAccountService(serviceAccountRepo, orgRepo, auditService, identityService,
			roleScopeMap, saSigner, saCfg.TokenTTL, cfg.Auth.Authorization.Mode, slogger)
		serviceAccountService.SetRevocationCache(revocations)
		handler.NewServiceAccountHandler(serviceAccountService, identityService, saPublicKeys,
			saCfg.Signing.EffectiveJWKSCacheMaxAge(), slogger).RegisterRoutes(core)
	} else {
		keyMap.DisableServiceAccounts()
		cfg.Auth.SkipPaths = slices.DeleteFunc(cfg.Auth.SkipPaths, isServiceAccountSkipPath)
	}

	// The recorder defers registration errors (a duplicate or empty pattern, a
	// nil handler) instead of panicking, so they are reported here, once, before
	// anything is installed.
	if err := core.Err(); err != nil {
		slogger.Error("Core route registration failed", "error", err)
		return nil, fmt.Errorf("core route registration failed: %w", err)
	}

	// Install the recorded core routes on the mux, wrapping each pattern a plugin
	// claimed with its decorator. Runs after initPlugins so the claims are known,
	// after the login route is recorded so it is overridable like any other core
	// route, and after the defer above so a bad override still stops the plugins.
	if err := installCoreRoutes(slogger, mux, core, wiring.overrides); err != nil {
		slogger.Error("Failed to install core routes", "error", err)
		return nil, err
	}

	// Declared public paths are appended before the auth middleware is built
	// below, so the skip-path list is complete when the chain is assembled.
	cfg.Auth.SkipPaths = append(cfg.Auth.SkipPaths, wiring.authSkipPaths...)

	// The MCP server checks scopes per tool.
	// The feature-usage reporter is built last (below); the MCP server looks it
	// up on every tool call, as the feature-usage middleware does.
	var featureUsage featureusage.Reporter
	var mcpWrap func(http.Handler) http.Handler
	if cfg.MCPServer.Enabled {
		var mcpSkipPaths []string
		mcpSkipPaths, mcpWrap, err = startMCPServer(slogger, mux, mcpserver.Deps{
			Config:      cfg,
			Scopes:      scopeRegistry,
			Projects:    projectService,
			APIs:        apiService,
			Deployments: deploymentService,
			Gateways:    gatewayService,
			Identity:    identityService,
			Logger:      slogger,
			PluginTools: wiring.mcpTools,
			FeatureUsage: func() featureusage.Reporter {
				return featureUsage
			},

			LLMProviders:           llmProviderService,
			LLMProviderDeployments: llmProviderDeploymentService,
			LLMProxies:             llmProxyService,
			LLMProxyDeployments:    llmProxyDeploymentService,
			MCPProxies:             mcpProxyService,
			MCPProxyDeployments:    mcpDeploymentService,
			AgentProxies:           agentProxyService,
			AgentProxyDeployments:  agentDeploymentService,
		})
		if err != nil {
			return nil, err
		}
		cfg.Auth.SkipPaths = append(cfg.Auth.SkipPaths, mcpSkipPaths...)
	}

	// Plugin-contributed middleware, spliced into the chain when it is built:
	// preChain outermost (before CORS/auth), postChain innermost (after scope
	// enforcement, before the mux).
	preChain, postChain := wiring.preChain, wiring.postChain

	// Wire plugin-owned repos/services into core services.
	for _, p := range plugins {
		if ep, ok := p.(plugin.EventArtifactPlugin); ok {
			internalGatewayService.SetEventArtifactRepos(ep.GetWebSubAPIRepo(), ep.GetWebBrokerAPIRepo())
			internalGatewayHandler.SetHmacSecretService(ep.GetHmacSecretService())
		}
		if guard, ok := p.(service.ProjectDeletionGuard); ok {
			projectService.RegisterDeletionGuard(guard)
		}
	}
	// Plugins' hooks on a gateway's artifact push (DP->CP import).
	artifactImportService.SetGatewayImportHooks(wiring.importAdmitters, wiring.importObservers)

	// Register the control-plane webhook receiver (API Portal -> Platform API) when enabled.
	// Authenticity is established by HMAC signature; the route is excluded from JWT/IDP auth via
	// cfg.Auth.SkipPaths (see config defaults).
	if cfg.Webhook.Enabled {
		webhookReceiver, err := webhook.NewReceiver(
			cfg.Webhook,
			apiKeyService,
			subscriptionService,
			appService,
			subscriptionPlanService,
			monetizationService,
			orgRepo,
			slogger,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize webhook receiver: %w", err)
		}
		webhookReceiver.SetPortalSecrets(webhookSecretService)
		webhookReceiver.SetReadOnly(&cfg.ReadOnly) // TEMP-READ-ONLY-MODE: remove with receiver_readonly.go
		webhookReceiver.RegisterRoutes(mux)
		slogger.Info("Webhook receiver enabled", "path", webhook.RoutePath)
	}

	slogger.Info("Registered API routes successfully")

	// Build the middleware chain that wraps the mux.
	// Order: [plugin preChain] → CORS → auth → org resolver → scope enforcer →
	//        read-only guard (TEMP-READ-ONLY-MODE) → [plugin postChain] →
	//        feature usage → mux
	var chain []func(http.Handler) http.Handler

	// Plugin "before" middleware — outermost, before CORS/auth. No authenticated
	// identity is in the context here. pdk.Middleware shares
	// its underlying type with the chain element type, so each is assignable.
	for _, mw := range preChain {
		chain = append(chain, mw)
	}

	// validateServerConfig already rejected a wildcard allowlist.
	// Cross-origin access is disabled by default (empty AllowedOrigins fails closed in the
	// CORS middleware); operators must opt in explicitly via CORS.AllowedOrigins in config.
	corsOrigins := cfg.Listeners.CORS.AllowedOrigins
	if len(corsOrigins) == 0 {
		slogger.Warn("cors.allowed_origins not set in config — cross-origin requests are disabled")
	} else if slices.Contains(corsOrigins, "*") {
		slogger.Warn("cors.allowed_origins contains \"*\" — allowing all origins without credentials")
	}
	chain = append(chain, gohttpkit.CORSMiddleware(gohttpkit.CORSOptions{
		AllowedOrigins:   corsOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"},
		AllowedHeaders:   []string{"Origin", "Content-Length", "Content-Type", "Authorization"},
		AllowCredentials: true,
	}))
	if mcpWrap != nil {
		chain = append(chain, mcpWrap) // before the sign-in, so its 403 and 401 header come first
	}

	if cfg.Auth.Mode == config.AuthModeFile {
		slogger.Info("Auth mode: file (local users, RS256-signed JWT)")
		slogger.Warn("file-based authentication is enabled — this is not recommended for production; please configure an IDP of your choice")
		chain = append(chain, middleware.LocalJWTAuthMiddleware(middleware.AuthConfig{
			SkipPaths:      cfg.Auth.SkipPaths,
			SkipValidation: false,
			ClaimMappings:  buildClaimMappings(cfg.Auth.ClaimMappings, roleScopeMap),
			KeyMap:         keyMap,
		}))
	} else {
		authenticator, err := buildAuthenticator(cfg, slogger, roleScopeMap, keyMap)
		if err != nil {
			return nil, err
		}
		chain = append(chain, authenticator.Middleware()...)
	}

	// Runs straight after authentication, so every later layer sees only
	// unrevoked service-account tokens.
	if revocations != nil {
		chain = append(chain, middleware.ServiceAccountRevocationMiddleware(keyMap, revocations))
	}

	// Resolve the organization claim (the platform UUID in file-based mode, or
	// the IDP's organization id in IDP mode) into the platform organization UUID
	// so downstream handlers scope their queries by the correct value.
	chain = append(chain, middleware.OrganizationResolverMiddleware(
		func(orgClaim string) (string, bool) {
			if org, err := orgRepo.GetOrganizationByIdpOrgRefUUID(orgClaim); err == nil && org != nil {
				return org.ID, true
			}
			if org, err := orgRepo.GetOrganizationByUUID(orgClaim); err == nil && org != nil {
				return org.ID, true
			}
			return "", false
		},
	))

	// Apply the OpenAPI-driven scope enforcer after authentication so identity
	// values are already in the context when scope checks run. It sits outside
	// the mux, so it is handed the mux itself to resolve the route pattern a
	// request will match — r.Pattern is not populated until the mux matches,
	// which happens after this middleware has already run.
	// Every route the spec declares a scope for must actually be registered under
	// that same pattern — otherwise the enforcer's deny-by-default would reject a
	// live endpoint at runtime. Catch the drift at startup instead.
	if cfg.Auth.Authorization.Enabled {
		if err := middleware.ValidateScopeRegistryRoutes(mux, scopeRegistry); err != nil {
			return nil, err
		}
	}

	// /mcp has no single scope: its tools check theirs per call.
	var scopeExtra []string
	if cfg.MCPServer.Enabled {
		scopeExtra = []string{"POST " + mcpserver.Path}
	}
	scopeEnforcer, err := middleware.ScopeEnforcer(scopeRegistry, middleware.ScopeEnforcerConfig{
		ValidationMode: cfg.Auth.Authorization.Mode,
		Enabled:        cfg.Auth.Authorization.Enabled,
		Routes:         mux,
		SkipPaths:      cfg.Auth.SkipPaths,
		ExemptRoutes:   scopeExtra,
		OnAccessDenied: auditService.RecordAccessDenied,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build scope enforcer: %w", err)
	}
	chain = append(chain, scopeEnforcer)

	// TEMP-READ-ONLY-MODE: reject write requests for organizations in read-only
	// mode. Registered after authentication, organization resolution and scope
	// enforcement so those behave exactly as before; only would-be-successful
	// writes become 503s. The exempt read-style routes are checked against the
	// mux at startup, whether or not the mode is enabled, so a renamed route
	// cannot leave a stale exemption behind. Remove with middleware/readonly.go.
	if err := middleware.ValidateReadOnlyExemptRoutes(mux); err != nil {
		return nil, err
	}
	readOnlyGuard, err := middleware.ReadOnlyGuard(middleware.ReadOnlyGuardConfig{
		ReadOnly:  &cfg.ReadOnly,
		Routes:    mux,
		SkipPaths: cfg.Auth.SkipPaths,
		Logger:    slogger,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build read-only guard: %w", err)
	}
	chain = append(chain, readOnlyGuard)
	// TEMP-READ-ONLY-MODE: end

	// Plugin "after" middleware — innermost, after auth + scope enforcement, just
	// before the mux. The authenticated org/identity are in the context here and
	// must be read from it, never from request input (GO-AUTH-005).
	for _, mw := range postChain {
		chain = append(chain, mw)
	}

	// Feature usage — innermost, directly around the mux: every call to a REST
	// API operation bound in featureusage/bindings.go is reported. It reads the
	// organization this chain resolved, and the form a handler parsed on the
	// same request. The reporter is built last (below) and looked up per call.
	if cfg.FeatureUsage.Enabled && cfg.FeatureUsage.Configured() {
		usageIndex, err := newFeatureUsageIndex(cfg.OpenAPISpecPath, mux, slogger)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize feature usage reporting: %w", err)
		}
		chain = append(chain, featureusage.Middleware(featureusage.MiddlewareConfig{
			Reporter: func() featureusage.Reporter { return featureUsage },
			Index:    usageIndex,
			Routes:   mux,
			Identity: featureUsageIdentity,
		}))
	}

	slogger.Info("WebSocket manager initialized",
		slog.Int("maxConnections", cfg.Listeners.WebSocket.MaxConnections),
		slog.Int("maxConnectionsPerGateway", cfg.Listeners.WebSocket.MaxConnectionsPerGateway),
		slog.Int("heartbeatTimeout", cfg.Listeners.WebSocket.ConnectionTimeout),
		slog.Int("rateLimitPerMin", cfg.Listeners.WebSocket.RateLimitPerMin),
	)

	// The health endpoints report whether the database is reachable. It is the same
	// checker that answered during the startup wait, so failure tracking carries over.
	registerHealthRoutes(mux, serving.health)

	// Built last, so no earlier startup failure leaves its delivery workers
	// running; no request is served before Start, so nothing is missed. It
	// comes before the success markers below, so a failure here still stops
	// the plugins and releases what startServing acquired.
	featureUsage, err = featureusage.NewFromConfig(cfg.FeatureUsage,
		service.NewFeatureUsageAttributor(orgRepo), slogger)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize feature usage reporting: %w", err)
	}

	startupOK = true
	built = true

	return &Server{
		featureUsage:   featureUsage,
		mux:            mux,
		handler:        gohttpkit.Chain(chain...)(mux),
		orgRepo:        orgRepo,
		projRepo:       projectRepo,
		apiRepo:        apiRepo,
		gatewayRepo:    gatewayRepo,
		wsManager:      wsManager,
		wsHandler:      wsHandler,
		wsPingInterval: wsConfig.HeartbeatInterval,
		timeoutService: timeoutService,
		dispatcher:     dispatcher,
		eventHub:       eventHub,
		auditService:   auditService,
		logger:         slogger,
		plugins:        plugins,
		listeners:      serving.listeners,
		quit:           serving.quit,
		markStarted:    serving.markStarted,
		stopHealth:     serving.stopHealth,
		db:             serving.db,
		revocations:    revocations,
		revocationPoll: saCfg.Revocation.PollInterval,
	}, nil
}

// buildIssuerKeyMap registers every issuer this server verifies. In idp mode
// the local entry exists only to verify SA tokens, so it is the SA kind.
func buildIssuerKeyMap(cfg *config.Server, saKeys *service.ServiceAccountKeys) (*middleware.IssuerKeyMap, error) {
	var keys []middleware.IssuerKeys
	sharedKey := saKeys != nil && !saKeys.OwnIssuer

	if cfg.Auth.Mode == config.AuthModeIDP {
		for _, iss := range cfg.Auth.IDP.Issuer {
			keys = append(keys, middleware.IssuerKeys{Issuer: iss, Kind: middleware.IssuerKindIDP})
		}
		if sharedKey {
			if saKeys.Issuer == "" {
				return nil, fmt.Errorf("auth.jwt.issuer must not be empty when it signs service-account tokens")
			}
			keys = append(keys, middleware.IssuerKeys{Issuer: saKeys.Issuer,
				Kind: middleware.IssuerKindServiceAccount,
				Keys: verifyKeys(saKeys)})
		}
	} else {
		// The map keys on iss, so an empty issuer would accept only tokens with none.
		if cfg.Auth.JWT.Issuer == "" {
			return nil, fmt.Errorf("auth.jwt.issuer must not be empty")
		}
		local := middleware.IssuerKeys{Issuer: cfg.Auth.JWT.Issuer, Kind: middleware.IssuerKindLocal}
		if cfg.Auth.Mode == config.AuthModeInternalToken && cfg.Auth.InternalToken.SkipValidation {
			// No auth.jwt key is required here; SA tokens on the shared key still verify.
			if sharedKey {
				local.Keys = verifyKeys(saKeys)
			}
		} else {
			pub, err := cfg.Auth.JWT.LoadPublicKey()
			if err != nil {
				return nil, fmt.Errorf("failed to load auth.jwt.public_key_file: %w", err)
			}
			local.Current = pub
		}
		keys = append(keys, local)
	}

	if saKeys != nil && saKeys.OwnIssuer {
		keys = append(keys, middleware.IssuerKeys{
			Issuer: saKeys.Issuer,
			Kind:   middleware.IssuerKindServiceAccount,
			Keys:   verifyKeys(saKeys),
		})
	}
	return middleware.NewIssuerKeyMap(cfg.Auth.ServiceAccount.Audience, keys...)
}

// verifyKeys maps each SA key's kid to its public key and algorithm.
func verifyKeys(saKeys *service.ServiceAccountKeys) map[string]middleware.VerifyKey {
	m := make(map[string]middleware.VerifyKey, len(saKeys.Keys))
	for _, k := range saKeys.Keys {
		m[k.JWK.Kid] = middleware.VerifyKey{Key: k.Public, Alg: k.JWK.Alg}
	}
	return m
}

// isServiceAccountSkipPath reports whether p is a public service-account route,
// dropped from the skip list when service accounts are off.
func isServiceAccountSkipPath(p string) bool {
	return p == constants.JWKSPath || strings.HasPrefix(p, constants.APIBasePath+"/service-accounts/")
}

// buildClaimMappings adapts the config-level claim name mapping (shared by all
// three auth modes) into the middleware package's ClaimMappings, attaching the
// resolved IDP-role-to-scope table alongside it.
func buildClaimMappings(cm config.ClaimMappings, roleScopeMap map[string][]string) middleware.ClaimMappings {
	return middleware.ClaimMappings{
		OrganizationClaim: cm.Organization,
		OrgNameClaim:      cm.OrgName,
		OrgHandleClaim:    cm.OrgHandle,
		UserIDClaim:       cm.UserID,
		UsernameClaim:     cm.Username,
		EmailClaim:        cm.Email,
		DisplayNameClaim:  cm.DisplayName,
		ScopeClaim:        cm.Scope,
		RolesClaimPath:    cm.Roles,
		RoleScopeMap:      roleScopeMap,
	}
}

// buildAuthenticator constructs an Authenticator from the server configuration.
// Only called when the auth mode is "internal_token" or "idp" (file mode wires
// its own local-JWT middleware).
func buildAuthenticator(cfg *config.Server, slogger *slog.Logger, roleScopeMap map[string][]string,
	keyMap *middleware.IssuerKeyMap) (middleware.Authenticator, error) {
	if cfg.Auth.Mode != config.AuthModeIDP {
		if cfg.Auth.InternalToken.SkipValidation {
			slogger.Info("Auth mode: internal_token (signature, expiry and issuer validation skipped — " +
				"tokens are trusted as minted by a trusted platform component; service-account tokens are still verified)")
		} else {
			slogger.Info("Auth mode: internal_token (asymmetric RS256 signature validation enabled)")
		}
		return middleware.NewJWTAuthenticator(
			middleware.LocalJWTAuthMiddleware(middleware.AuthConfig{
				SkipPaths:      cfg.Auth.SkipPaths,
				SkipValidation: cfg.Auth.InternalToken.SkipValidation,
				ClaimMappings:  buildClaimMappings(cfg.Auth.ClaimMappings, roleScopeMap),
				KeyMap:         keyMap,
			}),
		), nil
	}

	// IDP mode — same config fields for all providers (Thunder, Keycloak, Asgardeo, etc.)
	issuerURL := ""
	if len(cfg.Auth.IDP.Issuer) > 0 {
		issuerURL = cfg.Auth.IDP.Issuer[0]
	}
	idpCfg := commonmodels.IDPConfig{
		Enabled:    true,
		IssuerURL:  issuerURL,
		JWKSUrl:    cfg.Auth.IDP.JWKSUrl,
		ScopeClaim: cfg.Auth.ClaimMappings.Scope,
	}
	// Enforce audience validation only when at least one audience is configured.
	if len(cfg.Auth.IDP.Audience) > 0 {
		idpCfg.Audience = &cfg.Auth.IDP.Audience
	}
	// JWKS fetching goes to auth.idp.jwks_url, a destination configured in config.toml, so it
	// uses the shared client with platform_api.http_client's own policy rather than
	// net/http's unguarded default client. It is deliberately not subject to
	// server.network_security.access_control, which governs tenant- and user-supplied URLs.
	sharedClient, err := utils.NewConfiguredDestinationClient()
	if err != nil {
		return nil, fmt.Errorf("failed to obtain shared HTTP client for JWKS fetching: %w", err)
	}
	authCfg := commonmodels.AuthConfig{
		JWTConfig:  &idpCfg,
		SkipPaths:  cfg.Auth.SkipPaths,
		HTTPClient: sharedClient,
	}
	authMiddleware, err := authenticators.AuthMiddleware(authCfg, slogger)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize IDP auth middleware: %w", err)
	}
	claimsMiddleware := middleware.PlatformClaimsMiddleware(buildClaimMappings(cfg.Auth.ClaimMappings, roleScopeMap))

	idpLabel := cfg.Auth.IDP.Name
	if idpLabel == "" {
		idpLabel = "IDP"
	}
	slogger.Info("IDP authentication enabled",
		slog.String("name", idpLabel),
		slog.String("jwksUrl", cfg.Auth.IDP.JWKSUrl),
		slog.Any("issuers", cfg.Auth.IDP.Issuer),
	)
	// Locally signed (service-account) tokens bypass the IdP verifier by iss.
	// With none registered, the chain is exactly the IdP one.
	if keyMap.IsLocal(cfg.Auth.JWT.Issuer) || keyMap.IsLocal(cfg.Auth.ServiceAccount.Signing.Issuer) {
		return middleware.NewJWTAuthenticator(
			middleware.IssuerRoutingMiddleware(keyMap, middleware.AuthConfig{
				SkipPaths:     cfg.Auth.SkipPaths,
				ClaimMappings: buildClaimMappings(cfg.Auth.ClaimMappings, roleScopeMap),
				KeyMap:        keyMap,
			}, authMiddleware, claimsMiddleware),
		), nil
	}
	return middleware.NewJWTAuthenticator(
		authMiddleware,
		claimsMiddleware,
	), nil
}

// loadRoleScopeMap loads the role-to-scope mapping whenever one is configured.
// It is deliberately gated on neither the authentication mode nor the
// authorization mode: a token minted by an enterprise IDP carries the same roles
// claim whether the platform verifies it against a JWKS endpoint or with a local
// public key, and file-mode users name a role from this same file to inherit its
// scopes even while authorization itself runs in "scope" mode. Config validation
// requires the path wherever it is needed (role-mode authorization, service
// accounts), so an empty path here means nothing consumes the mapping.
func loadRoleScopeMap(cfg *config.Server, registry *middleware.ScopeRegistry, slogger *slog.Logger) (map[string][]string, error) {
	if cfg.Auth.Authorization.RoleToScopeMapping == "" {
		return nil, nil
	}

	m, err := middleware.LoadRoleScopeMap(cfg.Auth.Authorization.RoleToScopeMapping)
	if err != nil {
		return nil, fmt.Errorf("failed to load role mappings file: %w", err)
	}
	if err := middleware.ValidateRoleScopeMap(m, registry); err != nil {
		return nil, fmt.Errorf("invalid role-to-scope-mapping.yaml: %w", err)
	}
	slogger.Info("Loaded role-to-scope mapping", "path", cfg.Auth.Authorization.RoleToScopeMapping, "roles", len(m))

	return m, nil
}

// validateFileUserRoles checks that every role a file-mode user names exists in
// the loaded mapping. A typo would otherwise surface as a token whose scope
// claim silently lacks everything the role was meant to grant — a login that
// succeeds and then 403s on every request. Config validation already guarantees
// a mapping file is configured whenever a user names a role, so an empty map
// here means the file itself declares no roles.
func validateFileUserRoles(cfg *config.Server, roleScopeMap map[string][]string) error {
	if cfg.Auth.Mode != config.AuthModeFile {
		return nil
	}
	for i, u := range cfg.Auth.File.Users {
		for j, role := range u.Roles {
			if role == "" {
				continue
			}
			if _, ok := roleScopeMap[role]; !ok {
				return fmt.Errorf("auth.file.users[%d]: roles[%d] %q is not defined in %s",
					i, j, role, cfg.Auth.Authorization.RoleToScopeMapping)
			}
		}
	}
	return nil
}

// buildTLSConfig resolves the TLS listener configuration. The caller invokes it
// only when the HTTPS listener is enabled. Certificates are always required —
// there is no self-signed fallback; use the quickstart setup script (or your
// own tooling) to generate a pair and mount it.
func (s *Server) buildTLSConfig(httpsCfg config.HTTPSListener) (*tls.Config, error) {
	certFile := httpsCfg.CertFile
	keyFile := httpsCfg.KeyFile
	if certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("HTTPS listener enabled but server.https.cert_file / server.https.key_file is not configured")
	}

	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to load TLS certificates (cert %q / key %q): %w. "+
				"Mount a certificate pair and point server.https.cert_file / key_file at it, "+
				"or set server.https.enabled=false to serve plain HTTP behind a TLS-terminating proxy",
			certFile, keyFile, err,
		)
	}
	s.logger.Info("Using mounted certificates", "certFile", certFile, "keyFile", keyFile)

	// Config.Validate (validateListenersConfig) already rejects a bad
	// version/cipher/curve value before this ever runs in production, so an
	// error here can only come from a caller that bypassed validation.
	if err := config.ValidateHTTPSTLSVersions(httpsCfg.MinimumProtocolVersion, httpsCfg.MaximumProtocolVersion); err != nil {
		return nil, err
	}
	minVersion, _ := config.ParseHTTPSTLSVersion(httpsCfg.MinimumProtocolVersion)
	maxVersion, _ := config.ParseHTTPSTLSVersion(httpsCfg.MaximumProtocolVersion)

	cipherSuites, err := config.ParseHTTPSCiphers(httpsCfg.Ciphers)
	if err != nil {
		return nil, err
	}

	curves, err := config.ParseHTTPSEcdhCurves(httpsCfg.EcdhCurves)
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		Certificates:     []tls.Certificate{cert},
		MinVersion:       minVersion,
		MaxVersion:       maxVersion,
		CipherSuites:     cipherSuites, // nil == Go's own secure default set/order
		CurvePreferences: curves,
	}, nil
}

// featureUsageShutdownTimeout bounds how long shutdown waits for queued feature
// usage events, out of the 10s shutdown deadline. Usage reporting is best
// effort; the plugins shut down after it and keep the rest.
const featureUsageShutdownTimeout = 3 * time.Second

// featureUsageShutdownBudget is how long the reporter may take to flush, out
// of what is left of ctx: featureUsageShutdownTimeout, or half the remaining
// time when less than twice that is left, so the plugins shutting down after
// it always keep at least the other half.
func featureUsageShutdownBudget(ctx context.Context) time.Duration {
	budget := featureUsageShutdownTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if half := time.Until(deadline) / 2; half < budget {
			budget = half
		}
	}
	return budget
}

// Start switches the listeners bound during startup to the full API and blocks until
// a listener fails or a shutdown signal arrives, then shuts everything down.
func (s *Server) Start() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer signal.Stop(s.quit)

	go s.timeoutService.Start(ctx)
	go s.wsHandler.RunActiveStatusReassert(ctx, s.wsPingInterval)
	if s.revocations != nil {
		go s.revocations.Run(ctx, s.revocationPoll)
	}

	s.listeners.useHandler(s.handler)
	s.markStarted()
	s.logger.Info("Platform API started")

	err := s.waitForStop()
	cancel()
	s.teardown()
	return err
}

// teardown shuts down everything the server runs, in order: the listeners first, so no
// request is served any more, then the health refresher, the usage reporter, the
// plugins, the WebSocket manager, the event dispatcher, the event hub and the audit
// outputs, and last the database pool every one of them may use until it stops.
func (s *Server) teardown() {
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	s.listeners.shutdown(shutdownCtx)
	// No probe can be answered any more; stop pinging the database.
	if s.stopHealth != nil {
		s.stopHealth()
	}
	// After the listeners: no request can record usage any more, so what is
	// queued is everything left to deliver. It gets only part of what is
	// left of the shutdown deadline, so a stalled collector cannot leave the
	// plugins below none.
	if s.featureUsage != nil {
		usageCtx, usageCancel := context.WithTimeout(shutdownCtx, featureUsageShutdownBudget(shutdownCtx))
		if err := s.featureUsage.Close(usageCtx); err != nil {
			s.logger.Warn("Feature usage reporter shutdown", "error", err)
		}
		usageCancel()
	}
	for _, p := range s.plugins {
		if err := p.Shutdown(shutdownCtx); err != nil {
			s.logger.Error("Plugin shutdown error", "plugin", p.Name(), "error", err)
		}
	}
	s.wsManager.Shutdown()
	s.dispatcher.Shutdown()
	if err := s.eventHub.Close(); err != nil {
		s.logger.Error("EventHub close error", "error", err)
	}
	// After everything that can still record, so records from requests and plugins
	// that just finished are flushed. Its own bound: the servers may have used the
	// whole budget above.
	if s.auditService != nil {
		auditCtx, auditCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := s.auditService.Close(auditCtx); err != nil {
			s.logger.Error("Audit output close error", "error", err)
		}
		auditCancel()
	}
	if s.db != nil {
		if err := s.db.Close(); err != nil {
			s.logger.Error("Database pool close error", "error", err)
		}
	}
}

// GetMux returns the raw ServeMux for testing purposes.
func (s *Server) GetMux() *http.ServeMux {
	return s.mux
}

// seedFileBasedOrg ensures the file-based auth organization exists in the DB.
// It fetches by the configured handle (Organization.ID) first; only creates the
// org when no matching org is found. The organization's idp_organization_ref_uuid
// is stored back into cfg (Organization.UUID) so the login handler issues tokens
// whose `organization` claim matches the value the organization resolver looks up.
//
// It returns the organization's UUID when it creates the organization, and "" when it already existed.
func seedFileBasedOrg(cfg *config.Server, orgRepo repository.OrganizationRepository, slogger *slog.Logger) (string, error) {
	ba := &cfg.Auth.File

	existing, err := orgRepo.GetOrganizationByHandle(ba.Organization.ID)
	if err != nil {
		return "", fmt.Errorf("failed to check file-based organization: %w", err)
	}
	if existing != nil {
		// The `organization` claim is resolved via idp_organization_ref_uuid, so
		// carry that value (not the PK) even though they coincide for file-based orgs.
		ba.Organization.UUID = existing.IdpOrganizationRefUUID
		slogger.Info("File-based organization already exists", "uuid", existing.ID, "handle", existing.Handle)
		return "", nil
	}

	// Honor an operator-pinned UUID (config/env) so the org — and therefore the
	// `organization` claim — stays stable across restarts and fresh databases;
	// generate one only when none is configured.
	uuid := ba.Organization.UUID
	if uuid == "" {
		uuid, err = utils.GenerateUUID()
		if err != nil {
			return "", fmt.Errorf("failed to generate file-based organization UUID: %w", err)
		}
	}

	now := time.Now()
	org := &model.Organization{
		ID:     uuid,
		Name:   ba.Organization.DisplayName,
		Handle: ba.Organization.ID,
		Region: ba.Organization.Region,
		// File-based auth has no external IDP, so the organization references
		// itself: the org claim in issued tokens is this UUID, and the resolver
		// matches it via the same idp_organization_ref_uuid path as IDP orgs.
		IdpOrganizationRefUUID: uuid,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	if err := orgRepo.CreateOrganization(org); err != nil {
		return "", fmt.Errorf("failed to create file-based organization: %w", err)
	}
	ba.Organization.UUID = uuid
	slogger.Info("Seeded file-based organization", "uuid", org.ID, "handle", org.Handle)
	return org.ID, nil
}

// newPortalPublisher builds the real API Portal publisher. Each portal's
// shared key is resolved per-call from its own api_portals row via
// authRegistry — there is no server-wide key to read at startup.
func newPortalPublisher(authRegistry *service.APIPortalAuthRegistry, cfg *config.APIPortalPublication, slogger *slog.Logger) (service.PortalPublisher, error) {
	lightClient, err := client.NewRetryableHTTPClient(client.RetryConfig{
		MaxRetries:     cfg.MaxRetries,
		AttemptTimeout: cfg.RequestTimeout,
		Backoff:        cfg.RetryBackoff,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build the API Portal HTTP client: %w", err)
	}
	listingClient, err := client.NewRetryableHTTPClient(client.RetryConfig{
		MaxRetries:     cfg.MaxRetries,
		AttemptTimeout: cfg.ListingRequestTimeout,
		Backoff:        cfg.RetryBackoff,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build the API Portal listing HTTP client: %w", err)
	}
	contentClient, err := client.NewRetryableHTTPClient(client.RetryConfig{
		MaxRetries:     cfg.MaxRetries,
		AttemptTimeout: cfg.ContentRequestTimeout,
		Backoff:        cfg.RetryBackoff,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to build the API Portal content HTTP client: %w", err)
	}
	slogger.Info("Initialized the real HTTP publisher for API Publication",
		"requestTimeout", cfg.RequestTimeout,
		"listingRequestTimeout", cfg.ListingRequestTimeout,
		"contentRequestTimeout", cfg.ContentRequestTimeout,
		"maxRetries", cfg.MaxRetries,
		"retryBackoff", cfg.RetryBackoff,
		"overallTimeout", cfg.OverallTimeout)
	return service.NewHTTPPortalPublisher(authRegistry, lightClient, listingClient, contentClient, cfg.PlanListingBudget()), nil
}

// newAPIInvokeHandler builds the gateway relay behind the invoke route. An
// invalid allow_hosts entry fails startup. A gateway's endpoints are deployment
// configuration, so server.network_security.access_control does not apply to the
// relay; gateway_relay.egress.allow_hosts and the relay's own dial guard do.
func newAPIInvokeHandler(cfg *config.GatewayRelay, authz config.Authorization, apiService *service.APIService, graphqlAPIService *service.GraphQLAPIService, slogger *slog.Logger) (*handler.APIInvokeHandler, error) {
	policy, err := egress.Parse(egress.Spec{AllowHosts: cfg.Egress.AllowHosts, Logger: slogger})
	if err != nil {
		return nil, fmt.Errorf("invalid gateway_relay.egress: %w", err)
	}
	relay, err := gatewayrelay.NewRelay(gatewayrelay.RelayOptions{
		RequestTimeout:   cfg.RequestTimeout,
		MaxRequestBytes:  cfg.MaxRequestBytes,
		MaxResponseBytes: cfg.MaxResponseBytes,
		MaxConcurrent:    cfg.MaxConcurrent,
		MaxPending:       cfg.MaxPending,
		CAFile:           cfg.CAFile,
		TLSSkipVerify:    cfg.TLSSkipVerify,
		Egress:           policy,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to initialize the gateway relay: %w", err)
	}
	slogger.Info("Gateway relay ready", "egress", policy.Describe())
	return handler.NewAPIInvokeHandler(apiService, graphqlAPIService, relay, authz, cfg.MaxRequestBytes, cfg.RequestTimeout, slogger), nil
}

// newFeatureUsageIndex resolves the REST API operations bound in
// featureusage/bindings.go to the routes mux serves, using the OpenAPI
// document at specPath for their paths.
func newFeatureUsageIndex(specPath string, mux *http.ServeMux, logger *slog.Logger) (*featureusage.RouteIndex, error) {
	spec, err := os.ReadFile(specPath)
	if err != nil {
		return nil, fmt.Errorf("read the OpenAPI document %q: %w", specPath, err)
	}
	tax, err := featureusage.DefaultTaxonomy()
	if err != nil {
		return nil, fmt.Errorf("embedded taxonomy: %w", err)
	}
	index, err := featureusage.NewRouteIndex(spec, mux, tax, logger)
	if err != nil {
		return nil, err
	}
	logger.Info("Feature usage: reporting calls to bound REST API operations", slog.Int("routes", index.Len()))
	return index, nil
}

// featureUsageIdentity returns the platform organization and the acting
// user's subject from the authenticated request context.
func featureUsageIdentity(r *http.Request) (orgUUID, actorSubject string) {
	orgUUID, _ = middleware.GetOrganizationFromRequest(r)
	actorSubject, _ = middleware.GetActorIdentityFromRequest(r)
	return orgUUID, actorSubject
}
