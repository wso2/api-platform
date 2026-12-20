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

package repository

import (
	"database/sql"

	"github.com/wso2/api-platform/platform-api/internal/model"
	"time"
)

// OrganizationRepository defines the interface for organization data access
type OrganizationRepository interface {
	CreateOrganization(org *model.Organization) error
	GetOrganizationByIdOrHandle(id, handle string) (*model.Organization, error)
	GetOrganizationByUUID(orgId string) (*model.Organization, error)
	GetOrganizationByHandle(handle string) (*model.Organization, error)
	GetOrganizationByIdpOrgRefUUID(idpOrgRefUUID string) (*model.Organization, error)
	UpdateOrganization(org *model.Organization) error
	DeleteOrganization(orgId string) error
	ListOrganizations(limit, offset int) ([]*model.Organization, error)
	CountOrganizations() (int, error)
	ListOrganizationsForUser(userUUID string, limit, offset int) ([]*model.Organization, error)
	CountOrganizationsForUser(userUUID string) (int, error)
}

// ProjectRepository defines the interface for project data access
type ProjectRepository interface {
	CreateProject(project *model.Project) error
	GetProjectByUUID(projectId string) (*model.Project, error)
	GetProjectByUUIDAndOrgID(projectId, orgID string) (*model.Project, error)
	GetProjectByNameAndOrgID(name, orgID string) (*model.Project, error)
	GetProjectByHandleAndOrgID(handle, orgID string) (*model.Project, error)
	GetProjectsByOrganizationID(orgID string) ([]*model.Project, error)
	UpdateProject(project *model.Project) error
	DeleteProject(projectId string) error
	ListProjects(orgID string, opts ListOptions) ([]*model.Project, error)
	CountProjects(orgID, search string) (int, error)
}

type ArtifactRepository interface {
	Create(tx *sql.Tx, artifact *model.Artifact) error
	Delete(tx *sql.Tx, uuid string) error
	Update(tx *sql.Tx, artifact *model.Artifact) error
	Exists(kind, handle, orgUUID string) (bool, error)
	GetByHandle(handle, orgUUID string) (*model.Artifact, error)
	GetByUUID(uuid, orgUUID string) (*model.Artifact, error)
	GetAPIMetadataByHandle(handle, orgUUID string) (*model.APIMetadata, error)
	GetAPIMetadataByHandleAndKind(handle, kind, orgUUID string) (*model.APIMetadata, error)
	GetMetadataByUUIDs(uuids []string, orgUUID string) (map[string]*model.APIMetadata, error)
	CountByKindAndOrg(kind, orgUUID string) (int, error)
	ExistsByUUIDs(uuids []string, orgUUID string) ([]string, error)
}

// ApplicationRepository defines the interface for application data access
type ApplicationRepository interface {
	CreateApplication(app *model.Application) error
	GetApplicationByUUID(appID string) (*model.Application, error)
	GetApplicationByIDOrHandle(appIDOrHandle, orgID string) (*model.Application, error)
	GetAssociationTargetByUUID(targetUUID, orgID string) (*model.Artifact, error)
	GetAssociationTargetByIDOrHandle(targetIDOrHandle, orgID string) (*model.Artifact, error)
	GetAssociationTargetByIDOrHandleAndKind(targetIDOrHandle, kind, orgID string) (*model.Artifact, error)
	GetLLMProxyProjectUUID(artifactUUID, orgID string) (string, error)
	GetApplicationsByProjectID(projectID, orgID string) ([]*model.Application, error)
	GetApplicationsByOrganizationID(orgID string) ([]*model.Application, error)
	GetApplicationsByProjectIDPaginated(projectID, orgID string, opts ListOptions) ([]*model.Application, error)
	GetApplicationsByOrganizationIDPaginated(orgID string, limit, offset int) ([]*model.Application, error)
	CountApplicationsByProjectID(projectID, orgID, search string) (int, error)
	CountApplicationsByOrganizationID(orgID string) (int, error)
	GetApplicationByNameInProject(name, projectID, orgID string) (*model.Application, error)
	CheckApplicationHandleExists(handle, orgID string) (bool, error)
	UpdateApplication(app *model.Application) error
	DeleteApplication(appID, orgID string) error

	GetAPIKeyByNameAndArtifactHandle(keyName, artifactHandle, orgID string) (*model.ApplicationAPIKey, error)
	GetDeployedGatewayIDsByArtifactUUID(artifactUUID, orgID string) ([]string, error)
	ListMappedAPIKeys(applicationUUID string) ([]*model.ApplicationAPIKey, error)
	ListApplicationAssociations(applicationUUID string) ([]*model.ApplicationAssociationTarget, error)
	AddApplicationAPIKeys(applicationUUID string, apiKeyIDs []string) error
	AddApplicationAssociations(applicationUUID string, targetUUIDs []string) error
	GetApplicationsByAPIKeyID(apiKeyID, orgID string) ([]*model.Application, error)
	RemoveApplicationAPIKey(applicationUUID, apiKeyID string) error
	RemoveAPIKeyFromAllApplications(apiKeyID string) error
	RemoveApplicationAssociation(applicationUUID, targetUUID string) error
}

