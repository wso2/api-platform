/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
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

package kernel

import (
	"bytes"
	"compress/gzip"
	"context"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/wso2/api-platform/gateway/common/agentproto"
	"github.com/wso2/api-platform/gateway/common/responseorigin"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Every test here drives ExternalProcessorServer.Process and reads what it sent, so a response path
// that forgets the stamp fails.

// ─── policies with a fixed answer, one type per phase ───────────────────────

type originRequestHeaders struct{ action policy.RequestHeaderAction }

func (p originRequestHeaders) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{RequestHeaderMode: policy.HeaderModeProcess}
}
func (p originRequestHeaders) OnRequestHeaders(context.Context, *policy.RequestHeaderContext, map[string]interface{}) policy.RequestHeaderAction {
	return p.action
}

type originRequestBody struct{ action policy.RequestAction }

func (p originRequestBody) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{RequestBodyMode: policy.BodyModeBuffer}
}
func (p originRequestBody) OnRequestBody(context.Context, *policy.RequestContext, map[string]interface{}) policy.RequestAction {
	return p.action
}

type originResponseHeaders struct{ action policy.ResponseHeaderAction }

func (p originResponseHeaders) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{ResponseHeaderMode: policy.HeaderModeProcess}
}
func (p originResponseHeaders) OnResponseHeaders(context.Context, *policy.ResponseHeaderContext, map[string]interface{}) policy.ResponseHeaderAction {
	return p.action
}

type originResponseBody struct{ action policy.ResponseAction }

func (p originResponseBody) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{ResponseBodyMode: policy.BodyModeBuffer}
}
func (p originResponseBody) OnResponseBody(context.Context, *policy.ResponseContext, map[string]interface{}) policy.ResponseAction {
	return p.action
}

type originResponseStream struct {
	originResponseBody
	chunk policy.StreamingResponseAction
}

func (p originResponseStream) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{ResponseBodyMode: policy.BodyModeStream}
}
func (p originResponseStream) NeedsMoreResponseData([]byte) bool { return false }
func (p originResponseStream) OnResponseBodyChunk(context.Context, *policy.ResponseStreamContext, *policy.StreamBody, map[string]interface{}) policy.StreamingResponseAction {
	return p.chunk
}

type originFault struct{ status int }

func (p originFault) Mode() policy.ProcessingMode { return policy.ProcessingMode{} }
func (p originFault) OnFault(context.Context, *policy.FaultContext, map[string]interface{}) *policy.FaultResponse {
	return &policy.FaultResponse{StatusCode: &p.status, Body: []byte(`{"formatted":true}`)}
}

// ─── driving the engine ─────────────────────────────────────────────────────

const originRoute = "GET|/orders|example.com"

type namedPolicy struct {
	name string
	impl policy.Policy
}

// originChain builds a chain through BuildPolicyChain, so the body modes are the real ones. It puts a
// policy that takes part in no phase before the given ones, as the gateway puts its own policies: a
// name taken from the wrong end of the chain is then a wrong name.
func originChain(t *testing.T, policies, faults []namedPolicy) *registry.PolicyChain {
	t.Helper()
	policies = append([]namedPolicy{{"first-in-chain", originFault{}}}, policies...)
	reg := &registry.PolicyRegistry{Policies: make(map[string]*registry.PolicyEntry)}
	require.NoError(t, reg.SetConfig(map[string]interface{}{}))
	specs := make([]policy.PolicySpec, 0, len(policies))
	for _, p := range policies {
		require.NoError(t, reg.Register(&policy.PolicyDefinition{Name: p.name, Version: "v1.0.0"},
			func(policy.PolicyMetadata, map[string]interface{}) (policy.Policy, error) { return p.impl, nil }))
		specs = append(specs, policy.PolicySpec{Name: p.name, Version: "v1", Enabled: true})
	}
	chain, err := NewKernel().BuildPolicyChain(originRoute, specs, reg, policy.PolicyMetadata{})
	require.NoError(t, err)
	for _, f := range faults {
		chain.FaultPolicies = append(chain.FaultPolicies, f.impl)
		chain.FaultPolicySpecs = append(chain.FaultPolicySpecs, policy.PolicySpec{Name: f.name, Version: "v1", Enabled: true})
	}
	chain.HasFaultPolicies = len(faults) > 0
	ApplyFaultPoliciesBodyRequirement(chain)
	return chain
}

