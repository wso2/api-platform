package adminserver

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/common/authenticators"
	commonmodels "github.com/wso2/api-platform/common/models"
	adminapi "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/admin"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/handlers"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

const (
	testAdminUser = "admin"
	testAdminPass = "s3cret"
)

// newBasicAuthMiddleware builds a real basic-auth middleware (single admin user)
// mirroring how the management API wires authenticators.AuthMiddleware, so the
// admin-server auth tests exercise the same code path production uses.
func newBasicAuthMiddleware(t *testing.T) func(http.Handler) http.Handler {
	t.Helper()
	return newBasicAuthMiddlewareWithRoles(t, []string{"admin"})
}

// newBasicAuthMiddlewareWithRoles builds an authentication-only middleware for a
// single user (testAdminUser/testAdminPass) carrying the given roles.
func newBasicAuthMiddlewareWithRoles(t *testing.T, roles []string) func(http.Handler) http.Handler {
	t.Helper()
	mw, err := authenticators.AuthMiddleware(commonmodels.AuthConfig{
		BasicAuth: &commonmodels.BasicAuth{
			Enabled: true,
			Users: []commonmodels.User{
				{Username: testAdminUser, Password: testAdminPass, Roles: roles},
			},
		},
	}, slog.Default())
	require.NoError(t, err)
	return mw
}

// newAdminProtectMiddleware composes authentication with the same deny-by-default
// admin-role authorization the controller wires in production (auth outermost so it
// populates the context that authz consumes), for a single user carrying the given
// roles. It mirrors cmd/controller/main.go's adminProtect + adminResourceRoles().
func newAdminProtectMiddleware(t *testing.T, roles []string) func(http.Handler) http.Handler {
	t.Helper()
	authMW := newBasicAuthMiddlewareWithRoles(t, roles)
	authzMW := authenticators.AuthorizationMiddleware(commonmodels.AuthConfig{
		ResourceRoles: map[string][]string{
			"GET " + AdminAPIBasePath + "/config_dump":     {"admin"},
			"GET " + AdminAPIBasePath + "/xds_sync_status": {"admin"},
			"POST " + AdminAPIBasePath + "/mcp":            {"admin"},
			"POST /mcp":                                    {"admin"},
		},
	}, slog.Default())
	return func(next http.Handler) http.Handler {
		return authMW(authzMW(next))
	}
}

// newTestServer builds an admin server whose API server is already set, as it is once
// the controller has finished starting.
func newTestServer(cfg *config.AdminServerConfig, api apiServer, health http.Handler,
	authMiddleware func(http.Handler) http.Handler, logger *slog.Logger) *Server {
	s := NewServer(cfg, health, authMiddleware, logger)
	s.SetAPIServer(api)
	return s
}

// okHealth stands in for the health checker's handler: a healthy answer with the
// controller's healthy status value.
var okHealth = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"healthy","timestamp":"2026-01-01T00:00:00Z","checks":{"database":{"status":"up"}}}`))
})

// downHealth stands in for the health checker's handler while the database is down.
var downHealth = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"status":"unhealthy","timestamp":"2026-01-01T00:00:00Z","checks":{"database":{"status":"down","error":"database unreachable","since":"2026-01-01T00:00:00Z"}}}`))
})

type stubAPIServer struct {
	configDump  adminapi.ConfigDumpResponse
	configErr   error
	xdsResponse adminapi.XDSSyncStatusResponse
}

func (s *stubAPIServer) ConfigDumpJSON(_ *slog.Logger) ([]byte, error) {
	if s.configErr != nil {
		return nil, s.configErr
	}
	return json.Marshal(s.configDump)
}

func (s *stubAPIServer) GetXDSSyncStatusResponse() adminapi.XDSSyncStatusResponse {
	return s.xdsResponse
}

func TestAdminServer_ConfigDumpHandler(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{
		configDump: adminapi.ConfigDumpResponse{Status: &status},
	}
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		ConfigDump: config.ConfigDumpConfig{Enabled: true},
	}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var body adminapi.ConfigDumpResponse
	assert.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
	assert.NotNil(t, body.Status)
	assert.Equal(t, "ok", *body.Status)
}

func TestAdminServer_ConfigDumpHandler_DisabledByDefault(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{
		configDump: adminapi.ConfigDumpResponse{Status: &status},
	}
	// ConfigDump.Enabled left at its zero value (false) — matches the production default.
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusNotFound, rr.Code)
}

