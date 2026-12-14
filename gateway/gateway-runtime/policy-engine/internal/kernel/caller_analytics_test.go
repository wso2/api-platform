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

package kernel

import (
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// goldenCaller and goldenCallerFields are the same caller and the same expected fields as
// TestPopulateAuthAnalyticsMetadata_CallerKeys in gateway/system-policies/analytics. Change
// both together: a denied request and a completed one must describe the caller identically.
func goldenCaller() *policy.AuthContext {
	return &policy.AuthContext{Previous: &policy.AuthContext{
		Authenticated: true,
		Subject:       "u-alice",
		Caller: &policy.CallerContext{
			SubjectType: "user", Delegated: true, DelegationDepth: 2,
			TrustTier: "trusted", KeyManager: "auth0",
			Actor:      &policy.ActorInfo{Subject: "ag-travel", Issuer: "https://as", Type: "agent"},
			ActorChain: []policy.ActorInfo{{Subject: "ag-inner"}},
		},
	}}
}

var goldenCallerFields = map[string]any{
	dto.PropKeyCallerSubjectType:      "user",
	dto.PropKeyCallerActorID:          "ag-travel",
	dto.PropKeyCallerActorType:        "agent",
	dto.PropKeyCallerActorExternal:    "false",
	dto.PropKeyCallerActorSynthesised: "false",
	dto.PropKeyCallerActorChain:       `[{"sub":"ag-travel","iss":"https://as"},{"sub":"ag-inner"}]`,
	dto.PropKeyCallerDelegationDepth:  "2",
	dto.PropKeyCallerExternalInChain:  "false",
	dto.PropKeyCallerTrustTier:        "trusted",
	dto.PropKeyCallerKeyManager:       "auth0",
	dto.PropKeyCallerDelegation:       "delegated",
}

// malformedCaller has an act claim the gateway could not read: an actor with no id, unknown
// type and a malformed mark. Shared with the system-policy test, like goldenCaller.
func malformedCaller() *policy.AuthContext {
	return &policy.AuthContext{Authenticated: true, Subject: "u-alice", Caller: &policy.CallerContext{
		Subject: "u-alice", SubjectType: "unknown", Delegated: true, DelegationDepth: 1,
		Actor: &policy.ActorInfo{Type: "unknown", Malformed: true},
	}}
}

var malformedCallerFields = map[string]any{
	dto.PropKeyCallerSubjectType:      "unknown",
	dto.PropKeyCallerActorType:        "unknown",
	dto.PropKeyCallerActorExternal:    "false",
	dto.PropKeyCallerActorSynthesised: "false",
	dto.PropKeyCallerActorChain:       `[{"sub":""}]`,
	dto.PropKeyCallerDelegationDepth:  "1",
	dto.PropKeyCallerExternalInChain:  "false",
	dto.PropKeyCallerDelegation:       "malformed",
}

func TestCallerAnalyticsFields(t *testing.T) {
	assert.Equal(t, goldenCallerFields, callerAnalyticsFields(goldenCaller()))

	direct := callerAnalyticsFields(&policy.AuthContext{Authenticated: true, Subject: "alice",
		Caller: &policy.CallerContext{Subject: "alice", SubjectType: "user"}})
	assert.Equal(t, "direct", direct[dto.PropKeyCallerDelegation])
	assert.NotContains(t, direct, dto.PropKeyCallerActorID, "a direct call has no actor fields")
	assert.NotContains(t, direct, dto.PropKeyCallerActorChain)
	assert.NotContains(t, direct, dto.PropKeyCallerTrustTier, "no tier matched: left out, not empty")

	// Exact field sets, so the two copies (here and the analytics system policy) can't add or
	// drop a key unnoticed. The same fixtures are in TestPopulateAuthAnalyticsMetadata_CallerKeys.
	assert.Equal(t, map[string]any{
		dto.PropKeyCallerSubjectType:     "user",
		dto.PropKeyCallerDelegationDepth: "0",
		dto.PropKeyCallerExternalInChain: "false",
		dto.PropKeyCallerDelegation:      "direct",
	}, direct)
	assert.Equal(t, malformedCallerFields, callerAnalyticsFields(malformedCaller()))

	assert.Nil(t, callerAnalyticsFields(nil))
	assert.Nil(t, callerAnalyticsFields(&policy.AuthContext{Authenticated: true, Subject: "key-1"}),
		"api-key-auth builds no caller: nothing is added")
}

func shortCircuitContext(t *testing.T, auth *policy.AuthContext) *PolicyExecutionContext {
	f := newResolutionFixture(t)
	ec := newPolicyExecutionContext(f.server, "POST|/bookings|example.com", &registry.PolicyChain{})
	ec.buildRequestContexts(&extprocv3.HttpHeaders{Headers: &corev3.HeaderMap{}},
		RouteMetadata{RouteName: "POST|/bookings|example.com"})
	ec.sharedCtx.AuthContext = auth
	return ec
}

// jwt-auth built the caller, then a later policy refused with 403: the event for that
// refusal names who was refused, as a completed request's event does.
func TestShortCircuitAnalytics_CarriesTheCaller(t *testing.T) {
	ec := shortCircuitContext(t, goldenCaller())
	got := collectShortCircuitAnalytics(ec, nil, nil, policy.ImmediateResponse{StatusCode: 403})
	for k, v := range goldenCallerFields {
		assert.Equal(t, v, got[k], k)
	}
}

func TestShortCircuitAnalytics_RefusedIdentity(t *testing.T) {
	auth := &policy.AuthContext{Authenticated: true, AuthType: "jwt", Subject: "alice",
		Caller: &policy.CallerContext{Subject: "alice", SubjectType: "user", Delegated: true, DelegationDepth: 1,
			Actor: &policy.ActorInfo{Subject: "travel-42", Type: "agent"}}}
	// A newer API key must not displace the caller's subject or auth type.
	chain := &policy.AuthContext{Authenticated: true, Subject: "key-1", AuthType: "apikey", Previous: auth}
	ec := shortCircuitContext(t, chain)
	refusal := policy.ImmediateResponse{StatusCode: 403}
	got := collectShortCircuitAnalytics(ec, nil, nil, refusal)
	assert.Equal(t, "alice", got[dto.PropKeyAuthUserID])
	assert.Equal(t, "jwt", got[dto.PropKeyAuthType])
	assert.Equal(t, "travel-42", got[dto.PropKeyCallerActorID])
	assert.Equal(t, "agent", got[dto.PropKeyCallerActorType])

	ec.analyticsMetadata = map[string]any{dto.PropKeyAuthUserID: "masked", dto.PropKeyAuthType: "custom"}
	got = collectShortCircuitAnalytics(ec, nil, nil, refusal)
	assert.Equal(t, "masked", got[dto.PropKeyAuthUserID])
	assert.Equal(t, "custom", got[dto.PropKeyAuthType])

	direct := &policy.AuthContext{Authenticated: true, Subject: "travel-42", AuthType: "jwt",
		Caller: &policy.CallerContext{Subject: "travel-42", SubjectType: "agent"}}
	got = collectShortCircuitAnalytics(shortCircuitContext(t, direct), nil, nil, refusal)
	assert.Equal(t, "travel-42", got[dto.PropKeyAuthUserID])
	assert.NotContains(t, got, dto.PropKeyCallerActorID)
}

func TestShortCircuitAnalytics_SubjectlessCaller(t *testing.T) {
	auth := &policy.AuthContext{Authenticated: true, AuthType: "jwt", Caller: &policy.CallerContext{},
		Previous: &policy.AuthContext{Authenticated: true, Subject: "unrelated"}}
	got := collectShortCircuitAnalytics(shortCircuitContext(t, auth), nil, nil, policy.ImmediateResponse{StatusCode: 403})
	assert.NotContains(t, got, dto.PropKeyAuthUserID)
	assert.Equal(t, "jwt", got[dto.PropKeyAuthType])
}

func TestShortCircuitAnalytics_NoCallerAddsNothing(t *testing.T) {
	for name, auth := range map[string]*policy.AuthContext{
		"unauthenticated":   nil,
		"unverified":        {Subject: "alice", AuthType: "jwt", Caller: &policy.CallerContext{Subject: "alice"}},
		"api-key-auth only": {Authenticated: true, Subject: "key-1", AuthType: "apikey"},
	} {
		t.Run(name, func(t *testing.T) {
			got := collectShortCircuitAnalytics(shortCircuitContext(t, auth), nil, nil, policy.ImmediateResponse{StatusCode: 401})
			assert.NotContains(t, got, dto.PropKeyAuthUserID)
			assert.NotContains(t, got, dto.PropKeyAuthType)
			for k := range goldenCallerFields {
				assert.NotContains(t, got, k)
			}
		})
	}
}

// A value a policy set itself is kept; the engine only fills what nothing else set.
func TestShortCircuitAnalytics_PolicyValueWins(t *testing.T) {
	ec := shortCircuitContext(t, goldenCaller())
	got := collectShortCircuitAnalytics(ec, nil, nil, policy.ImmediateResponse{
		StatusCode:        403,
		AnalyticsMetadata: map[string]any{dto.PropKeyCallerTrustTier: "set-by-policy", dto.PropKeyAuthUserID: "policy-id"},
	})
	assert.Equal(t, "policy-id", got[dto.PropKeyAuthUserID])
	assert.Equal(t, "set-by-policy", got[dto.PropKeyCallerTrustTier])
	assert.Equal(t, "ag-travel", got[dto.PropKeyCallerActorID])
}

// A policy that ends the request in the ordinary buffered body phase goes through
// translateRequestActionsCore, not collectShortCircuitAnalytics: its event names the caller
// too, and the ending policy's own value still wins.
func TestBodyPhaseShortCircuit_CarriesTheCaller(t *testing.T) {
	ec := shortCircuitContext(t, goldenCaller())
	ec.requestBodyCtx = &policy.RequestContext{Path: "/bookings", SharedContext: ec.sharedCtx}
	result := &executor.RequestExecutionResult{
		ShortCircuited: true,
		FinalAction: policy.ImmediateResponse{
			StatusCode:        403,
			AnalyticsMetadata: map[string]any{dto.PropKeyCallerTrustTier: "set-by-policy"},
		},
	}
	rsl, err := translateRequestActionsCore(result, ec)
	require.NoError(t, err)
	require.NotNil(t, rsl.ImmediateResp)
	got := analyticsFromResponse(t, rsl.ImmediateResp)
	assert.Equal(t, "u-alice", got[dto.PropKeyAuthUserID])
	for k, v := range goldenCallerFields {
		if k == dto.PropKeyCallerTrustTier {
			continue
		}
		assert.Equal(t, v, got[k], k)
	}
	assert.Equal(t, "set-by-policy", got[dto.PropKeyCallerTrustTier])

	none := shortCircuitContext(t, &policy.AuthContext{Authenticated: true, Subject: "key-1", AuthType: "apikey"})
	none.requestBodyCtx = &policy.RequestContext{Path: "/bookings", SharedContext: none.sharedCtx}
	rsl, err = translateRequestActionsCore(&executor.RequestExecutionResult{
		ShortCircuited: true, FinalAction: policy.ImmediateResponse{StatusCode: 401},
	}, none)
	require.NoError(t, err)
	got = analyticsFromResponse(t, rsl.ImmediateResp)
	assert.NotContains(t, got, dto.PropKeyAuthUserID)
	assert.NotContains(t, got, dto.PropKeyAuthType)
	for k := range goldenCallerFields {
		assert.NotContains(t, got, k)
	}
}
