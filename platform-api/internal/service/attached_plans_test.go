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
	"bytes"
	"database/sql"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
)

func TestStampAttachedPlans_StoresNameAndTime(t *testing.T) {
	repo := &publicationPlanRepo{plans: map[string]*model.SubscriptionPlan{"gold": {Handle: "gold", Name: "Gold"}}}
	now := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	got, err := stampAttachedPlans(repo, model.AttachedPlansFromHandles([]string{"gold", "gone"}), "org", now)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].DisplayName != "Gold" || got[0].AttachedAt == nil || !got[0].AttachedAt.Equal(now) {
		t.Errorf("gold = %+v", got[0])
	}
	if got[1].Handle != "gone" || got[1].DisplayName != "" || got[1].AttachedAt != nil {
		t.Errorf("a plan not in the catalog keeps only its handle, got %+v", got[1])
	}
}

func TestAnnotatePlanRefs_StatusByThePublicationRule(t *testing.T) {
	attached := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	repo := &publicationPlanRepo{plans: map[string]*model.SubscriptionPlan{
		"same":    {Handle: "same", Name: "Same", UpdatedAt: attached.Add(-time.Hour)},
		"renamed": {Handle: "renamed", Name: "Renamed now", UpdatedAt: attached.Add(time.Hour)},
		"legacy":  {Handle: "legacy", Name: "Legacy", UpdatedAt: attached.Add(time.Hour)},
	}}
	stored := model.AttachedPlans{
		{Handle: "same", DisplayName: "Same", AttachedAt: &attached},
		{Handle: "renamed", DisplayName: "Renamed", AttachedAt: &attached},
		{Handle: "deleted", DisplayName: "Deleted plan", AttachedAt: &attached},
		{Handle: "legacy"}, // stored as a handle string before the details were kept
	}
	refs := *toRefs(stored)
	if err := annotatePlanRefs(repo, &refs, stored, "org"); err != nil {
		t.Fatal(err)
	}
	want := map[string][2]string{
		"same":    {"Same", "UNCHANGED"},
		"renamed": {"Renamed now", "UPDATED"},
		"deleted": {"Deleted plan", "DELETED"},
		"legacy":  {"Legacy", "UNCHANGED"},
	}
	for _, r := range refs {
		w := want[r.Id]
		if r.DisplayName == nil || *r.DisplayName != w[0] || r.SourceStatus == nil || string(*r.SourceStatus) != w[1] {
			t.Errorf("%s = %v / %v, want %v", r.Id, deref(r.DisplayName), r.SourceStatus, w)
		}
	}
}

func TestPlanRefsWithHandles_DropsReadOnlyFields(t *testing.T) {
	refs := planRefsWithHandles([]string{"gold"})
	if len(refs) != 1 || refs[0].Id != "gold" || refs[0].DisplayName != nil || refs[0].SourceStatus != nil {
		t.Fatalf("got %+v", refs)
	}
}

func toRefs(plans model.AttachedPlans) *[]api.SubscriptionPlanRef {
	refs := make([]api.SubscriptionPlanRef, 0, len(plans))
	for _, p := range plans {
		name := p.DisplayName
		refs = append(refs, api.SubscriptionPlanRef{Id: p.Handle, DisplayName: &name})
	}
	return &refs
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// handlePlanRepo answers the single-plan lookups that validateSubscriptionPlanHandles makes.
type handlePlanRepo struct {
	publicationPlanRepo
}

func (f *handlePlanRepo) GetByHandleAndOrg(handle, _ string) (*model.SubscriptionPlan, error) {
	if p, ok := f.plans[handle]; ok {
		return p, nil
	}
	return nil, sql.ErrNoRows
}

func TestGraphQLCreate_RefusesUnknownAndInactivePlans(t *testing.T) {
	plans := &handlePlanRepo{publicationPlanRepo{plans: map[string]*model.SubscriptionPlan{
		"gold":    {Handle: "gold", Name: "Gold", Status: model.SubscriptionPlanStatusActive},
		"retired": {Handle: "retired", Name: "Retired", Status: model.SubscriptionPlanStatusInactive},
	}}}
	project := &model.Project{ID: "project-uuid", OrganizationID: "org-1"}
	request := func(handles ...string) *api.CreateGraphQLAPIRequest {
		refs := planRefsWithHandles(handles)
		return &api.CreateGraphQLAPIRequest{
			DisplayName:       "Countries GraphQL API",
			Context:           graphQLStrPtr("/countries"),
			Version:           "v1.0",
			ProjectId:         "project-uuid",
			Sdl:               graphQLStrPtr(validCountriesGraphQLSDL),
			Upstream:          api.Upstream{Main: api.UpstreamDefinition{Url: graphQLStrPtr("https://countries.example.com/graphql")}},
			SubscriptionPlans: &refs,
		}
	}
	for _, handle := range []string{"missing", "retired"} {
		repo := &mockGraphQLAPIRepo{}
		svc := newGraphQLTestService(repo, project)
		svc.SetSubscriptionPlanRepo(plans)
		if _, err := svc.Create("org-1", "creator-uuid", request("gold", handle)); err == nil {
			t.Fatalf("attaching %q: expected a validation error", handle)
		} else if code := graphQLCatalogCode(t, err); code != apperror.CodeCommonValidationFailed {
			t.Errorf("attaching %q: code = %s", handle, code)
		}
		if repo.created != nil {
			t.Errorf("attaching %q: the API should not be stored", handle)
		}
	}

	repo := &mockGraphQLAPIRepo{}
	svc := newGraphQLTestService(repo, project)
	svc.SetSubscriptionPlanRepo(plans)
	if _, err := svc.Create("org-1", "creator-uuid", request("gold")); err != nil {
		t.Fatalf("attaching an active plan: %v", err)
	}
	if got := repo.created.Configuration.SubscriptionPlans; len(got) != 1 || got[0].DisplayName != "Gold" {
		t.Errorf("stored plans = %+v", got)
	}
}

func TestLogAttachedPlanChanges_LogsOnlyWhatChanged(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	before := model.AttachedPlansFromHandles([]string{"gold", "silver"})

	logAttachedPlanChanges(logger, "org", "api-1", "rest", "alice", before, model.AttachedPlansFromHandles([]string{"silver", "gold"}))
	if buf.Len() != 0 {
		t.Fatalf("expected no log when the plans are the same, got %q", buf.String())
	}

	logAttachedPlanChanges(logger, "org", "api-1", "rest", "alice", before, model.AttachedPlansFromHandles([]string{"silver", "bronze"}))
	out := buf.String()
	for _, want := range []string{"level=INFO", "Subscription plans attached to the API changed", "apiId=api-1", "attached=[bronze]", "detached=[gold]", "actor=alice"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q is missing %q", out, want)
		}
	}
}

