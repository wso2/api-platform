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

package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/common/eventhub"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/clientca"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
)

var (
	// ErrValidation wraps every invalid-configuration error (see ValidationError).
	ErrValidation = errors.New("backend configuration invalid")
	// ErrNotFound is returned when the named Backend does not exist.
	ErrNotFound = errors.New("backend not found")
	// ErrInUse wraps a refused delete (see InUseError).
	ErrInUse = errors.New("backend is in use")
)

// ValidationError lists every problem found in a Backend configuration.
type ValidationError struct {
	Errors []config.ValidationError
}

func (e *ValidationError) Error() string {
	msgs := make([]string, 0, len(e.Errors))
	for _, v := range e.Errors {
		if v.Field == "" {
			msgs = append(msgs, v.Message)
			continue
		}
		msgs = append(msgs, v.Field+": "+v.Message)
	}
	return fmt.Sprintf("%s: %s", ErrValidation, strings.Join(msgs, "; "))
}

func (e *ValidationError) Unwrap() error { return ErrValidation }

// Reference is one deployed API that names a Backend as a fixed target.
type Reference struct {
	// Kind is the API's kind: RestApi, a kind deployed as a REST API (see deployedAsRestAPI), or
	// Agent.
	Kind      string
	APIHandle string
	// FieldPath is the field that names the Backend. It is set for a RestApi and an Agent, which
	// the guard reads in their own form; the REST API another kind is deployed as doesn't share
	// that kind's field paths.
	FieldPath string
}

// label names the API in a message: its handle, with its kind unless it is a RestApi.
func (r Reference) label() string {
	if r.Kind == "" || r.Kind == models.KindRestApi {
		return r.APIHandle
	}
	return fmt.Sprintf("%s (%s)", r.APIHandle, r.Kind)
}

// InUseError is a delete refused because deployed APIs name the Backend as a fixed target: their
// own upstream, or a policy's.
type InUseError struct {
	Name       string
	References []Reference
}

func (e *InUseError) Error() string {
	handles := make([]string, 0, len(e.References))
	seen := map[string]bool{}
	for _, ref := range e.References {
		if label := ref.label(); !seen[label] {
			seen[label] = true
			handles = append(handles, label)
		}
	}
	return fmt.Sprintf("Backend '%s' is the fixed target of deployed APIs: %s", e.Name, strings.Join(handles, ", "))
}

func (e *InUseError) Unwrap() error { return ErrInUse }

// UnreadableAPIError is a deployed API the delete guard could not read: its templates don't
// render (a secret it names is gone), or it can't be put in the form the guard reads.
type UnreadableAPIError struct {
	Kind   string
	Handle string
	Cause  error
}

func (e *UnreadableAPIError) Error() string {
	return fmt.Sprintf("can't read %s '%s': %v", e.Kind, e.Handle, e.Cause)
}

func (e *UnreadableAPIError) Unwrap() error { return e.Cause }

// ReferenceCheckError is a delete refused because a deployed API can't be read, so the gateway
// can't tell whether that API names the Backend. The delete goes through once that API is fixed
// or undeployed.
type ReferenceCheckError struct {
	Name string
	API  *UnreadableAPIError
}

func (e *ReferenceCheckError) Error() string {
	return fmt.Sprintf("Can't verify that Backend '%s' is unused: %s '%s' can't be read. Fix or undeploy it, then delete the Backend",
		e.Name, e.API.Kind, e.API.Handle)
}

func (e *ReferenceCheckError) Unwrap() error { return e.API }

// EventPublisher publishes replica-sync events.
type EventPublisher interface {
	PublishEvent(gatewayID string, event eventhub.Event) error
}

// DeployedRestAPIs returns every deployed configuration that can route to a Backend, rendered as
// the gateway routes it: each kind deployed as a REST API with its Configuration in that REST API
// form, and each Agent in its own form. When one can't be read, the others are returned with an
// *UnreadableAPIError naming it.
type DeployedRestAPIs func() ([]*models.StoredConfig, error)

// HydrateRestAPI puts a stored configuration of another kind into the REST API form it is
// deployed as, in its Configuration.
type HydrateRestAPI func(*models.StoredConfig) error

// deployedAsRestAPI lists the kinds the delete guard checks: a RestApi, and every kind the gateway
// deploys through the REST API transformer, which routes them to Backends the same way.
var deployedAsRestAPI = []string{models.KindRestApi, models.KindMcp, models.KindLlmProvider, models.KindLlmProxy}

