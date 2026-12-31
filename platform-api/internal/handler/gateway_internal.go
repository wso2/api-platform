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

package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/dto"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/router"
	"github.com/wso2/api-platform/platform-api/internal/utils"

	"github.com/wso2/api-platform/platform-api/internal/service"

	"github.com/wso2/api-platform/httpkit/httputil"
)

// hmacSecretDecrypter is the minimal surface needed from a WebSub HMAC secret
// service. Defined as a local interface so the handler does not import the
// concrete implementation (which lives in the event-gateway plugin).
type hmacSecretDecrypter interface {
	ListByArtifactUUID(artifactUUID, orgUUID string) ([]*model.WebSubAPIHmacSecret, error)
	DecryptSecret(s *model.WebSubAPIHmacSecret) (string, error)
}

type GatewayInternalAPIHandler struct {
	gatewayService         *service.GatewayService
	gatewayInternalService *service.GatewayInternalAPIService
	artifactImportService  *service.ArtifactImportService
	hmacSecretService      hmacSecretDecrypter // nil in OSS builds
	secretService          *service.SecretService
	readOnly               readOnlyMode // TEMP-READ-ONLY-MODE: remove with gateway_internal_readonly.go
	slogger                *slog.Logger
}

func NewGatewayInternalAPIHandler(gatewayService *service.GatewayService,
	gatewayInternalService *service.GatewayInternalAPIService,
	artifactImportService *service.ArtifactImportService,
	secretService *service.SecretService,
	slogger *slog.Logger) *GatewayInternalAPIHandler {
	return &GatewayInternalAPIHandler{
		gatewayService:         gatewayService,
		gatewayInternalService: gatewayInternalService,
		secretService:          secretService,
		artifactImportService:  artifactImportService,
		slogger:                slogger,
	}
}

// SetHmacSecretService wires in the HMAC secret service. Called by the server
// after the event-gateway plugin is initialized (experimental builds only).
func (h *GatewayInternalAPIHandler) SetHmacSecretService(svc hmacSecretDecrypter) {
	h.hmacSecretService = svc
}

// internalErrorFromApp renders a catalog error in the Gateway Internal API's
// error shape (see dto.InternalErrorResponse). That shape has no structured
// field for Details, so a map detail — the registered vs reported values on a
// manifest mismatch — is flattened into the description, sorted by key so the
// rendering is stable. LogMessage is internal-only and is never surfaced here.
func internalErrorFromApp(e *apperror.Error) dto.InternalErrorResponse {
	description := e.Message
	if details, ok := e.Details.(map[string]string); ok && len(details) > 0 {
		keys := make([]string, 0, len(details))
		for k := range details {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%s", k, details[k]))
		}
		description = fmt.Sprintf("%s (%s)", description, strings.Join(parts, ", "))
	}
	return dto.NewInternalErrorResponse(e.HTTPStatus, http.StatusText(e.HTTPStatus), description)
}

// authenticateRequest extracts the API key from headers and authenticates the gateway.
//
// An absent header and a rejected key are reported distinctly, matching the
// Gateway Internal API contract. This is not a credential-probing oracle: the
// "header is required" branch fires only when the caller sent no key at all —
// something the caller already knows — while every outcome of VerifyToken
// (unknown key, expired key, or a backend failure) collapses to the same
// "Invalid or expired API key" response. A backend failure is still logged at
// ERROR so an outage is not silently indistinguishable from a bad key.
func (h *GatewayInternalAPIHandler) authenticateRequest(w http.ResponseWriter, r *http.Request) (orgID, gatewayID string, ok bool) {
	clientIP := r.RemoteAddr
	if i := strings.LastIndex(clientIP, ":"); i != -1 {
		clientIP = clientIP[:i]
	}

	apiKey := r.Header.Get("api-key")
	if apiKey == "" {
		h.slogger.Warn("Gateway authentication failed", "clientIP", clientIP, "detail", "api-key header absent")
		httputil.WriteJSON(w, http.StatusUnauthorized, dto.NewInternalErrorResponse(401, "Unauthorized",
			"API key is required. Provide 'api-key' header."))
		return "", "", false
	}

	gateway, err := h.gatewayService.VerifyToken(apiKey)
	if err != nil {
		var appErr *apperror.Error
		if errors.As(err, &appErr) && appErr.HTTPStatus == http.StatusUnauthorized {
			h.slogger.Warn("Gateway authentication failed",
				"clientIP", clientIP, "detail", appErr.LogMessage)
		} else {
			h.slogger.Error("Gateway authentication errored", "clientIP", clientIP, "error", err)
		}
		httputil.WriteJSON(w, http.StatusUnauthorized, dto.NewInternalErrorResponse(401, "Unauthorized",
			"Invalid or expired API key"))
		return "", "", false
	}
	return gateway.OrganizationID, gateway.ID, true
}

