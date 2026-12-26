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
	"strings"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/tracing"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Who decided the status the client received, for the router's access log.
//
// Envoy's own account (response_code_details) is empty for a response the engine sends, and
// "via_upstream" for a backend response whose status a policy rewrote. So the engine reports it:
// as the ImmediateResponse's details, and as dynamic metadata, which also covers the rewrites and
// the cut streams that details cannot. The default access-log format prefers the metadata.
//
// This only describes the response. It changes nothing about how a failure is handled, and it is
// separate from the fault flow's own attribution, which analytics reports.

// policyPhaseResponseBodyStream is the phase of a policy that cut a streamed response. The SDK has
// no constant for it because a fault policy is told about a cut through ResponseCommitted instead.
const policyPhaseResponseBodyStream = "response_body_stream"

// Fields of the constants.ResponseOriginKey metadata. The controller's default access-log format
// reads them by name.
const (
	originFieldDetail         = "detail"
	originFieldPolicy         = "policy"
	originFieldPolicyPhase    = "policyPhase"
	originFieldOriginalStatus = "originalStatus"
)

// responseOrigin says who decided a response's status.
type responseOrigin struct {
	// detail is the label: constants.ResponseLabelPolicyResponse with the policy's name in braces,
	// or constants.ResponseLabelGatewayError with the engine's reason.
	detail string
	policy string
	phase  string
	// originalStatus is the status the backend or the router sent, 0 when there was no response.
	originalStatus int
}

// policyOrigin describes a response a policy decided. The label does not say whether that was a
// failure, because the status beside it in the log does. The exception is a failure the policy
// declared that the client still receives with a status below 400: the status hides it, so the
// label marks it. sentStatus is the status the client receives, after the fault policies.
func policyOrigin(name, phase string, declaredFault bool, sentStatus, originalStatus int) *responseOrigin {
	labelled := name
	if declaredFault && sentStatus < faultMinStatus {
		labelled += constants.ResponseLabelFaultMark
	}
	return &responseOrigin{
		detail:         responseLabel(constants.ResponseLabelPolicyResponse, labelled),
		policy:         name,
		phase:          phase,
		originalStatus: originalStatus,
	}
}

// gatewayErrorOrigin describes a response the engine itself produced. The reason is one of the
// constants.TerminalReason* values, so nothing from the request or an error reaches the log.
func gatewayErrorOrigin(outcome tracing.HTTPOutcome, originalStatus int) *responseOrigin {
	return &responseOrigin{
		detail:         responseLabel(constants.ResponseLabelGatewayError, outcome.Reason),
		originalStatus: originalStatus,
	}
}

// responseLabel renders label{of}. Whitespace becomes "_", as Envoy does with details, so the
// label stays one field of a text access-log line.
func responseLabel(label, of string) string {
	return label + "{" + strings.Join(strings.Fields(of), "_") + "}"
}

// stamp writes the origin onto an outgoing ext_proc response.
func (o *responseOrigin) stamp(resp *extprocv3.ProcessingResponse) {
	if imm := resp.GetImmediateResponse(); imm != nil {
		imm.Details = o.detail
	}

	fields := map[string]*structpb.Value{originFieldDetail: structpb.NewStringValue(o.detail)}
	if o.policy != "" {
		fields[originFieldPolicy] = structpb.NewStringValue(o.policy)
		fields[originFieldPolicyPhase] = structpb.NewStringValue(o.phase)
	}
	if o.originalStatus != 0 {
		fields[originFieldOriginalStatus] = structpb.NewNumberValue(float64(o.originalStatus))
	}

	if resp.DynamicMetadata == nil {
		resp.DynamicMetadata = &structpb.Struct{}
	}
	namespace := childStruct(resp.DynamicMetadata, constants.ExtProcFilterName)
	namespace.Fields[constants.ResponseOriginKey] = structpb.NewStructValue(&structpb.Struct{Fields: fields})
}

