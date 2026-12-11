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

package kernel

import (
	"fmt"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// End-to-end coverage of the traffic-log audit blocks for facts upstream added to the
// event: the same pipeline as traffic_log_e2e_test.go.

// A model endpoint call: the collector's llm_model_properties reach the ai block.
func TestTrafficLogE2E_ModelGatewayFacts(t *testing.T) {
	data, err := structpb.NewStruct(map[string]interface{}{
		"x-wso2-api-kind":      "LlmProxy",
		"ai:providername":      "openai",
		"aitoken:modelid":      "gpt-4o-2024-08-06",
		"llm_model_properties": `{"handle":"chat-default","name":"gpt-chat","target":"primary","upstreamModel":"gpt-4o","providerHandle":"openai-prod","providerTemplate":"openai","providerDisplayName":"OpenAI"}`,
	})
	require.NoError(t, err)
	built, err := buildAnalyticsStruct(data.AsMap(), nil)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(built, corev3.RequestMethod_POST, "/chat/completions", 200))

	ai := objOf(t, line["ai"])
	assert.Equal(t, "openai", ai["provider"])
	assert.Equal(t, "chat-default", ai["modelHandle"])
	assert.Equal(t, "gpt-chat", ai["modelName"])
	assert.Equal(t, "primary", ai["modelTarget"])
	assert.Equal(t, "openai-prod", ai["providerHandle"])
	assert.Equal(t, "openai", ai["providerTemplate"])
}

// mtlsAuthContext is the AuthContext mtls-auth (github.com/wso2/gateway-controllers,
// policies/mtls-auth/mtlsauth.go OnRequestHeaders) sets on success, chained over the
// failed attempt of an earlier auth policy.
func mtlsAuthContext() *policy.AuthContext {
	return &policy.AuthContext{
		Authenticated: true,
		AuthType:      "mtls",
		Subject:       "spiffe://acme/billing",
		Issuer:        "acme-client-ca",
		CredentialID:  "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		Properties: map[string]string{
			"subjectDN": "CN=billing-service,O=Acme", "issuerDN": "CN=Acme Client CA",
			"serialNumber": "4096", "notAfter": "2027-01-01T00:00:00Z", "matchedEntry": "0", "source": "connection",
		},
		Previous: &policy.AuthContext{Authenticated: false, AuthType: "jwt"},
	}
}

func TestSelectAuthLayer_MTLS(t *testing.T) {
	chain := mtlsAuthContext()
	assert.Same(t, chain, selectAuthLayer(chain))

	// A failed mtls-auth attempt records an unauthenticated layer only; it is never selected.
	failed := &policy.AuthContext{Authenticated: false, AuthType: "mtls"}
	assert.Nil(t, selectAuthLayer(failed))

	md := authAnalyticsMetadata(chain)
	assert.Equal(t, "mtls", md[AuthTypeKey])
	assert.Equal(t, "spiffe://acme/billing", md[AuthUserIDKey])
	assert.Equal(t, chain.CredentialID, md[AuthCredentialIDKey])
	assert.NotContains(t, md, AuthTokenIDKey)
}

// An mTLS-authenticated caller denied by a later policy: the line reports auth.type and
// the subject, and the certificate thumbprint does not appear (no fingerprint key is
// configured in the pipeline, so it is dropped).
func TestTrafficLogE2E_MTLSAuthenticatedDenial(t *testing.T) {
	sc := &policy.SharedContext{APIKind: policy.APIKindRestApi, APIName: "billing", APIId: "api-9", AuthContext: mtlsAuthContext()}
	ec := shortCircuitCtx(sc)
	result := &executor.RequestHeaderExecutionResult{
		ShortCircuited: true,
		Results: []executor.RequestHeaderPolicyResult{
			{PolicyName: "mtls-auth", PolicyVersion: "v0.10.0", Action: policy.UpstreamRequestHeaderModifications{}},
			{PolicyName: "opa-policy", PolicyVersion: "v1.0.0", Action: deny(403, nil)},
		},
		FinalAction: deny(403, nil),
	}
	resp, err := TranslateRequestHeaderActions(result, nil, ec)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, resp), corev3.RequestMethod_GET, "/invoices", 403))

	auth := objOf(t, line["auth"])
	assert.Equal(t, "mtls", auth["type"])
	assert.Equal(t, "spiffe://acme/billing", auth["subject"])
	assert.Equal(t, "acme-client-ca", auth["issuer"])
	assert.NotContains(t, auth, "clientId")
	assert.NotContains(t, auth, "claims", "certificate properties are not default audit claims")
	assert.NotContains(t, fmt.Sprint(line), "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08")
	assert.Equal(t, "opa-policy", objOf(t, objOf(t, line["decision"])["deniedBy"])["policy"])
}

