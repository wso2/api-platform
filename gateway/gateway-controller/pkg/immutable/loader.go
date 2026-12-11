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

package immutable

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"encoding/json"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/backend"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/agent"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/budget"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/restapi"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// artifactContentTypes maps supported file extensions to their content types.
var artifactContentTypes = map[string]string{
	".yaml": "application/x-yaml",
	".yml":  "application/x-yaml",
	".json": "application/json",
}

// ImmutableGW manages immutable gateway mode: artifact loading on startup and
// read-only enforcement on the management API at runtime.
// When cfg.Enabled is false, all methods are no-ops.
type ImmutableGW struct {
	cfg            config.ImmutableGatewayConfig
	restAPIService *restapi.RestAPIService
	llmService     *utils.LLMDeploymentService
	mcpService     *utils.MCPDeploymentService
	agentService   *agent.AgentService
	budgetService  *budget.Service
	parser         *config.Parser
	// backendService applies kind: Backend artifacts; nil when the storage backend has none.
	backendService *backend.Service
}

// SetBackendService wires the service that applies gateway-wide Backend artifacts.
func (g *ImmutableGW) SetBackendService(svc *backend.Service) {
	g.backendService = svc
}

// SetBudgetService sets what creates Budget artifacts: the budget service, or nil when
// budgets are disabled ([ai_cost.budgets]), in which case a Budget artifact
// fails the load.
func (g *ImmutableGW) SetBudgetService(svc *budget.Service) {
	g.budgetService = svc
}

// NewImmutableGW creates an ImmutableGW. All methods are no-ops when cfg.Enabled is false.
func NewImmutableGW(
	cfg config.ImmutableGatewayConfig,
	restAPIService *restapi.RestAPIService,
	llmService *utils.LLMDeploymentService,
	mcpService *utils.MCPDeploymentService,
	agentService *agent.AgentService,
) *ImmutableGW {
	if cfg.Enabled && restAPIService == nil {
		panic("ImmutableGW requires non-nil RestAPIService when immutable mode is enabled")
	}
	return &ImmutableGW{
		cfg:            cfg,
		restAPIService: restAPIService,
		llmService:     llmService,
		mcpService:     mcpService,
		agentService:   agentService,
		parser:         config.NewParser(),
	}
}

// LoadArtifacts walks the configured artifacts directory and applies all YAML resources
// via the service layer in dependency order. It is a no-op when immutable mode is disabled.
// All artifacts are attempted; any failures are collected and returned as a single joined
// error so the caller sees the full set of problems on startup.
func (g *ImmutableGW) LoadArtifacts(log *slog.Logger) error {
	if !g.cfg.Enabled {
		return nil
	}

	log.Info("Scanning artifacts directory for immutable gateway", slog.String("dir", g.cfg.ArtifactsDir))

	type artifact struct {
		path        string
		data        []byte
		kind        string
		contentType string
	}

	// Dependency order:
	//   pass1: LlmProviderTemplate, Backend — no dependencies (a Backend goes first so an
	//          API naming it as a fixed target serves it from the first request)
	//   pass2: LlmProvider, ModelEndpoint — depend on LlmProviderTemplate (an endpoint
	//          on its inbound template)
	//   pass3: RestApi, WebSubApi, LlmProxy, Mcp, Agent, Model, Budget — LlmProxy and Model
	//          depend on LlmProvider, and a Model is loaded after the endpoints it names; an
	//          Agent references no other artifact, and a Budget names LLM providers only by
	//          handle, so neither needs an earlier pass
	var pass1, pass2, pass3 []artifact

	filePaths, err := collectArtifacts(g.cfg.ArtifactsDir)
	if err != nil {
		return err
	}

	for _, path := range filePaths {
		ext := strings.ToLower(filepath.Ext(path))
		contentType, ok := artifactContentTypes[ext]
		if !ok {
			log.Warn("Skipping file with unsupported extension", slog.String("path", path))
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read artifact %s: %w", path, err)
		}

		var envelope struct {
			Kind string `yaml:"kind" json:"kind"`
		}
		if err := g.parser.Parse(data, contentType, &envelope); err != nil {
			return fmt.Errorf("failed to parse kind from %s: %w", path, err)
		}
		if envelope.Kind == "" {
			return fmt.Errorf("artifact %s has no 'kind' field", path)
		}

		a := artifact{path: path, data: data, kind: envelope.Kind, contentType: contentType}
		switch envelope.Kind {
		case string(api.LLMProviderTemplateKindLlmProviderTemplate), models.KindBackend:
			pass1 = append(pass1, a)
		case models.KindLlmProvider, models.KindModelEndpoint:
			pass2 = append(pass2, a)
		case models.KindRestApi, models.KindWebSubApi, models.KindLlmProxy, models.KindMcp, models.KindAgent,
			models.KindModel, models.KindBudget:
			pass3 = append(pass3, a)
		default:
			return fmt.Errorf("artifact %s has unsupported kind %q", path, envelope.Kind)
		}
	}

	templates, backends := 0, 0
	for _, a := range pass1 {
		if a.kind == models.KindBackend {
			backends++
		} else {
			templates++
		}
	}
	total := len(pass1) + len(pass2) + len(pass3)
	log.Info("Discovered artifacts", slog.Int("total", total),
		slog.Int("llm_provider_templates", templates),
		slog.Int("backends", backends),
		slog.Int("llm_providers", len(pass2)))

	var errs []error
	for _, a := range append(append(pass1, pass2...), pass3...) {
		if err := g.applyArtifact(a.path, a.kind, a.contentType, a.data, log); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}

	log.Info("All immutable gateway artifacts loaded", slog.Int("count", total))
	return nil
}

