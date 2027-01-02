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

package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
	"github.com/wso2/api-platform/platform-api/internal/utils"
)

// GraphQLAPIService handles business logic for GraphQL API operations.
// GraphQL is a core artifact kind (like RestApi/LlmProvider/LlmProxy/Mcp)
type GraphQLAPIService struct {
	repo                 repository.GraphQLAPIRepository
	projectRepo          repository.ProjectRepository
	auditRepo            repository.AuditRepository
	deploymentRepo       repository.DeploymentRepository
	gatewayRepo          repository.GatewayRepository
	orgRepo              repository.OrganizationRepository
	gatewayEventsService *GatewayEventsService
	identity             *IdentityService
	secretService        *SecretService
	subscriptionPlanRepo repository.SubscriptionPlanRepository
	slogger              *slog.Logger
	maxSDLFetchBytes     int64
	// draftPlans keeps the API's publication drafts in step with its plans; nil leaves the drafts.
	draftPlans draftPlanSync
}

// SetDraftPlanSync sets what keeps a GraphQL API's publication drafts in step with the plans attached to
// it (the publication repository): a detached plan leaves them, a newly attached one starts selected in a first draft.
func (s *GraphQLAPIService) SetDraftPlanSync(sync draftPlanSync) {
	s.draftPlans = sync
}

// NewGraphQLAPIService creates a new GraphQLAPIService instance.
func NewGraphQLAPIService(
	repo repository.GraphQLAPIRepository,
	projectRepo repository.ProjectRepository,
	auditRepo repository.AuditRepository,
	deploymentRepo repository.DeploymentRepository,
	gatewayRepo repository.GatewayRepository,
	orgRepo repository.OrganizationRepository,
	gatewayEventsService *GatewayEventsService,
	identity *IdentityService,
	slogger *slog.Logger,
) *GraphQLAPIService {
	return &GraphQLAPIService{
		repo:                 repo,
		projectRepo:          projectRepo,
		auditRepo:            auditRepo,
		deploymentRepo:       deploymentRepo,
		gatewayRepo:          gatewayRepo,
		orgRepo:              orgRepo,
		gatewayEventsService: gatewayEventsService,
		identity:             identity,
		slogger:              slogger,
	}
}

// SetSubscriptionPlanRepo injects the plan catalog, used to store each attached plan with its name
// and to report on a read whether it changed since (see stampAttachedPlans).
func (s *GraphQLAPIService) SetSubscriptionPlanRepo(repo repository.SubscriptionPlanRepository) {
	s.subscriptionPlanRepo = repo
}

// SetSecretService injects the SecretService used to validate
// {{ secret "..." }} placeholders on Create/Update — GraphQL's
// upstream.auth/policy params can embed the same placeholders REST's can,
// so this is wired the same way APIService.SetSecretService is. Called
// after both services are constructed to avoid a circular dependency.
func (s *GraphQLAPIService) SetSecretService(ss *SecretService) {
	s.secretService = ss
}

// SetMaxSDLFetchBytes sets the byte ceiling applied when fetching an SDL
// document from sdlUrl — reuses cfg.Server.OpenAPISpecMaxFetchBytes, the same
// generic external-document-fetch limit already used for LLM provider
// templates' openapiSpecUrl, rather than introducing a GraphQL-only config
// key for what is the same kind of bounded fetch. Zero/unset falls back to
// FetchOpenAPISpecFromURL's own built-in default.
func (s *GraphQLAPIService) SetMaxSDLFetchBytes(n int64) {
	s.maxSDLFetchBytes = n
}

// toGraphQLAPI converts m via mapGraphQLAPIModelToAPI, resolves its stored
// project UUID back to the project's handle for the response's projectId
// field (mirrors internal/service/api.go's modelToRESTAPI), and resolves its
// createdBy/updatedBy UUIDs to their raw external identity.
func (s *GraphQLAPIService) toGraphQLAPI(m *model.GraphQLAPI) (*api.GraphQLAPI, error) {
	resp := mapGraphQLAPIModelToAPI(m)
	if resp == nil {
		return nil, nil
	}
	if err := annotatePlanRefs(s.subscriptionPlanRepo, resp.SubscriptionPlans, m.Configuration.SubscriptionPlans, m.OrganizationID); err != nil {
		return nil, err
	}
	if s.projectRepo != nil {
		project, err := s.projectRepo.GetProjectByUUID(resp.ProjectId)
		if err != nil {
			return nil, err
		}
		if project != nil {
			resp.ProjectId = project.Handle
		}
	}
	if err := s.identity.ResolveIdentityField(&resp.CreatedBy); err != nil {
		return nil, err
	}
	if err := s.identity.ResolveIdentityField(&resp.UpdatedBy); err != nil {
		return nil, err
	}
	return resp, nil
}

