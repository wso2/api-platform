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
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/model"
)

// TestRemovePlansFromDrafts: a plan detached from an API leaves the API's draft, while the live listing
// keeps it until its next publish, and a plan still attached stays in the draft.
func TestRemovePlansFromDrafts(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	repo := NewPublicationRepo(tdb.db)
	planHandle := "plan-" + g.plan[:8]

	other := id()
	tdb.exec(t, `INSERT INTO subscription_plans (uuid, handle, display_name, organization_uuid) VALUES (?, ?, ?, ?)`,
		other, "other-plan", "Other plan", g.org)
	both := []model.PublicationSelection{
		{UUID: g.plan, Handle: planHandle, DisplayName: "Plan"},
		{UUID: other, Handle: "other-plan", DisplayName: "Other plan"},
	}
	listing := func() *model.Publication {
		return &model.Publication{
			OrganizationUUID: g.org, ArtifactUUID: g.apiArtifact, APIPortalUUID: g.apiPortal,
			DisplayName: "Listing", Version: "1.0.0", AgentVisibility: "VISIBLE",
		}
	}

	// Published with both plans, then a new draft that offers both too.
	saved, err := repo.SaveDraftDetails(listing(), both, nil, "actor")
	if err != nil {
		t.Fatalf("saving the first draft: %v", err)
	}
	if _, _, err := repo.PromoteDraftToPublication(g.apiArtifact, g.apiPortal, g.org, "actor", saved.UpdatedAt, time.Now().UTC(), both, nil); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	if _, err := repo.SaveDraftDetails(listing(), both, nil, "actor"); err != nil {
		t.Fatalf("saving the second draft: %v", err)
	}

	removed, err := repo.RemovePlansFromDrafts(g.apiArtifact, g.org, []string{planHandle})
	if err != nil {
		t.Fatalf("removing the plan from the drafts: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed %d draft selections, want 1", removed)
	}

	_, draftPlans, _, err := repo.GetDraft(g.apiArtifact, g.apiPortal, g.org)
	if err != nil {
		t.Fatalf("reading the draft: %v", err)
	}
	if len(draftPlans) != 1 || draftPlans[0].UUID != other {
		t.Errorf("draft plans = %+v, want only the plan still attached", draftPlans)
	}
	_, livePlans, _, err := repo.GetPublication(g.apiArtifact, g.apiPortal, g.org)
	if err != nil {
		t.Fatalf("reading the publication: %v", err)
	}
	if len(livePlans) != 2 {
		t.Errorf("live plans = %+v, want both: the listing keeps them until its next publish", livePlans)
	}

	// Nothing to remove: no error, nothing removed.
	if removed, err := repo.RemovePlansFromDrafts(g.apiArtifact, g.org, nil); err != nil || removed != 0 {
		t.Errorf("RemovePlansFromDrafts(nil) = %d, %v; want 0, nil", removed, err)
	}
	if removed, err := repo.RemovePlansFromDrafts(g.apiArtifact, g.org, []string{"not-a-plan"}); err != nil || removed != 0 {
		t.Errorf("RemovePlansFromDrafts(unknown) = %d, %v; want 0, nil", removed, err)
	}
}

// TestAttachedPlanHandles reads the plans attached to an artifact from its configuration, written as
// objects or as plain handles; an artifact that lists none offers every active plan.
func TestAttachedPlanHandles(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	repo := NewArtifactRepo(tdb.db)
	setConfig := func(config string) {
		tdb.exec(t, `UPDATE rest_apis SET configuration = ? WHERE uuid = ?`, []byte(config), g.apiArtifact)
	}

	for _, c := range []struct {
		name, config string
		want         []string
		listed       bool
	}{
		{"none listed", `{}`, nil, false},
		{"an empty list", `{"subscriptionPlans":[]}`, nil, false},
		{"objects", `{"subscriptionPlans":[{"id":"gold"},{"id":"silver","displayName":"Silver"}]}`, []string{"gold", "silver"}, true},
		{"plain handles", `{"subscriptionPlans":["gold"]}`, []string{"gold"}, true},
	} {
		setConfig(c.config)
		got, listed, err := repo.AttachedPlanHandles(g.apiArtifact, "rest-api", g.org)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if listed != c.listed || strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%s: got %v, listed %v; want %v, listed %v", c.name, got, listed, c.want, c.listed)
		}
	}

	if got, listed, err := repo.AttachedPlanHandles(id(), "rest-api", g.org); err != nil || listed || got != nil {
		t.Errorf("unknown artifact: got %v, %v, %v; want nothing", got, listed, err)
	}
	if _, _, err := repo.AttachedPlanHandles(g.apiArtifact, "not-a-kind", g.org); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

