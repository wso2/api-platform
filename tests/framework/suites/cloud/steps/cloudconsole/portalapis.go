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
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
)

const (
	// uploadNearLimitBytes and uploadOversizedBytes sit just under and just over the portal's default
	// upload limit (10 MiB), as the on-premises suite's fixtures do.
	uploadNearLimitBytes = 10<<20 - 256<<10
	uploadOversizedBytes = 10<<20 + 256<<10

	// portalAPIPublicEndpoint is the production endpoint of a portal API a scenario creates: a public
	// name that never resolves, so a call to it fails upstream.
	portalAPIPublicEndpoint = "https://backend.example.invalid"
	portalAPISandboxDefault = "https://sandbox.example.invalid"
	// keyPortalAPIProductionURL is the production endpoint of the portal API a scenario created on
	// the testbench backend.
	keyPortalAPIProductionURL = "portalAPIProductionURL"

	portalRESTDefinition = `{"openapi":"3.0.3","info":{"title":"Fixture API","version":"1.0.0"},` +
		`"paths":{"/ping":{"get":{"responses":{"200":{"description":"ok"}}}}}}`
)

// registerPortalAPISteps binds the steps for an API the portal administrator creates on the portal
// itself, beside the APIs the platform publishes to it.
func (s *Steps) registerPortalAPISteps(sc stepRegistrar) {
	sc.Step(`^the portal administrator creates the portal API "([^"]*)" with definition "([^"]*)"(?: and sandbox endpoint "([^"]*)")? on the managed API Portal$`,
		func(ctx context.Context, id, definition, sandbox string) error {
			return s.createPortalAPI(ctx, id, definition, sandbox, portalAPIPublicEndpoint)
		})
	sc.Step(`^the portal administrator creates the portal API "([^"]*)" with definition "([^"]*)", the testbench backend as its production endpoint and sandbox endpoint "([^"]*)" on the managed API Portal$`,
		s.createPortalAPIOnTestbench)
	sc.Step(`^the (portal administrator|consumer) (POST|PUT)s API content "([^"]*)" for the portal API "([^"]*)" on the managed API Portal$`,
		s.uploadPortalAPIContent)
	sc.Step(`^the consumer requests "([^"]*)" from the managed API Portal with header "([^"]*)" set to "([^"]*)"$`,
		s.consumerRequestsFromPortalWithHeader)
}

// createPortalAPIOnTestbench creates a portal API whose production endpoint is the testbench
// backend, which answers any path with the request it received, and keeps that endpoint as
// keyPortalAPIProductionURL for a call through the portal to name.
func (s *Steps) createPortalAPIOnTestbench(ctx context.Context, id, definition, sandbox string) error {
	backend, err := testbenchURL(backendEnv, defaultBackend)
	if err != nil {
		return err
	}
	if err := tcontext.Set(ctx, keyPortalAPIProductionURL, backend); err != nil {
		return err
	}
	return s.createPortalAPI(ctx, id, definition, sandbox, backend)
}

