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

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// abortRecorder is a policy that admits a request in the request-header phase, marks it in the shared
// metadata, and records every OnResponseAborted call.
type abortRecorder struct {
	name  string
	calls *[]string
	// seen is the shared metadata of the last call and status its response status.
	seen   map[string]any
	status int
	panics bool
}

func (a *abortRecorder) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		RequestHeaderMode:  policy.HeaderModeProcess,
		RequestBodyMode:    policy.BodyModeSkip,
		ResponseHeaderMode: policy.HeaderModeSkip,
		ResponseBodyMode:   policy.BodyModeSkip,
	}
}

func (a *abortRecorder) OnRequestHeaders(_ context.Context, reqCtx *policy.RequestHeaderContext, _ map[string]any) policy.RequestHeaderAction {
	reqCtx.Metadata["admitted-by-"+a.name] = true
	return policy.UpstreamRequestHeaderModifications{}
}

func (a *abortRecorder) OnResponseAborted(shared *policy.SharedContext, responseStatus int) {
	*a.calls = append(*a.calls, a.name)
	a.seen, a.status = shared.Metadata, responseStatus
	if a.panics {
		panic("policy failure")
	}
}

// plainPolicy has no OnResponseAborted.
type plainPolicy struct{}

func (plainPolicy) Mode() policy.ProcessingMode { return policy.ProcessingMode{} }

// abortServer is a server with one route whose chain is the given policies.
func abortServer(t *testing.T, policies ...policy.Policy) *ExternalProcessorServer {
	t.Helper()
	specs := make([]policy.PolicySpec, len(policies))
	for i := range specs {
		specs[i] = policy.PolicySpec{Name: "p", Version: "v1", Enabled: true}
	}
	kernel := NewKernel()
	kernel.RegisterRoute("test-route", &registry.PolicyChain{
		Policies: policies, PolicySpecs: specs, RequiresRequestHeader: true,
	})
	rc := &RouteConfig{Metadata: RouteMetadata{RouteName: "test-route"}}
	require.NoError(t, PrepareRoute(resolver.DefaultRegistry(), "test-route", rc))
	kernel.ApplyWholeRouteConfigs(map[string]*RouteConfig{"test-route": rc})
	return NewExternalProcessorServer(kernel, newTestExecutor(), config.TracingConfig{}, "",
		testMaxDecompressedBytes, testMaxDecompressedBytes, nil)
}

func abortRequestHeaders() *extprocv3.ProcessingRequest {
	return &extprocv3.ProcessingRequest{
		Request: &extprocv3.ProcessingRequest_RequestHeaders{RequestHeaders: &extprocv3.HttpHeaders{
			Headers: &corev3.HeaderMap{Headers: []*corev3.HeaderValue{
				{Key: ":path", RawValue: []byte("/chat/completions")},
				{Key: ":method", RawValue: []byte("POST")},
				{Key: ":authority", RawValue: []byte("api.example.com")},
				{Key: ":scheme", RawValue: []byte("https")},
				{Key: "x-request-id", RawValue: []byte("req-1")},
			}},
		}},
		Attributes: map[string]*structpb.Struct{
			constants.ExtProcFilter: {Fields: map[string]*structpb.Value{"xds.route_name": structpb.NewStringValue("test-route")}},
		},
	}
}

func abortResponseHeaders(status string, endOfStream bool) *extprocv3.ProcessingRequest {
	return &extprocv3.ProcessingRequest{
		Request: &extprocv3.ProcessingRequest_ResponseHeaders{ResponseHeaders: &extprocv3.HttpHeaders{
			Headers:     &corev3.HeaderMap{Headers: []*corev3.HeaderValue{{Key: ":status", RawValue: []byte(status)}}},
			EndOfStream: endOfStream,
		}},
	}
}

// cancelledStream ends its requests with a cancelled context, as a stream does when the client leaves.
type cancelledStream struct{ *mockExtProcStream }

func (s cancelledStream) Recv() (*extprocv3.ProcessingRequest, error) {
	if s.recvIndex >= len(s.requests) {
		return nil, context.Canceled
	}
	return s.mockExtProcStream.Recv()
}

// A stream that ends after the request was admitted and before any response told the policy: the
// policy is called once, with the request's shared metadata and no response status.
func TestProcessTellsPoliciesWhenTheStreamEndsBeforeAnyResponse(t *testing.T) {
	var calls []string
	rec := &abortRecorder{name: "a", calls: &calls}
	server := abortServer(t, rec)

	require.NoError(t, server.Process(newMockStream([]*extprocv3.ProcessingRequest{abortRequestHeaders()})))

	assert.Equal(t, []string{"a"}, calls)
	assert.Equal(t, true, rec.seen["admitted-by-a"], "the policy sees the request's own shared metadata")
	assert.Equal(t, 0, rec.status, "no response had started")
}

