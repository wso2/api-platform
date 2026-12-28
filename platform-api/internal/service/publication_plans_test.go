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
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

type publicationPlanRepo struct {
	repository.SubscriptionPlanRepository
	plans map[string]*model.SubscriptionPlan
	err   error
}

func (f *publicationPlanRepo) GetByHandles(handles []string, _ string) (map[string]*model.SubscriptionPlan, error) {
	if f.err != nil {
		return nil, f.err
	}
	found := map[string]*model.SubscriptionPlan{}
	for _, h := range handles {
		if p, ok := f.plans[h]; ok {
			found[h] = p
		}
	}
	return found, nil
}

type planSyncPublisher struct {
	PortalPublisher
	err   error
	calls int
	got   []*model.SubscriptionPlan
}

func (f *planSyncPublisher) SyncPlans(_ context.Context, _ *model.APIPortal, sync PlanSync) (PlanSyncResult, error) {
	f.calls++
	f.got = sync.Plans
	return PlanSyncResult{}, f.err
}

func (f *planSyncPublisher) UndoPlanSync(_ context.Context, _ *model.APIPortal, _ PlanSyncResult) error {
	return nil
}

func newPublicationPlanService(repo *publicationPlanRepo, pub *planSyncPublisher) *PublicationService {
	return NewPublicationService(nil, nil, nil, repo, nil, pub, time.Minute, 0, nil)
}

func publicationTestPlans() *publicationPlanRepo {
	return &publicationPlanRepo{plans: map[string]*model.SubscriptionPlan{
		"gold":   {UUID: "uuid-gold", Handle: "gold", Name: "Gold", Status: model.SubscriptionPlanStatusActive},
		"silver": {UUID: "uuid-silver", Handle: "silver", Name: "Silver", Status: model.SubscriptionPlanStatusActive},
		"bronze": {UUID: "uuid-bronze", Handle: "bronze", Status: model.SubscriptionPlanStatusInactive},
	}}
}

func TestLoadActivePlans(t *testing.T) {
	svc := newPublicationPlanService(publicationTestPlans(), nil)

	t.Run("returns active plans keyed by handle", func(t *testing.T) {
		plans, err := svc.loadActivePlans([]string{"gold", "silver"}, "org", nil)
		if err != nil || len(plans) != 2 || plans["gold"].UUID != "uuid-gold" {
			t.Fatalf("got %v, %v", plans, err)
		}
	})

	t.Run("rejects an unknown handle", func(t *testing.T) {
		_, err := svc.loadActivePlans([]string{"gold", "missing"}, "org", nil)
		if !apperror.APIPublicationValidationFailed.Is(err) || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("want a validation error naming the handle, got %v", err)
		}
	})

	t.Run("rejects an inactive plan", func(t *testing.T) {
		_, err := svc.loadActivePlans([]string{"gold", "bronze"}, "org", nil)
		if !apperror.APIPublicationValidationFailed.Is(err) || !strings.Contains(err.Error(), "bronze") || !strings.Contains(err.Error(), "not active") {
			t.Fatalf("want a validation error naming the inactive plan, got %v", err)
		}
	})

	t.Run("unknown handle is reported before an inactive one", func(t *testing.T) {
		_, err := svc.loadActivePlans([]string{"bronze", "missing"}, "org", nil)
		if !apperror.APIPublicationValidationFailed.Is(err) || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("want the not found error, got %v", err)
		}
	})

	t.Run("repository failure is not a validation error", func(t *testing.T) {
		repo := publicationTestPlans()
		repo.err = errors.New("db down")
		_, err := newPublicationPlanService(repo, nil).loadActivePlans([]string{"gold"}, "org", nil)
		if err == nil || apperror.APIPublicationValidationFailed.Is(err) || !errors.Is(err, repo.err) {
			t.Fatalf("want the wrapped repository error, got %v", err)
		}
	})
}

