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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/cucumber/godog"
	playwright "github.com/mxschmitt/playwright-go"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
)

// KindAPIPortalMCPKey identifies an API key a developer generated for an MCP server, as
// "mcpServerId/keyId". Keys are revoked, not deleted.
var KindAPIPortalMCPKey = cleanup.Kind{Name: "api-portal-mcp-key", Order: 12}

const (
	keyKeyedMCP        = "uiAPIPortalKeyedMCP"
	keyMCPKeyID        = "uiAPIPortalMCPKeyID"
	keyMCPKeySecret    = "uiAPIPortalMCPKeySecret"
	keyMCPKeyExpiresAt = "uiAPIPortalMCPKeyExpiresAt"
)

func (u *Steps) registerKeysOverviewSteps(sc *godog.ScenarioContext) {
	sc.Step(`^the API Portal has an MCP server the developer can get API keys for$`, u.seedKeyedMCP)
	sc.Step(`^the developer has an API key for that MCP server$`, u.seedMCPKey)
	sc.Step(`^the developer regenerates the MCP server key with an expiry on the Keys overview, sees a new key once and copies it$`, u.regenerateMCPKey)
	sc.Step(`^the Keys overview lists the MCP server key with its MCP server, its expiry and no application$`, u.overviewListsMCPKey)
	sc.Step(`^the developer links the MCP server key to the application on the Keys overview, and the key is listed with it$`, u.linkMCPKey)
	sc.Step(`^the developer unlinks the MCP server key on the Keys overview, and the key is listed with no application$`, u.unlinkMCPKey)
	sc.Step(`^the developer revokes the MCP server key on the Keys overview, and it is listed as revoked without regenerate or revoke actions$`, u.revokeMCPKey)
}

// seedKeyedMCP creates, as the signed-in administrator, a published MCP server.
func (u *Steps) seedKeyedMCP(ctx context.Context) error {
	id, err := unique.Unique(ctx, "keyed-mcp")
	if err != nil {
		return err
	}
	mcp := catalogueAPI{ID: id, Name: "IT Keyed MCP " + id, Type: "MCP", Badge: "MCP"}
	if err := u.createCatalogueAPI(ctx, mcp); err != nil {
		return err
	}
	raw, err := json.Marshal(mcp)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, keyKeyedMCP, string(raw))
}

func keyedMCP(ctx context.Context) (catalogueAPI, error) {
	var mcp catalogueAPI
	raw, err := contextString(ctx, keyKeyedMCP)
	if err != nil {
		return mcp, err
	}
	return mcp, json.Unmarshal([]byte(raw), &mcp)
}

// seedMCPKey generates an API key for the MCP server through the signed-in developer's session
// and registers it for revocation at cleanup.
func (u *Steps) seedMCPKey(ctx context.Context) error {
	mcp, err := keyedMCP(ctx)
	if err != nil {
		return err
	}
	page, err := u.page(ctx)
	if err != nil {
		return err
	}
	name, err := unique.Unique(ctx, "mcp-key")
	if err != nil {
		return err
	}
	name = strings.ReplaceAll(name, "_", "-")
	path := "/mcp-servers/" + url.PathEscape(mcp.ID) + "/api-keys/generate"
	status, body, err := u.portalCall(page, http.MethodPost, path, map[string]string{"id": name, "displayName": name})
	if err != nil {
		return err
	}
	if status != http.StatusCreated && status != http.StatusOK {
		return fmt.Errorf("generating MCP server key %q: status %d", name, status)
	}
	if err := u.registerMCPKey(ctx, page, mcp.ID, name); err != nil {
		return err
	}
	var created struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Key == "" {
		return fmt.Errorf("the MCP server key %q was generated without its key", name)
	}
	if err := tcontext.Set(ctx, keyMCPKeyID, name); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyMCPKeySecret, created.Key)
}

