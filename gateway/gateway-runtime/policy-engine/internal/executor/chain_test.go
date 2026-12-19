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

package executor

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/testutils"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// =============================================================================
// Mock CEL Evaluators for Tests
// =============================================================================

// mockCELEvaluator is a configurable mock for testing
type mockCELEvaluator struct {
	requestResult  bool
	responseResult bool
	requestErr     error
	responseErr    error
}

func (m *mockCELEvaluator) EvaluateRequestHeaderCondition(expression string, ctx *policy.RequestHeaderContext) (bool, error) {
	if m.requestErr != nil {
		return false, m.requestErr
	}
	return m.requestResult, nil
}

func (m *mockCELEvaluator) EvaluateRequestBodyCondition(expression string, ctx *policy.RequestContext) (bool, error) {
	if m.requestErr != nil {
		return false, m.requestErr
	}
	return m.requestResult, nil
}

func (m *mockCELEvaluator) EvaluateResponseHeaderCondition(expression string, ctx *policy.ResponseHeaderContext) (bool, error) {
	if m.responseErr != nil {
		return false, m.responseErr
	}
	return m.responseResult, nil
}

func (m *mockCELEvaluator) EvaluateResponseBodyCondition(expression string, ctx *policy.ResponseContext) (bool, error) {
	if m.responseErr != nil {
		return false, m.responseErr
	}
	return m.responseResult, nil
}

// EvaluateFaultCondition mirrors the response-body behaviour: the fault chain's activation is
// deliberately identical, so a mock that treated the two differently would let a real
// divergence pass.
func (m *mockCELEvaluator) EvaluateFaultCondition(_ string, _ *policy.FaultContext) (bool, error) {
	if m.responseErr != nil {
		return false, m.responseErr
	}
	return m.responseResult, nil
}

func (m *mockCELEvaluator) EvaluateStreamingRequestCondition(expression string, ctx *policy.RequestStreamContext) (bool, error) {
	if m.requestErr != nil {
		return false, m.requestErr
	}
	return m.requestResult, nil
}

func (m *mockCELEvaluator) EvaluateStreamingResponseCondition(expression string, ctx *policy.ResponseStreamContext) (bool, error) {
	if m.responseErr != nil {
		return false, m.responseErr
	}
	return m.responseResult, nil
}

// =============================================================================
// Helper Functions
// =============================================================================

func newPolicySpec(name, version string, enabled bool, condition *string) policy.PolicySpec {
	return policy.PolicySpec{
		Name:               name,
		Version:            version,
		Enabled:            enabled,
		Parameters:         policy.PolicyParameters{Raw: map[string]interface{}{}},
		ExecutionCondition: condition,
	}
}

type countingRequestHeaderPolicy struct {
	mode  policy.ProcessingMode
	calls int
}

func (p *countingRequestHeaderPolicy) Mode() policy.ProcessingMode {
	return p.mode
}

func (p *countingRequestHeaderPolicy) OnRequestHeaders(_ context.Context, _ *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	p.calls++
	return policy.UpstreamRequestHeaderModifications{}
}

type countingResponseHeaderPolicy struct {
	mode  policy.ProcessingMode
	calls int
}

func (p *countingResponseHeaderPolicy) Mode() policy.ProcessingMode {
	return p.mode
}

func (p *countingResponseHeaderPolicy) OnResponseHeaders(_ context.Context, _ *policy.ResponseHeaderContext, _ map[string]interface{}) policy.ResponseHeaderAction {
	p.calls++
	return policy.DownstreamResponseHeaderModifications{}
}

type countingStreamingRequestPolicy struct {
	mode  policy.ProcessingMode
	calls int
}

func (p *countingStreamingRequestPolicy) Mode() policy.ProcessingMode {
	return p.mode
}

func (p *countingStreamingRequestPolicy) OnRequestBody(_ context.Context, _ *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	return policy.UpstreamRequestModifications{}
}

func (p *countingStreamingRequestPolicy) NeedsMoreRequestData(_ []byte) bool {
	return false
}

func (p *countingStreamingRequestPolicy) OnRequestBodyChunk(_ context.Context, _ *policy.RequestStreamContext, _ *policy.StreamBody, _ map[string]interface{}) policy.StreamingRequestAction {
	p.calls++
	return policy.ForwardRequestChunk{}
}

type countingStreamingResponsePolicy struct {
	mode  policy.ProcessingMode
	calls int
}

func (p *countingStreamingResponsePolicy) Mode() policy.ProcessingMode {
	return p.mode
}

func (p *countingStreamingResponsePolicy) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	return policy.DownstreamResponseModifications{}
}

func (p *countingStreamingResponsePolicy) NeedsMoreResponseData(_ []byte) bool {
	return false
}

func (p *countingStreamingResponsePolicy) OnResponseBodyChunk(_ context.Context, _ *policy.ResponseStreamContext, _ *policy.StreamBody, _ map[string]interface{}) policy.StreamingResponseAction {
	p.calls++
	return policy.ForwardResponseChunk{}
}

// =============================================================================
// Tests for NewChainExecutor
// =============================================================================

func TestNewChainExecutor(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	celEval := &mockCELEvaluator{requestResult: true, responseResult: true}

	executor := NewChainExecutor(nil, celEval, tracer)

	assert.NotNil(t, executor)
	assert.Nil(t, executor.registry)
	assert.NotNil(t, executor.celEvaluator)
	assert.NotNil(t, executor.tracer)
}

// =============================================================================
// Tests for ExecuteRequestPolicies
// =============================================================================

