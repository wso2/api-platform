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

package repository

import (
	"errors"
	"strings"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/database"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

// insertSubscriptionRow stores a subscription row with the given creator and a placeholder token.
func insertSubscriptionRow(t *testing.T, db *database.DB, uuid, artifactUUID, orgUUID, subscriber string, applicationID *string, createdBy string) {
	t.Helper()
	query := `
		INSERT INTO subscriptions (uuid, artifact_uuid, subscriber_id, application_id, subscription_token, subscription_token_hash,
			organization_uuid, status, created_by, updated_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, '', ?, ?, 'ACTIVE', ?, ?, datetime('now'), datetime('now'))
	`
	if _, err := db.Exec(query, uuid, artifactUUID, subscriber, applicationID, "hash-"+uuid, orgUUID, createdBy, createdBy); err != nil {
		t.Fatalf("failed to insert subscription %s: %v", uuid, err)
	}
}

func subscriptionUUIDs(subs []*model.Subscription) []string {
	ids := make([]string, 0, len(subs))
	for _, s := range subs {
		ids = append(ids, s.UUID)
	}
	return ids
}

// Only subscriptions with an empty created_by are returned, never those recorded as created by the
// API Portal or by a REST caller.
func TestSubscriptionRepo_ListSynced_OnlyFindsSubscriptionsSyncedBeforePortalIDs(t *testing.T) {
	db, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)

	orgUUID := "org-synced-subs"
	projectUUID := "project-synced-subs"
	createTestOrganizationAndProject(t, db, orgUUID, projectUUID)
	artifactUUID := createTestArtifactAPI(t, db, orgUUID, projectUUID)

	insertSubscriptionRow(t, db, "legacy-alice", artifactUUID, orgUUID, "alice", nil, "")
	insertSubscriptionRow(t, db, "portal-alice", artifactUUID, orgUUID, "alice", nil, model.SubscriptionCreatedByAPIPortal)
	insertSubscriptionRow(t, db, "rest-alice", artifactUUID, orgUUID, "alice", nil, "internal-user-uuid")
	insertSubscriptionRow(t, db, "legacy-alice-app", artifactUUID, orgUUID, "alice", strPtr("app-a"), "")
	insertSubscriptionRow(t, db, "portal-alice-app", artifactUUID, orgUUID, "alice", strPtr("app-b"), model.SubscriptionCreatedByAPIPortal)
	insertSubscriptionRow(t, db, "legacy-bob", artifactUUID, orgUUID, "bob", nil, "")

	repo := &SubscriptionRepo{db: db}

	cases := []struct {
		name        string
		subscriber  string
		application *string
		want        []string
	}{
		{"without an application", "alice", nil, []string{"legacy-alice"}},
		{"blank application is no application", "alice", strPtr(""), []string{"legacy-alice"}},
		{"bound to an application", "alice", strPtr("app-a"), []string{"legacy-alice-app"}},
		{"only a newer subscription for the application", "alice", strPtr("app-b"), []string{}},
		{"another subscriber", "bob", nil, []string{"legacy-bob"}},
		{"no subscription", "carol", nil, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := repo.ListSyncedByAPISubscriberAndApplication(artifactUUID, tc.subscriber, tc.application, orgUUID, 2)
			if err != nil {
				t.Fatalf("ListSyncedByAPISubscriberAndApplication failed: %v", err)
			}
			ids := subscriptionUUIDs(got)
			if len(ids) != len(tc.want) {
				t.Fatalf("got %v, want %v", ids, tc.want)
			}
			for i := range ids {
				if ids[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", ids, tc.want)
				}
			}
		})
	}
}

