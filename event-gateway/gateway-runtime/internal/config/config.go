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
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"

	"github.com/wso2/api-platform/common/configcompat"
	"github.com/wso2/api-platform/httpkit/tlsconfig"
)

// Config is the top-level runtime configuration for the event gateway.
type Config struct {
	Server       ServerConfig       `koanf:"server"`
	Kafka        KafkaConfig        `koanf:"kafka"`
	ASB          ASBConfig          `koanf:"asb"`
	WebSub       WebSubConfig       `koanf:"websub"`
	PolicyEngine PolicyEngineConfig `koanf:"policy_engine"`
	ControlPlane ControlPlaneConfig `koanf:"controlplane"`
	Logging      LoggingConfig      `koanf:"logging"`
	HTTPClient   HTTPClientConfig   `koanf:"http_client"`
	Tracing      TracingConfig      `koanf:"tracing"`
	Analytics    AnalyticsConfig    `koanf:"analytics"`
	RuntimeID    string             `koanf:"runtime_id"`
}

// ServerConfig holds HTTP/WS server settings.
type ServerConfig struct {
	WebSubEnabled                bool   `koanf:"websub_enabled"`
	WebSubHTTPPort               int    `koanf:"websub_http_port"`
	WebSubHTTPSPort              int    `koanf:"websub_https_port"`
	WebSubTLSEnabled             bool   `koanf:"websub_tls_enabled"`
	WebSubTLSCertFile            string `koanf:"websub_tls_cert_file"`
	WebSubTLSKeyFile             string `koanf:"websub_tls_key_file"`
	WebSubTLSMinVersion          string `koanf:"websub_tls_min_version"`
	WebSubTLSMaxVersion          string `koanf:"websub_tls_max_version"`
	WebSubTLSCipherSuites        string `koanf:"websub_tls_cipher_suites"`
	WebSubTLSCurvePreferences    string `koanf:"websub_tls_curve_preferences"`
	WebSocketPort                int    `koanf:"websocket_port"`
	WebSocketHTTPSPort           int    `koanf:"websocket_https_port"`
	WebSocketTLSEnabled          bool   `koanf:"websocket_tls_enabled"`
	WebSocketTLSCertFile         string `koanf:"websocket_tls_cert_file"`
	WebSocketTLSKeyFile          string `koanf:"websocket_tls_key_file"`
	WebSocketTLSMinVersion       string `koanf:"websocket_tls_min_version"`
	WebSocketTLSMaxVersion       string `koanf:"websocket_tls_max_version"`
	WebSocketTLSCipherSuites     string `koanf:"websocket_tls_cipher_suites"`
	WebSocketTLSCurvePreferences string `koanf:"websocket_tls_curve_preferences"`
	AdminPort                    int    `koanf:"admin_port"`
	MetricsPort                  int    `koanf:"metrics_port"`

	ReadTimeout    time.Duration `koanf:"read_timeout"`
	WriteTimeout   time.Duration `koanf:"write_timeout"`
	IdleTimeout    time.Duration `koanf:"idle_timeout"`
	MaxHeaderBytes int           `koanf:"max_header_bytes"`
}

// KafkaConfig holds Kafka connection settings.
type KafkaConfig struct {
	Brokers             []string `koanf:"brokers"`
	ConsumerGroupPrefix string   `koanf:"consumer_group_prefix"`
	TLS                 bool     `koanf:"tls"`
	TLSCAFile           string   `koanf:"tls_ca_file"`
	TLSCertFile         string   `koanf:"tls_cert_file"`
	TLSKeyFile          string   `koanf:"tls_key_file"`
	TLSServerName       string   `koanf:"tls_server_name"`
	SASLMechanism       string   `koanf:"sasl_mechanism"`
	SASLUsername        string   `koanf:"sasl_username"`
	SASLPassword        string   `koanf:"sasl_password"`
}

// ASBConfig holds Azure Service Bus connection settings.
type ASBConfig struct {
	ConnectionString string `koanf:"connection_string"`
	// Namespace is a fully qualified namespace authenticated through Entra ID.
	// Unlike ConnectionString it carries no secret; at most one of the two is set.
	Namespace                      string `koanf:"namespace"`
	SubscriptionIdleTimeoutSeconds int    `koanf:"subscription_idle_timeout_seconds"`
	MaxDeliveryCount               int    `koanf:"max_delivery_count"`
	// SubscriptionID and ResourceGroup let the driver create namespaces beside
	// the configured one; leave both empty to use only that namespace.
	SubscriptionID string `koanf:"subscription_id"`
	ResourceGroup  string `koanf:"resource_group"`
}

