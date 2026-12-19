/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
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

package analytics

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	v3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// mockPublisher is a test publisher that records whether Publish was called
type mockPublisher struct {
	called bool
	// count is how many events were published, needed to assert that a multi-hop call
	// yields exactly one event — `called` cannot tell one event from two.
	count int
	event *dto.Event
}

func (m *mockPublisher) Publish(event *dto.Event) {
	m.called = true
	m.count++
	m.event = event
}

func validAnalyticsConfigForValidation(analytics config.AnalyticsConfig) *config.Config {
	cfg := &config.Config{
		PolicyEngine: config.PolicyEngine{
			Server: config.ServerConfig{ExtProcPort: 9001},
			Admin: config.AdminConfig{
				Enabled:    true,
				Port:       9002,
				AllowedIPs: []string{"127.0.0.1"},
			},
			ConfigMode: config.ConfigModeConfig{Mode: "file"},
			FileConfig: config.FileConfigConfig{Path: "configs/policy-chains.yaml"},
			Logging:    config.LoggingConfig{Level: "info", Format: "json"},
			Health: config.HealthConfig{
				CacheTTL:       3 * time.Second,
				XDSConnection:  config.HealthXDSConnectionConfig{Grace: 5 * time.Minute},
				PythonExecutor: config.HealthPythonExecutorConfig{CheckTimeout: 2 * time.Second},
			},
			PythonExecutor: config.PythonExecutorConfig{
				Server:  config.PythonExecutorServerConfig{Port: 9010, Host: "localhost"},
				Timeout: 30 * time.Second,
			},
			RequestBody: config.BodyConfig{
				MaxDecompressedBytes: config.DefaultMaxDecompressedBytes,
			},
			ResponseBody: config.BodyConfig{
				MaxDecompressedBytes: config.DefaultMaxDecompressedBytes,
			},
		},
		Analytics: analytics,
	}
	cfg.Analytics.Enabled = true // a consumer being on makes the collector implicit
	cfg.Collector.CorrelationStore = config.CorrelationStoreConfig{Capacity: 100, TTL: time.Second, Shards: 2}
	cfg.Collector.Server = config.AccessLogsServiceConfig{
		Mode:                  "uds",
		ShutdownTimeout:       600 * time.Second,
		ExtProcMaxMessageSize: 1000000,
		ExtProcMaxHeaderLimit: 8192,
	}
	return cfg
}

// =============================================================================
// NewAnalytics Tests
// =============================================================================

func TestNewAnalytics_Disabled(t *testing.T) {
	cfg := &config.Config{
		Analytics: config.AnalyticsConfig{
			Enabled: false,
		},
	}

	analytics := NewAnalytics(cfg)

	require.NotNil(t, analytics)
	assert.Empty(t, analytics.publishers)
}

// config.Validate does not check the template's content. A mistake in the content, found by the
// template parser when the publisher is built, reaches NewAnalytics, which refuses to start. A
// "$ctx:" value that does not compile is not an error.
func TestNewAnalytics_RefusesToStartWhenTheTemplateCannotBeUsed(t *testing.T) {
	tests := []struct {
		name string
		tl   config.TrafficLoggingConfig
		want string
	}{
		{
			name: "a repeated key",
			tl:   config.TrafficLoggingConfig{Enabled: true, Template: `{"a":1,"a":2}`},
			want: `traffic logging configuration is unusable: traffic_logging.template: key "a" appears more than once at the top level`,
		},
		{
			name: "invalid JSON",
			tl:   config.TrafficLoggingConfig{Enabled: true, Template: "{\n  \"a\": x\n}"},
			want: "traffic logging configuration is unusable: traffic_logging.template: invalid JSON at line 2, column 8: invalid character 'x' looking for beginning of value",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			assert.PanicsWithValue(t, tt.want, func() { NewAnalytics(&config.Config{TrafficLogging: tt.tl}) })
			assert.Contains(t, logs.String(), `msg="Failed to initialize traffic logging; refusing to start"`)
		})
	}

	t.Run("a value that does not compile", func(t *testing.T) {
		cfg := &config.Config{TrafficLogging: config.TrafficLoggingConfig{
			Enabled:  true,
			Template: `{"method":"$ctx:request.methd"}`,
		}}

		assert.NotPanics(t, func() { NewAnalytics(cfg) })
	})
}

func TestNewAnalytics_EnabledNoPublishers(t *testing.T) {
	cfg := &config.Config{
		Analytics: config.AnalyticsConfig{
			Enabled:           true,
			EnabledPublishers: []string{},
		},
	}

	analytics := NewAnalytics(cfg)

	require.NotNil(t, analytics)
	assert.Empty(t, analytics.publishers)
}

func TestNewAnalytics_EnabledWithDisabledPublisher(t *testing.T) {
	// With new format, "disabled" means not in EnabledPublishers list
	cfg := &config.Config{
		Analytics: config.AnalyticsConfig{
			Enabled:           true,
			EnabledPublishers: []string{}, // Empty = all disabled
			Publishers: config.AnalyticsPublishersConfig{
				Moesif: config.MoesifPublisherConfig{
					ApplicationID: "test-app-id",
				},
			},
		},
	}

	analytics := NewAnalytics(cfg)

	require.NotNil(t, analytics)
	assert.Empty(t, analytics.publishers)
}

func TestNewAnalytics_EnabledWithUnknownPublisherType(t *testing.T) {
	cfg := &config.Config{
		Analytics: config.AnalyticsConfig{
			Enabled:           true,
			EnabledPublishers: []string{"unknown-type"},
		},
	}

	analytics := NewAnalytics(cfg)

	require.NotNil(t, analytics)
	assert.Empty(t, analytics.publishers) // Unknown type should not be added
}

func TestNewAnalytics_TrafficLoggingEnabled(t *testing.T) {
	// Traffic logging is a standalone consumer, independent of analytics.
	cfg := &config.Config{
		TrafficLogging: config.TrafficLoggingConfig{Enabled: true},
	}

	analytics := NewAnalytics(cfg)

	require.NotNil(t, analytics)
	assert.Len(t, analytics.publishers, 1) // traffic-logging publisher should be registered
}

// =============================================================================
// isInvalid Tests
// =============================================================================

func TestIsInvalid_NilResponse(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := &v3.HTTPAccessLogEntry{
		Response: nil,
	}

	assert.True(t, analytics.isInvalid(logEntry))
}

func TestIsInvalid_ValidResponse(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := &v3.HTTPAccessLogEntry{
		Response: &v3.HTTPResponseProperties{
			ResponseCode: wrapperspb.UInt32(200),
		},
	}

	assert.False(t, analytics.isInvalid(logEntry))
}

// =============================================================================
// GetFaultType Tests
// =============================================================================

func TestGetFaultType(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	faultType := analytics.GetFaultType()

	assert.Equal(t, FaultCategoryOther, faultType)
}

// =============================================================================
// getAnonymousApp Tests
// =============================================================================

func TestGetAnonymousApp(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	app := analytics.getAnonymousApp()

	require.NotNil(t, app)
	assert.Equal(t, anonymousValue, app.ApplicationID)
	assert.Equal(t, anonymousValue, app.ApplicationName)
	assert.Equal(t, anonymousValue, app.KeyType)
	assert.Equal(t, anonymousValue, app.ApplicationOwner)
}

// =============================================================================
// Process Tests
// =============================================================================

func TestProcess_NilResponse(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := &v3.HTTPAccessLogEntry{
		Response: nil,
	}

	// Should not panic, should handle gracefully
	analytics.Process(logEntry)
}

