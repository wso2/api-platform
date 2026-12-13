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

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/dto"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
	"github.com/wso2/api-platform/platform-api/internal/utils"
	"gopkg.in/yaml.v3"
)

// APIService handles business logic for API operations
type APIService struct {
	apiRepo              repository.APIRepository
	projectRepo          repository.ProjectRepository
	orgRepo              repository.OrganizationRepository
	gatewayRepo          repository.GatewayRepository
	deploymentRepo       repository.DeploymentRepository
	subscriptionPlanRepo repository.SubscriptionPlanRepository
	customPolicyRepo     repository.CustomPolicyRepository
	gatewayEventsService *GatewayEventsService
	secretService        *SecretService
	apiUtil              *utils.APIUtil
	slogger              *slog.Logger
	auditRepo            repository.AuditRepository
	identity             *IdentityService
	// draftPlans keeps the API's publication drafts in step with its plans; nil leaves the drafts.
	draftPlans draftPlanSync
}

// SetDraftPlanSync sets what keeps an API's publication drafts in step with the plans attached to it (the
// publication repository): a detached plan leaves them, a newly attached one starts selected in a first draft.
func (s *APIService) SetDraftPlanSync(sync draftPlanSync) {
	s.draftPlans = sync
}

// NewAPIService creates a new API service
func NewAPIService(apiRepo repository.APIRepository, projectRepo repository.ProjectRepository,
	orgRepo repository.OrganizationRepository, gatewayRepo repository.GatewayRepository,
	deploymentRepo repository.DeploymentRepository,
	subscriptionPlanRepo repository.SubscriptionPlanRepository,
	customPolicyRepo repository.CustomPolicyRepository,
	gatewayEventsService *GatewayEventsService, apiUtil *utils.APIUtil,
	slogger *slog.Logger, auditRepo repository.AuditRepository, identity *IdentityService) *APIService {
	return &APIService{
		apiRepo:              apiRepo,
		projectRepo:          projectRepo,
		orgRepo:              orgRepo,
		gatewayRepo:          gatewayRepo,
		deploymentRepo:       deploymentRepo,
		subscriptionPlanRepo: subscriptionPlanRepo,
		customPolicyRepo:     customPolicyRepo,
		gatewayEventsService: gatewayEventsService,
		apiUtil:              apiUtil,
		slogger:              slogger,
		auditRepo:            auditRepo,
		identity:             identity,
	}
}

// SetSecretService injects the SecretService used to validate {{ secret "..." }}
// placeholders on Create/Update. Called after both services are constructed to
// avoid circular dependency.
func (s *APIService) SetSecretService(ss *SecretService) {
	s.secretService = ss
}

// resolveRESTAPIIdentity replaces resp's createdBy/updatedBy UUIDs with the
// raw external identity (or constants.DeletedUser), in place.
func (s *APIService) resolveRESTAPIIdentity(resp *api.RESTAPI) error {
	if resp == nil {
		return nil
	}
	if err := s.identity.ResolveIdentityField(&resp.CreatedBy); err != nil {
		return err
	}
	return s.identity.ResolveIdentityField(&resp.UpdatedBy)
}

// CreateAPI creates a new API with validation and business logic.
// The second return value is the internal artifact UUID (not the public handle);
// callers that need to link a child resource (e.g. documents) use it directly.
func (s *APIService) CreateAPI(req *api.CreateRESTAPIRequest, orgUUID, createdBy string) (*api.RESTAPI, string, error) {
	// Validate request
	if err := s.validateCreateAPIRequest(req, orgUUID); err != nil {
		return nil, "", err
	}

	// Validate {{ secret "..." }} placeholders anywhere in the request — the
	// gateway-controller's template engine resolves placeholders generically
	// across the whole artifact (upstream auth and policies alike), so
	// validation must cover the same surface.
	if s.secretService != nil {
		configJSON, err := marshalUpstreamForValidation(req)
		if err != nil {
			return nil, "", fmt.Errorf("failed to marshal request for secret validation: %w", err)
		}
		if err := s.secretService.ValidateSecretRefs(orgUUID, configJSON); err != nil {
			return nil, "", err
		}
	}

	// Apply server.network_security.access_control to the URLs in the request
	// (see CheckRequestURLs).
	if err := CheckRequestURLs(context.Background(), orgUUID, req); err != nil {
		return nil, "", err
	}

	projectHandle := strings.TrimSpace(req.ProjectId)
	// Check if project exists
	project, err := s.projectRepo.GetProjectByHandleAndOrgID(projectHandle, orgUUID)
	if err != nil {
		return nil, "", err
	}
	if project == nil {
		return nil, "", apperror.ProjectNotFound.New()
	}

	// Handle the API handle (user-facing identifier)
	var handle string
	if req.Id != nil && *req.Id != "" {
		handle = *req.Id
	} else {
		// Generate handle from API name with collision detection
		var err error
		handle, err = utils.GenerateHandle(req.DisplayName, s.HandleExistsCheck(orgUUID))
		if err != nil {
			s.slogger.Error("Failed to generate API handle", "apiName", req.DisplayName, "error", err)
			return nil, "", err
		}
	}

	// createdBy is always inferred from the authenticated actor, never from the request body.
	req.CreatedBy = &createdBy
	if req.Kind == nil || *req.Kind == "" {
		kind := constants.RestApi
		req.Kind = &kind
	}
	if req.Transport == nil || len(*req.Transport) == 0 {
		transport := []string{"http", "https"}
		req.Transport = &transport
	}
	if req.LifeCycleStatus == nil || *req.LifeCycleStatus == "" {
		status := api.CreateRESTAPIRequestLifeCycleStatus("CREATED")
		req.LifeCycleStatus = &status
	}
	if req.Operations == nil || len(*req.Operations) == 0 {
		// generate default get, post, patch and delete operations with path /*
		defaultOperations := s.generateDefaultOperations()
		req.Operations = &defaultOperations
	}

	apiREST := s.createRequestToRESTAPI(req, handle)
	apiModel := s.apiUtil.RESTAPIToModel(apiREST, orgUUID)
	apiModel.ProjectID = project.ID
	// On creation the creator is also the last updater.
	apiModel.UpdatedBy = createdBy
	if apiModel.Configuration.SubscriptionPlans, err = stampAttachedPlans(s.subscriptionPlanRepo, apiModel.Configuration.SubscriptionPlans, orgUUID, time.Now()); err != nil {
		return nil, "", fmt.Errorf("failed to look up the subscription plans: %w", err)
	}
	// Create API in repository (UUID is generated internally by CreateAPI)
	if err := s.apiRepo.CreateAPI(apiModel); err != nil {
		s.slogger.Error("Failed to create API in repository", "apiName", req.DisplayName, "error", err)
		return nil, "", fmt.Errorf("failed to create api: %w", err)
	}

	// Get the generated UUID from the model (set by CreateAPI)
	apiUUID := apiModel.ID
	logAttachedPlanChanges(s.slogger, orgUUID, apiUUID, "rest", createdBy, nil, apiModel.Configuration.SubscriptionPlans)

	s.refreshCustomPolicyUsages(apiUUID, orgUUID, apiModel)

	_ = s.auditRepo.Record("CREATE", apiUUID, "rest_api", orgUUID, createdBy)

	restAPI, err := s.modelToRESTAPI(apiModel)
	return restAPI, apiUUID, err
}

