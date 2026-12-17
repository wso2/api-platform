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
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// SubscriptionService handles application-level subscription business logic
type SubscriptionService struct {
	apiRepo          repository.APIRepository
	artifactRepo     repository.ArtifactRepository
	subscriptionRepo repository.SubscriptionRepository
	planRepo         repository.SubscriptionPlanRepository
	orgRepo          repository.OrganizationRepository
	gatewayEvents    *GatewayEventsService
	auditRepo        repository.AuditRepository
	billingRepo      repository.SubscriptionBillingRepository
	slogger          *slog.Logger
}

// SetBillingRepository sets where the billing state of paid subscriptions is kept.
func (s *SubscriptionService) SetBillingRepository(repo repository.SubscriptionBillingRepository) {
	s.billingRepo = repo
}

// billingOf returns the billing state of a subscription, or nil for a free one. A read failure is
// returned as an error: treated as a free subscription, an unpaid one would be sent to the gateways
// as active. Callers read it before making a change, so a failed read changes nothing.
func (s *SubscriptionService) billingOf(subscriptionUUID, orgUUID string) (*model.SubscriptionBilling, error) {
	if s.billingRepo == nil {
		return nil, nil
	}
	billing, err := s.billingRepo.Get(subscriptionUUID, orgUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the billing state of subscription %s: %w", subscriptionUUID, err)
	}
	return billing, nil
}

// GetBillingMany returns the billing state of the given subscriptions that are paid, by
// subscription UUID, for the read-only `billing` in subscription responses.
func (s *SubscriptionService) GetBillingMany(subscriptionUUIDs []string, orgUUID string) (map[string]*model.SubscriptionBilling, error) {
	if s.billingRepo == nil || len(subscriptionUUIDs) == 0 {
		return map[string]*model.SubscriptionBilling{}, nil
	}
	return s.billingRepo.GetMany(subscriptionUUIDs, orgUUID)
}

// withBilling adds a paid subscription's billing ids and gateway status to a subscription.updated
// event.
func withBilling(event *model.SubscriptionUpdatedEvent, billing *model.SubscriptionBilling) *model.SubscriptionUpdatedEvent {
	if billing != nil {
		event.BillingCustomerId = billing.CustomerID
		event.BillingSubscriptionId = billing.SubscriptionID
		event.Status = model.GatewayStatus(model.SubscriptionStatus(event.Status), billing)
	}
	return event
}

// NewSubscriptionService creates a new subscription service
func NewSubscriptionService(
	apiRepo repository.APIRepository,
	artifactRepo repository.ArtifactRepository,
	subscriptionRepo repository.SubscriptionRepository,
	planRepo repository.SubscriptionPlanRepository,
	orgRepo repository.OrganizationRepository,
	gatewayEvents *GatewayEventsService,
	auditRepo repository.AuditRepository,
	slogger *slog.Logger,
) *SubscriptionService {
	if slogger == nil {
		slogger = slog.Default()
	}
	return &SubscriptionService{
		apiRepo:          apiRepo,
		artifactRepo:     artifactRepo,
		subscriptionRepo: subscriptionRepo,
		planRepo:         planRepo,
		orgRepo:          orgRepo,
		gatewayEvents:    gatewayEvents,
		auditRepo:        auditRepo,
		slogger:          slogger,
	}
}

// ResolveOrgHandle returns the organization handle for display (organizationId in
// responses should be the handle, not the internal UUID).
func (s *SubscriptionService) ResolveOrgHandle(orgUUID string) string {
	if orgUUID == "" {
		return ""
	}
	org, err := s.orgRepo.GetOrganizationByUUID(orgUUID)
	if err != nil || org == nil {
		return orgUUID // fallback to UUID if lookup fails
	}
	return org.Handle
}

// resolveArtifactUUIDByKind resolves an artifact handle to its UUID within the table
// backing the given kind (e.g. RestApi, LlmProvider). Used when creating a subscription,
// where the caller specifies the kind so the handle is resolved against exactly one table.
func (s *SubscriptionService) resolveArtifactUUIDByKind(apiId, kind, orgUUID string) (string, error) {
	if apiId == "" || kind == "" {
		return "", apperror.ArtifactNotFound.New()
	}
	metadata, err := s.artifactRepo.GetAPIMetadataByHandleAndKind(apiId, kind, orgUUID)
	if err != nil {
		return "", fmt.Errorf("failed to resolve artifact by handle and kind: %w", err)
	}
	if metadata == nil {
		return "", apperror.ArtifactNotFound.New()
	}
	return metadata.ID, nil
}

