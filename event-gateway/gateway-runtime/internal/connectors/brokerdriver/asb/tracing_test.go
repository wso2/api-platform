package asb

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors"
	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

var spanRecorder = tracetest.NewSpanRecorder()

func TestMain(m *testing.M) {
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spanRecorder)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	os.Exit(m.Run())
}

func TestStartPublishSpan_InjectsTraceContextIntoTheMessage(t *testing.T) {
	sbMsg := &azservicebus.Message{}
	ctx, span := startPublishSpan(context.Background(), "topic-a", "", sbMsg)
	defer endSpan(span, nil)

	if !span.SpanContext().IsValid() {
		t.Fatal("publish span context is not valid; the recording provider is not installed")
	}
	carried, ok := sbMsg.ApplicationProperties["traceparent"].(string)
	if !ok || carried == "" {
		t.Fatalf("message carries no traceparent property, got %v", sbMsg.ApplicationProperties)
	}
	if want := trace.SpanContextFromContext(ctx).TraceID().String(); !strings.Contains(carried, want) {
		t.Fatalf("traceparent %q does not carry the span's trace id %s", carried, want)
	}
}

func TestStartReceiveSpan_JoinsThePublishersTrace(t *testing.T) {
	sbMsg := &azservicebus.Message{}
	publishCtx, publishSpan := startPublishSpan(context.Background(), "topic-b", "", sbMsg)
	publishTrace := trace.SpanContextFromContext(publishCtx).TraceID()
	endSpan(publishSpan, nil)

	received := &azservicebus.ReceivedMessage{ApplicationProperties: sbMsg.ApplicationProperties}
	receiveCtx, receiveSpan := startReceiveSpan(context.Background(), "topic-b", "", "", received)
	defer endSpan(receiveSpan, nil)

	got := trace.SpanContextFromContext(receiveCtx).TraceID()
	if !got.IsValid() {
		t.Fatal("receive span has no valid trace id")
	}
	if got != publishTrace {
		t.Fatalf("receive trace id = %s, want the publisher's %s", got, publishTrace)
	}
}

func TestStartReceiveSpan_StartsARootWhenNothingWasCarried(t *testing.T) {
	received := &azservicebus.ReceivedMessage{}
	ctx, span := startReceiveSpan(context.Background(), "topic-c", "", "", received)
	defer endSpan(span, nil)

	if !trace.SpanContextFromContext(ctx).IsValid() {
		t.Fatal("a message with no trace context must still start a valid root span")
	}
}

func TestAsbCarrier_IgnoresANonStringProperty(t *testing.T) {
	carrier := asbCarrier{"x-eventgateway-tombstone": true, "traceparent": "00-abc-def-01"}
	if got := carrier.Get("x-eventgateway-tombstone"); got != "" {
		t.Errorf("Get on a bool property = %q, want empty", got)
	}
	if got := carrier.Get("traceparent"); got != "00-abc-def-01" {
		t.Errorf("Get on a string property = %q", got)
	}
	if got := carrier.Get("absent"); got != "" {
		t.Errorf("Get on a missing key = %q, want empty", got)
	}
	if len(carrier.Keys()) != 2 {
		t.Errorf("Keys() returned %d keys, want 2", len(carrier.Keys()))
	}
}

func TestStartPublishSpan_MirrorsTraceparentIntoDiagnosticID(t *testing.T) {
	sbMsg := &azservicebus.Message{}
	_, span := startPublishSpan(context.Background(), "topic-d", "", sbMsg)
	defer endSpan(span, nil)

	traceparent, _ := sbMsg.ApplicationProperties[propertyTraceparent].(string)
	if traceparent == "" || sbMsg.ApplicationProperties[propertyDiagnosticID] != traceparent {
		t.Fatalf("Diagnostic-Id = %v, want the traceparent %q", sbMsg.ApplicationProperties[propertyDiagnosticID], traceparent)
	}
}

func TestStartReceiveSpan_JoinsATraceCarriedOnlyInDiagnosticID(t *testing.T) {
	sbMsg := &azservicebus.Message{}
	publishCtx, publishSpan := startPublishSpan(context.Background(), "topic-e", "", sbMsg)
	endSpan(publishSpan, nil)
	props := map[string]any{propertyDiagnosticID: sbMsg.ApplicationProperties[propertyTraceparent]}

	receiveCtx, receiveSpan := startReceiveSpan(context.Background(), "topic-e", "", "", &azservicebus.ReceivedMessage{ApplicationProperties: props})
	defer endSpan(receiveSpan, nil)

	got := trace.SpanContextFromContext(receiveCtx).TraceID()
	if !got.IsValid() || got != trace.SpanContextFromContext(publishCtx).TraceID() {
		t.Fatalf("receive trace id = %s, want the sender's %s", got, trace.SpanContextFromContext(publishCtx).TraceID())
	}
}

