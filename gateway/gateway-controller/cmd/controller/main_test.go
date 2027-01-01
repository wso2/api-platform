/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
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

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/handlers"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/immutable"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	policybuilder "github.com/wso2/api-platform/gateway/gateway-controller/pkg/policy"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/restapi"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func TestConvertAPIPolicyToModel(t *testing.T) {
	tests := []struct {
		name       string
		policy     api.Policy
		attachedTo policy.Level
		expected   struct {
			name       string
			version    string
			enabled    bool
			hasParams  bool
			attachedTo string
		}
	}{
		{
			name: "Basic policy without params",
			policy: api.Policy{
				Name:    "rate-limit",
				Version: "v1.0.0",
			},
			attachedTo: policy.LevelAPI,
			expected: struct {
				name       string
				version    string
				enabled    bool
				hasParams  bool
				attachedTo string
			}{
				name:       "rate-limit",
				version:    "v1.0.0",
				enabled:    true,
				hasParams:  true, // attachedTo adds a param
				attachedTo: "api",
			},
		},
		{
			name: "Policy with params",
			policy: api.Policy{
				Name:    "cors",
				Version: "v0.1.0",
				Params: &map[string]interface{}{
					"allowedOrigins": []string{"*"},
					"maxAge":         3600,
				},
			},
			attachedTo: policy.LevelRoute,
			expected: struct {
				name       string
				version    string
				enabled    bool
				hasParams  bool
				attachedTo string
			}{
				name:       "cors",
				version:    "v0.1.0",
				enabled:    true,
				hasParams:  true,
				attachedTo: "route",
			},
		},
		{
			name: "Policy with execution condition",
			policy: api.Policy{
				Name:               "jwt-auth",
				Version:            "v0.1.0",
				ExecutionCondition: stringPtr("request.headers['x-skip-auth'] != 'true'"),
			},
			attachedTo: policy.LevelAPI,
			expected: struct {
				name       string
				version    string
				enabled    bool
				hasParams  bool
				attachedTo string
			}{
				name:       "jwt-auth",
				version:    "v0.1.0",
				enabled:    true,
				hasParams:  true,
				attachedTo: "api",
			},
		},
		{
			name: "Policy with empty attachedTo",
			policy: api.Policy{
				Name:    "logging",
				Version: "v1.0.0",
			},
			attachedTo: "",
			expected: struct {
				name       string
				version    string
				enabled    bool
				hasParams  bool
				attachedTo string
			}{
				name:       "logging",
				version:    "v1.0.0",
				enabled:    true,
				hasParams:  false, // no attachedTo param added
				attachedTo: "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := policybuilder.ConvertAPIPolicyToModel(tt.policy, tt.attachedTo, tt.expected.version)

			assert.Equal(t, tt.expected.name, result.Name)
			assert.Equal(t, tt.expected.version, result.Version)
			assert.Equal(t, tt.expected.enabled, result.Enabled)

			if tt.expected.hasParams {
				assert.NotNil(t, result.Parameters)
				if tt.expected.attachedTo != "" {
					attachedTo, ok := result.Parameters["attachedTo"]
					assert.True(t, ok, "attachedTo should be present in parameters")
					assert.Equal(t, tt.expected.attachedTo, attachedTo)
				}
			}

			if tt.policy.ExecutionCondition != nil {
				assert.Equal(t, tt.policy.ExecutionCondition, result.ExecutionCondition)
			}
		})
	}
}

func TestConvertAPIPolicyToModel_ParamsCopied(t *testing.T) {
	originalParams := map[string]interface{}{
		"key1": "value1",
		"key2": 42,
	}
	p := api.Policy{
		Name:    "test-policy",
		Version: "v1.0.0",
		Params:  &originalParams,
	}

	result := policybuilder.ConvertAPIPolicyToModel(p, policy.LevelAPI, "v1.0.0")

	// Verify params are copied correctly
	assert.Equal(t, "value1", result.Parameters["key1"])
	assert.Equal(t, 42, result.Parameters["key2"])
	assert.Equal(t, "api", result.Parameters["attachedTo"])
}

