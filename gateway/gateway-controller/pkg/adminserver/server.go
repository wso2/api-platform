package adminserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"sync/atomic"
	"time"

	adminapi "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/admin"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/handlers"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/config"
)

// AdminAPIBasePath is the URL prefix under which the gateway-controller admin API
// is served. It must stay in sync with `servers.url` in api/admin-openapi.yaml.
const AdminAPIBasePath = "/api/admin/v1"

type apiServer interface {
	// ConfigDumpJSON returns the configuration dump with resolved secret values
	// redacted. The admin server must not marshal the response struct itself:
	// the dump carries rendered configuration, so a plaintext upstream
	// credential would be served verbatim.
	ConfigDumpJSON(log *slog.Logger) ([]byte, error)
	GetXDSSyncStatusResponse() adminapi.XDSSyncStatusResponse
}

// apiServerRef holds the API server so it can be swapped in atomically.
type apiServerRef struct {
	apiServer
}

// adminMcpRelPath is the MCP operation's path in api/admin-openapi.yaml
const adminMcpRelPath = "/mcp"

// MCPConfig carries everything the administrative MCP endpoint needs, expressed
// purely as http.Handler and middleware values. The handler is built from the API
// server, so it is handed over with SetMCP once the controller has started.
type MCPConfig struct {
	// Handler serves POST <AdminAPIBasePath>/mcp
	Handler http.Handler

	// Challenge attaches the RFC 6750 WWW-Authenticate challenge that lets an
	// MCP client start, or step up, an OAuth flow. It arrives already scoped
	// to the MCP route.
	Challenge func(http.Handler) http.Handler

	// Metadata serves the RFC 9728 protected resource document. Registered
	// outside the authentication chain, a client with no token has to read it
	// to begin the OAuth flow
	Metadata http.HandlerFunc
}

// Server is the controller admin HTTP server for debug endpoints.
type Server struct {
	cfg *config.AdminServerConfig
	// api serves config_dump and xds_sync_status. It is set by SetAPIServer once the
	// controller has finished starting; until then those endpoints answer 503, while
	// the health probe is already served.
	api atomic.Pointer[apiServerRef]
	// mcp serves the administrative MCP endpoint when controller.admin_server.mcp_server
	// is enabled. It is set by SetMCP once the controller has finished starting; until
	// then the endpoint and its discovery document answer 503.
	mcp     atomic.Pointer[MCPConfig]
	health  http.Handler
	httpSrv *http.Server
	logger  *slog.Logger
}

