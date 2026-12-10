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
	"slices"
	"time"

	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// stampAttachedPlans stores each plan with its current name and the time it is attached (now), as a
// publication stores its selected plans, so a later read can tell whether the plan changed since.
// A plan that is not in the catalog keeps only its handle. Saving the API again stamps the plans
// again, which makes an UPDATED plan UNCHANGED.
func stampAttachedPlans(planRepo repository.SubscriptionPlanRepository, plans model.AttachedPlans, orgUUID string, now time.Time) (model.AttachedPlans, error) {
	if len(plans) == 0 || planRepo == nil {
		return plans, nil
	}
	byHandle, err := planRepo.GetByHandles(plans.Handles(), orgUUID)
	if err != nil {
		return nil, err
	}
	at := now.UTC()
	stamped := make(model.AttachedPlans, 0, len(plans))
	for _, p := range plans {
		out := model.AttachedPlan{Handle: p.Handle}
		if plan, ok := byHandle[p.Handle]; ok && plan != nil {
			out.DisplayName = plan.Name
			out.AttachedAt = &at
		}
		stamped = append(stamped, out)
	}
	return stamped, nil
}

// logAttachedPlanChanges records the plans attached to or detached from an API by a save, when any
// were: attaching or detaching a plan changes what developers can subscribe to and are billed on.
func logAttachedPlanChanges(slogger *slog.Logger, orgUUID, apiID, apiKind, actor string, before, after model.AttachedPlans) {
	if slogger == nil {
		return
	}
	was, now := before.Handles(), after.Handles()
	var attached, detached []string
	for _, h := range now {
		if !slices.Contains(was, h) {
			attached = append(attached, h)
		}
	}
	for _, h := range was {
		if !slices.Contains(now, h) {
			detached = append(detached, h)
		}
	}
	if len(attached) == 0 && len(detached) == 0 {
		return
	}
	slogger.Info("Subscription plans attached to the API changed",
		"orgId", orgUUID, "apiId", apiID, "apiKind", apiKind, "attached", attached, "detached", detached, "actor", actor)
}

// draftPlanSync keeps an API's publication drafts in step with the plans attached to it
// (repository.PublicationRepository).
type draftPlanSync interface {
	RemovePlansFromDrafts(artifactUUID, orgUUID string, planHandles []string) (int64, error)
	RemovePlansFromDraftsExcept(artifactUUID, orgUUID string, keepHandles []string) (int64, error)
	AddPlansToDrafts(artifactUUID, orgUUID, actor string, planHandles []string) (int64, error)
}

// syncDraftsWithAttachedPlans keeps an API's publication drafts, on every API Portal, in step with a save
// that attached or detached plans: a detached plan leaves the drafts (a draft offers only the API's plans),
// and a newly attached one starts selected in a first draft (for an API Portal the API isn't published to),
// as the API's plans do. A published listing's draft lists it unselected: that draft starts from what the
// listing offers. A plan unticked in a draft while it stayed attached stays unticked, and nothing else is
// ticked. The live listings are left as they are, until their next publish. A failure is logged rather than
// returned: the API is already saved.
func syncDraftsWithAttachedPlans(sync draftPlanSync, slogger *slog.Logger, orgUUID, apiID, actor string, before, after model.AttachedPlans) {
	if sync == nil {
		return
	}
	was, now := before.Handles(), after.Handles()
	var attached, detached []string
	for _, h := range now {
		if !slices.Contains(was, h) {
			attached = append(attached, h)
		}
	}
	for _, h := range was {
		if !slices.Contains(now, h) {
			detached = append(detached, h)
		}
	}
	// An API with no plan list let its drafts select any plan. Once it lists plans, the drafts keep only
	// those: other selections would make the next publish fail as not attached.
	// The drafts' selections are kept otherwise: a listed plan a draft left unselected stays unselected,
	// since nothing new was attached to it, only the restriction added.
	if len(was) == 0 && len(now) > 0 {
		removed, err := sync.RemovePlansFromDraftsExcept(apiID, orgUUID, now)
		logDraftSync(slogger, "Removed plans the API doesn't list from its publication drafts",
			"Plans the API doesn't list could not be removed from its publication drafts",
			orgUUID, apiID, now, removed, err)
		attached = nil
	}
	if len(detached) > 0 {
		removed, err := sync.RemovePlansFromDrafts(apiID, orgUUID, detached)
		logDraftSync(slogger, "Removed detached subscription plans from the API's publication drafts",
			"Detached subscription plans could not be removed from the API's publication drafts",
			orgUUID, apiID, detached, removed, err)
	}
	if len(attached) > 0 {
		added, err := sync.AddPlansToDrafts(apiID, orgUUID, actor, attached)
		logDraftSync(slogger, "Selected newly attached subscription plans in the API's first publication drafts",
			"Newly attached subscription plans could not be selected in the API's publication drafts",
			orgUUID, apiID, attached, added, err)
	}
}

func logDraftSync(slogger *slog.Logger, done, failed, orgUUID, apiID string, plans []string, count int64, err error) {
	if slogger == nil {
		return
	}
	if err != nil {
		slogger.Warn(failed, "orgId", orgUUID, "apiId", apiID, "plans", plans, "error", err)
		return
	}
	if count > 0 {
		slogger.Info(done, "orgId", orgUUID, "apiId", apiID, "plans", plans, "changed", count)
	}
}

// annotatePlanRefs fills in each reference's displayName and sourceStatus against the catalog, by the
// publication rule (see sourceStatus in the publication handler): DELETED when the plan no longer
// exists (its stored name is kept), DEPRECATED when it was deprecated, UPDATED when it changed after it
// was attached, else UNCHANGED.
// A plan stored before the details were kept (no attach time) reads as UNCHANGED.
func annotatePlanRefs(planRepo repository.SubscriptionPlanRepository, refs *[]api.SubscriptionPlanRef, stored model.AttachedPlans, orgUUID string) error {
	if refs == nil || len(*refs) == 0 || planRepo == nil {
		return nil
	}
	byHandle, err := planRepo.GetByHandles(stored.Handles(), orgUUID)
	if err != nil {
		return err
	}
	attachedAt := make(map[string]*time.Time, len(stored))
	for _, p := range stored {
		attachedAt[p.Handle] = p.AttachedAt
	}
	for i := range *refs {
		ref := &(*refs)[i]
		status := api.SubscriptionPlanRefUnchanged
		plan, ok := byHandle[ref.Id]
		switch {
		case !ok || plan == nil:
			status = api.SubscriptionPlanRefDeleted
		default:
			name := plan.Name
			ref.DisplayName = &name
			switch {
			case plan.Deprecated():
				status = api.SubscriptionPlanRefDeprecated
			case attachedAt[ref.Id] != nil && plan.UpdatedAt.After(*attachedAt[ref.Id]):
				status = api.SubscriptionPlanRefUpdated
			}
		}
		ref.SourceStatus = &status
	}
	return nil
}

// planRefsWithHandles replaces a request's references with their (validated, trimmed) handles only:
// displayName and sourceStatus are read-only and not taken from a request.
func planRefsWithHandles(handles []string) []api.SubscriptionPlanRef {
	refs := make([]api.SubscriptionPlanRef, 0, len(handles))
	for _, h := range handles {
		refs = append(refs, api.SubscriptionPlanRef{Id: h})
	}
	return refs
}