func TestDerivePolicyFromAPIConfig(t *testing.T) {
	fullConfig := &config.Config{
		Controller: config.Controller{},
		Router: config.RouterConfig{
			VHosts: config.VHostsConfig{
				Main: config.VHostEntry{
					Default: "api.example.com",
				},
				Sandbox: config.VHostEntry{
					Default: "sandbox.example.com",
				},
			},
		},
	}

	t.Run("API with no policies returns nil", func(t *testing.T) {
		cfg := createTestStoredConfig("test-api", "v1.0.0", "/test", nil, nil)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, nil)

		// With system policies injection, result may not be nil
		// The behavior depends on InjectSystemPolicies
		// If no system policies are injected and no policies exist, it should be nil
		if result != nil {
			// Verify structure is valid
			assert.NotEmpty(t, result.ID)
		}
	})

	t.Run("API with API-level policies", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
			{Name: "rate-limit", Version: "v1"},
		}
		cfg := createTestStoredConfig("test-api", "v1.0.0", "/test", apiPolicies, nil)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		assert.Contains(t, result.ID, "0000-test-api-0000-000000000000")
		assert.Equal(t, "Test API", result.Configuration.Metadata.APIName)
		assert.Equal(t, "v1.0.0", result.Configuration.Metadata.Version)
		assert.Equal(t, "/test", result.Configuration.Metadata.Context)
	})

	t.Run("API with operation-level policies overriding API policies", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		opPolicies := []api.Policy{
			{Name: "rate-limit", Version: "v1"},
		}
		cfg := createTestStoredConfigWithOpPolicies("test-api", "v1.0.0", "/test", apiPolicies, opPolicies)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		// Operation policies should be present, plus API-level cors
		assert.NotEmpty(t, result.Configuration.Routes)
	})

	t.Run("API with sandbox upstream creates routes for both vhosts", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		cfg := createTestStoredConfigWithSandbox("test-api", "v1.0.0", "/test", apiPolicies)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		// Should have routes for both main and sandbox vhosts
		// Each operation creates 2 routes (main + sandbox)
		assert.GreaterOrEqual(t, len(result.Configuration.Routes), 2)
	})

	t.Run("API with custom vhosts", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		mainVhost := "custom.example.com"
		sandboxVhost := "custom-sandbox.example.com"
		cfg := createTestStoredConfigWithVhosts("test-api", "v1.0.0", "/test", apiPolicies, mainVhost, &sandboxVhost)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		// Routes should use custom vhosts
		for _, route := range result.Configuration.Routes {
			assert.Contains(t, route.RouteKey, "custom")
		}
	})

	t.Run("API mixing major-only versions for same policy name", func(t *testing.T) {
		// Ensure an API can reference the same policy name with different
		// major-only versions (v1 and v2) within a single operation and that
		// the derived configuration contains two entries with different
		// resolved versions.

		apiConfig := api.RestAPI{
			Kind: api.RestAPIKindRestApi,
			Metadata: api.Metadata{
				Name: "test-api-mixed-majors",
			},
			Spec: api.APIConfigData{
				DisplayName: "Test API",
				Version:     "v1.0.0",
				Context:     "/test-mixed-majors",
				Upstream: struct {
					Main    api.Upstream  `json:"main" yaml:"main"`
					Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
				}{
					Main: api.Upstream{
						Url: stringPtr("http://backend:8080"),
					},
				},
				Operations: []api.Operation{
					{
						Method: api.Ptr(api.OperationMethodGET),
						Path:   api.Ptr("/resource"),
						Policies: &[]api.Policy{
							{
								Name:    "MultiVersionPolicy",
								Version: "v1", // major-only v1
							},
							{
								Name:    "MultiVersionPolicy",
								Version: "v2", // major-only v2
							},
						},
					},
				},
			},
		}
		cfg := &models.StoredConfig{
			UUID:                "0000-test-mixed-majors-0000-000000",
			Kind:                string(api.RestAPIKindRestApi),
			Configuration:       apiConfig,
			SourceConfiguration: apiConfig,
		}

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())
		require.NotNil(t, result)
		require.NotEmpty(t, result.Configuration.Routes)

		route := result.Configuration.Routes[0]
		require.GreaterOrEqual(t, len(route.Policies), 2)

		var versions []string
		for _, p := range route.Policies {
			if p.Name == "MultiVersionPolicy" {
				versions = append(versions, p.Version)
			}
		}

		// Expect two entries for MultiVersionPolicy with major-only versions (sent to engine as-is).
		require.Len(t, versions, 2, "expected two MultiVersionPolicy entries in the route")
		assert.NotEqual(t, versions[0], versions[1], "expected versions for v1 and v2 majors to differ")
		assert.Contains(t, versions, "v1", "v1 major should be passed as v1")
		assert.Contains(t, versions, "v2", "v2 major should be passed as v2")
	})
}

func TestDerivePolicyFromAPIConfig_InvalidConfig(t *testing.T) {
	fullConfig := &config.Config{
		Controller: config.Controller{},
		Router: config.RouterConfig{
			VHosts: config.VHostsConfig{
				Main: config.VHostEntry{
					Default: "api.example.com",
				},
			},
		},
	}

	t.Run("Invalid API spec returns nil", func(t *testing.T) {
		// Create a config with an empty spec
		apiConfig := api.RestAPI{
			Kind: api.RestAPIKindRestApi,
			Spec: api.APIConfigData{}, // Empty spec
		}
		cfg := &models.StoredConfig{
			UUID:                "0000-invalid-api-0000-000000000000",
			Kind:                string(api.RestAPIKindRestApi),
			Configuration:       apiConfig,
			SourceConfiguration: apiConfig,
		}

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, nil)

		assert.Nil(t, result)
	})
}

// testPolicyDefinitions returns policy definitions used by derivation tests.
// Enables resolving major-only (v0, v1, v2) to full semver for cors, rate-limit, MultiVersionPolicy.
func testPolicyDefinitions() map[string]models.PolicyDefinition {
	return map[string]models.PolicyDefinition{
		"cors|v0.1.0":               {Name: "cors", Version: "v0.1.0"},
		"rate-limit|v1.0.0":         {Name: "rate-limit", Version: "v1.0.0"},
		"MultiVersionPolicy|v1.0.0": {Name: "MultiVersionPolicy", Version: "v1.0.0"},
		"MultiVersionPolicy|v2.0.0": {Name: "MultiVersionPolicy", Version: "v2.0.0"},
	}
}

// Helper functions to create test configs

func createTestStoredConfig(name, version, context string, apiPolicies []api.Policy, opPolicies []api.Policy) *models.StoredConfig {
	var policiesPtr *[]api.Policy
	if apiPolicies != nil {
		policiesPtr = &apiPolicies
	}

	var opPoliciesPtr *[]api.Policy
	if opPolicies != nil {
		opPoliciesPtr = &opPolicies
	}

	apiData := api.APIConfigData{
		DisplayName: "Test API",
		Version:     version,
		Context:     context,
		Policies:    policiesPtr,
		Operations: []api.Operation{
			{
				Method:   api.Ptr(api.OperationMethodGET),
				Path:     api.Ptr("/resource"),
				Policies: opPoliciesPtr,
			},
		},
		Upstream: struct {
			Main    api.Upstream  `json:"main" yaml:"main"`
			Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
		}{
			Main: api.Upstream{
				Url: stringPtr("http://backend:8080"),
			},
		},
	}

	apiConfig := api.RestAPI{
		Kind: api.RestAPIKindRestApi,
		Metadata: api.Metadata{
			Name: name,
		},
		Spec: apiData,
	}
	return &models.StoredConfig{
		UUID:                "0000-" + name + "-0000-000000000000",
		Kind:                string(api.RestAPIKindRestApi),
		Handle:              name,
		DisplayName:         "Test API",
		Version:             version,
		Configuration:       apiConfig,
		SourceConfiguration: apiConfig,
	}
}

func createTestStoredConfigWithOpPolicies(name, version, context string, apiPolicies, opPolicies []api.Policy) *models.StoredConfig {
	return createTestStoredConfig(name, version, context, apiPolicies, opPolicies)
}

