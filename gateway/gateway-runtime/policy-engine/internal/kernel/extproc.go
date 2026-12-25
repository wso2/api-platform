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
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"runtime/debug"
	"strings"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	extprocconfigv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/filters/http/ext_proc/v3"
	extprocv3 "github.com/envoyproxy/go-control-plane/envoy/service/ext_proc/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
	grpccodes "google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/correlation"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/constants"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/executor"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/faultformat"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/genai"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/registry"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/tracing"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	policyenginev1 "github.com/wso2/api-platform/sdk/core/policyengine"
)

// responseForLog writes a response for the debug log by names and sizes only. A header's value can be
// a secret a caller sent or one the gateway holds, a body is the caller's own content, and dynamic
// metadata holds what policies worked out from both, so none of them is written: a header shows its
// name, a body its size, and metadata is left out.
func responseForLog(resp *extprocv3.ProcessingResponse) string {
	masked := proto.Clone(resp).(*extprocv3.ProcessingResponse)
	maskForLog(masked.ProtoReflect())
	return prototext.Format(masked)
}

// maskForLog walks a message and its sub-messages, whichever phase's response it is.
func maskForLog(m protoreflect.Message) {
	if h, ok := m.Interface().(*corev3.HeaderValue); ok {
		h.Value, h.RawValue = "***", nil
		return
	}
	var bodies, left []protoreflect.FieldDescriptor
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.Name() == "dynamic_metadata":
			left = append(left, fd)
		case fd.Name() == "body" && (fd.Kind() == protoreflect.BytesKind || fd.Kind() == protoreflect.StringKind):
			bodies = append(bodies, fd)
		case fd.IsList() && fd.Message() != nil:
			for i := 0; i < v.List().Len(); i++ {
				maskForLog(v.List().Get(i).Message())
			}
		case fd.Message() != nil && !fd.IsMap():
			maskForLog(v.Message())
		}
		return true
	})
	for _, fd := range left {
		m.Clear(fd)
	}
	for _, fd := range bodies {
		size := fmt.Sprintf("<%d bytes>", len(m.Get(fd).String()))
		if fd.Kind() == protoreflect.BytesKind {
			size = fmt.Sprintf("<%d bytes>", len(m.Get(fd).Bytes()))
			m.Set(fd, protoreflect.ValueOfBytes([]byte(size)))
		} else {
			m.Set(fd, protoreflect.ValueOfString(size))
		}
	}
}

// ExternalProcessorServer implements the Envoy external processor service
// T059: ExternalProcessorServer gRPC service struct
type ExternalProcessorServer struct {
	extprocv3.UnimplementedExternalProcessorServer

	kernel   *Kernel
	executor *executor.ChainExecutor
	tracer   trace.Tracer

	// tracingEnabled gates the per-request trace-context extraction. When false,
	// the tracer is a no-op anyway, so building the carrier and running the
	// propagator would be wasted work on the request hot path — skip it.
	tracingEnabled bool
	// genai configures the GenAI client spans; its zero value, with tracing off,
	// records none.
	genai config.GenAITracingConfig

	// Per-direction caps on decompressed bytes buffered per body (buffered mode)
	// or per chunk (streaming), from policy_engine.request_body/.response_body config.
	// Always positive: the constructor falls back to
	// config.DefaultMaxDecompressedBytes for any non-positive input, so a body is
	// never decompressed without a ceiling.
	maxRequestDecompressedBytes  int64
	maxResponseDecompressedBytes int64

	// errorFormatterKinds is the set of API kinds the gateway may synthesize an error
	// body for. Defaults to faultformat.SupportedKinds(), which is empty today, so a
	// server built the normal way formats nothing.
	errorFormatterKinds faultformat.KindSet

	// handleUpstreamFaults routes an UPSTREAM- or ROUTER-produced failure through the
	// fault flow instead of the ordinary response policies. From
	// policy_engine.fault_policies.handle_upstream_faults, off by default.
	//
	// A zero value means disabled, so a server constructed without the option keeps the
	// behaviour every previous generation of this gateway had. That direction is
	// deliberate: forgetting to wire the flag leaves an operator's existing response
	// mediation running over backend errors, where the opposite default would silently
	// move it.
	handleUpstreamFaults bool

	// llmOpenAIErrors renders LLM-route errors in the OpenAI envelope. See WithLLMOpenAIErrors.
	llmOpenAIErrors bool

	// correlationStore carries captured request/response headers and bodies to
	// the ALS handler, keyed by a per-stream token, instead of round-tripping them
	// through Envoy dynamic metadata (see storeInProcess and
	// internal/analytics/correlation's package doc).
	// Nil when the collector is disabled (Config.IsCollectorEnabled) -- nothing
	// will ever read the store in that case, so nothing writes to it either.
	correlationStore *correlation.Store

	// health answers the gateway's own health routes; nil leaves them to the normal
	// request path.
	health *healthRoutes
}

// ServerOption configures an ExternalProcessorServer at construction.
//
// Variadic rather than a further positional parameter: the constructor already takes six,
// and every caller that does not care about a new one should not have to name it.
type ServerOption func(*ExternalProcessorServer)

// WithErrorFormatterKinds overrides which API kinds the gateway synthesizes an error body
// for, replacing faultformat.SupportedKinds().
//
// # There is deliberately no production caller
//
// Which kinds format is a protocol fact, not a deployment choice, so it lives in
// faultformat.supportedKinds rather than in configuration. This exists so a test can reach
// the renderers at all: with the supported list empty, every kernel-level path through
// ShouldFormat would otherwise stop at the kind gate and the renderers would be exercised
// only through their own package.
//
// Unknown kind names are logged and ignored — see faultformat.NewKindSet.
func WithErrorFormatterKinds(kinds []string) ServerOption {
	return func(s *ExternalProcessorServer) {
		set, unknown := faultformat.NewKindSet(kinds)
		if len(unknown) > 0 {
			slog.Warn("Ignoring unrecognized API kinds for the error formatter",
				"unknown", unknown, "requested", kinds,
				"hint", "spell the artifact kind, e.g. RestApi, Mcp, LlmProxy, LlmProvider, WebSubApi")
		}
		s.errorFormatterKinds = set
	}
}

// WithHandleUpstreamFaults enables or disables the fault flow for upstream- and router-produced
// failures, from policy_engine.fault_policies.handle_upstream_faults.
//
// Unlike WithErrorFormatterKinds this HAS a production caller: which failures an operator
// wants their fault policies to handle is a deployment choice, not a protocol fact. See
// config.FaultPoliciesConfig.HandleUpstreamFaults for why it is off by default.
func WithHandleUpstreamFaults(enabled bool) ServerOption {
	return func(s *ExternalProcessorServer) {
		s.handleUpstreamFaults = enabled
	}
}

// WithLLMOpenAIErrors renders gateway-produced errors on LlmProvider and LlmProxy routes in the
// OpenAI envelope, from policy_engine.llm_errors.enable_openai_format. It adds the LLM kinds to
// the formatter's set, leaving Agent unaffected. The kinds are added once every option has run,
// so the order relative to WithErrorFormatterKinds does not matter.
func WithLLMOpenAIErrors(enabled bool) ServerOption {
	return func(s *ExternalProcessorServer) {
		s.llmOpenAIErrors = enabled
	}
}

