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

package handler

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/middleware"
	"github.com/wso2/api-platform/platform-api/internal/router"
	"github.com/wso2/api-platform/platform-api/internal/service"

	"github.com/wso2/api-platform/httpkit/httputil"
)

// LLMProviderDeploymentHandler handles LLM provider deployment endpoints
// using the shared deployment model.
type LLMProviderDeploymentHandler struct {
	deploymentService *service.LLMProviderDeploymentService
	identity          *service.IdentityService
	slogger           *slog.Logger
}

// LLMProxyDeploymentHandler handles LLM proxy deployment endpoints
// using the shared deployment model.
type LLMProxyDeploymentHandler struct {
	deploymentService *service.LLMProxyDeploymentService
	identity          *service.IdentityService
	slogger           *slog.Logger
}

func NewLLMProviderDeploymentHandler(deploymentService *service.LLMProviderDeploymentService, identity *service.IdentityService, slogger *slog.Logger) *LLMProviderDeploymentHandler {
	return &LLMProviderDeploymentHandler{deploymentService: deploymentService, identity: identity, slogger: slogger}
}

func NewLLMProxyDeploymentHandler(deploymentService *service.LLMProxyDeploymentService, identity *service.IdentityService, slogger *slog.Logger) *LLMProxyDeploymentHandler {
	return &LLMProxyDeploymentHandler{deploymentService: deploymentService, identity: identity, slogger: slogger}
}

// DeployLLMProvider handles POST /api/v0.9/llm-providers/{llmProviderId}/deployments
func (h *LLMProviderDeploymentHandler) DeployLLMProvider(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	providerId := r.PathValue("llmProviderId")
	if providerId == "" {
		return apperror.ValidationFailed.New("LLM provider ID is required")
	}

	var req api.DeployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return apperror.ValidationFailed.Wrap(err, "Invalid request body").
			WithLogMessage(fmt.Sprintf("invalid LLM provider deployment request body for provider %s", providerId))
	}

	if req.Name == "" {
		return apperror.LLMProviderDeploymentValidationFailed.New("name is required")
	}
	if req.Base == "" {
		return apperror.LLMProviderDeploymentValidationFailed.New("base is required (use 'current' or a deploymentId)")
	}
	if strings.TrimSpace(req.GatewayId) == "" {
		return apperror.LLMProviderDeploymentValidationFailed.New("gatewayId is required")
	}

	createdBy, err := resolveActorErr(r, h.identity, "deploy LLM provider")
	if err != nil {
		return err
	}

	deployment, err := h.deploymentService.DeployLLMProvider(providerId, &req, orgId, createdBy)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to deploy LLM provider %s", providerId))
	}

	setLocation(w, "llm-providers", providerId, "deployments", deployment.DeploymentId.String())
	httputil.WriteJSON(w, http.StatusCreated, deployment)
	return nil
}

// UndeployLLMProviderDeployment handles POST /api/v0.9/llm-providers/{llmProviderId}/deployments/{deploymentId}/undeploy
func (h *LLMProviderDeploymentHandler) UndeployLLMProviderDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	providerId := r.PathValue("llmProviderId")
	deploymentId := r.PathValue("deploymentId")
	gatewayId := r.URL.Query().Get("gatewayId")

	if providerId == "" {
		return apperror.ValidationFailed.New("LLM provider ID is required")
	}
	actor, err := resolveActorErr(r, h.identity, "undeploy LLM provider")
	if err != nil {
		return err
	}
	deployment, err := h.deploymentService.UndeployLLMProviderDeployment(providerId, deploymentId, gatewayId, orgId, actor)
	if err != nil {
		// DP-originated artifacts are read-only: undeployment cannot be initiated from the CP.
		return serviceError(err, fmt.Sprintf("failed to undeploy LLM provider %s deployment %s on gateway %q", providerId, deploymentId, gatewayId))
	}

	httputil.WriteJSON(w, http.StatusOK, deployment)
	return nil
}

