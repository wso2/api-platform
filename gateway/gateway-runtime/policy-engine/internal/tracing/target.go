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

package tracing

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc/credentials"
)

// retireTimeout bounds how long a replaced exporter may finish its exports.
const retireTimeout = 30 * time.Second

// Target is the span exporter whose destination gateway-controller can change at run time:
// it sends spans where the config file says until Set, and again after Clear. A change
// never blocks span exports or requests: exports already running finish on the exporter
// they started on, which is then shut down.
type Target struct {
	// newExporter builds the exporter for an endpoint and token; replaceable in tests.
	newExporter func(endpoint, token string) (sdktrace.SpanExporter, error)

	current atomic.Pointer[slot]

	mu       sync.Mutex
	fallback sdktrace.SpanExporter
	set      bool
	endpoint string
	token    string
	closed   bool
}

// slot is one exporter spans go to; nil exp drops them (tracing off). Exports hold mu for
// reading, so retiring a slot waits for them.
type slot struct {
	mu      sync.RWMutex
	exp     sdktrace.SpanExporter
	own     bool
	retired bool
}

var _ sdktrace.SpanExporter = (*Target)(nil)

// NewTarget returns a target that drops spans until InitTracerWithTarget gives it the config
// file's exporter.
func NewTarget() *Target {
	t := &Target{newExporter: newTargetExporter}
	t.current.Store(&slot{})
	return t
}

// useFallback makes exp, the config file's exporter, the one spans go to without a Set.
func (t *Target) useFallback(exp sdktrace.SpanExporter) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fallback = exp
	if !t.set {
		t.swap(&slot{exp: exp})
	}
}

// Set sends spans to endpoint, http(s)://host:port, with token as a bearer token; an empty
// endpoint drops them (tracing off). An endpoint that can't be used keeps the current one.
// The token is never logged.
func (t *Target) Set(endpoint, token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || (t.set && t.endpoint == endpoint && t.token == token) {
		return
	}
	next := &slot{}
	if endpoint != "" {
		exp, err := t.newExporter(endpoint, token)
		if err != nil {
			slog.Error("Kept the current span exporter: failed to build one for gateway-controller's tracing target",
				"endpoint", endpoint, "error", err)
			return
		}
		next = &slot{exp: exp, own: true}
	}
	t.swap(next)
	t.set, t.endpoint, t.token = true, endpoint, token
	if endpoint == "" {
		slog.Info("Tracing is off: gateway-controller's tracing target names no endpoint")
		return
	}
	slog.Info("Sending spans to gateway-controller's tracing target", "endpoint", endpoint)
}

// Clear sends spans where the config file says again.
func (t *Target) Clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || !t.set {
		return
	}
	t.swap(&slot{exp: t.fallback})
	t.set, t.endpoint, t.token = false, "", ""
	slog.Info("Sending spans where the config file says: gateway-controller has no tracing target")
}

// swap makes next the slot spans go to and retires the one before in the background.
// Callers hold t.mu.
func (t *Target) swap(next *slot) {
	old := t.current.Swap(next)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), retireTimeout)
		defer cancel()
		if err := retire(ctx, old); err != nil {
			slog.Warn("Failed to shut down the replaced span exporter", "error", err)
		}
	}()
}

// retire waits for the slot's running exports, then shuts its exporter down if it owns it.
func retire(ctx context.Context, s *slot) error {
	s.mu.Lock()
	s.retired = true
	s.mu.Unlock()
	if s.own && s.exp != nil {
		return s.exp.Shutdown(ctx)
	}
	return nil
}

// ExportSpans sends spans to the current exporter.
func (t *Target) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	for {
		s := t.current.Load()
		s.mu.RLock()
		if s.retired {
			// Replaced since it was loaded: the new slot is already current.
			s.mu.RUnlock()
			continue
		}
		var err error
		if s.exp != nil {
			err = s.exp.ExportSpans(ctx, spans)
		}
		s.mu.RUnlock()
		return err
	}
}

// Shutdown shuts down the current exporter, after its running exports, and the config
// file's exporter.
func (t *Target) Shutdown(ctx context.Context) error {
	t.mu.Lock()
	t.closed = true
	old := t.current.Swap(&slot{})
	fallback := t.fallback
	t.mu.Unlock()
	err := retire(ctx, old)
	if fallback != nil {
		err = errors.Join(err, fallback.Shutdown(ctx))
	}
	return err
}

// newTargetExporter is an OTLP/gRPC exporter to endpoint, plaintext for http:// and TLS with
// the system roots for https://, sending token as a bearer token. Its headers replace any
// from OTEL_EXPORTER_OTLP_TRACES_HEADERS, so the config file's key never goes to it.
func newTargetExporter(endpoint, token string) (sdktrace.SpanExporter, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.Port() == "" {
		return nil, fmt.Errorf("the endpoint is not an http(s)://host:port address")
	}
	opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(u.Host)}
	switch u.Scheme {
	case "http":
		opts = append(opts, otlptracegrpc.WithInsecure())
	case "https":
		opts = append(opts, otlptracegrpc.WithTLSCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})))
	default:
		return nil, fmt.Errorf("the endpoint is not an http(s)://host:port address")
	}
	headers := map[string]string{}
	if token != "" {
		headers["authorization"] = "Bearer " + token
	}
	opts = append(opts, otlptracegrpc.WithHeaders(headers))
	return otlptracegrpc.New(context.Background(), opts...)
}
