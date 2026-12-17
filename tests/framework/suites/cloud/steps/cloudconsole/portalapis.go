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
	"net/url"
	"strings"

	"github.com/cucumber/godog"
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

	// portalMCPDefinition is the on-premises suite's MCP server definition: one tool.
	portalMCPDefinition = "- type: TOOL\n  name: ping\n  description: Health check tool.\n  inputSchema:\n    type: object\n    properties: {}\n"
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
	sc.Step(`^the (portal administrator|consumer) (creates|updates) the portal API "([^"]*)" with definition "([^"]*)" on the managed API Portal with:$`,
		s.writePortalAPIWith)
	sc.Step(`^the portal administrator creates the portal MCP server "([^"]*)" on the managed API Portal with:$`, s.createPortalMCPServer)
	sc.Step(`^the (portal administrator|consumer)'s portal API listing should (contain|not contain) "([^"]*)" across all pages$`,
		s.assertPortalAPIListing)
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
	return s.writePortalAPI(ctx, "portal administrator", http.MethodPost, "/apis", id, definition, sandbox, production, nil)
}

// createPortalMCPServer creates an MCP server on the portal as the portal administrator, with the
// MCP definition and the table's fields over the usual metadata.
func (s *Steps) createPortalMCPServer(ctx context.Context, id string, table *godog.Table) error {
	overrides, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	if _, typed := overrides["type"]; !typed {
		overrides["type"] = "MCP"
	}
	return s.writePortalAPI(ctx, "portal administrator", http.MethodPost, "/mcp-servers", id, "mcp", "", portalAPIPublicEndpoint, overrides)
}

