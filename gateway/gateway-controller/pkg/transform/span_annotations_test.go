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

package transform

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonconstants "github.com/wso2/api-platform/common/constants"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

const (
	annProject     = "agent-manager/project-uid"
	annAgent       = "agent-manager/agent-uid"
	annEnvironment = "agent-manager/environment-uid"
)

// spanAnnotationsConfig returns a system config listing keys in tracing.span_annotations.
func spanAnnotationsConfig(keys ...string) *config.Config {
	return &config.Config{TracingConfig: config.TracingConfig{SpanAnnotations: keys}}
}

// deployedAnnotations is what Agent Manager puts on an agent's LLM proxy, plus keys nobody listed.
func deployedAnnotations() *map[string]string {
	return &map[string]string{
		commonconstants.AnnotationProjectID: "gw-project",
		annProject:                          "p-1",
		annAgent:                            "a-1",
		annEnvironment:                      "e-1",
		"example.com/unlisted":              "x",
	}
}

func restAPIWithAnnotations(annotations *map[string]string) *models.StoredConfig {
	cfg := makeRestAPIStoredConfig(nil, nil)
	restAPI := cfg.Configuration.(api.RestAPI)
	restAPI.Metadata.Annotations = annotations
	cfg.Configuration = restAPI
	return cfg
}

func TestSpanAnnotations_RestAPICarriesOnlyListedKeys(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), spanAnnotationsConfig(annAgent, annProject, "example.com/absent"),
		map[string]models.PolicyDefinition{})

	rdc, err := transformer.Transform(restAPIWithAnnotations(deployedAnnotations()))
	require.NoError(t, err)

	assert.Equal(t, map[string]string{annAgent: "a-1", annProject: "p-1"}, rdc.Metadata.Annotations)
	assert.Equal(t, "gw-project", rdc.Metadata.ProjectID, "the project ID path is unchanged")
}

func TestSpanAnnotations_EmptyListCarriesNone(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), &config.Config{}, map[string]models.PolicyDefinition{})

	rdc, err := transformer.Transform(restAPIWithAnnotations(deployedAnnotations()))
	require.NoError(t, err)

	assert.Nil(t, rdc.Metadata.Annotations)
	assert.Equal(t, "gw-project", rdc.Metadata.ProjectID)
}

func TestSpanAnnotations_APIWithoutAnnotationsGetsNone(t *testing.T) {
	transformer := NewRestAPITransformer(testRouterCfg(), spanAnnotationsConfig(annAgent), map[string]models.PolicyDefinition{})

	rdc, err := transformer.Transform(restAPIWithAnnotations(nil))
	require.NoError(t, err)

	assert.Nil(t, rdc.Metadata.Annotations)
}

// An LLM proxy is stored with its derived RestAPI, which keeps the proxy's metadata.
func TestSpanAnnotations_LlmProxy(t *testing.T) {
	proxyMeta := api.Metadata{Name: "agent-proxy", Annotations: deployedAnnotations()}
	derived := restAPIWithAnnotations(nil).Configuration.(api.RestAPI)
	derived.Metadata = proxyMeta
	cfg := &models.StoredConfig{
		UUID:          "proxy-1",
		Kind:          models.KindLlmProxy,
		Handle:        "agent-proxy",
		Configuration: derived,
		SourceConfiguration: api.LLMProxyConfiguration{
			Kind:     api.LLMProxyConfigurationKindLlmProxy,
			Metadata: proxyMeta,
			Spec:     api.LLMProxyConfigData{Provider: &api.LLMProxyProvider{Id: "openai"}},
		},
	}
	systemCfg := spanAnnotationsConfig(annProject, annAgent, annEnvironment)
	llmT := NewLLMTransformer(storage.NewConfigStore(), &certificateRows{}, testRouterCfg(), systemCfg, map[string]models.PolicyDefinition{}, nil)

	rdc, err := llmT.Transform(cfg)
	require.NoError(t, err)

	assert.Equal(t, models.KindLlmProxy, rdc.Metadata.Kind)
	assert.Equal(t, map[string]string{annProject: "p-1", annAgent: "a-1", annEnvironment: "e-1"}, rdc.Metadata.Annotations)
}

// An MCP proxy's derived RestAPI drops its annotations, so they are read from the deployed definition.
func TestSpanAnnotations_McpProxyReadsDeployedDefinition(t *testing.T) {
	derived := restAPIWithAnnotations(nil).Configuration.(api.RestAPI)
	cfg := &models.StoredConfig{
		UUID:          "mcp-1",
		Kind:          models.KindMcp,
		Configuration: derived,
		SourceConfiguration: api.MCPProxyConfiguration{
			Metadata: api.Metadata{Name: "mcp", Annotations: deployedAnnotations()},
		},
	}
	transformer := NewRestAPITransformer(testRouterCfg(), spanAnnotationsConfig(annAgent), map[string]models.PolicyDefinition{})

	rdc, err := transformer.Transform(cfg)
	require.NoError(t, err)

	assert.Equal(t, map[string]string{annAgent: "a-1"}, rdc.Metadata.Annotations)
}

func TestSpanAnnotations_Agent(t *testing.T) {
	transformer := agentTransformer()
	transformer.systemConfig = spanAnnotationsConfig(annAgent)

	rdc, err := transformer.Transform(testAgent(func(cfg *api.AgentConfiguration) {
		cfg.Metadata.Annotations = deployedAnnotations()
	}))
	require.NoError(t, err)

	assert.Equal(t, map[string]string{annAgent: "a-1"}, rdc.Metadata.Annotations)
}
