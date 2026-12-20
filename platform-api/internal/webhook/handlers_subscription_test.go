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
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// fakeSubscriptions records the subscriptions the receiver creates.
type fakeSubscriptions struct {
	subscriptionService
	created []createdSubscription
	err     error
}

type createdSubscription struct {
	id, subscriber string
	applicationID  *string
}

func (f *fakeSubscriptions) CreateSyncedSubscription(subscriptionID, _, _, _, subscriberID string, applicationID, _ *string, _, _ string, _ *model.SubscriptionBilling) (*model.Subscription, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.created = append(f.created, createdSubscription{id: subscriptionID, subscriber: subscriberID, applicationID: applicationID})
	return &model.Subscription{UUID: subscriptionID}, nil
}

func subscriptionCreatedEnvelope(t *testing.T, data map[string]any) *Envelope {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return &Envelope{EventType: EventSubscriptionCreated, OrgID: "org-1", Data: raw}
}

// Each subscription.created event creates the subscription under the API Portal's subscription ID,
// with the event's application, if any.
func TestHandleSubscriptionCreated_UsesThePortalSubscriptionID(t *testing.T) {
	subs := &fakeSubscriptions{}
	r := &Receiver{subs: subs}
	api := map[string]any{"ref_id": "orders", "name": "Orders", "version": "v1", "type": "RestApi"}

	for _, data := range []map[string]any{
		{"subscription_id": "portal-sub-1", "subscriber_id": "alice", "api": api, "status": "ACTIVE"},
		{"subscription_id": " portal-sub-2 ", "subscriber_id": "alice", "application_id": "app-a", "api": api, "status": "ACTIVE"},
	} {
		if err := r.handleSubscriptionCreated(context.Background(), subscriptionCreatedEnvelope(t, data)); err != nil {
			t.Fatalf("handleSubscriptionCreated(%v) failed: %v", data["subscription_id"], err)
		}
	}

	if len(subs.created) != 2 || subs.created[0].id != "portal-sub-1" || subs.created[1].id != "portal-sub-2" {
		t.Fatalf("created %+v, want portal-sub-1 and portal-sub-2", subs.created)
	}
	if subs.created[0].applicationID != nil {
		t.Errorf("portal-sub-1 application = %q, want none", *subs.created[0].applicationID)
	}
	if a := subs.created[1].applicationID; a == nil || *a != "app-a" {
		t.Errorf("portal-sub-2 application = %v, want app-a", a)
	}
}

// An event without a usable subscription_id is refused before it reaches the service.
func TestHandleSubscriptionEvents_RequireASubscriptionID(t *testing.T) {
	subs := &fakeSubscriptions{}
	r := &Receiver{subs: subs}
	api := map[string]any{"ref_id": "orders", "type": "RestApi"}
	for _, id := range []any{nil, "", "   ", strings.Repeat("a", 41)} {
		data := map[string]any{"subscriber_id": "alice", "api": api}
		if id != nil {
			data["subscription_id"] = id
		}
		err := r.handleSubscriptionCreated(context.Background(), subscriptionCreatedEnvelope(t, data))
		if !errors.Is(err, ErrInvalidEnvelope) {
			t.Errorf("subscription_id %q: err = %v, want ErrInvalidEnvelope", id, err)
		}
	}
	if len(subs.created) != 0 {
		t.Fatalf("created %+v, want none", subs.created)
	}
	// 40 characters is the longest ID accepted.
	data := map[string]any{"subscription_id": strings.Repeat("a", 40), "subscriber_id": "alice", "api": api}
	if err := r.handleSubscriptionCreated(context.Background(), subscriptionCreatedEnvelope(t, data)); err != nil {
		t.Fatalf("40-character subscription_id: %v", err)
	}
}

// A subscription ID taken by another API or subscriber is an error, not a silent success.
func TestHandleSubscriptionCreated_ReportsAnIDThatIsTaken(t *testing.T) {
	r := &Receiver{subs: &fakeSubscriptions{err: apperror.SubscriptionExists.New()}}
	data := map[string]any{"subscription_id": "portal-sub-1", "subscriber_id": "alice",
		"api": map[string]any{"ref_id": "orders", "type": "RestApi"}}
	err := r.handleSubscriptionCreated(context.Background(), subscriptionCreatedEnvelope(t, data))
	if !apperror.SubscriptionExists.Is(err) {
		t.Fatalf("err = %v, want SubscriptionExists", err)
	}
}

// fakeSubscriptionStore holds subscriptions by ID, like the service does for portal events.
type fakeSubscriptionStore struct {
	fakeSubscriptions
	deleted []string
}

func (f *fakeSubscriptionStore) FindSyncedSubscription(_, subscriptionID, _, _, _ string, _ *string) (*model.Subscription, error) {
	for _, c := range f.created {
		if c.id == subscriptionID {
			return &model.Subscription{UUID: c.id}, nil
		}
	}
	return nil, nil
}

func (f *fakeSubscriptionStore) DeleteSubscription(subscriptionID, _, _, _ string) error {
	f.deleted = append(f.deleted, subscriptionID)
	return nil
}