func TestExecuteRequestPolicies_EmptyPolicyList(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()

	result, err := executor.ExecuteRequestPolicies(ctx, []policy.Policy{}, reqCtx, []policy.PolicySpec{}, "api", "route", false)

	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Empty(t, result.Results)
	assert.False(t, result.ShortCircuited)
}

func TestExecuteRequestPolicies_SinglePolicy_NoAction(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, nil)}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.Equal(t, "noop", result.Results[0].PolicyName)
	assert.False(t, result.Results[0].Skipped)
	assert.False(t, result.ShortCircuited)
}

func TestExecuteRequestPolicies_DisabledPolicy_Skipped(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", false, nil)}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.True(t, result.Results[0].Skipped)
}

func TestExecuteRequestPolicies_ConditionFalse_Skipped(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	celEval := &mockCELEvaluator{requestResult: false}
	executor := NewChainExecutor(nil, celEval, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, testutils.PtrString("request.method == 'POST'"))}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", true)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.True(t, result.Results[0].Skipped)
}

func TestExecuteRequestPolicies_ConditionTrue_Executed(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	celEval := &mockCELEvaluator{requestResult: true}
	executor := NewChainExecutor(nil, celEval, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, testutils.PtrString("request.method == 'GET'"))}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", true)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.False(t, result.Results[0].Skipped)
}

func TestExecuteRequestPolicies_ConditionEvaluationError(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	celEval := &mockCELEvaluator{requestErr: errors.New("CEL evaluation failed")}
	executor := NewChainExecutor(nil, celEval, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, testutils.PtrString("invalid.expression"))}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", true)

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "condition evaluation failed")
}

func TestExecuteRequestPolicies_ShortCircuit(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{
		&testutils.ShortCircuitingPolicy{StatusCode: 401, Body: []byte("unauthorized")},
		&testutils.NoopPolicy{}, // This should NOT be executed
	}
	specs := []policy.PolicySpec{
		newPolicySpec("auth", "v1.0.0", true, nil),
		newPolicySpec("noop", "v1.0.0", true, nil),
	}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.True(t, result.ShortCircuited)
	assert.Len(t, result.Results, 1) // Only first policy executed
	assert.NotNil(t, result.FinalAction)
}

func TestExecuteRequestPolicies_HeaderModification(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{
		&testutils.HeaderModifyingPolicy{Key: "x-custom-header", Value: "test-value"},
	}
	specs := []policy.PolicySpec{newPolicySpec("header-mod", "v1.0.0", true, nil)}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.False(t, result.ShortCircuited)

	// Verify header was modified
	vals := reqCtx.Headers.Get("x-custom-header")
	assert.NotNil(t, vals)
	assert.Equal(t, "test-value", vals[0])
}

func TestExecuteRequestPolicies_MultiplePolicies(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	reqCtx := testutils.NewTestRequestContext()
	policies := []policy.Policy{
		&testutils.HeaderModifyingPolicy{Key: "x-header-1", Value: "value-1"},
		&testutils.HeaderModifyingPolicy{Key: "x-header-2", Value: "value-2"},
		&testutils.NoopPolicy{},
	}
	specs := []policy.PolicySpec{
		newPolicySpec("header-1", "v1.0.0", true, nil),
		newPolicySpec("header-2", "v1.0.0", true, nil),
		newPolicySpec("noop", "v1.0.0", true, nil),
	}

	result, err := executor.ExecuteRequestPolicies(ctx, policies, reqCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 3)
	assert.False(t, result.ShortCircuited)

	// Verify both headers were added
	vals1 := reqCtx.Headers.Get("x-header-1")
	vals2 := reqCtx.Headers.Get("x-header-2")
	assert.NotNil(t, vals1)
	assert.NotNil(t, vals2)
	assert.Equal(t, "value-1", vals1[0])
	assert.Equal(t, "value-2", vals2[0])
}

// =============================================================================
// Tests for ExecuteResponsePolicies
// =============================================================================

func TestExecuteResponsePolicies_EmptyPolicyList(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()

	result, err := executor.ExecuteResponsePolicies(ctx, []policy.Policy{}, respCtx, []policy.PolicySpec{}, "api", "route", false)

	require.NoError(t, err)
	assert.NotNil(t, result)
	assert.Empty(t, result.Results)
}

func TestExecuteResponsePolicies_SinglePolicy(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, nil)}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.Equal(t, "noop", result.Results[0].PolicyName)
	assert.False(t, result.Results[0].Skipped)
}

func TestExecuteResponsePolicies_DisabledPolicy(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", false, nil)}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.True(t, result.Results[0].Skipped)
}

func TestExecuteResponsePolicies_ConditionFalse(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	celEval := &mockCELEvaluator{responseResult: false}
	executor := NewChainExecutor(nil, celEval, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, testutils.PtrString("response.status == 404"))}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", true)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
	assert.True(t, result.Results[0].Skipped)
}

func TestExecuteResponsePolicies_ConditionError(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	celEval := &mockCELEvaluator{responseErr: errors.New("CEL error")}
	executor := NewChainExecutor(nil, celEval, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()
	policies := []policy.Policy{&testutils.NoopPolicy{}}
	specs := []policy.PolicySpec{newPolicySpec("noop", "v1.0.0", true, testutils.PtrString("invalid"))}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", true)

	assert.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "condition evaluation failed")
}

func TestExecuteResponsePolicies_HeaderModification(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()
	policies := []policy.Policy{
		&testutils.HeaderModifyingPolicy{Key: "x-response-header", Value: "response-value"},
	}
	specs := []policy.PolicySpec{newPolicySpec("header-mod", "v1.0.0", true, nil)}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 1)

	// Verify header was modified
	vals := respCtx.ResponseHeaders.Get("x-response-header")
	assert.NotNil(t, vals)
	assert.Equal(t, "response-value", vals[0])
}

