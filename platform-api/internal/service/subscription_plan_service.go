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
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// defaultBillingPlan is the billing plan value sent to gateways. The platform-api no
// longer stores a per-plan billing plan, but the gateway event contract still carries
// the field, so a fixed "free" value is emitted to keep that contract unchanged.
const defaultBillingPlan = "free"

// SubscriptionPlanService handles subscription plan business logic
type SubscriptionPlanService struct {
	planRepo      repository.SubscriptionPlanRepository
	gatewayRepo   repository.GatewayRepository
	orgRepo       repository.OrganizationRepository
	gatewayEvents *GatewayEventsService
	auditRepo     repository.AuditRepository
	slogger       *slog.Logger
	// meterRepo and pricingRepo check and store the pricing a plan is created with. While they are
	// nil, a plan with pricing is refused.
	meterRepo   repository.MeterRepository
	pricingRepo repository.SubscriptionPlanPricingRepository
}

// SetPricingRepositories lets a plan be created with its pricing.
func (s *SubscriptionPlanService) SetPricingRepositories(meterRepo repository.MeterRepository, pricingRepo repository.SubscriptionPlanPricingRepository) {
	s.meterRepo = meterRepo
	s.pricingRepo = pricingRepo
}

// NewSubscriptionPlanService creates a new subscription plan service
func NewSubscriptionPlanService(
	planRepo repository.SubscriptionPlanRepository,
	gatewayRepo repository.GatewayRepository,
	orgRepo repository.OrganizationRepository,
	gatewayEvents *GatewayEventsService,
	auditRepo repository.AuditRepository,
	slogger *slog.Logger,
) *SubscriptionPlanService {
	if slogger == nil {
		slogger = slog.Default()
	}
	return &SubscriptionPlanService{
		planRepo:      planRepo,
		gatewayRepo:   gatewayRepo,
		orgRepo:       orgRepo,
		gatewayEvents: gatewayEvents,
		auditRepo:     auditRepo,
		slogger:       slogger,
	}
}

// ResolveOrgHandle returns the organization handle for display (organizationId in
// responses should be the handle, not the internal UUID).
func (s *SubscriptionPlanService) ResolveOrgHandle(orgUUID string) string {
	if orgUUID == "" {
		return ""
	}
	org, err := s.orgRepo.GetOrganizationByUUID(orgUUID)
	if err != nil || org == nil {
		return orgUUID // fallback to UUID if lookup fails
	}
	return org.Handle
}

// CreatePlan creates a new subscription plan. pricingBody is the pricing request
// (SubscriptionPlanPricingRequest) of a paid plan, or nil for a free plan. The pricing is checked
// with the API Portal's rules and stored with the plan, in one transaction. This is the only place
// pricing is set: it cannot change once the plan exists.
func (s *SubscriptionPlanService) CreatePlan(orgUUID, actor string, plan *model.SubscriptionPlan, pricingBody []byte) (*model.SubscriptionPlan, error) {
	if plan.Handle == "" {
		return nil, apperror.ValidationFailed.New("handle is required")
	}
	// Names are stored trimmed, as an update stores them, so " Gold " and "Gold" can't both exist.
	plan.Name = strings.TrimSpace(plan.Name)
	if plan.Name == "" {
		return nil, apperror.ValidationFailed.New("name is required")
	}

	var pricing *model.SubscriptionPlanPricing
	if pricingBody != nil {
		if s.meterRepo == nil || s.pricingRepo == nil {
			return nil, apperror.Internal.New().WithLogMessage("plan pricing storage is not configured")
		}
		var err error
		if pricing, err = parsePlanPricing(pricingBody); err != nil {
			return nil, err
		}
		if err := checkPricedMeters(s.meterRepo, orgUUID, pricing); err != nil {
			return nil, err
		}
		pricing.CreatedAt = time.Now().UTC()
	}
	if err := s.checkNameFree(plan.Name, orgUUID, ""); err != nil {
		return nil, err
	}
	return s.createPlan(orgUUID, actor, plan, pricing)
}