// NewExternalProcessorServer creates a new ExternalProcessorServer.
//
// It takes no resolver registry: resolvers are prepared per route at xDS ingest, so
// nothing on the request path looks one up by name. A route that could not be prepared
// never reaches the kernel.
//
// corrStore may be nil (collector disabled): captured data then stays in Envoy metadata.
func NewExternalProcessorServer(kernel *Kernel, chainExecutor *executor.ChainExecutor, tracingConfig config.TracingConfig, tracingServiceName string, maxRequestDecompressedBytes int64, maxResponseDecompressedBytes int64, corrStore *correlation.Store, opts ...ServerOption) *ExternalProcessorServer {
	// Initialize tracer once - will be NoOp if tracing is disabled
	serviceName := tracingServiceName
	if serviceName == "" {
		serviceName = "policy-engine"
	}

	// Fail closed on a non-positive ceiling rather than decompressing unbounded.
	// Config.Validate already rejects these values, so reaching here means the
	// server was constructed without going through config loading.
	if maxRequestDecompressedBytes <= 0 {
		slog.Warn("Non-positive request body max_decompressed_bytes; falling back to default",
			"provided", maxRequestDecompressedBytes, "default", config.DefaultMaxDecompressedBytes)
		maxRequestDecompressedBytes = config.DefaultMaxDecompressedBytes
	}
	if maxResponseDecompressedBytes <= 0 {
		slog.Warn("Non-positive response body max_decompressed_bytes; falling back to default",
			"provided", maxResponseDecompressedBytes, "default", config.DefaultMaxDecompressedBytes)
		maxResponseDecompressedBytes = config.DefaultMaxDecompressedBytes
	}

	var tracer trace.Tracer
	if tracingConfig.Enabled {
		tracer = otel.Tracer(serviceName)
	} else {
		tracer = noop.NewTracerProvider().Tracer(serviceName)
	}

	srv := &ExternalProcessorServer{
		kernel:                       kernel,
		executor:                     chainExecutor,
		tracer:                       tracer,
		tracingEnabled:               tracingConfig.Enabled,
		maxRequestDecompressedBytes:  maxRequestDecompressedBytes,
		maxResponseDecompressedBytes: maxResponseDecompressedBytes,
		errorFormatterKinds:          faultformat.SupportedKinds(),
		correlationStore:             corrStore,
	}
	if tracingConfig.Enabled {
		srv.genai = tracingConfig.GenAI
	}
	for _, opt := range opts {
		opt(srv)
	}
	// After the loop, so WithErrorFormatterKinds replacing the set cannot drop the LLM kinds.
	if srv.llmOpenAIErrors {
		srv.errorFormatterKinds = srv.errorFormatterKinds.With(faultformat.OpenAIErrorKinds()...)
	}
	return srv
}

// traceContextCarrier builds a W3C trace-context carrier from the downstream
// HTTP request headers Envoy delivers in a RequestHeaders ProcessingRequest.
// It is a defensive fallback, used only when the ext_proc stream metadata
// carries no valid trace context (in practice, when the router's tracing
// configuration diverges from the policy engine's).
// Only traceparent/tracestate are copied. Any non-header message (or one with
// no headers) yields an empty carrier, so a new root trace is started. Header
// keys arrive lowercased over HTTP/2, but ToLower keeps this robust regardless.
func traceContextCarrier(req *extprocv3.ProcessingRequest) propagation.MapCarrier {
	carrier := propagation.MapCarrier{}
	rh, ok := req.Request.(*extprocv3.ProcessingRequest_RequestHeaders)
	if !ok || rh.RequestHeaders.GetHeaders() == nil {
		return carrier
	}
	for _, h := range rh.RequestHeaders.GetHeaders().GetHeaders() {
		key := strings.ToLower(h.Key)
		if key != "traceparent" && key != "tracestate" {
			continue
		}
		// Newer Envoy carries the value in RawValue; fall back to the
		// deprecated Value field for compatibility.
		value := string(h.RawValue)
		if value == "" {
			value = h.Value
		}
		// W3C Trace Context permits tracestate to be split across multiple
		// header fields; a receiver must combine them into one value in field
		// order (comma-separated). traceparent must appear exactly once, so it
		// stays last-wins — appending would yield a malformed value the
		// propagator rejects.
		if key == "tracestate" {
			if prev := carrier[key]; prev != "" {
				if value == "" {
					value = prev
				} else {
					value = prev + "," + value
				}
			}
		}
		carrier[key] = value
	}
	return carrier
}

// startRootSpan starts the ext_proc root span for a stream. When tracing is
// enabled the span is parented on the W3C trace context carried in the ext_proc
// gRPC stream metadata (Envoy's ext_proc client span; one stream = one HTTP
// request), falling back to the downstream request's traceparent/tracestate HTTP
// headers when the metadata has no valid span context; otherwise it starts a new
// root. When tracing is disabled the returned span is a no-op and all extraction
// is skipped. req is nil on the pre-first-message error path, where only the
// metadata parent is available.
var (
	noopSpan         trace.Span   = noop.Span{}
	legacyNoopTracer trace.Tracer = trace.NewNoopTracerProvider().Tracer("")
)

func isNoopTracer(t trace.Tracer) bool {
	if t == nil || t == legacyNoopTracer {
		return true
	}
	_, ok := t.(noop.Tracer)
	return ok
}

func (s *ExternalProcessorServer) startInternalSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	if isNoopTracer(s.tracer) {
		return ctx, noopSpan
	}
	return s.tracer.Start(ctx, name, trace.WithSpanKind(trace.SpanKindInternal))
}

func (s *ExternalProcessorServer) startRootSpan(ctx context.Context, req *extprocv3.ProcessingRequest) (context.Context, trace.Span) {
	if s.tracingEnabled {
		ctx = tracing.ExtractTraceContextFromMetadata(ctx) // Envoy ext_proc span (preferred)
		if !trace.SpanContextFromContext(ctx).IsValid() && req != nil {
			ctx = tracing.ExtractTraceContext(ctx, traceContextCarrier(req)) // client headers fallback
		}
	}
	if isNoopTracer(s.tracer) {
		return ctx, noopSpan
	}
	return s.tracer.Start(ctx, constants.SpanExternalProcessingProcess,
		trace.WithSpanKind(trace.SpanKindServer),
	)
}

