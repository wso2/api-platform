/*
 *  Copyright (c) 2025, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package config

import (
	"crypto/rsa"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/golang-jwt/jwt/v5"
	toml "github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"

	"github.com/wso2/api-platform/common/configcompat"
	"github.com/wso2/api-platform/common/configinterpolate"
	"github.com/wso2/api-platform/httpkit/netguard"
	"github.com/wso2/api-platform/platform-api/internal/constants"
	"github.com/wso2/api-platform/platform-api/internal/health"
	"github.com/wso2/api-platform/platform-api/internal/logger"
)

// FileBasedUser represents a built-in user for file-based auth mode.
type FileBasedUser struct {
	Username     string `json:"username"     koanf:"username"`
	PasswordHash string `json:"password_hash" koanf:"password_hash"`
	// Roles names one or more of the roles in the
	// auth.authorization.role_to_scope_mapping file and is the user's entire
	// grant: the login endpoint expands them into the scope claim of the token it
	// issues, unioning what each role grants — most-permissive wins, the same way
	// a token carrying several roles is expanded in role authorization mode. It is
	// the only way to grant a file-mode user, so a user's privileges are expressed
	// exactly the way an IDP expresses them — as roles — and changing what a role
	// grants is a single edit to the mapping file rather than a per-user scope
	// string to keep in sync.
	Roles []string `json:"roles" koanf:"roles"`
}

// FileBasedUsers is a slice of FileBasedUser that can be decoded from a JSON string (env var)
// or from a TOML array of tables ([[auth.file.users]]).
type FileBasedUsers []FileBasedUser

// FileBasedOrg holds the single organization used in file-based auth mode.
type FileBasedOrg struct {
	// ID is the organization handle (URL-safe slug), e.g. "default".
	ID string `koanf:"id"`

	// DisplayName is the human-readable name of the organization.
	DisplayName string `koanf:"display_name"`

	// Region is the deployment region for the organization.
	Region string `koanf:"region"`

	// UUID is the platform organization UUID. File-based auth has no external
	// IDP, so this value is stored as idp_organization_ref_uuid and emitted as
	// the `organization` claim in issued tokens.
	UUID string `koanf:"uuid"`
}

// FileBased holds configuration for local username/password authentication.
// Active when Auth.Mode is AuthModeFile.
type FileBased struct {
	Organization FileBasedOrg   `koanf:"organization"`
	Users        FileBasedUsers `koanf:"users"`
}

// Logging holds logging configuration.
type Logging struct {
	Level  string `koanf:"level"`
	Format string `koanf:"format"`
}

// Health holds configuration for platform-api's own health evaluation.
type Health struct {
	// CacheTTL is the interval at which the health checks refresh in the background. Probes
	// are answered from the latest result and never wait on a check; a result older than
	// 2 x CacheTTL + the longest check timeout is reported as stalled.
	CacheTTL time.Duration `koanf:"cache_ttl"`
	// AllowedClients lists the IP addresses and CIDR ranges allowed to call the health
	// endpoints. Empty, or "*" as the only entry, allows every client.
	AllowedClients ClientList `koanf:"allowed_clients"`
	// Database configures the database check.
	Database HealthDatabase `koanf:"database"`
}

// ClientList is a list of client addresses. In configuration it is a TOML array, or a
// single comma-separated string so that one environment variable can set the whole list.
type ClientList []string

// clientListType is the reflected type of ClientList, used by the decode hook.
var clientListType = reflect.TypeOf(ClientList(nil))

// stringToClientListHook decodes a comma-separated string into a ClientList, trimming
// each entry and dropping empty ones, so a trailing comma in the environment variable
// is harmless and an empty string decodes to an empty list. It applies only when the
// target is a ClientList; every other key decodes as before.
func stringToClientListHook(from, to reflect.Type, data any) (any, error) {
	if to != clientListType || from.Kind() != reflect.String {
		return data, nil
	}
	list := ClientList{}
	for _, entry := range strings.Split(reflect.ValueOf(data).String(), ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			list = append(list, entry)
		}
	}
	return list, nil
}

// HealthDatabase configures the database health check. The check decides from the
// outcomes of the platform's own database operations, and pings the database itself
// only while those are idle.
type HealthDatabase struct {
	// CheckTimeout is the deadline for one run of the database check, and so for its
	// own ping.
	CheckTimeout time.Duration `koanf:"check_timeout"`
	// StartupWait is how long startup waits for the database to become reachable
	// before giving up and exiting. A failure retrying cannot fix, such as rejected
	// credentials, ends startup at once.
	StartupWait time.Duration `koanf:"startup_wait"`
	// FailureWindow is how far back database operation outcomes are counted.
	FailureWindow time.Duration `koanf:"failure_window"`
	// FailureRatio is the share of failed operations in the window at or above which
	// the database is reported down.
	FailureRatio float64 `koanf:"failure_ratio"`
	// MinAttempts is how many operations the window must hold before their failure
	// ratio decides.
	MinAttempts int `koanf:"min_attempts"`
	// IdlePeriod is how long the platform may go without database operations before
	// the check pings the database itself; it pings at most once per period.
	IdlePeriod time.Duration `koanf:"idle_period"`
	// PoolSaturation is the share of the connection pool that, once in use, counts as
	// saturated.
	PoolSaturation float64 `koanf:"pool_saturation"`
	// PoolWaitLimit is how long the pool may stay saturated before the database is
	// reported down.
	PoolWaitLimit time.Duration `koanf:"pool_wait_limit"`
}

// Server holds the configuration parameters for the application.
type Server struct {
	Logging Logging `koanf:"logging"`
	Health  Health  `koanf:"health"`

	DBSchemaPath               string `koanf:"db_schema_path"`
	OpenAPISpecPath            string `koanf:"openapi_spec_path"`
	LLMTemplateDefinitionsPath string `koanf:"llm_template_definitions_path"`
	OpenAPISpecMaxFetchBytes   int64  `koanf:"openapi_spec_max_fetch_bytes"`
	// MCPResponseMaxBytes bounds the body read from an MCP backend's initialize/JSON-RPC
	// responses (internal/utils/mcp.go). <= 0 falls back to the fetcher's built-in 10 MiB
	// default — mirroring OpenAPISpecMaxFetchBytes's own zero-means-default convention.
	MCPResponseMaxBytes int64 `koanf:"mcp_response_max_fetch_bytes"`
	// PublicationContentMaxBytes bounds an API Publication draft/publication definition
	// or landing-page upload (internal/handler/api_publication.go). <= 0 falls back to
	// a 10 MiB default — same zero-means-default convention as the two fields above.
	PublicationContentMaxBytes int64 `koanf:"publication_content_max_bytes"`
	// PublicationThumbnailMaxBytes bounds an API Publication draft/publication thumbnail
	// upload. Kept separate from PublicationContentMaxBytes — a thumbnail is a small
	// icon, not a spec document, so it gets its own, tighter default (2 MiB) when <= 0.
	PublicationThumbnailMaxBytes int64 `koanf:"publication_thumbnail_max_bytes"`
	// PublicationArchiveMaxBytes bounds the content ZIP pushed to an API Portal on publish;
	// a larger one is rejected before any portal call. <= 0 falls back to 10 MiB. A publish
	// holds the loaded documents (up to 50 MiB) and two copies of the archive in memory
	// until the push ends, so peak heap per concurrent publish is about 50 MiB plus twice this.
	PublicationArchiveMaxBytes int64 `koanf:"publication_archive_max_bytes"`
	// ThumbnailMaxFetchBytes bounds a single-artifact thumbnail upload.
	ThumbnailMaxFetchBytes int64 `koanf:"thumbnail_max_fetch_bytes"`
	// AgentCardMaxFetchBytes bounds the body read from an upstream agent's Agent Card
	// endpoint (internal/utils/agent_card.go). <= 0 falls back to the fetcher's built-in
	// 1 MiB default, which is the contract's per-card ceiling — mirroring
	// OpenAPISpecMaxFetchBytes's own zero-means-default convention.
	AgentCardMaxFetchBytes int64 `koanf:"agent_card_max_fetch_bytes"`

	Database             Database             `koanf:"database"`
	Auth                 Auth                 `koanf:"auth"`
	Audit                Audit                `koanf:"audit"`
	Deployments          Deployments          `koanf:"deployments"`
	Listeners            ServerListeners      `koanf:"server"`
	Security             Security             `koanf:"security"`
	Gateway              Gateway              `koanf:"gateway"`
	EventHub             EventHub             `koanf:"event_hub"`
	Webhook              Webhook              `koanf:"webhook"`
	HTTPClient           HTTPClientConfig     `koanf:"http_client"`
	APIPortalPublication APIPortalPublication `koanf:"api_portal_publication"`
	AgentCardCache       AgentCardCache       `koanf:"agent_card_cache"`
	GatewayRelay         GatewayRelay         `koanf:"gateway_relay"`
	ReadOnly             ReadOnly             `koanf:"read_only"` // TEMP-READ-ONLY-MODE: remove with config/readonly.go
	MCPServer            MCPServer            `koanf:"mcp_server"`
	Organizations        Organizations        `koanf:"organizations"`
	FeatureUsage         FeatureUsage         `koanf:"feature_usage"`
}

// APIPortalPublication sets the time and retry limits of the calls made to an API Portal
// when publishing, unpublishing or deprecating an API. OverallTimeout must cover the worst
// case of a publish, which LoadConfig checks, and end before the caller stops waiting,
// which this process cannot see.
type APIPortalPublication struct {
	RequestTimeout        time.Duration `koanf:"request_timeout"`
	ListingRequestTimeout time.Duration `koanf:"listing_request_timeout"`
	ContentRequestTimeout time.Duration `koanf:"content_request_timeout"`
	MaxRetries            int           `koanf:"max_retries"`
	RetryBackoff          time.Duration `koanf:"retry_backoff"`
	OverallTimeout        time.Duration `koanf:"overall_timeout"`
}

func (c *APIPortalPublication) callWorstCase(attemptTimeout time.Duration) time.Duration {
	attempts := time.Duration(c.MaxRetries + 1)
	return attempts*attemptTimeout + time.Duration(c.MaxRetries)*c.RetryBackoff
}

func (c *APIPortalPublication) RequestWorstCase() time.Duration {
	return c.callWorstCase(c.RequestTimeout)
}

// ListingRequestWorstCase is the worst case of the listing push. With monetization the portal
// creates the API's new paid plans before it answers, so this attempt may need to be longer.
func (c *APIPortalPublication) ListingRequestWorstCase() time.Duration {
	return c.callWorstCase(c.ListingRequestTimeout)
}

// ContentRequestWorstCase is the worst case of the content push, which gets a longer attempt.
func (c *APIPortalPublication) ContentRequestWorstCase() time.Duration {
	return c.callWorstCase(c.ContentRequestTimeout)
}

// PlanListingBudget bounds the plan listing, all its pages together, to the worst case of
// one call.
func (c *APIPortalPublication) PlanListingBudget() time.Duration {
	return c.RequestWorstCase()
}

// PublishWorstCase adds up a publish's calls: plan listing, plan create, existence check,
// listing push and content push.
func (c *APIPortalPublication) PublishWorstCase() time.Duration {
	return c.PlanListingBudget() + 2*c.RequestWorstCase() + c.ListingRequestWorstCase() + c.ContentRequestWorstCase()
}

// AgentCardCache configures the in-process cache sitting in front of the
// stored-handle Agent Card display fetch (POST /agent-proxies/fetch-agent-card
// with an agentProxyId).
//
// The public Agent Card of a passthrough Agent proxy is not stored, so the
// control plane fetches it from the upstream every time that page is viewed.
// Without a cache that is one outbound request per page view per viewer, which
// is load the upstream never agreed to carry. Failures are cached too, at a
// shorter TTL: caching only successes would leave a down upstream re-contacted
// on every single view — the exact load the cache exists to remove.
//
// The cache is per replica and holds nothing durable: two replicas may report
// different Age values for the same Agent proxy, and a restart empties it. It
// is display-only and never a source of truth — builders, importers and the
// deployment path all read stored configuration, never a cached card.
type AgentCardCache struct {
	// PositiveTTL is how long a successfully fetched card is served from cache.
	// Zero disables caching of successes entirely; every call then fetches, and
	// the response reports Cache-Control: max-age=0.
	PositiveTTL time.Duration `koanf:"positive_ttl"`
	// NegativeTTL is how long a fetch failure is served from cache. Zero disables
	// caching of failures, which re-contacts an unreachable upstream on every view.
	NegativeTTL time.Duration `koanf:"negative_ttl"`
	// MaxEntries caps how many Agent proxies may hold a cached result at once.
	// The least recently used entry is evicted at the cap. Zero or less means
	// the cache holds nothing.
	MaxEntries int `koanf:"max_entries"`
	// MaxBytes caps the total encoded size of the cached cards. A single card may
	// be up to 1 MiB, so an unbounded map keyed per Agent proxy is a memory
	// exhaustion vector for an organization with many passthrough Agent proxies.
	// Zero or less means the cache holds nothing.
	MaxBytes int64 `koanf:"max_bytes"`
}

// GatewayRelay configures POST /gateway-relay/invoke.
// Its client is not the shared one: it never follows redirects, and Egress
// decides which gateway addresses it may dial.
type GatewayRelay struct {
	// RequestTimeout runs from a test request's arrival to the end of the gateway
	// call, so reading the request and the target lookup take from it; it must stay
	// below server.timeouts.write.
	RequestTimeout time.Duration `koanf:"request_timeout"`
	// MaxRequestBytes bounds the decoded request body.
	MaxRequestBytes int64 `koanf:"max_request_bytes"`
	// MaxResponseBytes bounds the response body; a longer one is truncated, not failed.
	MaxResponseBytes int64 `koanf:"max_response_bytes"`
	// MaxConcurrent calls run at once per replica, MaxPending more may wait; the
	// rest get 503.
	MaxConcurrent int `koanf:"max_concurrent"`
	MaxPending    int `koanf:"max_pending"`
	// CAFile is a PEM bundle to trust for gateway certificates. TLSSkipVerify
	// disables verification, for development only; the two are exclusive.
	CAFile        string `koanf:"ca_file"`
	TLSSkipVerify bool   `koanf:"tls_skip_verify"`
	// Egress decides which gateway addresses the relay may dial.
	Egress GatewayRelayEgress `koanf:"egress"`
}

// GatewayRelayEgress is [gateway_relay.egress]: nothing is reachable unless an
// AllowHosts entry ("[scheme://]host[:port]", "*" allowed in host) matches.
type GatewayRelayEgress struct {
	AllowHosts []string `koanf:"allow_hosts"`
}

// HTTPClientConfig configures the single shared outbound *http.Client used by every
// SSRF-guarded call this process makes whose destination is not fully trusted (MCP
// reachability probes / JSON-RPC calls in internal/utils/mcp.go and common.go, and OpenAPI
// spec-by-URL fetches in internal/utils/openapi_spec_fetcher.go). It mirrors
// github.com/wso2/api-platform/httpkit/httpclient.Config field-for-field (see that package's own doc
// comments for full semantics), the same shape gateway-controller's own HTTPClientConfig
// uses (gateway/gateway-controller/pkg/config/config.go) — so every knob the library exposes
// that has a natural TOML shape is operator-configurable here rather than hardcoded in
// main.go. The few fields httpclient.Config exposes that CANNOT be expressed in TOML — Go
// callback hooks (GetClientCertificate, VerifyPeerCertificate, VerifyConnection,
// ConnectHeader) and a pre-built *x509.CertPool / []*net.IPNet — are not represented here.
//
// Timeouts.Overall is only a generous safety-net budget: real per-call budgets (10s for MCP
// calls, 15s for OpenAPI spec fetch) are enforced via a context.WithTimeout deadline at each
// call site, since http.Client.Do honors a request's context deadline independent of the
// client-level Timeout.
//
// Timeouts.MaxResponseBytes MUST stay disabled (negative) in the shipped default: the OpenAPI
// spec fetch path applies its own, potentially-larger operator-configured cap
// (OpenAPISpecMaxFetchBytes) via io.LimitReader at the call site, and a smaller client-level
// cap here would silently shadow it. MCP response reads are bounded separately, by
// MCPResponseMaxBytes above, at their own call sites in internal/utils/mcp.go.
//
// Unlike gateway-controller (which sources TLS.InsecureSkipVerify from an existing
// controlplane.insecure_skip_verify setting), platform-api has no equivalent existing trust
// setting to reuse, so HTTPClientTLSConfig.InsecureSkipVerify is its own field here.
type HTTPClientConfig struct {
	Pooling          HTTPClientPoolingConfig          `koanf:"pooling"`
	Timeouts         HTTPClientTimeoutsConfig         `koanf:"timeouts"`
	TLS              HTTPClientTLSConfig              `koanf:"tls"`
	Proxy            HTTPClientProxyConfig            `koanf:"proxy"`
	DestinationGuard HTTPClientDestinationGuardConfig `koanf:"destination_guard"`
}

// HTTPClientPoolingConfig mirrors httpclient.PoolingConfig.
type HTTPClientPoolingConfig struct {
	MaxIdleConns        int           `koanf:"max_idle_conns"`
	MaxIdleConnsPerHost int           `koanf:"max_idle_conns_per_host"`
	MaxConnsPerHost     int           `koanf:"max_conns_per_host"`
	IdleConnTimeout     time.Duration `koanf:"idle_conn_timeout"`
	KeepAlive           time.Duration `koanf:"keep_alive"`
	DisableKeepAlives   bool          `koanf:"disable_keep_alives"`
	// EnableHTTP2 opts into HTTP/2. See httpclient.PoolingConfig.EnableHTTP2's doc comment
	// on the HTTP/2 connection-coalescing caveat before enabling.
	EnableHTTP2 bool `koanf:"enable_http2"`
}

// HTTPClientTimeoutsConfig mirrors httpclient.TimeoutsConfig.
type HTTPClientTimeoutsConfig struct {
	Overall          time.Duration `koanf:"overall"` // safety-net only; see HTTPClientConfig's doc comment
	Dial             time.Duration `koanf:"dial"`
	TLSHandshake     time.Duration `koanf:"tls_handshake"`
	ResponseHeader   time.Duration `koanf:"response_header"`
	ExpectContinue   time.Duration `koanf:"expect_continue"`
	MaxResponseBytes int64         `koanf:"max_response_bytes"` // 0 = package default (10MiB); negative disables the bound
}

// HTTPClientTLSConfig mirrors the TOML-expressible subset of httpclient.TLSConfig.
type HTTPClientTLSConfig struct {
	MinVersion       string `koanf:"min_version"`       // one of "TLS1_0".."TLS1_3"
	MaxVersion       string `koanf:"max_version"`       // one of "TLS1_0".."TLS1_3"
	CipherSuites     string `koanf:"cipher_suites"`     // comma-separated Go crypto/tls cipher suite names; TLS 1.2 and below only
	CurvePreferences string `koanf:"curve_preferences"` // comma-separated, e.g. "X25519MLKEM768,X25519,P-256"
	RootCAFile       string `koanf:"root_ca_file"`      // PEM CA bundle; empty uses the system root pool
	ClientCertFile   string `koanf:"client_cert_file"`  // mTLS to the origin; both cert and key must be set together
	ClientKeyFile    string `koanf:"client_key_file"`
	// InsecureSkipVerify has no existing platform-api setting to source from (unlike
	// gateway-controller's controller.controlplane.insecure_skip_verify), so it is its own
	// field here. Defaults to false; enable only for local/dev environments.
	InsecureSkipVerify bool `koanf:"insecure_skip_verify"`
}

// HTTPClientProxyConfig mirrors the TOML-expressible subset of httpclient.ProxyConfig.
type HTTPClientProxyConfig struct {
	// Mode selects how the proxy is determined: "none" (default), "environment"
	// (HTTP_PROXY/HTTPS_PROXY/NO_PROXY), or "url" (URL/Username/Password/NoProxy below).
	Mode     string   `koanf:"mode"`
	URL      string   `koanf:"url"`
	Username string   `koanf:"username"`
	Password string   `koanf:"password"`
	NoProxy  []string `koanf:"no_proxy"` // exact host, ".suffix", or CIDR entries; only used when mode == "url"

	TLS HTTPClientProxyTLSConfig `koanf:"tls"`

	// Egress states how origin-destination SSRF risk is handled when a forward proxy is
	// also configured: "delegated" (trust the proxy's own egress controls) or
	// "manual_connect" (validate the origin locally before ever issuing CONNECT). Must be
	// set explicitly whenever Mode != "none" and either DestinationGuard.Enabled or
	// server.network_security.access_control.deny_private_networks is true — startup fails
	// closed otherwise rather than silently choosing one.
	Egress string `koanf:"egress"`
}

// HTTPClientProxyTLSConfig mirrors httpclient.ProxyTLSConfig (the proxy's own TLS
// handshake, fully decoupled from the origin TLS handshake in HTTPClientTLSConfig).
type HTTPClientProxyTLSConfig struct {
	RootCAFile         string `koanf:"root_ca_file"`
	ClientCertFile     string `koanf:"client_cert_file"`
	ClientKeyFile      string `koanf:"client_key_file"`
	InsecureSkipVerify bool   `koanf:"insecure_skip_verify"`
}

// HTTPClientDestinationGuardConfig mirrors the TOML-expressible subset of httpclient.DestinationGuardConfig.
// Enabled by default: unlike gateway-controller's shared client (whose callers all target a
// single fixed, operator-configured host), every current caller of this platform-api client
// fetches a user/tenant-supplied URL (an MCP proxy's upstream, a template's OpenAPI spec
// URL) — exactly the scenario ssrf-prevention.md targets — so the guard defaults on.
type HTTPClientDestinationGuardConfig struct {
	Enabled bool `koanf:"enabled"`
	// Preset selects a built-in netguard policy: "permit_private_block_metadata" (default —
	// a backend that is normally private — a ClusterIP, a service-DNS name, localhost —
	// stays reachable; only link-local/metadata/unspecified/multicast are refused) or
	// "public_only" (stricter: every private/loopback/link-local/CGNAT address is refused,
	// for a URL expected to point at the public internet). Required when Enabled is true.
	// Custom CIDR allow/deny lists have no natural TOML shape and are not exposed here — use
	// the httpclient/netguard packages directly in code for that.
	Preset         string   `koanf:"preset"`
	MaxRedirects   int      `koanf:"max_redirects"`
	AllowedSchemes []string `koanf:"allowed_schemes"` // empty defaults to {"https"}
}

// Authentication modes selectable via auth.mode. Exactly one mode is active;
// modeling the choice as a single discriminator (rather than per-mode enabled
// flags) makes conflicting configurations inexpressible.
const (
	// AuthModeInternalToken verifies asymmetrically-signed JWTs (RS256) minted by
	// another trusted platform component holding the matching RSA private key.
	// Verification uses the RSA public key in auth.jwt.public_key_file; symmetric
	// (HMAC) and unsigned ("none") tokens are rejected.
	AuthModeInternalToken = "internal_token"
	// AuthModeFile is AuthModeInternalToken plus local username/password login: the
	// login endpoint authenticates users from auth.file and issues RS256 JWTs signed
	// with the RSA private key in auth.jwt.private_key_file, verified with the matching
	// auth.jwt.public_key_file.
	AuthModeFile = "file"
	// AuthModeIDP validates tokens against an external IDP's JWKS (auth.idp).
	AuthModeIDP = "idp"
)

// Auth groups all authentication-related configuration.
type Auth struct {
	// Mode selects the active authentication mode: "internal_token", "file", or "idp".
	Mode string `koanf:"mode"`
	// Authorization holds every authorization setting — whether it is enforced,
	// how (scope or role), and the role-to-scope mapping file. It is deliberately
	// its own section rather than living under [auth.idp]: authorization applies
	// in every auth mode, because a token minted by an enterprise IDP carries the
	// same roles claim whether the platform verifies it via JWKS or with a local
	// public key.
	Authorization Authorization `koanf:"authorization"`
	// SkipPaths are the path prefixes that bypass authentication and scope
	// enforcement — health/metrics probes, the login endpoint, and the internal
	// routes authenticated by a gateway token instead of a user JWT. It is not
	// operator-configurable (koanf:"-"): the list is a property of the product's
	// own routing, and a wrong entry here is an auth bypass, so it comes from
	// DefaultConfig plus the prefixes plugins declare. Operators turn
	// authorization on and off with auth.authorization.enabled instead.
	SkipPaths []string `koanf:"-"`
	IDP       IDP      `koanf:"idp"`
	// JWT is shared by two modes — "internal_token" mode only verifies
	// tokens minted elsewhere with the public key, "file" mode both signs (with
	// the private key) and verifies (with the public key) using the RSA key pair.
	JWT           JWT           `koanf:"jwt"`
	File          FileBased     `koanf:"file"`
	InternalToken InternalToken `koanf:"internal_token"`
	// ClaimMappings names the JWT claims that carry each identity field. It is
	// shared by all three auth modes: "idp" reads incoming claims by these
	// names, "file" mode's login endpoint signs tokens using these names, and
	// "internal_token" mode reads tokens minted elsewhere by these names too
	// — one mapping, so issuance and validation can never drift apart. Every
	// field accepts either a flat top-level claim name ("org_id") or a
	// dot-separated path into a nested claim ("realm_access.org_id") — see
	// resolveClaimPath in internal/middleware/auth.go.
	ClaimMappings ClaimMappings `koanf:"claim_mappings"`
	// ServiceAccount configures service-account token issue and verification.
	ServiceAccount ServiceAccount `koanf:"service_account"`
}

// ServiceAccount groups the service-account settings.
type ServiceAccount struct {
	// Enabled false removes the routes, refuses every SA token and skips the
	// startup checks. Accounts stay in the DB.
	Enabled  bool          `koanf:"enabled"`
	TokenTTL time.Duration `koanf:"token_ttl"`
	// Audience is written to every SA token's aud and required back on it.
	Audience   string                   `koanf:"audience"`
	Revocation ServiceAccountRevocation `koanf:"revocation"`
	// Signing is optional. With no keys, SA tokens are signed with auth.jwt.
	Signing ServiceAccountSigning `koanf:"signing"`
}

// ServiceAccountRevocation tunes the revocation-watermark cache.
type ServiceAccountRevocation struct {
	PollInterval time.Duration `koanf:"poll_interval"`
}

// HasOwnKey reports whether SA tokens have their own signing keys.
func (s *ServiceAccount) HasOwnKey() bool {
	return len(s.Signing.Keys) > 0
}

// Authorization modes selectable via auth.authorization.mode.
const (
	// AuthzModeScope authorizes using the JWT scope claim directly.
	AuthzModeScope = "scope"
	// AuthzModeRole authorizes by expanding the token's roles claim into
	// platform scopes via the auth.authorization.role_to_scope_mapping file.
	AuthzModeRole = "role"
)

// Authorization groups all authorization configuration. It applies in every
// auth mode — authentication (how a token is verified) and authorization (what
// a verified token may do) are configured independently, mirroring the
// separation Kubernetes draws between its authentication and authorization
// configs and Envoy draws between JWT providers and rules.
type Authorization struct {
	// Enabled enforces per-endpoint OAuth2 scopes on validated tokens.
	// Disable only to temporarily bypass authorization during development.
	Enabled bool `koanf:"enabled"`
	// Mode selects how authorization is enforced: "scope" (default) or "role".
	Mode string `koanf:"mode"`
	// RoleToScopeMapping is the path to a YAML file mapping IDP roles to platform
	// scopes. Required in "role" mode (validateAuthorizationConfig rejects an
	// empty path there); unused in "scope" mode.
	RoleToScopeMapping string `koanf:"role_to_scope_mapping"`
}

// ClaimMappings holds JWT claim name mappings, shared across all auth modes.
type ClaimMappings struct {
	Organization string `koanf:"organization"`
	OrgName      string `koanf:"org_name"`
	OrgHandle    string `koanf:"org_handle"`
	UserID       string `koanf:"user_id"`
	Username     string `koanf:"username"`
	Email        string `koanf:"email"`
	Scope        string `koanf:"scope"`
	// DisplayName is the claim holding the user's human-readable name, returned
	// as createdBy/updatedBy in responses. Read only; never required.
	DisplayName string `koanf:"display_name"`
	Roles       string `koanf:"roles"`
}

// IDP holds configuration for JWKS-based identity providers. Active when
// Auth.Mode is AuthModeIDP.
type IDP struct {
	Name     string   `koanf:"name"`
	JWKSUrl  string   `koanf:"jwks_url"`
	Issuer   []string `koanf:"issuer"`
	Audience []string `koanf:"audience"`
}

// EventHub holds EventHub-specific configuration for multi-replica HA event delivery.
type EventHub struct {
	PollInterval    time.Duration `koanf:"poll_interval"`
	CleanupInterval time.Duration `koanf:"cleanup_interval"`
	RetentionPeriod time.Duration `koanf:"retention_period"`
}

// Webhook holds configuration for the control-plane webhook receiver. The API Portal
// delivers signed events (API key / subscription changes) to this endpoint. See
// docs-local/platform-api-webhook.md.
type Webhook struct {
	// Enabled controls whether the webhook endpoint is registered.
	Enabled bool `koanf:"enabled"`
	// Secret is the shared secret with the API Portal. It serves two purposes: verifying
	// the HMAC-SHA256 request signature, and deriving (via HKDF-SHA3-256) the AES key that decrypts
	// encrypted payload fields such as an API key secret.
	Secret string `koanf:"secret"`
	// SignatureTolerance bounds how old a signed request may be (replay protection).
	SignatureTolerance time.Duration `koanf:"signature_tolerance"`
	// MaxBodySize caps the request body size in bytes.
	MaxBodySize int64 `koanf:"max_body_size"`
	// SignatureHeader is the header carrying the "t=...,v1=..." signature.
	SignatureHeader string `koanf:"signature_header"`
	// LegacySharedSecret accepts a delivery that carries no secret_hash (a portal that
	// predates it): it is verified against each retained portal secret of its organization,
	// then the shared Secret. Off, such a delivery is rejected before any signature check.
	// Default off; turn it on only while a portal that predates secret_hash is still in use.
	LegacySharedSecret bool `koanf:"legacy_shared_secret"`
}

// Gateway holds gateway-related configuration.
type Gateway struct {
	EnableVersionVerification           bool `koanf:"enable_version_verification"`
	EnableFunctionalityTypeVerification bool `koanf:"enable_functionality_type_verification"`
}

// ServerListeners models the [server] section: the two independent HTTP
// listeners (each enabled independently and bound to its own port, so a
// deployment can serve plain HTTP internally, HTTPS externally, or both at
// once to migrate clients between them without downtime), plus the
// cross-cutting settings — timeouts, CORS, WebSocket — that apply to
// whichever listener(s) are serving requests.
type ServerListeners struct {
	HTTP            HTTPListener    `koanf:"http"`
	HTTPS           HTTPSListener   `koanf:"https"`
	Timeouts        Timeouts        `koanf:"timeouts"`
	CORS            CORS            `koanf:"cors"`
	WebSocket       WebSocket       `koanf:"websocket"`
	NetworkSecurity NetworkSecurity `koanf:"network_security"`
	// MaxRequestBodyBytes caps every request body on both listeners, so a handler
	// that decodes without its own limit cannot be made to buffer an unbounded body.
	// A route's own, lower limit still applies; none may need more than this. 0
	// disables the cap.
	MaxRequestBodyBytes int64 `koanf:"max_request_body_bytes"`
}

// NetworkSecurity groups outbound network controls.
type NetworkSecurity struct {
	AccessControl AccessControl `koanf:"access_control"`
}

// AccessControl restricts the destinations platform-api connects to when the
// URL comes from tenant or user input: an OpenAPI/SDL spec URL, an MCP server
// or agent-card URL, a GraphQL introspection endpoint, an API portal URL, or a
// gateway endpoint reached through the gateway relay. URLs configured in this
// file (the IdP JWKS URL, the feature-usage collector, the proxy) are never
// subject to it.
//
// When enabled it is combined with the existing [platform_api.http_client]
// destination preset, which can only make it stricter: an operator who chose
// the "public_only" preset keeps private addresses refused. When disabled,
// those URLs keep the [platform_api.http_client] behaviour alone.
type AccessControl struct {
	Enabled bool `koanf:"enabled"`
	// Mode is "deny" (a host matching Hostnames is refused) or "allow" (only a
	// host matching Hostnames is permitted).
	Mode string `koanf:"mode"`
	// Hostnames are RE2 regular expressions, each matched case-insensitively
	// against the whole hostname of a destination (never its port or path).
	Hostnames []string `koanf:"hostnames"`
	// DenyPrivateNetworks also refuses private, loopback, carrier-grade NAT and
	// unique-local addresses. Link-local (cloud metadata), unspecified and
	// multicast addresses are refused regardless.
	DenyPrivateNetworks bool     `koanf:"deny_private_networks"`
	MaxRedirects        int      `koanf:"max_redirects"`
	AllowedSchemes      []string `koanf:"allowed_schemes"`
}

// GuardConfig returns the shared netguard representation of a.
func (a AccessControl) GuardConfig() netguard.GuardConfig {
	return netguard.GuardConfig{
		Enabled:             a.Enabled,
		Mode:                a.Mode,
		Hostnames:           a.Hostnames,
		DenyPrivateNetworks: a.DenyPrivateNetworks,
		MaxRedirects:        a.MaxRedirects,
		AllowedSchemes:      a.AllowedSchemes,
	}
}

// HTTPListener configures the plain-HTTP listener. Enable it only when a trusted
// upstream (ingress, service-mesh sidecar) terminates TLS, or for internal
// cluster traffic; never expose it directly to untrusted networks.
type HTTPListener struct {
	Enabled bool `koanf:"enabled"`
	Port    int  `koanf:"port"`
}

// HTTPSListener configures the TLS listener. CertFile and KeyFile must point at a
// certificate pair when Enabled is true; there is no self-signed fallback.
type HTTPSListener struct {
	Enabled  bool   `koanf:"enabled"`
	Port     int    `koanf:"port"`
	CertFile string `koanf:"cert_file"`
	KeyFile  string `koanf:"key_file"`

	// MinimumProtocolVersion and MaximumProtocolVersion bound the negotiated
	// TLS version: one of "TLS1_0", "TLS1_1", "TLS1_2", "TLS1_3".
	MinimumProtocolVersion string `koanf:"minimum_protocol_version"`
	MaximumProtocolVersion string `koanf:"maximum_protocol_version"`

	// Ciphers is a comma-separated list of Go crypto/tls cipher suite names
	// (e.g. "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"), restricting which
	// suites this listener will negotiate. Empty by default, meaning Go's own
	// secure default set/order applies. Only affects TLS 1.2 and below — TLS
	// 1.3 suite selection is not configurable in Go's crypto/tls.
	Ciphers string `koanf:"ciphers"`

	// EcdhCurves is a comma-separated list of TLS 1.3 key-exchange groups,
	// most preferred first. Defaults to the hybrid post-quantum group
	// ("X25519MLKEM768", FIPS 203 ML-KEM-768 + X25519) first, with classical
	// fallbacks X25519 and P-256 kept after it for a peer that doesn't yet
	// support the hybrid group (e.g. "X25519MLKEM768,X25519,P-256"). This
	// listener is served directly by this process's own Go crypto/tls (1.23+
	// implements X25519MLKEM768 natively) rather than pushed as xDS config to
	// a separate Envoy process, so defaulting to the hybrid group here never
	// breaks a legacy peer — TLS 1.3 negotiation simply falls back to a later
	// classical entry in this same list. See post-quantum-cryptography.md.
	EcdhCurves string `koanf:"ecdh_curves"`
}

// Timeouts bounds the lifetime of a connection on both listeners, so a slow or
// idle peer cannot hold one open indefinitely (Slowloris). The values apply to
// the plain-HTTP and HTTPS listeners alike, since both serve the same handler.
//
// A zero value disables the corresponding timeout, matching net/http semantics.
// Disabling Read or ReadHeader removes the Slowloris protection — only do so
// behind a proxy that already enforces its own bounds.
//
// WebSocket routes are unaffected: gorilla/websocket clears the hijacked
// connection's deadlines during the upgrade, so long-lived sockets outlive these.
type Timeouts struct {
	// ReadHeader bounds how long a client may take to send request headers.
	ReadHeader time.Duration `koanf:"read_header"`
	// Read bounds the whole request read, including bodies such as uploaded API
	// definitions. Must be >= ReadHeader when both are set.
	Read time.Duration `koanf:"read"`
	// Write bounds handler execution plus the response write. Keep it generous:
	// some handlers proxy slow upstreams (LLM completions, deployments).
	Write time.Duration `koanf:"write"`
	// Idle bounds how long a keep-alive connection may sit unused between
	// requests.
	Idle time.Duration `koanf:"idle"`
}

// CORS holds cross-origin resource sharing configuration.
type CORS struct {
	// AllowedOrigins lists the exact origins permitted to make credentialed
	// cross-origin requests. Must never be ["*"] — wildcard
	// origins cannot be combined with credentialed requests.
	AllowedOrigins []string `koanf:"allowed_origins"`
}

// InternalToken holds settings specific to the "internal_token" auth mode.
type InternalToken struct {
	// SkipValidation disables all JWT validation on the internal-token path,
	// including signature, exp/nbf/iat, and issuer checks. The token must still
	// be a well-formed JWT containing the configured organization claim.
	// Claims are decoded and mapped as usual, so authorization still applies
	// to the scopes and roles presented by the token.
	//
	// This is a supported trust-boundary configuration for internally minted
	// tokens, not a development-only escape hatch. Authentication relies
	// entirely on the upstream component that establishes the trust.
	// Disabled by default; enabling it requires an explicit operator decision
	// (GO-AUTH-011).
	SkipValidation bool `koanf:"skip_validation"`
}

// JWTAlgorithmRS256 is the only value JWT.Algorithm currently accepts. RS256
// is quantum-vulnerable; migrating to a config-gated ML-DSA-65 (FIPS 204)
// alternative per post-quantum-cryptography.md directive 1 is tracked in
// https://github.com/wso2/api-platform/issues/3450, which also covers the
// separate work of getting an ML-DSA Go library through this repo's
// dependency-vetting process (dependency-management.md) before it can be
// used here, and updating the openssl-based key-generation tooling
// (scripts/setup-local-dev.sh, kubernetes/helm/*/generate-secrets.sh, the
// docker-compose jwtkeygen init-containers, and others) that currently mints
// only RSA-2048 keypairs. JWT.Algorithm exists now so that migration lands as
// a new accepted value here plus an EffectiveAlgorithm branch in
// LoadPublicKey/LoadPrivateKey, rather than a breaking change to this struct.
const JWTAlgorithmRS256 = "RS256"