// toGraphQLAPIDetail is toGraphQLAPI's counterpart for the sdl-less detail
// response (GET /graphql-apis/{graphqlApiId}) — same project-handle and
// identity resolution, built from mapGraphQLAPIModelToDetail instead.
func (s *GraphQLAPIService) toGraphQLAPIDetail(m *model.GraphQLAPI) (*api.GraphQLAPIDetail, error) {
	resp := mapGraphQLAPIModelToDetail(m)
	if resp == nil {
		return nil, nil
	}
	if err := annotatePlanRefs(s.subscriptionPlanRepo, resp.SubscriptionPlans, m.Configuration.SubscriptionPlans, m.OrganizationID); err != nil {
		return nil, err
	}
	if s.projectRepo != nil {
		project, err := s.projectRepo.GetProjectByUUID(resp.ProjectId)
		if err != nil {
			return nil, err
		}
		if project != nil {
			resp.ProjectId = project.Handle
		}
	}
	if err := s.identity.ResolveIdentityField(&resp.CreatedBy); err != nil {
		return nil, err
	}
	if err := s.identity.ResolveIdentityField(&resp.UpdatedBy); err != nil {
		return nil, err
	}
	return resp, nil
}

// suppliedGraphQLContext reports the context a caller supplied, or "" when the caller supplied
// none. A blank value — nil, empty, or whitespace-only — is an omission rather than a context:
// the documented contract derives the default for a blank context, so it must not reach the
// format check below as if it were a malformed path.
func suppliedGraphQLContext(context *string) string {
	if context == nil {
		return ""
	}
	if strings.TrimSpace(*context) == "" {
		return ""
	}
	return *context
}

// maxGraphQLContextLength is the longest context the gateway-controller deploys.
const maxGraphQLContextLength = 200

// validateSuppliedGraphQLContext applies the rules the gateway-controller applies to a context
// at deploy time (config.APIValidator.ValidateContext): a leading slash, no trailing slash
// except on the root context, and at most 200 characters. An omitted context is not checked.
func validateSuppliedGraphQLContext(context *string) error {
	supplied := suppliedGraphQLContext(context)
	if supplied == "" {
		return nil
	}
	if !strings.HasPrefix(supplied, "/") ||
		(strings.HasSuffix(supplied, "/") && supplied != "/") ||
		len(supplied) > maxGraphQLContextLength {
		return apperror.ValidationFailed.New("Invalid API context format.")
	}
	return nil
}

// defaultGraphQLContext derives the routing context a GraphQL API gets when
// the caller doesn't supply one on create/update. Unlike REST, a GraphQL API
// serves every operation from a single path a client discovers via
// introspection, so a meaningful default can always be derived from the
// handle/version rather than forcing every caller to spell one out — mirrors
// the create wizard's own default (`toContext` in
// GraphqlConfigureForm.tsx) so a caller who leaves the field blank gets the
// same path the UI would already show them.
func defaultGraphQLContext(handle, version string) string {
	segments := []string{handle}
	if version != "" {
		segments = append(segments, versionPathSegment(version))
	}
	segments = append(segments, "graphql")
	return "/" + strings.Join(segments, "/")
}

// versionPathSegment prefixes a version with "v" unless it already carries
// one — mirrors the frontend's versionLabel (src/utils/versionLabel.ts).
func versionPathSegment(version string) string {
	if version != "" && (version[0] == 'v' || version[0] == 'V') {
		return version
	}
	return "v" + version
}

