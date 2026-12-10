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

package tracing

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// =============================================================================
// Test OTLP Server
// =============================================================================

// testOTLPServer is a minimal in-memory OTLP trace collector for testing
type testOTLPServer struct {
	coltracepb.UnimplementedTraceServiceServer
	server   *grpc.Server
	listener net.Listener
	addr     string

	mu       sync.Mutex
	requests []*coltracepb.ExportTraceServiceRequest
}

// Export implements the OTLP trace service Export method
func (s *testOTLPServer) Export(ctx context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

// resourceAttributes flattens the resource attributes of every exported batch into
// a single map, so a test can assert what resource a span was actually tagged with.
func (s *testOTLPServer) resourceAttributes() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()

	attrs := map[string]string{}
	for _, req := range s.requests {
		for _, rs := range req.GetResourceSpans() {
			for _, attr := range rs.GetResource().GetAttributes() {
				attrs[attr.GetKey()] = attr.GetValue().GetStringValue()
			}
		}
	}
	return attrs
}

// startTestOTLPServer starts a test OTLP server on a random port
func startTestOTLPServer(t *testing.T) *testOTLPServer {
	t.Helper()

	listener, err := net.Listen("tcp", "localhost:0")
	require.NoError(t, err)

	server := grpc.NewServer()
	testServer := &testOTLPServer{
		server:   server,
		listener: listener,
		addr:     listener.Addr().String(),
	}

	coltracepb.RegisterTraceServiceServer(server, testServer)

	go func() {
		_ = server.Serve(listener)
	}()

	return testServer
}

// stop stops the test OTLP server
func (s *testOTLPServer) stop() {
	s.server.Stop()
	s.listener.Close()
}

// setupPropagator sets up the W3C Trace Context propagator for tests
func setupPropagator() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}

// =============================================================================
// InitTracer Tests
// =============================================================================

func TestInitTracer_Disabled(t *testing.T) {
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled: false,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	assert.NotNil(t, shutdown)

	// Shutdown should be a no-op
	shutdown()
}

func TestInitTracer_NilConfig(t *testing.T) {
	shutdown, err := InitTracer(nil)
	require.NoError(t, err)
	assert.NotNil(t, shutdown)

	// Shutdown should be a no-op
	shutdown()
}

func TestInitTracer_DisabledWithEndpoint(t *testing.T) {
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:  false,
			Endpoint: "localhost:4317",
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	assert.NotNil(t, shutdown)

	shutdown()
}

// =============================================================================
// ExtractTraceContext Tests
// =============================================================================

func TestExtractTraceContext_NilCarrier(t *testing.T) {
	setupPropagator()
	ctx := context.Background()
	newCtx := ExtractTraceContext(ctx, propagation.MapCarrier(nil))

	// Should return a valid context even without a carrier
	assert.NotNil(t, newCtx)
	span := trace.SpanContextFromContext(newCtx)
	assert.False(t, span.IsValid())
}

func TestExtractTraceContext_EmptyCarrier(t *testing.T) {
	setupPropagator()
	newCtx := ExtractTraceContext(context.Background(), propagation.MapCarrier{})
	assert.NotNil(t, newCtx)

	// Should have no valid trace context
	span := trace.SpanContextFromContext(newCtx)
	assert.False(t, span.IsValid())
}

func TestExtractTraceContext_WithTraceparent(t *testing.T) {
	setupPropagator()
	// Valid W3C traceparent header
	// Format: version-trace_id-parent_id-flags
	carrier := propagation.MapCarrier{
		"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}

	newCtx := ExtractTraceContext(context.Background(), carrier)
	assert.NotNil(t, newCtx)

	span := trace.SpanContextFromContext(newCtx)
	assert.True(t, span.IsValid())
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", span.TraceID().String())
}

func TestExtractTraceContext_WithTracestate(t *testing.T) {
	setupPropagator()
	carrier := propagation.MapCarrier{
		"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"tracestate":  "vendor1=value1,vendor2=value2",
	}

	newCtx := ExtractTraceContext(context.Background(), carrier)
	assert.NotNil(t, newCtx)

	span := trace.SpanContextFromContext(newCtx)
	assert.True(t, span.IsValid())
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", span.TraceID().String())
}

func TestExtractTraceContext_InvalidTraceparent(t *testing.T) {
	setupPropagator()
	testCases := []struct {
		name        string
		traceparent string
	}{
		{"empty", ""},
		{"invalid_format", "invalid-trace-parent"},
		{"short_trace_id", "00-4bf92f-00f067aa0ba902b7-01"},
		{"all_zeros_trace", "00-00000000000000000000000000000000-00f067aa0ba902b7-01"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			carrier := propagation.MapCarrier{"traceparent": tc.traceparent}

			newCtx := ExtractTraceContext(context.Background(), carrier)
			assert.NotNil(t, newCtx)

			span := trace.SpanContextFromContext(newCtx)
			assert.False(t, span.IsValid())
		})
	}
}