// WebSubConfig holds WebSub-specific settings.
type WebSubConfig struct {
	VerificationTimeoutSeconds int    `koanf:"verification_timeout_seconds"`
	DeliveryMaxRetries         int    `koanf:"delivery_max_retries"`
	DeliveryInitialDelayMs     int    `koanf:"delivery_initial_delay_ms"`
	DeliveryMaxDelayMs         int    `koanf:"delivery_max_delay_ms"`
	DeliveryConcurrency        int    `koanf:"delivery_concurrency"`
	DefaultLeaseSeconds        int    `koanf:"default_lease_seconds"`
	SubscriptionsTopicName     string `koanf:"subscriptions_topic_name"`
}

// PolicyEngineConfig points to the policy engine configuration.
type PolicyEngineConfig struct {
	ConfigFile string `koanf:"config_file"`
	ChainsFile string `koanf:"chains_file"`
}

// ControlPlaneConfig configures the xDS-based control plane connection.
type ControlPlaneConfig struct {
	Enabled    bool   `koanf:"enabled"`
	XDSAddress string `koanf:"xds_address"`
	NodeID     string `koanf:"node_id"`
}

// LoggingConfig controls the runtime's structured logger.
type LoggingConfig struct {
	Level  string `koanf:"level"`
	Format string `koanf:"format"`
}

// TracingConfig holds OpenTelemetry settings. Off by default, with TLS on unless
// Insecure is set, since spans carry topic names and callback URLs.
type TracingConfig struct {
	Enabled            bool              `koanf:"enabled"`
	Endpoint           string            `koanf:"endpoint"`
	Insecure           bool              `koanf:"insecure"`
	ServiceName        string            `koanf:"service_name"`
	ServiceVersion     string            `koanf:"service_version"`
	SamplingRate       float64           `koanf:"sampling_rate"`
	BatchTimeout       time.Duration     `koanf:"batch_timeout"`
	MaxExportBatchSize int               `koanf:"max_export_batch_size"`
	ResourceAttributes map[string]string `koanf:"resource_attributes"`
}

// AnalyticsPublisherMoesif names the Moesif publisher in enabled_publishers.
const AnalyticsPublisherMoesif = "moesif"

// AnalyticsConfig turns on publishing of WebSub and WebBroker events.
type AnalyticsConfig struct {
	Enabled           bool                      `koanf:"enabled"`
	EnabledPublishers []string                  `koanf:"enabled_publishers"`
	Publishers        AnalyticsPublishersConfig `koanf:"publishers"`
}

// AnalyticsPublishersConfig holds each publisher's settings.
type AnalyticsPublishersConfig struct {
	Moesif MoesifPublisherConfig `koanf:"moesif"`
}

// MoesifPublisherConfig configures the Moesif client.
type MoesifPublisherConfig struct {
	ApplicationID      string `koanf:"application_id"`
	BaseURL            string `koanf:"moesif_base_url"`
	PublishInterval    int    `koanf:"publish_interval"`
	EventQueueSize     int    `koanf:"event_queue_size"`
	BatchSize          int    `koanf:"batch_size"`
	TimerWakeupSeconds int    `koanf:"timer_wakeup_seconds"`
}

// HTTPClientConfig configures the shared outbound *http.Client used by WebSub's
// subscribe/unsubscribe intent verification (Verifier, see
// internal/connectors/receiver/websub/verification.go) and message delivery
// (Deliverer, see .../delivery.go). Both call sites dial a tenant/subscriber-supplied
// CallbackURL and share the identical pooling/TLS/proxy/SSRF posture, so a single
// [http_client] TOML section configures both; each call site still keeps its own
// existing timeout parameter/field (Verifier's `timeout` argument, sourced from
// websub.verification_timeout_seconds; Deliverer's own delivery timeout), which always
// overrides Timeouts.Overall below for that specific client — see BuildHTTPClientConfig.
//
// This mirrors the TOML-expressible subset of
// github.com/wso2/api-platform/httpkit/httpclient.Config (see gateway-controller's
// pkg/config.HTTPClientConfig for the reference shape this intentionally mirrors
// field-for-field, aside from SSRF below). Go-only callback hooks
// (GetClientCertificate, VerifyPeerCertificate, VerifyConnection, ConnectHeader) and a
// pre-built *x509.CertPool have no TOML shape and are not represented here.
//
// Unlike gateway-controller's HTTPClientConfig, SSRF protection is NOT configurable
// off: every CallbackURL dialed by either client is tenant/subscriber-supplied —
// exactly the scenario ssrf-prevention.md targets — so SSRF.Enabled=true and
// netguard.PermitPrivateBlockMetadata() are hardcoded in BuildHTTPClientConfig rather
// than sourced from this struct. PermitPrivateBlockMetadata (not the stricter PublicOnly)
// is deliberate: WebSub subscribers routinely live on private networks by design (a
// Kubernetes ClusterIP, a docker-compose service, a localhost port during development —
// see the preset's own doc comment), so blocking RFC 1918/loopback would break that core,
// intended deployment shape. Link-local (where the cloud metadata endpoint lives),
// unspecified, and multicast/broadcast addresses stay refused regardless. Only the
// redirect/scheme knobs netguard exposes are configurable, via HTTPClientDestinationGuardConfig.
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
	EnableHTTP2         bool          `koanf:"enable_http2"`
}

