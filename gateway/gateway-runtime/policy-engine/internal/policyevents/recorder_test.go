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

package policyevents

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	policy "github.com/wso2/api-platform/sdk/core/policy/v1alpha2"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/analytics/publishers"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

type memSink struct {
	mu    sync.Mutex
	lines []string
	block chan struct{} // when set, Write waits on it
}

func (s *memSink) Write(line []byte) {
	if s.block != nil {
		<-s.block
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, string(line))
}
func (s *memSink) Close(context.Context) error { return nil }
func (s *memSink) Name() string                { return "mem" }
func (s *memSink) got() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lines...)
}

type memOTel struct {
	mu     sync.Mutex
	events []publishers.LogEvent
}

func (o *memOTel) PublishLogEvent(e publishers.LogEvent) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, e)
}
func (o *memOTel) Close(context.Context) error { return nil }

var shared = &policy.SharedContext{RequestID: "req-1", APIName: "support-assistant",
	APIVersion: "v1", OperationPath: "/chat/completions"}

func guardrailEvent(outcome string, pass bool) policy.Event {
	return policy.Event{
		Name: "guardrail.evaluation",
		Attrs: []slog.Attr{
			slog.String("aws.bedrock.guardrail.id", "gr-abc123"),
			slog.String("aws.bedrock.guardrail.version", "1"),
			slog.String("guardrail.outcome", outcome),
			slog.String("guardrail.action", "MASK"),
			slog.Any("guardrail.matched", []string{"pii:EMAIL=2", "pii:PHONE=1"}),
			slog.Int("guardrail.count", 3),
			slog.String("request_id", "spoofed"),
		},
		Content: []slog.Attr{slog.String("body", "alice@example.com")},
		Pass:    pass,
	}
}

// record runs one event through a recorder bound like the executor binds it,
// closes the recorder so the writer has drained, and returns the sink's lines.
func record(t *testing.T, r *Recorder, ctx context.Context, e policy.Event) {
	t.Helper()
	ctx = r.Bind(ctx, "aws-bedrock-guardrail", "v1.6.0", DirectionRequest, shared)
	policy.RecordEvent(ctx, e)
	require.NoError(t, r.Close(context.Background()))
}

func decode(t *testing.T, line string) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(line), &m), line)
	return m
}

func TestRecordWritesEnvelopeAndNestedAttrs(t *testing.T) {
	sink := &memSink{}
	r := newRecorder(true, false, []publishers.Sink{sink}, nil, 8)
	record(t, r, context.Background(), guardrailEvent("INTERVENED", false))

	lines := sink.got()
	require.Len(t, lines, 1)
	assert.True(t, strings.HasPrefix(lines[0], `{"time":`), "envelope comes first: %s", lines[0])
	m := decode(t, lines[0])
	for k, want := range map[string]any{
		"log_type": "policy_event", "event": "guardrail.evaluation", "request_id": "req-1",
		"api_name": "support-assistant", "api_version": "v1", "operation_path": "/chat/completions",
		"policy_name": "aws-bedrock-guardrail", "policy_version": "v1.6.0", "direction": "request",
	} {
		assert.Equal(t, want, m[k], k)
	}
	assert.NotContains(t, m, "trace_id", "no span context, no trace ids")
	assert.Equal(t, map[string]any{"bedrock": map[string]any{"guardrail": map[string]any{"id": "gr-abc123", "version": "1"}}}, m["aws"])
	assert.Equal(t, map[string]any{"outcome": "INTERVENED", "action": "MASK",
		"matched": []any{"pii:EMAIL=2", "pii:PHONE=1"}, "count": float64(3)}, m["guardrail"])
	assert.NotContains(t, lines[0], "spoofed", "a policy must not override an envelope key")
	assert.NotContains(t, lines[0], "alice@example.com", "Content is never written")
}

func TestRecordOmitsUnsetAPIFields(t *testing.T) {
	sink := &memSink{}
	r := newRecorder(true, false, []publishers.Sink{sink}, nil, 8)
	ctx := r.Bind(context.Background(), "p", "v1", DirectionResponse, &policy.SharedContext{RequestID: "r"})
	policy.RecordEvent(ctx, policy.Event{Name: "x.y"})
	require.NoError(t, r.Close(context.Background()))
	m := decode(t, sink.got()[0])
	assert.NotContains(t, m, "api_name")
	assert.NotContains(t, m, "operation_path")
	assert.Equal(t, "response", m["direction"])
}

