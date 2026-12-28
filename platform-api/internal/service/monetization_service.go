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
	"log/slog"
	"slices"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// MonetizationService keeps the copies of the meters made in the API Portal, which sends every
// change as a webhook event. A plan's pricing comes with the plan instead
// (SubscriptionPlanService.UpsertPlanFromWebhook).
//   - A change older than the stored copy is ignored, and every operation can be repeated safely.
//   - A meter that a plan's pricing here uses is not changed or deleted by an event, since that
//     plan's prices were made from it.
type MonetizationService struct {
	meterRepo   repository.MeterRepository
	pricingRepo repository.SubscriptionPlanPricingRepository
	auditRepo   repository.AuditRepository
	slogger     *slog.Logger
}

// SetAuditRepository records meter changes in the audit trail. Webhook events carry no user,
// so the actor is empty.
func (s *MonetizationService) SetAuditRepository(repo repository.AuditRepository) {
	s.auditRepo = repo
}

func (s *MonetizationService) recordAudit(action, meterUUID, orgUUID string) {
	if s.auditRepo != nil {
		_ = s.auditRepo.Record(action, meterUUID, auditResourceMeter, orgUUID, "")
	}
}

// NewMonetizationService creates a monetization service.
func NewMonetizationService(
	meterRepo repository.MeterRepository,
	pricingRepo repository.SubscriptionPlanPricingRepository,
	slogger *slog.Logger,
) *MonetizationService {
	if slogger == nil {
		slogger = slog.Default()
	}
	return &MonetizationService{meterRepo: meterRepo, pricingRepo: pricingRepo, slogger: slogger}
}

// UpsertMeterFromWebhook stores the API Portal's meter, unless the stored copy is newer.
func (s *MonetizationService) UpsertMeterFromWebhook(meter *model.Meter) error {
	existing, err := s.meterRepo.GetByHandle(meter.OrganizationUUID, meter.Handle)
	if err != nil {
		return err
	}
	if existing != nil && meter.SourceUpdatedAt.Before(existing.SourceUpdatedAt) {
		s.slogger.Info("Ignoring a stale meter event", "orgId", meter.OrganizationUUID, "meter", meter.Handle)
		return nil
	}
	if existing != nil {
		priced, err := s.pricedHere(meter.OrganizationUUID, meter.Handle)
		if err != nil {
			return err
		}
		if priced {
			s.slogger.Warn("Ignoring an API Portal change to a meter a plan here prices",
				"orgId", meter.OrganizationUUID, "meter", meter.Handle)
			return nil
		}
		meter.UUID = existing.UUID
	}
	if err := s.meterRepo.Upsert(meter); err != nil {
		return err
	}
	action, meterUUID := "UPDATE", meter.UUID
	if existing == nil {
		// A concurrent delivery may have stored the meter first, under its own UUID.
		action = "CREATE"
		if stored, err := s.meterRepo.GetByHandle(meter.OrganizationUUID, meter.Handle); err == nil && stored != nil {
			if stored.UUID != meter.UUID {
				action = "UPDATE"
			}
			meterUUID = stored.UUID
		}
	}
	if meterUUID != "" {
		s.recordAudit(action, meterUUID, meter.OrganizationUUID)
	}
	return nil
}

// pricedHere reports whether any plan's pricing here has a price on the meter.
func (s *MonetizationService) pricedHere(orgUUID, handle string) (bool, error) {
	pricings, err := s.pricingRepo.ListByOrganization(orgUUID)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(pricings, func(p *model.SubscriptionPlanPricing) bool {
		return slices.ContainsFunc(p.Prices, func(price model.SubscriptionPlanPrice) bool { return price.MeterHandle == handle })
	}), nil
}

// DeleteMeterFromWebhook deletes the meter, unless it was changed after the deletion or a plan's
// pricing here uses it. A meter that does not exist counts as deleted.
func (s *MonetizationService) DeleteMeterFromWebhook(orgUUID, handle string, occurredAt time.Time) error {
	existing, err := s.meterRepo.GetByHandle(orgUUID, handle)
	if err != nil || existing == nil {
		return err
	}
	if occurredAt.Before(existing.SourceUpdatedAt) {
		s.slogger.Info("Ignoring a stale meter deletion", "orgId", orgUUID, "meter", handle)
		return nil
	}
	priced, err := s.pricedHere(orgUUID, handle)
	if err != nil {
		return err
	}
	if priced {
		s.slogger.Warn("Ignoring an API Portal deletion of a meter a plan here prices", "orgId", orgUUID, "meter", handle)
		return nil
	}
	if err := s.meterRepo.Delete(orgUUID, handle); err != nil {
		return err
	}
	s.recordAudit("DELETE", existing.UUID, orgUUID)
	return nil
}