func TestExtractTraceContext_SampledFlag(t *testing.T) {
	setupPropagator()
	testCases := []struct {
		name        string
		traceparent string
		sampled     bool
	}{
		{
			name:        "sampled",
			traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
			sampled:     true,
		},
		{
			name:        "not_sampled",
			traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00",
			sampled:     false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			carrier := propagation.MapCarrier{"traceparent": tc.traceparent}

			newCtx := ExtractTraceContext(context.Background(), carrier)
			span := trace.SpanContextFromContext(newCtx)

			assert.True(t, span.IsValid())
			assert.Equal(t, tc.sampled, span.IsSampled())
		})
	}
}

func TestExtractTraceContext_OtherHeaders(t *testing.T) {
	setupPropagator()
	carrier := propagation.MapCarrier{
		"traceparent":   "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"authorization": "Bearer token123",
		"content-type":  "application/json",
		"x-custom":      "value",
	}

	newCtx := ExtractTraceContext(context.Background(), carrier)
	span := trace.SpanContextFromContext(newCtx)

	assert.True(t, span.IsValid())
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", span.TraceID().String())
}

// =============================================================================
// Config Defaults Tests
// =============================================================================

func TestInitTracerConfig_DefaultValues(t *testing.T) {
	// Test that default values are applied when not specified
	// We can't test the actual initialization without a running collector,
	// but we can verify the config handling

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled: false, // Disabled to avoid needing a collector
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	defer shutdown()
}

func TestInitTracerConfig_CustomTimeout(t *testing.T) {
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:      false,
			BatchTimeout: 2 * time.Second,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	defer shutdown()
}

func TestInitTracerConfig_CustomBatchSize(t *testing.T) {
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            false,
			MaxExportBatchSize: 1024,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	defer shutdown()
}

func TestInitTracerConfig_SamplingRates(t *testing.T) {
	testCases := []struct {
		name string
		rate float64
	}{
		{"zero_rate", 0.0},
		{"half_rate", 0.5},
		{"full_rate", 1.0},
		{"negative_rate", -1.0},
		{"over_one_rate", 1.5},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{
				TracingConfig: config.TracingConfig{
					Enabled:      false, // Disabled to avoid needing a collector
					SamplingRate: tc.rate,
				},
			}

			shutdown, err := InitTracer(cfg)
			require.NoError(t, err)
			shutdown()
		})
	}
}

func TestNewSampler_FollowsParentDecision(t *testing.T) {
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	childOf := func(flags trace.TraceFlags) context.Context {
		return trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: flags,
			Remote:     true,
		}))
	}

	for _, tc := range []struct {
		name string
		rate float64
	}{
		{"full_rate", 1.0},
		{"half_rate", 0.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sr := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(NewSampler(tc.rate)), sdktrace.WithSpanProcessor(sr))
			t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
			tracer := tp.Tracer("test")

			_, span := tracer.Start(childOf(0), "unsampled-parent")
			span.End()
			assert.Empty(t, sr.Ended(), "a parent with flag 00 must produce no spans")

			_, span = tracer.Start(childOf(trace.FlagsSampled), "sampled-parent")
			span.End()
			assert.Len(t, sr.Ended(), 1, "a parent with flag 01 must be recorded")
		})
	}
}

