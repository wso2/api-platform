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

package platformapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	controlplane "github.com/wso2/api-platform/tests/framework/core/catalog/platformapi"
	"github.com/wso2/api-platform/tests/framework/core/cleanup"
	"github.com/wso2/api-platform/tests/framework/core/util/httpx"
	"github.com/wso2/api-platform/tests/framework/core/util/tcontext"
	"github.com/wso2/api-platform/tests/framework/core/util/unique"
	stepscommon "github.com/wso2/api-platform/tests/framework/suites/it/steps/common"
)

// deployPaths maps a gateway artifact kind to its control-plane resource collection, for
// creation and deployment - the same collections artifactPath resolves for DP -> CP
// assertions, since both directions address the same platform-api resources.
var deployPaths = artifactPaths

// apiKeyHeader and subscriptionKeyHeader are the default header names the api-key-auth and
// subscription-validation policies check, matched exactly by createSecuredRestAPI's params.
const (
	apiKeyHeader                = "API-Key"
	subscriptionKeyHeader       = "Subscription-Key"
	platformDeploymentSeparator = "\x00"

	// keyFetchedSpecVersions holds what a discovery probe reported, for the step that asserts
	// on it. Scenario-scoped, because runners in a block run in parallel.
	keyFetchedSpecVersions = "fetchedMcpSpecVersions"
)

var (
	platformDeploymentKind       = cleanup.Kind{Name: "platform-api-deployment", Order: 40}
	platformSecretKind           = cleanup.Kind{Name: "platform-api-secret", Order: 85}
	platformProviderKind         = cleanup.Kind{Name: "platform-api-provider", Order: 84}
	platformProxyKind            = cleanup.Kind{Name: "platform-api-proxy", Order: 82}
	platformMCPKind              = cleanup.Kind{Name: "platform-api-mcp-proxy", Order: 52}
	platformRESTAPIKind          = cleanup.Kind{Name: "platform-api-rest-api", Order: 50}
	platformApplicationKind      = cleanup.Kind{Name: "platform-api-application", Order: 20}
	platformSecuredAPIKind       = cleanup.Kind{Name: "platform-api-secured-rest-api", Order: 51}
	platformSubscriptionPlanKind = cleanup.Kind{Name: "platform-api-subscription-plan", Order: 90}
	platformGatewayKind          = cleanup.Kind{Name: "platform-api-gateway", Order: 88}
	platformProjectKind          = cleanup.Kind{Name: "platform-api-project", Order: 100}
	platformGraphQLAPIKind       = cleanup.Kind{Name: "platform-api-graphql-api", Order: 55}
	platformServiceAccountKind   = cleanup.Kind{Name: "platform-api-service-account", Order: 62}
	platformWebhookSecretKind    = cleanup.Kind{Name: "platform-api-webhook-secret", Order: 94}
	// An LLM provider template outlives the providers created from it, so it is removed after
	// them (platformProviderKind, 84).
	platformLLMTemplateKind = cleanup.Kind{Name: "platform-api-llm-provider-template", Order: 86}
)

// platformCollectionKinds maps a top-level control-plane collection to the cleanup kind of a
// resource the request funnel sees created in it. Resources nested under one of these, such
// as API keys, subscriptions and builds, are removed with their parent.
var platformCollectionKinds = map[string]cleanup.Kind{
	"projects":               platformProjectKind,
	"rest-apis":              platformRESTAPIKind,
	"graphql-apis":           platformGraphQLAPIKind,
	"mcp-proxies":            platformMCPKind,
	"llm-providers":          platformProviderKind,
	"llm-proxies":            platformProxyKind,
	"gateways":               platformGatewayKind,
	"subscription-plans":     platformSubscriptionPlanKind,
	"meters":                 platformMeterKind,
	"applications":           platformApplicationKind,
	"secrets":                platformSecretKind,
	"api-portals":            platformAPIPortalKind,
	"service-accounts":       platformServiceAccountKind,
	"webhook-secrets":        platformWebhookSecretKind,
	"llm-provider-templates": platformLLMTemplateKind,
}

// platformResourcePattern parses a control-plane resource path: a top-level resource, or one
// of its deployments.
var platformResourcePattern = regexp.MustCompile(
	`^` + regexp.QuoteMeta(apiBase) + `/([^/]+)/([^/]+)(?:/deployments/([^/]+))?$`)