// modelToRESTAPIUnresolved converts an internal API model to the API
// representation, resolving the project's handle for the response's
// projectId field, but leaving createdBy/updatedBy as raw internal UUIDs.
// Used by list endpoints, which batch-resolve identity across the whole page
// afterward instead of one-by-one — see modelToRESTAPI for the single-item
// equivalent that resolves inline.
func (s *APIService) modelToRESTAPIUnresolved(apiModel *model.API) (*api.RESTAPI, error) {
	if apiModel == nil {
		return nil, nil
	}
	project, err := s.projectRepo.GetProjectByUUID(apiModel.ProjectID)
	if err != nil {
		return nil, err
	}
	projectHandle := apiModel.ProjectID
	if project != nil {
		projectHandle = project.Handle
	}
	restAPI, err := s.apiUtil.ModelToRESTAPI(apiModel, projectHandle)
	if err != nil || restAPI == nil {
		return restAPI, err
	}
	if err := annotatePlanRefs(s.subscriptionPlanRepo, restAPI.SubscriptionPlans, apiModel.Configuration.SubscriptionPlans, apiModel.OrganizationID); err != nil {
		return nil, err
	}
	return restAPI, nil
}

// modelToRESTAPI converts an internal API model to the API representation,
// resolving the project's handle for the response's projectId field and the
// createdBy/updatedBy UUIDs to their raw external identity.
func (s *APIService) modelToRESTAPI(apiModel *model.API) (*api.RESTAPI, error) {
	resp, err := s.modelToRESTAPIUnresolved(apiModel)
	if err != nil || resp == nil {
		return resp, err
	}
	if err := s.resolveRESTAPIIdentity(resp); err != nil {
		return nil, err
	}
	return resp, nil
}

// GetAPIByUUID retrieves an API by its ID
func (s *APIService) GetAPIByUUID(apiUUID, orgUUID string) (*api.RESTAPI, error) {
	if apiUUID == "" {
		return nil, apperror.ValidationFailed.New("API id is required")
	}

	apiModel, err := s.apiRepo.GetAPIByUUID(apiUUID, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to get api: %w", err)
	}
	if apiModel == nil {
		return nil, apperror.RESTAPINotFound.New()
	}
	if apiModel.OrganizationID != orgUUID {
		return nil, apperror.RESTAPINotFound.New()
	}

	return s.modelToRESTAPI(apiModel)
}

// GetAPIByHandle retrieves an API by its handle
func (s *APIService) GetAPIByHandle(handle, orgId string) (*api.RESTAPI, error) {
	apiUUID, err := s.getAPIUUIDByHandle(handle, orgId)
	if err != nil {
		return nil, err
	}
	return s.GetAPIByUUID(apiUUID, orgId)
}

// HandleExistsCheck returns a function that checks if an API handle exists in the organization.
// This is designed to be used with utils.GenerateHandle for handle generation with collision detection.
//
// A generated handle competes for the same namespace as a user-supplied one, so a
// reserved candidate counts as taken and generation moves on to a suffixed one.
// Deriving a handle from a display name is not a way around reservedAPIHandles.
func (s *APIService) HandleExistsCheck(orgUUID string) func(string) bool {
	return func(handle string) bool {
		if reservedAPIHandles[strings.ToLower(handle)] {
			return true
		}
		exists, err := s.apiRepo.CheckAPIExistsByHandleInOrganization(handle, orgUUID)
		if err != nil {
			// On error, assume it exists to be safe (will trigger retry)
			return true
		}
		return exists
	}
}

// GetArtifactUUID resolves the internal artifact UUID for a REST API handle.
// Used by handlers that need the artifact UUID for document lookups without
// fetching the full API object.
func (s *APIService) GetArtifactUUID(handle, orgUUID string) (string, error) {
	return s.getAPIUUIDByHandle(handle, orgUUID)
}

// getAPIUUIDByHandle retrieves the internal UUID for an API by its handle.
// This is a lightweight operation that only fetches minimal metadata.
func (s *APIService) getAPIUUIDByHandle(handle, orgUUID string) (string, error) {
	if handle == "" {
		return "", apperror.ValidationFailed.New("API handle is required")
	}

	metadata, err := s.apiRepo.GetAPIMetadataByHandle(handle, orgUUID)
	if err != nil {
		return "", err
	}
	if metadata == nil {
		return "", apperror.RESTAPINotFound.New()
	}

	return metadata.ID, nil
}

// GetAPIsByOrganization retrieves all APIs for an organization with optional project filter.
// projectHandle, when provided, is the project's handle (not UUID).
func (s *APIService) GetAPIsByOrganization(orgUUID string, projectHandle string, opts repository.ListOptions) ([]api.RESTAPI, int, error) {
	projectUUID := ""
	// If project handle is provided, resolve it and validate that it belongs to the organization
	if projectHandle != "" {
		project, err := s.projectRepo.GetProjectByHandleAndOrgID(projectHandle, orgUUID)
		if err != nil {
			return nil, 0, err
		}
		if project == nil {
			return nil, 0, apperror.ProjectNotFound.New()
		}
		projectUUID = project.ID
	}

	total, err := s.apiRepo.CountAPIsByOrganizationUUID(orgUUID, projectUUID, opts.Search)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count apis: %w", err)
	}

	apiModels, err := s.apiRepo.GetAPIsByOrganizationUUIDPaginated(orgUUID, projectUUID, opts)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get apis: %w", err)
	}

	apis := make([]api.RESTAPI, 0, len(apiModels))
	createdByFields := make([]**string, 0, len(apiModels))
	for _, apiModel := range apiModels {
		apiResponse, err := s.modelToRESTAPIUnresolved(apiModel)
		if err != nil {
			return nil, 0, err
		}
		if apiResponse != nil {
			// updatedBy is detail-only; omit it from list responses.
			apiResponse.UpdatedBy = nil
			apis = append(apis, *apiResponse)
			createdByFields = append(createdByFields, &apis[len(apis)-1].CreatedBy)
		}
	}
	if err := s.identity.ResolveIdentityFields(createdByFields); err != nil {
		return nil, 0, err
	}
	return apis, total, nil
}

// GetAPIVersions returns every version of the REST API with the given displayName in the
// organization. VersionsAvailable is true when the displayName is already in use. The lookup
// is org-wide because (displayName, version) uniqueness is enforced org-wide.
func (s *APIService) GetAPIVersions(orgUUID, displayName string) (*api.RESTAPIVersionListResponse, error) {
	apiModels, err := s.apiRepo.GetAPIVersionsByDisplayName(orgUUID, displayName)
	if err != nil {
		return nil, fmt.Errorf("failed to get api versions: %w", err)
	}

	versions := make([]api.RESTAPIVersion, 0, len(apiModels))
	for _, apiModel := range apiModels {
		if apiModel == nil {
			continue
		}
		version, err := s.modelToRESTAPIVersion(apiModel)
		if err != nil {
			return nil, err
		}
		versions = append(versions, *version)
	}

	return &api.RESTAPIVersionListResponse{
		DisplayName:       displayName,
		VersionsAvailable: len(versions) > 0,
		Count:             len(versions),
		List:              versions,
	}, nil
}