// guardedKinds are the kinds the delete guard reads: those deployed as a REST API, and Agent. An
// Agent has its own transformer, but one with upstream definitions routes by cluster header, so
// its policies can route to a Backend too.
var guardedKinds = append(append([]string{}, deployedAsRestAPI...), models.KindAgent)

// Service implements the Backend resource: validation, persistence, the in-use guard on delete,
// and propagation to this replica (immediately) and to the others (through the event hub).
type Service struct {
	db             storage.BackendStorage
	parser         *config.Parser
	validator      *config.BackendValidator
	routing        config.BackendRoutingIndex
	latestVersions map[string]string
	deployedAPIs   DeployedRestAPIs
	syncer         *Syncer
	events         EventPublisher
	gatewayID      string
	logger         *slog.Logger
	now            func() time.Time
	// maxCatalogBytes bounds the encoded size of every Backend's record together
	// (maxBackendCatalogBytes; tests lower it).
	maxCatalogBytes int
}

// ServiceConfig carries the Service's collaborators.
type ServiceConfig struct {
	DB                storage.BackendStorage
	Validator         *config.BackendValidator
	PolicyDefinitions map[string]models.PolicyDefinition
	DeployedRestAPIs  DeployedRestAPIs
	Syncer            *Syncer
	Events            EventPublisher
	GatewayID         string
	Logger            *slog.Logger
}

// NewService creates a Backend service.
func NewService(cfg ServiceConfig) *Service {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	validator := cfg.Validator
	if validator == nil {
		validator = config.NewBackendValidator(nil)
	}
	return &Service{
		db:              cfg.DB,
		parser:          config.NewParser(),
		validator:       validator,
		routing:         config.BuildBackendRoutingIndex(cfg.PolicyDefinitions),
		latestVersions:  config.BuildLatestVersionIndex(cfg.PolicyDefinitions),
		deployedAPIs:    cfg.DeployedRestAPIs,
		syncer:          cfg.Syncer,
		events:          cfg.Events,
		gatewayID:       cfg.GatewayID,
		logger:          logger,
		now:             time.Now,
		maxCatalogBytes: maxBackendCatalogBytes,
	}
}

// maxBackendCatalogBytes bounds the encoded size of the Backend records together. They reach the
// policy engine in the one lazy-resource response every lazy resource kind shares, and policy xDS
// caps a response at 16 MiB (policyXDSMaxMessageSize); half of that is left for the other kinds.
// A write that would take the records over it is refused, so a stored Backend never makes that
// response undeliverable. Writes on two replicas at once can overshoot it by those writes, which
// the other half absorbs.
const maxBackendCatalogBytes = 8 << 20

// checkCatalogSize refuses a create or update that would take the Backend records over
// maxCatalogBytes. A write that does not grow them is allowed even over it, so a catalog that is
// already too big can still shrink.
func (s *Service) checkCatalogSize(candidate *models.StoredBackend) error {
	all, err := s.db.GetAllBackends()
	if err != nil {
		return fmt.Errorf("reading backends to check the catalog size: %w", err)
	}
	after := make([]*models.StoredBackend, 0, len(all)+1)
	for _, backend := range all {
		if backend.GetHandle() != candidate.GetHandle() {
			after = append(after, backend)
		}
	}
	after = append(after, candidate)
	hostRule := s.hostRule()
	afterBytes, err := catalogBytes(after, hostRule)
	if err != nil {
		return err
	}
	if afterBytes <= s.maxCatalogBytes {
		return nil
	}
	beforeBytes, err := catalogBytes(all, hostRule)
	if err != nil {
		return err
	}
	if afterBytes <= beforeBytes {
		return nil
	}
	return &ValidationError{Errors: []config.ValidationError{{Field: "spec", Message: fmt.Sprintf(
		"the gateway's Backends would take %d bytes of configuration, more than the %d allowed; "+
			"delete Backends that are no longer used, or shorten basePath and labels", afterBytes, s.maxCatalogBytes)}}}
}

// hostRule is the access control's hostname rule the publisher adds to each templated Backend's
// record, so the size check measures the records as they are published.
func (s *Service) hostRule() map[string]interface{} {
	if s.syncer == nil {
		return nil
	}
	return s.syncer.publisher.HostRule()
}

