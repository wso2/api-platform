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

package config

import (
	"log/slog"
	"testing"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
)

// An undeploy must not depend on secret values: rendering an undeployed
// artifact puts a placeholder in every {{ secret }} field, and the result must
// still pass validation when the upstream URL comes from a secret.
func TestValidators_AcceptUndeployedSecretUpstreamURL(t *testing.T) {
	specVersion := constants.SPEC_VERSION_2025_JUNE
	kinds := map[string]struct {
		build    func(url string) any
		validate func(any) []ValidationError
	}{
		"RestApi": {
			build: func(url string) any {
				c := createValidRestAPIConfig()
				c.Spec.Upstream.Main.Url = &url
				return *c
			},
			validate: NewAPIValidator().Validate,
		},
		"Agent": {
			build: func(url string) any {
				c := validAgent()
				c.Spec.Upstream.Url = &url
				syncCardInterfaces(&c)
				return c
			},
			validate: NewAgentValidator().Validate,
		},
		"Mcp": {
			build: func(url string) any {
				return api.MCPProxyConfiguration{
					ApiVersion: api.MCPProxyConfigurationApiVersionGatewayApiPlatformWso2Comv1,
					Kind:       "Mcp",
					Metadata:   api.Metadata{Name: "test-mcp"},
					Spec: api.MCPProxyConfigData{
						DisplayName: "Test MCP",
						Version:     "v1.0",
						Context:     stringPtr("/test"),
						SpecVersion: &specVersion,
						Upstream:    api.MCPProxyConfigData_Upstream{Url: &url},
					},
				}
			},
			validate: NewMCPValidator().Validate,
		},
		"LlmProvider": {
			build: func(url string) any {
				c := validProviderWithResilience(nil)
				c.Spec.Upstream.Url = &url
				return c
			},
			validate: NewLLMValidator().Validate,
		},
	}

	for kind, k := range kinds {
		for _, tmpl := range []string{`{{ secret "vault://bao/backend" }}`, `https://{{ secret "vault://bao/host" }}/v1`, `https://backend.example.com:{{ secret "vault://bao/port" }}/v1`} {
			t.Run(kind+"/"+tmpl, func(t *testing.T) {
				// Positive control: the fixture itself is valid.
				if errs := k.validate(k.build("https://backend.example.com")); len(errs) != 0 {
					t.Fatalf("fixture is not valid: %v", errs)
				}

				cfg := k.build(tmpl)
				stored := &models.StoredConfig{Handle: "test", Kind: kind, Configuration: cfg,
					SourceConfiguration: cfg, DesiredState: models.StateUndeployed}
				if err := templateengine.RenderSpec(stored, nil, slog.Default()); err != nil {
					t.Fatalf("render: %v", err)
				}
				if errs := k.validate(stored.Configuration); len(errs) != 0 {
					t.Fatalf("undeployed config rejected: %v", errs)
				}
			})
		}
	}
}

func TestUndeployContextAndVersionDoNotRequireSecrets(t *testing.T) {
	expr := `{{ secret "retired" }}`
	c := validProviderWithResilience(nil)
	c.Spec.Context = &expr
	c.Spec.Version = expr
	stored := &models.StoredConfig{Configuration: c, DesiredState: models.StateUndeployed}
	if err := templateengine.RenderSpec(stored, nil, nil); err != nil {
		t.Fatal(err)
	}
	if errs := NewLLMValidator().Validate(stored.Configuration); len(errs) != 0 {
		t.Fatal(errs)
	}
}
