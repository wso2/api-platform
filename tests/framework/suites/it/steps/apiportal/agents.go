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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"github.com/cucumber/godog"
	"gopkg.in/yaml.v3"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// portalAgentKind is the clean-up kind of an agent created through /agents. Agents are cleaned
// up in the same order as APIs, so their keys and subscriptions go first.
var portalAgentKind = cleanup.Kind{Name: "api-portal-agent", Order: 40}

// agentCardEndpoint is the URL the agent card fixtures sit under.
const agentCardEndpoint = "https://agents.example.invalid/invoice"

// agentScript is a script tag placed in publisher content fixtures.
const agentScript = `<script>alert("agent-script")</script>`

// agentFiles are the definition fixtures an agent upload names, each with its content.
var agentFiles = map[string]string{
	"card": `{
  "name": "Invoice Triage Agent",
  "description": "Reads invoices and flags anything wrong.",
  "version": "1.2.0",
  "provider": {
    "organization": "Acme Finance",
    "url": "https://acme.example.invalid"
  },
  "supportedInterfaces": [
    {
      "url": "` + agentCardEndpoint + `",
      "protocolBinding": "JSONRPC",
      "protocolVersion": "1.0"
    }
  ],
  "capabilities": {
    "streaming": true,
    "pushNotifications": false
  },
  "skills": [
    {
      "id": "extract",
      "name": "Extract invoice fields",
      "description": "Reads an invoice into JSON",
      "examples": [
        "Pull the total from this invoice"
      ]
    }
  ]
}`,
	"card 0.3": `{
  "name": "Flight Search Agent",
  "description": "Finds flights.",
  "version": "0.3.1",
  "protocolVersion": "0.3.0",
  "url": "` + agentCardEndpoint + `/rpc",
  "preferredTransport": "JSONRPC",
  "capabilities": {},
  "securitySchemes": {
    "key": {
      "type": "apiKey",
      "in": "header",
      "name": "X-API-Key"
    }
  },
  "security": [
    {
      "key": []
    }
  ],
  "skills": [
    {
      "id": "search",
      "name": "Search flights",
      "description": "Finds flights"
    }
  ]
}`,
	"openapi":           "openapi: 3.1.0\ninfo:\n  title: Claims\n  version: \"1\"\npaths:\n  /threads:\n    post:\n      summary: Create a thread\n",
	"openapi v2":        "openapi: 3.1.0\ninfo:\n  title: Claims\n  version: \"1\"\npaths:\n  /threads:\n    post:\n      summary: Create a thread\n# v2\n",
	"openapi responses": "openapi: 3.1.0\ninfo:\n  title: Responses\n  version: \"1\"\npaths:\n  /v1/responses:\n    post:\n      summary: Create a response\ncomponents:\n  securitySchemes:\n    bearer:\n      type: http\n      scheme: bearer\nsecurity:\n  - bearer: []\n",
	"asyncapi": "asyncapi: 3.0.0\ninfo:\n  title: Invoices\n  version: \"1\"\nchannels:\n  invoices:\n    address: invoices.received\n" +
		"  audit:\n    address: invoices.audit\noperations:\n  takeInvoice:\n    action: receive\n    channel:\n      $ref: \"#/channels/invoices\"\n",
	"run locally":             "# Run it yourself\n\n```bash\nnpx @acme/tool run\n```\n",
	"run locally with script": "# Run it yourself\n\n```bash\nnpx @acme/tool run\n```\n\n" + agentScript + "\n[x](javascript:alert(1))\n",
}

// agentFileNames are the names definition files carry, in a multipart upload and at the root of
// an agent ZIP.
var agentFileNames = map[string]string{
	"a2aDefinition":   "agent-card.json",
	"restDefinition":  "openapi.yaml",
	"eventDefinition": "asyncapi.yaml",
	"localDefinition": "run-locally.md",
}

// agentFile is one definition file of an agent upload.
type agentFile struct {
	field, name, content string
}

// registerAgentSteps binds the steps that create and update agents and check what the portal
// stores and serves for them.
func (s *Steps) registerAgentSteps(sc *godog.ScenarioContext) {
	sc.Step(`^I create an API Portal agent from "([^"]*)" as "([^"]*)" in (flat JSON|JSON|YAML|ZIP) form(?: with files "([^"]*)")?(?: at "(/agents|/apis)")? with values:$`,
		s.createAgentFromTemplate)
	sc.Step(`^I update the API Portal agent "([^"]*)" from "([^"]*)" as "([^"]*)" in (flat JSON|JSON|YAML|ZIP) form(?: with files "([^"]*)")? with values:$`,
		s.updateAgentFromTemplate)
	sc.Step(`^I send the API Portal agent "([^"]*)" GET response back as flat JSON metadata as "([^"]*)"(?: with form field "([^"]*)" set to '([^']*)')?$`,
		s.resendAgentResponse)
	sc.Step(`^the response body should equal the API Portal agent file "([^"]*)"$`, s.responseBodyIsAgentFile)
}

