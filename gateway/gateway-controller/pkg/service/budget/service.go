/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

// Package budget creates and stores budgets: spend limits on LLM traffic.
package budget

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wso2/api-platform/common/budgetspend"
	"github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/common/eventhub"
	"github.com/wso2/api-platform/gateway/common/counterproto"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/audit"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// Publisher sends the stored budgets to the policy engine.
type Publisher interface {
	Publish(correlationID string) error
}

// Store is what budgets need of the gateway database: their own table, and the LLM
// providers a budget names.
type Store interface {
	storage.BudgetStore
	GetConfigByKindAndHandle(kind string, handle string) (*models.StoredConfig, error)
}

// Service stores budgets in the gateway database, publishes them to this
// replica's policy engine and tells the other replicas through the event hub.
type Service struct {
	db        Store
	publisher Publisher
	eventHub  eventhub.EventHub
	gatewayID string
	logger    *slog.Logger
	// counters hold budget spend; nil until SetSpend (budgets off). reported sends usage
	// totals to the control plane; nil when none are.
	spendMu  sync.RWMutex // guards counters and reported
	counters CounterStore
	reported UsageResender
	now      func() time.Time

	auditService *audit.AuditService // nil: nothing is recorded

	// controlPlaneClient receives the budgets made on this gateway; nil or disabled: none are pushed.
	controlPlaneClient utils.ArtifactPusher
	pushEnabled        bool
}

// CounterStore is the shared counter store budgets count spend in.
type CounterStore interface {
	Totals(ctx context.Context, namespace, idPrefix string) ([]counterproto.Total, error)
}

// UsageResender sends usage totals to the control plane.
type UsageResender interface {
	// Resend sends the named budget's totals of its current period again.
	Resend(budget string)
}

// SetSpend wires the counter store budget spend is kept in, which budget usage reads,
// and, when it is reported, what sends the totals.
//
// The control-plane client can hand the service a live event while this runs, so the two
// settings are read and written under spendMu.
func (s *Service) SetSpend(counters CounterStore, reported UsageResender) {
	s.spendMu.Lock()
	defer s.spendMu.Unlock()
	s.counters, s.reported = counters, reported
}

// spend returns the counter store and the usage sender set by SetSpend; nil before it.
func (s *Service) spend() (CounterStore, UsageResender) {
	s.spendMu.RLock()
	defer s.spendMu.RUnlock()
	return s.counters, s.reported
}

// spendTimeout bounds reading spend in the counter store.
const spendTimeout = 5 * time.Second

// UsageEntry is one usage's spend in the current period.
type UsageEntry struct {
	// Usage holds the values it is separated by; empty when shared.
	Usage    map[string]string
	Spent    float64
	Unpriced int64
}

// PeriodUsage is a budget's spend in its current period, highest spend first.
type PeriodUsage struct {
	PeriodStart time.Time
	Usages      []UsageEntry
}

// Spent is the total across the usages.
func (u PeriodUsage) Spent() (spent float64, unpriced int64) {
	for _, a := range u.Usages {
		spent += a.Spent
		unpriced += a.Unpriced
	}
	return spent, unpriced
}

// SpendTotals is every budget's spend, read once for a list.
type SpendTotals struct {
	spend, unpriced []counterproto.Total
}

// ReadSpend reads the spend of every budget from the counter store.
func (s *Service) ReadSpend() (SpendTotals, error) {
	return s.readSpend("")
}

func (s *Service) readSpend(prefix string) (SpendTotals, error) {
	counters, _ := s.spend()
	if counters == nil {
		return SpendTotals{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), spendTimeout)
	defer cancel()
	spend, err := counters.Totals(ctx, budgetspend.NamespaceSpend, prefix)
	if err != nil {
		return SpendTotals{}, fmt.Errorf("failed to read budget spend: %w", err)
	}
	unpriced, err := counters.Totals(ctx, budgetspend.NamespaceUnpriced, prefix)
	if err != nil {
		return SpendTotals{}, fmt.Errorf("failed to read budget spend: %w", err)
	}
	return SpendTotals{spend: spend, unpriced: unpriced}, nil
}

