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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// keyPortalAdminUsername and keyPortalAdminPassword are the portal administrator the run's
	// starter made, handed to a scenario that asks for it. The password is never published or
	// reported.
	keyPortalAdminUsername = "cloudPortalAdminUsername"
	keyPortalAdminPassword = "cloudPortalAdminPassword"
	// keyPortalAdminBrowser is the scenario's browser, signed in as the portal administrator.
	keyPortalAdminBrowser = "cloudPortalAdminBrowser"

	portalAdminActor = "portal-administrator"
)

// kindPortalAdminResource is something the portal administrator created on the portal's REST API,
// identified as "<collection>/<id>". It goes after what the consumer created, which can refer to it.
var kindPortalAdminResource = cleanup.Kind{Name: "portal-admin-resource", Order: 30}

// kindPortalAdminNamed is every resource of a collection with a display name, "<collection>?<name>":
// what the portal administrator creates without an id, registered before the create so a resource
// whose id never reaches the scenario is still removed.
var kindPortalAdminNamed = cleanup.Kind{Name: "portal-admin-named", Order: 31}

// registerPortalAdminSteps binds the steps the portal administrator takes on the portal's REST API.
func (s *Steps) registerPortalAdminSteps(sc stepRegistrar) {
	sc.Step(`^I keep the managed API Portal's identity provider URL as "([^"]*)"$`, s.keepPortalIdentityProviderURL)
	sc.Step(`^the (portal administrator|consumer)'s "([^"]*)" listing should (contain|not contain) (|an item named |an item for the API )"([^"]*)" across all pages$`,
		s.assertPortalListing)
	sc.Step(`^the (portal administrator|consumer)'s "([^"]*)" listing item "([^"]*)" should not report "([^"]*)" nor contain "([^"]*)" across all pages$`,
		s.assertPortalListingItemHides)
	sc.Step(`^the (portal administrator|consumer)'s "([^"]*)" listing item "([^"]*)" should report across all pages:$`,
		s.assertPortalListingItemReports)
	sc.Step(`^I sign in to the managed API Portal as the portal administrator$`, s.signInPortalAdmin)
	sc.Step(`^the (portal administrator|consumer) sends a "(GET|POST|PUT|PATCH|DELETE)" request to "([^"]*)" on the managed API Portal$`,
		s.portalActorSends)
	sc.Step(`^the (portal administrator|consumer) sends a "(POST|PUT|PATCH)" request to "([^"]*)" on the managed API Portal with:$`,
		s.portalActorSendsWith)
	sc.Step(`^the (portal administrator|consumer) sends a "(POST|PUT|PATCH)" request to "([^"]*)" on the managed API Portal with an empty JSON object$`,
		s.portalActorSendsEmptyObject)
	sc.Step(`^the (portal administrator|consumer) sends a "(POST|PUT|PATCH|DELETE)" request to "([^"]*)" on the managed API Portal (with no|with an invalid) CSRF token with:$`,
		s.portalActorSendsWithCSRF)
	sc.Step(`^the consumer's portal session cookie "([^"]*)" should be HttpOnly, Secure and scoped to "([^"]*)", and replaced at sign-in$`,
		s.assertSessionCookie)
	sc.Step(`^the portal administrator creates a resource at "([^"]*)" on the managed API Portal stored as "([^"]*)" with:$`,
		s.portalAdminCreates)
	sc.Step(`^I generate a portal handle stored as "([^"]*)"$`, s.generatePortalHandle)
	sc.Step(`^the portal resource "([^"]*)" is registered for cleanup$`, s.registerPortalResource)
	sc.Step(`^the portal resources at "([^"]*)" named "([^"]*)" are registered for cleanup$`, s.registerNamedPortalResources)
}

// portalActorBrowser is the scenario's signed-in browser of the portal administrator or the consumer.
func portalActorBrowser(ctx context.Context, actor string) (*portalBrowser, error) {
	if actor == "consumer" {
		return scenarioBrowser(ctx)
	}
	return portalAdminBrowser(ctx)
}

