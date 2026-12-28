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

package handlers

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/middleware"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
	"github.com/wso2/api-platform/httpkit/httputil"
)

// SoapAPI CRUD handlers, implemented directly on *APIServer the same way as the
// GraphQLAPI handlers (graphql_api_handler.go): a SoapApi has no operations or
// upstreamDefinitions to warrant a bespoke service layer, so Create/Update reuse the
// generic s.deploymentService (SoapApi is wired into it via
// utils.RegisterKindDeployParser/RegisterKindConfigValidator — see
// pkg/utils/soap_deployment.go — not a hardcoded case in api_deployment.go).

// CreateSoapAPI implements ServerInterface.CreateSoapAPI
// (POST /soap-apis)
func (s *APIServer) CreateSoapAPI(w http.ResponseWriter, r *http.Request) {
	log := middleware.GetLogger(r, s.logger)

	body, ok := s.readSoapAPIBody(w, r, log)
	if !ok {
		return
	}

	correlationID := middleware.GetCorrelationID(r)

	// spec.deploymentState is read by DeployAPIConfiguration (soapSpecDesiredState), as it
	// is for every other path that deploys a SoapApi.
	result, err := s.deploymentService.DeployAPIConfiguration(utils.APIDeploymentParams{
		Data:        body,
		ContentType: r.Header.Get("Content-Type"),
		Kind:        string(api.SoapAPIKindSoapApi),
		APIID:       "", // empty to generate a new UUID
		Origin:      models.OriginGatewayAPI,
		// A create never overwrites: an artifact-id annotation naming a stored artifact
		// is refused rather than upserted over it.
		CreateOnly:    true,
		CorrelationID: correlationID,
		Logger:        log,
		Actor:         actorFromRequest(r),
	})
	if err != nil {
		log.Error("Failed to deploy SOAP API configuration", slog.Any("error", err))
		if mapRenderError(w, "create", err) {
			return
		}
		if mapValidationError(w, err) {
			return
		}
		if storage.IsConflictError(err) {
			httputil.WriteJSON(w, http.StatusConflict, api.ErrorResponse{
				Status:  "error",
				Message: err.Error(),
			})
			return
		}
		if isSoapAPICreateBadRequest(err) {
			httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
				Status:  "error",
				Message: err.Error(),
			})
			return
		}
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to create configuration",
		})
		return
	}

	s.pushDeployableSoapArtifact(result, correlationID, log)

	httputil.WriteJSON(w, http.StatusCreated, buildResourceResponseFromStored(result.StoredConfig.SourceConfiguration, result.StoredConfig))
}

// ListSoapAPIs implements ServerInterface.ListSoapAPIs
// (GET /soap-apis)
func (s *APIServer) ListSoapAPIs(w http.ResponseWriter, r *http.Request, params api.ListSoapAPIsParams) {
	if (params.DisplayName != nil && *params.DisplayName != "") || (params.Version != nil && *params.Version != "") || (params.Context != nil && *params.Context != "") || (params.Status != nil && *params.Status != "") {
		s.SearchDeployments(w, r, string(api.SoapAPIKindSoapApi))
		return
	}
	configs, err := s.db.GetAllConfigsByKind(string(api.SoapAPIKindSoapApi))
	if err != nil {
		s.logger.Error("Failed to get SOAP APIs", slog.Any("error", err))
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to retrieve SOAP API configurations",
		})
		return
	}

	items := make([]any, 0, len(configs))
	for _, cfg := range configs {
		items = append(items, buildResourceResponseFromStored(cfg.SourceConfiguration, cfg))
	}

	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"status":   "success",
		"count":    len(items),
		"soapApis": items,
	})
}