// CatalogSize returns the encoded size of the stored Backends' records, each templated one with
// the access control's hostname rule on it as published, and the budget writes are held to.
// Writes never take the records over that budget, but a restart with a longer hostname rule grows
// every templated record without one, so startup checks it again.
func (s *Syncer) CatalogSize() (size, budget int, err error) {
	all, err := s.db.GetAllBackends()
	if err != nil {
		return 0, maxBackendCatalogBytes, fmt.Errorf("reading backends to check the catalog size: %w", err)
	}
	size, err = catalogBytes(all, s.publisher.HostRule())
	return size, maxBackendCatalogBytes, err
}

// catalogBytes is the encoded size of the Backends' records as the lazy-resource response carries
// them: JSON turned into a protobuf Struct.
func catalogBytes(backends []*models.StoredBackend, hostRule map[string]interface{}) (int, error) {
	records := make([]interface{}, 0, len(backends))
	for _, backend := range backends {
		resource := publishedResource(backend, hostRule)
		records = append(records, map[string]interface{}{
			"id": resource.ID, "resource_type": resource.ResourceType, "resource": resource.Resource})
	}
	raw, err := json.Marshal(map[string]interface{}{"resources": records})
	if err != nil {
		return 0, fmt.Errorf("encoding backend records: %w", err)
	}
	var encoded structpb.Struct
	if err := encoded.UnmarshalJSON(raw); err != nil {
		return 0, fmt.Errorf("encoding backend records: %w", err)
	}
	return proto.Size(&encoded), nil
}

// Request is the payload of a create or update.
type Request struct {
	Body          []byte
	ContentType   string
	CorrelationID string
	Origin        models.Origin
}

func (s *Service) parseAndValidate(req Request) (*api.BackendRequest, error) {
	var cfg api.BackendRequest
	if err := s.parser.Parse(req.Body, req.ContentType, &cfg); err != nil {
		return nil, &ValidationError{Errors: []config.ValidationError{{Message: fmt.Sprintf("failed to parse Backend configuration: %v", err)}}}
	}
	if errs := s.validator.Validate(&cfg); len(errs) > 0 {
		return nil, &ValidationError{Errors: errs}
	}
	// The same network access control that applies to API upstream URLs applies to the
	// Backend's endpoints. Like the API path, the response names the refused field only.
	if err := templateengine.RunPostRenderCheck(string(models.KindBackend), &cfg); err != nil {
		if upstreamguard.IsRefused(err) {
			return nil, &ValidationError{Errors: []config.ValidationError{{
				Field:   upstreamguard.RefusedFieldPath(err),
				Message: "This URL is not permitted by the gateway's network access control.",
			}}}
		}
		return nil, fmt.Errorf("checking backend endpoints against network access control: %w", err)
	}
	return &cfg, nil
}

// Create validates and stores a new Backend, applies it on this replica, and tells the others.
func (s *Service) Create(req Request) (*models.StoredBackend, error) {
	cfg, err := s.parseAndValidate(req)
	if err != nil {
		return nil, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return nil, fmt.Errorf("failed to generate backend ID: %w", err)
	}
	stored := &models.StoredBackend{UUID: id.String(), Configuration: *cfg, Origin: req.Origin}
	if err := s.checkCatalogSize(stored); err != nil {
		return nil, err
	}
	if err := s.db.SaveBackend(stored); err != nil {
		return nil, err
	}
	s.propagate("CREATE", stored.UUID, req.CorrelationID)
	return stored, nil
}