func TestTraceLogHandler(t *testing.T) {
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	withSpan := func(flags trace.TraceFlags) context.Context {
		return trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID:    traceID,
			SpanID:     spanID,
			TraceFlags: flags,
		}))
	}

	for _, tc := range []struct {
		name    string
		log     func(*slog.Logger)
		stamped bool
	}{
		{"error with a sampled span", func(l *slog.Logger) { l.ErrorContext(withSpan(trace.FlagsSampled), "boom") }, true},
		{"error with an unsampled span", func(l *slog.Logger) { l.ErrorContext(withSpan(0), "boom") }, true},
		{"error through a derived logger", func(l *slog.Logger) {
			l.With("component", "test").ErrorContext(withSpan(trace.FlagsSampled), "boom")
		}, true},
		{"error without a span", func(l *slog.Logger) { l.Error("boom") }, false},
		{"warn with a span", func(l *slog.Logger) { l.WarnContext(withSpan(trace.FlagsSampled), "boom") }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			tc.log(slog.New(NewTraceLogHandler(slog.NewJSONHandler(&buf, nil))))

			var record map[string]any
			require.NoError(t, json.Unmarshal(buf.Bytes(), &record))
			if !tc.stamped {
				assert.NotContains(t, record, "trace_id")
				assert.NotContains(t, record, "span_id")
				return
			}
			assert.Equal(t, traceID.String(), record["trace_id"])
			assert.Equal(t, spanID.String(), record["span_id"])
		})
	}
}

func TestInitTracerConfig_CustomServiceName(t *testing.T) {
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled: false,
		},
		PolicyEngine: config.PolicyEngine{
			TracingServiceName: "custom-policy-engine",
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	defer shutdown()
}

func TestInitTracerConfig_CustomServiceVersion(t *testing.T) {
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:        false,
			ServiceVersion: "2.0.0",
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	defer shutdown()
}

// =============================================================================
// InitTracer Enabled Path Tests (with test OTLP server)
// =============================================================================

func TestInitTracer_EnabledWithTestServer(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
		PolicyEngine: config.PolicyEngine{
			TracingServiceName: "test-policy-engine",
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)

	// Call shutdown to clean up
	shutdown()
}

// TestInitTracer_ResourceAttributes asserts that exported spans carry both the
// attributes configured under [tracing.resource_attributes] and any picked up from
// OTEL_RESOURCE_ATTRIBUTES, with the configured values winning on a collision.
// The environment half of that comes from sdktrace.WithResource merging over
// resource.Environment() rather than from any detector passed to resource.New, so
// this test also guards against a refactor that builds the resource differently and
// silently drops environment attributes.
func TestInitTracer_ResourceAttributes(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment=from-env,service.namespace=from-env")

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
			ResourceAttributes: map[string]string{"deployment.environment": "from-config"},
		},
		PolicyEngine: config.PolicyEngine{
			TracingServiceName: "test-policy-engine",
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)

	_, span := otel.Tracer("test").Start(context.Background(), "test-span")
	span.End()

	shutdown() // flushes the batcher, so the export has landed by the time this returns

	attrs := testServer.resourceAttributes()
	assert.Equal(t, "from-config", attrs["deployment.environment"], "config must override OTEL_RESOURCE_ATTRIBUTES")
	assert.Equal(t, "from-env", attrs["service.namespace"], "env-only attributes must still be picked up")
	assert.Equal(t, "test-policy-engine", attrs["service.name"])
	assert.Equal(t, "1.0.0", attrs["service.version"])
}