// TestAddPlansToDrafts: a newly attached plan starts selected, once, in a first draft (for a portal the API
// isn't published to), but not in the draft of a published listing, which starts from what the listing offers.
func TestAddPlansToDrafts(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	repo := NewPublicationRepo(tdb.db)
	planHandle := "plan-" + g.plan[:8]

	other := id()
	tdb.exec(t, `INSERT INTO subscription_plans (uuid, handle, display_name, organization_uuid) VALUES (?, ?, ?, ?)`,
		other, "other-plan", "Other plan", g.org)
	secondPortal := id()
	tdb.exec(t, `INSERT INTO api_portals (uuid, organization_uuid, handle, display_name, status, internal_auth_key, metadata) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		secondPortal, g.org, "portal-"+secondPortal[:8], "second portal", "active", []byte("dummy-key"), []byte("{}"))
	listing := func(portal string) *model.Publication {
		return &model.Publication{
			OrganizationUUID: g.org, ArtifactUUID: g.apiArtifact, APIPortalUUID: portal,
			DisplayName: "Listing", Version: "1.0.0", AgentVisibility: "VISIBLE",
		}
	}
	first := []model.PublicationSelection{{UUID: g.plan, Handle: planHandle, DisplayName: "Plan"}}
	// Published on the first portal, then a new draft there; only a first draft on the second.
	saved, err := repo.SaveDraftDetails(listing(g.apiPortal), first, nil, "actor")
	if err != nil {
		t.Fatalf("saving the first draft: %v", err)
	}
	if _, _, err := repo.PromoteDraftToPublication(g.apiArtifact, g.apiPortal, g.org, "actor", saved.UpdatedAt, time.Now().UTC(), first, nil); err != nil {
		t.Fatalf("publishing: %v", err)
	}
	if _, err := repo.SaveDraftDetails(listing(g.apiPortal), first, nil, "actor"); err != nil {
		t.Fatalf("saving the published listing's draft: %v", err)
	}
	if _, err := repo.SaveDraftDetails(listing(secondPortal), first, nil, "actor"); err != nil {
		t.Fatalf("saving the second portal's first draft: %v", err)
	}

	added, err := repo.AddPlansToDrafts(g.apiArtifact, g.org, "actor", []string{"other-plan", planHandle})
	if err != nil {
		t.Fatalf("adding the plan to the drafts: %v", err)
	}
	if added != 1 {
		t.Errorf("added %d draft selections, want 1: only the first draft, and the plan it selects isn't added again", added)
	}
	draftHandles := func(portal string) []string {
		_, plans, _, err := repo.GetDraft(g.apiArtifact, portal, g.org)
		if err != nil {
			t.Fatalf("reading the draft: %v", err)
		}
		var handles []string
		for _, p := range plans {
			handles = append(handles, p.Handle)
		}
		return handles
	}
	if got := draftHandles(secondPortal); len(got) != 2 {
		t.Errorf("first draft plans = %v, want both", got)
	}
	if got := draftHandles(g.apiPortal); len(got) != 1 || got[0] != planHandle {
		t.Errorf("published listing's draft plans = %v, want only the one it selected", got)
	}
	_, livePlans, _, err := repo.GetPublication(g.apiArtifact, g.apiPortal, g.org)
	if err != nil {
		t.Fatalf("reading the publication: %v", err)
	}
	if len(livePlans) != 1 {
		t.Errorf("live plans = %+v, want only the published one", livePlans)
	}
	if added, err := repo.AddPlansToDrafts(g.apiArtifact, g.org, "actor", []string{"other-plan"}); err != nil || added != 0 {
		t.Errorf("adding it again = %d, %v; want 0, nil", added, err)
	}
}

// TestRemovePlansFromDraftsExcept: when an API that listed no plans gets a plan list, its draft keeps only
// the listed plans, and the live listing keeps all of its plans until its next publish.
func TestRemovePlansFromDraftsExcept(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	repo := NewPublicationRepo(tdb.db)
	planHandle := "plan-" + g.plan[:8]

	other := id()
	tdb.exec(t, `INSERT INTO subscription_plans (uuid, handle, display_name, organization_uuid) VALUES (?, ?, ?, ?)`,
		other, "other-plan", "Other plan", g.org)
	both := []model.PublicationSelection{
		{UUID: g.plan, Handle: planHandle, DisplayName: "Plan"},
		{UUID: other, Handle: "other-plan", DisplayName: "Other plan"},
	}
	if _, err := repo.SaveDraftDetails(&model.Publication{
		OrganizationUUID: g.org, ArtifactUUID: g.apiArtifact, APIPortalUUID: g.apiPortal,
		DisplayName: "Listing", Version: "1.0.0", AgentVisibility: "VISIBLE",
	}, both, nil, "actor"); err != nil {
		t.Fatalf("saving the draft: %v", err)
	}

	removed, err := repo.RemovePlansFromDraftsExcept(g.apiArtifact, g.org, []string{planHandle})
	if err != nil {
		t.Fatalf("removing the unlisted plans from the drafts: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed %d draft selections, want 1", removed)
	}
	_, draftPlans, _, err := repo.GetDraft(g.apiArtifact, g.apiPortal, g.org)
	if err != nil {
		t.Fatalf("reading the draft: %v", err)
	}
	if len(draftPlans) != 1 || draftPlans[0].UUID != g.plan {
		t.Errorf("draft plans = %+v, want only the listed plan", draftPlans)
	}

	// No list to keep: nothing removed.
	if removed, err := repo.RemovePlansFromDraftsExcept(g.apiArtifact, g.org, nil); err != nil || removed != 0 {
		t.Errorf("RemovePlansFromDraftsExcept(nil) = %d, %v; want 0, nil", removed, err)
	}
}

// Taking a plan out of a draft advances the draft's revision, so a publish that read the draft before
// the change is refused instead of promoting the older selection.
func TestRemovePlansFromDrafts_AdvancesTheDraftRevision(t *testing.T) {
	tdb := openSchemaDB(t)
	g := seedOrgGraph(t, tdb)
	repo := NewPublicationRepo(tdb.db)
	planHandle := "plan-" + g.plan[:8]
	selection := []model.PublicationSelection{{UUID: g.plan, Handle: planHandle, DisplayName: "Plan"}}
	saved, err := repo.SaveDraftDetails(&model.Publication{
		OrganizationUUID: g.org, ArtifactUUID: g.apiArtifact, APIPortalUUID: g.apiPortal,
		DisplayName: "Listing", Version: "1.0.0", AgentVisibility: "VISIBLE",
	}, selection, nil, "actor")
	if err != nil {
		t.Fatalf("saving the draft: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	if removed, err := repo.RemovePlansFromDrafts(g.apiArtifact, g.org, []string{planHandle}); err != nil || removed != 1 {
		t.Fatalf("removing the plan from the draft: %d, %v", removed, err)
	}
	if _, _, err := repo.PromoteDraftToPublication(g.apiArtifact, g.apiPortal, g.org, "actor", saved.UpdatedAt, time.Now().UTC(), selection, nil); err == nil {
		t.Fatal("a publish of the draft as read before the plan was removed went through; want it refused")
	}
}