// RegisterDeploy binds the steps that create and deploy an artifact THROUGH platform-api's
// own REST API, as opposed to control_plane.go's steps, which only ever assert against
// artifacts a gateway pushed up. Requests go through the same shared client every other
// suite request funnels through.
func RegisterDeploy(sc *godog.ScenarioContext, s *Steps) {
	sc.Step(`^I create a secret "([^"]*)" via the control plane$`, s.createSecret)
	sc.Step(`^I create an LLM provider "([^"]*)" via the control plane with context "([^"]*)" referencing template "([^"]*)"$`,
		func(ctx context.Context, id, resourceContext, template string) error {
			return s.createLLMProvider(ctx, id, resourceContext, template, "")
		})
	sc.Step(`^I create an LLM provider "([^"]*)" via the control plane with context "([^"]*)" referencing template "([^"]*)" and secret "([^"]*)"$`,
		s.createLLMProvider)
	sc.Step(`^I create an LLM proxy "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" referencing provider "([^"]*)" and secret "([^"]*)"$`,
		s.createLLMProxy)
	sc.Step(`^I create an MCP proxy "([^"]*)" via the control plane with context "([^"]*)" referencing secret "([^"]*)"$`,
		s.createMCPProxy)
	sc.Step(`^I create an MCP proxy "([^"]*)" via the control plane(?: in project "([^"]*)")? with context "([^"]*)" and spec versions "([^"]*)"$`,
		s.createMCPProxySpecVersions)
	sc.Step(`^I fetch MCP server info via the control plane for "([^"]*)"$`, s.fetchMCPServerInfo)
	sc.Step(`^the fetched MCP server info should report spec version "([^"]*)"$`,
		s.fetchedServerInfoReportsVersion)
	sc.Step(`^I create a REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" and an upstream auth secret "([^"]*)"$`,
		s.createRestAPIUpstreamSecret)
	sc.Step(`^I create a REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" and a policy header secret "([^"]*)"$`,
		s.createRestAPIPolicySecret)
	sc.Step(`^I create a REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)"$`,
		s.createRestAPIPlain)
	sc.Step(`^I create a REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" and API key authentication$`,
		s.createRestAPIKeyAuth)
	sc.Step(`^I create a REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" and a sandbox upstream$`,
		s.createRestAPISandbox)
	sc.Step(`^I create a GraphQL API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)"$`,
		s.createGraphQLAPI)
	sc.Step(`^I create a deployable "([^"]*)" "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)"$`,
		s.createDeployable)
	sc.Step(`^I deploy the "([^"]*)" "([^"]*)" to the gateway via the control plane$`, s.deployArtifact)
	sc.Step(`^I deploy the "([^"]*)" "([^"]*)" to the gateway via the control plane and store the deployment id as "([^"]*)"$`,
		s.deployArtifactAndStore)
	sc.Step(`^I undeploy the "RestApi" "([^"]*)" deployment "([^"]*)" from the gateway via the control plane$`,
		s.undeployRestAPI)
	sc.Step(`^I deploy the "([^"]*)" "([^"]*)" to the (first|second) gateway via the control plane$`,
		s.deployArtifactAt)
	sc.Step(`^I deploy the "([^"]*)" "([^"]*)" to the (first|second) gateway via the control plane and store the deployment id as "([^"]*)"$`,
		s.deployArtifactAndStoreAt)
	sc.Step(`^I undeploy the "RestApi" "([^"]*)" deployment "([^"]*)" from the (first|second) gateway via the control plane$`,
		s.undeployRestAPIAt)
	sc.Step(`^I create an inactive subscription plan "([^"]*)" allowing (\d+) requests per (minute|hour|day|month) via the control plane$`,
		s.createInactiveSubscriptionPlan)
	sc.Step(`^I create a subscription plan "([^"]*)" allowing (\d+) requests per (minute|hour|day|month) via the control plane$`,
		s.createSubscriptionPlan)
	sc.Step(`^I create a secured REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" offering plan "([^"]*)"$`,
		s.createSecuredRestAPI)
	sc.Step(`^I create a secured REST API "([^"]*)" via the control plane in project "([^"]*)" with context "([^"]*)" offering plans "([^"]*)" and "([^"]*)"$`,
		s.createSecuredRestAPIWithTwoPlans)
	sc.Step(`^I create an application "([^"]*)" via the control plane in project "([^"]*)"$`,
		s.createApplication)
	sc.Step(`^I create a subscription for REST API "([^"]*)" application "([^"]*)" plan "([^"]*)" via the control plane and store the subscription token as "([^"]*)"$`,
		s.createSubscription)
	sc.Step(`^I issue an API key "([^"]*)" for REST API "([^"]*)" via the control plane$`,
		s.issueAPIKey)
}

func (s *Steps) registerPlatformResource(ctx context.Context, kind cleanup.Kind, id, path string) error {
	reg, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	if err := s.installPlatformDeleter(reg, kind, path); err != nil {
		return err
	}
	return reg.Register(cleanup.Resource{Kind: kind, ID: id, Actor: "admin", Description: "created via platform-api"})
}

// installPlatformDeleter binds the deleter that removes a kind's resources from collection
// path as the administrator.
func (s *Steps) installPlatformDeleter(reg *cleanup.Registry, kind cleanup.Kind, path string) error {
	return reg.RegisterDeleter(kind, s.pathDeleter(kind, path))
}

// pathDeleter deletes a resource of the kind at path/<id> as the administrator; a resource that
// is already gone is not an error.
func (s *Steps) pathDeleter(kind cleanup.Kind, path string) cleanup.Deleter {
	return func(ctx context.Context, res cleanup.Resource) error {
		return s.deletePlatformResource(ctx, kind, path, res.ID)
	}
}

func (s *Steps) deletePlatformResource(ctx context.Context, kind cleanup.Kind, path, id string) error {
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(ctx, httpx.Request{Method: http.MethodDelete, URL: base + apiBase + path + "/" + id,
		Headers: map[string]string{"Authorization": "Bearer " + bearer}}, 0, 0)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNotFound && !resp.Succeeded() {
		// The platform API deliberately retains the last project in an
		// organization. A generated project may therefore be the baseline
		// project at teardown; treat only that documented validation response
		// as an intentional retention, while preserving all other failures.
		if kind == platformProjectKind && isLastProjectValidation(resp) {
			return nil
		}
		return fmt.Errorf("deleting %s: %s", id, resp.Describe())
	}
	return nil
}

// trackCreatedPlatformResource registers a top-level resource or a deployment that the request
// funnel saw created at location. A location outside the tracked collections is not test-owned
// state this package removes, and is left alone.
func (s *Steps) trackCreatedPlatformResource(ctx context.Context, location string, body []byte) error {
	match := platformResourcePattern.FindStringSubmatch(location)
	if match == nil {
		return nil
	}
	collection, id, deploymentID := match[1], match[2], match[3]
	kind, ok := platformCollectionKinds[collection]
	if !ok {
		return nil
	}
	if deploymentID == "" {
		return s.registerTracked(ctx, kind, id, func(ctx context.Context) error {
			return s.deletePlatformResource(ctx, kind, "/"+collection, id)
		}, func(reg *cleanup.Registry) error {
			return s.installPlatformDeleter(reg, kind, "/"+collection)
		})
	}
	gatewayID, err := requestGatewayID(body)
	if err != nil {
		return fmt.Errorf("recording the created deployment %q for cleanup: %w", deploymentID, err)
	}
	if err := s.registerPlatformDeployment(ctx, collection, id, deploymentID, gatewayID); err != nil {
		record := strings.Join([]string{collection, id, deploymentID, gatewayID}, platformDeploymentSeparator)
		if compensateErr := s.undeployPlatformDeployment(ctx, record); compensateErr != nil {
			return fmt.Errorf("registering deployment %q for cleanup: %w; compensating undeploy failed: %v",
				deploymentID, err, compensateErr)
		}
		return fmt.Errorf("registering deployment %q for cleanup: %w", deploymentID, err)
	}
	return nil
}