func TestHandleMessage_ReceiveSpanRecordsRedeliveryAndDisposition(t *testing.T) {
	tests := []struct {
		name          string
		topic         string
		deliveryCount uint32
		handlerErr    error
		want          string
	}{
		{"completed", "trace-settle-complete", 1, nil, "complete"},
		{"dead-lettered redelivery", "trace-settle-deadletter", 3, errors.New("subscriber refused"), "dead_letter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Consumer{
				topic:    tt.topic,
				groupID:  "grp-trace",
				host:     "ns.servicebus.windows.net",
				receiver: &fakeReceiver{},
				mode:     settleOnHandlerResult,
				handler:  func(context.Context, *connectors.Message) error { return tt.handlerErr },
			}
			c.handleMessage(context.Background(), receivedMessage(tt.deliveryCount))

			attrs := endedSpanAttributes(t, "receive "+tt.topic)
			if got := attrs["messaging.servicebus.message.delivery_count"].AsInt64(); got != int64(tt.deliveryCount) {
				t.Errorf("delivery_count = %d, want %d", got, tt.deliveryCount)
			}
			if got := attrs["messaging.servicebus.disposition_status"].AsString(); got != tt.want {
				t.Errorf("disposition_status = %q, want %q", got, tt.want)
			}
			if got := attrs["messaging.servicebus.destination.subscription_name"].AsString(); got != "grp-trace" {
				t.Errorf("subscription_name = %q, want grp-trace", got)
			}
			if got := attrs["server.address"].AsString(); got != "ns.servicebus.windows.net" {
				t.Errorf("server.address = %q, want the namespace host", got)
			}
		})
	}
}

func TestHandleMessage_KeepsCallbackSecretsOutOfSpanDeadLetterAndLog(t *testing.T) {
	deliveryErr := fmt.Errorf("delivery request failed: %w", &url.Error{
		Op: "Post", URL: "http://wh-listener:8090/hook?token=SECRET123", Err: errors.New("connection refused"),
	})
	receiver := &fakeReceiver{}
	c := &Consumer{
		topic:    "trace-secret-deadletter",
		groupID:  "grp-trace",
		receiver: receiver,
		mode:     settleOnHandlerResult,
		handler:  func(context.Context, *connectors.Message) error { return deliveryErr },
	}
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	c.handleMessage(context.Background(), receivedMessage(1))

	texts := []string{receiver.deadLetterDescription, logs.String()}
	for _, s := range spanRecorder.Ended() {
		if s.Name() != "receive trace-secret-deadletter" && s.Name() != "dead_letter trace-secret-deadletter" {
			continue
		}
		texts = append(texts, s.Status().Description)
		for _, kv := range s.Attributes() {
			texts = append(texts, kv.Value.Emit())
		}
		for _, e := range s.Events() {
			for _, kv := range e.Attributes {
				texts = append(texts, kv.Value.Emit())
			}
		}
	}
	if !strings.Contains(logs.String(), "Dead-lettered ASB message") {
		t.Fatalf("dead-letter log line not captured: %q", logs.String())
	}
	if len(texts) < 4 {
		t.Fatalf("expected the dead-letter description and the receive span's error, got %q", texts)
	}
	for _, text := range texts {
		if strings.Contains(text, "SECRET123") {
			t.Errorf("callback token leaked: %q", text)
		}
	}
	if !strings.Contains(receiver.deadLetterDescription, `"http://wh-listener:8090/hook"`) {
		t.Errorf("dead-letter description lost the failing host and path: %q", receiver.deadLetterDescription)
	}
}

func TestHandleMessage_KeepsCallbackSecretsOutOfTheHandlerErrorLog(t *testing.T) {
	handlerErr := &url.Error{Op: "Post", URL: "http://wh-listener:8090/hook?token=SECRET123", Err: errors.New("connection refused")}
	c := &Consumer{
		topic:    "trace-secret-autocomplete",
		receiver: &fakeReceiver{},
		mode:     settleAutoComplete,
		handler:  func(context.Context, *connectors.Message) error { return handlerErr },
	}

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	c.handleMessage(context.Background(), receivedMessage(1))

	if !strings.Contains(logs.String(), "Message handler error") {
		t.Fatalf("handler error log line not captured: %q", logs.String())
	}
	if strings.Contains(logs.String(), "SECRET123") {
		t.Errorf("callback token leaked into the log: %q", logs.String())
	}
}

