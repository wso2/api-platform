/*
 * Copyright (c) 2026-2027, Choreo Labs LLC. (https://choreolabs.com).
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

package utils

import (
	"archive/zip"
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	management "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func ptrStr(s string) *string { return &s }

func buildStoredConfig(name, version, context, upstreamURL string, ops []management.Operation) *models.StoredConfig {
	return &models.StoredConfig{
		UUID:   name + "-uuid",
		Handle: name,
		Kind:   "RestApi",
		Origin: models.OriginGatewayAPI,
		Configuration: management.RestAPI{
			ApiVersion: management.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
			Kind:       management.RestAPIKindRestApi,
			Metadata: management.Metadata{
				Name: name,
			},
			Spec: management.APIConfigData{
				DisplayName: name,
				Version:     version,
				Context:     context,
				Upstream: struct {
					Main    management.Upstream  `json:"main" yaml:"main"`
					Sandbox *management.Upstream `json:"sandbox,omitempty" yaml:"sandbox,omitempty"`
				}{
					Main: management.Upstream{Url: ptrStr(upstreamURL)},
				},
				Operations: ops,
			},
		},
	}
}

// readZipEntries returns the paths and contents of all entries in a zip buffer.
func readZipEntries(t *testing.T, buf *bytes.Buffer) map[string]string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	require.NoError(t, err, "zip buffer must be readable")

	entries := make(map[string]string, len(r.File))
	for _, f := range r.File {
		rc, err := f.Open()
		require.NoError(t, err)
		var content bytes.Buffer
		_, err = content.ReadFrom(rc)
		require.NoError(t, err)
		_ = rc.Close()
		entries[f.Name] = content.String()
	}
	return entries
}

// --- Tests ---

// TestExportAPIAsZip_ZipContainsThreeFiles verifies the produced zip has exactly the
// three required APIM entries (api.yaml, deployment_environments.yaml, Definitions/swagger.yaml).
func TestExportAPIAsZip_ZipContainsThreeFiles(t *testing.T) {
	api := buildStoredConfig("PetStore", "v1", "/petstore", "https://petstore.example.com",
		[]management.Operation{
			{Method: management.Ptr(management.OperationMethod("GET")), Path: management.Ptr("/pet/{petId}")},
		})

	buf, err := ExportAPIAsZip(api, "onprem-gw", "")
	require.NoError(t, err)
	require.NotNil(t, buf)

	entries := readZipEntries(t, buf)
	assert.Len(t, entries, 3, "zip should contain exactly 3 files")

	assert.Contains(t, entries, "PetStore-v1/api.yaml", "zip should contain api.yaml")
	assert.Contains(t, entries, "PetStore-v1/deployment_environments.yaml", "zip should contain deployment_environments.yaml")
	assert.Contains(t, entries, "PetStore-v1/Definitions/swagger.yaml", "zip should contain Definitions/swagger.yaml")
}

// TestExportAPIAsZip_APIYamlContent verifies that api.yaml carries the API name,
// version and the upstream URL in the endpoint configuration.
func TestExportAPIAsZip_APIYamlContent(t *testing.T) {
	api := buildStoredConfig("PetStore", "v1", "/petstore", "https://petstore.example.com",
		[]management.Operation{
			{Method: management.Ptr(management.OperationMethod("GET")), Path: management.Ptr("/pet/{petId}")},
		})

	buf, err := ExportAPIAsZip(api, "onprem-gw", "")
	require.NoError(t, err)

	entries := readZipEntries(t, buf)
	apiYaml := entries["PetStore-v1/api.yaml"]

	assert.Contains(t, apiYaml, "PetStore", "api.yaml should contain the API name")
	assert.Contains(t, apiYaml, "v1", "api.yaml should contain the API version")
	assert.Contains(t, apiYaml, "https://petstore.example.com", "api.yaml should contain the upstream URL")
}

// TestExportAPIAsZip_DeploymentEnvsYamlContent verifies that deployment_environments.yaml
// carries the gateway name supplied to ExportAPIAsZip.
func TestExportAPIAsZip_DeploymentEnvsYamlContent(t *testing.T) {
	api := buildStoredConfig("PetStore", "v1", "/petstore", "https://petstore.example.com", nil)

	buf, err := ExportAPIAsZip(api, "onprem-gw", "")
	require.NoError(t, err)

	entries := readZipEntries(t, buf)
	deployYaml := entries["PetStore-v1/deployment_environments.yaml"]

	assert.Contains(t, deployYaml, "onprem-gw", "deployment_environments.yaml should contain the gateway name")
	assert.Contains(t, deployYaml, "deploymentEnvironment", "deployment_environments.yaml should have required field")
}

// TestExportAPIAsZip_SwaggerYamlContent verifies that Definitions/swagger.yaml carries the
// API operations derived from the stored configuration.
func TestExportAPIAsZip_SwaggerYamlContent(t *testing.T) {
	api := buildStoredConfig("PetStore", "v1", "/petstore", "https://petstore.example.com",
		[]management.Operation{
			{Method: management.Ptr(management.OperationMethod("GET")), Path: management.Ptr("/pet/{petId}")},
			{Method: management.Ptr(management.OperationMethod("POST")), Path: management.Ptr("/pet")},
		})

	buf, err := ExportAPIAsZip(api, "onprem-gw", "")
	require.NoError(t, err)

	entries := readZipEntries(t, buf)
	swagger := entries["PetStore-v1/Definitions/swagger.yaml"]

	assert.Contains(t, swagger, "/pet", "swagger should contain the operation path")
	assert.Contains(t, swagger, "get", "swagger should contain GET operation")
	assert.Contains(t, swagger, "post", "swagger should contain POST operation")
}

// TestExportAPIAsZip_SwaggerOverrideUsed verifies that when swaggerOverride is provided
// it replaces the locally generated swagger in the zip.
func TestExportAPIAsZip_SwaggerOverrideUsed(t *testing.T) {
	api := buildStoredConfig("PetStore", "v1", "/petstore", "https://petstore.example.com", nil)
	override := "openapi: \"3.0.0\"\ninfo:\n  title: override\n  version: v9\n"

	buf, err := ExportAPIAsZip(api, "onprem-gw", override)
	require.NoError(t, err)

	entries := readZipEntries(t, buf)
	swagger := entries["PetStore-v1/Definitions/swagger.yaml"]

	assert.Equal(t, override, swagger, "swagger should be exactly the override content")
	assert.NotContains(t, swagger, "PetStore", "locally generated content should NOT appear when override is set")
}

// TestExportAPIAsZip_ZipPathUsesNameAndVersion verifies that the zip directory prefix
// is <apiName>-<apiVersion> for every entry.
func TestExportAPIAsZip_ZipPathUsesNameAndVersion(t *testing.T) {
	api := buildStoredConfig("MyAPI", "v2", "/myapi", "https://backend.example.com", nil)

	buf, err := ExportAPIAsZip(api, "gw", "")
	require.NoError(t, err)

	entries := readZipEntries(t, buf)
	for path := range entries {
		assert.True(t, strings.HasPrefix(path, "MyAPI-v2/"),
			"every entry must be under MyAPI-v2/, got: %s", path)
	}
}

// TestExportAPIAsZip_MissingUpstreamURL verifies that ExportAPIAsZip returns an error
// when no upstream URL is configured.
func TestExportAPIAsZip_MissingUpstreamURL(t *testing.T) {
	api := &models.StoredConfig{
		UUID:   "no-upstream-uuid",
		Handle: "NoUpstreamAPI",
		Kind:   "RestApi",
		Configuration: management.RestAPI{
			ApiVersion: management.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
			Kind:       management.RestAPIKindRestApi,
			Metadata:   management.Metadata{Name: "NoUpstreamAPI"},
			Spec: management.APIConfigData{
				DisplayName: "NoUpstreamAPI",
				Version:     "v1",
				Context:     "/no-upstream",
				// Upstream intentionally omitted
			},
		},
	}

	buf, err := ExportAPIAsZip(api, "gw", "")

	assert.Nil(t, buf, "result should be nil on error")
	assert.Error(t, err, "should return error when upstream URL is missing")
}

// TestImportAPIToAPIM_ZeroTimeoutFallsBackToDefault regression-tests a bug where the
// import request's context was built from the raw s.config.Timeout instead of
// effectiveAPIMTimeout(s.config.Timeout): a zero Timeout (e.g. an APIUtilsService
// constructed without going through NewAPIUtilsService's defaulting, as
// controlplane/sync_secrets_test.go does) produced an already-expired context, failing
// the request before it ever reached the network.
func TestImportAPIToAPIM_ZeroTimeoutFallsBackToDefault(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"api-1","revision":"rev-1"}`))
	}))
	defer server.Close()

	svc := &APIUtilsService{
		config: PlatformAPIConfig{
			BaseURL: server.URL,
			Timeout: 0, // regression condition: must fall back to defaultAPIMTimeout
		},
		logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		client:      server.Client(),
		cachedToken: "test-token",
		tokenExpiry: time.Now().Add(time.Hour), // skip the OAuth2 token flow
	}

	resp, err := svc.ImportAPIToAPIM("api.zip", bytes.NewBufferString("fake-zip-content"), "")
	require.NoError(t, err)
	assert.Equal(t, "api-1", resp.ID)
	assert.Equal(t, "rev-1", resp.Revision)
}

// TestExportAPIAsZip_InvalidConfiguration verifies that ExportAPIAsZip returns an error
func TestExportAPIAsZip_InvalidConfiguration(t *testing.T) {
	api := &models.StoredConfig{
		UUID:          "bad-config-uuid",
		Handle:        "BadAPI",
		Kind:          "RestApi",
		Configuration: "this is not a valid config type",
	}

	buf, err := ExportAPIAsZip(api, "gw", "")

	assert.Nil(t, buf)
	assert.Error(t, err, "should return error for unsupported configuration type")
}

// The debug level can be switched on in a running controller, and a token endpoint's answer holds
// credentials even when it cannot be used.
func TestGetAccessToken_LogsNoResponseBody(t *testing.T) {
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	for name, answer := range map[string]struct {
		status int
		body   string
	}{
		"refused":         {http.StatusUnauthorized, `{"error_description":"s3cret"}`},
		"does not decode": {http.StatusOK, `{"access_token":"s3cret","expires_in":"s3cret"}`},
		"no access token": {http.StatusOK, `{"refresh_token":"s3cret"}`},
	} {
		t.Run(name, func(t *testing.T) {
			log.Reset()
			endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.body))
			}))
			defer endpoint.Close()

			service := NewAPIMTokenService(APIMConfig{TokenURL: endpoint.URL, ClientID: "id", ClientSecret: "client"}, endpoint.Client())
			_, err := service.getAccessToken()
			require.Error(t, err)
			assert.Contains(t, log.String(), "body_bytes")
			assert.NotContains(t, log.String(), "s3cret")
		})
	}
}