// resolveAPIUUID resolves apiId (handle or UUID) to rest_apis.uuid for the organization
func (s *SubscriptionService) resolveAPIUUID(apiId, orgUUID string) (string, error) {
	if apiId == "" {
		return "", apperror.ArtifactNotFound.New()
	}
	apiModel, err := s.apiRepo.GetAPIByUUID(apiId, orgUUID)
	if err != nil {
		if !apperror.RESTAPINotFound.Is(err) {
			return "", fmt.Errorf("failed to resolve API by UUID: %w", err)
		}
	} else if apiModel != nil {
		return apiModel.ID, nil
	}

	metadata, err := s.artifactRepo.GetAPIMetadataByHandle(apiId, orgUUID)
	if err != nil {
		if apperror.RESTAPINotFound.Is(err) {
			return "", apperror.ArtifactNotFound.New()
		}
		return "", fmt.Errorf("failed to resolve API by handle: %w", err)
	}
	if metadata == nil {
		return "", apperror.ArtifactNotFound.New()
	}
	return metadata.ID, nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ResolveArtifactHandleAndKind returns the artifact handle and kind for display. apiId in
// responses should be the handle (not the internal UUID); kind identifies the artifact type.
// Resolves across all artifact kinds, so it works for REST APIs, LLM providers/proxies, etc.
func (s *SubscriptionService) ResolveArtifactHandleAndKind(artifactUUID, orgUUID string) (handle, kind string) {
	if artifactUUID == "" {
		return "", ""
	}
	art, err := s.artifactRepo.GetByUUID(artifactUUID, orgUUID)
	if err != nil || art == nil {
		return artifactUUID, "" // fallback to UUID if lookup fails
	}
	return art.Handle, art.Type
}

// GetArtifactMetadataMap returns a map of artifact UUID to metadata (handle, kind) for bulk
// lookup across all artifact kinds (avoids N+1 queries).
func (s *SubscriptionService) GetArtifactMetadataMap(uuids []string, orgUUID string) (map[string]*model.APIMetadata, error) {
	return s.artifactRepo.GetMetadataByUUIDs(uuids, orgUUID)
}

// CreateSubscription creates a new subscription for an artifact of the given kind.
// apiId is the artifact handle; kind selects the artifact table it is resolved against.
// subscriberID identifies who the subscription is for (client-supplied, not a token
// identity); subscriptionToken, when non-empty, is the token imported from the
// API Portal (empty means generate one); actor is the authenticated caller's
// internal UUID, used for created_by/updated_by/audit.
func (s *SubscriptionService) CreateSubscription(apiId, kind, orgUUID string, subscriberID string, applicationId *string, subscriptionPlanId *string, subscriptionToken string, status string, actor string) (*model.Subscription, error) {
	return s.CreateSubscriptionWithBilling(apiId, kind, orgUUID, subscriberID, applicationId, subscriptionPlanId, subscriptionToken, status, actor, nil)
}

// CreateSubscriptionWithBilling is CreateSubscription with the billing state of a paid
// subscription (nil for a free one).
func (s *SubscriptionService) CreateSubscriptionWithBilling(apiId, kind, orgUUID string, subscriberID string, applicationId *string, subscriptionPlanId *string, subscriptionToken string, status string, actor string, billing *model.SubscriptionBilling) (*model.Subscription, error) {
	return s.createSubscription("", apiId, kind, orgUUID, subscriberID, applicationId, subscriptionPlanId, subscriptionToken, status, actor, billing)
}

// CreateSyncedSubscription creates the subscription the API Portal reports in a
// subscription.created event. The subscription takes the portal's subscription ID as its own, so
// later events find it by that ID, and a subscriber may hold several subscriptions to one API.
// created_by is model.SubscriptionCreatedByAPIPortal.
//
// The portal may deliver an event more than once. When a subscription with that ID already exists
// for the same API and subscriber, it is returned unchanged and nothing is sent to the gateways;
// when it belongs to another API or subscriber, SubscriptionExists is returned.
func (s *SubscriptionService) CreateSyncedSubscription(subscriptionID, apiHandle, kind, orgUUID, subscriberID string, applicationID, planHandle *string, subscriptionToken, status string, billing *model.SubscriptionBilling) (*model.Subscription, error) {
	subscriptionID = strings.TrimSpace(subscriptionID)
	if subscriptionID == "" {
		return nil, apperror.ValidationFailed.New("subscription_id is required")
	}
	if existing, err := s.existingSyncedSubscription(subscriptionID, apiHandle, kind, orgUUID, subscriberID); err != nil || existing != nil {
		return existing, err
	}
	sub, err := s.createSubscription(subscriptionID, apiHandle, kind, orgUUID, subscriberID, applicationID, planHandle, subscriptionToken, status, model.SubscriptionCreatedByAPIPortal, billing)
	if apperror.SubscriptionExists.Is(err) {
		// Another delivery of the same event inserted it first.
		if existing, findErr := s.existingSyncedSubscription(subscriptionID, apiHandle, kind, orgUUID, subscriberID); findErr != nil || existing != nil {
			return existing, findErr
		}
	}
	return sub, err
}

// existingSyncedSubscription returns the subscription with the given ID when it exists for the
// given API and subscriber, (nil, nil) when no subscription has that ID, and SubscriptionExists
// when one does for another API or subscriber.
func (s *SubscriptionService) existingSyncedSubscription(subscriptionID, apiHandle, kind, orgUUID, subscriberID string) (*model.Subscription, error) {
	existing, err := s.subscriptionRepo.GetByID(subscriptionID, orgUUID)
	if err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return nil, nil
		}
		return nil, err
	}
	apiUUID, err := s.resolveArtifactUUIDByKind(apiHandle, kind, orgUUID)
	if err != nil {
		return nil, err
	}
	if existing.ArtifactUUID != apiUUID || existing.SubscriberID != subscriberID {
		return nil, apperror.SubscriptionExists.New()
	}
	return existing, nil
}