// Update replaces an existing Backend's spec and labels. Its name cannot change.
func (s *Service) Update(name string, req Request) (*models.StoredBackend, error) {
	existing, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	cfg, err := s.parseAndValidate(req)
	if err != nil {
		return nil, err
	}
	if cfg.Metadata.Name != name {
		return nil, &ValidationError{Errors: []config.ValidationError{{Field: "metadata.name",
			Message: fmt.Sprintf("metadata.name '%s' does not match the Backend '%s'; a Backend cannot be renamed", cfg.Metadata.Name, name)}}}
	}
	updated := &models.StoredBackend{
		UUID:          existing.UUID,
		Configuration: *cfg,
		Origin:        existing.Origin,
		CreatedAt:     existing.CreatedAt,
	}
	if err := s.checkCatalogSize(updated); err != nil {
		return nil, err
	}
	if err := s.db.UpdateBackend(updated); err != nil {
		if storage.IsNotFoundError(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return nil, err
	}
	s.propagate("UPDATE", updated.UUID, req.CorrelationID)
	return updated, nil
}

// Delete removes a Backend unless a deployed API names it as a fixed target (and has no upstream
// definition of that name, which would take precedence). A policy that chooses the Backend per
// request, such as a custom policy's expression, may still name it afterwards; those requests
// get 503 and are never misrouted.
func (s *Service) Delete(name, correlationID string) (*models.StoredBackend, error) {
	existing, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	refs, err := s.References(name)
	if err != nil {
		var unreadable *UnreadableAPIError
		if errors.As(err, &unreadable) {
			return nil, &ReferenceCheckError{Name: name, API: unreadable}
		}
		return nil, fmt.Errorf("failed to verify backend references: %w", err)
	}
	if len(refs) > 0 {
		return nil, &InUseError{Name: name, References: refs}
	}
	if err := s.db.DeleteBackend(existing.UUID); err != nil {
		if storage.IsNotFoundError(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return nil, err
	}
	s.propagate("DELETE", existing.UUID, correlationID)
	return existing, nil
}

// Get returns a Backend by name.
func (s *Service) Get(name string) (*models.StoredBackend, error) {
	backend, err := s.db.GetBackendByHandle(name)
	if err != nil {
		if storage.IsNotFoundError(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return nil, err
	}
	return backend, nil
}

// List returns every Backend, ordered by name.
func (s *Service) List() ([]*models.StoredBackend, error) {
	return s.db.GetAllBackends()
}

// RevisionsInService returns the stored Backends and every other revision the gateway still
// serves: one kept installed after a failed snapshot update, or one whose record the policy
// engine may still hold. A certificate any of them names is still in use.
func (s *Service) RevisionsInService() ([]*models.StoredBackend, error) {
	revisions, err := s.List()
	if err != nil {
		return nil, err
	}
	if s.syncer == nil {
		return revisions, nil
	}
	seen := map[string]bool{}
	for _, backend := range revisions {
		seen[backend.ClusterName()] = true
	}
	for _, backend := range s.syncer.ServedRevisions() {
		if !seen[backend.ClusterName()] {
			seen[backend.ClusterName()] = true
			revisions = append(revisions, backend)
		}
	}
	return revisions, nil
}

// Warnings returns the non-fatal findings for a stored Backend, reported in the create and update
// responses: tls settings that weaken verification, an expired identity, no trust source, or a
// templated Backend that deployed APIs use as their own upstream.
func (s *Service) Warnings(stored *models.StoredBackend) []clientca.Warning {
	if stored == nil {
		return nil
	}
	return append(s.validator.Warnings(&stored.Configuration), s.templatedUpstreamWarnings(stored)...)
}

// templatedUpstreamWarnings returns a BACKEND_TEMPLATED warning for each deployed API whose own
// upstream (upstream.main.ref or upstream.sandbox.ref) names this Backend while it is templated.
// An update can make a plain Backend templated under the APIs that already use it; they keep
// their routes, and their requests get 503 until a policy supplies the key. The APIs were
// deployed without the warning, so the update's response is where it is reported.
func (s *Service) templatedUpstreamWarnings(stored *models.StoredBackend) []clientca.Warning {
	if _, templated := stored.EndpointTemplate(); !templated {
		return nil
	}
	name := stored.GetHandle()
	refs, err := s.References(name)
	var unreadable *UnreadableAPIError
	if err != nil {
		// The Backend is already stored; a warning that can't be computed must not fail the write.
		s.logger.Warn("Could not check which APIs use a templated Backend as their upstream",
			slog.String("backend", name), slog.Any("error", err))
		if !errors.As(err, &unreadable) {
			return nil
		}
	}
	var warnings []clientca.Warning
	for _, ref := range refs {
		if ref.FieldPath != "spec.upstream.main.ref" && ref.FieldPath != "spec.upstream.sandbox.ref" {
			continue
		}
		warnings = append(warnings, clientca.Warning{Code: WarningBackendTemplated, Field: "spec.endpoints[0].url",
			Message: fmt.Sprintf("API '%s' uses this Backend as its own upstream (%s). The Backend is templated: only a "+
				"policy can supply the key its host needs, so those requests get 503", ref.APIHandle, ref.FieldPath)})
	}
	if unreadable != nil {
		// Only the API's kind and name: what made it unreadable can name a secret.
		warnings = append(warnings, clientca.Warning{Code: WarningBackendTemplated, Field: "spec.endpoints[0].url",
			Message: fmt.Sprintf("Not every deployed API was checked: %s '%s' can't be read. If it uses this Backend as its "+
				"own upstream, its requests get 503", unreadable.Kind, unreadable.Handle)})
	}
	return warnings
}

// WarningBackendTemplated is the warning code for an API whose own upstream refers to a
// templated Backend, which can't serve it as the API's upstream.
const WarningBackendTemplated = "BACKEND_TEMPLATED"

// UpstreamWarnings returns the deploy warnings for an API's own upstream (upstream.main.ref or
// upstream.sandbox.ref) that refers to a templated Backend: its host needs a key that only a
// policy can supply, so the API deploys, but requests routed to it as the API's upstream get
// 503. A Backend that doesn't exist is refused at validation, not warned about. A ref that names
// one of the API's own upstream definitions is not a Backend reference.
func (s *Service) UpstreamWarnings(spec api.APIConfigData) []clientca.Warning {
	var warnings []clientca.Warning
	for _, slot := range []struct {
		field string
		up    *api.Upstream
	}{{"spec.upstream.main.ref", &spec.Upstream.Main}, {"spec.upstream.sandbox.ref", spec.Upstream.Sandbox}} {
		if slot.up == nil || slot.up.Ref == nil {
			continue
		}
		name := strings.TrimSpace(*slot.up.Ref)
		if name == "" || definesUpstream(spec.UpstreamDefinitions, name) {
			continue
		}
		backend, err := s.Get(name)
		switch {
		case errors.Is(err, ErrNotFound):
			// Only an undeployed API gets here; validation refuses a deployed one.
		case err != nil:
			s.logger.Warn("Could not look up the Backend an API's upstream refers to",
				slog.String("backend", name), slog.Any("error", err))
		default:
			if _, templated := backend.EndpointTemplate(); templated {
				warnings = append(warnings, clientca.Warning{Code: WarningBackendTemplated, Field: slot.field,
					Message: fmt.Sprintf("Backend '%s' is templated: only a policy can supply the key its host "+
						"needs, so requests routed to it as the API's upstream get 503", name)})
			}
		}
	}
	return warnings
}

// References returns every deployed RestApi field that names the Backend as a fixed target: the
// API's own upstream (upstream.main.ref or upstream.sandbox.ref), and policy parameters at API or
// operation level. An API with an upstream definition of the same name is skipped: its references
// resolve to that definition, never to the Backend. When a deployed API can't be read, the
// references of the others are returned with an *UnreadableAPIError naming it, so the list may be
// incomplete.
func (s *Service) References(name string) ([]Reference, error) {
	if s.deployedAPIs == nil {
		return nil, nil
	}
	configs, err := s.deployedAPIs()
	var unreadable *UnreadableAPIError
	if err != nil && !errors.As(err, &unreadable) {
		return nil, err
	}
	var refs []Reference
	// An API can be listed twice, rendered now and as applied; each reference is reported once.
	seen := make(map[Reference]bool)
	for _, cfg := range configs {
		var apiRefs []Reference
		switch c := cfg.Configuration.(type) {
		case api.RestAPI:
			if definesUpstream(c.Spec.UpstreamDefinitions, name) {
				continue
			}
			apiRefs = upstreamRefs(cfg.Handle, c.Spec, name)
			apiRefs = append(apiRefs, s.policyRefs(cfg.Handle, "spec.policies", c.Spec.Policies, name)...)
			for i, op := range c.Spec.Operations {
				apiRefs = append(apiRefs, s.policyRefs(cfg.Handle, fmt.Sprintf("spec.operations[%d].policies", i), op.Policies, name)...)
			}
		case api.AgentConfiguration:
			apiRefs = s.agentRefs(cfg.Handle, c.Spec, name)
		default:
			continue
		}
		for i := range apiRefs {
			apiRefs[i].Kind = cfg.Kind
			if cfg.Kind != models.KindRestApi && cfg.Kind != models.KindAgent {
				apiRefs[i].FieldPath = ""
			}
			if !seen[apiRefs[i]] {
				seen[apiRefs[i]] = true
				refs = append(refs, apiRefs[i])
			}
		}
	}
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].APIHandle < refs[j].APIHandle })
	return refs, err
}