func newOriginServer(maxBytes int64, cel executor.CELEvaluator, opts ...ServerOption) (*ExternalProcessorServer, *Kernel) {
	k := NewKernel()
	exec := executor.NewChainExecutor(nil, cel, noop.NewTracerProvider().Tracer(""))
	return NewExternalProcessorServer(k, exec, config.TracingConfig{}, "", maxBytes, maxBytes, nil, opts...), k
}

func withBody(req *extprocv3.ProcessingRequest) *extprocv3.ProcessingRequest {
	req.GetRequestHeaders().EndOfStream = false
	return req
}

func withHeader(req *extprocv3.ProcessingRequest, key, value string) *extprocv3.ProcessingRequest {
	headers := req.GetRequestHeaders()
	if headers == nil {
		headers = req.GetResponseHeaders()
	}
	headers.Headers.Headers = append(headers.Headers.Headers, &corev3.HeaderValue{Key: key, RawValue: []byte(value)})
	return req
}

func bodylessResponse(status string) *extprocv3.ProcessingRequest {
	req := responseHeadersReq(status)
	req.GetResponseHeaders().EndOfStream = true
	return req
}

func originOf(resp *extprocv3.ProcessingResponse) map[string]interface{} {
	value := resp.GetDynamicMetadata().GetFields()[constants.ExtProcFilterName].GetStructValue().
		GetFields()[responseorigin.MetadataKey]
	if value == nil {
		return nil
	}
	return value.GetStructValue().AsMap()
}

func origin(detail, policyName, phase string, originalStatus int) map[string]interface{} {
	out := map[string]interface{}{"detail": detail}
	if policyName != "" {
		out["policy"], out["policyPhase"] = policyName, phase
	}
	if originalStatus != 0 {
		out["originalStatus"] = float64(originalStatus)
	}
	return out
}

// assertOrigin runs the exchange and checks that only its last response carries want, or that none
// carries an origin when want is nil. It returns the last response.
func assertOrigin(t *testing.T, server *ExternalProcessorServer, exchange []*extprocv3.ProcessingRequest, want map[string]interface{}) *extprocv3.ProcessingResponse {
	t.Helper()
	stream := newMockStream(exchange)
	require.NoError(t, server.Process(stream))
	require.Len(t, stream.responses, len(exchange))

	for i, resp := range stream.responses {
		if want == nil || i < len(stream.responses)-1 {
			assert.Nil(t, originOf(resp), "response %d must not be stamped", i)
			assert.Nil(t, resp.GetImmediateResponse(), "response %d", i)
			continue
		}
		assert.Equal(t, want, originOf(resp))
		assert.Empty(t, resp.GetImmediateResponse().GetDetails(),
			"details reach every log that reads Envoy's own account, an operator's format included")
	}
	return stream.responses[len(stream.responses)-1]
}

func setStatus(status int) policy.DownstreamResponseModifications {
	return policy.DownstreamResponseModifications{StatusCode: &status}
}

// rejectWith is a guardrail's rejection. A real one carries analytics data as well, which the
// translators handle on a branch of its own.
func rejectWith(status int) policy.DownstreamResponseModifications {
	return policy.DownstreamResponseModifications{StatusCode: &status, IsFault: true, Body: []byte("rejected"),
		AnalyticsMetadata: map[string]any{constants.GuardrailHitMetadataKey: true}}
}

// ─── policies that send the response themselves ─────────────────────────────

