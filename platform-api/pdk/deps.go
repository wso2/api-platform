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

package pdk

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/config"
)

// Deps gives an external plugin the platform's capabilities as interfaces grouped
// by area, using only public types. It never hands over repositories, DB handles,
// or concrete internal service types — the type system keeps model.* / repository.*
// from leaking out.
//
// Capabilities are added here as external plugins need them. Each interface is
// satisfied by shape by the concrete internal service — the methods listed are
// exactly existing service methods that already speak public types — so exposing
// one is a plain assignment in the server (see StartPlatformAPIServer), with no
// adapter code. The assignment itself is the compile-time contract check: if a
// signature drifts, the server stops building.
type Deps struct {
	Gateways       Gateways
	Projects       Projects
	APIs           APIs
	APIPortals     APIPortals
	WebhookSecrets WebhookSecrets
	Deployments    Deployments
	Organizations  Organizations
	Identity       Identity
	// add more capability groups as external plugins need them
	// (Subscriptions, Applications, LLM, MCP, …)

	Config *config.Server
	Logger *slog.Logger
}

// Gateways exposes CRUD access to the platform's gateways, scoped by organization.
// Every method mirrors an existing GatewayService method verbatim and takes the
// organization id explicitly — handlers MUST pass the org resolved from the
// request context, never one from request input (GO-AUTH-005).
type Gateways interface {
	// RegisterGateway creates a gateway in an organization (Create).
	RegisterGateway(orgID string, id *string, displayName, description string, endpoints []string,
		isCritical bool, functionalityType, version, createdBy string, properties map[string]any) (*api.GatewayResponse, error)

	// GetGateway returns a single gateway by id within an organization (Read).
	GetGateway(gatewayID, orgID string) (*api.GatewayResponse, error)

	// UpdateGateway updates a gateway within an organization (Update).
	UpdateGateway(gatewayID, orgID, updatedBy string, req *api.GatewayResponse) (*api.GatewayResponse, error)

	// DeleteGateway removes a gateway within an organization (Delete).
	DeleteGateway(gatewayID, orgID, deletedBy string) error

	// RotateToken issues a new registration token for a gateway, returning the
	// plain token once; only its hash is stored. A gateway holds at most two
	// active tokens.
	RotateToken(gatewayID, orgID, createdBy string) (*api.TokenRotationResponse, error)

	// ListTokens returns a page of a gateway's active tokens (no token values).
	ListTokens(gatewayID, orgID string, limit, offset int) (*api.GatewayTokenListResponse, error)

	// RevokeToken revokes one of a gateway's tokens.
	RevokeToken(gatewayID, tokenID, orgID, revokedBy string) error
}

// Projects exposes create/read/delete access to the platform's projects, scoped
// by organization. Every method is a ProjectService method, or a thin wrapper over
// one, and takes the organization id explicitly — handlers MUST pass the org
// resolved from the request context, never one from request input (GO-AUTH-005).
type Projects interface {
	// CreateProject creates a project in an organization (Create).
	CreateProject(req *api.CreateProjectRequest, organizationID, actor string) (*api.Project, error)

	// GetProjectByHandle returns a single project by its handle within an
	// organization (Read).
	GetProjectByHandle(handle, orgID string) (*api.Project, error)

	// DeleteProject removes a project within an organization (Delete).
	DeleteProject(handle, orgID, actor string) error

	// ListProjects returns one page of an organization's projects, newest first, with the total (Read).
	ListProjects(organizationID string, limit, offset int) ([]api.Project, int, error)

	// CheckProjectDeletion reports whether DeleteProject would delete the project (Read):
	// nil when it would, otherwise the refusal it would return. An unknown project is
	// ProjectNotFound.
	CheckProjectDeletion(handle, orgID string) error
}

// APIs exposes read-only lookups over the platform's REST APIs, scoped by
// organization. Every method mirrors an existing APIService method verbatim and
// takes the organization id explicitly — callers MUST pass the org resolved from
// the request context, never one from request input (GO-AUTH-005). The parameter
// order differs per method, inherited from those services; normalizing it would
// cost the no-adapter assignment.
type APIs interface {
	// GetAPIVersions returns every REST API sharing displayName in an organization
	// (Read). Org-wide, since (displayName, version) uniqueness is, so versions of
	// one API may sit in different projects.
	GetAPIVersions(orgUUID, displayName string) (*api.RESTAPIVersionListResponse, error)

	// GetAPIByHandle returns a single REST API by its handle within an
	// organization (Read).
	GetAPIByHandle(handle, orgId string) (*api.RESTAPI, error)

	// GetArtifactUUID resolves the internal artifact UUID for a REST API handle
	// (Read). Every REST API route addresses an API by handle, so this is the only
	// way a plugin reaches its UUID.
	GetArtifactUUID(handle, orgUUID string) (string, error)
}