func TestAdminServer_XDSSyncStatusHandler(t *testing.T) {
	component := "gateway-controller"
	version := "12"
	now := time.Now()
	stub := &stubAPIServer{
		xdsResponse: adminapi.XDSSyncStatusResponse{
			Component:          &component,
			PolicyChainVersion: &version,
			Timestamp:          &now,
		},
	}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/xds_sync_status", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var body adminapi.XDSSyncStatusResponse
	assert.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
	assert.NotNil(t, body.PolicyChainVersion)
	assert.Equal(t, "12", *body.PolicyChainVersion)
}

func TestAdminServer_IPAllowlist(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"127.0.0.1"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/xds_sync_status", nil)
	req.RemoteAddr = "192.168.1.10:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code)
}

func TestAdminServer_MethodNotAllowed(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodPost, AdminAPIBasePath+"/config_dump", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
}

func TestAdminServer_HealthHandler(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var body map[string]any
	assert.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
	assert.Equal(t, "healthy", body["status"])
	assert.NotEmpty(t, body["timestamp"])
}

func TestAdminServer_HealthHandler_MethodNotAllowed(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodPost, AdminAPIBasePath+"/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusMethodNotAllowed, rr.Code)
}

func TestAdminServer_HealthHandler_NoIPWhitelist(t *testing.T) {
	stub := &stubAPIServer{}
	// Restrict IPs to only 127.0.0.1 — health should still be accessible from other IPs
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"127.0.0.1"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/health", nil)
	req.RemoteAddr = "192.168.1.10:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestIsIPAllowed(t *testing.T) {
	assert.True(t, isIPAllowed("127.0.0.1", []string{"*"}))
	assert.True(t, isIPAllowed("127.0.0.1", []string{"0.0.0.0/0"}))
	assert.True(t, isIPAllowed("127.0.0.1", []string{"127.0.0.1"}))
	assert.False(t, isIPAllowed("127.0.0.1", []string{"10.0.0.1"}))
}

// Legacy (deprecated) route tests — exercised to ensure backwards
// compatibility while the unprefixed paths remain supported.

func TestAdminServer_LegacyHealthHandler_NoIPWhitelist(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"127.0.0.1"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "192.168.1.10:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "true", rr.Header().Get("Deprecation"))
	assert.Contains(t, rr.Header().Get("Link"), AdminAPIBasePath+"/health")
}

func TestAdminServer_LegacyConfigDump(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{
		configDump: adminapi.ConfigDumpResponse{Status: &status},
	}
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		ConfigDump: config.ConfigDumpConfig{Enabled: true},
	}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, "/config_dump", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "true", rr.Header().Get("Deprecation"))
	assert.Contains(t, rr.Header().Get("Link"), AdminAPIBasePath+"/config_dump")

	var body adminapi.ConfigDumpResponse
	assert.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
	assert.NotNil(t, body.Status)
	assert.Equal(t, "ok", *body.Status)
}

func TestAdminServer_LegacyXDSSyncStatus(t *testing.T) {
	component := "gateway-controller"
	version := "12"
	now := time.Now()
	stub := &stubAPIServer{
		xdsResponse: adminapi.XDSSyncStatusResponse{
			Component:          &component,
			PolicyChainVersion: &version,
			Timestamp:          &now,
		},
	}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, "/xds_sync_status", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "true", rr.Header().Get("Deprecation"))
}

func TestAdminServer_VersionedPathsHaveNoDeprecationHeader(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Empty(t, rr.Header().Get("Deprecation"))
	assert.Empty(t, rr.Header().Get("Link"))
}

// Authentication tests — the admin server must require basic auth on every
// endpoint except the public health probe (F8 / GO-AUTH-013).

func TestAdminServer_ConfigDump_RequiresAuth(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code, "config_dump must reject unauthenticated requests")
}

func TestAdminServer_ConfigDump_WrongCredentials(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.SetBasicAuth(testAdminUser, "wrong-password")
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code, "config_dump must reject wrong credentials")
}

func TestAdminServer_ConfigDump_WithValidAuth(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		ConfigDump: config.ConfigDumpConfig{Enabled: true},
	}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.SetBasicAuth(testAdminUser, testAdminPass)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var body adminapi.ConfigDumpResponse
	assert.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
	assert.NotNil(t, body.Status)
	assert.Equal(t, "ok", *body.Status)
}

func TestAdminServer_XDSSyncStatus_RequiresAuth(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/xds_sync_status", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code, "xds_sync_status must reject unauthenticated requests")
}