// Create creates a new GraphQL API. Supply either req.Sdl directly or
// req.Upstream.Main.Url — exactly one schema-resolution path runs.
func (s *GraphQLAPIService) Create(orgUUID, createdBy string, req *api.CreateGraphQLAPIRequest) (*api.GraphQLAPI, error) {
	if req == nil {
		return nil, apperror.ValidationFailed.New("A request body is required.")
	}
	if req.DisplayName == "" || req.Version == "" {
		return nil, apperror.ValidationFailed.New("The displayName and version fields are required.")
	}
	if req.ProjectId == "" {
		return nil, apperror.ValidationFailed.New("The projectId field is required.")
	}

	// A supplied context has to be one the gateway can serve: the controller compiles it into
	// the route regex "^" + QuoteMeta(context) + "/?$", and every request path starts with
	// "/". A context without a leading slash produces a route that can never match, and
	// nothing later reports it — the create succeeds, the deploy succeeds, and the API is
	// unreachable. The REST side refuses the same string, so a GraphQL API must not be the way
	// in for it. An omitted context keeps the documented default (see defaultGraphQLContext).
	if err := validateSuppliedGraphQLContext(req.Context); err != nil {
		return nil, err
	}

	// Validate {{ secret "..." }} placeholders anywhere in the request — the
	// gateway-controller's template engine resolves placeholders generically
	// across the whole artifact (upstream auth and policies alike), so
	// validation must cover the same surface as REST's CreateAPI does.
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
	// (see CheckRequestURLs).
	if err := CheckRequestURLs(context.Background(), orgUUID, req); err != nil {
		return nil, err
	}

	// Resolve the project by handle (req.ProjectId is actually the project's
	// user-facing handle, e.g. "default-project", not its internal UUID —
	// mirrors internal/service/api.go's CreateAPI). GO-AUTH-005: org scoping
	// is enforced here, never trusted from the request.
	projectUUID := req.ProjectId
	if s.projectRepo != nil {
		project, err := s.projectRepo.GetProjectByHandleAndOrgID(req.ProjectId, orgUUID)
		if err != nil {
			return nil, fmt.Errorf("failed to validate project: %w", err)
		}
		if project == nil || project.OrganizationID != orgUUID {
			return nil, apperror.ProjectRefNotFound.New()
		}
		projectUUID = project.ID
	}

	// Handle (user-facing identifier): use the supplied one, or generate from
	// displayName with collision detection (mirrors internal/service/api.go's
	// CreateAPI).
	var handle string
	if req.Id != nil && *req.Id != "" {
		handle = *req.Id
	} else {
		generated, err := utils.GenerateHandle(req.DisplayName, s.handleExistsCheck(orgUUID))
		if err != nil {
			s.slogger.Error("Failed to generate GraphQL API handle", "apiName", req.DisplayName, "error", err)
			return nil, err
		}
		handle = generated
	}

	exists, err := s.repo.Exists(handle, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to check GraphQL API exists: %w", err)
	}
	if exists {
		return nil, apperror.GraphQLAPIExists.New(graphQLAPIIDExistsMessage)
	}
	if err := s.ensureNameVersionAvailable(req.DisplayName, req.Version, orgUUID, ""); err != nil {
		return nil, err
	}

	upstream := mapUpstreamAPIToModel(req.Upstream)
	var schemaSource string
	if req.SchemaSource != nil {
		schemaSource = string(*req.SchemaSource)
	}
	// A blank schemaSource is not defaulted here — resolveSchema infers it
	// from which of sdl/sdlUrl is populated, for backward compatibility with
	// a caller that predates this field.
	resolution, err := s.resolveSchema(schemaSource, utils.ValueOrEmpty(req.Sdl), utils.ValueOrEmpty(req.SdlUrl), upstream)
	if err != nil {
		return nil, err
	}
	// resolution.Resolved false is not an error on create in general — there
	// is no previous schema to fall back to, so a network-layer failure
	// (unreachable sdlUrl, introspection failing) just means the new API's
	// sdl/introspectionMode start out empty (see resolveSchema). The one
	// exception: SDLErrors is only ever populated for text the caller
	// effectively authored (inline/file always, url once its own fetch
	// succeeded — see SDLErrors' doc comment) — silently creating a
	// schema-less API from a typo in that text with no signal beyond a
	// server-side WARN is worse than a 400 telling them exactly what's wrong
	// with the text they just supplied.
	if !resolution.Resolved && len(resolution.SDLErrors) > 0 {
		return nil, apperror.ValidationFailed.New("The supplied GraphQL SDL could not be parsed.").
			WithDetails(map[string]any{"sdlErrors": resolution.SDLErrors})
	}

	// Each plan must exist in the organization and be ACTIVE, as for REST APIs and MCP proxies.
	if err := validateSubscriptionPlanRefs(s.subscriptionPlanRepo, req.SubscriptionPlans, orgUUID, nil); err != nil {
		return nil, err
	}
	subscriptionPlans, err := stampAttachedPlans(s.subscriptionPlanRepo, utils.PlanRefsToModel(req.SubscriptionPlans), orgUUID, time.Now())
	if err != nil {
		return nil, fmt.Errorf("failed to look up the subscription plans: %w", err)
	}

	apiContext := suppliedGraphQLContext(req.Context)
	if apiContext == "" {
		apiContext = defaultGraphQLContext(handle, req.Version)
	}
	m := &model.GraphQLAPI{
		Handle:         handle,
		OrganizationID: orgUUID,
		ProjectID:      projectUUID,
		Name:           req.DisplayName,
		Description:    utils.ValueOrEmpty(req.Description),
		CreatedBy:      createdBy,
		UpdatedBy:      createdBy,
		Version:        req.Version,
		Configuration: model.GraphQLAPIConfig{
			Name:              req.DisplayName,
			Version:           req.Version,
			Context:           &apiContext,
			SDL:               resolution.SDL,
			IntrospectionMode: resolution.IntrospectionMode,
			SchemaSource:      resolution.SchemaSource,
			Upstream:          *upstream,
			Policies:          mapMCPPoliciesAPIToModel(req.Policies),
			SubscriptionPlans: subscriptionPlans,
		},
		Origin: constants.OriginCP,
	}

	if err := s.repo.Create(m); err != nil {
		if isSQLiteUniqueConstraint(err) {
			return nil, apperror.GraphQLAPIExists.Wrap(err, graphQLAPIIDExistsMessage)
		}
		return nil, fmt.Errorf("failed to create GraphQL API: %w", err)
	}

	logAttachedPlanChanges(s.slogger, orgUUID, m.ID, "graphql", createdBy, nil, subscriptionPlans)

	if s.auditRepo != nil {
		_ = s.auditRepo.Record("CREATE", m.ID, "graphql_api", orgUUID, createdBy)
	}
	return s.Get(orgUUID, handle)
}

// ValidateSchema is the non-mutating dry-run counterpart to resolveSchema,
// backing POST /graphql-apis/validate-schema. It shares the exact same
// structural-vs-best-effort semantics Create/Update use (see resolveSchema's
// doc comment) but never persists anything and takes no org/handle — there
// is nothing org-scoped to check here, only the caller-supplied
// schema-source fields themselves.
func (s *GraphQLAPIService) ValidateSchema(req api.ValidateGraphQLSchemaRequest) (graphQLSchemaResolution, error) {
	var schemaSource string
	if req.SchemaSource != nil {
		schemaSource = string(*req.SchemaSource)
	}
	var upstream *model.UpstreamConfig
	if req.Upstream != nil {
		upstream = mapUpstreamAPIToModel(*req.Upstream)
	}
	return s.resolveSchema(schemaSource, utils.ValueOrEmpty(req.Sdl), utils.ValueOrEmpty(req.SdlUrl), upstream)
}