// modelToRESTAPIVersion maps an API model to the lean per-version shape, omitting
// operations/policies/upstream and resolving the project handle used by other endpoints.
func (s *APIService) modelToRESTAPIVersion(apiModel *model.API) (*api.RESTAPIVersion, error) {
	project, err := s.projectRepo.GetProjectByUUID(apiModel.ProjectID)
	if err != nil {
		return nil, err
	}
	projectHandle := apiModel.ProjectID
	if project != nil {
		projectHandle = project.Handle
	}

	version := &api.RESTAPIVersion{
		Id:        apiModel.Handle,
		Version:   apiModel.Version,
		ProjectId: projectHandle,
	}
	if apiModel.LifeCycleStatus != "" {
		status := apiModel.LifeCycleStatus
		version.LifeCycleStatus = &status
	}
	if apiModel.Configuration.Context != nil && *apiModel.Configuration.Context != "" {
		context := *apiModel.Configuration.Context
		version.Context = &context
	}
	if !apiModel.CreatedAt.IsZero() {
		createdAt := apiModel.CreatedAt
		version.CreatedAt = &createdAt
	}
	return version, nil
}

// UpdateAPI updates an existing API
func (s *APIService) UpdateAPI(apiUUID string, req *api.RESTAPI, orgUUID, updatedBy string) (*api.RESTAPI, error) {
	if apiUUID == "" {
		return nil, apperror.ValidationFailed.New("API id is required")
	}

	// Get existing API
	existingAPIModel, err := s.apiRepo.GetAPIByUUID(apiUUID, orgUUID)
	if err != nil {
		return nil, err
	}
	if existingAPIModel == nil {
		return nil, apperror.RESTAPINotFound.New()
	}
	if existingAPIModel.OrganizationID != orgUUID {
		return nil, apperror.RESTAPINotFound.New()
	}

	// Validate {{ secret "..." }} placeholders anywhere in the request — see
	// CreateAPI for why this covers the whole request, not just upstream.
	if s.secretService != nil {
		configJSON, err := marshalUpstreamForValidation(req)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request for secret validation: %w", err)
		}
		if err := s.secretService.ValidateSecretRefs(orgUUID, configJSON); err != nil {
			return nil, err
		}
	}

	// Apply server.network_security.access_control to the URLs in the request
	// (see CheckRequestURLsForUpdate).
	if err := CheckRequestURLsForUpdate(context.Background(), orgUUID, existingAPIModel.Origin, req); err != nil {
		return nil, err
	}

	// Apply updates using shared helper
	updatedAPI, err := s.applyAPIUpdates(existingAPIModel, req, orgUUID)
	if err != nil {
		return nil, err
	}

	// Update API in repository
	updatedAPIModel := s.apiUtil.RESTAPIToModel(updatedAPI, orgUUID)
	updatedAPIModel.ID = apiUUID // Ensure UUID remains unchanged
	updatedAPIModel.UpdatedBy = updatedBy
	// Carry over identity fields that are not user-editable so the runtime-artifact
	// diff below compares like-for-like (RESTAPIToModel derives these from the request
	// and defaults the origin to control_plane).
	updatedAPIModel.Handle = existingAPIModel.Handle
	updatedAPIModel.ProjectID = existingAPIModel.ProjectID
	updatedAPIModel.Kind = existingAPIModel.Kind
	updatedAPIModel.Origin = existingAPIModel.Origin
	updatedAPIModel.CreatedBy = existingAPIModel.CreatedBy

	// A DP-originated (gateway_api) artifact is read-only in the control plane only for
	// changes that alter the gateway runtime artifact. Allow edits that leave the
	// deployment YAML unchanged (e.g. description, lifecycle status) by diffing the
	// artifact the stored vs updated model produces.
	if err := s.ensureRESTRuntimeArtifactUnchanged(existingAPIModel, updatedAPIModel); err != nil {
		return nil, err
	}
	if updatedAPIModel.Configuration.SubscriptionPlans, err = stampAttachedPlans(s.subscriptionPlanRepo, updatedAPIModel.Configuration.SubscriptionPlans, orgUUID, time.Now()); err != nil {
		return nil, fmt.Errorf("failed to look up the subscription plans: %w", err)
	}

	if err := s.apiRepo.UpdateAPI(updatedAPIModel); err != nil {
		return nil, err
	}
	logAttachedPlanChanges(s.slogger, orgUUID, apiUUID, "rest", updatedBy,
		existingAPIModel.Configuration.SubscriptionPlans, updatedAPIModel.Configuration.SubscriptionPlans)
	syncDraftsWithAttachedPlans(s.draftPlans, s.slogger, orgUUID, apiUUID, updatedBy,
		existingAPIModel.Configuration.SubscriptionPlans, updatedAPIModel.Configuration.SubscriptionPlans)

	// Best-effort: delete secrets rotated away from on Main/Sandbox auth. Must
	// run after the update above persists the new reference, so the in-use
	// check no longer sees this API pointing at the old handle.
	if s.secretService != nil {
		s.secretService.cleanupRotatedSecret(
			orgUUID,
			mainUpstreamAuthValue(&existingAPIModel.Configuration.Upstream),
			mainUpstreamAuthValue(&updatedAPIModel.Configuration.Upstream),
			updatedBy,
			s.slogger,
		)
		s.secretService.cleanupRotatedSecret(
			orgUUID,
			sandboxUpstreamAuthValue(&existingAPIModel.Configuration.Upstream),
			sandboxUpstreamAuthValue(&updatedAPIModel.Configuration.Upstream),
			updatedBy,
			s.slogger,
		)
	}

	s.refreshCustomPolicyUsages(apiUUID, orgUUID, updatedAPIModel)

	_ = s.auditRepo.Record("UPDATE", apiUUID, "rest_api", orgUUID, updatedBy)

	return s.modelToRESTAPI(updatedAPIModel)
}

// ensureRESTRuntimeArtifactUnchanged rejects an edit to a DP-originated REST API when it
// would change the gateway runtime artifact. It builds the deployment YAML both the
// stored and updated models produce (via BuildAPIDeploymentYAML, the same builder used
// at deploy time) and compares them. It is a no-op for control-plane artifacts. When the
// stored artifact cannot be rebuilt the edit cannot be proven harmless, so it is kept
// read-only; a build failure on the proposed model is a genuine validation error and is
// surfaced as-is.
func (s *APIService) ensureRESTRuntimeArtifactUnchanged(existing, updated *model.API) error {
	if existing.Origin != constants.OriginDP {
		return nil
	}
	existingArtifact, err := s.apiUtil.BuildAPIDeploymentYAML(existing)
	if err != nil {
		// Fail closed: without the existing runtime artifact we cannot prove the update
		// leaves it unchanged, so treat it as a change the control plane may not make.
		return apperror.ArtifactRuntimeImmutable.Wrap(err,
			"The update changes the gateway runtime configuration, which is owned by the data-plane "+
				"gateway and cannot be modified from the control plane.")
	}
	updatedArtifact, err := s.apiUtil.BuildAPIDeploymentYAML(updated)
	if err != nil {
		return err
	}
	return compareRuntimeArtifacts(existing.Origin, existingArtifact, updatedArtifact)
}

