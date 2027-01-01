/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs LLC licenses this file to you under the Apache License,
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

package kernel

import (
	"context"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocconfigv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/correlation"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/headers"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

type skippableAnalyticsStub struct {
	canSkip        bool
	reqHeaders     map[string]string
	respHeaderHits int
	postHits       int
}

func (p *skippableAnalyticsStub) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeProcess,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *skippableAnalyticsStub) CanSkipResponseHeaders() bool {
	return p.canSkip
}

func (p *skippableAnalyticsStub) OnRequestHeaders(_ context.Context, _ *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	if len(p.reqHeaders) == 0 {
		return policy.UpstreamRequestHeaderModifications{}
	}
	return policy.UpstreamRequestHeaderModifications{
		AnalyticsMetadata: map[string]any{
			analytics.RequestHeadersKey: p.reqHeaders,
		},
	}
}

func (p *skippableAnalyticsStub) OnResponseHeaders(_ context.Context, _ *policy.ResponseHeaderContext, _ map[string]interface{}) policy.ResponseHeaderAction {
	p.respHeaderHits++
	return policy.DownstreamResponseHeaderModifications{
		AnalyticsMetadata: map[string]any{"from_resp_headers": true},
	}
}

func (p *skippableAnalyticsStub) CollectPostRequestAnalytics(shared *policy.SharedContext) map[string]any {
	p.postHits++
	if shared == nil || (shared.AuthContext == nil && len(shared.Metadata) == 0) {
		return nil
	}
	out := make(map[string]any)
	if shared.AuthContext != nil && shared.AuthContext.Authenticated && shared.AuthContext.Subject != "" {
		out["x-wso2-user-id"] = shared.AuthContext.Subject
	}
	for k, v := range shared.Metadata {
		out["md:"+k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

type authRequestOnlyPolicy struct {
	subject string
	metaKey string
	metaVal any
}

func (p *authRequestOnlyPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *authRequestOnlyPolicy) OnRequestHeaders(_ context.Context, ctx *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	if p.subject != "" {
		ctx.SharedContext.AuthContext = &policy.AuthContext{
			Authenticated: true,
			Authorized:    true,
			Subject:       p.subject,
			AuthType:      "api-key",
		}
	}
	if p.metaKey != "" {
		ctx.SharedContext.Metadata[p.metaKey] = p.metaVal
	}
	return policy.UpstreamRequestHeaderModifications{
		HeadersToSet: map[string]string{"x-auth-done": "true"},
	}
}

type authRequestBodyPolicy struct {
	metaKey string
	metaVal any
}

func (p *authRequestBodyPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeSkip,
		RequestBodyMode:    policy.BodyModeBuffer,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *authRequestBodyPolicy) OnRequestBody(_ context.Context, ctx *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	ctx.SharedContext.Metadata[p.metaKey] = p.metaVal
	return policy.UpstreamRequestModifications{}
}

type streamingRequestOnlyPolicy struct {
	metaKey        string
	metaVal        any
	chunkAnalytics map[string]any
}

func (p *streamingRequestOnlyPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeSkip,
		RequestBodyMode:    policy.BodyModeStream,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *streamingRequestOnlyPolicy) OnRequestBody(_ context.Context, _ *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	return nil
}

func (p *streamingRequestOnlyPolicy) NeedsMoreRequestData(_ []byte) bool { return false }

func (p *streamingRequestOnlyPolicy) OnRequestBodyChunk(_ context.Context, ctx *policy.RequestStreamContext, chunk *policy.StreamBody, _ map[string]interface{}) policy.StreamingRequestAction {
	if chunk.EndOfStream && p.metaKey != "" {
		ctx.SharedContext.Metadata[p.metaKey] = p.metaVal
	}
	if chunk.EndOfStream && len(p.chunkAnalytics) > 0 {
		return policy.ForwardRequestChunk{AnalyticsMetadata: p.chunkAnalytics}
	}
	return policy.ForwardRequestChunk{}
}

type regularResponseHeaderPolicy struct {
	hits int
}

func (p *regularResponseHeaderPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeSkip,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeProcess,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *regularResponseHeaderPolicy) OnResponseHeaders(_ context.Context, _ *policy.ResponseHeaderContext, _ map[string]interface{}) policy.ResponseHeaderAction {
	p.hits++
	return policy.DownstreamResponseHeaderModifications{
		HeadersToSet: map[string]string{"x-resp-policy": "ran"},
	}
}

type abortAwareRequestOnlyPolicy struct{}

func (p *abortAwareRequestOnlyPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (p *abortAwareRequestOnlyPolicy) OnRequestHeaders(_ context.Context, _ *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	return policy.UpstreamRequestHeaderModifications{}
}

func (p *abortAwareRequestOnlyPolicy) OnResponseAborted(_ *policy.SharedContext, _ int) {}

func TestApplyResponseHeaderSkipCapability(t *testing.T) {
	cond := "request.path == '/x'"
	tests := []struct {
		name  string
		chain *registry.PolicyChain
		want  bool
	}{
		{
			name:  "empty chain",
			chain: &registry.PolicyChain{},
			want:  true,
		},
		{
			name: "request-only policy",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&authRequestOnlyPolicy{}},
				PolicySpecs: []policy.PolicySpec{{Name: "auth", Enabled: true}},
			},
			want: true,
		},
		{
			name: "skippable response header policy",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&skippableAnalyticsStub{canSkip: true}, &authRequestOnlyPolicy{}},
				PolicySpecs: []policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "auth", Enabled: true}},
			},
			want: true,
		},
		{
			name: "skippable policy returning false",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&skippableAnalyticsStub{canSkip: false}},
				PolicySpecs: []policy.PolicySpec{{Name: "analytics", Enabled: true}},
			},
			want: false,
		},
		{
			name: "non-skippable response header policy",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&skippableAnalyticsStub{canSkip: true}, &regularResponseHeaderPolicy{}},
				PolicySpecs: []policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "resp", Enabled: true}},
			},
			want: false,
		},
		{
			name: "disabled non-skippable response header policy ignored",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&skippableAnalyticsStub{canSkip: true}, &regularResponseHeaderPolicy{}},
				PolicySpecs: []policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "resp", Enabled: false}},
			},
			want: true,
		},
		{
			name: "requires response body blocks skip",
			chain: &registry.PolicyChain{
				Policies:             []policy.Policy{&skippableAnalyticsStub{canSkip: true}},
				PolicySpecs:          []policy.PolicySpec{{Name: "analytics", Enabled: true}},
				RequiresResponseBody: true,
			},
			want: false,
		},
		{
			name: "responseAbortedPolicy blocks skip",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&abortAwareRequestOnlyPolicy{}},
				PolicySpecs: []policy.PolicySpec{{Name: "abort", Enabled: true}},
			},
			want: false,
		},
		{
			name: "execution condition on skippable policy blocks skip",
			chain: &registry.PolicyChain{
				Policies:    []policy.Policy{&skippableAnalyticsStub{canSkip: true}},
				PolicySpecs: []policy.PolicySpec{{Name: "analytics", Enabled: true, ExecutionCondition: &cond}},
			},
			want: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ApplyResponseHeaderSkipCapability(tc.chain)
			assert.Equal(t, tc.want, tc.chain.ResponseHeadersSkippable)
		})
	}
	assert.NotPanics(t, func() { ApplyResponseHeaderSkipCapability(nil) })
}