// RestoreLLMProviderDeployment handles POST /api/v0.9/llm-providers/{llmProviderId}/deployments/{deploymentId}/restore
func (h *LLMProviderDeploymentHandler) RestoreLLMProviderDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	providerId := r.PathValue("llmProviderId")
	deploymentId := r.PathValue("deploymentId")
	gatewayId := r.URL.Query().Get("gatewayId")

	if providerId == "" {
		return apperror.ValidationFailed.New("LLM provider ID is required")
	}
	actor, err := resolveActorErr(r, h.identity, "restore LLM provider deployment")
	if err != nil {
		return err
	}
	deployment, err := h.deploymentService.RestoreLLMProviderDeployment(providerId, deploymentId, gatewayId, orgId, actor)
	if err != nil {
		// DP-originated artifacts are read-only: restore cannot be initiated from the CP.
		return serviceError(err, fmt.Sprintf("failed to restore LLM provider %s deployment %s on gateway %q", providerId, deploymentId, gatewayId))
	}

	httputil.WriteJSON(w, http.StatusOK, deployment)
	return nil
}

// DeleteLLMProviderDeployment handles DELETE /api/v0.9/llm-providers/{llmProviderId}/deployments/{deploymentId}
func (h *LLMProviderDeploymentHandler) DeleteLLMProviderDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	providerId := r.PathValue("llmProviderId")
	deploymentId := r.PathValue("deploymentId")

	if providerId == "" {
		return apperror.ValidationFailed.New("LLM provider ID is required")
	}
	if deploymentId == "" {
		return apperror.ValidationFailed.New("Deployment ID is required")
	}

	actor, err := resolveActorErr(r, h.identity, "delete LLM provider deployment")
	if err != nil {
		return err
	}
	err = h.deploymentService.DeleteLLMProviderDeployment(providerId, deploymentId, orgId, actor)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to delete LLM provider %s deployment %s", providerId, deploymentId))
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// GetLLMProviderDeployment handles GET /api/v0.9/llm-providers/{llmProviderId}/deployments/{deploymentId}
func (h *LLMProviderDeploymentHandler) GetLLMProviderDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	providerId := r.PathValue("llmProviderId")
	deploymentId := r.PathValue("deploymentId")

	if providerId == "" {
		return apperror.ValidationFailed.New("LLM provider ID is required")
	}
	if deploymentId == "" {
		return apperror.ValidationFailed.New("Deployment ID is required")
	}

	deployment, err := h.deploymentService.GetLLMProviderDeployment(providerId, deploymentId, orgId)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to get LLM provider %s deployment %s", providerId, deploymentId))
	}

	httputil.WriteJSON(w, http.StatusOK, deployment)
	return nil
}

// GetLLMProviderDeployments handles GET /api/v0.9/llm-providers/{llmProviderId}/deployments
func (h *LLMProviderDeploymentHandler) GetLLMProviderDeployments(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	providerId := r.PathValue("llmProviderId")
	if providerId == "" {
		return apperror.ValidationFailed.New("LLM provider ID is required")
	}

	q := r.URL.Query()
	var gatewayId, status *string
	if v := q.Get("gatewayId"); v != "" {
		gatewayId = &v
	}
	if v := q.Get("status"); v != "" {
		status = &v
	}

	limit, offset := parsePagination(r)

	deployments, err := h.deploymentService.GetLLMProviderDeployments(providerId, orgId, gatewayId, status)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to get LLM provider %s deployments", providerId))
	}

	paginateDeploymentList(deployments, limit, offset)
	httputil.WriteJSON(w, http.StatusOK, deployments)
	return nil
}

// RegisterRoutes registers all LLM provider deployment-related routes
func (h *LLMProviderDeploymentHandler) RegisterRoutes(mux router.Router) {
	base := constants.APIBasePath + "/llm-providers/{llmProviderId}"
	mux.HandleFunc("POST "+base+"/deployments", middleware.MapErrors(h.slogger, h.DeployLLMProvider))
	mux.HandleFunc("POST "+base+"/deployments/{deploymentId}/undeploy", middleware.MapErrors(h.slogger, h.UndeployLLMProviderDeployment))
	mux.HandleFunc("POST "+base+"/deployments/{deploymentId}/restore", middleware.MapErrors(h.slogger, h.RestoreLLMProviderDeployment))
	mux.HandleFunc("GET "+base+"/deployments", middleware.MapErrors(h.slogger, h.GetLLMProviderDeployments))
	mux.HandleFunc("GET "+base+"/deployments/{deploymentId}", middleware.MapErrors(h.slogger, h.GetLLMProviderDeployment))
	mux.HandleFunc("DELETE "+base+"/deployments/{deploymentId}", middleware.MapErrors(h.slogger, h.DeleteLLMProviderDeployment))

	// The same build endpoints every artifact kind has, on this kind's own path.
	BuildRoutes{
		Service:   h.deploymentService,
		Segment:   "llm-providers",
		PathParam: "llmProviderId",
		Subject:   "LLM provider",
		Identity:  h.identity,
		Slogger:   h.slogger,
	}.Register(mux)
}

