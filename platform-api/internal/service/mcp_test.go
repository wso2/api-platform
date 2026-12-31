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

package service

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/platform-api/api"
	"github.com/wso2/api-platform/platform-api/config"
	"github.com/wso2/api-platform/platform-api/internal/apperror"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/model"
	"github.com/wso2/api-platform/platform-api/internal/repository"
)

// mockMCPProxyRepository is a minimal mock of repository.MCPProxyRepository.
type mockMCPProxyRepository struct {
	repository.MCPProxyRepository
	getByHandleResult *model.MCPProxy
}

func (m *mockMCPProxyRepository) GetByHandle(handle, orgUUID string) (*model.MCPProxy, error) {
	return m.getByHandleResult, nil
}

func validMCPProxyRequest() *api.MCPProxy {
	url := "https://example.com/mcp"
	return &api.MCPProxy{
		Id:          strPointer("mcp-proxy-1"),
		DisplayName: "Test MCP Proxy",
		Version:     "v1.0",
		Upstream: api.Upstream{
			Main: api.UpstreamDefinition{Url: &url},
		},
	}
}

func TestMCPProxyServiceCreateRejectsInvalidPolicyVersion(t *testing.T) {
	service := NewMCPProxyService(&mockMCPProxyRepository{}, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())

	request := validMCPProxyRequest()
	request.Policies = &[]api.Policy{{Name: "api-key-auth", Version: "v1.0.0"}}

	_, err := service.Create("org-1", "alice", request)
	if !apperror.ValidationFailed.Is(err) {
		t.Fatalf("expected ErrInvalidPolicyVersion, got: %v", err)
	}
}

// TestMCPProxyServiceGetReturnsProjectHandle guards the response contract:
// projectId must be the project handle, never the internal project UUID.
// Clients route on handles and have no way to resolve a UUID back to one.
func TestMCPProxyServiceGetReturnsProjectHandle(t *testing.T) {
	projectUUID := "550e8400-e29b-41d4-a716-446655440000"
	repo := &mockMCPProxyRepository{getByHandleResult: &model.MCPProxy{
		Handle:      "mcp-proxy-1",
		Name:        "Test MCP Proxy",
		Version:     "v1.0",
		ProjectUUID: &projectUUID,
	}}
	projectRepo := &mockProjectRepo{project: &model.Project{ID: projectUUID, Handle: "test-project", OrganizationID: "org-1"}}
	service := NewMCPProxyService(repo, projectRepo, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())

	resp, err := service.Get("org-1", "mcp-proxy-1")
	require.NoError(t, err)
	require.NotNil(t, resp.ProjectId)
	assert.Equal(t, "test-project", *resp.ProjectId)
}

func TestMCPProxyServiceUpdateRejectsInvalidPolicyVersion(t *testing.T) {
	repo := &mockMCPProxyRepository{getByHandleResult: &model.MCPProxy{Handle: "mcp-proxy-1"}}
	service := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())

	request := validMCPProxyRequest()
	request.Policies = &[]api.Policy{{Name: "api-key-auth", Version: "1"}}

	_, err := service.Update("org-1", "mcp-proxy-1", "alice", request)
	if !apperror.ValidationFailed.Is(err) {
		t.Fatalf("expected ErrInvalidPolicyVersion, got: %v", err)
	}
}

