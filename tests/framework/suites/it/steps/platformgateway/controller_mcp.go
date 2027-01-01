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

package platformgateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/cucumber/godog"

	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// controllerMCPProtocolVersion is the MCP revision the gateway controller's endpoints implement.
// It is sessionless: every request carries the protocol version and client identity itself, in
// both the request headers and params._meta, instead of relying on an initialize handshake.
const controllerMCPProtocolVersion = "2026-07-28"

// controllerMCPPath is the MCP endpoint path beneath a controller service's API base path.
const controllerMCPPath = "/mcp"

const (
	toolDeployAPI           = "wso2_apip_gw_deploy_api"
	toolUndeployAPI         = "wso2_apip_gw_undeploy_api"
	toolApplyConfig         = "wso2_apip_gw_apply_config"
	toolDeleteConfig        = "wso2_apip_gw_delete_config"
	toolManageCertificates  = "wso2_apip_gw_manage_certificates"
	toolManageSubscriptions = "wso2_apip_gw_manage_subscriptions"
)

// mcpKindPattern matches the step names of every kind the management MCP endpoint manages.
const mcpKindPattern = `(API|GraphQL API|MCP proxy|LLM provider|LLM proxy|Agent|LLM provider template|Secret)`

func (g *Gateway) registerControllerMCPSteps(sc *godog.ScenarioContext) {
	sc.Step(`^I send an MCP "([^"]*)" request to the "([^"]*)" service$`, g.sendControllerMCPMethod)
	sc.Step(`^I call the MCP tool "([^"]*)" on the "([^"]*)" service with arguments:$`,
		g.callControllerMCPTool)
	sc.Step(`^I (?:deploy|apply) `+mcpKindPattern+` through MCP from "([^"]*)" with values:$`, g.deployAPIThroughMCP)
	sc.Step(`^I update API "([^"]*)" through MCP from "([^"]*)" with values:$`, g.updateAPIThroughMCP)
	sc.Step(`^I (?:undeploy|delete) `+mcpKindPattern+` "([^"]*)" through MCP$`, g.undeployAPIThroughMCP)
	sc.Step(`^I apply the certificate fixtures? "([^"]*)" as "([^"]*)" through MCP with usage "([^"]*)"$`,
		g.applyCertificateFixturesThroughMCP)
}

// applyCertificateFixturesThroughMCP stores the named fixtures, as one PEM bundle under a
// generated name, through the certificate tool's apply action. The PEM comes from the shared
// test PKI rather than the feature, and the stored certificate is registered for cleanup.
func (g *Gateway) applyCertificateFixturesThroughMCP(ctx context.Context, fixtureList, nameExpr, usage string) error {
	name, err := g.generatedCertificateName(ctx, nameExpr)
	if err != nil {
		return err
	}
	pemBundle, err := fixturePEMBundle(fixtureList)
	if err != nil {
		return err
	}
	args := map[string]any{"action": "apply", "name": name, "certificate": pemBundle, "usage": usage}
	resp, err := g.controllerMCPToolCall(ctx, "gateway-controller", toolManageCertificates, args)
	if err != nil {
		return err
	}
	return g.trackMCPToolResource(ctx, toolManageCertificates, args, resp)
}

// sendControllerMCPMethod sends one parameterless JSON-RPC request, such as tools/list.
func (g *Gateway) sendControllerMCPMethod(ctx context.Context, method, service string) error {
	_, err := g.controllerMCPRequest(ctx, service, method, map[string]any{})
	return err
}

// callControllerMCPTool calls one tool with the JSON object arguments given in the docstring.
func (g *Gateway) callControllerMCPTool(
	ctx context.Context, tool, service string, arguments *godog.DocString,
) error {
	expanded, err := stepscommon.Expand(ctx, arguments.Content)
	if err != nil {
		return err
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(expanded), &args); err != nil {
		return fmt.Errorf("MCP tool arguments must be a JSON object: %w", err)
	}
	resp, err := g.controllerMCPToolCall(ctx, service, tool, args)
	if err != nil {
		return err
	}
	return g.trackMCPToolResource(ctx, tool, args, resp)
}