func TestAdminServer_Health_PublicWithAuthEnabled(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	// No credentials supplied — the health probe must still succeed so container
	// and kubelet liveness checks keep working.
	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code)

	var body map[string]any
	assert.NoError(t, json.NewDecoder(rr.Body).Decode(&body))
	assert.Equal(t, "healthy", body["status"])
}

func TestAdminServer_LegacyHealth_PublicWithAuthEnabled(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code, "legacy health path must stay public")
}

func TestAdminServer_LegacyConfigDump_RequiresAuth(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth, newBasicAuthMiddleware(t), slog.Default())

	req := httptest.NewRequest(http.MethodGet, "/config_dump", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code, "legacy config_dump must require auth too")
}

// Authorization tests — a valid credential is not enough; the caller must also
// hold the "admin" role (deny-by-default, GO-AUTH-007).

func TestAdminServer_ConfigDump_AdminRoleAllowed(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		ConfigDump: config.ConfigDumpConfig{Enabled: true},
	}, stub, okHealth,
		newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.SetBasicAuth(testAdminUser, testAdminPass)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code, "authenticated admin must be allowed")
}

func TestAdminServer_ConfigDump_NonAdminForbidden(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth,
		newAdminProtectMiddleware(t, []string{"developer"}), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.SetBasicAuth(testAdminUser, testAdminPass) // valid credentials, wrong role
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code, "authenticated non-admin must be forbidden")
}

func TestAdminServer_Health_PublicRegardlessOfRole(t *testing.T) {
	stub := &stubAPIServer{}
	// Even a non-admin (in fact, no credentials) must reach the health probe.
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, stub, okHealth,
		newAdminProtectMiddleware(t, []string{"developer"}), slog.Default())

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code, "health must bypass both authn and authz")
}

func TestAdminServer_HealthServedByHealthHandlerOnEveryPath(t *testing.T) {
	// An allowlist that excludes the caller and an auth middleware that rejects
	// everything: the health probes must bypass both on every health path.
	rejectAll := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
	}
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"127.0.0.1"}},
		&stubAPIServer{}, downHealth, rejectAll, slog.Default())

	for _, path := range []string{AdminAPIBasePath + "/health", AdminAPIBasePath + "/ready", "/health"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "192.168.1.10:12345"
		rr := httptest.NewRecorder()

		s.httpSrv.Handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusServiceUnavailable, rr.Code, path)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"), path)
		var body struct {
			Status string `json:"status"`
			Checks map[string]struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			} `json:"checks"`
		}
		require.NoError(t, json.NewDecoder(rr.Body).Decode(&body), path)
		assert.Equal(t, "unhealthy", body.Status, path)
		assert.Equal(t, "down", body.Checks["database"].Status, path)
		assert.Equal(t, "database unreachable", body.Checks["database"].Error, path)
	}
}

func TestAdminServer_LegacyHealthKeepsDeprecationHeadersWhenUnhealthy(t *testing.T) {
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}},
		&stubAPIServer{}, downHealth, nil, slog.Default())

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()

	s.httpSrv.Handler.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusServiceUnavailable, rr.Code)
	assert.Equal(t, "true", rr.Header().Get("Deprecation"))
	assert.Contains(t, rr.Header().Get("Link"), AdminAPIBasePath+"/health")
	assert.NotEmpty(t, rr.Header().Get("Warning"))
}

func TestAdminServer_ReadyServedWithoutAuthOutsideAllowedIPs(t *testing.T) {
	var calls int
	health := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		okHealth.ServeHTTP(w, r)
	})
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"127.0.0.1"}},
		&stubAPIServer{}, health, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := httptest.NewRequest(method, AdminAPIBasePath+"/ready", nil)
		req.RemoteAddr = "192.168.1.10:12345"
		rr := httptest.NewRecorder()

		s.httpSrv.Handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusOK, rr.Code, method)
		assert.Empty(t, rr.Header().Get("Deprecation"), method)
	}
	assert.Equal(t, 2, calls, "both requests must reach the health handler")
}