// Process implements the bidirectional streaming RPC handler
// T060: Process(stream) bidirectional streaming RPC handler
func (s *ExternalProcessorServer) Process(stream extprocv3.ExternalProcessor_ProcessServer) (err error) {
	// grpc-go does not recover a panicking handler, so without this a panic anywhere
	// in a request's processing would stop the engine for every API. Policy calls
	// recover their own panics in the executor; this catches the rest. Envoy's
	// ext_proc filter fails closed, so the request is refused, not let through.
	defer func() {
		if r := recover(); r != nil {
			metrics.PanicRecoveriesTotal.WithLabelValues("ext_proc").Inc()
			slog.Error("Recovered a panic while processing a request",
				"panic", r,
				"stack", string(debug.Stack()),
			)
			err = status.Error(grpccodes.Internal, "internal error")
		}
	}()

	// Track active streams
	metrics.ActiveStreams.Inc()
	defer metrics.ActiveStreams.Dec()

	// The root span and its context are created lazily on the first message,
	// so the downstream HTTP headers (the fallback trace-context source) are
	// available. The preferred parent, Envoy's ext_proc span, arrives in the
	// stream metadata. Until then, ctx is the raw stream context and span is
	// nil. NoOp if tracing is disabled.
	ctx := stream.Context()
	var span trace.Span

	// Execution context for this request-response lifecycle.
	// Initialized lazily on first request headers phase via handleProcessingPhase.
	// Passed by address (&execCtx) to allow initialization (nil -> allocated instance).
	// Lives until response complete, then garbage collected when stream ends.
	// One stream = one HTTP request, so this is allocated once per request.
	var execCtx *PolicyExecutionContext
	// LIFO defer ordering (registered here, run at return): closeStreamDecompressors
	// runs first, then the terminal-outcome stamp (while the span is still
	// recording), then span.End() last — the outcome defer is registered AFTER
	// span.End() precisely so it runs before it. execCtx.terminal holds the last
	// outcome resolved by handleProcessingPhase: the upstream response status for
	// a pass-through, or the denial/fault status for a short-circuit. Nothing is
	// stamped when no phase ever resolved a status (execCtx nil, or the stream
	// ended before the first message so span is nil); paths that terminate
	// without an execCtx stamp parentSpan inline instead.
	// Registered first (and so, by LIFO defer order, run LAST -- after the span
	// has ended and the terminal outcome has been recorded) since it has nothing
	// to do with tracing: it marks the request's correlation-store entry complete.
	// See completeCorrelationEntry.
	defer func() {
		if execCtx != nil {
			s.completeCorrelationEntry(execCtx)
		}
	}()
	defer func() {
		if span != nil {
			span.End()
		}
	}()
	// Ends the GenAI client span and any streamed body still open when the stream
	// closes first (a cancel, an error or an immediate response), before the root
	// span ends.
	defer func() {
		if execCtx != nil {
			execCtx.endGenAISpan()
			execCtx.endStreamTraces()
		}
	}()
	defer func() {
		if execCtx != nil {
			tracing.RecordHTTPOutcome(span, execCtx.terminal)
		}
	}()
	// Runs after closeStreamDecompressors and before the outcome stamp: a policy that settles a
	// request when its response ends is told when the stream ended first.
	defer func() {
		if execCtx != nil {
			execCtx.notifyResponseAborted()
		}
	}()
	defer func() {
		if execCtx != nil {
			execCtx.closeStreamDecompressors()
		}
	}()

	firstMessage := true
	// When the last response went back to Envoy. Between that and the next Recv the
	// engine is idle while Envoy works — forwarding upstream, collecting the body —
	// and that interval is recorded after the fact as an await span. Zero until the
	// first Send, and stays zero when tracing is disabled.
	var lastSentAt time.Time
	var lastKind reflect.Type

	for {
		// Receive request from Envoy
		req, err := stream.Recv()
		recvAt := time.Now()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			// Ensure the root span exists even when the stream fails before the
			// first message ever arrives, so a stream-level failure is still
			// observable. No request headers are available yet, so the span is
			// parented only on the ext_proc stream metadata (Envoy's ext_proc
			// span) when present, and is otherwise a new root.
			if span == nil {
				ctx, span = s.startRootSpan(ctx, nil)
			}
			// Check if this is a normal stream closure due to context cancellation
			// This happens when Envoy closes the stream after completing the request
			if errors.Is(err, context.Canceled) || status.Code(err) == grpccodes.Canceled {
				// Log at debug level for visibility in troubleshooting
				slog.DebugContext(ctx, "Stream closed due to context cancellation")
				return nil
			}
			slog.ErrorContext(ctx, "Error receiving from stream", "error", err)
			metrics.StreamErrorsTotal.WithLabelValues("receive").Inc()
			if span.IsRecording() {
				span.RecordError(err)
				span.SetStatus(codes.Error, "ext_proc stream receive failed")
			}
			return status.Errorf(grpccodes.Unknown, "failed to receive request: %v", err)
		}

		// The gateway's health routes are answered on the stream's first message, before
		// any span, request metric or route lookup, so a health probe runs no policy and
		// leaves nothing in traces, metrics or analytics. With execCtx and span still
		// nil, every deferred teardown above is a no-op.
		if firstMessage {
			firstMessage = false
			if resp, ok := s.healthRouteResponse(req); ok {
				if err := stream.Send(resp); err != nil {
					slog.ErrorContext(ctx, "Error sending health response", "error", err)
					metrics.StreamErrorsTotal.WithLabelValues("send").Inc()
					return status.Errorf(grpccodes.Unknown, "failed to send response: %v", err)
				}
				return nil
			}
		}

		// Start the root span on the first message, parented on Envoy's ext_proc
		// span from the stream metadata, falling back to the request's HTTP
		// headers (RequestHeaders phase) when the metadata has no valid context.
		// Subsequent messages on this stream reuse the same span and context.
		if span == nil {
			ctx, span = s.startRootSpan(ctx, req)
		}

		if s.tracingEnabled {
			kind := reflect.TypeOf(req.GetRequest())
			if !lastSentAt.IsZero() && kind != lastKind {
				_, waitSpan := s.tracer.Start(ctx, constants.SpanAwaitNextMessage,
					trace.WithSpanKind(trace.SpanKindInternal),
					trace.WithTimestamp(lastSentAt))
				waitSpan.End(trace.WithTimestamp(recvAt))
			}
			lastKind = kind
		}

		// Handle the request based on phase
		resp, err := s.handleProcessingPhase(ctx, req, &execCtx, span)
		if err != nil {
			slog.ErrorContext(ctx, "Error processing request", "error", err)
			return err
		}
		if execCtx != nil {
			execCtx.startGenAISpan(req, resp)
			if endsResponse(req, resp) {
				execCtx.responseFinished = true
				execCtx.endGenAISpan()
			}
		}

		// Send response back to Envoy
		if err := stream.Send(resp); err != nil {
			slog.ErrorContext(ctx, "Error sending response", "error", err)
			metrics.StreamErrorsTotal.WithLabelValues("send").Inc()
			if span.IsRecording() {
				span.RecordError(err)
				span.SetStatus(codes.Error, "ext_proc stream send failed")
			}
			return status.Errorf(grpccodes.Unknown, "failed to send response: %v", err)
		}
		if execCtx != nil && execCtx.correlationToken != "" {
			execCtx.correlationTokenSent = true
		}
		if s.tracingEnabled {
			lastSentAt = time.Now()
		}
	}
}

