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

// KindAPIPortalAccessKey identifies a Portal Access Key an administrator created.
var KindAPIPortalAccessKey = cleanup.Kind{Name: "api-portal-access-key", Order: 32}

// KindAPIPortalAccessKeyByName identifies a Portal Access Key by its display name, for the moment
// between the click that creates it and the portal's answer with its id.
var KindAPIPortalAccessKeyByName = cleanup.Kind{Name: "api-portal-access-key-by-name", Order: 32}

const (
	accessKeysPanel = "cfg-access-keys"
	accessKeysPath  = "/portal-access-keys"
	// accessKeysPerOrganization is the most Portal Access Keys an organization can have.
	accessKeysPerOrganization = 10

	keyAccessKey       = "uiAPIPortalAccessKey"
	keyAccessKeyName   = "uiAPIPortalAccessKeyName"
	keyAccessKeyFirst  = "uiAPIPortalAccessKeyFirst"
	keyAccessKeySecond = "uiAPIPortalAccessKeySecond"
	// The ids of those two keys: two keys may end in the same four characters.
	keyAccessKeyFirstID  = "uiAPIPortalAccessKeyFirstID"
	keyAccessKeySecondID = "uiAPIPortalAccessKeySecondID"
)

// rawAccessKey is the form of a key the portal shows once.
var rawAccessKey = regexp.MustCompile(`^[0-9a-f]{64}$`)

// registerAccessKeySteps wires the Portal Access Key journey steps.
func (u *Steps) registerAccessKeySteps(sc *godog.ScenarioContext) {
	sc.Step(`^the administrator creates a Portal Access Key, whose key is shown once and can be copied$`, u.createAccessKey)
	sc.Step(`^the only key of the Portal Access Key cannot be removed$`, u.onlyAccessKeyStays)
	sc.Step(`^the administrator rotates the Portal Access Key, and the old and the new key both work$`, u.rotateAccessKey)
	sc.Step(`^the administrator removes the old key, and only the new key works$`, u.removeOldAccessKey)
	sc.Step(`^the administrator deletes the Portal Access Key, and its key stops working$`, u.deleteAccessKey)
	sc.Step(`^the organization has the most Portal Access Keys it can have$`, u.fillAccessKeys)
	sc.Step(`^Create key is off and says the limit is reached$`, u.createAccessKeyIsOff)
	sc.Step(`^after the administrator deletes one, Create key is on again$`, u.createAccessKeyIsOnAfterDelete)
}

// accessKeyRow finds a Portal Access Key's row by its id.
func accessKeyRow(page playwright.Page, id string) playwright.Locator {
	return page.Locator("#cfg-access-key-row-" + id)
}

// accessKeyCell finds the dialog's row of a key by its id. The row shows only the key's last four
// characters, which two keys may share.
func accessKeyCell(page playwright.Page, keyID string) playwright.Locator {
	return page.Locator(fmt.Sprintf(`#cfg-access-key-detail-keys tr[data-key-id=%q]`, keyID))
}

// issuedKey returns the id of the Portal Access Key and of the key a create or rotate response
// names.
func issuedKey(response playwright.Response) (string, string, error) {
	body, err := response.Body()
	if err != nil {
		return "", "", fmt.Errorf("reading the %s response: %w", response.Request().Method(), err)
	}
	id, err := createdID(body, "id")
	if err != nil {
		return "", "", err
	}
	keyID, err := createdID(body, "keyId")
	return id, keyID, err
}

// reloads runs a click that makes the page reload, and waits for the new page.
func reloads(page playwright.Page, selector string) error {
	if _, err := page.ExpectNavigation(func() error { return page.Locator(selector).Click() },
		playwright.PageExpectNavigationOptions{WaitUntil: playwright.WaitUntilStateDomcontentloaded}); err != nil {
		return fmt.Errorf("clicking %s: %w", selector, err)
	}
	return nil
}

// registerAccessKeyByName registers a Portal Access Key by its display name before the request that
// creates it, so it is cleaned up even if its id never arrives. forgetName drops that record once
// the key is registered by id, or the portal made no key.
func (u *Steps) registerAccessKeyByName(ctx context.Context, name string) (forgetName func() error, err error) {
	if err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalAccessKeyByName, ID: name, Actor: u.topo.Admin.Username}); err != nil {
		return nil, fmt.Errorf("registering Portal Access Key %q for cleanup: %w", name, err)
	}
	return func() error {
		registry, err := cleanup.Of(ctx)
		if err != nil {
			return err
		}
		registry.Deregister(KindAPIPortalAccessKeyByName, name)
		return nil
	}, nil
}