// agentRefs returns the Agent's policy parameters that name the Backend as a fixed target. Only an
// Agent with upstream definitions routes by cluster header, so only its policies can reach a
// Backend, and not by a name one of those definitions has. An Agent's own upstream.ref names one
// of its definitions, never a Backend.
func (s *Service) agentRefs(apiHandle string, spec api.AgentConfigData, name string) []Reference {
	if spec.UpstreamDefinitions == nil || len(*spec.UpstreamDefinitions) == 0 ||
		definesUpstream(spec.UpstreamDefinitions, name) {
		return nil
	}
	operations := spec.A2a.OperationConfigs
	refs := s.policyRefs(apiHandle, "spec.a2a.operationConfigs.policies", operations.Policies, name)
	if operations.Operations != nil {
		for i, op := range *operations.Operations {
			refs = append(refs, s.policyRefs(apiHandle,
				fmt.Sprintf("spec.a2a.operationConfigs.operations[%d].policies", i), op.Policies, name)...)
		}
	}
	if card := spec.A2a.AgentCard; card != nil && card.Public != nil {
		refs = append(refs, s.policyRefs(apiHandle, "spec.a2a.agentCard.public.policies", card.Public.Policies, name)...)
	}
	return refs
}

// upstreamRefs returns the API's main and sandbox upstreams that refer to the Backend.
func upstreamRefs(apiHandle string, spec api.APIConfigData, name string) []Reference {
	var refs []Reference
	for _, slot := range []struct {
		field string
		up    *api.Upstream
	}{{"spec.upstream.main.ref", &spec.Upstream.Main}, {"spec.upstream.sandbox.ref", spec.Upstream.Sandbox}} {
		if slot.up != nil && slot.up.Ref != nil && strings.TrimSpace(*slot.up.Ref) == name {
			refs = append(refs, Reference{APIHandle: apiHandle, FieldPath: slot.field})
		}
	}
	return refs
}