// warnIfNameTaken logs a plan an API Portal names like another plan here. The portal is the source of
// that plan, so it isn't refused; but a gateway can keep only one plan of a name.
func (s *SubscriptionPlanService) warnIfNameTaken(name, orgUUID, exceptUUID string) {
	if taken, err := s.planRepo.ExistsByNameAndOrg(name, orgUUID, exceptUUID); err == nil && taken {
		s.slogger.Warn("An API Portal plan has the name of another subscription plan; gateways keep one plan per name",
			"orgId", orgUUID, "name", name)
	}
}

// checkNameFree refuses a name another plan of the organization has, deprecated plans included: gateways
// keep plans by name, and a deprecated plan stays on them for its subscribers, so two plans with one name
// can't both be there. exceptUUID is the plan being renamed ("" for a new plan).
func (s *SubscriptionPlanService) checkNameFree(name, orgUUID, exceptUUID string) error {
	taken, err := s.planRepo.ExistsByNameAndOrg(strings.TrimSpace(name), orgUUID, exceptUUID)
	if err != nil {
		return err
	}
	if taken {
		return apperror.SubscriptionPlanNameExists.New(fmt.Sprintf(
			"A subscription plan named %s already exists, perhaps deprecated. Give the plan another name.", strings.TrimSpace(name)))
	}
	return nil
}

// createPlan stores a new plan with its checked pricing (nil for a free plan) in one transaction. Nothing
// is sent to gateways: a plan reaches a gateway with the first subscription on it (plan_gateway_sync.go).
func (s *SubscriptionPlanService) createPlan(orgUUID, actor string, plan *model.SubscriptionPlan, pricing *model.SubscriptionPlanPricing) (*model.SubscriptionPlan, error) {
	exists, err := s.planRepo.ExistsByHandleAndOrg(plan.Handle, orgUUID)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, apperror.SubscriptionPlanExists.New()
	}

	plan.OrganizationUUID = orgUUID
	plan.CreatedBy = actor
	plan.UpdatedBy = actor
	if plan.Origin == "" {
		plan.Origin = model.SubscriptionPlanOriginControlPlane
	}
	plan.DeprecatedAt = nil
	if plan.Status == "" {
		plan.Status = model.SubscriptionPlanStatusActive
	}
	if err := checkPlanDescription(plan.Description); err != nil {
		return nil, err
	}
	conditions, err := normalizeConditions(plan.Conditions)
	if err != nil {
		return nil, err
	}
	plan.Conditions = conditions
	plan.SetLegacyLimit()

	if err := s.planRepo.CreateWithPricing(plan, pricing); err != nil {
		return nil, planStorageError(err)
	}
	if s.auditRepo != nil {
		_ = s.auditRepo.Record("CREATE", plan.UUID, "subscription_plan", orgUUID, actor)
	}
	return plan, nil
}

// GetPlan returns a subscription plan by handle
func (s *SubscriptionPlanService) GetPlan(handle, orgUUID string) (*model.SubscriptionPlan, error) {
	plan, err := s.planRepo.GetByHandleAndOrg(handle, orgUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperror.SubscriptionPlanNotFound.New()
		}
		return nil, err
	}
	if plan == nil {
		return nil, apperror.SubscriptionPlanNotFound.New()
	}
	return plan, nil
}

// GetUsage returns what offers or uses the plan: the REST APIs, publication drafts and publications
// that offer it, and how many subscriptions use it, which lock its name, conditions and expiry
// (model.SubscriptionPlanUsage.NameLocked, ConditionsLocked).
func (s *SubscriptionPlanService) GetUsage(plan *model.SubscriptionPlan) (*model.SubscriptionPlanUsage, error) {
	return s.planRepo.GetUsage(plan.UUID, plan.Handle, plan.OrganizationUUID)
}

// GetPlanNameMap returns a map of plan UUID to plan name for bulk lookup (avoids N+1 queries).
func (s *SubscriptionPlanService) GetPlanNameMap(planIDs []string, orgUUID string) (map[string]string, error) {
	return s.planRepo.GetByIDs(planIDs, orgUUID)
}

// ListPlans returns subscription plans for an organization with pagination, an
// optional name or handle search and an optional status ("" for any)
func (s *SubscriptionPlanService) ListPlans(orgUUID string, opts repository.ListOptions, status string) ([]*model.SubscriptionPlan, error) {
	return s.planRepo.ListByOrganization(orgUUID, opts, status)
}