// childStruct returns the struct held at key, creating it when absent.
func childStruct(parent *structpb.Struct, key string) *structpb.Struct {
	if parent.Fields == nil {
		parent.Fields = make(map[string]*structpb.Value, 1)
	}
	child := parent.Fields[key].GetStructValue()
	if child == nil {
		child = &structpb.Struct{}
		parent.Fields[key] = structpb.NewStructValue(child)
	}
	if child.Fields == nil {
		child.Fields = make(map[string]*structpb.Value, 1)
	}
	return child
}

// stampResponseOrigin is called once for every response of an execution context, just before it is
// sent. An ordinary response has no origin and costs two comparisons.
func (ec *PolicyExecutionContext) stampResponseOrigin(resp *extprocv3.ProcessingResponse) {
	// Matched by pointer, as resolveTerminalOutcome does. An engine error wins over an origin
	// noted earlier in the same phase, because it replaced that response.
	if ec.generated.resp != nil && ec.generated.resp == resp {
		gatewayErrorOrigin(ec.generated.outcome, ec.originalResponseStatus()).stamp(resp)
		ec.origin = nil
		return
	}
	if ec.origin != nil {
		ec.origin.stamp(resp)
		ec.origin = nil
	}
}

// originalResponseStatus is the status the backend or the router sent, 0 in the request phases.
// Read from the header context, which no policy or fault entry writes a status to.
func (ec *PolicyExecutionContext) originalResponseStatus() int {
	if ec.responseHeaderCtx == nil {
		return 0
	}
	return ec.responseHeaderCtx.ResponseStatus
}

// noteImmediateResponse records the policy that ended the exchange with its own response. resp is
// the response being sent: the fault policies can have changed its status, but they leave IsFault
// as the policy set it.
func (ec *PolicyExecutionContext) noteImmediateResponse(resp policy.ImmediateResponse, name, phase string) {
	ec.origin = policyOrigin(name, phase, resp.IsFault, resp.StatusCode, ec.originalResponseStatus())
}

// noteStatusDecision records the policy that decided the status of a backend response, if one did.
//
// That is the last response policy that set a status or declared a failure; setting the status it
// already had counts. A policy that changed only headers or the body did not decide the status. The
// fault policies run only once something has failed, so one is named only when no response policy
// is; otherwise a formatter would hide the guardrail whose rejection it reshaped. They are the
// results from index responsePolicies on, where handleFault appends them.
func (ec *PolicyExecutionContext) noteStatusDecision(result *executor.ResponseExecutionResult, responsePolicies int) {
	if result.ShortCircuited {
		return // noteImmediateResponse covers it
	}
	original := ec.originalResponseStatus()
	sent := original // the translator sends the last status set, a fault policy's included
	named, declaredFault := -1, false
	for i := range result.Results {
		r := &result.Results[i]
		if r.Skipped || r.Error != nil {
			continue
		}
		mods, ok := r.Action.(policy.DownstreamResponseModifications)
		if !ok || (mods.StatusCode == nil && !mods.IsFault) {
			continue
		}
		if mods.StatusCode != nil {
			sent = *mods.StatusCode
		}
		if faultPolicy := i >= responsePolicies; faultPolicy && named >= 0 && named < responsePolicies {
			continue
		}
		named, declaredFault = i, mods.IsFault
	}
	if named < 0 {
		return
	}
	ec.origin = policyOrigin(result.Results[named].PolicyName, policy.PolicyPhaseResponseBody, declaredFault, sent, original)
}

// noteStreamCut records the policy that ended a streamed response as a failure. The chain stops at
// that policy, so its result is the last one. The status went out with the headers, unchanged.
func (ec *PolicyExecutionContext) noteStreamCut(result *executor.StreamingResponseExecutionResult) {
	status := ec.originalResponseStatus()
	ec.origin = policyOrigin(lastOf(result.Results).PolicyName, policyPhaseResponseBodyStream, true, status, status)
}

// lastOf returns the last element, or the zero value of an empty slice. A chain that stops early
// appends the result of the policy that stopped it and runs nothing after, so the last result of a
// short-circuited chain is always that policy's.
func lastOf[T any](results []T) T {
	var last T
	if n := len(results); n > 0 {
		last = results[n-1]
	}
	return last
}