// deregisterDeletedPlatformResource drops the cleanup record of a top-level resource or a
// deployment the scenario deleted itself.
func deregisterDeletedPlatformResource(ctx context.Context, rawURL string) error {
	match := platformResourcePattern.FindStringSubmatch(locationPath(rawURL))
	if match == nil {
		return nil
	}
	collection, id, deploymentID := match[1], match[2], match[3]
	kind, ok := platformCollectionKinds[collection]
	if !ok {
		return nil
	}
	reg, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	if deploymentID == "" {
		reg.Deregister(kind, id)
		return nil
	}
	prefix := strings.Join([]string{collection, id, deploymentID, ""}, platformDeploymentSeparator)
	for _, pending := range reg.Pending() {
		if pending.Kind.Name == platformDeploymentKind.Name && strings.HasPrefix(pending.ID, prefix) {
			reg.Deregister(platformDeploymentKind, pending.ID)
		}
	}
	return nil
}

func isLastProjectValidation(resp *httpx.Response) bool {
	return resp != nil && controlplane.IsLastProjectRetention(resp.StatusCode, resp.Body)
}

func (s *Steps) registerPlatformDeployment(ctx context.Context, collection, handle, deploymentID, gatewayID string) error {
	reg, err := cleanup.Of(ctx)
	if err != nil {
		return err
	}
	if err := reg.RegisterDeleter(platformDeploymentKind, func(ctx context.Context, res cleanup.Resource) error {
		return s.undeployPlatformDeployment(ctx, res.ID)
	}); err != nil {
		return err
	}
	id := strings.Join([]string{collection, handle, deploymentID, gatewayID}, platformDeploymentSeparator)
	return reg.Register(cleanup.Resource{Kind: platformDeploymentKind, ID: id, Actor: "admin", Description: "deployed via platform-api"})
}

// undeployPlatformDeployment undeploys the deployment a cleanup record names. A deployment that
// is already not active, such as one that failed on a gateway no runtime serves or one the
// scenario undeployed itself, has nothing left to undeploy.
func (s *Steps) undeployPlatformDeployment(ctx context.Context, record string) error {
	parts := strings.Split(record, platformDeploymentSeparator)
	if len(parts) != 4 {
		return fmt.Errorf("invalid platform deployment cleanup record")
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	path := "/" + parts[0] + "/" + parts[1] + "/deployments/" + parts[2] + "/undeploy?gatewayId=" + parts[3]
	resp, err := s.client.Do(ctx, httpx.Request{Method: http.MethodPost, URL: base + apiBase + path,
		Headers: map[string]string{"Authorization": "Bearer " + bearer}}, 0, 0)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusNotFound && !resp.Succeeded() && !isDeploymentNotActive(resp) {
		return fmt.Errorf("undeploying platform resource: %s", resp.Describe())
	}
	return nil
}

func isDeploymentNotActive(resp *httpx.Response) bool {
	if resp == nil || resp.StatusCode != http.StatusConflict {
		return false
	}
	var body struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(resp.Body, &body) == nil && body.Code == "DEPLOYMENT_NOT_ACTIVE"
}

// authed resolves the control plane's base URL and a fresh admin bearer token together,
// since every call below needs both.
func (s *Steps) authed(ctx context.Context) (base, bearer string, err error) {
	base, err = s.baseURL()
	if err != nil {
		return "", "", err
	}
	bearer, err = s.bearer(ctx, base)
	if err != nil {
		return "", "", fmt.Errorf("authenticating to the control plane: %w", err)
	}
	return base, bearer, nil
}

// postJSON issues one authenticated JSON POST against the control plane and decodes the
// response into out when the call succeeds. out may be nil when the response body is not
// needed.
func (s *Steps) postJSON(ctx context.Context, base, bearer, path string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(ctx, httpx.Request{
		Method:      http.MethodPost,
		URL:         base + apiBase + path,
		Headers:     map[string]string{"Authorization": "Bearer " + bearer},
		Body:        body,
		ContentType: "application/json",
	}, 0, 0)
	if err != nil {
		return fmt.Errorf("POST %s: %w", path, err)
	}
	if !resp.Succeeded() {
		return fmt.Errorf("POST %s failed: %s", path, resp.Describe())
	}
	if out != nil {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return fmt.Errorf("decoding response from POST %s: %w", path, err)
		}
	}
	return nil
}

// createSecret creates a GENERIC secret in platform-api under the given handle. The value
// and display name are arbitrary - only the handle is asserted on downstream.
func (s *Steps) createSecret(ctx context.Context, handle string) error {
	resolvedHandle, err := stepscommon.Expand(ctx, handle)
	if err != nil {
		return err
	}
	return s.createSecretValued(ctx, resolvedHandle, "test-value-"+resolvedHandle)
}

