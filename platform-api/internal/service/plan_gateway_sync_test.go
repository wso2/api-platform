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
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// gwSyncPlans holds gold and the deprecated legacy plan, by handle and by UUID.
type gwSyncPlans struct {
	repository.SubscriptionPlanRepository
	plans map[string]*model.SubscriptionPlan
	// subscribed is what SubscribedPlanUUIDsForGateway returns.
	subscribed map[string]bool
}

func newGWSyncPlans() *gwSyncPlans {
	deprecatedAt := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	gold := &model.SubscriptionPlan{UUID: "p-gold", Handle: "gold", Name: "Gold", Status: model.SubscriptionPlanStatusActive,
		Conditions: []model.SubscriptionPlanCondition{*requestLimit(100, "MINUTE")}}
	gold.SetLegacyLimit()
	legacy := &model.SubscriptionPlan{UUID: "p-legacy", Handle: "legacy", Name: "Legacy", Status: model.SubscriptionPlanStatusActive,
		DeprecatedAt: &deprecatedAt}
	return &gwSyncPlans{plans: map[string]*model.SubscriptionPlan{"gold": gold, "legacy": legacy}}
}

func (p *gwSyncPlans) GetByHandleAndOrg(handle, _ string) (*model.SubscriptionPlan, error) {
	return p.plans[handle], nil
}

func (p *gwSyncPlans) GetByID(id, _ string) (*model.SubscriptionPlan, error) {
	for _, plan := range p.plans {
		if plan.UUID == id {
			return plan, nil
		}
	}
	return nil, nil
}

func (p *gwSyncPlans) ListByOrganization(string, repository.ListOptions, string) ([]*model.SubscriptionPlan, error) {
	return []*model.SubscriptionPlan{p.plans["gold"], p.plans["legacy"]}, nil
}

func (p *gwSyncPlans) SubscribedPlanUUIDsForGateway(string, string) (map[string]bool, error) {
	return p.subscribed, nil
}

// gwSyncSubscriptions stores created subscriptions and lists subs for any artifact.
type gwSyncSubscriptions struct {
	repository.SubscriptionRepository
	subs []*model.Subscription
}

func (s *gwSyncSubscriptions) ExistsByAPIAndSubscriber(string, string, string) (bool, error) { return false, nil }

func (s *gwSyncSubscriptions) Create(sub *model.Subscription) error {
	sub.UUID = "sub-new"
	sub.SubscriptionToken = "token-new"
	s.subs = append(s.subs, sub)
	return nil
}

func (s *gwSyncSubscriptions) GetByID(id, _ string) (*model.Subscription, error) {
	for _, sub := range s.subs {
		if sub.UUID == id {
			return sub, nil
		}
	}
	return nil, nil
}

func (s *gwSyncSubscriptions) Update(*model.Subscription) error { return nil }

func (s *gwSyncSubscriptions) ListByFilters(_ string, _, _, _, _ *string, _, offset int) ([]*model.Subscription, error) {
	if offset > 0 {
		return nil, nil
	}
	return s.subs, nil
}

func newSyncSubscriptionService(subs *gwSyncSubscriptions, plans *gwSyncPlans) (*SubscriptionService, *planEventHub) {
	hub := &planEventHub{}
	svc := NewSubscriptionService(billingApplyGateways{}, billingApplyArtifacts{}, subs, plans, nil,
		NewGatewayEventsService(hub, nil, slog.Default()), &recordingAuditRepo{}, slog.Default())
	return svc, hub
}

// eventsAt returns the event types sent to the gateway, in order.
func eventsAt(hub *planEventHub, gatewayID string) []string {
	var types []string
	for i, ev := range hub.events {
		if hub.gateways[i] == gatewayID {
			types = append(types, ev.Type)
		}
	}
	return types
}

