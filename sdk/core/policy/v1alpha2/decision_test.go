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
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRecordAndTakeDecisions(t *testing.T) {
	RecordDecision(nil, Decision{Outcome: DecisionAllow}) // no panic
	s := &SharedContext{}
	details := map[string]string{"rule": "booking"}
	RecordDecision(s, Decision{Outcome: DecisionChallenge, Reason: "step_up_required", Details: details})
	RecordDecision(s, Decision{Outcome: "maybe", Reason: "x"})
	details["rule"] = "changed"
	got := TakeDecisions(s)
	if len(got) != 1 || got[0].Outcome != DecisionChallenge || got[0].Details["rule"] != "booking" {
		t.Fatalf("got %+v", got)
	}
	if TakeDecisions(s) != nil {
		t.Fatal("decisions must be cleared after Take")
	}
	for i := 0; i < MaxRecordedDecisions+5; i++ {
		RecordDecision(s, Decision{Outcome: DecisionAllow, Reason: "r"})
	}
	if n := len(TakeDecisions(s)); n != MaxRecordedDecisions {
		t.Fatalf("bounded to %d, got %d", MaxRecordedDecisions, n)
	}
	// The ignored calls are counted, once, so the engine can report them as lost.
	if n := TakeDecisionsOverLimit(s); n != 5 {
		t.Fatalf("over-limit count = %d, want 5", n)
	}
	if n := TakeDecisionsOverLimit(s); n != 0 {
		t.Fatalf("over-limit count must reset, got %d", n)
	}
	// An invalid outcome is not a lost decision.
	for i := 0; i < MaxRecordedDecisions; i++ {
		RecordDecision(s, Decision{Outcome: DecisionAllow})
	}
	RecordDecision(s, Decision{Outcome: "maybe"})
	if n := TakeDecisionsOverLimit(s); n != 0 {
		t.Fatalf("an unknown outcome must not count as over the limit, got %d", n)
	}
	if TakeDecisionsOverLimit(nil) != 0 {
		t.Fatal("nil context")
	}
}

func TestRecordDecisionBoundsText(t *testing.T) {
	shared := &SharedContext{}
	long := strings.Repeat("k", 60<<10) // a 60 KB value, e.g. an attacker's kid
	details := map[string]string{long: long}
	for i := 0; i < 40; i++ {
		details[fmt.Sprintf("d%02d", i)] = "v"
	}
	RecordDecision(shared, Decision{Outcome: DecisionDeny, Reason: long, Details: details})
	got := TakeDecisions(shared)
	if len(got) != 1 {
		t.Fatalf("got %d decisions", len(got))
	}
	d := got[0]
	if len(d.Reason) > MaxDecisionTextBytes || !strings.HasSuffix(d.Reason, "…") {
		t.Fatalf("reason not clipped: %d bytes", len(d.Reason))
	}
	if len(d.Details) != MaxDecisionDetails {
		t.Fatalf("details not capped: %d", len(d.Details))
	}
	for k, v := range d.Details {
		if len(k) > MaxDecisionTextBytes || len(v) > MaxDecisionTextBytes {
			t.Fatalf("detail not clipped: %d/%d bytes", len(k), len(v))
		}
	}
}

func TestClipDecisionTextKeepsUTF8(t *testing.T) {
	s := strings.Repeat("é", 300) // 2 bytes each
	got := ClipDecisionText(s)
	if len(got) > MaxDecisionTextBytes || !utf8.ValidString(got) {
		t.Fatalf("bad clip: len %d valid %v", len(got), utf8.ValidString(got))
	}
	if ClipDecisionText("short") != "short" {
		t.Fatal("short text changed")
	}
}
