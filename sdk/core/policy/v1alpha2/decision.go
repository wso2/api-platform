/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.com) All Rights Reserved.
 *
 *  Licensed under the Apache License, Version 2.0 (the "License");
 *  you may not use this file except in compliance with the License.
 *  You may obtain a copy of the License at
 *
 *  http://www.apache.org/licenses/LICENSE-2.0
 *
 *  Unless required by applicable law or agreed to in writing, software
 *  distributed under the License is distributed on an "AS IS" BASIS,
 *  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *  See the License for the specific language governing permissions and
 *  limitations under the License.
 *
 */

package policyv1alpha2

import (
	"sort"
	"unicode/utf8"
)

// DecisionOutcome is what an authorization decision concluded.
type DecisionOutcome string

// Decision outcomes a policy reports with RecordDecision.
const (
	DecisionAllow     DecisionOutcome = "allow"
	DecisionDeny      DecisionOutcome = "deny"
	DecisionChallenge DecisionOutcome = "challenge"
)

// Bounds on what a policy can record. The engine reads (and clears) the decisions after each
// policy invocation in the request header and body phases, so MaxRecordedDecisions is per policy
// invocation; further calls are ignored. Details beyond MaxDecisionDetails are dropped (the
// lowest keys in sort order are kept), and each Details key and value, and Reason, is cut to
// MaxDecisionTextBytes bytes, ending in "…".
const (
	MaxRecordedDecisions = 8
	MaxDecisionDetails   = 16
	MaxDecisionTextBytes = 256
)

// Decision is an authorization decision a policy made for the request. The engine turns it into
// a metric, span attributes and an audit record, and stamps the policy name and version itself,
// so a policy cannot report a decision on another policy's behalf.
type Decision struct {
	// Outcome is DecisionAllow, DecisionDeny or DecisionChallenge.
	Outcome DecisionOutcome
	// Reason is a short, closed code such as "role_missing" (lower case, digits and '_',
	// at most 40 characters). Anything else is reported as "other".
	Reason string
	// Details are non-sensitive facts about the decision, such as the rule that decided. They are
	// reported with the decision; the gateway gives no key a meaning of its own. Never tokens,
	// credentials, ids or request content.
	Details map[string]string
}

// RecordDecision records an authorization decision for the request. It is append-only and
// bounded (see MaxRecordedDecisions; a call over the limit is ignored and counted, see
// TakeDecisionsOverLimit); a nil context or an unknown outcome is ignored. Only
// decisions recorded in the request header and body phases are reported; the engine drops (and
// logs) decisions recorded in the response phases.
func RecordDecision(shared *SharedContext, d Decision) {
	if shared == nil {
		return
	}
	switch d.Outcome {
	case DecisionAllow, DecisionDeny, DecisionChallenge:
	default:
		return
	}
	if len(shared.decisions) >= MaxRecordedDecisions {
		shared.decisionsOverLimit++
		return
	}
	d.Reason = ClipDecisionText(d.Reason)
	d.Details = boundedDetails(d.Details)
	shared.decisions = append(shared.decisions, d)
}

// TakeDecisions returns the decisions recorded since the last call and clears them. It is for
// the policy engine, which calls it after each policy.
func TakeDecisions(shared *SharedContext) []Decision {
	if shared == nil || len(shared.decisions) == 0 {
		return nil
	}
	out := shared.decisions
	shared.decisions = nil
	return out
}

// TakeDecisionsOverLimit returns how many decisions were ignored since the last call because
// MaxRecordedDecisions was reached, and resets the count. It is for the policy engine, which
// counts them as lost audit records.
func TakeDecisionsOverLimit(shared *SharedContext) int {
	if shared == nil {
		return 0
	}
	n := shared.decisionsOverLimit
	shared.decisionsOverLimit = 0
	return n
}

// boundedDetails copies details, keeping at most MaxDecisionDetails entries (the lowest keys in
// sort order, so the choice is deterministic) with every key and value clipped.
func boundedDetails(details map[string]string) map[string]string {
	if len(details) == 0 {
		return nil
	}
	keys := make([]string, 0, len(details))
	for k := range details {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) > MaxDecisionDetails {
		keys = keys[:MaxDecisionDetails]
	}
	cp := make(map[string]string, len(keys))
	for _, k := range keys {
		cp[ClipDecisionText(k)] = ClipDecisionText(details[k])
	}
	return cp
}

// ClipDecisionText cuts s to at most MaxDecisionTextBytes bytes on a UTF-8 boundary, ending a
// cut string in "…".
func ClipDecisionText(s string) string {
	return clipUTF8(s, MaxDecisionTextBytes)
}

func clipUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	const ellipsis = "…"
	cut := limit - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + ellipsis
}
