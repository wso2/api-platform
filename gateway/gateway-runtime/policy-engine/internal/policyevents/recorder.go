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

// Package policyevents writes the events policies report through
// policy.RecordEvent: one JSON record per event to the configured outputs
// (whatever the engine's log level), and one span event on the policy's span.
package policyevents

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/publishers"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/metrics"
)

// Directions, as written in the "direction" field.
const (
	DirectionRequest  = "request"
	DirectionResponse = "response"
)

// LogType is the fixed "log_type" of every record, for filtering in a shared pipeline.
const LogType = "policy_event"

// AttrGuardrailOutcome is the span attribute set when a guardrail bypassed or
// failed, so the step is not read as a plain pass (#3901's wso2.policy.action
// stays "allow" for a pass-through). It mirrors the policy's guardrail.outcome.
const AttrGuardrailOutcome = "wso2.guardrail.outcome"

const guardrailOutcomeKey = "guardrail.outcome"

// queueCapacity bounds the recorder's queue in front of the outputs.
// shortcut: fixed queue size, make it configurable if drops show up in production.
const queueCapacity = 4096

// envelopeKeys are the keys the engine adds. A policy attribute whose first key
// segment is one of these is dropped, so a policy cannot spoof correlation fields.
var envelopeKeys = map[string]bool{
	"time": true, "log_type": true, "event": true, "request_id": true,
	"api_name": true, "api_version": true, "operation_path": true,
	"policy_name": true, "policy_version": true, "direction": true,
	"trace_id": true, "span_id": true,
}

// otelOutput is the OTLP exporter's surface the recorder uses.
type otelOutput interface {
	PublishLogEvent(publishers.LogEvent)
	Close(ctx context.Context) error
}

type queued struct {
	line []byte
	otel *publishers.LogEvent
}

// Recorder writes policy events. One Recorder serves the whole engine; Bind
// gives each policy call its own view of it. A nil *Recorder is valid: Bind
// returns ctx unchanged and policies' RecordEvent calls become no-ops.
type Recorder struct {
	enabled       bool
	includePasses bool
	sinks         []publishers.Sink
	otel          otelOutput

	queue     chan queued
	done      chan struct{}
	stopped   chan struct{}
	closeOnce sync.Once
}

// New builds the recorder and its outputs from cfg. It fails closed: an output
// that cannot be built is an error, and the caller must refuse to start.
func New(cfg config.PolicyEventsConfig) (*Recorder, error) {
	if !cfg.Enabled {
		return newRecorder(false, cfg.IncludePasses, nil, nil, 0), nil
	}
	outputs, err := config.NormalizePolicyEventsOutputs(cfg.Outputs)
	if err != nil {
		return nil, err
	}
	var sinkNames []string
	wantOTel := false
	for _, o := range outputs {
		if o == config.PolicyEventsOutputOTel {
			wantOTel = true
			continue
		}
		sinkNames = append(sinkNames, o)
	}
	sinks, err := publishers.NewSinks(sinkNames, cfg.File, cfg.HTTP, "policy_events_", "policy_engine.policy_events")
	if err != nil {
		return nil, err
	}
	var otel otelOutput
	if wantOTel {
		o, err := publishers.NewPolicyEventsOTel(&cfg.OTel)
		if err != nil {
			closeSinks(context.Background(), sinks)
			return nil, fmt.Errorf("policy_engine.policy_events.otel: %w", err)
		}
		otel = o
	}
	slog.Info("Policy events enabled", "outputs", outputs, "includePasses", cfg.IncludePasses)
	return newRecorder(true, cfg.IncludePasses, sinks, otel, queueCapacity), nil
}

func newRecorder(enabled, includePasses bool, sinks []publishers.Sink, otel otelOutput, capacity int) *Recorder {
	r := &Recorder{enabled: enabled, includePasses: includePasses, sinks: sinks, otel: otel}
	if enabled {
		r.queue = make(chan queued, capacity)
		r.done = make(chan struct{})
		r.stopped = make(chan struct{})
		go r.run()
	}
	return r
}

