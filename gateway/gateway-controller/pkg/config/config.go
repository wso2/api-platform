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

package config

import (
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	toml "github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	"github.com/wso2/api-platform/common/collector"
	"github.com/wso2/api-platform/common/configcompat"
	"github.com/wso2/api-platform/common/configinterpolate"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/health"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/templateengine/funcs"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/vault"
	"github.com/wso2/api-platform/httpkit/netguard"
)

const (
	// DefaultLuaScriptPath is the default path for request transformation lua script
	DefaultLuaScriptPath = "./lua/request_transformation.lua"
)

// defaultFileSourceAllowlist is the gateway-controller's default set of directories
// that a {{ file "..." }} config-interpolation token may read from. It can be
// overridden via the shared APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var
// (see configinterpolate.ResolveAllowlist).
var defaultFileSourceAllowlist = []string{
	"/etc/gateway-controller",
	"/secrets/gateway-controller",
}

// Config holds all configuration for the gateway-controller
type Config struct {
	Controller           Controller             `koanf:"controller"`
	Router               RouterConfig           `koanf:"router"`
	PolicyEngine         map[string]interface{} `koanf:"policy_engine"`
	PolicyConfigurations map[string]interface{} `koanf:"policy_configurations"`
	Collector            CollectorConfig        `koanf:"collector"`
	Analytics            AnalyticsConfig        `koanf:"analytics"`
	TrafficLogging       TrafficLoggingConfig   `koanf:"traffic_logging"`
	TracingConfig        TracingConfig          `koanf:"tracing"`
	APIKey               APIKeyConfig           `koanf:"api_key"`
	// Subscriptions controls application-level subscription behaviour for APIs.
	// When nil, subscription validation system policy remains disabled.
	Subscriptions    *SubscriptionsConfig   `koanf:"subscriptions"`
	ImmutableGateway ImmutableGatewayConfig `koanf:"immutable_gateway"`
	MCP              MCPConfig              `koanf:"mcp"`
	Signing          SigningConfig          `koanf:"signing"`
	AICost           AICostConfig           `koanf:"ai_cost"`
	// migrate:next added/compatible
	//   New [redis] keys. Used only with cost tracking or budgets on; off (the default)
	//   keeps the counters in the controller's memory.
	Redis RedisConfig `koanf:"redis"`
}

// AICostConfig is the [ai_cost] section: cost tracking and budgets,
// each with its own switch. Budget spend is kept in the shared counters; cost
// tracking counts cost there too with Redis ([redis]), and otherwise in the controller
// process's memory; the totals are sent to the control plane.
type AICostConfig struct {
	Tracking AICostTrackingConfig `koanf:"tracking"`
	Budgets  BudgetsConfig        `koanf:"budgets"`
}

// AnyEnabled reports whether cost tracking or budgets is on: either one places the AI cost
// system policy and llm-cost on LLM routes and needs model prices.
func (c AICostConfig) AnyEnabled() bool {
	return c.Budgets.Enabled || c.Tracking.Enabled
}

// AICostTrackingConfig is the [ai_cost.tracking] section. Enabled counts what
// every LLM request costs, per month and per project, agent, API key, user, provider and
// model, and reports it to the control plane, independently of budget enforcement. Off by
// default: it places the AI cost system policy (and llm-cost) on every LLM route.
type AICostTrackingConfig struct {
	// migrate:next added/compatible
	//   New. Off (the default) counts nothing and adds no policy to any route.
	Enabled bool `koanf:"enabled"`
}

// SigningConfig is the controller's view of the shared [signing] section. The
// signing keys themselves are read by the policy engine; the controller only
// decides whether the gateway JWKS endpoint (constants.GatewayJWKSPath) exists.
type SigningConfig struct {
	// JWKSEndpointEnabled adds the gateway JWKS route to every virtual host and
	// reserves its path. Disable it when the path must stay free — typically
	// because an API deployed before the endpoint existed already serves it.
	// Signing itself is unaffected: policies still sign with the [signing]
	// keys, and receivers then need the public keys some other way.
	JWKSEndpointEnabled bool `koanf:"jwks_endpoint_enabled"`
}

// MCPConfig holds configuration for MCP (Model Context Protocol) proxies.
type MCPConfig struct {
	// AppendResourcePathToBackend preserves the legacy behaviour where the "/mcp"
	// gateway resource path is appended to the MCP backend upstream path. Older
	// gateway versions forwarded a request for "<context>/mcp" to "<upstream>/mcp".
	// The current default forwards to exactly the configured upstream path (the
	// upstream is expected to be the full MCP endpoint URL). Enable this only if
	// existing MCP API definitions rely on the "/mcp" suffix being appended to the
	// backend.
	AppendResourcePathToBackend bool `koanf:"append_resource_path_to_backend"`
}

// CollectorConfig holds the data-collection ("collector") configuration. The
// collector is the shared capture pipeline (the analytics system policy plus the
// Envoy→policy-engine ALS transport) that gathers request/response headers and
// bodies. It underpins every consumer of that data (analytics and traffic logging)
// and is implicitly active whenever a consumer is enabled — see
// Config.IsCollectorEnabled. This section tunes capture and transport; it has no
// on/off flag of its own.
type CollectorConfig struct {
	// RequestBody / ResponseBody capture request/response bodies into the
	// collected event.
	RequestBody  bool `koanf:"request_body"`
	ResponseBody bool `koanf:"response_body"`
	// RequestHeaders / ResponseHeaders, when true, make the collector
	// capture ALL request / response headers, so every API's headers flow into
	// the collected event without attaching a per-API header policy.
	RequestHeaders  bool `koanf:"request_headers"`
	ResponseHeaders bool `koanf:"response_headers"`
	// IgnorePathPrefixes lists request path prefixes for which the collector
	// produces no analytics event and no traffic-log line at all, as if the
	// collector were disabled for that one request (e.g. health-check or
	// metrics-scrape endpoints). Enforced by attaching an Envoy AccessLogFilter
	// to the ALS access log (see xds.buildIgnorePathsAccessLogFilter) — Envoy
	// itself never emits the log entry for a matching path, so the policy-engine
	// never receives the request at all. Matched case-sensitively by prefix.
	IgnorePathPrefixes []string `koanf:"ignore_path_prefixes"`
	// Server tunes the Envoy→policy-engine gRPC access-log (ALS)
	// transport that ships collected data. It is part of the collector and is
	// configured under the shared [collector.server] section (the policy-engine reads
	// the same section to configure its receiving ALS server).
	Server GRPCEventServerConfig `koanf:"server"`
}

// AnalyticsConfig holds analytics configuration
type AnalyticsConfig struct {
	Enabled           bool                      `koanf:"enabled"`
	EnabledPublishers []string                  `koanf:"enabled_publishers"`
	Publishers        AnalyticsPublishersConfig `koanf:"publishers"`
	// GRPCEventServerCfg is a deprecated alias. ALS transport tuning moved to
	// [collector.server]; when set here it is migrated onto the collector during
	// validation (with a warning). Prefer [collector.server].
	GRPCEventServerCfg GRPCEventServerConfig `koanf:"grpc_event_server"`
	// AllowPayloads, SendRequestBody and SendResponseBody are deprecated aliases.
	// Body/header capture now lives under [collector]. When set, these are mapped
	// onto collector.request_body / collector.response_body during
	// validation (with a warning) for backward compatibility. Prefer the
	// [collector] fields directly.
	AllowPayloads    bool `koanf:"allow_payloads"`
	SendRequestBody  bool `koanf:"send_request_body"`
	SendResponseBody bool `koanf:"send_response_body"`
}

// TrafficLoggingConfig mirrors the policy-engine's stdout traffic-logging consumer.
// The controller only needs to know whether it is enabled, so that the collector
// (system policy + ALS sink) is activated when traffic logging is on even if
// analytics is off. Presentation keys (masked_headers, max_payload_size) are
// policy-engine-only and intentionally not bound here.
type TrafficLoggingConfig struct {
	// Enabled turns stdout JSON traffic logging on. Enabling it implicitly activates
	// the collector (see Config.IsCollectorEnabled).
	Enabled bool `koanf:"enabled"`
}

// SubscriptionsConfig holds configuration for application-level subscriptions.
type SubscriptionsConfig struct {
	// EnableValidation toggles automatic injection of the subscriptionValidation
	// system policy into API policy chains.
	EnableValidation bool `koanf:"enable_validation"`
}

// ImmutableGatewayConfig holds configuration for immutable gateway mode.
// When enabled, the gateway loads all API artifacts from the filesystem on startup
// and rejects all mutating management API operations (POST, PUT, DELETE) at runtime.
type ImmutableGatewayConfig struct {
	Enabled      bool   `koanf:"enabled"`
	ArtifactsDir string `koanf:"artifacts_dir"`
}

// AnalyticsPublishersConfig holds configuration for all analytics publishers
type AnalyticsPublishersConfig struct {
	Moesif MoesifPublisherConfig `koanf:"moesif"`
}

// MoesifPublisherConfig holds Moesif-specific configuration
type MoesifPublisherConfig struct {
	ApplicationID      string `koanf:"application_id"`
	BaseURL            string `koanf:"moesif_base_url"`
	PublishInterval    int    `koanf:"publish_interval"`
	EventQueueSize     int    `koanf:"event_queue_size"`
	BatchSize          int    `koanf:"batch_size"`
	TimerWakeupSeconds int    `koanf:"timer_wakeup_seconds"`
}

// GRPCEventServerConfig holds configuration for gRPC event server (combines access log service and ALS server config)
type GRPCEventServerConfig struct {
	Mode string `koanf:"mode"` // Connection mode: "uds" (default) or "tcp"
	// Port overrides the fixed Envoy→policy-engine ALS dial port (collector.ServerPort,
	// 18090), used only in "tcp" mode. Deprecated: no longer defaulted here or documented
	// in config-template.toml/Helm charts, so new deployments have no way to discover or
	// set it. Kept solely so a config that already sets it explicitly keeps working;
	// leave unset (0) to use the fixed port. Must match the policy-engine's
	// collector.server.server_port override, or the two sides will fail to connect.
	Port                int           `koanf:"port"`
	BufferFlushInterval int           `koanf:"buffer_flush_interval"` // Envoy buffer flush interval (nanoseconds)
	BufferSizeBytes     int           `koanf:"buffer_size_bytes"`     // Envoy buffer size
	GRPCRequestTimeout  int           `koanf:"grpc_request_timeout"`  // Envoy gRPC timeout (nanoseconds)
	ShutdownTimeout     time.Duration `koanf:"shutdown_timeout"`      // ALS server shutdown timeout
	PublicKeyPath       string        `koanf:"public_key_path"`       // TLS public key path
	PrivateKeyPath      string        `koanf:"private_key_path"`      // TLS private key path
	ALSPlainText        bool          `koanf:"als_plain_text"`        // Use plaintext gRPC
	MaxMessageSize      int           `koanf:"max_message_size"`      // Max gRPC message size
	MaxHeaderLimit      int           `koanf:"max_header_limit"`      // Max header size
}

// Controller holds the main configuration sections for the gateway-controller
type Controller struct {
	Server       ServerConfig       `koanf:"server"`
	AdminServer  AdminServerConfig  `koanf:"admin_server"`
	Storage      StorageConfig      `koanf:"storage"`
	Logging      LoggingConfig      `koanf:"logging"`
	Health       HealthConfig       `koanf:"health"`
	ControlPlane ControlPlaneConfig `koanf:"controlplane"`
	HTTPClient   HTTPClientConfig   `koanf:"http_client"`
	PolicyServer PolicyServerConfig `koanf:"policy_server"`
	Policies     PoliciesConfig     `koanf:"policies"`
	LLM          LLMConfig          `koanf:"llm"`
	Models       ModelsConfig       `koanf:"models"`
	Auth         AuthConfig         `koanf:"auth"`
	Metrics      MetricsConfig      `koanf:"metrics"`
	Encryption   EncryptionConfig   `koanf:"encryption"`
	// migrate:next added/compatible (external resolvers are opt-in).
	Vault    VaultConfig    `koanf:"vault"`
	EventHub EventHubConfig `koanf:"event_hub"`
	Audit    AuditConfig    `koanf:"audit"`
}

// BudgetsConfig is the [ai_cost.budgets] section. Enabled turns budgets on: the AI cost system
// policy on LLM routes, the gateway's budget API, budgets from the control plane, and
// spend reports to it. Off by default, so a gateway that does not use budgets runs exactly
// as without them. Budgets keep their spend in the shared counters.
type BudgetsConfig struct {
	// migrate:next added/compatible
	//   New. Off (the default) leaves LLM routes as configured; the budget API answers 404.
	Enabled bool `koanf:"enabled"`
}

// RedisConfig is [redis]: the Redis (or Valkey) the gateway-controller and the policy engines
// connect to, and every gateway that should see the same totals shares. The shared counters
// (sdk/core/counters), where budgets count spend and cost tracking AI cost, are kept in it.
// Without it they live in this controller's memory, shared by its policy engines only and
// lost on restart. While it cannot be reached, the controller reconnects.
type RedisConfig = counterstore.Config

// MetricsConfig holds Prometheus metrics server configuration
type MetricsConfig struct {
	// Enabled indicates whether the metrics server should be started
	Enabled bool `koanf:"enabled"`

	// Port is the port for the metrics HTTP server
	Port int `koanf:"port"`
}

// EventHubConfig holds EventHub configuration for multi-replica sync
type EventHubConfig struct {
	PollInterval    time.Duration          `koanf:"poll_interval"`
	CleanupInterval time.Duration          `koanf:"cleanup_interval"`
	RetentionPeriod time.Duration          `koanf:"retention_period"`
	Database        EventHubDatabaseConfig `koanf:"database"`
}

// EventHubDatabaseConfig holds connection pool settings for the EventHub database connection
type EventHubDatabaseConfig struct {
	MaxOpenConns    int           `koanf:"max_open_conns"`
	MaxIdleConns    int           `koanf:"max_idle_conns"`
	ConnMaxLifetime time.Duration `koanf:"conn_max_lifetime"`
	ConnMaxIdleTime time.Duration `koanf:"conn_max_idle_time"`
}

// AuthConfig holds authentication related configuration
type AuthConfig struct {
	Basic BasicAuth `koanf:"basic"`
	IDP   IDPConfig `koanf:"idp"`
}

// BasicAuth describes basic authentication configuration
type BasicAuth struct {
	Enabled bool       `koanf:"enabled"`
	Users   []AuthUser `koanf:"users"`
}

// AuthUser describes a locally configured user
type AuthUser struct {
	Username       string   `koanf:"username"`
	Password       string   `koanf:"password"`        // plain or hashed value depending on PasswordHashed
	PasswordHashed bool     `koanf:"password_hashed"` // true when Password is a bcrypt hash
	Roles          []string `koanf:"roles"`
}

// IDPConfig describes an external identity provider for JWT validation
type IDPConfig struct {
	Enabled     bool                `koanf:"enabled"`
	JWKSURL     string              `koanf:"jwks_url"`
	Issuer      string              `koanf:"issuer"`
	RolesClaim  string              `koanf:"roles_claim"`
	RoleMapping map[string][]string `koanf:"role_mapping"` // local role -> idp roles
	Audience    []string            `koanf:"audience"`
}

// OTLP transports for TracingConfig.Protocol.
const (
	TracingProtocolGRPC = "grpc"
	TracingProtocolHTTP = "http"
)

// TracingConfig holds OpenTelemetry tracing configuration
type TracingConfig struct {
	// Enabled toggles tracing on/off
	Enabled bool `koanf:"enabled"`

	// Endpoint is the OTLP collector endpoint (host:port): the gRPC port (4317) for
	// protocol "grpc", the HTTP port (4318) for protocol "http".
	Endpoint string `koanf:"endpoint"`

	// Protocol is the OTLP transport: "grpc" (default) or "http" (OTLP/HTTP protobuf,
	// POST /v1/traces). Collectors that accept only OTLP/HTTP need "http".
	Protocol string `koanf:"protocol"`

	// Insecure indicates whether to use an insecure connection (no TLS)
	Insecure bool `koanf:"insecure"`

	// ServiceVersion is the service version reported to the tracing backend
	ServiceVersion string `koanf:"service_version"`

	// BatchTimeout is the export batch timeout
	BatchTimeout time.Duration `koanf:"batch_timeout"`

	// MaxExportBatchSize is the maximum batch size for exports
	MaxExportBatchSize int `koanf:"max_export_batch_size"`

	// SamplingRate is the ratio of requests to sample (0.0 to 1.0)
	// 1.0 = sample all requests, 0.1 = sample 10% of requests
	// If set to 0 or not specified, defaults to 1.0 (sample all)
	SamplingRate float64 `koanf:"sampling_rate"`

	// ResourceAttributes are OpenTelemetry resource attributes attached to every
	// exported span, e.g. {"deployment.environment": "prod"}. The controller
	// translates these into the router's (Envoy's) static_config resource
	// detector; the policy-engine applies the same map to its own spans, so one
	// block covers both components. Attributes discovered from the environment
	// (OTEL_RESOURCE_ATTRIBUTES) are still honoured, but these take precedence.
	ResourceAttributes map[string]string `koanf:"resource_attributes"`
}