// registerMCPKey registers a developer's MCP server key for revocation at cleanup. If it cannot,
// it revokes the key through the developer's session and returns the registration error.
func (u *Steps) registerMCPKey(ctx context.Context, page playwright.Page, mcpID, keyID string) error {
	username, _, err := u.credentials(ctx, "developer")
	if err == nil {
		err = cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalMCPKey, ID: mcpID + "/" + keyID, Actor: username})
	}
	if err == nil {
		return nil
	}
	err = fmt.Errorf("registering MCP server key %q for cleanup: %w", keyID, err)
	status, _, revokeErr := u.portalCall(page, http.MethodPost, "/mcp-servers/"+url.PathEscape(mcpID)+"/api-keys/revoke", map[string]string{"keyId": keyID})
	if revokeErr == nil && status >= http.StatusBadRequest {
		revokeErr = fmt.Errorf("revoking MCP server key %q: status %d", keyID, status)
	}
	return errors.Join(err, revokeErr)
}

// overviewMCPKeyRow opens the Keys overview and returns the row of the scenario's MCP server key.
func (u *Steps) overviewMCPKeyRow(ctx context.Context) (playwright.Page, playwright.Locator, error) {
	keyID, err := contextString(ctx, keyMCPKeyID)
	if err != nil {
		return nil, nil, err
	}
	if err := u.openPortalPage(ctx, "/api-keys"); err != nil {
		return nil, nil, err
	}
	page, err := u.page(ctx)
	if err != nil {
		return nil, nil, err
	}
	row := page.Locator(fmt.Sprintf(`#api-keys-overview-table tr[data-key-handle=%q]`, keyID))
	if err := u.expect.Locator(row).ToHaveCount(1); err != nil {
		return nil, nil, fmt.Errorf("waiting for the MCP server key on the Keys overview: %w", err)
	}
	return page, row, nil
}

func (u *Steps) regenerateMCPKey(ctx context.Context) error {
	old, err := contextString(ctx, keyMCPKeySecret)
	if err != nil {
		return err
	}
	keyID, err := contextString(ctx, keyMCPKeyID)
	if err != nil {
		return err
	}
	page, row, err := u.overviewMCPKeyRow(ctx)
	if err != nil {
		return err
	}
	expires := time.Now().Add(30 * 24 * time.Hour).Format("2006-01-02T15:04")
	if err := wizardAll(
		func() error { return row.Locator(".ak-row-regen").Click() },
		u.wizardVisible(page, "#regenerateApiKeyModal"),
		u.wizardHasValue(page, "#regenerate-api-key-name", keyID),
		wizardFill(page, "#regenerate-api-key-expires", expires),
		wizardClick(page, "#btn-submit-regenerate-api-key"),
		u.wizardVisible(page, "#showApiKeySecretModal"),
	); err != nil {
		return err
	}
	secret, err := page.Locator("#api-key-secret-value").TextContent()
	if err != nil {
		return err
	}
	if secret = strings.TrimSpace(secret); secret == "" || secret == old {
		return fmt.Errorf("regenerating did not show a new key")
	}
	if err := u.copyAndCheck(page, page.Locator("#btn-copy-api-key-secret"), "copy-btn--copied", secret); err != nil {
		return fmt.Errorf("copying the new key: %w", err)
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ak-secret-done").Click() },
		playwright.PageExpectNavigationOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded}); err != nil {
		return fmt.Errorf("closing the secret dialog: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#api-key-secret-value")).Not().ToBeVisible(); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyMCPKeyExpiresAt, expires); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyMCPKeySecret, secret)
}