func TestExecuteResponsePolicies_ReverseOrder(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()

	// Track execution order
	var executionOrder []string
	trackingPolicy := func(name string) policy.Policy {
		return &trackingPolicyImpl{name: name, executionOrder: &executionOrder}
	}

	policies := []policy.Policy{
		trackingPolicy("first"),
		trackingPolicy("second"),
		trackingPolicy("third"),
	}
	specs := []policy.PolicySpec{
		newPolicySpec("first", "v1.0.0", true, nil),
		newPolicySpec("second", "v1.0.0", true, nil),
		newPolicySpec("third", "v1.0.0", true, nil),
	}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.Len(t, result.Results, 3)

	// Response policies execute in reverse order
	assert.Equal(t, []string{"third", "second", "first"}, executionOrder)
}

func TestExecuteResponsePolicies_GuardrailSkippedOnErrorFlow(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)
	ctx := context.Background()

	testCases := []struct {
		name         string
		policyName   string
		status       int
		expectedSkip bool
	}{
		{
			name:         "aws-bedrock-guardrail on 403 error flow is skipped",
			policyName:   "aws-bedrock-guardrail",
			status:       403,
			expectedSkip: true,
		},
		{
			name:         "aws-bedrock-guardrail on 500 error flow is skipped",
			policyName:   "aws-bedrock-guardrail",
			status:       500,
			expectedSkip: true,
		},
		{
			name:         "aws-bedrock-guardrail on 200 success flow is executed",
			policyName:   "aws-bedrock-guardrail",
			status:       200,
			expectedSkip: false,
		},
		{
			name:         "azure content moderation on 403 is skipped",
			policyName:   "azure-content-safety-content-moderation",
			status:       403,
			expectedSkip: true,
		},
		{
			name:         "granite prompt injection on 503 is skipped",
			policyName:   "granite-guardian-prompt-injection",
			status:       503,
			expectedSkip: true,
		},
		{
			name:         "non-guardrail policy on 403 error flow is NOT skipped",
			policyName:   "header-mod",
			status:       403,
			expectedSkip: false,
		},
		{
			name:         "moderation-analytics on 403 error flow is NOT skipped",
			policyName:   "moderation-analytics",
			status:       403,
			expectedSkip: false,
		},
		{
			name:         "prompt-injection-logger on 500 error flow is NOT skipped",
			policyName:   "prompt-injection-logger",
			status:       500,
			expectedSkip: false,
		},
		{
			name:         "cors policy on 500 error flow is NOT skipped",
			policyName:   "cors",
			status:       500,
			expectedSkip: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			executed := false
			pol := &guardrailTestPolicy{
				onExecute: func() { executed = true },
			}
			respCtx := testutils.NewTestResponseContextWithStatus(tc.status)
			policies := []policy.Policy{pol}
			specs := []policy.PolicySpec{newPolicySpec(tc.policyName, "v1", true, nil)}

			result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", false)
			require.NoError(t, err)
			require.Len(t, result.Results, 1)

			assert.Equal(t, tc.expectedSkip, result.Results[0].Skipped)
			assert.Equal(t, !tc.expectedSkip, executed)
		})
	}
}

func TestExecuteStreamingResponsePolicies_GuardrailSkippedOnErrorFlow(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)
	ctx := context.Background()

	executed := false
	pol := &streamingGuardrailTestPolicy{
		onExecute: func() { executed = true },
	}
	respCtx := &policy.ResponseStreamContext{
		ResponseStatus: 403,
	}
	chunk := &policy.StreamBody{Chunk: []byte("error payload"), EndOfStream: true}
	policies := []policy.Policy{pol}
	specs := []policy.PolicySpec{newPolicySpec("aws-bedrock-guardrail", "v1", true, nil)}

	result, err := executor.ExecuteStreamingResponsePolicies(ctx, policies, respCtx, chunk, specs, "api", "route", false)
	require.NoError(t, err)
	require.Len(t, result.Results, 1)
	assert.True(t, result.Results[0].Skipped)
	assert.False(t, executed)
}

func TestIsGuardrailPolicy(t *testing.T) {
	assert.True(t, isGuardrailPolicy("aws-bedrock-guardrail", nil))
	assert.True(t, isGuardrailPolicy("content-length-guardrail", nil))
	assert.True(t, isGuardrailPolicy("json-schema-guardrail", nil))
	assert.True(t, isGuardrailPolicy("regex-guardrail", nil))
	assert.True(t, isGuardrailPolicy("azure-content-safety-content-moderation", nil))
	assert.True(t, isGuardrailPolicy("granite-guardian-prompt-injection", nil))
	assert.True(t, isGuardrailPolicy("custom-guardrail", nil))
	assert.True(t, isGuardrailPolicy("guardrail", nil))

	// Collisions that contain keywords but are not guardrails
	assert.False(t, isGuardrailPolicy("moderation-analytics", nil))
	assert.False(t, isGuardrailPolicy("prompt-injection-logger", nil))
	assert.False(t, isGuardrailPolicy("guardrail-dashboard", nil))
	assert.False(t, isGuardrailPolicy("cors", nil))
	assert.False(t, isGuardrailPolicy("header-mod", nil))

	// Explicit marker interface
	assert.True(t, isGuardrailPolicy("arbitrary-name", &guardrailMarkerPolicy{isGuardrail: true}))
	assert.False(t, isGuardrailPolicy("some-guardrail", &guardrailMarkerPolicy{isGuardrail: false}))
}

type guardrailMarkerPolicy struct {
	isGuardrail bool
}

func (p *guardrailMarkerPolicy) Mode() policy.ProcessingMode { return policy.ProcessingMode{} }
func (p *guardrailMarkerPolicy) IsGuardrail() bool           { return p.isGuardrail }