func TestResolvePlanSelections(t *testing.T) {
	svc := newPublicationPlanService(publicationTestPlans(), nil)

	if got, err := svc.resolvePlanSelections(nil, "org", nil); err != nil || got != nil {
		t.Fatalf("no handles: got %v, %v", got, err)
	}
	got, err := svc.resolvePlanSelections([]string{"silver", "gold"}, "org", nil)
	if err != nil || len(got) != 2 || got[0].UUID != "uuid-silver" || got[0].Handle != "silver" || got[1].UUID != "uuid-gold" || got[1].Handle != "gold" {
		t.Fatalf("want selections in handle order, got %v, %v", got, err)
	}
	if got[0].DisplayName != "Silver" || got[1].DisplayName != "Gold" {
		t.Fatalf("want each selection to carry the plan's name, got %v", got)
	}
	if _, err := svc.resolvePlanSelections([]string{"bronze"}, "org", nil); !apperror.APIPublicationValidationFailed.Is(err) {
		t.Fatalf("want a validation error for an inactive plan, got %v", err)
	}
}

func TestActivePlansInOrder(t *testing.T) {
	svc := newPublicationPlanService(publicationTestPlans(), nil)

	t.Run("no handles loads nothing", func(t *testing.T) {
		plans, err := svc.activePlansInOrder(nil, "org", nil)
		if err != nil || plans != nil {
			t.Fatalf("got %v, %v", plans, err)
		}
	})

	t.Run("returns the selected plans in order", func(t *testing.T) {
		plans, err := svc.activePlansInOrder([]string{"silver", "gold"}, "org", nil)
		if err != nil || len(plans) != 2 || plans[0].Handle != "silver" || plans[1].Handle != "gold" {
			t.Fatalf("got %v, %v", plans, err)
		}
	})

	t.Run("rejects an inactive plan", func(t *testing.T) {
		if _, err := svc.activePlansInOrder([]string{"bronze"}, "org", nil); !apperror.APIPublicationValidationFailed.Is(err) {
			t.Fatalf("want a validation error, got %v", err)
		}
	})
}

func TestSyncPortalPlans(t *testing.T) {
	portal := &model.APIPortal{}
	plans := []*model.SubscriptionPlan{{Handle: "silver"}, {Handle: "gold"}}

	t.Run("no plans skips the portal", func(t *testing.T) {
		pub := &planSyncPublisher{}
		if _, err := newPublicationPlanService(publicationTestPlans(), pub).syncPortalPlans(context.Background(), portal, "org", nil); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pub.calls != 0 {
			t.Fatalf("want no portal call, got %d", pub.calls)
		}
	})

	t.Run("sends the selected plans in order", func(t *testing.T) {
		pub := &planSyncPublisher{}
		if _, err := newPublicationPlanService(publicationTestPlans(), pub).syncPortalPlans(context.Background(), portal, "org", plans); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if pub.calls != 1 || len(pub.got) != 2 || pub.got[0].Handle != "silver" || pub.got[1].Handle != "gold" {
			t.Fatalf("got %d calls, plans %v", pub.calls, pub.got)
		}
	})

	t.Run("portal failures map to conflict or unavailable", func(t *testing.T) {
		tests := []struct {
			name string
			err  error
			is   func(error) bool
		}{
			{"rejection", &PortalConflictError{Message: "rejected"}, apperror.APIPublicationPortalConflict.Is},
			{"copy priced differently", &PortalPlanPricingConflictError{Handle: "gold"}, apperror.APIPublicationPlanPricingConflict.Is},
			{"unreachable", errors.New("connection refused"), apperror.APIPublicationPortalUnavailable.Is},
			{"deadline", context.DeadlineExceeded, apperror.APIPublicationPortalUnavailable.Is},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				pub := &planSyncPublisher{err: tc.err}
				_, err := newPublicationPlanService(publicationTestPlans(), pub).syncPortalPlans(context.Background(), portal, "org", plans)
				if !tc.is(err) {
					t.Fatalf("got %v", err)
				}
			})
		}
	})
}

type publishFlowArtifactRepo struct{ repository.ArtifactRepository }

func (publishFlowArtifactRepo) GetAPIMetadataByHandleAndKind(_, _, _ string) (*model.APIMetadata, error) {
	return &model.APIMetadata{ID: "artifact-uuid"}, nil
}

type publishFlowPortalRepo struct{ repository.APIPortalRepository }