// A subscriber may hold several API Portal subscriptions to the same API: the schema has no
// one-per-subscriber constraint, and each subscription is found by its own UUID.
func TestSubscriptionRepo_SeveralPortalSubscriptionsToOneAPI(t *testing.T) {
	db, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)

	orgUUID := "org-multi-subs"
	projectUUID := "project-multi-subs"
	createTestOrganizationAndProject(t, db, orgUUID, projectUUID)
	artifactUUID := createTestArtifactAPI(t, db, orgUUID, projectUUID)

	for _, id := range []string{"portal-gold-1", "portal-gold-2", "portal-gold-3"} {
		insertSubscriptionRow(t, db, id, artifactUUID, orgUUID, "alice", nil, model.SubscriptionCreatedByAPIPortal)
	}

	repo := &SubscriptionRepo{db: db}
	for _, id := range []string{"portal-gold-1", "portal-gold-2", "portal-gold-3"} {
		sub, err := repo.GetByID(id, orgUUID)
		if err != nil {
			t.Fatalf("GetByID(%s) failed: %v", id, err)
		}
		if sub.UUID != id || sub.SubscriberID != "alice" || sub.ArtifactUUID != artifactUUID {
			t.Fatalf("GetByID(%s) = %+v", id, sub)
		}
	}
	// None of them is a subscription from before portal IDs.
	synced, err := repo.ListSyncedByAPISubscriberAndApplication(artifactUUID, "alice", nil, orgUUID, 2)
	if err != nil {
		t.Fatalf("ListSyncedByAPISubscriberAndApplication failed: %v", err)
	}
	if len(synced) != 0 {
		t.Fatalf("synced = %v, want none", subscriptionUUIDs(synced))
	}
}

// A failed query or an unreadable row is an error, not an empty list.
func TestSubscriptionRepo_ListSynced_ReportsAReadFailure(t *testing.T) {
	db, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)

	orgUUID := "org-synced-fail"
	projectUUID := "project-synced-fail"
	createTestOrganizationAndProject(t, db, orgUUID, projectUUID)
	artifactUUID := createTestArtifactAPI(t, db, orgUUID, projectUUID)
	insertSubscriptionRow(t, db, "legacy-alice", artifactUUID, orgUUID, "alice", nil, "")
	if _, err := db.Exec(`UPDATE subscriptions SET created_at = x'00' WHERE uuid = 'legacy-alice'`); err != nil {
		t.Fatal(err)
	}
	repo := &SubscriptionRepo{db: db}

	if _, err := repo.ListSyncedByAPISubscriberAndApplication(artifactUUID, "alice", nil, orgUUID, 2); err == nil || !strings.Contains(err.Error(), "failed to scan subscription") {
		t.Errorf("an unreadable row: err = %v, want a scan failure", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ListSyncedByAPISubscriberAndApplication(artifactUUID, "alice", nil, orgUUID, 2); err == nil {
		t.Error("a closed database: want an error")
	}
}

// Every engine's duplicate-key error is a subscription that already exists.
func TestIsSubscriptionUniqueViolation(t *testing.T) {
	for msg, want := range map[string]bool{
		"UNIQUE constraint failed: subscriptions.uuid":                                                  true,
		"ERROR: duplicate key value violates unique constraint \"subscriptions_pkey\" (SQLSTATE 23505)": true,
		"Error 1062 (23000): Duplicate entry 'x' for key 'PRIMARY'":                                     true,
		"mssql: Violation of PRIMARY KEY constraint 'PK_subscriptions'.":                                true,
		"mssql: Violation of UNIQUE KEY constraint 'UQ_subscriptions_token'.":                           true,
		"mssql: Cannot insert duplicate key row in object 'dbo.subscriptions'":                          true,
		"UNIQUE constraint failed: applications.uuid":                                                   false,
		"connection refused": false,
	} {
		if got := isSubscriptionUniqueViolation(errors.New(msg)); got != want {
			t.Errorf("isSubscriptionUniqueViolation(%q) = %v, want %v", msg, got, want)
		}
	}
	if isSubscriptionUniqueViolation(nil) {
		t.Error("isSubscriptionUniqueViolation(nil) = true")
	}
}