// writeArtifactFetchFailure answers a single-artifact fetch that failed for a
// reason every kind shares, once the handler has ruled out its own not-found
// cases. A deployment whose secret platform-api could not inline for this
// gateway is refused with 422 and a description the gateway's log will carry
// (the released controllers log the response body); the service has already
// marked that deployment FAILED. Anything else is a 500, logged here because
// the cause never reaches the gateway.
func (h *GatewayInternalAPIHandler) writeArtifactFetchFailure(w http.ResponseWriter, r *http.Request, kind, artifactID, orgID, gatewayID string, err error) {
	clientIP := r.RemoteAddr
	if i := strings.LastIndex(clientIP, ":"); i != -1 {
		clientIP = clientIP[:i]
	}
	if apperror.DeploymentSecretResolutionFailed.Is(err) {
		h.slogger.Warn("Refused deployment fetch: secret could not be resolved for gateway",
			"clientIP", clientIP, "kind", kind, "artifactID", artifactID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusUnprocessableEntity, dto.NewInternalErrorResponse(422, "Unprocessable Entity",
			"A secret referenced by this deployment could not be resolved for this gateway. "+
				"The deployment is marked FAILED with reason SECRET_RESOLUTION_FAILED; restore the secret and redeploy."))
		return
	}
	h.slogger.Error("Failed to get "+kind,
		"clientIP", clientIP, "kind", kind, "artifactID", artifactID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
	httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
		"Failed to get "+kind))
}

// GetAPI handles GET /api/internal/v1/apis/:apiId
func (h *GatewayInternalAPIHandler) GetAPI(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	apiID := r.PathValue("apiId")
	if apiID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"API ID is required"))
		return
	}

	api, err := h.gatewayInternalService.GetActiveDeploymentByGateway(apiID, orgID, gatewayID)
	if err != nil {
		if apperror.DeploymentNotActive.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this API on this gateway"))
			return
		}
		if apperror.RESTAPINotFound.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"API not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "API", apiID, orgID, gatewayID, err)
		return
	}

	// Create ZIP file from API YAML file
	zipData, err := utils.CreateAPIYamlZip(api)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "apiID", apiID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create API package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"api-%s.zip\"", apiID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// ImportGatewayArtifacts handles POST /api/internal/v1/artifacts/import-gateway-artifacts.
// It is the generic bulk DP->CP push endpoint. The request is multipart/form-data with an
// "artifacts" zip part (containing the artifacts.json file — a JSON array of
// ImportGatewayArtifactRequest) and an advisory "total" field. The control plane creates or
// updates each artifact (read-only, origin "gateway_api") in dependency order and is
// continue-on-error: a failure on one artifact is recorded against its dpid and does not
// abort the rest. The response maps each artifact's dpid to its result, with total/success/
// failed counts. Only a malformed request (bad multipart/zip) returns a non-200.
func (h *GatewayInternalAPIHandler) ImportGatewayArtifacts(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	if h.rejectIfReadOnly(w, r, orgID, gatewayID) { // TEMP-READ-ONLY-MODE: remove with gateway_internal_readonly.go
		return
	}

	reqs, err := utils.ParseGatewayArtifactsRequest(r)
	if err != nil {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		h.slogger.Warn("Invalid import-gateway-artifacts request", "clientIP", clientIP, "error", err)
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request", err.Error()))
		return
	}
	// 'total' is advisory: log a mismatch but proceed with what the zip actually contained.
	if totalStr := r.FormValue("total"); totalStr != "" {
		if total, convErr := strconv.Atoi(totalStr); convErr == nil && total != len(reqs) {
			h.slogger.Warn("import-gateway-artifacts total mismatch",
				"declaredTotal", total, "zipCount", len(reqs), "gatewayID", gatewayID)
		}
	}

	resp := h.artifactImportService.ImportArtifacts(r.Context(), orgID, gatewayID, reqs)
	h.slogger.Info("Imported gateway artifacts batch",
		"gatewayID", gatewayID, "total", resp.Total, "success", resp.Success, "failed", resp.Failed)
	httputil.WriteJSON(w, http.StatusOK, resp)
}