// JWT holds configuration for local asymmetric JWT authentication. Active
// when Auth.Mode is AuthModeInternalToken (verify-only; tokens minted by
// another platform component) or AuthModeFile (file mode also issues these
// tokens). Signature validation is always on and strictly asymmetric —
// symmetric (HMAC) and unsigned ("none") algorithms are rejected.
type JWT struct {
	// Algorithm selects the signing/verification scheme. Only
	// JWTAlgorithmRS256 is accepted today (see its doc comment); empty is
	// treated as RS256 so existing deployments' config keeps working
	// unchanged. Startup fails closed on any other value rather than
	// silently falling back to RS256, so a config typo or a request for an
	// algorithm this version doesn't yet support is never silently ignored.
	Algorithm string `koanf:"algorithm"`
	// PublicKeyFile is the path to a mounted PEM-encoded RSA public key file,
	// used to verify token signatures. Required in both "internal_token" and
	// "file" modes. The key is read from disk at the point of use rather than
	// being interpolated into config at load time, so the PEM content is never
	// held in the config struct.
	PublicKeyFile string `koanf:"public_key_file"`
	// PrivateKeyFile is the path to a mounted PEM-encoded RSA private key file,
	// used to sign tokens. Required only in "file" mode, whose login endpoint
	// mints tokens; unused (and not required) in verify-only "internal_token"
	// mode. Read from disk at the point of use, never cached as content.
	PrivateKeyFile string        `koanf:"private_key_file"`
	Issuer         string        `koanf:"issuer"`
	TokenTTL       time.Duration `koanf:"token_ttl"`
}