// A new subscription reaches each gateway the API is on after its plan, which the gateway stores or
// replaces: the plan wasn't sent when it was made.
func TestCreateSubscription_SendsThePlanFirst(t *testing.T) {
	subs := &gwSyncSubscriptions{}
	svc, hub := newSyncSubscriptionService(subs, newGWSyncPlans())
	plan := "gold"
	if _, err := svc.CreateSubscription("weather", "RestApi", "org-1", "alice", nil, &plan, "", "", "actor"); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	for _, gw := range []string{"gw-1", "gw-2"} {
		if got := strings.Join(eventsAt(hub, gw), ","); got != "subscriptionPlan.created,subscription.created" {
			t.Errorf("%s got %s, want the plan then the subscription", gw, got)
		}
	}
}

// A deprecated plan can't be subscribed to, or switched to; a subscription already on it can stay.
func TestSubscriptions_RefuseADeprecatedPlan(t *testing.T) {
	subs := &gwSyncSubscriptions{}
	svc, hub := newSyncSubscriptionService(subs, newGWSyncPlans())
	legacy := "legacy"
	if _, err := svc.CreateSubscription("weather", "RestApi", "org-1", "alice", nil, &legacy, "", "", "actor"); !apperror.SubscriptionPlanDeprecated.Is(err) {
		t.Fatalf("subscribing to a deprecated plan: err = %v, want SUBSCRIPTION_PLAN_DEPRECATED", err)
	}
	if len(hub.events) != 0 || len(subs.subs) != 0 {
		t.Fatalf("a refused subscription must change nothing: events %v, subscriptions %d", hub.events, len(subs.subs))
	}

	gold := "gold"
	if _, err := svc.CreateSubscription("weather", "RestApi", "org-1", "alice", nil, &gold, "", "", "actor"); err != nil {
		t.Fatalf("CreateSubscription: %v", err)
	}
	if _, err := svc.ChangePlan("sub-new", "org-1", "alice", "legacy"); !apperror.SubscriptionPlanDeprecated.Is(err) {
		t.Fatalf("switching to a deprecated plan: err = %v, want SUBSCRIPTION_PLAN_DEPRECATED", err)
	}
	onLegacy := "p-legacy"
	subs.subs[0].SubscriptionPlanID = &onLegacy
	if _, err := svc.ChangePlan("sub-new", "org-1", "alice", "legacy"); err != nil {
		t.Fatalf("a subscription already on the deprecated plan may keep it: %v", err)
	}
}

// Deploying an API sends its existing subscriptions to that gateway, each plan once and first.
func TestBackfillSubscriptionsToGateway(t *testing.T) {
	gold, legacy := "p-gold", "p-legacy"
	subs := &gwSyncSubscriptions{subs: []*model.Subscription{
		{UUID: "s1", ArtifactUUID: "api-1", SubscriptionPlanID: &gold, SubscriptionToken: "t1", Status: model.SubscriptionStatusActive},
		{UUID: "s2", ArtifactUUID: "api-1", SubscriptionPlanID: &gold, SubscriptionToken: "t2", Status: model.SubscriptionStatusInactive},
		{UUID: "s3", ArtifactUUID: "api-1", SubscriptionPlanID: &legacy, SubscriptionToken: "t3", Status: model.SubscriptionStatusActive},
		{UUID: "s4", ArtifactUUID: "api-1", SubscriptionToken: "t4", Status: model.SubscriptionStatusActive},
	}}
	svc, hub := newSyncSubscriptionService(subs, newGWSyncPlans())

	svc.BackfillSubscriptionsToGateway("api-1", "org-1", "gw-9")

	want := "subscriptionPlan.created,subscriptionPlan.created," +
		"subscription.created,subscription.created,subscription.created,subscription.created"
	if got := strings.Join(eventsAt(hub, "gw-9"), ","); got != want {
		t.Fatalf("gw-9 got %s, want each plan once (deprecated included) then every subscription", got)
	}
	if len(hub.events) != 6 {
		t.Fatalf("events = %d, want them all sent to gw-9 only", len(hub.events))
	}

	hub.events, hub.gateways = nil, nil
	none := &gwSyncSubscriptions{}
	empty, emptyHub := newSyncSubscriptionService(none, newGWSyncPlans())
	empty.BackfillSubscriptionsToGateway("api-1", "org-1", "gw-9")
	if len(emptyHub.events) != 0 {
		t.Fatalf("an API without subscriptions sent %v", emptyHub.events)
	}
}

