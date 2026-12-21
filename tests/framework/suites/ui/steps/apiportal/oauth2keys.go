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
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	playwright "github.com/mxschmitt/playwright-go"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
)

// KindAPIPortalOAuth2Key identifies an OAuth2 key a developer added on the OAuth2 Keys page.
// Keys go before the applications they are linked to and the key managers that issued them.
var KindAPIPortalOAuth2Key = cleanup.Kind{Name: "api-portal-oauth2-key", Order: 11}

const (
	keyOAuth2KeyID          = "uiAPIPortalOAuth2KeyID"
	keyOAuth2ConsumerKey    = "uiAPIPortalOAuth2ConsumerKey"
	keyOAuth2ConsumerSecret = "uiAPIPortalOAuth2ConsumerSecret"

	// testIdentityClientID and testIdentityClientSecret are the testbench OAuth2 mock's fixed
	// client, a mock credential.
	testIdentityClientID     = "test-client"
	testIdentityClientSecret = "test-secret"
)

var oauth2KeysPath = regexp.MustCompile(`/oauth2-keys$`)

func (u *Steps) registerOAuth2KeySteps(sc *godog.ScenarioContext) {
	sc.Step(`^the API Portal has a key manager that issues tokens from the test identity provider$`, u.seedTokenKeyManager)
	sc.Step(`^the developer imports the test identity provider's client on the OAuth2 Keys page$`, u.importOAuth2Key)
	sc.Step(`^the OAuth2 key is listed with its key manager and no application$`, u.oauth2KeyListedWithoutApplication)
	sc.Step(`^the OAuth2 key's details open read-only and show no secret$`, u.oauth2KeyDetails)
	sc.Step(`^a token request for the OAuth2 key with a wrong consumer secret is refused$`, u.oauth2TokenRefused)
	sc.Step(`^the developer gets an access token for the OAuth2 key with its consumer secret( and copies it)?$`, u.oauth2TokenIssued)
	sc.Step(`^the developer links the OAuth2 key to the application, and the key is listed with it$`, u.linkOAuth2Key)
	sc.Step(`^the developer unlinks the OAuth2 key, and the key is listed with no application$`, u.unlinkOAuth2Key)
	sc.Step(`^the developer links the OAuth2 key from the application's page, and removes it there$`, u.linkOAuth2KeyFromApplication)
	sc.Step(`^the OAuth2 key's details still open, and the key offers no update$`, u.oauth2KeyWithoutUpdate)
	sc.Step(`^the developer deletes the OAuth2 key, and the OAuth2 Keys page no longer lists it$`, u.deleteOAuth2Key)
}

// seedTokenKeyManager creates, as the signed-in administrator, a key manager that imports
// existing clients and asks this scenario's partition of the testbench OAuth2 mock for tokens.
func (u *Steps) seedTokenKeyManager(ctx context.Context) error {
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	id, err := unique.Unique(ctx, "ui-oauth2-km")
	if err != nil {
		return err
	}
	name := "UI Token Key Manager " + id
	status, body, err := u.portalCall(page, http.MethodPost, "/key-managers", map[string]string{
		"id":            id,
		"displayName":   name,
		"keyType":       "PRODUCTION",
		"tokenEndpoint": "http://testbench:3011/" + strings.ReplaceAll(id, "_", "-") + "/oauth2/token",
	})
	if err != nil {
		return err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return fmt.Errorf("creating key manager %q: status %d: %s", id, status, body)
	}
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalKeyManager, ID: id, Actor: u.topo.Admin.Username}); err != nil {
		_ = u.deletePortalArtifact(ctx, "key-managers", id)
		return fmt.Errorf("registering API Portal key manager for cleanup: %w", err)
	}
	if err := tcontext.Set(ctx, keyAPIPortalKeyManager, id); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyAPIPortalKeyManagerName, name)
}