// createSecretValued creates a GENERIC secret under the given handle holding value and registers
// it for cleanup.
func (s *Steps) createSecretValued(ctx context.Context, handle, value string) error {
	resolvedHandle, err := stepscommon.Expand(ctx, handle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	for _, kv := range [][2]string{
		{"id", resolvedHandle},
		{"displayName", resolvedHandle},
		{"value", value},
		{"type", "GENERIC"},
	} {
		if err := mw.WriteField(kv[0], kv[1]); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}

	resp, err := s.client.Do(ctx, httpx.Request{
		Method: http.MethodPost,
		URL:    base + apiBase + "/secrets",
		Headers: map[string]string{
			"Authorization": "Bearer " + bearer,
			"Content-Type":  mw.FormDataContentType(),
		},
		Body: buf.Bytes(),
	}, 0, 0)
	if err != nil {
		return fmt.Errorf("creating control-plane secret %q: %w", resolvedHandle, err)
	}
	if !resp.Succeeded() {
		return fmt.Errorf("creating control-plane secret %q: %s", resolvedHandle, resp.Describe())
	}
	return s.registerPlatformResource(ctx, platformSecretKind, resolvedHandle, "/secrets")
}

// createGraphQLAPI creates a GraphQL API with an inline schema. The control plane accepts a
// GraphQL API only as a multipart form whose metadata part carries the definition.
func (s *Steps) createGraphQLAPI(ctx context.Context, id, projectHandle, apiContext string) error {
	resolved := make([]string, 3)
	for i, value := range []string{id, projectHandle, apiContext} {
		expanded, err := stepscommon.Expand(ctx, value)
		if err != nil {
			return err
		}
		resolved[i] = expanded
	}
	resolvedID, resolvedProject, resolvedContext := resolved[0], resolved[1], resolved[2]
	metadata, err := json.Marshal(map[string]any{
		"id":           resolvedID,
		"displayName":  resolvedID,
		"context":      resolvedContext,
		"version":      "v1",
		"projectId":    resolvedProject,
		"upstream":     map[string]any{"main": map[string]any{"url": "http://testbench:3017/graphql"}},
		"schemaSource": "inline",
		"sdl":          "type Query { hello: String }",
	})
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	if err := mw.WriteField("metadata", string(metadata)); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	resp, err := s.client.Do(ctx, httpx.Request{
		Method: http.MethodPost,
		URL:    base + apiBase + "/graphql-apis",
		Headers: map[string]string{
			"Authorization": "Bearer " + bearer,
			"Content-Type":  mw.FormDataContentType(),
		},
		Body: buf.Bytes(),
	}, 0, 0)
	if err != nil {
		return fmt.Errorf("creating control-plane GraphQL API %q: %w", resolvedID, err)
	}
	if !resp.Succeeded() {
		return fmt.Errorf("creating control-plane GraphQL API %q: %s", resolvedID, resp.Describe())
	}
	return s.registerPlatformResource(ctx, platformGraphQLAPIKind, resolvedID, "/graphql-apis")
}

// secretPlaceholder is the template literal the gateway controller resolves on demand at
// deploy time by fetching the named secret's value.
func secretPlaceholder(handle string) string {
	return `{{ secret "` + handle + `" }}`
}

// createLLMProvider creates an LLM provider via platform-api at a caller-owned context.
// secretHandle may be empty, for a plain provider (e.g. the base provider an LLM proxy references).
func (s *Steps) createLLMProvider(ctx context.Context, id, resourceContext, template, secretHandle string) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedContext, err := stepscommon.Expand(ctx, resourceContext)
	if err != nil {
		return err
	}
	resolvedTemplate, err := stepscommon.Expand(ctx, template)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	upstream := map[string]any{"url": "http://testbench:3000"}
	if secretHandle != "" {
		resolvedSecret, err := stepscommon.Expand(ctx, secretHandle)
		if err != nil {
			return err
		}
		upstream["auth"] = map[string]any{
			"type":   "api-key",
			"header": "Authorization",
			"value":  secretPlaceholder(resolvedSecret),
		}
	}

	if err := s.postJSON(ctx, base, bearer, "/llm-providers", map[string]any{
		"id":          resolvedID,
		"displayName": resolvedID,
		"version":     "v1.0",
		"context":     resolvedContext,
		"template":    resolvedTemplate,
		"upstream":    map[string]any{"main": upstream},
		"accessControl": map[string]any{
			"mode": "allow_all",
		},
	}, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformProviderKind, resolvedID, "/llm-providers")
}

// createLLMProxy creates an LLM proxy at a caller-owned context referencing an already-deployed
// provider by id, with its auth override set to a secret placeholder.
func (s *Steps) createLLMProxy(ctx context.Context, id, projectHandle, resourceContext, providerID, secretHandle string) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedProject, err := stepscommon.Expand(ctx, projectHandle)
	if err != nil {
		return err
	}
	resolvedContext, err := stepscommon.Expand(ctx, resourceContext)
	if err != nil {
		return err
	}
	resolvedProvider, err := stepscommon.Expand(ctx, providerID)
	if err != nil {
		return err
	}
	resolvedSecret, err := stepscommon.Expand(ctx, secretHandle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	if err := s.postJSON(ctx, base, bearer, "/llm-proxies", map[string]any{
		"id":          resolvedID,
		"displayName": resolvedID,
		"version":     "v1.0",
		"projectId":   resolvedProject,
		"context":     resolvedContext,
		"provider": map[string]any{
			"id": resolvedProvider,
			"auth": map[string]any{
				"type":   "api-key",
				"header": "Authorization",
				"value":  secretPlaceholder(resolvedSecret),
			},
		},
	}, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformProxyKind, resolvedID, "/llm-proxies")
}

// createMCPProxy creates an MCP proxy at a caller-owned context whose upstream auth value embeds
// a secret placeholder.
func (s *Steps) createMCPProxy(ctx context.Context, id, resourceContext, secretHandle string) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedContext, err := stepscommon.Expand(ctx, resourceContext)
	if err != nil {
		return err
	}
	resolvedSecret, err := stepscommon.Expand(ctx, secretHandle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	if err := s.postJSON(ctx, base, bearer, "/mcp-proxies", map[string]any{
		"id":             resolvedID,
		"displayName":    resolvedID,
		"version":        "v1.0",
		"context":        resolvedContext,
		"mcpSpecVersion": "2025-06-18",
		"upstream": map[string]any{
			"main": map[string]any{
				"url": "http://testbench:3009",
				"auth": map[string]any{
					"type":   "api-key",
					"header": "Authorization",
					"value":  secretPlaceholder(resolvedSecret),
				},
			},
		},
	}, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformMCPKind, resolvedID, "/mcp-proxies")
}