// DeployLLMProxy handles POST /api/v0.9/llm-proxies/{llmProxyId}/deployments
func (h *LLMProxyDeploymentHandler) DeployLLMProxy(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	proxyId := r.PathValue("llmProxyId")
	if proxyId == "" {
		return apperror.ValidationFailed.New("LLM proxy ID is required")
	}

	var req api.DeployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return apperror.ValidationFailed.Wrap(err, "Invalid request body").
			WithLogMessage(fmt.Sprintf("invalid LLM proxy deployment request body for proxy %s", proxyId))
	}

	if req.Name == "" {
		return apperror.LLMProxyDeploymentValidationFailed.New("name is required")
	}
	if req.Base == "" {
		return apperror.LLMProxyDeploymentValidationFailed.New("base is required (use 'current' or a deploymentId)")
	}
	if strings.TrimSpace(req.GatewayId) == "" {
		return apperror.LLMProxyDeploymentValidationFailed.New("gatewayId is required")
	}

	createdBy, err := resolveActorErr(r, h.identity, "deploy LLM proxy")
	if err != nil {
		return err
	}

	deployment, err := h.deploymentService.DeployLLMProxy(proxyId, &req, orgId, createdBy)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to deploy LLM proxy %s", proxyId))
	}

	setLocation(w, "llm-proxies", proxyId, "deployments", deployment.DeploymentId.String())
	httputil.WriteJSON(w, http.StatusCreated, deployment)
	return nil
}

// UndeployLLMProxyDeployment handles POST /api/v0.9/llm-proxies/{llmProxyId}/deployments/{deploymentId}/undeploy
func (h *LLMProxyDeploymentHandler) UndeployLLMProxyDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	proxyId := r.PathValue("llmProxyId")
	deploymentId := r.PathValue("deploymentId")
	gatewayId := r.URL.Query().Get("gatewayId")

	if proxyId == "" {
		return apperror.ValidationFailed.New("LLM proxy ID is required")
	}
	actor, err := resolveActorErr(r, h.identity, "undeploy LLM proxy")
	if err != nil {
		return err
	}
	deployment, err := h.deploymentService.UndeployLLMProxyDeployment(proxyId, deploymentId, gatewayId, orgId, actor)
	if err != nil {
		// DP-originated artifacts are read-only: undeployment cannot be initiated from the CP.
		return serviceError(err, fmt.Sprintf("failed to undeploy LLM proxy %s deployment %s on gateway %q", proxyId, deploymentId, gatewayId))
	}

	httputil.WriteJSON(w, http.StatusOK, deployment)
	return nil
}

// RestoreLLMProxyDeployment handles POST /api/v0.9/llm-proxies/{llmProxyId}/deployments/{deploymentId}/restore
func (h *LLMProxyDeploymentHandler) RestoreLLMProxyDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	proxyId := r.PathValue("llmProxyId")
	deploymentId := r.PathValue("deploymentId")
	gatewayId := r.URL.Query().Get("gatewayId")

	if proxyId == "" {
		return apperror.ValidationFailed.New("LLM proxy ID is required")
	}
	actor, err := resolveActorErr(r, h.identity, "restore LLM proxy deployment")
	if err != nil {
		return err
	}
	deployment, err := h.deploymentService.RestoreLLMProxyDeployment(proxyId, deploymentId, gatewayId, orgId, actor)
	if err != nil {
		// DP-originated artifacts are read-only: restore cannot be initiated from the CP.
		return serviceError(err, fmt.Sprintf("failed to restore LLM proxy %s deployment %s on gateway %q", proxyId, deploymentId, gatewayId))
	}

	httputil.WriteJSON(w, http.StatusOK, deployment)
	return nil
}

