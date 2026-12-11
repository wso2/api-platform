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
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// The request ID and the client path are captured before any policy runs; the
// analytics struct must carry them, with the query string removed from the path.
func TestBuildAnalyticsStruct_CarriesClientRequestIDAndPath(t *testing.T) {
	execCtx := &PolicyExecutionContext{
		requestID:  "req-1",
		sharedCtx:  &policy.SharedContext{APIName: "TestAPI"},
		clientPath: "/orders/v1/items?token=dummy-secret",
	}

	st, err := buildAnalyticsStruct(map[string]any{}, execCtx)
	require.NoError(t, err)

	assert.Equal(t, "req-1", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/orders/v1/items", st.GetFields()[analytics.ClientPathKey].GetStringValue(),
		"the query string must not reach the traffic log")
}

// Both keys are reserved: a policy-supplied value must be ignored, never forwarded.
func TestBuildAnalyticsStruct_DropsPolicySuppliedClientKeys(t *testing.T) {
	execCtx := &PolicyExecutionContext{
		requestID:  "req-1",
		sharedCtx:  &policy.SharedContext{},
		clientPath: "/orders/v1/items",
	}

	st, err := buildAnalyticsStruct(map[string]any{
		analytics.ClientRequestIDKey: "forged-id",
		analytics.ClientPathKey:      "/forged",
	}, execCtx)
	require.NoError(t, err)

	assert.Equal(t, "req-1", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/orders/v1/items", st.GetFields()[analytics.ClientPathKey].GetStringValue())

	// With nothing captured, a forged value must not leak through either.
	st, err = buildAnalyticsStruct(map[string]any{
		analytics.ClientRequestIDKey: "forged-id",
		analytics.ClientPathKey:      "/forged",
	}, &PolicyExecutionContext{})
	require.NoError(t, err)
	assert.NotContains(t, st.GetFields(), analytics.ClientRequestIDKey)
	assert.NotContains(t, st.GetFields(), analytics.ClientPathKey)
}

// No captured values (no execution context, or empty ones) means no keys.
func TestBuildAnalyticsStruct_NoClientKeysWithoutCapture(t *testing.T) {
	st, err := buildAnalyticsStruct(map[string]any{}, nil)
	require.NoError(t, err)
	assert.NotContains(t, st.GetFields(), analytics.ClientRequestIDKey)
	assert.NotContains(t, st.GetFields(), analytics.ClientPathKey)
}

// A path that is only a query string, or empty, has nothing to log.
func TestBuildAnalyticsStruct_EmptyClientPathEmitsNoKey(t *testing.T) {
	for _, p := range []string{"", "?a=1"} {
		execCtx := &PolicyExecutionContext{requestID: "req-1", sharedCtx: &policy.SharedContext{}, clientPath: p}
		st, err := buildAnalyticsStruct(map[string]any{}, execCtx)
		require.NoError(t, err)
		assert.NotContains(t, st.GetFields(), analytics.ClientPathKey, "clientPath %q", p)
		assert.Contains(t, st.GetFields(), analytics.ClientRequestIDKey, "request ID is independent of the path")
	}
}

// The client path does not depend on the shared context (and vice versa).
func TestBuildAnalyticsStruct_ClientPathWithoutSharedContext(t *testing.T) {
	st, err := buildAnalyticsStruct(map[string]any{}, &PolicyExecutionContext{clientPath: "/orders/v1/items"})
	require.NoError(t, err)
	assert.Equal(t, "/orders/v1/items", st.GetFields()[analytics.ClientPathKey].GetStringValue())
	assert.NotContains(t, st.GetFields(), analytics.ClientRequestIDKey)
}

// Only the first '?' splits the path; later '?' and encoded characters are kept as sent.
func TestBuildAnalyticsStruct_ClientPathSplitsOnFirstQuestionMarkOnly(t *testing.T) {
	execCtx := &PolicyExecutionContext{clientPath: "/orders/v1/items/a%20b?x=1?y=2"}
	st, err := buildAnalyticsStruct(map[string]any{}, execCtx)
	require.NoError(t, err)
	assert.Equal(t, "/orders/v1/items/a%20b", st.GetFields()[analytics.ClientPathKey].GetStringValue())
}

// Pre-existing analytics_data keys are unaffected by the new ones.
func TestBuildAnalyticsStruct_OtherPolicyKeysStillForwarded(t *testing.T) {
	execCtx := &PolicyExecutionContext{
		sharedCtx:  &policy.SharedContext{RequestID: "req-1", APIName: "TestAPI", APIVersion: "v1"},
		clientPath: "/orders/v1/items",
	}
	st, err := buildAnalyticsStruct(map[string]any{"custom_key": "custom-value"}, execCtx)
	require.NoError(t, err)
	assert.Equal(t, "custom-value", st.GetFields()["custom_key"].GetStringValue())
	assert.Equal(t, "TestAPI", st.GetFields()[analytics.APINameKey].GetStringValue())
}

// A policy can reassign the exported SharedContext.RequestID; the logged client
// request ID must still be the one the engine captured before any policy ran.
func TestBuildAnalyticsStruct_ClientRequestIDIgnoresSharedContextMutation(t *testing.T) {
	execCtx := &PolicyExecutionContext{requestID: "req-1", sharedCtx: &policy.SharedContext{RequestID: "req-1"}}
	execCtx.sharedCtx.RequestID = "tampered"

	st, err := buildAnalyticsStruct(nil, execCtx)
	require.NoError(t, err)
	assert.Equal(t, "req-1", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
}

// The captured ID is also emitted when the request has no shared context.
func TestBuildAnalyticsStruct_ClientRequestIDWithoutSharedContext(t *testing.T) {
	st, err := buildAnalyticsStruct(nil, &PolicyExecutionContext{requestID: "req-1"})
	require.NoError(t, err)
	assert.Equal(t, "req-1", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
}

func headerPhaseHeaders(pairs ...string) *extprocv3.HttpHeaders {
	var hv []*corev3.HeaderValue
	for i := 0; i < len(pairs); i += 2 {
		hv = append(hv, &corev3.HeaderValue{Key: pairs[i], RawValue: []byte(pairs[i+1])})
	}
	return &extprocv3.HttpHeaders{Headers: &corev3.HeaderMap{Headers: hv}}
}

var headerPhaseFailure = &resolver.ResolutionError{Kind: resolver.FailureInvalidRequest}

// A request refused in the header phase has no execution context, so its client fields
// come from the request headers.
func TestResolutionFailureAnalytics_HeaderPhaseCarriesClientFields(t *testing.T) {
	st := resolutionFailureAnalytics(nil, nil, headerPhaseFailure,
		headerPhaseHeaders(":path", "/ctx/v1/tasks?token=dummy-secret&a=1", "x-request-id", "req-1"))

	require.NotNil(t, st)
	assert.Equal(t, "req-1", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/ctx/v1/tasks", st.GetFields()[analytics.ClientPathKey].GetStringValue())
	assert.Contains(t, st.GetFields(), TerminalReasonKey, "the failure's own fields are still carried")
}

func TestResolutionFailureAnalytics_HeaderPhaseUsesFirstRequestID(t *testing.T) {
	st := resolutionFailureAnalytics(nil, nil, headerPhaseFailure,
		headerPhaseHeaders("x-request-id", "first", "x-request-id", "second"))

	assert.Equal(t, "first", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
}

func TestResolutionFailureAnalytics_HeaderPhaseOmitsMissingFields(t *testing.T) {
	st := resolutionFailureAnalytics(nil, nil, headerPhaseFailure, headerPhaseHeaders(":method", "POST"))
	assert.NotContains(t, st.GetFields(), analytics.ClientRequestIDKey)
	assert.NotContains(t, st.GetFields(), analytics.ClientPathKey)

	st = resolutionFailureAnalytics(nil, nil, headerPhaseFailure, nil)
	assert.NotContains(t, st.GetFields(), analytics.ClientRequestIDKey)
	assert.NotContains(t, st.GetFields(), analytics.ClientPathKey)

	st = resolutionFailureAnalytics(nil, nil, headerPhaseFailure, headerPhaseHeaders(":path", "?only=query"))
	assert.NotContains(t, st.GetFields(), analytics.ClientPathKey, "a query-only path leaves no path")
}

// Route-supplied fields cannot forge the reserved keys: they are dropped, and only the
// request's own headers set them.
func TestResolutionFailureAnalytics_HeaderPhaseIgnoresForgedRouteFields(t *testing.T) {
	forged := map[string]any{analytics.ClientRequestIDKey: "forged", analytics.ClientPathKey: "/forged"}

	st := resolutionFailureAnalytics(forged, nil, headerPhaseFailure, headerPhaseHeaders())
	assert.NotContains(t, st.GetFields(), analytics.ClientRequestIDKey)
	assert.NotContains(t, st.GetFields(), analytics.ClientPathKey)

	st = resolutionFailureAnalytics(forged, nil, headerPhaseFailure,
		headerPhaseHeaders(":path", "/real", "x-request-id", "real"))
	assert.Equal(t, "real", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/real", st.GetFields()[analytics.ClientPathKey].GetStringValue())
}

// With an execution context the context's own capture is used and the headers are not read.
func TestResolutionFailureAnalytics_ExecutionContextWinsOverHeaders(t *testing.T) {
	execCtx := &PolicyExecutionContext{requestID: "ctx-id", clientPath: "/ctx-path"}

	st := resolutionFailureAnalytics(nil, execCtx, headerPhaseFailure,
		headerPhaseHeaders(":path", "/header-path", "x-request-id", "header-id"))

	assert.Equal(t, "ctx-id", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/ctx-path", st.GetFields()[analytics.ClientPathKey].GetStringValue())
}

// A client can send bytes that are not valid UTF-8 in x-request-id or in the path. A protobuf
// string field must be valid UTF-8, so storing them as sent would make the ext_proc response
// unmarshalable and fail the request.
func TestBuildAnalyticsStruct_ClientFieldsWithInvalidUTF8StillMarshal(t *testing.T) {
	execCtx := &PolicyExecutionContext{requestID: "id-\xff-1", clientPath: "/p\xfe/x?q=\xff"}

	st, err := buildAnalyticsStruct(nil, execCtx)
	require.NoError(t, err)
	_, err = proto.Marshal(st)
	require.NoError(t, err, "the analytics struct must be marshalable")
	assert.Equal(t, "id-\uFFFD-1", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/p\uFFFD/x", st.GetFields()[analytics.ClientPathKey].GetStringValue())
}

func TestResolutionFailureAnalytics_HeaderPhaseInvalidUTF8StillMarshals(t *testing.T) {
	st := resolutionFailureAnalytics(nil, nil, headerPhaseFailure,
		headerPhaseHeaders(":path", "/p\xfe", "x-request-id", "id-\xff"))

	require.NotNil(t, st)
	_, err := proto.Marshal(st)
	require.NoError(t, err)
	assert.Equal(t, "id-\uFFFD", st.GetFields()[analytics.ClientRequestIDKey].GetStringValue())
}

// Values that are already valid UTF-8 are stored exactly as sent.
func TestAddClientFields_ValidValuesAreUnchanged(t *testing.T) {
	fields := map[string]*structpb.Value{}
	addClientFields(fields, "abc-123", "/ctx/v1/items")
	assert.Equal(t, "abc-123", fields[analytics.ClientRequestIDKey].GetStringValue())
	assert.Equal(t, "/ctx/v1/items", fields[analytics.ClientPathKey].GetStringValue())
}

// A policy cannot set the reserved client fields in the ext_proc metadata namespace either.
func TestBuildDynamicMetadata_DropsPolicySuppliedClientFields(t *testing.T) {
	md := buildDynamicMetadata(nil, nil, map[string]map[string]interface{}{
		constants.ExtProcFilterName: {
			analytics.ClientRequestIDKey: "forged-id",
			analytics.ClientPathKey:      "/forged",
			"policy-key":                 "kept",
		},
	})
	ns := md.GetFields()[constants.ExtProcFilterName].GetStructValue()
	require.NotNil(t, ns)
	assert.NotContains(t, ns.GetFields(), analytics.ClientRequestIDKey)
	assert.NotContains(t, ns.GetFields(), analytics.ClientPathKey)
	assert.Equal(t, "kept", ns.GetFields()["policy-key"].GetStringValue())
}