// APIRepository defines the interface for API data operations
type APIRepository interface {
	CreateAPI(api *model.API) error
	GetAPIByUUID(apiUUID, orgUUID string) (*model.API, error)
	GetAPIsByUUIDs(uuids []string, orgUUID string) (map[string]string, error)
	GetAPIMetadataByHandle(handle, orgUUID string) (*model.APIMetadata, error)
	GetAPIsByProjectUUID(projectUUID, orgUUID string) ([]*model.API, error)
	GetAPIsByOrganizationUUID(orgUUID string, projectUUID string) ([]*model.API, error)
	GetAPIsByOrganizationUUIDPaginated(orgUUID, projectUUID string, opts ListOptions) ([]*model.API, error)
	CountAPIsByOrganizationUUID(orgUUID, projectUUID, search string) (int, error)
	GetAPIsByGatewayUUID(gatewayUUID, orgUUID string) ([]*model.API, error)
	UpdateAPI(api *model.API) error
	DeleteAPI(apiUUID, orgUUID string) error

	// API-Gateway association methods
	GetAPIGatewaysWithDetails(apiUUID, orgUUID string) ([]*model.APIGatewayWithDetails, error)

	// Unified API association methods (supports both gateways and dev portals)
	CreateAPIAssociation(association *model.APIAssociation) error
	GetAPIAssociations(apiUUID, associationType, orgUUID string) ([]*model.APIAssociation, error)
	UpdateAPIAssociation(apiUUID, resourceId, associationType, orgUUID, updatedBy string) error

	// API name validation methods
	CheckAPIExistsByHandleInOrganization(handle, orgUUID string) (bool, error)
	CheckAPIExistsByNameAndVersionInOrganization(name, version, orgUUID, excludeHandle string) (bool, error)
	GetAPIVersionsByDisplayName(orgUUID, displayName string) ([]*model.API, error)
}

// DeploymentRepository defines the interface for deployment data operations
type DeploymentRepository interface {
	// Build methods (immutable rendered snapshots, not bound to a gateway)
	CreateBuildWithLimitEnforcement(build *model.Build, hardLimit int) error
	GetBuild(buildID, artifactUUID, orgUUID string) (*model.Build, error)
	GetBuilds(artifactUUID, orgUUID string, limit int) ([]*model.Build, error)
	// Refuses with ErrBuildInUse when a deployment still holds the build
	DeleteBuild(buildID, artifactUUID, orgUUID string) error

	// Deployment artifact methods (immutable deployments)
	// Atomic: count, cleanup if needed, create. A deployment naming a build it runs
	// is refused if that build has been pruned since it was resolved
	CreateWithLimitEnforcement(deployment *model.Deployment, hardLimit int) error
	// Atomic: stores the build this deployment runs alongside the deployment itself,
	// enforcing both the build and the deployment limits. The build is stored under
	// the deployment's own API and organization
	CreateWithBuild(deployment *model.Deployment, build *model.Build, buildHardLimit, hardLimit int) error
	GetWithContent(deploymentID, artifactUUID, orgUUID string) (*model.Deployment, error)
	GetWithState(deploymentID, artifactUUID, orgUUID string) (*model.Deployment, error)
	GetDeploymentsWithState(artifactUUID, orgUUID string, gatewayID *string, status *string, maxPerAPIGW int) ([]*model.Deployment, error)
	Delete(deploymentID, artifactUUID, orgUUID string) error
	GetCurrentByGateway(artifactUUID, gatewayID, orgUUID string) (*model.Deployment, error)

	// Deployment status methods (mutable state tracking)
	SetCurrent(artifactUUID, orgUUID, gatewayID, deploymentID string, status model.DeploymentStatus) (updatedAt time.Time, err error)
	SetCurrentWithDetails(artifactUUID, orgUUID, gatewayID, deploymentID string, status model.DeploymentStatus, statusDesired string, performedAt *time.Time, statusReason string) (updatedAt time.Time, err error)
	GetStatus(artifactUUID, orgUUID, gatewayID string) (deploymentID string, status model.DeploymentStatus, updatedAt *time.Time, err error)
	GetStatusFull(artifactUUID, orgUUID, gatewayID string) (deploymentID string, status model.DeploymentStatus, performedAt *time.Time, statusReason string, err error)
	UpdateStatusWithPerformedAtGuard(artifactUUID, orgUUID, gatewayID string, newStatus model.DeploymentStatus, statusReason string, performedAt time.Time, requireCurrentStatus []model.DeploymentStatus) (rowsAffected int64, err error)
	// FailCurrentDeployment marks the deployment FAILED with statusReason only while it is still the row's current deployment.
	FailCurrentDeployment(artifactUUID, orgUUID, gatewayID, deploymentID, statusReason string) (rowsAffected int64, err error)
	GetStaleTransitionalStatuses(timeout time.Duration) ([]StaleDeploymentStatus, error)
	DeleteStatus(artifactUUID, orgUUID, gatewayID string) error
	GetDeployedGatewayIDs(artifactUUID, orgUUID string) ([]string, error)
	HasActiveDeployment(artifactUUID, orgUUID string) (bool, error)
	GetLatestDeploymentTime(artifactUUID, orgUUID string) (*time.Time, error)
	GetLatestDeploymentRevision(artifactUUID, gatewayUUID, orgUUID string) (string, error)

	// Gateway deployment methods
	GetControlPlaneDeploymentsByGateway(gatewayID, orgUUID string, since *time.Time) ([]*model.DeploymentInfo, error)
	GetDeploymentContentByIDs(deploymentIDs []string, orgUUID string, gatewayUUID string) (map[string]*model.DeploymentContent, error)
	// GetSecretHandlesByGateway returns the distinct secret handles referenced by all
	// artifacts currently deployed on a gateway, sourced from artifact_secret_refs (gateway_id rows).
	GetSecretHandlesByGateway(gatewayID, orgUUID string) ([]string, error)
}

// GatewayRepository defines the interface for gateway data access
type GatewayRepository interface {
	// Gateway operations
	Create(gateway *model.Gateway) error
	GetByUUID(gatewayId string) (*model.Gateway, error)
	GetByOrganizationID(orgID string) ([]*model.Gateway, error)
	GetByHandleAndOrgID(handle, orgID string) (*model.Gateway, error)
	List() ([]*model.Gateway, error)
	ListPaginated(orgID string, opts ListOptions) ([]*model.Gateway, error)
	CountGateways(orgID, search string) (int, error)
	Delete(gatewayID, organizationID string) error
	UpdateGateway(gateway *model.Gateway) error
	UpdateActiveStatus(gatewayId string, isActive bool) error
	MarkActive(gatewayIDs []string) (int64, error)

	// Gateway association checking operations
	HasGatewayDeployments(gatewayID, organizationID string) (bool, error)
	HasGatewayAssociations(gatewayID, organizationID string) (bool, error)
	HasGatewayAssociationsOrDeployments(gatewayID, organizationID string) (bool, error)

	// Token operations
	CreateToken(token *model.GatewayToken) error
	GetActiveTokensByGatewayUUID(gatewayId string) ([]*model.GatewayToken, error)
	GetActiveTokenByHash(tokenHash string) (*model.GatewayToken, error)
	GetTokenByUUID(tokenId string) (*model.GatewayToken, error)
	RevokeToken(tokenId, revokedBy string) error
	CountActiveTokens(gatewayId string) (int, error)

	// Manifest operations
	UpdateGatewayManifest(gatewayID string, manifest []byte) error
	GetGatewayManifest(gatewayID string) ([]byte, error)

	// Version update — persists the version reported by the gateway controller on connect.
	UpdateGatewayVersion(gatewayID, version string) error
}

