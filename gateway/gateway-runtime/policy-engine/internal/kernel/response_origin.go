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
	"net/http"
	"strings"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/common/responseorigin"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// Who decided the status the client received, for the router's access log.
//
// Envoy's own account (response_code_details) is empty for a response the engine sends, and
// "via_upstream" for a backend response whose status a policy rewrote. So the engine reports it, in
// dynamic metadata that the default access-log format prefers over Envoy's account. It is not set as
// the ImmediateResponse's details as well: that would change the lines of an operator whose own
// format logs Envoy's account, and what analytics reports about the upstream.
//
// A response is stamped where it is built: a policy's own reply in buildPolicyReply, a backend
// response in the translator that applies the policies' changes to it, and an engine error in
// setGenerated or, when there is no execution context, by the code that builds it. An ordinary
// response is not stamped.
//
// This only describes the response. It changes nothing about how a failure is handled, and it is
// separate from the fault flow's own attribution, which analytics reports.

// The labels a response is stamped with. Each is followed by a name in braces.
const (
	// labelPolicyResponse is for a status a policy decided, whatever it is. The name is the policy's.
	labelPolicyResponse = "policy_response"
	// labelGatewayError is for a request the engine refused, or an engine failure. The name is one of
	// the constants.TerminalReason* values, so nothing from the request or an error reaches the log.
	labelGatewayError = "gateway_error"
	// faultMark follows the policy's name, inside the braces, when that policy declared a failure and
	// the client still receives a status below 400.
	faultMark = "|fault"
)

// policyPhaseResponseBodyStream is the phase of a policy that cut a streamed response. The SDK has
// no constant for it because a fault policy is told about a cut through ResponseCommitted instead.
const policyPhaseResponseBodyStream = "response_body_stream"

// responseOrigin says who decided a response's status.
type responseOrigin struct {
	detail string // the label
	policy string // empty for the engine's own errors
	phase  string
	// originalStatus is the status the backend or the router sent, 0 when there was no response.
	originalStatus int
}

// policyOrigin describes a response a policy decided. The label does not say whether that was a
// failure, because the status beside it in the log does. The exception is a failure the policy
// declared that the client still receives with a status below 400: the status hides it, so the
// label marks it. sentStatus is the status the client receives, after the fault policies.
func policyOrigin(name, phase string, declaredFault bool, sentStatus, originalStatus int) responseOrigin {
	labelled := name
	if declaredFault && sentStatus < faultMinStatus {
		labelled += faultMark
	}
	return responseOrigin{
		detail:         responseLabel(labelPolicyResponse, labelled),
		policy:         name,
		phase:          phase,
		originalStatus: originalStatus,
	}
}

// gatewayErrorOrigin describes a response the engine itself produced.
func gatewayErrorOrigin(reason string, originalStatus int) responseOrigin {
	return responseOrigin{
		detail:         responseLabel(labelGatewayError, reason),
		originalStatus: originalStatus,
	}
}

// responseLabel renders label{name}. Whitespace becomes "_", as in Envoy's own details, so that the
// label stays one field of a text access-log line.
func responseLabel(label, name string) string {
	return label + "{" + strings.Join(strings.Fields(name), "_") + "}"
}

// stamp writes the origin into resp's dynamic metadata. It must follow buildDynamicMetadata, which
// replaces the metadata.
func (o responseOrigin) stamp(resp *extprocv3.ProcessingResponse) {
	fields := map[string]*structpb.Value{responseorigin.FieldDetail: structpb.NewStringValue(o.detail)}
	if o.policy != "" {
		fields[responseorigin.FieldPolicy] = structpb.NewStringValue(o.policy)
		fields[responseorigin.FieldPolicyPhase] = structpb.NewStringValue(o.phase)
	}
	if o.originalStatus != 0 {
		fields[responseorigin.FieldOriginalStatus] = structpb.NewNumberValue(float64(o.originalStatus))
	}

	if resp.DynamicMetadata == nil {
		resp.DynamicMetadata = &structpb.Struct{}
	}
	namespace := childStruct(resp.DynamicMetadata, constants.ExtProcFilterName)
	namespace.Fields[responseorigin.MetadataKey] = structpb.NewStructValue(&structpb.Struct{Fields: fields})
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

// originalResponseStatus is the status the backend or the router sent, 0 in the request phases.
// Read from the header context, which no policy or fault entry writes a status to.
func (ec *PolicyExecutionContext) originalResponseStatus() int {
	if ec.responseHeaderCtx == nil {
		return 0
	}
	return ec.responseHeaderCtx.ResponseStatus
}

// receivedStatus is the status the client receives for a policy's own reply. Envoy answers a gRPC
// request with a 200 and puts the error in grpc-status. The condition is Envoy's own, on the content
// type that the client sent.
func (ec *PolicyExecutionContext) receivedStatus(reply policy.ImmediateResponse) int {
	if contentType := ec.downstreamHeaders.Get("content-type"); len(contentType) > 0 &&
		(contentType[0] == "application/grpc" || strings.HasPrefix(contentType[0], "application/grpc+")) {
		return http.StatusOK
	}
	return reply.StatusCode
}

// stampStatusDecision stamps a backend response whose status a policy decided, and leaves any other
// alone. results are the ones resp was built from.
//
// The policy named is the last response policy that set a status or declared a failure; setting the
// status it already had counts. A policy that changed only headers or the body did not decide the
// status. The fault policies run only once something has failed, so one is named only when no
// response policy is; otherwise a formatter would hide the guardrail whose rejection it reshaped.
func (ec *PolicyExecutionContext) stampStatusDecision(
	resp *extprocv3.ProcessingResponse,
	results []executor.ResponsePolicyResult,
) {
	original := ec.originalResponseStatus()
	sent := original // the translators send the last status set, a fault policy's included
	var decider *executor.ResponsePolicyResult
	declaredFault := false
	for i := range results {
		r := &results[i]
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
		if r.FaultPolicy && decider != nil && !decider.FaultPolicy {
			continue
		}
		decider, declaredFault = r, mods.IsFault
	}
	if decider == nil {
		return
	}
	policyOrigin(decider.PolicyName, policy.PolicyPhaseResponseBody, declaredFault, sent, original).stamp(resp)
}

// stampStreamCut stamps the chunk with which a policy ended a streamed response as a failure. The
// status went out with the headers, unchanged.
func (ec *PolicyExecutionContext) stampStreamCut(resp *extprocv3.ProcessingResponse, policyName string) {
	status := ec.originalResponseStatus()
	policyOrigin(policyName, policyPhaseResponseBodyStream, true, status, status).stamp(resp)
}
