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

package handlers

import (
	"fmt"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/upstreamguard"
)

func TestUuidToOpenAPIUUID(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
	}{
		{
			name:    "valid UUID",
			input:   "550e8400-e29b-41d4-a716-446655440000",
			wantErr: false,
		},
		{
			name:    "invalid UUID format",
			input:   "not-a-valid-uuid",
			wantErr: true,
		},
		{
			name:    "empty string",
			input:   "",
			wantErr: true,
		},
		{
			name:    "UUID without hyphens",
			input:   "550e8400e29b41d4a716446655440000",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := uuidToOpenAPIUUID(tt.input)

			if tt.wantErr {
				if err == nil {
					t.Errorf("uuidToOpenAPIUUID() expected error but got none")
				}
				if result != nil {
					t.Errorf("uuidToOpenAPIUUID() expected nil result on error, got %v", result)
				}
			} else {
				if err != nil {
					t.Errorf("uuidToOpenAPIUUID() unexpected error: %v", err)
				}
				if result == nil {
					t.Errorf("uuidToOpenAPIUUID() expected non-nil result")
				}
			}
		})
	}
}

func TestConvertHandleToUUID(t *testing.T) {
	tests := []struct {
		name    string
		handle  string
		wantNil bool
	}{
		{
			name:    "valid handle UUID",
			handle:  "550e8400-e29b-41d4-a716-446655440000",
			wantNil: false,
		},
		{
			name:    "invalid handle",
			handle:  "invalid-handle",
			wantNil: true,
		},
		{
			name:    "empty handle",
			handle:  "",
			wantNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := convertHandleToUUID(tt.handle)

			if tt.wantNil {
				if result != nil {
					t.Errorf("convertHandleToUUID() expected nil, got %v", result)
				}
			} else {
				if result == nil {
					t.Errorf("convertHandleToUUID() expected non-nil result")
				}
			}
		})
	}
}

func TestStatusPtr(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "empty string",
			input: "",
		},
		{
			name:  "status string",
			input: "active",
		},
		{
			name:  "long string",
			input: "this is a longer status string",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := statusPtr(tt.input)

			if result == nil {
				t.Errorf("statusPtr() returned nil")
			}
			if *result != tt.input {
				t.Errorf("statusPtr() = %v, want %v", *result, tt.input)
			}
		})
	}
}

func TestIntPtr(t *testing.T) {
	tests := []struct {
		name  string
		input int
	}{
		{
			name:  "zero",
			input: 0,
		},
		{
			name:  "positive number",
			input: 42,
		},
		{
			name:  "negative number",
			input: -10,
		},
		{
			name:  "large number",
			input: 9999999,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := intPtr(tt.input)

			if result == nil {
				t.Errorf("intPtr() returned nil")
			}
			if *result != tt.input {
				t.Errorf("intPtr() = %v, want %v", *result, tt.input)
			}
		})
	}
}

func TestMapRenderError_EnvAccessIsGeneric400(t *testing.T) {
	cause := fmt.Errorf("failed to render config %q (kind=RestApi): %w", "exfil-api",
		fmt.Errorf(`executing <env "APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN">: %w`, &funcs.EnvAccessError{}))
	w := httptest.NewRecorder()

	handled := mapRenderError(w, "create", &templateengine.RenderError{Cause: cause})

	require.True(t, handled)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, (&funcs.EnvAccessError{}).Error())
	assert.NotContains(t, body, "APIP_GW_CONTROLLER_CONTROLPLANE_TOKEN")
	assert.NotContains(t, body, "exfil-api")
}

func TestMapRenderError_AccessControlRefusalIs400WithFieldOnly(t *testing.T) {
	refused := &upstreamguard.RefusedError{FieldPath: "spec.upstream.main.url"}
	cause := fmt.Errorf("config %q (kind=RestApi) was refused: %w", "metadata-api", refused)
	w := httptest.NewRecorder()

	handled := mapRenderError(w, "create", &templateengine.RenderError{Cause: cause})

	require.True(t, handled)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "network access control")
	assert.Contains(t, body, "spec.upstream.main.url")
	assert.NotContains(t, body, "metadata-api")
	assert.NotContains(t, body, "169.254")
}

type unavailableResolver struct{}

func (unavailableResolver) Resolve(string) (string, error) {
	return "", fmt.Errorf("%w: openbao returned HTTP 503", vault.ErrUnavailable)
}

func TestMapRenderError_SecretStoreOutageIs503(t *testing.T) {
	type spec struct {
		APIKey string `json:"apiKey"`
	}
	type cfg struct {
		Spec spec `json:"spec"`
	}
	stored := &models.StoredConfig{Handle: "outage-api", Kind: "RestApi", DesiredState: models.StateDeployed,
		Configuration: cfg{Spec: spec{APIKey: `{{ secret "vault://bao/apps/llm" }}`}}}
	err := templateengine.RenderSpec(stored, unavailableResolver{}, nil)
	require.Error(t, err)

	w := httptest.NewRecorder()
	require.True(t, mapRenderError(w, "create", err))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.NotEmpty(t, w.Header().Get("Retry-After"))
	assert.NotContains(t, w.Body.String(), "vault://bao")
}

type deniedResolver struct{}

func (deniedResolver) Resolve(string) (string, error) {
	return "", fmt.Errorf("%w: vault://bao/apps/llm?field=value", vault.ErrAccessDenied)
}

func TestMapRenderError_DeniedSecretReadIs400(t *testing.T) {
	type spec struct {
		APIKey string `json:"apiKey"`
	}
	type cfg struct {
		Spec spec `json:"spec"`
	}
	stored := &models.StoredConfig{Handle: "rejected-api", Kind: "RestApi", DesiredState: models.StateDeployed,
		Configuration: cfg{Spec: spec{APIKey: `{{ secret "vault://bao/apps/llm" }}`}}}
	err := templateengine.RenderSpec(stored, deniedResolver{}, nil)
	require.Error(t, err)

	w := httptest.NewRecorder()
	require.True(t, mapRenderError(w, "create", err))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, w.Header().Get("Retry-After"))
	assert.Contains(t, w.Body.String(), "access to secret denied")
	assert.NotContains(t, w.Body.String(), "vault://")
	assert.NotContains(t, w.Body.String(), "apps/llm")
}

func TestMapRenderError_RejectedVaultLoginIs400(t *testing.T) {
	err := &templateengine.RenderError{Cause: fmt.Errorf("openbao login: %w", vault.ErrAuthRejected)}
	w := httptest.NewRecorder()
	require.True(t, mapRenderError(w, "create", err))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Empty(t, w.Header().Get("Retry-After"))
}
