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
	"encoding/json"
	"testing"

	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// The default plans are the API Portal's request limits, active, and Unlimited has no conditions.
func TestSeedDefaultPlans_CreatesThePortalRequestLimits(t *testing.T) {
	repo := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{}}
	svc := NewSubscriptionPlanService(repo, nil, nil, nil, nil, nil)

	if err := svc.SeedDefaultPlans("org-1", "actor"); err != nil {
		t.Fatalf("SeedDefaultPlans: %v", err)
	}
	want := map[string]struct {
		name  string
		count int
	}{
		"requests-bronze": {"Requests Bronze", 1000},
		"requests-silver": {"Requests Silver", 2000},
		"requests-gold":   {"Requests Gold", 5000},
		"unlimited":       {"Unlimited", 0},
	}
	if len(repo.plans) != len(want) {
		t.Fatalf("plans = %d, want %d", len(repo.plans), len(want))
	}
	for handle, w := range want {
		p := repo.plans[handle]
		if p == nil {
			t.Fatalf("plan %s missing", handle)
		}
		if p.Name != w.name || p.Status != model.SubscriptionPlanStatusActive || p.Description == "" ||
			p.Origin != model.SubscriptionPlanOriginControlPlane {
			t.Fatalf("plan %s = %+v", handle, p)
		}
		if w.count == 0 {
			if len(p.Conditions) != 0 {
				t.Fatalf("plan %s conditions = %+v, want none", handle, p.Conditions)
			}
			continue
		}
		c := model.FindCondition(p.Conditions, model.ConditionTypeRequestCount)
		if len(p.Conditions) != 1 || c == nil {
			t.Fatalf("plan %s conditions = %+v, want one request-count", handle, p.Conditions)
		}
		var params model.ConditionLimits
		if err := json.Unmarshal(c.Params, &params); err != nil {
			t.Fatalf("plan %s params: %v", handle, err)
		}
		wantWindow := model.ConditionWindow{Count: w.count, TimeAmount: 1, TimeUnit: "MINUTE"}
		if len(params.Limits) != 1 || params.Limits[0] != wantWindow || params.OnExceed != model.ConditionOnExceedReject {
			t.Fatalf("plan %s params = %+v", handle, params)
		}
		if p.ThrottleLimitCount == nil || *p.ThrottleLimitCount != w.count || p.ThrottleLimitUnit != "MINUTE" {
			t.Fatalf("plan %s legacy limit = %v %s", handle, p.ThrottleLimitCount, p.ThrottleLimitUnit)
		}
	}
}

// Seeding again, or into an organization that already has a plan of a default plan's name, leaves the
// existing plans as they are.
func TestSeedDefaultPlans_KeepsExistingPlans(t *testing.T) {
	repo := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{
		"gold-tier": {UUID: "u1", Handle: "gold-tier", Name: "Requests Gold", Description: "mine"},
	}}
	svc := NewSubscriptionPlanService(repo, nil, nil, nil, nil, nil)

	if err := svc.SeedDefaultPlans("org-1", "actor"); err != nil {
		t.Fatalf("first seed: %v", err)
	}
	if err := svc.SeedDefaultPlans("org-1", "actor"); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	if repo.creates != 3 || repo.plans["requests-gold"] != nil || repo.plans["gold-tier"].Description != "mine" {
		t.Fatalf("creates = %d, plans = %v; want the three free defaults once and gold-tier untouched", repo.creates, repo.plans)
	}
}

// A new organization gets the default plans, unless the configuration turns them off.
func TestOrganizationService_RegisterOrganization_CreatesTheDefaultPlans(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  *config.Server
		want int
	}{
		{"default configuration", nil, 4},
		{"turned off", &config.Server{Organizations: config.Organizations{CreateDefaultProject: true}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, db, cleanup := setupOrganizationTestEnv(t)
			t.Cleanup(cleanup)
			svc.config = tc.cfg
			planRepo := repository.NewSubscriptionPlanRepo(db)
			svc.SetDefaultPlanSeeder(NewSubscriptionPlanService(planRepo, nil, nil, nil, nil, nil).SeedDefaultPlans)

			if _, err := svc.RegisterOrganization("org-plans-1", "plans-org", "Plans Org", "us", "", ""); err != nil {
				t.Fatalf("RegisterOrganization: %v", err)
			}
			var count int
			if err := db.QueryRow(`SELECT COUNT(*) FROM subscription_plans WHERE organization_uuid = ?`, "org-plans-1").Scan(&count); err != nil {
				t.Fatalf("count plans: %v", err)
			}
			if count != tc.want {
				t.Fatalf("plans = %d, want %d", count, tc.want)
			}
			if tc.want > 0 {
				p, err := planRepo.GetByHandleAndOrg("requests-gold", "org-plans-1")
				if err != nil || p.Name != "Requests Gold" || len(p.Conditions) != 1 {
					t.Fatalf("requests-gold = %+v, %v", p, err)
				}
			}
		})
	}
}