func TestHandleMessage_DeadLetterSpanIsAChildOfReceive(t *testing.T) {
	tests := []struct {
		name          string
		topic         string
		handlerErr    error
		deadLetterErr error
		wantSpan      bool
		wantError     bool
	}{
		{"dead-lettered", "trace-dl-span-ok", errors.New("subscriber refused"), nil, true, false},
		{"azure refused the dead-letter", "trace-dl-span-refused", errors.New("subscriber refused"), errors.New("link detached"), true, true},
		{"completed", "trace-dl-span-none", nil, nil, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Consumer{
				topic:    tt.topic,
				groupID:  "grp-trace",
				receiver: &fakeReceiver{deadLetterErr: tt.deadLetterErr},
				mode:     settleOnHandlerResult,
				handler:  func(context.Context, *connectors.Message) error { return tt.handlerErr },
			}
			c.handleMessage(context.Background(), receivedMessage(1))

			receive, deadLetter := endedSpan("receive "+tt.topic), endedSpan("dead_letter "+tt.topic)
			if receive == nil {
				t.Fatal("no receive span was ended")
			}
			if !tt.wantSpan {
				if deadLetter != nil {
					t.Fatal("a completed message got a dead_letter span")
				}
				return
			}
			if deadLetter == nil {
				t.Fatal("no dead_letter span was ended")
			}
			if deadLetter.Parent().SpanID() != receive.SpanContext().SpanID() {
				t.Error("dead_letter span is not a child of the receive span")
			}
			reason := ""
			for _, kv := range deadLetter.Attributes() {
				if kv.Key == attrDeadLetterReason {
					reason = kv.Value.AsString()
				}
			}
			if reason != "handler-failed" {
				t.Errorf("reason = %q, want handler-failed", reason)
			}
			if got := deadLetter.Status().Code == codes.Error; got != tt.wantError {
				t.Errorf("span marked as error = %v, want %v", got, tt.wantError)
			}
		})
	}
}

func endedSpan(name string) sdktrace.ReadOnlySpan {
	for _, span := range spanRecorder.Ended() {
		if span.Name() == name {
			return span
		}
	}
	return nil
}

func endedSpanAttributes(t *testing.T, name string) map[attribute.Key]attribute.Value {
	t.Helper()
	for _, span := range spanRecorder.Ended() {
		if span.Name() != name {
			continue
		}
		attrs := make(map[attribute.Key]attribute.Value)
		for _, kv := range span.Attributes() {
			attrs[kv.Key] = kv.Value
		}
		return attrs
	}
	t.Fatalf("no ended span named %q", name)
	return nil
}

func TestSpanNames_CarryTheReadableLabelAcrossTheBroker(t *testing.T) {
	ctx := tracing.WithLabel(context.Background(), "orders/v1/created")
	sbMsg := &azservicebus.Message{}
	_, publishSpan := startPublishSpan(ctx, "9c2f41e07a", "", sbMsg)
	endSpan(publishSpan, nil)

	received := &azservicebus.ReceivedMessage{ApplicationProperties: sbMsg.ApplicationProperties}
	receiveCtx, receiveSpan := startReceiveSpan(context.Background(), "9c2f41e07a", "", "", received)
	endSpan(receiveSpan, nil)

	for _, name := range []string{"publish orders/v1/created", "receive orders/v1/created"} {
		endedSpanAttributes(t, name)
	}
	if got := tracing.Label(receiveCtx); got != "orders/v1/created" {
		t.Errorf("label after receive = %q, want orders/v1/created", got)
	}
}

func TestCacheObserverDeliver_KeepsCallbackSecretsOutOfTheLog(t *testing.T) {
	const key = "orders:https://sub.example.com/hook?token=SECRET123"
	failing := func(context.Context, *connectors.Message) error { return errors.New("store unavailable") }
	o := newCacheObserver(observerState(nil), "cache-obs", failing)

	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	o.deliver(context.Background(), &connectors.Message{Topic: "cache-obs", Key: []byte(key)})

	if !strings.Contains(logs.String(), "Compacted-topic observer handler failed") {
		t.Fatalf("observer failure log line not captured: %q", logs.String())
	}
	if strings.Contains(logs.String(), "SECRET123") {
		t.Errorf("callback token leaked into the log: %q", logs.String())
	}
	if !strings.Contains(logs.String(), shortHash(key)) {
		t.Errorf("log lost the key hash that matches it to other lines: %q", logs.String())
	}
}

func TestReplayKey_KeepsCallbackSecretsOutOfTheError(t *testing.T) {
	const key = "orders:https://sub.example.com/hook?token=SECRET123"
	cause := errors.New("store unavailable")
	failing := func(context.Context, *connectors.Message) error { return cause }

	err := replayKey(context.Background(), "orders", key, []byte(`{}`), failing)

	if err == nil {
		t.Fatal("replayKey returned nil for a failing handler")
	}
	if strings.Contains(err.Error(), "SECRET123") {
		t.Errorf("callback token leaked into the error: %q", err)
	}
	if !strings.Contains(err.Error(), shortHash(key)) || !errors.Is(err, cause) {
		t.Errorf("error lost the key hash or the handler's cause: %q", err)
	}
	if err := replayKey(context.Background(), "orders", key, nil,
		func(context.Context, *connectors.Message) error { return nil }); err != nil {
		t.Errorf("replayKey returned %v for a handler that succeeded", err)
	}
}