// definesUpstream reports whether an API declares an upstream definition with this name.
func definesUpstream(definitions *[]api.UpstreamDefinition, name string) bool {
	if definitions == nil {
		return false
	}
	for _, def := range *definitions {
		if def.Name == name {
			return true
		}
	}
	return false
}

func (s *Service) policyRefs(apiHandle, prefix string, policies *[]api.Policy, name string) []Reference {
	if policies == nil {
		return nil
	}
	var refs []Reference
	for i, p := range *policies {
		if p.Params == nil {
			continue
		}
		version := strings.TrimSpace(p.Version)
		if version == "" {
			version = s.latestVersions[p.Name]
		}
		for _, ref := range s.routing.StaticBackendRefs(p.Name, version, *p.Params) {
			if ref.Backend == name {
				refs = append(refs, Reference{APIHandle: apiHandle,
					FieldPath: fmt.Sprintf("%s[%d].params.%s", prefix, i, ref.Param)})
			}
		}
	}
	return refs
}

// propagate applies a stored change on this replica right away, so the response reflects a live
// Backend, and publishes it so every other replica applies it too.
func (s *Service) propagate(action, entityID, correlationID string) {
	// The published event ID is new for every operation, even when the client sends the same
	// correlation ID again: the event store keeps one event per ID, so a second write that reused
	// the first one's would be dropped as a duplicate and other replicas would miss it. The
	// correlation ID stays in this replica's logs.
	eventID := uuid.New().String()
	if correlationID == "" {
		correlationID = eventID
	}
	if s.syncer != nil {
		s.syncer.HandleBackendEvent(eventhub.Event{Action: action, EntityID: entityID, EventID: correlationID})
	}
	if s.events == nil {
		return
	}
	event := eventhub.Event{
		GatewayID:           s.gatewayID,
		OriginatedTimestamp: s.now(),
		EventType:           eventhub.EventTypeBackend,
		Action:              action,
		EntityID:            entityID,
		EventID:             eventID,
		EventData:           eventhub.EmptyEventData,
	}
	if err := s.events.PublishEvent(s.gatewayID, event); err != nil {
		s.logger.Error("Failed to publish backend event",
			slog.String("action", action), slog.String("entity_id", entityID),
			slog.String("correlation_id", correlationID), slog.Any("error", err))
	}
}

