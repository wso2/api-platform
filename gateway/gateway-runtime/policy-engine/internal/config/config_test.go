/*
 * Copyright (c) 2025-2027, Choreo Labs LLC. (https://choreolabs.com).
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
	"bytes"
	"crypto/tls"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/common/configinterpolate"
	"github.com/wso2/api-platform/gateway/common/counterstore"
)

// validConfig returns a valid configuration for testing
func validConfig() *Config {
	return &Config{
		PolicyEngine: PolicyEngine{
			Server: ServerConfig{
				ExtProcPort: 9001,
			},
			Admin: AdminConfig{
				Enabled:    true,
				Port:       9002,
				AllowedIPs: []string{"127.0.0.1"},
			},
			Metrics: MetricsConfig{
				Enabled: false,
				Port:    9003,
			},
			ConfigMode: ConfigModeConfig{
				Mode: "file",
			},
			XDS: XDSConfig{
				ConnectTimeout:        10 * time.Second,
				RequestTimeout:        5 * time.Second,
				InitialReconnectDelay: 1 * time.Second,
				MaxReconnectDelay:     60 * time.Second,
				KeepaliveTime:         30 * time.Second,
				KeepaliveTimeout:      10 * time.Second,
			},
			FileConfig: FileConfigConfig{
				Path: "configs/policy-chains.yaml",
			},
			Logging: LoggingConfig{
				Level:  "info",
				Format: "json",
			},
			Health: HealthConfig{
				CacheTTL:       3 * time.Second,
				XDSConnection:  HealthXDSConnectionConfig{Grace: 5 * time.Minute},
				PythonExecutor: HealthPythonExecutorConfig{CheckTimeout: 2 * time.Second},
			},
			PythonExecutor: PythonExecutorConfig{
				Server: PythonExecutorServerConfig{
					Port: 9010,
					Host: "localhost",
				},
				Timeout: 30 * time.Second,
			},
			RequestBody: BodyConfig{
				MaxDecompressedBytes: DefaultMaxDecompressedBytes,
			},
			ResponseBody: BodyConfig{
				MaxDecompressedBytes: DefaultMaxDecompressedBytes,
			},
		},
		// The collector is implicit (active whenever a consumer is enabled). ALS
		// receiver defaults mirror production so transport validation passes and the
		// deprecated alias stays neutral (no spurious migration).
		Collector: CollectorConfig{
			Server:           defaultAccessLogsServiceConfig(),
			CorrelationStore: defaultCorrelationStoreConfig(),
		},
		Analytics: AnalyticsConfig{
			Enabled:              false,
			AccessLogsServiceCfg: defaultAccessLogsServiceConfig(),
		},
		TracingConfig: TracingConfig{
			Enabled: false,
		},
	}
}

// TestValidate_ValidConfig tests that a valid configuration passes validation
func TestValidate_ValidConfig(t *testing.T) {
	cfg := validConfig()
	err := cfg.Validate()
	assert.NoError(t, err)
}

func TestValidate_MaxDecompressedBytes(t *testing.T) {
	tests := []struct {
		name      string
		value     int64
		expectErr bool
	}{
		{name: "default value", value: DefaultMaxDecompressedBytes, expectErr: false},
		{name: "small positive", value: 1, expectErr: false},
		{name: "zero", value: 0, expectErr: true},
		{name: "negative", value: -1, expectErr: true},
	}

	// The request and response ceilings are validated independently; exercise each
	// direction on its own so a missing check on either side is caught.
	directions := []struct {
		name string
		set  func(cfg *Config, v int64)
	}{
		{name: "request", set: func(cfg *Config, v int64) { cfg.PolicyEngine.RequestBody.MaxDecompressedBytes = v }},
		{name: "response", set: func(cfg *Config, v int64) { cfg.PolicyEngine.ResponseBody.MaxDecompressedBytes = v }},
	}

	for _, dir := range directions {
		for _, tt := range tests {
			t.Run(dir.name+"/"+tt.name, func(t *testing.T) {
				cfg := validConfig()
				dir.set(cfg, tt.value)

				err := cfg.Validate()
				if tt.expectErr {
					assert.Error(t, err)
					assert.Contains(t, err.Error(), "max_decompressed_bytes must be positive")
				} else {
					assert.NoError(t, err)
				}
			})
		}
	}
}

// A body ceiling is bounded above as well as below, because
// RequiredExtProcMessageBytes adds ExtProcMessageOverheadBytes to the larger of the two.
// Without the bound that addition wraps, and the wrap is worse than a wrong number: the sum
// goes *negative*, a negative requirement compares below every configured message limit, and
// the coherence checks downstream would accept the absurd ceiling instead of refusing it.
func TestValidate_MaxDecompressedBytesOverflowBound(t *testing.T) {
	directions := []struct {
		name string
		set  func(cfg *Config, v int64)
	}{
		{name: "request", set: func(cfg *Config, v int64) { cfg.PolicyEngine.RequestBody.MaxDecompressedBytes = v }},
		{name: "response", set: func(cfg *Config, v int64) { cfg.PolicyEngine.ResponseBody.MaxDecompressedBytes = v }},
	}

	for _, dir := range directions {
		// Exactly at the bound: accepted, and the sum is the largest int64 rather than a
		// wrapped negative. The message limits must be raised to match, since the
		// coherence check refuses a limit below the requirement.
		t.Run(dir.name+"/at the bound", func(t *testing.T) {
			cfg := validConfig()
			dir.set(cfg, maxConfigurableDecompressedBytes)
			cfg.PolicyEngine.Server.MaxRecvMsgBytes = math.MaxInt64
			cfg.PolicyEngine.Server.MaxSendMsgBytes = math.MaxInt64

			require.NoError(t, cfg.Validate())
			assert.Equal(t, int64(math.MaxInt64), cfg.PolicyEngine.RequiredExtProcMessageBytes(),
				"the boundary value must sum to MaxInt64, not wrap")
			assert.Positive(t, cfg.PolicyEngine.RequiredExtProcMessageBytes())
		})

		// One byte over: rejected at startup, naming the setting and the bound.
		t.Run(dir.name+"/one over the bound", func(t *testing.T) {
			cfg := validConfig()
			dir.set(cfg, maxConfigurableDecompressedBytes+1)

			err := cfg.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "max_decompressed_bytes")
			assert.Contains(t, err.Error(), "without overflowing")
		})

		// The extreme case, and the one that would wrap furthest.
		t.Run(dir.name+"/max int64", func(t *testing.T) {
			cfg := validConfig()
			dir.set(cfg, math.MaxInt64)

			require.Error(t, cfg.Validate(), "MaxInt64 leaves no room for the message overhead")
		})
	}
}

// The bound is derived from the overhead it must accommodate rather than restated, so the
// two cannot drift apart.
func TestMaxConfigurableDecompressedBytes_LeavesRoomForTheOverhead(t *testing.T) {
	assert.Equal(t, int64(math.MaxInt64),
		maxConfigurableDecompressedBytes+ExtProcMessageOverheadBytes)
}

// TestDefaultConfig_MaxDecompressedBytes verifies the default is applied to both
// directions so the decompression guard is active out of the box.
func TestDefaultConfig_MaxDecompressedBytes(t *testing.T) {
	cfg := defaultConfig()
	assert.Equal(t, DefaultMaxDecompressedBytes, cfg.PolicyEngine.RequestBody.MaxDecompressedBytes)
	assert.Positive(t, cfg.PolicyEngine.RequestBody.MaxDecompressedBytes)
	assert.Equal(t, DefaultMaxDecompressedBytes, cfg.PolicyEngine.ResponseBody.MaxDecompressedBytes)
	assert.Positive(t, cfg.PolicyEngine.ResponseBody.MaxDecompressedBytes)
}

// TestValidate_ExtProcPort tests extproc port validation (TCP mode only)
func TestValidate_ExtProcPort(t *testing.T) {
	tests := []struct {
		name      string
		port      int
		expectErr bool
		errMsg    string
	}{
		{
			name:      "valid port",
			port:      9001,
			expectErr: false,
		},
		{
			name:      "minimum valid port",
			port:      1,
			expectErr: false,
		},
		{
			name:      "maximum valid port",
			port:      65535,
			expectErr: false,
		},
		{
			name:      "zero port",
			port:      0,
			expectErr: true,
			errMsg:    "invalid extproc_port",
		},
		{
			name:      "negative port",
			port:      -1,
			expectErr: true,
			errMsg:    "invalid extproc_port",
		},
		{
			name:      "port exceeds maximum",
			port:      65536,
			expectErr: true,
			errMsg:    "invalid extproc_port",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.PolicyEngine.Server.Mode = "tcp" // Port validation only applies in TCP mode
			cfg.PolicyEngine.Server.ExtProcPort = tt.port

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_ServerMode tests server mode validation (same pattern as gateway-controller)
func TestValidate_ServerMode(t *testing.T) {
	tests := []struct {
		name      string
		mode      string
		port      int
		expectErr bool
		errMsg    string
	}{
		{
			name:      "UDS mode explicit",
			mode:      "uds",
			port:      0, // Port ignored in UDS mode
			expectErr: false,
		},
		{
			name:      "UDS mode default (empty string)",
			mode:      "",
			port:      0, // Port ignored in UDS mode
			expectErr: false,
		},
		{
			name:      "TCP mode with valid port",
			mode:      "tcp",
			port:      9001,
			expectErr: false,
		},
		{
			name:      "TCP mode with invalid port - zero",
			mode:      "tcp",
			port:      0,
			expectErr: true,
			errMsg:    "invalid extproc_port",
		},
		{
			name:      "TCP mode with invalid port - too high",
			mode:      "tcp",
			port:      70000,
			expectErr: true,
			errMsg:    "invalid extproc_port",
		},
		{
			name:      "invalid mode",
			mode:      "invalid",
			port:      9001,
			expectErr: true,
			errMsg:    "server.mode must be 'uds' or 'tcp'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.PolicyEngine.Server.Mode = tt.mode
			cfg.PolicyEngine.Server.ExtProcPort = tt.port

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_PythonExecutorConfig tests validation rules for PythonExecutorConfig
func TestValidate_PythonExecutorConfig(t *testing.T) {
	tests := []struct {
		name      string
		mode      string
		host      string
		port      int
		timeout   time.Duration
		expectErr bool
		errMsg    string
	}{
		{
			name:      "UDS mode default (empty string)",
			mode:      "",
			timeout:   30 * time.Second,
			expectErr: false,
		},
		{
			name:      "UDS mode explicit",
			mode:      "uds",
			timeout:   30 * time.Second,
			expectErr: false,
		},
		{
			name:      "TCP mode with valid port and host",
			mode:      "tcp",
			host:      "localhost",
			port:      9010,
			timeout:   30 * time.Second,
			expectErr: false,
		},
		{
			name:      "TCP mode with empty host",
			mode:      "tcp",
			host:      "",
			port:      9010,
			timeout:   30 * time.Second,
			expectErr: true,
			errMsg:    "invalid policy_engine.python_executor.server.host: must be non-empty when mode = 'tcp'",
		},
		{
			name:      "TCP mode with invalid port - zero",
			mode:      "tcp",
			host:      "localhost",
			port:      0,
			timeout:   30 * time.Second,
			expectErr: true,
			errMsg:    "invalid policy_engine.python_executor.server.port",
		},
		{
			name:      "TCP mode with invalid port - too high",
			mode:      "tcp",
			host:      "localhost",
			port:      70000,
			timeout:   30 * time.Second,
			expectErr: true,
			errMsg:    "invalid policy_engine.python_executor.server.port",
		},
		{
			name:      "invalid mode",
			mode:      "invalid",
			timeout:   30 * time.Second,
			expectErr: true,
			errMsg:    "policy_engine.python_executor.server.mode must be 'uds' or 'tcp'",
		},
		{
			name:      "invalid timeout - zero",
			mode:      "uds",
			timeout:   0,
			expectErr: true,
			errMsg:    "policy_engine.python_executor.timeout must be positive",
		},
		{
			name:      "invalid timeout - negative",
			mode:      "uds",
			timeout:   -1 * time.Second,
			expectErr: true,
			errMsg:    "policy_engine.python_executor.timeout must be positive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.PolicyEngine.PythonExecutor.Server.Mode = tt.mode
			cfg.PolicyEngine.PythonExecutor.Server.Host = tt.host
			cfg.PolicyEngine.PythonExecutor.Server.Port = tt.port
			cfg.PolicyEngine.PythonExecutor.Timeout = tt.timeout

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_UDS_PortConflict tests that UDS mode skips port conflict checks
func TestValidate_UDS_PortConflict(t *testing.T) {
	t.Run("UDS mode - admin port conflict with extproc port ignored", func(t *testing.T) {
		cfg := validConfig()
		cfg.PolicyEngine.Server.Mode = "uds"
		cfg.PolicyEngine.Server.ExtProcPort = 9002 // Same as admin port but should be ignored
		cfg.PolicyEngine.Admin.Enabled = true
		cfg.PolicyEngine.Admin.Port = 9002

		err := cfg.Validate()
		assert.NoError(t, err, "Port conflict check should be skipped when UDS mode is used")
	})

	t.Run("TCP mode - admin port conflict with extproc port detected", func(t *testing.T) {
		cfg := validConfig()
		cfg.PolicyEngine.Server.Mode = "tcp"
		cfg.PolicyEngine.Server.ExtProcPort = 9002
		cfg.PolicyEngine.Admin.Enabled = true
		cfg.PolicyEngine.Admin.Port = 9002

		err := cfg.Validate()
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "admin.port cannot be same as server.extproc_port")
	})

	t.Run("UDS mode - metrics port conflict with extproc port ignored", func(t *testing.T) {
		cfg := validConfig()
		cfg.PolicyEngine.Server.Mode = "uds"
		cfg.PolicyEngine.Server.ExtProcPort = 9003 // Same as metrics port but should be ignored
		cfg.PolicyEngine.Metrics.Enabled = true
		cfg.PolicyEngine.Metrics.Port = 9003

		err := cfg.Validate()
		assert.NoError(t, err, "Port conflict check should be skipped when UDS mode is used")
	})
}

// TestValidate_AdminConfig tests admin configuration validation
func TestValidate_AdminConfig(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "admin disabled - no validation",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = false
				cfg.PolicyEngine.Admin.Port = 0 // invalid but should pass since disabled
			},
			expectErr: false,
		},
		{
			name: "admin enabled - valid config",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
			},
			expectErr: false,
		},
		{
			name: "admin enabled - invalid port zero",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 0
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
			},
			expectErr: true,
			errMsg:    "invalid admin.port",
		},
		{
			name: "admin enabled - port exceeds max",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 70000
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
			},
			expectErr: true,
			errMsg:    "invalid admin.port",
		},
		{
			name: "admin port conflicts with extproc port (TCP mode)",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Server.Mode = "tcp" // Port conflict only checked in TCP mode
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9001 // same as extproc
				cfg.PolicyEngine.Server.ExtProcPort = 9001
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
			},
			expectErr: true,
			errMsg:    "admin.port cannot be same as server.extproc_port",
		},
		{
			name: "admin enabled - empty allowed IPs",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{}
			},
			expectErr: true,
			errMsg:    "admin.allowed_ips cannot be empty",
		},
		{
			name: "admin TLS enabled - valid config",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: false,
		},
		{
			name: "admin TLS enabled - PQC hybrid group opt-in",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519MLKEM768,X25519,P-256",
				}
			},
			expectErr: false,
		},
		{
			name: "admin TLS enabled - restricted cipher suite list",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: false,
		},
		{
			name: "admin TLS enabled - invalid port zero",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   0,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "invalid admin.tls.port",
		},
		{
			name: "admin TLS enabled - port conflicts with admin.port",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9002,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "admin.tls.port cannot be same as admin.port",
		},
		{
			name: "admin TLS enabled - port conflicts with extproc port (TCP mode)",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Server.Mode = "tcp"
				cfg.PolicyEngine.Server.ExtProcPort = 9001
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9001,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "admin.tls.port cannot be same as server.extproc_port",
		},
		{
			name: "admin TLS enabled - missing cert path",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "admin.tls.cert_path is required",
		},
		{
			name: "admin TLS enabled - missing key path",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "admin.tls.key_path is required",
		},
		{
			name: "admin TLS enabled - missing minimum protocol version",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "minimum_protocol_version",
		},
		{
			name: "admin TLS enabled - minimum protocol version greater than maximum",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_3",
					MaximumProtocolVersion: "TLS1_2",
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "cannot be greater than maximum_protocol_version",
		},
		{
			name: "admin TLS enabled - unsupported cipher suite",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					Ciphers:                "TLS_RSA_WITH_RC4_128_SHA", // insecure, deliberately excluded
					EcdhCurves:             "X25519,P-256",
				}
			},
			expectErr: true,
			errMsg:    "admin.tls.ciphers",
		},
		{
			name: "admin TLS enabled - unsupported ecdh curve",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
				cfg.PolicyEngine.Admin.AllowedIPs = []string{"127.0.0.1"}
				cfg.PolicyEngine.Admin.TLS = AdminTLSConfig{
					Enabled:                true,
					Port:                   9004,
					CertPath:               "./certs/admin.crt",
					KeyPath:                "./certs/admin.key",
					MinimumProtocolVersion: "TLS1_2",
					MaximumProtocolVersion: "TLS1_3",
					EcdhCurves:             "not-a-curve",
				}
			},
			expectErr: true,
			errMsg:    "admin.tls.ecdh_curves",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestParseAdminEcdhCurves tests the ECDH curve preference parser used by
// AdminTLSConfig.EcdhCurves.
func TestParseAdminEcdhCurves(t *testing.T) {
	t.Run("classical curves only", func(t *testing.T) {
		curves, err := ParseAdminEcdhCurves("X25519,P-256")
		require.NoError(t, err)
		assert.Equal(t, []tls.CurveID{tls.X25519, tls.CurveP256}, curves)
	})

	t.Run("PQC hybrid group prepended", func(t *testing.T) {
		curves, err := ParseAdminEcdhCurves("X25519MLKEM768,X25519,P-256")
		require.NoError(t, err)
		assert.Equal(t, []tls.CurveID{tls.X25519MLKEM768, tls.X25519, tls.CurveP256}, curves)
	})

	t.Run("whitespace tolerated", func(t *testing.T) {
		curves, err := ParseAdminEcdhCurves(" X25519 , P-256 ")
		require.NoError(t, err)
		assert.Equal(t, []tls.CurveID{tls.X25519, tls.CurveP256}, curves)
	})

	t.Run("unsupported curve name rejected", func(t *testing.T) {
		_, err := ParseAdminEcdhCurves("X25519,not-a-curve")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported ecdh curve")
	})

	t.Run("empty string rejected", func(t *testing.T) {
		_, err := ParseAdminEcdhCurves("")
		assert.Error(t, err)
	})
}

// TestValidateAdminTLSVersions tests the min/max protocol version validation
// used by AdminTLSConfig.
func TestValidateAdminTLSVersions(t *testing.T) {
	t.Run("valid TLS1_2 to TLS1_3 range", func(t *testing.T) {
		assert.NoError(t, ValidateAdminTLSVersions("TLS1_2", "TLS1_3"))
	})

	t.Run("equal min and max", func(t *testing.T) {
		assert.NoError(t, ValidateAdminTLSVersions("TLS1_2", "TLS1_2"))
	})

	t.Run("unrecognized minimum version", func(t *testing.T) {
		err := ValidateAdminTLSVersions("bogus", "TLS1_3")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "minimum_protocol_version")
	})

	t.Run("minimum TLS1_0 rejected", func(t *testing.T) {
		err := ValidateAdminTLSVersions("TLS1_0", "TLS1_3")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "minimum_protocol_version")
	})

	t.Run("minimum TLS1_1 rejected", func(t *testing.T) {
		err := ValidateAdminTLSVersions("TLS1_1", "TLS1_3")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "minimum_protocol_version")
	})

	t.Run("unrecognized maximum version", func(t *testing.T) {
		err := ValidateAdminTLSVersions("TLS1_2", "bogus")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "maximum_protocol_version")
	})

	t.Run("minimum greater than maximum", func(t *testing.T) {
		err := ValidateAdminTLSVersions("TLS1_3", "TLS1_2")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "cannot be greater than maximum_protocol_version")
	})
}

// TestParseAdminTLSVersion tests the version-name to crypto/tls-identifier
// conversion used by AdminTLSConfig.
func TestParseAdminTLSVersion(t *testing.T) {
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
			got, ok := ParseAdminTLSVersion(tt.version)
			require.True(t, ok)
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("unrecognized version", func(t *testing.T) {
		_, ok := ParseAdminTLSVersion("bogus")
		assert.False(t, ok)
	})
}

// TestParseAdminCiphers tests the cipher-suite-name parser used by
// AdminTLSConfig.Ciphers.
func TestParseAdminCiphers(t *testing.T) {
	t.Run("empty string is valid and means Go's defaults", func(t *testing.T) {
		suites, err := ParseAdminCiphers("")
		require.NoError(t, err)
		assert.Nil(t, suites)
	})

	t.Run("restricts to the named secure suites", func(t *testing.T) {
		suites, err := ParseAdminCiphers("TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256")
		require.NoError(t, err)
		assert.Equal(t, []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256}, suites)
	})

	t.Run("whitespace tolerated", func(t *testing.T) {
		suites, err := ParseAdminCiphers(" TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256 ")
		require.NoError(t, err)
		assert.Equal(t, []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}, suites)
	})

	t.Run("insecure cipher suite rejected", func(t *testing.T) {
		_, err := ParseAdminCiphers("TLS_RSA_WITH_RC4_128_SHA")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported or insecure cipher suite")
	})

	t.Run("unrecognized cipher suite name rejected", func(t *testing.T) {
		_, err := ParseAdminCiphers("NOT_A_REAL_SUITE")
		assert.Error(t, err)
	})
}

// TestValidate_MetricsConfig tests metrics configuration validation
func TestValidate_MetricsConfig(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "metrics disabled - no validation",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Metrics.Enabled = false
			},
			expectErr: false,
		},
		{
			name: "metrics enabled - valid config",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Metrics.Enabled = true
				cfg.PolicyEngine.Metrics.Port = 9003
			},
			expectErr: false,
		},
		{
			name: "metrics enabled - invalid port",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Metrics.Enabled = true
				cfg.PolicyEngine.Metrics.Port = 0
			},
			expectErr: true,
			errMsg:    "invalid metrics.port",
		},
		{
			name: "metrics port conflicts with extproc port (TCP mode)",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Server.Mode = "tcp" // Port conflict only checked in TCP mode
				cfg.PolicyEngine.Metrics.Enabled = true
				cfg.PolicyEngine.Metrics.Port = 9001
				cfg.PolicyEngine.Server.ExtProcPort = 9001
			},
			expectErr: true,
			errMsg:    "metrics.port cannot be same as server.extproc_port",
		},
		{
			name: "metrics port conflicts with admin port",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.Metrics.Enabled = true
				cfg.PolicyEngine.Metrics.Port = 9002
				cfg.PolicyEngine.Admin.Enabled = true
				cfg.PolicyEngine.Admin.Port = 9002
			},
			expectErr: true,
			errMsg:    "metrics.port cannot be same as admin.port",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_ConfigMode tests config mode validation
func TestValidate_ConfigMode(t *testing.T) {
	tests := []struct {
		name      string
		mode      string
		expectErr bool
		errMsg    string
	}{
		{
			name:      "valid file mode",
			mode:      "file",
			expectErr: false,
		},
		{
			name:      "valid xds mode",
			mode:      "xds",
			expectErr: false,
		},
		{
			name:      "invalid mode",
			mode:      "invalid",
			expectErr: true,
			errMsg:    "invalid config_mode.mode",
		},
		{
			name:      "empty mode",
			mode:      "",
			expectErr: true,
			errMsg:    "invalid config_mode.mode",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.PolicyEngine.ConfigMode.Mode = tt.mode

			// For xds mode, set valid config
			if tt.mode == "xds" {
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
			}

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_FileConfig tests file config validation
func TestValidate_FileConfig(t *testing.T) {
	cfg := validConfig()
	cfg.PolicyEngine.ConfigMode.Mode = "file"
	cfg.PolicyEngine.FileConfig.Path = ""

	err := cfg.Validate()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "file_config.path is required")
}

// TestValidate_XDSConfig tests xDS configuration validation
func TestValidate_XDSConfig(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "xds enabled - invalid connect timeout",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 0
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
			},
			expectErr: true,
			errMsg:    "xds.connect_timeout must be positive",
		},
		{
			name: "xds enabled - invalid request timeout",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 0
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
			},
			expectErr: true,
			errMsg:    "xds.request_timeout must be positive",
		},
		{
			name: "xds enabled - invalid initial reconnect delay",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 0
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
			},
			expectErr: true,
			errMsg:    "xds.initial_reconnect_delay must be positive",
		},
		{
			name: "xds enabled - invalid max reconnect delay",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 0
			},
			expectErr: true,
			errMsg:    "xds.max_reconnect_delay must be positive",
		},
		{
			name: "xds enabled - keepalive time below controller MinTime",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.KeepaliveTime = 4 * time.Second
			},
			expectErr: true,
			errMsg:    "xds.keepalive_time must be at least 5s",
		},
		{
			name: "xds enabled - keepalive time at controller MinTime",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.KeepaliveTime = MinXDSKeepaliveTime
			},
			expectErr: false,
		},
		{
			name: "xds enabled - invalid keepalive timeout",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.KeepaliveTimeout = 0
			},
			expectErr: true,
			errMsg:    "xds.keepalive_timeout must be positive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_XDSTLSConfig tests xDS TLS configuration validation
func TestValidate_XDSTLSConfig(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "TLS disabled - no validation",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = false
			},
			expectErr: false,
		},
		{
			name: "TLS enabled - missing cert path",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = ""
				cfg.PolicyEngine.XDS.TLS.KeyPath = "/path/to/key"
				cfg.PolicyEngine.XDS.TLS.CAPath = "/path/to/ca"
			},
			expectErr: true,
			errMsg:    "xds.tls.cert_path is required",
		},
		{
			name: "TLS enabled - missing key path",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = "/path/to/cert"
				cfg.PolicyEngine.XDS.TLS.KeyPath = ""
				cfg.PolicyEngine.XDS.TLS.CAPath = "/path/to/ca"
			},
			expectErr: true,
			errMsg:    "xds.tls.key_path is required",
		},
		{
			name: "TLS enabled - missing CA path",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = "/path/to/cert"
				cfg.PolicyEngine.XDS.TLS.KeyPath = "/path/to/key"
				cfg.PolicyEngine.XDS.TLS.CAPath = ""
			},
			expectErr: true,
			errMsg:    "xds.tls.ca_path is required",
		},
		{
			name: "TLS enabled - valid config",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = "/path/to/cert"
				cfg.PolicyEngine.XDS.TLS.KeyPath = "/path/to/key"
				cfg.PolicyEngine.XDS.TLS.CAPath = "/path/to/ca"
				cfg.PolicyEngine.XDS.TLS.EcdhCurves = "X25519,P-256"
			},
			expectErr: false,
		},
		{
			name: "TLS enabled - PQC hybrid group opt-in",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = "/path/to/cert"
				cfg.PolicyEngine.XDS.TLS.KeyPath = "/path/to/key"
				cfg.PolicyEngine.XDS.TLS.CAPath = "/path/to/ca"
				cfg.PolicyEngine.XDS.TLS.EcdhCurves = "X25519MLKEM768,X25519,P-256"
			},
			expectErr: false,
		},
		{
			name: "TLS enabled - unsupported ecdh curve",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = "/path/to/cert"
				cfg.PolicyEngine.XDS.TLS.KeyPath = "/path/to/key"
				cfg.PolicyEngine.XDS.TLS.CAPath = "/path/to/ca"
				cfg.PolicyEngine.XDS.TLS.EcdhCurves = "not-a-curve"
			},
			expectErr: true,
			errMsg:    "xds.tls.ecdh_curves",
		},
		{
			name: "TLS enabled - unsupported cipher suite",
			setup: func(cfg *Config) {
				cfg.PolicyEngine.ConfigMode.Mode = "xds"
				cfg.PolicyEngine.XDS.ConnectTimeout = 10 * time.Second
				cfg.PolicyEngine.XDS.RequestTimeout = 5 * time.Second
				cfg.PolicyEngine.XDS.InitialReconnectDelay = 1 * time.Second
				cfg.PolicyEngine.XDS.MaxReconnectDelay = 60 * time.Second
				cfg.PolicyEngine.XDS.TLS.Enabled = true
				cfg.PolicyEngine.XDS.TLS.CertPath = "/path/to/cert"
				cfg.PolicyEngine.XDS.TLS.KeyPath = "/path/to/key"
				cfg.PolicyEngine.XDS.TLS.CAPath = "/path/to/ca"
				cfg.PolicyEngine.XDS.TLS.EcdhCurves = "X25519,P-256"
				cfg.PolicyEngine.XDS.TLS.Ciphers = "TLS_RSA_WITH_RC4_128_SHA"
			},
			expectErr: true,
			errMsg:    "xds.tls.ciphers",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_LoggingConfig tests logging configuration validation
func TestValidate_LoggingConfig(t *testing.T) {
	tests := []struct {
		name      string
		level     string
		format    string
		expectErr bool
		errMsg    string
	}{
		{
			name:      "valid debug level json format",
			level:     "debug",
			format:    "json",
			expectErr: false,
		},
		{
			name:      "valid info level text format",
			level:     "info",
			format:    "text",
			expectErr: false,
		},
		{
			name:      "valid warn level",
			level:     "warn",
			format:    "json",
			expectErr: false,
		},
		{
			name:      "valid error level",
			level:     "error",
			format:    "json",
			expectErr: false,
		},
		{
			name:      "invalid level",
			level:     "invalid",
			format:    "json",
			expectErr: true,
			errMsg:    "invalid logging.level",
		},
		{
			name:      "invalid format",
			level:     "info",
			format:    "xml",
			expectErr: true,
			errMsg:    "invalid logging.format",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			cfg.PolicyEngine.Logging.Level = tt.level
			cfg.PolicyEngine.Logging.Format = tt.format

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_TracingConfig tests tracing configuration validation
func TestValidate_TracingConfig(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "tracing disabled - no validation",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = false
			},
			expectErr: false,
		},
		{
			name: "tracing enabled - valid config",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.0
			},
			expectErr: false,
		},
		{
			name: "tracing enabled - missing endpoint",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = ""
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.0
			},
			expectErr: true,
			errMsg:    "tracing.endpoint is required",
		},
		{
			name: "tracing enabled - http protocol",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4318"
				cfg.TracingConfig.Protocol = TracingProtocolHTTP
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.0
			},
			expectErr: false,
		},
		{
			name: "tracing enabled - genai with no content budget",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.0
				cfg.TracingConfig.GenAI = GenAITracingConfig{Enabled: true, MaxContentBytes: 0}
			},
			expectErr: true,
			errMsg:    "tracing.genai.max_content_bytes must be positive",
		},
		{
			name: "tracing enabled - unknown protocol",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4318"
				cfg.TracingConfig.Protocol = "http/json"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.0
			},
			expectErr: true,
			errMsg:    `tracing.protocol must be "grpc" or "http"`,
		},
		{
			name: "tracing enabled - invalid batch timeout",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 0
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.0
			},
			expectErr: true,
			errMsg:    "tracing.batch_timeout must be positive",
		},
		{
			name: "tracing enabled - invalid max export batch size",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 0
				cfg.TracingConfig.SamplingRate = 1.0
			},
			expectErr: true,
			errMsg:    "tracing.max_export_batch_size must be positive",
		},
		{
			name: "tracing enabled - sampling rate zero",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 0
			},
			expectErr: true,
			errMsg:    "tracing.sampling_rate must be > 0.0 and <= 1.0",
		},
		{
			name: "tracing enabled - sampling rate exceeds 1.0",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 1.5
			},
			expectErr: true,
			errMsg:    "tracing.sampling_rate must be > 0.0 and <= 1.0",
		},
		{
			name: "tracing enabled - valid sampling rate 0.5",
			setup: func(cfg *Config) {
				cfg.TracingConfig.Enabled = true
				cfg.TracingConfig.Endpoint = "otel-collector:4317"
				cfg.TracingConfig.BatchTimeout = 1 * time.Second
				cfg.TracingConfig.MaxExportBatchSize = 512
				cfg.TracingConfig.SamplingRate = 0.5
			},
			expectErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestValidate_AnalyticsConfig tests analytics configuration validation
func TestValidate_AnalyticsConfig(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "analytics disabled - no validation",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = false
			},
			expectErr: false,
		},
		{
			name: "analytics enabled - valid UDS config (default)",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					Mode:                  "uds",
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: false,
		},
		{
			name: "analytics enabled - valid UDS config (empty mode defaults to uds)",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					Mode:                  "",
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: false,
		},
		{
			name: "analytics enabled - valid TCP config",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					Mode:                  "tcp",
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: false,
		},
		{
			name: "analytics enabled - invalid mode",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					Mode:                  "invalid",
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: true,
			errMsg:    "mode must be 'uds' or 'tcp'",
		},
		{
			// Backward compat: an existing config that already sets a custom port
			// (the deprecated ServerPort override) must keep working, not error.
			name: "analytics enabled - deprecated server_port override still accepted (backward compat)",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					Mode:                  "tcp",
					ServerPort:            9099,
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: false,
		},
		{
			name: "analytics enabled - deprecated server_port override out of range still errors",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					Mode:                  "tcp",
					ServerPort:            70000,
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: true,
			errMsg:    "server_port must be between 1 and 65535",
		},
		{
			name: "analytics enabled - invalid shutdown timeout",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       0,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: true,
			errMsg:    "shutdown_timeout must be positive",
		},
		{
			name: "analytics enabled - invalid max message size",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 0,
					ExtProcMaxHeaderLimit: 8192,
				}
			},
			expectErr: true,
			errMsg:    "max_message_size must be positive",
		},
		{
			name: "analytics enabled - invalid max header limit",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 0,
				}
			},
			expectErr: true,
			errMsg:    "max_header_limit must be positive",
		},
		{
			name: "analytics enabled - max header limit exceeds uint32",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: math.MaxInt,
				}
			},
			expectErr: true,
			errMsg:    "max_header_limit must be <=",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidate_AnalyticsPayloadMigration(t *testing.T) {
	setValidAnalyticsALS := func(cfg *Config) {
		cfg.Analytics.Enabled = true // a consumer being on makes the collector implicit
		cfg.Collector.Server = AccessLogsServiceConfig{
			Mode:                  "uds",
			ShutdownTimeout:       600 * time.Second,
			ExtProcMaxMessageSize: 1000000,
			ExtProcMaxHeaderLimit: 8192,
		}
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
			setValidAnalyticsALS(cfg)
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

// TestValidate_AnalyticsPayloadMigration_SkippedWhenAnalyticsDisabled guards
// against a stale analytics.allow_payloads left over from a disabled analytics
// setup silently turning on body capture for an unrelated consumer (traffic
// logging) enabled later. The deprecated capture aliases belong to analytics, so
// they must only be honored while analytics itself is enabled.
func TestValidate_AnalyticsPayloadMigration_SkippedWhenAnalyticsDisabled(t *testing.T) {
	cfg := validConfig()
	cfg.Analytics.Enabled = false
	cfg.TrafficLogging.Enabled = true // an unrelated consumer activates the collector
	cfg.Analytics.AllowPayloads = true

	err := cfg.Validate()
	require.NoError(t, err)
	assert.False(t, cfg.Collector.RequestBody)
	assert.False(t, cfg.Collector.ResponseBody)
}

// TestValidate_AnalyticsTransportMigration_SkippedWhenAnalyticsDisabled guards
// against a stale analytics.access_logs_service override left over from a disabled
// analytics setup silently reconfiguring the transport for an unrelated consumer
// (traffic logging) enabled later. The deprecated transport alias belongs to
// analytics, so it must only be honored while analytics itself is enabled.
func TestValidate_AnalyticsTransportMigration_SkippedWhenAnalyticsDisabled(t *testing.T) {
	cfg := validConfig()
	cfg.Analytics.Enabled = false
	cfg.TrafficLogging.Enabled = true // an unrelated consumer activates the collector
	cfg.Analytics.AccessLogsServiceCfg = AccessLogsServiceConfig{
		Mode:                  "uds",
		ShutdownTimeout:       600 * time.Second,
		ExtProcMaxMessageSize: 1000000,
		ExtProcMaxHeaderLimit: 8192,
	}

	err := cfg.Validate()
	require.NoError(t, err)
	assert.Equal(t, defaultAccessLogsServiceConfig(), cfg.Collector.Server)
}

// TestValidate_CollectorPrerequisite verifies that enabling a consumer (analytics,
// traffic logging) without the collector auto-enables the collector (a
// backward-compat soft prerequisite) rather than failing.
// TestIsCollectorEnabled covers the implicit collector: it is active iff a consumer
// (analytics or traffic logging) is enabled, and off otherwise.
func TestIsCollectorEnabled(t *testing.T) {
	t.Run("no consumers -> off", func(t *testing.T) {
		cfg := validConfig()
		cfg.Analytics.Enabled = false
		cfg.TrafficLogging.Enabled = false
		assert.False(t, cfg.IsCollectorEnabled())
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

func TestValidate_TrafficLoggingMaxPayloadSize(t *testing.T) {
	cfg := validConfig()
	cfg.TrafficLogging.Enabled = true
	cfg.TrafficLogging.MaxPayloadSize = -1
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "traffic_logging.max_payload_size")
}

func TestValidate_CorrelationStoreConfig(t *testing.T) {
	t.Run("not validated when collector disabled", func(t *testing.T) {
		cfg := validConfig()
		cfg.Collector.CorrelationStore.Capacity = 0
		require.NoError(t, cfg.Validate())
	})

	t.Run("capacity must be positive when collector enabled", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		cfg.Collector.CorrelationStore.Capacity = 0
		err := cfg.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "collector.correlation_store.capacity")
	})

	t.Run("ttl must be positive when collector enabled", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		cfg.Collector.CorrelationStore.TTL = 0
		err := cfg.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "collector.correlation_store.ttl")
	})

	t.Run("shards must be positive when collector enabled", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		cfg.Collector.CorrelationStore.Shards = 0
		err := cfg.Validate()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "collector.correlation_store.shards")
	})

	t.Run("valid correlation config with collector enabled", func(t *testing.T) {
		cfg := validConfig()
		cfg.Analytics.Enabled = true
		cfg.Analytics.EnabledPublishers = []string{}
		require.NoError(t, cfg.Validate())
	})
}

func TestValidate_TrafficLogging(t *testing.T) {
	t.Run("exclude_fields set -> valid", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		cfg.TrafficLogging.ExcludeFields = []string{"requestBody"}
		require.NoError(t, cfg.Validate())
	})

	t.Run("enabled activates the collector", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		require.NoError(t, cfg.Validate())
		assert.True(t, cfg.IsCollectorEnabled())
	})

	t.Run("body toggle without matching collector capture -> valid but warns", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		cfg.TrafficLogging.RequestBody = true
		cfg.Collector.RequestBody = false
		require.NoError(t, cfg.Validate(), "misconfiguration is a warning, not a hard error")
	})

	t.Run("properties set", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = true
		cfg.TrafficLogging.Properties = map[string]string{
			"env":     "prod",
			"apiName": "$ctx:api.name",
		}
		require.NoError(t, cfg.Validate())
	})

	t.Run("properties set while disabled -> valid but warns (no effect)", func(t *testing.T) {
		cfg := validConfig()
		cfg.TrafficLogging.Enabled = false
		cfg.TrafficLogging.Properties = map[string]string{"env": "prod"}
		require.NoError(t, cfg.Validate(), "misconfiguration is a warning, not a hard error")
	})
}

// TestValidate_AnalyticsPublishers tests analytics publisher validation
func TestValidate_AnalyticsPublishers(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*Config)
		expectErr bool
		errMsg    string
	}{
		{
			name: "no publishers enabled",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
				cfg.Analytics.EnabledPublishers = []string{}
			},
			expectErr: false,
		},
		{
			name: "unknown publisher type",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
				cfg.Analytics.EnabledPublishers = []string{"unknown"}
			},
			expectErr: true,
			errMsg:    "unknown publisher type",
		},
		{
			name: "moesif publisher - missing application_id",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
				cfg.Analytics.EnabledPublishers = []string{"moesif"}
				cfg.Analytics.Publishers.Moesif.ApplicationID = ""
			},
			expectErr: true,
			errMsg:    "application_id is required",
		},
		{
			name: "moesif publisher - invalid publish_interval",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
				cfg.Analytics.EnabledPublishers = []string{"moesif"}
				cfg.Analytics.Publishers.Moesif.ApplicationID = "test-app-id"
				cfg.Analytics.Publishers.Moesif.PublishInterval = -1
			},
			expectErr: true,
			errMsg:    "publish_interval must be > 0",
		},
		{
			name: "moesif publisher - invalid base_url",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
				cfg.Analytics.EnabledPublishers = []string{"moesif"}
				cfg.Analytics.Publishers.Moesif.ApplicationID = "test-app-id"
				cfg.Analytics.Publishers.Moesif.PublishInterval = 5
				cfg.Analytics.Publishers.Moesif.BaseURL = "not-a-url"
			},
			expectErr: true,
			errMsg:    "must be a valid URL",
		},
		{
			name: "moesif publisher - valid config",
			setup: func(cfg *Config) {
				cfg.Analytics.Enabled = true
				cfg.Collector.Server = AccessLogsServiceConfig{
					ShutdownTimeout:       600 * time.Second,
					ExtProcMaxMessageSize: 1000000,
					ExtProcMaxHeaderLimit: 8192,
				}
				cfg.Analytics.EnabledPublishers = []string{"moesif"}
				cfg.Analytics.Publishers.Moesif.ApplicationID = "test-app-id"
				cfg.Analytics.Publishers.Moesif.BaseURL = "https://api.moesif.net"
				cfg.Analytics.Publishers.Moesif.PublishInterval = 5
			},
			expectErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.setup(cfg)

			err := cfg.Validate()
			if tt.expectErr {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// TestLoad_ValidConfigFile tests loading a valid configuration file
func TestLoad_ValidConfigFile(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.server]
extproc_port = 9001

[policy_engine.admin]
enabled = true
port = 9002
allowed_ips = ["127.0.0.1"]

[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "configs/policy-chains.yaml"

[policy_engine.logging]
level = "info"
format = "json"
`
	err := os.WriteFile(configPath, []byte(configContent), 0644)
	require.NoError(t, err)

	cfg, err := Load(configPath)
	require.NoError(t, err)
	assert.NotNil(t, cfg)
	assert.Equal(t, 9001, cfg.PolicyEngine.Server.ExtProcPort)
	assert.Equal(t, 9002, cfg.PolicyEngine.Admin.Port)
	assert.True(t, cfg.PolicyEngine.Admin.Enabled)
}

// TestLoad_TokenResolvesFromEnv verifies the {{ env }} interpolation path: a config
// value written as a token is resolved from the environment at load time.
// Raising a body ceiling must carry the ext_proc message limits up with it. An operator
// who raises request_body.max_decompressed_bytes and says nothing about the message limits
// should get a working gateway, not a startup error demanding they restate two more
// settings — the failure mode a non-zero default in defaultConfig produced, since Load
// starts from that config and a default is indistinguishable from a stated value.
func TestLoad_RaisedBodyCeilingDerivesMessageLimits(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	const raised = 50 * 1024 * 1024
	// Deliberately no [policy_engine.server] max_recv_msg_bytes / max_send_msg_bytes.
	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"

[policy_engine.request_body]
max_decompressed_bytes = 52428800
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err, "a raised ceiling with no message limits stated must load")

	assert.Equal(t, int64(raised), cfg.PolicyEngine.RequestBody.MaxDecompressedBytes)

	want := int64(raised) + ExtProcMessageOverheadBytes
	assert.Equal(t, want, cfg.PolicyEngine.Server.MaxRecvMsgBytes,
		"the receive limit must follow the raised ceiling")
	assert.Equal(t, want, cfg.PolicyEngine.Server.MaxSendMsgBytes,
		"and so must the send limit — both directions carry both bodies")

	// The response ceiling was left at its default, so it must not have dragged the
	// requirement back down: the requirement comes from the *larger* of the two.
	assert.Equal(t, DefaultMaxDecompressedBytes, cfg.PolicyEngine.ResponseBody.MaxDecompressedBytes)
	assert.Equal(t, want, cfg.PolicyEngine.RequiredExtProcMessageBytes())
}

// An explicitly configured message limit is preserved, never overwritten by the
// derivation — the derivation fills a gap, it does not take the setting over.
func TestLoad_ExplicitMessageLimitsArePreserved(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	// Both stated, and comfortably above the default ceiling's requirement.
	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"

[policy_engine.server]
max_recv_msg_bytes = 99000000
max_send_msg_bytes = 88000000
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.Equal(t, int64(99000000), cfg.PolicyEngine.Server.MaxRecvMsgBytes)
	assert.Equal(t, int64(88000000), cfg.PolicyEngine.Server.MaxSendMsgBytes)
}

func TestLoad_TokenResolvesFromEnv(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")
	configContent := `
[policy_engine.logging]
level = '{{ env "APIP_GW_POLICY_ENGINE_LOGGING_LEVEL" "info" }}'
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	t.Setenv("APIP_GW_POLICY_ENGINE_LOGGING_LEVEL", "debug")
	cfg, err := Load(configPath)
	require.NoError(t, err)
	assert.Equal(t, "debug", cfg.PolicyEngine.Logging.Level)
}

// TestLoad_EnvDoesNotOverrideWithoutToken verifies the removed koanf APIP_GW_ prefix
// override no longer applies: an APIP_GW_* variable has no effect on a token-free key.
func TestLoad_EnvDoesNotOverrideWithoutToken(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")
	configContent := `
[policy_engine.logging]
level = "info"
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	t.Setenv("APIP_GW_POLICY_ENGINE_LOGGING_LEVEL", "debug")
	cfg, err := Load(configPath)
	require.NoError(t, err)
	assert.Equal(t, "info", cfg.PolicyEngine.Logging.Level, "APIP_GW_ env must not override a token-free key")
}

// TestLoad_NoFiles verifies the fail-closed contract: with no config file path,
// Load must error rather than silently run on built-in defaults.
func TestLoad_NoFiles(t *testing.T) {
	cfg, err := Load()
	require.Error(t, err, "Load must require at least one config file path")
	assert.Nil(t, cfg)
}

// TestLoad_EmptyPath verifies that an empty-string path is treated as an invalid
// file (fail closed), not as a request to run on defaults.
func TestLoad_EmptyPath(t *testing.T) {
	cfg, err := Load("")
	assert.Error(t, err)
	assert.Nil(t, cfg)
}

// TestLoad_NonExistentFile tests loading a non-existent file
func TestLoad_NonExistentFile(t *testing.T) {
	cfg, err := Load("/nonexistent/path/config.yaml")
	assert.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "failed to load config file")
}

// TestLoad_InvalidYAML tests loading an invalid YAML file
func TestLoad_InvalidYAML(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.yaml")

	invalidYAML := `
policy_engine:
  server:
    extproc_port: "not a number"  # Invalid - should be int
    - invalid yaml structure
`
	err := os.WriteFile(configPath, []byte(invalidYAML), 0644)
	require.NoError(t, err)

	cfg, err := Load(configPath)
	assert.Error(t, err)
	assert.Nil(t, cfg)
}

// TestLoad_InvalidConfig tests loading a file with invalid configuration
func TestLoad_InvalidConfig(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	// Use an invalid server mode to trigger validation error
	invalidConfig := `
[policy_engine.server]
mode = "invalid"
extproc_port = 9001

[policy_engine.admin]
enabled = true
port = 9002
allowed_ips = ["127.0.0.1"]

[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "configs/policy-chains.yaml"

[policy_engine.logging]
level = "info"
format = "json"
`
	err := os.WriteFile(configPath, []byte(invalidConfig), 0644)
	require.NoError(t, err)

	cfg, err := Load(configPath)
	assert.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "invalid configuration")
}

// TestLoad_RawConfigPopulated tests that RawConfig is populated after loading
func TestLoad_RawConfigPopulated(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.server]
extproc_port = 9001

[policy_engine.admin]
enabled = true
port = 9002
allowed_ips = ["127.0.0.1"]

[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "configs/policy-chains.yaml"

[policy_engine.logging]
level = "info"
format = "json"

[policy_configurations]
custom_key = "custom_value"
`
	err := os.WriteFile(configPath, []byte(configContent), 0644)
	require.NoError(t, err)

	cfg, err := Load(configPath)
	require.NoError(t, err)
	assert.NotNil(t, cfg.PolicyEngine.RawConfig)
	assert.NotEmpty(t, cfg.PolicyEngine.RawConfig)
}

// TestDefaultConfig tests that default configuration is valid
func TestDefaultConfig(t *testing.T) {
	cfg := defaultConfig()
	err := cfg.Validate()
	assert.NoError(t, err)
}

// The ext_proc gRPC server carries every request and response body, so its message
// limits have to be coherent with the body ceilings. Incoherent config must stop the
// process at startup rather than fail mid-request with ResourceExhausted, which on live
// traffic looks like a gateway fault instead of a setting that needs changing.
func TestValidate_ExtProcMessageLimits(t *testing.T) {
	baseline := func() *Config {
		c := defaultConfig()
		c.PolicyEngine.Server.Mode = "uds"
		return c
	}

	t.Run("defaults are coherent with the default ceilings", func(t *testing.T) {
		c := baseline()
		// defaultConfig leaves both message limits zero on purpose, so this is the
		// derivation running — not a default that happens to agree with the ceiling.
		require.Zero(t, c.PolicyEngine.Server.MaxRecvMsgBytes)
		require.Zero(t, c.PolicyEngine.Server.MaxSendMsgBytes)

		require.NoError(t, c.Validate())
		want := DefaultMaxDecompressedBytes + ExtProcMessageOverheadBytes
		assert.Equal(t, want, c.PolicyEngine.Server.MaxRecvMsgBytes)
		assert.Equal(t, want, c.PolicyEngine.Server.MaxSendMsgBytes)
		assert.Equal(t, DefaultMaxConcurrentStreams, c.PolicyEngine.Server.MaxConcurrentStreams)
	})

	// Unset derives rather than rejects, so a Config built in code stays usable and an
	// operator who raises a body ceiling need not restate the message limits.
	t.Run("unset limits are derived from the ceilings", func(t *testing.T) {
		c := baseline()
		c.PolicyEngine.RequestBody.MaxDecompressedBytes = 50 * 1024 * 1024
		c.PolicyEngine.Server.MaxRecvMsgBytes = 0
		c.PolicyEngine.Server.MaxSendMsgBytes = 0
		c.PolicyEngine.Server.MaxConcurrentStreams = 0

		require.NoError(t, c.Validate())
		want := int64(50*1024*1024) + ExtProcMessageOverheadBytes
		assert.Equal(t, want, c.PolicyEngine.Server.MaxRecvMsgBytes)
		assert.Equal(t, want, c.PolicyEngine.Server.MaxSendMsgBytes)
		assert.Equal(t, DefaultMaxConcurrentStreams, c.PolicyEngine.Server.MaxConcurrentStreams)
	})

	// Both directions are sized off the *larger* ceiling, because each carries request
	// and response bodies alike: the engine receives a request body and may return a
	// mutated one, then receives a response body and may return a mutated one.
	t.Run("the larger ceiling sets the requirement for both directions", func(t *testing.T) {
		c := baseline()
		c.PolicyEngine.RequestBody.MaxDecompressedBytes = 2 * 1024 * 1024
		c.PolicyEngine.ResponseBody.MaxDecompressedBytes = 40 * 1024 * 1024

		assert.Equal(t, int64(40*1024*1024)+ExtProcMessageOverheadBytes,
			c.PolicyEngine.RequiredExtProcMessageBytes())
	})

	for name, mutate := range map[string]func(*Config){
		"recv below the ceiling": func(c *Config) {
			c.PolicyEngine.Server.MaxRecvMsgBytes = DefaultMaxDecompressedBytes
		},
		"send below the ceiling": func(c *Config) {
			c.PolicyEngine.Server.MaxSendMsgBytes = DefaultMaxDecompressedBytes
		},
		// An explicit limit is honoured, not raised to fit: an operator who states one
		// below the ceiling has two settings that disagree and must be told which.
		"explicit recv below a raised ceiling": func(c *Config) {
			c.PolicyEngine.ResponseBody.MaxDecompressedBytes = 100 * 1024 * 1024
			c.PolicyEngine.Server.MaxRecvMsgBytes = DefaultMaxDecompressedBytes + ExtProcMessageOverheadBytes
		},
		"explicit send below a raised ceiling": func(c *Config) {
			c.PolicyEngine.ResponseBody.MaxDecompressedBytes = 100 * 1024 * 1024
			c.PolicyEngine.Server.MaxSendMsgBytes = DefaultMaxDecompressedBytes + ExtProcMessageOverheadBytes
		},
	} {
		t.Run("rejected: "+name, func(t *testing.T) {
			c := baseline()
			mutate(c)
			err := c.Validate()
			require.Error(t, err)
			// The error has to name the two settings that disagree, or the operator is
			// left guessing which of them to change.
			assert.Regexp(t, `max_(recv|send)_msg_bytes is \d+, which is below the \d+ required`, err.Error())
		})
	}
}

// The fault-flow-for-upstream-errors flag must be off when nothing configures it. This is
// the assertion that protects the shipped behaviour: every previous generation of this
// gateway ran an upstream error through the response policies, so a config file that says
// nothing must keep doing that.
func TestLoad_HandleUpstreamFaultsDefaultsOff(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	// Deliberately no [policy_engine.fault_policies] section at all.
	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.False(t, cfg.PolicyEngine.FaultPolicies.HandleUpstreamFaults,
		"an unconfigured deployment must keep upstream errors on the response policies")
}

// And it must actually load when set — a flag nothing reads is worse than no flag, since it
// looks configured and changes nothing.
func TestLoad_HandleUpstreamFaultsOptIn(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"

[policy_engine.fault_policies]
handle_upstream_faults = true
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.True(t, cfg.PolicyEngine.FaultPolicies.HandleUpstreamFaults,
		"policy_engine.fault_policies.handle_upstream_faults must reach the engine")
}

// The traffic log template keys and the collector header keys load empty or false when a
// config file leaves them out, and load the values a config file sets.
func TestLoad_TrafficLogTemplateAndCollectorHeaderKeys(t *testing.T) {
	const base = `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"
`
	load := func(t *testing.T, extra string) *Config {
		t.Helper()
		configPath := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(configPath, []byte(base+extra), 0644))
		cfg, err := Load(configPath)
		require.NoError(t, err)
		return cfg
	}

	t.Run("left out", func(t *testing.T) {
		cfg := load(t, "")

		assert.Empty(t, cfg.TrafficLogging.Template)
		assert.False(t, cfg.Collector.RequestHeaders)
		assert.False(t, cfg.Collector.ResponseHeaders)
	})

	t.Run("set", func(t *testing.T) {
		cfg := load(t, `
[collector]
request_headers = true
response_headers = true

[traffic_logging]
template = '''{"api": "$ctx:api.name"}'''
`)

		assert.Equal(t, `{"api": "$ctx:api.name"}`, cfg.TrafficLogging.Template)
		assert.True(t, cfg.Collector.RequestHeaders)
		assert.True(t, cfg.Collector.ResponseHeaders)
	})
}

// captureLogs redirects the package-level slog default into a buffer for the duration of the
// test, restoring the previous logger afterwards.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// A template set while traffic logging is disabled has no effect, which is reported once.
func TestValidateTrafficLoggingConfig_TemplateWhileDisabled(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		logs := captureLogs(t)
		cfg := &Config{TrafficLogging: TrafficLoggingConfig{Template: `{"a":1}`}}

		require.NoError(t, cfg.validateTrafficLoggingConfig())

		want := "traffic_logging.template is set but traffic_logging.enabled is false; the template has no effect"
		assert.Equal(t, 1, strings.Count(logs.String(), "level=WARN"), logs.String())
		assert.Contains(t, logs.String(), "level=WARN msg="+strconv.Quote(want))
	})

	t.Run("not set", func(t *testing.T) {
		logs := captureLogs(t)
		cfg := &Config{TrafficLogging: TrafficLoggingConfig{}}

		require.NoError(t, cfg.validateTrafficLoggingConfig())

		assert.Empty(t, logs.String())
	})
}

// loadTrafficLogging loads a config file made of a minimal base and extra TOML, and returns what
// Load returns.
func loadTrafficLogging(t *testing.T, extra string) (*Config, error) {
	t.Helper()
	const base = `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"
`
	configPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(configPath, []byte(base+extra), 0o644))
	return Load(configPath)
}

// A template kept in a file is read with a {{ file }} token, like any other config string. The
// file's content is used as it is: a {{ ... }} inside it is not interpolated.
func TestLoad_TemplateFromAFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(configinterpolate.EnvFileSourceAllowlist, dir)
	const content = `{"api":"$ctx:api.name","service":"{{ env \"SERVICE\" }}"}`
	path := filepath.Join(dir, "traffic-log-template.json")
	require.NoError(t, os.WriteFile(path, []byte(content+"\n"), 0o600))

	cfg, err := loadTrafficLogging(t, "[traffic_logging]\nenabled = true\ntemplate = '{{ file \""+path+"\" }}'\n")

	require.NoError(t, err)
	assert.Equal(t, content, cfg.TrafficLogging.Template)
}

// Validate does not check the template's content: the template parser checks that when the
// publisher is built.
func TestLoad_TemplateContentIsNotCheckedHere(t *testing.T) {
	deep := strings.Repeat(`{"a":`, 70) + "1" + strings.Repeat("}", 70)

	tests := []struct{ name, extra string }{
		{"a valid template", "template = '''{\"api\":\"$ctx:api.name\"}'''\n"},
		{"invalid JSON", "template = '''{\"a\":'''\n"},
		{"a top level that is not an object", "template = '''[\"a\"]'''\n"},
		{"a repeated key", "template = '''{\"a\":1,\"a\":2}'''\n"},
		{"nesting that is too deep", "template = '''" + deep + "'''\n"},
		{"a value that does not compile", "template = '''{\"method\":\"$ctx:request.methd\"}'''\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadTrafficLogging(t, "[traffic_logging]\nenabled = true\n"+tt.extra)

			require.NoError(t, err)
		})
	}
}

func TestDefaultConfig_Health(t *testing.T) {
	h := defaultConfig().PolicyEngine.Health

	assert.Equal(t, 3*time.Second, h.CacheTTL)
	assert.Equal(t, 5*time.Minute, h.XDSConnection.Grace)
	assert.Equal(t, 2*time.Second, h.PythonExecutor.CheckTimeout)
}

func TestLoad_HealthDefaultsWhenUnconfigured(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.Equal(t, defaultConfig().PolicyEngine.Health, cfg.PolicyEngine.Health)
}

func TestLoad_HealthOverrides(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"

[policy_engine.health]
cache_ttl = "7s"

[policy_engine.health.xds_connection]
grace = "60s"

[policy_engine.health.python_executor]
check_timeout = "1s"
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	h := cfg.PolicyEngine.Health
	assert.Equal(t, 7*time.Second, h.CacheTTL)
	assert.Equal(t, 60*time.Second, h.XDSConnection.Grace)
	assert.Equal(t, time.Second, h.PythonExecutor.CheckTimeout)
}

func writeHealthTestConfig(t *testing.T, extra string) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.toml")
	content := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"
` + extra
	require.NoError(t, os.WriteFile(configPath, []byte(content), 0644))
	return configPath
}

func TestLoad_HealthRejectsUnknownKeys(t *testing.T) {
	tests := []struct {
		name      string
		extra     string
		wantError string
	}{
		{
			name: "unknown key in the health table",
			extra: `
[policy_engine.health]
xds_grace = "60s"
`,
			wantError: `policy_engine.health: unknown key "xds_grace"`,
		},
		{
			name: "dependency setting given at the top of the health table",
			extra: `
[policy_engine.health]
check_timeout = "1s"
`,
			wantError: `policy_engine.health: unknown key "check_timeout"`,
		},
		{
			name: "unknown key set through an env token",
			extra: `
[policy_engine.health]
xds_grace = '{{ env "APIP_GW_PE_HEALTH_TEST_UNSET_GRACE" "60s" }}'
`,
			wantError: `policy_engine.health: unknown key "xds_grace"`,
		},
		{
			name: "dependency setting given both at the top and in its sub-table",
			extra: `
[policy_engine.health]
check_timeout = "1s"

[policy_engine.health.python_executor]
check_timeout = "1s"
`,
			wantError: `policy_engine.health: unknown key "check_timeout"`,
		},
		{
			name: "unknown key under xds_connection",
			extra: `
[policy_engine.health.xds_connection]
grase = "60s"
`,
			wantError: `policy_engine.health.xds_connection: unknown key "grase"`,
		},
		{
			name: "unknown key under python_executor",
			extra: `
[policy_engine.health.python_executor]
check_timeout = "1s"
timeout = "1s"
`,
			wantError: `policy_engine.health.python_executor: unknown key "timeout"`,
		},
		{
			name: "first unknown key is reported in a stable order",
			extra: `
[policy_engine.health.xds_connection]
zeta = 1
alpha = 2
`,
			wantError: `policy_engine.health.xds_connection: unknown key "alpha"`,
		},
		{
			name: "dependency table given as a value",
			extra: `
[policy_engine.health]
xds_connection = "5m"
`,
			wantError: "policy_engine.health.xds_connection must be a table",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeHealthTestConfig(t, tt.extra))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantError)
		})
	}
}

func TestLoad_HealthKeyChecksIgnoreOtherComponents(t *testing.T) {
	// The gateway configuration file is shared; settings for other components,
	// including their own unknown health keys, never fail the policy engine.
	cfg, err := Load(writeHealthTestConfig(t, `
[controller.health]
check_timeout = "2s"
startup_wait = "5m"
xds_grace = "5m"

[controller.health.database]
faliure_ratio = 0.5

[router.health]
allowed_clients = "127.0.0.1,::1"
check_timeout = "2s"

[policy_engine.health]
cache_ttl = "4s"

[policy_engine.health.xds_connection]

[policy_engine.health.python_executor]
check_timeout = "1s"
`))
	require.NoError(t, err)

	h := cfg.PolicyEngine.Health
	assert.Equal(t, 4*time.Second, h.CacheTTL)
	assert.Equal(t, 5*time.Minute, h.XDSConnection.Grace)
	assert.Equal(t, time.Second, h.PythonExecutor.CheckTimeout)
}

func TestValidate_HealthConfig(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(h *HealthConfig)
		wantError string
	}{
		{
			name:   "defaults are valid",
			mutate: func(h *HealthConfig) {},
		},
		{
			name:      "zero python_executor check_timeout",
			mutate:    func(h *HealthConfig) { h.PythonExecutor.CheckTimeout = 0 },
			wantError: "policy_engine.health.python_executor.check_timeout must be > 0",
		},
		{
			name:      "negative python_executor check_timeout",
			mutate:    func(h *HealthConfig) { h.PythonExecutor.CheckTimeout = -time.Second },
			wantError: "policy_engine.health.python_executor.check_timeout must be > 0",
		},
		{
			name:      "zero cache_ttl",
			mutate:    func(h *HealthConfig) { h.CacheTTL = 0 },
			wantError: "policy_engine.health.cache_ttl must be > 0",
		},
		{
			name:      "negative cache_ttl",
			mutate:    func(h *HealthConfig) { h.CacheTTL = -time.Second },
			wantError: "policy_engine.health.cache_ttl must be > 0",
		},
		{
			name:      "zero xds_connection grace",
			mutate:    func(h *HealthConfig) { h.XDSConnection.Grace = 0 },
			wantError: "policy_engine.health.xds_connection.grace must be > 0",
		},
		{
			name:      "negative xds_connection grace",
			mutate:    func(h *HealthConfig) { h.XDSConnection.Grace = -time.Minute },
			wantError: "policy_engine.health.xds_connection.grace must be > 0",
		},
		{
			name:   "python_executor check_timeout at default probe timeout is accepted",
			mutate: func(h *HealthConfig) { h.PythonExecutor.CheckTimeout = 5 * time.Second },
		},
		{
			name:   "python_executor check_timeout above default probe timeout is accepted",
			mutate: func(h *HealthConfig) { h.PythonExecutor.CheckTimeout = 30 * time.Second },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.mutate(&cfg.PolicyEngine.Health)

			err := cfg.Validate()
			if tt.wantError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantError)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidate_HealthConfigWarnsWhenPythonExecutorTimeoutReachesProbeTimeout(t *testing.T) {
	tests := []struct {
		name     string
		timeout  time.Duration
		wantWarn bool
	}{
		{name: "below the probe timeout", timeout: 2 * time.Second},
		{name: "at the probe timeout", timeout: 5 * time.Second, wantWarn: true},
		{name: "above the probe timeout", timeout: 30 * time.Second, wantWarn: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			cfg := validConfig()
			cfg.PolicyEngine.Health.PythonExecutor.CheckTimeout = tt.timeout
			require.NoError(t, cfg.validateHealthConfig())

			if tt.wantWarn {
				assert.Contains(t, logs.String(), "level=WARN")
				assert.Contains(t, logs.String(), "policy_engine.health.python_executor.check_timeout")
			} else {
				assert.Empty(t, logs.String())
			}
		})
	}
}

// GenAI spans are on whenever tracing is; content capture is opt-in.
func TestDefaultConfig_GenAITracing(t *testing.T) {
	genai := defaultConfig().TracingConfig.GenAI
	assert.True(t, genai.Enabled)
	assert.False(t, genai.CaptureContent)
	assert.Equal(t, 16384, genai.MaxContentBytes)
}

// The policy engine reads [redis], the Redis it shares with the controller.
func TestLoad_RedisSection(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.toml")
	configContent := `
[redis]
enabled = true
address = "redis:6379"

[redis.tls]
enabled = true
server_name = "redis.internal"
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)
	assert.True(t, cfg.Redis.Enabled)
	assert.Equal(t, "redis:6379", cfg.Redis.Address)
	assert.Equal(t, "{apip}:", cfg.Redis.KeyPrefix)
	assert.Equal(t, counterstore.TLSConfig{Enabled: true, ServerName: "redis.internal"}, cfg.Redis.TLS)

	missingCA := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(configPath, []byte(configContent+"ca_file = \""+missingCA+"\"\n"), 0644))
	_, err = Load(configPath)
	assert.ErrorContains(t, err, "redis.tls.ca_file", "a CA file that cannot be read stops the start")

	empty := filepath.Join(t.TempDir(), "empty.toml")
	require.NoError(t, os.WriteFile(empty, nil, 0644))
	defaults, err := Load(empty)
	require.NoError(t, err)
	assert.Equal(t, counterstore.DefaultConfig(), defaults.Redis)

	require.NoError(t, os.WriteFile(configPath, []byte("[redis]\nenabled = true\naddress = \"\"\n"), 0644))
	_, err = Load(configPath)
	assert.ErrorContains(t, err, "redis.address is required")
}

// LLM errors are OpenAI-shaped unless a deployment says otherwise, so a config that says
// nothing gets them.
func TestLoad_LLMErrorsOpenAIFormatByDefault(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	// Deliberately no [policy_engine.llm_errors] section at all.
	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.True(t, cfg.PolicyEngine.LLMErrors.EnableOpenAIFormat,
		"an unconfigured deployment renders LLM errors in the OpenAI envelope")
}

// A [policy_engine.llm_errors] table that sets nothing keeps the default rather than reading as
// false: the default is not the zero value, so this is the case that could lose it.
func TestLoad_LLMErrorsEmptyTableKeepsTheDefault(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"

[policy_engine.llm_errors]
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.True(t, cfg.PolicyEngine.LLMErrors.EnableOpenAIFormat,
		"an empty llm_errors table must not turn the envelope off")
}

// A deployment whose LLM clients parse the policies' own bodies can switch the envelope off.
func TestLoad_LLMErrorsOpenAIFormatOptOut(t *testing.T) {
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "config.toml")

	configContent := `
[policy_engine.config_mode]
mode = "file"

[policy_engine.file_config]
path = "/tmp/policies.yaml"

[policy_engine.llm_errors]
enable_openai_format = false
`
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	cfg, err := Load(configPath)
	require.NoError(t, err)

	assert.False(t, cfg.PolicyEngine.LLMErrors.EnableOpenAIFormat,
		"policy_engine.llm_errors.enable_openai_format = false must reach the engine")
}

// policy_engine.debug_socket.enabled defaults to true, so it must read true both when the key is
// missing and when its table is present but empty, and false only when an operator sets it so.
func TestLoad_DebugSocket(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		want     bool
	}{
		{name: "key missing", contents: "", want: true},
		{name: "empty debug_socket table", contents: "[policy_engine.debug_socket]\n", want: true},
		{name: "explicitly true", contents: "[policy_engine.debug_socket]\nenabled = true\n", want: true},
		{name: "explicitly false", contents: "[policy_engine.debug_socket]\nenabled = false\n", want: false},
		{name: "the controller has its own key", contents: "[controller.debug_socket]\nenabled = false\n", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := filepath.Join(t.TempDir(), "config.toml")
			require.NoError(t, os.WriteFile(configPath, []byte(tt.contents), 0o644))

			cfg, err := Load(configPath)
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.PolicyEngine.DebugSocket.Enabled)
		})
	}
}
