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
	"regexp"
	"strings"

	"github.com/cucumber/godog"
	playwright "github.com/mxschmitt/playwright-go"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
)

const keyOAuth2KeyName = "uiAPIPortalOAuth2KeyName"

// partitionUnsafe matches the characters a testbench partition key may not contain.
var partitionUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

func (u *Steps) registerOAuth2RegistrationSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the administrator adds a key manager that registers clients, with its endpoints read from the test identity provider's discovery document$`, u.addRegisteringKeyManager)
	sc.Step(`^the developer generates an OAuth2 key with a callback URL and two scopes, and copies its secret from the dialog that shows it once$`, u.generateOAuth2Key)
	sc.Step(`^the developer updates the OAuth2 key's name and drops a scope, and the key is listed with the new name$`, u.updateOAuth2Key)
}

// testbenchPartition turns value into a testbench partition key.
func testbenchPartition(value string) string {
	key := strings.Trim(partitionUnsafe.ReplaceAllString(strings.ToLower(value), "-"), "-")
	if len(key) > 64 {
		key = key[len(key)-64:]
	}
	return key
}

// addRegisteringKeyManager adds, as the signed-in administrator, a key manager that registers
// clients at this scenario's partition of the testbench OAuth2 mock. Its endpoints come from
// the mock's discovery document.
func (u *Steps) addRegisteringKeyManager(ctx context.Context) error {
	value, err := unique.Unique(ctx, "ui-dcr-km")
	if err != nil {
		return err
	}
	password, err := unique.Unique(ctx, "ui-dcr-provisioner")
	if err != nil {
		return err
	}
	page, err := u.openSettingsPanel(ctx, "cfg-keymanagers")
	if err != nil {
		return err
	}
	name := "UI Registration Key Manager " + value
	base := "http://testbench:3011/" + testbenchPartition(value)
	if err := wizardAll(
		wizardClick(page, "#cfg-add-km-btn"),
		u.wizardVisible(page, "#cfg-km-modal"),
		wizardFill(page, "#km-display", name),
		func() error { return page.Locator("#km-mode-register").Check() },
		func() error {
			_, err := page.Locator("#km-type").SelectOption(playwright.SelectOptionValues{Values: &[]string{"custom"}})
			return err
		},
		wizardFill(page, "#km-discovery-url", base+"/.well-known/openid-configuration"),
		wizardClick(page, "#km-discovery-fetch"),
	); err != nil {
		return fmt.Errorf("reading the discovery document: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#km-discovery-status")).ToHaveClass(regexpWord("is-success")); err != nil {
		return fmt.Errorf("waiting for the discovery document to be read: %w", err)
	}
	for selector, want := range map[string]string{
		"#km-token-endpoint":        base + "/oauth2/token",
		"#km-authorize-endpoint":    base + "/oauth2/authorize",
		"#km-registration-endpoint": base + "/register",
	} {
		if err := u.expect.Locator(page.Locator(selector)).ToHaveValue(want); err != nil {
			return fmt.Errorf("%s should be read from the discovery document: %w", selector, err)
		}
	}
	if err := wizardAll(
		func() error {
			_, err := page.Locator("#km-auth-method").SelectOption(playwright.SelectOptionValues{Values: &[]string{"basic"}})
			return err
		},
		wizardFill(page, "#km-username", "ui-provisioner"),
		wizardFill(page, "#km-password", password),
		wizardClick(page, "#cfg-km-modal-save"),
	); err != nil {
		return fmt.Errorf("saving the key manager: %w", err)
	}
	row := page.Locator(".cfg-km-edit-btn").Filter(playwright.LocatorFilterOptions{HasText: regexp.MustCompile(regexp.QuoteMeta(name))})
	if err := u.expect.Locator(row).ToBeVisible(); err != nil {
		return fmt.Errorf("waiting for the key manager: %w", err)
	}
	id, err := row.First().GetAttribute("data-id")
	if err != nil {
		return fmt.Errorf("reading the key manager: %w", err)
	}
	if id == "" {
		return fmt.Errorf("the key manager has no server-generated identifier")
	}
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalKeyManager, ID: id, Actor: u.topo.Admin.Username}); err != nil {
		_ = u.deletePortalArtifact(ctx, "key-managers", id)
		return fmt.Errorf("registering API Portal key manager for cleanup: %w", err)
	}
	status, body, err := u.portalCall(page, http.MethodGet, "/key-managers/"+id, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK || strings.Contains(body, password) {
		return fmt.Errorf("GET /key-managers/%s = %d; it must answer 200 without the provisioning password", id, status)
	}
	if err := tcontext.Set(ctx, keyAPIPortalKeyManager, id); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyAPIPortalKeyManagerName, name)
}

