/*
 * Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
 *
 * WSO2 LLC. licenses this file to you under the Apache License,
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
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	playwright "github.com/mxschmitt/playwright-go"

	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
)

const (
	keyNamedSubscriptions = "uiAPIPortalNamedSubscriptions"
	keyNamedSubsMCP       = "uiAPIPortalNamedSubscriptionsMCP"
	keyNamedSubsServer    = "uiAPIPortalNamedSubscriptionsServer"
)

// unnamedSubscription marks the row of a subscription without a name, which shows its plan instead.
var unnamedSubscription = regexp.MustCompile(`sub-table-name--unnamed`)

// namedSubscription is a subscription the journey created, with the name it should have now ("" for
// none) and the token the portal showed for it once.
type namedSubscription struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Plan  string `json:"plan"`
	Token string `json:"token"`
}

// label is what the portal shows for the subscription: its name, or its plan when it has none.
func (s namedSubscription) label() string {
	if s.Name != "" {
		return s.Name
	}
	return s.Plan
}

// landing is the API page or the MCP server page, whose dialogs differ only in their id prefix.
type landing struct {
	prefix   string // "api" or "mcp"
	kind     string // what the Manage dialog calls an unnamed subscription: "API" or "MCP"
	artifact string
	key      string
	open     func() (playwright.Page, error)
}

// registerNamedSubscriptionSteps wires the steps of the journey with several named subscriptions
// to one plan.
func (u *Steps) registerNamedSubscriptionSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the API Portal has an MCP server with two free plans$`, u.seedNamedSubsMCP)
	sc.Step(`^the developer subscribes to the (\w+) plan on the (API|MCP server) page twice, as "([^"]+)" and "([^"]+)"$`, u.subscribeTwiceNamed)
	sc.Step(`^the developer subscribes to the (\w+) plan on the (API|MCP server) page twice, accepting the suggested names$`, u.subscribeTwiceSuggested)
	sc.Step(`^the (API|MCP server) page lists each subscription by its name, counts (\d+) on the (\w+) plan and none on the (\w+) plan$`, u.landingListsNamed)
	sc.Step(`^the developer renames "([^"]+)" to "([^"]+)" in its Manage dialog on the (API|MCP server) page$`, u.renameOnLanding)
	sc.Step(`^the developer clears the name of "([^"]+)" in its Manage dialog on the (API|MCP server) page$`, u.clearNameOnLanding)
	sc.Step(`^the developer's Subscriptions page shows each subscription's name$`, u.subscriptionsPageShowsNames)
}

// landingFor returns the API page of the developer's API, or the MCP server page of the MCP server
// seedNamedSubsMCP created.
func (u *Steps) landingFor(ctx context.Context, surface string) (landing, error) {
	if surface == "API" {
		api, err := developerAPI(ctx)
		if err != nil {
			return landing{}, err
		}
		return landing{prefix: "api", kind: "API", artifact: api.ID, key: keyNamedSubscriptions,
			open: func() (playwright.Page, error) { return u.openAPIPage(ctx, api) }}, nil
	}
	id, err := contextString(ctx, keyNamedSubsServer)
	if err != nil {
		return landing{}, err
	}
	return landing{prefix: "mcp", kind: "MCP", artifact: id, key: keyNamedSubsMCP,
		open: func() (playwright.Page, error) { return u.openMCPPage(ctx, id) }}, nil
}

// seedNamedSubsMCP creates an MCP server with the Bronze and Silver plans.
func (u *Steps) seedNamedSubsMCP(ctx context.Context) error {
	id, err := unique.Unique(ctx, "named-subs-mcp")
	if err != nil {
		return err
	}
	server := catalogueAPI{ID: id, Name: "IT Named Subscriptions MCP " + id, Type: "MCP", Badge: "MCP", Plans: []string{"Bronze", "Silver"}}
	if err := u.createCatalogueAPI(ctx, server); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyNamedSubsServer, id); err != nil {
		return err
	}
	return u.waitForPortalCards(ctx, "/mcps", id)
}

// subscribeTwiceNamed subscribes twice to one plan, naming the subscriptions first and second.
func (u *Steps) subscribeTwiceNamed(ctx context.Context, plan, surface, first, second string) error {
	return u.subscribeTwice(ctx, plan, surface, first, second)
}

// subscribeTwiceSuggested subscribes twice to one plan, keeping the names the dialog suggests.
func (u *Steps) subscribeTwiceSuggested(ctx context.Context, plan, surface string) error {
	return u.subscribeTwice(ctx, plan, surface, "", "")
}

// subscribeTwice subscribes twice to a plan from its card. The name dialog suggests the plan name
// the first time and "<plan> 2" the second, saying that a subscription is already held; an empty
// name keeps the suggestion. Each subscription is registered for cleanup as soon as it exists, and
// its token, shown once, must be its own.
func (u *Steps) subscribeTwice(ctx context.Context, plan, surface, first, second string) error {
	l, err := u.landingFor(ctx, surface)
	if err != nil {
		return err
	}
	steps := []struct{ name, suggested, hint string }{
		{first, plan, "The name helps you tell your subscriptions apart. You can change it later."},
		{second, plan + " 2", "You already have 1 subscription on this plan. A new subscription gets its own token."},
	}
	var subs []namedSubscription
	for _, step := range steps {
		page, err := l.open()
		if err != nil {
			return err
		}
		sub, err := u.subscribeNamed(ctx, page, l, plan, step.name, step.suggested, step.hint)
		if err != nil {
			return err
		}
		subs = append(subs, sub)
	}
	if subs[0].Token == subs[1].Token {
		return fmt.Errorf("both subscriptions to %s show the same token", plan)
	}
	return saveNamedSubscriptions(ctx, l.key, subs)
}

// subscribeNamed subscribes once to plan through its card's name dialog and closes the token dialog.
func (u *Steps) subscribeNamed(ctx context.Context, page playwright.Page, l landing, plan, name, suggested, hint string) (namedSubscription, error) {
	dialog := page.Locator(".sub-form-dialog")
	field := dialog.Locator("input")
	id, err := createdBy(page, http.MethodPost, portalPath("/subscriptions"), "subscriptionId", func() error {
		return wizardAll(
			wizardClick(page, "#subscribe-btn-"+plan),
			func() error {
				return u.expect.Locator(dialog.Locator(".mc-unsub-title")).ToHaveText("Subscribe to the " + plan + " plan")
			},
			func() error { return u.expect.Locator(dialog.Locator(".mc-unsub-desc")).ToHaveText(hint) },
			func() error { return u.expect.Locator(field).ToHaveValue(suggested) },
			func() error {
				if name == "" {
					return nil
				}
				return field.Fill(name)
			},
			func() error {
				return dialog.Locator("button", playwright.LocatorLocatorOptions{HasText: "Subscribe"}).Click()
			},
		)
	})
	if err != nil {
		return namedSubscription{}, fmt.Errorf("subscribing to %s: %w", plan, err)
	}
	if err := u.registerSubscription(ctx, page, id); err != nil {
		return namedSubscription{}, err
	}
	if name == "" {
		name = suggested
	}
	sub := namedSubscription{ID: id, Name: name, Plan: plan}
	tokenValue := "#" + l.prefix + "TokenValue"
	if err := wizardAll(
		u.wizardVisible(page, "#"+l.prefix+"TokenModal"),
		u.wizardHasText(page, "#"+l.prefix+"TokenPlanName", plan),
	); err != nil {
		return sub, err
	}
	shown, err := page.Locator(tokenValue).TextContent()
	if err != nil {
		return sub, err
	}
	stored, err := u.storedSubscription(page, id)
	if err != nil {
		return sub, err
	}
	if stored.SubscriptionToken == "" || strings.TrimSpace(shown) != stored.SubscriptionToken {
		return sub, fmt.Errorf("the token dialog does not show subscription %q's token", id)
	}
	if stored.Name == nil || *stored.Name != name {
		return sub, fmt.Errorf("subscription %q is stored with name %v, want %q", id, stored.Name, name)
	}
	sub.Token = stored.SubscriptionToken
	return sub, wizardAll(
		wizardClick(page, "#"+l.prefix+"TokenModalDone"),
		u.wizardHidden(page, "#"+l.prefix+"TokenModal"),
	)
}

// storedSubscription is a subscription as the portal's REST API returns it.
type storedSubscription struct {
	SubscriptionID    string  `json:"subscriptionId"`
	SubscriptionToken string  `json:"subscriptionToken"`
	PlanName          string  `json:"subscriptionPlanName"`
	Name              *string `json:"name"`
}

// storedSubscription reads one of the developer's subscriptions through their session.
func (u *Steps) storedSubscription(page playwright.Page, id string) (storedSubscription, error) {
	var sub storedSubscription
	status, body, err := u.portalCall(page, http.MethodGet, "/subscriptions/"+url.PathEscape(id), nil)
	if err != nil {
		return sub, err
	}
	if status != http.StatusOK {
		return sub, fmt.Errorf("reading subscription %q: status %d", id, status)
	}
	if err := json.Unmarshal([]byte(body), &sub); err != nil {
		return sub, fmt.Errorf("decoding subscription %q: %w", id, err)
	}
	return sub, nil
}

// saveNamedSubscriptions keeps the journey's subscriptions for a page under key.
func saveNamedSubscriptions(ctx context.Context, key string, subs []namedSubscription) error {
	raw, err := json.Marshal(subs)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, key, string(raw))
}

// namedSubscriptions returns the journey's subscriptions for a page.
func namedSubscriptions(ctx context.Context, key string) ([]namedSubscription, error) {
	raw, err := contextString(ctx, key)
	if err != nil {
		return nil, err
	}
	var subs []namedSubscription
	if err := json.Unmarshal([]byte(raw), &subs); err != nil {
		return nil, fmt.Errorf("decoding the journey's subscriptions: %w", err)
	}
	return subs, nil
}

// landingListsNamed checks the page's list of the developer's subscriptions: one row per
// subscription, showing its name, or its plan marked as unnamed; the held plan's card counts them,
// and the other plan's card is not marked. The portal's REST API lists the same subscriptions
// with the same names.
func (u *Steps) landingListsNamed(ctx context.Context, surface string, count int, held, other string) error {
	l, err := u.landingFor(ctx, surface)
	if err != nil {
		return err
	}
	subs, err := namedSubscriptions(ctx, l.key)
	if err != nil {
		return err
	}
	page, err := l.open()
	if err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#subscriptionList tbody tr")).ToHaveCount(len(subs)); err != nil {
		return err
	}
	for _, sub := range subs {
		name := subscriptionListRow(page, sub.ID).Locator(".sub-table-name")
		if err := u.expect.Locator(name).ToHaveText(sub.label()); err != nil {
			return fmt.Errorf("subscription %q: %w", sub.ID, err)
		}
		marked := u.expect.Locator(name)
		if sub.Name != "" {
			marked = marked.Not()
		}
		if err := marked.ToHaveClass(unnamedSubscription); err != nil {
			return fmt.Errorf("subscription %q named %q: %w", sub.ID, sub.Name, err)
		}
	}
	heldCard := page.Locator(`#subscriptionPlans .aov-plan-card[data-policy-name="` + held + `"]`)
	if err := u.expect.Locator(heldCard.Locator(".aov-plan-ribbon-label")).ToHaveText(fmt.Sprintf("SUBSCRIBED ×%d", count)); err != nil {
		return err
	}
	otherCard := page.Locator(`#subscriptionPlans .aov-plan-card[data-policy-name="` + other + `"]`)
	if err := u.expect.Locator(otherCard).Not().ToHaveClass(regexp.MustCompile(`aov-plan-card--subscribed`)); err != nil {
		return err
	}
	return u.listedThroughAPI(page, l.artifact, subs)
}

// listedThroughAPI checks that the portal's REST API lists exactly the journey's subscriptions to
// an API or MCP server, each with the name it should have (none when cleared).
func (u *Steps) listedThroughAPI(page playwright.Page, artifact string, subs []namedSubscription) error {
	status, body, err := u.portalCall(page, http.MethodGet, "/subscriptions?artifactId="+url.QueryEscape(artifact), nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("listing the subscriptions to %q: status %d", artifact, status)
	}
	var list struct {
		List []storedSubscription `json:"list"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		return fmt.Errorf("decoding the subscriptions to %q: %w", artifact, err)
	}
	names := map[string]*string{}
	for _, sub := range list.List {
		names[sub.SubscriptionID] = sub.Name
	}
	if len(names) != len(subs) {
		return fmt.Errorf("the developer holds %d subscriptions to %q, want %d", len(names), artifact, len(subs))
	}
	for _, sub := range subs {
		name, ok := names[sub.ID]
		if !ok {
			return fmt.Errorf("subscription %q is not listed for %q", sub.ID, artifact)
		}
		switch {
		case sub.Name == "" && name != nil:
			return fmt.Errorf("subscription %q is listed with name %q, want none", sub.ID, *name)
		case sub.Name != "" && (name == nil || *name != sub.Name):
			return fmt.Errorf("subscription %q is listed with name %v, want %q", sub.ID, name, sub.Name)
		}
	}
	return nil
}

// renameOnLanding renames a subscription from the pencil beside its Manage dialog's title, or
// clears its name when to is empty. Before, the title shows the name and the subtitle the plan;
// after, the title shows the new name, or the plan with the subtitle naming the page's kind of
// subscription, and the portal stores the new name, or none.
func (u *Steps) renameOnLanding(ctx context.Context, from, to, surface string) error {
	l, err := u.landingFor(ctx, surface)
	if err != nil {
		return err
	}
	subs, err := namedSubscriptions(ctx, l.key)
	if err != nil {
		return err
	}
	index := -1
	for i, sub := range subs {
		if sub.Name == from {
			index = i
		}
	}
	if index < 0 {
		return fmt.Errorf("the journey holds no subscription named %q", from)
	}
	sub := subs[index]
	page, err := l.open()
	if err != nil {
		return err
	}
	modal := "#" + l.prefix + "ManageModal"
	title := "#" + l.prefix + "ManagePlanName"
	subtitle := modal + " .mc-manage-subtitle"
	input := modal + " .sub-title-input"
	wantSubtitle := sub.Plan + " plan"
	if to == "" {
		wantSubtitle = l.kind + " subscription"
	}
	wantTitle := to
	if to == "" {
		wantTitle = sub.Plan
	}
	if err := wizardAll(
		func() error { return openListedSubscription(page, sub.ID) },
		u.wizardVisible(page, modal),
		u.wizardHasText(page, title, from),
		u.wizardHasText(page, subtitle, sub.Plan+" plan"),
		wizardClick(page, modal+" .sub-title-row .sub-rename-btn"),
		u.wizardVisible(page, input),
		u.wizardHasValue(page, input, from),
		u.wizardFocused(page, input),
		wizardFill(page, input, to),
		wizardPress(page, "Enter"),
		u.wizardHidden(page, input),
		u.wizardHasText(page, title, wantTitle),
		u.wizardHasText(page, subtitle, wantSubtitle),
		wizardClick(page, "#"+l.prefix+"ManageClose"),
		u.wizardHidden(page, modal),
	); err != nil {
		return fmt.Errorf("renaming %q to %q: %w", from, to, err)
	}
	stored, err := u.storedSubscription(page, sub.ID)
	if err != nil {
		return err
	}
	switch {
	case to == "" && stored.Name != nil:
		return fmt.Errorf("subscription %q still has the name %q after clearing it", sub.ID, *stored.Name)
	case to != "" && (stored.Name == nil || *stored.Name != to):
		return fmt.Errorf("subscription %q is stored with name %v, want %q", sub.ID, stored.Name, to)
	}
	subs[index].Name = to
	return saveNamedSubscriptions(ctx, l.key, subs)
}

// clearNameOnLanding clears a subscription's name in its Manage dialog, so it shows its plan again.
func (u *Steps) clearNameOnLanding(ctx context.Context, from, surface string) error {
	return u.renameOnLanding(ctx, from, "", surface)
}

// subscriptionsPageShowsNames checks the Name column of the developer's Subscriptions page for the
// API page's subscriptions: the name, or a dash for one without; and that each one's Manage dialog
// names its plan, followed by the name when it has one.
func (u *Steps) subscriptionsPageShowsNames(ctx context.Context) error {
	subs, err := namedSubscriptions(ctx, keyNamedSubscriptions)
	if err != nil {
		return err
	}
	if err := u.openPortalPage(ctx, "/subscriptions"); err != nil {
		return err
	}
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	for _, sub := range subs {
		row := "#sub-row-" + sub.ID
		name, manageTitle := "—", sub.Plan
		if sub.Name != "" {
			name, manageTitle = sub.Name, sub.Plan+" plan, "+sub.Name
		}
		if err := wizardAll(
			u.wizardHasText(page, row+" td:nth-child(4)", sub.Plan),
			u.wizardHasText(page, row+" td:nth-child(5)", name),
			u.wizardHasAttribute(page, row, "data-sub-name", sub.Name),
			wizardClick(page, row+" .sub-action-btn--manage"),
			u.wizardVisible(page, "#subManageModal"),
			u.wizardHasText(page, "#subManagePlanName", manageTitle),
			wizardClick(page, "#subManageClose"),
			u.wizardHidden(page, "#subManageModal"),
		); err != nil {
			return fmt.Errorf("subscription %q on the Subscriptions page: %w", sub.ID, err)
		}
	}
	return nil
}