type guardrailTestPolicy struct {
	onExecute func()
}

func (p *guardrailTestPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{}
}

func (p *guardrailTestPolicy) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	if p.onExecute != nil {
		p.onExecute()
	}
	return nil
}

type streamingGuardrailTestPolicy struct {
	onExecute func()
}

func (p *streamingGuardrailTestPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{
		ResponseBodyMode: policy.BodyModeStream,
	}
}

func (p *streamingGuardrailTestPolicy) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	return nil
}

func (p *streamingGuardrailTestPolicy) OnResponseBodyChunk(_ context.Context, _ *policy.ResponseStreamContext, _ *policy.StreamBody, _ map[string]interface{}) policy.StreamingResponseAction {
	if p.onExecute != nil {
		p.onExecute()
	}
	return nil
}

func (p *streamingGuardrailTestPolicy) NeedsMoreResponseData(_ []byte) bool {
	return false
}

// trackingPolicyImpl tracks execution order
type trackingPolicyImpl struct {
	name           string
	executionOrder *[]string
}

func (p *trackingPolicyImpl) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{}
}

func (p *trackingPolicyImpl) OnRequestBody(_ context.Context, _ *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	*p.executionOrder = append(*p.executionOrder, p.name)
	return nil
}

func (p *trackingPolicyImpl) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	*p.executionOrder = append(*p.executionOrder, p.name)
	return nil
}

// =============================================================================
// Tests for applyRequestModifications
// =============================================================================

func TestApplyRequestModifications_SetHeaders(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	mods := policy.UpstreamRequestModifications{
		HeadersToSet: map[string]string{
			"x-new-header": "new-value",
			"content-type": "text/plain", // Override existing
		},
	}

	applyRequestModifications(ctx, &mods)

	vals := ctx.Headers.Get("x-new-header")
	assert.NotNil(t, vals)
	assert.Equal(t, "new-value", vals[0])

	ct := ctx.Headers.Get("content-type")
	assert.NotNil(t, ct)
	assert.Equal(t, "text/plain", ct[0])
}

func TestApplyRequestModifications_RemoveHeaders(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	mods := policy.UpstreamRequestModifications{
		HeadersToRemove: []string{"content-type"},
	}

	applyRequestModifications(ctx, &mods)

	vals := ctx.Headers.Get("content-type")
	assert.Nil(t, vals)
}

func TestApplyRequestModifications_UpdateBody(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	newBody := []byte(`{"modified": true}`)
	mods := policy.UpstreamRequestModifications{
		Body: newBody,
	}

	applyRequestModifications(ctx, &mods)

	assert.NotNil(t, ctx.Body)
	assert.Equal(t, newBody, ctx.Body.Content)
	assert.True(t, ctx.Body.EndOfStream)
	assert.True(t, ctx.Body.Present)
}

func TestApplyRequestModifications_UpdatePath(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	newPath := "/new/path"
	mods := policy.UpstreamRequestModifications{
		Path: &newPath,
	}

	applyRequestModifications(ctx, &mods)

	assert.Equal(t, "/new/path", ctx.Path)
}

func TestApplyRequestModifications_UpdateMethod(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	newMethod := "POST"
	mods := policy.UpstreamRequestModifications{
		Method: &newMethod,
	}

	applyRequestModifications(ctx, &mods)

	assert.Equal(t, "POST", ctx.Method)
}

func TestApplyRequestModifications_AddQueryParameters(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	ctx.Path = "/test/path"
	mods := policy.UpstreamRequestModifications{
		QueryParametersToAdd: map[string][]string{
			"foo": {"bar"},
			"baz": {"qux"},
		},
	}

	applyRequestModifications(ctx, &mods)

	assert.Contains(t, ctx.Path, "foo=bar")
	assert.Contains(t, ctx.Path, "baz=qux")
}

func TestApplyRequestModifications_RemoveQueryParameters(t *testing.T) {
	ctx := testutils.NewTestRequestContext()
	ctx.Path = "/test/path?foo=bar&baz=qux&keep=me"
	mods := policy.UpstreamRequestModifications{
		QueryParametersToRemove: []string{"foo", "baz"},
	}

	applyRequestModifications(ctx, &mods)

	assert.NotContains(t, ctx.Path, "foo=bar")
	assert.NotContains(t, ctx.Path, "baz=qux")
	assert.Contains(t, ctx.Path, "keep=me")
}

// =============================================================================
// Tests for applyResponseModifications
// =============================================================================

func TestApplyResponseModifications_SetHeaders(t *testing.T) {
	ctx := testutils.NewTestResponseContext()
	mods := policy.DownstreamResponseModifications{
		HeadersToSet: map[string]string{
			"x-response-header": "response-value",
		},
	}

	applyResponseModifications(ctx, &mods)

	vals := ctx.ResponseHeaders.Get("x-response-header")
	assert.NotNil(t, vals)
	assert.Equal(t, "response-value", vals[0])
}

func TestApplyResponseModifications_RemoveHeaders(t *testing.T) {
	ctx := testutils.NewTestResponseContext()
	mods := policy.DownstreamResponseModifications{
		HeadersToRemove: []string{"content-type"},
	}

	applyResponseModifications(ctx, &mods)

	vals := ctx.ResponseHeaders.Get("content-type")
	assert.Nil(t, vals)
}

func TestApplyResponseModifications_UpdateBody(t *testing.T) {
	ctx := testutils.NewTestResponseContext()
	newBody := []byte(`{"response": "modified"}`)
	mods := policy.DownstreamResponseModifications{
		Body: newBody,
	}

	applyResponseModifications(ctx, &mods)

	assert.NotNil(t, ctx.ResponseBody)
	assert.Equal(t, newBody, ctx.ResponseBody.Content)
	assert.True(t, ctx.ResponseBody.EndOfStream)
	assert.True(t, ctx.ResponseBody.Present)
}