// GetSoapAPIById implements ServerInterface.GetSoapAPIById
// (GET /soap-apis/{id})
func (s *APIServer) GetSoapAPIById(w http.ResponseWriter, r *http.Request, id string) {
	log := middleware.GetLogger(r, s.logger)

	cfg, err := s.db.GetConfigByKindAndHandle(string(api.SoapAPIKindSoapApi), id)
	if err != nil {
		if storage.IsNotFoundError(err) {
			log.Warn("SOAP API configuration not found", slog.String("handle", id))
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{
				Status:  "error",
				Message: fmt.Sprintf("SoapApi with handle '%s' not found", id),
			})
			return
		}
		log.Error("Failed to get SOAP API configuration", slog.Any("error", err), slog.String("handle", id))
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to retrieve configuration",
		})
		return
	}

	httputil.WriteJSON(w, http.StatusOK, buildResourceResponseFromStored(cfg.SourceConfiguration, cfg))
}

// UpdateSoapAPI implements ServerInterface.UpdateSoapAPI
// (PUT /soap-apis/{id})
func (s *APIServer) UpdateSoapAPI(w http.ResponseWriter, r *http.Request, id string) {
	log := middleware.GetLogger(r, s.logger)

	body, ok := s.readSoapAPIBody(w, r, log)
	if !ok {
		return
	}

	existing, err := s.db.GetConfigByKindAndHandle(string(api.SoapAPIKindSoapApi), id)
	if err != nil {
		if storage.IsNotFoundError(err) {
			log.Warn("SOAP API configuration not found", slog.String("handle", id))
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{
				Status:  "error",
				Message: fmt.Sprintf("SoapApi with handle '%s' not found", id),
			})
			return
		}
		log.Error("Failed to get SOAP API configuration", slog.Any("error", err), slog.String("handle", id))
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to retrieve configuration",
		})
		return
	}

	// Validate handle match BEFORE persisting anything — mirrors
	// RestAPIService.Update's ordering. Checking this only after
	// DeployAPIConfiguration (which upserts immediately) would let a mismatched
	// body silently rename the stored config to the body's handle before the
	// mismatch is ever reported, orphaning the original path handle even though
	// the client receives a 400.
	var soapConfig api.SoapAPI
	if err := s.parser.Parse(body, r.Header.Get("Content-Type"), &soapConfig); err != nil {
		log.Error("Failed to parse SOAP API configuration", slog.Any("error", err))
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: fmt.Sprintf("failed to parse configuration: %v", err),
		})
		return
	}
	if soapConfig.Metadata.Name != "" && soapConfig.Metadata.Name != id {
		log.Warn("SOAP API update handle mismatch", slog.String("pathHandle", id), slog.String("bodyHandle", soapConfig.Metadata.Name))
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: fmt.Sprintf("metadata.name '%s' does not match path id '%s'", soapConfig.Metadata.Name, id),
		})
		return
	}

	correlationID := middleware.GetCorrelationID(r)

	// Ensure the deployment uses the existing UUID so DeployAPIConfiguration performs
	// an update (upsert) rather than creating a second artifact.
	result, err := s.deploymentService.DeployAPIConfiguration(utils.APIDeploymentParams{
		Data:          body,
		ContentType:   r.Header.Get("Content-Type"),
		Kind:          string(api.SoapAPIKindSoapApi),
		APIID:         existing.UUID,
		Origin:        existing.Origin,
		CorrelationID: correlationID,
		Logger:        log,
		Actor:         actorFromRequest(r),
	})
	if err != nil {
		log.Error("Failed to update SOAP API configuration", slog.Any("error", err))
		if mapRenderError(w, "update", err) {
			return
		}
		if mapValidationError(w, err) {
			return
		}
		if storage.IsConflictError(err) {
			httputil.WriteJSON(w, http.StatusConflict, api.ErrorResponse{
				Status:  "error",
				Message: err.Error(),
			})
			return
		}
		if isSoapAPICreateBadRequest(err) {
			httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
				Status:  "error",
				Message: err.Error(),
			})
			return
		}
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to update configuration",
		})
		return
	}

	// A stale result means a concurrent update committed a newer deployment first and this
	// one was not written. Reporting it as applied would return a configuration that the
	// next read contradicts.
	if result.IsStale {
		log.Warn("SOAP API update lost to a concurrent update", slog.String("handle", id))
		httputil.WriteJSON(w, http.StatusConflict, api.ErrorResponse{
			Status:  "error",
			Message: fmt.Sprintf("SoapApi '%s' was changed by a concurrent update; retry the request", id),
		})
		return
	}

	s.pushDeployableSoapArtifact(result, correlationID, log)

	httputil.WriteJSON(w, http.StatusOK, buildResourceResponseFromStored(result.StoredConfig.SourceConfiguration, result.StoredConfig))
}