func TestProcessTellsPoliciesWhenTheStreamIsCancelled(t *testing.T) {
	var calls []string
	server := abortServer(t, &abortRecorder{name: "a", calls: &calls})

	stream := cancelledStream{newMockStream([]*extprocv3.ProcessingRequest{abortRequestHeaders()})}
	require.NoError(t, server.Process(stream))

	assert.Equal(t, []string{"a"}, calls)
}

// The response started, and the stream ended before its end: the policy is told its status.
func TestProcessPassesTheResponseStatusOfAResponseThatDidNotEnd(t *testing.T) {
	var calls []string
	rec := &abortRecorder{name: "a", calls: &calls}
	server := abortServer(t, rec)

	require.NoError(t, server.Process(newMockStream([]*extprocv3.ProcessingRequest{
		abortRequestHeaders(), abortResponseHeaders("200", false),
	})))

	assert.Equal(t, []string{"a"}, calls)
	assert.Equal(t, 200, rec.status)
}

// A response that ended, in the response headers, is not an aborted one.
func TestProcessDoesNotTellPoliciesWhenTheResponseEnded(t *testing.T) {
	var calls []string
	server := abortServer(t, &abortRecorder{name: "a", calls: &calls})

	require.NoError(t, server.Process(newMockStream([]*extprocv3.ProcessingRequest{
		abortRequestHeaders(), abortResponseHeaders("204", true),
	})))

	assert.Empty(t, calls)
}

// A stream that never carried a request has nothing to settle.
func TestProcessWithoutARequestTellsNoPolicy(t *testing.T) {
	var calls []string
	server := abortServer(t, &abortRecorder{name: "a", calls: &calls})

	require.NoError(t, server.Process(newMockStream(nil)))

	assert.Empty(t, calls)
}

func abortContext(t *testing.T, policies []policy.Policy, specs []policy.PolicySpec) *PolicyExecutionContext {
	t.Helper()
	ec := newPolicyExecutionContext(abortServer(t), "test-route", nil)
	ec.policyChain = &registry.PolicyChain{Policies: policies, PolicySpecs: specs}
	ec.sharedCtx = &policy.SharedContext{Metadata: map[string]any{}}
	return ec
}

func enabled(n int) []policy.PolicySpec {
	specs := make([]policy.PolicySpec, n)
	for i := range specs {
		specs[i] = policy.PolicySpec{Enabled: true}
	}
	return specs
}

// Policies are told in reverse chain order, as the response phases run; a policy without the method
// is skipped, and so is one that is disabled.
func TestNotifyResponseAbortedOrderAndSkips(t *testing.T) {
	var calls []string
	first := &abortRecorder{name: "first", calls: &calls}
	disabled := &abortRecorder{name: "disabled", calls: &calls}
	last := &abortRecorder{name: "last", calls: &calls}
	specs := enabled(4)
	specs[2].Enabled = false

	ec := abortContext(t, []policy.Policy{first, plainPolicy{}, disabled, last}, specs)
	ec.notifyResponseAborted()

	assert.Equal(t, []string{"last", "first"}, calls)
}

func TestNotifyResponseAbortedDoesNothingOnceTheResponseEnded(t *testing.T) {
	var calls []string
	ec := abortContext(t, []policy.Policy{&abortRecorder{name: "a", calls: &calls}}, enabled(1))
	ec.responseFinished = true

	ec.notifyResponseAborted()

	assert.Empty(t, calls)
}

func TestNotifyResponseAbortedWithoutAChainOrContext(t *testing.T) {
	var calls []string
	ec := abortContext(t, []policy.Policy{&abortRecorder{name: "a", calls: &calls}}, enabled(1))

	ec.policyChain = nil
	assert.NotPanics(t, ec.notifyResponseAborted)

	ec = abortContext(t, []policy.Policy{&abortRecorder{name: "a", calls: &calls}}, enabled(1))
	ec.sharedCtx = nil
	assert.NotPanics(t, ec.notifyResponseAborted)
	assert.Empty(t, calls)
}

// A policy that panics is recovered: the policies after it are still told.
func TestNotifyResponseAbortedRecoversAPanic(t *testing.T) {
	var calls []string
	first := &abortRecorder{name: "first", calls: &calls}
	panicking := &abortRecorder{name: "panicking", calls: &calls, panics: true}

	ec := abortContext(t, []policy.Policy{first, panicking}, enabled(2))
	assert.NotPanics(t, ec.notifyResponseAborted)

	assert.Equal(t, []string{"panicking", "first"}, calls)
}
