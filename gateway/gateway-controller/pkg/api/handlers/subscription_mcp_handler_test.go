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

package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

const mcpProxyUUID = "0000-mcp-proxy-0000-000000000000"

// seedMCPProxy stores an MCP proxy as the database returns it, with only its source configuration.
func seedMCPProxy(t *testing.T, server *APIServer, handle string, plans *[]string) *models.StoredConfig {
	t.Helper()
	proxy := api.MCPProxyConfiguration{
		ApiVersion: api.MCPProxyConfigurationApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.MCPProxyConfigurationKindMcp,
		Metadata:   api.Metadata{Name: handle},
		Spec:       api.MCPProxyConfigData{DisplayName: "Docs MCP", Version: "v1.0", SubscriptionPlans: plans},
	}
	cfg := &models.StoredConfig{
		UUID: mcpProxyUUID, Kind: models.KindMcp, Handle: handle, DisplayName: "Docs MCP", Version: "v1.0",
		SourceConfiguration: proxy, DesiredState: models.StateDeployed,
	}
	require.NoError(t, server.db.SaveConfig(cfg))
	return cfg
}

func newMCPSubscriptionTestServer(t *testing.T, plans *[]string) *APIServer {
	t.Helper()
	server := createTestAPIServer()
	attachTestEventHub(server, &mockEventHub{}, "test-gateway")
	seedMCPProxy(t, server, "docs-mcp", plans)
	seedNamedSubscriptionPlan(t, server, "plan-gold", "Gold", models.SubscriptionPlanStatusActive)
	seedNamedSubscriptionPlan(t, server, "plan-silver", "Silver", models.SubscriptionPlanStatusActive)
	return server
}

func listSubscriptionsFor(t *testing.T, server *APIServer, apiID string) (int, []api.SubscriptionResponse) {
	t.Helper()
	w, r := createTestContext("GET", "/subscriptions?apiId="+apiID, nil)
	server.ListSubscriptions(w, r, api.ListSubscriptionsParams{ApiId: &apiID})
	if w.Code != http.StatusOK {
		return w.Code, nil
	}
	var list api.SubscriptionListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &list))
	if list.Subscriptions == nil {
		return w.Code, nil
	}
	return w.Code, *list.Subscriptions
}