// CountPlans returns the number of subscription plans in an organization that match
// the optional search and status ("" for any).
func (s *SubscriptionPlanService) CountPlans(orgUUID, search, status string) (int, error) {
	return s.planRepo.CountByOrganization(orgUUID, search, status)
}

// UpdatePlan updates a plan through the REST API. Changes aren't sent to API Portals, and subscribers are
// already on the plan, so:
//   - the name can't change while a publication draft or publication offers the plan, or it has
//     subscriptions;
//   - the conditions and expiry can't change while a publication offers it, or it has subscriptions.
//
// Attaching the plan to an API locks nothing: the API shows its current name. The description and
// status can always change. Pricing never changes. A deprecated plan can't change.
func (s *SubscriptionPlanService) UpdatePlan(handle, orgUUID, actor string, update *model.SubscriptionPlanUpdate) (*model.SubscriptionPlan, error) {
	existing, err := s.planRepo.GetByHandleAndOrg(handle, orgUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperror.SubscriptionPlanNotFound.New()
		}
		return nil, err
	}
	if existing == nil {
		return nil, apperror.SubscriptionPlanNotFound.New()
	}
	if existing.Deprecated() {
		return nil, apperror.SubscriptionPlanDeprecated.New(planDeprecatedMessage(existing.Name))
	}
	conditions, err := updatedConditions(existing, update)
	if err != nil {
		return nil, err
	}
	nameChanged := changesName(existing, update)
	valuesChanged := !sameConditions(existing.Conditions, conditions) || changesExpiry(existing, update)
	if nameChanged || valuesChanged {
		usage, err := s.planRepo.GetUsage(existing.UUID, existing.Handle, orgUUID)
		if err != nil {
			return nil, err
		}
		if nameChanged && usage.NameLocked() {
			return nil, apperror.SubscriptionPlanInUse.New(planNameLockedMessage(existing.Name))
		}
		if valuesChanged && usage.ConditionsLocked() {
			return nil, apperror.SubscriptionPlanInUse.New(planConditionsLockedMessage(existing.Name))
		}
	}
	if nameChanged {
		if err := s.checkNameFree(*update.Name, orgUUID, existing.UUID); err != nil {
			return nil, err
		}
	}
	return s.applyPlanUpdate(existing, orgUUID, actor, update, conditions)
}

// changesName reports whether the update changes the stored name. The new name is stored trimmed, so a
// name an earlier release stored with surrounding spaces changes when it is sent back as it was, and
// that change is checked (lock, uniqueness) like any other rename.
func changesName(existing *model.SubscriptionPlan, update *model.SubscriptionPlanUpdate) bool {
	return update.Name != nil && strings.TrimSpace(*update.Name) != existing.Name
}

// changesExpiry reports whether the update changes the plan's expiry: setting another time or
// clearing a set one. Times are compared to the second, so sending the stored expiry back, as read
// from a database that keeps less precision, isn't a change.
func changesExpiry(existing *model.SubscriptionPlan, update *model.SubscriptionPlanUpdate) bool {
	switch {
	case update.ExpiryTime != nil:
		return existing.ExpiryTime == nil ||
			!existing.ExpiryTime.Truncate(time.Second).Equal(update.ExpiryTime.Truncate(time.Second))
	case update.ClearExpiryTime:
		return existing.ExpiryTime != nil
	}
	return false
}

// updatedConditions returns the plan's conditions after the update, normalized. An old plan read from
// subscription_plan_limits equals the same limit sent as conditions, so saving it unchanged isn't a change.
func updatedConditions(existing *model.SubscriptionPlan, update *model.SubscriptionPlanUpdate) ([]model.SubscriptionPlanCondition, error) {
	current, err := normalizeConditions(existing.Conditions)
	if err != nil {
		// Keep a stored condition that no longer validates as it is.
		current = existing.Conditions
	}
	existing.Conditions = current
	switch {
	case update.Conditions != nil:
		return normalizeConditions(*update.Conditions)
	case update.RequestLimit != nil:
		return normalizeConditions(withRequestLimit(current, update.RequestLimit))
	case update.ClearLimit:
		return normalizeConditions(withRequestLimit(current, nil))
	default:
		return current, nil
	}
}

