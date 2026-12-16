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

package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"

	apiv1 "github.com/wso2/api-platform/kubernetes/gateway-operator/api/v1"
	"github.com/wso2/api-platform/kubernetes/gateway-operator/internal/gatewayclient"
)

// subscriptionPlanServer records the body of each POST/PUT to /subscription-plans
// and answers GET with an empty plan list. It answers with the conditions it was
// sent, as a gateway that supports them does.
func subscriptionPlanServer(t *testing.T, bodies *[]map[string]any) *httptest.Server {
	return gatewayServer(t, bodies, nil, true)
}

// gatewayServer is subscriptionPlanServer for a gateway that does (keepsConditions)
// or does not support plan conditions; it records DELETE paths in deletes.
func gatewayServer(t *testing.T, bodies *[]map[string]any, deletes *[]string, keepsConditions bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			if deletes != nil {
				*deletes = append(*deletes, r.URL.Path)
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"subscriptionPlans": []any{}})
			return
		}
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		body := map[string]any{}
		require.NoError(t, json.Unmarshal(raw, &body))
		*bodies = append(*bodies, body)
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		resp := map[string]any{"id": "plan-1", "planName": body["planName"]}
		if keepsConditions && body["conditions"] != nil {
			resp["conditions"] = body["conditions"]
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func planWithConditions() *apiv1.SubscriptionPlan {
	cr := &apiv1.SubscriptionPlan{}
	cr.Spec.PlanName = "Gold"
	cr.Spec.Conditions = []apiv1.SubscriptionPlanCondition{
		{Id: "requests", Type: "request-count", Params: &runtime.RawExtension{Raw: []byte(`{"limits":[{"count":100,"timeUnit":"MINUTE"}]}`)}},
		{Id: "region", Type: "custom", Params: &runtime.RawExtension{Raw: []byte(`{"zone":"eu"}`)}},
	}
	return cr
}

func legacyPlan() *apiv1.SubscriptionPlan {
	count := int64(10)
	unit := "Min"
	cr := &apiv1.SubscriptionPlan{}
	cr.Spec.PlanName = "Bronze"
	cr.Spec.ThrottleLimitCount = &count
	cr.Spec.ThrottleLimitUnit = &unit
	return cr
}

func deployPlan(t *testing.T, cr *apiv1.SubscriptionPlan) map[string]any {
	t.Helper()
	var bodies []map[string]any
	srv := subscriptionPlanServer(t, &bodies)
	res, err := (&subscriptionPlanAdapter{}).Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "plan-1", res.Id)
	require.Len(t, bodies, 1)
	return bodies[0]
}

var wantConditions = []any{
	map[string]any{"id": "requests", "type": "request-count", "params": map[string]any{
		"limits": []any{map[string]any{"count": float64(100), "timeUnit": "MINUTE"}},
	}},
	map[string]any{"id": "region", "type": "custom", "params": map[string]any{"zone": "eu"}},
}

func TestSubscriptionPlanDeploy_CreateSendsConditions(t *testing.T) {
	body := deployPlan(t, planWithConditions())
	require.Equal(t, wantConditions, body["conditions"])
	require.NotContains(t, body, "throttleLimitCount")
	require.NotContains(t, body, "throttleLimitUnit")
}

func TestSubscriptionPlanDeploy_CreateLegacyOnly(t *testing.T) {
	body := deployPlan(t, legacyPlan())
	require.NotContains(t, body, "conditions")
	require.Equal(t, float64(10), body["throttleLimitCount"])
	require.Equal(t, "Min", body["throttleLimitUnit"])
}

func TestSubscriptionPlanDeploy_UpdateSendsConditions(t *testing.T) {
	cr := planWithConditions()
	cr.Status.Id = "plan-1"
	body := deployPlan(t, cr)
	require.Equal(t, wantConditions, body["conditions"])
	require.NotContains(t, body, "throttleLimitCount")
}

// Removing every condition from the CR must clear them on the gateway, which
// keeps conditions a PUT leaves out.
func TestSubscriptionPlanDeploy_UpdateWithoutLimitsClearsConditions(t *testing.T) {
	cr := &apiv1.SubscriptionPlan{}
	cr.Spec.PlanName = "Free"
	cr.Status.Id = "plan-1"
	body := deployPlan(t, cr)
	require.Equal(t, []any{}, body["conditions"])
}