// HTTPClientTimeoutsConfig mirrors httpclient.TimeoutsConfig.
type HTTPClientTimeoutsConfig struct {
	Overall          time.Duration `koanf:"overall"`
	Dial             time.Duration `koanf:"dial"`
	TLSHandshake     time.Duration `koanf:"tls_handshake"`
	ResponseHeader   time.Duration `koanf:"response_header"`
	ExpectContinue   time.Duration `koanf:"expect_continue"`
	MaxResponseBytes int64         `koanf:"max_response_bytes"`
}

// HTTPClientTLSConfig mirrors the TOML-expressible subset of httpclient.TLSConfig.
type HTTPClientTLSConfig struct {
	MinVersion       string `koanf:"min_version"`       // one of "TLS1_0".."TLS1_3"
	MaxVersion       string `koanf:"max_version"`       // one of "TLS1_0".."TLS1_3"
	CipherSuites     string `koanf:"cipher_suites"`     // comma-separated Go crypto/tls cipher suite names; TLS 1.2 and below only
	CurvePreferences string `koanf:"curve_preferences"` // comma-separated, e.g. "X25519MLKEM768,X25519,P-256"
	RootCAFile       string `koanf:"root_ca_file"`      // PEM CA bundle; empty uses the system root pool
	ClientCertFile   string `koanf:"client_cert_file"`  // mTLS to the callback endpoint; both cert and key must be set together
	ClientKeyFile    string `koanf:"client_key_file"`
}

type HTTPClientProxyConfig struct {
	Mode     string   `koanf:"mode"`
	URL      string   `koanf:"url"`
	Username string   `koanf:"username"`
	Password string   `koanf:"password"`
	NoProxy  []string `koanf:"no_proxy"` // exact host, ".suffix", or CIDR entries; only used when mode == "url"

	TLS    HTTPClientProxyTLSConfig `koanf:"tls"`
	Egress string                   `koanf:"egress"`
}

// HTTPClientProxyTLSConfig mirrors httpclient.ProxyTLSConfig (the proxy's own TLS
// handshake, fully decoupled from the origin TLS handshake in HTTPClientTLSConfig).
type HTTPClientProxyTLSConfig struct {
	RootCAFile                     string `koanf:"root_ca_file"`
	ClientCertFile                 string `koanf:"client_cert_file"`
	ClientKeyFile                  string `koanf:"client_key_file"`
	InsecureSkipVerify             bool   `koanf:"insecure_skip_verify"`
	InsecureSkipVerifyAcknowledged bool   `koanf:"insecure_skip_verify_acknowledged"`
}

// HTTPClientDestinationGuardConfig mirrors the TOML-expressible redirect/scheme knobs of
// httpclient.DestinationGuardConfig. It deliberately has NO Enabled/Preset field: the destination guard for
// this client is always on with netguard.PermitPrivateBlockMetadata() (see
// HTTPClientConfig's doc comment) — there is no supported way to disable it via config.
type HTTPClientDestinationGuardConfig struct {
	MaxRedirects   int      `koanf:"max_redirects"`   // 0 uses netguard's own default (5)
	AllowedSchemes []string `koanf:"allowed_schemes"` // empty defaults to {"https"}
}