// createSubscription creates a subscription. A non-empty subscriptionID is used as its ID, and
// then a subscriber may already hold others to the same API; an empty one generates an ID, and
// the subscriber may hold only one.
func (s *SubscriptionService) createSubscription(subscriptionID, apiId, kind, orgUUID string, subscriberID string, applicationId *string, subscriptionPlanId *string, subscriptionToken string, status string, actor string, billing *model.SubscriptionBilling) (*model.Subscription, error) {
	if billing != nil && (s.billingRepo == nil || !model.ValidBillingStatuses[billing.Status]) {
		return nil, apperror.ValidationFailed.New("invalid billing state")
	}
	apiUUID, err := s.resolveArtifactUUIDByKind(apiId, kind, orgUUID)
	if err != nil {
		return nil, err
	}
	st := model.SubscriptionStatusActive
	if status != "" {
		st = model.SubscriptionStatus(status)
		switch st {
		case model.SubscriptionStatusActive, model.SubscriptionStatusInactive, model.SubscriptionStatusRevoked:
		default:
			return nil, fmt.Errorf("invalid status: %s", status)
		}
	}

	if subscriberID == "" {
		return nil, apperror.ValidationFailed.New("subscriberId is required")
	}
	if subscriptionID == "" {
		exists, err := s.subscriptionRepo.ExistsByAPIAndSubscriber(apiUUID, subscriberID, orgUUID)
		if err != nil {
			return nil, err
		}
		if exists {
			return nil, apperror.SubscriptionExists.New()
		}
	}

	// subscriptionPlanId carries the API Portal subscription plan handle. Resolve it to the
	// plan's UUID, which is what the subscriptions.subscription_plan_uuid foreign key references.
	if subscriptionPlanId != nil && *subscriptionPlanId != "" {
		plan, err := s.planRepo.GetByHandleAndOrg(*subscriptionPlanId, orgUUID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, apperror.SubscriptionPlanNotFound.New()
			}
			return nil, err
		}
		if plan == nil {
			return nil, apperror.SubscriptionPlanNotFound.New()
		}
		if plan.Deprecated() {
			return nil, apperror.SubscriptionPlanDeprecated.New(planDeprecatedMessage(plan.Name))
		}
		subscriptionPlanId = &plan.UUID
	}

	// A non-empty subscriptionToken is the token imported from the API Portal (the
	// value shown to the user); the repository persists it as-is. When empty (interactive
	// creation), the repository generates a fresh token.
	sub := &model.Subscription{
		UUID:               subscriptionID,
		ArtifactUUID:       apiUUID,
		SubscriberID:       subscriberID,
		ApplicationID:      applicationId,
		SubscriptionPlanID: subscriptionPlanId,
		SubscriptionToken:  subscriptionToken,
		OrganizationUUID:   orgUUID,
		Status:             st,
		CreatedBy:          actor,
		UpdatedBy:          actor,
	}
	if err := s.subscriptionRepo.Create(sub); err != nil {
		return nil, err
	}
	_ = s.auditRepo.Record("CREATE", sub.UUID, "subscription", sub.OrganizationUUID, actor)
	if billing != nil {
		billing.SubscriptionUUID = sub.UUID
		billing.OrganizationUUID = orgUUID
		if err := s.billingRepo.Upsert(billing); err != nil {
			// The API Portal sends each event only once, so failing here would lose a subscription
			// that has been paid for. It is kept, and served without its billing state until a
			// later billing event stores one.
			s.slogger.Error("Failed to store the billing state of a paid subscription; it is served without it",
				"subscriptionId", sub.UUID, "error", err)
			billing = nil
		}
	}

	if s.gatewayEvents != nil {
		gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(apiUUID, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to load gateways for subscription.created broadcast", "apiUUID", apiUUID, "error", err)
		} else {
			var planID, appID string
			if sub.SubscriptionPlanID != nil {
				planID = *sub.SubscriptionPlanID
			}
			if sub.ApplicationID != nil {
				appID = *sub.ApplicationID
			}
			event := &model.SubscriptionCreatedEvent{
				ApiId:              sub.ArtifactUUID,
				SubscriptionId:     sub.UUID,
				ApplicationId:      appID,
				SubscriptionToken:  sub.SubscriptionToken,
				SubscriptionPlanId: planID,
				Status:             string(sub.Status),
			}
			if billing != nil {
				event.BillingCustomerId = billing.CustomerID
				event.BillingSubscriptionId = billing.SubscriptionID
				event.Status = model.GatewayStatus(sub.Status, billing)
			}
			// The subscription's plan first, so the gateway holds the plan it names (plan_gateway_sync.go).
			s.sendPlanToGateways(orgUUID, sub.SubscriptionPlanID, gateways)
			for _, gw := range gateways {
				if gw == nil || gw.ID == "" {
					continue
				}
				if err := s.gatewayEvents.BroadcastSubscriptionCreatedEvent(gw.ID, event); err != nil {
					s.slogger.Warn("Failed to broadcast subscription.created event",
						"gatewayId", gw.ID, "subscriptionId", sub.UUID, "error", err)
				}
			}
		}
	}

	return sub, nil
}