// An agent caller authenticated with an API key issued for the Agent, then refused for a
// missing operation scope. The collector is pinned in every Agent fault chain, so its
// OnFault telemetry is folded onto the rejection (foldFaultTelemetry); the engine's own
// attribution still decides the decision block, and the A2A dimensions attribute the
// failure to the policy layer.
func TestTrafficLogE2E_AgentAPIKeyCallerDeniedForScope(t *testing.T) {
	keyHash := "524b2519787bffeb1942018be9403b48b7e32b9bc7a93f0c8050176af8c1e43c"
	sc := &policy.SharedContext{
		APIKind: policy.APIKindAgent, APIName: "trip-planner", APIId: "agent-7", ResolvedOperation: "SendMessage",
		AuthContext: &policy.AuthContext{
			Authenticated: true, AuthType: "apikey", TokenId: keyHash,
			Properties: map[string]string{"ApplicationID": "app-1"},
		},
	}
	ec := shortCircuitCtx(sc)
	rejection := deny(403, map[string]any{
		// What the collector's OnFault contributes on this path.
		"x-wso2-fault-status":       403,
		"x-wso2-fault-policy":       "api-key-auth",
		"x-wso2-fault-policy-phase": "request_headers",
		"x-wso2-fault-source":       "gateway",
		"x-wso2-fault-type":         "authorization",
		"x-wso2-fault-code":         "900910",
	})
	result := &executor.RequestHeaderExecutionResult{
		ShortCircuited: true,
		Results: []executor.RequestHeaderPolicyResult{
			{PolicyName: "api-key-auth", PolicyVersion: "v1.2.0", Action: rejection},
		},
		FinalAction: rejection,
	}
	resp, err := TranslateRequestHeaderActions(result, nil, ec)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, resp), corev3.RequestMethod_POST, "/agent", 403))

	assert.Equal(t, "Agent", objOf(t, line["api"])["kind"])
	a2a := objOf(t, line["a2a"])
	assert.Equal(t, analytics.A2ARequestTypeOperation, a2a["requestType"])
	assert.Equal(t, "SendMessage", a2a["operation"])
	assert.Equal(t, analytics.A2AOutcomeFailure, a2a["outcome"])
	assert.Equal(t, analytics.A2AFailureOriginPolicy, a2a["failureOrigin"])

	auth := objOf(t, line["auth"])
	assert.Equal(t, "apikey", auth["type"])
	assert.Equal(t, true, auth["authenticated"])
	assert.NotContains(t, auth, "tokenId", "no fingerprint key in the pipeline: the key hash is dropped")
	assert.NotContains(t, fmt.Sprint(line), keyHash)

	assert.Equal(t, map[string]interface{}{
		"terminalReason": constants.TerminalReasonPolicyDenied,
		"deniedBy":       map[string]interface{}{"policy": "api-key-auth", "version": "v1.2.0", "phase": "request_headers"},
	}, objOf(t, line["decision"]))
	assert.Equal(t, "api-key-auth", objOf(t, line["error"])["policy"])
}