func TestApplyResponseModifications_UpdateStatusCode(t *testing.T) {
	ctx := testutils.NewTestResponseContext()
	newStatus := 404
	mods := policy.DownstreamResponseModifications{
		StatusCode: &newStatus,
	}

	applyResponseModifications(ctx, &mods)

	assert.Equal(t, 404, ctx.ResponseStatus)
}

// =============================================================================
// Tests for Result Structs
// =============================================================================

func TestRequestPolicyResult(t *testing.T) {
	result := RequestPolicyResult{
		PolicyName:    "jwt-auth",
		PolicyVersion: "v1.0.0",
		Action:        nil,
		Skipped:       false,
	}

	assert.Equal(t, "jwt-auth", result.PolicyName)
	assert.Equal(t, "v1.0.0", result.PolicyVersion)
	assert.False(t, result.Skipped)
}

func TestRequestExecutionResult(t *testing.T) {
	result := RequestExecutionResult{
		Results:        []RequestPolicyResult{},
		ShortCircuited: false,
		FinalAction:    nil,
	}

	assert.Empty(t, result.Results)
	assert.False(t, result.ShortCircuited)
	assert.Nil(t, result.FinalAction)
}

func TestResponsePolicyResult(t *testing.T) {
	result := ResponsePolicyResult{
		PolicyName:    "cors",
		PolicyVersion: "v1.0.0",
		Action:        nil,
		Error:         nil,
		Skipped:       true,
	}

	assert.Equal(t, "cors", result.PolicyName)
	assert.True(t, result.Skipped)
	assert.Nil(t, result.Error)
}

func TestResponseExecutionResult(t *testing.T) {
	result := ResponseExecutionResult{
		Results:     []ResponsePolicyResult{},
		FinalAction: nil,
	}

	assert.Empty(t, result.Results)
	assert.Nil(t, result.FinalAction)
}

// TestExecuteResponsePolicies_ImmediateResponseShortCircuit verifies that a
// policy returning ImmediateResponse from OnResponse short-circuits the chain.
func TestExecuteResponsePolicies_ImmediateResponseShortCircuit(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	ctx := context.Background()
	respCtx := testutils.NewTestResponseContext()

	shortCircuitPolicy := &testutils.ConfigurableMockPolicy{
		OnRespFn: func(_ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
			return policy.ImmediateResponse{StatusCode: 503, Body: []byte("service unavailable")}
		},
	}
	noop := &testutils.NoopPolicy{}

	policies := []policy.Policy{shortCircuitPolicy, noop}
	specs := []policy.PolicySpec{
		newPolicySpec("circuit-breaker", "v1.0.0", true, nil),
		newPolicySpec("noop", "v1.0.0", true, nil),
	}

	result, err := executor.ExecuteResponsePolicies(ctx, policies, respCtx, specs, "api", "route", false)

	require.NoError(t, err)
	assert.True(t, result.ShortCircuited)
	assert.NotNil(t, result.FinalAction)

	immResp, ok := result.FinalAction.(policy.ImmediateResponse)
	require.True(t, ok)
	assert.Equal(t, 503, immResp.StatusCode)
}

func TestExecuteRequestHeaderPolicies_ModeFirstGating(t *testing.T) {
	tests := []struct {
		name        string
		mode        policy.HeaderProcessingMode
		wantCalls   int
		wantResults int
	}{
		{name: "process", mode: policy.HeaderModeProcess, wantCalls: 1, wantResults: 1},
		{name: "skip", mode: policy.HeaderModeSkip, wantCalls: 0, wantResults: 0},
		{name: "zero value", mode: "", wantCalls: 0, wantResults: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracer := noop.NewTracerProvider().Tracer("test")
			executor := NewChainExecutor(nil, nil, tracer)

			pol := &countingRequestHeaderPolicy{
				mode: policy.ProcessingMode{RequestHeaderMode: tt.mode},
			}
			reqCtx := &policy.RequestHeaderContext{
				SharedContext: testutils.NewTestSharedContext(),
				Headers:       policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
				Path:          "/test",
				Method:        "GET",
			}

			result, err := executor.ExecuteRequestHeaderPolicies(
				context.Background(),
				[]policy.Policy{pol},
				reqCtx,
				[]policy.PolicySpec{newPolicySpec("header", "v1.0.0", true, nil)},
				"api",
				"route",
				false,
			)

			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, pol.calls)
			assert.Len(t, result.Results, tt.wantResults)
		})
	}
}

func TestExecuteResponseHeaderPolicies_ModeFirstGating(t *testing.T) {
	tests := []struct {
		name        string
		mode        policy.HeaderProcessingMode
		wantCalls   int
		wantResults int
	}{
		{name: "process", mode: policy.HeaderModeProcess, wantCalls: 1, wantResults: 1},
		{name: "skip", mode: policy.HeaderModeSkip, wantCalls: 0, wantResults: 0},
		{name: "zero value", mode: "", wantCalls: 0, wantResults: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracer := noop.NewTracerProvider().Tracer("test")
			executor := NewChainExecutor(nil, nil, tracer)

			pol := &countingResponseHeaderPolicy{
				mode: policy.ProcessingMode{ResponseHeaderMode: tt.mode},
			}
			respCtx := &policy.ResponseHeaderContext{
				SharedContext:   testutils.NewTestSharedContext(),
				RequestHeaders:  policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
				RequestPath:     "/test",
				RequestMethod:   "GET",
				ResponseHeaders: policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
				ResponseStatus:  200,
			}

			result, err := executor.ExecuteResponseHeaderPolicies(
				context.Background(),
				[]policy.Policy{pol},
				respCtx,
				[]policy.PolicySpec{newPolicySpec("header", "v1.0.0", true, nil)},
				"api",
				"route",
				false,
			)

			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, pol.calls)
			assert.Len(t, result.Results, tt.wantResults)
		})
	}
}

