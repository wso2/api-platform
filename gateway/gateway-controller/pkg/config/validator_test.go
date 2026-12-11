/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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

package config

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
)

func TestValidator_URLFriendlyName(t *testing.T) {
	validator := NewAPIValidator()

	tests := []struct {
		name        string
		apiName     string
		shouldError bool
		errorMsg    string
	}{
		{
			name:        "valid name with spaces",
			apiName:     "Weather API",
			shouldError: false,
		},
		{
			name:        "valid name with hyphens",
			apiName:     "Weather-API",
			shouldError: false,
		},
		{
			name:        "valid name with underscores",
			apiName:     "Weather_API",
			shouldError: false,
		},
		{
			name:        "valid name with dots",
			apiName:     "Weather.API",
			shouldError: false,
		},
		{
			name:        "valid name alphanumeric",
			apiName:     "WeatherAPI123",
			shouldError: false,
		},
		{
			name:        "invalid name with slash",
			apiName:     "Weather/API",
			shouldError: true,
			errorMsg:    "API display name must be URL-friendly",
		},
		{
			name:        "invalid name with question mark",
			apiName:     "Weather?API",
			shouldError: true,
			errorMsg:    "API display name must be URL-friendly",
		},
		{
			name:        "invalid name with ampersand",
			apiName:     "Weather&API",
			shouldError: true,
			errorMsg:    "API display name must be URL-friendly",
		},
		{
			name:        "invalid name with hash",
			apiName:     "Weather#API",
			shouldError: true,
			errorMsg:    "API display name must be URL-friendly",
		},
		{
			name:        "invalid name with percent",
			apiName:     "Weather%API",
			shouldError: true,
			errorMsg:    "API display name must be URL-friendly",
		},
		{
			name:        "invalid name with brackets",
			apiName:     "Weather[API]",
			shouldError: true,
			errorMsg:    "API display name must be URL-friendly",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &api.RestAPI{
				ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
				Kind:       api.RestAPIKindRestApi,
				Spec: api.APIConfigData{
					DisplayName: tt.apiName,
					Version:     "v1.0",
					Context:     "/test",
					Upstream: struct {
						Main    api.Upstream  `json:"main" yaml:"main"`
						Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
					}{
						Main: api.Upstream{
							Url: func() *string { s := "http://example.com"; return &s }(),
						},
					},
					Operations: []api.Operation{
						{Method: api.Ptr(api.OperationMethod("GET")), Path: api.Ptr("/test")},
					},
				},
			}

			errors := validator.Validate(config)

			// Check if we got errors when we expected them
			hasNameError := false
			for _, err := range errors {
				if err.Field == "spec.displayName" {
					hasNameError = true
					if tt.shouldError && tt.errorMsg != "" {
						if err.Message[:len(tt.errorMsg)] != tt.errorMsg {
							t.Errorf("Expected error message to start with '%s', got '%s'", tt.errorMsg, err.Message)
						}
					}
					break
				}
			}

			if tt.shouldError && !hasNameError {
				t.Errorf("Expected validation error for name '%s', but got none", tt.apiName)
			}

			if !tt.shouldError && hasNameError {
				t.Errorf("Did not expect validation error for name '%s', but got one", tt.apiName)
			}
		})
	}
}

func TestValidateAuthConfig_BothAuthDisabled_AllowsNoAuthMode(t *testing.T) {
	// Test that validation allows no-auth mode when both auth methods are disabled
	config := &Config{
		Controller: Controller{
			Auth: AuthConfig{
				Basic: BasicAuth{
					Enabled: false,
				},
				IDP: IDPConfig{
					Enabled: false,
				},
			},
		},
	}

	err := config.validateAuthConfig()
	assert.NoError(t, err)
}

func TestValidateAuthConfig_BasicAuthEnabled(t *testing.T) {
	// Test that validation passes when basic auth is enabled
	config := &Config{
		Controller: Controller{
			Auth: AuthConfig{
				Basic: BasicAuth{
					Enabled: true,
					Users: []AuthUser{
						{Username: "admin", Password: "pass", Roles: []string{"admin"}},
					},
				},
				IDP: IDPConfig{
					Enabled: false,
				},
			},
		},
	}

	err := config.validateAuthConfig()
	assert.NoError(t, err)
}

