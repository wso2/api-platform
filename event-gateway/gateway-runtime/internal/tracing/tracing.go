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

// Package tracing initialises the event gateway's OpenTelemetry tracer. Unlike the
// policy-engine's, TLS is on by default and a zero sampling rate is refused.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/wso2/api-platform/event-gateway/gateway-runtime/internal/config"
)

const (
	defaultEndpoint       = "otel-collector:4317"
	defaultServiceName    = "event-gateway"
	defaultServiceVersion = "1.0.0"
	defaultBatchTimeout   = time.Second
	defaultMaxBatchSize   = 512
	shutdownTimeout       = 5 * time.Second
)

func Init(cfg config.TracingConfig) (func(), error) {
	noop := func() {}
	if !cfg.Enabled {
		slog.Info("Tracing is disabled by configuration")
		return noop, nil
	}

	ctx := context.Background()
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}

	opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(endpoint)}
	if cfg.Insecure {
		slog.Warn("Exporting traces over an insecure connection", "endpoint", endpoint)
		opts = append(opts, otlptracegrpc.WithInsecure())
	}

	exporter, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create the OTLP trace exporter: %w", err)
	}
	// Closed on every failure after this point, so a half-initialised exporter
	// does not keep a connection open for the life of the process.
	started := false
	defer func() {
		if started {
			return
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := exporter.Shutdown(shutdownCtx); err != nil {
			slog.Error("Failed to shut down the trace exporter after a failed init", "error", err)
		}
	}()

	res, err := buildResource(ctx, cfg)
	if err != nil {
		return nil, err
	}

	batchTimeout := cfg.BatchTimeout
	if batchTimeout <= 0 {
		batchTimeout = defaultBatchTimeout
	}
	maxBatch := cfg.MaxExportBatchSize
	if maxBatch <= 0 {
		maxBatch = defaultMaxBatchSize
	}

	var sampler sdktrace.Sampler
	if cfg.SamplingRate >= 1 {
		sampler = sdktrace.AlwaysSample()
	} else {
		sampler = sdktrace.TraceIDRatioBased(cfg.SamplingRate)
	}

	provider := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter,
			sdktrace.WithBatchTimeout(batchTimeout),
			sdktrace.WithMaxExportBatchSize(maxBatch),
		),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
	)

	otel.SetTracerProvider(provider)
	// W3C trace context, which is what travels in the ASB message property that
	// carries a trace across the broker.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	slog.Info("Tracing initialised", "endpoint", endpoint, "sampling_rate", cfg.SamplingRate)
	started = true

	return func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		if err := provider.Shutdown(shutdownCtx); err != nil {
			slog.Error("Failed to shut down the tracer provider", "error", err)
		}
	}, nil
}

// buildResource describes this process, merging configured attributes over
// OTEL_RESOURCE_ATTRIBUTES; configured ones win.
func buildResource(ctx context.Context, cfg config.TracingConfig) (*resource.Resource, error) {
	serviceName := cfg.ServiceName
	if serviceName == "" {
		serviceName = defaultServiceName
	}
	serviceVersion := cfg.ServiceVersion
	if serviceVersion == "" {
		serviceVersion = defaultServiceVersion
	}

	attrs := make([]attribute.KeyValue, 0, len(cfg.ResourceAttributes)+2)
	for k, v := range cfg.ResourceAttributes {
		attrs = append(attrs, attribute.String(k, v))
	}
	attrs = append(attrs,
		semconv.ServiceName(serviceName),
		semconv.ServiceVersion(serviceVersion),
	)

	res, err := resource.New(ctx, resource.WithAttributes(attrs...))
	if err != nil {
		return nil, fmt.Errorf("failed to build the trace resource: %w", err)
	}
	return res, nil
}

type labelKey struct{}

// WithLabel names what a message belongs to, such as "orders/v1/created", so
// span names can show it instead of the hashed broker topic.
func WithLabel(ctx context.Context, label string) context.Context {
	if label == "" {
		return ctx
	}
	return context.WithValue(ctx, labelKey{}, label)
}

// Label returns the label set by WithLabel, or "" when there is none.
func Label(ctx context.Context) string {
	label, _ := ctx.Value(labelKey{}).(string)
	return label
}

// APIAttributes identify the API on a top-level span. The names match the API
// gateway's policy engine, so both products' spans read the same way.
func APIAttributes(name, version, context, mode string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("api_name", name),
		attribute.String("api_version", version),
		attribute.String("api_context", context),
		attribute.String("api_type", apiType(mode)),
	}
}

func apiType(mode string) string {
	switch mode {
	case "websub":
		return "WebSubApi"
	case "protocol-mediation":
		return "WebBrokerApi"
	}
	return mode
}

// SafeURL drops the query and credentials, which may carry a subscriber's tokens.
func SafeURL(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

// SafeError hides the query and credentials of the URL inside an HTTP client error.
func SafeError(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	clean := *ue
	clean.URL = "subscriber"
	if u, perr := url.Parse(ue.URL); perr == nil {
		clean.URL = SafeURL(u)
	}
	return errors.New(strings.Replace(err.Error(), ue.Error(), clean.Error(), 1))
}
