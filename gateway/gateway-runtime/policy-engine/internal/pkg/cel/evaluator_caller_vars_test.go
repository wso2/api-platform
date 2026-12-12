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

package cel

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func headerCtxWithAuth(ac *policy.AuthContext) *policy.RequestHeaderContext {
	return &policy.RequestHeaderContext{
		SharedContext: &policy.SharedContext{RequestID: "r", Metadata: map[string]interface{}{}, AuthContext: ac},
		Headers:       policy.NewHeaders(map[string][]string{}),
		Path:          "/bookings",
		Method:        "POST",
	}
}

func TestCallerVars(t *testing.T) {
	e, err := NewCELEvaluator()
	require.NoError(t, err)

	onBehalf := &policy.AuthContext{Authenticated: true, Subject: "u-alice", Caller: &policy.CallerContext{
		Subject: "u-alice", SubjectType: "user", SubjectTypeSource: "lookup_not_found",
		Actor:     &policy.ActorInfo{Subject: "ag-travel", Type: "agent", TypeSource: "lookup"},
		Delegated: true, DelegationDepth: 1, TrustTier: "first-party",
	}}
	agentDirect := &policy.AuthContext{Authenticated: true, Subject: "ag-travel", Caller: &policy.CallerContext{Subject: "ag-travel", SubjectType: "agent", SubjectTypeSource: "claim"}}
	user := &policy.AuthContext{Authenticated: true, Subject: "u-alice", Caller: &policy.CallerContext{Subject: "u-alice", SubjectType: "user", SubjectTypeSource: "claim"}}
	apiKey := &policy.AuthContext{Authenticated: true, Subject: "app", AuthType: "apikey"}
	// jwt-auth, then api-key-auth: the API-key layer carries no caller, so it does not hide one.
	jwtThenAPIKey := &policy.AuthContext{Authenticated: true, Subject: "app", AuthType: "apikey", Previous: onBehalf}
	// Values outside the closed sets, from a hand-built caller: conditions see unknown / none,
	// as Python, metrics and analytics do. A direct call's actor variables stay "".
	odd := &policy.AuthContext{Authenticated: true, Subject: "r2", Caller: &policy.CallerContext{
		Subject: "r2", SubjectType: "robot", SubjectTypeSource: "guess",
		Actor: &policy.ActorInfo{Subject: "r3", Type: "robot", TypeSource: "guess"}, Delegated: true, DelegationDepth: 1,
	}}
	oddDirect := &policy.AuthContext{Authenticated: true, Subject: "r2", Caller: &policy.CallerContext{Subject: "r2", SubjectType: "robot"}}

	cases := []struct {
		name string
		ac   *policy.AuthContext
		expr string
		want bool
	}{
		{"agent on behalf", onBehalf, "caller.Agent == 'ag-travel'", true},
		{"agent non-empty", onBehalf, "caller.Agent != ''", true},
		{"user of delegated", onBehalf, "caller.User == 'u-alice' && caller.Delegated && caller.Depth == 1", true},
		{"actor type", onBehalf, "caller.ActorType == 'agent' && caller.ActorSource == 'lookup'", true},
		{"tier", onBehalf, "caller.Tier == 'first-party'", true},
		{"subject source", onBehalf, "caller.SubjectSource == 'lookup_not_found'", true},
		{"agent direct", agentDirect, "caller.Agent == 'ag-travel' && !caller.Delegated", true},
		{"plain user is not an agent", user, "caller.Agent != ''", false},
		{"acting type user", user, "caller.ActingType == 'user'", true},
		{"acting type is the actor", onBehalf, "caller.ActingType == 'agent' && caller.SubjectType == 'user'", true},
		{"acting type is the subject on a direct call", agentDirect, "caller.ActingType == 'agent'", true},
		{"api key layer acting type is unknown", apiKey, "caller.ActingType == 'unknown'", true},
		{"api key layer is unknown", apiKey, "caller.SubjectType == 'unknown' && caller.Agent == ''", true},
		{"no auth at all", nil, "caller.ActingType == 'unknown' && caller.Depth == 0", true},
		{"unrecognised types read as unknown", odd, "caller.SubjectType == 'unknown' && caller.SubjectSource == 'none' && caller.ActorType == 'unknown' && caller.ActorSource == 'none' && caller.ActingType == 'unknown' && caller.Agent == ''", true},
		{"unrecognised type on a direct call", oddDirect, "caller.SubjectType == 'unknown' && caller.ActorType == '' && caller.ActorSource == '' && caller.ActingType == 'unknown'", true},
		{"a later api-key layer keeps the caller", jwtThenAPIKey, "caller.Agent == 'ag-travel' && caller.User == 'u-alice' && caller.ActingType == 'agent'", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := e.EvaluateRequestHeaderCondition(tc.expr, headerCtxWithAuth(tc.ac))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// caller.* is bound in every phase, so a condition never fails for a missing variable.
func TestCallerVarsEveryPhase(t *testing.T) {
	e, err := NewCELEvaluator()
	require.NoError(t, err)
	shared := &policy.SharedContext{Metadata: map[string]interface{}{}}
	h := policy.NewHeaders(map[string][]string{})
	expr := "caller.Agent == ''"

	ok, err := e.EvaluateRequestBodyCondition(expr, &policy.RequestContext{SharedContext: shared, Headers: h})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = e.EvaluateResponseHeaderCondition(expr, &policy.ResponseHeaderContext{SharedContext: shared, RequestHeaders: h, ResponseHeaders: h})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = e.EvaluateResponseBodyCondition(expr, &policy.ResponseContext{SharedContext: shared, RequestHeaders: h, ResponseHeaders: h})
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = e.EvaluateFaultCondition(expr, &policy.FaultContext{SharedContext: shared, RequestHeaders: h, ResponseHeaders: h})
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = e.EvaluateRequestHeaderCondition("caller.Agent", headerCtxWithAuth(nil))
	assert.Error(t, err, "caller.Agent is a string, not a bool")
	_, err = e.EvaluateRequestHeaderCondition("caller.Agnet != ''", headerCtxWithAuth(nil))
	assert.Error(t, err, "a misspelt caller variable does not compile")
}

// A compile failure is cached per expression and returned without recompiling.
func TestCompileFailureCached(t *testing.T) {
	ev, err := NewCELEvaluator()
	if err != nil {
		t.Fatal(err)
	}
	e := ev.(*celEvaluator)
	_, err1 := e.getOrCompileProgram("caller.Agnet != ''")
	if err1 == nil {
		t.Fatal("a misspelt caller variable must not compile")
	}
	if _, ok := e.compileErrs["caller.Agnet != ''"]; !ok {
		t.Fatal("failure not cached")
	}
	_, err2 := e.getOrCompileProgram("caller.Agnet != ''")
	if err2 != err1 {
		t.Fatal("expected the cached error")
	}
	for i := 0; i < maxCompileErrs+5; i++ {
		_, _ = e.getOrCompileProgram(fmt.Sprintf("nope%d(", i))
	}
	if len(e.compileErrs) > maxCompileErrs {
		t.Fatalf("cache unbounded: %d", len(e.compileErrs))
	}
}

// An expression that cannot name a caller.* variable gets no caller bindings (no per-call cost);
// one that can gets all of them, also without a caller.
func TestWithCallerVarsOnlyWhenReferenced(t *testing.T) {
	plain := withCallerVars(map[string]interface{}{"x": 1}, nil, `request.Method == "GET"`)
	if len(plain) != 1 {
		t.Fatalf("caller vars bound for an expression without caller: %v", plain)
	}
	bound := withCallerVars(map[string]interface{}{}, nil, `caller.Agent != ''`)
	if len(bound) != 13 || bound["caller.Agent"] != "" {
		t.Fatalf("caller vars: %v", bound)
	}
}

func BenchmarkConditionWithoutCaller(b *testing.B) {
	ev, err := NewCELEvaluator()
	if err != nil {
		b.Fatal(err)
	}
	ctx := &policy.RequestHeaderContext{SharedContext: &policy.SharedContext{}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, _ = ev.EvaluateRequestHeaderCondition(`processing.phase == "request_headers"`, ctx)
	}
}