// SubscriptionPlanRepository defines the interface for subscription plan data operations
type SubscriptionPlanRepository interface {
	Create(plan *model.SubscriptionPlan) error
	GetByID(planID, orgUUID string) (*model.SubscriptionPlan, error)
	GetByIDs(planIDs []string, orgUUID string) (map[string]string, error)
	GetByHandleAndOrg(handle, orgUUID string) (*model.SubscriptionPlan, error)
	// ListByOrganization and CountByOrganization filter by status too, "" for any.
	ListByOrganization(orgUUID string, opts ListOptions, status string) ([]*model.SubscriptionPlan, error)
	CountByOrganization(orgUUID, search, status string) (int, error)
	Update(plan *model.SubscriptionPlan) error
	Delete(planID, orgUUID string) error
	ExistsByHandleAndOrg(handle, orgUUID string) (bool, error)
	// GetByHandles loads each plan whose handle is in handles, keyed by handle,
	// scoped to the organization. A handle absent from the returned map does
	// not exist in the org's catalog. Used by API Publication to validate
	// subscriptionPlanIds (existence and status) and to create missing plans on
	// the API Portal.
	GetByHandles(handles []string, orgUUID string) (map[string]*model.SubscriptionPlan, error)
	// GetHandlesByIDs maps subscription_plan_uuid to handle, for reconstructing
	// a subscriptionPlanIds response from stored mapping rows.
	GetHandlesByIDs(planUUIDs []string, orgUUID string) (map[string]string, error)
	// CreateWithPricing inserts the plan, its conditions and, for a paid plan (pricing not nil), its
	// pricing, in one transaction. The plan is dated with the CreatedAt the caller sets, or now.
	CreateWithPricing(plan *model.SubscriptionPlan, pricing *model.SubscriptionPlanPricing) error
	// GetUsage returns what offers or uses the plan: the REST APIs listing its handle, the
	// publication drafts and live publications offering it, and its subscriptions.
	GetUsage(planUUID, handle, orgUUID string) (*model.SubscriptionPlanUsage, error)
	// DeleteWithReferences deletes the plan and its references, in one transaction: the REST APIs
	// and artifact_subscription_plans that offer it, and the plan on its subscriptions, which are
	// kept. The publication rows that offer it are kept too, with their own copy of the plan. Its
	// limits and pricing go with it. It returns false when the plan does not exist.
	DeleteWithReferences(planUUID, handle, orgUUID string) (bool, error)
	// Deprecate marks the plan deprecated: kept for its subscriptions, closed to changes, new
	// attachments, publications and subscriptions. It returns false when the plan doesn't exist or is
	// already deprecated. sourceChangedAt is set for a deprecation an API Portal sent.
	Deprecate(planUUID, orgUUID, actor string, at time.Time, sourceChangedAt *time.Time) (bool, error)
	// ExistsByNameAndOrg reports whether another plan of the organization (deprecated included) has the name.
	ExistsByNameAndOrg(name, orgUUID, exceptUUID string) (bool, error)
	// SubscribedPlanUUIDsForGateway returns the plans that subscriptions (any status) to the gateway's
	// artifacts are on.
	SubscribedPlanUUIDsForGateway(gatewayUUID, orgUUID string) (map[string]bool, error)
	// GatewaysWithSubscriptionsOnPlan returns the gateways associated with an artifact that has
	// subscriptions (any status) on the plan: the gateways that hold it.
	GatewaysWithSubscriptionsOnPlan(planUUID, orgUUID string) ([]string, error)
}