// Two subscriptions of one subscriber to the same API and plan are two subscriptions, and an
// event for one of them acts on that one only.
func TestHandleSubscriptionEvents_SeveralSubscriptionsOnOnePlan(t *testing.T) {
	subs := &fakeSubscriptionStore{}
	r := &Receiver{subs: subs}
	api := map[string]any{"ref_id": "orders", "name": "Orders", "version": "v1", "type": "RestApi"}
	plan := map[string]any{"ref_id": "gold"}
	event := func(eventType, id string) *Envelope {
		env := subscriptionCreatedEnvelope(t, map[string]any{
			"subscription_id": id, "subscriber_id": "alice", "name": "Gold " + id,
			"subscription_plan": plan, "api": api, "status": "ACTIVE",
		})
		env.EventType = eventType
		return env
	}

	for _, id := range []string{"portal-sub-1", "portal-sub-2"} {
		if err := r.handleSubscriptionCreated(context.Background(), event(EventSubscriptionCreated, id)); err != nil {
			t.Fatalf("handleSubscriptionCreated(%s) failed: %v", id, err)
		}
	}
	if len(subs.created) != 2 || subs.created[0].id != "portal-sub-1" || subs.created[1].id != "portal-sub-2" {
		t.Fatalf("created %+v, want portal-sub-1 and portal-sub-2", subs.created)
	}

	if err := r.handleSubscriptionDeleted(context.Background(), event(EventSubscriptionDeleted, "portal-sub-2")); err != nil {
		t.Fatalf("handleSubscriptionDeleted failed: %v", err)
	}
	if len(subs.deleted) != 1 || subs.deleted[0] != "portal-sub-2" {
		t.Fatalf("deleted %v, want [portal-sub-2]", subs.deleted)
	}
}

// statusStore holds one subscription with a status, and records the status updates applied to it.
type statusStore struct {
	fakeSubscriptions
	status  model.SubscriptionStatus
	updates []string
}

func (f *statusStore) FindSyncedSubscription(_, subscriptionID, _, _, _ string, _ *string) (*model.Subscription, error) {
	if subscriptionID != "portal-sub-1" {
		return nil, nil
	}
	return &model.Subscription{UUID: subscriptionID, Status: f.status}, nil
}

func (f *statusStore) UpdateSubscription(subscriptionID, _, _, status, _ string) (*model.Subscription, error) {
	f.updates = append(f.updates, subscriptionID+":"+status)
	return &model.Subscription{UUID: subscriptionID, Status: model.SubscriptionStatus(status)}, nil
}

// A subscription.updated event with the stored status (the API Portal sends one when a subscription
// is renamed) changes nothing; one with another status is applied.
func TestHandleSubscriptionUpdated_SkipsAnUnchangedStatus(t *testing.T) {
	subs := &statusStore{status: model.SubscriptionStatusActive}
	r := &Receiver{subs: subs}
	event := func(status string) *Envelope {
		env := subscriptionCreatedEnvelope(t, map[string]any{
			"subscription_id": "portal-sub-1", "subscriber_id": "alice", "name": "Web app", "status": status,
			"api": map[string]any{"ref_id": "orders", "type": "RestApi"},
		})
		env.EventType = EventSubscriptionUpdated
		return env
	}

	if err := r.handleSubscriptionUpdated(context.Background(), event("ACTIVE")); err != nil {
		t.Fatalf("unchanged status: %v", err)
	}
	if len(subs.updates) != 0 {
		t.Fatalf("updates %v after an unchanged status, want none", subs.updates)
	}
	if err := r.handleSubscriptionUpdated(context.Background(), event("INACTIVE")); err != nil {
		t.Fatalf("changed status: %v", err)
	}
	if len(subs.updates) != 1 || subs.updates[0] != "portal-sub-1:INACTIVE" {
		t.Fatalf("updates %v, want [portal-sub-1:INACTIVE]", subs.updates)
	}
}

// failingLookup fails every subscription lookup.
type failingLookup struct {
	fakeSubscriptions
	err error
}

func (f *failingLookup) FindSyncedSubscription(_, _, _, _, _ string, _ *string) (*model.Subscription, error) {
	return nil, f.err
}

// A failed lookup is returned for every event that acts on an existing subscription, and nothing
// is changed.
func TestHandleSubscriptionEvents_ReturnALookupFailure(t *testing.T) {
	const secret = "shared-secret"
	dec, err := NewDecryptor(secret)
	if err != nil {
		t.Fatal(err)
	}
	lookupErr := errors.New("database unavailable")
	r := &Receiver{subs: &failingLookup{err: lookupErr}, decryptor: dec}
	data := map[string]any{"subscription_id": "portal-sub-1", "subscriber_id": "alice", "status": "INACTIVE",
		"subscription_plan": map[string]any{"ref_id": "gold"},
		"api":               map[string]any{"ref_id": "orders", "type": "RestApi"},
		"token":             encryptFieldForTest(t, secret, "new-token")}

	for eventType, handle := range map[string]func(context.Context, *Envelope) error{
		EventSubscriptionUpdated:          r.handleSubscriptionUpdated,
		EventSubscriptionPlanChanged:      r.handleSubscriptionPlanChanged,
		EventSubscriptionTokenRegenerated: r.handleSubscriptionTokenRegenerated,
	} {
		env := subscriptionCreatedEnvelope(t, data)
		env.EventType = eventType
		if err := handle(context.Background(), env); !errors.Is(err, lookupErr) {
			t.Errorf("%s: err = %v, want the lookup failure", eventType, err)
		}
	}
}
