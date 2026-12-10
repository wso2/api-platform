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
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/faultformat"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
)

// errorFormatRegistry is the shared renderer set. Immutable after construction, so one
// instance serves every request.
var errorFormatRegistry = faultformat.NewRegistry()

// contentTypeHeader is the header the formatter must overwrite when it replaces a body.
const contentTypeHeader = "content-type"

// formatFaultResponse supplies a protocol-appropriate body for a gateway error when no
// policy authored one.
//
// It runs at the end of every rejection path, including the paths where no fault policies are
// configured or the chain failed. That is the point of moving this into the engine: a SOAP
// caller's error has to be a SOAP fault whether or not an operator configured anything, and
// a chain entry could only ever run when a chain existed.
//
// Returns immResp untouched whenever it has nothing to add, which is the common case.
func (ec *PolicyExecutionContext) formatFaultResponse(
	ctx context.Context,
	immResp policy.ImmediateResponse,
) policy.ImmediateResponse {
	if ec.llmSuccessKept(immResp.StatusCode) {
		slog.DebugContext(ctx, "Error formatting skipped",
			"request_id", ec.requestID, "route_key", ec.routeKey, "reason", "success status on an LLM route")
		return immResp
	}
	decision := faultformat.ShouldFormat(errorFormatRegistry,
		ec.faultFormatInput(ec.errorFor(immResp.Fault), immResp.StatusCode,
			immResp.Fault != nil && !ec.isEngineFailure()))
	if !decision.Format {
		slog.DebugContext(ctx, "Error formatting skipped",
			"request_id", ec.requestID, "route_key", ec.routeKey, "reason", decision.Reason)
		return immResp
	}

	slog.DebugContext(ctx, "Error body formatted",
		"request_id", ec.requestID, "route_key", ec.routeKey,
		"reason", decision.Reason, "status", immResp.StatusCode)

	immResp.Body = decision.Body
	if immResp.Headers == nil {
		immResp.Headers = make(map[string]string, 1)
	}
	// Overwrite rather than add: the existing value describes the body being replaced. Remove
	// every casing, since Envoy lowercases header names and would receive two.
	for name := range immResp.Headers {
		if strings.EqualFold(name, contentTypeHeader) {
			delete(immResp.Headers, name)
		}
	}
	immResp.Headers[contentTypeHeader] = decision.ContentType
	return immResp
}

// faultFormatInput fills the seven fields every execution-context ShouldFormat call shares,
// leaving the caller only the two that actually vary: which description to render, and the
// status it belongs to.
//
// Three call sites built this literal identically apart from those two, which is a drift
// risk rather than mere repetition: a field added to faultformat.Input would have to be
// filled in three places, and a formatter that saw it on two of them would behave
// differently depending on which phase produced the failure.
//
// The server-level caller (formatSterileFault) deliberately does NOT use this: it has no
// execution context to read, which is the whole reason it exists separately.
//
// policyDescribed is the third varying input: whether a policy, rather than the engine,
// described the failure — see faultformat.Input.PolicyDescribed.
func (ec *PolicyExecutionContext) faultFormatInput(
	declared policy.FaultDetails,
	status int,
	policyDescribed bool,
) faultformat.Input {
	return faultformat.Input{
		FormatterEnabled: ec.errorFormatterEnabled(),
		BodyAuthored:     ec.faultBodyAuthored,
		Err:              declared,
		PolicyDescribed:  policyDescribed,
		Status:           status,
		ErrorID:          ec.engineErrorID,
		APIKind:          ec.apiKind(),
		Transport:        ec.resolvedTransport(),
		RouteFormat:      ec.errorFormat,
		ContentType:      ec.requestHeader(headerContentType),
		Accept:           ec.requestHeader(headerAccept),
		RequestMethod:    ec.requestMethod(),
	}
}

// encodedBody reports whether headers declare a content encoding other than identity, under any
// casing of the header name.
func encodedBody(headers map[string]string) bool {
	for name, value := range headers {
		if !strings.EqualFold(name, "content-encoding") {
			continue
		}
		if v := strings.TrimSpace(value); v != "" && !strings.EqualFold(v, "identity") {
			return true
		}
	}
	return false
}