func TestExecuteStreamingRequestPolicies_ModeFirstGating(t *testing.T) {
	tests := []struct {
		name        string
		mode        policy.BodyProcessingMode
		wantCalls   int
		wantResults int
	}{
		{name: "stream", mode: policy.BodyModeStream, wantCalls: 1, wantResults: 1},
		{name: "buffer", mode: policy.BodyModeBuffer, wantCalls: 0, wantResults: 0},
		{name: "skip", mode: policy.BodyModeSkip, wantCalls: 0, wantResults: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracer := noop.NewTracerProvider().Tracer("test")
			executor := NewChainExecutor(nil, nil, tracer)

			pol := &countingStreamingRequestPolicy{
				mode: policy.ProcessingMode{RequestBodyMode: tt.mode},
			}
			reqCtx := &policy.RequestStreamContext{
				SharedContext: testutils.NewTestSharedContext(),
				Headers:       policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
				Path:          "/test",
				Method:        "POST",
			}
			chunk := &policy.StreamBody{Chunk: []byte("hello"), EndOfStream: true}

			result, err := executor.ExecuteStreamingRequestPolicies(
				context.Background(),
				[]policy.Policy{pol},
				reqCtx,
				chunk,
				[]policy.PolicySpec{newPolicySpec("stream", "v1.0.0", true, nil)},
				"api",
				"route",
				false, nil,
			)

			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, pol.calls)
			assert.Len(t, result.Results, tt.wantResults)
		})
	}
}

func TestExecuteStreamingResponsePolicies_ModeFirstGating(t *testing.T) {
	tests := []struct {
		name        string
		mode        policy.BodyProcessingMode
		wantCalls   int
		wantResults int
	}{
		{name: "stream", mode: policy.BodyModeStream, wantCalls: 1, wantResults: 1},
		{name: "buffer", mode: policy.BodyModeBuffer, wantCalls: 0, wantResults: 0},
		{name: "skip", mode: policy.BodyModeSkip, wantCalls: 0, wantResults: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tracer := noop.NewTracerProvider().Tracer("test")
			executor := NewChainExecutor(nil, nil, tracer)

			pol := &countingStreamingResponsePolicy{
				mode: policy.ProcessingMode{ResponseBodyMode: tt.mode},
			}
			respCtx := &policy.ResponseStreamContext{
				SharedContext:   testutils.NewTestSharedContext(),
				RequestHeaders:  policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
				RequestPath:     "/test",
				RequestMethod:   "POST",
				ResponseHeaders: policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
				ResponseStatus:  200,
			}
			chunk := &policy.StreamBody{Chunk: []byte("hello"), EndOfStream: true}

			result, err := executor.ExecuteStreamingResponsePolicies(
				context.Background(),
				[]policy.Policy{pol},
				respCtx,
				chunk,
				[]policy.PolicySpec{newPolicySpec("stream", "v1.0.0", true, nil)},
				"api",
				"route",
				false, nil,
			)

			require.NoError(t, err)
			assert.Equal(t, tt.wantCalls, pol.calls)
			assert.Len(t, result.Results, tt.wantResults)
		})
	}
}

type transformingResponsePolicy struct{}

func (p *transformingResponsePolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{ResponseBodyMode: policy.BodyModeStream}
}

func (p *transformingResponsePolicy) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	return policy.DownstreamResponseModifications{}
}

func (p *transformingResponsePolicy) NeedsMoreResponseData(_ []byte) bool { return false }

func (p *transformingResponsePolicy) OnResponseBodyChunk(_ context.Context, _ *policy.ResponseStreamContext, chunk *policy.StreamBody, _ map[string]interface{}) policy.StreamingResponseAction {
	return policy.ForwardResponseChunk{Body: []byte("rewritten")}
}

type indexRecordingResponsePolicy struct {
	seen []uint64
}

func (p *indexRecordingResponsePolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{ResponseBodyMode: policy.BodyModeStream}
}

func (p *indexRecordingResponsePolicy) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	return policy.DownstreamResponseModifications{}
}

func (p *indexRecordingResponsePolicy) NeedsMoreResponseData(_ []byte) bool { return false }

func (p *indexRecordingResponsePolicy) OnResponseBodyChunk(_ context.Context, _ *policy.ResponseStreamContext, chunk *policy.StreamBody, _ map[string]interface{}) policy.StreamingResponseAction {
	p.seen = append(p.seen, chunk.Index)
	return policy.ForwardResponseChunk{}
}

func TestExecuteStreamingResponsePolicies_IndexSurvivesBodyTransformation(t *testing.T) {
	tracer := noop.NewTracerProvider().Tracer("test")
	executor := NewChainExecutor(nil, nil, tracer)

	recorder := &indexRecordingResponsePolicy{}
	respCtx := &policy.ResponseStreamContext{
		SharedContext:   testutils.NewTestSharedContext(),
		RequestHeaders:  policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
		RequestPath:     "/test",
		RequestMethod:   "POST",
		ResponseHeaders: policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
		ResponseStatus:  200,
	}

	policies := []policy.Policy{recorder, &transformingResponsePolicy{}}
	specs := []policy.PolicySpec{
		newPolicySpec("record", "v1.0.0", true, nil),
		newPolicySpec("transform", "v1.0.0", true, nil),
	}

	for _, index := range []uint64{1, 2, 3} {
		_, err := executor.ExecuteStreamingResponsePolicies(
			context.Background(),
			policies,
			respCtx,
			&policy.StreamBody{Chunk: []byte("chunk"), Index: index, EndOfStream: index == 3},
			specs,
			"api",
			"route",
			false, nil,
		)
		require.NoError(t, err)
	}

	assert.Equal(t, []uint64{1, 2, 3}, recorder.seen,
		"the downstream policy must see the kernel's indexes, not zeros")
}