// completeCorrelationEntry tells the correlation store that execCtx's response has
// finished, as seen by the ext_proc side. Captured fields were already merged into
// the store as each phase's response was built (see storeInProcess); completing the
// entry only makes it eligible for reclaim after the TTL if its access-log entry
// never arrives.
//
// Called from a defer registered before every other per-stream teardown defer in
// Process, so it runs on every terminal path out of that function. An entry is
// completed only if the stream saw the response end (responseFinished): when the
// stream closes first, the response may still be streaming to the client and its
// access-log entry is still to come, so the entry is left for the ALS handler to
// take (or for the store's max entry age). Any stream that issued a token is
// considered, whatever later phases carry -- a loopback hop never stores, so it
// has no token.
//
// A token that never reached Envoy (the phase that issued it failed before its
// response was sent, and no later response carried it) cannot appear in any
// access-log entry, so its entry is discarded instead of holding a slot until the
// max entry age.
func (s *ExternalProcessorServer) completeCorrelationEntry(execCtx *PolicyExecutionContext) {
	if s.correlationStore == nil || execCtx.correlationToken == "" {
		return
	}
	if !execCtx.correlationTokenSent {
		s.correlationStore.Discard(execCtx.correlationToken)
		return
	}
	if execCtx.responseFinished {
		s.correlationStore.Complete(execCtx.correlationToken)
	}
}

// endsResponse reports whether this exchange ends the response as seen by
// ext_proc: the gateway answered with an immediate response, or Envoy sent the
// last response headers/body message (end_of_stream) or the response trailers.
func endsResponse(req *extprocv3.ProcessingRequest, resp *extprocv3.ProcessingResponse) bool {
	if resp.GetImmediateResponse() != nil {
		return true
	}
	switch r := req.GetRequest().(type) {
	case *extprocv3.ProcessingRequest_ResponseHeaders:
		return r.ResponseHeaders.GetEndOfStream()
	case *extprocv3.ProcessingRequest_ResponseBody:
		return r.ResponseBody.GetEndOfStream()
	case *extprocv3.ProcessingRequest_ResponseTrailers:
		return true
	}
	return false
}