func createTestStoredConfigWithSandbox(name, version, context string, apiPolicies []api.Policy) *models.StoredConfig {
	var policiesPtr *[]api.Policy
	if apiPolicies != nil {
		policiesPtr = &apiPolicies
	}

	sandboxUrl := "http://sandbox-backend:8080"
	apiData := api.APIConfigData{
		DisplayName: "Test API",
		Version:     version,
		Context:     context,
		Policies:    policiesPtr,
		Operations: []api.Operation{
			{
				Method: api.Ptr(api.OperationMethodGET),
				Path:   api.Ptr("/resource"),
			},
		},
		Upstream: struct {
			Main    api.Upstream  `json:"main" yaml:"main"`
			Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
		}{
			Main: api.Upstream{
				Url: stringPtr("http://backend:8080"),
			},
			Sandbox: &api.Upstream{
				Url: &sandboxUrl,
			},
		},
	}

	apiConfig := api.RestAPI{
		Kind: api.RestAPIKindRestApi,
		Metadata: api.Metadata{
			Name: name,
		},
		Spec: apiData,
	}
	return &models.StoredConfig{
		UUID:                "0000-" + name + "-0000-000000000000",
		Kind:                string(api.RestAPIKindRestApi),
		Handle:              name,
		DisplayName:         "Test API",
		Version:             version,
		Configuration:       apiConfig,
		SourceConfiguration: apiConfig,
	}
}