// DeleteAPI deletes an API
func (s *APIService) DeleteAPI(apiUUID, orgUUID, deletedBy string) error {
	if apiUUID == "" {
		return apperror.ValidationFailed.New("API id is required")
	}

	// Check if API exists
	api, err := s.apiRepo.GetAPIByUUID(apiUUID, orgUUID)
	if err != nil {
		return err
	}
	if api == nil {
		return apperror.RESTAPINotFound.New()
	}
	if api.OrganizationID != orgUUID {
		return apperror.RESTAPINotFound.New()
	}

	// DP-originated artifacts may only be deleted once undeployed on all gateways.
	if err := ensureOriginDeletable(s.deploymentRepo, api.Origin, apiUUID, orgUUID); err != nil {
		return err
	}

	// Get all gateways in the organization to broadcast deletion event.
	// We broadcast to all gateways (not just those with active deployments) because
	// deployment_status rows may have been cascade-deleted when deployments were removed,
	// leaving stale artifacts on gateways that would otherwise never receive the delete event.
	var gateways []*model.Gateway
	if s.gatewayRepo != nil {
		gws, err := s.gatewayRepo.GetByOrganizationID(orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to get gateways for API deletion", "apiUUID", apiUUID, "error", err)
		} else {
			gateways = gws
		}
	}

	// Delete API from repository (this also deletes associations)
	if err := s.apiRepo.DeleteAPI(apiUUID, orgUUID); err != nil {
		return fmt.Errorf("failed to delete api: %w", err)
	}

	_ = s.auditRepo.Record("DELETE", apiUUID, "rest_api", orgUUID, deletedBy)

	// Send deletion events to all gateways in the organization
	if s.gatewayEventsService != nil && len(gateways) > 0 {
		for _, gateway := range gateways {
			deletionEvent := &model.APIDeletionEvent{
				ApiId: apiUUID,
			}

			if err := s.gatewayEventsService.BroadcastAPIDeletionEvent(gateway.ID, deletionEvent); err != nil {
				s.slogger.Warn("Failed to broadcast API deletion event", "gatewayID", gateway.ID, "apiUUID", apiUUID, "error", err)
			} else {
				s.slogger.Info("API deletion event sent", "gatewayID", gateway.ID, "apiUUID", apiUUID)
			}
		}
	}

	return nil
}

// UpdateAPIByHandle updates an existing API identified by handle
func (s *APIService) UpdateAPIByHandle(handle string, req *api.RESTAPI, orgId, updatedBy string) (*api.RESTAPI, error) {
	// The id (handle) is immutable: a body id must match the API being updated.
	if req != nil {
		if err := utils.ValidateHandleImmutable(handle, req.Id); err != nil {
			return nil, err
		}
	}
	apiUUID, err := s.getAPIUUIDByHandle(handle, orgId)
	if err != nil {
		return nil, err
	}
	return s.UpdateAPI(apiUUID, req, orgId, updatedBy)
}

// DeleteAPIByHandle deletes an API identified by handle
func (s *APIService) DeleteAPIByHandle(handle, orgId, deletedBy string) error {
	// Get API UUID by handle
	apiUUID, err := s.getAPIUUIDByHandle(handle, orgId)
	if err != nil {
		return err
	}

	// Delete API using existing UUID-based method
	return s.DeleteAPI(apiUUID, orgId, deletedBy)
}

// AddGatewaysToAPIByHandle associates multiple gateways with an API identified by handle
func (s *APIService) AddGatewaysToAPIByHandle(handle string, gatewayIds []string, orgId, createdBy string) (*api.RESTAPIGatewayListResponse, error) {
	apiUUID, err := s.getAPIUUIDByHandle(handle, orgId)
	if err != nil {
		return nil, err
	}
	return s.AddGatewaysToAPI(apiUUID, gatewayIds, orgId, createdBy)
}

// GetAPIGatewaysByHandle retrieves a page of gateways associated with an API
// identified by handle, applying the requested limit/offset window.
func (s *APIService) GetAPIGatewaysByHandle(handle, orgId string, limit, offset int) (*api.RESTAPIGatewayListResponse, error) {
	apiUUID, err := s.getAPIUUIDByHandle(handle, orgId)
	if err != nil {
		return nil, err
	}

	apiModel, err := s.apiRepo.GetAPIByUUID(apiUUID, orgId)
	if err != nil {
		return nil, err
	}
	if apiModel == nil || apiModel.OrganizationID != orgId {
		return nil, apperror.RESTAPINotFound.New()
	}

	gatewayDetails, err := s.apiRepo.GetAPIGatewaysWithDetails(apiUUID, orgId)
	if err != nil {
		return nil, err
	}
	org, err := s.orgRepo.GetOrganizationByUUID(orgId)
	if err != nil {
		return nil, err
	}
	orgHandle := ""
	if org != nil {
		orgHandle = org.Handle
	}

	// The gateways associated with a single API are a small, bounded set, so the
	// requested window is applied in memory while the total reflects the full set.
	total := len(gatewayDetails)
	page := paginateSlice(gatewayDetails, limit, offset)

	response, err := apiGatewayDetailsToAPIList(page, orgHandle)
	if err != nil {
		return nil, fmt.Errorf("failed to convert API gateway details: %w", err)
	}
	response.Pagination = api.Pagination{Total: total, Offset: offset, Limit: limit}
	return response, nil
}

// APIInvokeTarget is where the Test console's request for an API goes on one
// gateway: what that gateway serves, not what the API's definition says now.
type APIInvokeTarget struct {
	// Context is the API's context in the deployment the gateway runs. An API whose
	// context changed since is still served at the deployed one until it is redeployed.
	Context string
	// Vhost is the deployment's main vhost, which the gateway matches against the
	// request's Host. Empty when the deployment uses the gateway's default vhost.
	Vhost string
	// Endpoints are the gateway's endpoints.
	Endpoints []string
}

// GetAPIInvokeTarget returns where a test request for the REST API apiHandle goes
// on gatewayHandle: the gateway's endpoints and the context and main vhost of the
// API's deployment on it. The API must belong to orgID. A gateway the API is only
// associated with is refused, or a caller could aim a test request at any
// associated gateway.
func (s *APIService) GetAPIInvokeTarget(apiHandle, gatewayHandle, orgID string) (*APIInvokeTarget, error) {
	apiUUID, err := s.getAPIUUIDByHandle(apiHandle, orgID)
	if err != nil {
		return nil, err
	}
	apiModel, err := s.apiRepo.GetAPIByUUID(apiUUID, orgID)
	if err != nil {
		return nil, err
	}
	if apiModel == nil || apiModel.OrganizationID != orgID {
		return nil, apperror.RESTAPINotFound.New()
	}

	gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(apiUUID, orgID)
	if err != nil {
		return nil, err
	}
	for _, gw := range gateways {
		if gw == nil || gw.Handle != gatewayHandle {
			continue
		}
		if !gw.IsDeployed {
			break
		}
		deployed, err := s.deploymentRepo.GetCurrentByGateway(apiUUID, gw.ID, orgID)
		if err != nil {
			return nil, err
		}
		if deployed == nil {
			break
		}
		var artifact dto.APIDeploymentYAML
		if err := yaml.Unmarshal(deployed.Content, &artifact); err != nil {
			return nil, fmt.Errorf("failed to read deployment %s of REST API %s: %w", deployed.DeploymentID, apiUUID, err)
		}
		target := &APIInvokeTarget{Context: artifact.Spec.Context, Endpoints: gw.Endpoints}
		if target.Context == "" && apiModel.Configuration.Context != nil {
			target.Context = *apiModel.Configuration.Context
		}
		// The gateway serves the context with $version replaced by the deployed version.
		version := artifact.Spec.Version
		if version == "" {
			version = apiModel.Version
		}
		target.Context = strings.ReplaceAll(target.Context, "$version", version)
		if v := artifact.Spec.Vhosts; v != nil && v.Main != nil && *v.Main != constants.VhostGatewayDefault {
			target.Vhost = *v.Main
		}
		return target, nil
	}
	return nil, apperror.RESTAPIInvokeGatewayNotDeployed.New()
}

