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
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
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