// A connecting gateway pulls only the plans its artifacts' subscriptions are on, deprecated ones
// included; an empty gateway id lists every plan, as before.
func TestListSubscriptionPlansForOrg_OnlyThePlansTheGatewaysSubscriptionsAreOn(t *testing.T) {
	plans := newGWSyncPlans()
	plans.subscribed = map[string]bool{"p-legacy": true}
	svc := &GatewayInternalAPIService{subscriptionPlanRepo: plans}

	items, err := svc.ListSubscriptionPlansForOrg("org-1", "gw-1")
	if err != nil || len(items) != 1 || items[0].Handle != "legacy" {
		t.Fatalf("items = %+v, %v, want only the deprecated plan the gateway's subscription is on", items, err)
	}
	if items, err := svc.ListSubscriptionPlansForOrg("org-1", ""); err != nil || len(items) != 2 {
		t.Fatalf("without a gateway: items = %+v, %v, want every plan", items, err)
	}
	plans.subscribed = map[string]bool{}
	if items, err := svc.ListSubscriptionPlansForOrg("org-1", "gw-2"); err != nil || len(items) != 0 {
		t.Fatalf("a gateway without subscriptions: items = %+v, %v, want none", items, err)
	}
}

// Attaching a plan anew needs it active and current; a plan the artifact already offers is kept as it
// is, even deprecated, so the artifact can still be saved.
func TestValidateSubscriptionPlanHandles_DeprecatedPlans(t *testing.T) {
	plans := newGWSyncPlans()
	handles := []string{"gold", "legacy"}
	if err := validateSubscriptionPlanHandles(plans, &handles, "org-1", nil); !apperror.SubscriptionPlanDeprecated.Is(err) {
		t.Fatalf("attaching a deprecated plan anew: err = %v, want SUBSCRIPTION_PLAN_DEPRECATED", err)
	}
	handles = []string{"gold", "legacy"}
	if err := validateSubscriptionPlanHandles(plans, &handles, "org-1", []string{"legacy"}); err != nil {
		t.Fatalf("keeping a deprecated plan already offered: %v", err)
	}
}

// TestValidateSubscriptionPlanHandles_ExpiredPlans: an expired plan, like an inactive one, can't be attached
// anew, but an artifact that already offers it can still be saved with it.
func TestValidateSubscriptionPlanHandles_ExpiredPlans(t *testing.T) {
	plans := newGWSyncPlans()
	past := time.Now().Add(-time.Hour)
	plans.plans["old"] = &model.SubscriptionPlan{UUID: "p-old", Handle: "old", Name: "Old", Status: model.SubscriptionPlanStatusActive,
		ExpiryTime: &past}
	future := time.Now().Add(24 * time.Hour)
	plans.plans["soon"] = &model.SubscriptionPlan{UUID: "p-soon", Handle: "soon", Name: "Soon", Status: model.SubscriptionPlanStatusActive,
		ExpiryTime: &future}

	handles := []string{"gold", "old"}
	err := validateSubscriptionPlanHandles(plans, &handles, "org-1", nil)
	if !apperror.ValidationFailed.Is(err) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("attaching an expired plan anew: err = %v, want a validation error naming the expiry", err)
	}
	handles = []string{"gold", "old"}
	if err := validateSubscriptionPlanHandles(plans, &handles, "org-1", []string{"old"}); err != nil {
		t.Fatalf("keeping an expired plan already offered: %v", err)
	}
	handles = []string{"soon"}
	if err := validateSubscriptionPlanHandles(plans, &handles, "org-1", nil); err != nil {
		t.Fatalf("a plan expiring later can be attached: %v", err)
	}
}