// The gateway refuses conditions together with the legacy throttle fields.
func TestSubscriptionPlanDeploy_UpdateLegacyOnly(t *testing.T) {
	cr := legacyPlan()
	cr.Status.Id = "plan-1"
	body := deployPlan(t, cr)
	require.NotContains(t, body, "conditions")
	require.Equal(t, float64(10), body["throttleLimitCount"])
}

// The gateway refuses stopOnQuotaReach next to conditions, so a resource that still sets it (one
// stored before the CRD refused that) is sent without it: onExceed decides what happens at the limit.
func TestSubscriptionPlanDeploy_ConditionsAreSentWithoutStopOnQuotaReach(t *testing.T) {
	stop := true
	cr := planWithConditions()
	cr.Spec.StopOnQuotaReach = &stop
	require.NotContains(t, deployPlan(t, cr), "stopOnQuotaReach")
	cr.Status.Id = "plan-1"
	require.NotContains(t, deployPlan(t, cr), "stopOnQuotaReach")
}

// An unlimited plan's update sends conditions: [] to clear removed conditions; the gateway refuses
// that next to stopOnQuotaReach, which does nothing without a limit, so it is left out.
func TestSubscriptionPlanDeploy_UnlimitedUpdateLeavesOutStopOnQuotaReach(t *testing.T) {
	stop := true
	cr := &apiv1.SubscriptionPlan{}
	cr.Spec.PlanName = "Free"
	cr.Spec.StopOnQuotaReach = &stop
	cr.Status.Id = "plan-1"
	body := deployPlan(t, cr)
	require.Equal(t, []any{}, body["conditions"])
	require.NotContains(t, body, "stopOnQuotaReach")
}

// With the legacy throttle fields, stopOnQuotaReach is still sent.
func TestSubscriptionPlanDeploy_LegacyKeepsStopOnQuotaReach(t *testing.T) {
	stop := false
	cr := legacyPlan()
	cr.Spec.StopOnQuotaReach = &stop
	require.Equal(t, false, deployPlan(t, cr)["stopOnQuotaReach"])
	cr.Status.Id = "plan-1"
	require.Equal(t, false, deployPlan(t, cr)["stopOnQuotaReach"])
}

func TestPlanConditions_EmptyParamsSentAsObject(t *testing.T) {
	out := planConditions([]apiv1.SubscriptionPlanCondition{{Id: "flag", Type: "custom"}})
	require.Equal(t, []gatewayclient.SubscriptionPlanCondition{{Id: "flag", Type: "custom", Params: json.RawMessage("{}")}}, out)
	require.Nil(t, planConditions(nil))
}

// A gateway that predates plan conditions ignores them. The plan must not be
// reported as deployed, and a plan it created without them is removed again.
func TestSubscriptionPlanDeploy_GatewayWithoutConditionsSupport(t *testing.T) {
	var bodies []map[string]any
	var deletes []string
	srv := gatewayServer(t, &bodies, &deletes, false)
	adapter := &subscriptionPlanAdapter{}

	_, err := adapter.Deploy(context.Background(), nil, srv.URL, planWithConditions(), nil)
	require.ErrorContains(t, err, "did not store the plan's conditions")
	require.Len(t, deletes, 1)
	require.Contains(t, deletes[0], "plan-1")

	cr := planWithConditions()
	cr.Status.Id = "plan-1"
	_, err = adapter.Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.ErrorContains(t, err, "did not store the plan's conditions")

	// Plans without conditions keep working on such a gateway.
	_, err = adapter.Deploy(context.Background(), nil, srv.URL, legacyPlan(), nil)
	require.NoError(t, err)
}

// fakePlanGateway keeps the plans it was sent, lists them on GET, and can refuse
// deletes; keepsConditions says whether it supports plan conditions.
type fakePlanGateway struct {
	keepsConditions bool
	deleteStatus    int
	plans           map[string]map[string]any // id -> stored plan
	posts, puts     int
}