// DefaultConfig returns configuration with sensible defaults.
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			WebSubEnabled:      true,
			WebSubHTTPPort:     8080,
			WebSubHTTPSPort:    8443,
			WebSocketPort:      8081,
			WebSocketHTTPSPort: 8444,
			AdminPort:          9002,
			MetricsPort:        9003,
			ReadTimeout:        30 * time.Second,
			WriteTimeout:       60 * time.Second,
			IdleTimeout:        120 * time.Second,
			MaxHeaderBytes:     1 << 20, // 1 MiB
		},
		Kafka: KafkaConfig{
			Brokers:             []string{"localhost:9092"},
			ConsumerGroupPrefix: "event-gateway",
		},
		ASB: ASBConfig{
			SubscriptionIdleTimeoutSeconds: 3600,
		},
		WebSub: WebSubConfig{
			VerificationTimeoutSeconds: 10,
			DeliveryMaxRetries:         5,
			DeliveryInitialDelayMs:     1000,
			DeliveryMaxDelayMs:         60000,
			DeliveryConcurrency:        64,
			DefaultLeaseSeconds:        0,
			SubscriptionsTopicName:     "__subscriptions",
		},
		Tracing: TracingConfig{
			SamplingRate: 1.0,
		},
		Analytics: AnalyticsConfig{
			EnabledPublishers: []string{AnalyticsPublisherMoesif},
			Publishers: AnalyticsPublishersConfig{
				Moesif: MoesifPublisherConfig{
					BaseURL:            "https://api.moesif.net",
					PublishInterval:    5,
					EventQueueSize:     10000,
					BatchSize:          50,
					TimerWakeupSeconds: 3,
				},
			},
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "text",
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
				Overall:        30 * time.Second,
				Dial:           10 * time.Second,
				TLSHandshake:   10 * time.Second,
				ResponseHeader: 10 * time.Second,
				ExpectContinue: 1 * time.Second,
			},
			TLS: HTTPClientTLSConfig{
				MinVersion:       "TLS1_2",
				MaxVersion:       "TLS1_3",
				CurvePreferences: "X25519MLKEM768,X25519,P-256",
			},
			Proxy: HTTPClientProxyConfig{
				Mode: "none",
			},
		},
	}
}

// Load loads configuration from a TOML file and environment variables.
// Environment variables use the prefix APIP_EGW_ and map top-level sections to
// names such as APIP_EGW_SERVER_WEBSUB_PORT and APIP_EGW_CONTROLPLANE_XDS_ADDRESS.
func Load(path string) (*Config, map[string]interface{}, error) {
	k := koanf.New(".")
	cfg := DefaultConfig()

	if path != "" {
		if err := k.Load(file.Provider(path), toml.Parser()); err != nil {
			return nil, nil, fmt.Errorf("failed to load config file %s: %w", path, err)
		}
	}

	// http_client.destination_guard shipped under an earlier name; a config that
	// still uses it keeps working, with a deprecation warning.
	raw := k.Raw()
	deprecated, err := configcompat.MigrateDestinationGuard(raw)
	if err != nil {
		return nil, nil, err
	}
	if deprecated != "" {
		slog.Warn("Deprecated configuration key; rename it to http_client.destination_guard", "key", deprecated)
		k = koanf.New(".")
		if err := k.Load(confmap.Provider(raw, "."), nil); err != nil {
			return nil, nil, fmt.Errorf("failed to reload configuration: %w", err)
		}
	}

	// Load environment variable overrides. Single underscores separate the
	// top-level section from the field name, while field-name underscores are
	// preserved (for example SERVER_WEBSUB_PORT -> server.websub_port).
	if err := k.Load(env.ProviderWithValue("APIP_EGW_", ".", func(key, value string) (string, interface{}) {
		mapped := mapEnvKey(key)
		if mapped == "" {
			return "", nil
		}
		if renamed, ok := migrateLegacyEnvKey(mapped); ok {
			slog.Warn("Deprecated environment variable; it sets the previous name of http_client.destination_guard",
				"variable", key, "key", renamed)
			mapped = renamed
		}
		return mapped, mapEnvValue(mapped, value)
	}), nil); err != nil {
		return nil, nil, fmt.Errorf("failed to load env vars: %w", err)
	}

	if err := k.Unmarshal("", cfg); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	if err := validate(cfg); err != nil {
		return nil, nil, err
	}

	rawConfig := k.Raw()

	slog.Info("Configuration loaded",
		"websub_enabled", cfg.Server.WebSubEnabled,
		"websub_http_port", cfg.Server.WebSubHTTPPort,
		"websub_https_port", cfg.Server.WebSubHTTPSPort,
		"websub_tls_enabled", cfg.Server.WebSubTLSEnabled,
		"websocket_port", cfg.Server.WebSocketPort,
		"websocket_tls_enabled", cfg.Server.WebSocketTLSEnabled,
		"admin_port", cfg.Server.AdminPort,
		"kafka_brokers", cfg.Kafka.Brokers,
		"analytics_enabled", cfg.Analytics.Enabled,
		"log_level", cfg.Logging.Level,
		"log_format", cfg.Logging.Format,
	)

	return cfg, rawConfig, nil
}