// PublicationRepository defines the interface for api_publications and its
// satellite tables (api_publication_contents, api_publication_doc_mappings,
// api_publication_plan_mappings): draft rows (IsDraft true) and read-only
// access to live rows (IsDraft false).
type PublicationRepository interface {
	// GetDraft returns the draft row for (artifactUUID, apiPortalUUID, orgUUID),
	// plus the subscription-plan and document selections its mapping tables
	// store, each with its copied handle and name and whether the source row
	// still exists. Returns (nil, nil, nil, nil) when no draft has been saved.
	GetDraft(artifactUUID, apiPortalUUID, orgUUID string) (pub *model.Publication, plans []model.PublicationSelection, docs []model.PublicationSelection, err error)
	// GetPublication is GetDraft's counterpart for the live (IsDraft false)
	// row. Returns (nil, nil, nil, nil) when this API is not published to
	// this portal.
	GetPublication(artifactUUID, apiPortalUUID, orgUUID string) (pub *model.Publication, plans []model.PublicationSelection, docs []model.PublicationSelection, err error)
	// SaveDraftDetails creates the draft row on first save (any artifactUUID +
	// apiPortalUUID pairing with no existing draft), or replaces an existing
	// one in full, together with its plan/document mapping rows (plans / docs —
	// already resolved from handles by the caller, with the copy columns
	// filled). Returns the saved row with its resolved UUID and audit
	// timestamps.
	SaveDraftDetails(pub *model.Publication, plans []model.PublicationSelection, docs []model.PublicationSelection, actor string) (*model.Publication, error)
	// RemovePlansFromDrafts takes the plans (by handle) out of every publication draft of the
	// artifact, on every API Portal, when they are detached from it: a draft offers only the plans
	// attached to its API. The live listings keep them until their next publish.
	RemovePlansFromDrafts(artifactUUID, orgUUID string, planHandles []string) (int64, error)
	// RemovePlansFromDraftsExcept takes every plan but those named by keepHandles out of every publication
	// draft of the artifact, when an API that had no plan list gets one: its drafts could select any plan.
	RemovePlansFromDraftsExcept(artifactUUID, orgUUID string, keepHandles []string) (int64, error)
	// AddPlansToDrafts selects the plans (by handle) in every publication draft of the artifact that
	// doesn't select them yet, when they are newly attached to it. The live listings are left as they are.
	AddPlansToDrafts(artifactUUID, orgUUID, actor string, planHandles []string) (int64, error)
	// PromoteDraftToPublication makes the draft row for (artifactUUID,
	// apiPortalUUID, orgUUID) live. The uuid of whichever row was first
	// published for this pairing is the durable "anchor" identity and never
	// changes again: on a first publish the draft row itself becomes the
	// anchor (flipped in place, same uuid); on a republish the draft's
	// content is merged into the existing anchor row instead, and the draft
	// row is discarded. Returns (nil, false, nil) if no draft exists to
	// promote. replaced reports whether an existing live row was found
	// (republish) versus this being the first publish. draftUpdatedAt is the
	// draft's updated_at as the caller read it before pushing to the portal;
	// a draft saved since then is not promoted (APIPublicationDraftChanged).
	// plans and docs are the selections pushed to the portal, read at
	// snapshotAt: their copy columns are refreshed and their rows re-stamped
	// with snapshotAt on the draft's mapping rows, and any other mapping row is
	// removed, before the rows become the live listing's.
	PromoteDraftToPublication(artifactUUID, apiPortalUUID, orgUUID, actor string, draftUpdatedAt time.Time, snapshotAt time.Time, plans []model.PublicationSelection, docs []model.PublicationSelection) (pub *model.Publication, replaced bool, err error)
	// UnpublishPublication is PromoteDraftToPublication's mirror, called
	// after the portal removal succeeds: if no draft
	// exists for (artifactUUID, apiPortalUUID, orgUUID), the live row (the
	// anchor) is demoted into the draft in place (is_draft=1, status
	// cleared) — same row, same uuid, no content copy. If a draft already
	// exists as its own row, that draft's content is merged into the anchor
	// instead of deleting the anchor and leaving the draft's own row as the
	// survivor — the anchor's uuid stays the durable identity for this
	// pairing either way, and the draft's own row is discarded once merged.
	// found reports whether a live row existed to unpublish; false is the
	// same defensive precondition failure the caller already checked before
	// calling the portal.
	UnpublishPublication(artifactUUID, apiPortalUUID, orgUUID, actor string) (found bool, err error)
	// DeprecatePublication sets the live row's status to DEPRECATED if it is PUBLISHED.
	// found is false when no row matched.
	DeprecatePublication(artifactUUID, apiPortalUUID, orgUUID, actor string) (found bool, err error)
	// GetContent returns one content row (definition/landing page/thumbnail)
	// for a publication row, or nil if none is stored.
	GetContent(publicationUUID string, contentType model.PublicationContentType, orgUUID string) (*model.PublicationContent, error)
	// SaveContent replaces the named content row for publicationUUID and bumps
	// the parent api_publications row's updated_at/updated_by in the same
	// transaction — one timestamp covers all four pieces (details,
	// definition, landing page, thumbnail).
	SaveContent(content *model.PublicationContent, actor string) error
	// ListStatusByArtifact returns every api_publications row (draft and/or
	// live) for artifactUUID across all API Portals, reduced to the portal
	// UUID, tier, status and updated_at the GET /api-publications rollup
	// needs — one query instead of a GetDraft/GetPublication call per
	// portal.
	ListStatusByArtifact(artifactUUID, orgUUID string) ([]*model.PublicationStatusRow, error)
}

// SubscriptionRepository defines the interface for application-level subscription data operations
type SubscriptionRepository interface {
	Create(sub *model.Subscription) error
	GetByID(subscriptionID, orgUUID string) (*model.Subscription, error)
	// ListByFilters returns subscriptions filtered by API and/or application for an organization.
	// If apiUUID is nil, all APIs are considered. If applicationID is nil, all applications are considered.
	ListByFilters(orgUUID string, apiUUID *string, subscriberID *string, applicationID *string, status *string, limit, offset int) ([]*model.Subscription, error)
	// CountByFilters returns the total count of subscriptions matching the same filters as ListByFilters.
	CountByFilters(orgUUID string, apiUUID *string, subscriberID *string, applicationID *string, status *string) (int, error)
	Update(sub *model.Subscription) error
	UpdateToken(subscriptionID, orgUUID, newToken string) error
	Delete(subscriptionID, orgUUID string) error
	ExistsByAPIAndSubscriber(apiUUID, subscriberID, orgUUID string) (bool, error)
	// ListSyncedByAPISubscriberAndApplication returns up to limit of the subscriber's subscriptions to
	// the API that the API Portal webhook created with an empty created_by, newest first, bound to
	// applicationID, or to no application when it is nil or empty.
	ListSyncedByAPISubscriberAndApplication(apiUUID, subscriberID string, applicationID *string, orgUUID string, limit int) ([]*model.Subscription, error)
}