// ServerConfig holds server-related configuration
type ServerConfig struct {
	APIPort                         int           `koanf:"api_port"`
	XDSPort                         int           `koanf:"xds_port"`
	ShutdownTimeout                 time.Duration `koanf:"shutdown_timeout"`
	GatewayID                       string        `koanf:"gateway_id"`
	SkipInvalidDeploymentsOnStartup bool          `koanf:"skip_invalid_deployments_on_startup"`

	// TLS serves the REST management API over TLS on TLS.Port instead of
	// plaintext on APIPort: when enabled, the plaintext listener is not
	// started. Off by default.
	TLS ServerTLSConfig `koanf:"tls"`

	// XDSTLS switches the main xDS gRPC server (serving Envoy, on XDSPort)
	// from plaintext to mutual TLS. Unlike TLS above, this does not add a
	// second listener -- XDSPort itself starts speaking mTLS. Off by
	// default; see XDSServerTLSConfig for why xDS has no server-only mode.
	XDSTLS XDSServerTLSConfig `koanf:"xds_tls"`

	// NetworkSecurity groups the gateway's outbound network controls.
	NetworkSecurity NetworkSecurityConfig `koanf:"network_security"`

	// ReadTimeout, ReadHeaderTimeout, WriteTimeout, and IdleTimeout bound the
	// REST management API's http.Server (both the plaintext listener on
	// APIPort and the TLS listener on TLS.Port) so a slow or malicious
	// client can't hold a connection open indefinitely (Slowloris-style
	// resource exhaustion). MaxHeaderBytes bounds header size the same way.
	// All five must be non-zero -- defaultConfig supplies safe defaults.
	ReadTimeout       time.Duration `koanf:"read_timeout"`
	ReadHeaderTimeout time.Duration `koanf:"read_header_timeout"`
	WriteTimeout      time.Duration `koanf:"write_timeout"`
	IdleTimeout       time.Duration `koanf:"idle_timeout"`
	MaxHeaderBytes    int           `koanf:"max_header_bytes"`

	// MaxCertificateUploadBytes bounds the request body of POST /certificates
	// and PUT /certificates/{id}. Must be non-zero.
	MaxCertificateUploadBytes int64 `koanf:"max_certificate_upload_bytes"`
}

// ServerTLSConfig holds configuration for the TLS listener of the REST
// management API. When enabled, it replaces the plaintext listener on
// ServerConfig.APIPort, so management traffic, which carries credentials, never
// keeps flowing in plaintext once TLS is configured. Same shape and naming conventions as
// policy-engine's AdminTLSConfig (gateway-runtime/policy-engine/internal/config) —
// keep the two in sync if either changes, they are independent implementations
// (different Go modules) of the same pattern.
type ServerTLSConfig struct {
	// Enabled starts the TLS listener on Port in place of the plaintext
	// listener. Off by default, since no certificate is provisioned by
	// default.
	Enabled bool `koanf:"enabled"`

	// Port is the port for the TLS REST API listener. Must differ from every
	// other configured controller port (server.api_port, server.xds_port,
	// admin_server.port, metrics.port).
	Port int `koanf:"port"`

	// CertPath and KeyPath are the PEM-encoded server certificate and
	// private key for the TLS listener. Required when Enabled.
	CertPath string `koanf:"cert_path"`
	KeyPath  string `koanf:"key_path"`

	// MinimumProtocolVersion and MaximumProtocolVersion bound the negotiated
	// TLS version: one of "TLS1_0", "TLS1_1", "TLS1_2", "TLS1_3". Same
	// vocabulary as router.downstream_tls/upstream_tls for consistency
	// within the shared config file.
	MinimumProtocolVersion string `koanf:"minimum_protocol_version"`
	MaximumProtocolVersion string `koanf:"maximum_protocol_version"`

	// Ciphers is a comma-separated list of Go crypto/tls cipher suite names
	// (e.g. "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"), restricting which
	// suites this listener will negotiate. Empty by default, meaning Go's
	// own secure default set/order applies. Only affects TLS 1.2 and below —
	// TLS 1.3 suite selection is not configurable in Go's crypto/tls.
	//
	// Note this is a different naming scheme than router.downstream_tls's
	// ciphers field (OpenSSL/BoringSSL names like
	// "ECDHE-ECDSA-AES128-GCM-SHA256"): this listener is served by Go's own
	// crypto/tls, not Envoy, so it uses Go's canonical cipher suite names —
	// see crypto/tls.CipherSuites for the supported list.
	Ciphers string `koanf:"ciphers"`

	// EcdhCurves is a comma-separated list of TLS 1.3 key-exchange groups,
	// most preferred first. Defaults to the hybrid post-quantum group
	// ("X25519MLKEM768", FIPS 203 ML-KEM-768 + X25519) first, with classical
	// fallbacks after (e.g. "X25519MLKEM768,X25519,P-256").
	//
	// Unlike router.downstream_tls/upstream_tls's EcdhCurves (classical-only
	// by default), this listener is served directly by this process's own Go
	// crypto/tls (1.23+ implements X25519MLKEM768 natively) rather than
	// pushed as xDS config to a separate Envoy process, so defaulting to the
	// hybrid group here carries none of the "already-running peer NACKs the
	// update" risk documented on those fields — TLS 1.3 negotiation simply
	// falls back to a later classical entry in this same list for a client
	// that doesn't offer the hybrid group.
	EcdhCurves string `koanf:"ecdh_curves"`
}

// AdminServerConfig holds controller admin HTTP server configuration.
type AdminServerConfig struct {
	Enabled    bool             `koanf:"enabled"`
	Port       int              `koanf:"port"`
	AllowedIPs []string         `koanf:"allowed_ips"`
	Pprof      PprofConfig      `koanf:"pprof"`
	ConfigDump ConfigDumpConfig `koanf:"config_dump"`
}

// ConfigDumpConfig gates the /config_dump endpoint served on the admin HTTP
// server. Disabled by default — /health and other admin routes are unaffected
// by this flag; when disabled, /config_dump returns 404 rather than a payload.
type ConfigDumpConfig struct {
	Enabled bool `koanf:"enabled"`
}

// PprofConfig gates the Go runtime profiling endpoints (net/http/pprof) served on
// the admin HTTP server. Disabled by default; when disabled the /debug/pprof/*
// routes are not registered at all (they return 404, not 403).
type PprofConfig struct {
	// Enabled registers the /debug/pprof/* handlers on the admin server.
	Enabled bool `koanf:"enabled"`
	// BlockProfileRate is passed to runtime.SetBlockProfileRate (0 = block profiling off).
	BlockProfileRate int `koanf:"block_profile_rate"`
	// MutexProfileFraction is passed to runtime.SetMutexProfileFraction (0 = mutex profiling off).
	MutexProfileFraction int `koanf:"mutex_profile_fraction"`
}

// PolicyServerConfig holds policy xDS server-related configuration
type PolicyServerConfig struct {
	Port int                `koanf:"port"`
	TLS  XDSServerTLSConfig `koanf:"tls"`
}

// PoliciesConfig holds policy-related configuration
type PoliciesConfig struct {
	DefinitionsPath   string `koanf:"definitions_path"`    // Directory containing policy definitions
	BuildManifestPath string `koanf:"build_manifest_path"` // Path to build-manifest.yaml for custom policy detection
}

type LLMConfig struct {
	TemplateDefinitionsPath string `koanf:"template_definitions_path"`
}

// DefaultModelsContext is the default model endpoint's context when none is configured.
const DefaultModelsContext = "/openai/v1"

// ModelsConfig configures Models and the model endpoints that serve them. The
// feature is always on; whether the gateway provisions its default endpoint is
// Endpoint.Provision.
type ModelsConfig struct {
	// Endpoint configures model endpoints: the default one the gateway provisions,
	// and the request limit every endpoint applies.
	Endpoint ModelEndpointConfig `koanf:"endpoint"`
}

// ModelEndpointConfig is [controller.models.endpoint].
type ModelEndpointConfig struct {
	// Provision makes the gateway create and own the default model endpoint,
	// `openai`, at Context. On by default. While it is on, `openai` can be neither
	// created nor deleted through the API.
	Provision bool `koanf:"provision"`

	// Context is the path the provisioned default endpoint (`openai`) is served at.
	// While another artifact serves it, startup neither provisions the endpoint there
	// nor moves it there, and logs a warning naming the artifact.
	Context string `koanf:"context"`

	// MaxRequestBodyBytes is the largest request body any model endpoint accepts
	// for dispatch, the provisioned one or another. Zero means the listener's
	// per_connection_buffer_limit_bytes, which is the most Envoy will buffer anyway.
	MaxRequestBodyBytes int64 `koanf:"max_request_body_bytes"`
}

// ProvisionsDefaultEndpoint reports whether the gateway provisions `openai`.
func (m ModelsConfig) ProvisionsDefaultEndpoint() bool {
	return m.Endpoint.Provision
}

// EffectiveContext returns the default endpoint's configured context, or the default.
func (m ModelsConfig) EffectiveContext() string {
	if strings.TrimSpace(m.Endpoint.Context) == "" {
		return DefaultModelsContext
	}
	return strings.TrimSpace(m.Endpoint.Context)
}

// StorageConfig holds storage-related configuration
type StorageConfig struct {
	Type     string          `koanf:"type"`     // "sqlite", "postgres", or "sqlserver"
	Database *DatabaseConfig `koanf:"database"` // Global database configuration
	SQLite   SQLiteConfig    `koanf:"sqlite"`   // Legacy SQLite configuration (backward compatibility)
	Postgres PostgresConfig  `koanf:"postgres"` // Legacy PostgreSQL configuration (backward compatibility)
}

// DatabaseConfig holds unified database configuration for all SQL backends.
type DatabaseConfig struct {
	Driver          string            `koanf:"driver"`
	DSN             string            `koanf:"dsn"`
	Path            string            `koanf:"path"`
	Host            string            `koanf:"host"`
	Port            int               `koanf:"port"`
	Database        string            `koanf:"database"`
	User            string            `koanf:"user"`
	Password        string            `koanf:"password"`
	ConnectTimeout  time.Duration     `koanf:"connect_timeout"`
	MaxOpenConns    int               `koanf:"max_open_conns"`
	MaxIdleConns    int               `koanf:"max_idle_conns"`
	ConnMaxLifetime time.Duration     `koanf:"conn_max_lifetime"`
	ConnMaxIdleTime time.Duration     `koanf:"conn_max_idle_time"`
	ApplicationName string            `koanf:"application_name"`
	Options         map[string]string `koanf:"options"`
}

// SQLiteConfig holds SQLite-specific configuration
type SQLiteConfig struct {
	Path string `koanf:"path"` // Path to SQLite database file
}

// PostgresConfig holds PostgreSQL-specific configuration.
type PostgresConfig struct {
	DSN             string        `koanf:"dsn"`
	Host            string        `koanf:"host"`
	Port            int           `koanf:"port"`
	Database        string        `koanf:"database"`
	User            string        `koanf:"user"`
	Password        string        `koanf:"password"`
	SSLMode         string        `koanf:"sslmode"`
	ConnectTimeout  time.Duration `koanf:"connect_timeout"`
	MaxOpenConns    int           `koanf:"max_open_conns"`
	MaxIdleConns    int           `koanf:"max_idle_conns"`
	ConnMaxLifetime time.Duration `koanf:"conn_max_lifetime"`
	ConnMaxIdleTime time.Duration `koanf:"conn_max_idle_time"`
	ApplicationName string        `koanf:"application_name"`
}

// EffectiveSQLitePath resolves SQLite path with precedence:
// storage.database.path > storage.sqlite.path.
func (s StorageConfig) EffectiveSQLitePath() string {
	if s.Database != nil && strings.TrimSpace(s.Database.Path) != "" {
		return s.Database.Path
	}
	return s.SQLite.Path
}

// EffectivePostgresConfig resolves PostgreSQL config with precedence:
// storage.database.* > storage.postgres.*.
func (s StorageConfig) EffectivePostgresConfig() PostgresConfig {
	pg := s.Postgres
	if s.Database == nil {
		return pg
	}
	db := s.Database
	if db.DSN != "" {
		pg.DSN = db.DSN
	}
	if db.Host != "" {
		pg.Host = db.Host
	}
	if db.Port != 0 {
		pg.Port = db.Port
	}
	if db.Database != "" {
		pg.Database = db.Database
	}
	if db.User != "" {
		pg.User = db.User
	}
	if db.Password != "" {
		pg.Password = db.Password
	}
	if db.ConnectTimeout != 0 {
		pg.ConnectTimeout = db.ConnectTimeout
	}
	if db.MaxOpenConns != 0 {
		pg.MaxOpenConns = db.MaxOpenConns
	}
	if db.MaxIdleConns != 0 {
		pg.MaxIdleConns = db.MaxIdleConns
	}
	if db.ConnMaxLifetime != 0 {
		pg.ConnMaxLifetime = db.ConnMaxLifetime
	}
	if db.ConnMaxIdleTime != 0 {
		pg.ConnMaxIdleTime = db.ConnMaxIdleTime
	}
	if db.ApplicationName != "" {
		pg.ApplicationName = db.ApplicationName
	}
	if sslMode := getDatabaseOption(db.Options, "sslmode"); sslMode != "" {
		pg.SSLMode = sslMode
	}
	return pg
}

// EffectiveSQLServerConfig resolves SQL Server config from the global database section.
func (s StorageConfig) EffectiveSQLServerConfig() DatabaseConfig {
	if s.Database == nil {
		return DatabaseConfig{}
	}
	return *s.Database
}

// SQL Server "encrypt" option: single source of truth for the default and the
// accepted values, shared by SQLServerEncrypt() and validateStorage so the
// default and the allowed set are never duplicated.
const defaultSQLServerEncrypt = "true"

var validSQLServerEncryptModes = []string{"disable", "false", "true", "strict"}

// SQLServerEncrypt resolves sqlserver encrypt option from storage.database.options.
func (s StorageConfig) SQLServerEncrypt() string {
	if s.Database == nil {
		return ""
	}
	if encrypt := getDatabaseOption(s.Database.Options, "encrypt"); encrypt != "" {
		return encrypt
	}
	return defaultSQLServerEncrypt
}

// SQLServerTrustServerCertificate resolves sqlserver trust flag from storage.database.options.
func (s StorageConfig) SQLServerTrustServerCertificate() bool {
	if s.Database == nil {
		return false
	}
	raw := getDatabaseOption(s.Database.Options, "trust_server_certificate")
	if raw == "" {
		return false
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return false
	}
	return parsed
}