func TestAdminServer_LegacyReadyNotFound(t *testing.T) {
	var calls int
	health := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		okHealth.ServeHTTP(w, r)
	})
	// Auth is enabled and the caller is outside the allowlist: the legacy readiness
	// path must still answer not found rather than reveal an auth or IP decision.
	s := newTestServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"127.0.0.1"}},
		&stubAPIServer{}, health, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())

	for _, remote := range []string{"127.0.0.1:12345", "192.168.1.10:12345"} {
		req := httptest.NewRequest(http.MethodGet, "/ready", nil)
		req.SetBasicAuth(testAdminUser, testAdminPass)
		req.RemoteAddr = remote
		rr := httptest.NewRecorder()

		s.httpSrv.Handler.ServeHTTP(rr, req)

		assert.Equal(t, http.StatusNotFound, rr.Code, remote)
		assert.Empty(t, rr.Header().Get("Deprecation"), remote)
		assert.NotContains(t, rr.Body.String(), "status", remote)
	}
	assert.Zero(t, calls, "the legacy readiness path must not reach the health handler")
}

func TestAdminServer_ConfigDumpStillProtectedAlongsideReady(t *testing.T) {
	stub := &stubAPIServer{}
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"127.0.0.1"},
		ConfigDump: config.ConfigDumpConfig{Enabled: true},
	}, stub, okHealth, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())

	cases := []struct {
		name   string
		path   string
		remote string
		want   int
	}{
		{"versioned without credentials", AdminAPIBasePath + "/config_dump", "127.0.0.1:12345", http.StatusUnauthorized},
		{"legacy without credentials", "/config_dump", "127.0.0.1:12345", http.StatusUnauthorized},
		{"versioned outside allowed ips", AdminAPIBasePath + "/config_dump", "192.168.1.10:12345", http.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = tc.remote
			rr := httptest.NewRecorder()

			s.httpSrv.Handler.ServeHTTP(rr, req)
			assert.Equal(t, tc.want, rr.Code)
		})
	}

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/config_dump", nil)
	req.SetBasicAuth(testAdminUser, testAdminPass)
	req.RemoteAddr = "192.168.1.10:12345"
	rr := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusForbidden, rr.Code, "an authenticated caller outside allowed_ips must be refused")
}

func TestIsHealthPath(t *testing.T) {
	for _, path := range []string{AdminAPIBasePath + "/health", AdminAPIBasePath + "/ready", "/health"} {
		assert.True(t, isHealthPath(path), path)
	}
	for _, path := range []string{"/ready", AdminAPIBasePath + "/health/", AdminAPIBasePath + "/readyz",
		AdminAPIBasePath + "/config_dump", "/healthz"} {
		assert.False(t, isHealthPath(path), path)
	}
}

func TestAdminServer_DebugEndpointsUnavailableUntilAPIServerSet(t *testing.T) {
	status := "ok"
	stub := &stubAPIServer{configDump: adminapi.ConfigDumpResponse{Status: &status}}
	s := NewServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		ConfigDump: config.ConfigDumpConfig{Enabled: true},
	}, downHealth, newBasicAuthMiddleware(t), slog.Default())
	get := func(path string, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if authenticated {
			req.SetBasicAuth(testAdminUser, testAdminPass)
		}
		req.RemoteAddr = "127.0.0.1:12345"
		rr := httptest.NewRecorder()
		s.httpSrv.Handler.ServeHTTP(rr, req)
		return rr
	}
	paths := []string{
		AdminAPIBasePath + "/config_dump", "/config_dump",
		AdminAPIBasePath + "/xds_sync_status", "/xds_sync_status",
	}

	for _, path := range paths {
		assert.Equal(t, http.StatusUnauthorized, get(path, false).Code,
			"%s: authentication must still be checked first while starting", path)
		assert.Equal(t, http.StatusServiceUnavailable, get(path, true).Code,
			"%s: must be unavailable until the controller has started", path)
	}
	assert.Equal(t, http.StatusServiceUnavailable, get(AdminAPIBasePath+"/health", false).Code,
		"health is served while starting")

	s.SetAPIServer(stub)

	for _, path := range paths {
		assert.Equal(t, http.StatusOK, get(path, true).Code, "%s: available once started", path)
	}
}

func TestAdminServer_SetAPIServerWhileServing(t *testing.T) {
	s := NewServer(&config.AdminServerConfig{Port: 9092, AllowedIPs: []string{"*"}}, okHealth, nil, slog.Default())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/xds_sync_status", nil)
			req.RemoteAddr = "127.0.0.1:12345"
			rr := httptest.NewRecorder()
			s.httpSrv.Handler.ServeHTTP(rr, req)
			assert.Contains(t, []int{http.StatusOK, http.StatusServiceUnavailable}, rr.Code)
		}
	}()

	s.SetAPIServer(&stubAPIServer{})
	<-done
}

