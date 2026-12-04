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

	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// Plans reach a gateway with the subscriptions on them, not when they are made or changed here:
//   - creating, deprecating or changing a plan sends nothing, except that a change is sent to the
//     gateways that serve an API with active subscriptions on the plan (SubscriptionPlanService);
//   - every subscription event is preceded by its plan (SubscriptionService.sendPlanToGateways);
//   - deploying an API sends its subscriptions, each after its plan, to that gateway
//     (SubscriptionService.BackfillSubscriptionsToGateway);
//   - a connecting gateway pulls only the plans that subscriptions on its APIs are on
//     (GatewayInternalAPIService.ListSubscriptionPlansForOrg).
//
// A plan is always sent as subscriptionPlan.created, which a gateway stores or replaces, so sending
// it again changes nothing and a gateway that missed it gets it.

// SubscriptionBackfiller sends an artifact's subscriptions, each after its plan, to a gateway the
// artifact was just deployed to, so subscriptions made before the deployment work there at once
// rather than after the gateway's next reconnect.
type SubscriptionBackfiller interface {
	BackfillSubscriptionsToGateway(artifactUUID, orgUUID, gatewayID string)
}

// planUpsertEvent is the subscriptionPlan.created event for a plan, as a gateway stores it.
func planUpsertEvent(plan *model.SubscriptionPlan) *model.SubscriptionPlanCreatedEvent {
	return &model.SubscriptionPlanCreatedEvent{
		PlanId:             plan.UUID,
		Handle:             plan.Handle,
		PlanName:           plan.Name,
		BillingPlan:        defaultBillingPlan,
		StopOnQuotaReach:   plan.StopOnQuotaReach,
		ThrottleLimitCount: plan.ThrottleLimitCount,
		ThrottleLimitUnit:  gatewayThrottleUnit(plan.ThrottleLimitUnit),
		ExpiryTime:         plan.ExpiryTime,
		Status:             string(plan.Status),
		Conditions:         plan.Conditions,
	}
}

// sendPlansToGateways sends each plan (by UUID, once) to each gateway, as subscriptionPlan.created.
// A plan that can't be read is logged and skipped: the subscription events that follow are still
// sent, and the gateway gets the plan when it next connects.
func sendPlansToGateways(planRepo repository.SubscriptionPlanRepository, events *GatewayEventsService, logger *slog.Logger,
	orgUUID string, planUUIDs []string, gatewayIDs []string) {
	if events == nil || planRepo == nil || len(gatewayIDs) == 0 {
		return
	}
	sent := map[string]bool{}
	for _, planUUID := range planUUIDs {
		if planUUID == "" || sent[planUUID] {
			continue
		}
		sent[planUUID] = true
		plan, err := planRepo.GetByID(planUUID, orgUUID)
		if err != nil || plan == nil {
			logger.Warn("Failed to read the subscription plan to send it to gateways", "orgId", orgUUID, "planId", planUUID, "error", err)
			continue
		}
		event := planUpsertEvent(plan)
		for _, gatewayID := range gatewayIDs {
			if err := events.BroadcastSubscriptionPlanCreatedEvent(gatewayID, event); err != nil {
				logger.Warn("Failed to send subscription plan to gateway", "gatewayId", gatewayID, "planId", planUUID, "error", err)
			}
		}
	}
}

// gatewayIDsOf returns the IDs of the gateways, skipping empty ones.
func gatewayIDsOf(gateways []*model.APIGatewayWithDetails) []string {
	ids := make([]string, 0, len(gateways))
	for _, gw := range gateways {
		if gw != nil && gw.ID != "" {
			ids = append(ids, gw.ID)
		}
	}
	return ids
}
