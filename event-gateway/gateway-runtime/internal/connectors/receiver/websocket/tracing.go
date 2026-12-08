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

package websocket

import (
	"context"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

const tracerName = "github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors/receiver/websocket"

const (
	attrChannel      = "websocket.channel"
	attrConnectionID = "websocket.connection.id"
	attrShortCircuit = "policy.short_circuit"
)

func tracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

func (e *WebBrokerApiReceiver) channelLabel(channel string) string {
	return strings.Trim(e.channel.Context, "/") + "/" + channel
}

// startConnectSpan covers the handshake only, continuing the client's trace
// when it sent a traceparent header.
func (e *WebBrokerApiReceiver) startConnectSpan(r *http.Request) (context.Context, trace.Span) {
	ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
	attrs := append(append([]attribute.KeyValue{}, e.apiAttrs...), semconv.HTTPRoute(e.channel.Context))
	return tracer().Start(ctx, "connect "+strings.Trim(e.channel.Context, "/"),
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attrs...))
}

func endConnectSpan(span trace.Span, status int, err error) {
	if status > 0 {
		span.SetAttributes(semconv.HTTPResponseStatusCode(status))
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	} else if status >= http.StatusInternalServerError {
		span.SetStatus(codes.Error, http.StatusText(status))
	}
	span.End()
}

// startMessageSpan opens a produce or consume span for one message.
func (e *WebBrokerApiReceiver) startMessageSpan(ctx context.Context, op string, conn *brokerApiConnection) (context.Context, trace.Span) {
	label := e.channelLabel(conn.channelName)
	attrs := append(append([]attribute.KeyValue{}, e.apiAttrs...),
		attribute.String(attrChannel, conn.channelName),
		attribute.String(attrConnectionID, conn.connID))
	return tracer().Start(tracing.WithLabel(ctx, label), op+" "+label,
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(attrs...),
		trace.WithLinks(trace.Link{SpanContext: conn.connectSC}))
}

func endMessageSpan(span trace.Span, shortCircuited bool, err error) {
	span.SetAttributes(attribute.Bool(attrShortCircuit, shortCircuited))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}