func TestValidateAuthConfig_IDPAuthEnabled(t *testing.T) {
	// Test that validation passes when IDP auth is enabled
	config := &Config{
		Controller: Controller{
			Auth: AuthConfig{
				Basic: BasicAuth{
					Enabled: false,
				},
				IDP: IDPConfig{
					Enabled:    true,
					JWKSURL:    "https://idp.example.com/jwks",
					RolesClaim: "roles",
				},
			},
		},
	}

	err := config.validateAuthConfig()
	assert.NoError(t, err)
}

func TestValidateAuthConfig_IDPAuthEnabledEmptyRolesClaim_FailsClosed(t *testing.T) {
	// IDP enabled with an empty roles_claim is almost always a misconfiguration:
	// the JWT authenticator retains authorization and resolves such tokens to
	// zero roles, so every role-protected route would deny by default. Fail fast
	// at startup with a clear error rather than starting in that state.
	config := &Config{
		Controller: Controller{
			Auth: AuthConfig{
				Basic: BasicAuth{Enabled: false},
				IDP: IDPConfig{
					Enabled:    true,
					JWKSURL:    "https://idp.example.com/jwks",
					RolesClaim: "",
				},
			},
		},
	}

	err := config.validateAuthConfig()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "roles_claim is empty")
}

func TestValidateAuthConfig_BothAuthEnabled(t *testing.T) {
	// Test that validation passes when both auth methods are enabled
	config := &Config{
		Controller: Controller{
			Auth: AuthConfig{
				Basic: BasicAuth{
					Enabled: true,
					Users: []AuthUser{
						{Username: "admin", Password: "pass", Roles: []string{"admin"}},
					},
				},
				IDP: IDPConfig{
					Enabled:    true,
					JWKSURL:    "https://idp.example.com/jwks",
					RolesClaim: "roles",
				},
			},
		},
	}

	err := config.validateAuthConfig()
	assert.NoError(t, err)
}

func TestValidateAuthConfig_BasicAuthEnabledNoUsers_AllowsNoAuthMode(t *testing.T) {
	// Basic auth enabled with an empty user list is allowed: it degrades to the
	// auth middleware's no-auth passthrough (which logs its own warning). Only a
	// user that is present but empty-valued is rejected — see the empty-credential
	// test below. The shipped config always defines a user, so its unset-env case
	// hits that check, not this one.
	config := &Config{
		Controller: Controller{
			Auth: AuthConfig{
				Basic: BasicAuth{
					Enabled: true,
					Users:   []AuthUser{},
				},
			},
		},
	}

	err := config.validateAuthConfig()
	assert.NoError(t, err)
}

func TestValidateAuthConfig_BasicAuthEnabledEmptyCredential_FailsClosed(t *testing.T) {
	// A user present but with an empty username or password (e.g. an unset
	// {{ env }} token) is just as unenforceable as no user at all.
	for _, tc := range []struct {
		name string
		user AuthUser
	}{
		{"empty password", AuthUser{Username: "admin", Password: "", Roles: []string{"admin"}}},
		{"empty username", AuthUser{Username: "", Password: "hash", Roles: []string{"admin"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := &Config{
				Controller: Controller{
					Auth: AuthConfig{
						Basic: BasicAuth{
							Enabled: true,
							Users:   []AuthUser{tc.user},
						},
					},
				},
			}

			err := config.validateAuthConfig()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "empty username or password")
		})
	}
}