func TestInitTracer_EnabledInsecureConnection(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true, // Test insecure mode
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_DefaultEndpointFallback(t *testing.T) {
	// When endpoint is empty, it should default to "otel-collector:4317"
	// This test verifies the fallback code path runs, though connection will fail
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           "", // Empty - should use default
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	// This will attempt to connect to the default endpoint which won't exist
	// but the exporter creation should still succeed (lazy connection)
	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_EmptyServiceNameFallback(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
		PolicyEngine: config.PolicyEngine{
			TracingServiceName: "", // Empty - should default to "policy-engine"
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_EmptyServiceVersionFallback(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "", // Empty - should default to "1.0.0"
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_DefaultBatchTimeoutFallback(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       0, // Zero - should default to 1 second
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_NegativeBatchTimeoutFallback(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       -5 * time.Second, // Negative - should default to 1 second
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_DefaultMaxBatchFallback(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 0, // Zero - should default to 512
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_NegativeMaxBatchFallback(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: -100, // Negative - should default to 512
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SamplingRateAlwaysSample(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0, // >= 1.0 should use AlwaysSample
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SamplingRateAboveOne(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.5, // > 1.0 should still use AlwaysSample
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SamplingRateRatioBased(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       0.5, // < 1.0 should use TraceIDRatioBased
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SamplingRateZeroDefaultsToOne(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       0.0, // Zero - should default to 1.0 (AlwaysSample)
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SamplingRateNegativeDefaultsToOne(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       -0.5, // Negative - should default to 1.0 (AlwaysSample)
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SamplingRateSmallFraction(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       0.01, // Very small - should use TraceIDRatioBased
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_ShutdownMultipleTimes(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)

	// Should be able to call shutdown multiple times without panic
	shutdown()
	shutdown()
}

func TestInitTracer_AllDefaultFallbacks(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	// Test with all values that trigger fallbacks
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			ServiceVersion:     "",  // Empty - fallback to "1.0.0"
			BatchTimeout:       0,   // Zero - fallback to 1s
			MaxExportBatchSize: 0,   // Zero - fallback to 512
			SamplingRate:       0.0, // Zero - fallback to 1.0
		},
		PolicyEngine: config.PolicyEngine{
			TracingServiceName: "", // Empty - fallback to "policy-engine"
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

func TestInitTracer_SecureConnectionWithoutCerts(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()

	// Test with Insecure=false (secure mode) - exporter creation should succeed
	// but connection will fail at runtime (which is fine for unit test)
	cfg := &config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           false, // Secure mode
			ServiceVersion:     "1.0.0",
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}

	shutdown, err := InitTracer(cfg)
	require.NoError(t, err)
	require.NotNil(t, shutdown)
	defer shutdown()
}

// With protocol "http" the engine exports OTLP/HTTP protobuf to POST /v1/traces.
func TestNewExporter_HTTP(t *testing.T) {
	type received struct{ method, path, contentType string }
	got := make(chan received, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case got <- received{r.Method, r.URL.Path, r.Header.Get("Content-Type")}:
		default:
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	exporter, err := newExporter(context.Background(), config.TracingConfig{
		Endpoint: strings.TrimPrefix(srv.URL, "http://"),
		Protocol: config.TracingProtocolHTTP,
		Insecure: true,
	})
	require.NoError(t, err)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	_, span := tp.Tracer("test").Start(context.Background(), "op")
	span.End()
	require.NoError(t, tp.Shutdown(context.Background()))

	select {
	case r := <-got:
		assert.Equal(t, http.MethodPost, r.method)
		assert.Equal(t, "/v1/traces", r.path)
		assert.Equal(t, "application/x-protobuf", r.contentType)
	case <-time.After(5 * time.Second):
		t.Fatal("no OTLP/HTTP export reached the collector")
	}
}

func TestExtractTraceContextFromMetadata(t *testing.T) {
	setupPropagator()
	const tp = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

	t.Run("no metadata", func(t *testing.T) {
		ctx := ExtractTraceContextFromMetadata(context.Background())
		assert.False(t, trace.SpanContextFromContext(ctx).IsValid())
	})
	t.Run("valid traceparent", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("traceparent", tp))
		sc := trace.SpanContextFromContext(ExtractTraceContextFromMetadata(ctx))
		assert.True(t, sc.IsValid())
		assert.True(t, sc.IsRemote())
		assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", sc.TraceID().String())
		assert.Equal(t, "00f067aa0ba902b7", sc.SpanID().String())
	})
	t.Run("tracestate carried", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(),
			metadata.Pairs("traceparent", tp, "tracestate", "a=1", "tracestate", "b=2"))
		sc := trace.SpanContextFromContext(ExtractTraceContextFromMetadata(ctx))
		require.True(t, sc.IsValid())
		assert.Equal(t, "a=1,b=2", sc.TraceState().String())
	})
	t.Run("empty tracestate values skipped", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(),
			metadata.Pairs("traceparent", tp, "tracestate", "a=1", "tracestate", "", "tracestate", "b=2"))
		sc := trace.SpanContextFromContext(ExtractTraceContextFromMetadata(ctx))
		require.True(t, sc.IsValid())
		assert.Equal(t, "a=1,b=2", sc.TraceState().String())
	})
	t.Run("invalid traceparent", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("traceparent", "garbage"))
		assert.False(t, trace.SpanContextFromContext(ExtractTraceContextFromMetadata(ctx)).IsValid())
	})
	t.Run("unrelated keys only", func(t *testing.T) {
		ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("x-foo", "bar"))
		assert.False(t, trace.SpanContextFromContext(ExtractTraceContextFromMetadata(ctx)).IsValid())
	})
}

// NewSampler must follow the parent's sampled flag so policy-engine spans are
// kept or dropped together with the router's (Envoy's) spans, at any rate.
func TestNewSampler_ParentBased(t *testing.T) {
	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6ffffffffffffffff") // high low-64 bits: ratio sampler rejects it
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	parent := func(sampled bool) context.Context {
		flags := trace.TraceFlags(0)
		if sampled {
			flags = trace.FlagsSampled
		}
		return trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: traceID, SpanID: spanID, TraceFlags: flags, Remote: true,
		}))
	}
	decide := func(s sdktrace.Sampler, ctx context.Context) sdktrace.SamplingDecision {
		return s.ShouldSample(sdktrace.SamplingParameters{ParentContext: ctx, TraceID: traceID, Name: "test"}).Decision
	}

	for _, rate := range []float64{1.0, 0.5, 0.0001} {
		s := NewSampler(rate)
		assert.Equal(t, sdktrace.RecordAndSample, decide(s, parent(true)), "rate %v: sampled parent must be sampled", rate)
		assert.Equal(t, sdktrace.Drop, decide(s, parent(false)), "rate %v: unsampled parent must be dropped", rate)
	}

	// With no parent the rate applies.
	assert.Equal(t, sdktrace.RecordAndSample, decide(NewSampler(1.0), context.Background()))
	assert.Equal(t, sdktrace.Drop, decide(NewSampler(0.0001), context.Background()))
}

// InitTracer must install the parent-based sampler on the global tracer
// provider: an unsampled remote parent is dropped even at sampling_rate 1.0.
func TestInitTracer_UsesParentBasedSampler(t *testing.T) {
	testServer := startTestOTLPServer(t)
	defer testServer.stop()
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	shutdown, err := InitTracer(&config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           testServer.addr,
			Insecure:           true,
			BatchTimeout:       time.Second,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	})
	require.NoError(t, err)
	defer shutdown()

	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	start := func(flags trace.TraceFlags) trace.Span {
		ctx := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: traceID, SpanID: spanID, TraceFlags: flags, Remote: true,
		}))
		_, span := otel.Tracer("test").Start(ctx, "root")
		defer span.End()
		return span
	}
	assert.True(t, start(trace.FlagsSampled).SpanContext().IsSampled(), "sampled parent must be sampled")
	assert.False(t, start(0).SpanContext().IsSampled(), "unsampled parent must be dropped at sampling_rate 1.0")
}

// The engine reads the collector endpoint the way the router does: a missing or
// non-numeric port takes the protocol's standard one, so both export to the same port.
func TestCollectorEndpoint(t *testing.T) {
	for _, tc := range []struct{ endpoint, defaultPort, want string }{
		{"collector:9999", "4318", "collector:9999"},
		{"collector", "4318", "collector:4318"},
		{"collector", "4317", "collector:4317"},
		{"collector:abc", "4318", "collector:4318"},
		{"10.0.0.5:4318", "4318", "10.0.0.5:4318"},
		{"[::1]:4318", "4318", "[::1]:4318"},
		{"[fd00::5]", "4318", "[fd00::5]:4318"},
		{"::1", "4317", "[::1]:4317"},
		{"", "4317", "otel-collector:4317"},
	} {
		assert.Equal(t, tc.want, collectorEndpoint(tc.endpoint, tc.defaultPort), "endpoint %q", tc.endpoint)
	}
}