// handleProcessingPhase routes processing to the appropriate phase handler
func (s *ExternalProcessorServer) handleProcessingPhase(ctx context.Context, req *extprocv3.ProcessingRequest, execCtx **PolicyExecutionContext, parentSpan trace.Span) (*extprocv3.ProcessingResponse, error) {
	switch req.Request.(type) {
	case *extprocv3.ProcessingRequest_RequestHeaders:
		startTime := time.Now()

		// Create span for request headers processing - NoOp if tracing disabled
		ctx, span := s.startInternalSpan(ctx, constants.SpanProcessRequestHeaders)
		defer span.End()

		// Initialize execution context for this request. Spanned separately: route
		// lookup, chain binding and context construction run before any policy does
		// and were the unattributed majority of this phase.
		bindCtx, bindSpan := s.startInternalSpan(ctx, constants.SpanBindRoute)
		rm, outcome, denial := s.initializeExecutionContext(bindCtx, req, execCtx)
		bindSpan.End()
		if *execCtx != nil {
			(*execCtx).rootSpan = parentSpan
		}
		if parentSpan.IsRecording() {
			parentSpan.SetAttributes(
				attribute.String(constants.AttrRouteName, rm.RouteName),
				attribute.String(constants.AttrAPIName, rm.APIName),
				attribute.String(constants.AttrAPIVersion, rm.APIVersion),
				attribute.String(constants.AttrAPIContext, rm.Context),
				attribute.String(constants.AttrOperationPath, rm.OperationPath),
			)
			// An LLM proxy route records no inference span (its provider route does), so
			// its root names the proxy the call went through.
			if policy.APIKind(rm.APIKind) == policy.APIKindLlmProxy {
				parentSpan.SetAttributes(attribute.String(genai.AttrAIProxy, rm.APIName))
			}
			// A deferred route has no chain yet, so only the resolver is known here;
			// the chain key is stamped from the request-body branch once binding
			// actually happens (recordResolutionAttributes).
			if *execCtx != nil {
				(*execCtx).recordResolutionAttributes(parentSpan)
			}
		}

		// Track request metrics
		metrics.RequestsTotal.WithLabelValues("request_headers", rm.RouteName, rm.APIName, rm.APIVersion).Inc()

		// Resolution ran and failed: answered with the sterile generic response, the
		// failure kind reaching only the log, the metric and the span. Never a fallback
		// to the route-level chain — that would silently apply the wrong policies.
		if outcome == bindFailed {
			resp, failureOutcome := s.renderResolutionFailure(ctx, denial.resolverName, rm.RouteName, "",
				shapeSignalsFromHeaders(policy.APIKind(rm.APIKind), rm.ErrorFormat, req.GetRequestHeaders()),
				denial.failure,
				resolutionFailureAnalytics(extractMetadataFromRouteMetadata(*rm), nil, denial.failure))
			// Which resolver refused, in which of its phases, and why — bounded
			// values only. Stamped on both spans because no later phase runs to do
			// it: this response is the request's whole life.
			recordResolutionDenial(span, denial)
			recordResolutionDenial(parentSpan, denial)
			tracing.RecordHTTPOutcome(span, failureOutcome)
			tracing.RecordHTTPOutcome(parentSpan, failureOutcome)
			metrics.RequestDurationSeconds.WithLabelValues("request_headers", rm.RouteName).Observe(time.Since(startTime).Seconds())
			if slog.Default().Enabled(ctx, slog.LevelDebug) {
				slog.DebugContext(ctx, "ext_proc response", "phase", "request_headers", "resp", responseForLog(resp))
			}
			return resp, nil
		}

		// The route's resolver needs the request body: retain the request, tell Envoy
		// to buffer, and run nothing until the body arrives.
		if outcome == bindPending {
			resp := pendingResolutionResponse((*execCtx).pending.prepared.Requirements)
			metrics.RequestDurationSeconds.WithLabelValues("request_headers", rm.RouteName).Observe(time.Since(startTime).Seconds())
			if slog.Default().Enabled(ctx, slog.LevelDebug) {
				slog.DebugContext(ctx, "ext_proc response", "phase", "request_headers", "resp", responseForLog(resp))
			}
			return resp, nil
		}

		// If no execution context (no policy chain found), return 500
		if *execCtx == nil {
			if span.IsRecording() {
				span.SetAttributes(attribute.Int(constants.AttrPolicyCount, 0))
			}
			// Generated before the outcome so the span, the log and the rendered body all
			// carry the same id. An id that reaches only one of the three correlates nothing.
			errorID := uuid.New().String()
			outcome := tracing.HTTPOutcome{
				StatusCode: http.StatusInternalServerError,
				Reason:     constants.TerminalReasonNoPolicyChain,
				ErrorID:    errorID,
			}
			tracing.RecordHTTPOutcome(span, outcome)
			tracing.RecordHTTPOutcome(parentSpan, outcome)
			metrics.RouteLookupFailuresTotal.Inc()
			metrics.RequestDurationSeconds.WithLabelValues("request_headers", rm.RouteName).Observe(time.Since(startTime).Seconds())
			slog.ErrorContext(ctx, "Policy chain not found for route, returning 500",
				"error_id", errorID,
				"route", rm.RouteName,
				"api_name", rm.APIName)

			// The sterile body a caller has always received here. Left exactly as it was
			// for any API kind the operator did not enable, and shaped for the caller's
			// protocol where they did — an MCP client cannot parse this JSON, which is the
			// case the formatter exists for. Fault POLICIES still cannot run: there is no
			// chain to select them from, which is the whole reason we are on this branch.
			sterileBody := []byte(`{"error":"Internal Server Error"}`)
			body, contentType := s.formatSterileError(ctx,
				shapeSignalsFromHeaders(policy.APIKind(rm.APIKind), rm.ErrorFormat, req.GetRequestHeaders()),
				policy.FaultDetails{
					Code:      codeNoPolicyChain,
					Type:      policy.FaultTypeInternal,
					Direction: policy.DirectionRequest,
					Message:   "Internal Server Error",
				},
				http.StatusInternalServerError, errorID, sterileBody, "application/json")

			return &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ImmediateResponse{
					ImmediateResponse: &extprocv3.ImmediateResponse{
						Status: &typev3.HttpStatus{Code: typev3.StatusCode_InternalServerError},
						Headers: buildHeaderValueOptions(map[string]string{
							"content-type": contentType,
						}),
						Body: body,
					},
				},
			}, nil
		}
		if span.IsRecording() {
			span.SetAttributes(attribute.Int(constants.AttrPolicyCount, len((*execCtx).policyChain.Policies)))
		}

		resp, err := (*execCtx).processRequestHeaders(ctx)
		metrics.RequestDurationSeconds.WithLabelValues("request_headers", rm.RouteName).Observe(time.Since(startTime).Seconds())
		if span.IsRecording() {
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				parentSpan.RecordError(err)
				parentSpan.SetStatus(codes.Error, err.Error())
			}
		}
		if err != nil {
			metrics.RequestErrorsTotal.WithLabelValues("request_headers", "processing_failed", rm.RouteName).Inc()
			// A fatal (stream-ending) error has no resp to derive an outcome from.
			// Overwrite any outcome memoized by an earlier phase so the root-span
			// defer in Process doesn't stamp a stale success status onto a
			// request that actually failed here.
			(*execCtx).terminal = tracing.HTTPOutcome{
				StatusCode: http.StatusInternalServerError,
				Reason:     constants.TerminalReasonProcessingFailed,
			}
		}
		// Stamp the terminal HTTP status on the phase span. Only on the success
		// path: when err != nil, resp is nil and the failure is already recorded
		// above. The root span is stamped once, by the defer in Process.
		if err == nil && resp != nil {
			tracing.RecordHTTPOutcome(span, (*execCtx).resolveTerminalOutcome(resp))
		}
		if slog.Default().Enabled(ctx, slog.LevelDebug) {
			slog.DebugContext(ctx, "ext_proc response", "phase", "request_headers", "resp", responseForLog(resp))
		}
		return resp, err

	case *extprocv3.ProcessingRequest_RequestBody:
		startTime := time.Now()

		// Create span for request body processing - NoOp if tracing disabled. Every
		// message of a streamed body shares one span (#3736).
		var stream *bodyStreamTrace
		if *execCtx != nil && (*execCtx).requestStream.active((*execCtx).isStreamingRequest) {
			stream = &(*execCtx).requestStream
		}
		ctx, span, endSpan := s.startBodyPhaseSpan(ctx, constants.SpanProcessRequestBody, stream)
		defer endSpan()

		if *execCtx == nil {
			slog.WarnContext(ctx, "Request body received before request headers")
			if span.IsRecording() {
				span.SetAttributes(attribute.String(constants.AttrError, constants.AttrErrorReasonNoContext))
			}
			metrics.RequestErrorsTotal.WithLabelValues("request_body", "no_context", "unknown").Inc()
			return &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_RequestBody{
					RequestBody: &extprocv3.BodyResponse{},
				},
			}, nil
		}

		routeName := (*execCtx).routeKey
		metrics.RequestsTotal.WithLabelValues("request_body", routeName, "", "").Inc()

		// Track body bytes
		if body := req.GetRequestBody(); body != nil {
			metrics.BodyBytesProcessed.WithLabelValues("request", "read").Add(float64(len(body.Body)))
		}

		resp, err := (*execCtx).processRequestBody(ctx, req.GetRequestBody())

		// A route whose chain is selected at this callback only learns its chain key
		// here, and it is the attribute that answers "which chain did this operation
		// get?" — the whole point of the resolver observability. Stamped on both the
		// phase span and the request's root span, since the header phase could not.
		if (*execCtx).boundAtBodyPhase {
			(*execCtx).recordResolutionAttributes(span)
			(*execCtx).recordResolutionAttributes(parentSpan)
		}

		metrics.RequestDurationSeconds.WithLabelValues("request_body", routeName).Observe(time.Since(startTime).Seconds())
		if span.IsRecording() {
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				parentSpan.RecordError(err)
				parentSpan.SetStatus(codes.Error, err.Error())
			}
		}
		if err != nil {
			metrics.RequestErrorsTotal.WithLabelValues("request_body", "processing_failed", routeName).Inc()
			// See the request_headers case above: overwrite any stale outcome
			// memoized by an earlier phase.
			(*execCtx).terminal = tracing.HTTPOutcome{
				StatusCode: http.StatusInternalServerError,
				Reason:     constants.TerminalReasonProcessingFailed,
			}
		}
		// Stamp the terminal HTTP status on the phase span. Only on the success
		// path: when err != nil, resp is nil and the failure is already recorded
		// above. The root span is stamped once, by the defer in Process.
		if err == nil && resp != nil {
			tracing.RecordHTTPOutcome(span, (*execCtx).resolveTerminalOutcome(resp))
		}
		if slog.Default().Enabled(ctx, slog.LevelDebug) {
			slog.DebugContext(ctx, "ext_proc response", "phase", "request_body", "resp", responseForLog(resp))
		}
		if stream != nil && (req.GetRequestBody().GetEndOfStream() || err != nil || resp.GetImmediateResponse() != nil) {
			stream.end()
		}
		return resp, err

	case *extprocv3.ProcessingRequest_ResponseHeaders:
		startTime := time.Now()

		// Create span for response headers processing - NoOp if tracing disabled
		ctx, span := s.startInternalSpan(ctx, constants.SpanProcessResponseHeaders)
		defer span.End()

		if *execCtx == nil {
			slog.WarnContext(ctx, "Response headers received without execution context")
			if span.IsRecording() {
				span.SetAttributes(attribute.String(constants.AttrError, constants.AttrErrorReasonNoContext))
			}
			metrics.RequestErrorsTotal.WithLabelValues("response_headers", "no_context", "unknown").Inc()
			return &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ResponseHeaders{
					ResponseHeaders: &extprocv3.HeadersResponse{},
				},
			}, nil
		}

		routeName := (*execCtx).routeKey
		metrics.RequestsTotal.WithLabelValues("response_headers", routeName, "", "").Inc()

		// Record who produced this response before any policy runs, so error handling
		// can distinguish a backend's own error from one the router generated.
		(*execCtx).responseCodeDetails = extractResponseProvenance(req)

		resp, err := (*execCtx).processResponseHeaders(ctx, req.GetResponseHeaders())
		metrics.RequestDurationSeconds.WithLabelValues("response_headers", routeName).Observe(time.Since(startTime).Seconds())
		if span.IsRecording() {
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				parentSpan.RecordError(err)
				parentSpan.SetStatus(codes.Error, err.Error())
			}
		}
		if err != nil {
			metrics.RequestErrorsTotal.WithLabelValues("response_headers", "processing_failed", routeName).Inc()
			// See the request_headers case above: overwrite any stale outcome
			// memoized by an earlier phase.
			(*execCtx).terminal = tracing.HTTPOutcome{
				StatusCode: http.StatusInternalServerError,
				Reason:     constants.TerminalReasonProcessingFailed,
			}
		}
		// Stamp the terminal HTTP status on the phase span. Only on the success
		// path: when err != nil, resp is nil and the failure is already recorded
		// above. The root span is stamped once, by the defer in Process.
		if err == nil && resp != nil {
			tracing.RecordHTTPOutcome(span, (*execCtx).resolveTerminalOutcome(resp))
		}
		if slog.Default().Enabled(ctx, slog.LevelDebug) {
			slog.DebugContext(ctx, "ext_proc response", "phase", "response_headers", "resp", responseForLog(resp))
		}
		return resp, err

	case *extprocv3.ProcessingRequest_ResponseBody:
		startTime := time.Now()

		// Create span for response body processing - NoOp if tracing disabled. Every
		// message of a streamed body shares one span (#3736).
		var stream *bodyStreamTrace
		if *execCtx != nil && (*execCtx).responseStream.active((*execCtx).isStreamingResponse) {
			stream = &(*execCtx).responseStream
		}
		ctx, span, endSpan := s.startBodyPhaseSpan(ctx, constants.SpanProcessResponseBody, stream)
		defer endSpan()

		if *execCtx == nil {
			slog.WarnContext(ctx, "Response body received without execution context")
			if span.IsRecording() {
				span.SetAttributes(attribute.String(constants.AttrError, constants.AttrErrorReasonNoContext))
			}
			metrics.RequestErrorsTotal.WithLabelValues("response_body", "no_context", "unknown").Inc()
			return &extprocv3.ProcessingResponse{
				Response: &extprocv3.ProcessingResponse_ResponseBody{
					ResponseBody: &extprocv3.BodyResponse{},
				},
			}, nil
		}

		routeName := (*execCtx).routeKey
		metrics.RequestsTotal.WithLabelValues("response_body", routeName, "", "").Inc()

		// Track body bytes
		if body := req.GetResponseBody(); body != nil {
			metrics.BodyBytesProcessed.WithLabelValues("response", "read").Add(float64(len(body.Body)))
		}

		resp, err := (*execCtx).processResponseBody(ctx, req.GetResponseBody())
		metrics.RequestDurationSeconds.WithLabelValues("response_body", routeName).Observe(time.Since(startTime).Seconds())
		if span.IsRecording() {
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
				parentSpan.RecordError(err)
				parentSpan.SetStatus(codes.Error, err.Error())
			}
		}
		if err != nil {
			metrics.RequestErrorsTotal.WithLabelValues("response_body", "processing_failed", routeName).Inc()
			// This is the case the stale-memo bug was found in: a response-headers
			// pass-through memoizes {200, upstream_response}, then the response-body
			// phase fails closed (e.g. responsePayloadTooLargeError) with resp==nil,
			// so resolveTerminalOutcome is never called to refresh the memo. Without
			// this, the root span would end Error-status but still carry the stale
			// 200/upstream_response attributes from the earlier phase.
			(*execCtx).terminal = tracing.HTTPOutcome{
				StatusCode: http.StatusInternalServerError,
				Reason:     constants.TerminalReasonProcessingFailed,
			}
		}
		// Stamp the terminal HTTP status on the phase span. Only on the success
		// path: when err != nil, resp is nil and the failure is already recorded
		// above. The root span is stamped once, by the defer in Process.
		if err == nil && resp != nil {
			tracing.RecordHTTPOutcome(span, (*execCtx).resolveTerminalOutcome(resp))
		}
		if slog.Default().Enabled(ctx, slog.LevelDebug) {
			slog.DebugContext(ctx, "ext_proc response", "phase", "response_body", "resp", responseForLog(resp))
		}
		if stream != nil && (req.GetResponseBody().GetEndOfStream() || err != nil || resp.GetImmediateResponse() != nil) {
			stream.end()
		}
		return resp, err

	default:
		slog.WarnContext(ctx, "Unknown request type", "type", fmt.Sprintf("%T", req.Request))
		metrics.RequestErrorsTotal.WithLabelValues("unknown", "unknown_type", "unknown").Inc()
		// No phase span exists on this path; parentSpan is the only span in scope.
		outcome := tracing.HTTPOutcome{
			StatusCode: http.StatusInternalServerError,
			Reason:     constants.TerminalReasonUnknownMessageType,
		}
		tracing.RecordHTTPOutcome(parentSpan, outcome)
		// If execCtx already exists (a stray unknown message mid-stream), also
		// update its memoized terminal outcome — otherwise Process's root-span
		// defer runs after this and overwrites what was just stamped above with
		// whatever an earlier phase memoized.
		if *execCtx != nil {
			(*execCtx).terminal = outcome
		}
		return &extprocv3.ProcessingResponse{
			Response: &extprocv3.ProcessingResponse_ImmediateResponse{
				ImmediateResponse: &extprocv3.ImmediateResponse{
					Status: &typev3.HttpStatus{Code: typev3.StatusCode_InternalServerError},
				},
			},
		}, nil
	}
}