// A response-phase ImmediateResponse on an Agent invocation is now attributed by the
// kernel, so the A2A dimensions name the policy rather than the agent.
func TestTrafficLogE2E_AgentResponsePhaseDenialIsPolicyFailure(t *testing.T) {
	sc := &policy.SharedContext{APIKind: policy.APIKindAgent, APIName: "trip-planner", APIId: "agent-7", ResolvedOperation: "SendMessage"}
	ec := shortCircuitCtx(sc)
	result := &executor.ResponseExecutionResult{
		ShortCircuited: true,
		Results:        []executor.ResponsePolicyResult{{PolicyName: "pii-guardrail", PolicyVersion: "v1.0.0", Action: deny(446, nil)}},
		FinalAction:    deny(446, nil),
	}
	_, _, _, _, imm, err := translateResponseActionsCore(result, ec)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, imm), corev3.RequestMethod_POST, "/agent", 446))

	a2a := objOf(t, line["a2a"])
	assert.Equal(t, analytics.A2AOutcomeFailure, a2a["outcome"])
	assert.Equal(t, analytics.A2AFailureOriginPolicy, a2a["failureOrigin"])
	assert.Equal(t, "response_body", objOf(t, objOf(t, line["decision"])["deniedBy"])["phase"])
}

// A managed Agent Card answered by the gateway's own policy is not a denial: a2a reports
// a card fetch, decision says policy_answered, and no deniedBy is emitted.
func TestTrafficLogE2E_AgentCardAnsweredByPolicy(t *testing.T) {
	sc := &policy.SharedContext{APIKind: policy.APIKindAgent, APIName: "trip-planner", APIId: "agent-7"}
	ec := shortCircuitCtx(sc)
	answer := deny(200, nil)
	result := &executor.RequestHeaderExecutionResult{
		ShortCircuited: true,
		Results:        []executor.RequestHeaderPolicyResult{{PolicyName: "a2a-card", PolicyVersion: "v1.0.0", Action: answer}},
		FinalAction:    answer,
	}
	resp, err := TranslateRequestHeaderActions(result, nil, ec)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, resp), corev3.RequestMethod_GET, "/.well-known/agent-card.json", 200))

	assert.Equal(t, analytics.A2ARequestTypeAgentCard, objOf(t, line["a2a"])["requestType"])
	assert.Equal(t, map[string]interface{}{"terminalReason": constants.TerminalReasonPolicyAnswered}, objOf(t, line["decision"]))
	assert.NotContains(t, line, "auth")
}

// A GraphQL request through the whole pipeline, as the analytics system policy emits it:
// nothing panics, auth is reported, and the graphql block names the operation only.
func TestTrafficLogE2E_GraphQLOperation(t *testing.T) {
	data, err := structpb.NewStruct(map[string]interface{}{
		"x-wso2-api-kind":             "GraphQLApi",
		"graphql_request_properties":  `{"operationName":"GetBooks","operationType":"query","requestType":"operation","transport":"http","variableNames":["author"],"isBatched":false}`,
		"graphql_response_properties": `{"isError":false}`,
		"x-wso2-user-id":              "alice",
		"x-wso2-auth-type":            "jwt",
		"x-wso2-auth-authorized":      "true",
	})
	require.NoError(t, err)
	built, err := buildAnalyticsStruct(data.AsMap(), nil)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(built, corev3.RequestMethod_POST, "/graphql", 200))

	assert.Equal(t, "GraphQLApi", objOf(t, line["api"])["kind"])
	assert.Equal(t, map[string]interface{}{
		"operationName": "GetBooks", "operationType": "query", "requestType": "operation", "isError": false,
	}, objOf(t, line["graphql"]))
	assert.Equal(t, "alice", objOf(t, line["auth"])["subject"])
	assert.NotContains(t, line, "decision")
}

// The subscription block shows the keys the analytics collector exports. On a denial the
// collector runs in the fault chain and its facts are folded into the rejection's
// analytics, so the line names the subscription the caller was refused under.
func TestTrafficLogE2E_SubscriptionOnQuotaDenial(t *testing.T) {
	sc := &policy.SharedContext{APIKind: policy.APIKindRestApi, APIName: "orders", APIId: "api-3"}
	ec := shortCircuitCtx(sc)
	rejection := deny(429, map[string]any{
		"x-wso2-billing-customer-id":     "cus_9s6XKzkNRiz8i3",
		"x-wso2-billing-subscription-id": "sub_1MowQVLkdIwHu7ix",
		"x-wso2-subscription-status":     "ACTIVE",
		"x-wso2-subscription-plan-name":  "Gold",
	})
	result := &executor.RequestHeaderExecutionResult{
		ShortCircuited: true,
		Results: []executor.RequestHeaderPolicyResult{
			{PolicyName: "advanced-ratelimit", PolicyVersion: "v1.0.0", Action: rejection},
		},
		FinalAction: rejection,
	}
	resp, err := TranslateRequestHeaderActions(result, nil, ec)
	require.NoError(t, err)

	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, resp), corev3.RequestMethod_GET, "/orders", 429))

	assert.Equal(t, map[string]interface{}{
		"billingCustomerId": "cus_9s6XKzkNRiz8i3", "billingSubscriptionId": "sub_1MowQVLkdIwHu7ix",
		"status": "ACTIVE", "planName": "Gold",
	}, objOf(t, line["subscription"]))
}