func TestResponseOrigin_ImmediateResponse(t *testing.T) {
	get := func() *extprocv3.ProcessingRequest { return requestHeadersReq(originRoute, "GET", "/orders") }
	post := func() *extprocv3.ProcessingRequest {
		return withBody(requestHeadersReq(originRoute, "POST", "/orders"))
	}

	for _, tc := range []struct {
		name     string
		policies []namedPolicy
		faults   []namedPolicy
		exchange []*extprocv3.ProcessingRequest
		want     map[string]interface{}
		// wantStatus is the status sent to the client, where the case turns on it.
		wantStatus int
	}{
		{
			name: "request headers, error status with no declaration",
			policies: []namedPolicy{
				{"set-headers", originRequestHeaders{policy.UpstreamRequestHeaderModifications{}}},
				{"api-key-auth", originRequestHeaders{policy.ImmediateResponse{StatusCode: 401}}},
			},
			exchange: []*extprocv3.ProcessingRequest{get()},
			want:     origin("policy_response{api-key-auth}", "api-key-auth", "request_headers", 0),
		},
		{
			name:     "request headers, a normal answer",
			policies: []namedPolicy{{"cors", originRequestHeaders{policy.ImmediateResponse{StatusCode: 204}}}},
			exchange: []*extprocv3.ProcessingRequest{get()},
			want:     origin("policy_response{cors}", "cors", "request_headers", 0),
		},
		{
			name:     "request headers, a declared failure on a 200",
			policies: []namedPolicy{{"mcp-acl-list", originRequestHeaders{policy.ImmediateResponse{StatusCode: 200, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{get()},
			want:     origin("policy_response{mcp-acl-list|fault}", "mcp-acl-list", "request_headers", 0),
		},
		{
			name:     "request headers, a declared failure that Envoy sends as a gRPC 200",
			policies: []namedPolicy{{"api-key-auth", originRequestHeaders{policy.ImmediateResponse{StatusCode: 401, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{withHeader(get(), "content-type", "application/grpc+proto")},
			want:     origin("policy_response{api-key-auth|fault}", "api-key-auth", "request_headers", 0),
		},
		{
			name:     "request headers, a declared failure that keeps its status because gRPC-Web is not gRPC",
			policies: []namedPolicy{{"api-key-auth", originRequestHeaders{policy.ImmediateResponse{StatusCode: 401, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{withHeader(get(), "content-type", "application/grpc-web")},
			want:     origin("policy_response{api-key-auth}", "api-key-auth", "request_headers", 0),
		},
		{
			name:       "a fault policy sends a declared failure as a 200",
			policies:   []namedPolicy{{"api-key-auth", originRequestHeaders{policy.ImmediateResponse{StatusCode: 401, IsFault: true}}}},
			faults:     []namedPolicy{{"error-response-formatter", originFault{status: 200}}},
			exchange:   []*extprocv3.ProcessingRequest{get()},
			want:       origin("policy_response{api-key-auth|fault}", "api-key-auth", "request_headers", 0),
			wantStatus: 200,
		},
		{
			name:       "a fault policy sends an undeclared failure as a 200",
			policies:   []namedPolicy{{"api-key-auth", originRequestHeaders{policy.ImmediateResponse{StatusCode: 401}}}},
			faults:     []namedPolicy{{"error-response-formatter", originFault{status: 200}}},
			exchange:   []*extprocv3.ProcessingRequest{get()},
			want:       origin("policy_response{api-key-auth}", "api-key-auth", "request_headers", 0),
			wantStatus: 200,
		},
		{
			name:       "a fault policy gives a failure declared on a 200 an error status",
			policies:   []namedPolicy{{"mcp-acl-list", originRequestHeaders{policy.ImmediateResponse{StatusCode: 200, IsFault: true}}}},
			faults:     []namedPolicy{{"error-response-formatter", originFault{status: 500}}},
			exchange:   []*extprocv3.ProcessingRequest{get()},
			want:       origin("policy_response{mcp-acl-list}", "mcp-acl-list", "request_headers", 0),
			wantStatus: 500,
		},
		{
			name:     "request body",
			policies: []namedPolicy{{"word-count-guardrail", originRequestBody{policy.ImmediateResponse{StatusCode: 422, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{post(), requestBodyReq("one two")},
			want:     origin("policy_response{word-count-guardrail}", "word-count-guardrail", "request_body", 0),
		},
		{
			name:     "a request body policy run inline for a request with no body",
			policies: []namedPolicy{{"word-count-guardrail", originRequestBody{policy.ImmediateResponse{StatusCode: 422, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{get()},
			want:     origin("policy_response{word-count-guardrail}", "word-count-guardrail", "request_body", 0),
		},
		{
			name:     "response headers",
			policies: []namedPolicy{{"header-guard", originResponseHeaders{policy.ImmediateResponse{StatusCode: 502}}}},
			exchange: []*extprocv3.ProcessingRequest{get(), responseHeadersReq("200")},
			want:     origin("policy_response{header-guard}", "header-guard", "response_headers", 200),
		},
		{
			name:     "response body, replacing a backend error with an answer",
			policies: []namedPolicy{{"fallback", originResponseBody{policy.ImmediateResponse{StatusCode: 200}}}},
			exchange: []*extprocv3.ProcessingRequest{get(), responseHeadersReq("500"), responseBodyReq("boom")},
			want:     origin("policy_response{fallback}", "fallback", "response_body", 500),
		},
		{
			name:     "response body, a failure sent inside a 200",
			policies: []namedPolicy{{"content-safety", originResponseBody{policy.ImmediateResponse{StatusCode: 200, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{get(), responseHeadersReq("200"), responseBodyReq("{}")},
			want:     origin("policy_response{content-safety|fault}", "content-safety", "response_body", 200),
		},
		{
			name:     "a response body policy run inline for a response with no body",
			policies: []namedPolicy{{"json-schema-guardrail", originResponseBody{policy.ImmediateResponse{StatusCode: 422, IsFault: true}}}},
			exchange: []*extprocv3.ProcessingRequest{get(), bodylessResponse("200")},
			want:     origin("policy_response{json-schema-guardrail}", "json-schema-guardrail", "response_body", 200),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, k := newOriginServer(testMaxDecompressedBytes, nil)
			registerTestRoute(k, originRoute, originChain(t, tc.policies, tc.faults))
			last := assertOrigin(t, server, tc.exchange, tc.want)
			if tc.wantStatus != 0 {
				assert.Equal(t, tc.wantStatus, int(last.GetImmediateResponse().GetStatus().GetCode()))
			}
		})
	}
}

// ─── policies that change a backend response ────────────────────────────────

func TestResponseOrigin_BackendResponse(t *testing.T) {
	body := func(name string, action policy.ResponseAction) namedPolicy {
		return namedPolicy{name, originResponseBody{action}}
	}
	formatter := func(status int) []namedPolicy {
		return []namedPolicy{{"error-response-formatter", originFault{status: status}}}
	}

	for _, tc := range []struct {
		name           string
		policies       []namedPolicy
		faults         []namedPolicy
		upstreamFaults bool
		backend        string
		want           map[string]interface{}
		wantStatus     string // the :status sent to the client, where the case turns on it
	}{
		{
			name:     "a good response turned into a declared failure",
			policies: []namedPolicy{body("word-count-guardrail", rejectWith(422))},
			backend:  "200",
			want:     origin("policy_response{word-count-guardrail}", "word-count-guardrail", "response_body", 200),
		},
		{
			name:     "a good response turned into an error without a declaration",
			policies: []namedPolicy{body("interceptor-service", setStatus(503))},
			backend:  "200",
			want:     origin("policy_response{interceptor-service}", "interceptor-service", "response_body", 200),
		},
		{
			name:     "a backend error given another status",
			policies: []namedPolicy{body("interceptor-service", setStatus(503))},
			backend:  "500",
			want:     origin("policy_response{interceptor-service}", "interceptor-service", "response_body", 500),
		},
		{
			name:     "a backend error given the same status",
			policies: []namedPolicy{body("interceptor-service", setStatus(500))},
			backend:  "500",
			want:     origin("policy_response{interceptor-service}", "interceptor-service", "response_body", 500),
		},
		{
			name:     "a backend error hidden",
			policies: []namedPolicy{body("interceptor-service", setStatus(200))},
			backend:  "500",
			want:     origin("policy_response{interceptor-service}", "interceptor-service", "response_body", 500),
		},
		{
			name:     "a failure declared on a 200 with no status set",
			policies: []namedPolicy{body("mcp-screening", policy.DownstreamResponseModifications{IsFault: true, Body: []byte("{}")})},
			backend:  "200",
			want:     origin("policy_response{mcp-screening|fault}", "mcp-screening", "response_body", 200),
		},
		{
			name:     "a failure declared on a backend error with no status set",
			policies: []namedPolicy{body("mcp-screening", policy.DownstreamResponseModifications{IsFault: true, Body: []byte("{}")})},
			backend:  "500",
			want:     origin("policy_response{mcp-screening}", "mcp-screening", "response_body", 500),
		},
		{
			name:       "a declared failure sent as a 200 in place of a backend error",
			policies:   []namedPolicy{body("mcp-screening", rejectWith(200))},
			backend:    "500",
			want:       origin("policy_response{mcp-screening|fault}", "mcp-screening", "response_body", 500),
			wantStatus: "200",
		},
		{
			// The response phases run a chain last to first, so guardrail-a runs last and its
			// status is the one sent.
			name:       "two guardrails reject, the one whose status is sent is named",
			policies:   []namedPolicy{body("guardrail-a", rejectWith(422)), body("guardrail-b", rejectWith(446))},
			backend:    "200",
			want:       origin("policy_response{guardrail-a}", "guardrail-a", "response_body", 200),
			wantStatus: "422",
		},
		{
			// Only the named policy's own declaration marks the label.
			name:       "a later policy replaces a declared failure without declaring one",
			policies:   []namedPolicy{body("interceptor-service", setStatus(200)), body("word-count-guardrail", rejectWith(422))},
			backend:    "200",
			want:       origin("policy_response{interceptor-service}", "interceptor-service", "response_body", 200),
			wantStatus: "200",
		},
		{
			name: "a later policy that only edits the body decides nothing",
			policies: []namedPolicy{
				body("json-xml-mediator", policy.DownstreamResponseModifications{Body: []byte("<e/>")}),
				body("word-count-guardrail", rejectWith(422)),
			},
			backend:    "200",
			want:       origin("policy_response{word-count-guardrail}", "word-count-guardrail", "response_body", 200),
			wantStatus: "422",
		},
		{
			name:       "a fault policy does not hide the guardrail it reshaped",
			policies:   []namedPolicy{body("word-count-guardrail", rejectWith(422))},
			faults:     formatter(400),
			backend:    "200",
			want:       origin("policy_response{word-count-guardrail}", "word-count-guardrail", "response_body", 200),
			wantStatus: "400",
		},
		{
			name:       "a fault policy sends a declared rejection as a 200",
			policies:   []namedPolicy{body("word-count-guardrail", rejectWith(422))},
			faults:     formatter(200),
			backend:    "200",
			want:       origin("policy_response{word-count-guardrail|fault}", "word-count-guardrail", "response_body", 200),
			wantStatus: "200",
		},
		{
			name:       "a fault policy sends an undeclared error as a 200",
			policies:   []namedPolicy{body("interceptor-service", setStatus(503))},
			faults:     formatter(200),
			backend:    "200",
			want:       origin("policy_response{interceptor-service}", "interceptor-service", "response_body", 200),
			wantStatus: "200",
		},
		{
			name:       "a fault policy gives a failure declared on a 200 an error status",
			policies:   []namedPolicy{body("mcp-screening", rejectWith(200))},
			faults:     formatter(500),
			backend:    "200",
			want:       origin("policy_response{mcp-screening}", "mcp-screening", "response_body", 200),
			wantStatus: "500",
		},
		{
			// Neither declares a failure: hiding a backend error is what they are for.
			name: "the last fault policy is named when no response policy decided",
			faults: []namedPolicy{
				{"first-formatter", originFault{status: 503}}, {"error-response-formatter", originFault{status: 200}}},
			upstreamFaults: true,
			backend:        "500",
			want:           origin("policy_response{error-response-formatter}", "error-response-formatter", "response_body", 500),
			wantStatus:     "200",
		},
		{
			// The mark depends on the status sent, which another policy set.
			name: "a later policy declares a failure and leaves the status of an earlier rejection",
			policies: []namedPolicy{
				body("mcp-screening", policy.DownstreamResponseModifications{IsFault: true, Body: []byte("{}")}),
				body("word-count-guardrail", rejectWith(422)),
			},
			backend:    "200",
			want:       origin("policy_response{mcp-screening}", "mcp-screening", "response_body", 200),
			wantStatus: "422",
		},
		{
			name:     "only the body changed",
			policies: []namedPolicy{body("json-xml-mediator", policy.DownstreamResponseModifications{Body: []byte("{}")})},
			backend:  "500",
		},
		{
			name: "only headers changed",
			policies: []namedPolicy{body("set-headers", policy.DownstreamResponseModifications{
				HeadersToSet: map[string]string{"x-a": "b"}})},
			backend: "500",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, k := newOriginServer(testMaxDecompressedBytes, nil, WithHandleUpstreamFaults(tc.upstreamFaults))
			registerTestRoute(k, originRoute, originChain(t, tc.policies, tc.faults))
			request := func() *extprocv3.ProcessingRequest { return requestHeadersReq(originRoute, "GET", "/orders") }

			last := assertOrigin(t, server, []*extprocv3.ProcessingRequest{
				request(), responseHeadersReq(tc.backend), responseBodyReq(`{"a":1}`)}, tc.want)
			if tc.wantStatus != "" {
				assert.Equal(t, tc.wantStatus, headerOpsFromBodyResponse(t, last)[":status"])
			}
			// The same policies run inline when the backend sends no body.
			assertOrigin(t, server, []*extprocv3.ProcessingRequest{request(), bodylessResponse(tc.backend)}, tc.want)
		})
	}
}

// ─── streamed responses ─────────────────────────────────────────────────────

func TestResponseOrigin_StreamedResponse(t *testing.T) {
	sse := func(status string) *extprocv3.ProcessingRequest {
		return withHeader(responseHeadersReq(status), "content-type", "text/event-stream")
	}
	request := func() *extprocv3.ProcessingRequest { return requestHeadersReq(originRoute, "GET", "/chat") }
	run := func(t *testing.T, backend string, action policy.StreamingResponseAction, exchange ...*extprocv3.ProcessingRequest) *mockExtProcStream {
		t.Helper()
		server, k := newOriginServer(testMaxDecompressedBytes, nil)
		registerTestRoute(k, originRoute, originChain(t, []namedPolicy{
			{"word-count-guardrail", originResponseStream{chunk: action}}}, nil))
		stream := newMockStream(append([]*extprocv3.ProcessingRequest{request(), sse(backend)}, exchange...))
		require.NoError(t, server.Process(stream))
		require.Len(t, stream.responses, 2+len(exchange))
		return stream
	}

	t.Run("cut as a failure, stamped once", func(t *testing.T) {
		stream := run(t, "200", policy.TerminateResponseChunk{Body: []byte("data: stop\n\n"), IsFault: true,
			AnalyticsMetadata: map[string]any{constants.GuardrailHitMetadataKey: true}},
			responseChunkReq("data: a\n\n", false), responseChunkReq("data: b\n\n", true))
		assert.Equal(t, origin("policy_response{word-count-guardrail|fault}", "word-count-guardrail", "response_body_stream", 200),
			originOf(stream.responses[2]))
		assert.Nil(t, originOf(stream.responses[3]), "chunks suppressed after the cut say nothing new")
	})

	t.Run("cut as a failure on the last chunk", func(t *testing.T) {
		stream := run(t, "200", policy.TerminateResponseChunk{Body: []byte("data: stop\n\n"), IsFault: true},
			responseChunkReq("data: a\n\n", true))
		assert.Equal(t, origin("policy_response{word-count-guardrail|fault}", "word-count-guardrail", "response_body_stream", 200),
			originOf(stream.responses[2]))
	})

	t.Run("cut as a failure after an error status", func(t *testing.T) {
		stream := run(t, "500", policy.TerminateResponseChunk{Body: []byte("data: stop\n\n"), IsFault: true},
			responseChunkReq("data: a\n\n", false))
		assert.Equal(t, origin("policy_response{word-count-guardrail}", "word-count-guardrail", "response_body_stream", 500),
			originOf(stream.responses[2]))
	})

	t.Run("closed cleanly", func(t *testing.T) {
		stream := run(t, "200", policy.TerminateResponseChunk{Body: []byte("data: [DONE]\n\n")}, responseChunkReq("data: a\n\n", false))
		assert.Nil(t, originOf(stream.responses[2]))
	})

	t.Run("forwarded", func(t *testing.T) {
		stream := run(t, "200", policy.ForwardResponseChunk{}, responseChunkReq("data: a\n\n", true))
		assert.Nil(t, originOf(stream.responses[2]))
	})
}

// ─── the engine's own errors ────────────────────────────────────────────────

func TestResponseOrigin_EngineErrors(t *testing.T) {
	get := func() *extprocv3.ProcessingRequest { return requestHeadersReq(originRoute, "GET", "/orders") }
	post := func(encoding string) *extprocv3.ProcessingRequest {
		return withHeader(withBody(requestHeadersReq(originRoute, "POST", "/orders")), "content-encoding", encoding)
	}
	guard := []namedPolicy{{"word-count-guardrail", originRequestBody{policy.UpstreamRequestModifications{}}}}
	responseGuard := []namedPolicy{{"word-count-guardrail", originResponseBody{policy.DownstreamResponseModifications{}}}}
	var zipped bytes.Buffer
	w := gzip.NewWriter(&zipped)
	_, err := w.Write(bytes.Repeat([]byte("a"), 4096))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	for _, tc := range []struct {
		name     string
		policies []namedPolicy
		maxBytes int64
		exchange []*extprocv3.ProcessingRequest
		want     map[string]interface{}
	}{
		{"unsupported request encoding", guard, 0, []*extprocv3.ProcessingRequest{post("made-up")},
			origin("gateway_error{unsupported_encoding}", "", "", 0)},
		{"undecodable request body", guard, 0, []*extprocv3.ProcessingRequest{post("gzip"), requestBodyReq("not gzip")},
			origin("gateway_error{unsupported_encoding}", "", "", 0)},
		{"request body over the limit", guard, 1024, []*extprocv3.ProcessingRequest{post("gzip"), requestBodyReq(zipped.String())},
			origin("gateway_error{payload_too_large}", "", "", 0)},
		{"unsupported response encoding", responseGuard, 0,
			[]*extprocv3.ProcessingRequest{get(), withHeader(responseHeadersReq("200"), "content-encoding", "made-up")},
			origin("gateway_error{unsupported_encoding}", "", "", 200)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.maxBytes == 0 {
				tc.maxBytes = testMaxDecompressedBytes
			}
			server, k := newOriginServer(tc.maxBytes, nil)
			registerTestRoute(k, originRoute, originChain(t, tc.policies, nil))
			assertOrigin(t, server, tc.exchange, tc.want)
		})
	}

	t.Run("a policy that fails to run", func(t *testing.T) {
		server, k := newOriginServer(testMaxDecompressedBytes, &mockEvaluatorError{})
		condition := "true"
		registerTestRoute(k, originRoute, buildChainWithPolicyAndCondition(t, "broken",
			originRequestHeaders{policy.ImmediateResponse{StatusCode: 401}}, nil, &condition))
		assertOrigin(t, server, []*extprocv3.ProcessingRequest{get()}, origin("gateway_error{policy_error}", "", "", 0))
	})
}

// These replies are built with no execution context, so each carries its own reason.
func TestResponseOrigin_EngineErrorsWithoutAContext(t *testing.T) {
	const agentRoute = "GET|/weather/tasks/{id}|example.com"

	t.Run("no policy chain", func(t *testing.T) {
		server, _ := newOriginServer(testMaxDecompressedBytes, nil)
		assertOrigin(t, server, []*extprocv3.ProcessingRequest{requestHeadersReq("missing", "GET", "/")},
			origin("gateway_error{no_policy_chain}", "", "", 0))
	})

	t.Run("unknown message", func(t *testing.T) {
		server, _ := newOriginServer(testMaxDecompressedBytes, nil)
		assertOrigin(t, server, []*extprocv3.ProcessingRequest{{}}, origin("gateway_error{unknown_message_type}", "", "", 0))
	})

	t.Run("protocol version refused from the headers", func(t *testing.T) {
		server, k := newOriginServer(testMaxDecompressedBytes, nil)
		registerA2AHTTPJSONRoute(t, k, agentRoute, agentproto.GetTask)
		assertOrigin(t, server, []*extprocv3.ProcessingRequest{
			a2aHeadersRequest(agentRoute, "GET", "/weather/tasks/1", true, "9.9")},
			origin("gateway_error{a2a-version-rejected}", "", "", 0))
	})
}

func TestResponseOrigin_UnresolvableBody(t *testing.T) {
	server, k := newOriginServer(testMaxDecompressedBytes, nil)
	const rpcRoute = "POST|/weather/rpc|example.com"
	registerA2AJSONRPCRoute(t, k, rpcRoute, "SendMessage")
	assertOrigin(t, server, []*extprocv3.ProcessingRequest{
		a2aHeadersRequest(rpcRoute, "POST", "/weather/rpc", false, "1.0"), requestBodyReq("not json")},
		origin("gateway_error{resolution_failed}", "", "", 0))
}

// ─── what a policy cannot do, and what an ordinary response costs ───────────

func TestResponseOrigin_PolicyCannotForgeIt(t *testing.T) {
	forged := map[string]map[string]interface{}{constants.ExtProcFilterName: {
		responseorigin.MetadataKey: map[string]interface{}{"detail": "policy_response{someone-else}"},
		"own-key":                  "kept",
	}}
	server, k := newOriginServer(testMaxDecompressedBytes, nil)
	registerTestRoute(k, originRoute, originChain(t, []namedPolicy{
		{"forger", originResponseBody{policy.DownstreamResponseModifications{DynamicMetadata: forged}}}}, nil))

	stream := newMockStream([]*extprocv3.ProcessingRequest{
		requestHeadersReq(originRoute, "GET", "/orders"), responseHeadersReq("500"), responseBodyReq("{}")})
	require.NoError(t, server.Process(stream))
	last := stream.responses[len(stream.responses)-1]
	assert.Nil(t, originOf(last))
	assert.Equal(t, "kept", last.GetDynamicMetadata().GetFields()[constants.ExtProcFilterName].
		GetStructValue().GetFields()["own-key"].GetStringValue(), "the policy's own keys still pass")
}

// Whitespace would split a text access-log line.
func TestResponseLabel_HasNoWhitespace(t *testing.T) {
	assert.Equal(t, "policy_response{my_own_policy}", responseLabel(labelPolicyResponse, "my own\tpolicy"))
}

func TestResponseOrigin_OrdinaryResponseAllocatesNothing(t *testing.T) {
	ec := &PolicyExecutionContext{}
	resp := &extprocv3.ProcessingResponse{}
	results := []executor.ResponsePolicyResult{
		{PolicyName: "set-headers", Action: policy.DownstreamResponseModifications{HeadersToSet: map[string]string{"a": "b"}}},
		{PolicyName: "skipped", Skipped: true},
	}
	assert.Zero(t, testing.AllocsPerRun(100, func() { ec.stampStatusDecision(resp, results) }))
	assert.Nil(t, resp.DynamicMetadata)
}