// Audit actions for the disclosure of a subscription token on a read. They are recorded
// alongside the CREATE/UPDATE/DELETE actions of the subscription itself, so one query over
// the audit table answers who read which subscription's token and who was refused one.
const (
	auditActionTokenRead       = "SUBSCRIPTION_TOKEN_READ"
	auditActionTokenReadDenied = "SUBSCRIPTION_TOKEN_READ_DENIED"
)

// RecordTokenRead records that a subscription's token was returned to its subscriber.
// Like every other audit write here, a failure is ignored rather than failing the read.
func (s *SubscriptionService) RecordTokenRead(subscriptionUUID, orgUUID, performedBy string) {
	_ = s.auditRepo.Record(auditActionTokenRead, subscriptionUUID, "subscription", orgUUID, performedBy)
}

// RecordTokenReadDenied records that a subscription was read by someone other than its
// subscriber, and the token therefore withheld. Correlating these against
// subscriptions.subscriber_id — both resolve through user_idp_references — shows which
// caller read which subscription's token.
func (s *SubscriptionService) RecordTokenReadDenied(subscriptionUUID, orgUUID, performedBy string) {
	_ = s.auditRepo.Record(auditActionTokenReadDenied, subscriptionUUID, "subscription", orgUUID, performedBy)
}

// GetSubscription returns a subscription by ID (and org)
func (s *SubscriptionService) GetSubscription(subscriptionId, orgUUID string) (*model.Subscription, error) {
	sub, err := s.subscriptionRepo.GetByID(subscriptionId, orgUUID)
	if err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return nil, apperror.SubscriptionNotFound.New()
		}
		return nil, err
	}
	if sub == nil {
		return nil, apperror.SubscriptionNotFound.New()
	}
	return sub, nil
}