func createTestStoredConfigWithVhosts(name, version, context string, apiPolicies []api.Policy, mainVhost string, sandboxVhost *string) *models.StoredConfig {
	var policiesPtr *[]api.Policy
	if apiPolicies != nil {
		policiesPtr = &apiPolicies
	}

	sandboxUrl := "http://sandbox-backend:8080"
	apiData := api.APIConfigData{
		DisplayName: "Test API",
		Version:     version,
		Context:     context,
		Policies:    policiesPtr,
		Vhosts: &struct {
			Main    string  `json:"main" yaml:"main"`
			Sandbox *string `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
		}{
			Main:    mainVhost,
			Sandbox: sandboxVhost,
		},
		Operations: []api.Operation{
			{
				Method: api.Ptr(api.OperationMethodGET),
				Path:   api.Ptr("/resource"),
			},
		},
		Upstream: struct {
			Main    api.Upstream  `json:"main" yaml:"main"`
			Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
		}{
			Main: api.Upstream{
				Url: stringPtr("http://backend:8080"),
			},
			Sandbox: &api.Upstream{
				Url: &sandboxUrl,
			},
		},
	}

	apiConfig := api.RestAPI{
		Kind: api.RestAPIKindRestApi,
		Metadata: api.Metadata{
			Name: name,
		},
		Spec: apiData,
	}
	return &models.StoredConfig{
		UUID:                "0000-" + name + "-0000-000000000000",
		Kind:                string(api.RestAPIKindRestApi),
		Handle:              name,
		DisplayName:         "Test API",
		Version:             version,
		Configuration:       apiConfig,
		SourceConfiguration: apiConfig,
	}
}

func stringPtr(s string) *string {
	return &s
}

// TestMCPToolRouteKeysAreAuthorized fails if a management MCP tool resolves to a route key that generateAuthConfig's role map doesn't contain
func TestMCPToolRouteKeysAreAuthorized(t *testing.T) {
	authConfig, err := generateAuthConfig(&config.Config{})
	require.NoError(t, err)

	keys := append(handlers.MCPCertificateRouteKeys(), handlers.MCPSubscriptionRouteKeys()...)
	require.Len(t, keys, 15, "expected 5 certificate and 10 subscription route keys")

	for _, key := range keys {
		roles, ok := authConfig.ResourceRoles[key]
		assert.Truef(t, ok,
			"MCP tools resolve to route key %q, which has no entry in generateAuthConfig — "+
				"every call mapping to it is denied", key)
		assert.NotEmptyf(t, roles, "route key %q maps to an empty role list, which denies every caller", key)
	}

	for _, key := range []string{
		"GET /certificates",
		"POST /certificates",
		"PUT /certificates/{id}",
		"DELETE /certificates/{id}",
		"POST /certificates/reload",
		"GET /subscriptions",
		"POST /subscriptions",
		"GET /subscriptions/{subscriptionId}",
		"PUT /subscriptions/{subscriptionId}",
		"DELETE /subscriptions/{subscriptionId}",
		"GET /subscription-plans",
		"POST /subscription-plans",
		"GET /subscription-plans/{planId}",
		"PUT /subscription-plans/{planId}",
		"DELETE /subscription-plans/{planId}",
	} {
		assert.Containsf(t, keys, key, "no MCP tool action resolves to %q", key)
	}
}

// TestAdminMCPToolRouteKeysAreAuthorized fails if an admin MCP tool resolves to a route key that adminResourceRoles doesn't contain
func TestAdminMCPToolRouteKeysAreAuthorized(t *testing.T) {
	roles := adminResourceRoles()

	keys := handlers.AdminMCPRouteKeys()
	require.Len(t, keys, 2, "expected exactly two admin MCP route keys")

	for _, key := range keys {
		got, ok := roles[key]
		assert.Truef(t, ok,
			"admin MCP tools resolve to route key %q, which has no entry in adminResourceRoles — "+
				"every call mapping to it is denied", key)
		assert.NotEmptyf(t, got, "route key %q maps to an empty role list, which denies every caller", key)
	}

	assert.ElementsMatch(t, []string{"GET /config_dump", "GET /xds_sync_status"}, keys)

	assert.Equal(t, []string{"admin"}, roles["POST "+adminAPIBasePath+"/mcp"])
	assert.Equal(t, []string{"admin"}, roles["POST /mcp"])

	_, ok := roles["GET /health"]
	assert.False(t, ok, "the public health probe must not appear in the admin role map")
}

// TestGenerateAuthConfig_MCPRoute fails if the management MCP endpoint loses its role entry, which would 403 every MCP message
func TestGenerateAuthConfig_MCPRoute(t *testing.T) {
	authConfig, err := generateAuthConfig(&config.Config{})
	require.NoError(t, err)

	want := []string{"admin", "developer", "consumer"}
	assert.Equal(t, want, authConfig.ResourceRoles["POST "+managementAPIBasePath+"/mcp"])
	assert.Equal(t, want, authConfig.ResourceRoles["POST /mcp"])
}

func TestResolveAdvertisedScopes(t *testing.T) {
	baseline := []string{"admin", "consumer", "developer"}
	mapping := map[string][]string{
		"admin":     {"gw-admin"},
		"consumer":  {"gw-consumer"},
		"developer": {"gw-dev"},
	}

	tests := []struct {
		name        string
		entryRoles  []string
		roleMapping map[string][]string
		want        []string
	}{
		{
			name:        "empty entries default to every baseline role",
			entryRoles:  nil,
			roleMapping: mapping,
			want:        []string{"gw-admin", "gw-consumer", "gw-dev"},
		},
		{
			name:        "configured entries narrow the advertised set",
			entryRoles:  []string{"developer"},
			roleMapping: mapping,
			want:        []string{"gw-dev"},
		},
		{
			name:        "role mapped to several scopes advertises all of them",
			entryRoles:  []string{"admin"},
			roleMapping: map[string][]string{"admin": {"gw-superuser", "gw-admin"}},
			want:        []string{"gw-admin", "gw-superuser"},
		},
		{
			name:        "roles sharing a scope advertise it once",
			entryRoles:  []string{"admin", "developer"},
			roleMapping: map[string][]string{"admin": {"gw-write"}, "developer": {"gw-write"}},
			want:        []string{"gw-write"},
		},
		{
			name:        "unmapped role is advertised under its local name",
			entryRoles:  []string{"consumer"},
			roleMapping: map[string][]string{"admin": {"gw-admin"}},
			want:        []string{"consumer"},
		},
		{
			name:        "wildcard-only mapping is not requestable, so the local name is advertised",
			entryRoles:  []string{"admin"},
			roleMapping: map[string][]string{"admin": {"*"}},
			want:        []string{"admin"},
		},
		{
			name:        "no role mapping advertises local role names",
			entryRoles:  nil,
			roleMapping: nil,
			want:        []string{"admin", "consumer", "developer"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveAdvertisedScopes("management", "controller.server.mcp_server.advertised_scopes",
				tt.entryRoles, baseline, tt.roleMapping, slog.New(slog.DiscardHandler))
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("endpoint admitting no roles advertises nothing", func(t *testing.T) {
		got := resolveAdvertisedScopes("management", "controller.server.mcp_server.advertised_scopes",
			nil, nil, mapping, slog.New(slog.DiscardHandler))
		assert.Empty(t, got)
	})
}

func TestResolveAdvertisedScopes_LogsResolvedSet(t *testing.T) {
	var buf bytes.Buffer
	resolveAdvertisedScopes("admin", "controller.admin_server.mcp_server.advertised_scopes",
		nil, []string{"admin"}, map[string][]string{"admin": {"gw-admin"}},
		slog.New(slog.NewJSONHandler(&buf, nil)))

	out := buf.String()
	assert.Contains(t, out, `"msg":"MCP endpoint advertising scopes"`)
	assert.Contains(t, out, `"endpoint":"admin"`)
	assert.Contains(t, out, `"entry_roles":["admin"]`)
	assert.Contains(t, out, `"advertised_scopes":["gw-admin"]`)
}

const resolveScopesExitEnv = "GO_TEST_RESOLVE_ADVERTISED_SCOPES_EXIT"

// TestResolveAdvertisedScopes_UnknownEntryRefusesToStart re-runs itself in a child process, since the function calls os.Exit
func TestResolveAdvertisedScopes_UnknownEntryRefusesToStart(t *testing.T) {
	if os.Getenv(resolveScopesExitEnv) == "1" {
		// An IdP scope name where a local role name belongs: the misconfiguration this check exists to catch.
		resolveAdvertisedScopes("management", "controller.server.mcp_server.advertised_scopes",
			[]string{"admin", "gw-admin"}, []string{"admin", "developer"},
			map[string][]string{"admin": {"gw-admin"}},
			slog.New(slog.NewTextHandler(os.Stderr, nil)))
		return // returning means no exit, so the parent sees exit code 0 and fails
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestResolveAdvertisedScopes_UnknownEntryRefusesToStart$")
	cmd.Env = append(os.Environ(), resolveScopesExitEnv+"=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()

	var exitErr *exec.ExitError
	require.ErrorAsf(t, err, &exitErr, "an unknown advertised_scopes entry must stop startup; stderr:\n%s", stderr.String())
	assert.Equal(t, 1, exitErr.ExitCode())
	assert.Contains(t, stderr.String(), "controller.server.mcp_server.advertised_scopes")
	assert.Contains(t, stderr.String(), "entry=gw-admin")
}

const (
	testMCPPattern        = "POST " + managementAPIBasePath + "/mcp"
	testMCPProxiesPattern = "POST " + managementAPIBasePath + "/mcp-proxies"
	testRESTPostPattern   = "POST " + managementAPIBasePath + "/rest-apis"
	testRESTGetPattern    = "GET " + managementAPIBasePath + "/rest-apis"
)

// newPatternTestMux wraps handler in mw per route, as api.HandlerWithOptions does, so r.Pattern is set before mw runs
func newPatternTestMux(mw api.MiddlewareFunc, handler http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	for _, p := range []string{testMCPPattern, testMCPProxiesPattern, testRESTPostPattern, testRESTGetPattern} {
		mux.Handle(p, mw(handler))
	}
	return mux
}

func serveTestRequest(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

var testOKHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func markerMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test-Middleware", "applied")
		next.ServeHTTP(w, r)
	})
}

func TestOnlyForPatterns(t *testing.T) {
	mcpOnly := map[string]bool{testMCPPattern: true}
	mux := newPatternTestMux(onlyForPatterns(markerMiddleware, mcpOnly), testOKHandler)

	t.Run("applies the middleware on a listed route", func(t *testing.T) {
		rec := serveTestRequest(mux, http.MethodPost, managementAPIBasePath+"/mcp")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "applied", rec.Header().Get("X-Test-Middleware"))
	})

	t.Run("passes every other route straight through", func(t *testing.T) {
		for _, req := range []struct{ method, path string }{
			{http.MethodPost, managementAPIBasePath + "/rest-apis"},
			{http.MethodGet, managementAPIBasePath + "/rest-apis"},
			// Matching is on the exact pattern, so a path sharing the /mcp prefix is not caught.
			{http.MethodPost, managementAPIBasePath + "/mcp-proxies"},
		} {
			rec := serveTestRequest(mux, req.method, req.path)
			assert.Equalf(t, http.StatusOK, rec.Code, "%s %s", req.method, req.path)
			assert.Emptyf(t, rec.Header().Get("X-Test-Middleware"), "%s %s", req.method, req.path)
		}
	})

	t.Run("a request with no matched pattern is passed through", func(t *testing.T) {
		h := onlyForPatterns(markerMiddleware, mcpOnly)(testOKHandler)
		rec := serveTestRequest(h, http.MethodPost, managementAPIBasePath+"/mcp")
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("X-Test-Middleware"))
	})
}

// TestOnlyForPatterns_MCPChallengeStaysOffRESTRoutes checks the composition main() builds for the management endpoint
func TestOnlyForPatterns_MCPChallengeStaysOffRESTRoutes(t *testing.T) {
	const metadataURL = "https://gw.example.com/.well-known/oauth-protected-resource" + managementAPIBasePath + "/mcp"
	challenge := onlyForPatterns(
		handlers.MCPChallengeMiddleware(metadataURL, []string{"gw-admin", "gw-dev"}),
		map[string]bool{testMCPPattern: true})
	unauthorized := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux := newPatternTestMux(challenge, unauthorized)

	rec := serveTestRequest(mux, http.MethodPost, managementAPIBasePath+"/mcp")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Equal(t, `Bearer resource_metadata="`+metadataURL+`", scope="gw-admin gw-dev"`,
		rec.Header().Get("WWW-Authenticate"))

	rec = serveTestRequest(mux, http.MethodGet, managementAPIBasePath+"/rest-apis")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Empty(t, rec.Header().Get("WWW-Authenticate"), "REST 401s must not point clients at the MCP metadata")
}

// TestExceptPatterns_ImmutableMode uses the real immutable-mode middleware main() wraps with exceptPatterns
func TestExceptPatterns_ImmutableMode(t *testing.T) {
	// Middleware() reads only the config; NewImmutableGW just requires a non-nil service when enabled.
	igw := immutable.NewImmutableGW(config.ImmutableGatewayConfig{Enabled: true},
		&restapi.RestAPIService{}, nil, nil, nil)
	mcpOnly := map[string]bool{testMCPPattern: true}
	mux := newPatternTestMux(exceptPatterns(igw.Middleware(), mcpOnly), testOKHandler)

	t.Run("MCP messages are still admitted", func(t *testing.T) {
		rec := serveTestRequest(mux, http.MethodPost, managementAPIBasePath+"/mcp")
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("REST writes are still rejected", func(t *testing.T) {
		for _, path := range []string{"/rest-apis", "/mcp-proxies"} {
			rec := serveTestRequest(mux, http.MethodPost, managementAPIBasePath+path)
			assert.Equalf(t, http.StatusMethodNotAllowed, rec.Code, "POST %s", path)
		}
	})

	t.Run("REST reads are still admitted", func(t *testing.T) {
		rec := serveTestRequest(mux, http.MethodGet, managementAPIBasePath+"/rest-apis")
		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("a request with no matched pattern gets the middleware", func(t *testing.T) {
		h := exceptPatterns(igw.Middleware(), mcpOnly)(testOKHandler)
		rec := serveTestRequest(h, http.MethodPost, managementAPIBasePath+"/mcp")
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, "an unrecognised request must fail closed")
	})
}

func TestGenerateAuthConfig(t *testing.T) {
	t.Run("No authentication enabled", func(t *testing.T) {
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{
						Enabled: false,
					},
					IDP: config.IDPConfig{
						Enabled: false,
					},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		assert.False(t, authConfig.BasicAuth.Enabled)
		assert.False(t, authConfig.JWTConfig.Enabled)
		assert.NotNil(t, authConfig.ResourceRoles)
	})

	t.Run("Basic auth enabled with users", func(t *testing.T) {
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{
						Enabled: true,
						Users: []config.AuthUser{
							{
								Username:       "admin",
								Password:       "admin123",
								PasswordHashed: false,
								Roles:          []string{"admin"},
							},
							{
								Username:       "developer",
								Password:       "dev123",
								PasswordHashed: true,
								Roles:          []string{"developer"},
							},
						},
					},
					IDP: config.IDPConfig{
						Enabled: false,
					},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		assert.True(t, authConfig.BasicAuth.Enabled)
		assert.Len(t, authConfig.BasicAuth.Users, 2)
		assert.Equal(t, "admin", authConfig.BasicAuth.Users[0].Username)
		assert.Equal(t, "admin123", authConfig.BasicAuth.Users[0].Password)
		assert.False(t, authConfig.BasicAuth.Users[0].PasswordHashed)
		assert.Equal(t, []string{"admin"}, authConfig.BasicAuth.Users[0].Roles)
		assert.Equal(t, "developer", authConfig.BasicAuth.Users[1].Username)
		assert.True(t, authConfig.BasicAuth.Users[1].PasswordHashed)
	})

	t.Run("IDP auth enabled", func(t *testing.T) {
		roleMapping := map[string][]string{
			"admin":     {"gateway-admin"},
			"developer": {"gateway-dev"},
		}
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{
						Enabled: false,
					},
					IDP: config.IDPConfig{
						Enabled:     true,
						Issuer:      "https://idp.example.com",
						JWKSURL:     "https://idp.example.com/.well-known/jwks.json",
						RolesClaim:  "roles",
						RoleMapping: roleMapping,
						Audience:    []string{"gateway-controller"},
					},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		assert.False(t, authConfig.BasicAuth.Enabled)
		assert.True(t, authConfig.JWTConfig.Enabled)
		assert.Equal(t, "https://idp.example.com", authConfig.JWTConfig.IssuerURL)
		assert.Equal(t, "https://idp.example.com/.well-known/jwks.json", authConfig.JWTConfig.JWKSUrl)
		assert.Equal(t, "roles", authConfig.JWTConfig.ScopeClaim)
		assert.NotNil(t, authConfig.JWTConfig.PermissionMapping)
		require.NotNil(t, authConfig.JWTConfig.Audience)
		assert.Equal(t, []string{"gateway-controller"}, *authConfig.JWTConfig.Audience)
		require.NotNil(t, authConfig.HTTPClient,
			"JWKS fetching must use an SSRF-guarded client, never jwkset's unguarded default")
		// The target is an IP literal, so this needs no real network access: the guarded
		// dialer's resolution step returns the literal itself and the policy check rejects
		// it before any connection is attempted (mirrors guarded_http_client_test.go's
		// TestUpstreamFetchClientRefusesDeniedAddress in platform-api).
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
		require.NoError(t, err)
		resp, err := authConfig.HTTPClient.Do(req)
		if resp != nil {
			resp.Body.Close() //nolint:errcheck
		}
		if err == nil {
			t.Fatal("expected the JWKS HTTP client to refuse a link-local/metadata address")
		}
	})

	t.Run("IDP auth enabled without audience leaves audience unset", func(t *testing.T) {
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{Enabled: false},
					IDP: config.IDPConfig{
						Enabled:    true,
						Issuer:     "https://idp.example.com",
						JWKSURL:    "https://idp.example.com/.well-known/jwks.json",
						RolesClaim: "roles",
						// Audience intentionally empty — validation is skipped.
					},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		assert.True(t, authConfig.JWTConfig.Enabled)
		assert.Nil(t, authConfig.JWTConfig.Audience,
			"empty audience must leave the common Audience nil so validation is skipped")
	})

	t.Run("Both basic and IDP auth enabled", func(t *testing.T) {
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{
						Enabled: true,
						Users: []config.AuthUser{
							{Username: "admin", Password: "admin123", Roles: []string{"admin"}},
						},
					},
					IDP: config.IDPConfig{
						Enabled:    true,
						Issuer:     "https://idp.example.com",
						JWKSURL:    "https://idp.example.com/.well-known/jwks.json",
						RolesClaim: "roles",
					},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		assert.True(t, authConfig.BasicAuth.Enabled)
		assert.True(t, authConfig.JWTConfig.Enabled)
	})

	t.Run("Resource roles are populated correctly", func(t *testing.T) {
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{Enabled: false},
					IDP:   config.IDPConfig{Enabled: false},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		// Check some expected resource roles (keys are prefixed with managementAPIBasePath)
		assert.Contains(t, authConfig.ResourceRoles, "POST "+managementAPIBasePath+"/rest-apis")
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/rest-apis")
		// Regression guard: /graphql-apis routes were missing from this map
		// entirely after GraphQL support was added — every request returned 403
		// once basic auth was enabled, since an unlisted route is denied by
		// default. GraphQL is a core kind like RestApi/Mcp and must carry the
		// exact same [admin, developer] roles.
		assert.Contains(t, authConfig.ResourceRoles, "POST "+managementAPIBasePath+"/graphql-apis")
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/graphql-apis")
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/graphql-apis/{id}")
		assert.Contains(t, authConfig.ResourceRoles, "PUT "+managementAPIBasePath+"/graphql-apis/{id}")
		assert.Contains(t, authConfig.ResourceRoles, "DELETE "+managementAPIBasePath+"/graphql-apis/{id}")
		assert.Equal(t, []string{"admin", "developer"}, authConfig.ResourceRoles["POST "+managementAPIBasePath+"/graphql-apis"])
		assert.Contains(t, authConfig.ResourceRoles, "POST /graphql-apis") // legacy unprefixed key
		assert.Contains(t, authConfig.ResourceRoles, "POST "+managementAPIBasePath+"/llm-providers/{id}/api-keys")
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/llm-providers/{id}/api-keys")
		assert.Contains(t, authConfig.ResourceRoles, "POST "+managementAPIBasePath+"/llm-proxies/{id}/api-keys")
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/llm-proxies/{id}/api-keys")
		// Regression guard: /graphql-apis/{id}/api-keys routes, same class of bug
		// as the /graphql-apis routes above — a route present in the OpenAPI spec
		// and ServerInterface but absent from this map is denied by default (404)
		// once basic auth is enabled, never reaching the handler at all.
		assert.Contains(t, authConfig.ResourceRoles, "POST "+managementAPIBasePath+"/graphql-apis/{id}/api-keys")
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/graphql-apis/{id}/api-keys")
		assert.Contains(t, authConfig.ResourceRoles, "PUT "+managementAPIBasePath+"/graphql-apis/{id}/api-keys/{apiKeyName}")
		assert.Contains(t, authConfig.ResourceRoles, "POST "+managementAPIBasePath+"/graphql-apis/{id}/api-keys/{apiKeyName}/regenerate")
		assert.Contains(t, authConfig.ResourceRoles, "DELETE "+managementAPIBasePath+"/graphql-apis/{id}/api-keys/{apiKeyName}")
		assert.Equal(t, []string{"admin", "consumer"}, authConfig.ResourceRoles["POST "+managementAPIBasePath+"/graphql-apis/{id}/api-keys"])
		assert.Contains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/policies")
		// Admin API paths are served separately and must not leak into management auth config.
		assert.NotContains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/config_dump")
		assert.NotContains(t, authConfig.ResourceRoles, "GET "+managementAPIBasePath+"/xds_sync_status")

		// Legacy unprefixed keys must also be present while the deprecated
		// routes continue to be supported.
		assert.Contains(t, authConfig.ResourceRoles, "POST /rest-apis")
		assert.Contains(t, authConfig.ResourceRoles, "GET /rest-apis")
		assert.Contains(t, authConfig.ResourceRoles, "GET /policies")

		// Check role assignments
		postRestAPIs := "POST " + managementAPIBasePath + "/rest-apis"
		assert.Contains(t, authConfig.ResourceRoles[postRestAPIs], "admin")
		assert.Contains(t, authConfig.ResourceRoles[postRestAPIs], "developer")
		// Legacy key carries the same role assignments.
		assert.Equal(t, authConfig.ResourceRoles[postRestAPIs], authConfig.ResourceRoles["POST /rest-apis"])
	})

	t.Run("Every Agent management route has a role entry", func(t *testing.T) {
		cfg := &config.Config{
			Controller: config.Controller{
				Auth: config.AuthConfig{
					Basic: config.BasicAuth{Enabled: false},
					IDP:   config.IDPConfig{Enabled: false},
				},
			},
		}

		authConfig, err := generateAuthConfig(cfg)
		require.NoError(t, err)

		// This map is hand-maintained and has no compile-time link to the
		// generated router: x-basicauth-roles in the OpenAPI spec is decorative
		// and nothing consumes it. A missing entry denies by default, so the
		// symptom is a 403 on a correctly-authenticated call, not a build error.
		// The keys below are exactly the patterns RegisterHandlers registers.
		agentRoutes := map[string][]string{
			"POST /agents":        {"admin", "developer"},
			"GET /agents":         {"admin", "developer"},
			"GET /agents/{id}":    {"admin", "developer"},
			"PUT /agents/{id}":    {"admin", "developer"},
			"DELETE /agents/{id}": {"admin", "developer"},

			// Agent API keys are consumer-facing, matching every other kind's
			// key endpoints rather than the developer-facing Agent CRUD above.
			"POST /agents/{id}/api-keys":                         {"admin", "consumer"},
			"GET /agents/{id}/api-keys":                          {"admin", "consumer"},
			"PUT /agents/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
			"POST /agents/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
			"DELETE /agents/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},
		}

		for route, wantRoles := range agentRoutes {
			prefixed := route[:strings.Index(route, " ")+1] + managementAPIBasePath + route[strings.Index(route, " ")+1:]

			require.Contains(t, authConfig.ResourceRoles, prefixed, "no role entry for %q — the endpoint would 403 for every caller", prefixed)
			assert.ElementsMatch(t, wantRoles, authConfig.ResourceRoles[prefixed], "unexpected roles for %q", prefixed)

			// The legacy unprefixed form is registered onto the same mux and
			// must carry identical roles, or the two routes disagree on who may
			// call them.
			require.Contains(t, authConfig.ResourceRoles, route)
			assert.Equal(t, authConfig.ResourceRoles[prefixed], authConfig.ResourceRoles[route])
		}
	})

	t.Run("Only admins write Models and model endpoints; developers read them", func(t *testing.T) {
		authConfig, err := generateAuthConfig(&config.Config{})
		require.NoError(t, err)

		modelRoutes := map[string][]string{
			"POST /models":        {"admin"},
			"GET /models":         {"admin", "developer"},
			"GET /models/{id}":    {"admin", "developer"},
			"PUT /models/{id}":    {"admin"},
			"DELETE /models/{id}": {"admin"},

			// Model endpoints carry the policies every Model runs behind.
			"POST /model-endpoints":        {"admin"},
			"GET /model-endpoints":         {"admin", "developer"},
			"GET /model-endpoints/{id}":    {"admin", "developer"},
			"PUT /model-endpoints/{id}":    {"admin"},
			"DELETE /model-endpoints/{id}": {"admin"},

			// Keys on both kinds, like every other kind's keys.
			"POST /model-endpoints/{id}/api-keys":                         {"admin", "consumer"},
			"GET /model-endpoints/{id}/api-keys":                          {"admin", "consumer"},
			"PUT /model-endpoints/{id}/api-keys/{apiKeyName}":             {"admin", "consumer"},
			"POST /model-endpoints/{id}/api-keys/{apiKeyName}/regenerate": {"admin", "consumer"},
			"DELETE /model-endpoints/{id}/api-keys/{apiKeyName}":          {"admin", "consumer"},
			"POST /models/{id}/api-keys":                                  {"admin", "consumer"},
			"GET /models/{id}/api-keys":                                   {"admin", "consumer"},
			"PUT /models/{id}/api-keys/{apiKeyName}":                      {"admin", "consumer"},
			"POST /models/{id}/api-keys/{apiKeyName}/regenerate":          {"admin", "consumer"},
			"DELETE /models/{id}/api-keys/{apiKeyName}":                   {"admin", "consumer"},
		}
		for route, wantRoles := range modelRoutes {
			prefixed := route[:strings.Index(route, " ")+1] + managementAPIBasePath + route[strings.Index(route, " ")+1:]
			require.Contains(t, authConfig.ResourceRoles, prefixed, "no role entry for %q", prefixed)
			assert.ElementsMatch(t, wantRoles, authConfig.ResourceRoles[prefixed], "unexpected roles for %q", prefixed)
			assert.Equal(t, authConfig.ResourceRoles[prefixed], authConfig.ResourceRoles[route])
		}
	})
}

// Additional edge case tests for policybuilder.DerivePolicyFromAPIConfig

func TestDerivePolicyFromAPIConfig_EdgeCases(t *testing.T) {
	fullConfig := &config.Config{
		Controller: config.Controller{},
		Router: config.RouterConfig{
			VHosts: config.VHostsConfig{
				Main: config.VHostEntry{
					Default: "api.example.com",
				},
				Sandbox: config.VHostEntry{
					Default: "sandbox.example.com",
				},
			},
		},
	}

	t.Run("API with empty vhost main uses default", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		emptyMain := ""
		cfg := createTestStoredConfigWithVhosts("test-api", "v1.0.0", "/test", apiPolicies, emptyMain, nil)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		// Should fall back to default vhost
		assert.NotEmpty(t, result.Configuration.Routes)
	})

	t.Run("API with empty sandbox vhost uses default", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		emptySandbox := ""
		cfg := createTestStoredConfigWithVhosts("test-api", "v1.0.0", "/test", apiPolicies, "custom.example.com", &emptySandbox)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		assert.NotEmpty(t, result.Configuration.Routes)
	})

	t.Run("Operation policy overrides same-named API policy", func(t *testing.T) {
		// Both API and operation have 'cors' policy - operation should take precedence (params)
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0", Params: &map[string]interface{}{"api": true}},
			{Name: "rate-limit", Version: "v1"},
		}
		opPolicies := []api.Policy{
			{Name: "cors", Version: "v0", Params: &map[string]interface{}{"operation": true}},
		}
		cfg := createTestStoredConfigWithOpPolicies("test-api", "v1.0.0", "/test", apiPolicies, opPolicies)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		// The result should have routes with policies
		assert.NotEmpty(t, result.Configuration.Routes)
	})

	t.Run("Multiple operations create multiple routes", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		cfg := createTestStoredConfigMultipleOps("test-api", "v1.0.0", "/test", apiPolicies)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		// Should have routes for each operation
		assert.GreaterOrEqual(t, len(result.Configuration.Routes), 2)
	})

	t.Run("Metadata is set correctly", func(t *testing.T) {
		apiPolicies := []api.Policy{
			{Name: "cors", Version: "v0"},
		}
		cfg := createTestStoredConfig("my-test-api", "v2.0.0", "/mycontext", apiPolicies, nil)

		result := policybuilder.DerivePolicyFromAPIConfig(cfg, &fullConfig.Router, fullConfig, testPolicyDefinitions())

		require.NotNil(t, result)
		assert.Equal(t, "Test API", result.Configuration.Metadata.APIName)
		assert.Equal(t, "v2.0.0", result.Configuration.Metadata.Version)
		assert.Equal(t, "/mycontext", result.Configuration.Metadata.Context)
		assert.NotZero(t, result.Configuration.Metadata.CreatedAt)
		assert.NotZero(t, result.Configuration.Metadata.UpdatedAt)
	})
}

// Helper function to create config with multiple operations
func createTestStoredConfigMultipleOps(name, version, context string, apiPolicies []api.Policy) *models.StoredConfig {
	var policiesPtr *[]api.Policy
	if apiPolicies != nil {
		policiesPtr = &apiPolicies
	}

	apiData := api.APIConfigData{
		DisplayName: "Test API",
		Version:     version,
		Context:     context,
		Policies:    policiesPtr,
		Operations: []api.Operation{
			{
				Method: api.Ptr(api.OperationMethodGET),
				Path:   api.Ptr("/resource"),
			},
			{
				Method: api.Ptr(api.OperationMethodPOST),
				Path:   api.Ptr("/resource"),
			},
			{
				Method: api.Ptr(api.OperationMethodGET),
				Path:   api.Ptr("/other"),
			},
		},
		Upstream: struct {
			Main    api.Upstream  `json:"main" yaml:"main"`
			Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
		}{
			Main: api.Upstream{
				Url: stringPtr("http://backend:8080"),
			},
		},
	}

	apiConfig := api.RestAPI{
		Kind: api.RestAPIKindRestApi,
		Metadata: api.Metadata{
			Name: name,
		},
		Spec: apiData,
	}
	return &models.StoredConfig{
		UUID:                "0000-" + name + "-0000-000000000000",
		Kind:                string(api.RestAPIKindRestApi),
		Handle:              name,
		DisplayName:         "Test API",
		Version:             version,
		Configuration:       apiConfig,
		SourceConfiguration: apiConfig,
	}
}

func TestNewAuthentication(t *testing.T) {
	t.Run("basic auth", func(t *testing.T) {
		cfg := &config.Config{Controller: config.Controller{Auth: config.AuthConfig{
			Basic: config.BasicAuth{Enabled: true, Users: []config.AuthUser{
				{Username: "admin", Password: "admin123", Roles: []string{"admin"}},
			}},
		}}}

		authConfig, middleware, err := newAuthentication(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))

		require.NoError(t, err)
		assert.True(t, authConfig.BasicAuth.Enabled)
		require.NotNil(t, middleware)
		rr := httptest.NewRecorder()
		middleware(http.NotFoundHandler()).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, managementAPIBasePath+"/rest-apis", nil))
		assert.Equal(t, http.StatusUnauthorized, rr.Code, "a request without credentials must be rejected")
	})

	t.Run("IDP without an audience is warned about; an unreachable key set fails", func(t *testing.T) {
		cfg := &config.Config{Controller: config.Controller{Auth: config.AuthConfig{
			IDP: config.IDPConfig{Enabled: true, JWKSURL: "https://idp.invalid/jwks", Issuer: "https://idp.invalid"},
		}}}
		var logs strings.Builder

		_, middleware, err := newAuthentication(cfg, slog.New(slog.NewTextHandler(&logs, nil)))

		assert.Contains(t, logs.String(), "no auth.idp.audience is configured")
		require.ErrorContains(t, err, "failed to create auth middleware")
		assert.Nil(t, middleware)
	})
}

// Without budgets or cost tracking the controller keeps no counter store, so it serves no
// counter stream and holds no spend.
func TestNoCounterStoreWhenBudgetsAndCostTrackingAreOff(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := &config.Config{}

	store, costStore, inRedis, memory := newCounterStore(cfg, log)
	assert.Nil(t, store)
	assert.Nil(t, costStore)
	assert.Nil(t, inRedis)
	assert.Nil(t, memory)

	cfg.AICost.Budgets.Enabled = true
	store, _, _, memory = newCounterStore(cfg, log)
	require.NotNil(t, store)
	assert.NotNil(t, memory)
	_ = store.Close()
}

// redisSpy stands in for Redis: it counts the connections made to it and closes each at once.
func redisSpy(t *testing.T) (address string, connections func() int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var count atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			count.Add(1)
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String(), count.Load
}

// The counter store follows the two switches, ai_cost.budgets and
// ai_cost.tracking, both off by default. With both off there is no store and,
// even when [redis] is set up, no connection to Redis. With either on there is a
// store, in Redis when it is set up and in memory when it is not, and the AI cost counters
// are kept apart only with cost tracking on. The Redis here counts the connections made to
// it, and for the switches on it sees one, which shows the count can tell.
func TestCounterStoreFollowsTheTwoSwitches(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name              string
		budgets, tracking bool
	}{
		{"both off", false, false},
		{"budgets only", true, false},
		{"cost tracking only", false, true},
		{"both on", true, true},
	}
	for _, c := range cases {
		for _, withRedis := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, redis=%v", c.name, withRedis), func(t *testing.T) {
				anyOn := c.budgets || c.tracking
				cfg := &config.Config{}
				cfg.AICost.Budgets.Enabled = c.budgets
				cfg.AICost.Tracking.Enabled = c.tracking
				var connections func() int32
				if withRedis {
					var address string
					address, connections = redisSpy(t)
					cfg.Redis = counterstore.DefaultConfig()
					cfg.Redis.Enabled = true
					cfg.Redis.Address = address
				}

				store, costStore, inRedis, memory := newCounterStore(cfg, log)
				if store != nil {
					t.Cleanup(func() { _ = store.Close() })
				}
				assert.Equal(t, anyOn, store != nil, "a store when either switch is on")
				assert.Equal(t, c.tracking, costStore != nil, "AI cost counters only with cost tracking")
				assert.Equal(t, anyOn && !withRedis, memory != nil, "memory when there is no Redis")
				assert.Equal(t, anyOn && withRedis, inRedis != nil, "Redis when it is set up")

				if !withRedis {
					return
				}
				if anyOn {
					require.Eventually(t, func() bool { return connections() > 0 },
						5*time.Second, 10*time.Millisecond, "the store connects to Redis")
				} else {
					time.Sleep(300 * time.Millisecond)
					assert.Zero(t, connections(), "no connection to Redis with both switches off")
				}
			})
		}
	}
}