// initializeExecutionContext sets up the execution context for a request by
// selecting its policy chain. Route metadata is pre-loaded via xDS RouteConfigs —
// no request-time parsing needed.
//
// The returned outcome tells the caller which of four things happened; see
// routeBindOutcome. The failure value is non-nil only for bindFailed.
func (s *ExternalProcessorServer) initializeExecutionContext(
	ctx context.Context,
	req *extprocv3.ProcessingRequest,
	execCtx **PolicyExecutionContext,
) (*RouteMetadata, routeBindOutcome, *resolutionDenial) {
	// Extract route key from Envoy attributes (just xds.route_name, lightweight)
	routeKey := s.extractRouteKey(req)

	slog.DebugContext(ctx, "initializeExecutionContext: looking up route",
		"route_key", routeKey)

	rc := s.kernel.GetRouteConfig(routeKey)
	if rc == nil {
		// No RouteConfig found for this route key — empty metadata, nil exec context
		slog.DebugContext(ctx, "initializeExecutionContext: RouteConfig not found",
			"route_key", routeKey)
		*execCtx = nil
		return &RouteMetadata{RouteName: routeKey}, bindNoChain, nil
	}

	// Metadata is pre-populated from xDS — no request-time parsing needed
	routeMetadata := rc.Metadata
	routeMetadata.RouteName = routeKey

	prepared := rc.Prepared
	if prepared == nil {
		// Ingest drops a route it could not prepare, so a RouteConfig without a prepared
		// resolver reached the kernel by some other path. Deny rather than guessing at a
		// chain: falling back to the route key would select a route-level chain for every
		// logical operation a multiplexed route carries.
		slog.ErrorContext(ctx, "Route has no prepared resolver",
			"route", routeKey, "resolver", rc.ResolverName)
		*execCtx = nil
		return &routeMetadata, bindFailed, &resolutionDenial{
			resolverName: rc.ResolverName,
			failure:      &resolver.ResolutionError{Kind: resolver.FailureUnknownResolver},
		}
	}

	// One header capture, shared by the two consumers below. Built lazily, so a
	// route that needs neither — every kind shipping today, via route-key — keeps
	// the allocation profile it had before per-route resolvers existed.
	var headers *requestHeaderSnapshot

	// The prepared resolver's header-validation phase, if it declared one.
	//
	// Its position here is load-bearing, and both directions of moving it are wrong.
	// After the static branch it would skip every route whose operation is known
	// from the route itself — nine of the eleven A2A HTTP+JSON bindings. After the
	// body-requirement branch it would buffer a JSON-RPC or message-sending request
	// body, unauthenticated, before rejecting headers already known to be invalid.
	// So it runs first, for every prepared route alike, and a refusal binds no
	// chain, requests no body, runs no policy and reaches no upstream.
	if prepared.ValidatesHeaders() {
		headers = snapshotRequestHeaders(req.GetRequestHeaders())
		if failure := prepared.ValidateRequestHeaders(ctx, headers.headerRequestView()); failure != nil {
			*execCtx = nil
			return &routeMetadata, bindFailed, newHeaderResolutionDenial(prepared, failure)
		}
	}

	// A resolution known at ingest — every API kind shipping today, via route-key —
	// binds from the stored result. No request view is built and Resolve is never
	// called; the cost is the same field read and string comparison as before
	// per-route resolvers existed.
	//
	// This precedes the body-requirement check below, which is only safe because
	// PrepareRoute refuses a static resolver that declares it needs anything from the
	// request: there is no combination where taking this branch skips a requirement the
	// resolver stated. Do not reorder these two without moving that rule.
	if prepared.IsStatic() {
		return s.bindStaticRoute(ctx, routeKey, rc, prepared, req, routeMetadata, execCtx)
	}

	// Reuses the capture the header phase took, when there was one: on an A2A
	// JSON-RPC or message-sending route both consumers run, and the headers are one
	// immutable fact that should be read out of the request once.
	if headers == nil {
		headers = snapshotRequestHeaders(req.GetRequestHeaders())
	}
	view := headers.requestView(routeKey)

	// A body-reading resolver normally defers to the request-body callback. It must
	// not defer when the request headers are end-of-stream: Envoy sends no
	// request-body callback for a bodyless request, so a pending request would wait
	// for a callback that cannot occur. Resolve (or deny) here instead — for a
	// JSON-RPC route an empty body is an invalid request anyway.
	//
	// So a BodyBuffered resolver can be called with RequestView.Body nil, which is why
	// resolver.PreparedResolver.Resolve requires every resolver to tolerate that.
	if prepared.Requirements.BuffersBody() && !req.GetRequestHeaders().GetEndOfStream() {
		ec := s.newBoundExecutionContext(routeKey, rc, "", nil, req, routeMetadata)
		ec.pending = &pendingResolution{route: rc, prepared: prepared, view: view}
		*execCtx = ec
		slog.DebugContext(ctx, "[resolution] deferring chain selection to the request-body phase",
			"route", routeKey, "resolver", prepared.ResolverName)
		return &routeMetadata, bindPending, nil
	}

	resolution, err := prepared.Resolver.Resolve(ctx, view)
	if err != nil {
		*execCtx = nil
		return &routeMetadata, bindFailed, newResolutionDenial(prepared,
			resolver.NormalizeResolutionError(err))
	}

	bound, chain, err := resolver.Bind(prepared, resolution, s.kernel.GetPolicyChain)
	if err != nil {
		*execCtx = nil
		if errors.Is(err, resolver.ErrDirectRouteChainMissing) {
			// The route resolves directly and has no chain: the pre-resolution outcome,
			// whose sterile 500 must stay byte-identical.
			slog.DebugContext(ctx, "No policy chain found for route",
				"route", routeKey, "api_name", routeMetadata.APIName)
			return &routeMetadata, bindNoChain, nil
		}
		return &routeMetadata, bindFailed, newResolutionDenial(prepared,
			resolver.NormalizeResolutionError(err))
	}

	ec := s.newBoundExecutionContext(routeKey, rc, bound.ChainKey, chain, req, routeMetadata)
	ec.applyBoundResolution(bound)
	*execCtx = ec
	return &routeMetadata, bindReady, nil
}