func TestPassEventsAndSwitches(t *testing.T) {
	cases := map[string]struct {
		enabled, includePasses, pass bool
		wantLines                    int
	}{
		"pass, include_passes off (default)": {enabled: true, pass: true, wantLines: 0},
		"pass, include_passes on":            {enabled: true, includePasses: true, pass: true, wantLines: 1},
		"intervention":                       {enabled: true, wantLines: 1},
		"disabled":                           {enabled: false, wantLines: 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			sink := &memSink{}
			r := newRecorder(tc.enabled, tc.includePasses, []publishers.Sink{sink}, nil, 8)
			record(t, r, context.Background(), guardrailEvent("NONE", tc.pass))
			assert.Len(t, sink.got(), tc.wantLines)
		})
	}
}

func TestEmptyNameIsIgnored(t *testing.T) {
	sink := &memSink{}
	r := newRecorder(true, true, []publishers.Sink{sink}, nil, 8)
	record(t, r, context.Background(), policy.Event{})
	assert.Empty(t, sink.got())
}

func TestNilRecorderBindIsNoop(t *testing.T) {
	var r *Recorder
	ctx := context.Background()
	assert.Equal(t, ctx, r.Bind(ctx, "p", "v", DirectionRequest, shared))
	policy.RecordEvent(r.Bind(ctx, "p", "v", DirectionRequest, shared), policy.Event{Name: "x.y"})
	assert.NoError(t, r.Close(ctx))
}

// A slow or stuck output must never block the request: the recorder only
// enqueues, and a full queue drops.
func TestFullQueueDropsWithoutBlocking(t *testing.T) {
	sink := &memSink{block: make(chan struct{})}
	r := newRecorder(true, false, []publishers.Sink{sink}, nil, 1)
	ctx := r.Bind(context.Background(), "p", "v1", DirectionRequest, shared)

	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			policy.RecordEvent(ctx, policy.Event{Name: "x.y"})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RecordEvent blocked on a stuck output")
	}
	close(sink.block)
	require.NoError(t, r.Close(context.Background()))
	assert.Less(t, len(sink.got()), 100, "a stuck output must cost events, not latency")
}

func TestOTelOutputGetsTraceFields(t *testing.T) {
	otel := &memOTel{}
	r := newRecorder(true, false, nil, otel, 8)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	ctx, span := tp.Tracer("t").Start(context.Background(), "policy.request.aws-bedrock-guardrail")
	defer span.End()
	record(t, r, ctx, guardrailEvent("INTERVENED", false))

	require.Len(t, otel.events, 1)
	ev := otel.events[0]
	assert.Equal(t, "guardrail.evaluation", ev.Name)
	assert.Equal(t, span.SpanContext().TraceID().String(), ev.TraceID)
	assert.Equal(t, span.SpanContext().SpanID().String(), ev.SpanID)
	keys := map[string]bool{}
	for _, a := range ev.Attrs {
		keys[a.Key] = true
		assert.NotEqual(t, "spoofed", a.Value.String())
	}
	assert.True(t, keys["request_id"] && keys["policy_name"] && keys["guardrail.outcome"])
}

// ─── Trace side ───────────────────────────────────────────────────────────────

func spanRecorder(sampler sdktrace.Sampler) (*tracetest.SpanRecorder, trace.Tracer) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler), sdktrace.WithSpanProcessor(sr))
	return sr, tp.Tracer("t")
}