// Bind returns ctx carrying a recorder for one policy call. Called by the
// executor at each call site with the policy's span context.
func (r *Recorder) Bind(ctx context.Context, policyName, policyVersion, direction string, shared *policy.SharedContext) context.Context {
	if r == nil {
		return ctx
	}
	return policy.WithEventRecorder(ctx, &bound{r: r, policyName: policyName,
		policyVersion: policyVersion, direction: direction, shared: shared})
}

// Close stops the writer after it drains the queue, then closes the outputs.
func (r *Recorder) Close(ctx context.Context) error {
	if r == nil || !r.enabled {
		return nil
	}
	r.closeOnce.Do(func() { close(r.done) })
	select {
	case <-r.stopped:
	case <-ctx.Done():
	}
	closeSinks(ctx, r.sinks)
	if r.otel != nil {
		return r.otel.Close(ctx)
	}
	return nil
}

func closeSinks(ctx context.Context, sinks []publishers.Sink) {
	for _, s := range sinks {
		_ = s.Close(ctx)
	}
}

func (r *Recorder) run() {
	defer close(r.stopped)
	for {
		select {
		case q := <-r.queue:
			r.write(q)
		case <-r.done:
			for {
				select {
				case q := <-r.queue:
					r.write(q)
				default:
					return
				}
			}
		}
	}
}

func (r *Recorder) write(q queued) {
	for _, s := range r.sinks {
		s.Write(q.line)
	}
	if r.otel != nil && q.otel != nil {
		r.otel.PublishLogEvent(*q.otel)
	}
}

func (r *Recorder) enqueue(q queued) {
	select {
	case r.queue <- q:
	default:
		if metrics.PolicyEventsDroppedTotal != nil {
			metrics.PolicyEventsDroppedTotal.WithLabelValues("queue_full").Inc()
		}
	}
}

// bound is the recorder for one policy call.
type bound struct {
	r             *Recorder
	policyName    string
	policyVersion string
	direction     string
	shared        *policy.SharedContext
}

// RecordEvent implements policy.EventRecorder. It never blocks and never fails
// the request: the span event is added in place, the record is only enqueued.
func (b *bound) RecordEvent(ctx context.Context, e policy.Event) {
	if e.Name == "" {
		return
	}
	attrs := policyAttrs(e.Attrs) // e.Content is never read
	span := trace.SpanFromContext(ctx)
	if span.IsRecording() {
		kvs := append(toOTelAttributes("", attrs), attribute.String("direction", b.direction))
		span.AddEvent(e.Name, trace.WithAttributes(kvs...))
		if outcome := stringAttr(attrs, guardrailOutcomeKey); outcome == "BYPASSED" || outcome == "FAILED" {
			span.SetAttributes(attribute.String(AttrGuardrailOutcome, outcome))
		}
	}

	r := b.r
	if !r.enabled || (e.Pass && !r.includePasses) {
		return
	}
	env := b.envelope(e.Name, trace.SpanContextFromContext(ctx))
	q := queued{line: marshalRecord(env, attrs)}
	if r.otel != nil {
		ev := publishers.LogEvent{Name: e.Name, Time: env.time, Attrs: append(env.otelAttrs(), attrs...)}
		if env.traceID != "" {
			ev.TraceID, ev.SpanID = env.traceID, env.spanID
		}
		q.otel = &ev
	}
	r.enqueue(q)
}

type envelope struct {
	time                                   time.Time
	event                                  string
	requestID, apiName, apiVersion, opPath string
	policyName, policyVersion, direction   string
	traceID, spanID                        string
}

func (b *bound) envelope(name string, sc trace.SpanContext) envelope {
	env := envelope{time: time.Now().UTC(), event: name, policyName: b.policyName,
		policyVersion: b.policyVersion, direction: b.direction}
	if s := b.shared; s != nil {
		env.requestID, env.apiName, env.apiVersion, env.opPath = s.RequestID, s.APIName, s.APIVersion, s.OperationPath
	}
	if sc.IsValid() {
		env.traceID, env.spanID = sc.TraceID().String(), sc.SpanID().String()
	}
	return env
}

