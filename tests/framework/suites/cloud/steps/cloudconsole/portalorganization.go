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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/cucumber/godog"
	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
)

// kindPortalOrganization puts a portal organization's settings back after a scenario changed them.
// A managed portal keeps its organization under its own portal_id, so only the suite's portal is
// touched. Its ID is a portalOrganizationRestore in JSON.
var kindPortalOrganization = cleanup.Kind{Name: "portal-organization-settings", Order: 90}

// portalOrganizationRestore is the content of a kindPortalOrganization record: the organization and
// the settings it had.
type portalOrganizationRestore struct {
	Org      string         `json:"org"`
	Settings map[string]any `json:"settings"`
}

// registerPortalOrganizationSteps binds the steps that change the portal's organization.
func (s *Steps) registerPortalOrganizationSteps(sc stepRegistrar) {
	sc.Step(`^the managed API Portal's organization "([^"]*)" is restored to its current settings after the scenario$`,
		s.restorePortalOrganizationAfterScenario)
	sc.Step(`^the (portal administrator|consumer) updates the organization "([^"]*)" with an Organization YAML on the managed API Portal with:$`,
		s.uploadOrganizationYAML)
}

// restorePortalOrganizationAfterScenario records the organization's current settings, read as the
// portal administrator, for the cleanup to put back when the scenario ends. Only the first record
// of a scenario is kept: a later one would hold settings the scenario has since changed.
func (s *Steps) restorePortalOrganizationAfterScenario(ctx context.Context, org string) error {
	org, err := expandCloudValue(ctx, org)
	if err != nil {
		return err
	}
	org = strings.TrimSpace(org)
	if org == "" || strings.Contains(org, "/") {
		return fmt.Errorf("an organization is named by its handle, got %q", org)
	}
	registry, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	for _, pending := range registry.Pending() {
		var held portalOrganizationRestore
		if pending.Kind.Name == kindPortalOrganization.Name && json.Unmarshal([]byte(pending.ID), &held) == nil && held.Org == org {
			return nil
		}
	}
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	resp, err := browser.apiRequest(ctx, http.MethodGet, organizationPath(org), nil)
	if err != nil {
		return fmt.Errorf("reading the portal organization %q before changing it: %w", org, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("reading the portal organization %q before changing it: %w", org, answerError(resp))
	}
	var current map[string]any
	if err := json.Unmarshal(resp.Body, &current); err != nil {
		return fmt.Errorf("decoding the portal organization %q: %w", org, err)
	}
	record, err := json.Marshal(portalOrganizationRestore{Org: org, Settings: organizationRestoreSettings(current)})
	if err != nil {
		return err
	}
	return cleanup.Register(ctx, cleanup.Resource{
		Kind: kindPortalOrganization, ID: string(record), Actor: portalAdminActor,
		Description: "settings of portal organization " + org,
	})
}

// organizationRestoreSettings picks what an organization update takes back out of its answer: its
// identity, its owner's contacts and its configuration, as the on-premises suite restores them.
func organizationRestoreSettings(org map[string]any) map[string]any {
	// The portal writes every one of these fields on an update, an absent one as NULL, so an empty
	// string is kept as it is: dropping it would change the setting instead of restoring it. A field
	// the answer had as null stays absent, which the portal writes back as NULL.
	settings := map[string]any{}
	for _, field := range []string{"id", "idpRefId", "displayName", "cpRefId", "businessOwner", "businessOwnerContact", "businessOwnerEmail"} {
		if value, ok := org[field].(string); ok {
			settings[field] = value
		}
	}
	// The configuration is written only when it is sent, so a null one is sent as null to put it back.
	if configuration, present := org["configuration"]; present {
		if _, object := configuration.(map[string]any); object || configuration == nil {
			settings["configuration"] = configuration
		}
	}
	return settings
}

// portalOrganizationDeleter is the cleanup handler of kindPortalOrganization: it puts the recorded
// settings back as the portal administrator, signing in again when the scenario's session is gone
// or has ended. The organization is shared, so its name is read first: a name that is neither the
// recorded one nor a synthetic one the scenario wrote was set by someone else since, and the restore
// is refused and reported rather than written over that change.
func portalOrganizationDeleter(signIn func(ctx context.Context) (*portalBrowser, error)) cleanup.Deleter {
	return func(ctx context.Context, resource cleanup.Resource) error {
		var record portalOrganizationRestore
		if err := json.Unmarshal([]byte(resource.ID), &record); err != nil {
			return fmt.Errorf("reading the organization settings to restore: %w", err)
		}
		// The session signs the administrator in again when the scenario's session has ended.
		session := &adminCleanupSession{signIn: signIn}
		if original, _ := record.Settings["displayName"].(string); original != "" {
			resp, err := session.call(ctx, http.MethodGet, organizationPath(record.Org), nil)
			if err != nil {
				return err
			}
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("reading organization %q before restoring it: %w", record.Org, answerError(resp))
			}
			var current struct {
				DisplayName string `json:"displayName"`
			}
			if err := json.Unmarshal(resp.Body, &current); err != nil {
				return fmt.Errorf("decoding organization %q before restoring it: %w", record.Org, err)
			}
			if current.DisplayName != original && !strings.HasPrefix(current.DisplayName, syntheticListingPrefix) {
				return fmt.Errorf("organization %q was renamed to %q after the scenario, so its settings are not put back over that change",
					record.Org, current.DisplayName)
			}
		}
		resp, err := session.call(ctx, http.MethodPut, organizationPath(record.Org), record.Settings)
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("restoring organization %q: %w", record.Org, answerError(resp))
		}
		return nil
	}
}