// The kernel does not export subscription facts from SharedContext.Metadata on its own:
// a response the gateway answered itself (a managed Agent Card, a cached or mocked
// reply) is not attributed to a billing customer, as upstream's analytics never did.
func TestTrafficLogE2E_SharedSubscriptionMetadataIsNotExported(t *testing.T) {
	sc := &policy.SharedContext{
		APIKind: policy.APIKindRestApi, APIName: "orders", APIId: "api-3",
		Metadata: map[string]interface{}{
			"x-wso2-billing-customer-id":     "cus_9s6XKzkNRiz8i3",
			"x-wso2-billing-subscription-id": "sub_1MowQVLkdIwHu7ix",
		},
	}
	ec := shortCircuitCtx(sc)
	answer := deny(200, nil)
	result := &executor.RequestHeaderExecutionResult{
		ShortCircuited: true,
		Results:        []executor.RequestHeaderPolicyResult{{PolicyName: "mock", Action: answer}},
		FinalAction:    answer,
	}
	resp, err := TranslateRequestHeaderActions(result, nil, ec)
	require.NoError(t, err)
	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, resp), corev3.RequestMethod_GET, "/orders", 200))
	assert.NotContains(t, line, "subscription")
}

// A request with no subscription facts has no subscription block.
func TestTrafficLogE2E_NoSubscriptionBlockWithoutFacts(t *testing.T) {
	ec := shortCircuitCtx(&policy.SharedContext{APIKind: policy.APIKindRestApi, APIName: "orders"})
	result := &executor.RequestHeaderExecutionResult{
		ShortCircuited: true,
		Results:        []executor.RequestHeaderPolicyResult{{PolicyName: "jwt-auth", Action: deny(401, nil)}},
		FinalAction:    deny(401, nil),
	}
	resp, err := TranslateRequestHeaderActions(result, nil, ec)
	require.NoError(t, err)
	line := publishThroughPipeline(t, alsEntry(analyticsDataOf(t, resp), corev3.RequestMethod_GET, "/orders", 401))
	assert.NotContains(t, line, "subscription")
}

// client.ip is Envoy's downstream_remote_address, which with use_remote_address unset is
// taken from X-Forwarded-For; client.peerIp is the connection's real peer from the ALS
// entry's downstream_direct_remote_address, so a spoofed X-Forwarded-For shows as a
// mismatch.
func TestTrafficLogE2E_ClientPeerIP(t *testing.T) {
	data, err := structpb.NewStruct(map[string]interface{}{"x-wso2-api-kind": "RestApi"})
	require.NoError(t, err)
	built, err := buildAnalyticsStruct(data.AsMap(), nil)
	require.NoError(t, err)
	entry := alsEntry(built, corev3.RequestMethod_GET, "/orders", 200)
	entry.CommonProperties.DownstreamRemoteAddress = &corev3.Address{Address: &corev3.Address_SocketAddress{
		SocketAddress: &corev3.SocketAddress{Address: "203.0.113.9"},
	}}
	entry.CommonProperties.DownstreamDirectRemoteAddress = &corev3.Address{Address: &corev3.Address_SocketAddress{
		SocketAddress: &corev3.SocketAddress{Address: "198.51.100.4"},
	}}

	line := publishThroughPipeline(t, entry)

	client := objOf(t, line["client"])
	assert.Equal(t, "203.0.113.9", client["ip"])
	assert.Equal(t, "198.51.100.4", client["peerIp"])
}