func TestShouldSkipResponseHeaders_FailClosedGuards(t *testing.T) {
	newEC := func(opts ...ServerOption) *PolicyExecutionContext {
		k := NewKernel()
		srv := NewExternalProcessorServer(k, executor.NewChainExecutor(nil, nil, nil), config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil, opts...)
		chain := &registry.PolicyChain{ResponseHeadersSkippable: true}
		ec := newPolicyExecutionContext(srv, "test-route", chain)
		ec.sharedCtx = &policy.SharedContext{APIKind: policy.APIKindRestApi}
		ec.phase = phaseRequestHeaders
		return ec
	}

	t.Run("eligible REST request skips", func(t *testing.T) {
		ec := newEC()
		assert.True(t, ec.shouldSkipResponseHeaders())
		assert.Equal(t, extprocconfigv3.ProcessingMode_SKIP, ec.getModeOverride().ResponseHeaderMode)
	})

	for _, kind := range []policy.APIKind{"", policy.APIKindMCP, policy.APIKindLlmProvider, policy.APIKindLlmProxy, policy.APIKindAgent, policy.APIKindGraphQL} {
		t.Run("non-REST kind "+string(kind), func(t *testing.T) {
			ec := newEC()
			ec.sharedCtx.APIKind = kind
			assert.False(t, ec.shouldSkipResponseHeaders())
			assert.Equal(t, extprocconfigv3.ProcessingMode_SEND, ec.getModeOverride().ResponseHeaderMode)
		})
	}

	t.Run("nil sharedCtx", func(t *testing.T) {
		ec := newEC()
		ec.sharedCtx = nil
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("pending deferred binding", func(t *testing.T) {
		ec := newEC()
		ec.pending = &pendingResolution{}
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("boundAtBodyPhase", func(t *testing.T) {
		ec := newEC()
		ec.boundAtBodyPhase = true
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("RequiresResponseBody", func(t *testing.T) {
		ec := newEC()
		ec.policyChain.RequiresResponseBody = true
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("handleUpstreamFaults with HasFaultPolicies", func(t *testing.T) {
		ec := newEC(WithHandleUpstreamFaults(true))
		ec.policyChain.HasFaultPolicies = true
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("errorFormatterEnabled", func(t *testing.T) {
		ec := newEC(WithErrorFormatterKinds([]string{string(policy.APIKindRestApi)}))
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("route errorFormat", func(t *testing.T) {
		ec := newEC()
		ec.errorFormat = "openai"
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("genai active", func(t *testing.T) {
		ec := newEC()
		ec.genai.kind = policy.APIKindLlmProvider
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("recording rootSpan", func(t *testing.T) {
		ec := newEC()
		tp := sdktrace.NewTracerProvider()
		defer func() { _ = tp.Shutdown(context.Background()) }()
		_, span := tp.Tracer("test").Start(context.Background(), "root")
		defer span.End()
		ec.rootSpan = span
		assert.False(t, ec.shouldSkipResponseHeaders())
	})

	t.Run("noop rootSpan still skips", func(t *testing.T) {
		ec := newEC()
		_, span := noop.NewTracerProvider().Tracer("test").Start(context.Background(), "root")
		ec.rootSpan = span
		assert.True(t, ec.shouldSkipResponseHeaders())
	})
}

func makeSkipTestServer(t *testing.T, routeKey string, policies []policy.Policy, specs []policy.PolicySpec, store *correlation.Store) *ExternalProcessorServer {
	t.Helper()
	k := NewKernel()
	hasBody := false
	reqStream := true
	hasReqBodyPol := false
	for _, p := range policies {
		m := p.Mode()
		if m.RequestBodyMode == policy.BodyModeBuffer || m.RequestBodyMode == policy.BodyModeStream {
			hasBody = true
			hasReqBodyPol = true
			if m.RequestBodyMode != policy.BodyModeStream {
				reqStream = false
			}
		}
	}
	if !hasReqBodyPol {
		reqStream = false
	}
	chain := &registry.PolicyChain{
		Policies:                 policies,
		PolicySpecs:              specs,
		RequiresRequestHeader:    true,
		RequiresRequestBody:      hasBody,
		SupportsRequestStreaming: reqStream,
	}
	ApplyResponseHeaderSkipCapability(chain)
	k.RegisterRoute(routeKey, chain)
	rc := &RouteConfig{
		Metadata: RouteMetadata{
			RouteName:  routeKey,
			APIId:      "api-1",
			APIName:    "orders",
			APIVersion: "v1",
			Context:    "/orders",
			APIKind:    string(policy.APIKindRestApi),
		},
	}
	require.NoError(t, PrepareRoute(resolver.DefaultRegistry(), routeKey, rc))
	k.ApplyWholeRouteConfigs(map[string]*RouteConfig{routeKey: rc})
	return NewExternalProcessorServer(k, executor.NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test")), config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, store)
}

func makeReqHeadersMsg(routeKey string, endOfStream bool, extra map[string]string) *extprocv3.ProcessingRequest {
	hdrs := []*corev3.HeaderValue{
		{Key: ":method", RawValue: []byte("GET")},
		{Key: ":path", RawValue: []byte("/orders")},
		{Key: ":authority", RawValue: []byte("example.com")},
		{Key: ":scheme", RawValue: []byte("https")},
	}
	for k, v := range extra {
		hdrs = append(hdrs, &corev3.HeaderValue{Key: k, RawValue: []byte(v)})
	}
	return &extprocv3.ProcessingRequest{
		Attributes: map[string]*structpb.Struct{
			constants.ExtProcFilter: {
				Fields: map[string]*structpb.Value{
					"xds.route_name": structpb.NewStringValue(routeKey),
				},
			},
		},
		Request: &extprocv3.ProcessingRequest_RequestHeaders{
			RequestHeaders: &extprocv3.HttpHeaders{
				Headers:     &corev3.HeaderMap{Headers: hdrs},
				EndOfStream: endOfStream,
			},
		},
	}
}

func extractAnalyticsFields(t *testing.T, resp *extprocv3.ProcessingResponse) map[string]any {
	t.Helper()
	require.NotNil(t, resp.DynamicMetadata)
	ns, ok := resp.DynamicMetadata.Fields[constants.ExtProcFilterName]
	require.True(t, ok, "missing ext_proc namespace in DynamicMetadata")
	ad, ok := ns.GetStructValue().Fields["analytics_data"]
	require.True(t, ok, "missing analytics_data in ext_proc namespace")
	return ad.GetStructValue().AsMap()
}

func TestProcess_SkipsResponseHeadersAndEmitsPostRequestAnalytics(t *testing.T) {
	analyticsPol := &skippableAnalyticsStub{canSkip: true, reqHeaders: map[string]string{"x-req": "1"}}
	authPol := &authRequestOnlyPolicy{subject: "alice", metaKey: "plan", metaVal: "pro"}
	store := correlation.NewStore(100, time.Minute, 4)
	srv := makeSkipTestServer(t, "rest-skip",
		[]policy.Policy{analyticsPol, authPol},
		[]policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "auth", Enabled: true}},
		store,
	)

	stream := newMockStream([]*extprocv3.ProcessingRequest{
		makeReqHeadersMsg("rest-skip", true, nil),
	})
	require.NoError(t, srv.Process(stream))
	require.Len(t, stream.responses, 1)

	resp := stream.responses[0]
	require.NotNil(t, resp.ModeOverride)
	assert.Equal(t, extprocconfigv3.ProcessingMode_SKIP, resp.ModeOverride.ResponseHeaderMode)
	assert.Equal(t, 1, analyticsPol.postHits)
	assert.Equal(t, 0, analyticsPol.respHeaderHits)

	md := extractAnalyticsFields(t, resp)
	assert.Equal(t, "alice", md["x-wso2-user-id"])
	assert.Equal(t, "pro", md["md:plan"])

	// Correlation store entry must survive stream io.EOF (not discarded).
	tok, ok := md[analytics.CorrelationTokenKey].(string)
	require.True(t, ok)
	require.NotEmpty(t, tok)
	payload, found := store.Take(tok)
	require.True(t, found)
	assert.Equal(t, "1", headers.Flatten(payload.RequestHeaders)["x-req"])
}

func TestProcess_MixedChainKeepsResponseHeadersSend(t *testing.T) {
	analyticsPol := &skippableAnalyticsStub{canSkip: true}
	respPol := &regularResponseHeaderPolicy{}
	srv := makeSkipTestServer(t, "rest-mixed",
		[]policy.Policy{analyticsPol, respPol},
		[]policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "resp", Enabled: true}},
		nil,
	)

	stream := newMockStream([]*extprocv3.ProcessingRequest{
		makeReqHeadersMsg("rest-mixed", true, nil),
		{
			Request: &extprocv3.ProcessingRequest_ResponseHeaders{
				ResponseHeaders: &extprocv3.HttpHeaders{
					Headers:     &corev3.HeaderMap{Headers: []*corev3.HeaderValue{{Key: ":status", RawValue: []byte("200")}}},
					EndOfStream: true,
				},
			},
		},
	})
	require.NoError(t, srv.Process(stream))
	require.Len(t, stream.responses, 2)

	assert.Equal(t, extprocconfigv3.ProcessingMode_SEND, stream.responses[0].ModeOverride.ResponseHeaderMode)
	assert.Equal(t, 0, analyticsPol.postHits)
	assert.Equal(t, 1, analyticsPol.respHeaderHits)
	assert.Equal(t, 1, respPol.hits)
}

func TestProcess_RequestBodyAndStreamingEOSCollectPostRequestAnalytics(t *testing.T) {
	t.Run("bodyless inline merge", func(t *testing.T) {
		analyticsPol := &skippableAnalyticsStub{canSkip: true}
		bodyPol := &authRequestBodyPolicy{metaKey: "body_flag", metaVal: "inline"}
		srv := makeSkipTestServer(t, "rest-body-inline",
			[]policy.Policy{analyticsPol, bodyPol},
			[]policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "body", Enabled: true}},
			nil,
		)
		stream := newMockStream([]*extprocv3.ProcessingRequest{
			makeReqHeadersMsg("rest-body-inline", true, nil),
		})
		require.NoError(t, srv.Process(stream))
		require.Len(t, stream.responses, 1)
		assert.Equal(t, extprocconfigv3.ProcessingMode_SKIP, stream.responses[0].ModeOverride.ResponseHeaderMode)
		assert.Equal(t, 1, analyticsPol.postHits)
		assert.Equal(t, "inline", extractAnalyticsFields(t, stream.responses[0])["md:body_flag"])
	})

	t.Run("buffered request body", func(t *testing.T) {
		analyticsPol := &skippableAnalyticsStub{canSkip: true}
		bodyPol := &authRequestBodyPolicy{metaKey: "body_flag", metaVal: "buffered"}
		srv := makeSkipTestServer(t, "rest-body-buf",
			[]policy.Policy{analyticsPol, bodyPol},
			[]policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "body", Enabled: true}},
			nil,
		)
		stream := newMockStream([]*extprocv3.ProcessingRequest{
			makeReqHeadersMsg("rest-body-buf", false, nil),
			{
				Request: &extprocv3.ProcessingRequest_RequestBody{
					RequestBody: &extprocv3.HttpBody{Body: []byte("hello"), EndOfStream: true},
				},
			},
		})
		require.NoError(t, srv.Process(stream))
		require.Len(t, stream.responses, 2)
		assert.Equal(t, extprocconfigv3.ProcessingMode_SKIP, stream.responses[0].ModeOverride.ResponseHeaderMode)
		assert.Equal(t, 1, analyticsPol.postHits, "post-request analytics must run only on final request phase")
		assert.Equal(t, "buffered", extractAnalyticsFields(t, stream.responses[1])["md:body_flag"])
	})

	t.Run("streaming request body EOS preserves earlier analytics", func(t *testing.T) {
		analyticsPol := &skippableAnalyticsStub{canSkip: true, reqHeaders: map[string]string{"h": "v"}}
		streamPol := &streamingRequestOnlyPolicy{metaKey: "stream_flag", metaVal: "eos"}
		srv := makeSkipTestServer(t, "rest-body-stream",
			[]policy.Policy{analyticsPol, streamPol},
			[]policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "stream", Enabled: true}},
			nil,
		)
		stream := newMockStream([]*extprocv3.ProcessingRequest{
			makeReqHeadersMsg("rest-body-stream", false, map[string]string{"transfer-encoding": "chunked"}),
			{
				Request: &extprocv3.ProcessingRequest_RequestBody{
					RequestBody: &extprocv3.HttpBody{Body: []byte("part1"), EndOfStream: false},
				},
			},
			{
				Request: &extprocv3.ProcessingRequest_RequestBody{
					RequestBody: &extprocv3.HttpBody{Body: []byte("part2"), EndOfStream: true},
				},
			},
		})
		require.NoError(t, srv.Process(stream))
		require.Len(t, stream.responses, 3)
		assert.Equal(t, extprocconfigv3.ProcessingMode_SKIP, stream.responses[0].ModeOverride.ResponseHeaderMode)
		assert.Equal(t, 1, analyticsPol.postHits)
		md := extractAnalyticsFields(t, stream.responses[2])
		assert.Equal(t, "eos", md["md:stream_flag"])
		assert.Contains(t, md, analytics.RequestHeadersKey)
	})

	t.Run("streaming request body EOS preserves earlier analytics when post-request collector returns empty", func(t *testing.T) {
		analyticsPol := &skippableAnalyticsStub{canSkip: true, reqHeaders: map[string]string{"h": "v"}}
		streamPol := &streamingRequestOnlyPolicy{chunkAnalytics: map[string]any{"chunk_metric": "ok"}}
		srv := makeSkipTestServer(t, "rest-body-stream-empty-post",
			[]policy.Policy{analyticsPol, streamPol},
			[]policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "stream", Enabled: true}},
			nil,
		)
		stream := newMockStream([]*extprocv3.ProcessingRequest{
			makeReqHeadersMsg("rest-body-stream-empty-post", false, map[string]string{"transfer-encoding": "chunked"}),
			{
				Request: &extprocv3.ProcessingRequest_RequestBody{
					RequestBody: &extprocv3.HttpBody{Body: []byte("part1"), EndOfStream: false},
				},
			},
			{
				Request: &extprocv3.ProcessingRequest_RequestBody{
					RequestBody: &extprocv3.HttpBody{Body: []byte("part2"), EndOfStream: true},
				},
			},
		})
		require.NoError(t, srv.Process(stream))
		require.Len(t, stream.responses, 3)
		assert.Equal(t, extprocconfigv3.ProcessingMode_SKIP, stream.responses[0].ModeOverride.ResponseHeaderMode)
		assert.Equal(t, 1, analyticsPol.postHits)
		md := extractAnalyticsFields(t, stream.responses[2])
		assert.Equal(t, "ok", md["chunk_metric"])
		assert.Contains(t, md, analytics.RequestHeadersKey)
	})
}

func TestCollectPostRequestAnalytics_ZeroAllocsWhenEmpty(t *testing.T) {
	pol := &skippableAnalyticsStub{canSkip: true}
	shared := &policy.SharedContext{APIKind: policy.APIKindRestApi}
	allocs := testing.AllocsPerRun(100, func() {
		if pol.CollectPostRequestAnalytics(shared) != nil {
			t.Fatal("expected nil")
		}
	})
	assert.Zero(t, allocs)
}

func BenchmarkProcess_SkipVsSendResponseHeaders(b *testing.B) {
	reqHdr := makeReqHeadersMsg("bench-route", true, nil)
	respHdr := &extprocv3.ProcessingRequest{
		Request: &extprocv3.ProcessingRequest_ResponseHeaders{
			ResponseHeaders: &extprocv3.HttpHeaders{
				Headers:     &corev3.HeaderMap{Headers: []*corev3.HeaderValue{{Key: ":status", RawValue: []byte("200")}}},
				EndOfStream: true,
			},
		},
	}

	b.Run("Skip_1RPC", func(b *testing.B) {
		k := NewKernel()
		pols := []policy.Policy{&skippableAnalyticsStub{canSkip: true}, &authRequestOnlyPolicy{subject: "alice"}}
		specs := []policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "auth", Enabled: true}}
		chain := &registry.PolicyChain{Policies: pols, PolicySpecs: specs, RequiresRequestHeader: true}
		ApplyResponseHeaderSkipCapability(chain)
		k.RegisterRoute("bench-route", chain)
		rc := &RouteConfig{
			Metadata: RouteMetadata{RouteName: "bench-route", APIId: "api-1", APIName: "orders", APIVersion: "v1", Context: "/orders", APIKind: string(policy.APIKindRestApi)},
		}
		if err := PrepareRoute(resolver.DefaultRegistry(), "bench-route", rc); err != nil {
			b.Fatal(err)
		}
		k.ApplyWholeRouteConfigs(map[string]*RouteConfig{"bench-route": rc})
		srv := NewExternalProcessorServer(k, executor.NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test")), config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil)
		msgs := []*extprocv3.ProcessingRequest{reqHdr}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			stream := &mockExtProcStream{requests: msgs, responses: make([]*extprocv3.ProcessingResponse, 0, 1), ctx: context.Background()}
			if err := srv.Process(stream); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Send_2RPC", func(b *testing.B) {
		k := NewKernel()
		pols := []policy.Policy{&skippableAnalyticsStub{canSkip: false}, &authRequestOnlyPolicy{subject: "alice"}}
		specs := []policy.PolicySpec{{Name: "analytics", Enabled: true}, {Name: "auth", Enabled: true}}
		chain := &registry.PolicyChain{Policies: pols, PolicySpecs: specs, RequiresRequestHeader: true}
		ApplyResponseHeaderSkipCapability(chain)
		k.RegisterRoute("bench-route", chain)
		rc := &RouteConfig{
			Metadata: RouteMetadata{RouteName: "bench-route", APIId: "api-1", APIName: "orders", APIVersion: "v1", Context: "/orders", APIKind: string(policy.APIKindRestApi)},
		}
		if err := PrepareRoute(resolver.DefaultRegistry(), "bench-route", rc); err != nil {
			b.Fatal(err)
		}
		k.ApplyWholeRouteConfigs(map[string]*RouteConfig{"bench-route": rc})
		srv := NewExternalProcessorServer(k, executor.NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test")), config.TracingConfig{}, "", testMaxDecompressedBytes, testMaxDecompressedBytes, nil)
		msgs := []*extprocv3.ProcessingRequest{reqHdr, respHdr}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			stream := &mockExtProcStream{requests: msgs, responses: make([]*extprocv3.ProcessingResponse, 0, 2), ctx: context.Background()}
			if err := srv.Process(stream); err != nil {
				b.Fatal(err)
			}
		}
	})
}