// LLMProviderTemplateRepository defines the interface for LLM provider template persistence
type LLMProviderTemplateRepository interface {
	Create(t *model.LLMProviderTemplate) error
	CreateNewVersion(t *model.LLMProviderTemplate) error
	CreateImportedVersion(t *model.LLMProviderTemplate) (bool, error)
	GetByID(templateID, orgUUID string) (*model.LLMProviderTemplate, error)
	GetByUUID(uuid, orgUUID string) (*model.LLMProviderTemplate, error)
	GetByVersion(templateID, orgUUID, version string) (*model.LLMProviderTemplate, error)
	ListVersions(templateID, orgUUID string, limit, offset int) ([]*model.LLMProviderTemplate, error)
	CountVersions(templateID, orgUUID string) (int, error)
	List(orgUUID string, limit, offset int) ([]*model.LLMProviderTemplate, error)
	Count(orgUUID string) (int, error)
	ListAllVersions(orgUUID string, limit, offset int) ([]*model.LLMProviderTemplate, error)
	CountAllVersions(orgUUID string) (int, error)
	Update(t *model.LLMProviderTemplate) error
	RenameFamily(baseHandle, orgUUID, name string) error
	SetEnabled(templateID, orgUUID, version string, enabled bool) error
	DeleteVersion(templateID, orgUUID, version string) error
	Exists(templateID, orgUUID string) (bool, error)
	GetGroupID(handle, orgUUID string) (string, error)
	ManagedByForHandle(handle, orgUUID string) (string, error)
	ManagedByForGroupID(groupID, orgUUID string) (string, error)
	CountProvidersUsingTemplate(templateID, orgUUID, version string) (int, error)
}

// LLMProviderRepository defines the interface for LLM provider persistence
type LLMProviderRepository interface {
	Create(p *model.LLMProvider) error
	CreateWithCustomPolicyUsages(p *model.LLMProvider, policyUUIDs []string) error
	GetByID(providerID, orgUUID string) (*model.LLMProvider, error)
	List(orgUUID string, limit, offset int) ([]*model.LLMProvider, error)
	Count(orgUUID string) (int, error)
	Update(p *model.LLMProvider) error
	UpdateWithCustomPolicyUsages(p *model.LLMProvider, policyUUIDs []string) error
	Delete(providerID, orgUUID string) error
	Exists(providerID, orgUUID string) (bool, error)
	// EnsureGatewayAssociation creates a gateway association for the provider if one
	// does not already exist and resolves the metadata to use for the deployment.
	EnsureGatewayAssociation(providerUUID, gatewayUUID, orgUUID, createdBy, deployMetadata string, metadataProvided bool) (string, error)
}

// APIKeyRepository defines the interface for API key persistence
type APIKeyRepository interface {
	Create(key *model.APIKey) error
	Update(key *model.APIKey) error
	Revoke(artifactUUID, name, updatedBy string) error
	GetByArtifactAndName(artifactUUID, name string) (*model.APIKey, error)
	ListByArtifact(artifactUUID string) ([]*model.APIKey, error)
	ListByGatewayAndKind(gatewayID, orgID, kind, issuer string) ([]*model.APIKey, error)
	Delete(artifactUUID, name string) error
	// ListAPIKeysByUser lists keys created by username, or every user's keys in the org when
	// allUsers is true (callers must have verified constants.ScopeAPIKeyAllManage first).
	// Errors rather than widening when username is empty and allUsers is false.
	ListAPIKeysByUser(orgUUID, username string, allUsers bool, kinds []string) ([]*model.UserAPIKey, error)
}

// LLMProxyRepository defines the interface for LLM proxy persistence
type LLMProxyRepository interface {
	Create(p *model.LLMProxy) error
	GetByID(proxyID, orgUUID string) (*model.LLMProxy, error)
	List(orgUUID string, limit, offset int) ([]*model.LLMProxy, error)
	ListByProject(orgUUID, projectUUID string, limit, offset int) ([]*model.LLMProxy, error)
	Count(orgUUID string) (int, error)
	CountByProject(orgUUID, projectUUID string) (int, error)
	Update(p *model.LLMProxy) error
	Delete(proxyID, orgUUID string) error
	Exists(proxyID, orgUUID string) (bool, error)
	// EnsureGatewayAssociation creates a gateway association for the proxy if one does
	// not already exist and resolves the metadata to use for the deployment.
	EnsureGatewayAssociation(proxyUUID, gatewayUUID, orgUUID, createdBy, deployMetadata string, metadataProvided bool) (string, error)
}

// APIPortalRepository defines the interface for API Portal persistence.
type APIPortalRepository interface {
	Create(portal *model.APIPortal) error
	GetByUUID(portalID, orgUUID string) (*model.APIPortal, error)
	GetByHandleAndOrgID(handle, orgUUID string) (*model.APIPortal, error)
	ListPaginated(orgUUID string, opts ListOptions) ([]*model.APIPortal, error)
	Count(orgUUID string, search string) (int, error)
	Update(portal *model.APIPortal) error
	Delete(portalID, orgUUID string) error
	Exists(handle, orgUUID string) (bool, error)
	// ListActiveByOrg returns every api_portals row for orgUUID whose status
	// is "active" — used by the API Publication feature's
	// GET /api-publications rollup, which lists only these; a portal still
	// provisioning or failed is absent entirely.
	ListActiveByOrg(orgUUID string) ([]*model.APIPortal, error)
	// UpdateStatus mutates only the status column for one portal; used by
	// the cloud plugin's provisioning poller for pending -> active/failed
	// transitions without touching the whitelisted mutable-metadata fields
	// Update covers.
	// It returns the row's updated_by after the write.
	UpdateStatus(portalID, orgUUID, updatedBy, status string) (string, error)
	// Reopen moves an active or failed portal back to pending, for a change
	// that takes the portal out of service until it completes.
	Reopen(portalID, orgUUID, updatedBy string) (string, error)
	// GetStatusByHandle returns just the status column for one portal.
	GetStatusByHandle(handle, orgUUID string) (string, error)
	// ListStatusesByOrg returns handle -> status for every portal in the org
	// so the plugin's List projection can stamp status per row without an
	// N+1 fanout.
	ListStatusesByOrg(orgUUID string) (map[string]string, error)
	// ListLoginEnvironmentsByOrg returns handle -> loginEnvironment for
	// portals in the org whose metadata blob carries the key. Companion to
	// ListStatusesByOrg so the plugin can hydrate list-view rows without
	// exposing this cloud-plugin-specific field on ApiPortalListItem.
	ListLoginEnvironmentsByOrg(orgUUID string) (map[string]string, error)
	// ListByStatus returns every portal across every org whose status matches.
	// Cross-org by design: the cloud plugin's provisioning poller resumes
	// tracking on startup without an org list.
	ListByStatus(status string) ([]*model.APIPortal, error)
}