func getDatabaseOption(options map[string]string, key string) string {
	if options == nil {
		return ""
	}
	for k, v := range options {
		if strings.EqualFold(k, key) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func setDatabaseOption(options map[string]string, key, value string) {
	if options == nil {
		return
	}
	for k := range options {
		if strings.EqualFold(k, key) {
			options[k] = value
			return
		}
	}
	options[key] = value
}

// RouterConfig holds router (Envoy) related configuration
type RouterConfig struct {
	AccessLogs    AccessLogsConfig `koanf:"access_logs"`
	ListenerPort  int              `koanf:"listener_port"`
	HTTPSEnabled  bool             `koanf:"https_enabled"`
	HTTPSPort     int              `koanf:"https_port"`
	GatewayHost   string           `koanf:"gateway_host"`
	Lua           RouterLuaConfig  `koanf:"lua"`
	LuaScriptPath string           `koanf:"lua_script_path"` // Deprecated: use router.lua.request_transformation.script_path
	// Upstream holds upstream-side configuration (TLS and timeouts: route, idle, connect)
	Upstream           RouterUpstream     `koanf:"upstream"`
	PolicyEngine       PolicyEngineConfig `koanf:"policy_engine"`
	DownstreamTLS      DownstreamTLS      `koanf:"downstream_tls"`
	VHosts             VHostsConfig       `koanf:"vhosts"`
	TracingServiceName string             `koanf:"tracing_service_name"`

	// HTTPListener configuration
	HTTPListener HTTPListenerConfig `koanf:"http_listener"`

	// Health configures the gateway's own readiness and liveness routes.
	Health RouterHealthConfig `koanf:"health"`
}

// RouterHealthConfig configures the gateway's own readiness and liveness routes on the
// traffic listeners.
type RouterHealthConfig struct {
	// AllowedClients are the peer addresses (IPs or CIDR ranges) Envoy lets reach the
	// health routes. Empty, or "*" alone, means every client.
	AllowedClients ClientList `koanf:"allowed_clients"`
}

// RouterUpstream holds upstream-side configuration (TLS and timeouts for Envoy upstream).
type RouterUpstream struct {
	TLS      UpstreamTLS      `koanf:"tls"`
	Timeouts UpstreamTimeouts `koanf:"timeouts"`
}

// UpstreamTLS holds TLS configuration for upstream connections.
type UpstreamTLS struct {
	MinimumProtocolVersion string `koanf:"minimum_protocol_version"`
	MaximumProtocolVersion string `koanf:"maximum_protocol_version"`
	Ciphers                string `koanf:"ciphers"`
	// EcdhCurves is a comma-separated list of ECDH curves (e.g. "X25519,P-256"), most preferred
	// first. Defaults to classical curves only — a hybrid post-quantum group (e.g.
	// "X25519MLKEM768") can be added as the first preference, but only as an explicit opt-in per
	// deployment: an already-running Envoy instance that doesn't recognize the curve name will
	// NACK the xDS update and keep serving its last-known-good config, silently freezing that
	// instance out of any further config changes until the operator fixes it. Confirm the
	// deployed Envoy/BoringSSL build supports the group before enabling it.
	EcdhCurves             string `koanf:"ecdh_curves"`
	TrustedCertPath        string `koanf:"trusted_cert_path"`
	CustomCertsPath        string `koanf:"custom_certs_path"` // Directory containing custom trusted certificates
	VerifyHostName         bool   `koanf:"verify_host_name"`
	DisableSslVerification bool   `koanf:"disable_ssl_verification"`
	// PresentDefaultIdentity makes the gateway present a client certificate
	// to an HTTPS backend whose upstream definition names no tls identity:
	// the role: default gateway identity, else the HTTPS listener
	// certificate. Envoy sends it only when the backend requests one.
	PresentDefaultIdentity bool `koanf:"present_default_identity"`
}

// UpstreamTimeouts holds upstream timeout configurations (values in milliseconds).
type UpstreamTimeouts struct {
	RouteTimeoutMs     uint32 `koanf:"route_timeout_ms"`
	RouteIdleTimeoutMs uint32 `koanf:"route_idle_timeout_ms"`
	ConnectTimeoutMs   uint32 `koanf:"connect_timeout_ms"`
}

// RouterLuaConfig holds Lua related configurations.
type RouterLuaConfig struct {
	RequestTransformation LuaScriptConfig `koanf:"request_transformation"`
}

// LuaScriptConfig holds Lua script path configuration.
type LuaScriptConfig struct {
	ScriptPath string `koanf:"script_path"`
}

// DownstreamTLS holds downstream (listener) TLS configuration
type DownstreamTLS struct {
	CertPath               string `koanf:"cert_path"`
	KeyPath                string `koanf:"key_path"`
	MinimumProtocolVersion string `koanf:"minimum_protocol_version"`
	MaximumProtocolVersion string `koanf:"maximum_protocol_version"`
	Ciphers                string `koanf:"ciphers"`
	// EcdhCurves is a comma-separated list of ECDH curves (e.g. "X25519,P-256"), most preferred
	// first. Defaults to classical curves only — a hybrid post-quantum group (e.g.
	// "X25519MLKEM768") can be added as the first preference, but only as an explicit opt-in per
	// deployment: an already-running Envoy instance that doesn't recognize the curve name will
	// NACK the xDS update and keep serving its last-known-good config, silently freezing that
	// instance out of any further config changes until the operator fixes it. Confirm the
	// deployed Envoy/BoringSSL build supports the group before enabling it.
	EcdhCurves string `koanf:"ecdh_curves"`

	// MtlsRequiresDedicatedHostname refuses to deploy an API attaching
	// mtls-auth whose own hostname the HTTPS listener cannot scope its client
	// certificate request to, so no such API makes the listener ask every
	// connection for a certificate.
	MtlsRequiresDedicatedHostname bool `koanf:"mtls_requires_dedicated_hostname"`

	// ClientCertificateRequest chooses which connections the HTTPS listener
	// asks for a client certificate while asking is needed:
	// ClientCertificateRequestMtlsHostnames or
	// ClientCertificateRequestAllConnections.
	ClientCertificateRequest string `koanf:"client_certificate_request"`

	// ClientCertificateHeader configures the header carrying a client
	// certificate relayed by a front proxy that terminates TLS.
	ClientCertificateHeader ClientCertificateHeader `koanf:"client_certificate_header"`
}

// Values of router.downstream_tls.client_certificate_request.
const (
	// ClientCertificateRequestMtlsHostnames asks only connections for the
	// hostnames of APIs attaching mtls-auth, when every such hostname can be
	// matched on SNI.
	ClientCertificateRequestMtlsHostnames = "mtls_hostnames"
	// ClientCertificateRequestAllConnections asks every connection.
	ClientCertificateRequestAllConnections = "all_connections"
)

// AsksAllConnections reports whether client_certificate_request is
// all_connections.
func (d DownstreamTLS) AsksAllConnections() bool {
	return d.ClientCertificateRequest == ClientCertificateRequestAllConnections
}

// ClientCertificateHeader configures how the mtls-auth policy treats a client
// certificate relayed in an HTTP header. By default the header is believed
// only when the connection authenticated as a role: relay pool entry.
type ClientCertificateHeader struct {
	// Name is the HTTP header carrying the relayed client certificate as PEM,
	// URL-encoded PEM, or base64-encoded DER. It must be a valid HTTP header token.
	Name string `koanf:"name"`

	// TrustAny believes the header on any connection whose own certificate
	// wasn't rejected, not only on a role: relay connection. It is safe only
	// when nothing but a trusted front proxy can reach this gateway. Off by
	// default.
	TrustAny bool `koanf:"trust_any"`
}

// httpHeaderTokenPattern matches an HTTP header field-name token (RFC 7230
// tchar).
var httpHeaderTokenPattern = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)

// DefaultClientCertificateHeaderName is the header a front proxy relays a
// client certificate in when the operator names none. The mtls-auth policy
// falls back to the same name.
const DefaultClientCertificateHeaderName = "X-WSO2-CLIENT-CERTIFICATE"

// reservedClientCertificateHeaderNames are header names, lower-cased, that
// carry proxy or framing semantics and so cannot relay a client certificate.
var reservedClientCertificateHeaderNames = map[string]bool{
	"x-forwarded-client-cert": true,
	"host":                    true,
	"connection":              true,
	"content-length":          true,
	"transfer-encoding":       true,
	"te":                      true,
	"upgrade":                 true,
	"keep-alive":              true,
	"proxy-connection":        true,
	"trailer":                 true,
}

// ValidateClientCertificateHeaderName reports whether name is a valid HTTP
// header token that is free to relay a client certificate. An empty name is
// accepted as not set.
func ValidateClientCertificateHeaderName(name string) error {
	if name == "" {
		return nil
	}
	if !httpHeaderTokenPattern.MatchString(name) {
		return fmt.Errorf("router.downstream_tls.client_certificate_header.name %q is not a valid HTTP header name", name)
	}
	if reservedClientCertificateHeaderNames[strings.ToLower(name)] {
		return fmt.Errorf("%s cannot be used as the client certificate header", name)
	}
	return nil
}

// VHostsConfig for vhosts configuration
type VHostsConfig struct {
	Main    VHostEntry `koanf:"main"`
	Sandbox VHostEntry `koanf:"sandbox"`
}

type VHostEntry struct {
	// Optional explicit domain list for the vhost (examples: "*.wso2.com", "api.example.com").
	// If empty, the router will rely on the default pattern.
	Domains []string `koanf:"domains"`
	Default string   `koanf:"default"`
}

// HTTPListenerConfig holds HTTP listener related configuration of an API
type HTTPListenerConfig struct {
	ServerHeaderTransformation    string      `koanf:"server_header_transformation"`      // Options: "APPEND_IF_ABSENT", "OVERWRITE", "PASS_THROUGH"
	ServerHeaderValue             string      `koanf:"server_header_value"`               // Custom value for the Server header
	Timeouts                      HCMTimeouts `koanf:"timeouts"`                          // HTTP Connection Manager (downstream) timeouts
	PerConnectionBufferLimitBytes uint32      `koanf:"per_connection_buffer_limit_bytes"` // Downstream per-connection buffer limit in bytes
	DisablePathNormalization      bool        `koanf:"disable_path_normalization"`
	ReturnRequestIDInResponse     bool        `koanf:"return_request_id_in_response"`    // Return x-request-id in responses
	PathWithEscapedSlashesAction  string      `koanf:"path_with_escaped_slashes_action"` // Options: "KEEP_UNCHANGED", "REJECT_REQUEST", "UNESCAPE_AND_REDIRECT", "UNESCAPE_AND_FORWARD"
	// AllowPathCaseVariants turns off the 404 for a path that matches a route only when compared
	// case-insensitively, letting such a request fall through to a broader route as before.
	AllowPathCaseVariants bool `koanf:"allow_path_case_variants"`
}

// HCMTimeouts holds HTTP Connection Manager (downstream/connection) timeouts.
type HCMTimeouts struct {
	RequestTimeout        time.Duration `koanf:"request_timeout"`         // HCM request_timeout (default 0s = disabled)
	RequestHeadersTimeout time.Duration `koanf:"request_headers_timeout"` // HCM request_headers_timeout (default 0s = disabled)
	StreamIdleTimeout     time.Duration `koanf:"stream_idle_timeout"`     // HCM stream_idle_timeout (default 5m)
	IdleTimeout           time.Duration `koanf:"idle_timeout"`            // common_http_protocol_options.idle_timeout (default 1h)
}

// PolicyEngineConfig holds policy engine ext_proc filter configuration
type PolicyEngineConfig struct {
	Mode             string          `koanf:"mode"` // Connection mode: "uds" (default) or "tcp"
	Host             string          `koanf:"host"` // Policy engine hostname/IP (TCP mode only)
	Port             uint32          `koanf:"port"` // Policy engine ext_proc port (TCP mode only)
	TimeoutMs        uint32          `koanf:"timeout_ms"`
	MessageTimeoutMs uint32          `koanf:"message_timeout_ms"`
	TLS              PolicyEngineTLS `koanf:"tls"` // TLS configuration (TCP mode only)
	// EnableEmptyChainBypass lets a RestApi route with nothing for the policy engine to
	// do skip the ext_proc call and the Lua filter (see RouteNeedsPolicyEngine). Default
	// true; false sends every route through the engine as before.
	//
	// migrate:next added/breaking
	//   New and on by default. Responses are unchanged, but the policy engine's metrics
	//   and spans no longer cover routes with no policies; false keeps the old behaviour.
	EnableEmptyChainBypass bool `koanf:"enable_empty_chain_bypass"`
}

// PolicyEngineTLS holds policy engine TLS configuration
type PolicyEngineTLS struct {
	Enabled    bool   `koanf:"enabled"`     // Enable TLS for policy engine connection
	CertPath   string `koanf:"cert_path"`   // Path to client certificate (mTLS)
	KeyPath    string `koanf:"key_path"`    // Path to client private key (mTLS)
	CAPath     string `koanf:"ca_path"`     // Path to CA certificate for server validation
	ServerName string `koanf:"server_name"` // SNI server name (optional, defaults to host)
	SkipVerify bool   `koanf:"skip_verify"` // Skip server certificate verification (insecure, dev only)
}

// AccessLogsConfig holds access log configuration
type AccessLogsConfig struct {
	Enabled    bool              `koanf:"enabled"`
	Format     string            `koanf:"format"`      // "json" or "text"
	JSONFields map[string]string `koanf:"json_fields"` // JSON log format fields
	TextFormat string            `koanf:"text_format"` // Text log format template
}

// LoggingConfig holds logging configuration
type LoggingConfig struct {
	Level  string `koanf:"level"`  // "debug", "info", "warn", "error"
	Format string `koanf:"format"` // "json" (default) or "text"
}

// HealthConfig holds health check configuration
type HealthConfig struct {
	// CacheTTL is the interval at which the health checks run in the background. Probes
	// are answered from the latest result and never wait for a check; a result older than
	// 2 x CacheTTL + the longest check timeout is reported as stalled.
	CacheTTL time.Duration `koanf:"cache_ttl"`
	// AllowedClients are the peer addresses (IPs or CIDR ranges) answered by the admin
	// health endpoints. Empty, or "*" alone, means every client.
	AllowedClients ClientList `koanf:"allowed_clients"`
	// Database holds the settings of the database check.
	Database HealthDatabaseConfig `koanf:"database"`
}

// HealthDatabaseConfig holds the settings of the database health check. The check decides
// from the outcomes of the controller's own database operations, and pings the database
// itself only when there has been no database activity for IdlePeriod.
type HealthDatabaseConfig struct {
	CheckTimeout   time.Duration `koanf:"check_timeout"`   // Deadline for the check's own ping
	StartupWait    time.Duration `koanf:"startup_wait"`    // How long startup waits for the database before exiting; rejected credentials end it at once
	FailureWindow  time.Duration `koanf:"failure_window"`  // Sliding window of operation outcomes the check decides from
	FailureRatio   float64       `koanf:"failure_ratio"`   // Share of failed operations in the window that marks the database down
	MinAttempts    int           `koanf:"min_attempts"`    // Operations the window needs before the ratio decides
	IdlePeriod     time.Duration `koanf:"idle_period"`     // Inactivity after which the check pings the database itself
	PoolSaturation float64       `koanf:"pool_saturation"` // Share of the connection pool in use that counts as saturated
	PoolWaitLimit  time.Duration `koanf:"pool_wait_limit"` // How long the pool may stay saturated before the check reports a warning
}

// ClientList is a list of client addresses. In configuration it is a TOML array, or a
// single comma-separated string so that one environment variable can set the whole list.
type ClientList []string

// clientListType is the reflected type of ClientList, used by the decode hook.
var clientListType = reflect.TypeOf(ClientList(nil))

// stringToClientListHook decodes a comma-separated string into a ClientList, trimming
// each entry and dropping empty ones, so an empty string decodes to an empty list. It
// applies only when the target is a ClientList; every other key decodes as before.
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

// ControlPlaneConfig holds control plane connection configuration
type ControlPlaneConfig struct {
	Host                  string        `koanf:"host"`                    // Control plane hostname
	Token                 string        `koanf:"token"`                   // Registration token (api-key)
	ReconnectInitial      time.Duration `koanf:"reconnect_initial"`       // Initial retry delay
	ReconnectMax          time.Duration `koanf:"reconnect_max"`           // Maximum retry delay
	PollingInterval       time.Duration `koanf:"polling_interval"`        // Reconciliation polling interval
	InsecureSkipVerify    bool          `koanf:"insecure_skip_verify"`    // Skip TLS certificate verification (insecure, dev/test only)
	DeploymentSyncEnabled bool          `koanf:"deployment_sync_enabled"` // Enable two-way artifact/deployment sync with the control plane: DP->CP push and CP->DP pull (default: true)
	SyncBatchSize         int           `koanf:"sync_batch_size"`         // Number of deployments to fetch per batch request during startup sync (default: 50)
	// Optional worker pools that cap the concurrency of DP->CP sync work
	APIMSyncPoolSize         int `koanf:"apim_sync_pool_size"`          // Workers for on-prem APIM bottom-up sync (0/unset = unlimited)
	APIMSyncQueueSize        int `koanf:"apim_sync_queue_size"`         // Max pending APIM sync tasks when pool size > 0 (0/unset = unbounded)
	AIWorkspaceSyncPoolSize  int `koanf:"ai_workspace_sync_pool_size"`  // Workers for platform-API (AI Workspace) artifact push (0/unset = unlimited)
	AIWorkspaceSyncQueueSize int `koanf:"ai_workspace_sync_queue_size"` // Max pending artifact push tasks when pool size > 0 (0/unset = unbounded)
	// OAuth2 credentials for on-prem APIM API import (for bottom-up API deployment)
	ApimOAuth2ClientID     string `koanf:"apim_oauth2_client_id"`     // APIM OAuth2 client ID
	ApimOAuth2ClientSecret string `koanf:"apim_oauth2_client_secret"` // APIM OAuth2 client secret
	ApimOAuth2Username     string `koanf:"apim_oauth2_username"`      // APIM resource owner username
	ApimOAuth2Password     string `koanf:"apim_oauth2_password"`      // APIM resource owner password
	GatewayName            string `koanf:"gateway_name"`              // Name of the gateway for deployment configuration
}

// HTTPClientConfig configures the single shared outbound *http.Client used by every
// control-plane / platform-API / on-prem-APIM call this process makes. It mirrors
// github.com/wso2/api-platform/httpkit/httpclient.Config field-for-field (see that package's own doc
// comments for full semantics) so every knob the library exposes that has a natural TOML
// shape is operator-configurable here, rather than hardcoded in main.go. The few fields
// httpclient.Config exposes that CANNOT be expressed in TOML — Go callback hooks
// (GetClientCertificate, VerifyPeerCertificate, VerifyConnection, ConnectHeader) and a
// pre-built *x509.CertPool / []*net.IPNet — are not represented here; a caller that needs
// those uses the httpclient package directly in code.
//
// Timeouts.Overall is only a generous safety-net budget: real per-operation budgets (5s
// well-known discovery, 30s manifest/platform-API/on-prem-APIM calls, etc.) are enforced via
// a context.WithTimeout deadline at each call site, since http.Client.Do honors a request's
// context deadline independent of the client-level Timeout.
//
// TLS.InsecureSkipVerify is intentionally NOT a field here — it is sourced from the single
// existing controller.controlplane.insecure_skip_verify setting (see main.go), which already
// governs this same trust decision for every one of this client's current callers (control
// plane, platform API, and on-prem APIM all copy that one field today). Duplicating it here
// would just create two settings that must always be kept in sync.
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
	Overall        time.Duration `koanf:"overall"` // safety-net only; see HTTPClientConfig's doc comment
	Dial           time.Duration `koanf:"dial"`
	TLSHandshake   time.Duration `koanf:"tls_handshake"`
	ResponseHeader time.Duration `koanf:"response_header"`
	ExpectContinue time.Duration `koanf:"expect_continue"`
	// MaxResponseBytes bounds a response body. 0 = package default (10MiB). A negative
	// value is rejected by BuildHTTPClientConfig rather than disabling the bound.
	MaxResponseBytes int64 `koanf:"max_response_bytes"`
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
	// set explicitly whenever Mode != "none" and SSRF.Enabled — httpclient.New fails
	// closed at startup otherwise rather than silently choosing one.
	Egress string `koanf:"egress"`
}

// HTTPClientProxyTLSConfig mirrors httpclient.ProxyTLSConfig (the proxy's own TLS
// handshake, fully decoupled from the origin TLS handshake in HTTPClientTLSConfig).
type HTTPClientProxyTLSConfig struct {
	RootCAFile     string `koanf:"root_ca_file"`
	ClientCertFile string `koanf:"client_cert_file"`
	ClientKeyFile  string `koanf:"client_key_file"`
	// InsecureSkipVerify and InsecureSkipVerifyAcknowledged are deliberately separate
	// fields: httpkit's own acknowledgement gate (httpclient.ProxyTLSConfig) requires an
	// operator to opt into disabling verification twice, once per field, so a single
	// "insecure_skip_verify = true" in TOML can't silently satisfy its own gate. Both must
	// be explicitly set to true for InsecureSkipVerify to take effect.
	InsecureSkipVerify             bool `koanf:"insecure_skip_verify"`
	InsecureSkipVerifyAcknowledged bool `koanf:"insecure_skip_verify_acknowledged"`
}

// HTTPClientDestinationGuardConfig mirrors the TOML-expressible subset of httpclient.DestinationGuardConfig. Off by
// default: this shared client's current callers (control plane, platform API, on-prem APIM)
// all target a single fixed, operator-configured host, not a user/tenant-supplied URL — the
// scenario ssrf-prevention.md targets — so there is nothing to guard against today. Exposed
// for completeness and for any future caller of this shared client that fetches a
// tenant-supplied URL.
type HTTPClientDestinationGuardConfig struct {
	Enabled bool `koanf:"enabled"`
	// Preset selects a built-in netguard policy: "permit_private_block_metadata" (a
	// backend that is normally private — a ClusterIP, a service-DNS name, localhost —
	// stays reachable; only link-local/metadata/unspecified/multicast are refused) or
	// "public_only" (stricter: every private/loopback/link-local/CGNAT address is
	// refused, for a URL expected to point at the public internet). Required when Enabled
	// is true. Custom CIDR allow/deny lists have no natural TOML shape and are not
	// exposed here — use the httpclient/netguard packages directly in code for that.
	Preset         string   `koanf:"preset"`
	MaxRedirects   int      `koanf:"max_redirects"`
	AllowedSchemes []string `koanf:"allowed_schemes"` // empty defaults to {"https"}
}