// generateOAuth2Key generates a key through the "Generate key" form, with the authorization code
// grant, which makes a callback URL required, and two scopes. It copies the secret from the
// dialog, which is the only place the secret is ever shown.
func (u *Steps) generateOAuth2Key(ctx context.Context) error {
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	kmID, err := contextString(ctx, keyAPIPortalKeyManager)
	if err != nil {
		return err
	}
	name, err := unique.Unique(ctx, "ui-dcr-key")
	if err != nil {
		return err
	}
	if err := u.openAPIPortalPath(ctx, "/oauth2-keys"); err != nil {
		return err
	}
	addKey := page.Locator("#ok-add-btn, #ok-add-btn-empty").First()
	if err := u.expect.Locator(addKey).ToBeVisible(); err != nil {
		return fmt.Errorf("waiting for the generate-key entry point: %w", err)
	}
	callbackMark := page.Locator(`[data-required-for="redirect_uris"]`)
	scopes := page.Locator("#ok-prop-scope .ok-list-input")
	if err := wizardAll(
		func() error { return addKey.Click() },
		u.wizardVisible(page, "#ok-add-modal"),
		func() error {
			_, err := page.Locator("#ok-km-select").SelectOption(playwright.SelectOptionValues{Values: &[]string{kmID}})
			return err
		},
		wizardFill(page, "#ok-prop-client_name", name),
		func() error {
			return page.Locator(`input[data-prop="grant_types"][value="client_credentials"]`).Check()
		},
	); err != nil {
		return fmt.Errorf("filling the generate-key form: %w", err)
	}
	if err := u.expect.Locator(callbackMark).ToBeHidden(); err != nil {
		return fmt.Errorf("a callback URL should not be required without the authorization code grant: %w", err)
	}
	if err := page.Locator(`input[data-prop="grant_types"][value="authorization_code"]`).Check(); err != nil {
		return err
	}
	if err := u.expect.Locator(callbackMark).ToBeVisible(); err != nil {
		return fmt.Errorf("the authorization code grant should make a callback URL required: %w", err)
	}
	if err := wizardAll(
		wizardFill(page, "#ok-prop-redirect_uris .ok-list-input", "https://app.example.com/callback"),
		func() error { return scopes.First().Fill("read") },
		wizardClick(page, "#ok-prop-scope .ok-list-add"),
		func() error { return scopes.Nth(1).Fill("write") },
		func() error {
			_, err := page.Locator("#ok-prop-token_endpoint_auth_method").SelectOption(playwright.SelectOptionValues{Values: &[]string{"client_secret_basic"}})
			return err
		},
	); err != nil {
		return fmt.Errorf("filling the generate-key form: %w", err)
	}
	owner, _, err := u.credentials(ctx, "developer")
	if err != nil {
		return err
	}
	keyID, err := createdBy(page, http.MethodPost, oauth2KeysPath, "keyId",
		func() error { return page.Locator("#ok-add-submit").Click() })
	if err != nil {
		return fmt.Errorf("generating the OAuth2 key: %w", err)
	}
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalOAuth2Key, ID: keyID, Actor: owner}); err != nil {
		_ = u.deletePortalArtifact(ctx, "oauth2-keys", keyID)
		return fmt.Errorf("registering OAuth2 key for cleanup: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-secret-modal")).ToBeVisible(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-secret-field")).ToBeVisible(); err != nil {
		return fmt.Errorf("a generated key should show its secret: %w", err)
	}
	consumerKey, err := page.Locator("#ok-secret-consumer-key").TextContent()
	if err != nil {
		return err
	}
	secret, err := page.Locator("#ok-secret-consumer-secret").TextContent()
	if err != nil {
		return err
	}
	consumerKey, secret = strings.TrimSpace(consumerKey), strings.TrimSpace(secret)
	if consumerKey == "" || secret == "" {
		return fmt.Errorf("the created-key dialog should show both the consumer key and the secret")
	}
	if err := u.copyAndCheck(page, page.Locator(`#ok-secret-modal .ok-copy[data-copy-target="ok-secret-consumer-secret"]`), "is-copied", secret); err != nil {
		return fmt.Errorf("copying the consumer secret: %w", err)
	}
	if err := setOAuth2Key(ctx, keyID, consumerKey, secret); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyOAuth2KeyName, name); err != nil {
		return err
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ok-secret-done").Click() }); err != nil {
		return fmt.Errorf("closing the created-key dialog: %w", err)
	}
	return u.expect.Locator(page.Locator("body")).Not().ToContainText(secret)
}