// MCPProxyRepository defines the interface for MCP proxy persistence
type MCPProxyRepository interface {
	Create(p *model.MCPProxy) error
	GetByHandle(handle, orgUUID string) (*model.MCPProxy, error)
	GetByUUID(uuid, orgUUID string) (*model.MCPProxy, error)
	List(orgUUID string, limit, offset int) ([]*model.MCPProxy, error)
	ListByProject(orgUUID, projectUUID string) ([]*model.MCPProxy, error)
	Count(orgUUID string) (int, error)
	CountByProject(orgUUID, projectUUID string) (int, error)
	Update(p *model.MCPProxy) error
	Delete(handle, orgUUID string) error
	Exists(handle, orgUUID string) (bool, error)
	EnsureGatewayAssociation(proxyUUID, gatewayUUID, orgUUID, createdBy, deployMetadata string, metadataProvided bool) (string, error)
}

// AgentProxyRepository defines the interface for Agent proxy persistence
type AgentProxyRepository interface {
	Create(p *model.AgentProxy) error
	GetByHandle(handle, orgUUID string) (*model.AgentProxy, error)
	GetByUUID(uuid, orgUUID string) (*model.AgentProxy, error)
	List(orgUUID string, opts AgentProxyListOptions) ([]*model.AgentProxy, error)
	Count(orgUUID string, opts AgentProxyListOptions) (int, error)
	ListByProject(orgUUID, projectUUID string) ([]*model.AgentProxy, error)
	CountByProject(orgUUID, projectUUID string) (int, error)
	Update(p *model.AgentProxy) error
	Delete(handle, orgUUID string) error
	Exists(handle, orgUUID string) (bool, error)
	EnsureGatewayAssociation(proxyUUID, gatewayUUID, orgUUID, createdBy, deployMetadata string, metadataProvided bool) (string, error)
}

// GraphQLAPIRepository defines the interface for GraphQL API persistence.
// GraphQL is a core artifact kind (like RestApi/LlmProvider/LlmProxy/Mcp). No
// cross-service hooks are wired for it yet (unlike APIRepository, which
// plugin.Deps exposes for
// eventgateway to reference), so this interface is declared for the same
// service/repo decoupling and testability every other core kind gets, without
// also adding a plugin.Deps field until a real consumer needs one.
type GraphQLAPIRepository interface {
	Create(a *model.GraphQLAPI) error
	GetByHandle(handle, orgUUID string) (*model.GraphQLAPI, error)
	GetByUUID(uuid, orgUUID string) (*model.GraphQLAPI, error)
	List(orgUUID, projectUUID string, opts ListOptions) ([]*model.GraphQLAPI, error)
	Count(orgUUID string) (int, error)
	CountByProject(orgUUID, projectUUID, search string) (int, error)
	Update(a *model.GraphQLAPI) error
	Delete(handle, orgUUID string) error
	Exists(handle, orgUUID string) (bool, error)
	// ExistsByNameAndVersion reports whether another GraphQL API in the org
	// uses this display name and version; excludeHandle skips that API itself.
	ExistsByNameAndVersion(name, version, orgUUID, excludeHandle string) (bool, error)

	// API-Gateway association methods. These operate on the same
	// artifact_gateway_mappings table as APIRepository's identically-named
	// methods — the table is kind-agnostic (keyed on artifact_uuid), so both
	// interfaces are backed by the same shared repository helpers
	// (createArtifactGatewayAssociation et al. in repository/api.go) rather
	// than duplicated SQL.
	GetAPIGatewaysWithDetails(apiUUID, orgUUID string) ([]*model.APIGatewayWithDetails, error)
	CreateAPIAssociation(association *model.APIAssociation) error
	GetAPIAssociations(apiUUID, associationType, orgUUID string) ([]*model.APIAssociation, error)
	UpdateAPIAssociation(apiUUID, resourceId, associationType, orgUUID, updatedBy string) error
	// EnsureGatewayAssociation creates a gateway association for the API if one
	// does not already exist and resolves the metadata to use for the deployment.
	EnsureGatewayAssociation(apiUUID, gatewayUUID, orgUUID, createdBy, deployMetadata string, metadataProvided bool) (string, error)
}

// WebSubAPIHmacSecretRepository defines the interface for WebSub API HMAC secret persistence
type WebSubAPIHmacSecretRepository interface {
	Create(secret *model.WebSubAPIHmacSecret) error
	GetByArtifactAndName(artifactUUID, name string) (*model.WebSubAPIHmacSecret, error)
	ListByArtifact(artifactUUID string) ([]*model.WebSubAPIHmacSecret, error)
	Update(secret *model.WebSubAPIHmacSecret) error
	Delete(artifactUUID, name string) error
}

// WebSubAPIRepository defines the interface for WebSub API persistence
type WebSubAPIRepository interface {
	Create(api *model.WebSubAPI) error
	GetByHandle(handle, orgUUID string) (*model.WebSubAPI, error)
	GetByUUID(uuid, orgUUID string) (*model.WebSubAPI, error)
	List(orgUUID, projectUUID string, limit, offset int) ([]*model.WebSubAPI, error)
	Count(orgUUID string) (int, error)
	CountByProject(orgUUID, projectUUID string) (int, error)
	Update(api *model.WebSubAPI) error
	Delete(handle, orgUUID string) error
	Exists(handle, orgUUID string) (bool, error)
}