// EffectiveAlgorithm returns the configured algorithm, defaulting to
// JWTAlgorithmRS256 when unset so existing deployments' config keeps working
// unchanged.
func (j *JWT) EffectiveAlgorithm() string {
	if j.Algorithm == "" {
		return JWTAlgorithmRS256
	}
	return j.Algorithm
}

// LoadPublicKey reads and parses the PEM-encoded RSA public key from
// PublicKeyFile. The file is read fresh on every call rather than cached,
// so PublicKeyFile is a mounted-file path, never inlined PEM content.
func (j *JWT) LoadPublicKey() (*rsa.PublicKey, error) {
	raw, err := os.ReadFile(j.PublicKeyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read auth.jwt.public_key_file %q: %w", j.PublicKeyFile, err)
	}
	pub, err := jwt.ParseRSAPublicKeyFromPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("auth.jwt.public_key_file %q must be a PEM-encoded RSA public key: %w", j.PublicKeyFile, err)
	}
	return pub, nil
}

// LoadPrivateKey reads and parses the PEM-encoded RSA private key from
// PrivateKeyFile. The file is read fresh on every call rather than cached,
// so PrivateKeyFile is a mounted-file path, never inlined PEM content.
func (j *JWT) LoadPrivateKey() (*rsa.PrivateKey, error) {
	raw, err := os.ReadFile(j.PrivateKeyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read auth.jwt.private_key_file %q: %w", j.PrivateKeyFile, err)
	}
	priv, err := jwt.ParseRSAPrivateKeyFromPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("auth.jwt.private_key_file %q must be a PEM-encoded RSA private key: %w", j.PrivateKeyFile, err)
	}
	return priv, nil
}