// ListSubscriptionsByFilters returns subscriptions filtered by API, subscriber and/or application with pagination.
// It returns the list, total count matching filters, and any error.
func (s *SubscriptionService) ListSubscriptionsByFilters(orgUUID string, apiId *string, subscriberID *string, applicationID *string, status *string, limit, offset int) ([]*model.Subscription, int, error) {
	var apiUUID *string
	if apiId != nil && *apiId != "" {
		resolved, err := s.resolveAPIUUID(*apiId, orgUUID)
		if err != nil {
			return nil, 0, err
		}
		apiUUID = &resolved
	}
	list, err := s.subscriptionRepo.ListByFilters(orgUUID, apiUUID, subscriberID, applicationID, status, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	total, err := s.subscriptionRepo.CountByFilters(orgUUID, apiUUID, subscriberID, applicationID, status)
	if err != nil {
		return nil, 0, err
	}
	return list, total, nil
}

// FindSyncedSubscription finds the subscription an API Portal event is about. Subscriptions the
// webhook creates have the portal's subscription ID as their own, so it is looked up by that ID,
// and must belong to the event's API and subscriber.
//
// A subscription the webhook created before that has an ID of its own and an empty created_by.
// When no subscription has the portal's ID, the subscriber's only such subscription to the API,
// with the same application (or none), is used. When there are several, the event cannot be
// matched and (nil, nil) is returned, as it is when there is none.
func (s *SubscriptionService) FindSyncedSubscription(orgUUID, subscriptionID, apiHandle, kind, subscriberID string, applicationID *string) (*model.Subscription, error) {
	apiUUID, err := s.resolveArtifactUUIDByKind(apiHandle, kind, orgUUID)
	if err != nil {
		return nil, err
	}
	if id := strings.TrimSpace(subscriptionID); id != "" {
		sub, err := s.subscriptionRepo.GetByID(id, orgUUID)
		if err != nil && !apperror.SubscriptionNotFound.Is(err) {
			return nil, err
		}
		if err == nil && sub != nil {
			if sub.ArtifactUUID != apiUUID || sub.SubscriberID != subscriberID {
				s.slogger.Warn("API Portal event names a subscription of another API or subscriber; ignoring it",
					"subscriptionId", id)
				return nil, nil
			}
			return sub, nil
		}
	}
	if applicationID != nil && strings.TrimSpace(*applicationID) == "" {
		applicationID = nil
	}
	legacy, err := s.subscriptionRepo.ListSyncedByAPISubscriberAndApplication(apiUUID, subscriberID, applicationID, orgUUID, 2)
	if err != nil {
		return nil, err
	}
	switch len(legacy) {
	case 0:
		return nil, nil
	case 1:
		s.slogger.Info("Matched an API Portal event to a subscription created before subscription IDs were shared",
			"portalSubscriptionId", subscriptionID, "subscriptionId", legacy[0].UUID)
		return legacy[0], nil
	default:
		s.slogger.Warn("API Portal event matches several subscriptions created before subscription IDs were shared; it is not applied",
			"portalSubscriptionId", subscriptionID, "apiUUID", apiUUID)
		return nil, nil
	}
}

// UpdateSubscription updates a subscription (e.g. status). subscriberID must match the
// stored subscriber_id; actor is the authenticated caller's internal UUID, used for
// updated_by/audit.
func (s *SubscriptionService) UpdateSubscription(subscriptionId, orgUUID, subscriberID, status, actor string) (*model.Subscription, error) {
	sub, err := s.subscriptionRepo.GetByID(subscriptionId, orgUUID)
	if err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return nil, apperror.SubscriptionNotFound.New()
		}
		return nil, err
	}
	if sub == nil {
		return nil, apperror.SubscriptionNotFound.New()
	}
	if sub.SubscriberID != subscriberID {
		return nil, apperror.SubscriptionForbidden.New()
	}
	if status != "" {
		st := model.SubscriptionStatus(status)
		switch st {
		case model.SubscriptionStatusActive, model.SubscriptionStatusInactive, model.SubscriptionStatusRevoked:
			sub.Status = st
		default:
			return nil, fmt.Errorf("invalid status: %s", status)
		}
	}
	billing, err := s.billingOf(sub.UUID, orgUUID)
	if err != nil {
		return nil, err
	}
	sub.UpdatedBy = actor
	if err := s.subscriptionRepo.Update(sub); err != nil {
		return nil, err
	}
	_ = s.auditRepo.Record("UPDATE", sub.UUID, "subscription", sub.OrganizationUUID, actor)

	if s.gatewayEvents != nil {
		gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(sub.ArtifactUUID, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to load gateways for subscription.updated broadcast", "apiUUID", sub.ArtifactUUID, "error", err)
		} else {
			var planID, appID string
			if sub.SubscriptionPlanID != nil {
				planID = *sub.SubscriptionPlanID
			}
			if sub.ApplicationID != nil {
				appID = *sub.ApplicationID
			}
			event := withBilling(&model.SubscriptionUpdatedEvent{
				ApiId:              sub.ArtifactUUID,
				SubscriptionId:     sub.UUID,
				ApplicationId:      appID,
				SubscriptionToken:  sub.SubscriptionToken,
				SubscriptionPlanId: planID,
				Status:             string(sub.Status),
			}, billing)
			// The subscription's plan first, so the gateway holds the plan it names (plan_gateway_sync.go).
			s.sendPlanToGateways(orgUUID, sub.SubscriptionPlanID, gateways)
			for _, gw := range gateways {
				if gw == nil || gw.ID == "" {
					continue
				}
				if err := s.gatewayEvents.BroadcastSubscriptionUpdatedEvent(gw.ID, event); err != nil {
					s.slogger.Warn("Failed to broadcast subscription.updated event",
						"gatewayId", gw.ID, "subscriptionId", sub.UUID, "error", err)
				}
			}
		}
	}

	return sub, nil
}