// updateOAuth2Key renames the key and drops its second scope through Update, then checks the
// listing and the key manager's copy of the client.
func (u *Steps) updateOAuth2Key(ctx context.Context) error {
	name, err := contextString(ctx, keyOAuth2KeyName)
	if err != nil {
		return err
	}
	keyID, err := contextString(ctx, keyOAuth2KeyID)
	if err != nil {
		return err
	}
	page, row, err := u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	if err := row.Locator(".ok-row-menu").Click(); err != nil {
		return fmt.Errorf("opening the row menu: %w", err)
	}
	if err := page.Locator(".ok-row-edit").Filter(playwright.LocatorFilterOptions{Visible: playwright.Bool(true)}).Click(); err != nil {
		return fmt.Errorf("choosing Update: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ok-edit-submit")).ToBeVisible(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#ok-prop-client_name")).ToHaveValue(name); err != nil {
		return fmt.Errorf("the form should open with the key's current name: %w", err)
	}
	scopeRows := page.Locator("#ok-prop-scope .ok-list-row")
	if err := u.expect.Locator(scopeRows).ToHaveCount(2); err != nil {
		return fmt.Errorf("the form should open with the key's two scopes: %w", err)
	}
	if err := u.expect.Locator(scopeRows.Nth(1).Locator(".ok-list-input")).ToHaveValue("write"); err != nil {
		return err
	}
	renamed := name + "-renamed"
	if err := wizardAll(
		wizardFill(page, "#ok-prop-client_name", renamed),
		func() error { return scopeRows.Nth(1).Locator(".ok-list-del").Click() },
	); err != nil {
		return fmt.Errorf("changing the key: %w", err)
	}
	if err := u.expect.Locator(scopeRows).ToHaveCount(1); err != nil {
		return err
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ok-edit-submit").Click() }); err != nil {
		return fmt.Errorf("saving the update: %w", err)
	}
	_, row, err = u.oauth2KeyRow(ctx)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ok-name")).ToHaveText(renamed); err != nil {
		return fmt.Errorf("the key should be listed with its new name: %w", err)
	}
	status, body, err := u.portalCall(page, http.MethodGet, "/oauth2-keys/"+keyID, nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK || !strings.Contains(body, renamed) || strings.Contains(body, "write") {
		return fmt.Errorf("GET /oauth2-keys/%s = %d %s, want the new name and only the read scope", keyID, status, body)
	}
	return tcontext.Set(ctx, keyOAuth2KeyName, renamed)
}