func TestProcess_NoPublishers(t *testing.T) {
	cfg := &config.Config{
		Analytics: config.AnalyticsConfig{
			Enabled: false,
		},
	}
	analytics := NewAnalytics(cfg)

	logEntry := &v3.HTTPAccessLogEntry{
		Response: &v3.HTTPResponseProperties{
			ResponseCode: wrapperspb.UInt32(200),
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
		},
	}

	// Should not panic
	analytics.Process(logEntry)
}

func TestProcess_WithMockPublisher(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Inject a mock publisher
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APINameKey: "TestAPI",
	})

	analytics.Process(logEntry)

	// Verify publisher was called
	assert.True(t, mockPub.called)
	require.NotNil(t, mockPub.event)
	assert.Equal(t, "TestAPI", mockPub.event.API.APIName)
}

// Path-based suppression moved to the traffic-logging publisher, so
// Analytics.Process no longer filters by path — every valid event reaches the
// publishers (each decides what to do with it). Ignored-path coverage lives in
// publishers/log_test.go.
func TestProcess_PublishesEvent(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	logEntry := &v3.HTTPAccessLogEntry{
		Response: &v3.HTTPResponseProperties{ResponseCode: wrapperspb.UInt32(200)},
		Request:  &v3.HTTPRequestProperties{OriginalPath: "/api/v1/orders", RequestMethod: corev3.RequestMethod_GET},
	}
	analytics.Process(logEntry)

	assert.True(t, mockPub.called, "publisher must be called")
}

func setDownstreamAddrs(entry *v3.HTTPAccessLogEntry, remoteAddr, directAddr string) {
	entry.CommonProperties.DownstreamRemoteAddress = &corev3.Address{
		Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{Address: remoteAddr}},
	}
	entry.CommonProperties.DownstreamDirectRemoteAddress = &corev3.Address{
		Address: &corev3.Address_SocketAddress{SocketAddress: &corev3.SocketAddress{Address: directAddr}},
	}
}

// createLogEntryWithAPITypeAndAddr builds an access-log entry with the given api-kind
// (analytics_data metadata) and downstream addresses (remote==direct), for suppression tests.
func createLogEntryWithAPITypeAndAddr(apiType, downstreamAddr string) *v3.HTTPAccessLogEntry {
	entry := createLogEntryWithMetadata(map[string]string{APITypeKey: apiType})
	setDownstreamAddrs(entry, downstreamAddr, downstreamAddr)
	return entry
}

// buildProviderEvent runs prepareAnalyticEvent for the given api-kind, downstream address
// (remote==direct), and optional internal-loopback marker.
func buildProviderEvent(apiType, downstreamAddr string, marker bool) *dto.Event {
	return buildProviderEventAddrs(apiType, downstreamAddr, downstreamAddr, marker)
}

func buildProviderEventAddrs(apiType, remoteAddr, directAddr string, marker bool) *dto.Event {
	md := map[string]string{APITypeKey: apiType}
	if marker {
		md[InternalLoopbackMetadataKey] = "true"
	}
	entry := createLogEntryWithMetadata(md)
	setDownstreamAddrs(entry, remoteAddr, directAddr)
	return NewAnalytics(&config.Config{}).prepareAnalyticEvent(entry)
}

func TestPrepareEvent_LoopbackProviderFlagged(t *testing.T) {
	// LlmProvider hop carrying the marker over loopback → flagged for Moesif suppression.
	e := buildProviderEvent("LlmProvider", "127.0.0.1", true)
	assert.Equal(t, true, e.Properties[PropInternalLoopbackProvider])
}

func TestPrepareEvent_DirectProviderNotFlagged(t *testing.T) {
	// No marker → a direct provider call is never flagged, even when it arrives over loopback
	// (the sidecar/port-forward case the reviewer raised).
	e := buildProviderEvent("LlmProvider", "127.0.0.1", false)
	assert.Nil(t, e.Properties[PropInternalLoopbackProvider])
}

func TestPrepareEvent_ProviderMarkerRealIPNotFlagged(t *testing.T) {
	// Marker present but downstream is a routable client address → not flagged (spoof guard).
	e := buildProviderEvent("LlmProvider", "192.168.1.1", true)
	assert.Nil(t, e.Properties[PropInternalLoopbackProvider])
}

func TestPrepareEvent_ProxyNotFlagged(t *testing.T) {
	// Only LlmProvider events are candidates; a proxy event is never flagged.
	e := buildProviderEvent("LlmProxy", "127.0.0.1", true)
	assert.Nil(t, e.Properties[PropInternalLoopbackProvider])
}

func TestPrepareEvent_ForgedXFFLoopbackNotFlagged(t *testing.T) {
	// The internal-loopback marker is only applied by the proxy, so a forged X-Forwarded-For header (remote=spoofed) must not cause suppression.
	e := buildProviderEventAddrs("LlmProvider", "127.0.0.1" /*remote=forged XFF*/, "172.18.0.9" /*direct=real peer*/, true /*forged marker*/)
	assert.Nil(t, e.Properties[PropInternalLoopbackProvider],
		"forged X-Forwarded-For + marker must not cause suppression")
}

func TestPrepareEvent_GenuineLoopbackWithForgedXFFStillFlagged(t *testing.T) {
	// The legitimate proxy loopback hop: physical peer IS loopback (gateway self-call) and the
	// marker is set by the controller. Still flagged regardless of the remote (XFF) value.
	e := buildProviderEventAddrs("LlmProvider", "203.0.113.7" /*remote*/, "127.0.0.1" /*direct=loopback*/, true)
	assert.Equal(t, true, e.Properties[PropInternalLoopbackProvider])
}

// loopbackEntry builds an access-log entry for an LlmProvider/LlmProxy over loopback, with or
// without the internal-loopback marker, for Process-level suppression tests.
func loopbackEntry(apiType string, marker bool) *v3.HTTPAccessLogEntry {
	md := map[string]string{APITypeKey: apiType}
	if marker {
		md[InternalLoopbackMetadataKey] = "true"
	}
	e := createLogEntryWithMetadata(md)
	setDownstreamAddrs(e, "127.0.0.1", "127.0.0.1")
	return e
}

func TestProcess_SuppressesFlaggedLoopbackProvider(t *testing.T) {
	// Marker + loopback + LlmProvider → the internal loopback hop is suppressed.
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	analytics.Process(loopbackEntry("LlmProvider", true))

	assert.False(t, mockPub.called, "flagged internal loopback provider event must be suppressed")
}

func TestProcess_PublishesDirectProviderOverLoopback(t *testing.T) {
	// No marker (a direct provider call) is never suppressed, even when it arrives over
	// loopback — the sidecar/port-forward case the reviewer raised.
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	analytics.Process(loopbackEntry("LlmProvider", false))

	assert.True(t, mockPub.called, "direct provider call (no marker) must not be suppressed")
}

// captureLogs redirects the package-level slog default (which analytics.go logs through) into a
// buffer at debug level for the duration of the test, restoring the previous logger afterwards.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestPrepareEvent_MissingDirectRemoteIPNotFlagged(t *testing.T) {
	// Envoy reported no direct downstream peer. The marker alone must not suppress the event:
	// falling back to the (forgeable, XFF-derived) remote address would reopen the spoof hole.
	e := buildProviderEventAddrs("LlmProvider", "127.0.0.1" /*remote*/, "" /*direct=unavailable*/, true)
	assert.Nil(t, e.Properties[PropInternalLoopbackProvider],
		"missing direct remote address must not fall back to the forgeable remote address")
}

