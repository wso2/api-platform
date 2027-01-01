/*
 * Copyright (c) 2025-2026, Choreo Labs LLC. (https://choreolabs.com).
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
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	extprocconfigv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/tracing"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
	"google.golang.org/protobuf/types/known/structpb"
)

// maxStreamAccumulatorSize caps the amount of data accumulated before forcing
// a flush, preventing unbounded memory growth from large streaming bodies.
const maxStreamAccumulatorSize = 10 * 1024 * 1024 // 10 MB

// processingPhase identifies the ext_proc phase in which getModeOverride is called.
type processingPhase int

const (
	phaseRequestHeaders processingPhase = iota
	phaseRequestBody
	phaseResponseHeaders
	phaseResponseBody
)

// String names the phase for logs, using the SDK's PolicyPhase constants so a log line and a
// fault policy spell the phase the same way. Reached via slog's Stringer handling; the fault
// path takes the constants directly.
func (p processingPhase) String() string {
	switch p {
	case phaseRequestHeaders:
		return policy.PolicyPhaseRequestHeaders
	case phaseRequestBody:
		return policy.PolicyPhaseRequestBody
	case phaseResponseHeaders:
		return policy.PolicyPhaseResponseHeaders
	case phaseResponseBody:
		return policy.PolicyPhaseResponseBody
	default:
		return "unknown"
	}
}

// PolicyExecutionContext manages the lifecycle of a single request through the policy chain.
// This context is created when a request arrives and lives until the response is completed.
// It encapsulates all state needed for processing both request and response phases.
type PolicyExecutionContext struct {
	// Per-phase contexts — built lazily as each phase is processed.
	requestHeaderCtx  *policy.RequestHeaderContext
	requestBodyCtx    *policy.RequestContext
	responseHeaderCtx *policy.ResponseHeaderContext
	responseBodyCtx   *policy.ResponseContext

	// Shared context that spans the entire request/response lifecycle.
	// Pointed to by each per-phase context's SharedContext field.
	sharedCtx *policy.SharedContext

	// downstreamHeaders is a snapshot of the client request headers, captured at
	// buildRequestContexts before any policy mutation.
	// Exposed to policies via Request*Context.Downstream and, on the response
	// path, via Response*Context.Downstream.
	downstreamHeaders *policy.Headers

	// Policy chain for this request
	policyChain *registry.PolicyChain

	// Route key (metadata key) for this request
	routeKey string

	// Request ID for correlation
	requestID string

	// correlationToken keys this stream's correlation-store entry. It is unique
	// per ext_proc stream (see newCorrelationToken) rather than the request id,
	// which a client can supply and repeat. Empty until the store accepts the
	// stream's first captured field; once set, later fields only update that entry
	// (correlation.Store.Update), so a phase that runs after the ALS handler took
	// the entry cannot leave an orphan behind.
	correlationToken string

	// responseFinished is set once this stream has seen the end of the response:
	// the gateway answered with an immediate response, or Envoy sent the last
	// response headers/body message (end_of_stream) or the response trailers. Only
	// then is the correlation entry completed (see completeCorrelationEntry). The
	// stream can close earlier -- when response body processing is skipped, Envoy
	// ends it after the response headers while the body is still streaming to the
	// client -- and that must not start the entry's TTL.
	responseFinished bool

	// correlationTokenSent is set once a response carrying the correlation token
	// reached Envoy. A stream that ends with a token Envoy never received has an
	// entry no access-log entry can point to, so its entry is discarded.
	correlationTokenSent bool

	// encodedFields caches the analytics_data encoding of captured fields that stay
	// in metadata, so an unchanged value re-sent by a later phase is not encoded
	// again (see encodeAnalyticsValue).
	encodedFields map[string]encodedField

	// storedFields records the value of each field the store accepted, so a phase
	// that re-sends an unchanged value (response phases re-send the request-phase
	// analytics) does not merge it again.
	storedFields map[string]any

	// clientPath is the request's :path as the client sent it, before any policy
	// rewrites it; routedPath is the :path after the latest policy rewrite (empty
	// when none). Envoy's access-log filter matches collector.ignore_path_prefixes
	// against x-envoy-original-path, which the router sets from the path after
	// ext_proc, so either can make Envoy skip the access-log entry.
	clientPath string
	routedPath string

	// pathIgnored caches whether clientPath or routedPath is under
	// collector.ignore_path_prefixes; pathIgnoredKnown is false until it is computed
	// and again whenever routedPath changes.
	pathIgnored      bool
	pathIgnoredKnown bool

	// Analytics metadata to be shared across request and response phases.
	// Used internally to propagate analytics data between phases without
	// contaminating the policy-visible metadata map.
	analyticsMetadata map[string]interface{}

	// Dynamic metadata to be shared across request and response phases
	dynamicMetadata map[string]map[string]interface{}

	// Default upstream cluster for dynamic cluster routing.
	// Set from route metadata when the route uses cluster_header routing.
	defaultUpstreamCluster string

	// defaultBackend names the global Backend the route's own upstream refers to (an API whose
	// upstream.main or upstream.sandbox ref names a Backend rather than one of its upstream
	// definitions). A request no policy redirects goes to that Backend, resolved per request as
	// a policy's fixed target is. Empty for every other route.
	defaultBackend string

	// defaultBackendPin is the cluster of the defaultBackend revision this request was bound
	// to: the revision policies saw as the default upstream. Routing to the default Backend
	// holds the request to it, as a policy's check pins a Backend it chose; empty when the
	// Backend didn't exist at binding, which no revision matches, so the request fails closed
	// rather than following one created later.
	defaultBackendPin string

	// Upstream base path for the main upstream (e.g., /anything)
	upstreamBasePath string

	// API context path (e.g., /weather/v1.0).
	// Used for computing path transformations when UpstreamName changes the upstream.
	apiContext string

	// Maps upstream definition names to their URL paths.
	// Used when UpstreamName is set to compute the correct path transformation.
	upstreamDefinitionPaths map[string]string

	// upstreamDefinitionURLs maps upstream definition names to their URLs, on a route that
	// shows its policies the upstream they redirect to. See withUpstreamRedirectHook.
	upstreamDefinitionURLs map[string]string

	// routing is the routing directive the header phase settled on: the API's upstream
	// definition or the Backend the request goes to, with the Backend's revision pin. The body
	// phase starts from it. It lives here rather than in dynamic metadata, which policies can
	// write, so a policy can't steer the body phase to a Backend by writing metadata.
	routing upstreamRedirectDirective

	// defaultUpstream is this route's own compiled-in upstream (cluster name, URL, base
	// path) — whichever slot it belongs to. Always present; surfaced to policies via the
	// "current_upstream" dynamic metadata object when no dynamic override is in effect.
	defaultUpstream *policyenginev1.UpstreamInfo

	// requestContentEncoding stores the Content-Encoding of the incoming request (e.g. "gzip", "br").
	// The body is decompressed before being passed to policies, and re-compressed using this value
	// before being forwarded to the upstream.
	requestContentEncoding string

	// responseContentEncoding stores the Content-Encoding of the upstream response (e.g. "gzip", "br").
	// The body is decompressed before being passed to policies, and re-compressed using this value
	// before being sent back to the downstream client.
	responseContentEncoding string

	// requestHeadersEndOfStream / responseHeadersEndOfStream record Envoy's
	// EndOfStream flag from the request/response headers message. This is the
	// authoritative framing signal for "does a body follow": Envoy sets it from
	// what is actually on the wire, whereas method/status/Content-Length are only
	// what the peer *should* have sent. A GET carrying a body (RFC 9110 permits it
	// syntactically) arrives with EndOfStream=false and Envoy does deliver a body
	// phase for it — inferring "bodyless" from the method alone would skip the
	// encoding guard and hand those bytes to policies unchecked.
	requestHeadersEndOfStream  bool
	responseHeadersEndOfStream bool

	// requestEncodingUnsupported / responseEncodingUnsupported are set when a
	// non-identity Content-Encoding arrives that the kernel can neither decompress
	// nor re-compress. When the policy chain requires that body, the message is
	// rejected at the header phase rather than forwarded: passing it through would
	// let an unreadable encoding silently skip every body policy — on the request
	// side that is a caller-chosen header disabling guardrails and content
	// moderation, and on the response side it is a masking/redaction policy that
	// never runs on data already on its way to the client.
	requestEncodingUnsupported  bool
	responseEncodingUnsupported bool

	// isStreamingRequest is set when SupportsRequestStreaming is true and the client
	// sends a streaming body — the request body will be processed chunk-by-chunk.
	isStreamingRequest       bool
	requestStreamAccumulator []byte
	requestStreamContext     *policy.RequestStreamContext
	// requestChunkIndex numbers the chunks handed to the policy chain. Policies
	// that stitch chunks together use it to tell a new chunk from a redelivery,
	// so it must advance on every delivery.
	requestChunkIndex uint64
	// requestStreamDecomp performs per-chunk decompression for compressed streaming
	// request bodies. Nil when the request is not Content-Encoded.
	requestStreamDecomp *streamDecompressor
	// requestDeflatePending holds the leading compressed bytes of a "deflate"
	// request body until enough have arrived to tell the two wire variants apart
	// (see deflateVariantProbeBytes). Always empty once requestStreamDecomp exists.
	requestDeflatePending []byte
	// requestStreamComp re-compresses streaming request chunks into a SINGLE
	// compressed stream for the whole request, for the same reason
	// responseStreamComp does downstream: one writer per chunk would emit N
	// independent members and the upstream would read only the first.
	requestStreamComp *streamCompressor

	// isStreamingResponse is set to true during response headers processing when
	// streaming indicators are detected AND the policy chain supports streaming.
	isStreamingResponse   bool
	streamAccumulator     []byte
	responseStreamContext *policy.ResponseStreamContext
	// responseChunkIndex numbers the chunks handed to the policy chain. See
	// requestChunkIndex.
	responseChunkIndex uint64
	// responseStreamDecomp performs per-chunk decompression for compressed streaming
	// response bodies. Nil when the response is not Content-Encoded.
	responseStreamDecomp *streamDecompressor
	// responseDeflatePending is the response-side counterpart of
	// requestDeflatePending.
	responseDeflatePending []byte
	// responseStreamComp re-compresses streaming response chunks into a SINGLE
	// compressed stream for the whole response. It must outlive individual chunks:
	// compressing each chunk independently yields one gzip member (or brotli
	// stream) per chunk, and clients stop reading after the first one — the body
	// then looks truncated to the client even though every byte was sent.
	responseStreamComp *streamCompressor
	// streamTerminated is set when a policy returns TerminateStream=true. Any
	// subsequent upstream chunks that Envoy delivers after EndOfStream was sent
	// downstream are silently suppressed — forwarding more data would be undefined.
	streamTerminated bool

	// requestStream / responseStream trace a streamed body as one phase span with one
	// span per policy. Unused for a buffered body.
	requestStream  bodyStreamTrace
	responseStream bodyStreamTrace

	// genai is what is kept of the exchange for its GenAI client span.
	genai genaiCapture

	// rootSpan is the stream's external_processing.process span. Its context is
	// stamped on analytics events, and GenAI client spans are its children.
	rootSpan trace.Span

	// Reference to server components
	server *ExternalProcessorServer

	// faultPoliciesRan records that this request already executed its fault
	// sequence. The sequence runs at most once per request, which is what stops an
	// error raised inside the fault chain from re-entering it, and stops a rejection and a
	// triggers from both firing for the same failure.
	faultPoliciesRan bool

	// faultPolicyName/faultPolicyVersion attribute the failure to the policy that
	// caused it, recorded by the phase handler that has the results and surfaced to
	// fault policies through SharedContext.Metadata. Empty when the error did not come
	// from a policy (a backend error or an Envoy local reply), which is deliberate:
	// naming a policy there would be actively misleading.
	faultPolicyName    string
	faultPolicyVersion string

	// upstreamFault reports that the response arrived from the upstream or the router
	// already carrying an error status, with handle_upstream_faults on. The response phases
	// then run no response policies and leave the failure to the fault policies. Set at the
	// response-header phase — see noteUpstreamFault.
	upstreamFault bool

	// responseCodeDetails is Envoy's own account of who produced the response,
	// delivered as an ext_proc response attribute and captured before any response
	// policy runs. "via_upstream" means the backend answered; anything else means
	// Envoy generated the response itself.
	//
	// Empty when the router does not send the attribute, so callers must treat "" as
	// unknown — never as evidence of a local reply.
	responseCodeDetails string

	// faultDeclared is the FaultDetails the producing policy supplied, when it
	// supplied one, captured at the same point the policy is attributed. Surfaced to fault
	// policies through FaultContext (see attributedFault) so a handler sees the producer's
	// own account of the failure. Replaced by a fault entry's re-description once the chain
	// has run (see executeFaultPolicies), so the formatter renders the final account.
	faultDeclared *policy.FaultDetails

	// faultSource is who produced the error currently being handled, resolved once when the
	// fault flow runs so the chain and the formatter cannot disagree about it. Also what
	// lets the engine decide whether it may describe the error itself (routerErrorFor).
	faultSource faultSource

	// engineErrorID is the correlation id of a failure the ENGINE itself produced, and is
	// empty for everything a policy produced. The formatter renders it into the body, which
	// is the only way it reaches a caller whose protocol has no room for a stray field —
	// JSON-RPC and SOAP both. It matches the x-error-id header and the engine log entry.
	engineErrorID string

	// faultBodyAuthored records that a policy explicitly decided what body the client
	// receives for this error — either the policy that rejected the request or a fault
	// policy that ran afterwards. It is what switches the built-in error formatter off
	// (see internal/faultformat), and it is authorship rather than emptiness on purpose: a
	// router-generated body is non-empty but authored by nobody, while a policy returning
	// an empty body has made a decision worth respecting.
	faultBodyAuthored bool

	// faultPolicyPhase is the phase the failing policy was executing in, recorded from the
	// attribution alongside faultPolicyName. Empty whenever faultPolicyName is.
	faultPolicyPhase string

	// phase tracks the current ext_proc processing phase and is read by getModeOverride.
	//
	// NOT the source of FaultContext.PolicyPhase: it is set at the top of the three main
	// phase handlers only, so the bodyless paths (processRequestBodyForEmptyRequest,
	// processResponseBodyForEmptyResponse) report a fault while this still holds the
	// previous phase. The fault path carries its phase in attribution instead.
	phase processingPhase

	// terminal is the last known terminal HTTP outcome for this request, memoized
	// by resolveTerminalOutcome so Process's root-span defer can stamp it after
	// the final phase. Only non-zero outcomes overwrite it.
	terminal tracing.HTTPOutcome

	// generated describes the ImmediateResponse this execution context built
	// itself (handlePolicyError / handlePayloadTooLarge) rather than one a policy
	// returned. Matched by pointer identity in resolveTerminalOutcome so an
	// engine-generated fault is never mislabelled as a policy denial.
	generated generatedResponse

	// responseStatusOverridden is set by processResponseBody /
	// processResponseBodyForEmptyResponse when a response-body policy sets
	// DownstreamResponseModifications.StatusCode, so resolveTerminalOutcome can
	// distinguish a policy-chosen status from a genuine upstream pass-through
	// (constants.TerminalReasonPolicyStatusOverride vs TerminalReasonUpstream).
	responseStatusOverridden bool

	// ─── Operation resolution ────────────────────────────────────────────────
	// All of the following are zero for every route that resolves its chain by
	// identity, which is every API kind shipping today.

	// pending is non-nil between the request-headers and request-body callbacks of
	// a route whose resolver must read the body. While it is set, policyChain is
	// nil and no policy has run.
	pending *pendingResolution

	// resolutionDenied records that this request's operation never resolved to a
	// chain, so the response phases must not try to execute one.
	resolutionDenied bool

	// boundAtBodyPhase records that the chain was selected during the request-body
	// callback. Two consequences: header mutations are emitted on the body-phase
	// response, and no ModeOverride is returned from it (Envoy applies one only on
	// responses to header callbacks).
	boundAtBodyPhase bool

	// resolverName is the effective resolver for this route, for logs, metrics and
	// spans. Empty means identity.
	resolverName string

	// errorFormat is the error shape this route opted into (RouteMetadata.ErrorFormat),
	// "" for every route that named none. Copied from the route when the context is
	// created, so every error-formatting call this request makes reads one value.
	errorFormat string

	// chainKey is the policy chain key actually selected. Equals routeKey on an
	// identity route.
	chainKey string

	// operation is the canonical protocol operation the caller invoked. Empty for a
	// directly-resolved route, whose chain key is already the route name on the span.
	operation string

	// resolutionAttributes are the protocol-derived request facts the route's
	// resolver captured while identifying the operation, already bounded in count
	// and value length by ValidateResolution. Nil for a directly-resolved route.
	//
	// Held read-only: a route whose resolution is fixed at ingest shares one map
	// across every request on it, so writing here would leak one request's facts
	// into the next.
	resolutionAttributes map[string]string
}

// generatedResponse ties a policy-engine-generated ImmediateResponse to the span
// outcome that describes it.
type generatedResponse struct {
	resp    *extprocv3.ProcessingResponse
	outcome tracing.HTTPOutcome
}

// newPolicyExecutionContext creates a new execution context for a request
func newPolicyExecutionContext(
	server *ExternalProcessorServer,
	routeKey string,
	chain *registry.PolicyChain,
) *PolicyExecutionContext {
	return &PolicyExecutionContext{
		server:            server,
		routeKey:          routeKey,
		policyChain:       chain,
		analyticsMetadata: make(map[string]interface{}),
		dynamicMetadata:   make(map[string]map[string]interface{}),
	}
}

// closeStreamDecompressors releases decoder goroutines when the ext_proc stream
// ends before an encoded body reaches EOS (client cancellation, send/receive
// failure, or a policy short-circuit).
func (ec *PolicyExecutionContext) closeStreamDecompressors() {
	if ec.requestStreamDecomp != nil {
		ec.requestStreamDecomp.Close()
		ec.requestStreamDecomp = nil
	}
	if ec.responseStreamDecomp != nil {
		ec.responseStreamDecomp.Close()
		ec.responseStreamDecomp = nil
	}
	if ec.requestStreamComp != nil {
		ec.requestStreamComp.Close()
		ec.requestStreamComp = nil
	}
	if ec.responseStreamComp != nil {
		ec.responseStreamComp.Close()
		ec.responseStreamComp = nil
	}
}

// handlePolicyError creates a generic error response for policy execution failures.
func (ec *PolicyExecutionContext) handlePolicyError(
	ctx context.Context,
	err error,
	phase string,
) *extprocv3.ProcessingResponse {
	errorID := uuid.New().String()

	slog.ErrorContext(ctx, "Policy execution failed",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"error", err,
	)

	return ec.engineError(ctx, engineFailure{
		errorID: errorID,
		status:  http.StatusInternalServerError,
		body:    fmt.Sprintf(`{"error":"Internal Server Error","error_id":"%s"}`, errorID),
		reason:  constants.TerminalReasonPolicyError,
		err: &policy.FaultDetails{
			Code:      codeEngineInternal,
			Type:      policy.FaultTypeInternal,
			Direction: policy.DirectionResponse,
			Message:   "The request could not be processed.",
		},
	})
}

// handlePayloadTooLarge builds an HTTP 413 immediate response for a buffered
// request body that exceeded the decompression ceiling. The client payload stays
// generic (no limit value, no internals); specifics are logged under the
// correlation id. Streaming bodies fail the ext_proc stream closed instead,
// because an HTTP response cannot be guaranteed after full-duplex forwarding starts.
func (ec *PolicyExecutionContext) handlePayloadTooLarge(
	ctx context.Context,
	err error,
	phase string,
) *extprocv3.ProcessingResponse {
	errorID := uuid.New().String()

	slog.WarnContext(ctx, "Rejecting body: decompressed payload exceeds configured limit",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"error", err,
	)

	return ec.engineError(ctx, engineFailure{
		errorID: errorID,
		status:  http.StatusRequestEntityTooLarge,
		body:    fmt.Sprintf(`{"error":"Payload Too Large","error_id":"%s"}`, errorID),
		reason:  constants.TerminalReasonPayloadTooLarge,
		err: &policy.FaultDetails{
			Code:      codePayloadTooLarge,
			Type:      policy.FaultTypeRequestSize,
			Direction: policy.DirectionRequest,
			Message:   "The request payload is too large.",
		},
	})
}

// backendUnavailableMessage answers every request the engine can't route to a global Backend, in
// the words a backend-routing policy uses for a request it can't route (docs/gateway/error-codes.md),
// so the response never says why a request wasn't routed.
const backendUnavailableMessage = "The request could not be processed."

// handleBackendUnavailable builds a 503 for a request routed to a global Backend it can't reach:
// a fixed target or an API's own upstream that names a Backend not deployed yet, one removed
// while the request was in flight, one that changed after a policy checked it, a templated
// Backend named without a valid key for its host, or a Backend chosen on a route whose upstream
// is fixed. The client payload is the same in every case;
// the Backend name and the reason go to the log under the correlation id.
func (ec *PolicyExecutionContext) handleBackendUnavailable(
	ctx context.Context,
	missing *backendUnavailableError,
	phase string,
) *extprocv3.ProcessingResponse {
	errorID := uuid.New().String()

	slog.WarnContext(ctx, "Rejecting request: routed to a global Backend this gateway does not hold",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"backend", missing.name,
		"revision_changed", missing.revisionChanged,
		"key_rejected", missing.keyRejected,
		"host_refused", missing.hostRefused,
		"fixed_route", missing.fixedRoute,
	)

	failure := engineFailure{
		errorID: errorID,
		status:  http.StatusServiceUnavailable,
		body: fmt.Sprintf(`{"error":"Service Unavailable","message":"%s","error_id":"%s"}`,
			backendUnavailableMessage, errorID),
		reason: constants.TerminalReasonBackendUnavailable,
		err: &policy.FaultDetails{
			Code:      codeBackendUnavailable,
			Type:      policy.FaultTypeUpstream,
			Direction: policy.DirectionRequest,
			Message:   "The upstream service is unavailable.",
		},
	}
	resp, reply := ec.engineErrorReply(ctx, failure)
	// Routing fails after the request's policies ran, so keep the analytics they collected
	// (for example the captured request headers) on the reply, as a policy rejection does, and
	// the dynamic metadata the fault policies returned, with or without analytics.
	var analyticsStruct *structpb.Struct
	if len(ec.analyticsMetadata) > 0 {
		analyticsData := make(map[string]any, len(ec.analyticsMetadata))
		for key, value := range ec.analyticsMetadata {
			analyticsData[key] = value
		}
		built, err := buildAnalyticsStruct(analyticsData, ec)
		if err != nil {
			slog.WarnContext(ctx, "Failed to attach analytics to the backend-unavailable response",
				"error_id", errorID, "error", err)
		} else {
			analyticsStruct = built
		}
	}
	if analyticsStruct != nil || len(reply.DynamicMetadata) > 0 {
		resp.DynamicMetadata = buildDynamicMetadata(analyticsStruct, nil, reply.DynamicMetadata)
	}
	return resp
}

// failClosedOnUnavailableBackend turns a request translation that routed to a missing global
// Backend into a 503, and passes every other outcome through unchanged.
func (ec *PolicyExecutionContext) failClosedOnUnavailableBackend(
	ctx context.Context,
	phase string,
	resp *extprocv3.ProcessingResponse,
	err error,
) (*extprocv3.ProcessingResponse, error) {
	var missing *backendUnavailableError
	if errors.As(err, &missing) {
		return ec.handleBackendUnavailable(ctx, missing, phase), nil
	}
	return resp, err
}

// engineFailure describes a failure the engine itself produced, as opposed to one a policy
// produced or one the router reported.
type engineFailure struct {
	errorID string
	status  int
	body    string
	reason  string
	err     *policy.FaultDetails
}

// engineError builds the ext_proc response for a failure the ENGINE produced, after running
// the fault policies over it.
//
// The response body is left AUTHORED on purpose, which switches formatting off for it: the
// body carries the correlation id that the x-error-id header and the internal error log also
// carry, and re-rendering it would drop that. Fault policies still run, so a notifier reports
// the failure — they just cannot reshape it. On an OpenAI route the body is rendered in the
// OpenAI envelope instead, which carries the same id as error_id.
//
// Not covered, deliberately: the 500 returned when no policy chain matched the route, since
// there are no fault policies to select.
func (ec *PolicyExecutionContext) engineError(
	ctx context.Context,
	f engineFailure,
) *extprocv3.ProcessingResponse {
	resp, _ := ec.engineErrorReply(ctx, f)
	return resp
}

// engineErrorReply is engineError that also returns the reply as the fault policies left it,
// including any analytics or dynamic metadata they added.
func (ec *PolicyExecutionContext) engineErrorReply(
	ctx context.Context,
	f engineFailure,
) (*extprocv3.ProcessingResponse, policy.ImmediateResponse) {
	// Set before handleFault: the formatter runs inside it, and this is what it renders.
	ec.engineErrorID = f.errorID

	imm := policy.ImmediateResponse{
		StatusCode: f.status,
		Headers: map[string]string{
			"content-type": "application/json",
			"x-error-id":   f.errorID,
		},
		Body:    []byte(f.body),
		IsFault: true,
		Fault:   f.err,
	}

	ec.handleFault(ctx, fault{
		origin:    originGateway,
		rejection: &imm,
		attrib:    faultAttribution{declared: f.err},
		writeBack: func(out policy.ImmediateResponse) { imm = out },
	})

	resp := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ImmediateResponse{
			ImmediateResponse: &extprocv3.ImmediateResponse{
				Status:  &typev3.HttpStatus{Code: typev3.StatusCode(imm.StatusCode)},
				Headers: buildHeaderValueOptions(imm.Headers),
				Body:    imm.Body,
			},
		},
	}

	// Tag this response as engine-generated so the span carries the reason and the same
	// correlation id the client and the log see.
	ec.generated = generatedResponse{
		resp: resp,
		outcome: tracing.HTTPOutcome{
			StatusCode: imm.StatusCode,
			Reason:     f.reason,
			ErrorID:    f.errorID,
		},
	}
	return resp, imm
}

// rejectUnsupportedEncoding builds an immediate response for a message whose
// Content-Encoding the kernel cannot round-trip, on a body the policy chain
// requires.
//
// This fails closed by design. The alternative — forward the body untouched —
// means every body policy on the route silently does not run while the message
// still completes with a success status. On the request side the encoding is
// chosen by the caller, so that would be a bypass primitive: send
// "Content-Encoding: <anything unrecognised>" and guardrails, content moderation
// and schema validation all stop applying to the payload. On the response side
// it means a masking or redaction policy never runs on data already on its way
// to the client. Neither is a decision the kernel can make on the operator's
// behalf, so the message is rejected instead.
//
// The client payload stays generic — no encoding name, no policy names, nothing
// about which side failed (per error-handling.md directive 1); specifics go to
// the log under the correlation id.
func (ec *PolicyExecutionContext) rejectUnsupportedEncoding(
	ctx context.Context,
	encoding []string,
	phase string,
	statusCode typev3.StatusCode,
	httpStatus int,
	clientError string,
) *extprocv3.ProcessingResponse {
	errorID := uuid.New().String()

	slog.WarnContext(ctx, "Rejecting message: Content-Encoding cannot be decoded, and body policies are attached to this route",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"encoding", encoding,
	)

	errorBody := fmt.Sprintf(`{"error":%q,"error_id":"%s"}`, clientError, errorID)
	body, contentType := ec.formatEngineRejection(ctx, httpStatus, errorID, clientError, []byte(errorBody))

	resp := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ImmediateResponse{
			ImmediateResponse: &extprocv3.ImmediateResponse{
				Status: &typev3.HttpStatus{
					Code: statusCode,
				},
				Headers: buildHeaderValueOptions(map[string]string{
					"content-type": contentType,
					"x-error-id":   errorID,
				}),
				Body: body,
			},
		},
	}

	ec.generated = generatedResponse{
		resp: resp,
		outcome: tracing.HTTPOutcome{
			StatusCode: httpStatus,
			Reason:     constants.TerminalReasonUnsupportedEncoding,
			ErrorID:    errorID,
		},
	}
	return resp
}

// rejectUnsupportedRequestEncoding rejects an undecodable request body with 415.
// The caller picked the encoding, so this is a client error and is safe to
// surface as one — no part of the request has been forwarded upstream yet.
func (ec *PolicyExecutionContext) rejectUnsupportedRequestEncoding(
	ctx context.Context,
	phase string,
) *extprocv3.ProcessingResponse {
	return ec.rejectUnsupportedEncoding(
		ctx,
		ec.requestHeaderCtx.Headers.Get("content-encoding"),
		phase,
		typev3.StatusCode_UnsupportedMediaType,
		http.StatusUnsupportedMediaType,
		"Unsupported Media Type",
	)
}

// rejectUnsupportedResponseEncoding rejects an undecodable upstream response with
// 502. The client did nothing wrong — the upstream answered in a coding this
// gateway cannot inspect — and response headers have not been committed
// downstream yet at the point this runs, so a clean status is still possible.
func (ec *PolicyExecutionContext) rejectUnsupportedResponseEncoding(ctx context.Context) *extprocv3.ProcessingResponse {
	return ec.rejectUnsupportedEncoding(
		ctx,
		ec.responseHeaderCtx.ResponseHeaders.Get("content-encoding"),
		"response_headers",
		typev3.StatusCode_BadGateway,
		http.StatusBadGateway,
		"Bad Gateway",
	)
}

// rejectUndecodableBody builds an immediate response for a body that declared a
// supported Content-Encoding but failed to decode as it. The reasoning is the
// same as rejectUnsupportedEncoding: forwarding the raw bytes would leave every
// body policy on the route silently inapplicable while the message still
// succeeds. The decoder's error goes to the log only — it can describe stream
// internals, and the client learns nothing beyond the status.
func (ec *PolicyExecutionContext) rejectUndecodableBody(
	ctx context.Context,
	err error,
	phase string,
	statusCode typev3.StatusCode,
	httpStatus int,
	clientError string,
) *extprocv3.ProcessingResponse {
	errorID := uuid.New().String()

	slog.WarnContext(ctx, "Rejecting body: does not decode as its declared Content-Encoding",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"error", err,
	)

	errorBody := fmt.Sprintf(`{"error":%q,"error_id":"%s"}`, clientError, errorID)
	body, contentType := ec.formatEngineRejection(ctx, httpStatus, errorID, clientError, []byte(errorBody))

	resp := &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ImmediateResponse{
			ImmediateResponse: &extprocv3.ImmediateResponse{
				Status: &typev3.HttpStatus{
					Code: statusCode,
				},
				Headers: buildHeaderValueOptions(map[string]string{
					"content-type": contentType,
					"x-error-id":   errorID,
				}),
				Body: body,
			},
		},
	}

	ec.generated = generatedResponse{
		resp: resp,
		outcome: tracing.HTTPOutcome{
			StatusCode: httpStatus,
			Reason:     constants.TerminalReasonUnsupportedEncoding,
			ErrorID:    errorID,
		},
	}
	return resp
}

// resolveEncodingFromBody pins "deflate" to the concrete variant the peer
// actually sent, using the first bytes of the body. Every other encoding is
// self-describing and passes through unchanged.
//
// This runs at the first body bytes rather than at the header phase because the
// header alone cannot distinguish the two: both arrive as
// "Content-Encoding: deflate".
func resolveEncodingFromBody(encoding string, firstBytes []byte) string {
	if encoding != encodingDeflate {
		return encoding
	}
	return resolveDeflateVariant(firstBytes)
}

// finalResponseStatus returns the HTTP status the downstream client will
// actually see for a pass-through (non-short-circuited) response.
//
// responseBodyCtx.ResponseStatus starts out equal to the upstream ":status"
// (both are seeded from the same value in buildResponseContexts) and is
// overwritten in place by applyResponseModifications when a response-body policy
// sets StatusCode — the same value the translator emits as a ":status" header op
// for Envoy. So it must be read only AFTER chain execution has returned.
// Response-HEADER policies cannot change the status
// (DownstreamResponseHeaderModifications has no StatusCode field), so the header
// context is only a fallback for a bodyless response.
func (ec *PolicyExecutionContext) finalResponseStatus() int {
	if ec.responseBodyCtx != nil && ec.responseBodyCtx.ResponseStatus != 0 {
		return ec.responseBodyCtx.ResponseStatus
	}
	if ec.responseHeaderCtx != nil {
		return ec.responseHeaderCtx.ResponseStatus
	}
	return 0 // request phase — no response status exists yet
}

// terminalReasonForImmediateResponse classifies a policy-produced
// ImmediateResponse as a refusal or as the policy answering the request itself.
//
// A short-circuit is one mechanism serving two purposes: an auth denial and a
// managed Agent Card served with a 200 are the same ext_proc response shape, so
// only the status separates them. Anything a client would read as success or a
// redirect — 2xx, 3xx, the card's 200 and its conditional-GET 304 — is the
// policy answering; everything else is a refusal.
//
// A status outside both ranges (0, or a stray 1xx) is a malformed policy
// response that Envoy will reject anyway. It is classified as a denial rather
// than an answer, matching the fail-toward-visible default that
// tracing.upstreamFaultReasons keeps as a denylist: an unclassifiable outcome
// stays attributed to the engine short-circuiting instead of being quietly
// counted as a success.
//
// Used by both terminal-outcome paths — this file's span stamp and
// collectShortCircuitAnalytics — so the tag on the span and the field in the
// analytics line can never disagree.
func terminalReasonForImmediateResponse(statusCode int) string {
	if statusCode >= http.StatusOK && statusCode < http.StatusBadRequest {
		return constants.TerminalReasonPolicyAnswered
	}
	return constants.TerminalReasonPolicyDenied
}

// resolveTerminalOutcome derives the terminal HTTP outcome of the phase that is
// about to return resp, and memoizes it on ec for the root-span stamp in
// Process. Reading the outgoing ext_proc response rather than tracking state at
// every generator means every terminating status — a policy deny, a generated
// 500 or 413, a python-bridge fault — is classified from what actually goes on
// the wire and cannot drift.
//
// Must be called only after chain execution has returned, because a
// response-body policy can still change the status at that point
// (applyResponseModifications).
func (ec *PolicyExecutionContext) resolveTerminalOutcome(resp *extprocv3.ProcessingResponse) tracing.HTTPOutcome {
	var out tracing.HTTPOutcome

	if imm := resp.GetImmediateResponse(); imm != nil {
		if ec.generated.resp == resp {
			// Built by handlePolicyError / handlePayloadTooLarge.
			out = ec.generated.outcome
		} else {
			// Every other ImmediateResponse originates from a policy returning
			// policy.ImmediateResponse (auth denial, rate limit, guardrail, a
			// python-bridge fault, or a policy answering the request itself — a
			// managed Agent Card).
			status := int(imm.GetStatus().GetCode())
			out = tracing.HTTPOutcome{
				StatusCode: status,
				Reason:     terminalReasonForImmediateResponse(status),
			}
		}
	} else if status := ec.finalResponseStatus(); status != 0 {
		// Pass-through: the client sees the upstream status, post policy override.
		// finalResponseStatus() can't tell those two cases apart on its own (a
		// response-body policy overwrites ResponseStatus in place), so
		// responseStatusOverridden — set when a policy actually supplied
		// DownstreamResponseModifications.StatusCode — picks the reason.
		reason := constants.TerminalReasonUpstream
		if ec.responseStatusOverridden {
			reason = constants.TerminalReasonPolicyStatusOverride
		}
		out = tracing.HTTPOutcome{
			StatusCode: status,
			Reason:     reason,
		}
	}

	// A request-phase pass-through has no status yet; never let it erase a status
	// resolved by an earlier phase.
	if out.StatusCode != 0 {
		ec.terminal = out
	}
	return out
}

// responseRejectedByPolicy reports whether any non-skipped, non-errored response-body policy
// result DECLARED its modification a failure.
//
// Only the declaration counts. An earlier version also read "the policy changed the status" as
// a rejection, which misread the three cases that legitimately set a status without rejecting:
// a policy relabelling the backend's error, interceptor-service applying an external
// interceptor's status, and any guardrail passing a response through unchanged but restyled.
func responseRejectedByPolicy(results []executor.ResponsePolicyResult) bool {
	for _, r := range results {
		if r.Skipped || r.Error != nil {
			continue
		}
		// Must agree with statusOverrideAction, or the fault would be attributed to a
		// different policy than the one that triggered it. Distinct from
		// responseStatusOverriddenByPolicy, which asks only whether a policy SUPPLIED the
		// status — a policy may set one without rejecting anything.
		if mods, ok := r.Action.(policy.DownstreamResponseModifications); ok && statusOverrideAction(mods) {
			return true
		}
	}
	return false
}

// responseStatusOverriddenByPolicy reports whether any non-skipped, non-errored
// response-body policy result set DownstreamResponseModifications.StatusCode.
// Mirrors the same Results scan translator.go performs when building the
// ":status" header op, so the two can never disagree about whether a policy
// touched the status.
func responseStatusOverriddenByPolicy(results []executor.ResponsePolicyResult) bool {
	for _, r := range results {
		if r.Skipped || r.Error != nil {
			continue
		}
		if mods, ok := r.Action.(policy.DownstreamResponseModifications); ok && mods.StatusCode != nil {
			return true
		}
	}
	return false
}

// responsePayloadTooLargeError fails the ext_proc stream closed when an upstream
// response exceeds the decompression ceiling. A response-body ImmediateResponse
// cannot reliably replace an upstream response because its headers may already
// have reached the downstream codec. Returning an error lets Envoy's fail-closed
// ext_proc configuration terminate the response instead of promising a late 413.
func (ec *PolicyExecutionContext) responsePayloadTooLargeError(
	ctx context.Context,
	err error,
	phase string,
) error {
	errorID := uuid.New().String()

	slog.WarnContext(ctx, "Rejecting upstream response: decompressed payload exceeds configured limit",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"error", err,
	)

	return fmt.Errorf("upstream response decompression limit exceeded (error_id=%s): %w", errorID, err)
}

// requestPayloadTooLargeError fails a full-duplex request closed when its
// decompressed output exceeds the ceiling. Earlier request chunks may already be
// upstream, so an ImmediateResponse cannot reliably promise an HTTP 413.
func (ec *PolicyExecutionContext) requestPayloadTooLargeError(
	ctx context.Context,
	err error,
	phase string,
) error {
	errorID := uuid.New().String()

	slog.WarnContext(ctx, "Rejecting streaming request: decompressed payload exceeds configured limit",
		"error_id", errorID,
		"request_id", ec.requestID,
		"phase", phase,
		"route_key", ec.routeKey,
		"error", err,
	)

	return fmt.Errorf("streaming request decompression limit exceeded (error_id=%s): %w", errorID, err)
}

// getModeOverride returns the ProcessingMode override for this execution context.
// ec.isStreamingResponse is the single source of truth for whether the response body is
// processed in streaming mode — it is set once in processResponseHeaders via
// responseStreamingEnabled(), and this function must not re-derive that decision, or the
// ModeOverride sent to Envoy could disagree with which body-phase handler actually runs
// (see processResponseBody), which Envoy rejects as a content-length/body mismatch.
func (ec *PolicyExecutionContext) getModeOverride() *extprocconfigv3.ProcessingMode {
	// No chain yet: the mode comes from the prepared resolver's requirements instead,
	// since there is nothing else to derive it from.
	if ec.pending != nil {
		return pendingModeOverride(ec.pending.prepared.Requirements)
	}

	// A chain bound at the request-body callback must not return a ModeOverride from
	// that response: Envoy applies one only on responses to header callbacks and
	// ignores it on body and trailer callbacks. Returning nil here (rather than a
	// mode Envoy will discard) keeps the wire honest about where the response modes
	// are actually decided — the response-header callback below.
	if ec.boundAtBodyPhase && ec.phase == phaseRequestBody {
		return nil
	}

	if ec.policyChain == nil {
		// Resolution denied, or a callback arrived for a request that never bound a
		// chain. Ask Envoy for nothing further rather than dereferencing nil.
		return pendingModeOverride(resolver.RequestRequirements{})
	}

	mode := &extprocconfigv3.ProcessingMode{
		ResponseHeaderMode: extprocconfigv3.ProcessingMode_SEND,
	}

	if ec.policyChain.RequiresRequestBody {
		if ec.isStreamingRequest {
			mode.RequestBodyMode = extprocconfigv3.ProcessingMode_FULL_DUPLEX_STREAMED
			slog.Debug("[mode] upgraded request body mode to FULL_DUPLEX_STREAMED",
				"route", ec.routeKey,
			)
		} else {
			mode.RequestBodyMode = extprocconfigv3.ProcessingMode_BUFFERED
		}
	} else if ec.genaiReadsRequestBody() {
		// Read for the GenAI span only: partial, so a body over the buffer limit is
		// never rejected on the span's account (see genaiCapture).
		mode.RequestBodyMode = extprocconfigv3.ProcessingMode_BUFFERED_PARTIAL
	} else {
		mode.RequestBodyMode = extprocconfigv3.ProcessingMode_NONE
	}

	if ec.needsResponseBody() || ec.needsErrorBodyForFormatting() {
		if ec.isStreamingResponse {
			mode.ResponseBodyMode = extprocconfigv3.ProcessingMode_FULL_DUPLEX_STREAMED
			slog.Debug("[mode] upgraded response body mode to FULL_DUPLEX_STREAMED",
				"route", ec.routeKey,
			)
		} else {
			mode.ResponseBodyMode = extprocconfigv3.ProcessingMode_BUFFERED
		}
	} else if ec.genaiReadsResponseBody() {
		if ec.isStreamingResponse {
			mode.ResponseBodyMode = extprocconfigv3.ProcessingMode_FULL_DUPLEX_STREAMED
		} else {
			mode.ResponseBodyMode = extprocconfigv3.ProcessingMode_BUFFERED_PARTIAL
		}
	} else {
		mode.ResponseBodyMode = extprocconfigv3.ProcessingMode_NONE
	}

	// At response-headers phase we know whether a body will follow. If not, skip it
	// even if the policy chain declared RequiresResponseBody, to avoid Envoy buffering
	// a body that will never arrive.
	if ec.phase == phaseResponseHeaders && ec.responseHasNoBody() {
		mode.ResponseBodyMode = extprocconfigv3.ProcessingMode_NONE
	}

	// Always skip trailers (not used by policies)
	mode.RequestTrailerMode = extprocconfigv3.ProcessingMode_SKIP
	mode.ResponseTrailerMode = extprocconfigv3.ProcessingMode_SKIP

	slog.Debug("[mode] getModeOverride",
		"phase", ec.phase,
		"route", ec.routeKey,
		"requires_request_body", ec.policyChain.RequiresRequestBody,
		"requires_response_body", ec.policyChain.RequiresResponseBody,
		"requires_response_body_on_fault", ec.policyChain.RequiresResponseBodyOnFault,
		"supports_response_streaming", ec.policyChain.SupportsResponseStreaming,
		"is_streaming_request", ec.isStreamingRequest,
		"request_body_mode", mode.RequestBodyMode.String(),
		"response_header_mode", mode.ResponseHeaderMode.String(),
		"response_body_mode", mode.ResponseBodyMode.String(),
	)

	return mode
}

// ─── Phase processing methods ────────────────────────────────────────────────

// processRequestHeaders processes request headers phase.
// Header policies (OnRequestHeaders) always execute here regardless of whether
// body is required. Body policies (OnRequestBody) execute separately at body phase
// with headers already available in RequestContext.
//
// For bodyless requests (GET, Content-Length: 0, etc.) Envoy never sends a RequestBody
// phase. If the policy chain requires body processing, body policies are executed inline
// here with Body=nil so they still run on every request regardless of HTTP method.
func (ec *PolicyExecutionContext) processRequestHeaders(
	ctx context.Context,
) (*extprocv3.ProcessingResponse, error) {
	ec.phase = phaseRequestHeaders

	// Reject before any policy runs and before a single body byte is forwarded
	// upstream. Only matters when the chain actually inspects the request body —
	// with no body policy attached there is nothing to bypass, so an encoding the
	// kernel cannot read is simply none of its business and passes through.
	if ec.requestEncodingBlocksBodyPolicies() {
		return ec.rejectUnsupportedRequestEncoding(ctx, "request_headers"), nil
	}

	execResult, err := ec.server.executor.ExecuteRequestHeaderPolicies(
		ec.withUpstreamRedirectHook(ctx),
		ec.policyChain.Policies,
		ec.requestHeaderCtx,
		ec.policyChain.PolicySpecs,
		ec.sharedCtx.APIName,
		ec.routeKey,
		ec.policyChain.HasExecutionConditions,
	)
	if err != nil {
		return ec.handlePolicyError(ctx, err, "request_headers"), nil
	}

	// Propagate header mutations into the shared in-memory context so that body-phase
	// policies (OnRequestBody / OnRequestBodyChunk) observe the post-mutation headers.
	if !execResult.ShortCircuited {
		applyRequestHeaderMutations(ec.requestHeaderCtx.Headers, execResult.Results)
		ec.syncRequestPseudoHeaders()
	}

	// For bodyless requests Envoy skips the RequestBody ext_proc phase entirely.
	// Execute body policies inline now so they run on every request, receiving a nil body.
	if !execResult.ShortCircuited && ec.policyChain.RequiresRequestBody && ec.requestHasNoBody() {
		ec.noteHeaderBackendChoice(execResult)
		return ec.processRequestBodyForEmptyRequest(ctx, execResult)
	}

	// Only entered when a policy actually rejected. Runs before the ext_proc response is
	// built, so a replacement or header mutation the fault chain produces reaches the client.
	if f, isFault := faultFromRequestHeaders(execResult); isFault {
		ec.handleFault(ctx, f)
	}
	// The ctx is deliberately dropped: the callee takes none, and the span ends
	// with this call rather than containing later work.
	_, span := ec.server.tracer.Start(ctx, constants.SpanTranslateActions,
		trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()
	resp, err := TranslateRequestHeaderActions(execResult, ec.policyChain, ec)
	return ec.failClosedOnUnavailableBackend(ctx, "request_headers", resp, err)
}

// responseHasNoBody returns true when the response carries no body and Envoy will not
// deliver a ResponseBody ext_proc phase for this response.
// Note: this is called during the response-headers phase so responseBodyCtx is not yet populated.
func (ec *PolicyExecutionContext) responseHasNoBody() bool {
	// Envoy's response-headers EndOfStream flag is the authoritative signal: it
	// reflects the actual framing, so a header-only response is recognised as
	// bodyless even when status/method/Content-Length say nothing about it.
	if ec.responseHeadersEndOfStream {
		return true
	}
	// 1xx, 204, and 304 responses must not carry a body (RFC 9110).
	status := ec.responseHeaderCtx.ResponseStatus
	if status == 204 || status == 304 || (status >= 100 && status < 200) {
		return true
	}
	// Responses to HEAD requests have headers only — no body (RFC 9110).
	if strings.ToUpper(ec.requestHeaderCtx.Method) == "HEAD" {
		return true
	}
	// Content-Length: 0 explicitly signals an empty body.
	if cl := ec.responseHeaderCtx.ResponseHeaders.Get("content-length"); len(cl) > 0 && cl[0] == "0" {
		return true
	}
	return false
}

// requestHasNoBody returns true when the request carries no body and Envoy will not
// deliver a RequestBody ext_proc phase for this request.
// The decision rests solely on Envoy's EndOfStream flag from the request-headers
// message, which is set from the framing actually observed on the wire — for a
// bodyless GET, a HEAD, or Content-Length: 0 that flag is already true.
// Method and Content-Length are deliberately NOT consulted: a GET may carry a
// body, Envoy then reports EndOfStream=false and does deliver a body phase for
// it, and treating such a request as bodyless would skip
// requestEncodingBlocksBodyPolicies (an unreadable Content-Encoding reaching
// policies unchecked) and run body policies twice — once inline here with a nil
// body and again when the body arrives.
func (ec *PolicyExecutionContext) requestHasNoBody() bool {
	return ec.requestHeadersEndOfStream
}

// requestEncodingBlocksBodyPolicies reports whether the request carries a Content-Encoding
// the kernel cannot decode while the chain needs to inspect the request body. With no body
// policy attached there is nothing to bypass, and a bodyless request has nothing to decode,
// so both cases pass through untouched.
func (ec *PolicyExecutionContext) requestEncodingBlocksBodyPolicies() bool {
	return ec.requestEncodingUnsupported && ec.policyChain.RequiresRequestBody && !ec.requestHasNoBody()
}

// responseEncodingBlocksBodyPolicies is the response-side counterpart of
// requestEncodingBlocksBodyPolicies. Header and body phases must agree on it: a response the
// header phase let through must not be failed later at the body phase.
func (ec *PolicyExecutionContext) responseEncodingBlocksBodyPolicies() bool {
	return ec.responseEncodingUnsupported && ec.needsResponseBody() && !ec.responseHasNoBody()
}

// needsResponseBody reports whether this response's body must reach the policy engine:
// always when a normal policy needs it, and, when only the fault policies do, for an error
// response -- the only kind they run on when no policy claimed the response
// (runFaultPoliciesOnResponse). Before the response headers arrive there is no status yet,
// so a fault-only chain asks for no response body; the response-headers phase decides.
func (ec *PolicyExecutionContext) needsResponseBody() bool {
	if ec.policyChain.RequiresResponseBody {
		return true
	}
	return ec.policyChain.RequiresResponseBodyOnFault && ec.responseHeaderCtx != nil &&
		isFaultResponse(ec.responseHeaderCtx.ResponseStatus, false)
}

// processRequestBodyForEmptyRequest executes body policies inline during the headers phase
// for requests that carry no body. The body context is set to Present=false / EndOfStream=true
// so policies can inspect headers-only state and short-circuit if necessary.
func (ec *PolicyExecutionContext) processRequestBodyForEmptyRequest(
	ctx context.Context,
	headerResult *executor.RequestHeaderExecutionResult,
) (*extprocv3.ProcessingResponse, error) {
	// Ensure the body context reflects a nil/absent body.
	if ec.requestBodyCtx.Body == nil {
		ec.requestBodyCtx.Body = &policy.Body{Content: nil, EndOfStream: true, Present: false}
	}

	slog.DebugContext(ctx, "[no-body] executing request body policies inline during headers phase",
		"route", ec.routeKey,
		"method", ec.requestHeaderCtx.Method,
	)

	bodyResult, err := ec.server.executor.ExecuteRequestPolicies(
		ec.withUpstreamRedirectHook(ctx),
		ec.policyChain.Policies,
		ec.requestBodyCtx,
		ec.policyChain.PolicySpecs,
		ec.sharedCtx.APIName,
		ec.routeKey,
		ec.policyChain.HasExecutionConditions,
	)
	if err != nil {
		return ec.handlePolicyError(ctx, err, "request_body_no_body"), nil
	}

	if f, isFault := faultFromRequestBody(bodyResult); isFault {
		ec.handleFault(ctx, f)
	}
	_, span := ec.server.tracer.Start(ctx, constants.SpanTranslateActions,
		trace.WithSpanKind(trace.SpanKindInternal))
	defer span.End()
	resp, err := TranslateRequestHeaderActionsWithBodyMerge(headerResult, bodyResult, ec)
	return ec.failClosedOnUnavailableBackend(ctx, "request_body_no_body", resp, err)
}

// processResponseBodyForEmptyResponse executes body policies inline during the response-headers
// phase for responses that carry no body. The body context is set to Present=false / EndOfStream=true
// so policies can inspect headers-only state and still run on every response.
func (ec *PolicyExecutionContext) processResponseBodyForEmptyResponse(
	ctx context.Context,
	headerResult *executor.ResponseHeaderExecutionResult,
) (*extprocv3.ProcessingResponse, error) {
	// Ensure the body context reflects a nil/absent body.
	ec.responseBodyCtx.ResponseBody = &policy.Body{Content: nil, EndOfStream: true, Present: false}

	slog.DebugContext(ctx, "[no-body] executing response body policies inline during response-headers phase",
		"route", ec.routeKey,
		"status", ec.responseHeaderCtx.ResponseStatus,
	)

	bodyPols, bodySpecs := ec.responsePolicies()
	bodyResult, err := ec.server.executor.ExecuteResponsePolicies(
		ctx,
		bodyPols,
		ec.responseBodyCtx,
		bodySpecs,
		ec.sharedCtx.APIName,
		ec.routeKey,
		ec.policyChain.HasExecutionConditions,
	)
	if err != nil {
		return ec.handlePolicyError(ctx, err, "response_body_no_body"), nil
	}
	rejected := responseRejectedByPolicy(bodyResult.Results)
	if responseStatusOverriddenByPolicy(bodyResult.Results) {
		ec.responseStatusOverridden = true
	}

	// Matters more than it looks: Envoy skips the ResponseBody phase entirely for a response
	// with no body, so without this call every bodyless error — including an Envoy local reply
	// that carries no payload — would lose fault-policies coverage.
	ec.handleFault(ctx, faultFromResponseBody(bodyResult, rejected))
	return TranslateResponseHeaderActionsWithBodyMerge(headerResult, bodyResult, ec)
}

// processRequestBody processes request body phase
func (ec *PolicyExecutionContext) processRequestBody(
	ctx context.Context,
	body *extprocv3.HttpBody,
) (*extprocv3.ProcessingResponse, error) {
	ec.phase = phaseRequestBody

	// A route whose resolver reads the body selects its chain here, then runs that
	// chain's request-header policies followed by its request-body policies.
	if ec.pending != nil {
		return ec.bindPendingChainAndProcess(ctx, body)
	}
	if ec.policyChain == nil {
		return ec.noChainPassThroughRequestBody(), nil
	}

	// Mirror of the response-body guard below: if a body arrives under a
	// Content-Encoding the kernel cannot decode while the chain inspects request
	// bodies, reject it here too. The header phase normally catches this, but it
	// can only act on what the headers message said — a request whose framing
	// promised no body and then delivered one must not slip past on that basis.
	// Nothing has been forwarded upstream yet, so a clean 415 is still possible.
	if ec.requestEncodingUnsupported && ec.policyChain.RequiresRequestBody {
		return ec.rejectUnsupportedRequestEncoding(ctx, "request_body"), nil
	}

	if ec.isStreamingRequest {
		return ec.processStreamingRequestBody(ctx, body)
	}

	if ec.policyChain.RequiresRequestBody {
		// Decompress body if Content-Encoding was set, so policies receive plain bytes.
		bodyContent := body.Body
		if ec.requestContentEncoding != "" {
			ec.requestContentEncoding = resolveEncodingFromBody(ec.requestContentEncoding, body.Body)
			decompressed, err := decompressBody(body.Body, ec.requestContentEncoding, ec.server.maxRequestDecompressedBytes)
			if err != nil {
				// Over-limit bodies must be rejected, never forwarded raw.
				if errors.Is(err, ErrDecompressedTooLarge) {
					return ec.handlePayloadTooLarge(ctx, err, "request_body"), nil
				}
				// A body that does not decode as its declared encoding is rejected,
				// not handed to policies raw. Falling through would let any caller
				// disable every request-body policy by labelling arbitrary bytes
				// "Content-Encoding: gzip" — the policies see bytes they cannot
				// parse, match nothing, and the body is forwarded upstream anyway.
				return ec.rejectUndecodableBody(ctx, err, "request_body",
					typev3.StatusCode_BadRequest, http.StatusBadRequest, "Bad Request"), nil
			}
			bodyContent = decompressed
		}

		// Update request context with body data
		ec.requestBodyCtx.Body = &policy.Body{
			Content:     bodyContent,
			EndOfStream: body.EndOfStream,
			Present:     true,
		}

		execResult, err := ec.server.executor.ExecuteRequestPolicies(
			ec.withUpstreamRedirectHook(ctx),
			ec.policyChain.Policies,
			ec.requestBodyCtx,
			ec.policyChain.PolicySpecs,
			ec.sharedCtx.APIName,
			ec.routeKey,
			ec.policyChain.HasExecutionConditions,
		)
		if err != nil {
			return ec.handlePolicyError(ctx, err, "request_body"), nil
		}

		if f, isFault := faultFromRequestBody(execResult); isFault {
			ec.handleFault(ctx, f)
		}
		resp, err := TranslateRequestBodyActions(execResult, ec.policyChain, ec)
		return ec.failClosedOnUnavailableBackend(ctx, "request_body", resp, err)
	}

	if ec.genaiReadsRequestBody() {
		ec.captureRequestBody(body.Body)
	}
	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestBody{
			RequestBody: &extprocv3.BodyResponse{},
		},
	}, nil
}

// processStreamingRequestBody handles streaming request body chunks
func (ec *PolicyExecutionContext) processStreamingRequestBody(
	ctx context.Context,
	body *extprocv3.HttpBody,
) (*extprocv3.ProcessingResponse, error) {
	ec.requestChunkIndex++
	chunk := &policy.StreamBody{
		Chunk:       body.Body,
		EndOfStream: body.EndOfStream,
		Index:       ec.requestChunkIndex,
	}

	// Compressed request: decompress this chunk, pass directly to policies,
	// recompress the output. No kernel accumulation — policy implementations
	// handle their own internal state across chunks.
	// An empty NON-TERMINAL chunk carries no encoding evidence, so the decoder is
	// not built from it: the deflate variant would be guessed from zero bytes and
	// cannot be corrected once the decoder is running. Nothing is lost by waiting
	// — feeding an empty chunk produces no output either.
	// An empty chunk that IS terminal is different: it means the whole encoded body
	// was zero bytes, which no codec produces. Building the decoder and feeding it
	// the end-of-stream is what turns that into a rejection, matching the buffered
	// path (decompressBody fails on empty input) — skipping it would forward an
	// unvalidated body under a Content-Encoding no policy ever read.
	if ec.requestContentEncoding != "" &&
		(len(chunk.Chunk) > 0 || chunk.EndOfStream || ec.requestStreamDecomp != nil || len(ec.requestDeflatePending) > 0) {
		if ec.requestStreamDecomp == nil {
			// Pin the deflate variant before the decoder for it is built — the
			// decoder cannot be swapped once running. A first chunk may legally
			// carry a single byte, which is not enough to tell the two variants
			// apart, so hold the leading bytes back until it is.
			ec.requestDeflatePending = append(ec.requestDeflatePending, chunk.Chunk...)
			if needsMoreDeflateVariantEvidence(ec.requestContentEncoding, ec.requestDeflatePending, chunk.EndOfStream) {
				return suppressedRequestChunk(), nil
			}
			chunk.Chunk = ec.requestDeflatePending
			ec.requestDeflatePending = nil
			ec.requestContentEncoding = resolveEncodingFromBody(ec.requestContentEncoding, chunk.Chunk)
			ec.requestStreamDecomp = newStreamDecompressor(ec.requestContentEncoding, ec.server.maxRequestDecompressedBytes)
		}
		decompressed, err := ec.requestStreamDecomp.FeedChunk(chunk.Chunk, chunk.EndOfStream)
		if err != nil {
			ec.requestStreamDecomp.Close()
			ec.requestStreamDecomp = nil
			if errors.Is(err, ErrDecompressedTooLarge) {
				return nil, ec.requestPayloadTooLargeError(ctx, err, "request_body_streaming")
			}
			slog.Warn("[streaming] per-chunk request decompression error; failing stream closed",
				"request_id", ec.requestID,
				"encoding", ec.requestContentEncoding,
				"error", err,
			)
			return nil, fmt.Errorf("streaming request decompression failed: %w", err)
		} else {
			chunk.Chunk = decompressed
		}

		// Suppress empty intermediate chunks.
		if len(chunk.Chunk) == 0 && !chunk.EndOfStream {
			return &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_RequestBody{
					RequestBody: &extprocv3.BodyResponse{
						Response: &extprocv3.CommonResponse{
							BodyMutation: &extprocv3.BodyMutation{
								Mutation: &extprocv3.BodyMutation_StreamedResponse{
									StreamedResponse: &extprocv3.StreamedBodyResponse{},
								},
							},
						},
					},
				},
			}, nil
		}

		slog.Debug("[streaming] request chunk decompressed",
			"route", ec.routeKey,
			"decompressed_bytes", len(chunk.Chunk),
			"end_of_stream", chunk.EndOfStream,
		)

		if chunk.EndOfStream {
			ec.requestBodyCtx.Body = &policy.Body{
				Content:     chunk.Chunk,
				EndOfStream: true,
				Present:     true,
			}
		}

		execResult, err := ec.server.executor.ExecuteStreamingRequestPolicies(
			ctx,
			ec.policyChain.Policies,
			ec.requestStreamContext,
			chunk,
			ec.policyChain.PolicySpecs,
			ec.sharedCtx.APIName,
			ec.routeKey,
			ec.policyChain.HasExecutionConditions,
			ec.requestStream.policySpans(),
		)
		if err != nil {
			return ec.handlePolicyError(ctx, err, "request_body_streaming"), nil
		}
		return TranslateStreamingRequestChunkAction(ctx, execResult, chunk, ec)
	}

	// Uncompressed (chunked): use the existing accumulation path.
	if len(chunk.Chunk) > 0 {
		ec.requestStreamAccumulator = append(ec.requestStreamAccumulator, chunk.Chunk...)
	}

	slog.Debug("[streaming] request chunk received",
		"route", ec.routeKey,
		"chunk_bytes", len(chunk.Chunk),
		"accumulated_bytes", len(ec.requestStreamAccumulator),
		"end_of_stream", chunk.EndOfStream,
	)

	shouldForceFlush := len(ec.requestStreamAccumulator) >= maxStreamAccumulatorSize
	if shouldForceFlush {
		slog.Warn("[streaming] request accumulator size limit exceeded, forcing flush",
			"route", ec.routeKey,
			"accumulated_bytes", len(ec.requestStreamAccumulator),
			"max_size", maxStreamAccumulatorSize,
		)
	}

	// Consult streaming policies to decide whether to flush now.
	// In FULL_DUPLEX_STREAMED mode an empty BodyResponse passes the chunk through unchanged,
	// so we must explicitly suppress it with an empty StreamedBodyResponse while accumulating.
	if !chunk.EndOfStream && !shouldForceFlush && ec.anyPolicyNeedsMoreRequestData(ec.requestStreamAccumulator) {
		slog.Debug("[streaming] accumulating — waiting for more request data",
			"route", ec.routeKey,
			"accumulated_bytes", len(ec.requestStreamAccumulator),
		)
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_RequestBody{
				RequestBody: &extprocv3.BodyResponse{
					Response: &extprocv3.CommonResponse{
						BodyMutation: &extprocv3.BodyMutation{
							Mutation: &extprocv3.BodyMutation_StreamedResponse{
								StreamedResponse: &extprocv3.StreamedBodyResponse{},
							},
						},
					},
				},
			},
		}, nil
	}

	ec.requestChunkIndex++
	flushChunk := &policy.StreamBody{
		Chunk:       ec.requestStreamAccumulator,
		EndOfStream: chunk.EndOfStream,
		Index:       ec.requestChunkIndex,
	}
	slog.Debug("[streaming] flushing accumulated request data to policies",
		"route", ec.routeKey,
		"flush_bytes", len(flushChunk.Chunk),
		"end_of_stream", flushChunk.EndOfStream,
	)
	ec.requestStreamAccumulator = nil

	// Populate requestBodyCtx.Body on the EOS flush so that buildResponseContexts
	// (called during processResponseHeaders) exposes the accumulated request payload
	// to response-phase policies via ResponseHeaderContext/ResponseContext/ResponseStreamContext.
	// In non-streaming mode processRequestBody always sets this field; the streaming
	// path must do the same so response phases never see a nil RequestBody.
	if flushChunk.EndOfStream {
		ec.requestBodyCtx.Body = &policy.Body{
			Content:     flushChunk.Chunk,
			EndOfStream: true,
			Present:     true,
		}
	}

	execResult, err := ec.server.executor.ExecuteStreamingRequestPolicies(
		ctx,
		ec.policyChain.Policies,
		ec.requestStreamContext,
		flushChunk,
		ec.policyChain.PolicySpecs,
		ec.sharedCtx.APIName,
		ec.routeKey,
		ec.policyChain.HasExecutionConditions,
		ec.requestStream.policySpans(),
	)
	if err != nil {
		ec.requestStreamAccumulator = nil
		return ec.handlePolicyError(ctx, err, "request_body_streaming"), nil
	}

	return TranslateStreamingRequestChunkAction(ctx, execResult, flushChunk, ec)
}

// suppressedRequestChunk emits nothing for this request chunk while keeping
// Envoy's FULL_DUPLEX_STREAMED accounting intact. In that mode an empty
// BodyResponse would pass the chunk through unchanged, so withholding data has
// to be spelled out as an empty StreamedBodyResponse.
func suppressedRequestChunk() *extprocv3.ProcessingResponse {
	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestBody{
			RequestBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					BodyMutation: &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_StreamedResponse{
							StreamedResponse: &extprocv3.StreamedBodyResponse{},
						},
					},
				},
			},
		},
	}
}

// suppressedResponseChunk is the response-side counterpart of suppressedRequestChunk.
func suppressedResponseChunk() *extprocv3.ProcessingResponse {
	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseBody{
			ResponseBody: &extprocv3.BodyResponse{
				Response: &extprocv3.CommonResponse{
					BodyMutation: &extprocv3.BodyMutation{
						Mutation: &extprocv3.BodyMutation_StreamedResponse{
							StreamedResponse: &extprocv3.StreamedBodyResponse{},
						},
					},
				},
			},
		},
	}
}

// processResponseHeaders processes response headers phase.
// Header policies (OnResponseHeaders) always execute here regardless of whether
// body is required. Body policies (OnResponseBody) execute separately at body phase.
func (ec *PolicyExecutionContext) processResponseHeaders(
	ctx context.Context,
	headers *extprocv3.HttpHeaders,
) (*extprocv3.ProcessingResponse, error) {
	ec.phase = phaseResponseHeaders
	if ec.policyChain == nil {
		// Either resolution was denied (in which case Envoy already received an
		// ImmediateResponse and should not be sending us response phases at all), or
		// a body callback that would have bound the chain never arrived. Pass the
		// response through untouched rather than dereferencing a nil chain.
		return ec.noChainPassThroughResponseHeaders(), nil
	}
	_, buildSpan := ec.server.tracer.Start(ctx, constants.SpanBuildResponseContext,
		trace.WithSpanKind(trace.SpanKindInternal))
	ec.buildResponseContexts(headers)
	buildSpan.End()

	// Reject here, at the last point an HTTP status can still be chosen: response
	// headers have not been forwarded downstream yet, so this becomes a clean 502
	// rather than a mid-stream reset. As on the request side, this only applies
	// when the chain actually inspects the response body.
	if ec.responseEncodingBlocksBodyPolicies() {
		return ec.rejectUnsupportedResponseEncoding(ctx), nil
	}

	// Detect streaming response: upgrade when chain supports streaming AND
	// upstream signals chunked/SSE AND body is coming (not EndOfStream).
	slog.Debug("[mode] response headers received — streaming detection",
		"route", ec.routeKey,
		"supports_response_streaming", ec.policyChain.SupportsResponseStreaming,
		"headers_end_of_stream", headers.EndOfStream,
		"streaming_headers_detected", isStreamingUpstreamResponse(ec.responseHeaderCtx.ResponseHeaders),
		"content_type", ec.responseHeaderCtx.ResponseHeaders.Get("content-type"),
		"transfer_encoding", ec.responseHeaderCtx.ResponseHeaders.Get("transfer-encoding"),
	)
	ec.isStreamingResponse = ec.responseStreamingEnabled(headers.EndOfStream)
	slog.Debug("[mode] streaming response decision",
		"route", ec.routeKey,
		"is_streaming_response", ec.isStreamingResponse,
	)

	// Decided before any response policy runs, which is what makes it usable: a
	// request-phase rejection ends the exchange and never reaches here, so an error status
	// at this point came from the upstream or the router.
	ec.noteUpstreamFault(ec.responseHeaderCtx.ResponseStatus)
	if ec.upstreamFault {
		// Buffered even when the upstream streams it: the streaming path runs the response
		// policies chunk by chunk, and the fault policies need the whole error body.
		ec.isStreamingResponse = false
		slog.DebugContext(ctx, "Response arrived already failing; skipping the response policies for the fault policies",
			"request_id", ec.requestID, "route_key", ec.routeKey,
			"status", ec.responseHeaderCtx.ResponseStatus,
			"code_details", ec.responseCodeDetails)
	}
	if ec.needsErrorBodyForFormatting() {
		// Buffered for the same reason as an upstream fault: the formatter needs the whole body.
		ec.isStreamingResponse = false
	}

	headerPols, headerSpecs := ec.responsePolicies()
	execResult, err := ec.server.executor.ExecuteResponseHeaderPolicies(
		ctx,
		headerPols,
		ec.responseHeaderCtx,
		headerSpecs,
		ec.sharedCtx.APIName,
		ec.routeKey,
		ec.policyChain.HasExecutionConditions,
	)
	if err != nil {
		return ec.handlePolicyError(ctx, err, "response_headers"), nil
	}

	// Propagate header mutations into the shared in-memory context so that body-phase
	// policies (OnResponseBody / OnResponseBodyChunk) observe the post-mutation headers.
	applyResponseHeaderMutations(ec.responseHeaderCtx.ResponseHeaders, execResult.Results)

	// A pass-through error is handed to the fault policies in the response-BODY phase, not
	// here, so the error body is available to them (runFaultPoliciesOnResponse). Attaching
	// fault policies requests the body for error responses so that phase runs for them.

	// For bodyless responses Envoy skips the ResponseBody ext_proc phase entirely.
	// Execute body policies inline now so they run on every response, receiving a nil body.
	if !execResult.ShortCircuited && ec.needsResponseBody() && ec.responseHasNoBody() {
		return ec.processResponseBodyForEmptyResponse(ctx, execResult)
	}

	if f, isFault := faultFromResponseHeaders(execResult); isFault {
		ec.handleFault(ctx, f)
	}
	_, translateSpan := ec.server.tracer.Start(ctx, constants.SpanTranslateActions,
		trace.WithSpanKind(trace.SpanKindInternal))
	resp, err := TranslateResponseHeaderActions(execResult, ec)
	translateSpan.End()
	if err != nil {
		return nil, err
	}

	return resp, nil
}

// processResponseBody processes response body phase
func (ec *PolicyExecutionContext) processResponseBody(
	ctx context.Context,
	body *extprocv3.HttpBody,
) (*extprocv3.ProcessingResponse, error) {
	ec.phase = phaseResponseBody
	if ec.policyChain == nil {
		return ec.noChainPassThroughResponseBody(), nil
	}

	// Defence in depth. processResponseHeaders already rejected this response, so
	// reaching the body phase with an undecodable encoding means the header-phase
	// guard was bypassed or removed. Fail the stream rather than fall through to
	// policies that would receive compressed bytes as if they were plaintext. Uses the same
	// predicate as the header phase so a response that phase deliberately let through (no
	// body to decode) is not failed here instead.
	if ec.responseEncodingBlocksBodyPolicies() {
		return nil, fmt.Errorf("response body phase reached with undecodable Content-Encoding; refusing to run body policies")
	}

	if ec.isStreamingResponse {
		slog.Debug("[body] routing to streaming response body handler",
			"route", ec.routeKey,
			"chunk_bytes", len(body.Body),
			"end_of_stream", body.EndOfStream,
		)
		return ec.processStreamingResponseBody(ctx, body)
	}
	slog.Debug("[body] routing to buffered response body handler",
		"route", ec.routeKey,
		"body_bytes", len(body.Body),
		"end_of_stream", body.EndOfStream,
	)

	if ec.needsResponseBody() {
		// Decompress body if Content-Encoding was set, so policies receive plain JSON.
		bodyContent := body.Body
		if ec.responseContentEncoding != "" {
			ec.responseContentEncoding = resolveEncodingFromBody(ec.responseContentEncoding, body.Body)
			decompressed, err := decompressBody(body.Body, ec.responseContentEncoding, ec.server.maxResponseDecompressedBytes)
			if err != nil {
				if errors.Is(err, ErrDecompressedTooLarge) {
					return nil, ec.responsePayloadTooLargeError(ctx, err, "response_body")
				}
				// As on the request side: a response that does not decode as its
				// declared encoding is rejected rather than handed to policies raw,
				// so a malformed upstream body cannot silently skip masking or
				// redaction on its way to the client.
				return ec.rejectUndecodableBody(ctx, err, "response_body",
					typev3.StatusCode_BadGateway, http.StatusBadGateway, "Bad Gateway"), nil
			}
			bodyContent = decompressed
		}

		// Update response context with body data
		ec.responseBodyCtx.ResponseBody = &policy.Body{
			Content:     bodyContent,
			EndOfStream: body.EndOfStream,
			Present:     true,
		}
		ec.captureResponse(bodyContent, body.EndOfStream)

		bodyPols, bodySpecs := ec.responsePolicies()
		execResult, err := ec.server.executor.ExecuteResponsePolicies(
			ctx,
			bodyPols,
			ec.responseBodyCtx,
			bodySpecs,
			ec.sharedCtx.APIName,
			ec.routeKey,
			ec.policyChain.HasExecutionConditions,
		)
		if err != nil {
			return ec.handlePolicyError(ctx, err, "response_body"), nil
		}
		rejected := responseRejectedByPolicy(execResult.Results)
		if responseStatusOverriddenByPolicy(execResult.Results) {
			ec.responseStatusOverridden = true
		}

		// All three shapes of failure a response can carry are possible here — an outright
		// replacement, a status-override rejection, and a pass-through error — so this is the
		// one call site that hands over more than a short-circuit. See faultFromResponseBody.
		ec.handleFault(ctx, faultFromResponseBody(execResult, rejected))
		return TranslateResponseBodyActions(execResult, ec)
	}

	if ec.genaiReadsResponseBody() {
		bodyContent := body.Body
		if ec.responseContentEncoding != "" {
			// Pin the deflate variant from the bytes, as the policy path does, without
			// changing the stored encoding: nothing else reads this response's body.
			encoding := resolveEncodingFromBody(ec.responseContentEncoding, body.Body)
			if decoded, err := decompressBody(body.Body, encoding, ec.server.maxResponseDecompressedBytes); err == nil {
				bodyContent = decoded
			}
		}
		ec.captureResponse(bodyContent, body.EndOfStream)
	}

	// Buffered only for the formatter (needsErrorBodyForFormatting): no policy runs, but the
	// failure goes through handleFault like any other.
	if ec.needsErrorBodyForFormatting() {
		ec.responseBodyCtx.ResponseBody = &policy.Body{
			Content:     body.Body,
			EndOfStream: body.EndOfStream,
			Present:     true,
		}
		execResult := &executor.ResponseExecutionResult{}
		ec.handleFault(ctx, faultFromResponseBody(execResult, false))
		return TranslateResponseBodyActions(execResult, ec)
	}

	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_ResponseBody{
			ResponseBody: &extprocv3.BodyResponse{},
		},
	}, nil
}

// processStreamingResponseBody handles streaming response body chunks
func (ec *PolicyExecutionContext) processStreamingResponseBody(
	ctx context.Context,
	body *extprocv3.HttpBody,
) (*extprocv3.ProcessingResponse, error) {
	// A policy previously terminated the stream. Envoy may still deliver buffered
	// upstream chunks after processing has been terminated. Keep suppressing them
	// while mirroring the upstream EndOfStream flag; Envoy's StreamedBodyResponse
	// contract does not permit us to invent an early EOS.
	if ec.streamTerminated {
		slog.Warn("[streaming] received upstream chunk after stream was already terminated; suppressing",
			"route", ec.routeKey,
			"chunk_bytes", len(body.Body),
			"end_of_stream", body.EndOfStream,
		)
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_ResponseBody{
				ResponseBody: &extprocv3.BodyResponse{
					Response: &extprocv3.CommonResponse{
						BodyMutation: &extprocv3.BodyMutation{
							Mutation: &extprocv3.BodyMutation_StreamedResponse{
								StreamedResponse: &extprocv3.StreamedBodyResponse{
									EndOfStream: body.EndOfStream,
								},
							},
						},
					},
				},
			},
		}, nil
	}

	// No response policy reads the body, so it is streamed for the GenAI span alone.
	if ec.genaiStreamsResponse() {
		return ec.captureStreamedResponse(body), nil
	}

	ec.responseChunkIndex++
	chunk := &policy.StreamBody{
		Chunk:       body.Body,
		EndOfStream: body.EndOfStream,
		Index:       ec.responseChunkIndex,
	}

	// Decompression is a transform applied BEFORE the shared accumulation logic
	// below, not a separate processing path. Policies must observe exactly the same
	// contract — same accumulation, same NeedsMoreResponseData consultation —
	// whether or not the upstream compressed the response. When this was a second
	// path that fed chunks straight to policies, NeedsMoreResponseData was never
	// called on a compressed response, so any policy relying on it (the documented
	// SDK hook for cross-chunk buffering) worked on plaintext and silently degraded
	// on gzip: word-count/sentence-count guardrails evaluated isolated fragments
	// instead of assembled content, and content-rewriting policies never saw a
	// placeholder that straddled a chunk boundary.
	// As on the request path: an empty non-terminal chunk is no evidence of the
	// deflate variant, and the decoder cannot be swapped once running — so defer
	// building it until a chunk actually carries bytes. A terminal empty chunk is
	// still decoded, so a zero-byte body under a declared Content-Encoding is
	// rejected here rather than forwarded as one no policy could read.
	if ec.responseContentEncoding != "" &&
		(len(chunk.Chunk) > 0 || chunk.EndOfStream || ec.responseStreamDecomp != nil || len(ec.responseDeflatePending) > 0) {
		if ec.responseStreamDecomp == nil {
			// Pin the deflate variant before the decoder for it is built — the
			// decoder cannot be swapped once running. As on the request path, a
			// one-byte first chunk carries too little evidence, so hold the leading
			// bytes back until deflateVariantProbeBytes have arrived.
			ec.responseDeflatePending = append(ec.responseDeflatePending, chunk.Chunk...)
			if needsMoreDeflateVariantEvidence(ec.responseContentEncoding, ec.responseDeflatePending, chunk.EndOfStream) {
				return suppressedResponseChunk(), nil
			}
			chunk.Chunk = ec.responseDeflatePending
			ec.responseDeflatePending = nil
			ec.responseContentEncoding = resolveEncodingFromBody(ec.responseContentEncoding, chunk.Chunk)
			ec.responseStreamDecomp = newStreamDecompressor(ec.responseContentEncoding, ec.server.maxResponseDecompressedBytes)
		}
		decompressed, err := ec.responseStreamDecomp.FeedChunk(chunk.Chunk, chunk.EndOfStream)
		if err != nil {
			// Failing the ext_proc stream makes Envoy reset the response; suppressing
			// until upstream EOS would turn the failure into a successful truncated body.
			slog.Warn("[streaming] per-chunk response decompression error; failing stream closed",
				"request_id", ec.requestID,
				"encoding", ec.responseContentEncoding,
				"error", err,
			)
			ec.responseStreamDecomp.Close()
			ec.responseStreamDecomp = nil
			if errors.Is(err, ErrDecompressedTooLarge) {
				return nil, ec.responsePayloadTooLargeError(ctx, err, "response_body_streaming")
			}
			return nil, fmt.Errorf("streaming upstream response decompression failed: %w", err)
		}
		chunk.Chunk = decompressed

		slog.Debug("[streaming] response chunk decompressed",
			"route", ec.routeKey,
			"decompressed_bytes", len(chunk.Chunk),
			"end_of_stream", chunk.EndOfStream,
		)
	}

	ec.captureResponse(chunk.Chunk, chunk.EndOfStream)
	if len(chunk.Chunk) > 0 {
		ec.streamAccumulator = append(ec.streamAccumulator, chunk.Chunk...)
	}

	// Nothing to hand policies yet. For a compressed stream this is the common
	// case: the decoder needs more input before it can emit a block. Forwarding an
	// empty streamed response keeps Envoy's chunk accounting intact.
	if len(ec.streamAccumulator) == 0 && !chunk.EndOfStream {
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_ResponseBody{
				ResponseBody: &extprocv3.BodyResponse{
					Response: &extprocv3.CommonResponse{
						BodyMutation: &extprocv3.BodyMutation{
							Mutation: &extprocv3.BodyMutation_StreamedResponse{
								StreamedResponse: &extprocv3.StreamedBodyResponse{},
							},
						},
					},
				},
			},
		}, nil
	}

	slog.Debug("[streaming] response chunk received",
		"route", ec.routeKey,
		"chunk_bytes", len(chunk.Chunk),
		"accumulated_bytes", len(ec.streamAccumulator),
		"encoding", ec.responseContentEncoding,
		"end_of_stream", chunk.EndOfStream,
	)

	shouldForceFlush := len(ec.streamAccumulator) >= maxStreamAccumulatorSize
	if shouldForceFlush {
		slog.Warn("[streaming] response accumulator size limit exceeded, forcing flush",
			"route", ec.routeKey,
			"accumulated_bytes", len(ec.streamAccumulator),
			"max_size", maxStreamAccumulatorSize,
		)
	}

	// Consult streaming policies to decide whether to flush now.
	if !chunk.EndOfStream && !shouldForceFlush && ec.anyPolicyNeedsMoreResponseData(ec.streamAccumulator) {
		slog.Debug("[streaming] accumulating — waiting for more response data",
			"route", ec.routeKey,
			"accumulated_bytes", len(ec.streamAccumulator),
		)
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_ResponseBody{
				ResponseBody: &extprocv3.BodyResponse{
					Response: &extprocv3.CommonResponse{
						BodyMutation: &extprocv3.BodyMutation{
							Mutation: &extprocv3.BodyMutation_StreamedResponse{
								StreamedResponse: &extprocv3.StreamedBodyResponse{},
							},
						},
					},
				},
			},
		}, nil
	}

	ec.responseChunkIndex++
	flushChunk := &policy.StreamBody{
		Chunk:       ec.streamAccumulator,
		EndOfStream: chunk.EndOfStream,
		Index:       ec.responseChunkIndex,
	}
	slog.Debug("[streaming] flushing accumulated response data to policies",
		"route", ec.routeKey,
		"flush_bytes", len(flushChunk.Chunk),
		"end_of_stream", flushChunk.EndOfStream,
	)
	ec.streamAccumulator = nil

	execResult, err := ec.server.executor.ExecuteStreamingResponsePolicies(
		ctx,
		ec.policyChain.Policies,
		ec.responseStreamContext,
		flushChunk,
		ec.policyChain.PolicySpecs,
		ec.sharedCtx.APIName,
		ec.routeKey,
		ec.policyChain.HasExecutionConditions,
		ec.responseStream.policySpans(),
	)
	if err != nil {
		ec.streamAccumulator = nil
		ec.handleFault(ctx, faultFromStream(err, nil))
		// NOTE: Mid-stream error — response headers and any previously flushed chunks
		// are already committed to the downstream client. The ImmediateResponse
		// returned by handlePolicyError is silently ignored by Envoy in
		// FULL_DUPLEX_STREAMED mode; Envoy will abort the HTTP/2 stream with a
		// RESET_STREAM. The client sees an abrupt connection close, not a structured
		// HTTP error response. There is no recovery path once streaming has started.
		return ec.handlePolicyError(ctx, err, "response_body_streaming"), nil
	}

	if execResult.StreamTerminated {
		ec.streamTerminated = true
		if isFault, declared := streamTerminationIsFault(execResult.FinalAction); isFault {
			ec.handleFault(ctx, faultFromStream(nil, declared))
		}
	}
	return TranslateStreamingResponseChunkAction(ctx, execResult, flushChunk, ec)
}

// ─── Context builders ────────────────────────────────────────────────────────

// metadataBodyResolved is the SharedContext.Metadata key set to true when a resolver bound an
// operation for the request: its body has been read, and the facts from that parse are in
// ResolutionAttributes. Policies read it to decide whether to parse the body themselves, so the
// key is a contract with them - the MCP policies in the policy hub declare the same string.
const metadataBodyResolved = "bodyResolved"

// applyBoundResolution records the outcome of binding a chain: on the execution
// context for logs, metrics and spans, and on the shared policy context so the
// chain's own policies can see which operation they are running for.
//
// Every binding path funnels through here — the header-phase static and
// body-reading paths in extproc.go and the deferred path in resolution.go — rather
// than each assigning the fields it happens to know about. That is what keeps the
// three in step: a policy reading SharedContext.ResolvedOperation and an operator
// reading resolver.operation off a span are looking at the same value, whichever
// phase bound the chain.
//
// It is deliberately a no-op for the API kinds that shipped before Agent: their
// routes are directly resolved, so BoundResolution.Operation is empty and its
// Attributes nil, and both fields stay at their zero values rather than being
// filled with something derived from the route (which OperationPath already
// carries).
//
// The shared context exists by the time this runs on every path: the static and
// body-reading paths call it immediately after newBoundExecutionContext, which
// builds the contexts, and the deferred path binds at the request-body callback,
// long after the header callback built them. A nil check keeps a future caller
// that reorders that from panicking rather than from being silently wrong.
func (ec *PolicyExecutionContext) applyBoundResolution(bound resolver.BoundResolution) {
	ec.operation = bound.Operation
	ec.resolutionAttributes = bound.Attributes

	if ec.sharedCtx == nil {
		return
	}
	ec.sharedCtx.ResolvedOperation = bound.Operation
	// Published in Metadata rather than as another first-class field: a policy may run on an
	// older engine that never writes it, and an absent key reads as "no resolver" on every
	// engine version without a new SDK field to depend on.
	if bound.Operation != "" && ec.sharedCtx.Metadata != nil {
		ec.sharedCtx.Metadata[metadataBodyResolved] = true
	}
	// Handed over by reference, not copied. Wrapping is what puts the map out of a
	// policy's reach — policy.ResolutionAttributes exposes no mutation path — so
	// there is nothing left for a per-request copy to defend against, and the
	// request path pays no allocation for the guarantee. It matters because a route
	// resolved at ingest shares one map across every request on it.
	ec.sharedCtx.ResolutionAttributes = policy.NewResolutionAttributes(bound.Attributes)
}

// buildRequestContexts converts Envoy request headers into per-phase context objects.
// Both requestHeaderCtx and requestBodyCtx are initialized here; requestBodyCtx.Body
// is populated later in processRequestBody when body data arrives.
func (ec *PolicyExecutionContext) buildRequestContexts(headers *extprocv3.HttpHeaders, routeMetadata RouteMetadata) {
	headersMap := make(map[string][]string)
	var path, method, authority, scheme, requestID string

	if headers.Headers != nil {
		for _, header := range headers.Headers.GetHeaders() {
			key := header.Key
			value := string(header.RawValue)
			headersMap[key] = append(headersMap[key], value)

			switch key {
			case ":path":
				path = value
			case ":method":
				method = value
			case ":authority":
				authority = value
			case ":scheme":
				scheme = value
			case "x-request-id":
				if requestID == "" {
					requestID = value
				}
			case "content-encoding":
				// Only encodings the kernel can round-trip are recorded; anything
				// else is flagged so the request is rejected outright before any
				// body policy runs (see rejectUnsupportedRequestEncoding).
				//
				// This value is chosen by the caller, so treating an unrecognised
				// one as "no encoding" would be a policy bypass primitive: the body
				// would reach policies as opaque compressed bytes, match nothing,
				// and be forwarded to the upstream unchanged — guardrails, content
				// moderation and schema validation all silently skipped by setting
				// a header. Content codings are case-insensitive tokens
				// (RFC 9110 §8.4.1), so normalise before matching or "GZIP" alone
				// would take that path.
				encoding := strings.ToLower(strings.TrimSpace(value))
				if isRecompressibleEncoding(encoding) {
					ec.requestContentEncoding = encoding
				} else if encoding != "" && encoding != encodingIdentity {
					ec.requestEncodingUnsupported = true
				}
			}
		}
	}

	if requestID == "" {
		requestID = uuid.New().String()
	}

	sharedCtx := &policy.SharedContext{
		RequestID:     requestID,
		ProjectID:     routeMetadata.ProjectID,
		AgentID:       routeMetadata.AgentID,
		EnvironmentID: routeMetadata.EnvironmentID,
		APIId:         routeMetadata.APIId,
		APIName:       routeMetadata.APIName,
		APIVersion:    routeMetadata.APIVersion,
		APIKind:       policy.APIKind(routeMetadata.APIKind),
		APIContext:    routeMetadata.Context,
		OperationPath: routeMetadata.OperationPath,
		Metadata:      make(map[string]interface{}),
	}
	if routeMetadata.TemplateHandle != "" {
		sharedCtx.Metadata["template_handle"] = routeMetadata.TemplateHandle
	}
	if routeMetadata.ProviderName != "" {
		sharedCtx.Metadata["provider_name"] = routeMetadata.ProviderName
	}

	ec.sharedCtx = sharedCtx
	ec.requestID = requestID

	wrappedHeaders := policy.NewHeaders(headersMap)

	// Capture a snapshot of the downstream (client) headers before any policy
	// mutation. Header-phase policies mutate wrappedHeaders in
	// place, so body/stream-phase validators need this pristine copy to inspect
	// what the client actually sent.
	ec.downstreamHeaders = cloneHeaders(wrappedHeaders)
	downstream := &policy.DownstreamContext{Request: &policy.DownstreamRequest{
		Headers:   ec.downstreamHeaders,
		Path:      path,
		Method:    method,
		Authority: authority,
		Scheme:    scheme,
	}}

	ec.clientPath = path
	ec.requestHeaderCtx = &policy.RequestHeaderContext{
		SharedContext: sharedCtx,
		Headers:       wrappedHeaders,
		Path:          path,
		Method:        method,
		Authority:     authority,
		Scheme:        scheme,
		Vhost:         routeMetadata.Vhost,
		Downstream:    downstream,
		Upstream:      toRequestUpstream(ec.defaultUpstream),
	}

	// requestBodyCtx shares the same shared context and headers; Body is set later.
	ec.requestHeadersEndOfStream = headers.EndOfStream
	var bodyEOS *policy.Body
	if headers.EndOfStream {
		bodyEOS = &policy.Body{EndOfStream: true}
	}
	ec.requestBodyCtx = &policy.RequestContext{
		SharedContext: sharedCtx,
		Headers:       wrappedHeaders,
		Body:          bodyEOS,
		Path:          path,
		Method:        method,
		Authority:     authority,
		Scheme:        scheme,
		Vhost:         routeMetadata.Vhost,
		UpstreamInfo:  ec.defaultUpstream,
		Downstream:    downstream,
		Upstream:      toRequestUpstream(ec.defaultUpstream),
	}

	// Build the streaming context once; reused across all chunks for this request.
	ec.requestStreamContext = &policy.RequestStreamContext{
		SharedContext: sharedCtx,
		Headers:       wrappedHeaders,
		Path:          path,
		Method:        method,
		Authority:     authority,
		Scheme:        scheme,
		Vhost:         routeMetadata.Vhost,
		Downstream:    downstream,
		Upstream:      toRequestUpstream(ec.defaultUpstream),
	}

	// Detect request streaming at context-build time while headers are available.
	// Only enable streaming when the client actually sends a streaming body
	// (chunked transfer encoding or SSE content type).
	// Compressed requests are allowed into the streaming path — the body is
	// decompressed before policies run and recompressed before forwarding to
	// the upstream, preserving the original Content-Encoding header.
	//
	// A route whose chain is selected at the body phase never streams the request:
	// the resolver needs the whole body buffered before the chain even exists, so
	// there is no chain to ask about streaming support and the mode is fixed to
	// BUFFERED.
	if ec.policyChain != nil && ec.policyChain.SupportsRequestStreaming && isStreamingClientRequest(wrappedHeaders) {
		ec.isStreamingRequest = true
	}
}

// buildResponseContexts converts Envoy response headers and stored request state into
// per-phase response context objects. All three response contexts share the same
// ResponseHeaders instance so that mutations applied by header-phase policies are
// immediately visible to body-phase policies.
func (ec *PolicyExecutionContext) buildResponseContexts(headers *extprocv3.HttpHeaders) {
	responseHeadersMap := make(map[string][]string)
	var responseStatus int

	if headers.Headers != nil {
		for _, header := range headers.Headers.GetHeaders() {
			key := header.Key
			value := string(header.RawValue)
			responseHeadersMap[key] = append(responseHeadersMap[key], value)

			switch key {
			case ":status":
				// Convert status string to int
				_, err := fmt.Sscanf(value, "%d", &responseStatus)
				if err != nil {
					slog.Warn("Failed to parse response status code",
						"request_id", ec.requestID,
						"status_value", value,
						"error", err,
					)
				}
			case "content-encoding":
				// Only encodings the kernel can actually decompress AND re-compress
				// are recorded. Anything else is flagged and the response is rejected
				// at the header phase when the chain requires the body — the
				// decompressor would otherwise hand policies raw compressed bytes, so
				// a content-rewriting policy silently matches nothing (pii-masking-regex
				// delivering "[EMAIL_0000]" to the client instead of restoring it, with
				// no error anywhere).
				//
				// Content codings are case-insensitive tokens (RFC 9110 §8.4.1), so
				// normalise before matching — the decompressor/compressor switches are
				// lowercase-only and would otherwise miss a "GZIP" response.
				encoding := strings.ToLower(strings.TrimSpace(value))
				if isRecompressibleEncoding(encoding) {
					ec.responseContentEncoding = encoding
				} else if encoding != "" && encoding != encodingIdentity {
					ec.responseEncodingUnsupported = true
				}
			}
		}
	}

	responseHeaders := policy.NewHeaders(responseHeadersMap)

	// Downstream snapshot: reuse the request-time snapshot built in
	// buildRequestContexts, which already carries the pristine client headers
	// (ec.downstreamHeaders) plus path/method/authority/scheme. Reusing it —
	// rather than rebuilding from headers alone — keeps the response path's
	// scalar fields populated and guarantees no drift from the request phase.
	downstream := ec.requestHeaderCtx.Downstream

	// Upstream: the route's resolved upstream target plus a snapshot of the
	// original upstream response headers, captured before any response-header
	// policy mutation.
	upstream := toResponseUpstream(ec.defaultUpstream, cloneHeaders(responseHeaders), responseStatus)

	ec.responseHeaderCtx = &policy.ResponseHeaderContext{
		SharedContext:   ec.sharedCtx,
		RequestHeaders:  ec.requestHeaderCtx.Headers,
		RequestBody:     ec.requestBodyCtx.Body,
		RequestPath:     ec.requestHeaderCtx.Path,
		RequestMethod:   ec.requestHeaderCtx.Method,
		ResponseHeaders: responseHeaders,
		ResponseStatus:  responseStatus,
		Downstream:      downstream,
		Upstream:        upstream,
	}

	ec.responseHeadersEndOfStream = headers.EndOfStream
	var responseBodyEOS *policy.Body
	if headers.EndOfStream {
		responseBodyEOS = &policy.Body{EndOfStream: true}
	}
	ec.responseBodyCtx = &policy.ResponseContext{
		SharedContext:   ec.sharedCtx,
		RequestHeaders:  ec.requestHeaderCtx.Headers,
		RequestBody:     ec.requestBodyCtx.Body,
		RequestPath:     ec.requestHeaderCtx.Path,
		RequestMethod:   ec.requestHeaderCtx.Method,
		ResponseHeaders: responseHeaders,
		ResponseBody:    responseBodyEOS,
		ResponseStatus:  responseStatus,
		Downstream:      downstream,
		Upstream:        upstream,
	}

	// Build the streaming context once; reused across all chunks for this response.
	ec.responseStreamContext = &policy.ResponseStreamContext{
		SharedContext:   ec.sharedCtx,
		RequestHeaders:  ec.requestHeaderCtx.Headers,
		RequestBody:     ec.requestBodyCtx.Body,
		RequestPath:     ec.requestHeaderCtx.Path,
		RequestMethod:   ec.requestHeaderCtx.Method,
		ResponseHeaders: responseHeaders,
		ResponseStatus:  responseStatus,
		Downstream:      downstream,
		Upstream:        upstream,
	}
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// isStreamingClientRequest detects if the client request indicates a streaming
// body based on transfer-encoding: chunked or content-type: text/event-stream.
func isStreamingClientRequest(headers *policy.Headers) bool {
	if teValues := headers.Get("transfer-encoding"); len(teValues) > 0 {
		if strings.Contains(strings.ToLower(teValues[0]), "chunked") {
			return true
		}
	}
	if ctValues := headers.Get("content-type"); len(ctValues) > 0 {
		if strings.HasPrefix(strings.ToLower(ctValues[0]), "text/event-stream") {
			return true
		}
	}
	return false
}

// isStreamingUpstreamResponse detects if the upstream response is a streaming
// response based on transfer-encoding: chunked or content-type: text/event-stream.
func isStreamingUpstreamResponse(headers *policy.Headers) bool {
	if teValues := headers.Get("transfer-encoding"); len(teValues) > 0 {
		if strings.Contains(strings.ToLower(teValues[0]), "chunked") {
			return true
		}
	}
	return isServerSentEventResponse(headers)
}

// isServerSentEventResponse reports whether the upstream response is an SSE stream.
//
// This is the *positive* streaming signal, as distinct from the chunked heuristic above:
// chunked is a transfer framing that an ordinary unary response can perfectly well use —
// a JSON error body is often chunked — whereas text/event-stream says the response is a
// stream of events and nothing else. An operation that declares itself streaming is held
// to this signal, so a chunked JSON error on such an operation is treated as the unary
// response it is.
func isServerSentEventResponse(headers *policy.Headers) bool {
	if ctValues := headers.Get("content-type"); len(ctValues) > 0 {
		if strings.HasPrefix(strings.ToLower(ctValues[0]), "text/event-stream") {
			return true
		}
	}
	return false
}

// responseStreamingEnabled reports whether the response body should be processed in
// streaming (FULL_DUPLEX_STREAMED) mode. This is the single source of truth: it decides
// both the ModeOverride sent to Envoy (getModeOverride) and which body-phase handler runs
// (processResponseBody), so the two can never disagree. Callable only once
// responseHeaderCtx has been populated (i.e. from processResponseHeaders).
func (ec *PolicyExecutionContext) responseStreamingEnabled(endOfStream bool) bool {
	// A streamed LLM response that no response policy reads still streams when the engine
	// reads it for the GenAI span, rather than being buffered on the span's account.
	if !(ec.policyChain.SupportsResponseStreaming || ec.genaiStreamsResponse()) || endOfStream {
		return false
	}
	if !isStreamingUpstreamResponse(ec.responseHeaderCtx.ResponseHeaders) {
		return false
	}
	// MCP is kept buffered: when an upstream MCP server sends a Transfer-Encoding: chunked
	// response with an empty body, Envoy does not deliver the body phase to the policy
	// engine in FULL_DUPLEX_STREAMED mode.
	if ec.sharedCtx != nil && ec.sharedCtx.APIKind == policy.APIKindMCP {
		return false
	}
	return true
}

// cloneHeaders returns an independent copy of h — both the map and every
// value slice — so it survives in-place mutation of the source headers. Built on
// the SDK's public GetAll() (which already deep-copies) so no policy-facing
// surface is added for this kernel-only concern. Used to snapshot the original
// downstream/upstream headers before policy mutation.
func cloneHeaders(h *policy.Headers) *policy.Headers {
	return policy.NewHeaders(h.GetAll())
}

// toRequestUpstream maps the internal wire UpstreamInfo to the request-phase SDK
// type surfaced to policies. Returns nil when no upstream is resolved so the
// context field is left unset (older gateways / no route upstream).
//
// Name is intentionally left unset: the internal Envoy cluster name must
// not be exposed here, and the wire UpstreamInfo carries no user-facing name.
// Policies that still need the raw cluster name can read the deprecated
// RequestContext.UpstreamInfo field.
func toRequestUpstream(info *policyenginev1.UpstreamInfo) *policy.UpstreamRequestContext {
	if info == nil {
		return nil
	}
	return &policy.UpstreamRequestContext{
		URL:      info.URL,
		BasePath: info.BasePath,
	}
}

// toResponseUpstream maps the internal wire UpstreamInfo plus the upstream
// response header snapshot to the response-phase SDK type. The UpstreamResponseContext
// is always built (the response came from an upstream), with the identity fields
// filled only when info is available. Name is left unset for the same
// reason as toRequestUpstream — the cluster name is not exposed here.
func toResponseUpstream(info *policyenginev1.UpstreamInfo, respHeaders *policy.Headers, statusCode int) *policy.UpstreamResponseContext {
	us := &policy.UpstreamResponseContext{
		Response: &policy.UpstreamResponse{Headers: respHeaders, StatusCode: statusCode},
	}
	if info != nil {
		us.URL = info.URL
		us.BasePath = info.BasePath
	}
	return us
}

// applyRequestHeaderMutations applies RequestHeaderAction mutations from all policy
// results into the shared in-memory Headers object so that body-phase policies see
// the post-mutation state of the request headers.
//
// requestHeaderCtx, requestBodyCtx, and requestStreamContext all point to the same
// *Headers instance, so one in-place update covers all three.
func applyRequestHeaderMutations(headers *policy.Headers, results []executor.RequestHeaderPolicyResult) {
	values := headers.UnsafeInternalValues()
	for _, pr := range results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.UpstreamRequestHeaderModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			values[strings.ToLower(k)] = []string{v}
		}
		for _, k := range mods.HeadersToRemove {
			delete(values, strings.ToLower(k))
		}
	}
}

// syncRequestPseudoHeaders reads :path, :method, :authority, and :scheme from the
// shared request Headers (which may have been mutated by header-phase policies) and
// writes the updated values back into the explicit fields of requestHeaderCtx,
// requestBodyCtx, and requestStreamContext. This keeps the separate struct fields
// in sync with the Headers map so that body/stream-phase policies observe a
// consistent view of the request.
func (ec *PolicyExecutionContext) syncRequestPseudoHeaders() {
	values := ec.requestHeaderCtx.Headers.UnsafeInternalValues()
	if v := values[":path"]; len(v) > 0 {
		ec.requestHeaderCtx.Path = v[0]
		ec.requestBodyCtx.Path = v[0]
		ec.requestStreamContext.Path = v[0]
	}
	if v := values[":method"]; len(v) > 0 {
		ec.requestHeaderCtx.Method = v[0]
		ec.requestBodyCtx.Method = v[0]
		ec.requestStreamContext.Method = v[0]
	}
	if v := values[":authority"]; len(v) > 0 {
		ec.requestHeaderCtx.Authority = v[0]
		ec.requestBodyCtx.Authority = v[0]
		ec.requestStreamContext.Authority = v[0]
	}
	if v := values[":scheme"]; len(v) > 0 {
		ec.requestHeaderCtx.Scheme = v[0]
		ec.requestBodyCtx.Scheme = v[0]
		ec.requestStreamContext.Scheme = v[0]
	}
}

// applyResponseHeaderMutations applies ResponseHeaderAction mutations from all policy
// results into the shared in-memory Headers object so that body-phase policies see
// the post-mutation state of the response headers.
//
// responseHeaderCtx, responseBodyCtx, and responseStreamContext all point to the same
// *Headers instance, so one in-place update covers all three.
func applyResponseHeaderMutations(headers *policy.Headers, results []executor.ResponseHeaderPolicyResult) {
	values := headers.UnsafeInternalValues()
	for _, pr := range results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		mods, ok := pr.Action.(policy.DownstreamResponseHeaderModifications)
		if !ok {
			continue
		}
		for k, v := range mods.HeadersToSet {
			values[strings.ToLower(k)] = []string{v}
		}
		for _, k := range mods.HeadersToRemove {
			delete(values, strings.ToLower(k))
		}
	}
}

// anyPolicyNeedsMoreRequestData returns true if any streaming request policy that
// would actually execute (enabled and condition met) is not yet ready to process
// the accumulated bytes.
func (ec *PolicyExecutionContext) anyPolicyNeedsMoreRequestData(accumulated []byte) bool {
	specs := ec.policyChain.PolicySpecs
	celEval := ec.server.executor.GetCELEvaluator()
	for i, pol := range ec.policyChain.Policies {
		spec := specs[i]
		if !spec.Enabled {
			continue
		}
		if ec.policyChain.HasExecutionConditions && spec.ExecutionCondition != nil && *spec.ExecutionCondition != "" {
			if celEval != nil {
				conditionMet, err := celEval.EvaluateStreamingRequestCondition(*spec.ExecutionCondition, ec.requestStreamContext)
				if err == nil && !conditionMet {
					continue
				}
				// On error: fall through and treat as condition met (conservative)
			}
		}
		if sp, ok := pol.(policy.StreamingRequestPolicy); ok {
			if sp.NeedsMoreRequestData(accumulated) {
				return true
			}
		}
	}
	return false
}

// anyPolicyNeedsMoreResponseData returns true if any streaming response policy that
// would actually execute (enabled and condition met) is not yet ready to process
// the accumulated bytes.
func (ec *PolicyExecutionContext) anyPolicyNeedsMoreResponseData(accumulated []byte) bool {
	specs := ec.policyChain.PolicySpecs
	celEval := ec.server.executor.GetCELEvaluator()
	for i, pol := range ec.policyChain.Policies {
		spec := specs[i]
		if !spec.Enabled {
			continue
		}
		if ec.policyChain.HasExecutionConditions && spec.ExecutionCondition != nil && *spec.ExecutionCondition != "" {
			if celEval != nil {
				conditionMet, err := celEval.EvaluateStreamingResponseCondition(*spec.ExecutionCondition, ec.responseStreamContext)
				if err == nil && !conditionMet {
					continue
				}
				// On error: fall through and treat as condition met (conservative)
			}
		}
		if sp, ok := pol.(policy.StreamingResponsePolicy); ok {
			needs := sp.NeedsMoreResponseData(accumulated)
			slog.Debug("[streaming] NeedsMoreResponseData",
				"route", ec.routeKey,
				"policy", spec.Name,
				"accumulated_bytes", len(accumulated),
				"needs_more", needs,
			)
			if needs {
				return true
			}
		}
	}
	return false
}

// withUpstreamRedirectHook returns ctx with the hook that shows later request policies the
// upstream an earlier policy redirected the request to (UpstreamName).
//
// Only a route whose upstream definitions carry their URLs gets the hook: the model
// endpoint, where a Model's route job picks the provider and a policy after it — a SigV4
// signer, which signs for the host and path the request goes to — must see that provider
// rather than the route's default. Every other route's policies see exactly what they did.
func (ec *PolicyExecutionContext) withUpstreamRedirectHook(ctx context.Context) context.Context {
	if len(ec.upstreamDefinitionURLs) == 0 {
		return ctx
	}
	return executor.WithUpstreamRedirectHook(ctx, ec.noteUpstreamRedirect)
}

// noteBackendRedirect makes the Backend a header policy routed the request to the upstream the
// body-phase policies see. Its URL is set only for a templated Backend, whose key chose one host;
// a fixed Backend's endpoints share its base path but have no single URL.
func (ec *PolicyExecutionContext) noteBackendRedirect(info policyenginev1.UpstreamInfo) {
	if ec.requestBodyCtx != nil {
		ec.requestBodyCtx.UpstreamInfo = &info
		ec.requestBodyCtx.Upstream = toRequestUpstream(&info)
	}
	if ec.requestStreamContext != nil {
		ec.requestStreamContext.Upstream = toRequestUpstream(&info)
	}
}

// noteRouteDefault shows later request policies the route's own upstream again, as the request
// contexts were built. A header policy's choice of an upstream definition is shown as soon as it
// is made (noteUpstreamRedirect); when a later header policy replaces it with a Backend that does
// not resolve, the request is not routed to that definition, so body policies must not see it.
// The header view is reset too: a fault policy reads it when the body view is empty, as it is when
// the route's own Backend was missing at binding (faultUpstream).
func (ec *PolicyExecutionContext) noteRouteDefault() {
	if ec.requestHeaderCtx != nil {
		ec.requestHeaderCtx.Upstream = toRequestUpstream(ec.defaultUpstream)
	}
	if ec.requestBodyCtx != nil {
		ec.requestBodyCtx.UpstreamInfo = ec.defaultUpstream
		ec.requestBodyCtx.Upstream = toRequestUpstream(ec.defaultUpstream)
	}
	if ec.requestStreamContext != nil {
		ec.requestStreamContext.Upstream = toRequestUpstream(ec.defaultUpstream)
	}
}

// noteHeaderBackendChoice shows the body policies of a bodyless request, and of a chain bound at
// the body callback, the Backend its header policies routed it to. Those body policies run before
// the header phase is translated, so without this they would still see the route's own upstream,
// while the body policies of any other request with a body see the Backend
// (TranslateRequestHeaderActions). An upstream definition a header policy chose is already shown,
// by the redirect hook. A Backend that does not resolve shows the route's own upstream again: a
// body policy may still choose another target, and translation then fails closed if none does.
func (ec *PolicyExecutionContext) noteHeaderBackendChoice(result *executor.RequestHeaderExecutionResult) {
	var directive upstreamRedirectDirective
	for _, pr := range result.Results {
		if pr.Skipped || pr.Action == nil {
			continue
		}
		if mods, ok := pr.Action.(policy.UpstreamRequestHeaderModifications); ok {
			directive.set(mods.UpstreamName, mods.BackendName, mods.BackendClusterName, mods.BackendKey)
		}
	}
	if directive = directive.settle(ec); directive.backend == nil {
		return
	}
	if redirect, ok, err := resolveUpstreamRedirect(ec, directive); err == nil && ok {
		ec.noteBackendRedirect(redirect.info)
	} else {
		ec.noteRouteDefault()
	}
}

// noteUpstreamRedirect makes the named upstream definition the upstream every later request
// policy sees: its URL and base path, as the route's config gives them. A name the route does
// not know changes nothing, and routing then falls back exactly as it always has.
func (ec *PolicyExecutionContext) noteUpstreamRedirect(name string) {
	url, known := ec.upstreamDefinitionURLs[name]
	if !known {
		return
	}
	// A directive that names only an upstream definition never fails closed; err is set only
	// for a Backend.
	r, ok, err := resolveUpstreamRedirect(ec, upstreamRedirectDirective{name: &name})
	if !ok || err != nil {
		return
	}
	info := r.info
	info.URL = url
	if ec.requestHeaderCtx != nil {
		ec.requestHeaderCtx.Upstream = toRequestUpstream(&info)
	}
	if ec.requestBodyCtx != nil {
		ec.requestBodyCtx.UpstreamInfo = &info
		ec.requestBodyCtx.Upstream = toRequestUpstream(&info)
	}
	if ec.requestStreamContext != nil {
		ec.requestStreamContext.Upstream = toRequestUpstream(&info)
	}
}
