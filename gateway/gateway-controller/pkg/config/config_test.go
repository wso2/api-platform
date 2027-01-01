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
	"crypto/tls"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonconstants "github.com/wso2/api-platform/common/constants"
	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/constants"
)

// validConfig returns a valid configuration for testing
func validConfig() *Config {
	return &Config{
		Controller: Controller{
			Server: ServerConfig{
				APIPort:                   8080,
				XDSPort:                   18000,
				GatewayID:                 constants.PlatformGatewayId,
				ReadTimeout:               30 * time.Second,
				ReadHeaderTimeout:         30 * time.Second,
				WriteTimeout:              60 * time.Second,
				IdleTimeout:               120 * time.Second,
				MaxHeaderBytes:            1 << 20,
				MaxCertificateUploadBytes: 1 << 20,
			},
			Storage: StorageConfig{
				Type: "sqlite",
				SQLite: SQLiteConfig{
					Path: "/tmp/test-controller.db",
				},
			},
			Logging: LoggingConfig{
				Level:  "info",
				Format: "json",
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
			ControlPlane: ControlPlaneConfig{
				Host:             "localhost",
				ReconnectInitial: 1 * time.Second,
				ReconnectMax:     30 * time.Second,
				PollingInterval:  5 * time.Second,
				SyncBatchSize:    50,
			},
			Metrics: MetricsConfig{
				Enabled: false,
			},
			EventHub: EventHubConfig{
				PollInterval:    3 * time.Second,
				CleanupInterval: 10 * time.Minute,
				RetentionPeriod: 1 * time.Hour,
			},
		},
		APIKey: APIKeyConfig{
			APIKeysPerUserPerAPI: 5,
			Algorithm:            constants.HashingAlgorithmSHA256,
		},
		Router: RouterConfig{
			ListenerPort: 9090,
			HTTPSEnabled: false,
			DownstreamTLS: DownstreamTLS{
				ClientCertificateRequest: ClientCertificateRequestMtlsHostnames,
			},
			AccessLogs: AccessLogsConfig{
				Enabled:    true,
				Format:     "json",
				JSONFields: map[string]string{"status": "%RESPONSE_CODE%"},
			},
			Upstream: RouterUpstream{
				TLS: UpstreamTLS{
					MinimumProtocolVersion: constants.TLSVersion12,
					MaximumProtocolVersion: constants.TLSVersion13,
					DisableSslVerification: true,
				},
				Timeouts: UpstreamTimeouts{
					RouteTimeoutMs:     60000,
					RouteIdleTimeoutMs: 30000,
					ConnectTimeoutMs:   5000,
				},
			},
			PolicyEngine: PolicyEngineConfig{
				TimeoutMs:        1000,
				MessageTimeoutMs: 500,
			},
			VHosts: VHostsConfig{
				Main:    VHostEntry{Default: "localhost"},
				Sandbox: VHostEntry{Default: "sandbox.localhost"},
			},
			HTTPListener: HTTPListenerConfig{
				ServerHeaderTransformation: commonconstants.OVERWRITE,
			},
		},
		// Transport defaults mirror production so collector-gated grpc validation
		// passes and the deprecated [analytics] alias stays neutral.
		Collector: CollectorConfig{
			Server: defaultGRPCEventServerConfig(),
		},
		Analytics: AnalyticsConfig{
			GRPCEventServerCfg: defaultGRPCEventServerConfig(),
		},
	}
}

func TestConfig_Validate_StorageType(t *testing.T) {
	tests := []struct {
		name        string
		storageType string
		wantErr     bool
		errContains string
	}{
		{name: "Valid sqlite", storageType: "sqlite", wantErr: true, errContains: "storage.sqlite.path is required"},
		{name: "Valid postgres", storageType: "postgres", wantErr: true, errContains: "storage.postgres.host is required"},
		{name: "Invalid type", storageType: "invalid", wantErr: true, errContains: "storage.type must be one of"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Storage.Type = tt.storageType
			cfg.Controller.Storage.SQLite = SQLiteConfig{} // clear sqlite config to test type-only validation
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				if tt.errContains != "" {
					assert.Contains(t, err.Error(), tt.errContains)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_SQLiteConfig(t *testing.T) {
	cfg := validConfig()
	cfg.Controller.Storage.Type = "sqlite"
	cfg.Controller.Storage.SQLite.Path = "/tmp/test.db"
	err := cfg.Validate()
	assert.NoError(t, err)
}

func TestConfig_Validate_PostgresConfig(t *testing.T) {
	tests := []struct {
		name        string
		configure   func(*Config)
		wantErr     bool
		errContains string
		wantSSLMode string
	}{
		{
			name: "Valid postgres with fields",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
			},
			wantErr: false,
		},
		{
			name: "Valid postgres with dsn",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.DSN = "postgres://user:pass@localhost:5432/testdb?sslmode=require"
			},
			wantErr: false,
		},
		{
			name: "Missing host when dsn empty",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
			},
			wantErr:     true,
			errContains: "storage.postgres.host is required",
		},
		{
			name: "Missing database when dsn empty",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.User = "user"
			},
			wantErr:     true,
			errContains: "storage.postgres.database is required",
		},
		{
			name: "Missing user when dsn empty",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
			},
			wantErr:     true,
			errContains: "storage.postgres.user is required",
		},
		{
			name: "Invalid sslmode",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.SSLMode = "bad"
			},
			wantErr:     true,
			errContains: "storage.postgres.sslmode must be one of",
		},
		{
			name: "Valid sslmode allow",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.SSLMode = "allow"
			},
			wantErr:     false,
			wantSSLMode: "allow",
		},
		{
			name: "Valid sslmode prefer case-insensitive",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.SSLMode = "PREFER"
			},
			wantErr:     false,
			wantSSLMode: "prefer",
		},
		{
			name: "Invalid max open conns",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.MaxOpenConns = -1
			},
			wantErr:     true,
			errContains: "storage.postgres.max_open_conns must be >= 1",
		},
		{
			name: "Invalid max idle conns",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.MaxIdleConns = -1
			},
			wantErr:     true,
			errContains: "storage.postgres.max_idle_conns must be >= 0",
		},
		{
			name: "Invalid postgres port",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.Port = 70000
			},
			wantErr:     true,
			errContains: "storage.postgres.port must be between 1 and 65535",
		},
		{
			name: "Invalid conn max lifetime",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.ConnMaxLifetime = -1 * time.Second
			},
			wantErr:     true,
			errContains: "storage.postgres.conn_max_lifetime must be >= 0",
		},
		{
			name: "Invalid conn max idle time",
			configure: func(cfg *Config) {
				cfg.Controller.Storage.Postgres.Host = "localhost"
				cfg.Controller.Storage.Postgres.Database = "testdb"
				cfg.Controller.Storage.Postgres.User = "user"
				cfg.Controller.Storage.Postgres.ConnMaxIdleTime = -1 * time.Second
			},
			wantErr:     true,
			errContains: "storage.postgres.conn_max_idle_time must be >= 0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Storage.Type = "postgres"
			tt.configure(cfg)
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				if tt.errContains != "" {
					assert.Contains(t, err.Error(), tt.errContains)
				}
			} else {
				assert.NoError(t, err)
				if tt.wantSSLMode != "" {
					assert.Equal(t, tt.wantSSLMode, cfg.Controller.Storage.Postgres.SSLMode)
				}
			}
		})
	}
}

func TestConfig_Validate_SQLiteConfig_GlobalDatabasePath(t *testing.T) {
	cfg := validConfig()
	cfg.Controller.Storage.Type = "sqlite"
	cfg.Controller.Storage.SQLite.Path = ""
	cfg.Controller.Storage.Database = &DatabaseConfig{
		Path: "/tmp/from-global.db",
	}

	err := cfg.Validate()
	require.NoError(t, err)
	assert.Equal(t, "/tmp/from-global.db", cfg.Controller.Storage.EffectiveSQLitePath())
}

func TestConfig_Validate_PostgresConfig_GlobalDatabaseOverridesLegacy(t *testing.T) {
	cfg := validConfig()
	cfg.Controller.Storage.Type = "postgres"
	cfg.Controller.Storage.Postgres.Host = "legacy-host"
	cfg.Controller.Storage.Postgres.Database = "legacy-db"
	cfg.Controller.Storage.Postgres.User = "legacy-user"
	cfg.Controller.Storage.Database = &DatabaseConfig{
		Driver:   "postgres",
		Host:     "global-host",
		Database: "global-db",
		User:     "global-user",
		Options: map[string]string{
			"sslmode": "prefer",
		},
	}

	err := cfg.Validate()
	require.NoError(t, err)
	assert.Equal(t, "global-host", cfg.Controller.Storage.Postgres.Host)
	assert.Equal(t, "global-db", cfg.Controller.Storage.Postgres.Database)
	assert.Equal(t, "global-user", cfg.Controller.Storage.Postgres.User)
	assert.Equal(t, "prefer", cfg.Controller.Storage.Postgres.SSLMode)
}

func TestConfig_Validate_SQLServerConfig_GlobalDatabase(t *testing.T) {
	tests := []struct {
		name        string
		database    *DatabaseConfig
		wantErr     bool
		errContains string
	}{
		{
			name:        "Missing global database section",
			database:    nil,
			wantErr:     true,
			errContains: "storage.database is required",
		},
		{
			name: "Invalid driver",
			database: &DatabaseConfig{
				Driver:   "postgres",
				Host:     "localhost",
				Database: "gw",
				User:     "sa",
			},
			wantErr:     true,
			errContains: "storage.database.driver must be one of",
		},
		{
			name: "Invalid encrypt option",
			database: &DatabaseConfig{
				Driver:   "sqlserver",
				Host:     "localhost",
				Database: "gw",
				User:     "sa",
				Options: map[string]string{
					"encrypt": "bad",
				},
			},
			wantErr:     true,
			errContains: "storage.database.options.encrypt must be one of",
		},
		{
			name: "Valid SQLServer global database config",
			database: &DatabaseConfig{
				Driver:   "mssql",
				Host:     "localhost",
				Database: "gw",
				User:     "sa",
				Options: map[string]string{
					"encrypt":                  "strict",
					"trust_server_certificate": "true",
				},
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Storage.Type = "sqlserver"
			cfg.Controller.Storage.Database = tt.database

			err := cfg.Validate()
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, cfg.Controller.Storage.Database)
			assert.Equal(t, 1433, cfg.Controller.Storage.Database.Port)
			assert.Equal(t, "strict", cfg.Controller.Storage.SQLServerEncrypt())
			assert.True(t, cfg.Controller.Storage.SQLServerTrustServerCertificate())
		})
	}
}

// TestLoadConfig_TokenResolvesFromEnv verifies the {{ env }} interpolation path that
// replaced the removed koanf APIP_GW_ prefix override: a config whose values are
// tokens is resolved from the environment at load time.
func TestLoadConfig_TokenResolvesFromEnv(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")
	contents := `
[controller.storage]
type = '{{ env "APIP_GW_CONTROLLER_STORAGE_TYPE" "sqlite" }}'

[controller.storage.database]
dsn = '{{ env "APIP_GW_CONTROLLER_STORAGE_DATABASE_DSN" "" }}'
`
	require.NoError(t, os.WriteFile(configPath, []byte(contents), 0o644))

	const dsn = "sqlserver://sa:secret@sqlserver.local:1433?database=gateway&encrypt=disable"
	t.Setenv("APIP_GW_CONTROLLER_STORAGE_TYPE", "sqlserver")
	t.Setenv("APIP_GW_CONTROLLER_STORAGE_DATABASE_DSN", dsn)

	cfg, err := LoadConfig(configPath)
	require.NoError(t, err)
	require.NotNil(t, cfg.Controller.Storage.Database)
	assert.Equal(t, "sqlserver", cfg.Controller.Storage.Type)
	assert.Equal(t, dsn, cfg.Controller.Storage.Database.DSN)
}

// TestLoadConfig_EnvDoesNotOverrideWithoutToken verifies the koanf APIP_GW_ prefix
// override is gone: an APIP_GW_* variable has no effect on a config key that is not
// wired to it through an explicit {{ env }} token. Defaults / file values win.
func TestLoadConfig_EnvDoesNotOverrideWithoutToken(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")
	contents := `
[controller.logging]
level = "info"
`
	require.NoError(t, os.WriteFile(configPath, []byte(contents), 0o644))

	// Both of these used to override config keys via the removed env provider.
	t.Setenv("APIP_GW_CONTROLLER_LOGGING_LEVEL", "debug")
	t.Setenv("APIP_GW_CONTROLLER_STORAGE_TYPE", "postgres")

	cfg, err := LoadConfig(configPath)
	require.NoError(t, err)
	assert.Equal(t, "info", cfg.Controller.Logging.Level, "APIP_GW_ env must not override a token-free key")
	assert.Equal(t, "sqlite", cfg.Controller.Storage.Type, "storage type must keep its default, not the env value")
}

