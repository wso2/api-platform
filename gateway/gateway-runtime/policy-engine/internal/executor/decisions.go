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
	"encoding/json"
	"log/slog"
	"regexp"
	"strconv"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Span attributes and SharedContext.Metadata keys for the decision a policy made. The metadata
// keys reach the analytics event and the traffic log ($ctx:metadata['authorization_decision']).
const (
	attrAuthzDecision = "gateway.authorization.decision"
	attrAuthzReason   = "gateway.authorization.reason"

	MetadataKeyAuthzDecision = constants.AuthorizationDecisionMetadataKey
	MetadataKeyAuthzReason   = constants.AuthorizationReasonMetadataKey
	MetadataKeyAuthzPolicy   = constants.AuthorizationPolicyMetadataKey

	reasonOther = "other"
	// maxReasonsPerPolicy caps the distinct reason label values one policy can create.
	maxReasonsPerPolicy = 32
	// maxListedDecisions and maxDecisionListBytes bound the per-request decision list that
	// reaches analytics and the traffic log, so a request with many policies, or decisions with
	// many large details, keeps its analytics event small.
	maxListedDecisions   = 16
	maxDecisionListBytes = 16 << 10
)

var reasonPattern = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// reasonLabels remembers the reasons each policy has used, so a policy that invents reasons
// cannot grow the metric without bound. Known reasons take the read lock only.
var reasonLabels = struct {
	sync.RWMutex
	seen map[string]map[string]struct{}
}{seen: map[string]map[string]struct{}{}}

// closedReason returns reason when it is a well-formed code within the policy's budget, and
// "other" otherwise.
func closedReason(policyName, reason string) string {
	if !reasonPattern.MatchString(reason) {
		return reasonOther
	}
	reasonLabels.RLock()
	_, known := reasonLabels.seen[policyName][reason]
	reasonLabels.RUnlock()
	if known {
		return reason
	}
	reasonLabels.Lock()
	defer reasonLabels.Unlock()
	set := reasonLabels.seen[policyName]
	if set == nil {
		set = map[string]struct{}{}
		reasonLabels.seen[policyName] = set
	}
	if _, ok := set[reason]; ok {
		return reason
	}
	if len(set) >= maxReasonsPerPolicy {
		return reasonOther
	}
	set[reason] = struct{}{}
	return reason
}

// collectDecisions returns the decisions the policy recorded, plus one derived from the policy's
// rejection: a 401 or 403 that carries an authentication or authorization fault. A bare status
// without such a fault, any other fault type, and a 5xx from an auth policy (an infrastructure
// error) are not decisions. A derived decision is always a deny: the engine reads only the fault
// type and the status, never the fault's text. When the policy itself recorded a deny or a
// challenge, that decision explains the rejection and the fault adds nothing, so nothing is
// counted twice. A policy whose rejection doesn't fit this, such as a refusal for invalid
// configuration, reports its decision itself.
func collectDecisions(shared *policy.SharedContext, action any) []policy.Decision {
	out := policy.TakeDecisions(shared)
	ir, ok := action.(policy.ImmediateResponse)
	if !ok || ir.Fault == nil {
		return out
	}
	if ir.Fault.Type != policy.FaultTypeAuthentication && ir.Fault.Type != policy.FaultTypeAuthorization {
		return out
	}
	if ir.StatusCode != 401 && ir.StatusCode != 403 {
		return out
	}
	for _, d := range out {
		if d.Outcome == policy.DecisionDeny || d.Outcome == policy.DecisionChallenge {
			return out
		}
	}
	return append(out, policy.Decision{Outcome: policy.DecisionDeny, Reason: ir.Fault.Code})
}

// overLimitWarned remembers the policies already warned about recording too many decisions.
var overLimitWarned sync.Map

// recordDecisions reports each decision the policy made: the decision metric, the policy span's
// attributes (the decision, and the caller's gateway.caller.* type attributes) and the request's
// metadata, which reaches the analytics event and the traffic log. The policy name and version
// come from the chain, never from the policy.
func recordDecisions(span trace.Span, spec policy.PolicySpec, shared *policy.SharedContext, action any) {
	if shared == nil {
		return
	}
	// Decisions the policy recorded beyond the SDK's limit never reach any signal; the request
	// records that its list is incomplete, and the policy is told once.
	if n := policy.TakeDecisionsOverLimit(shared); n > 0 {
		if shared.Metadata == nil {
			shared.Metadata = map[string]interface{}{}
		}
		addOmittedDecisions(shared.Metadata, n)
		if _, seen := overLimitWarned.LoadOrStore(spec.Name, struct{}{}); !seen {
			slog.Warn("Policy recorded more authorization decisions than one invocation may; the extra ones are not reported",
				"policy", spec.Name, "limit", policy.MaxRecordedDecisions)
		}
	}
	decisions := collectDecisions(shared, action)
	if len(decisions) == 0 {
		return
	}
	caller, callerOK := policy.ResolveCaller(shared.AuthContext)
	if callerOK {
		// The decision span also says who was decided about (types, tier, depth; never ids), so a
		// trace search for decisions shows the caller without joining to the auth policy's span.
		annotateCallerSpan(span, caller)
	}
	actorType, tier := "none", caller.TrustTier
	if caller.Actor != nil {
		actorType = closedType(caller.Actor.Type)
	}
	if tier == "" {
		tier = "none"
	}
	for _, d := range decisions {
		reason := closedReason(spec.Name, d.Reason)
		if metrics.AuthzDecisionsTotal != nil {
			metrics.AuthzDecisionsTotal.WithLabelValues(spec.Name, string(d.Outcome), reason,
				closedType(caller.SubjectType), actorType, tier).Inc()
		}
		if span != nil && span.IsRecording() {
			span.SetAttributes(attribute.String(attrAuthzDecision, string(d.Outcome)), attribute.String(attrAuthzReason, reason))
		}
		if shared.Metadata == nil {
			shared.Metadata = map[string]interface{}{}
		}
		setDecisionMetadata(shared.Metadata, d, reason, spec)
		appendDecisionList(shared.Metadata, d, reason, spec)
	}
}