// portalAdminCredentials is the portal administrator the starter handed to the scenario.
func portalAdminCredentials(ctx context.Context) (username, password string, err error) {
	if username, err = requiredValue(ctx, keyPortalAdminUsername); err != nil {
		return "", "", fmt.Errorf("the run has no portal administrator: %w", err)
	}
	if password, err = requiredValue(ctx, keyPortalAdminPassword); err != nil {
		return "", "", fmt.Errorf("the run has no portal administrator: %w", err)
	}
	return username, password, nil
}

// signInPortalAdmin signs the portal administrator in to the runner's portal in a browser of the
// scenario's own.
func (s *Steps) signInPortalAdmin(ctx context.Context) error {
	browser := reusableAdminSession(ctx)
	if browser == nil {
		signedIn, err := s.portalAdminSignIn(ctx)
		if err != nil {
			return err
		}
		if err := keepRunnerSession(ctx, keyRunnerAdminSession, signedIn); err != nil {
			return err
		}
		browser = signedIn
	}
	return tcontext.Set(ctx, keyPortalAdminBrowser, browser)
}

func (s *Steps) portalAdminSignIn(ctx context.Context) (*portalBrowser, error) {
	username, password, err := portalAdminCredentials(ctx)
	if err != nil {
		return nil, err
	}
	portal, err := portalBaseURL(ctx)
	if err != nil {
		return nil, err
	}
	browser, err := signInAs(ctx, s.client, portal, username, password)
	if err != nil {
		return nil, fmt.Errorf("signing the portal administrator in: %w", err)
	}
	return browser, nil
}

// portalAdminBrowser is the scenario's browser signed in as the portal administrator.
func portalAdminBrowser(ctx context.Context) (*portalBrowser, error) {
	value, ok := tcontext.Get(ctx, keyPortalAdminBrowser)
	if !ok {
		return nil, errors.New("the portal administrator has not signed in in this scenario")
	}
	browser, ok := value.(*portalBrowser)
	if !ok || browser == nil {
		return nil, fmt.Errorf("context key %q holds %T, not a portal browser", keyPortalAdminBrowser, value)
	}
	return browser, nil
}

// portalAdminCall sends one request of the portal's REST API as the portal administrator and
// publishes the answer.
func (s *Steps) portalAdminCall(ctx context.Context, method, path string, body any) (*httpx.Response, error) {
	return s.portalActorCall(ctx, "portal administrator", method, path, body)
}

// portalActorCall sends one request of the portal's REST API as the portal administrator or the
// consumer and publishes the answer. A resource a DELETE removed is no longer cleanup's to delete.
func (s *Steps) portalActorCall(ctx context.Context, actor, method, path string, body any) (*httpx.Response, error) {
	return s.portalActorCallCSRF(ctx, actor, method, path, body, csrfSession)
}

// portalActorCallCSRF is portalActorCall with the CSRF header csrf chooses.
func (s *Steps) portalActorCallCSRF(ctx context.Context, actor, method, path string, body any, csrf csrfMode) (*httpx.Response, error) {
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return nil, err
	}
	path, err = expandCloudValue(ctx, path)
	if err != nil {
		return nil, err
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRequestCSRF(ctx, method, path, body, csrf)
	if err != nil {
		return nil, err
	}
	if method == http.MethodDelete && resp.Succeeded() {
		resource, _, _ := strings.Cut(path, "?")
		resource = strings.TrimRight(resource, "/")
		deregister(ctx, kindPortalAdminResource, resource)
		deregisterDeletedConsumerResource(ctx, resource)
	}
	// An answer can carry a credential, a subscription token or an API key's value, so what is
	// published has both redacted.
	published, _ := redactSubscriptionTokens(resp)
	return resp, s.publishPortalAnswer(ctx, redactJSONField(published, apiKeyValueField))
}