// DeleteSoapAPI implements ServerInterface.DeleteSoapAPI
// (DELETE /soap-apis/{id})
func (s *APIServer) DeleteSoapAPI(w http.ResponseWriter, r *http.Request, id string) {
	log := middleware.GetLogger(r, s.logger)

	cfg, err := s.db.GetConfigByKindAndHandle(string(api.SoapAPIKindSoapApi), id)
	if err != nil {
		if storage.IsNotFoundError(err) {
			log.Warn("SOAP API configuration not found", slog.String("handle", id))
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{
				Status:  "error",
				Message: fmt.Sprintf("SoapApi with handle '%s' not found", id),
			})
			return
		}
		log.Error("Failed to get SOAP API configuration", slog.Any("error", err), slog.String("handle", id))
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to retrieve configuration",
		})
		return
	}

	if err := s.db.DeleteConfig(cfg.UUID); err != nil {
		if !storage.IsNotFoundError(err) {
			s.auditService.Record("DELETE", cfg.UUID, cfg.Handle, "soap_api", audit.OutcomeFailed, actorFromRequest(r), middleware.GetCorrelationID(r))
		}
		log.Error("Failed to delete SOAP API config from database", slog.Any("error", err))
		httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to delete configuration",
		})
		return
	}

	correlationID := middleware.GetCorrelationID(r)
	s.publishSoapAPIEvent("DELETE", cfg.UUID, correlationID, log)
	s.auditService.Record("DELETE", cfg.UUID, cfg.Handle, "soap_api", audit.OutcomeSucceeded, actorFromRequest(r), correlationID)

	// Notify the control plane (DP->CP) that this artifact was deleted via the shared
	// handler path; it keeps the artifact and marks it undeployed.
	s.pushArtifactUndeploy(cfg, log)

	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"status":  "success",
		"message": "SoapApi deleted successfully",
		"id":      id,
	})
}

// pushDeployableSoapArtifact pushes a newly created/updated SOAP API to the
// control plane, mirroring RestAPIHandler's create/update push behavior. It is a
// no-op (like the other kinds) when push is disabled, disconnected, or the result
// was a stale/no-op deployment.
func (s *APIServer) pushDeployableSoapArtifact(result *utils.APIDeploymentResult, correlationID string, log *slog.Logger) {
	if result.IsStale {
		return
	}
	if s.controlPlaneClient == nil || !s.controlPlaneClient.IsConnected() || s.controlPlaneClient.IsOnPrem() ||
		!s.systemConfig.Controller.ControlPlane.DeploymentSyncEnabled {
		return
	}
	cfgID := result.StoredConfig.UUID
	deployedAt := result.StoredConfig.DeployedAt
	s.controlPlaneClient.SubmitArtifactPush(func() {
		s.waitForDeploymentAndPush(cfgID, correlationID, deployedAt, log)
	})
}

// publishSoapAPIEvent publishes a delete event to the event hub so all replicas
// (including self) converge through the event listener sync, mirroring
// RestAPIService.publishEvent/MCPDeploymentService.publishMCPProxyEvent.
func (s *APIServer) publishSoapAPIEvent(action, entityID, correlationID string, logger *slog.Logger) {
	event := eventhub.Event{
		GatewayID:           s.gatewayID,
		OriginatedTimestamp: time.Now(),
		EventType:           eventhub.EventTypeAPI,
		Action:              action,
		EntityID:            entityID,
		EventID:             correlationID,
		EventData:           eventhub.EmptyEventData,
	}
	if err := s.eventHub.PublishEvent(s.gatewayID, event); err != nil {
		logger.Warn("Failed to publish event to event hub",
			slog.String("gateway_id", s.gatewayID),
			slog.String("event_type", string(eventhub.EventTypeAPI)),
			slog.String("action", action),
			slog.String("entity_id", entityID),
			slog.Any("error", err))
	}
}

