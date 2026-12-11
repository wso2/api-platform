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

package cloudconsole

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"

	corecatalog "github.com/wso2/api-platform/tests/framework/core/catalog/cloudconsole"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

// planFields are the plan fields a values table may set; each cell is JSON (conditions, limits)
// or text (description, displayName).
var planFields = map[string]bool{"conditions": true, "limits": true, "description": true, "displayName": true}

func (s *Steps) planStepDefinitions() []stepDefinition {
	return []stepDefinition{
		{`^I create a synthetic subscription plan with:$`, s.createPlanWith},
		{`^I try to create a synthetic subscription plan with:$`, s.tryCreatePlanWith},
		{`^I update the synthetic subscription plan with:$`, s.updatePlanWith},
		{`^I read the synthetic subscription plan$`, s.readConditionsPlan},
		{`^I remember the cloud API response field "([^"]*)" as "([^"]*)"$`, s.rememberResponseField},
		{`^every subscription plan of the organisation should list its request limits as the windows of its request-count condition$`,
			s.assertPlansLimitsMatchConditions},
	}
}

// planBodyWith is the body that creates a synthetic plan: an active plan named after its id, with
// the fields a values table sets. A table that sets neither conditions nor limits leaves the plan
// unlimited.
func planBodyWith(ctx context.Context, id string, table *godog.Table) (map[string]any, error) {
	return planFieldsInto(ctx, map[string]any{"id": id, "displayName": publicationTitle + id, "status": "ACTIVE"}, table)
}

// planFieldsInto sets the fields a values table names on body. An update starts from an empty body,
// so a field the table leaves out is left out of the request and keeps its stored value; the one
// exception is displayName, which the PUT requires (updatePlanWith sends the stored one).
func planFieldsInto(ctx context.Context, body map[string]any, table *godog.Table) (map[string]any, error) {
	values, err := tableValues(table)
	if err != nil {
		return nil, err
	}
	for field, raw := range values {
		if !planFields[field] {
			return nil, fmt.Errorf("a subscription plan table cannot set %q", field)
		}
		value, err := expandCloudValue(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("expanding %q: %w", field, err)
		}
		if field == "description" || field == "displayName" {
			body[field] = value
			continue
		}
		parsed := parseConfigCell(value)
		if _, ok := parsed.([]any); !ok {
			return nil, fmt.Errorf("%s must be a JSON array, got %q", field, value)
		}
		body[field] = parsed
	}
	return body, nil
}

// createPlanWith creates the synthetic plan and requires the platform to accept it.
func (s *Steps) createPlanWith(ctx context.Context, table *godog.Table) error {
	resp, err := s.postPlan(ctx, table)
	if err != nil {
		return err
	}
	if !resp.Succeeded() {
		return responseError(resp)
	}
	return nil
}

// tryCreatePlanWith creates the synthetic plan and leaves the answer to be asserted.
func (s *Steps) tryCreatePlanWith(ctx context.Context, table *godog.Table) error {
	_, err := s.postPlan(ctx, table)
	return err
}

func (s *Steps) postPlan(ctx context.Context, table *godog.Table) (*httpx.Response, error) {
	if err := generateResourceAndStore(ctx, "syn-plan", keyPlanID); err != nil {
		return nil, err
	}
	id, err := requiredValue(ctx, keyPlanID)
	if err != nil {
		return nil, err
	}
	body, err := planBodyWith(ctx, id, table)
	if err != nil {
		return nil, err
	}
	// Registered before the request: a server error can follow a write the platform committed.
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: cleanup.KindSubscriptionPlan, ID: id, Actor: resourceActor, Description: "subscription plan " + id,
	}); err != nil {
		return nil, fmt.Errorf("registering subscription plan %q for cleanup: %w", id, err)
	}
	resp, err := s.doAuthenticated(ctx, http.MethodPost, "/subscription-plans", body)
	if err != nil {
		return nil, err
	}
	if refusedCreate(resp) {
		deregister(ctx, cleanup.KindSubscriptionPlan, id)
	}
	return resp, nil
}

// updatePlanWith replaces the synthetic plan's fields with the table's; a field the table leaves
// out is left out of the request.
func (s *Steps) updatePlanWith(ctx context.Context, table *godog.Table) error {
	id, err := requiredValue(ctx, keyPlanID)
	if err != nil {
		return err
	}
	body, err := planFieldsInto(ctx, map[string]any{}, table)
	if err != nil {
		return err
	}
	if _, set := body["displayName"]; !set {
		// The PUT requires displayName: keep the plan's current one.
		name, err := s.currentPlanName(ctx, id)
		if err != nil {
			return err
		}
		body["displayName"] = name
	}
	_, err = s.doAuthenticated(ctx, http.MethodPut, "/subscription-plans/"+url.PathEscape(id), body)
	return err
}

