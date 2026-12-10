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
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/retry"
)

// portalReportWait bounds how long a portal read is repeated until it reports what a change made,
// and portalReportInterval is how often it is repeated.
var portalReportWait, portalReportInterval = time.Minute, 2 * time.Second

// registerPortalArtifactSteps binds the steps that create and update a portal API from an
// artifact ZIP: its metadata (api.yaml) and its definition in one upload.
func (s *Steps) registerPortalArtifactSteps(sc stepRegistrar) {
	sc.Step(`^the (portal administrator|consumer) (POST|PUT)s artifact "([^"]*)" to "([^"]*)" on the managed API Portal$`,
		s.uploadPortalArtifact)
	sc.Step(`^the (portal administrator|consumer) sends a "GET" request to "([^"]*)" on the managed API Portal until it reports:$`,
		s.readPortalUntilReported)
}

// uploadPortalArtifact uploads an artifact variant, built for the scenario's "apiId", to a path of
// the portal's REST API as the actor, and publishes the answer. A POST registers the artifact's API
// for the portal administrator to delete before the call, keeps it when the portal answers that it
// exists, and drops it when the portal refuses the upload otherwise.
func (s *Steps) uploadPortalArtifact(ctx context.Context, actor, method, kind, path string) error {
	apiID, err := requiredValue(ctx, "apiId")
	if err != nil {
		return fmt.Errorf("an artifact is built for the scenario's apiId: %w", err)
	}
	labelID := ""
	// Matched as portalArtifactZip matches it, so every spelling of the kind attaches its label.
	if strings.ToLower(strings.TrimSpace(kind)) == "valid-with-label" {
		if labelID, err = requiredValue(ctx, "labelId"); err != nil {
			return err
		}
	}
	archive, err := portalArtifactZip(kind, apiID, labelID)
	if err != nil {
		return err
	}
	body, contentType, err := portalArtifactMultipart(archive)
	if err != nil {
		return err
	}
	if path, err = expandCloudValue(ctx, path); err != nil {
		return err
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	var resource cleanup.Resource
	// added says this upload registered the API, so a refusal takes back only that registration and
	// never the one of an API an earlier step created.
	added := false
	if method == http.MethodPost {
		resource = cleanup.Resource{Kind: kindPortalAdminResource, ID: "/apis/" + apiID, Actor: portalAdminActor,
			Description: "portal api " + apiID}
		added = !resourcePending(ctx, resource)
		if err := registerConsumerResource(ctx, resource); err != nil {
			return fmt.Errorf("registering %s for cleanup: %w", resource.Description, err)
		}
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRawRequest(ctx, method, path, body, contentType)
	if err != nil {
		return err
	}
	if method == http.MethodPost {
		// A conflict says the API exists, which may be one the scenario created before.
		if refusedCreate(resp) && resp.StatusCode != http.StatusConflict {
			if added {
				deregister(ctx, kindPortalAdminResource, resource.ID)
			}
		} else if created := createdPortalAPIID(resp.Body); created != "" && created != apiID {
			if err := registerConsumerResource(ctx, cleanup.Resource{Kind: kindPortalAdminResource, ID: "/apis/" + created,
				Actor: portalAdminActor, Description: "portal api " + created}); err != nil {
				return errors.Join(err, s.publishPortalAnswer(ctx, resp))
			}
		}
	}
	return s.publishPortalAnswer(ctx, resp)
}

// readPortalUntilReported reads a path of the portal's REST API as the actor until the answer
// reports the table's fields, for a change the portal applies after it answers.
func (s *Steps) readPortalUntilReported(ctx context.Context, actor, path string, table *godog.Table) error {
	var last error
	_, err := retry.Until(ctx, retry.Options{Timeout: portalReportWait, Interval: portalReportInterval},
		func(ctx context.Context) (bool, error) {
			if _, err := s.portalActorCall(ctx, actor, http.MethodGet, path, nil); err != nil {
				return false, err
			}
			last = s.assertResponseReports(ctx, table)
			return last == nil, nil
		}, func(reported bool) bool { return reported })
	switch {
	case err != nil && last != nil:
		// What stopped the polling comes first; the mismatch before it is context.
		return errors.Join(err, fmt.Errorf("the answer before it: %w", last))
	case err != nil:
		return err
	case last != nil:
		return fmt.Errorf("after %s: %w", portalReportWait, last)
	}
	return nil
}

// portalArtifactMultipart is an artifact upload's body: the ZIP as the "artifact" file.
func portalArtifactMultipart(archive []byte) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="artifact"; filename="artifact.zip"`)
	header.Set("Content-Type", "application/zip")
	part, err := writer.CreatePart(header)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(archive); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

// portalArtifactZip builds the artifact archive of a named variant for an API, as the on-premises
// suite's artifactZip does, including the malformed ones the portal must refuse.
func portalArtifactZip(kind, apiID, labelID string) ([]byte, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if apiID == "" {
		return nil, errors.New("an artifact needs the API's id")
	}
	if kind == "not-a-zip" {
		// Named artifact.zip by the upload, but not a ZIP archive.
		return []byte("this upload is not a ZIP archive"), nil
	}
	labels := ""
	switch kind {
	case "labels-empty", "labels-update-empty":
		labels = "  labels: []\n"
	case "valid-with-label":
		labels = fmt.Sprintf("  labels: [%s]\n", labelID)
	}
	description := "artifact upload fixture"
	if kind == "stable-update" {
		description = "artifact upload updated"
	}
	apiType, status := "REST", "PUBLISHED"
	switch kind {
	case "mcp-type":
		apiType = "MCP"
	case "invalid-status":
		status = "BOGUS"
	}
	metadata := fmt.Sprintf(`metadata:
  name: %s
spec:
  displayName: "Artifact API %s"
  version: "v1.0"
  description: "%s"
  type: %s
  status: %s
%s
  endpoints:
    sandboxUrl: https://sandbox.example.invalid/%s
    productionUrl: https://backend.example.invalid/%s
`, apiID, apiID, description, apiType, status, labels, apiID, apiID)
	definition := `{"openapi":"3.0.3","info":{"title":"artifact","version":"1"},"paths":{}}`
	type entry struct{ name, content string }
	valid := []entry{{"api.yaml", metadata}, {"definition.json", definition}}
	var entries []entry
	switch kind {
	case "valid", "valid-with-label", "stable-create", "stable-update", "labels-empty", "labels-update-empty", "mcp-type", "invalid-status":
		entries = valid
	case "missing-metadata":
		entries = []entry{{"definition.json", definition}}
	case "missing-definition":
		entries = []entry{{"api.yaml", metadata}}
	case "zip-slip":
		entries = append(valid, entry{"../outside.txt", "x"})
	case "too-many-entries":
		entries = valid
		for i := range 520 {
			entries = append(entries, entry{fmt.Sprintf("filler/%03d.txt", i), "x"})
		}
	case "oversized":
		entries = []entry{{"large.bin", strings.Repeat("A", 11*1024*1024)}}
	case "absolute-path":
		entries = append(valid, entry{"/tmp/apip-absolute-entry.txt", "x"})
	default:
		return nil, fmt.Errorf("unknown artifact variant %q", kind)
	}
	var out bytes.Buffer
	archive := zip.NewWriter(&out)
	for _, item := range entries {
		file, err := archive.CreateHeader(&zip.FileHeader{Name: item.name, Method: zip.Store})
		if err != nil {
			return nil, err
		}
		if _, err := file.Write([]byte(item.content)); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