// createMCPProxySpecVersions creates an MCP proxy declaring several MCP revisions, which is the
// form a dual-era server needs: mcpSpecVersion holds one and cannot describe such a server.
// versions is a comma-separated list, so a feature table reads as a list rather than as JSON.
// An empty projectHandle leaves the proxy outside any project.
func (s *Steps) createMCPProxySpecVersions(ctx context.Context, id, projectHandle, resourceContext, versions string) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedProject, err := stepscommon.Expand(ctx, projectHandle)
	if err != nil {
		return err
	}
	resolvedContext, err := stepscommon.Expand(ctx, resourceContext)
	if err != nil {
		return err
	}
	resolvedVersions, err := stepscommon.Expand(ctx, versions)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	// The deprecated scalar is deliberately absent: platform-api rejects a request that sets
	// both forms, since the two could disagree about what the proxy serves.
	payload := map[string]any{
		"id":              resolvedID,
		"displayName":     resolvedID,
		"version":         "v1.0",
		"context":         resolvedContext,
		"mcpSpecVersions": strings.Split(resolvedVersions, ","),
		"upstream": map[string]any{
			"main": map[string]any{"url": "http://testbench:3009/mcp"},
		},
	}
	if resolvedProject != "" {
		payload["projectId"] = resolvedProject
	}
	if err := s.postJSON(ctx, base, bearer, "/mcp-proxies", payload, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformMCPKind, resolvedID, "/mcp-proxies")
}

// fetchMCPServerInfo runs the discovery probe the portal runs behind "Verify connection", and
// keeps the versions it reported for the assertion step below.
func (s *Steps) fetchMCPServerInfo(ctx context.Context, url string) error {
	resolvedURL, err := stepscommon.Expand(ctx, url)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	var fetched struct {
		SupportedVersions []string `json:"supportedVersions"`
	}
	if err := s.postJSON(ctx, base, bearer, "/mcp-proxies/fetch-server-info",
		map[string]any{"url": resolvedURL}, &fetched); err != nil {
		return err
	}
	return tcontext.Set(ctx, keyFetchedSpecVersions, strings.Join(fetched.SupportedVersions, ","))
}

// fetchedServerInfoReportsVersion asserts the probe learnt a revision from the server itself.
// Which revisions a server names is its own property, so the assertion is membership rather
// than the whole list.
func (s *Steps) fetchedServerInfoReportsVersion(ctx context.Context, version string) error {
	stored, found := tcontext.Get(ctx, keyFetchedSpecVersions)
	if !found {
		return fmt.Errorf("no MCP server info has been fetched in this scenario")
	}
	reported, ok := stored.(string)
	if !ok {
		return fmt.Errorf("fetched MCP spec versions are %T, want a string", stored)
	}
	if !slices.Contains(strings.Split(reported, ","), version) {
		return fmt.Errorf("fetched MCP server info reports versions %q, want one of them to be %q",
			reported, version)
	}
	return nil
}

// createRestAPIUpstreamSecret creates a REST API whose upstream auth value embeds a secret
// placeholder.
func (s *Steps) createRestAPIUpstreamSecret(ctx context.Context, id, projectHandle, apiContext, secretHandle string) error {
	resolvedSecret, err := stepscommon.Expand(ctx, secretHandle)
	if err != nil {
		return err
	}
	return s.createRestAPIWithSecret(ctx, id, projectHandle, apiContext, nil, map[string]any{
		"url": "http://testbench:3000",
		"auth": map[string]any{
			"type":   "api-key",
			"header": "Authorization",
			"value":  secretPlaceholder(resolvedSecret),
		},
	})
}

// createRestAPIPolicySecret creates a REST API with one operation carrying a set-headers
// policy whose header value embeds a secret placeholder, nested under
// operations[].request.policies[].params rather than the upstream auth block.
func (s *Steps) createRestAPIPolicySecret(ctx context.Context, id, projectHandle, apiContext, secretHandle string) error {
	resolvedSecret, err := stepscommon.Expand(ctx, secretHandle)
	if err != nil {
		return err
	}
	operations := []map[string]any{
		{
			"request": map[string]any{
				"method": "GET",
				"path":   "/",
				"policies": []map[string]any{
					{
						"name":    "set-headers",
						"version": "v1",
						"params": map[string]any{
							"request": map[string]any{
								"headers": []map[string]any{
									{"name": "X-Api-Token", "value": secretPlaceholder(resolvedSecret)},
								},
							},
						},
					},
				},
			},
		},
	}
	return s.createRestAPIWithSecret(ctx, id, projectHandle, apiContext, operations, map[string]any{
		"url": "http://testbench:3000",
	})
}

// createRestAPIPlain creates a plain REST API via platform-api, with one GET /health
// operation routed to testbench - no secret involved.
func (s *Steps) createRestAPIPlain(ctx context.Context, id, projectHandle, apiContext string) error {
	operations := []map[string]any{
		{"request": map[string]any{"method": "GET", "path": "/health"}},
	}
	return s.createRestAPIWithSecret(ctx, id, projectHandle, apiContext, operations, map[string]any{
		"url": "http://testbench:3000",
	})
}

// createRestAPIKeyAuth creates the plain REST API guarded by api-key-auth on the apiKeyHeader,
// so a key issued through the control plane can be proven to authenticate at the gateway.
func (s *Steps) createRestAPIKeyAuth(ctx context.Context, id, projectHandle, apiContext string) error {
	operations := []map[string]any{
		{"request": map[string]any{"method": "GET", "path": "/health"}},
	}
	policies := []map[string]any{
		{"name": "api-key-auth", "version": "v1", "params": map[string]any{"key": apiKeyHeader, "in": "header"}},
	}
	return s.createRestAPI(ctx, id, projectHandle, apiContext, operations, map[string]any{
		"main": map[string]any{"url": "http://testbench:3000"},
	}, policies)
}