// Usage returns the named budget's spend in its current period.
func (s *Service) Usage(name string) (*PeriodUsage, error) {
	cfg, err := s.Get(name)
	if err != nil {
		return nil, err
	}
	req, _ := cfg.SourceConfiguration.(api.BudgetRequest)
	totals, err := s.readSpend(budgetspend.CounterIDPrefix(utils.BudgetKey(req)))
	if err != nil {
		return nil, err
	}
	usage := s.UsageOf(cfg, totals)
	return &usage, nil
}

// UsageOf returns a stored budget's spend in its current period from totals.
func (s *Service) UsageOf(cfg *models.StoredConfig, totals SpendTotals) PeriodUsage {
	req, _ := cfg.SourceConfiguration.(api.BudgetRequest)
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	start := budgetspend.PeriodStart(string(req.Spec.Limit.Period), now())
	usage := PeriodUsage{PeriodStart: start}
	prefix := budgetspend.CounterIDPrefix(utils.BudgetKey(req))
	window := start.Unix()
	byID := map[string]*UsageEntry{}
	row := func(id string) *UsageEntry {
		a := byID[id]
		if a == nil {
			_, values, _ := budgetspend.ParseCounterID(id)
			a = &UsageEntry{Usage: budgetspend.Labels(values)}
			byID[id] = a
		}
		return a
	}
	for _, t := range totals.spend {
		if t.Key.Window == window && strings.HasPrefix(t.Key.ID, prefix) {
			row(t.Key.ID).Spent += t.Total
		}
	}
	for _, t := range totals.unpriced {
		if t.Key.Window == window && strings.HasPrefix(t.Key.ID, prefix) {
			row(t.Key.ID).Unpriced += int64(t.Total)
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := byID[ids[i]], byID[ids[j]]
		if a.Spent != b.Spent {
			return a.Spent > b.Spent
		}
		return ids[i] < ids[j]
	})
	for _, id := range ids {
		usage.Usages = append(usage.Usages, *byID[id])
	}
	return usage
}