// currentPlanName reads the plan's stored display name, without publishing the read: the step's
// own request is the one a scenario asserts on.
func (s *Steps) currentPlanName(ctx context.Context, id string) (string, error) {
	resp, err := s.doAuthenticatedRaw(ctx, http.MethodGet, "/subscription-plans/"+url.PathEscape(id), nil)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("reading subscription plan %q before updating it: %s", id, resp.Describe())
	}
	var plan struct {
		DisplayName string `json:"displayName"`
	}
	if err := json.Unmarshal(resp.Body, &plan); err != nil || plan.DisplayName == "" {
		return "", fmt.Errorf("subscription plan %q has no displayName (%s)", id, resp.Describe())
	}
	return plan.DisplayName, nil
}

// readConditionsPlan reads the synthetic plan, leaving the answer to be asserted.
func (s *Steps) readConditionsPlan(ctx context.Context) error {
	id, err := requiredValue(ctx, keyPlanID)
	if err != nil {
		return err
	}
	_, err = s.doAuthenticated(ctx, http.MethodGet, "/subscription-plans/"+url.PathEscape(id), nil)
	return err
}

// rememberResponseField stores a field of the last response under key, so a later step can compare
// a value the platform chose (a timestamp) with what it reports afterwards.
func (s *Steps) rememberResponseField(ctx context.Context, path, key string) error {
	response, err := httpx.Published(ctx)
	if err != nil {
		return err
	}
	var document any
	if err := json.Unmarshal(response.Body, &document); err != nil {
		return fmt.Errorf("the response is not JSON: %w (%s)", err, response.Describe())
	}
	value, present := documentPath(document, path)
	text, ok := value.(string)
	if !present || !ok || text == "" {
		return fmt.Errorf("the response has no text field %q (%s)", path, response.Describe())
	}
	local, ok := tcontext.LocalOf(ctx)
	if !ok || local == nil {
		return fmt.Errorf("cannot store %q without runner context", key)
	}
	local.Set(key, text)
	return nil
}

// assertPlansLimitsMatchConditions reads every plan of the organisation, including the plans it had
// before plans had conditions, and checks each one lists a conditions array and limits that are
// the windows of its request-count condition. Read only.
func (s *Steps) assertPlansLimitsMatchConditions(ctx context.Context) error {
	base, err := s.topo.URL(corecatalog.Name, corecatalog.EndpointAPIPPlatformAPI)
	if err != nil {
		return err
	}
	token, err := bearerToken(ctx)
	if err != nil {
		return err
	}
	plans, err := listCollectionPages(ctx, s.client, base, token, "/subscription-plans", nil, s.funnel)
	if err != nil {
		return fmt.Errorf("listing subscription plans: %w", err)
	}
	if len(plans) == 0 {
		return fmt.Errorf("the organisation lists no subscription plans")
	}
	var differing []string
	for _, plan := range plans {
		if problem := planLimitsProblem(plan); problem != "" {
			differing = append(differing, fmt.Sprintf("%s: %s", firstString(plan, []string{"id"}), problem))
		}
	}
	if len(differing) > 0 {
		return fmt.Errorf("%d of %d subscription plans list limits that are not their request-count windows: %s",
			len(differing), len(plans), strings.Join(differing, "; "))
	}
	return nil
}

// planLimitsProblem says how a listed plan's limits differ from the windows of its request-count
// condition, or "" when they match: the same count, time amount and unit, in the same order.
func planLimitsProblem(plan map[string]any) string {
	conditions, ok := plan["conditions"].([]any)
	if !ok {
		return "no conditions array"
	}
	var want []string
	for _, raw := range conditions {
		condition, _ := raw.(map[string]any)
		if condition["type"] != "request-count" {
			continue
		}
		params, _ := condition["params"].(map[string]any)
		windows, _ := params["limits"].([]any)
		for _, rawWindow := range windows {
			window, _ := rawWindow.(map[string]any)
			want = append(want, windowKey(window["count"], window["timeAmount"], window["timeUnit"]))
		}
	}
	var got []string
	limits, _ := plan["limits"].([]any)
	for _, rawLimit := range limits {
		limit, _ := rawLimit.(map[string]any)
		got = append(got, windowKey(limit["limitCount"], limit["timeAmount"], limit["timeUnit"]))
	}
	if strings.Join(want, ",") != strings.Join(got, ",") {
		return fmt.Sprintf("limits are [%s], the request-count windows are [%s]", strings.Join(got, ","), strings.Join(want, ","))
	}
	return ""
}

// windowKey writes a window as count/amount/unit; an absent time amount is 1.
func windowKey(count, amount, unit any) string {
	if amount == nil {
		amount = float64(1)
	}
	return fmt.Sprintf("%v/%v/%v", count, amount, unit)
}