// AddGatewaysToAPI associates multiple gateways with an API
func (s *APIService) AddGatewaysToAPI(apiUUID string, gatewayIds []string, orgUUID, createdBy string) (*api.RESTAPIGatewayListResponse, error) {
	apiModel, err := s.apiRepo.GetAPIByUUID(apiUUID, orgUUID)
	if err != nil {
		return nil, err
	}
	if apiModel == nil {
		return nil, apperror.RESTAPINotFound.New()
	}
	if apiModel.OrganizationID != orgUUID {
		return nil, apperror.RESTAPINotFound.New()
	}
	var validGateways []*model.Gateway
	for _, gatewayId := range gatewayIds {
		gateway, err := s.gatewayRepo.GetByHandleAndOrgID(gatewayId, orgUUID)
		if err != nil {
			return nil, err
		}
		if gateway == nil {
			return nil, apperror.GatewayNotFound.New()
		}
		validGateways = append(validGateways, gateway)
	}
	existingAssociations, err := s.apiRepo.GetAPIAssociations(apiUUID, constants.AssociationTypeGateway, orgUUID)
	if err != nil {
		return nil, err
	}
	existingGatewayIds := make(map[string]bool)
	for _, assoc := range existingAssociations {
		existingGatewayIds[assoc.GatewayID] = true
	}
	recordLink := func() {
		if s.auditRepo != nil {
			_ = s.auditRepo.Record("LINK", apiUUID, "rest_api", orgUUID, createdBy)
		}
	}
	// Each write commits on its own, so links made before a failure are still recorded.
	for i, gateway := range validGateways {
		var err error
		if existingGatewayIds[gateway.ID] {
			err = s.apiRepo.UpdateAPIAssociation(apiUUID, gateway.ID, constants.AssociationTypeGateway, orgUUID, createdBy)
		} else {
			association := &model.APIAssociation{
				ArtifactID:     apiUUID,
				OrganizationID: orgUUID,
				GatewayID:      gateway.ID,
				CreatedBy:      createdBy,
			}
			if err = s.apiRepo.CreateAPIAssociation(association); err == nil {
				existingGatewayIds[gateway.ID] = true
			}
		}
		if err != nil {
			if i > 0 {
				recordLink()
			}
			return nil, err
		}
	}
	recordLink()
	return s.GetAPIGateways(apiUUID, orgUUID)
}

// GetAPIGateways retrieves all gateways associated with an API including deployment details
func (s *APIService) GetAPIGateways(apiUUID, orgUUID string) (*api.RESTAPIGatewayListResponse, error) {
	apiModel, err := s.apiRepo.GetAPIByUUID(apiUUID, orgUUID)
	if err != nil {
		return nil, err
	}
	if apiModel == nil {
		return nil, apperror.RESTAPINotFound.New()
	}
	if apiModel.OrganizationID != orgUUID {
		return nil, apperror.RESTAPINotFound.New()
	}
	gatewayDetails, err := s.apiRepo.GetAPIGatewaysWithDetails(apiUUID, orgUUID)
	if err != nil {
		return nil, err
	}
	org, err := s.orgRepo.GetOrganizationByUUID(orgUUID)
	if err != nil {
		return nil, err
	}
	orgHandle := ""
	if org != nil {
		orgHandle = org.Handle
	}
	response, err := apiGatewayDetailsToAPIList(gatewayDetails, orgHandle)
	if err != nil {
		return nil, fmt.Errorf("failed to convert API gateway details: %w", err)
	}
	return response, nil
}

// reservedAPIHandles are handles that would be shadowed by a literal route under /rest-apis.
var reservedAPIHandles = map[string]bool{
	"versions": true,
}

// Validation methods

// validateCreateAPIRequest checks the validity of the create API request
func (s *APIService) validateCreateAPIRequest(req *api.CreateRESTAPIRequest, orgUUID string) error {
	if req.Id != nil && *req.Id != "" {
		// Validate user-provided handle
		if err := utils.ValidateHandle(*req.Id); err != nil {
			return err
		}
		// GET /rest-apis/versions outranks GET /rest-apis/{restApiId}, so an API with this
		// handle would be unreachable on GET.
		if reservedAPIHandles[strings.ToLower(*req.Id)] {
			return apperror.ValidationFailed.New("The id is reserved and cannot be used.")
		}
		// Check if handle already exists in the organization
		handleExists, err := s.apiRepo.CheckAPIExistsByHandleInOrganization(*req.Id, orgUUID)
		if err != nil {
			return err
		}
		if handleExists {
			return apperror.RESTAPIExists.New("An API with this id already exists.")
		}
	}
	if req.DisplayName == "" {
		return apperror.ValidationFailed.New("The displayName field is required.")
	}
	if !s.isValidContext(req.Context) {
		return apperror.ValidationFailed.New("Invalid API context format.")
	}
	if !s.isValidVersion(req.Version) {
		return apperror.ValidationFailed.New("Invalid API version format.")
	}
	if strings.TrimSpace(req.ProjectId) == "" {
		return apperror.ValidationFailed.New("project id is required")
	}

	nameVersionExists, err := s.apiRepo.CheckAPIExistsByNameAndVersionInOrganization(req.DisplayName, req.Version, orgUUID, "")
	if err != nil {
		return err
	}
	if nameVersionExists {
		return apperror.RESTAPIExists.New("An API with the same name and version already exists in the organization.")
	}

	// Validate lifecycle status if provided
	if req.LifeCycleStatus != nil && !constants.ValidLifecycleStates[string(*req.LifeCycleStatus)] {
		return apperror.ValidationFailed.New("Invalid lifecycle status.")
	}

	// Validate API type if provided
	if req.Kind != nil && !strings.EqualFold(*req.Kind, constants.RestApi) {
		return apperror.ValidationFailed.New("Invalid API type.")
	}

	// Type-specific validations
	// Ensure that WebSub APIs do not have operations and HTTP APIs do not have channels
	apiKind := constants.RestApi
	if req.Kind != nil {
		apiKind = *req.Kind
	}
	switch apiKind {
	case constants.APITypeWebSub:
		// For WebSub APIs, ensure that at least one channel is defined
		if req.Operations != nil && len(*req.Operations) > 0 {
			return apperror.ValidationFailed.New("WebSub APIs cannot have operations defined")
		}
	case constants.APITypeHTTP:
		// For HTTP APIs, ensure that at least one operation is defined
		if req.Channels != nil && len(*req.Channels) > 0 {
			return apperror.ValidationFailed.New("HTTP APIs cannot have channels defined")
		}
	}

	// Validate transport protocols if provided
	if req.Transport != nil && len(*req.Transport) > 0 {
		for _, transport := range *req.Transport {
			if !constants.ValidTransports[strings.ToLower(transport)] {
				return apperror.ValidationFailed.New(fmt.Sprintf("Invalid transport protocol %q.", transport))
			}
		}
	}

	if err := validateOperationAndChannelPolicyVersions(req.Operations, req.Channels); err != nil {
		return err
	}

	// Validate subscription plans if provided
	if err := s.validateSubscriptionPlans(req.SubscriptionPlans, orgUUID, nil); err != nil {
		return err
	}

	return nil
}

// validateSubscriptionPlans ensures each plan a request attaches anew exists in the organization, is
// ACTIVE and isn't deprecated (kept: the plans the API already offers, which stay as they are), and
// keeps only the plans' (trimmed) handles: displayName and sourceStatus are read-only.
func (s *APIService) validateSubscriptionPlans(refs *[]api.SubscriptionPlanRef, orgUUID string, kept []string) error {
	return validateSubscriptionPlanRefs(s.subscriptionPlanRepo, refs, orgUUID, kept)
}