// registerAccessKey registers a Portal Access Key for deletion at cleanup. If it cannot, it deletes
// the key through the administrator's session and returns both errors.
func (u *Steps) registerAccessKey(ctx context.Context, page playwright.Page, id string) error {
	err := cleanup.Register(ctx, cleanup.Resource{Kind: KindAPIPortalAccessKey, ID: id, Actor: u.topo.Admin.Username})
	if err == nil {
		return nil
	}
	err = fmt.Errorf("registering Portal Access Key %q for cleanup: %w", id, err)
	status, _, deleteErr := u.portalCall(page, http.MethodDelete, accessKeysPath+"/"+url.PathEscape(id), nil)
	if deleteErr == nil && status >= http.StatusBadRequest {
		deleteErr = fmt.Errorf("deleting Portal Access Key %q: status %d", id, status)
	}
	return errors.Join(err, deleteErr)
}

// expectAccessKeyStatus calls the portal as a control plane does, with only the raw key, and checks
// its answer. The browser's session is left out, so nothing but the key can authorize the call.
func (u *Steps) expectAccessKeyStatus(page playwright.Page, raw string, want int) error {
	result, err := page.Evaluate(`async (key) => (await fetch('/api-portal/api/v0.9/apis?limit=1', {
        credentials: 'omit', headers: { Authorization: 'SharedKey ' + key },
    })).status`, raw)
	if err != nil {
		return fmt.Errorf("calling the portal with a Portal Access Key: %w", err)
	}
	if got := fmt.Sprint(result); got != fmt.Sprint(want) {
		return fmt.Errorf("the portal answered %s to a Portal Access Key, want %d", got, want)
	}
	return nil
}

// shownKey reads the raw key a dialog shows.
func shownKey(page playwright.Page, selector string) (string, error) {
	raw, err := page.Locator(selector).InputValue()
	if err != nil {
		return "", err
	}
	if !rawAccessKey.MatchString(raw) {
		return "", fmt.Errorf("%s does not show a 64-character key", selector)
	}
	return raw, nil
}

// copyKey clicks a Copy button, checks that it says the key was copied, and that the clipboard
// holds the key the dialog shows.
func (u *Steps) copyKey(page playwright.Page, selector, raw string) error {
	if err := page.Context().GrantPermissions([]string{"clipboard-read", "clipboard-write"}); err != nil {
		return fmt.Errorf("allowing the clipboard: %w", err)
	}
	button := page.Locator(selector)
	if err := button.Click(); err != nil {
		return fmt.Errorf("copying the key: %w", err)
	}
	if err := u.expect.Locator(button).ToContainText("Copied"); err != nil {
		return err
	}
	copied, err := page.Evaluate(`() => navigator.clipboard.readText()`)
	if err != nil {
		return fmt.Errorf("reading the clipboard: %w", err)
	}
	// The key is a secret: a mismatch is reported without it.
	if copied != raw {
		return errors.New("the clipboard does not hold the key the dialog shows")
	}
	return nil
}

// createAccessKey creates a Portal Access Key in the panel, copies its key, and checks that the key
// works and that the reloaded page no longer holds it.
func (u *Steps) createAccessKey(ctx context.Context) error {
	page, err := u.openSettingsPanel(ctx, accessKeysPanel)
	if err != nil {
		return err
	}
	suffix, err := unique.Unique(ctx, "access-key")
	if err != nil {
		return err
	}
	name := "IT Access Key " + suffix
	if err := wizardAll(
		wizardClick(page, "#cfg-add-access-key-btn"),
		func() error { return u.expect.Locator(page.Locator("#cfg-access-key-modal-save")).ToBeDisabled() },
		wizardFill(page, "#access-key-name", name),
	); err != nil {
		return err
	}
	// Registered by name before the click, and by id once the portal has answered.
	forgetName, err := u.registerAccessKeyByName(ctx, name)
	if err != nil {
		return err
	}
	response, err := awaitCreate(page, http.MethodPost, portalPath(accessKeysPath),
		func() error { return page.Locator("#cfg-access-key-modal-save").Click() })
	if err != nil {
		return err
	}
	id, keyID, err := issuedKey(response)
	if err != nil {
		return err
	}
	if err := u.registerAccessKey(ctx, page, id); err != nil {
		return err
	}
	if err := forgetName(); err != nil {
		return err
	}

	if err := u.expect.Locator(page.Locator("#access-key-created-name")).ToHaveText(name); err != nil {
		return err
	}
	raw, err := shownKey(page, "#access-key-value")
	if err != nil {
		return err
	}
	if err := u.copyKey(page, "#cfg-access-key-copy", raw); err != nil {
		return err
	}
	if err := u.expectAccessKeyStatus(page, raw, http.StatusOK); err != nil {
		return err
	}
	if err := reloads(page, "#cfg-access-key-created-done"); err != nil {
		return err
	}
	if err := u.expect.Locator(accessKeyRow(page, id)).ToContainText(name); err != nil {
		return err
	}
	if err := keyIsNotInPage(page, raw); err != nil {
		return err
	}
	for key, value := range map[string]string{keyAccessKey: id, keyAccessKeyName: name, keyAccessKeyFirst: raw, keyAccessKeyFirstID: keyID} {
		if err := tcontext.Set(ctx, key, value); err != nil {
			return err
		}
	}
	return nil
}

