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

package apiportal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"

	"github.com/cucumber/godog"
	playwright "github.com/mxschmitt/playwright-go"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
)

// The limits the free plan journey sets, before and after its edit.
const (
	freePlanMinuteLimit       = "500"
	freePlanMinuteLimitEdited = "600"
	freePlanDayLimit          = "20000"
)

// registerPlanSteps wires the free subscription plan journey steps.
func (u *Steps) registerPlanSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the administrator adds a free plan with a per-minute and a per-day limit in the settings$`, u.addFreePlan)
	sc.Step(`^the administrator raises that plan's per-minute limit$`, u.editFreePlanLimit)
	sc.Step(`^the administrator offers that plan on an API in the settings$`, u.offerPlanOnAPI)
	sc.Step(`^the API page shows that plan's card with both of its limits$`, u.planCardOnAPIPage)
	sc.Step(`^that plan is deprecated, not deleted, while a developer subscribes to it$`, u.planDeprecatedWhileSubscribed)
}

// addFreePlan adds a plan with a request-count condition of two limits, refusing a limit count that
// is not positive.
func (u *Steps) addFreePlan(ctx context.Context) error {
	page, err := u.openSettingsPanel(ctx, "cfg-plans")
	if err != nil {
		return err
	}
	name, err := u.openNewPlan(ctx, page, "ui-free")
	if err != nil {
		return err
	}
	if err := fillAndCheck(page, "#pol-desc", "A free plan with two limits"); err != nil {
		return err
	}
	// A new plan offers the condition types; choosing one adds it with one limit to fill.
	if err := page.Locator(`.pln-type-card[data-type="request-count"]`).Click(); err != nil {
		return fmt.Errorf("choosing a request-count condition: %w", err)
	}
	condition := page.Locator(".pln-cond").First()
	limits := condition.Locator(".cfg-limit-row")
	if err := condition.Locator("button", playwright.LocatorLocatorOptions{HasText: "Add limit"}).Click(); err != nil {
		return fmt.Errorf("adding a limit: %w", err)
	}
	if err := u.expect.Locator(limits).ToHaveCount(2); err != nil {
		return err
	}
	for i, limit := range []struct{ count, unit string }{{"0", "MINUTE"}, {freePlanDayLimit, "DAY"}} {
		row := limits.Nth(i)
		if err := row.Locator(".cfg-limit-count").Fill(limit.count); err != nil {
			return err
		}
		if err := row.Locator(".cfg-limit-amount").Fill("1"); err != nil {
			return err
		}
		if _, err := row.Locator(".cfg-limit-unit").SelectOption(playwright.SelectOptionValues{Values: &[]string{limit.unit}}); err != nil {
			return err
		}
	}
	if err := u.saveExpecting(page, "#pol-save", "Enter a whole number of at least 1."); err != nil {
		return err
	}
	if err := limits.Nth(0).Locator(".cfg-limit-count").Fill(freePlanMinuteLimit); err != nil {
		return err
	}
	// A handle with unsupported characters is refused before anything is sent. The handle is checked after the limits, so the limits are valid first.
	for _, bad := range []string{"bad handle!", "gold.v2"} {
		if err := fillAndCheck(page, "#pol-id", bad); err != nil {
			return err
		}
		if err := u.saveExpecting(page, "#pol-save", "Handle may only contain letters, numbers, hyphens and underscores."); err != nil {
			return err
		}
	}
	// An empty handle asks the portal to generate one.
	if err := fillAndCheck(page, "#pol-id", ""); err != nil {
		return err
	}
	// The plan is registered as soon as the portal answers the create, inside the wait for the
	// reload, so it is cleaned up even if the toast or the reload then fails.
	var planID string
	if err := reloadingSave(ctx, page, "Plan created.", func() error {
		created, err := createdBy(page, http.MethodPost, portalPath("/subscription-plans"), "id",
			func() error { return page.Locator("#pol-save").Click() })
		if err != nil {
			return err
		}
		planID = created
		return u.registerCreatedPlan(ctx, page, planID, name)
	}); err != nil {
		return fmt.Errorf("saving should say %q and reload the page: %w", "Plan created.", err)
	}
	return u.expect.Locator(planRow(page, name)).ToHaveAttribute("id", "cfg-plan-row-"+planID)
}