// importOAuth2Key imports the testbench client through the "Add existing key" form and checks
// the created-key dialog, which offers no secret for an imported client.
func (u *Steps) importOAuth2Key(ctx context.Context) error {
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	kmID, err := contextString(ctx, keyAPIPortalKeyManager)
	if err != nil {
		return err
	}
	name, err := unique.Unique(ctx, "ui-oauth2-key")
	if err != nil {
		return err
	}
	if err := u.openAPIPortalPath(ctx, "/oauth2-keys"); err != nil {
		return err
	}
	addKey := page.Locator("#ok-import-btn, #ok-import-btn-empty").First()
	if err := u.expect.Locator(addKey).ToBeVisible(); err != nil {
		return fmt.Errorf("waiting for the add-existing-key entry point: %w", err)
	}
	if err := addKey.Click(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-add-modal")).ToBeVisible(); err != nil {
		return err
	}
	if _, err := page.Locator("#ok-km-select").SelectOption(playwright.SelectOptionValues{Values: &[]string{kmID}}); err != nil {
		return fmt.Errorf("choosing the key manager: %w", err)
	}
	if err := page.Locator("#ok-prop-client_name").Fill(name); err != nil {
		return err
	}
	if err := page.Locator("#ok-prop-consumerKey").Fill(testIdentityClientID); err != nil {
		return err
	}
	owner, _, err := u.credentials(ctx, "developer")
	if err != nil {
		return err
	}
	keyID, err := createdBy(page, http.MethodPost, oauth2KeysPath, "keyId",
		func() error { return page.Locator("#ok-add-submit").Click() })
	if err != nil {
		return fmt.Errorf("importing the OAuth2 key: %w", err)
	}
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalOAuth2Key, ID: keyID, Actor: owner}); err != nil {
		_ = u.deletePortalArtifact(ctx, "oauth2-keys", keyID)
		return fmt.Errorf("registering OAuth2 key for cleanup: %w", err)
	}
	if err := setOAuth2Key(ctx, keyID, testIdentityClientID, testIdentityClientSecret); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-secret-modal")).ToBeVisible(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-secret-consumer-key")).ToHaveText(testIdentityClientID); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-public-note")).ToBeVisible(); err != nil {
		return fmt.Errorf("an imported client should be shown without a secret: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-secret-field")).ToBeHidden(); err != nil {
		return err
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ok-secret-done").Click() }); err != nil {
		return fmt.Errorf("closing the created-key dialog: %w", err)
	}
	return nil
}

// setOAuth2Key stores the scenario's key and the credentials a token request uses.
func setOAuth2Key(ctx context.Context, keyID, consumerKey, consumerSecret string) error {
	if err := tcontext.Set(ctx, keyOAuth2KeyID, keyID); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyOAuth2ConsumerKey, consumerKey); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyOAuth2ConsumerSecret, consumerSecret)
}

// oauth2KeyRow returns the OAuth2 Keys page row of the scenario's key.
func (u *Steps) oauth2KeyRow(ctx context.Context) (playwright.Page, playwright.Locator, error) {
	page, err := u.page(ctx)
	if err != nil {
		return nil, nil, err
	}
	keyID, err := contextString(ctx, keyOAuth2KeyID)
	if err != nil {
		return nil, nil, err
	}
	return page, page.Locator(fmt.Sprintf(`tr.ok-row[data-key-id=%q]`, keyID)), nil
}

func (u *Steps) oauth2KeyListedWithoutApplication(ctx context.Context) error {
	_, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	kmName, err := contextString(ctx, keyAPIPortalKeyManagerName)
	if err != nil {
		return err
	}
	consumerKey, err := contextString(ctx, keyOAuth2ConsumerKey)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToHaveCount(1); err != nil {
		return fmt.Errorf("waiting for the OAuth2 key row: %w", err)
	}
	if err := u.expect.Locator(row.Locator(".ok-km-name")).ToHaveText(kmName); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ok-consumer-key")).ToHaveText(consumerKey); err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToHaveAttribute("data-application-id", ""); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ok-app-name")).ToHaveCount(0); err != nil {
		return err
	}
	return u.expect.Locator(row.Locator(".ok-app-btn--empty")).ToBeVisible()
}

// oauth2KeyDetails opens the key from its row and checks that its details are read-only. The
// consumer secret is never stored, so neither the details nor the page may contain it.
func (u *Steps) oauth2KeyDetails(ctx context.Context) error {
	page, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	if err := row.Locator(".ok-name").Click(); err != nil {
		return fmt.Errorf("opening the OAuth2 key: %w", err)
	}
	modal := page.Locator("#ok-add-modal")
	if err := u.expect.Locator(modal).ToBeVisible(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-add-submit")).ToBeHidden(); err != nil {
		return fmt.Errorf("the details of a key should offer no submit: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-prop-consumerKey")).ToBeDisabled(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("body")).Not().ToContainText(testIdentityClientSecret); err != nil {
		return err
	}
	if err := page.Locator("#ok-add-close").Click(); err != nil {
		return err
	}
	return u.expect.Locator(modal).ToBeHidden()
}