// WebSocket holds WebSocket-specific configuration.
type WebSocket struct {
	MaxConnections int `koanf:"max_connections"`
	// MaxConnectionsPerGateway caps the concurrent WebSocket connections one
	// gateway may hold across all of its registration tokens. -1 means unlimited
	// (the default); otherwise it must be a positive number.
	MaxConnectionsPerGateway int  `koanf:"max_connections_per_gateway"`
	ConnectionTimeout        int  `koanf:"connection_timeout"`
	RateLimitPerMin          int  `koanf:"rate_limit_per_min"`
	MetricsLogEnabled        bool `koanf:"metrics_log_enabled"`
	MetricsLogInterval       int  `koanf:"metrics_log_interval"`
}

// Database holds database-specific configuration.
type Database struct {
	// Driver supports: sqlite3, postgres/postgresql/pgx, sqlserver/mssql.
	Driver string `koanf:"driver"`
	// Path is the file path for SQLite databases.
	Path     string `koanf:"path"`
	Host     string `koanf:"host"`
	Port     int    `koanf:"port"`
	Name     string `koanf:"name"`
	User     string `koanf:"user"`
	Password string `koanf:"password"`
	SSLMode  string `koanf:"ssl_mode"`
	// SSLRootCert is the CA certificate file path used to verify the server's
	// certificate. Required when SSLMode is "verify-ca" or "verify-full".
	SSLRootCert string `koanf:"ssl_root_cert"`
	// SSLCert and SSLKey are the client certificate/key pair used for mutual
	// TLS. Optional; both must be set together or not at all.
	SSLCert         string `koanf:"ssl_cert"`
	SSLKey          string `koanf:"ssl_key"`
	MaxOpenConns    int    `koanf:"max_open_conns"`
	MaxIdleConns    int    `koanf:"max_idle_conns"`
	ConnMaxLifetime int    `koanf:"conn_max_lifetime"`
}

// Deployments holds deployment-specific configuration.
type Deployments struct {
	MaxPerAPIGateway int `koanf:"max_per_api_gateway"`
	// MaxBuildsPerAPI caps how many builds are stored per API. Preparing another
	// one at the cap first removes the API's oldest builds that no deployment
	// holds; if every build is held, the prepare is refused rather than taking a
	// build something can still be restored from. Zero or less keeps every build.
	MaxBuildsPerAPI int  `koanf:"max_builds_per_api"`
	TimeoutEnabled  bool `koanf:"timeout_enabled"`
	TimeoutInterval int  `koanf:"timeout_interval"`
	TimeoutDuration int  `koanf:"timeout_duration"`
}