func TestConfig_Validate_AccessLogFormat(t *testing.T) {
	tests := []struct {
		name        string
		format      string
		wantErr     bool
		errContains string
	}{
		{name: "Valid json", format: "json", wantErr: false},
		{name: "Valid text", format: "text", wantErr: true, errContains: "text_format must be configured"},
		{name: "Invalid format", format: "xml", wantErr: true, errContains: "format must be either 'json' or 'text'"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.AccessLogs.Format = tt.format
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_AccessLogFields(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		format      string
		jsonFields  map[string]string
		textFormat  string
		wantErr     bool
		errContains string
	}{
		{
			name:       "JSON with fields",
			enabled:    true,
			format:     "json",
			jsonFields: map[string]string{"status": "%RESPONSE_CODE%"},
			wantErr:    false,
		},
		{
			name:        "JSON without fields",
			enabled:     true,
			format:      "json",
			jsonFields:  nil,
			wantErr:     true,
			errContains: "json_fields must be configured",
		},
		{
			name:       "Text with format",
			enabled:    true,
			format:     "text",
			textFormat: "[%START_TIME%]",
			wantErr:    false,
		},
		{
			name:        "Text without format",
			enabled:     true,
			format:      "text",
			textFormat:  "",
			wantErr:     true,
			errContains: "text_format must be configured",
		},
		{
			name:       "Disabled - no validation",
			enabled:    false,
			format:     "json",
			jsonFields: nil,
			wantErr:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.AccessLogs.Enabled = tt.enabled
			cfg.Router.AccessLogs.Format = tt.format
			cfg.Router.AccessLogs.JSONFields = tt.jsonFields
			cfg.Router.AccessLogs.TextFormat = tt.textFormat
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_LogLevel(t *testing.T) {
	tests := []struct {
		name    string
		level   string
		wantErr bool
	}{
		{name: "debug", level: "debug", wantErr: false},
		{name: "info", level: "info", wantErr: false},
		{name: "warn", level: "warn", wantErr: false},
		{name: "warning", level: "warning", wantErr: false},
		{name: "error", level: "error", wantErr: false},
		{name: "DEBUG uppercase", level: "DEBUG", wantErr: false},
		{name: "invalid", level: "trace", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Logging.Level = tt.level
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), "logging.level must be one of")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_LogFormat(t *testing.T) {
	tests := []struct {
		name    string
		format  string
		wantErr bool
	}{
		{name: "json", format: "json", wantErr: false},
		{name: "text", format: "text", wantErr: false},
		{name: "invalid", format: "xml", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Logging.Format = tt.format
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), "logging.format must be either")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_Ports(t *testing.T) {
	tests := []struct {
		name        string
		apiPort     int
		xdsPort     int
		adminPort   int
		adminEnable bool
		wantErr     bool
		errContains string
	}{
		{name: "Valid ports", apiPort: 8080, xdsPort: 18000, adminPort: 9092, adminEnable: true, wantErr: false},
		{name: "API port too low", apiPort: 0, xdsPort: 18000, adminPort: 9092, adminEnable: true, wantErr: true, errContains: "server.api_port must be between"},
		{name: "API port too high", apiPort: 70000, xdsPort: 18000, adminPort: 9092, adminEnable: true, wantErr: true, errContains: "server.api_port must be between"},
		{name: "XDS port too low", apiPort: 8080, xdsPort: 0, adminPort: 9092, adminEnable: true, wantErr: true, errContains: "server.xds_port must be between"},
		{name: "XDS port too high", apiPort: 8080, xdsPort: 70000, adminPort: 9092, adminEnable: true, wantErr: true, errContains: "server.xds_port must be between"},
		{name: "Admin port too low", apiPort: 8080, xdsPort: 18000, adminPort: 0, adminEnable: true, wantErr: true, errContains: "admin_server.port must be between"},
		{name: "Admin port too high", apiPort: 8080, xdsPort: 18000, adminPort: 70000, adminEnable: true, wantErr: true, errContains: "admin_server.port must be between"},
		{name: "Admin conflicts with API port", apiPort: 8080, xdsPort: 18000, adminPort: 8080, adminEnable: true, wantErr: true, errContains: "admin_server.port cannot be same as server.api_port"},
		{name: "Admin conflicts with xDS port", apiPort: 8080, xdsPort: 18000, adminPort: 18000, adminEnable: true, wantErr: true, errContains: "admin_server.port cannot be same as server.xds_port"},
		{name: "Admin disabled ignores admin port", apiPort: 8080, xdsPort: 18000, adminPort: 0, adminEnable: false, wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Server.APIPort = tt.apiPort
			cfg.Controller.Server.XDSPort = tt.xdsPort
			cfg.Controller.AdminServer.Enabled = tt.adminEnable
			cfg.Controller.AdminServer.Port = tt.adminPort
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_ServerTLS(t *testing.T) {
	validTLS := func() ServerTLSConfig {
		return ServerTLSConfig{
			Enabled:                true,
			Port:                   9093,
			CertPath:               "./certs/rest-api.crt",
			KeyPath:                "./certs/rest-api.key",
			MinimumProtocolVersion: "TLS1_2",
			MaximumProtocolVersion: "TLS1_3",
			EcdhCurves:             "X25519,P-256",
		}
	}

	tests := []struct {
		name        string
		mutate      func(*ServerTLSConfig)
		wantErr     bool
		errContains string
	}{
		{name: "valid config", mutate: func(tls *ServerTLSConfig) {}, wantErr: false},
		{
			name:    "PQC hybrid group opt-in",
			mutate:  func(tls *ServerTLSConfig) { tls.EcdhCurves = "X25519MLKEM768,X25519,P-256" },
			wantErr: false,
		},
		{
			name: "restricted cipher suite list",
			mutate: func(tls *ServerTLSConfig) {
				tls.Ciphers = "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256"
			},
			wantErr: false,
		},
		{
			name:        "invalid port zero",
			mutate:      func(tls *ServerTLSConfig) { tls.Port = 0 },
			wantErr:     true,
			errContains: "server.tls.port must be between",
		},
		{
			name:        "port conflicts with api_port",
			mutate:      func(tls *ServerTLSConfig) { tls.Port = 8080 },
			wantErr:     true,
			errContains: "server.tls.port cannot be same as server.api_port",
		},
		{
			name:        "port conflicts with xds_port",
			mutate:      func(tls *ServerTLSConfig) { tls.Port = 18000 },
			wantErr:     true,
			errContains: "server.tls.port cannot be same as server.xds_port",
		},
		{
			name:        "missing cert path",
			mutate:      func(tls *ServerTLSConfig) { tls.CertPath = "" },
			wantErr:     true,
			errContains: "server.tls.cert_path is required",
		},
		{
			name:        "missing key path",
			mutate:      func(tls *ServerTLSConfig) { tls.KeyPath = "" },
			wantErr:     true,
			errContains: "server.tls.key_path is required",
		},
		{
			name:        "missing minimum protocol version",
			mutate:      func(tls *ServerTLSConfig) { tls.MinimumProtocolVersion = "" },
			wantErr:     true,
			errContains: "minimum_protocol_version",
		},
		{
			name: "minimum protocol version greater than maximum",
			mutate: func(tls *ServerTLSConfig) {
				tls.MinimumProtocolVersion = "TLS1_3"
				tls.MaximumProtocolVersion = "TLS1_2"
			},
			wantErr:     true,
			errContains: "cannot be greater than maximum_protocol_version",
		},
		{
			name:        "unsupported cipher suite",
			mutate:      func(tls *ServerTLSConfig) { tls.Ciphers = "TLS_RSA_WITH_RC4_128_SHA" },
			wantErr:     true,
			errContains: "server.tls.ciphers",
		},
		{
			name:        "unsupported ecdh curve",
			mutate:      func(tls *ServerTLSConfig) { tls.EcdhCurves = "not-a-curve" },
			wantErr:     true,
			errContains: "server.tls.ecdh_curves",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Server.APIPort = 8080
			cfg.Controller.Server.XDSPort = 18000
			tlsCfg := validTLS()
			tt.mutate(&tlsCfg)
			cfg.Controller.Server.TLS = tlsCfg

			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}

	t.Run("disabled - no validation", func(t *testing.T) {
		cfg := validConfig()
		cfg.Controller.Server.TLS = ServerTLSConfig{Enabled: false, Port: 0} // invalid but should pass since disabled
		assert.NoError(t, cfg.Validate())
	})

	t.Run("conflicts with admin_server.port", func(t *testing.T) {
		cfg := validConfig()
		cfg.Controller.Server.APIPort = 8080
		cfg.Controller.Server.XDSPort = 18000
		cfg.Controller.AdminServer.Enabled = true
		cfg.Controller.AdminServer.Port = 9092
		tlsCfg := validTLS()
		tlsCfg.Port = 9092
		cfg.Controller.Server.TLS = tlsCfg
		err := cfg.Validate()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "admin_server.port cannot be same as server.tls.port")
	})

	t.Run("conflicts with metrics.port", func(t *testing.T) {
		cfg := validConfig()
		cfg.Controller.Server.APIPort = 8080
		cfg.Controller.Server.XDSPort = 18000
		cfg.Controller.Metrics.Enabled = true
		cfg.Controller.Metrics.Port = 9091
		tlsCfg := validTLS()
		tlsCfg.Port = 9091
		cfg.Controller.Server.TLS = tlsCfg
		err := cfg.Validate()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "metrics.port cannot be same as server.tls.port")
	})
}

// TestConfig_Validate_XDSServerTLS verifies Config.Validate() routes
// server.xds_tls and policy_server.tls through ValidateXDSServerTLS.
func TestConfig_Validate_XDSServerTLS(t *testing.T) {
	validXDSTLS := func() XDSServerTLSConfig {
		return XDSServerTLSConfig{
			Enabled:                 true,
			CertFile:                "./xds-certs/server.crt",
			KeyFile:                 "./xds-certs/server.key",
			ClientCAFile:            "./xds-certs/ca.crt",
			AllowedClientIdentities: []string{"spiffe://api-platform/gateway-runtime/envoy"},
			MinimumProtocolVersion:  "TLS1_2",
			MaximumProtocolVersion:  "TLS1_3",
			EcdhCurves:              "X25519,P-256",
		}
	}

	t.Run("valid server.xds_tls passes", func(t *testing.T) {
		cfg := validConfig()
		cfg.Controller.Server.XDSTLS = validXDSTLS()
		assert.NoError(t, cfg.Validate())
	})

	t.Run("invalid server.xds_tls is rejected with a prefixed error", func(t *testing.T) {
		cfg := validConfig()
		tlsCfg := validXDSTLS()
		tlsCfg.AllowedClientIdentities = nil
		cfg.Controller.Server.XDSTLS = tlsCfg
		err := cfg.Validate()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "server.xds_tls.allowed_client_identities")
	})

	t.Run("valid policy_server.tls passes", func(t *testing.T) {
		cfg := validConfig()
		tlsCfg := validXDSTLS()
		tlsCfg.AllowedClientIdentities = []string{"spiffe://api-platform/gateway-runtime/policy-engine"}
		cfg.Controller.PolicyServer.TLS = tlsCfg
		assert.NoError(t, cfg.Validate())
	})

	t.Run("invalid policy_server.tls is rejected with a prefixed error", func(t *testing.T) {
		cfg := validConfig()
		tlsCfg := validXDSTLS()
		tlsCfg.ClientCAFile = ""
		cfg.Controller.PolicyServer.TLS = tlsCfg
		err := cfg.Validate()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "policy_server.tls.client_ca_file")
	})

	t.Run("disabled by default -- no validation", func(t *testing.T) {
		cfg := validConfig()
		assert.NoError(t, cfg.Validate())
	})
}

// TestParseServerEcdhCurves tests the ECDH curve preference parser used by
// ServerTLSConfig.EcdhCurves.
func TestParseServerEcdhCurves(t *testing.T) {
	t.Run("classical curves only", func(t *testing.T) {
		curves, err := ParseServerEcdhCurves("X25519,P-256")
		require.NoError(t, err)
		assert.Equal(t, []tls.CurveID{tls.X25519, tls.CurveP256}, curves)
	})

	t.Run("PQC hybrid group prepended", func(t *testing.T) {
		curves, err := ParseServerEcdhCurves("X25519MLKEM768,X25519,P-256")
		require.NoError(t, err)
		assert.Equal(t, []tls.CurveID{tls.X25519MLKEM768, tls.X25519, tls.CurveP256}, curves)
	})

	t.Run("whitespace tolerated", func(t *testing.T) {
		curves, err := ParseServerEcdhCurves(" X25519 , P-256 ")
		require.NoError(t, err)
		assert.Equal(t, []tls.CurveID{tls.X25519, tls.CurveP256}, curves)
	})

	t.Run("unsupported curve name rejected", func(t *testing.T) {
		_, err := ParseServerEcdhCurves("X25519,not-a-curve")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported ecdh curve")
	})

	t.Run("empty string rejected", func(t *testing.T) {
		_, err := ParseServerEcdhCurves("")
		assert.Error(t, err)
	})
}

// TestValidateServerTLSVersions tests the min/max protocol version
// validation used by ServerTLSConfig.
func TestValidateServerTLSVersions(t *testing.T) {
	t.Run("valid TLS1_2 to TLS1_3 range", func(t *testing.T) {
		assert.NoError(t, ValidateServerTLSVersions("TLS1_2", "TLS1_3"))
	})

	t.Run("equal min and max", func(t *testing.T) {
		assert.NoError(t, ValidateServerTLSVersions("TLS1_2", "TLS1_2"))
	})

	t.Run("unrecognized minimum version", func(t *testing.T) {
		err := ValidateServerTLSVersions("bogus", "TLS1_3")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "minimum_protocol_version")
	})

	t.Run("unrecognized maximum version", func(t *testing.T) {
		err := ValidateServerTLSVersions("TLS1_2", "bogus")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "maximum_protocol_version")
	})

	t.Run("minimum greater than maximum", func(t *testing.T) {
		err := ValidateServerTLSVersions("TLS1_3", "TLS1_2")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot be greater than maximum_protocol_version")
	})
}

// TestParseServerTLSVersion tests the version-name to crypto/tls-identifier
// conversion used by ServerTLSConfig.
func TestParseServerTLSVersion(t *testing.T) {
	tests := []struct {
		name    string
		version string
		want    uint16
	}{
		{"TLS1_0", "TLS1_0", tls.VersionTLS10},
		{"TLS1_1", "TLS1_1", tls.VersionTLS11},
		{"TLS1_2", "TLS1_2", tls.VersionTLS12},
		{"TLS1_3", "TLS1_3", tls.VersionTLS13},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseServerTLSVersion(tt.version)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("unrecognized version", func(t *testing.T) {
		_, ok := ParseServerTLSVersion("bogus")
		assert.False(t, ok)
	})
}

// TestParseServerCiphers tests the cipher-suite-name parser used by
// ServerTLSConfig.Ciphers.
func TestParseServerCiphers(t *testing.T) {
	t.Run("empty string is valid and means Go's defaults", func(t *testing.T) {
		suites, err := ParseServerCiphers("")
		require.NoError(t, err)
		assert.Nil(t, suites)
	})

	t.Run("restricts to the named secure suites", func(t *testing.T) {
		suites, err := ParseServerCiphers("TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256")
		require.NoError(t, err)
		assert.Equal(t, []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}, suites)
	})

	t.Run("whitespace tolerated", func(t *testing.T) {
		suites, err := ParseServerCiphers(" TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256 ")
		require.NoError(t, err)
		assert.Equal(t, []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}, suites)
	})

	t.Run("insecure cipher suite rejected", func(t *testing.T) {
		_, err := ParseServerCiphers("TLS_RSA_WITH_RC4_128_SHA")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported or insecure cipher suite")
	})

	t.Run("unrecognized cipher suite name rejected", func(t *testing.T) {
		_, err := ParseServerCiphers("NOT_A_REAL_SUITE")
		assert.Error(t, err)
	})
}

func TestConfig_Validate_MetricsConfig(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		port        int
		apiPort     int
		xdsPort     int
		adminPort   int
		adminEnable bool
		wantErr     bool
		errContains string
	}{
		{name: "Metrics disabled", enabled: false, port: 0, adminEnable: true, adminPort: 9092, wantErr: false},
		{name: "Valid metrics config", enabled: true, port: 9091, apiPort: 8080, xdsPort: 18000, adminEnable: true, adminPort: 9092, wantErr: false},
		{name: "Invalid metrics port", enabled: true, port: 0, adminEnable: true, adminPort: 9092, wantErr: true, errContains: "metrics.port must be between"},
		{name: "Port too high", enabled: true, port: 70000, adminEnable: true, adminPort: 9092, wantErr: true, errContains: "metrics.port must be between"},
		{name: "Same as API port", enabled: true, port: 8080, apiPort: 8080, xdsPort: 18000, adminEnable: true, adminPort: 9092, wantErr: true, errContains: "metrics.port cannot be same as server.api_port"},
		{name: "Same as XDS port", enabled: true, port: 18000, apiPort: 8080, xdsPort: 18000, adminEnable: true, adminPort: 9092, wantErr: true, errContains: "metrics.port cannot be same as server.xds_port"},
		{name: "Same as admin port", enabled: true, port: 9092, apiPort: 8080, xdsPort: 18000, adminEnable: true, adminPort: 9092, wantErr: true, errContains: "metrics.port cannot be same as admin_server.port"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Metrics.Enabled = tt.enabled
			cfg.Controller.Metrics.Port = tt.port
			if tt.apiPort != 0 {
				cfg.Controller.Server.APIPort = tt.apiPort
			}
			if tt.xdsPort != 0 {
				cfg.Controller.Server.XDSPort = tt.xdsPort
			}
			cfg.Controller.AdminServer.Enabled = tt.adminEnable
			if tt.adminPort != 0 {
				cfg.Controller.AdminServer.Port = tt.adminPort
			}
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_RouterListenerPort(t *testing.T) {
	tests := []struct {
		name        string
		port        int
		wantErr     bool
		errContains string
	}{
		{name: "Valid port", port: 9090, wantErr: false},
		{name: "Port too low", port: 0, wantErr: true, errContains: "router.listener_port must be between"},
		{name: "Port too high", port: 70000, wantErr: true, errContains: "router.listener_port must be between"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.ListenerPort = tt.port
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestDefaultConfig_AdminServerDefaults(t *testing.T) {
	cfg := defaultConfig()
	assert.True(t, cfg.Controller.AdminServer.Enabled)
	assert.Equal(t, 9092, cfg.Controller.AdminServer.Port)
	assert.Equal(t, []string{"*"}, cfg.Controller.AdminServer.AllowedIPs)
}

func TestDefaultConfig_PresentDefaultIdentityOn(t *testing.T) {
	cfg := defaultConfig()
	assert.True(t, cfg.Router.Upstream.TLS.PresentDefaultIdentity)
}

func TestLoadConfig_PresentDefaultIdentity(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		want     bool
	}{
		{name: "omitted", contents: "[router.upstream.tls]\nverify_host_name = true\n", want: true},
		{name: "on", contents: "[router.upstream.tls]\npresent_default_identity = true\n", want: true},
		{name: "off", contents: "[router.upstream.tls]\npresent_default_identity = false\n", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.toml")
			require.NoError(t, os.WriteFile(configPath, []byte(tt.contents), 0o644))

			cfg, err := LoadConfig(configPath)
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Router.Upstream.TLS.PresentDefaultIdentity)
		})
	}
}

// Header names must be RFC 7230 tokens that carry no proxy or framing
// semantics, whatever https_enabled says.
func TestConfig_ValidateClientCertificateHeaderName(t *testing.T) {
	tests := []struct {
		name        string
		headerName  string
		wantErr     bool
		errContains string
	}{
		{name: "shipped default", headerName: "X-WSO2-CLIENT-CERTIFICATE", wantErr: false},
		{name: "space is not a valid tchar", headerName: "X Bad", wantErr: true, errContains: "is not a valid HTTP header name"},
		{name: "colon is not a valid tchar", headerName: "X:Y", wantErr: true, errContains: "is not a valid HTTP header name"},
		{name: "reserved x-forwarded-client-cert", headerName: "x-forwarded-client-cert", wantErr: true, errContains: "x-forwarded-client-cert cannot be used as the client certificate header"},
		{name: "reserved X-Forwarded-Client-Cert", headerName: "X-Forwarded-Client-Cert", wantErr: true, errContains: "X-Forwarded-Client-Cert cannot be used as the client certificate header"},
		{name: "reserved Host", headerName: "Host", wantErr: true, errContains: "Host cannot be used as the client certificate header"},
		{name: "reserved connection", headerName: "connection", wantErr: true, errContains: "connection cannot be used as the client certificate header"},
		{name: "reserved Content-Length", headerName: "Content-Length", wantErr: true, errContains: "Content-Length cannot be used as the client certificate header"},
		{name: "reserved Transfer-Encoding", headerName: "Transfer-Encoding", wantErr: true, errContains: "Transfer-Encoding cannot be used as the client certificate header"},
		{name: "reserved TE", headerName: "TE", wantErr: true, errContains: "TE cannot be used as the client certificate header"},
		{name: "reserved Upgrade", headerName: "Upgrade", wantErr: true, errContains: "Upgrade cannot be used as the client certificate header"},
		{name: "reserved Keep-Alive", headerName: "Keep-Alive", wantErr: true, errContains: "Keep-Alive cannot be used as the client certificate header"},
		{name: "reserved Proxy-Connection", headerName: "Proxy-Connection", wantErr: true, errContains: "Proxy-Connection cannot be used as the client certificate header"},
		{name: "reserved Trailer", headerName: "Trailer", wantErr: true, errContains: "Trailer cannot be used as the client certificate header"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.DownstreamTLS.ClientCertificateHeader.Name = tt.headerName
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_HTTPSPort(t *testing.T) {
	tests := []struct {
		name         string
		httpsEnabled bool
		httpsPort    int
		wantErr      bool
		errContains  string
	}{
		{name: "HTTPS disabled", httpsEnabled: false, httpsPort: 0, wantErr: false},
		{name: "Valid HTTPS port", httpsEnabled: true, httpsPort: 8443, wantErr: true, errContains: "cert_path is required"},
		{name: "Invalid HTTPS port", httpsEnabled: true, httpsPort: 0, wantErr: true, errContains: "router.https_port must be between"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPSEnabled = tt.httpsEnabled
			cfg.Router.HTTPSPort = tt.httpsPort
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateControlPlaneConfig(t *testing.T) {
	tests := []struct {
		name             string
		host             string
		token            string
		reconnectInitial time.Duration
		reconnectMax     time.Duration
		pollingInterval  time.Duration
		syncBatchSize    int
		wantErr          bool
		errContains      string
	}{
		{
			name:             "Valid config",
			host:             "localhost",
			reconnectInitial: 1 * time.Second,
			reconnectMax:     30 * time.Second,
			pollingInterval:  5 * time.Second,
			syncBatchSize:    50,
			wantErr:          false,
		},
		{
			name:             "Missing host (standalone mode)",
			host:             "",
			reconnectInitial: 1 * time.Second,
			reconnectMax:     30 * time.Second,
			pollingInterval:  5 * time.Second,
			syncBatchSize:    50,
			wantErr:          false,
		},
		{
			name:        "Token set without host",
			host:        "",
			token:       "some-token",
			wantErr:     true,
			errContains: "controlplane.host is required when controlplane.token is set",
		},
		{
			name:             "Non-positive reconnect initial",
			host:             "localhost",
			reconnectInitial: 0,
			reconnectMax:     30 * time.Second,
			pollingInterval:  5 * time.Second,
			syncBatchSize:    50,
			wantErr:          true,
			errContains:      "controlplane.reconnect_initial must be positive",
		},
		{
			name:             "Non-positive reconnect max",
			host:             "localhost",
			reconnectInitial: 1 * time.Second,
			reconnectMax:     0,
			pollingInterval:  5 * time.Second,
			syncBatchSize:    50,
			wantErr:          true,
			errContains:      "controlplane.reconnect_max must be positive",
		},
		{
			name:             "Initial greater than max",
			host:             "localhost",
			reconnectInitial: 60 * time.Second,
			reconnectMax:     30 * time.Second,
			pollingInterval:  5 * time.Second,
			syncBatchSize:    50,
			wantErr:          true,
			errContains:      "reconnect_initial",
		},
		{
			name:             "Non-positive polling interval",
			host:             "localhost",
			reconnectInitial: 1 * time.Second,
			reconnectMax:     30 * time.Second,
			pollingInterval:  0,
			syncBatchSize:    50,
			wantErr:          true,
			errContains:      "controlplane.polling_interval must be positive",
		},
		{
			name:             "Non-positive sync batch size",
			host:             "localhost",
			reconnectInitial: 1 * time.Second,
			reconnectMax:     30 * time.Second,
			pollingInterval:  5 * time.Second,
			syncBatchSize:    -1,
			wantErr:          true,
			errContains:      "controlplane.sync_batch_size must be positive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.ControlPlane.Host = tt.host
			cfg.Controller.ControlPlane.Token = tt.token
			cfg.Controller.ControlPlane.ReconnectInitial = tt.reconnectInitial
			cfg.Controller.ControlPlane.ReconnectMax = tt.reconnectMax
			cfg.Controller.ControlPlane.PollingInterval = tt.pollingInterval
			cfg.Controller.ControlPlane.SyncBatchSize = tt.syncBatchSize
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateTLSConfig(t *testing.T) {
	tests := []struct {
		name        string
		minVersion  string
		maxVersion  string
		wantErr     bool
		errContains string
	}{
		{name: "Valid TLS 1.2 to 1.3", minVersion: constants.TLSVersion12, maxVersion: constants.TLSVersion13, wantErr: false},
		{name: "Valid TLS 1.0 to 1.3", minVersion: constants.TLSVersion10, maxVersion: constants.TLSVersion13, wantErr: false},
		{name: "Valid same version", minVersion: constants.TLSVersion12, maxVersion: constants.TLSVersion12, wantErr: false},
		{name: "Empty min version", minVersion: "", maxVersion: constants.TLSVersion13, wantErr: true, errContains: "minimum_protocol_version is required"},
		{name: "Empty max version", minVersion: constants.TLSVersion12, maxVersion: "", wantErr: true, errContains: "maximum_protocol_version is required"},
		{name: "Invalid min version", minVersion: "TLS1.5", maxVersion: constants.TLSVersion13, wantErr: true, errContains: "minimum_protocol_version must be one of"},
		{name: "Invalid max version", minVersion: constants.TLSVersion12, maxVersion: "TLS1.5", wantErr: true, errContains: "maximum_protocol_version must be one of"},
		{name: "Min greater than max", minVersion: constants.TLSVersion13, maxVersion: constants.TLSVersion12, wantErr: true, errContains: "cannot be greater than"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.Upstream.TLS.MinimumProtocolVersion = tt.minVersion
			cfg.Router.Upstream.TLS.MaximumProtocolVersion = tt.maxVersion
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateTLSCiphers(t *testing.T) {
	tests := []struct {
		name        string
		ciphers     string
		wantErr     bool
		errContains string
	}{
		{name: "Valid ciphers", ciphers: "ECDHE-RSA-AES256-GCM-SHA384,ECDHE-RSA-AES128-GCM-SHA256", wantErr: false},
		{name: "Empty ciphers", ciphers: "", wantErr: false},
		{name: "Whitespace only", ciphers: "   ", wantErr: true, errContains: "cannot be empty or whitespace"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.Upstream.TLS.Ciphers = tt.ciphers
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateUpstreamTLSEcdhCurves(t *testing.T) {
	tests := []struct {
		name        string
		curves      string
		wantErr     bool
		errContains string
	}{
		{name: "Valid single curve", curves: "X25519", wantErr: false},
		{name: "Valid multiple curves", curves: "X25519,P-256", wantErr: false},
		{name: "Empty curves", curves: "", wantErr: false},
		{name: "Curves with spaces", curves: "X25519, P-256", wantErr: false},
		{name: "Hybrid post-quantum curve", curves: "X25519MLKEM768,SecP256r1MLKEM768,X25519,P-256", wantErr: false},
		{name: "Empty entry", curves: "X25519,,P-256", wantErr: true, errContains: "empty curve name"},
		{name: "Invalid separator character", curves: "X25519;P-256", wantErr: true, errContains: "invalid characters"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.Upstream.TLS.EcdhCurves = tt.curves
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateTLSTrustedCertPath(t *testing.T) {
	cfg := validConfig()
	cfg.Router.Upstream.TLS.DisableSslVerification = false
	cfg.Router.Upstream.TLS.TrustedCertPath = ""
	err := cfg.Validate()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "trusted_cert_path is required when SSL verification is enabled")

	// With path set
	cfg.Router.Upstream.TLS.TrustedCertPath = "/path/to/ca.crt"
	err = cfg.Validate()
	assert.NoError(t, err)
}

func TestConfig_ValidateTimeoutConfig(t *testing.T) {
	tests := []struct {
		name           string
		routeTimeout   uint32
		idleTimeout    uint32
		connectTimeout uint32
		wantErr        bool
		errContains    string
	}{
		{name: "Valid timeouts", routeTimeout: 60000, idleTimeout: 30000, connectTimeout: 5000, wantErr: false},
		{name: "Zero route timeout", routeTimeout: 0, idleTimeout: 30000, connectTimeout: 5000, wantErr: true, errContains: "route_timeout_ms must be positive"},
		{name: "Zero idle timeout", routeTimeout: 60000, idleTimeout: 0, connectTimeout: 5000, wantErr: true, errContains: "route_idle_timeout_ms must be positive"},
		{name: "Zero connect timeout", routeTimeout: 60000, idleTimeout: 30000, connectTimeout: 0, wantErr: true, errContains: "connect_timeout_ms must be positive"},
		{name: "Route exceeds max reasonable", routeTimeout: constants.MaxReasonableTimeoutMs + 1, idleTimeout: 30000, connectTimeout: 5000, wantErr: true, errContains: "exceeds maximum reasonable timeout"},
		{name: "Idle exceeds max reasonable", routeTimeout: 60000, idleTimeout: constants.MaxReasonableTimeoutMs + 1, connectTimeout: 5000, wantErr: true, errContains: "route_idle_timeout_ms"},
		{name: "Connect exceeds max reasonable", routeTimeout: 60000, idleTimeout: 30000, connectTimeout: constants.MaxReasonableTimeoutMs + 1, wantErr: true, errContains: "connect_timeout_ms"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.Upstream.Timeouts.RouteTimeoutMs = tt.routeTimeout
			cfg.Router.Upstream.Timeouts.RouteIdleTimeoutMs = tt.idleTimeout
			cfg.Router.Upstream.Timeouts.ConnectTimeoutMs = tt.connectTimeout
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateHCMTimeouts(t *testing.T) {
	maxConn := time.Duration(constants.MaxReasonableConnectionTimeoutMs) * time.Millisecond
	tests := []struct {
		name        string
		timeouts    HCMTimeouts
		wantErr     bool
		errContains string
	}{
		{
			name:     "Envoy defaults are valid",
			timeouts: HCMTimeouts{RequestTimeout: 0, RequestHeadersTimeout: 0, StreamIdleTimeout: 5 * time.Minute, IdleTimeout: time.Hour},
		},
		{
			name:     "All zero (disabled) is valid",
			timeouts: HCMTimeouts{},
		},
		{
			name:     "Custom positive values are valid",
			timeouts: HCMTimeouts{RequestTimeout: 30 * time.Second, RequestHeadersTimeout: 10 * time.Second, StreamIdleTimeout: time.Minute, IdleTimeout: 2 * time.Hour},
		},
		{
			name:        "Negative request_timeout rejected",
			timeouts:    HCMTimeouts{RequestTimeout: -1 * time.Second},
			wantErr:     true,
			errContains: "router.http_listener.timeouts.request_timeout must not be negative",
		},
		{
			name:        "Negative stream_idle_timeout rejected",
			timeouts:    HCMTimeouts{StreamIdleTimeout: -5 * time.Second},
			wantErr:     true,
			errContains: "router.http_listener.timeouts.stream_idle_timeout must not be negative",
		},
		{
			name:        "idle_timeout exceeding max reasonable rejected",
			timeouts:    HCMTimeouts{IdleTimeout: maxConn + time.Second},
			wantErr:     true,
			errContains: "router.http_listener.timeouts.idle_timeout",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPListener.Timeouts = tt.timeouts
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidatePolicyEngineConfig(t *testing.T) {
	tests := []struct {
		name             string
		mode             string
		host             string
		port             uint32
		timeoutMs        uint32
		messageTimeoutMs uint32
		wantErr          bool
		errContains      string
	}{
		{name: "Valid UDS mode (default)", mode: "uds", timeoutMs: 1000, messageTimeoutMs: 500, wantErr: false},
		{name: "Valid TCP mode", mode: "tcp", host: "localhost", port: 50051, timeoutMs: 1000, messageTimeoutMs: 500, wantErr: false},
		{name: "TCP missing host", mode: "tcp", host: "", port: 50051, timeoutMs: 1000, messageTimeoutMs: 500, wantErr: true, errContains: "host is required"},
		{name: "TCP zero port", mode: "tcp", host: "localhost", port: 0, timeoutMs: 1000, messageTimeoutMs: 500, wantErr: true, errContains: "port is required"},
		{name: "TCP port too high", mode: "tcp", host: "localhost", port: 70000, timeoutMs: 1000, messageTimeoutMs: 500, wantErr: true, errContains: "port must be between"},
		{name: "Zero timeout", mode: "uds", timeoutMs: 0, messageTimeoutMs: 500, wantErr: true, errContains: "timeout_ms must be positive"},
		{name: "Zero message timeout", mode: "uds", timeoutMs: 1000, messageTimeoutMs: 0, wantErr: true, errContains: "message_timeout_ms must be positive"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.PolicyEngine.Mode = tt.mode
			cfg.Router.PolicyEngine.Host = tt.host
			cfg.Router.PolicyEngine.Port = tt.port
			cfg.Router.PolicyEngine.TimeoutMs = tt.timeoutMs
			cfg.Router.PolicyEngine.MessageTimeoutMs = tt.messageTimeoutMs
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidatePolicyEngineTLS(t *testing.T) {
	tests := []struct {
		name        string
		tlsEnabled  bool
		certPath    string
		keyPath     string
		wantErr     bool
		errContains string
	}{
		{name: "TLS disabled", tlsEnabled: false, wantErr: false},
		{name: "TLS enabled no certs", tlsEnabled: true, certPath: "", keyPath: "", wantErr: false},
		{name: "Cert without key", tlsEnabled: true, certPath: "/path/cert.pem", keyPath: "", wantErr: true, errContains: "key_path is required when cert_path is provided"},
		{name: "Key without cert", tlsEnabled: true, certPath: "", keyPath: "/path/key.pem", wantErr: true, errContains: "cert_path is required when key_path is provided"},
		{name: "Both cert and key", tlsEnabled: true, certPath: "/path/cert.pem", keyPath: "/path/key.pem", wantErr: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.PolicyEngine.Mode = "tcp" // TLS only supported in TCP mode
			cfg.Router.PolicyEngine.Host = "localhost"
			cfg.Router.PolicyEngine.Port = 50051
			cfg.Router.PolicyEngine.TimeoutMs = 1000
			cfg.Router.PolicyEngine.MessageTimeoutMs = 500
			cfg.Router.PolicyEngine.TLS.Enabled = tt.tlsEnabled
			cfg.Router.PolicyEngine.TLS.CertPath = tt.certPath
			cfg.Router.PolicyEngine.TLS.KeyPath = tt.keyPath
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidatePolicyEngineMode(t *testing.T) {
	tests := []struct {
		name        string
		mode        string
		host        string
		port        uint32
		tlsEnabled  bool
		wantErr     bool
		errContains string
	}{
		{
			name: "Valid UDS mode (default)",
			mode: "uds",
		},
		{
			name: "Valid UDS mode (empty defaults to uds)",
			mode: "",
		},
		{
			name: "Valid TCP mode",
			mode: "tcp",
			host: "localhost",
			port: 50051,
		},
		{
			name:        "Invalid mode",
			mode:        "invalid",
			wantErr:     true,
			errContains: "mode must be 'uds' or 'tcp'",
		},
		{
			name:        "UDS with TLS enabled",
			mode:        "uds",
			tlsEnabled:  true,
			wantErr:     true,
			errContains: "tls cannot be enabled when using Unix domain socket",
		},
		{
			name:        "TCP mode missing host",
			mode:        "tcp",
			host:        "",
			port:        50051,
			wantErr:     true,
			errContains: "host is required",
		},
		{
			name:        "TCP mode missing port",
			mode:        "tcp",
			host:        "localhost",
			port:        0,
			wantErr:     true,
			errContains: "port is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.PolicyEngine.Mode = tt.mode
			cfg.Router.PolicyEngine.Host = tt.host
			cfg.Router.PolicyEngine.Port = tt.port
			cfg.Router.PolicyEngine.TimeoutMs = 1000
			cfg.Router.PolicyEngine.MessageTimeoutMs = 500
			cfg.Router.PolicyEngine.TLS.Enabled = tt.tlsEnabled
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateVHostsConfig(t *testing.T) {
	tests := []struct {
		name           string
		mainDefault    string
		sandboxDefault string
		mainDomains    []string
		sandboxDomains []string
		wantErr        bool
		errContains    string
	}{
		{name: "Valid defaults", mainDefault: "localhost", sandboxDefault: "sandbox.localhost", wantErr: false},
		{name: "Empty main default", mainDefault: "", sandboxDefault: "sandbox.localhost", wantErr: true, errContains: "vhosts.main.default must be a non-empty"},
		{name: "Whitespace main default", mainDefault: "   ", sandboxDefault: "sandbox.localhost", wantErr: true, errContains: "vhosts.main.default must be a non-empty"},
		{name: "Empty sandbox default", mainDefault: "localhost", sandboxDefault: "", wantErr: true, errContains: "vhosts.sandbox.default must be a non-empty"},
		{name: "Valid with domains", mainDefault: "localhost", sandboxDefault: "sandbox.localhost", mainDomains: []string{"api.example.com"}, wantErr: false},
		{name: "Empty domain in list", mainDefault: "localhost", sandboxDefault: "sandbox.localhost", mainDomains: []string{"api.example.com", ""}, wantErr: true, errContains: "must be a non-empty string"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.VHosts.Main.Default = tt.mainDefault
			cfg.Router.VHosts.Sandbox.Default = tt.sandboxDefault
			cfg.Router.VHosts.Main.Domains = tt.mainDomains
			cfg.Router.VHosts.Sandbox.Domains = tt.sandboxDomains
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateAnalyticsConfig(t *testing.T) {
	tests := []struct {
		name        string
		enabled     bool
		setupConfig func(*Config)
		wantErr     bool
		errContains string
	}{
		{name: "Analytics disabled", enabled: false, wantErr: false},
		{
			name:    "Analytics enabled with valid UDS config (default mode)",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = "uds"
				cfg.Collector.Server.BufferFlushInterval = 1000
				cfg.Collector.Server.BufferSizeBytes = 16384
				cfg.Collector.Server.GRPCRequestTimeout = 5000
			},
			wantErr: false,
		},
		{
			name:    "Analytics enabled with valid TCP config",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = "tcp"
				cfg.Collector.Server.BufferFlushInterval = 1000
				cfg.Collector.Server.BufferSizeBytes = 16384
				cfg.Collector.Server.GRPCRequestTimeout = 5000
			},
			wantErr: false,
		},
		{
			name:    "Analytics enabled with empty mode defaults to UDS",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = ""
				cfg.Collector.Server.BufferFlushInterval = 1000
				cfg.Collector.Server.BufferSizeBytes = 16384
				cfg.Collector.Server.GRPCRequestTimeout = 5000
			},
			wantErr: false,
		},
		{
			name:    "Invalid mode value",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = "invalid"
				cfg.Collector.Server.BufferFlushInterval = 1000
				cfg.Collector.Server.BufferSizeBytes = 16384
				cfg.Collector.Server.GRPCRequestTimeout = 5000
			},
			wantErr:     true,
			errContains: "collector.server.mode must be 'uds' or 'tcp'",
		},
		{
			name:    "Invalid buffer flush interval",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = "uds"
				cfg.Collector.Server.BufferFlushInterval = 0
			},
			wantErr:     true,
			errContains: "invalid gRPC event server configuration",
		},
		{
			// Backward compat: an existing config that already sets a custom port
			// (the deprecated Port override) must keep working, not error.
			name:    "Deprecated port override still accepted (backward compat)",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = "tcp"
				cfg.Collector.Server.Port = 9099
				cfg.Collector.Server.BufferFlushInterval = 1000
				cfg.Collector.Server.BufferSizeBytes = 16384
				cfg.Collector.Server.GRPCRequestTimeout = 5000
			},
			wantErr: false,
		},
		{
			name:    "Deprecated port override out of range still errors",
			enabled: true,
			setupConfig: func(cfg *Config) {
				cfg.Collector.Server.Mode = "tcp"
				cfg.Collector.Server.Port = 70000
				cfg.Collector.Server.BufferFlushInterval = 1000
				cfg.Collector.Server.BufferSizeBytes = 16384
				cfg.Collector.Server.GRPCRequestTimeout = 5000
			},
			wantErr:     true,
			errContains: "collector.server.port must be between 1 and 65535",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			// Analytics is a consumer; enabling it makes the collector implicitly
			// active so these tests exercise the collector transport validation.
			cfg.Analytics.Enabled = tt.enabled
			if tt.setupConfig != nil {
				tt.setupConfig(cfg)
			}
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestConfig_IsCollectorEnabled covers the implicit collector: it is active iff a
// consumer (analytics or traffic logging) is enabled, and off otherwise.
func TestConfig_IsCollectorEnabled(t *testing.T) {
	t.Run("no consumers -> off", func(t *testing.T) {
		cfg := validConfig()
		assert.False(t, cfg.IsCollectorEnabled())
		require.NoError(t, cfg.Validate())
	})

	t.Run("analytics on -> collector on", func(t *testing.T) {
		cfg := validConfig()
		cfg.Analytics.Enabled = true
		cfg.Analytics.EnabledPublishers = []string{}
		assert.True(t, cfg.IsCollectorEnabled())
		require.NoError(t, cfg.Validate())
	})

	t.Run("traffic logging on -> collector on", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		assert.True(t, cfg.IsCollectorEnabled())
		require.NoError(t, cfg.Validate())
	})
}

func TestConfig_ValidateAnalyticsPayloadMigration(t *testing.T) {
	setValidAnalyticsGRPC := func(cfg *Config) {
		cfg.Analytics.Enabled = true // a consumer being on makes the collector implicit
		cfg.Analytics.GRPCEventServerCfg.Mode = "uds"
		cfg.Analytics.GRPCEventServerCfg.BufferFlushInterval = 1000
		cfg.Analytics.GRPCEventServerCfg.BufferSizeBytes = 16384
		cfg.Analytics.GRPCEventServerCfg.GRPCRequestTimeout = 5000
	}

	tests := []struct {
		name             string
		allowPayloads    bool
		sendRequestBody  bool
		sendResponseBody bool
		wantSendReq      bool
		wantSendResp     bool
	}{
		{
			name:             "legacy allow_payloads enables both when new flags false",
			allowPayloads:    true,
			sendRequestBody:  false,
			sendResponseBody: false,
			wantSendReq:      true,
			wantSendResp:     true,
		},
		{
			name:             "new flags win when at least one is true",
			allowPayloads:    true,
			sendRequestBody:  true,
			sendResponseBody: false,
			wantSendReq:      true,
			wantSendResp:     false,
		},
		{
			name:             "no migration when allow_payloads false",
			allowPayloads:    false,
			sendRequestBody:  false,
			sendResponseBody: false,
			wantSendReq:      false,
			wantSendResp:     false,
		},
		{
			name:             "new flags only without legacy",
			allowPayloads:    false,
			sendRequestBody:  true,
			sendResponseBody: false,
			wantSendReq:      true,
			wantSendResp:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			setValidAnalyticsGRPC(cfg)
			cfg.Analytics.AllowPayloads = tt.allowPayloads
			cfg.Analytics.SendRequestBody = tt.sendRequestBody
			cfg.Analytics.SendResponseBody = tt.sendResponseBody

			err := cfg.Validate()
			require.NoError(t, err)
			// Deprecated analytics body aliases now migrate onto the collector.
			assert.Equal(t, tt.wantSendReq, cfg.Collector.RequestBody)
			assert.Equal(t, tt.wantSendResp, cfg.Collector.ResponseBody)
		})
	}
}

// TestConfig_ValidateAnalyticsPayloadMigration_SkippedWhenAnalyticsDisabled guards
// against a stale analytics.allow_payloads left over from a disabled analytics
// setup silently turning on body capture for an unrelated consumer (traffic
// logging) enabled later. The deprecated capture aliases belong to analytics, so
// they must only be honored while analytics itself is enabled.
func TestConfig_ValidateAnalyticsPayloadMigration_SkippedWhenAnalyticsDisabled(t *testing.T) {
	cfg := validConfig()
	cfg.Analytics.Enabled = false
	cfg.TrafficLogging.Enabled = true // an unrelated consumer activates the collector
	cfg.Analytics.AllowPayloads = true

	err := cfg.Validate()
	require.NoError(t, err)
	assert.False(t, cfg.Collector.RequestBody)
	assert.False(t, cfg.Collector.ResponseBody)
}

// TestConfig_ValidateAnalyticsTransportMigration_SkippedWhenAnalyticsDisabled guards
// against a stale analytics.grpc_event_server override left over from a disabled
// analytics setup silently reconfiguring the transport for an unrelated consumer
// (traffic logging) enabled later. The deprecated transport alias belongs to
// analytics, so it must only be honored while analytics itself is enabled.
func TestConfig_ValidateAnalyticsTransportMigration_SkippedWhenAnalyticsDisabled(t *testing.T) {
	cfg := validConfig()
	cfg.Analytics.Enabled = false
	cfg.TrafficLogging.Enabled = true // an unrelated consumer activates the collector
	cfg.Analytics.GRPCEventServerCfg.Mode = "uds"
	cfg.Analytics.GRPCEventServerCfg.BufferFlushInterval = 1000
	cfg.Analytics.GRPCEventServerCfg.BufferSizeBytes = 16384
	cfg.Analytics.GRPCEventServerCfg.GRPCRequestTimeout = 5000

	err := cfg.Validate()
	require.NoError(t, err)
	assert.Equal(t, defaultGRPCEventServerConfig(), cfg.Collector.Server)
}

func TestConfig_ValidateCollectorConfig_IgnorePathPrefixesNormalized(t *testing.T) {
	tests := []struct {
		name  string
		input []string
		want  []string
	}{
		{name: "absent -> nil", input: nil, want: nil},
		{name: "empty slice -> nil", input: []string{}, want: nil},
		{name: "all blank -> nil", input: []string{"", "   "}, want: nil},
		{name: "trims whitespace and drops empties", input: []string{"  /health  ", "", "/metrics"}, want: []string{"/health", "/metrics"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Collector.IgnorePathPrefixes = tt.input

			require.NoError(t, cfg.Validate())
			assert.Equal(t, tt.want, cfg.Collector.IgnorePathPrefixes)
		})
	}
}

func TestConfig_ValidateAuthConfig(t *testing.T) {
	tests := []struct {
		name        string
		idpEnabled  bool
		rolesClaim  string
		roleMapping map[string][]string
		wantErr     bool
		errContains string
	}{
		{name: "IDP disabled", idpEnabled: false, wantErr: false},
		{name: "IDP enabled no role mapping", idpEnabled: true, rolesClaim: "roles", roleMapping: nil, wantErr: false},
		{name: "IDP enabled single wildcard", idpEnabled: true, rolesClaim: "roles", roleMapping: map[string][]string{"admin": {"*"}}, wantErr: false},
		{name: "IDP enabled multiple wildcards", idpEnabled: true, rolesClaim: "roles", roleMapping: map[string][]string{"admin": {"*"}, "user": {"*"}}, wantErr: true, errContains: "multiple wildcard ('*') mappings detected"},
		{name: "IDP enabled empty roles claim fails closed", idpEnabled: true, rolesClaim: "", roleMapping: nil, wantErr: true, errContains: "roles_claim is empty"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Auth.IDP.Enabled = tt.idpEnabled
			cfg.Controller.Auth.IDP.RolesClaim = tt.rolesClaim
			cfg.Controller.Auth.IDP.RoleMapping = tt.roleMapping
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateAPIKeyConfig(t *testing.T) {
	tests := []struct {
		name        string
		keysPerUser int
		algorithm   string
		wantErr     bool
		errContains string
	}{
		{name: "Valid config", keysPerUser: 5, algorithm: constants.HashingAlgorithmSHA256, wantErr: false},
		{name: "Empty algorithm defaults", keysPerUser: 5, algorithm: "", wantErr: false},
		{name: "Invalid algorithm", keysPerUser: 5, algorithm: "md5", wantErr: true, errContains: "api_key.algorithm must be sha256"},
		{name: "Zero keys per user", keysPerUser: 0, algorithm: constants.HashingAlgorithmSHA256, wantErr: true, errContains: "api_keys_per_user_per_api must be a positive integer"},
		{name: "Negative keys per user", keysPerUser: -1, algorithm: constants.HashingAlgorithmSHA256, wantErr: true, errContains: "api_keys_per_user_per_api must be a positive integer"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.APIKey.APIKeysPerUserPerAPI = tt.keysPerUser
			cfg.APIKey.Algorithm = tt.algorithm
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateHTTPListenerConfig(t *testing.T) {
	tests := []struct {
		name                       string
		serverHeaderTransformation string
		wantErr                    bool
		errContains                string
	}{
		{name: "Valid OVERWRITE", serverHeaderTransformation: commonconstants.OVERWRITE, wantErr: false},
		{name: "Valid APPEND_IF_ABSENT", serverHeaderTransformation: commonconstants.APPEND_IF_ABSENT, wantErr: false},
		{name: "Valid PASS_THROUGH", serverHeaderTransformation: commonconstants.PASS_THROUGH, wantErr: false},
		{name: "Empty defaults to OVERWRITE", serverHeaderTransformation: "", wantErr: false},
		{name: "Invalid transformation", serverHeaderTransformation: "INVALID", wantErr: true, errContains: "server_header_transformation must be one of"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPListener.ServerHeaderTransformation = tt.serverHeaderTransformation
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateHTTPListenerConfig_BufferLimit(t *testing.T) {
	tests := []struct {
		name               string
		bufferLimitBytes   uint32
		wantErr            bool
		errContains        string
		expectedAfterValid uint32
	}{
		{name: "Unset defaults to 1 MiB", bufferLimitBytes: 0, wantErr: false, expectedAfterValid: 1048576},
		{name: "Valid custom value", bufferLimitBytes: 2097152, wantErr: false, expectedAfterValid: 2097152},
		{name: "Exceeds max reasonable value", bufferLimitBytes: constants.MaxReasonableBufferLimitBytes + 1, wantErr: true, errContains: "per_connection_buffer_limit_bytes must not exceed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPListener.PerConnectionBufferLimitBytes = tt.bufferLimitBytes
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedAfterValid, cfg.Router.HTTPListener.PerConnectionBufferLimitBytes)
			}
		})
	}
}

func TestConfig_HelperMethods(t *testing.T) {
	t.Run("IsAccessLogsEnabled", func(t *testing.T) {
		cfg := validConfig()
		cfg.Router.AccessLogs.Enabled = true
		assert.True(t, cfg.IsAccessLogsEnabled())

		cfg.Router.AccessLogs.Enabled = false
		assert.False(t, cfg.IsAccessLogsEnabled())
	})
}

func TestValidateDomains(t *testing.T) {
	tests := []struct {
		name    string
		domains []string
		wantErr bool
	}{
		{name: "nil domains", domains: nil, wantErr: false},
		{name: "valid domains", domains: []string{"api.example.com", "*.example.com"}, wantErr: false},
		{name: "empty domain", domains: []string{"api.example.com", ""}, wantErr: true},
		{name: "whitespace domain", domains: []string{"   "}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDomains("test.field", tt.domains)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateDownstreamTLSConfig(t *testing.T) {
	tests := []struct {
		name        string
		certPath    string
		keyPath     string
		minVersion  string
		maxVersion  string
		wantErr     bool
		errContains string
	}{
		{
			name:       "Valid config",
			certPath:   "/path/to/cert.pem",
			keyPath:    "/path/to/key.pem",
			minVersion: constants.TLSVersion12,
			maxVersion: constants.TLSVersion13,
			wantErr:    false,
		},
		{
			name:        "Missing cert path",
			certPath:    "",
			keyPath:     "/path/to/key.pem",
			minVersion:  constants.TLSVersion12,
			maxVersion:  constants.TLSVersion13,
			wantErr:     true,
			errContains: "cert_path is required",
		},
		{
			name:        "Missing key path",
			certPath:    "/path/to/cert.pem",
			keyPath:     "",
			minVersion:  constants.TLSVersion12,
			maxVersion:  constants.TLSVersion13,
			wantErr:     true,
			errContains: "key_path is required",
		},
		{
			name:        "Invalid min version",
			certPath:    "/path/to/cert.pem",
			keyPath:     "/path/to/key.pem",
			minVersion:  "invalid",
			maxVersion:  constants.TLSVersion13,
			wantErr:     true,
			errContains: "minimum_protocol_version must be one of",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPSEnabled = true
			cfg.Router.HTTPSPort = 8443
			cfg.Router.DownstreamTLS.CertPath = tt.certPath
			cfg.Router.DownstreamTLS.KeyPath = tt.keyPath
			cfg.Router.DownstreamTLS.MinimumProtocolVersion = tt.minVersion
			cfg.Router.DownstreamTLS.MaximumProtocolVersion = tt.maxVersion
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_ValidateDownstreamTLSEcdhCurves(t *testing.T) {
	tests := []struct {
		name        string
		curves      string
		wantErr     bool
		errContains string
	}{
		{name: "Valid single curve", curves: "P-256", wantErr: false},
		{name: "Valid multiple curves", curves: "X25519,P-256,P-384,P-521", wantErr: false},
		{name: "Empty curves", curves: "", wantErr: false},
		{name: "Hybrid post-quantum curve", curves: "X25519MLKEM768,X25519,P-256", wantErr: false},
		{name: "Empty entry", curves: ",X25519", wantErr: true, errContains: "empty curve name"},
		{name: "Invalid separator character", curves: "X25519|P-256", wantErr: true, errContains: "invalid characters"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPSEnabled = true
			cfg.Router.HTTPSPort = 8443
			cfg.Router.DownstreamTLS.CertPath = "/path/to/cert.pem"
			cfg.Router.DownstreamTLS.KeyPath = "/path/to/key.pem"
			cfg.Router.DownstreamTLS.MinimumProtocolVersion = constants.TLSVersion12
			cfg.Router.DownstreamTLS.MaximumProtocolVersion = constants.TLSVersion13
			cfg.Router.DownstreamTLS.EcdhCurves = tt.curves
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_Validate_CompleteValidConfig(t *testing.T) {
	cfg := validConfig()
	err := cfg.Validate()
	assert.NoError(t, err, "A complete valid configuration should pass validation")
}

func TestDefaultConfig(t *testing.T) {
	cfg := defaultConfig()
	assert.NotNil(t, cfg)
	assert.Equal(t, "sqlite", cfg.Controller.Storage.Type)
	assert.Equal(t, "info", cfg.Controller.Logging.Level)
	assert.False(t, cfg.Controller.Server.SkipInvalidDeploymentsOnStartup)
	assert.Equal(t, uint32(5000), cfg.Router.Upstream.Timeouts.ConnectTimeoutMs, "default router.upstream.timeouts.connect_timeout_ms should be 5s (5000 ms)")

	// HCM timeout defaults must match Envoy's documented defaults.
	hcm := cfg.Router.HTTPListener.Timeouts
	assert.Equal(t, time.Duration(0), hcm.RequestTimeout, "default request_timeout should be 0s (disabled)")
	assert.Equal(t, time.Duration(0), hcm.RequestHeadersTimeout, "default request_headers_timeout should be 0s (disabled)")
	assert.Equal(t, 5*time.Minute, hcm.StreamIdleTimeout, "default stream_idle_timeout should be 5m")
	assert.Equal(t, time.Hour, hcm.IdleTimeout, "default idle_timeout should be 1h")

	// TLS 1.2-1.3 must be available by default on both upstream and downstream.
	// ECDH curves default to classical only (X25519, P-256): prepending a hybrid
	// post-quantum group is an explicit per-deployment opt-in (see the EcdhCurves
	// field doc), not a default, because an already-running Envoy instance that
	// doesn't recognize the curve name would NACK the xDS update rather than
	// picking up the change.
	assert.Equal(t, "TLS1_2", cfg.Router.DownstreamTLS.MinimumProtocolVersion)
	assert.Equal(t, "TLS1_3", cfg.Router.DownstreamTLS.MaximumProtocolVersion)
	assert.Equal(t, "X25519,P-256", cfg.Router.DownstreamTLS.EcdhCurves)
	assert.Equal(t, "TLS1_2", cfg.Router.Upstream.TLS.MinimumProtocolVersion)
	assert.Equal(t, "TLS1_3", cfg.Router.Upstream.TLS.MaximumProtocolVersion)
	assert.Equal(t, "X25519,P-256", cfg.Router.Upstream.TLS.EcdhCurves)

	// Unlike the Envoy-facing router TLS above, Server.TLS, Server.XDSTLS, and
	// PolicyServer.TLS are served directly by this process's own Go crypto/tls
	// (1.23+ implements X25519MLKEM768 natively), so they default to the hybrid
	// PQC group first with classical fallbacks after, rather than classical-only.
	assert.Equal(t, "X25519MLKEM768,X25519,P-256", cfg.Controller.Server.TLS.EcdhCurves)
	assert.Equal(t, "X25519MLKEM768,X25519,P-256", cfg.Controller.Server.XDSTLS.EcdhCurves)
	assert.Equal(t, "X25519MLKEM768,X25519,P-256", cfg.Controller.PolicyServer.TLS.EcdhCurves)
}

func TestLoadConfig_HCMTimeouts(t *testing.T) {
	t.Run("explicit values parse from toml", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		toml := `
[router.http_listener.timeouts]
request_timeout = "30s"
request_headers_timeout = "10s"
stream_idle_timeout = "2m"
idle_timeout = "30m"
`
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		hcm := cfg.Router.HTTPListener.Timeouts
		assert.Equal(t, 30*time.Second, hcm.RequestTimeout)
		assert.Equal(t, 10*time.Second, hcm.RequestHeadersTimeout)
		assert.Equal(t, 2*time.Minute, hcm.StreamIdleTimeout)
		assert.Equal(t, 30*time.Minute, hcm.IdleTimeout)
	})

	t.Run("omitted section falls back to Envoy defaults", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		hcm := cfg.Router.HTTPListener.Timeouts
		assert.Equal(t, time.Duration(0), hcm.RequestTimeout)
		assert.Equal(t, time.Duration(0), hcm.RequestHeadersTimeout)
		assert.Equal(t, 5*time.Minute, hcm.StreamIdleTimeout)
		assert.Equal(t, time.Hour, hcm.IdleTimeout)
	})
}

func TestDefaultConfig_HealthDefaults(t *testing.T) {
	h := defaultConfig().Controller.Health
	assert.Equal(t, 3*time.Second, h.CacheTTL)
	assert.Empty(t, h.AllowedClients)
	assert.Equal(t, HealthDatabaseConfig{
		CheckTimeout:   2 * time.Second,
		StartupWait:    5 * time.Minute,
		FailureWindow:  30 * time.Second,
		FailureRatio:   0.5,
		MinAttempts:    5,
		IdlePeriod:     10 * time.Second,
		PoolSaturation: 0.9,
		PoolWaitLimit:  5 * time.Second,
	}, h.Database)
	assert.Empty(t, defaultConfig().Router.Health.AllowedClients)
}

func TestLoadConfig_Health(t *testing.T) {
	t.Run("explicit values parse from toml", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		toml := `
[controller.health]
cache_ttl = "7s"

[controller.health.database]
check_timeout = "1500ms"
startup_wait = "90s"
failure_window = "1m"
failure_ratio = 0.25
min_attempts = 10
idle_period = "20s"
pool_saturation = 0.75
pool_wait_limit = "8s"
`
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		h := cfg.Controller.Health
		assert.Equal(t, 7*time.Second, h.CacheTTL)
		assert.Equal(t, HealthDatabaseConfig{
			CheckTimeout:   1500 * time.Millisecond,
			StartupWait:    90 * time.Second,
			FailureWindow:  time.Minute,
			FailureRatio:   0.25,
			MinAttempts:    10,
			IdlePeriod:     20 * time.Second,
			PoolSaturation: 0.75,
			PoolWaitLimit:  8 * time.Second,
		}, h.Database)
	})

	t.Run("partial database table keeps the other defaults", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(`
[controller.health.database]
idle_period = "5s"
`), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		want := defaultConfig().Controller.Health
		want.Database.IdlePeriod = 5 * time.Second
		assert.Equal(t, want, cfg.Controller.Health)
	})

	t.Run("omitted section falls back to defaults", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.Equal(t, defaultConfig().Controller.Health, cfg.Controller.Health)
	})
}

func TestConfig_ValidateHealthConfig(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(h *HealthConfig)
		errContains string
	}{
		{name: "Defaults are valid", mutate: func(h *HealthConfig) {}},
		{name: "Zero cache_ttl", mutate: func(h *HealthConfig) { h.CacheTTL = 0 }, errContains: "controller.health.cache_ttl must be > 0"},
		{name: "Zero check_timeout", mutate: func(h *HealthConfig) { h.Database.CheckTimeout = 0 }, errContains: "controller.health.database.check_timeout must be > 0, got: 0s"},
		{name: "Negative check_timeout", mutate: func(h *HealthConfig) { h.Database.CheckTimeout = -time.Second }, errContains: "controller.health.database.check_timeout must be > 0"},
		{name: "Zero startup_wait", mutate: func(h *HealthConfig) { h.Database.StartupWait = 0 }, errContains: "controller.health.database.startup_wait must be > 0"},
		{name: "Negative startup_wait", mutate: func(h *HealthConfig) { h.Database.StartupWait = -time.Minute }, errContains: "controller.health.database.startup_wait must be > 0"},
		{name: "Zero failure_window", mutate: func(h *HealthConfig) { h.Database.FailureWindow = 0 }, errContains: "controller.health.database.failure_window must be > 0"},
		{name: "Zero idle_period", mutate: func(h *HealthConfig) { h.Database.IdlePeriod = 0 }, errContains: "controller.health.database.idle_period must be > 0"},
		{name: "Negative pool_wait_limit", mutate: func(h *HealthConfig) { h.Database.PoolWaitLimit = -time.Second }, errContains: "controller.health.database.pool_wait_limit must be > 0"},
		{name: "Zero failure_ratio", mutate: func(h *HealthConfig) { h.Database.FailureRatio = 0 }, errContains: "controller.health.database.failure_ratio must be > 0 and <= 1, got: 0"},
		{name: "failure_ratio above one", mutate: func(h *HealthConfig) { h.Database.FailureRatio = 1.5 }, errContains: "controller.health.database.failure_ratio must be > 0 and <= 1, got: 1.5"},
		{name: "failure_ratio of one", mutate: func(h *HealthConfig) { h.Database.FailureRatio = 1 }},
		{name: "Negative pool_saturation", mutate: func(h *HealthConfig) { h.Database.PoolSaturation = -0.1 }, errContains: "controller.health.database.pool_saturation must be > 0 and <= 1"},
		{name: "pool_saturation above one", mutate: func(h *HealthConfig) { h.Database.PoolSaturation = 1.01 }, errContains: "controller.health.database.pool_saturation must be > 0 and <= 1"},
		{name: "NaN failure_ratio", mutate: func(h *HealthConfig) { h.Database.FailureRatio = math.NaN() }, errContains: "controller.health.database.failure_ratio must be > 0 and <= 1, got: NaN"},
		{name: "NaN pool_saturation", mutate: func(h *HealthConfig) { h.Database.PoolSaturation = math.NaN() }, errContains: "controller.health.database.pool_saturation must be > 0 and <= 1, got: NaN"},
		{name: "failure_window of an hour", mutate: func(h *HealthConfig) { h.Database.FailureWindow = time.Hour }},
		{name: "failure_window longer than an hour", mutate: func(h *HealthConfig) { h.Database.FailureWindow = 8760 * time.Hour }, errContains: "controller.health.database.failure_window must be <= 1h0m0s, got: 8760h0m0s"},
		{name: "Zero min_attempts", mutate: func(h *HealthConfig) { h.Database.MinAttempts = 0 }, errContains: "controller.health.database.min_attempts must be >= 1, got: 0"},
		{name: "min_attempts of one", mutate: func(h *HealthConfig) { h.Database.MinAttempts = 1 }},
		{
			name:        "failure_window shorter than cache_ttl",
			mutate:      func(h *HealthConfig) { h.Database.FailureWindow = 2 * time.Second; h.Database.IdlePeriod = time.Second },
			errContains: "controller.health.database.failure_window must be >= controller.health.cache_ttl (3s), got: 2s",
		},
		{name: "failure_window equal to cache_ttl", mutate: func(h *HealthConfig) {
			h.Database.FailureWindow = 3 * time.Second
			h.Database.IdlePeriod = 3 * time.Second
		}},
		{
			name:        "idle_period longer than failure_window",
			mutate:      func(h *HealthConfig) { h.Database.IdlePeriod = 31 * time.Second },
			errContains: "controller.health.database.idle_period must be <= controller.health.database.failure_window (30s), got: 31s",
		},
		{name: "allowed_clients ranges", mutate: func(h *HealthConfig) { h.AllowedClients = ClientList{"10.0.0.0/8", "::1"} }},
		{name: "allowed_clients wildcard", mutate: func(h *HealthConfig) { h.AllowedClients = ClientList{"*"} }},
		{
			name:        "allowed_clients wildcard with others",
			mutate:      func(h *HealthConfig) { h.AllowedClients = ClientList{"*", "10.0.0.0/8"} },
			errContains: `controller.health.allowed_clients: "*" cannot be combined with other entries`,
		},
		{
			name:        "allowed_clients invalid entry",
			mutate:      func(h *HealthConfig) { h.AllowedClients = ClientList{"127.0.0.1", "gateway.local"} },
			errContains: "controller.health.allowed_clients[1] is not a valid IP address or CIDR range",
		},
		{name: "check_timeout at default probe timeout", mutate: func(h *HealthConfig) { h.Database.CheckTimeout = 5 * time.Second }},
		{name: "check_timeout above default probe timeout", mutate: func(h *HealthConfig) { h.Database.CheckTimeout = 8 * time.Second }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(&cfg.Controller.Health)
			err := cfg.Validate()
			if tt.errContains != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestLoadConfig_HealthKeyLayout(t *testing.T) {
	load := func(t *testing.T, toml string) (*Config, error) {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))
		return LoadConfig(configPath)
	}

	tests := []struct {
		name    string
		toml    string
		wantErr string
	}{
		{
			name:    "check_timeout in the health table",
			toml:    "[controller.health]\ncheck_timeout = \"2s\"\n",
			wantErr: `controller.health: unknown key "check_timeout"`,
		},
		{
			name:    "startup_wait in the health table",
			toml:    "[controller.health]\nstartup_wait = \"5m\"\n",
			wantErr: `controller.health: unknown key "startup_wait"`,
		},
		{
			name:    "moved key set from the environment",
			toml:    "[controller.health]\nstartup_wait = '{{ env \"APIP_GW_CONTROLLER_HEALTH_STARTUP_WAIT\" \"5m\" }}'\n",
			wantErr: `controller.health: unknown key "startup_wait"`,
		},
		{
			name:    "misspelled key in the database table",
			toml:    "[controller.health.database]\nfaliure_ratio = 0.5\n",
			wantErr: `controller.health.database: unknown key "faliure_ratio"`,
		},
		{
			name:    "nested table in the database table",
			toml:    "[controller.health.database.pool]\nlimit = 3\n",
			wantErr: `controller.health.database: unknown key "pool"`,
		},
		{
			name:    "misspelled allowed_clients in the controller health table",
			toml:    "[controller.health]\nallowed_client = \"10.0.0.0/8\"\n",
			wantErr: `controller.health: unknown key "allowed_client"`,
		},
		{
			name:    "misspelled allowed_clients in the router health table",
			toml:    "[router.health]\nallowed_client = \"10.0.0.0/8\"\n",
			wantErr: `router.health: unknown key "allowed_client"`,
		},
		{
			name:    "router health set to a value",
			toml:    "[router]\nhealth = \"on\"\n",
			wantErr: "router.health must be a table",
		},
		{
			name: "every known key in the controller and router health tables",
			toml: `
[controller.health]
cache_ttl = "3s"
allowed_clients = "10.0.0.0/8"

[router.health]
allowed_clients = "10.0.0.0/8"
`,
		},
		{
			name:    "database set to a value",
			toml:    "[controller.health]\ndatabase = \"postgres\"\n",
			wantErr: "controller.health.database must be a table",
		},
		{
			name: "every known key in the database table",
			toml: `
[controller.health.database]
check_timeout = "2s"
startup_wait = "5m"
failure_window = "30s"
failure_ratio = 0.5
min_attempts = 5
idle_period = "10s"
pool_saturation = 0.9
pool_wait_limit = "5s"
`,
		},
		{
			name: "other components' health keys are not inspected",
			toml: `
[policy_engine.health]
check_timeout = "2s"
xds_grace = "5m"

[policy_engine.health.python_executor]
check_timeout = "2s"
unknown = true

[policy_engine.health.xds_connection]
grace = "5m"
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := load(t, tt.toml)
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err.Error())
		})
	}
}

func TestConfig_ValidateRouterHealthConfig(t *testing.T) {
	tests := []struct {
		name    string
		clients ClientList
		wantErr string
	}{
		{name: "default", clients: nil},
		{name: "ranges", clients: ClientList{"127.0.0.1", "fc00::/7"}},
		{name: "wildcard", clients: ClientList{"*"}},
		{name: "wildcard with others", clients: ClientList{"::1", "*"},
			wantErr: `router.health.allowed_clients: "*" cannot be combined with other entries`},
		{name: "invalid entry", clients: ClientList{"10.0.0.0/40"},
			wantErr: "router.health.allowed_clients[0] is not a valid IP address or CIDR range"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.Health.AllowedClients = tt.clients
			err := cfg.Validate()
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestLoadConfig_HealthAllowedClients(t *testing.T) {
	load := func(t *testing.T, toml string) *Config {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))
		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		return cfg
	}

	t.Run("toml arrays", func(t *testing.T) {
		cfg := load(t, `
[controller.health]
allowed_clients = ["127.0.0.1", "::1", "10.0.0.0/8"]

[router.health]
allowed_clients = ["*"]
`)
		assert.Equal(t, ClientList{"127.0.0.1", "::1", "10.0.0.0/8"}, cfg.Controller.Health.AllowedClients)
		assert.Equal(t, ClientList{"*"}, cfg.Router.Health.AllowedClients)
	})

	t.Run("comma-separated strings", func(t *testing.T) {
		cfg := load(t, `
[controller.health]
allowed_clients = "127.0.0.1, ::1,10.0.0.0/8"

[router.health]
allowed_clients = "192.168.0.0/16"
`)
		assert.Equal(t, ClientList{"127.0.0.1", "::1", "10.0.0.0/8"}, cfg.Controller.Health.AllowedClients)
		assert.Equal(t, ClientList{"192.168.0.0/16"}, cfg.Router.Health.AllowedClients)
	})

	t.Run("env tokens", func(t *testing.T) {
		toml := `
[controller.health]
allowed_clients = '{{ env "APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS" "127.0.0.1,::1" }}'

[router.health]
allowed_clients = '{{ env "APIP_GW_ROUTER_HEALTH_ALLOWED_CLIENTS" "127.0.0.1,::1" }}'
`
		cfg := load(t, toml)
		assert.Equal(t, ClientList{"127.0.0.1", "::1"}, cfg.Controller.Health.AllowedClients)
		assert.Equal(t, ClientList{"127.0.0.1", "::1"}, cfg.Router.Health.AllowedClients)

		t.Setenv("APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS", "10.0.0.0/8,172.16.0.0/12")
		t.Setenv("APIP_GW_ROUTER_HEALTH_ALLOWED_CLIENTS", "*")
		cfg = load(t, toml)
		assert.Equal(t, ClientList{"10.0.0.0/8", "172.16.0.0/12"}, cfg.Controller.Health.AllowedClients)
		assert.Equal(t, ClientList{"*"}, cfg.Router.Health.AllowedClients)
	})

	t.Run("empty string means the default", func(t *testing.T) {
		cfg := load(t, `
[controller.health]
allowed_clients = ""
`)
		assert.Empty(t, cfg.Controller.Health.AllowedClients)
	})

	t.Run("invalid entry fails loading", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(`
[router.health]
allowed_clients = "127.0.0.1,not-an-ip"
`), 0o644))
		_, err := LoadConfig(configPath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "router.health.allowed_clients[1] is not a valid IP address or CIDR range")
	})

	t.Run("other list keys still decode a plain string as one entry", func(t *testing.T) {
		cfg := load(t, `
[controller.admin_server]
allowed_ips = "127.0.0.1,10.0.0.1"
`)
		assert.Equal(t, []string{"127.0.0.1,10.0.0.1"}, cfg.Controller.AdminServer.AllowedIPs)
	})
}

func TestStringToClientListHook(t *testing.T) {
	strType := reflect.TypeOf("")
	sliceType := reflect.TypeOf([]string(nil))

	got, err := stringToClientListHook(strType, clientListType, " a , ,b,")
	require.NoError(t, err)
	assert.Equal(t, ClientList{"a", "b"}, got)

	got, err = stringToClientListHook(strType, sliceType, "a,b")
	require.NoError(t, err)
	assert.Equal(t, "a,b", got, "a plain []string target is left to the default decoding")

	in := []any{"a", "b"}
	got, err = stringToClientListHook(reflect.TypeOf(in), clientListType, in)
	require.NoError(t, err)
	assert.Equal(t, in, got, "an array is left to the default decoding")
}

func TestLoadConfig_TracingResourceAttributes(t *testing.T) {
	t.Run("inline table parses into a string map", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		// Matches the inline-table form the Helm chart renders, including the
		// dotted keys that have to stay quoted so TOML doesn't read them as
		// nested tables.
		toml := `
[tracing]
enabled = true
resource_attributes = {"deployment.environment" = "prod", "service.namespace" = "api-gw" }
`
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			"deployment.environment": "prod",
			"service.namespace":      "api-gw",
		}, cfg.TracingConfig.ResourceAttributes)
	})

	t.Run("omitted attributes leave the map empty", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte("[tracing]\nenabled = true\n"), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.Empty(t, cfg.TracingConfig.ResourceAttributes)
	})
}

func TestDefaultConfig_PathNormalizationEnabledByDefault(t *testing.T) {
	cfg := defaultConfig()
	assert.False(t, cfg.Router.HTTPListener.DisablePathNormalization, "path normalization must be enabled by default")
}

func TestLoadConfig_PathNormalization(t *testing.T) {
	t.Run("omitted section defaults to enabled", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.False(t, cfg.Router.HTTPListener.DisablePathNormalization)
	})

	t.Run("explicit opt-out parses from toml", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		toml := `
[router.http_listener]
disable_path_normalization = true
`
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.True(t, cfg.Router.HTTPListener.DisablePathNormalization)
	})
}

func TestDefaultConfig_ReturnRequestIDInResponseEnabledByDefault(t *testing.T) {
	cfg := defaultConfig()
	assert.True(t, cfg.Router.HTTPListener.ReturnRequestIDInResponse,
		"x-request-id must be returned in responses by default")
}

func TestLoadConfig_ReturnRequestIDInResponse(t *testing.T) {
	t.Run("omitted section defaults to enabled", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.True(t, cfg.Router.HTTPListener.ReturnRequestIDInResponse)
	})

	t.Run("explicit opt-out parses from toml", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		toml := `
[router.http_listener]
return_request_id_in_response = false
`
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.False(t, cfg.Router.HTTPListener.ReturnRequestIDInResponse)
	})
}

func TestDefaultConfig_PathWithEscapedSlashesActionKeepUnchangedByDefault(t *testing.T) {
	cfg := defaultConfig()
	assert.Equal(t, commonconstants.KEEP_UNCHANGED, cfg.Router.HTTPListener.PathWithEscapedSlashesAction,
		"escaped-slash paths must be left unchanged by default")
}

func TestDefaultConfig_PathCaseVariantsRefusedByDefault(t *testing.T) {
	cfg := defaultConfig()
	assert.False(t, cfg.Router.HTTPListener.AllowPathCaseVariants)
}

func TestLoadConfig_PathWithEscapedSlashesAction(t *testing.T) {
	t.Run("omitted section defaults to keep unchanged", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(""), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.Equal(t, commonconstants.KEEP_UNCHANGED, cfg.Router.HTTPListener.PathWithEscapedSlashesAction)
	})

	t.Run("explicit override parses from toml", func(t *testing.T) {
		tmpDir := t.TempDir()
		configPath := filepath.Join(tmpDir, "config.toml")
		toml := `
[router.http_listener]
path_with_escaped_slashes_action = "UNESCAPE_AND_FORWARD"
`
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))

		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		assert.Equal(t, commonconstants.UNESCAPE_AND_FORWARD, cfg.Router.HTTPListener.PathWithEscapedSlashesAction)
	})
}

func TestConfig_ValidateHTTPListenerConfig_PathWithEscapedSlashesAction(t *testing.T) {
	tests := []struct {
		name        string
		action      string
		wantErr     bool
		errContains string
	}{
		{name: "Valid REJECT_REQUEST", action: commonconstants.REJECT_REQUEST, wantErr: false},
		{name: "Valid KEEP_UNCHANGED", action: commonconstants.KEEP_UNCHANGED, wantErr: false},
		{name: "Valid UNESCAPE_AND_REDIRECT", action: commonconstants.UNESCAPE_AND_REDIRECT, wantErr: false},
		{name: "Valid UNESCAPE_AND_FORWARD", action: commonconstants.UNESCAPE_AND_FORWARD, wantErr: false},
		{name: "Empty defaults to KEEP_UNCHANGED", action: "", wantErr: false},
		{name: "Invalid action", action: "INVALID", wantErr: true, errContains: "path_with_escaped_slashes_action must be one of"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Router.HTTPListener.PathWithEscapedSlashesAction = tt.action
			err := cfg.Validate()
			if tt.wantErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestConfig_CaseInsensitiveAlgorithm(t *testing.T) {
	cfg := validConfig()
	cfg.APIKey.Algorithm = strings.ToUpper(constants.HashingAlgorithmSHA256)
	err := cfg.Validate()
	assert.NoError(t, err, "Algorithm validation should be case insensitive")
}

func TestTextAccessLogStartsWithComponentTag(t *testing.T) {
	// A deployer-supplied text_format replaces the default outright, so the router's
	// component tag can go missing with nothing else to catch it.
	tests := []struct {
		name       string
		textFormat string
		want       bool
	}{
		{"shipped default", defaultConfig().Router.AccessLogs.TextFormat, true},
		{"custom format keeping the tag", "[rtr] %RESPONSE_CODE%\n", true},
		{"custom format dropping the tag", "[%START_TIME%] %RESPONSE_CODE%\n", false},
		{"empty", "", false},
		{"tag without its trailing space is not a match", "[rtr]%RESPONSE_CODE%\n", false},
		// Present but not leading: attribution anchors on the tag at column 0, so a
		// line reading "[2026-...] [rtr] 200" is not greppable by component.
		{"tag appearing mid-format does not count", "[%START_TIME%] [rtr] %RESPONSE_CODE%\n", false},
		{"leading space before the tag does not count", " [rtr] %RESPONSE_CODE%\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, textAccessLogStartsWithComponentTag(tt.textFormat))
		})
	}
}

func TestValidate_CustomTextAccessLogWithoutTagIsNotFatal(t *testing.T) {
	// Dropping the tag is a log-formatting choice, not a misconfiguration: it must
	// warn, never refuse to start.
	cfg := defaultConfig()
	cfg.Router.AccessLogs.Enabled = true
	cfg.Router.AccessLogs.Format = "text"
	cfg.Router.AccessLogs.TextFormat = "[%START_TIME%] %RESPONSE_CODE%\n"

	assert.False(t, textAccessLogStartsWithComponentTag(cfg.Router.AccessLogs.TextFormat))
	assert.NoError(t, cfg.Validate())
}

func TestConfig_Validate_EmptyClientCertificateHeaderNameBecomesDefault(t *testing.T) {
	cfg := validConfig()
	cfg.Router.DownstreamTLS.ClientCertificateHeader.Name = ""
	require.NoError(t, cfg.Validate())
	assert.Equal(t, DefaultClientCertificateHeaderName, cfg.Router.DownstreamTLS.ClientCertificateHeader.Name)
}

func TestConfig_Validate_MaxCertificateUploadBytes(t *testing.T) {
	tests := []struct {
		name    string
		value   int64
		wantErr string
	}{
		{name: "default is accepted", value: 1 << 20},
		{name: "zero is rejected", value: 0, wantErr: "server.max_certificate_upload_bytes must be positive, got: 0"},
		{name: "negative is rejected", value: -1, wantErr: "server.max_certificate_upload_bytes must be positive, got: -1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.Controller.Server.MaxCertificateUploadBytes = tt.value
			err := cfg.Validate()
			if tt.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestLoadConfig_MtlsRequiresDedicatedHostname(t *testing.T) {
	load := func(t *testing.T, toml string) *Config {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))
		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		return cfg
	}

	t.Run("defaults to false", func(t *testing.T) {
		assert.False(t, load(t, "").Router.DownstreamTLS.MtlsRequiresDedicatedHostname)
	})
	t.Run("parses true from toml", func(t *testing.T) {
		cfg := load(t, "[router.downstream_tls]\nmtls_requires_dedicated_hostname = true\n")
		assert.True(t, cfg.Router.DownstreamTLS.MtlsRequiresDedicatedHostname)
	})
}

func TestLoadConfig_ClientCertificateRequest(t *testing.T) {
	load := func(t *testing.T, toml string) (*Config, error) {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))
		return LoadConfig(configPath)
	}

	t.Run("defaults to mtls_hostnames", func(t *testing.T) {
		cfg, err := load(t, "")
		require.NoError(t, err)
		assert.Equal(t, ClientCertificateRequestMtlsHostnames, cfg.Router.DownstreamTLS.ClientCertificateRequest)
		assert.False(t, cfg.Router.DownstreamTLS.AsksAllConnections())
	})
	for _, value := range []string{ClientCertificateRequestMtlsHostnames, ClientCertificateRequestAllConnections} {
		t.Run("parses "+value, func(t *testing.T) {
			cfg, err := load(t, "[router.downstream_tls]\nclient_certificate_request = \""+value+"\"\n")
			require.NoError(t, err)
			assert.Equal(t, value, cfg.Router.DownstreamTLS.ClientCertificateRequest)
			assert.Equal(t, value == ClientCertificateRequestAllConnections, cfg.Router.DownstreamTLS.AsksAllConnections())
		})
	}
	for _, value := range []string{"sni", "", "ALL_CONNECTIONS"} {
		t.Run("refuses "+strconv.Quote(value), func(t *testing.T) {
			_, err := load(t, "[router.downstream_tls]\nclient_certificate_request = \""+value+"\"\n")
			require.Error(t, err)
			assert.Equal(t, "invalid configuration: router.downstream_tls.client_certificate_request must be one of: "+
				"mtls_hostnames, all_connections, got: "+value, err.Error())
		})
	}
}

func TestLoadConfig_SigningJWKSEndpointEnabled(t *testing.T) {
	load := func(t *testing.T, toml string) *Config {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(toml), 0o644))
		cfg, err := LoadConfig(configPath)
		require.NoError(t, err)
		return cfg
	}

	t.Run("enabled by default", func(t *testing.T) {
		assert.True(t, load(t, "").Signing.JWKSEndpointEnabled)
	})
	t.Run("disabled explicitly", func(t *testing.T) {
		assert.False(t, load(t, "[signing]\njwks_endpoint_enabled = false\n").Signing.JWKSEndpointEnabled)
	})
	t.Run("enabled explicitly", func(t *testing.T) {
		assert.True(t, load(t, "[signing]\njwks_endpoint_enabled = true\n").Signing.JWKSEndpointEnabled)
	})
	// The policy engine owns the rest of [signing]; the controller must load a
	// config.toml that carries it.
	t.Run("keys for the policy engine are tolerated", func(t *testing.T) {
		cfg := load(t, `
[signing]
jwks_cache_max_age = "10m"

[[signing.keys]]
path = "/secrets/gateway-runtime/signing/k.pem"
active = true
`)
		assert.True(t, cfg.Signing.JWKSEndpointEnabled)
	})
}

// shippedControllerHealthExample returns the [controller.health] and
// [controller.health.database] tables of the shipped config template with their commented
// lines uncommented, as an operator would enable them.
func shippedControllerHealthExample(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "config-template.toml"))
	require.NoError(t, err)
	var out []string
	for _, header := range []string{"[controller.health]", "[controller.health.database]"} {
		var lines []string
		inBlock := false
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimPrefix(line, "# ")
			if line == header {
				inBlock = true
			}
			if !inBlock {
				continue
			}
			if strings.TrimSpace(line) == "" {
				break
			}
			lines = append(lines, line)
		}
		require.NotEmpty(t, lines, "the config template must carry the %s table", header)
		out = append(out, lines...)
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

// The health tables in the shipped config template load once their commented keys are
// enabled, carry the defaults, and are overridable from the environment.
func TestLoadConfig_ShippedHealthExampleIsValid(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	example := shippedControllerHealthExample(t)
	require.NoError(t, os.WriteFile(configPath, []byte(example), 0o644))
	for _, removed := range []string{"log_file", "log_max", "backoff"} {
		assert.NotContains(t, example, removed)
	}

	cfg, err := LoadConfig(configPath)
	require.NoError(t, err)
	want := defaultConfig().Controller.Health
	want.AllowedClients = ClientList{"*"}
	assert.Equal(t, want, cfg.Controller.Health)

	env := map[string]string{
		"APIP_GW_CONTROLLER_HEALTH_ALLOWED_CLIENTS":          "127.0.0.1,::1,10.0.0.0/8",
		"APIP_GW_CONTROLLER_HEALTH_CACHE_TTL":                "4s",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_CHECK_TIMEOUT":   "1s",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_STARTUP_WAIT":    "90s",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_FAILURE_WINDOW":  "1m",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_FAILURE_RATIO":   "0.25",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_MIN_ATTEMPTS":    "3",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_IDLE_PERIOD":     "15s",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_POOL_SATURATION": "0.8",
		"APIP_GW_CONTROLLER_HEALTH_DATABASE_POOL_WAIT_LIMIT": "7s",
	}
	for name, value := range env {
		t.Setenv(name, value)
	}
	cfg, err = LoadConfig(configPath)
	require.NoError(t, err)
	assert.Equal(t, HealthConfig{
		CacheTTL:       4 * time.Second,
		AllowedClients: ClientList{"127.0.0.1", "::1", "10.0.0.0/8"},
		Database: HealthDatabaseConfig{
			CheckTimeout:   time.Second,
			StartupWait:    90 * time.Second,
			FailureWindow:  time.Minute,
			FailureRatio:   0.25,
			MinAttempts:    3,
			IdlePeriod:     15 * time.Second,
			PoolSaturation: 0.8,
			PoolWaitLimit:  7 * time.Second,
		},
	}, cfg.Controller.Health)
}

// shippedRouterHealthSection returns the [router.health] section of the shipped config
// template.
func shippedRouterHealthSection(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "configs", "config-template.toml"))
	require.NoError(t, err)
	content := string(raw)
	start := strings.Index(content, "\n[router.health]\n")
	require.NotEqual(t, -1, start, "the config template must carry the [router.health] section")
	section := content[start+1:]
	return section[:strings.Index(section, "\n\n")+1]
}

func TestLoadConfig_ShippedRouterHealthSectionIsValid(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte(shippedRouterHealthSection(t)), 0o644))

	cfg, err := LoadConfig(configPath)
	require.NoError(t, err)
	assert.Equal(t, ClientList{"*"}, cfg.Router.Health.AllowedClients)

	t.Setenv("APIP_GW_ROUTER_HEALTH_ALLOWED_CLIENTS", "127.0.0.1,::1")
	cfg, err = LoadConfig(configPath)
	require.NoError(t, err)
	assert.Equal(t, ClientList{"127.0.0.1", "::1"}, cfg.Router.Health.AllowedClients)
}

func TestConfig_Validate_TracingProtocol(t *testing.T) {
	for protocol, wantErr := range map[string]bool{
		"":                  false,
		TracingProtocolGRPC: false,
		TracingProtocolHTTP: false,
		"http/json":         true,
	} {
		cfg := validConfig()
		cfg.TracingConfig.Enabled = true
		cfg.TracingConfig.Protocol = protocol
		err := cfg.Validate()
		if wantErr {
			assert.ErrorContains(t, err, "tracing.protocol", "protocol %q", protocol)
		} else {
			assert.NoError(t, err, "protocol %q", protocol)
		}
	}
}

func TestDefaultConfig_TracingProtocolIsGRPC(t *testing.T) {
	assert.Equal(t, TracingProtocolGRPC, defaultConfig().TracingConfig.Protocol)
}

// [ai_cost] holds only the switches; the shared counters budgets and cost
// tracking keep their totals in are in Redis, set by the top-level [redis] section that the
// controller and the policy engine read.
func TestLoadConfig_BudgetsAndRedisSections(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	contents := `
[ai_cost.tracking]
enabled = true

[ai_cost.budgets]
enabled = '{{ env "APIP_GW_AI_COST_BUDGETS_ENABLED" "false" }}'

[redis]
enabled = '{{ env "APIP_GW_REDIS_ENABLED" "false" }}'
address = "redis:6379"

[redis.tls]
enabled = true
server_name = "redis.internal"
`
	require.NoError(t, os.WriteFile(configPath, []byte(contents), 0o644))
	t.Setenv("APIP_GW_AI_COST_BUDGETS_ENABLED", "true")
	t.Setenv("APIP_GW_REDIS_ENABLED", "true")

	cfg, err := LoadConfig(configPath)
	require.NoError(t, err)
	assert.True(t, cfg.AICost.Budgets.Enabled)
	assert.True(t, cfg.AICost.Tracking.Enabled)
	assert.True(t, cfg.Redis.Enabled)
	assert.Equal(t, "redis:6379", cfg.Redis.Address)
	assert.Equal(t, "{apip}:", cfg.Redis.KeyPrefix, "defaults kept")
	assert.Equal(t, counterstore.TLSConfig{Enabled: true, ServerName: "redis.internal"}, cfg.Redis.TLS)

	missingCA := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(configPath, []byte(contents+"ca_file = "+strconv.Quote(missingCA)+"\n"), 0o644))
	_, err = LoadConfig(configPath)
	assert.ErrorContains(t, err, "redis.tls.ca_file", "a CA file that cannot be read stops the start")

	empty := filepath.Join(t.TempDir(), "empty.toml")
	require.NoError(t, os.WriteFile(empty, nil, 0o644))
	defaults, err := LoadConfig(empty)
	require.NoError(t, err)
	assert.False(t, defaults.AICost.Budgets.Enabled, "budgets are off by default")
	assert.False(t, defaults.AICost.Tracking.Enabled, "AI cost tracking is off by default")
	assert.False(t, defaults.Redis.Enabled, "counters are in memory by default")
}

// router.policy_engine.enable_empty_chain_bypass defaults to true, so it must read true
// both when the key is missing and when its table is present but empty, and false only
// when an operator sets it so.
func TestLoadConfig_PolicyEngineEmptyChainBypass(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		want     bool
	}{
		{name: "key missing", contents: "", want: true},
		{name: "empty policy_engine table", contents: "[router.policy_engine]\n", want: true},
		{name: "explicitly true", contents: "[router.policy_engine]\nenable_empty_chain_bypass = true\n", want: true},
		{name: "explicitly false", contents: "[router.policy_engine]\nenable_empty_chain_bypass = false\n", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.toml")
			require.NoError(t, os.WriteFile(configPath, []byte(tt.contents), 0o644))

			cfg, err := LoadConfig(configPath)
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Router.PolicyEngine.EnableEmptyChainBypass)
		})
	}
}

// adminMCPConfig builds a Config with the admin MCP endpoint enabled and every
// prerequisite satisfied, so each test below can invalidate exactly one thing.
func adminMCPConfig() *Config {
	c := &Config{}
	c.Controller.AdminServer.Enabled = true
	c.Controller.AdminServer.ExternalBaseURL = "http://localhost:9092"
	c.Controller.AdminServer.MCPServer.Enabled = true
	c.Controller.AdminServer.MCPServer.AdvertisedScopes = []string{"admin"}
	return c
}

func TestValidateAdminMCPServerConfig(t *testing.T) {
	t.Run("disabled needs nothing", func(t *testing.T) {
		assert.NoError(t, (&Config{}).validateAdminMCPServerConfig())
	})

	t.Run("valid", func(t *testing.T) {
		assert.NoError(t, adminMCPConfig().validateAdminMCPServerConfig())
	})

	t.Run("requires the admin server itself", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.Enabled = false

		err := c.validateAdminMCPServerConfig()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "controller.admin_server.enabled=true")
	})

	t.Run("requires the admin external base URL", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.ExternalBaseURL = ""

		err := c.validateAdminMCPServerConfig()

		require.Error(t, err)
		// The message must steer the operator away from the management key,
		// which names a different port.
		assert.Contains(t, err.Error(), "controller.admin_server.external_base_url")
		assert.Contains(t, err.Error(), "NOT controller.server.external_base_url")
	})

	t.Run("rejects a relative base URL", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.ExternalBaseURL = "/api/admin/v1"

		err := c.validateAdminMCPServerConfig()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "absolute URL")
	})

	t.Run("rejects a base URL with a fragment", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.ExternalBaseURL = "http://localhost:9092/#frag"

		assert.Error(t, c.validateAdminMCPServerConfig())
	})

	t.Run("rejects a non-http scheme or a query", func(t *testing.T) {
		for _, base := range []string{"ftp://gw.example.com", "https://gw.example.com?tenant=x"} {
			c := adminMCPConfig()
			c.Controller.AdminServer.ExternalBaseURL = base

			err := c.validateAdminMCPServerConfig()

			require.Errorf(t, err, "base URL %q", base)
			assert.Contains(t, err.Error(), "absolute URL")
		}
	})

	t.Run("requires an audience when the IDP is enabled", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.Auth.IDP.Enabled = true

		err := c.validateAdminMCPServerConfig()

		require.Error(t, err)
		// Without it any token from the issuer is accepted — the MCP
		// specification requires a resource server to verify audience.
		assert.Contains(t, err.Error(), "auth.idp.audience")
	})

	t.Run("accepts an audience when the IDP is enabled", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.Auth.IDP.Enabled = true
		c.Controller.Auth.IDP.Audience = []string{"gw-admin"}

		assert.NoError(t, c.validateAdminMCPServerConfig())
	})

	t.Run("rejects a negative max_request_bytes", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.MCPServer.MaxRequestBytes = -1

		assert.Error(t, c.validateAdminMCPServerConfig())
	})

	t.Run("rejects an empty advertised scope entry", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.MCPServer.AdvertisedScopes = []string{"admin", "  "}

		err := c.validateAdminMCPServerConfig()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "advertised_scopes")
	})
}

// managementMCPConfig builds a Config with the management MCP endpoint enabled
// and every prerequisite satisfied, so each test below can invalidate exactly one thing.
func managementMCPConfig() *Config {
	c := &Config{}
	c.Controller.Server.ExternalBaseURL = "http://localhost:9090"
	c.Controller.Server.MCPServer.Enabled = true
	c.Controller.Server.MCPServer.AdvertisedScopes = []string{"admin", "developer"}
	return c
}

func TestValidateMCPServerConfig(t *testing.T) {
	t.Run("disabled needs nothing", func(t *testing.T) {
		c := &Config{}
		// Nothing below is checked while the endpoint is off.
		c.Controller.Server.ExternalBaseURL = "not a url"
		c.Controller.Server.MCPServer.MaxRequestBytes = -1
		c.Controller.Server.MCPServer.AdvertisedScopes = []string{""}

		assert.NoError(t, c.validateMCPServerConfig())
	})

	t.Run("valid", func(t *testing.T) {
		assert.NoError(t, managementMCPConfig().validateMCPServerConfig())
	})

	t.Run("does not depend on the admin server", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.AdminServer.Enabled = false

		assert.NoError(t, c.validateMCPServerConfig())
	})

	t.Run("requires the external base URL", func(t *testing.T) {
		for _, base := range []string{"", "   "} {
			c := managementMCPConfig()
			c.Controller.Server.ExternalBaseURL = base

			err := c.validateMCPServerConfig()

			require.Errorf(t, err, "base URL %q", base)
			// The URL-shape check below would also reject "", but only this message tells
			// the operator that enabling MCP is what makes the key mandatory.
			assert.Contains(t, err.Error(), "mcp_server.enabled=true requires controller.server.external_base_url")
		}
	})

	t.Run("rejects a base URL that is not absolute http(s) or has a query or fragment", func(t *testing.T) {
		for _, base := range []string{
			"/api/management/v1",              // relative
			"gateway-controller:9090",         // scheme forgotten: parses with no host
			"http://",                         // no host
			"http://[::1",                     // malformed
			"http://localhost:9090/#anchor",   // fragment
			"ftp://gw.example.com",            // not http or https
			"https://gw.example.com?tenant=x", // query
			"https://gw.example.com?",         // empty query
		} {
			c := managementMCPConfig()
			c.Controller.Server.ExternalBaseURL = base

			err := c.validateMCPServerConfig()

			require.Errorf(t, err, "base URL %q", base)
			assert.Contains(t, err.Error(), "absolute URL")
		}
	})

	t.Run("accepts an http or https base URL", func(t *testing.T) {
		for _, base := range []string{"https://gw.example.com", "https://gw.example.com/gateway/", "HTTPS://gw.example.com"} {
			c := managementMCPConfig()
			c.Controller.Server.ExternalBaseURL = base

			assert.NoErrorf(t, c.validateMCPServerConfig(), "base URL %q", base)
		}
	})

	t.Run("requires an audience when the IDP is enabled", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Auth.IDP.Enabled = true

		err := c.validateMCPServerConfig()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "auth.idp.audience")
	})

	t.Run("accepts an audience when the IDP is enabled", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Auth.IDP.Enabled = true
		c.Controller.Auth.IDP.Audience = []string{"gateway-controller"}

		assert.NoError(t, c.validateMCPServerConfig())
	})

	t.Run("rejects a negative max_request_bytes", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Server.MCPServer.MaxRequestBytes = -1

		err := c.validateMCPServerConfig()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "controller.server.mcp_server.max_request_bytes")
	})

	t.Run("accepts zero max_request_bytes, which selects the SDK default", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Server.MCPServer.MaxRequestBytes = 0

		assert.NoError(t, c.validateMCPServerConfig())
	})

	t.Run("accepts empty advertised_scopes, which advertises every accepted role", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Server.MCPServer.AdvertisedScopes = nil

		assert.NoError(t, c.validateMCPServerConfig())
	})

	t.Run("rejects an empty advertised scope entry", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Server.MCPServer.AdvertisedScopes = []string{"admin", "  "}

		err := c.validateMCPServerConfig()

		require.Error(t, err)
		assert.Contains(t, err.Error(), "controller.server.mcp_server.advertised_scopes")
	})
}

// The two endpoints listen on different ports, so neither base URL may stand in for the other.
func TestMCPExternalBaseURLsAreNotInterchangeable(t *testing.T) {
	t.Run("management base URL does not satisfy the admin endpoint", func(t *testing.T) {
		c := adminMCPConfig()
		c.Controller.AdminServer.ExternalBaseURL = ""
		c.Controller.Server.ExternalBaseURL = "http://localhost:9090"

		assert.Error(t, c.validateAdminMCPServerConfig())
	})

	t.Run("admin base URL does not satisfy the management endpoint", func(t *testing.T) {
		c := managementMCPConfig()
		c.Controller.Server.ExternalBaseURL = ""
		c.Controller.AdminServer.ExternalBaseURL = "http://localhost:9092"

		assert.Error(t, c.validateMCPServerConfig())
	})
}

func writeMCPTestConfig(t *testing.T, contents string) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte(contents), 0o644))
	return configPath
}

func TestLoadConfig_MCPServer(t *testing.T) {
	t.Run("both endpoints are off by default", func(t *testing.T) {
		cfg, err := LoadConfig(writeMCPTestConfig(t, ""))
		require.NoError(t, err)

		assert.Equal(t, MCPServerConfig{}, cfg.Controller.Server.MCPServer)
		assert.Equal(t, MCPServerConfig{}, cfg.Controller.AdminServer.MCPServer)
		assert.Empty(t, cfg.Controller.Server.ExternalBaseURL)
		assert.Empty(t, cfg.Controller.AdminServer.ExternalBaseURL)
	})

	t.Run("every key parses from toml", func(t *testing.T) {
		cfg, err := LoadConfig(writeMCPTestConfig(t, `
[controller.server]
external_base_url = "https://gw.example.com:9090"

[controller.server.mcp_server]
enabled = true
max_request_bytes = 2097152
advertised_scopes = ["admin", "developer"]

[controller.admin_server]
external_base_url = "https://gw.example.com:9094"

[controller.admin_server.mcp_server]
enabled = true
max_request_bytes = 65536
advertised_scopes = ["admin"]
`))
		require.NoError(t, err)

		assert.Equal(t, "https://gw.example.com:9090", cfg.Controller.Server.ExternalBaseURL)
		assert.Equal(t, MCPServerConfig{
			Enabled:          true,
			MaxRequestBytes:  2097152,
			AdvertisedScopes: []string{"admin", "developer"},
		}, cfg.Controller.Server.MCPServer)

		assert.Equal(t, "https://gw.example.com:9094", cfg.Controller.AdminServer.ExternalBaseURL)
		assert.Equal(t, MCPServerConfig{
			Enabled:          true,
			MaxRequestBytes:  65536,
			AdvertisedScopes: []string{"admin"},
		}, cfg.Controller.AdminServer.MCPServer)
	})

	t.Run("startup fails when the management endpoint has no base URL", func(t *testing.T) {
		_, err := LoadConfig(writeMCPTestConfig(t, `
[controller.server.mcp_server]
enabled = true
`))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "controller.server.external_base_url")
	})

	t.Run("startup fails when the admin endpoint has no base URL", func(t *testing.T) {
		_, err := LoadConfig(writeMCPTestConfig(t, `
[controller.server]
external_base_url = "http://localhost:9090"

[controller.admin_server.mcp_server]
enabled = true
`))

		require.Error(t, err)
		assert.Contains(t, err.Error(), "controller.admin_server.external_base_url")
	})
}