// NewService returns a Service.
func NewService(db Store, publisher Publisher, eventHub eventhub.EventHub, gatewayID string, logger *slog.Logger) *Service {
	if db == nil {
		panic("budget.Service requires non-nil storage")
	}
	if publisher == nil {
		panic("budget.Service requires a non-nil publisher")
	}
	if eventHub == nil {
		panic("budget.Service requires a non-nil event hub")
	}
	if strings.TrimSpace(gatewayID) == "" {
		panic("budget.Service requires a gateway ID")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{db: db, publisher: publisher, eventHub: eventHub, gatewayID: strings.TrimSpace(gatewayID), logger: logger}
}

// SetAuditService records the changes users make through this gateway. Control-plane
// changes (ApplyControlPlaneBudget, DeleteControlPlaneBudget) are not recorded.
func (s *Service) SetAuditService(auditService *audit.AuditService) {
	s.auditService = auditService
}

// SetControlPlanePusher sets where budgets made on this gateway are pushed to the control
// plane. Budgets applied from the control plane are never pushed back.
func (s *Service) SetControlPlanePusher(pusher utils.ArtifactPusher, pushEnabled bool) {
	s.controlPlaneClient = pusher
	s.pushEnabled = pushEnabled
}

func (s *Service) canPushToControlPlane() bool {
	return s.pushEnabled && s.controlPlaneClient != nil &&
		s.controlPlaneClient.IsConnected() && !s.controlPlaneClient.IsOnPrem()
}

// pushToControlPlane sends a copy of a saved budget to the control plane in the background.
// A failed push is logged: the change is already saved here.
func (s *Service) pushToControlPlane(cfg *models.StoredConfig, log *slog.Logger) {
	if cfg == nil || cfg.Origin != models.OriginGatewayAPI || !s.canPushToControlPlane() {
		return
	}
	push := *cfg
	s.controlPlaneClient.SubmitArtifactPush(func() {
		if err := s.controlPlaneClient.PushArtifact(push.UUID, &push, push.DeploymentID); err != nil {
			log.Error("Failed to push budget to control plane",
				slog.String("handle", push.Handle), slog.Any("error", err))
		}
	})
}

// CreateParams holds the request for Create. Body is JSON or YAML, as ContentType says.
type CreateParams struct {
	Body          []byte
	ContentType   string
	CorrelationID string
	Logger        *slog.Logger
	Actor         string // the user making the change, for the audit log
}

// Create parses, validates and stores a budget created through the gateway
// API. It returns a *ValidationError for an invalid budget and an error
// wrapping storage.ErrConflict when the name is taken.
func (s *Service) Create(params CreateParams) (*models.StoredConfig, error) {
	log := params.Logger
	if log == nil {
		log = s.logger
	}

	budget, err := decode(params.Body, params.ContentType)
	if err != nil {
		return nil, err
	}
	if err := s.checkProviderExists(budget.Spec); err != nil {
		return nil, err
	}

	id, err := budgetID(budget.Metadata)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cfg := &models.StoredConfig{
		UUID:                id,
		Kind:                models.KindBudget,
		Handle:              budget.Metadata.Name,
		Configuration:       *budget,
		SourceConfiguration: *budget,
		DesiredState:        models.StateDeployed,
		Origin:              models.OriginGatewayAPI,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if artifactID(budget.Metadata) != "" {
		if err := s.checkIDFree(id); err != nil {
			return nil, err
		}
	}
	if err := s.checkKeyFree(*budget); err != nil {
		return nil, err
	}

	if err := s.db.SaveBudget(cfg); err != nil {
		if storage.IsConflictError(err) {
			return nil, &ConflictError{Field: "metadata.name",
				Err: fmt.Errorf("%w: a budget named %q already exists", storage.ErrConflict, budget.Metadata.Name)}
		}
		s.auditService.Record("CREATE", cfg.UUID, cfg.Handle, "budget", audit.OutcomeFailed, params.Actor, params.CorrelationID)
		return nil, fmt.Errorf("failed to save budget: %w", err)
	}
	s.auditService.Record("CREATE", cfg.UUID, cfg.Handle, "budget", audit.OutcomeSucceeded, params.Actor, params.CorrelationID)

	log.Info("Budget created", slog.String("uuid", cfg.UUID), slog.String("handle", cfg.Handle))
	s.pushToControlPlane(cfg, log)
	err = s.publish("CREATE", cfg.Handle, params.CorrelationID, log)
	s.resendUsage(cfg.Handle) // after publish: usage is reported with the published budgets
	return cfg, err
}

// Get returns the budget with the given name.
func (s *Service) Get(name string) (*models.StoredConfig, error) {
	cfg, err := s.db.GetBudgetByHandle(name)
	if err != nil {
		if storage.IsNotFoundError(err) {
			return nil, fmt.Errorf("%w: %q", ErrNotFound, name)
		}
		return nil, fmt.Errorf("failed to get budget: %w", err)
	}
	return cfg, nil
}

// List returns every budget on the gateway, active and inactive.
func (s *Service) List() ([]*models.StoredConfig, error) {
	cfgs, err := s.db.GetAllBudgets()
	if err != nil {
		return nil, fmt.Errorf("failed to list budgets: %w", err)
	}
	return cfgs, nil
}

// UpdateParams holds the request for Update. Body is the full budget, JSON or YAML, as
// ContentType says.
type UpdateParams struct {
	Name          string
	Body          []byte
	ContentType   string
	CorrelationID string
	Logger        *slog.Logger
	Actor         string
}

// Update changes a gateway-created budget. Only status, the limit's amount,
// action and blockAt, and the exemptions can change; any other difference is
// a *ValidationError. A budget from the control plane is managed there and is
// read-only here (ErrReadOnly).
func (s *Service) Update(params UpdateParams) (*models.StoredConfig, error) {
	log := params.Logger
	if log == nil {
		log = s.logger
	}

	budget, err := decode(params.Body, params.ContentType)
	if err != nil {
		return nil, err
	}
	if budget.Metadata.Name != params.Name {
		return nil, &NameMismatchError{PathName: params.Name, BodyName: budget.Metadata.Name}
	}

	existing, err := s.Get(params.Name)
	if err != nil {
		return nil, err
	}
	if existing.Origin == models.OriginControlPlane {
		return nil, ErrReadOnly
	}
	stored, ok := existing.SourceConfiguration.(api.BudgetRequest)
	if !ok {
		return nil, fmt.Errorf("stored budget %q has configuration of type %T", params.Name, existing.SourceConfiguration)
	}
	if errs := fixedFieldChanges(stored, *budget); len(errs) > 0 {
		return nil, &ValidationError{Errors: errs}
	}

	updated := *existing
	updated.Configuration = *budget
	updated.SourceConfiguration = *budget
	if err := s.db.UpdateBudget(&updated); err != nil {
		if !storage.IsNotFoundError(err) && !storage.IsConflictError(err) {
			s.auditService.Record("UPDATE", updated.UUID, updated.Handle, "budget", audit.OutcomeFailed, params.Actor, params.CorrelationID)
		}
		return nil, fmt.Errorf("failed to update budget: %w", err)
	}
	s.auditService.Record("UPDATE", updated.UUID, updated.Handle, "budget", audit.OutcomeSucceeded, params.Actor, params.CorrelationID)

	log.Info("Budget updated", slog.String("uuid", updated.UUID), slog.String("handle", updated.Handle))
	s.pushToControlPlane(&updated, log)
	return &updated, s.publish("UPDATE", updated.Handle, params.CorrelationID, log)
}

// Delete removes a gateway-created budget; its spend stays until it expires. A budget
// from the control plane is managed there and is read-only here (ErrReadOnly).
func (s *Service) Delete(name, correlationID, actor string, log *slog.Logger) error {
	if log == nil {
		log = s.logger
	}
	existing, err := s.Get(name)
	if err != nil {
		return err
	}
	if existing.Origin == models.OriginControlPlane {
		return ErrReadOnly
	}
	if err := s.db.DeleteBudget(existing.UUID); err != nil {
		if storage.IsNotFoundError(err) {
			return fmt.Errorf("%w: %q", ErrNotFound, name)
		}
		s.auditService.Record("DELETE", existing.UUID, name, "budget", audit.OutcomeFailed, actor, correlationID)
		return fmt.Errorf("failed to delete budget: %w", err)
	}
	s.auditService.Record("DELETE", existing.UUID, name, "budget", audit.OutcomeSucceeded, actor, correlationID)

	log.Info("Budget deleted", slog.String("uuid", existing.UUID), slog.String("handle", name))
	undeploy := *existing
	undeploy.DesiredState = models.StateUndeployed
	s.pushToControlPlane(&undeploy, log)
	return s.publish("DELETE", name, correlationID, log)
}

// resendUsage has a budget just made reported: its key may already hold spend.
func (s *Service) resendUsage(name string) {
	if _, reported := s.spend(); reported != nil {
		reported.Resend(name)
	}
}

// publish follows a committed change: it tells the other replicas, then sends
// the stored budgets to this replica's policy engine. The event goes out even
// when the local publish fails, since the change is saved either way; a local
// failure wraps ErrPublish.
func (s *Service) publish(action, name, correlationID string, log *slog.Logger) error {
	event := eventhub.Event{
		GatewayID:           s.gatewayID,
		OriginatedTimestamp: time.Now(),
		EventType:           eventhub.EventTypeBudget,
		Action:              action,
		EntityID:            name,
		EventID:             correlationID,
		EventData:           eventhub.EmptyEventData,
	}
	if err := s.eventHub.PublishEvent(s.gatewayID, event); err != nil {
		log.Error("Failed to publish budget event to event hub",
			slog.String("action", action), slog.String("handle", name), slog.Any("error", err))
	}
	if err := s.publisher.Publish(correlationID); err != nil {
		return fmt.Errorf("%w: %w", ErrPublish, err)
	}
	return nil
}

// checkIDFree rejects an artifact-id annotation that names a budget already stored: the
// database would refuse the row, and the conflict is the ID, not the name.
func (s *Service) checkIDFree(id string) error {
	existing, err := s.db.GetBudget(id)
	if err == nil && existing != nil {
		return &ConflictError{Field: "metadata.annotations." + constants.AnnotationArtifactID,
			Err: fmt.Errorf("%w: artifact ID %q is already used by budget %q",
				storage.ErrConflict, id, existing.Handle)}
	}
	if err != nil && !storage.IsNotFoundError(err) {
		return fmt.Errorf("failed to check budget ID %q: %w", id, err)
	}
	return nil
}

// checkKeyFree rejects a new budget that would count under another budget's key. A budget
// of the same name is left to the save, which reports the name.
func (s *Service) checkKeyFree(budget api.BudgetRequest) error {
	stored, err := s.List()
	if err != nil {
		return err
	}
	key := utils.BudgetKey(budget)
	for _, cfg := range stored {
		other, ok := cfg.SourceConfiguration.(api.BudgetRequest)
		if !ok || cfg.Handle == budget.Metadata.Name || utils.BudgetKey(other) != key {
			continue
		}
		field := "metadata.name"
		if budget.Spec.BudgetKey != nil {
			field = keyField
		}
		return &ConflictError{Field: field,
			Err: fmt.Errorf("%w: budget %q already counts under %q", storage.ErrConflict, cfg.Handle, key)}
	}
	return nil
}

// budgetID is the UUID of a budget created through the gateway: the artifact-id
// annotation when given, as for the gateway's other kinds, and otherwise a new one. The
// shared spend is keyed by the budget key, not this UUID, so the same budget on every
// gateway counts against one total whatever its UUID.
func budgetID(metadata api.BudgetMetadata) (string, error) {
	if given := artifactID(metadata); given != "" {
		if err := utils.ValidateUUIDFormat(given); err != nil {
			return "", &ValidationError{Errors: []config.ValidationError{{
				Field:   "metadata.annotations." + constants.AnnotationArtifactID,
				Message: MsgID,
			}}}
		}
		return given, nil
	}
	id, err := utils.GenerateUUID()
	if err != nil {
		return "", fmt.Errorf("failed to generate budget ID: %w", err)
	}
	return id, nil
}

func artifactID(metadata api.BudgetMetadata) string {
	return utils.AnnotationValue(metadata.Annotations, constants.AnnotationArtifactID)
}

// fixedFieldChanges lists the fields that differ but cannot change after
// creation: the artifact-id annotation, spec.budgetKey, period, splitBy and filters.
func fixedFieldChanges(stored, updated api.BudgetRequest) []config.ValidationError {
	const message = MsgChange
	var errs []config.ValidationError
	if artifactID(stored.Metadata) != artifactID(updated.Metadata) {
		errs = append(errs, config.ValidationError{Field: "metadata.annotations." + constants.AnnotationArtifactID, Message: message})
	}
	if utils.BudgetKey(stored) != utils.BudgetKey(updated) {
		errs = append(errs, config.ValidationError{Field: keyField, Message: message})
	}
	if stored.Spec.Limit.Period != updated.Spec.Limit.Period {
		errs = append(errs, config.ValidationError{Field: "spec.limit.period", Message: message})
	}
	if !reflect.DeepEqual(stored.Spec.Limit.SplitBy, updated.Spec.Limit.SplitBy) {
		errs = append(errs, config.ValidationError{Field: "spec.limit.splitBy", Message: message})
	}
	if !reflect.DeepEqual(filtersOf(stored), filtersOf(updated)) {
		errs = append(errs, config.ValidationError{Field: "spec.filters", Message: message})
	}
	return errs
}

// filtersOf returns a request's filters; none and an empty list both mean all LLM usage.
func filtersOf(r api.BudgetRequest) []api.BudgetFilter {
	if r.Spec.Filters == nil || len(*r.Spec.Filters) == 0 {
		return nil
	}
	return *r.Spec.Filters
}

// checkProviderExists rejects a budget whose llmProvider filter names an LLM provider
// that is not on this gateway.
func (s *Service) checkProviderExists(spec api.BudgetSpec) error {
	if spec.Filters == nil {
		return nil
	}
	for i, f := range *spec.Filters {
		if f.Type != api.BudgetFilterTypeLlmProvider || f.Id == nil {
			continue
		}
		_, err := s.db.GetConfigByKindAndHandle(models.KindLlmProvider, *f.Id)
		switch {
		case err == nil:
		case storage.IsNotFoundError(err):
			return &ValidationError{Errors: []config.ValidationError{{
				Field:   fmt.Sprintf("spec.filters[%d].id", i),
				Message: MsgProvider,
			}}}
		default:
			return fmt.Errorf("failed to look up LLM provider %q: %w", *f.Id, err)
		}
	}
	return nil
}

// ApplyControlPlaneBudget stores a budget the control plane sent (budget.created,
// budget.updated, or the sync on connect) as a control-plane budget: read-only here.
// One whose updatedAt is not newer than the stored copy's (kept in
// DeployedAt) is ignored, so a late or replayed event never undoes a newer change.
func (s *Service) ApplyControlPlaneBudget(in utils.ControlPlaneBudget, correlationID string, log *slog.Logger) error {
	if log == nil {
		log = s.logger
	}
	if in.BudgetID == "" {
		return fmt.Errorf("control-plane budget has no budgetId")
	}
	budget, err := decode(in.Budget, "application/json")
	if err != nil {
		return fmt.Errorf("control-plane budget %s is not valid here: %w", in.BudgetID, err)
	}
	log = log.With(slog.String("uuid", in.BudgetID), slog.String("handle", budget.Metadata.Name))
	changedAt := in.UpdatedAt.UTC()

	existing, err := s.db.GetBudget(in.BudgetID)
	if err != nil && !storage.IsNotFoundError(err) {
		return fmt.Errorf("failed to read budget %s: %w", in.BudgetID, err)
	}
	if existing != nil && err == nil {
		if existing.Origin != models.OriginControlPlane {
			return fmt.Errorf("%w: %s is this gateway's own budget", storage.ErrConflict, in.BudgetID)
		}
		// The control plane's change time is kept in DeployedAt (cp_updated_at): the
		// database stamps updated_at itself.
		if existing.DeployedAt != nil && !in.UpdatedAt.After(*existing.DeployedAt) {
			log.Debug("Ignoring a control-plane budget no newer than the stored copy")
			return nil
		}
		updated := *existing
		updated.Configuration = *budget
		updated.SourceConfiguration = *budget
		updated.DeployedAt = &changedAt
		if err := s.db.UpdateBudget(&updated); err != nil {
			return fmt.Errorf("failed to update control-plane budget: %w", err)
		}
		log.Info("Control-plane budget updated")
		return s.publish("UPDATE", updated.Handle, correlationID, log)
	}

	cfg := &models.StoredConfig{
		UUID:                in.BudgetID,
		Kind:                models.KindBudget,
		Handle:              budget.Metadata.Name,
		Configuration:       *budget,
		SourceConfiguration: *budget,
		DesiredState:        models.StateDeployed,
		Origin:              models.OriginControlPlane,
		CreatedAt:           time.Now(),
		UpdatedAt:           time.Now(),
		DeployedAt:          &changedAt,
	}
	if err := s.checkKeyFree(*budget); err != nil {
		return err
	}
	if err := s.db.SaveBudget(cfg); err != nil {
		if storage.IsConflictError(err) {
			// The gateway has its own budget of that name, and a name exists once here.
			return fmt.Errorf("%w: this gateway already has a budget named %q", storage.ErrConflict, cfg.Handle)
		}
		return fmt.Errorf("failed to save control-plane budget: %w", err)
	}
	log.Info("Control-plane budget created")
	err = s.publish("CREATE", cfg.Handle, correlationID, log)
	s.resendUsage(cfg.Handle) // after publish: usage is reported with the published budgets
	return err
}

// DeleteControlPlaneBudget deletes a control-plane budget (budget.deleted, or one the
// sync on connect no longer lists). An unknown ID, or one of the gateway's own budgets,
// is left alone.
func (s *Service) DeleteControlPlaneBudget(budgetID, correlationID string, log *slog.Logger) error {
	if log == nil {
		log = s.logger
	}
	existing, err := s.db.GetBudget(budgetID)
	if err != nil {
		if storage.IsNotFoundError(err) {
			return nil
		}
		return fmt.Errorf("failed to read budget %s: %w", budgetID, err)
	}
	if existing.Origin != models.OriginControlPlane {
		log.Warn("Not deleting: not a control-plane budget", slog.String("uuid", budgetID))
		return nil
	}
	if err := s.db.DeleteBudget(budgetID); err != nil && !storage.IsNotFoundError(err) {
		return fmt.Errorf("failed to delete control-plane budget: %w", err)
	}
	log.Info("Control-plane budget deleted", slog.String("uuid", budgetID), slog.String("handle", existing.Handle))
	return s.publish("DELETE", existing.Handle, correlationID, log)
}

// ControlPlaneBudgetIDs lists the stored control-plane budgets.
func (s *Service) ControlPlaneBudgetIDs() ([]string, error) {
	configs, err := s.db.GetAllBudgets()
	if err != nil {
		return nil, fmt.Errorf("failed to list budgets: %w", err)
	}
	ids := []string{}
	for _, cfg := range configs {
		if cfg.Origin == models.OriginControlPlane {
			ids = append(ids, cfg.UUID)
		}
	}
	return ids, nil
}