// Organizations configures how new organizations are set up.
type Organizations struct {
	// CreateDefaultProject creates a project named "default" with every new organization.
	CreateDefaultProject bool `koanf:"create_default_project"`
	// CreateDefaultSubscriptionPlans creates the default subscription plans (Requests Bronze, Silver,
	// Gold and Unlimited) with every new organization.
	CreateDefaultSubscriptionPlans bool `koanf:"create_default_subscription_plans"`
}

// APIKey holds API key-specific configuration.
type APIKey struct {
	HashingAlgorithms []string `koanf:"hashing_algorithms"`
}

// Security holds cryptographic/secret-handling configuration.
type Security struct {
	// EncryptionKey is the single 32-byte key used for ALL at-rest encryption
	// (secrets, subscription tokens, WebSub HMAC secrets).
	EncryptionKey string `koanf:"encryption_key"`
	APIKey        APIKey `koanf:"api_key"`
	// WebhookSecretMaxVersions caps how many versions a webhook secret keeps
	// during rotation. Values below 2 select the default (3).
	WebhookSecretMaxVersions int `koanf:"webhook_secret_max_versions"`
}

// package-level singleton.
var (
	configFilePaths []string
	processOnce     sync.Once
	settingInstance *Server
)

// SetConfigPath configures a single config.toml path. Retained for backward
// compatibility; SetConfigPaths is the repeatable form. Must be called before the
// first GetConfig() if a config file is used.
func SetConfigPath(path string) {
	configFilePaths = []string{path}
}

// SetConfigPaths configures one or more config.toml paths, merged in order with
// last-wins precedence. Must be called before the first GetConfig() if config
// files are used.
func SetConfigPaths(paths ...string) {
	configFilePaths = paths
}

// GetConfig returns the singleton config instance, loading it on first call.
func GetConfig() *Server {
	var err error
	processOnce.Do(func() {
		settingInstance, err = LoadConfig(configFilePaths...)
	})
	if err != nil {
		panic(err)
	}
	return settingInstance
}

// defaultFileSourceAllowlist is the platform-api's default set of directories that a
// {{ file "..." }} config-interpolation token may read from. It can be overridden via
// the shared APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var (see configinterpolate.ResolveAllowlist).
var defaultFileSourceAllowlist = []string{
	"/etc/platform-api",
	"/secrets/platform-api",
}

// platformAPIConfigKey is the top-level TOML table that all Platform API
// settings live under (e.g. [platform_api], [platform_api.database]). This
// namespacing lets a Platform API config file coexist with sibling services'
// sections in a shared deployment config.
const platformAPIConfigKey = "platform_api"

// removedAuthSkipPathsKey is a config key that was removed; it is still
// recognized so a config file carrying it fails startup instead of being
// silently ignored. Path is relative to the platform_api subtree.
const removedAuthSkipPathsKey = "auth.skip_paths"

// healthDatabaseKey is the health sub-table holding the database check's settings,
// relative to the platform_api subtree.
const healthDatabaseKey = "health.database"

// movedHealthKeys are health settings that moved into the database sub-table. They are
// still recognized so a config file carrying them at the old place fails startup
// instead of being silently ignored.
var movedHealthKeys = []string{"check_timeout", "startup_wait"}

// LoadConfig loads configuration with priority: config files > defaults.
//
// configPaths is repeatable: files are merged in the order given with last-wins
// precedence (a key set in a later file overrides the same key from an earlier
// file). Merge semantics follow koanf — nested tables (maps) deep-merge, while
// list/array values are replaced wholesale, not appended. A field may be overridden
// across files with a different representation — e.g. a numeric value in the base and
// an {{ env }} token (a string) in an overlay — and still resolve, because types are
// only checked after interpolation by the weakly-typed unmarshal.
//
// Zero paths is permitted (the embeddable library API and callers supplying an
// already-built config via the platform façade rely on this) — with no files,
// only the {{ env }}-resolved defaults apply. The `platform-api` binary itself
// requires at least one -config file (enforced in cmd/main.go), so it never
// silently boots on defaults. Any path that is given must exist and parse.
func LoadConfig(configPaths ...string) (*Server, error) {
	cfg := defaultConfig()
	// Deliberately NOT koanf StrictMerge: strict merging compares the raw parsed
	// types across files, but an {{ env }} / {{ file }} interpolation token is a
	// string until it is resolved after the merge — so strict merging would reject a
	// numeric/bool field that one file sets natively and another overrides with a
	// token. Cross-file type errors are instead caught downstream by the weakly-typed
	// unmarshal and Validate.
	k := koanf.New(".")

	// Load each config file in order. Successive loads deep-merge maps and replace
	// arrays, giving last-wins precedence for keys set in more than one file.
	for _, configPath := range configPaths {
		if configPath == "" {
			// A zero-length variadic call (no files) is the legitimate "defaults
			// only" path for embedders; an explicit empty-string path (e.g. the
			// binary invoked with `-config=`) is a malformed input that must fail
			// fast rather than silently degrade to defaults — matching the other
			// loaders, which reject "" via file.Provider.
			return nil, fmt.Errorf("config path must not be empty")
		}
		if err := k.Load(file.Provider(configPath), toml.Parser()); err != nil {
			return nil, fmt.Errorf("failed to load config file %q: %w", configPath, err)
		}
	}

	// Narrow to this component's own subtree BEFORE interpolating, so a shared
	// multi-component config file (one that also carries [api_portal] or
	// [ai_workspace] sections) does not force platform-api to resolve another
	// component's {{ env }}/{{ file }} tokens — those reference env vars and
	// allowlisted paths that only exist in that other component's container, and
	// resolving them here would fail closed. Cut promotes the platform_api.*
	// children to the top level; an absent section yields an empty tree that
	// leaves cfg at its defaults, matching the pre-merge behavior.
	k = k.Cut(platformAPIConfigKey)

	// Resolve {{ env }} / {{ file }} interpolation tokens after the env+file merge
	// and before unmarshal, so any config field may pull its value from an
	// environment variable or an allowlisted file. String leaves without a "{{"
	// token pass through unchanged, so a token-free config is unaffected.
	k, err := interpolate(k)
	if err != nil {
		return nil, err
	}

	// auth.skip_paths used to be operator-configurable. It no longer is (the
	// list is a property of the product's routing, and a wrong entry is an auth
	// bypass), and unknown keys are otherwise ignored — so fail loudly rather
	// than let an operator believe a stale entry is still in effect.
	if k.Exists(removedAuthSkipPathsKey) {
		return nil, fmt.Errorf("config key %q.%s is no longer supported: the auth skip-path list is "+
			"built in and, for plugins, declared by the plugin — remove the key "+
			"(use auth.authorization.enabled to control authorization enforcement)",
			platformAPIConfigKey, removedAuthSkipPathsKey)
	}
	if err := checkHealthKeys(k); err != nil {
		return nil, err
	}

	// Subtree is already promoted to the top level by Cut, so unmarshal from the
	// root ("") rather than re-descending through platformAPIConfigKey.
	if err := k.UnmarshalWithConf("", cfg, koanf.UnmarshalConf{
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:          "koanf",
			WeaklyTypedInput: true,
			Result:           cfg,
			DecodeHook: mapstructure.ComposeDecodeHookFunc(
				stringToClientListHook,
				mapstructure.StringToSliceHookFunc(","),
				mapstructure.StringToTimeDurationHookFunc(),
				fileBasedUsersDecodeHook(),
			),
		},
	}); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// Install the configured logger as the slog default so the warnings/info logs
	// emitted below (and any package-level slog.* call in this file) use the same
	// format as the rest of the application, instead of slog's default handler.
	slog.SetDefault(logger.NewLogger(logger.Config{Level: cfg.Logging.Level, Format: cfg.Logging.Format}))

	// Unknown keys are silently dropped by the unmarshal above (ErrorUnused is not
	// set), so a config still carrying a removed setting starts cleanly with that
	// setting having no effect at all. Warn explicitly instead of leaving the
	// operator to infer it from behavior.
	warnRemovedConfigKeys(k)

	if err := validateLoggingConfig(cfg.Logging.Level, cfg.Logging.Format); err != nil {
		return nil, err
	}
	if err := validateHealthConfig(&cfg.Health); err != nil {
		return nil, err
	}
	warnHealthConfig(&cfg.Health)
	if err := validateTimeoutsConfig(&cfg.Listeners.Timeouts); err != nil {
		return nil, err
	}
	if cfg.Listeners.MaxRequestBodyBytes < 0 {
		return nil, fmt.Errorf("server.max_request_body_bytes must not be negative (got %d); use 0 to disable the cap",
			cfg.Listeners.MaxRequestBodyBytes)
	}
	// Without listing_request_timeout, the listing push gets the time of any other call.
	if cfg.APIPortalPublication.ListingRequestTimeout == 0 {
		cfg.APIPortalPublication.ListingRequestTimeout = cfg.APIPortalPublication.RequestTimeout
	}
	if err := validateAPIPortalPublicationConfig(&cfg.APIPortalPublication, cfg.Listeners.Timeouts.Write); err != nil {
		return nil, err
	}
	if err := validateGatewayRelayConfig(&cfg.GatewayRelay, cfg.Listeners.Timeouts.Write); err != nil {
		return nil, err
	}
	if err := validateDeploymentsConfig(&cfg.Deployments); err != nil {
		return nil, err
	}
	if err := validateReadOnlyConfig(&cfg.ReadOnly); err != nil { // TEMP-READ-ONLY-MODE: remove with config/readonly.go
		return nil, err
	}
	if err := validateEventHubConfig(&cfg.EventHub); err != nil {
		return nil, err
	}
	if err := validateAuthConfig(&cfg.Auth); err != nil {
		return nil, err
	}
	if err := validateWebhookConfig(&cfg.Webhook); err != nil {
		return nil, err
	}
	if err := validateAuditConfig(&cfg.Audit); err != nil {
		return nil, err
	}
	if err := validateMCPServerConfig(&cfg.MCPServer, &cfg.Auth); err != nil {
		return nil, err
	}
	if err := validateEncryptionKey(cfg.Security.EncryptionKey); err != nil {
		return nil, err
	}
	if err := validateDatabaseConfig(&cfg.Database); err != nil {
		return nil, err
	}
	if err := validateListenersConfig(&cfg.Listeners); err != nil {
		return nil, err
	}
	if err := validateCORSConfig(&cfg.Listeners.CORS); err != nil {
		return nil, err
	}
	if err := validateFeatureUsageConfig(&cfg.FeatureUsage); err != nil {
		return nil, err
	}

	return cfg, nil
}