func (g *fakePlanGateway) serve(t *testing.T) *httptest.Server {
	t.Helper()
	if g.plans == nil {
		g.plans = map[string]map[string]any{}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := ""
		if !strings.HasSuffix(r.URL.Path, "/subscription-plans") {
			id = path.Base(r.URL.Path)
		}
		switch r.Method {
		case http.MethodGet:
			list := []any{}
			for _, p := range g.plans {
				list = append(list, p)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"subscriptionPlans": list})
			return
		case http.MethodDelete:
			if g.deleteStatus != 0 {
				w.WriteHeader(g.deleteStatus)
				return
			}
			delete(g.plans, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body := map[string]any{}
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &body))
		if r.Method == http.MethodPost {
			g.posts++
			id = fmt.Sprintf("plan-%d", len(g.plans)+1)
			w.WriteHeader(http.StatusCreated)
		} else {
			g.puts++
		}
		stored := map[string]any{"id": id, "planName": body["planName"]}
		if g.keepsConditions && body["conditions"] != nil {
			stored["conditions"] = body["conditions"]
		}
		g.plans[id] = stored
		_ = json.NewEncoder(w).Encode(stored)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// When the plan made without its conditions can't be removed, the next reconcile
// finds it by name; it must update and check it, not report it as deployed.
func TestSubscriptionPlanDeploy_FailedCleanupThenRetryIsNotProgrammed(t *testing.T) {
	g := &fakePlanGateway{deleteStatus: http.StatusInternalServerError}
	srv := g.serve(t)
	adapter := &subscriptionPlanAdapter{}

	_, err := adapter.Deploy(context.Background(), nil, srv.URL, planWithConditions(), nil)
	require.ErrorContains(t, err, "did not store the plan's conditions")
	require.ErrorContains(t, err, "removing the plan it created also failed")
	require.Len(t, g.plans, 1)

	_, err = adapter.Deploy(context.Background(), nil, srv.URL, planWithConditions(), nil)
	require.ErrorContains(t, err, "did not store the plan's conditions")
	require.Equal(t, 1, g.posts, "the retry must not create a second plan")
	require.Equal(t, 1, g.puts, "the retry must update the plan it found")
}

// A plan found by name gets the CR's spec, on a gateway that supports conditions.
func TestSubscriptionPlanDeploy_RecoveredPlanIsUpdated(t *testing.T) {
	g := &fakePlanGateway{keepsConditions: true, plans: map[string]map[string]any{
		"plan-7": {"id": "plan-7", "planName": "Gold"},
	}}
	srv := g.serve(t)

	res, err := (&subscriptionPlanAdapter{}).Deploy(context.Background(), nil, srv.URL, planWithConditions(), nil)
	require.NoError(t, err)
	require.Equal(t, "plan-7", res.Id)
	require.Equal(t, 0, g.posts)
	require.Equal(t, 1, g.puts)
	require.Equal(t, wantConditions, g.plans["plan-7"]["conditions"])
}

// legacyKeepingGateway answers PUTs as a gateway with plan conditions does: a list of conditions
// replaces the stored ones, and the legacy throttle fields replace only the request-count
// condition, keeping the others.
func legacyKeepingGateway(t *testing.T, stored *[]any, puts *[]map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPut, r.Method)
		body := map[string]any{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		*puts = append(*puts, body)
		if conditions, ok := body["conditions"].([]any); ok {
			*stored = conditions
		} else {
			kept := []any{map[string]any{"id": "requests", "type": "request-count", "params": map[string]any{
				"limits": []any{map[string]any{"count": body["throttleLimitCount"], "timeUnit": "MINUTE"}}}}}
			for _, c := range *stored {
				if c.(map[string]any)["type"] != "request-count" {
					kept = append(kept, c)
				}
			}
			*stored = kept
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "plan-1", "planName": body["planName"], "conditions": *stored})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// A resource whose conditions were removed and whose throttle fields were set before the operator
// reconciled the removal must not leave the removed conditions on the gateway.
func TestSubscriptionPlanDeploy_LegacyUpdateClearsConditionsTheResourceNoLongerDefines(t *testing.T) {
	stored := wantConditions
	var puts []map[string]any
	srv := legacyKeepingGateway(t, &stored, &puts)
	cr := legacyPlan()
	cr.Status.Id = "plan-1"

	res, err := (&subscriptionPlanAdapter{}).Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "plan-1", res.Id)
	require.Len(t, puts, 2)
	require.NotContains(t, puts[0], "conditions")
	require.Equal(t, float64(10), puts[0]["throttleLimitCount"])
	require.NotContains(t, puts[1], "throttleLimitCount")
	require.Len(t, stored, 1)
	require.Equal(t, "request-count", stored[0].(map[string]any)["type"])

	// The next reconcile finds nothing to remove.
	puts = nil
	_, err = (&subscriptionPlanAdapter{}).Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Len(t, puts, 1)
}

