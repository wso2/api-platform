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

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"

	"github.com/wso2/api-platform/gateway/common/counterstore"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/counters"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/kernel"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
)

// The counter stream goes to the xDS server with the xDS timeouts and reconnect delays;
// its reconnect delay is capped, so a resent report arrives while it is still remembered.
func TestNewCounterSyncer_UsesXDSTimeouts(t *testing.T) {
	cfg := &config.Config{}
	cfg.PolicyEngine.XDS = config.XDSConfig{
		ConnectTimeout: 3 * time.Second, RequestTimeout: 4 * time.Second,
		InitialReconnectDelay: 500 * time.Millisecond, MaxReconnectDelay: 20 * time.Second,
	}

	s := newCounterSyncer(cfg, counters.NewService("engine", 0), "controller:18001")

	assert.Equal(t, "controller:18001", s.ServerAddress)
	assert.Equal(t, counters.DefaultSyncInterval, s.Interval)
	assert.Equal(t, 3*time.Second, s.ConnectTimeout)
	assert.Equal(t, 4*time.Second, s.Timeout)
	assert.Equal(t, 500*time.Millisecond, s.InitialBackoff)
	assert.Equal(t, 20*time.Second, s.MaxBackoff)

	cfg.PolicyEngine.XDS.MaxReconnectDelay = time.Hour
	s = newCounterSyncer(cfg, counters.NewService("engine", 0), "controller:18001")
	assert.Equal(t, config.MaxCountersSyncReconnectDelay, s.MaxBackoff)

	// The first wait is capped too.
	cfg.PolicyEngine.XDS.InitialReconnectDelay = 30 * time.Minute
	s = newCounterSyncer(cfg, counters.NewService("engine", 0), "controller:18001")
	assert.Equal(t, config.MaxCountersSyncReconnectDelay, s.InitialBackoff)
}

// With [redis] enabled the counters are synced with Redis.
func TestNewCounterSyncer_UsesRedisWhenEnabled(t *testing.T) {
	cfg := &config.Config{}
	cfg.Redis = counterstore.DefaultConfig()
	s := newCounterSyncer(cfg, counters.NewService("engine", 0), "controller:18001")
	assert.Nil(t, s.Redis, "not enabled: through the controller only")

	cfg.Redis.Enabled = true
	cfg.Redis.Address = "127.0.0.1:1" // nothing listens there
	s = newCounterSyncer(cfg, counters.NewService("engine", 0), "controller:18001")
	require.NotNil(t, s.Redis)
	assert.Equal(t, counterstore.DefaultRetry, s.RedisRetry)
	_, err := s.Redis(context.Background())
	assert.ErrorContains(t, err, "127.0.0.1:1")
}

// =============================================================================
// applyFlagOverrides Tests
// =============================================================================

func TestApplyFlagOverrides_PolicyChainsFile(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			ConfigMode: config.ConfigModeConfig{
				Mode: "xds",
			},
		},
	}

	// Set flag value
	testFile := "/path/to/chains.yaml"
	oldPolicyChainsFile := *policyChainsFile
	*policyChainsFile = testFile
	defer func() { *policyChainsFile = oldPolicyChainsFile }()

	applyFlagOverrides(cfg)

	assert.Equal(t, "file", cfg.PolicyEngine.ConfigMode.Mode)
	assert.Equal(t, testFile, cfg.PolicyEngine.FileConfig.Path)
}

func TestApplyFlagOverrides_NoFlags(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			ConfigMode: config.ConfigModeConfig{
				Mode: "xds",
			},
		},
	}

	// Clear all flags
	oldPolicyChainsFile := *policyChainsFile
	oldXdsServerAddr := *xdsServerAddr
	*policyChainsFile = ""
	*xdsServerAddr = ""
	defer func() {
		*policyChainsFile = oldPolicyChainsFile
		*xdsServerAddr = oldXdsServerAddr
	}()

	applyFlagOverrides(cfg)

	// Config should remain unchanged
	assert.Equal(t, "xds", cfg.PolicyEngine.ConfigMode.Mode)
}

// =============================================================================
// setupLogger Tests
// =============================================================================

func TestSetupLogger_DebugLevel(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "debug",
				Format: "text",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	assert.True(t, logger.Enabled(context.Background(), slog.LevelDebug))
}

func TestSetupLogger_InfoLevel(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "info",
				Format: "text",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	assert.True(t, logger.Enabled(context.Background(), slog.LevelInfo))
	assert.False(t, logger.Enabled(context.Background(), slog.LevelDebug))
}