// openOAuth2TokenDialog opens the token dialog of the scenario's key and enters the secret.
func (u *Steps) openOAuth2TokenDialog(ctx context.Context, secret string) (playwright.Page, error) {
	page, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return nil, err
	}
	consumerKey, err := contextString(ctx, keyOAuth2ConsumerKey)
	if err != nil {
		return nil, err
	}
	if err := row.Locator(".ok-row-token").Click(); err != nil {
		return nil, fmt.Errorf("opening the token dialog: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-token-modal")).ToBeVisible(); err != nil {
		return nil, err
	}
	if err := u.expect.Locator(page.Locator("#ok-token-consumer-key")).ToHaveText(consumerKey); err != nil {
		return nil, err
	}
	if err := u.expect.Locator(page.Locator("#ok-token-form")).ToBeVisible(); err != nil {
		return nil, fmt.Errorf("the key should be able to request a token: %w", err)
	}
	return page, page.Locator("#ok-token-secret").Fill(secret)
}

// generateTokenResponse submits the token dialog and returns the status the portal answered.
func generateTokenResponse(page playwright.Page) (int, error) {
	response, err := page.ExpectResponse(func(r playwright.Response) bool {
		return r.Request().Method() == http.MethodPost && regexp.MustCompile(`/oauth2-keys/[^/]+/generate-token$`).MatchString(r.URL())
	}, func() error { return page.Locator("#ok-token-submit").Click() })
	if err != nil {
		return 0, fmt.Errorf("waiting for the token request: %w", err)
	}
	return response.Status(), nil
}

func (u *Steps) oauth2TokenRefused(ctx context.Context) error {
	secret, err := contextString(ctx, keyOAuth2ConsumerSecret)
	if err != nil {
		return err
	}
	page, err := u.openOAuth2TokenDialog(ctx, "not-the-"+secret)
	if err != nil {
		return err
	}
	status, err := generateTokenResponse(page)
	if err != nil {
		return err
	}
	if status < http.StatusBadRequest {
		return fmt.Errorf("a token request with a wrong secret answered %d, want an error", status)
	}
	if err := u.expect.Locator(page.Locator("#alertToast")).ToHaveClass(regexpWord("error")); err != nil {
		return fmt.Errorf("waiting for the refusal to be shown: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-token-result-modal")).ToBeHidden(); err != nil {
		return err
	}
	if err := page.Locator("#ok-token-cancel").Click(); err != nil {
		return err
	}
	return u.expect.Locator(page.Locator("#ok-token-modal")).ToBeHidden()
}

func (u *Steps) oauth2TokenIssued(ctx context.Context, copyToken string) error {
	secret, err := contextString(ctx, keyOAuth2ConsumerSecret)
	if err != nil {
		return err
	}
	page, err := u.openOAuth2TokenDialog(ctx, secret)
	if err != nil {
		return err
	}
	status, err := generateTokenResponse(page)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("a token request with the client's secret answered %d, want 200", status)
	}
	if err := u.expect.Locator(page.Locator("#ok-token-result-modal")).ToBeVisible(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-token-value")).ToContainText("mock-token"); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-token-secret")).ToHaveValue(""); err != nil {
		return fmt.Errorf("the secret should be cleared once sent: %w", err)
	}
	if copyToken != "" {
		token, err := page.Locator("#ok-token-value").TextContent()
		if err != nil {
			return err
		}
		if err := u.copyAndCheck(page, page.Locator(`#ok-token-result-modal .ok-copy[data-copy-target="ok-token-value"]`), "is-copied", strings.TrimSpace(token)); err != nil {
			return fmt.Errorf("copying the access token: %w", err)
		}
	}
	if err := page.Locator("#ok-token-done").Click(); err != nil {
		return err
	}
	return u.expect.Locator(page.Locator("#ok-token-result-modal")).ToBeHidden()
}