// APIKeyConfig represents the configuration for API keys
type APIKeyConfig struct {
	APIKeysPerUserPerAPI int    `koanf:"api_keys_per_user_per_api"` // Number of API keys allowed per user per API
	Algorithm            string `koanf:"algorithm"`                 // Hashing algorithm to use
	MinKeyLength         int    `koanf:"min_key_length"`            // Minimum length for external API key values
	MaxKeyLength         int    `koanf:"max_key_length"`            // Maximum length for external API key values
	// Issuer identifies this gateway's portal; when non-empty, only API keys whose
	// issuer field matches (or is null) will be accepted by the api-key-auth policy.
	Issuer string `koanf:"issuer"`
}

// EncryptionConfig holds encryption provider configuration
type EncryptionConfig struct {
	Providers []ProviderConfig `koanf:"providers"`
}

// ProviderConfig defines configuration for a single encryption provider
type ProviderConfig struct {
	Type string                `koanf:"type"` // "aesgcm"
	Keys []EncryptionKeyConfig `koanf:"keys"`
}

// VaultConfig lists the external stores that {{ secret "vault://<resolver>/<identifier>?field=<field>" }}
// references can read. Plain {{ secret "handle" }} placeholders keep reading the
// encrypted database and need no entry here.
type VaultConfig struct {
	// PollInterval controls external revision probes. Zero disables polling.
	PollInterval time.Duration         `koanf:"poll_interval"`
	Resolvers    []VaultResolverConfig `koanf:"resolvers"`
	// StartupWait bounds how long startup waits for an unavailable resolver
	// before it serves xDS without the artifacts that need it. While it waits,
	// a connected router and policy engine keep their last configuration, so a
	// controller restart during a short outage does not take those routes
	// offline. 0 serves at once. Default 60s.
	StartupWait time.Duration `koanf:"startup_wait"`
}

// VaultResolverConfig configures one read-only external resolver.
type VaultResolverConfig struct {
	Name           string          `koanf:"name"`            // used as <resolver> in vault:// references
	Type           string          `koanf:"type"`            // "openbao" (OpenBao or HashiCorp Vault KV v2)
	Address        string          `koanf:"address"`         // e.g. https://openbao.example:8200
	Mount          string          `koanf:"mount"`           // KV v2 mount path, default "secret"
	Namespace      string          `koanf:"namespace"`       // optional namespace
	CAFile         string          `koanf:"ca_file"`         // optional PEM bundle for the server certificate
	TLSSkipVerify  bool            `koanf:"tls_skip_verify"` // default false; testing only
	RequestTimeout time.Duration   `koanf:"request_timeout"` // per-request bound, default 10s
	Auth           VaultAuthConfig `koanf:"auth"`
}

// VaultAuthConfig selects how a resolver authenticates. Exactly one of
// TokenFile, Kubernetes.Role and AppRole.RoleID must be set.
type VaultAuthConfig struct {
	TokenFile  string                    `koanf:"token_file"` // file holding a token, re-read after a 403
	Kubernetes VaultKubernetesAuthConfig `koanf:"kubernetes"`
	AppRole    VaultAppRoleAuthConfig    `koanf:"approle"`
}

// VaultAppRoleAuthConfig configures login through the AppRole auth method.
type VaultAppRoleAuthConfig struct {
	RoleID       string `koanf:"role_id"`
	SecretIDFile string `koanf:"secret_id_file"` // re-read on every login, so it can be rotated in place
	MountPath    string `koanf:"mount_path"`     // default "approle"
}

// VaultKubernetesAuthConfig configures login through the Kubernetes auth method.
type VaultKubernetesAuthConfig struct {
	Role      string `koanf:"role"`
	MountPath string `koanf:"mount_path"` // default "kubernetes"
	JWTFile   string `koanf:"jwt_file"`   // default the pod's service account token
}

// EncryptionKeyConfig defines a single encryption key
type EncryptionKeyConfig struct {
	Version  string `koanf:"version"` // Key identifier (e.g., "key-v1")
	FilePath string `koanf:"file"`    // Path to raw binary key file
}

// LoadConfig loads configuration from one or more files layered over built-in
// defaults. Priority: Config files > Defaults.
//
// Files are merged in the order given with last-wins precedence: a key set in a
// later file overrides the same key from an earlier file. Merge semantics follow
// koanf — nested tables (maps) deep-merge, while list/array values are replaced
// wholesale, not appended. A field may be overridden across files with a different
// representation — e.g. a numeric value in the base and an {{ env }} token (a string)
// in an overlay — and still resolve, because types are only checked after
// interpolation by the weakly-typed unmarshal (a non-coercible value still fails there).
//
// {{ env }} / {{ file }} interpolation runs once, after all files are merged, so a
// token declared in an earlier file can be resolved by a later overlay.
func LoadConfig(configPaths ...string) (*Config, error) {
	cfg := defaultConfig()

	if len(configPaths) == 0 {
		return nil, fmt.Errorf("at least one config file path is required")
	}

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
		if err := k.Load(file.Provider(configPath), toml.Parser()); err != nil {
			return nil, fmt.Errorf("failed to load config file %q: %w", configPath, err)
		}
	}

	// Resolve Go template tokens ({{ env }} / {{ file }}) in string leaves of the
	// file-loaded config before unmarshalling; fails closed on a missing required
	// value or a disallowed/oversize file. A token-free config is a no-op.
	k, err := interpolate(k)
	if err != nil {
		return nil, err
	}

	if err := checkHealthKeys(k); err != nil {
		return nil, err
	}

	// Unmarshal into Config struct with DecodeHooks for duration strings and for
	// comma-separated client lists
	if err := k.UnmarshalWithConf("", cfg, koanf.UnmarshalConf{
		DecoderConfig: &mapstructure.DecoderConfig{
			TagName:          "koanf",
			WeaklyTypedInput: true,
			Result:           cfg,
			DecodeHook: mapstructure.ComposeDecodeHookFunc(
				mapstructure.StringToTimeDurationHookFunc(),
				stringToClientListHook,
			),
		},
	}); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}

	return cfg, nil
}

// checkHealthKeys rejects health keys the controller would otherwise silently ignore: an
// unknown (for example misspelled) key in the controller.health,
// controller.health.database and router.health tables. A
// misspelled allowed_clients would otherwise leave the health endpoints open to every
// client. Only the controller's own health tables are inspected, because the gateway
// configuration file is shared with other components.
func checkHealthKeys(k *koanf.Koanf) error {
	for _, table := range []struct {
		path  string
		known map[string]bool
	}{
		{"controller.health", koanfKeys(reflect.TypeOf(HealthConfig{}))},
		{"controller.health.database", koanfKeys(reflect.TypeOf(HealthDatabaseConfig{}))},
		{"router.health", koanfKeys(reflect.TypeOf(RouterHealthConfig{}))},
	} {
		if err := checkTableKeys(k, table.path, table.known); err != nil {
			return err
		}
	}
	return nil
}

// checkTableKeys rejects a key in the table at path that is not one of known. A missing
// table is fine; a value set where the table belongs is not.
func checkTableKeys(k *koanf.Koanf, path string, known map[string]bool) error {
	if !k.Exists(path) {
		return nil
	}
	table, ok := k.Get(path).(map[string]interface{})
	if !ok {
		return fmt.Errorf("%s must be a table", path)
	}
	keys := make([]string, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !known[key] {
			return fmt.Errorf("%s: unknown key %q", path, key)
		}
	}
	return nil
}

// koanfKeys returns the koanf key names of a struct type's fields.
func koanfKeys(t reflect.Type) map[string]bool {
	keys := make(map[string]bool, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		if tag := t.Field(i).Tag.Get("koanf"); tag != "" {
			keys[tag] = true
		}
	}
	return keys
}

