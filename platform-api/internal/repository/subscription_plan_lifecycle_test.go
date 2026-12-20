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
	"slices"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/model"
)

// A plan records where it was made and, for a plan an API Portal sent, when it last changed there; a
// plan made here reads as made in the control plane.
func TestSubscriptionPlanRepo_OriginAndSourceTime(t *testing.T) {
	repo := NewSubscriptionPlanRepo(newPlanTestDB(t))
	if err := repo.Create(newPlan("gold")); err != nil {
		t.Fatalf("Create gold: %v", err)
	}
	changedAt := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	portal := newPlan("portal-gold")
	portal.Origin = model.SubscriptionPlanOriginAPIPortal
	portal.SourceChangedAt = &changedAt
	if err := repo.Create(portal); err != nil {
		t.Fatalf("Create portal-gold: %v", err)
	}

	gold, err := repo.GetByHandleAndOrg("gold", "org-1")
	if err != nil || gold.Origin != model.SubscriptionPlanOriginControlPlane || gold.SourceChangedAt != nil || gold.Deprecated() {
		t.Fatalf("gold = %+v, %v: want made here, current", gold, err)
	}
	got, err := repo.GetByHandleAndOrg("portal-gold", "org-1")
	if err != nil || got.Origin != model.SubscriptionPlanOriginAPIPortal || got.SourceChangedAt == nil || !got.SourceChangedAt.Equal(changedAt) {
		t.Fatalf("portal-gold = %+v, %v: want made at the portal, changed at %v", got, err, changedAt)
	}

	later := changedAt.Add(time.Hour)
	got.SourceChangedAt = &later
	got.Description = "Updated at the portal"
	if err := repo.Update(got); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got, _ = repo.GetByHandleAndOrg("portal-gold", "org-1"); got.SourceChangedAt == nil || !got.SourceChangedAt.Equal(later) {
		t.Fatalf("source time after update = %v, want %v", got.SourceChangedAt, later)
	}
}