// applyPlanUpdate saves the update with the given conditions. Nothing is sent to gateways: a plan reaches a
// gateway with its subscriptions (plan_gateway_sync.go), and once it has subscriptions the values a gateway
// enforces (name, conditions, expiry) are locked.
func (s *SubscriptionPlanService) applyPlanUpdate(existing *model.SubscriptionPlan, orgUUID, actor string, update *model.SubscriptionPlanUpdate, conditions []model.SubscriptionPlanCondition) (*model.SubscriptionPlan, error) {
	if update.Name != nil {
		name := strings.TrimSpace(*update.Name)
		if name == "" {
			return nil, apperror.ValidationFailed.New("name is required")
		}
		existing.Name = name
	}
	if update.Description != nil {
		existing.Description = strings.TrimSpace(*update.Description)
		if err := checkPlanDescription(existing.Description); err != nil {
			return nil, err
		}
	}
	existing.Conditions = conditions
	existing.SetLegacyLimit()
	if update.ExpiryTime != nil {
		existing.ExpiryTime = update.ExpiryTime
	} else if update.ClearExpiryTime {
		existing.ExpiryTime = nil
	}
	if update.Status != nil {
		switch *update.Status {
		case model.SubscriptionPlanStatusActive, model.SubscriptionPlanStatusInactive:
			existing.Status = *update.Status
		default:
			return nil, apperror.ValidationFailed.New(fmt.Sprintf("invalid status: %s", *update.Status))
		}
	}

	existing.UpdatedBy = actor
	if err := s.planRepo.Update(existing); err != nil {
		if errors.Is(err, repository.ErrPlanDeprecated) {
			return nil, apperror.SubscriptionPlanDeprecated.New(planDeprecatedMessage(existing.Name))
		}
		return nil, planStorageError(err)
	}
	if s.auditRepo != nil {
		_ = s.auditRepo.Record("UPDATE", existing.UUID, "subscription_plan", orgUUID, actor)
	}
	s.sendPlanToItsGateways(orgUUID, existing.UUID)
	return existing, nil
}

// sendPlanToItsGateways sends a changed plan to the gateways that already hold it, those of the
// artifacts with subscriptions on it, so they enforce its current version. A plan with subscriptions
// can't change what a gateway enforces through the REST API, but an API Portal's plan event and a
// status change can still change it. Other gateways get the plan with its first subscription there.
func (s *SubscriptionPlanService) sendPlanToItsGateways(orgUUID, planUUID string) {
	if s.gatewayEvents == nil || s.planRepo == nil {
		return
	}
	gateways, err := s.planRepo.GatewaysWithSubscriptionsOnPlan(planUUID, orgUUID)
	if err != nil {
		if s.slogger != nil {
			s.slogger.Warn("Could not find the gateways that hold the changed plan", "planId", planUUID, "error", err)
		}
		return
	}
	sendPlansToGateways(s.planRepo, s.gatewayEvents, s.slogger, orgUUID, []string{planUUID}, gateways)
}

// checkPlanDescription refuses a description longer than the column holds.
func checkPlanDescription(description string) error {
	if utf8.RuneCountInString(description) > model.MaxSubscriptionPlanDescriptionChars {
		return apperror.ValidationFailed.New(fmt.Sprintf("description must be at most %d characters", model.MaxSubscriptionPlanDescriptionChars))
	}
	return nil
}

// truncateRunes cuts s to at most n characters.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// gatewayThrottleUnits maps platform-api time units to the names gateways use for a plan's throttle
// unit (Min, Hour, Day, Month), which subscription-validation v1 reads.
var gatewayThrottleUnits = map[string]string{
	constants.ThrottleLimitUnitMinute: "Min",
	constants.ThrottleLimitUnitHour:   "Hour",
	constants.ThrottleLimitUnitDay:    "Day",
	constants.ThrottleLimitUnitMonth:  "Month",
}

// gatewayThrottleUnit converts a time unit for gateways. Unknown values are passed through.
func gatewayThrottleUnit(unit string) string {
	if gw, ok := gatewayThrottleUnits[strings.ToUpper(unit)]; ok {
		return gw
	}
	return unit
}