// CreateSoapAPIKey implements ServerInterface.CreateSoapAPIKey
// (POST /soap-apis/{id}/api-keys)
func (s *APIServer) CreateSoapAPIKey(w http.ResponseWriter, r *http.Request, id string) {
	log := middleware.GetLogger(r, s.logger)
	handle := id
	correlationID := middleware.GetCorrelationID(r)

	user, ok := s.extractAuthenticatedUser(w, r, "CreateSoapAPIKey", correlationID)
	if !ok {
		return
	}

	var request api.APIKeyCreationRequest
	if !s.bindSoapAPIKeyBody(w, r, &request) {
		return
	}

	params := utils.APIKeyCreationParams{
		Kind:          models.KindSoapApi,
		Handle:        handle,
		Request:       request,
		User:          user,
		CorrelationID: correlationID,
		Logger:        log,
	}

	result, err := s.apiKeyService.CreateAPIKey(params)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else if storage.IsConflictError(err) || strings.Contains(err.Error(), "already exists") {
			httputil.WriteJSON(w, http.StatusConflict, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else if errors.Is(err, utils.ErrAPIKeyExpirationInPast) || errors.Is(err, utils.ErrUnsupportedAPIKeyExpirationUnit) || errors.Is(err, utils.ErrInvalidAPIKeyValue) {
			httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else {
			log.Error("Failed to create SOAP API key", slog.String("handle", handle), slog.Any("error", err))
			httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{Status: "error", Message: "Failed to create API key"})
		}
		return
	}

	httputil.WriteJSON(w, http.StatusCreated, result.Response)
}

// RevokeSoapAPIKey implements ServerInterface.RevokeSoapAPIKey
// (DELETE /soap-apis/{id}/api-keys/{apiKeyName})
func (s *APIServer) RevokeSoapAPIKey(w http.ResponseWriter, r *http.Request, id string, apiKeyName string) {
	log := middleware.GetLogger(r, s.logger)
	handle := id
	correlationID := middleware.GetCorrelationID(r)

	user, ok := s.extractAuthenticatedUser(w, r, "RevokeSoapAPIKey", correlationID)
	if !ok {
		return
	}

	params := utils.APIKeyRevocationParams{
		Kind:          models.KindSoapApi,
		Handle:        handle,
		APIKeyName:    apiKeyName,
		User:          user,
		CorrelationID: correlationID,
		Logger:        log,
	}

	result, err := s.apiKeyService.RevokeAPIKey(params)
	if err != nil {
		if errors.Is(err, utils.ErrAPIKeyNotAuthorized) {
			httputil.WriteJSON(w, http.StatusForbidden, api.ErrorResponse{Status: "error", Message: "Not authorized to manage this API key"})
		} else if strings.Contains(err.Error(), "not found") {
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else {
			log.Error("Failed to revoke SOAP API key", slog.String("handle", handle), slog.String("key", apiKeyName), slog.Any("error", err))
			httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{Status: "error", Message: "Failed to revoke API key"})
		}
		return
	}

	httputil.WriteJSON(w, http.StatusOK, result.Response)
}

// UpdateSoapAPIKey implements ServerInterface.UpdateSoapAPIKey
// (PUT /soap-apis/{id}/api-keys/{apiKeyName})
func (s *APIServer) UpdateSoapAPIKey(w http.ResponseWriter, r *http.Request, id string, apiKeyName string) {
	log := middleware.GetLogger(r, s.logger)
	handle := id
	correlationID := middleware.GetCorrelationID(r)

	user, ok := s.extractAuthenticatedUser(w, r, "UpdateSoapAPIKey", correlationID)
	if !ok {
		return
	}

	var request api.APIKeyCreationRequest
	if !s.bindSoapAPIKeyBody(w, r, &request) {
		return
	}

	if request.ApiKey == nil || strings.TrimSpace(*request.ApiKey) == "" {
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{Status: "error", Message: "apiKey is required"})
		return
	}

	params := utils.APIKeyUpdateParams{
		Kind:          models.KindSoapApi,
		Handle:        handle,
		APIKeyName:    apiKeyName,
		Request:       request,
		User:          user,
		CorrelationID: correlationID,
		Logger:        log,
	}

	result, err := s.apiKeyService.UpdateAPIKey(params)
	if err != nil {
		if errors.Is(err, utils.ErrAPIKeyNotAuthorized) {
			httputil.WriteJSON(w, http.StatusForbidden, api.ErrorResponse{Status: "error", Message: "Not authorized to manage this API key"})
		} else if errors.Is(err, utils.ErrAPIKeyNameMismatch) || storage.IsOperationNotAllowedError(err) {
			httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else if strings.Contains(err.Error(), "not found") {
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else if storage.IsConflictError(err) || strings.Contains(err.Error(), "already exists") {
			httputil.WriteJSON(w, http.StatusConflict, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else if errors.Is(err, utils.ErrAPIKeyExpirationInPast) || errors.Is(err, utils.ErrUnsupportedAPIKeyExpirationUnit) || errors.Is(err, utils.ErrInvalidAPIKeyValue) {
			httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else {
			log.Error("Failed to update SOAP API key", slog.String("handle", handle), slog.String("key", apiKeyName), slog.Any("error", err))
			httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{Status: "error", Message: "Failed to update API key"})
		}
		return
	}

	httputil.WriteJSON(w, http.StatusOK, result.Response)
}

// RegenerateSoapAPIKey implements ServerInterface.RegenerateSoapAPIKey
// (POST /soap-apis/{id}/api-keys/{apiKeyName}/regenerate)
func (s *APIServer) RegenerateSoapAPIKey(w http.ResponseWriter, r *http.Request, id string, apiKeyName string) {
	log := middleware.GetLogger(r, s.logger)
	handle := id
	correlationID := middleware.GetCorrelationID(r)

	user, ok := s.extractAuthenticatedUser(w, r, "RegenerateSoapAPIKey", correlationID)
	if !ok {
		return
	}

	var request api.APIKeyRegenerationRequest
	if !s.bindSoapAPIKeyBody(w, r, &request) {
		return
	}

	params := utils.APIKeyRegenerationParams{
		Kind:          models.KindSoapApi,
		Handle:        handle,
		APIKeyName:    apiKeyName,
		Request:       request,
		User:          user,
		CorrelationID: correlationID,
		Logger:        log,
	}

	result, err := s.apiKeyService.RegenerateAPIKey(params)
	if err != nil {
		if errors.Is(err, utils.ErrAPIKeyNotAuthorized) {
			httputil.WriteJSON(w, http.StatusForbidden, api.ErrorResponse{Status: "error", Message: "Not authorized to manage this API key"})
		} else if strings.Contains(err.Error(), "not found") {
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else if errors.Is(err, utils.ErrAPIKeyExpirationInPast) || errors.Is(err, utils.ErrUnsupportedAPIKeyExpirationUnit) || errors.Is(err, utils.ErrInvalidAPIKeyValue) {
			httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else {
			log.Error("Failed to regenerate SOAP API key", slog.String("handle", handle), slog.String("key", apiKeyName), slog.Any("error", err))
			httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{Status: "error", Message: "Failed to regenerate API key"})
		}
		return
	}

	httputil.WriteJSON(w, http.StatusOK, result.Response)
}

// ListSoapAPIKeys implements ServerInterface.ListSoapAPIKeys
// (GET /soap-apis/{id}/api-keys)
func (s *APIServer) ListSoapAPIKeys(w http.ResponseWriter, r *http.Request, id string) {
	log := middleware.GetLogger(r, s.logger)
	handle := id
	correlationID := middleware.GetCorrelationID(r)

	user, ok := s.extractAuthenticatedUser(w, r, "ListSoapAPIKeys", correlationID)
	if !ok {
		return
	}

	params := utils.ListAPIKeyParams{
		Kind:          models.KindSoapApi,
		Handle:        handle,
		User:          user,
		CorrelationID: correlationID,
		Logger:        log,
	}

	result, err := s.apiKeyService.ListAPIKeys(params)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			httputil.WriteJSON(w, http.StatusNotFound, api.ErrorResponse{Status: "error", Message: err.Error()})
		} else {
			log.Error("Failed to list SOAP API keys", slog.String("handle", handle), slog.Any("error", err))
			httputil.WriteJSON(w, http.StatusInternalServerError, api.ErrorResponse{Status: "error", Message: "Failed to list API keys"})
		}
		return
	}

	httputil.WriteJSON(w, http.StatusOK, result.Response)
}

// maxSoapAPIRequestBodyBytes caps SOAP API create and update request bodies, as
// maxSubscriptionRequestBodyBytes does for subscriptions. A SoapApi definition is a short YAML or
// JSON document — the WSDL stays on the backend — so 1 MiB is far above any real one.
const maxSoapAPIRequestBodyBytes = 1 << 20

// readSoapAPIBody reads a SOAP API create or update body, at most maxSoapAPIRequestBodyBytes of
// it. A larger body is refused with 413 before it is held in memory; the message never states
// the limit.
func (s *APIServer) readSoapAPIBody(w http.ResponseWriter, r *http.Request, log *slog.Logger) ([]byte, bool) {
	limit := int64(maxSoapAPIRequestBodyBytes)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			httputil.WriteJSON(w, http.StatusRequestEntityTooLarge, api.ErrorResponse{
				Status:  "error",
				Message: "the request body is too large",
			})
			return nil, false
		}
		log.Error("Failed to read request body", slog.Any("error", err))
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{
			Status:  "error",
			Message: "Failed to read request body",
		})
		return nil, false
	}
	return body, true
}