// Administrative MCP endpoint

// stubMCPHandler stands in for the real MCP handler: these tests exercise the
// transport chain the admin server wraps it in (IP allowlist, OAuth challenge,
// authentication, authorization), not the MCP protocol itself.
func stubMCPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	})
}

// challengeMiddleware mirrors handlers.MCPChallengeMiddleware closely enough to
// pin the ordering: it decorates any 401/403 with a Bearer challenge, and only
// when the header is not already set.
func challengeMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&challengeRecorder{ResponseWriter: w}, r)
	})
}

type challengeRecorder struct {
	http.ResponseWriter
	written bool
}

func (c *challengeRecorder) WriteHeader(status int) {
	if !c.written {
		c.written = true
		if (status == http.StatusUnauthorized || status == http.StatusForbidden) &&
			c.Header().Get("WWW-Authenticate") == "" {
			c.Header().Set("WWW-Authenticate",
				`Bearer resource_metadata="https://gw.example.com/.well-known/oauth-protected-resource`+
					AdminAPIBasePath+adminMcpRelPath+`"`)
		}
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *challengeRecorder) Write(b []byte) (int, error) {
	if !c.written {
		c.WriteHeader(http.StatusOK)
	}
	return c.ResponseWriter.Write(b)
}

func newMCPTestServer(t *testing.T, allowedIPs []string, roles []string) *Server {
	t.Helper()
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: allowedIPs,
		MCPServer:  config.MCPServerConfig{Enabled: true},
	}, &stubAPIServer{}, okHealth, newAdminProtectMiddleware(t, roles), slog.Default())
	s.SetMCP(&MCPConfig{
		Handler:   stubMCPHandler(),
		Challenge: challengeMiddleware,
		Metadata: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"resource":"https://gw.example.com/api/admin/v1/mcp",` +
				`"authorization_servers":["https://idp.example.com"]}`))
		},
	})
	return s
}

func mcpRequest(t *testing.T, s *Server, remoteAddr string, withCreds bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, AdminAPIBasePath+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	if withCreds {
		req.SetBasicAuth(testAdminUser, testAdminPass)
	}
	rec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(rec, req)
	return rec
}

func TestAdminServer_MCP_DisabledReturns404(t *testing.T) {
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
	}, &stubAPIServer{}, okHealth, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())

	rec := mcpRequest(t, s, "", true)

	// With MCP disabled in configuration the generated route exists but
	// HandleAdminMcp answers 404 — a gateway with the endpoint switched off is
	// indistinguishable from one that never implemented it.
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestAdminServer_MCP_UnavailableUntilSetMCP(t *testing.T) {
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		MCPServer:  config.MCPServerConfig{Enabled: true},
	}, &stubAPIServer{}, okHealth, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())

	// Enabled but not yet handed over: the controller is still starting.
	rec := mcpRequest(t, s, "", true)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)

	req := httptest.NewRequest(http.MethodGet,
		"/.well-known/oauth-protected-resource"+AdminAPIBasePath+"/mcp", nil)
	metaRec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(metaRec, req)
	assert.Equal(t, http.StatusServiceUnavailable, metaRec.Code)

	// Once handed over, it is served.
	s.SetMCP(&MCPConfig{Handler: stubMCPHandler()})
	rec = mcpRequest(t, s, "", true)
	assert.NotEqual(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotEqual(t, http.StatusNotFound, rec.Code)
}

func TestAdminServer_MCP_RequiresAuth(t *testing.T) {
	s := newMCPTestServer(t, []string{"*"}, []string{"admin"})

	rec := mcpRequest(t, s, "", false)

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	challenge := rec.Header().Get("WWW-Authenticate")
	assert.True(t, strings.HasPrefix(challenge, "Bearer "), "got %q", challenge)
	assert.Contains(t, challenge, "resource_metadata=")

	// The advertised document must be one this server actually serves.
	const prefix = `resource_metadata="`
	start := strings.Index(challenge, prefix)
	require.NotEqual(t, -1, start, "no resource_metadata in %q", challenge)
	rest := challenge[start+len(prefix):]
	end := strings.IndexByte(rest, '"')
	require.NotEqual(t, -1, end, "unterminated resource_metadata in %q", challenge)
	u, err := url.Parse(rest[:end])
	require.NoError(t, err)

	metaRec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(metaRec, httptest.NewRequest(http.MethodGet, u.Path, nil))
	assert.Equal(t, http.StatusOK, metaRec.Code, "resource_metadata %q must resolve", u.String())
}