// deregisterDeletedConsumerResource drops the cleanup entry of a consumer's application or key
// mapping that a scenario deleted through a generic request, so cleanup does not delete it again.
func deregisterDeletedConsumerResource(ctx context.Context, resource string) {
	parts := strings.Split(strings.Trim(resource, "/"), "/")
	switch {
	case len(parts) == 2 && parts[0] == "applications":
		deregister(ctx, kindConsumerApplication, parts[1])
	case len(parts) == 4 && parts[0] == "applications" && parts[2] == "oauth-keys":
		deregister(ctx, kindConsumerKeyMapping, parts[1]+"/"+parts[3])
	}
}

// portalActorSendsWithCSRF sends the table as a session write without the session's CSRF token:
// with none, or with one no portal session issued.
func (s *Steps) portalActorSendsWithCSRF(ctx context.Context, actor, method, path, which string, table *godog.Table) error {
	body, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	csrf := csrfNone
	if which == "with an invalid" {
		csrf = csrfForged
	}
	_, err = s.portalActorCallCSRF(ctx, actor, method, path, body, csrf)
	return err
}

// portalCallbackSuffix ends the path of the portal's sign-in callback, the request that turns the
// visitor's session into a signed-in one.
const portalCallbackSuffix = "/callback"

// assertSessionCookie checks the consumer's portal session cookie as the sign-in callback left it:
// HttpOnly, Secure and scoped to path, and a value other than the one the portal held just before
// the callback, so sign-in replaced the session rather than kept it.
func (s *Steps) assertSessionCookie(ctx context.Context, name, path string) error {
	browser, err := scenarioBrowser(ctx)
	if err != nil {
		return err
	}
	var before string
	var last *http.Cookie
	for _, line := range browser.setCookies[name] {
		cookie, err := http.ParseSetCookie(line.raw)
		if err != nil {
			return fmt.Errorf("the portal set cookie %q with a line that does not parse: %w", name, err)
		}
		if cookie.Value == "" {
			continue
		}
		// The callback's last header is the one the browser keeps, so it is the one judged: an
		// earlier header that a later one undoes replaced nothing.
		if strings.HasSuffix(line.path, portalCallbackSuffix) {
			last = cookie
			continue
		}
		if last == nil {
			before = cookie.Value
		}
	}
	if last == nil {
		return fmt.Errorf("the portal's sign-in callback set no session cookie %q", name)
	}
	var problems []string
	if !last.HttpOnly {
		problems = append(problems, "it is not HttpOnly")
	}
	if !last.Secure {
		problems = append(problems, "it is not Secure")
	}
	if last.Path != path {
		problems = append(problems, fmt.Sprintf("its path is %q, want %q", last.Path, path))
	}
	if before == "" {
		problems = append(problems, "the portal set no session before sign-in, so sign-in replaced none")
	} else if before == last.Value {
		problems = append(problems, "sign-in kept the session the portal held just before its callback")
	}
	if len(problems) > 0 {
		return fmt.Errorf("the consumer's session cookie %q: %s", name, strings.Join(problems, "; "))
	}
	return nil
}

func (s *Steps) portalActorSends(ctx context.Context, actor, method, path string) error {
	_, err := s.portalActorCall(ctx, actor, method, path, nil)
	return err
}

// portalActorSendsEmptyObject sends {} as the body, which a route can tell from no body at all.
func (s *Steps) portalActorSendsEmptyObject(ctx context.Context, actor, method, path string) error {
	_, err := s.portalActorCall(ctx, actor, method, path, map[string]any{})
	return err
}

func (s *Steps) portalActorSendsWith(ctx context.Context, actor, method, path string, table *godog.Table) error {
	body, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	_, err = s.portalActorCall(ctx, actor, method, path, body)
	return err
}

// generatePortalHandle keeps a handle no portal resource holds yet, for a request that should
// create nothing or a rename that moves a resource to it.
func (s *Steps) generatePortalHandle(ctx context.Context, key string) error {
	return generateResourceAndStore(ctx, "syn-handle", key)
}