// interpolate resolves Go template tokens ({{ env }} / {{ file }}) in the merged
// config and returns a fresh koanf instance holding the expanded values. It loads the
// expanded map into a new instance (rather than reloading into k) so no un-expanded
// leaves survive. The file-source allowlist is the platform-api default, overridable
// via the shared APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var. Resolved values are never
// logged; only reference counts are emitted at info level.
func interpolate(k *koanf.Koanf) (*koanf.Koanf, error) {
	opts := configinterpolate.Options{
		FileAllowlist: configinterpolate.ResolveAllowlist(defaultFileSourceAllowlist),
	}
	expanded, stats, err := configinterpolate.Expand(k.Raw(), opts)
	if err != nil {
		return nil, fmt.Errorf("config interpolation failed: %w", err)
	}

	// http_client.destination_guard shipped under an earlier name; a config that
	// still uses it keeps working, with a deprecation warning.
	deprecated, err := configcompat.MigrateDestinationGuard(expanded)
	if err != nil {
		return nil, err
	}
	if deprecated != "" {
		slog.Warn("Deprecated configuration key; rename it to http_client.destination_guard",
			slog.String("key", "platform_api."+deprecated))
	}

	out := koanf.New(".")
	if err := out.Load(confmap.Provider(expanded, "."), nil); err != nil {
		return nil, fmt.Errorf("failed to reload interpolated config: %w", err)
	}
	if stats.Fields > 0 {
		slog.Info("config interpolation complete",
			slog.Int("env_refs", stats.EnvRefs),
			slog.Int("file_refs", stats.FileRefs),
			slog.Int("fields", stats.Fields))
	}
	return out, nil
}

// valid32ByteKey reports whether keyStr is a 32-byte key encoded as 64 hex characters
// or base64 decoding to 32 bytes — matching utils.DeriveEncryptionKey's acceptance.
func valid32ByteKey(keyStr string) bool {
	if len(keyStr) == 64 {
		if k, err := hex.DecodeString(keyStr); err == nil && len(k) == 32 {
			return true
		}
	}
	if k, err := base64.StdEncoding.DecodeString(keyStr); err == nil && len(k) == 32 {
		return true
	}
	return false
}

// fileBasedUsersDecodeHook handles decoding auth.file.users from a JSON string
// (e.g. a {{ env }} token) in addition to the native TOML array-of-tables format.
func fileBasedUsersDecodeHook() mapstructure.DecodeHookFuncType {
	return func(f reflect.Type, t reflect.Type, data interface{}) (interface{}, error) {
		if t != reflect.TypeOf(FileBasedUsers{}) {
			return data, nil
		}
		s, ok := data.(string)
		if !ok {
			return data, nil
		}
		if s == "" {
			return FileBasedUsers{}, nil
		}
		var users FileBasedUsers
		if err := json.Unmarshal([]byte(s), &users); err != nil {
			return nil, fmt.Errorf("failed to parse auth.file.users as JSON: %w", err)
		}
		return users, nil
	}
}

// validateTimeoutsConfig rejects negative durations (net/http treats only zero as
// "no timeout"; a negative deadline would expire immediately and break every
// request) and a Read bound that would cut off header reading before ReadHeader.
func validateTimeoutsConfig(cfg *Timeouts) error {
	for _, f := range []struct {
		name  string
		value time.Duration
	}{
		{"server.timeouts.read_header", cfg.ReadHeader},
		{"server.timeouts.read", cfg.Read},
		{"server.timeouts.write", cfg.Write},
		{"server.timeouts.idle", cfg.Idle},
	} {
		if f.value < 0 {
			return fmt.Errorf("%s must not be negative (got %s); use 0 to disable the timeout", f.name, f.value)
		}
	}
	if cfg.Read > 0 && cfg.ReadHeader > cfg.Read {
		return fmt.Errorf(
			"server.timeouts.read_header (%s) must not exceed server.timeouts.read (%s): the header deadline would never be reached",
			cfg.ReadHeader, cfg.Read,
		)
	}
	return nil
}

// validateAPIPortalPublicationConfig rejects limits that cannot work together. writeTimeout
// is the server's response deadline; zero means it is disabled.
func validateAPIPortalPublicationConfig(cfg *APIPortalPublication, writeTimeout time.Duration) error {
	for _, f := range []struct {
		name  string
		value time.Duration
	}{
		{"api_portal_publication.request_timeout", cfg.RequestTimeout},
		{"api_portal_publication.listing_request_timeout", cfg.ListingRequestTimeout},
		{"api_portal_publication.content_request_timeout", cfg.ContentRequestTimeout},
		{"api_portal_publication.overall_timeout", cfg.OverallTimeout},
	} {
		if f.value <= 0 {
			return fmt.Errorf("%s must be greater than zero (got %s)", f.name, f.value)
		}
	}
	if cfg.MaxRetries < 0 {
		return fmt.Errorf("api_portal_publication.max_retries must not be negative (got %d)", cfg.MaxRetries)
	}
	if cfg.RetryBackoff < 0 {
		return fmt.Errorf("api_portal_publication.retry_backoff must not be negative (got %s)", cfg.RetryBackoff)
	}
	if cfg.ListingRequestTimeout < cfg.RequestTimeout {
		return fmt.Errorf(
			"api_portal_publication.listing_request_timeout (%s) must not be shorter than api_portal_publication.request_timeout (%s)",
			cfg.ListingRequestTimeout, cfg.RequestTimeout,
		)
	}
	if cfg.ContentRequestTimeout < cfg.RequestTimeout {
		return fmt.Errorf(
			"api_portal_publication.content_request_timeout (%s) must not be shorter than api_portal_publication.request_timeout (%s)",
			cfg.ContentRequestTimeout, cfg.RequestTimeout,
		)
	}
	if worst := cfg.PublishWorstCase(); cfg.OverallTimeout < worst {
		return fmt.Errorf(
			"api_portal_publication.overall_timeout (%s) is shorter than the worst case of a publish with these limits (%s): raise it or lower the attempt timeouts, retries or backoff",
			cfg.OverallTimeout, worst,
		)
	}
	if writeTimeout > 0 && cfg.OverallTimeout >= writeTimeout {
		return fmt.Errorf(
			"api_portal_publication.overall_timeout (%s) must be shorter than server.timeouts.write (%s), or the response is cut off before the deadline can report a failure",
			cfg.OverallTimeout, writeTimeout,
		)
	}
	return nil
}

// validateGatewayRelayConfig rejects a relay without bounds, or one the server's
// write timeout would cut off. allow_hosts is parsed when the relay is built.
func validateGatewayRelayConfig(cfg *GatewayRelay, writeTimeout time.Duration) error {
	if cfg.RequestTimeout <= 0 {
		return fmt.Errorf("gateway_relay.request_timeout must be greater than zero (got %s)", cfg.RequestTimeout)
	}
	for _, f := range []struct {
		name  string
		value int64
	}{
		{"gateway_relay.max_request_bytes", cfg.MaxRequestBytes},
		{"gateway_relay.max_response_bytes", cfg.MaxResponseBytes},
		{"gateway_relay.max_concurrent", int64(cfg.MaxConcurrent)},
	} {
		if f.value <= 0 {
			return fmt.Errorf("%s must be greater than zero (got %d)", f.name, f.value)
		}
	}
	if cfg.MaxPending < 0 {
		return fmt.Errorf("gateway_relay.max_pending must not be negative (got %d)", cfg.MaxPending)
	}
	if cfg.CAFile != "" && cfg.TLSSkipVerify {
		return fmt.Errorf("gateway_relay.ca_file and gateway_relay.tls_skip_verify are mutually exclusive")
	}
	if writeTimeout > 0 && cfg.RequestTimeout >= writeTimeout {
		return fmt.Errorf(
			"gateway_relay.request_timeout (%s) must be shorter than server.timeouts.write (%s), or the response is cut off before the relay can report a failure",
			cfg.RequestTimeout, writeTimeout,
		)
	}
	return nil
}

// validateAuthConfig validates the selected auth mode and the section that mode
// activates, plus the authorization section that applies in every mode. Modes
// are mutually exclusive by construction: auth.mode is a single discriminator,
// so conflicting-mode configurations are inexpressible and only the active
// mode's section is validated.
func validateAuthConfig(auth *Auth) error {
	for _, p := range auth.SkipPaths {
		if err := ValidateAuthSkipPath(p); err != nil {
			return fmt.Errorf("invalid entry in auth.skip_paths: %w", err)
		}
	}

	if err := validateAuthModeConfig(auth); err != nil {
		return err
	}

	if err := validateServiceAccountConfig(auth); err != nil {
		return err
	}

	// Authorization is validated outside the mode switch, not inside any one
	// mode's branch: it applies in every authentication mode.
	return validateAuthorizationConfig(&auth.Authorization, &auth.ClaimMappings)
}

func validateAuthModeConfig(auth *Auth) error {
	switch auth.Mode {
	case AuthModeInternalToken:
		if auth.InternalToken.SkipValidation {
			// No key material needed — startup warning emitted in server.go.
			return nil
		}
		// Verify-only: a public key is sufficient (tokens are minted elsewhere).
		return validateJWTConfig(&auth.JWT, false)
	case AuthModeFile:
		// File mode also mints tokens, so it additionally needs a signing key.
		if err := validateJWTConfig(&auth.JWT, true); err != nil {
			return err
		}
		// TokenTTL only matters in file mode: the login endpoint mints tokens
		// itself here, whereas in plain "internal_token" mode tokens are minted
		// elsewhere and their expiry is whatever "exp" claim the issuer set.
		if auth.JWT.TokenTTL <= 0 {
			return fmt.Errorf("Auth.JWT.TokenTTL must be a positive duration when auth.mode is %q "+
				"(set auth.jwt.token_ttl, e.g. \"8h\")", AuthModeFile)
		}
		return validateFileBasedConfig(&auth.File, &auth.Authorization)
	case AuthModeIDP:
		return validateIDPConfig(&auth.IDP)
	default:
		return fmt.Errorf("auth.mode must be %q, %q, or %q (got %q)", AuthModeInternalToken, AuthModeFile, AuthModeIDP, auth.Mode)
	}
}

// validateServiceAccountConfig checks [auth.service_account]. A half-configured
// signing key or a shared issuer would surface as a 401 long after startup.
func validateServiceAccountConfig(auth *Auth) error {
	sa := &auth.ServiceAccount
	if !sa.Enabled {
		return nil
	}
	if sa.TokenTTL <= 0 {
		return fmt.Errorf("auth.service_account.token_ttl must be a positive duration")
	}
	if strings.TrimSpace(sa.Audience) == "" {
		return fmt.Errorf("auth.service_account.audience must not be blank")
	}
	// The jitter adds rand.N(poll_interval/2), which panics on zero.
	if sa.Revocation.PollInterval <= 0 || sa.Revocation.PollInterval/2 == 0 {
		return fmt.Errorf("auth.service_account.revocation.poll_interval must be a positive duration of at least 2ns")
	}
	// An account's roles are checked against this file; without it none can be created.
	if strings.TrimSpace(auth.Authorization.RoleToScopeMapping) == "" {
		return fmt.Errorf("auth.authorization.role_to_scope_mapping is required when service accounts are enabled")
	}

	return validateServiceAccountSigning(auth)
}

