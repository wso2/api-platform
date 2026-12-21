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
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// A subscriber may hold several API Portal subscriptions to the same API and plan. Each webhook
// event names its subscription by the portal's subscription_id, which is the subscription's UUID
// here, so FindSyncedSubscription must return that one subscription and never another of the
// subscriber's subscriptions to the API.

type syncedArtifacts struct {
	repository.ArtifactRepository
}

func (syncedArtifacts) GetAPIMetadataByHandleAndKind(handle, _, _ string) (*model.APIMetadata, error) {
	switch handle {
	case "orders":
		return &model.APIMetadata{ID: "api-orders"}, nil
	case "billing":
		return &model.APIMetadata{ID: "api-billing"}, nil
	}
	return nil, nil
}

type syncedSubscriptions struct {
	repository.SubscriptionRepository
	rows    []*model.Subscription
	raceID  string
	inserts int
	err     error // when set, every read fails with it
}

func (f *syncedSubscriptions) GetByID(id, orgUUID string) (*model.Subscription, error) {
	if f.err != nil {
		return nil, f.err
	}
	for _, s := range f.rows {
		if s.UUID == id && s.OrganizationUUID == orgUUID {
			return s, nil
		}
	}
	return nil, apperror.SubscriptionNotFound.New()
}

// ListSyncedByAPISubscriberAndApplication mirrors the repository: rows with an empty created_by,
// matching API, subscriber and application.
func (f *syncedSubscriptions) ListSyncedByAPISubscriberAndApplication(apiUUID, subscriberID string, applicationID *string, orgUUID string, limit int) ([]*model.Subscription, error) {
	var out []*model.Subscription
	for _, s := range f.rows {
		sameApp := (applicationID == nil && s.ApplicationID == nil) ||
			(applicationID != nil && s.ApplicationID != nil && *applicationID == *s.ApplicationID)
		if s.ArtifactUUID == apiUUID && s.SubscriberID == subscriberID && s.OrganizationUUID == orgUUID && s.CreatedBy == "" && sameApp {
			out = append(out, s)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func syncedRow(id, api, subscriber, plan, createdBy string) *model.Subscription {
	return &model.Subscription{UUID: id, ArtifactUUID: api, SubscriberID: subscriber, OrganizationUUID: "org-1",
		SubscriptionPlanID: &plan, CreatedBy: createdBy}
}

func TestFindSyncedSubscription_SeveralSubscriptionsOnOnePlan(t *testing.T) {
	portal := model.SubscriptionCreatedByAPIPortal
	subs := &syncedSubscriptions{rows: []*model.Subscription{
		syncedRow("legacy-gold", "api-orders", "alice", "gold", ""),
		syncedRow("portal-gold-1", "api-orders", "alice", "gold", portal),
		syncedRow("portal-gold-2", "api-orders", "alice", "gold", portal),
		syncedRow("portal-silver", "api-orders", "alice", "silver", portal),
		syncedRow("portal-bob-gold", "api-orders", "bob", "gold", portal),
	}}
	s := &SubscriptionService{artifactRepo: syncedArtifacts{}, subscriptionRepo: subs, slogger: newTestLogger()}

	cases := []struct {
		name, id, api, subscriber, want string
	}{
		{"first of two on the same plan", "portal-gold-1", "orders", "alice", "portal-gold-1"},
		{"second of two on the same plan", "portal-gold-2", "orders", "alice", "portal-gold-2"},
		{"another plan", "portal-silver", "orders", "alice", "portal-silver"},
		{"a subscription from before portal IDs, beside newer ones on its plan", "unknown-portal-id", "orders", "alice", "legacy-gold"},
		{"another subscriber's subscription", "portal-bob-gold", "orders", "alice", ""},
		{"the subscription of another API", "portal-gold-1", "billing", "alice", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := s.FindSyncedSubscription("org-1", tc.id, tc.api, "RestApi", tc.subscriber, nil)
			if err != nil {
				t.Fatalf("FindSyncedSubscription failed: %v", err)
			}
			gotID := ""
			if got != nil {
				gotID = got.UUID
			}
			if gotID != tc.want {
				t.Fatalf("found %q, want %q", gotID, tc.want)
			}
		})
	}
}

// Two subscriptions from before portal IDs cannot be told apart, so an event for an unknown
// portal ID finds neither rather than changing the wrong one.
func TestFindSyncedSubscription_AmbiguousLegacySubscriptionsFindNothing(t *testing.T) {
	subs := &syncedSubscriptions{rows: []*model.Subscription{
		syncedRow("legacy-1", "api-orders", "alice", "gold", ""),
		syncedRow("legacy-2", "api-orders", "alice", "gold", ""),
	}}
	s := &SubscriptionService{artifactRepo: syncedArtifacts{}, subscriptionRepo: subs, slogger: newTestLogger()}

	got, err := s.FindSyncedSubscription("org-1", "unknown-portal-id", "orders", "RestApi", "alice", nil)
	if err != nil {
		t.Fatalf("FindSyncedSubscription failed: %v", err)
	}
	if got != nil {
		t.Fatalf("found %q, want none", got.UUID)
	}
}

// Create stores a new row; an ID already stored fails as the database's primary key would.
// raceID is inserted by "another delivery" just before the insert, so the insert fails.
func (f *syncedSubscriptions) Create(sub *model.Subscription) error {
	if sub.UUID == f.raceID {
		f.rows = append(f.rows, syncedRow(sub.UUID, sub.ArtifactUUID, sub.SubscriberID, "", model.SubscriptionCreatedByAPIPortal))
		return apperror.SubscriptionExists.New()
	}
	for _, s := range f.rows {
		if s.UUID == sub.UUID {
			return apperror.SubscriptionExists.New()
		}
	}
	f.inserts++
	f.rows = append(f.rows, sub)
	return nil
}

func (f *syncedSubscriptions) ExistsByAPIAndSubscriber(apiUUID, subscriberID, orgUUID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	for _, s := range f.rows {
		if s.ArtifactUUID == apiUUID && s.SubscriberID == subscriberID && s.OrganizationUUID == orgUUID {
			return true, nil
		}
	}
	return false, nil
}

type syncedAudit struct{ records int }

func (a *syncedAudit) Record(_, _, _, _, _ string) error { a.records++; return nil }

func newSyncedCreateService(subs *syncedSubscriptions) (*SubscriptionService, *syncedAudit) {
	audit := &syncedAudit{}
	return &SubscriptionService{artifactRepo: syncedArtifacts{}, subscriptionRepo: subs, auditRepo: audit,
		slogger: newTestLogger()}, audit
}

// A subscriber may hold several subscriptions to one API when each has its portal ID, and each
// is recorded as created by the API Portal.
func TestCreateSyncedSubscription_SeveralOnOneAPI(t *testing.T) {
	subs := &syncedSubscriptions{}
	s, _ := newSyncedCreateService(subs)
	for _, id := range []string{"portal-1", "portal-2"} {
		sub, err := s.CreateSyncedSubscription(id, "orders", "RestApi", "org-1", "alice", nil, nil, "tok-"+id, "", nil)
		if err != nil {
			t.Fatalf("CreateSyncedSubscription(%s): %v", id, err)
		}
		if sub.UUID != id || sub.CreatedBy != model.SubscriptionCreatedByAPIPortal || sub.UpdatedBy != model.SubscriptionCreatedByAPIPortal {
			t.Fatalf("created %+v", sub)
		}
	}
	if subs.inserts != 2 {
		t.Fatalf("inserts = %d, want 2", subs.inserts)
	}
	// The REST create still allows one per subscriber and API.
	if _, err := s.CreateSubscription("orders", "RestApi", "org-1", "alice", nil, nil, "", "", "user-1"); !apperror.SubscriptionExists.Is(err) {
		t.Fatalf("REST create: err = %v, want SubscriptionExists", err)
	}
}

// A repeated delivery returns the stored subscription and changes nothing.
func TestCreateSyncedSubscription_RepeatedDeliveryChangesNothing(t *testing.T) {
	subs := &syncedSubscriptions{}
	s, audit := newSyncedCreateService(subs)
	first, err := s.CreateSyncedSubscription("portal-1", "orders", "RestApi", "org-1", "alice", nil, nil, "tok", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.CreateSyncedSubscription("portal-1", "orders", "RestApi", "org-1", "alice", nil, nil, "tok", "", nil)
	if err != nil {
		t.Fatalf("repeated delivery: %v", err)
	}
	if again != first || subs.inserts != 1 || audit.records != 1 {
		t.Fatalf("again = %+v, inserts = %d, audit records = %d", again, subs.inserts, audit.records)
	}
}

// An ID that belongs to another API or subscriber is refused.
func TestCreateSyncedSubscription_IDOfAnotherAPIOrSubscriber(t *testing.T) {
	subs := &syncedSubscriptions{rows: []*model.Subscription{
		syncedRow("portal-1", "api-orders", "alice", "gold", model.SubscriptionCreatedByAPIPortal),
	}}
	s, _ := newSyncedCreateService(subs)
	for _, tc := range []struct{ api, subscriber string }{{"billing", "alice"}, {"orders", "bob"}} {
		_, err := s.CreateSyncedSubscription("portal-1", tc.api, "RestApi", "org-1", tc.subscriber, nil, nil, "tok", "", nil)
		if !apperror.SubscriptionExists.Is(err) {
			t.Errorf("%s/%s: err = %v, want SubscriptionExists", tc.api, tc.subscriber, err)
		}
	}
	if _, err := s.CreateSyncedSubscription(" ", "orders", "RestApi", "org-1", "alice", nil, nil, "tok", "", nil); !apperror.ValidationFailed.Is(err) {
		t.Errorf("blank ID: err = %v, want ValidationFailed", err)
	}
}

// When another delivery inserts the same subscription first, the insert's unique violation is
// resolved by reading it back.
func TestCreateSyncedSubscription_ConcurrentDelivery(t *testing.T) {
	subs := &syncedSubscriptions{raceID: "portal-1"}
	s, _ := newSyncedCreateService(subs)
	sub, err := s.CreateSyncedSubscription("portal-1", "orders", "RestApi", "org-1", "alice", nil, nil, "tok", "", nil)
	if err != nil || sub == nil || sub.UUID != "portal-1" {
		t.Fatalf("sub = %+v, err = %v", sub, err)
	}
}

// A blank application ID is no application, and an event that matches no subscription finds none.
func TestFindSyncedSubscription_BlankApplicationAndNoMatch(t *testing.T) {
	subs := &syncedSubscriptions{rows: []*model.Subscription{
		syncedRow("legacy-gold", "api-orders", "alice", "gold", ""),
	}}
	s := &SubscriptionService{artifactRepo: syncedArtifacts{}, subscriptionRepo: subs, slogger: newTestLogger()}

	blank := "  "
	got, err := s.FindSyncedSubscription("org-1", "unknown-portal-id", "orders", "RestApi", "alice", &blank)
	if err != nil || got == nil || got.UUID != "legacy-gold" {
		t.Fatalf("blank application: got %+v, err %v; want legacy-gold", got, err)
	}
	got, err = s.FindSyncedSubscription("org-1", "unknown-portal-id", "orders", "RestApi", "bob", nil)
	if err != nil || got != nil {
		t.Fatalf("no subscription of bob: got %+v, err %v; want none", got, err)
	}
}

// A failed read is returned, never taken as "no such subscription".
func TestSyncedSubscriptions_ReturnAReadFailure(t *testing.T) {
	readErr := errors.New("database unavailable")
	s, _ := newSyncedCreateService(&syncedSubscriptions{err: readErr})

	if _, err := s.FindSyncedSubscription("org-1", "portal-1", "orders", "RestApi", "alice", nil); !errors.Is(err, readErr) {
		t.Errorf("FindSyncedSubscription: err = %v, want the read failure", err)
	}
	if _, err := s.CreateSyncedSubscription("portal-1", "orders", "RestApi", "org-1", "alice", nil, nil, "tok", "", nil); !errors.Is(err, readErr) {
		t.Errorf("CreateSyncedSubscription: err = %v, want the read failure", err)
	}
	if _, err := s.CreateSubscription("orders", "RestApi", "org-1", "alice", nil, nil, "", "", "user-1"); !errors.Is(err, readErr) {
		t.Errorf("CreateSubscription: err = %v, want the read failure", err)
	}
}

// A repeated delivery for an API that no longer resolves is refused, and the subscription is kept.
func TestCreateSyncedSubscription_UnknownAPI(t *testing.T) {
	subs := &syncedSubscriptions{rows: []*model.Subscription{
		syncedRow("portal-1", "api-orders", "alice", "gold", model.SubscriptionCreatedByAPIPortal),
	}}
	s, _ := newSyncedCreateService(subs)
	if _, err := s.CreateSyncedSubscription("portal-1", "retired", "RestApi", "org-1", "alice", nil, nil, "tok", "", nil); !apperror.ArtifactNotFound.Is(err) {
		t.Fatalf("err = %v, want ArtifactNotFound", err)
	}
	if len(subs.rows) != 1 || subs.inserts != 0 {
		t.Fatalf("rows = %d, inserts = %d; want the one row and no insert", len(subs.rows), subs.inserts)
	}
}