// DeleteLLMProxyDeployment handles DELETE /api/v0.9/llm-proxies/{llmProxyId}/deployments/{deploymentId}
func (h *LLMProxyDeploymentHandler) DeleteLLMProxyDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	proxyId := r.PathValue("llmProxyId")
	deploymentId := r.PathValue("deploymentId")

	if proxyId == "" {
		return apperror.ValidationFailed.New("LLM proxy ID is required")
	}
	if deploymentId == "" {
		return apperror.ValidationFailed.New("Deployment ID is required")
	}

	actor, err := resolveActorErr(r, h.identity, "delete LLM proxy deployment")
	if err != nil {
		return err
	}
	err = h.deploymentService.DeleteLLMProxyDeployment(proxyId, deploymentId, orgId, actor)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to delete LLM proxy %s deployment %s", proxyId, deploymentId))
	}

	w.WriteHeader(http.StatusNoContent)
	return nil
}

// GetLLMProxyDeployment handles GET /api/v0.9/llm-proxies/{llmProxyId}/deployments/{deploymentId}
func (h *LLMProxyDeploymentHandler) GetLLMProxyDeployment(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	proxyId := r.PathValue("llmProxyId")
	deploymentId := r.PathValue("deploymentId")

	if proxyId == "" {
		return apperror.ValidationFailed.New("LLM proxy ID is required")
	}
	if deploymentId == "" {
		return apperror.ValidationFailed.New("Deployment ID is required")
	}

	deployment, err := h.deploymentService.GetLLMProxyDeployment(proxyId, deploymentId, orgId)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to get LLM proxy %s deployment %s", proxyId, deploymentId))
	}

	httputil.WriteJSON(w, http.StatusOK, deployment)
	return nil
}

// GetLLMProxyDeployments handles GET /api/v0.9/llm-proxies/{llmProxyId}/deployments
func (h *LLMProxyDeploymentHandler) GetLLMProxyDeployments(w http.ResponseWriter, r *http.Request) error {
	orgId, exists := middleware.GetOrganizationFromRequest(r)
	if !exists {
		return apperror.Unauthorized.New().
			WithLogMessage("organization claim not found in token")
	}

	proxyId := r.PathValue("llmProxyId")
	if proxyId == "" {
		return apperror.ValidationFailed.New("LLM proxy ID is required")
	}

	q := r.URL.Query()
	var gatewayId, status *string
	if v := q.Get("gatewayId"); v != "" {
		gatewayId = &v
	}
	if v := q.Get("status"); v != "" {
		status = &v
	}

	limit, offset := parsePagination(r)

	deployments, err := h.deploymentService.GetLLMProxyDeployments(proxyId, orgId, gatewayId, status)
	if err != nil {
		return serviceError(err, fmt.Sprintf("failed to get LLM proxy %s deployments", proxyId))
	}

	paginateDeploymentList(deployments, limit, offset)
	httputil.WriteJSON(w, http.StatusOK, deployments)
	return nil
}

// RegisterRoutes registers all LLM proxy deployment-related routes
func (h *LLMProxyDeploymentHandler) RegisterRoutes(mux router.Router) {
	base := constants.APIBasePath + "/llm-proxies/{llmProxyId}"
	mux.HandleFunc("POST "+base+"/deployments", middleware.MapErrors(h.slogger, h.DeployLLMProxy))
	mux.HandleFunc("POST "+base+"/deployments/{deploymentId}/undeploy", middleware.MapErrors(h.slogger, h.UndeployLLMProxyDeployment))
	mux.HandleFunc("POST "+base+"/deployments/{deploymentId}/restore", middleware.MapErrors(h.slogger, h.RestoreLLMProxyDeployment))
	mux.HandleFunc("GET "+base+"/deployments", middleware.MapErrors(h.slogger, h.GetLLMProxyDeployments))
	mux.HandleFunc("GET "+base+"/deployments/{deploymentId}", middleware.MapErrors(h.slogger, h.GetLLMProxyDeployment))
	mux.HandleFunc("DELETE "+base+"/deployments/{deploymentId}", middleware.MapErrors(h.slogger, h.DeleteLLMProxyDeployment))

	// The same build endpoints every artifact kind has, on this kind's own path.
	BuildRoutes{
		Service:   h.deploymentService,
		Segment:   "llm-proxies",
		PathParam: "llmProxyId",
		Subject:   "LLM proxy",
		Identity:  h.identity,
		Slogger:   h.slogger,
	}.Register(mux)
}