// ValidateAuthSkipPath rejects a skip-path entry that would widen the auth
// bypass beyond the narrow, specific prefix a skip path is meant to be.
// Skip-path matching is a segment-boundary prefix match, so "" or "/" would
// disable authentication and scope enforcement for every route on the server
// (GO-AUTH-004/GO-AUTH-011) — that must fail startup, not silently pass every
// request through. It is applied to both config-sourced entries and the
// prefixes plugins contribute, so neither source can drift from the other.
func ValidateAuthSkipPath(path string) error {
	switch {
	case path == "":
		return fmt.Errorf("path is empty, which matches every request")
	case path == "/":
		return fmt.Errorf("path is the root prefix, which matches every request")
	case !strings.HasPrefix(path, "/"):
		return fmt.Errorf("path %q must start with %q", path, "/")
	case strings.Contains(path, ".."):
		return fmt.Errorf("path %q must not contain %q", path, "..")
	}
	return nil
}

// validateJWTConfig verifies the local asymmetric JWT key material is present
// and readable. The RSA public key verifies token signatures and is required
// in both the "internal_token" and "file" auth modes. When requireSigningKey
// is true (file mode, which mints tokens at its login endpoint) the RSA
// private key is also required and must form a matching pair with the public
// key. Keys are mounted files, read fresh here rather than cached: a missing
// path, an unreadable file, or malformed material all fail startup. Only
// asymmetric RSA keys are accepted, so symmetric (HMAC) verification is
// structurally impossible.
func validateJWTConfig(jwtCfg *JWT, requireSigningKey bool) error {
	if jwtCfg.EffectiveAlgorithm() != JWTAlgorithmRS256 {
		return fmt.Errorf("Auth.JWT.Algorithm must be %q (got %q) — see JWTAlgorithmRS256's doc comment "+
			"for the tracked PQC migration adding further accepted values", JWTAlgorithmRS256, jwtCfg.Algorithm)
	}
	if jwtCfg.PublicKeyFile == "" {
		return fmt.Errorf("Auth.JWT.PublicKeyFile is required when auth.mode is %q or %q "+
			"(set auth.jwt.public_key_file to the path of a mounted PEM-encoded RSA public key)",
			AuthModeInternalToken, AuthModeFile)
	}
	pub, err := jwtCfg.LoadPublicKey()
	if err != nil {
		return fmt.Errorf("invalid Auth.JWT.PublicKeyFile: %w", err)
	}

	if !requireSigningKey {
		return nil
	}

	if jwtCfg.PrivateKeyFile == "" {
		return fmt.Errorf("Auth.JWT.PrivateKeyFile is required when auth.mode is %q "+
			"(set auth.jwt.private_key_file to the path of a mounted PEM-encoded RSA private key)",
			AuthModeFile)
	}
	priv, err := jwtCfg.LoadPrivateKey()
	if err != nil {
		return fmt.Errorf("invalid Auth.JWT.PrivateKeyFile: %w", err)
	}
	if !priv.PublicKey.Equal(pub) {
		return fmt.Errorf("Auth.JWT.PrivateKeyFile and Auth.JWT.PublicKeyFile must be a matching RSA key pair")
	}
	return nil
}

// validateEncryptionKey verifies the at-rest encryption key.
// A missing or malformed key fails startup.
func validateEncryptionKey(key string) error {
	if key == "" {
		return fmt.Errorf("EncryptionKey is required (set encryption_key in config via " +
			"{{ env }}/{{ file }}")
	}
	if !valid32ByteKey(key) {
		return fmt.Errorf("invalid EncryptionKey: must be 64 hex characters or " +
			"base64 decoding to 32 bytes")
	}
	return nil
}

// validateLoggingConfig rejects a logging.level/logging.format typo at startup
// instead of silently falling back to logger.NewLogger's default (info/json),
// which would leave an operator's requested verbosity or encoding silently
// ignored. The level is matched case-insensitively (canonical form is lowercase).
func validateLoggingConfig(level, format string) error {
	switch strings.ToLower(level) {
	case "debug", "info", "warn", "warning", "error":
	default:
		return fmt.Errorf("logging.level must be one of \"debug\", \"info\", \"warn\", or \"error\" (got %q)", level)
	}
	switch strings.ToLower(format) {
	case "text", "json":
	default:
		return fmt.Errorf("logging.format must be \"text\" or \"json\" (got %q)", format)
	}
	return nil
}

// healthProbeTimeout is the timeout of the Helm chart's readiness and startup probes;
// a check timeout at or above it lets the probe give up before the check answers.
const healthProbeTimeout = 3 * time.Second

// maxFailureWindow bounds failure_window. The window keeps one bucket per second, so a
// very long window would allocate a large amount of memory at startup.
const maxFailureWindow = time.Hour

// ApplyHealthDefaults fills every unset (zero) health setting with its default. The
// config loader applies defaults on its own; this is for a config built in code, such as
// one passed to the platform package's WithConfig, which may predate the health
// settings. Zero is never a valid value for these settings, so no explicit choice is
// overwritten.
func ApplyHealthDefaults(cfg *Health) {
	def := defaultConfig().Health
	if cfg.CacheTTL == 0 {
		cfg.CacheTTL = def.CacheTTL
	}
	db, defDB := &cfg.Database, def.Database
	for _, f := range []struct{ value, def *time.Duration }{
		{&db.CheckTimeout, &defDB.CheckTimeout},
		{&db.StartupWait, &defDB.StartupWait},
		{&db.FailureWindow, &defDB.FailureWindow},
		{&db.IdlePeriod, &defDB.IdlePeriod},
		{&db.PoolWaitLimit, &defDB.PoolWaitLimit},
	} {
		if *f.value == 0 {
			*f.value = *f.def
		}
	}
	if db.FailureRatio == 0 {
		db.FailureRatio = defDB.FailureRatio
	}
	if db.PoolSaturation == 0 {
		db.PoolSaturation = defDB.PoolSaturation
	}
	if db.MinAttempts == 0 {
		db.MinAttempts = defDB.MinAttempts
	}
}

// ValidateHealth rejects out-of-range health settings and an invalid allowed-clients
// list, the same way the config loader does.
func ValidateHealth(cfg *Health) error {
	return validateHealthConfig(cfg)
}

// validateHealthConfig rejects out-of-range health settings and an invalid
// allowed-clients list at startup. Every message names the full key.
func validateHealthConfig(cfg *Health) error {
	const prefix = "platform_api.health."
	const dbPrefix = prefix + "database."
	db := &cfg.Database
	for _, f := range []struct {
		key   string
		value time.Duration
	}{
		{prefix + "cache_ttl", cfg.CacheTTL},
		{dbPrefix + "check_timeout", db.CheckTimeout},
		{dbPrefix + "startup_wait", db.StartupWait},
		{dbPrefix + "failure_window", db.FailureWindow},
		{dbPrefix + "idle_period", db.IdlePeriod},
		{dbPrefix + "pool_wait_limit", db.PoolWaitLimit},
	} {
		if f.value <= 0 {
			return fmt.Errorf("%s must be > 0 (got %s)", f.key, f.value)
		}
	}
	for _, f := range []struct {
		key   string
		value float64
	}{
		{dbPrefix + "failure_ratio", db.FailureRatio},
		{dbPrefix + "pool_saturation", db.PoolSaturation},
	} {
		if math.IsNaN(f.value) || f.value <= 0 || f.value > 1 {
			return fmt.Errorf("%s must be > 0 and <= 1 (got %g)", f.key, f.value)
		}
	}
	if db.MinAttempts < 1 {
		return fmt.Errorf("%smin_attempts must be >= 1 (got %d)", dbPrefix, db.MinAttempts)
	}
	if db.FailureWindow > maxFailureWindow {
		return fmt.Errorf("%sfailure_window must be <= %s (got %s)", dbPrefix, maxFailureWindow, db.FailureWindow)
	}
	if db.FailureWindow < cfg.CacheTTL {
		return fmt.Errorf("%sfailure_window must be >= %scache_ttl (got %s < %s)",
			dbPrefix, prefix, db.FailureWindow, cfg.CacheTTL)
	}
	if db.IdlePeriod > db.FailureWindow {
		return fmt.Errorf("%sidle_period must be <= %sfailure_window (got %s > %s)",
			dbPrefix, dbPrefix, db.IdlePeriod, db.FailureWindow)
	}
	if _, err := health.ParseAllowedClients("platform_api.health", cfg.AllowedClients); err != nil {
		return err
	}
	return nil
}

// warnHealthConfig warns about health settings that are valid but likely to misbehave
// with the shipped deployment defaults.
func warnHealthConfig(cfg *Health) {
	if cfg.Database.CheckTimeout >= healthProbeTimeout {
		slog.Warn("database health check timeout is at or above the Helm chart's readiness and startup probe timeout, so those probes may give up before the check completes; raise the probes' timeoutSeconds above it",
			slog.Duration("check_timeout", cfg.Database.CheckTimeout),
			slog.Duration("probe_timeout", healthProbeTimeout))
	}
}

// validateDatabaseConfig fails closed when the selected driver's required
// connection fields are missing, rather than surfacing an opaque driver-level
// connection error only once the server tries to open the database.
func validateDatabaseConfig(cfg *Database) error {
	driver := strings.ToLower(cfg.Driver)
	switch driver {
	case "sqlite3", "postgres", "postgresql", "pgx", "sqlserver", "mssql":
	default:
		return fmt.Errorf("database.driver must be one of \"sqlite3\", \"postgres\", \"postgresql\", \"pgx\", "+
			"\"sqlserver\", or \"mssql\" (got %q)", cfg.Driver)
	}
	if driver == "sqlite3" {
		return nil
	}
	if cfg.Host == "" {
		return fmt.Errorf("database.host is required when database.driver is %q", cfg.Driver)
	}
	if cfg.Port <= 0 || cfg.Port > 65535 {
		return fmt.Errorf("database.port must be between 1 and 65535 when database.driver is %q (got %d)", cfg.Driver, cfg.Port)
	}
	if cfg.Name == "" {
		return fmt.Errorf("database.name is required when database.driver is %q", cfg.Driver)
	}
	if cfg.User == "" {
		return fmt.Errorf("database.user is required when database.driver is %q", cfg.Driver)
	}
	switch cfg.SSLMode {
	case "", "disable", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("database.ssl_mode must be \"disable\", \"require\", \"verify-ca\", or \"verify-full\" (got %q)", cfg.SSLMode)
	}
	if (cfg.SSLMode == "verify-ca" || cfg.SSLMode == "verify-full") && cfg.SSLRootCert == "" {
		return fmt.Errorf("database.ssl_root_cert is required when database.ssl_mode is %q", cfg.SSLMode)
	}
	if (cfg.SSLCert == "") != (cfg.SSLKey == "") {
		return fmt.Errorf("database.ssl_cert and database.ssl_key must both be set together, or both left empty")
	}
	return nil
}