// interpolate resolves Go template tokens ({{ env }} / {{ file }}) in the merged
// config and returns a fresh koanf instance holding the expanded values. It uses a
// new instance (rather than reloading into k) so no un-expanded leaves survive. The
// file-source allowlist is the gateway-controller default, overridable via the
// shared APIP_CONFIG_FILE_SOURCE_ALLOWLIST env var. Resolved values are never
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
	deprecated, err := configcompat.MigrateDestinationGuard(expanded, "controller")
	if err != nil {
		return nil, err
	}
	if deprecated != "" {
		slog.Warn("Deprecated configuration key; rename it to http_client.destination_guard",
			slog.String("key", deprecated))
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

// defaultGRPCEventServerConfig returns the default Envoy→policy-engine ALS
// transport tuning. Shared by the collector (canonical) and the deprecated
// [analytics].grpc_event_server alias so a partial alias override migrates cleanly.
func defaultGRPCEventServerConfig() GRPCEventServerConfig {
	return GRPCEventServerConfig{
		Mode:                "uds",       // UDS mode by default
		BufferFlushInterval: 1000000000,  // 1 second
		BufferSizeBytes:     16384,       // 16 KiB
		GRPCRequestTimeout:  20000000000, // 20 seconds
		ShutdownTimeout:     600 * time.Second,
		PublicKeyPath:       "",
		PrivateKeyPath:      "",
		ALSPlainText:        true,
		MaxMessageSize:      1000000000,
		MaxHeaderLimit:      8192,
	}
}

// routerLogComponentTag prefixes the router's text access-log lines so they stay
// separable from the policy engine's and the Python executor's output on the
// container's shared stdout.
const routerLogComponentTag = "[rtr] "

// textAccessLogStartsWithComponentTag reports whether a text access-log format
// opens with routerLogComponentTag. A deployer-supplied text_format replaces the
// default outright, so the tag can go missing without anything else noticing.
//
// The tag has to lead the line, not merely appear in it: attribution works by
// anchoring on it at column 0, so a tag placed mid-format is present but useless.
func textAccessLogStartsWithComponentTag(textFormat string) bool {
	return strings.HasPrefix(textFormat, routerLogComponentTag)
}

// defaultConfig returns a Config struct with default configuration values
func defaultConfig() *Config {
	return &Config{
		Controller: Controller{
			Vault: VaultConfig{StartupWait: DefaultVaultStartupWait, PollInterval: 30 * time.Second},
			Server: ServerConfig{
				// Outbound access control for artifact URLs. On by default with
				// private and in-cluster destinations reachable; only link-local
				// (cloud metadata), unspecified and multicast addresses are refused.
				NetworkSecurity: NetworkSecurityConfig{
					AccessControl: AccessControlConfig{
						Enabled:             true,
						Mode:                netguard.ModeDeny,
						Hostnames:           []string{},
						DenyPrivateNetworks: false,
						MaxRedirects:        5,
						AllowedSchemes:      []string{"http", "https"},
					},
				},
				APIPort:                         9090,
				XDSPort:                         18000,
				ShutdownTimeout:                 15 * time.Second,
				GatewayID:                       constants.PlatformGatewayId,
				SkipInvalidDeploymentsOnStartup: false,
				ReadTimeout:                     30 * time.Second,
				ReadHeaderTimeout:               30 * time.Second,
				WriteTimeout:                    60 * time.Second,
				IdleTimeout:                     120 * time.Second,
				MaxHeaderBytes:                  1 << 20, // 1 MiB
				MaxCertificateUploadBytes:       1 << 20, // 1 MiB
				TLS: ServerTLSConfig{
					Enabled:                false,
					Port:                   9093,
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "",
					EcdhCurves:             "X25519MLKEM768,X25519,P-256",
				},
				XDSTLS: XDSServerTLSConfig{
					Enabled:                false,
					CertFile:               "./xds-certs/server.crt",
					KeyFile:                "./xds-certs/server.key",
					ClientCAFile:           "./xds-certs/ca.crt",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "",
					EcdhCurves:             "X25519MLKEM768,X25519,P-256",
				},
			},
			AdminServer: AdminServerConfig{
				Enabled:    true,
				Port:       9092,
				AllowedIPs: []string{"*"},
				Pprof: PprofConfig{
					Enabled:              false,
					BlockProfileRate:     0,
					MutexProfileFraction: 0,
				},
				ConfigDump: ConfigDumpConfig{
					Enabled: false,
				},
			},
			PolicyServer: PolicyServerConfig{
				Port: 18001,
				TLS: XDSServerTLSConfig{
					Enabled:                false,
					CertFile:               "./xds-certs/server.crt",
					KeyFile:                "./xds-certs/server.key",
					ClientCAFile:           "./xds-certs/ca.crt",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "",
					EcdhCurves:             "X25519MLKEM768,X25519,P-256",
				},
			},
			Policies: PoliciesConfig{
				DefinitionsPath:   "./default-policies",
				BuildManifestPath: "./build-manifest.yaml",
			},
			LLM: LLMConfig{
				TemplateDefinitionsPath: "./default-llm-provider-templates",
			},
			Models: ModelsConfig{
				Endpoint: ModelEndpointConfig{Provision: true, Context: DefaultModelsContext},
			},
			Storage: StorageConfig{
				Type: "sqlite",
				SQLite: SQLiteConfig{
					Path: "./data/gateway.db",
				},
				Postgres: PostgresConfig{
					Port:            5432,
					SSLMode:         "require",
					ConnectTimeout:  5 * time.Second,
					MaxOpenConns:    25,
					MaxIdleConns:    5,
					ConnMaxLifetime: 30 * time.Minute,
					ConnMaxIdleTime: 5 * time.Minute,
					ApplicationName: "gateway-controller",
				},
			},
			Auth: AuthConfig{
				Basic: BasicAuth{
					Enabled: true,
					Users:   []AuthUser{},
				},
				IDP: IDPConfig{
					Enabled:     false,
					JWKSURL:     "",
					Issuer:      "",
					RolesClaim:  "roles",
					RoleMapping: map[string][]string{},
					Audience:    []string{},
				},
			},
			Logging: LoggingConfig{
				Level:  "info",
				Format: "text",
			},
			Health: HealthConfig{
				CacheTTL: 3 * time.Second,
				Database: HealthDatabaseConfig{
					CheckTimeout:   2 * time.Second,
					StartupWait:    5 * time.Minute,
					FailureWindow:  30 * time.Second,
					FailureRatio:   0.5,
					MinAttempts:    5,
					IdlePeriod:     10 * time.Second,
					PoolSaturation: 0.9,
					PoolWaitLimit:  5 * time.Second,
				},
			},
			Metrics: MetricsConfig{
				Enabled: false,
				Port:    9091,
			},
			ControlPlane: ControlPlaneConfig{
				Host:                     "",
				Token:                    "",
				ReconnectInitial:         1 * time.Second,
				ReconnectMax:             5 * time.Minute,
				PollingInterval:          15 * time.Minute,
				InsecureSkipVerify:       true,
				DeploymentSyncEnabled:    true,
				SyncBatchSize:            50,
				APIMSyncPoolSize:         0,
				APIMSyncQueueSize:        0,
				AIWorkspaceSyncPoolSize:  0,
				AIWorkspaceSyncQueueSize: 0,
			},
			HTTPClient: HTTPClientConfig{
				Pooling: HTTPClientPoolingConfig{
					MaxIdleConns:        100,
					MaxIdleConnsPerHost: 10,
					MaxConnsPerHost:     100,
					IdleConnTimeout:     90 * time.Second,
					KeepAlive:           30 * time.Second,
				},
				Timeouts: HTTPClientTimeoutsConfig{
					Overall:        60 * time.Second, // safety-net only; see HTTPClientConfig's doc comment
					Dial:           10 * time.Second,
					TLSHandshake:   10 * time.Second,
					ResponseHeader: 10 * time.Second,
					ExpectContinue: 1 * time.Second,
				},
				TLS: HTTPClientTLSConfig{
					MinVersion:       "TLS1_2",
					MaxVersion:       "TLS1_3",
					CurvePreferences: "",
				},
				Proxy: HTTPClientProxyConfig{
					Mode: "none",
				},
				DestinationGuard: HTTPClientDestinationGuardConfig{
					Enabled: false,
				},
			},
			EventHub: EventHubConfig{
				PollInterval:    3 * time.Second,
				CleanupInterval: 10 * time.Minute,
				RetentionPeriod: 1 * time.Hour,
				Database: EventHubDatabaseConfig{
					MaxOpenConns:    5,
					MaxIdleConns:    2,
					ConnMaxLifetime: 30 * time.Minute,
					ConnMaxIdleTime: 5 * time.Minute,
				},
			},
			Audit: AuditConfig{
				Enabled: false,
				File:    AuditFileConfig{MaxSizeMB: 100},
				HTTP: AuditHTTPConfig{
					ContentType:    "application/x-ndjson",
					BatchMaxEvents: 100,
					BatchMaxBytes:  1 << 20, // 1 MiB
					FlushInterval:  5 * time.Second,
					QueueCapacity:  10000,
					RequestTimeout: 10 * time.Second,
					MaxRetries:     3,
					RetryBackoff:   1 * time.Second,
					Auth:           AuditHTTPAuthConfig{Type: AuditAuthNone},
				},
			},
			Encryption: EncryptionConfig{
				Providers: []ProviderConfig{
					{
						Type: "aesgcm",
						Keys: []EncryptionKeyConfig{
							{
								Version:  "aesgcm256-v1",
								FilePath: "./data/aesgcm-keys/default-aesgcm256-v1.bin",
							},
						},
					},
				},
			},
		},
		Router: RouterConfig{
			AccessLogs: AccessLogsConfig{
				Enabled: true,
				Format:  "text",
				JSONFields: map[string]string{
					// Deployer-supplied json_fields merge into these defaults rather than
					// replacing them, so "component" survives unless explicitly overridden.
					"component":  "rtr",
					"t":          "%START_TIME%",
					"meth":       "%REQ(:METHOD)%",
					"path":       "%REQ(X-ENVOY-ORIGINAL-PATH?:PATH)%",
					"proto":      "%PROTOCOL%",
					"respCd":     "%RESPONSE_CODE%",
					"respFlg":    "%RESPONSE_FLAGS%",
					"bytesRx":    "%BYTES_RECEIVED%",
					"bytesTx":    "%BYTES_SENT%",
					"dur":        "%DURATION%",
					"upSvcT":     "%RESP(X-ENVOY-UPSTREAM-SERVICE-TIME)%",
					"xff":        "%REQ(X-FORWARDED-FOR)%",
					"ua":         "%REQ(USER-AGENT)%",
					"reqId":      "%REQ(X-REQUEST-ID)%",
					"host":       "%REQ(:AUTHORITY)%",
					"upHost":     "%UPSTREAM_HOST%",
					"upProto":    "%UPSTREAM_PROTOCOL%",
					"upPath":     "%REQ(:PATH)%",
					"respCdDtl":  "%RESPONSE_CODE_DETAILS%",
					"connTrmDtl": "%CONNECTION_TERMINATION_DETAILS%",
					"reqTxDur":   "%REQUEST_TX_DURATION%",
					"respTxDur":  "%RESPONSE_TX_DURATION%",
					"reqDur":     "%REQUEST_DURATION%",
					"respDur":    "%RESPONSE_DURATION%",
					"sni":        "%REQUESTED_SERVER_NAME%",
					"tlsVer":     "%DOWNSTREAM_TLS_VERSION%",
					"peerSubj":   "%DOWNSTREAM_PEER_SUBJECT%",
					"peerFp":     "%DOWNSTREAM_PEER_FINGERPRINT_256%",
					"upTlsFail":  "%UPSTREAM_TRANSPORT_FAILURE_REASON%",
				},
				// routerLogComponentTag identifies the router on the container's shared
				// stdout; keep it when overriding. The JSON variant uses the "component"
				// field instead.
				TextFormat: routerLogComponentTag + "[%START_TIME%] \"%REQ(:METHOD)% %REQ(X-ENVOY-ORIGINAL-PATH?:PATH)% %PROTOCOL%\" " +
					"%REQ(:PATH)% %UPSTREAM_PROTOCOL% %RESPONSE_CODE% %RESPONSE_FLAGS% %RESPONSE_CODE_DETAILS% " +
					"%CONNECTION_TERMINATION_DETAILS% %BYTES_RECEIVED% %BYTES_SENT% %DURATION% " +
					"%REQUEST_TX_DURATION% %RESPONSE_TX_DURATION% %REQUEST_DURATION% %RESPONSE_DURATION% " +
					"\"%REQ(X-FORWARDED-FOR)%\" \"%REQ(USER-AGENT)%\" \"%REQ(X-REQUEST-ID)%\" " +
					"\"%REQ(:AUTHORITY)%\" \"%UPSTREAM_HOST%\"\n",
			},
			ListenerPort: 8080,
			HTTPSEnabled: true,
			HTTPSPort:    8443,
			Lua: RouterLuaConfig{
				RequestTransformation: LuaScriptConfig{
					ScriptPath: DefaultLuaScriptPath,
				},
			},
			LuaScriptPath: DefaultLuaScriptPath,
			DownstreamTLS: DownstreamTLS{
				CertPath:                      "./listener-certs/default-listener.crt",
				KeyPath:                       "./listener-certs/default-listener.key",
				MinimumProtocolVersion:        "TLS1_2",
				MaximumProtocolVersion:        "TLS1_3",
				Ciphers:                       "ECDHE-ECDSA-AES128-GCM-SHA256,ECDHE-RSA-AES128-GCM-SHA256,ECDHE-ECDSA-AES128-SHA,ECDHE-RSA-AES128-SHA,AES128-GCM-SHA256,AES128-SHA,ECDHE-ECDSA-AES256-GCM-SHA384,ECDHE-RSA-AES256-GCM-SHA384,ECDHE-ECDSA-AES256-SHA,ECDHE-RSA-AES256-SHA,AES256-GCM-SHA384,AES256-SHA",
				EcdhCurves:                    "X25519,P-256",
				MtlsRequiresDedicatedHostname: false,
				ClientCertificateRequest:      ClientCertificateRequestMtlsHostnames,
				ClientCertificateHeader: ClientCertificateHeader{
					Name:     DefaultClientCertificateHeaderName,
					TrustAny: false,
				},
			},
			GatewayHost: "*",
			Upstream: RouterUpstream{
				TLS: UpstreamTLS{
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "ECDHE-ECDSA-AES128-GCM-SHA256,ECDHE-RSA-AES128-GCM-SHA256,ECDHE-ECDSA-AES128-SHA,ECDHE-RSA-AES128-SHA,AES128-GCM-SHA256,AES128-SHA,ECDHE-ECDSA-AES256-GCM-SHA384,ECDHE-RSA-AES256-GCM-SHA384,ECDHE-ECDSA-AES256-SHA,ECDHE-RSA-AES256-SHA,AES256-GCM-SHA384,AES256-SHA",
					EcdhCurves:             "X25519,P-256",
					TrustedCertPath:        "/etc/ssl/certs/ca-certificates.crt",
					CustomCertsPath:        "./certificates",
					VerifyHostName:         true,
					DisableSslVerification: false,
					PresentDefaultIdentity: true,
				},
				Timeouts: UpstreamTimeouts{
					RouteTimeoutMs:     60000,
					RouteIdleTimeoutMs: 300000,
					ConnectTimeoutMs:   5000,
				},
			},
			PolicyEngine: PolicyEngineConfig{
				Mode:                   "uds",           // UDS mode by default
				Host:                   "policy-engine", // Only used in TCP mode
				Port:                   9001,            // Only used in TCP mode
				TimeoutMs:              60000,
				MessageTimeoutMs:       60000,
				EnableEmptyChainBypass: true,
				TLS: PolicyEngineTLS{
					Enabled:    false,
					CertPath:   "",
					KeyPath:    "",
					CAPath:     "",
					ServerName: "",
					SkipVerify: false,
				},
			},
			VHosts: VHostsConfig{
				Main:    VHostEntry{Default: "*"},
				Sandbox: VHostEntry{Default: "sandbox-*"},
			},
			TracingServiceName: "router",
			HTTPListener: HTTPListenerConfig{
				ServerHeaderTransformation: commonconstants.OVERWRITE,
				ServerHeaderValue:          commonconstants.ServerName,
				Timeouts: HCMTimeouts{
					RequestTimeout:        0,               // 0s = disabled (Envoy default)
					RequestHeadersTimeout: 0,               // 0s = disabled (Envoy default)
					StreamIdleTimeout:     5 * time.Minute, // Envoy default
					IdleTimeout:           1 * time.Hour,   // Envoy default (connection-level)
				},
				PerConnectionBufferLimitBytes: 1048576,                        // 1 MiB, matches Envoy's built-in default
				DisablePathNormalization:      false,                          // Path normalization enabled by default
				ReturnRequestIDInResponse:     true,                           // x-request-id returned by default
				PathWithEscapedSlashesAction:  commonconstants.KEEP_UNCHANGED, // Leave escaped-slash paths unchanged by default
				AllowPathCaseVariants:         false,                          // Case variants of a route's path get a 404 by default
			},
		},
		Redis: counterstore.DefaultConfig(),
		Analytics: AnalyticsConfig{
			Enabled:           false,
			EnabledPublishers: []string{"moesif"},
			Publishers: AnalyticsPublishersConfig{
				Moesif: MoesifPublisherConfig{
					ApplicationID:      "",
					BaseURL:            "https://api.moesif.net",
					PublishInterval:    5,
					EventQueueSize:     10000,
					BatchSize:          50,
					TimerWakeupSeconds: 3,
				},
			},
			// Deprecated alias: default mirrors the collector so a partial
			// [analytics.grpc_event_server] override migrates cleanly.
			GRPCEventServerCfg: defaultGRPCEventServerConfig(),
			AllowPayloads:      false,
			SendRequestBody:    false,
			SendResponseBody:   false,
		},
		Collector: CollectorConfig{
			RequestBody:     false,
			ResponseBody:    false,
			RequestHeaders:  false,
			ResponseHeaders: false,
			Server:          defaultGRPCEventServerConfig(),
		},
		TracingConfig: TracingConfig{
			Enabled:        false,
			Endpoint:       "otel-collector:4317",
			Protocol:       TracingProtocolGRPC,
			Insecure:       true,
			ServiceVersion: "1.0.0", BatchTimeout: 1 * time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
		APIKey: APIKeyConfig{
			APIKeysPerUserPerAPI: 10,
			Algorithm:            constants.HashingAlgorithmSHA256,
			MinKeyLength:         constants.DefaultMinAPIKeyLength,
			MaxKeyLength:         constants.DefaultMaxAPIKeyLength,
		},
		ImmutableGateway: ImmutableGatewayConfig{
			Enabled:      false,
			ArtifactsDir: "/etc/api-platform-gateway/immutable_gateway/artifacts",
		},
		MCP: MCPConfig{
			// Default to the current behaviour: the "/mcp" resource path is NOT appended
			// to the MCP backend upstream. Set to true to restore the legacy behaviour.
			AppendResourcePathToBackend: false,
		},
		Signing: SigningConfig{
			JWKSEndpointEnabled: true,
		},
	}
}

// Validate validates the configuration
func (c *Config) Validate() error {
	if c.TracingConfig.Enabled {
		if p := c.TracingConfig.Protocol; p != "" && p != TracingProtocolGRPC && p != TracingProtocolHTTP {
			return fmt.Errorf("tracing.protocol must be %q or %q, got %q", TracingProtocolGRPC, TracingProtocolHTTP, p)
		}
	}
	if err := counterstore.ValidateSettings(c.Redis); err != nil {
		return err
	}
	if err := validateAuditConfig(&c.Controller.Audit); err != nil {
		return err
	}

	// Immutable mode requires SQLite — it starts with a fresh in-container DB on every boot,
	// which is incompatible with external shared databases like Postgres.
	if c.ImmutableGateway.Enabled && !strings.EqualFold(c.Controller.Storage.Type, "sqlite") {
		return fmt.Errorf("immutable_gateway.enabled=true requires storage.type=sqlite; got %q. "+
			"Immutable mode starts with a fresh in-container database on every boot and is incompatible with external databases",
			c.Controller.Storage.Type)
	}

	// Validate storage type
	validStorageTypes := []string{"sqlite", "postgres", "sqlserver"}
	isValidType := false
	for _, t := range validStorageTypes {
		if c.Controller.Storage.Type == t {
			isValidType = true
			break
		}
	}
	if !isValidType {
		return fmt.Errorf("storage.type must be one of: sqlite, postgres, sqlserver, got: %s", c.Controller.Storage.Type)
	}

	// Validate SQLite configuration
	if c.Controller.Storage.Type == "sqlite" && c.Controller.Storage.EffectiveSQLitePath() == "" {
		return fmt.Errorf("storage.sqlite.path is required when storage.type is 'sqlite'")
	}

	// Validate PostgreSQL configuration
	if c.Controller.Storage.Type == "postgres" {
		pg := c.Controller.Storage.EffectivePostgresConfig()
		if c.Controller.Storage.Database != nil {
			driver := strings.TrimSpace(c.Controller.Storage.Database.Driver)
			if driver != "" && !strings.EqualFold(driver, "postgres") {
				return fmt.Errorf("storage.database.driver must be 'postgres' when storage.type is 'postgres', got: %s", driver)
			}
		}

		if pg.DSN == "" {
			if pg.Host == "" {
				return fmt.Errorf("storage.postgres.host is required when storage.type is 'postgres' and storage.postgres.dsn is empty")
			}
			if pg.Database == "" {
				return fmt.Errorf("storage.postgres.database is required when storage.type is 'postgres' and storage.postgres.dsn is empty")
			}
			if pg.User == "" {
				return fmt.Errorf("storage.postgres.user is required when storage.type is 'postgres' and storage.postgres.dsn is empty")
			}
		}

		if pg.Port <= 0 {
			pg.Port = 5432
		}
		if pg.Port > 65535 {
			return fmt.Errorf("storage.postgres.port must be between 1 and 65535, got: %d", pg.Port)
		}

		if pg.SSLMode == "" {
			pg.SSLMode = "require"
		}
		validSSLModes := []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}
		isValidSSLMode := false
		for _, mode := range validSSLModes {
			if strings.EqualFold(pg.SSLMode, mode) {
				pg.SSLMode = mode
				isValidSSLMode = true
				break
			}
		}
		if !isValidSSLMode {
			return fmt.Errorf("storage.postgres.sslmode must be one of: disable, allow, prefer, require, verify-ca, verify-full, got: %s", pg.SSLMode)
		}

		if pg.ConnectTimeout <= 0 {
			pg.ConnectTimeout = 5 * time.Second
		}

		if pg.MaxOpenConns == 0 {
			pg.MaxOpenConns = 25
		}
		if pg.MaxOpenConns < 1 {
			return fmt.Errorf("storage.postgres.max_open_conns must be >= 1, got: %d", pg.MaxOpenConns)
		}

		if pg.MaxIdleConns == 0 {
			pg.MaxIdleConns = 5
		}
		if pg.MaxIdleConns < 0 {
			return fmt.Errorf("storage.postgres.max_idle_conns must be >= 0, got: %d", pg.MaxIdleConns)
		}
		if pg.MaxIdleConns > pg.MaxOpenConns {
			pg.MaxIdleConns = pg.MaxOpenConns
		}

		if pg.ConnMaxLifetime == 0 {
			pg.ConnMaxLifetime = 30 * time.Minute
		}
		if pg.ConnMaxLifetime < 0 {
			return fmt.Errorf("storage.postgres.conn_max_lifetime must be >= 0, got: %s", pg.ConnMaxLifetime)
		}

		if pg.ConnMaxIdleTime == 0 {
			pg.ConnMaxIdleTime = 5 * time.Minute
		}
		if pg.ConnMaxIdleTime < 0 {
			return fmt.Errorf("storage.postgres.conn_max_idle_time must be >= 0, got: %s", pg.ConnMaxIdleTime)
		}

		if pg.ApplicationName == "" {
			pg.ApplicationName = "gateway-controller"
		}

		c.Controller.Storage.Postgres = pg
	}

	// Validate SQL Server configuration
	if c.Controller.Storage.Type == "sqlserver" {
		if c.Controller.Storage.Database == nil {
			return fmt.Errorf("storage.database is required when storage.type is 'sqlserver'")
		}
		ms := c.Controller.Storage.Database

		if ms.Driver == "" {
			ms.Driver = "sqlserver"
		}
		if !strings.EqualFold(ms.Driver, "sqlserver") && !strings.EqualFold(ms.Driver, "mssql") {
			return fmt.Errorf("storage.database.driver must be one of: sqlserver, mssql, got: %s", ms.Driver)
		}

		if ms.DSN == "" {
			if ms.Host == "" {
				return fmt.Errorf("storage.database.host is required when storage.type is 'sqlserver' and storage.database.dsn is empty")
			}
			if ms.Database == "" {
				return fmt.Errorf("storage.database.database is required when storage.type is 'sqlserver' and storage.database.dsn is empty")
			}
			if ms.User == "" {
				return fmt.Errorf("storage.database.user is required when storage.type is 'sqlserver' and storage.database.dsn is empty")
			}
		}

		if ms.Port <= 0 {
			ms.Port = 1433
		}
		if ms.Port > 65535 {
			return fmt.Errorf("storage.database.port must be between 1 and 65535, got: %d", ms.Port)
		}

		encrypt := getDatabaseOption(ms.Options, "encrypt")
		if encrypt == "" {
			encrypt = defaultSQLServerEncrypt
		}
		isValidEncrypt := false
		for _, e := range validSQLServerEncryptModes {
			if strings.EqualFold(encrypt, e) {
				encrypt = e
				isValidEncrypt = true
				break
			}
		}
		if !isValidEncrypt {
			return fmt.Errorf("storage.database.options.encrypt must be one of: %s, got: %s",
				strings.Join(validSQLServerEncryptModes, ", "), encrypt)
		}
		setDatabaseOption(ms.Options, "encrypt", encrypt)

		if trustServerCertificate := getDatabaseOption(ms.Options, "trust_server_certificate"); trustServerCertificate != "" {
			if _, err := strconv.ParseBool(trustServerCertificate); err != nil {
				return fmt.Errorf("storage.database.options.trust_server_certificate must be boolean, got: %s", trustServerCertificate)
			}
		}

		if ms.ConnectTimeout <= 0 {
			ms.ConnectTimeout = 5 * time.Second
		}

		if ms.MaxOpenConns == 0 {
			ms.MaxOpenConns = 25
		}
		if ms.MaxOpenConns < 1 {
			return fmt.Errorf("storage.database.max_open_conns must be >= 1, got: %d", ms.MaxOpenConns)
		}

		if ms.MaxIdleConns == 0 {
			ms.MaxIdleConns = 5
		}
		if ms.MaxIdleConns < 0 {
			return fmt.Errorf("storage.database.max_idle_conns must be >= 0, got: %d", ms.MaxIdleConns)
		}
		if ms.MaxIdleConns > ms.MaxOpenConns {
			ms.MaxIdleConns = ms.MaxOpenConns
		}

		if ms.ConnMaxLifetime == 0 {
			ms.ConnMaxLifetime = 30 * time.Minute
		}
		if ms.ConnMaxLifetime < 0 {
			return fmt.Errorf("storage.database.conn_max_lifetime must be >= 0, got: %s", ms.ConnMaxLifetime)
		}

		if ms.ConnMaxIdleTime == 0 {
			ms.ConnMaxIdleTime = 5 * time.Minute
		}
		if ms.ConnMaxIdleTime < 0 {
			return fmt.Errorf("storage.database.conn_max_idle_time must be >= 0, got: %s", ms.ConnMaxIdleTime)
		}

		if ms.ApplicationName == "" {
			ms.ApplicationName = "gateway-controller"
		}
	}

	// Validate access log format
	if c.Router.AccessLogs.Format != "json" && c.Router.AccessLogs.Format != "text" {
		return fmt.Errorf("router.access_logs.format must be either 'json' or 'text', got: %s", c.Router.AccessLogs.Format)
	}

	// Validate access log fields if access logs are enabled
	if c.Router.AccessLogs.Enabled {
		if c.Router.AccessLogs.Format == "json" {
			if len(c.Router.AccessLogs.JSONFields) == 0 {
				return fmt.Errorf("router.access_logs.json_fields must be configured when format is 'json'")
			}
		} else if c.Router.AccessLogs.Format == "text" {
			if c.Router.AccessLogs.TextFormat == "" {
				return fmt.Errorf("router.access_logs.text_format must be configured when format is 'text'")
			}
			// Warn rather than fail: an operator may have dropped the tag on purpose,
			// and refusing to start over a log-formatting choice would be worse than
			// the ambiguity it causes.
			if !textAccessLogStartsWithComponentTag(c.Router.AccessLogs.TextFormat) {
				slog.Warn("router.access_logs.text_format does not start with " + routerLogComponentTag +
					"; router access-log lines will not be attributable on the container's shared stdout")
			}
		}
	}

	// Validate log level
	validLevels := []string{"debug", "info", "warn", "warning", "error"}
	isValidLevel := false
	for _, level := range validLevels {
		if strings.ToLower(c.Controller.Logging.Level) == level {
			isValidLevel = true
			break
		}
	}
	if !isValidLevel {
		return fmt.Errorf("logging.level must be one of: debug, info, warn, error, got: %s", c.Controller.Logging.Level)
	}

	// Validate log format
	if c.Controller.Logging.Format != "json" && c.Controller.Logging.Format != "text" {
		return fmt.Errorf("logging.format must be either 'json' or 'text', got: %s", c.Controller.Logging.Format)
	}

	// Validate ports
	if c.Controller.Server.APIPort < 1 || c.Controller.Server.APIPort > 65535 {
		return fmt.Errorf("server.api_port must be between 1 and 65535, got: %d", c.Controller.Server.APIPort)
	}

	if c.Controller.Server.XDSPort < 1 || c.Controller.Server.XDSPort > 65535 {
		return fmt.Errorf("server.xds_port must be between 1 and 65535, got: %d", c.Controller.Server.XDSPort)
	}

	if strings.TrimSpace(c.Controller.Server.GatewayID) == "" {
		return fmt.Errorf("server.gateway_id is required and cannot be empty")
	}

	if c.Controller.Server.ReadTimeout <= 0 {
		return fmt.Errorf("server.read_timeout must be positive, got: %s", c.Controller.Server.ReadTimeout)
	}
	if c.Controller.Server.ReadHeaderTimeout <= 0 {
		return fmt.Errorf("server.read_header_timeout must be positive, got: %s", c.Controller.Server.ReadHeaderTimeout)
	}
	if c.Controller.Server.WriteTimeout <= 0 {
		return fmt.Errorf("server.write_timeout must be positive, got: %s", c.Controller.Server.WriteTimeout)
	}
	if c.Controller.Server.IdleTimeout <= 0 {
		return fmt.Errorf("server.idle_timeout must be positive, got: %s", c.Controller.Server.IdleTimeout)
	}
	if c.Controller.Server.MaxHeaderBytes <= 0 {
		return fmt.Errorf("server.max_header_bytes must be positive, got: %d", c.Controller.Server.MaxHeaderBytes)
	}
	if c.Controller.Server.MaxCertificateUploadBytes <= 0 {
		return fmt.Errorf("server.max_certificate_upload_bytes must be positive, got: %d", c.Controller.Server.MaxCertificateUploadBytes)
	}

	// Validate REST API TLS config
	if c.Controller.Server.TLS.Enabled {
		if c.Controller.Server.TLS.Port < 1 || c.Controller.Server.TLS.Port > 65535 {
			return fmt.Errorf("server.tls.port must be between 1 and 65535, got: %d", c.Controller.Server.TLS.Port)
		}
		if c.Controller.Server.TLS.Port == c.Controller.Server.APIPort {
			return fmt.Errorf("server.tls.port cannot be same as server.api_port")
		}
		if c.Controller.Server.TLS.Port == c.Controller.Server.XDSPort {
			return fmt.Errorf("server.tls.port cannot be same as server.xds_port")
		}
		if c.Controller.Server.TLS.CertPath == "" {
			return fmt.Errorf("server.tls.cert_path is required when server.tls.enabled")
		}
		if c.Controller.Server.TLS.KeyPath == "" {
			return fmt.Errorf("server.tls.key_path is required when server.tls.enabled")
		}
		if err := ValidateServerTLSVersions(c.Controller.Server.TLS.MinimumProtocolVersion, c.Controller.Server.TLS.MaximumProtocolVersion); err != nil {
			return fmt.Errorf("server.tls: %w", err)
		}
		if _, err := ParseServerCiphers(c.Controller.Server.TLS.Ciphers); err != nil {
			return fmt.Errorf("server.tls.ciphers: %w", err)
		}
		if _, err := ParseServerEcdhCurves(c.Controller.Server.TLS.EcdhCurves); err != nil {
			return fmt.Errorf("server.tls.ecdh_curves: %w", err)
		}
	}

	// Validate main xDS server mTLS config (serves Envoy on server.xds_port)
	if err := ValidateXDSServerTLS("server.xds_tls", c.Controller.Server.XDSTLS); err != nil {
		return err
	}

	// Validate policy xDS server mTLS config (serves the policy-engine on policy_server.port)
	if err := ValidateXDSServerTLS("policy_server.tls", c.Controller.PolicyServer.TLS); err != nil {
		return err
	}

	if c.Controller.AdminServer.Enabled {
		if c.Controller.AdminServer.Port < 1 || c.Controller.AdminServer.Port > 65535 {
			return fmt.Errorf("admin_server.port must be between 1 and 65535, got: %d", c.Controller.AdminServer.Port)
		}
		if c.Controller.AdminServer.Port == c.Controller.Server.APIPort {
			return fmt.Errorf("admin_server.port cannot be same as server.api_port")
		}
		if c.Controller.AdminServer.Port == c.Controller.Server.XDSPort {
			return fmt.Errorf("admin_server.port cannot be same as server.xds_port")
		}
		if c.Controller.Server.TLS.Enabled && c.Controller.AdminServer.Port == c.Controller.Server.TLS.Port {
			return fmt.Errorf("admin_server.port cannot be same as server.tls.port")
		}
	}

	// Validate metrics config
	if c.Controller.Metrics.Enabled {
		if c.Controller.Metrics.Port < 1 || c.Controller.Metrics.Port > 65535 {
			return fmt.Errorf("metrics.port must be between 1 and 65535, got: %d", c.Controller.Metrics.Port)
		}
		if c.Controller.Metrics.Port == c.Controller.Server.APIPort {
			return fmt.Errorf("metrics.port cannot be same as server.api_port")
		}
		if c.Controller.Metrics.Port == c.Controller.Server.XDSPort {
			return fmt.Errorf("metrics.port cannot be same as server.xds_port")
		}
		if c.Controller.AdminServer.Enabled && c.Controller.Metrics.Port == c.Controller.AdminServer.Port {
			return fmt.Errorf("metrics.port cannot be same as admin_server.port")
		}
		if c.Controller.Server.TLS.Enabled && c.Controller.Metrics.Port == c.Controller.Server.TLS.Port {
			return fmt.Errorf("metrics.port cannot be same as server.tls.port")
		}
	}

	if c.Router.ListenerPort < 1 || c.Router.ListenerPort > 65535 {
		return fmt.Errorf("router.listener_port must be between 1 and 65535, got: %d", c.Router.ListenerPort)
	}

	// Validate HTTPS port if HTTPS is enabled
	if c.Router.HTTPSEnabled {
		if c.Router.HTTPSPort < 1 || c.Router.HTTPSPort > 65535 {
			return fmt.Errorf("router.https_port must be between 1 and 65535, got: %d", c.Router.HTTPSPort)
		}
	}

	// Validated regardless of https_enabled, since trust_any lets the header
	// arrive over plaintext. An empty name becomes the default so the router
	// and the policy agree on it.
	if c.Router.DownstreamTLS.ClientCertificateHeader.Name == "" {
		c.Router.DownstreamTLS.ClientCertificateHeader.Name = DefaultClientCertificateHeaderName
	}
	if err := ValidateClientCertificateHeaderName(c.Router.DownstreamTLS.ClientCertificateHeader.Name); err != nil {
		return err
	}

	switch c.Router.DownstreamTLS.ClientCertificateRequest {
	case ClientCertificateRequestMtlsHostnames, ClientCertificateRequestAllConnections:
	default:
		return fmt.Errorf("router.downstream_tls.client_certificate_request must be one of: %s, %s, got: %s",
			ClientCertificateRequestMtlsHostnames, ClientCertificateRequestAllConnections,
			c.Router.DownstreamTLS.ClientCertificateRequest)
	}

	// Validate EventHub configuration
	eh := &c.Controller.EventHub
	if eh.PollInterval <= 0 {
		return fmt.Errorf("event_hub.poll_interval must be positive, got: %s", eh.PollInterval)
	}
	if eh.CleanupInterval <= 0 {
		return fmt.Errorf("event_hub.cleanup_interval must be positive, got: %s", eh.CleanupInterval)
	}
	if eh.RetentionPeriod <= 0 {
		return fmt.Errorf("event_hub.retention_period must be positive, got: %s", eh.RetentionPeriod)
	}

	// Validate control plane configuration
	if err := c.validateControlPlaneConfig(); err != nil {
		return err
	}

	// Validate TLS configuration
	if err := c.validateTLSConfig(); err != nil {
		return err
	}

	// Validate timeout configuration
	if err := c.validateTimeoutConfig(); err != nil {
		return err
	}

	// Validate policy engine configuration
	if err := c.validatePolicyEngineConfig(); err != nil {
		return err
	}

	// Validate the artifact-template env allow list; a malformed entry refuses
	// startup rather than being silently ignored.
	if _, err := c.ArtifactEnvAccessPolicy(); err != nil {
		return err
	}

	// Validate network access control; a malformed hostname pattern or an allow
	// mode with no hostnames refuses startup.
	if _, _, err := c.ArtifactAccessControlPolicy(); err != nil {
		return err
	}

	// Validate vhost configuration
	if err := c.validateVHostsConfig(); err != nil {
		return err
	}

	if err := c.validateCollectorConfig(); err != nil {
		return err
	}

	// Validate authentication configuration
	if err := c.validateAuthConfig(); err != nil {
		return err
	}

	if err := c.validateHTTPListenerConfig(); err != nil {
		return err
	}

	// After the listener: an unset model body limit defaults to the listener's
	// buffer limit, which validateHTTPListenerConfig has just defaulted.
	if err := c.validateModelsConfig(); err != nil {
		return err
	}

	// Validate API key configuration
	if err := c.validateAPIKeyConfig(); err != nil {
		return err
	}

	// Validate health check configuration
	if err := c.validateHealthConfig(); err != nil {
		return err
	}

	// Validate subscriptions configuration (subscription token encryption key when set)
	if err := c.validateSubscriptionsConfig(); err != nil {
		return err
	}

	// Validate external secret resolvers (vault:// references)
	if err := c.validateVaultConfig(); err != nil {
		return err
	}

	return nil
}

// DefaultVaultStartupWait is the default controller.vault.startup_wait.
const DefaultVaultStartupWait = 60 * time.Second

// validateVaultConfig checks every external secret resolver. Adapters repeat
// the path checks when they are built; this reports mistakes at load time.
func (c *Config) validateVaultConfig() error {
	if interval := c.Controller.Vault.PollInterval; interval != 0 && interval < time.Second {
		return fmt.Errorf("controller.vault.poll_interval must be zero or at least 1s")
	}
	if c.Controller.Vault.StartupWait < 0 {
		return fmt.Errorf("controller.vault.startup_wait must not be negative")
	}
	seen := make(map[string]struct{}, len(c.Controller.Vault.Resolvers))
	for i, r := range c.Controller.Vault.Resolvers {
		field := fmt.Sprintf("controller.vault.resolvers[%d]", i)

		if !vault.ValidResolverName(r.Name) {
			return fmt.Errorf("%s.name %q must be a lower-case DNS label (letters, digits and '-')", field, r.Name)
		}
		if _, dup := seen[r.Name]; dup {
			return fmt.Errorf("%s.name %q is configured more than once", field, r.Name)
		}
		seen[r.Name] = struct{}{}

		if r.Type != "openbao" {
			return fmt.Errorf("%s.type %q is not supported (supported: openbao)", field, r.Type)
		}
		addr := strings.TrimSpace(r.Address)
		if addr == "" {
			return fmt.Errorf("%s.address is required", field)
		}
		u, err := url.Parse(addr)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s.address must be an http or https URL with a host", field)
		}
		if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("%s.address must not contain credentials, a query or a fragment", field)
		}
		if mount := strings.Trim(strings.TrimSpace(r.Mount), "/"); mount != "" {
			if err := vault.ValidatePath(mount); err != nil {
				return fmt.Errorf("%s.mount: %w", field, err)
			}
		}
		if ns := strings.Trim(strings.TrimSpace(r.Namespace), "/"); ns != "" {
			if err := vault.ValidatePath(ns); err != nil {
				return fmt.Errorf("%s.namespace: %w", field, err)
			}
		}
		if r.RequestTimeout < 0 {
			return fmt.Errorf("%s.request_timeout must not be negative", field)
		}

		hasToken := strings.TrimSpace(r.Auth.TokenFile) != ""
		hasKube := strings.TrimSpace(r.Auth.Kubernetes.Role) != ""
		hasAppRole := strings.TrimSpace(r.Auth.AppRole.RoleID) != ""
		set := 0
		for _, b := range []bool{hasToken, hasKube, hasAppRole} {
			if b {
				set++
			}
		}
		switch {
		case set > 1:
			return fmt.Errorf("%s.auth must set exactly one of token_file, kubernetes.role and approle.role_id", field)
		case set == 0:
			return fmt.Errorf("%s.auth requires token_file, kubernetes.role or approle.role_id", field)
		}
		if hasAppRole {
			if strings.ContainsAny(r.Auth.AppRole.RoleID, "\r\n") {
				return fmt.Errorf("%s.auth.approle.role_id must be a single line", field)
			}
			if strings.TrimSpace(r.Auth.AppRole.SecretIDFile) == "" {
				return fmt.Errorf("%s.auth.approle.secret_id_file is required", field)
			}
			if mp := strings.Trim(strings.TrimSpace(r.Auth.AppRole.MountPath), "/"); mp != "" {
				if err := vault.ValidatePath(mp); err != nil {
					return fmt.Errorf("%s.auth.approle.mount_path: %w", field, err)
				}
			}
		}
		if mp := strings.Trim(strings.TrimSpace(r.Auth.Kubernetes.MountPath), "/"); hasKube && mp != "" {
			if err := vault.ValidatePath(mp); err != nil {
				return fmt.Errorf("%s.auth.kubernetes.mount_path: %w", field, err)
			}
		}
	}
	return nil
}