// legacyDestinationGuardPrefix is where an environment variable written before
// http_client.destination_guard was renamed maps to, for example
// APIP_EGW_HTTP__CLIENT_SSRF_MAX__REDIRECTS -> http_client.ssrf.max_redirects.
var legacyDestinationGuardPrefix = "http_client." + configcompat.LegacyDestinationGuardKey + "."

// migrateLegacyEnvKey moves a key under the destination guard's previous name to
// its current one. Environment variables are loaded after the file's keys are
// migrated, so without this an override set under the old name would no longer
// reach the config.
func migrateLegacyEnvKey(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, legacyDestinationGuardPrefix)
	if !ok {
		return path, false
	}
	return "http_client." + configcompat.DestinationGuardKey + "." + rest, true
}

func mapEnvKey(key string) string {
	name := strings.ToLower(strings.TrimPrefix(key, "APIP_EGW_"))

	switch {
	case name == "runtime_id":
		return "runtime_id"
	case strings.HasPrefix(name, "server_"):
		return "server." + strings.TrimPrefix(name, "server_")
	case strings.HasPrefix(name, "tracing_"):
		return "tracing." + strings.TrimPrefix(name, "tracing_")
	case strings.HasPrefix(name, "analytics_publishers_moesif_"):
		return "analytics.publishers.moesif." + strings.TrimPrefix(name, "analytics_publishers_moesif_")
	case strings.HasPrefix(name, "analytics_"):
		return "analytics." + strings.TrimPrefix(name, "analytics_")
	case strings.HasPrefix(name, "kafka_"):
		return "kafka." + strings.TrimPrefix(name, "kafka_")
	case strings.HasPrefix(name, "asb_"):
		return "asb." + strings.TrimPrefix(name, "asb_")
	case strings.HasPrefix(name, "websub_"):
		return "websub." + strings.TrimPrefix(name, "websub_")
	case strings.HasPrefix(name, "policy_engine_"):
		return "policy_engine." + strings.TrimPrefix(name, "policy_engine_")
	case strings.HasPrefix(name, "controlplane_"):
		return "controlplane." + strings.TrimPrefix(name, "controlplane_")
	case strings.HasPrefix(name, "logging_"):
		return "logging." + strings.TrimPrefix(name, "logging_")
	default:
		name = strings.ReplaceAll(name, "__", "%UNDERSCORE%")
		name = strings.ReplaceAll(name, "_", ".")
		name = strings.ReplaceAll(name, "%UNDERSCORE%", "_")
		return name
	}
}

func mapEnvValue(path, value string) interface{} {
	value = strings.TrimSpace(value)

	switch path {
	case "kafka.brokers", "analytics.enabled_publishers":
		return splitCSV(value)
	case "server.websub_http_port",
		"server.websub_https_port",
		"server.websocket_port",
		"server.websocket_https_port",
		"server.admin_port",
		"server.metrics_port",
		"websub.verification_timeout_seconds",
		"websub.delivery_max_retries",
		"websub.delivery_initial_delay_ms",
		"websub.delivery_max_delay_ms",
		"websub.delivery_concurrency",
		"websub.default_lease_seconds":
		if n, err := strconv.Atoi(value); err == nil {
			return n
		}
	case "kafka.tls", "controlplane.enabled", "server.websub_enabled", "server.websub_tls_enabled",
		"server.websocket_tls_enabled",
		"tracing.enabled", "tracing.insecure":
		if b, err := strconv.ParseBool(value); err == nil {
			return b
		}
	}

	return value
}

func splitCSV(value string) []string {
	if value == "" {
		return []string{}
	}

	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}

func validate(cfg *Config) error {
	if err := validateServerPorts(cfg.Server); err != nil {
		return err
	}

	if err := validateTracingConfig(cfg.Tracing); err != nil {
		return err
	}

	if err := validateAnalyticsConfig(cfg.Analytics); err != nil {
		return err
	}

	if err := validateServerTimeouts(cfg.Server); err != nil {
		return err
	}

	if cfg.Server.WebSubTLSEnabled {
		if err := validateReadableFile(cfg.Server.WebSubTLSCertFile, "server.websub_tls_cert_file", "server.websub_tls_enabled"); err != nil {
			return err
		}
		if err := validateReadableFile(cfg.Server.WebSubTLSKeyFile, "server.websub_tls_key_file", "server.websub_tls_enabled"); err != nil {
			return err
		}
		if err := validateListenerTLSTuning("server.websub_tls", cfg.Server.WebSubTLSMinVersion, cfg.Server.WebSubTLSMaxVersion, cfg.Server.WebSubTLSCipherSuites, cfg.Server.WebSubTLSCurvePreferences); err != nil {
			return err
		}
	}

	if cfg.Server.WebSocketTLSEnabled {
		if err := validateReadableFile(cfg.Server.WebSocketTLSCertFile, "server.websocket_tls_cert_file", "server.websocket_tls_enabled"); err != nil {
			return err
		}
		if err := validateReadableFile(cfg.Server.WebSocketTLSKeyFile, "server.websocket_tls_key_file", "server.websocket_tls_enabled"); err != nil {
			return err
		}
		if err := validateListenerTLSTuning("server.websocket_tls", cfg.Server.WebSocketTLSMinVersion, cfg.Server.WebSocketTLSMaxVersion, cfg.Server.WebSocketTLSCipherSuites, cfg.Server.WebSocketTLSCurvePreferences); err != nil {
			return err
		}
	}

	switch cfg.Logging.Level {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("logging.level must be one of debug, info, warn, error")
	}

	switch cfg.Logging.Format {
	case "", "text", "json":
	default:
		return fmt.Errorf("logging.format must be one of text, json")
	}

	if err := validateKafkaConfig(cfg.Kafka); err != nil {
		return err
	}

	if err := validateASBConfig(cfg.ASB); err != nil {
		return err
	}

	return nil
}