// graphQLSchemaResolution is resolveSchema's outcome. Resolved is false when
// the declared schemaSource was structurally valid but the actual content
// couldn't be turned into a usable schema (bad SDL text, an unreachable
// sdlUrl, introspection failing) — that is never an error (see resolveSchema).
type graphQLSchemaResolution struct {
	SDL               string
	IntrospectionMode string
	// SchemaSource is the effective schemaSource this resolution ran under —
	// the request's own declared value, or the inferred one when the request
	// left it blank (see the inference block below). Set on every return path
	// past inference, including a Resolved=false one: Create persists it
	// unconditionally (the caller's declared intent still matters even when
	// this attempt didn't produce usable SDL), while Update only adopts it
	// when Resolved is true, falling back to the existing stored value
	// otherwise — mirroring how it already treats SDL/IntrospectionMode.
	SchemaSource string
	Resolved     bool
	// SDLErrors is set when resolution failed on SDL text the caller
	// effectively authored: schemaSource inline/file always, and url once its
	// fetch itself succeeded. Never set for a url fetch failure or an
	// introspection failure — those describe a network outcome, not the
	// caller's own text (see validateGraphQLSDL's doc comment for why that
	// split matters).
	SDLErrors []api.GraphQLSdlValidationIssue
}

// resolveSchema validates the request's declared schemaSource against which
// of sdl/sdlUrl/upstream.main.url was actually supplied, then attempts to
// resolve the schema that way. It returns two independent kinds of outcome:
//
//   - A non-nil error means the request itself is structurally inconsistent
//     with its declared schemaSource — a field not matching it was supplied
//     (or more than one was), the field/part its value requires is missing,
//     or introspection was declared against an upstream.main.ref (which has
//     no URL to introspect). These are request-shape problems the caller can
//     fix by changing what they sent, reported via the "%s"-templated
//     ValidationFailed catalog entry (400) with a specific, actionable
//     message — same as the pre-existing sdl/sdlUrl mutual-exclusivity check
//     this replaces. This is deliberately not GraphQLAPISchemaResolveFailed:
//     that entry's message is a fixed sterile string with no format verb, by
//     design (error-handling.md — never reveal which resolution-quality
//     reason applied), so passing it a specific reason for a *structural*
//     mismatch would either be silently dropped or (worse) surface as a
//     literal Go fmt "%!(EXTRA ...)" artifact — a structural problem is safe
//     to explain to the caller precisely because it's about their own
//     request shape, not about the upstream/parser internals that entry
//     exists to hide.
//   - A nil error with Resolved=false means the request was well-formed but
//     resolving the schema didn't actually work this time (invalid SDL text,
//     an unreachable sdlUrl, introspection failing/disabled). This never
//     blocks the request — see the doc comments on Create and Update for how
//     each handles it.
//   - DESTINATION_NOT_ALLOWED (naming sdlUrl or upstream.main.url) means
//     server.network_security.access_control refused the fetch. That blocks the
//     request: the destination is the caller's to change, not a passing failure.
func (s *GraphQLAPIService) resolveSchema(schemaSource, suppliedSDL, sdlURL string, upstream *model.UpstreamConfig) (graphQLSchemaResolution, error) {
	schemaSource = strings.TrimSpace(schemaSource)
	suppliedSDL = strings.TrimSpace(suppliedSDL)
	sdlURL = strings.TrimSpace(sdlURL)

	// A caller that doesn't set schemaSource at all predates the field (or
	// simply doesn't need to be explicit); infer it from whichever field is
	// actually populated, the same way this resolved before schemaSource
	// existed. Defaulting unconditionally to "introspection" here would
	// reject that caller's own sdl/sdlUrl as an "introspection but sdl was
	// also provided" structural error — a real caller sending exactly what
	// they always sent. Only when schemaSource is explicitly set does an
	// unmatched field become a structural error (see below) — that's the
	// whole reason to set it explicitly, and inferring around a stated intent
	// would defeat it.
	if schemaSource == "" {
		switch {
		case suppliedSDL != "":
			schemaSource = string(api.GraphQLAPISchemaSourceInline)
		case sdlURL != "":
			schemaSource = string(api.GraphQLAPISchemaSourceUrl)
		default:
			schemaSource = string(api.GraphQLAPISchemaSourceIntrospection)
		}
	}

	// Structural validation: exactly the field(s) matching the declared
	// schemaSource may be populated — a mismatch is a request-shape problem,
	// reported immediately rather than silently falling through to whatever
	// happens to be non-empty.
	switch schemaSource {
	case string(api.GraphQLAPISchemaSourceInline):
		if sdlURL != "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'inline' but sdlUrl was also provided.")
		}
		if suppliedSDL == "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'inline' but no sdl was provided.")
		}
	case string(api.GraphQLAPISchemaSourceUrl):
		if suppliedSDL != "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'url' but sdl was also provided.")
		}
		if sdlURL == "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'url' but no sdlUrl was provided.")
		}
	case string(api.GraphQLAPISchemaSourceFile):
		// The handler copies an uploaded sdlFile's content into suppliedSDL —
		// from here a file is just inline text; only the structural
		// expectation (no sdlUrl) differs from schemaSource "inline".
		if sdlURL != "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'file' but sdlUrl was also provided.")
		}
		if suppliedSDL == "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'file' but no sdlFile was uploaded.")
		}
	case string(api.GraphQLAPISchemaSourceIntrospection):
		if suppliedSDL != "" || sdlURL != "" {
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'introspection' but sdl/sdlUrl was also provided.")
		}
		if upstream == nil || upstream.Main == nil || strings.TrimSpace(upstream.Main.URL) == "" {
			if upstream != nil && upstream.Main != nil && strings.TrimSpace(upstream.Main.Ref) != "" {
				return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'introspection' but upstream.main is a ref, not a literal url — introspection has nothing to call.")
			}
			return graphQLSchemaResolution{}, apperror.ValidationFailed.New("schemaSource is 'introspection' but upstream.main.url is not set.")
		}
	default:
		return graphQLSchemaResolution{}, apperror.ValidationFailed.New(fmt.Sprintf("Invalid schemaSource %q — must be one of inline, url, file, introspection.", schemaSource))
	}

	// Resolution: best-effort from here — a failure never returns an error,
	// it just means Resolved is false.
	switch schemaSource {
	case string(api.GraphQLAPISchemaSourceInline), string(api.GraphQLAPISchemaSourceFile):
		// `.json` is an accepted extension for this source (an introspection
		// result, not hand-written SDL) — detect and convert it before
		// falling through to SDL validation, which would otherwise always
		// fail on it. Not recognizably that shape (including genuine SDL
		// text) falls through unchanged.
		effectiveSDL := suppliedSDL
		if converted, ok := tryConvertIntrospectionJSONToSDL(suppliedSDL); ok {
			effectiveSDL = converted
		}
		if issues := validateGraphQLSDL(effectiveSDL); len(issues) > 0 {
			s.slogger.Warn("Supplied GraphQL SDL failed validation", "schemaSource", schemaSource, "issues", issues)
			return graphQLSchemaResolution{SchemaSource: schemaSource, SDLErrors: issues}, nil
		}
		return graphQLSchemaResolution{SDL: effectiveSDL, IntrospectionMode: "SDL", SchemaSource: schemaSource, Resolved: true}, nil
	case string(api.GraphQLAPISchemaSourceUrl):
		fetched, err := utils.FetchDocumentFromURL(context.Background(), sdlURL, s.maxSDLFetchBytes, "GraphQL SDL")
		if err != nil {
			if refused := refusedSchemaDestination(err, "sdlUrl"); refused != nil {
				return graphQLSchemaResolution{}, refused
			}
			s.slogger.Warn("Failed to fetch GraphQL SDL from sdlUrl", "error", err)
			return graphQLSchemaResolution{SchemaSource: schemaSource}, nil
		}
		fetched = strings.TrimSpace(fetched)
		// The fetch itself succeeded — this is a parse failure on the text it
		// returned, exactly as safe to detail as inline/file (see SDLErrors'
		// doc comment); only the fetch failure above stays sterile.
		if issues := validateGraphQLSDL(fetched); len(issues) > 0 {
			s.slogger.Warn("Fetched GraphQL SDL failed validation", "issues", issues)
			return graphQLSchemaResolution{SchemaSource: schemaSource, SDLErrors: issues}, nil
		}
		return graphQLSchemaResolution{SDL: fetched, IntrospectionMode: "SDL", SchemaSource: schemaSource, Resolved: true}, nil
	default: // introspection
		derived, err := fetchAndConvertGraphQLSchema(upstream.Main.URL)
		if err != nil {
			if refused := refusedSchemaDestination(err, "upstream.main.url"); refused != nil {
				return graphQLSchemaResolution{}, refused
			}
			s.slogger.Warn("GraphQL introspection failed", "error", err)
			return graphQLSchemaResolution{SchemaSource: schemaSource}, nil
		}
		return graphQLSchemaResolution{SDL: derived, IntrospectionMode: "ENDPOINT", SchemaSource: schemaSource, Resolved: true}, nil
	}
}