// bindStaticRoute binds a route whose resolution was fully determined at ingest.
//
// The structural work — checking that a route-key route named its own chain key, or that a
// protocol resolver's key belongs to this API and vhost — happened once, at preparation,
// and PrepareRoute refused the route if it failed. So a
// statically-prepared resolver still cannot reach another route's chain, and the request
// pays for none of that: one chain lookup and a struct copy, which is what the path cost
// before per-route resolvers existed.
func (s *ExternalProcessorServer) bindStaticRoute(
	ctx context.Context,
	routeKey string,
	rc *RouteConfig,
	prepared *resolver.PreparedRoute,
	req *extprocv3.ProcessingRequest,
	routeMetadata RouteMetadata,
	execCtx **PolicyExecutionContext,
) (*RouteMetadata, routeBindOutcome, *resolutionDenial) {
	bound, chain, err := resolver.BindStatic(prepared, s.kernel.GetPolicyChain)
	if err != nil {
		*execCtx = nil
		if errors.Is(err, resolver.ErrDirectRouteChainMissing) {
			// The route has no policy chain. This is the pre-existing sterile 500 path
			// and its response must stay byte-identical.
			slog.DebugContext(ctx, "No policy chain found for route",
				"route", routeKey, "api_name", routeMetadata.APIName)
			return &routeMetadata, bindNoChain, nil
		}
		return &routeMetadata, bindFailed, newResolutionDenial(prepared,
			resolver.NormalizeResolutionError(err))
	}

	ec := s.newBoundExecutionContext(routeKey, rc, bound.ChainKey, chain, req, routeMetadata)
	ec.applyBoundResolution(bound)
	*execCtx = ec
	return &routeMetadata, bindReady, nil
}

// newBoundExecutionContext allocates the execution context for a request and copies
// the route's pre-resolved metadata into it. chain may be nil for a route whose
// chain is selected later, at the request-body callback.
func (s *ExternalProcessorServer) newBoundExecutionContext(
	routeKey string,
	rc *RouteConfig,
	chainKey string,
	chain *registry.PolicyChain,
	req *extprocv3.ProcessingRequest,
	routeMetadata RouteMetadata,
) *PolicyExecutionContext {
	ec := newPolicyExecutionContext(s, routeKey, chain)
	ec.chainKey = chainKey
	ec.resolverName = rc.ResolverName
	ec.errorFormat = routeMetadata.ErrorFormat
	ec.defaultUpstreamCluster = routeMetadata.DefaultUpstreamCluster
	ec.upstreamBasePath = routeMetadata.UpstreamBasePath
	ec.apiContext = routeMetadata.Context
	ec.upstreamDefinitionPaths = routeMetadata.UpstreamDefinitionPaths
	ec.upstreamDefinitionURLs = routeMetadata.UpstreamDefinitionURLs
	ec.defaultUpstream = routeMetadata.DefaultUpstream
	ec.genai.kind = s.genaiKindFor(policy.APIKind(routeMetadata.APIKind))
	ec.buildRequestContexts(req.GetRequestHeaders(), routeMetadata)

	// req.Attributes lives on the ProcessingRequest, not the HttpHeaders message
	// buildRequestContexts receives. Every phase shares this DownstreamContext,
	// so setting TLS once covers the response phase too.
	if ec.requestHeaderCtx != nil && ec.requestHeaderCtx.Downstream != nil {
		ec.requestHeaderCtx.Downstream.TLS = extractDownstreamTLS(req.Attributes)
	}
	return ec
}

