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

// SubscriptionPlanStatus represents the lifecycle state of a subscription plan
type SubscriptionPlanStatus string

const (
	SubscriptionPlanStatusActive   SubscriptionPlanStatus = "ACTIVE"
	SubscriptionPlanStatusInactive SubscriptionPlanStatus = "INACTIVE"
)

// MaxSubscriptionPlanHandleChars is the width of subscription_plans.handle. The API Portal keeps
// the handles of the plans it creates to the same width, so every plan made there can be copied
// here.
const MaxSubscriptionPlanHandleChars = 40

// MaxSubscriptionPlanDescriptionChars is the width of subscription_plans.description, as in the API
// Portal.
const MaxSubscriptionPlanDescriptionChars = 1023

// SubscriptionPlanUpdate holds fields for partial updates.
// All pointer fields are only applied when non-nil (patch semantics).
type SubscriptionPlanUpdate struct {
	Handle      *string
	Name        *string
	Description *string
	// Conditions replaces all conditions; an empty list removes them.
	Conditions *[]SubscriptionPlanCondition
	// RequestLimit replaces only the request-count condition, for clients that send "limits".
	RequestLimit *SubscriptionPlanCondition
	// ClearLimit removes the request-count condition (an empty "limits" was sent).
	ClearLimit bool
	ExpiryTime *time.Time
	// ClearExpiryTime removes the plan's expiry. Set when the caller submits an
	// explicit null "expiryTime"; an omitted field leaves the expiry unchanged.
	// Ignored if ExpiryTime is set.
	ClearExpiryTime bool
	Status          *SubscriptionPlanStatus
}

// SubscriptionPlan represents an organization-scoped subscription plan.
//
// A plan saved before conditions has no condition rows; its request limit is read from
// subscription_plan_limits instead (LegacyLimits). StopOnQuotaReach, ThrottleLimitCount and
// ThrottleLimitUnit are the single request limit older gateways read (see SetLegacyLimit).
type SubscriptionPlan struct {
	UUID        string                      `json:"id" db:"uuid"`
	Handle      string                      `json:"handle" db:"handle"`
	Name        string                      `json:"name" db:"name"`
	Description string                      `json:"description,omitempty" db:"description"`
	Conditions  []SubscriptionPlanCondition `json:"conditions"`
	// LegacyLimits is true when Conditions came from subscription_plan_limits.
	LegacyLimits bool `json:"-"`
	// DescriptionOptional lets a database not yet upgraded save the plan without its description,
	// instead of refusing it. Set for plans synced from an API Portal.
	DescriptionOptional bool                   `json:"-"`
	StopOnQuotaReach    bool                   `json:"stopOnQuotaReach"`
	ThrottleLimitCount  *int                   `json:"throttleLimitCount,omitempty"`
	ThrottleLimitUnit   string                 `json:"throttleLimitUnit,omitempty"`
	ExpiryTime          *time.Time             `json:"expiryTime,omitempty" db:"expiry_time"`
	OrganizationUUID    string                 `json:"organizationId" db:"organization_uuid"`
	Status              SubscriptionPlanStatus `json:"status" db:"status"`
	CreatedBy           string                 `json:"createdBy,omitempty" db:"created_by"`
	UpdatedBy           string                 `json:"updatedBy,omitempty" db:"updated_by"`
	CreatedAt           time.Time              `json:"createdAt" db:"created_at"`
	UpdatedAt           time.Time              `json:"updatedAt" db:"updated_at"`
	// Origin is where the plan was made: SubscriptionPlanOriginControlPlane, or
	// SubscriptionPlanOriginAPIPortal for a plan an API Portal sent by webhook. A plan stored before
	// the column existed reads as made here.
	Origin string `json:"origin,omitempty" db:"origin"`
	// SourceChangedAt is when the plan last changed at the API Portal that sent it, by the portal's
	// clock: a webhook event that happened earlier is out of date and changes nothing. Nil for a plan
	// made here.
	SourceChangedAt *time.Time `json:"-" db:"source_changed_at"`
	// DeprecatedAt is when the plan was deprecated; nil while it is current. Plans are deprecated,
	// never deleted, so the subscriptions on them keep working.
	DeprecatedAt *time.Time `json:"deprecatedAt,omitempty" db:"deprecated_at"`
}

// Where a plan was made (SubscriptionPlan.Origin).
const (
	SubscriptionPlanOriginControlPlane = "control-plane"
	SubscriptionPlanOriginAPIPortal    = "api-portal"
)

// Deprecated reports whether the plan is deprecated: kept, read only, for the subscriptions on it,
// but closed to changes, new attachments, publications and subscriptions.
func (p *SubscriptionPlan) Deprecated() bool { return p.DeprecatedAt != nil }

// Expired reports whether the plan's expiry time has passed at now. Like an inactive plan, an expired one
// stays where it is already offered, but can't be attached or offered anew.
func (p *SubscriptionPlan) Expired(now time.Time) bool {
	return p.ExpiryTime != nil && !now.Before(*p.ExpiryTime)
}

// OriginOrDefault is the plan's origin, with a plan stored before origins read as made here.
func (p *SubscriptionPlan) OriginOrDefault() string {
	if p.Origin == "" {
		return SubscriptionPlanOriginControlPlane
	}
	return p.Origin
}

// SubscriptionPlanUsage counts what offers or uses a subscription plan here:
//   - RESTAPIs: the REST APIs whose configuration lists the plan;
//   - MCPProxies: the MCP proxies whose configuration lists the plan;
//   - Drafts: the APIs whose publication draft for an API Portal offers it;
//   - Publications: the APIs whose live publication on an API Portal offers it;
//   - Subscriptions: the subscriptions on the plan.
//
// Each API is counted once per kind, however many portals it is on. Only counts are kept, not
// names, since a plan may be offered by more APIs than a message can list.
type SubscriptionPlanUsage struct {
	RESTAPIs      int
	MCPProxies    int
	Drafts        int
	Publications  int
	Subscriptions int
}

// InUse reports whether anything offers or uses the plan.
func (u *SubscriptionPlanUsage) InUse() bool {
	return u.RESTAPIs > 0 || u.MCPProxies > 0 || u.Drafts > 0 || u.Publications > 0 || u.Subscriptions > 0
}

// NameLocked reports whether the plan's name can't change: an API Portal publication draft or
// publication offers it, or it has subscriptions. Attaching it to an API doesn't lock it: the API
// shows the plan's current name.
func (u *SubscriptionPlanUsage) NameLocked() bool {
	return u.Drafts > 0 || u.Publications > 0 || u.Subscriptions > 0
}

// ConditionsLocked reports whether the plan's conditions and expiry can't change: a publication
// offers it, or it has subscriptions. A draft doesn't lock them: it isn't on a portal yet.
func (u *SubscriptionPlanUsage) ConditionsLocked() bool {
	return u.Publications > 0 || u.Subscriptions > 0
}