func TestSetupLogger_WarnLevel(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "warn",
				Format: "text",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	assert.True(t, logger.Enabled(context.Background(), slog.LevelWarn))
	assert.False(t, logger.Enabled(context.Background(), slog.LevelInfo))
}

func TestSetupLogger_ErrorLevel(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "error",
				Format: "text",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	assert.True(t, logger.Enabled(context.Background(), slog.LevelError))
	assert.False(t, logger.Enabled(context.Background(), slog.LevelWarn))
}

func TestSetupLogger_DefaultLevel(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "invalid",
				Format: "text",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	// Should default to Info level
	assert.True(t, logger.Enabled(context.Background(), slog.LevelInfo))
}

func TestSetupLogger_JSONFormat(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "info",
				Format: "json",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	// Logger should be created successfully with JSON format
	assert.NotNil(t, logger)
}

func TestSetupLogger_TextFormat(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{
				Level:  "info",
				Format: "text",
			},
		},
	}

	logger := setupLogger(cfg, configuredLogLevel(cfg))

	require.NotNil(t, logger)
	// Logger should be created successfully with text format
	assert.NotNil(t, logger)
}

// =============================================================================
// initializeFileConfig Tests
// =============================================================================

func TestInitializeFileConfig_EmptyFile(t *testing.T) {
	k := kernel.NewKernel()
	reg := registry.GetRegistry()

	// Create temp empty config file
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "chains.yaml")
	yamlContent := `[]`
	err := os.WriteFile(configPath, []byte(yamlContent), 0644)
	require.NoError(t, err)

	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			FileConfig: config.FileConfigConfig{
				Path: configPath,
			},
		},
	}

	err = initializeFileConfig(context.Background(), cfg, k, reg)

	// Empty file should load successfully
	assert.NoError(t, err)
}

func TestInitializeFileConfig_FileNotFound(t *testing.T) {
	k := kernel.NewKernel()
	reg := registry.GetRegistry()

	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			FileConfig: config.FileConfigConfig{
				Path: "/nonexistent/path/chains.yaml",
			},
		},
	}

	err := initializeFileConfig(context.Background(), cfg, k, reg)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load configuration from file")
}

func TestInitializeFileConfig_InvalidYAML(t *testing.T) {
	k := kernel.NewKernel()
	reg := registry.GetRegistry()

	// Create temp config file with invalid YAML
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "invalid.yaml")
	err := os.WriteFile(configPath, []byte("invalid: yaml: ["), 0644)
	require.NoError(t, err)

	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			FileConfig: config.FileConfigConfig{
				Path: configPath,
			},
		},
	}

	err = initializeFileConfig(context.Background(), cfg, k, reg)

	assert.Error(t, err)
}

// =============================================================================
// initializeXDSClient Tests (with valid config)
// =============================================================================

func TestInitializeXDSClient_InvalidConfig(t *testing.T) {
	k := kernel.NewKernel()
	reg := registry.GetRegistry()

	// Create config with missing required fields
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			XDS: config.XDSConfig{
				ConnectTimeout:        5 * time.Second,
				RequestTimeout:        5 * time.Second,
				InitialReconnectDelay: 1 * time.Second,
				MaxReconnectDelay:     30 * time.Second,
				KeepaliveTime:         30 * time.Second,
				KeepaliveTimeout:      10 * time.Second,
			},
		},
	}

	_, err := initializeXDSClient(context.Background(), cfg, "", k, reg, resolver.DefaultRegistry())

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create xDS client")
}

func TestInitializeXDSClient_ValidConfig(t *testing.T) {
	// The started client keeps running after this test and records connection
	// metrics when its connection attempts fail, so the metrics must exist (as
	// no-ops while metrics are disabled).
	metrics.Init()
	k := kernel.NewKernel()
	reg := registry.GetRegistry()

	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			XDS: config.XDSConfig{
				ConnectTimeout:        1 * time.Second,
				RequestTimeout:        1 * time.Second,
				InitialReconnectDelay: 1 * time.Second,
				MaxReconnectDelay:     5 * time.Second,
				KeepaliveTime:         30 * time.Second,
				KeepaliveTimeout:      10 * time.Second,
				TLS: config.XDSTLSConfig{
					Enabled: false,
				},
			},
		},
	}

	// Note: This will fail to actually connect since there's no server,
	// but the client creation and start attempt should work
	client, err := initializeXDSClient(context.Background(), cfg, "localhost:18000", k, reg, resolver.DefaultRegistry())

	// Client should be created successfully even if it can't connect
	require.NoError(t, err)
	require.NotNil(t, client)

	// Note: Not calling Stop/Wait due to potential issues with context in test environment
	// The client will be cleaned up when the test exits
}

// =============================================================================
// componentPrefixWriter Tests
// =============================================================================