// Identity resolves the user behind a request in the form the platform keeps
// in created_by / updated_by columns, so records a plugin writes name the same
// user the platform's own handlers would.
type Identity interface {
	// InternalUserID returns the internal user id for the request's
	// authenticated user.
	InternalUserID(r *http.Request) (string, error)
	// InternalUserIDFor returns the internal user id for a user known by their
	// IdP id rather than by the request's token, storing the display name when
	// one is given. An empty IdP id returns an empty id.
	InternalUserIDFor(idpID, displayName string) (string, error)
	// DisplayIdentity returns what the platform's own responses show for an
	// internal user id read back from a created_by / updated_by column — the
	// user's display name, else their IdP id — so a plugin returning platform
	// records reports the same user. An empty id is returned as is.
	DisplayIdentity(internalUserID string) (string, error)
}

// APIPortals exposes CRUD on API Portal records, scoped by organization.
// orgID is always the request-context org (GO-AUTH-005), never caller input.
//
// The status-lifecycle methods (CreateAPIPortalWithStatus, GetAPIPortalStatus,
// ListAPIPortalStatuses, UpdateAPIPortalStatus, ListAPIPortalsByStatus) are
// consumed by cloud-plugin callers that own the pending -> active/failed
// provisioning workflow; OSS-native REST handlers do not use them and always
// route through the plain CreateAPIPortal path, which writes status=active.
type APIPortals interface {
	CreateAPIPortal(req *api.CreateApiPortalRequest, orgID, createdBy string) (*api.ApiPortalResponse, error)
	CreateAPIPortalWithStatus(req *api.CreateApiPortalRequest, orgID, createdBy, status string) (*api.ApiPortalResponse, error)
	// CreateAPIPortalWithStatusAndID is CreateAPIPortalWithStatus with the row's
	// UUID chosen by the caller, for a caller that gives the portal it provisions
	// the same id before the row exists. id must be a UUID.
	CreateAPIPortalWithStatusAndID(req *api.CreateApiPortalRequest, orgID, createdBy, status, id string) (*api.ApiPortalResponse, error)
	GetAPIPortal(handle, orgID string) (*api.ApiPortalResponse, error)
	GetAPIPortalStatus(handle, orgID string) (string, error)
	ListAPIPortals(orgID string, limit, offset int, sortBy, sortOrder, search string) (*api.ApiPortalListResponse, error)
	ListAPIPortalLoginEnvironments(orgID string) (map[string]string, error)
	ListAPIPortalStatuses(orgID string) (map[string]string, error)
	ListAPIPortalsByStatus(status string) ([]api.APIPortalIdentity, error)
	UpdateAPIPortal(handle string, req *api.UpdateApiPortalRequest, orgID, updatedBy string) (*api.ApiPortalResponse, error)
	// UpdateAPIPortalStatus moves a pending portal to active or failed. An empty
	// updatedBy keeps the row's updated_by, for transitions no user made.
	UpdateAPIPortalStatus(handle, orgID, updatedBy, status string) error
	// ReopenAPIPortal moves an active or failed portal back to pending for a
	// change that runs in the background; api.ErrAPIPortalPending when one is
	// already in progress.
	ReopenAPIPortal(handle, orgID, updatedBy string) error
	DeleteAPIPortal(handle, orgID, actor string) error
	// AuthHeaderForPortal returns the "SharedKey <raw>" Authorization header for
	// calling the portal's admin API. The shared key is stored encrypted and only
	// core can decrypt it, so plugins that call the portal after Create (once its
	// pod is up) get the header here instead of keeping the plaintext key.
	AuthHeaderForPortal(ctx context.Context, handle, orgID string) (string, error)
}

// WebhookSecrets exposes the managed webhook secret of an API Portal, scoped by
// organization. It runs the same service as the /webhook-secrets REST endpoints,
// so versions, the retention limit and receiver verification behave identically.
type WebhookSecrets interface {
	// IssuePortalSecret issues a new version of the portal's webhook secret and
	// returns its plaintext, creating the secret on first use. At the version
	// limit it fails with a conflict (WEBHOOK_SECRET_VERSION_LIMIT) and deletes
	// nothing: whether the oldest version is still needed is not known here, so
	// an operator frees a slot through the /webhook-secrets endpoints. A frozen
	// (read-only) organization is refused. The plaintext is not retrievable
	// afterwards.
	IssuePortalSecret(ctx context.Context, orgID, portalHandle string) (string, error)
	// DeletePortalSecret removes the portal's webhook secret and all its versions.
	// A secret that does not exist is not an error; a frozen (read-only)
	// organization is refused.
	DeletePortalSecret(ctx context.Context, orgID, portalHandle string) error
}

// Organizations exposes read-only lookups over the platform's organizations.
// Every method mirrors an existing OrganizationService method verbatim; callers
// MUST pass an org id resolved from the request context, never one from request
// input (GO-AUTH-005).
type Organizations interface {
	// GetOrganizationByUUID returns the organization identified by its internal
	// UUID. Used by plugins that hold a JWT-derived org UUID and need the handle
	// (or other registered attributes) without an extra HTTP hop.
	GetOrganizationByUUID(uuid string) (*api.Organization, error)
}