// validateSubscriptionPlanRefs is validateSubscriptionPlans for any API kind whose request attaches
// plans as references (REST and GraphQL APIs).
func validateSubscriptionPlanRefs(planRepo repository.SubscriptionPlanRepository, refs *[]api.SubscriptionPlanRef, orgUUID string, kept []string) error {
	if refs == nil {
		return nil
	}
	handles := utils.PlanRefHandles(refs)
	if err := validateSubscriptionPlanHandles(planRepo, &handles, orgUUID, kept); err != nil {
		return err
	}
	*refs = planRefsWithHandles(handles)
	return nil
}

// validateSubscriptionPlanHandles ensures each plan handle exists in the organization, is ACTIVE,
// hasn't expired and isn't deprecated. A handle in kept (a plan the artifact already offers) isn't
// checked again, so an artifact that offers a plan since deactivated, expired or deprecated can still be
// saved; it can only be removed. It is shared by every artifact kind that carries subscriptionPlans.
func validateSubscriptionPlanHandles(planRepo repository.SubscriptionPlanRepository, planHandles *[]string, orgUUID string, kept []string) error {
	if planHandles == nil || len(*planHandles) == 0 {
		return nil
	}
	if planRepo == nil {
		return fmt.Errorf("cannot validate subscription plans: subscription plan repository unavailable")
	}
	// Blank handles are left out, as they were always skipped, rather than stored.
	handles := make([]string, 0, len(*planHandles))
	for _, h := range *planHandles {
		if h = strings.TrimSpace(h); h != "" {
			handles = append(handles, h)
		}
	}
	// A list of only blanks would be stored empty, which offers every plan: refuse it instead.
	if len(handles) == 0 {
		return apperror.ValidationFailed.New("subscriptionPlans must name at least one plan; leave it out to offer every active plan")
	}
	*planHandles = handles
	for _, handle := range handles {
		if slices.Contains(kept, handle) {
			continue
		}
		plan, err := planRepo.GetByHandleAndOrg(handle, orgUUID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return apperror.ValidationFailed.Wrap(err, fmt.Sprintf(
					"Subscription plan %q was not found or is not active.", handle))
			}
			return err
		}
		if plan == nil || plan.Status != model.SubscriptionPlanStatusActive {
			return apperror.ValidationFailed.New(fmt.Sprintf(
				"Subscription plan %q was not found or is not active.", handle))
		}
		if plan.Deprecated() {
			return apperror.SubscriptionPlanDeprecated.New(planDeprecatedMessage(plan.Name))
		}
		if plan.Expired(time.Now()) {
			return apperror.ValidationFailed.New(fmt.Sprintf(
				"Subscription plan %q has expired and can't be attached anew.", handle))
		}
	}
	return nil
}

// applyAPIUpdates applies update request fields to an existing API model and handles backend services
func (s *APIService) applyAPIUpdates(existingAPIModel *model.API, req *api.RESTAPI, orgId string) (*api.RESTAPI, error) {
	// Validate update request
	if err := s.validateUpdateAPIRequest(existingAPIModel, req, orgId); err != nil {
		return nil, err
	}

	existingAPI, err := s.modelToRESTAPI(existingAPIModel)
	if err != nil {
		return nil, err
	}

	// Update fields (only allow certain fields to be updated)
	if req.DisplayName != "" {
		existingAPI.DisplayName = req.DisplayName
	}
	if req.Version != "" {
		existingAPI.Version = req.Version
	}
	if req.Context != "" {
		existingAPI.Context = req.Context
	}
	if req.Description != nil {
		existingAPI.Description = req.Description
	}
	// createdBy is immutable: intentionally not copied from req, even if the client sends one.
	if req.LifeCycleStatus != nil {
		existingAPI.LifeCycleStatus = req.LifeCycleStatus
	}
	if req.Transport != nil {
		existingAPI.Transport = req.Transport
	}
	if req.Operations != nil {
		existingAPI.Operations = req.Operations
	}
	if req.Channels != nil {
		existingAPI.Channels = req.Channels
	}
	existingAPI.Policies = req.Policies
	existingAPI.SubscriptionPlans = req.SubscriptionPlans
	if !s.isEmptyUpstream(req.Upstream) {
		// isEmptyUpstream only looks at Url/Ref, so a request that updates the
		// URL but omits auth (routine — auth.value is redacted on GET, so a
		// naive read-modify-write round-trip never has it to resend) must not
		// wipe the stored credential. Preserve auth from the existing model
		// (unredacted) whenever the incoming value is empty.
		existingAPI.Upstream = preserveUpstreamAuthOnAPIUpdate(existingAPIModel.Configuration.Upstream, req.Upstream)
	}

	return existingAPI, nil
}

// preserveUpstreamAuthOnAPIUpdate merges updated's Main/Sandbox auth onto
// existing's stored (unredacted) values whenever updated's auth value is
// empty, then returns updated with those merged auth blocks. Non-auth fields
// (Url, Ref) are taken from updated as-is.
func preserveUpstreamAuthOnAPIUpdate(existing model.UpstreamConfig, updated api.Upstream) api.Upstream {
	updated.Main.Auth = preserveAPIUpstreamAuth(existing.Main, updated.Main.Auth)
	if updated.Sandbox != nil {
		updated.Sandbox.Auth = preserveAPIUpstreamAuth(existing.Sandbox, updated.Sandbox.Auth)
	}
	return updated
}

// preserveAPIUpstreamAuth backfills updated's Value from existing's stored
// value when updated is nil or has an empty value. The stored value is only
// reused when updated's Type matches existing's (or leaves Type unspecified);
// an explicit Type change means the old secret is for a different auth
// scheme and must not be silently reattached.
func preserveAPIUpstreamAuth(existing *model.UpstreamEndpoint, updated *api.UpstreamAuth) *api.UpstreamAuth {
	if existing == nil || existing.Auth == nil || existing.Auth.Value == "" {
		return updated
	}
	if updated == nil {
		authType := api.UpstreamAuthType(existing.Auth.Type)
		return &api.UpstreamAuth{
			Type:   &authType,
			Header: utils.StringPtrIfNotEmpty(existing.Auth.Header),
			Value:  utils.StringPtrIfNotEmpty(existing.Auth.Value),
		}
	}
	typeChanged := updated.Type != nil && string(*updated.Type) != existing.Auth.Type
	if !typeChanged && (updated.Value == nil || *updated.Value == "") {
		updated.Value = utils.StringPtrIfNotEmpty(existing.Auth.Value)
	}
	return updated
}