// createRestAPISandbox creates a REST API with main and sandbox upstreams and one GET /whoami
// operation: testbench answers it with path /whoami on main, and with environment sandbox and
// path /sandbox/whoami on the sandbox upstream.
func (s *Steps) createRestAPISandbox(ctx context.Context, id, projectHandle, apiContext string) error {
	operations := []map[string]any{
		{"request": map[string]any{"method": "GET", "path": "/whoami"}},
	}
	return s.createRestAPI(ctx, id, projectHandle, apiContext, operations, map[string]any{
		"main":    map[string]any{"url": "http://testbench:3000"},
		"sandbox": map[string]any{"url": "http://testbench:3000/sandbox"},
	}, nil)
}

// createRestAPIWithSecret creates a REST API via platform-api with the given upstream block
// and, optionally, operations. Despite the name, this is the general REST API creation path -
// createRestAPIPlain also uses it, with no secret placeholder anywhere in its payload.
func (s *Steps) createRestAPIWithSecret(
	ctx context.Context, id, projectHandle, apiContext string, operations []map[string]any, upstreamMain map[string]any,
) error {
	return s.createRestAPI(ctx, id, projectHandle, apiContext, operations, map[string]any{"main": upstreamMain}, nil)
}

// createRestAPI is createRestAPIWithSecret with optional API-level policies, taking the whole
// upstream block (main, and sandbox when the API has one).
func (s *Steps) createRestAPI(
	ctx context.Context, id, projectHandle, apiContext string, operations []map[string]any, upstream map[string]any,
	policies []map[string]any,
) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedProject, err := stepscommon.Expand(ctx, projectHandle)
	if err != nil {
		return err
	}
	resolvedContext, err := stepscommon.Expand(ctx, apiContext)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	payload := map[string]any{
		"displayName": resolvedID,
		"context":     resolvedContext,
		"version":     "v1",
		"projectId":   resolvedProject,
		"upstream":    upstream,
	}
	if operations != nil {
		payload["operations"] = operations
	}
	if policies != nil {
		payload["policies"] = policies
	}

	var created struct {
		ID     string `json:"id"`
		Handle string `json:"handle"`
		UUID   string `json:"uuid"`
	}
	if err := s.postJSON(ctx, base, bearer, "/rest-apis", payload, &created); err != nil {
		return err
	}
	handle := created.Handle
	if handle == "" {
		handle = created.ID
	}
	if handle == "" {
		handle = created.UUID
	}
	if handle != resolvedID && handle != "" {
		return fmt.Errorf("control plane assigned REST API handle %q, expected %q — a later deploy/verify step would address the wrong resource", handle, resolvedID)
	}
	return s.registerPlatformResource(ctx, platformRESTAPIKind, resolvedID, "/rest-apis")
}

// blockGatewayHandle is the handle the block's own gateway registers under (see
// core/catalog/platformapi's provisionGatewayRegistration).
const blockGatewayHandle = "it-gateway"

// gatewayUUID returns the control-plane identifier of the block's own gateway - its "id"
// (literally blockGatewayHandle), falling back to "uuid" in case a future control-plane
// version reports a distinct server-assigned one there instead. It is fetched by handle
// rather than taken from the gateway list, because scenarios in the same block register
// gateways of their own.
func (s *Steps) gatewayUUID(ctx context.Context, base, bearer string) (string, error) {
	resp, err := s.get(ctx, base, bearer, "/gateways/"+blockGatewayHandle)
	if err != nil {
		return "", fmt.Errorf("fetching the block's control-plane gateway: %w", err)
	}
	if !resp.Succeeded() {
		return "", fmt.Errorf("fetching the block's control-plane gateway: %s", resp.Describe())
	}
	var gateway struct {
		ID   string `json:"id"`
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal(resp.Body, &gateway); err != nil {
		return "", fmt.Errorf("decoding the block's control-plane gateway: %w", err)
	}
	if gateway.ID != "" {
		return gateway.ID, nil
	}
	if gateway.UUID != "" {
		return gateway.UUID, nil
	}
	return "", fmt.Errorf("the block's control-plane gateway has no id or uuid: %s", resp.Text())
}

func gatewayHandleAt(word string) (string, error) {
	switch word {
	case "first":
		return "it-gateway-1", nil
	case "second":
		return "it-gateway-2", nil
	default:
		return "", fmt.Errorf("unknown gateway ordinal %q", word)
	}
}

func (s *Steps) gatewayUUIDAt(ctx context.Context, base, bearer, word string) (string, error) {
	handle, err := gatewayHandleAt(word)
	if err != nil {
		return "", err
	}
	resp, err := s.get(ctx, base, bearer, "/gateways")
	if err != nil {
		return "", err
	}
	if !resp.Succeeded() {
		return "", fmt.Errorf("listing control-plane gateways: %s", resp.Describe())
	}
	var doc struct {
		List []struct {
			ID   string `json:"id"`
			UUID string `json:"uuid"`
		} `json:"list"`
	}
	if err := json.Unmarshal(resp.Body, &doc); err != nil {
		return "", err
	}
	for _, gateway := range doc.List {
		if gateway.ID == handle {
			if gateway.UUID != "" {
				return gateway.UUID, nil
			}
			return gateway.ID, nil
		}
	}
	return "", fmt.Errorf("control plane has no registered gateway with handle %q", handle)
}

// deployArtifact deploys an already-created artifact to the block's gateway, discarding the
// deployment id. A REST API must first be attached to the gateway via a separate call; every
// other kind deploys directly.
func (s *Steps) deployArtifact(ctx context.Context, kind, handle string) error {
	_, err := s.deployArtifactID(ctx, kind, handle)
	return err
}

// deployArtifactAndStore deploys an artifact and stores the resulting deployment id, for a
// later undeploy call to reference.
func (s *Steps) deployArtifactAndStore(ctx context.Context, kind, handle, storeAs string) error {
	id, err := s.deployArtifactID(ctx, kind, handle)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, storeAs, id)
}