// refusedSchemaDestination returns the request's error when a schema fetch failed
// because network access control refused its destination, naming field, and nil
// for any other failure. A refusal is the caller's to correct, as on every other
// URL platform-api fetches, so it is not folded into the best-effort "could not
// resolve" outcome an unreachable or misbehaving source gets. The check also
// covers what the request-time check cannot see: a hostname refused only once it
// resolves, and a refused redirect hop.
func refusedSchemaDestination(err error, field string) error {
	var appErr *apperror.Error
	if !apperror.DestinationNotAllowed.Is(err) || !errors.As(err, &appErr) {
		return nil
	}
	return appErr.WithFieldErrors([]apperror.FieldError{{Field: field, Message: refusedFieldMessage}})
}

// GraphQLAPIExists messages, one per conflict — worded like REST's
// RESTAPIExists equivalents.
const (
	graphQLAPIIDExistsMessage          = "A GraphQL API with this ID already exists."
	graphQLAPINameVersionExistsMessage = "A GraphQL API with the same name and version already exists in the organization."
)

// ensureNameVersionAvailable rejects a display name + version pair another
// GraphQL API in the organization already uses — the same rule
// validateCreateAPIRequest/validateUpdateAPIRequest apply to REST APIs, and the
// gateway enforces at deploy time. excludeHandle skips the API being updated.
func (s *GraphQLAPIService) ensureNameVersionAvailable(name, version, orgUUID, excludeHandle string) error {
	exists, err := s.repo.ExistsByNameAndVersion(name, version, orgUUID, excludeHandle)
	if err != nil {
		return fmt.Errorf("failed to check GraphQL API name and version: %w", err)
	}
	if exists {
		return apperror.GraphQLAPIExists.New(graphQLAPINameVersionExistsMessage)
	}
	return nil
}