func (g *ImmutableGW) applyArtifact(path, kind, contentType string, data []byte, log *slog.Logger) error {
	log.Info("Applying artifact", slog.String("path", path), slog.String("kind", kind))

	switch kind {
	case models.KindBackend:
		if g.backendService == nil {
			return fmt.Errorf("failed to apply %s %s: global backends are not available on this gateway", kind, path)
		}
		if _, err := g.backendService.Create(backend.Request{
			Body:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case string(api.LLMProviderTemplateKindLlmProviderTemplate):
		if _, err := g.llmService.CreateLLMProviderTemplate(utils.LLMTemplateParams{
			Spec:        data,
			ContentType: contentType,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindRestApi, models.KindWebSubApi:
		if _, err := g.restAPIService.Create(restapi.CreateParams{
			Body:        data,
			ContentType: contentType,
			Kind:        kind,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindLlmProvider:
		if _, err := g.llmService.CreateLLMProvider(utils.LLMDeploymentParams{
			Data:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindLlmProxy:
		if _, err := g.llmService.CreateLLMProxy(utils.LLMDeploymentParams{
			Data:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindMcp:
		if _, err := g.mcpService.CreateMCPProxy(utils.MCPDeploymentParams{
			Data:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindModelEndpoint:
		if _, err := g.llmService.CreateModelEndpoint(utils.LLMDeploymentParams{
			Data:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindModel:
		if _, err := g.llmService.CreateModel(utils.LLMDeploymentParams{
			Data:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindAgent:
		if _, err := g.agentService.Create(agent.CreateParams{
			Body:        data,
			ContentType: contentType,
			Origin:      models.OriginGatewayAPI,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	case models.KindBudget:
		if g.budgetService == nil {
			return fmt.Errorf("failed to apply %s %s: budgets are not enabled ([ai_cost.budgets])", kind, path)
		}
		if _, err := g.budgetService.Create(budget.CreateParams{
			Body:        data,
			ContentType: contentType,
			Logger:      log,
		}); err != nil {
			return fmt.Errorf("failed to apply %s %s: %w", kind, path, err)
		}
	}
	return nil
}

// collectArtifacts lists files in dir, skipping dot-prefixed entries.
func collectArtifacts(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading artifacts dir %s: %w", dir, err)
	}
	var paths []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fi, err := os.Stat(path)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}
		if fi.IsDir() {
			nested, err := collectArtifacts(path)
			if err != nil {
				return nil, err
			}
			paths = append(paths, nested...)
			continue
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// Middleware returns a handler that rejects POST, PUT, and DELETE with 405
// when immutable mode is enabled. When disabled, it returns a passthrough handler.
func (g *ImmutableGW) Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !g.cfg.Enabled {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPost, http.MethodPut, http.MethodDelete:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusMethodNotAllowed)
				_ = json.NewEncoder(w).Encode(api.ErrorResponse{
					Status:  "error",
					Message: "Gateway is in immutable mode. Mutating operations are not allowed.",
				})
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}