// registerCreatedPlan registers a plan the administrator created for cleanup and stores its id and
// name for later steps. If registration fails, it deletes the plan through the administrator's
// session and returns the registration error, together with any deletion error.
func (u *Steps) registerCreatedPlan(ctx context.Context, page playwright.Page, planID, name string) error {
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalSubscriptionPlan, ID: planID, Actor: u.topo.Admin.Username}); err != nil {
		err = fmt.Errorf("registering plan %q for cleanup: %w", planID, err)
		status, _, deleteErr := u.portalCall(page, http.MethodDelete, "/subscription-plans/"+url.PathEscape(planID), nil)
		if deleteErr == nil && status >= http.StatusBadRequest {
			deleteErr = fmt.Errorf("deleting plan %q: status %d", planID, status)
		}
		return errors.Join(err, deleteErr)
	}
	if err := tcontext.Set(ctx, keyBillingPlan, planID); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyBillingPlanName, name)
}

// editFreePlanLimit raises the plan's per-minute limit and checks the stored plan.
func (u *Steps) editFreePlanLimit(ctx context.Context) error {
	name, err := resolveText(ctx, keyBillingPlanName)
	if err != nil {
		return err
	}
	planID, err := resolveText(ctx, keyBillingPlan)
	if err != nil {
		return err
	}
	page, err := u.openSettingsPanel(ctx, "cfg-plans")
	if err != nil {
		return err
	}
	if err := planRow(page, name).Locator(".cfg-plan-edit-btn").Click(); err != nil {
		return fmt.Errorf("opening the plan editor: %w", err)
	}
	// A saved plan's conditions open collapsed; open the request-count condition to edit its limits.
	condition := page.Locator(`.pln-cond[data-type="request-count"]`)
	if err := condition.Locator(".pln-cond-toggle").Click(); err != nil {
		return fmt.Errorf("opening the request-count condition: %w", err)
	}
	limits := condition.Locator(".cfg-limit-row")
	if err := u.expect.Locator(limits).ToHaveCount(2); err != nil {
		return err
	}
	minute, err := limitRowByUnit(limits, "MINUTE")
	if err != nil {
		return err
	}
	if err := u.expect.Locator(minute.Locator(".cfg-limit-count")).ToHaveValue(freePlanMinuteLimit); err != nil {
		return err
	}
	if err := minute.Locator(".cfg-limit-count").Fill(freePlanMinuteLimitEdited); err != nil {
		return err
	}
	if err := u.saveAndReload(ctx, page, page.Locator("#pol-save"), "Plan updated."); err != nil {
		return err
	}
	status, body, err := u.portalCall(page, http.MethodGet, "/subscription-plans/"+planID, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("reading plan %q: status %d", planID, status)
	}
	var plan struct {
		Limits []struct {
			LimitCount int    `json:"limitCount"`
			TimeUnit   string `json:"timeUnit"`
		} `json:"limits"`
	}
	if err := decodeJSONBody(body, &plan); err != nil {
		return err
	}
	stored := map[string]int{}
	for _, limit := range plan.Limits {
		stored[limit.TimeUnit] = limit.LimitCount
	}
	if fmt.Sprint(stored["MINUTE"]) != freePlanMinuteLimitEdited || fmt.Sprint(stored["DAY"]) != freePlanDayLimit {
		return fmt.Errorf("plan %q is stored with limits %v", planID, stored)
	}
	return nil
}

// limitRowByUnit finds the plan form's limit row with a time unit; the form does not keep the
// order the limits were added in.
func limitRowByUnit(limits playwright.Locator, unit string) (playwright.Locator, error) {
	count, err := limits.Count()
	if err != nil {
		return nil, err
	}
	for i := range count {
		row := limits.Nth(i)
		value, err := row.Locator(".cfg-limit-unit").InputValue()
		if err != nil {
			return nil, err
		}
		if value == unit {
			return row, nil
		}
	}
	return nil, fmt.Errorf("the plan form has no limit per %s", unit)
}

// offerPlanOnAPI creates an API, then adds the plan to it in the API's wizard.
func (u *Steps) offerPlanOnAPI(ctx context.Context) error {
	planID, err := resolveText(ctx, keyBillingPlan)
	if err != nil {
		return err
	}
	generated, err := unique.Unique(ctx, "plan-api")
	if err != nil {
		return err
	}
	// The wizard validates the handle on edit too, so the fixture uses a handle it accepts.
	id := wizardHandle(generated)
	api := catalogueAPI{ID: id, Name: "IT Plan API " + id, Type: "REST", Badge: "REST"}
	if err := u.createCatalogueAPI(ctx, api); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyAPIPortalWizardItem, id); err != nil {
		return err
	}
	page, err := u.openWizardEditIn(ctx, wizardPanelAPIs, "Edit API")
	if err != nil {
		return err
	}
	if err := page.Locator("#wz-policy-search").Fill("Plan"); err != nil {
		return err
	}
	if err := page.Locator(`#wz-policy-dropdown .cfg-chip-dd-item[data-name="`+planID+`"]`).DispatchEvent("mousedown", nil); err != nil {
		return fmt.Errorf("choosing the plan: %w", err)
	}
	if err := u.wizardEditToAssets(page); err != nil {
		return err
	}
	if err := page.Locator(wizardNext).Click(); err != nil {
		return fmt.Errorf("saving the API: %w", err)
	}
	if err := u.wizardSaved(page); err != nil {
		return err
	}
	return u.waitForPortalCards(ctx, "/apis", id)
}