// mcpTrackedKinds maps each kind the management MCP endpoint manages to the cleanup kind and
// management collection that remove it. config marks the supporting kinds, which are written
// with apply_config and removed with delete_config instead of the deploy and undeploy tools.
var mcpTrackedKinds = map[string]struct {
	kind       cleanup.Kind
	collection string
	config     bool
}{
	"RestApi":             {cleanup.KindAPI, "/rest-apis", false},
	"GraphQLApi":          {cleanup.KindGraphQLAPI, collGraphQLAPIs, false},
	"Mcp":                 {cleanup.KindMCPProxy, collMCPProxies, false},
	"LlmProvider":         {cleanup.KindLLMProvider, collLLMProviders, false},
	"LlmProxy":            {cleanup.KindLLMProxy, collLLMProxies, false},
	"Agent":               {cleanup.KindAgent, collAgents, false},
	"LlmProviderTemplate": {cleanup.KindLLMProviderTemplate, collLLMTemplates, true},
	"Secret":              {cleanup.KindSecret, collSecrets, true},
}

// trackMCPToolResource keeps the cleanup registry in step with a generic tool call, as
// deployAPIThroughMCP does for its own: a successful create through the deploy tool is
// registered at once, so a later failed step cannot leak it, and a successful undeploy is
// deregistered so teardown does not attempt it again. For a deployed kind it also records what
// the config dump must show, as deployAPIThroughMCP and undeployAPIThroughMCP do.
func (g *Gateway) trackMCPToolResource(
	ctx context.Context, tool string, args map[string]any, resp *httpx.Response,
) error {
	if !mcpToolSucceeded(resp) {
		return nil
	}
	if tool == toolManageCertificates || tool == toolManageSubscriptions {
		return g.trackMCPIDResource(ctx, tool, args, resp)
	}
	kindName, _ := args["kind"].(string)
	tracked, ok := mcpTrackedKinds[kindName]
	if !ok {
		return nil
	}
	id, _ := args["id"].(string)
	switch tool {
	case toolDeployAPI, toolApplyConfig:
		if id != "" {
			return nil // an update: the resource was registered when it was created
		}
		manifest, _ := args["yaml"].(string)
		name := apiNameFrom(manifest)
		if name == "" {
			return nil
		}
		if err := cleanup.Register(ctx, cleanup.Resource{
			Kind: tracked.kind, ID: name, Actor: "admin",
			Description: "deployed through MCP by " + scenarioLabel(ctx),
		}); err != nil {
			deleteURL, urlErr := g.managementURL(tracked.collection + "/" + name)
			if urlErr == nil {
				if deleteErr := g.compensateDelete(ctx, deleteURL, g.scenarioHeaders(ctx)); deleteErr != nil {
					return fmt.Errorf("registering %s %q for cleanup: %w; compensation failed: %v",
						kindName, name, err, deleteErr)
				}
			}
			return fmt.Errorf("registering %s %q for cleanup: %w", kindName, name, err)
		}
		// The config dump lists deployed resources only, never the supporting kinds.
		if !tracked.config {
			expectInDump(ctx, name, true)
		}
	case toolUndeployAPI, toolDeleteConfig:
		if id != "" {
			if reg, err := cleanup.Of(ctx); err == nil {
				reg.Deregister(tracked.kind, id)
			}
			if !tracked.config {
				expectInDump(ctx, id, false)
			}
		}
	}
	return nil
}

// trackMCPIDResource keeps the cleanup registry in step for the certificate and subscription
// tools, whose resources are addressed by a server-generated id rather than a manifest name: an
// apply that creates one is registered under the id in its response, and a delete is
// deregistered.
func (g *Gateway) trackMCPIDResource(
	ctx context.Context, tool string, args map[string]any, resp *httpx.Response,
) error {
	kind, collection, field := cleanup.KindCertificate, certificatesCollection, "certificate"
	if tool == toolManageSubscriptions {
		kind, collection, field = cleanup.KindSubscription, "/subscriptions", "resource"
		if resourceType, _ := args["type"].(string); resourceType == "SubscriptionPlan" {
			kind, collection = cleanup.KindSubscriptionPlan, "/subscription-plans"
		}
	}
	action, _ := args["action"].(string)
	id, _ := args["id"].(string)
	switch action {
	case "apply":
		if id != "" {
			return nil // an update: the resource was registered when it was created
		}
		created, err := mcpStructuredID(resp, field)
		if err != nil {
			return fmt.Errorf("%s apply: %w", tool, err)
		}
		if err := cleanup.Register(ctx, cleanup.Resource{
			Kind: kind, ID: created, Actor: "admin",
			Description: "created through MCP by " + scenarioLabel(ctx),
		}); err != nil {
			deleteURL, urlErr := g.managementURL(collection + "/" + created)
			if urlErr == nil {
				if deleteErr := g.compensateDelete(ctx, deleteURL, g.scenarioHeaders(ctx)); deleteErr != nil {
					return fmt.Errorf("registering %s %q for cleanup: %w; compensation failed: %v",
						kind.Name, created, err, deleteErr)
				}
			}
			return fmt.Errorf("registering %s %q for cleanup: %w", kind.Name, created, err)
		}
	case "delete":
		if id != "" {
			if reg, err := cleanup.Of(ctx); err == nil {
				reg.Deregister(kind, id)
			}
		}
	}
	return nil
}