// createAgentFromTemplate POSTs the rendered agent, in the named form and with the named
// definition files, to /agents or the named collection, and registers it for cleanup.
func (s *Steps) createAgentFromTemplate(ctx context.Context, template, role, form, files, collection string, table *godog.Table) error {
	if collection == "" {
		collection = "/agents"
	}
	document, name, err := s.renderAgent(ctx, template, table)
	if err != nil {
		return err
	}
	if err := s.sendAgent(ctx, http.MethodPost, collection, role, form, files, document, nil); err != nil {
		return err
	}
	response, err := publishedResponse(ctx)
	if err != nil {
		return err
	}
	if !response.Succeeded() {
		// A refused create stores nothing; the steps that follow assert the refusal.
		return nil
	}
	kind := portalAgentKind
	if collection == "/apis" {
		kind = portalAPIKind
	}
	if name == "" {
		// The portal named it; register that id so the unexpected resource is still removed.
		var created struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(response.Body, &created); err != nil || created.ID == "" {
			return fmt.Errorf("the API Portal accepted an agent without metadata.name and returned no id")
		}
		if err := s.registerPortalResource(ctx, kind, created.ID, cleanup.ScenarioScope,
			portalCleanupRequest{method: http.MethodDelete, path: collection}); err != nil {
			return err
		}
		return fmt.Errorf("the API Portal accepted an agent without metadata.name")
	}
	return s.registerPortalResource(ctx, kind, name, cleanup.ScenarioScope,
		portalCleanupRequest{method: http.MethodDelete, path: collection})
}