// planStorageError reports a database not yet upgraded for conditions with a clear message.
func planStorageError(err error) error {
	switch {
	case errors.Is(err, repository.ErrPlanConditionsTableMissing):
		return apperror.SubscriptionPlanConditionsUnsupported.Wrap(err,
			"Only request limits can be saved until the database is upgraded for subscription plan conditions.").WithLogMessage(err.Error())
	case errors.Is(err, repository.ErrPlanDescriptionColumnMissing):
		return apperror.SubscriptionPlanConditionsUnsupported.Wrap(err,
			"A plan description can be saved only after the database is upgraded for subscription plan conditions.").WithLogMessage(err.Error())
	case errors.Is(err, repository.ErrPlanLegacyWindowTooLarge):
		return apperror.ValidationFailed.Wrap(err,
			"A request window's time amount must be at most 2147483647 until the database is upgraded for subscription plan conditions.").WithLogMessage(err.Error())
	case errors.Is(err, repository.ErrPlanLifecycleColumnsMissing):
		return apperror.SubscriptionPlanConditionsUnsupported.Wrap(err,
			"A plan can be deprecated only after the database is upgraded for subscription plan conditions.").WithLogMessage(err.Error())
	}
	return err
}

// DeletePlan deletes a subscription plan through the REST API, only while nothing offers or uses it:
// no REST API or MCP proxy offers it, no publication draft or publication offers it, and it has no
// subscriptions (409 SUBSCRIPTION_PLAN_IN_USE otherwise; deprecate such a plan instead). The gateways
// of the organization are told the plan is deleted.
func (s *SubscriptionPlanService) DeletePlan(handle, orgUUID, actor string) error {
	existing, err := s.GetPlan(handle, orgUUID)
	if err != nil {
		return err
	}
	usage, err := s.planRepo.GetUsage(existing.UUID, existing.Handle, orgUUID)
	if err != nil {
		return err
	}
	if usage.InUse() {
		return apperror.SubscriptionPlanInUse.New(planInUseMessage(existing.Name))
	}
	return s.deletePlanWithReferences(existing, orgUUID, actor)
}

// DeprecatePlan deprecates a subscription plan through the REST API, so the subscriptions on it keep
// working: a deprecated plan stays, read only; it can't be changed, attached, offered or subscribed to
// again, and the APIs and publications that offer it keep it until it is removed from them. Gateways
// aren't told: they keep the plan for its subscriptions. Deprecating a deprecated plan changes nothing.
// It returns the plan as it is after the change.
func (s *SubscriptionPlanService) DeprecatePlan(handle, orgUUID, actor string) (*model.SubscriptionPlan, error) {
	existing, err := s.GetPlan(handle, orgUUID)
	if err != nil {
		return nil, err
	}
	if err := s.deprecate(existing, orgUUID, actor, nil); err != nil {
		return nil, err
	}
	return s.GetPlan(handle, orgUUID)
}

// deletePlanWithReferences deletes a plan and its references in one transaction
// (SubscriptionPlanRepo.DeleteWithReferences), then tells the organization's gateways the plan is
// deleted. DeletePlan calls it only once nothing uses the plan; DeletePlanFromWebhook only for a plan
// nothing uses here.
func (s *SubscriptionPlanService) deletePlanWithReferences(plan *model.SubscriptionPlan, orgUUID, actor string) error {
	deleted, err := s.planRepo.DeleteWithReferences(plan.UUID, plan.Handle, orgUUID)
	if err != nil {
		return err
	}
	if !deleted {
		// A concurrent delete removed it first.
		return nil
	}
	if s.auditRepo != nil {
		_ = s.auditRepo.Record("DELETE", plan.UUID, "subscription_plan", orgUUID, actor)
	}
	s.slogger.Info("Subscription plan deleted", "orgId", orgUUID, "plan", plan.Handle, "actor", actor)
	s.broadcastPlanDeleted(orgUUID, plan)
	return nil
}