// GetLLMProvider handles GET /api/internal/v1/llm-providers/:providerId
func (h *GatewayInternalAPIHandler) GetLLMProvider(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	providerID := r.PathValue("providerId")
	if providerID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"Provider ID is required"))
		return
	}

	provider, err := h.gatewayInternalService.GetActiveLLMProviderDeploymentByGateway(providerID, orgID, gatewayID)
	if err != nil {
		if apperror.DeploymentNotActive.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this LLM provider on this gateway"))
			return
		}
		if apperror.LLMProviderNotFound.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"LLM provider not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "LLM provider", providerID, orgID, gatewayID, err)
		return
	}

	// Create ZIP file from LLM provider YAML file
	zipData, err := utils.CreateLLMProviderYamlZip(provider)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "providerID", providerID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create LLM provider package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"llm-provider-%s.zip\"", providerID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// GetLLMProxy handles GET /api/internal/v1/llm-proxies/:proxyId
func (h *GatewayInternalAPIHandler) GetLLMProxy(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	proxyID := r.PathValue("proxyId")
	if proxyID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"Proxy ID is required"))
		return
	}

	proxy, err := h.gatewayInternalService.GetActiveLLMProxyDeploymentByGateway(proxyID, orgID, gatewayID)
	if err != nil {
		if apperror.DeploymentNotActive.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this LLM proxy on this gateway"))
			return
		}
		if apperror.LLMProxyNotFound.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"LLM proxy not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "LLM proxy", proxyID, orgID, gatewayID, err)
		return
	}

	// Create ZIP file from LLM proxy YAML file
	zipData, err := utils.CreateLLMProxyYamlZip(proxy)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "proxyID", proxyID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create LLM proxy package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"llm-proxy-%s.zip\"", proxyID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// GetGatewayDeployments handles GET /api/internal/v1/deployments
// Returns the list of deployments that should be active on a gateway for startup sync
func (h *GatewayInternalAPIHandler) GetGatewayDeployments(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	// Parse optional "since" query parameter for incremental sync
	var since *time.Time
	sinceStr := r.URL.Query().Get("since")
	if sinceStr != "" {
		parsedTime, err := time.Parse(time.RFC3339, sinceStr)
		if err != nil {
			httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
				"Invalid 'since' parameter. Expected ISO 8601 format (e.g., 2026-03-04T10:00:00Z)"))
			return
		}
		since = &parsedTime
	}

	deployments, err := h.gatewayInternalService.GetDeploymentsByGateway(orgID, gatewayID, since)
	if err != nil {
		if apperror.GatewayNotFound.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"Gateway not found"))
			return
		}
		h.slogger.Error("Failed to get gateway deployments", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to get deployments"))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, deployments)
}

// BatchFetchDeployments handles POST /api/internal/v1/deployments/fetch-batch
// Fetches multiple deployment artifacts in a single request for gateway startup sync
func (h *GatewayInternalAPIHandler) BatchFetchDeployments(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	// Enforce Accept header - only application/x-tar+gzip is supported
	if accept := r.Header.Get("Accept"); accept != "application/x-tar+gzip" {
		httputil.WriteJSON(w, http.StatusNotAcceptable, dto.NewInternalErrorResponse(406, "Not Acceptable",
			"This endpoint only supports Accept: application/x-tar+gzip"))
		return
	}

	// Parse request body
	var req dto.DeploymentsBatchFetchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"Invalid request body: "+err.Error()))
		return
	}

	if len(req.DeploymentIDs) == 0 {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"At least one deployment ID is required"))
		return
	}

	// Fetch deployment content
	contentMap, err := h.gatewayInternalService.GetDeploymentContentBatch(orgID, gatewayID, req.DeploymentIDs)
	if err != nil {
		if apperror.GatewayNotFound.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"Gateway not found"))
			return
		}
		h.slogger.Error("Failed to get deployment content batch", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to get deployment content"))
		return
	}

	// Create TAR.GZ archive from deployment content
	tarGzData, err := utils.CreateBatchDeploymentTarGz(contentMap)
	if err != nil {
		h.slogger.Error("Failed to create batch TAR.GZ archive", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create deployment package"))
		return
	}

	// Set headers for TAR.GZ download
	w.Header().Set("Content-Type", "application/x-tar+gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"deployments-batch-%s.tar.gz\"", gatewayID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(tarGzData)))

	// Return TAR.GZ archive
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(tarGzData)
}