// setOAuth2KeyApplication chooses value in the key's application dialog and saves it.
func (u *Steps) setOAuth2KeyApplication(ctx context.Context, value string) (playwright.Locator, error) {
	page, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return nil, err
	}
	if err := row.Locator(".ok-row-app").Click(); err != nil {
		return nil, fmt.Errorf("opening the application dialog: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-app-modal")).ToBeVisible(); err != nil {
		return nil, err
	}
	if _, err := page.Locator("#ok-app-select").SelectOption(playwright.SelectOptionValues{Values: &[]string{value}}); err != nil {
		return nil, fmt.Errorf("choosing the application: %w", err)
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ok-app-save").Click() }); err != nil {
		return nil, fmt.Errorf("saving the application: %w", err)
	}
	_, row, err = u.oauth2KeyRow(ctx)
	return row, err
}

func (u *Steps) linkOAuth2Key(ctx context.Context) error {
	appID, err := contextString(ctx, keyAPIPortalApplication)
	if err != nil {
		return err
	}
	appName, err := contextString(ctx, keyAPIPortalApplicationName)
	if err != nil {
		return err
	}
	row, err := u.setOAuth2KeyApplication(ctx, appID)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToHaveAttribute("data-application-id", appID); err != nil {
		return err
	}
	return u.expect.Locator(row.Locator(".ok-app-name")).ToHaveText(appName)
}

func (u *Steps) unlinkOAuth2Key(ctx context.Context) error {
	row, err := u.setOAuth2KeyApplication(ctx, "")
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToHaveAttribute("data-application-id", ""); err != nil {
		return err
	}
	return u.expect.Locator(row.Locator(".ok-app-btn--empty")).ToBeVisible()
}

func (u *Steps) deleteOAuth2Key(ctx context.Context) error {
	if err := u.openAPIPortalPath(ctx, "/oauth2-keys"); err != nil {
		return err
	}
	page, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	keyID, err := contextString(ctx, keyOAuth2KeyID)
	if err != nil {
		return err
	}
	if err := row.Locator(".ok-row-menu").Click(); err != nil {
		return fmt.Errorf("opening the row menu: %w", err)
	}
	if err := page.Locator(".ok-row-delete").Filter(playwright.LocatorFilterOptions{Visible: playwright.Bool(true)}).Click(); err != nil {
		return fmt.Errorf("choosing Delete: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-delete-modal")).ToBeVisible(); err != nil {
		return err
	}
	consumerKey, err := contextString(ctx, keyOAuth2ConsumerKey)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-delete-name")).ToHaveText(consumerKey); err != nil {
		return err
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ok-delete-confirm").Click() }); err != nil {
		return fmt.Errorf("confirming the delete: %w", err)
	}
	if err := u.expect.Locator(row).ToHaveCount(0); err != nil {
		return err
	}
	status, _, err := u.portalCall(page, http.MethodGet, "/oauth2-keys/"+keyID, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNotFound {
		return fmt.Errorf("GET /oauth2-keys/%s = %d after the delete, want 404", keyID, status)
	}
	registry, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	registry.Deregister(KindAPIPortalOAuth2Key, keyID)
	return nil
}

