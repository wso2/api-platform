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
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

func challengeResponse() policy.ImmediateResponse {
	return policy.ImmediateResponse{StatusCode: 401,
		Headers: map[string]string{"WWW-Authenticate": `Bearer error="insufficient_user_authentication"`},
		Fault:   &policy.FaultDetails{Code: "900901", Type: policy.FaultTypeAuthorization, Description: "more authorization required"}}
}

// A policy that records its own challenge or deny and also returns the 401/403 fault yields one
// decision: the policy's own. The engine does not add a deny beside it.
func TestCollectDecisionsNoDoubleRecord(t *testing.T) {
	s := &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionChallenge, Reason: "step_up_required"})
	got := collectDecisions(s, challengeResponse())
	require.Len(t, got, 1)
	assert.Equal(t, "step_up_required", got[0].Reason)
	assert.Equal(t, policy.DecisionChallenge, got[0].Outcome)

	s = &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "role_missing"})
	got = collectDecisions(s, policy.ImmediateResponse{StatusCode: 403,
		Fault: &policy.FaultDetails{Code: "900910", Type: policy.FaultTypeAuthorization}})
	require.Len(t, got, 1)
	assert.Equal(t, "role_missing", got[0].Reason)

	// An allow the policy recorded earlier does not explain a rejection: the fault is added.
	s = &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionAllow, Reason: "within_limits"})
	got = collectDecisions(s, challengeResponse())
	require.Len(t, got, 2)
	assert.Equal(t, policy.DecisionDeny, got[1].Outcome)
}

func TestCollectDecisionsFromFaults(t *testing.T) {
	// No recorded decision: the auth fault becomes a deny with the fault code as reason.
	deny := policy.ImmediateResponse{StatusCode: 401, Fault: &policy.FaultDetails{Code: "900901", Type: policy.FaultTypeAuthentication}}
	got := collectDecisions(&policy.SharedContext{}, deny)
	require.Len(t, got, 1)
	assert.Equal(t, policy.DecisionDeny, got[0].Outcome)
	assert.Equal(t, "900901", got[0].Reason)

	// The engine does not read the response: a 401 with a step-up WWW-Authenticate header is a
	// deny unless the policy reports a challenge itself.
	got = collectDecisions(&policy.SharedContext{}, challengeResponse())
	require.Len(t, got, 1)
	assert.Equal(t, policy.DecisionDeny, got[0].Outcome)

	// A throttling fault is not an authorization decision.
	thr := policy.ImmediateResponse{StatusCode: 429, Fault: &policy.FaultDetails{Code: "900800", Type: policy.FaultTypeThrottling}}
	assert.Empty(t, collectDecisions(&policy.SharedContext{}, thr))

	// A bare 403 without a fault is not a decision; the same 403 with an authorization fault is.
	assert.Empty(t, collectDecisions(&policy.SharedContext{}, policy.ImmediateResponse{StatusCode: 403}))
	typed := policy.ImmediateResponse{StatusCode: 403, Fault: &policy.FaultDetails{Code: policy.FaultCodeAuthForbidden, Type: policy.FaultTypeAuthorization}}
	require.Len(t, collectDecisions(&policy.SharedContext{}, typed), 1)
}

func TestClosedReason(t *testing.T) {
	assert.Equal(t, "step_up_required", closedReason("p-closed", "step_up_required"))
	assert.Equal(t, reasonOther, closedReason("p-closed", "Has Spaces"))
	assert.Equal(t, reasonOther, closedReason("p-closed", ""))
	for i := 0; i < maxReasonsPerPolicy+5; i++ {
		closedReason("p-flood", "r"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	assert.Equal(t, reasonOther, closedReason("p-flood", "brand_new"))
}

func TestRecordDecisionsSpanAndMetadata(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	_, span := tp.Tracer("t").Start(context.Background(), "booking-rules")
	s := &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionAllow, Reason: "trusted_low_value"})
	recordDecisions(span, policy.PolicySpec{Name: "booking-rules", Version: "v0"}, s, policy.UpstreamRequestModifications{})
	span.End()
	got := map[attribute.Key]string{}
	for _, kv := range sr.Ended()[0].Attributes() {
		got[kv.Key] = kv.Value.Emit()
	}
	assert.Equal(t, "allow", got[attrAuthzDecision])
	assert.Equal(t, "trusted_low_value", got[attrAuthzReason])
	assert.Equal(t, "allow", s.Metadata[MetadataKeyAuthzDecision])
	assert.Equal(t, "trusted_low_value", s.Metadata[MetadataKeyAuthzReason])
	assert.Equal(t, "booking-rules", s.Metadata[MetadataKeyAuthzPolicy])
}