// GetSubscriptions handles GET /api/internal/v1/apis/:apiId/subscriptions
func (h *GatewayInternalAPIHandler) GetSubscriptions(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	apiID := r.PathValue("apiId")
	if apiID == "" {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		h.slogger.Error("API ID is required for subscriptions request",
			"clientIP", clientIP,
			"organizationId", orgID,
			"apiId", apiID)
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"API ID is required"))
		return
	}

	if err := h.gatewayInternalService.IsAPIDeployedOnGateway(apiID, gatewayID, orgID); err != nil {
		if apperror.RESTAPINotFound.Is(err) {
			h.slogger.Error("API not found when listing subscriptions",
				"apiId", apiID,
				"organizationId", orgID,
				"gatewayId", gatewayID,
				"error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"API not found"))
			return
		}
		if apperror.DeploymentNotActive.Is(err) {
			h.slogger.Error("Subscription list denied - API has no active deployment status on gateway",
				"apiId", apiID,
				"organizationId", orgID,
				"gatewayId", gatewayID)
			httputil.WriteJSON(w, http.StatusForbidden, dto.NewInternalErrorResponse(403, "Forbidden",
				"API is not associated with this gateway"))
			return
		}
		h.slogger.Error("Failed to verify API deployment for subscriptions",
			"apiId", apiID,
			"organizationId", orgID,
			"gatewayId", gatewayID,
			"error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to verify API deployment"))
		return
	}

	subs, err := h.gatewayInternalService.ListSubscriptionsForAPI(apiID, orgID)
	if err != nil {
		if apperror.RESTAPINotFound.Is(err) {
			h.slogger.Error("API not found when listing subscriptions",
				"apiId", apiID,
				"organizationId", orgID,
				"error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"API not found"))
			return
		}
		h.slogger.Error("Failed to list subscriptions for API",
			"apiId", apiID,
			"organizationId", orgID,
			"error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to get subscriptions"))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, subs)
}

// GetSubscriptionPlans handles GET /api/internal/v1/subscription-plans
func (h *GatewayInternalAPIHandler) GetSubscriptionPlans(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	plans, err := h.gatewayInternalService.ListSubscriptionPlansForOrg(orgID, gatewayID)
	if err != nil {
		h.slogger.Error("Failed to list subscription plans",
			"organizationId", orgID,
			"error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to get subscription plans"))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, plans)
}

