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

package executor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/testutils"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

type panickingRequestHeaderPolicy struct{}

func (panickingRequestHeaderPolicy) Mode() policy.ProcessingMode {
	return policy.ProcessingMode{RequestHeaderMode: policy.HeaderModeProcess}
}

func (panickingRequestHeaderPolicy) OnRequestHeaders(context.Context, *policy.RequestHeaderContext, map[string]interface{}) policy.RequestHeaderAction {
	panic("header boom")
}

type panickingFaultPolicy struct{}

func (panickingFaultPolicy) Mode() policy.ProcessingMode { return policy.ProcessingMode{} }

func (panickingFaultPolicy) OnFault(context.Context, *policy.FaultContext, map[string]interface{}) *policy.FaultResponse {
	panic("fault boom")
}

// A panicking request-body policy fails that request with an error naming the
// policy, and the same executor keeps serving the next request.
func TestExecuteRequestPolicies_PanickingPolicyReturnsError(t *testing.T) {
	recoveries := testutils.CountPanicRecoveries(t)
	executor := NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test"))
	panicking := &testutils.ConfigurableMockPolicy{
		OnReqFn: func(*policy.RequestContext, map[string]interface{}) policy.RequestAction {
			var body map[string]interface{}
			_ = body["missing"].(string) // a real-world bug: an unchecked type assertion
			return nil
		},
	}
	specs := []policy.PolicySpec{newPolicySpec("buggy", "v1.2.0", true, nil), newPolicySpec("noop", "v1.0.0", true, nil)}

	result, err := executor.ExecuteRequestPolicies(context.Background(),
		[]policy.Policy{panicking, &testutils.NoopPolicy{}}, testutils.NewTestRequestContext(), specs, "api", "route", false)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "policy buggy:v1.2.0 panicked")
	assert.Equal(t, 1.0, recoveries.Count("policy"))

	result, err = executor.ExecuteRequestPolicies(context.Background(),
		[]policy.Policy{&testutils.NoopPolicy{}}, testutils.NewTestRequestContext(), specs[1:], "api", "route", false)
	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
}

func TestExecuteResponsePolicies_PanickingPolicyReturnsError(t *testing.T) {
	recoveries := testutils.CountPanicRecoveries(t)
	executor := NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test"))
	panicking := &testutils.ConfigurableMockPolicy{
		OnRespFn: func(*policy.ResponseContext, map[string]interface{}) policy.ResponseAction {
			var parts []string
			_ = parts[3]
			return nil
		},
	}

	result, err := executor.ExecuteResponsePolicies(context.Background(), []policy.Policy{panicking},
		testutils.NewTestResponseContext(), []policy.PolicySpec{newPolicySpec("buggy", "v1.0.0", true, nil)}, "api", "route", false)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "policy buggy:v1.0.0 panicked")
	assert.Equal(t, 1.0, recoveries.Count("policy"))
}

func TestExecuteRequestHeaderPolicies_PanickingPolicyReturnsError(t *testing.T) {
	recoveries := testutils.CountPanicRecoveries(t)
	executor := NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test"))
	reqCtx := &policy.RequestHeaderContext{
		SharedContext: testutils.NewTestSharedContext(),
		Headers:       policy.NewHeaders(map[string][]string{}),
		Path:          "/test",
		Method:        "GET",
	}

	result, err := executor.ExecuteRequestHeaderPolicies(context.Background(), []policy.Policy{panickingRequestHeaderPolicy{}},
		reqCtx, []policy.PolicySpec{newPolicySpec("hdr", "v1.0.0", true, nil)}, "api", "route", false)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.Contains(t, err.Error(), "policy hdr:v1.0.0 panicked: header boom")
	assert.Equal(t, 1.0, recoveries.Count("policy"))
}

// A panicking fault policy is reported as that entry's error, which the fault
// chain already logs before moving on to the next entry.
func TestExecuteFaultPolicy_PanickingPolicyReturnsError(t *testing.T) {
	recoveries := testutils.CountPanicRecoveries(t)
	executor := NewChainExecutor(nil, nil, noop.NewTracerProvider().Tracer("test"))

	_, err := executor.ExecuteFaultPolicy(context.Background(), panickingFaultPolicy{}, &policy.FaultContext{},
		newPolicySpec("fault-handler", "v1.0.0", true, nil), "api", "route", false)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "policy fault-handler:v1.0.0 panicked: fault boom")
	assert.Equal(t, 1.0, recoveries.Count("policy"))
}