// validateControlPlaneConfig validates the control plane configuration
func (c *Config) validateControlPlaneConfig() error {
	cp := &c.Controller.ControlPlane

	// If no host is set, the gateway runs in standalone mode — skip all CP validation.
	if cp.Host == "" {
		// A token without a host is a misconfiguration.
		if cp.Token != "" {
			return fmt.Errorf("controlplane.host is required when controlplane.token is set")
		}
		return nil
	}

	// Validate reconnection intervals
	if cp.ReconnectInitial <= 0 {
		return fmt.Errorf("controlplane.reconnect_initial must be positive, got: %s", cp.ReconnectInitial)
	}

	if cp.ReconnectMax <= 0 {
		return fmt.Errorf("controlplane.reconnect_max must be positive, got: %s", cp.ReconnectMax)
	}

	if cp.ReconnectInitial > cp.ReconnectMax {
		return fmt.Errorf("controlplane.reconnect_initial (%s) must be <= controlplane.reconnect_max (%s)",
			cp.ReconnectInitial, cp.ReconnectMax)
	}

	// Validate polling interval
	if cp.PollingInterval <= 0 {
		return fmt.Errorf("controlplane.polling_interval must be positive, got: %s", cp.PollingInterval)
	}

	// Validate sync batch size
	if cp.SyncBatchSize <= 0 {
		return fmt.Errorf("controlplane.sync_batch_size must be positive, got: %d", cp.SyncBatchSize)
	}

	return nil
}