// validateUpdateAPIRequest checks the validity of the update API request
func (s *APIService) validateUpdateAPIRequest(existingAPIModel *model.API, req *api.RESTAPI, orgUUID string) error {
	if req.Version != "" && !s.isValidVersion(req.Version) {
		return apperror.ValidationFailed.New("Invalid API version format.")
	}
	if req.Context != "" && !s.isValidContext(req.Context) {
		return apperror.ValidationFailed.New("Invalid API context format.")
	}

	// An omitted displayName or version keeps the stored one, so the pair checked is the one
	// the update leaves.
	if req.DisplayName != "" || req.Version != "" {
		name, version := existingAPIModel.Name, existingAPIModel.Version
		if req.DisplayName != "" {
			name = req.DisplayName
		}
		if req.Version != "" {
			version = req.Version
		}
		nameVersionExists, err := s.apiRepo.CheckAPIExistsByNameAndVersionInOrganization(name,
			version, orgUUID, existingAPIModel.Handle)
		if err != nil {
			return err
		}
		if nameVersionExists {
			return apperror.RESTAPIExists.New("An API with the same name and version already exists in the organization.")
		}
	}

	// Validate lifecycle status if provided
	if req.LifeCycleStatus != nil && !constants.ValidLifecycleStates[string(*req.LifeCycleStatus)] {
		return apperror.ValidationFailed.New("Invalid lifecycle status.")
	}

	// Validate API type if provided
	if req.Kind != nil && !strings.EqualFold(*req.Kind, constants.RestApi) {
		return apperror.ValidationFailed.New("Invalid API type.")
	}

	// Validate transport protocols if provided
	if req.Transport != nil {
		for _, transport := range *req.Transport {
			if !constants.ValidTransports[strings.ToLower(transport)] {
				return apperror.ValidationFailed.New(fmt.Sprintf("Invalid transport protocol %q.", transport))
			}
		}
	}

	if err := validateOperationAndChannelPolicyVersions(req.Operations, req.Channels); err != nil {
		return err
	}

	// Validate subscription plans if provided
	if err := s.validateSubscriptionPlans(req.SubscriptionPlans, orgUUID, existingAPIModel.Configuration.SubscriptionPlans.Handles()); err != nil {
		return err
	}

	return nil
}

// Helper validation methods

func (s *APIService) isValidContext(context string) bool {
	// Context can be root path (/), or follow pattern: /name, /name1/name2, /name/1.0.0, /name/v1.2.3
	// A `$version` segment is allowed wherever a name is: the gateway replaces it with the
	// version the API is deployed at, so refusing it here would reject a context the rest of
	// the Platform API already handles.
	segment := `(?:[a-zA-Z0-9_-]+|\$version)`
	pattern := `^\/` + `(?:` + segment + `(?:\/(?:` + segment + `|v?\d+(?:\.\d+)?(?:\.\d+)?))*)?` + `\/?$`
	matched, _ := regexp.MatchString(pattern, context)
	return matched && len(context) <= 232
}

func (s *APIService) isValidVersion(version string) bool {
	// Version should follow semantic versioning or simple version format
	if version == "" {
		return false
	}
	pattern := `^[^~!@#;:%^*()+={}|\\<>"'',&/$\[\]\s+\/]+$`
	matched, _ := regexp.MatchString(pattern, version)
	return matched && len(version) > 0 && len(version) <= 30
}

// generateDefaultOperations creates default CRUD operations for an API
func (s *APIService) generateDefaultOperations() []api.Operation {
	return []api.Operation{
		{
			Name:        utils.StringPtrIfNotEmpty("Get Resource"),
			Description: utils.StringPtrIfNotEmpty("Retrieve all resources"),
			Request: api.OperationRequest{
				Method:   api.OperationRequestMethodGET,
				Path:     "/*",
				Policies: &[]api.Policy{},
			},
		},
		{
			Name:        utils.StringPtrIfNotEmpty("POST Resource"),
			Description: utils.StringPtrIfNotEmpty("Create a new resource"),
			Request: api.OperationRequest{
				Method:   api.OperationRequestMethodPOST,
				Path:     "/*",
				Policies: &[]api.Policy{},
			},
		},
		{
			Name:        utils.StringPtrIfNotEmpty("Update Resource"),
			Description: utils.StringPtrIfNotEmpty("Update an existing resource"),
			Request: api.OperationRequest{
				Method:   api.OperationRequestMethodPATCH,
				Path:     "/*",
				Policies: &[]api.Policy{},
			},
		},
		{
			Name:        utils.StringPtrIfNotEmpty("Delete Resource"),
			Description: utils.StringPtrIfNotEmpty("Delete an existing resource"),
			Request: api.OperationRequest{
				Method:   api.OperationRequestMethodDELETE,
				Path:     "/*",
				Policies: &[]api.Policy{},
			},
		},
	}
}

// getDefaultChannels creates default PUB/SUB operations for an API
func (s *APIService) generateDefaultChannels(asyncAPIType *string) []api.Channel {
	if asyncAPIType != nil && *asyncAPIType == constants.APITypeWebSub {
		return []api.Channel{
			{
				Name:        utils.StringPtrIfNotEmpty("Default"),
				Description: utils.StringPtrIfNotEmpty("Default SUB Channel"),
				Request: api.ChannelRequest{
					Method:   api.SUB,
					Name:     "/_default",
					Policies: &[]api.Policy{},
				},
			},
		}
	}
	return []api.Channel{
		{
			Name:        utils.StringPtrIfNotEmpty("Default"),
			Description: utils.StringPtrIfNotEmpty("Default SUB Channel"),
			Request: api.ChannelRequest{
				Method:   api.SUB,
				Name:     "/_default",
				Policies: &[]api.Policy{},
			},
		},
		{
			Name:        utils.StringPtrIfNotEmpty("Default PUB Channel"),
			Description: utils.StringPtrIfNotEmpty("Default PUB Channel"),
			Request: api.ChannelRequest{
				Method:   api.ChannelRequestMethod("PUB"),
				Name:     "/_default",
				Policies: &[]api.Policy{},
			},
		},
	}
}

func (s *APIService) isEmptyUpstream(upstream api.Upstream) bool {
	if !s.isEmptyUpstreamDefinition(upstream.Main) {
		return false
	}
	if upstream.Sandbox != nil && !s.isEmptyUpstreamDefinition(*upstream.Sandbox) {
		return false
	}
	return true
}

func (s *APIService) isEmptyUpstreamDefinition(definition api.UpstreamDefinition) bool {
	if definition.Url != nil && strings.TrimSpace(*definition.Url) != "" {
		return false
	}
	if definition.Ref != nil && strings.TrimSpace(*definition.Ref) != "" {
		return false
	}
	return true
}

func (s *APIService) createRequestToRESTAPI(req *api.CreateRESTAPIRequest, handle string) *api.RESTAPI {
	if req == nil {
		return nil
	}

	// Convert create-request lifecycle to RESTAPI lifecycle enum
	var lifecycle *api.RESTAPILifeCycleStatus
	if req.LifeCycleStatus != nil {
		v := api.RESTAPILifeCycleStatus(*req.LifeCycleStatus)
		lifecycle = &v
	}

	return &api.RESTAPI{
		Channels:          req.Channels,
		Context:           req.Context,
		CreatedBy:         req.CreatedBy,
		Description:       req.Description,
		Id:                utils.StringPtrIfNotEmpty(handle),
		Kind:              req.Kind,
		LifeCycleStatus:   lifecycle,
		DisplayName:       req.DisplayName,
		Operations:        req.Operations,
		Policies:          req.Policies,
		ProjectId:         req.ProjectId,
		SubscriptionPlans: req.SubscriptionPlans,
		Transport:         req.Transport,
		Upstream:          req.Upstream,
		Version:           req.Version,
	}
}

