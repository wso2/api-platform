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

package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

func TestGetContextTemplate_KeepsThePlaceholderForEveryKind(t *testing.T) {
	ctx := "/shop/$version"
	empty := ""
	tests := []struct {
		name   string
		source interface{}
		want   string
	}{
		{"rest api", api.RestAPI{Spec: api.APIConfigData{Context: ctx}}, "/shop/{version}"},
		{"graphql api", api.GraphQLAPI{Spec: api.GraphQLAPIConfigData{Context: ctx}}, "/shop/{version}"},
		{"soap api", api.SoapAPI{Spec: api.SoapAPIData{Context: ctx}}, "/shop/{version}"},
		{"llm provider", api.LLMProviderConfiguration{Spec: api.LLMProviderConfigData{Context: &ctx}}, "/shop/{version}"},
		{"llm proxy", api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{Context: &ctx}}, "/shop/{version}"},
		{"mcp proxy", api.MCPProxyConfiguration{Spec: api.MCPProxyConfigData{Context: &ctx}}, "/shop/{version}"},
		{"agent", api.AgentConfiguration{Spec: api.AgentConfigData{Context: &ctx}}, "/shop/{version}"},
		{"llm provider without context", api.LLMProviderConfiguration{}, ""},
		{"llm proxy without context", api.LLMProxyConfiguration{}, ""},
		{"mcp proxy without context", api.MCPProxyConfiguration{}, ""},
		{"agent without context", api.AgentConfiguration{}, ""},
		{"empty context", api.LLMProxyConfiguration{Spec: api.LLMProxyConfigData{Context: &empty}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &StoredConfig{Version: "v1", SourceConfiguration: tc.source}
			got, err := cfg.GetContextTemplate()
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGetContextTemplate_PlainContextIsUnchangedAndVersionIsNotResolved(t *testing.T) {
	cfg := &StoredConfig{Version: "v9", SourceConfiguration: api.RestAPI{Spec: api.APIConfigData{Context: "/plain"}}}
	got, err := cfg.GetContextTemplate()
	require.NoError(t, err)
	assert.Equal(t, "/plain", got)
}

func TestGetContextTemplate_UnsupportedSourceIsAnError(t *testing.T) {
	_, err := (&StoredConfig{SourceConfiguration: "other"}).GetContextTemplate()
	assert.Error(t, err)
}