// WebBrokerAPIRepository defines the interface for WebBroker API persistence
type WebBrokerAPIRepository interface {
	Create(api *model.WebBrokerAPI) error
	GetByHandle(handle, orgUUID string) (*model.WebBrokerAPI, error)
	GetByUUID(uuid, orgUUID string) (*model.WebBrokerAPI, error)
	List(orgUUID, projectUUID string, limit, offset int) ([]*model.WebBrokerAPI, error)
	Count(orgUUID string) (int, error)
	CountByProject(orgUUID, projectUUID string) (int, error)
	Update(api *model.WebBrokerAPI) error
	Delete(handle, orgUUID string) error
	Exists(handle, orgUUID string) (bool, error)
}

// SecretRepository defines the interface for secret persistence.
type SecretRepository interface {
	Create(s *model.Secret) error
	GetByHandle(orgID, handle string) (*model.Secret, error)
	List(orgID string, limit, offset int, updatedAfter *time.Time) ([]*model.Secret, error)
	ListByHandles(orgID string, handles []string, updatedAfter *time.Time) ([]*model.Secret, error)
	Count(orgID string) (int, error)
	Update(s *model.Secret) error
	FindRefsAndSoftDelete(orgID, handle, updatedBy string) ([]model.SecretReference, error)
	FindRefs(orgID, handle string) ([]model.SecretReference, error)
	Exists(orgID, handle string) (bool, error)
}

// WebhookSecretRepository persists org-level managed secrets and their
// rotation versions. Version-changing writes serialize on the webhook_secrets_metadata row.
type WebhookSecretRepository interface {
	// Create inserts the secret info and its first version (version 1) atomically.
	Create(info *model.WebhookSecretMetadata, first *model.WebhookSecret) error
	GetMetadata(orgID, handle string) (*model.WebhookSecretMetadata, error)
	ListMetadata(orgID string, limit, offset int) ([]*model.WebhookSecretMetadata, int, error)
	// ListVersions returns every version of a secret, newest first.
	ListVersions(secretUUID string) ([]*model.WebhookSecret, error)
	// AddVersion appends the next version, failing with WebhookSecretVersionLimit
	// when maxVersions versions already exist.
	AddVersion(secretUUID string, maxVersions int, w *model.WebhookSecret) error
	// ListVersionsForOrg returns every version of every secret of the given type in
	// an organization, newest first.
	ListVersionsForOrg(orgID, secretType string) ([]*model.WebhookSecret, error)
	// GetVersionByHash returns the version of an organization's secret of the given type whose
	// secret_hash equals hash, or nil when there is none.
	GetVersionByHash(orgID, secretType, hash string) (*model.WebhookSecret, error)
	// GetVersionOwnerByHash returns the version of a secret of the given type whose secret_hash equals
	// hash, in any organization, with the UUID of the organization that owns it. It returns nil and ""
	// when there is none, and model.ErrWebhookSecretHashAmbiguous when more than one secret has it.
	GetVersionOwnerByHash(secretType, hash string) (*model.WebhookSecret, string, error)
	// DeleteVersion removes one version; the last remaining version is refused.
	DeleteVersion(secretUUID string, version int, actor string) error
	Delete(orgID, handle string) error
}

// ServiceAccountRepository persists service accounts. Every write that
// revokes tokens takes the ledger row too, so both land in one transaction.
type ServiceAccountRepository interface {
	// Create inserts the account and its identity row (uuid = sa.UUID,
	// idp_id = subject) together.
	Create(sa *model.ServiceAccount, subject string) error
	GetByHandle(orgID, handle string) (*model.ServiceAccount, error)
	// GetByClientID is the token endpoint's lookup. Not org-scoped: the caller
	// presents no organization and client_id is globally unique.
	GetByClientID(clientID string) (*model.ServiceAccount, error)
	// List and Count filter by search (name or handle) when it is non-empty.
	List(orgID, search string, limit, offset int) ([]*model.ServiceAccount, error)
	Count(orgID, search string) (int, error)
	// Update writes metadata, roles, status and token version; rev is written
	// too when non-nil. It fails with a conflict unless the row still has
	// prevVersion and prevStatus.
	Update(sa *model.ServiceAccount, prevVersion int64, prevStatus string, rev *model.ServiceAccountRevocation) error
	// UpdateSecret replaces the secret hash and token version and writes rev,
	// unless the row no longer has prevVersion.
	UpdateSecret(sa *model.ServiceAccount, prevVersion int64, rev *model.ServiceAccountRevocation) error
	// Delete removes the account and writes rev, which outlives it, unless the
	// row no longer has prevVersion.
	Delete(orgID, uuid string, prevVersion int64, rev *model.ServiceAccountRevocation) error
	TouchLastUsed(uuid string, at time.Time, ip string) error
	// ForeignReservedIdentities returns sa:-prefixed identities no service
	// account minted.
	ForeignReservedIdentities() ([]string, error)
}

// ServiceAccountRevocationRepository reads and prunes the revocation ledger.
type ServiceAccountRevocationRepository interface {
	// Revoke upserts one account's watermark. A higher min_token_version always
	// wins, so the watermark never moves backwards.
	Revoke(rev *model.ServiceAccountRevocation) error
	// ListActive returns every unexpired watermark.
	ListActive(now time.Time) ([]*model.ServiceAccountRevocation, error)
	// PruneExpired deletes rows no live token could match.
	PruneExpired(now time.Time) (int64, error)
}

// CustomPolicyRepository defines the interface for custom policy persistence
type CustomPolicyRepository interface {
	InsertCustomPolicy(policy *model.CustomPolicy) error
	UpdateCustomPolicy(policy *model.CustomPolicy, oldVersion string) error
	GetCustomPolicyByNameAndVersion(orgUUID, name, version string) (*model.CustomPolicy, error)
	GetCustomPolicyByUUID(orgUUID, policyUUID string) (*model.CustomPolicy, error)
	GetCustomPoliciesByName(orgUUID, name string) ([]*model.CustomPolicy, error)
	ListCustomPolicyByOrganization(orgUUID string) ([]*model.CustomPolicy, error)
	DeleteCustomPolicy(orgUUID, name, version string) error
	CountCustomPolicyUsages(policyUUID string) (int, error)
	// DeleteCustomPolicyIfUnused atomically deletes the policy if unused, purging
	// orphaned usage rows first; returns the number of orphans purged.
	DeleteCustomPolicyIfUnused(orgUUID, policyUUID string) (int, error)
	// Gateway Custom Policy usage tracking methods.
	GetCustomPolicyUsagesByAPIUUID(apiUUID string) ([]string, error)
	InsertCustomPolicyUsage(policyUUID, apiUUID string) error
	DeleteCustomPolicyUsage(policyUUID, apiUUID string) error
}