// assertPortalAPIListing checks whether a portal API is in the actor's API listing, reading every
// page of it.
func (s *Steps) assertPortalAPIListing(ctx context.Context, actor, verdict, id string) error {
	id, err := expandCloudValue(ctx, id)
	if err != nil {
		return err
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	items, found, err := listPages(ctx, browser.apiRequest, "/apis", nil)
	if err != nil {
		return fmt.Errorf("listing the portal APIs: %w", err)
	}
	if !found {
		// A listing that answered 404 lists nothing, which is not the same as not listing the API.
		return errors.New("listing the portal APIs: the portal answered 404")
	}
	listed := false
	for _, item := range items {
		if itemID, _ := item["id"].(string); itemID == id {
			listed = true
			break
		}
	}
	if listed != (verdict == "contain") {
		return fmt.Errorf("the %s's portal API listing of %d APIs should %s %q", actor, len(items), verdict, id)
	}
	return nil
}

// writePortalAPIWith creates or updates a portal API, as the portal administrator or the consumer,
// with the table's fields over its usual metadata, such as the plans it offers or its labels.
func (s *Steps) writePortalAPIWith(ctx context.Context, actor, verb, id, definition string, table *godog.Table) error {
	overrides, err := portalAdminBody(ctx, table)
	if err != nil {
		return err
	}
	method := http.MethodPost
	if verb == "updates" {
		method = http.MethodPut
	}
	sandbox, _ := overrides["sandboxURL"].(string)
	delete(overrides, "sandboxURL")
	return s.writePortalAPI(ctx, actor, method, "/apis", id, definition, sandbox, portalAPIPublicEndpoint, overrides)
}

// writePortalAPI creates (POST) or replaces (PUT) a portal API as the actor. A create registers the
// API for cleanup before the call, for the portal administrator to delete, and drops it again when
// the portal refuses it.
func (s *Steps) writePortalAPI(ctx context.Context, actor, method, collection, id, definition, sandbox, production string, overrides map[string]any) error {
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
	if definition, err = expandCloudValue(ctx, definition); err != nil {
		return err
	}
	content, filename, contentType, err := portalDefinition(definition)
	if err != nil {
		return err
	}
	fields := map[string]any{
		"id": id, "name": id, "version": "v1.0", "type": "REST", "status": "PUBLISHED",
		"endPoints": map[string]string{"productionURL": production, "sandboxURL": sandbox},
	}
	for name, value := range overrides {
		fields[name] = value
	}
	// The step's id is the one registered for cleanup and addressed by an update, so the table may
	// not send another: a create committed under it would be left behind.
	if fields["id"] != id {
		return fmt.Errorf("the table gives the portal API the id %v, but the step names %q; give the id in the step", fields["id"], id)
	}
	metadata, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	body, multipartType, err := portalAPIMultipart(metadata, content, filename, contentType)
	if err != nil {
		return err
	}
	browser, err := portalActorBrowser(ctx, actor)
	if err != nil {
		return err
	}
	if method == http.MethodPut {
		httpx.ClearPublished(ctx)
		resp, err := browser.apiRawRequest(ctx, http.MethodPut, collection+"/"+url.PathEscape(id), body, multipartType)
		if err != nil {
			return err
		}
		return s.publishPortalAnswer(ctx, resp)
	}
	resource := cleanup.Resource{Kind: kindPortalAdminResource, ID: collection + "/" + id, Actor: portalAdminActor,
		Description: "portal resource " + collection + "/" + id}
	// added says this create registered the API, so a refusal takes back only that registration and
	// never the one of an API an earlier step created.
	added := !resourcePending(ctx, resource)
	if err := registerConsumerResource(ctx, resource); err != nil {
		return fmt.Errorf("registering %s for cleanup: %w", resource.Description, err)
	}
	httpx.ClearPublished(ctx)
	resp, err := browser.apiRawRequest(ctx, http.MethodPost, collection, body, multipartType)
	if err != nil {
		return err
	}
	// A conflict says an API with that id exists, which may be one the scenario created and
	// registered before, so its registration stays.
	if refusedCreate(resp) && resp.StatusCode != http.StatusConflict {
		if added {
			deregister(ctx, kindPortalAdminResource, resource.ID)
		}
	} else if created := createdPortalAPIID(resp.Body); created != "" && created != id {
		// An id the portal chose over the scenario's is registered too, so it is cleaned up.
		if err := registerConsumerResource(ctx, cleanup.Resource{Kind: kindPortalAdminResource, ID: collection + "/" + created,
			Actor: portalAdminActor, Description: "portal resource " + collection + "/" + created}); err != nil {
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
	if definition == nil {
		if err := writer.Close(); err != nil {
			return nil, "", err
		}
		return body.Bytes(), writer.FormDataContentType(), nil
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
// "none" for no definition part, "rest", "rest titled <title>" for one with that title, "rest
// near-limit" or "rest oversized", padded to just under or just over the upload limit, "not an
// OpenAPI document" for text that is no definition, and "graphql", "graphql updated", "soap",
// "websocket" and "websub" for the other API types, and "mcp" for an MCP server.
func portalDefinition(kind string) ([]byte, string, string, error) {
	kind = strings.TrimSpace(kind)
	if title, ok := strings.CutPrefix(kind, "rest titled "); ok && strings.TrimSpace(title) != "" {
		definition, err := json.Marshal(map[string]any{
			"openapi": "3.0.3",
			"info":    map[string]string{"title": strings.TrimSpace(title), "version": "1.0.0"},
			"paths":   map[string]any{"/ping": map[string]any{"get": map[string]any{"responses": map[string]any{"200": map[string]string{"description": "ok"}}}}},
		})
		return definition, "definition.json", "application/json", err
	}
	switch strings.ToLower(kind) {
	case "none":
		return nil, "", "", nil
	case "rest", "websocket", "websub":
		return []byte(portalRESTDefinition), "definition.json", "application/json", nil
	case "mcp":
		return []byte(portalMCPDefinition), "definition.yaml", "application/yaml", nil
	case "not an openapi document":
		return []byte("not an OpenAPI document"), "definition.json", "application/json", nil
	case "graphql":
		return []byte("type Query { hello: String }"), "schema.graphql", "application/octet-stream", nil
	case "graphql updated":
		return []byte("type Query { updatedField: String }"), "schema.graphql", "application/octet-stream", nil
	case "soap":
		return []byte(`<?xml version="1.0"?><definitions xmlns="http://schemas.xmlsoap.org/wsdl/"></definitions>`),
			"definition.wsdl", "application/xml", nil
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