// keyIsNotInPage checks that neither the page's markup nor its key fields hold the raw key.
func keyIsNotInPage(page playwright.Page, raw string) error {
	held, err := page.Evaluate(`(key) => document.documentElement.outerHTML.includes(key)
        || [...document.querySelectorAll('input')].some((input) => input.value.includes(key))`, raw)
	if err != nil {
		return err
	}
	if held != false {
		return errors.New("the page still holds a key that is shown once")
	}
	return nil
}

// openAccessKey opens the dialog of the journey's Portal Access Key.
func (u *Steps) openAccessKey(ctx context.Context) (playwright.Page, error) {
	id, err := contextString(ctx, keyAccessKey)
	if err != nil {
		return nil, err
	}
	name, err := contextString(ctx, keyAccessKeyName)
	if err != nil {
		return nil, err
	}
	page, err := u.openSettingsPanel(ctx, accessKeysPanel)
	if err != nil {
		return nil, err
	}
	if err := accessKeyRow(page, id).Locator(".cfg-access-key-open-btn").Click(); err != nil {
		return nil, fmt.Errorf("opening the Portal Access Key: %w", err)
	}
	return page, u.expect.Locator(page.Locator("#cfg-access-key-detail-title")).ToHaveText(name)
}

// onlyAccessKeyStays checks that the dialog lists the one key with its Remove button off.
func (u *Steps) onlyAccessKeyStays(ctx context.Context) error {
	firstID, err := contextString(ctx, keyAccessKeyFirstID)
	if err != nil {
		return err
	}
	page, err := u.openAccessKey(ctx)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-key-detail-keys tr")).ToHaveCount(1); err != nil {
		return err
	}
	return u.expect.Locator(accessKeyCell(page, firstID).Locator("button")).ToBeDisabled()
}

// rotateAccessKey rotates the key in its dialog. The new key is shown until the dialog is closed,
// and a click outside the dialog does not close it.
func (u *Steps) rotateAccessKey(ctx context.Context) error {
	first, err := contextString(ctx, keyAccessKeyFirst)
	if err != nil {
		return err
	}
	firstID, err := contextString(ctx, keyAccessKeyFirstID)
	if err != nil {
		return err
	}
	id, err := contextString(ctx, keyAccessKey)
	if err != nil {
		return err
	}
	page, err := u.openAccessKey(ctx)
	if err != nil {
		return err
	}
	response, err := awaitCreate(page, http.MethodPost, portalPath(accessKeysPath+"/"+regexp.QuoteMeta(id)+"/rotate"),
		func() error { return page.Locator("#cfg-access-key-detail-rotate").Click() })
	if err != nil {
		return fmt.Errorf("rotating the Portal Access Key: %w", err)
	}
	_, secondID, err := issuedKey(response)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-key-detail-issued")).ToBeVisible(); err != nil {
		return err
	}
	second, err := shownKey(page, "#access-key-rotated-value")
	if err != nil {
		return err
	}
	if second == first {
		return errors.New("rotating the Portal Access Key showed the old key")
	}
	if err := u.copyKey(page, "#cfg-access-key-rotated-copy", second); err != nil {
		return err
	}
	// The bottom left corner of the backdrop: the page's header covers the top.
	backdrop, err := page.Locator("#cfg-access-key-detail-modal").BoundingBox()
	if err != nil {
		return err
	}
	if err := page.Mouse().Click(backdrop.X+5, backdrop.Y+backdrop.Height-5); err != nil {
		return fmt.Errorf("clicking outside the dialog: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#access-key-rotated-value")).ToHaveValue(second); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-key-detail-keys tr")).ToHaveCount(2); err != nil {
		return err
	}
	for raw, keyID := range map[string]string{first: firstID, second: secondID} {
		if err := u.expect.Locator(accessKeyCell(page, keyID)).ToHaveCount(1); err != nil {
			return err
		}
		if err := u.expectAccessKeyStatus(page, raw, http.StatusOK); err != nil {
			return err
		}
	}
	if err := page.Locator("#cfg-access-key-detail-done").Click(); err != nil {
		return fmt.Errorf("closing the dialog: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-key-detail-modal")).ToBeHidden(); err != nil {
		return err
	}
	if err := keyIsNotInPage(page, second); err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyAccessKeySecondID, secondID); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyAccessKeySecond, second)
}