// fakeDraftPlans records the plans it is asked to take out of, or select in, the drafts.
type fakeDraftPlans struct {
	removed, added, kept [][]string
	err                  error
}

func (f *fakeDraftPlans) RemovePlansFromDraftsExcept(_, _ string, keep []string) (int64, error) {
	f.kept = append(f.kept, keep)
	return 1, f.err
}

func (f *fakeDraftPlans) RemovePlansFromDrafts(_, _ string, handles []string) (int64, error) {
	f.removed = append(f.removed, handles)
	return int64(len(handles)), f.err
}

func (f *fakeDraftPlans) AddPlansToDrafts(_, _, _ string, handles []string) (int64, error) {
	f.added = append(f.added, handles)
	return int64(len(handles)), f.err
}

// TestSyncDraftsWithAttachedPlans: a save's detached plans leave the drafts and its newly attached ones are
// selected there; plans kept attached aren't touched, and a failure is logged, not returned.
func TestSyncDraftsWithAttachedPlans(t *testing.T) {
	plans := func(handles ...string) model.AttachedPlans {
		out := model.AttachedPlans{}
		for _, h := range handles {
			out = append(out, model.AttachedPlan{Handle: h})
		}
		return out
	}
	var logs bytes.Buffer
	slogger := slog.New(slog.NewTextHandler(&logs, nil))

	f := &fakeDraftPlans{}
	syncDraftsWithAttachedPlans(f, slogger, "org", "api", "actor", plans("gold", "silver", "bronze"), plans("silver", "platinum"))
	if len(f.removed) != 1 || strings.Join(f.removed[0], ",") != "gold,bronze" {
		t.Fatalf("removed %v, want [gold bronze]", f.removed)
	}
	if len(f.added) != 1 || strings.Join(f.added[0], ",") != "platinum" {
		t.Fatalf("added %v, want [platinum]", f.added)
	}

	// An API with no plan list gets one: its drafts keep only the listed plans.
	f = &fakeDraftPlans{}
	syncDraftsWithAttachedPlans(f, slogger, "org", "api", "actor", nil, plans("gold"))
	if len(f.kept) != 1 || strings.Join(f.kept[0], ",") != "gold" {
		t.Fatalf("kept %v, want [gold]", f.kept)
	}
	// Its drafts keep their selections: a listed plan a draft left unselected stays so.
	if len(f.added) != 0 {
		t.Fatalf("added %v, want nothing", f.added)
	}

	// Nothing attached or detached: the drafts aren't touched.
	f = &fakeDraftPlans{}
	syncDraftsWithAttachedPlans(f, slogger, "org", "api", "actor", plans("gold"), plans("gold"))
	if len(f.removed) != 0 || len(f.added) != 0 || len(f.kept) != 0 {
		t.Fatalf("touched the drafts: removed %v, added %v, kept %v", f.removed, f.added, f.kept)
	}

	// A failure is logged.
	f = &fakeDraftPlans{err: sql.ErrConnDone}
	syncDraftsWithAttachedPlans(f, slogger, "org", "api", "actor", plans("gold"), plans("silver"))
	if !strings.Contains(logs.String(), "could not be removed") || !strings.Contains(logs.String(), "could not be selected") {
		t.Fatalf("no warnings logged: %s", logs.String())
	}

	// No sync: nothing happens.
	syncDraftsWithAttachedPlans(nil, slogger, "org", "api", "actor", plans("gold"), nil)
}