// GetMCPProxy handles GET /api/internal/v1/mcp-proxies/:proxyId
func (h *GatewayInternalAPIHandler) GetMCPProxy(w http.ResponseWriter, r *http.Request) {

	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	proxyID := r.PathValue("proxyId")
	if proxyID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"Proxy ID is required"))
		return
	}

	proxy, err := h.gatewayInternalService.GetActiveMCPProxyDeploymentByGateway(proxyID, orgID, gatewayID)
	if err != nil {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		if apperror.DeploymentNotActive.Is(err) {
			h.slogger.Error("No active deployment found for MCP proxy", "clientIP", clientIP, "proxyID", proxyID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this MCP proxy on this gateway"))
			return
		}
		if apperror.MCPProxyNotFound.Is(err) {
			h.slogger.Error("MCP proxy not found", "clientIP", clientIP, "proxyID", proxyID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"MCP proxy not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "MCP proxy", proxyID, orgID, gatewayID, err)
		return
	}

	// Create ZIP file from MCP proxy YAML file
	zipData, err := utils.CreateMCPProxyYamlZip(proxy)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "proxyID", proxyID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create MCP proxy package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"mcp-proxy-%s.zip\"", proxyID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// GetAgent handles GET /api/internal/v1/agents/:agentId
//
// agentId is the Agent proxy's internal artifact UUID, as carried in gateway
// events — not its public handle. The response is the immutable snapshot of the
// current deployment on the calling gateway, packaged as a ZIP whose single
// entry is agent-{agentId}.yaml.
func (h *GatewayInternalAPIHandler) GetAgent(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	agentID := r.PathValue("agentId")
	if agentID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"Agent ID is required"))
		return
	}

	agent, err := h.gatewayInternalService.GetActiveAgentDeploymentByGateway(agentID, orgID, gatewayID)
	if err != nil {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		if apperror.DeploymentNotActive.Is(err) {
			h.slogger.Warn("No active deployment found for Agent proxy", "clientIP", clientIP, "agentID", agentID, "orgID", orgID, "gatewayID", gatewayID)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this Agent on this gateway"))
			return
		}
		if apperror.AgentProxyNotFound.Is(err) {
			h.slogger.Warn("Agent proxy not found", "clientIP", clientIP, "agentID", agentID, "orgID", orgID, "gatewayID", gatewayID)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"Agent not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "Agent", agentID, orgID, gatewayID, err)
		return
	}

	zipData, err := utils.CreateAgentYamlZip(agent)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "agentID", agentID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create Agent package"))
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"agent-%s.zip\"", agentID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// GetGraphQLAPI handles GET /api/internal/v1/graphql-apis/:apiId
func (h *GatewayInternalAPIHandler) GetGraphQLAPI(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	apiID := r.PathValue("apiId")
	if apiID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"API ID is required"))
		return
	}

	api, err := h.gatewayInternalService.GetActiveGraphQLAPIDeploymentByGateway(apiID, orgID, gatewayID)
	if err != nil {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		if apperror.DeploymentNotActive.Is(err) {
			h.slogger.Error("No active deployment found for GraphQL API", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this GraphQL API on this gateway"))
			return
		}
		if apperror.GraphQLAPINotFound.Is(err) {
			h.slogger.Error("GraphQL API not found", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"GraphQL API not found"))
			return
		}
		h.slogger.Error("Failed to get GraphQL API", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to get GraphQL API"))
		return
	}

	// Create ZIP file from GraphQL API YAML file
	zipData, err := utils.CreateGraphQLAPIYamlZip(api)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "apiID", apiID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create GraphQL API package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"graphql-api-%s.zip\"", apiID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// GetWebSubAPI handles GET /api/internal/v1/websub-apis/:apiId
func (h *GatewayInternalAPIHandler) GetWebSubAPI(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	apiID := r.PathValue("apiId")
	if apiID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"API ID is required"))
		return
	}

	api, err := h.gatewayInternalService.GetActiveWebSubAPIDeploymentByGateway(apiID, orgID, gatewayID)
	if err != nil {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		if apperror.DeploymentNotActive.Is(err) {
			h.slogger.Error("No active deployment found for WebSub API", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this WebSub API on this gateway"))
			return
		}
		if apperror.WebSubAPINotFound.Is(err) {
			h.slogger.Error("WebSub API not found", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"WebSub API not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "WebSub API", apiID, orgID, gatewayID, err)
		return
	}

	// Create ZIP file from WebSub API YAML file
	zipData, err := utils.CreateWebSubAPIYamlZip(api)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "apiID", apiID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create WebSub API package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"websub-api-%s.zip\"", apiID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// GetWebBrokerAPI handles GET /api/internal/v1/webbroker-apis/:apiId
func (h *GatewayInternalAPIHandler) GetWebBrokerAPI(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	apiID := r.PathValue("apiId")
	if apiID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"API ID is required"))
		return
	}

	api, err := h.gatewayInternalService.GetActiveWebBrokerAPIDeploymentByGateway(apiID, orgID, gatewayID)
	if err != nil {
		clientIP := r.RemoteAddr
		if i := strings.LastIndex(clientIP, ":"); i != -1 {
			clientIP = clientIP[:i]
		}
		if apperror.DeploymentNotActive.Is(err) {
			h.slogger.Error("No active deployment found for WebBroker API", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"No active deployment found for this WebBroker API on this gateway"))
			return
		}
		if apperror.WebBrokerAPINotFound.Is(err) {
			h.slogger.Error("WebBroker API not found", "clientIP", clientIP, "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found",
				"WebBroker API not found"))
			return
		}
		h.writeArtifactFetchFailure(w, r, "WebBroker API", apiID, orgID, gatewayID, err)
		return
	}

	// Create ZIP file from WebBroker API YAML file
	zipData, err := utils.CreateWebBrokerAPIYamlZip(api)
	if err != nil {
		h.slogger.Error("Failed to create ZIP file", "apiID", apiID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to create WebBroker API package"))
		return
	}

	// Set headers for ZIP file download
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"webbroker-api-%s.zip\"", apiID))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(zipData)))

	// Return ZIP file
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(zipData)
}