// actionEncoded reports whether a response action declares a content encoding for its body.
func actionEncoded(action policy.ResponseAction) bool {
	switch a := action.(type) {
	case policy.ImmediateResponse:
		return encodedBody(a.Headers)
	case policy.DownstreamResponseModifications:
		if encodedBody(a.HeadersToSet) {
			return true
		}
		for name, values := range a.HeadersToAppend {
			for _, v := range values {
				if encodedBody(map[string]string{name: v}) {
					return true
				}
			}
		}
	}
	return false
}

// actionBody returns the body a response action carries, or nil.
func actionBody(action policy.ResponseAction) []byte {
	switch a := action.(type) {
	case policy.ImmediateResponse:
		return a.Body
	case policy.DownstreamResponseModifications:
		return a.Body
	default:
		return nil
	}
}

// errorFor resolves what to render, preferring the error carried by the action being handled.
//
// The action in hand is the most direct source: it is the very response being formatted. The
// recorded copy (errorResponseForFormatting) is the fallback, for the paths that reach here
// without an action carrying one — the body phase, and a router failure where no policy
// produced an action at all.
func (ec *PolicyExecutionContext) errorFor(declared *policy.FaultDetails) policy.FaultDetails {
	if declared == nil {
		return ec.errorResponseForFormatting()
	}
	out := *declared
	// Policy is gateway-owned, so the chain's attribution overwrites whatever the policy
	// claimed — the same rule attributedFault applies.
	out.Policy = ec.faultPolicyName
	return out
}

// errorResponseForFormatting returns what to render.
//
// A zero value is normal and deliberate. Most errors reaching here today carry no
// FaultDetails at all: the router produced them, or the producing policy still puts its
// message in the body rather than in the error object. Rendering a sparse error still
// produces a valid document with a usable fallback message, which for an MCP or SOAP caller
// beats a body they cannot parse — so absence is not a reason to skip.
func (ec *PolicyExecutionContext) errorResponseForFormatting() policy.FaultDetails {
	// Delegates rather than repeating the resolution. Two copies of this existed briefly and
	// immediately diverged: router-failure descriptions were taught to one of them, so fault
	// policies received them and the formatter did not — which is exactly the split this
	// function's caller cannot detect.
	if err := ec.attributedFault(); err != nil {
		return *err
	}
	return policy.FaultDetails{Policy: ec.faultPolicyName}
}

// errorFormatterEnabled reports whether the operator enabled error-body synthesis for this
// route's API kind.
//
// False when the server was built without the option, and false for a request that matched
// no route — an unknown route has no kind, so no configuration could have named it, and the
// reply Envoy already wrote stands.
// isEngineFailure reports that the failure being handled is the engine's own — set by
// engineError before the fault flow runs, so its description is the engine's, not a policy's.
func (ec *PolicyExecutionContext) isEngineFailure() bool {
	return ec.engineErrorID != ""
}

func (ec *PolicyExecutionContext) errorFormatterEnabled() bool {
	if ec.server == nil {
		return false
	}
	return ec.server.errorFormatterKinds.Enabled(ec.apiKind())
}

// apiKind reads the API kind, tolerating a context that has none (an unmatched request).
func (ec *PolicyExecutionContext) apiKind() policy.APIKind {
	if ec.sharedCtx == nil {
		return ""
	}
	return ec.sharedCtx.APIKind
}

// resolvedTransport returns the wire protocol an Agent route serves, or "" for every other
// kind and for a request that failed before its operation resolved.
//
// Read from the resolution attributes rather than the route config because that is where the
// resolver publishes it, and it is the same value the A2A policies and the analytics event
// see — one source, so an error body cannot describe a different transport than the event
// recording it.
func (ec *PolicyExecutionContext) resolvedTransport() string {
	if ec.sharedCtx == nil {
		return ""
	}
	return ec.sharedCtx.ResolutionAttributes.Get(resolver.AttrA2ATransport)
}

// requestMethod returns the request's method, or "" when the context has none.
func (ec *PolicyExecutionContext) requestMethod() string {
	if ec.requestHeaderCtx == nil {
		return ""
	}
	return ec.requestHeaderCtx.Method
}