// registerPortalResource registers a resource of the portal's REST API, "<collection>/<id>", for
// the portal administrator to delete after the scenario: one a rename moved to a new handle.
func (s *Steps) registerPortalResource(ctx context.Context, path string) error {
	path, err := expandCloudValue(ctx, path)
	if err != nil {
		return err
	}
	collection, id, ok := strings.Cut(strings.Trim(strings.TrimSpace(path), "/"), "/")
	if !ok || collection == "" || id == "" || strings.Contains(id, "/") {
		return fmt.Errorf("a portal resource is named \"/<collection>/<id>\", got %q", path)
	}
	return registerConsumerResource(ctx, cleanup.Resource{Kind: kindPortalAdminResource, ID: "/" + collection + "/" + id,
		Actor: portalAdminActor, Description: "portal " + collection + " " + id})
}

// registerNamedPortalResources registers every resource of a collection whose display name is the
// given one, for the portal administrator to delete after the scenario. A scenario registers it
// before creating a resource the portal gives an id, under a name only that scenario uses.
func (s *Steps) registerNamedPortalResources(ctx context.Context, collection, name string) error {
	collection, name, err := expandPair(ctx, collection, name)
	if err != nil {
		return err
	}
	collection = "/" + strings.Trim(strings.TrimSpace(collection), "/")
	if collection == "/" || strings.Contains(collection[1:], "/") || strings.TrimSpace(name) == "" {
		return fmt.Errorf("named portal resources are a collection such as /views and a display name, got %q and %q", collection, name)
	}
	return registerConsumerResource(ctx, cleanup.Resource{Kind: kindPortalAdminNamed, ID: collection + "?" + name,
		Actor: portalAdminActor, Description: "portal " + strings.TrimPrefix(collection, "/") + " named " + name})
}

// portalAdminNamedDeleter deletes every resource of a collection with the display name the resource
// names, with the scenario's administrator browser, or one it signs in.
func portalAdminNamedDeleter(signIn func(ctx context.Context) (*portalBrowser, error)) cleanup.Deleter {
	return func(ctx context.Context, resource cleanup.Resource) error {
		collection, name, ok := strings.Cut(resource.ID, "?")
		if !ok || collection == "" || name == "" {
			return fmt.Errorf("named portal resources %q name no collection and display name", resource.ID)
		}
		session := &adminCleanupSession{signIn: signIn}
		items, found, err := listPages(ctx, session.call, collection, nil)
		if err != nil || !found {
			return err
		}
		var failed []error
		for _, item := range items {
			id, _ := item["id"].(string)
			if listed, _ := item["displayName"].(string); id != "" && listed == name {
				failed = append(failed, session.delete(ctx, collection+"/"+url.PathEscape(id)))
			}
		}
		return errors.Join(failed...)
	}
}

// adminCleanupSession makes cleanup's calls as the portal administrator: with the scenario's
// browser, or one it signs in when the scenario has none or the portal no longer takes its session.
type adminCleanupSession struct {
	signIn  func(ctx context.Context) (*portalBrowser, error)
	browser *portalBrowser
	fresh   bool // the browser was signed in by this session, so a refusal is not a stale session
}

func (a *adminCleanupSession) call(ctx context.Context, method, path string, body any) (*httpx.Response, error) {
	if a.browser == nil {
		if browser, err := portalAdminBrowser(ctx); err == nil {
			a.browser = browser
		} else if browser := runnerSession(ctx, keyRunnerAdminSession); browser != nil {
			a.browser = browser
		} else if err := a.signInAgain(ctx); err != nil {
			return nil, err
		}
	}
	resp, err := a.browser.apiRequest(ctx, method, path, body)
	// A browser that signed out holds no CSRF token, so a write is refused before it is sent.
	signedOut := errors.Is(err, errNoConsumerSession)
	refused := err == nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden)
	if a.fresh || (!signedOut && !refused) {
		return resp, err
	}
	if err := a.signInAgain(ctx); err != nil {
		return nil, err
	}
	return a.browser.apiRequest(ctx, method, path, body)
}