// planCardOnAPIPage checks the plan's card on the API page and its two limits. The card shows the
// name; the limits it holds, hidden, are what the plan picker and checkout show.
func (u *Steps) planCardOnAPIPage(ctx context.Context) error {
	planID, err := resolveText(ctx, keyBillingPlan)
	if err != nil {
		return err
	}
	name, err := resolveText(ctx, keyBillingPlanName)
	if err != nil {
		return err
	}
	id, err := u.wizardItem(ctx)
	if err != nil {
		return err
	}
	if err := u.openPortalPage(ctx, "/api/"+id); err != nil {
		return err
	}
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	card := page.Locator(`#subscriptionPlans .aov-plan-card[data-policy-name="` + planID + `"]`)
	if err := u.expect.Locator(card.Locator(".aov-plan-name")).ToHaveText(name); err != nil {
		return err
	}
	lines := card.Locator(".aov-plan-limits li")
	for _, line := range []string{freePlanMinuteLimitEdited + " requests / minute", "20,000 requests / day"} {
		limit := lines.Filter(playwright.LocatorFilterOptions{HasText: regexpExact(line)})
		if err := u.expect.Locator(limit).ToHaveCount(1); err != nil {
			return fmt.Errorf("the plan card does not hold the limit %q: %w", line, err)
		}
	}
	return u.expect.Locator(lines).ToHaveCount(2)
}

// planDeprecatedWhileSubscribed subscribes the developer to the plan, then checks as the
// administrator that the deprecate dialog says the subscription keeps working, and that deprecating
// keeps the plan, marked Deprecated and read-only.
func (u *Steps) planDeprecatedWhileSubscribed(ctx context.Context) error {
	planID, err := resolveText(ctx, keyBillingPlan)
	if err != nil {
		return err
	}
	name, err := resolveText(ctx, keyBillingPlanName)
	if err != nil {
		return err
	}
	id, err := u.wizardItem(ctx)
	if err != nil {
		return err
	}
	if err := u.loginAsDeveloper(ctx); err != nil {
		return err
	}
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	if err := u.openAPIPortal(ctx); err != nil {
		return err
	}
	if _, err := u.createSubscription(ctx, page, id, planID); err != nil {
		return err
	}
	if err := u.loginAs(ctx, u.topo.Admin.Username, u.topo.Admin.Password); err != nil {
		return err
	}
	page, err = u.openSettingsPanel(ctx, "cfg-plans")
	if err != nil {
		return err
	}
	row := planRow(page, name)
	if err := row.Locator(".cfg-plan-delete-btn").Click(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-del-plan-name-txt")).ToHaveText(name); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-del-plan-in-use")).ToContainText("Its subscription keeps working"); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-del-plan-confirm")).ToBeEnabled(); err != nil {
		return err
	}
	if err := u.saveAndReload(ctx, page, page.Locator("#cfg-del-plan-confirm"), "Plan deprecated."); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".cfg-plan-deprecated-badge")).ToHaveText("Deprecated"); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".cfg-plan-edit-btn")).ToHaveCount(0); err != nil {
		return fmt.Errorf("a deprecated plan should not be editable: %w", err)
	}
	status, body, err := u.portalCall(page, http.MethodGet, "/subscription-plans/"+planID, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("GET /subscription-plans/%s = %d after deprecating it, want 200", planID, status)
	}
	var plan struct {
		Deprecated bool `json:"deprecated"`
	}
	if err := decodeJSONBody(body, &plan); err != nil {
		return err
	}
	if !plan.Deprecated {
		return fmt.Errorf("GET /subscription-plans/%s: deprecated = false, want true", planID)
	}
	return nil
}

// decodeJSONBody decodes a JSON response body read through portalCall.
func decodeJSONBody(body string, out any) error {
	if err := json.Unmarshal([]byte(body), out); err != nil {
		return fmt.Errorf("decoding the response: %w", err)
	}
	return nil
}

// regexpExact matches text that is exactly value.
func regexpExact(value string) *regexp.Regexp {
	return regexp.MustCompile("^" + regexp.QuoteMeta(value) + "$")
}