// A gateway holding the most conditions it allows refuses a legacy update, which would add the
// request-count condition before the others are cleared. The operator clears them and sends the
// legacy update again.
func TestSubscriptionPlanDeploy_LegacyUpdateOnAFullConditionList(t *testing.T) {
	const maxConditions = 20
	full := make([]any, 0, maxConditions)
	for i := range maxConditions {
		full = append(full, map[string]any{"id": fmt.Sprintf("c%d", i), "type": "custom", "params": map[string]any{}})
	}
	stored := full
	var puts []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		puts = append(puts, body)
		if conditions, ok := body["conditions"].([]any); ok {
			stored = conditions
		} else {
			kept := []any{map[string]any{"id": "requests", "type": "request-count"}}
			for _, c := range stored {
				if c.(map[string]any)["type"] != "request-count" {
					kept = append(kept, c)
				}
			}
			if len(kept) > maxConditions {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"status":"error","message":"a plan can have at most 20 conditions"}`))
				return
			}
			stored = kept
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "plan-1", "conditions": stored})
	}))
	t.Cleanup(srv.Close)
	cr := legacyPlan()
	cr.Status.Id = "plan-1"

	res, err := (&subscriptionPlanAdapter{}).Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.NoError(t, err)
	require.Equal(t, "plan-1", res.Id)
	require.Len(t, puts, 3, "the refused legacy update, the clear, and the legacy update again")
	require.Equal(t, []any{}, puts[1]["conditions"])
	require.NotContains(t, puts[1], "throttleLimitCount")
	require.Equal(t, float64(10), puts[2]["throttleLimitCount"])
	require.Len(t, stored, 1)
	require.Equal(t, "request-count", stored[0].(map[string]any)["type"])
}

// A legacy update refused for any reason but a bad request is not retried, and nothing is cleared.
func TestSubscriptionPlanDeploy_LegacyUpdateServerErrorClearsNothing(t *testing.T) {
	var puts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		puts++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	cr := legacyPlan()
	cr.Status.Id = "plan-1"

	_, err := (&subscriptionPlanAdapter{}).Deploy(context.Background(), nil, srv.URL, cr, nil)
	require.Error(t, err)
	require.Equal(t, 1, puts)
}

// A plan the gateway holds without status.id ever being saved, such as after a create whose
// rollback failed, is found by name and deleted, not left behind.
func TestSubscriptionPlanDelete_WithoutStatusIDDeletesByName(t *testing.T) {
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"count": 2, "subscriptionPlans": []any{
				map[string]any{"id": "plan-other", "planName": "Gold"},
				map[string]any{"id": "plan-9", "planName": "Bronze"},
			}})
		case http.MethodDelete:
			deleted = append(deleted, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)

	require.NoError(t, (&subscriptionPlanAdapter{}).Delete(context.Background(), srv.URL, legacyPlan(), nil))
	require.Len(t, deleted, 1)
	require.True(t, strings.HasSuffix(deleted[0], "/plan-9"), "deleted %v", deleted)
}

// With no status.id and no plan of that name on the gateway, there is nothing to delete.
func TestSubscriptionPlanDelete_WithoutStatusIDOrPlanDeletesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		_ = json.NewEncoder(w).Encode(map[string]any{"count": 0, "subscriptionPlans": []any{}})
	}))
	t.Cleanup(srv.Close)

	require.NoError(t, (&subscriptionPlanAdapter{}).Delete(context.Background(), srv.URL, legacyPlan(), nil))
}