// ApplyBillingFromWebhook stores the billing state the API Portal reports for a paid subscription
// (subscription.billing_updated) and sends it to the gateways. A state older than the stored one is
// ignored.
func (s *SubscriptionService) ApplyBillingFromWebhook(orgUUID, subscriptionID, apiHandle, kind, subscriberID string, applicationID *string, billing *model.SubscriptionBilling) error {
	if s.billingRepo == nil {
		return apperror.ValidationFailed.New("billing is not supported")
	}
	if billing == nil || !model.ValidBillingStatuses[billing.Status] {
		return apperror.ValidationFailed.New("invalid billing state")
	}
	sub, err := s.FindSyncedSubscription(orgUUID, subscriptionID, apiHandle, kind, subscriberID, applicationID)
	if err != nil {
		return err
	}
	if sub == nil {
		return apperror.SubscriptionNotFound.New()
	}
	current, err := s.billingOf(sub.UUID, orgUUID)
	if err != nil {
		return err
	}
	if current != nil && billing.UpdatedAt.Before(current.UpdatedAt) {
		s.slogger.Info("Ignoring a stale subscription billing event", "subscriptionId", sub.UUID)
		return nil
	}
	billing.SubscriptionUUID = sub.UUID
	billing.OrganizationUUID = orgUUID
	if err := s.billingRepo.Upsert(billing); err != nil {
		return err
	}
	// The billing state comes from the payment flow, not from a user action, so no actor is recorded.
	if s.auditRepo != nil {
		_ = s.auditRepo.Record("UPDATE", sub.UUID, "subscription_billing", orgUUID, "")
	}

	if s.gatewayEvents != nil {
		gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(sub.ArtifactUUID, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to load gateways for subscription.updated broadcast", "apiUUID", sub.ArtifactUUID, "error", err)
			return nil
		}
		var planID, appID string
		if sub.SubscriptionPlanID != nil {
			planID = *sub.SubscriptionPlanID
		}
		if sub.ApplicationID != nil {
			appID = *sub.ApplicationID
		}
		event := withBilling(&model.SubscriptionUpdatedEvent{
			ApiId:              sub.ArtifactUUID,
			SubscriptionId:     sub.UUID,
			ApplicationId:      appID,
			SubscriptionToken:  sub.SubscriptionToken,
			SubscriptionPlanId: planID,
			Status:             string(sub.Status),
		}, billing)
		// The subscription's plan first, so the gateway holds the plan it names (plan_gateway_sync.go).
		s.sendPlanToGateways(orgUUID, sub.SubscriptionPlanID, gateways)
		for _, gw := range gateways {
			if gw == nil || gw.ID == "" {
				continue
			}
			if err := s.gatewayEvents.BroadcastSubscriptionUpdatedEvent(gw.ID, event); err != nil {
				s.slogger.Warn("Failed to broadcast subscription.updated event",
					"gatewayId", gw.ID, "subscriptionId", sub.UUID, "error", err)
			}
		}
	}
	return nil
}

// ChangePlan switches the subscription plan of an existing subscription and broadcasts the change
// to the gateways where the API is deployed. subscriberID must match the stored subscriber_id.
func (s *SubscriptionService) ChangePlan(subscriptionId, orgUUID, subscriberID, planHandle string) (*model.Subscription, error) {
	sub, err := s.subscriptionRepo.GetByID(subscriptionId, orgUUID)
	if err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return nil, apperror.SubscriptionNotFound.New()
		}
		return nil, err
	}
	if sub == nil {
		return nil, apperror.SubscriptionNotFound.New()
	}
	if sub.SubscriberID != subscriberID {
		return nil, apperror.SubscriptionForbidden.New()
	}

	// planHandle carries the API Portal subscription plan handle. Resolve it to the plan's
	// UUID, which is what the subscriptions.subscription_plan_uuid foreign key references.
	planRecord, err := s.planRepo.GetByHandleAndOrg(planHandle, orgUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apperror.SubscriptionPlanNotFound.New()
		}
		return nil, err
	}
	if planRecord == nil {
		return nil, apperror.SubscriptionPlanNotFound.New()
	}
	if planRecord.Deprecated() && (sub.SubscriptionPlanID == nil || *sub.SubscriptionPlanID != planRecord.UUID) {
		return nil, apperror.SubscriptionPlanDeprecated.New(planDeprecatedMessage(planRecord.Name))
	}
	billing, err := s.billingOf(sub.UUID, orgUUID)
	if err != nil {
		return nil, err
	}
	plan := planRecord.UUID
	sub.SubscriptionPlanID = &plan
	if err := s.subscriptionRepo.Update(sub); err != nil {
		return nil, err
	}
	if s.auditRepo != nil {
		// A webhook carries no user, so the record has no actor.
		_ = s.auditRepo.Record("CHANGE_PLAN", sub.UUID, "subscription", orgUUID, "")
	}

	if s.gatewayEvents != nil {
		gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(sub.ArtifactUUID, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to load gateways for subscription plan change broadcast",
				"apiId", sub.ArtifactUUID, "subscriptionId", sub.UUID, "error", err)
		} else {
			event := withBilling(&model.SubscriptionUpdatedEvent{
				ApiId:              sub.ArtifactUUID,
				SubscriptionId:     sub.UUID,
				ApplicationId:      derefString(sub.ApplicationID),
				SubscriptionToken:  sub.SubscriptionToken,
				SubscriptionPlanId: derefString(sub.SubscriptionPlanID),
				Status:             string(sub.Status),
			}, billing)
			// The subscription's plan first, so the gateway holds the plan it names (plan_gateway_sync.go).
			s.sendPlanToGateways(orgUUID, sub.SubscriptionPlanID, gateways)
			for _, gw := range gateways {
				if gw == nil || gw.ID == "" {
					continue
				}
				if err := s.gatewayEvents.BroadcastSubscriptionUpdatedEvent(gw.ID, event); err != nil {
					s.slogger.Warn("Failed to broadcast subscription plan change event",
						"gatewayId", gw.ID, "subscriptionId", sub.UUID, "error", err)
				}
			}
		}
	}

	return sub, nil
}