// TestFetchServerInfoRefetchUsesStoredURLVerbatim verifies that the refetch flow (proxyId
// provided) contacts the MCP backend at EXACTLY the stored upstream URL path — it must not
// append "/mcp" (or otherwise manipulate the path). This is the regression guard for the
// removed ensureMCPEndpointURL normalization: the stored URL is the full MCP endpoint that
// was validated at creation time, and the gateway forwards to exactly this path.
func TestFetchServerInfoRefetchUsesStoredURLVerbatim(t *testing.T) {
	tests := []struct {
		name       string
		storedPath string // path suffix appended to the test server base URL and stored on the proxy
		wantPath   string // path the backend must actually receive
	}{
		// Upstream already points at the backend's "/mcp" endpoint: contact it as-is, no "/mcp/mcp".
		{"mcp endpoint stored verbatim", "/mcp", "/mcp"},
		// Upstream has no path: contact the root, never rewritten to "/mcp".
		{"root upstream not rewritten to /mcp", "", "/"},
		// Custom-path upstream: contact exactly that path.
		{"custom path stored verbatim", "/api/v1/mcp-server", "/api/v1/mcp-server"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			var paths []string

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("mcp-session-id", "test-session")
				// Minimal valid MCP initialize/JSON-RPC result so the handshake proceeds.
				_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"test","version":"1.0"}}}`))
			}))
			defer srv.Close()

			proxy := &model.MCPProxy{
				Handle: "mcp-proxy-1",
				Configuration: model.MCPProxyConfiguration{
					Upstream: model.UpstreamConfig{
						Main: &model.UpstreamEndpoint{URL: srv.URL + tt.storedPath},
					},
				},
			}
			repo := &mockMCPProxyRepository{getByHandleResult: proxy}
			service := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())

			proxyID := "mcp-proxy-1"
			_, err := service.FetchServerInfo("org-1", &api.MCPServerInfoFetchRequest{ProxyId: &proxyID})
			require.NoError(t, err)

			mu.Lock()
			defer mu.Unlock()
			require.NotEmpty(t, paths, "backend should have received at least one request")
			for _, p := range paths {
				assert.Equal(t, tt.wantPath, p, "backend received an unexpected path")
				assert.NotContains(t, p, "/mcp/mcp", "the /mcp resource path must not be doubled on the backend")
			}
		})
	}
}

// TestFetchServerInfoRejectsAmbiguousTargets asserts the request-shape rules enforced by
// FetchServerInfo: at least one of url/proxyId must select the target, and auth may not
// accompany proxyId (where the stored auth is authoritative) — no branch may silently
// ignore a supplied field.
func TestFetchServerInfoRejectsAmbiguousTargets(t *testing.T) {
	proxyID := "mcp-proxy-1"
	header, value := "X-API-Key", "secret"

	tests := []struct {
		name string
		req  *api.MCPServerInfoFetchRequest
	}{
		{"neither url nor proxyId", &api.MCPServerInfoFetchRequest{}},
		{"auth supplied with proxyId", &api.MCPServerInfoFetchRequest{
			ProxyId: &proxyID,
			Auth:    &api.UpstreamAuth{Header: &header, Value: &value},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &mockMCPProxyRepository{getByHandleResult: &model.MCPProxy{Handle: proxyID}}
			service := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())

			_, err := service.FetchServerInfo("org-1", tt.req)
			assert.True(t, apperror.ValidationFailed.Is(err), "expected a validation failure, got: %v", err)
		})
	}
}

// TestFetchServerInfoSuppliedURLWithStoredCredential covers the url+proxyId shape, which
// lets the UI validate an unsaved endpoint edit using the proxy's stored (write-only)
// credential. The supplied URL must override the stored one verbatim — no path
// manipulation, same as the proxyId-only flow — while the stored auth header still rides
// along, since that is the whole point of referencing the proxy.
func TestFetchServerInfoSuppliedURLWithStoredCredential(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var authHeaders []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		// Only the MCP calls themselves carry credentials; CheckURLReachability's
		// preceding HEAD probe is a deliberately unauthenticated diagnostic.
		if r.Method != http.MethodHead {
			authHeaders = append(authHeaders, r.Header.Get("X-API-Key"))
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("mcp-session-id", "test-session")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","serverInfo":{"name":"test","version":"1.0"}}}`))
	}))
	defer srv.Close()

	proxy := &model.MCPProxy{
		Handle: "mcp-proxy-1",
		Configuration: model.MCPProxyConfiguration{
			Upstream: model.UpstreamConfig{
				Main: &model.UpstreamEndpoint{
					URL: srv.URL + "/mcp",
					// A literal (non-placeholder) stored value, so this exercises the
					// request shape without needing the secret store.
					Auth: &model.UpstreamAuth{Header: "X-API-Key", Value: "stored-secret"},
				},
			},
		},
	}
	repo := &mockMCPProxyRepository{getByHandleResult: proxy}
	service := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())

	proxyID := "mcp-proxy-1"
	editedURL := srv.URL + "/api/v2/mcp" // an unsaved endpoint edit
	_, err := service.FetchServerInfo("org-1", &api.MCPServerInfoFetchRequest{
		ProxyId: &proxyID,
		Url:     &editedURL,
	})
	require.NoError(t, err)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, paths, "backend should have received at least one request")
	for _, p := range paths {
		assert.Equal(t, "/api/v2/mcp", p, "the supplied URL must override the stored one, verbatim")
	}
	require.NotEmpty(t, authHeaders, "backend should have received at least one MCP call")
	for _, h := range authHeaders {
		assert.Equal(t, "stored-secret", h, "the proxy's stored credential must still be sent")
	}
}

// An MCP proxy can offer only plans that exist in the organization and are active.
func TestMCPProxyServiceRejectsUnknownOrInactivePlans(t *testing.T) {
	plans := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{
		"gold":    {Handle: "gold", Status: model.SubscriptionPlanStatusActive},
		"retired": {Handle: "retired", Status: model.SubscriptionPlanStatusInactive},
	}}
	for _, handles := range [][]string{{"gold", "missing"}, {"retired"}} {
		create := NewMCPProxyService(&mockMCPProxyRepository{}, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())
		create.WithSubscriptionPlanRepository(plans)
		request := validMCPProxyRequest()
		request.SubscriptionPlans = &handles
		if _, err := create.Create("org-1", "alice", request); !apperror.ValidationFailed.Is(err) {
			t.Errorf("create with %v: err = %v, want a validation error", handles, err)
		}

		repo := &mockMCPProxyRepository{getByHandleResult: &model.MCPProxy{Handle: "mcp-proxy-1"}}
		update := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())
		update.WithSubscriptionPlanRepository(plans)
		if _, err := update.Update("org-1", "mcp-proxy-1", "alice", request); !apperror.ValidationFailed.Is(err) {
			t.Errorf("update with %v: err = %v, want a validation error", handles, err)
		}
	}
}