// removeOldAccessKey removes the first key from the dialog, which stays open on the key left.
func (u *Steps) removeOldAccessKey(ctx context.Context) error {
	first, err := contextString(ctx, keyAccessKeyFirst)
	if err != nil {
		return err
	}
	second, err := contextString(ctx, keyAccessKeySecond)
	if err != nil {
		return err
	}
	firstID, err := contextString(ctx, keyAccessKeyFirstID)
	if err != nil {
		return err
	}
	secondID, err := contextString(ctx, keyAccessKeySecondID)
	if err != nil {
		return err
	}
	page, err := u.openAccessKey(ctx)
	if err != nil {
		return err
	}
	if err := accessKeyCell(page, firstID).Locator("button").Click(); err != nil {
		return fmt.Errorf("removing the old key: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#cfg-rem-access-key-hint-txt")).ToHaveText("••••" + first[len(first)-4:]); err != nil {
		return err
	}
	if err := page.Locator("#cfg-rem-access-key-confirm").Click(); err != nil {
		return fmt.Errorf("confirming the removal: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-key-detail-keys tr")).ToHaveCount(1); err != nil {
		return err
	}
	if err := u.expect.Locator(accessKeyCell(page, secondID)).ToHaveCount(1); err != nil {
		return err
	}
	if err := u.expectAccessKeyStatus(page, first, http.StatusUnauthorized); err != nil {
		return err
	}
	return u.expectAccessKeyStatus(page, second, http.StatusOK)
}

// deleteAccessKeyRow deletes a Portal Access Key from its row and checks it is gone from the list
// and the store.
func (u *Steps) deleteAccessKeyRow(ctx context.Context, id, name string) (playwright.Page, error) {
	page, err := u.openSettingsPanel(ctx, accessKeysPanel)
	if err != nil {
		return nil, err
	}
	if err := accessKeyRow(page, id).Locator(".cfg-access-key-delete-btn").Click(); err != nil {
		return nil, fmt.Errorf("deleting the Portal Access Key: %w", err)
	}
	if err := u.expect.Locator(page.Locator("#cfg-del-access-key-name-txt")).ToHaveText(name); err != nil {
		return nil, err
	}
	if err := reloads(page, "#cfg-del-access-key-confirm"); err != nil {
		return nil, err
	}
	if _, err := u.openSettingsPanel(ctx, accessKeysPanel); err != nil {
		return nil, err
	}
	if err := u.expect.Locator(accessKeyRow(page, id)).ToHaveCount(0); err != nil {
		return nil, err
	}
	status, _, err := u.portalCall(page, http.MethodGet, accessKeysPath+"/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusNotFound {
		return nil, fmt.Errorf("GET %s/%s = %d after the delete, want 404", accessKeysPath, id, status)
	}
	registry, err := cleanup.Of(ctx)
	if err != nil {
		return nil, err
	}
	registry.Deregister(KindAPIPortalAccessKey, id)
	return page, nil
}

// deleteAccessKey deletes the journey's Portal Access Key.
func (u *Steps) deleteAccessKey(ctx context.Context) error {
	id, err := contextString(ctx, keyAccessKey)
	if err != nil {
		return err
	}
	name, err := contextString(ctx, keyAccessKeyName)
	if err != nil {
		return err
	}
	second, err := contextString(ctx, keyAccessKeySecond)
	if err != nil {
		return err
	}
	page, err := u.deleteAccessKeyRow(ctx, id, name)
	if err != nil {
		return err
	}
	return u.expectAccessKeyStatus(page, second, http.StatusUnauthorized)
}

