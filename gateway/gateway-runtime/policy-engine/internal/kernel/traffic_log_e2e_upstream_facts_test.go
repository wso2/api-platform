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