func (publishFlowPortalRepo) GetByHandleAndOrgID(handle, _ string) (*model.APIPortal, error) {
	return &model.APIPortal{ID: "portal-uuid", Handle: handle}, nil
}

type publishFlowPublicationRepo struct {
	repository.PublicationRepository
}

func (publishFlowPublicationRepo) GetDraft(_, _, _ string) (*model.Publication, []model.PublicationSelection, []model.PublicationSelection, error) {
	return &model.Publication{UUID: "draft-uuid"}, []model.PublicationSelection{{UUID: "uuid-gold", Handle: "gold", DisplayName: "Gold"}}, nil, nil
}

func (publishFlowPublicationRepo) GetContent(_ string, contentType model.PublicationContentType, _ string) (*model.PublicationContent, error) {
	if contentType != model.PublicationContentTypeDefinition {
		return nil, nil
	}
	return &model.PublicationContent{ContentType: "application/json", Content: []byte(validRESTDefinitionSpec)}, nil
}

// A failed plan step ends Publish before the listing is pushed or the draft promoted: the
// publisher's Publish and the repository's promote are left unimplemented, so reaching
// either panics.
func TestPublish_StopsWhenThePlanStepFails(t *testing.T) {
	tests := []struct {
		name string
		err  error
		is   func(error) bool
	}{
		{"portal unavailable", errors.New("connection refused"), apperror.APIPublicationPortalUnavailable.Is},
		{"portal rejection", &PortalConflictError{Message: "rejected"}, apperror.APIPublicationPortalConflict.Is},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pub := &planSyncPublisher{err: tc.err}
			svc := NewPublicationService(
				publishFlowArtifactRepo{}, publishFlowPortalRepo{}, nil,
				publicationTestPlans(), publishFlowPublicationRepo{}, pub, time.Minute, 0, nil)

			published, _, err := svc.Publish(context.Background(), restAPITypeValue, "my-api", "my-portal", "org", "actor")
			if !tc.is(err) || published != nil {
				t.Fatalf("want the mapped plan error and no publication, got %v, %v", published, err)
			}
			if pub.calls != 1 || len(pub.got) != 1 || pub.got[0].Handle != "gold" {
				t.Fatalf("want one plan call carrying the draft's plan, got %d calls with %v", pub.calls, pub.got)
			}
		})
	}
}

// attachedPlansArtifacts is an artifact repository that reports the plans attached to the API.
type attachedPlansArtifacts struct {
	repository.ArtifactRepository
	attached []string
	err      error
}

func (a attachedPlansArtifacts) AttachedPlanHandles(_, _, _ string) ([]string, bool, error) {
	return a.attached, len(a.attached) > 0, a.err
}

// TestCheckPlansAttached: a publication offers only the plans attached to the API; an API that lists none
// offers every active plan.
func TestCheckPlansAttached(t *testing.T) {
	check := func(attached, handles []string) error {
		s := &PublicationService{artifactRepo: attachedPlansArtifacts{attached: attached}}
		return s.checkPlansAttached("rest-api", "api-uuid", "org", handles)
	}
	if err := check([]string{"gold", "silver"}, []string{"gold"}); err != nil {
		t.Fatalf("an attached plan was refused: %v", err)
	}
	err := check([]string{"gold"}, []string{"gold", "bronze", "tin"})
	if err == nil || !strings.Contains(err.Error(), "not attached to the API: bronze, tin") {
		t.Fatalf("unattached plans: got %v", err)
	}
	if err := check(nil, []string{"bronze"}); err != nil {
		t.Fatalf("an API that lists no plans refused one: %v", err)
	}
	if err := check([]string{"gold"}, nil); err != nil {
		t.Fatalf("no plans: %v", err)
	}
	failing := &PublicationService{artifactRepo: attachedPlansArtifacts{err: errors.New("db down")}}
	if err := failing.checkPlansAttached("rest-api", "api-uuid", "org", []string{"gold"}); err == nil {
		t.Fatal("a read failure was ignored")
	}
}

// keptPlansPublicationRepo is a publication repository whose draft and live listing select the given plans.
type keptPlansPublicationRepo struct {
	publishFlowPublicationRepo
	draft, live []string
}