func (u *Steps) overviewListsMCPKey(ctx context.Context) error {
	mcp, err := keyedMCP(ctx)
	if err != nil {
		return err
	}
	_, row, err := u.overviewMCPKeyRow(ctx)
	if err != nil {
		return err
	}
	// The page routes a key to the MCP server key endpoints by this type, compared case-insensitively.
	if err := u.expect.Locator(row).ToHaveAttribute("data-api-type", regexp.MustCompile(`(?i)^mcp$`)); err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToContainText(mcp.Name); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ak-expires")).Not().ToHaveText("Never"); err != nil {
		return fmt.Errorf("the regenerated key should carry its expiry: %w", err)
	}
	if err := u.expect.Locator(row.Locator(".ak-app-name")).ToHaveCount(0); err != nil {
		return err
	}
	return u.expect.Locator(row.Locator(".ak-app-btn--empty")).ToBeVisible()
}

// setMCPKeyApplication chooses value in the MCP server key's application dialog and saves it.
func (u *Steps) setMCPKeyApplication(ctx context.Context, value string) (playwright.Locator, error) {
	page, row, err := u.overviewMCPKeyRow(ctx)
	if err != nil {
		return nil, err
	}
	if err := row.Locator(".ak-row-app").Click(); err != nil {
		return nil, fmt.Errorf("opening the application dialog: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ak-app-modal")).ToBeVisible(); err != nil {
		return nil, err
	}
	if value != "" {
		option := page.Locator(fmt.Sprintf(`#ak-app-select option[value=%q]`, value))
		if err := u.expect.Locator(option).ToHaveCount(1); err != nil {
			return nil, fmt.Errorf("waiting for the application to be offered: %w", err)
		}
	}
	if _, err := page.Locator("#ak-app-select").SelectOption(playwright.SelectOptionValues{Values: &[]string{value}}); err != nil {
		return nil, fmt.Errorf("choosing the application: %w", err)
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#btn-submit-app-association").Click() },
		playwright.PageExpectNavigationOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded}); err != nil {
		return nil, fmt.Errorf("saving the application: %w", err)
	}
	_, row, err = u.overviewMCPKeyRow(ctx)
	return row, err
}

func (u *Steps) linkMCPKey(ctx context.Context) error {
	appID, err := contextString(ctx, keyAPIPortalApplication)
	if err != nil {
		return err
	}
	appName, err := contextString(ctx, keyAPIPortalApplicationName)
	if err != nil {
		return err
	}
	row, err := u.setMCPKeyApplication(ctx, appID)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToHaveAttribute("data-app-id", appID); err != nil {
		return err
	}
	return u.expect.Locator(row.Locator(".ak-app-name")).ToHaveText(appName)
}

func (u *Steps) unlinkMCPKey(ctx context.Context) error {
	row, err := u.setMCPKeyApplication(ctx, "")
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row).ToHaveAttribute("data-app-id", ""); err != nil {
		return err
	}
	return u.expect.Locator(row.Locator(".ak-app-btn--empty")).ToBeVisible()
}

func (u *Steps) revokeMCPKey(ctx context.Context) error {
	mcp, err := keyedMCP(ctx)
	if err != nil {
		return err
	}
	keyID, err := contextString(ctx, keyMCPKeyID)
	if err != nil {
		return err
	}
	page, row, err := u.overviewMCPKeyRow(ctx)
	if err != nil {
		return err
	}
	if err := row.Locator(".ak-row-revoke").Click(); err != nil {
		return fmt.Errorf("revoking the key: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#ak-revoke-name")).ToHaveText(keyID); err != nil {
		return err
	}
	if _, err := page.ExpectNavigation(func() error { return page.Locator("#ak-revoke-confirm").Click() },
		playwright.PageExpectNavigationOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded}); err != nil {
		return fmt.Errorf("confirming the revoke: %w", err)
	}
	_, row, err = u.overviewMCPKeyRow(ctx)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ak-status")).Not().ToContainText("active"); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ak-row-regen")).ToBeDisabled(); err != nil {
		return err
	}
	if err := u.expect.Locator(row.Locator(".ak-row-revoke")).ToBeDisabled(); err != nil {
		return err
	}
	registry, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	registry.Deregister(KindAPIPortalMCPKey, mcp.ID+"/"+keyID)
	return nil
}
