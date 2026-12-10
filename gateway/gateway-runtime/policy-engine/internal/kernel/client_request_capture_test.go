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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics"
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