// The status label reports "denied" only for a 401 or 403 immediate response,
// "short_circuited" for any other immediate response, and "executed" for
// every other action.
func TestExecutionStatus(t *testing.T) {
	tests := []struct {
		name   string
		action any
		want   string
	}{
		{"401 immediate response", policy.ImmediateResponse{StatusCode: 401}, "denied"},
		{"403 immediate response", policy.ImmediateResponse{StatusCode: 403}, "denied"},
		{"429 immediate response", policy.ImmediateResponse{StatusCode: 429}, "short_circuited"},
		{"upstream request modification", policy.UpstreamRequestModifications{}, "executed"},
		{"no action", nil, "executed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, executionStatus(tt.action))
		})
	}
}

// Each policy below records the span in its context when called, so a test
// can assert it is the executor's per-policy span, not the caller's parent.

type spanCapturingRequestHeaderPolicy struct {
	mode policy.ProcessingMode
	seen trace.SpanContext
}

func (p *spanCapturingRequestHeaderPolicy) Mode() policy.ProcessingMode { return p.mode }
func (p *spanCapturingRequestHeaderPolicy) OnRequestHeaders(ctx context.Context, _ *policy.RequestHeaderContext, _ map[string]interface{}) policy.RequestHeaderAction {
	p.seen = trace.SpanFromContext(ctx).SpanContext()
	return policy.UpstreamRequestHeaderModifications{}
}

type spanCapturingResponseHeaderPolicy struct {
	mode policy.ProcessingMode
	seen trace.SpanContext
}

func (p *spanCapturingResponseHeaderPolicy) Mode() policy.ProcessingMode { return p.mode }
func (p *spanCapturingResponseHeaderPolicy) OnResponseHeaders(ctx context.Context, _ *policy.ResponseHeaderContext, _ map[string]interface{}) policy.ResponseHeaderAction {
	p.seen = trace.SpanFromContext(ctx).SpanContext()
	return policy.DownstreamResponseHeaderModifications{}
}

type spanCapturingRequestBodyPolicy struct {
	mode policy.ProcessingMode
	seen trace.SpanContext
}

func (p *spanCapturingRequestBodyPolicy) Mode() policy.ProcessingMode { return p.mode }
func (p *spanCapturingRequestBodyPolicy) OnRequestBody(ctx context.Context, _ *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	p.seen = trace.SpanFromContext(ctx).SpanContext()
	return policy.UpstreamRequestModifications{}
}

type spanCapturingResponseBodyPolicy struct {
	mode policy.ProcessingMode
	seen trace.SpanContext
}

func (p *spanCapturingResponseBodyPolicy) Mode() policy.ProcessingMode { return p.mode }
func (p *spanCapturingResponseBodyPolicy) OnResponseBody(ctx context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	p.seen = trace.SpanFromContext(ctx).SpanContext()
	return policy.DownstreamResponseModifications{}
}

type spanCapturingStreamingRequestPolicy struct {
	mode policy.ProcessingMode
	seen trace.SpanContext
}

func (p *spanCapturingStreamingRequestPolicy) Mode() policy.ProcessingMode { return p.mode }
func (p *spanCapturingStreamingRequestPolicy) OnRequestBody(_ context.Context, _ *policy.RequestContext, _ map[string]interface{}) policy.RequestAction {
	return policy.UpstreamRequestModifications{}
}
func (p *spanCapturingStreamingRequestPolicy) NeedsMoreRequestData(_ []byte) bool { return false }
func (p *spanCapturingStreamingRequestPolicy) OnRequestBodyChunk(ctx context.Context, _ *policy.RequestStreamContext, _ *policy.StreamBody, _ map[string]interface{}) policy.StreamingRequestAction {
	p.seen = trace.SpanFromContext(ctx).SpanContext()
	return policy.ForwardRequestChunk{}
}

type spanCapturingStreamingResponsePolicy struct {
	mode policy.ProcessingMode
	seen trace.SpanContext
}

func (p *spanCapturingStreamingResponsePolicy) Mode() policy.ProcessingMode { return p.mode }
func (p *spanCapturingStreamingResponsePolicy) OnResponseBody(_ context.Context, _ *policy.ResponseContext, _ map[string]interface{}) policy.ResponseAction {
	return policy.DownstreamResponseModifications{}
}
func (p *spanCapturingStreamingResponsePolicy) NeedsMoreResponseData(_ []byte) bool { return false }
func (p *spanCapturingStreamingResponsePolicy) OnResponseBodyChunk(ctx context.Context, _ *policy.ResponseStreamContext, _ *policy.StreamBody, _ map[string]interface{}) policy.StreamingResponseAction {
	p.seen = trace.SpanFromContext(ctx).SpanContext()
	return policy.ForwardResponseChunk{}
}

