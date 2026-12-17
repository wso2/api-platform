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

package webhook

import (
	"context"
	"fmt"
	"strings"

	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// Subscription plan event types. Plans created or changed in the API Portal are copied here so
// that the gateways receive them; plans created through the REST API reach the gateways directly.
const (
	EventSubscriptionPlanCreated = "subscription_plan.created"
	EventSubscriptionPlanUpdated = "subscription_plan.updated"
	// EventSubscriptionPlanDeprecated is what the API Portal sends when it deprecates a plan.
	EventSubscriptionPlanDeprecated = "subscription_plan.deprecated"
	// EventSubscriptionPlanDeleted is what the API Portal sends when it deletes a plan, which it does only
	// while nothing uses the plan there. The plan is deleted here too unless something uses it here.
	EventSubscriptionPlanDeleted = "subscription_plan.deleted"
)

// subscriptionPlanData is the data payload for subscription_plan.* events. handle is the handle
// the Platform API knows the plan by (the API Portal's ref_id for the plan); it is the only field
// on subscription_plan.deprecated and subscription_plan.deleted.
type subscriptionPlanData struct {
	Handle      string                  `json:"handle"`
	DisplayName string                  `json:"display_name"`
	Description string                  `json:"description"`
	Limits      []subscriptionPlanLimit `json:"limits"`
	// Conditions is absent from portals that predate conditions; their limits are used instead.
	Conditions *[]model.SubscriptionPlanCondition `json:"conditions"`
	// Pricing is the plan's pricing, or null for a free plan; it never changes.
	Pricing *planPricingData `json:"pricing"`
}

// subscriptionPlanLimit is one API Portal plan limit. limit_count -1 means unlimited.
type subscriptionPlanLimit struct {
	LimitType  string `json:"limit_type"`
	LimitCount int    `json:"limit_count"`
	TimeUnit   string `json:"time_unit"`
	TimeAmount int    `json:"time_amount"`
}

// requestWindows maps the portal's REQUEST_COUNT limits to request-count windows. Unlimited, unsupported
// and repeated-length limits are skipped.
func requestWindows(limits []subscriptionPlanLimit) []model.ConditionWindow {
	var windows []model.ConditionWindow
	seen := map[string]bool{}
	for _, l := range limits {
		if !strings.EqualFold(l.LimitType, constants.LimitTypeRequestCount) || l.LimitCount < 1 {
			continue
		}
		unit := strings.ToUpper(strings.TrimSpace(l.TimeUnit))
		if !constants.ValidThrottleLimitUnits[unit] {
			continue
		}
		amount := l.TimeAmount
		if amount < 1 {
			amount = 1
		}
		key := model.WindowKey(amount, unit)
		// A plan holds at most ten windows; older portals sent more, so the rest are left out.
		if seen[key] || len(windows) == 10 {
			continue
		}
		seen[key] = true
		windows = append(windows, model.ConditionWindow{Count: l.LimitCount, TimeAmount: amount, TimeUnit: unit})
	}
	return windows
}

func (d *subscriptionPlanData) validateHandle() error {
	handle, err := requireHandle("handle", d.Handle, model.MaxSubscriptionPlanHandleChars)
	d.Handle = handle
	return err
}

// handleSubscriptionPlanUpserted reconciles a plan created or updated in the API Portal. Both
// events upsert and carry the plan's pricing, so a missed created event is recovered by the next
// update, pricing included.
func (r *Receiver) handleSubscriptionPlanUpserted(ctx context.Context, env *Envelope) error {
	var d subscriptionPlanData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validateHandle(); err != nil {
		return err
	}
	name := strings.TrimSpace(d.DisplayName)
	if name == "" {
		return fmt.Errorf("%w: data.display_name is required", ErrInvalidEnvelope)
	}
	var pricing *model.SubscriptionPlanPricing
	if d.Pricing != nil {
		var err error
		if pricing, err = d.Pricing.toPricing(env.OrgID, occurredAt(env)); err != nil {
			return err
		}
	}
	_, err := r.plans.UpsertPlanFromWebhook(env.OrgID, d.Handle, name, d.Description, d.Conditions, requestWindows(d.Limits), pricing, occurredAt(env))
	return err
}

// handleSubscriptionPlanDeprecated follows a plan deprecated in the API Portal
// (subscription_plan.deprecated): the plan is deprecated here too, and keeps its API offers and
// subscriptions. A plan that is not here, or an event older than the plan's last change, answers 200
// and changes nothing.
func (r *Receiver) handleSubscriptionPlanDeprecated(ctx context.Context, env *Envelope) error {
	var d subscriptionPlanData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validateHandle(); err != nil {
		return err
	}
	return r.plans.DeprecatePlanFromWebhook(env.OrgID, d.Handle, occurredAt(env))
}

// handleSubscriptionPlanDeleted follows a plan deleted in the API Portal (subscription_plan.deleted):
// the plan is deleted here when nothing offers or uses it here, and deprecated otherwise. A plan that is
// not here, or an event older than the plan's last change, answers 200 and changes nothing.
func (r *Receiver) handleSubscriptionPlanDeleted(ctx context.Context, env *Envelope) error {
	var d subscriptionPlanData
	if err := env.decodeData(&d); err != nil {
		return err
	}
	if err := d.validateHandle(); err != nil {
		return err
	}
	return r.plans.DeletePlanFromWebhook(env.OrgID, d.Handle, occurredAt(env))
}