func (s *Steps) deployArtifactID(ctx context.Context, kind, handle string) (string, error) {
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return "", err
	}
	gatewayID, err := s.gatewayUUID(ctx, base, bearer)
	if err != nil {
		return "", err
	}
	return s.deployArtifactToGateway(ctx, kind, handle, base, bearer, gatewayID)
}

func (s *Steps) deployArtifactToGateway(ctx context.Context, kind, handle, base, bearer, gatewayID string) (string, error) {
	resolvedKind, err := stepscommon.Expand(ctx, kind)
	if err != nil {
		return "", err
	}
	resolvedHandle, err := stepscommon.Expand(ctx, handle)
	if err != nil {
		return "", err
	}
	collection, ok := deployPaths[resolvedKind]
	if !ok {
		return "", fmt.Errorf("unknown artifact kind %q for control-plane deployment", resolvedKind)
	}
	// A proxy routes through its provider, so the provider goes to the same gateway first.
	if provider, ok := deployableBase(ctx, resolvedHandle); ok && resolvedKind == "LlmProxy" {
		if _, err := s.deployArtifactToGateway(ctx, "LlmProvider", provider, base, bearer, gatewayID); err != nil {
			return "", fmt.Errorf("deploying the base provider of LLM proxy %q: %w", resolvedHandle, err)
		}
	}

	if resolvedKind == "RestApi" {
		// The attach endpoint takes a JSON array of gateway references, not a bare object. A
		// redeploy attaches the same gateway again - the control plane treats this as a no-op
		// rather than a conflict, since re-attaching what is already attached carries no new
		// information.
		if err := s.postJSON(ctx, base, bearer, "/"+collection+"/"+resolvedHandle+"/gateways",
			[]map[string]string{{"gatewayId": gatewayID}}, nil); err != nil {
			return "", fmt.Errorf("attaching gateway to REST API %q: %w", resolvedHandle, err)
		}
	}

	deploymentName, err := unique.Unique(ctx, "dep")
	if err != nil {
		return "", err
	}
	var deployed struct {
		DeploymentID string `json:"deploymentId"`
	}
	if err := s.postJSON(ctx, base, bearer, "/"+collection+"/"+resolvedHandle+"/deployments", map[string]any{
		"name":      deploymentName,
		"base":      "current",
		"gatewayId": gatewayID,
	}, &deployed); err != nil {
		return "", fmt.Errorf("deploying %s %q: %w", resolvedKind, resolvedHandle, err)
	}
	if deployed.DeploymentID == "" {
		return "", fmt.Errorf("deploying %s %q: control plane returned no deployment id", resolvedKind, resolvedHandle)
	}
	if err := s.registerPlatformDeployment(ctx, collection, resolvedHandle, deployed.DeploymentID, gatewayID); err != nil {
		return "", err
	}
	return deployed.DeploymentID, nil
}

func (s *Steps) deployArtifactAt(ctx context.Context, kind, handle, word string) error {
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := s.gatewayUUIDAt(ctx, base, bearer, word)
	if err != nil {
		return err
	}
	_, err = s.deployArtifactToGateway(ctx, kind, handle, base, bearer, gatewayID)
	return err
}

func (s *Steps) deployArtifactAndStoreAt(ctx context.Context, kind, handle, word, storeAs string) error {
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := s.gatewayUUIDAt(ctx, base, bearer, word)
	if err != nil {
		return err
	}
	id, err := s.deployArtifactToGateway(ctx, kind, handle, base, bearer, gatewayID)
	if err != nil {
		return err
	}
	return tcontext.Set(ctx, storeAs, id)
}

// undeployRestAPI undeploys a REST API's deployment from the block's gateway.
func (s *Steps) undeployRestAPI(ctx context.Context, handle, deploymentID string) error {
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := s.gatewayUUID(ctx, base, bearer)
	if err != nil {
		return err
	}

	return s.undeployRestAPIFromGateway(ctx, handle, deploymentID, base, bearer, gatewayID)
}

func (s *Steps) undeployRestAPIAt(ctx context.Context, handle, deploymentID, word string) error {
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	gatewayID, err := s.gatewayUUIDAt(ctx, base, bearer, word)
	if err != nil {
		return err
	}
	return s.undeployRestAPIFromGateway(ctx, handle, deploymentID, base, bearer, gatewayID)
}

func (s *Steps) undeployRestAPIFromGateway(ctx context.Context, handle, deploymentID, base, bearer, gatewayID string) error {
	resolvedHandle, err := stepscommon.Expand(ctx, handle)
	if err != nil {
		return err
	}
	resolvedDeploymentID, err := stepscommon.Expand(ctx, deploymentID)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(ctx, httpx.Request{
		Method:  http.MethodPost,
		URL:     base + apiBase + "/rest-apis/" + resolvedHandle + "/deployments/" + resolvedDeploymentID + "/undeploy?gatewayId=" + gatewayID,
		Headers: map[string]string{"Authorization": "Bearer " + bearer},
	}, 0, 0)
	if err != nil {
		return fmt.Errorf("undeploying REST API %q: %w", resolvedHandle, err)
	}
	if !resp.Succeeded() {
		return fmt.Errorf("undeploying REST API %q: %s", resolvedHandle, resp.Describe())
	}
	return nil
}

// createSubscriptionPlan creates an ACTIVE, org-scoped subscription plan under the given
// handle, with one REQUEST_COUNT limit.
func (s *Steps) createSubscriptionPlan(ctx context.Context, handle string, count int, unit string) error {
	return s.createPlanWithStatus(ctx, handle, count, unit, "ACTIVE")
}

// createInactiveSubscriptionPlan creates a plan that exists but cannot be offered.
func (s *Steps) createInactiveSubscriptionPlan(ctx context.Context, handle string, count int, unit string) error {
	return s.createPlanWithStatus(ctx, handle, count, unit, "INACTIVE")
}