// Deprecating keeps the plan, once: a second deprecation reports nothing changed and keeps the first
// time. An update doesn't undo it. Deprecated plans are listed after the current ones.
func TestSubscriptionPlanRepo_Deprecate(t *testing.T) {
	repo := NewSubscriptionPlanRepo(newPlanTestDB(t))
	for _, h := range []string{"bronze", "silver", "gold"} {
		if err := repo.Create(newPlan(h)); err != nil {
			t.Fatalf("Create %s: %v", h, err)
		}
		time.Sleep(5 * time.Millisecond) // distinct created_at, newest last
	}
	silver, _ := repo.GetByHandleAndOrg("silver", "org-1")
	at := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	portalAt := at.Add(-time.Minute)
	ok, err := repo.Deprecate(silver.UUID, "org-1", "admin", at, &portalAt)
	if err != nil || !ok {
		t.Fatalf("Deprecate: %v, %v", ok, err)
	}
	if ok, err := repo.Deprecate(silver.UUID, "org-1", "admin", at.Add(time.Hour), nil); err != nil || ok {
		t.Fatalf("Deprecate again: %v, %v, want nothing changed", ok, err)
	}
	if ok, err := repo.Deprecate("missing", "org-1", "admin", at, nil); err != nil || ok {
		t.Fatalf("Deprecate a missing plan: %v, %v, want nothing changed", ok, err)
	}

	silver, _ = repo.GetByHandleAndOrg("silver", "org-1")
	if !silver.Deprecated() || !silver.DeprecatedAt.Equal(at) || silver.UpdatedBy != "admin" ||
		silver.SourceChangedAt == nil || !silver.SourceChangedAt.Equal(portalAt) {
		t.Fatalf("silver = %+v, want deprecated at %v by admin, portal time %v", silver, at, portalAt)
	}
	// A deprecated plan can't change: the update is refused and the plan stays deprecated.
	silver.Description = "changed"
	if err := repo.Update(silver); !errors.Is(err, ErrPlanDeprecated) {
		t.Fatalf("Update of a deprecated plan = %v, want ErrPlanDeprecated", err)
	}
	if silver, _ = repo.GetByHandleAndOrg("silver", "org-1"); !silver.Deprecated() || silver.Description == "changed" {
		t.Fatalf("silver = %+v, want it deprecated and unchanged", silver)
	}

	list, err := repo.ListByOrganization("org-1", ListOptions{Limit: 10}, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var order []string
	for _, p := range list {
		order = append(order, p.Handle)
	}
	if want := []string{"gold", "bronze", "silver"}; !slices.Equal(order, want) {
		t.Fatalf("list order = %v, want current plans newest first, then the deprecated one: %v", order, want)
	}
}

// A portal deprecation older than the plan's last change at the portal changes nothing, even when the
// caller read the plan before that change: the plan stays current and keeps its source time. A current
// one deprecates it.
func TestSubscriptionPlanRepo_DeprecateIgnoresAnOutOfDatePortalDeprecation(t *testing.T) {
	repo := NewSubscriptionPlanRepo(newPlanTestDB(t))
	made := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	plan := newPlan("portal-gold")
	plan.Origin = model.SubscriptionPlanOriginAPIPortal
	plan.SourceChangedAt = &made
	if err := repo.Create(plan); err != nil {
		t.Fatalf("Create: %v", err)
	}
	read, _ := repo.GetByHandleAndOrg("portal-gold", "org-1")

	changed := made.Add(2 * time.Hour)
	updated, _ := repo.GetByHandleAndOrg("portal-gold", "org-1")
	updated.SourceChangedAt = &changed
	if err := repo.Update(updated); err != nil {
		t.Fatalf("Update: %v", err)
	}

	between := made.Add(time.Hour)
	if ok, err := repo.Deprecate(read.UUID, "org-1", "", time.Now(), &between); err != nil || ok {
		t.Fatalf("Deprecate out of date: %v, %v, want nothing changed", ok, err)
	}
	got, _ := repo.GetByHandleAndOrg("portal-gold", "org-1")
	if got.Deprecated() || got.SourceChangedAt == nil || !got.SourceChangedAt.Equal(changed) {
		t.Fatalf("plan = %+v, want current with source time %v", got, changed)
	}

	current := made.Add(3 * time.Hour)
	if ok, err := repo.Deprecate(read.UUID, "org-1", "", time.Now(), &current); err != nil || !ok {
		t.Fatalf("Deprecate current: %v, %v, want deprecated", ok, err)
	}
	if got, _ = repo.GetByHandleAndOrg("portal-gold", "org-1"); !got.Deprecated() || !got.SourceChangedAt.Equal(current) {
		t.Fatalf("plan = %+v, want deprecated with source time %v", got, current)
	}
}

// A database whose upgrade script hasn't run has none of origin, source_changed_at and deprecated_at:
// plans still save and read, as made here and current, and deprecating is refused with a clear error.
func TestSubscriptionPlanRepo_WithoutLifecycleColumns(t *testing.T) {
	db := newPlanTestDB(t)
	for _, column := range []string{"origin", "source_changed_at", "deprecated_at"} {
		if _, err := db.Exec(`ALTER TABLE subscription_plans DROP COLUMN ` + column); err != nil {
			t.Fatalf("drop %s: %v", column, err)
		}
	}
	repo := NewSubscriptionPlanRepo(db)
	plan := newPlan("gold")
	plan.Origin = model.SubscriptionPlanOriginAPIPortal
	if err := repo.Create(plan); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := repo.GetByHandleAndOrg("gold", "org-1")
	if err != nil || got.OriginOrDefault() != model.SubscriptionPlanOriginControlPlane || got.Deprecated() {
		t.Fatalf("gold = %+v, %v: want read as made here and current", got, err)
	}
	got.Description = "updated"
	if err := repo.Update(got); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if _, err := repo.ListByOrganization("org-1", ListOptions{Limit: 10}, ""); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := repo.Deprecate(got.UUID, "org-1", "admin", time.Now(), nil); !errors.Is(err, ErrPlanLifecycleColumnsMissing) {
		t.Fatalf("Deprecate: err = %v, want ErrPlanLifecycleColumnsMissing", err)
	}
}

// The plans a gateway pulls are those any subscription to its artifacts is on.
func TestSubscriptionPlanRepo_SubscribedPlans(t *testing.T) {
	db, cleanup := setupTestDBWithoutForeignKeys(t)
	t.Cleanup(cleanup)
	repo := NewSubscriptionPlanRepo(db)
	for _, stmt := range []string{
		`INSERT INTO artifact_gateway_mappings (artifact_uuid, organization_uuid, gateway_uuid) VALUES ('api-1', 'org-1', 'gw-1')`,
		`INSERT INTO artifact_gateway_mappings (artifact_uuid, organization_uuid, gateway_uuid) VALUES ('api-1', 'org-1', 'gw-2')`,
		`INSERT INTO artifact_gateway_mappings (artifact_uuid, organization_uuid, gateway_uuid) VALUES ('api-2', 'org-1', 'gw-3')`,
		`INSERT INTO subscriptions (uuid, artifact_uuid, subscriber_id, subscription_token, subscription_token_hash,
			subscription_plan_uuid, organization_uuid, status) VALUES ('s1', 'api-1', 'dev-1', 't1', 'h1', 'plan-gold', 'org-1', 'ACTIVE')`,
		`INSERT INTO subscriptions (uuid, artifact_uuid, subscriber_id, subscription_token, subscription_token_hash,
			subscription_plan_uuid, organization_uuid, status) VALUES ('s2', 'api-2', 'dev-2', 't2', 'h2', 'plan-gold', 'org-1', 'INACTIVE')`,
		`INSERT INTO subscriptions (uuid, artifact_uuid, subscriber_id, subscription_token, subscription_token_hash,
			subscription_plan_uuid, organization_uuid, status) VALUES ('s3', 'api-2', 'dev-3', 't3', 'h3', 'plan-silver', 'org-1', 'ACTIVE')`,
		`INSERT INTO subscriptions (uuid, artifact_uuid, subscriber_id, subscription_token, subscription_token_hash,
			organization_uuid, status) VALUES ('s4', 'api-2', 'dev-4', 't4', 'h4', 'org-1', 'ACTIVE')`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	plans, err := repo.SubscribedPlanUUIDsForGateway("gw-3", "org-1")
	if err != nil || len(plans) != 2 || !plans["plan-gold"] || !plans["plan-silver"] {
		t.Fatalf("plans for gw-3 = %v, %v: want gold (an inactive subscription counts) and silver", plans, err)
	}
	if plans, err := repo.SubscribedPlanUUIDsForGateway("gw-1", "org-1"); err != nil || len(plans) != 1 || !plans["plan-gold"] {
		t.Fatalf("plans for gw-1 = %v, %v: want gold", plans, err)
	}
}

// A plan's name is taken when another plan of the organization has it, deprecated or not; the plan itself
// and other organizations don't count.
func TestSubscriptionPlanRepo_ExistsByNameAndOrg(t *testing.T) {
	repo := NewSubscriptionPlanRepo(newPlanTestDB(t))
	gold := newPlan("gold")
	gold.Name = "Gold"
	if err := repo.Create(gold); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ok, err := repo.Deprecate(gold.UUID, "org-1", "admin", time.Now(), nil); err != nil || !ok {
		t.Fatalf("Deprecate: %v, %v", ok, err)
	}
	for _, tc := range []struct {
		name, org, except string
		want              bool
	}{
		{"Gold", "org-1", "", true},
		{" Gold ", "org-1", "", true},
		{"Gold", "org-1", gold.UUID, false},
		{"Silver", "org-1", "", false},
		{"Gold", "org-2", "", false},
	} {
		if got, err := repo.ExistsByNameAndOrg(tc.name, tc.org, tc.except); err != nil || got != tc.want {
			t.Errorf("ExistsByNameAndOrg(%q, %q, %q) = %v, %v; want %v", tc.name, tc.org, tc.except, got, err, tc.want)
		}
	}

	// A name an earlier release stored with surrounding spaces is found by the trimmed name.
	padded := newPlan("padded")
	padded.Name = " Platinum "
	if err := repo.Create(padded); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got, err := repo.ExistsByNameAndOrg("Platinum", "org-1", ""); err != nil || !got {
		t.Errorf("ExistsByNameAndOrg(%q) for a stored %q = %v, %v; want true", "Platinum", padded.Name, got, err)
	}

	// A stored name padded with tabs and line breaks matches too, on every database: the names are
	// compared in Go with strings.TrimSpace on both sides.
	tabbed := newPlan("tabbed")
	tabbed.Name = "\tDiamond\n"
	if err := repo.Create(tabbed); err != nil {
		t.Fatalf("Create: %v", err)
	}
	for _, name := range []string{"Diamond", " Diamond\t"} {
		if got, err := repo.ExistsByNameAndOrg(name, "org-1", ""); err != nil || !got {
			t.Errorf("ExistsByNameAndOrg(%q) for a stored %q = %v, %v; want true", name, tabbed.Name, got, err)
		}
	}
	if got, err := repo.ExistsByNameAndOrg("Diamond", "org-1", tabbed.UUID); err != nil || got {
		t.Errorf("ExistsByNameAndOrg excluding the plan itself = %v, %v; want false", got, err)
	}
}

// Windows of equal length are put in one order whatever order they come in, so the single legacy
// limit is the same on save and on read.
func TestSortWindows_EqualLengthsHaveOneOrder(t *testing.T) {
	a := []model.ConditionWindow{{Count: 500, TimeAmount: 62, TimeUnit: "DAY"}, {Count: 20, TimeAmount: 2, TimeUnit: "MONTH"}}
	b := []model.ConditionWindow{a[1], a[0]}
	sortWindows(a)
	sortWindows(b)
	if a[0] != b[0] || a[1] != b[1] {
		t.Fatalf("equal-length windows sorted by input order: %v vs %v", a, b)
	}
}

// An update of a plan deprecated after it was read changes nothing and returns ErrPlanDeprecated: the
// check is in the update statement itself.
func TestSubscriptionPlanRepo_UpdateRefusesADeprecatedPlan(t *testing.T) {
	repo := NewSubscriptionPlanRepo(newPlanTestDB(t))
	plan := newPlan("stale")
	plan.Name = "Stale"
	if err := repo.Create(plan); err != nil {
		t.Fatalf("Create: %v", err)
	}
	read, err := repo.GetByID(plan.UUID, "org-1")
	if err != nil || read == nil {
		t.Fatalf("GetByID: %v", err)
	}
	if ok, err := repo.Deprecate(plan.UUID, "org-1", "admin", time.Now(), nil); err != nil || !ok {
		t.Fatalf("Deprecate: %v, %v", ok, err)
	}
	read.Name = "Changed after deprecation"
	if err := repo.Update(read); !errors.Is(err, ErrPlanDeprecated) {
		t.Fatalf("Update of a deprecated plan = %v, want ErrPlanDeprecated", err)
	}
	if got, _ := repo.GetByID(plan.UUID, "org-1"); got == nil || got.Name != "Stale" {
		t.Fatalf("the deprecated plan was changed: %+v", got)
	}
}