// handleExistsCheck returns a function that checks if a GraphQL API handle
// exists in the organization, for use with utils.GenerateHandle.
func (s *GraphQLAPIService) handleExistsCheck(orgUUID string) func(string) bool {
	return func(handle string) bool {
		exists, err := s.repo.Exists(handle, orgUUID)
		if err != nil {
			// On error, assume it exists to be safe (triggers a retry with a
			// different suffix rather than risking a collision).
			return true
		}
		return exists
	}
}

// Get retrieves a GraphQL API by its handle.
func (s *GraphQLAPIService) Get(orgUUID, handle string) (*api.GraphQLAPI, error) {
	if handle == "" {
		return nil, apperror.ValidationFailed.New("The GraphQL API id is required.")
	}

	m, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if m == nil {
		return nil, apperror.GraphQLAPINotFound.New()
	}

	return s.toGraphQLAPI(m)
}

// GetDetail is Get's counterpart for GET /graphql-apis/{graphqlApiId}, which
// deliberately omits sdl from its response — see GetSDL to fetch it
// separately.
func (s *GraphQLAPIService) GetDetail(orgUUID, handle string) (*api.GraphQLAPIDetail, error) {
	if handle == "" {
		return nil, apperror.ValidationFailed.New("The GraphQL API id is required.")
	}

	m, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if m == nil {
		return nil, apperror.GraphQLAPINotFound.New()
	}

	return s.toGraphQLAPIDetail(m)
}

// GetSDL retrieves a GraphQL API's resolved SDL text for
// GET /graphql-apis/{graphqlApiId}/sdl — the counterpart to GetDetail
// omitting it.
func (s *GraphQLAPIService) GetSDL(orgUUID, handle string) (string, error) {
	if handle == "" {
		return "", apperror.ValidationFailed.New("The GraphQL API id is required.")
	}

	m, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return "", fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if m == nil {
		return "", apperror.GraphQLAPINotFound.New()
	}

	return m.Configuration.SDL, nil
}