func TestPrepareEvent_MissingDirectRemoteIPLogsWarn(t *testing.T) {
	// The unevaluatable guard must leave a trail explaining the resulting duplicate event.
	buf := captureLogs(t)
	buildProviderEventAddrs("LlmProvider", "127.0.0.1", "", true)
	assert.Contains(t, buf.String(), "direct remote address is unavailable")
}

func TestPrepareEvent_MissingDirectRemoteIPWithoutMarkerLogsNothing(t *testing.T) {
	// The warn is scoped to the marker+provider case, so ordinary traffic with no direct
	// remote address cannot spam the log.
	buf := captureLogs(t)
	buildProviderEventAddrs("LlmProxy", "127.0.0.1", "", false)
	assert.NotContains(t, buf.String(), "direct remote address is unavailable")
}

func TestProcess_PublishesWhenDirectRemoteIPMissing(t *testing.T) {
	// Fail open: without a trustworthy peer address the event is published (one possible
	// duplicate) rather than suppressed on the strength of a forgeable marker alone.
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	entry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:                  "LlmProvider",
		InternalLoopbackMetadataKey: "true",
	})
	setDownstreamAddrs(entry, "127.0.0.1", "")
	analytics.Process(entry)

	assert.True(t, mockPub.called, "event must still be published when the direct remote address is unavailable")
	assert.Equal(t, 1, mockPub.count, "fail-open must publish the event exactly once, not drop or duplicate it")
	require.NotNil(t, mockPub.event, "an event must have been published")
	assert.Equal(t, "LlmProvider", mockPub.event.API.APIType)
	assert.Nil(t, mockPub.event.Properties[PropInternalLoopbackProvider],
		"the event must not be flagged when the peer address could not be verified")
}

func TestProcess_SuppressionLogsDebug(t *testing.T) {
	// A suppressed hop must be traceable, otherwise "my analytics event is missing" has no trail.
	buf := captureLogs(t)
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	analytics.Process(loopbackEntry("LlmProvider", true))

	assert.False(t, mockPub.called)
	assert.Contains(t, buf.String(), "Suppressing internal loopback provider analytics event")
}

// TestProcess_ProxyCallPublishesExactlyOneEvent is the end-to-end shape of the bug this
// suppression exists for: a single client call to an LLM proxy traverses the listener twice, so
// the access-log service delivers two entries. Exactly one event must reach the publishers, and
// it must be the proxy's — that is the hop carrying the user identity, application and
// subscription; the provider hop is anonymous.
func TestProcess_ProxyCallPublishesExactlyOneEvent(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	// Hop 1 — the proxy's own event: real client peer, no marker.
	analytics.Process(createLogEntryWithAPITypeAndAddr("LlmProxy", "203.0.113.7"))
	// Hop 2 — the provider hop over the internal loopback: marker stamped by the proxy, and a
	// genuinely loopback socket peer.
	analytics.Process(loopbackEntry("LlmProvider", true))

	assert.Equal(t, 1, mockPub.count, "one client call must publish exactly one analytics event")
	require.NotNil(t, mockPub.event, "an event must have been published")
	assert.Equal(t, "LlmProxy", mockPub.event.API.APIType,
		"the surviving event must be the proxy's, not the anonymous provider hop")
}

// TestProcess_DirectProviderCallPublishesExactlyOneEvent is the counterpart: a provider invoked
// directly is a single hop and must still be counted once — the suppression must not reach it.
func TestProcess_DirectProviderCallPublishesExactlyOneEvent(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})
	mockPub := &mockPublisher{}
	analytics.publishers = append(analytics.publishers, mockPub)

	analytics.Process(createLogEntryWithAPITypeAndAddr("LlmProvider", "203.0.113.7"))

	assert.Equal(t, 1, mockPub.count, "a direct provider call must publish exactly one event")
	require.NotNil(t, mockPub.event, "an event must have been published")
	assert.Equal(t, "LlmProvider", mockPub.event.API.APIType)
}

func TestIsLoopbackAddress(t *testing.T) {
	assert.True(t, isLoopbackAddress("127.0.0.1"))
	assert.True(t, isLoopbackAddress("::1"))
	assert.True(t, isLoopbackAddress("127.0.0.5"))
	assert.False(t, isLoopbackAddress("192.168.1.1"))
	assert.False(t, isLoopbackAddress("10.0.0.1"))
	assert.False(t, isLoopbackAddress(""))
	assert.False(t, isLoopbackAddress("not-an-ip"))
}

func TestProcess_PanicRecovery(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Inject a panicking publisher
	panicPub := &panicPublisher{}
	analytics.publishers = append(analytics.publishers, panicPub)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APINameKey: "TestAPI",
	})

	// Should not panic - the defer/recover should catch it
	assert.NotPanics(t, func() {
		analytics.Process(logEntry)
	})
}

// panicPublisher is a test publisher that panics when Publish is called
type panicPublisher struct{}

func (p *panicPublisher) Publish(event *dto.Event) {
	panic("simulated panic in publisher")
}

// =============================================================================
// Constants Tests
// =============================================================================

func TestConstants(t *testing.T) {
	// Test that constants are defined correctly
	assert.Equal(t, "SUCCESS", string(EventCategorySuccess))
	assert.Equal(t, "FAULT", string(EventCategoryFault))
	assert.Equal(t, "INVALID", string(EventCategoryInvalid))
	assert.Equal(t, "TARGET_CONNECTIVITY", string(FaultCategoryTargetConnectivity))
	assert.Equal(t, "OTHER", string(FaultCategoryOther))
	assert.Equal(t, "default", DefaultAnalyticsPublisher)
	assert.Equal(t, "moesif", MoesifAnalyticsPublisher)
}

func TestMetadataKeys(t *testing.T) {
	// Test metadata key constants
	assert.Equal(t, "x-wso2-api-id", APIIDKey)
	assert.Equal(t, "x-wso2-api-name", APINameKey)
	assert.Equal(t, "x-wso2-api-version", APIVersionKey)
	assert.Equal(t, "x-wso2-application-id", AppIDKey)
	assert.Equal(t, "x-wso2-application-name", AppNameKey)
	assert.Equal(t, "UNKNOWN", Unknown)
}

func TestAIMetadataKeys(t *testing.T) {
	// Test AI-related metadata key constants
	assert.Equal(t, "aitoken:prompttokencount", PromptTokenCountMetadataKey)
	assert.Equal(t, "aitoken:completiontokencount", CompletionTokenCountMetadataKey)
	assert.Equal(t, "aitoken:totaltokencount", TotalTokenCountMetadataKey)
	assert.Equal(t, "aitoken:modelid", ModelIDMetadataKey)
	assert.Equal(t, "ai:providername", AIProviderNameMetadataKey)
	assert.Equal(t, "ai:providerversion", AIProviderAPIVersionMetadataKey)
	assert.Equal(t, "x-llm-cost", constants.LLMCostMetadataKey)
	assert.Equal(t, "llmCost", constants.LLMCostPropertyKey)
}

func TestResponseDetailConstants(t *testing.T) {
	assert.Equal(t, "via_upstream", UpstreamSuccessResponseDetail)
	assert.Equal(t, "ext_authz_denied", ExtAuthDeniedResponseDetail)
	assert.Equal(t, "ext_authz_error", ExtAuthErrorResponseDetail)
	assert.Equal(t, "route_not_found", RouteNotFoundResponseDetail)
}

func TestErrorCodeConstants(t *testing.T) {
	assert.Equal(t, 900800, APIThrottleOutErrorCode)
	assert.Equal(t, 900801, HardLimitExceededErrorCode)
	assert.Equal(t, 900802, ResourceThrottleOutErrorCode)
	assert.Equal(t, 900803, ApplicationThrottleOutErrorCode)
	assert.Equal(t, 900804, SubscriptionThrottleOutErrorCode)
	assert.Equal(t, 900805, BlockedErrorCode)
	assert.Equal(t, 900806, CustomPolicyThrottleOutErrorCode)
}