func selectionsOf(handles []string) []model.PublicationSelection {
	sels := make([]model.PublicationSelection, 0, len(handles))
	for _, h := range handles {
		sels = append(sels, model.PublicationSelection{UUID: "uuid-" + h, Handle: h})
	}
	return sels
}

func (r keptPlansPublicationRepo) GetDraft(_, _, _ string) (*model.Publication, []model.PublicationSelection, []model.PublicationSelection, error) {
	if r.draft == nil {
		return nil, nil, nil, nil
	}
	return &model.Publication{UUID: "draft-uuid"}, selectionsOf(r.draft), nil, nil
}

func (r keptPlansPublicationRepo) GetPublication(_, _, _ string) (*model.Publication, []model.PublicationSelection, []model.PublicationSelection, error) {
	if r.live == nil {
		return nil, nil, nil, nil
	}
	return &model.Publication{UUID: "live-uuid"}, selectionsOf(r.live), nil, nil
}

// TestKeptPlanHandles: a draft save of a published listing keeps the plans the live listing offers and the
// ones the draft selects; a first draft keeps none.
func TestKeptPlanHandles(t *testing.T) {
	for _, c := range []struct {
		name        string
		draft, live []string
		want        string
	}{
		{"nothing saved", nil, nil, ""},
		{"a first draft keeps none", []string{"gold"}, nil, ""},
		{"published with no plans, a draft", []string{"gold"}, []string{}, "gold"},
		{"published, no draft", nil, []string{"silver"}, "silver"},
		{"both, once each", []string{"gold", "silver"}, []string{"silver"}, "silver,gold"},
	} {
		svc := NewPublicationService(nil, nil, nil, publicationTestPlans(),
			keptPlansPublicationRepo{draft: c.draft, live: c.live}, nil, time.Minute, 0, nil)
		got, err := svc.keptPlanHandles("artifact", "portal", "org")
		if err != nil || strings.Join(got, ",") != c.want {
			t.Errorf("%s: got %v, %v; want %s", c.name, got, err, c.want)
		}
	}
}

// TestPublish_RefusesADeprecatedPlan: a draft may keep a deprecated plan selected, the live listing's too,
// but publishing it is refused before anything reaches the API Portal.
func TestPublish_RefusesADeprecatedPlan(t *testing.T) {
	plans := publicationTestPlans()
	deprecatedAt := time.Now()
	plans.plans["gold"].DeprecatedAt = &deprecatedAt
	pub := &planSyncPublisher{}
	svc := NewPublicationService(
		publishFlowArtifactRepo{}, publishFlowPortalRepo{}, nil,
		plans, keptPlansPublicationRepo{draft: []string{"gold", "silver"}, live: []string{"gold"}}, pub, time.Minute, 0, nil)

	published, _, err := svc.Publish(context.Background(), restAPITypeValue, "my-api", "my-portal", "org", "actor")
	if !apperror.SubscriptionPlanDeprecated.Is(err) || !strings.Contains(err.Error(), "gold") || published != nil {
		t.Fatalf("want the deprecated plan refused, got %v, %v", published, err)
	}
	if pub.calls != 0 {
		t.Fatalf("want nothing sent to the API Portal, got %d plan calls", pub.calls)
	}
}

// TestLoadActivePlans_Expired: an expired plan can't be selected anew; the live listing's or the draft's
// may stay, as an inactive one may.
func TestLoadActivePlans_Expired(t *testing.T) {
	repo := publicationTestPlans()
	past := time.Now().Add(-time.Minute)
	repo.plans["old"] = &model.SubscriptionPlan{UUID: "uuid-old", Handle: "old", Name: "Old",
		Status: model.SubscriptionPlanStatusActive, ExpiryTime: &past}
	svc := newPublicationPlanService(repo, nil)

	_, err := svc.loadActivePlans([]string{"gold", "old"}, "org", nil)
	if !apperror.APIPublicationValidationFailed.Is(err) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("want a validation error naming the expired plan, got %v", err)
	}
	kept := func() ([]string, error) { return []string{"old"}, nil }
	if _, err := svc.loadActivePlans([]string{"gold", "old"}, "org", kept); err != nil {
		t.Fatalf("an expired plan the listing keeps: %v", err)
	}
}