// extractRouteKey extracts just the route key (xds.route_name) from the request attributes.
// This is a lightweight extraction that avoids parsing route metadata.
func (s *ExternalProcessorServer) extractRouteKey(req *extprocv3.ProcessingRequest) string {
	if req.Attributes == nil {
		return "default"
	}
	extProcAttrs, ok := req.Attributes[constants.ExtProcFilter]
	if !ok || extProcAttrs.Fields == nil {
		return "default"
	}
	if routeNameValue, ok := extProcAttrs.Fields["xds.route_name"]; ok {
		if stringValue := routeNameValue.GetStringValue(); stringValue != "" {
			return stringValue
		}
	}
	return "default"
}

// extractDownstreamTLS reads the connection.* ext_proc attributes into a
// policy.DownstreamTLS, or returns nil when Envoy sent no ext_proc attributes
// at all. PeerCertValid stays nil unless Envoy sent a verdict. Never log
// PeerCertificatePEM or SHA256Thumbprint.
func extractDownstreamTLS(attrs map[string]*structpb.Struct) *policy.DownstreamTLS {
	extProcAttrs, ok := attrs[constants.ExtProcFilter]
	if !ok || extProcAttrs == nil {
		return nil
	}
	tls := &policy.DownstreamTLS{}
	fields := extProcAttrs.Fields

	if v, ok := fields[constants.ExtProcAttrConnectionMTLS]; ok {
		tls.MTLS = v.GetBoolValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionPeerCertificateDigest]; ok {
		tls.SHA256Thumbprint = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionSubjectPeerCertificate]; ok {
		tls.SubjectDN = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionURISANPeerCertificate]; ok {
		tls.FirstURISAN = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionDNSSANPeerCertificate]; ok {
		tls.FirstDNSSAN = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionPeerCertificate]; ok {
		tls.PeerCertificatePEM = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionTLSVersion]; ok {
		tls.TLSVersion = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionRequestedServerName]; ok {
		tls.RequestedServerName = v.GetStringValue()
	}
	if v, ok := fields[constants.ExtProcAttrConnectionPeerCertificateValid]; ok {
		valid := v.GetBoolValue()
		tls.PeerCertValid = &valid
	}
	return tls
}

// responseCodeDetailsAttr is the CEL attribute name the router is configured to send
// with the response-headers message (see the gateway-controller's createExtProcFilter).
// Duplicated here rather than imported because the two components share no Go module.
const responseCodeDetailsAttr = "response.code_details"

// extractResponseProvenance reads Envoy's own account of who produced the response:
// "via_upstream" when the backend answered, and a specific reason string when Envoy
// generated the response itself.
//
// Empty when the router does not send the attribute, so every caller must treat "" as
// "unknown" and fall back to previous behaviour rather than assuming a local reply.
func extractResponseProvenance(req *extprocv3.ProcessingRequest) string {
	if req == nil || req.Attributes == nil {
		return ""
	}
	extProcAttrs, ok := req.Attributes[constants.ExtProcFilter]
	if !ok || extProcAttrs.Fields == nil {
		return ""
	}
	if v, ok := extProcAttrs.Fields[responseCodeDetailsAttr]; ok {
		return v.GetStringValue()
	}
	return ""
}

// skipAllProcessing returns a response that skips all processing phases
func (s *ExternalProcessorServer) skipAllProcessing(routeMetadata RouteMetadata) *extprocv3.ProcessingResponse {
	// Build analytics metadata using route metadata even when skipping policy processing
	analyticsData := extractMetadataFromRouteMetadata(routeMetadata)

	// Build the analytics struct
	analyticsStruct, err := structpb.NewStruct(analyticsData)
	if err != nil {
		// Log error but continue
		slog.Warn("Failed to build analytics struct for skip processing", "error", err)
		analyticsStruct = &structpb.Struct{Fields: make(map[string]*structpb.Value)}
	}

	// Build dynamic metadata structure
	dynamicMetadata := buildDynamicMetadata(analyticsStruct, nil, nil)

	return &extprocv3.ProcessingResponse{
		Response: &extprocv3.ProcessingResponse_RequestHeaders{
			RequestHeaders: &extprocv3.HeadersResponse{},
		},
		ModeOverride: &extprocconfigv3.ProcessingMode{
			ResponseHeaderMode:  extprocconfigv3.ProcessingMode_SKIP,
			RequestTrailerMode:  extprocconfigv3.ProcessingMode_SKIP,
			ResponseTrailerMode: extprocconfigv3.ProcessingMode_SKIP,
			RequestBodyMode:     extprocconfigv3.ProcessingMode_NONE,
			ResponseBodyMode:    extprocconfigv3.ProcessingMode_NONE,
		},
		DynamicMetadata: dynamicMetadata,
	}
}

// RouteMetadata contains metadata about the route
type RouteMetadata struct {
	RouteName               string
	APIId                   string
	APIName                 string
	APIVersion              string
	Context                 string
	OperationPath           string
	Vhost                   string
	APIKind                 string
	TemplateHandle          string
	ProviderName            string
	ProjectID               string
	AgentID                 string
	EnvironmentID           string
	DefaultUpstreamCluster  string            // Default cluster for dynamic cluster routing
	UpstreamBasePath        string            // Base path for the upstream (e.g., /anything)
	UpstreamDefinitionPaths map[string]string // Maps upstream definition names to their URL base paths

	// UpstreamDefinitionURLs maps upstream definition names to their scheme://authority,
	// for a route whose policies must see the upstream they redirect a request to — the
	// model endpoint's. Empty on every other route.
	UpstreamDefinitionURLs map[string]string

	// DefaultUpstream is this route's own compiled-in upstream (cluster name, URL, base
	// path) — whichever slot it belongs to (main or sandbox). Always present; surfaced
	// to the policy engine as the route's single default upstream.
	DefaultUpstream *policyenginev1.UpstreamInfo

	// ErrorFormat is the error shape the route opted into with error_format — a model
	// endpoint's inbound format ("openai", "anthropic" or "gemini") on its routes, ""
	// everywhere else. Ingest keeps only values
	// faultformat.IsRouteFormat recognises, so a non-empty value is always renderable.
	ErrorFormat string
}

// generateRequestID generates a unique request identifier
func (s *ExternalProcessorServer) generateRequestID() string {
	return uuid.New().String()
}