func TestHeaderKeyConstants(t *testing.T) {
	assert.Equal(t, "request_headers", RequestHeadersKey)
	assert.Equal(t, "response_headers", ResponseHeadersKey)
}

func TestRFC3339MillisFormat(t *testing.T) {
	assert.Equal(t, "2006-01-02T15:04:05.000Z07:00", RFC3339Millis)
}

// =============================================================================
// prepareAnalyticEvent Tests
// =============================================================================

func TestPrepareAnalyticEvent_WithFilterMetadata(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Create log entry with filter metadata containing analytics_data
	logEntry := createLogEntryWithMetadata(map[string]string{
		APIIDKey:      "api-123",
		APINameKey:    "TestAPI",
		APIVersionKey: "v1.0.0",
		APIContextKey: "/test",
		AppIDKey:      "app-456",
		AppNameKey:    "TestApp",
		AppOwnerKey:   "owner",
		AppKeyTypeKey: "PRODUCTION",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, "api-123", event.API.APIID)
	assert.Equal(t, "TestAPI", event.API.APIName)
	assert.Equal(t, "v1.0.0", event.API.APIVersion)
	assert.Equal(t, "/test", event.API.APIContext)
	assert.Equal(t, "app-456", event.Application.ApplicationID)
	assert.Equal(t, "TestApp", event.Application.ApplicationName)
}

// TestPrepareAnalyticEvent_NoResponseCode covers an access-log entry Envoy emits
// without a response code, e.g. when the client disconnects before any response is
// sent downstream. Reading the unset wrapper's .Value directly used to nil-deref;
// Process recovered the panic but dropped the event and logged "panic occurred".
func TestPrepareAnalyticEvent_NoResponseCode(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})

	logEntry := createLogEntryWithMetadata(map[string]string{APINameKey: "TestAPI"})
	logEntry.Response.ResponseCode = nil
	logEntry.Request.RequestId = ""
	if logEntry.CommonProperties != nil {
		logEntry.CommonProperties.StreamId = ""
	}

	var event *dto.Event
	require.NotPanics(t, func() { event = analytics.prepareAnalyticEvent(logEntry) })
	require.NotNil(t, event)
	assert.Equal(t, 0, event.ProxyResponseCode)
	assert.Equal(t, 0, event.Target.TargetResponseCode)
}

func TestPrepareAnalyticEvent_WithAnonymousApp(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Create log entry with UNKNOWN app ID
	logEntry := createLogEntryWithMetadata(map[string]string{
		AppIDKey: Unknown,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, anonymousValue, event.Application.ApplicationID)
	assert.Equal(t, anonymousValue, event.Application.ApplicationName)
}

func TestPrepareAnalyticEvent_WithAIMetadata(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Create log entry with AI metadata
	logEntry := createLogEntryWithMetadata(map[string]string{
		AIProviderNameMetadataKey:       "openai",
		AIProviderAPIVersionMetadataKey: "v1",
		ModelIDMetadataKey:              "gpt-4",
		PromptTokenCountMetadataKey:     "100",
		CompletionTokenCountMetadataKey: "50",
		TotalTokenCountMetadataKey:      "150",
	})

	logEntry.Request.RequestMethod = corev3.RequestMethod_POST
	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	// Check AI metadata is in properties
	aiMetadata, ok := event.Properties["aiMetadata"]
	require.True(t, ok)
	require.NotNil(t, aiMetadata)

	// Check token usage
	aiTokenUsage, ok := event.Properties["aiTokenUsage"].(dto.AITokenUsage)
	require.True(t, ok)
	assert.Equal(t, 100, aiTokenUsage.PromptToken)
	assert.Equal(t, 50, aiTokenUsage.CompletionToken)
	assert.Equal(t, 150, aiTokenUsage.TotalToken)
	require.NotNil(t, aiTokenUsage.Hour)

	aiUsage, ok := event.Properties[dto.PropKeyAIUsage].(dto.AIUsage)
	require.True(t, ok)
	require.NotNil(t, aiUsage.PromptTokens)
	require.NotNil(t, aiUsage.CompletionTokens)
	require.NotNil(t, aiUsage.TotalTokens)
	assert.Equal(t, 100, *aiUsage.PromptTokens)
	assert.Equal(t, 50, *aiUsage.CompletionTokens)
	assert.Equal(t, 150, *aiUsage.TotalTokens)
}

func TestPrepareAnalyticEvent_WithAIMetadataInvalidTokens(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Create log entry with invalid token counts (non-numeric)
	logEntry := createLogEntryWithMetadata(map[string]string{
		AIProviderNameMetadataKey:       "openai",
		PromptTokenCountMetadataKey:     "invalid",
		CompletionTokenCountMetadataKey: "not-a-number",
		TotalTokenCountMetadataKey:      "abc",
	})

	// Should not panic, should handle gracefully
	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)

	// The published metadata keeps reporting an unreadable count as 0, while the
	// usage that feeds ai_context reports it as not reported.
	aiTokenUsage, ok := event.Properties["aiTokenUsage"].(dto.AITokenUsage)
	require.True(t, ok)
	assert.Zero(t, aiTokenUsage.PromptToken)
	assert.Zero(t, aiTokenUsage.CompletionToken)
	assert.Zero(t, aiTokenUsage.TotalToken)

	aiUsage, ok := event.Properties[dto.PropKeyAIUsage].(dto.AIUsage)
	require.True(t, ok)
	assert.Nil(t, aiUsage.PromptTokens)
	assert.Nil(t, aiUsage.CompletionTokens)
	assert.Nil(t, aiUsage.TotalTokens)
}

// An embeddings response reports no completion count. It must stay unreported rather
// than become 0, while the other counts are still read.
func TestPrepareAnalyticEvent_WithAIMetadataMissingCompletionTokens(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})

	logEntry := createLogEntryWithMetadata(map[string]string{
		AIProviderNameMetadataKey:   "openai",
		ModelIDMetadataKey:          "text-embedding-3-small",
		PromptTokenCountMetadataKey: "8",
		TotalTokenCountMetadataKey:  "8",
	})

	logEntry.Request.RequestMethod = corev3.RequestMethod_POST
	event := analytics.prepareAnalyticEvent(logEntry)
	require.NotNil(t, event)

	aiUsage, ok := event.Properties[dto.PropKeyAIUsage].(dto.AIUsage)
	require.True(t, ok)
	require.NotNil(t, aiUsage.PromptTokens)
	assert.Equal(t, 8, *aiUsage.PromptTokens)
	assert.Nil(t, aiUsage.CompletionTokens)
	require.NotNil(t, aiUsage.TotalTokens)
	assert.Equal(t, 8, *aiUsage.TotalTokens)

	aiTokenUsage, ok := event.Properties["aiTokenUsage"].(dto.AITokenUsage)
	require.True(t, ok)
	assert.Zero(t, aiTokenUsage.CompletionToken)
}