// listedDecision is one entry of the per-request decision list.
type listedDecision struct {
	Policy         string            `json:"policy"`
	PolicyVersion  string            `json:"policy_version,omitempty"`
	Decision       string            `json:"decision"`
	Reason         string            `json:"reason"`
	Details        map[string]string `json:"details,omitempty"`
	DetailsDropped bool              `json:"details_dropped,omitempty"`
}

// listFullWarned remembers the policies already warned about a full decision list.
var listFullWarned sync.Map

// appendDecisionList adds the decision to the request's decision list (a JSON array under
// AuthorizationDecisionsMetadataKey). An entry that would take the list past
// maxDecisionListBytes is kept without its details; a decision past maxListedDecisions, or one
// that does not fit even without details, is left out of the list (the metric and the span still
// have it): the request's omitted count goes up, and the policy is warned once. A value another policy wrote under the key that is not
// such a list is replaced.
func appendDecisionList(md map[string]interface{}, d policy.Decision, reason string, spec policy.PolicySpec) {
	var list []listedDecision
	if raw, ok := md[constants.AuthorizationDecisionsMetadataKey].(string); ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			list = nil
		}
	}
	entry := listedDecision{Policy: spec.Name, PolicyVersion: spec.Version, Decision: string(d.Outcome), Reason: reason}
	if len(d.Details) > 0 {
		entry.Details = d.Details
	}
	encode := func(l []listedDecision) ([]byte, bool) {
		b, err := json.Marshal(l)
		return b, err == nil && len(b) <= maxDecisionListBytes
	}
	if len(list) < maxListedDecisions {
		b, fits := encode(append(list, entry))
		if !fits && entry.Details != nil {
			entry.Details, entry.DetailsDropped = nil, true
			b, fits = encode(append(list, entry))
		}
		if fits {
			md[constants.AuthorizationDecisionsMetadataKey] = string(b)
			return
		}
	}
	if b, ok := encode(list); ok && len(list) > 0 {
		md[constants.AuthorizationDecisionsMetadataKey] = string(b)
	}
	addOmittedDecisions(md, 1)
	if _, seen := listFullWarned.LoadOrStore(spec.Name, struct{}{}); !seen {
		slog.Warn("The request's authorization decision list is full; this decision is counted and traced but not listed, and the request's authorization_decisions_omitted count records it",
			"policy", spec.Name, "max_decisions", maxListedDecisions, "max_bytes", maxDecisionListBytes)
	}
}

// addOmittedDecisions adds n to the request's count of decisions missing from its decision list,
// so a consumer of the analytics event or the traffic log can tell the list is incomplete.
func addOmittedDecisions(md map[string]interface{}, n int) {
	have := 0
	if s, ok := md[constants.AuthorizationDecisionsOmittedMetadataKey].(string); ok {
		have, _ = strconv.Atoi(s)
	}
	md[constants.AuthorizationDecisionsOmittedMetadataKey] = strconv.Itoa(have + n)
}

// setDecisionMetadata records the decision for analytics and the traffic log. Every key is
// rewritten, so the keys always describe one decision, the latest. Details are reported only in
// the decision list (appendDecisionList); the engine gives no detail key a meaning of its own.
func setDecisionMetadata(md map[string]interface{}, d policy.Decision, reason string, spec policy.PolicySpec) {
	md[constants.AuthorizationDecisionMetadataKey] = string(d.Outcome) // consumers read a plain string
	md[constants.AuthorizationReasonMetadataKey] = reason
	md[constants.AuthorizationPolicyMetadataKey] = spec.Name
	md[constants.AuthorizationPolicyVersionMetadataKey] = spec.Version
}

// lateDecisionWarned remembers the policies already warned about, so the warning is logged once.
var lateDecisionWarned sync.Map

// dropLateDecisions discards decisions a policy recorded outside the request header and body
// phases. They are not reported (the request was already decided), and the policy is told once.
func dropLateDecisions(policyName string, shared *policy.SharedContext, phase string) {
	if shared == nil {
		return
	}
	if dropped := policy.TakeDecisions(shared); len(dropped) > 0 {
		if _, seen := lateDecisionWarned.LoadOrStore(policyName+"|"+phase, struct{}{}); !seen {
			slog.Warn("Policy recorded an authorization decision outside the request phases; it is not reported",
				"policy", policyName, "phase", phase, "decisions", len(dropped))
		}
	}
}
