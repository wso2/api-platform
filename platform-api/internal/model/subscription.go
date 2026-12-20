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

package model

import "time"

// SubscriptionStatus represents the lifecycle state of a subscription
type SubscriptionStatus string

const (
	SubscriptionStatusActive   SubscriptionStatus = "ACTIVE"
	SubscriptionStatusInactive SubscriptionStatus = "INACTIVE"
	SubscriptionStatusRevoked  SubscriptionStatus = "REVOKED"
)

// SubscriptionCreatedByAPIPortal is the created_by of the subscriptions the API Portal webhook
// creates. Such a subscription has the portal's subscription ID as its own. A webhook subscription
// with an empty created_by was created before that, and has an ID of its own.
const SubscriptionCreatedByAPIPortal = "api-portal"

// Subscription represents a subscription to a REST API
type Subscription struct {
	UUID               string             `json:"id" db:"uuid"`
	ArtifactUUID       string             `json:"artifactId" db:"artifact_uuid"`
	SubscriberID       string             `json:"subscriberId" db:"subscriber_id"`
	ApplicationID      *string            `json:"applicationId,omitempty" db:"application_id"`
	SubscriptionToken  string             `json:"subscriptionToken" db:"subscription_token"` // Decrypted for API response
	SubscriptionPlanID *string            `json:"subscriptionPlanId,omitempty" db:"subscription_plan_uuid"`
	OrganizationUUID   string             `json:"organizationId" db:"organization_uuid"`
	Status             SubscriptionStatus `json:"status" db:"status"`
	CreatedBy          string             `json:"createdBy,omitempty" db:"created_by"`
	UpdatedBy          string             `json:"updatedBy,omitempty" db:"updated_by"`
	CreatedAt          time.Time          `json:"createdAt" db:"created_at"`
	UpdatedAt          time.Time          `json:"updatedAt" db:"updated_at"`
}