func TestPrepareAnalyticEvent_WithLatencies(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithLatencies()

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	require.NotNil(t, event.Latencies)
	assert.True(t, event.Latencies.BackendLatency >= 0)

	// Total request duration (DS_RX_BEG → DS_TX_END). None of the other four is a
	// substitute: ResponseLatency starts at the first upstream response byte, so a
	// percentile computed from it measures the response phase rather than what the
	// caller waited.
	assert.Equal(t, int64(250), event.Latencies.Duration)        // 250ms
	assert.Equal(t, int64(100), event.Latencies.BackendLatency)  // 200ms - 100ms
	assert.Equal(t, int64(100), event.Latencies.ResponseLatency) // 250ms - 150ms

	// Traffic-log latencies are computed in microseconds from the same timepoints.
	require.NotNil(t, event.TrafficLogLatencies)
	assert.Equal(t, int64(250000), event.TrafficLogLatencies.DurationUs)               // DS_RX_BEG → DS_TX_END = 250ms
	assert.Equal(t, int64(50000), event.TrafficLogLatencies.RequestMediationLatencyUs) // 100ms - 50ms

	// The millisecond and microsecond paths describe the same span, so they must not
	// be able to drift apart.
	assert.Equal(t, event.Latencies.Duration*1000, event.TrafficLogLatencies.DurationUs)
}

func TestPrepareAnalyticEvent_WithUserID(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		UserIDMetadataKey: "user-123",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	userID, ok := event.Properties[UserIDMetadataKey]
	require.True(t, ok)
	assert.Equal(t, "user-123", userID)
}

// prepareAnalyticEvent copies the auth-context metadata the collector system policy
// stamps (gateway/system-policies/analytics) straight into Event.Properties, keyed 1:1
// with no case translation, so the stdout traffic-logging publisher's global properties
// can resolve $ctx:auth.* from it (see internal/analytics/publishers/global_properties.go).
func TestPrepareAnalyticEvent_WithAuthContextMetadata(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		dto.PropKeyAuthType:         "jwt",
		dto.PropKeyAuthIssuer:       "https://issuer.example.com",
		dto.PropKeyAuthCredentialID: "client-123",
		dto.PropKeyAuthTokenID:      "jti-abc",
		dto.PropKeyAuthAudience:     "aud1,aud2",
		dto.PropKeyAuthScopes:       "admin read",
		dto.PropKeyAuthProperties:   `{"tenant":"acme"}`,
		dto.PropKeyAuthAuthorized:   "true",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, "jwt", event.Properties[dto.PropKeyAuthType])
	assert.Equal(t, "https://issuer.example.com", event.Properties[dto.PropKeyAuthIssuer])
	assert.Equal(t, "client-123", event.Properties[dto.PropKeyAuthCredentialID])
	assert.Equal(t, "jti-abc", event.Properties[dto.PropKeyAuthTokenID])
	assert.Equal(t, "aud1,aud2", event.Properties[dto.PropKeyAuthAudience])
	assert.Equal(t, "admin read", event.Properties[dto.PropKeyAuthScopes])
	assert.Equal(t, "true", event.Properties[dto.PropKeyAuthAuthorized])
	assert.Equal(t, `{"tenant":"acme"}`, event.Properties[dto.PropKeyAuthProperties])
}

// Absent auth-context metadata (unauthenticated request) must not add any auth.* keys.
func TestPrepareAnalyticEvent_NoAuthContextMetadataOmitsKeys(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	for _, key := range []string{
		dto.PropKeyAuthType, dto.PropKeyAuthIssuer, dto.PropKeyAuthCredentialID,
		dto.PropKeyAuthTokenID, dto.PropKeyAuthAudience, dto.PropKeyAuthScopes, dto.PropKeyAuthProperties,
		dto.PropKeyAuthAuthorized,
	} {
		_, ok := event.Properties[key]
		assert.False(t, ok, "expected %s to be absent", key)
	}
}