func organizationPath(org string) string { return "/organizations/" + url.PathEscape(org) }

// uploadOrganizationYAML PUTs an Organization YAML file to the organization as the actor and
// publishes the answer. The table builds the document as the on-premises suite's organization
// template does: "name" is its metadata.name, "displayName" its spec.displayName, "kind" replaces
// Organization, "spec" replaces the whole spec, and "spec.<field>" sets one field of it. A value
// that reads as JSON is sent as that JSON.
func (s *Steps) uploadOrganizationYAML(ctx context.Context, actor, org string, table *godog.Table) error {
	org, err := expandCloudValue(ctx, org)
	if err != nil {
		return err
	}
	values, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	document, err := organizationDocument(values)
	if err != nil {
		return err
	}
	body, contentType, err := organizationMultipart(document)
	if err != nil {
		return err
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRawRequest(ctx, http.MethodPut, organizationPath(strings.TrimSpace(org)), body, contentType)
	if err != nil {
		return err
	}
	return s.publishPortalAnswer(ctx, resp)
}

// organizationDocument builds an Organization YAML document from a table's values.
func organizationDocument(values map[string]any) ([]byte, error) {
	kind := any("Organization")
	if value, ok := values["kind"]; ok {
		kind = value
	}
	spec := map[string]any{}
	if value, ok := values["displayName"]; ok {
		spec["displayName"] = value
	}
	var wholeSpec any
	for key, value := range values {
		switch {
		case key == "spec":
			wholeSpec = value
		case strings.HasPrefix(key, "spec."):
			spec[strings.TrimPrefix(key, "spec.")] = value
		case key == "kind", key == "name", key == "displayName":
		default:
			return nil, fmt.Errorf("an Organization YAML takes kind, name, displayName, spec and spec.<field>, not %q", key)
		}
	}
	document := map[string]any{
		"apiVersion": "api-portal.api-platform.wso2.com/v1",
		"kind":       kind,
		"metadata":   map[string]any{"name": values["name"]},
		"spec":       spec,
	}
	if wholeSpec != nil {
		document["spec"] = wholeSpec
	}
	return yaml.Marshal(document)
}

// organizationMultipart is an organization update's body: the document as the file of the
// "organization" field.
func organizationMultipart(document []byte) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="organization"; filename="api-portal-organization.yaml"`)
	header.Set("Content-Type", "application/yaml")
	part, err := writer.CreatePart(header)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(document); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}