// createPortalAPI creates a REST API on the portal as the portal administrator, with the id and
// name given, the named definition and the given production and sandbox endpoints, and publishes
// the answer, which may be a refusal. The id is the scenario's, so the API is registered for
// cleanup before the call and dropped again when the portal refuses it.
func (s *Steps) createPortalAPI(ctx context.Context, id, definition, sandbox, production string) error {
	id, err := expandCloudValue(ctx, id)
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "/") {
		return fmt.Errorf("a portal API needs an id without a slash, got %q", id)
	}
	if sandbox, err = expandCloudValue(ctx, sandbox); err != nil {
		return err
	}
	if strings.TrimSpace(sandbox) == "" {
		sandbox = portalAPISandboxDefault
	}
	content, filename, contentType, err := portalDefinition(definition)
	if err != nil {
		return err
	}
	metadata, err := json.Marshal(map[string]any{
		"id": id, "name": id, "version": "v1.0", "type": "REST", "status": "PUBLISHED",
		"endPoints": map[string]string{"productionURL": production, "sandboxURL": sandbox},
	})
	if err != nil {
		return err
	}
	body, multipartType, err := portalAPIMultipart(metadata, content, filename, contentType)
	if err != nil {
		return err
	}
	browser, err := portalAdminBrowser(ctx)
	if err != nil {
		return err
	}
	resource := cleanup.Resource{Kind: kindPortalAdminResource, ID: "/apis/" + id, Actor: portalAdminActor,
		Description: "portal api " + id}
	if err := registerConsumerResource(ctx, resource); err != nil {
		return fmt.Errorf("registering %s for cleanup: %w", resource.Description, err)
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRawRequest(ctx, http.MethodPost, "/apis", body, multipartType)
	if err != nil {
		return err
	}
	if refusedCreate(resp) {
		deregister(ctx, kindPortalAdminResource, resource.ID)
	} else if created := createdPortalAPIID(resp.Body); created != "" && created != id {
		// An id the portal chose over the scenario's is registered too, so it is cleaned up.
		if err := registerConsumerResource(ctx, cleanup.Resource{Kind: kindPortalAdminResource, ID: "/apis/" + created,
			Actor: portalAdminActor, Description: "portal api " + created}); err != nil {
			return errors.Join(err, s.publishPortalAnswer(ctx, resp))
		}
	}
	return s.publishPortalAnswer(ctx, resp)
}

// createdPortalAPIID is the id a create answer names, or "" when it names none.
func createdPortalAPIID(body []byte) string {
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &created) != nil {
		return ""
	}
	return strings.TrimSpace(created.ID)
}

// portalAPIMultipart is the multipart body of an API create: its metadata and its definition file.
func portalAPIMultipart(metadata, definition []byte, filename, contentType string) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("metadata", string(metadata)); err != nil {
		return nil, "", err
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="definition"; filename=%q`, filename))
	header.Set("Content-Type", contentType)
	part, err := writer.CreatePart(header)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(definition); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

// portalDefinition returns a named API definition fixture, as the on-premises suite names them:
// "rest", and "rest near-limit" or "rest oversized", padded to just under or just over the upload
// limit.
func portalDefinition(kind string) ([]byte, string, string, error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "rest":
		return []byte(portalRESTDefinition), "definition.json", "application/json", nil
	case "rest near-limit":
		return paddedRESTDefinition(uploadNearLimitBytes)
	case "rest oversized":
		return paddedRESTDefinition(uploadOversizedBytes)
	default:
		return nil, "", "", fmt.Errorf("unknown portal API definition %q", kind)
	}
}

// paddedRESTDefinition is a REST definition of exactly size bytes, padded in its description.
func paddedRESTDefinition(size int) ([]byte, string, string, error) {
	const prefix = `{"openapi":"3.0.3","info":{"title":"Fixture API","version":"1.0.0","description":"`
	const suffix = `"},"paths":{"/ping":{"get":{"responses":{"200":{"description":"ok"}}}}}}`
	padding := size - len(prefix) - len(suffix)
	if padding < 0 {
		return nil, "", "", fmt.Errorf("padded REST definition size %d is too small", size)
	}
	return []byte(prefix + strings.Repeat("a", padding) + suffix), "definition.json", "application/json", nil
}

// uploadPortalAPIContent sends a content archive to a portal API's assets.
func (s *Steps) uploadPortalAPIContent(ctx context.Context, actor, method, variant, api string) error {
	api, err := expandCloudValue(ctx, api)
	if err != nil {
		return err
	}
	if strings.TrimSpace(api) == "" {
		return fmt.Errorf("API content is uploaded for a portal API")
	}
	return s.uploadContent(ctx, actor, method, variant, strings.TrimSpace(api))
}

// consumerRequestsFromPortalWithHeader is consumerRequestsFromPortal with one request header.
func (s *Steps) consumerRequestsFromPortalWithHeader(ctx context.Context, path, header, value string) error {
	header, value, err := expandPair(ctx, header, value)
	if err != nil {
		return err
	}
	if strings.TrimSpace(header) == "" {
		return fmt.Errorf("a request header needs a name")
	}
	return s.consumerRequestsFromPortalWith(ctx, path, map[string]string{strings.TrimSpace(header): value})
}