func (a *adminCleanupSession) signInAgain(ctx context.Context) error {
	browser, err := a.signIn(ctx)
	if err != nil {
		return fmt.Errorf("signing the portal administrator in to clean up: %w", err)
	}
	a.browser, a.fresh = browser, true
	return keepRunnerSession(ctx, keyRunnerAdminSession, browser)
}

// delete removes one resource, "/<collection>/<escaped id>"; one already gone counts as removed.
func (a *adminCleanupSession) delete(ctx context.Context, path string) error {
	resp, err := a.call(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return err
	}
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return answerError(resp)
	}
}

// keepPortalIdentityProviderURL keeps the base URL of the identity provider the portal
// administrator signed in through: the organisation's own, which publishes a discovery document.
func (s *Steps) keepPortalIdentityProviderURL(ctx context.Context, key string) error {
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	if browser.authorize == nil {
		return errors.New("the portal administrator's sign-in passed no identity provider")
	}
	return tcontext.Set(ctx, strings.TrimSpace(key), strings.TrimRight(identityBase(browser.authorize).String(), "/"))
}

// assertPortalListing checks whether a collection of the portal's REST API, read page by page as
// the actor, lists an item with the id, or with the display name when named, so items listed before
// it on a shared portal never hide it.
func (s *Steps) assertPortalListing(ctx context.Context, actor, collection, verdict, named, id string) error {
	collection, id, err := expandPair(ctx, collection, id)
	if err != nil {
		return err
	}
	collection, items, err := portalListing(ctx, actor, collection)
	if err != nil {
		return err
	}
	field := "id"
	switch named {
	case "an item named ":
		field = "displayName"
	case "an item for the API ":
		field = "artifactId"
	}
	listed := slices.ContainsFunc(items, func(item map[string]any) bool { return item[field] == id })
	if listed != (verdict == "contain") {
		return fmt.Errorf("the %s's listing of %s, %d items on every page, should %s an item with %s %q",
			actor, collection, len(items), verdict, field, id)
	}
	return nil
}

// portalListing reads every page of a listing of the portal's REST API as the actor: a collection
// such as /labels, or a list such as /key-managers/metadata.
func portalListing(ctx context.Context, actor, collection string) (string, []map[string]any, error) {
	collection = "/" + strings.Trim(strings.TrimSpace(collection), "/")
	if collection == "/" || strings.ContainsAny(collection, "?#") {
		return collection, nil, fmt.Errorf("a listing is a path such as /labels, got %q", collection)
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return collection, nil, err
	}
	items, found, err := listPages(ctx, browser.apiRequest, collection, nil)
	if err != nil {
		return collection, nil, fmt.Errorf("listing %s: %w", collection, err)
	}
	if !found {
		return collection, nil, fmt.Errorf("listing %s: the portal answered 404", collection)
	}
	return collection, items, nil
}

// assertPortalListingItemReports finds the item with the id on whichever page of a listing it
// falls, and checks it reports the table's fields.
func (s *Steps) assertPortalListingItemReports(ctx context.Context, actor, collection, id string, table *godog.Table) error {
	collection, id, err := expandPair(ctx, collection, id)
	if err != nil {
		return err
	}
	collection, items, err := portalListing(ctx, actor, collection)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item["id"] != id {
			continue
		}
		differing, err := itemDifferences(ctx, item, table)
		if err != nil {
			return err
		}
		if len(differing) > 0 {
			return fmt.Errorf("the %s item %q does not report the expected fields: %s", collection, id, strings.Join(differing, "; "))
		}
		return nil
	}
	return fmt.Errorf("the %s's listing of %s, %d items on every page, has no item with id %q", actor, collection, len(items), id)
}