func TestAdminServer_MCP_NonAdminForbidden(t *testing.T) {
	s := newMCPTestServer(t, []string{"*"}, []string{"developer"})

	rec := mcpRequest(t, s, "", true)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "Bearer ")
}

func TestAdminServer_MCP_AdminAllowed(t *testing.T) {
	s := newMCPTestServer(t, []string{"*"}, []string{"admin"})

	rec := mcpRequest(t, s, "", true)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "jsonrpc")
}

func TestAdminServer_MCP_MetadataIsUnauthenticated(t *testing.T) {
	s := newMCPTestServer(t, []string{"*"}, []string{"admin"})

	req := httptest.NewRequest(http.MethodGet,
		"/.well-known/oauth-protected-resource"+AdminAPIBasePath+"/mcp", nil)
	rec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(rec, req)

	// A client with no token has to read this to begin the OAuth flow.
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "authorization_servers")
}

func TestAdminServer_MCP_MetadataStillIPGated(t *testing.T) {
	s := newMCPTestServer(t, []string{"10.0.0.1"}, []string{"admin"})

	req := httptest.NewRequest(http.MethodGet,
		"/.well-known/oauth-protected-resource"+AdminAPIBasePath+"/mcp", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(rec, req)

	// Unauthenticated is not unrestricted: a client that cannot reach the
	// endpoint gains nothing from reading how to authenticate to it.
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// An authenticated admin outside allowed_ips gets a plain 403, not a step-up
// challenge: no new token can fix an IP block. Uses the real challenge
// middleware, which the stub above does not mirror in this respect.
func TestAdminServer_MCP_IPRefusalIsNotAStepUpChallenge(t *testing.T) {
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"10.0.0.1"},
		MCPServer:  config.MCPServerConfig{Enabled: true},
	}, &stubAPIServer{}, okHealth, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())
	s.SetMCP(&MCPConfig{
		Handler: stubMCPHandler(),
		Challenge: handlers.MCPChallengeMiddleware(
			"https://gw.example.com/.well-known/oauth-protected-resource"+AdminAPIBasePath+adminMcpRelPath,
			[]string{"admin"}),
	})

	rec := mcpRequest(t, s, "127.0.0.1:12345", true)

	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, rec.Header().Get("WWW-Authenticate"))
}

// MCP is new, so it has no deprecated unprefixed alias: the generated router
// still registers POST /mcp, but the handler answers 404 there.
func TestAdminServer_MCP_NoLegacyAlias(t *testing.T) {
	s := newMCPTestServer(t, []string{"*"}, []string{"admin"})

	req := httptest.NewRequest(http.MethodPost, "/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(testAdminUser, testAdminPass)
	rec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestAdminServer_MCP_MethodNotAllowed(t *testing.T) {
	s := newMCPTestServer(t, []string{"*"}, []string{"admin"})

	req := httptest.NewRequest(http.MethodGet, AdminAPIBasePath+"/mcp", nil)
	req.SetBasicAuth(testAdminUser, testAdminPass)
	rec := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(rec, req)

	// Only POST is registered on the mux.
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// With no IdP, main.go wires the admin MCP endpoint without OAuth discovery:
// basic auth still protects it, but no Bearer challenge is sent and no RFC 9728
// document is served, since there is no authorization server to name.
func TestAdminServer_MCP_WithoutOAuthDiscovery(t *testing.T) {
	s := newTestServer(&config.AdminServerConfig{
		Port:       9092,
		AllowedIPs: []string{"*"},
		MCPServer:  config.MCPServerConfig{Enabled: true},
	}, &stubAPIServer{}, okHealth, newAdminProtectMiddleware(t, []string{"admin"}), slog.Default())
	s.SetMCP(&MCPConfig{Handler: stubMCPHandler()})

	rec := mcpRequest(t, s, "", false)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Empty(t, rec.Header().Get("WWW-Authenticate"))

	assert.Equal(t, http.StatusOK, mcpRequest(t, s, "", true).Code)

	meta := httptest.NewRecorder()
	s.httpSrv.Handler.ServeHTTP(meta, httptest.NewRequest(http.MethodGet,
		"/.well-known/oauth-protected-resource"+AdminAPIBasePath+"/mcp", nil))
	assert.Equal(t, http.StatusNotFound, meta.Code)
}