// maxSoapAPIKeyRequestBodyBytes caps SOAP API-key create, update and regenerate request bodies.
// Each is a handful of short fields, so 64 KiB is far above any real one.
const maxSoapAPIKeyRequestBodyBytes = 64 << 10

// bindSoapAPIKeyBody binds a SOAP API-key request body of at most maxSoapAPIKeyRequestBodyBytes
// into dst. A larger body is refused with 413 before it is held in memory, and a malformed one
// with 400; the messages never state the limit. It reports whether the handler should go on.
func (s *APIServer) bindSoapAPIKeyBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxSoapAPIKeyRequestBodyBytes)
	if err := s.bindRequestBody(r, dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			httputil.WriteJSON(w, http.StatusRequestEntityTooLarge, api.ErrorResponse{
				Status:  "error",
				Message: "the request body is too large",
			})
			return false
		}
		httputil.WriteJSON(w, http.StatusBadRequest, api.ErrorResponse{Status: "error", Message: fmt.Sprintf("Invalid request body: %v", err)})
		return false
	}
	return true
}

// isSoapAPICreateBadRequest reports whether err is a client-input failure from the
// shared DeployAPIConfiguration path that CreateSoapAPI's other error mappers don't
// recognize. SoapApi goes through the same registered-kind path as GraphQLApi, so the
// failure classes (and their messages) are the same, plus an artifact-id annotation
// that is not a UUID.
func isSoapAPICreateBadRequest(err error) bool {
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "invalid "+strings.ToLower(commonconstants.AnnotationArtifactID)+" annotation") {
		return true
	}
	return isGraphQLAPICreateBadRequest(err)
}