func TestValidator_LabelsValidation(t *testing.T) {
	validator := NewAPIValidator()

	tests := []struct {
		name        string
		labels      map[string]string
		shouldError bool
		errorMsg    string
	}{
		{
			name:        "valid labels without spaces",
			labels:      map[string]string{"environment": "production", "team": "backend"},
			shouldError: false,
		},
		{
			name:        "valid labels with underscores and hyphens",
			labels:      map[string]string{"app-name": "test-api", "team_id": "123"},
			shouldError: false,
		},
		{
			name:        "valid empty labels map",
			labels:      map[string]string{},
			shouldError: false,
		},
		{
			name:        "valid nil labels",
			labels:      nil,
			shouldError: false,
		},
		{
			name:        "invalid label key with space",
			labels:      map[string]string{"My Label": "value"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
		{
			name:        "invalid label key with multiple spaces",
			labels:      map[string]string{"My Label Key": "value"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
		{
			name:        "invalid label key with leading space",
			labels:      map[string]string{" label": "value"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
		{
			name:        "invalid label key with trailing space",
			labels:      map[string]string{"label ": "value"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
		{
			name:        "multiple labels with one invalid",
			labels:      map[string]string{"valid-key": "value1", "Invalid Key": "value2"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
		{
			name:        "label value can contain spaces",
			labels:      map[string]string{"key": "value with spaces"},
			shouldError: false,
		},
		{
			name:        "invalid label key with tab character",
			labels:      map[string]string{"key\twith\ttab": "value"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
		{
			name:        "invalid label key with newline character",
			labels:      map[string]string{"key\nwith\nnewline": "value"},
			shouldError: true,
			errorMsg:    "contains whitespace",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := &api.RestAPI{
				ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
				Kind:       api.RestAPIKindRestApi,
				Metadata: api.Metadata{
					Name:   "test-api-v1.0",
					Labels: &tt.labels,
				},
				Spec: api.APIConfigData{
					DisplayName: "TestAPI",
					Version:     "v1.0",
					Context:     "/test",
					Upstream: struct {
						Main    api.Upstream  `json:"main" yaml:"main"`
						Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
					}{
						Main: api.Upstream{
							Url: func() *string { s := "http://example.com"; return &s }(),
						},
					},
					Operations: []api.Operation{
						{Method: api.Ptr(api.OperationMethod("GET")), Path: api.Ptr("/test")},
					},
				},
			}

			errors := validator.Validate(config)

			// Check if we got label validation errors when we expected them
			hasLabelError := false
			for _, err := range errors {
				if err.Field == "metadata.labels" {
					hasLabelError = true
					if tt.shouldError && tt.errorMsg != "" {
						if !strings.Contains(err.Message, tt.errorMsg) {
							t.Errorf("Expected error message to contain '%s', got '%s'", tt.errorMsg, err.Message)
						}
					}
					break
				}
			}

			if tt.shouldError && !hasLabelError {
				t.Errorf("Expected validation error for labels %v, but got none", tt.labels)
			}

			if !tt.shouldError && hasLabelError {
				t.Errorf("Did not expect validation error for labels %v, but got one", tt.labels)
			}
		})
	}
}

func TestValidator_LabelsWithAllAPITypes(t *testing.T) {
	validator := NewAPIValidator()

	validLabels := map[string]string{
		"environment": "production",
		"team":        "backend",
		"version":     "v1",
	}

	// Test RestApi
	t.Run("RestApi with valid labels", func(t *testing.T) {
		config := &api.RestAPI{
			ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
			Kind:       api.RestAPIKindRestApi,
			Metadata: api.Metadata{
				Name:   "test-api-v1.0",
				Labels: &validLabels,
			},
			Spec: api.APIConfigData{
				DisplayName: "TestAPI",
				Version:     "v1.0",
				Context:     "/test",
				Upstream: struct {
					Main    api.Upstream  `json:"main" yaml:"main"`
					Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
				}{
					Main: api.Upstream{
						Url: func() *string { s := "http://example.com"; return &s }(),
					},
				},
				Operations: []api.Operation{
					{Method: api.Ptr(api.OperationMethod("GET")), Path: api.Ptr("/test")},
				},
			},
		}

		errors := validator.Validate(config)
		hasLabelError := false
		for _, err := range errors {
			if err.Field == "metadata.labels" {
				hasLabelError = true
				break
			}
		}
		assert.False(t, hasLabelError, "RestApi should accept valid labels")
	})

	// Test with invalid labels for both types
	invalidLabels := map[string]string{"Invalid Key": "value"}

	t.Run("RestApi with invalid labels", func(t *testing.T) {
		config := &api.RestAPI{
			ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
			Kind:       api.RestAPIKindRestApi,
			Metadata: api.Metadata{
				Name:   "test-api-v1.0",
				Labels: &invalidLabels,
			},
			Spec: api.APIConfigData{
				DisplayName: "TestAPI",
				Version:     "v1.0",
				Context:     "/test",
				Upstream: struct {
					Main    api.Upstream  `json:"main" yaml:"main"`
					Sandbox *api.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
				}{
					Main: api.Upstream{
						Url: func() *string { s := "http://example.com"; return &s }(),
					},
				},
				Operations: []api.Operation{
					{Method: api.Ptr(api.OperationMethod("GET")), Path: api.Ptr("/test")},
				},
			},
		}

		errors := validator.Validate(config)
		hasLabelError := false
		for _, err := range errors {
			if err.Field == "metadata.labels" {
				hasLabelError = true
				break
			}
		}
		assert.True(t, hasLabelError, "RestApi should reject labels with spaces in keys")
	})

}

func TestValidateUpstreamDefinitions_Valid(t *testing.T) {
	validator := NewAPIValidator()

	timeout := "30s"
	weight := 80
	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream-1",
			Timeout: &api.UpstreamTimeout{
				Connect: &timeout,
			},
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url:    "http://backend-1:8080",
					Weight: &weight,
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	assert.Empty(t, errors)
}

// A host-only URL with the base path supplied via basePath is the canonical form.
func TestValidateUpstreamDefinitions_WithBasePathValid(t *testing.T) {
	validator := NewAPIValidator()

	basePath := "/api/v2"
	definitions := &[]api.UpstreamDefinition{
		{
			Name:     "my-upstream-1",
			BasePath: &basePath,
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{Url: "http://backend-1:8080"},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	assert.Empty(t, errors)
}

// upstreamDefinitions URLs must be host[:port] only; a path belongs in basePath.
func TestValidateUpstreamDefinitions_URLWithPathRejected(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream-1",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{Url: "http://backend-1:8080/api/v2"},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "basePath")
}

// upstreamDefinitions URLs must be host[:port] only; a query string is dropped.
func TestValidateUpstreamDefinitions_URLWithQueryRejected(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream-1",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{Url: "http://backend-1:8080?foo=bar"},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "query string")
}

// upstreamDefinitions URLs must be host[:port] only; a bare "?" query marker is dropped.
func TestValidateUpstreamDefinitions_URLWithBareQueryRejected(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream-1",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{Url: "http://backend-1:8080?"},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "query string")
}

// upstreamDefinitions URLs must be host[:port] only; a fragment is dropped.
func TestValidateUpstreamDefinitions_URLWithFragmentRejected(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream-1",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{Url: "http://backend-1:8080#section"},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "fragment")
}

// upstreamDefinitions URLs must be host[:port] only; a URL carrying both a query and a
// fragment is rejected with a separate error for each.
func TestValidateUpstreamDefinitions_URLWithQueryAndFragmentRejected(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream-1",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{Url: "http://backend-1:8080?a=1#top"},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 2)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "query string")
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[1].Field)
	assert.Contains(t, errors[1].Message, "fragment")
}

func TestValidateUpstreamDefinitions_DuplicateNames(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend-1:8080",
				},
			},
		},
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend-2:8080",
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[1].name", errors[0].Field)
	assert.Contains(t, errors[0].Message, "Duplicate upstream definition name")
}

func TestValidateUpstreamDefinitions_MissingName(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend:8080",
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].name", errors[0].Field)
	assert.Contains(t, errors[0].Message, "name is required")
}

func TestValidateUpstreamDefinitions_NoUpstreams(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams", errors[0].Field)
	assert.Contains(t, errors[0].Message, "At least one upstream target is required")
}

func TestValidateUpstreamDefinitions_NoURL(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "",
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "URL is required")
}

func TestValidateUpstreamDefinitions_InvalidURL(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "not-a-valid-url",
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.NotEmpty(t, errors)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "must use http or https scheme")
}

func TestValidateUpstreamDefinitions_InvalidURL_MissingHost(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://",
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].url", errors[0].Field)
	assert.Contains(t, errors[0].Message, "URL must include a host")
}

func TestValidateUpstreamDefinitions_InvalidWeight(t *testing.T) {
	validator := NewAPIValidator()

	invalidWeight := 150
	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url:    "http://backend:8080",
					Weight: &invalidWeight,
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstreamDefinitions[0].upstreams[0].weight", errors[0].Field)
	assert.Contains(t, errors[0].Message, "Weight must be between 0 and 100")
}

func TestValidateUpstreamDefinitions_NoTimeout(t *testing.T) {
	validator := NewAPIValidator()

	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend:8080",
				},
			},
		},
	}

	errors := validator.validateUpstreamDefinitions(definitions)
	assert.Empty(t, errors, "No timeout should be valid")
}

// TestValidateUpstreamDefinitions_NonPositiveConnectTimeout asserts that a zero (or otherwise
// non-positive) connect timeout is rejected at validation time. Zero does not disable a connect
// timeout (Envoy requires connect_timeout > 0s and the transformer rejects it), so accepting it
// here would let a definition deploy that can never be translated.
func TestValidateUpstreamDefinitions_NonPositiveConnectTimeout(t *testing.T) {
	validator := NewAPIValidator()

	for _, zero := range []string{"0s", "0ms"} {
		connect := zero
		definitions := &[]api.UpstreamDefinition{
			{
				Name:    "my-upstream",
				Timeout: &api.UpstreamTimeout{Connect: &connect},
				Upstreams: []struct {
					Url    string `json:"url" yaml:"url"`
					Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
				}{
					{Url: "http://backend:8080"},
				},
			},
		}

		errors := validator.validateUpstreamDefinitions(definitions)
		if assert.NotEmpty(t, errors, "connect timeout %q must be rejected (must be positive)", zero) {
			assert.Contains(t, errors[0].Message, "must be positive")
		}
	}
}

func TestValidateUpstreamRef_ValidRef(t *testing.T) {
	validator := NewAPIValidator()

	ref := "my-upstream"
	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend:8080",
				},
			},
		},
	}

	errors := validator.validateUpstreamRef("main", &ref, definitions, false)
	assert.Empty(t, errors)
}