// DeployedRestAPIsFrom lists the deployed configurations the delete guard checks: every RestApi;
// every MCP proxy, LLM provider and LLM proxy, which are deployed as REST APIs and can name a
// Backend the same way; and every Agent, read in its own form. hydrate puts one of the REST API
// kinds into its REST API form. It reads the database, the source of truth, whenever there is
// one: an API is written there before any replica applies it, so nothing deployed is missed. The
// in-memory store converges from the database asynchronously and would still hold an API for a
// moment after it is deleted, refusing a delete that is safe. The store is read only when the
// controller runs without a database.
//
// The database keeps an API's templates ({{ env "..." }}, {{ secret "..." }}) as written, and the
// gateway routes by what they render to, so each configuration is rendered with secrets, as
// deployment and every replica render it, before its references are read. That rendering is what
// the API's next deployment routes by. The route in place was rendered when the API was applied,
// and changing a secret doesn't redeploy the API, so for each API the database holds as deployed,
// the configuration this controller applied (its store copy, already rendered) is checked as
// well, until the API is deployed again.
//
// A configuration that can't be rendered, or put in its REST API form, is left out, and the
// configurations that could be read are returned with an *UnreadableAPIError naming the first one
// left out. The delete guard refuses on that error; update warnings still use what was read. A
// failed database read returns no configurations.
func DeployedRestAPIsFrom(db storage.Storage, store *storage.ConfigStore, secrets funcs.SecretResolver, hydrate HydrateRestAPI) DeployedRestAPIs {
	return func() ([]*models.StoredConfig, error) {
		var deployed []*models.StoredConfig
		var unreadable *UnreadableAPIError
		for _, kind := range guardedKinds {
			var configs []*models.StoredConfig
			if db != nil {
				stored, err := db.GetAllConfigsByKind(kind)
				if err != nil {
					return nil, err
				}
				configs = stored
			} else if store != nil {
				configs = store.GetAllByKind(kind)
			}
			for _, cfg := range configs {
				if cfg.DesiredState != models.StateDeployed {
					continue
				}
				if read, err := readForGuard(cfg, secrets, hydrate); err != nil {
					if unreadable == nil {
						unreadable = err
					}
				} else {
					deployed = append(deployed, read)
				}
				if db != nil && store != nil {
					if applied, err := store.Get(cfg.UUID); err == nil && applied.DesiredState == models.StateDeployed {
						// Applied configurations are kept rendered, in their REST API form or, for
						// an Agent, its own.
						if inGuardForm(applied.Configuration) {
							prior := *applied
							deployed = append(deployed, &prior)
						}
					}
				}
			}
		}
		if unreadable != nil {
			return deployed, unreadable
		}
		return deployed, nil
	}
}

// readForGuard returns a rendered copy of a deployed configuration in the form the guard reads:
// the store's own configuration is never changed.
func readForGuard(cfg *models.StoredConfig, secrets funcs.SecretResolver, hydrate HydrateRestAPI) (*models.StoredConfig, *UnreadableAPIError) {
	read := *cfg
	if !inGuardForm(read.Configuration) {
		if hydrate == nil {
			return nil, &UnreadableAPIError{Kind: cfg.Kind, Handle: cfg.Handle,
				Cause: errors.New("it can't be read as a REST API")}
		}
		if err := hydrate(&read); err != nil {
			return nil, &UnreadableAPIError{Kind: cfg.Kind, Handle: cfg.Handle,
				Cause: fmt.Errorf("it can't be read as a REST API: %w", err)}
		}
	}
	// Rendered for reading: the network access control check that deployment runs on a rendering
	// resolves every upstream host, and says nothing about which Backends the API names.
	if err := templateengine.RenderSpecForReading(&read, secrets, nil); err != nil {
		return nil, &UnreadableAPIError{Kind: cfg.Kind, Handle: cfg.Handle,
			Cause: fmt.Errorf("its templates can't be rendered: %w", err)}
	}
	return &read, nil
}

// inGuardForm reports whether a configuration is in the form the delete guard reads: a REST API,
// or an Agent.
func inGuardForm(configuration any) bool {
	switch configuration.(type) {
	case api.RestAPI, api.AgentConfiguration:
		return true
	}
	return false
}
