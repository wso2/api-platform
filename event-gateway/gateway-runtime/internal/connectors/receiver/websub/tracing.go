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

package websub

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/tracing"
)

const tracerName = "github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/connectors/receiver/websub"

const (
	attrHubMode       = "websub.hub.mode"
	attrChannel       = "websub.channel"
	attrCallback      = "websub.callback.url"
	attrLeaseSeconds  = "websub.lease_seconds"
	attrAttempts      = "websub.delivery.attempts"
	attrRetryDelayMs  = "websub.delivery.retry_delay_ms"
	eventRetryWaiting = "retry scheduled"
)

func tracer() trace.Tracer {
	return otel.Tracer(tracerName)
}

// traceRequests opens a server span for each request, continuing the caller's
// trace when it sent a traceparent header.
func traceRequests(route string, apiAttrs []attribute.KeyValue, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx, span := tracer().Start(ctx, r.Method+" "+route,
			trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(append([]attribute.KeyValue{
				semconv.HTTPRequestMethodKey.String(r.Method),
				semconv.HTTPRoute(route),
				semconv.URLPath(r.URL.Path),
			}, apiAttrs...)...))
		defer span.End()

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r.WithContext(ctx))

		span.SetAttributes(semconv.HTTPResponseStatusCode(rec.status))
		if rec.status >= http.StatusInternalServerError {
			span.SetStatus(codes.Error, http.StatusText(rec.status))
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// startDeliverySpan covers one message's delivery to one subscriber, across
// every attempt and the waits between them.
func (d *Deliverer) startDeliverySpan(ctx context.Context, callbackURL, topic string) (context.Context, trace.Span) {
	attrs := append(callbackAttributes(callbackURL), semconv.MessagingDestinationName(topic))
	attrs = append(attrs, d.apiAttrs...)
	if channel := d.topicChannels[topic]; channel != "" {
		attrs = append(attrs, attribute.String(attrChannel, channel))
	}
	name := "deliver → " + callbackHost(callbackURL)
	if label := tracing.Label(ctx); label != "" {
		name = "deliver " + label + " → " + callbackHost(callbackURL)
	}
	return tracer().Start(ctx, name,
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(attrs...))
}

func endDeliverySpan(span trace.Span, attempts int, err error) {
	span.SetAttributes(attribute.Int(attrAttempts, attempts))
	if err != nil {
		err = tracing.SafeError(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

// startAttemptSpan opens the client span for one POST; a retry carries
// http.request.resend_count, the OpenTelemetry attribute for a resent request.
func startAttemptSpan(ctx context.Context, callbackURL string, attempt int) (context.Context, trace.Span) {
	attrs := append(callbackAttributes(callbackURL), semconv.HTTPRequestMethodKey.String(http.MethodPost))
	if attempt > 0 {
		attrs = append(attrs, semconv.HTTPRequestResendCount(attempt))
	}
	return tracer().Start(ctx, http.MethodPost+" "+callbackHost(callbackURL),
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attrs...))
}

// startVerifySpan opens the client span for the GET that checks a subscriber
// really asked to (un)subscribe.
func startVerifySpan(ctx context.Context, callbackURL, mode string) (context.Context, trace.Span) {
	attrs := append(callbackAttributes(callbackURL),
		semconv.HTTPRequestMethodKey.String(http.MethodGet),
		attribute.String(attrHubMode, mode))
	return tracer().Start(ctx, "verify "+callbackHost(callbackURL),
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attrs...))
}

// injectTraceContext replaces any trace headers copied from the published
// message, so the subscriber continues this attempt's span.
func injectTraceContext(ctx context.Context, header http.Header) {
	header.Del("Traceparent")
	header.Del("Tracestate")
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(header))
}

// endClientSpan closes a delivery attempt or verification span.
func endClientSpan(span trace.Span, status int, err error) {
	if status > 0 {
		span.SetAttributes(semconv.HTTPResponseStatusCode(status))
	}
	if err != nil {
		errorType := "transport"
		if status > 0 {
			errorType = strconv.Itoa(status)
		}
		span.SetAttributes(semconv.ErrorTypeKey.String(errorType))
		err = tracing.SafeError(err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

func callbackHost(callbackURL string) string {
	if u, err := url.Parse(callbackURL); err == nil && u.Host != "" {
		return u.Host
	}
	return "subscriber"
}

// channelLabel names a channel as "orders/v1/created"; empty when the API path
// is unknown, so the hashed topic name is used instead.
func channelLabel(apiPath, channel string) string {
	if apiPath == "" {
		return ""
	}
	return apiPath + "/" + channel
}

// syncContext labels the subscription-sync publish so it reads as such inside
// the subscribe request's trace.
func (h *HubHandler) syncContext(ctx context.Context) context.Context {
	if h.apiPath == "" {
		return ctx
	}
	return tracing.WithLabel(ctx, "subscription-sync "+h.apiPath)
}

// safeCallback is the callback without its query or credentials, or "" when it
// does not parse.
func safeCallback(callbackURL string) string {
	u, err := url.Parse(callbackURL)
	if err != nil || callbackURL == "" {
		return ""
	}
	return tracing.SafeURL(u)
}

func callbackAttributes(callbackURL string) []attribute.KeyValue {
	u, err := url.Parse(callbackURL)
	if err != nil {
		return nil
	}
	attrs := []attribute.KeyValue{semconv.URLFull(tracing.SafeURL(u)), semconv.ServerAddress(u.Hostname())}
	if port, err := strconv.Atoi(u.Port()); err == nil {
		attrs = append(attrs, semconv.ServerPort(port))
	}
	return attrs
}