// The fault's text never matters. A refusal for invalid configuration (opaque-token-auth) is a
// decision only because the policy reports it; rewording the description changes nothing.
func TestCollectDecisionsIgnoresFaultText(t *testing.T) {
	for _, desc := range []string{"introspection provider refused: invalid caller configuration", "reworded"} {
		ref := policy.ImmediateResponse{StatusCode: 401, Fault: &policy.FaultDetails{Code: policy.FaultCodeMediationFailed,
			Type: policy.FaultTypeConfiguration, Description: desc}}
		assert.Empty(t, collectDecisions(&policy.SharedContext{}, ref), desc)

		s := &policy.SharedContext{}
		policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "caller_config_invalid"})
		got := collectDecisions(s, ref)
		require.Len(t, got, 1, desc)
		assert.Equal(t, "caller_config_invalid", got[0].Reason)

		auth := policy.ImmediateResponse{StatusCode: 401, Fault: &policy.FaultDetails{Code: "900900",
			Type: policy.FaultTypeAuthentication, Description: desc}}
		s = &policy.SharedContext{}
		policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "caller_config_invalid"})
		got = collectDecisions(s, auth)
		require.Len(t, got, 1, desc) // the recorded deny explains it; no second, derived one
		assert.Equal(t, "caller_config_invalid", got[0].Reason)
	}
}

// An auth policy's 5xx is an infrastructure error, not an authorization decision.
func TestCollectDecisionsIgnoresAuthServerErrors(t *testing.T) {
	for _, code := range []int{500, 502, 503} {
		ir := policy.ImmediateResponse{StatusCode: code, Fault: &policy.FaultDetails{Code: "900900",
			Type: policy.FaultTypeAuthentication, Description: "jwtauth.GetPolicy unavailable"}}
		assert.Empty(t, collectDecisions(&policy.SharedContext{}, ir), "status %d", code)
	}
	forbidden := policy.ImmediateResponse{StatusCode: 403, Fault: &policy.FaultDetails{Code: "900910", Type: policy.FaultTypeAuthorization}}
	require.Len(t, collectDecisions(&policy.SharedContext{}, forbidden), 1)
}

func TestDropLateDecisions(t *testing.T) {
	s := &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "late"})
	dropLateDecisions("p-late", s, "response_body")
	assert.Empty(t, policy.TakeDecisions(s))
	dropLateDecisions("p-late", nil, "response_body") // no panic
}

// A decision span carries the caller's type attributes, so a trace search for decisions shows who
// was decided about; ids stay off it.
func TestRecordDecisionsAnnotatesCaller(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	_, span := tp.Tracer("t").Start(context.Background(), "booking-rules")
	s := &policy.SharedContext{AuthContext: &policy.AuthContext{Authenticated: true, Subject: "user-1",
		Caller: &policy.CallerContext{SubjectType: policy.CallerTypeUser, TrustTier: "first-party", DelegationDepth: 1,
			Actor: &policy.ActorInfo{Subject: "agent-1", Type: policy.CallerTypeAgent}}}}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionChallenge, Reason: "challenged"})
	recordDecisions(span, policy.PolicySpec{Name: "booking-rules", Version: "v0"}, s, policy.UpstreamRequestModifications{})
	span.End()
	got := map[attribute.Key]string{}
	for _, kv := range sr.Ended()[0].Attributes() {
		got[kv.Key] = kv.Value.Emit()
	}
	assert.Equal(t, "challenge", got[attrAuthzDecision])
	assert.Equal(t, "user", got[attrCallerSubjectType])
	assert.Equal(t, "agent", got[attrCallerActorType])
	assert.Equal(t, "first-party", got[attrCallerTrustTier])
	assert.Equal(t, "1", got[attrCallerDelegationDepth])
	_, hasActorID := got[attrCallerActorID]
	_, hasUserID := got[attrUserID]
	assert.False(t, hasActorID || hasUserID, "ids must not be added by recordDecisions")
}

