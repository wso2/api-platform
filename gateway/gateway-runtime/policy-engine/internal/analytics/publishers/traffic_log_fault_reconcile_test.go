/*
 *  Copyright (c) 2026, WSO2 LLC. (http://www.wso2.org) All Rights Reserved.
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

package publishers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/dto"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
)

// faultEvent is a failure as prepareAnalyticEvent leaves it after applyFaultDetails: the
// error object built from the collector's OnFault keys.
func faultEvent(e *dto.Error) *dto.Event {
	ev := createBaseEvent()
	ev.ProxyResponseCode = 446
	ev.ErrorType = string(dto.FaultCategoryOther)
	ev.Error = e
	return ev
}

// (a) The kernel's attribution is present and agrees: the blocks are the kernel's.
func TestFaultReconcile_KernelAttributionIsAuthoritative(t *testing.T) {
	ev := faultEvent(&dto.Error{
		ErrorCode: 446, Policy: "pii-guardrail", PolicyPhase: "response_body", Source: "gateway",
		Guardrail: &dto.ErrorGuardrail{Name: "pii-guardrail", Action: "block", Reason: "pii"},
	})
	ev.Properties[dto.PropKeyTerminalReason] = constants.TerminalReasonPolicyDenied
	ev.Properties[dto.PropKeyDeniedByPolicy] = "pii-guardrail"
	ev.Properties[dto.PropKeyDeniedByPolicyVersion] = "v1.1.0"
	ev.Properties[dto.PropKeyDeniedPhase] = "response_body"
	ev.Properties[constants.GuardrailHitMetadataKey] = true
	ev.Properties[constants.GuardrailNameMetadataKey] = "pii-guardrail"

	_, line := auditLine(t, ev)

	assert.Equal(t, map[string]interface{}{
		"terminalReason": constants.TerminalReasonPolicyDenied,
		"deniedBy":       map[string]interface{}{"policy": "pii-guardrail", "version": "v1.1.0", "phase": "response_body"},
	}, obj(t, line["decision"]))
	assert.Equal(t, map[string]interface{}{"hit": true, "name": "pii-guardrail"}, obj(t, line["guardrail"]))
}

// (b) No kernel attribution — a response guardrail that rejected by overriding the status
// reaches the fault chain as an outgoing response, so the kernel stamps no denial. The
// blocks are derived from the error object, with no terminalReason and no version invented.
func TestFaultReconcile_DerivedFromErrorWhenKernelKeysAbsent(t *testing.T) {
	ev := faultEvent(&dto.Error{
		ErrorCode: 446, Type: "guardrail", Policy: "word-count-guardrail", PolicyPhase: "response_body",
		Source:    "gateway",
		Guardrail: &dto.ErrorGuardrail{Name: "word-count", Action: "block", Reason: "too long"},
	})

	_, line := auditLine(t, ev)

	assert.Equal(t, map[string]interface{}{
		"deniedBy": map[string]interface{}{"policy": "word-count-guardrail", "phase": "response_body"},
	}, obj(t, line["decision"]))
	assert.Equal(t, map[string]interface{}{"hit": true, "name": "word-count"}, obj(t, line["guardrail"]))
	// The error object is emitted unchanged.
	errObj := obj(t, line["error"])
	assert.Equal(t, "word-count-guardrail", errObj["policy"])
	assert.Equal(t, map[string]interface{}{"name": "word-count", "action": "block", "reason": "too long"}, errObj["guardrail"])
}

// (b) Each SDK phase maps onto the same deniedBy phase; an unknown phase is omitted, never guessed.
func TestFaultReconcile_PhaseMapping(t *testing.T) {
	for in, want := range map[string]string{
		"request_headers":  "request_headers",
		"request_body":     "request_body",
		"response_headers": "response_headers",
		"response_body":    "response_body",
		"fault":            "",
		"":                 "",
	} {
		t.Run(in, func(t *testing.T) {
			_, line := auditLine(t, faultEvent(&dto.Error{ErrorCode: 403, Policy: "p", PolicyPhase: in, Source: "gateway"}))
			deniedBy := obj(t, obj(t, line["decision"])["deniedBy"])
			assert.Equal(t, "p", deniedBy["policy"])
			if want == "" {
				assert.NotContains(t, deniedBy, "phase")
			} else {
				assert.Equal(t, want, deniedBy["phase"])
			}
		})
	}
}

// (b) Only a policy denial yields deniedBy: an infrastructure or backend failure names no
// policy that denied anything.
func TestFaultReconcile_NonPolicyFaultsDeriveNoDeniedBy(t *testing.T) {
	cases := map[string]*dto.Error{
		"router failure, no policy":  {ErrorCode: 503, Source: "router", Type: "upstream"},
		"backend error":              {ErrorCode: 500, Source: "backend"},
		"policy named, backend side": {ErrorCode: 500, Source: "backend", Policy: "p", PolicyPhase: "response_body"},
		"engine error":               {ErrorCode: 500, Source: "gateway"},
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			_, line := auditLine(t, faultEvent(e))
			assert.NotContains(t, line, "decision")
			assert.NotContains(t, line, "guardrail")
			assert.Contains(t, line, "error")
		})
	}
}

// (b) A kernel policy_denied that could not name the policy is completed from the error;
// its terminalReason is kept.
func TestFaultReconcile_FillsMissingDeniedByOfKernelDenial(t *testing.T) {
	ev := faultEvent(&dto.Error{ErrorCode: 401, Policy: "mtls-auth", PolicyPhase: "request_headers", Source: "gateway"})
	ev.Properties[dto.PropKeyTerminalReason] = constants.TerminalReasonPolicyDenied

	_, line := auditLine(t, ev)

	assert.Equal(t, map[string]interface{}{
		"terminalReason": constants.TerminalReasonPolicyDenied,
		"deniedBy":       map[string]interface{}{"policy": "mtls-auth", "phase": "request_headers"},
	}, obj(t, line["decision"]))
}

// (c) Both present and they disagree: ours is kept and the error object is not changed.
func TestFaultReconcile_DisagreementKeepsKernelAndLeavesErrorUntouched(t *testing.T) {
	e := &dto.Error{
		ErrorCode: 446, Policy: "fault-formatter", PolicyPhase: "response_headers", Source: "gateway",
		Guardrail: &dto.ErrorGuardrail{Name: "other-guardrail", Action: "block"},
	}
	before := *e
	beforeGuardrail := *e.Guardrail
	ev := faultEvent(e)
	ev.Properties[dto.PropKeyTerminalReason] = constants.TerminalReasonPolicyDenied
	ev.Properties[dto.PropKeyDeniedByPolicy] = "pii-guardrail"
	ev.Properties[dto.PropKeyDeniedPhase] = "request_body"
	ev.Properties[constants.GuardrailHitMetadataKey] = true
	ev.Properties[constants.GuardrailNameMetadataKey] = "pii-guardrail"

	_, line := auditLine(t, ev)

	deniedBy := obj(t, obj(t, line["decision"])["deniedBy"])
	assert.Equal(t, "pii-guardrail", deniedBy["policy"])
	assert.Equal(t, "request_body", deniedBy["phase"])
	assert.Equal(t, map[string]interface{}{"hit": true, "name": "pii-guardrail"}, obj(t, line["guardrail"]))

	errObj := obj(t, line["error"])
	assert.Equal(t, "fault-formatter", errObj["policy"])
	assert.Equal(t, "response_headers", errObj["policyPhase"])
	assert.Equal(t, before.Policy, e.Policy)
	assert.Equal(t, before.PolicyPhase, e.PolicyPhase)
	assert.Same(t, before.Guardrail, e.Guardrail)
	assert.Equal(t, beforeGuardrail, *e.Guardrail)
}

// A non-denial kernel outcome is kept: the error does not turn it into a denial.
func TestFaultReconcile_KernelNonDenialOutcomeIsKept(t *testing.T) {
	ev := faultEvent(&dto.Error{ErrorCode: 500, Policy: "p", PolicyPhase: "request_body", Source: "gateway"})
	ev.Properties[dto.PropKeyTerminalReason] = constants.TerminalReasonPolicyError

	_, line := auditLine(t, ev)

	assert.Equal(t, map[string]interface{}{"terminalReason": constants.TerminalReasonPolicyError}, obj(t, line["decision"]))
}

// (b) The fault chain names a policy that relabelled a failure or declared a fault on a
// response it let through. Neither is a denial, so neither yields deniedBy; a guardrail that
// turned a success into an error still does.
func TestFaultReconcile_RelabelAndDeclaredFaultAreNotDenials(t *testing.T) {
	notDenials := map[string]*dto.Error{
		"backend 500 relabelled to 502": {ErrorCode: 502, OriginalStatus: 500, Source: "gateway",
			Policy: "error-mapper", PolicyPhase: "response_body"},
		"declared fault on a 200": {ErrorCode: 200, Source: "gateway", Policy: "graphql-errors",
			PolicyPhase: "response_body", Type: "graphql"},
		"declared fault with no status": {Source: "gateway", Policy: "p", PolicyPhase: "response_body"},
	}
	for name, e := range notDenials {
		t.Run(name, func(t *testing.T) {
			_, line := auditLine(t, faultEvent(e))
			assert.NotContains(t, line, "decision")
		})
	}
	t.Run("guardrail turning a 200 into a 446", func(t *testing.T) {
		_, line := auditLine(t, faultEvent(&dto.Error{ErrorCode: 446, OriginalStatus: 200, Source: "gateway",
			Policy: "pii-guardrail", PolicyPhase: "response_body", Type: "guardrail"}))
		assert.Equal(t, map[string]interface{}{"policy": "pii-guardrail", "phase": "response_body"},
			obj(t, obj(t, line["decision"])["deniedBy"]))
	})
}