// apiGatewayDetailsToAPIList converts APIGatewayWithDetails models to RESTAPIGatewayListResponse
func apiGatewayDetailsToAPIList(gatewayDetails []*model.APIGatewayWithDetails, orgHandle string) (*api.RESTAPIGatewayListResponse, error) {
	if gatewayDetails == nil {
		return &api.RESTAPIGatewayListResponse{
			Count: 0,
			List:  []api.RESTAPIGatewayResponse{},
			Pagination: api.Pagination{
				Total:  0,
				Offset: 0,
				Limit:  0,
			},
		}, nil
	}

	responses := make([]api.RESTAPIGatewayResponse, 0, len(gatewayDetails))
	for _, gwd := range gatewayDetails {
		response, err := apiGatewayDetailsToAPI(gwd, orgHandle)
		if err != nil {
			return nil, err
		}
		if response != nil {
			responses = append(responses, *response)
		}
	}

	return &api.RESTAPIGatewayListResponse{
		Count: len(responses),
		List:  responses,
		Pagination: api.Pagination{
			Total:  len(responses),
			Offset: 0,
			Limit:  len(responses),
		},
	}, nil
}

// apiGatewayDetailsToAPI converts a single APIGatewayWithDetails model to RESTAPIGatewayResponse
func apiGatewayDetailsToAPI(gwd *model.APIGatewayWithDetails, orgHandle string) (*api.RESTAPIGatewayResponse, error) {
	if gwd == nil {
		return nil, nil
	}

	response := api.RESTAPIGatewayResponse{
		AssociatedAt:      gwd.AssociatedAt,
		CreatedAt:         utils.TimePtrIfNotZero(gwd.CreatedAt),
		Description:       utils.StringPtrIfNotEmpty(gwd.Description),
		DisplayName:       gwd.Name,
		Endpoints:         &gwd.Endpoints,
		FunctionalityType: restAPIGatewayFunctionalityTypePtr(gwd.FunctionalityType),
		Id:                utils.StringPtrIfNotEmpty(gwd.Handle),
		IsActive:          utils.BoolPtr(gwd.IsActive),
		IsCritical:        utils.BoolPtr(gwd.IsCritical),
		IsDeployed:        gwd.IsDeployed,
		OrganizationId:    utils.StringPtrIfNotEmpty(orgHandle),
		Properties:        utils.MapPtrIfNotEmpty(gwd.Properties),
		UpdatedAt:         utils.TimePtrIfNotZero(gwd.UpdatedAt),
	}

	// Add deployment details if deployed
	if gwd.IsDeployed && gwd.DeploymentID != nil && gwd.DeployedAt != nil {
		status := api.RESTAPIDeploymentDetailsStatusAPPROVED
		response.Deployment = &api.RESTAPIDeploymentDetails{
			DeployedAt: *gwd.DeployedAt,
			Status:     status,
		}
	}

	return &response, nil
}

// restAPIGatewayFunctionalityTypePtr converts a string to RESTAPIGatewayResponseFunctionalityType pointer
func restAPIGatewayFunctionalityTypePtr(value string) *api.RESTAPIGatewayResponseFunctionalityType {
	if value == "" {
		return nil
	}
	converted := api.RESTAPIGatewayResponseFunctionalityType(value)
	return &converted
}

// refreshCustomPolicyUsages evaluates gateway_custom_policy_usages for an API.
// 1. Collects all policy (name, version) references across all three levels (API-level, operation-level, channel-level).
// 2. Resolves which ones are custom policies for the org via gateway_custom_policies.
// 3. Diffs against the current usage rows — inserting new ones and deleting removed ones.
func (s *APIService) refreshCustomPolicyUsages(apiUUID, orgUUID string, apiModel *model.API) {
	if s.customPolicyRepo == nil {
		return
	}

	// Step 1: collect all unique (name, version) pairs across all policy levels
	type policyRef struct{ name, version string }
	seen := make(map[policyRef]bool)
	var refs []policyRef

	collect := func(policies []model.Policy) {
		for _, p := range policies {
			ref := policyRef{p.Name, p.Version}
			if !seen[ref] {
				seen[ref] = true
				refs = append(refs, ref)
			}
		}
	}

	// API-level policies
	collect(apiModel.Configuration.Policies)
	// Operation-level policies
	for _, op := range apiModel.Configuration.Operations {
		if op.Request != nil {
			collect(op.Request.Policies)
		}
	}
	// Channel-level policies
	for _, ch := range apiModel.Channels {
		if ch.Request != nil {
			collect(ch.Request.Policies)
		}
	}

	// Step 2: resolve which refs are synced custom policies for this org.
	// Policies are stored with a full semver (e.g. "v1.1.0") but APIs store
	// only the major version (e.g. "v1"). Match by major version, similar to the
	// same logic used in SyncCustomPolicy.
	newSet := make(map[string]bool)
	for _, ref := range refs {
		identifiedSyncedPolicies, err := s.customPolicyRepo.GetCustomPoliciesByName(orgUUID, strings.ToLower(ref.name))
		if err != nil {
			s.slogger.Warn("Failed to lookup custom policy during usage refresh", "name", ref.name, "version", ref.version, "orgUUID", orgUUID, "error", err)
			continue
		}
		parsedPolicyVersion, err := parseVersion(ref.version)
		if err != nil {
			// ref.version is not full semver (e.g. "v1") — try matching by major version prefix
			s.slogger.Debug("Policy version is not full semver, falling back to major version matching", "name", ref.name, "version", ref.version, "error", err)
			refMajor := strings.TrimPrefix(ref.version, "v")
			matched := false
			for _, cp := range identifiedSyncedPolicies {
				cpVer, verErr := parseVersion(cp.Version)
				if verErr != nil {
					s.slogger.Warn("Failed to parse stored custom policy version during usage refresh", "name", cp.Name, "version", cp.Version, "error", verErr)
					continue
				}
				if strconv.Itoa(cpVer.Major) == refMajor {
					newSet[cp.UUID] = true
					matched = true
					break
				}
			}
			// fall back to exact match if no major-version match found
			if !matched {
				for _, cp := range identifiedSyncedPolicies {
					if cp.Version == ref.version {
						newSet[cp.UUID] = true
						break
					}
				}
			}
			continue
		}
		// evaluates parsed policy version
		for _, syncedPolicy := range identifiedSyncedPolicies {
			cpVer, err := parseVersion(syncedPolicy.Version)
			if err != nil {
				s.slogger.Warn("Failed to parse stored custom policy version during usage refresh", "name", syncedPolicy.Name, "version", syncedPolicy.Version, "error", err)
				continue
			}
			if cpVer.Major == parsedPolicyVersion.Major {
				newSet[syncedPolicy.UUID] = true
				break
			}
		}
	}

	// Step 3: fetch current usages from the join table
	currentUUIDs, err := s.customPolicyRepo.GetCustomPolicyUsagesByAPIUUID(apiUUID)
	if err != nil {
		s.slogger.Warn("Failed to fetch custom policy usages", "apiUUID", apiUUID, "error", err)
		return
	}
	currentSet := make(map[string]bool, len(currentUUIDs))
	for _, u := range currentUUIDs {
		currentSet[u] = true
	}

	// Step 4: insert new, delete removed, skip unchanged
	for uuid := range newSet {
		if !currentSet[uuid] {
			if err := s.customPolicyRepo.InsertCustomPolicyUsage(uuid, apiUUID); err != nil {
				s.slogger.Warn("Failed to insert custom policy usage", "policyUUID", uuid, "apiUUID", apiUUID, "error", err)
			}
		}
	}
	for uuid := range currentSet {
		if !newSet[uuid] {
			if err := s.customPolicyRepo.DeleteCustomPolicyUsage(uuid, apiUUID); err != nil {
				s.slogger.Warn("Failed to delete custom policy usage", "policyUUID", uuid, "apiUUID", apiUUID, "error", err)
			}
		}
	}
}