// NewServer creates a new admin HTTP server.
//
// health serves the public health probes: the versioned liveness and readiness paths
// and the legacy liveness path all answer from it.
// The server can be started before the rest of the controller, so health probes get
// an answer during startup; call SetAPIServer once the debug endpoints can be served,
// and SetMCP once the administrative MCP endpoint can.
//
// authMiddleware is the protection chain applied to every admin endpoint except
// the public health probe. In production it composes the shared authentication
// middleware (basic auth / IDP) with a deny-by-default admin-role authorization
// check, so callers must both present valid credentials and hold the "admin" role.
// A nil authMiddleware disables that protection entirely and is intended only for
// tests that exercise the handlers or IP allowlist in isolation — production
// callers must always pass a configured chain.
func NewServer(cfg *config.AdminServerConfig, health http.Handler,
	authMiddleware func(http.Handler) http.Handler, logger *slog.Logger) *Server {
	s := &Server{
		cfg:    cfg,
		health: health,
		logger: logger,
	}

	// Authentication is the primary gate; the IP allowlist is defense-in-depth.
	// The health probe bypasses both so Docker/k8s liveness checks
	// keep working without credentials.
	if authMiddleware == nil {
		logger.Warn("admin server starting WITHOUT authentication — every non-health endpoint " +
			"(config_dump, xds_sync_status, pprof) is reachable without credentials; this is only " +
			"safe in tests. Configure controller.auth.basic and pass the auth middleware.")
	}
	authMW := createSelectiveAuthMiddleware(authMiddleware)

	// Middleware shared by every generated route. The last entry is outermost
	// and runs first, so authentication runs before the IP allowlist. The MCP
	// challenge is outermost so it can decorate the 401 the authenticator writes;
	// EndMCPChallenge, just inside authentication, stops it decorating a later
	// refusal such as the IP allowlist's 403, which no new token can fix. Both
	// pass requests through unchanged until SetMCP provides a challenge, and that
	// one arrives from main.go scoped to the versioned MCP route, so REST 401s are
	// untouched. MCP is new and has no legacy alias, so the legacy routes get no
	// challenge.
	versionedMW := []adminapi.MiddlewareFunc{
		createSelectiveIPWhitelistMiddleware(cfg.AllowedIPs),
		handlers.EndMCPChallenge,
		authMW,
		s.mcpChallenge,
	}
	legacyMW := []adminapi.MiddlewareFunc{
		createSelectiveIPWhitelistMiddleware(cfg.AllowedIPs),
		deprecatedAdminPathMiddleware(AdminAPIBasePath),
		authMW,
		// Must stay last, so it runs first; see legacyReadyNotFoundMiddleware.
		legacyReadyNotFoundMiddleware,
	}

	// Share a single mux so both registrations populate the same router.
	mux := http.NewServeMux()

	// Versioned admin API routes — the current, non-deprecated form.
	// BaseURL must match the `servers.url` prefix in api/admin-openapi.yaml.
	// The auth middleware is placed after the IP check so it is the outer
	// wrapper and runs first — an unauthenticated request is rejected before
	// the IP check.
	adminapi.HandlerWithOptions(s, adminapi.StdHTTPServerOptions{
		BaseURL:     AdminAPIBasePath,
		BaseRouter:  mux,
		Middlewares: versionedMW,
	})

	// Legacy unprefixed admin routes for backwards compatibility. These are
	// deprecated; responses carry RFC 8594 headers pointing at the versioned
	// paths. Remove once all clients (docker-compose healthchecks, older
	// kubelet probes, etc.) have been migrated. Readiness never had a legacy
	// path, so the outermost wrapper answers it as not found.
	adminapi.HandlerWithOptions(s, adminapi.StdHTTPServerOptions{
		BaseURL:     "",
		BaseRouter:  mux,
		Middlewares: legacyMW,
	})

	// Go runtime profiling endpoints, registered only when explicitly enabled.
	// They are wrapped in the same auth + IP whitelist as the other admin routes —
	// the middleware here (not on the mux itself) is what protects them, so
	// registering directly on the mux without it would leave pprof unauthenticated.
	if cfg.Pprof.Enabled {
		ipmw := createSelectiveIPWhitelistMiddleware(cfg.AllowedIPs)
		protect := func(h http.Handler) http.Handler { return authMW(ipmw(h)) }
		mux.Handle("/debug/pprof/", protect(http.HandlerFunc(pprof.Index)))
		mux.Handle("/debug/pprof/cmdline", protect(http.HandlerFunc(pprof.Cmdline)))
		mux.Handle("/debug/pprof/profile", protect(http.HandlerFunc(pprof.Profile)))
		mux.Handle("/debug/pprof/symbol", protect(http.HandlerFunc(pprof.Symbol)))
		mux.Handle("/debug/pprof/trace", protect(http.HandlerFunc(pprof.Trace)))
	}

	// The OAuth discovery document. A client with no token reads this to learn
	// where to log in, so it is registered WITHOUT the auth middleware. The IP
	// allowlist still applies. The MCP route itself is registered by the
	// generated router above.
	if cfg.MCPServer.Enabled {
		ipmw := createSelectiveIPWhitelistMiddleware(cfg.AllowedIPs)
		mux.Handle("GET /.well-known/oauth-protected-resource"+AdminAPIBasePath+adminMcpRelPath,
			ipmw(http.HandlerFunc(s.serveMCPMetadata)))
		logger.Info("Administrative MCP endpoint enabled",
			slog.String("path", AdminAPIBasePath+adminMcpRelPath))
	}

	s.httpSrv = &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           mux,
		ReadHeaderTimeout: 30 * time.Second,
	}

	return s
}