// broadcastPlanDeleted sends subscriptionPlan.deleted to every gateway of the organization, so one that
// still holds the plan drops it.
func (s *SubscriptionPlanService) broadcastPlanDeleted(orgUUID string, plan *model.SubscriptionPlan) {
	if s.gatewayEvents == nil || s.gatewayRepo == nil {
		return
	}
	gateways, err := s.gatewayRepo.GetByOrganizationID(orgUUID)
	if err != nil {
		s.slogger.Warn("Failed to load gateways to send a subscription plan deletion", "orgId", orgUUID, "error", err)
		return
	}
	event := &model.SubscriptionPlanDeletedEvent{PlanId: plan.UUID, Handle: plan.Handle, PlanName: plan.Name}
	for _, gw := range gateways {
		if gw == nil || gw.ID == "" {
			continue
		}
		if err := s.gatewayEvents.BroadcastSubscriptionPlanDeletedEvent(gw.ID, event); err != nil {
			s.slogger.Warn("Failed to send a subscription plan deletion", "gatewayId", gw.ID, "error", err)
		}
	}
}

// planInUseMessage refuses deleting a plan in use, for example "The plan Gold is in use and can't be
// deleted. Deprecate it instead."
func planInUseMessage(name string) string {
	return fmt.Sprintf("The plan %s is in use and can't be deleted. Deprecate it instead.", name)
}

// deprecate marks the plan deprecated now. sourceChangedAt is when an API Portal deprecated it, by the
// portal's clock (nil for a deprecation made here).
func (s *SubscriptionPlanService) deprecate(plan *model.SubscriptionPlan, orgUUID, actor string, sourceChangedAt *time.Time) error {
	if plan.Deprecated() {
		return nil
	}
	now := time.Now().UTC()
	deprecated, err := s.planRepo.Deprecate(plan.UUID, orgUUID, actor, now, sourceChangedAt)
	if err != nil {
		return planStorageError(err)
	}
	if !deprecated {
		// A concurrent request deprecated it first, or, for a portal deprecation, the plan changed at the
		// portal after it (out of date).
		return nil
	}
	plan.DeprecatedAt = &now
	if s.auditRepo != nil {
		_ = s.auditRepo.Record("DEPRECATE", plan.UUID, "subscription_plan", orgUUID, actor)
	}
	s.slogger.Info("Subscription plan deprecated", "orgId", orgUUID, "plan", plan.Handle, "actor", actor)
	return nil
}

// planDeprecatedMessage refuses changing, attaching, offering or subscribing to a deprecated plan,
// for example "The plan Gold is deprecated. Create a new plan instead."
func planDeprecatedMessage(name string) string {
	return fmt.Sprintf("The plan %s is deprecated. Create a new plan instead.", name)
}

// planNameLockedMessage refuses renaming a plan that a portal offers (in a draft or a publication) or
// that has subscriptions.
func planNameLockedMessage(name string) string {
	return fmt.Sprintf("The plan %s is offered on an API Portal or has subscriptions. To change its name, create a new plan.", name)
}

// planConditionsLockedMessage refuses changing the conditions or expiry of a plan that is published to
// an API Portal or has subscriptions.
func planConditionsLockedMessage(name string) string {
	return fmt.Sprintf("The plan %s is published to an API Portal or has subscriptions. To change its conditions or expiry, create a new plan.", name)
}