func TestChainExecutor_PolicySeesItsOwnSpan_AllPhases(t *testing.T) {
	t.Run("request header", func(t *testing.T) {
		executor, sr := newRecordedChainExecutor(t, nil)
		pol := &spanCapturingRequestHeaderPolicy{mode: policy.ProcessingMode{RequestHeaderMode: policy.HeaderModeProcess}}
		reqCtx := &policy.RequestHeaderContext{
			SharedContext: testutils.NewTestSharedContext(),
			Headers:       policy.NewHeaders(map[string][]string{}),
			Path:          "/test",
			Method:        "GET",
		}

		_, err := executor.ExecuteRequestHeaderPolicies(context.Background(), []policy.Policy{pol}, reqCtx,
			[]policy.PolicySpec{newPolicySpec("hdr", "v1.0.0", true, nil)}, "api", "route", false)
		require.NoError(t, err)

		span := findSpanByName(sr.Ended(), "policy.request.hdr")
		require.NotNil(t, span)
		require.True(t, pol.seen.IsValid())
		assert.True(t, pol.seen.Equal(span.SpanContext()))
	})

	t.Run("response header", func(t *testing.T) {
		executor, sr := newRecordedChainExecutor(t, nil)
		pol := &spanCapturingResponseHeaderPolicy{mode: policy.ProcessingMode{ResponseHeaderMode: policy.HeaderModeProcess}}
		respCtx := &policy.ResponseHeaderContext{
			SharedContext:   testutils.NewTestSharedContext(),
			RequestHeaders:  policy.NewHeaders(map[string][]string{}),
			RequestPath:     "/test",
			RequestMethod:   "GET",
			ResponseHeaders: policy.NewHeaders(map[string][]string{}),
			ResponseStatus:  200,
		}

		_, err := executor.ExecuteResponseHeaderPolicies(context.Background(), []policy.Policy{pol}, respCtx,
			[]policy.PolicySpec{newPolicySpec("resphdr", "v1.0.0", true, nil)}, "api", "route", false)
		require.NoError(t, err)

		span := findSpanByName(sr.Ended(), "policy.response.resphdr")
		require.NotNil(t, span)
		require.True(t, pol.seen.IsValid())
		assert.True(t, pol.seen.Equal(span.SpanContext()))
	})

	t.Run("request body", func(t *testing.T) {
		executor, sr := newRecordedChainExecutor(t, nil)
		pol := &spanCapturingRequestBodyPolicy{}
		reqCtx := testutils.NewTestRequestContext()

		_, err := executor.ExecuteRequestPolicies(context.Background(), []policy.Policy{pol}, reqCtx,
			[]policy.PolicySpec{newPolicySpec("body", "v1.0.0", true, nil)}, "api", "route", false)
		require.NoError(t, err)

		span := findSpanByName(sr.Ended(), "policy.request.body")
		require.NotNil(t, span)
		require.True(t, pol.seen.IsValid())
		assert.True(t, pol.seen.Equal(span.SpanContext()))
	})

	t.Run("response body", func(t *testing.T) {
		executor, sr := newRecordedChainExecutor(t, nil)
		pol := &spanCapturingResponseBodyPolicy{}
		respCtx := testutils.NewTestResponseContext()

		_, err := executor.ExecuteResponsePolicies(context.Background(), []policy.Policy{pol}, respCtx,
			[]policy.PolicySpec{newPolicySpec("respbody", "v1.0.0", true, nil)}, "api", "route", false)
		require.NoError(t, err)

		span := findSpanByName(sr.Ended(), "policy.response.respbody")
		require.NotNil(t, span)
		require.True(t, pol.seen.IsValid())
		assert.True(t, pol.seen.Equal(span.SpanContext()))
	})

	t.Run("streaming request", func(t *testing.T) {
		executor, sr := newRecordedChainExecutor(t, nil)
		pol := &spanCapturingStreamingRequestPolicy{mode: policy.ProcessingMode{RequestBodyMode: policy.BodyModeStream}}
		reqCtx := &policy.RequestStreamContext{
			SharedContext: testutils.NewTestSharedContext(),
			Headers:       policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
			Path:          "/test",
			Method:        "POST",
		}
		chunk := &policy.StreamBody{Chunk: []byte("hello"), EndOfStream: true}

		_, err := executor.ExecuteStreamingRequestPolicies(context.Background(), []policy.Policy{pol}, reqCtx, chunk,
			[]policy.PolicySpec{newPolicySpec("stream", "v1.0.0", true, nil)}, "api", "route", false, nil)
		require.NoError(t, err)

		span := findSpanByName(sr.Ended(), "policy.request.stream")
		require.NotNil(t, span)
		require.True(t, pol.seen.IsValid())
		assert.True(t, pol.seen.Equal(span.SpanContext()))
	})

	t.Run("streaming response", func(t *testing.T) {
		executor, sr := newRecordedChainExecutor(t, nil)
		pol := &spanCapturingStreamingResponsePolicy{mode: policy.ProcessingMode{ResponseBodyMode: policy.BodyModeStream}}
		respCtx := &policy.ResponseStreamContext{
			SharedContext:   testutils.NewTestSharedContext(),
			RequestHeaders:  policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
			RequestPath:     "/test",
			RequestMethod:   "POST",
			ResponseHeaders: policy.NewHeaders(map[string][]string{"content-type": {"application/json"}}),
			ResponseStatus:  200,
		}
		chunk := &policy.StreamBody{Chunk: []byte("hello"), EndOfStream: true}

		_, err := executor.ExecuteStreamingResponsePolicies(context.Background(), []policy.Policy{pol}, respCtx, chunk,
			[]policy.PolicySpec{newPolicySpec("respstream", "v1.0.0", true, nil)}, "api", "route", false, nil)
		require.NoError(t, err)

		span := findSpanByName(sr.Ended(), "policy.response.respstream")
		require.NotNil(t, span)
		require.True(t, pol.seen.IsValid())
		assert.True(t, pol.seen.Equal(span.SpanContext()))
	})
}