// validateTLSConfig validates the upstream TLS configuration
func (c *Config) validateTLSConfig() error {
	// Validate TLS protocol versions
	validTLSVersions := []string{
		constants.TLSVersion10,
		constants.TLSVersion11,
		constants.TLSVersion12,
		constants.TLSVersion13,
	}

	// Validate minimum TLS version
	minVersion := c.Router.Upstream.TLS.MinimumProtocolVersion
	if minVersion == "" {
		return fmt.Errorf("router.upstream.tls.minimum_protocol_version is required")
	}

	isValidMinVersion := false
	for _, version := range validTLSVersions {
		if minVersion == version {
			isValidMinVersion = true
			break
		}
	}
	if !isValidMinVersion {
		return fmt.Errorf("router.upstream.tls.minimum_protocol_version must be one of: %s, got: %s",
			strings.Join(validTLSVersions, ", "), minVersion)
	}

	// Validate maximum TLS version
	maxVersion := c.Router.Upstream.TLS.MaximumProtocolVersion
	if maxVersion == "" {
		return fmt.Errorf("router.upstream.tls.maximum_protocol_version is required")
	}

	isValidMaxVersion := false
	for _, version := range validTLSVersions {
		if maxVersion == version {
			isValidMaxVersion = true
			break
		}
	}
	if !isValidMaxVersion {
		return fmt.Errorf("router.upstream.tls.maximum_protocol_version must be one of: %s, got: %s",
			strings.Join(validTLSVersions, ", "), maxVersion)
	}

	// Validate that minimum version is not greater than maximum version
	tlsVersionOrder := map[string]int{
		constants.TLSVersion10: constants.TLSVersionOrderTLS10,
		constants.TLSVersion11: constants.TLSVersionOrderTLS11,
		constants.TLSVersion12: constants.TLSVersionOrderTLS12,
		constants.TLSVersion13: constants.TLSVersionOrderTLS13,
	}

	if tlsVersionOrder[minVersion] > tlsVersionOrder[maxVersion] {
		return fmt.Errorf("router.upstream.tls.minimum_protocol_version (%s) cannot be greater than maximum_protocol_version (%s)",
			minVersion, maxVersion)
	}

	// Validate cipher suites format (basic validation - ensure it's not empty if provided)
	ciphers := c.Router.Upstream.TLS.Ciphers
	if ciphers != "" {
		// Basic validation: ensure ciphers don't contain invalid characters
		if strings.Contains(ciphers, constants.CipherInvalidChars1) || strings.Contains(ciphers, constants.CipherInvalidChars2) {
			return fmt.Errorf("router.upstream.tls.ciphers contains invalid characters (use comma-separated values)")
		}

		// Ensure cipher list is not just whitespace
		if strings.TrimSpace(ciphers) == "" {
			return fmt.Errorf("router.upstream.tls.ciphers cannot be empty or whitespace only")
		}
	}

	// Validate ECDH curves
	if err := validateEcdhCurves("router.upstream.tls.ecdh_curves", c.Router.Upstream.TLS.EcdhCurves); err != nil {
		return err
	}

	// Validate trusted cert path if SSL verification is enabled
	if !c.Router.Upstream.TLS.DisableSslVerification && c.Router.Upstream.TLS.TrustedCertPath == "" {
		return fmt.Errorf("router.upstream.tls.trusted_cert_path is required when SSL verification is enabled")
	}

	// Validate downstream TLS configuration if HTTPS is enabled
	if c.Router.HTTPSEnabled {
		if err := c.validateDownstreamTLSConfig(); err != nil {
			return err
		}
	}

	return nil
}

// validateDownstreamTLSConfig validates the downstream (listener) TLS configuration
func (c *Config) validateDownstreamTLSConfig() error {
	// Validate TLS protocol versions
	validTLSVersions := []string{
		constants.TLSVersion10,
		constants.TLSVersion11,
		constants.TLSVersion12,
		constants.TLSVersion13,
	}

	// Validate certificate and key paths
	if c.Router.DownstreamTLS.CertPath == "" {
		return fmt.Errorf("router.downstream_tls.cert_path is required when HTTPS is enabled")
	}

	if c.Router.DownstreamTLS.KeyPath == "" {
		return fmt.Errorf("router.downstream_tls.key_path is required when HTTPS is enabled")
	}

	// Validate minimum TLS version
	minVersion := c.Router.DownstreamTLS.MinimumProtocolVersion
	if minVersion == "" {
		return fmt.Errorf("router.downstream_tls.minimum_protocol_version is required")
	}

	isValidMinVersion := false
	for _, version := range validTLSVersions {
		if minVersion == version {
			isValidMinVersion = true
			break
		}
	}
	if !isValidMinVersion {
		return fmt.Errorf("router.downstream_tls.minimum_protocol_version must be one of: %s, got: %s",
			strings.Join(validTLSVersions, ", "), minVersion)
	}

	// Validate maximum TLS version
	maxVersion := c.Router.DownstreamTLS.MaximumProtocolVersion
	if maxVersion == "" {
		return fmt.Errorf("router.downstream_tls.maximum_protocol_version is required")
	}

	isValidMaxVersion := false
	for _, version := range validTLSVersions {
		if maxVersion == version {
			isValidMaxVersion = true
			break
		}
	}
	if !isValidMaxVersion {
		return fmt.Errorf("router.downstream_tls.maximum_protocol_version must be one of: %s, got: %s",
			strings.Join(validTLSVersions, ", "), maxVersion)
	}

	// Validate that minimum version is not greater than maximum version
	tlsVersionOrder := map[string]int{
		constants.TLSVersion10: constants.TLSVersionOrderTLS10,
		constants.TLSVersion11: constants.TLSVersionOrderTLS11,
		constants.TLSVersion12: constants.TLSVersionOrderTLS12,
		constants.TLSVersion13: constants.TLSVersionOrderTLS13,
	}

	if tlsVersionOrder[minVersion] > tlsVersionOrder[maxVersion] {
		return fmt.Errorf("router.downstream_tls.minimum_protocol_version (%s) cannot be greater than maximum_protocol_version (%s)",
			minVersion, maxVersion)
	}

	// Validate cipher suites format
	ciphers := c.Router.DownstreamTLS.Ciphers
	if ciphers != "" {
		// Basic validation: ensure ciphers don't contain invalid characters
		if strings.Contains(ciphers, constants.CipherInvalidChars1) || strings.Contains(ciphers, constants.CipherInvalidChars2) {
			return fmt.Errorf("router.downstream_tls.ciphers contains invalid characters (use comma-separated values)")
		}

		// Ensure cipher list is not just whitespace
		if strings.TrimSpace(ciphers) == "" {
			return fmt.Errorf("router.downstream_tls.ciphers cannot be empty or whitespace only")
		}
	}

	// Validate ECDH curves
	if err := validateEcdhCurves("router.downstream_tls.ecdh_curves", c.Router.DownstreamTLS.EcdhCurves); err != nil {
		return err
	}

	return nil
}

// validateEcdhCurves validates the format of a comma-separated ecdh_curves config value.
// It deliberately does not check curve names against a fixed allowlist — the set of curves
// Envoy/BoringSSL accepts (including newer hybrid post-quantum groups such as
// "X25519MLKEM768") evolves independently of this codebase, so Envoy itself is the source of
// truth for which names are valid; an unsupported name is rejected when Envoy applies the
// resulting listener/cluster config. fieldPath is used to prefix any returned error.
func validateEcdhCurves(fieldPath, curves string) error {
	if curves == "" {
		return nil
	}
	// Basic validation: ensure curves don't contain invalid characters
	if strings.Contains(curves, constants.CipherInvalidChars1) || strings.Contains(curves, constants.CipherInvalidChars2) {
		return fmt.Errorf("%s contains invalid characters (use comma-separated values)", fieldPath)
	}
	if strings.TrimSpace(curves) == "" {
		return fmt.Errorf("%s cannot be empty or whitespace only", fieldPath)
	}
	for _, curve := range strings.Split(curves, constants.CipherSuiteSeparator) {
		if strings.TrimSpace(curve) == "" {
			return fmt.Errorf("%s cannot contain an empty curve name (use comma-separated values)", fieldPath)
		}
	}
	return nil
}

// healthProbeTimeoutDefault is the default timeout of the probes that consume
// the health endpoints.
const healthProbeTimeoutDefault = 5 * time.Second

// validateHealthConfig validates the health check configuration
func (c *Config) validateHealthConfig() error {
	h := &c.Controller.Health

	if h.CacheTTL <= 0 {
		return fmt.Errorf("controller.health.cache_ttl must be > 0, got: %s", h.CacheTTL)
	}
	if err := validateHealthDatabaseConfig(&h.Database, h.CacheTTL); err != nil {
		return err
	}
	if _, err := health.ParseAllowedClients("controller.health", h.AllowedClients); err != nil {
		return err
	}
	if _, err := health.ParseAllowedClients("router.health", c.Router.Health.AllowedClients); err != nil {
		return err
	}

	// Warn rather than fail: a slower check is a legitimate choice, but a probe
	// that gives up first reports the gateway unhealthy while the check is still running.
	if h.Database.CheckTimeout >= healthProbeTimeoutDefault {
		slog.Warn("controller.health.database.check_timeout is at or above the default 5s probe timeout; probes may give up before checks complete",
			slog.Duration("check_timeout", h.Database.CheckTimeout))
	}
	return nil
}

// maxHealthFailureWindow bounds controller.health.database.failure_window. The window
// keeps one bucket per second, so a very long window would allocate a large amount of
// memory at startup.
const maxHealthFailureWindow = time.Hour

// validateHealthDatabaseConfig validates the database check settings. The window must
// outlast the cached answer, and an idle instance must ping at least once per window.
func validateHealthDatabaseConfig(d *HealthDatabaseConfig, cacheTTL time.Duration) error {
	const prefix = "controller.health.database."
	durations := []struct {
		key   string
		value time.Duration
	}{
		{"check_timeout", d.CheckTimeout},
		{"startup_wait", d.StartupWait},
		{"failure_window", d.FailureWindow},
		{"idle_period", d.IdlePeriod},
		{"pool_wait_limit", d.PoolWaitLimit},
	}
	for _, f := range durations {
		if f.value <= 0 {
			return fmt.Errorf("%s%s must be > 0, got: %s", prefix, f.key, f.value)
		}
	}
	ratios := []struct {
		key   string
		value float64
	}{
		{"failure_ratio", d.FailureRatio},
		{"pool_saturation", d.PoolSaturation},
	}
	for _, f := range ratios {
		if math.IsNaN(f.value) || f.value <= 0 || f.value > 1 {
			return fmt.Errorf("%s%s must be > 0 and <= 1, got: %g", prefix, f.key, f.value)
		}
	}
	if d.MinAttempts < 1 {
		return fmt.Errorf("%smin_attempts must be >= 1, got: %d", prefix, d.MinAttempts)
	}
	if d.FailureWindow > maxHealthFailureWindow {
		return fmt.Errorf("%sfailure_window must be <= %s, got: %s", prefix, maxHealthFailureWindow, d.FailureWindow)
	}
	if d.FailureWindow < cacheTTL {
		return fmt.Errorf("%sfailure_window must be >= controller.health.cache_ttl (%s), got: %s",
			prefix, cacheTTL, d.FailureWindow)
	}
	if d.IdlePeriod > d.FailureWindow {
		return fmt.Errorf("%sidle_period must be <= %sfailure_window (%s), got: %s",
			prefix, prefix, d.FailureWindow, d.IdlePeriod)
	}
	return nil
}

// validateTimeoutConfig validates the upstream timeout configuration
func (c *Config) validateTimeoutConfig() error {
	timeouts := c.Router.Upstream.Timeouts

	// Validate route timeout
	if timeouts.RouteTimeoutMs <= 0 {
		return fmt.Errorf("router.upstream.timeouts.route_timeout_ms must be positive, got: %d",
			timeouts.RouteTimeoutMs)
	}

	// Validate idle timeout
	if timeouts.RouteIdleTimeoutMs <= 0 {
		return fmt.Errorf("router.upstream.timeouts.route_idle_timeout_ms must be positive, got: %d",
			timeouts.RouteIdleTimeoutMs)
	}

	// Validate connect timeout
	if timeouts.ConnectTimeoutMs <= 0 {
		return fmt.Errorf("router.upstream.timeouts.connect_timeout_ms must be positive, got: %d",
			timeouts.ConnectTimeoutMs)
	}

	// Validate reasonable timeout ranges (prevent extremely long timeouts)
	if timeouts.RouteTimeoutMs > constants.MaxReasonableTimeoutMs {
		return fmt.Errorf("router.upstream.timeouts.route_timeout_ms (%d) exceeds maximum reasonable timeout of %d ms",
			timeouts.RouteTimeoutMs, constants.MaxReasonableTimeoutMs)
	}

	if timeouts.RouteIdleTimeoutMs > constants.MaxReasonableTimeoutMs {
		return fmt.Errorf("router.upstream.timeouts.route_idle_timeout_ms (%d) exceeds maximum reasonable timeout of %d ms",
			timeouts.RouteIdleTimeoutMs, constants.MaxReasonableTimeoutMs)
	}

	if timeouts.ConnectTimeoutMs > constants.MaxReasonableTimeoutMs {
		return fmt.Errorf("router.upstream.timeouts.connect_timeout_ms (%d) exceeds maximum reasonable timeout of %d ms",
			timeouts.ConnectTimeoutMs, constants.MaxReasonableTimeoutMs)
	}

	// Validate HCM (downstream/connection) timeouts. Unlike the upstream timeouts above,
	// 0 is a valid value here: which denotes "disabled scenario"
	// only reject negative values and unreasonably large ones are rejected.
	maxConnTimeout := time.Duration(constants.MaxReasonableConnectionTimeoutMs) * time.Millisecond
	hcmTimeouts := map[string]time.Duration{
		"request_timeout":         c.Router.HTTPListener.Timeouts.RequestTimeout,
		"request_headers_timeout": c.Router.HTTPListener.Timeouts.RequestHeadersTimeout,
		"stream_idle_timeout":     c.Router.HTTPListener.Timeouts.StreamIdleTimeout,
		"idle_timeout":            c.Router.HTTPListener.Timeouts.IdleTimeout,
	}
	for name, v := range hcmTimeouts {
		if v < 0 {
			return fmt.Errorf("router.http_listener.timeouts.%s must not be negative, got: %s", name, v)
		}
		if v > maxConnTimeout {
			return fmt.Errorf("router.http_listener.timeouts.%s (%s) exceeds maximum reasonable timeout of %s",
				name, v, maxConnTimeout)
		}
	}

	return nil
}

// NetworkSecurityConfig groups outbound network controls.
type NetworkSecurityConfig struct {
	AccessControl AccessControlConfig `koanf:"access_control"`
}

// AccessControlConfig restricts the destinations an artifact may point the
// gateway at: its upstream URLs, which the router dials, and the URL
// parameters (`format: uri` or `x-wso2-url: true`) of the policies attached to
// it, which the policy engine dials. The controller refuses a deployment that
// breaks it and undeploys a stored artifact that breaks it after a restart.
// URLs configured in this file (the control plane, the IdP, collectors,
// policy system parameters) are never subject to it.
type AccessControlConfig struct {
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
func (a AccessControlConfig) GuardConfig() netguard.GuardConfig {
	return netguard.GuardConfig{
		Enabled:             a.Enabled,
		Mode:                a.Mode,
		Hostnames:           a.Hostnames,
		DenyPrivateNetworks: a.DenyPrivateNetworks,
		MaxRedirects:        a.MaxRedirects,
		AllowedSchemes:      a.AllowedSchemes,
	}
}

// ArtifactAccessControlPolicy builds the policy for
// controller.server.network_security.access_control. enabled is false when
// access control is off, in which case the policy is the zero Policy and must
// not be applied.
func (c *Config) ArtifactAccessControlPolicy() (policy netguard.Policy, enabled bool, err error) {
	ac := c.Controller.Server.NetworkSecurity.AccessControl
	policy, err = ac.GuardConfig().Build()
	if err != nil {
		return netguard.Policy{}, false, fmt.Errorf("controller.server.network_security.access_control: %w", err)
	}
	return policy, ac.Enabled, nil
}

// validatePolicyEngineConfig validates the policy engine configuration
// ArtifactEnvAccessPolicy builds the policy that scopes which environment
// variables {{ env "NAME" }} may read when rendering artifact specs, from
// [policy_engine.env_access].allow_list. The section lives under policy_engine
// because it governs what policy params can resolve to, but only the controller
// reads it — rendering happens here, before config reaches the policy engine.
//
// When allow_list is not set (or is a blank string, e.g. from an unset
// {{ env }} config token), every variable is readable, as in earlier releases.
// When it is set, only the listed names are readable; an empty array permits
// none. allow_list is a TOML array of names, or one comma-separated string.
func (c *Config) ArtifactEnvAccessPolicy() (*funcs.EnvAccessPolicy, error) {
	entries, configured, err := c.artifactEnvAllowList()
	if err != nil {
		return nil, err
	}
	if !configured {
		return funcs.UnrestrictedEnvAccessPolicy(), nil
	}
	policy, err := funcs.NewEnvAccessPolicy(entries)
	if err != nil {
		return nil, fmt.Errorf("policy_engine.env_access.allow_list: %w", err)
	}
	return policy, nil
}

// InstallArtifactEnvAccessPolicy builds the {{ env }} access policy from this
// configuration and installs it process-wide. Every binary that renders artifact
// specs (gateway-controller, event-gateway controller) must call it at startup,
// before anything renders: until a policy is installed every read is refused.
func (c *Config) InstallArtifactEnvAccessPolicy(log *slog.Logger) error {
	policy, err := c.ArtifactEnvAccessPolicy()
	if err != nil {
		return err
	}
	funcs.SetEnvAccessPolicy(policy)
	if log == nil {
		return nil
	}
	if policy.Unrestricted() {
		log.Info("Artifact templates may read any environment variable; set policy_engine.env_access.allow_list to restrict them")
		return nil
	}
	exactCount, prefixCount := policy.Counts()
	log.Info("Artifact template environment variable access is restricted to an allow list",
		slog.Int("exact_entries", exactCount),
		slog.Int("prefix_entries", prefixCount))
	return nil
}

// artifactEnvAllowList returns the configured allow list entries and whether an
// allow list is configured at all.
func (c *Config) artifactEnvAllowList() ([]string, bool, error) {
	section, ok := c.PolicyEngine["env_access"]
	if !ok || section == nil {
		return nil, false, nil
	}
	sectionMap, ok := section.(map[string]interface{})
	if !ok {
		return nil, false, fmt.Errorf("policy_engine.env_access must be a table")
	}
	raw, ok := sectionMap["allow_list"]
	if !ok || raw == nil {
		return nil, false, nil
	}
	switch v := raw.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, false, nil
		}
		return strings.Split(v, ","), true, nil
	case []string:
		return v, true, nil
	case []interface{}:
		entries := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return nil, false, fmt.Errorf("policy_engine.env_access.allow_list entries must be strings")
			}
			entries = append(entries, s)
		}
		return entries, true, nil
	default:
		return nil, false, fmt.Errorf("policy_engine.env_access.allow_list must be an array of strings")
	}
}