// UpsertPlanFromWebhook applies a plan created or changed in the API Portal.
//   - A new plan is created with its pricing, dated when the portal made it, so a later deletion
//     event isn't mistaken for the deletion of an older plan with the same handle. Its origin is
//     api-portal.
//   - An event older than the plan's last change at the portal (SourceChangedAt) is out of date and
//     changes nothing, so events applied out of order can't bring back an older plan.
//   - A deprecated plan doesn't change.
//   - An existing plan must keep its pricing (reconcilePricing); its name, description and conditions
//     are updated when they differ, so an echo of a change made here changes nothing.
//
// Portals that predate conditions send only request limits (requestWindows); those change only the
// request-count condition (portalConditions). Meters used by the prices must already exist here.
func (s *SubscriptionPlanService) UpsertPlanFromWebhook(orgUUID, handle, name, description string, conditions *[]model.SubscriptionPlanCondition, requestWindows []model.ConditionWindow, pricing *model.SubscriptionPlanPricing, occurredAt time.Time) (*model.SubscriptionPlan, error) {
	// Stored trimmed, so compare trimmed: a name with edge spaces would otherwise update on every event.
	name = strings.TrimSpace(name)
	// A portal on SQLite may hold a longer description than the column; keep the plan in sync.
	description = truncateRunes(strings.TrimSpace(description), model.MaxSubscriptionPlanDescriptionChars)
	if pricing != nil {
		if s.meterRepo == nil || s.pricingRepo == nil {
			return nil, apperror.Internal.New().WithLogMessage("plan pricing storage is not configured")
		}
		if err := checkPricedMeters(s.meterRepo, orgUUID, pricing); err != nil {
			return nil, err
		}
		pricing.CreatedAt = occurredAt.UTC()
	}
	existing, err := s.planRepo.GetByHandleAndOrg(handle, orgUUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if existing == nil {
		planConditions, err := portalConditions(nil, conditions, requestWindows)
		if err != nil {
			return nil, err
		}
		changedAt := occurredAt.UTC()
		plan := &model.SubscriptionPlan{
			Handle:              handle,
			Name:                name,
			Description:         description,
			DescriptionOptional: true,
			Conditions:          planConditions,
			CreatedAt:           changedAt,
			Origin:              model.SubscriptionPlanOriginAPIPortal,
			SourceChangedAt:     &changedAt,
		}
		s.warnIfNameTaken(name, orgUUID, "")
		created, err := s.createPlan(orgUUID, "", plan, pricing)
		if err == nil || !apperror.SubscriptionPlanExists.Is(err) {
			return created, err
		}
		// A concurrent delivery created it first: reconcile against that copy instead.
		if existing, err = s.planRepo.GetByHandleAndOrg(handle, orgUUID); err != nil {
			return nil, err
		}
	}
	if existing.Deprecated() {
		s.slogger.Info("Ignoring an API Portal change to a deprecated subscription plan", "orgId", orgUUID, "plan", handle)
		return existing, nil
	}
	if err := s.reconcilePricing(existing, orgUUID, pricing); err != nil {
		return nil, err
	}
	if existing.SourceChangedAt != nil && occurredAt.Before(*existing.SourceChangedAt) {
		s.slogger.Info("Ignoring an out-of-date API Portal change to a subscription plan", "orgId", orgUUID, "plan", handle,
			"occurredAt", occurredAt, "lastChangedAt", existing.SourceChangedAt)
		return existing, nil
	}

	current, err := updatedConditions(existing, &model.SubscriptionPlanUpdate{})
	if err != nil {
		return nil, err
	}
	planConditions, err := portalConditions(current, conditions, requestWindows)
	if err != nil {
		return nil, err
	}
	update := &model.SubscriptionPlanUpdate{Conditions: &planConditions}
	changed := false
	if existing.Name != name {
		update.Name = &name
		changed = true
		s.warnIfNameTaken(name, orgUUID, existing.UUID)
	}
	if existing.Description != description {
		update.Description = &description
		changed = true
	}
	if !sameConditions(current, planConditions) {
		changed = true
	}
	if !changed {
		return existing, nil
	}
	// The change comes from the portal itself, so UpdatePlan's rule that a plan offered or used keeps
	// its name, conditions and expiry does not apply.
	existing.DescriptionOptional = true
	changedAt := occurredAt.UTC()
	existing.SourceChangedAt = &changedAt
	return s.applyPlanUpdate(existing, orgUUID, "", update, planConditions)
}

// portalConditions returns the conditions a portal event gives the plan: the event's conditions, or,
// from an older portal, the current ones with only the request-count condition replaced by its limits
// (keeping onExceed, which that portal can't set).
func portalConditions(current []model.SubscriptionPlanCondition, conditions *[]model.SubscriptionPlanCondition, requestWindows []model.ConditionWindow) ([]model.SubscriptionPlanCondition, error) {
	if conditions != nil {
		return normalizeConditions(*conditions)
	}
	if len(requestWindows) == 0 {
		return normalizeConditions(withRequestLimit(current, nil))
	}
	stopOnQuotaReach := true
	if c := model.FindCondition(current, model.ConditionTypeRequestCount); c != nil {
		var params model.ConditionLimits
		if err := json.Unmarshal(c.Params, &params); err == nil {
			stopOnQuotaReach = params.OnExceed != model.ConditionOnExceedAllow
		} else {
			slog.Warn("Stored request-count condition params are unreadable; the synced limit rejects requests over it",
				"condition", c.ID, "error", err)
		}
	}
	requestLimit := model.NewRequestCountCondition(requestWindows, stopOnQuotaReach)
	return normalizeConditions(withRequestLimit(current, &requestLimit))
}

// reconcilePricing accepts an event for a plan that is already here only when it carries the
// pricing the plan has: both free, or the same pricing. Every event of an API Portal plan carries
// the pricing the plan was created with, and the plan here was made from the first of them. So
// other pricing (a free plan here included) can only mean another plan with the same handle, made
// in the Management Portal or in another API Portal. That event is refused with a conflict, and
// nothing changes.
func (s *SubscriptionPlanService) reconcilePricing(plan *model.SubscriptionPlan, orgUUID string, pricing *model.SubscriptionPlanPricing) error {
	var stored *model.SubscriptionPlanPricing
	if s.pricingRepo != nil {
		var err error
		if stored, err = s.pricingRepo.GetByPlan(plan.UUID, orgUUID); err != nil {
			return err
		}
	}
	if stored == nil && pricing == nil {
		return nil
	}
	if stored != nil && pricing != nil && pricingKey(portalPricing(stored)) == pricingKey(portalPricing(pricing)) {
		return nil
	}
	return apperror.SubscriptionPlanPricingLocked.New().
		WithLogMessage(fmt.Sprintf("plan event for %q carries other pricing than the plan has", plan.Handle))
}

// DeletePlanFromWebhook follows a plan deletion the API Portal reported (subscription_plan.deleted).
// The portal deletes only a plan nothing uses there; here the plan is deleted too when nothing offers or
// uses it, and deprecated otherwise, so the subscriptions on it keep working.
//   - A plan that is gone counts as deleted, so a repeated delivery succeeds.
//   - A plan created after occurredAt is a newer plan with the same handle (made again through the
//     REST API); the deletion was of the older one, so the newer plan is kept.
//   - A deletion older than the plan's last change at the portal is out of date and changes nothing.
func (s *SubscriptionPlanService) DeletePlanFromWebhook(orgUUID, handle string, occurredAt time.Time) error {
	existing, err := s.planRepo.GetByHandleAndOrg(handle, orgUUID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && existing == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.CreatedAt.After(occurredAt) {
		s.slogger.Info("Ignoring the deletion of an older subscription plan with the same handle", "orgId", orgUUID, "plan", handle)
		return nil
	}
	if existing.SourceChangedAt != nil && occurredAt.Before(*existing.SourceChangedAt) {
		s.slogger.Info("Ignoring an out-of-date API Portal deletion of a subscription plan", "orgId", orgUUID, "plan", handle)
		return nil
	}
	usage, err := s.planRepo.GetUsage(existing.UUID, existing.Handle, orgUUID)
	if err != nil {
		return err
	}
	if !usage.InUse() {
		return s.deletePlanWithReferences(existing, orgUUID, "")
	}
	changedAt := occurredAt.UTC()
	return s.deprecate(existing, orgUUID, "", &changedAt)
}

// DeprecatePlanFromWebhook follows a plan deprecated in the API Portal (subscription_plan.deprecated)
// by deprecating it here; it keeps its API offers and subscriptions.
//   - A plan that is gone or already deprecated counts as deprecated, so a repeated delivery succeeds.
//   - A plan created after occurredAt is a newer plan with the same handle; it is kept.
//   - A deprecation older than the plan's last change at the portal is out of date and changes nothing.
func (s *SubscriptionPlanService) DeprecatePlanFromWebhook(orgUUID, handle string, occurredAt time.Time) error {
	existing, err := s.planRepo.GetByHandleAndOrg(handle, orgUUID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && existing == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	if existing.CreatedAt.After(occurredAt) {
		s.slogger.Info("Ignoring the deprecation of an older subscription plan with the same handle", "orgId", orgUUID, "plan", handle)
		return nil
	}
	if existing.SourceChangedAt != nil && occurredAt.Before(*existing.SourceChangedAt) {
		s.slogger.Info("Ignoring an out-of-date API Portal deprecation of a subscription plan", "orgId", orgUUID, "plan", handle)
		return nil
	}
	changedAt := occurredAt.UTC()
	return s.deprecate(existing, orgUUID, "", &changedAt)
}