// linkOAuth2KeyFromApplication links the key on the application's page, checks it is listed
// there, removes it there, and checks the OAuth2 Keys page shows it without an application.
func (u *Steps) linkOAuth2KeyFromApplication(ctx context.Context) error {
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	appID, err := contextString(ctx, keyAPIPortalApplication)
	if err != nil {
		return err
	}
	keyID, err := contextString(ctx, keyOAuth2KeyID)
	if err != nil {
		return err
	}
	consumerKey, err := contextString(ctx, keyOAuth2ConsumerKey)
	if err != nil {
		return err
	}
	if err := u.openAPIPortalPath(ctx, "/applications/"+url.PathEscape(appID)); err != nil {
		return err
	}
	remove := page.Locator(fmt.Sprintf(`#application-oauth2-keys-table .btn-remove-oauth2-key-association[data-key-id=%q]`, keyID))
	if err := u.expect.Locator(remove).ToHaveCount(0); err != nil {
		return fmt.Errorf("the key should start without this application: %w", err)
	}
	if err := wizardAll(
		wizardClick(page, "#btn-open-associate-oauth2-key"),
		u.wizardVisible(page, "#associate-oauth2-key-modal"),
		func() error {
			_, err := page.Locator("#associate-oauth2-key-select").SelectOption(playwright.SelectOptionValues{Values: &[]string{keyID}})
			return err
		},
	); err != nil {
		return fmt.Errorf("choosing the key on the application's page: %w", err)
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#btn-submit-associate-oauth2-key").Click() }); err != nil {
		return fmt.Errorf("associating the key: %w", err)
	}
	if err := u.expect.Locator(remove).ToBeVisible(); err != nil {
		return fmt.Errorf("waiting for the key on the application's page: %w", err)
	}
	if err := u.expect.Locator(remove).ToHaveAttribute("data-key-name", consumerKey); err != nil {
		return err
	}
	if _, err := page.ExpectNavigation(func() error { return remove.Click() }); err != nil {
		return fmt.Errorf("removing the key from the application: %w", err)
	}
	if err := u.expect.Locator(remove).ToHaveCount(0); err != nil {
		return fmt.Errorf("the key should be gone from the application's page: %w", err)
	}
	if err := u.openAPIPortalPath(ctx, "/oauth2-keys"); err != nil {
		return err
	}
	_, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	return u.expect.Locator(row).ToHaveAttribute("data-application-id", "")
}

// oauth2KeyWithoutUpdate checks, while the key's key manager is disabled, that the key's details
// open read-only with the disabled notice and no secret, and that its menu offers Delete but no
// Update.
func (u *Steps) oauth2KeyWithoutUpdate(ctx context.Context) error {
	if err := u.openAPIPortalPath(ctx, "/oauth2-keys"); err != nil {
		return err
	}
	page, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	if err := row.Locator(".ok-name").Click(); err != nil {
		return fmt.Errorf("opening the OAuth2 key: %w", err)
	}
	modal := page.Locator("#ok-add-modal")
	if err := u.expect.Locator(modal).ToBeVisible(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-fields .ok-fields-notice")).ToContainText("disabled"); err != nil {
		return fmt.Errorf("the details should say the key manager is disabled: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-add-submit")).ToBeHidden(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-edit-submit")).ToBeHidden(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("body")).Not().ToContainText(testIdentityClientSecret); err != nil {
		return err
	}
	if err := page.Locator("#ok-add-close").Click(); err != nil {
		return err
	}
	if err := u.expect.Locator(modal).ToBeHidden(); err != nil {
		return err
	}
	if err := row.Locator(".ok-row-menu").Click(); err != nil {
		return fmt.Errorf("opening the row menu: %w", err)
	}
	visible := playwright.LocatorFilterOptions{Visible: playwright.Bool(true)}
	if err := u.expect.Locator(page.Locator(".ok-row-delete").Filter(visible)).ToHaveCount(1); err != nil {
		return fmt.Errorf("the menu should still offer Delete: %w", err)
	}
	if err := u.expect.Locator(page.Locator(".ok-row-edit").Filter(visible)).ToHaveCount(0); err != nil {
		return fmt.Errorf("the menu should offer no Update while the key manager is disabled: %w", err)
	}
	return row.Locator(".ok-row-menu").Click()
}

// copyAndCheck clicks a copy button, waits for its copied state, and checks the clipboard holds
// want. The page's origin is granted clipboard access first.
func (u *Steps) copyAndCheck(page playwright.Page, button playwright.Locator, copiedClass, want string) error {
	base, err := u.apiPortalURL()
	if err != nil {
		return err
	}
	if err := page.Context().GrantPermissions([]string{"clipboard-read", "clipboard-write"},
		playwright.BrowserContextGrantPermissionsOptions{Origin: playwright.String(base)}); err != nil {
		return fmt.Errorf("granting clipboard access: %w", err)
	}
	if err := button.Click(); err != nil {
		return err
	}
	if err := u.expect.Locator(button).ToHaveClass(regexpWord(copiedClass)); err != nil {
		return fmt.Errorf("waiting for the copied state: %w", err)
	}
	copied, err := page.Evaluate(`() => navigator.clipboard.readText()`)
	if err != nil {
		return fmt.Errorf("reading the clipboard: %w", err)
	}
	if got, _ := copied.(string); got != want {
		return fmt.Errorf("the clipboard holds %q, want %q", got, want)
	}
	return nil
}