func (c *Config) validatePolicyEngineConfig() error {
	policyEngine := c.Router.PolicyEngine

	// Validate connection mode
	switch policyEngine.Mode {
	case "uds", "":
		// UDS mode (default) - TLS is not supported with UDS (local communication)
		if policyEngine.TLS.Enabled {
			return fmt.Errorf("router.policy_engine.tls cannot be enabled when using Unix domain socket mode")
		}
	case "tcp":
		// TCP mode - validate host and port
		if policyEngine.Host == "" {
			return fmt.Errorf("router.policy_engine.host is required when mode is tcp")
		}
		if policyEngine.Port == 0 {
			return fmt.Errorf("router.policy_engine.port is required when mode is tcp")
		}
		if policyEngine.Port > 65535 {
			return fmt.Errorf("router.policy_engine.port must be between 1 and 65535, got: %d", policyEngine.Port)
		}
	default:
		return fmt.Errorf("router.policy_engine.mode must be 'uds' or 'tcp', got: %s", policyEngine.Mode)
	}

	// Validate timeout
	if policyEngine.TimeoutMs <= 0 {
		return fmt.Errorf("router.policy_engine.timeout_ms must be positive, got: %d", policyEngine.TimeoutMs)
	}

	if policyEngine.TimeoutMs > constants.MaxReasonablePolicyTimeoutMs {
		return fmt.Errorf("router.policy_engine.timeout_ms (%d) exceeds maximum reasonable timeout of %d ms",
			policyEngine.TimeoutMs, constants.MaxReasonablePolicyTimeoutMs)
	}

	// Validate message timeout
	if policyEngine.MessageTimeoutMs <= 0 {
		return fmt.Errorf("router.policy_engine.message_timeout_ms must be positive, got: %d", policyEngine.MessageTimeoutMs)
	}

	if policyEngine.MessageTimeoutMs > constants.MaxReasonablePolicyTimeoutMs {
		return fmt.Errorf("router.policy_engine.message_timeout_ms (%d) exceeds maximum reasonable timeout of %d ms",
			policyEngine.MessageTimeoutMs, constants.MaxReasonablePolicyTimeoutMs)
	}

	// Validate TLS configuration if enabled
	if policyEngine.TLS.Enabled {
		// For mTLS, both cert and key are required
		if policyEngine.TLS.CertPath != "" && policyEngine.TLS.KeyPath == "" {
			return fmt.Errorf("router.policy_engine.tls.key_path is required when cert_path is provided")
		}
		if policyEngine.TLS.KeyPath != "" && policyEngine.TLS.CertPath == "" {
			return fmt.Errorf("router.policy_engine.tls.cert_path is required when key_path is provided")
		}

		// CA path is optional but recommended for production
		if policyEngine.TLS.CAPath == "" && !policyEngine.TLS.SkipVerify {
			// Warning: No CA provided and not skipping verification
			// This might fail in production with self-signed certs
		}
	}

	return nil
}

// validateVHostsConfig validates the vhosts configuration
func (c *Config) validateVHostsConfig() error {
	if strings.TrimSpace(c.Router.VHosts.Main.Default) == "" {
		return fmt.Errorf("router.vhosts.main.default must be a non-empty string")
	}
	if strings.TrimSpace(c.Router.VHosts.Sandbox.Default) == "" {
		return fmt.Errorf("router.vhosts.sandbox.default must be a non-empty string")
	}

	// Validate main.domains (only if not nil)
	if err := validateDomains("router.vhosts.main.domains", c.Router.VHosts.Main.Domains); err != nil {
		return err
	}

	// Validate sandbox.domains (only if not nil)
	if err := validateDomains("router.vhosts.sandbox.domains", c.Router.VHosts.Sandbox.Domains); err != nil {
		return err
	}

	return nil
}

func validateDomains(field string, domains []string) error {
	if domains == nil {
		// nil means "not configured" → valid
		return nil
	}

	for i, d := range domains {
		if strings.TrimSpace(d) == "" {
			return fmt.Errorf("%s[%d] must be a non-empty string", field, i)
		}
	}
	return nil
}

// validateCollectorConfig migrates deprecated analytics aliases onto the collector
// and validates the ALS transport tuning when the collector is active. The collector
// has no on/off flag of its own: it is implicitly active whenever a consumer is
// enabled (analytics or traffic logging) — see IsCollectorEnabled.
func (c *Config) validateCollectorConfig() error {
	c.migrateDeprecatedAnalyticsCapture()
	c.migrateDeprecatedAnalyticsTransport()
	c.Collector.IgnorePathPrefixes = normalizeIgnorePathPrefixes(c.Collector.IgnorePathPrefixes)

	if c.IsCollectorEnabled() {
		if err := validateGRPCEventServerConfig(c.Collector.Server); err != nil {
			return err
		}
	}
	return nil
}

// normalizeIgnorePathPrefixes trims whitespace and drops empty entries from the
// configured ignore-path prefixes. An unfiltered empty string would match every
// path via strings.HasPrefix, silently blackholing all collector output, so
// empty entries (including ones that are empty only after trimming) are
// dropped rather than passed through. Returns nil if nothing survives.
func normalizeIgnorePathPrefixes(prefixes []string) []string {
	if len(prefixes) == 0 {
		return nil
	}
	out := make([]string, 0, len(prefixes))
	for _, p := range prefixes {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// IsCollectorEnabled reports whether the collector should run. The collector is
// implicit: it is active whenever any consumer of the collected data is enabled
// (analytics or stdout traffic logging), and off otherwise. When active, the
// controller injects the analytics system policy and configures Envoy's ALS sink.
func (c *Config) IsCollectorEnabled() bool {
	return collector.IsEnabled(c.Analytics.Enabled, c.TrafficLogging.Enabled)
}

// migrateDeprecatedAnalyticsTransport maps a deprecated [analytics].grpc_event_server
// override onto the collector when the collector's transport tuning is still at its
// default, so existing configs keep working after the transport moved to [collector].
// See collector.MigrateDeprecatedTransport for the shared (with the policy-engine)
// migration logic and its guarding-while-analytics-enabled rationale.
func (c *Config) migrateDeprecatedAnalyticsTransport() {
	collector.MigrateDeprecatedTransport(
		c.Analytics.Enabled,
		c.Analytics.GRPCEventServerCfg,
		&c.Collector.Server,
		defaultGRPCEventServerConfig(),
		"analytics.grpc_event_server",
	)
}

// migrateDeprecatedAnalyticsCapture maps the deprecated analytics.allow_payloads /
// analytics.send_request_body / analytics.send_response_body onto the collector's
// body-capture flags, so existing configs keep working after capture settings
// moved under [collector]. See collector.MigrateDeprecatedCapture for the shared
// (with the policy-engine) migration logic and its guarding-while-analytics-
// enabled rationale.
func (c *Config) migrateDeprecatedAnalyticsCapture() {
	collector.MigrateDeprecatedCapture(
		c.Analytics.Enabled,
		collector.CaptureFlags{
			SendRequestBody:  c.Analytics.SendRequestBody,
			SendResponseBody: c.Analytics.SendResponseBody,
			AllowPayloads:    c.Analytics.AllowPayloads,
		},
		&c.Collector.RequestBody,
		&c.Collector.ResponseBody,
	)
}

// validateGRPCEventServerConfig validates the Envoy→policy-engine ALS transport tuning.
// The transport port is normally the fixed, non-configurable collector.ServerPort
// constant (see collector.ServerPort); cfg.Port is a deprecated override honored only
// for backward compatibility with configs that already set it (see its doc comment).
func validateGRPCEventServerConfig(cfg GRPCEventServerConfig) error {
	// Validate connection mode
	switch cfg.Mode {
	case "uds", "tcp", "":
	default:
		return fmt.Errorf("collector.server.mode must be 'uds' or 'tcp', got: %s", cfg.Mode)
	}

	if cfg.Port != 0 {
		slog.Warn("collector.server.port is deprecated and no longer documented; the ALS port is fixed at " +
			strconv.Itoa(collector.ServerPort) + " by default. Honoring the configured override for backward " +
			"compatibility — ensure the policy-engine's collector.server.server_port matches, or the two sides will fail to connect.")
		if cfg.Port < 0 || cfg.Port > 65535 {
			return fmt.Errorf("collector.server.port must be between 1 and 65535, got %d", cfg.Port)
		}
	}

	// Validate buffer and timeout settings
	if cfg.BufferFlushInterval <= 0 || cfg.BufferSizeBytes <= 0 || cfg.GRPCRequestTimeout <= 0 {
		return fmt.Errorf(
			"invalid gRPC event server configuration: bufferFlushInterval=%d, bufferSizeBytes=%d, grpcRequestTimeout=%d (all must be > 0)",
			cfg.BufferFlushInterval,
			cfg.BufferSizeBytes,
			cfg.GRPCRequestTimeout,
		)
	}

	return nil
}

// validateAuthConfig validates the authentication configuration
func (c *Config) validateAuthConfig() error {
	if c.Controller.Auth.Basic.Enabled {
		for i := range c.Controller.Auth.Basic.Users {
			u := &c.Controller.Auth.Basic.Users[i]
			if strings.TrimSpace(u.Username) == "" || strings.TrimSpace(u.Password) == "" {
				return fmt.Errorf("auth.basic user #%d has an empty username or password — "+
					"refusing to start with an unenforceable basic-auth config; "+
					"run scripts/setup.sh to provision admin credentials "+
					"(sets APIP_GW_CONTROLLER_AUTH_BASIC_ADMIN_USERNAME and APIP_GW_CONTROLLER_AUTH_BASIC_ADMIN_PASSWORD_HASH)", i+1)
			}
		}
	}

	if c.Controller.Auth.IDP.Enabled && strings.TrimSpace(c.Controller.Auth.IDP.RolesClaim) == "" {
		return fmt.Errorf("auth.idp.roles_claim is empty while auth.idp.enabled=true - " +
			"Set auth.idp.roles_claim to the token claim carrying the caller's roles/scopes " +
			"(and configure auth.idp.role_mapping to map them to local roles)")
	}

	// Validate IDP role mapping for multiple wildcards
	if c.Controller.Auth.IDP.Enabled && len(c.Controller.Auth.IDP.RoleMapping) > 0 {
		wildcardRoles := []string{}
		for localRole, idpRoles := range c.Controller.Auth.IDP.RoleMapping {
			for _, idpRole := range idpRoles {
				if idpRole == "*" {
					wildcardRoles = append(wildcardRoles, localRole)
					break
				}
			}
		}

		if len(wildcardRoles) > 1 {
			return fmt.Errorf(
				"auth.idp.role_mapping: multiple wildcard ('*') mappings detected for roles %v. "+
					"Due to Go's non-deterministic map iteration, only one wildcard mapping will be used unpredictably. "+
					"Configure only ONE role with wildcard mapping, or use explicit role mappings instead",
				wildcardRoles,
			)
		}
	}

	return nil
}

// validateAPIKeyConfig validates the API key configuration
func (c *Config) validateAPIKeyConfig() error {
	// If number of api keys per user is not provided or negative throw error
	if c.APIKey.APIKeysPerUserPerAPI <= 0 {
		return fmt.Errorf("api_key.api_keys_per_user_per_api must be a positive integer, got: %d",
			c.APIKey.APIKeysPerUserPerAPI)
	}

	// Default min/max key lengths if not configured
	if c.APIKey.MinKeyLength <= 0 {
		c.APIKey.MinKeyLength = constants.DefaultMinAPIKeyLength
	}
	if c.APIKey.MaxKeyLength <= 0 {
		c.APIKey.MaxKeyLength = constants.DefaultMaxAPIKeyLength
	}
	if c.APIKey.MinKeyLength > c.APIKey.MaxKeyLength {
		return fmt.Errorf("api_key.min_key_length (%d) must not exceed api_key.max_key_length (%d)",
			c.APIKey.MinKeyLength, c.APIKey.MaxKeyLength)
	}

	// If hashing is enabled but no algorithm is provided, default to SHA256
	if c.APIKey.Algorithm == "" {
		c.APIKey.Algorithm = constants.HashingAlgorithmSHA256
		return nil
	}

	// Only SHA256 is supported
	if strings.ToLower(c.APIKey.Algorithm) != constants.HashingAlgorithmSHA256 {
		return fmt.Errorf("api_key.algorithm must be %s, got: %s",
			constants.HashingAlgorithmSHA256, c.APIKey.Algorithm)
	}
	return nil
}

// validateSubscriptionsConfig validates subscriptions configuration.
func (c *Config) validateSubscriptionsConfig() error {
	return nil
}

// IsAccessLogsEnabled returns true if access logs are enabled
func (c *Config) IsAccessLogsEnabled() bool {
	return c.Router.AccessLogs.Enabled
}

// modelsContextPattern is the context shape every LLM kind accepts.
var modelsContextPattern = regexp.MustCompile(`^/([a-zA-Z0-9_\-/]*[^/])?$`)

// validateModelsConfig validates [controller.models], failing closed. The checks
// run whether or not the default endpoint is provisioned, so a bad value is found
// when it is written rather than on the day someone switches provisioning on.
func (c *Config) validateModelsConfig() error {
	m := &c.Controller.Models
	ep := &m.Endpoint
	ep.Context = m.EffectiveContext()

	if !modelsContextPattern.MatchString(ep.Context) || strings.Contains(ep.Context, "//") ||
		strings.Contains(ep.Context, "/./") || strings.Contains(ep.Context, "/../") ||
		strings.HasSuffix(ep.Context, "/.") || strings.HasSuffix(ep.Context, "/..") {
		return fmt.Errorf("controller.models.endpoint.context must be an absolute path with no trailing slash, "+
			"empty segment or dot segment, got: %q", ep.Context)
	}
	if ep.Context == "/" {
		return fmt.Errorf("controller.models.endpoint.context must not be '/': the default model endpoint would shadow every other API")
	}
	if errs := validateNotReservedGatewayPath("controller.models.endpoint.context", ep.Context); len(errs) > 0 {
		return fmt.Errorf("controller.models.endpoint.context: %s", errs[0].Message)
	}

	listenerLimit := int64(c.Router.HTTPListener.PerConnectionBufferLimitBytes)
	switch {
	case ep.MaxRequestBodyBytes < 0:
		return fmt.Errorf("controller.models.endpoint.max_request_body_bytes must not be negative, got: %d", ep.MaxRequestBodyBytes)
	case ep.MaxRequestBodyBytes == 0:
		ep.MaxRequestBodyBytes = listenerLimit
	case listenerLimit > 0 && ep.MaxRequestBodyBytes > listenerLimit:
		// Envoy stops buffering at the listener's limit, so a larger value here would
		// promise bodies the gateway can never receive. Raise both together.
		return fmt.Errorf("controller.models.endpoint.max_request_body_bytes (%d) must not exceed "+
			"router.http_listener.per_connection_buffer_limit_bytes (%d); raise both together",
			ep.MaxRequestBodyBytes, listenerLimit)
	}
	return nil
}

// validateHTTPListenerConfig validates the HTTP listener configuration
func (c *Config) validateHTTPListenerConfig() error {
	httpListener := &c.Router.HTTPListener

	// Set default values if not provided
	if httpListener.ServerHeaderTransformation == "" {
		httpListener.ServerHeaderTransformation = commonconstants.OVERWRITE
	}

	// Validate ServerHeaderTransformation value
	validTransformations := []string{
		commonconstants.APPEND_IF_ABSENT,
		commonconstants.OVERWRITE,
		commonconstants.PASS_THROUGH,
	}

	isValid := false
	for _, valid := range validTransformations {
		if httpListener.ServerHeaderTransformation == valid {
			isValid = true
			break
		}
	}

	if !isValid {
		return fmt.Errorf("http_listener.server_header_transformation must be one of: %s, %s, %s. Got: %s",
			commonconstants.APPEND_IF_ABSENT,
			commonconstants.OVERWRITE,
			commonconstants.PASS_THROUGH,
			httpListener.ServerHeaderTransformation)
	}

	// Set default value if not provided
	if httpListener.PerConnectionBufferLimitBytes == 0 {
		httpListener.PerConnectionBufferLimitBytes = 1048576 // 1 MiB, matches Envoy's built-in default
	}

	if httpListener.PerConnectionBufferLimitBytes > constants.MaxReasonableBufferLimitBytes {
		return fmt.Errorf("http_listener.per_connection_buffer_limit_bytes must not exceed %d, got: %d",
			constants.MaxReasonableBufferLimitBytes, httpListener.PerConnectionBufferLimitBytes)
	}

	// Leave escaped-slash paths unchanged when unset.
	if httpListener.PathWithEscapedSlashesAction == "" {
		httpListener.PathWithEscapedSlashesAction = commonconstants.KEEP_UNCHANGED
	}

	validEscapedSlashesActions := []string{
		commonconstants.KEEP_UNCHANGED,
		commonconstants.REJECT_REQUEST,
		commonconstants.UNESCAPE_AND_REDIRECT,
		commonconstants.UNESCAPE_AND_FORWARD,
	}

	isValidAction := false
	for _, valid := range validEscapedSlashesActions {
		if httpListener.PathWithEscapedSlashesAction == valid {
			isValidAction = true
			break
		}
	}

	if !isValidAction {
		return fmt.Errorf("http_listener.path_with_escaped_slashes_action must be one of: %s, %s, %s, %s. Got: %s",
			commonconstants.KEEP_UNCHANGED,
			commonconstants.REJECT_REQUEST,
			commonconstants.UNESCAPE_AND_REDIRECT,
			commonconstants.UNESCAPE_AND_FORWARD,
			httpListener.PathWithEscapedSlashesAction)
	}

	return nil
}