func (s *Steps) createPlanWithStatus(ctx context.Context, handle string, count int, unit, status string) error {
	resolvedHandle, err := stepscommon.Expand(ctx, handle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	if err := s.postJSON(ctx, base, bearer, "/subscription-plans", map[string]any{
		"id":          resolvedHandle,
		"displayName": resolvedHandle,
		"status":      status,
		"limits": []map[string]any{
			{"limitType": "REQUEST_COUNT", "timeUnit": strings.ToUpper(unit), "limitCount": count},
		},
	}, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformSubscriptionPlanKind, resolvedHandle, "/subscription-plans")
}

// createSecuredRestAPI creates a PUBLISHED REST API offering the given subscription plan,
// guarded by api-key-auth and subscription-validation - both attached at API level, so they
// apply to every path under the API's context regardless of any operation-level policy.
func (s *Steps) createSecuredRestAPI(ctx context.Context, id, projectHandle, apiContext, planHandle string) error {
	return s.createSecuredRestAPIOffering(ctx, id, projectHandle, apiContext, planHandle)
}

// createSecuredRestAPIWithTwoPlans creates the secured REST API offering both plans, so a publication
// draft of it can offer either: a draft offers only plans attached to its API.
func (s *Steps) createSecuredRestAPIWithTwoPlans(ctx context.Context, id, projectHandle, apiContext, firstPlan, secondPlan string) error {
	return s.createSecuredRestAPIOffering(ctx, id, projectHandle, apiContext, firstPlan, secondPlan)
}

func (s *Steps) createSecuredRestAPIOffering(ctx context.Context, id, projectHandle, apiContext string, planHandles ...string) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedProject, err := stepscommon.Expand(ctx, projectHandle)
	if err != nil {
		return err
	}
	resolvedContext, err := stepscommon.Expand(ctx, apiContext)
	if err != nil {
		return err
	}
	resolvedPlans := make([]string, 0, len(planHandles))
	for _, planHandle := range planHandles {
		resolvedPlan, err := stepscommon.Expand(ctx, planHandle)
		if err != nil {
			return err
		}
		resolvedPlans = append(resolvedPlans, resolvedPlan)
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	if err := s.postJSON(ctx, base, bearer, "/rest-apis", map[string]any{
		"displayName":       resolvedID,
		"context":           resolvedContext,
		"version":           "v1",
		"projectId":         resolvedProject,
		"lifeCycleStatus":   "PUBLISHED",
		"subscriptionPlans": resolvedPlans,
		"upstream":          map[string]any{"main": map[string]any{"url": "http://testbench:3000"}},
		"policies": []map[string]any{
			{"name": "api-key-auth", "version": "v1", "params": map[string]any{"key": apiKeyHeader, "in": "header"}},
			{"name": "subscription-validation", "version": "v1", "params": map[string]any{"subscriptionKeyHeader": subscriptionKeyHeader}},
		},
	}, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformSecuredAPIKind, resolvedID, "/rest-apis")
}

// createApplication creates a GenAI application under the given project.
func (s *Steps) createApplication(ctx context.Context, id, projectHandle string) error {
	resolvedID, err := stepscommon.Expand(ctx, id)
	if err != nil {
		return err
	}
	resolvedProject, err := stepscommon.Expand(ctx, projectHandle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	if err := s.postJSON(ctx, base, bearer, "/applications", map[string]any{
		"id":          resolvedID,
		"displayName": resolvedID,
		"projectId":   resolvedProject,
		"type":        "genai",
	}, nil); err != nil {
		return err
	}
	return s.registerPlatformResource(ctx, platformApplicationKind, resolvedID, "/applications")
}

// createSubscription subscribes an application to a REST API under a plan, storing the
// minted subscription token - the raw value the Subscription-Key header must carry, returned
// only on creation.
func (s *Steps) createSubscription(ctx context.Context, apiHandle, appHandle, planHandle, storeAs string) error {
	resolvedAPI, err := stepscommon.Expand(ctx, apiHandle)
	if err != nil {
		return err
	}
	resolvedApp, err := stepscommon.Expand(ctx, appHandle)
	if err != nil {
		return err
	}
	resolvedPlan, err := stepscommon.Expand(ctx, planHandle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}

	var created struct {
		SubscriptionToken string `json:"subscriptionToken"`
	}
	if err := s.postJSON(ctx, base, bearer, "/subscriptions", map[string]any{
		"artifactId":         resolvedAPI,
		"kind":               "RestApi",
		"subscriberId":       "e2e-subscriber",
		"applicationId":      resolvedApp,
		"subscriptionPlanId": resolvedPlan,
	}, &created); err != nil {
		return err
	}
	if created.SubscriptionToken == "" {
		return fmt.Errorf("control plane returned no subscription token for API %q", resolvedAPI)
	}
	return tcontext.Set(ctx, storeAs, created.SubscriptionToken)
}

// issueAPIKey supplies the plaintext key value to platform-api, which hashes and broadcasts
// it to the gateways where the API is deployed. The response never carries the secret back,
// so the caller must retain the value it supplied - keyValue is expected to already be a
// generated, unique context value the invoking step reuses as the API-Key header.
func (s *Steps) issueAPIKey(ctx context.Context, keyValue, apiHandle string) error {
	resolvedKey, err := stepscommon.Expand(ctx, keyValue)
	if err != nil {
		return err
	}
	resolvedAPI, err := stepscommon.Expand(ctx, apiHandle)
	if err != nil {
		return err
	}
	base, bearer, err := s.authed(ctx)
	if err != nil {
		return err
	}
	return s.postJSON(ctx, base, bearer, "/rest-apis/"+resolvedAPI+"/api-keys", map[string]any{
		"displayName": "key-" + resolvedAPI,
		"apiKey":      resolvedKey,
	}, nil)
}