// List retrieves GraphQL APIs for an organization, filtered by project.
func (s *GraphQLAPIService) List(orgUUID, projectHandle string, opts repository.ListOptions) (*api.GraphQLAPIListResponse, error) {
	projectUUID := ""
	// If a project handle is provided, resolve it and validate that it belongs
	// to the organization (mirrors internal/service/api.go's
	// GetAPIsByOrganization) — projectHandle is the caller-facing slug (e.g.
	// "default-project"), never the internal UUID rows are actually keyed on.
	if projectHandle != "" && s.projectRepo != nil {
		project, err := s.projectRepo.GetProjectByHandleAndOrgID(projectHandle, orgUUID)
		if err != nil {
			return nil, err
		}
		if project == nil {
			return nil, apperror.ProjectRefNotFound.New()
		}
		projectUUID = project.ID
	}

	apis, err := s.repo.List(orgUUID, projectUUID, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to list GraphQL APIs: %w", err)
	}

	var totalCount int
	if projectUUID != "" {
		totalCount, err = s.repo.CountByProject(orgUUID, projectUUID, opts.Search)
	} else {
		totalCount, err = s.repo.Count(orgUUID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to count GraphQL APIs: %w", err)
	}

	resp := &api.GraphQLAPIListResponse{
		Count: len(apis),
		Pagination: api.Pagination{
			Limit:  opts.Limit,
			Offset: opts.Offset,
			Total:  totalCount,
		},
	}

	// Resolve each item's stored project UUID back to its handle for display
	// (mirrors REST's modelToRESTAPIUnresolved), caching per unique project
	// UUID since a filtered list page typically shares one project.
	projectHandles := map[string]string{}
	if projectHandle != "" {
		projectHandles[projectUUID] = projectHandle
	}
	resolveProjectHandle := func(uuid string) (string, error) {
		if handle, ok := projectHandles[uuid]; ok {
			return handle, nil
		}
		if s.projectRepo == nil {
			return uuid, nil
		}
		project, err := s.projectRepo.GetProjectByUUID(uuid)
		if err != nil {
			return "", err
		}
		handle := uuid
		if project != nil {
			handle = project.Handle
		}
		projectHandles[uuid] = handle
		return handle, nil
	}

	resp.List = make([]api.GraphQLAPIListItem, 0, len(apis))
	createdByFields := make([]**string, 0, len(apis))
	for _, a := range apis {
		item := mapGraphQLAPIModelToListItem(a)
		if item == nil {
			continue
		}
		if handle, err := resolveProjectHandle(item.ProjectId); err == nil {
			item.ProjectId = handle
		} else {
			return nil, err
		}
		resp.List = append(resp.List, *item)
		createdByFields = append(createdByFields, &resp.List[len(resp.List)-1].CreatedBy)
	}
	if err := s.identity.ResolveIdentityFields(createdByFields); err != nil {
		return nil, err
	}

	return resp, nil
}

// Update updates an existing GraphQL API. The project association is
// immutable via this endpoint (req.ProjectId is not applied) — a PUT never
// moves an artifact to a different project.
func (s *GraphQLAPIService) Update(orgUUID, handle, updatedBy string, req *api.GraphQLAPI) (*api.GraphQLAPI, error) {
	if handle == "" || req == nil {
		return nil, apperror.ValidationFailed.New("The GraphQL API id and a request body are required.")
	}
	if req.DisplayName == "" || req.Version == "" {
		return nil, apperror.ValidationFailed.New("The displayName and version fields are required.")
	}
	// Same rule as Create: a context the gateway cannot serve is refused before it reaches a
	// deployment. An omitted context keeps the documented default (see defaultGraphQLContext).
	if err := validateSuppliedGraphQLContext(req.Context); err != nil {
		return nil, err
	}

	// Validate {{ secret "..." }} placeholders anywhere in the request — see
	// Create for why this covers the whole request, not just upstream.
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
	// (see CheckRequestURLs).
	if err := CheckRequestURLs(context.Background(), orgUUID, req); err != nil {
		return nil, err
	}

	existing, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if existing == nil {
		return nil, apperror.GraphQLAPINotFound.New()
	}
	// DP-originated artifacts are read-only in the control plane.
	if err := ensureOriginMutable(existing.Origin); err != nil {
		return nil, err
	}
	if req.Id != nil && *req.Id != "" && *req.Id != handle {
		return nil, apperror.ValidationFailed.New("The id in the request body must match the path parameter.")
	}
	// An update may change the version as well as the display name, so the pair
	// checked is the requested one.
	if err := s.ensureNameVersionAvailable(req.DisplayName, req.Version, orgUUID, handle); err != nil {
		return nil, err
	}

	// auth.value is redacted on GET, so a read-modify-write that only changes the
	// endpoint URL never has the stored credential to resend — backfill it from the
	// existing (unredacted) model, as the REST API update does, instead of wiping it.
	upstream := mapUpstreamAPIToModel(preserveUpstreamAuthOnAPIUpdate(existing.Configuration.Upstream, req.Upstream))
	var schemaSource string
	if req.SchemaSource != nil {
		schemaSource = string(*req.SchemaSource)
	}
	// A blank schemaSource is not defaulted here — resolveSchema infers it
	// from which of sdl/sdlUrl is populated, for backward compatibility with
	// a caller that predates this field.
	resolution, err := s.resolveSchema(schemaSource, utils.ValueOrEmpty(req.Sdl), utils.ValueOrEmpty(req.SdlUrl), upstream)
	if err != nil {
		return nil, err
	}
	// Unlike Create, a failed resolution on update keeps the previously-stored
	// schema instead of blanking it out — the whole point of best-effort
	// resolution is that a metadata-only edit (or a transient upstream issue)
	// shouldn't destroy a schema that was working before this request. The
	// stored schemaSource follows the same rule: it only changes alongside a
	// successful re-resolution, never left dangling out of sync with SDL.
	sdl, introspectionMode, storedSchemaSource := existing.Configuration.SDL, existing.Configuration.IntrospectionMode, existing.Configuration.SchemaSource
	if resolution.Resolved {
		sdl, introspectionMode, storedSchemaSource = resolution.SDL, resolution.IntrospectionMode, resolution.SchemaSource
	}

	// Each plan must exist in the organization and be ACTIVE, as for REST APIs and MCP proxies.
	if err := validateSubscriptionPlanRefs(s.subscriptionPlanRepo, req.SubscriptionPlans, orgUUID, existing.Configuration.SubscriptionPlans.Handles()); err != nil {
		return nil, err
	}
	subscriptionPlans, err := stampAttachedPlans(s.subscriptionPlanRepo, utils.PlanRefsToModel(req.SubscriptionPlans), orgUUID, time.Now())
	if err != nil {
		return nil, fmt.Errorf("failed to look up the subscription plans: %w", err)
	}

	apiContext := suppliedGraphQLContext(req.Context)
	if apiContext == "" {
		apiContext = defaultGraphQLContext(handle, req.Version)
	}
	existing.Name = req.DisplayName
	existing.Version = req.Version
	existing.Description = utils.ValueOrEmpty(req.Description)
	existing.UpdatedBy = updatedBy
	previousPlans := existing.Configuration.SubscriptionPlans
	existing.Configuration = model.GraphQLAPIConfig{
		Name:              req.DisplayName,
		Version:           req.Version,
		Context:           &apiContext,
		SDL:               sdl,
		IntrospectionMode: introspectionMode,
		SchemaSource:      storedSchemaSource,
		Upstream:          *upstream,
		Policies:          mapMCPPoliciesAPIToModel(req.Policies),
		SubscriptionPlans: subscriptionPlans,
	}

	if err := s.repo.Update(existing); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperror.GraphQLAPINotFound.Wrap(err)
		}
		return nil, fmt.Errorf("failed to update GraphQL API: %w", err)
	}
	logAttachedPlanChanges(s.slogger, orgUUID, existing.ID, "graphql", updatedBy, previousPlans, subscriptionPlans)
	syncDraftsWithAttachedPlans(s.draftPlans, s.slogger, orgUUID, existing.ID, updatedBy, previousPlans, subscriptionPlans)

	if s.auditRepo != nil {
		_ = s.auditRepo.Record("UPDATE", existing.ID, "graphql_api", orgUUID, updatedBy)
	}
	return s.Get(orgUUID, handle)
}