// validateASBConfig fails closed on an ASB config that looks enabled but is
// missing its connection string, rather than letting the driver fail lazily
// on first use with a less specific error.
func validateASBConfig(asbCfg ASBConfig) error {
	if asbCfg.SubscriptionIdleTimeoutSeconds < 0 {
		return fmt.Errorf("asb.subscription_idle_timeout_seconds must not be negative")
	}
	if asbCfg.SubscriptionIdleTimeoutSeconds > 0 && asbCfg.SubscriptionIdleTimeoutSeconds < 300 {
		return fmt.Errorf("asb.subscription_idle_timeout_seconds must be 0 (disabled) or at least 300, got %d", asbCfg.SubscriptionIdleTimeoutSeconds)
	}
	if asbCfg.MaxDeliveryCount < 0 || asbCfg.MaxDeliveryCount > math.MaxInt32 {
		return fmt.Errorf("asb.max_delivery_count must be between 0 and %d, got %d", math.MaxInt32, asbCfg.MaxDeliveryCount)
	}
	connectionString := strings.TrimSpace(asbCfg.ConnectionString)
	namespace := strings.TrimSpace(asbCfg.Namespace)
	if connectionString != "" && namespace != "" {
		return fmt.Errorf("asb.connection_string and asb.namespace are mutually exclusive; set one")
	}
	if err := validateASBNamespacePool(asbCfg, connectionString != "" || namespace != ""); err != nil {
		return err
	}
	if namespace != "" {
		if err := ValidateASBNamespace(namespace); err != nil {
			return fmt.Errorf("asb.namespace: %w", err)
		}
		return nil
	}
	if connectionString == "" {
		return nil
	}
	if !strings.HasPrefix(connectionString, "Endpoint=sb://") {
		return fmt.Errorf("asb.connection_string must be a valid Service Bus connection string starting with \"Endpoint=sb://\"")
	}
	return nil
}

// ValidateASBNamespace accepts only a bare host (example.servicebus.windows.net).
// A URL is rejected, not stripped, as the SDK builds both endpoints from it.
func ValidateASBNamespace(namespace string) error {
	if namespace == "" {
		return fmt.Errorf("namespace must not be empty")
	}
	if len(namespace) > 253 {
		return fmt.Errorf("namespace must be at most 253 characters")
	}
	labels := strings.Split(namespace, ".")
	if len(labels) < 2 {
		return fmt.Errorf("namespace must be a fully qualified host such as example.servicebus.windows.net")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return fmt.Errorf("namespace must be a bare host name with no scheme, port or path")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("namespace must be a bare host name with no scheme, port or path")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
				return fmt.Errorf("namespace must be a bare host name with no scheme, port or path")
			}
		}
	}
	return nil
}

// validateASBNamespacePool refuses a half-configured pool.
func validateASBNamespacePool(asbCfg ASBConfig, hasTarget bool) error {
	subscriptionID := strings.TrimSpace(asbCfg.SubscriptionID)
	resourceGroup := strings.TrimSpace(asbCfg.ResourceGroup)
	if subscriptionID == "" && resourceGroup == "" {
		return nil
	}
	if subscriptionID == "" || resourceGroup == "" {
		return fmt.Errorf("asb.subscription_id and asb.resource_group must be set together")
	}
	if !hasTarget {
		return fmt.Errorf("asb.subscription_id needs asb.connection_string or asb.namespace to name the first namespace")
	}
	if !isGUID(subscriptionID) {
		return fmt.Errorf("asb.subscription_id must be a subscription GUID")
	}
	if !isResourceGroupName(resourceGroup) {
		return fmt.Errorf("asb.resource_group must be 1-90 letters, digits, '-', '_', '.', '(' or ')', not ending in '.'")
	}
	return nil
}

func isGUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

func isResourceGroupName(s string) bool {
	if len(s) == 0 || len(s) > 90 || strings.HasSuffix(s, ".") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '-' || r == '_' || r == '.' || r == '(' || r == ')') {
			return false
		}
	}
	return true
}

// validateListenerTLSTuning validates the optional min/max TLS version,
// cipher suite, and curve preference tuning for one of the inbound HTTPS
// listeners (WebSub or WebSocket).
func validateListenerTLSTuning(fieldPrefix, minVersion, maxVersion, cipherSuites, curvePreferences string) error {
	if err := tlsconfig.ValidateVersionRange(minVersion, maxVersion); err != nil {
		return fmt.Errorf("%s_min_version/%s_max_version: %w", fieldPrefix, fieldPrefix, err)
	}
	if _, err := tlsconfig.ParseCipherSuites(cipherSuites); err != nil {
		return fmt.Errorf("%s_cipher_suites: %w", fieldPrefix, err)
	}
	if _, err := tlsconfig.ParseCurvePreferences(curvePreferences); err != nil {
		return fmt.Errorf("%s_curve_preferences: %w", fieldPrefix, err)
	}
	return nil
}

func validateKafkaConfig(kafkaCfg KafkaConfig) error {
	if len(kafkaCfg.Brokers) == 0 {
		return fmt.Errorf("kafka.brokers must contain at least one broker")
	}

	if kafkaCfg.TLS {
		if strings.TrimSpace(kafkaCfg.TLSCAFile) != "" {
			if err := validateReadableFile(kafkaCfg.TLSCAFile, "kafka.tls_ca_file", "kafka.tls"); err != nil {
				return err
			}
		}
		certFile := strings.TrimSpace(kafkaCfg.TLSCertFile)
		keyFile := strings.TrimSpace(kafkaCfg.TLSKeyFile)
		if certFile != "" || keyFile != "" {
			if certFile == "" || keyFile == "" {
				return fmt.Errorf("kafka.tls_cert_file and kafka.tls_key_file must be configured together")
			}
			if err := validateReadableFile(certFile, "kafka.tls_cert_file", "kafka.tls"); err != nil {
				return err
			}
			if err := validateReadableFile(keyFile, "kafka.tls_key_file", "kafka.tls"); err != nil {
				return err
			}
		}
	} else if strings.TrimSpace(kafkaCfg.TLSCAFile) != "" || strings.TrimSpace(kafkaCfg.TLSCertFile) != "" || strings.TrimSpace(kafkaCfg.TLSKeyFile) != "" || strings.TrimSpace(kafkaCfg.TLSServerName) != "" {
		return fmt.Errorf("kafka TLS files or server name require kafka.tls=true")
	}

	mechanism := strings.ToLower(strings.TrimSpace(kafkaCfg.SASLMechanism))
	switch mechanism {
	case "", "plain", "scram-sha-256", "scram-sha-512":
	default:
		return fmt.Errorf("kafka.sasl_mechanism must be one of plain, scram-sha-256, scram-sha-512")
	}

	if mechanism != "" {
		if kafkaCfg.SASLUsername == "" {
			return fmt.Errorf("kafka.sasl_username is required when kafka.sasl_mechanism is set")
		}
		if kafkaCfg.SASLPassword == "" {
			return fmt.Errorf("kafka.sasl_password is required when kafka.sasl_mechanism is set")
		}
	}

	return nil
}

func validateServerPorts(serverCfg ServerConfig) error {
	ports := []struct {
		name  string
		value int
	}{
		{name: "server.websub_http_port", value: serverCfg.WebSubHTTPPort},
		{name: "server.websub_https_port", value: serverCfg.WebSubHTTPSPort},
		{name: "server.websocket_port", value: serverCfg.WebSocketPort},
		{name: "server.websocket_https_port", value: serverCfg.WebSocketHTTPSPort},
		{name: "server.admin_port", value: serverCfg.AdminPort},
		{name: "server.metrics_port", value: serverCfg.MetricsPort},
	}

	seen := make(map[int]string, len(ports))
	for _, port := range ports {
		if port.value <= 0 {
			return fmt.Errorf("%s must be a positive integer, got %d", port.name, port.value)
		}
		if previous, exists := seen[port.value]; exists {
			return fmt.Errorf("%s port %d conflicts with %s", port.name, port.value, previous)
		}
		seen[port.value] = port.name
	}

	return nil
}

