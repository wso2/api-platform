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

package handler

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/middleware"
	"github.com/wso2/api-platform/platform-api/internal/service"
)

// Each handler that records the acting user refuses the request when that user
// cannot be resolved, before it reaches its service (left nil here).
func TestHandlersRefuseARequestWhoseActorCannotBeResolved(t *testing.T) {
	identity := service.NewIdentityService(oaIdentityRepo{err: errors.New("identity store down")})

	llmProvider := &LLMProviderDeploymentHandler{identity: identity}
	llmProxy := &LLMProxyDeploymentHandler{identity: identity}
	mcp := &MCPProxyDeploymentHandler{identity: identity}
	app := &ApplicationHandler{identity: identity}
	webhook := &WebhookSecretHandler{identity: identity}
	graphql := &GraphQLAPIDeploymentHandler{identity: identity}
	gateway := &GatewayHandler{identity: identity}
	agent := &AgentProxyDeploymentHandler{identity: identity}
	meters := &MonetizationHandler{identity: identity}
	llm := &LLMHandler{identity: identity}

	cases := []struct {
		name   string
		method string
		body   string
		call   func(http.ResponseWriter, *http.Request) error
	}{
		{"undeploy LLM provider", http.MethodPost, "", llmProvider.UndeployLLMProviderDeployment},
		{"restore LLM provider", http.MethodPost, "", llmProvider.RestoreLLMProviderDeployment},
		{"delete LLM provider deployment", http.MethodDelete, "", llmProvider.DeleteLLMProviderDeployment},
		{"undeploy LLM proxy", http.MethodPost, "", llmProxy.UndeployLLMProxyDeployment},
		{"restore LLM proxy", http.MethodPost, "", llmProxy.RestoreLLMProxyDeployment},
		{"delete LLM proxy deployment", http.MethodDelete, "", llmProxy.DeleteLLMProxyDeployment},
		{"undeploy MCP proxy", http.MethodPost, "", mcp.UndeployMCPProxyDeployment},
		{"restore MCP proxy", http.MethodPost, "", mcp.RestoreMCPProxyDeployment},
		{"delete MCP proxy deployment", http.MethodDelete, "", mcp.DeleteMCPProxyDeployment},
		{"link artifacts to an application", http.MethodPost, `{"associations":[{"id":"orders"}]}`, app.AddApplicationAssociations},
		{"unlink an artifact from an application", http.MethodDelete, "", app.RemoveApplicationAssociation},
		{"delete a webhook secret", http.MethodDelete, "", webhook.Delete},
		{"delete a GraphQL deployment", http.MethodDelete, "", graphql.DeleteGraphQLAPIDeployment},
		{"delete a custom policy", http.MethodDelete, "", gateway.DeleteCustomPolicy},
		{"undeploy an Agent proxy", http.MethodPost, "", agent.UndeployDeployment},
		{"restore an Agent proxy", http.MethodPost, "", agent.RestoreDeployment},
		{"delete an Agent proxy deployment", http.MethodDelete, "", agent.DeleteDeployment},
		{"delete a meter", http.MethodDelete, "", meters.DeleteMeter},
		{"delete an LLM provider template version", http.MethodDelete, "", llm.DeleteLLMProviderTemplateVersion},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			for _, name := range []string{"providerId", "proxyId", "mcpProxyId", "deploymentId", "applicationId",
				"associationId", "secretId", "handle", "apiId", "gatewayId", "policyName", "policyVersion",
				"agentProxyId", "meterId", "id", "templateId", "llmProviderId", "llmProxyId", "graphqlApiId",
				"gatewayCustomPolicyId", "version"} {
				r.SetPathValue(name, "x")
			}
			q := r.URL.Query()
			q.Set("gatewayId", "gw1")
			q.Set("version", "v1")
			r.URL.RawQuery = q.Encode()
			r = middleware.WithUserID(middleware.WithOrganization(r, "org-1"), "alice")

			err := tc.call(httptest.NewRecorder(), r)
			if err == nil || !apperror.Internal.Is(err) {
				t.Fatalf("error = %v, want an internal error from the failed identity lookup", err)
			}
		})
	}
}