func TestSampledSpanGetsEventMatchingRecord(t *testing.T) {
	sr, tracer := spanRecorder(sdktrace.AlwaysSample())
	sink := &memSink{}
	r := newRecorder(true, false, []publishers.Sink{sink}, nil, 8)
	ctx, span := tracer.Start(context.Background(), "policy.request.aws-bedrock-guardrail")
	record(t, r, ctx, guardrailEvent("INTERVENED", false))
	span.End()

	ended := sr.Ended()
	require.Len(t, ended, 1)
	require.Len(t, ended[0].Events(), 1)
	ev := ended[0].Events()[0]
	assert.Equal(t, "guardrail.evaluation", ev.Name)
	attrs := map[string]string{}
	for _, kv := range ev.Attributes {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	assert.Equal(t, "gr-abc123", attrs["aws.bedrock.guardrail.id"])
	assert.Equal(t, "MASK", attrs["guardrail.action"])
	assert.Equal(t, "3", attrs["guardrail.count"])
	assert.Equal(t, "request", attrs["direction"])
	assert.NotContains(t, attrs, "policy_name", "the span already carries the policy")
	assert.NotContains(t, attrs, "request_id", "a colliding policy key is dropped on the span too")
	for _, v := range attrs {
		assert.NotContains(t, v, "alice@example.com")
	}

	m := decode(t, sink.got()[0])
	assert.Equal(t, ended[0].SpanContext().TraceID().String(), m["trace_id"])
	assert.Equal(t, ended[0].SpanContext().SpanID().String(), m["span_id"])
}

func TestUnsampledSpanStillCorrelatesRecord(t *testing.T) {
	sr, tracer := spanRecorder(sdktrace.NeverSample())
	sink := &memSink{}
	r := newRecorder(true, false, []publishers.Sink{sink}, nil, 8)
	ctx, span := tracer.Start(context.Background(), "policy.request.p")
	record(t, r, ctx, guardrailEvent("INTERVENED", false))
	span.End()

	assert.Empty(t, sr.Ended(), "an unsampled span is not recorded")
	m := decode(t, sink.got()[0])
	assert.NotEmpty(t, m["trace_id"], "ids are written for a valid span context, sampled or not")
}

func TestDisabledStillAddsSpanEvent(t *testing.T) {
	sr, tracer := spanRecorder(sdktrace.AlwaysSample())
	r := newRecorder(false, false, nil, nil, 0)
	ctx, span := tracer.Start(context.Background(), "policy.request.p")
	record(t, r, ctx, guardrailEvent("NONE", true))
	span.End()
	require.Len(t, sr.Ended()[0].Events(), 1, "trace events are governed by [tracing], not policy_events.enabled")
}

func TestBypassMarksSpan(t *testing.T) {
	for outcome, want := range map[string]bool{"BYPASSED": true, "FAILED": true, "INTERVENED": false, "NONE": false} {
		t.Run(outcome, func(t *testing.T) {
			sr, tracer := spanRecorder(sdktrace.AlwaysSample())
			r := newRecorder(true, false, []publishers.Sink{&memSink{}}, nil, 8)
			ctx, span := tracer.Start(context.Background(), "policy.request.p")
			record(t, r, ctx, guardrailEvent(outcome, outcome == "NONE"))
			span.End()
			var got string
			for _, kv := range sr.Ended()[0].Attributes() {
				if string(kv.Key) == AttrGuardrailOutcome {
					got = kv.Value.AsString()
				}
			}
			if want {
				assert.Equal(t, outcome, got)
			} else {
				assert.Empty(t, got)
			}
		})
	}
}

func TestNewBuildsFileOutputAndFailsClosed(t *testing.T) {
	cfg := config.PolicyEventsConfig{Enabled: true, Outputs: []string{"file"},
		File: config.TrafficLogFileConfig{Path: t.TempDir() + "/pe.log", MaxSizeMB: 1}}
	r, err := New(cfg)
	require.NoError(t, err)
	require.NoError(t, r.Close(context.Background()))

	cfg.File.Path = "relative.log"
	_, err = New(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "policy_engine.policy_events.file")
}

// SC-004: the request-path cost of one event (envelope, serialisation, enqueue).
func BenchmarkRecordEvent(b *testing.B) {
	r := newRecorder(true, false, []publishers.Sink{&memSink{}}, nil, queueCapacity)
	defer func() { _ = r.Close(context.Background()) }()
	ctx := r.Bind(context.Background(), "aws-bedrock-guardrail", "v1.6.0", DirectionRequest, shared)
	e := guardrailEvent("INTERVENED", false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		policy.RecordEvent(ctx, e)
	}
}