// fillAccessKeys creates Portal Access Keys through the administrator's session until the
// organization has the most it can have, and keeps the last for the journey.
func (u *Steps) fillAccessKeys(ctx context.Context) error {
	page, err := u.openSettingsPanel(ctx, accessKeysPanel)
	if err != nil {
		return err
	}
	existing, err := page.Locator("#cfg-access-keys-tbody .cfg-access-key-row").Count()
	if err != nil {
		return err
	}
	if existing >= accessKeysPerOrganization {
		return fmt.Errorf("the organization already has %d Portal Access Keys; the journey needs room for one", existing)
	}
	if err := u.expect.Locator(page.Locator("#cfg-add-access-key-btn")).ToBeEnabled(); err != nil {
		return err
	}
	suffix, err := unique.Unique(ctx, "access-key-limit")
	if err != nil {
		return err
	}
	for i := existing; i < accessKeysPerOrganization; i++ {
		name := fmt.Sprintf("IT Access Key %s %d", suffix, i)
		forgetName, err := u.registerAccessKeyByName(ctx, name)
		if err != nil {
			return err
		}
		status, body, err := u.portalCall(page, http.MethodPost, accessKeysPath, map[string]string{"displayName": name})
		if err != nil {
			return err
		}
		if status != http.StatusCreated {
			return fmt.Errorf("creating Portal Access Key %d of %d: status %d", i+1, accessKeysPerOrganization, status)
		}
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(body), &created); err != nil {
			return fmt.Errorf("decoding the created Portal Access Key: %w", err)
		}
		if err := u.registerAccessKey(ctx, page, created.ID); err != nil {
			return err
		}
		if err := forgetName(); err != nil {
			return err
		}
		if err := tcontext.Set(ctx, keyAccessKey, created.ID); err != nil {
			return err
		}
		if err := tcontext.Set(ctx, keyAccessKeyName, name); err != nil {
			return err
		}
	}
	return nil
}

// createAccessKeyIsOff checks that the panel offers no further key and says why, and that the
// portal refuses one too.
func (u *Steps) createAccessKeyIsOff(ctx context.Context) error {
	page, err := u.openSettingsPanel(ctx, accessKeysPanel)
	if err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-keys-tbody .cfg-access-key-row")).ToHaveCount(accessKeysPerOrganization); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-add-access-key-btn")).ToBeDisabled(); err != nil {
		return err
	}
	if err := u.expect.Locator(page.Locator("#cfg-access-keys .cfg-panel-desc")).ToContainText("has reached the limit"); err != nil {
		return err
	}
	suffix, err := unique.Unique(ctx, "access-key-past-limit")
	if err != nil {
		return err
	}
	name := "IT Access Key " + suffix
	forgetName, err := u.registerAccessKeyByName(ctx, name)
	if err != nil {
		return err
	}
	status, body, err := u.portalCall(page, http.MethodPost, accessKeysPath, map[string]string{"displayName": name})
	if err != nil {
		return err
	}
	if status == http.StatusCreated {
		id, idErr := createdID([]byte(body), "id")
		if idErr != nil {
			return errors.Join(errors.New("the portal created a Portal Access Key past the limit"), idErr)
		}
		regErr := u.registerAccessKey(ctx, page, id)
		if regErr == nil {
			regErr = forgetName()
		}
		return errors.Join(errors.New("the portal created a Portal Access Key past the limit"), regErr)
	}
	if err := forgetName(); err != nil {
		return err
	}
	if status != http.StatusConflict {
		return fmt.Errorf("creating a Portal Access Key past the limit: status %d, want 409", status)
	}
	return nil
}

// createAccessKeyIsOnAfterDelete deletes one Portal Access Key and checks that another can be created.
func (u *Steps) createAccessKeyIsOnAfterDelete(ctx context.Context) error {
	id, err := contextString(ctx, keyAccessKey)
	if err != nil {
		return err
	}
	name, err := contextString(ctx, keyAccessKeyName)
	if err != nil {
		return err
	}
	page, err := u.deleteAccessKeyRow(ctx, id, name)
	if err != nil {
		return err
	}
	return u.expect.Locator(page.Locator("#cfg-add-access-key-btn")).ToBeEnabled()
}