// Plan handles are checked only when some are sent, so a service without a plan repository still
// saves proxies that offer no plans.
func TestValidateSubscriptionPlanHandles(t *testing.T) {
	if err := validateSubscriptionPlanHandles(nil, nil, "org-1", nil); err != nil {
		t.Fatalf("no plans: %v", err)
	}
	if err := validateSubscriptionPlanHandles(nil, &[]string{}, "org-1", nil); err != nil {
		t.Fatalf("empty plans: %v", err)
	}
	if err := validateSubscriptionPlanHandles(nil, &[]string{"gold"}, "org-1", nil); err == nil {
		t.Fatal("plans without a plan repository: want an error")
	}
	plans := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{"gold": {Handle: "gold", Status: model.SubscriptionPlanStatusActive}}}
	handles := []string{" gold ", "", "  "}
	if err := validateSubscriptionPlanHandles(plans, &handles, "org-1", nil); err != nil || len(handles) != 1 || handles[0] != "gold" {
		t.Fatalf("err = %v, handles = %q; want the handle trimmed and the blank ones left out", err, handles)
	}
	// Only blanks would be stored as an empty list, which offers every plan.
	blanks := []string{" ", ""}
	if err := validateSubscriptionPlanHandles(plans, &blanks, "org-1", nil); err == nil || !strings.Contains(err.Error(), "at least one plan") {
		t.Fatalf("only blank handles: err = %v, want a validation error", err)
	}
}

// A gateway-originated proxy keeps its stored plans, so plans sent in an update aren't checked: an
// update of its description isn't refused for a plan it can't change.
func TestMCPProxyServiceUpdate_GatewayProxySkipsPlanCheck(t *testing.T) {
	plans := &webhookPlanRepo{plans: map[string]*model.SubscriptionPlan{"retired": {Handle: "retired", Status: model.SubscriptionPlanStatusInactive}}}
	repo := &savingMCPProxyRepository{mockMCPProxyRepository: mockMCPProxyRepository{
		getByHandleResult: &model.MCPProxy{Handle: "mcp-proxy-1", Origin: constants.OriginDP}}}
	svc := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())
	svc.WithSubscriptionPlanRepository(plans)
	request := validMCPProxyRequest()
	request.SubscriptionPlans = &[]string{"retired"}
	if _, err := svc.Update("org-1", "mcp-proxy-1", "alice", request); !errors.Is(err, errUpdateReached) {
		t.Fatalf("err = %v, want the update to reach the repository", err)
	}
}

var errUpdateReached = errors.New("update reached the repository")

// savingMCPProxyRepository stops an update at the repository, so a test can tell it passed validation.
type savingMCPProxyRepository struct{ mockMCPProxyRepository }

func (m *savingMCPProxyRepository) Update(*model.MCPProxy) error { return errUpdateReached }

// A stored credential that names a secret held only on the gateway cannot be
// read by the control plane, so a refetch says so with a dedicated 422 instead
// of a generic 500. The handle is not echoed back.
func TestFetchServerInfoGatewayOnlyStoredCredential(t *testing.T) {
	proxy := &model.MCPProxy{
		Handle: "mcp-proxy-1",
		Configuration: model.MCPProxyConfiguration{
			Upstream: model.UpstreamConfig{
				Main: &model.UpstreamEndpoint{
					URL:  "https://mcp.example.com/mcp",
					Auth: &model.UpstreamAuth{Header: "X-API-Key", Value: `{{ secret "gateway-only-key" }}`},
				},
			},
		},
	}
	repo := &mockMCPProxyRepository{getByHandleResult: proxy}
	service := NewMCPProxyService(repo, nil, nil, nil, nil, slog.Default(), &noopAuditRepo{}, &config.Server{}, newTestIdentityService())
	service.WithSecretService(NewSecretService(newMockRepo(), &mockVault{}, newTestIdentityService(), nil))

	proxyID := "mcp-proxy-1"
	_, err := service.FetchServerInfo("org-1", &api.MCPServerInfoFetchRequest{ProxyId: &proxyID})
	require.Error(t, err)
	assert.True(t, apperror.SecretNotInControlPlane.Is(err), "got %v", err)
	assert.NotContains(t, err.Error(), "gateway-only-key")
}
