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

package model

import "time"

// SubscriptionPlanCreatedEvent represents the payload for a subscriptionPlan.created event.
//
// StopOnQuotaReach is sent as a boolean to match the gateway-controller's payload
// contract; the platform-api stores it as a SMALLINT (0/1) and converts at this boundary.
type SubscriptionPlanCreatedEvent struct {
	PlanId             string     `json:"planId"`
	Handle             string     `json:"handle"`
	PlanName           string     `json:"planName"`
	BillingPlan        string     `json:"billingPlan,omitempty"`
	StopOnQuotaReach   bool       `json:"stopOnQuotaReach"`
	ThrottleLimitCount *int       `json:"throttleLimitCount,omitempty"`
	ThrottleLimitUnit  string     `json:"throttleLimitUnit,omitempty"`
	ExpiryTime         *time.Time `json:"expiryTime,omitempty"`
	Status             string     `json:"status"`
	// Conditions; the throttle fields above stay for older gateways.
	Conditions []SubscriptionPlanCondition `json:"conditions"`
}

// SubscriptionPlanUpdatedEvent represents the payload for a subscriptionPlan.updated event.
//
// StopOnQuotaReach is sent as a boolean to match the gateway-controller's payload
// contract; the platform-api stores it as a SMALLINT (0/1) and converts at this boundary.
type SubscriptionPlanUpdatedEvent struct {
	PlanId             string     `json:"planId"`
	Handle             string     `json:"handle"`
	PlanName           string     `json:"planName"`
	BillingPlan        string     `json:"billingPlan,omitempty"`
	StopOnQuotaReach   bool       `json:"stopOnQuotaReach"`
	ThrottleLimitCount *int       `json:"throttleLimitCount,omitempty"`
	ThrottleLimitUnit  string     `json:"throttleLimitUnit,omitempty"`
	ExpiryTime         *time.Time `json:"expiryTime,omitempty"`
	Status             string     `json:"status"`
	// Conditions; the throttle fields above stay for older gateways.
	Conditions []SubscriptionPlanCondition `json:"conditions"`
}

// SubscriptionPlanDeletedEvent represents the payload for a subscriptionPlan.deleted event.
type SubscriptionPlanDeletedEvent struct {
	PlanId   string `json:"planId"`
	Handle   string `json:"handle"`
	PlanName string `json:"planName"`
}