func TestValidateUpstreamRef_RefNotFound(t *testing.T) {
	validator := NewAPIValidator()

	ref := "non-existent"
	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend:8080",
				},
			},
		},
	}

	// Without Backends, a ref must name one of the API's upstream definitions.
	errors := validator.validateUpstreamRef("main", &ref, definitions, false)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstream.main.ref", errors[0].Field)
	assert.Equal(t, "Referenced upstream definition 'non-existent' not found in upstreamDefinitions", errors[0].Message)
}

func TestValidateUpstreamRef_NoDefinitions(t *testing.T) {
	validator := NewAPIValidator()

	ref := "my-upstream"

	errors := validator.validateUpstreamRef("main", &ref, nil, false)
	require.Len(t, errors, 1)
	assert.Equal(t, "spec.upstream.main.ref", errors[0].Field)
	assert.Equal(t, "Referenced upstream definition 'my-upstream' not found: no upstreamDefinitions provided", errors[0].Message)
}

// A ref that names none of the API's upstream definitions names a gateway-wide Backend, which
// must exist: the API is refused as a ref to an unknown definition is, and an undeploy is not.
func TestValidateUpstreamRef_Backend(t *testing.T) {
	backends := map[string]bool{"orders-eu": true}
	var looked []string
	validator := NewAPIValidator()
	validator.SetBackendLookup(func(name string) (bool, error) {
		looked = append(looked, name)
		if name == "broken-db" {
			return false, fmt.Errorf("database is down")
		}
		return backends[name], nil
	})
	definitions := &[]api.UpstreamDefinition{{Name: "orders-eu"}, {Name: "catalog"}}

	t.Run("an existing Backend", func(t *testing.T) {
		looked = nil
		assert.Empty(t, validator.validateUpstreamRef("main", api.Ptr("orders-eu"), nil, false))
		assert.Equal(t, []string{"orders-eu"}, looked)
	})

	t.Run("the API's own definition wins, with no lookup", func(t *testing.T) {
		looked = nil
		assert.Empty(t, validator.validateUpstreamRef("main", api.Ptr("catalog"), definitions, false))
		assert.Empty(t, looked)
	})

	t.Run("a missing Backend", func(t *testing.T) {
		errors := validator.validateUpstreamRef("sandbox", api.Ptr("orders-us"), definitions, false)
		require.Len(t, errors, 1)
		assert.Equal(t, "spec.upstream.sandbox.ref", errors[0].Field)
		assert.Equal(t, "Referenced upstream definition 'orders-us' not found in upstreamDefinitions, "+
			"and no Backend named 'orders-us' exists", errors[0].Message)

		errors = validator.validateUpstreamRef("main", api.Ptr("orders-us"), nil, false)
		require.Len(t, errors, 1)
		assert.Equal(t, "Referenced upstream definition 'orders-us' not found: no upstreamDefinitions provided, "+
			"and no Backend named 'orders-us' exists", errors[0].Message)
	})

	t.Run("a name no Backend can have is refused without a lookup", func(t *testing.T) {
		for _, invalid := range []string{"ab", "My-Upstream", "my--upstream", "my_upstream", strings.Repeat("a", 41)} {
			looked = nil
			errors := validator.validateUpstreamRef("main", &invalid, nil, false)
			require.Len(t, errors, 1, invalid)
			assert.Equal(t, "Referenced upstream definition '"+invalid+"' not found: no upstreamDefinitions provided",
				errors[0].Message, invalid)
			assert.Empty(t, looked, invalid)
		}
	})

	t.Run("a failed lookup refuses", func(t *testing.T) {
		errors := validator.validateUpstreamRef("main", api.Ptr("broken-db"), nil, false)
		require.Len(t, errors, 1)
		assert.Contains(t, errors[0].Message, "could not check for a Backend named 'broken-db'; try again")
		assert.NotContains(t, errors[0].Message, "database is down", "the store's error is not returned to the caller")
	})

	t.Run("an undeploy is not refused for a missing Backend", func(t *testing.T) {
		looked = nil
		assert.Empty(t, validator.validateUpstreamRef("main", api.Ptr("orders-us"), nil, true))
		assert.Empty(t, looked)
		errors := validator.validateUpstreamRef("main", api.Ptr("Orders_US"), nil, true)
		require.Len(t, errors, 1, "a name no Backend can have is still refused")
	})
}