// DocumentRepository defines the interface for document persistence.
type DocumentRepository interface {
	CreateDocument(doc *model.Document) error
	GetDocument(artifactUUID, handle, orgUUID, docType string) (*model.Document, error)
	ListDocumentsByArtifact(artifactUUID, orgUUID, docType string, limit, offset int) ([]*model.Document, int, error)
	UpsertDocument(doc *model.Document) error
	UpdateApiDocument(doc *model.Document, updateContent bool) error
	DeleteApiDocument(artifactUUID, handle, orgUUID string) error
	DeleteDocument(artifactUUID, handle, orgUUID, docType string) error
	DocumentHandleExistsForArtifact(artifactUUID, handle string) (bool, error)
	DocumentDisplayNameExistsForArtifact(artifactUUID, displayName, excludeHandle string) (bool, error)
	// GetDocumentsByHandles looks up each handle's document (uuid, handle, type, display name,
	// file name; no content) within one artifact. Reserved types (DEFINITION, THUMBNAIL) are never
	// returned; a handle missing from the map is not selectable for this artifact.
	GetDocumentsByHandles(artifactUUID string, handles []string, orgUUID string) (map[string]*model.Document, error)
}

// AuditRepository defines the interface for audit record writes.
type AuditRepository interface {
	Record(action, resourceUUID, resourceType, orgUUID, performedBy string) error
}

// UserIdentityMappingRepository defines the interface for internal-UUID <-> IdP-identity mapping persistence.
type UserIdentityMappingRepository interface {
	GetOrCreateUUID(identity string) (string, error)
	// GetSubByUUID returns the resolved actor identity mapped to uuid, or
	// found=false if uuid has no mapping (a "hanging" UUID).
	GetSubByUUID(uuid string) (identity string, found bool, err error)
	// GetSubsByUUIDs batch-resolves multiple UUIDs to their mapped identity in
	// a single query (avoids N+1 on list endpoints). UUIDs with no mapping are
	// absent from the returned map.
	GetSubsByUUIDs(uuids []string) (map[string]string, error)
	// GetOrCreateUUIDWithDisplayName is GetOrCreateUUID that also stores the
	// user's display name, or refreshes it when a non-empty value differs from
	// the stored one. An empty displayName leaves the row as it is. A failure to
	// save the name alone returns the valid UUID with ErrDisplayNameNotSaved.
	GetOrCreateUUIDWithDisplayName(identity, displayName string) (string, error)
	// GetIdentitiesByUUIDs batch-resolves multiple UUIDs to their idp_id and
	// display name in a single query. UUIDs with no mapping are absent.
	GetIdentitiesByUUIDs(uuids []string) (map[string]UserIdentity, error)
}

// UserOrganizationMappingRepository defines the interface for user<->organization
// membership persistence. Both FKs are declared ON DELETE CASCADE in the
// schema; DeleteByUser/DeleteByOrg additionally perform the same deletes in
// application code, in the same transaction as the parent delete, as
// defense-in-depth for pooled SQLite connections that may not enforce FKs.
type UserOrganizationMappingRepository interface {
	// AddMembership records that userUUID has onboarded to orgUUID. Idempotent:
	// a duplicate (userUUID, orgUUID) pair is a no-op, not an error.
	AddMembership(userUUID, orgUUID string) error
	// DeleteByUser removes all membership rows for userUUID, within tx.
	DeleteByUser(tx *sql.Tx, userUUID string) error
	// DeleteByOrg removes all membership rows for orgUUID, within tx.
	DeleteByOrg(tx *sql.Tx, orgUUID string) error
}

// MeterRepository stores the organization's meters, made here or copied from an API Portal, keyed by
// organization and handle.
type MeterRepository interface {
	// GetByHandle returns the meter, or nil when the organization has no meter with that handle.
	GetByHandle(orgUUID, handle string) (*model.Meter, error)
	// ListByOrganization returns the organization's meters ordered by handle.
	ListByOrganization(orgUUID string) ([]*model.Meter, error)
	// Create stores a new meter; ErrMeterExists when the organization has one with that handle.
	Create(meter *model.Meter) error
	// Upsert creates the meter or replaces the stored meter with the same handle.
	Upsert(meter *model.Meter) error
	// Delete removes the meter; a meter that does not exist is not an error.
	Delete(orgUUID, handle string) error
}

// SubscriptionPlanPricingRepository reads the pricing of paid plans, one per plan. Pricing is stored
// with its plan (SubscriptionPlanRepository.CreateWithPricing) and never changes.
type SubscriptionPlanPricingRepository interface {
	// GetByPlan returns the pricing of the plan, or nil when the plan is free.
	GetByPlan(planUUID, orgUUID string) (*model.SubscriptionPlanPricing, error)
	// ListByOrganization returns the pricing of each of the organization's paid plans.
	ListByOrganization(orgUUID string) ([]*model.SubscriptionPlanPricing, error)
}

// SubscriptionBillingRepository persists the billing state of paid subscriptions.
type SubscriptionBillingRepository interface {
	// Get returns the billing state of the subscription, or nil for a free subscription.
	Get(subscriptionUUID, orgUUID string) (*model.SubscriptionBilling, error)
	// GetMany returns the billing state of each given subscription that has one, by subscription UUID.
	GetMany(subscriptionUUIDs []string, orgUUID string) (map[string]*model.SubscriptionBilling, error)
	// Upsert stores the billing state of a subscription.
	Upsert(billing *model.SubscriptionBilling) error
}