// prepareAnalyticEvent copies the generic SharedContext.Metadata blob the collector
// system policy stamps (via populateGenericMetadata) straight into Event.Properties,
// same as the auth-context keys, so the stdout traffic-logging publisher's global
// properties can resolve $ctx:metadata['<key>'] from it.
func TestPrepareAnalyticEvent_WithGenericMetadata(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		dto.PropKeyMetadata: `{"applicationId":"app-42","isTrial":true}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, `{"applicationId":"app-42","isTrial":true}`, event.Properties[dto.PropKeyMetadata])
}

// Absent generic metadata (no policy wrote to SharedContext.Metadata) must not add
// the key at all.
func TestPrepareAnalyticEvent_NoGenericMetadataOmitsKey(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	_, ok := event.Properties[dto.PropKeyMetadata]
	assert.False(t, ok, "expected %s to be absent", dto.PropKeyMetadata)
}

func TestPrepareAnalyticEvent_WithLLMCost(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		AIProviderNameMetadataKey:    "openai",
		ModelIDMetadataKey:           "gpt-4",
		constants.LLMCostMetadataKey: "0.0000423100",
	})

	logEntry.Request.RequestMethod = corev3.RequestMethod_POST
	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	aiMetadataValue, ok := event.Properties["aiMetadata"]
	require.True(t, ok)
	aiMetadata, ok := aiMetadataValue.(dto.AIMetadata)
	require.True(t, ok)
	assert.Equal(t, 0.00004231, aiMetadata.LLMCost)
}

// Reading a stored result back (GET /responses/{id}) returns the original usage and, with
// llm-cost attached, its cost; neither may be counted again.
func TestPrepareAnalyticEvent_DropsUsageAndCostUnlessPost(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})
	for method, keep := range map[corev3.RequestMethod]bool{
		corev3.RequestMethod_POST:               true,
		corev3.RequestMethod_METHOD_UNSPECIFIED: true,
		corev3.RequestMethod_GET:                false,
		corev3.RequestMethod_DELETE:             false,
	} {
		logEntry := createLogEntryWithMetadata(map[string]string{
			AIProviderNameMetadataKey:       "openai",
			ModelIDMetadataKey:              "gpt-4o",
			PromptTokenCountMetadataKey:     "100",
			CompletionTokenCountMetadataKey: "50",
			TotalTokenCountMetadataKey:      "150",
			constants.LLMCostMetadataKey:    "0.001",
		})
		logEntry.Request.RequestMethod = method

		event := analytics.prepareAnalyticEvent(logEntry)

		aiMetadata, ok := event.Properties["aiMetadata"].(dto.AIMetadata)
		require.True(t, ok, method)
		assert.Equal(t, "gpt-4o", aiMetadata.Model, method)
		usage, ok := event.Properties[dto.PropKeyAIUsage].(dto.AIUsage)
		require.True(t, ok, method)
		tokenUsage, ok := event.Properties["aiTokenUsage"].(dto.AITokenUsage)
		require.True(t, ok, method)
		if keep {
			require.NotNil(t, usage.PromptTokens, method)
			assert.Equal(t, 100, tokenUsage.PromptToken, method)
			assert.Equal(t, 50, tokenUsage.CompletionToken, method)
			assert.Equal(t, 150, tokenUsage.TotalToken, method)
			assert.Equal(t, 0.001, aiMetadata.LLMCost, method)
		} else {
			assert.Zero(t, tokenUsage.PromptToken, method)
			assert.Zero(t, tokenUsage.CompletionToken, method)
			assert.Zero(t, tokenUsage.TotalToken, method)
			assert.Nil(t, usage.PromptTokens, method)
			assert.Nil(t, usage.CompletionTokens, method)
			assert.Nil(t, usage.TotalTokens, method)
			assert.Nil(t, aiMetadata.LLMCost, method)
		}
	}
}

func TestPrepareAnalyticEvent_WithGuardrailMetadata(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadataValues(map[string]*structpb.Value{
		constants.GuardrailHitMetadataKey:  structpb.NewBoolValue(true),
		constants.GuardrailNameMetadataKey: structpb.NewStringValue("word-count-guardrail"),
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	guardrailHit, exists := event.Properties[constants.GuardrailHitMetadataKey]
	require.True(t, exists)
	assert.IsType(t, true, guardrailHit)
	assert.Equal(t, true, guardrailHit)

	guardrailName, exists := event.Properties[constants.GuardrailNameMetadataKey]
	require.True(t, exists)
	assert.Equal(t, "word-count-guardrail", guardrailName)
}

func TestPrepareAnalyticEvent_WithRequestResponseHeaders(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		RequestHeadersKey:  `{"Content-Type": "application/json"}`,
		ResponseHeadersKey: `{"X-Custom": "value"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	reqHeaders, ok := event.Properties["requestHeaders"]
	require.True(t, ok)
	assert.Contains(t, reqHeaders, "Content-Type")
}

func TestPrepareAnalyticEvent_WithPayloadsEnabled(t *testing.T) {
	cfg := &config.Config{
		Collector: config.CollectorConfig{
			RequestBody:  true,
			ResponseBody: true,
		},
	}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	reqPayload, ok := event.Properties["request_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"key": "value"}`, reqPayload)

	respPayload, ok := event.Properties["response_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"result": "ok"}`, respPayload)
}

func TestPrepareAnalyticEvent_WithPayloadsDisabled(t *testing.T) {
	cfg := &config.Config{
		Collector: config.CollectorConfig{
			RequestBody:  false,
			ResponseBody: false,
		},
	}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	_, ok := event.Properties["request_payload"]
	assert.False(t, ok)
	_, ok = event.Properties["response_payload"]
	assert.False(t, ok)
}

func TestPrepareAnalyticEvent_RequestPayloadOnly(t *testing.T) {
	cfg := &config.Config{
		Collector: config.CollectorConfig{
			RequestBody:  true,
			ResponseBody: false,
		},
	}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	reqPayload, ok := event.Properties["request_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"key": "value"}`, reqPayload)
	_, ok = event.Properties["response_payload"]
	assert.False(t, ok)
}

func TestPrepareAnalyticEvent_ResponsePayloadOnly(t *testing.T) {
	cfg := &config.Config{
		Collector: config.CollectorConfig{
			RequestBody:  false,
			ResponseBody: true,
		},
	}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	_, ok := event.Properties["request_payload"]
	assert.False(t, ok)
	respPayload, ok := event.Properties["response_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"result": "ok"}`, respPayload)
}

func TestPrepareAnalyticEvent_LegacyAllowPayloadsFallback(t *testing.T) {
	cfg := validAnalyticsConfigForValidation(config.AnalyticsConfig{
		AllowPayloads: true,
	})
	require.NoError(t, cfg.Validate())

	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	reqPayload, ok := event.Properties["request_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"key": "value"}`, reqPayload)
	respPayload, ok := event.Properties["response_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"result": "ok"}`, respPayload)
}

func TestPrepareAnalyticEvent_AllowPayloadsWithoutValidationDoesNotCapture(t *testing.T) {
	cfg := &config.Config{
		Analytics: config.AnalyticsConfig{
			AllowPayloads: true,
		},
	}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	_, ok := event.Properties["request_payload"]
	assert.False(t, ok)
	_, ok = event.Properties["response_payload"]
	assert.False(t, ok)
}

func TestPrepareAnalyticEvent_NewFlagsOverrideLegacyAllowPayloads(t *testing.T) {
	cfg := validAnalyticsConfigForValidation(config.AnalyticsConfig{
		AllowPayloads:    true,
		SendRequestBody:  true,
		SendResponseBody: false,
	})
	require.NoError(t, cfg.Validate())

	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		"request_payload":  `{"key": "value"}`,
		"response_payload": `{"result": "ok"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	reqPayload, ok := event.Properties["request_payload"]
	require.True(t, ok)
	assert.Equal(t, `{"key": "value"}`, reqPayload)
	_, ok = event.Properties["response_payload"]
	assert.False(t, ok)
}

func TestPrepareAnalyticEvent_WithMCPAnalytics(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:               "Mcp",
		"mcp_session_id":         "session-123",
		"mcp_request_properties": `{"tool": "calculator", "action": "add"}`,
		"mcp_server_info":        `{"name": "math-server", "version": "1.0"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	mcpAnalytics, ok := event.Properties["mcpAnalytics"]
	require.True(t, ok)
	require.NotNil(t, mcpAnalytics)

	mcpMap, ok := mcpAnalytics.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "session-123", mcpMap["sessionId"])
}

func TestPrepareAnalyticEvent_MCPCapabilityContentTypeAndSizes(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:               "Mcp",
		"mcp_session_id":         "session-123",
		"mcp_request_properties": `{"jsonRpcMethod":"tools/call","capability":"TOOL","capabilityName":"calculator"}`,
		"response_content_type":  "text/event-stream",
	})
	// requestSize is sourced from the Envoy access-log request body byte count.
	logEntry.Request.RequestBodyBytes = 42

	event := analytics.prepareAnalyticEvent(logEntry)
	require.NotNil(t, event)

	// requestSize is published at the root level for all API kinds.
	assert.Equal(t, uint64(42), event.Properties["requestSize"])
	// responseContentType is captured from the system policy's response headers
	// and published at the root level (not duplicated inside mcpAnalytics).
	assert.Equal(t, "text/event-stream", event.Properties["responseContentType"])

	mcpAnalytics, ok := event.Properties["mcpAnalytics"]
	require.True(t, ok)
	mcpMap, ok := mcpAnalytics.(map[string]interface{})
	require.True(t, ok)

	// capability/capabilityName flow through from mcp_request_properties.
	assert.Equal(t, "TOOL", mcpMap["capability"])
	assert.Equal(t, "calculator", mcpMap["capabilityName"])
}

func TestPrepareAnalyticEvent_WithMCPAnalyticsInvalidJSON(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Create log entry with invalid JSON for MCP properties
	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:               "Mcp",
		"mcp_session_id":         "session-123",
		"mcp_request_properties": `{invalid json`,
		"mcp_server_info":        `{also invalid`,
	})

	// Should not panic, should fallback to raw string
	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	mcpAnalytics, ok := event.Properties["mcpAnalytics"]
	require.True(t, ok)
	require.NotNil(t, mcpAnalytics)
}

func TestPrepareAnalyticEvent_WithGraphQLAnalytics(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:                   "GraphQLApi",
		"graphql_request_properties": `{"operationName":"CreatePost","operationType":"mutation"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	graphqlAnalytics, ok := event.Properties["graphqlAnalytics"]
	require.True(t, ok)
	require.NotNil(t, graphqlAnalytics)

	graphqlMap, ok := graphqlAnalytics.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "CreatePost", graphqlMap["operationName"])
	assert.Equal(t, "mutation", graphqlMap["operationType"])
}

func TestPrepareAnalyticEvent_WithGraphQLAnalyticsInvalidJSON(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	// Create log entry with invalid JSON for GraphQL properties
	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:                   "GraphQLApi",
		"graphql_request_properties": `{invalid json`,
	})

	// Should not panic, should fallback to raw string
	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	graphqlAnalytics, ok := event.Properties["graphqlAnalytics"]
	require.True(t, ok)
	require.NotNil(t, graphqlAnalytics)

	graphqlMap, ok := graphqlAnalytics.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, `{invalid json`, graphqlMap["graphql_request_properties"])
}

func TestPrepareAnalyticEvent_WithGraphQLResponseErrorProperties(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:                    "GraphQLApi",
		"graphql_request_properties":  `{"operationName":"CreatePost","operationType":"mutation"}`,
		"graphql_response_properties": `{"isError":true,"errorCount":1,"errorCode":"BAD_USER_INPUT"}`,
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	graphqlAnalytics, ok := event.Properties["graphqlAnalytics"]
	require.True(t, ok)

	graphqlMap, ok := graphqlAnalytics.(map[string]interface{})
	require.True(t, ok)
	// Request- and response-phase properties merge into the same map.
	assert.Equal(t, "CreatePost", graphqlMap["operationName"])
	assert.Equal(t, "mutation", graphqlMap["operationType"])
	assert.Equal(t, true, graphqlMap["isError"])
	assert.Equal(t, float64(1), graphqlMap["errorCount"])
	assert.Equal(t, "BAD_USER_INPUT", graphqlMap["errorCode"])
}

func TestPrepareAnalyticEvent_WithGraphQLResponseErrorPropertiesInvalidJSON(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:                    "GraphQLApi",
		"graphql_response_properties": `{invalid json`,
	})

	// Should not panic, should fallback to raw string
	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	graphqlAnalytics, ok := event.Properties["graphqlAnalytics"]
	require.True(t, ok)

	graphqlMap, ok := graphqlAnalytics.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, `{invalid json`, graphqlMap["graphql_response_properties"])
}

func TestPrepareAnalyticEvent_NonGraphQLAPIDoesNotGetGraphQLAnalytics(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey: "RestApi",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	_, ok := event.Properties["graphqlAnalytics"]
	assert.False(t, ok)
}

func TestPrepareAnalyticEvent_WithEmptyUserName(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APIUserNameKey: "",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	// Empty username should be set to Unknown
	assert.Equal(t, Unknown, event.Properties["userName"])
}

func TestPrepareAnalyticEvent_WithResponseContentType(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithResponseHeaders(map[string]string{
		"content-type": "application/json",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, "application/json", event.Properties["responseContentType"])
}

// The analytics system policy captures response_content_type into metadata for all API
// kinds (the Envoy access log carries no response headers). Verify a non-MCP (REST) API
// sources responseContentType from that metadata rather than falling back to Unknown.
func TestPrepareAnalyticEvent_ResponseContentTypeFromMetadataNonMCP(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey:              "Rest",
		"response_content_type": "application/json",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, "application/json", event.Properties["responseContentType"])
}

// When neither metadata nor the access-log header carries a content type, the value
// falls back to Unknown.
func TestPrepareAnalyticEvent_ResponseContentTypeFallbackUnknown(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey: "Rest",
	})

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, Unknown, event.Properties["responseContentType"])
}

func TestPrepareAnalyticEvent_WithCorrelationID(t *testing.T) {
	cfg := &config.Config{}
	analytics := NewAnalytics(cfg)

	logEntry := createLogEntryWithStreamID("stream-correlation-123")

	event := analytics.prepareAnalyticEvent(logEntry)

	require.NotNil(t, event)
	assert.Equal(t, "stream-correlation-123", event.MetaInfo.CorrelationID)
}

// =============================================================================
// Helper Functions for Creating Test Log Entries
// =============================================================================

func createLogEntryWithMetadata(metadata map[string]string) *v3.HTTPAccessLogEntry {
	fields := make(map[string]*structpb.Value)
	for key, value := range metadata {
		fields[key] = structpb.NewStringValue(value)
	}

	return createLogEntryWithMetadataValues(fields)
}

func createLogEntryWithMetadataValues(metadata map[string]*structpb.Value) *v3.HTTPAccessLogEntry {

	return &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			Metadata: &corev3.Metadata{
				FilterMetadata: map[string]*structpb.Struct{
					constants.ExtProcFilterName: {
						Fields: map[string]*structpb.Value{
							"analytics_data": structpb.NewStructValue(&structpb.Struct{
								Fields: metadata,
							}),
						},
					},
				},
			},
			DownstreamRemoteAddress: &corev3.Address{
				Address: &corev3.Address_SocketAddress{
					SocketAddress: &corev3.SocketAddress{
						Address: "192.168.1.1",
					},
				},
			},
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
			Authority:     "api.example.com",
			Path:          "/test/resource",
			UserAgent:     "test-agent",
		},
		Response: &v3.HTTPResponseProperties{
			ResponseCode:    wrapperspb.UInt32(200),
			ResponseHeaders: map[string]string{},
		},
	}
}

func createLogEntryWithLatencies() *v3.HTTPAccessLogEntry {
	return &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			TimeToLastRxByte:           &durationpb.Duration{Seconds: 0, Nanos: 50000000},  // 50ms - request fully received from client
			TimeToFirstUpstreamTxByte:  &durationpb.Duration{Seconds: 0, Nanos: 100000000}, // 100ms - start sending to backend
			TimeToFirstUpstreamRxByte:  &durationpb.Duration{Seconds: 0, Nanos: 150000000}, // 150ms - start receiving from backend
			TimeToLastUpstreamRxByte:   &durationpb.Duration{Seconds: 0, Nanos: 200000000}, // 200ms - finish receiving from backend
			TimeToLastDownstreamTxByte: &durationpb.Duration{Seconds: 0, Nanos: 250000000}, // 250ms - finish sending to client
			DownstreamRemoteAddress: &corev3.Address{
				Address: &corev3.Address_SocketAddress{
					SocketAddress: &corev3.SocketAddress{
						Address: "192.168.1.1",
					},
				},
			},
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
		},
		Response: &v3.HTTPResponseProperties{
			ResponseCode: wrapperspb.UInt32(200),
		},
	}
}

func createLogEntryWithResponseHeaders(headers map[string]string) *v3.HTTPAccessLogEntry {
	return &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			DownstreamRemoteAddress: &corev3.Address{
				Address: &corev3.Address_SocketAddress{
					SocketAddress: &corev3.SocketAddress{
						Address: "192.168.1.1",
					},
				},
			},
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
		},
		Response: &v3.HTTPResponseProperties{
			ResponseCode:    wrapperspb.UInt32(200),
			ResponseHeaders: headers,
		},
	}
}

func createLogEntryWithStreamID(streamID string) *v3.HTTPAccessLogEntry {
	return &v3.HTTPAccessLogEntry{
		CommonProperties: &v3.AccessLogCommon{
			StreamId: streamID,
			DownstreamRemoteAddress: &corev3.Address{
				Address: &corev3.Address_SocketAddress{
					SocketAddress: &corev3.SocketAddress{
						Address: "192.168.1.1",
					},
				},
			},
		},
		Request: &v3.HTTPRequestProperties{
			RequestMethod: corev3.RequestMethod_GET,
			RequestId:     "fallback-request-id",
		},
		Response: &v3.HTTPResponseProperties{
			ResponseCode: wrapperspb.UInt32(200),
		},
	}
}

// The concrete request path is the only record of what a client actually asked
// for: the route template groups requests for an operation, and for a request
// that matched no route there is no template at all. The query string is cut off
// here rather than at each publisher, because an API key or token in a query
// parameter is an ordinary pattern in this product and publishers forward
// analytics to third parties.
func TestPrepareAnalyticEvent_RequestPathDropsQueryString(t *testing.T) {
	for name, tc := range map[string]struct {
		path string
		want interface{} // nil = the property must be absent
	}{
		"no query":              {"/petstore/pet/12345", "/petstore/pet/12345"},
		"single param":          {"/petstore/pet/12345?apikey=secret", "/petstore/pet/12345"},
		"multiple params":       {"/search?q=cat&token=abc123&page=2", "/search"},
		"empty query":           {"/petstore/pet/12345?", "/petstore/pet/12345"},
		"query only":            {"?apikey=secret", nil},
		"root":                  {"/", "/"},
		"absent path":           {"", nil},
		"encoded question mark": {"/pet/a%3Fb", "/pet/a%3Fb"},
	} {
		t.Run(name, func(t *testing.T) {
			logEntry := createLogEntryWithMetadata(map[string]string{})
			logEntry.Request.Path = tc.path

			event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(logEntry)
			actual, present := event.Properties[constants.RequestPathPropertyKey]

			if tc.want == nil {
				if present {
					t.Errorf("%s = %v; want absent", constants.RequestPathPropertyKey, actual)
				}
				return
			}
			if !present {
				t.Fatalf("%s is missing for path %q", constants.RequestPathPropertyKey, tc.path)
			}
			if actual != tc.want {
				t.Errorf("%s = %v, want %v", constants.RequestPathPropertyKey, actual, tc.want)
			}
		})
	}
}

// APIResourceTemplate comes from Envoy's original_path (the pre-rewrite :path,
// which every proxied route here produces via context-path stripping), so it
// carries the client's query string just as Path does. It reaches http.route on
// the OTel publisher, the Moesif uri and the traffic-log path, so it is cut at
// this same single point rather than at each of them.
func TestPrepareAnalyticEvent_APIResourceTemplateDropsQueryString(t *testing.T) {
	for name, tc := range map[string]struct {
		originalPath string
		path         string
		want         string
	}{
		"no query":              {"/petstore/pet/12345", "/pet/12345", "/petstore/pet/12345"},
		"single param":          {"/petstore/pet/12345?apikey=secret", "/pet/12345", "/petstore/pet/12345"},
		"multiple params":       {"/search?q=cat&token=abc123", "/search", "/search"},
		"empty query":           {"/petstore/pet?", "/pet", "/petstore/pet"},
		"query only":            {"?apikey=secret", "/pet", ""},
		"absent original path":  {"", "/pet/12345", ""},
		"encoded question mark": {"/pet/a%3Fb", "/a%3Fb", "/pet/a%3Fb"},
		// The reviewer's case: the rewritten Path is clean while the pre-rewrite
		// OriginalPath still carries the credential.
		"query only on original path": {"/petstore/pet?apikey=secret", "/pet", "/petstore/pet"},
	} {
		t.Run(name, func(t *testing.T) {
			logEntry := createLogEntryWithMetadata(map[string]string{})
			logEntry.Request.OriginalPath = tc.originalPath
			logEntry.Request.Path = tc.path

			event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(logEntry)

			if got := event.Operation.APIResourceTemplate; got != tc.want {
				t.Errorf("APIResourceTemplate = %q, want %q", got, tc.want)
			}
			if strings.Contains(event.Operation.APIResourceTemplate, "?") {
				t.Errorf("APIResourceTemplate %q still carries a query string",
					event.Operation.APIResourceTemplate)
			}
		})
	}
}

// Target.Destination reaches three consumers — the OTel publisher's
// wso2.upstream.destination, the traffic log's destination field, and the
// target.destination policy expression — so the query string is stripped at this
// single point rather than in each of them. An API key or token in a query
// parameter is an ordinary pattern here, and all three carry records off-box.
func TestPrepareAnalyticEvent_DestinationDropsQueryString(t *testing.T) {
	for name, tc := range map[string]struct {
		authority string
		path      string
		want      string
	}{
		"no query":        {"api.example.com", "/orders/v1.0/listings", "api.example.com/orders/v1.0/listings"},
		"credential":      {"api.example.com", "/orders/v1.0/listings?apikey=secret", "api.example.com/orders/v1.0/listings"},
		"multiple params": {"localhost:8080", "/nofilter/anything?q=1&token=abc", "localhost:8080/nofilter/anything"},
		"bare question":   {"localhost:8080", "/everything?", "localhost:8080/everything"},
		"no path":         {"api.example.com", "", "api.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			logEntry := createLogEntryWithMetadata(map[string]string{})
			logEntry.Request.Authority = tc.authority
			logEntry.Request.Path = tc.path

			event := NewAnalytics(&config.Config{}).prepareAnalyticEvent(logEntry)
			if event.Target == nil {
				t.Fatal("event.Target is nil")
			}
			if event.Target.Destination != tc.want {
				t.Errorf("Destination = %q, want %q", event.Target.Destination, tc.want)
			}
			if strings.Contains(event.Target.Destination, "?") {
				t.Errorf("Destination %q still carries a query string", event.Target.Destination)
			}
		})
	}
}

// The trace context the ext_proc handler stamped reaches the event (#3738).
func TestPrepareAnalyticEvent_TraceContext(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})

	event := analytics.prepareAnalyticEvent(createLogEntryWithMetadata(map[string]string{
		APINameKey: "TestAPI",
		TraceIDKey: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanIDKey:  "00f067aa0ba902b7",
	}))
	require.NotNil(t, event)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", event.MetaInfo.TraceID)
	assert.Equal(t, "00f067aa0ba902b7", event.MetaInfo.SpanID)

	untraced := analytics.prepareAnalyticEvent(createLogEntryWithMetadata(map[string]string{APINameKey: "TestAPI"}))
	require.NotNil(t, untraced)
	assert.Empty(t, untraced.MetaInfo.TraceID)

	// A policy's top-level metadata cannot set or override them: only the engine writes
	// analytics_data.
	entry := createLogEntryWithMetadata(map[string]string{
		APINameKey: "TestAPI",
		TraceIDKey: "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanIDKey:  "00f067aa0ba902b7",
	})
	fields := entry.CommonProperties.Metadata.FilterMetadata[constants.ExtProcFilterName].Fields
	fields[TraceIDKey] = structpb.NewStringValue("0af7651916cd43dd8448eb211c80319c")
	fields[SpanIDKey] = structpb.NewStringValue("b7ad6b7169203331")
	event = analytics.prepareAnalyticEvent(entry)
	require.NotNil(t, event)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", event.MetaInfo.TraceID)
	assert.Equal(t, "00f067aa0ba902b7", event.MetaInfo.SpanID)

	spoofed := createLogEntryWithMetadata(map[string]string{APINameKey: "TestAPI"})
	fields = spoofed.CommonProperties.Metadata.FilterMetadata[constants.ExtProcFilterName].Fields
	fields[TraceIDKey] = structpb.NewStringValue("0af7651916cd43dd8448eb211c80319c")
	event = analytics.prepareAnalyticEvent(spoofed)
	require.NotNil(t, event)
	assert.Empty(t, event.MetaInfo.TraceID)
}

func TestPrepareAnalyticEvent_WithModelGatewayProperties(t *testing.T) {
	analytics := NewAnalytics(&config.Config{})

	logEntry := createLogEntryWithMetadata(map[string]string{
		APITypeKey: "LlmProxy",
		ModelPropertiesMetadataKey: `{"handle":"gpt","name":"gpt-4o","target":"openai",` +
			`"providerHandle":"openai-prod","providerTemplate":"openai","providerDisplayName":"OpenAI Prod"}`,
	})
	event := analytics.prepareAnalyticEvent(logEntry)
	require.NotNil(t, event)
	props, ok := event.Properties[ModelAnalyticsProperty].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "gpt", props["handle"])
	assert.Equal(t, "openai-prod", props["providerHandle"])

	// Every other request is unchanged.
	event = analytics.prepareAnalyticEvent(createLogEntryWithMetadata(map[string]string{APITypeKey: "LlmProxy"}))
	require.NotNil(t, event)
	_, present := event.Properties[ModelAnalyticsProperty]
	assert.False(t, present)

	// A malformed block is dropped, not reported raw.
	event = analytics.prepareAnalyticEvent(createLogEntryWithMetadata(map[string]string{
		APITypeKey: "LlmProxy", ModelPropertiesMetadataKey: `{bad`,
	}))
	_, present = event.Properties[ModelAnalyticsProperty]
	assert.False(t, present)
}