// updateAgentFromTemplate PUTs the rendered agent over the named agent.
func (s *Steps) updateAgentFromTemplate(ctx context.Context, agentID, template, role, form, files string, table *godog.Table) error {
	agentID, err := stepscommon.Expand(ctx, agentID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(agentID) == "" {
		return fmt.Errorf("API Portal agent id is required")
	}
	document, _, err := s.renderAgent(ctx, template, table)
	if err != nil {
		return err
	}
	return s.sendAgent(ctx, http.MethodPut, "/agents/"+url.PathEscape(agentID), role, form, files, document, nil)
}

// resendAgentResponse reads an agent and PUTs the GET response back unchanged as flat JSON
// metadata, with no definition files and an optional extra form field.
func (s *Steps) resendAgentResponse(ctx context.Context, agentID, role, field, value string) error {
	agentID, err := stepscommon.Expand(ctx, agentID)
	if err != nil {
		return err
	}
	base, token, err := s.authedAs(ctx, role)
	if err != nil {
		return err
	}
	current, err := s.getJSON(ctx, base, token, "/agents/"+url.PathEscape(agentID))
	if err != nil {
		return err
	}
	if !current.Succeeded() {
		return fmt.Errorf("reading API Portal agent %q: %s", agentID, current.Describe())
	}
	var agent map[string]any
	if err := json.Unmarshal(current.Body, &agent); err != nil || agent["id"] != agentID {
		return fmt.Errorf("API Portal agent %q was not returned: %s", agentID, current.Describe())
	}
	var extra map[string]string
	if strings.TrimSpace(field) != "" {
		value, err = stepscommon.Expand(ctx, value)
		if err != nil {
			return err
		}
		extra = map[string]string{field: value}
	}
	return s.sendAgent(ctx, http.MethodPut, "/agents/"+url.PathEscape(agentID), role, "flat JSON", "", agent, extra)
}

// renderAgent renders the agent template, drops the fields a null value left out, and returns
// the document with its handle: metadata.name, or id in the flat form.
func (s *Steps) renderAgent(ctx context.Context, template string, table *godog.Table) (map[string]any, string, error) {
	rendered, err := stepscommon.RenderResourceTemplateJSON(ctx, s.featureRoot, template, table)
	if err != nil {
		return nil, "", err
	}
	cleaned, err := withoutNullFields(rendered)
	if err != nil {
		return nil, "", err
	}
	var document map[string]any
	if err := json.Unmarshal(cleaned, &document); err != nil {
		return nil, "", fmt.Errorf("decoding the rendered agent: %w", err)
	}
	name := ""
	if metadata, ok := document["metadata"].(map[string]any); ok {
		name, _ = metadata["name"].(string)
	} else {
		name, _ = document["id"].(string)
	}
	return document, name, nil
}

// sendAgent sends an agent in the named form: flat JSON as the metadata field's text, the
// document as a metadata.json (JSON) or agent.yaml (YAML) file, or a ZIP holding agent.yaml, a
// doc and the definition files.
func (s *Steps) sendAgent(ctx context.Context, method, path, role, form, files string, document map[string]any, extra map[string]string) error {
	definitions, err := agentDefinitions(ctx, files)
	if err != nil {
		return err
	}
	body, contentType, err := agentMultipart(form, document, definitions, extra)
	if err != nil {
		return err
	}
	base, token, err := s.authedAs(ctx, role)
	if err != nil {
		return err
	}
	_, err = s.portalFunnel().Send(ctx, httpx.Request{
		Method: method, URL: s.portalRequestURL(base, path),
		Headers: map[string]string{"Authorization": "Bearer " + token},
		Body:    body, ContentType: contentType,
	})
	if err != nil {
		return fmt.Errorf("API Portal %s %s: %w", method, path, err)
	}
	return nil
}

// agentDefinitions resolves a "field=fixture, field=fixture" list into definition files. An
// empty list or "none" sends no file.
func agentDefinitions(ctx context.Context, files string) ([]agentFile, error) {
	files, err := stepscommon.Expand(ctx, files)
	if err != nil {
		return nil, err
	}
	files = strings.TrimSpace(files)
	if files == "" || strings.EqualFold(files, noDefinition) {
		return nil, nil
	}
	var definitions []agentFile
	for _, entry := range strings.Split(files, ",") {
		field, fixture, ok := strings.Cut(strings.TrimSpace(entry), "=")
		field, fixture = strings.TrimSpace(field), strings.TrimSpace(fixture)
		if !ok || field == "" || fixture == "" {
			return nil, fmt.Errorf("agent file %q must be written field=fixture", entry)
		}
		content, known := agentFiles[fixture]
		if !known {
			return nil, fmt.Errorf("unknown API Portal agent file fixture %q", fixture)
		}
		name := agentFileNames[field]
		if name == "" {
			name = field + ".txt"
		}
		definitions = append(definitions, agentFile{field: field, name: name, content: content})
	}
	return definitions, nil
}

// agentMultipart builds the multipart body of an agent upload in the named form.
func agentMultipart(form string, document map[string]any, definitions []agentFile, extra map[string]string) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	switch strings.ToUpper(form) {
	case "FLAT JSON":
		encoded, err := json.Marshal(document)
		if err != nil {
			return nil, "", fmt.Errorf("encoding the agent as flat JSON: %w", err)
		}
		if err := writer.WriteField("metadata", string(encoded)); err != nil {
			return nil, "", err
		}
	case "JSON":
		encoded, err := json.Marshal(document)
		if err != nil {
			return nil, "", fmt.Errorf("encoding the agent document as JSON: %w", err)
		}
		if err := addPart(writer, "metadata", "metadata.json", "application/json", string(encoded)); err != nil {
			return nil, "", err
		}
	case "YAML":
		encoded, err := yaml.Marshal(document)
		if err != nil {
			return nil, "", fmt.Errorf("encoding the agent document as YAML: %w", err)
		}
		if err := addPart(writer, "metadata", "agent.yaml", "application/yaml", string(encoded)); err != nil {
			return nil, "", err
		}
	case "ZIP":
		encoded, err := yaml.Marshal(document)
		if err != nil {
			return nil, "", fmt.Errorf("encoding the agent document as YAML: %w", err)
		}
		entries := []zipEntry{
			{name: "agent.yaml", content: encoded},
			{name: "docs/overview.md", content: []byte("# Agent overview\n\nRead me. " + agentScript + "\n")},
		}
		for _, definition := range definitions {
			entries = append(entries, zipEntry{name: definition.name, content: []byte(definition.content)})
		}
		archive, err := buildZip(entries)
		if err != nil {
			return nil, "", err
		}
		part, err := writer.CreateFormFile("artifact", "agent.zip")
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(archive); err != nil {
			return nil, "", err
		}
		definitions = nil
	default:
		return nil, "", fmt.Errorf("unknown API Portal agent form %q", form)
	}
	for _, definition := range definitions {
		if err := addPart(writer, definition.field, definition.name, "application/octet-stream", definition.content); err != nil {
			return nil, "", err
		}
	}
	for name, value := range extra {
		if err := writer.WriteField(name, value); err != nil {
			return nil, "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

// responseBodyIsAgentFile asserts the published body equals the named definition fixture.
func (s *Steps) responseBodyIsAgentFile(ctx context.Context, fixture string) error {
	want, ok := agentFiles[fixture]
	if !ok {
		return fmt.Errorf("unknown API Portal agent file fixture %q", fixture)
	}
	response, err := publishedResponse(ctx)
	if err != nil {
		return err
	}
	if string(response.Body) != want {
		return fmt.Errorf("the response body is not the agent file %q byte for byte: %s", fixture, response.Describe())
	}
	return nil
}