// ReceiveGatewayManifest handles POST /api/internal/v1/gateways/:gatewayId/manifest
// Called by the gateway controller to post back its installed custom policy manifest.
func (h *GatewayInternalAPIHandler) ReceiveGatewayManifest(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	if h.rejectIfReadOnly(w, r, orgID, gatewayID) { // TEMP-READ-ONLY-MODE: remove with gateway_internal_readonly.go
		return
	}

	var body struct {
		Version           string                       `json:"version"`
		FunctionalityType string                       `json:"functionalityType"`
		Policies          []service.GatewayPolicyInput `json:"policies"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request", err.Error()))
		return
	}

	if err := h.gatewayService.ReceiveGatewayManifest(orgID, gatewayID, body.Version, body.FunctionalityType, body.Policies); err != nil {
		// A catalog error already carries the status and a client-sterile message
		// (version/type mismatches attach the registered vs reported values as
		// structured details). Previously this echoed err.Error() into the body.
		var appErr *apperror.Error
		if errors.As(err, &appErr) {
			h.slogger.Warn("Gateway manifest rejected",
				"gatewayID", gatewayID, "code", appErr.Code, "detail", appErr.LogMessage)
			httputil.WriteJSON(w, appErr.HTTPStatus, internalErrorFromApp(appErr))
			return
		}
		h.slogger.Error("Failed to store gateway manifest", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500,
			"Internal Server Error", "Failed to store gateway manifest"))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// GetRestAPIAPIKeys handles GET /api/internal/v1/apis/api-keys
func (h *GatewayInternalAPIHandler) GetRestAPIAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.RestApi, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for REST APIs", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// GetLLMProviderAPIKeys handles GET /api/internal/v1/llm-providers/api-keys
func (h *GatewayInternalAPIHandler) GetLLMProviderAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.LLMProvider, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for LLM providers", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// GetLLMProxyAPIKeys handles GET /api/internal/v1/llm-proxies/api-keys
func (h *GatewayInternalAPIHandler) GetLLMProxyAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.LLMProxy, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for LLM proxies", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// GetWebSubAPIAPIKeys handles GET /api/internal/v1/websub-apis/api-keys
func (h *GatewayInternalAPIHandler) GetWebSubAPIAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.WebSubApi, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for WebSub APIs", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// GetWebBrokerAPIAPIKeys handles GET /api/internal/v1/webbroker-apis/api-keys
func (h *GatewayInternalAPIHandler) GetWebBrokerAPIAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.WebBrokerApi, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for WebBroker APIs", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// GetAgentAPIKeys handles GET /api/internal/v1/agents/api-keys
func (h *GatewayInternalAPIHandler) GetAgentAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.AgentProxy, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for Agent proxies", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// GetGraphQLAPIAPIKeys handles GET /api/internal/v1/graphql-apis/api-keys
func (h *GatewayInternalAPIHandler) GetGraphQLAPIAPIKeys(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}
	issuer := r.URL.Query().Get("issuer")
	keys, err := h.gatewayInternalService.GetAPIKeysByKind(gatewayID, orgID, constants.GraphQLApi, issuer)
	if err != nil {
		h.slogger.Error("Failed to get API keys for GraphQL APIs", "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get API keys"))
		return
	}
	httputil.WriteJSON(w, http.StatusOK, keys)
}

// CheckArtifactsExist handles POST /api/internal/v1/artifacts/exists
// Returns the subset of provided artifact UUIDs that still exist on the platform.
// Used by the gateway during sync to avoid deleting artifacts that still exist
// but have no active deployment (e.g., after deployment deletion).
func (h *GatewayInternalAPIHandler) CheckArtifactsExist(w http.ResponseWriter, r *http.Request) {
	orgID, _, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	var req dto.ArtifactsExistRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
			"Invalid request body: artifactIds is required and must be a non-empty array"))
		return
	}

	existingIDs, err := h.gatewayInternalService.CheckArtifactsExist(orgID, req.ArtifactIDs)
	if err != nil {
		h.slogger.Error("Failed to check artifact existence", "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to check artifact existence"))
		return
	}

	// Build a set of existing IDs for O(1) lookup
	existingSet := make(map[string]struct{}, len(existingIDs))
	for _, id := range existingIDs {
		existingSet[id] = struct{}{}
	}

	// Build response with true/false for every requested ID
	artifacts := make([]dto.ArtifactExistenceInfo, len(req.ArtifactIDs))
	for i, id := range req.ArtifactIDs {
		_, exists := existingSet[id]
		artifacts[i] = dto.ArtifactExistenceInfo{
			ArtifactID: id,
			Exists:     exists,
		}
	}

	httputil.WriteJSON(w, http.StatusOK, dto.ArtifactsExistResponse{
		Artifacts: artifacts,
	})
}

// GetWebSubAPIHmacSecrets handles GET /api/internal/v1/websub-apis/:apiId/secrets
// Returns decrypted plaintext HMAC secrets for the gateway-controller to load into its webhook secret store.
//
// The API is resolved under the calling gateway's organization, as every other
// artifact read on this handler does (see GetWebSubAPI). An apiId that does not
// resolve under that organization answers 404 — the same answer an unknown
// apiId gets, so the response does not distinguish the two. So does an API
// that has no current deployment on the calling gateway.
func (h *GatewayInternalAPIHandler) GetWebSubAPIHmacSecrets(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	apiID := r.PathValue("apiId")
	if apiID == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request", "API ID is required"))
		return
	}

	if h.hmacSecretService == nil {
		h.slogger.Warn("HMAC secret service not configured", "apiID", apiID)
		httputil.WriteJSON(w, http.StatusServiceUnavailable, dto.NewInternalErrorResponse(503, "Service Unavailable", "HMAC secret management is not configured on this server"))
		return
	}

	// Only a gateway the API is deployed to may read its secrets. The gateway
	// fetches them while applying the deployment, after the deployment row is
	// written, so a legitimate caller always has one.
	deployed, err := h.gatewayInternalService.HasCurrentDeploymentOnGateway(apiID, gatewayID, orgID)
	if err != nil {
		h.slogger.Error("Failed to check WebSub API deployment for HMAC secret fetch", "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get HMAC secrets"))
		return
	}
	if !deployed {
		h.slogger.Warn("HMAC secret fetch for a WebSub API not deployed on this gateway",
			"apiID", apiID, "orgID", orgID, "gatewayID", gatewayID)
		httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found", "WebSub API not found"))
		return
	}

	secrets, err := h.hmacSecretService.ListByArtifactUUID(apiID, orgID)
	if err != nil {
		if apperror.WebSubAPINotFound.Is(err) {
			h.slogger.Warn("HMAC secret fetch for a WebSub API that does not resolve for this gateway",
				"apiID", apiID, "orgID", orgID, "gatewayID", gatewayID)
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found", "WebSub API not found"))
			return
		}
		h.slogger.Error("Failed to list HMAC secrets for WebSub API", "apiID", apiID, "orgID", orgID, "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to get HMAC secrets"))
		return
	}

	items := make([]dto.GatewayHmacSecretInfo, 0, len(secrets))
	for _, s := range secrets {
		plaintext, err := h.hmacSecretService.DecryptSecret(s)
		if err != nil {
			h.slogger.Error("Failed to decrypt HMAC secret", "apiID", apiID, "orgID", orgID, "secretName", s.Handle, "error", err)
			httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to decrypt HMAC secret"))
			return
		}
		items = append(items, dto.GatewayHmacSecretInfo{Name: s.Handle, Secret: plaintext})
	}

	httputil.WriteJSON(w, http.StatusOK, dto.GatewayHmacSecretsResponse{ArtifactID: apiID, Secrets: items})
}

// GetGatewaySecrets handles GET /api/internal/v1/secrets
// Returns secret metadata for secrets referenced by this gateway's deployed artifacts.
// Supports ?updatedAfter=<RFC3339> for incremental sync.
// Supports ?includeValues=true for startup bulk fetch — decrypts all secrets server-side
// and returns plaintext values in a single response, avoiding N per-secret round trips.
func (h *GatewayInternalAPIHandler) GetGatewaySecrets(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	var updatedAfter *time.Time
	if s := r.URL.Query().Get("updatedAfter"); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request",
				"Invalid 'updatedAfter' parameter. Expected RFC3339 format."))
			return
		}
		// Normalize to UTC so the comparison against UTC-stored updated_at
		// values is a correct chronological comparison regardless of the
		// offset the client sent (some drivers compare timestamp bind
		// parameters as text, where mixed offsets sort incorrectly).
		utc := t.UTC()
		updatedAfter = &utc
	}

	includeValues := r.URL.Query().Get("includeValues") == "true"

	secrets, err := h.gatewayInternalService.GetSecretsByGateway(orgID, gatewayID, updatedAfter)
	if err != nil {
		h.slogger.Error("Failed to list gateway secrets", "orgID", orgID, "gatewayID", gatewayID, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to retrieve secrets"))
		return
	}

	items := make([]dto.SecretSyncItem, 0, len(secrets))
	for _, s := range secrets {
		item := dto.SecretSyncItem{
			ID:          s.UUID,
			Handle:      s.Handle,
			DisplayName: s.DisplayName,
			Type:        s.Type,
			Provider:    s.Provider,
			Status:      s.Status,
			Hash:        s.Hash,
			CreatedAt:   s.CreatedAt,
			UpdatedAt:   s.UpdatedAt,
		}
		if includeValues && s.Status == model.SecretStatusActive {
			plaintext, err := h.secretService.DecryptCiphertext(s.Ciphertext)
			if err != nil {
				h.slogger.Error("Failed to decrypt secret for bulk fetch", "orgID", orgID, "handle", s.Handle, "error", err)
				httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
					"Failed to decrypt secret"))
				return
			}
			item.Value = &plaintext
		}
		items = append(items, item)
	}
	httputil.WriteJSON(w, http.StatusOK, dto.SecretSyncListResponse{List: items, Count: len(items)})
}

// GetGatewaySecretValue handles GET /api/internal/v1/secrets/{handle}/value
// Returns the decrypted plaintext value of a secret. Called by the GW controller
// only when the secret's hash has changed, minimising decryption calls.
// Authenticated via gateway api-key — no JWT required.
func (h *GatewayInternalAPIHandler) GetGatewaySecretValue(w http.ResponseWriter, r *http.Request) {
	orgID, gatewayID, ok := h.authenticateRequest(w, r)
	if !ok {
		return
	}

	handle := r.PathValue("handle")
	if handle == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, dto.NewInternalErrorResponse(400, "Bad Request", "Secret handle is required"))
		return
	}

	// Only serve secrets that are referenced by artifacts deployed on this gateway.
	deployed, err := h.gatewayInternalService.IsSecretDeployedOnGateway(orgID, gatewayID, handle)
	if err != nil {
		h.slogger.Error("Failed to check secret deployment scope", "orgID", orgID, "gatewayID", gatewayID, "handle", handle, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error", "Failed to verify secret access"))
		return
	}
	if !deployed {
		httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found", "Secret not found"))
		return
	}

	plaintext, err := h.secretService.Decrypt(orgID, handle)
	if err != nil {
		if apperror.SecretNotFound.Is(err) {
			httputil.WriteJSON(w, http.StatusNotFound, dto.NewInternalErrorResponse(404, "Not Found", "Secret not found"))
			return
		}
		h.slogger.Error("Failed to decrypt secret for gateway", "orgID", orgID, "handle", handle, "error", err)
		httputil.WriteJSON(w, http.StatusInternalServerError, dto.NewInternalErrorResponse(500, "Internal Server Error",
			"Failed to decrypt secret"))
		return
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{"value": plaintext})
}

func (h *GatewayInternalAPIHandler) RegisterRoutes(mux router.Router) {
	mux.HandleFunc("GET /api/internal/v1/apis/api-keys", h.GetRestAPIAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/apis/{apiId}", h.GetAPI)
	mux.HandleFunc("GET /api/internal/v1/apis/{apiId}/subscriptions", h.GetSubscriptions)
	mux.HandleFunc("GET /api/internal/v1/subscription-plans", h.GetSubscriptionPlans)
	mux.HandleFunc("GET /api/internal/v1/secrets", h.GetGatewaySecrets)
	mux.HandleFunc("GET /api/internal/v1/secrets/{handle}/value", h.GetGatewaySecretValue)
	mux.HandleFunc("GET /api/internal/v1/llm-providers/api-keys", h.GetLLMProviderAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/llm-providers/{providerId}", h.GetLLMProvider)
	mux.HandleFunc("GET /api/internal/v1/llm-proxies/api-keys", h.GetLLMProxyAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/llm-proxies/{proxyId}", h.GetLLMProxy)
	mux.HandleFunc("GET /api/internal/v1/deployments", h.GetGatewayDeployments)
	mux.HandleFunc("POST /api/internal/v1/deployments/fetch-batch", h.BatchFetchDeployments)
	mux.HandleFunc("GET /api/internal/v1/mcp-proxies/{proxyId}", h.GetMCPProxy)
	mux.HandleFunc("GET /api/internal/v1/agents/api-keys", h.GetAgentAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/agents/{agentId}", h.GetAgent)
	mux.HandleFunc("GET /api/internal/v1/graphql-apis/api-keys", h.GetGraphQLAPIAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/graphql-apis/{apiId}", h.GetGraphQLAPI)
	mux.HandleFunc("GET /api/internal/v1/websub-apis/api-keys", h.GetWebSubAPIAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/websub-apis/{apiId}", h.GetWebSubAPI)
	mux.HandleFunc("GET /api/internal/v1/websub-apis/{apiId}/secrets", h.GetWebSubAPIHmacSecrets)
	mux.HandleFunc("GET /api/internal/v1/webbroker-apis/api-keys", h.GetWebBrokerAPIAPIKeys)
	mux.HandleFunc("GET /api/internal/v1/webbroker-apis/{apiId}", h.GetWebBrokerAPI)
	mux.HandleFunc("POST /api/internal/v1/gateways/{gatewayId}/manifest", h.ReceiveGatewayManifest)
	mux.HandleFunc("POST /api/internal/v1/artifacts/exists", h.CheckArtifactsExist)
	mux.HandleFunc("POST /api/internal/v1/artifacts/import-gateway-artifacts", h.ImportGatewayArtifacts)
}