// Delete deletes a GraphQL API by its handle.
func (s *GraphQLAPIService) Delete(orgUUID, handle, deletedBy string) error {
	if handle == "" {
		return apperror.ValidationFailed.New("The GraphQL API id is required.")
	}

	existing, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if existing == nil {
		return apperror.GraphQLAPINotFound.New()
	}
	// DP-originated artifacts may only be deleted once undeployed on all gateways.
	if err := ensureOriginDeletable(s.deploymentRepo, existing.Origin, existing.ID, orgUUID); err != nil {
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
			s.slogger.Warn("Failed to get gateways for GraphQL API deletion", "error", err, "apiUUID", existing.ID)
		} else {
			gateways = gws
		}
	}

	if err := s.repo.Delete(handle, orgUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return apperror.GraphQLAPINotFound.Wrap(err)
		}
		return fmt.Errorf("failed to delete GraphQL API: %w", err)
	}

	if s.auditRepo != nil {
		_ = s.auditRepo.Record("DELETE", existing.ID, "graphql_api", orgUUID, deletedBy)
	}

	// Send deletion events to all gateways in the organization
	if s.gatewayEventsService != nil && len(gateways) > 0 {
		for _, gateway := range gateways {
			deletionEvent := &model.GraphQLAPIDeletionEvent{
				ApiId: existing.ID,
			}
			if err := s.gatewayEventsService.BroadcastGraphQLAPIDeletionEvent(gateway.ID, deletionEvent); err != nil {
				s.slogger.Warn("Failed to broadcast GraphQL API deletion event", "error", err, "gatewayID", gateway.ID, "apiUUID", existing.ID)
			} else {
				s.slogger.Info("GraphQL API deletion event sent", "gatewayID", gateway.ID, "apiUUID", existing.ID)
			}
		}
	}

	return nil
}

// Count returns the total number of GraphQL APIs for an organization.
func (s *GraphQLAPIService) Count(orgUUID string) (int, error) {
	return s.repo.Count(orgUUID)
}

// AddGatewaysToAPI associates multiple gateways with a GraphQL API identified by
// handle. Mirrors APIService.AddGatewaysToAPIByHandle/AddGatewaysToAPI (api.go):
// the underlying artifact_gateway_mappings table and its CRUD methods are
// kind-agnostic (see GraphQLAPIRepository's doc comment), so this is a thin
// wrapper resolving the handle to a UUID and delegating to the same generic
// association helpers, reusing REST's response DTO
// (api.RESTAPIGatewayListResponse) since the shape carries no REST-specific
// fields — See resources/openapi.yaml's
// /graphql-apis/{graphqlApiId}/gateways path.
func (s *GraphQLAPIService) AddGatewaysToAPI(handle string, gatewayIds []string, orgUUID, createdBy string) (*api.RESTAPIGatewayListResponse, error) {
	apiModel, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if apiModel == nil {
		return nil, apperror.GraphQLAPINotFound.New()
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

	existingAssociations, err := s.repo.GetAPIAssociations(apiModel.ID, constants.AssociationTypeGateway, orgUUID)
	if err != nil {
		return nil, err
	}
	existingGatewayIds := make(map[string]bool)
	for _, assoc := range existingAssociations {
		existingGatewayIds[assoc.GatewayID] = true
	}
	recordLink := func() {
		if s.auditRepo != nil {
			_ = s.auditRepo.Record("LINK", apiModel.ID, "graphql_api", orgUUID, createdBy)
		}
	}
	// Each write commits on its own, so links made before a failure are still recorded.
	for i, gateway := range validGateways {
		var err error
		if existingGatewayIds[gateway.ID] {
			err = s.repo.UpdateAPIAssociation(apiModel.ID, gateway.ID, constants.AssociationTypeGateway, orgUUID, createdBy)
		} else {
			association := &model.APIAssociation{
				ArtifactID:     apiModel.ID,
				OrganizationID: orgUUID,
				GatewayID:      gateway.ID,
				CreatedBy:      createdBy,
			}
			if err = s.repo.CreateAPIAssociation(association); err == nil {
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

	return s.getAPIGateways(apiModel.ID, orgUUID)
}

// GetAPIGateways retrieves a page of gateways associated with a GraphQL API
// identified by handle, applying the requested limit/offset window. Mirrors
// APIService.GetAPIGatewaysByHandle.
func (s *GraphQLAPIService) GetAPIGateways(handle, orgUUID string, limit, offset int) (*api.RESTAPIGatewayListResponse, error) {
	apiModel, err := s.repo.GetByHandle(handle, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to get GraphQL API: %w", err)
	}
	if apiModel == nil {
		return nil, apperror.GraphQLAPINotFound.New()
	}

	gatewayDetails, err := s.repo.GetAPIGatewaysWithDetails(apiModel.ID, orgUUID)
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

// getAPIGateways retrieves all gateways associated with a GraphQL API (by UUID),
// unpaginated — used internally right after a gateway association change so the
// caller sees the full, up-to-date set (mirrors APIService.GetAPIGateways).
func (s *GraphQLAPIService) getAPIGateways(apiUUID, orgUUID string) (*api.RESTAPIGatewayListResponse, error) {
	gatewayDetails, err := s.repo.GetAPIGatewaysWithDetails(apiUUID, orgUUID)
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