// Decisions a policy recorded over the SDK limit are dropped; the ones within it are reported.
func TestRecordDecisionsOverLimit(t *testing.T) {
	s := &policy.SharedContext{}
	for i := 0; i < policy.MaxRecordedDecisions+2; i++ {
		policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionChallenge, Reason: "challenged"})
	}
	recordDecisions(nil, policy.PolicySpec{Name: "booking-rules-over-limit", Version: "v0"}, s, policy.UpstreamRequestModifications{})
	assert.Equal(t, "challenge", s.Metadata[MetadataKeyAuthzDecision])
	assert.Zero(t, policy.TakeDecisionsOverLimit(s), "the over-limit count is consumed")
	assert.Empty(t, policy.TakeDecisions(s))
	assert.Equal(t, "2", s.Metadata[constants.AuthorizationDecisionsOmittedMetadataKey], "the request says its list misses them")
}

// Each decision rewrites every decision key, so they describe the latest decision. Details get no
// key of their own: they are reported only in the decision list. The version is the chain entry's.
func TestRecordDecisionsMetadataReplacesEarlierDecision(t *testing.T) {
	s := &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionChallenge, Reason: "challenged",
		Details: map[string]string{"rule": "amount_limit", "request_hash": "sha256:ab", "risk.rule": "x"}})
	recordDecisions(nil, policy.PolicySpec{Name: "booking-rules", Version: "v0.3.0"}, s, nil)
	list := s.Metadata[constants.AuthorizationDecisionsMetadataKey]
	delete(s.Metadata, constants.AuthorizationDecisionsMetadataKey)
	assert.Contains(t, list, `"risk.rule":"x"`, "the list keeps every detail")
	assert.Equal(t, map[string]interface{}{
		constants.AuthorizationDecisionMetadataKey:      "challenge",
		constants.AuthorizationReasonMetadataKey:        "challenged",
		constants.AuthorizationPolicyMetadataKey:        "booking-rules",
		constants.AuthorizationPolicyVersionMetadataKey: "v0.3.0",
	}, s.Metadata, "no detail gets a key of its own")

	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "role_missing"})
	recordDecisions(nil, policy.PolicySpec{Name: "rbac", Version: "v1.0.0"}, s, nil)
	assert.Equal(t, "rbac", s.Metadata[constants.AuthorizationPolicyMetadataKey])
	assert.Equal(t, "deny", s.Metadata[constants.AuthorizationDecisionMetadataKey])
	assert.Equal(t, "role_missing", s.Metadata[constants.AuthorizationReasonMetadataKey])
}

func decisionList(t *testing.T, s *policy.SharedContext) []listedDecision {
	t.Helper()
	raw, ok := s.Metadata[constants.AuthorizationDecisionsMetadataKey].(string)
	require.True(t, ok, "decision list missing")
	var l []listedDecision
	require.NoError(t, json.Unmarshal([]byte(raw), &l))
	return l
}

// Every decision on a request is listed in order, with its policy, version and details, while the
// single-value keys keep the last one.
func TestRecordDecisionsListsEveryDecision(t *testing.T) {
	s := &policy.SharedContext{}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionAllow, Reason: "scope_ok"})
	recordDecisions(nil, policy.PolicySpec{Name: "rbac", Version: "v1.0.0"}, s, nil)
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionChallenge, Reason: "challenged",
		Details: map[string]string{"rule": "amount_limit", "limit_state": "over"}})
	recordDecisions(nil, policy.PolicySpec{Name: "booking-rules", Version: "v0.3.0"}, s, nil)

	assert.Equal(t, []listedDecision{
		{Policy: "rbac", PolicyVersion: "v1.0.0", Decision: "allow", Reason: "scope_ok"},
		{Policy: "booking-rules", PolicyVersion: "v0.3.0", Decision: "challenge", Reason: "challenged",
			Details: map[string]string{"rule": "amount_limit", "limit_state": "over"}},
	}, decisionList(t, s))
	assert.Equal(t, "booking-rules", s.Metadata[constants.AuthorizationPolicyMetadataKey])
}