// validateListenersConfig rejects an out-of-range port on either listener and
// a port collision when both listeners are enabled, rather than failing at
// bind time with a generic "address already in use" error.
func validateListenersConfig(l *ServerListeners) error {
	if l.HTTP.Enabled && (l.HTTP.Port <= 0 || l.HTTP.Port > 65535) {
		return fmt.Errorf("server.http.port must be between 1 and 65535 (got %d)", l.HTTP.Port)
	}
	if l.HTTPS.Enabled && (l.HTTPS.Port <= 0 || l.HTTPS.Port > 65535) {
		return fmt.Errorf("server.https.port must be between 1 and 65535 (got %d)", l.HTTPS.Port)
	}
	if l.HTTP.Enabled && l.HTTPS.Enabled && l.HTTP.Port == l.HTTPS.Port {
		return fmt.Errorf("server.http.port and server.https.port must differ when both listeners are enabled (both are %d)", l.HTTP.Port)
	}
	if l.HTTPS.Enabled {
		if err := ValidateHTTPSTLSVersions(l.HTTPS.MinimumProtocolVersion, l.HTTPS.MaximumProtocolVersion); err != nil {
			return fmt.Errorf("server.https: %w", err)
		}
		if _, err := ParseHTTPSCiphers(l.HTTPS.Ciphers); err != nil {
			return fmt.Errorf("server.https.ciphers: %w", err)
		}
		if _, err := ParseHTTPSEcdhCurves(l.HTTPS.EcdhCurves); err != nil {
			return fmt.Errorf("server.https.ecdh_curves: %w", err)
		}
	}
	if err := l.NetworkSecurity.AccessControl.GuardConfig().Validate(); err != nil {
		return fmt.Errorf("server.network_security.access_control: %w", err)
	}
	if l.WebSocket.MaxConnectionsPerGateway == 0 || l.WebSocket.MaxConnectionsPerGateway < -1 {
		return fmt.Errorf("server.websocket.max_connections_per_gateway must be -1 (unlimited) or positive (got %d)", l.WebSocket.MaxConnectionsPerGateway)
	}
	return nil
}

// validateCORSConfig rejects a wildcard origin: CORS.AllowedOrigins is used
// for credentialed cross-origin requests, and wildcard origins cannot be
// combined with credentials without opening a cross-tenant exploit path.
func validateCORSConfig(c *CORS) error {
	for _, o := range c.AllowedOrigins {
		if o == "*" {
			return fmt.Errorf("cors.allowed_origins must not contain \"*\" (wildcard origins cannot be combined with credentialed requests)")
		}
	}
	return nil
}

func validateIDPConfig(idp *IDP) error {
	if idp.JWKSUrl == "" {
		return fmt.Errorf("auth.mode=%q requires auth.idp.jwks_url to be configured", AuthModeIDP)
	}
	if len(idp.Issuer) == 0 {
		return fmt.Errorf("auth.mode=%q requires auth.idp.issuer to be configured", AuthModeIDP)
	}
	return nil
}

// validateAuthorizationConfig validates the [auth.authorization] section. It is
// checked in every auth mode: role-based authorization is equally meaningful
// against a locally-verified token as against a JWKS-verified one, so its
// validity must not depend on which authentication mode is active.
func validateAuthorizationConfig(authz *Authorization, claimMappings *ClaimMappings) error {
	switch authz.Mode {
	case AuthzModeScope, AuthzModeRole:
	default:
		return fmt.Errorf("auth.authorization.mode must be %q or %q (got %q)", AuthzModeScope, AuthzModeRole, authz.Mode)
	}
	if authz.Mode == AuthzModeRole {
		if claimMappings.Roles == "" {
			return fmt.Errorf("auth.authorization.mode=%s requires auth.claim_mappings.roles to be configured", AuthzModeRole)
		}
		// Without a mapping file, role names would be used verbatim as scope
		// values — an operator's IDP role would have to happen to be spelled
		// exactly like a platform scope, so silently accepting an empty path
		// means authorization that denies everything (or, for a role named after
		// a scope, grants unintentionally). Require the mapping explicitly.
		if authz.RoleToScopeMapping == "" {
			return fmt.Errorf("auth.authorization.mode=%s requires auth.authorization.role_to_scope_mapping to be configured", AuthzModeRole)
		}
	}
	return nil
}

func validateFileBasedConfig(cfg *FileBased, authz *Authorization) error {
	if cfg.Organization.ID == "" {
		return fmt.Errorf("auth.mode=%q requires auth.file.organization.id to be configured", AuthModeFile)
	}
	if cfg.Organization.DisplayName == "" {
		return fmt.Errorf("auth.mode=%q requires auth.file.organization.display_name to be configured", AuthModeFile)
	}
	if len(cfg.Users) == 0 {
		return fmt.Errorf("auth.mode=%q requires at least one user in auth.file.users", AuthModeFile)
	}
	for i, u := range cfg.Users {
		if u.Username == "" {
			return fmt.Errorf("auth.file.users[%d]: username is required (set it in config via {{ env }}/{{ file }})", i)
		}
		// The prefix is reserved for service-account subjects.
		if strings.HasPrefix(u.Username, constants.ServiceAccountSubPrefix) {
			return fmt.Errorf("auth.file.users[%d]: username must not start with %q (reserved for service accounts)",
				i, constants.ServiceAccountSubPrefix)
		}
		if u.PasswordHash == "" {
			return fmt.Errorf("auth.file.users[%d] (%s): password_hash is required (set it in config via {{ env }}/{{ file }})", i, u.Username)
		}
		// The roles are the user's whole grant, so a user without any is
		// authenticated and then authorized for nothing — a login that succeeds and
		// then fails every request. Reject it at startup instead of issuing a token
		// with an empty scope claim. An entry that is present but blank is the same
		// mistake spelled differently, so reject it here rather than letting it
		// expand to nothing later.
		if len(u.Roles) == 0 {
			return fmt.Errorf("auth.file.users[%d] (%s): roles is required — name at least one role from auth.authorization.role_to_scope_mapping", i, u.Username)
		}
		for j, role := range u.Roles {
			if role == "" {
				return fmt.Errorf("auth.file.users[%d] (%s): roles[%d] is empty — name a role from auth.authorization.role_to_scope_mapping", i, u.Username, j)
			}
		}
		// The roles are expanded from the mapping file at login, so without the
		// file they grant nothing.
		if authz.RoleToScopeMapping == "" {
			return fmt.Errorf("auth.file.users[%d] (%s): roles %v require auth.authorization.role_to_scope_mapping to be configured",
				i, u.Username, u.Roles)
		}
	}
	return nil
}

// validateWebhookConfig validates and fills defaults for the webhook receiver config.
// It is a no-op when the webhook is disabled.
// checkHealthKeys fails on a health setting still at its old place and on any key in the
// health table or its database sub-table that is not a known setting, so neither a stale
// nor a misspelled setting is silently ignored; a misspelled allowed_clients would
// otherwise leave the health endpoints open to every client. Removed health settings
// stay accepted, with the warning warnRemovedConfigKeys gives. Other unknown keys keep
// the loader's usual leniency.
func checkHealthKeys(k *koanf.Koanf) error {
	for _, key := range movedHealthKeys {
		if k.Exists("health." + key) {
			return fmt.Errorf("%s.health.%s has moved to %s.%s.%s",
				platformAPIConfigKey, key, platformAPIConfigKey, healthDatabaseKey, key)
		}
	}
	knownHealth := koanfKeys(reflect.TypeFor[Health]())
	for removed := range removedConfigKeys {
		if key, ok := strings.CutPrefix(removed, "health."); ok {
			knownHealth[key] = true
		}
	}
	for _, table := range []struct {
		path  string
		known map[string]bool
	}{
		{"health", knownHealth},
		{healthDatabaseKey, koanfKeys(reflect.TypeFor[HealthDatabase]())},
	} {
		for _, key := range slices.Sorted(maps.Keys(k.Cut(table.path).Raw())) {
			if !table.known[key] {
				return fmt.Errorf("%s.%s: unknown key %q", platformAPIConfigKey, table.path, key)
			}
		}
	}
	return nil
}

// koanfKeys returns the koanf tag names of a struct type's fields.
func koanfKeys(t reflect.Type) map[string]bool {
	keys := make(map[string]bool, t.NumField())
	for i := range t.NumField() {
		if tag := t.Field(i).Tag.Get("koanf"); tag != "" {
			keys[tag] = true
		}
	}
	return keys
}

// removedConfigKeys maps a config key that no longer exists to the guidance shown
// when it is still present. Keys are relative to the platform_api subtree, matching
// the koanf tree after Cut. Add an entry whenever a setting is dropped: the
// unmarshal ignores unknown keys, so without this a stale setting is inert and
// silent, and an operator has no way to tell it stopped doing anything.
var removedConfigKeys = map[string]string{
	"webhook.private_key_path": "webhook payload fields are now encrypted with a key derived from webhook.secret " +
		"instead of an RSA key pair; this setting has no effect and the PEM file/mount it points to can be deleted",
	"deployments.transitional_status_enabled": "a deployment is now always treated as transitional until the gateway " +
		"acknowledges it, so there is nothing left to toggle; this setting has no effect and can be deleted " +
		"(deployments.timeout_duration bounds how long an unacknowledged deployment waits before being marked FAILED)",
	"health.log_file":        removedHealthLogGuidance,
	"health.log_max_size_mb": removedHealthLogGuidance,
	"health.log_max_files":   removedHealthLogGuidance,
	"health.backoff_initial": removedHealthLogGuidance,
	"health.backoff_max":     removedHealthLogGuidance,
}

// removedHealthLogGuidance is shown for the health log settings, which no longer exist.
const removedHealthLogGuidance = "health check failures and recoveries are now logged once per change of state to " +
	"the main log on stdout, with no separate log file or repeated lines; this setting has no effect and can be deleted"

// warnRemovedConfigKeys logs a warning for each removed key still present in the
// loaded config. It deliberately warns rather than failing: the removed setting is
// inert, the service is fully functional without it, and refusing to start would
// break an otherwise-working deployment on upgrade.
func warnRemovedConfigKeys(k *koanf.Koanf) {
	for key, guidance := range removedConfigKeys {
		if k.Exists(key) {
			slog.Warn("ignoring removed configuration key",
				"key", platformAPIConfigKey+"."+key,
				"detail", guidance)
		}
	}
}

func validateWebhookConfig(w *Webhook) error {
	if !w.Enabled {
		return nil
	}
	if w.Secret == "" {
		return fmt.Errorf("webhook.enabled=true requires webhook.secret to be configured")
	}
	if w.SignatureTolerance <= 0 {
		w.SignatureTolerance = 5 * time.Minute
	}
	if w.MaxBodySize <= 0 {
		w.MaxBodySize = 1 << 20 // 1 MiB
	}
	if w.SignatureHeader == "" {
		w.SignatureHeader = "X-Api-Portal-Signature"
	}
	return nil
}

func validateEventHubConfig(e *EventHub) error {
	if e.PollInterval <= 0 {
		return fmt.Errorf("event_hub.poll_interval must be a positive duration (got %s)", e.PollInterval)
	}
	if e.CleanupInterval <= 0 {
		return fmt.Errorf("event_hub.cleanup_interval must be a positive duration (got %s)", e.CleanupInterval)
	}
	if e.RetentionPeriod <= 0 {
		return fmt.Errorf("event_hub.retention_period must be a positive duration (got %s)", e.RetentionPeriod)
	}
	return nil
}

func validateDeploymentsConfig(cfg *Deployments) error {
	if !cfg.TimeoutEnabled {
		return nil
	}
	if cfg.TimeoutInterval <= 0 {
		return fmt.Errorf("deployments.timeout_interval must be a positive integer (got %d)", cfg.TimeoutInterval)
	}
	if cfg.TimeoutDuration <= 0 {
		return fmt.Errorf("deployments.timeout_duration must be a positive integer (got %d)", cfg.TimeoutDuration)
	}
	return nil
}