// RegenerateToken rotates the subscription's token to the value provided by the API Portal
// (delivered encrypted in the subscription.token_regenerated event). The old token is invalidated;
// the new token is persisted (hashed + encrypted) and broadcast to the gateways where the API is
// deployed. subscriberID must match the stored subscriber_id.
func (s *SubscriptionService) RegenerateToken(subscriptionId, orgUUID, subscriberID, newToken string) (*model.Subscription, error) {
	if newToken == "" {
		return nil, apperror.ValidationFailed.New("subscription token is required")
	}
	sub, err := s.subscriptionRepo.GetByID(subscriptionId, orgUUID)
	if err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return nil, apperror.SubscriptionNotFound.New()
		}
		return nil, err
	}
	if sub == nil {
		return nil, apperror.SubscriptionNotFound.New()
	}
	if sub.SubscriberID != subscriberID {
		return nil, apperror.SubscriptionForbidden.New()
	}

	billing, err := s.billingOf(sub.UUID, orgUUID)
	if err != nil {
		return nil, err
	}
	if err := s.subscriptionRepo.UpdateToken(subscriptionId, orgUUID, newToken); err != nil {
		return nil, err
	}
	sub.SubscriptionToken = newToken
	_ = s.auditRepo.Record("UPDATE", sub.UUID, "subscription", sub.OrganizationUUID, subscriberID)

	if s.gatewayEvents != nil {
		gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(sub.ArtifactUUID, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to load gateways for subscription token regeneration broadcast",
				"apiUUID", sub.ArtifactUUID, "subscriptionId", sub.UUID, "error", err)
		} else {
			event := withBilling(&model.SubscriptionUpdatedEvent{
				ApiId:              sub.ArtifactUUID,
				SubscriptionId:     sub.UUID,
				ApplicationId:      derefString(sub.ApplicationID),
				SubscriptionToken:  sub.SubscriptionToken,
				SubscriptionPlanId: derefString(sub.SubscriptionPlanID),
				Status:             string(sub.Status),
			}, billing)
			// The subscription's plan first, so the gateway holds the plan it names (plan_gateway_sync.go).
			s.sendPlanToGateways(orgUUID, sub.SubscriptionPlanID, gateways)
			for _, gw := range gateways {
				if gw == nil || gw.ID == "" {
					continue
				}
				if err := s.gatewayEvents.BroadcastSubscriptionUpdatedEvent(gw.ID, event); err != nil {
					s.slogger.Warn("Failed to broadcast subscription token regeneration event",
						"gatewayId", gw.ID, "subscriptionId", sub.UUID, "error", err)
				}
			}
		}
	}

	return sub, nil
}