// A derived decision (from a 401 fault) is listed like a recorded one, with a closed reason.
func TestRecordDecisionsListsDerivedDecision(t *testing.T) {
	s := &policy.SharedContext{}
	recordDecisions(nil, policy.PolicySpec{Name: "jwt-auth", Version: "v1.8.0"}, s,
		policy.ImmediateResponse{StatusCode: 401, Fault: &policy.FaultDetails{Code: "900901", Type: policy.FaultTypeAuthentication}})
	assert.Equal(t, []listedDecision{{Policy: "jwt-auth", PolicyVersion: "v1.8.0", Decision: "deny", Reason: "900901"}}, decisionList(t, s))
}

// A value another policy wrote under the key is replaced, not appended to or trusted.
func TestDecisionListReplacesForeignValue(t *testing.T) {
	s := &policy.SharedContext{Metadata: map[string]interface{}{constants.AuthorizationDecisionsMetadataKey: "forged"}}
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "x"})
	recordDecisions(nil, policy.PolicySpec{Name: "p", Version: "v1"}, s, nil)
	assert.Len(t, decisionList(t, s), 1)
}

// The list is bounded in entries and bytes: details are dropped first, then entries are left out.
func TestDecisionListBounds(t *testing.T) {
	s := &policy.SharedContext{}
	for i := 0; i < maxListedDecisions+3; i++ {
		policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionAllow, Reason: "ok"})
		recordDecisions(nil, policy.PolicySpec{Name: "p-many", Version: "v1"}, s, nil)
	}
	assert.Len(t, decisionList(t, s), maxListedDecisions)
	assert.Equal(t, "3", s.Metadata[constants.AuthorizationDecisionsOmittedMetadataKey])

	// 16 allows, then a deny: the list is full and ends in allow, but the summary keys hold the
	// deny and the request says one decision is missing from the list.
	s = &policy.SharedContext{}
	for i := 0; i < maxListedDecisions; i++ {
		policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionAllow, Reason: "ok"})
		recordDecisions(nil, policy.PolicySpec{Name: "p-full", Version: "v1"}, s, nil)
	}
	_, present := s.Metadata[constants.AuthorizationDecisionsOmittedMetadataKey]
	assert.False(t, present, "a complete list has no omitted count")
	policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionDeny, Reason: "r17"})
	recordDecisions(nil, policy.PolicySpec{Name: "p-17", Version: "v1"}, s, nil)
	l17 := decisionList(t, s)
	assert.Len(t, l17, maxListedDecisions)
	assert.Equal(t, "allow", l17[len(l17)-1].Decision)
	assert.Equal(t, "deny", s.Metadata[MetadataKeyAuthzDecision])
	assert.Equal(t, "1", s.Metadata[constants.AuthorizationDecisionsOmittedMetadataKey])

	big := map[string]string{}
	for i := 0; i < 16; i++ {
		big[strings.Repeat(string(rune('a'+i)), 200)] = strings.Repeat("v", 256)
	}
	s = &policy.SharedContext{}
	for i := 0; i < 6; i++ {
		policy.RecordDecision(s, policy.Decision{Outcome: policy.DecisionAllow, Reason: "ok", Details: big})
		recordDecisions(nil, policy.PolicySpec{Name: "p-big", Version: "v1"}, s, nil)
	}
	l := decisionList(t, s)
	assert.Len(t, l, 6, "entries are kept without details when details do not fit")
	assert.NotNil(t, l[0].Details)
	assert.True(t, l[5].DetailsDropped)
	assert.Nil(t, l[5].Details)
	_, present = s.Metadata[constants.AuthorizationDecisionsOmittedMetadataKey]
	assert.False(t, present, "an entry kept without its details is not omitted")
	assert.LessOrEqual(t, len(s.Metadata[constants.AuthorizationDecisionsMetadataKey].(string)), maxDecisionListBytes)
}