// MCP proxy subscriptions go through the same lifecycle as REST API ones.
func TestMCPSubscription_Lifecycle(t *testing.T) {
	server := newMCPSubscriptionTestServer(t, &[]string{"Gold", "Silver"})

	code, byHandle := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: "docs-mcp", SubscriptionToken: "mcp-token-1", SubscriptionPlanId: ptr("plan-gold"), ExternalRefId: ptr("mcp-sub-1"),
	})
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, mcpProxyUUID, *byHandle.ApiId)

	code, byID := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: mcpProxyUUID, SubscriptionToken: "mcp-token-2", ExternalRefId: ptr("mcp-sub-2"),
	})
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, mcpProxyUUID, *byID.ApiId)

	code, listed := listSubscriptionsFor(t, server, "docs-mcp")
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, listed, 2)

	code, revoked := updateSubscriptionViaHandler(t, server, "mcp-sub-1", `{"status":"INACTIVE"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, api.SubscriptionResponseStatus("INACTIVE"), *revoked.Status)

	code, resumed := updateSubscriptionViaHandler(t, server, "mcp-sub-1", `{"status":"ACTIVE"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, api.SubscriptionResponseStatus("ACTIVE"), *resumed.Status)

	code, moved := updateSubscriptionViaHandler(t, server, "mcp-sub-1", `{"subscriptionPlanId":"plan-silver","subscriptionToken":"mcp-token-1b"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "plan-silver", *moved.SubscriptionPlanId)

	w, r := createTestContext("DELETE", "/subscriptions/mcp-sub-1", nil)
	server.DeleteSubscription(w, r, "mcp-sub-1")
	require.Equal(t, http.StatusNoContent, w.Code)
	code, _ = getSubscriptionViaHandler(t, server, "mcp-sub-1")
	assert.Equal(t, http.StatusNotFound, code)
}

// An MCP proxy that lists plans accepts only those; one that lists none accepts any active plan.
func TestMCPSubscription_PlanMustBeOffered(t *testing.T) {
	server := newMCPSubscriptionTestServer(t, &[]string{"Gold"})

	code, body := postSubscription(t, server, "application/json",
		[]byte(`{"apiId":"docs-mcp","subscriptionToken":"mcp-token-s","subscriptionPlanId":"plan-silver"}`))
	require.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, errorMessage(t, body), `"Silver" is not enabled for this API, MCP proxy or Agent`)

	code, _ = createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: "docs-mcp", SubscriptionToken: "mcp-token-g", SubscriptionPlanId: ptr("plan-gold"), ExternalRefId: ptr("mcp-sub-g"),
	})
	require.Equal(t, http.StatusCreated, code)
	code, raw := putSubscription(t, server, "mcp-sub-g", "application/json", []byte(`{"subscriptionPlanId":"plan-silver"}`))
	require.Equal(t, http.StatusBadRequest, code, string(raw))

	open := newMCPSubscriptionTestServer(t, nil)
	code, _ = createSubscriptionViaHandler(t, open, api.SubscriptionCreateRequest{
		ApiId: "docs-mcp", SubscriptionToken: "mcp-token-open", SubscriptionPlanId: ptr("plan-silver"),
	})
	assert.Equal(t, http.StatusCreated, code)
}

func TestSubscription_RefusesOtherKinds(t *testing.T) {
	server := newMCPSubscriptionTestServer(t, nil)
	require.NoError(t, server.db.SaveConfig(&models.StoredConfig{
		UUID: "0000-llm-provider-0000-000000000000", Kind: models.KindLlmProvider, Handle: "openai", DesiredState: models.StateDeployed,
	}))

	code, body := postSubscription(t, server, "application/json",
		[]byte(`{"apiId":"0000-llm-provider-0000-000000000000","subscriptionToken":"llm-token"}`))
	require.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, errorMessage(t, body), "is not a REST API, MCP proxy or Agent")

	code, body = postSubscription(t, server, "application/json", []byte(`{"apiId":"no-such-proxy","subscriptionToken":"x-token"}`))
	require.Equal(t, http.StatusNotFound, code)
	assert.Contains(t, errorMessage(t, body), "REST API, MCP proxy or Agent with identifier 'no-such-proxy' not found")
}

// A handle shared by a REST API and an MCP proxy resolves to the REST API, as it did before MCP proxies
// took subscriptions; the MCP proxy is still reached by its ID.
func TestSubscription_SharedHandlePrefersRestAPI(t *testing.T) {
	server := newMCPSubscriptionTestServer(t, nil)
	const restUUID = "0000-rest-docs-0000-000000000000"
	require.NoError(t, server.db.SaveConfig(&models.StoredConfig{
		UUID: restUUID, Kind: models.KindRestApi, Handle: "docs-mcp", DesiredState: models.StateDeployed,
	}))

	code, byHandle := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{ApiId: "docs-mcp", SubscriptionToken: "shared-token"})
	require.Equal(t, http.StatusCreated, code)
	require.NotNil(t, byHandle.ApiId)
	assert.Equal(t, restUUID, *byHandle.ApiId)

	code, byID := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{ApiId: mcpProxyUUID, SubscriptionToken: "by-id-token"})
	require.Equal(t, http.StatusCreated, code)
	require.NotNil(t, byID.ApiId)
	assert.Equal(t, mcpProxyUUID, *byID.ApiId)
}

const agentUUID = "0000-agent-0000-0000-000000000000"

// seedAgent stores an Agent as the database returns it, with the same configuration in both fields.
func seedAgent(t *testing.T, server *APIServer, uuid, handle string, plans *[]string) {
	t.Helper()
	upstream := "https://weather.internal/a2a"
	agent := api.AgentConfiguration{
		ApiVersion: api.AgentConfigurationApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.AgentConfigurationKindAgent,
		Metadata:   api.Metadata{Name: handle},
		Spec: api.AgentConfigData{
			DisplayName: "Weather Agent", Version: "v1.0", SubscriptionPlans: plans,
			Upstream: api.AgentConfigData_Upstream{Url: &upstream},
			A2a:      api.A2AConfig{ProtocolVersion: "1.0"},
		},
	}
	require.NoError(t, server.db.SaveConfig(&models.StoredConfig{
		UUID: uuid, Kind: models.KindAgent, Handle: handle, DisplayName: "Weather Agent", Version: "v1.0",
		Configuration: agent, SourceConfiguration: agent, DesiredState: models.StateDeployed,
	}))
}

// Agent subscriptions go through the same lifecycle as MCP proxy and REST API ones.
func TestAgentSubscription_Lifecycle(t *testing.T) {
	server := createTestAPIServer()
	attachTestEventHub(server, &mockEventHub{}, "test-gateway")
	seedAgent(t, server, agentUUID, "weather-agent", &[]string{"Gold", "Silver"})
	seedNamedSubscriptionPlan(t, server, "plan-gold", "Gold", models.SubscriptionPlanStatusActive)
	seedNamedSubscriptionPlan(t, server, "plan-silver", "Silver", models.SubscriptionPlanStatusActive)

	code, byHandle := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: "weather-agent", SubscriptionToken: "agent-token-1", SubscriptionPlanId: ptr("plan-gold"), ExternalRefId: ptr("agent-sub-1"),
	})
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, agentUUID, *byHandle.ApiId)

	code, byID := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: agentUUID, SubscriptionToken: "agent-token-2", ExternalRefId: ptr("agent-sub-2"),
	})
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, agentUUID, *byID.ApiId)

	code, listed := listSubscriptionsFor(t, server, "weather-agent")
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, listed, 2)

	code, revoked := updateSubscriptionViaHandler(t, server, "agent-sub-1", `{"status":"INACTIVE"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, api.SubscriptionResponseStatus("INACTIVE"), *revoked.Status)

	code, resumed := updateSubscriptionViaHandler(t, server, "agent-sub-1", `{"status":"ACTIVE"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, api.SubscriptionResponseStatus("ACTIVE"), *resumed.Status)

	code, moved := updateSubscriptionViaHandler(t, server, "agent-sub-1", `{"subscriptionPlanId":"plan-silver","subscriptionToken":"agent-token-1b"}`)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, "plan-silver", *moved.SubscriptionPlanId)

	w, r := createTestContext("DELETE", "/subscriptions/agent-sub-1", nil)
	server.DeleteSubscription(w, r, "agent-sub-1")
	require.Equal(t, http.StatusNoContent, w.Code)
	code, _ = getSubscriptionViaHandler(t, server, "agent-sub-1")
	assert.Equal(t, http.StatusNotFound, code)
}

// An Agent takes subscriptions by handle or ID and accepts only the plans it offers, on create and on a
// plan change; a subscription may have no plan, and an Agent that lists no plans accepts any active plan.
func TestAgentSubscription_PlanMustBeOffered(t *testing.T) {
	server := createTestAPIServer()
	attachTestEventHub(server, &mockEventHub{}, "test-gateway")
	seedAgent(t, server, agentUUID, "weather-agent", &[]string{"Gold"})
	seedNamedSubscriptionPlan(t, server, "plan-gold", "Gold", models.SubscriptionPlanStatusActive)
	seedNamedSubscriptionPlan(t, server, "plan-silver", "Silver", models.SubscriptionPlanStatusActive)

	code, body := postSubscription(t, server, "application/json",
		[]byte(`{"apiId":"weather-agent","subscriptionToken":"agent-token-s","subscriptionPlanId":"plan-silver"}`))
	require.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, errorMessage(t, body), `"Silver" is not enabled for this API, MCP proxy or Agent`)

	code, created := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: "weather-agent", SubscriptionToken: "agent-token-g", SubscriptionPlanId: ptr("plan-gold"),
	})
	require.Equal(t, http.StatusCreated, code)
	assert.Equal(t, agentUUID, *created.ApiId)

	code, _ = createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: agentUUID, SubscriptionToken: "agent-token-id", SubscriptionPlanId: ptr("plan-gold"), ExternalRefId: ptr("agent-sub-g"),
	})
	require.Equal(t, http.StatusCreated, code)
	code, raw := putSubscription(t, server, "agent-sub-g", "application/json", []byte(`{"subscriptionPlanId":"plan-silver"}`))
	require.Equal(t, http.StatusBadRequest, code, string(raw))
	assert.Contains(t, errorMessage(t, raw), `"Silver" is not enabled for this API, MCP proxy or Agent`)

	code, _ = createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{
		ApiId: "weather-agent", SubscriptionToken: "agent-token-none",
	})
	assert.Equal(t, http.StatusCreated, code)

	open := createTestAPIServer()
	attachTestEventHub(open, &mockEventHub{}, "test-gateway")
	seedAgent(t, open, agentUUID, "weather-agent", nil)
	seedNamedSubscriptionPlan(t, open, "plan-silver", "Silver", models.SubscriptionPlanStatusActive)
	code, _ = createSubscriptionViaHandler(t, open, api.SubscriptionCreateRequest{
		ApiId: "weather-agent", SubscriptionToken: "agent-token-open", SubscriptionPlanId: ptr("plan-silver"),
	})
	assert.Equal(t, http.StatusCreated, code)
}

// A handle shared by an MCP proxy and an Agent resolves to the MCP proxy, which took subscriptions first;
// the Agent is still reached by its ID.
func TestSubscription_SharedHandlePrefersMCPOverAgent(t *testing.T) {
	server := newMCPSubscriptionTestServer(t, nil)
	seedAgent(t, server, agentUUID, "docs-mcp", nil)

	code, byHandle := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{ApiId: "docs-mcp", SubscriptionToken: "shared-token"})
	require.Equal(t, http.StatusCreated, code)
	require.NotNil(t, byHandle.ApiId)
	assert.Equal(t, mcpProxyUUID, *byHandle.ApiId)

	code, byID := createSubscriptionViaHandler(t, server, api.SubscriptionCreateRequest{ApiId: agentUUID, SubscriptionToken: "agent-by-id"})
	require.Equal(t, http.StatusCreated, code)
	require.NotNil(t, byID.ApiId)
	assert.Equal(t, agentUUID, *byID.ApiId)
}