// The deployment state reaches the ref check: a RestApi deployed to a missing Backend is refused,
// the same RestApi undeployed is not.
func TestValidateRestAPI_UpstreamRefToMissingBackend(t *testing.T) {
	validator := NewAPIValidator()
	validator.SetBackendLookup(func(string) (bool, error) { return false, nil })

	cfg := api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: "orders-v1"},
		Spec: api.APIConfigData{
			DisplayName: "Orders",
			Version:     "v1.0",
			Context:     "/orders",
			Operations:  []api.Operation{{Method: api.Ptr(api.OperationMethodGET), Path: api.Ptr("/items")}},
		},
	}
	cfg.Spec.Upstream.Main = api.Upstream{Ref: api.Ptr("orders-eu")}

	errors := validator.Validate(&cfg)
	require.NotEmpty(t, errors)
	found := false
	for _, e := range errors {
		if e.Field == "spec.upstream.main.ref" {
			found = true
			assert.Contains(t, e.Message, "no Backend named 'orders-eu' exists")
		}
	}
	assert.True(t, found, errors)

	undeployed := api.APIConfigDataDeploymentStateUndeployed
	cfg.Spec.DeploymentState = &undeployed
	for _, e := range validator.Validate(&cfg) {
		assert.NotEqual(t, "spec.upstream.main.ref", e.Field, e.Message)
	}
}

func TestValidateUpstream_WithRefAndDefinitions(t *testing.T) {
	validator := NewAPIValidator()

	ref := "my-upstream"
	upstream := &api.Upstream{
		Ref: &ref,
	}
	definitions := &[]api.UpstreamDefinition{
		{
			Name: "my-upstream",
			Upstreams: []struct {
				Url    string `json:"url" yaml:"url"`
				Weight *int   `json:"weight,omitempty" yaml:"weight,omitempty"`
			}{
				{
					Url: "http://backend:8080",
				},
			},
		},
	}

	errors := validator.validateUpstream("main", upstream, definitions, false)
	assert.Empty(t, errors)
}