func TestComponentPrefixWriter_PrefixesEachWrite(t *testing.T) {
	var buf bytes.Buffer
	w := newComponentPrefixWriter(&buf, "[pol] ")

	n, err := w.Write([]byte("time=... level=INFO msg=hello\n"))

	require.NoError(t, err)
	// n must equal len(p); io.Writer callers treat any other count as a failed
	// write.
	assert.Equal(t, len("time=... level=INFO msg=hello\n"), n)
	assert.Equal(t, "[pol] time=... level=INFO msg=hello\n", buf.String())
}

func TestComponentPrefixWriter_OneUnderlyingWritePerRecord(t *testing.T) {
	counting := &countingWriter{}
	w := newComponentPrefixWriter(counting, "[pol] ")

	_, err := w.Write([]byte("first\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte("second\n"))
	require.NoError(t, err)

	// One underlying write per record, so another writer on the same descriptor
	// cannot interleave between tag and line.
	assert.Equal(t, 2, counting.writes)
	assert.Equal(t, "[pol] first\n[pol] second\n", counting.buf.String())
}

func TestComponentPrefixWriter_PropagatesError(t *testing.T) {
	w := newComponentPrefixWriter(failingWriter{}, "[pol] ")

	n, err := w.Write([]byte("boom\n"))

	require.Error(t, err)
	assert.Zero(t, n)
}

func TestSetupLogger_TextFormatIsComponentTagged(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{Level: "info", Format: "text"},
		},
	}

	out := captureStdout(t, func() {
		setupLogger(cfg, configuredLogLevel(cfg)).Info("hello")
	})

	assert.True(t, strings.HasPrefix(out, "[pol] "), "text log line must be [pol]-tagged, got: %q", out)
	assert.Contains(t, out, "msg=hello")
}

func TestSetupLogger_JSONFormatCarriesComponentField(t *testing.T) {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Logging: config.LoggingConfig{Level: "info", Format: "json"},
		},
	}

	out := captureStdout(t, func() {
		setupLogger(cfg, configuredLogLevel(cfg)).Info("hello")
	})

	assert.False(t, strings.HasPrefix(out, "[pol] "), "JSON log line must not be text-prefixed, got: %q", out)

	var rec map[string]any
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &rec), "JSON log line must parse, got: %q", out)
	assert.Equal(t, "pol", rec["component"])
	assert.Equal(t, "hello", rec["msg"])
}

// TestSetupLogger_ErrorRecordsCarryTraceIDs checks that both log formats are built
// through the trace log handler, so an error logged with a span carries its IDs.
func TestSetupLogger_ErrorRecordsCarryTraceIDs(t *testing.T) {
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
	}))

	for _, format := range []string{"text", "json"} {
		t.Run(format, func(t *testing.T) {
			cfg := &config.Config{
				PolicyEngine: config.PolicyEngine{
					Logging: config.LoggingConfig{Level: "info", Format: format},
				},
			}

			out := captureStdout(t, func() {
				setupLogger(cfg, configuredLogLevel(cfg)).ErrorContext(ctx, "boom")
			})

			assert.Contains(t, out, traceID.String())
			assert.Contains(t, out, spanID.String())
		})
	}
}

type countingWriter struct {
	buf    bytes.Buffer
	writes int
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.writes++
	return c.buf.Write(p)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

// captureStdout redirects os.Stdout for the duration of fn. setupLogger binds to
// os.Stdout at construction, so the swap must precede the call.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer r.Close()

	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()
	require.NoError(t, w.Close())

	var buf bytes.Buffer
	_, err = buf.ReadFrom(r)
	require.NoError(t, err)
	return buf.String()
}

// The ext_proc server must be constructed with all three bounds set. The values
// themselves are validated in internal/config; what this pins is that none of the three
// options is dropped from the construction, which is how this server silently ran on
// gRPC's defaults — a 4 MiB receive cap and unbounded streams — before.
func TestExtProcServerOptions(t *testing.T) {
	cfg := &config.Config{}
	cfg.PolicyEngine.Server.MaxRecvMsgBytes = 11 << 20
	cfg.PolicyEngine.Server.MaxSendMsgBytes = 11 << 20
	cfg.PolicyEngine.Server.MaxConcurrentStreams = 4096

	opts := extProcServerOptions(cfg)
	assert.Len(t, opts, 3, "MaxRecvMsgSize, MaxSendMsgSize and MaxConcurrentStreams")

	// And the real constructor accepts them, rather than this merely being a slice of
	// the right length.
	srv := grpc.NewServer(opts...)
	require.NotNil(t, srv)
	srv.Stop()
}