// SetAPIServer makes the config_dump and xds_sync_status endpoints available.
func (s *Server) SetAPIServer(api apiServer) {
	s.api.Store(&apiServerRef{api})
}

// apiServerOrUnavailable returns the API server, or answers 503 and returns nil while
// the controller is still starting.
func (s *Server) apiServerOrUnavailable(w http.ResponseWriter) apiServer {
	ref := s.api.Load()
	if ref == nil {
		http.Error(w, "Service unavailable: the gateway controller is starting", http.StatusServiceUnavailable)
		return nil
	}
	return ref.apiServer
}

// SetMCP makes the administrative MCP endpoint available. Call it after SetAPIServer,
// and only when controller.admin_server.mcp_server is enabled.
func (s *Server) SetMCP(m *MCPConfig) {
	s.mcp.Store(m)
}

// mcpChallenge applies the MCP challenge middleware once SetMCP has provided one, and
// passes every request through unchanged before that. It is in the middleware lists
// from the start, because NewServer fixes them when it builds the router.
func (s *Server) mcpChallenge(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m := s.mcp.Load(); m != nil && m.Challenge != nil {
			m.Challenge(next).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// serveMCPMetadata serves the MCP endpoint's discovery document. It answers 503 while
// the controller is still starting, and 404 once it has started without OAuth
// discovery (no IdP), since there is then no authorization server to name.
func (s *Server) serveMCPMetadata(w http.ResponseWriter, r *http.Request) {
	m := s.mcp.Load()
	if m == nil {
		http.Error(w, "Service unavailable: the gateway controller is starting", http.StatusServiceUnavailable)
		return
	}
	if m.Metadata == nil {
		http.NotFound(w, r)
		return
	}
	m.Metadata(w, r)
}

// Start starts the admin HTTP server in a blocking manner.
func (s *Server) Start() error {
	s.logger.Info("Starting controller admin HTTP server",
		slog.Int("port", s.cfg.Port),
		slog.Any("allowed_ips", s.cfg.AllowedIPs))
	if err := s.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("admin server error: %w", err)
	}
	return nil
}

// Stop gracefully stops the admin HTTP server.
func (s *Server) Stop(ctx context.Context) error {
	s.logger.Info("Stopping controller admin HTTP server")
	return s.httpSrv.Shutdown(ctx)
}

// GetConfigDump implements adminapi.ServerInterface.
func (s *Server) GetConfigDump(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.ConfigDump.Enabled {
		http.NotFound(w, r)
		return
	}

	api := s.apiServerOrUnavailable(w)
	if api == nil {
		return
	}
	body, err := api.ConfigDumpJSON(s.logger)
	if err != nil {
		http.Error(w, "Failed to retrieve configuration dump", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// GetXDSSyncStatus implements adminapi.ServerInterface.
func (s *Server) GetXDSSyncStatus(w http.ResponseWriter, r *http.Request) {
	api := s.apiServerOrUnavailable(w)
	if api == nil {
		return
	}
	resp := api.GetXDSSyncStatusResponse()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// HandleAdminMcp implements adminapi.ServerInterface. It answers 404 when the MCP
// endpoint is disabled in configuration, so to an authenticated admin a gateway with
// MCP switched off looks the same as one that does not implement it. It also answers
// 404 on the generated router's legacy unprefixed alias: MCP is new, so it is served
// only under AdminAPIBasePath. It answers 503 while the controller is still starting.
// As with config_dump, these checks run after authentication.
func (s *Server) HandleAdminMcp(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.MCPServer.Enabled || r.Pattern == "POST "+adminMcpRelPath {
		http.NotFound(w, r)
		return
	}
	m := s.mcp.Load()
	if m == nil || m.Handler == nil {
		http.Error(w, "Service unavailable: the gateway controller is starting", http.StatusServiceUnavailable)
		return
	}
	m.Handler.ServeHTTP(w, r)
}

// GetHealth implements adminapi.ServerInterface. It reports whether the controller and
// its dependencies are usable: 200 when healthy, 503 otherwise.
func (s *Server) GetHealth(w http.ResponseWriter, r *http.Request) {
	s.health.ServeHTTP(w, r)
}

// GetReady implements adminapi.ServerInterface. It is served by the same health handler
// as GetHealth, so both paths share one evaluation and give the same answer.
func (s *Server) GetReady(w http.ResponseWriter, r *http.Request) {
	s.health.ServeHTTP(w, r)
}

// isHealthPath reports whether path is one of the public health probes: the versioned
// liveness and readiness paths, or the legacy liveness alias. Paths are matched exactly
// (not by prefix) so an unrelated path can never be mistaken for a probe.
func isHealthPath(path string) bool {
	switch path {
	case AdminAPIBasePath + "/health", AdminAPIBasePath + "/ready", "/health":
		return true
	}
	return false
}

// legacyReadyNotFoundMiddleware answers the unprefixed /ready path as not found.
// oapi-codegen registers every operation of the admin spec under the router's BaseURL,
// so the legacy registration (BaseURL "") also creates /ready, although readiness is
// served only on the versioned path. The generated wrapper applies its middlewares in
// list order, each wrapping the previous one, so the last one in the list runs first.
// This middleware must therefore stay last in the legacy list: placed earlier, the
// /ready request would first get the deprecation headers, or the authentication and IP
// checks, of a route that does not exist.
func legacyReadyNotFoundMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// createSelectiveIPWhitelistMiddleware creates a middleware that applies IP whitelist
// to all endpoints except the health probes (which must be accessible for Docker/k8s
// health probes). The versioned liveness and readiness paths and the deprecated legacy
// "/health" alias are exempt while legacy support is retained.
func createSelectiveIPWhitelistMiddleware(allowedIPs []string) adminapi.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Skip IP whitelist for health endpoints (versioned and legacy).
			if isHealthPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}

			// Apply IP whitelist for all other endpoints
			clientIP := extractClientIP(r)
			if !isIPAllowed(clientIP, allowedIPs) {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// createSelectiveAuthMiddleware wraps the shared authentication middleware so the
// public health endpoints (versioned and legacy) bypass authentication — matching
// the exemption applied by createSelectiveIPWhitelistMiddleware — while every other
// admin endpoint (config_dump, xds_sync_status, pprof) requires valid credentials.
//
// The health paths are matched exactly (not by prefix) so an unrelated path can
// never be mistaken for a public probe. When
// authMiddleware is nil the returned wrapper is a passthrough; production callers
// must supply a configured middleware (see NewServer).
func createSelectiveAuthMiddleware(authMiddleware func(http.Handler) http.Handler) adminapi.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		// Build the authenticated handler once per wrapped route. When no
		// authenticator is wired, fall through to the unauthenticated handler.
		authenticated := next
		if authMiddleware != nil {
			authenticated = authMiddleware(next)
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Health probes must stay reachable without credentials.
			if isHealthPath(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			authenticated.ServeHTTP(w, r)
		})
	}
}

// deprecatedAdminPathMiddleware marks responses served on the legacy unprefixed
// admin API paths as deprecated per RFC 8594 (`Deprecation` header) and points
// clients at the versioned successor via a `Link` header. It should be attached
// only to the legacy registration; versioned requests bypass it.
func deprecatedAdminPathMiddleware(newBasePath string) adminapi.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			successor := newBasePath + r.URL.Path
			w.Header().Set("Deprecation", "true")
			w.Header().Set("Link", fmt.Sprintf("<%s>; rel=\"successor-version\"", successor))
			w.Header().Set("Warning",
				fmt.Sprintf("299 - \"Deprecated API: migrate to %s prefix\"", newBasePath))
			next.ServeHTTP(w, r)
		})
	}
}

func extractClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func isIPAllowed(clientIP string, allowedIPs []string) bool {
	for _, allowedIP := range allowedIPs {
		if allowedIP == "*" || allowedIP == "0.0.0.0/0" {
			return true
		}
		if clientIP == allowedIP {
			return true
		}
	}
	return false
}