// otelAttrs is the envelope as OTLP attributes; trace ids go in the record's
// own traceId/spanId fields instead.
func (env envelope) otelAttrs() []slog.Attr {
	out := []slog.Attr{slog.String("log_type", LogType), slog.String("request_id", env.requestID)}
	for _, kv := range [][2]string{{"api_name", env.apiName}, {"api_version", env.apiVersion}, {"operation_path", env.opPath}} {
		if kv[1] != "" {
			out = append(out, slog.String(kv[0], kv[1]))
		}
	}
	return append(out, slog.String("policy_name", env.policyName),
		slog.String("policy_version", env.policyVersion), slog.String("direction", env.direction))
}

// marshalRecord renders one JSON line: the envelope in a fixed order, then the
// policy's attributes with dotted keys nested ("aws.bedrock.guardrail.id"
// becomes {"aws":{"bedrock":{"guardrail":{"id":…}}}}).
func marshalRecord(env envelope, attrs []slog.Attr) []byte {
	var sb strings.Builder
	sb.WriteByte('{')
	first := true
	field := func(k string, v any) {
		if !first {
			sb.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(k)
		sb.Write(kb)
		sb.WriteByte(':')
		vb, err := json.Marshal(v)
		if err != nil {
			vb, _ = json.Marshal(fmt.Sprint(v))
		}
		sb.Write(vb)
	}
	field("time", env.time.Format(time.RFC3339Nano))
	field("log_type", LogType)
	field("event", env.event)
	field("request_id", env.requestID)
	for _, kv := range [][2]string{{"api_name", env.apiName}, {"api_version", env.apiVersion}, {"operation_path", env.opPath}} {
		if kv[1] != "" {
			field(kv[0], kv[1])
		}
	}
	field("policy_name", env.policyName)
	field("policy_version", env.policyVersion)
	field("direction", env.direction)
	if env.traceID != "" {
		field("trace_id", env.traceID)
		field("span_id", env.spanID)
	}
	tree, order := nest(attrs)
	for _, k := range order {
		field(k, tree[k])
	}
	sb.WriteByte('}')
	return []byte(sb.String())
}

// nest builds the nested form of attrs, returning top-level keys in first-seen
// order. A key that conflicts with an earlier one (a value where an object is
// needed, or the reverse) keeps the earlier one.
func nest(attrs []slog.Attr) (map[string]any, []string) {
	root := map[string]any{}
	var order []string
	var put func(m map[string]any, path []string, v any, top bool)
	put = func(m map[string]any, path []string, v any, top bool) {
		head := path[0]
		existing, seen := m[head]
		if len(path) == 1 {
			if !seen {
				m[head] = v
				if top {
					order = append(order, head)
				}
			}
			return
		}
		child, ok := existing.(map[string]any)
		if seen && !ok {
			return
		}
		if !seen {
			child = map[string]any{}
			m[head] = child
			if top {
				order = append(order, head)
			}
		}
		put(child, path[1:], v, false)
	}
	var walk func(prefix string, in []slog.Attr)
	walk = func(prefix string, in []slog.Attr) {
		for _, a := range in {
			v := a.Value.Resolve()
			if v.Kind() == slog.KindGroup {
				walk(prefix+a.Key+".", v.Group())
				continue
			}
			put(root, strings.Split(prefix+a.Key, "."), jsonValue(v), true)
		}
	}
	walk("", attrs)
	return root, order
}

func jsonValue(v slog.Value) any {
	switch v.Kind() {
	case slog.KindString:
		return v.String()
	case slog.KindInt64:
		return v.Int64()
	case slog.KindUint64:
		return v.Uint64()
	case slog.KindFloat64:
		return v.Float64()
	case slog.KindBool:
		return v.Bool()
	case slog.KindDuration:
		return v.Duration().String()
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano)
	default:
		return v.Any()
	}
}

// policyAttrs drops attributes that collide with an envelope key, and empty keys.
func policyAttrs(in []slog.Attr) []slog.Attr {
	out := make([]slog.Attr, 0, len(in))
	for _, a := range in {
		first, _, _ := strings.Cut(a.Key, ".")
		if a.Key == "" || envelopeKeys[first] {
			continue
		}
		out = append(out, a)
	}
	return out
}

func stringAttr(attrs []slog.Attr, key string) string {
	for _, a := range attrs {
		if a.Key == key && a.Value.Kind() == slog.KindString {
			return a.Value.String()
		}
	}
	return ""
}