// assertPortalListingItemHides reads every page of a collection as the actor, finds the item with
// the id, and checks the item reports no field of the name and holds the value nowhere: a secret
// must stay out of the listing on whatever page the item falls. No failure quotes the item, which
// could hold the value.
func (s *Steps) assertPortalListingItemHides(ctx context.Context, actor, collection, id, field, value string) error {
	collection, id, err := expandPair(ctx, collection, id)
	if err != nil {
		return err
	}
	if value, err = expandCloudValue(ctx, value); err != nil {
		return err
	}
	if strings.TrimSpace(value) == "" {
		return errors.New("the value a listing item must not hold is empty")
	}
	collection, items, err := portalListing(ctx, actor, collection)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item["id"] != id {
			continue
		}
		if _, reported := documentPath(item, field); reported {
			return fmt.Errorf("the %s's listing of %s reports %s for %q", actor, collection, field, id)
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), value) {
			return fmt.Errorf("the %s's listing of %s holds the hidden value in %q", actor, collection, id)
		}
		return nil
	}
	return fmt.Errorf("the %s's listing of %s, %d items on every page, has no item with id %q", actor, collection, len(items), id)
}

// portalAdminBody reads a field-and-value table into a JSON object. A cell that spells JSON (an
// object, an array, a number, a boolean or null) is sent as that value, any other as text.
func portalAdminBody(ctx context.Context, table *godog.Table) (map[string]any, error) {
	values, err := tableValues(table)
	if err != nil {
		return nil, err
	}
	body := make(map[string]any, len(values))
	for field, raw := range values {
		expanded, err := expandCloudValue(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("expanding %q: %w", field, err)
		}
		body[field] = parseConfigCell(expanded)
	}
	return body, nil
}

// portalAdminCreates creates a resource in a collection of the portal's REST API as the portal
// administrator, under an id the scenario generates and keeps as key. The resource is registered
// for cleanup before it is created, and a refused create leaves nothing registered.
func (s *Steps) portalAdminCreates(ctx context.Context, collection, key string, table *godog.Table) error {
	collection = "/" + strings.Trim(strings.TrimSpace(collection), "/")
	if collection == "/" || strings.Contains(collection[1:], "/") {
		return fmt.Errorf("a resource is created in a collection such as /views, got %q", collection)
	}
	if err := generateResourceAndStore(ctx, "syn-"+strings.TrimPrefix(collection, "/"), key); err != nil {
		return err
	}
	id, err := requiredValue(ctx, key)
	if err != nil {
		return err
	}
	body, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	// The generated id is the one stored, registered and cleaned up, so a table cannot name another.
	if given, ok := body["id"]; ok {
		return fmt.Errorf("a resource created here gets the generated id %q; its table names id %v", id, given)
	}
	body["id"] = id
	resource := cleanup.Resource{Kind: kindPortalAdminResource, ID: collection + "/" + id, Actor: portalAdminActor,
		Description: "portal " + strings.TrimPrefix(collection, "/") + " " + id}
	if err := registerConsumerResource(ctx, resource); err != nil {
		return fmt.Errorf("registering %s for cleanup: %w", resource.Description, err)
	}
	resp, err := s.portalAdminCall(ctx, http.MethodPost, collection, body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		if refusedCreate(resp) {
			deregister(ctx, kindPortalAdminResource, resource.ID)
		}
		return responseError(resp)
	}
	return nil
}

// portalAdminResourceDeleter deletes what the portal administrator created, with the scenario's
// administrator browser, or one it signs in when the scenario has none or its session has ended. A
// resource already gone is deleted.
func portalAdminResourceDeleter(signIn func(ctx context.Context) (*portalBrowser, error)) cleanup.Deleter {
	return func(ctx context.Context, resource cleanup.Resource) error {
		collection, id, ok := strings.Cut(strings.TrimPrefix(resource.ID, "/"), "/")
		if !ok || collection == "" || id == "" {
			return fmt.Errorf("portal resource %q names no collection and id", resource.ID)
		}
		return (&adminCleanupSession{signIn: signIn}).delete(ctx, "/"+collection+"/"+url.PathEscape(id))
	}
}