// validateServerTimeouts rejects a zero/negative read/write/idle timeout or
// max-header-byte ceiling on the managed WebSub/WebSocket HTTP(S) servers —
// the zero value for http.Server leaves these unbounded.
func validateServerTimeouts(serverCfg ServerConfig) error {
	if serverCfg.ReadTimeout <= 0 {
		return fmt.Errorf("server.read_timeout must be positive, got %s", serverCfg.ReadTimeout)
	}
	if serverCfg.WriteTimeout <= 0 {
		return fmt.Errorf("server.write_timeout must be positive, got %s", serverCfg.WriteTimeout)
	}
	if serverCfg.IdleTimeout <= 0 {
		return fmt.Errorf("server.idle_timeout must be positive, got %s", serverCfg.IdleTimeout)
	}
	if serverCfg.MaxHeaderBytes <= 0 {
		return fmt.Errorf("server.max_header_bytes must be positive, got %d", serverCfg.MaxHeaderBytes)
	}
	return nil
}

func validateReadableFile(filePath, fieldName, enabledFieldName string) error {
	trimmedPath := strings.TrimSpace(filePath)
	if trimmedPath == "" {
		return fmt.Errorf("%s is required when %s is true", fieldName, enabledFieldName)
	}

	info, err := os.Stat(trimmedPath)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("%s file %q does not exist", fieldName, trimmedPath)
		}
		return fmt.Errorf("failed to access %s file %q: %w", fieldName, trimmedPath, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s path %q must be a file, not a directory", fieldName, trimmedPath)
	}

	fileHandle, err := os.Open(trimmedPath)
	if err != nil {
		return fmt.Errorf("%s file %q is not readable: %w", fieldName, trimmedPath, err)
	}
	if err := fileHandle.Close(); err != nil {
		return fmt.Errorf("failed to close %s file %q after validation: %w", fieldName, trimmedPath, err)
	}

	return nil
}

// validateTracingConfig rejects a zero sampling rate: the OTel sampler treats it
// as unset and would export every span to an operator who asked for none.
func validateTracingConfig(cfg TracingConfig) error {
	if !cfg.Enabled {
		return nil
	}
	if cfg.SamplingRate <= 0 || cfg.SamplingRate > 1 {
		return fmt.Errorf("tracing.sampling_rate must be greater than 0 and at most 1 when tracing is enabled, got %v",
			cfg.SamplingRate)
	}
	return nil
}

// validateAnalyticsConfig refuses analytics that is on but could publish nothing.
func validateAnalyticsConfig(cfg AnalyticsConfig) error {
	if !cfg.Enabled {
		return nil
	}
	if len(cfg.EnabledPublishers) == 0 {
		return fmt.Errorf("analytics.enabled_publishers must name at least one publisher when analytics is enabled")
	}
	seen := make(map[string]bool, len(cfg.EnabledPublishers))
	for _, name := range cfg.EnabledPublishers {
		if name != AnalyticsPublisherMoesif {
			return fmt.Errorf("analytics.enabled_publishers: unknown publisher %q", name)
		}
		if seen[name] {
			return fmt.Errorf("analytics.enabled_publishers lists %q more than once", name)
		}
		seen[name] = true
	}
	return validateMoesifPublisherConfig(cfg.Publishers.Moesif)
}

func validateMoesifPublisherConfig(cfg MoesifPublisherConfig) error {
	if strings.TrimSpace(cfg.ApplicationID) == "" {
		return fmt.Errorf("analytics.publishers.moesif.application_id is required when the moesif publisher is enabled")
	}
	if cfg.BaseURL != "" {
		if u, err := url.Parse(cfg.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("analytics.publishers.moesif.moesif_base_url must be a valid URL such as https://api.moesif.net")
		}
	}
	for _, field := range []struct {
		key   string
		value int
	}{
		{"publish_interval", cfg.PublishInterval},
		{"event_queue_size", cfg.EventQueueSize},
		{"batch_size", cfg.BatchSize},
		{"timer_wakeup_seconds", cfg.TimerWakeupSeconds},
	} {
		if field.value < 1 {
			return fmt.Errorf("analytics.publishers.moesif.%s must be at least 1, got %d", field.key, field.value)
		}
	}
	// The Moesif client restarts its timer on every event, so it only sends a
	// part batch if the gap between hand-offs is longer than that timer.
	if cfg.TimerWakeupSeconds >= cfg.PublishInterval {
		return fmt.Errorf("analytics.publishers.moesif.timer_wakeup_seconds (%d) must be less than publish_interval (%d)", cfg.TimerWakeupSeconds, cfg.PublishInterval)
	}
	return nil
}