// requestHeader returns the first value of a request header, or "" when absent.
func (ec *PolicyExecutionContext) requestHeader(name string) string {
	if ec.requestHeaderCtx == nil {
		return ""
	}
	values := ec.requestHeaderCtx.Headers.Get(name)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// Request headers the shape decision reads.
const (
	headerContentType = "content-type"
	headerAccept      = "accept"
)

// ─── Error bodies on routes with no response-body policy ─────────────────────

// needsErrorBodyForFormatting reports whether to buffer this response's body for the formatter
// on an LLM route whose policies do not read it, so a router error such as a 503 can be
// replaced. Decided per response, so successful responses are never buffered. Only unencoded,
// router-produced errors qualify; backend errors pass through anyway. False whenever
// needsResponseBody already buffers the response.
func (ec *PolicyExecutionContext) needsErrorBodyForFormatting() bool {
	if !ec.llmOpenAIErrors() || ec.policyChain == nil || ec.needsResponseBody() {
		return false
	}
	if ec.responseHeaderCtx == nil || ec.responseHeaderCtx.ResponseStatus < faultMinStatus {
		return false
	}
	if ec.responseHasNoBody() || ec.responseContentEncoding != "" || ec.responseEncodingUnsupported {
		return false
	}
	switch classifyFaultSource(originUpstream, ec.responseCodeDetails) {
	case sourceRouter, sourceNoRoute:
		return true
	default:
		return false
	}
}

// llmOpenAIErrors reports whether the option is on and the route serves an LLM API kind.
//
// False on a route that names its own error format (a model endpoint's error_format): that
// route's format and its rules for policy and backend bodies govern instead.
func (ec *PolicyExecutionContext) llmOpenAIErrors() bool {
	return ec.server != nil && ec.server.llmOpenAIErrors &&
		slices.Contains(faultformat.OpenAIErrorKinds(), ec.apiKind()) &&
		!faultformat.IsRouteFormat(ec.errorFormat)
}

// llmSuccessKept reports whether an LLM route keeps a response whose status is not an
// error, though a policy described a fault on it. It applies whether the route is formatted
// by the OpenAI default or names its own error format.
//
// The status cannot be made an error here, so an error body would reach the client as a
// successful response it cannot read. A translator that ends a buffered provider stream with
// an exception is the usual case: its body already carries the provider's error as an SSE
// event, and the fault it declares is for the fault entries and analytics, which still run.
func (ec *PolicyExecutionContext) llmSuccessKept(status int) bool {
	if status <= 0 || status >= http.StatusBadRequest {
		return false
	}
	return ec.llmOpenAIErrors() ||
		(faultformat.IsRouteFormat(ec.errorFormat) && slices.Contains(faultformat.OpenAIErrorKinds(), ec.apiKind()))
}

// openAIPolicyBodyFault is faultformat.OpenAIPolicyBodyFault, always false off an OpenAI route.
func (ec *PolicyExecutionContext) openAIPolicyBodyFault(body []byte) (policy.FaultDetails, bool) {
	if !ec.llmOpenAIErrors() {
		return policy.FaultDetails{}, false
	}
	return faultformat.OpenAIPolicyBodyFault(body)
}

// ─── Sterile engine failures ─────────────────────────────────────────────────
//
// Two failures reach the client before any policy chain is bound, so neither has a
// PolicyExecutionContext: a route the engine holds no chain for, and a resolver that could
// not turn the request into an operation.
//
// They are still formattable, since formatting needs only the API kind and the request's own
// shape signals. It is the fault POLICIES that cannot run here, having no chain to be
// selected from.

// requestShapeSignals is everything shape negotiation needs about a request the engine never
// built a policy context for.
//
// A separate type rather than four loose parameters because all four travel together, and
// three of the four are easy to pass in the wrong order as bare strings.
type requestShapeSignals struct {
	APIKind     policy.APIKind
	Method      string
	ContentType string
	Accept      string
	// Transport is the Agent route's wire protocol. See faultformat.Request.Transport.
	Transport string
	// RouteFormat is the error shape the route opted into. See faultformat.Request.RouteFormat.
	RouteFormat string
}

// shapeSignalsFromHeaders reads the shape signals straight off the ext_proc request-headers
// message.
//
// Used on the paths with no execution context. Header names arrive lower-cased from Envoy
// (HTTP/2 requires it, and Envoy normalizes HTTP/1 to match), and are compared case-
// insensitively anyway so a test constructing a message by hand cannot silently miss.
func shapeSignalsFromHeaders(kind policy.APIKind, routeFormat string, headers *extprocv3.HttpHeaders) requestShapeSignals {
	sig := requestShapeSignals{APIKind: kind, RouteFormat: routeFormat}
	if headers == nil || headers.Headers == nil {
		return sig
	}
	for _, h := range headers.Headers.GetHeaders() {
		value := string(h.RawValue)
		if value == "" {
			value = h.Value
		}
		switch strings.ToLower(h.Key) {
		case ":method":
			// Upper-cased at extraction, per GO-AUTH-006, so the HEAD check cannot miss.
			sig.Method = strings.ToUpper(value)
		case headerContentType:
			sig.ContentType = value
		case headerAccept:
			sig.Accept = value
		}
	}
	return sig
}

// formatSterileError renders an engine failure in the caller's protocol, returning the body
// and content type to send.
//
// Returns the sterile body and content type UNCHANGED when the operator has not enabled this
// API kind, when the request was a HEAD, or when the shape has no renderer — every "leave it
// alone" answer ShouldFormat can give. The caller does not need to distinguish them; the
// reason is logged.
func (s *ExternalProcessorServer) formatSterileError(
	ctx context.Context,
	sig requestShapeSignals,
	err policy.FaultDetails,
	status int,
	errorID string,
	body []byte,
	contentType string,
) ([]byte, string) {
	decision := faultformat.ShouldFormat(errorFormatRegistry, faultformat.Input{
		FormatterEnabled: s.errorFormatterKinds.Enabled(sig.APIKind),
		// Nothing can have authored a body here: no policy chain ran. The sterile body is
		// the engine's own, and the engine is not an author — same rule as its 500s.
		BodyAuthored: false,
		// Nor can a policy have described it, so this leaves the sterile body as released
		// gateways sent it, except in the OpenAI shape, which renders it anyway. Kept as an
		// explicit field so the rule is visible here.
		PolicyDescribed: false,
		Err:             err,
		Status:          status,
		ErrorID:         errorID,
		APIKind:         sig.APIKind,
		Transport:       sig.Transport,
		RouteFormat:     sig.RouteFormat,
		ContentType:     sig.ContentType,
		Accept:          sig.Accept,
		RequestMethod:   sig.Method,
	})
	if !decision.Format {
		slog.DebugContext(ctx, "Sterile error left unformatted",
			"error_id", errorID, "api_kind", string(sig.APIKind),
			"status", status, "reason", decision.Reason)
		return body, contentType
	}

	slog.DebugContext(ctx, "Sterile error formatted",
		"error_id", errorID, "api_kind", string(sig.APIKind),
		"status", status, "reason", decision.Reason)
	return decision.Body, decision.ContentType
}

// formatEngineRejection shapes the body of a request or response the engine rejected itself for
// the caller's protocol, as formatSterileError does for the engine's other errors. The message
// stays the generic clientError, and the correlation id is kept.
func (ec *PolicyExecutionContext) formatEngineRejection(
	ctx context.Context, status int, errorID, clientError string, body []byte,
) ([]byte, string) {
	if ec.server == nil {
		return body, "application/json"
	}
	return ec.server.formatSterileError(ctx, ec.shapeSignals(), policy.FaultDetails{Message: clientError},
		status, errorID, body, "application/json")
}

// shapeSignals reads the shape signals off an execution context.
//
// The counterpart to shapeSignalsFromHeaders, for a failure raised once a context exists —
// a resolver that deferred to the request-body phase and then denied.
func (ec *PolicyExecutionContext) shapeSignals() requestShapeSignals {
	return requestShapeSignals{
		APIKind:     ec.apiKind(),
		Method:      ec.requestMethod(),
		ContentType: ec.requestHeader(headerContentType),
		Accept:      ec.requestHeader(headerAccept),
		Transport:   ec.resolvedTransport(),
		RouteFormat: ec.errorFormat,
	}
}
