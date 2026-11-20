// --------------------------------------------------------------------
// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.
// --------------------------------------------------------------------

package asb

import (
	"context"

	"github.com/Azure/azure-sdk-for-go/sdk/messaging/azservicebus"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

const (
	propertyTraceparent  = "traceparent"
	propertyDiagnosticID = "Diagnostic-Id"

	// The lock lapsed mid-handler, so Azure redelivers the message later.
	eventLockLost = "message lock lost"

	attrDeadLetterReason      = "messaging.servicebus.dead_letter.reason"
	attrDeadLetterDescription = "messaging.servicebus.dead_letter.description"
)

const tracerName = "github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors/brokerdriver/asb"

func tracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

// asbCarrier adapts a message's application properties to a TextMapCarrier.
type asbCarrier map[string]any

func (c asbCarrier) Get(key string) string {
	if value, ok := c[key].(string); ok {
		return value
	}
	return ""
}

func (c asbCarrier) Set(key, value string) { c[key] = value }

func (c asbCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for key := range c {
		keys = append(keys, key)
	}
	return keys
}

// startPublishSpan opens a producer span and writes its context into the
// message, so the consumer on the far side becomes a child rather than a root.
func startPublishSpan(ctx context.Context, topic, host string, sbMsg *azservicebus.Message) (context.Context, trace.Span) {
	name := tracing.Label(ctx)
	if name == "" {
		name = topic
	}
	ctx, span := tracer().Start(ctx, "publish "+name,
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemServicebus,
			semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationTypePublish,
		),
	)
	if host != "" {
		span.SetAttributes(semconv.ServerAddress(host))
	}

	if sbMsg.ApplicationProperties == nil {
		sbMsg.ApplicationProperties = map[string]any{}
	}
	carrier := asbCarrier(sbMsg.ApplicationProperties)
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	// Carried so the receiving side can use the same readable name.
	if name != topic {
		carrier.Set(applicationPropertyLabel, name)
	}
	if traceparent := carrier.Get(propertyTraceparent); traceparent != "" {
		carrier.Set(propertyDiagnosticID, traceparent)
	}

	return ctx, span
}

// startReceiveSpan opens a consumer span parented on the producer's trace
// context in the message, or a new root if there is none.
func startReceiveSpan(ctx context.Context, topic, subscription, host string, rm *azservicebus.ReceivedMessage) (context.Context, trace.Span) {
	ctx = otel.GetTextMapPropagator().Extract(ctx, receivedCarrier(rm.ApplicationProperties))
	name := topic
	if label := asbCarrier(rm.ApplicationProperties).Get(applicationPropertyLabel); label != "" {
		name = label
		ctx = tracing.WithLabel(ctx, label)
	}

	// A delivery count above 1 marks a redelivery of a message that was not settled.
	attrs := []attribute.KeyValue{
		semconv.MessagingSystemServicebus,
		semconv.MessagingDestinationName(topic),
		semconv.MessagingOperationTypeReceive,
		semconv.MessagingServicebusMessageDeliveryCount(int(rm.DeliveryCount)),
	}
	if rm.MessageID != "" {
		attrs = append(attrs, semconv.MessagingMessageID(rm.MessageID))
	}
	if subscription != "" {
		attrs = append(attrs, semconv.MessagingServicebusDestinationSubscriptionName(subscription))
	}
	if host != "" {
		attrs = append(attrs, semconv.ServerAddress(host))
	}
	opts := []trace.SpanStartOption{trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(attrs...)}

	// Started as a child of the extracted remote context, so a publish and its
	// delivery share one trace across the broker.
	return tracer().Start(ctx, "receive "+name, opts...)
}

// startDeadLetterSpan times the call that moves a message to the dead-letter
// queue, as a child of its receive span.
func startDeadLetterSpan(ctx context.Context, topic, host, reason, description string) trace.Span {
	name := tracing.Label(ctx)
	if name == "" {
		name = topic
	}
	attrs := []attribute.KeyValue{
		semconv.MessagingSystemServicebus,
		semconv.MessagingDestinationName(topic),
		semconv.MessagingOperationTypeSettle,
		semconv.MessagingOperationName("dead_letter"),
		attribute.String(attrDeadLetterReason, reason),
		attribute.String(attrDeadLetterDescription, description),
	}
	if host != "" {
		attrs = append(attrs, semconv.ServerAddress(host))
	}
	_, span := tracer().Start(ctx, "dead_letter "+name,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	return span
}

// receivedCarrier falls back to Diagnostic-Id for a message sent by another
// Azure SDK, which carries the trace context only there.
func receivedCarrier(props map[string]any) asbCarrier {
	carrier := asbCarrier(props)
	if carrier.Get(propertyTraceparent) != "" {
		return carrier
	}
	if diagnosticID := carrier.Get(propertyDiagnosticID); diagnosticID != "" {
		return asbCarrier{propertyTraceparent: diagnosticID}
	}
	return carrier
}

// endSpan closes a span, recording err when there is one. Kept in one place so
// every span in the driver reports failure the same way.
func endSpan(span trace.Span, err error) {
	if err != nil {
		err = tracing.SafeError(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

// compile-time proof the carrier still satisfies the propagator's interface.
var _ propagation.TextMapCarrier = asbCarrier(nil)
