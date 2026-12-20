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
	"errors"
	"fmt"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// defaultPlan is a plan every new organization starts with. requestsPerMinute 0 means no
// conditions: the plan is unlimited.
type defaultPlan struct {
	handle            string
	name              string
	description       string
	requestsPerMinute int
}

// defaultPlans are the request limits the API Portal gives its organizations by default (Bronze,
// Silver, Gold and Unlimited), named by what they limit so that plans limiting tool calls or tokens
// can sit next to them.
var defaultPlans = []defaultPlan{
	{handle: "requests-bronze", name: "Requests Bronze", description: "Allows 1000 requests per minute.", requestsPerMinute: 1000},
	{handle: "requests-silver", name: "Requests Silver", description: "Allows 2000 requests per minute.", requestsPerMinute: 2000},
	{handle: "requests-gold", name: "Requests Gold", description: "Allows 5000 requests per minute.", requestsPerMinute: 5000},
	{handle: "unlimited", name: "Unlimited", description: "Allows unlimited requests."},
}

// DefaultSubscriptionPlans returns new copies of the plans a new organization starts with.
func DefaultSubscriptionPlans() []*model.SubscriptionPlan {
	plans := make([]*model.SubscriptionPlan, 0, len(defaultPlans))
	for _, d := range defaultPlans {
		conditions := []model.SubscriptionPlanCondition{}
		if d.requestsPerMinute > 0 {
			conditions = append(conditions, model.NewRequestCountCondition(
				[]model.ConditionWindow{{Count: d.requestsPerMinute, TimeAmount: 1, TimeUnit: "MINUTE"}}, true))
		}
		plans = append(plans, &model.SubscriptionPlan{
			Handle:           d.handle,
			Name:             d.name,
			Description:      d.description,
			Conditions:       conditions,
			StopOnQuotaReach: true,
			Status:           model.SubscriptionPlanStatusActive,
		})
	}
	return plans
}

// SeedDefaultPlans creates the default plans in an organization. A default plan whose handle or name
// the organization already has is left as it is, so seeding twice changes nothing. Every plan is
// tried; the errors of those that couldn't be created are returned together.
func (s *SubscriptionPlanService) SeedDefaultPlans(orgUUID, actor string) error {
	if orgUUID == "" {
		return fmt.Errorf("orgUUID is empty")
	}
	var errs []error
	for _, plan := range DefaultSubscriptionPlans() {
		if err := s.checkNameFree(plan.Name, orgUUID, ""); err != nil {
			if !apperror.SubscriptionPlanNameExists.Is(err) {
				errs = append(errs, fmt.Errorf("default plan %s: %w", plan.Handle, err))
			}
			continue
		}
		if _, err := s.createPlan(orgUUID, actor, plan, nil); err != nil && !apperror.SubscriptionPlanExists.Is(err) {
			errs = append(errs, fmt.Errorf("default plan %s: %w", plan.Handle, err))
		}
	}
	return errors.Join(errs...)
}