// mcpStructuredID returns the id of the object under field in a tool result's
// structuredContent.
func mcpStructuredID(resp *httpx.Response, field string) (string, error) {
	var message struct {
		Result struct {
			StructuredContent map[string]json.RawMessage `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(resp.Body, &message); err != nil {
		return "", fmt.Errorf("decoding the tool result: %w", err)
	}
	var object struct {
		ID string `json:"id"`
	}
	raw, ok := message.Result.StructuredContent[field]
	if !ok || json.Unmarshal(raw, &object) != nil || object.ID == "" {
		return "", fmt.Errorf("the tool result carries no %s.id", field)
	}
	return object.ID, nil
}

// deployAPIThroughMCP renders the canonical template for kind and creates the resource through
// the management MCP endpoint: the deploy tool for a routable kind, apply_config for a
// supporting one.
//
// Like createAPI, a rejected deploy is published for the scenario to assert rather than failed
// here. An accepted one is registered for cleanup before anything else can fail, then awaited.
// A tool error arrives as HTTP 200 with result.isError, so success is judged on the JSON-RPC
// result, not the status code.
func (g *Gateway) deployAPIThroughMCP(ctx context.Context, kind, templateName string, table *godog.Table) error {
	spec := resourceKinds[kind]
	tracked := mcpTrackedKinds[spec.declared]
	definition, err := g.renderMCPTemplate(ctx, kind, templateName, table)
	if err != nil {
		return err
	}
	if declared := kindFromDefinition(definition); declared != spec.declared {
		return fmt.Errorf("step deploys %s but the definition declares kind %q, want %q",
			kind, declared, spec.declared)
	}
	tool := toolDeployAPI
	if tracked.config {
		tool = toolApplyConfig
	}
	resp, err := g.controllerMCPToolCall(ctx, "gateway-controller", tool,
		map[string]any{"kind": spec.declared, "yaml": definition})
	if err != nil {
		return err
	}
	if !mcpToolSucceeded(resp) {
		return nil
	}

	name := apiNameFrom(definition)
	if name == "" {
		return nil
	}
	// The config dump lists deployed resources only, never the supporting kinds.
	if !tracked.config {
		expectInDump(ctx, name, true)
	}
	if kind == "API" {
		if err := tcontext.Set(ctx, keyLastAPIName, name); err != nil {
			return err
		}
	}
	if err := cleanup.Register(ctx, cleanup.Resource{
		Kind: tracked.kind, ID: name, Actor: "admin", Description: "deployed through MCP by " + scenarioLabel(ctx),
	}); err != nil {
		deleteURL, urlErr := g.managementURL(tracked.collection + "/" + name)
		if urlErr == nil {
			if deleteErr := g.compensateDelete(ctx, deleteURL, g.scenarioHeaders(ctx)); deleteErr != nil {
				return fmt.Errorf("registering %s %q for cleanup: %w; compensation failed: %v",
					kind, name, err, deleteErr)
			}
		}
		return fmt.Errorf("registering %s %q for cleanup: %w", kind, name, err)
	}
	return g.awaitDeployed(ctx, tracked.collection, name)
}

// updateAPIThroughMCP replaces an existing API through the deploy tool's update form.
func (g *Gateway) updateAPIThroughMCP(
	ctx context.Context, apiName, templateName string, table *godog.Table,
) error {
	name, err := stepscommon.Expand(ctx, apiName)
	if err != nil {
		return err
	}
	definition, err := g.renderMCPTemplate(ctx, "API", templateName, table)
	if err != nil {
		return err
	}
	_, err = g.controllerMCPToolCall(ctx, "gateway-controller", toolDeployAPI,
		map[string]any{"kind": "RestApi", "yaml": definition, "id": name})
	return err
}

// undeployAPIThroughMCP removes a resource of kind through the management MCP endpoint: the
// undeploy tool for a routable kind, delete_config for a supporting one. A successful removal
// is deregistered so teardown does not attempt it again.
func (g *Gateway) undeployAPIThroughMCP(ctx context.Context, kind, resourceName string) error {
	name, err := stepscommon.Expand(ctx, resourceName)
	if err != nil {
		return err
	}
	declared := resourceKinds[kind].declared
	tracked := mcpTrackedKinds[declared]
	tool := toolUndeployAPI
	if tracked.config {
		tool = toolDeleteConfig
	}
	resp, err := g.controllerMCPToolCall(ctx, "gateway-controller", tool,
		map[string]any{"kind": declared, "id": name, "confirm": true})
	if err != nil {
		return err
	}
	if mcpToolSucceeded(resp) {
		if reg, err := cleanup.Of(ctx); err == nil {
			reg.Deregister(tracked.kind, name)
		}
		if !tracked.config {
			expectInDump(ctx, name, false)
		}
	}
	return nil
}

// renderMCPTemplate renders a canonical resource template for an MCP manifest argument.
func (g *Gateway) renderMCPTemplate(ctx context.Context, kind, templateName string, table *godog.Table) (string, error) {
	path, err := g.templatePath(templateName)
	if err != nil {
		return "", err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read resource template %q: %w", templateName, err)
	}
	definition, err := g.renderResourceTemplate(ctx, kind, templateName, content, table)
	if err != nil {
		return "", fmt.Errorf("resource template %q: %w", templateName, err)
	}
	return definition, nil
}

// controllerMCPToolCall sends a tools/call request for one tool.
func (g *Gateway) controllerMCPToolCall(
	ctx context.Context, service, tool string, arguments map[string]any,
) (*httpx.Response, error) {
	return g.controllerMCPRequest(ctx, service, "tools/call", map[string]any{
		"name": tool, "arguments": arguments,
	})
}

// controllerMCPRequest sends one JSON-RPC request to a controller service's MCP endpoint through
// the funnel and publishes the response with an SSE body reduced to its JSON-RPC message.
func (g *Gateway) controllerMCPRequest(
	ctx context.Context, service, method string, params map[string]any,
) (*httpx.Response, error) {
	url, err := g.serviceURL(ctx, service, controllerMCPPath)
	if err != nil {
		return nil, err
	}
	body, err := controllerMCPRequestBody(method, params)
	if err != nil {
		return nil, err
	}
	tool, _ := params["name"].(string)
	resp, err := g.funnel.Send(ctx, httpx.Request{
		Method:  http.MethodPost,
		URL:     url,
		Headers: controllerMCPHeaders(g.scenarioHeaders(ctx), method, tool),
		Body:    body,
	})
	if err != nil {
		return nil, err
	}
	decodeMCPStream(resp)
	return resp, g.funnel.Publish(ctx, resp)
}

// controllerMCPRequestBody builds a JSON-RPC request carrying the protocol envelope in
// params._meta. The caller's params are copied, never modified.
func controllerMCPRequestBody(method string, params map[string]any) ([]byte, error) {
	if strings.TrimSpace(method) == "" {
		return nil, fmt.Errorf("an MCP request needs a JSON-RPC method")
	}
	withMeta := make(map[string]any, len(params)+1)
	for k, v := range params {
		withMeta[k] = v
	}
	withMeta["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    controllerMCPProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]any{"name": "framework-client", "version": "1.0.0"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	return json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": withMeta})
}

// controllerMCPHeaders returns the scenario headers plus the transport headers the protocol
// requires. Mcp-Name is required for tools/call and absent otherwise.
func controllerMCPHeaders(scenario map[string]string, method, tool string) map[string]string {
	headers := make(map[string]string, len(scenario)+5)
	for k, v := range scenario {
		headers[k] = v
	}
	headers["Content-Type"] = "application/json"
	headers["Accept"] = "application/json, text/event-stream"
	headers["MCP-Protocol-Version"] = controllerMCPProtocolVersion
	headers["Mcp-Method"] = method
	if method == "tools/call" && tool != "" {
		headers["Mcp-Name"] = tool
	}
	return headers
}

// decodeMCPStream replaces an SSE body with the JSON-RPC message it carries. Only an SSE
// response is touched, so a JSON error body is never reinterpreted; status and headers are kept
// exactly as the server sent them.
func decodeMCPStream(resp *httpx.Response) {
	if resp == nil || !strings.HasPrefix(strings.ToLower(resp.Headers.Get("Content-Type")), "text/event-stream") {
		return
	}
	resp.Body = mcpJSONPayload(resp.Body)
}

// mcpToolSucceeded reports whether a decoded response is a successful tool result: HTTP 2xx, a
// JSON-RPC result rather than an error, and no isError flag.
func mcpToolSucceeded(resp *httpx.Response) bool {
	if !resp.Succeeded() {
		return false
	}
	var message struct {
		Result *struct {
			IsError bool `json:"isError"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(resp.Body, &message); err != nil {
		return false
	}
	return message.Result != nil && !message.Result.IsError && len(message.Error) == 0
}