// Deployments exposes build/deploy/read/undeploy access to an API's gateway
// deployments, scoped by organization and addressed by handle. Every method
// mirrors an existing DeploymentService method verbatim and takes the
// organization id explicitly — handlers MUST pass the org resolved from the
// request context, never one from request input (GO-AUTH-005).
//
// A deployment always runs a build: base "current" renders one from the API's
// definition as part of the deploy, and base "build" deploys one prepared earlier,
// named by buildId. That lets a caller fix WHAT will be deployed at a known moment
// — so a deploy cannot silently pick up edits made since — and deploy that same
// snapshot to any number of gateways, or onward to the next environment.
// The artifact kinds Deployments accepts. They are the same values the platform's
// own per-kind paths are split by and the same the artifact row carries, so a
// plugin names a kind rather than guessing a string.
const (
	KindRestAPI     = "RestApi"
	KindMCPProxy    = "Mcp"
	KindLLMProxy    = "LlmProxy"
	KindLLMProvider = "LlmProvider"
	KindGraphQLAPI  = "GraphQLApi"
	KindAgentProxy  = "AgentProxy"
)

type Deployments interface {
	// Every operation names the artifact KIND alongside the handle — the same kinds
	// the platform's own paths are split by ("RestApi", "Mcp", "LlmProxy",
	// "LlmProvider", "GraphQLApi", "AgentProxy"). Handles are unique only WITHIN a kind, so a handle alone could
	// reach an artifact the caller did not name; the kind settles it, and the
	// platform checks that the artifact it resolves really is of that kind.

	// CreateBuildByHandle renders the artifact's current definition into an
	// immutable snapshot without deploying it, so a later deploy can name that
	// snapshot instead of re-rendering whatever the definition has become (Prepare).
	// Description is an optional note recorded with the build; metadata is stored
	// with it and returned uninterpreted. Refused when the artifact is at its build
	// limit and every stored build is in use by a current deployment; redeploying to
	// the same gateway does not run the limit down, since a superseded deployment
	// stops holding its build.
	CreateBuildByHandle(handle, kind, orgID, actor, description string,
		metadata map[string]interface{}) (*api.BuildResponse, error)

	// GetBuildByHandle returns one of an artifact's builds — its id, metadata and
	// when it was prepared, not the rendered artifact itself (Read).
	GetBuildByHandle(handle, kind, buildID, orgID string) (*api.BuildResponse, error)

	// GetBuildsByHandle lists an artifact's builds, newest first (Read).
	GetBuildsByHandle(handle, kind, orgID string, limit int) (*api.BuildListResponse, error)

	// DeleteBuildByHandle removes one of an artifact's builds, and is how room is
	// made once the limit refuses another (Delete). Refused only while the build is
	// on a gateway — DEPLOYED, DEPLOYING or UNDEPLOYING; undeployed, failed and
	// archived deployments all release it, so this reaches the builds automatic
	// cleanup will not take. Those deployments stay redeployable from their own
	// artifact but stop naming a build, so they can no longer be promoted onward —
	// which is why reclaiming them is a request rather than something cleanup
	// decides.
	DeleteBuildByHandle(handle, kind, buildID, orgID, actor string) error

	// DeployByHandle creates a new immutable deployment of an artifact onto one
	// gateway, from a build (Create).
	DeployByHandle(handle, kind string, req *api.DeployRequest, orgID, actor string) (*api.DeploymentResponse, error)

	// GetDeploymentsByHandle lists an artifact's deployments, optionally filtered by
	// gateway handle and status (Read).
	GetDeploymentsByHandle(handle, kind, gatewayID, status, orgID string) (*api.DeploymentListResponse, error)

	// GetDeploymentByHandle returns a single deployment of an artifact, including
	// its persisted metadata (Read).
	GetDeploymentByHandle(handle, kind, deploymentID, orgID string) (*api.DeploymentResponse, error)

	// UndeployDeploymentByHandle undeploys a deployment from its gateway (Delete).
	UndeployDeploymentByHandle(handle, kind, deploymentID, gatewayHandle, orgID, actor string) (*api.DeploymentResponse, error)

	// RestoreDeploymentByHandle puts an UNDEPLOYED or ARCHIVED deployment back on
	// its gateway, serving the artifact it already holds rather than rendering or
	// building anything new (Update). The deployment must not already be DEPLOYED.
	RestoreDeploymentByHandle(handle, kind, deploymentID, gatewayHandle, orgID, actor string) (*api.DeploymentResponse, error)

	// GetArtifactProjectByHandle returns the handle of the project the artifact belongs
	// to, or an empty handle when it belongs to none: an LLM provider never does, and an
	// MCP proxy may not. A plugin that scopes deployments by project checks it before
	// acting, so an artifact is never deployed through another project's pipeline.
	GetArtifactProjectByHandle(handle, kind, orgID string) (string, error)
}