// DeleteSubscription removes a subscription. subscriberID must match the stored
// subscriber_id; actor is the authenticated caller's internal UUID, used for audit.
func (s *SubscriptionService) DeleteSubscription(subscriptionId, orgUUID, subscriberID, actor string) error {
	sub, err := s.subscriptionRepo.GetByID(subscriptionId, orgUUID)
	if err != nil {
		if apperror.SubscriptionNotFound.Is(err) {
			return apperror.SubscriptionNotFound.New()
		}
		return err
	}
	if sub == nil {
		return apperror.SubscriptionNotFound.New()
	}
	if sub.SubscriberID != subscriberID {
		return apperror.SubscriptionForbidden.New()
	}

	if err := s.subscriptionRepo.Delete(subscriptionId, orgUUID); err != nil {
		return err
	}
	_ = s.auditRepo.Record("DELETE", subscriptionId, "subscription", orgUUID, actor)

	if s.gatewayEvents != nil {
		gateways, err := s.apiRepo.GetAPIGatewaysWithDetails(sub.ArtifactUUID, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to load gateways for subscription.deleted event",
				"apiId", sub.ArtifactUUID, "subscriptionId", sub.UUID, "error", err)
			return nil
		}
		event := &model.SubscriptionDeletedEvent{
			ApiId:             sub.ArtifactUUID,
			SubscriptionId:    sub.UUID,
			ApplicationId:     derefString(sub.ApplicationID),
			SubscriptionToken: sub.SubscriptionToken,
		}
		for _, gw := range gateways {
			if gw == nil || gw.ID == "" {
				continue
			}
			if err := s.gatewayEvents.BroadcastSubscriptionDeletedEvent(gw.ID, event); err != nil {
				s.slogger.Warn("Failed to broadcast subscription.deleted event",
					"gatewayId", gw.ID, "subscriptionId", sub.UUID, "error", err)
			}
		}
	}
	return nil
}

// sendPlanToGateways sends the subscription's plan to the gateways, before the subscription event,
// as subscriptionPlan.created (a gateway stores or replaces it). A subscription without a plan sends
// nothing.
func (s *SubscriptionService) sendPlanToGateways(orgUUID string, planUUID *string, gateways []*model.APIGatewayWithDetails) {
	if planUUID == nil || *planUUID == "" {
		return
	}
	sendPlansToGateways(s.planRepo, s.gatewayEvents, s.slogger, orgUUID, []string{*planUUID}, gatewayIDsOf(gateways))
}

// BackfillSubscriptionsToGateway sends the artifact's subscriptions (every status, as the gateway's own
// pull lists them) to a gateway it was just deployed to, each plan first, so subscriptions made before
// the deployment work there at once. A gateway stores or replaces each, so a redeployment that sends
// them again changes nothing.
func (s *SubscriptionService) BackfillSubscriptionsToGateway(artifactUUID, orgUUID, gatewayID string) {
	if s.gatewayEvents == nil || artifactUUID == "" || gatewayID == "" {
		return
	}
	const pageSize = 1000
	var subs []*model.Subscription
	for offset := 0; ; offset += pageSize {
		page, err := s.subscriptionRepo.ListByFilters(orgUUID, &artifactUUID, nil, nil, nil, pageSize, offset)
		if err != nil {
			s.slogger.Warn("Failed to list subscriptions to send to a gateway after deployment",
				"artifactId", artifactUUID, "gatewayId", gatewayID, "error", err)
			return
		}
		subs = append(subs, page...)
		if len(page) < pageSize {
			break
		}
	}
	if len(subs) == 0 {
		return
	}
	billing := map[string]*model.SubscriptionBilling{}
	if s.billingRepo != nil {
		ids := make([]string, len(subs))
		for i, sub := range subs {
			ids[i] = sub.UUID
		}
		found, err := s.billingRepo.GetMany(ids, orgUUID)
		if err != nil {
			s.slogger.Warn("Failed to read subscription billing to send to a gateway after deployment",
				"artifactId", artifactUUID, "gatewayId", gatewayID, "error", err)
			return
		}
		billing = found
	}
	planUUIDs := make([]string, 0, len(subs))
	for _, sub := range subs {
		planUUIDs = append(planUUIDs, derefString(sub.SubscriptionPlanID))
	}
	sendPlansToGateways(s.planRepo, s.gatewayEvents, s.slogger, orgUUID, planUUIDs, []string{gatewayID})
	for _, sub := range subs {
		b := billing[sub.UUID]
		event := &model.SubscriptionCreatedEvent{
			ApiId:              sub.ArtifactUUID,
			SubscriptionId:     sub.UUID,
			ApplicationId:      derefString(sub.ApplicationID),
			SubscriptionToken:  sub.SubscriptionToken,
			SubscriptionPlanId: derefString(sub.SubscriptionPlanID),
			Status:             string(sub.Status),
		}
		if b != nil {
			event.BillingCustomerId = b.CustomerID
			event.BillingSubscriptionId = b.SubscriptionID
			event.Status = model.GatewayStatus(sub.Status, b)
		}
		if err := s.gatewayEvents.BroadcastSubscriptionCreatedEvent(gatewayID, event); err != nil {
			s.slogger.Warn("Failed to send a subscription to a gateway after deployment",
				"gatewayId", gatewayID, "subscriptionId", sub.UUID, "error", err)
		}
	}
	s.slogger.Info("Sent existing subscriptions to a gateway after deployment",
		"artifactId", artifactUUID, "gatewayId", gatewayID, "subscriptions", len(subs))
}
